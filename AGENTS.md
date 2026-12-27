# Working on Aegis

Phases P1 to P4, the milestones M1, M1.5, M2, M2.5, M2.7 and M3 to M5, the behavior of U1 and the design of U2 are implemented. P5 and P6 are proposals. Wait for explicit approval before starting them.

## Start here

- [Architecture](docs/ARCHITECTURE.md) owns contracts, data, flows and the repository layout.
- [Roadmap](docs/ROADMAP.md) defines the acceptance gates and records what was tested.
- [Threat model](docs/THREAT_MODEL.md) links risks to controls and uncovered behavior.
- [Stack](docs/STACK.md) records sources, license checks and switching triggers.
- [Operations](docs/OPERATIONS.md) has the steps for a pilot. A test runs its named commands, so change both together.
- [UI](docs/UI.md) defines role-specific questions, states and wireframes.
- [Decisions](docs/ARCHITECTURE.md#decision-records) explain changes needing another ADR.

## Map and boundaries

- `cmd/` wires the runtime and the separate host demo agent.
- `internal/` owns enforcement, management, storage, evidence and adapters.
- `contracts/` and `migrations/` carry compatibility obligations.
- `web/` talks only to management. `deploy/` owns local deployment inputs.
- `tests/` holds the boundary checks, the synthetic services and a connector for tests only. Integration tests are in `cmd/aegis`.
- `.github/workflows/` runs every check on a pull request, except the browser tests in Firefox and WebKit.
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

Go 1.27.5, Node 24 with pnpm 12, and Docker with Compose are required. The database tests start disposable containers.

- Build — `docker build -f deploy/Dockerfile .` builds the console and the binary.
- Run locally — `deploy/lab.ps1 up`, then `demo`, `isolation`, `verify`, `load` or `down`. `reset` deletes the lab.
- Test — `go test ./...`, and in `web/` `pnpm install --frozen-lockfile`, `pnpm run check` and `pnpm run test:e2e`. `pnpm run test:browsers` repeats the browser tests in Firefox and WebKit.
- Boundary checks — `go test ./tests/boundaries`
- Migrations — add the next numbered file in `migrations/`. `aegis migrate` applies it once. State `-- aegis:compatible-from N` if a binary that knows only version N still works afterwards. Never edit a released file.
