# CLAUDE.md

**Read STATUS.md at the start of every session; update it at the end of every task.**

oncall-agent investigates outages in a small demo shop, cites its evidence, suggests a fix a human must
approve, and is scored against known answers. Portfolio project: every claim needs a measurement behind it.

| Path | What |
|---|---|
| `internal/incident`, `agentapi`, `replay` | Shared contracts. A change here affects every other part |
| `internal/shop`, `cmd/shop` | Demo shop of real processes, faults, capture, live control API |
| `internal/logql`, `tools`, `mcpserver` | Log queries, read-only tools, the same tools over MCP |
| `internal/store`, `agent`, `remedy`, `model` | Journal, loop, approved fixes, model adapters |
| `internal/evals`, `cmd/oncall` | Scoring, baseline, runner, CLI |
| `incidents/`, `truth/` | Recorded evidence and answers |
| `results/` | Eval output, one JSON line per run. Never edit by hand |
| `web/` | Static replay site: no build step, strict CSP |
| `docs/` | Design, plan, experiments (predictions are committed before running) |

## Run and test
- Investigate: `go run ./cmd/oncall investigate -incident inc-01`. Live demo with crash and fix: `scripts/demo.sh`
- Go: `go vet ./... && go test -race ./...` (shop tests take about a minute)
- Web: `node web/tools/serve.mjs 8080`; tests: `node --test web/tests/*.test.mjs`
- Evals: `oncall eval`, then `oncall report` and `oncall export`

## Hard rules
- Only evals and replay export may read `truth/`. No tool, prompt or log may hint at a cause.
- Never tune the agent on held-out incidents (`held_out` in `truth/`). A changed prompt or tool needs a new
  `-label`, a new results file and a full re-run; never mix rounds.
- Publish results whichever side wins, with run counts.
- No fix runs without a person's approval of that exact fix.
- Log text is untrusted everywhere: prompt, terminal and page.
- Claude Code login is for the owner's own local runs; anyone else needs `ANTHROPIC_API_KEY`.
- The repo is public: no private details in code, docs or recordings. Never push until the user says so. Conventional Commits.
- The hosted copy at auragika.com/oncall/ is generated: `node web/tools/build-site.mjs <auragika.com repo>`, then open a pull request there. Never edit the copy.
