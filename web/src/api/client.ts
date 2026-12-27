import { Activity } from '../activity.ts';
import { ApiError, foreignReason, wasAnswered, type ApiFailure } from './errors.ts';
import type {
  Agent,
  AgentStatus,
  Approval,
  CallDetail,
  CallPage,
  CallQuery,
  EventPage,
  EventQuery,
  Health,
  Integration,
  IssuedCredential,
  Me,
  Person,
  Policy,
  PolicyDryRun,
  PolicyList,
  PolicyPreview,
  Problem,
  ReconcileEffect,
  SessionInfo,
  Vote,
  VoteReason,
} from './types.ts';

const READ_TIMEOUT_MS = 10_000;
const WRITE_TIMEOUT_MS = 15_000;

type Method = 'GET' | 'POST' | 'PATCH' | 'DELETE';

/** How to read something. A loader passes this on unchanged. */
export interface ReadOptions {
  signal?: AbortSignal | undefined;
  /** A timer caused this read, not a person. */
  background?: boolean | undefined;
  /** A new part of the page needs this. A person may have opened it, or a timer. */
  opening?: boolean | undefined;
}

interface RequestOptions extends ReadOptions {
  method?: Method;
  body?: unknown;
  /** A body that is JSON already. */
  text?: string;
  ifMatch?: string;
  /** Sign-in and the first session check handle their own 401. */
  ownsUnauthenticated?: boolean;
  /** The browser finishes the request even if the page is closed. */
  keepalive?: boolean;
}

export interface ClientHooks {
  /** The session is gone. Drop everything that came from it. */
  onUnauthenticated: () => void;
  /** The server answered. `serverTime` comes from the Date header. */
  onAnswer: (serverTime: number | null) => void;
  /** No usable answer arrived. */
  onSilence: () => void;
  /** Aegis itself said that it cannot serve this. */
  onFault: () => void;
}

/**
 * The only code in this project that talks to the network. It holds the CSRF
 * token in memory and never stores or logs it.
 */
export class ManagementClient {
  readonly activity = new Activity();
  readonly #fetch: typeof fetch;
  readonly #hooks: ClientHooks;
  #csrfToken: string | null = null;

  constructor(hooks: ClientHooks, fetcher: typeof fetch = (...args) => globalThis.fetch(...args)) {
    this.#hooks = hooks;
    this.#fetch = fetcher;
  }

  /** Without the token no change can be sent, whatever the screen still holds. */
  forgetSession(): void {
    this.#csrfToken = null;
  }

  // Session

  sessionInfo(read?: ReadOptions): Promise<SessionInfo> {
    return this.#json('/api/v1/session', { ...read, ownsUnauthenticated: true });
  }

  async me(read?: ReadOptions): Promise<Me> {
    const me = await this.#json<Me>('/api/v1/me', { ...read, ownsUnauthenticated: true });
    this.#csrfToken = me.csrf_token;
    return me;
  }

