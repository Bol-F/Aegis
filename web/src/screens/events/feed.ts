import type { EventPage, EventRow } from '../../api/types.ts';

// Pure feed logic. Sequences are decimal strings that may exceed what a number
// can hold, so they are compared as text.

export function compareSeq(a: string, b: string): number {
  const left = a.replace(/^0+(?=\d)/, '');
  const right = b.replace(/^0+(?=\d)/, '');
  if (left.length !== right.length) return left.length - right.length;
  return left < right ? -1 : left > right ? 1 : 0;
}

export type EventMap = ReadonlyMap<string, EventRow>;

export type FeedRow =
  | {
      kind: 'call';
      key: string;
      callId: string;
      /** The event with the highest sequence known for this call. */
      latest: EventRow;
      /**
       * What Aegis decided first. Null if the events that say so are not loaded:
       * after a vote every later event says `allow`, so those prove nothing.
       */
      decision: string | null;
    }
  | { kind: 'record'; key: string; latest: EventRow };

/** Adds events by ID. Repeated delivery changes nothing. */
export function mergeEvents(known: EventMap, incoming: readonly EventRow[]): EventMap {
  const fresh = incoming.filter((event) => !known.has(event.event_id));
  if (fresh.length === 0) return known;
  const merged = new Map(known);
  for (const event of fresh) merged.set(event.event_id, event);
  return merged;
}

const REVIEW = 'require_approval';

/** What this event proves about the first decision on its call. */
function firstDecision(event: EventRow, oldest: EventRow | undefined): string | null {
  if (event.decision === REVIEW || event.kind.startsWith('approval.')) return REVIEW;
  if (event.kind === 'call.denied') return event.decision;
  // The use of an approval is recorded right before the permit. If nothing
  // older is loaded, a permit does not say whether there was one.
  if (event.kind === 'call.permitted' && event !== oldest) return event.decision;
  return null;
}

/** One row per call and one per administrative event, newest first. */
export function groupEvents(events: EventMap): FeedRow[] {
  const ordered = [...events.values()].sort((a, b) => compareSeq(b.seq, a.seq));
  const oldest = ordered.at(-1);
  const calls = new Map<string, Extract<FeedRow, { kind: 'call' }>>();
  const rows: FeedRow[] = [];
  for (const event of ordered) {
    if (event.call_id === null) {
      rows.push({ kind: 'record', key: event.event_id, latest: event });
      continue;
    }
    const decision = firstDecision(event, oldest);
    const row = calls.get(event.call_id);
    if (row) {
      if (decision === REVIEW) row.decision = decision;
      else row.decision ??= decision;
      continue;
    }
    const created: FeedRow = {
      kind: 'call',
      key: event.call_id,
      callId: event.call_id,
      latest: event,
      decision,
    };
    calls.set(event.call_id, created);
    rows.push(created);
  }
  return rows;
}

export interface FeedState {
  phase: 'loading' | 'ready' | 'failed';
  /** Events in the table. */
  shown: EventMap;
  /** Events that arrived while the table was held still. */
  waiting: EventMap;
  nextAfterSeq: string;
  /** Null when nothing older exists. */
  nextBeforeSeq: string | null;
  paused: boolean;
  scrolled: boolean;
  lastUpdateAt: number | null;
  /** Why the last poll failed. The rows are frozen until it clears. */
  error: unknown;
  older: 'idle' | 'loading' | 'failed';
}

export const emptyFeed: FeedState = {
  phase: 'loading',
  shown: new Map(),
  waiting: new Map(),
  nextAfterSeq: '0',
  nextBeforeSeq: null,
  paused: false,
  scrolled: false,
  lastUpdateAt: null,
  error: undefined,
  older: 'idle',
};

