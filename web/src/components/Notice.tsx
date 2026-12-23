import type { ReactNode, Ref } from 'react';
import { describeError } from '../api/errors.ts';
import { RECENT_MS, useConnection, useNow } from '../connection.ts';
import type { ResourceState } from '../resource.ts';
import { age, utcClock } from '../time.ts';
import { useAnnounceChange } from './Announcer.tsx';
import { Button } from './Button.tsx';
import { useLeavingFocus } from './focus.ts';
import { Code } from './Text.tsx';

interface NoticeProps {
  tone?: 'plain' | 'warn' | 'bad' | 'alarm';
  title?: string;
  children?: ReactNode;
  /** `alert` for a failed action, `status` for a result. Omit for static text. */
  role?: 'alert' | 'status';
  ref?: Ref<HTMLDivElement>;
}

export function Notice({ tone = 'plain', title, children, role, ref }: NoticeProps) {
  return (
    <div className="notice" data-tone={tone} role={role} ref={ref} tabIndex={ref ? -1 : undefined}>
      {title ? <p className="notice-title">{title}</p> : null}
      {children ? <div className="notice-body">{children}</div> : null}
    </div>
  );
}

function RequestId({ id }: { id: string | null }) {
  if (id === null) return null;
  return (
    <p className="muted">
      Request ID <Code>{id}</Code>
    </p>
  );
}

/** A failure next to the action that caused it. */
export function ActionError({ error }: { error: unknown }) {
  const text = describeError(error);
  return (
    <Notice tone="bad" title={text.title} role="alert">
      <p>{text.detail}</p>
      <RequestId id={text.requestId} />
    </Notice>
  );
}

/** Replaces a whole screen that has nothing to show yet. */
export function LoadError({
  error,
  onRetry,
  retryLabel = 'Try again',
}: {
  error: unknown;
  onRetry?: () => void;
  retryLabel?: string;
}) {
  const text = describeError(error);
  // The button goes away with the error once Aegis answers.
  const retry = useLeavingFocus<HTMLDivElement>();
  return (
    <Notice tone="bad" title={text.title} role="alert">
      <p>{text.detail}</p>
      <RequestId id={text.requestId} />
      <div ref={retry}>{onRetry ? <Button onClick={onRetry}>{retryLabel}</Button> : null}</div>
    </Notice>
  );
}

export function Loading({ what }: { what: string }) {
  return (
    <p className="loading" role="status">
      Loading {what}
    </p>
  );
}

/** An answer that takes longer than this is worth a word. */
const SLOW_MS = 2000;

/**
 * Marks kept data as old. It never replaces that data. Render it always, because
 * it also says when the data is current again. Give it a key if `of` can change.
 */
export function StaleNotice({
  of,
  what = 'This page',
}: {
  of: ResourceState<unknown>;
  /** The part that is old, if the rest of the page is not. */
  what?: string;
}) {
  const now = useNow();
  const { clockOffset } = useConnection();
  const { data, error, askedAt, loadedAt } = of;
  const slow =
    askedAt !== null && now - askedAt > SLOW_MS && loadedAt !== null && now - loadedAt > RECENT_MS;
  const cause = error ? describeError(error).title : slow ? 'Aegis has not answered yet' : null;
  // Without data there is nothing to call old, and nothing to call current.
  const title = data === undefined || cause === null ? null : `${cause}. ${what} is not current.`;
  useAnnounceChange(title ?? `${what} is current again.`);
  if (title === null) return null;
  return (
    <Notice tone="warn" title={title}>
      {loadedAt === null ? null : (
        <p>
          It shows what Aegis sent at {utcClock(loadedAt + clockOffset)} UTC, {age(now - loadedAt)}{' '}
          ago.
        </p>
      )}
    </Notice>
  );
}
