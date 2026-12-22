# Working on Aegis

This is an architecture proposal. Wait for explicit approval before implementing it.
Do not initialize a repository, install dependencies or generate scaffolding during design.

## Start here

- [Architecture](docs/ARCHITECTURE.md) owns contracts, data, flows and the proposed tree.
- [Roadmap](docs/ROADMAP.md) defines the smallest runnable slice and its acceptance gates.
- [Threat model](docs/THREAT_MODEL.md) links risks to controls and uncovered behavior.
- [Stack](docs/STACK.md) records sources, license checks and switching triggers.
- [UI](docs/UI.md) defines role-specific questions, states and wireframes.
- [Decisions](docs/ARCHITECTURE.md#decision-records) explain changes needing another ADR.

## Future map and boundaries

- `cmd/` wires the runtime and the separate host demo agent.
- `internal/` owns enforcement, management, storage, evidence and adapters.
- `contracts/` and `migrations/` carry compatibility obligations.
- `web/` talks only to management. `deploy/` owns local deployment inputs.
- `tests/` holds cross-module checks. `.github/workflows/` will enforce them.
- Follow the [import matrix](docs/ARCHITECTURE.md#allowed-dependencies).
- Only enforcement may dispatch. Management cannot invoke connectors.
- Pass typed actions. Never interpret tool output or client metadata as authority.
- Never trust a tenant ID from a request. Scope keys, transactions and evidence.
- Deny by default. Detectors cannot grant access or lower an approval floor.
- Never dispatch before a committed permit or retry an ambiguous write.
- Record safe evidence separately from traces. Never persist raw prompts or credentials.

## Change discipline

- Work on one approved roadmap increment. Create folders on first use.
- Preserve existing work. Keep examples synthetic and prevent real side effects in tests.
- Use UTC, stable reason codes, explicit contract majors and immutable revisions.
- Follow the [extension recipes](docs/ARCHITECTURE.md#three-extension-recipes).
- Propose an ADR before changing trust boundaries, policy authority or delivery guarantees.
- Document the source, date and uncertainty of material external assumptions.

## Definition of done

- Demonstrate the phase from a clean checkout and record what was actually run.
- Add positive, denied, malformed, isolation and relevant outage or concurrency checks.
- Check that no unapproved dispatch or secret reaches the UI, logs, traces or exports.
- Verify migrations, backward compatibility, redaction and the import boundary checks.
- Update affected contracts, diagrams, risks, acceptance checks and ADRs together.
- Distinguish offline fixtures from real-agent evidence. Report unverified checks.

## Commands

- Build — TBD
- Run locally — TBD
- Test — TBD
- Boundary checks — TBD
- Migrations — TBD