  async signIn(readerToken: string): Promise<Me> {
    const me = await this.#json<Me>('/api/v1/session', {
      method: 'POST',
      body: { reader_token: readerToken },
      ownsUnauthenticated: true,
    });
    this.#csrfToken = me.csrf_token;
    return me;
  }

  async signOut(): Promise<void> {
    // Leaving the page at this moment must not leave the session open.
    await this.#send('/api/v1/session', {
      method: 'DELETE',
      ownsUnauthenticated: true,
      keepalive: true,
    });
  }

  // Evidence

  events(query: EventQuery, read?: ReadOptions): Promise<EventPage> {
    return this.#read(`/api/v1/events${queryOf(query)}`, read);
  }

  /** The calls that are in one state now. The feed only says what happened. */
  calls(query: CallQuery, read?: ReadOptions): Promise<CallPage> {
    return this.#read(`/api/v1/calls${queryOf(query)}`, read);
  }

  call(callId: string, read?: ReadOptions): Promise<CallDetail> {
    return this.#read(`/api/v1/calls/${encodeURIComponent(callId)}`, read);
  }

  reconcile(callId: string, effect: ReconcileEffect, receiptRef: string): Promise<CallDetail> {
    return this.#json(`/api/v1/calls/${encodeURIComponent(callId)}/reconcile`, {
      method: 'POST',
      body: { effect, receipt_ref: receiptRef },
    });
  }

  health(read?: ReadOptions): Promise<Health> {
    return this.#read('/api/v1/health', read);
  }

  // Configuration

  agents(read?: ReadOptions): Promise<Agent[]> {
    return this.#items('/api/v1/agents', read);
  }

  agent(agentId: string, read?: ReadOptions): Promise<Agent> {
    return this.#read(`/api/v1/agents/${encodeURIComponent(agentId)}`, read);
  }

  createAgent(
    name: string,
    ownerId: string,
    ttlHours: number,
    renewableDays: number,
  ): Promise<IssuedCredential> {
    return this.#json('/api/v1/agents', {
      method: 'POST',
      body: { name, owner_id: ownerId, ttl_hours: ttlHours, renewable_days: renewableDays },
    });
  }

  updateAgent(
    agentId: string,
    etag: string,
    change: { status?: AgentStatus; owner_id?: string },
  ): Promise<Agent> {
    return this.#json(`/api/v1/agents/${encodeURIComponent(agentId)}`, {
      method: 'PATCH',
      body: change,
      ifMatch: etag,
    });
  }

  rotateAgent(
    agentId: string,
    etag: string,
    ttlHours: number,
    renewableDays: number,
  ): Promise<IssuedCredential> {
    return this.#json(`/api/v1/agents/${encodeURIComponent(agentId)}/rotate`, {
      method: 'POST',
      body: { ttl_hours: ttlHours, renewable_days: renewableDays },
      ifMatch: etag,
    });
  }

  people(read?: ReadOptions): Promise<Person[]> {
    return this.#items('/api/v1/people', read);
  }

  integrations(read?: ReadOptions): Promise<Integration[]> {
    return this.#items('/api/v1/integrations', read);
  }

  policies(read?: ReadOptions): Promise<PolicyList> {
    return this.#read('/api/v1/policies', read);
  }

  activePolicy(read?: ReadOptions): Promise<Policy> {
    return this.#read('/api/v1/policies/active', read);
  }

  policy(revision: string, read?: ReadOptions): Promise<Policy> {
    return this.#read(`/api/v1/policies/${encodeURIComponent(revision)}`, read);
  }

  // A policy is sent as the text that the person sees. Reading and writing it
  // again would drop a name that occurs twice, which the server refuses.

  previewPolicy(document: string): Promise<PolicyPreview> {
    return this.#json('/api/v1/policies/preview', {
      method: 'POST',
      text: enclose(document),
    });
  }

  dryRunPolicy(document: string): Promise<PolicyDryRun> {
    return this.#json('/api/v1/policies/dry-run', {
      method: 'POST',
      text: enclose(document),
    });
  }

  publishPolicy(document: string, activeEtag: string): Promise<Policy> {
    return this.#json('/api/v1/policies', {
      method: 'POST',
      text: enclose(document),
      ifMatch: activeEtag,
    });
  }

  // Reviews

  approvals(state: 'open' | 'decided', read?: ReadOptions): Promise<Approval[]> {
    return this.#items(`/api/v1/approvals?state=${state}`, read);
  }

  approval(approvalId: string, read?: ReadOptions): Promise<Approval> {
    return this.#read(`/api/v1/approvals/${encodeURIComponent(approvalId)}`, read);
  }

  vote(approvalId: string, etag: string, vote: Vote, reason: VoteReason): Promise<Approval> {
    return this.#json(`/api/v1/approvals/${encodeURIComponent(approvalId)}/vote`, {
      method: 'POST',
      body: { vote, reason },
      ifMatch: etag,
    });
  }

  // Transport

  #read<T>(path: string, read: ReadOptions = {}): Promise<T> {
    if (read.background) this.activity.poll();
    if (read.opening) return this.#json(path, { ...read, background: !this.activity.recent });
    return this.#json(path, read);
  }

  async #items<T>(path: string, read: ReadOptions | undefined): Promise<T[]> {
    const page = await this.#read<{ items: T[] }>(path, read);
    return page.items;
  }

  async #json<T>(path: string, options: RequestOptions): Promise<T> {
    const response = await this.#send(path, options);
    const value = await readJson(response);
    if (options.signal?.aborted) throw new DOMException('Superseded', 'AbortError');
    if (typeof value !== 'object' || value === null || Array.isArray(value)) {
      this.#hooks.onSilence();
      throw new ApiError({
        kind: 'malformed',
        status: response.status,
        requestId: requestIdOf(response),
      });
    }
    return value as T;
  }

  async #send(path: string, options: RequestOptions): Promise<Response> {
    const method = options.method ?? 'GET';
    const headers = new Headers({ Accept: 'application/json' });
    const body = options.text ?? (options.body === undefined ? null : JSON.stringify(options.body));
    if (body !== null) headers.set('Content-Type', 'application/json');
    if (method !== 'GET' && this.#csrfToken) headers.set('X-CSRF-Token', this.#csrfToken);
    if (options.ifMatch !== undefined) headers.set('If-Match', quoteEtag(options.ifMatch));
    // Without this header the server takes the request as a sign of a person.
    if (!this.activity.count(options.background === true)) headers.set('Aegis-Background', '1');

    const timeout = AbortSignal.timeout(method === 'GET' ? READ_TIMEOUT_MS : WRITE_TIMEOUT_MS);
    const init: RequestInit = {
      method,
      headers,
      credentials: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
      signal: options.signal ? AbortSignal.any([options.signal, timeout]) : timeout,
    };
    if (options.keepalive) init.keepalive = true;
    if (body !== null) init.body = body;

    const sentWith = this.#csrfToken;
    let response: Response;
    try {
      response = await this.#fetch(path, init);
    } catch (error) {
      if (options.signal?.aborted) throw new DOMException('Superseded', 'AbortError');
      this.#hooks.onSilence();
      const timedOut = error instanceof DOMException && error.name === 'TimeoutError';
      throw new ApiError({ kind: 'lost', cause: timedOut ? 'timeout' : 'network' });
    }

    if (response.ok) {
      this.#hooks.onAnswer(serverTimeOf(response));
      return response;
    }

    const failure = new ApiError(await readFailure(response));
    if (response.status < 500) this.#hooks.onAnswer(serverTimeOf(response));
    else if (wasAnswered(failure)) this.#hooks.onFault();
    else this.#hooks.onSilence();
    // A late refusal of an earlier session says nothing about the current one.
    const current = sentWith === this.#csrfToken;
    if (response.status === 401 && current && !options.ownsUnauthenticated) {
      this.#csrfToken = null;
      this.#hooks.onUnauthenticated();
    }
    throw failure;
  }
}

