// Finds the problems of a policy as internal/policy does. `check.test.ts` compares both.
import type { PolicyDocument, PolicyRule, Problem, RuleCondition } from '../src/api/types.ts';
import { lookup } from '../src/lookup.ts';
import {
  accepts,
  type Argument,
  conditionsOf,
  meets,
  RESOURCE,
  TOOLS,
  typeOf,
  type Value,
} from './rules.ts';

/** What the server accepts as a new name. */
export const NAME = /^[a-z][a-z0-9-]{1,62}$/;
const REASON = /^[a-z][a-z0-9_]{2,62}$/;
/** Some of the reasons that only Aegis gives. */
const RESERVED = ['no_grant', 'agent_inactive', 'completed', 'condition_unclear'];
const OPERATORS = ['equals', 'in', 'at_least', 'at_most'];
const APPLYING = 100;
const BYTES = 64 * 1024;

const reach: Record<string, number> = { deny: 0, require_approval: 1, allow: 2 };

export interface References {
  agents: readonly string[];
  /** The integrations with the least decision for each of their tools. */
  integrations: Readonly<Record<string, Readonly<Record<string, string>>>>;
}

const isObject = (value: unknown): boolean =>
  typeof value === 'object' && value !== null && !Array.isArray(value);
const onlyHas = (value: object, names: readonly string[]) =>
  Object.keys(value).every((name) => names.includes(name));

/** Whether an object in valid JSON has a name twice. Reading it would hide that. */
export function repeatsName(text: string): boolean {
  const open: Set<string>[] = [];
  for (const [token] of text.matchAll(/"(?:[^"\\]|\\.)*"(?:\s*:)?|[{}[\]]/g)) {
    if (token === '{' || token === '[') open.push(new Set());
    else if (token === '}' || token === ']') open.pop();
    else if (token.endsWith(':')) {
      const name = JSON.parse(token.slice(0, -1)) as string;
      if (open.at(-1)?.has(name)) return true;
      open.at(-1)?.add(name);
    }
  }
  return false;
}

/** The type of the values that a condition names, or null for one that cannot be read. */
function typeIn(condition: RuleCondition): string | null {
  const { equals, in: listed, at_least: least, at_most: most } = condition;
  const forms = [equals, listed, least ?? most].filter((form) => form !== undefined);
  if (forms.length !== 1) return null;
  if (least !== undefined || most !== undefined) {
    const whole = [least, most].every((end) => end === undefined || typeOf(end) === 'integer');
    return whole && (least ?? -Infinity) <= (most ?? Infinity) ? 'integer' : null;
  }
  const values: unknown[] = equals === undefined ? (listed ?? []) : [equals];
  const [type, ...others] = new Set(values.map(typeOf));
  const known = type !== undefined && ['string', 'integer', 'boolean'].includes(type);
  const different = new Set(values).size === values.length;
  return known && others.length === 0 && different && values.length <= 50 ? type : null;
}

type Report = (member: string, code: string) => void;

/** Whether the parameters fit the kind of the rule. */
function readParams(rule: PolicyRule, report: Report): boolean {
  const { params } = rule;
  const refuse = (member: string) => {
    report(member, 'invalid_value');
    return false;
  };
  if (rule.kind === 'exact') return params === undefined || refuse('params');
  if (!params || !isObject(params)) return refuse('params');
  if (rule.kind === 'limit@1') {
    const { calls = 0, per = '' } = params;
    const fits = Number.isInteger(calls) && calls >= 1 && calls <= 1000;
    if (!onlyHas(params, ['calls', 'per']) || !fits || !['minute', 'hour'].includes(per)) {
      return refuse('params');
    }
    return rule.effect === 'deny' || refuse('effect');
  }
  const { resource, arguments: named = {} } = params;
  const all = [...(resource === undefined ? [] : [resource]), ...Object.values(named)];
  const readable = all.every((each) => isObject(each) && onlyHas(each, OPERATORS));
  if (!onlyHas(params, ['resource', 'arguments']) || all.length === 0 || !readable) {
    return refuse('params');
  }
  if (resource && typeIn(resource) !== 'string') return refuse('params.resource');
  const odd = Object.entries(named).find(([, condition]) => typeIn(condition) === null);
  return odd === undefined || refuse(`params.arguments.${odd[0]}`);
}

