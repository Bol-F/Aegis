import { describe, expect, it } from 'vitest';
import type { PolicyDocument, PolicyRule } from '../../api/types.ts';
import { compareRules, fingerprint, localProblems, placeProblem } from './diff.ts';

const rule: PolicyRule = {
  id: 'triage-read',
  kind: 'exact',
  agent_id: 'a1',
  integration_id: 'i1',
  tool: 'incident.get',
  effect: 'allow',
  reason: 'triage_reads',
};
const policy = (...rules: PolicyRule[]): PolicyDocument => ({
  schema: 'policy/v1',
  id: 'lab-default',
  rules,
});

describe('compareRules', () => {
  it('ignores order and lists grants first', () => {
    const deny = { ...rule, id: 'a-deny', effect: 'deny' as const };
    const added = { ...rule, id: 'z-new' };
    expect(compareRules(policy(rule, deny), policy(deny, rule))).toEqual([]);
    expect(
      compareRules(policy(deny), policy(added)).map((change) => [change.id, change.kind]),
    ).toEqual([
      ['z-new', 'added'],
      ['a-deny', 'removed'],
    ]);
  });

  it('marks a change as a grant only when it permits more', () => {
    const review = { ...rule, effect: 'require_approval' as const };
    expect(compareRules(policy(review), policy(rule))[0]?.grants).toBe(true);
    expect(compareRules(policy(rule), policy(review))[0]?.grants).toBe(false);
    expect(compareRules(policy(rule), policy({ ...rule, agent_id: 'a2' }))[0]?.grants).toBe(true);
    expect(compareRules(policy(rule), policy({ ...rule, reason: 'other' }))[0]?.grants).toBe(false);
  });
});

describe('compareRules on what a rule held back', () => {
  const deny = { ...rule, id: 'a-deny', effect: 'deny' as const };
  const review = { ...rule, id: 'a-review', effect: 'require_approval' as const };
  const grants = (before: PolicyDocument, after: PolicyDocument) =>
    compareRules(before, after).map((change) => [change.id, change.grants]);

  it('says that more is permitted when a deny goes and another rule then decides', () => {
    expect(grants(policy(rule, deny), policy(rule))).toEqual([['a-deny', true]]);
    expect(grants(policy(rule, review), policy(rule))).toEqual([['a-review', true]]);
    expect(grants(policy(rule, deny), policy(rule, { ...deny, tool: 'incident.close' }))).toEqual([
      ['a-deny', true],
    ]);
    expect(grants(policy(rule, deny), policy(rule, { ...deny, effect: 'allow' }))).toEqual([
      ['a-deny', true],
    ]);
  });

  it('does not say it while nothing allows the request, or a deny still holds it', () => {
    expect(grants(policy(deny), policy())).toEqual([['a-deny', false]]);
    expect(grants(policy(deny), policy(deny, rule))).toEqual([['triage-read', false]]);
    expect(grants(policy(rule, deny), policy(deny))).toEqual([['triage-read', false]]);
  });

  it('names the rule that decides, not one that decides nothing', () => {
    expect(grants(policy(), policy(rule, review))).toEqual([
      ['a-review', true],
      ['triage-read', false],
    ]);
    const second = { ...review, id: 'b-review' };
    expect(grants(policy(rule, deny, review, second), policy(rule, review))).toEqual([
      ['a-deny', true],
      ['b-review', false],
    ]);
    // The first of two equal rules decides, so the new one changes nothing.
    const later = { ...rule, id: 'z-new' };
    expect(grants(policy(rule, deny), policy(rule, later))).toEqual([
      ['a-deny', true],
      ['z-new', false],
    ]);
  });

  it('names a grant exactly when more is permitted, for every pair of small policies', () => {
    const effects = [null, 'deny', 'require_approval', 'allow'] as const;
    const all = effects.flatMap((a) => effects.flatMap((b) => effects.map((c) => [a, b, c])));
    const policies = all.map((three) => ({
      permits: three.includes('deny') ? 0 : three.includes('require_approval') ? 1 : 2,
      any: three.some(Boolean),
      document: policy(
        ...three.flatMap((effect, index) =>
          effect ? [{ ...rule, id: `rule-${String(index)}`, effect }] : [],
        ),
      ),
    }));
    const wrong = policies.flatMap((from) =>
      policies.filter((to) => {
        const more = (to.any ? to.permits : 0) > (from.any ? from.permits : 0);
        const named = grants(from.document, to.document).filter(([, grant]) => grant).length;
        return more ? named === 0 : named > 0;
      }),
    );
    expect(policies).toHaveLength(64);
    expect(wrong).toEqual([]);
  });

  it('does not blame a change that only came along', () => {
    expect(grants(policy(rule, deny), policy({ ...rule, reason: 'other_reason' }))).toEqual([
      ['a-deny', true],
      ['triage-read', false],
    ]);
  });
});

describe('problems', () => {
  it('finds values the server could not read', () => {
    const broken = { ...rule, id: 'Bad ID', tool: '', reason: 'x' };
    expect(localProblems(policy(rule, broken)).map((problem) => problem.path)).toEqual([
      'rules[1].id',
      'rules[1].tool',
      'rules[1].reason',
    ]);
  });

  it('places a problem at its field', () => {
    expect(placeProblem({ path: 'rules[2].effect', code: 'x' })).toMatchObject({
      rule: 2,
      field: 'effect',
    });
    expect(placeProblem({ path: 'schema', code: 'x' })).toMatchObject({ rule: null, field: null });
    expect(placeProblem({ path: 'rules', code: 'x' })).toMatchObject({ rule: null, field: null });
  });
});

describe('fingerprint', () => {
  it('changes with any field of any rule', () => {
    const before = fingerprint(policy(rule));
    expect(fingerprint(policy({ ...rule }))).toBe(before);
    expect(fingerprint(policy({ ...rule, effect: 'deny' }))).not.toBe(before);
    expect(fingerprint(policy(rule, rule))).not.toBe(before);
  });
});
