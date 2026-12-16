---
title: "apogee-sim bench arm: retry-carries-reasoning, stable-system-message and git-tools-need-repo vs Bypass (could flip the defaults on)"
status: done
type: task
priority: 1
created: 2026-12-12T14:59:17Z
closed: 2026-12-16T12:42:59Z
reason: All three keys measured against Bypass by apogee-sim (Runs 2 and 3, and the 2026-12-16 retry-carries re-test; reports in this issue). retry-carries-reasoning, stable-system-message and git-tools-need-repo all stay off, for the reasons recorded there.
---

Three config keys from the bench-efficiency plan change what the model is sent, so under the hard
invariant each ships off (`docs/manual/configuration.md`, "The ship-off keys"; the precedent is
ADR 0077's `context-fill-notice`). Bypass forces each one off. An apogee-sim bench arm that measures
each key against Bypass is what could turn one on by default. This is apogee-sim work, not apogee.

The keys:

- `retry-carries-reasoning`: a reasoning-only retry (the cap retry and empty-response recovery)
  carries the last part of the reasoning it threw away and tells the model to act on it now.
  Filed by `reasoning-only-retry-replans`.
- `stable-system-message`: the task list and InjectContext's tool-tail fold ride on the tail of the
  conversation, so the system message stays byte-identical for the session. Filed by
  `system-message-cache-break`.
- `git-tools-need-repo`: the git tools are left off the menu when the session-start repo probe says
  the workspace is not a git repository. Filed by `git-tools-without-repo`.

The benchmark is the one the parent issue describes (same server, model, tasks and repetitions).
Each key runs on its own, against a Bypass run of the same build, so a gain or a loss can be
pinned on one key. A key that shows no loss against Bypass and a gain is proposed to the owner for
a default-on flip; the flip itself is apogee work, decided on that evidence.

## Acceptance

- Each of the three keys has run on the benchmark the parent issue describes, on its own, against a Bypass run of the same build, and the result is recorded.
- `retry-carries-reasoning` (from `reasoning-only-retry-replans`): `workflow-dsl-engine` no longer hits the 45-minute limit through repeated replanning, and acceptance on the other tasks does not drop against Bypass.
- `stable-system-message` (from `system-message-cache-break`): on a server with prefix caching, the request after a `task_list` call reuses the cached prefix up to the previous request's end, and acceptance does not drop against Bypass.
- `git-tools-need-repo` (from `git-tools-without-repo`): no git tool call in a non-repository workspace fails with `not a git repository`, and acceptance does not drop against Bypass.
- Each key is either proposed for a default-on flip with its evidence or recorded as staying off, with the reason.

## Report from apogee-sim: Agent bench Runs 2 and 3 (2026-12-15)

Posted from apogee-sim `docs/diagnostics/2026-12-15 - agentbench-run-3.md` (commit `a559369`), where every figure names its bundle file.

**Agent bench Runs 2 and 3, apogee efficiency keys, 2026-12-13 to 2026-12-15.** Bundles
`openrouter-darkbloom-int4-qwen4-35b-a3b-20261213-213250` (Run 2) and
`openrouter-darkbloom-int4-qwen4-35b-a3b-20261214-135839` (Run 3). Both ran on OpenRouter
`qwen/qwen4-35b-a3b` pinned to Darkbloom int4 (not the local Splash server), with no thinking
budget, on five tasks × five reps: workflow-dsl-engine, export-pagination-gaps,
storage-promise-migration, layered-config-loader and event-schema-migration. Run 2 had stock
apogee and the three key arms. Run 3, on apogee v0.40.0, added a Bypass arm, so each key ran on its
own against a Bypass run of the same build.

**How to read the numbers.** Stock apogee and Bypass build the same requests in this bench (no
optional extra fired in the stock arm; only Floor guards did). In Run 3 they still differ by up to
0.089 acceptance per task (apogee 0.891, Bypass 0.858 overall), by 2.3 times in prompt tokens and
by 44 % in wall time. That is the bench's noise. With five paired tasks no Wilcoxon can reach
p = 0.05, and three tasks score at or near 1.000 in every arm. On workflow-dsl-engine the model
often ends a reply of thousands of reasoning tokens with no text and no tool call. apogee's
empty-response recovery then retries; we call the retries at one turn an episode, and it fails
when all three retries get the same and the run faults at that turn (an abort). An abort usually
leaves the starter code untouched (score 0.037), though one Run 3 abort came after edits. Aborts
hit every arm, Bypass included (3 of 5), and decide that task's contrasts. No contrast in either
run is significant.

**Acceptance in Run 3** (mean over scored runs; contrast per task averaged over the five tasks):

| Arm | Acceptance | Against apogee | Against Bypass |
|---|---|---|---|
| apogee | 0.891 | — | +0.033 |
| Bypass | 0.858 | −0.033 | — |
| retry-carries-reasoning | 0.933 | +0.042 | +0.075 |
| stable-system-message | 0.851 | −0.066 | −0.033 |
| git-tools-need-repo | 0.882 | −0.053 | −0.020 |

**Result: none of the three keys is proposed for a flip.** The bar is a gain and no loss against
Bypass. Each key stays off, for the reasons below.

- **retry-carries-reasoning: stays off for now; the strongest candidate.** The key engages: in
  both runs every retry after an empty reply carried about 1,950–2,350 tokens of the discarded
  reasoning (Run 3: 11 of 11; Run 2: 14 of 14, which corrects our earlier count of 8 of 14). It
  has Run 3's best contrast against Bypass: +0.075 overall, no task lost (+0.296 on
  workflow-dsl-engine, +0.050, +0.027, 0, 0 on the others). Its episodes on workflow-dsl-engine
  recovered 5 of 6, against Bypass 4 of 7 (stock apogee 6 of 7). It timed out less than stock:
  among the workflow-dsl-engine attempts that did not abort, 2 of 5 hit the 45-minute limit,
  against stock apogee's 5 of 7. Bypass's 0 of 2 says little, since 3 of its 5 runs aborted early
  and its two completed runs took about 39 minutes. Like the counts behind the other keys, these
  are not separable from chance (both Fisher two-sided p = 0.56). It stays off because the
  45-minute goal is still not met (its completed runs took 41 minutes), Run 2 showed a loss
  against stock (0.876 against 0.941 overall, 0.526 against 0.704 on workflow-dsl-engine), and
  the replanning it
  targets was not measured (the retried reply was not shorter: 19.5k output tokens against
  Bypass's 15.5k). Recommended: a re-run against Bypass with more workflow-dsl-engine reps.
- **stable-system-message: stays off for now; re-test on workflow-dsl-engine first.** The cache
  effect shows in both runs, though not on every request: on the request after a `task_list`
  call the median cache reuse is 0.954 in Run 3 and 0.958 in Run 2, against 0.00–0.08 in Run 3's
  other arms, Bypass included, and 0.03–0.11 in Run 2's. The Acceptance asks for reuse up to the
  previous request's end; Run 3's mean of 0.735 shows that some requests after a task-list
  update still missed the cache. Time to first token per 10k prompt tokens on
  those requests is 3.8 times shorter than Bypass's (median). The overall cached share is not
  clearly higher. "No loss against Bypass" is not shown: −0.033 overall, −0.213 on
  workflow-dsl-engine, where the arm aborted 3 of 4 runs (Run 2: 4 of 5). Bypass aborted 3 of 5
  and recovered exactly as often (4 of 7 episodes). Pooled over both runs the arm aborted 7 of 9
  against 13 of 32 elsewhere (Fisher p = 0.067, uncorrected): not separable from chance, but the
  same lean twice. A workflow-dsl-engine-only run against Bypass, about 26 runs per arm, would
  settle it.
- **git-tools-need-repo: stays off for now.** Its literal gain criterion is met: no native git
  tool failed in 50 runs (the other arms: 12 in 175 runs), and the tool menu is 17.5 % smaller.
  But the gain is small: about 1,100 fewer prompt tokens per request, and the model types git
  into the terminal instead, so failing git commands per run stay the same (0.22 against 0.23).
  Against Bypass it is behind on 3 of 5 tasks, but two of those say little: event-schema-migration
  (−0.124) is one run that faulted on its first empty reply with no recovery at all, which is not
  this key (the same happened once in Run 2, in a different arm), and layered-config-loader
  (−0.007) is one failing check. What stays open is workflow-dsl-engine: −0.074 against Bypass
  and −0.163 against stock apogee (wider than the 0.089 A/A spread), on 3 runs after two were
  lost to provider 429s; pooled over both runs it aborted 5 of 8 against 8 of 24 in the other
  arms apart from stable (Fisher p = 0.22). Not separable from chance. What separates it from
  stable-system-message is the size of the gain: with a saving this small, the open
  workflow-dsl-engine result is enough to hold it back.

Also seen, independent of the keys: once per run, an empty reasoning-only reply faulted the run
with no recovery firing (Run 2 retry-carries, Run 3 git-tools, both event-schema-migration).

Filed from these runs: `empty-recovery-gives-up`, `empty-recovery-terminal-reads`, `terminal-git-outside-repo`.

## Report from apogee-sim: retry-carries-reasoning re-test (2026-12-16)

**`retry-carries-reasoning` re-test, 2026-12-15/16.** From apogee-sim
`docs/diagnostics/2026-12-16 - agentbench-retry-ladder-run.md`. This is the re-run proposed after
Runs 2 and 3: same pin, newer build (`v0.40.0+6097.g2fd84250c2fb`), workflow-dsl-engine with 26
scored runs per arm, plus the other four tasks with 5.

- **It aborted most often:** 15 of 26 runs, against Bypass 6 (p = 0.023) and stock 11 (p = 0.41).
  Mean acceptance 0.340, against 0.641 and 0.538.
- **Its first retry rescued less:** 5 of 26 episodes, against 44 of 100 in the other three arms
  (p = 0.024). Counting only each run's first episode it is 3 of 22 against 21 of 69 (p = 0.17).
- **No sign that it stops the replanning.** The first retried reply took a median of 19,523 output
  tokens, against 14,106 to 17,422 in the other arms. Of the five that rescued the turn, three took
  over 22,000; a rescue in the other arms took a median of 206 to 990.
- **The 45-minute limit is still hit** in 6 of 26 runs (Bypass 8). Empty and capped replies took a
  median of about 6 minutes of those runs, so they are not the main time sink.
- **Other four tasks:** 0.985 against Bypass's 0.980 on the mean; two tasks are lower (−0.021 and
  −0.007), one run each. The key acted once in those 20 runs, so this says little.

The p values are uncorrected, and stock and Bypass alone differ by 5 aborts. Read this as a lean
towards harm, not proof. It does not confirm Run 3's "strongest candidate".

**Recommendation: `retry-carries-reasoning` stays off.** As a judgement, we would redesign or drop
it rather than re-test it as it is.

## Log

- 2026-12-15 Airic Lenz: 2026-12-15 apogee-sim posted its report on Runs 2 and 3 (section 'Report from apogee-sim' below). Each key ran on its own against a Bypass run of v0.40.0; no key is proposed for a flip: all three stay off for now, retry-carries-reasoning the strongest candidate. A workflow-dsl-engine-only re-run against Bypass with more reps is proposed.
- 2026-12-16 Airic Lenz: apogee-sim posted the retry-carries-reasoning re-test (section 'Report from apogee-sim: retry-carries-reasoning re-test'). 15 of 26 aborts against stock's 11 and Bypass's 6; recommended to stay off, with a judgement to redesign or drop it.
