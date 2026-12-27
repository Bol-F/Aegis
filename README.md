# Aegis

Aegis is a self-hosted gateway that authorizes tool calls from registered AI agents. It refuses a call, allows it, or holds it until a person approves that exact change. Every decision and outcome is recorded in a signed ledger that an independent verifier can check.

The current version implements phases P1 to P4 and the milestones M1 to M5 of the [roadmap](docs/ROADMAP.md): deny rules, conditions and limits, an operations console, human approval of one conditional write, authenticated MCP reads, reading GitHub issues, messages about reviews, tokens that agents renew, and recovery and archiving of the ledger. It has been tested with synthetic data only. The [check registers](docs/ROADMAP.md#p1-check-register) list what is still open.

## Try the lab

You need Docker with Compose and PowerShell 5.1 or 7. Everything is synthetic and listens on 127.0.0.1 only.

```powershell
deploy/lab.ps1 up
```

```powershell
deploy/lab.ps1 demo
```

The demo first puts the synthetic tickets back, so you can repeat it. Then it makes four calls: a denied close, an allowed read, a read by the official MCP client, and a close that waits for you. To decide it, open <http://127.0.0.1:8081/approvals> and sign in as **Lab Reviewer**. The ticket service at <http://127.0.0.1:8090> shows what really happened at the target.

| Command | What it does |
|---|---|
| `deploy/lab.ps1 isolation` | Shows what an agent's network can and cannot reach |
| `deploy/lab.ps1 verify` | Exports the evidence and checks it offline |
| `deploy/lab.ps1 load -Seconds 60` | Measures a steady mix of reads and denials |
| `deploy/lab.ps1 close INC-1044 12` | Asks for one more close and waits for a reviewer |
| `deploy/lab.ps1 status` | Shows the services and the last verification |
| `deploy/lab.ps1 down` | Stops the lab and keeps its data |
| `deploy/lab.ps1 reset` | Deletes the lab with its data and secrets |

The secrets are created in `~/.aegis-lab`, outside the checkout.

## A call by a real model

`cmd/demoagent` lets a model at OpenAI choose the arguments of one close, which Aegis denies. It costs money there and needs `OPENAI_API_KEY` in the environment. Send only synthetic input.

```powershell
go run ./cmd/demoagent --model <model> --token-file "$HOME/.aegis-lab/agent.token"
```

## Run a pilot

The [operations guide](docs/OPERATIONS.md) covers the installation with TLS, backup and restore, upgrades, changing each secret, and what to alert on.

## Work on it

[AGENTS.md](AGENTS.md) has the commands and rules. Start with the [architecture](docs/ARCHITECTURE.md), the [threat model](docs/THREAT_MODEL.md) and the [API contracts](contracts/rest).
