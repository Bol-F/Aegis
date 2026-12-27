import { describe, expect, it, vi } from 'vitest';
import { ManagementClient, quoteEtag } from './client.ts';
import {
  ApiError,
  describeError,
  isAbort,
  isUncertain,
  problemsOf,
  reasonOf,
  statusOf,
  wasAnswered,
} from './errors.ts';

const document = '{"schema":"policy/v1","id":"lab-default","rules":[]}';

function reply(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  return new Response(status === 204 ? null : JSON.stringify(body), { status, headers });
}

function setup(...answers: (Response | Error)[]) {
  const sent: { path: string; init: RequestInit; headers: Headers }[] = [];
  const hooks = {
    onUnauthenticated: vi.fn(),
    onAnswer: vi.fn(),
    onSilence: vi.fn(),
    onFault: vi.fn(),
  };
  const client = new ManagementClient(hooks, (path, init = {}) => {
    sent.push({ path: path as string, init, headers: new Headers(init.headers) });
    const answer = answers.shift();
    if (!answer) throw new Error('Unexpected request');
    return answer instanceof Error ? Promise.reject(answer) : Promise.resolve(answer);
  });
  return { client, hooks, sent };
}

async function failure(promise: Promise<unknown>): Promise<unknown> {
  try {
    await promise;
  } catch (error) {
    return error;
  }
  throw new Error('It should have failed');
}

describe('ManagementClient', () => {
  it('finishes a sign-out after the page closes and can repeat it', async () => {
    const { client, sent } = setup(
      reply(200, { csrf_token: 'csrf-1' }),
      new TypeError('Failed to fetch'),
      reply(204, null),
    );
    await client.signIn('synthetic');
    await failure(client.signOut());
    await client.signOut();
    expect(sent[1]?.init.keepalive).toBe(true);
    expect(sent[2]?.headers.get('X-CSRF-Token')).toBe('csrf-1');
  });

  it('sends the CSRF token with changes and never with reads', async () => {
    const { client, sent } = setup(
      reply(200, { csrf_token: 'csrf-1' }),
      reply(200, { items: [] }),
      reply(200, { valid: true, problems: [], changes: [] }),
    );
    await client.signIn('synthetic');
    await client.agents();
    await client.previewPolicy(document);
    expect(sent.map((request) => request.headers.get('X-CSRF-Token'))).toEqual([
      null,
      null,
      'csrf-1',
    ]);
  });

  it('sends a policy exactly as it was written', async () => {
    const { client, sent } = setup(reply(200, {}), reply(200, {}), reply(201, {}));
    // Reading it and writing it again would drop the first of the two names.
    const written = '{ "id": "a",\n  "id": "b", "rules": [] }';
    await client.previewPolicy(written);
    await client.dryRunPolicy(written);
    await client.publishPolicy(written, 'p4');
    expect(sent.map(({ init }) => init.body)).toEqual(Array(3).fill(`{"document":${written}}`));
    expect(sent.map(({ headers }) => headers.get('Content-Type'))).toEqual(
      Array(3).fill('application/json'),
    );
  });

  it('sends no text that would add a field beside the policy', () => {
    const { client, sent } = setup();
    for (const text of ['{}, "publisher": "someone"', '{', '']) {
      expect(() => client.previewPolicy(text)).toThrow(SyntaxError);
      expect(() => client.publishPolicy(text, 'p4')).toThrow(SyntaxError);
    }
    expect(sent).toEqual([]);
  });

  it('sends the etag in quotes where the contract asks for it', async () => {
    const { client, sent } = setup(
      reply(200, {}),
      reply(200, {}),
      reply(201, {}),
      reply(200, {}),
      reply(200, {}),
    );
    await client.updateAgent('a', 'v1', { status: 'disabled' });
    await client.rotateAgent('a', 'v2', 24, 0);
    await client.publishPolicy(document, 'p4-x');
    await client.vote('r', 'v3', 'approve', 'matches_ticket');
    await client.previewPolicy(document);
    expect(sent.map((request) => request.headers.get('If-Match'))).toEqual([
      '"v1"',
      '"v2"',
      '"p4-x"',
      '"v3"',
      null,
    ]);
    expect(quoteEtag('"v1"')).toBe('"v1"');
  });

  it('keeps cookies on this origin, refuses redirects and skips the cache', async () => {
    const { client, sent } = setup(reply(200, {}));
    await client.health();
    expect(sent[0]?.init).toMatchObject({
      credentials: 'same-origin',
      redirect: 'error',
      cache: 'no-store',
    });
  });

  it('marks what only a timer asked for, until a person used the page', async () => {
    const { client, sent } = setup(...Array.from({ length: 7 }, () => reply(200, { items: [] })));
    const poll = { background: true };
    await client.health();
    await client.health(poll);
    client.activity.use();
    await client.health(poll);
    await client.health(poll);
    // A request that counts anyway tells the server about the input as well.
    client.activity.use();
    await client.agents();
    await client.agents(poll);
    await client.me(poll);
    expect(sent.map((request) => request.headers.get('Aegis-Background'))).toEqual([
      null,
      '1',
      null,
      '1',
      null,
      '1',
      '1',
    ]);
  });

  it('never marks a change', async () => {
    const { client, sent } = setup(reply(200, {}), reply(204, null));
    await client.vote('r', 'v', 'approve', 'matches_ticket');
    await client.signOut();
    expect(sent.some((request) => request.headers.has('Aegis-Background'))).toBe(false);
  });

  it('puts only set filters into the address', async () => {
    const { client, sent } = setup(reply(200, { items: [] }));
    await client.events({ agent: 'a&b', tool: '', limit: 50 });
    expect(sent[0]?.path).toBe('/api/v1/events?agent=a%26b&limit=50');
  });

  it('ends the session on 401, and stops sending the token', async () => {
    const { client, hooks, sent } = setup(
      reply(200, { csrf_token: 'csrf-1' }),
      reply(401, { reason: 'unauthenticated' }),
      reply(401, { reason: 'unauthenticated' }),
    );
    await client.me();
    await failure(client.health());
    expect(hooks.onUnauthenticated).toHaveBeenCalledOnce();
    await failure(client.previewPolicy(document));
    expect(sent.at(-1)?.headers.has('X-CSRF-Token')).toBe(false);
  });

  it('ignores a late 401 that belongs to an earlier session', async () => {
    let refuse: (response: Response) => void = () => undefined;
    const late = new Promise<Response>((resolve) => (refuse = resolve));
    const answers = [
      Promise.resolve(reply(200, { csrf_token: 'csrf-1' })),
      late,
      Promise.resolve(reply(200, { csrf_token: 'csrf-2' })),
    ];
    const hooks = {
      onUnauthenticated: vi.fn(),
      onAnswer: vi.fn(),
      onSilence: vi.fn(),
      onFault: vi.fn(),
    };
    const client = new ManagementClient(
      hooks,
      () => answers.shift() ?? Promise.reject(new Error()),
    );
    await client.me();
    const poll = failure(client.health());
    await client.me();
    refuse(reply(401, { reason: 'unauthenticated' }));
    expect(statusOf(await poll)).toBe(401);
    expect(hooks.onUnauthenticated).not.toHaveBeenCalled();
  });

  it('does not treat a wrong reader token as an ended session', async () => {
    const { client, hooks } = setup(reply(401, { reason: 'unauthenticated' }));
    const error = await failure(client.signIn('wrong'));
    expect(statusOf(error)).toBe(401);
    expect(hooks.onUnauthenticated).not.toHaveBeenCalled();
  });

  it('reports a lost answer as uncertain', async () => {
    const { client, hooks } = setup(new TypeError('Failed to fetch'));
    const error = await failure(client.vote('r', 'v', 'approve', 'matches_ticket'));
    expect(isUncertain(error)).toBe(true);
    expect(describeError(error).title).toBe('Aegis did not answer');
    expect(hooks.onSilence).toHaveBeenCalledOnce();
  });

  it('tells a fault that Aegis reports from an answer of a proxy', async () => {
    const own = setup(reply(503, { reason: 'storage_unavailable' }));
    expect(wasAnswered(await failure(own.client.health()))).toBe(true);
    expect(own.hooks.onFault).toHaveBeenCalledOnce();
    expect(own.hooks.onSilence).not.toHaveBeenCalled();

    const proxy = setup(new Response('gateway', { status: 502 }));
    expect(wasAnswered(await failure(proxy.client.health()))).toBe(false);
    expect(proxy.hooks.onSilence).toHaveBeenCalledOnce();
    expect(proxy.hooks.onFault).not.toHaveBeenCalled();
  });

  it('tells a cancelled request from a lost one', async () => {
    const { client, hooks } = setup(new DOMException('Aborted', 'AbortError'));
    const controller = new AbortController();
    controller.abort();
    expect(isAbort(await failure(client.health({ signal: controller.signal })))).toBe(true);
    expect(hooks.onSilence).not.toHaveBeenCalled();
  });

  it('refuses an answer that is not the promised JSON', async () => {
    const { client } = setup(new Response('<html>', { status: 200 }));
    const error = await failure(client.health());
    expect(error).toBeInstanceOf(ApiError);
    expect(isUncertain(error)).toBe(true);
  });

  it('reads the server time for countdowns', async () => {
    const { client, hooks } = setup(reply(200, {}, { Date: 'Tue, 22 Dec 2026 12:00:00 GMT' }));
    await client.health();
    expect(hooks.onAnswer).toHaveBeenCalledWith(Date.parse('2026-12-22T12:00:00Z'));
  });
});

