---
title: "Benchmark efficiency findings: apogee takes more turns and tokens than pi for the same outcome"
status: open
type: epic
priority: 2
standing: true
created: 2026-12-11T05:15:52Z
---

Efficiency findings from a head-to-head benchmark of coding agents on one local model (described
below). apogee reaches the same outcomes as pi but takes more turns and more generated tokens to
get there. The children of this issue are observations; a child is opened only when the evidence
shows it is worth changing.

## The benchmark

Each agent runs stock and headless in a fresh Linux container per run: apogee as
`apogee headless --format json --mode auto --no-save`, confined, with only the web tools disabled;
pi 0.79.8; Claude Code 2.1.341; and in the second run opencode 1.19.6. All use the same server:
Splash on an Apple-silicon Mac serving Qwen4-35B-A3B (35B MoE, about 3B active, a reasoning model,
UD-IQ4_XS, 196,608-token context). A logging proxy records each request's latency and tokens and
strips sampling parameters, so every agent gets the server's defaults. Each task is a small seeded
repository (Go, JavaScript or Python) with a written request. A hidden acceptance test suite the
agent never sees scores the finished workspace as the fraction of checks passed. 45-minute wall
limit per run.

## Run 1 (2026-12-10/11): 24 tasks × 3 repetitions, apogee v0.38.1 (`c0b391cd1`)

| per run (72 runs each) | apogee | pi |
|---|---|---|
| wall time | 77.5 s | 56.7 s |
| model time | 73.7 s | 53.1 s |
| requests | 9.3 | 7.1 |
| completion tokens | 3,868 | 2,772 |
| latency per request | 7.8 s | 7.3 s |
| tool calls / tool errors (all runs) | 839 / 92 | 579 / 48 |

Every agent passed in full on 23 of 24 tasks, so this run showed the cost of apogee's extra turns
but not whether they buy correctness.

## Run 2 (2026-12-11/12): 32 tasks × 3 repetitions, harder tasks added, same apogee build

380 of 384 runs completed. Mean acceptance over 95 paired runs: Claude Code 0.982, apogee 0.978,
pi 0.954, opencode 0.889.

| per run | apogee | pi |
|---|---|---|
| wall s, mean (median) | 286 (69) | 125 (58) |
| requests | 16.1 | 8.8 |
| prompt tokens | 412k | 93k |
| completion tokens | 14.5k | 6.1k |
| time outside the model | 5 s | 5 s |

- On the 27 tasks every agent solved fully, apogee took 10% longer than pi.
- On the 5 hard tasks it took 3.3× longer and scored higher: 0.847 against 0.691.
- Almost all of the extra time is token generation (about 19 ms per output token on this server),
  not tool execution or prompt processing.

**The answer to this issue's question.** apogee's extra work on hard tasks buys correctness
through one thing: it never ends a run on a reasoning-only reply. pi does, and lost 3 hard runs
badly that way. Where pi did not quit, it matched apogee within 0.04 at a third of the time
(n = 14 pairs). The cost of that recovery and the remaining verification depth are filed:

- `reasoning-only-retry-replans`: the retry discards the reasoning and replans; both timeouts, 31%
  of the time gap.
- `system-message-cache-break`: system-message changes force the server to re-process the
  conversation.
- `failfast-exit-status-idioms`: `set -e` stops `cmd; echo $?` lines.
- `verification-depth-hard-tasks` (child, parked): verification depth for the same score.

Children, re-read against run 2:
- `run-tests-markerless-projects`: confirmed again; opened.
- `git-tools-without-repo`: confirmed again; opened.
- `batched-exploration`: confirmed, small; stays parked.
- `scratch-dir-friction`: small in run 2; stays parked.

Pull a parked child forward only when the owner decides to.
