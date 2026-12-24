import { createContext, use, useEffect, useSyncExternalStore } from 'react';

// A list of calls, and the call of it that is open beside it.

export interface CallListPlace {
  /** The address of the list. It stays the same while a call is open. */
  address: string;
  /** Its question. The page can have the address of a call. */
  search: string;
  /** The call that is open beside the list. */
  open: string | null;
  /** Tells in which order the calls stand, for the way to the next one. */
  report: (order: string) => void;
}

export const CallListContext = createContext<CallListPlace | null>(null);

export function useCallList(): CallListPlace {
  const place = use(CallListContext);
  if (!place) throw new Error('No list of calls');
  return place;
}

/** Tells the open call which ones stand before and after it. */
export function useCallOrder(calls: readonly string[]): void {
  const { report } = useCallList();
  const order = calls.join(' ');
  useEffect(() => {
    report(order);
  }, [order, report]);
}

/** Two sides need this much. A low window is for one thing at a time as well. */
const ROOM = '(width >= 62.5rem) and (height >= 30rem)';

/** True if a call fits beside its list. */
export function useRoomBeside(): boolean {
  return useSyncExternalStore(
    (listener) => {
      const query = window.matchMedia(ROOM);
      query.addEventListener('change', listener);
      return () => {
        query.removeEventListener('change', listener);
      };
    },
    () => window.matchMedia(ROOM).matches,
  );
}
