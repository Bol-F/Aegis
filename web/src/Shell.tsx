import { useEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import type { Me } from './api/types.ts';
import { Button } from './components/Button.tsx';
import { Icon } from './components/Icon.tsx';
import type { IconName } from './components/icons.ts';
import { Mark } from './components/Mark.tsx';
import { Text } from './components/Text.tsx';
import { connectionState, useConnection, useNow } from './connection.ts';
import { GO_TO_KEY, GoTo, useGoToKey } from './GoTo.tsx';
import { Link, useLocation } from './router.tsx';
import { UNKNOWN_COUNT, useReviewCount } from './reviewCount.ts';
import { navigationFor, type NavItem } from './routes.ts';
import { useSession } from './session.tsx';
import { age, utcClock } from './time.ts';
import { useUnknownEffects } from './UnknownWatch.tsx';

interface ShellProps {
  me: Me;
  current: NavItem['route'] | null;
  children: ReactNode;
}

/** A phone has room for this many pages beside its menu. */
const TABS = 3;

export function Shell({ me, current, children }: ShellProps) {
  const { key: entry } = useLocation();
  const [going, setGoing] = useState<{ from: HTMLElement | null; entry: string } | null>(null);
  // Going back in the history is an answer too.
  if (going !== null && going.entry !== entry) setGoing(null);
  const goTo = () => {
    const from = document.activeElement;
    setGoing({ from: from instanceof HTMLElement ? from : null, entry });
  };
  useGoToKey(goTo);
  return (
    <div className="shell">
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
      <header className="shell-head">
        <Navigation me={me} current={current} onGoTo={goTo} />
        <Status me={me} />
      </header>
      <main id="main" tabIndex={-1}>
        {children}
      </main>
      {going === null ? null : (
        <GoTo
          from={going.from}
          onClose={() => {
            setGoing(null);
          }}
        />
      )}
    </div>
  );
}

/** Beside the page, or below it on a phone. There the menu holds what has no tab. */
function Navigation({
  me,
  current,
  onGoTo,
}: {
  me: Me;
  current: ShellProps['current'];
  onGoTo: () => void;
}) {
  const { signOut } = useSession();
  const [open, setOpen] = useState(false);
  const rail = useRef<HTMLDivElement>(null);
  const menu = useRef<HTMLButtonElement>(null);
  const groups = navigationFor(me);
  const tabs = groups.flatMap((group) => group.items).slice(0, TABS);
  const choose = () => {
    // The menu hides the link that was pressed. A new page moves the focus again.
    if (open) document.querySelector<HTMLElement>('h1')?.focus();
    setOpen(false);
  };
  // A press on the page behind the menu only closes it.
  useEffect(() => {
    if (!open) return;
    const outside = (event: PointerEvent) => {
      if (event.target instanceof Node && !rail.current?.contains(event.target)) setOpen(false);
    };
    document.addEventListener('pointerdown', outside);
    return () => {
      document.removeEventListener('pointerdown', outside);
    };
  }, [open]);
  const leave = (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || !open) return;
    setOpen(false);
    menu.current?.focus();
  };
  return (
    <div
      className="rail"
      ref={rail}
      data-open={open}
      data-tabs={tabs.length}
      onKeyDown={leave}
      onBlur={(event) => {
        // The menu would cover what the keyboard went on to.
        const next = event.relatedTarget;
        if (next instanceof Node && !event.currentTarget.contains(next)) setOpen(false);
      }}
    >
      <p className="brand">
        <Mark />
        <span className="brand-name">Aegis</span>
      </p>
      <div className="rail-menu" id="menu">
        <button
          type="button"
          ref={menu}
          className="menu-button"
          aria-expanded={open}
          aria-controls="menu"
          onClick={() => {
            setOpen(!open);
          }}
        >
          <Icon name={open ? 'close' : 'menu'} />
          Menu
        </button>
        <button
          type="button"
          className="go-to"
          aria-haspopup="dialog"
          aria-keyshortcuts="Control+K Meta+K"
          onClick={onGoTo}
        >
          <Icon name="search" />
          Go to
          <kbd aria-hidden="true">{GO_TO_KEY}</kbd>
        </button>
        <nav aria-label="Main">
          {groups.map((group) => (
            <ul key={group.label} aria-label={group.label}>
              {group.items.map((item) => (
                <li key={item.route} data-tab={tabs.includes(item)}>
                  <NavLink item={item} current={item.route === current} onChoose={choose} />
                </li>
              ))}
            </ul>
          ))}
        </nav>
        <div className="account">
          <span className="avatar" aria-hidden="true">
            {initials(me.display_name)}
          </span>
          <p className="account-name">
            <Text>{me.display_name}</Text>
            <span className="visually-hidden">, </span>
            <span className="roles">{me.roles.join(', ')}</span>
          </p>
          <Button tone="quiet" icon="signOut" onClick={() => void signOut()}>
            Sign out
          </Button>
        </div>
      </div>
    </div>
  );
}

