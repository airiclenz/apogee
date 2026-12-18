---
title: A reply cut off before its answer ends the run as completed
status: done
type: bug
priority: 1
plan: 2026-12-18 - 00 - hard-task-completion-plan.md
created: 2026-12-18T17:05:49Z
closed: 2026-12-18T19:04:07Z
reason: Resolved by plan 2026-12-18 - 00 - hard-task-completion-plan (items 1 and 2), archived in 7f175e843
---

When the model's reply hits the output cap after only an opening line of visible text and with
no tool call, apogee takes that line as the final answer. The run ends as completed (headless
exit 0) with the task untouched.

Seen in apogee-sim bundle `openrouter-darkbloom-int4-qwen4-35b-a3b-20261218-101827`,
`transactional-store-script` rep 0 (Finding 2 of `rule-deep-spec-findings`): after two empty
replies and their recovery retries, a 32,768-token reply ended on `finish_reason: length`. Its
only visible text was "I've read the spec, the helper modules, and the tests. Now I'll
implement the parser and the store engine. First, the parser (`silo/parser.py`):". Exit 0,
nothing written, score 0.03.

Why nothing catches it today: the cap retry re-sends only a capped reply with no visible text
at all; a capped reply with text faults only on a sub-agent; the tool-use enforcer stands down
once the model has used a tool and never reads the finish reason.

## What is wanted

A reply is "cut off before its answer" when it ends on `length`, has no tool call, its visible
text is at most 256 estimated tokens, and that text is at most one eighth of what the reply
spent (the server's reported completion tokens, or the estimate of text plus reasoning,
whichever is larger). Both bounds are needed: a reply whose spend is mostly visible text (a
long answer, or a short one under a low cap on a model that does not reason) is not this shape
and stays exactly as today.

- The existing cap retry also fires for this shape: one re-send of the identical request, on
  the same once-per-Turn latch, at every depth. For this shape the re-send is decided after the
  post-response guards and Reactions have looked at the reply, not before them: a reply whose
  text holds a complete tool call that the tool-call salvage guard reads out is a reply with a
  tool call, runs that call as it does today, and is never re-sent.
- If the reply is still that shape once the latch is spent: at the top level its text is
  committed and shown as today, then one error names the cap, and the Exchange ends faulted
  (headless: the `message` line, then `error`, `run_finished.faulted: true`, exit 3). On a
  sub-agent nothing is committed and the delegate's capped-reply fault is returned, now saying
  that the retry ran.
- No config key. It sends the model nothing new, so it is engine behaviour under ADR 0046 and
  holds under Bypass (owner, 2026-12-18). ADR 0046 gets a dated amendment.

Fault text at the top level: `reply hit the output cap apogee set (N tokens) after only an
opening line of visible text[, after roughly M tokens of reasoning]; no complete tool call
arrived — the work was cut off, not finished; raise max-output-tokens: for this server or
narrow the task[ — retried once at N tokens and hit the cap again]`. It says "no complete tool
call arrived", not "no tool call": the model had most likely started one (next paragraph).

What this shape most likely is (bench log of 2026-12-18, and the code). The store reply ended
with its one line of text and then 9.4 s in which the server sent nothing, about 1,500 tokens
at that speed: most likely a `write_file` call the cap cut inside its arguments, which the
server never sent because it passes a tool call on only once it is complete (inferred: the
bench keeps no raw streams). apogee drops nothing here: every tool-call fragment that carries
an id or a name is kept and handed to the loop whatever the finish reason, and a call with cut
arguments would have arrived as a malformed call (`capped-tool-call-wording`), which this run
did not record. So on such a server "an opening line, then the cap" is how a cut-off tool call
looks, and this rule is the only place apogee sees it. Checked against 767 earlier bench
traces, the rule matches this one reply and no completed run's final answer (112 of 604 are
at most 256 tokens, the lowest text share among them 0.251 against the bound of 0.125).

What the re-send is worth (bench log of 2026-12-18): of six identical re-sends of the
neighbouring shape (cut off with nothing visible), two gave a usable reply and four came back
empty, which hands the Turn to empty-reply recovery. None has been seen for this shape. It is
a cheap second chance, not a proven remedy; `hard-task-arms-bundle` counts every one.

Not part of this issue: a long answer cut short (`cutoff-answer-unmarked`), a tool call cut
mid-arguments (`capped-tool-call-wording`), a note on the re-send (`cap-retry-note`, filed only
if `hard-task-arms-bundle` shows re-sends being cut again).

## Acceptance

- A scripted reply of that shape followed by a good reply: two identical requests, one stream
  reset, no error, the Exchange goes on.
- Two such replies in one Turn at the top level: the conversation ends with the second reply's
  text, one message event before one error naming the cap and the retry, the step result is
  faulted, and a headless run exits 3.
- The same on a sub-agent: no assistant message, the delegate fault text with the retry clause.
- A reply of that shape whose re-send comes back empty: empty-reply recovery treats the
  re-send like any empty reply, and the Exchange goes on when one of its retries answers.
- A reply of that shape whose re-send is cut off with nothing visible: the cap retry is
  spent, so that reply is an empty reply like any other. Where empty-reply recovery can fire
  (tools on the menu, retries left) it retries; once it has spent its retries or cannot fire,
  the Exchange ends faulted with the empty capped-reply error, which says the cap retry ran,
  and nothing is committed. On a menu without tools that is two requests and the fault.
- A capped reply with long reasoning, one short line and a complete `<tool_call>` block for an
  offered tool, on a native profile: one request for that Turn, no stream reset, the tool runs;
  with `tool-call-salvage: false` the same reply is re-sent once.
- A capped reply that is mostly visible text, a short capped reply with no reasoning and no
  usage, and a low pin filled with text each commit at the top level with one request and no
  fault.
- ADR 0046 carries the amendment and names it on its Status line and reading list; the manual's
  `max-output-tokens` paragraph and the headless exit-code section describe the rule.

## Log

- 2026-12-18 Airic Lenz: The rule checked against all 20 agent-bench bundles (767 apogee traces). One of 605 apogee exit-0 runs ended on a length reply: the store run above, 36 estimated text tokens against 32,768 reported, and the rule catches it. The other 604 final answers: 112 have 256 tokens or fewer, but none has a text share at or below one eighth (lowest 0.251), so the ratio bound does the separating. Finish reasons of 171 runs on v0.38.1 are inferred from their size. Untested: the data holds no real answer cut at the cap, and only one apogee reply of this shape. All 34 other capped replies without a tool call (any Turn) had no visible text, so today's cap retry already covers them. How well an identical re-send works: on workflow-dsl-engine (2026-12-16 bundle) 1 of 5 cap retries gave a usable reply and 4 came back empty; the one on sheet rep 0 worked. The store reply probably held a cut tool call: 9.4 s of silence between its last text and its end, where other long replies had at most 0.34 s (inferred, see capped-tool-call-wording). If so, 'and no tool call' in the fault text may mislead.
