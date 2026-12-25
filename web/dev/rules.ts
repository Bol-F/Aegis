// Decides requests as the gateway does, for the rules of policy/v1 and policy/v2, and
// compares two policies as internal/policy/compare.go does.
import type {
  Decision,
  PolicyDocument,
  PolicyRule,
  RequestExample,
  RuleCondition,
  Verdict,
} from '../src/api/types.ts';
import { lookup } from '../src/lookup.ts';

export type Value = string | number | boolean;

/** What the input schema of a tool says about one argument. Every one is required. */
export interface Argument {
  type: 'string' | 'integer';
  pattern?: RegExp;
  enum?: readonly string[];
  least?: number;
  most?: number;
}

/** The argument that names the object of both tools. */
export const RESOURCE = 'incident_id';
const incident: Argument = { type: 'string', pattern: /^INC-[0-9]{1,10}$/ };

/** The tools of internal/connectors/tickets. `check.test.ts` compares them with the server. */
export const TOOLS: Record<string, Record<string, Argument>> = {
  'incident.close': {
    [RESOURCE]: incident,
    expected_version: { type: 'integer', least: 1, most: 2 ** 31 - 1 },
    resolution: { type: 'string', enum: ['resolved', 'duplicate'] },
  },
  'incident.get': { [RESOURCE]: incident },
};

export const typeOf = (value: unknown): string =>
  Number.isSafeInteger(value) ? 'integer' : typeof value;

/** Whether a request can have this value. */
export function accepts(argument: Argument, value: Value): boolean {
  if (typeOf(value) !== argument.type) return false;
  if (typeof value === 'number') {
    return value >= (argument.least ?? value) && value <= (argument.most ?? value);
  }
  const text = String(value);
  return (argument.enum?.includes(text) ?? true) && (argument.pattern?.test(text) ?? true);
}

/** Stands for every text that no rule names. */
const OTHER = Symbol('other');

export interface MockRequest {
  values: Record<string, Value | typeof OTHER>;
  calls: Record<string, number>;
}

/** So many kinds of requests and examples are compared at most. */
const KINDS = 4096;
const WAYS = 5;

const order = { deny: 0, require_approval: 1, allow: 2 };

export function conditionsOf(rule: PolicyRule): [name: string, condition: RuleCondition][] {
  const { resource, arguments: named } = rule.params ?? {};
  return [
    ...(resource ? [[RESOURCE, resource] as [string, RuleCondition]] : []),
    ...Object.entries(named ?? {}),
  ];
}

/** Whether a value meets a condition, or null if that is not known. */
export function meets(
  condition: RuleCondition,
  value: MockRequest['values'][string] | undefined,
): boolean | null {
  if (value === undefined) return null;
  if (value === OTHER) return false;
  const { equals, in: listed, at_least: least, at_most: most } = condition;
  if (least !== undefined || most !== undefined) {
    if (typeof value !== 'number') return null;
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
          : lookup(document.groups ?? {}, rule.agent_group)?.includes(agent) === true),
    )
    .sort((a, b) => (a.id < b.id ? -1 : 1));
}

const NOBODY: Verdict = { decision: 'deny', reason: 'no_grant', rule: null };
const by = (rule: PolicyRule): Verdict => ({
  decision: rule.effect,
  reason: rule.reason,
  rule: rule.id,
});

export function decide(rules: readonly PolicyRule[], request: MockRequest): Verdict {
  const answers = rules.map((rule) => applies(rule, request));
  const first = (effect: Decision, answer: boolean | null) =>
    rules.find((rule, index) => rule.effect === effect && answers[index] === answer);
  let open: PolicyRule | undefined;
  for (const effect of ['deny', 'require_approval', 'allow'] as const) {
    const rule = first(effect, true);
    if (rule && open) return { decision: 'deny', reason: 'condition_unclear', rule: open.id };
    if (rule) return by(rule);
    open ??= first(effect, null);
  }
  return NOBODY;
}

/** An argument or a window, with one value for each way in which the rules can answer. */
type Dimension =
  | { argument: string; values: (Value | typeof OTHER)[]; alike: number[] }
  | { window: string; counts: number[] };

const sizeOf = (one: Dimension) => ('window' in one ? one.counts : one.values).length;

