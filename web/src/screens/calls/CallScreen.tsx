import { use, useEffect, useState } from 'react';
import type { CallDetail } from '../../api/types.ts';
import { CHECK_MS } from '../../check.ts';
import { useAnnounceChange } from '../../components/Announcer.tsx';
import { CopyButton } from '../../components/CopyButton.tsx';
import { Decision } from '../../components/Decision.tsx';
import { EvidenceLedger } from '../../components/EvidenceLedger.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { useFocusRescue, useLeavingFocus } from '../../components/focus.ts';
import { Icon } from '../../components/Icon.tsx';
import type { IconName } from '../../components/icons.ts';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { OutcomeGlyph } from '../../components/Outcome.tsx';
import { Page, PagePlaceContext, PageState, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import {
  answer,
  fieldLabel,
  fieldValue,
  outcomeLabel,
  shortId,
  toolWords,
  verdict,
} from '../../labels.ts';
import { useResource } from '../../resource.ts';
import { BackLink, Link } from '../../router.tsx';
import { canOpen, homePath, paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { useUnknownEffects } from '../../UnknownWatch.tsx';
import { PassageView } from './PassageView.tsx';
import {
  OwnRecord,
  ReconcileForm,
  Unanswered,
  type OwnAttempt,
  type ReconcileFormProps,
} from './ReconcileForm.tsx';

const POLL_MS = 2000;

export function CallScreen({ id }: { id: string }) {
  const api = useApi();
  const me = useMe();
  const call = useResource(
    `call:${id}`,
    (read) => api.call(id, read),
    // The verifier can still find something about a call that ended.
    (data) => (data && outcomeLabel(data.state, data.reason).final ? CHECK_MS : POLL_MS),
  );
  const back = (
    <BackLink fallback={canOpen('events', me) ? paths.events() : (homePath(me) ?? '/')} />
  );
  const documentTitle = `Call ${shortId(id)}`;
  const part = use(PagePlaceContext) === 'beside' ? 'This call' : 'This page';
  useSettled(call.data);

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
          <PageState>
            <LoadError error={call.error} onRetry={() => void call.refresh()} />
          </PageState>
        ) : (
          <PageState>
            <Loading what="this call" />
          </PageState>
        )}
      </Page>
    );
  }

  const data = call.data;
  return (
    <Page
      documentTitle={documentTitle}
      back={back}
      heading={
        <>
          <Verdict call={data} /> <Attempt call={data} />
        </>
      }
      lead={<Answer call={data} />}
    >
      <StaleNotice key={part} of={call} what={part} />
      {data.verification.status === 'mismatch' ? (
        <Notice tone="bad" title="This record and its signed evidence do not agree">
          <p>
            Something was changed after it was signed, or the independent verifier found a
            contradiction. Do not rely on this page. Tell the person who runs Aegis.
          </p>
        </Notice>
      ) : null}
      <NextStep call={data} onChanged={call.replace} reread={call.reread} />
      <PassageView call={data} />
      <div className="call-columns">
        <EvidenceLedger call={data} />
        <CallFacts call={data} />
      </div>
    </Page>
  );
}

/** The list of unknown effects learns at once that this call left it. */
function useSettled(call: CallDetail | undefined): void {
  const { data, reread } = useUnknownEffects().effects;
  const listed = data?.items.some((each) => each.call_id === call?.call_id) ?? false;
  const left = listed && call !== undefined && call.state !== 'unknown';
  useEffect(() => {
    if (left) void reread({ background: true });
  }, [left, reread]);
}

/** If Aegis or a reviewer ended the call, its title has the sign of that decision. */
const ruledIcons: Readonly<Partial<Record<string, IconName>>> = {
  denied: 'deny',
  pending: 'review',
  rejected: 'rejected',
  expired: 'expired',
  invalidated: 'invalidated',
};

/** Where the call stands, in the words of the list that led here. */
function Verdict({ call }: { call: CallDetail }) {
  const { form } = outcomeLabel(call.state, call.reason);
  const ruled = ruledIcons[call.state];
  return (
    <span className="verdict" data-form={form} data-ruled={ruled}>
      {ruled === undefined ? <OutcomeGlyph form={form} /> : <Icon name={ruled} />}
      <span>
        {verdict(call)}
        <span className="visually-hidden">: </span>
      </span>
    </span>
  );
}

