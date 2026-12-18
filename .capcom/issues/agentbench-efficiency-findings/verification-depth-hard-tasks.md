---
title: On hard tasks apogee verifies several times more than pi for the same score
status: parked
type: task
priority: 3
created: 2026-12-12T12:14:35Z
---

On hard tasks apogee verifies far more than pi does, and on this evidence it usually scores the
same. This is an observation for a measured experiment, not designed work.

## Evidence

From the run described below, per hard-task run, pi against apogee:
- writes: 5.3 against 18.9; apogee's include 88 scratch-file writes in total;
- test runs: 2.0 against 6.6;
- shell commands touching the scratch dir or `/tmp`: 30 against 150 in total;
- re-reads of a file that had not changed: 1 against 55 in total.

Example: `ledger-reconcile-spec` repetition 0 (Go; implement statement reconciliation from a
numbered specification). apogee spent about 110 turns on probe tests and hand-made fixtures and
scored 1.0. pi scored 1.0 in 21 turns.

Requests with over 8,000 completion tokens, mostly the model drafting whole files inside its
reasoning, were 34 for apogee and 12 for pi. Part of that is the retry behaviour filed as
`reasoning-only-retry-replans`. The rest is longer verification loops.

What drives it: the default prompt ("Verify by running… fix it and run it again",
`internal/config/defaults/prompt.txt`) and the orientation line ("put temp, probe and
test-scaffold files here", `internal/agent/prompts/orientation.txt`). pi's prompt is minimal
("Be concise") and gives no instruction to verify.

Where apogee beat pi on the hard tasks, the edge came from not quitting on a reasoning-only reply,
not from verification depth: in the 9 hard pairs where pi did not quit, pi matched apogee within
0.04. That is only n = 14 pairs, so verification may still pay off on tasks this set does not
cover.

## Why it is parked

Softening the verify instruction is a change to what the model sees, and it carries a correctness
risk. It needs an A/B on hard tasks, with and without, scored by hidden acceptance tests, before
anything ships. Unpark it when the owner decides to run that experiment.

## How this was found

A head-to-head benchmark of four coding agents on one local model. Each agent ran stock and
headless in a fresh Linux container per run: apogee v0.38.1 (commit `c0b391cd1`) as
`apogee headless --format json --mode auto --no-save`, confined (bubblewrap), with only the web
tools disabled and the session-title call off; pi 0.79.8; Claude Code 2.1.341; opencode 1.19.6.
All four talked to the same server: Splash on an Apple-silicon Mac serving Qwen4-35B-A3B
(35B MoE, about 3B active, a reasoning model, UD-IQ4_XS quantisation, 196,608-token context,
default reasoning effort medium). A logging proxy between the agents and the server recorded
every request's latency and token counts and stripped sampling parameters, so the server's
defaults applied to every agent alike.

There were 32 tasks × 3 repetitions per agent (380 of 384 runs completed; one task's third
repetition was cut short). Each task is a small seeded repository in Go, JavaScript or Python with
a written request: fix bugs, refactor, migrate an API, or implement a module from a numbered
specification. Runs had a 45-minute wall limit. When an agent finished, a hidden acceptance test
suite it never saw scored the workspace as the fraction of checks passed. Mean acceptance over
95 paired runs: Claude Code 0.982, apogee 0.978, pi 0.954, opencode 0.889. 27 of the 32 tasks
were solved fully by every agent; the differences sit on five hard tasks.

The evidence below comes from apogee's JSONL event stream (`usage`, `reaction_fired`,
`stream_reset`, `tool_call`, `tool_result` events) and the proxy's per-request records. v0.39.0
changes none of the code named here.

## Acceptance

- An A/B over hard tasks compares the current verify guidance with a lighter one, scored by hidden
  acceptance tests. The result is recorded here, with acceptance and wall time per arm.
- The guidance changes only if the lighter arm loses no acceptance.

## Log

- 2026-12-18 Airic Lenz: 2026-12-18: stays parked. spec-test-bench-arm adds a note asking for spec-derived tests and reports requests, wall time and test runs on the four easy tasks against its control; those figures are the cost this issue asks about and will be logged here.
