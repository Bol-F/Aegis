# Operating Aegis

How to install, back up, restore, upgrade and repair a pilot, and how to change each secret. `TestOperations` in `cmd/aegis` runs the commands of this file as they are written here, except those marked "not tested".

## What runs where

| Machine | Runs | Holds |
|---|---|---|
| Gateway | `aegis serve` and PostgreSQL in a container | `/etc/aegis`: configuration, secrets and certificates |
| Verifier, a second machine | `aegis checkpoint` | `/etc/aegis-verifier`: its certificate and the public audit key. `/var/lib/aegis-verifier/head.json`: the position that it confirmed last |
| Backup, a third place | nothing | database dumps, exports, and separately the secrets |

The verifier proves something only while whoever controls the gateway cannot change its files. Never restore `head.json` together with the database.

The commands run in a checkout of the release that is installed. `aegis` is the binary of the same release. It needs no other file:

```sh build
docker build -f deploy/Dockerfile -t aegis:local .
docker create --name aegis-copy aegis:local
docker cp aegis-copy:/aegis /usr/local/bin/aegis
docker rm aegis-copy
```

(Not tested here. The pipeline builds the image.)

## Install

**1. Make the secrets.** They are random. The command never replaces a file.

```sh secrets
aegis init --pilot --out /etc/aegis/secrets
```

Add the secrets that others gave you to `/etc/aegis/secrets`, one value for each file: `oidc_client.secret` from the identity provider, `tickets_read.token` and `tickets_write.token` from the target.

**2. Issue the certificates** with your own certificate authority and put them into `/etc/aegis/tls`. Use ECDSA or RSA keys. With an Ed25519 certificate the login to the database fails.

| Files | Names in the certificate | Use |
|---|---|---|
| `ca.crt` | | the authority of all the others |
| `database.crt`, `database.key` | DNS `localhost` | server |
| `gateway.crt`, `gateway.key` | DNS `aegis.example.com`, your name for the gateway | server |
| `verifier.crt`, `verifier.key`, on the verifier only | common name `aegis-verifier` | client |

The names must be in the subject alternative names. Aegis ignores the common name of a server.

**3. Write the configuration.** Copy [`deploy/config/pilot.json`](../deploy/config/pilot.json) to `/etc/aegis/aegis.json` and change:

- `tenant_id`, a new random UUID. It can never change later. Aegis refuses the zeros in the example.
- `tenant_slug`, the short name of your organization
- every `example.com` name, and `networks`, the only addresses that Aegis may dial for the target

- `space_gb`, what the database may take on its disk. Leave room for the write-ahead log and a second copy during a restore. The gateway warns at 80 percent.

Copy [`deploy/config/pilot-records.json`](../deploy/config/pilot-records.json) to `/etc/aegis/records.json` and enter the first people and the integration. `subject` is the `sub` value that your identity provider sends for the person. Nobody can be operator and reviewer at the same time.

**4. Start the database.** It accepts only TLS connections and only from this machine. `AEGIS_DIR` names another directory than `/etc/aegis`.

```sh database
docker compose -f deploy/compose.pilot.yaml up --detach --wait
```

**5. Create the tables, the tenant and the first people.** Only `admin apply` can add people, so keep the file and change it with care.

```sh create
aegis migrate --config /etc/aegis/aegis.json
aegis seed --config /etc/aegis/aegis.json
aegis admin apply --config /etc/aegis/aegis.json --file /etc/aegis/records.json
```

**6. Start the gateway** under your service manager with this command. Let it restart the process after a failure.

```sh serve
aegis serve --config /etc/aegis/aegis.json
```

The probe is ready when the database, the keys and the policy fit:

```sh ready
aegis healthcheck --url https://127.0.0.1:8444/readyz --host aegis.example.com:8444 --ca /etc/aegis/tls/ca.crt
```

