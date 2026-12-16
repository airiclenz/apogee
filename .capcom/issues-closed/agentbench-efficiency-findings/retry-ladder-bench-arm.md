---
title: "apogee-sim bench arm: empty-retry-ladder and the widened recovery gate vs stock and Bypass (could flip the ladder on)"
status: done
type: task
priority: 1
created: 2026-12-15T09:55:28Z
closed: 2026-12-16T12:42:59Z
reason: "Measured by apogee-sim on 2026-12-16 (report in this issue). empty-retry-ladder stays off: 9 of 26 workflow-dsl-engine aborts against stock's 11, above the bar of at most half. Widened progress gate criterion met: no empty-reply fault without a recovery."
---

The empty-reply recovery plan (`docs/plans/2026-12-15 - 00 - empty-reply-recovery-plan.md`) made
two changes to empty-response recovery and added one config key. Under the hard invariant the key
ships off (`docs/manual/configuration.md`, "The ship-off keys"; the precedent is ADR 0077's
`context-fill-notice`), and Bypass forces it off. An apogee-sim bench arm that measures it is what
could turn it on by default. This is apogee-sim work, not apogee.

What shipped:

- **Progress gate** (Floor guard, on for every model): past the first three assistant messages,
  recovery fires after a file write or at least two distinct tool calls of any tool, not only
  `read_file` reads of two paths. A model repeating one identical call still gets no recovery.
  Filed by `empty-recovery-terminal-reads`.
- **Fault clause** (on for every model): the empty-reply fault ends with whether recovery ran and
  how many retries it spent (`— empty-response recovery retried once`, `retried N times`, `had no
  retry left`, `did not fire`), so a trace tells a missed recovery from an exhausted one.
- **`empty-retry-ladder`** (ship-off key, default false): the first empty-reply retry sends the
  completion-check nudge as before. The second and third send a context-aware nudge instead: write
  the first file now with `write_file` when the conversation holds no file-mutating call and the
  tool menu offers `write_file`, otherwise make the next tool call now without planning again. Filed by `empty-recovery-gives-up`.

The benchmark is the one the parent issue describes (same server, model and pin). The key runs
against a stock arm and a Bypass run of the same build in the same bundle, so a gain or a loss can
be pinned on it. If it shows no loss against Bypass and halves the workflow-dsl-engine aborts, it
is proposed to the owner for a default-on flip; the flip itself is apogee work, decided on that
evidence.

## Acceptance

- `empty-retry-ladder` (from `empty-recovery-gives-up`): on a workflow-dsl-engine-only bundle on the same pin, with at least 26 runs per arm, the ladder arm aborts in at most half as many runs as a stock arm of the same build in the same bundle. (Runs 2 and 3 together: 20 aborts in 41 scored runs.)
- `empty-retry-ladder`: on the other four tasks, acceptance does not drop against Bypass.
- The widened progress gate (from `empty-recovery-terminal-reads`): on a bench re-run, no run faults on an empty reply without a recovery firing first; the fault clause tells the two cases apart.
- The result is recorded, and `empty-retry-ladder` is either proposed for a default-on flip with its evidence or recorded as staying off, with the reason.

## Report from apogee-sim: empty-retry-ladder and the widened recovery gate (2026-12-16)

**Agent bench, `empty-retry-ladder` and the widened recovery gate, 2026-12-15/16.** From apogee-sim
`docs/diagnostics/2026-12-16 - agentbench-retry-ladder-run.md`. Build
`v0.40.0+6097.g2fd84250c2fb`, OpenRouter `qwen/qwen4-35b-a3b` pinned to Darkbloom int4 (Run 3's
pin). Bundle A: workflow-dsl-engine, 26 scored runs per arm. Bundle B: the other four tasks, 5 runs
per arm.

- **Aborts: bar missed.** The ladder arm aborted 9 of 26 runs, stock 11 and Bypass 6. The bar was
  at most half of stock's. The ratio is 0.82 (95 % interval about 0.41 to 1.64). Stock and Bypass
  differ by more than the ladder gains over stock.
- **Direct test: no visible effect.** Of the episodes that got past retry 1, where the ladder line
  differs from the nudge, the ladder rescued 12 of 21, and stock and Bypass together 18 of 35.
  Judged by prompt growth, nearly all ladder retries sent "write the first file now"; the "make the
  next tool call" line is practically untested.
- **Other four tasks: no drop against Bypass on the mean** (0.988 against 0.980). Two tasks are
  0.007 below it, one run each. This says little: the ladder line was never sent in that bundle,
  and the tasks are at the ceiling.
- **Widened gate: criterion met.** 42 attempts ended on an empty-reply fault, and recovery had
  retried in every one (40 three times; 2 twice, after `tool-loop-breaker` used one shared retry).
  The old rule would have refused two episodes, both on event-schema-migration; both recovered and
  scored 1.0.

**Recommendation: `empty-retry-ladder` stays off.** On workflow-dsl-engine the empty reply usually
comes before the first edit and costs about 18,000 reasoning tokens each time. Preventing it looks
more promising than rewording the retry, but that is untested.

## Log

- 2026-12-16 Airic Lenz: apogee-sim posted its report (section 'Report from apogee-sim'). Ladder bar missed: 9 of 26 aborts against stock's 11 and Bypass's 6; recommended to stay off. Widened gate criterion met.
