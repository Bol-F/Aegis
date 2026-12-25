import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import type { PolicyDocument, PolicyRule, Problem } from '../src/api/types.ts';
import { problemsOf, repeatsName } from './check.ts';
import { differences, rulesFor, TOOLS } from './rules.ts';
import { idOf } from './world.ts';

// The server runs the same documents in cmd/aegis/shared_test.go. A browser test can then not
// rely on a policy that the server refuses.

interface Case {
  name: string;
  document?: Record<string, unknown>;
  rules?: Record<string, unknown>[];
  repeat?: number;
  problems: Problem[];
}

interface Pair {
  name: string;
  before: Record<string, unknown>[];
  after: Record<string, unknown>[];
  changes: unknown[];
}

const [agent, other, integration] = ['agent', 'other', 'integration'].map(idOf) as [
  string,
  string,
  string,
];
const read = (name: string): unknown =>
  JSON.parse(
    readFileSync(new URL(`../../tests/fixtures/policies/${name}`, import.meta.url), 'utf8')
      .replaceAll('$agent', agent)
      .replaceAll('$other', other)
      .replaceAll('$stranger', idOf('stranger')),
  );
const { cases } = read('problems.json') as { cases: Case[] };
const { cases: pairs } = read('changes.json') as { cases: Pair[] };

/** Null takes a member away. */
const change = (from: object, by: object = {}) =>
  Object.fromEntries(Object.entries({ ...from, ...by }).filter(([, value]) => value !== null));

const plain = (index: number) => ({
  id: `rule-${String(index)}`,
  kind: 'exact',
  agent_id: agent,
  integration_id: integration,
  tool: 'incident.close',
  effect: 'deny',
  reason: 'synthetic_reason',
});

describe('the mock', () => {
  it.each(cases.map((each) => [each.name, each] as const))(
    'finds what the server finds: %s',
    (_, each) => {
      const rules = each.rules ?? Array.from({ length: each.repeat ?? 1 }, () => ({}));
      const document = change(
        {
          schema: 'policy/v2',
          id: 'synthetic-policy',
          rules: rules.map((rule, index) => change(plain(index), rule) as unknown as PolicyRule),
        },
        each.document,
      ) as unknown as PolicyDocument;
      const least = { 'incident.get': 'allow', 'incident.close': 'require_approval' };
      const references = { agents: [agent, other], integrations: { [integration]: least } };
      expect(problemsOf(document, references)).toEqual(each.problems);
    },
  );

  it.each(pairs.map((each) => [each.name, each] as const))(
    'compares as the server does: %s',
    (_, { before, after, changes }) => {
      const [had, has] = [before, after].map((list) =>
        list.map((rule, index) => ({ ...plain(index), ...rule }) as unknown as PolicyRule),
      ) as [PolicyRule[], PolicyRule[]];
      const found = Object.keys(TOOLS).flatMap((tool) => {
        const of = (rules: PolicyRule[]) => {
          const document = { schema: 'policy/v2', id: 'synthetic-policy', rules };
          return rulesFor(document, agent, integration, tool);
        };
        return differences(of(had), of(has), tool).map((each) => ({
          ...each,
          tool,
          before: each.before.decision,
          after: each.after.decision,
        }));
      });
      expect(found).toEqual(changes);
    },
  );

  it('sees a name that occurs twice in one object', () => {
    expect(repeatsName('{"a": {"b": 1, "c": [{"b": "a:"}, {"b": ":"}]}, "b": "a"}')).toBe(false);
    expect(repeatsName('{"a": 1, "b": {"a": 1}, "a": 2}')).toBe(true);
    expect(repeatsName('{"a": [{"b" : "\\"", "\\u0062": 1}]}')).toBe(true);
  });
});
