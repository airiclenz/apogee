---
title: A capped reply of nearly all reasoning with a short line or a cut tool call does not start reasoning-off-after-stall
status: done
type: task
priority: 1
created: 2026-12-21T14:52:01Z
closed: 2026-12-21T15:11:16Z
reason: A capped reply that reasoned, has no intact call and showed at most 1/8 of its spend now starts reasoning-off-after-stall; tested, make check green, independently verified.
---

With `reasoning-off-after-stall` on, a reply cut at the output cap that is nearly all reasoning but carries a short line of visible text, or a tool call cut off mid-arguments, does not start the stall: the following requests, the `tool-call-repair` retry and the cap re-send included, go out with reasoning still on, and the model can fall into the same long plan again.

## Why

- **Seen on the bench.** apogee-sim smoke bundle `mlx-community-qwen3-8-27b-4bit-20261221-103203` (Qwen3.8-27B, local Splash): the arm's one stall was 32,765 tokens cut at the cap, about 98% reasoning, then ~20 tokens of text ("Now the engine itself — …:") and a `write_file` call cut mid-JSON. `tool-call-repair` retried it with reasoning on; the time limit cut the retry and ended the run. apogee-sim issue `agentbench-reasoning-off-27b`.
- **Not rare.** Across the recent local and hosted bundles, 4 of 62 capped replies had this shape (2 in stock and 1 in the arm on Qwen4-35B-A3B, bundle `local-qwen4-35b-a3b-ud-iq4-xs-20261220-210443`, arm rep 2: the miss was followed by a 30k-token reasoning reply and a time-out). 55 were reasoning only and did start the stall.
- **Cause.** `isReasoningStall` and `isCappedReasoningOnly` (`internal/agent/loop.go`) refuse any visible text or tool call, so the latch is never set for this shape.

## Wanted behaviour

With the key on, a reply also counts as a stall when it was cut at the output cap (`length`), it reasoned, it carries no intact tool call (none, or every call malformed), and its visible output — the text plus the raw arguments of the cut calls — is at most one eighth of what it spent (the share `isCappedBeforeAnswer` already uses). This also covers the opening-line re-send (`adr-0046-amend-1218`). Everything else stays: the end of the stall, the key off, Bypass, and servers where off is not off.

## Acceptance

- A scripted run with the key on shows reasoning off on the requests after a capped reply with reasoning, a short line and a `write_file` call cut mid-arguments, the `tool-call-repair` retry included, and the user's effort again after the next intact file-changing call; with the key off every request keeps the user's effort.
- The same for a capped reply with reasoning and an opening line only.
- A capped reply that is mostly text, one with an intact call, one whose cut call's raw arguments exceed one eighth of the spend, one with no reasoning, and one that ended by `stop` with text do not start it.
- The manual, the `/settings` row, the `/effort` note, the glossary, ADR 0050 and ADR 0046 amendments and `CHANGELOG.md` say so.

## Log

- 2026-12-21 Airic Lenz: 2026-12-21: built. New predicate isCappedMostlyReasoning (internal/agent/loop.go) ORed into the stall latch after the post-response checks; spend rule shared with isCappedBeforeAnswer through cappedSpend. Tests TestReasoningStall_CappedReplyThatShowedLittle (fails without the latch line: high,high,high,high) and TestReasoningStall_WhatCountsAsCappedMostlyReasoning. make check green. Independent verification passed (re-ran the tests, reverted the latch line to see them fail, own boundary checks at the 1/8 share, signed blocks, sub-agents). Docs: manual, /settings row, /effort note, glossary, adr-0050-amend-1221, adr-0046-amend-1221, CHANGELOG.
