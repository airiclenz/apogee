---
title: "apogee-sim bench arm: a note asking for tests written from the specification, on top of first-write-nudge"
status: parked
type: task
priority: 2
deps: [hard-task-arms-bundle]
created: 2026-12-18T17:05:49Z
---

On three rule-deep specification tasks a rival agent that turned the numbered rules into test
files and reran them scored 0.87 to 0.97; apogee scored 0.10 to 0.29 (Finding 1 of
`rule-deep-spec-findings`, with its Log correction of 2026-12-19; three runs a side, and the
rival also differs in reply cap, pruning and API). Two of apogee's three runs also wrote checks
from the specification, each as one script in apogee's scratch directory: `accept.js` on the
sheet task (63 checks, run about 20 times) and `verify_store.py` on the store task (run 8
times). Both passed in full at the end, while the hidden suites scored 0.290 and 0.233. Only
the yard run wrote none: it ended "go build, go vet and go test all pass" and scored 2 of 28
checks, because the visible tests cover only the seeded helpers. So the gap is in what the
tests covered, not in whether there were any. That weakens the case for this arm: its note
asks mainly for tests to exist, and only its "a small test for each rule" bears on coverage.

`verification-depth-hard-tasks` found the opposite risk: apogee already verifies several times
more than another agent for the same score.

This arm tests the idea with no apogee change (owner, 2026-12-18: bench arm first, no key
now). It is apogee-sim work, run inside `hard-task-arms-bundle`.

## The arm

`apogee-spec-tests` is the stock config with `first-write-nudge: true` and one `reactions:`
entry that reacts to `file-changed` and prints this note (the exact config file is in
`bench-lab-setup`; the wording is ratified by the owner and must not be changed):

> If this task comes with a written specification (a spec file or a list of numbered rules),
> keep one test file of your own for it, beside the project's other tests if it has any, with
> a small test for each rule as you implement it, and rerun it after you change the code. If
> the task has no written specification, ignore this note.

What the reaction does: after every successful call of a file-writing tool, apogee runs the
command and appends its output, fenced as advice, to that call's result. So the note first
appears with the first file write and again with every later one. It also fires for a
sub-agent's writes and for writes into the scratch directory; it does not fire for files a
terminal command creates.

Its control is `apogee-first-write-nudge`, not stock: both carry `first-write-nudge: true`, so
fewer runs stall before the first write, and the two arms send identical requests until that
write. A third of stock's rule-deep runs so far (4 of 12) never changed a file; a note on write
results cannot reach such runs.

## What this arm can and cannot claim

- It can claim: with the first-write note on, adding this text to write results raises (or
  does not raise) scores on the rule-deep tasks, and costs (or does not cost) requests and
  time on easy tasks.
- It cannot claim an effect on stock apogee, and it is not the measurement that could flip
  anything on: no apogee key exists. A later `spec-test-nudge` key must be measured alone
  against stock and Bypass of one build.
- A null result rules out this placement only. The planned key puts the note on every request
  after the first write, not only on write results; a different placement can give a
  different result.

## Runs

As in `hard-task-arms-bundle`: per rule-deep task, both arms run until 8 edited runs, at most
14 scored; workflow-dsl-engine 20 runs (control 40); each easy task 5 runs (control 10). An
edited run is a scored run the bench records as `no_edits: false`.

Early stop, rule-deep only, one rule for all three tasks at once (there is no stop per
task). Every arm first runs each rule-deep task 6 times; those runs are never cut. After
them, and after each further round of 2 runs, look once: if both arms have at least 4 edited
runs on every one of the three tasks, and the arm's score over edited runs (the mean of the
three per-task means) is below the control's, stop all further rule-deep runs of both arms.
That is recorded as a null, not a loss. There is no early stop for success. The stop cannot
take a run from another measurement: the control keeps at least 6 scored runs per rule-deep
task, as many as stock has, which is all that gate G4 of `first-write-retry-arm` needs.

Power: with 24 edited runs per arm and a spread of 0.20 between runs, a true gain of 0.15
meets the bar below four times in five and a gain of 0.20 nearly always; a true gain of 0.10
meets it half the time. With a spread of 0.30, a gain of 0.20 meets it three times in four. Measured so far (log of
2026-12-18): the edited apogee runs spread 0.13 on the sheet task and 0.25 on the store task
(three runs each), inside that range, and score 0.17 on average, so there is room for the
gain. If the control reaches an edit as often as stock did (8 of 12), a task needs about 12
scored runs for 8 edited ones and gets there within 14 with probability 0.85.

## Counted per run

Acceptance; edited or not; `reaction_fired` lines for `spec-tests` with action `advise`; test-file writes (a
file-changing call whose path's base name is `*_test.go`, `test_*.py`, `*_test.py`,
`*.test.*` or `*.spec.*`, or lies under `test/`, `tests/` or `__tests__/`); test runs
(`run_tests` calls plus terminal commands matching `go test`, `pytest`, `unittest`,
`node --test`, `npm test`, `jest`, `vitest`); test runs after the first test-file write;
requests; wall time; how the run ended. The hidden suites enter the workspace only after the
agent's container has ended, so none of these counts can include them.

