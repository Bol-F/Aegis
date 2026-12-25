import { CHECK_MS, watchInput } from './activity.ts';
import { ManagementClient } from './api/client.ts';
import { reasonOf, statusOf } from './api/errors.ts';
import type { Me } from './api/types.ts';
import { connection, serverNow } from './connection.ts';
import { SessionCache } from './resource.ts';
import { takeReturnPath } from './returnPath.ts';
import { forgetPositions, navigate, recognize } from './router.tsx';
import { hasDrafts } from './screens/policies/drafts.ts';
import { toMillis } from './time.ts';

export type SignedOutNotice =
  | 'ended'
  /** Another tab asked, and nobody knows yet whether the server did it. */
  | 'signing-out-elsewhere'
  | 'elsewhere'
  | 'signing-out'
  | 'signed-out'
  | 'sign-out-unconfirmed'
  | null;

export type SessionState =
  | { phase: 'starting' }
  | { phase: 'unreachable'; error: unknown }
  | {
      phase: 'signed-out';
      notice: SignedOutNotice;
      /** The session took a policy draft with it, and nobody chose that. */
      draftLost: boolean;
    }
  | {
      phase: 'signed-in';
      me: Me;
      id: number;
      /** An earlier session in this tab ended and took a policy draft with it. */
      draftLost: boolean;
    };

/**
 * What tabs of one browser tell each other. They share the session cookie, so
 * a sign-in or sign-out in one tab changes all of them. `check` asks the others
 * to read who is signed in now. No message says who that is. A sign-out is told
 * twice, because a tab can open before the server has answered.
 */
type Message = 'check' | 'signing-out' | 'signed-out';

const CHANNEL = 'aegis-session';
/** A computer that slept notices the expiry this soon after it wakes. */
const EXPIRY_CHECK_MS = 30_000;

/** Owns the session of this tab, and everything that must go when it ends. */
export class SessionStore {
  readonly cache = new SessionCache();
  readonly api = new ManagementClient({
    onUnauthenticated: () => {
      this.#end('ended');
      this.#tell('check');
    },
    onAnswer: (serverTime) => {
      connection.answered(serverTime);
    },
    onSilence: () => {
      connection.silent();
    },
    onFault: () => {
      connection.failing();
    },
  });
  readonly #listeners = new Set<() => void>();
  #state: SessionState = { phase: 'starting' };
  #sessions = 0;
  #question: AbortController | null = null;
  #expiry: ReturnType<typeof setTimeout> | undefined;
  #draftLost = false;
  /** The session that another tab is ending. Its evidence must not come back. */
  #leaving: string | null = null;
  #channel: BroadcastChannel | null = null;

  subscribe = (listener: () => void): (() => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };

  snapshot = (): SessionState => this.#state;

