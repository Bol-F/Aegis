import { useEffect, useRef, useState } from 'react';
import type { DryRunCall, ExaminedCalls, PolicyDryRun } from '../../api/types.ts';
import { useAnnounce } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { ActionError, Notice } from '../../components/Notice.tsx';
import { Outcome } from '../../components/Outcome.tsx';
import { Section } from '../../components/Page.tsx';
import { Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { visible } from '../../components/visible.ts';
import { Link } from '../../router.tsx';
import { paths } from '../../routes.ts';
import { useApi } from '../../session.tsx';
import { BeforeAfter } from './PolicyChanges.tsx';

/** How calls that agents really made would be decided under the draft. */
export function DryRun({ document }: { document: string }) {
  const api = useApi();
  const announce = useAnnounce();
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<PolicyDryRun | null>(null);
  const [failure, setFailure] = useState<unknown>(null);
  const heading = useRef<HTMLHeadingElement>(null);

  // The button that was pressed is gone once the result is there.
  useEffect(() => {
    if (result) heading.current?.focus();
  }, [result]);

  async function run() {
    setBusy(true);
    setFailure(null);
    try {
      setResult(await api.dryRunPolicy(document));
      announce('Dry run ready.');
    } catch (error) {
      setFailure(error);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Section
      title={result ? 'How recent calls would be decided' : 'Dry run'}
      headingRef={heading}
      actions={
        result ? null : (
          <Button busy={busy} onClick={() => void run()}>
            {busy ? 'Trying recent calls' : 'Try recent calls'}
          </Button>
        )
      }
    >
      {failure ? <ActionError error={failure} /> : null}
      {result ? (
        <Result result={result} />
      ) : (
        <p className="muted">
          Shows how calls that agents already made would be decided under this draft. It sends
          nothing and changes nothing.
        </p>
      )}
    </Section>
  );
}

const inCalls = (count: number) => `${String(count)} ${count === 1 ? 'call' : 'calls'}`;

function Result({ result }: { result: PolicyDryRun }) {
  const { examined } = result;
  if (!result.valid) {
    return (
      <Notice title="This draft cannot be tried any more">
        <p>Something that it names has changed. Preview the changes again to see what.</p>
      </Notice>
    );
  }
  if (examined.length === 0) {
    return <p>No agent is affected, so there is nothing to try.</p>;
  }
  const tried = examined.reduce((sum, each) => sum + each.calls, 0);
  const cut = examined.some((each) => each.older);
  const get = (count: number) => `${String(count)} ${count === 1 ? 'gets' : 'get'}`;
  return (
    <>
      {tried === 0 ? (
        <p>
          {cut
            ? 'Aegis found no call among the newest ones that this draft affects.'
            : 'Agents have not made any call yet that this draft affects.'}
        </p>
      ) : (
        <p>
          {inCalls(tried)} under {visible(result.compared_with.revision)} and under this draft:{' '}
          <strong>
            {result.wider + result.stricter === 0
              ? 'no decision differs.'
              : `${get(result.wider)} more, ${get(result.stricter)} less, ${get(result.same)} the same.`}
          </strong>
        </p>
      )}
      <Examined examined={examined} />
      <p className="muted">
        A limit counts the calls that were really made.{' '}
        {cut
          ? 'Older calls, and those that no agent has made yet, are not covered.'
          : 'Calls that no agent has made yet are not covered.'}
      </p>
      {result.calls.length === 0 ? null : (
        <ul className="decision-changes">
          {result.calls.map((call) => (
            <DryRunEntry key={call.call_id} call={call} />
          ))}
        </ul>
      )}
      {result.omitted === 0 ? null : (
        <p className="muted">{inCalls(result.omitted)} more would be decided differently.</p>
      )}
    </>
  );
}

/** A few lines are read at a glance. */
const FEW = 4;

/** Each agent and tool has its own period, because a busy one makes more calls. */
function Examined({ examined }: { examined: ExaminedCalls[] }) {
  const list = (
    <ul className="dry-run-examined">
      {examined.map((each) => (
        <li key={`${each.agent}/${each.integration}/${each.tool}`}>
          <Text>{each.agent}</Text> using <Text>{each.tool}</Text> on{' '}
          <Text>{each.integration}</Text>:{' '}
          {each.since === null ? (
            each.older ? (
              'none of its newest calls, older ones were not tried'
            ) : (
              'no call yet'
            )
          ) : (
            <>
              {each.older ? 'the newest ' : each.calls === 1 ? 'only ' : 'all '}
              {inCalls(each.calls)}, since <DateTime value={each.since} />
            </>
          )}
        </li>
      ))}
    </ul>
  );
  if (examined.length <= FEW) return list;
  return (
    <details className="disclosure">
      <summary>Which calls were tried</summary>
      {list}
    </details>
  );
}

function DryRunEntry({ call }: { call: DryRunCall }) {
  return (
    <li data-widens={call.widens}>
      <div>
        <p>
          <Link to={paths.call(call.call_id)}>
            <Text>{call.agent}</Text> using <Text>{call.tool}</Text> on <Text>{call.resource}</Text>
          </Link>
        </p>
        <p className="cell-note dry-run-past">
          <DateTime value={call.at} />
          <span>
            Then: <Outcome state={call.state} reason={call.reason} />
            {call.approval_id === null ? null : ' after a review was asked for'}
          </span>
        </p>
      </div>
      <BeforeAfter before={call.before.decision} after={call.after.decision} />
    </li>
  );
}
