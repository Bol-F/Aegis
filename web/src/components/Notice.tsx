import { use, type ReactNode, type Ref } from 'react';
import { describeError } from '../api/errors.ts';
import { useConnection, useNow } from '../connection.ts';
import { isLate, LATE } from '../late.ts';
import type { ResourceState } from '../resource.ts';
import { age, utcClock } from '../time.ts';
import { useAnnounceChange } from './Announcer.tsx';
import { Button } from './Button.tsx';
import { useLeavingFocus } from './focus.ts';
import { Icon } from './Icon.tsx';
import { OutcomeGlyph } from './Outcome.tsx';
import { PageStateContext } from './Page.tsx';
import { Code } from './Text.tsx';

interface NoticeProps {
  /** `alarm` belongs to an unknown effect alone. */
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
      {tone === 'alarm' ? (
        <OutcomeGlyph form="unknown" />
      ) : (
        <Icon name={tone === 'plain' ? 'info' : 'alert'} />
      )}
      {title ? <p className="notice-title">{title}</p> : null}
      {children ? <div className="notice-body">{children}</div> : null}
    </div>
  );
}

/**
 * A failure that Aegis can report again and again. The alert has only what a
 * person must hear, because each answer brings another request ID.
 */
function Failure({ error, children }: { error: unknown; children?: ReactNode }) {
  const text = describeError(error);
  return (
    <div className="notice" data-tone="bad">
      <Icon name="alert" />
      <div className="notice-said" role="alert">
        <p className="notice-title">{text.title}</p>
        <p>{text.detail}</p>
      </div>
      <div className="notice-body">
        <RequestId id={text.requestId} />
        {children}
      </div>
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
  return <Failure error={error} />;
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
  // The button goes away with the error once Aegis answers.
  const retry = useLeavingFocus<HTMLDivElement>();
  return (
    <div ref={retry}>
      <Failure error={error}>
        {onRetry ? (
          <Button tone={use(PageStateContext) ? 'primary' : 'plain'} onClick={onRetry}>
            {retryLabel}
          </Button>
        ) : null}
      </Failure>
    </div>
  );
}

/** The places of what is still on its way have its shape, so that little moves. */
export function Loading({ what, shape = 'rows' }: { what: string; shape?: 'rows' | 'cards' }) {
  return (
    <p className="loading" role="status" data-shape={shape}>
      Loading {what}
    </p>
  );
}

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
  const { data, error, loadedAt } = of;
  const cause = error ? describeError(error).title : isLate(of, now) ? LATE : null;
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
