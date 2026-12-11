---
title: A tail paint allocates its row slices at the full paint's size
status: open
type: task
priority: 3
labels: [perf]
created: 2026-12-11T20:16:06Z
---

On a tail walk (the tail-first partial paint, plan `2026-12-11 - 01 - tail-paint-bg-launch-footer-tone-plan`), `paintView` still allocates its row slices — lines, targets, cells, pads, padSeps — at the full paint's kept `rowCap` (`internal/tui/render.go:546`, `paintCache.rowCap` at `internal/tui/paintcache.go:492`), though it lays only the tail window. Item 12's measurements show it: resize B/op grows with the session (0.79 MB at N=48, 1.23 MB at N=300, 2.28 MB at N=900) while the first frame's time barely moves.

(The other half of the original finding — an uncacheable tail block drawn twice, once by `tailStart` to count its rows and again when laid — cannot arise today: only the startup entry is uncacheable and it sits at the head.)

## Why

The tail paint exists so a repaint costs what is on screen, not what the session holds; an allocation sized by the whole session undoes part of that on the slow boxes apogee targets.

## Acceptance

- A tail walk sizes its row slices by the tail it lays, not the full paint's rowCap, and a full paint keeps its current sizing
- BenchmarkPerfAuditBlocks resize B/op no longer grows with N between N=300 and N=900, and every golden frame stays byte-equal
