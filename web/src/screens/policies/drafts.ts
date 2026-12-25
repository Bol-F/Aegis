import { useEffect, useSyncExternalStore } from 'react';
import type { PolicyRule } from '../../api/types.ts';
import { useCache, type SessionCache } from '../../resource.ts';

export type DraftIntent = 'edit' | 'revert';

export interface SavedDraft {
  /** The revision the draft started from. */
  revision: string;
  intent: DraftIntent;
  /** The rules of the form, or the whole document as text. */
  content: PolicyRule[] | string;
}

/** Unpublished drafts. They live in the session cache, so they end with it. */
export class DraftStore {
  readonly #listeners = new Set<() => void>();
  #drafts: readonly SavedDraft[] = [];

  subscribe = (listener: () => void): (() => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };

  snapshot = (): readonly SavedDraft[] => this.#drafts;

  find(revision: string, intent: DraftIntent): SavedDraft | undefined {
    return this.#drafts.find((each) => each.revision === revision && each.intent === intent);
  }

  save(draft: SavedDraft): void {
    this.#update([...this.#others(draft.revision, draft.intent), draft]);
  }

  discard(revision: string, intent: DraftIntent): void {
    if (this.find(revision, intent)) this.#update(this.#others(revision, intent));
  }

  #others(revision: string, intent: DraftIntent): SavedDraft[] {
    return this.#drafts.filter((each) => each.revision !== revision || each.intent !== intent);
  }

  #update(drafts: readonly SavedDraft[]): void {
    this.#drafts = drafts;
    for (const listener of this.#listeners) listener();
  }
}

function draftsIn(cache: SessionCache): DraftStore {
  return cache.entry('policy-drafts', () => new DraftStore());
}

/** Whether clearing this cache would throw a draft away. */
export function hasDrafts(cache: SessionCache): boolean {
  return draftsIn(cache).snapshot().length > 0;
}

export function useDraftStore(): DraftStore {
  return draftsIn(useCache());
}

export function useDrafts(): readonly SavedDraft[] {
  const store = useDraftStore();
  return useSyncExternalStore(store.subscribe, store.snapshot);
}

/** The browser asks before a reload throws a draft away, on every page. */
export function useDraftGuard(): void {
  const waiting = useDrafts().length > 0;
  useEffect(() => {
    if (!waiting) return;
    const warn = (event: BeforeUnloadEvent) => {
      event.preventDefault();
    };
    window.addEventListener('beforeunload', warn);
    return () => {
      window.removeEventListener('beforeunload', warn);
    };
  }, [waiting]);
}
