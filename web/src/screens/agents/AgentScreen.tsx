import { useRef, useState, type RefObject } from 'react';
import type { Agent, IssuedCredential } from '../../api/types.ts';
import { Button } from '../../components/Button.tsx';
import { Decision } from '../../components/Decision.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { useResource } from '../../resource.ts';
import { BackLink, Link } from '../../router.tsx';
import { canOpen, paths } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { ChangeOwner, ChangeStatus, RotateCredential } from './AgentActions.tsx';
import { TokenDialog } from './TokenDialog.tsx';

type OpenAction = 'rotate' | 'status' | 'owner' | null;

export function AgentScreen({ id }: { id: string }) {
  const api = useApi();
  const agent = useResource(`agent:${id}`, (read) => api.agent(id, read));
  const back = (
    <BackLink
      fallback={paths.agents()}
      label={(to) => (to.startsWith('/calls/') ? 'Back to the call' : 'Back to agents')}
    />
  );

  if (!agent.data) {
    return (
      <Page documentTitle="Agent" section="Configure / Agents" back={back} heading="Agent">
        {agent.error ? (
          <LoadError error={agent.error} onRetry={() => void agent.refresh()} />
        ) : (
          <Loading what="this agent" />
        )}
      </Page>
    );
  }
  return (
    <AgentDetail
      agent={agent.data}
      back={back}
      stale={<StaleNotice error={agent.error} loadedAt={agent.loadedAt} />}
      onRecord={agent.replace}
      onRefresh={agent.refresh}
    />
  );
}

interface AgentDetailProps {
  agent: Agent;
  back: React.ReactNode;
  stale: React.ReactNode;
  onRecord: (agent: Agent) => void;
  onRefresh: () => Promise<void>;
}

function AgentDetail({ agent, back, stale, onRecord, onRefresh }: AgentDetailProps) {
  const me = useMe();
  const [open, setOpen] = useState<OpenAction>(null);
  // The token lives only here. Closing the dialog drops it.
  const [issued, setIssued] = useState<IssuedCredential | null>(null);
  const opener = useRef<HTMLButtonElement | null>(null);
  const operator = me.roles.includes('operator');

  const shared: {
    agent: Agent;
    returnFocus: RefObject<HTMLElement | null>;
    onRecord: (agent: Agent) => void;
    onRefresh: () => Promise<void>;
    onClose: () => void;
  } = {
    agent,
    returnFocus: opener,
    onRecord,
    onRefresh,
    onClose: () => {
      setOpen(null);
    },
  };

  function action(name: Exclude<OpenAction, null>, label: string) {
    return (
      <Button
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
      section="Configure / Agents"
      back={back}
      heading={<Text>{agent.name}</Text>}
      lead={
        <p>
          <strong>{agent.status === 'active' ? 'Active' : 'Disabled'}</strong>, owned by{' '}
          <Text>{agent.owner}</Text>.{' '}
          {canOpen('events', me) ? (
            <Link to={`${paths.events()}?agent=${encodeURIComponent(agent.name)}`}>
              See its calls
            </Link>
          ) : null}
        </p>
      }
      actions={
        operator ? (
          <>
            {action('rotate', 'Rotate credential')}
            {action('owner', 'Change owner')}
            {action('status', agent.status === 'active' ? 'Disable agent' : 'Enable agent')}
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
      <div className="agent-columns">
        <div>
          <Section title="What the active policy decides">
            <AccessTable agent={agent} />
          </Section>
          <Section title="Credentials">
            <CredentialTable agent={agent} />
          </Section>
        </div>
        <Section title="Identity">
          <Facts>
            <Fact label="Owner">
              <Text>{agent.owner}</Text>
            </Fact>
            <Fact label="Registered">
              <DateTime value={agent.created_at} />
            </Fact>
            <Fact label="Last call">
              {agent.last_call_at === null ? 'Never' : <DateTime value={agent.last_call_at} />}
            </Fact>
            <Fact label="Credential epoch">{agent.epoch}</Fact>
            <Fact label="Agent ID">
              <Code>{agent.id}</Code>
            </Fact>
          </Facts>
        </Section>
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
    <table className="grid access" role="table">
      <caption className="visually-hidden">Decision for each registered tool</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col">
            Tool
          </th>
          <th role="columnheader" scope="col">
            Integration
          </th>
          <th role="columnheader" scope="col">
            Decision
          </th>
          <th role="columnheader" scope="col">
            Rule and reason
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {agent.access.map((entry) => (
          <tr key={`${entry.integration}/${entry.tool}`} role="row">
            <td role="cell" className="cell-name">
              <Text>{entry.tool}</Text>
            </td>
            <td role="cell" className="cell-target">
              <Text>{entry.integration}</Text>
            </td>
            <td role="cell" className="cell-status">
              <Decision value={entry.verdict.decision} />
            </td>
            <td role="cell" className="cell-owner">
              {entry.verdict.rule === null ? 'No rule' : <Code>{entry.verdict.rule}</Code>},{' '}
              <Text>{entry.verdict.reason}</Text>
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

const credentialKinds = { rest_token: 'REST token', mcp_client: 'MCP client' };
const credentialStates = { active: 'Active', expired: 'Expired', revoked: 'Revoked' };

function CredentialTable({ agent }: { agent: Agent }) {
  if (agent.credentials.length === 0) {
    return <p className="muted">This agent has no credential, so it cannot sign in.</p>;
  }
  return (
    <table className="grid credentials" role="table">
      <caption className="visually-hidden">Credentials</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col">
            Kind
          </th>
          <th role="columnheader" scope="col">
            Public ID
          </th>
          <th role="columnheader" scope="col">
            State
          </th>
          <th role="columnheader" scope="col">
            Expires
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {agent.credentials.map((credential) => (
          <tr key={credential.id} role="row">
            <td role="cell" className="cell-name">
              {credentialKinds[credential.kind]}
            </td>
            <td role="cell" className="cell-target">
              <Code>{credential.hint}</Code>
            </td>
            <td role="cell" className="cell-status">
              {credentialStates[credential.state]}
            </td>
            <td role="cell" className="cell-owner">
              {credential.expires_at === null ? (
                'Set by the identity provider'
              ) : (
                <>
                  <span className="narrow-only">Expires </span>
                  <DateTime value={credential.expires_at} />
                </>
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
