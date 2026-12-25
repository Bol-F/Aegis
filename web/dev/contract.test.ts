import { readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import type {
  Agent,
  Approval,
  CallDetail,
  CallPage,
  EventPage,
  Health,
  Me,
  Policy,
  PolicyDryRun,
  PolicyPreview,
  Role,
  TimelineEvent,
} from '../src/api/types.ts';
import { Contract } from './contract.ts';
import { createMock } from './server.ts';
import { idOf, personas } from './world.ts';

// The browser tests believe the mock. Here every answer of the mock is compared
// with the contract, as cmd/aegis/contract_test.go does for the real server.

const contract = Contract.read('management.v1.yaml');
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

const answered = new Set<string>();

/** Sends one request and fails if the answer contradicts the contract. */
async function exchange(
  method: string,
  path: string,
  { sent, headers = {} }: { sent?: unknown; headers?: Record<string, string> } = {},
) {
  const response = await fetch(origin + path, {
    method,
    headers: { Origin: origin, ...headers },
    redirect: 'manual',
    ...(sent === undefined ? {} : { body: JSON.stringify(sent) }),
  });
  const text = await response.text();
  const body = (text === '' ? null : JSON.parse(text)) as unknown;
  const { status } = response;
  expect(contract.problems({ method, path, sent, status, body })).toEqual([]);
  expect(response.headers.get('Aegis-Request-ID')).not.toBeNull();
  expect(response.headers.get('Cache-Control')).toBe('no-store');
  const operation = contract.operation(method, path);
  if (operation && status < 400) answered.add(`${method} ${operation.path}`);
  return { status, body, cookie: response.headers.get('Set-Cookie')?.split(';')[0] ?? '' };
}

async function signIn(persona: string) {
  const entry = await exchange('POST', '/api/v1/session', { sent: { reader_token: persona } });
  const me = entry.body as Me;
  const headers = { Cookie: entry.cookie, 'X-CSRF-Token': me.csrf_token };
  const send = async (method: string, path: string, sent?: unknown, etag?: string) => {
    const match: Record<string, string> = etag === undefined ? {} : { 'If-Match': `"${etag}"` };
    return exchange(method, `/api/v1${path}`, { sent, headers: { ...headers, ...match } });
  };
  /** Plays another person or the passing of time. It is no part of the contract. */
  const control = async (path: string, sent: unknown) => {
    await fetch(`${origin}/__mock${path}`, {
      method: 'POST',
      headers: { Origin: origin, ...headers },
      body: JSON.stringify(sent),
    });
  };
  const read = async <T>(path: string) => (await send('GET', path)).body as T;
  return { me, send, read, control };
}

const states = [
  ...['denied', 'dispatching', 'succeeded', 'failed', 'abandoned', 'unknown', 'pending'],
  ...['approved', 'rejected', 'expired', 'invalidated', 'reconciled'],
];
const reads = [
  ...['/session', '/me', '/events', '/events?limit=100', '/events?after_seq=0&limit=7'],
  ...states.map((state) => `/calls?state=${state}`),
  ...['/calls?state=denied&limit=2&order=oldest', '/agents', '/people', '/integrations'],
  ...['/policies', '/policies/active', '/policies/p1', '/policies/p99', '/health', '/nothing'],
  ...['/approvals', '/approvals?state=open', '/approvals?state=decided'],
  ...[`/calls/${idOf('call:nobody')}`, `/approvals/${idOf('approval:nobody')}`],
  ...[`/agents/${idOf('agent:triage-bot')}`, `/agents/${idOf('agent:nobody')}`],
];
const wrong = [
  ...['/calls', '/calls?state=done', '/calls?state=unknown&limit=0', '/calls?state=unknown&page=2'],
  ...['/calls?state=unknown&state=denied', '/calls?state=unknown&cursor=x'],
  ...['/approvals?state=pending', '/events?decision=maybe'],
];

/** Who may read what, from the descriptions in the contract. */
const readers: [start: string, roles: Role[]][] = [
  ['/events', ['analyst', 'operator', 'developer']],
  ['/calls?', ['analyst', 'operator', 'developer']],
  ['/agents', ['analyst', 'operator', 'developer']],
  ['/people', ['operator']],
  ['/integrations', ['analyst', 'operator', 'developer']],
  ['/policies', ['analyst', 'operator']],
  ['/health', ['analyst', 'operator']],
  ['/approvals', ['reviewer', 'analyst', 'operator']],
];

function expectedStatus(path: string, me: Me, persona: string): number {
  const roles = readers.find(([start]) => path.startsWith(start))?.[1];
  if (roles && !roles.some((role) => me.roles.includes(role))) return 403;
  if (
    new RegExp(
      `${idOf('call:nobody')}|${idOf('approval:nobody')}|${idOf('agent:nobody')}|p99|nothing`,
    ).test(path)
  )
    return 404;
  // Only its owner and the people who see every agent know that this one exists.
  const all = me.roles.includes('analyst') || me.roles.includes('operator');
  const known = all || me.display_name === 'demo-developer';
  const hidden = !known || personas[persona]?.empty === true;
  return hidden && path.startsWith('/agents/') ? 404 : 200;
}

describe('the mock follows the contract', () => {
  it('refuses everything without a session', async () => {
    for (const path of ['/me', '/events', '/calls?state=unknown', '/health', '/approvals']) {
      expect((await exchange('GET', `/api/v1${path}`)).status).toBe(401);
    }
    const entry = await exchange('POST', '/api/v1/session', { sent: { reader_token: 'nobody' } });
    expect(entry.status).toBe(401);
  });

  it.concurrent.each(Object.keys(personas))('answers every read of %s', async (persona) => {
    const { send, read, me } = await signIn(persona);
    for (const path of reads) {
      const { status } = await send('GET', path);
      expect([path, status]).toEqual([path, expectedStatus(path, me, persona)]);
    }
    if (me.roles.some((role) => role !== 'reviewer')) {
      for (const path of wrong.filter((each) => !each.startsWith('/approvals'))) {
        expect((await send('GET', path)).status).toBe(400);
      }
      const { items } = await read<EventPage>('/events?limit=100');
      for (const { call_id: id } of items) if (id !== null) await send('GET', `/calls/${id}`);
    }
    if (me.roles.some((role) => role !== 'developer')) {
      expect((await send('GET', '/approvals?state=pending')).status).toBe(400);
      const { items } = await read<{ items: Approval[] }>('/approvals');
      for (const { id } of items) await send('GET', `/approvals/${id}`);
    }
  });

  it('shows a developer only the own agents and what they did', async () => {
    const { read, me } = await signIn('demo-developer');
    const { items: agents } = await read<{ items: Agent[] }>('/agents');
    const own = agents.map((agent) => agent.name);
    expect(new Set(agents.map((agent) => agent.owner))).toEqual(new Set([me.display_name]));
    const seen = new Set<string | null>();
    for (const state of states) {
      const { items } = await read<CallPage>(`/calls?state=${state}&limit=100`);
      for (const call of items) seen.add(call.agent);
    }
    const { items: events } = await read<EventPage>('/events?limit=100');
    for (const event of events) seen.add(event.agent);
    expect(seen.size).toBeGreaterThan(0);
    expect([...seen].filter((name) => name === null || !own.includes(name))).toEqual([]);
    const everyone = await signIn('demo-operator');
    const { items: all } = await everyone.read<{ items: Agent[] }>('/agents');
    expect(all.length).toBeGreaterThan(own.length);
  });

  it('answers every change of an operator', async () => {
    const { send, read, control } = await signIn('demo-operator');
    const { items: people } = await read<{ items: { id: string }[] }>('/people');
    const owner = people[0]?.id ?? '';
    const created = await send('POST', '/agents', { name: 'new-bot', owner_id: owner });
    expect(created.status).toBe(201);
    const again = await send('POST', '/agents', { name: 'new-bot', owner_id: owner });
    expect(again.status).toBe(409);
    const nobody = { name: 'other-bot', owner_id: idOf('person:nobody') };
    expect((await send('POST', '/agents', nobody)).status).toBe(422);

    const path = `/agents/${idOf('agent:triage-bot')}`;
    const { etag } = await read<Agent>(path);
    expect((await send('PATCH', path, { status: 'disabled' })).status).toBe(428);
    expect((await send('PATCH', path, { status: 'disabled' }, 'old')).status).toBe(412);
    expect((await send('PATCH', path, { status: 'disabled' }, etag)).status).toBe(200);
    const { etag: next } = await read<Agent>(path);
    expect((await send('POST', `${path}/rotate`, { ttl_hours: 8 }, next)).status).toBe(200);

    const { document, etag: active } = await read<Policy>('/policies/active');
    const smaller = { ...document, rules: document.rules.slice(0, -1) };
    expect((await send('POST', '/policies/preview', { document: smaller })).status).toBe(200);
    const none = { document: { ...document, rules: [] } };
    const tried = (await send('POST', '/policies/dry-run', none)).body as PolicyDryRun;
    expect(tried.calls.length).toBe(tried.stricter);
    expect(tried.stricter).toBeGreaterThan(5);
    const twice = { ...document, rules: [...document.rules, ...document.rules] };
    expect((await send('POST', '/policies/preview', { document: twice })).status).toBe(200);
    expect((await send('POST', '/policies', { document: twice }, active)).status).toBe(422);
    expect((await send('POST', '/policies', { document: smaller }, active)).status).toBe(201);

    await control('/policy/conditions', {});
    const newer = await read<Policy>('/policies/active');
    expect(newer.document.schema).toBe('policy/v2');
    expect(await read<Agent>(path)).toMatchObject({ status: 'disabled' });
    const close = { tool: 'incident.close', effect: 'require_approval' };
    for (const [index, change] of [
      {
        params: {
          resource: { equals: 'INC-1042' },
          arguments: { expected_version: { at_most: 5 } },
        },
      },
      { params: { arguments: { resolution: { in: ['duplicate', 'resolved'] } } }, effect: 'deny' },
      { params: { arguments: { expected_version: { at_least: 2 } } } },
    ].entries()) {
      const rules = newer.document.rules.map((each) =>
        each.kind === 'conditional@1'
          ? { ...each, ...close, id: `draft-${String(index)}`, ...change }
          : each,
      );
      const draft = { document: { ...newer.document, rules } };
      const preview = await send('POST', '/policies/preview', draft);
      expect(preview.body).toMatchObject({ valid: true });
      const again = await send('POST', '/policies/dry-run', draft);
      expect(again.body).toMatchObject({
        valid: true,
        digest: (preview.body as PolicyPreview).digest,
      });
      const { etag: current } = await read<Policy>('/policies/active');
      expect((await send('POST', '/policies', draft, current)).status).toBe(201);
    }
    expect((await send('POST', '/policies/dry-run', { document: twice })).status).toBe(200);
    const mine = { ...newer.document, rules: [{ ...document.rules[0], colour: 'red' }] };
    expect((await send('POST', '/policies/dry-run', { document: mine })).status).toBe(400);

    const settle = `/calls/${idOf('call:unknown')}/reconcile`;
    expect((await send('POST', settle, { effect: 'maybe', receipt_ref: 'rcpt-1' })).status).toBe(
      400,
    );
    const body = { effect: 'no_effect', receipt_ref: 'rcpt-1' };
    expect((await send('POST', settle, body)).status).toBe(200);
    expect((await send('POST', settle, body)).status).toBe(409);
    const older = { id: 'lab-tickets', target_label: 'Lab ticket service', tool_set: 'older' };
    await control('/health', { outdated_integrations: [older] });
    expect(await read<Health>('/health')).toMatchObject({ outdated_integrations: [older] });
    await control('/session/end', {});
    expect((await send('GET', '/me')).status).toBe(401);
  });

  it('answers every vote and every end of a review', async () => {
    const { send, read, control } = await signIn('demo-reviewer');
    const path = (name: string) => `/approvals/${idOf(`approval:${name}`)}`;
    const { etag } = await read<Approval>(path('pending'));
    const vote = { vote: 'approve', reason: 'matches_ticket' };
    expect((await send('POST', `${path('pending')}/vote`, vote)).status).toBe(428);
    expect((await send('POST', `${path('pending')}/vote`, vote, 'old')).status).toBe(412);
    expect((await send('POST', `${path('pending')}/vote`, vote, etag)).status).toBe(200);
    expect((await send('POST', `${path('pending')}/vote`, vote, etag)).status).toBe(409);
    await control('/approval/use', { name: 'pending' });
    expect(await read<Approval>(path('pending'))).toMatchObject({ call_reason: 'completed' });
    await control('/approval/expire-in', { name: 'pending-soon', ms: -1 });
    const { etag: late } = await read<Approval>(path('pending-soon'));
    expect((await send('POST', `${path('pending-soon')}/vote`, vote, late)).status).toBe(410);
    expect((await send('DELETE', '/session')).status).toBe(204);
  });

  it('has an answer for every operation and every field', () => {
    // It opens a session at /auth/login, so nothing comes back to the callback.
    const expected = contract.operations.filter((each) => each.path.startsWith('/api/'));
    const names = expected.map((each) => `${each.method} ${each.path}`);
    expect(names.filter((name) => !answered.has(name))).toEqual([]);
    const fields = new Set(expected.flatMap((each) => [...contract.fields(each)]));
    expect(fields.size).toBeGreaterThan(150);
    expect([...fields].filter((field) => !contract.seen.has(field))).toEqual([]);
  });
});

describe('the mock records events as the server does', () => {
  // cmd/aegis checks the same table against the real server.
  const table = JSON.parse(
    readFileSync(new URL('../../tests/fixtures/call-events.json', import.meta.url), 'utf8'),
  ) as Record<string, { state: string; decision: string; reason?: string; summary?: string }>;

  it('for every kind of event that a call can have', async () => {
    const { send, read } = await signIn('demo-operator');
    const settle = { effect: 'no_effect', receipt_ref: 'rcpt-1' };
    await send('POST', `/calls/${idOf('call:unknown')}/reconcile`, settle);
    const kinds = new Set<string>();
    for (const state of states) {
      const { items } = await read<CallPage>(`/calls?state=${state}&limit=100`);
      for (const { call_id: id } of items) {
        const call = await read<CallDetail>(`/calls/${id}`);
        for (const event of call.events) {
          kinds.add(event.kind);
          const { summary, ...expected } = table[event.kind] ?? { state: 'no such kind' };
          expect(event).toMatchObject({ ...expected, agent: call.agent, tool: call.tool });
          expect(event.reason).not.toBeNull();
          if (summary !== undefined) expect(Object.keys(event.safe_summary)).toContain(summary);
        }
        expect(settled(call)).toEqual([]);
      }
    }
    expect([...kinds].sort()).toEqual(Object.keys(table).sort());
  });

  const seconds = (one: string | null, other: string | undefined) =>
    Math.abs(Date.parse(one ?? '') - Date.parse(other ?? '')) / 1000;

  /** What a stored call and its last event have in common. */
  function settled(call: CallDetail): string[] {
    const last: TimelineEvent | undefined = call.events.at(-1);
    // Nobody knows when an unknown effect ended. A settlement is an end.
    const open = ['pending', 'approved', 'dispatching', 'unknown'].includes(call.state);
    return [
      ...(last?.state === call.state ? [] : [`${call.state} after ${String(last?.kind)}`]),
      ...(last?.reason === call.reason ? [] : [`${call.reason} after ${String(last?.reason)}`]),
      ...(open === (call.completed_at === null) ? [] : ['the end does not fit the state']),
      ...(open || seconds(call.completed_at, last?.at) < 1 ? [] : ['it ended at another time']),
      ...(call.reconciliation && call.target_receipt_ref ? ['two receipts'] : []),
    ];
  }
});

describe('the comparison itself', () => {
  const page = { items: [], next_cursor: null, has_more: false };
  const list = { method: 'GET', path: '/api/v1/calls?state=unknown', status: 200 };

  it.each([
    ['a field with another name', { ...list, body: { ...page, more: true } }],
    ['a missing field', { ...list, body: { items: [], has_more: false } }],
    ['another type', { ...list, body: { ...page, has_more: 'no' } }],
    ['an undeclared status', { ...list, status: 409, body: { reason: 'stale' } }],
    ['an unknown path', { ...list, path: '/api/v1/score', body: page }],
    [
      'an undeclared parameter',
      { ...list, path: '/api/v1/calls?state=unknown&page=2', body: page },
    ],
    ['a missing parameter', { ...list, path: '/api/v1/calls', body: page }],
    [
      'a repeated parameter',
      { ...list, path: '/api/v1/calls?state=unknown&state=denied', body: page },
    ],
    ['a value that is not listed', { ...list, path: '/api/v1/calls?state=done', body: page }],
    [
      'a number that is too large',
      { ...list, path: '/api/v1/calls?state=unknown&limit=101', body: page },
    ],
    ['a number that is none', { ...list, path: '/api/v1/calls?state=unknown&limit=x', body: page }],
    [
      'an accepted request that the contract refuses',
      {
        method: 'POST',
        path: '/api/v1/agents',
        sent: { name: 'x' },
        status: 201,
        body: { agent: null, token: '', expires_at: '2026-12-23T10:00:00.000000Z' },
      },
    ],
    [
      'a time without microseconds',
      {
        ...list,
        path: '/api/v1/session',
        body: { methods: [], demo: true, at: '2026-12-23T10:00:00Z' },
      },
    ],
  ])('notices %s', (_name, answer) => {
    expect(contract.problems({ ...list, body: page })).toEqual([]);
    expect(contract.problems(answer)).not.toEqual([]);
  });

  const answer = { method: 'GET', path: '/a', status: 200, body: { a: 'long' } };
  const answering = (a: object) => {
    const schema = { type: 'object', properties: { a } };
    const responses = { 200: { content: { 'application/json': { schema } } } };
    const components = { schemas: { Short: { type: 'string', enum: ['long'] } } };
    return new Contract({ paths: { '/a': { get: { responses } } }, components });
  };
  const short = { $ref: '#/components/schemas/Short' };

  it.each([
    ['in a field', { type: 'string', maxLength: 3 }],
    ['beside a reference', { ...short, maxLength: 3 }],
    ['inside allOf', { allOf: [short, { maxLength: 3 }] }],
  ])('refuses a keyword that it does not know %s', (_name, schema) => {
    expect(() => answering(schema).problems(answer)).toThrow('maxLength');
  });

  it.each([
    [{ oneOf: [{ const: 'long' }, { const: 'short' }] }, true],
    [{ oneOf: [{ const: 'x' }, { const: 'short' }] }, false],
    [{ oneOf: [{ const: 'long' }, { type: 'string' }] }, false],
  ])('wants exactly one choice of %o', (schema, fits) => {
    expect(answering(schema).problems(answer).length === 0).toBe(fits);
  });

  it.each([
    [{ maxProperties: 1 }, { a: 1 }, { a: 1, b: 2 }],
    [{ minItems: 1 }, ['a'], []],
    [{ uniqueItems: true }, ['a', 'b'], ['a', 'a']],
    [{ propertyNames: { enum: ['a'] } }, { a: 1 }, { b: 1 }],
    [{ oneOf: [{ required: ['a'] }, { required: ['b'] }] }, { a: 1 }, { a: 1, b: 2 }],
    [{ oneOf: [{ required: ['a'] }, { required: ['b'] }] }, { b: 1 }, {}],
  ])('applies %o', (schema, good, bad) => {
    const problems = (a: unknown) => answering(schema).problems({ ...answer, body: { a } });
    expect(problems(good)).toEqual([]);
    expect(problems(bad)).not.toEqual([]);
  });

  it('applies every rule of allOf', () => {
    expect(answering({ allOf: [short, { pattern: '^l' }] }).problems(answer)).toEqual([]);
    expect(answering({ allOf: [short, { pattern: '^x' }] }).problems(answer)).not.toEqual([]);
    expect(answering({ allOf: [{ enum: ['x'] }, short] }).problems(answer)).not.toEqual([]);
  });
});
