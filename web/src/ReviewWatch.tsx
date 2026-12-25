import { useEffect, useRef, type ReactNode } from 'react';
import type { Approval } from './api/types.ts';
import { useAnnounce } from './components/Announcer.tsx';
import { usePatience, useServerNow } from './connection.ts';
import { useResource, type LiveResource } from './resource.ts';
import { openCount, ReviewCountContext, UNKNOWN_COUNT } from './reviewCount.ts';
import { canOpen } from './routes.ts';
import { useApi, useMe } from './session.tsx';

const POLL_MS = 5000;

/** The open reviews. The queue, the overview and the navigation share one answer. */
export function useOpenReviews(pollMs = POLL_MS): LiveResource<Approval[]> {
  const api = useApi();
  return useResource(
    'approvals:open',
    (read) => api.approvals('open', read),
    () => pollMs,
  );
}

/** Tells every page how many reviews are open. Its timer never counts as a person. */
export function ReviewWatch({ children }: { children: ReactNode }) {
  const me = useMe();
  return canOpen('approvals', me) ? <Watch>{children}</Watch> : children;
}

function Watch({ children }: { children: ReactNode }) {
  const reviews = useOpenReviews();
  const now = useServerNow();
  const patient = usePatience();
  const count = reviews.error
    ? UNKNOWN_COUNT
    : reviews.data === undefined
      ? patient
        ? ''
        : UNKNOWN_COUNT
      : openCount(reviews.data, now);
  useNews(reviews.data, count);
  return <ReviewCountContext value={count}>{children}</ReviewCountContext>;
}

/** Says a new request to the people who can decide it, wherever they are. */
function useNews(reviews: Approval[] | undefined, count: string): void {
  const announce = useAnnounce();
  const reviewer = useMe().roles.includes('reviewer');
  const known = useRef<ReadonlySet<string> | null>(null);
  useEffect(() => {
    if (reviews === undefined) return;
    const before = known.current;
    const waiting = reviews.filter((each) => each.state === 'pending').map((each) => each.id);
    known.current = new Set(waiting);
    if (!reviewer || before === null || waiting.every((id) => before.has(id))) return;
    announce(`A new request waits for a review. ${count} open.`);
  }, [announce, count, reviewer, reviews]);
}
