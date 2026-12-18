---
title: A tool call cut off at the output cap is answered as invalid JSON, without saying it was cut
status: open
type: task
priority: 3
created: 2026-12-18T17:05:49Z
---

When a reply hits the output cap in the middle of a native tool call's arguments, apogee
keeps the call (it has a name and an id), marks it malformed and answers it with "arguments
were not valid JSON (…); you sent: …". The loop goes on, and two such Turns in a row end the
Exchange faulted. That part is sound. The weakness is the wording: it does not say the call
was cut at the output cap, so the model may send the same oversized call (typically one
large `write_file`) again and hit the cap again.

Found while designing `cutoff-reply-ends-run`. Whether the rule-deep cap hits of 2026-12-18
were of this kind is not known yet (the raw streams are on the bench machine).

## Direction

When the reply's finish reason is `length` and its last tool call is malformed, the error
result says so: the call was cut off at the output limit of N tokens, and a large file should
be written in parts. This changes what the model reads after its own failed call, so check it
against the Floor-guard test of ADR 0071 decision 1 (tool-call repair is already a Floor
guard) before choosing between always-on and a ship-off key.

## Acceptance

- The raw streams of the three cap hits of bundle `…20261218-101827` are checked for
  tool-call deltas, and the result is recorded here.
- Either the wording is built (with the Floor-guard verdict recorded), or this issue records
  why it is not worth changing.

## Log

- 2026-12-18 Airic Lenz: The raw-stream check (bundle openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827) cannot be done: the bench keeps no raw streams, and apogee's trace has no event for partial tool-call arguments. There were two 32,768-token cap hits, not three (the third length reply was a history summary cut at 4,096). Sheet rep 0 turn 3 was all reasoning. Store rep 0 turn 5 ended with one line of text announcing silo/parser.py and then 9.4 s of silence, at that speed roughly 1,500 tokens: probably a write_file cut mid-arguments (inferred). apogee recorded no tool call for it, malformed or not, so on this endpoint a cut call may not reach the path this issue describes. A raw stream capture of one such reply would settle it.
