import { useCallback, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { CallListContext, type CallListPlace } from './callList.ts';
import { useAnnounce } from './components/Announcer.tsx';
import { Button } from './components/Button.tsx';
import { ErrorBoundary } from './components/ErrorBoundary.tsx';
import { PagePlaceContext } from './components/Page.tsx';
import { ShortId } from './components/Text.tsx';
import { shortId } from './labels.ts';
import { BackLink, navigate } from './router.tsx';
import { callListAt, paths } from './routes.ts';
import { CallScreen } from './screens/calls/CallScreen.tsx';
import { CallsScreen } from './screens/calls/CallsScreen.tsx';
import { EventsScreen } from './screens/events/EventsScreen.tsx';

interface WorkbenchProps {
  /** The address of the list, or `null` if a call fills the page. */
  list: string | null;
  call: string | null;
}

/**
 * A list of calls, one call, or both side by side. The call keeps its place in
 * the tree in each case, so a form in it survives a turned or resized screen.
 */
export function Workbench({ list, call }: WorkbenchProps) {
  const [order, report] = useState('');
  const at = callListAt(list);
  const beside = list !== null && call !== null;
  const search = at?.search ?? '';
  const place = useMemo<CallListPlace | null>(
    () => (list === null ? null : { address: list, search, open: call, report }),
    [call, list, search],
  );
  return (
    <div className="workbench" data-beside={beside}>
      {place !== null && at !== null ? (
        <CallListContext value={place}>
          <PagePlaceContext value={beside ? 'list' : 'whole'}>
            <div className="list-view">
              <ErrorBoundary key={at.name}>
                {at.name === 'events' ? <EventsScreen /> : <CallsScreen />}
              </ErrorBoundary>
            </div>
          </PagePlaceContext>
        </CallListContext>
      ) : null}
      {call === null ? null : <OpenCall id={call} list={beside ? list : null} order={order} />}
    </div>
  );
}

function OpenCall({ id, list, order }: { id: string; list: string | null; order: string }) {
  const beside = list !== null;
  const view = useRef<HTMLDivElement>(null);
  // The next call starts at its title, however far down the last one was read.
  useLayoutEffect(() => {
    view.current?.scrollTo(0, 0);
  }, [id]);
  const close = (event: KeyboardEvent<HTMLElement>) => {
    if (event.key !== 'Escape' || event.defaultPrevented || !beside) return;
    // Nobody loses what they typed by a key that also closes smaller things.
    if (event.target instanceof Element && event.target.closest('form, dialog')) return;
    window.history.back();
  };
  return (
    <div
      className="call-view"
      ref={view}
      role={beside ? 'region' : undefined}
      aria-label={beside ? 'Open call' : undefined}
      onKeyDown={close}
    >
      {beside ? <CallBar id={id} list={list} order={order} /> : null}
      <PagePlaceContext value={beside ? 'beside' : 'whole'}>
        <ErrorBoundary key={id}>
          <CallScreen id={id} />
        </ErrorBoundary>
      </PagePlaceContext>
    </div>
  );
}

/** Leads from call to call without the way back to the list. */
function CallBar({ id, list, order }: { id: string; list: string; order: string }) {
  const announce = useAnnounce();
  const ids = useMemo(() => order.split(' ').filter((each) => each !== ''), [order]);
  const at = ids.indexOf(id);
  const step = useCallback(
    (by: 1 | -1) => {
      const next = at === -1 ? undefined : ids[at + by];
      if (next === undefined) return;
      navigate(paths.call(next), { list });
      announce(`Call ${shortId(next)} is open.`);
    },
    [announce, at, ids, list],
  );
  return (
    <div className="call-bar">
      <p>
        Call <ShortId id={id} />
      </p>
      <Button
        tone="quiet"
        icon="previous"
        label="hidden"
        title="Previous call"
        aria-disabled={at <= 0 || undefined}
        onClick={() => {
          step(-1);
        }}
      >
        Previous call
      </Button>
      <Button
        tone="quiet"
        icon="next"
        label="hidden"
        title="Next call"
        aria-disabled={at === -1 || at === ids.length - 1 || undefined}
        onClick={() => {
          step(1);
        }}
      >
        Next call
      </Button>
      <Button
        tone="quiet"
        icon="expand"
        label="hidden"
        title="Open as a whole page"
        onClick={() => {
          navigate(paths.call(id), { replace: true });
        }}
      >
        Open as a whole page
      </Button>
      <BackLink fallback={list} closes />
    </div>
  );
}
