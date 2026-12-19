---
title: A long answer cut short at the output cap is committed with no sign that it was cut
status: done
type: task
priority: 3
created: 2026-12-18T17:05:49Z
closed: 2026-12-19T16:42:07Z
reason: "A cut-off reply is marked in the TUI and in headless output, and a headless run continues it once (adr-0046-amend-1219). By that owner decision such a run no longer simply exits 0 as the acceptance says: 0 when the continuation finishes, 3 or 4 otherwise, with cut_off in run_finished."
---

When a top-level reply that is mostly visible text hits the output cap, apogee commits it as
the final answer: shown, saved, exit 0, no re-send. That is right (a human can ask for the
rest, and a second pass would write the same length again), but nothing tells the user it
was cut. The finish reason reaches Drivers only on the `usage` event; the TUI does not read
it, the message event carries only text, and `run_finished` has no member for it. A script
cannot tell a whole answer from a cut one without reading every `usage` line.

This is the case `cutoff-reply-ends-run` leaves as it is (owner, 2026-12-18: issue only).

## Direction

User-facing only; nothing the model is sent changes.
- The message event carries the finish reason, and the step result a flag that the
  Exchange's final committed reply ended on `length`.
- TUI: one note under the message: "reply was cut off at its output limit — ask for the rest,
  or raise max-output-tokens: for this server". Not written into the session record.
- Headless: `message.data.finish_reason`, `run_finished.cut_off` (always present), and the
  stderr summary ends `· cut off`. The exit code stays 0: a headless "write me a long
  document" that works today must not start failing.
- This widens the public event and result types; the manual's headless page documents the
  new members.

## Acceptance

- A scripted long reply ending on `length` shows the note in the TUI; one ending on `stop`
  does not.
- A headless run of it exits 0 with `run_finished.cut_off: true` and `· cut off` on stderr.
- The manual documents the members.

## Log

- 2026-12-19 Airic Lenz: 2026-12-19: a real case where the cut-off text was not an answer. apogee-sim bundle openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-194101 (build 8dd9998c1), reactive-sheet-engine, stock, turn 501: the last reply hit the 32,768-token cap with no tool call and 134,417 characters of visible text, a debugging monologue going in circles. The run ended as completed, exit 0, in the middle of its work (score 0.355, the bundle's best). cutoff-reply-ends-run rightly does not match it: the text is far over 256 tokens. Question for the owner: this issue keeps exit 0 for such a reply. Should a headless run that has tools, and whose last reply was cut off, go on or end faulted instead? run_finished.cut_off alone would let a script see it, but would not save the run.
- 2026-12-19 Airic Lenz: Owner's decision, 2026-12-19, answering the question above: yes. A headless run whose last reply was cut off continues once; if the reply is cut off again, the run ends faulted. This replaces the Direction's 'the exit code stays 0' for a second cut. The visible mark (TUI note, finish_reason, cut_off) ships with it.
- 2026-12-19 Airic Lenz: Landed in the working tree, uncommitted: message.data.finish_reason, run_finished.cut_off, the stderr summary's '· cut off' and the TUI note (display-only, watchers too); apogee headless continues a cut-off final reply once (run.Spec.ContinueCutOff, on by default, Bypass included), checks its budget first (exit 4), faults on a second cut (exit 3), and undoes as one step. Decision in adr-0046-amend-1219 and adr-0075-amend-1219.
