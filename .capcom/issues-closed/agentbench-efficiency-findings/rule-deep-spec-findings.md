---
title: "On rule-deep spec tasks apogee scores 0.10-0.29 where a rival reaches 0.87-0.97: it writes no spec-derived tests, and cut-off and empty replies end runs"
status: done
type: task
priority: 2
created: 2026-12-18T16:19:16Z
closed: 2026-12-18T17:05:49Z
reason: "Split 2026-12-18, each finding filed with a direction. Finding 1 (no tests written from the spec): spec-test-bench-arm, a bench arm first, with the spec-test-nudge key design held in that issue. Finding 2 (a cut-off text reply ends the run as completed): cutoff-reply-ends-run, fixed by plan 2026-12-18 - 00 - hard-task-completion-plan.md; side findings cutoff-answer-unmarked and capped-tool-call-wording. Finding 3 (32,768-token reply cap): reply-cap-bench-arm, and pinned-cap-exceeds-window for a defect the arm exposed. Finding 4 (pruning and re-reads): prune-off-bench-arm, gated on a question the existing log answers. Finding 5 (empty replies end runs): reasoning-only-first-reply and first-write-retry-arm. All arms share hard-task-arms-bundle. Also filed: stock-below-bypass-aborts. Not worth changing, from 'What did not differ': writing in sections (apogee already writes in pieces once it starts; the rival's single 1,350-line write is not a lesson) and reading first (both agents read the spec and every seeded file before the first write)."
---

On three new rule-deep specification tasks, a rival agent in apogee-sim's agent bench scored
0.87 to 0.97 where stock apogee scored 0.10 to 0.29, on the same model and endpoint. Reading the
runs side by side shows one working habit apogee lacks (writing its own tests from the spec), two
ways a run ends early with the task untouched (a cut-off text reply taken as the final answer, and
empty replies), and two costs that may slow it (the 32,768-token reply cap and context pruning).
These are observations with directions, not designed work. Each is worth a measured arm before
anything ships; anything that changes what the model is sent ships off until then.

The rival is left unnamed here on purpose: the point is what it does, not which product it is.
apogee-sim's records of the bundle below name every arm.

## The benchmark

apogee-sim agent bench bundle `openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827`
(2026-12-18): six coding-agent CLIs, each stock and headless in a fresh Linux container per run.
apogee ran as `apogee headless --format json --mode auto --no-save`, confined, build
`v0.40.0+6112.g5261e3b1ca6d` (the same engine code as `ae9e125c0`; only docs changed since).
Every arm used the same hosted endpoint: OpenRouter `qwen/qwen4-35b-a3b` pinned to the Darkbloom
int4 provider (196,608-token context, 65,536 max completion tokens), with a logging proxy that
strips sampling parameters. 90-minute wall limit per run, 2 repetitions per task and arm.

The tasks are apogee-sim Task Pool v4's three rule-deep tasks. Each seeds a `SPEC.md` of numbered
rules for an invented language, a stub with the public API, small finished helpers with unit
tests, a command-line tool and an example; the agent writes the parser and a stateful engine
whose rules interact (about 770 seeded lines each):

- `reactive-sheet-engine` (JavaScript): formulas in nested groups, dynamic dependencies, loops,
  watches, edge-triggered rules, batches, undo. 30 hidden checks.
- `transactional-store-script` (Python): tables with references and checks, immediate and
  deferred triggers, savepoints, an outbox. 29 checks.
- `yard-event-simulator` (Go): priority queues, preemption and resume, closings, time limits, a
  fixed order within one instant. 28 checks.

A hidden acceptance suite the agent never sees scores the finished workspace as
(checks passed + 1) / (checks + 1), so an untouched workspace scores about 0.03.

## Results

| Task | apogee rep 0 | apogee rep 1 | rival rep 0 | rival rep 1 |
|---|---|---|---|---|
| reactive-sheet-engine | 0.29 (68 min) | 0.03, faulted on empty replies (9.5 min) | 0.87 (34 min) | 0.03, empty final reply |
| transactional-store-script | 0.03, ended on a cut-off text reply (8.4 min) | 0.23 (58.5 min) | 0.03, empty final reply | 0.03, empty final reply |
| yard-event-simulator | 0.10 (35 min) | 0.03, faulted on empty replies (9.7 min) | 0.93 (29.5 min) | 0.97 (41 min) |

- No run hit the 90-minute limit. One apogee yard attempt did: it ran the full 90 minutes, would
  have scored 0.21, and was voided by the bench because one upstream request failed. The retry is
  the 0.10 above.
