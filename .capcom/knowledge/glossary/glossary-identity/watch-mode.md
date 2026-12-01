---
title: "Watch mode: the TUI's read-only live view of a session another apogee runs"
---

**Watch mode**:
The TUI's read-only view of a **Live session** another apogee is running, opened from `/sessions`
(⏎ on a `● live` row) or `--resume <id>`. It paints the record's first `entries` transcript
entries, then follows the session's **Event journal**: streamed text, tool cards, read-only **Run
views**, and thinking in the **Thinking pane** only. It is not a **Driver**: it drives no loop,
holds an inert Engine, never loads, holds, saves or deletes a record and never takes a lock.
Everything it reads is untrusted and passes the TUI's escape stripping. The prompt box reads
`watching <title> · read-only · esc back`; esc returns to the session the watcher left, or to a
fresh one after `--resume`. When the owner ends, a banner says so and the view stays read-only; in
the watcher's own home ⏎ then resumes through the normal door, and a **Watched home**'s session
is never resumable. See ADR 0103.

In code, a new Msg case in `Model.fold` needs a watch route in `watchRouteOf` (view, owner or held),
and a new field `seatSession` or `resumeLoaded` writes belongs in `sessionView`, the one value
a watch parks and swaps. Two guard tests enforce this (`TestWatchIsolatesRoutesEveryFoldedMsg`,
`TestSessionViewHoldsEveryFieldTheBoundariesReset`), and choosing the route is a design decision.
Every view swap goes through `swapSessionView`, which calls `forgetPaintedFrame`, since the parked
and watched transcripts count generations apart; `TestWatchRepaintsOnEverySessionViewSwap` checks
that. Any other state the session owns belongs in `sessionView` too (its quiet clock, attempt
ring, queued interjections and deferred commands live there). A fact that says whose session the
view shows (workspace, bound model and window override, git status slot, clock) belongs in the
view's binding group (`viewBinding`), which `seatSession` leaves alone, a watch seats whole, and
`clearWatchView` carries over every repaint of one watch. A stamp that records when something
happened in the session asks the view's clock (`sessionNow`): the wall clock for the own session,
the journal line's time in a watch; a timer of the UI itself stays on the wall clock. A new human
act that reaches the engine, the session or the host asks the one read-only question
`watchRefusal()` and is covered by `TestWatchReachesNoHostThroughAnyCommandOrPicker`. (2026-10-17,
docs/plans/archived/2026-10-17 - 03 - live-session-watch-plan.md; 2026-11-03,
docs/plans/2026-11-02 - 06 - watch-run-projection-plan.md; 2026-12-01,
docs/plans/2026-12-01 - 00 - watch-view-binding-plan.md, ADR 0103's `adr-0103-amend-1201`.)
_Avoid_: "attach" (nothing is shared with the owner and nothing flows back), "spectate",
"mirror".
