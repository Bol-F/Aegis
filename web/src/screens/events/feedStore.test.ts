import { afterEach, describe, expect, it, vi } from 'vitest';
import type { ManagementClient, ReadOptions } from '../../api/client.ts';
import type { EventPage, EventQuery } from '../../api/types.ts';
import { FeedStore, POLL_MS } from './feedStore.ts';

const newest: EventPage = {
  items: [],
  next_after_seq: '9',
  next_before_seq: '5',
  has_more: true,
};

/** Answers the first page at once and leaves the older page to the test. */
async function setup(older: (signal: AbortSignal | undefined) => Promise<EventPage>) {
  const events = (query: EventQuery, read?: ReadOptions) =>
    query.before_seq === undefined ? Promise.resolve(newest) : older(read?.signal);
  const store = new FeedStore({ events } as unknown as ManagementClient, {});
  store.start();
  await vi.waitFor(() => {
    expect(store.snapshot().phase).toBe('ready');
  });
  return store;
}

describe('FeedStore', () => {
  it('reports no failure when someone leaves while older events load', async () => {
    const store = await setup(
      (signal) =>
        new Promise((_resolve, reject) => {
          signal?.addEventListener('abort', () => {
            reject(new DOMException('Superseded', 'AbortError'));
          });
        }),
    );
    const loading = store.loadOlder();
    expect(store.snapshot().older).toBe('loading');
    store.stop();
    await loading;
    expect(store.snapshot().older).toBe('idle');
    // Coming back, the same page can be asked for again.
    expect(store.snapshot().nextBeforeSeq).toBe('5');
  });

  it('still reports a page that could not be loaded', async () => {
    const store = await setup(() => Promise.reject(new Error('lost')));
    await store.loadOlder();
    store.stop();
    expect(store.snapshot().older).toBe('failed');
  });
});

describe('FeedStore requests', () => {
  const answer = (change: Partial<EventPage>): EventPage => ({
    items: [],
    next_after_seq: '100',
    next_before_seq: null,
    has_more: false,
    ...change,
  });

  /** Runs a store on fake time and records what it asks for. */
  function record(...answers: (EventPage | Error)[]) {
    vi.useFakeTimers();
    const asked: { query: EventQuery; background: boolean }[] = [];
    const events = (query: EventQuery, read?: ReadOptions) => {
      asked.push({ query, background: read?.background === true });
      const next = answers.shift() ?? answer({});
      return next instanceof Error ? Promise.reject(next) : Promise.resolve(next);
    };
    const store = new FeedStore({ events } as unknown as ManagementClient, { tool: 'a.b' });
    return { store, asked };
  }

  afterEach(() => {
    vi.useRealTimers();
  });

  it('tells a poll from what a person asked for', async () => {
    const { store, asked } = record(new Error('lost'));
    store.start();
    await vi.advanceTimersByTimeAsync(0);
    // The page repeats a failed first page by itself. "Try again" is a person.
    await vi.advanceTimersByTimeAsync(POLL_MS);
    await vi.advanceTimersByTimeAsync(POLL_MS);
    store.start();
    await vi.advanceTimersByTimeAsync(0);
    await vi.advanceTimersByTimeAsync(POLL_MS);
    await store.loadOlder();
    store.stop();
    expect(asked.map((each) => each.background)).toEqual([false, true, true, false, true]);
  });

  it('goes on from the last examined event while there is more', async () => {
    const { store, asked } = record(
      answer({}),
      answer({ next_after_seq: '150', has_more: true }),
      answer({ next_after_seq: '200', has_more: true }),
      answer({ next_after_seq: '210' }),
    );
    store.start();
    await vi.advanceTimersByTimeAsync(POLL_MS);
    expect(asked.map((each) => each.query.after_seq)).toEqual([undefined, '100', '150', '200']);
    await vi.advanceTimersByTimeAsync(POLL_MS);
    store.stop();
    expect(asked.at(-1)?.query.after_seq).toBe('210');
  });

  it('searches older events from where the empty page ended', async () => {
    const { store, asked } = record(
      answer({ next_before_seq: '51', has_more: true }),
      answer({ next_after_seq: '50', next_before_seq: '1', has_more: true }),
      answer({ next_after_seq: '0' }),
    );
    store.start();
    await vi.advanceTimersByTimeAsync(0);
    await store.loadOlder();
    await store.loadOlder();
    await store.loadOlder();
    expect(asked.map((each) => each.query.before_seq)).toEqual([undefined, '51', '1']);
    expect(store.snapshot().nextBeforeSeq).toBeNull();
    // Older pages began lower. The next poll still starts at the newest event.
    await vi.advanceTimersByTimeAsync(POLL_MS);
    store.stop();
    expect(asked.at(-1)?.query.after_seq).toBe('100');
  });
});
