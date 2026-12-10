---
title: Folding the task list or Tools block while watching leaves the parked session's fold stale
status: done
type: bug
priority: 4
labels: [tui]
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-01T07:54:35Z
closed: 2026-12-10T21:58:17Z
reason: "Item 8 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27): leaving a watch re-applies the moved fold preferences to the own transcript; driven Model tests cover both folds."
---

Unconfirmed: found by reading code during the 2026-12-01 watch-mode design session; not reproduced.

While a TUI watches another session, a click or ⏎ on a task-list card (`toggleTaskListFold`, internal/tui/settingsapply.go:624) or on a large Tools umbrella header (`toggleToolsFold`, internal/tui/settingsapply.go:648; internal/tui/blockfold.go:130) is not refused. It writes the viewer's preference (`ui.task-list-open`, `ui.tools-open`) through the Settings host, flips `m.opts.UI`, and sweeps `m.transcript` — which is the watched session's transcript. The watcher's own transcript is parked and is not swept, and leaving the watch only swaps the views back (`leaveWatch`, internal/tui/watch.go:388). So after esc the watcher's own session should still show the old fold state although the preference says otherwise. No watch test covers either toggle.

The side-panel width and section fold are deliberately allowed while watching and are pinned by tests; these two are allowed without one.

## Why

A preference the user just changed should hold in the session they return to.

## Acceptance

- A driven test toggles each fold while watching, leaves the watch, and asserts the watcher's own transcript follows the preference
- Or the two toggles are refused while watching like the panel pin, and a test pins that
