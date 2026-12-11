---
title: "Each clickable footer control is five hand-written pieces with its own gates (architecture review 2026-12-10 #7)"
status: done
type: task
priority: 3
labels: [architecture, tui]
plan: 2026-12-11 - 00 - architecture-review-1210-cleanup-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-11T23:06:50Z
reason: "Pursued as a plan: items 13-14 drive footer clicks and hover from one controls table, with docs and a mode-click driver test; resolved by plan 2026-12-11 - 00 - architecture-review-1210-cleanup-plan (archived at b9d90620e)"
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 7), read at c0b391cd1, not built or run.

The mode, git and model footer controls each have a span reader (internal/tui/model.go:4694, :4705, :4720; the git and model ones differ only in the segment id), a hit function and a handler (internal/tui/mouse.go:529-650), two dispatcher registrations (mouse.go:473-490, pointershape.go:68) and doc lines. Each hit retypes the modal gate instead of asking `modalPaneOpen()`, the lifecycle check differs (mode: `!state.live()`; git and model: `state == stateErrored`), and the openers have three shapes: mode sets `m.picker` with no watch check, git goes through `openGitActions`, model's `openModelPicker` (picker.go:515) retypes the gates `runCommand` applies (the actuation gate is now spelled at commandrun.go:425, picker.go:524, workflows.go:362). The last control (bba571ccd) touched five production files plus doc.go.

The review proposes a table of footer controls, as `paneSpecs` (internal/tui/panes.go:78) is for panes: click and hover read the row, and a click runs its verb through the command path with a do-not-queue policy, so the gates are stated once. In the spirit of ADR 0053; keeps ADR 0027.

## Acceptance

- Decided: pursued as a plan or closed as not worth it.
