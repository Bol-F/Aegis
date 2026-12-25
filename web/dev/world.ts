// Synthetic data for development and browser tests. Nothing here is real, and
// nothing here is part of the production build.
import { createHash } from 'node:crypto';
import type {
  Agent,
  Approval,
  CallDetail,
  CallSummary,
  Decision,
  DryRunCall,
  EventRow,
  Feature,
  Health,
  Integration,
  Me,
  Person,
  Policy,
  PolicyChange,
  PolicyDocument,
  PolicyDryRun,
  PolicyRule,
  Problem,
  Role,
  TimelineEvent,
  Verdict,
  Verification,
} from '../src/api/types.ts';
import { ARGUMENTS, decide, differences, outlook, RESOURCE, rulesFor } from './rules.ts';

export const HOSTILE = '<img src=x onerror=alert(1)>';
/** Reverses the text after it in a careless interface. */
export const REVERSED = 'ops\u202Etxt.exe';

const ACCESS = 'access-bot';
const ONCALL = 'oncall-bot';
const PLATFORM = 'platform-team';
const ARCHIVE = 'Ticket archive';
const OTHER_TICKET = 'INC-2071';
const OTHER_LINK = `https://tickets.example.test/incidents/${OTHER_TICKET}`;

/** What the server accepts as a new name. */
export const NAME = /^[a-z][a-z0-9-]{1,62}$/;

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

