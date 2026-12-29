# Development

How the repository is organized, which package may import which, how to add a connector or a rule, and what compatibility Aegis promises. [CONTRIBUTING.md](../CONTRIBUTING.md) has the setup and the commands.

## Repository

Folders marked *planned* do not exist yet. The [roadmap](ROADMAP.md) describes them.

```text
/                                  README, changelog, contributing and security guides
  docs/                            Architecture, reference, operations, threats and more
    adr/                           Decisions with long-lived consequences
    images/                        Pictures of the console
  cmd/                             Process entry points
    aegis/                         Composition root and command modes
      assets/                      Generated UI bundle embedded at build time
    demoagent/                     Host-only real model client for the vertical slice
    localagent/                    Optional Python client for local Qwen and lab tickets
  internal/                        Private Go implementation
    model/                         Typed action, event, result and policy value types
    ports/                         Storage, clock, identity, catalog and connector interfaces
    identity/                      Agent credentials, human sessions and issuer bindings
    gateway/                       REST transport and request validation
      mcp/                         Stateless MCP read adapter
    enforce/                       Admission, decision, dispatch and reconciliation
    manage/                        Sessions, inventory, policy and approval HTTP handlers
    review/                        Eligibility, binding and approval transitions
    policy/                        Pure precedence and validation
      rules/                       Built-in rule kinds and registration
    signals/                       Planned: detector contract and registration
    connectors/                    Catalog, registry and the list of connectors
      spec/                        Contract that every connector fulfills
      outbound/                    The only sender of requests to a target
      github/                      Read-only access to GitHub issues
      tickets/                     Tools, requests and answers of the ticket service
      mcpclient/                   Planned: outbound MCP adapter
    notify/                        Sender of the messages about new reviews
      telegram/                    The channel that writes to one Telegram chat
    evidence/                      Canonicalization, appending and offline verification
    postgres/                      Transaction and repository adapters
    export/                        Planned: checkpointed SIEM delivery
    strict/                        The one strict JSON decoder and canonical encoding
    telemetry/                     Redacted counters and latency
    wire/                          HTTP rules shared by every listener
  contracts/                       Versioned public schemas
    rest/                          Agent and management HTTP schemas, policy document
  migrations/                      Ordered database migrations and checksums
  web/                             UI toolchain and build configuration
    src/                           Browser entry, routes and layout
      api/                         Typed management client only
      screens/                     Sign-in, overview, events, calls, reviews, agents,
                                   integrations, policies and health
      components/                  Shared accessible controls and safe field renderers
      styles/                      Design tokens and the styles of the console
    dev/                           Mock server, its contract test and the check of the styles
    e2e/                           Browser tests
  tests/                           Cross-module checks and synthetic fixtures
    ai/                            Local model runner, conversation observer and client checks
    boundaries/                    Allowed imports and dependency graph checks
    connectors/                    List of the connectors that only tests use
      notes/                       A second connector with its synthetic service
    fixtures/                      Synthetic services, for tests and the lab only
      github/                      Synthetic GitHub issues API
      issuer/                      Identity provider with a console and machine clients
      lab/                         Lab command: services, agents, MCP client, probe, load
      policies/                    Policy cases shared by the server and console tests
      telegram/                    Synthetic Telegram API
      tickets/                     Ticket service with the required write contract
      call-events.json             What each event says about its call, for both test suites
    integration/pgtest/            Disposable PostgreSQL. The tests are in cmd/aegis.
  deploy/                          Images, Compose files, lab script and configuration
    config/                        Settings of the core installation, the lab and a pilot
    pilot/                         Database access and offline steps of a pilot
    postgres/                      Database and role creation
  .github/                         Repository automation
    workflows/                     Required checks on proposed changes
```

### Allowed dependencies

Apply a default-deny import matrix to production packages. The following lists permit project imports. Standard library and reviewed dependencies remain subject to the I/O restrictions.

