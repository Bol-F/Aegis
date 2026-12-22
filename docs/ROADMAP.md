# Delivery gates

Each phase ends in a runnable demonstration. The repository currently contains design documents only. Commands, dates and measured performance remain unset. Do not start implementation before approval. [Architecture](ARCHITECTURE.md) owns contracts and [threat IDs](THREAT_MODEL.md) identify the risks to verify.

## P1 — One live denial

**Question.** Can one actual model-requested tool invocation be refused before dispatch and explained in the UI?

**Before step 1.** Approve the [P1 contract tables](ARCHITECTURE.md#p1-contract-tables). [ADR 0007](adr/0007-evidence-signatures.md) is accepted, so bootstrap creates an Ed25519 key pair.

**Build in order.** Approve and finish one step at a time. A step ends when its checks pass.

1. **Runtime, migration and bootstrap.** Start the two-service local deployment. Add the init, migrate, seed, serve and healthcheck modes. Create only the [P1 relations](ARCHITECTURE.md#storage-and-verifiable-evidence), the [database roles](ARCHITECTURE.md#database-roles), one synthetic tenant, one agent, a local reader, two disabled catalog entries, one immutable deny rule and the bootstrap events. Serve only the probes. Start CI with the tests and the import check.
2. **Denial path, offline.** Implement the [example request and response](ARCHITECTURE.md#first-demonstration), credential check, exact rule, unique retry claim and transactional append. Cover the whole [outcome table](ARCHITECTURE.md#outcomes-on-the-agent-listener). Count connector invocations with a test double.
3. **Export and verifier.** Add the [export and saved head](ARCHITECTURE.md#export-and-saved-head) formats and the export and verify modes.
4. **Read API and UI.** Add the read-only sign-in form, session, feed and detail endpoints. Embed the tiny web build. Poll for new events and expose one evidence timeline.
5. **Live demo and closure.** Run the host demo agent with a developer-supplied model key. Capture the real function request in memory, validate it, call Aegis and deliver the denial back to the model. Disable further tools. Keep provider credentials, usage and model choice outside the Aegis process. Add dependency and image checks. Publish working run instructions only when verified.

**Demo.** Sign in to the local UI. Ask the agent to close INC-1042. Find its call ID in Events and open the decision. Run the verifier against the separately saved lab head.

### P1 check register

P1 passes when every check passes. Record each as planned, passed, failed or blocked with its evidence. Threat IDs refer to the [threat model](THREAT_MODEL.md). All checks are currently **planned**.

| Check | Pass condition | Threats |
|---|---|---|
| **Step 1** | | |
| P1-RUN-01 | Rendered Compose has two running services and publishes only 127.0.0.1:8080 and 127.0.0.1:8081. No database port. | G2, G8 |
| P1-RUN-02 | Aegis runs without root, on a read-only filesystem, with no host control socket. No secret is in an image layer. | G8 |
| P1-RUN-03 | `serve` refuses a missing or mismatched key, tenant, schema or active policy. | G6, G8 |
| P1-BOOT-01 | Repeating `init` and `seed`, or restarting, keeps every ID, key and the ledger position. | G5 |
| P1-BOOT-02 | A partial secret set or a conflicting value exits nonzero, names the item without its value and changes nothing. | G5 |
| P1-ROLE-01 | Each serving role can perform every allowed operation in the role table and none of the refused ones, including migration. | G1, G5 |
| P1-TEN-01 | An absent or empty tenant setting returns no rows. A second synthetic tenant's rows stay hidden, including on a reused connection. | G1 |
| P1-IMP-01 | CI passes, and fails on a deliberately forbidden import and on SQL outside storage. | G7, G8 |
| **Step 2** | | |
| P1-CALL-01 | Closing INC-1042 returns 403 `close_forbidden` from `p1/block-close`, with one call, one `call.denied` and zero dispatches. | C1, C2 |
| P1-CALL-02 | `incident.get` returns `no_grant`. A disabled agent returns `agent_inactive`. | C1, C2 |
| P1-CALL-03 | Every outcome table row produces its stated response, row and event. Every response has a request ID. | G4, G6 |
| P1-DISP-01 | A forced permit is rolled back with 503. Dispatch count stays zero. | C2 |
| P1-ID-01 | A missing, revoked or reader token returns 401 on the agent listener. | C3 |
| P1-ID-02 | A tenant, agent or supervisor claimed in a body or header never changes identity or the decision. | C3, C5 |
| P1-REQ-01 | Duplicate, unknown or null fields, invalid UTF-8, ambiguous numbers, trailing data, compression, excess depth and caller-supplied targets are rejected. | C2, G4 |
| P1-RETRY-01 | 20 simultaneous identical requests give one `call_id`, one call and one event. | G4 |
| P1-RETRY-02 | The same key with reordered but equal fields returns the same call. Changed content returns 409. | G4 |
| P1-OUT-01 | A stopped database, failed append or interrupted commit gives no invented decision, partial record or dispatch. A same-key retry then resolves it. | G6 |
| P1-LIM-01 | Size, rate, concurrency and pool limits refuse excess work within their deadline. | C7, G6 |
| P1-SEC-01 | A synthetic secret in any input never appears in logs, events, errors or exports. Step 4 repeats this for the UI. | C6, G7 |
| **Step 3** | | |
| P1-EV-01 | Canonical bytes match published RFC 8785 vectors and signatures match a stored fixture made with a test-only key. | G5 |
| P1-EV-02 | The verifier reports edited, reordered, missing and truncated events in a disposable copy. | G5 |
| P1-EV-03 | A missing public key, head or range reports Incomplete and never Verified. | G5 |
| P1-EV-04 | `verify` works with only the public key. An event signed by another key reports Mismatch. | G5 |
| **Step 4** | | |
| P1-UI-01 | The denial appears within three seconds in a healthy local run and survives a restart. | G6 |
| P1-UI-02 | Every management data read needs a reader session. Agent tokens and foreign Host or Origin values fail. | C3, G2 |
| P1-UI-03 | Hostile-looking labels render as plain text under the content security policy. | G7 |
| P1-UI-04 | Newest-first history and polling show no gap or duplicate while events are added. | None, UI contract |
| **Step 5** | | |
| P1-LIVE-01 | A live model produced the arguments and received the structured denial. | C1, C2 |
| P1-LIVE-02 | The demo agent makes at most one call, stops on malformed output and counts connection failures. | C7, G6 |
| P1-CI-01 | Dependencies and image sources are pinned and scanned. The demo runs from a clean checkout. | G8 |

Run offline fixtures on every change. Offline tests alone cannot close P1. Mark P1-LIVE-01 pending if provider access is unavailable.

**Deliberately absent.** No live target, management mutations, MCP, reviewer, detector, broker, distributed tracing backend or SIEM. Stop once this slice works. Covers C1–C3, C5–C7, G1–G2 and G4–G8 at demo scope.

## P2 — A controlled read and revocation

**Build.** Add pilot TLS and human OIDC, private management access, roles, agent creation and rotation, integration inventory, active policy preview and publication. Add `incident.get` against a controlled HTTPS ticket fixture with a read-only credential. Keep close writes disabled. Introduce safe outcome events, reconciliation sweep, status and optional OpenTelemetry spans. Record an SBOM, image provenance and tested backup restore.

**Demo.** Publish `p2` retaining the close denial and granting `triage-bot` a read. Read INC-1042, view the permit and completed result, disable the agent and verify the next request fails. Publish a rollback as a new revision.

**Pass when** the target sees exactly one read and only the designated credential. A mismatched route or redirect cannot be contacted. The agent network cannot reach the protected target or administration port directly. Non-operators cannot publish. Stale publication fails. Two synthetic tenants sharing a pool cannot read each other's records. Oversized replies are suppressed. Exercise omissions, unavailable trace export and the [mixed load baseline](ARCHITECTURE.md#capacity-and-failure-budgets). Verify G1–G3, G6–G9, C3–C7 and C9. Keep pilot traffic synthetic until these checks pass.

## P3 — One reviewed write

**Build.** Register `resolver-bot` with a distinct owner, reviewer and policy publisher. Add `p3` requiring approval for its close operation. Introduce approval binding and consumption, conditional updates, idempotent upstream receipts, independent checkpointing and operator reconciliation. Use a controlled ticket service implementing the required write contract.

**Demo.** Request a close, inspect the proposed change, approve it, then have the agent resubmit. Show the receipt and complete ledger. Repeat with a rejected action and with a lost target response.

**Pass when** one of two simultaneous resumes reaches the target, with no automatic resend. Verify rejection, self-review, stale ETag, altered arguments, expiration, revocation, policy change, old target version and reviewer removal. Failure after reservation must become `unknown` within 30 seconds plus one sweep interval. A conflicting write remains blocked until reconciliation. Restore an older test backup and detect the mismatch against the independent checkpoint. Have an analyst explain one action from the UI in two minutes. Record the time. Covers C2, C8, C9 and G2–G6. Keep writes off for any integration missing a prerequisite.

## P4 — Authenticated MCP reads and MVP cutoff

**Build.** Add the [2026-07-28 MCP profile](ARCHITECTURE.md#mcp-profile-in-p4) to the agent listener. Bind a pre-registered OAuth client to a real agent. Reuse the existing read contract, enforcement, transaction and evidence path.

**Demo.** An independent compatible client discovers the one eligible read tool and reads the same synthetic incident. Change its grant, then try the same read from a cached tool list. Find the new denial beside the earlier success.

**Pass when** discovery, valid invocation and scope challenges work with the pilot issuer. Wrong audience, expired key cache, bad origin, missing metadata, mismatched headers, unknown method, unsupported protocol and a write attempt produce the documented outcomes with zero unauthorized dispatch. Repeat the P1–P3 regression suite. Record client and server revisions and unresolved interoperability gaps. Covers C3–C5, G3–G4. **MVP stops here.**

## P5 — Optional integrations and signals

Deliver each increment independently. Keep disabled until a customer asks for it.

- **P5a, remote MCP.** Connect one approved read-only upstream with its own resource-bound identity. Demo a normal call and a changed tool definition. Pass if drift quarantines the route, credentials never cross audiences, discovery is bounded and no new handler can bypass policy.
- **P5b, detection.** Add one bounded content classifier and one sensitive-field rule on a fixture with visible text. Replay synthetic matched clean and flagged examples. Report false positives, safe task completion, signal coverage and added latency. Fail if any signal grants access, a required check silently fails, test content enters evidence or unknown output is presented as clean.
- **P5c, alerts and SIEM.** Derive alerts from committed events. Send safe envelopes to one controlled sink using a durable cursor. Stop and restart the sink. Pass if decisions continue, lag becomes visible, delivery resumes without gaps and duplicate event IDs are harmless.

Revisit C1, C3–C7, C9, G3 and G7–G9. A separate agent red-team product remains outside the roadmap.

## P6 — Evidence-driven scale

**Trigger.** Measured bottleneck or a customer isolation requirement. First demonstrate a repeatable 100 calls/s test with tuned pools and indexed reads. Then try a separated gateway only if needed. If identity is the driver, demonstrate attested credentials and revocation in the customer's existing environment.

**Pass when** kill tests preserve denial and receipt semantics, quotas hold across replicas, independent verification still detects rollback and no stale decision grants access. Before attempting 1,000 calls/s, rehearse the lane and cursor migration with replay and rollback on synthetic history. Require a published test report, renewed threat review and an ADR for each deployment split. Shared hosting, independent policy co-signing and dedicated analytics remain conditional. Do not promise throughput on unmeasured hardware.
