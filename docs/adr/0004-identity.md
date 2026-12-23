# ADR 0004 — Separate customers, agents and human operators

Implemented · 2026-12-23 · proposed 2026-12-22

## Context

The gateway can exercise credentials with more authority than an individual agent. Tenant and actor confusion would expose both data and the ability to act.

## Decision

Deploy one customer per installation. Scope every lookup, key and reference by tenant and enforce database row policies. Derive principal identity from a verified credential. Keep agent and browser authentication separate. Only the gateway may invoke an approved destination with its own least-privilege credential. No inbound credential forwarding.

## Consequences

Per-installation operations cost more as customer count grows. An application compromise still threatens the whole installation. An agent's identity proves which credential was used, without proving the user's intent. Deployment requires network controls and a target that rejects direct agent access.

## Revisit

Before pooling customers, review tenant routing, key custody, verifier trust, quotas, backup isolation and operator access. Require separate tests for every control named in [identity and isolation](../ARCHITECTURE.md#identities-isolation-and-secrets).
