import { describe, expect, it } from 'vitest';
import type { Approval } from './api/types.ts';
import { OPEN_LIMIT, openCount, UNKNOWN_COUNT, withCount } from './reviewCount.ts';

const now = Date.UTC(2026, 11, 23, 12, 0, 0);

const review = (state: Approval['state'], seconds: number) =>
  ({ state, expires_at: new Date(now + seconds * 1000).toISOString() }) as Approval;

describe('the number of open reviews', () => {
  it('counts what still waits for a decision', () => {
    const list = [
      review('pending', 60),
      review('pending', 1),
      // Out of time, although the server has not closed it yet.
      review('pending', 0),
      // Decided. It waits for the agent, not for a person.
      review('approved', 60),
    ];
    expect(openCount(list, now)).toBe('2');
    expect(openCount([], now)).toBe('');
  });

  it('does not claim a total if the list is full', () => {
    const list = Array.from({ length: OPEN_LIMIT }, () => review('pending', 60));
    expect(openCount(list, now)).toBe('100+');
    expect(openCount([review('approved', 60), ...list.slice(1)], now)).toBe('99+');
    const decided = Array.from({ length: OPEN_LIMIT }, () => review('approved', 60));
    expect(openCount(decided, now)).toBe(UNKNOWN_COUNT);
  });

  it('stands in front of the page title', () => {
    expect(withCount('Events', '4')).toBe('(4) Events · Aegis');
    expect(withCount('Events', '')).toBe('Events · Aegis');
    expect(withCount('Events', '?')).toBe('(?) Events · Aegis');
  });
});
