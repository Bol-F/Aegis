# Changelog

Aegis has no numbered releases yet. It was built in milestones, newest first. The commit is the last one that changed the code of a milestone, so it can be checked out and built. [Testing](docs/TESTING.md) lists the checks of each milestone.

## Unreleased

- Added opt-in live GitHub checks with a read-only job token and a separate local Qwen run against the public test issue.
- The GitHub connector checks both issue and repository URLs and enforces the 100-character repository limit even for short owners.
- The [AI evaluation suite](tests/ai/README.md) runs local Qwen conversations against isolated gateways and checks approvals, target effects, signed evidence and the accuracy of the agent's answers.
- The compact review queue warns against retrying approved changes with an unknown outcome.
- Reviews now bind the connector, target and credential references. [Drain reviews before upgrading or rolling back](docs/OPERATIONS.md#upgrade). Existing seals cannot be used across this version boundary.

- The documentation is reorganized. The architecture is split into [architecture](docs/ARCHITECTURE.md), [reference](docs/REFERENCE.md) and [development](docs/DEVELOPMENT.md), and the results of the checks are in [testing](docs/TESTING.md). This changelog replaces the milestone reports.
- A test checks every link between the documents.

## M5 — Running for months · 2026-12-27 · `ac8d194`

**Added**
- `aegis export --through` archives a range of events. `aegis admin trim` checks the archive and removes these events, and the rest still verifies ([ADR 0019](docs/adr/0019-retention.md)). Nothing is removed without the command.
- `database.space_gb` turns on a warning in the log and the console from 80 percent on.
- A practice restore beside the real database, and a load test (`AEGIS_LOAD`).

**Changed**
- `aegis verify --in` can be repeated. `aegis admin recover` without `--confirm` counts and signs nothing.
- A closed call whose first event was removed is shown as `partial`, not as `mismatch`.

**Upgrade**
- Migration 9. After the first removal no older release starts. Upgrade the verifier first, because an older one reports a mismatch after a removal and stops all sending.
- Before a rollback, remove `space_gb` from the configuration.

## M4 — Daily use · 2026-12-27 · `84b6053`

**Added**
- Messages about new reviews in a Telegram chat, without a button that approves ([ADR 0017](docs/adr/0017-notifications.md)). `aegis notify` sends a test message.
- `reviews.minutes` and `reviews.use_minutes` set the time to decide and the time to use an approval ([ADR 0016](docs/adr/0016-review-time.md)).
- `POST /v1/token` lets an agent renew its token until an end that an operator set ([ADR 0018](docs/adr/0018-token-renewal.md)). It is off by default.

**Changed**
- An agent has five minutes of its own to use an approval. Before, it shared them with the reviewer.

**Upgrade**
- Migrations 6 to 8. The first working version (`dafdd88`) no longer starts afterwards.
- `not_renewable` is a reserved reason code now. A stored policy that uses it as its own reason no longer compiles.
- Before a rollback, remove `reviews` and `notifications` from the configuration.

## M3 — GitHub issues · 2026-12-27 · `30c13e5`

**Added**
- The connector `github@1` with the tool `issue.get`, only for the repositories that the operator lists ([ADR 0015](docs/adr/0015-github-issues.md)). It cannot write.
- A target can be `public: true`. It then reaches addresses on the internet and no private one.
- The preview and the dry run warn about a rule that names a tool of another connector.

**Changed**
- An object outside the list of a target is denied before a permit exists, with the new reason `resource_not_listed`.
- A 403 of a target with `Retry-After`, or without requests left, is `target_unavailable`.

**Upgrade**
- `resource_not_listed` is a reserved reason code now. A stored policy that uses it as its own reason no longer compiles.
- Before a rollback, remove targets with `public` from the configuration.

## M2.7 — Installation and recovery · 2026-12-27 · `bc25c8d`

**Added**
- `aegis init --pilot` and an example with TLS on every connection.
- The [operations guide](docs/OPERATIONS.md). A test runs its commands.
- `aegis admin recover` after a restore that lost events, `rotate` for the signing and the binding key, and `repair` for one damaged event ([ADR 0014](docs/adr/0014-recovery-and-keys.md)).
- Log lines when sending opens or closes and when a write becomes unknown.

**Changed**
- In pilot mode `seed` creates no people, integrations or agents.
- The gateway refuses a database that lost its owners, privileges or row security, and one with another binding key.

**Upgrade**
- Upgrade the verifier together with the gateway. An older one cannot accept a recovery.

## M2.5 — Policies with conditions · 2026-12-27 · `76e8fe5`

**Added**
- `policy/v2` with conditions on objects and arguments, groups of agents and limits per minute or hour ([ADR 0013](docs/adr/0013-conditions-groups-limits.md)). `policy/v1` keeps its meaning.
- A dry run over recent calls, and a preview that finds every request that is decided differently.
- `aegis admin publish` publishes a stored revision again.

**Changed**
- `access` of an agent in the API is an upper bound if its policy has conditions or limits. `depends_on_request` marks such a tool.
- With a limit, the admissions of one agent wait for each other.

**Upgrade**
- `condition_unclear` is a reserved reason code now. A stored policy that uses it as its own reason no longer compiles.
- Stop every older gateway before the first `policy/v2` publication. Publish a `policy/v1` document before a rollback.

## M2 — Connectors · 2026-12-25 · `7a2a541`

**Added**
- One contract for connectors and one shared sender. A new connector is one folder and one line ([ADR 0012](docs/adr/0012-connectors.md)).

**Fixed**
- A write is `unknown`, not `failed`, if a broken answer came back before the target had read the whole request. Before, it could be sent again.
- A panic inside a connector ends its call at once. No text of a target reaches the log.

**Upgrade**
- Before a rollback, remove `connector` and `settings` from the targets.

## U1 and U2 — Console · 2026-12-25 · `7377669`

**Added**
- An overview of what needs a person, the calls by state (`GET /api/v1/calls`), and **Go to** with `Ctrl K`.
- A design that shows for every call whether it reached the target. It works on a phone, in dark mode and with the keyboard.

**Changed**
- The console says whether a settled call happened or not. Recording an outcome needs a second step.
- An approval that nobody used reads "Approved, but not used in time".

## M1.5 — Exact answers · 2026-12-23 · `b3ca767`

**Fixed**
- Equal requests that arrive together all get the one stored call.
- A write whose reservation was not confirmed ends as `failed` and frees its object, because it was never sent.
- A repeated write gets 502 after an operator recorded that nothing happened.
- A sign-in during a change of the same person leaves no session. PostgreSQL ends a stalled transaction after five seconds ([ADR 0011](docs/adr/0011-sign-in-and-stalls.md)).

## M1 — Safe upgrades · 2026-12-23 · `72cd8d0`

**Fixed**
- A release with a new tool no longer closes existing integrations.
- An older release keeps serving after a compatible migration, and an incompatible one refuses ([ADR 0010](docs/adr/0010-upgrades.md)).
- The verifier reports new events first and then checks the whole ledger ([ADR 0009](docs/adr/0009-verifier-and-gate.md)). A backup restored under a running gateway is noticed before anything is sent.

## P1 to P4 — First working version · 2026-12-23 · `dafdd88`

- Denials, one read and one write that a person approves once.
- Sign-in through an identity provider, roles, versioned policies, revocation.
- Authenticated MCP reads.
- A signed, chained ledger, its export and an independent verifier.
- A console, and a lab with synthetic services.
