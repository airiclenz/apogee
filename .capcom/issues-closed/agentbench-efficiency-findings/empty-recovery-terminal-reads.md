---
title: Empty-response recovery does not fire when the model read the workspace through the terminal, so the first empty reply ends the run
status: done
type: bug
priority: 2
created: 2026-12-15T07:59:39Z
closed: 2026-12-15T10:57:00Z
reason: "Resolved by the empty-reply recovery plan (archived at 58e0796e2): items 1-2 widen the progress gate to a write or two distinct tool calls and name recovery's retries in the fault; the bench re-run is tracked by retry-ladder-bench-arm."
---

Empty-response recovery is meant to retry a reply that has no text and no tool call. In two bench
runs it did not fire at all. The first empty reasoning-only reply faulted the run with `upstream
returned an empty reply (finish: stop)`, nothing was written, and the task was lost.

The cause is the guard's recent-progress gate. Past the third assistant message, the gate counts
progress only as a file write or reads of two distinct paths through `read_file`. Both models had
read the workspace with `cat` through `terminal`, which the gate does not count. So the gate found
"no progress" and the guard stood down.

## Expected and actual

- **Expected:** an empty reply after eight turns of reading the code gets the same recovery as any
  other empty reply: up to three retries with the completion-check nudge.
- **Actual:** no `reaction_fired` for `empty-response-recovery`. The loop faults the Turn on the
  first empty reply and the headless run exits 3.

## The two runs

| | Run 2, retry-carries-reasoning, event-schema-migration rep 2 | Run 3, git-tools-need-repo, event-schema-migration rep 3 |
|---|---|---|
| Build | v0.39.0 | v0.40.0 |
| Assistant messages before the empty reply | 5 (turns 0–4) | 8 (turns 0–7) |
| Calls in those turns | 4 `terminal` (`find`, then `cat` of the sources, the tests, `go.mod` and testdata), then 1 `task_list` | `list_dir`, `read_file /work/MIGRATION.md`, then 7 `terminal` (`find`, then `cat` of 2–4 files each) |
| Distinct `read_file` paths | 0 | 1 |
| File writes | 0 | 0 |
| The empty reply | turn 5: 9,697 output tokens, 121 s, `finish_reason: "stop"` | turn 8: 13,423 output tokens, 276 s, `finish_reason: "stop"` |
| Recovery firings | none | none |
| Outcome | fault, nothing written, acceptance 0.379 (11 of 29) | fault, nothing written, acceptance 0.379 (11 of 29) |

In Run 2 the turn before the empty reply was a `task_list` call whose text said "All source and
tests read. Now I'll implement the migration". Every other run of event-schema-migration in Run 3
scored 1.000, so this one run is all of git-tools-need-repo's −0.124 on that task.

**The gate predicts every firing in both bundles.** For each of the 75 empty replies in the two
bundles (each run's last attempt), the state before the reply was replayed through the gate's rule
(at most 3 assistant messages, or a write, or two or more distinct `read_file` paths). The rule
held for all 73 replies where the guard fired, and failed for exactly the 2 where it did not. The
fewest distinct `read_file` paths among the firings was 2 (Run 2 retry-carries
storage-promise-migration rep 4), so that recovery passed the gate by one read.

## Cause in code

Code at v0.40.0 (`1c726e1d1`, current HEAD). These files are the same in v0.39.0.

- `shouldRecoverEmpty` returns `hasRecentProgress(conv)` as its last check
  (`internal/floor/emptyreply.go:67`). When that is false, `RecoverEmpty` is a no-op (line 42).
- `hasRecentProgress` (`internal/floor/conversation.go:119–147`) is true only when there are at
  most 3 assistant messages, or any call to a file-mutating tool, or `read_file`-family calls with
  two or more distinct paths.
- A read counts only through `isReadTool` (`internal/floor/toolnames.go:45–48`: `read_file`,
  `readFile`, `open_file`) with a path argument (`toolCallPath`, `conversation.go:40`). A
  `terminal` call is neither a read nor a write to the gate, whatever its command does. So are
  `list_dir`, `grep` and `find_files`.
- With no retry asked for, `respondAndReview` goes straight to `reviewedOutcome`
  (`internal/agent/loop.go:730–738`; `reviewedOutcome` is at line 1019), which faults the Turn with
  `emptyReplyErrFmt` (`loop.go:957`).

What it is not:

- **Not the write-tool superset** (`toolnames.go:16–21`). Neither run had written anything, so the
  superset could not have changed the answer.
- **Not the retry budget.** No retry had been spent at that Turn; the guard returned no retry.
- **Not the headless path or a key.** The guard runs in the engine's post-response cascade for
  every host. The two runs are in different arms, and the guard stays on under Bypass.

The gate comes from apogee-sim (`hasRecentProgress @pin`). It is there so that a model "spinning on
the same read" is not recovered (`conversation.go:115–118`). The loop's own retry cap already
bounds an always-empty model (`emptyreply.go:38–40`).

## Why it matters

- Each case loses the whole task, in any arm, Bypass included.
- The fault text is the same as for an exhausted recovery (`empty-recovery-gives-up`). Only
  the missing `reaction_fired` events tell the two apart.
- `batched-exploration` wants apogee to explore in one batched call, as pi does with `bash`. A
  model that reads more through `terminal` hits this gate more often.

## Repro data

apogee-sim bundles under `~/.apogee-sim/agentbench/`:

- `openrouter-darkbloom-int4-qwen4-35b-a3b-20261213-213250/traces/event-schema-migration-apogee-retry-carries-reasoning-2.stdout.log`
- `openrouter-darkbloom-int4-qwen4-35b-a3b-20261214-135839/traces/event-schema-migration-apogee-git-tools-need-repo-3.stdout.log`

Both: OpenRouter `qwen/qwen4-35b-a3b` pinned to Darkbloom int4, apogee headless in auto mode,
confined. Write-ups in apogee-sim: `docs/diagnostics/2026-12-14 - agentbench-variants-run.md` and
`docs/diagnostics/2026-12-15 - agentbench-run-3.md`.

## Acceptance

- A floor test with the Run 3 shape fires the guard: a user message, then 8 assistant messages
  (`list_dir`, one `read_file`, then 7 `terminal` calls that `cat` files), then an empty response.
  The same holds for the Run 2 shape (4 `terminal` calls, then a `task_list` call).
- An agent-level test through `internal/stubllm` shows the Run 3 shape gets a retry rather than a
  fault on the first empty reply.
- The gate's intent is either kept, with a test that a model spinning on one read past the early
  turns still gets no recovery, or dropped, with the reason recorded.
- The fault says whether recovery ran and how many retries it spent, so the trace tells this case
  apart from an exhausted recovery.
- The bench re-run is tracked by retry-ladder-bench-arm.

## Log

- 2026-12-15 Airic Lenz: Shipped under the empty-reply recovery plan: 41a02a296 counts any two distinct tool calls as progress for empty-reply recovery, be8195404 names whether recovery ran and its retries in the empty-reply fault. The bench re-run bullet moved to retry-ladder-bench-arm.
