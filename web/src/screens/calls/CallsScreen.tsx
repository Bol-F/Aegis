import { useEffect, useMemo, useRef } from 'react';
import type { CallState, CallSummary } from '../../api/types.ts';
import { useCallList, useCallOrder } from '../../callList.ts';
import { useAnnounce, useAnnounceChange } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { CallTableHead, CallTablePlaceholder } from '../../components/CallTable.tsx';
import { CallViews } from '../../components/CallViews.tsx';
import { SelectField } from '../../components/Field.tsx';
import { useListFocus } from '../../components/focus.ts';
import { AskedTo, AtTarget, InsideAegis } from '../../components/Journey.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page } from '../../components/Page.tsx';
import { ShortId, Text } from '../../components/Text.tsx';
import { RowTime } from '../../components/Time.tsx';
import { useConnection, useServerNow } from '../../connection.ts';
import { callStates, isCallState, shortId } from '../../labels.ts';
import { useCache, useResource } from '../../resource.ts';
import { BackLink, Link, navigate } from '../../router.tsx';
import { paths, seesAllAgents } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { age, toMillis, utcClock, utcDay } from '../../time.ts';

const POLL_MS = 5000;
const PAGE_SIZE = 50;

/** Calls leave these states on their own or by a person. Who waited longest comes first. */
const OPEN: readonly CallState[] = ['unknown', 'pending', 'approved', 'dispatching'];
/** These have a link of their own above the list. */
const LINKED: readonly CallState[] = ['unknown', 'pending'];
const OTHERS = Object.keys(callStates).filter(
  (state): state is CallState => isCallState(state) && !LINKED.includes(state),
);

interface Loaded {
  items: CallSummary[];
  more: boolean;
  pages: number;
}

/**
 * The calls that are in one state now. Every refresh reads all pages again,
 * because a call leaves the list as soon as its state changes.
 */
function useCalls(state: CallState) {
  const api = useApi();
  const wanted = useCache().entry(`calls:pages:${state}`, () => ({ pages: 1 }));
  const open = OPEN.includes(state);
  const calls = useResource(
    `calls:${state}`,
    async (read): Promise<Loaded> => {
      const items: CallSummary[] = [];
      let cursor: string | undefined;
      let pages = 0;
      do {
        const page = await api.calls(
          {
            state,
            order: open ? 'oldest' : 'newest',
            limit: PAGE_SIZE,
            ...(cursor === undefined ? {} : { cursor }),
          },
          read,
        );
        items.push(...page.items);
        cursor = page.next_cursor ?? undefined;
        pages += 1;
      } while (cursor !== undefined && pages < wanted.pages);
      return { items, more: cursor !== undefined, pages };
    },
    () => (open ? POLL_MS : null),
  );
  const { data, refresh } = calls;
  return {
    ...calls,
    showMore: () => {
      wanted.pages = (data?.pages ?? 0) + 1;
      void refresh();
    },
    /** True until the page that someone asked for is there. */
    extending: data !== undefined && data.more && data.pages < wanted.pages && !calls.error,
  };
}

export function CallsScreen() {
  const list = useCallList();
  const asked = new URLSearchParams(list.search).get('state');
  const state = isCallState(asked) ? asked : 'unknown';
  const me = useMe();
  const calls = useCalls(state);
  const { data } = calls;
  useCallOrder(useMemo(() => data?.items.map((call) => call.call_id) ?? [], [data]));
  const settles = me.roles.includes('operator') && me.features.includes('reconcile');
  const all = seesAllAgents(me);
  const linked = LINKED.includes(state);
  const part = list.open === null ? 'This page' : 'This list';
  const place = useListFocus();
  useAnnounceChange(data ? tally(data, state) : '');
  const more = data?.more ? (
    <div className="feed-end">
      <Button onClick={calls.showMore} aria-disabled={calls.extending || undefined}>
        {calls.extending ? 'Loading more calls' : 'More calls'}
      </Button>
    </div>
  ) : null;

  return (
    <Page
      documentTitle={callStates[state]}
      heading="Events"
      // With a call open, the way back leads from the call and stands in its bar.
      back={list.open === null ? <BackLink /> : null}
      note={
        data ? (
          <p className="feed-count">{tally(data, state)}</p>
        ) : calls.error ? null : (
          <Loading what="calls" />
        )
      }
    >
      <div className="list-bar">
        <CallViews address={paths.calls(state)} />
        <div className="page-actions state-choice">
          <SelectField
            label={linked ? 'Other states' : 'State now'}
            value={linked ? '' : state}
            onChange={(event) => {
              if (isCallState(event.target.value)) navigate(paths.calls(event.target.value));
            }}
          >
            {linked ? <option value="">Choose a state</option> : null}
            {OTHERS.map((other) => (
              <option key={other} value={other}>
                {callStates[other]}
              </option>
            ))}
          </SelectField>
        </div>
      </div>
      {all && (!data || OPEN.includes(state)) ? null : (
        <div className="feed-bar">
          {all ? null : <p className="muted">Only calls of your agents.</p>}
          {data && !OPEN.includes(state) ? <LoadAgain key={state} calls={calls} /> : null}
        </div>
      )}
      <StaleNotice key={`${state} ${part}`} of={calls} what={part} />
      {data ? (
        <div className="focus-region" {...place}>
          {state === 'unknown' && data.items.length > 0 ? (
            <p>
              Do not retry these calls. {settles ? 'Open one' : 'An operator can open one'} and
              record what the receipt at the target shows.
            </p>
          ) : null}
          {data.items.length === 0 && data.more ? (
            // Aegis bounds how much history one question of an owner reads.
            <Notice title="No call of your agents found so far">
              <p>
                Aegis examines a long history in parts, and this part is the{' '}
                {OPEN.includes(state) ? 'oldest' : 'newest'}. The rest was not examined yet.
              </p>
            </Notice>
          ) : data.items.length === 0 ? (
            <div className="sides">
              <CallTablePlaceholder time="Asked, UTC" rows={0} />
              <div>
                <Notice title={emptyTitle(state, all)}>
                  <p>The events still show the calls that were in this state before.</p>
                </Notice>
              </div>
            </div>
          ) : (
            <div className="sides" data-frozen={Boolean(calls.error)}>
              <CallTable calls={data.items} list={list.address} open={list.open} />
              {more}
            </div>
          )}
          {data.items.length === 0 ? more : null}
        </div>
      ) : (
        <div className="sides">
          <CallTablePlaceholder time="Asked, UTC" rows={calls.error ? 0 : 12} />
          {calls.error ? (
            <LoadError error={calls.error} onRetry={() => void calls.refresh()} />
          ) : null}
        </div>
      )}
    </Page>
  );
}

