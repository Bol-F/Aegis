import {
  createContext,
  use,
  useEffect,
  useMemo,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from 'react';
import type { ManagementClient } from './api/client.ts';
import type { Me } from './api/types.ts';
import { CacheContext } from './resource.ts';
import { SessionStore, type SessionState } from './sessionStore.ts';

interface SessionValue {
  state: SessionState;
  api: ManagementClient;
  retry: () => void;
  signIn: (readerToken: string) => Promise<void>;
  signOut: () => Promise<void>;
}

const SessionContext = createContext<SessionValue | null>(null);

export function SessionProvider({ children }: { children: ReactNode }) {
  const [store] = useState(() => new SessionStore());
  const state = useSyncExternalStore(store.subscribe, store.snapshot);
  useEffect(() => store.start(), [store]);

  const value = useMemo<SessionValue>(
    () => ({
      state,
      api: store.api,
      retry: store.retry,
      signIn: store.signIn,
      signOut: store.signOut,
    }),
    [state, store],
  );

  return (
    <SessionContext value={value}>
      <CacheContext value={store.cache}>{children}</CacheContext>
    </SessionContext>
  );
}

export function useSession(): SessionValue {
  const value = use(SessionContext);
  if (!value) throw new Error('No session provider');
  return value;
}

export function useApi(): ManagementClient {
  return useSession().api;
}

/** Only for screens, which exist only while someone is signed in. */
export function useMe(): Me {
  const { state } = useSession();
  if (state.phase !== 'signed-in') throw new Error('Not signed in');
  return state.me;
}
