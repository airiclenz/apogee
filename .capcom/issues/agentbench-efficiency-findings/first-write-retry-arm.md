---
title: "apogee-sim bench arm: first-write note after an empty reply vs always-on, stock and Bypass (could flip one on)"
status: open
type: task
priority: 1
deps: [hard-task-arms-bundle]
created: 2026-12-18T17:05:49Z
---

apogee has two ship-off keys that send the same short note while no file has been written:
"If this task needs new or changed files, do not plan the whole solution first: write a small
first file now with write_file (a skeleton of the main part is enough) and build on it step by
step." `first-write-nudge` sends it on every request from the start. `first-write-after-empty`
sends it only once a reply has come back empty: from that empty-reply retry on, on every
request, until the first file write. Bypass forces both off. This is apogee-sim work, run
inside `hard-task-arms-bundle`.

Why. On workflow-dsl-engine the always-on note cut aborts from 11 of 26 (stock) to 2 of 27
(`first-write-bench-arm`, 2026-12-17), but on the four easy tasks it scored 0.979 against
Bypass's 0.998 (p = 0.11), so "no drop against Bypass" was missed. Runs with an empty reply
before the first write did not become rarer; what rose was the share of empty-reply episodes
rescued at the first retry (15 of 21 against stock's 11 of 27, p = 0.045; 0.12 against
Bypass).

What the variant is, exactly. Before the first empty reply a run under
`first-write-after-empty` is byte-identical to stock. Its first retry, and every request
after it, is byte-identical to the always-on arm's: the model never sees the failed request,
so the rescue rate per empty-reply episode is the always-on arm's by construction. The variant
gives up only prevention, for which the evidence is weak (15 of 27 against 20 of 26 runs with
an empty reply, p = 0.15). On a run with no empty reply it sends nothing: in the 2026-12-16
run only 5 of 80 easy-task runs met one. A reply cut off at the output cap is not an empty
reply for this key; the cap retry stays an identical re-send.

Arms and runs: stock, Bypass, `first-write-nudge: true`, `first-write-after-empty: true`, with
the run counts of `hard-task-arms-bundle` (workflow-dsl-engine 40 per arm; easy tasks 10 per
task and arm; rule-deep tasks 6, 6, 10 to 14, and 4 per task).

## Power, fixed before the run (exact binomial and Fisher, alpha 0.05 two-sided)

- A key against the other key on aborts: if the variant truly aborts like Bypass (19 %) and
  always-on at 7 %, 40 runs detect it with probability 0.25 (100 per arm: 0.66). The two keys
  cannot be told apart on aborts. A tie is decided by rule, below.
- A key against stock, bar "at most half of stock's count", 40 runs, stock at 42 %: a key at
  7 % passes with probability 0.99, at 19 % 0.65, at 30 % 0.15, at 42 % 0.01.
- So a key that truly aborts like Bypass passes G1 two times in three: G1 measures whether
  the key closes stock's gap to Bypass, not whether it beats Bypass. G1 and G2 together pass
  such a key with probability 0.58, and a key with no effect on stock with under 0.01.
- Rescue at the first retry, per first-empty episode: 71 % against 42 % is detected with
  probability 0.46 at 27 episodes per arm and 0.69 at 40; pooling both key arms against
  stock plus Bypass gives 0.82 and 0.95. Episodes cluster within runs: upper bounds.

## Gates, per key K

- G1, gain: on workflow-dsl-engine K aborts in at most half as many runs as stock.
- G2, floor on the hard task: K's aborts are at most Bypass's plus 2 (a key truly equal to
  Bypass fails this 24 % of the time; one truly at 42 % fails it 95 %).
- G3, floor on the easy tasks: K has at most 2 more runs scoring below 0.95 than Bypass, of
  40 (equal keys fail 10 % of the time; 20 % low runs against 5 % fails 89 %). For
  `first-write-after-empty` a low run in which no request carried the note is stock's by
  construction and does not count; the report gives the count both ways.
- G4, rule-deep: descriptive. It blocks K only if K's share of rule-deep runs without any
  file edit is above stock's with a one-sided Fisher p below 0.10.

A key *qualifies* when it passes G1 to G4.

## Outcomes

1. The variant qualifies: propose `first-write-after-empty` for default-on (it sends less,
   so it wins a tie) and remove `first-write-nudge`. Exception: if always-on also qualifies
   and has fewer workflow-dsl-engine aborts with Fisher p below 0.05, propose always-on and
   remove the variant.
2. The variant does not qualify and always-on does: propose `first-write-nudge` for
   default-on and remove the variant.
3. Neither qualifies: nothing is proposed and `first-write-after-empty` is removed.
   `first-write-nudge` stays as an opt-in if it passed G1, recorded with the gate it failed;
   if it failed G1 too, the owner decides whether it goes.

A removed key is retired the way `retry-carries-reasoning` was: ignored on load, no warning.
A proposal goes to the owner; the flip itself is apogee work.

## Acceptance

- The four arms ran in `hard-task-arms-bundle` with its run counts; scored runs are named.
- Per arm on workflow-dsl-engine: aborts; runs with an empty reply before the first file
  write (the variant's rate should match stock's; say if it does not); first-empty episodes,
  and episodes rescued at the first, second and third retry (`reaction_fired` lines for
  `empty-response-recovery`); cap retries (`stream_reset` with no `reaction_fired`); mean
  acceptance.
- Per arm and task: requests that carried the note, counted as step 11 of
  `bench-lab-setup` says, and runs in which any request did.
- Easy tasks: per arm, the runs below 0.95, each with whether it carried the note.
- Rule-deep tasks: per arm, the score per run, runs without a file edit and how each ended.
- G1 to G4 are stated pass or fail per key, and one of the three outcomes is named.
- The result is logged on `reasoning-only-first-reply`.

## Log

- 2026-12-18 Airic Lenz: From the 2026-12-16 workflow-dsl-engine bundle. First-retry rescues whose reply changed a file: stock 1 of 11, Bypass 5 of 10, always-on note 5 of 15; the note's other 10 were reads or task lists, with the first write 1 to 3 turns later. So the note does not visibly turn the retry into a write. Cap retries: stock 2, Bypass 3, note 0. Counting trap for the acceptance line above: a stream_reset with no reaction_fired also matches a re-stream after an upstream fault (4, 3 and 4 in that bundle). Count a cap retry only when the attempt before the reset ended on finish_reason length. requests.jsonl records capped replies with empty_reply false, so that field misses them.
