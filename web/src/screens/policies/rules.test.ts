import { describe, expect, it } from 'vitest';
import type { Decision, PolicyDocument, PolicyRule } from '../../api/types.ts';
import { findRules, isKnown, ruleRows, rulesInWords, whenInWords } from './rules.ts';

const rule = (id: string, agent: string, tool: string, effect: Decision): PolicyRule => ({
  id,
  kind: 'exact',
  agent_id: agent,
  integration_id: 'i1',
  tool,
  effect,
  reason: `${id}_reason`,
});

const policy = (rules: PolicyRule[], groups?: Record<string, string[]>): PolicyDocument => ({
  schema: groups ? 'policy/v2' : 'policy/v1',
  id: 'lab-default',
  ...(groups ? { groups } : {}),
  rules,
});

const labels = {
  agents: { a1: 'triage-bot', a2: 'Intake-Bot' },
  integrations: { i1: 'lab-tickets' },
};
const rows = ruleRows(
  policy([
    rule('r1', 'a1', 'incident.get', 'allow'),
    rule('r2', 'a1', 'incident.close', 'deny'),
    rule('r3', 'a2', 'incident.close', 'require_approval'),
    rule('r4', 'gone', 'incident.get', 'allow'),
  ]),
  labels,
);

describe('rules of a policy', () => {
  it('stand together by agent, and an agent without a name keeps its ID', () => {
    expect(rows.map((row) => [row.agent, row.rule.id])).toEqual([
      ['gone', 'r4'],
      ['Intake-Bot', 'r3'],
      ['triage-bot', 'r2'],
      ['triage-bot', 'r1'],
    ]);
  });

  it.each([
    ['', ['r4', 'r3', 'r2', 'r1']],
    ['  TRIAGE  close ', ['r2']],
    ['review', ['r3']],
    // The words of the table, and the shorter ones of the sentence above it.
    ['Review required', ['r3']],
    ['denied', ['r2']],
    ['allowed', ['r4', 'r1']],
    ['allow', ['r4', 'r1']],
    ['lab-tickets r4_reason', ['r4']],
    ['nothing', []],
  ])('are found by %o', (query, ids) => {
    expect(findRules(rows, query).map((row) => row.rule.id)).toEqual(ids);
  });

  it('name the stricter rule that decides in their place', () => {
    const same = [
      rule('a-read', 'a1', 'incident.get', 'allow'),
      rule('m-read', 'a1', 'incident.get', 'require_approval'),
      rule('z-freeze', 'a1', 'incident.get', 'deny'),
      rule('b-freeze', 'a1', 'incident.get', 'deny'),
      rule('close', 'a1', 'incident.close', 'allow'),
      { ...rule('elsewhere', 'a1', 'incident.get', 'allow'), integration_id: 'i2' },
      rule('other-agent', 'a2', 'incident.get', 'allow'),
    ];
    const found = ruleRows(policy(same), labels).map((row) => [row.rule.id, row.overruledBy]);
    expect(Object.fromEntries(found)).toEqual({
      'a-read': 'b-freeze',
      'm-read': 'b-freeze',
      'z-freeze': null,
      'b-freeze': null,
      close: null,
      elsewhere: null,
      'other-agent': null,
    });
  });

  it('are counted in words', () => {
    expect(rulesInWords(rows)).toBe('4 rules for 3 agents: 2 allow, 1 needs a review, 1 deny.');
    expect(rulesInWords(rows.slice(0, 1))).toBe(
      '1 rule for 1 agent: 1 allow, 0 need a review, 0 deny.',
    );
  });
});

