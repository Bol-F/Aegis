import { describe, expect, it } from 'vitest';
import type { Agent, Approval, CallSummary, Health, Integration, Me } from '../../api/types.ts';
import { findNeeds, joinGaps, type Sources } from './attention.ts';

const now = Date.parse('2026-12-23T12:00:00Z');
const at = (minutes: number) => new Date(now + minutes * 60_000).toISOString().replace('.000', '');

const operator: Pick<Me, 'roles' | 'features'> = {
  roles: ['operator'],
  features: ['events', 'agents', 'integrations', 'policies', 'health', 'approvals', 'reconcile'],
};
const analyst = { ...operator, roles: ['analyst' as const] };

function health(change: Partial<Health> = {}, verification: object = {}): Health {
  return {
    ready: true,
    started_at: at(-600),
    dispatch: { status: 'open', since: null, reason: null },
    outdated_integrations: [],
    evidence: {
      last_seq: '203',
      last_event_at: at(-1),
      verification: {
        status: 'partial',
        verified_seq: '188',
        reported_at: at(-4),
        ...verification,
      },
    },
    database: { size_bytes: 1024 ** 3, space_bytes: null, needs_space: false },
    calls: { unknown: 0, dispatching: 0, pending_review: 0 },
    latency_ms: {
      samples: 0,
      gateway: { p50: 0, p95: 0, p99: 0 },
      target: { p50: 0, p95: 0, p99: 0 },
    },
    counters: {},
    ...change,
  };
}

function agent(name: string, minutes: number | null, change: Partial<Agent> = {}): Agent {
  return {
    id: `id-${name}`,
    name,
    status: 'active',
    owner_id: 'p',
    owner: 'ticket-team',
    epoch: 1,
    etag: 'e',
    created_at: at(-900),
    last_call_at: at(-5),
    credentials:
      minutes === null
        ? []
        : [
            {
              id: 'c',
              kind: 'rest_token',
              hint: 'h',
              expires_at: at(minutes),
              renewable_until: null,
              state: minutes > 0 ? 'active' : 'expired',
            },
          ],
    access: [],
    ...change,
  };
}

function lost(id: string, minutes: number, change: Partial<CallSummary> = {}): CallSummary {
  return {
    call_id: id,
    created_at: at(-minutes - 2),
    dispatched_at: at(-minutes),
    completed_at: at(-minutes + 1),
    state: 'unknown',
    reason: 'outcome_unknown',
    decision: 'allow',
    agent: 'resolver-bot',
    owner: 'ticket-team',
    tool: 'incident.close',
    effect: 'write',
    resource: `INC-${id}`,
    integration_id: 'lab-tickets',
    approval_id: null,
    ...change,
  };
}

function review(id: string, minutes: number, mine = false): Approval {
  return {
    id,
    state: 'pending',
    expires_at: at(minutes),
    agent: 'resolver-bot',
    tool: 'incident.close',
    resource: `INC-${id}`,
    target_label: 'Lab ticket service',
    can_vote: mine,
  } as unknown as Approval;
}

const quiet: Sources = {
  health: health(),
  reviews: [],
  unknown: { items: [], has_more: false, next_cursor: null },
  agents: [agent('triage-bot', 900)],
  integrations: undefined,
};

const calls = (...items: CallSummary[]) => ({ items, has_more: false, next_cursor: null });
const find = (change: Partial<Sources>, me = operator) =>
  findNeeds({ ...quiet, ...change }, me, now);
const keys = (change: Partial<Sources>) => find(change).needs.map((need) => need.key);

