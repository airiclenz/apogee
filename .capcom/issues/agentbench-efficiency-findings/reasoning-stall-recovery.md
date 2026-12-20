---
title: After a reply of reasoning only, the next requests let the model fall into the same long plan again
status: active
type: task
priority: 1
created: 2026-12-20T13:29:54Z
---

On hard tasks a reasoning model sometimes spends a whole reply on reasoning and ends it with no text and no tool call (a "stall"). apogee retries with the same thinking effort, so the model can start the same long plan again. Wanted: after a stall, apogee asks for reasoning off until the model has written a file, then goes back to the user's setting. The owner chose this on 2026-12-20 and wants it built before any further test.

## Why

- **It is the largest measured loss on the agent bench:** 66 of 234 hosted runs on `workflow-dsl-engine` ended without an edit (`retries-exhausted-no-remedy`). Runs there that do not give up average 0.76 to 0.91.
- **Reasoning off stops the stall.** Replay of real apogee requests on local Splash (Qwen4-35B-A3B, IQ4_XS), 10 replies each:

| Request | Effort high, as today | Reasoning off |
|---|---|---|
| the request that stalls | 5 empty | 0 empty (p = 0.033) |
| apogee's retry of it | 4 empty | 0 empty (p = 0.087, not proven) |

- **Other settings did not help:** effort low 5 of 10 empty, Splash's strict thinking 6 of 10. Two changes to the retry's wording brought no gain on the bench.
- **One retry with reasoning off is probably not enough.** On the two prompts that stall, that retry read, planned or ran a command, but never changed a file (7 replies). With reasoning back on, the next request may stall again. That is why it stays off until a file is written.

Source: apogee-sim `docs/diagnostics/2026-12-20 - stall-local-replay.md`.

## Wanted behaviour

1. **Starts** when a reply has reasoning but no visible text and no tool call, whether it ended by itself (`stop`) or at the output cap (`length`). It covers both retries apogee has: the one re-send after a capped reply, and the empty-response recovery.
2. **While it is on,** every request of this Agent asks for reasoning off, the retry included. Nothing else in the request changes.
3. **Ends** at the first file-changing tool call after the stall, or at the end of the Exchange, whichever comes first. The end of the Exchange matters for tasks that write no file. A file written before the stall does not count.
4. **A later stall** starts it again.
5. **The user's setting is never changed:** profile effort and the `/effort` override stay as they are and apply again afterwards.
6. **Only where the server can switch reasoning off.** Compaction has this check already (`offMeansOff`, `internal/agent/compact.go`): the Anthropic wire, and the `kwargs` and `reasoning` dialects. Anywhere else apogee behaves as today.
7. **Off by default,** behind its own key (proposed: `reasoning-off-after-stall`), and forced off by Bypass, like `first-write-nudge`. It may ship on only after a bench run shows a gain.

A model that never stalls sees no difference.

## Starting points in the code (at `814fea85e`)

- `internal/agent/wire.go`, `toProviderRequest`: sets `ThinkingEffort` from `resolvedEffort()`.
- `internal/agent/loop.go`, `respondAndReview`: the cap retry (`isCappedReasoningOnly`, `t.capRetrySpent`) and the recovery retries (`t.emptyRetries`).
- `internal/agent/loop.go`, `latchFirstWrite`, and `floor.HasFileMutatingCall`: what counts as a file-changing call. The latch `wroteFile` itself does not fit: it looks at the whole conversation and never clears.
- `first-write-nudge` shows every place a key that ships off has to be wired.

## To settle in the plan

- **A decision record.** [ADR 0050](.capcom/knowledge/decisions/adr-0050.md) makes thinking effort the user's configuration, with nothing sent unasked. Here the engine overrides it for a while, so the record needs an amendment.
- **Files written through the terminal** do not count as file-changing calls today. Decide whether that is acceptable, since reasoning would then stay off until the Exchange ends.
- **What the user sees.** The footer shows the resolved effort; it should not claim "high" while reasoning is off.
- **Sub-agents:** each Agent keeps its own state. Check that a child on another server uses that server's dialect.
- **Splash:** the replay sent top-level `reasoning_effort: none`. Check that the form apogee sends for "off" also works there.

## Not part of this issue

- Cutting a long reasoning stream early: `runaway-reasoning-cut`, a possible later step.
- A third change to the retry's wording.
- The bench arm. apogee-sim's hosted proxy overwrites the effort of every request today and must let this one through first.

## Risks

- **Code quality with reasoning off is not measured here.** The bench must compare score and time-outs, not only stalls: stalls will fall almost by construction.
- **Many small turns.** With reasoning off all the time, one hosted smoke run took 380 turns (apogee-sim run `20261220-060644`), though all 10 runs scored 1.000.
- **Models that must reason** gain nothing.

## Acceptance

- With the key on, a scripted run shows it for both endings (`stop` and `length`): stall, then requests with reasoning off, then the user's effort again after the first file-changing call.
- Scripted runs also show: it ends with the Exchange when no file is written; a file written before the stall does not end it; a second stall starts it again.
- With the key off, under Bypass, or on a server that cannot switch reasoning off, the requests are byte-identical to today's.
- The profile's effort and the `/effort` override are unchanged afterwards.
- The manual, the `CHANGELOG.md` and the decision record are updated.
- A bench run against stock is filed in apogee-sim and named here, and the owner has decided whether the key ships on.

## Log

- 2026-12-20 Airic Lenz: Built behind the ship-off key reasoning-off-after-stall (default false); ADR 0050 and 0046 amended 2026-12-20. Every acceptance point but the bench run is met and tested. Open: (1) the bench run in apogee-sim and the owner's decision on the default. (2) Whether Splash honours chat_template_kwargs enable_thinking false: the replay used a top-level reasoning_effort none, and the server was not reachable from the Pi. Check this before the bench. (3) For the bench: a proxy that hides /props makes the key do nothing unless the servers: entry sets effort-dialect: kwargs. Check that the first request after a stall really carries the off rung.
