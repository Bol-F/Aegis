// These types follow contracts/rest/management.v1.yaml. Fields that the server
// may extend later stay `string`, and the screens show unknown values as text.

export type Role = 'analyst' | 'developer' | 'reviewer' | 'operator';

export type Feature =
  'events' | 'agents' | 'integrations' | 'policies' | 'health' | 'approvals' | 'reconcile' | 'mcp';

export type Decision = 'deny' | 'allow' | 'require_approval';

export type SignInMethod = 'reader_token' | 'oidc';

export interface SessionInfo {
  methods: SignInMethod[];
  demo: boolean;
}

export interface Me {
  person_id: string;
  display_name: string;
  tenant: string;
  roles: Role[];
  demo: boolean;
  features: Feature[];
  csrf_token: string;
  session_expires_at: string;
}

export interface EventRow {
  seq: string;
  event_id: string;
  at: string;
  kind: string;
  actor: string | null;
  actor_type: 'agent' | 'person' | 'offline_operator' | 'system' | 'verifier';
  agent: string | null;
  tool: string | null;
  call_id: string | null;
  decision: string | null;
  state: string | null;
  reason: string | null;
  policy_revision: string | null;
  resource: string | null;
}

export interface EventPage {
  items: EventRow[];
  next_after_seq: string;
  next_before_seq: string | null;
  has_more: boolean;
}

export interface EventQuery {
  after_seq?: string;
  before_seq?: string;
  limit?: number;
  from?: string;
  to?: string;
  agent?: string;
  tool?: string;
  call_id?: string;
  decision?: string;
}

export type SafeFields = Record<string, unknown>;

export interface TimelineEvent extends EventRow {
  request_id: string | null;
  credential_id: string | null;
  safe_summary: SafeFields;
  verified: boolean;
}

export interface Verification {
  status: 'none' | 'verified' | 'partial' | 'stale' | 'mismatch' | 'unavailable';
  verified_seq: string | null;
  reported_at: string | null;
}

export type ReconcileEffect = 'effect_confirmed' | 'no_effect';

export interface Reconciliation {
  effect: string;
  receipt_ref: string;
  by: string;
  at: string;
}

export interface CallDetail {
  call_id: string;
  request_id: string;
  /** The agent token, or the binding of the MCP client, that made the call. */
  credential_id: string;
  created_at: string;
  completed_at: string | null;
  state: string;
  decision: string;
  reason: string;
  agent: string;
  agent_id: string;
  owner: string;
  tool: string;
  effect: 'read' | 'write';
  resource: string;
  integration_id: string;
  integration_revision: number;
  policy_revision: string;
  matched_rules: string[];
  safe_summary: SafeFields;
  dispatch_reserved: boolean;
  target_receipt_ref: string | null;
  approval_id: string | null;
  reconciliation: Reconciliation | null;
  can_reconcile: boolean;
  verification: Verification;
  events: TimelineEvent[];
}

/** The state of a call as it is now. */
export type CallState =
  | 'denied'
  | 'dispatching'
  | 'succeeded'
  | 'failed'
  | 'abandoned'
  | 'unknown'
  | 'pending'
  | 'approved'
  | 'rejected'
  | 'expired'
  | 'invalidated'
  | 'reconciled';

export interface CallSummary {
  call_id: string;
  created_at: string;
  /** null means that nothing was sent. */
  dispatched_at: string | null;
  completed_at: string | null;
  state: string;
  reason: string;
  decision: string;
  agent: string;
  owner: string;
  tool: string;
  effect: 'read' | 'write';
  resource: string;
  integration_id: string;
  approval_id: string | null;
}

export interface CallPage {
  items: CallSummary[];
  next_cursor: string | null;
  has_more: boolean;
}

export interface CallQuery {
  state: CallState;
  order?: 'newest' | 'oldest';
  limit?: number;
  cursor?: string;
}

export interface Verdict {
  decision: Decision;
  reason: string;
  rule: string | null;
}

export interface Credential {
  id: string;
  kind: 'rest_token' | 'mcp_client';
  hint: string;
  expires_at: string | null;
  /** The end of every token that the agent gets for this one. `null` if only an operator can replace it. */
  renewable_until: string | null;
  state: 'active' | 'expired' | 'revoked';
}

export interface AgentAccess {
  integration: string;
  tool: string;
  /** The most that some request gets. */
  verdict: Verdict;
  /** Other requests get less, because of a condition or a limit. */
  depends_on_request: boolean;
}

export type AgentStatus = 'active' | 'disabled';

export interface Agent {
  id: string;
  name: string;
  status: AgentStatus;
  owner_id: string;
  owner: string;
  epoch: number;
  etag: string;
  created_at: string;
  last_call_at: string | null;
  credentials: Credential[];
  access: AgentAccess[];
}

export interface IssuedCredential {
  agent: Agent;
  token: string;
  expires_at: string;
}

export interface Person {
  id: string;
  display_name: string;
  roles: string[];
  status: string;
}

export type CredentialReference = 'configured' | 'missing' | 'not_required';

export interface IntegrationTool {
  name: string;
  effect: 'read' | 'write';
  minimum_decision: 'allow' | 'require_approval';
  dispatch_enabled: boolean;
}

export interface McpProfile {
  url: string;
  issuer: string;
  scope: string;
  protocol_version: string;
  tools: string[];
}

export interface Integration {
  id: string;
  uuid: string;
  revision: number;
  connector: string;
  dispatch_enabled: boolean;
  target_label: string;
  read_credential: CredentialReference;
  write_credential: CredentialReference;
  /** current, older, unknown, none, or a value added later. */
  tool_set: string;
  tools: IntegrationTool[];
  mcp: McpProfile | null;
}

