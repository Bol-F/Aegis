# ADR 0002 — Authorize a typed operation

Implemented · 2026-12-23 · proposed 2026-12-22

## Context

The same underlying tool can arrive through REST, a model's function wrapper or MCP. If each handler resolves names and authorizes independently, the weakest handler becomes a bypass.

## Decision

Normalize to one action containing a verified agent, tenant, registered integration, exact tool, immutable schema and typed arguments. Call one enforcement service. Connectors build new outbound requests from this object. Inbound MCP starts with a stateless [2026-07-28](https://modelcontextprotocol.io/docs/2026-07-28/learn/versioning) read subset. Outbound MCP gets a separate identity in P5.

## Consequences

A fixed catalog and closed fields make policy decisions and review reproducible. Generic HTTP tunneling, automatic tool enrollment, legacy MCP sessions and arbitrary tool compatibility are excluded. Every new operation needs reviewed validation, safe display fields and failure semantics.

## Revisit

Add a protocol adapter only after proving identical decisions and effects on shared fixtures. New operation shapes that cannot fit the existing contract need a versioned migration. See the [wire profile](../ARCHITECTURE.md#mcp-profile-in-p4).
