import { describe, expect, it } from 'vitest';
import type { Approval } from '../../api/types.ts';
import {
  describeChanges,
  fittingReason,
  idle,
  isOpen,
  mayOffer,
  reasonsFor,
  resourceOf,
  stillTrue,
  ticketLink,
  voteReducer,
  type VoteState,
} from './vote.ts';

const now = Date.parse('2026-12-22T12:00:00Z');

const open: Approval = {
  id: 'r1',
  call_id: 'c1',
  etag: 'v1',
  state: 'pending',
  call_state: 'pending',
  call_reason: 'approval_required',
  created_at: '2026-12-22T11:58:00.000000Z',
  expires_at: '2026-12-22T12:03:00.000000Z',
  agent: 'resolver-bot',
  owner: 'ticket-team',
  tool: 'incident.close',
  integration_id: 'lab-tickets',
  integration_revision: 2,
  target_label: 'Lab ticket service',
  ticket_url: null,
  policy_revision: 'p4',
  matched_rule: 'review-close',
  resource: 'INC-2048',
  facts: { incident_id: 'INC-2048', expected_version: 7, resolution: 'resolved' },
  reviewer: null,
  vote_reason: null,
  voted_at: null,
  can_vote: true,
  cannot_vote_reason: null,
};

function decided(change: Partial<Approval>): Approval {
  return { ...open, can_vote: false, cannot_vote_reason: 'already_decided', ...change };
}

function confirming(vote: 'approve' | 'reject' = 'approve'): VoteState {
  const checking = voteReducer(idle, { type: 'ask', vote });
  return voteReducer(checking, {
    type: 'checked',
    reason: 'matches_ticket',
    record: open,
    changes: [],
  });
}

const sending = (vote?: 'approve' | 'reject') => voteReducer(confirming(vote), { type: 'send' });
const resolving = (vote?: 'approve' | 'reject') => voteReducer(sending(vote), { type: 'lost' });

describe('voteReducer', () => {
  it('confirms only the record that was just read', () => {
    const record = { ...open, etag: 'v2' };
    const state = voteReducer(voteReducer(idle, { type: 'ask', vote: 'approve' }), {
      type: 'checked',
      reason: 'matches_ticket',
      record,
      changes: [],
    });
    expect(state).toMatchObject({ step: 'confirming', record });
  });

  it('opens no confirmation when the fresh record is closed', () => {
    const state = voteReducer(voteReducer(idle, { type: 'ask', vote: 'approve' }), {
      type: 'checked',
      reason: 'matches_ticket',
      record: decided({ state: 'expired' }),
      changes: [],
    });
    expect(state).toEqual({ step: 'idle', note: { kind: 'closed-first', changes: [] } });
  });

  it('cannot send twice or cancel what is already sent', () => {
    const state = sending();
    expect(voteReducer(state, { type: 'send' })).toBe(state);
    expect(voteReducer(state, { type: 'ask', vote: 'reject' })).toBe(state);
    expect(voteReducer(state, { type: 'cancel' })).toBe(state);
  });

  it('cannot send without a confirmation', () => {
    expect(voteReducer(idle, { type: 'send' })).toBe(idle);
  });

  it('offers nothing after a lost answer until the record is read', () => {
    const lost = resolving();
    expect(mayOffer(open, lost, now)).toBe(false);
    const again = voteReducer(lost, { type: 'still-lost' });
    expect(again).toMatchObject({ step: 'resolving', failed: true });
    expect(mayOffer(open, again, now)).toBe(false);
    expect(voteReducer(again, { type: 'ask', vote: 'approve' })).toBe(again);
  });

  it.each([
    ['approve', decided({ state: 'approved', reviewer: 'me' }), 'lost-recorded'],
    ['approve', decided({ state: 'consumed', reviewer: 'me' }), 'lost-recorded'],
    ['reject', decided({ state: 'rejected', reviewer: 'me' }), 'lost-recorded'],
    ['approve', decided({ state: 'approved', reviewer: 'someone-else' }), 'lost-other'],
    ['approve', decided({ state: 'rejected', reviewer: 'me' }), 'lost-other'],
    ['approve', decided({ state: 'expired' }), 'lost-other'],
    ['approve', open, 'lost-open'],
  ] as const)('explains a lost %s from the record', (vote, record, kind) => {
    const state = voteReducer(resolving(vote), { type: 'resolved', record, reviewer: 'me' });
    expect(state).toEqual({ step: 'idle', note: { kind } });
  });
});

