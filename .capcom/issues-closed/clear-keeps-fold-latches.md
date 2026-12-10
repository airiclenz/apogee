---
title: /clear leaves the compaction saturation latch of the old conversation standing
status: done
type: bug
priority: 4
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-01T06:11:25Z
closed: 2026-12-10T21:58:16Z
reason: "Item 5 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27): ClearContext and restore reset the compaction latches through resetFoldLatches; TestClearContextClearsCompactionLatches pins it."
---

Found by reading code in the 2026-12-01 architecture review (docs/reviews/architecture-review-2026-12-01.html, card 6). The missing reset is plain in the code; its effect is not reproduced.

`ClearContext` (internal/agent/agent.go:2353) starts a fresh conversation and re-arms the context-fill ladder, but does not clear `compactSat`, `compactSatTokens` or `compactFailed`. `RestoreSession` does, through `turnLifecycle.restore` (internal/agent/turn.go:677), whose comment records that the same omission was a bug there.

`compactFailed` is harmless: the next Exchange opening clears it. `compactSat` clears at the next automatic-fold check, but only when `auto-compact` is on (`shouldAutoCompact`, internal/agent/compact.go:431). With `auto-compact` off and no context window known, the predictive guard (`predictiveFoldDue`, internal/agent/loop.go:1582) stays damped against the old conversation's token count, so a fold the new conversation needs is skipped until it grows past that stale mark and the emergency fold has to catch it.

## Why

A latch that judged the outgoing conversation says nothing about the new one. The two session-start paths should reset the same state.

## Acceptance

- A test latches saturation, calls `ClearContext`, and asserts all three latches are cleared
- The reset lives in one place shared by clear and restore
