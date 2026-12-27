import type { Agent } from './api/types.ts';
import { toMillis } from './time.ts';

/** A token lives for 24 hours at most. */
export const EXPIRES_SOON_MS = 4 * 60 * 60 * 1000;

/** A page can stay open longer than a token lives, so its state alone is not enough. */
export function works(
  { state, expires_at: at }: Agent['credentials'][number],
  now: number,
): boolean {
  return state === 'active' && (at === null || toMillis(at) > now);
}

/** When an operator has to act. An agent replaces a renewable token itself until then. */
export function operatorEnd({
  expires_at: at,
  renewable_until: until,
}: Agent['credentials'][number]): string | null {
  return until ?? at;
}

export function endsSoon(expiresAt: string, now: number): boolean {
  return toMillis(expiresAt) - now < EXPIRES_SOON_MS;
}
