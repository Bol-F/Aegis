import { describe, expect, it } from 'vitest';
import type { Approval, CallDetail, CallState } from './api/types.ts';
import {
  answer,
  approvalStateText,
  outcomeLabel,
  reasonText,
  reviewEndText,
  verdict,
  verificationLabel,
} from './labels.ts';

const states: CallState[] = [
  'denied',
  'dispatching',
  'succeeded',
  'failed',
  'abandoned',
  'unknown',
  'pending',
  'approved',
  'rejected',
  'expired',
  'invalidated',
  'reconciled',
];
const reasons = [
  null,
  'completed',
  'no_effect',
  'effect_confirmed',
  'dispatch_expired',
  'target_conflict',
  'target_unavailable',
  'outcome_unknown',
  'a_code_from_a_later_release',
];

const settled = (reason: string) =>
  ({ state: 'reconciled', reason, reconciliation: { effect: reason } }) as CallDetail;

describe('the outcome of a call', () => {
  it('is only confirmed if the target or a receipt confirmed it', () => {
    const green = states.flatMap((state) =>
      reasons
        .filter((reason) => outcomeLabel(state, reason).form === 'done')
        .map((reason) => `${state} ${String(reason)}`),
    );
    expect(green.filter((each) => !each.startsWith('succeeded '))).toEqual([
      'reconciled effect_confirmed',
    ]);
    expect(green).toHaveLength(reasons.length + 1);
  });

  it('says that a change which an operator settled as no_effect did not happen', () => {
    const label = outcomeLabel('reconciled', 'no_effect');
    expect(label).toMatchObject({ form: 'undone', track: 'unconfirmed', final: true });
    expect(label.short).toBe('Did not happen');
    expect(label.full).toBe('Did not happen, by receipt');
    expect(answer(settled('no_effect'))).toEqual({
      short: 'It did not happen.',
      detail: 'An operator recorded this from a receipt.',
    });
  });

  it('says that a change which an operator confirmed did happen', () => {
    const label = outcomeLabel('reconciled', 'effect_confirmed');
    expect(label).toMatchObject({ form: 'done', track: 'reached', full: 'Happened, by receipt' });
    expect(answer(settled('effect_confirmed')).short).toBe('It happened.');
  });

  it('stays neutral if it does not know what the operator recorded', () => {
    for (const reason of [null, 'a_code_from_a_later_release']) {
      const label = outcomeLabel('reconciled', reason);
      expect(label).toMatchObject({ form: 'attested', track: 'unconfirmed' });
      expect(label.full).toMatch(/does not know/);
    }
  });

  it('is named by a word that no other kind of outcome shares', () => {
    const named = new Map<string, Set<string>>();
    for (const state of states) {
      for (const reason of reasons) {
        const word = verdict({ state, reason });
        const { form } = outcomeLabel(state, reason);
        named.set(word, (named.get(word) ?? new Set()).add(form));
      }
    }
    expect([...named].filter(([, forms]) => forms.size > 1)).toEqual([]);
    expect(verdict({ state: 'unknown', reason: 'outcome_unknown' })).toMatch(/Do not retry/);
    // An approval and a reserved dispatch are no effect.
    for (const state of ['approved', 'dispatching', 'pending'] as const) {
      expect(verdict({ state, reason: null })).toMatch(/^(Waiting|No answer yet)/);
    }
  });

  it('gives an unlike shape to each unlike answer to "did it happen?"', () => {
    const forms = [
      outcomeLabel('succeeded', 'completed'),
      outcomeLabel('reconciled', 'no_effect'),
      outcomeLabel('reconciled', null),
      outcomeLabel('failed', 'target_conflict'),
      outcomeLabel('unknown', 'outcome_unknown'),
      outcomeLabel('denied', 'no_grant'),
    ].map((label) => label.form);
    expect(new Set(forms).size).toBe(forms.length);
  });

  it('says of a failed call that nothing changed', () => {
    for (const reason of ['target_rejected', 'target_conflict', 'target_timeout']) {
      expect(outcomeLabel('failed', reason).short).toBe('Failed, nothing changed');
      expect(outcomeLabel('failed', reason).full).toBe('Failed. Nothing changed.');
    }
  });

  it('does not show a failure at the target for a call that was never sent', () => {
    expect(outcomeLabel('failed', 'dispatch_expired')).toMatchObject({
      form: 'stopped',
      track: 'stopped',
      final: true,
    });
    expect(outcomeLabel('failed', 'dispatch_expired').full).toMatch(/Nothing was sent/);
  });

  it('draws a line to the target only if the target answered', () => {
    expect(outcomeLabel('failed', 'target_conflict').track).toBe('reached');
    expect(outcomeLabel('failed', 'target_timeout').track).toBe('unconfirmed');
    expect(outcomeLabel('failed', 'target_unavailable').track).toBe('unconfirmed');
    expect(outcomeLabel('abandoned', 'interrupted').track).toBe('unconfirmed');
  });

  it('has no words for a name that every object has', () => {
    for (const name of ['constructor', 'toString', '__proto__', 'hasOwnProperty']) {
      expect(reasonText(name)).toBeNull();
      expect(outcomeLabel('failed', name)).toEqual(outcomeLabel('failed', 'other'));
      expect(outcomeLabel('reconciled', name)).toEqual(outcomeLabel('reconciled', 'other'));
    }
  });

  it('treats a state from a later release as unknown', () => {
    expect(outcomeLabel('a_new_state', null)).toMatchObject({ form: 'unknown', final: false });
  });

  it('never says that an operator or Aegis checked a receipt', () => {
    for (const reason of ['no_effect', 'effect_confirmed']) {
      expect(reasonText(reason)).toMatch(/^An operator recorded /);
      expect(reasonText(reason)).not.toMatch(/confirmed/);
    }
  });
});

