---
title: "apogee-sim: one staged bundle family for the hard-task bench arms, with shared stock and Bypass"
status: open
type: task
priority: 1
deps: [bench-lab-setup]
created: 2026-12-18T17:05:49Z
---

Four bench arms came out of `rule-deep-spec-findings` and `first-write-bench-arm`:
`first-write-retry-arm`, `spec-test-bench-arm`, `reply-cap-bench-arm` and, if its log question
allows, `prune-off-bench-arm`. Run apart, each needs its own stock and Bypass runs, about 800
runs in all. This issue fixes one bundle family they share. It is apogee-sim work.

## Rules for the whole family

- One apogee build: the first that holds the hard-task completion plan
  (`docs/plans/2026-12-18 - 00 - hard-task-completion-plan.md`): the cut-off reply fix
  (`cutoff-reply-ends-run`), the key `first-write-after-empty`, and the pinned-cap fix
  (`pinned-cap-exceeds-window`). The report names the build.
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
| `apogee-first-write-after-empty` | `first-write-after-empty: true` |
| `apogee-spec-tests` | `first-write-nudge: true` plus the `reactions:` line of `spec-test-bench-arm` |
| `apogee-max-output-65536` | a named server entry with `max-output-tokens: 65536` (`reply-cap-bench-arm`) |
| `apogee-prune-off` | `prune-tool-results: false`, only if `prune-off-bench-arm` says to run it |

Every arm but `apogee-spec-tests` differs from stock in one setting. `apogee-spec-tests`
differs from `apogee-first-write-nudge` in one setting, and that arm is its control (owner,
2026-12-18: with the nudge on in both, fewer runs stall before the first file write, which is
the only place the spec-test note can act).

## Scored runs per arm

| Task set | stock | Bypass | first-write-nudge | first-write-after-empty | spec-tests | max-output-65536 |
|---|---|---|---|---|---|---|
| workflow-dsl-engine | 40 | 40 | 40 | 40 | 20 | 10 |
| each of the four easy tasks | 10 | 10 | 10 | 10 | 5 | 5 |
| each of the three rule-deep tasks | 6 | 6 | until 8 edited, at most 14 | 4 | until 8 edited, at most 14 | 6 |

The easy tasks are event-schema-migration, export-pagination-gaps, layered-config-loader and
storage-promise-migration; the rule-deep tasks are reactive-sheet-engine,
transactional-store-script and yard-event-simulator. An *edited run* is a scored run whose
workspace differs from the task's seed when it ends (the bench records it as `no_edits:
false`).

Totals: stage 1 is 390 runs; stage 2 is about 126 (if four in five nudge runs get to an edit)
and at most 150. About 516 in all, at most 540; `apogee-prune-off` adds 48. At the owner's
figures of about an hour and 0.10 USD per apogee run, the rule-deep stage is 126 to 150
run-hours and about 15 USD; stage 1 runs are shorter (the 2026-12-17 bundles cost 0.02 to 0.09
USD a run). The whole family stays under about 55 USD; wall time is the real cost.

## Stages

1. workflow-dsl-engine and the easy tasks, all arms (390 runs). This decides the two
   first-write keys (`first-write-retry-arm`) and gives the easy-task cost of the spec-test
   note and the reply cap.
2. The rule-deep tasks, all arms. Same build and pin as stage 1, run straight after it.
   `apogee-spec-tests` and `apogee-first-write-nudge` may stop early on a rule-deep task as
   `spec-test-bench-arm` says.

Setup is not described here. `bench-lab-setup` holds every arm's complete config file, the
apogee-sim changes, the image build, the smoke runs and the split into bundles that reaches
these unequal run counts; this issue waits for it.

## Reported for every arm

- Stock against Bypass per task, as the noise line.
- Runs that never edited a file, per arm and task, and how each ended (faulted on empty
  replies, faulted on a cut-off reply, wall limit, completed).
- Cut-off replies: each model call that ended on `length` with no tool call, its visible text
  length, whether a `stream_reset` and a second call followed in the same Turn, and what the
  second reply was (tool call, answer, cut again).

## If re-sends keep getting cut: `cap-retry-note`

If six or more re-sends of a cut-off reply are seen and fewer than half produced a tool call
or an answer, file `cap-retry-note` as apogee work: a ship-off key (default false, forced off
by Bypass, built like `first-write-nudge`) under which the re-send carries one note on its
tail: "Your last reply was cut off at the output limit (N tokens) before it reached a tool
call. Keep the reasoning short and make one tool call now. Write a large file in parts: create
it with the first part, then add the rest in further calls." It steers how the model works, so
it is no Floor guard and needs its own arm.

## Acceptance

- The family has the arms and run counts above from one build, in two stages, and names the
  scored runs and the build.
- `bench-lab-setup` was closed before the first run.
- No run ends with exit 0 whose last model call ended on `length` with no tool call and under
  1,000 characters of visible text.
- Every re-send of a cut-off reply is listed with its outcome, and `cap-retry-note` is either
  filed or recorded as not needed, by the rule above.
- On the four easy tasks no run exits 3 with the cut-off fault.
- Each arm issue has been given its figures.

## Log

- 2026-12-18 Airic Lenz: The acceptance check 'under 1,000 characters of visible text' differs from the rule in cutoff-reply-ends-run: a short capped reply whose text is more than one eighth of its spend is left alone by the rule on purpose but would fail this check, and text of 1,001 to 1,024 characters passes the check though the rule treats it as cut off. No case in the 20 bundles so far falls between the two. --parallel-arms runs different arms side by side (default 4); the repetitions of one arm always run one after another.
