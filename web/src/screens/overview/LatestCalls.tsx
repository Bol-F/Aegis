import { useMemo, useRef } from 'react';
import { flushSync } from 'react-dom';
import { useCheck } from '../../check.ts';
import { Button } from '../../components/Button.tsx';
import { FeedTable } from '../../components/FeedTable.tsx';
import { useListFocus } from '../../components/focus.ts';
import { Icon } from '../../components/Icon.tsx';
import { LoadError, StaleNotice } from '../../components/Notice.tsx';
import { useServerNow } from '../../connection.ts';
import { groupEvents, mergeEvents, type FeedRow } from '../../feed.ts';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi } from '../../session.tsx';
import { hold, useHeldRows } from '../../steady.ts';
import { utcDay } from '../../time.ts';

const MOST = 8;
const PAGE_SIZE = 50;
const keyOf = (row: FeedRow) => row.key;

/** What the agents did last. The page of the events has everything before it. */
export function LatestCalls() {
  const api = useApi();
  const events = useCheck('events', 'events:latest', (read) =>
    api.events({ limit: PAGE_SIZE }, read),
  );
  const { data } = events;
  const calls = useMemo(
    () => groupEvents(mergeEvents(new Map(), data?.items ?? [])).filter(isCall),
    [data],
  );
  const { held, use, release } = useHeldRows(calls);
  const { rows, fresh } = useMemo(() => hold(held, calls, keyOf), [held, calls]);
  const shown = useMemo(() => rows.slice(0, MOST).map(({ item }) => item), [rows]);
  const today = utcDay(useServerNow());
  const place = useListFocus();
  const table = useRef<HTMLDivElement>(null);

  function show() {
    // The button goes away, so focus moves on to what it showed.
    flushSync(release);
    table.current?.querySelector<HTMLElement>('tbody a[href]')?.focus();
  }

  if (data === null || (data !== undefined && shown.length === 0)) return null;
  if (data === undefined && !events.error) return null;
  return (
    <section className="latest" {...place}>
      <div className="section-head">
        <h2>Latest calls</h2>
        {fresh.length > 0 ? (
          <Button icon="newer" onClick={show}>
            Show {fresh.length} new {fresh.length === 1 ? 'call' : 'calls'}
          </Button>
        ) : null}
        <Link className="more" to={paths.events()}>
          All events
          <Icon name="more" />
        </Link>
      </div>
      <StaleNotice of={events} what="The list of the latest calls" />
      {data === undefined ? (
        <LoadError error={events.error} onRetry={() => void events.refresh()} />
      ) : (
        <div
          ref={table}
          className="sides"
          data-frozen={events.error ? true : undefined}
          onPointerMove={use}
          onPointerDown={use}
          onTouchMove={use}
          onFocus={use}
          onKeyDown={use}
        >
          <FeedTable caption="The latest calls, newest first" rows={shown} today={today} />
        </div>
      )}
    </section>
  );
}

const isCall = (row: FeedRow) => row.kind === 'call';
