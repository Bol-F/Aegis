import { useEffect } from 'react';
import type { CallSummary } from '../api/types.ts';
import { useServerNow } from '../connection.ts';
import { toolWords } from '../labels.ts';
import { UNKNOWN_COUNT } from '../reviewCount.ts';
import { Link } from '../router.tsx';
import { paths } from '../routes.ts';
import { age, toMillis } from '../time.ts';
import { useUnknownEffects, useWaitingCount } from '../UnknownWatch.tsx';
import { useAnnounce } from './Announcer.tsx';
import { useLeavingFocus } from './focus.ts';
import { Icon } from './Icon.tsx';
import { OutcomeGlyph } from './Outcome.tsx';
import { Text } from './Text.tsx';

const DENIED = '/events?decision=deny';

/** The questions people ask most, each one a list of its own. */
export function CallViews({ address }: { address: string }) {
  // Other filters narrow a list and do not make it another one.
  const at = address.startsWith('/events')
    ? new URLSearchParams(address.split('?')[1]).get('decision') === 'deny'
      ? DENIED
      : paths.events()
    : address;
  const { count: unknown, old } = useUnknownEffects();
  const waiting = useWaitingCount();
  const views = [
    { to: paths.events(), label: 'All', more: ' events', count: '' },
    {
      to: paths.calls('unknown'),
      label: 'Effect unknown',
      count: unknown,
      alarm: unknown !== '' && unknown !== UNKNOWN_COUNT,
      old,
    },
    {
      to: paths.calls('pending'),
      label: 'Waiting',
      more: ' for a reviewer',
      count: waiting,
    },
    { to: DENIED, label: 'Denied', count: '' },
  ];
  return (
    <nav className="views" aria-label="Lists of calls">
      {views.map(({ to, label, more, count, alarm, old: before = false }) => (
        <Link
          key={to}
          to={to}
          className="view"
          data-alarm={alarm}
          aria-current={to === address ? 'page' : to === at ? 'true' : undefined}
        >
          <span>
            {label}
            {more === undefined ? null : <span className="view-more">{more}</span>}
          </span>
          {count === '' ? null : (
            <>
              {' '}
              <span className="view-count">
                {count}
                {count === UNKNOWN_COUNT ? (
                  <span className="visually-hidden">, number not known</span>
                ) : null}
                {before ? (
                  <>
                    ?<span className="visually-hidden"> when last checked</span>
                  </>
                ) : null}
              </span>
            </>
          )}
        </Link>
      ))}
    </nav>
  );
}

/** Stays on top of the events, however long ago it happened. */
export function UnknownEffectLine({
  list,
  open,
  frozen,
}: {
  list: string;
  open: string | null;
  /** The page already says that Aegis does not answer. */
  frozen: boolean;
}) {
  const { effects, count } = useUnknownEffects();
  const { data } = effects;
  // It goes away once someone records what happened.
  const calls = data?.items ?? [];
  const [first] = calls;
  if (!first) {
    // No line would say that there is none, and nobody knows that.
    return count === UNKNOWN_COUNT && !frozen ? (
      <Unchecked partly={data?.has_more ?? false} />
    ) : null;
  }
  return (
    <Line
      first={first}
      count={calls.length}
      more={data?.has_more ?? false}
      list={list}
      shown={first.call_id === open}
      old={Boolean(effects.error)}
    />
  );
}

function Unchecked({ partly }: { partly: boolean }) {
  const announce = useAnnounce();
  useEffect(() => {
    announce('Unknown effects are not checked.');
  }, [announce]);
  return (
    <div className="pin">
      <Icon name="alert" />
      <p>
        <strong>Unknown effects are not checked.</strong>{' '}
        {partly
          ? 'Aegis examined only the oldest part of a long history and found none there.'
          : 'Aegis did not say whether a call has one. This page asks again by itself.'}
      </p>
    </div>
  );
}

function Line({
  first,
  count,
  more,
  list,
  shown,
  old,
}: {
  first: CallSummary;
  count: number;
  more: boolean;
  list: string;
  /** The call is open beside the list. The line stays, so that no row moves. */
  shown: boolean;
  /** The last question got no answer, and someone may have recorded the outcome. */
  old: boolean;
}) {
  const region = useLeavingFocus<HTMLDivElement>();
  const now = useServerNow();
  const verb = toolWords(first.tool)?.verb;
  return (
    <div className="pin" ref={region}>
      <OutcomeGlyph form="unknown" />
      {count === 1 ? (
        <>
          <p>
            <strong>Effect unknown. Do not retry.</strong> Did <Text>{first.agent}</Text>{' '}
            {verb ?? (
              <>
                run <Text>{first.tool}</Text> on
              </>
            )}{' '}
            <Text>{first.resource}</Text>?{' '}
            {old ? (
              <span className="pin-note">This may be old.</span>
            ) : (
              <span className="pin-note pin-age">
                {age(now - toMillis(first.dispatched_at ?? first.created_at))} without an answer.
              </span>
            )}
          </p>
          {shown ? (
            <p className="pin-shown">Shown on the right</p>
          ) : (
            <Link className="button" to={paths.call(first.call_id)} list={list}>
              <span>
                Open<span className="pin-more"> the call</span>
              </span>
            </Link>
          )}
        </>
      ) : (
        <>
          <p>
            <strong>
              {count}
              {more ? '+' : ''} calls have an unknown effect. Do not retry them.
            </strong>
            {old ? <span className="pin-note"> This may be old.</span> : null}
          </p>
          <Link className="button" to={paths.calls('unknown')}>
            <span>
              Show<span className="pin-more"> these calls</span>
            </span>
          </Link>
        </>
      )}
    </div>
  );
}
