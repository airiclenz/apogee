---
title: "apogee-sim bench arm: first-write-nudge measured again against stock and Bypass, 40 runs a side on one build (could flip it on)"
status: done
type: task
priority: 1
deps: [hard-task-arms-bundle]
created: 2026-12-18T17:05:49Z
closed: 2026-12-19T13:30:23Z
reason: "Closed unrun with hard-task-arms-bundle (owner, 2026-12-19). first-write-nudge stays off. One last run is worth it only if stalls remain after the reasoning-effort comparison and the 27B control; otherwise remove the key. Evidence for and against: docs/reviews/retrospective-2026-12-19.md, step 6."
---

apogee has a ship-off key, `first-write-nudge`, that sends one short note on every request
while no file has been written: "If this task needs new or changed files, do not plan the whole solution first: write a small
first file now with write_file (a skeleton of the main part is enough) and build on it step by
step." Bypass forces it off. This arm measures it again. It is
apogee-sim work, run inside `hard-task-arms-bundle`.

Why again. On workflow-dsl-engine the note cut aborts from 11 of 26 (stock) to 2 of 27
(`first-write-bench-arm`, 2026-12-17). It stayed off because on the four easy tasks it scored
0.979 against Bypass's 0.998 (p = 0.11), so "no drop against Bypass" was missed. Read run by
run (log of 2026-12-18 on `first-write-bench-arm`), of the five runs that scored under 1.0, four failed one check
(0.964 or 0.967, so not low runs by G3's bound of 0.95), a check that stock and Bypass fail as well (the storage check in 10 of 20 and 10 of 15 hosted runs,
the layered one in 2 of 20 and 2 of 15), in code written after the note was gone or in a
complete first file; one run (export-pagination-gaps, 0.714) is low and new. The easy-task cost of the
note therefore rests on one run, and 20 easy runs per arm could not settle it. This arm
repeats the measurement with 40 runs a side, on one build that also holds the cut-off reply
fix.

What is not known is how the note works. Runs with an empty reply before the first write did
not become clearly rarer (15 of 27 against 20 of 26, p = 0.15). More empty-reply episodes were
rescued at the first retry (15 of 21 against stock's 11 of 27, p = 0.045; 0.12 against
Bypass), but only 5 of those 15 rescuing replies changed a file (stock 1 of 11, Bypass 5 of
10); the other 10 were reads or task lists, with the first write 1 to 3 turns later. The
report gives the same counts again.

A variant was designed and not built: `first-write-after-empty`, a second key that sends the
same note only from the first empty-reply retry on, until the first file write. It was taken
out of the hard-task completion plan after the bench answers of 2026-12-18, for two reasons:
its purpose was to avoid the easy-task cost of the always-on note, which now rests on one run;
and 40 runs cannot tell the two keys apart on aborts (a true 19 % against 7 % is detected with
probability 0.25), so a tie rule would have picked between them. Its design is items 3 to 6 of
`docs/plans/2026-12-18 - 00 - hard-task-completion-plan.md` as committed in `16de3c2f5`. It is
built only on outcome 2 below.

Arms and runs: stock, Bypass and `first-write-nudge: true`, with the run counts of
`hard-task-arms-bundle` (workflow-dsl-engine 40 per arm; easy tasks 10 per task and arm;
rule-deep tasks 6, 6 and 6 to 14 per task: 6 when the early stop of `spec-test-bench-arm`
ends the further runs, otherwise until 8 runs are edited).

## Power, fixed before the run (exact binomial, alpha 0.05 two-sided)

- G1, bar "at most half of stock's count", 40 runs, stock at 42 %: the key passes with
  probability 0.99 if it truly aborts in 7 % of runs, 0.65 at 19 % (Bypass's rate), 0.15 at
  30 %, 0.01 at 42 %. So G1 measures whether the key closes stock's gap to Bypass, not
  whether it beats Bypass.
- G2: a key truly equal to Bypass fails it 24 % of the time; one truly at 42 % fails it 95 %.
- G3: a run that fails one check scores about 0.96 and is not a low run. Equal arms fail G3
  4 % of the time when 2.5 % of runs are low and 10 % when 5 % are; a key with 10 % low runs
  against 2.5 % fails 58 %, with 15 % fails 85 %, with 20 % against 5 % fails 89 %.
- Rescue at the first retry, per first-empty episode: 71 % against 42 % is detected with
  probability 0.46 at 27 episodes per arm and 0.69 at 40. Episodes cluster within runs: upper
  bounds. Descriptive, no gate.

## Gates

- G1, gain: on workflow-dsl-engine the key aborts in at most half as many runs as stock.
- G2, floor on the hard task: the key's aborts are at most Bypass's plus 2.
- G3, floor on the easy tasks: the key has at most 2 more runs scoring below 0.95 than
  Bypass, of 40.
- G4, rule-deep: descriptive. It blocks the key only if its share of rule-deep runs without
  any file edit is above stock's with a one-sided Fisher p below 0.10. It counts every scored
  rule-deep run of the key, at least 18, against stock's 18.

## Outcomes

1. The key passes G1 to G4: `first-write-nudge` is proposed to the owner for default-on, with
   the figures. The flip itself is apogee work.
2. The key passes G1 and G2 and fails G3, G4 or both: it stays off, recorded with each gate
   it failed. For a failed G3: if at least two of its low easy runs failed in a file written
   while the note was still being sent, the variant `first-write-after-empty` is filed as
   apogee work and measured in its own arm; if not, the owner decides on one more easy stage
   of the same size, pooled with this one; no third. For a failed G4: the runs without an
   edit are listed with how each ended, and the owner decides on one more rule-deep stage of
   the same size for stock and the key, pooled with this one; no third.
3. The key fails G1 or G2, whatever G3 and G4 say: it stays an opt-in, recorded with the gate it failed, and the
   owner decides whether it goes.

## Acceptance

- The three arms ran in `hard-task-arms-bundle` with its run counts; scored runs are named.
- Per arm on workflow-dsl-engine: aborts; runs with an empty reply before the first file
  write; first-empty episodes, and episodes rescued at the first, second and third retry
  (`reaction_fired` lines for `empty-response-recovery`), each rescue with whether its reply
  changed a file; cap retries (a `stream_reset` whose attempt before it ended on
  `finish_reason: length`; a `stream_reset` with no `reaction_fired` also matches a re-stream
  after an upstream fault); mean acceptance.
- Per arm and task: requests that carried the note, counted as step 11 of
  `bench-lab-setup` says, and runs in which any request did.
- Easy tasks: per arm, the runs below 0.95, each with whether the failing code was written
  while the note was still being sent; and per task and arm the runs that failed exactly one
  check, beside the rate of that check's failure in earlier bundles.
- Rule-deep tasks: per arm, the score per run, runs without a file edit and how each ended.
- G1 to G4 are stated pass or fail, and one of the three outcomes is named.
- The result is logged on `reasoning-only-first-reply`.

## Log

- 2026-12-18 Airic Lenz: From the 2026-12-16 workflow-dsl-engine bundle. First-retry rescues whose reply changed a file: stock 1 of 11, Bypass 5 of 10, always-on note 5 of 15; the note's other 10 were reads or task lists, with the first write 1 to 3 turns later. So the note does not visibly turn the retry into a write. Cap retries: stock 2, Bypass 3, note 0. Counting trap for the acceptance line above: a stream_reset with no reaction_fired also matches a re-stream after an upstream fault (4, 3 and 4 in that bundle). Count a cap retry only when the attempt before the reset ended on finish_reason length. requests.jsonl records capped replies with empty_reply false, so that field misses them.
