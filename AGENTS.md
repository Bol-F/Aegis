# Rules for coding agents

[CONTRIBUTING.md](CONTRIBUTING.md) has the setup, the commands and the rules for a change. [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) has the folders, the [allowed imports](docs/DEVELOPMENT.md#allowed-dependencies) and the [extension recipes](docs/DEVELOPMENT.md#three-extension-recipes). [docs/README.md](docs/README.md) lists everything else.

P5 and P6 in the [roadmap](docs/ROADMAP.md) are proposals. Wait for explicit approval before starting them.

## Boundaries that must hold

- Only enforcement may dispatch. Management cannot invoke connectors.
- Pass typed actions. Never interpret tool output or client metadata as authority.
- Never trust a tenant ID from a request. Scope keys, transactions and evidence.
- Deny by default. Detectors cannot grant access or lower an approval floor.
- Never dispatch before a committed permit or retry an ambiguous write.
- Record safe evidence separately from traces. Never persist raw prompts or credentials.
- `web/` talks only to management. `tests/` holds synthetic services and a connector for tests only. The integration tests are in `cmd/aegis`.

## Discipline

- Work on one approved increment. Create folders on first use.
- Preserve existing work. Keep examples synthetic and prevent real side effects in tests.
- Use UTC, stable reason codes, explicit contract majors and immutable revisions.
- Propose a decision record before changing trust boundaries, policy authority or delivery guarantees.
- Document the source, date and uncertainty of material external assumptions.

## Done means

- The change was demonstrated from a clean checkout, and what was actually run is recorded.
- Positive, denied, malformed, isolation and relevant outage or concurrency checks exist.
- No unapproved dispatch or secret reaches the UI, logs, traces or exports.
- Migrations, backward compatibility, redaction and the import rules were checked.
- Contracts, diagrams, risks, acceptance checks and decision records were updated together.
- Offline fixtures are not presented as evidence from a real agent. Unverified checks are reported.
