# Results

One JSON line per scored run.

- `final.jsonl`: the runs behind the published numbers. Agent frozen at tag `eval-freeze-1`.
- `interrupted-by-sleep.jsonl`: six Sonnet agent runs from 2026-12-24 that ended `out_of_time` after 4 to 22 seconds of
  work, because the laptop slept and the time limit counts wall-clock time. They were set aside and repeated once under
  the label `freeze1-awake`, with idle sleep blocked. The rule was that error in that session, not the answer: every
  other run was kept, right or wrong.
- `scale-15.jsonl`, `scale-30.jsonl`: the same incidents with 15 and 30 generated services added.
