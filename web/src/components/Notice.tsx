import type { ReactNode, Ref } from 'react';
import { describeError } from '../api/errors.ts';
import { useConnection, useNow } from '../connection.ts';
import { age, utcClock } from '../time.ts';
import { useAnnounceChange } from './Announcer.tsx';
import { Button } from './Button.tsx';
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
  return (
    <Notice tone="bad" title={text.title} role="alert">
      <p>{text.detail}</p>
      <RequestId id={text.requestId} />
      {onRetry ? <Button onClick={onRetry}>{retryLabel}</Button> : null}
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

/** Marks kept data as old. It never replaces that data. */
export function StaleNotice({ error, loadedAt }: { error: unknown; loadedAt: number | null }) {
  const now = useNow();
  const { clockOffset } = useConnection();
  const title = error ? `${describeError(error).title}. This page is not current.` : null;
  useAnnounceChange(title ?? 'This page is current again.');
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
