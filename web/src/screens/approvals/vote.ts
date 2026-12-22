import type { Approval, Vote, VoteReason } from '../../api/types.ts';
import { fieldLabel, fieldValue, voteReasons } from '../../labels.ts';
import { toMillis } from '../../time.ts';

// The state of one vote. Nothing in here sends anything. A vote is offered only
// when the last known record is open, and never while an answer is outstanding.

export type VoteNote =
  /** The server confirmed this person's vote. */
  | { kind: 'recorded' }
  /** The answer was lost, and the server shows that the vote arrived. */
  | { kind: 'lost-recorded' }
  /** The answer was lost, and the server shows no vote. Voting is safe again. */
  | { kind: 'lost-open' }
  /** The answer was lost, and the record ended some other way. */
  | { kind: 'lost-other' }
  /** The server refused: decided, expired, invalid or changed. */
  | { kind: 'refused'; error: unknown; changes: Change[] }
  /** The record closed before the confirmation could open. */
  | { kind: 'closed-first'; changes: Change[] }
  /** The fresh read before the confirmation failed. */
  | { kind: 'check-failed'; error: unknown };

export type VoteState =
  | { step: 'idle'; note: VoteNote | null }
  | { step: 'checking'; vote: Vote }
  | {
      step: 'confirming';
      vote: Vote;
      reason: VoteReason;
      record: Approval;
      changes: Change[];
    }
  | { step: 'sending'; vote: Vote; reason: VoteReason; record: Approval; changes: Change[] }
  /** No answer. Nothing is offered until the server says what it has. */
  | { step: 'resolving'; vote: Vote; failed: boolean };

export type VoteAction =
  | { type: 'ask'; vote: Vote }
  | { type: 'checked'; reason: VoteReason; record: Approval; changes: Change[] }
  | { type: 'check-failed'; error: unknown }
  | { type: 'cancel' }
  | { type: 'send' }
  | { type: 'accepted' }
  | { type: 'refused'; error: unknown; changes: Change[] }
  | { type: 'lost' }
  | { type: 'still-lost' }
  | { type: 'resolved'; record: Approval; reviewer: string };

export const idle: VoteState = { step: 'idle', note: null };

export function voteReducer(state: VoteState, action: VoteAction): VoteState {
  switch (action.type) {
    case 'ask':
      return state.step === 'idle' ? { step: 'checking', vote: action.vote } : state;
    case 'checked':
      if (state.step !== 'checking') return state;
      if (!isOpen(action.record)) {
        return { step: 'idle', note: { kind: 'closed-first', changes: action.changes } };
      }
      return {
        step: 'confirming',
        vote: state.vote,
        reason: action.reason,
        record: action.record,
        changes: action.changes,
      };
    case 'check-failed':
      return state.step === 'checking'
        ? { step: 'idle', note: { kind: 'check-failed', error: action.error } }
        : state;
    case 'cancel':
      return state.step === 'confirming' ? idle : state;
    case 'send':
      return state.step === 'confirming' ? { ...state, step: 'sending' } : state;
    case 'accepted':
      return state.step === 'sending' ? { step: 'idle', note: { kind: 'recorded' } } : state;
    case 'refused':
      return state.step === 'sending'
        ? {
            step: 'idle',
            note: { kind: 'refused', error: action.error, changes: action.changes },
          }
        : state;
    case 'lost':
      return state.step === 'sending'
        ? { step: 'resolving', vote: state.vote, failed: false }
        : state;
    case 'still-lost':
      return state.step === 'resolving' ? { ...state, failed: true } : state;
    case 'resolved':
      return state.step === 'resolving'
        ? { step: 'idle', note: resolveLostVote(state.vote, action.record, action.reviewer) }
        : state;
  }
}

/** The reasons the server accepts for one decision. */
export function reasonsFor(vote: Vote): readonly (readonly [VoteReason, string])[] {
  return voteReasons[vote];
}

/** Keeps a reason only while it fits the decision. */
export function fittingReason(vote: Vote, reason: VoteReason | ''): VoteReason | '' {
  return reasonsFor(vote).some(([code]) => code === reason) ? reason : '';
}

export function isOpen(record: Approval): boolean {
  return record.state === 'pending' && record.can_vote;
}

/** Offers a vote only on an open record, before expiry, with nothing in flight. */
export function mayOffer(record: Approval, state: VoteState, now: number): boolean {
  return isOpen(record) && state.step !== 'resolving' && toMillis(record.expires_at) > now;
}

/** The record goes on after a vote. A result must not outlive what it says. */
export function stillTrue(note: VoteNote, record: Approval, now: number): boolean {
  switch (note.kind) {
    case 'recorded':
      return record.state === 'approved' || record.state === 'rejected';
    case 'lost-open':
      return mayOffer(record, idle, now);
    default:
      return true;
  }
}

function resolveLostVote(vote: Vote, record: Approval, reviewer: string): VoteNote {
  if (record.state === 'pending') return { kind: 'lost-open' };
  const arrived =
    vote === 'approve'
      ? record.state === 'approved' || record.state === 'consumed'
      : record.state === 'rejected';
  return arrived && record.reviewer === reviewer
    ? { kind: 'lost-recorded' }
    : { kind: 'lost-other' };
}

export interface Change {
  label: string;
  before: string;
  after: string;
}

const compared: [keyof Approval, string][] = [
  ['state', 'State'],
  ['reviewer', 'Decided by'],
  ['expires_at', 'Expires'],
  ['agent', 'Requester'],
  ['owner', 'Owner'],
  ['tool', 'Operation'],
  ['target_label', 'Destination'],
  ['integration_id', 'Integration'],
  ['integration_revision', 'Integration revision'],
  ['policy_revision', 'Policy'],
  ['ticket_url', 'Ticket link'],
];

/** Lists what differs between the record on screen and the current one. */
export function describeChanges(before: Approval, after: Approval): Change[] {
  const changes: Change[] = [];
  for (const [field, label] of compared) {
    const was = fieldValue(before[field]);
    const is = fieldValue(after[field]);
    if (was !== is) changes.push({ label, before: was, after: is });
  }
  const names = new Set([...Object.keys(before.facts), ...Object.keys(after.facts)]);
  for (const name of names) {
    const was = fieldValue(before.facts[name]);
    const is = fieldValue(after.facts[name]);
    if (was !== is) changes.push({ label: fieldLabel(name), before: was, after: is });
  }
  return changes;
}

/** Names what the request would change, such as INC-1042. */
export function resourceOf(approval: Approval): string {
  const incident = approval.facts['incident_id'];
  return typeof incident === 'string' ? incident : approval.tool;
}

/** Only a web address becomes a link. Anything else stays unlinked. */
export function ticketLink(url: string | null): string | null {
  if (url === null) return null;
  try {
    const parsed = new URL(url);
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : null;
  } catch {
    return null;
  }
}
