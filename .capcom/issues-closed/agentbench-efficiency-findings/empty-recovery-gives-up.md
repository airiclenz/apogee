---
title: Empty-response recovery gives up after three empty retries, and the run ends with the task untouched
status: done
type: task
priority: 1
deps: [retry-ladder-bench-arm]
plan: 2026-12-16 - 00 - first-write-nudge-plan.md
created: 2026-12-15T07:59:39Z
closed: 2026-12-16T14:40:25Z
reason: "Folded into reasoning-only-first-reply by plan 2026-12-16 - 00 - first-write-nudge-plan (archived f6e8eafe8), item 6: the first-write-nudge key prevents the empty reply; its measurement is tracked by first-write-bench-arm."
---

On a reasoning model, a reply sometimes ends with thousands of tokens of reasoning,
`finish_reason: "stop"`, and no text or tool call. Empty-response recovery retries it. When all
three retries come back the same way, the run faults with `upstream returned an empty reply
(finish: stop)`. In the two bench runs below this happened 20 times, all on one task. 19 of the
20 runs had not written a file yet, so the hidden test suite scored the untouched starter code:
0.037, 1 of 27 checks.

`reasoning-only-retry-replans` is about what retries cost when they work. This issue is about the
episodes where recovery gives up and the run is lost.

## What happens

Code at v0.40.0 (`1c726e1d1`, current HEAD). The Floor guard code is the same in v0.39.0, which
the first run used.

- `floor.RecoverEmpty` (`internal/floor/emptyreply.go:41`) fires on a reply with no tool call and
  no text (`isEmptyResponse`, line 73), when tools were offered, the last user message has text,
  and `hasRecentProgress` holds (lines 52–67).
- It returns the same completion-check nudge every time
  (`internal/floor/prompts/completion-check-nudge.txt`: "Your response was empty. Review the
  original task — there are likely remaining steps…"). It keeps no count, so the second and third
  retries send what the first sent. Under `retry-carries-reasoning` the nudge is replaced by the
  reasoning carry (`internal/agent/builtins.go:226`).
- The retry budget is `maxPostResponseRetries = 3` per Turn (`internal/agent/loop.go:28`), shared
  with the other post-response Floor guards (`loop.go:715–738`).
- On the fourth empty reply the guard fires again, but no retry is left. `reviewedOutcome`
  (`loop.go:1019`) faults the Turn with `emptyReplyErrFmt` (`loop.go:957`), and headless exits 3.
- `emptyreply.go:14–17` records that apogee-sim's original recovery also had an attempt-2
  context-aware nudge ladder, a system directive and per-attempt temperature escalation. None of
  them was ported.

## Evidence

An episode is the recovery firings at one Turn. It fails when the run faults at that Turn (an
abort). Counts are from each run's last attempt (`traces/*.stdout.log`: `reaction_fired`,
`usage`, `error`, `run_finished`). Scored runs exclude `infra_failed`.

**Run 2** (v0.39.0):

| Arm | Episodes recovered, all tasks | Aborts / scored runs | workflow-dsl-engine: episodes recovered | workflow-dsl-engine: aborts / scored runs |
|---|---|---|---|---|
| apogee | 10 of 11 | 1 / 24 | 8 of 9 | 1 / 4 |
| retry-carries-reasoning | 6 of 8 | 2 / 25 | 4 of 6 | 2 / 5 |
| stable-system-message | 5 of 9 | 4 / 25 | 2 of 6 | 4 / 5 |
| git-tools-need-repo | 5 of 8 | 3 / 25 | 4 of 7 | 3 / 5 |

**Run 3** (v0.40.0):

| Arm | Episodes recovered, all tasks | Aborts / scored runs | workflow-dsl-engine: episodes recovered | workflow-dsl-engine: aborts / scored runs |
|---|---|---|---|---|
| apogee | 8 of 9 | 1 / 25 | 6 of 7 | 1 / 5 |
| Bypass (`bypass: true`) | 5 of 8 | 3 / 25 | 4 of 7 | 3 / 5 |
| retry-carries-reasoning | 6 of 7 | 1 / 25 | 5 of 6 | 1 / 5 |
| stable-system-message | 5 of 8 | 3 / 24 | 4 of 7 | 3 / 4 |
| git-tools-need-repo | 4 of 6 | 2 / 23 | 2 of 4 | 2 / 3 |

- Every abort is on workflow-dsl-engine: 20 of 41 scored runs there over both runs. The other
  four tasks had 15 episodes, and all 15 recovered.
- Every aborted run scored 0.037. 19 of 20 had written nothing (`run_finished.wrote` empty). The
  exception, Run 3 stable-system-message rep 3, had written one file.
- The aborts cost 9.63 acceptance points per run: 10 runs × (1 − 0.037). In Run 2 that is 78 % of
  the 12.36 points lost over all 99 scored runs; in Run 3, 68 % of the 14.25 points over 122.
- Not counted above: two runs that faulted on their first empty reply with no recovery at all
  (`empty-recovery-terminal-reads`).

**The later retries rarely work.** Over both runs (74 episodes):

| Retry | Episodes that reached it | Recovered there |
|---|---|---|
| 1st | 74 | 42 (57 %) |
| 2nd | 32 | 10 (31 %) |
| 3rd | 22 | 2 (9 %) |
| none left | 20 | fault |

**The empty replies are long.** Output tokens (`usage.completion_tokens`):

| | Run 2 | Run 3 |
|---|---|---|
| First empty reply of an episode, median (range) | 16,144 (11,543–26,601) | 16,884 (4,785–26,912) |
| Empty retries, median | 19,928 | 18,767 |
| Four empty replies of a failed episode, median (range) | 80,918 (67,541–96,744) | 75,847 (64,083–89,372) |

