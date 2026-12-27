# ADR 0014 — End all authority after a restore, and hand keys over in the ledger

Accepted · 2026-12-27 · with the approved milestone order · amends [ADR 0008](0008-mvp-contracts.md) item 7 and [ADR 0009](0009-verifier-and-gate.md)

## Context

A restored backup lacks the last events. The verifier then found a shorter ledger, froze dispatch and never moved its position back, so the only way out was a new installation. The copy also remembers authority that was withdrawn after it was made, and forgets which approvals and request keys were used. Nothing could change the signing key or the binding key, and one damaged event stopped an installation for good.

## Decision

1. **Recovery ends everything.** `aegis admin recover` checks the whole chain of the copy, then disables every agent and person, revokes OAuth clients and sessions, ends open reviews, switches every integration off, publishes a policy without rules and freezes dispatch. All of it is one transaction that starts with the signed event `ledger.recovered`. It does this on each run, and it does not try to judge which authority is still good. It refuses a broken chain.
2. **The verifier decides.** `ledger.recovered` names the position that the verifier had confirmed. The verifier moves to the restored ledger only if a person starts it once with the code of that event, the event names exactly the saved position, and an audit key of that time signed it. It keeps the old position in a file. Without the code the shorter ledger stays a mismatch. `admin unfreeze` needs a confirmation that is newer than the recovery. A restored report with a time ahead of the clock gets the time of the recovery, because nothing could be newer.
3. **Authority comes back by hand.** People and integrations from the file of `admin apply`, the policy and each agent in the console. A token from before the recovery never works again.
4. **Audit key.** `aegis admin rotate` appends the existing event `audit.key_rotated`, signed with the old key. The gateway learns old public keys and the last event of each from the file `audit_retired.pub`, and not from the database. An event is authentic only under the key of its place, so a stolen old key cannot add one later. Each key has one such place, so a key that was replaced never comes back. The number in the file comes from the event that the command wrote, or after a repeat from the stored event if the configured key signed it.
5. **Binding key.** The same command ends open reviews and records `binding.key_rotated`. A gateway with another key than the database decides nothing. Stored calls keep the old key ID, so a repeated old request is refused and never sent again.
6. **Repair.** `aegis admin repair` puts one event back from an export if its signature is valid and it fits between its neighbors. It keeps the damaged row in a file and appends `ledger.repaired`. It never signs an old event again.
7. **Exposed copy.** `serve` refuses a database whose tables or functions lost their owner, their privileges or their row security.
8. **Pilot bootstrap.** A pilot starts with the tenant, the key IDs, the ledger head and a policy without rules. The records of the lab exist in demo mode only.

## Consequences

A restore costs work: every agent gets a new token and the policy is published again. That is on purpose, because the alternative is to trust a copy about what was withdrawn after it.

If the backup is newer than the position of the verifier, nothing notices that the recovery was forgotten. The guide therefore demands it after every restore.

The three commands need the owner role and the signing key. Whoever holds both can already rewrite evidence. Only the saved position of the verifier limits that.

Verifiers from before this release see `ledger.recovered` as a mismatch with their position, and cannot accept it. Upgrade the verifier with the gateway.

There is no migration. The event kinds are new, and their schema is not.

## Rejected

- **Merge the lost events from an export.** Events alone do not restore the state that belongs to them.
- **Withdraw only what the lost events name.** An export may lack the last of them, too.
- **Let `--first` accept a restored ledger.** The flag stays in service files, and would then accept every restore.
- **Put old public keys into the database.** The database would vouch for its own events.

## Revisit

Reconsider item 1 if an installation has so many agents that a restore by hand takes longer than the outage it ends. See the [operations guide](../OPERATIONS.md).
