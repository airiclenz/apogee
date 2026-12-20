---
title: A runaway reasoning reply runs to the output cap, about ten minutes on a local server, before apogee reacts
status: open
type: task
priority: 3
deps: [reasoning-stall-recovery]
created: 2026-12-20T13:31:27Z
---

When a reasoning model starts to plan the whole solution in its thoughts, apogee waits until the reply ends by itself or reaches the output cap. Only then can it react. Possible later step: apogee watches the reasoning as it streams, cuts the reply after a set length, and goes on as `reasoning-stall-recovery` does after a stall.

**Optional.** Do this only if `reasoning-stall-recovery` is measured on the bench and stalls still cost much time or still end runs. Otherwise close it as dropped.

## Why

- **Time.** 17 of 20 stalled replies in a local replay (Splash, Qwen4-35B-A3B, IQ4_XS) ran to the cap of 32,768 tokens, 9 to 11 minutes each. By the speed measured there, a cut at 15,000 tokens would save about 5 minutes per such stall, a cut at 8,000 about 7.
- **Long reasoning seldom pays off there.** In the same replay 20 of 25 replies with long reasoning (over 50,000 characters) ended empty; none of the 15 short ones did.
- **The hosted bench agrees.** In apogee-sim run `20261216-155533` 126 of 164 replies over 15,000 tokens were empty, against 17 of 9,356 shorter ones.
- **A budget on the server had the wanted effect.** With Splash's `thinking_token_budget` of 8,192 tokens 0 of 10 replies were empty, against 5 of 10. But that field exists only on some servers. A cut made by apogee needs only streamed reasoning.

Sources: apogee-sim `docs/diagnostics/2026-12-20 - stall-local-replay.md` and the bundle named above.

## Direction (not designed)

- Count the reasoning of the running reply while it has no visible text and no tool call. Past the limit, end the request and treat the reply as a stall.
- Then `reasoning-stall-recovery` takes over: reasoning off until a file is written.
- Off by default behind its own key, and off under Bypass, until a bench run shows a gain.

## To settle first

- **The owner's decision on a numeric limit.** [ADR 0050](.capcom/knowledge/decisions/adr-0050.md) keeps thinking effort a named level and turned down llama.cpp's `--reasoning-budget` flag. `reasoning-only-first-reply` read that as ruling out token budgets. A cut on apogee's side sends no budget, but it is a numeric limit all the same.
- **The limit itself, and for which models.** A strong model may reason long and well. One fixed number for all models could make them worse, which apogee must never do.
- **Servers where reasoning cannot be switched off.** A cut without that only starts the same plan again, so it should probably not act there.
- **Servers that do not stream reasoning.** Nothing to count, so nothing changes there.
- **Cost.** Check whether a hosted provider stops generating and billing when the request is ended.

## Risks

- **It throws away good work.** 5 of the 25 long replies in the replay did act, after 11,000 to 31,500 tokens. On the hosted run 38 of the 164 long ones did.
- The cut reasoning is lost. An earlier key that sent its tail back with the retry (`retry-carries-reasoning`) showed no gain and was removed.

## Acceptance

- The bench result of `reasoning-stall-recovery` is named here, and the owner has decided to build this or to drop it.
- If built: a scripted stream shows the cut at the limit and the requests after it. A reply that shows text or a tool call before the limit is never cut. With the key off the requests and events are as before.
- If built: a bench run compares score, stalls and time against `reasoning-stall-recovery` alone, with at least one model that reasons long and well.
