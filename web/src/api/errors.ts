import { lookup } from '../lookup.ts';
import type { Problem } from './types.ts';

/**
 * `http` means the server answered and refused. `lost` means no answer arrived,
 * so a change may or may not have been made. `malformed` means the answer was
 * not the JSON the contract promises, which is just as uncertain.
 */
export type ApiFailure =
  | {
      kind: 'http';
      status: number;
      reason: string;
      requestId: string | null;
      problems: Problem[];
    }
  | { kind: 'lost'; cause: 'network' | 'timeout' }
  | { kind: 'malformed'; status: number; requestId: string | null };

export class ApiError extends Error {
  readonly failure: ApiFailure;

  constructor(failure: ApiFailure) {
    super(failure.kind === 'http' ? failure.reason : failure.kind);
    this.name = 'ApiError';
    this.failure = failure;
  }
}

export function isAbort(error: unknown): boolean {
  return error instanceof DOMException && error.name === 'AbortError';
}

/** True when a change may have been applied although no clear answer arrived. */
export function isUncertain(error: unknown): boolean {
  if (!(error instanceof ApiError)) return true;
  const { failure } = error;
  return failure.kind !== 'http' || failure.status >= 500;
}

/** Stands for the reason of an answer that Aegis did not write, such as one of a proxy. */
export function foreignReason(status: number): string {
  return `http_${String(status)}`;
}

/** True when Aegis itself answered, although not with what was asked for. */
export function wasAnswered(error: unknown): boolean {
  const status = statusOf(error);
  return status !== null && reasonOf(error) !== foreignReason(status);
}

/** True when nothing answered at all. */
export function isLost(error: unknown): boolean {
  return error instanceof ApiError && error.failure.kind === 'lost';
}

export function reasonOf(error: unknown): string | null {
  return error instanceof ApiError && error.failure.kind === 'http' ? error.failure.reason : null;
}

export function statusOf(error: unknown): number | null {
  return error instanceof ApiError && error.failure.kind === 'http' ? error.failure.status : null;
}

export function problemsOf(error: unknown): Problem[] {
  return error instanceof ApiError && error.failure.kind === 'http' ? error.failure.problems : [];
}

export interface ErrorText {
  title: string;
  detail: string;
  requestId: string | null;
}

const reasonText: Record<string, [title: string, detail: string]> = {
  unauthenticated: ['You are signed out', 'Sign in again to continue.'],
  forbidden: ['Your role does not allow this', 'Ask an operator if you need this access.'],
  not_found: ['Not found', 'It does not exist, or you may not see it.'],
  rate_limited: ['Too many attempts', 'Wait a minute, then try again.'],
  overloaded: ['Aegis is busy', 'It refused the request to protect itself. Try again shortly.'],
  invalid_request: ['Aegis could not read this request', 'Check the values and try again.'],
  invalid_origin: ['The request came from another origin', 'Open Aegis at its own address.'],
  csrf_required: [
    'This page is out of date',
    'Nothing was changed. Reload the page, then try again.',
  ],
  invalid_host: ['Aegis does not answer to this address', 'Open Aegis at its own address.'],
  storage_unavailable: [
    'Aegis cannot reach its database',
    'Nothing was changed. Try again shortly.',
  ],
  policy_unavailable: [
    'No usable policy is active',
    'Aegis refuses calls until an operator fixes this.',
  ],
  name_taken: ['That name is in use', 'Choose another agent name.'],
  unknown_owner: ['That person cannot own an agent', 'Choose someone who is active in Aegis.'],
  body_too_large: ['This is too large to send', 'Shorten it, then try again.'],
  stale: ['This record changed', 'Someone changed it after you opened it.'],
  not_unknown: ['This call is no longer unknown', 'Its outcome was recorded already.'],
  policy_invalid: ['Aegis rejected this policy', 'Fix the listed problems, then preview again.'],
  already_decided: ['This review was already decided', 'Your vote was not recorded.'],
  invalidated: ['This review is no longer valid', 'The policy, agent or destination changed.'],
  approval_expired: [
    'This review expired',
    'Your vote was not recorded. The agent must ask again.',
  ],
  owner_cannot_review: ['You own this agent', 'Someone else must review its requests.'],
  publisher_cannot_review: [
    'You published this policy',
    'Someone else must review requests that it holds.',
  ],
  operator_cannot_review: [
    'Operators cannot review',
    'A person who manages Aegis may not also approve requests.',
  ],
};

const statusText: Record<number, [title: string, detail: string]> = {
  404: ['Not found', 'It does not exist, or you may not see it.'],
  403: ['Your role does not allow this', 'Ask an operator if you need this access.'],
  412: ['This record changed', 'Someone changed it after you opened it.'],
  428: ['This page is out of date', 'Reload the record, then try again.'],
};

/** Turns any failure into plain text. Server codes never appear as sentences. */
export function describeError(error: unknown): ErrorText {
  if (!(error instanceof ApiError)) {
    return {
      title: 'Something went wrong in this page',
      detail: 'Reload the page. If it happens again, tell the person who runs Aegis.',
      requestId: null,
    };
  }
  const { failure } = error;
  if (failure.kind === 'lost') {
    return {
      title: 'Aegis did not answer',
      detail:
        failure.cause === 'timeout'
          ? 'The request took too long. Check that Aegis is running.'
          : 'Check that Aegis is running and that you can reach it.',
      requestId: null,
    };
  }
  if (failure.kind === 'malformed') {
    return {
      title: 'Aegis sent an answer this page cannot read',
      detail: 'The server and this page may be different versions. Reload the page.',
      requestId: failure.requestId,
    };
  }
  const known = lookup(reasonText, failure.reason) ?? statusText[failure.status];
  if (known) return { title: known[0], detail: known[1], requestId: failure.requestId };
  if (failure.status >= 500) {
    return {
      title: 'Aegis could not serve this',
      detail: `It answered with the code ${failure.reason}. Try again shortly.`,
      requestId: failure.requestId,
    };
  }
  return {
    title: 'Aegis refused this request',
    detail: `It answered with the code ${failure.reason}.`,
    requestId: failure.requestId,
  };
}
