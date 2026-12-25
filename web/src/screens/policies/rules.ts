import type { Decision, PolicyLabels, PolicyRule } from '../../api/types.ts';
import { decisionLabel } from '../../labels.ts';

export interface RuleRow {
  rule: PolicyRule;
  agent: string;
  integration: string;
  /** The stricter rule for the same requests, so this one decides none of them. */
  overruledBy: string | null;
}

/** A deny beats a review, and a review beats an allow. */
const strictness: Record<Decision, number> = { allow: 0, require_approval: 1, deny: 2 };

export const requestsOf = (rule: PolicyRule) =>
  JSON.stringify([rule.agent_id, rule.integration_id, rule.tool]);

/** The rule that decides each kind of request. Of two that say the same, the first ID does. */
export function decidingRules(rules: readonly PolicyRule[]): Map<string, PolicyRule> {
  const deciding = new Map<string, PolicyRule>();
  for (const rule of rules) {
    const key = requestsOf(rule);
    const other = deciding.get(key);
    const stricter = other ? strictness[rule.effect] - strictness[other.effect] : 1;
    if (stricter > 0 || (stricter === 0 && other && rule.id < other.id)) deciding.set(key, rule);
  }
  return deciding;
}

/** By agent and then by tool, because the order of the rules has no meaning. */
export function ruleRows(rules: readonly PolicyRule[], labels: PolicyLabels): RuleRow[] {
  const deciding = decidingRules(rules);
  return rules
    .map((rule) => {
      const winner = deciding.get(requestsOf(rule));
      return {
        rule,
        agent: labels.agents[rule.agent_id] ?? rule.agent_id,
        integration: labels.integrations[rule.integration_id] ?? rule.integration_id,
        overruledBy: winner && winner.effect !== rule.effect ? winner.id : null,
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
  return rows.filter(({ rule, agent, integration }) => {
    const text = [
      agent,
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
  const agents = new Set(rows.map((row) => row.rule.agent_id)).size;
  const count = (effect: Decision) => rows.filter((row) => row.rule.effect === effect).length;
  const review = count('require_approval');
  const parts = [
    `${String(count('allow'))} allow`,
    `${String(review)} ${review === 1 ? 'needs' : 'need'} a review`,
    `${String(count('deny'))} deny`,
  ];
  return (
    `${String(rows.length)} ${rows.length === 1 ? 'rule' : 'rules'} for ` +
    `${String(agents)} ${agents === 1 ? 'agent' : 'agents'}: ${parts.join(', ')}.`
  );
}
