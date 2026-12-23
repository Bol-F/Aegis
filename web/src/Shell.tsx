import { useState, type ReactNode } from 'react';
import type { Me } from './api/types.ts';
import { Button } from './components/Button.tsx';
import { useFocusRescue } from './components/focus.ts';
import { Text } from './components/Text.tsx';
import { connectionState, useConnection, useNow } from './connection.ts';
import { Link } from './router.tsx';
import { UNKNOWN_COUNT, useReviewCount } from './reviewCount.ts';
import { navigationFor, paths, type NavItem } from './routes.ts';
import { useSession } from './session.tsx';
import { age, utcClock } from './time.ts';

interface ShellProps {
  me: Me;
  current: NavItem['route'] | null;
  children: ReactNode;
}

export function Shell({ me, current, children }: ShellProps) {
  return (
    <>
      <a
        className="skip-link"
        href="#main"
        onClick={(event) => {
          event.preventDefault();
          document.getElementById('main')?.focus();
        }}
      >
        Skip to content
      </a>
      <Masthead me={me} current={current} />
      <main id="main" tabIndex={-1}>
        {children}
      </main>
    </>
  );
}

function Masthead({ me, current }: { me: Me; current: ShellProps['current'] }) {
  const { signOut } = useSession();
  const [open, setOpen] = useState(false);
  const close = () => {
    setOpen(false);
  };
  const choose = () => {
    // The menu hides the link that was pressed. A new page moves the focus again.
    if (open) document.querySelector<HTMLElement>('h1')?.focus();
    close();
  };
  return (
    <header className="masthead" data-open={open}>
      <div className="masthead-name">
        <p className="brand">Aegis</p>
        <p className="tenant">
          <span className="visually-hidden">Tenant </span>
          <Text>{me.tenant}</Text>
        </p>
        {me.demo ? <p className="demo-label">Local demo · synthetic data</p> : null}
      </div>
      <OpenReviewsLink onClick={close} />
      <button
        type="button"
        className="menu-button"
        aria-expanded={open}
        aria-controls="menu"
        onClick={() => {
          setOpen(!open);
        }}
      >
        Menu
      </button>
      <ConnectionStatus />
      <div className="masthead-menu" id="menu">
        <nav aria-label="Main">
          {navigationFor(me).map((group) => (
            <ul key={group.label} aria-label={group.label}>
              {group.items.map((item) => (
                <li key={item.route}>
                  <Link
                    to={item.path}
                    aria-current={item.route === current ? 'page' : undefined}
                    onClick={choose}
                  >
                    {item.label}
                    {item.route === 'approvals' ? <ReviewCount /> : null}
                  </Link>
                </li>
              ))}
            </ul>
          ))}
        </nav>
        <div className="identity">
          <p>
            <Text>{me.display_name}</Text>, <span className="roles">{me.roles.join(', ')}</span>
          </p>
          <Button tone="quiet" onClick={() => void signOut()}>
            Sign out
          </Button>
        </div>
      </div>
    </header>
  );
}

/** On a small screen the navigation is closed, and a waiting request must not be. */
function OpenReviewsLink({ onClick }: { onClick: () => void }) {
  const count = useReviewCount();
  const rescue = useFocusRescue(count === '', () =>
    document.querySelector<HTMLElement>('.menu-button'),
  );
  if (count === '') return null;
  return (
    <Link to={paths.approvals()} className="open-reviews" onClick={onClick} {...rescue}>
      {count === UNKNOWN_COUNT ? (
        <>
          <span className="visually-hidden">Number not known, </span>? open reviews
        </>
      ) : (
        `${count} open ${count === '1' ? 'review' : 'reviews'}`
      )}
    </Link>
  );
}

/** How many requests wait for a person. Nothing is shown if none does. */
function ReviewCount() {
  const count = useReviewCount();
  if (count === '') return null;
  return (
    <>
      {' '}
      <span className="count">
        {count}
        <span className="visually-hidden">
          {count === UNKNOWN_COUNT ? ', number of open reviews not known' : ' open'}
        </span>
      </span>
    </>
  );
}

/** How old the last answer is, next to the current UTC time. */
function ConnectionStatus() {
  const now = useNow();
  const connection = useConnection();
  const { lastAnswerAt, clockOffset } = connection;
  const state = connectionState(connection, now);
  return (
    <div className="connection" data-state={state}>
      <span className="connection-state">
        {state === 'lost' ? 'No connection' : null}
        {state === 'fault' ? 'Aegis has a fault' : null}
        {state === 'connected' ? 'Connected' : null}
        {/* Without a recent answer only its age is a fact. */}
        {lastAnswerAt === null ? null : (
          <span className="connection-age">
            {state === 'quiet' ? 'Last answer' : null}
            {state === 'fault' ? ', last good answer' : null}
            {state === 'lost' || state === 'connected' ? ', last answer' : null}{' '}
            {age(now - lastAnswerAt)} ago
          </span>
        )}
      </span>
      <time className="time" dateTime={new Date(now + clockOffset).toISOString()}>
        {utcClock(now + clockOffset)} UTC
      </time>
    </div>
  );
}
