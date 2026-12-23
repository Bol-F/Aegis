import { describe, expect, it } from 'vitest';
import type { CallDetail, TimelineEvent } from '../../api/types.ts';
import { describePassage } from './passage.ts';

function call(state: string, kinds: string[], change: Partial<CallDetail> = {}): CallDetail {
  const events = kinds.map((kind, index): TimelineEvent => ({
    seq: String(index + 1),
    event_id: String(index),
    at: `2026-12-22T12:00:0${String(index)}.000000Z`,
    kind,
    actor: null,
    actor_type: 'system',
    agent: null,
    tool: null,
    call_id: 'c',
    decision: null,
    state: null,
    reason: null,
    policy_revision: null,
    resource: null,
    request_id: null,
    credential_id: null,
    safe_summary: {},
    verified: false,
  }));
  return {
    call_id: 'c',
    request_id: 'q',
    credential_id: 'k',
    created_at: '2026-12-22T12:00:00.000000Z',
    completed_at: null,
    state,
    decision: 'allow',
    reason: 'completed',
    agent: 'a',
    agent_id: 'a',
    owner: 'o',
    tool: 'incident.get',
    effect: 'read',
    resource: 'INC-1',
    integration_id: 'lab',
    integration_revision: 1,
    policy_revision: 'p1',
    matched_rules: [],
    safe_summary: {},
    dispatch_reserved: kinds.includes('call.permitted'),
    target_receipt_ref: null,
    approval_id: null,
    reconciliation: null,
    can_reconcile: false,
    verification: { status: 'none', verified_seq: null, reported_at: null },
    events,
    ...change,
  };
}

const track = (detail: CallDetail) =>
  describePassage(detail).stations.map((station) => `${station.name}:${station.onward}`);

describe('describePassage', () => {
  it('stops a denied call at the decision', () => {
    const passage = describePassage(call('denied', ['call.denied'], { decision: 'deny' }));
    expect(passage.stations.map((station) => station.reached)).toEqual([true, true, false, false]);
    expect(passage.stations[1]?.onward).toBe('stopped');
  });

  it.each(['dispatching', 'unknown'])(
    'never lets a permit alone reach the outcome: %s',
    (state) => {
      const { stations } = describePassage(call(state, ['call.permitted']));
      expect(stations.at(-2)).toMatchObject({ name: 'dispatch', onward: 'unconfirmed' });
      expect(stations.at(-1)).toMatchObject({ name: 'outcome', reached: false });
    },
  );

  it('reaches the outcome when the target answered', () => {
    expect(track(call('succeeded', ['call.permitted', 'call.succeeded']))).toEqual([
      'request:reached',
      'decision:reached',
      'dispatch:reached',
      'outcome:none',
    ]);
  });

  it('stops a call that Aegis permitted but never sent', () => {
    const detail = call('failed', ['call.permitted', 'call.failed'], {
      reason: 'dispatch_expired',
    });
    const { stations } = describePassage(detail);
    expect(stations.at(-2)?.onward).toBe('stopped');
    expect(stations.at(-1)?.reached).toBe(false);
  });

  it('does not mark the target for a call that Aegis never sent', () => {
    const late = call('failed', ['call.permitted', 'call.failed'], { reason: 'dispatch_expired' });
    expect(describePassage(late).outcome).toBe('stopped');
  });

  it('draws no solid line to a change that did not happen', () => {
    const kinds = ['call.permitted', 'call.unknown', 'call.reconciled'];
    const none = describePassage(call('reconciled', kinds, { reason: 'no_effect' }));
    expect(none.outcome).toBe('undone');
    expect(none.stations.at(-2)?.onward).toBe('unconfirmed');
    expect(none.stations.at(-1)?.reached).toBe(true);
    const happened = describePassage(call('reconciled', kinds, { reason: 'effect_confirmed' }));
    expect(happened.outcome).toBe('done');
    expect(happened.stations.at(-2)?.onward).toBe('reached');
  });

  it('holds a call at the review, and ends it there when the review ends', () => {
    const review = { approval_id: 'r', decision: 'require_approval' as const };
    const waiting = describePassage(call('pending', ['approval.requested'], review));
    expect(waiting.stations[2]).toMatchObject({ name: 'review', reached: false, onward: 'held' });
    const kinds = ['approval.requested', 'approval.rejected'];
    const rejected = describePassage(call('rejected', kinds, review));
    expect(rejected.stations[2]).toMatchObject({ reached: true, onward: 'stopped' });
  });

  it('keeps the first decision after an approval changed it', () => {
    const kinds = ['approval.requested', 'approval.granted', 'call.permitted', 'call.succeeded'];
    const passage = describePassage(call('succeeded', kinds, { approval_id: 'r' }));
    expect(passage.firstDecision).toBe('require_approval');
    expect(passage.review).toBe('approved');
  });
});