function dimensionsOf(rules: readonly PolicyRule[], tool: string): Dimension[] {
  const named = new Map<string, RuleCondition[]>();
  const counts = new Map<string, Set<number>>();
  for (const rule of rules) {
    const { calls, per } = rule.params ?? {};
    if (calls !== undefined && per !== undefined) {
      counts.set(per, (counts.get(per) ?? new Set([0])).add(calls));
    }
    for (const [name, condition] of conditionsOf(rule)) {
      named.set(name, [...(named.get(name) ?? []), condition]);
    }
  }
  return [
    ...[...named].sort().map(([argument, conditions]): Dimension => {
      const schema = TOOLS[tool]?.[argument] ?? { type: 'string' };
      return { argument, ...distinct(schema, candidates(schema, conditions), conditions) };
    }),
    ...['minute', 'hour'].flatMap((window): Dimension[] => {
      const of = counts.get(window);
      return of ? [{ window, counts: [...of].sort((a, b) => a - b) }] : [];
    }),
  ];
}

/** Values that a request can have. The conditions change their answer only at these. */
function candidates(
  schema: Argument,
  conditions: readonly RuleCondition[],
): (Value | typeof OTHER)[] {
  const near = (edge: number): Value[] => [edge, edge - 1, edge + 1];
  const values: Value[] = [
    ...(schema.enum ?? []),
    ...conditions.flatMap(({ equals, in: listed = [], at_least, at_most }) =>
      [equals, ...listed, at_least, at_most].flatMap((value) =>
        value === undefined ? [] : typeof value === 'number' ? near(value) : [value],
      ),
    ),
    ...[schema.least, schema.most].filter((edge) => edge !== undefined),
  ].filter((value) => accepts(schema, value));
  const open = schema.type === 'string' && !schema.enum;
  const named = new Set<Value | typeof OTHER>(open ? [OTHER] : []);
  for (const value of values) named.add(value);
  return [...named];
}

/** Keeps the first value for each way to answer, and counts the further ones like it. */
function distinct(
  schema: Argument,
  all: (Value | typeof OTHER)[],
  conditions: readonly RuleCondition[],
) {
  const [values, alike, seen]: [typeof all, number[], string[]] = [[], [], []];
  const numbers: { value: number; at: number }[] = [];
  const count = (at: number, more: number) => {
    alike[at] = (alike[at] ?? 0) + more;
  };
  for (const value of all) {
    const answers = conditions.map((condition) => String(meets(condition, value))).join();
    const known = seen.indexOf(answers);
    const at = known === -1 ? seen.length : known;
    if (known === -1) {
      seen.push(answers);
      values.push(value);
      alike.push(0);
    } else count(at, 1);
    if (typeof value === 'number') numbers.push({ value, at });
  }
  // The numbers between two of these are like the lower one. The schema of every tool here
  // names the least and the most, so none is beyond them.
  if (schema.type === 'integer') {
    numbers.sort((a, b) => a.value - b.value);
    for (const [index, { value, at }] of numbers.entries()) {
      count(at, (numbers[index + 1]?.value ?? value + 1) - value - 1);
    }
  }
  return { values, alike };
}

/** Every combination of places, the last one changing first. */
function places(dimensions: readonly Dimension[]): number[][] {
  return dimensions.reduce<number[][]>(
    (all, one) => all.flatMap((at) => Array.from({ length: sizeOf(one) }, (_, i) => [...at, i])),
    [[]],
  );
}

/** A request for these places, or null if there is none: a call of the last minute is also one of
 * the last hour. */
function requestAt(dimensions: readonly Dimension[], at: readonly number[]): MockRequest | null {
  const request: MockRequest = { values: {}, calls: {} };
  let made = 0;
  for (const [index, one] of dimensions.entries()) {
    const place = at[index] ?? 0;
    if ('window' in one) {
      const next = one.counts[place + 1];
      if (next !== undefined && made >= next) return null;
      made = Math.max(made, one.counts[place] ?? 0);
      request.calls[one.window] = made;
    } else {
      const value = one.values[place];
      if (value !== undefined) request.values[one.argument] = value;
    }
  }
  return request;
}

const isCountable = (dimensions: readonly Dimension[]) =>
  dimensions.reduce((product, one) => product * sizeOf(one), 1) <= KINDS;

/** No request gets more than this. As on the server, conditions that exclude each other are not
 * noticed. */
