---
title: A watched session's throughput is timed on the watcher's clock
status: done
type: bug
priority: 4
labels: [tui]
plan: 2026-12-01 - 00 - watch-view-binding-plan
created: 2026-12-01T06:11:25Z
closed: 2026-12-01T22:30:16Z
reason: "Resolved by plan 2026-12-01 - 00 - watch-view-binding-plan item 4 (archived at b5b12786a): session stamps ask the view's clock, so a watched Turn's tok/s and quiet clock use the journal's times"
---

Unconfirmed: found by reading code in the 2026-12-01 architecture review (docs/reviews/architecture-review-2026-12-01.html, card 1); not reproduced.

While a TUI watches another session, it folds that session's journal lines in batches. An activity's start time is taken from the journal line through `activityNow` (internal/tui/activity.go:413), but only at one site (:390). The generation start that the tokens-per-second reading divides by is stamped with `time.Now()` when the line is folded (internal/tui/fold.go:227 and :236), and the reading uses `time.Since` at the usage line (:287). A batch that carries a whole Turn is therefore timed over the fold, not over the generation, so the reading is missing or wrong for a watched run. The quiet clock (activity.go:399, :431) and the transcript's entry stamp (internal/tui/transcript.go:697) use the watcher's clock in the same way and should be checked alongside.

## Why

A watch should show the watched session's facts. Earlier fixes moved the total clock and the activity clock onto the journal's time (issue `watch-total-clock-origin`); these stamps were left on the watcher's.

## Acceptance

- A test folds a batch of journal lines whose times span a known generation window and asserts the throughput reading matches that window
- Each remaining `time.Now()` on the watched fold path is either moved to the line's time or has a comment saying why the watcher's clock is right there
