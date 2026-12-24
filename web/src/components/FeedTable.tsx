import { Fragment, memo } from 'react';
import type { EventRow } from '../api/types.ts';
import { compareSeq, type FeedRow } from '../feed.ts';
import { actorText, eventText, outcomeLabel, reasonText, shortId } from '../labels.ts';
import { Link } from '../router.tsx';
import { paths } from '../routes.ts';
import { CallTableHead } from './CallTable.tsx';
import { Icon } from './Icon.tsx';
import { AskedTo, AtTarget, FirstDecision, InsideAegis } from './Journey.tsx';
import { Code, ShortId, Text } from './Text.tsx';
import { RowTime } from './Time.tsx';

interface FeedTableProps {
  caption?: string;
  rows: FeedRow[];
  /** Current UTC day. Older rows also show their date. */
  today: string;
  /** Later events of a call may exist outside the filter. */
  historical?: boolean;
  /** The independent verifier checked everything up to here. */
  verifiedSeq?: string | null;
  /** The address of this list, if a call can open beside it. */
  list?: string | undefined;
  /** The call that is open beside it. */
  open?: string | null;
}

// The roles repeat what the elements mean because the narrow layout changes
// their display, which removes table semantics in some browsers.
export const FeedTable = memo(function FeedTable({
  caption = 'Events, newest first',
  rows,
  today,
  historical = false,
  verifiedSeq = null,
  list,
  open = null,
}: FeedTableProps) {
  const mark =
    verifiedSeq === null
      ? undefined
      : rows.find((row) => compareSeq(row.latest.seq, verifiedSeq) <= 0)?.key;
  return (
    <table className="grid feed" role="table">
      <caption className="visually-hidden">{caption}</caption>
      <CallTableHead time="Time, UTC" seq />
      <tbody role="rowgroup">
        {rows.map((row) => (
          <Fragment key={row.key}>
            {row.key === mark && verifiedSeq !== null ? <VerifiedMark seq={verifiedSeq} /> : null}
            {row.kind === 'call' ? (
              <CallRow
                row={row}
                today={today}
                historical={historical}
                list={list}
                open={row.callId === open}
              />
            ) : (
              <RecordRow event={row.latest} today={today} />
            )}
          </Fragment>
        ))}
      </tbody>
    </table>
  );
});

function VerifiedMark({ seq }: { seq: string }) {
  return (
    <tr role="row" data-kind="mark">
      <td role="cell" colSpan={7}>
        <Icon name="verified" />
        Below this line, an independent verifier checked everything (up to sequence {seq}).
      </td>
    </tr>
  );
}

const CallRow = memo(function CallRow({
  row,
  today,
  historical,
  list,
  open,
}: {
  row: Extract<FeedRow, { kind: 'call' }>;
  today: string;
  historical: boolean;
  list: string | undefined;
  open: boolean;
}) {
  const { latest } = row;
  const state = latest.state ?? '';
  // A state that can still change is only true for the sequence it came with.
  const old = historical && !outcomeLabel(state, latest.reason).final;
  return (
    <tr role="row" data-kind="call" data-state={old ? undefined : state} data-open={open}>
      <td role="cell" className="cell-seq">
        <span>{latest.seq}</span>
      </td>
      <td role="cell" className="cell-time">
        <RowTime value={latest.at} today={today} />
      </td>
      <td role="cell" className="cell-agent">
        {latest.agent === null ? <span className="muted">None</span> : <Text>{latest.agent}</Text>}
      </td>
      <td role="cell" className="cell-action">
        <Link
          className="row-link"
          to={paths.call(row.callId)}
          focusKey={row.callId}
          list={list}
          aria-current={open || undefined}
        >
          <AskedTo tool={latest.tool ?? latest.kind} resource={latest.resource} />
          <span className="visually-hidden">, call {shortId(row.callId)}</span>
        </Link>
      </td>
      <td role="cell" className="cell-decision">
        {old ? (
          <FirstDecision value={row.decision} />
        ) : (
          <InsideAegis state={state} reason={latest.reason} decision={row.decision} />
        )}
      </td>
      <td role="cell" className="cell-outcome">
        {old ? (
          <div className="journey">
            <span className="journey-end">Later events may be hidden</span>{' '}
            <span className="note">as of seq {latest.seq}</span>
          </div>
        ) : (
          <AtTarget state={state} reason={latest.reason} />
        )}
      </td>
      <td role="cell" className="cell-id">
        <ShortId id={row.callId} />
      </td>
    </tr>
  );
});

/** Administrative events have no call, no decision and no outcome. */
const RecordRow = memo(function RecordRow({ event, today }: { event: EventRow; today: string }) {
  const text = eventText(event.kind);
  const refusal =
    event.kind === 'request.rejected' && event.reason !== null ? reasonText(event.reason) : null;
  return (
    <tr role="row" data-kind="record">
      <td role="cell" className="cell-seq">
        <span>{event.seq}</span>
      </td>
      <td role="cell" className="cell-time">
        <RowTime value={event.at} today={today} />
      </td>
      <td role="cell" className="cell-agent">
        {event.actor === null ? actorText(event.actor_type) : <Text>{event.actor}</Text>}
      </td>
      <td role="cell" className="cell-record" colSpan={2}>
        {text ?? <Code>{event.kind}</Code>}
        {event.kind === 'policy.published' && event.policy_revision !== null ? (
          <>
            , revision <Code>{event.policy_revision}</Code>
          </>
        ) : null}
        {event.agent !== null && event.agent !== event.actor ? (
          <>
            , <Text>{event.agent}</Text>
          </>
        ) : null}
        {refusal === null ? null : `. ${refusal}`}
        {event.reason === null ? null : (
          <>
            {' '}
            <span className="note">
              <Text>{event.reason}</Text>
            </span>
          </>
        )}
      </td>
      <td role="cell" className="cell-outcome" />
      <td role="cell" className="cell-id" />
    </tr>
  );
});