/** What a rule asks of the resource or of one argument. All parts must hold. */
export interface RuleCondition {
  equals?: string | number | boolean;
  in?: (string | number)[];
  at_least?: number;
  at_most?: number;
}

export interface RuleParams {
  resource?: RuleCondition;
  arguments?: Record<string, RuleCondition>;
  calls?: number;
  per?: string;
}

export interface PolicyRule {
  id: string;
  /** exact, conditional@1, limit@1, or a kind added later. */
  kind: string;
  /** A rule names one agent or one group of the same document. */
  agent_id?: string;
  agent_group?: string;
  integration_id: string;
  tool: string;
  effect: Decision;
  reason: string;
  params?: RuleParams;
}

export interface PolicyDocument {
  /** policy/v1, policy/v2, or a version added later. */
  schema: string;
  id: string;
  groups?: Record<string, string[]>;
  rules: PolicyRule[];
}

export interface PolicySummary {
  revision: string;
  digest: string;
  publisher: string;
  published_at: string;
  rule_count: number;
  active: boolean;
}

export interface PolicyLabels {
  agents: Record<string, string>;
  integrations: Record<string, string>;
}

export interface Policy extends PolicySummary {
  etag: string;
  document: PolicyDocument;
  labels: PolicyLabels;
}

export interface PolicyList {
  active_revision: string;
  items: PolicySummary[];
}

export interface Problem {
  path: string;
  code: string;
}

export interface PolicyChange {
  agent: string;
  integration: string;
  tool: string;
  before: Verdict;
  after: Verdict;
  widens: boolean;
  /** Requests that are decided differently. `null` if they could not all be compared. */
  example: RequestExample | null;
  /** Further requests change like this, and no example stands for them. */
  more: boolean;
}

/** What it leaves out does not matter for the difference. */
export interface RequestExample {
  arguments: Record<string, string | number | boolean>;
  /** For how many further texts that the rules name the same holds. */
  alike: Record<string, number>;
  /** Arguments with any value that no rule names. */
  other: string[];
  absent: string[];
  /** After how many calls in the last minute or hour the difference begins. */
  calls: Record<string, number>;
}

/** What both checks of a draft say first. */
interface CheckedDraft {
  valid: boolean;
  problems: Problem[];
  /** Rules of a valid draft that no request can meet. They stop nothing. */
  warnings: Problem[];
  /** Identifies the content, whatever its spelling. `null` if it is not valid. */
  digest: string | null;
  /** The active policy that the comparison used. Publish with this etag. */
  compared_with: { revision: string; etag: string };
}

export interface PolicyPreview extends CheckedDraft {
  changes: PolicyChange[];
}

export interface DryRunCall {
  call_id: string;
  at: string;
  agent: string;
  integration: string;
  tool: string;
  resource: string;
  state: string;
  reason: string;
  approval_id: string | null;
  before: Verdict;
  after: Verdict;
  widens: boolean;
}

/** Which calls of one agent and tool were decided again. */
export interface ExaminedCalls {
  agent: string;
  integration: string;
  tool: string;
  calls: number;
  since: string | null;
  /** Older calls may exist that were not decided again. */
  older: boolean;
}

/** How recent calls would be decided under a draft. */
export interface PolicyDryRun extends CheckedDraft {
  examined: ExaminedCalls[];
  same: number;
  stricter: number;
  wider: number;
  calls: DryRunCall[];
  /** Differing calls that are counted but not listed. */
  omitted: number;
}

export type Vote = 'approve' | 'reject';

export type VoteReason =
  | 'verified_with_requester'
  | 'matches_ticket'
  | 'wrong_target'
  | 'not_needed'
  | 'insufficient_context'
  | 'suspicious_request';

export type ApprovalState =
  'pending' | 'approved' | 'rejected' | 'consumed' | 'expired' | 'invalidated';

export interface Approval {
  id: string;
  call_id: string;
  etag: string;
  state: ApprovalState;
  call_state: string;
  /** Only effect_confirmed says that a reconciled change happened. */
  call_reason: string;
  created_at: string;
  expires_at: string;
  agent: string;
  owner: string;
  tool: string;
  /** null if this release does not know the tool. */
  resource: string | null;
  integration_id: string;
  integration_revision: number;
  target_label: string;
  ticket_url: string | null;
  policy_revision: string;
  matched_rule: string;
  facts: SafeFields;
  reviewer: string | null;
  vote_reason: string | null;
  voted_at: string | null;
  can_vote: boolean;
  cannot_vote_reason: string | null;
}

export interface Percentiles {
  p50: number;
  p95: number;
  p99: number;
}

export interface Health {
  ready: boolean;
  started_at: string;
  dispatch: {
    /** open, awaiting_checkpoint, frozen, disabled, or a value added later. */
    status: string;
    since: string | null;
    reason: string | null;
  };
  outdated_integrations: {
    id: string;
    target_label: string;
    tool_set: string;
  }[];
  evidence: {
    last_seq: string;
    last_event_at: string | null;
    verification: Verification;
  };
  /** space_bytes is null if no operator said how much the database may take. */
  database: { size_bytes: number; space_bytes: number | null; needs_space: boolean };
  calls: { unknown: number; dispatching: number; pending_review: number };
  latency_ms: { samples: number; gateway: Percentiles; target: Percentiles };
  counters: Record<string, number>;
}
