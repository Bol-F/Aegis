import type { CallDetail } from '../../api/types.ts';
import { useAnnounceChange } from '../../components/Announcer.tsx';
import { CopyButton } from '../../components/CopyButton.tsx';
import { Decision } from '../../components/Decision.tsx';
import { EvidenceLedger } from '../../components/EvidenceLedger.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { useFocusRescue } from '../../components/focus.ts';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { answer, fieldLabel, fieldValue, outcomeLabel, shortId, toolWords } from '../../labels.ts';
import { useResource } from '../../resource.ts';
import { BackLink, Link } from '../../router.tsx';
import { canOpen, homePath, paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { PassageView } from './PassageView.tsx';
import { ReconcileForm } from './ReconcileForm.tsx';

const POLL_MS = 2000;

function backLabel(to: string): string {
  if (to.startsWith('/events?')) return 'Back to filtered events';
  if (to.startsWith('/events')) return 'Back to events';
  if (to.startsWith('/overview')) return 'Back to the overview';
  if (to.startsWith('/calls?')) return 'Back to calls by state';
  if (to.startsWith('/approvals/')) return 'Back to the review';
  return 'Back';
}

export function CallScreen({ id }: { id: string }) {
  const api = useApi();
  const me = useMe();
  const call = useResource(
    `call:${id}`,
    (read) => api.call(id, read),
    (data) => (data && outcomeLabel(data.state, data.reason).final ? null : POLL_MS),
  );
  const back = <BackLink fallback={homePath(me) ?? '/'} label={backLabel} />;
  const documentTitle = `Call ${shortId(id)}`;

  if (!call.data) {
    return (
      <Page
        documentTitle={documentTitle}
        back={back}
        heading={
          <>
            Call <Code>{shortId(id)}</Code>
          </>
        }
      >
        {call.error ? (
          <LoadError error={call.error} onRetry={() => void call.refresh()} />
        ) : (
          <Loading what="this call" />
        )}
      </Page>
    );
  }

  const data = call.data;
  return (
    <Page
      documentTitle={documentTitle}
      back={back}
      heading={<Attempt call={data} />}
      lead={<Answer call={data} />}
    >
      <StaleNotice error={call.error} loadedAt={call.loadedAt} />
      {data.verification.status === 'mismatch' ? (
        <Notice tone="bad" title="This record and its signed evidence do not agree">
          <p>
            Something was changed after it was signed, or the independent verifier found a
            contradiction. Do not rely on this page. Tell the person who runs Aegis.
          </p>
        </Notice>
      ) : null}
      <NextStep call={data} onChanged={call.replace} />
      <PassageView call={data} />
      <div className="call-columns">
        <EvidenceLedger call={data} />
        <CallFacts call={data} />
      </div>
    </Page>
  );
}

/** Whether it happened. A poll can change this, so a change is also said. */
function Answer({ call }: { call: CallDetail }) {
  const { short, detail } = answer(call);
  useAnnounceChange(`${short} ${detail}`);
  return (
    <p className="answer" data-form={outcomeLabel(call.state, call.reason).form}>
      <strong>{short}</strong> {detail}
    </p>
  );
}

/** What someone has to do before this call can go on, and who. */
function NextStep({
  call,
  onChanged,
}: {
  call: CallDetail;
  onChanged: (call: CallDetail) => void;
}) {
  const me = useMe();
  const settle = call.can_reconcile && me.features.includes('reconcile');
  // The form goes away once the outcome is recorded, here or by someone else.
  const region = useFocusRescue(!settle, () => document.querySelector<HTMLElement>('h1'));
  return (
    <div className="next-step" {...region}>
      {call.state === 'unknown' ? (
        <div className="now">
          <Notice tone="alarm" title="Effect unknown · do not retry">
            <p>
              Sending this again could repeat the change. Aegis blocks new changes to{' '}
              <Text>{call.resource}</Text> until {settle ? 'you record' : 'an operator records'}{' '}
              what happened.
            </p>
          </Notice>
          {settle ? (
            <ReconcileForm call={call} onChanged={onChanged} />
          ) : (
            <p>
              <strong>Needs an operator.</strong> An operator finds the receipt at the target and
              records here what it shows.
            </p>
          )}
        </div>
      ) : null}
      {call.state === 'pending' ? (
        <Notice title="Needs a reviewer">
          <p>Aegis sends nothing before someone approves this request.</p>
          {call.approval_id !== null && canOpen('approval', me) ? (
            <Link className="button" to={paths.approval(call.approval_id)}>
              Open the review
            </Link>
          ) : null}
        </Notice>
      ) : null}
      {call.state === 'approved' ? (
        <Notice title="Waits for the agent">
          <p>
            Only the agent can use the approval, by sending the same request again before it
            expires. Nobody else has to act.
          </p>
        </Notice>
      ) : null}
    </div>
  );
}

/** triage-bot tried to close INC-1042 */
function Attempt({ call }: { call: CallDetail }) {
  const words = toolWords(call.tool);
  return (
    <>
      <Text>{call.agent}</Text> tried to {words ? words.verb : 'run'}{' '}
      {words ? null : (
        <>
          <Text>{call.tool}</Text> on{' '}
        </>
      )}
      <Text>{call.resource}</Text>
    </>
  );
}

function CallFacts({ call }: { call: CallDetail }) {
  const me = useMe();
  return (
    <Section title="Recorded facts">
      <Facts>
        <Fact label="Call ID">
          <Code>{call.call_id}</Code>
          <CopyButton value={call.call_id} label="Copy full call ID" />
        </Fact>
        <Fact label="Received">
          <DateTime value={call.created_at} precise />
        </Fact>
        <Fact label="Agent">
          {canOpen('agents', me) ? (
            <Link to={paths.agent(call.agent_id)}>
              <Text>{call.agent}</Text>
            </Link>
          ) : (
            <Text>{call.agent}</Text>
          )}
        </Fact>
        <Fact label="Owner">
          <Text>{call.owner}</Text>
        </Fact>
        <Fact label="Action">
          <Code>{call.tool}</Code> ({call.effect})
        </Fact>
        <Fact label="Destination">
          <Code>{call.integration_id}</Code>, revision {call.integration_revision}
        </Fact>
        <Fact label="Resource">
          <Text>{call.resource}</Text>
        </Fact>
        {Object.entries(call.safe_summary)
          .filter(([, value]) => value !== call.resource)
          .map(([name, value]) => (
            <Fact key={name} label={fieldLabel(name)}>
              <Text>{fieldValue(value)}</Text>
            </Fact>
          ))}
        <Fact label="Recorded decision">
          <Decision value={call.decision} />
        </Fact>
        <Fact label="Policy">
          {canOpen('policies', me) ? (
            <Link to={paths.policy(call.policy_revision)}>
              View policy revision <Code>{call.policy_revision}</Code>
            </Link>
          ) : (
            <Code>{call.policy_revision}</Code>
          )}
        </Fact>
        <Fact label="Matched rules">
          {call.matched_rules.length === 0
            ? 'None'
            : call.matched_rules.map((rule) => (
                <span key={rule} className="listed">
                  <Code>{rule}</Code>
                </span>
              ))}
        </Fact>
        <Fact label="Dispatches">{call.dispatch_reserved ? '1 reserved' : '0'}</Fact>
        <Fact label="Target receipt">
          {call.target_receipt_ref === null ? 'None' : <Code>{call.target_receipt_ref}</Code>}
        </Fact>
        {call.reconciliation ? (
          <Fact label="Settled by">
            <Text>{call.reconciliation.by}</Text>, <DateTime value={call.reconciliation.at} />,
            receipt <Code>{call.reconciliation.receipt_ref}</Code>
          </Fact>
        ) : null}
        {call.approval_id === null ? null : (
          <Fact label="Review">
            {canOpen('approval', me) ? (
              <Link to={paths.approval(call.approval_id)}>View the review</Link>
            ) : (
              <Code>{call.approval_id}</Code>
            )}
          </Fact>
        )}
        <Fact label="Finished">
          {call.completed_at === null ? (
            'Not finished'
          ) : (
            <DateTime value={call.completed_at} precise />
          )}
        </Fact>
        <Fact label="Request ID">
          <Code>{call.request_id}</Code>
        </Fact>
        <Fact label="Credential ID">
          <Code>{call.credential_id}</Code>
        </Fact>
      </Facts>
    </Section>
  );
}
