# ADR 0019 — Remove old events after they were archived, and keep the calls

Accepted · 2026-12-27 · with the approved milestone order · carries out item 5 of the [evidence procedure](../ARCHITECTURE.md#evidence-procedure) · amends [ADR 0006](0006-evidence.md) and [ADR 0009](0009-verifier-and-gate.md)

## Context

The ledger only grows. An event takes about 2 KB with its indexes, and a full disk stops every decision. But a ledger without its first events looks exactly like one that somebody shortened, and the verifier freezes dispatch for that.

## Decision

1. **Only the owner removes, offline and by hand.** `aegis admin trim` shows what may go, checks the archive, and removes exactly its events if a person repeats the number of the last one. A look signs nothing, so nobody can steal the signature of a removal that did not happen. No job deletes anything.
2. **The archive comes first.** It is an export that starts right after the last removal. The command checks each signature with the key of its place and compares every event with the stored one. An event that was changed after it was archived is evidence, so nothing is removed then.
3. **A signed event explains the new start.** `ledger.trimmed` names the last removed event, its tag and the SHA-256 of the archive. A ledger that starts later is whole only if one of its own signed events names exactly that start. A row in the database says the same for faster reads, and the verifier does not believe it. If the ledger starts after the saved position, the key of that position must have signed its first event. A retired key could otherwise replace everything.
4. **What stays.** The events of the last 90 days, at least of 30. Everything from the first event of a call whose outcome is still open. Everything that the verifier has not confirmed, where checkpoints are required. While dispatch is frozen nothing is removed, because the oldest events may be the evidence.
5. **Calls stay.** The record of a call proves that its retry key was used. Without it a repeated request from last year would be sent again. The same goes for its review. The console shows such a call as partly verified, and never as verified. That holds only if its first event is really gone and the call is closed. Any other call must have all its events.
6. **Agents work meanwhile.** Decisions stop only for the last step. One removal takes at most 500,000 events.
7. **Older releases.** They serve until the first removal. The removal itself raises the version that the tables need, so an older gateway then refuses to start instead of calling the ledger damaged.
8. **Space.** `database.space_gb` says what the database may take. The gateway compares its size every ten minutes, logs at 80, 90, 95 and 100 percent and shows it in the console. Without the setting it shows the size only.

## Consequences

The archive is the only proof of the removed events. Whoever loses it, or the public key of its time, cannot prove them any more. The database keeps neither.

Someone with the owner role and the signing key can remove events that nobody archived. That is not new: with both they can already write a false ledger. The saved position of the verifier limits it, and the event shows the digest of an archive that must exist.

The record of a call carries no signature. After a removal, someone who can write to the database can therefore change an old closed call or invent one with an old time, and the console shows it as partly verified instead of false. Only the archive then tells what was signed.

A saved position from before the removal is refused with a message, and does not freeze dispatch. If the audit key changed in between as well, it does freeze dispatch, because nothing distinguishes that from a stolen old key. The newest copy of the position works.

Where checkpoints are not required, the removal does not ask what a verifier confirmed. One that runs anyway can then hold a position that is gone, and must start again with `--first`.

A new verifier that starts with `--first` has no position and trusts every key that it is given. So after a change of the key, give it an old public key only if the ledger still has events of it.

A backup from before a removal still holds the events. After its recovery the same archive removes them again.

PostgreSQL uses the freed space for new rows and does not give it back to the disk. The file gets smaller only with `VACUUM FULL`, which stops every decision while it runs. So the warning stays after a removal, although new events have room again.

A call takes about 900 bytes and stays forever. At 1,000 calls a day that is about 330 MB a year.

## Rejected

- **Remove the calls too, with a list of used keys.** The list would have to be right in the path of every decision, and saves half of the smaller part.
- **Partitions for each month.** Faster to drop, but the tables would change for every installation, and a call can reach over two months.
- **Let the verifier believe the row in the database.** Whoever deletes events can also write that row.
- **Watch the free space of the disk.** The database can run on another machine, and PostgreSQL does not tell its free space without another extension.

## Revisit

If the calls alone fill the disk, or an installation needs more than a few removals a month.
