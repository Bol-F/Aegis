import type {
  Approval,
  CallDetail,
  CallState,
  Verification,
  Vote,
  VoteReason,
} from './api/types.ts';
import { lookup } from './lookup.ts';

// Decision and outcome are separate facts. A decision is what Aegis ruled. An
// outcome is what is known about the target. They never share a word or a form.

export type DecisionForm = 'deny' | 'allow' | 'review' | ReviewForm | 'other';

/** What became of a review that a rule asked for. */
export type ReviewForm = 'approved' | 'rejected' | 'expired' | 'invalidated';

export interface DecisionLabel {
  form: DecisionForm;
  word: string;
}

const decisions: Record<string, DecisionLabel> = {
  deny: { form: 'deny', word: 'Denied' },
  allow: { form: 'allow', word: 'Allowed' },
  require_approval: { form: 'review', word: 'Review required' },
};

export function decisionLabel(decision: string): DecisionLabel {
  return lookup(decisions, decision) ?? { form: 'other', word: decision };
}

export const reviewWords: Record<ReviewForm, string> = {
  approved: 'Approved',
  rejected: 'Rejected',
  expired: 'Expired',
  invalidated: 'No longer valid',
};

/** How the review of a call ended. `null` while it waits for a person. */
export function reviewOf(state: string): ReviewForm | null {
  if (state === 'pending') return null;
  // Only a vote lets a held call get further than Aegis.
  return Object.hasOwn(reviewWords, state) ? (state as ReviewForm) : 'approved';
}

export type OutcomeForm =
  /** Ended without sending anything. */
  | 'stopped'
  /** A person or the agent must act first. */
  | 'waiting'
  /** Reserved, with no result yet. */
  | 'open'
  /** The target or a receipt confirmed the effect. Nothing else may use it. */
  | 'done'
  /** A receipt shows that nothing happened. */
  | 'undone'
  | 'failed'
  | 'unknown'
  /** A person settled it, but this page does not know how. */
  | 'attested';

/** How far a call got on the way to its target. */
export type Track =
  /** The target answered, or a receipt shows the effect. */
  | 'reached'
  /** It was sent, or may have been, and no answer proves that it arrived. */
  | 'unconfirmed'
  /** Aegis ended it and sent nothing. */
  | 'stopped'
  /** Aegis holds it and has sent nothing so far. */
  | 'held';

export interface OutcomeLabel {
  form: OutcomeForm;
  track: Track;
  short: string;
  full: string;
  final: boolean;
}

const ended = (short: string): OutcomeLabel => ({
  form: 'stopped',
  track: 'stopped',
  short,
  full: `${short}. Nothing was sent.`,
  final: true,
});

const outcomes: Record<string, OutcomeLabel> = {
  denied: ended('Denied'),
  rejected: ended('Rejected'),
  expired: ended('Expired'),
  invalidated: ended('No longer valid'),
  pending: {
    form: 'waiting',
    track: 'held',
    short: 'Waiting for review',
    full: 'Waiting for review. Nothing was sent.',
    final: false,
  },
  approved: {
    form: 'waiting',
    track: 'held',
    short: 'Approved, waiting for agent',
    full: 'Approved, waiting for agent',
    final: false,
  },
  dispatching: {
    form: 'open',
    track: 'unconfirmed',
    short: 'Dispatch reserved',
    full: 'Dispatch reserved, completion unconfirmed',
    final: false,
  },
  succeeded: {
    form: 'done',
    track: 'reached',
    short: 'Succeeded',
    full: 'Succeeded',
    final: true,
  },
  abandoned: {
    form: 'failed',
    track: 'unconfirmed',
    short: 'Interrupted',
    full: 'Interrupted. A read changes nothing.',
    final: true,
  },
  unknown: {
    form: 'unknown',
    track: 'unconfirmed',
    short: 'Effect unknown',
    full: 'Effect unknown. Do not retry.',
    final: false,
  },
};