/** Refuses conditions that no request can meet. */
function checkConditions(rule: PolicyRule, tool: Record<string, Argument>, report: Report): void {
  const { resource, arguments: named = {} } = rule.params ?? {};
  for (const [index, [name, condition]] of conditionsOf(rule).entries()) {
    const member = resource && index === 0 ? 'params.resource' : `params.arguments.${name}`;
    const argument = lookup(tool, name);
    const { equals, in: listed, at_least: least, at_most: most } = condition;
    const values: Value[] = equals === undefined ? (listed ?? []) : [equals];
    if (!argument) report(member, 'unknown_argument');
    else if (typeIn(condition) !== argument.type) report(member, 'invalid_value');
    else if (
      values.some((value) => !accepts(argument, value)) ||
      (most !== undefined && most < (argument.least ?? most)) ||
      (least !== undefined && least > (argument.most ?? least)) ||
      argument.enum?.some((value) => meets(condition, value)) === false
    ) {
      report(member, 'impossible_value');
    }
  }
  // Both would test the same value.
  if (resource && lookup(named, RESOURCE)) {
    report(`params.arguments.${RESOURCE}`, 'invalid_value');
  }
}

export function problemsOf(document: PolicyDocument, references: References): Problem[] {
  const found: Problem[] = [];
  const add = (path: string, code: string) => {
    if (!found.some((each) => each.path === path && each.code === code)) found.push({ path, code });
  };
  const { groups } = document;
  const newer = document.schema === 'policy/v2';
  const known = newer || document.schema === 'policy/v1';
  if (!known) add('schema', 'invalid_value');
  if (!NAME.test(document.id)) add('id', 'invalid_value');
  if (!known) return found;
  // A forgotten list must not become a policy that denies everything.
  if (!Array.isArray(document.rules) || document.rules.length > (newer ? 200 : 100)) {
    return [...found, { path: 'rules', code: 'invalid_value' }];
  }
  if (groups && (!newer || Object.keys(groups).length > 20)) {
    return [...found, { path: 'groups', code: 'invalid_value' }];
  }
  for (const [name, members] of Object.entries(groups ?? {}).sort()) {
    if (!NAME.test(name) || members.length > 200) add(`groups.${name}`, 'invalid_value');
    if (new Set(members).size < members.length) add(`groups.${name}`, 'duplicate_agent');
    if (members.some((id) => !references.agents.includes(id))) {
      add(`groups.${name}`, 'unknown_agent');
    }
  }
  const seen = new Set<string>();
  const applying = new Map<string, number>();
  document.rules.forEach((rule, index) => {
    const report: Report = (member, code) => {
      add(`rules[${String(index)}].${member}`, code);
    };
    if (!NAME.test(rule.id)) report('id', 'invalid_value');
    else if (seen.has(rule.id)) report('id', 'duplicate_rule_id');
    seen.add(rule.id);
    const kinds = newer ? ['exact', 'conditional@1', 'limit@1'] : ['exact'];
    if (!(rule.effect in reach)) report('effect', 'invalid_value');
    const isKind = kinds.includes(rule.kind);
    if (!isKind) report('kind', 'unknown_kind');
    const readable = isKind && readParams(rule, report);
    const members = lookup(groups ?? {}, rule.agent_group ?? null);
    if (!rule.agent_group) {
      if (!references.agents.includes(rule.agent_id ?? '')) report('agent_id', 'unknown_agent');
    } else if (!newer || rule.agent_id !== undefined) report('agent_group', 'invalid_value');
    else if (!members) report('agent_group', 'unknown_group');
    if (!REASON.test(rule.reason)) report('reason', 'invalid_value');
    if (RESERVED.includes(rule.reason)) report('reason', 'reserved_reason');
    if (!lookup(references.integrations, rule.integration_id)) {
      report('integration_id', 'unknown_integration');
    }
    // The server knows a tool from its own catalog, whatever the integration offers.
    const least = Object.values(references.integrations).flatMap((tools) => tools[rule.tool] ?? []);
    const tool = lookup(TOOLS, rule.tool);
    if (!tool) report('tool', 'unknown_tool');
    else {
      if ((reach[rule.effect] ?? 0) > (reach[least[0] ?? 'allow'] ?? 0)) {
        report('effect', 'below_minimum_decision');
      }
      if (readable) checkConditions(rule, tool, report);
    }
    for (const agent of members ?? [rule.agent_id ?? '']) {
      const place = `${agent} ${rule.integration_id} ${rule.tool}`;
      applying.set(place, (applying.get(place) ?? 0) + 1);
      if ((applying.get(place) ?? 0) > APPLYING) report('tool', 'too_many_for_one_tool');
    }
  });
  if (new TextEncoder().encode(JSON.stringify(document)).length > BYTES) {
    add('document', 'too_large');
  }
  return found;
}