describe('the independent verification', () => {
  const partial = { status: 'partial', verified_seq: '188', reported_at: null } as const;
  const [covered, newer] = [{ verified: true }, { verified: false }];

  it('says first what is missing for one call', () => {
    expect(verificationLabel(partial, [newer, newer]).badges).toEqual(['Not verified yet']);
    expect(verificationLabel(partial, [covered, newer]).badges).toEqual([
      'Newer events unverified',
      'Verified through sequence 188',
    ]);
    // The whole ledger is another question.
    expect(verificationLabel(partial).badges[0]).toBe('Verified through sequence 188');
  });

  it('names no sequence that nobody reported', () => {
    const { explanation } = verificationLabel({ ...partial, verified_seq: null }, [newer]);
    expect(explanation).toBe('The independent verifier has not reached these events yet.');
  });
});

describe('a review', () => {
  const review = (state: Approval['state'], call: [string, string]) =>
    ({
      state,
      call_state: call[0],
      call_reason: call[1],
      reviewer: state === 'expired' ? null : 'demo-reviewer',
    }) as Approval;

  it('repeats how the call ended', () => {
    const used = review('consumed', ['reconciled', 'no_effect']);
    expect(approvalStateText(used)).toBe('Approval used. Did not happen, by receipt');
    expect(reviewEndText(used)).toMatch(/Outcome: Did not happen, by receipt\.$/);
    // Some outcomes are sentences already.
    const late = review('consumed', ['failed', 'dispatch_expired']);
    expect(reviewEndText(late)).toMatch(/Nothing was sent\.$/);
  });

  it('tells an unused approval from a request that nobody answered', () => {
    const unanswered = review('expired', ['expired', 'approval_expired']);
    const unused = { ...unanswered, reviewer: 'demo-reviewer', vote_reason: 'matches_ticket' };
    expect(approvalStateText(unanswered)).toBe('Expired');
    expect(approvalStateText(unused)).toBe('Approved, but not used in time');
    expect(reviewEndText(unused)).toMatch(/Nothing was sent/);
  });
});
