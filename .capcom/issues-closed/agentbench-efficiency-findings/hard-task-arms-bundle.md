---
title: "apogee-sim: one staged bundle family for the hard-task bench arms, with shared stock and Bypass"
status: done
type: task
priority: 1
deps: [bench-lab-setup]
created: 2026-12-18T17:05:49Z
closed: 2026-12-19T13:30:23Z
reason: "Cancelled unrun by the owner, 2026-12-19. Stock and Bypass are the same agent in the default config, so gates G1 and G2 each read half of one control; and less reasoning is the better first test (apogee-sim agentbench-effort-arm). Evidence: docs/reviews/retrospective-2026-12-19.md, sections 6 and 7a."
---

Three bench arms came out of `rule-deep-spec-findings` and `first-write-bench-arm`:
`first-write-retry-arm`, `spec-test-bench-arm` and `reply-cap-bench-arm`. (A fourth,
`prune-off-bench-arm`, was closed unrun on 2026-12-18: its log question showed that pruning
does not drive the re-reads.) Run apart, each needs its own stock and Bypass runs. This issue fixes one bundle family they share. It is apogee-sim work.

## Rules for the whole family

- One apogee build: the first that holds the hard-task completion plan
  (`docs/plans/2026-12-18 - 00 - hard-task-completion-plan.md`). It holds the cut-off reply fix
  (`cutoff-reply-ends-run`). The report names the build.
- One pin: OpenRouter `qwen/qwen4-35b-a3b` on Darkbloom int4 (196,608-token window), or the
  pin in force, named. 90-minute limit on the rule-deep tasks.
- Stock (`apogee`) and Bypass (`apogee-bypass`) are shared by every arm.
- No figure from an earlier bundle enters a decision. This build re-sends a reply that was cut
  off before its answer and ends the run faulted if it is cut again, in every arm, so a run
  that older builds ended as "completed, nothing done" now either goes on or counts as
  faulted. Older figures are shown beside the new ones, never pooled.

## Arms

| Arm | Config, as a difference from stock |
|---|---|
| `apogee` | none |
| `apogee-bypass` | `bypass: true` |
| `apogee-first-write-nudge` | `first-write-nudge: true` |
| `apogee-spec-tests` | `first-write-nudge: true` plus the `reactions:` line of `spec-test-bench-arm` |
| `apogee-max-output-65536` | a named server entry with `max-output-tokens: 65536` (`reply-cap-bench-arm`) |

Every arm but `apogee-spec-tests` differs from stock in one setting. `apogee-spec-tests`
differs from `apogee-first-write-nudge` in one setting, and that arm is its control (owner,
2026-12-18: with the nudge on in both, fewer runs stall before the first file write, which is
the only place the spec-test note can act).

## Scored runs per arm

| Task set | stock | Bypass | first-write-nudge | spec-tests | max-output-65536 |
|---|---|---|---|---|---|
| workflow-dsl-engine | 40 | 40 | 40 | 20 | 10 |
| each of the four easy tasks | 10 | 10 | 10 | 5 | 5 |
| each of the three rule-deep tasks | 6 | 6 | until 8 edited, at most 14 | until 8 edited, at most 14 | 6 |

The easy tasks are event-schema-migration, export-pagination-gaps, layered-config-loader and
storage-promise-migration; the rule-deep tasks are reactive-sheet-engine,
transactional-store-script and yard-event-simulator. An *edited run* is a scored run whose
workspace differs from the task's seed when it ends (the bench records it as `no_edits:
false`).

Totals: stage 1 is 310 runs; stage 2 is about 126 (if two in three nudge runs get to an edit)
and at most 138. About 436 in all, at least 400 and at most 448. At the owner's
figures of about an hour and 0.10 USD per apogee run, the rule-deep stage is 90 to 138
run-hours and 9 to 14 USD (90 when the early stop of `spec-test-bench-arm` falls right after
the first six runs per task and arm); stage 1 runs are shorter (the 2026-12-17 bundles cost 0.02 to 0.09
USD a run). The whole family stays under about 45 USD; wall time is the real cost.

## Stages

1. workflow-dsl-engine and the easy tasks, all arms (310 runs). This decides
   `first-write-nudge` (`first-write-retry-arm`) and gives the easy-task cost of the spec-test
   note and the reply cap.
2. The rule-deep tasks, all arms. Same build and pin as stage 1, run straight after it.
   Every arm runs each rule-deep task 6 times; that is never cut short. Only the runs beyond
   6 of `apogee-spec-tests` and `apogee-first-write-nudge` can end early, and then on all three
   tasks at once, by the one early-stop rule in `spec-test-bench-arm`. There is no stop per
   task.

Setup is not described here. `bench-lab-setup` holds every arm's complete config file, the
apogee-sim changes, the image build, the smoke runs and the split into bundles that reaches
these unequal run counts; this issue waits for it.

## Reported for every arm

- Stock against Bypass per task, as the noise line.
- Runs that never edited a file, per arm and task, and how each ended (faulted on empty
  replies, faulted on a cut-off reply, wall limit, completed).
- Cut-off replies: each model call that ended on `length` with no tool call, its visible text
  length, whether a `stream_reset` and a second call followed in the same Turn, and what the
  second reply was (tool call, answer, empty, cut again), and whether the Turn went on. Count
  a re-send only where the attempt before the `stream_reset` ended on `finish_reason: length`:
  a re-stream after an upstream fault emits a `stream_reset` too, and `requests.jsonl` marks a
  capped reply `empty_reply: false`.

## If re-sends keep getting cut: `cap-retry-note`

If six or more re-sends of a cut-off reply are seen in this family and in fewer than half of
them the Turn went on (a tool call or an answer from the re-send, or from an empty-reply retry
after it), file `cap-retry-note` as apogee work: a ship-off key (default false, forced off
by Bypass, built like `first-write-nudge`) under which the re-send carries one note on its
tail: "Your last reply was cut off at the output limit (N tokens) before it reached a tool
call. Keep the reasoning short and make one tool call now. Write a large file in parts: create
it with the first part, then add the rest in further calls." It steers how the model works, so
it is no Floor guard and needs its own arm.

## Acceptance

- The family has the arms and run counts above from one build, in two stages, and names the
  scored runs and the build.
- `bench-lab-setup` was closed before the first run.
- No run ends with exit 0 whose last model call ended on `length` with no tool call and with
  visible text of at most 256 estimated tokens that is at most one eighth of the reply's
  completion tokens. That is the rule of `cutoff-reply-ends-run`; a character count is not.
- Every re-send of a cut-off reply is listed with its outcome, and `cap-retry-note` is either
  filed or recorded as not needed, by the rule above.
- On the four easy tasks no run exits 3 with the cut-off fault.
- Each arm issue has been given its figures.

## Log

- 2026-12-18 Airic Lenz: The acceptance check 'under 1,000 characters of visible text' differs from the rule in cutoff-reply-ends-run: a short capped reply whose text is more than one eighth of its spend is left alone by the rule on purpose but would fail this check, and text of 1,001 to 1,024 characters passes the check though the rule treats it as cut off. No case in the 20 bundles so far falls between the two. --parallel-arms runs different arms side by side (default 4); the repetitions of one arm always run one after another.
