import { readFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import type {
  Approval,
  CallDetail,
  EventPage,
  Me,
  Policy,
  PolicyPreview,
} from '../src/api/types.ts';
import { reasonText } from '../src/labels.ts';
import { reasonsFor } from '../src/screens/approvals/vote.ts';
import { createMock } from './server.ts';
import { idOf, personas, World } from './world.ts';

// The browser tests believe this mock, so it must refuse what the server does.

const mock = createMock({ live: false });
const server = createServer((req, res) => void mock(req, res));
let origin = '';

beforeAll(async () => {
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  origin = `http://127.0.0.1:${String((server.address() as AddressInfo).port)}`;
});

afterAll(() => {
  server.close();
});

async function signIn(persona: string) {
  const response = await fetch(`${origin}/api/v1/session`, {
    method: 'POST',
    headers: { Origin: origin },
    body: JSON.stringify({ reader_token: persona }),
  });
  const cookie = response.headers.get('Set-Cookie')?.split(';')[0] ?? '';
  const me = (await response.json()) as Me;
  return async (path: string, body?: unknown, headers: Record<string, string> = {}) => {
    const answer = await fetch(origin + path, {
      method: body === undefined ? 'GET' : 'POST',
      headers: { Cookie: cookie, Origin: origin, 'X-CSRF-Token': me.csrf_token, ...headers },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    const text = await answer.text();
    return { status: answer.status, body: (text === '' ? null : JSON.parse(text)) as unknown };
  };
}

const votes = ['approve', 'reject'] as const;
const pairs = votes.flatMap((vote) =>
  votes.flatMap((other) =>
    reasonsFor(other).map(([reason]) => ({ vote, reason, valid: vote === other })),
  ),
);

describe('mock server', () => {
  it.each(pairs)(
    'answers $vote with $reason as the server does',
    async ({ vote, reason, valid }) => {
      const send = await signIn('demo-reviewer');
      const path = `/api/v1/approvals/${idOf('approval:pending')}`;
      const { etag } = (await send(path)).body as Approval;
      const answer = await send(`${path}/vote`, { vote, reason }, { 'If-Match': `"${etag}"` });
      expect(answer.status).toBe(valid ? 200 : 400);
      if (!valid) expect(answer.body).toEqual({ reason: 'invalid_request' });
    },
  );

  it('lets a reviewer read only the calls behind a review', async () => {
    const send = await signIn('demo-reviewer');
    expect((await send(`/api/v1/calls/${idOf('call:pending')}`)).status).toBe(200);
    expect(await send(`/api/v1/calls/${idOf('call:denied')}`)).toEqual({
      status: 404,
      body: { reason: 'not_found' },
    });
  });

  it('puts the code of a refused request into its reason, without a call', async () => {
    const send = await signIn('demo-operator');
    const { items } = (await send('/api/v1/events?limit=100')).body as EventPage;
    const refused = items.filter((event) => event.kind === 'request.rejected');
    expect(refused.map((event) => event.reason)).toEqual(['idempotency_mismatch', 'unknown_field']);
    expect(refused.every((event) => event.call_id === null)).toBe(true);
  });

  it('names the policy that a preview was compared with', async () => {
    const send = await signIn('demo-operator');
    const document = { schema: 'policy/v1', id: 'lab-default', rules: [] };
    const preview = (await send('/api/v1/policies/preview', { document })).body as PolicyPreview;
    const active = (await send('/api/v1/policies/active')).body as { etag: string };
    // The server sends the same label for both.
    expect(preview.compared_with).toEqual({ revision: 'p4', etag: 'p4' });
    expect(active.etag).toBe('p4');
  });

  it('refuses a policy without a list of rules as the server does', async () => {
    const send = await signIn('demo-operator');
    const document = { schema: 'policy/v1', id: 'lab-default' };
    const problems = [{ path: 'rules', code: 'invalid_value' }];
    const preview = await send('/api/v1/policies/preview', { document });
    expect(preview).toMatchObject({ status: 200, body: { valid: false, problems, changes: [] } });
    const publish = await send('/api/v1/policies', { document }, { 'If-Match': '"p4"' });
    expect(publish).toEqual({ status: 422, body: { reason: 'policy_invalid', problems } });
  });

  it('compares every tool of every integration as the server does', async () => {
    const send = await signIn('demo-operator');
    const policy = (await send('/api/v1/policies/p4')).body as Policy;
    const [first] = policy.document.rules;
    const preview = async (change: object) => {
      const rules = [{ ...first, id: 'new-rule', tool: 'incident.close', ...change }];
      const document = { schema: 'policy/v1', id: 'lab-default', rules };
      return send('/api/v1/policies/preview', { document });
    };
    const archive = idOf('integration:archive-tickets');
    const close = { integration_id: archive, effect: 'require_approval' };
    const { changes } = (await preview(close)).body as PolicyPreview;
    expect(changes).toContainEqual(
      expect.objectContaining({ integration: 'archive-tickets', tool: 'incident.close' }),
    );
    // An ID is read as a UUID, whatever its letters look like. A name is not.
    const capitals = await preview({ ...close, integration_id: archive.toUpperCase() });
    expect(capitals.body).toMatchObject({ valid: true });
    expect((await preview({ integration_id: 'archive-tickets' })).status).toBe(400);
    expect((await preview({ agent_id: 'triage-bot' })).status).toBe(400);
  });

  it('counts an ended review for the calls that were made while it was open', () => {
    const operator = personas['demo-operator'];
    if (!operator) throw new Error('Nobody operates this world.');
    const stricter = (closedAfter: number) => {
      const world = new World(operator, 'token', Date.now());
      const ended = world.calls.get(idOf('call:invalidated'));
      if (!ended) throw new Error('The world has no ended review.');
      const made = Date.parse(ended.created_at);
      const at = (seconds: number) => new Date(made + seconds * 1000).toISOString();
      world.calls.clear();
      world.calls.set('ended', { ...ended, completed_at: at(closedAfter) });
      world.calls.set('next', { ...ended, call_id: 'next', state: 'pending', created_at: at(60) });
      const { document } = world.active;
      const [close] = document.rules.filter(
        (rule) => rule.agent_id === ended.agent_id && rule.tool === ended.tool,
      );
      if (!close) throw new Error('No rule names this call.');
      const limit = {
        ...close,
        id: 'one-an-hour',
        kind: 'limit@1',
        effect: 'deny' as const,
        params: { calls: 1, per: 'hour' as const },
      };
      const rules = [...document.rules, limit];
      return world.dryRun({ ...document, schema: 'policy/v2', rules }).stricter;
    };
    expect(stricter(130)).toBe(1);
    expect(stricter(30)).toBe(0);
  });

  it('confirms no event whose signature is no longer valid', async () => {
    const send = await signIn('demo-operator');
    const path = `/api/v1/calls/${idOf('call:unknown')}`;
    const before = (await send(path)).body as CallDetail;
    expect(before.verification.status).toBe('verified');
    await send('/__mock/event/tamper', { call: 'unknown', kind: 'call.permitted' });
    const after = (await send(path)).body as CallDetail;
    expect(after.verification.status).toBe('mismatch');
    expect(after.events.filter((event) => !event.verified).map((event) => event.kind)).toEqual([
      'call.permitted',
    ]);
  });
});

// What internal/postgres/feed.go does when a filter matches little.
describe('mock feed', () => {
  async function setup(size: number) {
    const send = await signIn('demo-operator');
    await send('/__mock/feed/window', { size });
    return async (query: string) => (await send(`/api/v1/events?${query}`)).body as EventPage;
  }

  it('ends a page after a bounded number of events, also with none that match', async () => {
    const read = await setup(20);
    const all = await read('limit=100');
    const newest = Number(all.next_after_seq);
    const page = await read('tool=nothing.here');
    expect(page).toEqual({
      items: [],
      has_more: true,
      next_after_seq: String(newest),
      next_before_seq: String(newest - 19),
    });
    const older = await read(`tool=nothing.here&before_seq=${String(newest - 19)}`);
    expect(older).toMatchObject({
      items: [],
      has_more: true,
      next_after_seq: String(newest - 20),
      next_before_seq: String(newest - 39),
    });
  });

  it('reaches every event once in both directions', async () => {
    const read = await setup(7);
    const whole = await (await setup(50_000))('tool=incident.close&limit=100');
    const wanted = whole.items.map((event) => event.seq);
    const older: string[] = [];
    let before: string | null = '';
    while (before !== null) {
      const page: EventPage = await read(
        `tool=incident.close${before === '' ? '' : `&before_seq=${before}`}`,
      );
      older.push(...page.items.map((event) => event.seq));
      expect(page.has_more).toBe(page.next_before_seq !== null);
      before = page.next_before_seq;
    }
    expect(older).toEqual(wanted);

    const newer: string[] = [];
    let after = '0';
    let more = true;
    while (more) {
      const page = await read(`tool=incident.close&after_seq=${after}`);
      expect(page.next_before_seq).toBeNull();
      expect(Number(page.next_after_seq)).toBeGreaterThan(Number(after));
      newer.push(...page.items.map((event) => event.seq));
      after = page.next_after_seq;
      more = page.has_more;
    }
    expect(newer.reverse()).toEqual(wanted);
  });

  it('goes straight to the events of an agent', async () => {
    const read = await setup(20);
    expect(await read('agent=nobody')).toMatchObject({ items: [], has_more: false });
    expect((await read('agent=resolver-bot')).items.length).toBeGreaterThan(0);
  });
});

describe('refusal codes', () => {
  it('has words for every validation code of the server', async () => {
    const source = await readFile(
      new URL('../../internal/strict/strict.go', import.meta.url),
      'utf8',
    );
    const block = /const \(([^)]*)\)/.exec(source)?.[1] ?? '';
    const codes = [...block.matchAll(/=\s*"([a-z_]+)"/g)].map((match) => match[1] ?? '');
    expect(codes).toContain('malformed_json');
    expect(codes.filter((code) => reasonText(code) === null)).toEqual([]);
  });

  it.each([
    'agent_inactive',
    'not_renewable',
    'idempotency_mismatch',
    'retry_window_elapsed',
    'approval_mismatch',
    'review_pending',
    'too_many_pending',
    'write_unresolved',
  ])('has words for %s', (code) => {
    expect(reasonText(code)).not.toBeNull();
  });
});