The aborted runs ended at turns 4–9, after 722–1,931 s (Run 3). Of the replies over 8,000
output tokens, 65 of 94 (Run 2) and 68 of 101 (Run 3) ended empty on workflow-dsl-engine, against
9 of 91 and 6 of 110 on the other four tasks.

**It is the model, not the provider.** apogee-sim investigated this under its issue
`agentbench-upstream-empty-reply` (log of 2026-12-14). Local Splash, with no OpenRouter, produced
the same shape on the same task: apogee rep 0 turn 8 stopped after 21,146 tokens, reasoning only,
ending mid-code. The retry of that request hit the 32,768 cap as `length`, so the stop was the
model's own end of sequence. Of Run 2's 74 empty replies, 59 end mid-code, 12 in stray closing
tags and 3 mid-thought; none reaches a conclusion. All came back status 200 with usage from the
pinned provider, at the normal decode rate. Caveat: both endpoints are 4-bit (UD-IQ4_XS and int4);
full precision is untested.

## Why it matters

- It is the largest acceptance loss on this model, and it decides the workflow-dsl-engine
  contrasts that the efficiency keys are being judged on.
- It hits Bypass as often as any arm (3 of 5 in Run 3), so no config key avoids it.
- pi ends its run on the first reply without a tool call. All 5 of pi's low-scoring runs in the
  local benchmark ended that way (`reasoning-only-retry-replans`). apogee's recovery is already
  its edge here; it gives up in about a quarter of the episodes (20 of 74).
- A failed episode spends 64,000–97,000 output tokens and ends with nothing.

## Directions seen so far (not prescriptions)

- **A different message on the later retries.** All three retries send the same nudge, and the
  third recovers 2 of 22. The nudge asks the model to review its remaining steps, but these
  episodes come at the turn where the model should write its first file (19 of 20 aborts had
  written nothing). `internal/floor/prompts/tail-write-implementation.txt` ("now use write_file to
  create the implementation") already exists for the loop breaker. apogee-sim's original recovery
  had an attempt-2 nudge ladder.
- **Carrying the reasoning.** `retry-carries-reasoning` carried the reasoning on every retry
  (Run 3: 11 of 11; Run 2: 14 of 14). Recovery was not clearly better: on workflow-dsl-engine 5 of
  6 episodes against Bypass's 4 of 7 in Run 3 (Fisher two-sided p = 0.56), and pooled over both
  runs 9 of 12 against stock's 14 of 16. The retried reply was not shorter (Run 3: 19.5k output
  tokens against Bypass's 15.5k).
- **Lower temperature or effort on a later retry.** apogee-sim's original recovery raised
  temperature per attempt; it was not ported. Untested. The Agent bench proxy overwrites sampling
  and reasoning fields (hosted mode sets temperature 1.0, top_p 0.95, top_k 20, effort high), so
  that bench cannot measure a per-retry sampling change as it stands.

The guard is a Floor guard and stays on under Bypass, so a change reaches the bare loop. Any change
must not make the bare loop worse. Changes to what the model sees need measuring before they ship
on. The recoveries that work today must keep working.

## How this was found

apogee-sim's Agent bench, hosted mode: OpenRouter `qwen/qwen4-35b-a3b` pinned to the Darkbloom
int4 endpoint (196,608-token context, 65,536 max output, no thinking budget). Each run had a fresh
Docker container, apogee headless, and a 45-minute limit. A hidden acceptance suite scored the
workspace. Five tasks × five reps per arm. The arms were stock apogee and one arm per efficiency
key (one config line each); Run 3 added `bypass: true`.

- **Run 2** (2026-12-13), apogee v0.39.0 (`574818f78`): bundle
  `openrouter-darkbloom-int4-qwen4-35b-a3b-20261213-213250`, 4 arms, 100 runs.
- **Run 3** (2026-12-14/15), apogee v0.40.0 (`1c726e1d1`): bundle
  `openrouter-darkbloom-int4-qwen4-35b-a3b-20261214-135839`, 5 arms, 125 runs, 122 scored.

Write-ups in apogee-sim: `docs/diagnostics/2026-12-14 - agentbench-variants-run.md` and
`docs/diagnostics/2026-12-15 - agentbench-run-3.md`. workflow-dsl-engine is a greenfield
JavaScript task: implement `compile(source)` for a small workflow language from a numbered
specification of about 30 rules, in an empty `src/`.

## Acceptance

- A test drives an always-empty, reasoning-only model through `internal/stubllm` and shows what
  each of the three retries sends.
- The recoveries that work today still work: the existing recovery tests pass.
- On a workflow-dsl-engine-only bundle on the same pin, with at least 26 runs per arm, the changed
  recovery aborts in at most half as many runs as a stock arm of the same build in the same
  bundle. (Both runs together: 20 aborts in 41 scored runs.)
- On the other four tasks, acceptance does not drop against Bypass.

## Log

- 2026-12-15 Airic Lenz: Shipped under the empty-reply recovery plan: 8acdba00f adds the empty-retry-ladder ship-off key, 6ad36bdb7 sends the context-aware nudge on retries 2 and 3 under it, be8195404 names recovery's retries in the empty-reply fault. The bench bullets moved to retry-ladder-bench-arm; this stays open until that result is in.
- 2026-12-16 Airic Lenz: Folded into reasoning-only-first-reply under plan 2026-12-16 - 00 - first-write-nudge-plan.md: the empty-retry-ladder arm missed its bar (retry-ladder-bench-arm: 9 of 26 aborts against stock's 11), so the work moves from recovering an empty reply to preventing it with the first-write-nudge key, measured by first-write-bench-arm. Ready to close at the plan's closeout.