function queryOf(query: EventQuery | CallQuery): string {
  const params = new URLSearchParams();
  for (const [name, value] of Object.entries(query) as [string, string | number | undefined][]) {
    if (value !== undefined && value !== '') params.set(name, String(value));
  }
  return params.size > 0 ? `?${params.toString()}` : '';
}

/** Only for text that is one JSON value, so that it cannot add a field beside it. */
function enclose(document: string): string {
  JSON.parse(document);
  return `{"document":${document}}`;
}

/** The contract sends the etag field bare and wants it in quotes. */
export function quoteEtag(etag: string): string {
  return etag.startsWith('"') ? etag : `"${etag}"`;
}

function requestIdOf(response: Response): string | null {
  return response.headers.get('Aegis-Request-ID');
}

function serverTimeOf(response: Response): number | null {
  const date = response.headers.get('Date');
  if (!date) return null;
  const time = Date.parse(date);
  return Number.isNaN(time) ? null : time;
}

async function readJson(response: Response): Promise<unknown> {
  try {
    return (await response.json()) as unknown;
  } catch {
    return null;
  }
}

async function readFailure(response: Response): Promise<ApiFailure> {
  const body = await readJson(response);
  const record = typeof body === 'object' && body !== null ? (body as Record<string, unknown>) : {};
  const reason = record['reason'];
  const problems = record['problems'];
  return {
    kind: 'http',
    status: response.status,
    reason: typeof reason === 'string' ? reason : foreignReason(response.status),
    requestId: requestIdOf(response),
    problems: Array.isArray(problems) ? problems.filter(isProblem) : [],
  };
}

function isProblem(value: unknown): value is Problem {
  if (typeof value !== 'object' || value === null) return false;
  const record = value as Record<string, unknown>;
  return typeof record['path'] === 'string' && typeof record['code'] === 'string';
}
