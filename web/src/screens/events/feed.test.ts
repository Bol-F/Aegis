import { describe, expect, it } from 'vitest';
import type { EventPage, EventRow } from '../../api/types.ts';
import {
  compareSeq,
  emptyFeed,
  feedReducer,
  groupEvents,
  MAX_EVENTS,
  mergeEvents,
  searchedDownTo,
  type FeedState,
} from './feed.ts';

function event(seq: string, change: Partial<EventRow> = {}): EventRow {
  return {
    seq,
    event_id: `event-${seq}`,
    at: '2026-12-22T12:00:00.000000Z',
    kind: 'call.denied',
    actor: 'triage-bot',
    actor_type: 'agent',
    agent: 'triage-bot',
    tool: 'incident.close',
    call_id: `call-${seq}`,
    decision: 'deny',
    state: 'denied',
    reason: 'close_forbidden',
    policy_revision: 'p1',
    resource: 'INC-1042',
    ...change,
  };
}

function page(items: EventRow[], change: Partial<EventPage> = {}): EventPage {
  return { items, next_after_seq: '0', next_before_seq: null, has_more: false, ...change };
}

function ready(...items: EventRow[]): FeedState {
  return feedReducer(emptyFeed, { type: 'first-page', page: page(items), at: 1 });
}

const seqs = (state: FeedState) => groupEvents(state.shown).map((row) => row.latest.seq);

describe('compareSeq', () => {
  it('orders sequences by value and not by text', () => {
    expect(compareSeq('9', '10')).toBeLessThan(0);
    expect(compareSeq('10', '10')).toBe(0);
    expect(compareSeq('0010', '9')).toBeGreaterThan(0);
  });

  it('keeps the order of sequences that a number cannot hold', () => {
    expect(Number('9007199254740993')).toBe(Number('9007199254740992'));
    expect(compareSeq('9007199254740993', '9007199254740992')).toBeGreaterThan(0);
  });
});

describe('mergeEvents', () => {
  it('ignores an event that was delivered before', () => {
    const known = mergeEvents(new Map(), [event('1')]);
    expect(mergeEvents(known, [event('1')])).toBe(known);
    expect(mergeEvents(known, [event('1'), event('2')]).size).toBe(2);
  });
});

describe('groupEvents', () => {
  it('shows one row per call with the state of its highest sequence', () => {
    const events = mergeEvents(new Map(), [
      event('9', { call_id: 'a', kind: 'call.permitted', state: 'dispatching', decision: 'allow' }),
      event('10', { call_id: 'a', kind: 'call.unknown', state: 'unknown', decision: null }),
      event('8', { call_id: 'b' }),
    ]);
    const rows = groupEvents(events);
    expect(rows.map((row) => row.key)).toEqual(['a', 'b']);
    expect(rows[0]).toMatchObject({ kind: 'call', decision: 'allow' });
    expect(rows[0]?.latest.state).toBe('unknown');
  });

  const decisions = (...events: EventRow[]) =>
    groupEvents(mergeEvents(new Map(), events)).map((row) => row.kind === 'call' && row.decision);

  it('remembers that a person decided, whatever the last decision says', () => {
    const asked = event('1', { call_id: 'a', kind: 'approval.requested', state: 'pending' });
    asked.decision = 'require_approval';
    expect(
      decisions(
        asked,
        event('2', {
          call_id: 'a',
          kind: 'call.permitted',
          state: 'dispatching',
          decision: 'allow',
        }),
        event('3', {
          call_id: 'b',
          kind: 'call.permitted',
          state: 'dispatching',
          decision: 'allow',
        }),
      ),
    ).toEqual(['allow', 'require_approval']);
  });

  it('does not guess the first decision from what came after it', () => {
    // Every event after a vote says `allow`, so an outcome alone proves nothing.
    expect(
      decisions(
        event('1', { call_id: 'z', kind: 'call.denied', state: 'denied', decision: 'deny' }),
        event('2', { call_id: 'a', kind: 'call.succeeded', state: 'succeeded', decision: 'allow' }),
      ),
    ).toEqual([null, 'deny']);
    // The use of an approval comes right before the permit, and may not be loaded.
    const permit = { kind: 'call.permitted', state: 'dispatching', decision: 'allow' } as const;
    expect(decisions(event('5', { call_id: 'a', ...permit }))).toEqual([null]);
    expect(
      decisions(
        event('4', {
          call_id: 'a',
          kind: 'approval.consumed',
          state: 'pending',
          decision: 'allow',
        }),
        event('5', { call_id: 'a', ...permit }),
      ),
    ).toEqual(['require_approval']);
  });

  it('gives the same rows whatever order the events arrive in', () => {
    const events = [
      event('3', { call_id: 'a', state: 'succeeded' }),
      event('1', { call_id: 'a', state: 'dispatching' }),
      event('2', { call_id: null, kind: 'policy.published' }),
    ];
    const forward = groupEvents(mergeEvents(new Map(), events));
    const backward = groupEvents(mergeEvents(new Map(), [...events].reverse()));
    expect(backward).toEqual(forward);
  });

  it('keeps administrative events apart from calls and from each other', () => {
    const rows = groupEvents(
      mergeEvents(new Map(), [
        event('1', { call_id: null, kind: 'policy.published' }),
        event('2', { call_id: null, kind: 'agent.disabled' }),
      ]),
    );
    expect(rows.map((row) => row.kind)).toEqual(['record', 'record']);
  });
});