/** Whether it happened, and how that is known. A poll can change it, so a change is also said. */
function Answer({ call }: { call: CallDetail }) {
  const { short, detail } = answer(call);
  useAnnounceChange(`${short} ${detail}`);
  return (
    <p className="answer">
      <strong>{short}</strong> {detail}
    </p>
  );
}

/** What someone has to do before this call can go on, and who. */
function NextStep({ call, onChanged, reread }: Omit<ReconcileFormProps, 'onAttempt'>) {
  const me = useMe();
  // Kept here, because the form goes away when someone else settles the call.
  const [attempt, setAttempt] = useState<OwnAttempt | null>(null);
  const settle = call.can_reconcile && me.features.includes('reconcile');
  // The form goes away once the outcome is recorded, here or by someone else.
  const region = useFocusRescue(!settle, () =>
    document.querySelector<HTMLElement>('.call-view .page-heading'),
  );
  return (
    <div className="next-step" {...region}>
      {attempt !== null && call.reconciliation !== null ? (
        <OwnRecord attempt={attempt} stored={call.reconciliation} />
      ) : null}
      {call.state === 'unknown' ? (
        <div className="now">
          {settle ? (
            <ReconcileForm
              call={call}
              onChanged={onChanged}
              reread={reread}
              onAttempt={setAttempt}
            />
          ) : (
            <Section title="Needs an operator" actions={<Unanswered call={call} />}>
              <p>
                Sending this again could repeat the change. Aegis blocks new changes to{' '}
                <Text>{call.resource}</Text> until an operator finds the receipt at the target and
                records here what it shows.
              </p>
            </Section>
          )}
        </div>
      ) : null}
      {call.state === 'pending' ? <NeedsReviewer approvalId={call.approval_id} /> : null}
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

function NeedsReviewer({ approvalId }: { approvalId: string | null }) {
  const me = useMe();
  // It goes away when someone decides, wherever the keyboard is then.
  const region = useLeavingFocus<HTMLDivElement>();
  return (
    <div ref={region}>
      <Notice title="Needs a reviewer">
        <p>Aegis sends nothing before someone approves this request.</p>
        {approvalId !== null && canOpen('approval', me) ? (
          <Link className="button" to={paths.approval(approvalId)}>
            Open the review
          </Link>
        ) : null}
      </Notice>
    </div>
  );
}

/** triage-bot tried to close INC-1042 */
function Attempt({ call }: { call: CallDetail }) {
  const words = toolWords(call.tool);
  return (
    <span className="attempt">
      <Text>{call.agent}</Text> tried to {words ? words.verb : 'run'}{' '}
      {words ? null : (
        <>
          <Text>{call.tool}</Text> on{' '}
        </>
      )}
      <Text>{call.resource}</Text>
    </span>
  );
}

function CallFacts({ call }: { call: CallDetail }) {
  const me = useMe();
  return (
    <Section title="Recorded facts">
      <Facts>
        <Fact label="Call ID">
          <span className="with-copy">
            <Code>{call.call_id}</Code>
            <CopyButton value={call.call_id} label="Copy full call ID" compact />
          </span>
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
          {call.decision === 'allow' && call.approval_id !== null ? ' after a review' : null}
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
        <Fact label="Receipt in the target’s answer">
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
        <End call={call} />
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

/** When the call ended. For a settled call that is the time of the record, shown with it. */
function End({ call }: { call: CallDetail }) {
  if (call.state === 'unknown' || call.state === 'reconciled') {
    const lost = call.events.find((event) => event.kind === 'call.unknown');
    return (
      <Fact label="Effect became unknown">
        {lost === undefined ? 'Not recorded' : <DateTime value={lost.at} precise />}
      </Fact>
    );
  }
  return (
    <Fact label="Finished">
      {call.completed_at !== null ? (
        <DateTime value={call.completed_at} precise />
      ) : outcomeLabel(call.state, call.reason).final ? (
        // Aegis stores the end of a review that ran out a few seconds later.
        'Not recorded yet'
      ) : (
        'Not finished'
      )}
    </Fact>
  );
}
