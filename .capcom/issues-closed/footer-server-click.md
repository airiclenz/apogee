---
title: Clicking the server in the footer does nothing; it should open the server picker
status: done
type: task
priority: 3
labels: [tui]
plan: 2026-12-14 - 01 - snapshot-size-bound-and-footer-server-click-plan.md
created: 2026-12-14T07:48:29Z
closed: 2026-12-14T10:33:22Z
reason: "Resolved by plan 2026-12-14 - 01 - snapshot-size-bound-and-footer-server-click-plan (archived d1db15d7c): footer host segment opens the bare /server picker with shared gates and pointer shape, driven e2e tests, docs updated."
---

Clicking the server name in the footer (the `host` segment of the status bar row `host ✦ model ✦ effort ✦ …`) does nothing. The model segment beside it already opens the bare `/model` picker on a click (closed issue `footer-model-click`), and the mode marker and git segment answer a click too.

Wanted: a click anywhere on the host segment opens the same server picker that bare `/server` opens, and nothing else.

The footer's clickable controls are rows of one table, `footerControls` in `internal/tui/footercontrols.go`; the model row is the pattern to copy. A new row needs:

- `span: footerSegmentCells(footerSegHost)` (segment id in `internal/tui/footerfit.go`), so an elided host name stays clickable on every cell it shows, and a footer too narrow to show the segment names nothing.
- `verb: "server"`, so the click goes through the command path a typed bare `/server` takes and meets the verb's own gates and notes (a running Turn, a pending decision, a single configured server, and so on).
- A `waitNote` for a click while `/server` cannot run now, worded like the model row's `modelSwitchBusyNote`.
- A `wired` check: the click is no target (arrow pointer, click falls through) when this host has nothing for `/server` to offer.

The shared gate (`footerControlsOpen`) and the shared hit predicate (`footerControlAt`, read by both the click handler and the pointer-shape classifier) come with the table, so no per-control hit code is needed.

## Why

The host segment looks as actionable as the model segment next to it, which now opens its picker on a click; the host silently ignores the same gesture.

## Acceptance

- A click on any shown cell of the footer's host segment opens the same picker bare /server opens
- Where /server would refuse or must wait, the click shows the same note and opens nothing
- The pointer shape over the segment matches whether a click there acts (the shared footerControlAt predicate)
- Driven tuitest e2e tests cover the click opening the picker and a gated click opening nothing
- docs/manual and layout.md (or docs/layout/) list the clickable host segment alongside the mode, git and model ones
