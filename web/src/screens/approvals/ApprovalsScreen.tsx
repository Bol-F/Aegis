import { useEffect, useRef } from 'react';
import { flushSync } from 'react-dom';
import type { Approval } from '../../api/types.ts';
import { Button } from '../../components/Button.tsx';
import { useListFocus } from '../../components/focus.ts';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Outcome } from '../../components/Outcome.tsx';
import { Page, Section } from '../../components/Page.tsx';
import { Text } from '../../components/Text.tsx';
import { ClockTime, DateTime } from '../../components/Time.tsx';
import { approvalStateText, cannotVoteText, toolWords } from '../../labels.ts';
import { useResource } from '../../resource.ts';
import { isCut, OPEN_LIMIT } from '../../reviewCount.ts';
import { useOpenReviews } from '../../ReviewWatch.tsx';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { useSteadyRows, type SteadyRow } from './steady.ts';
import { TimeLeft } from './TimeLeft.tsx';
import { resourceOf } from './vote.ts';

const POLL_MS = 3000;
const ENDED_POLL_MS = 10_000;
/** The server lists no more ended reviews than this, the newest requests first. */
const ENDED_LIMIT = 50;

/** The ended reviews, asked again at once when an open one is no longer listed. */
function useEndedReviews(open: Approval[] | undefined) {
  const api = useApi();
  const ended = useResource(
    'approvals:decided',
    (read) => api.approvals('decided', read),
    () => ENDED_POLL_MS,
  );
  const known = useRef<Approval[] | undefined>(undefined);
  const { refresh } = ended;
  useEffect(() => {
    const listed = new Set(open?.map((approval) => approval.id));
    const left = known.current?.some((approval) => !listed.has(approval.id)) ?? false;
    known.current = open;
    if (left) void refresh({ background: true });
  }, [open, refresh]);
  return ended;
}

