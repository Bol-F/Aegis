import { Fragment, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { flushSync } from 'react-dom';
import type { Approval, Me } from '../../api/types.ts';
import { Button } from '../../components/Button.tsx';
import { useLeavingFocus, useListFocus } from '../../components/focus.ts';
import { Icon } from '../../components/Icon.tsx';
import type { IconName } from '../../components/icons.ts';
import { AskedTo } from '../../components/Journey.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { OutcomeGlyph } from '../../components/Outcome.tsx';
import { Page, PageState, Section } from '../../components/Page.tsx';
import { Text } from '../../components/Text.tsx';
import { ClockTime, RowTime } from '../../components/Time.tsx';
import { TimeLeft } from '../../components/TimeLeft.tsx';
import { useNow, useServerNow } from '../../connection.ts';
import { approvalStateText, cannotVoteText, outcomeLabel, toolWords } from '../../labels.ts';
import { isLate } from '../../late.ts';
import { useResource, type ResourceState } from '../../resource.ts';
import { isCut, OPEN_LIMIT } from '../../reviewCount.ts';
import { useOpenReviews } from '../../ReviewWatch.tsx';
import { Link } from '../../router.tsx';
import { canOpen, paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { utcDay } from '../../time.ts';
import { useSteadyRows, type SteadyRow } from './steady.ts';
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
  const lost = decided.filter(
    ({ call_state: state, call_reason: reason }) => outcomeLabel(state, reason).form === 'unknown',
  );
  const unknown =
    lost.length > 0 ? (
      <ApprovedAndUnknown approvals={lost} listed={open.data !== undefined} />
    ) : null;

  return (
    <Page
      documentTitle="Reviews"
      heading="Reviews"
      note={
        <>
          <p>
            {reviewer
              ? 'Requests that wait for a person. The one that expires first is on top.'
              : 'Requests that wait for a reviewer. You can read them but not decide them.'}
          </p>
          {lost.length > 0 ? <UnknownBelow approvals={lost} /> : null}
        </>
      }
    >
      <StaleNotice of={open} what="The list of open reviews" />
      {open.data ? null : unknown}
      {open.data ? (
        <ReviewLists
          waiting={waiting}
          cut={isCut(open.data)}
          decided={decided}
          ended={ended}
          unknown={unknown}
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

/** Close INC-2051, and who asked for it. What differs from row to row comes first. */
function Request({ approval }: { approval: Approval }) {
  return (
    <>
      <span className="queue-change">
        <AskedTo tool={approval.tool} resource={approval.resource} />
      </span>
      <span className="visually-hidden">asked by</span>{' '}
      <span className="queue-agent">
        <Text>{approval.agent}</Text>
      </span>
    </>
  );
}

/** Where the call is told, or its review for someone who may not see calls. */
function placeOf(approval: Approval, me: Me): string {
  return canOpen('call', me) ? paths.call(approval.call_id) : paths.approval(approval.id);
}

/** The band about it can be a screen below, on a phone or under a long queue. */
function UnknownBelow({ approvals }: { approvals: Approval[] }) {
  const me = useMe();
  const region = useLeavingFocus<HTMLParagraphElement>();
  const place = useListFocus();
  const [first] = approvals;
  if (!first) return null;
  return (
    <p className="unknown-of unknown-below" ref={region} {...place}>
      <OutcomeGlyph form="unknown" />
      {approvals.length === 1 ? (
        <Link to={placeOf(first, me)}>1 approved change has an unknown effect</Link>
      ) : (
        `${String(approvals.length)} approved changes have an unknown effect`
      )}
    </p>
  );
}

interface ApprovedAndUnknownProps {
  approvals: Approval[];
  /** The page shows them in a list too. */
  listed: boolean;
}

/** An approval that went on to an unknown effect. Whoever approved it hears of it here. */
function ApprovedAndUnknown({ approvals, listed }: ApprovedAndUnknownProps) {
  const me = useMe();
  const region = useLeavingFocus<HTMLDivElement>();
  const place = useListFocus();
  const [first] = approvals;
  if (!first) return null;
  const settles = me.roles.includes('operator');
  const verb = toolWords(first.tool)?.verb;
  return (
    <div className="pin" ref={region} {...place}>
      <OutcomeGlyph form="unknown" />
      {approvals.length === 1 ? (
        <p>
          <strong>Effect unknown. Do not retry.</strong> Did <Text>{first.agent}</Text>{' '}
          {verb ?? (
            <>
              run <Text>{first.tool}</Text> on
            </>
          )}{' '}
          <Text>{resourceOf(first)}</Text>?{' '}
          <span className="pin-note">
            It was approved here. {settles ? 'You can settle it.' : 'An operator settles it.'}
          </span>
        </p>
      ) : (
        <p>
          <strong>
            {approvals.length} approved changes have an unknown effect. Do not retry them.
          </strong>{' '}
          <span className="pin-note">
            {settles ? 'You can settle them.' : 'An operator settles them.'}{' '}
            {listed
              ? 'They are marked below.'
              : approvals.map((each, index) => (
                  <Fragment key={each.id}>
                    {index === 0 ? '' : ', '}
                    <Link to={placeOf(each, me)}>
                      <AskedTo tool={each.tool} resource={each.resource} />
                    </Link>
                  </Fragment>
                ))}
          </span>
        </p>
      )}
      {approvals.length > 1 ? null : (
        <Link className="button" to={placeOf(first, me)}>
          {canOpen('call', me) ? 'Open the call' : 'Open the review'}
        </Link>
      )}
    </div>
  );
}

interface ReviewListsProps {
  waiting: Approval[];
  /** The server may have more open reviews than it lists. */
  cut: boolean;
  decided: Approval[];
  ended: ResourceState<Approval[]>;
  /** What an approval led to and nobody knows. It follows what waits for a decision. */
  unknown: ReactNode;
  onRetry: () => void;
}

/**
 * The queue and what became of earlier requests. An empty page looks different, but
 * it is the same elements. Otherwise a row in use would go away without a word.
 */
function ReviewLists({ waiting, cut, decided, ended, unknown, onRetry }: ReviewListsProps) {
  const { rows, fresh, use, release } = useSteadyRows(waiting);
  const place = useListFocus();
  const reviewer = useMe().roles.includes('reviewer');
  const mine = waiting.filter((approval) => approval.can_vote).length;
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
                    : `${String(waiting.length)} open${
                        reviewer && mine < waiting.length
                          ? `, and you can decide ${String(mine)} of them`
                          : ''
                      }`}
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
        {unknown}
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
  const id = useId();
  // The one that ends first is the one to decide now.
  const next = rows.find(({ approval, ended }) => !ended && approval.can_vote)?.approval.id;
  return (
    <table className="grid feed queue" role="table">
      <caption className="visually-hidden">Open reviews, soonest expiry first</caption>
      <thead role="rowgroup">
        <tr role="row">
          <Column name="cell-left">Time left</Column>
          <Column name="cell-request">Request</Column>
          <Column name="cell-owner">Owner</Column>
          <Column name="cell-expiry">Expires, UTC</Column>
          <Column name="cell-open">Action</Column>
          <Column name="cell-outcome">Target</Column>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {rows.map(({ approval, ended }) => (
          <tr
            key={approval.id}
            role="row"
            data-kind="call"
            data-ended={ended ? true : undefined}
            data-yours={!reviewer || approval.can_vote}
          >
            <td role="cell" className="cell-left">
              {ended ? 'No longer open' : <TimeLeft expiresAt={approval.expires_at} />}
            </td>
            <td role="cell" className="cell-request">
              <p className="queue-request" id={`${id}${approval.id}`}>
                <Request approval={approval} />
              </p>
              {reviewer && !approval.can_vote ? (
                <p className="queue-note">{cannotVoteText(approval.cannot_vote_reason)}</p>
              ) : null}
            </td>
            <td role="cell" className="cell-owner">
              <span className="narrow-only">owned by </span>
              <Text>{approval.owner}</Text>
            </td>
            <td role="cell" className="cell-expiry">
              <span className="narrow-only">until </span>
              <ClockTime value={approval.expires_at} />
              <span className="narrow-only"> UTC</span>
            </td>
            <td role="cell" className="cell-open">
              <div className="journey">
                <Link
                  className="button row-link"
                  data-tone={approval.id === next ? 'primary' : 'plain'}
                  to={paths.approval(approval.id)}
                  focusKey={approval.id}
                  id={`${id}open${approval.id}`}
                  aria-labelledby={`${id}open${approval.id} ${id}${approval.id}`}
                >
                  {!ended && approval.can_vote ? 'Review' : 'Open'}
                </Link>
                {/* How it ended stands in the list below, not here. */}
                {ended ? null : <span className="way" data-track="held" />}
              </div>
            </td>
            <td role="cell" className="cell-outcome">
              <div className="journey">
                <span className="journey-words">
                  <span className="wall-less">at </span>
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
      {/* What the agent did with it stands on the other side of the wall. */}
      <span>{state === 'consumed' ? 'Approved' : approvalStateText(approval)}</span>
    </span>
  );
}

/** Without an approval nothing was sent, so there is no outcome to repeat. */
function outcomeWords(approval: Approval): string {
  const { track, full } = outcomeLabel(approval.call_state, approval.call_reason);
  if (track === 'reached' || track === 'unconfirmed') return full;
  if (track === 'held') return 'Nothing sent yet';
  // Aegis ended a failed one after the approval, which the review alone does not say.
  return approval.call_state === 'failed' ? full : 'Nothing sent';
}

function CallOutcome({ approval }: { approval: Approval }) {
  const { form, track } = outcomeLabel(approval.call_state, approval.call_reason);
  const sent = track === 'reached' || track === 'unconfirmed';
  return (
    <div className="journey" data-track={track} data-form={form}>
      {sent ? <OutcomeGlyph form={form} /> : null}
      <span className="journey-words">
        <span className="journey-end" data-form={form}>
          {outcomeWords(approval)}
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
            <Column name="cell-left">Decided or expired, UTC</Column>
            <Column name="cell-request">Request</Column>
            <Column name="cell-owner">Decided by</Column>
            <Column name="cell-end">Review</Column>
            <Column name="cell-outcome">At the target</Column>
          </tr>
        </thead>
        <tbody role="rowgroup">
          {approvals.map((approval) => {
            const { form, track } = outcomeLabel(approval.call_state, approval.call_reason);
            // Nobody voted on one that expired, and its end is still known. An approval
            // that ended later shows the time of the vote.
            const decidedAt =
              approval.voted_at ?? (approval.state === 'expired' ? approval.expires_at : null);
            return (
              <tr
                key={approval.id}
                role="row"
                data-kind="call"
                data-state={form === 'unknown' ? 'unknown' : undefined}
              >
                <td role="cell" className="cell-left">
                  {decidedAt === null ? (
                    <span className="note">Not decided</span>
                  ) : (
                    <RowTime value={decidedAt} today={today} />
                  )}
                </td>
                <td role="cell" className="cell-request">
                  <Link
                    className="row-link"
                    to={paths.approval(approval.id)}
                    focusKey={approval.id}
                  >
                    <Request approval={approval} />
                  </Link>
                </td>
                <td role="cell" className="cell-owner" data-none={approval.reviewer === null}>
                  {approval.reviewer === null ? (
                    <span className="muted">No one</span>
                  ) : (
                    <>
                      <span className="narrow-only">by </span>
                      <Text>{approval.reviewer}</Text>
                    </>
                  )}
                </td>
                <td role="cell" className="cell-end">
                  <div className="journey">
                    <ReviewEnd approval={approval} />
                    <span className="way" data-track={track} data-form={form} />
                  </div>
                </td>
                <td role="cell" className="cell-outcome">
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
