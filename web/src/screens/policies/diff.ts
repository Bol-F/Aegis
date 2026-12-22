import type { Decision, PolicyDocument, PolicyRule, Problem } from '../../api/types.ts';

export interface RuleChange {
  id: string;
  kind: 'added' | 'removed' | 'changed';
  before: PolicyRule | null;
  after: PolicyRule | null;
  /** The new text permits more than the old text did. */
  grants: boolean;
}

const reach: Record<Decision, number> = { deny: 0, require_approval: 1, allow: 2 };

function sameTarget(a: PolicyRule, b: PolicyRule): boolean {
  return a.agent_id === b.agent_id && a.integration_id === b.integration_id && a.tool === b.tool;
}

function sameRule(a: PolicyRule, b: PolicyRule): boolean {
  return sameTarget(a, b) && a.effect === b.effect && a.reason === b.reason;
}

/**
 * Compares rule texts, with new grants first. This is not the effect on any
 * agent. Only the server preview evaluates the whole policy.
 */
export function compareRules(before: PolicyDocument, after: PolicyDocument): RuleChange[] {
  const old = new Map(before.rules.map((rule) => [rule.id, rule]));
  const changes: RuleChange[] = [];
  for (const rule of after.rules) {
    const previous = old.get(rule.id) ?? null;
    old.delete(rule.id);
    if (previous && sameRule(previous, rule)) continue;
    const grants =
      reach[rule.effect] > 0 &&
      (previous === null ||
        !sameTarget(previous, rule) ||
        reach[rule.effect] > reach[previous.effect]);
    changes.push({
      id: rule.id,
      kind: previous ? 'changed' : 'added',
      before: previous,
      after: rule,
      grants,
    });
  }
  for (const rule of old.values()) {
    changes.push({ id: rule.id, kind: 'removed', before: rule, after: null, grants: false });
  }
  return changes.sort(
    (a, b) => Number(b.grants) - Number(a.grants) || a.id.localeCompare(b.id, 'en'),
  );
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
