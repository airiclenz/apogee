---
title: "apogee-sim bench arm: first-write-nudge vs stock and Bypass (could flip the nudge on)"
status: open
type: task
priority: 1
created: 2026-12-16T14:03:55Z
---

The first-write nudge plan (`docs/plans/2026-12-16 - 00 - first-write-nudge-plan.md`) added one
config key that changes what the model is sent, so under the hard invariant it ships off
(`docs/manual/configuration.md`, "The ship-off keys"; the precedent is ADR 0077's
`context-fill-notice`), and Bypass forces it off. An apogee-sim bench arm that measures it is what
could turn it on by default. This is apogee-sim work, not apogee.

What shipped:

- **`first-write-nudge`** (ship-off key, default false): until the model has written its first
  file, every request that offers `write_file` ends with a short note on its tail: "If this task
  needs new or changed files, do not plan the whole solution first: write a small first file now
  with write_file (a skeleton of the main part is enough) and build on it step by step." The note
  is gone after the first write, and the system message never changes. A sub-agent's writes count
  only for that sub-agent. Filed by `reasoning-only-first-reply`: it tries to prevent the long,
  reasoning-only first reply that ends empty, rather than recover from it.
- **`retry-carries-reasoning` is removed.** apogee now ignores the key (a config that still sets
  it loads silently). The cap retry re-sends the identical request once; empty-response recovery
  sends the completion-check nudge, or the `empty-retry-ladder` lines under that key.
- **`reaction_fired` names the retry text** (on for every model): for `empty-response-recovery`,
  `data.detail` is `nudge`, `ladder-write` or `ladder-act` (`docs/manual/headless.md`), so a trace
  no longer has to infer it from prompt-token growth. Filed by `retry-text-missing-trace`.

The benchmark is the one the 2026-12-16 retry-ladder run used (apogee-sim
`docs/diagnostics/2026-12-16 - agentbench-retry-ladder-run.md`: OpenRouter `qwen/qwen4-35b-a3b`
pinned to Darkbloom int4, or the pin in force then, named in the report). Three arms of one build
in the same bundle: stock, Bypass (`bypass: true`) and `first-write-nudge: true`, so a gain or a
loss can be pinned on the key. Bundle A is workflow-dsl-engine with at least 26 scored runs per
arm; bundle B is the other four tasks. If the key's arm shows no loss against Bypass and halves
the workflow-dsl-engine aborts against stock, it is proposed to the owner for a default-on flip;
the flip itself is apogee work, decided on that evidence.

Also in apogee-sim: retire the `apogee-retry-carries-reasoning` arm
(`internal/agentbench/agent_apogee.go`). Since this plan, apogee ignores that key, so the arm runs
stock apogee under another name.

## Acceptance

- `first-write-nudge`: on a workflow-dsl-engine-only bundle on the same pin, with at least 26
  scored runs per arm, the key's arm aborts in at most half as many runs as the stock arm of the
  same build in the same bundle. (The 2026-12-16 run: stock 11 of 26, Bypass 6 of 26.)
- `first-write-nudge`: on the other four tasks, acceptance does not drop against Bypass.
- The report counts how many requests carried the note, per arm and task (the note rides the
  request tail under the engine-note topic `first write`; no event names it), and how many runs
  still met an empty reply before their first file write (the 2026-12-16 run: 22 of 26 in every
  arm).
- apogee-sim's `apogee-retry-carries-reasoning` arm is retired.
- The result is recorded, and `first-write-nudge` is either proposed for a default-on flip with
  its evidence or recorded as staying off, with the reason.
