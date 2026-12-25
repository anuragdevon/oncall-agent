# Decision log

Why the system is built this way, including what went wrong.

**1. Write our own agent loop.** The model only picks the next action; Go decides what is allowed, records it and
runs it. A framework would have been quicker, but would have hidden the parts worth showing: budgets, recovery and
control over side effects.

**2. Keep a journal, not a saved memory.** Every step is written to SQLite before it starts and after it ends. After
a `kill -9`, the state is rebuilt from the journal. A time-limited lease stops two processes working on one run.

**3. Promise at-least-once, not exactly-once.** If a process dies after calling the model and before saving the
answer, that call is repeated. For fixes, each request carries an idempotency key that the shop honours, so a repeat
has no second effect. A target that ignored such keys would not get that protection.

**4. A person approves the exact change.** The agent can only suggest one of a few typed actions. A review showed that
binding approval to the action alone wasn't enough: "roll back" means something else after the next release, and the same
approval could run on a second shop. It now covers one system and one change, and the target refuses anything else.

**5. Freeze the evidence.** Each incident is a real run of the demo shop, recorded once. Every system sees the same
logs and metrics, so results can be repeated without the shop.

**6. Let code do the marking.** A run is solved only if the service, the cause and the cited evidence are all right.
No model judges another. The cost: causes must come from a fixed list, so a right idea in other words doesn't count.

**7. Compare with one plain prompt.** The baseline gets a full overview and the same method hints in a single call.
Without it, the agent's score would have looked impressive and meant little: on this small shop the baseline comes
close for a fraction of the tokens.

**8. Fix unfair questions before freezing, then stop.** A trial round on practice incidents showed two that weren't
fair, including one whose right fix could not be worked out from the evidence. Both were corrected, then the agent
and incidents were frozen (`eval-freeze-1`).

**9. Predict before measuring.** The larger-system experiment was designed after seeing the baseline do well. Its
predictions were committed before any run.

**10. Say when a run was spoiled.** The laptop slept during six Sonnet runs and used up their time limit. They were
repeated, and the originals kept in `results/interrupted-by-sleep.jsonl`. The lesson for the design: a wall-clock
limit can't tell a slow agent from a sleeping computer.

Working time is now counted from the measured length of calls instead.

**11. "Recovered" must last 40 seconds.** Two good checks in a row looked careful, but a service that leaks memory and
restarts every 25 seconds or so passes that easily. If the alert had already cleared before the fix, the result says so.

**12. Correct the answer key in the open.** It rejected fixes that worked on a live shop. Only values proven there were
added, the original scores are kept, and "solved" was not affected.

**13. Price each side fairly.** Claude Code adds a caching surcharge that a one-prompt baseline wouldn't pay, so the
baseline is priced at the plain rate. This made the agent look worse, and is right.

**14. Leave some gaps, and say so.** Passing the worker's fence to the shop and cleaning up a model call orphaned by
`kill -9` would add machinery to a demo target. Both are listed as known limits.

**15. Make the page static.** It replays recordings, makes no model calls and has no server, so sharing it costs
nothing and exposes nothing.
