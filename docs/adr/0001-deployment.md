# ADR 0001 — One runtime with two entry points

Implemented · 2026-12-23 · proposed 2026-12-22

## Context

One developer must run a policy decision, an auditable outcome and a browser investigation locally. A remote control-plane lookup would place a second availability dependency on each call.

## Decision

Build both planes in Go. Use separate agent and operator listeners, routers, deadlines and database pools inside one executable. Embed static UI assets. PostgreSQL is the only other required runtime service. The gateway reads versioned state directly through narrow ports. No internal HTTP callback to management.

## Consequences

One build and shared transaction machinery simplify the first release. Listener separation limits accidental exposure but offers no protection against process takeover. A crash or memory leak can interrupt both planes. Separate services immediately would duplicate deployment and schema compatibility work.

## Revisit

Split only when resource contention, distinct credentials, fault containment or rollout cadence warrants it. Require authorization freshness and outage tests across the new boundary. See [capacity gates](../ARCHITECTURE.md#capacity-and-failure-budgets).