/** An operator settled the call. The reason says what the receipt showed. */
const settlements: Record<string, OutcomeLabel> = {
  effect_confirmed: {
    form: 'done',
    track: 'reached',
    short: 'Happened',
    full: 'Happened, by receipt',
    final: true,
  },
  no_effect: {
    form: 'undone',
    // Nobody knows whether the request arrived, only that it changed nothing.
    track: 'unconfirmed',
    short: 'Did not happen',
    full: 'Did not happen, by receipt',
    final: true,
  },
};

/** Aegis ended these itself, after the permit and before anything left it. */
const neverSent: Record<string, OutcomeLabel> = {
  dispatch_expired: ended('Too late to send'),
  dispatch_disabled: ended('Failed inside Aegis'),
  internal: ended('Failed inside Aegis'),
};

/** With any other reason nothing proves that the request arrived. */
const targetAnswered = [
  'target_rejected',
  'target_not_found',
  'target_conflict',
  'target_response_invalid',
];

/** The state alone does not say whether a settled or a failed call reached the target. */
export function outcomeLabel(state: string, reason: string | null): OutcomeLabel {
  if (state === 'reconciled') {
    return (
      lookup(settlements, reason) ?? {
        form: 'attested',
        track: 'unconfirmed',
        short: 'Settled',
        full: 'Settled by an operator. This page does not know whether it happened.',
        final: true,
      }
    );
  }
  if (state === 'failed') {
    return (
      lookup(neverSent, reason) ?? {
        form: 'failed',
        track: targetAnswered.includes(reason ?? '') ? 'reached' : 'unconfirmed',
        // An unclear write never ends here. It becomes unknown.
        short: 'Failed, nothing changed',
        full: 'Failed. Nothing changed.',
        final: true,
      }
    );
  }
  return (
    lookup(outcomes, state) ?? {
      form: 'unknown',
      track: 'unconfirmed',
      short: state,
      full: `This page does not know the state ${state}. Treat the effect as unknown.`,
      final: false,
    }
  );
}

const shortReasons: Record<string, string> = {
  close_forbidden: 'A rule forbids it',
  no_grant: 'No rule allows it',
  agent_inactive: 'The agent is disabled',
  not_renewable: 'It may not renew its token',
  below_minimum_decision: 'The rule checks too little',
  condition_unclear: 'A condition could not be checked',
  resource_not_listed: 'Not on the list of the operator',
  approval_mismatch: 'It came back changed',
  write_unresolved: 'An earlier change is unresolved',
  too_many_pending: 'Too many open reviews',
  dispatch_disabled: 'Switched off',
  dispatch_frozen: 'Dispatch is frozen',
  awaiting_checkpoint: 'Dispatch waits for the verifier',
  target_timeout: 'no answer in time',
  target_unavailable: 'not available',
  target_rejected: 'refused by the target',
  target_not_found: 'no such resource',
  target_conflict: 'the target had another version',
  target_response_invalid: 'unusable answer',
};

/** A reason in a few words, for a row. Rule authors choose some codes themselves. */
export function shortReason(code: string): string {
  return lookup(shortReasons, code) ?? code;
}

export interface Journey {
  outcome: OutcomeLabel;
  /** Why Aegis holds or ended it, on the inside of the wall. `null` once something was sent. */
  inside: string | null;
  /** What is known at the target, on the outside. */
  target: string;
  /** How that is known, or why it failed. */
  detail: string | null;
}

const insideWords: Record<string, string> = {
  rejected: 'Rejected by a reviewer',
  expired: 'Time ran out',
  invalidated: 'Review no longer valid',
  pending: 'Waits for a reviewer',
  approved: 'Waits for the agent',
};

