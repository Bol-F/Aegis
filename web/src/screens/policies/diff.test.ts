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