describe('feedReducer', () => {
  it('puts new events on top while the table is live', () => {
    const state = feedReducer(ready(event('1')), {
      type: 'newer-page',
      page: page([event('2')], { next_after_seq: '2' }),
      at: 2,
    });
    expect(seqs(state)).toEqual(['2', '1']);
    expect(state.nextAfterSeq).toBe('2');
    expect(state.waiting.size).toBe(0);
  });

  it.each([
    ['paused', { type: 'pause' }, { type: 'resume' }],
    ['scrolled', { type: 'scrolled', away: true }, { type: 'scrolled', away: false }],
  ] as const)('counts new events and moves no row while %s', (_name, hold, release) => {
    let state = feedReducer(ready(event('1')), hold);
    state = feedReducer(state, { type: 'newer-page', page: page([event('2')]), at: 2 });
    state = feedReducer(state, { type: 'newer-page', page: page([event('2'), event('3')]), at: 3 });
    expect(seqs(state)).toEqual(['1']);
    expect(state.waiting.size).toBe(2);
    expect(seqs(feedReducer(state, release))).toEqual(['3', '2', '1']);
  });

  it('holds back what others did, but not what this person did', () => {
    const paused = feedReducer(ready(event('1', { call_id: 'mine' })), { type: 'pause' });
    const next = feedReducer(paused, {
      type: 'newer-page',
      page: page([event('2'), event('3', { call_id: 'mine', state: 'reconciled' })]),
      at: 2,
      own: new Set(['mine']),
    });
    expect(seqs(next)).toEqual(['3']);
    expect([...next.waiting.values()].map((each) => each.seq)).toEqual(['2']);
  });

  it('stays held when scrolling back up while paused', () => {
    let state = feedReducer(ready(event('1')), { type: 'pause' });
    state = feedReducer(state, { type: 'scrolled', away: true });
    state = feedReducer(state, { type: 'newer-page', page: page([event('2')]), at: 2 });
    state = feedReducer(state, { type: 'scrolled', away: false });
    expect(seqs(state)).toEqual(['1']);
  });

  it('keeps the rows and their age when a poll fails', () => {
    const error = new Error('lost');
    const state = feedReducer(ready(event('1')), { type: 'poll-failed', error });
    expect(state.phase).toBe('ready');
    expect(seqs(state)).toEqual(['1']);
    expect(state.lastUpdateAt).toBe(1);
    expect(state.error).toBe(error);
  });

  it('does not turn a failed first page into an empty feed', () => {
    const state = feedReducer(emptyFeed, { type: 'first-page-failed', error: new Error('lost') });
    expect(state.phase).toBe('failed');
  });

  it('adds older pages below and knows when nothing older exists', () => {
    const first = feedReducer(emptyFeed, {
      type: 'first-page',
      page: page([event('5')], { has_more: true, next_before_seq: '5' }),
      at: 1,
    });
    expect(first.nextBeforeSeq).toBe('5');
    const all = feedReducer(first, { type: 'older-page', page: page([event('4')]) });
    expect(seqs(all)).toEqual(['5', '4']);
    expect(all.nextBeforeSeq).toBeNull();
  });

  it('never moves the cursor for new events backward', () => {
    let state = feedReducer(emptyFeed, {
      type: 'first-page',
      page: page([event('90')], { next_after_seq: '100', next_before_seq: '90', has_more: true }),
      at: 1,
    });
    // An older page answers with where it began, and a late poll with less.
    const older = page([event('80')], { next_after_seq: '89' });
    state = feedReducer(state, { type: 'older-page', page: older });
    expect(state.nextAfterSeq).toBe('100');
    const late = page([], { next_after_seq: '99' });
    state = feedReducer(state, { type: 'newer-page', page: late, at: 2 });
    expect(state.nextAfterSeq).toBe('100');
  });

  it('keeps an empty page with more behind it open', () => {
    const empty = { next_before_seq: '50', has_more: true };
    const first = feedReducer(emptyFeed, { type: 'first-page', page: page([], empty), at: 1 });
    expect(first.nextBeforeSeq).toBe('50');
    expect(searchedDownTo(first)).toBe('50');
    const second = feedReducer(first, {
      type: 'older-page',
      page: page([event('30')], { next_before_seq: '20', has_more: true }),
    });
    expect(second.nextBeforeSeq).toBe('20');
    expect(searchedDownTo(second)).toBe('20');
  });

  it('knows no gap when a page ended because it was full', () => {
    const full = page([event('5')], { has_more: true, next_before_seq: '5' });
    const state = feedReducer(emptyFeed, { type: 'first-page', page: full, at: 1 });
    expect(searchedDownTo(state)).toBeNull();
    expect(searchedDownTo(ready(event('1')))).toBeNull();
  });

  it('drops the oldest rows of a long session but lets them load again', () => {
    const many = Array.from({ length: MAX_EVENTS + 5 }, (_, index) => event(String(index + 2)));
    const state = feedReducer(ready(event('1')), { type: 'newer-page', page: page(many), at: 2 });
    expect(state.shown.size).toBe(MAX_EVENTS);
    expect(state.nextBeforeSeq).toBe(seqs(state).at(-1));
  });
});
