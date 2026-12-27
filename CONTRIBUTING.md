# Contributing

## Set up

You need Go 1.27.5, Node 24 with pnpm 12, and Docker with Compose. The database tests start disposable containers and remove them.

## Commands

| Task | Command |
|---|---|
| Build the console and the binary | `docker build -f deploy/Dockerfile .` |
| Run it locally | `deploy/lab.ps1 up`, then `demo`, `isolation`, `verify`, `load` or `down` |
| Go tests | `go test ./...` |
| Only the import rules and the links in the documents | `go test ./tests/boundaries` |
| Console: install once | `pnpm install --frozen-lockfile` in `web/` |
| Console: types, lint and unit tests | `pnpm run check` in `web/` |
| Console: browser tests in Chromium | `pnpm run test:e2e` in `web/` |
| Console: the same in Firefox and WebKit | `pnpm run test:browsers` in `web/` |

To see the console with synthetic data and without Docker, run `pnpm exec vite build` and then `node dev/serve-build.ts` in `web/`, and open <http://localhost:4173>. The reader token chooses the person, for example `demo-operator` or `demo-reviewer`.

`cmd/demoagent` lets a model at OpenAI choose the arguments of one close, which Aegis denies. It costs money there and needs `OPENAI_API_KEY` in the environment. Send only synthetic input:

```powershell
go run ./cmd/demoagent --model <model> --token-file "$HOME/.aegis-lab/agent.token"
```

## Rules for a change

- [Development](docs/DEVELOPMENT.md) shows the folders, the allowed imports and how to add a connector or a rule.
- Released migrations, signed event formats and released tool descriptors never change. Add the next numbered file in `migrations/`. `aegis migrate` applies it once. State `-- aegis:compatible-from N` if a binary that knows only version N still works afterwards.
- A change to a trust boundary, to the authority of policies or to a delivery guarantee needs a [decision record](docs/adr/README.md) first.
- Test the allowed, the denied and the malformed case, isolation between tenants, and the matching outage or race.
- Update the affected contracts, documents and [checks](docs/TESTING.md) in the same change, and add a line to the [changelog](CHANGELOG.md).
- Never commit secrets or real data. Examples and tests are synthetic.
- A new dependency needs a reason, a license check and an entry in the [stack](docs/STACK.md).
