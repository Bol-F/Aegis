import { useEffect, useRef, useState } from 'react';
import { flushSync } from 'react-dom';
import type { Approval } from '../../api/types.ts';
import { Button } from '../../components/Button.tsx';
import { useListFocus } from '../../components/focus.ts';
import { Icon } from '../../components/Icon.tsx';
import type { IconName } from '../../components/icons.ts';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { OutcomeGlyph } from '../../components/Outcome.tsx';
import { Page, PageState, Section } from '../../components/Page.tsx';
import { Text } from '../../components/Text.tsx';
import { ClockTime, RowTime } from '../../components/Time.tsx';
import { useNow, useServerNow } from '../../connection.ts';
import { approvalStateText, cannotVoteText, outcomeLabel, toolWords } from '../../labels.ts';
import { isLate } from '../../late.ts';
import { useResource, type ResourceState } from '../../resource.ts';
import { isCut, OPEN_LIMIT } from '../../reviewCount.ts';
import { useOpenReviews } from '../../ReviewWatch.tsx';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { utcDay } from '../../time.ts';
import { useSteadyRows, type SteadyRow } from './steady.ts';
import { TimeLeft } from './TimeLeft.tsx';
import { resourceOf } from './vote.ts';

const POLL_MS = 3000;
const ENDED_POLL_MS = 10_000;
/** The server lists no more ended reviews than this, the newest requests first. */
const ENDED_LIMIT = 50;

interface Seen {
  open: Approval[] | undefined;
  /** No longer open, and maybe not in the last list of ended reviews. */
  left: Approval[];
  /** Browser time of the answer that showed it, or 0. */
  since: number;
}

/** The ended reviews, asked again at once when an open one is no longer listed. */
function useEndedReviews({ data: open, loadedAt }: ResourceState<Approval[]>) {
  const api = useApi();
  const ended = useResource(
    'approvals:decided',
    (read) => api.approvals('decided', read),
    () => ENDED_POLL_MS,
  );
  const [seen, setSeen] = useState<Seen>({ open, left: [], since: 0 });
  const answered = ended.loadedAt !== null && ended.loadedAt > seen.since;
  if (seen.open !== open) {
    const listed = new Set(open?.map((approval) => approval.id));
    const left = seen.open?.filter((approval) => !listed.has(approval.id)) ?? [];
    const waiting = answered ? [] : seen.left;
    setSeen({
      open,
      left: [...waiting, ...left],
      since: left.length > 0 ? (loadedAt ?? 0) : seen.since,
    });
  }

  const { reread } = ended;
  useEffect(() => {
    // A read that is already running may not have the end of the review yet.
    if (seen.since > 0) void reread({ background: true });
  }, [seen.since, reread]);

  return {
    ended,
    /** Used approvals that the list of ended reviews does not have yet. */
    leaving: answered ? [] : seen.left.filter((approval) => approval.state !== 'pending'),
  };
}

export function ApprovalsScreen() {
  const me = useMe();
  const open = useOpenReviews(POLL_MS);
  const { ended, leaving } = useEndedReviews(open);
  const waiting = open.data?.filter((approval) => approval.state === 'pending') ?? [];
  // An approval that the agent can still use is decided, but its call goes on.
  const usable = open.data?.filter((approval) => approval.state !== 'pending') ?? [];
  const listed = new Set([...(open.data ?? []), ...leaving].map((approval) => approval.id));
  const decided = [
    ...usable,
    ...leaving,
    ...(ended.data ?? []).filter((approval) => !listed.has(approval.id)),
  ];
  const reviewer = me.roles.includes('reviewer');

  return (
    <Page
      documentTitle="Reviews"
      heading="Reviews"
      note={
        <p>
          {reviewer
            ? 'Requests that wait for a person. The one that expires first is on top.'
            : 'Requests that wait for a reviewer. You can read them but not decide them.'}
        </p>
      }
    >
      <StaleNotice of={open} what="The list of open reviews" />
      {open.data ? (
        <ReviewLists
          waiting={waiting}
          cut={isCut(open.data)}
          decided={decided}
          ended={ended}
          onRetry={() => void ended.refresh()}
        />
      ) : open.error ? (
        <PageState>
          <LoadError error={open.error} onRetry={() => void open.refresh()} />
        </PageState>
      ) : (
        <PageState>
          <Loading what="reviews" />
        </PageState>
      )}
    </Page>
  );
}