  /** Follows the session until the returned function is called. */
  start = (): (() => void) => {
    this.#channel = new BroadcastChannel(CHANNEL);
    this.#channel.onmessage = (event: MessageEvent<unknown>) => {
      this.#hear(event.data);
    };
    window.addEventListener('focus', this.#recheck);
    window.addEventListener('pageshow', this.#restored);
    document.addEventListener('visibilitychange', this.#recheck);
    const stopInput = watchInput(this.#used);
    const check = setInterval(this.#check, CHECK_MS);
    this.#ask();
    return () => {
      stopInput();
      clearInterval(check);
      this.#channel?.close();
      this.#channel = null;
      window.removeEventListener('focus', this.#recheck);
      window.removeEventListener('pageshow', this.#restored);
      document.removeEventListener('visibilitychange', this.#recheck);
      this.#question?.abort();
      clearTimeout(this.#expiry);
    };
  };

  retry = (): void => {
    this.#set({ phase: 'starting' });
    this.#ask();
  };

  signIn = async (readerToken: string): Promise<void> => {
    this.#begin(await this.api.signIn(readerToken));
    this.#tell('check');
  };

  signOut = async (): Promise<void> => {
    // Clear every screen first. The data must go even if the request fails.
    this.#end('signing-out');
    this.#tell('signing-out');
    try {
      await this.#closeSession();
    } catch (error) {
      if (statusOf(error) !== 401) {
        // The client keeps its CSRF token, because trying again needs it.
        this.#end('sign-out-unconfirmed');
        return;
      }
    }
    this.api.forgetSession();
    this.#end('signed-out');
    this.#tell('signed-out');
  };

  async #closeSession(): Promise<void> {
    try {
      await this.api.signOut();
    } catch (error) {
      // Another tab signed in since. The browser now holds the cookie of that
      // session, so signing out here means that one, and it has its own token.
      if (reasonOf(error) !== 'csrf_required') throw error;
      await this.api.me();
      await this.api.signOut();
    }
  }

  #set(state: SessionState): void {
    this.#state = state;
    for (const listener of this.#listeners) listener();
  }

  #begin(me: Me): void {
    this.#question?.abort();
    this.#leaving = null;
    this.#sessions += 1;
    recognize(me.person_id);
    // Sign-in through the provider ends at the start page. Go on from there.
    const wanted = takeReturnPath();
    if (wanted !== null && window.location.pathname === '/') navigate(wanted, { replace: true });
    this.#set({ phase: 'signed-in', me, id: this.#sessions, draftLost: this.#draftLost });
    this.#draftLost = false;
    this.#watchExpiry(me);
  }

  // Everything that came from the session goes at once: cached records, drafts
  // and, because the tree is replaced, all component state.
  #end(notice: SignedOutNotice): void {
    this.#question?.abort();
    clearTimeout(this.#expiry);
    this.#forget();
    // The person who signs out knows what happens to a draft.
    if (notice === 'signing-out') this.#draftLost = false;
    this.#set({ phase: 'signed-out', notice, draftLost: this.#draftLost });
  }

  #forget(): void {
    this.#draftLost ||= hasDrafts(this.cache);
    this.cache.clear();
    forgetPositions();
  }

  /** Asks the server who is signed in. A newer question replaces this one. */
  #ask(background = false): void {
    this.#question?.abort();
    const question = new AbortController();
    this.#question = question;
    this.api.me({ signal: question.signal, background }).then(
      (me) => {
        if (!question.signal.aborted) this.#follow(me);
      },
      (error: unknown) => {
        if (!question.signal.aborted) this.#missed(error);
      },
    );
  }

  #follow(me: Me): void {
    const before = this.#state;
    if (before.phase === 'signed-out' && me.csrf_token === this.#leaving) {
      this.api.forgetSession();
      return;
    }
    if (before.phase === 'signed-in') {
      if (sameSession(before.me, me)) return;
      if (samePerson(before.me, me)) {
        // Signed in again elsewhere. What is on screen still belongs to them.
        this.#set({ ...before, me });
        this.#watchExpiry(me);
        return;
      }
      this.#forget();
    }
    this.#begin(me);
    // This page may have come back from the provider with a new session.
    if (before.phase === 'starting') this.#tell('check');
  }

  #missed(error: unknown): void {
    const { phase } = this.#state;
    if (statusOf(error) === 401) {
      this.api.forgetSession();
      if (phase === 'signed-in') this.#end('ended');
      else if (phase === 'starting') {
        this.#set({ phase: 'signed-out', notice: null, draftLost: false });
      }
    } else if (phase === 'starting') {
      this.#set({ phase: 'unreachable', error });
    }
  }

  // A poll notices that the session ended, but not that it belongs to someone
  // else by now or that a role is gone. Only this question tells.
  readonly #check = (): void => {
    if (this.#state.phase !== 'signed-in') return;
    if (!this.#watchExpiry(this.#state.me)) this.#ask(true);
  };

  // The server cannot see someone who reads or fills in a form, so tell it.
  // A page that polls does that with its next poll.
  readonly #used = (): void => {
    this.api.activity.use();
    if (this.api.activity.due) this.#check();
  };

  /** A person came back to the page. */
  readonly #recheck = (): void => {
    if (this.#state.phase !== 'signed-in' || document.visibilityState === 'hidden') return;
    if (!this.#watchExpiry(this.#state.me)) this.#ask();
  };

  readonly #restored = (event: PageTransitionEvent): void => {
    if (event.persisted) this.#recheck();
  };

  /** Ends the session when its time is over. Returns whether it did. */
  #watchExpiry(me: Me): boolean {
    clearTimeout(this.#expiry);
    const left = toMillis(me.session_expires_at) - serverNow();
    if (left <= 0) {
      this.api.forgetSession();
      this.#end('ended');
      return true;
    }
    if (left > 0) {
      this.#expiry = setTimeout(() => this.#watchExpiry(me), Math.min(left, EXPIRY_CHECK_MS));
    }
    return false;
  }

  #tell(message: Message): void {
    this.#channel?.postMessage(message);
  }

  #hear(message: unknown): void {
    const state = this.#state;
    const notice = state.phase === 'signed-out' ? state.notice : null;
    if (message === 'signing-out' || message === 'signed-out') {
      // An answer that is on its way may be from before the sign-out.
      if (state.phase === 'starting') this.#ask(true);
      if (state.phase === 'signed-in') this.#leaving = state.me.csrf_token;
      if (state.phase === 'signed-in' || notice === 'signing-out-elsewhere') {
        this.api.forgetSession();
        this.#end(message === 'signed-out' ? 'elsewhere' : 'signing-out-elsewhere');
      }
    }
    if (message !== 'check') return;
    // An unfinished sign-out must not turn back into an open session.
    if (notice !== 'signing-out' && notice !== 'sign-out-unconfirmed') this.#ask(true);
  }
}

function samePerson(a: Me, b: Me): boolean {
  return a.person_id === b.person_id && a.roles.join() === b.roles.join();
}

function sameSession(a: Me, b: Me): boolean {
  return (
    samePerson(a, b) && a.csrf_token === b.csrf_token && a.features.join() === b.features.join()
  );
}
