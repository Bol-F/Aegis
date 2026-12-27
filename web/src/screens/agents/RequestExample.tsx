import type { Integration } from '../../api/types.ts';
import { useCheck } from '../../check.ts';
import { CopyButton } from '../../components/CopyButton.tsx';
import { Code } from '../../components/Text.tsx';
import { useApi } from '../../session.tsx';

/** Where an installation on one computer listens for agents. The console cannot see another. */
const GATEWAY = 'http://127.0.0.1:8080/v1/calls';

/** The tools that only read, with an example for the object. */
const READS = [
  { tool: 'incident.get', argument: 'incident_id', value: 'INC-1042' },
  { tool: 'issue.get', argument: 'issue', value: 'acme/app#12' },
] as const;

/** One request that reads something. The token never becomes a part of it. */
export function exampleRequest(integrations: Integration[]): string {
  const found = READS.flatMap((read) =>
    integrations
      .filter((each) => each.tools.some((tool) => tool.name === read.tool))
      .map((integration) => ({ integration, read })),
  );
  const { integration, read } = found.find((each) => each.integration.dispatch_enabled) ??
    found[0] ?? { integration: undefined, read: READS[0] };
  const body = [
    '{',
    `    "integration_id": ${JSON.stringify(integration?.id ?? 'INTEGRATION_ID')},`,
    `    "tool": "${read.tool}",`,
    `    "arguments": { "${read.argument}": "${read.value}" }`,
    '  }',
  ].join('\n');
  return [
    `curl ${GATEWAY}`,
    `  -H "Authorization: Bearer $AEGIS_TOKEN"`,
    `  -H "Content-Type: application/json"`,
    `  -H "Idempotency-Key: $(uuidgen)"`,
    `  -d '${body}'`,
  ].join(' \\\n');
}

export function RequestExample() {
  const api = useApi();
  const integrations = useCheck(
    'integrations',
    'integrations',
    (read) => api.integrations(read),
    null,
  );
  const example = exampleRequest(integrations.data ?? []);
  return (
    <div className="request-example">
      <p>
        The agent sends its requests to <Code>{GATEWAY}</Code>. If Aegis runs on another server, ask
        the person who runs it for the address.
      </p>
      <pre className="document" tabIndex={0} aria-label="Example request">
        {example}
      </pre>
      <p className="muted">
        Put the token in the variable <Code>AEGIS_TOKEN</Code>. Use a new Idempotency-Key for every
        new request, and the same one only to repeat a request. Aegis denies it until a rule allows
        it.
      </p>
      <CopyButton value={example} label="Copy example" />
    </div>
  );
}
