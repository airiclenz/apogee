---
title: A watched session's binding, clock and queued input live outside the session view
status: done
type: task
priority: 2
labels: [tui]
plan: 2026-12-01 - 00 - watch-view-binding-plan
created: 2026-12-01T08:25:00Z
closed: 2026-12-01T22:30:16Z
reason: Resolved by plan 2026-12-01 - 00 - watch-view-binding-plan (items 1-8, archived at b5b12786a); test-hardening follow-ups filed as watch-live-row-unbounded and watch-sweep-unrecorded-seams
---

When the TUI watches another apogee's session it swaps one value, the session view (`sessionView`, internal/tui/sessionview.go), and parks the watcher's own. Several facts that belong to the session in view are not in that value, so the code keeps a second copy for the watch and tests `m.watch.isActive` to choose between the two:

- The bound model and context window, the workspace root and its footer spelling, the git snapshot, and the journal-time clock sit on `watchState` (internal/tui/watch.go) as nine stand-in fields beside the watcher's own in `m.opts`, `m.workdir` and `m.git`.
- The quiet clock (`lastEvent`), the Inspector's attempt ring (`attempts`), the queued interjections and the deferred commands are `Model` fields, shared by the parked session and the watched one. An owner Event restamps the watched run's quiet clock, one ring takes both sessions' attempts, and backspace on an empty prompt box while watching pulls the parked session's queued row into the editor.
- Only an activity's start is timed on the journal's clock. The tok/s window, the quiet clock and a transcript entry's time are stamped with the watcher's clock when the line is folded (issue `watch-throughput-watcher-clock`).
- Each act a watch must refuse tests the watch on its own: eleven sites in ten files, and no test proves that a new command or picker is covered.

The owner ratified the design on 2026-12-01 (plan `docs/plans/2026-12-01 - 00 - watch-view-binding-plan.md`, source `docs/reviews/architecture-review-2026-12-01.html` card 1). It reopens two calls of the 2026-11-02 watch-run-projection plan: "exactly today's 23 parked fields" and "the 11 watch.isActive gates stay".

## Why

Since the 2026-11-02 plan the watched stand-ins grew from 2 to 9 fields and the `isActive` reads outside watch.go from 11 to 25, and 8 watch issues were closed, 6 of them after that plan landed. Each new watched fact costs a stand-in, a chooser and a test of the watch, and each one missed shows the watcher's fact in a watched view or lets a key reach the parked session.

## Acceptance

- The session view holds one binding group (workspace root and footer spelling, model and window override, git snapshot slot, clock) and the four session-owned fields; `watchState` holds no stand-in for any of them
- The footer, the gauge, the git status chain and the sub-agent rows read the view in place; `seatSession` leaves the binding group alone and a watch seats it whole
- A watched Turn read in one batch shows a tok/s reading over the journal's own generation window (closes `watch-throughput-watcher-clock`)
- While watching, backspace on an empty prompt box pops no queued row of the parked session, and the rows are back after esc
- Every refused act asks `watchRefusal()`; outside watch.go production code tests `m.watch.isActive` only where the read is about the watch itself
- A sweep test over `commandSpecs` and `pickerOfferings` fails when a command or picker act reaches a host seam while watching
- ADR 0103 carries the amendment `adr-0103-amend-1201`, and the glossary Note `watch-mode`, `layout.md` and the sessions manual say what the code does
- The footer while watching is unchanged: host, model, effort, mode and confinement stay the watcher's own
