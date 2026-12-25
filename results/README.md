# Results

One JSON line per scored run.

- `final.jsonl`: the runs behind the published numbers. Agent frozen at tag `eval-freeze-1`.
- `interrupted-by-sleep.jsonl`: six Sonnet agent runs from 2026-12-24 that ended `out_of_time` after 4 to 22 seconds of
  work, because the laptop slept and the time limit counts wall-clock time. They were set aside and repeated once under
  the label `freeze1-awake`, with idle sleep blocked. The rule was that error in that session, not the answer: every
  other run was kept, right or wrong.
- `scale-15.jsonl`, `scale-30.jsonl`: the same incidents with 15 and 30 generated services added.

## Answer key changed after the runs

An audit found the key rejected fixes that work. Three attempts each on live shops, needing 40 clear seconds:
`max_in_flight` 24 and 32 (inc-08) and `payments_max_attempts` 2 (inc-07) all worked every time. Doing nothing in inc-08
failed every time. Those values are now accepted. Backoff of 200 ms (inc-07) was tested and is still wrong.

This changes the "right fix" column only, never "solved". Haiku: agent 30 to 32 of 36, baseline 28 to 30. The files keep
the original scores; `oncall report` and `oncall export` apply the current key.

## What the scores don't show

- The incidents are staged and clear-cut. A keyword rule written after reading the logs got service and cause right on
  all 12, so these scores say little about real outages.
- No run ever failed the evidence check, wrong answers included. It proves the citations are real and relevant, not that
  they prove the cause.
- There are only 4 held-out incidents. The agent's lead there comes from two of them.
- Wrong inc-12 answers described the failing cache correctly, then picked "lock contention" from the cause list.
- Times were measured with up to 6 runs at once.
