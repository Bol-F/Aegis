import { useRef, useState } from 'react';
import type { Agent } from '../../api/types.ts';
import { CHECK_MS } from '../../check.ts';
import { Button } from '../../components/Button.tsx';
import { useListFocus } from '../../components/focus.ts';
import { BeforeGate, BehindGate, gateOf, widestGate } from '../../components/Gate.tsx';
import { Icon } from '../../components/Icon.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page, PageState } from '../../components/Page.tsx';
import { Text } from '../../components/Text.tsx';
import { RowTime } from '../../components/Time.tsx';
import { UnknownOf } from '../../components/UnknownOf.tsx';
import { useServerNow } from '../../connection.ts';
import { endsSoon, operatorEnd, works } from '../../credentials.ts';
import { useResource } from '../../resource.ts';
import { Link } from '../../router.tsx';
import { canOpen, paths, seesAllAgents } from '../../routes.ts';
import { useApi, useMe } from '../../session.tsx';
import { age, toMillis, utcDay } from '../../time.ts';
import { AgentStatus } from './AgentStatus.tsx';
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
      note={
        <p>
          {everyone
            ? 'Every identity that may ask Aegis for something, and who answers for it.'
            : 'The agents you own.'}
        </p>
      }
      actions={
        // Without the list nobody can see whether the agent exists already.
        operator && agents.data ? (
          <Button
            ref={opener}
            tone="primary"
            icon="add"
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
            <PageState>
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
            </PageState>
          ) : (
            <div className="gate-view">
              <div className="sides">
                <AgentTable agents={agents.data} />
              </div>
            </div>
          )}
        </div>
      ) : agents.error ? (
        <PageState>
          <LoadError error={agents.error} onRetry={() => void agents.refresh()} />
        </PageState>
      ) : (
        <PageState>
          <Loading what="agents" />
        </PageState>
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
  const today = utcDay(useServerNow());
  const off = ({ status }: Agent) => Number(status !== 'active');
  const sorted = [...agents].sort((a, b) => off(a) - off(b) || a.name.localeCompare(b.name, 'en'));
  return (
    <table className="grid feed gates agents" role="table">
      <caption className="visually-hidden">Agents</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col" className="cell-first">
            Agent
          </th>
          <th role="columnheader" scope="col" className="cell-status">
            Status and credential
          </th>
          <th role="columnheader" scope="col" className="cell-last">
            Last call, UTC
          </th>
          <th role="columnheader" scope="col" className="cell-gate">
            Access by policy
          </th>
          <th role="columnheader" scope="col" className="cell-outcome">
            Target
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {sorted.map((agent) => (
          <AgentRow key={agent.id} agent={agent} today={today} />
        ))}
      </tbody>
    </table>
  );
}

function AgentRow({ agent, today }: { agent: Agent; today: string }) {
  const now = useServerNow();
  // Without a credential that works nothing comes as far as a rule.
  const known = agent.credentials.some((credential) => works(credential, now));
  const gate = known
    ? widestGate(agent.access.map((entry) => gateOf(entry.verdict.decision)))
    : 'stopped';
  const granted = agent.access.filter((entry) => gateOf(entry.verdict.decision) !== 'stopped');
  const targets = [...new Set(granted.map((entry) => entry.integration))];
  const behind =
    targets.length === 0
      ? 'None'
      : targets.map((target) => (
          <span key={target} className="listed">
            <Text>{target}</Text>
          </span>
        ));
  return (
    <tr role="row" data-kind="call" data-off={agent.status !== 'active'}>
      <td role="cell" className="cell-first">
        <Link className="row-link" to={paths.agent(agent.id)} focusKey={agent.id}>
          <Text>{agent.name}</Text>
        </Link>
        <span className="cell-note">
          owned by <Text>{agent.owner}</Text>
        </span>
      </td>
      <td role="cell" className="cell-status">
        <AgentStatus status={agent.status} />
        <span className="cell-note">
          <CredentialSummary agent={agent} />
        </span>
      </td>
      <td role="cell" className="cell-last">
        {agent.last_call_at === null ? (
          'Never called'
        ) : (
          <>
            <span className="narrow-only">Last call </span>
            <RowTime value={agent.last_call_at} today={today} />
          </>
        )}
      </td>
      <td role="cell" className="cell-gate">
        <BeforeGate gate={gate}>
          <AccessCounts agent={agent} />
        </BeforeGate>
      </td>
      <td role="cell" className="cell-outcome">
        <BehindGate gate={gate} place={targets.length > 0}>
          {behind}
          <UnknownOf agent={agent.name} />
        </BehindGate>
      </td>
    </tr>
  );
}

const rulings = [
  { decision: 'allow', icon: 'allow', words: 'allowed' },
  { decision: 'require_approval', icon: 'review', words: 'after review' },
  { decision: 'deny', icon: 'deny', words: 'denied' },
] as const;

/**
 * How many tools the active policy allows, sends to a person or denies. With a
 * condition or a limit this is the most that a request can get. No call is meant,
 * so nothing here is red.
 */
function AccessCounts({ agent }: { agent: Agent }) {
  if (agent.access.length === 0) return <span className="note">No tool is offered yet</span>;
  const others = agent.access.filter(
    ({ verdict }) => !rulings.some(({ decision }) => decision === verdict.decision),
  ).length;
  return (
    <ul className="access-counts">
      {rulings.flatMap(({ decision, icon, words }) =>
        [false, true].map((depends) => {
          const count = agent.access.filter(
            (entry) => entry.verdict.decision === decision && entry.depends_on_request === depends,
          ).length;
          return count === 0 ? null : (
            <li key={`${decision} ${String(depends)}`} data-form={decision}>
              <Icon name={icon} />
              {count} {count === 1 ? 'tool' : 'tools'} {depends ? 'possibly ' : null}
              {words}
            </li>
          );
        }),
      )}
      {others === 0 ? null : (
        <li>
          <Icon name="other" />
          {others} with a decision this page does not know
        </li>
      )}
    </ul>
  );
}

function CredentialSummary({ agent }: { agent: Agent }) {
  const now = useServerNow();
  const active = agent.credentials.filter((credential) => works(credential, now));
  // After a renewal the old token works for a few more minutes. The new one counts.
  const token = active
    .filter((credential) => credential.kind === 'rest_token')
    .sort((a, b) => toMillis(b.expires_at ?? '9999') - toMillis(a.expires_at ?? '9999'))[0];
  const mcp = active.some((credential) => credential.kind === 'mcp_client');
  if (!token && !mcp) {
    return agent.status === 'active' ? <strong>None that works</strong> : <>None that works</>;
  }
  const parts = [
    token
      ? token.expires_at === null
        ? 'REST token'
        : `REST token, ${age(toMillis(token.expires_at) - now)} left`
      : null,
    mcp ? 'MCP client' : null,
  ].filter(Boolean);
  const end = token ? operatorEnd(token) : null;
  const soon = end !== null && !mcp && endsSoon(end, now);
  return (
    <>
      {parts.join(' and ')}
      {soon ? (
        <span className="badge" data-tone="warn">
          Ends soon
        </span>
      ) : null}
    </>
  );
}
