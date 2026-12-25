import type {
  Decision,
  PolicyDocument,
  PolicyLabels,
  PolicyRule,
  RuleCondition,
} from '../../api/types.ts';
import { decisionLabel } from '../../labels.ts';
import { lookup } from '../../lookup.ts';

export interface RuleRow {
  rule: PolicyRule;
  /** An agent, or a group with its members. */
  agent: string;
  members: string[] | null;
  /** When the rule applies, if not to every request. A long list is cut. */
  when: string | null;
  /** The same with every value. */
  whenInFull: string | null;
  integration: string;
  /** The stricter rule for the same requests, so this one decides none of them. */
  overruledBy: string | null;
}

/** A deny beats a review, and a review beats an allow. */
const strictness: Record<Decision, number> = { allow: 0, require_approval: 1, deny: 2 };

export const requestsOf = (rule: PolicyRule) =>
  JSON.stringify([rule.agent_id ?? null, rule.agent_group ?? null, rule.integration_id, rule.tool]);

const onlyHas = (value: object, names: readonly string[]) =>
  Object.keys(value).every((name) => names.includes(name));

/** Whether this page knows the version, and so what a rule of a known kind means. */
export const isKnown = (document: PolicyDocument) =>
  ['policy/v1', 'policy/v2'].includes(document.schema) &&
  onlyHas(document, ['schema', 'id', 'groups', 'rules']);

const RULE = ['id', 'kind', 'agent_id', 'agent_group', 'integration_id', 'tool', 'effect'];

/** Whether a rule applies to every request that it names. One added later may not. */
const isPlain = (rule: PolicyRule) => rule.kind === 'exact' && onlyHas(rule, [...RULE, 'reason']);

/**
 * Whether reading the rules is enough to say what they permit. With conditions,
 * limits or groups it is not, because they decide about each request or overlap.
 */
export const isReadable = (document: PolicyDocument) =>
  document.schema === 'policy/v1' && document.rules.every(isPlain);

/**
 * The plain rule that decides each kind of request, if no other rule is stricter.
 * Of two that say the same, the first ID does.
 */
export function decidingRules(document: PolicyDocument): Map<string, PolicyRule> {
  const deciding = new Map<string, PolicyRule>();
  if (!isKnown(document)) return deciding;
  for (const rule of document.rules.filter(isPlain)) {
    const key = requestsOf(rule);
    const other = deciding.get(key);
    const stricter = other ? strictness[rule.effect] - strictness[other.effect] : 1;
    if (stricter > 0 || (stricter === 0 && other && rule.id < other.id)) deciding.set(key, rule);
  }
  return deciding;
}

/** So many values of a list are read at a glance. */
export const LISTED = 3;

/** One of these values. A cut list says how many more there are. */
function listed(values: readonly (string | number)[], most: number): string {
  const shown = values.slice(0, most).map(String);
  const more = values.length - shown.length;
  if (more > 0) return `${shown.join(', ')} or ${String(more)} more`;
  return shown.length > 1
    ? `${shown.slice(0, -1).join(', ')} or ${shown.at(-1) ?? ''}`
    : (shown[0] ?? 'nothing');
}

/** What this page can say about a condition, or null if it does not know a part of it. */
function conditionInWords(name: string, condition: RuleCondition, most: number): string | null {
  const parts: string[] = [];
  const { equals, in: values, at_least: from, at_most: to, ...others } = condition;
  if (Object.keys(others).length > 0) return null;
  if (equals !== undefined) parts.push(String(equals));
  if (values !== undefined) parts.push(listed(values, most));
  if (from !== undefined) parts.push(`at least ${String(from)}`);
  if (to !== undefined) parts.push(`at most ${String(to)}`);
  return parts.length === 0 ? null : `${name} is ${parts.join(' and ')}`;
}

const UNKNOWN = 'In cases that this page cannot explain. The document shows them.';

/** When a rule applies, or null for a plain one. It lists so many values at most. */
export function whenInWords(
  rule: PolicyRule,
  document: PolicyDocument,
  most = Infinity,
): string | null {
  if (!isKnown(document) || !onlyHas(rule, [...RULE, 'reason', 'params'])) return UNKNOWN;
  if (isPlain(rule)) return null;
  const params = rule.params ?? {};
  if (rule.kind === 'limit@1' && params.calls !== undefined && params.per !== undefined) {
    const calls = `${String(params.calls)} ${params.calls === 1 ? 'call' : 'calls'}`;
    // A group has no count of its own.
    const whose = rule.agent_group === undefined ? '' : ' of one agent';
    return `After ${calls}${whose} within one ${params.per}`;
  }
  if (rule.kind !== 'conditional@1') return UNKNOWN;
  const { resource, arguments: named = {}, ...others } = params;
  const parts = [
    ...(resource === undefined ? [] : [conditionInWords('the resource', resource, most)]),
    ...Object.entries(named).map(([name, condition]) => conditionInWords(name, condition, most)),
  ];
  if (parts.length === 0 || parts.includes(null) || Object.keys(others).length > 0) return UNKNOWN;
  return `Only if ${parts.join(', and ')}`;
}