## Decision

Edited runs decide the gain; all scored runs are reported beside them and decide the floor.

- Win: on the rule-deep tasks the arm's mean over edited runs is at least 0.10 above the
  control's with a one-sided stratified permutation p below 0.05; at least half of its edited
  runs wrote a test file; its mean over all scored runs is not more than 0.03 below the
  control's; on the easy tasks that ship no specification file (event-schema-migration,
  export-pagination-gaps and storage-promise-migration; check each, and move one that does
  ship a specification to the next group) its pooled mean is at most 0.03 below the control's
  and its median requests and median wall time are at most 1.25 times the control's; on
  layered-config-loader and workflow-dsl-engine, which ship a `SPEC.md` so that the note
  applies there, its mean (workflow-dsl-engine: over edited runs) is not below the control's
  with a one-sided p below 0.10, and requests and wall time are reported without a bar. A win leads to building the `spec-test-nudge` key below.
- Loss: on the rule-deep tasks the arm's mean over edited runs is at least 0.10 below the
  control's with p below 0.05. The text is recorded as harmful in this form.
- Null: anything else. Recorded as "this placement shows no effect (or costs easy tasks
  without a gain)". The idea stays open: the key design below is filed as a parked issue with
  the figures, and the owner decides whether to build it for the every-request placement.

## The key a win leads to: `spec-test-nudge`

Enough to build it without further design. A bool config key, default false, file-only with a
`/settings` row, applied live, forced off by Bypass, seeded `spec-test-nudge: false` in the
config template, built site for site like `first-write-nudge` (config file, options, registry
row, template, engine config, live generation, sub-agent inheritance, settings row, manual).
Registry description: "After the first file write, end every request with a note asking the
model to keep a test file written from the task's specification and run it after every
change. Not a Floor guard: off until bench evidence turns it on."

Behaviour: from the main agent's first file-changing call on, every request whose tool menu
offers `write_file` and a runner (`terminal` or `run_tests`) carries the note above, word for
word, as a request-scoped engine note on the request's tail under the topic `spec tests`,
ahead of a wrap-up directive, never in the system message (which stays byte-identical with
the key on or off). No note before the first write (the first-write latch that
`first-write-nudge` uses), under Bypass, in Plan mode (no runner on the menu), for a sub-agent (depth 0
only), or while an agent wraps up. The note does not go away once a test file exists: it is
worded as a standing habit, and apogee looks for no specification and no test file itself.
The test file belongs in the project, beside its tests: a file that is kept and rerun is not
a scratch file, `run_tests` only runs workspace paths, and a Go test must sit in the module.
It never shares a request with the first-write note, which ends where it starts. The key then
needs its own arm: alone against stock and Bypass of one build, on these tasks, before any
default-on proposal; a default-on proposal must also answer that users get test files they
did not ask for.

## Acceptance

- The arm and its control ran in `hard-task-arms-bundle` with the run counts above, and the
  smoke run of `bench-lab-setup` showed the reaction firing.
- The share of scored attempts that were not edited is reported per arm and task. The two
  arms are identical up to the first write, so a clear difference means a fault in the bench,
  to be explained before any conclusion.
- The report gives, per arm and task, every count above, and the mean over all scored runs
  beside the mean over edited runs.
- The result is recorded here as a win, a loss or a null by the rule above, and the follow-up
  it names is filed: the `spec-test-nudge` key as apogee work on a win, a parked issue holding
  the key design and the figures on a null.
- The requests, wall time and test runs on the easy tasks are logged on
  `verification-depth-hard-tasks`.

## Log

- 2026-12-18 Airic Lenz: From the bench logs (bundle openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827, and the 45-minute bundle ...-20261217-203241). When the rival wrote its first test file: about 14, 19 and 17 minutes in, always 8 to 14 minutes after its first implementation file, which fits a note that arrives with a file write. Edited apogee runs so far (stock, the 45-minute runs mostly cut off by the limit): sheet 0.29, 0.13, 0.03; store 0.23, 0.53, 0.03; yard 0.10, 0.03; sample standard deviation 0.13 on sheet and 0.25 on store. Stock reached an edit in 8 of 12 rule-deep runs; no rule-deep run has had first-write-nudge on. On workflow-dsl-engine stock reached one in 16 of 27, Bypass 22 of 27, the note 25 of 27. Tasks with a SPEC.md besides the rule-deep three: workflow-dsl-engine, layered-config-loader, ledger-reconcile-spec. The hidden suites are written into the workspace only after the agent's container has ended.
- 2026-12-19 Airic Lenz: Parked 2026-12-19: the owner cancelled the shared bundle family (hard-task-arms-bundle). No run is planned. Pull it forward only after the reasoning-effort comparison (apogee-sim agentbench-effort-arm). Reasons: docs/reviews/retrospective-2026-12-19.md, 'Stop, or do not do'.
