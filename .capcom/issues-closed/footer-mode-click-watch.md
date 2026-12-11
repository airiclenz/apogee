---
title: A footer mode click while watching opens the picker instead of refusing at the click
status: done
type: bug
priority: 4
labels: [tui]
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-11T09:20:20Z
reason: Code fix landed in review-defects-sweep-plan item 10 (TestClickOnTheFooterMode*); the leftover layout.md gap is closed with layout-mode-click-watch.
---

Unconfirmed: found by reading code in the 2026-12-10 architecture review (docs/reviews/architecture-review-2026-12-10.html, suspected defect 9), at c0b391cd1; not reproduced.

`footerModeHit` and `handleFooterModeClick` (internal/tui/mouse.go:529-566) have no watch check, so a mode click while watching opens the mode picker, which refuses only at accept (internal/tui/picker.go:516). The git and model footer clicks refuse at the click with the flash. Also undocumented: the mode click is dead while a decision is pending, where the model click answers with a "waits until idle" note. See `footer-controls-hand-wired`.

## Acceptance

- A mode click while watching refuses at the click as the git and model clicks do, with a test

## Log

- 2026-12-10 Airic Lenz: Item 10 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27) landed: a footer mode click while watching flashes the watch line and opens no picker (TestClickOnTheFooterMode*). Left open: layout.md §"And it is a control" still says a mode-marker click opens the picker with no watch clause, unlike the git and model paragraphs.
