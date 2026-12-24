import type { Decision, PolicyDocument, PolicyRule, Problem } from '../../api/types.ts';
import { decidingRules, requestsOf } from './rules.ts';

export interface RuleChange {
  id: string;
  kind: 'added' | 'removed' | 'changed';
  before: PolicyRule | null;
  after: PolicyRule | null;
  /** With this change the rules permit more for some request than before. */
  grants: boolean;
}

const reach: Record<Decision, number> = { deny: 0, require_approval: 1, allow: 2 };

function sameRule(a: PolicyRule, b: PolicyRule): boolean {
  return requestsOf(a) === requestsOf(b) && a.effect === b.effect && a.reason === b.reason;
}

/** What one rule permits for these requests, or null if it says nothing about them. */
function lets(rule: PolicyRule | null, requests: string): number | null {
  return rule !== null && requestsOf(rule) === requests ? reach[rule.effect] : null;
}

/**
 * Whether this change brought these requests to what the rules permit now. It took
 * away what held them back, or it is the new rule that `decides`.
 */
function brings(
  before: PolicyRule | null,
  after: PolicyRule | null,
  requests: string,
  decides: PolicyRule | undefined,
): boolean {
  const [was, is] = [lets(before, requests), lets(after, requests)];
  if (was === null) return after !== null && after === decides;
  const now = reach[decides?.effect ?? 'deny'];
  return was < now && (is === null || is > was);
}

/**
 * Compares rules, with what grants more first. Without a deny that is gone, another
 * rule may decide, so both documents are read as a whole. This is still not the
 * effect on any agent, because only the server knows what else holds a call back.
 */
export function compareRules(before: PolicyDocument, after: PolicyDocument): RuleChange[] {
  const old = new Map(before.rules.map((rule) => [rule.id, rule]));
  const [had, has] = [decidingRules(before.rules), decidingRules(after.rules)];
  const permits = (deciding: Map<string, PolicyRule>, requests: string) =>
    reach[deciding.get(requests)?.effect ?? 'deny'];
  const grantsMore = (from: PolicyRule | null, to: PolicyRule | null) =>
    [from, to].some((rule) => {
      if (rule === null) return false;
      const requests = requestsOf(rule);
      const more = permits(has, requests) > permits(had, requests);
      return more && brings(from, to, requests, has.get(requests));
    });
  const changes: RuleChange[] = [];
  for (const rule of after.rules) {
    const previous = old.get(rule.id) ?? null;
    old.delete(rule.id);
    if (previous && sameRule(previous, rule)) continue;
    changes.push({
      id: rule.id,
      kind: previous ? 'changed' : 'added',
      before: previous,
      after: rule,
      grants: grantsMore(previous, rule),
    });
  }
  for (const rule of old.values()) {
    changes.push({
      id: rule.id,
      kind: 'removed',
      before: rule,
      after: null,
      grants: grantsMore(rule, null),
    });
  }
  // Without a review comes before after a review, and both before what is gone.
  const weight = ({ grants, after: rule }: RuleChange) =>
    grants ? 1 + (rule === null ? 0 : reach[rule.effect]) : 0;
  return changes.sort((a, b) => weight(b) - weight(a) || a.id.localeCompare(b.id, 'en'));
}

const IDENTIFIER = /^[a-z][a-z0-9-]{1,62}$/;
const REASON = /^[a-z][a-z0-9_]{2,62}$/;

/** Finds what the server could not even read, so the form can point at it. */
export function localProblems(document: PolicyDocument): Problem[] {
  return document.rules.flatMap((rule, index) => {
    const problems: Problem[] = [];
    const add = (field: string) => {
      problems.push({ path: `rules[${String(index)}].${field}`, code: 'invalid_value' });
    };
    if (!IDENTIFIER.test(rule.id)) add('id');
    if (rule.agent_id === '') add('agent_id');
    if (rule.integration_id === '') add('integration_id');
    if (rule.tool === '') add('tool');
    if (!REASON.test(rule.reason)) add('reason');
    return problems;
  });
}

export interface PlacedProblem extends Problem {
  rule: number | null;
  field: string | null;
}

/** Turns rules[2].effect into rule 2 and field effect. */
export function placeProblem(problem: Problem): PlacedProblem {
  const match = /^rules\[(\d+)\](?:\.([a-z_]+))?$/.exec(problem.path);
  return {
    ...problem,
    rule: match?.[1] === undefined ? null : Number(match[1]),
    field: match?.[2] ?? null,
  };
}

/** A stable text form, to tell whether a document changed since its preview. */
export function fingerprint(document: PolicyDocument): string {
  return JSON.stringify([
    document.id,
    document.rules.map((rule) => [
      rule.id,
      rule.kind,
      rule.agent_id,
      rule.integration_id,
      rule.tool,
      rule.effect,
      rule.reason,
    ]),
  ]);
}
