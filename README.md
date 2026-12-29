# Aegis

[![CI](https://github.com/Bol-F/Aegis/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Bol-F/Aegis/actions/workflows/ci.yml)

**A self-hosted gate between AI agents and the systems they want to change.**

An AI agent never gets the password of your systems. It asks Aegis, and Aegis decides about that one call: refuse it, allow it, or hold it until a person approves exactly this change. Every decision and outcome goes into a signed ledger that an independent verifier can check.

![The overview of the Aegis console: one change with an unknown effect and four requests that wait for a reviewer](docs/images/overview.webp)

## What it does

- **Denies by default.** An agent can do only what a policy allows, down to single objects, values and calls per hour.
- **Asks a person.** A reviewer sees the exact change and approves it once. The owner of the agent, the author of the policy and operators cannot approve it.
- **Says what really happened.** If the answer to a change is lost, the call is marked as unknown and never sent again by itself.
- **Keeps evidence.** Events are signed and chained. A changed or missing event is found, and Aegis then stops sending.
- **Speaks REST and MCP.** Agents call a small HTTP API, or read through the Model Context Protocol.
- **Runs small.** One Go program and one PostgreSQL database, on your own server.

```mermaid
flowchart LR
  agent["AI agent"] -->|"asks for one call"| aegis{"Aegis"}
  aegis -->|"denied"| agent
  aegis -->|"needs approval"| person["Reviewer"]
  person -->|"approves once"| aegis
  aegis -->|"allowed"| target["Your system"]
  aegis -->|"signs every step"| ledger[("Ledger")]
  verifier["Independent verifier"] -->|"checks"| ledger
```

Aegis protects only what an agent cannot reach another way. The network and the credentials of your systems must make sure of that.

## Try it

You need Docker with Compose, and PowerShell 5.1 or 7. The lab is synthetic, contacts no real system and listens on 127.0.0.1 only. It uses the ports 8080, 8081, 8082 and 8090.

```powershell
deploy/lab.ps1 up
```

```powershell
deploy/lab.ps1 demo
```

The demo makes four calls: a denied close, an allowed read, a read over MCP, and a close that waits for you. To decide it, open <http://127.0.0.1:8081/approvals> and sign in as **Lab Reviewer**. The ticket service at <http://127.0.0.1:8090> shows what really happened.

| Command | What it does |
|---|---|
| `deploy/lab.ps1 close INC-1044 12` | Asks for one more close and waits for a reviewer |
| `deploy/lab.ps1 isolation` | Shows what an agent's network can and cannot reach |
| `deploy/lab.ps1 verify` | Exports the evidence and checks it offline |
| `deploy/lab.ps1 load -Seconds 60` | Measures a steady mix of reads and denials |
| `deploy/lab.ps1 status` | Shows the services and the last verification |
| `deploy/lab.ps1 down` | Stops the lab and keeps its data |
| `deploy/lab.ps1 reset` | Deletes the lab with its data and secrets |

The secrets are created in `~/.aegis-lab`, outside the checkout.

### A call by a real model

For a local test, run `python -IB tests/ai/run.py` with the [suite prerequisites](tests/ai/README.md). This uses an installed Qwen model, disposable PostgreSQL databases and synthetic tickets. The [evaluation report](docs/AI_EVALUATION.md) records what the model proposed, what Aegis allowed and what changed.

The separate [OpenAI demo check](docs/TESTING.md#p1--one-live-denial) remains open. `cmd/demoagent` asks the model for the arguments to close synthetic incident INC-1042. The lab policy should deny the call. This command requires `OPENAI_API_KEY` in the environment and can incur charges. Send only synthetic input.

```powershell
go run ./cmd/demoagent --model <model> --token-file "$HOME/.aegis-lab/agent.token"
```

## Who does what

| Role | May |
|---|---|
| Analyst | Read events, calls, policies and evidence |
| Operator | Register and disable agents, publish policies, settle unknown calls |
| Reviewer | Approve or reject the calls that wait |
| Developer | See their own agents and what these did |

Nobody can be both operator and reviewer.

## Status

Aegis works from end to end, but it has been tested with synthetic data only. The [roadmap](docs/ROADMAP.md) lists what is not verified yet and the known limits. Read it before you put Aegis in front of a real system.

## Documentation

| Document | Content |
|---|---|
| [Operations](docs/OPERATIONS.md) | Install a pilot with TLS, back up, restore, upgrade, change secrets, alerts |
| [Architecture](docs/ARCHITECTURE.md) | How the parts work together |
| [Reference](docs/REFERENCE.md) | Endpoints, outcomes, states and files, with the [API schemas](contracts/rest) |
| [Threat model](docs/THREAT_MODEL.md) | Risks, controls and what is not covered |
| [Contributing](CONTRIBUTING.md) | Set up, test and change Aegis |
| [Changelog](CHANGELOG.md) | What each milestone brought |

[All documents](docs/README.md) · [Report a vulnerability](SECURITY.md)
