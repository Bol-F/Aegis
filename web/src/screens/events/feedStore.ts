import type { ManagementClient } from '../../api/client.ts';
import { isAbort } from '../../api/errors.ts';
import type { EventQuery } from '../../api/types.ts';
import { emptyFeed, feedReducer, type FeedAction, type FeedState } from '../../feed.ts';

export const POLL_MS = 2000;
const PAGE_SIZE = 50;
/** Limits one catch-up after a long break. The next poll continues from there. */
const MAX_PAGES_PER_POLL = 10;

/** Owns the requests for one set of filters. It survives leaving the screen. */
export class FeedStore {
  readonly #api: ManagementClient;
  readonly #query: EventQuery;
  readonly #own: ReadonlySet<string>;
  readonly #listeners = new Set<() => void>();
  #state: FeedState = emptyFeed;
  #run: AbortController | null = null;

  constructor(api: ManagementClient, query: EventQuery, own: ReadonlySet<string> = new Set()) {
    this.#api = api;
    this.#query = query;
    this.#own = own;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };

  snapshot = (): FeedState => this.#state;

  dispatch = (action: FeedAction): void => {
    const next = feedReducer(this.#state, action);
    if (next === this.#state) return;
    this.#state = next;
    for (const listener of this.#listeners) listener();
  };

  /** Polls until `stop` is called. */
  start = (): (() => void) => {
    this.#run?.abort();
    const run = new AbortController();
    this.#run = run;
    void this.#loop(run.signal);
    return this.stop;
  };

  stop = (): void => {
    this.#run?.abort();
    this.#run = null;
  };

  /** When a relative range such as "last hour" began. */
  get from(): string | undefined {
    return this.#query.from;
  }

  loadOlder = async (): Promise<void> => {
    const { nextBeforeSeq, older } = this.#state;
    if (nextBeforeSeq === null || older === 'loading') return;
    this.dispatch({ type: 'older-started' });
    try {
      const page = await this.#api.events(
        { ...this.#query, before_seq: nextBeforeSeq, limit: PAGE_SIZE },
        { signal: this.#run?.signal },
      );
      this.dispatch({ type: 'older-page', page });
    } catch (error) {
      this.dispatch({ type: isAbort(error) ? 'older-stopped' : 'older-failed' });
    }
  };

  async #loop(signal: AbortSignal): Promise<void> {
    // A person opened the page or asked again. Everything after that is a timer.
    let background = false;
    while (!signal.aborted) {
      if (this.#state.phase === 'ready') await this.#poll(signal, background);
      else await this.#first(signal, background);
      background = true;
      await pause(POLL_MS, signal);
    }
  }

  async #first(signal: AbortSignal, background: boolean): Promise<void> {
    try {
      const query = { ...this.#query, limit: PAGE_SIZE };
      const page = await this.#api.events(query, { signal, background });
      if (!signal.aborted) this.dispatch({ type: 'first-page', page, at: Date.now() });
    } catch (error) {
      if (!signal.aborted && !isAbort(error)) this.dispatch({ type: 'first-page-failed', error });
    }
  }

  async #poll(signal: AbortSignal, background: boolean): Promise<void> {
    try {
      for (let count = 0; count < MAX_PAGES_PER_POLL; count += 1) {
        const page = await this.#api.events(
          { ...this.#query, after_seq: this.#state.nextAfterSeq, limit: PAGE_SIZE },
          { signal, background },
        );
        if (signal.aborted) return;
        this.dispatch({ type: 'newer-page', page, at: Date.now(), own: this.#own });
        if (!page.has_more) return;
      }
    } catch (error) {
      if (!signal.aborted && !isAbort(error)) this.dispatch({ type: 'poll-failed', error });
    }
  }
}

function pause(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve) => {
    if (signal.aborted) {
      resolve();
      return;
    }
    const done = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', done);
      resolve();
    };
    const timer = setTimeout(done, ms);
    signal.addEventListener('abort', done);
  });
}