/** One call in one row: how far it got, and what stopped it. */
export function journeyOf(state: string, reason: string | null): Journey {
  const outcome = outcomeLabel(state, reason);
  switch (outcome.form) {
    case 'stopped':
      return {
        outcome,
        inside:
          state === 'denied' && reason !== null
            ? shortReason(reason)
            : (lookup(insideWords, state) ?? outcome.short),
        target: 'Nothing sent',
        detail: null,
      };
    case 'waiting':
      return {
        outcome,
        inside: lookup(insideWords, state) ?? outcome.short,
        target: 'Nothing sent yet',
        detail: null,
      };
    case 'open':
      return { outcome, inside: null, target: 'No answer yet', detail: null };
    case 'failed':
      return {
        outcome,
        inside: null,
        target: outcome.short,
        detail:
          state === 'abandoned'
            ? 'a read changes nothing'
            : reason === null
              ? null
              : shortReason(reason),
      };
    default:
      return {
        outcome,
        inside: null,
        target: outcome.short,
        detail:
          state === 'reconciled' && lookup(settlements, reason) !== undefined ? 'by receipt' : null,
      };
  }
}

/** What a list of calls in one state is called. The first four can still change. */
export const callStates: Record<CallState, string> = {
  unknown: 'Effect unknown',
  pending: 'Waiting for a reviewer',
  approved: 'Approved, not used yet',
  dispatching: 'No answer yet',
  succeeded: 'Succeeded',
  failed: 'Failed',
  abandoned: 'Interrupted reads',
  reconciled: 'Settled by an operator',
  denied: 'Denied',
  rejected: 'Rejected by a reviewer',
  expired: 'Expired before use',
  invalidated: 'Review no longer valid',
};

export function isCallState(value: string | null): value is CallState {
  return value !== null && Object.hasOwn(callStates, value);
}

interface ToolWords {
  /** triage-bot tried to _close_ INC-1042 */
  verb: string;
  /** Settle whether triage-bot _closed_ INC-1042 */
  past: string;
  /** _Close_ one incident */
  operation: string;
}

const tools: Record<string, ToolWords> = {
  'incident.close': { verb: 'close', past: 'closed', operation: 'Close one incident' },
  'incident.get': { verb: 'read', past: 'read', operation: 'Read one incident' },
  'issue.get': { verb: 'read', past: 'read', operation: 'Read one issue' },
};

export function toolWords(tool: string): ToolWords | null {
  return lookup(tools, tool) ?? null;
}

const reasons: Record<string, string> = {
  close_forbidden: 'A rule forbids this agent to close incidents.',
  no_grant: 'No rule allows this, so Aegis denies it.',
  agent_inactive: 'The agent is disabled.',
  not_renewable: 'The agent asked for a new token, and only an operator can issue it one.',
  below_minimum_decision: 'The policy allowed less checking than this tool requires.',
  condition_unclear:
    'A stricter rule depends on an argument that the request did not give in a usable form.',
  resource_not_listed:
    'The operator did not list this resource for the destination, so Aegis sent nothing.',
  approval_required: 'A person must review this first.',
  approval_not_granted: 'The review was not approved.',
  approval_rejected: 'A reviewer rejected it.',
  approval_expired: 'No one used the review in time.',
  approval_invalidated:
    'The policy, agent or destination changed after the request, or Aegis restarted after the vote.',
  approval_mismatch: 'The agent came back with a different request.',
  dispatch_disabled: 'Dispatch is switched off for this destination.',
  dispatch_frozen: 'Dispatch is frozen until an operator restores the evidence.',
  awaiting_checkpoint: 'Dispatch waits for the independent verifier.',
  dispatch_expired: 'The permission came too late or was never confirmed, so Aegis sent nothing.',
  completed: 'The target confirmed the operation.',
  in_progress: 'The target has not answered yet.',
  target_timeout: 'The target did not answer in time.',
  target_unavailable: 'The target was not available.',
  target_rejected: 'The target refused the operation.',
  target_not_found: 'The target does not have this resource.',
  target_conflict:
    'The resource did not have the version that the request named. The target changed nothing.',
  target_response_invalid: 'The target sent an answer that Aegis could not accept.',
  outcome_unknown: 'The request may have reached the target. No reliable answer came back.',
  interrupted: 'Aegis recorded no answer. It stopped, or it could not store the answer.',
  effect_confirmed: 'An operator recorded from a receipt that it happened.',
  no_effect: 'An operator recorded from a receipt that nothing happened.',
  idempotency_mismatch: 'The agent reused a retry key for a different request.',
  retry_window_elapsed: 'The agent reused a retry key after its result had expired.',
  too_many_pending: 'This agent has too many requests waiting for review.',
  review_pending: 'The agent came back before a reviewer decided.',
  invalid_request: 'The request was malformed.',
  write_unresolved: 'An earlier change to this resource is still unresolved.',
  malformed_json: 'The request was not valid JSON.',
  duplicate_key: 'The request named one field twice.',
  unknown_field: 'The request had a field that Aegis does not know.',
  invalid_value: 'The request had a value that Aegis does not accept.',
  unknown_tool: 'The request named a tool that Aegis does not know.',
  unknown_integration: 'The request named an integration that Aegis does not know.',
  bad_retry_key: 'The retry key was missing or not valid.',
  bad_approval_id: 'The approval ID was not valid.',
};

