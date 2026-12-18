---
title: On a long run the model reads one file again and again while its earlier read is still in the conversation
status: open
type: task
priority: 3
created: 2026-12-18T18:23:45Z
---

On reactive-sheet-engine rep 0 of apogee-sim bundle
`openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827` the model read `src/sheet.js` 144
times in 700 requests; on transactional-store-script rep 1 it read `silo/engine.py` 41 times.
`prune-off-bench-arm` asked whether pruning old tool results drives this, and was closed
unrun: it does not. The counts (bench log of 2026-12-18 on that issue):

| The read came | `src/sheet.js` | `silo/engine.py` |
|---|---|---|
| after an edit of the file since its previous read | 26 | 10 |
| with the previous read pruned, and no edit since | 2 | 0 |
| with the previous read still whole in the conversation, and no edit since | 114 | 30 |
| as the first read | 1 | 1 |
| after a summary removed the previous read | 1 | 0 |

Of the 114 and 30, 22 and 13 had a terminal or other non-read-only call since the previous
read, and only 3 were whole-file reads, so the read cache's rule (such a call voids the cached
copy) is not the main cause either. Three in four reads of the most-read file came while the
model still had an earlier read of it.

Not known: whether these reads ask for lines the conversation already holds, or walk a large
file range by range (which is many reads by design), and what they cost in tokens.

## What is wanted

A finding first, no change to apogee. From the two traces, for every read of the third row:
the line range asked for, and whether an earlier read still in the conversation held those
lines in full. Then one of two ends:

- The reads are range walks, or repeat lines that a terminal command may have changed: record
  that and close.
- A clear share repeats lines the conversation still holds: name the remedy in a new issue. A
  remedy that changes what the model is sent (a note on the result, a stub in place of a
  repeat) ships off behind a key and needs its own bench arm against stock and Bypass.

## Acceptance

- The two traces are classified as above and the shares are recorded here.
- The issue is closed with the first end, or names the follow-up issue of the second.
