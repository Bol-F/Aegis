import { createContext, use, useEffect, useMemo, useSyncExternalStore } from 'react';
import type { ReadOptions } from './api/client.ts';
import { isAbort } from './api/errors.ts';

export interface ResourceState<T> {
  data: T | undefined;
  error: unknown;
  loading: boolean;
  /** Browser time of the last success. */
  loadedAt: number | null;
  /** Browser time since when this waits for an answer, or null if it does not. */
  askedAt: number | null;
}

type Load<T> = (read: ReadOptions) => Promise<T>;
/** Pass `background` when a timer asks, so that it does not count as a person. */
type Refresh = (read?: Pick<ReadOptions, 'background' | 'opening'>) => Promise<unknown>;

export class Resource<T> {
  readonly #load: Load<T>;
  readonly #listeners = new Set<() => void>();
  #state: ResourceState<T> = {
    data: undefined,
    error: undefined,
    loading: true,
    loadedAt: null,
    askedAt: null,
  };
  #inFlight: { controller: AbortController; done: Promise<T | undefined> } | null = null;

  constructor(load: Load<T>) {
    this.#load = load;
  }

  subscribe = (listener: () => void): (() => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };

  snapshot = (): ResourceState<T> => this.#state;

  /** Joins a request that is already running. Never rejects, the state has the error. */
  refresh = ({ background, opening }: Parameters<Refresh>[0] = {}): Promise<T | undefined> => {
    if (this.#inFlight) return this.#inFlight.done;
    const controller = new AbortController();
    // A read that starts anew does not make the wait any shorter.
    this.#update({ loading: true, askedAt: this.#state.askedAt ?? Date.now() });
    const done = this.#load({ signal: controller.signal, background, opening }).then(
      (data) => {
        if (controller.signal.aborted) return undefined;
        this.#inFlight = null;
        this.#loaded(data);
        return data;
      },
      (error: unknown) => {
        if (controller.signal.aborted || isAbort(error)) return undefined;
        this.#inFlight = null;
        // Keep the last good data. A failed read never looks like an empty one.
        this.#update({ error, loading: false, askedAt: null });
        return undefined;
      },
    );
    this.#inFlight = { controller, done };
    return done;
  };

  /**
   * What Aegis has from now on, or `undefined` if it did not say. A read that is
   * already running may have seen the time before a change, so it does not count.
   */
  reread = (read?: Parameters<Refresh>[0]): Promise<T | undefined> => {
    this.stop();
    return this.refresh(read);
  };

  /** Stores a newer value and drops a read that started before it. */
  replace = (data: T): void => {
    this.stop();
    this.#loaded(data);
  };

  stop = (): void => {
    this.#inFlight?.controller.abort();
    this.#inFlight = null;
  };

  /** Someone stopped using this. Others on the page may still wait for the answer. */
  release = (): void => {
    if (this.#listeners.size > 0) return;
    this.stop();
    this.#update({ askedAt: null });
  };

  #loaded(data: T): void {
    this.#update({
      data,
      error: undefined,
      loading: false,
      loadedAt: Date.now(),
      askedAt: null,
    });
  }

  #update(change: Partial<ResourceState<T>>): void {
    this.#state = { ...this.#state, ...change };
    for (const listener of this.#listeners) listener();
  }
}

/** Everything read during one session. It is dropped as a whole at sign-out. */
export class SessionCache {
  readonly #entries = new Map<string, unknown>();

  entry<T>(key: string, create: () => T): T {
    if (!this.#entries.has(key)) this.#entries.set(key, create());
    return this.#entries.get(key) as T;
  }

  drop(key: string): void {
    this.#entries.delete(key);
  }

  clear(): void {
    this.#entries.clear();
  }
}

export const CacheContext = createContext<SessionCache | null>(null);

export function useCache(): SessionCache {
  const cache = use(CacheContext);
  if (!cache) throw new Error('No session cache');
  return cache;
}

export interface LiveResource<T> extends ResourceState<T> {
  refresh: Refresh;
  reread: (read?: Parameters<Refresh>[0]) => Promise<T | undefined>;
  replace: (data: T) => void;
}

/**
 * Reads one record and keeps it for the session. `key` must identify the
 * request, because the first loader given for a key is the one that is used.
 */
export function useResource<T>(
  key: string,
  load: Load<T>,
  pollMs?: (data: T | undefined) => number | null,
): LiveResource<T> {
  const cache = useCache();
  const resource = cache.entry(key, () => new Resource(load));
  const state = useSyncExternalStore(resource.subscribe, resource.snapshot);
  const interval = pollMs?.(state.data) ?? null;

  // An answer to a timer can bring a new part of the page that reads something too.
  useEffect(() => {
    void resource.refresh({ opening: true });
    return resource.release;
  }, [resource]);

  useEffect(() => {
    if (interval === null) return;
    const timer = setInterval(() => void resource.refresh({ background: true }), interval);
    return () => {
      clearInterval(timer);
    };
  }, [resource, interval]);

  return useMemo(
    () => ({
      ...state,
      refresh: resource.refresh,
      reread: resource.reread,
      replace: resource.replace,
    }),
    [resource, state],
  );
}
