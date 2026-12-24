import { createContext, use, useEffect, useRef, type ReactNode } from 'react';
import { CHECK_MS, useCheck } from './check.ts';
import { useAnnounce } from './components/Announcer.tsx';
import { usePatience } from './connection.ts';
import { useResource, type LiveResource } from './resource.ts';
import { UNKNOWN_COUNT, useReviewCount } from './reviewCount.ts';
import { canOpen, seesAllAgents } from './routes.ts';
import { useApi, useMe } from './session.tsx';
import type { CallPage } from './api/types.ts';
import { outcomeLabel } from './labels.ts';

/** What everyone who sees such a call may know of it. */
interface UnknownCall {
  call_id: string;
  agent: string;
  resource: string;
}

interface UnknownEffects {
  /** The oldest calls first. The data is `null` for someone who may not see calls. */
  effects: LiveResource<CallPage | null>;
  /** With the approved changes for a reviewer who may not list every call. */
  calls: readonly UnknownCall[];
  /** There may be more of them than Aegis named. */
  more: boolean;
  /**
   * Empty if there is none, and never empty while nobody knows. Beside a list of
   * calls it counts only what that list shows.
   */
  count: string;
  /** The last question got no answer, so the number is from the one before. */
  old: boolean;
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
  const ended = useEndedReviews();
  const patient = usePatience();
  const lists = canOpen('calls', useMe());
  const own = effects.data?.items ?? [];
  const calls = [
    ...own,
    ...ended.calls.filter((each) => own.every(({ call_id: id }) => id !== each.call_id)),
  ];
  const counted = lists ? own.length : calls.length;
  const known = ended.failed && !lists ? UNKNOWN_COUNT : countCalls(effects, patient);
  // An unknown effect does not go away because Aegis is silent. Someone settles it.
  const old = known === UNKNOWN_COUNT && counted > 0;
  const more = effects.data?.has_more ?? false;
  const count = known === '' || old ? plus(counted, more) : known;
  // What the slower of two first answers brings is not new.
  const waits = (effects.data === undefined && !effects.error) || ended.waits;
  useNews(waits ? undefined : calls, count === UNKNOWN_COUNT);
  return <UnknownContext value={{ effects, calls, more, count, old }}>{children}</UnknownContext>;
}

function plus(count: number, more: boolean): string {
  return count === 0 ? '' : `${String(count)}${more ? '+' : ''}`;
}

/**
 * Whoever approved a change hears that nobody knows its effect, also without a page
 * for calls or with one that lists only the own agents. The server lists only the
 * newest ended reviews, so this may miss an old one.
 */
function useEndedReviews(): { calls: UnknownCall[]; waits: boolean; failed: boolean } {
  const api = useApi();
  const me = useMe();
  const asks = canOpen('approvals', me) && !(canOpen('calls', me) && seesAllAgents(me));
  const { data, error } = useResource(
    asks ? 'approvals:decided' : 'closed:approvals:decided',
    (read) => (asks ? api.approvals('decided', read) : Promise.resolve([])),
    () => (asks ? CHECK_MS : null),
  );
  if (!asks) return { calls: [], waits: false, failed: false };
  const calls = (data ?? [])
    .filter((each) => outcomeLabel(each.call_state, each.call_reason).form === 'unknown')
    .map((each) => ({ ...each, resource: each.resource ?? each.tool }));
  return { calls, waits: data === undefined && !error, failed: Boolean(error) };
}

/**
 * How many calls wait for a reviewer. The queue has every review, so its number is
 * right only for someone who sees every call. Others get the number of the calls
 * they see, because it leads to a list of those.
 */
export function useWaitingCount(): string {
  const api = useApi();
  const reviews = useReviewCount();
  const patient = usePatience();
  const me = useMe();
  const queue = canOpen('approvals', me) && seesAllAgents(me);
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
  return plus(calls.items.length, calls.has_more);
}

/**
 * Says a new one wherever someone is. The first answer is not news, unless the
 * page had to say before that nobody knows the number.
 */
function useNews(calls: readonly UnknownCall[] | undefined, doubtful: boolean): void {
  const announce = useAnnounce();
  const known = useRef<ReadonlySet<string> | null>(null);
  useEffect(() => {
    if (doubtful) known.current ??= new Set();
  }, [doubtful]);
  useEffect(() => {
    if (!calls) return;
    const before = known.current;
    known.current = new Set(calls.map((each) => each.call_id));
    const added = before && calls.filter((each) => !before.has(each.call_id));
    if (added?.length) announce('A call has an unknown effect. Do not retry it.');
  }, [announce, calls]);
}