/** Who a rule is about: an agent, or a group and the agents in it. */
export function whoIn(
  rule: PolicyRule,
  document: PolicyDocument,
  labels: PolicyLabels,
): Pick<RuleRow, 'agent' | 'members'> {
  if (rule.agent_group === undefined) {
    const id = rule.agent_id ?? '';
    return { agent: labels.agents[id] ?? id, members: null };
  }
  // A later version may describe a group in another way.
  const group: unknown = lookup(document.groups ?? {}, rule.agent_group);
  const members = Array.isArray(group) ? group.map(String) : [];
  return {
    agent: `Group ${rule.agent_group}`,
    members: members.map((id) => labels.agents[id] ?? id).sort((a, b) => a.localeCompare(b, 'en')),
  };
}

/** By agent and then by tool, because the order of the rules has no meaning. */
export function ruleRows(document: PolicyDocument, labels: PolicyLabels): RuleRow[] {
  const deciding = decidingRules(document);
  return document.rules
    .map((rule) => {
      const winner = deciding.get(requestsOf(rule));
      const beaten = winner && strictness[winner.effect] > strictness[rule.effect];
      return {
        rule,
        ...whoIn(rule, document, labels),
        when: whenInWords(rule, document, LISTED),
        whenInFull: whenInWords(rule, document),
        integration: labels.integrations[rule.integration_id] ?? rule.integration_id,
        overruledBy: beaten ? winner.id : null,
      };
    })
    .sort(
      (a, b) =>
        a.agent.localeCompare(b.agent, 'en') ||
        a.rule.tool.localeCompare(b.rule.tool, 'en') ||
        a.integration.localeCompare(b.integration, 'en') ||
        a.rule.id.localeCompare(b.rule.id, 'en'),
    );
}

const decisionWords: Record<Decision, string> = {
  allow: 'allow',
  require_approval: 'review',
  deny: 'deny',
};

/** Every name and value in the parameters, also of a kind that this page does not know. */
function valuesIn(params: unknown): string[] {
  if (Array.isArray(params)) return params.flatMap(valuesIn);
  if (typeof params !== 'object' || params === null) return [String(params)];
  return Object.entries(params).flatMap(([name, value]) => [name, ...valuesIn(value)]);
}

/** Every word must occur somewhere in the rule, also in what the row does not show. */
export function findRules(rows: readonly RuleRow[], query: string): RuleRow[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  return rows.filter(({ rule, agent, members, whenInFull, integration }) => {
    const text = [
      agent,
      ...(members ?? []),
      whenInFull ?? '',
      ...valuesIn(rule.params ?? {}),
      rule.tool,
      integration,
      decisionWords[rule.effect],
      decisionLabel(rule.effect).word,
      rule.id,
      rule.reason,
    ]
      .join('\n')
      .toLowerCase();
    return words.every((word) => text.includes(word));
  });
}

/** 100 rules for 34 agents: 40 allow, 35 need a review, 25 deny. */
export function rulesInWords(rows: readonly RuleRow[]): string {
  const agents = new Set(rows.flatMap((row) => row.members ?? [row.agent])).size;
  const limits = rows.filter((row) => row.rule.kind === 'limit@1').length;
  const count = (effect: Decision) => rows.filter((row) => row.rule.effect === effect).length;
  const review = count('require_approval');
  const parts = [
    `${String(count('allow'))} allow`,
    `${String(review)} ${review === 1 ? 'needs' : 'need'} a review`,
    `${String(count('deny') - limits)} deny`,
    ...(limits === 0 ? [] : [`${String(limits)} ${limits === 1 ? 'sets' : 'set'} a limit`]),
  ];
  return (
    `${String(rows.length)} ${rows.length === 1 ? 'rule' : 'rules'} for ` +
    `${String(agents)} ${agents === 1 ? 'agent' : 'agents'}: ${parts.join(', ')}.`
  );
}