/** The same name always gives the same ID, so tests can name a record. */
export function idOf(name: string): string {
  const hex = createHash('sha256').update(name).digest('hex');
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-4${hex.slice(13, 16)}-a${hex.slice(17, 20)}-${hex.slice(20, 32)}`;
}

export function iso(millis: number): string {
  return new Date(millis).toISOString().replace('Z', '000Z');
}

const allFeatures: Feature[] = [
  'events',
  'agents',
  'integrations',
  'policies',
  'health',
  'approvals',
  'reconcile',
  'mcp',
];

interface Persona {
  name: string;
  roles: Role[];
  features: Feature[];
  empty?: boolean;
  /** Some names in the data then try to break the page. Only tests ask for it. */
  hostile?: boolean;
}

/** The reader token chooses who signs in. These are labels, not secrets. */
export const personas: Record<string, Persona> = {
  'demo-analyst': { name: 'demo-analyst', roles: ['analyst'], features: allFeatures },
  'demo-operator': { name: 'demo-operator', roles: ['operator'], features: allFeatures },
  'demo-reviewer': { name: 'demo-reviewer', roles: ['reviewer'], features: allFeatures },
  'demo-developer': { name: 'demo-developer', roles: ['developer'], features: allFeatures },
  'demo-lead': { name: 'demo-lead', roles: ['analyst', 'reviewer'], features: allFeatures },
  /** Owns agents and reviews those of others, so the own calls are not the approved ones. */
  'demo-owner': { name: 'demo-reviewer', roles: ['developer', 'reviewer'], features: allFeatures },
  'demo-p1': { name: 'demo-analyst', roles: ['analyst'], features: ['events'] },
  /** An installation without reviews. Its pages ask for no number in the navigation. */
  'demo-p2': {
    name: 'demo-operator',
    roles: ['operator'],
    features: allFeatures.filter((each) => each !== 'approvals' && each !== 'reconcile'),
  },
  /** Without calls and reviews, no page has a number that a timer asks for. */
  'demo-quiet': {
    name: 'demo-operator',
    roles: ['operator'],
    features: ['agents', 'integrations', 'policies', 'health'],
  },
  'demo-empty': { name: 'demo-operator', roles: ['operator'], features: allFeatures, empty: true },
  'demo-operator-hostile': {
    name: 'demo-operator',
    roles: ['operator'],
    features: allFeatures,
    hostile: true,
  },
  'demo-reviewer-hostile': {
    name: 'demo-reviewer',
    roles: ['reviewer'],
    features: allFeatures,
    hostile: true,
  },
  'demo-lead-hostile': {
    name: 'demo-lead',
    roles: ['analyst', 'reviewer'],
    features: allFeatures,
    hostile: true,
  },
};

export type StoredEvent = Omit<TimelineEvent, 'verified'>;
export type StoredCall = Omit<CallDetail, 'events' | 'verification' | 'can_reconcile'>;
export type StoredApproval = Omit<
  Approval,
  'can_vote' | 'cannot_vote_reason' | 'call_state' | 'call_reason'
> & {
  blocked: string | null;
  version: number;
};

type Step = [kind: string, afterMs: number, change?: Partial<StoredEvent>];

interface CallSpec {
  name: string;
  agent: string;
  tool?: 'incident.close' | 'incident.get';
  resource: string;
  agoMs: number;
  decision: Decision;
  state: string;
  reason: string;
  rule?: string | null;
  steps: Step[];
  receipt?: string;
  effect?: string;
  approval?: Partial<StoredApproval> & { state: Approval['state'] };
}

const people: Person[] = [
  ['demo-operator', 'operator'],
  ['demo-reviewer', 'reviewer'],
  ['demo-analyst', 'analyst'],
  ['demo-developer', 'developer'],
  ['ticket-team', 'developer'],
  [PLATFORM, 'developer'],
].map(([name = '', role = '']) => ({
  id: idOf(`person:${name}`),
  display_name: name,
  roles: [role],
  status: 'active',
}));

const agentOwners: [name: string, owner: string][] = [
  ['triage-bot', 'demo-developer'],
  ['resolver-bot', 'ticket-team'],
  ['report-bot', 'demo-developer'],
  ['retired-bot', 'ticket-team'],
  [ACCESS, PLATFORM],
  // Its review tells this person that owners cannot review.
  [ONCALL, 'demo-reviewer'],
];

const hostileNames = new Map([
  [ACCESS, HOSTILE],
  [idOf(`agent:${ACCESS}`), idOf(`agent:${HOSTILE}`)],
  [ONCALL, REVERSED],
  [idOf(`agent:${ONCALL}`), idOf(`agent:${REVERSED}`)],
  [PLATFORM, HOSTILE],
  [ARCHIVE, HOSTILE],
  [OTHER_TICKET, HOSTILE],
  // Not a web address, so the interface must not turn it into a link.
  [OTHER_LINK, 'javascript:alert(1)'],
]);

/** The same data, with the names of the test for hostile text if someone asks for them. */
function named<T>(value: T, hostile = false): T {
  if (!hostile) return value;
  return JSON.parse(JSON.stringify(value), (_key, each: unknown) =>
    typeof each === 'string' ? (hostileNames.get(each) ?? each) : each,
  ) as T;
}

function rule(
  id: string,
  agent: string,
  tool: string,
  effect: Decision,
  reason: string,
): PolicyRule {
  return {
    id,
    kind: 'exact',
    agent_id: idOf(`agent:${agent}`),
    integration_id: idOf('integration:lab-tickets'),
    tool,
    effect,
    reason,
  };
}

const blockClose = rule('block-close', 'triage-bot', 'incident.close', 'deny', 'close_forbidden');
const triageRead = rule('triage-read', 'triage-bot', 'incident.get', 'allow', 'triage_reads');
const reportRead = rule('report-read', 'report-bot', 'incident.get', 'allow', 'report_reads');
const reviewClose = [
  ['review-close', 'resolver-bot'],
  ['oncall-close', ONCALL],
  ['access-close', ACCESS],
].map(([id = '', agent = '']) =>
  rule(id, agent, 'incident.close', 'require_approval', 'close_needs_review'),
);

function policyDocument(rules: PolicyRule[]): PolicyDocument {
  return { schema: 'policy/v1', id: 'lab-default', rules };
}

const revisions: PolicyRule[][] = [
  [blockClose],
  [blockClose, triageRead],
  [
    blockClose,
    { ...triageRead, reason: 'triage_reads' },
    rule('resolver-read', 'resolver-bot', 'incident.get', 'allow', 'resolver_reads'),
  ],
  [blockClose, triageRead, reportRead, ...reviewClose],
];

const reach: Record<Decision, number> = { deny: 0, require_approval: 1, allow: 2 };

const denied: Step[] = [['call.denied', 9]];
const read: Step[] = [
  ['call.permitted', 12],
  ['call.succeeded', 190],
];
const approved: Step[] = [
  ['approval.requested', 14],
  ['approval.granted', 48_000],
];

const close = { tool: 'incident.close' as const };
const review = { ...close, agent: 'resolver-bot', rule: 'review-close' };

function specs(): CallSpec[] {
  return [
    {
      ...close,
      name: 'denied',
      agent: 'triage-bot',
      resource: 'INC-1042',
      agoMs: 38_000,
      decision: 'deny',
      state: 'denied',
      reason: 'close_forbidden',
      rule: 'block-close',
      steps: denied,
    },
    {
      name: 'dispatching',
      agent: 'report-bot',
      resource: 'INC-2077',
      agoMs: 3_000,
      decision: 'allow',
      state: 'dispatching',
      reason: 'report_reads',
      rule: 'report-read',
      steps: [['call.permitted', 11]],
    },
    {
      ...review,
      name: 'unknown',
      resource: 'INC-1987',
      agoMs: 14 * MINUTE,
      decision: 'allow',
      state: 'unknown',
      reason: 'outcome_unknown',
      steps: [
        ...approved,
        ['approval.consumed', 61_000],
        ['call.permitted', 61_002],
        ['call.unknown', 91_400],
      ],
      approval: { state: 'consumed', reviewer: 'demo-reviewer', vote_reason: 'matches_ticket' },
    },
    {
      ...review,
      name: 'pending',
      resource: 'INC-2048',
      agoMs: 40_000,
      decision: 'require_approval',
      state: 'pending',
      reason: 'approval_required',
      steps: [['approval.requested', 14]],
      approval: { state: 'pending' },
    },
    {
      ...review,
      name: 'pending-soon',
      resource: 'INC-2051',
      agoMs: 205_000,
      decision: 'require_approval',
      state: 'pending',
      reason: 'approval_required',
      steps: [['approval.requested', 13]],
      approval: { state: 'pending' },
    },
    {
      ...review,
      name: 'pending-own',
      agent: ONCALL,
      rule: 'oncall-close',
      resource: 'INC-2060',
      agoMs: 22_000,
      decision: 'require_approval',
      state: 'pending',
      reason: 'approval_required',
      steps: [['approval.requested', 12]],
      approval: { state: 'pending', blocked: 'owner_cannot_review' },
    },
    {
      ...review,
      name: 'pending-hostile',
      agent: ACCESS,
      rule: 'access-close',
      resource: OTHER_TICKET,
      agoMs: 9_000,
      decision: 'require_approval',
      state: 'pending',
      reason: 'approval_required',
      steps: [['approval.requested', 15]],
      approval: {
        state: 'pending',
        ticket_url: OTHER_LINK,
      },
    },
    {
      ...review,
      name: 'approved',
      resource: 'INC-2039',
      agoMs: 95_000,
      decision: 'require_approval',
      state: 'approved',
      reason: 'approval_required',
      steps: approved,
      approval: { state: 'approved', reviewer: 'demo-reviewer', vote_reason: 'matches_ticket' },
    },
    {
      ...review,
      name: 'closed',
      resource: 'INC-2012',
      agoMs: 26 * MINUTE,
      decision: 'allow',
      state: 'succeeded',
      reason: 'completed',
      receipt: 'rcpt-7f31c0',
      steps: [
        ...approved,
        ['approval.consumed', 62_000],
        ['call.permitted', 62_002],
        ['call.succeeded', 62_360],
      ],
      approval: {
        state: 'consumed',
        reviewer: 'demo-reviewer',
        vote_reason: 'verified_with_requester',
      },
    },
    {
      ...review,
      name: 'conflict',
      resource: 'INC-1999',
      agoMs: 44 * MINUTE,
      decision: 'allow',
      state: 'failed',
      reason: 'target_conflict',
      steps: [
        ...approved,
        ['approval.consumed', 70_000],
        ['call.permitted', 70_002],
        ['call.failed', 70_250],
      ],
      approval: { state: 'consumed', reviewer: 'demo-reviewer', vote_reason: 'matches_ticket' },
    },
    {
      ...review,
      name: 'rejected',
      resource: 'INC-2003',
      agoMs: 52 * MINUTE,
      decision: 'require_approval',
      state: 'rejected',
      reason: 'approval_rejected',
      steps: [
        ['approval.requested', 14],
        ['approval.rejected', 71_000],
      ],
      approval: { state: 'rejected', reviewer: 'demo-reviewer', vote_reason: 'wrong_target' },
    },
    {
      ...review,
      name: 'expired',
      resource: 'INC-1990',
      agoMs: 65 * MINUTE,
      decision: 'require_approval',
      state: 'expired',
      reason: 'approval_expired',
      steps: [
        ['approval.requested', 14],
        ['approval.expired', 303_000],
      ],
      approval: { state: 'expired' },
    },
    {
      ...review,
      name: 'invalidated',
      resource: 'INC-1981',
      agoMs: 80 * MINUTE,
      decision: 'require_approval',
      state: 'invalidated',
      reason: 'approval_invalidated',
      steps: [
        ['approval.requested', 14],
        ['approval.invalidated', 130_000],
      ],
      approval: { state: 'invalidated' },
    },
    {
      ...review,
      name: 'late',
      resource: 'INC-1978',
      agoMs: 96 * MINUTE,
      decision: 'allow',
      state: 'failed',
      reason: 'dispatch_expired',
      steps: [
        ...approved,
        ['approval.consumed', 80_000],
        ['call.permitted', 80_002],
        ['call.failed', 92_400],
      ],
      approval: { state: 'consumed', reviewer: 'demo-reviewer', vote_reason: 'matches_ticket' },
    },
    {
      ...review,
      name: 'reconciled',
      resource: 'INC-1950',
      agoMs: 3 * HOUR,
      decision: 'allow',
      state: 'reconciled',
      reason: 'effect_confirmed',
      effect: 'effect_confirmed',
      receipt: 'rcpt-51aa09',
      steps: [
        ...approved,
        ['approval.consumed', 60_000],
        ['call.permitted', 60_002],
        ['call.unknown', 90_300],
        ['call.reconciled', 11 * MINUTE, { actor: 'demo-operator', actor_type: 'person' }],
      ],
      approval: { state: 'consumed', reviewer: 'demo-reviewer', vote_reason: 'matches_ticket' },
    },
    {
      ...review,
      name: 'reconciled-none',
      resource: 'INC-1949',
      agoMs: 4 * HOUR,
      decision: 'allow',
      state: 'reconciled',
      reason: 'no_effect',
      effect: 'no_effect',
      receipt: 'rcpt-51aa02',
      steps: [
        ...approved,
        ['approval.consumed', 60_000],
        ['call.permitted', 60_002],
        ['call.unknown', 90_300],
        ['call.reconciled', 9 * MINUTE, { actor: 'demo-operator', actor_type: 'person' }],
      ],
      approval: { state: 'consumed', reviewer: 'demo-reviewer', vote_reason: 'matches_ticket' },
    },
    {
      name: 'read',
      agent: 'triage-bot',
      resource: 'INC-1042',
      agoMs: 51_000,
      decision: 'allow',
      state: 'succeeded',
      reason: 'completed',
      rule: 'triage-read',
      steps: read,
    },
    {
      name: 'abandoned',
      agent: 'report-bot',
      resource: 'INC-1700',
      agoMs: 2 * HOUR,
      decision: 'allow',
      state: 'abandoned',
      reason: 'interrupted',
      rule: 'report-read',
      steps: [
        ['call.permitted', 11],
        ['call.abandoned', 33_000],
      ],
    },
    {
      name: 'hostile',
      agent: ACCESS,
      resource: OTHER_TICKET,
      agoMs: 12_000,
      decision: 'deny',
      state: 'denied',
      reason: 'no_grant',
      rule: null,
      steps: denied,
    },
    {
      name: 'reversed',
      agent: ONCALL,
      resource: 'INC-3001',
      agoMs: 75_000,
      decision: 'deny',
      state: 'denied',
      reason: 'no_grant',
      rule: null,
      steps: denied,
    },
  ];
}

function filler(index: number): CallSpec {
  const kinds: Pick<
    CallSpec,
    'agent' | 'tool' | 'decision' | 'state' | 'reason' | 'rule' | 'steps'
  >[] = [
    {
      agent: 'triage-bot',
      tool: 'incident.get',
      decision: 'allow',
      state: 'succeeded',
      reason: 'completed',
      rule: 'triage-read',
      steps: read,
    },
    {
      agent: 'report-bot',
      tool: 'incident.get',
      decision: 'allow',
      state: 'succeeded',
      reason: 'completed',
      rule: 'report-read',
      steps: read,
    },
    {
      agent: 'triage-bot',
      tool: 'incident.close',
      decision: 'deny',
      state: 'denied',
      reason: 'close_forbidden',
      rule: 'block-close',
      steps: denied,
    },
    {
      agent: 'report-bot',
      tool: 'incident.get',
      decision: 'allow',
      state: 'failed',
      reason: 'target_not_found',
      rule: 'report-read',
      steps: [
        ['call.permitted', 11],
        ['call.failed', 95],
      ],
    },
    {
      agent: 'resolver-bot',
      tool: 'incident.get',
      decision: 'deny',
      state: 'denied',
      reason: 'no_grant',
      rule: null,
      steps: denied,
    },
  ];
  const kind = kinds[(index * 7 + Math.floor(index / 3)) % kinds.length] ?? kinds[0];
  if (!kind) throw new Error('No filler');
  return {
    ...kind,
    name: `filler-${String(index)}`,
    resource: `INC-${String(1100 + ((index * 37) % 800))}`,
    agoMs: 5 * MINUTE + index * 11.3 * MINUTE,
  };
}

export class World {
  readonly me: Me;
  readonly people: Person[];
  readonly agents: Agent[];
  readonly integrations: Integration[];
  readonly policies: Policy[] = [];
  readonly calls = new Map<string, StoredCall>();
  readonly approvals = new Map<string, StoredApproval>();
  readonly events: StoredEvent[] = [];
  readonly startedAt: number;
  verification: Verification;
  /** Only a closed dispatch has a time and a reason. */
  dispatch: Health['dispatch'] = { status: 'open', since: null, reason: null };
  outdated: Health['outdated_integrations'] = [];
  ready = true;
  /** How many events one page of the feed examines, as in internal/postgres/feed.go. */
  feedWindow = 50_000;
  readonly #tampered = new Set<string>();
  #versions = new Map<string, number>();
  #additions = 0;

  constructor(persona: Persona, csrfToken: string, now: number) {
    this.startedAt = now - 9 * HOUR;
    this.me = {
      person_id: idOf(`person:${persona.name}`),
      display_name: persona.name,
      tenant: 'lab',
      roles: persona.roles,
      demo: true,
      features: persona.features,
      csrf_token: csrfToken,
      session_expires_at: iso(now + 8 * HOUR),
    };
    this.people = named(people, persona.hostile);
    this.integrations = persona.empty ? [] : named(integrations(), persona.hostile);
    this.agents = persona.empty
      ? []
      : named(agentOwners, persona.hostile).map(([name, owner]) => this.#agent(name, owner, now));
    revisions.slice(0, persona.empty ? 1 : undefined).forEach((rules, index) => {
      this.addPolicy(
        policyDocument(persona.empty ? [] : named(rules, persona.hostile)),
        index === 0 ? 'Offline setup' : 'demo-operator',
        now - (30 - index * 7) * HOUR,
      );
    });
    const verifier = persona.features.includes('health') && !persona.empty;
    this.verification = verifier
      ? { status: 'partial', verified_seq: '0', reported_at: iso(now - 4 * MINUTE) }
      : { status: 'none', verified_seq: null, reported_at: null };
    if (persona.empty) {
      // Without an integration no connector is active.
      this.dispatch = { status: 'disabled', since: null, reason: null };
      this.#setUp(now);
    } else this.#fill(now, persona);
  }

  // Building

  #agent(name: string, owner: string, now: number): Agent {
    const id = idOf(`agent:${name}`);
    const person = this.people.find((each) => each.display_name === owner);
    const retired = name === 'retired-bot';
    return {
      id,
      name,
      status: retired ? 'disabled' : 'active',
      owner_id: person?.id ?? '',
      owner,
      epoch: name === 'triage-bot' ? 3 : 1,
      etag: `${id.slice(0, 8)}-1`,
      created_at: iso(now - 72 * HOUR),
      last_call_at: null,
      credentials: [
        {
          id: idOf(`credential:${name}`),
          kind: 'rest_token',
          hint: idOf(`key:${name}`).replaceAll('-', '').slice(0, 16),
          expires_at: iso(now + (retired ? -40 : 15) * HOUR),
          state: retired ? 'expired' : 'active',
        },
        ...(name === 'triage-bot'
          ? [
              {
                id: idOf('credential:old'),
                kind: 'rest_token' as const,
                hint: idOf('key:old').replaceAll('-', '').slice(0, 16),
                expires_at: iso(now - 20 * HOUR),
                state: 'revoked' as const,
              },
              {
                id: idOf('credential:mcp'),
                kind: 'mcp_client' as const,
                hint: 'triage-bot-client',
                expires_at: null,
                state: 'active' as const,
              },
            ]
          : []),
      ],
      access: [],
    };
  }

  /** What a new installation has recorded before the first agent exists. */
  #setUp(now: number): void {
    const offline = { actor: null, actor_type: 'offline_operator' as const };
    this.#record('system.bootstrapped', now - 6 * MINUTE, null, offline);
    for (const _ of this.people.slice(0, 4)) {
      this.#record('membership.changed', now - 6 * MINUTE, null, offline);
    }
    this.#record('policy.published', now - 6 * MINUTE, null, { ...offline, policy_revision: 'p1' });
    this.recordAdmin('session.opened');
  }

  #fill(now: number, { features, hostile = false }: Persona): void {
    const reviews = features.includes('approvals');
    const timeline: { at: number; add: () => void }[] = [];
    const chosen = named(specs(), hostile);
    const own = chosen.find((each) => each.name === 'pending-hostile')?.approval;
    if (hostile && own) own.target_label = HOSTILE;
    const all = [...chosen, ...Array.from({ length: 90 }, (_, index) => filler(index))].filter(
      (spec) => reviews || spec.approval === undefined,
    );
    for (const spec of all) {
      const start = now - spec.agoMs;
      this.#addCall(spec, start);
      for (const [kind, after, change] of spec.steps) {
        timeline.push({
          at: start + after,
          add: () => {
            this.#record(kind, start + after, idOf(`call:${spec.name}`), change);
          },
        });
      }
    }
    const admin: [kind: string, agoMs: number, change: Partial<StoredEvent>][] = [
      [
        'system.bootstrapped',
        31 * HOUR,
        { actor: null, actor_type: 'offline_operator', safe_summary: { schema_version: 1 } },
      ],
      ['policy.published', 9 * HOUR, { actor: 'demo-operator', policy_revision: 'p4' }],
      ['agent.rotated', 7 * HOUR, { actor: 'demo-operator', agent: 'triage-bot' }],
      ['agent.disabled', 6 * HOUR, { actor: 'demo-operator', agent: 'retired-bot' }],
      [
        'request.rejected',
        20 * MINUTE,
        {
          actor: 'report-bot',
          actor_type: 'agent',
          agent: 'report-bot',
          reason: 'unknown_field',
          safe_summary: { validation_code: 'unknown_field' },
        },
      ],
      [
        'request.rejected',
        12 * MINUTE,
        {
          actor: 'report-bot',
          actor_type: 'agent',
          agent: 'report-bot',
          reason: 'idempotency_mismatch',
          safe_summary: { validation_code: 'idempotency_mismatch' },
        },
      ],
      ['session.opened', 2 * MINUTE, { actor: this.me.display_name }],
    ];
    for (const [kind, agoMs, change] of admin) {
      timeline.push({
        at: now - agoMs,
        add: () => {
          this.#record(kind, now - agoMs, null, { actor_type: 'person', ...change });
        },
      });
    }
    timeline.sort((a, b) => a.at - b.at);
    for (const entry of timeline) if (entry.at <= now) entry.add();
    if (this.verification.status !== 'none') {
      const covered = this.events.filter((event) => Date.parse(event.at) < now - 5 * MINUTE);
      this.verification.verified_seq = covered.at(-1)?.seq ?? '0';
    }
  }

  #addCall(spec: CallSpec, start: number): void {
    const id = idOf(`call:${spec.name}`);
    const tool = spec.tool ?? 'incident.get';
    const close = tool === 'incident.close';
    const agent = this.agents.find((each) => each.name === spec.agent);
    const last = spec.steps.at(-1)?.[1] ?? 0;
    // Nobody knows when an unknown effect ended. An operator who settles it ends it.
    const unfinished = ['pending', 'approved', 'dispatching', 'unknown'].includes(spec.state);
    const reserved = spec.steps.some(([kind]) => kind === 'call.permitted');
    const summary = {
      incident_id: spec.resource,
      ...(close ? { expected_version: 7, resolution: 'resolved' } : {}),
    };
    if (agent) {
      const seen = agent.last_call_at;
      if (seen === null || Date.parse(seen) < start) agent.last_call_at = iso(start);
    }
    this.calls.set(id, {
      call_id: id,
      request_id: idOf(`request:${spec.name}`),
      credential_id: idOf(`credential:${spec.agent}`),
      created_at: iso(start),
      completed_at: unfinished ? null : iso(start + last),
      state: spec.state,
      decision: spec.decision,
      reason: spec.reason,
      agent: spec.agent,
      agent_id: agent?.id ?? idOf(`agent:${spec.agent}`),
      owner: agent?.owner ?? '',
      tool,
      effect: close ? 'write' : 'read',
      resource: spec.resource,
      integration_id: 'lab-tickets',
      integration_revision: 2,
      policy_revision: 'p4',
      matched_rules: spec.rule ? [spec.rule] : [],
      safe_summary: summary,
      dispatch_reserved: reserved,
      // What an operator found is no answer of the target.
      target_receipt_ref: spec.effect ? null : (spec.receipt ?? null),
      approval_id: spec.approval ? idOf(`approval:${spec.name}`) : null,
      reconciliation: spec.effect
        ? {
            effect: spec.effect,
            receipt_ref: spec.receipt ?? '',
            by: 'demo-operator',
            at: iso(start + last),
          }
        : null,
    });
    if (spec.approval) {
      const { reviewer = null } = spec.approval;
      const approvalId = idOf(`approval:${spec.name}`);
      this.approvals.set(approvalId, {
        id: approvalId,
        call_id: id,
        etag: `${approvalId.slice(0, 8)}-1`,
        version: 1,
        created_at: iso(start),
        expires_at: iso(start + 5 * MINUTE),
        agent: spec.agent,
        owner: agent?.owner ?? '',
        tool,
        integration_id: 'lab-tickets',
        integration_revision: 2,
        target_label: 'Lab ticket service',
        ticket_url: `https://tickets.example.test/incidents/${encodeURIComponent(spec.resource)}`,
        policy_revision: 'p4',
        matched_rule: spec.rule ?? '',
        resource: spec.resource,
        facts: summary,
        vote_reason: null,
        voted_at: reviewer === null ? null : iso(start + (spec.steps[1]?.[1] ?? 0)),
        blocked: null,
        ...spec.approval,
        reviewer,
      });
    }
  }

  #record(
    kind: string,
    at: number,
    callId: string | null,
    change: Partial<StoredEvent> = {},
  ): StoredEvent {
    const call = callId === null ? undefined : this.calls.get(callId);
    const seq = String(this.events.length + 1);
    const [state, decision, reason] = this.#projected(kind, call);
    const review = kind === 'approval.granted' || kind === 'approval.rejected';
    const system = ['call.abandoned', 'approval.expired', 'approval.invalidated'];
    const causes: Record<string, object> = {
      'approval.expired': { cause: 'overdue' },
      'approval.invalidated': { cause: 'policy_changed' },
    };
    const vote = this.approvals.get(call?.approval_id ?? '')?.vote_reason ?? null;
    const event: StoredEvent = {
      seq,
      event_id: idOf(`event:${this.me.csrf_token}:${seq}`),
      at: iso(at),
      kind,
      actor: review ? 'demo-reviewer' : system.includes(kind) ? null : (call?.agent ?? null),
      actor_type: review ? 'person' : system.includes(kind) ? 'system' : 'agent',
      agent: call?.agent ?? null,
      tool: call?.tool ?? null,
      call_id: callId,
      decision,
      state,
      reason,
      policy_revision: call?.policy_revision ?? null,
      resource: call?.resource ?? null,
      request_id: system.includes(kind) ? null : idOf(`request:${kind}:${seq}`),
      credential_id:
        review || kind === 'call.reconciled' || system.includes(kind)
          ? null
          : (call?.credential_id ?? null),
      safe_summary: {
        ...call?.safe_summary,
        ...causes[kind],
        ...(review && vote !== null ? { vote_reason: vote } : {}),
      },
      ...change,
    };
    this.events.push(event);
    return event;
  }

  /** The state, the decision and the reason that an event of this kind carries. */
  #projected(
    kind: string,
    call: StoredCall | undefined,
  ): [state: string | null, decision: string | null, reason: string | null] {
    if (!call) return [null, null, null];
    const policy = this.policies.find((each) => each.revision === call.policy_revision);
    const rules = policy?.document.rules ?? [];
    const matched = rules.find((each) => each.id === call.matched_rules[0]);
    switch (kind) {
      case 'approval.requested':
        return ['pending', 'require_approval', 'approval_required'];
      case 'approval.granted':
        return ['approved', 'require_approval', 'approval_required'];
      case 'approval.rejected':
      case 'approval.expired':
      case 'approval.invalidated':
        return [kind.slice('approval.'.length), 'require_approval', kind.replace('.', '_')];
      case 'approval.consumed':
      case 'call.permitted':
        return ['dispatching', 'allow', matched?.reason ?? null];
      case 'call.unknown':
        return ['unknown', 'allow', 'outcome_unknown'];
      default:
        return [call.state, call.decision, call.reason];
    }
  }

  // Changing. Each method does what another actor or a request would do.

  recordCall(callId: string, kind: string, change?: Partial<StoredEvent>): void {
    this.#record(kind, Date.now(), callId, change);
  }

  recordAdmin(kind: string, change: Partial<StoredEvent> = {}): void {
    this.#record(kind, Date.now(), null, {
      actor: this.me.display_name,
      actor_type: 'person',
      ...change,
    });
  }

  /** The server puts the fixed code of a refusal where a decision has a reason. */
  recordRejection(agent: string, code: string): void {
    this.recordAdmin('request.rejected', {
      actor: agent,
      actor_type: 'agent',
      agent,
      reason: code,
      safe_summary: { validation_code: code },
    });
  }

  addDeniedCalls(count: number): void {
    for (let index = 0; index < count; index += 1) {
      this.#additions += 1;
      const spec: CallSpec = {
        name: `added-${String(this.#additions)}`,
        agent: 'triage-bot',
        tool: 'incident.close',
        resource: `INC-${String(5000 + this.#additions)}`,
        agoMs: 0,
        decision: 'deny',
        state: 'denied',
        reason: 'close_forbidden',
        rule: 'block-close',
        steps: denied,
      };
      this.#addCall(spec, Date.now());
      this.#record('call.denied', Date.now(), idOf(`call:${spec.name}`));
    }
  }

  /** An agent asks for a change that a person must review. */
  addReview(name: string): void {
    const spec: CallSpec = {
      ...review,
      name,
      resource: `INC-${String(7000 + this.approvals.size)}`,
      agoMs: 0,
      decision: 'require_approval',
      state: 'pending',
      reason: 'approval_required',
      steps: [['approval.requested', 0]],
      approval: { state: 'pending' },
    };
    this.#addCall(spec, Date.now());
    this.#record('approval.requested', Date.now(), idOf(`call:${name}`));
  }

  touch(record: { etag: string; id: string }): void {
    const version = (this.#versions.get(record.id) ?? 1) + 1;
    this.#versions.set(record.id, version);
    record.etag = `${record.id.slice(0, 8)}-${String(version)}`;
  }

  settle(
    approval: StoredApproval,
    state: Approval['state'],
    change: Partial<StoredApproval>,
  ): void {
    Object.assign(approval, { state, ...change });
    this.touch(approval);
    const call = this.calls.get(approval.call_id);
    if (!call || state === 'pending' || state === 'consumed') return;
    call.state = state;
    call.reason = state === 'approved' ? 'approval_required' : `approval_${state}`;
    const kind = state === 'approved' ? 'approval.granted' : `approval.${state}`;
    if (state !== 'approved') call.completed_at = iso(Date.now());
    this.recordCall(call.call_id, kind, change.reviewer ? { actor: change.reviewer } : {});
  }

  /** The agent came back with its approval, and the target did the change. */
  useApproval(approval: StoredApproval): void {
    const call = this.calls.get(approval.call_id);
    if (!call) return;
    this.settle(approval, 'consumed', {});
    call.decision = 'allow';
    this.recordCall(call.call_id, 'approval.consumed');
    this.recordCall(call.call_id, 'call.permitted');
    Object.assign(call, {
      state: 'succeeded',
      reason: 'completed',
      dispatch_reserved: true,
      completed_at: iso(Date.now()),
      target_receipt_ref: 'rcpt-synthetic-9',
    });
    this.recordCall(call.call_id, 'call.succeeded');
  }

  /** An operator records what a receipt shows, and that ends the call. */
  reconcile(call: StoredCall, effect: string, receipt: string, by: string): void {
    const at = iso(Date.now());
    Object.assign(call, {
      state: 'reconciled',
      reason: effect,
      completed_at: at,
      reconciliation: { effect, receipt_ref: receipt, by, at },
    });
    this.recordCall(call.call_id, 'call.reconciled', { actor: by, actor_type: 'person' });
  }

  /** Someone changed a stored event, so its signature is no longer valid. */
  tamper(callId: string, kind: string): void {
    const event = this.events.find((each) => each.call_id === callId && each.kind === kind);
    if (event) this.#tampered.add(event.seq);
  }

  /** The server closes overdue reviews itself, whatever the browser thinks. */
  sweep(): void {
    for (const approval of this.approvals.values()) {
      const open = approval.state === 'pending' || approval.state === 'approved';
      if (open && Date.parse(approval.expires_at) <= Date.now()) {
        this.settle(approval, 'expired', {});
      }
    }
  }

  /** One policy with many rules, three for each of many agents. */
  addManyRules(count: number): void {
    const now = Date.now();
    const kinds = [
      ['read', 'incident.get', 'allow', 'crew_reads'],
      ['close', 'incident.close', 'require_approval', 'close_needs_review'],
      ['stop', 'incident.close', 'deny', 'close_forbidden'],
    ] as const;
    const rules = Array.from({ length: count }, (_, index) => {
      const name = `crew-bot-${String(Math.floor(index / 3) + 1).padStart(2, '0')}`;
      if (index % 3 === 0) this.agents.push(this.#agent(name, 'ticket-team', now));
      const [short, tool, effect, reason] = kinds[index % 3] ?? kinds[0];
      return rule(`${name}-${short}`, name, tool, effect, reason);
    });
    this.addPolicy(policyDocument(rules), 'other-operator', now);
  }

  /** The active rules as policy/v2, where reading depends on the incident and has a limit. */
  addConditions(): void {
    const { document } = this.active;
    const read = { ...rule('', '', 'incident.get', 'allow', 'assigned_incidents') };
    delete read.agent_id;
    const triage = ['triage-bot', 'report-bot'].map((name) => idOf(`agent:${name}`));
    const conditional: PolicyRule = {
      ...read,
      id: 'assigned-incidents',
      kind: 'conditional@1',
      agent_group: 'triage',
      params: { resource: { in: ['INC-1042', 'INC-1043', 'INC-1044', 'INC-1045'] } },
    };
    const limit: PolicyRule = {
      ...read,
      id: 'hourly-reads',
      kind: 'limit@1',
      agent_group: 'triage',
      effect: 'deny',
      reason: 'hourly_reads',
      params: { calls: 20, per: 'hour' },
    };
    const others = document.rules.filter(
      (each) => !['triage-read', 'report-read'].includes(each.id),
    );
    const rules = [...others, conditional, limit];
    this.addPolicy(
      { ...document, schema: 'policy/v2', groups: { triage }, rules },
      'other-operator',
      Date.now(),
    );
  }

  addPolicy(document: PolicyDocument, publisher: string, at: number): Policy {
    const revision = `p${String(this.policies.length + 1)}`;
    const digest = digestOf(document);
    for (const policy of this.policies) policy.active = false;
    const policy: Policy = {
      revision,
      digest,
      publisher,
      published_at: iso(at),
      rule_count: document.rules.length,
      active: true,
      // The server uses the label itself. A client must not rely on that.
      etag: revision,
      document,
      labels: {
        agents: Object.fromEntries(this.agents.map((agent) => [agent.id, agent.name])),
        integrations: Object.fromEntries(this.integrations.map((one) => [one.uuid, one.id])),
      },
    };
    this.policies.push(policy);
    this.refreshAccess();
    return policy;
  }

  get active(): Policy {
    const policy = this.policies.find((each) => each.active);
    if (!policy) throw new Error('No active policy');
    return policy;
  }

  refreshAccess(): void {
    const { document } = this.active;
    for (const agent of this.agents) {
      agent.access = this.integrations.flatMap((integration) =>
        integration.tools.map((tool) => {
          const rules = rulesFor(document, agent.id, integration.uuid, tool.name);
          const { verdict, depends } = outlook(rules);
          const inactive: Verdict = { decision: 'deny', reason: 'agent_inactive', rule: null };
          const active = agent.status !== 'disabled';
          return {
            integration: integration.id,
            tool: tool.name,
            verdict: active ? verdict : inactive,
            depends_on_request: active && depends,
          };
        }),
      );
    }
  }

  /** What a draft changes, for every active agent and every tool. */
  compare(document: PolicyDocument): PolicyChange[] {
    return this.agents
      .filter((agent) => agent.status !== 'disabled')
      .flatMap((agent) =>
        this.integrations.flatMap((integration) =>
          integration.tools.flatMap((tool) => {
            const [before, after] = [this.active.document, document].map((each) =>
              rulesFor(each, agent.id, integration.uuid, tool.name),
            );
            const place = { agent: agent.name, integration: integration.id, tool: tool.name };
            return differences(before ?? [], after ?? []).map((each) => ({ ...place, ...each }));
          }),
        ),
      )
      .sort((a, b) => Number(b.widens) - Number(a.widens));
  }

  /** Decides the calls of every affected agent again. */
  dryRun(document: PolicyDocument): Omit<PolicyDryRun, keyof ReturnType<World['check']>> {
    const affected = [...new Set(this.compare(document).map((change) => change.agent))];
    const calls = [...this.calls.values()]
      .filter((call) => affected.includes(call.agent))
      .sort((a, b) => b.created_at.localeCompare(a.created_at));
    const decided = calls.map((call): DryRunCall & { same: boolean } => {
      const agent = this.agents.find((each) => each.name === call.agent);
      const integration = this.integrations.find((each) => each.id === call.integration_id);
      const at = Date.parse(call.created_at);
      const since = (windowMs: number) =>
        calls.filter((each) => {
          const age = at - Date.parse(each.created_at);
          const counts = each.decision !== 'deny' && each.state !== 'invalidated';
          return counts && each !== call && age >= 0 && age < windowMs && each.tool === call.tool;
        }).length;
      const request = {
        values: { [RESOURCE]: call.resource },
        calls: { minute: since(60_000), hour: since(3_600_000) },
      };
      const [before, after] = [this.active.document, document].map((each) =>
        decide(rulesFor(each, agent?.id ?? '', integration?.uuid ?? '', call.tool), request),
      ) as [Verdict, Verdict];
      return {
        call_id: call.call_id,
        at: call.created_at,
        agent: call.agent,
        integration: call.integration_id,
        tool: call.tool,
        resource: call.resource,
        state: call.state,
        reason: call.reason,
        approval_id: call.approval_id,
        before,
        after,
        widens: reach[after.decision] > reach[before.decision],
        same: before.decision === after.decision,
      };
    });
    const different = decided.filter((call) => !call.same);
    const wider = different.filter((call) => call.widens);
    const listed = [...wider, ...different.filter((call) => !call.widens)].slice(0, 100);
    return {
      agents: affected.sort().map((agent) => {
        const own = calls.filter((call) => call.agent === agent);
        return { agent, examined: own.length, since: own.at(-1)?.created_at ?? null };
      }),
      same: decided.length - different.length,
      stricter: different.length - wider.length,
      wider: wider.length,
      calls: listed.map(({ same: _same, ...call }) => call),
      omitted: different.length - listed.length,
    };
  }

  /** What both checks of a draft say first. */
  check(document: PolicyDocument) {
    const problems = this.problems(document);
    const { revision, etag } = this.active;
    return {
      valid: problems.length === 0,
      problems,
      digest: problems.length === 0 ? digestOf(document) : null,
      compared_with: { revision, etag },
    };
  }

  problems(document: PolicyDocument): Problem[] {
    const found: Problem[] = [];
    const seen = new Set<string>();
    const newer = document.schema === 'policy/v2';
    if (!newer && document.schema !== 'policy/v1') {
      found.push({ path: 'schema', code: 'invalid_value' });
    }
    if (!NAME.test(document.id)) found.push({ path: 'id', code: 'invalid_value' });
    // A forgotten list must not become a policy that denies everything.
    if (!Array.isArray(document.rules) || document.rules.length > (newer ? 200 : 100)) {
      return [...found, { path: 'rules', code: 'invalid_value' }];
    }
    for (const [name, members] of Object.entries(document.groups ?? {})) {
      if (members.some((id) => !this.agents.some((agent) => agent.id === id))) {
        found.push({ path: `groups.${name}`, code: 'unknown_agent' });
      }
    }
    document.rules.forEach((each, index) => {
      const add = (field: string, code: string) => {
        found.push({ path: `rules[${String(index)}].${field}`, code });
      };
      if (seen.has(each.id)) add('id', 'duplicate_rule_id');
      seen.add(each.id);
      if (!newer && each.kind !== 'exact') add('kind', 'unknown_kind');
      if (each.agent_group !== undefined) {
        if (!document.groups?.[each.agent_group]) add('agent_group', 'unknown_group');
      } else if (!this.agents.some((agent) => agent.id === each.agent_id)) {
        add('agent_id', 'unknown_agent');
      }
      for (const name of Object.keys(each.params?.arguments ?? {})) {
        if (!ARGUMENTS.includes(name)) add(`params.arguments.${name}`, 'unknown_argument');
      }
      const integration = this.integrations.find((one) => one.uuid === each.integration_id);
      if (!integration) {
        add('integration_id', 'unknown_integration');
        return;
      }
      const tool = integration.tools.find((one) => one.name === each.tool);
      if (!tool) add('tool', 'unknown_tool');
      else if (reach[each.effect] > reach[tool.minimum_decision]) {
        add('effect', 'below_minimum_decision');
      }
      if (['no_grant', 'agent_inactive', 'completed', 'condition_unclear'].includes(each.reason)) {
        add('reason', 'reserved_reason');
      }
    });
    return found;
  }

  // Reading

  verified(event: { seq: string }): boolean {
    const through = this.verification.verified_seq;
    return (
      this.verification.status !== 'mismatch' &&
      !this.#tampered.has(event.seq) &&
      through !== null &&
      Number(event.seq) <= Number(through)
    );
  }

  owns(agentName: string | null): boolean {
    return this.agents.some(
      (agent) => agent.name === agentName && agent.owner === this.me.display_name,
    );
  }

  callDetail(call: StoredCall): CallDetail {
    const events = this.events
      .filter((event) => event.call_id === call.call_id)
      .map((event) => ({ ...event, verified: this.verified(event) }));
    const { verification } = this;
    const covered = events.every((event) => event.verified);
    // One bad event is enough. The others keep what they prove by themselves.
    const status = events.some((event) => this.#tampered.has(event.seq))
      ? 'mismatch'
      : verification.status === 'partial' && covered
        ? 'verified'
        : verification.status;
    return {
      ...call,
      can_reconcile: call.state === 'unknown' && this.me.roles.includes('operator'),
      verification: { ...verification, status },
      events,
    };
  }

  /** What the list of calls shows of one call. */
  callSummary(call: StoredCall): CallSummary {
    const sent = this.events.find(
      (event) => event.call_id === call.call_id && event.kind === 'call.permitted',
    );
    return {
      call_id: call.call_id,
      created_at: call.created_at,
      dispatched_at: sent?.at ?? null,
      completed_at: call.completed_at,
      state: call.state,
      reason: call.reason,
      decision: call.decision,
      agent: call.agent,
      owner: call.owner,
      tool: call.tool,
      effect: call.effect,
      resource: call.resource,
      integration_id: call.integration_id,
      approval_id: call.approval_id,
    };
  }

  approvalView(stored: StoredApproval): Approval {
    const { blocked, version: _version, ...approval } = stored;
    const call = this.calls.get(approval.call_id);
    const { roles } = this.me;
    const reason = !roles.includes('reviewer')
      ? roles.includes('operator')
        ? 'operator_cannot_review'
        : 'forbidden'
      : blocked;
    const closed: Partial<Record<Approval['state'], string>> = {
      expired: 'approval_expired',
      invalidated: 'invalidated',
    };
    const open = approval.state === 'pending';
    return {
      ...approval,
      call_state: call?.state ?? '',
      call_reason: call?.reason ?? '',
      can_vote: open && reason === null,
      cannot_vote_reason: open ? reason : (closed[approval.state] ?? 'already_decided'),
    };
  }

  health(): Health {
    const states = [...this.calls.values()].map((call) => call.state);
    const count = (state: string) => states.filter((each) => each === state).length;
    const last = this.events.at(-1);
    return {
      ready: this.ready,
      started_at: iso(this.startedAt),
      dispatch: this.dispatch,
      outdated_integrations: this.outdated,
      evidence: {
        last_seq: last?.seq ?? '0',
        last_event_at: last?.at ?? null,
        verification: this.verification,
      },
      calls: {
        unknown: count('unknown'),
        dispatching: count('dispatching'),
        pending_review: count('pending'),
      },
      latency_ms: {
        samples: states.length,
        gateway: { p50: 7.8, p95: 16.4, p99: 23.9 },
        target: { p50: 148.2, p95: 402.7, p99: 1210.5 },
      },
      counters: {
        unauthenticated: 3,
        invalid_host: 1,
        body_refused: 0,
        rate_limited: 0,
        overloaded: 0,
        storage_unavailable: 0,
        commit_uncertain: 0,
        policy_unavailable: 0,
        unexpected_permit: 0,
        rejection_not_logged: 0,
        sign_in_failed: 2,
        dispatch_refused: 0,
        // It counts every lost answer since the start, also the settled ones.
        outcome_unknown: this.events.filter((event) => event.kind === 'call.unknown').length,
        completion_unwritten: 0,
        sweep_failed: 0,
        token_unverifiable: 0,
      },
    };
  }
}

function integrations(): Integration[] {
  return [
    {
      id: 'lab-tickets',
      uuid: idOf('integration:lab-tickets'),
      revision: 2,
      connector: 'tickets@1',
      dispatch_enabled: true,
      target_label: 'Lab ticket service',
      read_credential: 'configured',
      write_credential: 'configured',
      tool_set: 'current',
      tools: [
        {
          name: 'incident.close',
          effect: 'write',
          minimum_decision: 'require_approval',
          dispatch_enabled: true,
        },
        {
          name: 'incident.get',
          effect: 'read',
          minimum_decision: 'allow',
          dispatch_enabled: true,
        },
      ],
      mcp: {
        url: 'https://aegis.example.test/mcp',
        issuer: 'https://identity.example.test/realms/lab',
        scope: 'tools:read',
        protocol_version: '2026-07-28',
        tools: ['incident.get'],
      },
    },
    {
      id: 'archive-tickets',
      uuid: idOf('integration:archive-tickets'),
      revision: 1,
      connector: 'disabled@1',
      dispatch_enabled: false,
      target_label: ARCHIVE,
      read_credential: 'missing',
      write_credential: 'not_required',
      tool_set: 'none',
      tools: [
        {
          name: 'incident.get',
          effect: 'read',
          minimum_decision: 'allow',
          dispatch_enabled: false,
        },
      ],
      mcp: null,
    },
  ];
}

export function eventRow(event: StoredEvent): EventRow {
  const {
    request_id: _request,
    credential_id: _credential,
    safe_summary: _summary,
    ...row
  } = event;
  return row;
}

/** The same for every spelling of the same document. */
function digestOf(document: PolicyDocument): string {
  const canonical = (value: unknown): unknown =>
    Array.isArray(value)
      ? value.map(canonical)
      : typeof value === 'object' && value !== null
        ? Object.fromEntries(
            Object.entries(value)
              .sort(([a], [b]) => (a < b ? -1 : 1))
              .map(([name, each]) => [name, canonical(each)]),
          )
        : value;
  return createHash('sha256')
    .update(JSON.stringify(canonical(document)))
    .digest('hex');
}
