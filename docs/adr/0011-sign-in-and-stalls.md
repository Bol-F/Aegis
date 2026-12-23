# ADR 0011 — Order sign-ins with changes of people

Accepted · 2026-12-23 · with the approved M1.5 plan

## Context

A sign-in read the person first and inserted the session later. An offline change in between moved the identity to someone else, disabled the person or took the roles away, and ended only the sessions that it saw. The new session then stayed usable for the previous identity. A sign-in or a sign-out could also block an offline change of two people, and PostgreSQL ended one of the two.

## Decision

1. **Same lock.** A sign-in and a sign-out take the shared configuration lock first, like every decision. An offline change holds it exclusively, so one of them comes completely before the other.
2. **Check under the lock.** Issuer, subject, status and roles are read in the transaction that inserts the session. There is no earlier check that could go stale.

## Consequences

A sign-in that waited for a change answers as if it had started afterwards. A later change finds the session and ends it. A sign-in waits while a change runs, and a binary that no longer fits the database schema refuses it.

The row lock of the foreign key alone was rejected. It orders a sign-in with a change of the identity, but not with a change of status or roles, and it causes the deadlock described above.

## Revisit

Reconsider the shared lock if sign-ins ever delay a revocation measurably. See the [transaction rules](../ARCHITECTURE.md#transaction-rules).