export type FeedAction =
  | { type: 'first-page'; page: EventPage; at: number }
  | { type: 'first-page-failed'; error: unknown }
  /** Events of the calls in `own` are never held back. */
  | { type: 'newer-page'; page: EventPage; at: number; own?: ReadonlySet<string> }
  | { type: 'poll-failed'; error: unknown }
  | { type: 'older-started' }
  | { type: 'older-page'; page: EventPage }
  | { type: 'older-failed' }
  /** Someone left the page, which is not a failure. */
  | { type: 'older-stopped' }
  | { type: 'pause' }
  | { type: 'resume' }
  | { type: 'scrolled'; away: boolean }
  | { type: 'show-waiting' };

/**
 * The server examines a limited number of events for one page. With a filter a
 * page can hold few events or none although older ones match. Returns the
 * sequence down to which nothing more matched, or null if there is no such gap.
 */
export function searchedDownTo({ shown, nextBeforeSeq }: FeedState): string | null {
  if (nextBeforeSeq === null) return null;
  for (const { seq } of shown.values()) if (compareSeq(seq, nextBeforeSeq) <= 0) return null;
  return nextBeforeSeq;
}

/** Long sessions must not grow without limit. Older pages can be read again. */
export const MAX_EVENTS = 1000;

function release(state: FeedState): FeedState {
  if (state.waiting.size === 0) return state;
  return trim({
    ...state,
    shown: mergeEvents(state.shown, [...state.waiting.values()]),
    waiting: new Map(),
  });
}

function trim(state: FeedState): FeedState {
  if (state.shown.size <= MAX_EVENTS) return state;
  const kept = [...state.shown.values()]
    .sort((a, b) => compareSeq(b.seq, a.seq))
    .slice(0, MAX_EVENTS);
  return {
    ...state,
    shown: new Map(kept.map((event) => [event.event_id, event])),
    nextBeforeSeq: kept.at(-1)?.seq ?? state.nextBeforeSeq,
  };
}

export function feedReducer(state: FeedState, action: FeedAction): FeedState {
  switch (action.type) {
    case 'first-page':
      return {
        ...state,
        phase: 'ready',
        shown: mergeEvents(new Map(), action.page.items),
        nextAfterSeq: action.page.next_after_seq,
        nextBeforeSeq: action.page.has_more ? action.page.next_before_seq : null,
        lastUpdateAt: action.at,
        error: undefined,
      };
    case 'first-page-failed':
      return { ...state, phase: 'failed', error: action.error };
    case 'newer-page': {
      const { next_after_seq: cursor } = action.page;
      const next = {
        ...state,
        // The cursor never goes back, so nothing is read or announced twice.
        nextAfterSeq: compareSeq(cursor, state.nextAfterSeq) > 0 ? cursor : state.nextAfterSeq,
        lastUpdateAt: action.at,
        error: undefined,
      };
      const fresh = action.page.items.filter((event) => !state.shown.has(event.event_id));
      if (fresh.length === 0) return next;
      const own = (event: EventRow) =>
        event.call_id !== null && action.own?.has(event.call_id) === true;
      next.shown = mergeEvents(state.shown, fresh.filter(own));
      next.waiting = mergeEvents(
        state.waiting,
        fresh.filter((event) => !own(event)),
      );
      return state.paused || state.scrolled ? next : release(next);
    }
    case 'poll-failed':
      return { ...state, error: action.error };
    case 'older-started':
      return { ...state, older: 'loading' };
    case 'older-page':
      // Its next_after_seq is where this older page began. Polling goes on from
      // the newest event, so that value is not used.
      return {
        ...state,
        older: 'idle',
        shown: mergeEvents(state.shown, action.page.items),
        nextBeforeSeq: action.page.has_more ? action.page.next_before_seq : null,
      };
    case 'older-failed':
      return { ...state, older: 'failed' };
    case 'older-stopped':
      return { ...state, older: 'idle' };
    case 'pause':
      return { ...state, paused: true };
    case 'resume':
      return release({ ...state, paused: false });
    case 'scrolled': {
      if (state.scrolled === action.away) return state;
      const next = { ...state, scrolled: action.away };
      return action.away || state.paused ? next : release(next);
    }
    case 'show-waiting':
      return release(state);
  }
}
