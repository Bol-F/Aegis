import type {
  Decision,
  PolicyDocument,
  PolicyRule,
  Problem,
  RuleCondition,
} from '../../api/types.ts';
import { lookup } from '../../lookup.ts';
import { decidingRules, isReadable, LISTED, requestsOf } from './rules.ts';

export interface RuleChange {
  id: string;
  kind: 'added' | 'removed' | 'changed';
  before: PolicyRule | null;
  after: PolicyRule | null;
  /**
   * With this change the rules permit more for some request than before. `null` if
   * conditions, limits or groups decide that, which only the server can compare.
   */
  grants: boolean | null;
}

export interface GroupChange {
  name: string;
  kind: 'added' | 'removed' | 'changed';
  /** Agent IDs. */
  joined: string[];
  left: string[];
}

export const THE_RESOURCE = 'the resource';

export interface ValueChange {
  /** An argument, or the resource. */
  name: string;
  added: string[];
  removed: string[];
}

const reach: Record<Decision, number> = {
  deny: 0,
  require_approval: 1,
  allow: 2,
};

/** The same text for the same value, in whatever order its names are. */
function canonical(value: unknown): string {
  if (Array.isArray(value)) return `[${value.map(canonical).join(',')}]`;
  if (typeof value !== 'object' || value === null) return JSON.stringify(value);
  const entries = Object.entries(value).sort(([a], [b]) => (a < b ? -1 : 1));
  return `{${entries.map(([name, each]) => `${JSON.stringify(name)}:${canonical(each)}`).join(',')}}`;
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
  const readable = isReadable(before) && isReadable(after);
  const [had, has] = [decidingRules(before), decidingRules(after)];
  const permits = (deciding: Map<string, PolicyRule>, requests: string) =>
    reach[deciding.get(requests)?.effect ?? 'deny'];
  const grantsMore = (from: PolicyRule | null, to: PolicyRule | null) =>
    readable
      ? [from, to].some((rule) => {
          if (rule === null) return false;
          const requests = requestsOf(rule);
          const more = permits(has, requests) > permits(had, requests);
          return more && brings(from, to, requests, has.get(requests));
        })
      : null;
  const changes: RuleChange[] = [];
  for (const rule of after.rules) {
    const previous = old.get(rule.id) ?? null;
    old.delete(rule.id);
    if (previous && canonical(previous) === canonical(rule)) continue;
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

/** Groups whose members differ. A rule for a group changes with it. */
export function compareGroups(before: PolicyDocument, after: PolicyDocument): GroupChange[] {
  const [had, has] = [before.groups ?? {}, after.groups ?? {}];
  const names = [...new Set([...Object.keys(had), ...Object.keys(has)])].sort();
  return names.flatMap((name): GroupChange[] => {
    const [old, now] = [lookup(had, name), lookup(has, name)];
    const joined = (now ?? []).filter((id) => !old?.includes(id));
    const left = (old ?? []).filter((id) => !now?.includes(id));
    const kind = old === undefined ? 'added' : now === undefined ? 'removed' : 'changed';
    return kind === 'changed' && joined.length + left.length === 0
      ? []
      : [{ name, kind, joined, left }];
  });
}

/**
 * What came to a list of values and what left it, for a list that is too long to
 * see that. The whole lists stand beside it.
 */
export function compareValues(before: PolicyRule | null, after: PolicyRule | null): ValueChange[] {
  const lists = (rule: PolicyRule | null) => {
    const { resource, arguments: named = {} } = rule?.params ?? {};
    const all: [string, RuleCondition | undefined][] = [
      [THE_RESOURCE, resource],
      ...Object.entries(named),
    ];
    return new Map(all.flatMap(([name, of]) => (of?.in ? [[name, of.in.map(String)]] : [])));
  };
  const [had, has] = [lists(before), lists(after)];
  return [...had].flatMap(([name, old]): ValueChange[] => {
    const now = has.get(name);
    if (!now || Math.max(old.length, now.length) <= LISTED) return [];
    const added = now.filter((value) => !old.includes(value));
    const removed = old.filter((value) => !now.includes(value));
    return added.length + removed.length === 0 ? [] : [{ name, added, removed }];
  });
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
    if (!rule.agent_id) add('agent_id');
    if (rule.integration_id === '') add('integration_id');
    if (rule.tool === '') add('tool');
    if (!REASON.test(rule.reason)) add('reason');
    return problems;
  });
}

const UUID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i;

/**
 * Finds names where a document needs IDs. The server cannot read such a document, and
 * its answer does not say where that is.
 */
export function idProblems(text: string): Problem[] {
  const { groups, rules } = JSON.parse(text) as Partial<Record<string, unknown>>;
  const isObject = (value: unknown): value is Record<string, unknown> =>
    typeof value === 'object' && value !== null;
  const isName = (value: unknown) => typeof value === 'string' && !UUID.test(value);
  const problem = (path: string): Problem => ({ path, code: 'not_an_id' });
  return [
    ...Object.entries(isObject(groups) ? groups : {})
      .filter(([, members]) => Array.isArray(members) && members.some(isName))
      .map(([name]) => problem(`groups.${name}`)),
    ...(Array.isArray(rules) ? rules : []).flatMap((rule: unknown, index) =>
      ['agent_id', 'integration_id']
        .filter((name) => isObject(rule) && isName(rule[name]))
        .map((name) => problem(`rules[${String(index)}].${name}`)),
    ),
  ];
}

export interface PlacedProblem extends Problem {
  rule: number | null;
  field: string | null;
}

/** Turns rules[2].effect into rule 2 and field effect. A field can have parts. */
export function placeProblem(problem: Problem): PlacedProblem {
  const match = /^rules\[(\d+)\](?:\.(.+))?$/.exec(problem.path);
  return {
    ...problem,
    rule: match?.[1] === undefined ? null : Number(match[1]),
    field: match?.[2] ?? null,
  };
}
