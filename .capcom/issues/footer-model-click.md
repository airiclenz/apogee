---
title: Clicking the model in the footer does nothing; it should open the model picker
status: done
type: task
priority: 3
plan: 2026-12-09 - 01 - skill-folders-and-footer-model-click-plan.md
created: 2026-12-09T16:30:31Z
closed: 2026-12-09T18:02:40Z
reason: "Resolved by plan '2026-12-09 - 01 - skill-folders-and-footer-model-click-plan' items 4-6 (archived at 7077ef21b): footer model segment click opens the /model picker via one shared hit predicate for click and pointer shape, gated with /model's notes, driven e2e tests, layout.md/commands.md/README updated."
---

Clicking the model name in the footer (the status bar row `host ✦ model ✦ effort ✦ …`) does nothing. Two footer segments already answer a click: the mode marker opens the mode picker (`handleFooterModeClick` / `footerModeHit`), and the git segment opens the git actions picker (`handleFooterGitClick` / `footerGitHit`). Both are in `internal/tui/mouse.go`.

Wanted: a click anywhere on the model segment opens the same model picker that bare `/model` opens. It goes through the one opener the verb uses (`runModelCommand(nil)` in `internal/tui/picker.go`), so it picks the same offering: Launch profiles when a launcher is wired, otherwise the models the server advertises. A click that `/model` would refuse (`modelSwitchBlocked`, a running Turn, no servers) answers with the same note `/model` gives and opens nothing.

Follow the existing pattern:

- A `footerModelHit` predicate, checked both by the click handler and by the pointer-shape classifier (`pointershape.go`), so the model segment shows a pointer only where a click works.
- Geometry comes from the span the painter drew (a `footerModelSpan` like `footerModeSpan` / `footerGitSpan`), so an elided model name stays clickable on every cell it shows, and a footer too narrow to show the segment names nothing.
- The click is refused (no picker, no pointer) when it would put up a modal nobody can answer: a picker already open, the `/sessions` browser, the `/settings` pane, or the errored state. See `footerModeHit`'s comment for the reasoning.

## Why

The footer already opens the mode and git pickers on a click; the model segment, which looks just as actionable, silently ignores it.

## Acceptance

- A click on any shown cell of the footer's model segment opens the same picker bare /model opens, for both the launcher-profile and the advertised-model offerings
- Where /model would refuse, the click shows the same note and opens nothing
- The pointer shape over the segment matches whether a click there acts (one shared predicate)
- Driven tuitest e2e tests cover the click opening the picker and a gated click opening nothing
- docs/manual and layout.md (or docs/layout/) mention the clickable model segment alongside the mode and git ones