/** Explains a reason code. Rule authors choose some codes, so not all have text. */
export function reasonText(reason: string): string | null {
  return lookup(reasons, reason) ?? null;
}

const events: Record<string, string> = {
  'call.denied': 'Aegis denied the request.',
  'approval.requested': 'Aegis held the request for a person to review.',
  'approval.granted': 'A reviewer approved this exact request. Nothing was sent yet.',
  'approval.rejected': 'A reviewer rejected the request.',
  'approval.expired': 'The review expired. Nothing was sent.',
  // After a restore nobody knows what happened between the backup and the loss.
  'approval.invalidated': 'The review stopped being valid. Aegis sends nothing for it any more.',
  'approval.consumed': 'The agent used its approval.',
  'call.permitted':
    'Aegis permitted the call and reserved a dispatch. This does not prove it happened.',
  'call.succeeded': 'The target confirmed the operation.',
  'call.failed': 'The operation did not complete.',
  'call.abandoned': 'The read was interrupted. A read changes nothing.',
  'call.unknown': 'No reliable answer came back. The effect is unknown.',
  'call.reconciled': 'An operator settled the call from a receipt.',
  'system.bootstrapped': 'Installation set up',
  'schema.migrated': 'Database upgraded',
  'agent.created': 'Agent registered',
  'agent.disabled': 'Agent disabled',
  'agent.enabled': 'Agent enabled',
  'agent.rotated': 'Agent credential rotated',
  'agent.renewed': 'Agent renewed its token',
  'agent.owner_changed': 'Agent owner changed',
  'membership.changed': 'Role assignment changed',
  'integration.changed': 'Integration changed',
  'workload.bound': 'MCP client bound to an agent',
  'policy.published': 'Policy published',
  'session.opened': 'Signed in',
  'session.closed': 'Signed out',
  // Well-formed requests end here too, so the text must not blame the format.
  'request.rejected': 'Request refused before a decision',
  'dispatch.frozen': 'Dispatch frozen',
  'dispatch.unfrozen': 'Dispatch freeze cleared',
  'audit.key_rotated': 'Evidence signing key changed',
  'binding.key_rotated': 'Approval key changed',
  'ledger.recovered': 'Database restored from a backup, all access withdrawn',
  'ledger.repaired': 'A damaged event was put back',
  'ledger.trimmed': 'Old events were archived and removed',
};

export function eventText(kind: string): string | null {
  return lookup(events, kind) ?? null;
}

const actors: Record<string, string> = {
  agent: 'Agent',
  person: 'Person',
  offline_operator: 'Offline operator',
  system: 'Aegis',
  verifier: 'Verifier',
};

export function actorText(actorType: string): string {
  return lookup(actors, actorType) ?? actorType;
}

const byActors: Record<string, string> = {
  agent: 'by agent',
  person: 'by',
  offline_operator: 'by the offline operator',
  system: 'by Aegis',
  verifier: 'by the verifier',
};

/** call.denied _by agent_ triage-bot */
export function byActorText(actorType: string): string {
  return lookup(byActors, actorType) ?? `by ${actorType}`;
}