- `model` and `strict` import no project package. `ports` depends only on `model`. `telemetry` depends on nothing. `strict` holds the one strict JSON decoder and `wire` the HTTP rules that every listener shares, on top of `model` and `telemetry`. Keep interfaces narrow. No untyped map of credentials reaches business logic.
- `gateway` and `gateway/mcp` may call `identity`, `enforce`, `telemetry` and `wire`, and `gateway/mcp` also `gateway`. `manage` may call `identity`, `policy`, `policy/rules`, `review`, `evidence`, `telemetry` and `wire`. It cannot import `enforce` or connectors. `enforce` may call `identity`, `policy`, `policy/rules`, `review`, `evidence` and `telemetry`. Targets, storage and the [tool catalog](REFERENCE.md#tool-catalog) are injected through ports, and detectors will be.
- `policy` imports `policy/rules`, and both also `model` and `strict`. Rules, policy, review and later detectors are pure. `identity`, `evidence` and `postgres` use only the shared packages. `connectors` imports the contract `connectors/spec`, the sender `connectors/outbound` and the connectors it lists. `notify` uses `ports` and `telemetry`, and its channel `notify/telegram` also `connectors/outbound`. Only `outbound` can contact a target or the service of a channel. `export` will read through a port and can send only to its configured sink.
- `cmd/aegis` wires everything. `cmd/demoagent` uses public HTTP only. The browser imports its management client and components and has no gateway credentials. No screen imports another screen's internals.
- `tests/boundaries` enforces this matrix with [go/parser](https://pkg.go.dev/go/parser) on every test run. A package that is missing from the list fails. It also refuses an indirect path from management to a connector and SQL outside storage. Only a connector may hold text that reads like SQL, such as the title "Revoke access", because it cannot import a database driver. Lists name the standard packages, the parts of `net/http`, the modules and the project packages that may be used, so anything else that reaches the network, a file or a process fails until a review adds a line. Only the packages for sending, identity and storage and the programs in `cmd` may use the rest of the standard library, and they start no process either. Every folder directly below `internal/connectors` or `tests/connectors` that has no line of its own is a connector. It may import `connectors/spec`, the shared packages and a short list of standard packages without I/O, and only the list above it may import it. Forbidden fixtures prove that each check fails. ESLint allows network access only in the API client of the console and refuses imports between screens. This enforces code structure, not process isolation. Protect the main branch with these checks.

### Three extension recipes

Every extension is compiled, reviewed Go code. Nothing is loaded at run time. Registration rejects duplicate names and incomplete entries at the start. The recipe for a detector describes a part that is only planned.

**Detector, planned.** Add `internal/signals/secretlabel.go` and `internal/signals/secretlabel_test.go`. Register `secretlabel@1` in `internal/signals/registry.go`. Consume bounded input and emit only a code, status, version and coarse severity. Test the clean, flagged, oversize and timeout cases. Use a separate policy revision to act on the code. No persistence, transport or UI changes.

**Rule kind.** `internal/policy/rules/condition.go` and `limit.go` are the examples. A released version of the document never gets another kind, so the first new one starts `policy/v3`.

1. Add a file to `internal/policy/rules` with one `Kind`: its name with a major version, a label, `Since` with the number of the document version, and `Build`, which reads closed `params` and returns a `Clause`. Name it in `rules.go`.
2. Reuse the parts of `Clause`: a condition on the resource, conditions on arguments and a limit. A kind that needs another part changes `Clause.Match`, and the comparison in `internal/policy/compare.go` must learn which values of it can change an answer. Otherwise the preview would miss a difference.
3. A part that can be unknown answers `Unclear` and never a guess.
4. Add the kind to `contracts/rest/management.v1.yaml`, to the example in the editor and to `whenInWords` in `web/src/screens/policies/rules.ts`. Until then the console says that it cannot explain the rule.
5. Extend the generators in `internal/policy/property_test.go`. They prove that a denial never widens access and that the comparison finds every difference.

**Integration.** `tests/connectors/notes` is the example. It was added with exactly these two steps:

1. Create a folder with the connector, for example `internal/connectors/helpdesk`. It exports one `spec.Connector` with the kind `helpdesk@1`, its tools, all in set 1, and `Build`. It may import `spec`, `model`, `ports`, `strict` and the standard packages that `tests/boundaries` lists for connectors. Accept one spelling for each object, because a policy compares the resource as text. Return every argument unchanged in `Fields` and in `Summary`, send exactly these, and limit a text argument to 256 bytes in the input schema. Say which objects the settings list, describe the request, judge the answers and compare the object in an answer with the requested one. Never repeat a setting in an error.
2. Add it to the list in `internal/connectors/builtin.go`. That is one entry, and the import line that Go needs for it.

The registry, the sender, `admin apply`, the policy check, the integrations page and the import check need no change. A connector that ships needs more, because people and clients see it:

- the digest of its tool set in `TestReleasedToolSets`
- the arguments and result fields of its tools in `contracts/rest/agent.v1.yaml`. TestPublishedTools compares the arguments and the names and types of the result fields. TestContracts needs a real answer with each field, so its walk calls the new tools
- words for its tools in `web/src/labels.ts`
- a synthetic service in `tests/fixtures` with the faults before and after an effect, and its place in the lab: `tests/fixtures/lab`, `deploy/compose.lab.yaml`, `deploy/config/lab.json`, `deploy/config/lab-records.json`, and its secrets in `$labFiles` of `deploy/lab.ps1`
- tests for each kind of answer, a lost answer, an object that is not allowed and hostile text. `cmd/aegis/connector_test.go` shows them for the whole path

An operator adds a target with `connector` and, if the connector has any, `settings`. Then `admin apply` adds the integration. Registration refuses a tool without a title, a description, an effect or a described result, a list or an object as an argument, and a write that may start without a review. A tool that joins a released connector gets the next set number in `Since`. Never change a released descriptor: a changed tool gets a new name. A novel operation needing additional sensitive review fields requires explicit contract and threat review.

## Compatibility and migration

**Approval seals.** Database schema compatibility alone cannot preserve an open grant across [the v2 binding change](adr/0020-review-route.md). Drain reviews before changing versions in either direction. A resume with an incompatible seal invalidates the grant before policy evaluation.

- **HTTP.** Aegis publishes versioned agent and management schemas under `contracts/rest`. Add optional fields only within v1. Validate requests strictly. Clients tolerate new response fields and treat unknown authority states as unavailable. For breaking changes serve v1 and v2 together, migrate demo and clients, observe usage, announce removal and keep v1 for at least one release and 90 days. MCP revisions negotiate independently.
- **Database.** Apply numbered, checksummed migrations once under an exclusive migration lock. Test empty install and upgrade from the previous release. Expand with compatible columns, deploy tolerant readers, backfill in resumable batches, enforce constraints, then contract after the previous binary has retired. A migration that an older binary survives says so in a line `-- aegis:compatible-from N`, where N is the oldest schema version that a binary must know. Without that line only binaries that know the migration may use the database. The row in `schema_migrations` keeps the statement, so an old binary can read what a later release decided. The start, readiness, `migrate`, every decision and every configuration change check it. A binary that does not fit answers 503 and logs both versions. Roll back to a compatible binary or fix forward ([ADR 0010](adr/0010-upgrades.md)). To upgrade, run `migrate`, then replace the gateway. To roll back, start the older gateway on the same database. Destructive restores require verified backup and [recovery](OPERATIONS.md#restore).
- **Policies.** When policy evaluation is reached, a running release that does not know the version of the active document answers 503 `policy_unavailable`, sends nothing and does not start on it. `/readyz` of such a gateway answers 503 while it runs, so an orchestrator may stop it, and it cannot start again. Stop every older gateway before the first publication of a newer version. Before a rollback from `policy/v2` publish a `policy/v1` document, in the console or with [`aegis admin publish`](REFERENCE.md#bootstrap-and-secret-files), and then start the older release. Its console shows and compares a stored `policy/v2` revision without the conditions, and it cannot show a revision with a group, nor the next one beside it. The API can ([ADR 0013](adr/0013-conditions-groups-limits.md)). Separate schema major, rule-kind major and immutable publication revision. Parse a new schema beside the old one, convert to a new document, compare outcomes on saved safe fixtures and require explicit publication. Reject unsupported active rules. Never skip them. A new policy revision invalidates existing reviews. Unrelated configuration changes can leave reviews usable. Preserve old evaluators or recorded artifacts for historical investigation.
- **Connectors.** The kind carries the contract major, and every name of a tool belongs to one connector. A new major is therefore a new connector with new tool names next to the old one, and `admin apply` moves an integration to it. A release without a connector that an integration or a target still names starts, sends nothing for it and warns. The integration shows its tool set as `unknown`, and every other one keeps working. All connectors are compiled in ([ADR 0012](adr/0012-connectors.md)). A release before M2 does not start with the new keys. To roll back to one, first remove `connector` and `settings` from the ticket targets, and every target of another connector. A release before M3 does not start with the key `public`, so first remove the targets that have it.
- **Events.** Every event names its schema. Keep old canonicalizers and verification keys. Read old records through projections without changing recorded bytes. Seal the preceding range and record the format transition before changing encoding or lane count. Version external export envelopes separately.
