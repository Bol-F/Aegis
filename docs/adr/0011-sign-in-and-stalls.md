# ADR 0011 — Order sign-ins with changes of people, and end stalled transactions

Accepted · 2026-12-23 · with the approved M1.5 plan

## Context

A sign-in read the person first and inserted the session later. An offline change in between moved the identity to someone else, disabled the person or took the roles away, and ended only the sessions that it saw. The new session then stayed usable for the previous identity. A sign-in or a sign-out could also block an offline change of two people, and PostgreSQL ended one of the two.

A process that stops inside a transaction, for example on a suspended host, keeps its locks. Every decision needs the ledger head and the configuration lock. The time limits of the statements do not help, because the stalled session runs none.

## Decision

1. **Same lock.** A sign-in and a sign-out take the shared configuration lock first, like every decision. An offline change holds it exclusively, so one of them comes completely before the other.
2. **Check under the lock.** Issuer, subject, status and roles are read in the transaction that inserts the session. There is no earlier check that could go stale.
3. **Stall limit.** PostgreSQL ends a session that is idle inside a transaction for five seconds, through `idle_in_transaction_session_timeout`. Aegis sets it when it connects as `aegis_enforce`, `aegis_manage` or `aegis_owner`. The owner role is included, because `aegis admin` holds the exclusive configuration lock.

## Consequences

A sign-in that waited for a change answers as if it had started afterwards. A later change finds the session and ends it. A sign-in waits while a change runs, and a binary that no longer fits the database schema refuses it.

The row lock of the foreign key alone was rejected. It orders a sign-in with a change of the identity, but not with a change of status or roles, and it causes the deadlock described above.

Decisions fail closed for up to five seconds while another process stalls, and then recover. The stalled transaction is rolled back. If the limit meets a commit, the outcome is uncertain and is treated as [ADR 0008](0008-mvp-contracts.md) says.

The export role has no limit, because an export writes a file between its reads and blocks nobody. Other sessions that hold these locks, such as a console of a database administrator, are not covered. `transaction_timeout` was rejected because it also ends a commit that is only slow. `ALTER ROLE` was rejected because the script that creates the roles runs only for a new database. A configuration key was rejected because no installation needs another value yet.

## Revisit

Reconsider the shared lock if sign-ins ever delay a revocation measurably, and the limit if an administration command needs a longer pause. See the [transaction rules](../ARCHITECTURE.md#transaction-rules).