const fields: Record<string, string> = {
  incident_id: 'Incident',
  expected_version: 'Only at version',
  // What the agent asked for. It does not say that anything was resolved.
  resolution: 'Requested resolution',
  status: 'Status',
  vote_reason: 'Reason given',
  version: 'Version',
  validation_code: 'Validation code',
};

/** Unknown fields keep their own name, which is safe to show as text. */
export function fieldLabel(name: string): string {
  return lookup(fields, name) ?? name;
}

export function fieldValue(value: unknown): string {
  if (value === null || value === undefined) return 'None';
  if (typeof value === 'string') return value;
  if (typeof value === 'number' || typeof value === 'boolean') return String(value);
  return JSON.stringify(value);
}

export interface EvidenceLabel {
  tone: 'plain' | 'good' | 'warn' | 'bad';
  /** One or two of the fixed badge texts from the interface design. */
  badges: string[];
  explanation: string;
}

/** `events` are those of one call. Without them it is about the whole ledger. */
export function verificationLabel(
  verification: Verification,
  events: readonly { verified: boolean }[] = [],
): EvidenceLabel {
  const through =
    verification.verified_seq === null
      ? []
      : [`Verified through sequence ${verification.verified_seq}`];
  switch (verification.status) {
    case 'verified':
      return {
        tone: 'good',
        badges: through,
        explanation: 'An independent verifier checked every event shown here.',
      };
    case 'partial':
      if (events.length > 0 && events.every((event) => !event.verified)) {
        return {
          tone: 'plain',
          badges: ['Not verified yet'],
          explanation:
            verification.verified_seq === null
              ? 'The independent verifier has not reached these events yet.'
              : `The independent verifier has reached sequence ${verification.verified_seq}. These events are newer.`,
        };
      }
      return {
        // The verifier runs behind by design, so this alone is no warning.
        tone: 'plain',
        // What is missing for a call comes first, and what is there after it.
        badges:
          events.length > 0
            ? ['Newer events unverified', ...through]
            : [...through, 'Newer events unverified'],
        explanation: 'The independent verifier has not reached the newest events yet.',
      };
    case 'stale':
      return {
        tone: 'warn',
        badges: ['Verification unavailable', ...through],
        explanation: 'The last independent report is more than ten minutes old.',
      };
    case 'mismatch':
      return {
        tone: 'bad',
        badges: ['Mismatch'],
        explanation: 'The record and its signed evidence do not agree. Do not rely on it.',
      };
    case 'none':
      return {
        tone: 'plain',
        badges: ['No checkpoint'],
        explanation: 'No independent checkpoint covers these events.',
      };
    case 'unavailable':
      return {
        tone: 'warn',
        badges: ['Verification unavailable'],
        explanation: 'This release does not know the tool, so it cannot compare the whole record.',
      };
    default:
      return {
        tone: 'warn',
        badges: ['Verification unavailable'],
        explanation: 'Aegis reported a verification status that this page does not know.',
      };
  }
}

/** Where a call stands, in the words of the lists. An approval alone never reads as an effect. */
export function verdict({ state, reason }: { state: string; reason: string | null }): string {
  const outcome = outcomeLabel(state, reason);
  if (outcome.form === 'unknown') return 'Effect unknown. Do not retry.';
  if (state === 'dispatching') return 'No answer yet';
  if (state === 'pending') return callStates.pending;
  if (state === 'approved') return 'Waiting for the agent';
  if (state === 'rejected') return callStates.rejected;
  if (state === 'expired') return callStates.expired;
  if (state === 'invalidated') return callStates.invalidated;
  return outcome.form === 'done' || outcome.form === 'undone' ? outcome.full : outcome.short;
}

