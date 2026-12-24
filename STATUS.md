# STATUS

**Last updated:** 2026-12-24

## Setup
- Go 1.27, Node 22+ and Chrome (web tests). No Docker, no API key needed on this Mac: models run through the Claude Code login.
- `bin/` and `data/` (journal) are gitignored. Eval recordings come from `data/journal.db`, so don't delete it before exporting.

## Current state (paused 2026-12-24 19:20 IST: 5-hour usage limit, resets 22:20 IST)
| Item | State | Next |
|---|---|---|
| Shop, tools, loop, journal, fixes, CLI | Built; package tests passed | Full `go test -race ./...` has not been run since the last changes |
| Web UI | Built; 58 of 58 checks passed on a scratch copy with real recordings | `web/data` still has invented samples: export real ones, delete `sample-*.json`, rerun tests |
| Haiku evals | Complete, 72 runs in `results/final.jsonl` | Practice: agent 21/24, baseline 22/24. Held-out: agent 12/12, baseline 9/12. Too close to call; agent uses 4-5x the tokens |
| Sonnet evals | Partial, 10 of 24 runs, all solved | Resume |
| Scale experiment | Stopped by the limit; see `results/scale-15.jsonl` for anything saved | Resume, then write results into `docs/experiments/` against the predictions |
| Code review and eval audit | Both stopped before reporting | Run again; no findings exist yet |
| README, decision log, case study | Not written | After results |

## Resume the evals
Finished trials are skipped. The frozen incidents and answers are in `data/freeze1` (gitignored).
1. Sonnet: `bin/oncall-freeze1 eval -root data/freeze1 -data data -out results/final.jsonl -label freeze1 -split all -trials 1 -models claude-sonnet-5-6` (check flags with `-h`)
2. Scale, for N = 15 then 30: `bin/oncall-scale eval -root data/freeze1 -data data -out results/scale-N.jsonl -split all -trials 1 -parallel 5 -label freeze1 -widen N`
3. Export: `bin/oncall export -in results/final.jsonl -live-run live-b -scale 20=results/scale-15.jsonl,35=results/scale-30.jsonl`

## Waiting on Anurag
- Approve pushing to GitHub, and where to host the page (suggested: auragika.com/oncall/).
