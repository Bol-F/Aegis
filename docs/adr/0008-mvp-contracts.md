# ADR 0008 — Settle the open P2 to P4 contracts

Accepted · 2026-12-23 · under the owner's approval to complete the MVP · item 3 amended with the approved M1.5 plan

## Context

The first design review found questions that P1 could ignore and later phases cannot. Some change policy authority or recovery, so they need a record before code depends on them.

## Decision

1. **Approval binding.** Bind an approval to the call, agent, owner, credential epoch, integration revision, catalog digest, tool, arguments and policy revision. Leave out the tenant-wide generation. An unrelated change, such as creating another agent, no longer cancels every review. Publishing any policy still does.
2. **Interrupted reads.** A read has no effect and no receipt. The sweep ends an interrupted read as `abandoned` with `call.abandoned`. Only a write can become `unknown` and need reconciliation. A read timeout is a definite `failed`.
3. **Late dispatch.** Check a monotonic deadline just before sending. If more than ten seconds passed since the reservation, send nothing and record `failed` with `dispatch_expired`. This keeps a stalled process from sending after an operator has reconciled the call. Do the same if the confirmation of a reservation is lost, because only a confirmed commit permits sending. End exactly that reservation, found by its call, its state and its dispatch time. An equal request may have reserved the call again and sent it, and that reservation stays. The transaction of a reviewed call is waited for first. That of an allowed read is invisible until it commits, so recovery looks for it for 30 seconds. Without a database, each recovery pass tries again, and none of them takes a remembered reservation for one that may have been sent.
4. **Review flooding.** Allow one open review per integration and resource, and at most five per agent. Refuse more with 409 `review_pending` or 429 `too_many_pending`.
5. **Review context.** An integration may have an operator-configured ticket link. The reviewer opens the ticket at its source. Aegis never shows ticket text as fact and never dispatches a read for a reviewer.
6. **MCP token revocation.** Access tokens may live at most one hour. Each workload binding has a "not before" time. Rotating or disabling the agent moves it forward, so tokens issued earlier stop working.
7. **Checkpoint gate.** When checkpoints are required, dispatch stays closed after each start until the independent verifier confirms the current ledger. This stops a restored backup from reviving old grants. Denials, sign-in and investigation keep working. An evidence freeze behaves the same way and does not fail `/readyz`. Amended by [ADR 0009](0009-verifier-and-gate.md).
8. **Verifier listener.** The evidence and checkpoint endpoints use a third listener that always requires a client certificate. The browser listener never asks for one.
9. **Target location.** The database stores only the names of a target and its credentials. The process configuration maps names to origins, networks and files. A database writer cannot redirect a credential.
10. **Offline administration.** `aegis admin` applies memberships, integration revisions and workload bindings from a file, and clears a freeze. It needs the owner role and the signing key. Each change is recorded with an offline operator as the actor.
11. **MCP adapter.** Write the small stateless server by hand so that it shares the strict decoder. Use the official Go SDK as the independent client in tests.
12. **Tracing.** OpenTelemetry stays optional and is left out of the MVP. The health page reports gateway time and target time separately from a bounded in-process window of recent samples.

## Consequences

A lost confirmation no longer blocks the resource of a write or needs an operator. The caller still gets 503 first, and the repeated request gets 502 `dispatch_expired`. Only the process that made the reservation knows that nothing was sent. In rare cases the sweep still closes the reservation by its age, as before: a write becomes `unknown` and needs an operator, and a read becomes `abandoned`. That happens if the process ends before it can withdraw the reservation, if it has no database for more than 30 seconds while another process of the same installation has one, or if the process or the commit itself stalls for that long. A process that cannot withdraw a reservation at once therefore writes the call ID and the dispatch time to its log. Whoever reconciles the call can look there. Judging by the call and its state alone was rejected, because it recorded a call as failed that an equal request had sent.

A verifier outage at restart keeps tools unavailable until it recovers. Operators must run it for any installation with checkpoints enabled. Hand-written protocol code must be retested against each MCP revision. Offline administration holds both the owner role and the signing key, so that person can rewrite evidence. External checkpoints limit how far back that goes unnoticed.

## Revisit

Reconsider the gate if restarts become frequent, and the hand-written adapter if a second MCP revision or streaming is needed. See the [call states](../ARCHITECTURE.md#call-states) and [threat model](../THREAT_MODEL.md).
