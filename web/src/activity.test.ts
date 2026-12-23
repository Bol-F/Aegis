import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { Activity, CHECK_MS } from './activity.ts';

beforeEach(() => {
  vi.useFakeTimers({ now: Date.parse('2026-12-22T12:00:00Z') });
});

afterEach(() => {
  vi.useRealTimers();
});

describe('Activity', () => {
  it('counts what a person asked for, and a timer only after input', () => {
    const activity = new Activity();
    expect(activity.count(false)).toBe(true);
    expect(activity.count(true)).toBe(false);
    activity.use();
    expect(activity.count(true)).toBe(true);
    expect(activity.count(true)).toBe(false);
  });

  it('takes what the page needs right after input as caused by the person', () => {
    const activity = new Activity();
    expect(activity.recent).toBe(false);
    activity.use();
    vi.advanceTimersByTime(9_999);
    expect(activity.recent).toBe(true);
    vi.advanceTimersByTime(1);
    expect(activity.recent).toBe(false);
  });

  it('is due at most once a minute, and only after input', () => {
    const activity = new Activity();
    activity.count(false);
    vi.advanceTimersByTime(CHECK_MS);
    expect(activity.due).toBe(false);
    activity.use();
    expect(activity.due).toBe(true);
    activity.count(true);
    activity.use();
    expect(activity.due).toBe(false);
    vi.advanceTimersByTime(CHECK_MS - 1);
    expect(activity.due).toBe(false);
    vi.advanceTimersByTime(1);
    expect(activity.due).toBe(true);
  });

  it('leaves it to the polls while a page polls', () => {
    const activity = new Activity();
    vi.advanceTimersByTime(CHECK_MS);
    activity.poll();
    activity.use();
    expect(activity.quiet).toBe(false);
    expect(activity.due).toBe(false);
    vi.advanceTimersByTime(CHECK_MS);
    expect(activity.quiet).toBe(true);
    expect(activity.due).toBe(true);
  });
});
