// Decides requests as the gateway does, for the rules of policy/v1 and policy/v2.
// It tries the values that the rules name. The real server compares every request.
import type { PolicyDocument, PolicyRule, RuleCondition, Verdict } from '../src/api/types.ts';

type Value = string | number | boolean;

export interface MockRequest {
  /** `OTHER` stands for a value that no rule names, and null for none. */
  values: Record<string, Value | null>;
  calls: Record<string, number>;
}

export const OTHER = 'any other value';
/** The argument that names the object of both tools. */
export const RESOURCE = 'incident_id';
export const ARGUMENTS = [RESOURCE, 'expected_version', 'reason'];
const MOST = 2000;

const order = { deny: 0, require_approval: 1, allow: 2 };

function conditionsOf(rule: PolicyRule): [name: string, condition: RuleCondition][] {
  const { resource, arguments: named = {} } = rule.params ?? {};
  return [
    ...(resource ? [[RESOURCE, resource] as [string, RuleCondition]] : []),
    ...Object.entries(named),
  ];
}

function meets(condition: RuleCondition, value: Value | null | undefined): boolean | null {
  if (value === undefined || value === null) return null;
  const { equals, in: listed, at_least: least, at_most: most } = condition;
  if (least !== undefined || most !== undefined) {
    if (typeof value !== 'number') return value === OTHER ? false : null;
    return value >= (least ?? value) && value <= (most ?? value);
  }
  return equals === undefined ? (listed ?? []).includes(value as string) : equals === value;
}

/** Whether a rule applies, or null if the request does not say. */
function applies(rule: PolicyRule, { values, calls }: MockRequest): boolean | null {
  if (rule.kind === 'limit@1') {
    const { calls: limit = 0, per = '' } = rule.params ?? {};
    return (calls[per] ?? 0) >= limit;
  }
  const answers = conditionsOf(rule).map(([name, condition]) => meets(condition, values[name]));
  return answers.includes(false) ? false : answers.includes(null) ? null : true;
}

export function rulesFor(
  document: PolicyDocument,
  agent: string,
  integration: string,
  tool: string,
): PolicyRule[] {
  return document.rules
    .filter(
      (rule) =>
        rule.integration_id === integration &&
        rule.tool === tool &&
        (rule.agent_group === undefined
          ? rule.agent_id === agent
          : document.groups?.[rule.agent_group]?.includes(agent) === true),
    )
    .sort((a, b) => order[a.effect] - order[b.effect] || a.id.localeCompare(b.id));
}

export function decide(rules: readonly PolicyRule[], request: MockRequest): Verdict {
  const certain = rules.find((rule) => applies(rule, request) === true);
  if (!certain) return { decision: 'deny', reason: 'no_grant', rule: null };
  const unclear = rules.find(
    (rule) => applies(rule, request) === null && order[rule.effect] < order[certain.effect],
  );
  return unclear
    ? { decision: 'deny', reason: 'condition_unclear', rule: unclear.id }
    : { decision: certain.effect, reason: certain.reason, rule: certain.id };
}

/** One request for every combination that these rules can tell apart, or null for too many. */
export function requestsFor(rules: readonly PolicyRule[]): MockRequest[] | null {
  const values = new Map<string, Set<Value>>();
  const calls = new Map<string, Set<number>>();
  for (const rule of rules) {
    const { calls: limit, per } = rule.params ?? {};
    if (limit !== undefined && per !== undefined) {
      calls.set(per, (calls.get(per) ?? new Set([0])).add(limit));
    }
    for (const [name, { equals, in: listed = [], at_least, at_most }] of conditionsOf(rule)) {
      const known = values.get(name) ?? new Set<Value>();
      for (const value of [equals, ...listed]) if (value !== undefined) known.add(value);
      for (const edge of [at_least, at_most]) {
        if (edge !== undefined) [edge - 1, edge, edge + 1].forEach((each) => known.add(each));
      }
      values.set(name, known);
    }
  }
  let found: MockRequest[] = [{ values: {}, calls: {} }];
  for (const [name, known] of values) {
    found = found.flatMap((each) =>
      [...known, OTHER].map((value) => ({ ...each, values: { ...each.values, [name]: value } })),
    );
    if (found.length > MOST) return null;
  }
  for (const [per, counts] of calls) {
    found = found.flatMap((each) =>
      [...counts].map((count) => ({ ...each, calls: { ...each.calls, [per]: count } })),
    );
    if (found.length > MOST) return null;
  }
  return found;
}

const strictestFirst = (a: Verdict, b: Verdict) => order[a.decision] - order[b.decision];

/** The most that some request gets, and whether others get less. */
export function outlook(rules: readonly PolicyRule[]): { verdict: Verdict; depends: boolean } {
  const all = (requestsFor(rules) ?? []).map((request) => decide(rules, request));
  const [least, ...rest] = all.sort(strictestFirst);
  const most = rest.at(-1) ?? least ?? { decision: 'deny', reason: 'no_grant', rule: null };
  return { verdict: most, depends: least !== undefined && least.decision !== most.decision };
}

/** One example for each way in which a decision changes. */
export function differences(before: readonly PolicyRule[], after: readonly PolicyRule[]) {
  const requests = requestsFor([...before, ...after]);
  if (requests === null) {
    const [from, to] = [outlook(before).verdict, outlook(after).verdict];
    return [{ before: from, after: to, widens: true, example: null }];
  }
  const found = new Map<string, ReturnType<typeof differenceOf>>();
  for (const request of requests) {
    const difference = differenceOf(decide(before, request), decide(after, request), request);
    const key = `${difference.before.decision} ${difference.after.decision}`;
    if (difference.before.decision !== difference.after.decision && !found.has(key)) {
      found.set(key, difference);
    }
  }
  return [...found.values()];
}

function differenceOf(before: Verdict, after: Verdict, { values, calls }: MockRequest) {
  const named = Object.entries(values);
  return {
    before,
    after,
    widens: order[after.decision] > order[before.decision],
    example: {
      arguments: Object.fromEntries(
        named.filter((each): each is [string, Value] => each[1] !== OTHER && each[1] !== null),
      ),
      other: named.filter(([, value]) => value === OTHER).map(([name]) => name),
      absent: named.filter(([, value]) => value === null).map(([name]) => name),
      calls,
    },
  };
}