**7. Start the verifier.** Copy `ca.crt` and `/etc/aegis/secrets/audit_verify.pub` to `/etc/aegis-verifier` on the second machine. The first run has nothing to compare with, so it needs `--first`. Use that only once.

```sh verifier-first
aegis checkpoint --url https://aegis.example.com:8445 --ca /etc/aegis-verifier/ca.crt --cert /etc/aegis-verifier/verifier.crt --cert-key /etc/aegis-verifier/verifier.key --key /etc/aegis-verifier/audit_verify.pub --head /var/lib/aegis-verifier/head.json --first
```

Then run it under the service manager of that machine. It prints one JSON line for each check:

```sh verifier
aegis checkpoint --url https://aegis.example.com:8445 --ca /etc/aegis-verifier/ca.crt --cert /etc/aegis-verifier/verifier.crt --cert-key /etc/aegis-verifier/verifier.key --key /etc/aegis-verifier/audit_verify.pub --head /var/lib/aegis-verifier/head.json --every 1m
```

After each start of the gateway or the database, dispatch stays closed until the next verified check.

**8. Open the console** at `https://aegis.example.com:8444`. The operator registers the first agent and publishes the first policy. The active policy has no rule until then, so every call is denied.

## Read GitHub issues

This is optional. An agent can then read single issues of the repositories that you list. Aegis never writes to GitHub.

