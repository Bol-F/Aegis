# ADR 0005 — Commit permission before calling a target

Implemented · 2026-12-23 · proposed 2026-12-22

## Context

An external ticket change and a PostgreSQL transaction cannot commit as one unit. An approval may race with a policy change, expiry or a second submitter.

## Decision

Fail closed until a decision and dispatch reservation commit. A vote never dispatches. Require explicit resubmission by the original agent, validate the exact current binding and atomically consume the grant with the permit. Send the call ID to a target that supports deduplication and optimistic concurrency. Commit the observed outcome separately.

## Consequences

A successful read or write pays for two commits. A stopped database blocks calls. A crash can strand a reservation even if nothing was sent. Mark uncertain effects unknown and block conflicting writes until receipt-based resolution. Do not use a queue that retries writes automatically.

## Revisit

Only add recovery dispatch when a specific target provides verifiable deduplication and authoritative no-effect receipts. Exercise all [failure windows](../ARCHITECTURE.md#outage-and-ambiguous-delivery) first.
