# Delivery gates

Each phase ends in a runnable demonstration. Phases P1 to P4, the milestones M1, M1.5, M2, M2.5, M2.7 and M3 to M5, the behavior of U1 and the design of U2 are implemented. P5 and P6 need approval before they start. [Architecture](ARCHITECTURE.md) owns contracts and [threat IDs](THREAT_MODEL.md) identify the risks to verify.

**How to read the registers.** Results up to M1.5 are from 23 December 2026, those of U1 from 24 December and those of U2 and M2 from 25 December, and those of M2.5, M2.7 and M3 to M5 from 27 December, on one Windows machine with Docker Desktop. **Passed** names the automated test or command that shows it. **Open** says what is missing. All tests use synthetic services, so none of them replaces a test in a customer's network. The CI workflow runs the same tests on a pull request, except the browser tests in Firefox and WebKit.

## P1 — One live denial

**Question.** Can one actual model-requested tool invocation be refused before dispatch and explained in the UI?

**Built in this order.** A step ended when its checks passed.

1. **Runtime, migration and bootstrap.** Start the two-service local deployment. Add the init, migrate, seed, serve and healthcheck modes. Create only the [P1 relations](ARCHITECTURE.md#storage-and-verifiable-evidence), the [database roles](ARCHITECTURE.md#database-roles), one synthetic tenant, one agent, a local reader, two disabled catalog entries, one immutable deny rule and the bootstrap events. Serve only the probes. Start CI with the tests and the import check.
2. **Denial path, offline.** Implement the [example request and response](ARCHITECTURE.md#first-demonstration), credential check, exact rule, unique retry claim and transactional append. Cover the whole [outcome table](ARCHITECTURE.md#outcomes-on-the-agent-listener). Count connector invocations with a test double.
3. **Export and verifier.** Add the [export and saved head](ARCHITECTURE.md#export-and-saved-head) formats and the export and verify modes.
4. **Read API and UI.** Add the read-only sign-in form, session, feed and detail endpoints. Embed the tiny web build. Poll for new events and expose one evidence timeline.
5. **Live demo and closure.** Run the host demo agent with a developer-supplied model key. Capture the real function request in memory, validate it, call Aegis and deliver the denial back to the model. Disable further tools. Keep provider credentials, usage and model choice outside the Aegis process. Add dependency and image checks. Publish working run instructions only when verified.

**Demo.** Sign in to the local UI. Ask the agent to close INC-1042. Find its call ID in Events and open the decision. Run the verifier against the separately saved lab head.

### P1 check register

P1 passes when every check passes. Threat IDs refer to the [threat model](THREAT_MODEL.md). **P1-LIVE-01 is open, so P1 is not closed.**

| Check | Pass condition | Threats | Result |
|---|---|---|---|
| **Step 1** | | | |
| P1-RUN-01 | Rendered Compose has two running services and publishes only 127.0.0.1:8080 and 127.0.0.1:8081. No database port. | G2, G8 | Passed: `docker compose config` and `docker ps` |
| P1-RUN-02 | Aegis runs without root, on a read-only filesystem, with no host control socket. No secret is in an image layer. | G8 | Passed: `docker inspect`, image scan |
| P1-RUN-03 | `serve` refuses a missing or mismatched key, tenant, schema or active policy. | G6, G8 | Passed: TestServeRefusesMismatch, TestBootstrap |
| P1-BOOT-01 | Repeating `init` and `seed`, or restarting, keeps every ID, key and the ledger position. | G5 | Passed: TestBootstrap, repeated `lab.ps1 up` |
| P1-BOOT-02 | A partial secret set or a conflicting value exits nonzero, names the item without its value and changes nothing. | G5 | Passed: TestBootstrap |
| P1-ROLE-01 | Each serving role can perform every allowed operation in the role table and none of the refused ones, including migration. | G1, G5 | Passed: TestDatabaseRoles, TestReviewBypassInDatabase, and for other permitted writes the P1 to P4 tests that run with these roles |
| P1-TEN-01 | An absent or empty tenant setting returns no rows. A second synthetic tenant's rows stay hidden, including on a reused connection. | G1 | Passed: TestTenantIsolation |
| P1-IMP-01 | CI passes, and fails on a deliberately forbidden import and on SQL outside storage. | G7, G8 | Passed locally: TestImportMatrix, TestCheckDetectsViolations. Open: a run in CI |
| **Step 2** | | | |
| P1-CALL-01 | Closing INC-1042 returns 403 `close_forbidden` from `p1/block-close`, with one call, one `call.denied` and zero dispatches. | C1, C2 | Passed: TestDenial |
| P1-CALL-02 | `incident.get` returns `no_grant`. A disabled agent returns `agent_inactive`. | C1, C2 | Passed: TestDenial |
| P1-CALL-03 | Every outcome table row produces its stated response, row and event. Every response has a request ID. | G4, G6 | Passed: TestDenial, TestRefusedRequests, TestRetries, TestUnexpectedPermitIsRolledBack, TestStorageFailures, TestRateLimit, TestConcurrencyLimit, TestLimit, TestStalledBodies, TestHangingTarget, TestCheckpoints, TestReviewedWrite, TestVotes, TestGrantLapses, TestReviewLimits, TestLostWrite, TestProtocolDecisions |
| P1-DISP-01 | A forced permit is rolled back with 503. Dispatch count stays zero. | C2 | Passed: TestUnexpectedPermitIsRolledBack |
| P1-ID-01 | A missing, revoked or reader token returns 401 on the agent listener. | C3 | Passed: TestRefusedRequests |
| P1-ID-02 | A tenant, agent or supervisor claimed in a body or header never changes identity or the decision. | C3, C5 | Passed: TestRefusedRequests |
| P1-REQ-01 | Duplicate, unknown or null fields, invalid UTF-8, ambiguous numbers, trailing data, compression, excess depth and caller-supplied targets are rejected. | C2, G4 | Passed: TestRefusedRequests, TestDecodeRejectsAmbiguity |
| P1-RETRY-01 | 20 simultaneous identical requests give one `call_id`, one call and one event. | G4 | Passed: TestRetries |
| P1-RETRY-02 | The same key with reordered but equal fields returns the same call. Changed content returns 409. | G4 | Passed: TestRetries |
| P1-OUT-01 | A stopped database, failed append or interrupted commit gives no invented decision, partial record or dispatch. A same-key retry then resolves it. | G6 | Passed: TestStorageFailures, TestInterruptedCommit |
| P1-LIM-01 | Size, rate, concurrency and pool limits refuse excess work within their deadline. | C7, G6 | Passed: TestRefusedRequests, TestRateLimit, TestConcurrencyLimit, TestLimit, TestFullPool, TestStalledBodies |
| P1-SEC-01 | A synthetic secret in any input never appears in logs, events, errors or exports. Step 4 repeats this for the UI. | C6, G7 | Passed for logs, events, calls, exports and answers: TestExportAndVerify. Passed for the console in the lab: planted text in ten places and 18 lab secrets appear in no page, answer, browser storage or log. |
| **Step 3** | | | |
| P1-EV-01 | Canonical bytes match published RFC 8785 vectors and signatures match a stored fixture made with a test-only key. | G5 | Passed: TestCanonicalMatchesRFC8785, TestFrozenFormat |
| P1-EV-02 | The verifier reports edited, reordered, missing and truncated events in a disposable copy. | G5 | Passed: TestVerify, TestExportAndVerify |
| P1-EV-03 | A missing public key, head or range reports Incomplete and never Verified. | G5 | Passed: TestVerify, TestExportAndVerify |
| P1-EV-04 | `verify` works with only the public key. An event signed by another key reports Mismatch. | G5 | Passed: TestVerify, TestExportAndVerify |
| **Step 4** | | | |
| P1-UI-01 | The denial appears within three seconds in a healthy local run and survives a restart. | G6 | Passed in the lab. Over 12 denials the row appeared after 1.4 s at the median and 2.0 s at most, and it was there after a restart. |
| P1-UI-02 | Every management data read needs a reader session. Agent tokens and foreign Host or Origin values fail. | C3, G2 | Passed: TestManagementReads |
| P1-UI-03 | Hostile-looking labels render as plain text under the content security policy. | G7 | Passed: `quality.spec.ts` |
| P1-UI-04 | Newest-first history and polling show no gap or duplicate while events are added. | None, UI contract | Passed: TestManagementReads, `events.spec.ts` |
| **Step 5** | | | |
| P1-LIVE-01 | A live model produced the arguments and received the structured denial. | C1, C2 | **Open.** No model provider key was available. No fixture replaces it. |
| P1-LIVE-02 | The demo agent makes at most one call, stops on malformed output and counts connection failures. | C7, G6 | Passed with a synthetic provider: `cmd/demoagent` tests |
| P1-CI-01 | Dependencies and image sources are pinned and scanned. The demo runs from a clean checkout. | G8 | Passed on this computer: sources are pinned by digest or commit, and govulncheck, `pnpm audit`, Trivy and gitleaks found nothing. The demo ran from a clean clone on Windows and the lab job of the workflow from one on Linux. Open: the workflow has not run on GitHub yet |


Offline tests run on every change and cannot close P1. To close it, run `cmd/demoagent` once with a provider key, as the [README](../README.md) describes, and record the model, the time and the call ID here.

**Deliberately absent from P1.** No live target, management mutations, MCP, reviewer, detector, broker, distributed tracing backend or SIEM. Covers C1–C3, C5–C7, G1–G2 and G4–G8 at demo scope.

## P2 — A controlled read and revocation

**Built.** Pilot TLS and human OIDC, private management access, roles, agent creation and rotation, integration inventory, active policy preview and publication. `incident.get` against a controlled HTTPS ticket service with a read-only credential. Safe outcome events, a recovery sweep and a status page. OpenTelemetry was left out ([ADR 0008](adr/0008-mvp-contracts.md)).

**Demo.** Publish `p2` retaining the close denial and granting `triage-bot` a read. Read INC-1042, view the permit and completed result, disable the agent and verify the next request fails. Publish a rollback as a new revision.

| Check | Pass condition | Result |
|---|---|---|
| P2-READ-01 | The target sees exactly one read and only the designated credential. | Passed: TestControlledRead |
| P2-NET-01 | A mismatched route, address or redirect is never contacted. | Passed: TestMismatchedRoute, TestDestination, TestRedirectIsNotFollowed |
| P2-NET-02 | The agent network cannot reach the target, database, management or verifier listener. | Passed in the lab: `lab.ps1 isolation`. Open: a customer network |
| P2-ROLE-01 | Non-operators cannot change anything, stale changes fail and everything is recorded. | Passed: TestConfigurationChanges, TestIdentityEvidence |
| P2-REV-01 | A revocation that commits first wins, also under steady traffic, and undoing it revives nothing. | Passed: TestRevocationRace, TestRemovalDuringRequest, TestChangesUnderLoad |
| P2-ID-01 | Sign-in checks state, nonce, PKCE, issuer, audience and membership. Sessions end after 15 idle minutes. | Passed: TestProviderSignIn, TestIdleSession. Open: a real identity provider with MFA |
| P2-OUT-01 | Unexpected and oversized replies are withheld. An interrupted read is closed once and never sent again. | Passed: TestHostileTarget, TestTargetTimeout, TestInterruptedRead |
| P2-LIM-01 | A slow target, provider or client cannot use up the capacity of others. | Passed: TestHangingTarget, TestHangingProvider, TestHangingExchange, TestStalledBodies, TestSignInFlood, TestProbeFlood |
| P2-LOAD-01 | Ten minutes of mixed load stay within the [latency budget](ARCHITECTURE.md#capacity-and-failure-budgets). | Passed in the lab: 5,400 calls with 20% denials and no wrong result. Gateway work was 19.3 ms at p95, a denial 15.8 ms end to end ([numbers](ARCHITECTURE.md#measured-in-the-lab)). Open: a customer network |
| P2-BLD-01 | The contents of the image are listed and its origin can be proven. | SBOM in CI. Open: signed provenance |
| P2-BAK-01 | A backup can be restored. | Passed in the lab. A `pg_dump` of 9,859 events was restored into an empty database, served again 19 seconds after the loss and was verified. |

Covers G1–G3, G6–G9, C3–C7 and C9. Keep pilot traffic synthetic until the open items are done.

## P3 — One reviewed write

**Built.** `resolver-bot` with a distinct owner, reviewer and policy publisher, and a policy that requires approval for its close operation. Approval binding and consumption, conditional updates, idempotent target receipts, independent checkpoints and operator reconciliation. The controlled ticket service implements the required write contract.

**Demo.** Request a close, inspect the proposed change, approve it, then have the agent resubmit. Show the receipt and complete ledger. Repeat with a rejected action and with a lost target response.

| Check | Pass condition | Result |
|---|---|---|
| P3-REV-01 | One reviewed close reaches the target once and leaves a receipt and a complete ledger. | Passed: TestReviewedWrite, and in the lab through the console, both for an approved and for a rejected close |
| P3-REV-02 | One of several simultaneous resumes reaches the target, with no automatic resend. | Passed: TestConcurrentResume |
| P3-REV-03 | Owner, publisher, operator and stale votes are refused. A reviewer sees only calls that have a review. | Passed: TestVotes, TestReviewerEvidence |
| P3-REV-04 | Expiry, revocation, policy change and reviewer removal end a grant. Altered arguments are refused and leave the grant unchanged. | Passed: TestGrantLapses, TestReviewSweep, TestBindingCoversEverything |
| P3-REV-05 | Reviews cannot be flooded or duplicated. | Passed: TestReviewLimits, TestParallelRequests |
| P3-REV-06 | A target that changed since the review is not touched. | Passed: TestChangedTarget |
| P3-REV-07 | Neither serving database role can bypass a review. | Passed: TestReviewBypassInDatabase |
| P3-UNK-01 | A lost response becomes `unknown`, blocks the next write and is settled only by an operator with a receipt. | Passed: TestLostWrite, TestOutcomeUnderContention |
| P3-CHK-01 | Only the verifier can report. A changed, forged or cut ledger freezes dispatch, also for events confirmed earlier. | Passed: TestCheckpoints, TestVerifierListener, TestConfirmedHistory, TestLongLedger |
| P3-CHK-02 | A restored older backup is detected and cannot revive a used grant. | Passed: TestRestoredBackup. In the lab an older dump was reported as a mismatch and every dispatch was refused with `dispatch_frozen`. |
| P3-UX-01 | An analyst explains one action from the console in two minutes. | **Open.** Needs a person who does not know the system |

Covers C2, C8, C9 and G2–G6. Keep writes off for any integration missing a prerequisite.

## P4 — Authenticated MCP reads and MVP cutoff

**Built.** The [2026-07-28 MCP profile](ARCHITECTURE.md#mcp-profile-in-p4) on the agent listener. A pre-registered OAuth client is bound to a real agent and uses the same read contract, enforcement, transaction and evidence path.

**Demo.** An independent compatible client discovers the one eligible read tool and reads the same synthetic incident. Change its grant, then try the same read from a cached tool list. Find the new denial beside the earlier success.

| Check | Pass condition | Result |
|---|---|---|
| P4-MCP-01 | The official client finds the issuer, gets a token, lists the one tool and reads the incident. | Passed with Go SDK v1.9.1: TestOfficialClient, and in the lab |
| P4-MCP-02 | Bad origin, missing metadata, mismatched headers, unknown methods and unsupported versions get their documented answers without a dispatch. | Passed: TestProtocolConformance |
| P4-MCP-03 | Wrong audience, type, issuer, scope, client or age of a token is refused. | Passed: TestProtocolAuthentication, TestAccessToken |
| P4-MCP-04 | The same decisions and evidence as over REST. A write or a tool under review is refused. | Passed: TestProtocolDecisions |
| P4-MCP-05 | Every way to end a client's access takes effect on the next call. An issuer outage fails closed. | Passed: TestProtocolRevocation, TestProtocolOutage, TestProtocolIssuerDown |
| P4-MCP-06 | Another client and the pilot's authorization server work. | **Open.** Tell users to set the issuer in their client. Without it, the SDK can send its secret to the wrong origin |

All P1 to P3 tests ran again with P4 in place. Covers C3–C5, G3–G4. **MVP stops here.**

## M1 — Safe upgrades

**Built.** Four defects at commit `dafdd88` are fixed. Failing tests reproduced each defect on that commit first. [ADR 0009](adr/0009-verifier-and-gate.md) and [ADR 0010](adr/0010-upgrades.md) hold the decisions.

| Check | Pass condition | Result |
|---|---|---|
| M1-CAT-01 | Only a change to an integration's own tools affects it, and the console names it. Stored digests stay valid. | Passed: TestNewConnector, TestNewTool, TestChangedTool, TestDiscoveryAfterChange, TestReleasedToolSets |
| M1-RES-01 | Each tool names its resource. A plain denial raises no alarm and real tampering still does. | Passed: the tests in `cmd/aegis/resource_test.go` |
| M1-SCH-01 | A compatible older binary keeps serving after a migration. An incompatible one refuses every decision and change and says why. | Passed: TestAdditiveMigration, TestIncompatibleSchema, TestMigrationUnderLoad, TestMigrateDuringBackup |
| M1-UPG-01 | The real binary of `dafdd88` creates an installation, this release upgrades it, and the old binary serves it again. | Passed: TestPreviousRelease. In a separate lab an installation with 8,588 events was upgraded, rolled back to `dafdd88` and verified after each step. Since M4 the upgrade still works, and the way back is refused. |
| M1-CHK-01 | With a saved position the first report reads only newer events. The whole ledger is still checked and a mismatch still freezes dispatch. | Passed: TestFirstReport, TestOldTampering, TestLostMismatch, TestUnreadableRange, TestInterruptedCheck, TestCertificate |
| M1-BAK-01 | A backup restored under a running gateway is caught before anything is dispatched. | Passed: TestRestoreUnderGateway, TestGateHistory |

## M1.5 — Exact answers

**Built.** Each answer says what happened, also after a duplicate, a lost confirmation, a change of people or a stalled process. [ADR 0008](adr/0008-mvp-contracts.md) and [ADR 0011](adr/0011-sign-in-and-stalls.md) hold the decisions, and the [report](reports/M1.5.md) says which tests failed before the fix.

| Check | Pass condition | Result |
|---|---|---|
| M15-BAK-01 | The restore check does not depend on how long the restore takes, and bounds the calls that a dead connection may cost. | Passed: TestRestoreUnderGateway |
| M15-KEY-01 | Equal requests that arrive together all get the one stored call, with one review and no rejection event. Another key is still refused. | Passed: TestEqualRequests |
| M15-RSV-01 | A reservation whose confirmation is lost ends as `failed` with `dispatch_expired` and frees its resource, also after an outage. One that an equal request made and sent stays. | Passed: TestLostReservation, TestForgottenReservation |
| M15-REC-01 | After an operator records `no_effect`, a repeated write gets 502. `effect_confirmed` and a status request keep 200. | Passed: TestLostWrite |
| M15-SES-01 | A sign-in or sign-out that overlaps a change of identity, status or roles leaves no session that the change would have refused or ended, and ends without a deadlock. An account without access does not wait for the change. Signing out works on a schema that does not fit. | Passed: TestIdentityChangeDuringSignIn, TestStrangerDuringChange, TestIncompatibleSchema |
| M15-STL-01 | A process that stalls inside a transaction as `aegis_enforce`, `aegis_manage` or `aegis_owner` loses its locks after five seconds, and decisions recover. An export has no such limit. | Passed: TestStalledTransaction, TestSlowExport |
| M15-API-01 | Every answer in the integration tests matches its published contract, and every declared answer occurs except those that need a full server or a fault in the program. A renamed field, a wrong state or reason for a status, a malformed identifier or time and a missing `Retry-After` are noticed. | Passed: TestContracts, TestContractMismatch and the shared test helpers |
| M15-CUT-01 | A lost confirmation of a denial, a permitted read, a review request, a vote or a publication sends nothing, and the repeated request settles it. | Passed: TestInterruptedCommit |

## U1 — A console that people can work with

**Built. The owner rejected the visual design on 24 December 2026, so U2 replaced it and kept the behavior.** The console shows each person what needs them, and says whether a change happened. The backend got two read-only additions: `call_reason` on an approval and `GET /api/v1/calls`. [UI](UI.md) defines the pages and the [report](reports/U1.md) says which tests failed before the change.

| Check | Pass condition | Result |
|---|---|---|
| U1-OUT-01 | A call settled as `no_effect` says in words and in shape that it did not happen, in the feed, on its page and in the ended reviews. Green stands only for an effect that the target or a receipt confirmed. | Passed: `labels.test.ts`, `color.test.ts`, `calls.spec.ts`, `events.spec.ts`, `approvals.spec.ts` |
| U1-CAL-01 | The list of calls in one state now has pages and changes nothing. A developer gets only the calls of their own agents, a reviewer none, and nobody those of another tenant. | Passed: TestCallsByState, TestCallPagesWithEqualTimes, TestCallsOfAnotherTenant, TestContracts |
| U1-CNT-01 | Everyone who can open the queue sees the number of open reviews on every page and in the page title. No number means that none is open. The requests for it do not keep an unattended session alive. | Passed: `review-count.spec.ts`, `reviewCount.test.ts` |
| U1-MCK-01 | Every operation of the mock server under `/api/v1` answers as the management contract says. The sign-in at a provider is replaced by a sign-in without one. | Passed: `contract.test.ts` |
| U1-OVW-01 | The overview lists what needs a person, the most urgent first, with a link to where it is settled. It says that nothing needs a person only if every source answered. | Passed: `overview.spec.ts`, `attention.test.ts` |
| U1-REV-01 | On a phone the change, the target and the time left stay in view during a decision. Nothing is preselected and no row moves under a finger. | Passed: `approvals.spec.ts`, `steady.test.ts` |
| U1-STA-01 | Every page has an answer for loading, empty, partial, failed, stale, no connection and no access. axe finds nothing in any of them, in both themes, and no page scrolls sideways from 360 to 1920 pixels. | Passed: `quality.spec.ts` |
| U1-FOC-01 | An answer that changes the page never drops the keyboard and never reads the same failure out twice. | Passed: `focus.spec.ts`, also in Firefox and WebKit |
| U1-BRW-01 | The browser tests pass in Chromium, Firefox and WebKit. | Passed in Chromium. The complete runs in the other two are U2-BRW-01 |
| U1-USE-01 | A person who has never seen Aegis finds what needs them, and explains one call, in five minutes. | **Open.** It moved to U2, see U2-USE-01 |

## U2 — A console that looks like a product

**Built, and accepted by the owner on 25 December 2026.** U2 replaced the look of every page and kept the decisions, the states and the statements of U1. The owner chose the direction, "The crossing". The backend did not change. [UI](UI.md#design-system) describes the design system and the [report](reports/U2.md) has pictures, sizes and a script for a first visit.

| Check | Pass condition | Result |
|---|---|---|
| U2-SYS-01 | Only `tokens.css` holds a color, a type size or a radius. Green stands only for a confirmed effect. The line of a call is dashed only behind the wall, where no reliable answer came back. Health dashes its line only while its last answer is old. | Passed: `color.test.ts`, `layout.spec.ts`, `configuration.spec.ts` |
| U2-NOW-01 | An unknown effect shows on every page for everyone who can open calls. If Aegis stops answering, a number that is known stays, and none becomes `?`. A reviewer learns of the ones that somebody approved, also one who sees only the calls of their own agents. | Passed: `review-count.spec.ts`, `beside.spec.ts`, `approvals.spec.ts` |
| U2-CMP-01 | A call opens beside its list from 1000 by 480 pixels and keeps the filters, the updates and the place of the row. | Passed: `beside.spec.ts`, `events.spec.ts`. No test covers the exact border or new events beside an open call |
| U2-DEC-01 | On a screen of 1024 by 768 a person can decide without scrolling. On a phone the change, the time left and the decision stay in reach. A double-click confirms nothing. | Passed: `approvals.spec.ts`, `configuration.spec.ts` |
| U2-REC-01 | The form for an outcome leads to the receipt. Someone who found none cannot record anything. | Passed: `calls.spec.ts` |
| U2-GRA-01 | The comparison of two policies counts every change that grants more, also a deny that is gone. | Passed: `diff.test.ts`, `configuration.spec.ts` |
| U2-JMP-01 | `Ctrl K` leads to a page, an agent or a call, offers only what the person can open, and stores nothing. | Passed: `goto.spec.ts`. ESLint refuses the storage of the browser |
| U2-DAT-01 | The demo shows believable agents. The hostile names have personas of their own, and all their tests run. | Passed: `quality.spec.ts`, `approvals.spec.ts` |
| U2-BRW-01 | The browser tests pass in Chromium, Firefox and WebKit. | Passed: 640 in Chromium, 640 in Firefox and 638 in WebKit, where the two about forced colors are skipped |
| U2-REA-01 | The operator and the reviewer finish their work against the real server. | Passed in all three browsers for four changes: done, unknown and settled as happened, unknown and settled as not happened, and rejected. The script is not in the repository |
| U2-USE-01 | A person who has never seen Aegis finds what needs them, and explains one call, in five minutes. | **Open.** The script is in the report, and no such person has tried it |

## M2 — Connectors as real extension points

**Built.** A connector describes requests and judges answers, one shared package sends them, and the registry limits what an answer can prove. The ticket connector behaves as before. [ADR 0012](adr/0012-connectors.md) holds the decisions and the [report](reports/M2.md) says what was tested.

| Check | Pass condition | Result |
|---|---|---|
| M2-TIC-01 | The ticket connector sends the same requests and draws the same conclusions as before M2. Its tools, their sets and the stored digests are unchanged. | Passed: TestTicketExchange with a recording of 121 exchanges that the client before M2 made, TestReleasedToolSets |
| M2-EXT-01 | A connector needs its own folder and one line in the list. | Passed: the commit that adds `notes@1` holds only these. TestNotes, TestSecondConnector, TestImportMatrix |
| M2-SND-01 | One package contacts targets. A request goes out at most once, and one whose fate could not be told is refused. | Passed: TestDestination, TestNamedDestination, TestOldTLS, TestRequestRules, TestTargetWithHTTP2, TestRedirectIsNotFollowed, TestBrokenConnectionIsNotRetried, TestReplyBody |
| M2-JDG-01 | A careless connector cannot turn an answer into more than it proves, leave a call open, add a field to a result or mix the storage of two calls. The release refuses tools that no call could use. | Passed: TestJudge, TestCarelessConnector, TestReturnedStorageIsCopied, TestOneStepAtATime, TestCallAfterPanic, TestAnswerWithoutResult, TestNotesAnswers, TestCatalogRefusals |
| M2-ARG-01 | A decision covers the whole request. One with an argument that the approval binds differently, the reviewer sees differently or no event can hold is refused before a decision, with an event. | Passed: TestDecisionCoversTheRequest, TestRequestThatNoEventHolds, TestForgottenArgument, TestSummaryRefusesNestedAndLongValues, TestCatalogRefusals |
| M2-LAT-01 | A write that a target may have read is never recorded as failed, also if a broken answer comes before the body or before the whole request. A write that never left is not recorded as unknown. | Passed: TestBrokenAnswerBeforeTheBody, TestAnswerBeforeTheRequest, TestClosedAfterTheHandshake |
| M2-TGT-01 | An integration uses only a target of its own connector, also after a changed row. No error repeats a setting. | Passed: TestTargetConnector, TestAdminApply, TestConnectorTargetMismatch, TestNothingSent, TestShelves, TestSettingsStayOutOfErrors, TestIntegrationWithoutTarget, TestToolOfAnotherConnector |
| M2-IMP-01 | The import check covers a new connector folder without a change. It refuses every standard package, module and part of `net/http` that its lists do not name, another name for `net/http`, code that is not Go and an import from outside the list, also in code below `testdata`. | Passed: TestImportMatrix, TestCheckDetectsViolations |
| M2-MCP-01 | The MCP endpoint serves exactly one integration, says so at the start if it has nothing to offer, and the integrations page lists what it can offer. | Passed: TestMCPServesOneIntegration, TestDisabledIntegration, TestSecondConnectorMCP |
| M2-LOG-01 | Text that a target sends before it is asked does not reach the log. | Passed: TestStandardLoggerIsQuiet |
| M2-API-01 | Every tool of the release is in the agent contract, with its arguments and the names and types of its result fields. | Passed: TestPublishedTools |
| M2-ORD-01 | A lost answer, a crash, equal requests at the same time and a connector that changes during a review send a write at most once. | Passed: TestSecondConnectorLostAnswer, TestSecondConnectorSendsOnce, TestConnectorChangedDuringReview |
| M2-UPG-01 | The last commits before M1 and before M2 can be upgraded and serve the installation again, also after a second connector was used. A release without a connector keeps serving the others with the same configuration file. | Passed: TestPreviousRelease, TestReleaseBeforeConnectors, TestRollbackWithSecondConnector, TestOlderReleaseRefusesConnectorKey, TestTargetOfUnknownConnector, TestConnectorChangedDuringReview |

## M2.5 — Policies that express real rules

**Built.** A policy can name objects and argument values, groups of agents and limits. "This agent may read only these incidents, at most 20 an hour, and closing always needs review" works from the publication to the target. [ADR 0013](adr/0013-conditions-groups-limits.md) holds the decisions and the [report](reports/M2.5.md) says what was tested.

| Check | Pass condition | Result |
|---|---|---|
| M25-E2E-01 | The sentence above works end to end, over REST and MCP. | Passed: TestPolicyOfTheMilestone, TestDiscoveryWithConditions |
| M25-DOC-01 | A document is checked as a whole. A condition that does not fit the tool is refused. `policy/v1` keeps its bytes and digests, and the kinds of a released version never change. | Passed: TestDocumentVersionTwoIsChecked, TestCheckReportsEveryProblem, TestCompileRefusesWhatItCannotEvaluate, TestVersionOneKeepsItsBytes, TestKindsOfReleasedVersions |
| M25-ORD-01 | Deny stays over review over allow, and no match denies. Adding a denial never widens access, for random policies and requests. | Passed: TestDenyNeverWidens, TestConditionsDecide |
| M25-UNC-01 | A condition that cannot be evaluated never allows. | Passed: TestUnclearConditionsDeny, TestUnclearRuleIsNamed, TestConditionsDecide |
| M25-GRP-01 | A group stands for its members only. A changed membership is a new revision in the ledger. | Passed: TestGroupsNameTheirMembers, TestPolicyOfTheMilestone |
| M25-LIM-01 | A limit counts inside the admission. Parallel calls cannot pass it, replays and denied calls do not count, each agent has its own count, and a review counts once. | Passed: TestWhatALimitCounts, TestLimitUnderParallelCalls, TestLimitOnReviewedCalls, TestLimitsAreSeparate, TestLimitsAreCountedOnlyIfTheyMatter, TestLimitsCoverEveryCount |
| M25-CRA-01 | A crash and a lost confirmation neither lose a count nor count twice. | Passed: TestLimitAfterCrash, TestLimitAfterInterruptedCommit |
| M25-DIS-01 | Discovery never hides a tool that some request may use, and never promises less than a request gets. It is an upper bound. | Passed: TestDiscoveryWithConditions, TestOutlook, TestOutlookPromisesTheMost |
| M25-PRE-01 | The preview finds every request that is decided differently, or says that it cannot and counts the change as wider. | Passed: TestCompareIsExact, TestCompareExplainsTheDifference, TestCompareSaysWhatItLeavesOut, TestCompareGivesUpOnTheSafeSide, TestCompareStaysFast, TestCompareReadsEverySchema, TestAlikeCountsEveryValue, TestPreviewOfConditions |
| M25-DRY-01 | A dry run decides stored calls again, within bounds, and changes and sends nothing. | Passed: TestDryRun, TestDryRunIsBounded, TestDryRunSeesOneMoment, TestDryRunOfProtocolCall |
| M25-BND-01 | The largest document and a long history stay within the bounds. | Passed: TestLargestPolicy, TestLimitInALongHistory |
| M25-UPG-01 | The last commit before M2.5 can be upgraded. While a `policy/v2` document is active it sends nothing, answers 503 on `/readyz` and does not start. After a `policy/v1` document was published, online or offline, it serves the installation again. | Passed: TestReleaseBeforeConditions, TestRollbackWithConditions, TestWayBackFromUnknownPolicy, TestWayBackFromDamagedPolicy |
| M25-OFF-01 | Publishing a stored revision offline shows the difference first, changes nothing without the revision that it replaces, and names its publisher in the ledger. | Passed: TestStoredRevisionAgain, TestStoredRevisionIsNotForced, TestStoredRevisionLostCommit |
| M25-CON-01 | The console shows when a rule applies, sends a document as it was previewed, and claims nothing that depends on the request. Its mock refuses and compares policies as the server does. | Passed: `configuration.spec.ts`, `quality.spec.ts`, `rules.test.ts`, `diff.test.ts`, `text.test.ts`, `client.test.ts`, and `check.test.ts` with TestSharedPolicyProblems and TestSharedPolicyChanges |

## M2.7 — Installation and recovery

**Built.** A pilot starts empty, with TLS on every connection. A restored backup loses all authority before it can serve again, and the verifier accepts it only with a code that a person hands over. Every secret can be changed. [ADR 0014](adr/0014-recovery-and-keys.md) holds the decisions, [OPERATIONS.md](OPERATIONS.md) the steps, and the [report](reports/M2.7.md) says what was tested.

| Check | Pass condition | Result |
|---|---|---|
| M27-OPS-01 | An installation from nothing, a real dump, lost events, a restore and the way back to open dispatch work with only the documented steps. | Passed: TestOperations runs the named commands of OPERATIONS.md |
| M27-BOO-01 | The bootstrap of a pilot writes no person, agent, integration or name of the lab. The lab keeps working. | Passed: TestPilotBootstrap, TestPilotOfAnEarlierRelease, TestInitForPilot |
| M27-TLS-01 | The pilot example is valid, has TLS on both listeners and checks the certificate of the database. The health check trusts a given CA. | Passed: TestPilotExample, TestOperations, TestHealthcheck |
| M27-REC-01 | A recovery revives no agent, person, session, approval or used grant, and refuses a broken chain. The verifier moves only with the code of the right event. | Passed: TestRecovery, TestRecoveryIsRefused, TestRecoveryWithoutPosition |
| M27-CRA-01 | A lost confirmation of a recovery is told apart from one that did not happen, and it can be repeated. | Passed: TestRecoveryLostCommit |
| M27-KEY-01 | Old events verify with the old key and new ones with the new key. An old key signs nothing after its end. | Passed: TestRotateSigningKey, TestRetiredKey, TestRotateBindingKey |
| M27-REP-01 | A damaged event is put back only from a genuine copy that fits, and the repair is an event. | Passed: TestRepair |
| M27-LOG-01 | A write that becomes unknown and every opening and closing of dispatch leave one line. The guide names the messages to alert on, and they exist. | Passed: TestUnknownWriteLog, TestDispatchLog, TestAlertMessages |
| M27-DBP-01 | The gateway does not start on a database that a restore left without its owners, privileges or row security. | Passed: TestStartRefusesExposedDatabase |

## M3 — First real integration, read only

**Built.** An agent reads one GitHub issue of a repository that the operator listed. Every other repository is refused before a permit. [ADR 0015](adr/0015-github-issues.md) holds the decisions and the [report](reports/M3.md) says what was tested.

| Check | Pass condition | Result |
|---|---|---|
| M3-E2E-01 | One issue is read over REST and MCP with the same result, another repository is refused before any request leaves, and the ledger explains both. | Passed with a synthetic service: TestIssueOverBothProtocols |
| M3-REAL-01 | The same with the real service. | Open: TestRealIssue needs an issue and a read-only token of the owner |
| M3-SCP-01 | The operator lists repositories by name, without a wildcard. The list counts inside the decision, also for an approval that was given before. | Passed: TestListedRepositories, TestNames, TestApprovedIssueLeavesTheList |
| M3-NET-01 | A public target reaches only addresses on the internet and trusts only the name in the certificate. The rule for private targets is unchanged. | Passed: TestPublicTarget, TestPublicDestination, TestDestination |
| M3-TXT-01 | Text of an issue is off by default, bounded, marked as untrusted and never stored or logged. | Passed: TestText, TestIssueOverBothProtocols |
| M3-ANS-01 | A missing issue, a pull request, a moved issue, a rate limit and a refusal get their fixed reason codes. The largest possible answer is read. | Passed: TestAnswers, TestThrottled, TestReplyLimit |
| M3-WRN-01 | The preview warns about a rule that names a tool of another connector, and the console shows it. | Passed: TestIssueOverBothProtocols, `configuration.spec.ts` |
| M3-UPG-01 | The last commit before M3 serves the other integrations again. | Passed: TestRollbackBeforeGitHub |

## M4 — Reviews and agents that work in daily use

**Built.** A review is announced in a Telegram chat, has a configurable time, and leaves the agent its own time to use an approval. An agent renews its own token until an end that an operator set. [ADR 0016](adr/0016-review-time.md), [ADR 0017](adr/0017-notifications.md) and [ADR 0018](adr/0018-token-renewal.md) hold the decisions, and the [report](reports/M4.md) says what was tested.

| Check | Pass condition | Result |
|---|---|---|
| M4-NTF-01 | A review is announced, decided and used without anyone watching the console. The message has the agent, tool, resource, deadline and link, and no button. | Passed with a synthetic service: TestReviewIsAnnounced, TestMessage, TestHostileResource |
| M4-NTF-02 | The message is written with `approval.requested` in one transaction. A crash, two senders and a failed delivery lose none, and change no decision. | Passed: TestNoticeSharesTheTransaction, TestNoticeAfterCrash, TestSendersShareTheOutbox, TestFailedNoticeChangesNothing, TestNoticesKeepTenantsApart |
| M4-REAL-01 | A message arrives in a real chat. | Open: it needs a bot token and a chat of the owner. `aegis notify` sends it |
| M4-TIM-01 | Both times are configurable within hard bounds, which the database checks too. Open reviews keep their times. | Passed: TestReviewTimes, TestReviewTimesAreBounded, TestSweepSeesEveryReview |
| M4-REN-01 | An agent runs for three simulated days without an operator. | Passed: TestThreeDaysWithoutAnOperator |
| M4-REN-02 | A renewal never goes past the end that an operator set, keeps open reviews, survives a lost answer and equal requests at the same time. Disabling the agent ends everything at once. | Passed: TestRenewalNeedsAnOperator, TestRenewalKeepsReviews, TestStolenTokenDoesNotLiveOn, TestEndOfEveryRenewedToken, TestConcurrentRenewals, TestRenewalWithoutAConfirmation, TestDatabaseGuardsRenewal |
| M4-UPG-01 | The release before M4 serves the upgraded database, also with open reviews and renewed tokens. | Passed: TestRollbackBeforeReviewTimes, TestRollbackBeforeRenewal |

## M5 — Running for months

**Built.** The owner archives the oldest events, removes them, and the rest still verifies. The gateway warns before its space is used up. A practice restore runs beside the real database. The audit key can change since M2.7. [ADR 0019](adr/0019-retention.md) holds the decisions and the [report](reports/M5.md) says what was tested.

| Check | Pass condition | Result |
|---|---|---|
| M5-KEY-01 | A command changes the audit signing key, and old events verify with the old key, also after the event of the change was removed. | Passed: TestRotateSigningKey, TestRemovedKeyStaysRetired |
| M5-RET-01 | A sealed range is exported, checked and removed. The rest verifies alone and together with the archives, online and offline. | Passed: TestTrim, TestOperations |
| M5-RET-02 | Nothing is removed that is young, open, unconfirmed, in dispute or different from the archive. A command that only looks signs nothing. | Passed: TestTrimIsRefused, TestTrimAfterWrongClock, TestLookSignsNothing |
| M5-RET-03 | Deleted events without the signed event of the owner stay a mismatch, also with a false row in the database or a retired key. | Passed: TestDeletedStartIsNoRemoval, TestRetiredKeyAfterRemoval |
| M5-RET-04 | A removal during a full check, during decisions, with a lost answer and before a restore of an older backup loses no evidence and sends no old request again. | Passed: TestTrimDuringWholeCheck, TestTrimWhileAgentsWork, TestTrimLostCommit, TestRestoreFromBeforeRemoval, TestPositionBeforeRemoval |
| M5-UPG-01 | The release before M5 serves until the first removal and refuses to start after it. | Passed: TestRollbackBeforeRetention |
| M5-DSK-01 | The log and the console say when the database takes 80, 90, 95 and 100 percent of its space, and when it has enough again. | Passed: TestSpaceWarning, `attention.test.ts` |
| M5-DRL-01 | A backup is restored into a second database beside the running gateway and checked to the last signature. | Passed: TestOperations |
| M5-LOD-01 | A load test at 100 calls/s shows the first bottleneck. | Measured with TestLoad, which runs only with `AEGIS_LOAD`. All calls succeed up to 125 calls/s, and one in five is refused at 150. The first bottleneck is the row of `aegis.audit_heads`. See [the table](ARCHITECTURE.md#measured-above-the-design-load) |

## P5 — Optional integrations and signals

Deliver each increment independently. Keep disabled until a customer asks for it.

- **P5a, remote MCP.** Connect one approved read-only upstream with its own resource-bound identity. Demo a normal call and a changed tool definition. Pass if drift quarantines the route, credentials never cross audiences, discovery is bounded and no new handler can bypass policy.
- **P5b, detection.** Add one bounded content classifier and one sensitive-field rule on a fixture with visible text. Replay synthetic matched clean and flagged examples. Report false positives, safe task completion, signal coverage and added latency. Fail if any signal grants access, a required check silently fails, test content enters evidence or unknown output is presented as clean.
- **P5c, alerts and SIEM.** Derive alerts from committed events. Send safe envelopes to one controlled sink using a durable cursor. Stop and restart the sink. Pass if decisions continue, lag becomes visible, delivery resumes without gaps and duplicate event IDs are harmless.

Revisit C1, C3–C7, C9, G3 and G7–G9. A separate agent red-team product remains outside the roadmap.

## P6 — Evidence-driven scale

**Trigger.** Measured bottleneck or a customer isolation requirement. First demonstrate a repeatable 100 calls/s test with tuned pools and indexed reads. Then try a separated gateway only if needed. If identity is the driver, demonstrate attested credentials and revocation in the customer's existing environment.

**Pass when** kill tests preserve denial and receipt semantics, quotas hold across replicas, independent verification still detects rollback and no stale decision grants access. Before attempting 1,000 calls/s, rehearse the lane and cursor migration with replay and rollback on synthetic history. Require a published test report, renewed threat review and an ADR for each deployment split. Shared hosting, independent policy co-signing and dedicated analytics remain conditional. Do not promise throughput on unmeasured hardware.