describe('reasons', () => {
  it('offers only what the server accepts for each decision', () => {
    expect(reasonsFor('approve').map(([code]) => code)).toEqual([
      'verified_with_requester',
      'matches_ticket',
    ]);
    expect(reasonsFor('reject').map(([code]) => code)).toEqual([
      'wrong_target',
      'not_needed',
      'insufficient_context',
      'suspicious_request',
    ]);
  });

  it('drops a reason that does not fit a changed decision', () => {
    expect(fittingReason('approve', 'matches_ticket')).toBe('matches_ticket');
    expect(fittingReason('reject', 'matches_ticket')).toBe('');
    expect(fittingReason('approve', 'not_needed')).toBe('');
    expect(fittingReason('reject', '')).toBe('');
  });
});

describe('mayOffer', () => {
  it('needs an open record, permission to vote and time left', () => {
    expect(mayOffer(open, idle, now)).toBe(true);
    expect(mayOffer(open, idle, Date.parse(open.expires_at))).toBe(false);
    expect(mayOffer({ ...open, can_vote: false }, idle, now)).toBe(false);
    expect(isOpen(decided({ state: 'approved' }))).toBe(false);
  });
});

describe('describeChanges', () => {
  it('lists the fields that differ, facts included', () => {
    const after = { ...open, policy_revision: 'p5', facts: { ...open.facts, expected_version: 8 } };
    expect(describeChanges(open, after)).toEqual([
      { label: 'Policy', before: 'p4', after: 'p5' },
      { label: 'Only at version', before: '7', after: '8' },
    ]);
    expect(describeChanges(open, { ...open, etag: 'v9' })).toEqual([]);
  });
});

describe('ticketLink', () => {
  it('links web addresses only', () => {
    expect(ticketLink('https://tickets.example.test/1')).toBe('https://tickets.example.test/1');
    expect(ticketLink('http://127.0.0.1:9100/1')).toBe('http://127.0.0.1:9100/1');
    for (const url of ['javascript:alert(1)', 'data:text/html,x', '//host/x', 'INC-1', '', null]) {
      expect(ticketLink(url)).toBeNull();
    }
  });
});

describe('resourceOf', () => {
  it('falls back to the tool', () => {
    expect(resourceOf(open)).toBe('INC-2048');
    expect(resourceOf({ ...open, resource: null })).toBe('incident.close');
    expect(resourceOf({ ...open, resource: 'CHG-7', facts: { change_id: 'CHG-7' } })).toBe('CHG-7');
  });
});

describe('stillTrue', () => {
  const recorded = { kind: 'recorded' } as const;

  it.each([
    ['approved', true],
    ['rejected', true],
    ['consumed', false],
    ['expired', false],
    ['invalidated', false],
  ] as const)('ends "your vote is recorded" with an %s review: %s', (state, expected) => {
    expect(stillTrue(recorded, decided({ state }), now)).toBe(expected);
  });

  it('says that the review is open only while it is', () => {
    expect(stillTrue({ kind: 'lost-open' }, open, now)).toBe(true);
    expect(stillTrue({ kind: 'lost-open' }, decided({ state: 'rejected' }), now)).toBe(false);
    expect(stillTrue({ kind: 'lost-open' }, open, now + 3_600_000)).toBe(false);
  });
});
