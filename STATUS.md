# STATUS

**Last updated:** 2026-12-24

## Setup
- Go 1.27, Node 22+ and Chrome (web tests). No Docker, no API key needed on this Mac: models run through the Claude Code login.
- `bin/` and `data/` (journal) are gitignored. Eval recordings come from `data/journal.db`, so don't delete it before exporting.

## Current state
| Item | State | Next |
|---|---|---|
| Shop, tools, loop, journal, fixes, CLI | Built, tests pass | Apply review findings |
| Web UI | Built, 58 of 58 checks pass on a scratch copy with real recordings | Export final recordings into `web/data`, delete `sample-*.json` |
| Main evals (`eval-freeze-1`) | Running into `results/final.jsonl`: Haiku x3, Sonnet x1 | `oncall report` |
| Scale experiment | Queued into `results/scale-15.jsonl` and `scale-30.jsonl` | Write results into `docs/experiments/` |
| Code review and eval audit | Running | Fix real findings |
| README, decision log, case study | Not written | After results |

If evals stop at a usage limit, run the same `oncall eval` command again: finished trials are skipped.

## Waiting on Anurag
- Approve pushing to GitHub, and where to host the page (suggested: auragika.com/oncall/).
