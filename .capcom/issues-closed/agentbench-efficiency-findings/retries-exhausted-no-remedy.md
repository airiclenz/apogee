---
title: Nothing is tried once the retries after empty replies run out
status: done
type: task
priority: 2
created: 2026-12-19T13:30:33Z
closed: 2026-12-26T14:25:38Z
reason: "Resolved by reasoning-stall-recovery. The effort comparison's main run was dropped by the owner; in the replay low effort stalled as often as high (5 of 10 each). The remedy the owner chose, reasoning off after a stall, is built as the key reasoning-off-after-stall; scripted tests pass. Bench: 0.750 against stock's 0.074 on Qwen4-35B-A3B (p = 0.0002, apogee-sim run 20261220-210443); open on Qwen3.8-27B (0.139 against 0.046, p = 0.128, run 20261221-214649). The key is off by default, so a stock run still ends once its retries run out; the decision on the default stays with reasoning-stall-recovery."
---

When a model answers with reasoning only (no text, no tool call), apogee retries up to three times. If every retry comes back empty too, the run ends with nothing written, and nothing else is tried.

## Why

It is the largest measured loss on the agent bench: 66 of 234 hosted runs on `workflow-dsl-engine` (all apogee arms, Qwen4-35B-A3B at 4 bit) ended without an edit, and 77 of the 78 hosted apogee runs without an edit had already been retried. The first retry recovers 57 % of episodes, the second 31 %, the third 9 %. Two changes to the retry's text brought no gain. Source: `docs/reviews/retrospective-2026-12-19.md`.

## Direction

Undecided. Wait for the comparison of reasoning effort low against high (apogee-sim `agentbench-effort-arm`). If low effort stalls less, the candidate is to send the later retries at lower effort. No third change to the retry's wording.

## Acceptance

- The effort comparison's result is logged here, and the owner has decided on a remedy or on none.
- If one is chosen: a scripted run of empty replies shows it, and its bench result is named here.

## Log

- 2026-12-19 Airic Lenz: Still waiting for agentbench-effort-arm, which has not run (owner, 2026-12-19: no plan before its result). For the candidate remedy (later retries at lower effort): the hosted bench proxy sets one reasoning effort on every OpenAI-wire request of an arm (apogee-sim internal/agentbench/proxy_hosted.go, hostedSetFields), so it would overwrite an effort apogee lowers only on retries. Measuring that remedy needs a proxy change first.
- 2026-12-20 Airic Lenz: The effort comparison's main run was dropped by the owner on 2026-12-20. Low effort stalled as often as high (5 of 10 replayed replies each), so later retries at lower effort are no candidate. Reasoning off stalled in 0 of 10, and 0 of 10 on the retry against 4 (p = 0.087). The owner chose a remedy: reasoning off after a stall until a file is written, filed as reasoning-stall-recovery. Source: apogee-sim docs/diagnostics/2026-12-20 - stall-local-replay.md.
