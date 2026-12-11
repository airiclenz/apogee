---
title: The blinking live star repaints the whole transcript twice a second
status: done
type: task
priority: 3
plan: 2026-12-10 - 05 - output-redaction-and-repaint-plan.md
created: 2026-11-27T18:35:35Z
closed: 2026-12-11T07:24:10Z
reason: "Resolved by output-redaction-and-repaint-plan (archived 7a8a00403) item 11: a blink flip re-lays only the live blocks; TestBlinkLaysOnlyTheLiveBlocks pins settled blocks untouched."
---

A spinner tick with a live call walks every block: 2.32 ms against 1.66 ms settled at N=300
(results doc §What stays open). Splicing only the live blocks would remove the walk.

## Acceptance

- A spinner tick re-renders only the blocks with a live call; a test pins that settled blocks are not repainted.
