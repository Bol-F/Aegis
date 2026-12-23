import { toMillis } from './time.ts';

/** A token lives for 24 hours at most. */
export const EXPIRES_SOON_MS = 4 * 60 * 60 * 1000;

export function endsSoon(expiresAt: string, now: number): boolean {
  return toMillis(expiresAt) - now < EXPIRES_SOON_MS;
}
