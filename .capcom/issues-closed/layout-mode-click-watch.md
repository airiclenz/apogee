---
title: layout.md mode-marker click omits the watch flash
status: done
type: task
priority: 3
labels: [docs]
created: 2026-12-10T21:40:58Z
closed: 2026-12-11T09:20:20Z
reason: layout.md §"And it is a control" now carries the watch clause for a mode-marker click, in the git and model paragraphs' terms.
---

layout.md §"And it is a control" (layout.md:2256) still says a click on the footer mode marker opens the four-rung mode picker and does not mention a watch. Since `footer-mode-click-watch` (commit 8d9daf50b, internal/tui/mouse.go) a mode-marker click during a read-only watch opens nothing and raises the watch's `read-only — you are watching this session; esc goes back` flash. The model paragraph (layout.md:2139) and the git paragraph (layout.md:2220) already carry that watch clause; the mode paragraph does not. Deferred out of plan `2026-12-10 - 04 - review-defects-sweep-plan`.

## Why

layout.md is the TUI rendering spec; a spec paragraph that contradicts the shipped click behaviour misleads the next change to the footer.

## Acceptance

- layout.md §"And it is a control" states that during a watch a mode-marker click opens nothing and raises the watch read-only flash, in the same terms as the git and model paragraphs