describe('findNeeds', () => {
  it('says what it looked at when nothing needs a person', () => {
    const { needs, clear, setup, more } = find({});
    expect(needs).toEqual([]);
    expect(more).toBe(false);
    expect(setup).toBeNull();
    expect(clear.map((each) => each.label)).toEqual([
      'Dispatch',
      'Evidence',
      'Effects',
      'Reviews',
      'Credentials',
      'Integrations',
    ]);
    expect(clear.find((each) => each.label === 'Credentials')?.text).toBe(
      'The next one expires in 15 h.',
    );
  });

  it('names what is switched off', () => {
    const target = (name: string, on: boolean, ...tools: [string, boolean][]) =>
      ({
        target_label: name,
        dispatch_enabled: on,
        tools: tools.map(([tool, enabled]) => ({ name: tool, dispatch_enabled: enabled })),
      }) as unknown as Integration;
    const dispatch = (...integrations: Integration[]) =>
      find({ integrations }).clear.find((each) => each.label === 'Dispatch');
    const tickets = target('Payments tickets', true, ['incident.get', true]);
    const archive = target('Ticket archive', false, ['incident.get', false]);

    expect(find({}).clear[0]?.text).toBe(
      'Aegis sends what it permits, except to what is switched off.',
    );
    expect(dispatch(tickets)).toMatchObject({
      text: 'Aegis sends what it permits.',
      to: '/health',
    });
    expect(dispatch(tickets, archive)).toMatchObject({
      text: 'Aegis sends what it permits, except to Ticket archive.',
      to: '/integrations',
    });
    expect(dispatch(tickets, archive, target('Old wiki', false))?.text).toBe(
      'Aegis sends what it permits, except to 2 of 3 integrations.',
    );
    expect(dispatch(target('Pager', true, ['page.send', false]), archive)?.text).toBe(
      'Aegis sends what it permits, except to Ticket archive and page.send.',
    );
    expect(dispatch(target('Pager', true, ['a', false], ['b', false]))?.text).toBe(
      'Aegis sends what it permits, except to 2 tools.',
    );
  });

  it('puts the most urgent first', () => {
    expect(
      keys({
        health: health(
          {
            ready: false,
            dispatch: { status: 'awaiting_checkpoint', since: at(-3), reason: null },
            outdated_integrations: [
              { id: 'lab-tickets', target_label: 'Lab ticket service', tool_set: 'older' },
            ],
          },
          { status: 'mismatch' },
        ),
        reviews: [review('2', 3), review('1', 1)],
        unknown: calls(lost('9', 12)),
        agents: [agent('report-bot', 110)],
      }),
    ).toEqual([
      'mismatch',
      'ready',
      'dispatch',
      'call:9',
      'reviews',
      'agent:id-report-bot',
      'integration:lab-tickets',
    ]);
  });

  it('says when the database needs more space', () => {
    const full = { size_bytes: 17 * 1024 ** 3, space_bytes: 20 * 1024 ** 3, needs_space: true };
    const { needs } = find({ health: health({ database: full }) });
    expect(needs.map((need) => need.key)).toEqual(['space']);
    expect(needs[0]?.text).toContain('85 percent');
    expect(keys({ health: health({ database: { ...full, needs_space: false } }) })).toEqual([]);
  });

  it('says once that a mismatch froze dispatch', () => {
    const frozen = { status: 'frozen', since: at(-90), reason: null };
    const both = find({ health: health({ dispatch: frozen }, { status: 'mismatch' }) });
    expect(both.needs).toHaveLength(1);
    expect(both.needs[0]).toMatchObject({ key: 'mismatch', time: { span: '1 h' } });
    expect(both.needs[0]?.text).toContain('No call leaves Aegis');
    // The freeze stays after the verifier is satisfied again.
    const repaired = find({ health: health({ dispatch: frozen }) });
    expect(repaired.needs.map((need) => need.key)).toEqual(['dispatch']);
    expect(repaired.needs[0]?.text).toContain('its newest report finds none');
    expect(repaired.clear.map((each) => each.label)).not.toContain('Evidence');
    // A report from before the freeze says nothing about the repair.
    const before = health({ dispatch: frozen }, { reported_at: at(-95) });
    expect(find({ health: before }).needs[0]?.text).not.toContain('finds none');
  });

  it('never calls a dispatch status open that it does not know', () => {
    const later = find({
      health: health({ dispatch: { status: 'paused', since: null, reason: null } }),
    });
    expect(later.needs[0]?.text).toContain('Do not assume that calls reach their targets');
    expect(later.clear.map((each) => each.label)).not.toContain('Dispatch');
    // Every object has a property of that name.
    const odd = health({ dispatch: { status: 'constructor', since: null, reason: null } });
    expect(find({ health: odd }).needs[0]?.title).toBe('Find out what dispatch does');
  });

  it('leads each unknown effect to its call, and names who can settle it', () => {
    const change = { unknown: calls(lost('9', 12)) };
    expect(find(change).needs[0]).toMatchObject({
      tone: 'alarm',
      time: { span: '12 min', words: 'without an answer' },
      title: 'Did resolver-bot close INC-9?',
      who: 'You can settle this',
      action: 'Record the outcome',
      to: '/calls/9',
    });
    expect(find(change, analyst).needs[0]).toMatchObject({
      who: 'Needs an operator',
      action: 'See the call',
    });
  });

  it('admits that a list goes on', () => {
    const many = Array.from({ length: 6 }, (_, index) => lost(String(index), 12));
    const all = find({ unknown: calls(...many) });
    expect(all.needs.map((need) => need.key)).toEqual(['call:0', 'call:1', 'call:2', 'calls']);
    expect(all.needs.at(-1)).toMatchObject({
      title: 'Settle 3 other calls with an unknown effect',
      to: '/calls?state=unknown',
    });
    const cut = find({ unknown: { items: many, has_more: true, next_cursor: 'x' } });
    expect(cut.more).toBe(true);
    expect(cut.needs.at(-1)?.title).toContain('more than 3 other calls');
  });

  it('counts only reviews with time left, and says which of them this person can decide', () => {
    const reviews = [review('1', 3, true), review('2', 1), review('3', -1, true)];
    expect(find({ reviews }).needs[0]).toMatchObject({
      time: { span: '1 min', words: 'until the first expires' },
      title: '2 requests wait for a reviewer',
      who: 'You can decide 1 of them',
    });
    expect(find({ reviews: [review('2', 1)] }).needs[0]).toMatchObject({
      title: '1 request waits for a reviewer',
      who: 'Needs a reviewer. Operators cannot approve.',
    });
    expect(find({ reviews: [review('3', -1)] }).needs).toEqual([]);
  });

  it('does not say that nothing waits when the list of reviews is full', () => {
    const decided = (count: number) =>
      Array.from({ length: count }, (_, index) => ({
        ...review(String(index), 3),
        state: 'approved' as const,
      }));
    const full = find({ reviews: decided(100) });
    expect(full.needs).toMatchObject([{ key: 'reviews', to: '/approvals' }]);
    expect(full.clear.map((each) => each.label)).not.toContain('Reviews');
    const short = find({ reviews: decided(99) });
    expect(short.needs).toEqual([]);
    expect(short.clear.map((each) => each.label)).toContain('Reviews');
  });

  it('lists a token that ends soon and an agent that has none', () => {
    const mcp = {
      id: 'm',
      kind: 'mcp_client' as const,
      hint: 'x',
      expires_at: null,
      renewable_until: null,
      state: 'active' as const,
    };
    const renewing = (minutes: number) => {
      const one = agent('renewing', 30);
      const [token] = one.credentials;
      return { ...one, credentials: token ? [{ ...token, renewable_until: at(minutes) }] : [] };
    };
    expect(find({ agents: [renewing(5000)] }).needs).toEqual([]);
    expect(find({ agents: [renewing(200)] }).needs[0]?.title).toBe('Replace the token of renewing');
    const agents = [
      agent('later', 241),
      agent('soon', 239),
      agent('never', null),
      agent('ended', -5),
      agent('off', null, { status: 'disabled' }),
      agent('mcp', null, { credentials: [mcp] }),
    ];
    const found = find({ agents });
    expect(found.needs.map((need) => [need.title, need.time?.span])).toEqual([
      ['Give never a new token', 'Now'],
      ['Give ended a new token', 'Now'],
      ['Replace the token of soon', '3 h 59 min'],
    ]);
    expect(found.clear.find((each) => each.label === 'Other credentials')?.text).toBe(
      'The next one expires in 4 h.',
    );
  });

  it('makes one line of many tokens', () => {
    const agents = [null, null, 60, 70, 80].map((left, index) => agent(`a${String(index)}`, left));
    expect(find({ agents }).needs).toMatchObject([
      { title: 'Give 5 agents a new token', time: { span: '1 h' }, to: '/agents' },
    ]);
    // An MCP client has no such end, so not every call of the agent is refused.
    const ending = [50, 60, 70, 80, 90].map((left, index) => agent(`b${String(index)}`, left));
    expect(find({ agents: ending }).needs[0]?.text).toBe(
      'After a token expires, Aegis refuses every call with it.',
    );
  });

  it('shows how far a new installation is', () => {
    const disabled = health(
      { dispatch: { status: 'disabled', since: null, reason: null } },
      { status: 'none', verified_seq: null, reported_at: null },
    );
    const empty = find({ health: disabled, agents: [] });
    expect(empty.needs).toEqual([]);
    expect(empty.setup).toEqual({ connected: false, registered: false, permitted: false });

    const verdict = { decision: 'require_approval', rule: 'r', reason: 'x' };
    const access = [{ integration: 'i', tool: 't', verdict }] as Agent['access'];
    const agents = [agent('first', 900, { last_call_at: null, access })];
    expect(find({ agents }).setup).toEqual({ connected: true, registered: true, permitted: true });
    // Once an agent has called, both are faults: nothing is sent and nobody checks.
    expect(keys({ health: disabled })).toEqual(['dispatch', 'verifier']);
  });

  it.each(['frozen', 'awaiting_checkpoint'])(
    'does not know whether a target is connected while dispatch is %s',
    (status) => {
      const closed = health({ dispatch: { status, since: at(-3), reason: null } });
      const { setup, clear } = find({ health: closed, agents: [] });
      expect(setup?.connected).toBeNull();
      expect(clear.map((each) => each.label)).not.toContain('Integrations');
    },
  );

  it('says that a verifier never reported', () => {
    const never = health({}, { status: 'none', verified_seq: null, reported_at: null });
    const found = find({ health: never });
    expect(found.needs).toMatchObject([
      { key: 'verifier', title: 'Start the independent verifier' },
    ]);
    expect(found.clear.map((each) => each.label)).not.toContain('Evidence');
  });

  it('makes one line of many outdated integrations', () => {
    const outdated = (count: number, unknown = 0) =>
      health({
        outdated_integrations: Array.from({ length: count }, (_, index) => ({
          id: `i${String(index)}`,
          target_label: `Target ${String(index)}`,
          tool_set: index < unknown ? ('unknown' as const) : ('older' as const),
        })),
      });
    expect(find({ health: outdated(4) }).needs).toHaveLength(4);
    expect(find({ health: outdated(5) }).needs).toMatchObject([
      { title: 'Bring the tools of 5 integrations up to date', to: '/integrations' },
    ]);
    // With an older set only new tools are off. With an unknown one nothing is sent.
    const text = (unknown: number) => find({ health: outdated(5, unknown) }).needs[0]?.text;
    expect(text(0)).toBe(
      'Their new or changed tools stay off until someone runs aegis admin apply.',
    );
    expect(text(2)).toBe('Aegis sends nothing to 2 of them until someone runs aegis admin apply.');
    expect(text(5)).toBe(
      'Aegis sends nothing to any of them until someone runs aegis admin apply.',
    );
  });

  it('claims nothing about a source that this person may not read', () => {
    const { needs, clear } = find({ reviews: null, agents: null, unknown: null });
    expect(needs).toEqual([]);
    expect(clear.map((each) => each.label)).toEqual(['Dispatch', 'Evidence', 'Integrations']);
  });

  it('does not report a late verifier as checked', () => {
    const late = find({ health: health({}, { status: 'stale', reported_at: at(-25) }) });
    expect(late.needs).toMatchObject([{ key: 'verifier', time: { span: '25 min' } }]);
    expect(late.clear.map((each) => each.label)).not.toContain('Evidence');
  });

  it('shows control characters in names', () => {
    const { needs } = find({ unknown: calls(lost('9', 1, { agent: 'ops\u202Etxt' })) });
    expect(needs[0]?.title).toContain('ops\\u{202E}txt');
  });
});

describe('checks that failed', () => {
  const gap = (what: string, loadedAt: number | null, cause = 'Aegis did not answer') => ({
    what,
    cause,
    loadedAt,
  });

  it('are one line if they failed together, with the oldest time', () => {
    const joined = joinGaps([
      gap('Dispatch', 5000),
      gap('Open reviews', 3000),
      gap('Agents', 4000),
    ]);
    expect(joined).toEqual([gap('Dispatch, open reviews, agents', 3000)]);
  });

  it('stay apart if the cause or the time differs', () => {
    const gaps = [
      gap('Dispatch', 60_000),
      gap('Open reviews', 30_000),
      gap('Agents', null),
      gap('Unknown effects', 60_000, 'Aegis has not answered yet'),
    ];
    expect(joinGaps(gaps)).toEqual(gaps);
    expect(joinGaps([gap('Dispatch', null), gap('Agents', null)])).toEqual([
      gap('Dispatch, agents', null),
    ]);
  });
});
