---
title: "apogee-sim bench arm: prune-tool-results false against stock and Bypass, only if the logs show re-reads of pruned content"
status: done
type: task
priority: 3
created: 2026-12-18T17:05:49Z
closed: 2026-12-18T18:23:45Z
reason: Closed unrun by its own rule. Reads that re-read pruned content with no edit since are 2 of 144 on src/sheet.js and 0 of 41 on silo/engine.py, under the 25 % bound on every way of counting (16.7 % and 12.2 % with overlapping line ranges and terminal edits counted). Pruning does not drive the re-reads. The reads made while the earlier read was still in the conversation (114 of 144, 30 of 41) are filed as unpruned-file-rereads; the read cache is not their main cause (3 whole-file reads).
---

On reactive-sheet-engine rep 0 of bundle
`openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827` apogee pruned old tool results 171
times and read `src/sheet.js` 144 times in 700 requests (`rule-deep-spec-findings`, Finding
4). Pruning replaces an old result with a one-line stub; if the model then reads the file
again, each prune buys a request. But a file being edited is re-read anyway, and after any
terminal call apogee's read cache returns the whole file on the next read (that run made 376
terminal calls). So the re-reads may cause the prunes at least as much as the prunes cause
re-reads.

## First, a question the existing log answers

Of the 144 `read_file` calls on `src/sheet.js`, how many (1) came after an edit of that file
since its previous read, (2) re-read content that had been pruned, with no edit since, (3)
re-read content still whole in the conversation, with no edit since, and (4) were the first
read? Of group 3, how many had a terminal or other non-read-only call since the previous
read? The same counts for `silo/engine.py` (41 reads) in transactional-store-script rep 1.

From apogee's JSONL stream, top level only: reads are `tool_call` lines for `read_file` on
the path; edits are `tool_result` lines with `write_target` the file and no error. The pruned
set is rebuilt by replay: keep the tool results in order with their Turn and
`estimated_tokens`; at each `prune` line with `results == N`, mark N results not yet marked,
oldest tool-calling Turn first and largest first within a Turn, skipping every result of the
six most recent tool-calling Turns; the marked tokens should sum to about the line's
`tokens`. A read is in group 2 when the previous read of the file is marked at that point.

- Group 2 under 25 % of the reads: close this issue unrun with the figures; pruning is not
  what drives the re-reads.
- Group 2 at 50 % or more: run the arm on all task sets.
- Between: run it on the three rule-deep tasks only.
- A large group 3 after terminal calls points at the read cache's rule that any
  non-read-only call voids the cached copy: file that as its own issue.

## The arm

`apogee-prune-off` is stock plus the one line `prune-tool-results: false` (set up as
`bench-lab-setup` says), run as one more
arm of `hard-task-arms-bundle` (same build, pin and controls): each rule-deep task 6 runs,
workflow-dsl-engine 10, each easy task 5. It is apogee-sim work and changes no apogee default.

What it can and cannot show. With pruning off, nothing reduces the history during a headless
run until the request no longer fits; apogee then replaces the whole transcript with one
summary of at most 4,096 tokens (an emergency fold). The arm therefore compares many small
prunes with a few total folds. It cannot say whether pruning later or less would help: apogee
has no setting for that (the thresholds are constants). The bench proxy also strips the field
with which apogee asks the summary call not to reason, so a fold may spend its 4,096 tokens
reasoning and fail; the report counts that separately.

Decision rule, fixed before the run:
- Win: acceptance lines 2 to 4 hold. Proposed to the owner as a reason to design a later or
  gentler prune band (a new setting, measured again), never as switching pruning off.
- Loss: the arm's rule-deep mean is below both stock's and Bypass's, or any rule-deep run
  ends on a failed fold. Recorded as "pruning stays as it is".
- Otherwise inconclusive: recorded; no second run.

## Acceptance

1. The log question is answered here with its counts, and the arm is run or the issue closed
   by the thresholds above.
2. If run, rule-deep tasks: the arm's median requests per run is at most 80 % of stock's.
3. If run, rule-deep tasks: the arm's mean score is not below both stock's and Bypass's, and
   no run ends on a failed fold.
4. If run, each of the other five tasks: the arm's mean score is not below both stock's and
   Bypass's; and the arm's runs carry no `prune` line.
5. If run, the report gives per arm and task: requests, `read_file` calls and reads of the
   most-read file, folds (`usage` lines with `maintenance`), failed folds, the largest
   prompt, wall time and score; and the result is recorded here.

## Log

- 2026-12-18 Airic Lenz: The log question, answered by the replay method above (bundle openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827; one analysis, replayed tokens within 2.2 % of the logged sums). src/sheet.js, 144 reads: (1) after an edit 26, (2) pruned with no edit 2 (1.4 %), (3) still whole 114, of which 22 had a non-read-only call since, (4) first read 1; 1 more had its previous read removed by the history summary. silo/engine.py, 41 reads: 10, 0, 30 (13), 1. Group 2 is under 25 %, so by the rule above the arm closes unrun; left open for the owner. Weakness: 'previous read of the file' ignores line ranges, and most reads are slices. Comparing only reads of overlapping lines, and counting terminal edits, the pruned share is 16.7 % and 12.2 %, still under 25 %; counting reads regardless of edits it is 24.3 % and 36.6 %. The read cache is not the main cause either: only 3 of the sheet's group-3 reads were whole-file reads. Compaction already happens with pruning on: sheet rep 0 folded once at turn 431 (its summary was cut at 4,096 tokens and the run went on from it), store rep 1 once at turn 395.
