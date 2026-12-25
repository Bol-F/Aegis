import { describe, expect, it } from 'vitest';
import type { PolicyDocument, PolicyRule } from '../../api/types.ts';
import {
  compareGroups,
  compareRules,
  compareValues,
  idProblems,
  localProblems,
  placeProblem,
} from './diff.ts';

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
    const deep = placeProblem({
      path: 'rules[0].params.arguments.level',
      code: 'x',
    });
    expect(deep).toMatchObject({ rule: 0, field: 'params.arguments.level' });
    expect(placeProblem({ path: 'groups.triage', code: 'x' }).rule).toBeNull();
    expect(placeProblem({ path: 'schema', code: 'x' })).toMatchObject({
      rule: null,
      field: null,
    });
    expect(placeProblem({ path: 'rules', code: 'x' })).toMatchObject({
      rule: null,
      field: null,
    });
  });
});

describe('what a list of rules cannot tell', () => {
  const limit: PolicyRule = {
    ...rule,
    id: 'hourly-reads',
    kind: 'limit@1',
    effect: 'deny',
    params: { calls: 20, per: 'hour' },
  };
  const newer = (...rules: PolicyRule[]): PolicyDocument => ({
    ...policy(...rules),
    schema: 'policy/v2',
  });

  it('is who gets more, once a rule depends on the request or names a group', () => {
    const conditional = {
      ...rule,
      kind: 'conditional@1',
      params: { resource: { equals: 'a' } },
    };
    const { agent_id: _agent, ...noAgent } = rule;
    const group = { ...noAgent, agent_group: 'triage' };
    for (const other of [limit, conditional, group, { ...rule, kind: 'later@1' }]) {
      const added = compareRules(policy(), newer(other));
      expect(added.map((change) => change.grants)).toEqual([null]);
      expect(compareRules(newer(other), policy()).map((change) => change.grants)).toEqual([null]);
    }
  });

  it('is not hidden: every part of a rule counts as a difference', () => {
    const changed = (params: PolicyRule['params']) =>
      compareRules(newer(limit), newer({ ...limit, ...(params ? { params } : {}) })).length;
    expect(changed({ per: 'hour', calls: 20 })).toBe(0);
    expect(changed({ calls: 21, per: 'hour' })).toBe(1);
    expect(changed({ calls: 20, per: 'minute' })).toBe(1);
    expect(compareRules(newer(rule), newer({ ...rule, kind: 'later@1' }))).toHaveLength(1);
  });

  it('names the agents that joined or left a group', () => {
    const groups = (value: Record<string, string[]>) => ({
      ...newer(),
      groups: value,
    });
    expect(compareGroups(groups({ a: ['1', '2'] }), groups({ a: ['2', '1'] }))).toEqual([]);
    expect(
      compareGroups(groups({ a: ['1', '2'], b: ['3'] }), groups({ a: ['2', '4'], c: [] })),
    ).toEqual([
      { name: 'a', kind: 'changed', joined: ['4'], left: ['1'] },
      { name: 'b', kind: 'removed', joined: [], left: ['3'] },
      { name: 'c', kind: 'added', joined: [], left: [] },
    ]);
    expect(compareGroups(policy(), groups({ a: ['1'] }))).toHaveLength(1);
  });
});

describe('compareValues', () => {
  const reads = (values: string[], more: PolicyRule['params'] = {}): PolicyRule => ({
    ...rule,
    kind: 'conditional@1',
    params: { resource: { in: values }, ...more },
  });

  it('says which values came and went in a list that is long', () => {
    const [four, other] = [reads(['a', 'b', 'c', 'd']), reads(['a', 'b', 'c', 'x', 'y'])];
    expect(compareValues(four, other)).toEqual([
      { name: 'the resource', added: ['x', 'y'], removed: ['d'] },
    ]);
    expect(compareValues(other, four)).toEqual([
      { name: 'the resource', added: ['d'], removed: ['x', 'y'] },
    ]);
  });

  it('says nothing where both sentences show it, or where nothing changed', () => {
    const four = reads(['a', 'b', 'c', 'd']);
    expect(compareValues(four, reads(['d', 'c', 'b', 'a']))).toEqual([]);
    expect(compareValues(reads(['a']), reads(['b']))).toEqual([]);
    expect(compareValues(four, rule)).toEqual([]);
    expect(compareValues(null, four)).toEqual([]);
    expect(compareValues(four, null)).toEqual([]);
  });

  it('keeps an argument apart from the resource', () => {
    const levels = (last: number) =>
      reads(['a'], { arguments: { level: { in: [1, 2, 3, last] } } });
    expect(compareValues(levels(4), levels(5))).toEqual([
      { name: 'level', added: ['5'], removed: ['4'] },
    ]);
  });
});

describe('a group named like a member of every object', () => {
  it('is compared like any other', () => {
    const document = policy(rule);
    const more = { ...document, groups: { constructor: ['a1'] } };
    expect(compareGroups(document, more)).toHaveLength(1);
    expect(compareGroups(more, document)).toHaveLength(1);
    expect(compareGroups(more, more)).toEqual([]);
  });
});

describe('idProblems', () => {
  const id = '0190A5B2-0000-7000-8000-000000000001';

  it('finds a name in the place of an ID', () => {
    const text = JSON.stringify({
      groups: { crew: [id, 'triage-bot'], night: [id] },
      rules: [
        { agent_id: id, integration_id: 'INTEGRATION_ID' },
        { agent_group: 'crew', integration_id: id },
        { agent_id: 'triage-bot', integration_id: id },
      ],
    });
    expect(idProblems(text)).toEqual([
      { path: 'groups.crew', code: 'not_an_id' },
      { path: 'rules[0].integration_id', code: 'not_an_id' },
      { path: 'rules[2].agent_id', code: 'not_an_id' },
    ]);
  });

  it('leaves everything else that is wrong to the server', () => {
    const odd = ['{}', '{"rules": 5, "groups": 5}', '{"rules": [null, 5, {"agent_id": 5}]}'];
    for (const text of odd) expect(idProblems(text)).toEqual([]);
    expect(idProblems('{"groups": {"crew": "triage-bot"}}')).toEqual([]);
  });
});
