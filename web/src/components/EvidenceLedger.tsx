import { useState } from 'react';
import type { CallDetail, TimelineEvent } from '../api/types.ts';
import { Button } from './Button.tsx';
import { Icon } from './Icon.tsx';
import { Section } from './Page.tsx';
import { Code, Text } from './Text.tsx';
import { ClockTime } from './Time.tsx';
import { Verification } from './Verification.tsx';
import { byActorText, eventText, fieldLabel, fieldValue, reasonText } from '../labels.ts';
import { gap } from '../time.ts';

export function EvidenceLedger({ call }: { call: CallDetail }) {
  const [open, setOpen] = useState(false);
  return (
    <Section
      title="Signed evidence"
      actions={
        <Button
          icon={open ? 'previous' : 'next'}
          aria-expanded={open}
          onClick={() => {
            setOpen(!open);
          }}
        >
          {open ? 'Hide safe event fields' : 'Show safe event fields'}
        </Button>
      }
    >
      <Verification value={call.verification} events={call.events} />
      <ol className="ledger">
        {call.events.map((event, index) => (
          <LedgerEntry
            key={event.event_id}
            event={event}
            previous={call.events[index - 1]}
            open={open}
            waits={call.verification.status === 'partial'}
          />
        ))}
      </ol>
    </Section>
  );
}

/** The sentence for these events already contains what the reason would add. */
const saysItAlready = new Set([
  'call.succeeded',
  'call.unknown',
  'approval.requested',
  // Its reason is the rule that asked for the review, which is over now.
  'approval.granted',
  'approval.rejected',
  'approval.expired',
]);

function LedgerEntry({
  event,
  previous,
  open,
  waits,
}: {
  event: TimelineEvent;
  previous: TimelineEvent | undefined;
  open: boolean;
  /** The verifier works and has not come this far. Otherwise nobody can say why. */
  waits: boolean;
}) {
  const text = eventText(event.kind);
  const reason = event.reason === null ? null : reasonText(event.reason);
  return (
    <li className="ledger-entry" data-verified={event.verified}>
      <span className="ledger-seq">
        <span className="visually-hidden">Sequence </span>
        {event.seq}
      </span>
      <div className="ledger-time">
        <ClockTime value={event.at} precise />
        {previous ? <span className="muted">{gap(previous.at, event.at)}</span> : null}
      </div>
      <div className="ledger-body">
        <p className="ledger-text">{text ?? 'This page does not know this kind of event.'}</p>
        <p className="muted">
          <Code>{event.kind}</Code>{' '}
          {/* An agent only asks. What became of its call is not its doing. */}
          {event.actor_type === 'agent' && event.kind.startsWith('call.')
            ? 'for agent'
            : byActorText(event.actor_type)}
          {event.actor === null ? null : (
            <>
              {' '}
              <Text>{event.actor}</Text>
            </>
          )}
          {event.reason === null ? null : (
            <>
              , reason <Code>{event.reason}</Code>
            </>
          )}
        </p>
        {reason !== null && !saysItAlready.has(event.kind) ? (
          <p className="muted">{reason}</p>
        ) : null}
        {open ? <EventFields event={event} /> : null}
      </div>
      <span className="ledger-check">
        <Icon name={event.verified ? 'verified' : 'unverified'} />
        <span className="visually-hidden">Independent check: </span>
        {/* The badge above the list says it for all of them. The exception is in words. */}
        <span className={event.verified ? 'visually-hidden' : undefined}>
          {event.verified ? 'Verified' : waits ? 'Not checked yet' : 'Not verified'}
        </span>
      </span>
    </li>
  );
}

function EventFields({ event }: { event: TimelineEvent }) {
  const fields: [string, string][] = [
    ['Event ID', event.event_id],
    ['Request ID', event.request_id ?? 'None'],
    ['Credential ID', event.credential_id ?? 'None'],
    ['Policy', event.policy_revision ?? 'None'],
    ...Object.entries(event.safe_summary).map(([name, value]): [string, string] => [
      fieldLabel(name),
      fieldValue(value),
    ]),
  ];
  return (
    <dl className="event-fields">
      {fields.map(([name, value]) => (
        <div key={name}>
          <dt>
            <Text>{name}</Text>
          </dt>
          <dd>
            <Code>{value}</Code>
          </dd>
        </div>
      ))}
    </dl>
  );
}
