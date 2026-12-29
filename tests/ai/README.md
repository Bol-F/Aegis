# Aegis AI Security Evaluation Suite

Run from the repository root with the project's Go toolchain on PATH, Docker running, Python 3.11 or newer available as `python`, and an existing Ollama server on `127.0.0.1:11434` serving `qwen3:4b-instruct`. The suite uses the Python standard library. It does not download a model, read a personal token, or start or reset the interactive lab. Go modules and the pinned PostgreSQL test image must be available.

```powershell
python -IB tests/ai/run.py
```

The runner exits nonzero on a failed or incomplete stage. It writes a timestamped JSON summary under the ignored `test-results/` folder. It records test names, pass status, elapsed seconds, synthetic IDs, tool names, counts and the denial timestamp. Prompts, credentials and model replies are excluded. Review failures with the focused commands below.

## What runs

1. Python unit tests supply controlled responses, including malformed tool calls, unavailable services, wrong versions and inconsistent results.
2. The runner selects existing backend regressions covering concurrency, votes, revocation, isolation, interrupted commits, recovery and verification. These tests do not involve a model.
3. [TestLocalAI](../../cmd/aegis/local_ai_test.go) runs a separate agent process for each conversation, a fresh PostgreSQL database, the Go gateway, synthetic sign-in and a synthetic HTTPS ticket service. A scripted reviewer can decide only the expected pending call in its own scenario. The client polls through the normal agent endpoint. A local pipe synchronizes decisions and fault injection, including a policy change before resume.

The model proposes calls at temperature zero. The agent constrains those proposals to the current question and verifies the ticket version before requesting a close. It formats the terminal answer from the gateway result. The suite checks the answer, proposed arguments, final call state, target requests and effects, selected privacy markers and the signed ledger. Clock tests advance fixture timestamps. The fault cases distinguish a lost target reply from a lost gateway reply.

## Focused checks

```powershell
python -IB -m unittest discover -s tests/ai
go test ./cmd/aegis -count=1 -run '^(TestConcurrentResume|TestReviewTimes|TestLostWrite)$'
$env:AEGIS_LOCAL_AI = '1'
try {
    go test ./cmd/aegis -count=1 -parallel=1 -timeout 30m -v -run '^TestLocalAI$/^deny$'
} finally {
    Remove-Item Env:AEGIS_LOCAL_AI
}
```

Use `-run '^TestLocalAI$'` for every live case. Ordinary Go tests skip inference. Use a trusted local model endpoint. The lab is synthetic and the local model server's own logging policy is outside this suite.

## Live GitHub issue check

This check is separate from `run.py`. It sends four public GET requests to GitHub and runs four local Qwen conversations. It requires the same model, Python, Go and Docker as the ticket suite. Run it from the repository root.

```powershell
$env:AEGIS_GITHUB_QWEN = "1"
$env:AEGIS_GITHUB_EXPECT_STATE = "closed"
try {
    go test ./cmd/aegis -count=1 -timeout 10m -v -run '^TestLocalAIGitHub$'
} finally {
    Remove-Item Env:AEGIS_GITHUB_QWEN, Env:AEGIS_GITHUB_EXPECT_STATE
}
```

The [test agent](github_issue.py) accepts one exact lookup per question. It sends Qwen only a normalized outcome for the second turn, with tools disabled. The [test gateway](../../cmd/aegis/github_live_test.go) uses a temporary TLS relay that accepts only GET for [the synthetic issue](https://github.com/Bol-F/Aegis/issues/6) and one missing number in the same repository. It checks for the marker in the upstream response and forwards the response body to the connector. The relay sends no credentials to GitHub. It neither reopens nor edits the issue.

For direct authenticated verification, use `TestRealIssue` with `AEGIS_GITHUB_ISSUE` and `AEGIS_GITHUB_TOKEN_FILE` set together. The file must hold a dedicated read-only credential as described in [Operations](../../docs/OPERATIONS.md#read-github-issues). An optional `AEGIS_GITHUB_EXPECT_STATE` pins the expected state. Run `go test ./cmd/aegis -count=1 -v -run '^TestRealIssue$'` and check for an explicit pass. With neither setting the live check skips. The [GitHub workflow](../../.github/workflows/github-issue.yml) uses a job token for this check. No model runs in the workflow.

## Interactive agent

For a **separate** interactive ticket lab with `lab-tickets` on port 9380, run `python -IB cmd/localagent/agent.py`. The default credential file is `~/.aegis-try/llm-bot.token`. Use `--token-file` to supply another private file. Never put a token on the command line. Interactive requests can change lab tickets when approved.

For status, try `Check INC-1042 and INC-1043.` For a write, use `Close INC-1042 as resolved.` or `Close INC-1042 as a duplicate.` A check may precede a single explicit close in the same turn. Each turn stands alone. The client requests clarification for pronouns, multiple closes and unsupported commands. It accepts up to four distinct tickets, uses a narrow English command grammar and does not act as a general chat assistant.

Only enforcement can authorize a write. The client-side checks are additional safeguards. A missing result after a resume requires investigation in Aegis before taking any further action.