**1. Create the credential.** Make a [fine-grained personal access token](https://github.com/settings/personal-access-tokens) with an account that can read the repositories. Choose "Only select repositories", the repository permission "Issues: Read-only", no other permission and an end date. Save it as `/etc/aegis/secrets/github_read.token`.

**2. Add the target** to `targets` in `/etc/aegis/aegis.json`:

```json github-target
{
  "github": {
    "connector": "github@1",
    "settings": { "repositories": ["example/app"], "text": false },
    "origin": "https://api.github.com",
    "public": true,
    "ticket_url": "https://github.com/{resource}",
    "credentials": { "reader": "github_read.token" }
  }
}
```

An agent can read no other repository. With `"text": true` the answers also hold the title and the start of the body. Anyone who can open an issue can write there, so read [what that means](THREAT_MODEL.md#c1--instructions-hidden-in-evidence--high) first. `public` allows every address on the internet. The gateway trusts the certificate authorities of the machine, unless `root_ca` names a file. `ticket_url` gives a reviewer a link to the issue.

**3. Add the integration** to `integrations` in `/etc/aegis/records.json`:

```json github-integration
{
  "slug": "github",
  "connector": "github@1",
  "target_ref": "github",
  "target_label": "GitHub",
  "read_credential": "reader"
}
```

Run `aegis admin apply` as in step 5 of the installation and restart the gateway. Then allow `issue.get` in a policy. GitHub takes 5,000 requests an hour for one token, so give each agent a limit there.

| The agent gets | Meaning |
|---|---|
| `resource_not_listed` | The repository is not in `repositories` |
| `target_not_found` | No such issue, a pull request, a moved issue, or a repository that the token may not read |
| `target_rejected` | The token has expired, was revoked or lacks the permission |
| `target_unavailable` | GitHub is down, or the token has no requests left. Try again later |

The end of the token stops the calls without a warning, so note its date.

## Tell reviewers in Telegram

This is optional. Aegis then writes one message to one chat for each new review: the agent, the tool, the resource, the time left and a link to the console. Everybody in the chat can read that, and so can Telegram. Nobody can approve there.

**1. Create the bot.** Ask [@BotFather](https://t.me/BotFather) for a new bot and save its token as `/etc/aegis/secrets/telegram_bot.token`. Add the bot to the chat of the reviewers. The ID of a group is a negative number.

**2. Add this** to `/etc/aegis/aegis.json`. `console_url` must be one of the `origins` of `management_listener`:

```json notifications
{
  "notifications": {
    "console_url": "https://aegis.example.com:8444",
    "telegram": { "chat_id": "-1001234567890", "token_file": "telegram_bot.token" }
  }
}
```

**3. Try it,** then restart the gateway:

```sh notify
aegis notify --config /etc/aegis/aegis.json
```

(Not tested with Telegram itself. `TestNotifyCommand` runs it against a synthetic service.)

If a message does not arrive, the review stays open and is decided in the console as before. The log says so, see [Alerts](#alerts).

`reviews` in the same file sets how many `minutes` a review lasts, up to 480, and how many `use_minutes` the agent then has, up to 60. The example has 30 and 10. Without `reviews` both are 5.

## Tokens of agents

A token of an agent lives for 24 hours at most. When an operator registers an agent or rotates its credential in the console, "Days the agent may renew it" sets for how long the agent may replace its token itself. With 0 an operator has to do it every day.

The agent sends `POST /v1/token` with its present token and no body, best when half of the time is over. It stores the new token first and then uses it. If no answer came, it repeats the request with the old token, which works for five more minutes.

Look at the agent when it reports 401 although its days are not over, or when the ledger shows more `agent.renewed` events than it made. Someone else may have its token. Rotate the credential, which ends every token at once. Disabling the agent ends its chain too, and enabling it does not bring that back. So rotate the credential of a disabled agent first and then enable it.

## Back up

A dump holds everything up to its start. An export holds the signed events only. Take the dump as often as you can bear to lose approvals and settings, and the export more often.

```sh backup
docker compose -f deploy/compose.pilot.yaml exec -T db pg_dump -U postgres --format=custom aegis > /var/backups/aegis/aegis.dump
aegis export --config /etc/aegis/aegis.json --out /var/backups/aegis/events.jsonl
```

- `export` never replaces a file, so use a new name each time.
- Windows PowerShell 5.1 damages binary data behind `>`. Use another shell for the dump.
- Encrypt both files and copy them to another machine. A dump contains no key and no password in the clear, but it contains names and decisions.
- Keep a copy of `/etc/aegis` apart from the dumps. A dump without the signing key and the binding key of its time cannot be used.
- Never use `--no-owner`, `--no-privileges`, `--data-only` or `--schema`. Aegis refuses to serve a database without its owners and privileges.

### Practice the restore

A dump that was never restored is only a hope. Do this every month, while Aegis runs. It needs the space of a second database. Copy `/etc/aegis/aegis.json` to `/etc/aegis/drill.json` once and change the `name` of the database to `aegis_drill`. Copy the newest `head.json` from the verifier to `/var/backups/aegis/head.json`. Then load the dump beside the real database and check the copy:

```sh drill
docker compose -f deploy/compose.pilot.yaml exec -T db createdb -U postgres --template template0 --owner aegis_owner aegis_drill
docker compose -f deploy/compose.pilot.yaml exec -T db pg_restore -U postgres --dbname aegis_drill --single-transaction --exit-on-error < /var/backups/aegis/aegis.dump
aegis admin recover --config /etc/aegis/drill.json --head /var/backups/aegis/head.json
```

The third command checks every signature of the copy, says whether later events are lost and what a restore would withdraw, and changes nothing. Never give it `--confirm` here. If it fails, find out why before you go on. Then remove the copy:

```sh drill-end
docker compose -f deploy/compose.pilot.yaml exec -T db dropdb -U postgres aegis_drill
```

 Once a year, do the whole restore on another machine, with the copy of `/etc/aegis`.

## Restore

A restored database remembers agents, approvals and tokens that were withdrawn after the backup, and it does not remember calls that were made after it. So `aegis admin recover` ends all authority in the copy, and dispatch stays closed until the verifier accepts the copy.

**Run `admin recover` after every restore.** If the backup is newer than the last confirmed position, nothing else can notice that you forgot it.

**1. Stop every gateway and the verifier.** Keep the damaged data. If the server still runs, this keeps it as another database, prints its name and makes an empty `aegis`:

```sh set-aside
docker compose -f deploy/compose.pilot.yaml exec -T db psql -U postgres --no-psqlrc -v ON_ERROR_STOP=1 -f /pilot/set-aside.sql
```

If the server or its volume is lost, start an empty one with step 4 of the installation instead. Do not run `migrate` or `seed`.

If a backup turns out to be unusable in step 2 or 3, repeat steps 1 and 2 with another one. Each copy that you set aside needs its space on the disk. Delete none before the investigation is over.

**2. Load the dump.** Use the release that made it. Upgrade later.

```sh restore
docker compose -f deploy/compose.pilot.yaml exec -T db pg_restore -U postgres --dbname aegis --single-transaction --exit-on-error < /var/backups/aegis/aegis.dump
docker compose -f deploy/compose.pilot.yaml exec -T db psql -U postgres --no-psqlrc -v ON_ERROR_STOP=1 -d aegis -c ANALYZE
```

**3. Look at the copy.** Copy `head.json` from the verifier to `/var/backups/aegis/head.json`. This command changes nothing. It checks the whole chain, and says what the copy lacks and what would be withdrawn:

```sh recover-show
aegis admin recover --config /etc/aegis/aegis.json --head /var/backups/aegis/head.json
```

It refuses a broken chain. Then go back to step 1 with another backup. If the saved position is lost as well, use `--without-head`. Nobody can then tell how many events are missing.

**4. End all authority in the copy.** Replace `EVENT` with the number that the last command printed:

```sh recover
aegis admin recover --config /etc/aegis/aegis.json --head /var/backups/aegis/head.json --confirm EVENT
```

Every agent and every person is disabled, OAuth clients and sessions are revoked, open reviews end, integrations are switched off and the active policy has no rule. It prints a code for step 6.

**5. Bring back people and integrations, and start the gateway.** First remove everyone from `records.json` who has left since the backup. The file decides, not the copy.

```sh reapply
aegis admin apply --config /etc/aegis/aegis.json --file /etc/aegis/records.json
```

**6. Let the verifier accept the copy once.** Replace `CODE`. The old position is kept in a file beside `head.json`.

```sh accept
aegis checkpoint --url https://aegis.example.com:8445 --ca /etc/aegis-verifier/ca.crt --cert /etc/aegis-verifier/verifier.crt --cert-key /etc/aegis-verifier/verifier.key --key /etc/aegis-verifier/audit_verify.pub --head /var/lib/aegis-verifier/head.json --accept-recovery CODE
```

After `--without-head`, use the command with `--first` from the installation instead. Then start the verifier again as before.

**7. Find what the copy does not know, before anything can be sent again.** Compare the target with the newest export. A write that was made after the backup is in the export and at the target, but not in the restored ledger. The key of a repeated request is forgotten too: the same request would ask for a new review and could then be sent a second time. So tell the owners of the agents not to repeat old requests, and tell the reviewers which changes were already made.

**8. Open dispatch.**

```sh unfreeze
aegis admin unfreeze --config /etc/aegis/aegis.json
```

**9. Give access back in the console.** Publish the policy again. For each agent that should still exist: enable it **and** rotate its token, because the copy can hold a token that was withdrawn. Agents that you do not touch stay disabled.

If you changed the audit key or the binding key after the backup: put the old key files back, take the line of that key out of `audit_retired.pub`, and repeat each change to the **same** new key with `admin rotate`. Put the new files in place, add the newly printed line, and then go on with step 3.

## Upgrade

**Crossing the approval v2 boundary in either direction.** Pause new requests and let pending and approved reviews finish or expire. Stop all gateways before switching versions. The other version cannot use outstanding grants. On resume a mismatched seal returns `409 approval_invalidated` and records `binding_changed`. Check the call status before requesting a fresh review with a new key. Never resubmit a write whose effect is unknown. No database migration or key rotation is required for [this change](adr/0020-review-route.md).

**1.** Read the release notes and back up. **2.** Stop every gateway. **3.** Install the new binary, on the machine of the verifier too, and restart the verifier. **4.** Run:

```sh upgrade
aegis migrate --config /etc/aegis/aegis.json
```

**5.** Start the gateway and check that it is ready. The log names an integration that needs `admin apply`.

`migrate` stops after three seconds if a backup is still reading. Run it again later.

## Roll back

Start the old binary. It works as long as each newer migration says that this version can still use the tables. If not, the binary does not start and names the version. Then only a restore from before the upgrade helps, with all its steps.

An older release does not know newer rules, and does not start while the active policy holds one. Before you go back, publish a policy that the old release knows. `aegis admin publish` shows and activates an earlier revision without the console.

A release from before M2.7 does not know the file `audit_retired.pub`. It then shows events from before a key change as not verified in the console. The ledger itself is not touched. A release from before M3 does not start with a target that has `public`. Take such a target out of the configuration first. The other integrations keep working.

The first release, from before M1, accepts only schema version 5. After the upgrade to M4 or later there is no way back to it.

A release from before M5 does not start with `space_gb`. After the first removal of old events it does not start at all, and there is no way back.

A release from before M4 does not start with `reviews` or `notifications` in the configuration. Remove both first. Open reviews keep the times that they have. Its own reviews last five minutes and are never announced, not even after the next upgrade. Tokens that an agent renewed keep working until they end, and nobody can renew them there.

## Change a secret

Aegis reads each file once, at its start. After every change below restart what uses the file. A restart of the gateway closes dispatch until the next check, and approvals that nobody used yet end.

| Secret | Steps |
|---|---|
| Token of an agent | In the console: rotate the agent. The old token ends at once |
| Passwords of the database | "Database passwords" below |
| `audit_signing.key` | "Audit signing key" below |
| `action_binding.key` | "Action binding key" below |
| `oidc_client.secret` | Add a second secret at the identity provider, replace the file, restart the gateway, sign in once, delete the old one |
| `tickets_read.token`, `tickets_write.token` | Create the new credential at the target, replace the file, restart the gateway, make one call, delete the old one |
| `telegram_bot.token` | Ask @BotFather to revoke the token, which ends the old one at once. Replace the file, run `aegis notify`, restart the gateway |
| `github_read.token` | Create a new token with the same repositories, replace the file, restart the gateway, read one issue, revoke the old one |
| Certificates of the gateway and the database | Replace both files, restart the gateway or the database |
| Certificate of the verifier | Replace both files with the same common name, restart the verifier. There is no revocation list. To lock out a stolen one, change the name and `client_name` |
| Certificate authority | Put the old and the new one into every `ca.crt`, restart. Replace the certificates, restart. Remove the old one, restart |

Aegis does not watch the end date of a certificate.

New random values for the first three rows come from a new set:

```sh new-secrets
mkdir /etc/aegis/new && aegis init --pilot --out /etc/aegis/new
```

If the directory exists, an earlier change left it there. Find out whether its keys are in use before you delete it. One set is enough for all three. Delete `/etc/aegis/new` when the last change is done.

A new key does not replace the old one for older backups. So first keep the present keys. Replace `DATE`:

```sh keep-keys
mkdir /etc/aegis/old-DATE && cp /etc/aegis/secrets/audit_signing.key /etc/aegis/secrets/audit_verify.pub /etc/aegis/secrets/action_binding.key /etc/aegis/old-DATE
```

Move that directory to the place where you keep the copy of `/etc/aegis`, apart from the backups. Keep it as long as you keep a backup from before the change.

### Database passwords

Stop every gateway. This changes all five passwords:

```sh passwords
cp /etc/aegis/new/postgres_admin_password /etc/aegis/new/db_owner_password /etc/aegis/new/db_enforce_password /etc/aegis/new/db_manage_password /etc/aegis/new/db_export_password /etc/aegis/secrets
docker compose -f deploy/compose.pilot.yaml up --detach --wait --force-recreate
docker compose -f deploy/compose.pilot.yaml exec -T db sh /pilot/passwords.sh
```

Start the gateway.

### Audit signing key

1. Copy `/etc/aegis/new/audit_verify.pub` to the verifier as `/etc/aegis-verifier/audit_verify_2.pub`, add a second `--key` with it to the command there and restart it. A verifier without the new key can confirm nothing after the change, and one without the old key freezes dispatch.
2. Back up. Keep the old keys as described above. Stop every gateway.
3. Hand the ledger over. The old key signs that:

```sh rotate-signing
aegis admin rotate --config /etc/aegis/aegis.json --signing-key /etc/aegis/new/audit_signing.key
```

4. Add the line that it prints to `/etc/aegis/secrets/audit_retired.pub`. It stays there forever. If you lost the output, run the same command again before the next step. Later you can still write the line yourself: it holds the old public key and the number of the event `audit.key_rotated`.
5. Only if step 3 said "the audit key is now", or "is … already", put the new files in place and start the gateway:

```sh replace-signing
cp /etc/aegis/new/audit_signing.key /etc/aegis/new/audit_verify.pub /etc/aegis/secrets
```

6. Wait until the verifier confirms an event after the change. The number is at the end of the line from step 3, and `seq` of `last` in the output of the verifier must be greater.

Keep every old public key forever. A signing key that was replaced never comes back: to undo a change, change to a third key.

### Action binding key

It protects the link between an approval and the exact action. Keep the old keys as described above and stop every gateway. Open reviews end:

```sh rotate-binding
aegis admin rotate --config /etc/aegis/aegis.json --binding-key /etc/aegis/new/action_binding.key
```

Only if it said "the action binding key is now", or "is … already", put the new file in place:

```sh replace-binding
cp /etc/aegis/new/action_binding.key /etc/aegis/secrets
```

Start the gateway. If an agent repeats a request from before the change, the answer is 409 `idempotency_mismatch`. The agent must then ask for the state of its call and must not send the action under a new key. Best wait 24 hours without writes before the change.

## Repair one damaged event

The verifier prints `mismatch` with the number in `bad_seq`, and dispatch freezes. First find out why. A disk fault damages many rows and calls for a restore. Somebody who can change rows calls for an investigation: keep a copy of the volume and change nothing.

If only this one event is damaged and an earlier export holds it, replace `EVENT`:

```sh repair
aegis admin repair --config /etc/aegis/aegis.json --seq EVENT --from /var/backups/aegis/events.jsonl --keep /var/backups/aegis/damaged-event.json
```

It puts back only an event with a valid signature that fits between its neighbors, keeps the damaged one in the new file and records the repair. Wait until the verifier has confirmed the whole ledger, then run `admin unfreeze` from step 8 of the restore.

## Remove old events

An event takes about 2 KB, and only a person can remove one. The records of the calls stay, because they prove that a retry key was used. Before the first time, upgrade **every gateway and the verifier** to this release. An older verifier would freeze dispatch, and an older gateway no longer starts.

**1. Ask what may go.** This changes nothing. Events of the last 90 days stay, and so does everything after the first event of a call that is still open. If a call without a known outcome is in the way, an operator settles it in the console.

```sh trim-show
aegis admin trim --config /etc/aegis/aegis.json --keep-days 90
```

**2. Archive exactly these events.** Replace `START` and `END` with the numbers that the command printed.

```sh trim-archive
aegis export --config /etc/aegis/aegis.json --after START --through END --out /var/backups/aegis/archive-END.jsonl
```

**3. Check the archive.** This still changes nothing. It checks every signature and compares every event with the ledger.

```sh trim-check
aegis admin trim --config /etc/aegis/aegis.json --keep-days 90 --archive /var/backups/aegis/archive-END.jsonl
```

**4. Store a second copy of the archive on another machine**, with the public keys and the printed SHA-256. From the next step on it is the only proof of these events.

**5. Remove them.** The gateway and the verifier can keep running.

```sh trim
aegis admin trim --config /etc/aegis/aegis.json --keep-days 90 --archive /var/backups/aegis/archive-END.jsonl --confirm END
```

If the answer is lost, run the same command again. It says whether the events are gone. One removal takes at most 500,000 events, which took about a minute on the test computer, for the check and again for the removal. Repeat the steps if there are more.

**6. Check that nothing is missing.** All archives in their order and an export of the rest are one ledger. Copy the newest `head.json` first.

```sh trim-verify
aegis export --config /etc/aegis/aegis.json --out /var/backups/aegis/rest-END.jsonl
aegis verify --in /var/backups/aegis/archive-END.jsonl --in /var/backups/aegis/rest-END.jsonl --head /var/backups/aegis/head.json --key /etc/aegis/secrets/audit_verify.pub
```

Name each public key that signed one of these events with its own `--key`.

PostgreSQL uses the freed space again but does not give it back to the disk. So the size that the console shows stays the same until the freed space is full again, and so does its warning. A copy of `head.json` from before the removal no longer works, and freezes dispatch if you changed the audit key since then. Keep only the newest.

## Alerts

The gateway writes one JSON line for each message to its error output.

| Message | Meaning | Do |
|---|---|---|
| `dispatch is closed` with reason `dispatch_frozen` | The evidence does not fit | Look at the output of the verifier. Never unfreeze before you know why |
| `dispatch is closed` with reason `awaiting_checkpoint`, for longer than two checks | The gateway or the database started and the verifier did not report | Check the verifier |
| `the outcome of a write is unknown` | Nobody knows whether the target made the change | An operator settles the call in the console. Until then the resource takes no other change |
| `an outcome could not be recorded` | The database failed right after a call | It becomes unknown within a minute |
| `recovery pass failed`, repeated | Interrupted calls are not settled | Check the database |
| `the ledger expects another signing key` | A gateway runs with an old key | Stop it, use the new files |
| `no usable active policy` | Every call is denied | Publish a policy that this release knows |
| `this binary does not fit the database schema` | A migration is missing or too new | Run `migrate` or start the other release |
| `storage unavailable`, repeated | The database does not answer in time | Check the database |
| `commit outcome uncertain` | The connection broke during a commit | Nothing if it is rare. Aegis does not repeat a write |
| `the database needs more space soon` | It takes 80, 90, 95 or 100 percent of `space_gb`, one message for each | Remove old events early, so that new ones use their space. The size does not shrink, so if the next message comes, enlarge the disk and the setting. A full disk stops every decision |
| `connector panic`, `handler panic`, `unexpected enforcement failure`, `policy permitted a call that cannot be dispatched` | A defect in Aegis | Report it with the request ID |

| `a notification did not arrive` with its `reason` | Reviewers were not told yet. Aegis tries again until the review ends | If the reason names the token, the bot or the chat, correct it and restart the gateway. Otherwise wait |
| `a review ran out and nobody was told` | The review expired without a message | Check the row above. The agent has to ask again |
| `the outbox of notifications is not available` | The database does not answer the sender | Check the database |

`the database has enough space again`, `notifications arrive again` and `the outbox of notifications is available again` end the messages above. `dispatch is open` is the message that the first two rows are over.

Alert also on these, because the gateway cannot report them:

- **A line of the verifier with another `status` than `verified`, or no line for three intervals.** If the verifier stops, a running gateway stays open and only the console says that the check is old.
- a gateway that is not ready, and a line that starts with `aegis: refusing to start`
- `checksum_failures` above zero in `pg_stat_database`, and a disk that is almost full. The gateway knows only the size of the database, and not the write-ahead log or other files
- a dump or an export that is missing, empty or old
- certificates that end within 30 days
