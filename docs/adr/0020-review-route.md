# ADR 0020 — Bind a review to its routing references

Accepted · 2026-12-29 · amends [ADR 0008](0008-mvp-contracts.md)

## Context

A revision number cannot identify a destination if a privileged database edit changes a revision in place. Enforcement already reads the routing references when it opens and resumes a review.

## Decision

Include the connector, target reference and both credential reference names in the existing keyed approval digest under the domain `aegis.approval.v2`. Compare before reserving dispatch. A mismatch invalidates the review with the existing cause `binding_changed`. No secret values enter the binding or the ledger.

## Consequences

The schema, API, signed event formats and dispatch sequence stay unchanged. Old and new binaries reject each other's seals on resume. Drain reviews and stop old writers before upgrading or rolling back. Issue fresh requests for invalidated reviews. An old process can still consume old approvals until stopped.

This detects changes between request and use. The host mapping behind a reference, database state before the request, and the integrity of the review display still require trusted administration.

## Rejected

Accepting old seals as a fallback would leave the original gap open. Recomputing them from current rows would silently approve whatever is there now.

## Revisit

Revisit if host configuration can change without a new reference or if deployment requires grants to survive a mixed-version rollout.
