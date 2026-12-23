import { memo } from 'react';
import type { EventRow } from '../../api/types.ts';
import { Decision } from '../../components/Decision.tsx';
import { Outcome } from '../../components/Outcome.tsx';
import { Code, ShortId, Text } from '../../components/Text.tsx';
import { actorText, eventText, outcomeLabel, reasonText, shortId } from '../../labels.ts';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { utcParts } from '../../time.ts';
import type { FeedRow } from './feed.ts';

interface FeedTableProps {
  rows: FeedRow[];
  /** Current UTC day. Older rows also show their date. */
  today: string;
  /** Later events of a call may exist outside the filter. */
  historical: boolean;
}

// The roles repeat what the elements mean because the narrow layout changes
// their display, which removes table semantics in some browsers.
export const FeedTable = memo(function FeedTable({ rows, today, historical }: FeedTableProps) {
  return (
    <table className="grid feed" role="table">
      <caption className="visually-hidden">Events, newest first</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col" className="num">
            Seq
          </th>
          <th role="columnheader" scope="col">
            Time, UTC
          </th>
          <th role="columnheader" scope="col">
            Agent
          </th>
          <th role="columnheader" scope="col">
            Tool and resource
          </th>
          <th role="columnheader" scope="col">
            Decision
          </th>
          <th role="columnheader" scope="col">
            Outcome
          </th>
          <th role="columnheader" scope="col">
            Call ID
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {rows.map((row) =>
          row.kind === 'call' ? (
            <CallRow key={row.key} row={row} today={today} historical={historical} />
          ) : (
            <RecordRow key={row.key} event={row.latest} today={today} />
          ),
        )}
      </tbody>
    </table>
  );
});

function RowTime({ at, today }: { at: string; today: string }) {
  const parts = utcParts(at);
  if (!parts) return <Text>{at}</Text>;
  return (
    <time dateTime={at} className="time">
      {parts.day === today ? null : <span className="row-date">{parts.date.slice(0, -5)}</span>}
      {parts.time}
    </time>
  );
}

/** The code belongs to the fact it explains, so it follows that fact. */
function Reason({ code }: { code: string | null }) {
  if (code === null) return null;
  return (
    <span className="reason">
      <Text>{code}</Text>
    </span>
  );
}

function attention(state: string | null): string | undefined {
  if (state === 'unknown') return 'unknown';
  if (state === 'pending') return 'review';
  return undefined;
}

const CallRow = memo(function CallRow({
  row,
  today,
  historical,
}: {
  row: Extract<FeedRow, { kind: 'call' }>;
  today: string;
  historical: boolean;
}) {
  const { latest } = row;
  const outcome = latest.state === null ? null : outcomeLabel(latest.state, latest.reason);
  const old = historical && outcome !== null && !outcome.final;
  return (
    <tr role="row" data-kind="call" data-attention={attention(latest.state)}>
      <td role="cell" className="num cell-seq">
        {latest.seq}
      </td>
      <td role="cell" className="cell-time">
        <RowTime at={latest.at} today={today} />
      </td>
      <td role="cell" className="cell-agent">
        {latest.agent === null ? <span className="muted">None</span> : <Text>{latest.agent}</Text>}
      </td>
      <td role="cell" className="cell-action">
        <Link className="row-link" to={paths.call(row.callId)} focusKey={row.callId}>
          <Text>{latest.tool ?? latest.kind}</Text>{' '}
          {latest.resource === null ? null : <Text>{latest.resource}</Text>}
          <span className="visually-hidden">, call {shortId(row.callId)}</span>
        </Link>
      </td>
      <td role="cell" className="cell-decision">
        {row.decision === null ? (
          <span className="muted">None</span>
        ) : (
          <>
            <Decision value={row.decision} />
            {latest.state === 'denied' ? <Reason code={latest.reason} /> : null}
          </>
        )}
      </td>
      <td role="cell" className="cell-outcome">
        {latest.state === null ? (
          <span className="muted">None</span>
        ) : (
          <Outcome state={latest.state} reason={latest.reason} full={latest.state === 'reconciled'} />
        )}
        {outcome?.form === 'failed' ? <Reason code={latest.reason} /> : null}
        {old ? <span className="as-of">as of seq {latest.seq}</span> : null}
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
      <td role="cell" className="num cell-seq">
        {event.seq}
      </td>
      <td role="cell" className="cell-time">
        <RowTime at={event.at} today={today} />
      </td>
      <td role="cell" className="cell-agent">
        {event.actor === null ? actorText(event.actor_type) : <Text>{event.actor}</Text>}
      </td>
      <td role="cell" className="cell-record" colSpan={4}>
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
        <Reason code={event.reason} />
      </td>
    </tr>
  );
});