- The other four agents edited nothing in all 24 of their runs: each stalled on its first large
  write turn (a reply cut at its output cap, or an empty reasoning-only final reply).
- An earlier bundle with a 45-minute limit (`openrouter-darkbloom-int4-qwen4-35b-a3b-20261217-203241`)
  had apogee's best at 0.53 on store, cut off by the limit; the 90-minute limit let apogee finish
  but did not raise its scores.
- Every edited run was rescored from a copy of its workspace and matched; host load did not
  distort the scores. The checks the rival failed on yard test plain `SPEC.md` text (it accepts
  `plan p a`, which rule R5's grammar rejects; one run executes `repeat 0` once).

## Finding 1: apogee writes no tests of its own from the spec

The rival turned the numbered rules into test files and reran them; apogee checked its work with
one-off commands and the repository's own tests, which cover only the finished helpers.

| Edited run | Test-file writes | Test runs | Score |
|---|---|---|---|
| rival, sheet rep 0 | 1 (`test/sheet.test.js`) | 19 | 0.87 |
| rival, yard rep 0 | 2 (`pkg/yard/scenario_test.go`) | 14 | 0.93 |
| rival, yard rep 1 | 10 (`/tmp/yt/r15_test.go`, `edge_test.go`, ... one per rule group) | 40 | 0.97 |
| apogee, sheet rep 0 | 0 | 2 `run_tests` + 8 in the terminal; 376 terminal calls in all, mostly one-off `node -e` probes | 0.29 |
| apogee, store rep 1 | 0 | 17 in the terminal | 0.23 |
| apogee, yard rep 0 | 0 | 6 in the terminal | 0.10 |

apogee's yard run ended: "`go build ./...`, `go vet ./...` and `go test ./...` all pass, and both
example scenarios play end to end" — and scored 2 of 28 checks. The visible tests passed because
they test the helpers, not the engine.

Why: the default prompt says "Verify by running: after a change, run the project's own tests,
build or linter" (`internal/config/defaults/prompt.txt:8-11`), and the orientation puts "temp,
probe and test-scaffold files" in the scratch dir (`internal/agent/prompts/orientation.txt:3`).
Nothing asks for tests derived from a spec, or for a check file kept and rerun.

`verification-depth-hard-tasks` (parked) found apogee verifying more than pi for the same score.
This is the other side: here the kind of verification differs, and the agent that kept spec-derived
tests scored three to nine times higher.

Direction (untested): a ship-off prompt line, when the task carries a written specification, to
turn its rules into a test file early and rerun it after each change. Measure on these three tasks
and on the easy ones, where it could cost turns.

## Finding 2: a cut-off text reply ends the run as if it were the answer

`transactional-store-script` apogee rep 0, Turn 5, after reading every seeded file:

1. A 24,489-token reply came back empty: `empty-response-recovery` retried with the nudge.
2. A 12,380-token reply came back empty: recovery retried again.
3. A 32,768-token reply hit the output cap (`finish_reason: length`). Its only visible text was
   "I've read the spec, the helper modules, and the tests. Now I'll implement the parser and the
   store engine. First, the parser (`silo/parser.py`):". No tool call.
4. The Exchange ended: `run_finished` exit 0, nothing written, 8.4 minutes, score 0.03.

Why it slips through every guard (HEAD `5261e3b1c`):

- The cap retry fires only on a capped reply with no visible text (`isCappedReasoningOnly`,
  `internal/agent/loop.go:1027-1036`).
- `replyFault` faults a capped text reply only for a delegate (`loop.go:1064-1075`,
  `cappedDelegateReplyErrFmt`, "a truncated answer is not a result"); at depth 0 it is a final
  answer.
- The tool-use enforcer (`internal/floor/tooluse.go`) never fires once the model has used a tool
  (`hasEverUsedTools`), and ignores the finish reason.
- Narration detection exists (`floor.ClosingShapeOf`, `ShapeNarration`,
  `internal/floor/closingshape.go:46`, "now i", "i'll", "let me" on the last line) but labels only
  a sub-agent's ending.

Direction (untested): treat a depth-0 reply that hit the cap with text and no tool call like the
delegate case, a truncated answer rather than a result: retry it once, or end the run faulted
instead of completed. A reply apogee itself cut off is broken, not steered, so this may belong
with the Floor guards (ADR 0071 Decision 1 (c) decides); the owner decides.

## Finding 3: the 32,768-token reply cap is below what these tasks use

apogee caps every reply at 32,768 tokens (`maxOutputTokenCap`, `internal/agent/loop.go:2334-2337`,
"a reply past ~32k tokens is a runaway rather than an answer"), unless the server entry pins
`max-output-tokens:`. The endpoint allows 65,536.

- The rival's good runs used replies of up to 57,567 tokens (sheet), 36,092 and 45,696 (yard).
  On sheet it wrote `src/sheet.js` in one 1,350-line write.
- apogee's replies hit the cap 3 times in these runs (sheet rep 0 twice, store rep 0 once), and
  the store one ended the run (Finding 2).
- On a reasoning model, a reply that drafts a file in its reasoning and then writes it can pass
  32k without being a runaway.

Direction (untested): an apogee-sim arm with `max-output-tokens: 65536` on these tasks, against
stock, to see whether the cap costs runs. The cap is not a model-facing prompt change, but it
changes what the model can do, so it is measured before any default moves.

## Finding 4: pruning makes apogee re-read the same files

On sheet rep 0, `autoPrune` (`internal/agent/prune.go`) fired 171 times, about 30,000 tokens
each, replacing old tool results with "[pruned: N lines … — re-run the call if you need it]".
The run made 700 requests and 230 `read_file` calls on 14 distinct files; `src/sheet.js` alone
was read 144 times. Store rep 1: 135 prunes, 73 reads (`silo/engine.py` 41 times). The rival's
good runs made 104 to 148 requests and held up to about 181,000 prompt tokens.

Part of this is normal: a file being edited is re-read. But pruning starts at 70% of the History
allocation (`pruneHighFraction`, `internal/context/prune.go`) on a 196,608-token window, and every
re-read costs a request on a slow endpoint.

Direction (untested): an arm with `prune-tool-results: false`, or a higher threshold, on these
tasks; compare requests, wall time and score.

## Finding 5: empty replies still end runs

Two of apogee's six runs (sheet rep 1, yard rep 1) faulted on four empty replies in a row, 14,000
to 22,000 reasoning tokens each, after recovery spent its 3 retries. Both had read the seeded files
and not yet written anything. The stock arm runs with `first-write-nudge` off; on
workflow-dsl-engine that key cut aborts from 11 to 2 of 26 (`first-write-bench-arm`). These two
runs are more cases of the shape that key targets, on a new kind of task.

## What did not differ

- **Writing in sections.** apogee also writes in pieces once it starts (33 writes on store rep 1,
  36 on yard rep 0), while the rival wrote sheet in one 1,350-line write. Not a lesson.
- **Reading first.** Both read the spec and every seeded file before the first write (apogee 12
  to 13 tool calls, the rival 9 to 13 commands). The rival also ran the existing build and tests
  before writing.

## Caveats

- Small sample: three good rival runs on two tasks, three edited apogee runs.
- The rival stalls too: half its runs edited nothing, ending on an empty reasoning-only reply.
- The rival calls the endpoint through the Responses API, apogee through chat completions; their
  reply limits and reasoning handling may differ in ways the logs do not show.

## Acceptance

- Each finding is either filed as its own child of `agentbench-efficiency-findings` with a
  direction to build or measure, or recorded here as not worth changing, with the reason.
- Any change to what the model is sent ships off and gets an apogee-sim arm on these three tasks
  before a default-on proposal.

## Log

- 2026-12-18 Airic Lenz: Corrections from the bench logs (bundle openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827); the text above stays as written. Finding 3: apogee's replies hit the 32,768-token cap twice, not three times (sheet rep 0 turn 3, store rep 0 turn 5); the third length reply, sheet rep 0 turn 431, was a history summary cut at 4,096. Finding 4, size: the 171 prunes on sheet rep 0 removed 243,137 tokens in all, median 192, largest 30,941, not about 30,000 each. Finding 4, title: the log does not support that pruning makes apogee re-read the files; 2 of 144 reads of src/sheet.js and 0 of 41 of silo/engine.py followed a prune of the previous read (figures on prune-off-bench-arm).
- 2026-12-19 Airic Lenz: Correction from the traces of bundle openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827; the title, the close reason and the text above stay as written. Finding 1 ("apogee writes no tests of its own from the spec", also in the title, the introduction and the close reason) holds only for test files in the project. Two of the three edited apogee runs wrote checks from the spec in the scratch directory: sheet rep 0 accept.js (63 checks, run about 20 times) and store rep 1 verify_store.py (checks against SPEC.md, run 8 times). Both passed in full at the end, while the hidden suites scored 0.290 and 0.233. Only yard rep 0 wrote none. So the gap is in what the tests covered, not in whether there were any. spec-test-bench-arm now gives this as its reason.
