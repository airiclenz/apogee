---
title: The side panel's tasks, sub-agents, usage and MCP sections repaint every frame
status: done
type: task
priority: 3
plan: 2026-12-11 - 00 - repaint-speed-plan
created: 2026-11-27T18:35:35Z
closed: 2026-12-11T14:14:09Z
reason: Tasks and MCP (item 8), sub-agents and usage (item 9) sections memoised on their shown inputs, each pinned by tests against a cold paint — repaint-speed-plan (2026-12-11 - 00), archived at 3eacfc626
---

Only the changed-files section is memoised (plan 07 item 6); the other four sections are
re-derived and repainted every frame (results doc §What stays open).

## Acceptance

- Each of the four sections repaints only when its inputs change; a test per section pins it.
