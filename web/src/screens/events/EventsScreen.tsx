import {
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type RefObject,
} from 'react';
import { flushSync } from 'react-dom';
import { useCheck } from '../../check.ts';
import { useAnnounce, useAnnounceChange } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { useFocusRescue, useLeavingFocus } from '../../components/focus.ts';
import { LoadError, Loading, Notice } from '../../components/Notice.tsx';
import { Page } from '../../components/Page.tsx';
import { describeError, wasAnswered } from '../../api/errors.ts';
import { serverNow, useConnection, useNow, useServerNow } from '../../connection.ts';
import { useOwnChanges } from '../../ownChanges.ts';
import { useCache } from '../../resource.ts';
import { Link, navigate, useLocation } from '../../router.tsx';
import { canOpen, paths, seesAllAgents } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { age, utcClock, utcDay, utcParts } from '../../time.ts';
import { ActiveFilters } from './ActiveFilters.tsx';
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
  const own = useOwnChanges();
  const { search } = useLocation();
  const filters = useMemo(() => readFilters(search), [search]);
  const feedKey = `feed${writeFilters(filters)}`;
  const store = cache.entry(feedKey, () => new FeedStore(api, toQuery(filters, serverNow()), own));
  const feed = useSyncExternalStore(store.subscribe, store.snapshot);
  const today = utcDay(useServerNow());
  const table = useRef<HTMLDivElement>(null);
  // Open again after someone looked at a call and came back.
  const panel = cache.entry('feed:panel', () => new Map<'open', boolean>());
  const [open, setOpen] = useState(panel.get('open') ?? false);
  const filterButton = useRef<HTMLButtonElement>(null);
  const filterId = useId();
  const health = useCheck('health', 'health', (read) => api.health(read));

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
  // What waits behind its button may be the first event, or the only match.
  const waiting = feed.waiting.size > 0;
  // Setting Aegis up leaves records of its own, so an empty table is not the test.
  // An agent whose request was refused before a decision did ask.
  const unused =
    finished &&
    !filtered &&
    !rows.some((row) => row.kind === 'call' || row.latest.kind === 'request.rejected');

  const end = useRef<HTMLDivElement>(null);

  // Without this a search that finds nothing looks as if it did nothing. The text
  // must not depend on the rows, or a match that a poll brings would repeat it.
  useAnnounceChange(
    waiting
      ? ''
      : searched !== null
        ? `The search found nothing down to sequence ${searched}.`
        : finished && filtered && rows.length === 0
          ? 'No matching events.'
          : '',
  );

  function apply(next: Filters) {
    navigate(paths.events() + writeFilters(next));
  }

  /** The pressed control goes away with its filter, so focus needs a new place. */
  function remove(next: Filters) {
    apply(next);
    filterButton.current?.focus({ preventScroll: true });
  }

  function showWaiting() {
    // The button goes away, so focus moves on to what it showed.
    flushSync(() => {
      store.dispatch({ type: 'show-waiting' });
    });
    window.scrollTo(0, 0);
    const first = table.current?.querySelector<HTMLElement>('tbody a[href]');
    const next = first ?? document.querySelector<HTMLElement>('h1');
    next?.focus({ preventScroll: true });
    // On a small screen the filters can fill the page above the rows.
    next?.scrollIntoView({ block: 'nearest' });
  }

  const verification = health.data?.evidence.verification;
  // A filter leaves gaps, and a mismatch makes the mark worthless.
  const verifiedSeq =
    filtered || health.error || !verification || verification.status === 'mismatch'
      ? null
      : verification.verified_seq;
  const since = filters.range !== '' && filters.range !== 'custom' ? store.from : undefined;

  return (
    <Page
      documentTitle="Events"
      heading="Events"
      actions={
        <>
          <Button
            ref={filterButton}
            aria-expanded={open}
            aria-controls={open ? filterId : undefined}
            onClick={() => {
              panel.set('open', !open);
              setOpen(!open);
            }}
          >
            Filter
          </Button>
          <Button
            onClick={() => {
              store.dispatch({ type: feed.paused ? 'resume' : 'pause' });
            }}
            disabled={feed.phase !== 'ready'}
          >
            {feed.paused ? 'Resume updates' : 'Pause updates'}
          </Button>
        </>
      }
    >
      {open ? <FilterBar id={filterId} filters={filters} rows={rows} onChange={apply} /> : null}
      <div className="feed-bar">
        <ActiveFilters filters={filters} onChange={remove} />
        <Tally feed={feed} rows={rows} since={since} today={today} />
      </div>
      <Connection key={feedKey} feed={feed} />
      {waiting ? (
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
        {!waiting && (unused || (ready && rows.length === 0)) ? (
          <EmptyFeed
            filtered={filtered}
            searched={searched}
            end={end}
            onReset={() => {
              remove(noFilters);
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
          <FeedTable
            rows={rows}
            today={today}
            historical={mayHideLaterEvents(filters)}
            verifiedSeq={verifiedSeq}
          />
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

interface TallyProps {
  feed: FeedState;
  rows: FeedRow[];
  since: string | undefined;
  today: string;
}

function Tally({ feed, rows, since, today }: TallyProps) {
  if (feed.phase !== 'ready' || rows.length === 0) return null;
  const calls = rows.reduce((count, row) => count + (row.kind === 'call' ? 1 : 0), 0);
  const records = rows.length - calls;
  const start = since === undefined ? null : utcParts(since);
  return (
    <p className="feed-count">
      {calls} {calls === 1 ? 'call' : 'calls'}
      {records > 0 ? ` and ${String(records)} other ${records === 1 ? 'record' : 'records'}` : ''}
      {feed.nextBeforeSeq === null ? '' : ' so far'}
      {start ? `, since ${start.day === today ? '' : `${start.date}, `}${start.time} UTC` : ''}.
      Newest first.
    </p>
  );
}

function Connection({ feed }: { feed: FeedState }) {
  const announce = useAnnounce();
  const now = useNow();
  const { clockOffset } = useConnection();
  const ready = feed.phase === 'ready';
  const broken = ready && Boolean(feed.error);
  // A refusal or a fault that Aegis reports is an answer, so the connection itself works.
  const problem = !broken ? null : wasAnswered(feed.error) ? 'Updates stopped' : 'Connection lost';
  const waiting = feed.waiting.size > 0;
  const wasBroken = useRef(false);

  useEffect(() => {
    if (problem !== null) announce(`${problem}. The rows are frozen.`);
    else if (wasBroken.current && ready) announce('Updates work again.');
    wasBroken.current = problem !== null;
  }, [announce, problem, ready]);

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
  if (searched !== null) {
    return (
      <Notice title="Nothing matched so far in the newest events">
        <p>
          Aegis looked at every event from sequence {searched} on. Older events may still match.
        </p>
      </Notice>
    );
  }
  return filtered ? <NoMatch end={end} onReset={onReset} /> : <NoRequest />;
}

function NoRequest() {
  const me = useMe();
  // It goes away with the first request.
  const region = useLeavingFocus<HTMLDivElement>();
  const all = seesAllAgents(me);
  return (
    <div ref={region}>
      <Notice
        title={all ? 'No request is recorded yet' : 'No request of your agents is recorded yet'}
      >
        <p>
          Aegis records every request that it decides.{' '}
          {all ? null : 'This page shows only those of the agents you own.'}
        </p>
        {canOpen('overview', me) ? (
          <p>
            The overview has the <Link to={paths.overview()}>steps to the first governed call</Link>
            .
          </p>
        ) : null}
        {me.demo && all ? (
          <p>
            To see one, run the demo agent on the computer that hosts Aegis. The README has the
            command. Its request appears here within a few seconds.
          </p>
        ) : null}
      </Notice>
    </div>
  );
}

function NoMatch({ end, onReset }: Pick<EmptyFeedProps, 'end' | 'onReset'>) {
  // It goes away as soon as a poll brings the first match.
  const region = useLeavingFocus<HTMLDivElement>();
  return (
    <div ref={region}>
      <Notice title="No events match these filters" ref={end}>
        <p>Widen the time range, or remove a filter.</p>
        <Button onClick={onReset}>Reset filters</Button>
      </Notice>
    </div>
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
