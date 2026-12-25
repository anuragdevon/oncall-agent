# STATUS

**Last updated:** 2026-12-25

## Setup
- Go 1.27, Node 22+ and Chrome (web tests). No Docker, no API key needed on this Mac: models run through the Claude Code login.
- `bin/` and `data/` (journal) are gitignored. Eval recordings come from `data/journal.db`, so don't delete it before exporting.

## Current state
Finished and committed locally. Nothing is pushed or published.

| Item | State |
|---|---|
| Go code | Full `go test -race ./...` passes. Reliability review: 15 of 17 findings fixed, the other 2 are in README "Known limits". The smaller fixes (sleep, clock changes, retry-after, busy journal, Ctrl-C) have no dedicated tests yet |
| Evals | Complete: Haiku x3, Sonnet x1, scale at 20 and 35 services. Audited; limits in `results/README.md` |
| Web page | Real recordings in `web/data` (25). 100 of 100 checks pass, Chrome only |
| Docs | README, `docs/case-study.md`, `docs/decisions.md`, scale experiment |

- The agent's prompts for these results are frozen at tag `eval-freeze-1`. Reliability fixes came after it.
- Re-export: `bin/oncall export -in results/final.jsonl -live-run live-c -scale 5=results/final.jsonl,20=results/scale-15.jsonl,35=results/scale-30.jsonl` (needs `data/journal.db`)
- This Mac sleeps on battery and spoils long runs: prefix them with `caffeinate -i` and keep the lid open.

## Waiting on Anurag
- [ ] Push to GitHub (public or private?) and choose a licence; there is none yet.
- [ ] Where to host the page (suggested: auragika.com/oncall/).

## Ideas next
- Harder incidents with several plausible culprits; more held-out ones. Safari, Firefox and a real phone.
