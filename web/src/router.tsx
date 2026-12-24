import {
  useLayoutEffect,
  useRef,
  useSyncExternalStore,
  type ComponentProps,
  type MouseEvent,
} from 'react';
import { Icon } from './components/Icon.tsx';
import { backLabel } from './routes.ts';

export interface Location {
  path: string;
  search: string;
  /** Identifies one history entry. Scroll and focus are remembered under it. */
  key: string;
  /** The address of the list that this call was opened from, if it was one. */
  list: string | null;
}

interface Remembered {
  scroll: number;
  focus: string | null;
}

// Kept in memory only. Nothing about the evidence is written to browser storage.
const remembered = new Map<string, Remembered>();
/** The address each entry was opened from. */
const origins = new Map<string, string>();
const listeners = new Set<() => void>();
/** Who is signed in. The entries of a tab outlive its session. */
let person: string | null = null;
let arrivedByHistory = false;
let current: Location = { path: '/', search: '', key: 'start', list: null };

/** What this page stored with the entry. Anything else counts as nothing. */
function fromState(state: unknown): Pick<Location, 'key' | 'list'> {
  const { key, list, owner } = (typeof state === 'object' && state !== null ? state : {}) as Record<
    string,
    unknown
  >;
  // The filters of a list belong to the person who set them.
  const own = person !== null && owner === person;
  return {
    key: typeof key === 'string' ? key : 'start',
    list: own && typeof list === 'string' ? list : null,
  };
}

function read(): Location {
  return {
    path: window.location.pathname,
    search: window.location.search,
    ...fromState(window.history.state),
  };
}

function remember(): void {
  const active = document.activeElement?.closest('[data-focus-key]');
  remembered.set(current.key, {
    scroll: window.scrollY,
    focus: active?.getAttribute('data-focus-key') ?? null,
  });
}

/**
 * Where the row of a call stood before it opened beside its list or closed. The
 * rows above it change their height then, and it must not move from under the pointer.
 */
let held: number | null = null;

function hold(path: string): void {
  const link = document.querySelector(`.list-view a[data-focus-key][href="${CSS.escape(path)}"]`);
  held = link?.closest('tr')?.getBoundingClientRect().top ?? null;
}

function publish(next: Location): void {
  current = next;
  for (const listener of listeners) listener();
}

export function startRouter(): void {
  window.history.scrollRestoration = 'manual';
  current = read();
  window.addEventListener('popstate', () => {
    remember();
    arrivedByHistory = true;
    const next = read();
    hold(next.list === null ? current.path : next.path);
    publish(next);
  });
}

interface NavigateOptions {
  replace?: boolean;
  /** Set for a call that opens from this list, so that both can stay on the screen. */
  list?: string | null;
}

export function navigate(to: string, { replace = false, list = null }: NavigateOptions = {}): void {
  remember();
  arrivedByHistory = false;
  hold(to);
  // The next call of the same list takes the place of the first, so going back
  // closes it.
  const instead = replace || (list !== null && current.list === list);
  // The start page only leads to the first page, so that one is still `start`.
  const kept = instead && (current.key !== 'start' || current.path === '/');
  const key = kept ? current.key : crypto.randomUUID();
  const state = list === null ? { key } : { key, list, owner: person };
  if (instead) window.history.replaceState(state, '', to);
  else {
    origins.set(key, current.path + current.search);
    window.history.pushState(state, '', to);
  }
  publish(read());
}

/** Opens the lists that this person left in the history. Called when a session begins. */
export function recognize(personId: string): void {
  person = personId;
  publish(read());
}

/** Clears remembered positions and lists. Called when a session ends. */
export function forgetPositions(): void {
  remembered.clear();
  origins.clear();
  person = null;
  if (current.list === null) return;
  window.history.replaceState({ key: current.key }, '');
  publish(read());
}

export function useLocation(): Location {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => current,
  );
}

function withFocusKey(key: string | null): HTMLElement | null {
  return key === null
    ? null
    : document.querySelector<HTMLElement>(`[data-focus-key="${CSS.escape(key)}"]`);
}

/** Less than a third of the lowest row. */
const SMALL_MOVE = 12;

