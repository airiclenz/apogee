---
title: "apogee-sim bench arm: first-write-nudge vs stock and Bypass (could flip the nudge on)"
status: done
type: task
priority: 1
created: 2026-12-16T14:03:55Z
closed: 2026-12-18T18:23:45Z
reason: "Acceptance met. Bundles A and B ran on 2026-12-17: aborts 2 of 27 against stock's 11 of 26, so the gain bar held; on the other four tasks 0.979 against Bypass's 0.998 (p = 0.11), so 'no drop against Bypass' was missed; the note counts were reported; apogee-sim's apogee-retry-carries-reasoning arm is retired (confirmed 2026-12-18). Recorded result: first-write-nudge stays off. It is measured again, with 40 runs a side on one build, in first-write-retry-arm."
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

## Log

- 2026-12-18 Airic Lenz: apogee-sim agent bench result, 2026-12-16/17. Write-up: apogee-sim docs/diagnostics/2026-12-17 - agentbench-first-write-run.md (the full report is at its end). Build v0.40.0+6109.gae9e125c074d, OpenRouter qwen/qwen4-35b-a3b pinned to Darkbloom int4, arms stock, Bypass and first-write-nudge in each bundle. Bundle A, workflow-dsl-engine (scored: stock 26, Bypass 27, nudge 27): aborts 11, 5, 2, so the bar (at most half of stock) is met on the count (p = 0.004 against stock, 0.42 against Bypass; ratio to stock 0.18, 95 % interval 0.04 to 0.72). In the 17 reps per arm that stage 1 did not decide: aborts 7, 4, 2 (p = 0.12 against stock). Mean acceptance 0.426, 0.632, 0.743 (+0.318 over stock against a noise floor of 0.311; +0.111 over Bypass, p = 0.26). Runs with an empty reply before the first file write 20/26, 19/27, 15/27 (p = 0.15); fresh reps 12, 11, 13 of 17, so no drop. Early episodes lost to an abort: nudge 2 of 21, stock 11 of 27 (p = 0.022), Bypass 5 of 22; rescued at the first retry 15/21, 11/27, 10/22. The note stays on the retry until the first write, so the gain looks like better recovery, not fewer empty replies (a lean, untested). Bundle B, the other four tasks x 5 runs: no aborts or timeouts in any arm; mean acceptance nudge 0.979 against Bypass 0.998 pooled, lower on three of four tasks (-0.057, -0.014, -0.007; one or two runs each, stratified permutation p = 0.11), so 'no drop against Bypass' is missed as worded, on single runs at the ceiling. Requests carrying the note: A 209 in scored attempts (262 with voided ones); B event-schema-migration 33, export-pagination-gaps 45, layered-config-loader 27, storage-promise-migration 44; none in stock or Bypass. Stock aborted more than Bypass in both workflow-dsl-engine bundles (22 of 52 against 11 of 53 pooled, p = 0.021), so half of stock is the looser contrast. Cost A 7.15 USD, B 1.17 USD. The flip decision (propose, keep off, or first separate the note on the retry from the note on the first requests) is apogee's and the owner's.
- 2026-12-18 Airic Lenz: 2026-12-18: decision on the 2026-12-17 result. first-write-nudge stays off for now: the abort bar is met (2 of 27 against stock's 11 of 26), but 'no drop against Bypass' on the four easy tasks is missed as worded (0.979 against 0.998, p = 0.11). Acceptance points 1, 3 and 5 are met, 2 is missed, 4 (apogee-sim's apogee-retry-carries-reasoning arm retired) is still to be confirmed; this issue closes when it is. Not proposed for a flip. Follow-up: the key first-write-after-empty (the same note, only from the first empty-reply retry on) and first-write-retry-arm, which re-measures both keys on 40 workflow-dsl-engine runs and 40 easy-task runs per arm.
- 2026-12-18 Airic Lenz: Acceptance point 4 confirmed: apogee-sim's apogee-retry-carries-reasoning arm is retired (gone from apogeeVariantSpecs in internal/agentbench/agent_apogee.go, with a comment saying why). Where Bundle B's five nudge runs below Bypass's task mean lost points: export-pagination-gaps rep 0 (0.714, 8 checks: it builds its own cursors, which docs/api.md forbids) and storage-promise-migration reps 0 and 4 (0.967, plugin_callback_form_refused) failed on code written after the note was gone; layered-config-loader reps 0 and 1 (0.964, r20_environment_variables) failed in the first file itself, a complete loader of about 10 KB rather than a skeleton. Stock and Bypass fail the storage check (10 of 20 and 10 of 15 hosted runs, several builds) and the layered one (2 of 20, 2 of 15) too; only the export run's set of failures is new, and it is one run.
