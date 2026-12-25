import type { ReactNode } from 'react';
import type { CallDetail } from '../../api/types.ts';
import { Decision, ReviewResult } from '../../components/Decision.tsx';
import { Icon } from '../../components/Icon.tsx';
import type { IconName } from '../../components/icons.ts';
import { Outcome, OutcomeGlyph } from '../../components/Outcome.tsx';
import { Heading } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { ClockTime } from '../../components/Time.tsx';
import { reasonText, type OutcomeForm } from '../../labels.ts';
import { describePassage, type Passage, type Station, type StationName } from './passage.ts';

const titles: Record<StationName, string> = {
  request: 'Request',
  decision: 'Decision',
  review: 'Review',
  dispatch: 'Dispatch',
  outcome: 'Outcome',
};

const icons: Record<StationName, IconName> = {
  request: 'request',
  decision: 'policy',
  review: 'review',
  dispatch: 'send',
  outcome: 'other',
};

/** The whole call at a glance. The wall is where Aegis ends. */
export function PassageView({ call }: { call: CallDetail }) {
  const passage = describePassage(call);
  const outcome = passage.stations.at(-1);
  const inside = passage.stations.slice(0, -1);
  const dispatch = inside.at(-1);
  if (!outcome || !dispatch) return null;
  return (
    <section
      className="passage"
      data-stations={passage.stations.length}
      data-form={passage.outcome}
    >
      <Heading depth={2} className="visually-hidden">
        From request to outcome
      </Heading>
      <div className="passage-side" data-side="inside">
        <Heading depth={3}>Inside Aegis</Heading>
        <ol>
          {inside.map((station) => (
            <StationView key={station.name} station={station}>
              <StationFacts call={call} passage={passage} name={station.name} />
            </StationView>
          ))}
        </ol>
      </div>
      <div className="passage-side" data-side="outside" data-arrival={dispatch.onward}>
        <Heading depth={3}>At the target</Heading>
        <ol start={passage.stations.length}>
          <StationView station={outcome} form={passage.outcome}>
            <OutcomeFacts call={call} passage={passage} />
          </StationView>
        </ol>
      </div>
    </section>
  );
}

function StationView({
  station,
  form,
  children,
}: {
  station: Station;
  form?: OutcomeForm;
  children: ReactNode;
}) {
  return (
    <li className="station" data-name={station.name} data-reached={station.reached}>
      <span className="station-track" data-onward={station.onward}>
        <span className="station-mark">
          {form === undefined ? (
            <Icon name={icons[station.name]} />
          ) : form === 'stopped' || form === 'waiting' ? null : (
            <OutcomeGlyph form={form} />
          )}
        </span>
      </span>
      <div className="station-body">
        <p className="station-title">
          <span>{titles[station.name]}</span>
          {station.at === null ? null : <ClockTime value={station.at} precise />}
        </p>
        {children}
      </div>
    </li>
  );
}

function StationFacts({
  call,
  passage,
  name,
}: {
  call: CallDetail;
  passage: Passage;
  name: StationName;
}) {
  switch (name) {
    case 'request':
      return (
        <p>
          <Text>{call.agent}</Text> asked for <Code>{call.tool}</Code>
        </p>
      );
    case 'decision':
      return (
        <>
          <p>
            <Decision value={passage.firstDecision} />
          </p>
          {passage.review === null ? (
            <Reason code={decisionReason(call)} />
          ) : (
            <p className="muted">Policy requires a person to decide.</p>
          )}
        </>
      );
    case 'review':
      return passage.review === null ? null : (
        <>
          <p className="station-fact">
            {passage.review === 'waiting' ? (
              'Waiting for a reviewer'
            ) : (
              <ReviewResult form={passage.review} />
            )}
          </p>
          {passage.review === 'approved' && !call.dispatch_reserved ? (
            <p className="muted">Waiting for the agent to come back.</p>
          ) : null}
        </>
      );
    case 'dispatch':
      return call.dispatch_reserved ? (
        <>
          <p className="station-fact">Dispatch reserved</p>
          <p className="muted">
            {passage.outcome === 'stopped'
              ? (reasonText(call.reason) ?? 'Aegis stopped here and sent nothing.')
              : passage.outcome === 'open'
                ? 'Permission to send, not proof that it happened.'
                : 'Permission to send'}
          </p>
        </>
      ) : (
        <p className="station-fact">No dispatch reserved</p>
      );
    case 'outcome':
      return null;
  }
}

/** A finished call carries its outcome as the reason, so read the decision event. */
function decisionReason(call: CallDetail): string | null {
  if (call.state === 'denied') return call.reason;
  const permitted = call.events.find((event) => event.kind === 'call.permitted');
  return permitted?.reason ?? null;
}

function Reason({ code }: { code: string | null }) {
  if (code === null) return null;
  const text = reasonText(code);
  return (
    <>
      <p>
        <Code>{code}</Code>
      </p>
      {text === null ? null : <p className="muted">{text}</p>}
    </>
  );
}

function OutcomeFacts({ call, passage }: { call: CallDetail; passage: Passage }) {
  if (!call.dispatch_reserved || passage.outcome === 'stopped') {
    return (
      <>
        <p className="station-fact">
          {passage.outcome === 'waiting' ? 'Nothing sent yet' : 'Nothing was sent'}
        </p>
        <p className="muted">
          {passage.outcome === 'waiting'
            ? 'The target has not seen this request.'
            : 'The target never saw this request.'}
        </p>
      </>
    );
  }
  const receipt = call.reconciliation?.receipt_ref ?? call.target_receipt_ref;
  return (
    <>
      <p className="station-fact">
        <Outcome state={call.state} reason={call.reason} full={passage.outcome !== 'unknown'} />
      </p>
      {/* For the others the line below the title says it already. */}
      {passage.outcome === 'failed' || reasonText(call.reason) === null ? (
        <p className="muted">{reasonText(call.reason) ?? <Code>{call.reason}</Code>}</p>
      ) : null}
      {receipt === null ? null : (
        <p>
          Receipt <Code>{receipt}</Code>
        </p>
      )}
    </>
  );
}
