import { describe, expect, it } from 'vitest';
import type { Agent, Approval, CallSummary, Health, Me } from '../../api/types.ts';
import { findNeeds, type Sources } from './attention.ts';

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

  it('says once that a mismatch froze dispatch', () => {
    const frozen = { status: 'frozen', since: at(-90), reason: null };
    const both = find({ health: health({ dispatch: frozen }, { status: 'mismatch' }) });
    expect(both.needs).toHaveLength(1);
    expect(both.needs[0]).toMatchObject({ key: 'mismatch', time: { span: '1 h' } });
    expect(both.needs[0]?.text).toContain('No call leaves Aegis');
    // The freeze stays after the verifier is satisfied again.
    expect(keys({ health: health({ dispatch: frozen }) })).toEqual(['dispatch']);
  });

  it('never calls a dispatch status open that it does not know', () => {
    const later = find({
      health: health({ dispatch: { status: 'paused', since: null, reason: null } }),
    });
    expect(later.needs[0]?.text).toContain('Do not assume that calls reach their targets');
    expect(later.clear.map((each) => each.label)).not.toContain('Dispatch');
  });

  it('leads each unknown effect to its call, and names who can settle it', () => {
    const change = { unknown: calls(lost('9', 12)) };
    expect(find(change).needs[0]).toMatchObject({
      tone: 'alarm',
      time: { span: '12 min', words: 'without an answer' },
      title: 'Settle whether resolver-bot closed INC-9',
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

  it('lists a token that ends soon and an agent that has none', () => {
    const mcp = {
      id: 'm',
      kind: 'mcp_client' as const,
      hint: 'x',
      expires_at: null,
      state: 'active' as const,
    };
    const agents = [
      agent('later', 241),
      agent('soon', 110),
      agent('never', null),
      agent('ended', -5),
      agent('off', null, { status: 'disabled' }),
      agent('mcp', null, { credentials: [mcp] }),
    ];
    const found = find({ agents });
    expect(found.needs.map((need) => [need.title, need.time.span])).toEqual([
      ['Give never a new token', 'Now'],
      ['Give ended a new token', 'Now'],
      ['Replace the token of soon', '1 h 50 min'],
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
  });

  it('shows how far a new installation is', () => {
    const disabled = health(
      { dispatch: { status: 'disabled', since: null, reason: null } },
      { status: 'none', verified_seq: null },
    );
    const empty = find({ health: disabled, agents: [] });
    expect(empty.needs).toEqual([]);
    expect(empty.setup).toEqual({ connected: false, registered: false, permitted: false });

    const verdict = { decision: 'require_approval', rule: 'r', reason: 'x' };
    const access = [{ integration: 'i', tool: 't', verdict }] as Agent['access'];
    const agents = [agent('first', 900, { last_call_at: null, access })];
    expect(find({ agents }).setup).toEqual({ connected: true, registered: true, permitted: true });
    // Once an agent has called, a switched-off dispatch is a fault again.
    expect(keys({ health: disabled })).toEqual(['dispatch']);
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