/** A row gets taller beside a call, so the one that matters can leave the window. */
function showRow(link: HTMLElement | null) {
  const top = link?.closest('tr')?.getBoundingClientRect().top;
  const moved = top === undefined || held === null ? 0 : top - held;
  held = null;
  // The pointer is still on a row that moved by a few pixels. That is not worth
  // a page whose first line is cut.
  const place = window.scrollY + moved;
  window.scrollTo(0, place > SMALL_MOVE ? place : 0);
  (link?.closest('tr') ?? link)?.scrollIntoView({ block: 'nearest' });
}

/** True after the element that had the focus went away. */
function focusLost(): boolean {
  return document.activeElement === null || document.activeElement === document.body;
}

/**
 * Restores scroll and focus after going back, and moves focus to the page title
 * after opening a new page. A changed filter keeps both where they are. `page`
 * names what is open, because one path can hold more than one page. `beside` is
 * the call that is open next to that page. The page does not move for it.
 */
export function usePagePosition(
  { key, path, search, list }: Location,
  page: string,
  beside: string | null,
): void {
  const last = useRef<{ address: string; page: string; beside: string | null } | null>(null);
  // Read while the page that goes away is still there.
  const focused = document.activeElement;
  useLayoutEffect(() => {
    const address = `${key} ${path}${search} ${list ?? ''}`;
    const before = last.current;
    last.current = { address, page, beside };
    const title = document.querySelector<HTMLElement>('h1');
    // The window got wider or narrower, and nobody went anywhere. The part that had
    // no room can take the focus with it.
    if (before?.address === address) {
      if (focused?.isConnected === false) title?.focus({ preventScroll: true });
      return;
    }
    if (key === 'start' && !arrivedByHistory) return;
    if (before?.page !== page) {
      const saved = arrivedByHistory ? remembered.get(key) : undefined;
      window.scrollTo(0, saved?.scroll ?? 0);
      (withFocusKey(saved?.focus ?? null) ?? title)?.focus({ preventScroll: true });
      if (beside === null) return;
    }
    if (beside === null) {
      // A filter closes the call too, and then the keyboard stays with the filter.
      const row = withFocusKey(before?.beside ?? null) ?? title;
      if (focusLost()) row?.focus({ preventScroll: true });
      if (arrivedByHistory) showRow(row);
      return;
    }
    showRow(withFocusKey(beside));
    // The buttons that lead from call to call stay, and so does the keyboard.
    if (document.activeElement?.closest('.call-bar')) return;
    document.querySelector<HTMLElement>('.call-view .page-heading')?.focus({ preventScroll: true });
    // A changed filter changes the address, and moves nothing.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page, beside]);
}

export function isPlainClick(event: MouseEvent): boolean {
  return event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey;
}

interface LinkProps extends Omit<ComponentProps<'a'>, 'href'> {
  to: string;
  /** Lets focus return to this link after going back. */
  focusKey?: string;
  /** The address of the list that the call at `to` stands in. */
  list?: string | undefined;
}

export function Link({ to, focusKey, list, onClick, ...rest }: LinkProps) {
  return (
    <a
      {...rest}
      href={to}
      data-focus-key={focusKey}
      onClick={(event) => {
        onClick?.(event);
        if (event.defaultPrevented || !isPlainClick(event)) return;
        event.preventDefault();
        navigate(to, list === undefined ? {} : { list });
      }}
    />
  );
}

/** Goes back in history when it can, so filters and scroll return unchanged. */
export function BackLink({
  fallback,
  closes = false,
}: {
  /** Where to go from a page that was opened directly. Without it there is no link then. */
  fallback?: string;
  closes?: boolean;
}) {
  const { key, path, list } = useLocation();
  // The list is always the entry before, also after the page was loaded again.
  const origin = list ?? origins.get(key);
  const to = origin ?? fallback;
  if (to === undefined) return null;
  const label = backLabel(to, path);
  return (
    <a
      className={closes ? 'button' : 'back-link'}
      data-tone={closes ? 'quiet' : undefined}
      data-label={closes ? 'hidden' : undefined}
      title={closes ? 'Close' : undefined}
      href={to}
      onClick={(event) => {
        if (!isPlainClick(event)) return;
        event.preventDefault();
        if (origin === undefined) navigate(to);
        else window.history.back();
      }}
    >
      <Icon name={closes ? 'close' : 'back'} />
      <span className={closes ? 'button-label' : undefined}>{label}</span>
    </a>
  );
}
