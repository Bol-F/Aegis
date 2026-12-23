import { useEffect, useMemo, useRef, useSyncExternalStore, type RefObject } from 'react';
import { useAnnounce, useAnnounceChange } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { useFocusRescue } from '../../components/focus.ts';
import { LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { Page } from '../../components/Page.tsx';
import { describeError, isUnavailable } from '../../api/errors.ts';
import { serverNow, useConnection, useNow, useServerNow } from '../../connection.ts';
import { useCache } from '../../resource.ts';
import { navigate, useLocation } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { age, utcClock, utcDay } from '../../time.ts';
import { groupEvents, searchedDownTo, type FeedRow, type FeedState } from './feed.ts';
import { FeedStore } from './feedStore.ts';
import { FeedTable } from './FeedTable.tsx';
import { FilterBar } from './FilterBar.tsx';
import {
  hasFilters,
  mayHideLaterEvents,
  noFilters,
  readFilters,
  toQuery,
  writeFilters,
  type Filters,
} from './filters.ts';

export function EventsScreen() {
  const api = useApi();
  const cache = useCache();
  const { search } = useLocation();
  const filters = useMemo(() => readFilters(search), [search]);
  const feedKey = `feed${writeFilters(filters)}`;
  const store = cache.entry(feedKey, () => new FeedStore(api, toQuery(filters, serverNow())));
  const feed = useSyncExternalStore(store.subscribe, store.snapshot);
  const today = utcDay(useServerNow());
  const table = useRef<HTMLDivElement>(null);

  useEffect(() => store.start(), [store]);

  // Hold the rows still while someone reads further down.
  useEffect(() => {
    const onScroll = () => {
      const top = table.current?.getBoundingClientRect().top;
      if (top !== undefined) store.dispatch({ type: 'scrolled', away: top < 0 });
    };
    window.addEventListener('scroll', onScroll, { passive: true });
    return () => {
      window.removeEventListener('scroll', onScroll);
    };
  }, [store]);

  const rows = useMemo(() => groupEvents(feed.shown), [feed.shown]);
  const searched = useMemo(() => searchedDownTo(feed), [feed]);
  const filtered = hasFilters(filters);
  const ready = feed.phase === 'ready';
  const finished = ready && feed.nextBeforeSeq === null;
  // Setting Aegis up leaves records of its own, so an empty table is not the test.
  const unused = finished && !filtered && !rows.some((row) => row.kind === 'call');

  const end = useRef<HTMLDivElement>(null);

  // Without this a search that finds nothing looks as if it did nothing. The text
  // must not depend on the rows, or a match that a poll brings would repeat it.
  useAnnounceChange(
    searched !== null
      ? `The search found nothing down to sequence ${searched}.`
      : finished && filtered && rows.length === 0
        ? 'No matching events.'
        : '',
  );

  function apply(next: Filters) {
    navigate(paths.events() + writeFilters(next));
  }

  function showWaiting() {
    store.dispatch({ type: 'show-waiting' });
    window.scrollTo(0, 0);
  }

  return (
    <Page
      documentTitle="Events"
      section="Investigate / Events"
      heading="Events"
      lead={<p>What each agent tried to do, and whether it happened.</p>}
    >
      <FilterBar filters={filters} rows={rows} onChange={apply} />
      <FeedBar
        feed={feed}
        rows={rows}
        since={filters.range !== '' && filters.range !== 'custom' ? store.from : undefined}
        onPause={() => {
          store.dispatch({ type: feed.paused ? 'resume' : 'pause' });
        }}
        onReset={
          filtered
            ? () => {
                apply(noFilters);
              }
            : undefined
        }
      />
      <Connection feed={feed} />
      {feed.waiting.size > 0 ? (
        <div className="feed-waiting">
          <Button tone="primary" onClick={showWaiting}>
            Show {feed.waiting.size} new {feed.waiting.size === 1 ? 'event' : 'events'}
          </Button>
        </div>
      ) : null}
      <div ref={table}>
        {feed.phase === 'loading' ? <Loading what="events" /> : null}
        {feed.phase === 'failed' ? (
          <LoadError
            error={feed.error}
            onRetry={() => {
              store.start();
            }}
          />
        ) : null}
        {unused || (ready && rows.length === 0) ? (
          <EmptyFeed
            filtered={filtered}
            searched={searched}
            end={end}
            onReset={() => {
              apply(noFilters);
            }}
          />
        ) : null}
        {rows.length > 0 && mayHideLaterEvents(filters) ? (
          <p className="feed-note muted">
            These filters can hide later events of a call, so an outcome may have changed since the
            sequence shown. Open the call to see its current state.
          </p>
        ) : null}
        {rows.length > 0 ? (
          <FeedTable rows={rows} today={today} historical={mayHideLaterEvents(filters)} />
        ) : null}
      </div>
      {ready ? (
        <Older
          feed={feed}
          searched={searched}
          empty={rows.length === 0}
          end={end}
          onLoad={() => void store.loadOlder()}
        />
      ) : null}
    </Page>
  );
}

interface FeedBarProps {
  feed: FeedState;
  rows: FeedRow[];
  since: string | undefined;
  onPause: () => void;
  onReset: (() => void) | undefined;
}

function FeedBar({ feed, rows, since, onPause, onReset }: FeedBarProps) {
  const calls = rows.reduce((count, row) => count + (row.kind === 'call' ? 1 : 0), 0);
  const records = rows.length - calls;
  return (
    <div className="feed-bar">
      <div className="feed-controls">
        <Button aria-pressed={feed.paused} onClick={onPause} disabled={feed.phase !== 'ready'}>
          {feed.paused ? 'Resume updates' : 'Pause updates'}
        </Button>
        {onReset ? (
          <Button tone="quiet" onClick={onReset}>
            Reset filters
          </Button>
        ) : null}
      </div>
      {feed.phase === 'ready' && rows.length > 0 ? (
        <p className="feed-count">
          {calls} {calls === 1 ? 'call' : 'calls'}
          {records > 0
            ? ` and ${String(records)} other ${records === 1 ? 'record' : 'records'}`
            : ''}
          {feed.nextBeforeSeq === null ? '' : ' so far'}
          {since ? `, since ${since.slice(11, 19)} UTC` : ''}. Newest first.
        </p>
      ) : null}
    </div>
  );
}

function Connection({ feed }: { feed: FeedState }) {
  const announce = useAnnounce();
  const now = useNow();
  const { clockOffset } = useConnection();
  const broken = feed.phase === 'ready' && Boolean(feed.error);
  // A refusal is an answer, so the connection itself works.
  const problem = !broken
    ? null
    : isUnavailable(feed.error)
      ? 'Connection lost'
      : 'Updates stopped';
  const waiting = feed.waiting.size > 0;
  const wasBroken = useRef(false);

  useEffect(() => {
    if (problem !== null) announce(`${problem}. The rows are frozen.`);
    else if (wasBroken.current) announce('Updates work again.');
    wasBroken.current = problem !== null;
  }, [announce, problem]);

  // Announced once, not on every poll that brings more.
  useEffect(() => {
    if (waiting) announce('New events are waiting.');
  }, [announce, waiting]);

  if (problem === null || feed.lastUpdateAt === null) return null;
  return (
    <Notice tone="warn" title={`${problem}. These rows are frozen.`}>
      <p>
        {describeError(feed.error).title}. The last update came at{' '}
        {utcClock(feed.lastUpdateAt + clockOffset)} UTC, {age(now - feed.lastUpdateAt)} ago. Newer
        events may exist. This page tries again every two seconds.
      </p>
    </Notice>
  );
}

interface EmptyFeedProps {
  filtered: boolean;
  /** Set while older events are still unread. */
  searched: string | null;
  end: RefObject<HTMLDivElement | null>;
  onReset: () => void;
}

function EmptyFeed({ filtered, searched, end, onReset }: EmptyFeedProps) {
  const me = useMe();
  if (searched !== null) {
    return (
      <Notice title="Nothing matched so far in the newest events">
        <p>
          Aegis looked at every event from sequence {searched} on. Older events may still match.
        </p>
      </Notice>
    );
  }
  if (filtered) {
    return (
      <Notice title="No events match these filters" ref={end}>
        <p>Widen the time range, or remove a filter.</p>
        <Button onClick={onReset}>Reset filters</Button>
      </Notice>
    );
  }
  return (
    <Notice title="No agent has asked for anything yet">
      <p>Aegis records an event as soon as an agent makes a request.</p>
      {me.demo ? (
        <p>
          To see one, run the demo agent on the computer that hosts Aegis. The README has the
          command. Its request appears here within a few seconds.
        </p>
      ) : null}
    </Notice>
  );
}

interface OlderProps {
  feed: FeedState;
  searched: string | null;
  empty: boolean;
  /** What takes the place of the button once nothing older is left. */
  end: RefObject<HTMLDivElement | null>;
  onLoad: () => void;
}

function Older({ feed, searched, empty, end, onLoad }: OlderProps) {
  const finished = feed.nextBeforeSeq === null;
  const region = useFocusRescue(finished, () => end.current);
  if (finished) {
    return empty ? null : (
      <div className="feed-end" ref={end} tabIndex={-1}>
        <p className="muted">These are the oldest events that match.</p>
      </div>
    );
  }
  const loading = feed.older === 'loading';
  return (
    <div className="feed-end" {...region}>
      {searched !== null && !empty ? (
        <p className="muted">
          Nothing more matched down to sequence {searched}. Older events may still match.
        </p>
      ) : null}
      {/* It stays enabled, so that it keeps the focus for the next page. */}
      <Button onClick={onLoad} aria-disabled={loading || undefined}>
        {loading ? 'Loading older events' : empty ? 'Search older events' : 'Older events'}
      </Button>
      {feed.older === 'failed' ? (
        <p className="field-error" role="alert">
          Older events could not be loaded. Try again.
        </p>
      ) : null}
    </div>
  );
}
