import type {
  Decision,
  PolicyDocument,
  PolicyLabels,
  PolicyRule,
  RuleCondition,
} from '../../api/types.ts';
import { decisionLabel } from '../../labels.ts';

export interface RuleRow {
  rule: PolicyRule;
  /** An agent, or a group with its members. */
  agent: string;
  members: string[] | null;
  /** When the rule applies, if not to every request. */
  when: string | null;
  integration: string;
  /** The stricter rule for the same requests, so this one decides none of them. */
  overruledBy: string | null;
}

/** A deny beats a review, and a review beats an allow. */
const strictness: Record<Decision, number> = { allow: 0, require_approval: 1, deny: 2 };

export const requestsOf = (rule: PolicyRule) =>
  JSON.stringify([rule.agent_id ?? null, rule.agent_group ?? null, rule.integration_id, rule.tool]);

/** Whether a rule applies to every request that it names. A kind added later may not. */
export const isPlain = (rule: PolicyRule) => rule.kind === 'exact';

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
export function decidingRules(rules: readonly PolicyRule[]): Map<string, PolicyRule> {
  const deciding = new Map<string, PolicyRule>();
  for (const rule of rules.filter(isPlain)) {
    const key = requestsOf(rule);
    const other = deciding.get(key);
    const stricter = other ? strictness[rule.effect] - strictness[other.effect] : 1;
    if (stricter > 0 || (stricter === 0 && other && rule.id < other.id)) deciding.set(key, rule);
  }
  return deciding;
}

const LISTED = 3;

/** One of a few values, and how many more there are. */
function listed(values: readonly (string | number)[]): string {
  const shown = values.slice(0, LISTED).map(String);
  const more = values.length - shown.length;
  if (more > 0) return `${shown.join(', ')} or ${String(more)} more`;
  return shown.length > 1
    ? `${shown.slice(0, -1).join(', ')} or ${shown.at(-1) ?? ''}`
    : (shown[0] ?? 'nothing');
}

/** What this page can say about a condition, or null if it does not know a part of it. */
function conditionInWords(name: string, condition: RuleCondition): string | null {
  const parts: string[] = [];
  const { equals, in: values, at_least: least, at_most: most, ...others } = condition;
  if (Object.keys(others).length > 0) return null;
  if (equals !== undefined) parts.push(String(equals));
  if (values !== undefined) parts.push(listed(values));
  if (least !== undefined) parts.push(`at least ${String(least)}`);
  if (most !== undefined) parts.push(`at most ${String(most)}`);
  return parts.length === 0 ? null : `${name} is ${parts.join(' and ')}`;
}

const UNKNOWN = 'In cases that this page cannot explain. The document shows them.';

/** When a rule applies, or null for a plain one. */
export function whenInWords(rule: PolicyRule): string | null {
  if (isPlain(rule)) return null;
  const params = rule.params ?? {};
  if (rule.kind === 'limit@1' && params.calls !== undefined && params.per !== undefined) {
    const calls = `${String(params.calls)} ${params.calls === 1 ? 'call' : 'calls'}`;
    return `After ${calls} within one ${params.per}`;
  }
  if (rule.kind !== 'conditional@1') return UNKNOWN;
  const { resource, arguments: named = {}, ...others } = params;
  const parts = [
    ...(resource === undefined ? [] : [conditionInWords('the resource', resource)]),
    ...Object.entries(named).map(([name, condition]) => conditionInWords(name, condition)),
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
  const members = document.groups?.[rule.agent_group] ?? [];
  return {
    agent: `Group ${rule.agent_group}`,
    members: members.map((id) => labels.agents[id] ?? id).sort((a, b) => a.localeCompare(b, 'en')),
  };
}

/** By agent and then by tool, because the order of the rules has no meaning. */
export function ruleRows(document: PolicyDocument, labels: PolicyLabels): RuleRow[] {
  const deciding = decidingRules(document.rules);
  return document.rules
    .map((rule) => {
      const winner = deciding.get(requestsOf(rule));
      const beaten = winner && strictness[winner.effect] > strictness[rule.effect];
      return {
        rule,
        ...whoIn(rule, document, labels),
        when: whenInWords(rule),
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

/** Every word must occur somewhere in the row. */
export function findRules(rows: readonly RuleRow[], query: string): RuleRow[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  return rows.filter(({ rule, agent, members, when, integration }) => {
    const text = [
      agent,
      ...(members ?? []),
      when ?? '',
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
