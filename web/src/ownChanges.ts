import { useCache } from './resource.ts';

/**
 * The calls that this person settled or decided in this session. The feed may
 * hold new events back, but never the result of what someone just did.
 */
export function useOwnChanges(): Set<string> {
  return useCache().entry('own-changes', () => new Set<string>());
}
