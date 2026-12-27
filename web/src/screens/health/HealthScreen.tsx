import { isLost, wasAnswered } from '../../api/errors.ts';
import type { Health, Percentiles } from '../../api/types.ts';
import { Crossing } from '../../components/Crossing.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import type { Gate } from '../../components/Gate.tsx';
import { Icon } from '../../components/Icon.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { OutcomeGlyph } from '../../components/Outcome.tsx';
import { Page, PageState, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { Verification } from '../../components/Verification.tsx';
import { visible } from '../../components/visible.ts';
import { useNow, useServerNow } from '../../connection.ts';
import { dispatchText, reasonText, toolSetText } from '../../labels.ts';
import { isLate } from '../../late.ts';
import { useResource, type ResourceState } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { age, toMillis } from '../../time.ts';

const POLL_MS = 5000;

export function HealthScreen() {
  const api = useApi();
  const health = useResource(
    'health',
    (read) => api.health(read),
    () => POLL_MS,
  );
  return (
    <Page
      documentTitle="Health"
      heading="Health"
      note={
        <p>Whether Aegis can serve, whether its evidence is current, and what is unresolved.</p>
      }
    >
      {/* Unreachable, stale and verified are three different facts. */}
      <StaleNotice of={health} />
      {health.data ? (
        <HealthDetail health={health.data} source={health} />
      ) : health.error ? (
        <PageState>
          <LoadError error={health.error} onRetry={() => void health.refresh()} />
        </PageState>
      ) : (
        <PageState>
          <Loading what="health" />
        </PageState>
      )}
    </Page>
  );
}

function gigabytes(bytes: number): string {
  return (bytes / 1024 ** 3).toFixed(1);
}

function Standing({ bad = false, children }: { bad?: boolean; children: string }) {
  return (
    <span className="reference" data-value={bad ? 'missing' : 'configured'}>
      <Icon name={bad ? 'alert' : 'connected'} />
      {children}
    </span>
  );
}

/** Whether the last request for this page got its answer. */
function Reach({ of }: { of: ResourceState<unknown> }) {
  const now = useNow();
  if (of.error) {
    if (wasAnswered(of.error)) {
      return <Standing bad>Aegis answers, but it could not serve this page</Standing>;
    }
    return <Standing bad>{isLost(of.error) ? 'Unreachable' : 'No usable answer'}</Standing>;
  }
  return isLate(of, now) ? (
    <Standing bad>No answer yet</Standing>
  ) : (
    <Standing>This page reaches Aegis</Standing>
  );
}

/** Whether a call that Aegis permits leaves it now. Only a current answer says yes. */
function gateNow({ ready, dispatch }: Health, current: boolean): Gate {
  return current && ready && dispatch.status === 'open' ? 'open' : 'stopped';
}

function HealthDetail({ health, source }: { health: Health; source: ResourceState<unknown> }) {
  const now = useServerNow();
  const me = useMe();
  const settles = me.roles.includes('operator') && me.features.includes('reconcile');
  const late = isLate(source, useNow());
  const current = !source.error && !late;
  const [dispatchTitle, dispatchDetail] = dispatchText(health.dispatch.status);
  const { last_event_at: lastEvent } = health.evidence;
  const [openTitle, openDetail] = openOutcomes(health.calls);
  return (
    <>
      {health.calls.unknown > 0 ? (
        <div className="pin">
          <OutcomeGlyph form="unknown" />
          <p>
            <strong>
              {health.calls.unknown === 1
                ? '1 call has an unknown effect. Do not retry it.'
                : `${String(health.calls.unknown)} calls have an unknown effect. Do not retry them.`}
            </strong>{' '}
            <span className="pin-note">
              {settles ? 'Look' : 'An operator must look'} up the receipt at the target and record
              what it shows.
            </span>
          </p>
          <Link className="button" to={paths.calls('unknown')}>
            {health.calls.unknown === 1 ? 'Show this call' : 'Show these calls'}
          </Link>
        </div>
      ) : null}
      {health.database.needs_space && health.database.space_bytes !== null ? (
        <Notice tone="warn" title="The database needs more space">
          <p>
            It takes {gigabytes(health.database.size_bytes)} of{' '}
            {gigabytes(health.database.space_bytes)} GB. When the disk is full, Aegis refuses every
            call. Archive and remove old events, or enlarge the disk and its value in the
            configuration.
          </p>
        </Notice>
      ) : null}
      {health.outdated_integrations.length > 0 ? (
        <Notice tone="warn" title="Some integrations need attention">
          <ul>
            {health.outdated_integrations.map((each) => (
              <li key={each.id}>
                <Text>{each.target_label}</Text> (<Code>{each.id}</Code>).{' '}
                {toolSetText(each.tool_set)}
              </li>
            ))}
          </ul>
        </Notice>
      ) : null}
      <div className="two-sides health">
        <Crossing track={gateNow(health, current)} old={!current}>
          <p>
            <strong>
              <Icon name={health.ready ? 'connected' : 'alert'} />
              {current ? '' : 'When last checked: '}
              {health.ready ? 'Ready' : 'Not ready'}
            </strong>
            <span>
              {current
                ? health.ready
                  ? 'Aegis answers the agents.'
                  : 'New calls fail.'
                : 'Nobody knows what is true now.'}
            </span>
          </p>
          <p>
            <strong>
              <Icon name={health.dispatch.status === 'open' ? 'send' : 'deny'} />
              Dispatch{current ? '' : ' when last checked'}: {visible(dispatchTitle)}
            </strong>
            {current ? <span>{dispatchDetail}</span> : null}
            {health.dispatch.since === null && health.dispatch.reason === null ? null : (
              <span>
                {health.dispatch.since === null ? null : (
                  <>
                    Since <DateTime value={health.dispatch.since} />.{' '}
                  </>
                )}
                {health.dispatch.reason === null ? null : (
                  <>
                    Reason <Code>{health.dispatch.reason}</Code>
                    {reasonText(health.dispatch.reason) === null
                      ? null
                      : `. ${reasonText(health.dispatch.reason) ?? ''}`}
                  </>
                )}
              </span>
            )}
          </p>
          <p>
            <strong>The targets</strong>
            <span>What became of the calls that Aegis sent them.</span>
          </p>
        </Crossing>
        <div className="health-inside">
          <Section title="Service">
            <Facts>
              <Fact label="Connection">
                <Reach of={source} />
              </Fact>
              <Fact label="Started">
                <DateTime value={health.started_at} />
                <span className="fact-note">{age(now - toMillis(health.started_at))} ago</span>
              </Fact>
              <Fact label="Waiting for review">
                {health.calls.pending_review === 0 ? (
                  'No call'
                ) : (
                  <>
                    {health.calls.pending_review}
                    <span className="fact-note">nothing sent yet</span>
                  </>
                )}
              </Fact>
            </Facts>
          </Section>
          <Section title="Evidence">
            <Facts>
              <Fact label="Independent check">
                <Verification value={health.evidence.verification} />
              </Fact>
              <Fact label="Last event">
                {lastEvent === null ? (
                  'None yet'
                ) : (
                  <>
                    <DateTime value={lastEvent} />
                    <span className="fact-note">{age(now - toMillis(lastEvent))} ago</span>
                  </>
                )}
              </Fact>
              <Fact label="Last sequence">
                <span className="time">{health.evidence.last_seq}</span>
              </Fact>
            </Facts>
          </Section>
          <Section title="Time per call">
            <Latency latency={health.latency_ms} />
          </Section>
          <Counters counters={health.counters} />
        </div>
        <div className="beyond">
          <h2>
            {current ? '' : 'When last checked: '}
            {openTitle}
          </h2>
          {current ? <p>{openDetail}</p> : null}
          <Section title="Since Aegis started">
            <p>{unknownSinceStart(health, current)}</p>
          </Section>
        </div>
      </div>
    </>
  );
}

/** What nobody knows yet about calls that Aegis sent. An unknown effect comes first. */
function openOutcomes({ unknown, dispatching }: Health['calls']): [title: string, detail: string] {
  const waiting = dispatching === 1 ? '1 call' : `${String(dispatching)} calls`;
  const waits = dispatching === 1 ? 'waits for its answer' : 'wait for their answers';
  if (unknown > 0) {
    return [
      unknown === 1 ? '1 unknown effect' : `${String(unknown)} unknown effects`,
      dispatching === 0
        ? 'Every other call that Aegis sent has an outcome.'
        : `Besides, ${waiting} ${waits}.`,
    ];
  }
  return dispatching === 0
    ? ['Nothing unresolved', 'Every call that Aegis sent has an outcome.']
    : [`${waiting} ${waits}`, 'No call has an unknown effect.'];
}

/** The counter never goes back, and starts at zero again with Aegis. */
function unknownSinceStart({ counters, calls }: Health, current: boolean): string {
  const count = counters['outcome_unknown'] ?? 0;
  if (count === 0)
    return `Aegis counted no new unknown effect${current ? '' : ' when last checked'}.`;
  const affected = count === 1 ? '1 call' : `${String(count)} calls`;
  // An open one can be older than the start, so nothing is subtracted.
  const open = calls.unknown === 0 ? 'None is open' : `${String(calls.unknown)} not settled`;
  return `${affected} got an unknown effect. ${open} ${current ? 'now' : 'when last checked'}.`;
}

/** Requests turned away at the door. They say nothing is wrong with Aegis. */
const refusals = new Map([
  ['unauthenticated', 'Missing or invalid credential'],
  ['sign_in_failed', 'Failed sign-in'],
  ['rate_limited', 'Over the rate limit'],
  ['overloaded', 'Aegis was busy'],
  ['body_refused', 'Unreadable or too large'],
  ['invalid_host', 'Wrong address'],
]);

/** Something Aegis should have done and could not. */
const faults = new Map([
  ['storage_unavailable', 'Database not reached'],
  ['commit_uncertain', 'Write not confirmed by the database'],
  ['policy_unavailable', 'No usable policy'],
  ['rejection_not_logged', 'Refusal left no evidence'],
  ['completion_unwritten', 'Result not recorded'],
  ['dispatch_refused', 'Dispatch closed or too late, not sent'],
  ['sweep_failed', 'Cleanup of old calls failed'],
  ['token_unverifiable', 'Provider token could not be checked'],
  ['unexpected_permit', 'Permit stopped by a safety check'],
  ['notification_failed', 'Message about a review not delivered yet'],
  ['notification_missed', 'Review ended and nobody was told'],
]);

function Counters({ counters }: { counters: Health['counters'] }) {
  const refused = [...refusals].flatMap(([name, label]) => {
    const count = counters[name];
    return count === undefined ? [] : [{ name, label, count }];
  });
  // A counter this page does not know is shown under its own name, never hidden. What
  // became unknown is not a fault of Aegis, and stands on the side of the target.
  const failed = Object.entries(counters)
    .filter(([name, count]) => !refusals.has(name) && name !== 'outcome_unknown' && count > 0)
    .map(([name, count]) => ({ name, label: faults.get(name) ?? name, count }));
  return (
    <>
      <Section title="Refused before a decision">
        <Facts wide>
          {refused.map(({ name, label, count }) => (
            <Fact key={name} label={label}>
              {count}
            </Fact>
          ))}
        </Facts>
        <p className="muted">These counts start again at zero when Aegis restarts.</p>
      </Section>
      <Section title="Faults">
        {failed.length === 0 ? (
          <p className="muted">None since Aegis started.</p>
        ) : (
          <Facts wide>
            {failed.map(({ name, label, count }) => (
              <Fact key={name} label={label}>
                <strong>{count}</strong>
              </Fact>
            ))}
          </Facts>
        )}
        {failed.length === 0 ? null : (
          <p className="muted">These counts start again at zero too.</p>
        )}
      </Section>
    </>
  );
}

const milliseconds = new Intl.NumberFormat('en', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

/** Aegis works out the percentiles from the newest calls only. */
const NEWEST = 2048;

function Latency({ latency }: { latency: Health['latency_ms'] }) {
  if (latency.samples === 0)
    return <p className="muted">No call has finished since Aegis started.</p>;
  return (
    <>
      <table className="grid latency" role="table">
        <caption>
          Milliseconds, over {latency.samples} {latency.samples === 1 ? 'call' : 'calls'} since
          Aegis started
          {latency.samples > NEWEST
            ? `. Each line covers its newest ${String(NEWEST)} at most`
            : ''}
        </caption>
        <thead role="rowgroup">
          <tr role="row">
            <th role="columnheader" scope="col">
              Where the time went
            </th>
            <th role="columnheader" scope="col" className="num">
              Half within
            </th>
            <th role="columnheader" scope="col" className="num">
              95% within
            </th>
            <th role="columnheader" scope="col" className="num">
              99% within
            </th>
          </tr>
        </thead>
        <tbody role="rowgroup">
          <LatencyRow label="Aegis itself" values={latency.gateway} />
          <LatencyRow label="Waiting for the target" values={latency.target} />
        </tbody>
      </table>
    </>
  );
}

function LatencyRow({ label, values }: { label: string; values: Percentiles }) {
  const name = (
    <th role="rowheader" scope="row">
      {label}
    </th>
  );
  // Aegis answers zeros for a part that no call has reached yet.
  if (values.p99 === 0) {
    return (
      <tr role="row">
        {name}
        <td role="cell" colSpan={3} aria-colspan={3} className="num">
          No call yet
        </td>
      </tr>
    );
  }
  return (
    <tr role="row">
      {name}
      <td role="cell" className="num">
        {milliseconds.format(values.p50)}
      </td>
      <td role="cell" className="num">
        {milliseconds.format(values.p95)}
      </td>
      <td role="cell" className="num">
        {milliseconds.format(values.p99)}
      </td>
    </tr>
  );
}
