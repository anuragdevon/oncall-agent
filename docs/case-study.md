# Case study: an on-call agent, and whether it was worth building

**In one line:** I built an AI agent that investigates outages, measured it against a single prompt, and found that the
simple option was just as good until the system got big.

## The problem
An alert says what hurts, not why. Finding the cause means moving between logs, metrics, recent deploys and config. I
wanted to know whether an AI agent can do that reliably, and whether it beats simply pasting everything into one prompt.

## What I built
A demo shop of real processes with 12 ways to break, and an agent in Go that investigates it. The interesting parts are
the ones around the model: a journal that lets it resume after a crash, approval for every fix, and scoring that no model
takes part in.

## What I found
On five services, both solved about nine in ten runs, and the single prompt cost about a quarter as much. The agent did
not win.

So I asked when it would. With 35 services the agent cost about a fifth of the single prompt, because it reads only what
it needs. Accuracy stayed too close to call.

## What went wrong, and what I changed
- **"Recovered" was too easy.** A service that crashes every 25 seconds looks healthy in between. In a simulation, my
  first check could be fooled by a fix that did nothing. It now needs 40 clear seconds.
- **An approval could reach the wrong system.** Approve on one shop, crash, point it at another, and the fix could run twice.
  Approvals now name the system and the exact change, and the target enforces them.
- **My answer key was wrong.** It rejected fixes that worked when I tried them on a live shop.
- **My cost comparison was unfair.** The tool I used added a caching surcharge to the single prompt, making it look
  about twice as expensive as it should. Fixing that moved the result against the agent.
- **My laptop fell asleep** and six runs timed out. I repeated them and kept the originals.

## What I'd tell a team
Start with one good prompt and measure it. Move to an agent when the evidence no longer fits cheaply in one prompt, and
spend the effort on recovery, approvals and honest scoring rather than on the prompt.

## What it doesn't prove
Twelve staged incidents say little about real outages. The next step would be harder incidents, with several plausible
culprits at once.
