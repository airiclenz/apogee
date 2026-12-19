---
title: "apogee-sim bench arm: max-output-tokens 65536 against stock and Bypass (could lead to a proposal to raise the reply cap)"
status: parked
type: task
priority: 2
deps: [hard-task-arms-bundle]
created: 2026-12-18T17:05:49Z
---

apogee caps every reply at 32,768 tokens unless the server entry pins `max-output-tokens:`.
On the rule-deep tasks of `rule-deep-spec-findings` (Finding 3) apogee's replies hit that cap
2 times in 6 runs (a third `length` reply was a history summary cut at 4,096 tokens) and one
hit ended a run, while a rival's good runs used replies of 36,000
to 57,600 tokens on an endpoint that allows 65,536. This arm measures whether the cap costs
runs. It is apogee-sim work, run inside `hard-task-arms-bundle`. It changes no apogee
default: a win leads to a proposal to the owner.

## The arm

`apogee-max-output-65536` is stock apogee with one difference: its server entry pins
`max-output-tokens: 65536`. The pin can only be set on a named server entry, so this arm is
started differently from the others; the config file and the apogee-sim change are in
`bench-lab-setup`. `response-reserve:` stays unset: the pin does not change apogee's context
budget, so pruning and every clamp behave as in stock. The build does not lower the pin near
the window's end (`pinned-cap-exceeds-window` is open): prompt plus 65,536 can pass the 196,608
the bench gives apogee, which this endpoint accepts (it reports 1,048,576), so the arm's cap
is 65,536 on every request.

Runs, as in `hard-task-arms-bundle`: each rule-deep task 6 (18), workflow-dsl-engine 10, each
easy task 5 (20).

A "cap-hit run" is a run with at least one top-level `usage` line with
`finish_reason: length` that is not a maintenance call.

## Decision rule, fixed before the run

- Win: the arm's rule-deep mean over its 18 runs is at least 0.10 above the mean of stock and
  Bypass pooled (36 runs), with a one-sided stratified permutation p below 0.10, and
  acceptance lines 1, 3 and 4 hold. The cap is proposed to the owner (a higher built-in
  ceiling, or a documented recommendation to pin), with the figures.
- Loss: the arm's rule-deep mean is below both stock's and Bypass's, or it has more faulted
  plus no-edit rule-deep runs than both. Recorded as "the cap stays".
- Otherwise inconclusive: one more rule-deep stage of the same size is allowed, the two are
  pooled, and the same rule decides. No third.

The report also gives, per arm: cap hits per run, the largest reply, runs that ended on a
cut-off reply, completion tokens and wall time per run, and runs that reached the wall limit.
Note that a re-send of a cut-off reply costs up to 65,536 tokens in this arm.

## Acceptance

1. Rule-deep tasks: the arm has at most half as many cap-hit runs as the stock arm.
2. Rule-deep tasks: the win, loss or inconclusive verdict is stated by the rule above.
3. Each of the other five tasks: the arm's mean score is not below both stock's and Bypass's.
4. The request-body check of `bench-lab-setup` showed the first request identical to
   stock's except `max_tokens` (65536 against 32768), and no request of the arm was refused with a context-length 400.
5. The result is recorded here, and the cap is either proposed to the owner with its evidence
   or recorded as staying, with the reason.

## Log

- 2026-12-19 Airic Lenz: Parked 2026-12-19: the owner cancelled the shared bundle family (hard-task-arms-bundle). No run is planned. Pull it forward only after the reasoning-effort comparison (apogee-sim agentbench-effort-arm). Reasons: docs/reviews/retrospective-2026-12-19.md, 'Stop, or do not do'.
