import type { PolicyDocument, RequestExample } from '../../api/types.ts';

/** The first version that knows groups, conditions and limits. */
export const WITH_CONDITIONS = 'policy/v2';

export function asText(document: PolicyDocument): string {
  return JSON.stringify(document, null, 2);
}

/** What keeps a text from being sent, or null. Aegis checks everything else. */
export function syntaxProblem(text: string): string | null {
  try {
    const value: unknown = JSON.parse(text);
    if (typeof value === 'object' && value !== null && !Array.isArray(value)) return null;
    return 'The document must be one JSON object.';
  } catch (error) {
    const place = placeOf(error instanceof Error ? error.message : '', text);
    return place === null ? 'This is not valid JSON.' : `This is not valid JSON. ${place}`;
  }
}

/** Chrome quotes this much text before the character that it did not expect. */
const QUOTED_BEFORE = 10;

/** Where a browser stopped reading. Each one says it in its own words, or not at all. */
function placeOf(message: string, text: string): string | null {
  if (/end of (JSON|data)/i.test(message)) return 'It ends too early.';
  const [, line, column] = /line (\d+),? column (\d+)/.exec(message) ?? [];
  if (line !== undefined && column !== undefined) return `Look at line ${line}, column ${column}.`;
  const quoted = /^Unexpected token .*?, \.\.\."([^]*?)"(?:\.\.\.)? is not valid JSON$/u.exec(
    message,
  )?.[1];
  const start = quoted === undefined ? -1 : text.indexOf(quoted);
  if (quoted === undefined || start < 0 || text.includes(quoted, start + 1)) return null;
  const before = text.slice(0, start + QUOTED_BEFORE).split('\n');
  return `Look at line ${String(before.length)}, column ${String((before.at(-1)?.length ?? 0) + 1)}.`;
}

/** The rule IDs of a text in order, to name a rule that has a problem. */
export function ruleIdsIn(text: string): string[] {
  try {
    const { rules } = JSON.parse(text) as { rules?: unknown };
    if (!Array.isArray(rules)) return [];
    return rules.map((rule: unknown) => {
      const id = typeof rule === 'object' && rule !== null && 'id' in rule ? rule.id : null;
      return typeof id === 'string' ? id : '';
    });
  } catch {
    return [];
  }
}

/** One request of a change, or null if every request changes in this way. */
export function exampleInWords(example: RequestExample): string | null {
  const parts = [
    ...Object.entries(example.arguments).map(([name, value]) => `${name} ${String(value)}`),
    ...example.other.map((name) => `any other ${name}`),
    ...example.absent.map((name) => `no ${name}`),
  ];
  const made = Object.entries(example.calls)
    .filter(([, calls]) => calls > 0)
    .map(([per, calls]) => `${String(calls)} ${calls === 1 ? 'call' : 'calls'} within one ${per}`);
  const words = [
    parts.length > 0 ? `with ${parts.join(', ')}` : null,
    made.length > 0 ? `after ${made.join(' and ')}` : null,
  ].filter((each) => each !== null);
  return words.length > 0 ? `For example ${words.join(', ')}` : null;
}
