import type { CredentialReference, Integration, McpProfile } from '../../api/types.ts';
import { CHECK_MS } from '../../check.ts';
import { CopyButton } from '../../components/CopyButton.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { BeforeGate, BehindGate, gateOf } from '../../components/Gate.tsx';
import { Icon } from '../../components/Icon.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page, PageState, Section } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { toolSetText, toolWords } from '../../labels.ts';
import { useResource } from '../../resource.ts';
import { useApi, useMe } from '../../session.tsx';

export function IntegrationsScreen() {
  const api = useApi();
  const integrations = useResource(
    'integrations',
    (read) => api.integrations(read),
    () => CHECK_MS,
  );
  return (
    <Page
      documentTitle="Integrations"
      heading="Integrations"
      note={
        <p>
          The only destinations Aegis can reach. They are set up on the server, so nobody can change
          them here.
        </p>
      }
    >
      <StaleNotice of={integrations} />
      {integrations.data ? (
        integrations.data.length === 0 ? (
          <PageState>
            <Notice title="No integration is set up">
              <p>
                The person who runs the server adds one with <Code>aegis admin apply</Code>. Without
                one, Aegis has nowhere to send a call.
              </p>
            </Notice>
          </PageState>
        ) : (
          <div className="gate-view">
            {integrations.data.map((integration) => (
              <IntegrationEntry key={integration.uuid} integration={integration} />
            ))}
          </div>
        )
      ) : integrations.error ? (
        <PageState>
          <LoadError error={integrations.error} onRetry={() => void integrations.refresh()} />
        </PageState>
      ) : (
        <PageState>
          <Loading what="integrations" />
        </PageState>
      )}
    </Page>
  );
}

const references: Record<CredentialReference, string> = {
  configured: 'Configured',
  missing: 'Missing',
  not_required: 'Not required',
};

/** A credential that is missing is a fault only where Aegis would use it. */
function Reference({ value, used }: { value: CredentialReference; used: boolean }) {
  if (value === 'missing' && !used) {
    return (
      <>
        {references.missing}
        <span className="fact-note">not used while dispatch is disabled</span>
      </>
    );
  }
  return (
    <span className="reference" data-value={value}>
      {value === 'not_required' ? null : (
        <Icon name={value === 'missing' ? 'alert' : 'connected'} />
      )}
      {references[value]}
    </span>
  );
}

function IntegrationEntry({ integration }: { integration: Integration }) {
  const me = useMe();
  const attention = toolSetText(integration.tool_set);
  return (
    <section className="integration">
      <div className="integration-head">
        <Icon name="integrations" />
        <h2>
          <Text>{integration.target_label}</Text>
        </h2>
        <p className="integration-id">
          ID in requests <Code>{integration.id}</Code>
        </p>
        <p className="integration-dispatch" data-enabled={integration.dispatch_enabled}>
          <Icon name={integration.dispatch_enabled ? 'connected' : 'deny'} />
          {integration.dispatch_enabled
            ? 'Dispatch enabled'
            : 'Dispatch disabled on the server. Aegis sends nothing here.'}
        </p>
      </div>
      {attention === null ? null : (
        <Notice tone="warn" title="The tools need attention">
          <p>{attention}</p>
        </Notice>
      )}
      <div className="sides gate-page">
        <div className="section">
          <ToolTable integration={integration} />
        </div>
        <div className="gate-more">
          {integration.mcp && me.features.includes('mcp') ? (
            <McpGuide mcp={integration.mcp} />
          ) : null}
        </div>
        <div className="gate-facts">
          <Section title="Set up on the server">
            <Facts>
              <Fact label="Read credential">
                <Reference
                  value={integration.read_credential}
                  used={integration.dispatch_enabled}
                />
              </Fact>
              <Fact label="Write credential">
                <Reference
                  value={integration.write_credential}
                  used={integration.dispatch_enabled}
                />
              </Fact>
              <Fact label="Connector">
                <Code>{integration.connector}</Code>
              </Fact>
              <Fact label="Revision">{integration.revision}</Fact>
              <Fact label="ID in policies">
                <Code>{integration.uuid}</Code>
              </Fact>
            </Facts>
          </Section>
        </div>
      </div>
    </section>
  );
}

function ToolTable({ integration }: { integration: Integration }) {
  if (integration.tools.length === 0) {
    return <p className="muted">This integration offers no tool.</p>;
  }
  return (
    <table className="grid feed gates tools" role="table">
      <caption className="visually-hidden">Tools</caption>
      <thead role="rowgroup">
        <tr role="row">
          <th role="columnheader" scope="col" className="cell-first">
            Tool
          </th>
          <th role="columnheader" scope="col" className="cell-gate">
            Policies can allow it
          </th>
          <th role="columnheader" scope="col" className="cell-outcome">
            At the target
          </th>
        </tr>
      </thead>
      <tbody role="rowgroup">
        {integration.tools.map((tool) => {
          const words = toolWords(tool.name);
          const reviewed = tool.minimum_decision === 'require_approval';
          const sends = integration.dispatch_enabled && tool.dispatch_enabled;
          const gate = sends ? gateOf(tool.minimum_decision) : 'stopped';
          return (
            <tr key={tool.name} role="row">
              <td role="cell" className="cell-first">
                {words?.operation ?? <Text>{tool.name}</Text>}
                {words ? (
                  <span className="cell-note">
                    <Code>{tool.name}</Code>
                  </span>
                ) : null}
              </td>
              <td role="cell" className="cell-gate">
                <BeforeGate gate={gate}>
                  <span className="least" data-form={tool.minimum_decision}>
                    <Icon name={reviewed ? 'review' : 'allow'} />
                    <span>
                      {reviewed ? 'Only after a review' : 'Without a review'}
                      {integration.dispatch_enabled && !tool.dispatch_enabled ? (
                        <span className="cell-note">Switched off on the server</span>
                      ) : null}
                    </span>
                  </span>
                </BeforeGate>
              </td>
              <td role="cell" className="cell-outcome">
                <BehindGate gate={gate}>
                  {tool.effect === 'write' ? <strong>Changes the target</strong> : 'Only reads'}
                </BehindGate>
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

function McpGuide({ mcp }: { mcp: McpProfile }) {
  return (
    <details className="disclosure">
      <summary>Connect an MCP client</summary>
      <ol className="steps">
        <li>
          Ask an operator to register the client at the identity provider and bind it to an agent.
        </li>
        <li>
          Request an access token from the issuer with the client credentials grant. Ask for the
          scope and the resource below.
        </li>
        <li>
          Send JSON-RPC requests to the resource address with that token. The agent sees only the
          tools that the active policy allows.
        </li>
      </ol>
      <Facts>
        <Fact label="Resource">
          <Code>{mcp.url}</Code>
        </Fact>
        <Fact label="Issuer">
          <Code>{mcp.issuer}</Code>
        </Fact>
        <Fact label="Scope">
          <Code>{mcp.scope}</Code>
        </Fact>
        <Fact label="Protocol revision">
          <Code>{mcp.protocol_version}</Code>
        </Fact>
        <Fact label="Tools">
          {mcp.tools.length === 0 ? 'None. The endpoint offers no read of this integration now.' : null}
          {mcp.tools.map((tool) => (
            <span key={tool} className="listed">
              <Code>{tool}</Code>
            </span>
          ))}
        </Fact>
      </Facts>
      <CopyButton value={mcp.url} label="Copy resource address" />
    </details>
  );
}