/** Answers "did it happen?" in one short sentence. */
export function answer(call: Pick<CallDetail, 'state' | 'reason'>): {
  short: string;
  detail: string;
} {
  switch (call.state) {
    case 'denied':
      return { short: 'It did not happen.', detail: 'Aegis denied it and sent nothing.' };
    case 'pending':
      return { short: 'It has not happened.', detail: 'It is waiting for a reviewer.' };
    case 'approved':
      return {
        short: 'It has not happened.',
        detail: 'A reviewer approved it. The agent has not come back to use the approval.',
      };
    case 'rejected':
      return { short: 'It did not happen.', detail: 'A reviewer rejected it. Nothing was sent.' };
    case 'expired':
      return { short: 'It did not happen.', detail: 'The review expired. Nothing was sent.' };
    case 'invalidated':
      return {
        short: 'It did not happen.',
        detail: 'The review stopped being valid. Aegis sends nothing for it any more.',
      };
    case 'dispatching':
      return {
        short: 'Not known yet.',
        detail: 'Aegis permitted it and reserved a dispatch. The target has not confirmed it.',
      };
    case 'succeeded':
      return { short: 'It happened.', detail: 'The target confirmed it.' };
    case 'failed':
      return outcomeLabel(call.state, call.reason).track === 'stopped'
        ? { short: 'It did not happen.', detail: 'Aegis sent nothing.' }
        : { short: 'It did not happen.', detail: 'The attempt failed with no effect.' };
    case 'abandoned':
      return {
        short: 'It did not finish.',
        detail: 'The read was interrupted. A read changes nothing.',
      };
    case 'unknown':
      return {
        short: 'Nobody can say yet whether it happened.',
        detail: 'The request may have reached the target, and no reliable answer came back.',
      };
    case 'reconciled': {
      const recorded = 'An operator recorded this from a receipt.';
      if (call.reason === 'effect_confirmed') return { short: 'It happened.', detail: recorded };
      if (call.reason === 'no_effect') return { short: 'It did not happen.', detail: recorded };
      return {
        short: 'Not known here.',
        detail: 'An operator settled it, but this page does not know the result.',
      };
    }
    default:
      return {
        short: 'Not known.',
        detail: 'Aegis reported a state this page does not know. Treat the effect as unknown.',
      };
  }
}

const cannotVote: Record<string, string> = {
  owner_cannot_review: 'You own this agent, so someone else must review its requests.',
  publisher_cannot_review:
    'You published the policy that holds this request, so someone else must review it.',
  operator_cannot_review: 'Operators manage Aegis, so they cannot also approve requests.',
  forbidden: 'Your role can read this review but cannot decide it.',
  not_reviewer: 'Your role can read this review but cannot decide it.',
};

export function cannotVoteText(reason: string | null): string {
  if (reason === null) return 'You cannot decide this review.';
  return (
    lookup(cannotVote, reason) ?? `You cannot decide this review. Aegis gave the code ${reason}.`
  );
}

/** The server refuses any other pair of vote and reason. */
export const voteReasons = {
  approve: [
    ['verified_with_requester', 'I checked with the requester'],
    ['matches_ticket', 'It matches the ticket'],
  ],
  reject: [
    ['wrong_target', 'Wrong target'],
    ['not_needed', 'Not needed'],
    ['insufficient_context', 'Not enough context'],
    ['suspicious_request', 'Suspicious request'],
  ],
} as const satisfies Record<Vote, readonly (readonly [VoteReason, string])[]>;

export function voteReasonText(reason: string): string {
  for (const [code, text] of [...voteReasons.approve, ...voteReasons.reject]) {
    if (code === reason) return text;
  }
  return reason;
}

/** What the review shows now. A vote alone never reads as completed. */
export function approvalStateText(approval: Approval): string {
  switch (approval.state) {
    case 'pending':
      return 'Waiting for a decision';
    case 'approved':
      return 'Approved, waiting for agent';
    case 'rejected':
      return 'Rejected';
    case 'consumed':
      return `Approval used. ${outcomeLabel(approval.call_state, approval.call_reason).full}`;
    // Someone may have approved it before it ended.
    case 'expired':
      return approval.reviewer === null ? 'Expired' : 'Approved, but not used in time';
    case 'invalidated':
      return approval.reviewer === null ? 'No longer valid' : 'Approved, then no longer valid';
    default:
      return String(approval.state);
  }
}

