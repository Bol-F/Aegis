# Roadmap

Everything in the [changelog](../CHANGELOG.md) is built. This page lists what is still open and what is only proposed. Each proposal needs a decision before work on it starts.

## Not verified yet

- The OpenAI-backed `cmd/demoagent` run required for formal P1 closure, and an MCP client other than the official Go SDK. The [local Qwen run](AI_EVALUATION.md) separately demonstrated a real model receiving a denial.
- A message through the real Telegram, and an issue from the real GitHub
- An installation with TLS in a real network, with a real identity provider and a second factor
- The load in a customer's network
- Signed provenance for the container image. [CI](../.github/workflows/ci.yml) builds and scans the lab image and publishes its software bill of materials.
- A first visit by a person who has never seen Aegis, and a real screen reader

## Known limits

- One organization per installation, and every reviewer may decide every request that the separation rules allow. One approval is enough.
- Roles come from a file on the server and not from the groups of an identity provider.
- A decision holds the head of the ledger until it is on the disk. On the test computer 125 calls per second succeeded, and at 150 one in five was refused ([measurement](ARCHITECTURE.md#measured-above-the-design-load)).
- A limit counts requests and not effects. Conditions compare text exactly.
- Aegis marks text from a target as untrusted. It cannot make a model obey the mark.
- Aegis cannot see what a credential for a target may do. Give it the least rights yourself.
- Whoever holds the owner role of the database and the signing key can rewrite evidence. Only the saved position of the verifier limits that.
- An approval binds the routing references from the request. A trusted administrator must keep the host mapping behind each reference stable. A change before the request or a misleading display label is outside this check ([ADR 0020](adr/0020-review-route.md)).
- After a restore somebody has to run `aegis admin recover`. If the backup is newer than the verifier's position, nothing notices that it was forgotten.
- The API lists at most 100 open reviews and 50 ended ones.

## P5 — Optional integrations and signals (proposed)

Deliver each increment independently. Keep disabled until a customer asks for it.

- **P5a, remote MCP.** Connect one approved read-only upstream with its own resource-bound identity. Demo a normal call and a changed tool definition. Pass if drift quarantines the route, credentials never cross audiences, discovery is bounded and no new handler can bypass policy.
- **P5b, detection.** Add one bounded content classifier and one sensitive-field rule on a fixture with visible text. Replay synthetic matched clean and flagged examples. Report false positives, safe task completion, signal coverage and added latency. Fail if any signal grants access, a required check silently fails, test content enters evidence or unknown output is presented as clean.
- **P5c, alerts and SIEM.** Derive alerts from committed events. Send safe envelopes to one controlled sink using a durable cursor. Stop and restart the sink. Pass if decisions continue, lag becomes visible, delivery resumes without gaps and duplicate event IDs are harmless.

Revisit C1, C3–C7, C9, G3 and G7–G9. A separate agent red-team product remains outside the roadmap.

## P6 — Evidence-driven scale (proposed)

**Trigger.** Measured bottleneck or a customer isolation requirement. First demonstrate a repeatable 100 calls/s test with tuned pools and indexed reads. Then try a separated gateway only if needed. If identity is the driver, demonstrate attested credentials and revocation in the customer's existing environment.

**Pass when** kill tests preserve denial and receipt semantics, quotas hold across replicas, independent verification still detects rollback and no stale decision grants access. Before attempting 1,000 calls/s, rehearse the lane and cursor migration with replay and rollback on synthetic history. Require a published test report, renewed threat review and an ADR for each deployment split. Shared hosting, independent policy co-signing and dedicated analytics remain conditional. Do not promise throughput on unmeasured hardware.
