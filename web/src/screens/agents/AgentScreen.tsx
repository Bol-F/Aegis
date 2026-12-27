import { useRef, useState } from 'react';
import type { Agent, IssuedCredential } from '../../api/types.ts';
import { CHECK_MS } from '../../check.ts';
import { useAnnounceChange } from '../../components/Announcer.tsx';
import { Button } from '../../components/Button.tsx';
import { Decision } from '../../components/Decision.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { BeforeGate, BehindGate, gateOf } from '../../components/Gate.tsx';
import { Icon } from '../../components/Icon.tsx';
import type { IconName } from '../../components/icons.ts';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page, PageState, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { UnknownOf } from '../../components/UnknownOf.tsx';
import { useServerNow } from '../../connection.ts';
import { endsSoon, operatorEnd, works } from '../../credentials.ts';
import { reasonText, toolWords } from '../../labels.ts';
import { useResource } from '../../resource.ts';
import { BackLink, Link } from '../../router.tsx';
import { canOpen, paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { age, toMillis } from '../../time.ts';
import { AgentStatus } from './AgentStatus.tsx';
import { ChangeOwner, ChangeStatus, RotateCredential, type ActionProps } from './AgentActions.tsx';
import { RequestExample } from './RequestExample.tsx';
import { TokenDialog } from './TokenDialog.tsx';

type OpenAction = 'rotate' | 'status' | 'owner' | null;

export function AgentScreen({ id }: { id: string }) {
  const api = useApi();
  const agent = useResource(
    `agent:${id}`,
    (read) => api.agent(id, read),
    () => CHECK_MS,
  );
  const back = <BackLink fallback={paths.agents()} />;

  if (!agent.data) {
    return (
      <Page documentTitle="Agent" back={back} heading="Agent">
        {agent.error ? (
          <PageState>
            <LoadError error={agent.error} onRetry={() => void agent.refresh()} />
          </PageState>
        ) : (
          <PageState>
            <Loading what="this agent" />
          </PageState>
        )}
      </Page>
    );
  }
  return (
    <AgentDetail
      agent={agent.data}
      back={back}
      stale={<StaleNotice of={agent} />}
      onRecord={agent.replace}
      reread={agent.reread}
    />
  );
}

interface AgentDetailProps extends Pick<ActionProps, 'agent' | 'onRecord' | 'reread'> {
  back: React.ReactNode;
  stale: React.ReactNode;
}

function AgentDetail({ agent, back, stale, onRecord, reread }: AgentDetailProps) {
  const me = useMe();
  const [open, setOpen] = useState<OpenAction>(null);
  // The token lives only here. Closing the dialog drops it.
  const [issued, setIssued] = useState<IssuedCredential | null>(null);
  const opener = useRef<HTMLButtonElement | null>(null);
  // The page also shows what others change, and its buttons follow.
  useAnnounceChange(agent.status === 'active' ? 'Agent enabled.' : 'Agent disabled.');
  const operator = me.roles.includes('operator');

  const shared: ActionProps = {
    agent,
    returnFocus: opener,
    onRecord,
    reread,
    onClose: () => {
      setOpen(null);
    },
  };

  function action(
    name: Exclude<OpenAction, null>,
    label: string,
    icon: IconName,
    tone: 'plain' | 'risk' = 'plain',
  ) {
    return (
      <Button
        tone={tone}
        icon={icon}
        onClick={(event) => {
          opener.current = event.currentTarget;
          setOpen(name);
        }}
      >
        {label}
      </Button>
    );
  }

  return (
    <Page
      documentTitle="Agent"
      back={back}
      heading={<Text>{agent.name}</Text>}
      note={
        <>
          <p>
            <AgentStatus status={agent.status} /> and owned by <Text>{agent.owner}</Text>
          </p>
          <UnknownOf agent={agent.name} />
          {canOpen('events', me) ? (
            <Link className="more" to={`${paths.events()}?agent=${encodeURIComponent(agent.name)}`}>
              See its calls
              <Icon name="more" />
            </Link>
          ) : null}
        </>
      }
      actions={
        operator ? (
          <>
            {action('owner', 'Change owner', 'owner')}
            {action('rotate', 'Rotate credential', 'credential')}
            {agent.status === 'active'
              ? action('status', 'Disable agent', 'deny', 'risk')
              : action('status', 'Enable agent', 'enable')}
          </>
        ) : null
      }
    >
      {stale}
      {agent.status === 'disabled' ? (
        <Notice tone="warn" title="This agent is disabled">
          <p>Aegis denies everything it asks for, whatever the policy says.</p>
        </Notice>
      ) : null}
      <div className="gate-view">
        <div className="sides gate-page">
          <Section title="What the active policy decides">
            <AccessTable agent={agent} />
          </Section>
          <div className="gate-more">
            <details className="disclosure">
              <summary>How the agent sends a request</summary>
              <RequestExample />
            </details>
          </div>
          <div className="gate-facts">
            <Section title="Credentials">
              <CredentialList agent={agent} />
            </Section>
            <Section title="Identity">
              <Facts>
                <Fact label="Last call">
                  {agent.last_call_at === null ? 'Never' : <DateTime value={agent.last_call_at} />}
                </Fact>
                <Fact label="Registered">
                  <DateTime value={agent.created_at} />
                </Fact>
                <Fact label="Credential epoch">
                  {agent.epoch}
                  <span className="fact-note">each rotation adds one</span>
                </Fact>
                <Fact label="Agent ID">
                  <Code>{agent.id}</Code>
                </Fact>
              </Facts>
            </Section>
          </div>
        </div>
      </div>
      {open === 'rotate' ? (
        <RotateCredential
          {...shared}
          onIssued={(credential) => {
            setOpen(null);
            setIssued(credential);
            onRecord(credential.agent);
          }}
        />
      ) : null}
      {open === 'status' ? <ChangeStatus {...shared} /> : null}
      {open === 'owner' ? <ChangeOwner {...shared} /> : null}
      {issued ? (
        <TokenDialog
          issued={issued}
          returnFocus={opener}
          onClose={() => {
            setIssued(null);
          }}
        />
      ) : null}
    </Page>
  );
}

function AccessTable({ agent }: { agent: Agent }) {
  if (agent.access.length === 0) {
    return <p className="muted">No integration offers a tool yet.</p>;
  }
  return (
    <table className="grid feed gates access" role="table">
      <caption className="visually-hidden">Decision for each registered tool</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col" className="cell-first">
            Tool
          </th>
          <th role="columnheader" scope="col" className="cell-why">
            Why
          </th>
          <th role="columnheader" scope="col" className="cell-gate">
            Decision
          </th>
          <th role="columnheader" scope="col" className="cell-outcome">
            Target
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {agent.access.map((entry) => {
          const gate = gateOf(entry.verdict.decision);
          const words = toolWords(entry.tool);
          return (
            <tr key={`${entry.integration}/${entry.tool}`} role="row">
              <td role="cell" className="cell-first">
                {words?.operation ?? <Text>{entry.tool}</Text>}
                {words ? (
                  <span className="cell-note">
                    <Code>{entry.tool}</Code>
                  </span>
                ) : null}
              </td>
              <td role="cell" className="cell-why">
                <Verdict verdict={entry.verdict} />
                {entry.depends_on_request ? (
                  <span className="cell-note">
                    At most this. A condition or a limit gives some requests less.
                  </span>
                ) : null}
              </td>
              <td role="cell" className="cell-gate">
                <BeforeGate gate={gate}>
                  <Decision value={entry.verdict.decision} />
                </BeforeGate>
              </td>
              <td role="cell" className="cell-outcome">
                <BehindGate gate={gate} place>
                  <Text>{entry.integration}</Text>
                </BehindGate>
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

/** The words first. The names that the policy uses stay beside them. */
function Verdict({ verdict }: { verdict: Agent['access'][number]['verdict'] }) {
  const text = reasonText(verdict.reason);
  if (verdict.rule === null) {
    return (
      <>
        {text ?? 'No rule decides this.'}
        <span className="cell-note">
          Reason <Code>{verdict.reason}</Code>
        </span>
      </>
    );
  }
  return (
    <>
      {text ?? (
        <>
          The rule <Code>{verdict.rule}</Code> says so.
        </>
      )}
      <span className="cell-note">
        {text === null ? 'Reason ' : 'Rule '}
        <Code>{text === null ? verdict.reason : verdict.rule}</Code>
        {text === null ? null : (
          <>
            , reason <Code>{verdict.reason}</Code>
          </>
        )}
      </span>
    </>
  );
}

const credentialKinds = { rest_token: 'REST token', mcp_client: 'MCP client' };
const credentialStates = { active: 'Active', expired: 'Expired', revoked: 'Revoked' };

/** A token runs out between two answers. */
function stateNow(credential: Agent['credentials'][number], now: number) {
  return credential.state === 'active' && !works(credential, now) ? 'expired' : credential.state;
}

function CredentialList({ agent }: { agent: Agent }) {
  const now = useServerNow();
  if (agent.credentials.length === 0) {
    return <p className="muted">This agent has no credential, so it cannot sign in.</p>;
  }
  return (
    <ul className="credentials">
      {agent.credentials.map((credential) => {
        const state = stateNow(credential, now);
        return (
          <li key={credential.id} data-state={state}>
            <Icon name={credential.kind === 'mcp_client' ? 'mcp' : 'credential'} />
            <p>
              <strong>{credentialKinds[credential.kind]}</strong>
              <span className="credential-state">{credentialStates[state]}</span>
            </p>
            <p className="cell-note">
              {credential.kind === 'mcp_client' ? 'Client ID' : 'Key ID'}{' '}
              <Code>{credential.hint}</Code>
            </p>
            <p className="cell-note">
              {credential.expires_at === null ? (
                'The identity provider sets how long it works.'
              ) : (
                <>
                  {state === 'expired'
                    ? 'Expired '
                    : state === 'revoked'
                      ? 'Would have worked until '
                      : 'Expires '}
                  <DateTime value={credential.expires_at} />
                  {works(credential, now) ? (
                    <>
                      , {age(toMillis(credential.expires_at) - now)} left
                      {endsSoon(operatorEnd(credential) ?? credential.expires_at, now) ? (
                        <span className="badge" data-tone="warn">
                          Ends soon
                        </span>
                      ) : null}
                    </>
                  ) : null}
                </>
              )}
            </p>
            {credential.renewable_until !== null && works(credential, now) ? (
              <p className="cell-note">
                The agent may renew it until <DateTime value={credential.renewable_until} />
              </p>
            ) : null}
          </li>
        );
      })}
    </ul>
  );
}
