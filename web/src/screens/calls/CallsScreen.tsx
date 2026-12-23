import type { CallState, CallSummary } from '../../api/types.ts';
import { useAnnounceChange } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { SelectField } from '../../components/Field.tsx';
import { AskedTo, AtTarget, InsideAegis } from '../../components/Journey.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page } from '../../components/Page.tsx';
import { ShortId, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { callStates, isCallState, shortId } from '../../labels.ts';
import { useCache, useResource } from '../../resource.ts';
import { BackLink, Link, navigate, useLocation } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';

const POLL_MS = 5000;
const PAGE_SIZE = 50;

/** Calls leave these states on their own or by a person. Who waited longest comes first. */
const OPEN: readonly CallState[] = ['unknown', 'pending', 'approved', 'dispatching'];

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

function backLabel(to: string): string {
  if (to.startsWith('/overview')) return 'Back to the overview';
  if (to.startsWith('/health')) return 'Back to health';
  return 'Back to events';
}

export function CallsScreen() {
  const { search } = useLocation();
  const asked = new URLSearchParams(search).get('state');
  const state = isCallState(asked) ? asked : 'unknown';
  const me = useMe();
  const calls = useCalls(state);
  const { data } = calls;
  const settles = me.roles.includes('operator') && me.features.includes('reconcile');
  useAnnounceChange(data ? tally(data, state) : '');

  return (
    <Page
      documentTitle="Calls by state"
      heading="Calls by state"
      back={<BackLink fallback={paths.events()} label={backLabel} />}
      lead={<p>Where calls stand now. The events also show what they were before.</p>}
    >
      <div className="feed-bar">
        <div className="state-choice">
          <SelectField
            label="State now"
            value={state}
            onChange={(event) => {
              if (isCallState(event.target.value)) navigate(paths.calls(event.target.value));
            }}
          >
            {Object.entries(callStates).map(([name, label]) => (
              <option key={name} value={name}>
                {label}
              </option>
            ))}
          </SelectField>
        </div>
        {data ? <p className="feed-count">{tally(data, state)}</p> : null}
      </div>
      <StaleNotice error={data ? calls.error : null} loadedAt={calls.loadedAt} />
      {data ? (
        <>
          {state === 'unknown' && data.items.length > 0 ? (
            <p>
              Do not retry these calls. {settles ? 'Open one' : 'An operator can open one'} and
              record what the receipt at the target shows.
            </p>
          ) : null}
          {data.items.length === 0 ? (
            <Notice title={emptyTitle(state)}>
              <p>The events still show the calls that were in this state before.</p>
            </Notice>
          ) : (
            <CallTable calls={data.items} />
          )}
          {data.more ? (
            <Button onClick={calls.showMore} aria-disabled={calls.extending || undefined}>
              {calls.extending ? 'Loading more calls' : 'More calls'}
            </Button>
          ) : null}
        </>
      ) : calls.error ? (
        <LoadError error={calls.error} onRetry={() => void calls.refresh()} />
      ) : (
        <Loading what="calls" />
      )}
    </Page>
  );
}

function emptyTitle(state: CallState): string {
  return state === 'unknown'
    ? 'No call has an unknown effect'
    : `No call is in the state “${callStates[state]}”`;
}

function tally({ items, more }: Loaded, state: CallState): string {
  if (items.length === 0) return 'No calls.';
  const order = OPEN.includes(state) ? 'Oldest first.' : 'Newest first.';
  const count = `${String(items.length)} ${items.length === 1 ? 'call' : 'calls'}`;
  return `${count}${more ? ' so far' : ''}. ${order}`;
}

function CallTable({ calls }: { calls: CallSummary[] }) {
  return (
    <table className="grid feed calls" role="table">
      <caption className="visually-hidden">Calls in this state</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col" className="cell-time">
            Asked, UTC
          </th>
          <th role="columnheader" scope="col" className="cell-agent">
            Agent
          </th>
          <th role="columnheader" scope="col">
            Asked to
          </th>
          <th role="columnheader" scope="col" className="cell-decision">
            Inside Aegis
          </th>
          <th role="columnheader" scope="col" className="cell-outcome">
            At the target
          </th>
          <th role="columnheader" scope="col" className="cell-id">
            Call ID
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {calls.map((call) => (
          <tr key={call.call_id} role="row" data-kind="call" data-state={call.state}>
            <td role="cell" className="cell-time">
              <DateTime value={call.created_at} />
            </td>
            <td role="cell" className="cell-agent">
              <Text>{call.agent}</Text>
            </td>
            <td role="cell" className="cell-action">
              <Link className="row-link" to={paths.call(call.call_id)} focusKey={call.call_id}>
                <AskedTo tool={call.tool} resource={call.resource} />
                <span className="visually-hidden">, call {shortId(call.call_id)}</span>
              </Link>
            </td>
            <td role="cell" className="cell-decision">
              <InsideAegis
                state={call.state}
                reason={call.reason}
                decision={call.decision}
                reviewed={call.approval_id !== null}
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
