import type { Approval } from '../../api/types.ts';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Outcome } from '../../components/Outcome.tsx';
import { Page, Section } from '../../components/Page.tsx';
import { Text } from '../../components/Text.tsx';
import { ClockTime, DateTime } from '../../components/Time.tsx';
import { approvalStateText, toolWords } from '../../labels.ts';
import { useResource } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { TimeLeft } from './TimeLeft.tsx';
import { resourceOf } from './vote.ts';

const POLL_MS = 3000;

export function ApprovalsScreen() {
  const api = useApi();
  const me = useMe();
  const approvals = useResource(
    'approvals',
    (read) => api.approvals(read),
    () => POLL_MS,
  );
  const open = approvals.data?.filter((approval) => approval.state === 'pending') ?? [];
  const decided = approvals.data?.filter((approval) => approval.state !== 'pending') ?? [];
  const reviewer = me.roles.includes('reviewer');

  return (
    <Page
      documentTitle="Pending reviews"
      section="Review / Pending"
      heading="Pending reviews"
      lead={
        <p>
          {reviewer
            ? 'Requests that wait for a person. The one that expires first is on top.'
            : 'Requests that wait for a reviewer. You can read them but not decide them.'}
        </p>
      }
    >
      <StaleNotice error={approvals.data ? approvals.error : null} loadedAt={approvals.loadedAt} />
      {approvals.data ? (
        <>
          {open.length === 0 ? (
            <Notice title="Nothing is waiting for a decision">
              <p>New requests appear here on their own. Each one stays open for a few minutes.</p>
            </Notice>
          ) : (
            <OpenTable approvals={open} />
          )}
          {decided.length > 0 ? (
            <Section title="Ended reviews">
              <DecidedTable approvals={decided} />
            </Section>
          ) : null}
        </>
      ) : approvals.error ? (
        <LoadError error={approvals.error} onRetry={() => void approvals.refresh()} />
      ) : (
        <Loading what="pending reviews" />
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

function OpenTable({ approvals }: { approvals: Approval[] }) {
  return (
    <table className="grid queue" role="table">
      <caption className="visually-hidden">Open reviews, soonest expiry first</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col">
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
        {approvals.map((approval) => (
          <tr key={approval.id} role="row" data-attention="review">
            <td role="cell" className="cell-left">
              <TimeLeft expiresAt={approval.expires_at} />
            </td>
            <td role="cell" className="cell-request">
              <RequestLink approval={approval} />
            </td>
            <td role="cell" className="cell-target">
              <Text>{approval.target_label}</Text>
            </td>
            <td role="cell" className="cell-owner">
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
  return (
    <table className="grid queue decided" role="table">
      <caption className="visually-hidden">Ended reviews, newest first</caption>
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
  );
}