function RequestLink({ approval }: { approval: Approval }) {
  const words = toolWords(approval.tool);
  return (
    <Link className="row-link" to={paths.approval(approval.id)} focusKey={approval.id}>
      <Text>{approval.agent}</Text> asks to {words ? words.verb : 'run'}{' '}
      {words ? null : (
        <>
          <Text>{approval.tool}</Text> on{' '}
        </>
      )}
      <Text>{resourceOf(approval)}</Text>
    </Link>
  );
}

interface ReviewListsProps {
  waiting: Approval[];
  /** The server may have more open reviews than it lists. */
  cut: boolean;
  decided: Approval[];
  ended: ResourceState<Approval[]>;
  onRetry: () => void;
}

/**
 * The queue and what became of earlier requests. An empty page looks different, but
 * it is the same elements. Otherwise a row in use would go away without a word.
 */
function ReviewLists({ waiting, cut, decided, ended, onRetry }: ReviewListsProps) {
  const { rows, fresh, use, release } = useSteadyRows(waiting);
  const place = useListFocus();
  const reviewer = useMe().roles.includes('reviewer');
  const queue = useRef<HTMLDivElement>(null);
  const late = isLate(ended, useNow());
  const unread = Boolean(ended.error) && !ended.data;
  const empty = rows.length === 0 && fresh.length === 0;
  const calm = empty && decided.length === 0 && !ended.error && !late;

  function show() {
    const first = fresh[0]?.id;
    // The button goes away, so focus moves on to what it showed.
    flushSync(release);
    queue.current
      ?.querySelector<HTMLElement>(`[data-focus-key="${CSS.escape(first ?? '')}"]`)
      ?.focus();
  }

  return (
    <div className={calm ? 'page-state' : 'queue-view'}>
      <div className="sides">
        <div className="open-queue" ref={queue} {...place}>
          {empty ? (
            <NothingWaits cut={cut} />
          ) : (
            <>
              <div className="queue-bar">
                <p>
                  {cut
                    ? `At least ${String(waiting.length)} open. Aegis lists the ones that expire first.`
                    : `${String(waiting.length)} open`}
                </p>
                {fresh.length > 0 ? (
                  <Button tone="primary" onClick={show}>
                    Show {fresh.length} new {fresh.length === 1 ? 'request' : 'requests'}
                  </Button>
                ) : null}
              </div>
              <div
                onPointerMove={use}
                onPointerDown={use}
                onTouchMove={use}
                onFocus={use}
                onKeyDown={use}
              >
                <OpenTable rows={rows} reviewer={reviewer} />
              </div>
            </>
          )}
        </div>
        <StaleNotice of={ended} what="The list of ended reviews" />
        {decided.length > 0 || unread ? (
          <Section title="Decided and ended reviews">
            {unread ? <LoadError error={ended.error} onRetry={onRetry} /> : null}
            {decided.length > 0 ? <DecidedTable approvals={decided} /> : null}
            {(ended.data?.length ?? 0) >= ENDED_LIMIT ? (
              <p className="muted">
                Aegis lists the {ENDED_LIMIT} newest ended reviews here. There may be older ones.
              </p>
            ) : null}
          </Section>
        ) : null}
      </div>
    </div>
  );
}

/** The queue is empty, or what the server lists of it is decided. */
function NothingWaits({ cut }: { cut: boolean }) {
  return cut ? (
    <Notice title="None of the listed requests waits for a decision">
      <p>
        Aegis lists the {OPEN_LIMIT} reviews that expire first. All of them are decided, and others
        may wait behind them.
      </p>
    </Notice>
  ) : (
    <Notice title="Nothing is waiting for a decision">
      <p>New requests appear here on their own. Each one stays open for a few minutes.</p>
    </Notice>
  );
}

