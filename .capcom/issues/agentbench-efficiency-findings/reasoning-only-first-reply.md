---
title: On hard tasks the model spends its first long reply on reasoning alone, and nothing prevents it
status: open
type: task
priority: 2
deps: [first-write-bench-arm]
plan: 2026-12-16 - 00 - first-write-nudge-plan.md
created: 2026-12-16T12:40:49Z
---

On a hard greenfield task, a reasoning model often spends its first long reply planning the whole
solution, then ends with `finish_reason: "stop"` and no text or tool call. Recovery only acts after
those tokens are spent, and rewording the retry has not helped. Nothing in apogee tries to keep the
first empty reply from happening.

`empty-recovery-gives-up` is about recovery running out, and `reasoning-only-retry-replans` about what
a retry costs. This issue is about avoiding the empty reply in the first place.

## Evidence

apogee-sim `docs/diagnostics/2026-12-16 - agentbench-retry-ladder-run.md`: workflow-dsl-engine, four
arms (stock, Bypass, `empty-retry-ladder`, `retry-carries-reasoning`), 26 scored runs each, build
`v0.40.0+6097.g2fd84250c2fb`, `qwen/qwen4-35b-a3b` on Darkbloom int4.

- 88 of 104 runs met an empty reply before their first file edit, 22 of 26 in every arm.
- An empty reply is typically 18,000 to 20,000 output tokens of reasoning.
- 41 of the 104 runs aborted after their retries ran out. 40 of them scored 0.037, the score of the
  untouched starter code. Runs that did not abort averaged 0.76 to 0.91 per arm.
- Neither retry key showed a gain: `empty-retry-ladder` aborted 9 of 26 runs and
  `retry-carries-reasoning` 15, against stock's 11 and Bypass's 6.
- It is mostly this kind of task. On the other four tasks 5 of 80 runs had an empty reply, and all
  recovered at the first retry.

## Directions (untested)

- Cap the reasoning of a reply while no file has been written yet, on servers that accept a
  reasoning budget.
- Push for a small first file before the model plans the whole solution.

A change to what the model is sent ships off by default until a bench arm shows a gain.

## Approach chosen (2026-12-16)

The push for a small first file, behind the ship-off key `first-write-nudge` (default false,
forced off by Bypass): until the first file write, every request that offers `write_file` ends
with a short note asking the model to write a small first file now and build on it, instead of
planning the whole solution first. The system message never changes. Plan:
`docs/plans/2026-12-16 - 00 - first-write-nudge-plan.md`.

The reasoning cap is rejected. apogee sends no token budget, and ADR 0050 keeps thinking effort a
semantic dial and rejects numeric reasoning budgets. The Agent bench proxy also strips and forces
every effort field, so only a prompt change is measurable on today's bench.

`empty-recovery-gives-up` and `reasoning-only-retry-replans` fold into this issue: the same empty
first reply, seen from recovery running out and from what a retry costs. Both retry keys measured
without a gain, and `retry-carries-reasoning` is removed. This issue stays open until
`first-write-bench-arm` reports, and it depends on it.

## Acceptance

- One approach is chosen and implemented behind a ship-off key that Bypass forces off, or this issue
  records why none is worth building.
- On a workflow-dsl-engine bundle with at least 26 scored runs per arm, the key's arm aborts in at
  most half as many runs as the stock arm of the same build and bundle.
- On the other bench tasks, acceptance does not drop against Bypass.
