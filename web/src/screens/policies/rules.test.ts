import { describe, expect, it } from 'vitest';
import type { Decision, PolicyRule } from '../../api/types.ts';
import { findRules, ruleRows, rulesInWords } from './rules.ts';

const rule = (id: string, agent: string, tool: string, effect: Decision): PolicyRule => ({
  id,
  kind: 'exact',
  agent_id: agent,
  integration_id: 'i1',
  tool,
  effect,
  reason: `${id}_reason`,
});

const labels = {
  agents: { a1: 'triage-bot', a2: 'Intake-Bot' },
  integrations: { i1: 'lab-tickets' },
};
const rows = ruleRows(
  [
    rule('r1', 'a1', 'incident.get', 'allow'),
    rule('r2', 'a1', 'incident.close', 'deny'),
    rule('r3', 'a2', 'incident.close', 'require_approval'),
    rule('r4', 'gone', 'incident.get', 'allow'),
  ],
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
    const found = ruleRows(same, labels).map((row) => [row.rule.id, row.overruledBy]);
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
