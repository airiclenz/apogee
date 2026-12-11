---
title: Smaller repaint costs left from audit item 11
status: done
type: task
priority: 4
plan: 2026-12-11 - 00 - repaint-speed-plan
created: 2026-11-27T18:35:35Z
closed: 2026-12-11T14:14:09Z
reason: "All three costs removed with profiles before/after: tool-group shape once per block (item 1), sized paint slices and span-painted detail tones (item 2) — repaint-speed-plan (2026-12-11 - 00), archived at 3eacfc626"
---

From the audit's item 11 (results doc §What stays open): a tool group's shape is still worked out
several times per repaint; the line slices lack capacity hints; the detail tone (`detailTone`,
`paintRowMarker`) still goes through lipgloss, about 4% of the resize profile.

## Acceptance

- Each of the three costs is removed or recorded as not worth it, with the profile before and after.
