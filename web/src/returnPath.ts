import { isCallState } from './labels.ts';
import { matchRoute, pageOf, paths } from './routes.ts';
import { readFilters, writeFilters } from './screens/events/filters.ts';

// Sign-in through a provider leaves this page, so memory cannot hold where the
// person was. This is the only module that may use browser storage. It keeps
// one address of this app until the person is back.

const KEY = 'aegis-return-path';
/** What the server accepts as the name of an agent or a tool. */
const LABEL = /^[a-z][a-z0-9._-]{1,62}$/;

/**
 * Reduces an address to what may be stored: a page of this app, the filters
 * that the feed knows, the state of the call list and the mode of the policy editor. Returns null for
 * anything else. A name that no agent can have is free text, so it is left out.
 */
function keepable(address: string): string | null {
  const start = address.indexOf('?');
  const path = start === -1 ? address : address.slice(0, start);
  const search = start === -1 ? '' : address.slice(start);
  const route = matchRoute(path);
  if (route === null) return null;
  if (route.name === 'events') {
    const filters = readFilters(search);
    const label = (name: string) => (LABEL.test(name) ? name : '');
    return (
      path + writeFilters({ ...filters, agent: label(filters.agent), tool: label(filters.tool) })
    );
  }
  if (route.name === 'calls') {
    const state = new URLSearchParams(search).get('state');
    return isCallState(state) ? paths.calls(state) : path;
  }
  return pageOf(path, search);
}

/** Call this right before leaving for the provider. */
export function rememberReturnPath(address: string): void {
  const kept = keepable(address);
  // After a failed attempt the address is the start page. Keep the first one.
  if (kept === null) return;
  try {
    window.sessionStorage.setItem(KEY, kept);
  } catch {
    // Without storage the person lands on the start page.
  }
}

/** Gives the address back once, and only if it is a page of this app. */
export function takeReturnPath(): string | null {
  try {
    const kept = window.sessionStorage.getItem(KEY);
    window.sessionStorage.removeItem(KEY);
    return kept === null ? null : keepable(kept);
  } catch {
    return null;
  }
}
