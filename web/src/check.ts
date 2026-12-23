import type { ReadOptions } from './api/client.ts';
import { useResource, type LiveResource } from './resource.ts';
import { canOpen, type RouteName } from './routes.ts';
import { useMe } from './session.tsx';

export const CHECK_MS = 10_000;

/** Reads what a page also shows, and answers `null` if this person has no such page. */
export function useCheck<T>(
  page: RouteName,
  key: string,
  load: (read: ReadOptions) => Promise<T>,
  pollMs: number | null = CHECK_MS,
): LiveResource<T | null> {
  const allowed = canOpen(page, useMe());
  return useResource<T | null>(
    allowed ? key : `closed:${key}`,
    (read) => (allowed ? load(read) : Promise.resolve(null)),
    () => (allowed ? pollMs : null),
  );
}