/** More calls end all the time, and a list of ended calls does not ask again by itself. */
function LoadAgain({ calls }: { calls: ReturnType<typeof useCalls> }) {
  const { clockOffset } = useConnection();
  const announce = useAnnounce();
  const asked = useRef(false);
  const { loading, error, loadedAt } = calls;
  useEffect(() => {
    if (loading || !asked.current) return;
    asked.current = false;
    if (!error) announce('The list was loaded again.');
  }, [announce, error, loading]);
  return (
    <div className="load-again">
      {loadedAt === null ? null : <p>Loaded at {utcClock(loadedAt + clockOffset)} UTC</p>}
      <Button
        aria-disabled={loading || undefined}
        onClick={() => {
          asked.current = true;
          void calls.refresh();
        }}
      >
        Load again
      </Button>
    </div>
  );
}

/** An owner sees only the calls of the own agents, so the page speaks only of those. */
function emptyTitle(state: CallState, all: boolean): string {
  if (state === 'unknown') {
    return all
      ? 'No call has an unknown effect'
      : 'None of your agents has a call with an unknown effect';
  }
  const which = all ? 'No call is' : 'None of your agents has a call';
  return `${which} in the state “${callStates[state]}”`;
}

function tally({ items, more }: Loaded, state: CallState): string {
  if (items.length === 0) return more ? 'No calls so far.' : 'No calls.';
  const order = OPEN.includes(state) ? 'Oldest first.' : 'Newest first.';
  const count = `${String(items.length)} ${items.length === 1 ? 'call' : 'calls'}`;
  return `${count}${more ? ' so far' : ''}. ${order}`;
}

function CallTable({
  calls,
  list,
  open,
}: {
  calls: CallSummary[];
  list: string;
  open: string | null;
}) {
  const now = useServerNow();
  const today = utcDay(now);
  return (
    <table className="grid feed calls" role="table">
      <caption className="visually-hidden">Calls in this state</caption>
      <CallTableHead time="Asked, UTC" />
      <tbody role="rowgroup">
        {calls.map((call) => (
          <tr
            key={call.call_id}
            role="row"
            data-kind="call"
            data-state={call.state}
            data-open={call.call_id === open}
          >
            <td role="cell" className="cell-time">
              <RowTime value={call.created_at} today={today} />
            </td>
            <td role="cell" className="cell-agent">
              <Text>{call.agent}</Text>
            </td>
            <td role="cell" className="cell-action">
              <Link
                className="row-link"
                to={paths.call(call.call_id)}
                focusKey={call.call_id}
                list={list}
                aria-current={call.call_id === open || undefined}
              >
                <AskedTo tool={call.tool} resource={call.resource} />
                <span className="visually-hidden">, call {shortId(call.call_id)}</span>
              </Link>
            </td>
            <td role="cell" className="cell-decision">
              <InsideAegis
                state={call.state}
                reason={call.reason}
                decision={call.approval_id === null ? call.decision : 'require_approval'}
                note={
                  isCallState(call.state) && OPEN.includes(call.state)
                    ? `Asked ${age(now - toMillis(call.created_at))} ago`
                    : null
                }
              />
            </td>
            <td role="cell" className="cell-outcome">
              <AtTarget state={call.state} reason={call.reason} />
            </td>
            <td role="cell" className="cell-id">
              <ShortId id={call.call_id} />
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