/** One sentence for a review that no longer waits for a decision. */
export function reviewEndText(approval: Approval): string {
  const reviewer = approval.reviewer ?? 'Someone';
  switch (approval.state) {
    case 'pending':
      return 'This review is waiting for a decision.';
    case 'approved':
      return `${reviewer} approved this request. It waits for the agent.`;
    case 'rejected':
      return `${reviewer} rejected this request. Nothing was sent.`;
    case 'consumed': {
      const { full } = outcomeLabel(approval.call_state, approval.call_reason);
      return `The agent used its approval. Outcome: ${full}${full.endsWith('.') ? '' : '.'}`;
    }
    case 'expired':
      return approval.reviewer === null
        ? 'This review expired. Nothing was sent.'
        : `${reviewer} approved this request, but the agent did not use it in time. Nothing was sent.`;
    case 'invalidated':
      return 'This review stopped being valid. Aegis sends nothing for it any more.';
    default:
      return `This review changed. Its state is ${String(approval.state)}.`;
  }
}

/** Describes the exact change in words a reviewer can check. */
export function changeText(approval: Approval): string {
  if (approval.tool === 'incident.close') return 'Status to closed';
  if (approval.tool === 'incident.get' || approval.tool === 'issue.get') {
    return 'None. This only reads';
  }
  return `Run ${approval.tool}`;
}

const toolSets: Record<string, string> = {
  older:
    'This release has newer tools for it. They stay off until someone runs aegis admin apply. The others work.',
  unknown:
    'Its tools differ from this release, so Aegis sends nothing there until someone runs aegis admin apply.',
};

/** Says what an operator must do about the tools of an integration, if anything. */
export function toolSetText(toolSet: string): string | null {
  return lookup(toolSets, toolSet) ?? null;
}

const dispatchStates = new Map<string, [title: string, detail: string]>([
  [
    'open',
    [
      'Open',
      'Aegis sends what it permits, but nothing to an integration or tool that is switched off.',
    ],
  ],
  [
    'awaiting_checkpoint',
    [
      'Waiting for the verifier',
      'No call leaves Aegis until the independent verifier confirms the evidence. Denials still work.',
    ],
  ],
  [
    'frozen',
    [
      'Frozen',
      'The verifier found a mismatch. No call leaves Aegis until an operator clears this offline.',
    ],
  ],
  ['disabled', ['Disabled', 'No connector is active, so no call leaves Aegis.']],
]);

/** A newer server may send a status that this page does not know. */
export function dispatchText(status: string): [title: string, detail: string] {
  return (
    dispatchStates.get(status) ?? [
      status,
      'This page does not know this status. Do not assume that calls reach their targets.',
    ]
  );
}

const problems: Record<string, string> = {
  below_minimum_decision: 'This tool needs a review. A rule may not allow it directly.',
  unknown_agent: 'This agent does not exist.',
  unknown_integration: 'This integration does not exist.',
  unknown_tool: 'This integration does not offer this tool.',
  not_an_id: 'This is a name, not an ID. The IDs of agents and integrations are listed below.',
  duplicate_rule_id: 'Another rule has the same ID.',
  invalid_value: 'This value is not valid.',
  unknown_kind: 'This version of Aegis does not know this kind of rule.',
  reserved_reason: 'Aegis uses this reason code itself. Choose another.',
  duplicate_agent: 'This group names an agent twice.',
  unknown_group: 'This document has no group with this name.',
  unknown_argument: 'This tool has no such argument, or a condition cannot test it.',
  impossible_value: 'This tool never accepts such a value, so the condition can never hold.',
  too_many_for_one_tool: 'More than 100 rules are about the same agent and tool.',
  too_large: 'The document is larger than 64 KiB.',
  other_connector: 'This integration does not offer this tool, so the rule has no effect.',
};

export function problemText(code: string): string {
  return lookup(problems, code) ?? `Aegis gave the code ${code}.`;
}

export function shortId(id: string): string {
  return id.length > 12 ? `${id.slice(0, 4)}…${id.slice(-4)}` : id;
}