export function outlook(rules: readonly PolicyRule[]): { verdict: Verdict; depends: boolean } {
  const first = (effect: Decision, always: boolean) =>
    rules.find((rule) => rule.effect === effect && (rule.kind === 'exact') === always);
  const [deny, review, allow] = [
    first('deny', true),
    first('require_approval', true),
    first('allow', true),
  ];
  const [mayDeny, mayAsk] = [first('deny', false), first('require_approval', false)];
  if (deny) return { verdict: by(deny), depends: false };
  if (review) return { verdict: by(review), depends: mayDeny !== undefined };
  const granted = allow ?? first('allow', false);
  if (granted) {
    return { verdict: by(granted), depends: !allow || Boolean(mayDeny) || Boolean(mayAsk) };
  }
  return mayAsk ? { verdict: by(mayAsk), depends: true } : { verdict: NOBODY, depends: false };
}

/** Whether two lists of rules say the same, whatever their IDs and reasons are. */
function sayTheSame(before: readonly PolicyRule[], after: readonly PolicyRule[]): boolean {
  const [had, has] = [before, after].map(
    (rules) => new Set(rules.map((rule) => JSON.stringify([rule.effect, rule.kind, rule.params]))),
  ) as [Set<string>, Set<string>];
  return had.size === has.size && [...had].every((each) => has.has(each));
}

export interface Difference {
  before: Verdict;
  after: Verdict;
  widens: boolean;
  example: RequestExample | null;
  more: boolean;
}

/** Every way in which two policies decide the same request differently. */
export function differences(
  before: readonly PolicyRule[],
  after: readonly PolicyRule[],
  tool: string,
): Difference[] {
  if (sayTheSame(before, after)) return [];
  const dimensions = dimensionsOf([...before, ...after], tool);
  if (!isCountable(dimensions)) {
    const [from, to] = [outlook(before).verdict, outlook(after).verdict];
    return [{ before: from, after: to, widens: true, example: null, more: false }];
  }
  const kinds = places(dimensions).flatMap((at) => {
    const request = requestAt(dimensions, at);
    if (!request) return [];
    const [from, to] = [decide(before, request), decide(after, request)];
    return [{ at, request, from, to, pair: `${from.decision} ${to.decision}`, covered: false }];
  });
  type Kind = (typeof kinds)[number];
  const found: (Difference & { pair: string })[] = [];
  for (const kind of kinds) {
    if (kind.from.decision === kind.to.decision || kind.covered) continue;
    const ways = found.filter((each) => each.pair === kind.pair);
    const last = ways.at(-1);
    if (last && ways.length === WAYS) {
      last.more = true;
      continue;
    }
    // A dimension is left out if the difference holds for all of its values.
    const free = dimensions.map(() => false);
    const like = (at: readonly number[]) => (each: Kind) =>
      each.at.every((place, index) => free[index] === true || place === at[index]);
    const holds = (at: readonly number[]) =>
      kinds.filter(like(at)).every((each) => each.pair === kind.pair);
    for (const index of free.keys()) {
      free[index] = true;
      free[index] = holds(kind.at);
    }
    const cover = (at: readonly number[]) => {
      for (const each of kinds.filter(like(at))) each.covered ||= each.pair === kind.pair;
    };
    cover(kind.at);
    const example: RequestExample = { arguments: {}, alike: {}, other: [], absent: [], calls: {} };
    for (const [index, one] of dimensions.entries()) {
      if (free[index] === true) continue;
      if ('window' in one) {
        example.calls[one.window] = kind.request.calls[one.window] ?? 0;
        // The difference goes on until the next limit that ends it.
        let on = kind.at;
        while ((on[index] ?? 0) + 1 < one.counts.length) {
          on = on.with(index, (on[index] ?? 0) + 1);
          if (!holds(on)) break;
          cover(on);
        }
        continue;
      }
      const value = kind.request.values[one.argument];
      const alike = one.alike[kind.at[index] ?? 0] ?? 0;
      if (value === OTHER) example.other.push(one.argument);
      else if (value !== undefined) example.arguments[one.argument] = value;
      if (alike > 0) example.alike[one.argument] = alike;
    }
    const widens = order[kind.to.decision] > order[kind.from.decision];
    const { from, to, pair } = kind;
    found.push({ before: from, after: to, widens, example, more: false, pair });
  }
  return found.map(({ pair: _pair, ...each }) => each);
}
