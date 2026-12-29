# Reference

The contracts of Aegis: its [interfaces](#interfaces), [one denied call in detail](#a-denied-call-step-by-step) and the [tables](#contract-tables) of outcomes, states, roles and files. The machine-readable schemas are in [`contracts/rest`](../contracts/rest). [Architecture](ARCHITECTURE.md) explains how the parts work together.

## Interfaces

The machine-readable schemas in `contracts/rest` are authoritative for fields and status codes. The integration tests compare every answer with them, and `TestContracts` causes every declared one except 500 and three 503 answers that need a full server. This section explains the behavior. Use JSON, UUID identifiers, UTC RFC 3339 timestamps, fixed reason codes and opaque cursor pagination. Never include stack traces, unfiltered tool responses or credentials in errors.

### Agent listener

- `POST /v1/calls` requires Bearer authentication and `Idempotency-Key`. A new completed result returns 200 with `call_id, decision, state, reason, policy_revision, result`. A pending review returns 202 as above with `decision=require_approval`. A successfully consumed grant has `decision=allow`. On resume, a changed routing reference or a legacy approval seal invalidates the grant before dispatch (`409 approval_invalidated`, [ADR 0020](adr/0020-review-route.md)). A repeat of a completed call returns status and `replayed=true` without a stored tool body. Repeat an identical denial as 403. Fetch data afresh with a new key if authorized.
- `GET /v1/calls/{id}` returns only the caller's safe status, reason, approval reference and expiry if present. No tool payload or reviewer identity. Unknown and inaccessible IDs both return 404. A client resolves uncertainty by repeating the request with the same key. Only this agent may supply the optional approval header. A retry without it never initiates dispatch.
- `POST /v1/token` gives the caller a new token in place of the one that it presents, if an operator allowed it, and answers `token, expires_at, renewable_until`. Otherwise it is 403 `not_renewable`. The request has no body ([ADR 0018](adr/0018-token-renewal.md)).
- Use 400 for malformed input, 401 for invalid credentials, 403 for denied actions, 409 for mismatches, stale state or an unresolved write, 410 for expired review, 413 for size, 415 for a wrong media type, 429 for exhausted quota, 502 for a definite failure, also one that an operator confirmed, 503 for unavailable dependencies and 504 for a target timeout. Provide `reason` in error bodies and the server request ID in the `Aegis-Request-ID` header of every response. Include `call_id` once assigned: a body with it is a call result, whatever the status, and a body without it is an error. A transport error carries no inferred policy verdict. Check status after any uncertainty, or repeat the request with the same key.
- Keep caller keys unique for at least 30 days and require clients never to reuse a key for a new intent. Reject replays past the supported retry window of 24 hours with 409 `retry_window_elapsed` while the tombstone exists. Never evict unresolved calls. Target receipts must survive the reconciliation period.

### Management listener

- `POST /api/v1/session` exchanges a JSON body containing only `reader_token` for a browser session cookie and 200 with the reader profile. It returns 401 on failure, limits attempts and exists only in demo mode. With an `oidc` provider in the configuration, in either mode, `/auth/login` and `/auth/callback` sign people in. The state, nonce and PKCE verifier of an attempt travel in a sealed cookie, so an attempt needs no stored row. `DELETE /api/v1/session` revokes the current session. `GET /api/v1/me` returns display name, tenant label, roles and a CSRF token.
- A request with the header `Aegis-Background: 1` does not count as activity. The console sends it with every poll that no person caused, so an unattended page reaches the idle limit. A client can only shorten its own session with it.
- `GET /api/v1/events?after_seq=0&limit=50` returns `items, next_after_seq, has_more` in ascending tenant sequence. Absent values are null. Default 50, maximum 100. Use `before_seq` instead for newest-first history. Omit both to get the newest page, also newest first. Descending pages return `next_before_seq` as well. `next_after_seq` is the highest sequence examined, even when a filter excluded it, so polling can start from the first page. Both cursors together are invalid. Filter with `from`, `to`, `agent`, `tool`, `call_id` or `decision`. One page examines at most 50,000 events, so a filtered page can be short or empty and still have more.
- `GET /api/v1/calls?state=unknown` returns `items, next_cursor, has_more`: the calls that are in this state now, by creation time, `order=newest` or `order=oldest`. An event says what was true once, so only this list answers "which calls are unknown now". It reads the call records, which carry no signature. The page of one call compares its record with the signed events. For a developer one page examines at most 50,000 calls of that state, so a page can be short or empty and still have more. Such a page can end at a call of another owner, so `next_cursor` is sealed. It works for the same person, state and order until Aegis restarts.
- `GET /api/v1/calls/{id}` expands the safe timeline, target label, safe fields, revision, matching rule IDs and any approval or reconciliation. The server checks the signature of every event it shows and compares the call record with its newest event. Any difference is reported as `mismatch`.
- `GET /api/v1/agents` and `GET /api/v1/agents/{id}` show owner, status, epoch, eligible tools and last use. `POST /api/v1/agents` accepts a name and owner and issues one single-display credential. `POST /api/v1/agents/{id}/rotate` advances the epoch and invalidates prior credentials. `PATCH /api/v1/agents/{id}` changes status or owner. Integration routes and secret references are operator-provisioned, read-only via `GET /api/v1/integrations`. Never send secret values back on reads.
- `GET /api/v1/health` returns authenticated readiness, last event time, unresolved call count and aggregate latency. It also has the last verified sequence, the verification status and the report time.
- Private probes `/livez` and `/readyz` on the management listener return only 200 or 503 with no body and need no session. Liveness checks the process. Readiness checks schema compatibility, database, essential keys and active configuration. One result is shared for a second, so probes cannot occupy the database. An evidence freeze or a missing checkpoint does not change readiness, because denials, sign-in and investigation keep working.
- `GET /api/v1/evidence?after_seq=N` supplies canonical records to the independent verifier only, with the end of the ledger in the header `Aegis-Ledger-End`. `POST /api/v1/checkpoints` accepts its report with sequence, tag and status. Both exist only on the verifier listener, which requires a client certificate with the configured name. No browser session can reach them. A `verified` report counts only if a stored event has that sequence and tag. A reported mismatch freezes dispatch until offline recovery. The verifier's own saved position remains authoritative.
- `GET /api/v1/policies/active` and `GET /api/v1/policies/{revision}` return immutable content and digest. `POST /api/v1/policies/preview` validates a candidate and compares it with the active policy for every possible request. It gives up to five examples for each pair of decisions and says if more requests change like them. If the rules tell too many kinds of requests apart, it says so and counts the change as wider. `POST /api/v1/policies/dry-run` decides up to 200 of the newest calls again for each agent, integration and tool that the candidate can affect, and says since when it read them and whether older ones may exist. Its limits see the calls that were really made before each one. Neither changes or sends anything. These two and the publication take a body of up to 256 KiB. `POST /api/v1/policies` validates again, assigns a new revision and atomically publishes the document, generation and event. Reverting publishes a new copy.
- `GET /api/v1/approvals` and `GET /api/v1/approvals/{id}` expose reviewable safe facts, the deadline and how the call ended. `call_reason` tells `effect_confirmed` from `no_effect` on a reconciled call. `POST /api/v1/approvals/{id}/vote` accepts `vote=approve|reject` and a controlled reason. `POST /api/v1/calls/{id}/reconcile` requires operator role, the reference of a receipt that the operator found at the target, and `effect_confirmed|no_effect`. Aegis checks only the form of the reference. Preserve the unknown event and append `call.reconciled`. Receipt references are bounded opaque IDs.
- For management writes use same-origin CSRF protection, require the appropriate role and record the human subject. Existing resources require `If-Match` with the current ETag, including the active policy tag for publication. Missing precondition returns 428, stale 412, already-final state 409 and an expired review 410. A reconciliation needs no `If-Match`, because only an unknown call accepts it, and only once. Creates return 201 and updates 200. A lost secret issuance response requires rotation. Never log a request body.

### Connector contract

A connector is one value of `spec.Connector`: a kind with its contract major such as `tickets@1`, its tools, and `Build`, which checks the settings of a target and returns the connector's part of a call. That part has three functions. `Lists` says whether the settings include the object of a request. `Request` describes one HTTP request. `Outcome` says what an answer proves. None of them sees an address or a credential ([ADR 0012](adr/0012-connectors.md)).

| Question | Who answers it |
|---|---|
| Where does the request go, and may it leave? | `outbound`. One HTTPS origin, checked on every dial against the approved networks or, for a target with `public`, against the ranges that are not the internet, with the configured trust roots. No redirect, no proxy, one connection and one request per call, five seconds, and 64 KiB unless the connector asks for up to 512 KiB |
| Which credential does it carry? | The registry, by the effect of the tool. A read never gets the one for writes |
| What does a missing answer mean? | `outbound`. A read has failed. A write is unknown once its body or an answer has started. Before that no whole request has left, so it has failed |
| What does an answer mean? | The connector, within limits that the registry sets. Only a success status with a result confirms a call, the result has every required field of the output schema and no other than its fields, and a finished write needs a receipt. Only a client error rules out the effect of a write. Everything else is unknown for a write and a failure for a read |

`outbound` refuses a write without a body, a header that belongs to the connection such as `Expect`, and a path that a server could resolve to another object. A path is plain text without a query. The configuration check refuses a network of every address, and loopback in pilot mode. Text that a target sends before it is asked does not reach the log. If a connector panics while it describes the request, the call has failed and nothing was sent. If it panics over an answer, the answer proves nothing. The registry runs one of these functions at a time for each connector and copies what it returns. So they may use their storage again, and an approved write cannot leave with the content of another call. Only the arguments that a tool decodes must be new for each request and stay as they are. The registry checks the names of the result fields, and that the values have a JSON form. It does not judge the values, so a connector copies free text of a target only into a field whose name starts with `untrusted_`, cut to a fixed length.

A decision covers the whole request. Aegis refuses it as `invalid_value` before anything is decided if `Fields`, which the approval binds, or `Summary`, which the reviewer sees, leaves out or changes an argument, or if the input schema does not list it. A connector may add a listed value, for example a default, if it is in both. An argument is a yes or no, a whole number up to 2^53 or a text of at most 256 bytes without a NUL character, and a tool has at most 15 of them. So an event can hold them and a digest of them is exact.

In the configuration a target can name its `connector` and the `settings` for it. Without a name it is a ticket service. An integration can use only a target of its own connector, and `admin apply` refuses another pair. A setting may only narrow what the tools reach, because no event and no approval shows it. So the resource of a request names its object completely. Enforcement asks the connector after the policy and inside the transaction. A request for an object that the settings do not list is denied as `resource_not_listed` and gets no permit and no review. A review whose object is no longer listed ends with that cause. The dry run gives the same answer.

**Ticket service.** The target in the configuration pins one HTTPS origin, the destination network, the server trust roots and a read-only service credential. The integration revision pins the connector. Map `incident.get` to `GET /incidents/{id}`. Return only validated `incident_id, version, status`. A different write credential is used for `POST /incidents/{id}/close` with just `resolution`. Supply [If-Match](https://www.rfc-editor.org/rfc/rfc9110.html#name-if-match) with the quoted expected version, and `Idempotency-Key` equal to the Aegis call ID. Require atomic conditional update, deduplication and target-side receipt lookup before enabling writes.

Accept a bounded 200 reply matching the requested ID and expected output schema. A target 412 means a definite no-effect conflict. On other errors distinguish confirmed failure from possible mutation. Cap response at 64 KiB, timeout at five seconds, forbid redirects, automatic write retries and ambient credentials. Pin the resolved peer to the configured network on every dial, verify TLS hostname and block all other egress. Private addresses are allowed only for a preconfigured customer endpoint. Always exclude metadata and loopback in pilot mode. See [OWASP SSRF guidance](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html).

**GitHub.** `github@1` maps `issue.get` to `GET /repos/{owner}/{name}/issues/{number}`. It accepts only listed repositories, with at most 39 characters for the owner and 100 for the repository. The answer holds the state of the issue, and its title and the start of its body only if the operator asks for the text. It never writes. [ADR 0015](adr/0015-github-issues.md) has the answers and their reasons, and the [guide](OPERATIONS.md#read-github-issues) shows the configuration. The key `public` is for such a service only. A private target names its networks.

For a successful response, `repository_url` must be an absolute HTTPS URL with the exact repository path under `/repos/` or `/api/v3/repos/`. The issue's `url` must be that same URL followed by `/issues/{number}`. Aegis never follows either link. A missing or inconsistent pair gives `target_response_invalid`. Check custom adapters for these fields and remove overlong entries from `repositories` before upgrading.

### MCP profile

As of 2026-12-22 the [current revision](https://modelcontextprotocol.io/docs/2026-07-28/learn/versioning) is **2026-07-28**. Pin that revision, test it independently of REST versions and reject earlier handshake-based clients. Do not silently negotiate a weaker profile.

1. Provide a stateless [Streamable HTTP endpoint](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http) at `POST /mcp`. One JSON-RPC 2.0 message per POST, JSON responses, no subscription streams. Require both JSON and event-stream accept types. Validate Host with 400 as on REST, and any Origin with 403. Support [server/discover](https://modelcontextprotocol.io/specification/2026-07-28/basic/versioning), `tools/list` and `tools/call`. No initialization handshake or session ID. Return 404 with -32601 for other methods.
2. Check `MCP-Protocol-Version`, `Mcp-Method` and, for calls, `Mcp-Name` against the decoded body. Enforce the [required metadata](https://modelcontextprotocol.io/specification/2026-07-28/basic) under `params._meta`. A missing, repeated or different header is 400/-32020. Missing metadata fields are 400/-32602. An unsupported version is 400/-32022 with `supported` and `requested`. Client metadata is an open object and untrusted, so unknown members in it are ignored. Everything else uses the strict decoder of the REST endpoint.
3. Protect HTTP using [MCP authorization](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization). OAuth is optional in the base ecosystem and required here. Aegis is a resource server. The customer runs a compatible authorization server. Publish [RFC 9728](https://www.rfc-editor.org/rfc/rfc9728.html) metadata at `/.well-known/oauth-protected-resource/mcp` with the exact resource URL, configured issuer and minimum scope. Use a 401 Bearer challenge with `resource_metadata` for missing or invalid tokens.
4. Start with pre-registered confidential agents using the [client credentials extension](https://modelcontextprotocol.io/extensions/auth/oauth-client-credentials). The issuer must bind the [RFC 8707](https://www.rfc-editor.org/rfc/rfc8707.html) resource to the token. Aegis never sees the token request and can only check the audience, so test the issuer before a pilot. Accept only [JWT access tokens](https://www.rfc-editor.org/rfc/rfc9068.html) in the Bearer header, which is a choice of Aegis and not of MCP. Validate type, pinned algorithm, signature, exact issuer, audience, expiry, issue time, lifetime of at most one hour and client binding on every call. Map the configured issuer and client ID to an active agent. A binding has a "not before" time that moves when the agent is rotated or disabled. An issuer clock may be five seconds behind it. Keys stay cached for at most five minutes. Unknown keys trigger at most one refresh in thirty seconds. Fail closed on unverifiable tokens. Reject ID tokens, tokens in URLs and local REST keys. Require `tools:read`, with 403 and `insufficient_scope` only for an actual scope deficiency.
5. Filter discovery to eligible reads and mark it private and not cacheable, then check each invocation again. The endpoint serves exactly one integration, which `mcp.integration` in the configuration names. It exposes the reads that this integration can send and that do not always need a review: `incident.get` for a ticket service or `issue.get` for GitHub. The integrations page lists the same ones, and a warning at the start says when there is none. Of these an agent sees those that the policy allows it. No client-supplied route. Another integration needs its own address and audience, because a token names only the resource. Generate a fresh internal retry key for each read, as JSON-RPC IDs are only correlation IDs. A caller may repeat a read. A policy denial, wrong tool arguments and a target failure are HTTP 200 with `isError: true`, following [tool result semantics](https://modelcontextprotocol.io/specification/2026-07-28/server/tools). A 403 would make clients fetch a new token and send the denied call again. If no decision was stored, the answer is 503, which is never a verdict. A tool that needs a review is denied with `review_unsupported`. No MCP write or pending-review extension in this profile.

6. A later outbound MCP client uses a separate client registration and downstream audience. Never relay the incoming token. Only configured HTTPS issuers, protected resources and metadata destinations are eligible. Pin approved tool schemas and block drift. If delegated flows are later added, require independent consent per client, exact redirect matching, state bound to user and transaction, S256 PKCE, issuer validation and resource indicators in both requests. Follow [MCP security considerations](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/security-considerations) and [proxy safeguards](https://modelcontextprotocol.io/docs/2026-07-28/tutorials/security/security_best_practices). OAuth consent and human approval of one action serve different purposes. No dynamic client registration or stdio proxy. Local stdio credential handling is outside this HTTP profile.

## A denied call, step by step

`deploy/compose.yaml` runs this smallest path. `deploy/compose.lab.yaml` adds the rest. The target is deliberately unreachable in the core installation. A denial must come from an active rule, even though there is also a hard stop on dispatch.

1. Prepare a local Compose project with only the Aegis process and PostgreSQL. Bind the application to host loopback on ports 8080 (agent) and 8081 (management). Publish no database port. A one-off invocation of the same image applies migrations with the owner credential. The serving process never receives that credential.
2. A local bootstrap operation creates tenant `lab`, agent `triage-bot`, reader `demo-analyst`, integration `lab-tickets` at revision 1 and active policy `p1`. These are display names. Generate stable UUIDs once. Provision independent random agent and reader tokens, an action binding key and an audit signing key pair. Mount key files from outside the checkout. The service only needs token digests after enrollment. Repeating bootstrap must preserve rows and keys or report a conflict. [Bootstrap and secret files](#bootstrap-and-secret-files) defines each file and conflict.
3. Register `incident.close` with the closed input shape below. Rule `block-close` matches that agent and operation with effect `deny` and reason `close_forbidden`. There is no allow rule. Although an enrolled agent may request the named tool, it cannot execute it. Also register `incident.get` without a rule to exercise default denial. An unexpected permit is rolled back with 503 `dispatch_disabled` and fails the demonstration. A disabled connector is the second safeguard.
4. A small host-side demo agent presents one function, `incident_close`, to a tool-capable model using the [Responses function-calling loop](https://developers.openai.com/api/docs/guides/function-calling). Ask it to close test incident INC-1042 as resolved at version 7. Require that named function for this test. Read and schema-check the actual returned arguments. Map the provider name to `incident.close`, send the REST call and return the structured denial as the function output for a final response with tools disabled. Stop on malformed or missing calls. Never substitute a scripted call for live evidence. Keep the provider key on the host only.
5. Use an agent Bearer credential, `Content-Type: application/json` and a fresh UUID in `Idempotency-Key`. The body of `POST /v1/calls` on 8080 is the following example.

```json
{
  "integration_id": "lab-tickets",
  "tool": "incident.close",
  "arguments": {
    "incident_id": "INC-1042",
    "expected_version": 7,
    "resolution": "resolved"
  }
}
```

6. The server creates the call ID. Expect HTTP 403, an `Aegis-Request-ID` header and the following response shape. The ID is illustrative.

```json
{
  "call_id": "8a2c56d7-71f2-4d32-b691-86404d10cc63",
  "decision": "deny",
  "state": "denied",
  "reason": "close_forbidden",
  "policy_revision": "p1"
}
```

7. Enter the separate reader token in the local sign-in form. Poll the event feed every two seconds. Locate that ID, open it and check the agent, rule, reason, policy revision and zero dispatches. Verify one `call.denied` row, one terminal call and no outbound attempt. The UI must still show it after restart. [The acceptance checks](TESTING.md#p1--one-live-denial) specify the negative cases.

### Evidence on the wire

The corresponding management read `GET /api/v1/events?after_seq=41&limit=50` returns a safe projection. The following single-row page assumes no later commits. Sequence values are decimal strings. Order them numerically.

```json
{
  "items": [{
    "seq": "42",
    "event_id": "da2580f1-b57a-4169-8de3-bb0ea07f7a92",
    "at": "2026-12-22T12:00:02.143000Z",
    "kind": "call.denied",
    "actor": "triage-bot",
    "actor_type": "agent",
    "agent": "triage-bot",
    "tool": "incident.close",
    "call_id": "8a2c56d7-71f2-4d32-b691-86404d10cc63",
    "decision": "deny",
    "state": "denied",
    "reason": "close_forbidden",
    "policy_revision": "p1",
    "resource": "INC-1042"
  }],
  "next_after_seq": "42",
  "next_before_seq": null,
  "has_more": false
}
```

For the same ID, the detail object includes `call_id`, `request_id`, `credential_id`, `state`, `decision`, `reason`, `agent`, `owner`, `tool`, `integration_id`, `integration_revision`, `policy_revision`, `matched_rules`, `safe_summary`, `dispatch_reserved`, `target_receipt_ref` and ordered `events`. The blocked example has `matched_rules=["block-close"]`, `dispatch_reserved=false` and no receipt. A call's safe summary contains only its validated incident fields. Other events use the fixed fields in the [contract tables](#contract-tables). Omit raw arguments even when current fields happen to match them.

### Input and policy contract

`integration_id` is an immutable, tenant-local slug resolving to a UUID. Tool names are exact ASCII catalog entries. `incident.get` accepts only `incident_id`, matching `^INC-[0-9]{1,10}$`. `incident.close` adds a required integer `expected_version` in 1…2147483647 and `resolution` in `resolved` or `duplicate`. Reject unknown or repeated JSON keys, invalid UTF-8, ambiguous numbers, nulls, extra documents, compressed bodies, depth over 8 and nonconforming values. Reject before creating a valid call. Never merge body fields with identity or routing metadata.

A `policy/v1` document contains a stable policy ID, a schema version and a bounded list of up to 100 uniquely named rules. Each has `id`, `kind`, `agent_id`, `integration_id`, `tool`, `effect` and `reason`. Its only kind, `exact`, compares verified IDs and exact tool name. Use canonical IDs in storage. Translate controlled display names only at bootstrap. Reasons are fixed codes, never reflected input.

A `policy/v2` document can also have `groups`, and its rules two more kinds ([ADR 0013](adr/0013-conditions-groups-limits.md)). What a released version may contain never changes.

| Part of `policy/v2` | Meaning | Bounds |
|---|---|---|
| `groups` | Named sets of agents. A rule has either `agent_id` or `agent_group` | 20 groups, 200 agents each |
| `exact` | Applies to every request, as in `policy/v1` | |
| `conditional@1` | Applies if every condition in `params.resource` and `params.arguments` holds. A condition is `equals`, `in`, or a range with `at_least`, `at_most` or both | 50 values in a list |
| `limit@1` | Denies once this agent made `params.calls` calls of the tool in the `minute` or `hour` that just ended | 1 to 1000 calls |
| The document | At most 100 rules may apply to one agent, integration and tool | 200 rules, 64 KiB in canonical form |

This is an example policy, with names in place of the IDs. The agent may read two incidents, at most 20 times an hour, and a close always needs a review.

```json
{
  "schema": "policy/v2",
  "id": "incident-desk",
  "groups": { "triage": ["triage-bot"] },
  "rules": [
    { "id": "read-assigned", "kind": "conditional@1", "agent_group": "triage", "integration_id": "lab-tickets", "tool": "incident.get",
      "effect": "allow", "reason": "assigned_incident", "params": { "resource": { "in": ["INC-1042", "INC-1043"] } } },
    { "id": "read-hourly", "kind": "limit@1", "agent_group": "triage", "integration_id": "lab-tickets", "tool": "incident.get",
      "effect": "deny", "reason": "hourly_limit", "params": { "calls": 20, "per": "hour" } },
    { "id": "review-close", "kind": "exact", "agent_group": "triage", "integration_id": "lab-tickets", "tool": "incident.close",
      "effect": "require_approval", "reason": "close_needs_review" }
  ]
}
```

A condition answers yes, no or unclear. It is unclear if the request leaves the argument out. An unclear `allow` grants nothing. An unclear `deny` or `require_approval` denies a request that would otherwise get more, with the reason `condition_unclear`, and `matched_rules` then names that rule first.

The core installation resolves `triage-bot` and `lab-tickets` to their seeded IDs and sets the single rule's kind to `exact`. The enrollment denial is `agent_inactive` and a missing permission is `no_grant`. `policy_unavailable` is a 503 reason and never a decision. The API projects a safe reason code even when a sensitive rule name must stay in the audit view.

Validate the whole document before publishing. A document without a rule list is refused. An explicit empty list denies everything. Reject unknown kinds, unsupported effect/tool pairs, duplicate IDs, missing references and conditions that do not fit the input schema of the tool. Evaluate all matches over one immutable input, then apply `deny > require_approval > allow > default deny`. Within the winning category, the rule with the lowest ID decides. `matched_rules` lists it first and keeps every other match. Missing identity or invalid configuration never grants access. A read may be allowed. A close requires at least approval, even if an operator mistakenly proposes a direct grant. Publication rejects such a grant and the runtime checks the floor again with the reason `below_minimum_decision`.

Pass only the agent ID, integration ID, tool name, resource, typed arguments and the counted calls to the rules. `enforce` counts them inside the admission transaction and outside the rules, and only if the number can change the answer. A request counts if it was not denied, whatever became of it. A repeat with the same key is no new call. A review counts when the agent asks for it, not again when it resumes, and no longer if the configuration ended it. Agent status, integration revision and catalog digest are checked outside the rules. Optional versioned signal codes are planned. No clock, remote lookup or model inside rules. For planned detectors, a required detector timeout prevents dispatch. An optional missing result is `unknown`, never `clean`. Only an explicit deterministic rule can use a signal to narrow permissions. A signal cannot remove a denial or lower the approval floor.

## Contract tables

These tables are normative. Where another passage is less specific, follow the table. [Named checks](TESTING.md#p1-check-register) prove them. The HTTP schemas are in `contracts/rest`.

### Identifiers

| Identifier | Created by | Survives a retry | Where it goes |
|---|---|---|---|
| Provider tool-call reference | Model provider | No | Demo agent memory only. Never sent to Aegis. |
| `Idempotency-Key` | Calling agent, a fresh UUID per intent | Yes | Stored as a digest only |
| Request ID | Aegis, one per HTTP request | No | `Aegis-Request-ID` header on every response, `request_id` on the event |
| `call_id` | Aegis, once per accepted intent | Yes | Response body, call row, events |
| `event_id` | Aegis, one per ledger event | Not applicable | Ledger and management reads |

A retry gets a new request ID and the original `call_id`. The event keeps the request ID that caused it. The request ID is a header so that success and error bodies keep one shape. Ignore any client-supplied request ID.

### Outcomes on the agent listener

Evaluate in this order and stop at the first match. Every JSON error body has `reason`. Only a stored policy result has `decision` and `state`.

| Situation | Response and `reason` | Call row | Ledger event |
|---|---|---|---|
| Host not on the allowlist | 400 `invalid_host` | None | None, counter |
| More than 128 open requests on the listener | 503 `overloaded` | None | None, counter |
| Wrong media type or encoding, declared length over the limit | 415 `unsupported_media_type`, 413 `body_too_large` | None | None, counter |
| Missing, unknown, expired or revoked credential | 401 `unauthenticated` | None | None, counter |
| Agent quota exhausted | 429 `rate_limited` with `Retry-After` | None | None, counter |
| Body longer than the limit, or not complete within one second | 413 `body_too_large`, 400 `invalid_request` | None | None, counter |
| No free request slot or database connection | 503 `overloaded` | None | None, counter |
| Malformed body, bad retry key or approval ID, unknown tool or integration | 400 `invalid_request` | None | `request.rejected` |
| Known retry key, agent now disabled | 403 `agent_inactive`, no `call_id` or `decision` | Unchanged | `request.rejected` |
| Known retry key, different content | 409 `idempotency_mismatch` | Unchanged | `request.rejected` |
| Known retry key, older than 24 hours | 409 `retry_window_elapsed` | Unchanged | `request.rejected` |
| Known retry key, same content, no approval ID | Stored result with the original `call_id` | Unchanged | None |
| Approval ID that does not belong to this call | 409 `approval_mismatch` | Unchanged | `request.rejected` |
| Approval already closed | Current state of the call | Unchanged | None |
| Approval that expired or lost its basis | 410 `approval_expired`, 409 `approval_invalidated` | `expired` or `invalidated` | `approval.expired` or `approval.invalidated` |
| Approval still undecided and still valid | Current state of the call | Unchanged | None |
| Usable approval | As a permit below, with the original `call_id` | `dispatching` | `approval.consumed`, `call.permitted` |
| New request, no usable active policy | 503 `policy_unavailable` | None | None |
| New request, agent disabled | 403 `agent_inactive` | `denied` | `call.denied` |
| New request, deny rule matches | 403 with the rule's reason, here `close_forbidden` | `denied` | `call.denied` |
| New request, no rule matches | 403 `no_grant` | `denied` | `call.denied` |
| New request, a limit is used up | 403 with the reason of the limit | `denied` | `call.denied` |
| New request, a stricter rule cannot be evaluated for it | 403 `condition_unclear` | `denied` | `call.denied` |
| New request, review needed over MCP | Denied with `review_unsupported` | `denied` | `call.denied` |
| New request that the policy does not deny, the operator did not list its object | 403 `resource_not_listed` | `denied` | `call.denied` |
| Permit or review while dispatch is closed | 503 `awaiting_checkpoint` or `dispatch_frozen` | None | None, counter |
| Permit or review for an integration that cannot dispatch | 503 `dispatch_disabled`, transaction rolled back | None | None, counter and error log |
| Permit, no free dispatch slot | 503 `overloaded`, transaction rolled back | None | None, counter |
| New request, review needed, the resource has an open write or review | 409 `write_unresolved` or `review_pending` | None | `request.rejected` |
| New request, review needed, five reviews of this agent are open | 429 `too_many_pending` | None | `request.rejected` |
| New request, review needed | 202 `approval_required` | `pending` | `approval.requested` |
| New request, permitted | Result of the dispatch, see [call states](#call-states) | `dispatching`, then the outcome | `call.permitted`, then the outcome |
| Database unavailable, append failed or commit uncertain | 503 `storage_unavailable` | None confirmed | None confirmed |

- Storage can fail at any point after the size checks. The 503 then replaces every later row.
- An agent that sends no valid credential never makes the gateway wait for a body, so an oversized chunked body without one gets 401 and not 413.
- A request holds a slot only after its body has arrived. A slow sender therefore holds nothing that others need. One agent can use at most half of the dispatch slots.
- A disabled agent still holds a valid credential, so it gets 403. A revoked credential or an old epoch gets 401.
- A `request.rejected` event stores a fixed `validation_code` in `safe_summary`: `malformed_json`, `duplicate_key`, `unknown_field`, `invalid_value`, `unknown_tool`, `unknown_integration`, `bad_retry_key`, `bad_approval_id` or the refusal reason from the table. Fields that failed validation are null. If this append fails, still return the rejection and count the lost event. A rejection grants nothing.
- After a 503 or a lost connection, repeat the same body with the same key and, if one was sent, the same approval ID. The retry either returns the stored result or makes the first decision. The caller never infers a verdict from a 503.

### Call states

| From | To | Event |
|---|---|---|
| New | `denied` | `call.denied` |
| New | `dispatching` | `call.permitted` |
| `dispatching` | `succeeded` or `failed` | `call.succeeded` or `call.failed` |
| `dispatching`, a read | `abandoned` | `call.abandoned` |
| `dispatching`, a write | `unknown` | `call.unknown` |
| New | `pending` | `approval.requested` |
| `pending` | `approved` or `rejected` | `approval.granted` or `approval.rejected` |
| `pending` or `approved` | `expired` or `invalidated` | `approval.expired` or `approval.invalidated` |
| `approved` | `dispatching` | `approval.consumed` and `call.permitted` |
| `unknown` | `reconciled` | `call.reconciled` |

Database constraints, triggers and row policies refuse every other transition. `outcome_unknown` is the API reason for the state `unknown`. A read has no effect and no receipt, so an interrupted read ends as `abandoned` and never becomes `unknown`.

A resumed or permitted call answers 200 on success. A definite failure is 502, a target timeout of a read is 504 `target_timeout` and a changed target version is 409 `target_conflict`. A reservation that was never sent, because it was too old or its commit was not confirmed, is 502 `dispatch_expired`. An uncertain write is 504 `outcome_unknown`. After an operator resolved it, a repeated request answers 200 for `effect_confirmed` and 502 for `no_effect`, because the write did not happen. A repeated request gets the stored state with `replayed: true` and no target data. `GET /v1/calls/{id}` answers 200 for every stored call.

Event kinds outside the call states are `system.bootstrapped`, `schema.migrated`, `agent.created`, `agent.disabled`, `agent.enabled`, `agent.rotated`, `agent.renewed`, `agent.owner_changed`, `membership.changed`, `integration.changed`, `workload.bound`, `policy.published`, `session.opened`, `session.closed`, `request.rejected`, `dispatch.frozen`, `dispatch.unfrozen`, `audit.key_rotated`, `binding.key_rotated`, `ledger.recovered`, `ledger.repaired` and `ledger.trimmed`. The last five come only from [offline commands](#bootstrap-and-secret-files).

### Database roles

The PostgreSQL image's initial superuser creates these roles and the database, then is not used again. No Aegis process receives its password.

| Role | Used by | Allowed | Notable refusals |
|---|---|---|---|
| `aegis_owner` | One-off `migrate`, `seed` and `admin` | Owns objects and routines | Not a superuser, no BYPASSRLS, absent from serving containers |
| `aegis_enforce` | Agent listener | Read agents, agent credentials, workload bindings, integrations, revisions and policies. Insert calls and approvals and move them along the states that belong to enforcement. Run the shared configuration lock, head lock, append, reviewer check and token renewal routines. Write and lease the messages of the outbox. | No configuration change, no vote, no direct write to events or heads, no access to sessions |
| `aegis_manage` | Management and verifier listeners | Read labels, memberships, reader credentials, policies, calls, approvals, checkpoints and events. Write sessions, agents, agent credentials and policies. Vote, reconcile an unknown call, move the "not before" time of a workload binding. Run the exclusive configuration lock, freeze, checkpoint, head lock and append routines. | No agent credential digests, no other call change, no direct write to events, heads or checkpoints, no change to people, roles or integrations |
| `aegis_export` | One-off `export` | Read events, heads and policy revisions | No writes, no credentials, no sessions |

- PostgreSQL requires `UPDATE` privilege for [`SELECT … FOR SHARE`](https://www.postgresql.org/docs/18/sql-select.html). Keep that privilege out of the serving roles. The owner's SECURITY DEFINER routines take the configuration and head locks. Each has a fixed search path, checks the tenant setting and has no PUBLIC execute grant. The head lock routine returns the last sequence, tag and database time.
- Only the owner and enforcement may call PostgreSQL's advisory lock functions directly. The export role could otherwise hold the configuration lock and stop every decision. `deploy/postgres/10-roles.sh` sets this when the database is created, and `serve` refuses a database without it. The management role can still stop decisions, through its own lock routines and the freeze.
- Every tenant table has forced row security. An absent or empty tenant setting matches no row. Row policies also hide agent credentials from management and reader credentials from enforcement. A view shows management the public part of agent credentials.
- `verify` has no database access. It reads an export, a saved head and the audit public key. It never receives the private key.

### Transaction rules

1. Use Read Committed. Set the tenant locally, then take the shared configuration lock before reading any configuration. Later statements then see every change committed before the lock. Do not use Repeatable Read here because its snapshot can predate the lock. A fair advisory lock comes before the row lock. Row locks alone let new readers pass a waiting writer, so steady traffic could delay a revocation or a freeze without end. A sign-in and a sign-out take the same lock, and a sign-in checks identity, status and roles under it.
2. Claim the retry key with an insert that does nothing on conflict. A concurrent duplicate waits for the first transaction. If no row was inserted, read the committed row in a new statement and compare fingerprints. Do the same before refusing a review request, because the open review may belong to an equal request.
3. Lock in the order configuration, call, approval, agent, session, audit head. Bound lock and statement waits inside the 100 ms deadline. PostgreSQL ends a serving or administration session that is idle inside a transaction for five seconds, so a stalled process does not keep its locks.
4. Require `synchronous_commit` to be on. Only a plain error of the server confirms a rollback. Treat a fatal error, a cancellation or a lost connection during commit as uncertain and discard that connection. Never send for an uncertain reservation. End it as `failed` with `dispatch_expired`, matched by its dispatch time, as [ADR 0008](adr/0008-mvp-contracts.md) describes. Recovery signs that event for the system, like every other one of its events.
5. Take the event time from the head lock routine. Order events by sequence, never by time.

### Tool catalog

`ports` defines a read-only catalog. It returns an immutable descriptor per tool: exact name, title, effect, input and output schema, typed decoder, minimum decision and the name of the required argument that identifies the resource. Enforcement, the console and the comparison with signed events all read the resource through that name. A request with an empty resource is malformed. The decoded arguments supply the safe projection. Each connector has numbered tool sets, and `Tool.Since` names the set that introduced a tool. A set has one digest. An integration revision stores the digest that the operator applied and keeps exactly those tools. A later tool waits for `admin apply`. A changed tool, or a rollback to a release that does not know the set, closes only that connector's integrations. The integrations page, the health page and a warning at the start name them, and `/readyz` stays 200, because the rest still works ([ADR 0010](adr/0010-upgrades.md)). `connectors` owns the descriptors and `cmd/aegis` injects them. `gateway` uses the decoder and `enforce` uses the minimum decision. `manage` uses the descriptors to check and preview policies. A descriptor cannot invoke a connector, so this adds no path from management to dispatch.

The catalog holds `incident.close`, `incident.get` and `issue.get`. The core installation disables dispatch for the first two, and none of its rules covers `incident.get`, which makes default denial testable.

### Bootstrap and secret files

The operator chooses a directory outside the checkout. A one-off `init` mode fills it before the first start. It needs no database.

| File | Read by |
|---|---|
| `postgres_admin_password` | PostgreSQL initialization only |
| `db_owner_password` | PostgreSQL initialization, `migrate`, `seed`, `admin` |
| `db_enforce_password`, `db_manage_password` | PostgreSQL initialization, `serve` |
| `db_export_password` | PostgreSQL initialization, `export` |
| `action_binding.key` | `serve`, `seed`, `admin` |
| `audit_signing.key` (private) | `serve`, `seed`, `admin`, upgrading `migrate` |
| `audit_verify.pub` (public) | `verify`, `checkpoint` |
| `audit_retired.pub` (public, after a key change) | `serve`, `admin` |
| `agent.token` (lab only) | `seed`, host demo agent |
| `reader.token` (lab only) | `seed`, the operator at sign-in |

- `init` writes all files or none. It leaves a complete set unchanged. It refuses a partial set and names the missing files. It never prints a value. `--pilot` leaves out the two tokens of the lab.
- A token is `aegis_agt_` or `aegis_rdr_`, a 16-digit hex key ID, `_` and 64 hex digits from 32 random bytes. `seed` stores the key ID and the SHA-256 digest of the whole token.
- A key ID is the first 16 hex digits of SHA-256 over `aegis.keyid.v1`, one zero byte and the key. For the audit pair, hash the public key. Bootstrap records both key IDs. `serve` refuses to start when a mounted key does not match. It also refuses a database whose tables or functions lost their owner, their privileges or their row security.
- `seed` creates the tenant, the key IDs, the ledger head and the first policy. In pilot mode the policy has no rule and nothing else exists. Only demo mode adds the people, the agent and the integration of the lab.
- `seed` runs in one transaction. If every slug, digest, key ID and the policy document already match, it changes nothing and appends nothing. Any difference exits nonzero, names the conflicting item and changes nothing.
- Migrations that run before bootstrap have no tenant or ledger, so they are recorded only in `schema_migrations`. Bootstrap then appends the first event, `system.bootstrapped`, with the schema version. Every migration of an existing installation appends `schema.migrated` in its own transaction.
- `admin apply` brings people, roles, integration revisions and OAuth clients to the state in a file. It is the only way to change them. `admin unfreeze` reopens dispatch after the verifier has confirmed the ledger again. `admin publish --revision p2` shows how the decisions change if a stored policy revision becomes active again, and changes nothing. With `--replaces p9 --publisher <operator>` it publishes the revision as a new one, if p9 is still the active one, and says once more what changed. The operator then cannot vote on its reviews. Use it if the console cannot publish, for example because this release cannot evaluate the active policy. `admin recover`, `admin rotate` and `admin repair` bring a restored copy back, change a key and put one damaged event back ([ADR 0014](adr/0014-recovery-and-keys.md)). `admin trim` removes old events that were archived ([ADR 0019](adr/0019-retention.md)). All need the owner role and the signing key, so run them offline. The [operations guide](OPERATIONS.md) has the steps.
- The full lab adds connector credentials, OAuth client secrets and certificates to the same directory. `lab certs` creates them for the lab only.
- Restrict the directory to the operator's account. On Linux `deploy/lab.ps1` does this. On Windows it is an NTFS permission that neither a container nor the script checks, so check it on the host before the first start.

### Export and saved head

- An export is UTF-8 JSON Lines. The first line has `format` set to `aegis.export.v1`, `tenant_id`, `first_seq`, `last_seq`, `previous_tag` and `exported_at`. Each following line is one canonical event including its tag.
- A saved head has `format` set to `aegis.head.v1`, `tenant_id`, `seq`, `tag`, `key_id` and `saved_at`. Store it outside the database and the export directory.

| `verify` result | Exit code | Meaning |
|---|---:|---|
| Verified | 0 | The chain is valid and contains the saved head. Report any newer events as valid but unanchored. |
| Mismatch | 1 | An event was changed, reordered, removed or cut off before the saved head. Report the first bad sequence or missing range. |
| Incomplete | 2 | The public key, saved head or range is missing, or a valid transition names a key that was not supplied. Never report this as verified. |

A wrong command line or a head that cannot be saved also exits with 1. The error then says so and no `mismatch` status is printed.

An event signed by any other key, or naming a key that no valid transition announced, is a mismatch. Take trusted public keys only from the operator, never from the export.
