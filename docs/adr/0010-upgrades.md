# ADR 0010 — Upgrade and roll back without an outage

Accepted · 2026-12-23 · with the approved M1 plan

## Context

A release that added any tool switched off every existing integration until someone ran `admin apply`. The catalog had one digest over all tools, and each integration revision stored it. `serve` also needed the exact schema version, so a harmless migration stopped the running binary and made a rollback impossible.

## Decision

1. **Tool sets.** Give each connector numbered tool sets. A tool names the set that introduced it. The digest of a set keeps the old encoding, so the digests that installations and open approvals already hold stay valid. No data changes.
2. **Applied tools.** An integration keeps exactly the tools of the set that an operator applied. A new tool works only after `admin apply`. A changed or removed tool closes the integrations of that connector and no others.
3. **Visibility.** Name affected integrations in the management API, on the console and in a warning at the start. Keep `/readyz` at 200, because an orchestrator would otherwise stop the healthy ones too.
4. **Schema statement.** A migration says in its file which schema version a binary must know at least: `-- aegis:compatible-from N`. The default is its own number, so silence excludes older binaries. `schema_migrations.compatible_from` stores it.
5. **Where it counts.** Check the statement at the start, in readiness, in `migrate`, and after the configuration lock of every decision and change. A migration that raises the requirement takes that lock exclusively, so no permit of an excluded binary follows its commit.
6. **No numbered migration for the column.** The migrator adds it to its own table. The release before this one accepts only schema version 5, and a migration 6 would have made the first rollback impossible.

## Consequences

A released tool descriptor never changes. `TestReleasedToolSets` pins the digests.

After `admin apply` has stored the digest of a newer set, an older release does not know it and closes that integration. Rolling back then also needs `admin apply` with the older release. That writes a new integration revision and ends the reviews that were open.

Every admission reads the statement in the same round trip as the configuration lock. The first `migrate` of this release needs a short exclusive lock on the migration table. During a backup it gives up after three seconds and says why.

The release before this one ignores the statement and accepts only schema version 5. A rollback to it ends with migration 6, which came with M4.

Since M2.5 the active policy can also be too new for an older release. That needs no migration and has its own way back ([ADR 0013](0013-conditions-groups-limits.md)).

The alternative of one digest per connector without sets would still close the integration for every new tool. Failing `/readyz` was rejected for the reason above.

## Revisit

Reconsider the stored digest when a rollback across a new tool set must keep open reviews. See the [tool catalog](../ARCHITECTURE.md#tool-catalog) and [compatibility](../ARCHITECTURE.md#compatibility-and-migration).
