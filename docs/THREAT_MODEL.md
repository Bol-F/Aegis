# Aegis threat model

**Updated 23 December 2026, after an independent review of the implementation.** Controls marked P1 to P4 are implemented. A phase is not evidence that a control works in a customer's network. The [check registers](ROADMAP.md#p1-check-register) name the test behind each control and what is still open. See the [trust boundaries and flow](ARCHITECTURE.md#system-context) and [demo gates](ROADMAP.md). Use synthetic records for verification.

## What must remain true

An untrusted agent must not turn text into authority. Only a registered, active identity can request a catalog action. The exact operation sent to the target must be the operation authorized and, if required, reviewed. An investigator must be able to distinguish a denied request, a committed permit, a reported target outcome and uncertainty. No customer should see another customer's evidence.

Protect tool credentials, agent identities, human sessions, policy revisions, review rights, incident state, sensitive inputs and evidence. Assume an attacker can write content an agent reads, operate a compromised agent with valid credentials, control a tool response, or submit malicious labels. Also consider an abusive operator, a stolen reviewer session, database-only write access, compromised dependencies and partial outages. The host administrator, identity provider and target service are distinct roots of trust.

The primary boundary is the path from the agent network to Aegis and from Aegis to a credential-protected service. The browser API, secret mounts, database roles, verifier and later export destinations create other boundaries. Neither a service name nor an LLM's explanation authenticates a request.

## Reference map