export function ApprovalsScreen() {
  const me = useMe();
  const open = useOpenReviews(POLL_MS);
  const ended = useEndedReviews(open.data);
  const waiting = open.data?.filter((approval) => approval.state === 'pending') ?? [];
  // An approval that the agent can still use is decided, but its call goes on.
  const usable = open.data?.filter((approval) => approval.state !== 'pending') ?? [];
  const listed = new Set(open.data?.map((approval) => approval.id));
  const decided = [...usable, ...(ended.data ?? []).filter((approval) => !listed.has(approval.id))];
  const reviewer = me.roles.includes('reviewer');

  return (
    <Page
      documentTitle="Reviews"
      heading="Reviews"
      lead={
        <p>
          {reviewer
            ? 'Requests that wait for a person. The one that expires first is on top.'
            : 'Requests that wait for a reviewer. You can read them but not decide them.'}
        </p>
      }
    >
      <StaleNotice of={open} what="The list of open reviews" />
      {open.data ? (
        <>
          <OpenQueue waiting={waiting} cut={isCut(open.data)} />
          <StaleNotice of={ended} what="The list of ended reviews" />
          {decided.length > 0 || (ended.error && !ended.data) ? (
            <Section title="Decided and ended reviews">
              {ended.error && !ended.data ? (
                <LoadError error={ended.error} onRetry={() => void ended.refresh()} />
              ) : null}
              {decided.length > 0 ? <DecidedTable approvals={decided} /> : null}
              {(ended.data?.length ?? 0) >= ENDED_LIMIT ? (
                <p className="muted">
                  Aegis lists the {ENDED_LIMIT} newest ended reviews here. There may be older ones.
                </p>
              ) : null}
            </Section>
          ) : null}
        </>
      ) : open.error ? (
        <LoadError error={open.error} onRetry={() => void open.refresh()} />
      ) : (
        <Loading what="reviews" />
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

function OpenQueue({
  waiting,
  cut,
}: {
  waiting: Approval[];
  /** The server may have more open reviews than it lists. */
  cut: boolean;
}) {
  const { rows, fresh, use, release } = useSteadyRows(waiting);
  const place = useListFocus();
  const reviewer = useMe().roles.includes('reviewer');
  const queue = useRef<HTMLDivElement>(null);

  function show() {
    const first = fresh[0]?.id;
    // The button goes away, so focus moves on to what it showed.
    flushSync(release);
    queue.current
      ?.querySelector<HTMLElement>(`[data-focus-key="${CSS.escape(first ?? '')}"]`)
      ?.focus();
  }

  if (rows.length === 0 && fresh.length === 0) {
    return cut ? (
      <Notice title="None of the listed requests waits for a decision">
        <p>
          Aegis lists the {OPEN_LIMIT} reviews that expire first. All of them are decided, and
          others may wait behind them.
        </p>
      </Notice>
    ) : (
      <Notice title="Nothing is waiting for a decision">
        <p>New requests appear here on their own. Each one stays open for a few minutes.</p>
      </Notice>
    );
  }
  return (
    <div className="open-queue" ref={queue} {...place}>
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
      <div onPointerMove={use} onPointerDown={use} onTouchMove={use} onFocus={use} onKeyDown={use}>
        <OpenTable rows={rows} reviewer={reviewer} />
      </div>
    </div>
  );
}

function OpenTable({ rows, reviewer }: { rows: SteadyRow[]; reviewer: boolean }) {
  return (
    <table className="grid queue" role="table">
      <caption className="visually-hidden">Open reviews, soonest expiry first</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col" className="cell-left">
            Time left
          </th>
          <th role="columnheader" scope="col">
            Request
          </th>
          <th role="columnheader" scope="col">
            Destination
          </th>
          <th role="columnheader" scope="col">
            Owner
          </th>
          <th role="columnheader" scope="col">
            Expires, UTC
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {rows.map(({ approval, ended }) => (
          <tr key={approval.id} role="row" data-ended={ended ? true : undefined}>
            <td role="cell" className="cell-left">
              {ended ? 'No longer open' : <TimeLeft expiresAt={approval.expires_at} />}
            </td>
            <td role="cell" className="cell-request">
              <RequestLink approval={approval} />
              {reviewer && !approval.can_vote ? (
                <p className="queue-note">{cannotVoteText(approval.cannot_vote_reason)}</p>
              ) : null}
            </td>
            <td role="cell" className="cell-target">
              <span className="narrow-only">at </span>
              <Text>{approval.target_label}</Text>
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
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/** Without an approval nothing was sent, so there is no outcome to repeat. */
function CallOutcome({ approval }: { approval: Approval }) {
  switch (approval.call_state) {
    case 'approved':
      return <span className="muted">Nothing sent yet</span>;
    case 'rejected':
    case 'expired':
    case 'invalidated':
      return <span className="muted">Nothing sent</span>;
    default:
      return <Outcome state={approval.call_state} reason={approval.call_reason} full />;
  }
}

function DecidedTable({ approvals }: { approvals: Approval[] }) {
  // A row leaves for a moment while an approval is used, or for good.
  const place = useListFocus();
  return (
    <div className="focus-region" {...place}>
      <table className="grid queue decided" role="table">
        <caption className="visually-hidden">
          Decided and ended reviews. Approvals that the agent can still use come first, then the
          newest requests.
        </caption>
        <thead role="rowgroup">
          <tr role="row">
            <th role="columnheader" scope="col">
              Review
            </th>
            <th role="columnheader" scope="col">
              Request
            </th>
            <th role="columnheader" scope="col">
              Call outcome
            </th>
            <th role="columnheader" scope="col">
              Decided by
            </th>
            <th role="columnheader" scope="col">
              Decided
            </th>
          </tr>
        </thead>
        <tbody role="rowgroup">
          {approvals.map((approval) => (
            <tr key={approval.id} role="row">
              <td role="cell" className="cell-left">
                {approval.state === 'consumed' ? 'Approval used' : approvalStateText(approval)}
              </td>
              <td role="cell" className="cell-request">
                <RequestLink approval={approval} />
              </td>
              <td role="cell" className="cell-target">
                <CallOutcome approval={approval} />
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
                {approval.voted_at === null ? (
                  <span className="muted">Not decided</span>
                ) : (
                  <DateTime value={approval.voted_at} />
                )}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
