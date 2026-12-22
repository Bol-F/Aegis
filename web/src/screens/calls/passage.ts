import type { CallDetail, TimelineEvent } from '../../api/types.ts';
import { outcomeLabel, type OutcomeForm } from '../../labels.ts';

// Derives the four or five stations between a request and its outcome. The
// last station lies outside Aegis. Reaching it needs evidence from the target,
// so a permit alone never gets further than the boundary.

export type Track =
  /** The next station was reached. */
  | 'reached'
  /** It was sent, or may have been, and nothing came back. */
  | 'unconfirmed'
  /** The chain ends here for good. */
  | 'stopped'
  /** The chain ends here for now. */
  | 'held'
  /** This station was never reached. */
  | 'none';

export type StationName = 'request' | 'decision' | 'review' | 'dispatch' | 'outcome';

export interface Station {
  name: StationName;
  reached: boolean;
  at: string | null;
  /** What connects this station to the next one. */
  onward: Track;
}

export interface Passage {
  stations: Station[];
  /** The decision at the start, before any review changed it. */
  firstDecision: string;
  /** What a reviewer or the clock did, when a review was needed. */
  review: 'waiting' | 'approved' | 'rejected' | 'expired' | 'invalidated' | null;
  outcome: OutcomeForm;
}

function find(events: TimelineEvent[], kind: string): TimelineEvent | undefined {
  return events.find((event) => event.kind === kind);
}

function reviewResult(call: CallDetail): Passage['review'] {
  const { events } = call;
  const needed = call.approval_id !== null || find(events, 'approval.requested') !== undefined;
  if (!needed) return null;
  if (call.state === 'expired') return 'expired';
  if (call.state === 'invalidated') return 'invalidated';
  if (call.state === 'rejected') return 'rejected';
  if (call.state === 'pending') return 'waiting';
  return 'approved';
}

const resultKinds = ['call.succeeded', 'call.failed', 'call.abandoned', 'call.unknown'];

export function describePassage(call: CallDetail): Passage {
  const { events } = call;
  const review = reviewResult(call);
  const requested = find(events, 'approval.requested');
  const permitted = find(events, 'call.permitted');
  const denied = find(events, 'call.denied');
  const result =
    find(events, 'call.reconciled') ?? events.find((event) => resultKinds.includes(event.kind));
  const outcome = outcomeLabel(call.state).form;
  const sent = call.dispatch_reserved;
  const neverSent = sent && call.reason === 'dispatch_expired';

  const stations: Station[] = [
    { name: 'request', reached: true, at: call.created_at, onward: 'reached' },
    {
      name: 'decision',
      reached: true,
      at: (requested ?? denied ?? permitted)?.at ?? null,
      onward: review !== null || sent ? 'reached' : 'stopped',
    },
  ];

  if (review !== null) {
    const vote = find(events, 'approval.granted') ?? find(events, 'approval.rejected');
    const end = find(events, 'approval.expired') ?? find(events, 'approval.invalidated');
    stations.push({
      name: 'review',
      reached: review !== 'waiting',
      at: (review === 'expired' || review === 'invalidated' ? end : vote)?.at ?? null,
      onward: sent ? 'reached' : review === 'waiting' || review === 'approved' ? 'held' : 'stopped',
    });
  }

  let onward: Track = 'none';
  if (neverSent) onward = 'stopped';
  else if (sent) onward = outcome === 'open' || outcome === 'unknown' ? 'unconfirmed' : 'reached';
  stations.push({ name: 'dispatch', reached: sent, at: permitted?.at ?? null, onward });

  stations.push({
    name: 'outcome',
    reached: sent && !neverSent && outcome !== 'open' && outcome !== 'unknown',
    at: sent ? (result?.at ?? call.completed_at) : null,
    onward: 'none',
  });

  return {
    stations,
    firstDecision: requested ? 'require_approval' : call.decision,
    review,
    outcome,
  };
}
