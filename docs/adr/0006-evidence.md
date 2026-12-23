# ADR 0006 — Preserve verifiable, minimized evidence

Implemented · 2026-12-23 · proposed 2026-12-22

## Context

A mutable row cannot tell an investigator what an earlier policy allowed. Storing full prompts, arguments and outputs would create an additional sensitive data repository.

## Decision

Record safe projections and immutable references, transactionally paired with state transitions. Serialize a chain of signed events per tenant. [ADR 0007](0007-evidence-signatures.md) sets the signature and replaces the HMAC first proposed here. Keep a verifier-controlled checkpoint outside the database and introduce periodic independent retention before connected writes. Maintain logical projections separately from the append-only history.

## Consequences

The design can detect offline database edits and rollback relative to an external head. It cannot establish the truth of events supplied by a compromised signer. A reviewer can reconstruct a decision without replaying an original prompt. Head serialization limits throughput and durable archive custody is an operational obligation.

## Revisit

For stronger separation move signing outside the application. For measured contention seal the existing chain and introduce checkpointed lanes with compatible export cursors. Never rewrite historical bytes. See the [verification procedure](../ARCHITECTURE.md#evidence-procedure).
