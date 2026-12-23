import { RECENT_MS } from './connection.ts';
import type { ResourceState } from './resource.ts';

/** An answer that takes longer than this is worth a word. */
const SLOW_MS = 2000;

/** What the console says about data that is old because Aegis takes long to answer. */
export const LATE = 'Aegis has not answered yet';

/** True while a new answer is overdue and the last one no longer describes the present. */
export function isLate(
  { askedAt, loadedAt }: Pick<ResourceState<unknown>, 'askedAt' | 'loadedAt'>,
  now: number,
): boolean {
  if (askedAt === null || loadedAt === null) return false;
  return now - askedAt > SLOW_MS && now - loadedAt > RECENT_MS;
}
