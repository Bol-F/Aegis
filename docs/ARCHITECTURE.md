# Aegis architecture

**Phases P1 to P4 are implemented · 23 December 2026 · P5 and P6 are proposals**

Aegis authorizes tool calls from registered agents. An agent asks for a named operation on a resource. Aegis checks the agent, the operation and its arguments against an active policy, then either refuses, asks a person to review, or uses a narrowly scoped credential to contact the target. An investigator can follow one call from request to decision to observed outcome. This protection applies only to routes the operator forces through Aegis.

Start with [the first demonstration](#first-demonstration) and [the delivery checks](ROADMAP.md). See [risks and limits](THREAT_MODEL.md), [stack and research](STACK.md), [operator screens](UI.md), [coding rules](../AGENTS.md) and [decision records](#decision-records). Text about P5 and P6 describes future work. The [check registers](ROADMAP.md) say what was tested and what was not.

**Find a decision quickly**

- [Deployment](#system-context) · [component ownership](#components-and-ownership) · [assumptions](#scope-and-assumptions)
- [Admission](#common-admission) · [allow](#allowed-read) · [deny](#blocked-write) · [review](#human-review-and-resume) · [outage](#outage-and-ambiguous-delivery)
- [Contract tables](#contract-tables) · [outcomes](#outcomes-on-the-agent-listener) · [states](#call-states) · [database roles](#database-roles) · [bootstrap](#bootstrap-and-secret-files)
- [REST](#interfaces) · [MCP](#mcp-profile-in-p4) · [identity](#identities-isolation-and-secrets) · [data and audit](#storage-and-verifiable-evidence)
- [Latency](#capacity-and-failure-budgets) · [folder map](#repository) · [extension files](#three-extension-recipes) · [migrations](#compatibility-and-migration)

## Scope and assumptions

- One developer, one region, one customer per installation, one configured tenant per running process. Several agents and humans may share that tenant. Multi-tenant hosting needs a separate review.
- The first customer controls network routes, target credentials and an existing identity provider. Agents cannot reach the protected target directly. Test this from the agent network. Without that restriction Aegis is an optional proxy.
- Start with synthetic incidents, then one customer-controlled ticket API matching the contract below. The only write closes one incident with a known version. No generic URL, free-form SQL, shell command or arbitrary HTTP body.
- Initial planning load is 10 calls/s sustained, a burst of 20, one small team, bodies up to 16 KiB and a local database. Timings and capacities are targets unless [a measurement](#measured-in-the-lab) is named.
- A real model may cost money. The developer supplies a compatible account and sends only synthetic input. Tests run offline. A model never participates in the gateway decision.
- The customer accepts unavailable tools during outages and a manual resolution step when a remote effect is uncertain. These assumptions need pilot validation.

### Release boundary

**MVP = P1 through P4.** P1 proves a denial. P2 adds an agent inventory, human sign-in, revocation, versioned policy publication and one read connector. P3 adds independent approval and one conditional write. P4 exposes the same read operation to authenticated MCP clients. The audit trail and an investigation UI start in P1.

**Later.** P5 adds an outbound MCP connector, bounded injection and leak signals, alerts and SIEM delivery. P6 adds workload attestation and scale changes only when measurements justify them. The roadmap distinguishes an endpoint that speaks MCP to an agent from a client that calls a third-party MCP server.

**Out of scope.** Drop automatic agent discovery claims, model training, a generic red-team service, arbitrary agent execution, direct database proxying, a second SIEM, a plugin marketplace and an emergency bypass switch. Keep defensive regression cases as tests. A detector cannot establish intent or guarantee clean responses.

## System context

Each subgraph encloses a trust boundary. Arrows name the only intended paths. The core installation of P1 has no identity provider, verifier or reachable target. The model link belongs to the agent.

```mermaid
flowchart TB
  subgraph clients["Untrusted workloads"]
    A["Agent host"]
    L["Model provider"]
    A -->|"Synthetic input in P1"| L
  end
  subgraph people["Operator device"]
    B["Analyst or reviewer browser"]
  end
  subgraph product["Aegis process"]
    G["Enforcement listener"]
    M["Management listener and UI"]
    X["Verifier listener"]
  end
  subgraph data["Private persistence"]
    P[("PostgreSQL")]
  end
  subgraph customer["Customer services with separate credentials"]
    I["Identity provider"]
    T["Ticket service"]
    V["Independent verifier"]
  end
  V -->|"Client certificate, public key only"| X
  X -->|"Evidence and reports"| P
  A -->|"Tool request"| G
  B -->|"Human session"| M
  M -->|"Sign in from P2"| I
  G -->|"Pinned verification keys from P4"| I
  G -->|"Decision and evidence"| P
  M -->|"Administration and review"| P
  G -->|"Authorized request only"| T
```

The gateway accepts untrusted data. Tool descriptions, model content, returned data, browser strings and client trace IDs carry no authority. Management access lives on a private listener. Traffic controls must also deny agent access to management, database, metadata endpoints and secret mounts. The listeners share a process and its compromise boundary.

## Components and ownership

One Go binary starts two HTTP listeners with distinct routers, database roles, pool limits and timeouts. An installation that requires checkpoints adds a third listener for the verifier, which always asks for a client certificate ([ADR 0008](adr/0008-mvp-contracts.md)). One PostgreSQL instance provides identities, active revisions, serialization and evidence. Serve the built UI from the management listener. No queue, separate policy service, cache service, reverse proxy or telemetry collector is required. Use native TLS in pilot mode. The gateway never calls a management HTTP endpoint.

In the core installation the host operator is trusted and the agent is a developer-run client on that host. The private management listener is enforced by credentials on loopback. The full lab puts agents, operators, targets and the verifier on separate container networks, and `deploy/lab.ps1 isolation` tests them from an agent's network. A pilot needs the same test in the customer's network. Local isolation alone does not demonstrate a production egress boundary.

```mermaid
flowchart TB
  subgraph api["Untrusted input boundary"]
    R["REST and MCP adapters"]
    U["Management API and static UI"]
  end
  subgraph app["Trusted Go process"]
    E["Enforce one typed action"]
    C["Manage agents, revisions and reviews"]
    D["Pure rules and optional signals"]
    J["Audit writer"]
    O["Bounded connector"]
  end
  subgraph db["Role and row policy boundary"]
    S[("PostgreSQL state and ledger")]
  end
  subgraph target["Independent service"]
    T["Approved ticket endpoint"]
  end
  R --> E
  U --> C
  E --> D
  E --> J
  C --> J
  E -->|"Read and reserve"| S
  C -->|"Read and publish"| S
  J -->|"Same transaction"| S
  E -->|"After durable permit"| O
  O --> T
  N["Sender of messages"] -->|"Lease a message"| S
  N -->|"No decision comes back"| H["Chat of the reviewers"]
```

**Enforcement** authenticates agents, normalizes input, obtains a consistent configuration, invokes policy and coordinates the audit and dispatch transactions. Only this path can invoke a connector. **Management** handles human sessions, membership checks, inventory, policy previews, publication, approval votes and event queries. It cannot dispatch on behalf of a reviewer.

**Rules** and **detectors** consume immutable input without network or database access. **Connectors** describe the request of a typed operation and judge the answer. One shared package sends it to a fixed destination. **Evidence** canonicalizes safe fields, appends records and verifies exports. The **sender of messages** tells people that a review waits. It reads only the outbox and can decide nothing. **PostgreSQL adapters** implement narrow storage ports and transaction handles. They contain no policy. Only the composition root assembles concrete providers.

## First demonstration

`deploy/compose.yaml` runs this smallest path. `deploy/compose.lab.yaml` adds the later phases to it. The target is deliberately unreachable in P1. A denial must come from an active rule, even though there is also a hard stop on dispatch.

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

7. Enter the separate reader token in the local sign-in form. Poll the event feed every two seconds. Locate that ID, open it and check the agent, rule, reason, policy revision and zero dispatches. Verify one `call.denied` row, one terminal call and no outbound attempt. The UI must still show it after restart. [P1 acceptance](ROADMAP.md#p1--one-live-denial) specifies the negative cases.

### Where P1 lives

- `deploy/` defines the local PostgreSQL volume, private network, secret mounts, host loopback publishing and two build stages for web assets and Go. Every image is pinned by digest. The `/readyz` probe must pass before the demo client starts.
- `migrations/` and `internal/postgres/` implement the P1 subset below. `cmd/aegis/` exposes the modes init, migrate, seed, admin, serve, export, verify, checkpoint and healthcheck. The last one lets a shell-free image query its own probes. The tenant UUID, mode, listener addresses and secret file locations come from operator configuration. `serve` refuses absent keys, a missing active revision or a mismatched tenant.
- `internal/model/` and `internal/ports/` carry the action and transaction contract. `internal/gateway/` decodes it, `internal/identity/` authenticates, `internal/enforce/` coordinates, `internal/policy/rules/` matches and `internal/evidence/` appends. The integration of P1 uses the connector `disabled@1`, which rejects and counts every invocation. The HTTP connector `tickets@1` arrived with P2.
- `internal/manage/` serves the session, events and detail endpoints, and `web/src/screens/` shows them. `cmd/demoagent/` reads the gateway address, agent token, model ID and provider credential from host-side configuration. Preserve the model's function-call reference for its reply. Never pass it as a policy or identity field.

### P1 evidence on the wire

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

This is the policy of the first demonstration in M2.5, with names in place of the IDs. The agent may read two incidents, at most 20 times an hour, and a close always needs a review.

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

P1 resolves `triage-bot` and `lab-tickets` to their seeded IDs and sets the single rule's kind to `exact`. The enrollment denial is `agent_inactive` and a missing permission is `no_grant`. `policy_unavailable` is a 503 reason and never a decision. The API projects a safe reason code even when a sensitive rule name must stay in the audit view.

Validate the whole document before publishing. A document without a rule list is refused. An explicit empty list denies everything. Reject unknown kinds, unsupported effect/tool pairs, duplicate IDs, missing references and conditions that do not fit the input schema of the tool. Evaluate all matches over one immutable input, then apply `deny > require_approval > allow > default deny`. Within the winning category, the rule with the lowest ID decides. `matched_rules` lists it first and keeps every other match. Missing identity or invalid configuration never grants access. A read may be allowed. A close requires at least approval, even if an operator mistakenly proposes a direct grant. Publication rejects such a grant and the runtime checks the floor again with the reason `below_minimum_decision`.

Pass only the agent ID, integration ID, tool name, resource, typed arguments and the counted calls to the rules. `enforce` counts them inside the admission transaction and outside the rules, and only if the number can change the answer. A request counts if it was not denied, whatever became of it. A repeat with the same key is no new call. A review counts when the agent asks for it, not again when it resumes, and no longer if the configuration ended it. Agent status, integration revision and catalog digest are checked outside the rules. P5 adds optional versioned signal codes. No clock, remote lookup or model inside rules. In P5 a required detector timeout prevents dispatch. An optional missing result is `unknown`, never `clean`. Only an explicit deterministic rule can use a signal to narrow permissions. A signal cannot remove a denial or lower the approval floor.

## Contract tables

These tables are normative for P1 to P4. Where another passage is less specific, follow the table. [Named checks](ROADMAP.md#p1-check-register) prove them. The HTTP schemas are in `contracts/rest`.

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

| From | To | Event | Phase |
|---|---|---|---|
| New | `denied` | `call.denied` | P1 |
| New | `dispatching` | `call.permitted` | P2 |
| `dispatching` | `succeeded` or `failed` | `call.succeeded` or `call.failed` | P2 |
| `dispatching`, a read | `abandoned` | `call.abandoned` | P2 |
| `dispatching`, a write | `unknown` | `call.unknown` | P3 |
| New | `pending` | `approval.requested` | P3 |
| `pending` | `approved` or `rejected` | `approval.granted` or `approval.rejected` | P3 |
| `pending` or `approved` | `expired` or `invalidated` | `approval.expired` or `approval.invalidated` | P3 |
| `approved` | `dispatching` | `approval.consumed` and `call.permitted` | P3 |
| `unknown` | `reconciled` | `call.reconciled` | P3 |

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

The catalog holds `incident.close`, `incident.get` and, since M3, `issue.get`. P1 disables dispatch for the first two. No P1 rule covers `incident.get`, which makes default denial testable.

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

## One call through the system

### Common admission

1. Require the correct host and transport, check the declared size and type, then authenticate, apply the quota, read the body and take a slot. Derive tenant and agent from configuration and verified credentials. Reject forged identity fields. Invalid credentials produce a generic 401. Do not invent a tenant or persist attacker-controlled values. Count pre-auth and quota failures in bounded operational counters. Authenticated validation failures produce redacted `request.rejected` events where storage is available. The [outcome table](#outcomes-on-the-agent-listener) lists every case.
2. Resolve the registered operation, validate arguments and construct a typed action. Compute a keyed fingerprint of the canonical request fields with a dedicated binding key. The caller supplies a random retry key, never the audit ID. Defaults, if introduced, must be expanded before hashing and execution.
3. Start a short Read Committed transaction under the [transaction rules](#transaction-rules). Set the tenant locally. Take a shared lock on the tenant configuration row through its lock routine, then recheck agent status, credential epoch, tool mapping, active policy and integration. All permission-changing management writes lock the same row exclusively and increment its generation. This defines the authorization point. A revocation that commits first wins. Work already committed for dispatch may finish.
4. Atomically claim the unique retry key and lock the call. On conflict read the existing row. Same principal, key and request return stored safe status only. Different content gets 409. Recheck access before disclosing status. The only permitted transition on a repeated request is the explicit approved resume below. Lock in order — configuration, call, approval, audit head. Use [PostgreSQL row locks](https://www.postgresql.org/docs/current/explicit-locking.html) and bounded lock waits. Never hold a transaction across network I/O.
5. Evaluate policy. Append decision and any necessary state changes in that same transaction. Require a confirmed [synchronous commit](https://www.postgresql.org/docs/current/wal-async-commit.html) before returning a policy result or sending an outbound request. The caller never selects the target address, credential or policy revision.

### Allowed read

1. In P2, a registered agent requests `incident.get` for INC-1042. An exact read grant matches. Reserve the call as `dispatching` and append `call.permitted` with the rule and revision. This records permission. Only a later outcome can confirm success.
2. After commit, the one winning request handler builds a fresh authenticated request to the pinned service. It passes only the validated ID. No inbound Bearer token, headers, cookies or proxy settings travel downstream.
3. Validate the status and the bounded response. In a second transaction update the call and append `call.succeeded` or `call.failed`. A malformed or unsafe result is withheld. Return the approved projection only after commit. If the second commit fails, apply the outage rules.
4. The management feed reads committed rows. Its detail view joins the call, matching revision and related events by tenant and call ID. Traces are optional.

### Blocked write

1. In P1, `block-close` wins for `triage-bot`. Insert the call as `denied` and append `call.denied` with `close_forbidden`. Commit.
2. Return 403 with the call ID. No credential is fetched and no connector runs. A denial is terminal. Neither retry nor a human vote can override it. A later policy change requires a new request.

### Human review and resume

1. In P3, use a different agent, `resolver-bot`, with `require_approval` on `incident.close`. Create a `pending` call and approval in one transaction. Append `approval.requested`. Return REST 202 with `approval_id`, `call_id`, `expires_at` and a status location. Close the connection. No worker holds the action.
2. The binding covers tenant, call ID, agent, owner, credential epoch, integration ID and revision, catalog digest, tool, full normalized arguments and policy revision. It leaves out the configuration generation, so an unrelated change does not cancel every review ([ADR 0008](adr/0008-mvp-contracts.md)). Use a domain-separated HMAC of canonical bytes. Store only its digest and the safe structured review fields. Expire by database time after `reviews.minutes`, five if nothing is set and never more than eight hours. The vote starts a new time of `reviews.use_minutes` for the agent, five or at most sixty ([ADR 0016](adr/0016-review-time.md)). The same transaction puts a message for the reviewers into the outbox. Its delivery changes nothing here ([ADR 0017](adr/0017-notifications.md)).
3. A distinct reviewer signs in, reads the exact target, version and resolution, then approves or rejects using the current record version. The agent's owner, the publisher of the policy and any operator cannot vote. Lock and compare the record version, the agent, owner, policy and integration that the review was bound to, reviewer eligibility and deadline. Write the vote and `approval.granted` or `approval.rejected` atomically. A grant changes the call to `approved`. A rejection ends it as `rejected`. Voting sends nothing to the target.
4. The original agent polls status, then repeats the original REST body and retry key with `Aegis-Approval-ID`. Reauthenticate, recompute the binding, recheck reviewer membership and reevaluate policy against current configuration. Demand the same approval requirement and revision. Reject changed arguments with 409. Mark stale configuration, revoked reviewer or expiry as `invalidated` or `expired`. A reviewer or agent that was disabled in the meantime does not count as unchanged, even if someone has undone it. Where checkpoints are required, a vote from before the last start of Aegis or of the database is `invalidated` too. One resource can have one open review, and one agent five. Require a fresh request to start over.
5. Under the same locks, change exactly one still-valid grant to `consumed`, reserve `dispatching` and append `approval.consumed` and `call.permitted` together. Only the transaction winner dispatches. Use the original call ID as the target idempotency key and require the reviewed target version. A stale target fails with no retry. Record the observed result as for a read.
6. A bounded in-process sweep runs every five seconds and closes overdue pending and approved rows once. Status reads calculate effective expiry even if the stored state lags. Every vote and resume checks the deadline independently. A dead sweeper cannot extend authority.

### Outage and ambiguous delivery

1. If the listener is down the agent sees a connection error or timeout. The client must stop. Network policy and target-side credentials prevent direct fallback. An unreachable process cannot log an attempt. Monitor connection failures from the client.
2. An expired verification key, missing active snapshot, storage outage, audit lock timeout or uncertain first commit causes **fail closed**. Return 503 if possible. Never dispatch on an uncertain commit. Retry only with the same key. A valid explicit deny remains 403 when it could be durably recorded.
3. If only the UI or management listener fails, existing policies can still authorize ordinary calls using the database. New approvals wait and expire. Telemetry or SIEM failure never grants access and never substitutes for a ledger append.
4. A crash after reservation, a write timeout, a lost response or failed completion commit can leave a real effect unknown. Return `outcome_unknown` with the call ID where possible. The in-process reconciler checks every five seconds, marks reservations older than 30 seconds `unknown` and appends `call.unknown` exactly once by conditional update. It leaves out those that this process knows it never sent and withdraws them. The outbound client stops waiting after five seconds. Reconcile using the target's operation receipt and add a separate operator attestation. Do not resend or silently rewrite history.
5. Block new conflicting writes to the same integration and incident while a write is dispatching or unknown. Enforce this with a partial unique constraint. Require a confirmed receipt or verified no-effect finding to release it. If the target offers neither, leave it blocked. Transport delivery across two independent systems has no exactly-once guarantee.

## Interfaces

The machine-readable schemas in `contracts/rest` are authoritative for fields and status codes. The integration tests compare every answer with them, and `TestContracts` causes every declared one except 500 and three 503 answers that need a full server. This section explains the behavior. Use JSON, UUID identifiers, UTC RFC 3339 timestamps, fixed reason codes and opaque cursor pagination. Never include stack traces, unfiltered tool responses or credentials in errors.

### Agent listener

- `POST /v1/calls` requires Bearer authentication and `Idempotency-Key`. A new completed result returns 200 with `call_id, decision, state, reason, policy_revision, result`. A pending review returns 202 as above with `decision=require_approval`. A resumed grant has `decision=allow`. A repeat of a completed call returns status and `replayed=true` without a stored tool body. Repeat an identical denial as 403. Fetch data afresh with a new key if authorized.
- From P2, `GET /v1/calls/{id}` returns only the caller's safe status, reason, approval reference and expiry if present. No tool payload or reviewer identity. Unknown and inaccessible IDs both return 404. P1 clients resolve uncertainty by repeating the request with the same key. Only this agent may supply the optional approval header. A retry without it never initiates dispatch.
- From M4, `POST /v1/token` gives the caller a new token in place of the one that it presents, if an operator allowed it, and answers `token, expires_at, renewable_until`. Otherwise it is 403 `not_renewable`. The request has no body ([ADR 0018](adr/0018-token-renewal.md)).
- Use 400 for malformed input, 401 for invalid credentials, 403 for denied actions, 409 for mismatches, stale state or an unresolved write, 410 for expired review, 413 for size, 415 for a wrong media type, 429 for exhausted quota, 502 for a definite failure, also one that an operator confirmed, 503 for unavailable dependencies and 504 for a target timeout. Provide `reason` in error bodies and the server request ID in the `Aegis-Request-ID` header of every response. Include `call_id` once assigned: a body with it is a call result, whatever the status, and a body without it is an error. A transport error carries no inferred policy verdict. Check status after any uncertainty, using a same-key retry in P1.
- Keep caller keys unique for at least 30 days and require clients never to reuse a key for a new intent. Reject replays past the supported retry window of 24 hours with 409 `retry_window_elapsed` while the tombstone exists. Never evict unresolved calls. Target receipts must survive the reconciliation period.

### Management listener

- `POST /api/v1/session` exchanges a JSON body containing only `reader_token` for a browser session cookie and 200 with the reader profile. It returns 401 on failure, limits attempts and exists only in demo mode. From P2, `/auth/login` and `/auth/callback` sign people in. The state, nonce and PKCE verifier of an attempt travel in a sealed cookie, so an attempt needs no stored row. `DELETE /api/v1/session` revokes the current session. `GET /api/v1/me` returns display name, tenant label, roles and a CSRF token.
- A request with the header `Aegis-Background: 1` does not count as activity. The console sends it with every poll that no person caused, so an unattended page reaches the idle limit. A client can only shorten its own session with it.
- `GET /api/v1/events?after_seq=0&limit=50` returns `items, next_after_seq, has_more` in ascending tenant sequence. Absent values are null. Default 50, maximum 100. Use `before_seq` instead for newest-first history. Omit both to get the newest page, also newest first. Descending pages return `next_before_seq` as well. `next_after_seq` is the highest sequence examined, even when a filter excluded it, so polling can start from the first page. Both cursors together are invalid. Filter with `from`, `to`, `agent`, `tool`, `call_id` or `decision`. One page examines at most 50,000 events, so a filtered page can be short or empty and still have more.
- `GET /api/v1/calls?state=unknown` returns `items, next_cursor, has_more`: the calls that are in this state now, by creation time, `order=newest` or `order=oldest`. An event says what was true once, so only this list answers "which calls are unknown now". It reads the call records, which carry no signature. The page of one call compares its record with the signed events. For a developer one page examines at most 50,000 calls of that state, so a page can be short or empty and still have more. Such a page can end at a call of another owner, so `next_cursor` is sealed. It works for the same person, state and order until Aegis restarts.
- `GET /api/v1/calls/{id}` expands the safe timeline, target label, safe fields, revision, matching rule IDs and any approval or reconciliation. The server checks the signature of every event it shows and compares the call record with its newest event. Any difference is reported as `mismatch`.
- P2 `GET /api/v1/agents` and `GET /api/v1/agents/{id}` show owner, status, epoch, eligible tools and last use. `POST /api/v1/agents` accepts a name and owner and issues one single-display credential. `POST /api/v1/agents/{id}/rotate` advances the epoch and invalidates prior credentials. `PATCH /api/v1/agents/{id}` changes status or owner. Integration routes and secret references are operator-provisioned, read-only via `GET /api/v1/integrations`. Never send secret values back on reads.
- P2 `GET /api/v1/health` returns authenticated readiness, last event time, unresolved call count and aggregate latency. P3 adds the last verified sequence, verification status and report time. P5 adds export lag.
- Private probes `/livez` and `/readyz` on the management listener return only 200 or 503 with no body and need no session. Liveness checks the process. Readiness checks schema compatibility, database, essential keys and active configuration. One result is shared for a second, so probes cannot occupy the database. An evidence freeze or a missing checkpoint does not change readiness, because denials, sign-in and investigation keep working.
- P3 `GET /api/v1/evidence?after_seq=N` supplies canonical records to the independent verifier only, with the end of the ledger in the header `Aegis-Ledger-End`. `POST /api/v1/checkpoints` accepts its report with sequence, tag and status. Both exist only on the verifier listener, which requires a client certificate with the configured name. No browser session can reach them. A `verified` report counts only if a stored event has that sequence and tag. A reported mismatch freezes dispatch until offline recovery. The verifier's own saved position remains authoritative.
- P2 `GET /api/v1/policies/active` and `GET /api/v1/policies/{revision}` return immutable content and digest. `POST /api/v1/policies/preview` validates a candidate and compares it with the active policy for every possible request. It gives up to five examples for each pair of decisions and says if more requests change like them. If the rules tell too many kinds of requests apart, it says so and counts the change as wider. `POST /api/v1/policies/dry-run` decides up to 200 of the newest calls again for each agent, integration and tool that the candidate can affect, and says since when it read them and whether older ones may exist. Its limits see the calls that were really made before each one. Neither changes or sends anything. These two and the publication take a body of up to 256 KiB. `POST /api/v1/policies` validates again, assigns a new revision and atomically publishes the document, generation and event. Reverting publishes a new copy.
- P3 `GET /api/v1/approvals` and `GET /api/v1/approvals/{id}` expose reviewable safe facts, the deadline and how the call ended. `call_reason` tells `effect_confirmed` from `no_effect` on a reconciled call. `POST /api/v1/approvals/{id}/vote` accepts `vote=approve|reject` and a controlled reason. `POST /api/v1/calls/{id}/reconcile` requires operator role, the reference of a receipt that the operator found at the target, and `effect_confirmed|no_effect`. Aegis checks only the form of the reference. Preserve the unknown event and append `call.reconciled`. Receipt references are bounded opaque IDs.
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

**Ticket service.** P2 pins one HTTPS origin, destination network, server trust roots, connector revision and read-only service credential. Map `incident.get` to `GET /incidents/{id}`. Return only validated `incident_id, version, status`. P3 uses a different write credential for `POST /incidents/{id}/close` with just `resolution`. Supply [If-Match](https://www.rfc-editor.org/rfc/rfc9110.html#name-if-match) with the quoted expected version, and `Idempotency-Key` equal to the Aegis call ID. Require atomic conditional update, deduplication and target-side receipt lookup before enabling writes.

Accept a bounded 200 reply matching the requested ID and expected output schema. A target 412 means a definite no-effect conflict. On other errors distinguish confirmed failure from possible mutation. Cap response at 64 KiB, timeout at five seconds, forbid redirects, automatic write retries and ambient credentials. Pin the resolved peer to the configured network on every dial, verify TLS hostname and block all other egress. Private addresses are allowed only for a preconfigured customer endpoint. Always exclude metadata and loopback in pilot mode. See [OWASP SSRF guidance](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html).

**GitHub.** Since M3 `github@1` maps `issue.get` to `GET /repos/{owner}/{name}/issues/{number}`. It needs a list of repositories and takes no other one. The answer holds the state of the issue, and its title and the start of its body only if the operator asks for the text. It never writes. [ADR 0015](adr/0015-github-issues.md) has the answers and their reasons, and the [guide](OPERATIONS.md#read-github-issues) shows the configuration. The key `public` is for such a service only. A private target names its networks.

### MCP profile in P4

As of 2026-12-22 the [current revision](https://modelcontextprotocol.io/docs/2026-07-28/learn/versioning) is **2026-07-28**. Pin that revision, test it independently of REST versions and reject earlier handshake-based clients. Do not silently negotiate a weaker profile.

1. Provide a stateless [Streamable HTTP endpoint](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http) at `POST /mcp`. One JSON-RPC 2.0 message per POST, JSON responses, no subscription streams. Require both JSON and event-stream accept types. Validate Host with 400 as on REST, and any Origin with 403. Support [server/discover](https://modelcontextprotocol.io/specification/2026-07-28/basic/versioning), `tools/list` and `tools/call`. No initialization handshake or session ID. Return 404 with -32601 for other methods.
2. Check `MCP-Protocol-Version`, `Mcp-Method` and, for calls, `Mcp-Name` against the decoded body. Enforce the [required metadata](https://modelcontextprotocol.io/specification/2026-07-28/basic) under `params._meta`. A missing, repeated or different header is 400/-32020. Missing metadata fields are 400/-32602. An unsupported version is 400/-32022 with `supported` and `requested`. Client metadata is an open object and untrusted, so unknown members in it are ignored. Everything else uses the strict decoder of the REST endpoint.
3. Protect HTTP using [MCP authorization](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization). OAuth is optional in the base ecosystem and required here. Aegis is a resource server. The customer runs a compatible authorization server. Publish [RFC 9728](https://www.rfc-editor.org/rfc/rfc9728.html) metadata at `/.well-known/oauth-protected-resource/mcp` with the exact resource URL, configured issuer and minimum scope. Use a 401 Bearer challenge with `resource_metadata` for missing or invalid tokens.
4. Start with pre-registered confidential agents using the [client credentials extension](https://modelcontextprotocol.io/extensions/auth/oauth-client-credentials). The issuer must bind the [RFC 8707](https://www.rfc-editor.org/rfc/rfc8707.html) resource to the token. Aegis never sees the token request and can only check the audience, so test the issuer before a pilot. Accept only [JWT access tokens](https://www.rfc-editor.org/rfc/rfc9068.html) in the Bearer header, which is a choice of Aegis and not of MCP. Validate type, pinned algorithm, signature, exact issuer, audience, expiry, issue time, lifetime of at most one hour and client binding on every call. Map the configured issuer and client ID to an active agent. A binding has a "not before" time that moves when the agent is rotated or disabled. An issuer clock may be five seconds behind it. Keys stay cached for at most five minutes. Unknown keys trigger at most one refresh in thirty seconds. Fail closed on unverifiable tokens. Reject ID tokens, tokens in URLs and local REST keys. Require `tools:read`, with 403 and `insufficient_scope` only for an actual scope deficiency.
5. Filter discovery to eligible reads and mark it private and not cacheable, then check each invocation again. The endpoint serves exactly one integration, which `mcp.integration` in the configuration names. It exposes the reads that this integration can send and that do not always need a review: `incident.get` for a ticket service or `issue.get` for GitHub. The integrations page lists the same ones, and a warning at the start says when there is none. Of these an agent sees those that the policy allows it. No client-supplied route. Another integration needs its own address and audience, because a token names only the resource. Generate a fresh internal retry key for each read, as JSON-RPC IDs are only correlation IDs. A caller may repeat a read. A policy denial, wrong tool arguments and a target failure are HTTP 200 with `isError: true`, following [tool result semantics](https://modelcontextprotocol.io/specification/2026-07-28/server/tools). A 403 would make clients fetch a new token and send the denied call again. If no decision was stored, the answer is 503, which is never a verdict. A tool that needs a review is denied with `review_unsupported`. No MCP write or pending-review extension in this profile.

6. P5 outbound MCP uses a separate client registration and downstream audience. Never relay the incoming token. Only configured HTTPS issuers, protected resources and metadata destinations are eligible. Pin approved tool schemas and block drift. If delegated flows are later added, require independent consent per client, exact redirect matching, state bound to user and transaction, S256 PKCE, issuer validation and resource indicators in both requests. Follow [MCP security considerations](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/security-considerations) and [proxy safeguards](https://modelcontextprotocol.io/docs/2026-07-28/tutorials/security/security_best_practices). OAuth consent and human approval of one action serve different purposes. No dynamic client registration or stdio proxy. Local stdio credential handling is outside this HTTP profile.

## Identities, isolation and secrets

**Local P1.** Use separate opaque 32-byte random values for the agent and the reader, distinct token prefixes and constant-time digest checks. Store only a key ID and SHA-256 digest of each high-entropy value. Never use this scheme for human passwords. A containerized process cannot see how its port was published, so publish demo ports only on 127.0.0.1 and test the rendered Compose configuration for it. Outside a container, demo mode refuses a non-loopback address. Both listeners accept only `localhost` or `127.0.0.1` with their own port as Host. This stops DNS rebinding but does not authenticate a network client. Browsers share cookies across ports, so the agent listener ignores them. Validate Origin, disable cross-origin access and require a session for every management data read. Never embed bootstrap values in the UI bundle or a URL.

**Lab and pilot.** People sign in with [OIDC authorization code](https://openid.net/specs/openid-connect-core-1_0.html) and [S256 PKCE](https://www.rfc-editor.org/rfc/rfc9700.html). Configure one issuer, verify signature, issuer, audience, state, nonce, expiry and exact callback. Resolve identity by issuer and subject. Pre-provision memberships, deny unknown subjects. Require provider MFA for administration and review. Use opaque server-side sessions, rotate at login, recheck membership each request, expire after 15 minutes without activity or eight hours in total. An answer to a poll is not activity. Secure, HttpOnly, SameSite=Lax host-only cookies, anti-CSRF tokens and origin checks protect mutations. Only the explicit HTTP loopback demo can relax Secure. See [session guidance](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html).

- Analyst reads redacted inventory, policy history and evidence. Developer sees only owned agents, their documentation and safe status. Reviewer reads the relevant evidence and votes subject to separation rules. Operator provisions agents, publishes policy, revokes access and reconciles unknowns. No web role can change audit rows or supply a destination URL.
- In a pilot every REST agent key lives at most 24 hours, including the first one that `seed` creates. A new epoch ends it at once. An operator can let an agent renew its key for up to 90 days ([ADR 0018](adr/0018-token-renewal.md)). Each renewal ends every other key of the agent, except the one it replaces, which works for five more minutes. The MCP endpoint accepts only its own authorization profile. A stolen credential still represents its agent until expiry or revocation. No identity derived from user-supplied agent labels.
- Every tenant-owned key, unique index and foreign key includes `tenant_id`. A single configured tenant anchors the lookup before credential resolution. Every transaction sets that trusted tenant with transaction-local scope, including background tasks. Missing context denies access. Apply [forced row-level security](https://www.postgresql.org/docs/current/ddl-rowsecurity.html) with both read and write checks. Use [transaction-local settings](https://www.postgresql.org/docs/current/sql-set.html) and test pooled connection reuse. Neither runtime role owns tables or has BYPASSRLS. Never let a browser set tenant context. RLS cannot restrain a database owner or compromised service that can change its own session context.
- Separate migration owner, enforcement and management grants. The [role table](#database-roles) sets the exact rights. Enforcement can also move calls and consume approvals. Management can also publish policies, issue agents, vote and reconcile unknown calls. Both append events only through the append routine. No general update of dispatch records from the UI. Restrict ledger writes to an append routine with a fixed search path, explicit grants, checked tenant and expected predecessor. Revoke public execution, table mutations and TRUNCATE. The owner is absent from serving containers.
- Sign-in has its own small limit of open requests, because it waits for the provider. A slow provider therefore cannot stop people who are signed in, and MCP token checks have a separate limit for the same reason.
- Mount local files through [Compose secrets](https://docs.docker.com/compose/how-tos/use-secrets/) with private host permissions. Keep database, session, action binding, audit and connector keys separate. Store references only for outbound credentials. Pilot deployments inject short-lived material from the customer's secret manager. Rotate connector credentials by publishing a new integration revision and revoking the old credential. Give the verifier current and old audit public keys, never a private key. Remove a retired private key from the serving environment. A process compromise exposes mounted secrets. Split identities and processes before shared hosting.

## Storage and verifiable evidence

Names below describe logical relations. Use PostgreSQL UTC timestamps, UUID primary identifiers and immutable tenant-local slugs. Omit redundant indexes already implied by uniqueness. Sensitive bodies remain in memory only for the active request.

- **P1 configuration.** `tenants` has ID, slug, generation, active policy pointer and binding key ID. `schema_migrations` has version, checksum, time and the oldest version a binary must know, and is not tenant-owned. `agents` has ID, owner subject, slug, status and credential epoch. `credentials` holds principal type and ID, key ID, digest, expiry and revocation time. `integrations` identifies an immutable slug and active revision. `integration_revisions` holds connector kind, allowed origin reference, credential references and the digest of the applied tool set. `policies` stores immutable revision, schema, canonical content, digest, publisher and publication time. Lock the tenant row to allocate revisions and switch pointers.
- **P1 creation order.** Create the tenant with a temporarily empty active pointer, then people, agents, credentials, integration and revision, policy, audit head and the first events in one bootstrap transaction. Use deferred foreign keys for circular references. Set active pointers before committing. Serving requires complete pointers. The first migration includes calls, events and the session relations. Add approval, verifier, external binding and export relations in their named phases only.
- **People.** `memberships` stores principal, role and status. `sessions` stores session digest, principal, second-factor flag and timestamps. The CSRF token is derived from the session cookie and is not stored. Seed a reader in P1. Add unique issuer and subject bindings in P2. P4 `workload_bindings` uniquely maps an issuer and client ID to an agent.
- **Calls.** `calls` holds ID, agent, credential, retry-key digest, request fingerprint, binding key ID, safe action summary, integration ID, integration and policy revisions, generation, credential epoch, state, decision, reason, attempt time and completion time. Unique tenant, agent and retry digest. Index tenant with state and attempt time for recovery. The current row is a projection. The ledger retains every transition.
- **Standing.** `agents` and `people` hold the time of their last change of status or identity. A review or vote older than that no longer counts, so undoing a revocation revives nothing.
- **P3 review.** `approvals` holds ID, unique call reference, binding digest, expiry, state, version, reviewer, vote reason, vote and consumption times. Only one grant per call. Add tenant-state-expiry index. Partial unique call index on tenant, integration and incident applies to writes in `dispatching` or `unknown`. Reconciliation moves `unknown` to `reconciled` with an attested outcome.
- **P3 verifier.** `checkpoints` stores sequence, tag, report time, verifier identity and status per tenant. Only a routine can write it, and a confirmed position must name a stored event. A mismatch sets the tenant's dispatch freeze under the configuration lock. Check the flag on every reservation. Permit only an offline owner to clear it after a successful independent reconciliation. Preserve the incident outside the disputed ledger.
- **Evidence.** `audit_heads` stores the last sequence, tag and audit key ID per tenant. `events` is unique on tenant and sequence, and tenant and event ID. Index tenant with call ID and sequence, with agent and sequence, and with time and sequence. Store `schema, seq, event_id, at, tenant_id, request_id, actor_type, actor_id, credential_id, kind, call_id, agent_id, tool, integration_id, integration_revision, policy_revision, policy_digest, matched_rules, decision, state, reason, safe_summary, signal_codes, approval_id, target_receipt_ref, key_id, prev_tag, tag`. Use stable IDs and explicit nulls. `credential_id` names the credential that authenticated the actor. `key_id` names the audit key pair. Return labels in API projections. A call need not exist for a login or policy change.
- **P5 export.** A per-destination `export_cursors` row holds last acknowledged sequence, lease expiry and retry time. Read the ledger in order, batch, retry with bounded backoff and deduplicate by tenant and event ID at the sink. Track lag and stop pruning unacknowledged segments. No send in the call transaction.

### Evidence procedure

1. Allowlist safe fields at the producer. Record the resource, such as the incident ID, the version and fixed resolution, decision, rules and IDs. An event is at most 32 KiB. A changed sign-in identity appears as a keyed digest, so an export cannot confirm a guessed name. Exclude raw arguments, prompts, model output, authorization headers, session cookies, full URLs, SQL, arbitrary exception text and target bodies. Encode untrusted labels as text. Apply the same rule to traces and exports. See [OWASP logging guidance](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html).
   Record `agent.created`, `agent.disabled`, `agent.rotated`, `policy.published`, `integration.changed` and membership changes with the actor and affected IDs in the same transaction as the change. Include role and credential epoch transitions without their secrets. Authentication events use `session.opened` and `session.closed`. Bootstrap and later migrations use an identifiable offline operator. Migrations before bootstrap precede the ledger and appear only in `schema_migrations`. Ensure one failed audit append rolls back the mutation.
2. Inside the state transaction lock the tenant head. Use sequence 1 with an all-zero 64-byte predecessor at genesis. Set `seq=last+1` and `prev_tag` to the prior tag. Canonicalize all persisted event fields except `tag` using [RFC 8785](https://www.rfc-editor.org/rfc/rfc8785.html). Encode timestamps as UTC microseconds, sequences as decimal strings and binary fields as lowercase hex. Reject unsupported values. The tag is an [Ed25519](https://www.rfc-editor.org/rfc/rfc8032.html) signature over UTF-8 `aegis.event.v1`, one zero byte and those canonical bytes, made with the private key named by `key_id`. The event schema fixes the algorithm. Never select it from an event. See [ADR 0007](adr/0007-evidence-signatures.md). Insert and advance the head atomically. Rollback consumes no sequence. The append routine checks predecessor and sequence. It never holds the signing key.
3. Verify [exported rows](#export-and-saved-head) offline in sequence, checking tenant, predecessor, signature and the final head against a trusted checkpoint. Output the first bad sequence or missing range. A missing key or absent checkpoint is an explicit incomplete verification. On rotation, append a transition naming the new key under the old key. Start the next event using the new key and previous tag. The transition does not make the new key trusted. Deliver its public key to the verifier outside the database. A key counts only for the events of its time.
4. In P1 the operator saves a verifier-confirmed head outside the database after each demo. From P3 the independent job `aegis checkpoint` verifies the ledger and keeps its own position. It has the public key, a client certificate for the verifier listener and no dispatch privilege. Run it on a machine that the database administrator does not control, every five minutes or more often, and keep its position in immutable storage such as [S3 Object Lock](https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-lock.html). It reports the events since its saved position first, then checks the whole ledger in ranges between the reports, at its start and once a day. The file `<head>.whole` beside the position says when everything was last confirmed. If it is missing, older than two such periods or withdrawn, the job checks everything before it reports. After a mismatch it checks everything again until the ledger is right ([ADR 0009](adr/0009-verifier-and-gate.md)). Warn about a stale checkpoint after ten minutes. A mismatch freezes dispatch until an operator has investigated. Where checkpoints are required, dispatch also stays closed after each start until the first report, and again after the database was restarted, replaced or restored. An unavailable external checkpoint store increases the unanchored interval. Local append failure always stops dispatch.
5. Keep evidence for the agreed retention window, by default 90 days online and never less than 30. Nothing deletes events by itself. `aegis admin trim` removes the oldest ones after it checked their archive, and appends `ledger.trimmed`, which names the last removed event and its tag. A ledger that does not start with event 1 is whole only if one of its own signed events names exactly that start. Open calls, unconfirmed events and a freeze stop the removal. The records of the calls stay ([ADR 0019](adr/0019-retention.md)). Test encrypted backups and isolated restore against external heads. Reconcile gaps and uncertain writes before reopening. After a restore `admin recover` ends all authority in the copy, and the verifier accepts the copy only with the code of that event ([ADR 0014](adr/0014-recovery-and-keys.md)).

A signed chain exposes editing by a database-only attacker without the private key. A verifier can check events but cannot create them. Tail truncation after the last external checkpoint may be invisible. An application with the signing key can fabricate future evidence. This scheme provides no non-repudiation guarantee.

## Capacity and failure budgets

The p95 budget at 10 calls/s is **25 ms of gateway work** for a successful call. Measure from the first byte after TLS termination to the last response byte, subtracting only measured upstream wait. Include database pool waits, serialization and both commits. Report upstream and complete end-to-end time separately. Human think time belongs to a separate operation.

| Stage | Per-call allowance | Where time goes |
|---|---:|---|
| Admission | 3 ms | Body limit, credential validation, rate check |
| Configuration | 4 ms | Acquire pool slot, scope tenant, resolve active records |
| Decision | 2 ms | Normalize, fingerprint, evaluate local rules |
| Reservation | 7 ms | Claim key, lock, append and commit |
| Completion | 6 ms | Persist target outcome and second event |
| Response and margin | 3 ms | Project safe fields and encode |

The stage allowances are planning estimates. Measure the aggregate percentile instead of summing observed percentiles. Target 19 ms p95 for a denial. Run a ten-minute mixed test after warmup with one tenant, 80% reads and 20% denials, using a controlled target. Report p50/p95/p99, failures, lock waits and the fraction of calls with complete evidence. A local check cannot predict customer network latency.

Use separate database pools capped at eight enforcement and three management connections, and one for the sender of messages. Bound active dispatches at 16 with at most half for one agent, requests at 32 and per-agent rate at 10/s with burst 20. Use a 100 ms admission/transaction deadline separate from target I/O. Reject excess load rather than accumulating waiters. Return 429 for an exhausted caller budget and 503 for dependency saturation. Never sample audit records. At this load 18 events/s gives about 1.56 million events per day. With the [measured row sizes](#measured-in-the-lab) events and calls take about 107 GiB per 30 days before WAL or backups. The gateway warns when the database takes 80% of the space that the operator gave it. It does not see the disk or the write-ahead log, so the operator must watch both and reserve emergency space for outcome writes.

### Measured in the lab

On 22 December 2026 (UTC) `deploy/lab.ps1 load` ran for ten minutes after a five-second warmup. Everything ran in Docker Desktop on one Windows 11 computer with 16 logical processors, with synthetic data and one agent at 9 calls/s, just below its limit of 10. All 5,400 calls got the expected result. No call was limited, shed or left open, and every one had its complete set of events.

| Milliseconds | p50 | p95 | p99 | Budget at p95 |
|---|---:|---:|---:|---:|
| Aegis itself, all calls | 15.7 | 19.3 | 22.5 | 25 |
| Waiting for the target | 4.6 | 6.1 | 7.0 | none |
| Permitted read, end to end | 22.4 | 26.6 | 31.1 | none |
| Denial, end to end | 12.9 | 15.8 | 18.1 | 19 |

The first two rows come from the health page. They cover the latest 2,048 calls of each series and mix reads with denials. An event took 1,965 bytes and a call 914 bytes, both with indexes. Lock waits were not measured. These numbers say nothing about another computer or a customer network.

A first visit to the console transfers 666 KB since U2, and about 450 KB before U1. The largest content is visible after 0.2 s here, and after 3.7 s with a simulated 1.6 Mbit/s connection, 150 ms of delay and a four times slower processor (medians of five loads). Before U1 these times were 0.4 s and about 3 s. The server sends the files uncompressed, and the browser keeps them.

### Measured above the design load

On 27 December 2026 TestLoad sent calls at fixed rates for 15 seconds each: four permitted reads and one denial out of five, from twelve agents with a raised limit for each agent. Every other limit was the default. Gateway, database and target ran on the same computer as before, with the database on a disk and not in memory. The times are end to end, with the target. Every 20 ms the test looked what the connections of enforcement did.

| Calls/s | Reads, ms p50 / p95 / p99 | Denials, ms p50 / p95 / p99 | Refused with 503 | Connections in use, of 8 | Of these waiting for the ledger head |
|---:|---:|---:|---:|---:|---:|
| 10 | 18 / 22 / 29 | 10 / 13 / 21 | 0 | 0.1 | 0% |
| 50 | 18 / 23 / 24 | 10 / 13 / 15 | 0 | 1.0 | 0% |
| 100 | 19 / 25 / 28 | 11 / 14 / 17 | 0 | 1.7 | 17% |
| 125 | 22 / 26 / 34 | 11 / 15 / 19 | 0 | 2.1 | 12% |
| 150 | 136 / 257 / 278 | 81 / 157 / 172 | 446 of 2,250 | 7.0 | 57% |
| 175 | 250 / 285 / 299 | 158 / 183 / 194 | 1,528 of 2,625 | 6.6 | 27% |
| 200 | 267 / 304 / 323 | 166 / 187 / 195 | 2,118 of 3,000 | 6.4 | 21% |

**The first bottleneck is the row of `aegis.audit_heads`.** It gives each event its place in the chain, and a transaction holds it until its commit is on the disk. So only one decision of a tenant commits at a time. A permitted read needs two such commits and a denial one. At 150 calls/s the queue for this row is the largest wait, and decisions pass their deadline of 100 ms. The gateway then answers `storage_unavailable`, or `overloaded` if no connection was free. A larger pool would only move the queue. Nothing was sent without its events, and the ledger verified after the test. Nothing was optimized.

Above the limit fewer calls succeed than at it: 1,804 of 2,250 at 150 calls/s, but only 1,097 of 2,625 at 175. The gateway starts work that it gives up at the deadline. The limit of each agent holds for that agent alone, so many busy agents together can still reach this point. Do not raise that limit without a measurement.

100 calls/s work on this computer, with little room above. A disk with slower commits lowers the limit. The numbers hold for a short test with an almost empty database, and say nothing about hours at this load, about the feeds of the console at the same time or about another computer.

**10×, 100 calls/s.** Measured above, with quotas adjusted. Feed queries at that load are not measured yet. If p95 crosses budget or head wait exceeds 5 ms, tune transactions and separate management reads from dispatch resources. Add tenant/time indexes and bounded history. Split listener deployments only for demonstrated contention or a trust requirement. Share database reservations and revocation checks. Make limits cluster-wide before adding replicas. Replicate reads only for stale-tolerant history.

**100×, 1,000 calls/s.** A single hot tenant can saturate a serialized chain even with more gateways. Migrate at a sealed checkpoint to fixed per-tenant lanes keyed by call ID, with one head per lane and a signed manifest of all heads. Keep one call on one lane. Replace scalar cursors with versioned vector cursors before enabling lanes. Partition by customer first, isolate gateway credentials and isolate analytics. Add a durable event stream only for independently lagging consumers. Partitioning, checkpoints and recovery must pass fault tests before raising quotas. No automatic transition to asynchronous authorization.

## Repository

This is the layout through P5. A directory marked P5 does not exist yet. P6 placement needs a fresh ADR if services split.

```text
/                                  README, AGENTS.md and module files
  docs/                            Architecture, stack, threats, screens, operations and roadmap
    adr/                           Decisions with long-lived consequences
  cmd/                             Process entry points
    aegis/                         Composition root and command modes
      assets/                      Generated UI bundle embedded at build time
    demoagent/                     Host-only real model client for the vertical slice
  internal/                        Private Go implementation
    model/                         Typed action, event, result and policy value types
    ports/                         Storage, clock, identity, catalog and connector interfaces
    identity/                      Agent credentials, human sessions and issuer bindings
    gateway/                       REST transport and request validation
      mcp/                         P4 stateless read adapter
    enforce/                       Admission, decision, dispatch and reconciliation
    manage/                        Sessions, inventory, policy and approval HTTP handlers
    review/                        Eligibility, binding and approval transitions
    policy/                        Pure precedence and validation
      rules/                       Built-in rule kinds and registration
    signals/                       P5 detector contract and registration
    connectors/                    Catalog, registry and the list of connectors
      spec/                        Contract that every connector fulfills
      outbound/                    The only sender of requests to a target
      tickets/                     Tools, requests and answers of the ticket service
      mcpclient/                   P5 outbound MCP adapter
    notify/                        Sender of the messages about new reviews
      telegram/                    The channel that writes to one Telegram chat
    evidence/                      Canonicalization, appending and offline verification
    postgres/                      Transaction and repository adapters
    export/                        P5 checkpointed SIEM delivery
    strict/                        The one strict JSON decoder and canonical encoding
    telemetry/                     Redacted counters and latency
    wire/                          HTTP rules shared by every listener
  contracts/                       Versioned public schemas
    rest/                          Agent and management HTTP schemas, policy document
  migrations/                      Ordered database migrations and checksums
  web/                             UI toolchain and build configuration
    src/                           Browser entry, routes and layout
      api/                         Typed management client only
      screens/                     Sign-in, overview, events, calls, reviews, agents,
                                   integrations, policies and health
      components/                  Shared accessible controls and safe field renderers
      styles/                      Design tokens and the styles of the console
    dev/                           Mock server, its contract test and the check of the styles
    e2e/                           Browser tests
  tests/                           Cross-module checks and synthetic fixtures
    boundaries/                    Allowed imports and dependency graph checks
    connectors/                    List of the connectors that only tests use
      notes/                       A second connector with its synthetic service
    fixtures/                      Synthetic services, for tests and the lab only
      issuer/                      Identity provider with a console and machine clients
      lab/                         Lab command: services, agents, MCP client, probe, load
      tickets/                     Ticket service with the required write contract
      call-events.json             What each event says about its call, for both test suites
    integration/pgtest/            Disposable PostgreSQL. The tests are in cmd/aegis.
  deploy/                          Images, Compose files, lab script and configuration
    config/                        Settings of the core installation, the lab and a pilot
    pilot/                         Database access and offline steps of a pilot
    postgres/                      Database and role creation
  .github/                         Repository automation
    workflows/                     Required checks on proposed changes
```

### Allowed dependencies

Apply a default-deny import matrix to production packages. The following lists permit project imports. Standard library and reviewed dependencies remain subject to the I/O restrictions.

- `model` and `strict` import no project package. `ports` depends only on `model`. `telemetry` depends on nothing. `strict` holds the one strict JSON decoder and `wire` the HTTP rules that every listener shares, on top of `model` and `telemetry`. Keep interfaces narrow. No untyped map of credentials reaches business logic.
- `gateway` and `gateway/mcp` may call `identity`, `enforce`, `telemetry` and `wire`, and `gateway/mcp` also `gateway`. `manage` may call `identity`, `policy`, `policy/rules`, `review`, `evidence`, `telemetry` and `wire`. It cannot import `enforce` or connectors. `enforce` may call `identity`, `policy`, `policy/rules`, `review`, `evidence` and `telemetry`. Targets, storage and the [tool catalog](#tool-catalog) are injected through ports, and detectors will be.
- `policy` imports `policy/rules`, and both also `model` and `strict`. Rules, policy, review and later detectors are pure. `identity`, `evidence` and `postgres` use only the shared packages. `connectors` imports the contract `connectors/spec`, the sender `connectors/outbound` and the connectors it lists. `notify` uses `ports` and `telemetry`, and its channel `notify/telegram` also `connectors/outbound`. Only `outbound` can contact a target or the service of a channel. `export` will read through a port and can send only to its configured sink.
- `cmd/aegis` wires everything. `cmd/demoagent` uses public HTTP only. The browser imports its management client and components and has no gateway credentials. No screen imports another screen's internals.
- `tests/boundaries` enforces this matrix with [go/parser](https://pkg.go.dev/go/parser) on every test run. A package that is missing from the list fails. It also refuses an indirect path from management to a connector and SQL outside storage. Only a connector may hold text that reads like SQL, such as the title "Revoke access", because it cannot import a database driver. Lists name the standard packages, the parts of `net/http`, the modules and the project packages that may be used, so anything else that reaches the network, a file or a process fails until a review adds a line. Only the packages for sending, identity and storage and the programs in `cmd` may use the rest of the standard library, and they start no process either. Every folder directly below `internal/connectors` or `tests/connectors` that has no line of its own is a connector. It may import `connectors/spec`, the shared packages and a short list of standard packages without I/O, and only the list above it may import it. Forbidden fixtures prove that each check fails. ESLint allows network access only in the API client of the console and refuses imports between screens. This enforces code structure, not process isolation. Protect the main branch with these checks.

### Three extension recipes

Every extension is compiled, reviewed Go code. Nothing is loaded at run time. Registration rejects duplicate names and incomplete entries at the start. The recipe for a detector assumes that P5 has landed.

**Detector — P5.** Add `internal/signals/secretlabel.go` and `internal/signals/secretlabel_test.go`. Register `secretlabel@1` in `internal/signals/registry.go`. Consume bounded input and emit only a code, status, version and coarse severity. Test the clean, flagged, oversize and timeout cases. Use a separate policy revision to act on the code. No persistence, transport or UI changes.

**Rule kind — P2 onward.** `internal/policy/rules/condition.go` and `limit.go` are the examples. A released version of the document never gets another kind, so the first new one starts `policy/v3`.

1. Add a file to `internal/policy/rules` with one `Kind`: its name with a major version, a label, `Since` with the number of the document version, and `Build`, which reads closed `params` and returns a `Clause`. Name it in `rules.go`.
2. Reuse the parts of `Clause`: a condition on the resource, conditions on arguments and a limit. A kind that needs another part changes `Clause.Match`, and the comparison in `internal/policy/compare.go` must learn which values of it can change an answer. Otherwise the preview would miss a difference.
3. A part that can be unknown answers `Unclear` and never a guess.
4. Add the kind to `contracts/rest/management.v1.yaml`, to the example in the editor and to `whenInWords` in `web/src/screens/policies/rules.ts`. Until then the console says that it cannot explain the rule.
5. Extend the generators in `internal/policy/property_test.go`. They prove that a denial never widens access and that the comparison finds every difference.

**Integration — M2 onward.** `tests/connectors/notes` is the example. It was added with exactly these two steps:

1. Create a folder with the connector, for example `internal/connectors/helpdesk`. It exports one `spec.Connector` with the kind `helpdesk@1`, its tools, all in set 1, and `Build`. It may import `spec`, `model`, `ports`, `strict` and the standard packages that `tests/boundaries` lists for connectors. Accept one spelling for each object, because a policy compares the resource as text. Return every argument unchanged in `Fields` and in `Summary`, send exactly these, and limit a text argument to 256 bytes in the input schema. Say which objects the settings list, describe the request, judge the answers and compare the object in an answer with the requested one. Never repeat a setting in an error.
2. Add it to the list in `internal/connectors/builtin.go`. That is one entry, and the import line that Go needs for it.

The registry, the sender, `admin apply`, the policy check, the integrations page and the import check need no change. A connector that ships needs more, because people and clients see it:

- the digest of its tool set in `TestReleasedToolSets`
- the arguments and result fields of its tools in `contracts/rest/agent.v1.yaml`. TestPublishedTools compares the arguments and the names and types of the result fields. TestContracts needs a real answer with each field, so its walk calls the new tools
- words for its tools in `web/src/labels.ts`
- a synthetic service in `tests/fixtures` with the faults before and after an effect, and its place in the lab: `tests/fixtures/lab`, `deploy/compose.lab.yaml`, `deploy/config/lab.json`, `deploy/config/lab-records.json`, and its secrets in `$labFiles` of `deploy/lab.ps1`
- tests for each kind of answer, a lost answer, an object that is not allowed and hostile text. `cmd/aegis/connector_test.go` shows them for the whole path

An operator adds a target with `connector` and, if the connector has any, `settings`. Then `admin apply` adds the integration. Registration refuses a tool without a title, a description, an effect or a described result, a list or an object as an argument, and a write that may start without a review. A tool that joins a released connector gets the next set number in `Since`. Never change a released descriptor: a changed tool gets a new name. A novel operation needing additional sensitive review fields requires explicit contract and threat review.

## Compatibility and migration

- **HTTP.** Aegis publishes versioned agent and management schemas under `contracts/rest`. Add optional fields only within v1. Validate requests strictly. Clients tolerate new response fields and treat unknown authority states as unavailable. For breaking changes serve v1 and v2 together, migrate demo and clients, observe usage, announce removal and keep v1 for at least one release and 90 days. MCP revisions negotiate independently.
- **Database.** Apply numbered, checksummed migrations once under an exclusive migration lock. Test empty install and upgrade from the previous release. Expand with compatible columns, deploy tolerant readers, backfill in resumable batches, enforce constraints, then contract after the previous binary has retired. A migration that an older binary survives says so in a line `-- aegis:compatible-from N`, where N is the oldest schema version that a binary must know. Without that line only binaries that know the migration may use the database. The row in `schema_migrations` keeps the statement, so an old binary can read what a later release decided. The start, readiness, `migrate`, every decision and every configuration change check it. A binary that does not fit answers 503 and logs both versions. Roll back to a compatible binary or fix forward ([ADR 0010](adr/0010-upgrades.md)). To upgrade, run `migrate`, then replace the gateway. To roll back, start the older gateway on the same database. Destructive restores require verified backup and [recovery](OPERATIONS.md#restore).
- **Policies.** A release that does not know the version of the active document answers 503 `policy_unavailable`, sends nothing and does not start on it. `/readyz` of such a gateway answers 503 while it runs, so an orchestrator may stop it, and it cannot start again. Stop every older gateway before the first publication of a newer version. Before a rollback from `policy/v2` publish a `policy/v1` document, in the console or with [`aegis admin publish`](#bootstrap-and-secret-files), and then start the older release. Its console shows and compares a stored `policy/v2` revision without the conditions, and it cannot show a revision with a group, nor the next one beside it. The API can ([ADR 0013](adr/0013-conditions-groups-limits.md)). Separate schema major, rule-kind major and immutable publication revision. Parse a new schema beside the old one, convert to a new document, compare outcomes on saved safe fixtures and require explicit publication. Reject unsupported active rules. Never skip them. Configuration changes invalidate outstanding review bindings. Preserve old evaluators or recorded artifacts for historical investigation.
- **Connectors.** The kind carries the contract major, and every name of a tool belongs to one connector. A new major is therefore a new connector with new tool names next to the old one, and `admin apply` moves an integration to it. A release without a connector that an integration or a target still names starts, sends nothing for it and warns. The integration shows its tool set as `unknown`, and every other one keeps working. All connectors are compiled in ([ADR 0012](adr/0012-connectors.md)). A release before M2 does not start with the new keys. To roll back to one, first remove `connector` and `settings` from the ticket targets, and every target of another connector. A release before M3 does not start with the key `public`, so first remove the targets that have it.
- **Events.** Every event names its schema. Keep old canonicalizers and verification keys. Read old records through projections without changing recorded bytes. Seal the preceding range and record the format transition before changing encoding or lane count. Version external export envelopes separately.

## Decision records

1. [Deployment and trust boundary](adr/0001-deployment.md)
2. [Operation contracts and MCP](adr/0002-operation-contract.md)
3. [Policy authority and extensions](adr/0003-policy.md)
4. [Identity and customer separation](adr/0004-identity.md)
5. [Dispatch, approval and recovery](adr/0005-dispatch.md)
6. [Evidence and retention](adr/0006-evidence.md)
7. [Evidence signatures](adr/0007-evidence-signatures.md), accepted 23 December 2026
8. [Settled contracts of P2 to P4](adr/0008-mvp-contracts.md), accepted 23 December 2026
9. [Verifier and dispatch gate](adr/0009-verifier-and-gate.md), accepted 23 December 2026
10. [Upgrades and rollback](adr/0010-upgrades.md), accepted 23 December 2026
11. [Sign-ins and stalled transactions](adr/0011-sign-in-and-stalls.md), accepted 23 December 2026
12. [Connectors](adr/0012-connectors.md), accepted 25 December 2026
13. [Conditions, groups and limits](adr/0013-conditions-groups-limits.md), accepted 25 December 2026
14. [Recovery and key changes](adr/0014-recovery-and-keys.md), accepted 27 December 2026
15. [GitHub issues and open services](adr/0015-github-issues.md), accepted 27 December 2026
16. [Time for a review and its use](adr/0016-review-time.md), accepted 27 December 2026
17. [Notifications](adr/0017-notifications.md), accepted 27 December 2026
18. [Token renewal](adr/0018-token-renewal.md), accepted 27 December 2026
19. [Retention](adr/0019-retention.md), accepted 27 December 2026
