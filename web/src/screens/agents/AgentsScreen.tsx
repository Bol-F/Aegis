import { useRef, useState } from 'react';
import type { Agent } from '../../api/types.ts';
import { CHECK_MS } from '../../check.ts';
import { Button } from '../../components/Button.tsx';
import { useListFocus } from '../../components/focus.ts';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page } from '../../components/Page.tsx';
import { Text } from '../../components/Text.tsx';
import { DateTime } from '../../components/Time.tsx';
import { useServerNow } from '../../connection.ts';
import { endsSoon, works } from '../../credentials.ts';
import { useResource } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { canOpen, paths, seesAllAgents } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { age, toMillis } from '../../time.ts';
import { RegisterAgent } from './RegisterAgent.tsx';

export function AgentsScreen() {
  const api = useApi();
  const me = useMe();
  const agents = useResource(
    'agents',
    (read) => api.agents(read),
    () => CHECK_MS,
  );
  const [registering, setRegistering] = useState(false);
  const opener = useRef<HTMLButtonElement>(null);
  const operator = me.roles.includes('operator');
  const everyone = seesAllAgents(me);
  const place = useListFocus();

  return (
    <Page
      documentTitle="Agents"
      heading="Agents"
      lead={
        <p>
          {everyone
            ? 'Every identity that may ask Aegis for something, and who answers for it.'
            : 'The agents you own.'}
        </p>
      }
      actions={
        operator ? (
          <Button
            ref={opener}
            tone="primary"
            onClick={() => {
              setRegistering(true);
            }}
          >
            Register agent
          </Button>
        ) : null
      }
    >
      <StaleNotice of={agents} />
      {agents.data ? (
        <div className="focus-region" {...place}>
          {agents.data.length === 0 ? (
            <Notice title={everyone ? 'No agent is registered' : 'You do not own an agent'}>
              <p>
                {operator
                  ? 'Register one to give it a credential. It can do nothing until a policy allows it.'
                  : 'An operator can register one and name you as its owner.'}
              </p>
              {canOpen('overview', me) ? (
                <p>
                  The overview has the{' '}
                  <Link to={paths.overview()}>steps to the first governed call</Link>.
                </p>
              ) : null}
            </Notice>
          ) : (
            <AgentTable agents={agents.data} />
          )}
        </div>
      ) : agents.error ? (
        <LoadError error={agents.error} onRetry={() => void agents.refresh()} />
      ) : (
        <Loading what="agents" />
      )}
      {registering ? (
        <RegisterAgent
          returnFocus={opener}
          onChanged={() => void agents.reread()}
          onClose={() => {
            setRegistering(false);
          }}
        />
      ) : null}
    </Page>
  );
}

function AgentTable({ agents }: { agents: Agent[] }) {
  return (
    <table className="grid agents" role="table">
      <caption className="visually-hidden">Agents</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col">
            Agent
          </th>
          <th role="columnheader" scope="col">
            Status
          </th>
          <th role="columnheader" scope="col">
            Owner
          </th>
          <th role="columnheader" scope="col">
            Credential
          </th>
          <th role="columnheader" scope="col">
            Last call
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {agents.map((agent) => (
          <tr key={agent.id} role="row">
            <td role="cell" className="cell-name">
              <Link className="row-link" to={paths.agent(agent.id)} focusKey={agent.id}>
                <Text>{agent.name}</Text>
              </Link>
            </td>
            <td role="cell" className="cell-status">
              {agent.status === 'active' ? 'Active' : <strong>Disabled</strong>}
            </td>
            <td role="cell" className="cell-owner">
              <Text>{agent.owner}</Text>
            </td>
            <td role="cell" className="cell-credential">
              <CredentialSummary agent={agent} />
            </td>
            <td role="cell" className="cell-last">
              {agent.last_call_at === null ? (
                <span className="muted">Never called</span>
              ) : (
                <>
                  <span className="narrow-only">Last call </span>
                  <DateTime value={agent.last_call_at} />
                </>
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

function CredentialSummary({ agent }: { agent: Agent }) {
  const now = useServerNow();
  const active = agent.credentials.filter((credential) => works(credential, now));
  const token = active.find((credential) => credential.kind === 'rest_token');
  const mcp = active.some((credential) => credential.kind === 'mcp_client');
  if (!token && !mcp) {
    return agent.status === 'active' ? (
      <strong>None that works</strong>
    ) : (
      <span className="muted">None that works</span>
    );
  }
  const parts = [
    token
      ? token.expires_at === null
        ? 'REST token'
        : `REST token, ${age(toMillis(token.expires_at) - now)} left`
      : null,
    mcp ? 'MCP client' : null,
  ].filter(Boolean);
  const expiresAt = token?.expires_at ?? null;
  const soon = expiresAt !== null && !mcp && endsSoon(expiresAt, now);
  return (
    <>
      {parts.join(' and ')}
      {soon ? <span className="badge">Ends soon</span> : null}
    </>
  );
}
