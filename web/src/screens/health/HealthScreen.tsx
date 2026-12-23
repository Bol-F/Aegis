import type { Health, Percentiles } from '../../api/types.ts';
import { Fact, Facts } from '../../components/Facts.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { Verification } from '../../components/Verification.tsx';
import { visible } from '../../components/visible.ts';
import { useServerNow } from '../../connection.ts';
import { reasonText, toolSetText } from '../../labels.ts';
import { useResource } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi } from '../../session.tsx';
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
      section="Operations / Health"
      heading="Health"
      lead={
        <p>Whether Aegis can serve, whether its evidence is current, and what is unresolved.</p>
      }
    >
      {/* Unreachable, stale and verified are three different facts. */}
      <StaleNotice error={health.data ? health.error : null} loadedAt={health.loadedAt} />
      {health.data ? (
        <HealthDetail health={health.data} reachable={!health.error} />
      ) : health.error ? (
        <LoadError error={health.error} onRetry={() => void health.refresh()} />
      ) : (
        <Loading what="health" />
      )}
    </Page>
  );
}

const dispatchStates = new Map<string, [title: string, detail: string]>([
  ['open', ['Open', 'Permitted calls can reach their targets.']],
  [
    'awaiting_checkpoint',
    [
      'Waiting for the verifier',
      'No call leaves Aegis until the independent verifier confirms the evidence. Denials still work.',
    ],
  ],
  [
    'frozen',
    [
      'Frozen',
      'The verifier found a mismatch. No call leaves Aegis until an operator clears this offline.',
    ],
  ],
  ['disabled', ['Disabled', 'No connector is active, so no call leaves Aegis.']],
]);

/** A newer server may send a status that this page does not know. */
function dispatchText(status: string): [title: string, detail: string] {
  return (
    dispatchStates.get(status) ?? [
      visible(status),
      'This page does not know this status. Do not assume that calls reach their targets.',
    ]
  );
}

function HealthDetail({ health, reachable }: { health: Health; reachable: boolean }) {
  const now = useServerNow();
  const [dispatchTitle, dispatchDetail] = dispatchText(health.dispatch.status);
  const { last_event_at: lastEvent } = health.evidence;
  return (
    <>
      {health.calls.unknown > 0 ? (
        <Notice
          tone="alarm"
          title={
            health.calls.unknown === 1
              ? '1 call has an unknown effect'
              : `${String(health.calls.unknown)} calls have an unknown effect`
          }
        >
          <p>
            Do not retry. Find the call in the <Link to={paths.events()}>events</Link>, where its
            outcome reads “Effect unknown”. An operator must look up its receipt at the target and
            record the outcome there.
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
      <div className="health-columns">
        <Section title="Service">
          <Facts>
            <Fact label="Connection">
              {reachable ? 'This page reaches Aegis' : <strong>Unreachable</strong>}
            </Fact>
            <Fact label="Readiness">
              {health.ready ? 'Ready' : <strong>Not ready. New calls fail.</strong>}
            </Fact>
            <Fact label="Dispatch">
              <strong>{dispatchTitle}</strong>
              <span className="fact-note">{dispatchDetail}</span>
              {health.dispatch.since === null ? null : (
                <span className="fact-note">
                  Since <DateTime value={health.dispatch.since} />
                </span>
              )}
              {health.dispatch.reason === null ? null : (
                <span className="fact-note">
                  Reason <Code>{health.dispatch.reason}</Code>
                  {reasonText(health.dispatch.reason) === null
                    ? null
                    : `. ${reasonText(health.dispatch.reason) ?? ''}`}
                </span>
              )}
            </Fact>
            <Fact label="Started">
              <DateTime value={health.started_at} />
              <span className="fact-note">{age(now - toMillis(health.started_at))} ago</span>
            </Fact>
          </Facts>
        </Section>
        <Section title="Evidence">
          <Facts>
            <Fact label="Last sequence">
              <span className="time">{health.evidence.last_seq}</span>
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
            <Fact label="Independent check">
              <Verification value={health.evidence.verification} />
            </Fact>
          </Facts>
        </Section>
        <div>
          <Section title="Unresolved calls">
            <Facts>
              <Fact label="Effect unknown">{health.calls.unknown}</Fact>
              <Fact label="Dispatch reserved, no result yet">{health.calls.dispatching}</Fact>
              <Fact label="Waiting for review">{health.calls.pending_review}</Fact>
            </Facts>
          </Section>
          <Counters counters={health.counters} />
        </div>
        <Section title="Time per call">
          <Latency latency={health.latency_ms} />
        </Section>
      </div>
    </>
  );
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
  ['outcome_unknown', 'Call ended with an unknown effect'],
  ['dispatch_refused', 'Dispatch closed or too late, not sent'],
  ['sweep_failed', 'Cleanup of old calls failed'],
  ['token_unverifiable', 'Provider token could not be checked'],
  ['unexpected_permit', 'Permit stopped by a safety check'],
]);

function Counters({ counters }: { counters: Health['counters'] }) {
  const refused = [...refusals].flatMap(([name, label]) => {
    const count = counters[name];
    return count === undefined ? [] : [{ name, label, count }];
  });
  // A counter this page does not know is shown under its own name, never hidden.
  const failed = Object.entries(counters)
    .filter(([name, count]) => !refusals.has(name) && count > 0)
    .map(([name, count]) => ({ name, label: faults.get(name) ?? name, count }));
  return (
    <>
      <Section title="Refused before a decision">
        <Facts>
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
          <Facts>
            {failed.map(({ name, label, count }) => (
              <Fact key={name} label={label}>
                <strong>{count}</strong>
              </Fact>
            ))}
          </Facts>
        )}
      </Section>
    </>
  );
}

const milliseconds = new Intl.NumberFormat('en', {
  minimumFractionDigits: 1,
  maximumFractionDigits: 1,
});

function Latency({ latency }: { latency: Health['latency_ms'] }) {
  if (latency.samples === 0)
    return <p className="muted">No call has finished since Aegis started.</p>;
  return (
    <>
      <table className="grid latency" role="table">
        <caption>
          Milliseconds, over {latency.samples} {latency.samples === 1 ? 'call' : 'calls'} since
          Aegis started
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
  return (
    <tr role="row">
      <th role="rowheader" scope="row">
        {label}
      </th>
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
