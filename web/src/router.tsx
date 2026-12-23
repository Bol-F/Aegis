import { useLayoutEffect, useSyncExternalStore, type ComponentProps, type MouseEvent } from 'react';

export interface Location {
  path: string;
  search: string;
  /** Identifies one history entry. Scroll and focus are remembered under it. */
  key: string;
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
let arrivedByHistory = false;
let current: Location = { path: '/', search: '', key: 'start' };

function keyFromState(state: unknown): string {
  if (typeof state === 'object' && state !== null && 'key' in state) {
    const { key } = state;
    if (typeof key === 'string') return key;
  }
  return 'start';
}

function read(): Location {
  return {
    path: window.location.pathname,
    search: window.location.search,
    key: keyFromState(window.history.state),
  };
}

function remember(): void {
  const active = document.activeElement?.closest('[data-focus-key]');
  remembered.set(current.key, {
    scroll: window.scrollY,
    focus: active?.getAttribute('data-focus-key') ?? null,
  });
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
    publish(read());
  });
}

export function navigate(to: string, options: { replace?: boolean } = {}): void {
  remember();
  arrivedByHistory = false;
  // The start page only leads to the first page, so that one is still `start`.
  const kept = options.replace && (current.key !== 'start' || current.path === '/');
  const key = kept ? current.key : crypto.randomUUID();
  if (options.replace) window.history.replaceState({ key }, '', to);
  else {
    origins.set(key, current.path + current.search);
    window.history.pushState({ key }, '', to);
  }
  publish(read());
}

/** Clears remembered positions. Called when a session ends. */
export function forgetPositions(): void {
  remembered.clear();
  origins.clear();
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

/**
 * Restores scroll and focus after going back, and moves focus to the page title
 * after opening a new page. A changed filter keeps both where they are. `page`
 * names what is open, because one path can hold more than one page.
 */
export function usePagePosition({ key }: Location, page: string): void {
  useLayoutEffect(() => {
    if (key === 'start' && !arrivedByHistory) return;
    const saved = arrivedByHistory ? remembered.get(key) : undefined;
    window.scrollTo(0, saved?.scroll ?? 0);
    const pressed = saved?.focus
      ? document.querySelector<HTMLElement>(`[data-focus-key="${CSS.escape(saved.focus)}"]`)
      : null;
    const target = pressed ?? document.querySelector<HTMLElement>('h1');
    target?.focus({ preventScroll: true });
    // The key changes with every filter too.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [page]);
}

export function isPlainClick(event: MouseEvent): boolean {
  return event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey;
}

interface LinkProps extends Omit<ComponentProps<'a'>, 'href'> {
  to: string;
  /** Lets focus return to this link after going back. */
  focusKey?: string;
}

export function Link({ to, focusKey, onClick, ...rest }: LinkProps) {
  return (
    <a
      {...rest}
      href={to}
      data-focus-key={focusKey}
      onClick={(event) => {
        onClick?.(event);
        if (event.defaultPrevented || !isPlainClick(event)) return;
        event.preventDefault();
        navigate(to);
      }}
    />
  );
}

interface BackLinkProps {
  fallback: string;
  /** Names the destination, given the address it leads to. */
  label: (to: string) => string;
}

/** Goes back in history when it can, so filters and scroll return unchanged. */
export function BackLink({ fallback, label }: BackLinkProps) {
  const { key } = useLocation();
  const origin = origins.get(key);
  const to = origin ?? fallback;
  return (
    <a
      className="back-link"
      href={to}
      onClick={(event) => {
        if (!isPlainClick(event)) return;
        event.preventDefault();
        if (origin === undefined) navigate(fallback);
        else window.history.back();
      }}
    >
      {label(to)}
    </a>
  );
}