describe('error mapping', () => {
  it('keeps the reason, the request ID and the problems', async () => {
    const problems = [{ path: 'rules[0].effect', code: 'below_minimum_decision' }];
    const { client } = setup(
      reply(
        422,
        { reason: 'policy_invalid', problems: [...problems, 'x'] },
        { 'Aegis-Request-ID': 'request-1' },
      ),
    );
    const error = await failure(client.publishPolicy(document, 'e'));
    expect(reasonOf(error)).toBe('policy_invalid');
    expect(problemsOf(error)).toEqual(problems);
    expect(describeError(error).requestId).toBe('request-1');
    expect(isUncertain(error)).toBe(false);
  });

  it('has no words for a code that is the name of a property every object has', () => {
    const odd = new ApiError({
      kind: 'http',
      status: 418,
      reason: 'constructor',
      requestId: null,
      problems: [],
    });
    expect(describeError(odd).detail).toBe('It answered with the code constructor.');
  });

  it.each([
    [409, 'already_decided', 'This review was already decided'],
    [410, 'approval_expired', 'This review expired'],
    [412, 'stale', 'This record changed'],
    [403, 'owner_cannot_review', 'You own this agent'],
    [404, 'http_404', 'Not found'],
    [418, 'something_new', 'Aegis refused this request'],
    [503, 'something_new', 'Aegis could not serve this'],
  ])('explains %i %s', async (status, reason, title) => {
    const { client } = setup(reply(status, { reason }));
    expect(describeError(await failure(client.health())).title).toBe(title);
  });

  it('treats a server error after a change as uncertain', async () => {
    const { client } = setup(new Response('gateway', { status: 502 }));
    const error = await failure(client.vote('r', 'v', 'reject', 'wrong_target'));
    expect(isUncertain(error)).toBe(true);
    expect(reasonOf(error)).toBe('http_502');
  });
});