describe('rules with conditions, limits and groups', () => {
  const conditional = (id: string, params: PolicyRule['params'], effect: Decision = 'allow') => ({
    ...rule(id, 'a1', 'incident.get', effect),
    kind: 'conditional@1',
    ...(params ? { params } : {}),
  });
  const limit = { calls: 20, per: 'hour' };
  const newer = policy([], {});

  it.each([
    [{ resource: { equals: 'INC-1' } }, 'Only if the resource is INC-1'],
    [{ arguments: { urgent: { equals: false } } }, 'Only if urgent is false'],
    [{ arguments: { level: { in: [1, 2, 3] } } }, 'Only if level is 1, 2 or 3'],
    [{ arguments: { level: { in: [1, 2, 3, 4, 5] } } }, 'Only if level is 1, 2, 3, 4 or 5'],
    [
      { arguments: { level: { at_least: 0, at_most: 5 } } },
      'Only if level is at least 0 and at most 5',
    ],
    [
      { resource: { in: ['a', 'b'] }, arguments: { level: { at_most: 5 } } },
      'Only if the resource is a or b, and level is at most 5',
    ],
  ])('say when they apply: %o', (params, words) => {
    expect(whenInWords(conditional('c', params), newer)).toBe(words);
  });

  it('are cut in the table and found by every value', () => {
    const params = { resource: { in: ['INC-1', 'INC-2', 'INC-3', 'INC-1045'] } };
    const later = { ...conditional('d', undefined), kind: 'later@1', params: { on: ['monday'] } };
    const found = ruleRows(
      policy([conditional('c', params), later as unknown as PolicyRule], {}),
      labels,
    );
    expect(found[0]).toMatchObject({
      when: 'Only if the resource is INC-1, INC-2, INC-3 or 1 more',
      whenInFull: 'Only if the resource is INC-1, INC-2, INC-3 or INC-1045',
    });
    expect(findRules(found, 'INC-1045').map((row) => row.rule.id)).toEqual(['c']);
    expect(findRules(found, '1 more').map((row) => row.rule.id)).toEqual([]);
    expect(findRules(found, 'monday').map((row) => row.rule.id)).toEqual(['d']);
  });

  it('say that every agent of a group has its own count', () => {
    const { agent_id: _agent, ...noAgent } = rule('l', '', 't', 'deny');
    const counted = { ...noAgent, kind: 'limit@1', params: limit };
    expect(whenInWords({ ...counted, agent_id: 'a1' }, newer)).toBe(
      'After 20 calls within one hour',
    );
    expect(whenInWords({ ...counted, agent_group: 'triage' }, newer)).toBe(
      'After 20 calls of one agent within one hour',
    );
  });

  it('are not explained if the version or a part of the rule is unknown', () => {
    const later = { ...policy([], {}), schema: 'policy/v3' };
    const plain = [rule('a', 'a1', 't', 'deny'), rule('b', 'a1', 't', 'allow')];
    const until = { ...plain[0], only_until: '2027-01-01' } as unknown as PolicyRule;
    const cases = [
      { document: { ...later, rules: plain }, explained: [false, false] },
      { document: policy([until, ...plain.slice(1)]), explained: [false, true] },
      { document: policy(plain), explained: [true, true] },
    ];
    for (const { document, explained } of cases) {
      const found = ruleRows(document, labels);
      expect(found.map((row) => row.when === null)).toEqual(explained);
      // What is not understood overrules nothing.
      expect(found[1]?.overruledBy).toBe(explained[0] === true ? 'a' : null);
    }
    expect(isKnown(later)).toBe(false);
    expect(isKnown({ ...newer, until: 'x' } as unknown as PolicyDocument)).toBe(false);
    expect(isKnown(newer)).toBe(true);
  });

  it('name nobody for a group that the document does not have', () => {
    const { agent_id: _agent, ...noAgent } = rule('r', '', 't', 'deny');
    const document = policy([{ ...noAgent, agent_group: 'constructor' }], {});
    expect(ruleRows(document, labels)[0]).toMatchObject({
      agent: 'Group constructor',
      members: [],
    });
  });

  it('are still listed if a later version describes a group in another way', () => {
    const { agent_id: _agent, ...noAgent } = rule('r', '', 't', 'deny');
    const later = {
      ...policy([{ ...noAgent, agent_group: 'crew' }]),
      schema: 'policy/v3',
      groups: { crew: { owner: 'a1' } },
    } as unknown as PolicyDocument;
    expect(ruleRows(later, labels)[0]).toMatchObject({ agent: 'Group crew', members: [] });
  });

  it('do not guess what this page does not know', () => {
    const unknown = 'In cases that this page cannot explain. The document shows them.';
    const odd: unknown[] = [
      undefined,
      {},
      { resource: { starts_with: 'INC' } },
      { resource: { equals: 'a', not: 'b' } },
      { resource: { equals: 'a' }, weekdays: ['mon'] },
    ];
    for (const params of odd) {
      expect(whenInWords(conditional('c', params as PolicyRule['params']), newer)).toBe(unknown);
    }
    expect(
      whenInWords({ ...rule('l', 'a1', 't', 'deny'), kind: 'limit@2', params: limit }, newer),
    ).toBe(unknown);
    expect(whenInWords({ ...rule('l', 'a1', 't', 'deny'), kind: 'limit@1' }, newer)).toBe(unknown);
    expect(whenInWords(rule('r', 'a1', 't', 'deny'), newer)).toBeNull();
  });

  it('never overrule a rule that still applies to other requests', () => {
    const document = policy(
      [
        rule('all', 'a1', 'incident.get', 'allow'),
        conditional('some', { resource: { equals: 'a' } }, 'deny'),
        {
          ...rule('hourly', 'a1', 'incident.get', 'deny'),
          kind: 'limit@1',
          params: limit,
        },
        { ...rule('later', 'a1', 'incident.get', 'deny'), kind: 'later@1' },
      ],
      {},
    );
    expect(ruleRows(document, labels).map((row) => row.overruledBy)).toEqual([
      null,
      null,
      null,
      null,
    ]);
    // A plain rule does overrule a conditional one, whatever the request is.
    const frozen = policy([...document.rules, rule('freeze', 'a1', 'incident.get', 'deny')], {});
    const overruled = ruleRows(frozen, labels).filter((row) => row.overruledBy === 'freeze');
    expect(overruled.map((row) => row.rule.id)).toEqual(['all']);
  });

  it('name a group with its agents, and count them', () => {
    const { agent_id: _agent, ...noAgent } = rule('team', '', 'incident.get', 'allow');
    const document = policy(
      [
        { ...noAgent, agent_group: 'triage' },
        {
          ...noAgent,
          id: 'hourly',
          agent_group: 'triage',
          kind: 'limit@1',
          effect: 'deny',
          params: limit,
        },
        rule('own', 'a1', 'incident.close', 'deny'),
      ],
      { triage: ['a1', 'a2'] },
    );
    const found = ruleRows(document, labels);
    const team = found.find((row) => row.rule.id === 'team');
    expect(team).toMatchObject({
      agent: 'Group triage',
      members: ['Intake-Bot', 'triage-bot'],
    });
    expect(rulesInWords(found)).toBe(
      '3 rules for 2 agents: 1 allow, 0 need a review, 1 deny, 1 sets a limit.',
    );
    expect(
      findRules(found, 'intake')
        .map((row) => row.rule.id)
        .sort(),
    ).toEqual(['hourly', 'team']);
    expect(findRules(found, 'within one hour').map((row) => row.rule.id)).toEqual(['hourly']);
  });
});
