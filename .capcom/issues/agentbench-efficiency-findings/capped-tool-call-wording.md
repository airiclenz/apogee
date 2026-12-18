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

Found while designing `cutoff-reply-ends-run`. The rule-deep cap hits of 2026-12-18 were not
of this kind as far as apogee could see (log of 2026-12-18): there were two, one all reasoning,
and one that ended with a line of text and then 9.4 s of silence, probably a `write_file` cut
inside its arguments that the server never sent. apogee recorded no tool call for it. By the
code, apogee keeps every tool-call fragment that carries an id or a name and hands the call to
the loop whatever the finish reason, so the path above is reached only where the server
streams a call's arguments as they are generated; the bench endpoint seems to hold a call back
until it is complete. There the cut call reaches apogee as "an opening line, then the cap",
which `cutoff-reply-ends-run` handles. No case of the path above has been seen on the bench.

## Direction

When the reply's finish reason is `length` and its last tool call is malformed, the error
result says so: the call was cut off at the output limit of N tokens, and a large file should
be written in parts. This changes what the model reads after its own failed call, so check it
against the Floor-guard test of ADR 0071 decision 1 (tool-call repair is already a Floor
guard) before choosing between always-on and a ship-off key.

## Acceptance

- A raw stream of one reply cut off inside a tool call is captured (a logging proxy in front
  of an endpoint in use, or a local server), and what the server sent of the call is recorded
  here. The bundle of 2026-12-18 kept no raw streams, so its cap hits cannot answer this.
- Either the wording is built (with the Floor-guard verdict recorded), or this issue records
  why it is not worth changing.

## Log

- 2026-12-18 Airic Lenz: The raw-stream check (bundle openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827) cannot be done: the bench keeps no raw streams, and apogee's trace has no event for partial tool-call arguments. There were two 32,768-token cap hits, not three (the third length reply was a history summary cut at 4,096). Sheet rep 0 turn 3 was all reasoning. Store rep 0 turn 5 ended with one line of text announcing silo/parser.py and then 9.4 s of silence, at that speed roughly 1,500 tokens: probably a write_file cut mid-arguments (inferred). apogee recorded no tool call for it, malformed or not, so on this endpoint a cut call may not reach the path this issue describes. A raw stream capture of one such reply would settle it.