Use [OWASP Top 10 for Agentic Applications 2026](https://genai.owasp.org/resource/owasp-top-10-for-agentic-applications-for-2026/) and [OWASP LLM Top 10 2026](https://genai.owasp.org/top-10-for-llm-applications-2026/) independently. The [agentic publication](https://genai.owasp.org/wp-content/uploads/2026/11/OWASP-Top-10-for-Agentic-Applications-2026-12.6-1-1.pdf) predates the current LLM numbering. In this review LLM03 means excessive agency and LLM10 means improper output handling.

Technique IDs below follow [MITRE ATLAS release v2026.11](https://github.com/mitre-atlas/atlas-data/releases/tag/v2026.11) and its [tagged technique data](https://github.com/mitre-atlas/atlas-data/blob/v2026.11/dist/v6/ATLAS-2026.11.yaml). They describe adversary behavior. OWASP and ATLAS tags are traceability aids. They do not establish certification or full coverage.

## Threats to customer agents and systems

### C1 · Instructions hidden in evidence — high

**ASI01 Agent Goal Hijack, LLM01 Prompt Injection, AML.T0051.000 and AML.T0051.001.** A ticket, alert or model response steers an agent into requesting an unrelated operation. [Research on SOC log ingestion](https://arxiv.org/abs/2605.24421) illustrates the risk.

**P1** restrict tools and arguments and deny by default. **P3** require independent approval for a close. **P5** label suspicious content only in fields Aegis actually sees. Test paired clean and annotated synthetic inputs under identical permissions. Aegis cannot inspect an agent's private context or prevent misleading summaries.

### C2 · Excess privilege or destructive use — critical

**[ASI02 Tool Misuse and Exploitation](https://genai.owasp.org/agentic-applications-2026/asi02-tool-misuse-and-exploitation/), LLM03 Excessive Agency, AML.T0053 and AML.T0101.** An allowed tool could change the wrong resource or be used outside the user's intent.

**P1** exact grants, closed shapes and no arbitrary destinations. **P2** read-only target credentials and a separate customer-side network rule. **P3** a separate write credential, hard approval floor, target version check and one-use binding. **M2.5** a policy can name the objects and argument values that an agent may use, and a condition that cannot be evaluated never allows. Verify a mismatched incident cannot use a grant. A valid authorized read may still be inappropriate. The pilot has no end-user row entitlement model. A condition compares text exactly, so another spelling of an object is another value. A list of allowed objects is safe against that. A list of denied ones works only if the connector accepts one spelling per object ([ADR 0013](adr/0013-conditions-groups-limits.md)).

### C3 · Stolen agent identity or confused deputy — critical

**ASI03 Identity and Privilege Abuse, AML.T0083 and AML.T0098.** Another workload reuses an agent credential or expects the gateway to forward a token to a different resource.

**P1** separate agent and reader credentials. **P2** expire, scope, rotate and recheck status at dispatch reservation. **P4** validate issuer, client binding, audience, scopes and signature. **P5** separate downstream OAuth client and per-target secret. **P6** attest workloads when supported. Verify wrong-audience tokens fail and upstream requests never contain the incoming token. Credential theft remains effective until revocation or expiry. See [MCP proxy security](https://modelcontextprotocol.io/docs/2026-07-28/tutorials/security/security_best_practices).

### C4 · Tool poisoning and malicious results — high

**ASI04 Agentic Supply Chain Vulnerabilities, ASI05 Unexpected Code Execution, LLM04 Supply Chain, LLM10 Improper Output Handling, AML.T0110.000–002.** Untrusted definitions, changed implementations or returned content alter agent behavior.

**P2** reviewed catalog, typed calls, response field allowlist, size limits and text-only rendering. **P4** expose a fixed read tool. **P5** compare remote definitions to an operator-approved digest and quarantine changes. Test a renamed field, oversized response and unapproved definition. No dynamic plugin loading, command executor or raw HTML. An upstream can change behavior while retaining the same schema.

### C5 · Poisoned memory, models or agent messages — high, partly outside scope

**ASI06 Memory and Context Poisoning, ASI07 Insecure Inter-Agent Communication, LLM05 Data and Model Poisoning, LLM09 Vector and Embedding Weaknesses, AML.T0080 and AML.T0070.**

**P1** reevaluate every observable action, regardless of its claimed source. **P2** avoid forwarding arbitrary target content. **P4** reject self-asserted client identity. Verify that a claimed supervisor name changes no authorization. **Uncovered** model training, retrieval quality, vector-store isolation, persistent agent memory and direct agent-to-agent messages. Customers must control those separately.

### C6 · Sensitive data leakage — critical

**LLM02 Sensitive Information Disclosure, LLM08 Hidden Context Exposure, AML.T0086.** Authorized tools can inadvertently become data channels.

**P1** accept only fixed fields, with no prompt, raw payload or secret logging. **P2** limit read results to the approved projection and pin egress. **P5** add bounded checks on visible inputs and outputs. On a required check failure withhold output and record the relevant outcome. An already completed external mutation cannot be undone by response filtering. Test synthetic canaries across browser, trace, log and export. Off-path provider traffic, hidden context and covert channels are uncovered.

### C7 · Unbounded loops and cascading failures — high

**ASI08 Cascading Failures, LLM06 Unbounded Consumption, AML.T0034.002 and AML.T0029.** Repeated calls overwhelm the gateway, model budget or target.

**P1** limit request sizes, concurrency, rate and demo turns. A slow sender holds no shared slot. **P2** bound target waits, refuse excess demand and cap one agent at half of the target capacity. **P3** suppress duplicate dispatch and unresolved writes. **M2.5** a policy can limit the calls of one tool for each agent and minute or hour. Parallel requests of one agent are counted one after another in the transaction that permits them. **P6** coordinate limits across replicas. Test a controlled burst and an unavailable target. Aegis cannot cap model spending outside the gateway. A policy limit has edges: up to five approved writes can follow shortly after it is reached, every agent has its own count, also in a group, and after a restore the count starts from the restored calls.

### C8 · Misleading human review — high

**[ASI09 Human-Agent Trust Exploitation](https://genai.owasp.org/agentic-applications-2026/asi09-human-agent-trust-exploitation/), LLM07 Misinformation, AML.T0067.002 Action Summaries.** A plausible summary hides the true action or encourages rubber-stamping.

**P3** derive review facts from normalized arguments, refuse a request with an argument that the review would not show, identify the actual target, separate reviewer from owner and publisher, reject stale reviews and avoid bulk approvals. Test two simultaneous votes and a changed resource version. The console shows the operation, never text from the ticket, and links to the ticket at its source. It keeps the change, the target and the time left in view during the decision, preselects nothing and offers no bulk action. The button that confirms ignores the second press of a double-click. Rows of the queue hold still until ten seconds after the last use of the list by pointer, touch or keyboard. A click on a row only opens the review, which shows its own facts. A call that an operator settled as `no_effect` says that nothing happened. Only a confirmed effect is green. One resource has one open review and an agent at most five. Human error, fatigue and collusion remain possible.

### C9 · Autonomous misuse and bypass — critical

**ASI10 Rogue Agents, AML.T0081.** A workload uses another route, acts on old authority or chains individually allowed reads.

**P2 prerequisite for any connected pilot** restrict target identity and network paths, remove direct credentials, test that the agent cannot reach the target or management API directly. Disable compromised agents. **P5** alert on repeated denials and unusual volumes. Aegis cannot stop direct access through another account, unmanaged tools, an alternative network or an already committed operation. Record failed containment tests as a release blocker.

## Threats to Aegis

**G1 · Cross-tenant or cross-role disclosure — critical.** A forged ID, pooled session or cursor selects the wrong evidence. **P1** bind the configured tenant, enforce composite keys and forced row policies. **P2** test a second synthetic tenant, missing context, recycled connections and developer access to another owner's records. Deny before revealing existence. Database ownership or a compromised process defeats this layer. See [PostgreSQL RLS limits](https://www.postgresql.org/docs/current/ddl-rowsecurity.html).

**G2 · Management takeover and malicious publication — critical.** A stolen session or overprivileged administrator changes policy, roles or routes. **P1** loopback reader only. **P2** private listener, validated OIDC, MFA for operators and reviewers, short sessions that polling does not extend, local roles, ETags, immutable revisions, fixed routing and audited changes. **P3** independent reviewer and immutable write floor. Verify reader writes, stale publication and operator self-approval fail. People, roles and integrations change only offline. **M2.5** the preview compares every request that a new policy can decide differently, shows up to five examples for each pair of decisions, says if there are more, and counts what it cannot compare as wider. `aegis admin publish` can also publish a stored policy. It needs the owner role and the signing key, says what becomes wider, before and with the publication, and publishes only in place of the active revision that its caller names. It cannot know that the caller read the difference. It names an active operator, who then cannot vote on its reviews, and is recorded as an offline change. Whoever runs it can name any operator, so its event proves the host account and not the person. A revocation that someone undoes still ends every older request and vote. A sign-in that overlaps a change of the same person sees either all of the change or none of it. In the second case a change of the identity or the status ends its session, and a removed role stops working with the next request. Giving the role back revives a session from before. A legitimate operator can still publish overly broad read access. Independent policy co-signing is deferred to P6 if required.

**G3 · SSRF and credential exposure — critical.** A connector or discovery request reaches an unintended network. **P2** fixed origins, verified TLS, approved network and port, per-dial address validation, no redirects, no ambient proxy, no customer-supplied URL in actions. **P4–P5** preconfigure issuer and metadata locations, check discovered issuers and key sources, separate credentials by destination. **M2** one shared package sends every request, and a connector can import neither it nor a network package, so a new connector inherits these limits. A target speaks one connector, so a changed row cannot send its credential with a request that was made for another connector. Test a mock out-of-range resolution and redirect without connecting. See [OWASP SSRF guidance](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html).

**G4 · Request ambiguity and approval replay — critical.** Parser differences or a race authorize a different action. **P1** reject ambiguous input, bind the normalized action and serialize retry claims. **P3** lock call and approval, recompute under current configuration and consume once. **P4** reject inconsistent protocol headers and body. Test reordered equivalent fields, repeated keys, stale epochs, expiry and concurrent resumes. The configuration lock is fair, so steady traffic cannot delay a revocation. An external service ignoring preconditions or idempotency cannot receive writes.

**G5 · Forged audit history or restored old state — high.** A database writer changes events or removes a suffix. **P1** restrict append privileges, serialize the tenant chain and verify against an offline head. **P3** independent checkpoints, a full recheck after each start and every day, a dispatch gate after a restart of Aegis or a change of its database, and a restore drill. After a restart of the verifier dispatch can open before the full recheck ends, so tampering with older events is noticed later ([ADR 0009](adr/0009-verifier-and-gate.md)). Test modified, reordered and missing rows plus an old backup. **M2.7** a restored copy loses all authority before dispatch can open, and the verifier moves to it only with the code of a signed event that names its own position ([ADR 0014](adr/0014-recovery-and-keys.md)). A recovery that was forgotten after a restore from a very new backup goes unnoticed. A replaced audit key counts only for the events of its time, which the gateway learns from a file and not from the database. Call records carry no signature, so the console compares each one with its signed events. A database administrator can alter live configuration. A stolen application signing key permits fabricated future events. The verifier holds only the public key and cannot fabricate events, as [ADR 0007](adr/0007-evidence-signatures.md) requires. Replacing its trusted public key would defeat verification, so deliver that key outside the database. A chain cannot prove truth at the source.

The management role serves the browser and the verifier. Someone who controls that database role can report the current end of the ledger as verified, and so open the gate after a restart. The database refuses any position that is not stored. The verifier's own saved position is unaffected and still reports the mismatch, which freezes dispatch. A separate database role would not help while one process holds both.

**G6 · Outage, saturation or partial commit — critical.** **P1** fail closed on unavailable state, limit pool waits and keep client-side outage metrics. **P2** maintain separate pools and count outcomes that stay unknown. Aegis does not monitor disk space or count failed target calls, so that stays the operator's task. The export role cannot take the lock that every decision needs. A serving or administration process that stalls inside a transaction loses its locks after five seconds. An export has no such limit. A stalled one can hold up a migration of the events table, and every decision with it. The management role can stop decisions through its own lock routines and the freeze. **P3** persist a permit before I/O, send nothing if its commit is not confirmed, mark ambiguous effects unknown, reconcile against receipts and forbid blind retries. Test failure before and after commit, completion write loss and restart. A process crash can take down both listeners. An unreachable gateway cannot create a complete attempt log.

**G7 · UI, log or export injection — high.** **P1** strict output encoding, static assets, content security policy, bounded labels, parameterized database access and allowlisted event fields. **P2** same-origin browser requests, CSRF checks and no active content in target responses. **P5** structured sink encoding and a restricted destination. **M2** the process replaces every message of the standard logger, because Go's HTTP client puts text of a target into some of them. Verify hostile-looking synthetic labels render literally and disappear from sensitive fields. Exported copies follow the recipient's retention policy. See [logging guidance](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html).

**G8 · Compromised build, dependency, plugin or runtime — critical.** **P1** lock inputs, review coding-agent changes, pin container sources and CI actions by digest, scan dependencies, keep secrets out of builds, run without root, restrict filesystem writes and prohibit host control sockets. **P2** inventory the contents of the image and isolate runtime credentials. Signed image provenance is still open. **M2** an import check keeps I/O out of connectors. It reads source and is no sandbox. **P5** allow compiled, reviewed extensions only. **P6** separate process and credential domains if needed. Test forbidden imports and missing key mounts. A fully compromised binary or host can defeat in-process enforcement. See [Go security guidance](https://go.dev/doc/security/best-practices).

**G9 · Detector failure or telemetry poisoning — high.** **P1** generate request IDs in the gateway and ignore any from the client. **P5** bound execution time and input, distinguish unknown signals, refuse on required-check failure and test a benign control set. A detector has no direct authority. False negatives and overblocking persist. The audit record remains authoritative when the trace or sink is missing.

## Release rule

A release owner must link each applicable check to an actual test result. An untested control is an open risk. Never enable writes until containment, independent review, target preconditions, ambiguous recovery and evidence verification pass together. Revisit this model when changing tenant scope, execution paths, credential custody, the connector contract or supported protocols.
