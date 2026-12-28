---
title: The side panel's context gauge leaves its empty section unpainted, and stays narrow whatever the space
status: done
type: bug
priority: 2
labels: [tui, side-panel]
plan: 2026-12-28 - 00 - context-gauge-paint-width-plan.md
created: 2026-12-16T14:40:44Z
closed: 2026-12-28T11:52:51Z
reason: "Resolved by plan 2026-12-28 - 00 - context-gauge-paint-width-plan.md, archived in 83b3cbeb5: the side panel's context bar has its own full-width row over a painted track, coloured by system, tools and history"
---

The context-usage gauge in the side panel (spec: `docs/layout/side-panel-layout.md`) has two problems, one a defect and one a wanted improvement.

**Defect.** The bar paints a background only for its filled section. The empty remainder is left unpainted, so the track does not read as a bar of fixed length and the fill has nothing to measure against.

**Wanted improvement.** Draw the gauge wider, sized to the width the panel has, and colour it by the context types that make up the fill (one colour per type, so the bar shows where the window goes, not only how full it is).

The improvement needs a design (grill) session before work starts: which context types to show and how to split them, the colours (in both themes), the width rule and its minimum and maximum, how it degrades in a narrow panel, whether the status-line gauge and `/usage` follow, and the spec change in `docs/layout/side-panel-layout.md`.

## Why

The empty section is a visible rendering defect. A wider, typed gauge would let the user see what fills the context window, not only how much of it is used.

## Acceptance

- The empty section of the side-panel gauge paints its track background, pinned by a frame test
- A grill session has settled the wider, typed gauge, and its decisions are recorded in this issue or in a plan
- The settled gauge renders as `docs/layout/side-panel-layout.md` specifies, and the spec is updated to match

## Log

- 2026-12-28 Airic Lenz: 2026-12-28: the design questions are settled by the owner and recorded in the plan: the bar on a row of its own at the panel's full text width, over a painted track; three types (system, tools, history); two new scheme roles, gauge-system and gauge-tools; side panel only, so the status line's gauge and /usage stay as they are. Not built yet.