function OpenTable({ rows, reviewer }: { rows: SteadyRow[]; reviewer: boolean }) {
  return (
    <table className="grid feed queue" role="table">
      <caption className="visually-hidden">Open reviews, soonest expiry first</caption>
      <thead role="rowgroup">
        <tr role="row">
          <Column name="cell-left">Time left</Column>
          <Column name="cell-request">Request</Column>
          <Column name="cell-owner">Owner</Column>
          <Column name="cell-expiry">Expires, UTC</Column>
          <Column name="cell-target cell-outcome">Destination</Column>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {rows.map(({ approval, ended }) => (
          <tr key={approval.id} role="row" data-kind="call" data-ended={ended ? true : undefined}>
            <td role="cell" className="cell-left">
              {ended ? 'No longer open' : <TimeLeft expiresAt={approval.expires_at} />}
            </td>
            <td role="cell" className="cell-request">
              <RequestLink approval={approval} />
              {reviewer && !approval.can_vote ? (
                <p className="queue-note">{cannotVoteText(approval.cannot_vote_reason)}</p>
              ) : null}
            </td>
            <td role="cell" className="cell-owner">
              <span className="narrow-only">owned by </span>
              <Text>{approval.owner}</Text>
            </td>
            <td role="cell" className="cell-expiry">
              <div className="journey">
                <span>
                  <span className="narrow-only">until </span>
                  <ClockTime value={approval.expires_at} />
                  <span className="narrow-only"> UTC</span>
                </span>
                {/* How it ended stands in the list below, not here. */}
                {ended ? null : <span className="way" data-track="held" />}
              </div>
            </td>
            <td role="cell" className="cell-target cell-outcome">
              <div className="journey">
                <span>
                  <span className="narrow-only">at </span>
                  <Text>{approval.target_label}</Text>
                </span>
              </div>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function Column({ name, children }: { name: string; children: string }) {
  return (
    <th role="columnheader" scope="col" className={name}>
      {children}
    </th>
  );
}

const endIcons: Record<string, IconName> = {
  approved: 'approved',
  consumed: 'approved',
  rejected: 'rejected',
  expired: 'expired',
  invalidated: 'invalidated',
};

/** How the review ended. What the target got stands on the other side of the wall. */
function ReviewEnd({ approval }: { approval: Approval }) {
  const { state } = approval;
  return (
    <span className="review-end" data-form={state}>
      <Icon name={endIcons[state] ?? 'other'} />
      <span>{state === 'consumed' ? 'Approval used' : approvalStateText(approval)}</span>
    </span>
  );
}

/** Without an approval nothing was sent, so there is no outcome to repeat. */
function CallOutcome({ approval }: { approval: Approval }) {
  const { form, track, full } = outcomeLabel(approval.call_state, approval.call_reason);
  const sent = track === 'reached' || track === 'unconfirmed';
  // Aegis ended this one after the approval, which the review alone does not say.
  const lost = track === 'stopped' && approval.call_state === 'failed';
  return (
    <div className="journey" data-track={track} data-form={form}>
      {sent ? <OutcomeGlyph form={form} /> : null}
      <span className="journey-words">
        <span className="journey-end" data-form={form}>
          {sent || lost ? full : track === 'held' ? 'Nothing sent yet' : 'Nothing sent'}
        </span>
      </span>
    </div>
  );
}

function DecidedTable({ approvals }: { approvals: Approval[] }) {
  // A row moves when an approval is used, and leaves when newer ones push it out.
  const place = useListFocus();
  const today = utcDay(useServerNow());
  return (
    <div className="focus-region" {...place}>
      <table className="grid feed queue decided" role="table">
        <caption className="visually-hidden">
          Decided and ended reviews. Approvals that the agent can still use come first, then the
          newest requests.
        </caption>
        <thead role="rowgroup">
          <tr role="row">
            <Column name="cell-left">Review</Column>
            <Column name="cell-request">Request</Column>
            <Column name="cell-owner">Decided by</Column>
            <Column name="cell-expiry">Decided, UTC</Column>
            <Column name="cell-target cell-outcome">Call outcome</Column>
          </tr>
        </thead>
        <tbody role="rowgroup">
          {approvals.map((approval) => {
            const { form, track } = outcomeLabel(approval.call_state, approval.call_reason);
            return (
              <tr
                key={approval.id}
                role="row"
                data-kind="call"
                data-state={form === 'unknown' ? 'unknown' : undefined}
              >
                <td role="cell" className="cell-left">
                  <ReviewEnd approval={approval} />
                </td>
                <td role="cell" className="cell-request">
                  <RequestLink approval={approval} />
                </td>
                <td role="cell" className="cell-owner">
                  {approval.reviewer === null ? (
                    <span className="muted">No one</span>
                  ) : (
                    <>
                      <span className="narrow-only">by </span>
                      <Text>{approval.reviewer}</Text>
                    </>
                  )}
                </td>
                <td role="cell" className="cell-expiry">
                  <div className="journey">
                    {approval.voted_at === null ? (
                      <span className="note">Not decided</span>
                    ) : (
                      <RowTime value={approval.voted_at} today={today} />
                    )}
                    <span className="way" data-track={track} data-form={form} />
                  </div>
                </td>
                <td role="cell" className="cell-target cell-outcome">
                  <CallOutcome approval={approval} />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
