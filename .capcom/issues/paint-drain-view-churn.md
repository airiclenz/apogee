---
title: Draining a partial paint renders a full View per chunk
status: open
type: task
priority: 3
labels: [perf]
created: 2026-12-11T20:16:13Z
---

The partial-paint drain (`internal/tui/paintdrain.go`, `drainChunkBlocks = 16` at line 13, `foldPaintDrain` at line 79) sends one `paintDrainMsg` per chunk, and the program renders a full View after each. At N=900 (Pi 5, no -race) a cold repaint plus its drain takes ~357 ms in all against ~105 ms for the old one-shot full paint: ~150 drain messages, ~138 ms of Updates and ~220 ms of Views at ~1.4 ms each. The first frame is fast (5.3 ms), but the CPU spent to reach the full paint is about 3.4x the one-shot cost. Measured by item 12 of plan `2026-12-11 - 01 - tail-paint-bg-launch-footer-tone-plan` (`resize+drain` in `internal/tui/perfaudit_bench_test.go`).

## Why

On a throttled or loaded box the drain's extra CPU competes with the running Turn and the stream; most of it is Views whose frame does not change, since the drain draws rows above the visible tail.

## Acceptance

- The total time of a cold repaint plus its drain at N=900 (resize+drain) drops well below the current ~357 ms, with the first frame still the tail paint's
- The drained paint still equals a cold full render (the existing TestE2EResizeALongSessionMatchesAColdRender and paintdrain tests stay green)