function NavLink({
  item,
  current,
  onChoose,
}: {
  item: NavItem;
  current: boolean;
  onChoose: () => void;
}) {
  const icon: IconName = current ? `${item.route}On` : item.route;
  return (
    <Link to={item.path} aria-current={current ? 'page' : undefined} onClick={onChoose}>
      <Icon name={icon} />
      {item.label}
      {item.route === 'approvals' ? <ReviewCount /> : null}
      {item.route === 'events' ? <UnknownEffectCount /> : null}
    </Link>
  );
}

/** The first letter of the first and of the last word. */
function initials(name: string): string {
  const letters = Array.from(name.matchAll(/(?<=^|[\s._-])[\p{L}\p{N}]/gu), ([letter]) => letter);
  return letters.slice(0, 1).concat(letters.slice(1).slice(-1)).join('');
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

/** How many calls have an unknown effect. It stays in view on every page. */
function UnknownEffectCount() {
  const { count, old } = useUnknownEffects();
  if (count === '') return null;
  const known = count !== UNKNOWN_COUNT;
  return (
    <>
      {' '}
      <span className="count" data-alarm={known}>
        {count}
        {old ? '?' : ''}
        {/* The rail has room for the word, and a number alone says too little. */}
        {known ? (
          <span className="count-word" aria-hidden="true">
            {' '}
            unknown
          </span>
        ) : null}
        <span className="visually-hidden">
          {known
            ? ` with an unknown effect${old ? ' when last checked' : ''}`
            : ', number of unknown effects not known'}
        </span>
      </span>
    </>
  );
}

/** Whose Aegis this is, how old the last answer is, and the time in UTC. */
function Status({ me }: { me: Me }) {
  const now = useNow();
  const connection = useConnection();
  const { lastAnswerAt, clockOffset } = connection;
  const state = connectionState(connection, now);
  const broken = state === 'lost' || state === 'fault';
  const answered = lastAnswerAt === null ? null : age(now - lastAnswerAt);
  return (
    <div className="status">
      <div className="connection" data-state={state}>
        <span className="connection-state">
          <Icon name={broken ? 'lost' : state === 'connected' ? 'connected' : 'quiet'} />
          {state === 'lost' ? 'No connection' : null}
          {state === 'fault' ? 'Aegis has a fault' : null}
          {state === 'connected' ? 'Connected' : null}
          {/* Without a recent answer only its age is a fact. */}
          {state === 'quiet' && answered !== null ? `Last answer ${answered} ago` : null}
        </span>
        {broken && answered !== null ? (
          <span>
            <span className="visually-hidden">, </span>
            {state === 'fault' ? 'last good answer' : 'last answer'} {answered} ago
          </span>
        ) : null}
        <time className="time" dateTime={new Date(now + clockOffset).toISOString()}>
          {utcClock(now + clockOffset)} UTC
        </time>
      </div>
      <p className="tenant">
        <span className="visually-hidden">Tenant </span>
        <Text>{me.tenant}</Text>
        {me.demo ? <span className="demo-label">, local demo, synthetic data</span> : null}
      </p>
    </div>
  );
}
