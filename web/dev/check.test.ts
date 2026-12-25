import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import type { PolicyDocument, PolicyRule, Problem } from '../src/api/types.ts';
import { problemsOf, repeatsName, RESERVED } from './check.ts';
import { differences, outlook, rulesFor, TOOLS } from './rules.ts';
import { idOf } from './world.ts';

// The server runs the same documents in cmd/aegis/shared_test.go. A browser test should not rely
// on a policy that the server refuses. What none of the documents covers can still differ.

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
  /** For each tool the most that a request gets then, and whether others get less. */
  access: Record<string, [string, boolean]>;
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
const { cases, reserved } = read('problems.json') as { cases: Case[]; reserved: string[] };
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
    (_, { before, after, changes, access }) => {
      const [had, has] = [before, after].map((list) =>
        list.map((rule, index) => ({ ...plain(index), ...rule }) as unknown as PolicyRule),
      ) as [PolicyRule[], PolicyRule[]];
      const of = (rules: PolicyRule[], tool: string) => {
        const document = { schema: 'policy/v2', id: 'synthetic-policy', rules };
        return rulesFor(document, agent, integration, tool);
      };
      const found = Object.keys(TOOLS).flatMap((tool) =>
        differences(of(had, tool), of(has, tool), tool).map((each) => ({
          ...each,
          tool,
          before: each.before.decision,
          after: each.after.decision,
        })),
      );
      expect(found).toEqual(changes);
      const most = Object.keys(TOOLS).map((tool) => {
        const { verdict, depends } = outlook(of(has, tool));
        return [tool, [verdict.decision, depends]];
      });
      expect(Object.fromEntries(most)).toEqual(access);
    },
  );

  it('reserves the same reasons as the server', () => {
    expect(RESERVED).toEqual(reserved);
  });

  it('sees a name that occurs twice in one object', () => {
    expect(repeatsName('{"a": {"b": 1, "c": [{"b": "a:"}, {"b": ":"}]}, "b": "a"}')).toBe(false);
    expect(repeatsName('{"a": 1, "b": {"a": 1}, "a": 2}')).toBe(true);
    expect(repeatsName('{"a": [{"b" : "\\"", "\\u0062": 1}]}')).toBe(true);
  });
});
