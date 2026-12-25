import { createContext, use } from 'react';
import type { Approval } from './api/types.ts';
import { toMillis } from './time.ts';

/** The server lists no more open reviews than this, soonest expiry first. */
export const OPEN_LIMIT = 100;

/** Shown while nobody knows the number, because an old one may be wrong. */
export const UNKNOWN_COUNT = '?';

/** The reviews that still wait for a person. */
export function stillOpen(reviews: readonly Approval[], now: number): Approval[] {
  return reviews.filter((each) => each.state === 'pending' && toMillis(each.expires_at) > now);
}

/** True if the server may have more open reviews than it lists. */
export function isCut(reviews: readonly Approval[]): boolean {
  return reviews.length >= OPEN_LIMIT;
}

/** Empty if nothing waits. A full list may hide more, so its number has a plus. */
export function openCount(reviews: readonly Approval[], now: number): string {
  const open = stillOpen(reviews, now).length;
  if (isCut(reviews)) return open === 0 ? UNKNOWN_COUNT : `${String(open)}+`;
  return open === 0 ? '' : String(open);
}

/** The text of the browser tab, which is all that a person sees from another tab. */
export function withCount(title: string, count: string): string {
  return count === '' ? `${title} · Aegis` : `(${count}) ${title} · Aegis`;
}

/** How many reviews are open, for everyone who may open the queue. */
export const ReviewCountContext = createContext('');

export function useReviewCount(): string {
  return use(ReviewCountContext);
}
