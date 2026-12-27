# ADR 0009 — Report the newer events first, then check the whole ledger

Accepted · 2026-12-23 · with the approved M1 plan · amends item 7 of [ADR 0008](0008-mvp-contracts.md) · amended by [ADR 0014](0014-recovery-and-keys.md)

## Context

Dispatch stays closed after a start until the independent verifier reports. A restarted verifier read the whole ledger before its first report, so an outage grew with the age of the installation. The gate also looked only at the start of the gateway. A backup restored under a running gateway could reopen dispatch with old grants.

## Decision

1. **First report.** With a saved position and a valid certificate, the verifier reads the events since that position and reports. Then it reads the whole ledger in ranges between the reports. A mismatch freezes dispatch as before.
2. **Certificate.** The file `<head>.whole` says when the whole ledger was last confirmed, and names the saved position. It is valid for twice `--full-every`. It is removed on a mismatch, during a freeze, and on a range that cannot be read while the newer events can. A stopped job or an outage of Aegis leaves it alone. Without it the verifier reads everything before it reports.
3. **Freeze.** Newer valid events never clear a mismatch. Only a check of the whole ledger does.
4. **Gate.** Each decision reads the identity of the database: start time, database and event table. If it changes, the gate closes until a report that is newer than the change.
5. **Votes.** A vote from before the gate closed is not used after it reopens. The call ends as `invalidated` with the cause `unconfirmed`, and the agent asks again. A restored copy cannot tell whether such a vote was used after the backup.

## Consequences

**Old tampering is noticed later.** Before, a restarted verifier found it before dispatch opened. Now dispatch can be open while the check of the whole ledger runs. The time depends on the size of the ledger. Tampering after the saved position, a shorter ledger and another event at that position are still found before the first report. A changed payload under an unchanged signature at or before that position is found by the check of the whole ledger.

A restart of the gateway or of PostgreSQL ends approvals that were given and not used, and dispatch waits for the next report. Both apply only where checkpoints are required.

A backup that is newer than the saved position of the verifier agrees with it. A revocation made after such a backup is lost without a mismatch, as before. The operator repeats it after a restore.

The clocks of all database servers that may take over must be synchronized. The certificate needs the same protection as the saved position: whoever can change either can hide old tampering from the first report, but not from the check that follows.

The first start of this release has no certificate and reads everything once. Upgrade in this order: `migrate`, gateway, verifier.

A trusted checkpoint in the database was rejected, because the restored copy would vouch for itself.

## Revisit

Reconsider this if the check of the whole ledger takes longer than `--full-every`. See the [evidence procedure](../ARCHITECTURE.md#evidence-procedure) and [G5](../THREAT_MODEL.md).
