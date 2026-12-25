import type { Integration } from '../../api/types.ts';
import { useCheck } from '../../check.ts';
import { CopyButton } from '../../components/CopyButton.tsx';
import { Code } from '../../components/Text.tsx';
import { useApi } from '../../session.tsx';

/** Where an installation on one computer listens for agents. The console cannot see another. */
const GATEWAY = 'http://127.0.0.1:8080/v1/calls';

/** One request that reads something. The token never becomes a part of it. */
export function exampleRequest(integrations: Integration[]): string {
  const offers = (each: Integration) => each.tools.some((tool) => tool.name === 'incident.get');
  const integration =
    integrations.find((each) => each.dispatch_enabled && offers(each)) ?? integrations.find(offers);
  const body = [
    '{',
    `    "integration_id": ${JSON.stringify(integration?.id ?? 'INTEGRATION_ID')},`,
    '    "tool": "incident.get",',
    '    "arguments": { "incident_id": "INC-1042" }',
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
