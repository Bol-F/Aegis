# Architecture

Aegis authorizes tool calls from registered agents. An agent asks for a named operation on a resource. Aegis checks the agent, the operation and its arguments against an active policy, then either refuses, asks a person to review, or uses a narrowly scoped credential to contact the target. An investigator can follow one call from request to decision to observed outcome. This protection applies only to routes the operator forces through Aegis.

| Looking for | Read |
|---|---|
| Endpoints, fields, states and error codes | [Reference](REFERENCE.md) |
| Folders, allowed imports and how to extend Aegis | [Development](DEVELOPMENT.md) |
| Why it is built this way | [Decision records](adr/README.md) |
| What can go wrong and what stops it | [Threat model](THREAT_MODEL.md) |
| What was tested | [Testing](TESTING.md) |

## Scope and assumptions

- One developer, one region, one customer per installation, one configured tenant per running process. Several agents and humans may share that tenant. Multi-tenant hosting needs a separate review.
- The first customer controls network routes, target credentials and an existing identity provider. Agents cannot reach the protected target directly. Test this from the agent network. Without that restriction Aegis is an optional proxy.
- Start with synthetic incidents, then one customer-controlled ticket API matching the contract below. The only write closes one incident with a known version. No generic URL, free-form SQL, shell command or arbitrary HTTP body.
- Initial planning load is 10 calls/s sustained, a burst of 20, one small team, bodies up to 16 KiB and a local database. Timings and capacities are targets unless [a measurement](#measured-in-the-lab) is named.
- The standard tests need no model. The [optional evaluation](../tests/ai/README.md) calls an existing local Ollama server. The separate hosted demo can incur charges. Use only synthetic input. A model never participates in the gateway decision.
- The customer accepts unavailable tools during outages and a manual resolution step when a remote effect is uncertain. These assumptions need pilot validation.

### Release boundary

**Included.** Denials, reads and one conditional write with an independent approval. An agent inventory, sign-in through an identity provider, revocation and versioned policies with conditions, groups and limits. REST and authenticated MCP reads. Connectors for a ticket service and for GitHub issues. Messages about reviews, tokens that agents renew, a signed ledger with an independent verifier, recovery, key changes and archiving.

**Planned.** The [roadmap](ROADMAP.md) proposes an outbound MCP connector, content signals, alerts, SIEM delivery and changes for scale. An endpoint that speaks MCP to an agent exists. A client that calls a third-party MCP server does not.

**Out of scope.** Drop automatic agent discovery claims, model training, a generic red-team service, arbitrary agent execution, direct database proxying, a second SIEM, a plugin marketplace and an emergency bypass switch. Keep defensive regression cases as tests. A detector cannot establish intent or guarantee clean responses.

## System context

Each subgraph encloses a trust boundary. Arrows name the only intended paths. The core installation (`deploy/compose.yaml`) has no identity provider, verifier or reachable target. The model link belongs to the agent.

```mermaid
flowchart TB
  subgraph clients["Untrusted workloads"]
    A["Agent host"]
    L["Model provider"]
    A -->|"Task"| L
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
  M -->|"Sign in"| I
  G -->|"Pinned verification keys"| I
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
    D["Policy rules"]
    J["Audit writer"]
    O["Bounded connector"]
  end
  subgraph db["Role and row policy boundary"]
    S[("PostgreSQL state and ledger")]
  end
  subgraph target["Independent service"]
    T["Approved ticket service or GitHub API"]
  end
  R --> E
  U --> C
  E --> D
  E --> J
  C --> J
  E -->|"Read, recheck any approval and reserve"| S
  C -->|"Read and publish"| S
  J -->|"Same transaction"| S
  E -->|"After durable permit"| O
  O --> T
  N["Sender of messages"] -->|"Lease a message"| S
  N -->|"No decision comes back"| H["Chat of the reviewers"]
```

**Enforcement** authenticates agents, normalizes input, obtains a consistent configuration, invokes policy and coordinates the audit and dispatch transactions. Only this path can invoke a connector. **Management** handles human sessions, membership checks, inventory, policy previews, publication, approval votes and event queries. It cannot dispatch on behalf of a reviewer.

**Rules** consume immutable input without network or database access. Detectors are a [proposal](ROADMAP.md). **Connectors** describe the request of a typed operation and judge the answer. One shared package sends it to a fixed destination. **Evidence** canonicalizes safe fields, appends records and verifies exports. The **sender of messages** tells people that a review waits. It reads only the outbox and can decide nothing. **PostgreSQL adapters** implement narrow storage ports and transaction handles. They contain no policy. Only the composition root assembles concrete providers.

## One call through the system

### Common admission

1. Require the correct host and transport, check the declared size and type, then authenticate, apply the quota, read the body and take a slot. Derive tenant and agent from configuration and verified credentials. Reject forged identity fields. Invalid credentials produce a generic 401. Do not invent a tenant or persist attacker-controlled values. Count pre-auth and quota failures in bounded operational counters. Authenticated validation failures produce redacted `request.rejected` events where storage is available. The [outcome table](REFERENCE.md#outcomes-on-the-agent-listener) lists every case.
2. Resolve the registered operation, validate arguments and construct a typed action. Compute a keyed fingerprint of the canonical request fields with a dedicated binding key. The caller supplies a random retry key, never the audit ID. Defaults, if introduced, must be expanded before hashing and execution.
3. Start a short Read Committed transaction under the [transaction rules](REFERENCE.md#transaction-rules). Set the tenant locally. Take a shared lock on the tenant configuration row through its lock routine, then recheck agent status, credential epoch, tool mapping, active policy and integration. All permission-changing management writes lock the same row exclusively and increment its generation. This defines the authorization point. A revocation that commits first wins. Work already committed for dispatch may finish.
4. Atomically claim the unique retry key and lock the call. On conflict read the existing row. Same principal, key and request return stored safe status only. Different content gets 409. Recheck access before disclosing status. The only permitted transition on a repeated request is the explicit approved resume below. Lock in order — configuration, call, approval, audit head. Use [PostgreSQL row locks](https://www.postgresql.org/docs/current/explicit-locking.html) and bounded lock waits. Never hold a transaction across network I/O.
5. Evaluate policy. Append decision and any necessary state changes in that same transaction. Require a confirmed [synchronous commit](https://www.postgresql.org/docs/current/wal-async-commit.html) before returning a policy result or sending an outbound request. The caller never selects the target address, credential or policy revision.

### Allowed read

1. A registered agent requests `incident.get` for INC-1042. An exact read grant matches. Reserve the call as `dispatching` and append `call.permitted` with the rule and revision. This records permission. Only a later outcome can confirm success.
2. After commit, the one winning request handler builds a fresh authenticated request to the pinned service. It passes only the validated ID. No inbound Bearer token, headers, cookies or proxy settings travel downstream.
3. Validate the status and the bounded response. In a second transaction update the call and append `call.succeeded` or `call.failed`. A malformed or unsafe result is withheld. Return the approved projection only after commit. If the second commit fails, apply the outage rules.
4. The management feed reads committed rows. Its detail view joins the call, matching revision and related events by tenant and call ID. Traces are optional.

### Blocked write

1. The rule `block-close` wins for `triage-bot`. Insert the call as `denied` and append `call.denied` with `close_forbidden`. Commit.
2. Return 403 with the call ID. No credential is fetched and no connector runs. A denial is terminal. Neither retry nor a human vote can override it. A later policy change requires a new request.

### Human review and resume

1. A different agent, `resolver-bot`, has a rule with `require_approval` on `incident.close`. Create a `pending` call and approval in one transaction. Append `approval.requested`. Return REST 202 with `approval_id`, `call_id`, `expires_at` and a status location. Close the connection. No worker holds the action.
2. The binding covers tenant, call ID, agent, owner, credential epoch, integration ID and revision, connector, target reference, read and write credential references, catalog digest, tool, full normalized arguments and policy revision. Enforcement compares the references again before dispatch ([ADR 0020](adr/0020-review-route.md)). It leaves out the configuration generation, so an unrelated change does not cancel every review ([ADR 0008](adr/0008-mvp-contracts.md)). Use a domain-separated HMAC of canonical bytes. Store only its digest and the safe structured review fields. Expire by database time after `reviews.minutes`, five if nothing is set and never more than eight hours. The vote starts a new time of `reviews.use_minutes` for the agent, five or at most sixty ([ADR 0016](adr/0016-review-time.md)). The same transaction puts a message for the reviewers into the outbox. Its delivery changes nothing here ([ADR 0017](adr/0017-notifications.md)).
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

## Identities, isolation and secrets

**Core installation.** Use separate opaque 32-byte random values for the agent and the reader, distinct token prefixes and constant-time digest checks. Store only a key ID and SHA-256 digest of each high-entropy value. Never use this scheme for human passwords. A containerized process cannot see how its port was published, so publish demo ports only on 127.0.0.1 and test the rendered Compose configuration for it. Outside a container, demo mode refuses a non-loopback address. Both listeners accept only `localhost` or `127.0.0.1` with their own port as Host. This stops DNS rebinding but does not authenticate a network client. Browsers share cookies across ports, so the agent listener ignores them. Validate Origin, disable cross-origin access and require a session for every management data read. Never embed bootstrap values in the UI bundle or a URL.

**Lab and pilot.** People sign in with [OIDC authorization code](https://openid.net/specs/openid-connect-core-1_0.html) and [S256 PKCE](https://www.rfc-editor.org/rfc/rfc9700.html). Configure one issuer, verify signature, issuer, audience, state, nonce, expiry and exact callback. Resolve identity by issuer and subject. Pre-provision memberships, deny unknown subjects. Require provider MFA for administration and review. Use opaque server-side sessions, rotate at login, recheck membership each request, expire after 15 minutes without activity or eight hours in total. An answer to a poll is not activity. Secure, HttpOnly, SameSite=Lax host-only cookies, anti-CSRF tokens and origin checks protect mutations. Only the explicit HTTP loopback demo can relax Secure. See [session guidance](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html).

- Analyst reads redacted inventory, policy history and evidence. Developer sees only owned agents, their documentation and safe status. Reviewer reads the relevant evidence and votes subject to separation rules. Operator provisions agents, publishes policy, revokes access and reconciles unknowns. No web role can change audit rows or supply a destination URL.
- In a pilot every REST agent key lives at most 24 hours, including the first one that `seed` creates. A new epoch ends it at once. An operator can let an agent renew its key for up to 90 days ([ADR 0018](adr/0018-token-renewal.md)). Each renewal ends every other key of the agent, except the one it replaces, which works for five more minutes. The MCP endpoint accepts only its own authorization profile. A stolen credential still represents its agent until expiry or revocation. No identity derived from user-supplied agent labels.
- Every tenant-owned key, unique index and foreign key includes `tenant_id`. A single configured tenant anchors the lookup before credential resolution. Every transaction sets that trusted tenant with transaction-local scope, including background tasks. Missing context denies access. Apply [forced row-level security](https://www.postgresql.org/docs/current/ddl-rowsecurity.html) with both read and write checks. Use [transaction-local settings](https://www.postgresql.org/docs/current/sql-set.html) and test pooled connection reuse. Neither runtime role owns tables or has BYPASSRLS. Never let a browser set tenant context. RLS cannot restrain a database owner or compromised service that can change its own session context.
- Separate migration owner, enforcement and management grants. The [role table](REFERENCE.md#database-roles) sets the exact rights. Enforcement can also move calls and consume approvals. Management can also publish policies, issue agents, vote and reconcile unknown calls. Both append events only through the append routine. No general update of dispatch records from the UI. Restrict ledger writes to an append routine with a fixed search path, explicit grants, checked tenant and expected predecessor. Revoke public execution, table mutations and TRUNCATE. The owner is absent from serving containers.
- Sign-in has its own small limit of open requests, because it waits for the provider. A slow provider therefore cannot stop people who are signed in, and MCP token checks have a separate limit for the same reason.
- Mount local files through [Compose secrets](https://docs.docker.com/compose/how-tos/use-secrets/) with private host permissions. Keep database, session, action binding, audit and connector keys separate. Store references only for outbound credentials. Pilot deployments inject short-lived material from the customer's secret manager. Rotate connector credentials by publishing a new integration revision and revoking the old credential. Give the verifier current and old audit public keys, never a private key. Remove a retired private key from the serving environment. A process compromise exposes mounted secrets. Split identities and processes before shared hosting.

## Storage and verifiable evidence

Names below describe logical relations. Use PostgreSQL UTC timestamps, UUID primary identifiers and immutable tenant-local slugs. Omit redundant indexes already implied by uniqueness. Sensitive bodies remain in memory only for the active request.

- **Configuration.** `tenants` has ID, slug, generation, active policy pointer and binding key ID. `schema_migrations` has version, checksum, time and the oldest version a binary must know, and is not tenant-owned. `agents` has ID, owner subject, slug, status and credential epoch. `credentials` holds principal type and ID, key ID, digest, expiry and revocation time. `integrations` identifies an immutable slug and active revision. `integration_revisions` holds connector kind, allowed origin reference, credential references and the digest of the applied tool set. `policies` stores immutable revision, schema, canonical content, digest, publisher and publication time. Lock the tenant row to allocate revisions and switch pointers.
- **Creation order.** One bootstrap transaction creates the tenant and key references, publishes policy revision 1, initializes the audit head, sets the active policy and records the first events. A new pilot starts with no rules, people, agents or integrations. Demo mode also seeds synthetic identities, credentials, an integration and its first revision before publishing the lab policy. The first migration includes calls, events and the session relations. Later migrations added the approval, verifier and external binding relations. Export relations are only planned.
- **People.** `memberships` stores principal, role and status. `sessions` stores session digest, principal, second-factor flag and timestamps. The CSRF token is derived from the session cookie and is not stored. A person has a unique issuer and subject. `workload_bindings` uniquely maps an issuer and client ID to an agent.
- **Calls.** `calls` holds ID, agent, credential, retry-key digest, request fingerprint, binding key ID, safe action summary, integration ID, integration and policy revisions, generation, credential epoch, state, decision, reason, attempt time and completion time. Unique tenant, agent and retry digest. Index tenant with state and attempt time for recovery. The current row is a projection. The ledger retains every transition.
- **Standing.** `agents` and `people` hold the time of their last change of status or identity. A review or vote older than that no longer counts, so undoing a revocation revives nothing.
- **Reviews.** `approvals` holds ID, unique call reference, binding digest, expiry, state, version, reviewer, vote reason, vote and consumption times. Only one grant per call. Add tenant-state-expiry index. Partial unique call index on tenant, integration and incident applies to writes in `dispatching` or `unknown`. Reconciliation moves `unknown` to `reconciled` with an attested outcome.
- **Verifier.** `checkpoints` stores sequence, tag, report time, verifier identity and status per tenant. Only a routine can write it, and a confirmed position must name a stored event. A mismatch sets the tenant's dispatch freeze under the configuration lock. Check the flag on every reservation. Permit only an offline owner to clear it after a successful independent reconciliation. Preserve the incident outside the disputed ledger.
- **Evidence.** `audit_heads` stores the last sequence, tag and audit key ID per tenant. `events` is unique on tenant and sequence, and tenant and event ID. Index tenant with call ID and sequence, with agent and sequence, and with time and sequence. Store `schema, seq, event_id, at, tenant_id, request_id, actor_type, actor_id, credential_id, kind, call_id, agent_id, tool, integration_id, integration_revision, policy_revision, policy_digest, matched_rules, decision, state, reason, safe_summary, signal_codes, approval_id, target_receipt_ref, key_id, prev_tag, tag`. Use stable IDs and explicit nulls. `credential_id` names the credential that authenticated the actor. `key_id` names the audit key pair. Return labels in API projections. A call need not exist for a login or policy change.
- **Export to a SIEM (planned).** A per-destination `export_cursors` row holds last acknowledged sequence, lease expiry and retry time. Read the ledger in order, batch, retry with bounded backoff and deduplicate by tenant and event ID at the sink. Track lag and stop pruning unacknowledged segments. No send in the call transaction.

### Evidence procedure

1. Allowlist safe fields at the producer. Record the resource, such as the incident ID, the version and fixed resolution, decision, rules and IDs. An event is at most 32 KiB. A changed sign-in identity appears as a keyed digest, so an export cannot confirm a guessed name. Exclude raw arguments, prompts, model output, authorization headers, session cookies, full URLs, SQL, arbitrary exception text and target bodies. Encode untrusted labels as text. Apply the same rule to traces and exports. See [OWASP logging guidance](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html).
   Record `agent.created`, `agent.disabled`, `agent.rotated`, `policy.published`, `integration.changed` and membership changes with the actor and affected IDs in the same transaction as the change. Include role and credential epoch transitions without their secrets. Authentication events use `session.opened` and `session.closed`. Bootstrap and later migrations use an identifiable offline operator. Migrations before bootstrap precede the ledger and appear only in `schema_migrations`. Ensure one failed audit append rolls back the mutation.
2. Inside the state transaction lock the tenant head. Use sequence 1 with an all-zero 64-byte predecessor at genesis. Set `seq=last+1` and `prev_tag` to the prior tag. Canonicalize all persisted event fields except `tag` using [RFC 8785](https://www.rfc-editor.org/rfc/rfc8785.html). Encode timestamps as UTC microseconds, sequences as decimal strings and binary fields as lowercase hex. Reject unsupported values. The tag is an [Ed25519](https://www.rfc-editor.org/rfc/rfc8032.html) signature over UTF-8 `aegis.event.v1`, one zero byte and those canonical bytes, made with the private key named by `key_id`. The event schema fixes the algorithm. Never select it from an event. See [ADR 0007](adr/0007-evidence-signatures.md). Insert and advance the head atomically. Rollback consumes no sequence. The append routine checks predecessor and sequence. It never holds the signing key.
3. Verify [exported rows](REFERENCE.md#export-and-saved-head) offline in sequence, checking tenant, predecessor, signature and the final head against a trusted checkpoint. Output the first bad sequence or missing range. A missing key or absent checkpoint is an explicit incomplete verification. On rotation, append a transition naming the new key under the old key. Start the next event using the new key and previous tag. The transition does not make the new key trusted. Deliver its public key to the verifier outside the database. A key counts only for the events of its time.
4. In the core installation the operator saves a verifier-confirmed head outside the database. In the lab and a pilot the independent job `aegis checkpoint` verifies the ledger and keeps its own position. It has the public key, a client certificate for the verifier listener and no dispatch privilege. Run it on a machine that the database administrator does not control, every five minutes or more often, and keep its position in immutable storage such as [S3 Object Lock](https://docs.aws.amazon.com/AmazonS3/latest/userguide/object-lock.html). It reports the events since its saved position first, then checks the whole ledger in ranges between the reports, at its start and once a day. The file `<head>.whole` beside the position says when everything was last confirmed. If it is missing, older than two such periods or withdrawn, the job checks everything before it reports. After a mismatch it checks everything again until the ledger is right ([ADR 0009](adr/0009-verifier-and-gate.md)). Warn about a stale checkpoint after ten minutes. A mismatch freezes dispatch until an operator has investigated. Where checkpoints are required, dispatch also stays closed after each start until the first report, and again after the database was restarted, replaced or restored. An unavailable external checkpoint store increases the unanchored interval. Local append failure always stops dispatch.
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

A first visit to the console transfers 666 KB. The largest content is visible after 0.2 s here, and after 3.7 s with a simulated 1.6 Mbit/s connection, 150 ms of delay and a four times slower processor (medians of five loads). The server sends the files uncompressed, and the browser keeps them.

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
