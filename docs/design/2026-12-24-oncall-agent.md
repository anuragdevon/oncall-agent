# oncall-agent: design

Approved by Anurag on 2026-12-24.

## Intent
Given an alert, find the root cause of an incident, show the evidence and suggest a fix, with a
measured accuracy score. It is a portfolio project: it must show backend reliability and agent
engineering together, be explainable in an interview, and be easy to share.

## Goals
- An agent loop we own, in Go. The model only chooses the next step.
- Runs survive `kill -9` and resume without blindly repeating a side effect.
- Honest evals: repeatable incidents, code-based scoring, a baseline, held-out cases.
- A polished, animated web UI that replays recorded investigations and explains the system to
  someone who has never seen it. It works without a key and makes no model calls.

## Non-goals
Kubernetes, cloud integrations, multiple cooperating agents, real company data.

## Anti-goals
Claims without a measurement behind them; hiding a result because the baseline won; an animation that
gets in the way of understanding.

## Shape
demo shop + fault -> incident snapshot -> agent loop -> report + suggested fix
-> human approval -> fix on the live shop -> recheck

| Decision | Choice | Why |
|---|---|---|
| Agent loop | Own Go loop, model picks one action per step | The engineering stays visible and testable |
| Evidence | Frozen snapshot per incident | Repeatable, fair evals |
| Crash safety | SQLite log written before and after each step | Resume after `kill -9`; an unfinished fix is checked, never blindly re-applied |
| Tools | Logs, metrics, deploys, config; also over MCP | Read-only by default |
| Fixes | Rollback, restart or config change, each approved by a human | Small, safe action set |
| Scoring | Code checks service, cause and cited evidence | No model marking a model |
| Models | Claude Code login for the owner's local runs; API key for anyone else | Subscription logins are for the owner's own use |

## Evals
12 incidents, one of them a false alarm, 3 runs each, against a one-prompt baseline on the same model.
Four incidents are held out: nobody tunes against them, and they run once the agent is frozen.
Haiku runs the bulk; Sonnet runs a small comparison. Results are published whichever side wins.

## Approaches considered
1. Own loop with a pluggable model (chosen).
2. Claude Code or the Agent SDK as the loop: faster, but hides durability and control.
3. A workflow engine such as Temporal: robust, but the interesting part becomes someone else's code.

## Left to the builder
Package layout, fault details, metric names, replay file format, UI layout and motion.
