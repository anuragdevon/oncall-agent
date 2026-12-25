# oncall-agent

An AI agent that investigates outages. It gets one alert, reads logs, metrics, deploys and config step by step, and
names the cause with evidence. It suggests a fix, and a person must approve that exact fix before anything changes.

Written in Go, with its own agent loop. It is a portfolio project: the outages happen in a small demo shop made for it.

**See it:** `node web/tools/serve.mjs 8080`, then open http://127.0.0.1:8080/oncall/. The page replays real recorded
investigations, makes no model calls and needs no key. Start with "Explain it in 60 seconds".

## How well does it work?

Compared with **one plain prompt** that gets a full overview of the same data. Claude Haiku, 12 staged incidents, 3 runs
each:

| | Agent | One prompt |
|---|---|---|
| Solved: right service, cause and evidence | 33 of 36 | 31 of 36 |
| Right fix | 32 of 36 | 30 of 36 |
| Estimated cost per run | $0.016 | $0.004 |

**No reliable difference in accuracy, and the single prompt is cheaper.** On Sonnet, one run each, both solved 12 of 12.

So when is an agent worth it? I hid the same incidents inside larger systems:

| Services | Agent: solved, cost | One prompt: solved, cost |
|---|---|---|
| 5 | 33 of 36, $0.016 | 31 of 36, $0.004 |
| 20 | 11 of 12, $0.016 | 12 of 12, $0.010 |
| 35 | 11 of 12, $0.016 | 10 of 12, $0.084 |

The agent's cost stayed flat because it reads only what it needs. The single prompt kept growing until it crossed the
100,000-token mark, where Haiku's price per token is five times higher. Accuracy didn't clearly differ at any size.
[Predictions, results and limits](docs/experiments/2026-12-24-scale.md).

**Don't read these scores as real-world accuracy.** The incidents are staged and fairly clear-cut: a keyword rule
written with hindsight also gets all 12 causes. [What the scores do and don't show](results/README.md).

## How it works

```
alert -> agent loop -> report + suggested fix -> person approves -> fix runs -> 40 s of clear readings
             |
     logs, metrics, deploys, config (read-only)
```

- **The model only picks the next step.** Go code checks it, runs it, limits the budget and records it.
- **It survives `kill -9`.** Each step is written to a SQLite journal before and after it happens. A new process
  continues from the journal.
- **Fixes are careful.** An approval covers one fix, on one system, for one exact change such as 3.8.0 -> 3.7.3; the shop
  refuses anything else. If nobody can tell whether a fix ran, it stops and asks a person.
- **"Recovered" has to last.** The alert must stay clear for 40 seconds, because a crash-looping service looks healthy
  between crashes.
- **Scoring is plain code.** No model marks another, and an invented evidence ID fails the run.
- **The same tools work over MCP,** so another assistant can use them.

## Try it

Needs Go 1.27, and Node 22+ for the page. Models run through your own Claude Code login, or `ANTHROPIC_API_KEY` if set.
The API key route has unit tests but hasn't been run against the live API.

```
go run ./cmd/oncall investigate -incident inc-01   # investigate a recorded incident
scripts/demo.sh                                    # break a live shop, kill the agent, resume, approve, recover
go run ./cmd/oncall mcp -incident inc-01           # serve the tools over MCP
go run ./cmd/oncall report                         # print the results
go vet ./... && go test -race ./...                # tests
```

## Known limits

- Only one kind of system: a five-service shop on one computer. Extra services in the larger tests are generated.
- A model call can be repeated after a crash. A fix takes effect once only because the shop remembers its key.
- The shop's control API has no login. It accepts only local requests, but any local program can call it directly;
  approval is enforced by `oncall`, not by the shop.
- After `kill -9`, a model call already in progress may run to its end unseen.
- A stalled worker could still send a fix that was withdrawn at that moment.
- The page has been tested in Chrome only.

## More

[Case study](docs/case-study.md) · [Decision log](docs/decisions.md) · [Design](docs/design/2026-12-24-oncall-agent.md)

## Licence

[MIT](LICENSE). The bundled fonts, Inter and JetBrains Mono, are under the SIL Open Font Licence (`web/fonts/`).
