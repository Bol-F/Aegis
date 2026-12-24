import { createContext, use, useEffect, useRef, type ReactNode } from 'react';
import { CHECK_MS, useCheck } from './check.ts';
import { useAnnounce } from './components/Announcer.tsx';
import { usePatience } from './connection.ts';
import type { LiveResource } from './resource.ts';
import { UNKNOWN_COUNT, useReviewCount } from './reviewCount.ts';
import { canOpen } from './routes.ts';
import { useApi, useMe } from './session.tsx';
import type { CallPage } from './api/types.ts';

interface UnknownEffects {
  /** The oldest calls first. The data is `null` for someone who may not see calls. */
  effects: LiveResource<CallPage | null>;
  /** Empty if there is none, and never empty while nobody knows. */
  count: string;
}

const UnknownContext = createContext<UnknownEffects | null>(null);

/** The calls whose effect is unknown. Every page shares this answer. */
export function useUnknownEffects(): UnknownEffects {
  const watch = use(UnknownContext);
  if (!watch) throw new Error('Nobody watches for unknown effects');
  return watch;
}

/**
 * Tells every page how many calls have an unknown effect, because that must not
 * wait until someone opens the right list. Its timer never counts as a person.
 */
export function UnknownWatch({ children }: { children: ReactNode }) {
  const api = useApi();
  const effects = useCheck('calls', 'calls:unknown:all', (read) =>
    api.calls({ state: 'unknown', order: 'oldest', limit: 100 }, read),
  );
  const patient = usePatience();
  const count = countCalls(effects, patient);
  useNews(effects.data, count === UNKNOWN_COUNT);
  return <UnknownContext value={{ effects, count }}>{children}</UnknownContext>;
}

/**
 * How many calls wait for a reviewer. Whoever may not open the queue gets the
 * number of the calls they see, so that no number means the same to everyone.
 */
export function useWaitingCount(): string {
  const api = useApi();
  const reviews = useReviewCount();
  const patient = usePatience();
  const queue = canOpen('approvals', useMe());
  const calls = useCheck(
    'calls',
    'calls:pending:all',
    (read) =>
      queue
        ? Promise.resolve(null)
        : api.calls({ state: 'pending', order: 'oldest', limit: 100 }, read),
    queue ? null : CHECK_MS,
  );
  return queue ? reviews : countCalls(calls, patient);
}

/** One answer examines a part of a long history, and finding none there is not none. */
function countCalls(
  { data: calls, error }: LiveResource<CallPage | null>,
  patient: boolean,
): string {
  if (error) return UNKNOWN_COUNT;
  if (calls === undefined) return patient ? '' : UNKNOWN_COUNT;
  if (calls === null) return '';
  if (calls.items.length === 0) return calls.has_more ? UNKNOWN_COUNT : '';
  return `${String(calls.items.length)}${calls.has_more ? '+' : ''}`;
}

/**
 * Says a new one wherever someone is. The first answer is not news, unless the
 * page had to say before that nobody knows the number.
 */
function useNews(calls: CallPage | null | undefined, doubtful: boolean): void {
  const announce = useAnnounce();
  const known = useRef<ReadonlySet<string> | null>(null);
  useEffect(() => {
    if (doubtful) known.current ??= new Set();
  }, [doubtful]);
  useEffect(() => {
    if (!calls) return;
    const before = known.current;
    known.current = new Set(calls.items.map((each) => each.call_id));
    const added = before && calls.items.filter((each) => !before.has(each.call_id));
    if (added?.length) announce('A call has an unknown effect. Do not retry it.');
  }, [announce, calls]);
}
