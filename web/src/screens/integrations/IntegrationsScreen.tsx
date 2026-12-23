import type { CredentialReference, Integration, McpProfile } from '../../api/types.ts';
import { CopyButton } from '../../components/CopyButton.tsx';
import { Fact, Facts } from '../../components/Facts.tsx';
import { LoadError, Loading, Notice, StaleNotice } from '../../components/Notice.tsx';
import { Page } from '../../components/Page.tsx';
import { Code, Text } from '../../components/Text.tsx';
import { toolSetText, toolWords } from '../../labels.ts';
import { useResource } from '../../resource.ts';
import { useApi, useMe } from '../../session.tsx';

export function IntegrationsScreen() {
  const api = useApi();
  const integrations = useResource('integrations', (read) => api.integrations(read));
  return (
    <Page
      documentTitle="Integrations"
      heading="Integrations"
      lead={
        <p>
          The only destinations Aegis can reach. They are set up on the server, so nobody can change
          them here.
        </p>
      }
    >
      <StaleNotice
        error={integrations.data ? integrations.error : null}
        loadedAt={integrations.loadedAt}
      />
      {integrations.data ? (
        integrations.data.length === 0 ? (
          <Notice title="No integration is set up">
            <p>
              The person who runs the server adds one with <Code>aegis admin apply</Code>. Without
              one, Aegis has nowhere to send a call.
            </p>
          </Notice>
        ) : (
          integrations.data.map((integration) => (
            <IntegrationEntry key={integration.uuid} integration={integration} />
          ))
        )
      ) : integrations.error ? (
        <LoadError error={integrations.error} onRetry={() => void integrations.refresh()} />
      ) : (
        <Loading what="integrations" />
      )}
    </Page>
  );
}

const references: Record<CredentialReference, string> = {
  configured: 'Configured',
  missing: 'Missing',
  not_required: 'Not required',
};

function Reference({ value }: { value: CredentialReference }) {
  return value === 'missing' ? <strong>{references[value]}</strong> : <>{references[value]}</>;
}

function IntegrationEntry({ integration }: { integration: Integration }) {
  const me = useMe();
  return (
    <section className="section integration">
      <div className="section-head">
        <h2>
          <Text>{integration.target_label}</Text>
        </h2>
        <p className="integration-dispatch" data-enabled={integration.dispatch_enabled}>
          {integration.dispatch_enabled
            ? 'Dispatch enabled'
            : 'Dispatch disabled. Aegis sends nothing here.'}
        </p>
      </div>
      {toolSetText(integration.tool_set) === null ? null : (
        <Notice tone="warn" title="The tools need attention">
          <p>{toolSetText(integration.tool_set)}</p>
        </Notice>
      )}
      <div className="integration-columns">
        <Facts>
          <Fact label="ID in requests">
            <Code>{integration.id}</Code>
          </Fact>
          <Fact label="Revision">{integration.revision}</Fact>
          <Fact label="Connector">
            <Code>{integration.connector}</Code>
          </Fact>
          <Fact label="Read credential">
            <Reference value={integration.read_credential} />
          </Fact>
          <Fact label="Write credential">
            <Reference value={integration.write_credential} />
          </Fact>
          <Fact label="ID in policies">
            <Code>{integration.uuid}</Code>
          </Fact>
        </Facts>
        <table className="grid tools" role="table">
          <caption className="visually-hidden">Tools</caption>
          <thead role="rowgroup">
            <tr role="row">
              <th role="columnheader" scope="col">
                Tool
              </th>
              <th role="columnheader" scope="col">
                Effect
              </th>
              <th role="columnheader" scope="col">
                Least strict decision allowed
              </th>
            </tr>
          </thead>
          <tbody role="rowgroup">
            {integration.tools.map((tool) => (
              <tr key={tool.name} role="row">
                <td role="cell" className="cell-name">
                  {toolWords(tool.name)?.operation ?? <Text>{tool.name}</Text>}
                  {toolWords(tool.name) ? (
                    <span className="cell-note">
                      <Code>{tool.name}</Code>
                    </span>
                  ) : null}
                  {integration.dispatch_enabled && !tool.dispatch_enabled ? (
                    <span className="fact-note">Switched off</span>
                  ) : null}
                </td>
                <td role="cell" className="cell-status">
                  {tool.effect === 'write' ? 'Changes the target' : 'Only reads'}
                </td>
                <td role="cell" className="cell-owner">
                  {tool.minimum_decision === 'require_approval'
                    ? 'A person must review'
                    : 'A rule may allow it directly'}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {integration.mcp && me.features.includes('mcp') ? <McpGuide mcp={integration.mcp} /> : null}
    </section>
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
