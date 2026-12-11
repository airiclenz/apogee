---
title: Each keystroke arms its own debounce tick, doubling frames while typing
status: done
type: task
priority: 3
plan: 2026-12-10 - 05 - output-redaction-and-repaint-plan.md
created: 2026-11-27T18:35:35Z
closed: 2026-12-11T07:24:10Z
reason: "Resolved by output-redaction-and-repaint-plan (archived 7a8a00403) item 8: one pending skill-hint tick per burst; TestKeystrokeBurstArmsOneSkillHintTick counts the deliveries."
---

Every keystroke schedules its own debounce tick, so typing produces about twice the frames it
needs (results doc §What stays open).

## Acceptance

- A burst of keystrokes arms at most one pending debounce tick; a test counts the frames.
