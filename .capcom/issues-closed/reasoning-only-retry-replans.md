---
title: A retry after a reasoning-only reply throws the reasoning away, so the model plans again from scratch
status: done
type: bug
priority: 1
deps: [efficiency-keys-bench-arm]
plan: 2026-12-16 - 00 - first-write-nudge-plan.md
created: 2026-12-12T12:14:34Z
closed: 2026-12-16T14:40:25Z
reason: "Folded into reasoning-only-first-reply by plan 2026-12-16 - 00 - first-write-nudge-plan (archived f6e8eafe8), item 6: retry-carries-reasoning and its reasoning carry were removed, the cap retry re-sends the identical request once; first-write-nudge is measured by first-write-bench-arm."
---

When the model ends a reply with reasoning only (no visible text, no tool call), apogee retries by
resending the same request, and the reasoning it already produced is thrown away. On a reasoning
model that drafts whole files inside its reasoning, the retry starts the plan again from nothing.
On one hard task this ate 72% of a 45-minute run and caused a timeout, twice. Across all runs it
discarded about 250,000 generated tokens, roughly 4,800 s of generation.

The same two recoveries are also why apogee scored better than pi on the hard tasks, so the
recoveries must stay. They need to become cheaper, not be removed.

## What happens

Two paths resend after a reasoning-only reply:

1. **The cap retry.** When a reply hits the output-token cap with reasoning only, `respondAndReview`
   in `internal/agent/loop.go` (around lines 686–696, `isCappedReasoningOnly`) resends the same
   request with the cap raised by `capRetryFactor = 2` (line 864), from `maxOutputTokenCap = 32768`
   (line 2163) to 65,536. `applyRetry` keeps only `resp.Text()`, so the reasoning is lost.
2. **Empty-response recovery.** When a reasoning-only reply ends below the cap, the Floor guard in
   `internal/floor/emptyreply.go` resends with the completion-check nudge
   (`prompts/completion-check-nudge.txt`), which asks the model to review the remaining steps.

In both cases the model reasons again from scratch, often for as long as the first time.

## Evidence

**Task `workflow-dsl-engine`** (JavaScript): implement `compile(source)` for a small workflow
language from a numbered specification of about 30 rules (lexer, parser, states, events, timers,
errors), in an empty `src/`. A large greenfield implementation. Claude Code scored 0.85 and 0.96;
apogee scored 0.04 and 0.00 and hit the 45-minute limit both times.

Repetition 0, turn by turn:
- Exploration took 38 s.
- Turn 5 took 30 minutes:
  - 530 s, 24,686 tokens, reasoning only. The reasoning ended in code
    (`…parseLine(machine, stack, tokens, line); if (stack.length > `). Empty-response recovery
    fired.
  - 702 s, 32,768 tokens, cut off at the cap. Cap retry.
  - 581 s, 28,505 tokens, which produced only a `task_list` call.
- Turn 6: 714 s cut off at the cap, a cap retry, then 16 s for one `lexer.js` edit.
- Turn 7: 69 s to write `parser.js` (18 KB).
- Turn 8's reasoning: "That draft got too complicated… rewrite parser.js from scratch". Then
  the 45-minute limit.
- About 1,946 of the 2,700 s went to replies that were thrown away.

Repetition 1:
- Turn 6 took 35 minutes:
  - 418 s, 19,189 tokens, empty; recovery fired.
  - 682 s, 32,768 tokens, capped; cap retry.
  - 1,001 s, **49,940 tokens** at the raised cap, which produced only a `read_file` of 15 lines
    and a failing `git_status`.
- In the remaining 6 minutes: 5 small edits and 3 whole rewrites of `engine.js` (30–38 KB each).
  It never ran `node --check` or the tests.
- There were no tool loops, and no other tool failures.

**Doubling the cap bought nothing.** Of the 5 replies to a cap retry across all runs, 4 fit inside
the original 32,768 tokens (2,924, 28,000, 28,505 and 1,824 tokens). The only one that used the
extra room was the 49,940-token reply above, and it produced nothing useful.

**Totals:**
- Cap retries and empty-response recoveries threw away 8 replies, about 234,000 tokens.
  Tool-call-repair retries added about 16,000 more.
- 51% of apogee's upstream time (3.8 of 7.4 hours) went to 34 replies over 8,000 tokens. pi had 12
  such replies.
- Generation cost about 19 ms per output token on this server for every agent, so output tokens
  are what drive wall time. Prompt processing is a small share.

**Why the recoveries must stay.** pi ends its run on any reply without a tool call. All 5 of pi's
low-scoring runs ended on a reasoning-only reply:
- `layered-config-loader` repetition 2: 0.04 against apogee's 0.93;
- `storage-promise-migration` repetitions 0 and 1: 0.30 against apogee's 0.97;
- `workflow-dsl-engine` repetitions 0 and 1: 0.04 each.

All 13 of opencode's agent errors were its own output-length stop. apogee hit the same shapes and
recovered every time. Two examples:
- `storage-promise-migration` repetition 1: a cap retry of 28,000 tokens, then it wrote the
  migration.
- Repetition 2: an empty recovery after 26,093 tokens, then the writes; acceptance 1.00.

In the 9 hard-task pairs where pi did not quit, pi matched apogee within 0.04 at about a third of
the time. So apogee's edge on hard tasks comes from these recoveries, not from more verification
(n = 14 pairs: likely, not certain).

One caveat on the comparison: Claude Code's runs show no thinking blocks. The proxy stripped its
`thinking` request field, so it most likely ran with reasoning off. Its wins on this task came
from many short calls (about 300) without long reasoning.

**What is not recorded.** The `usage` and `upstream_attempt` events do not carry the upstream
`finish_reason`. A reasoning-only reply that stops on `stop` cannot be told apart from one cut off
on `length` below the cap, and the analysis had to infer it.

## Directions seen so far (not prescriptions)

- Retry at the same cap rather than twice it. The data shows the raised room is almost never used
  well. This only shrinks a retry: lowest risk.
- On a reasoning-only retry, ask the model to write now rather than to review its remaining steps.
  `prompts/tail-write-implementation.txt` already exists for the loop breaker.
- Carry a bounded tail of the discarded reasoning, or a continuation, into the retry, so the model
  does not plan again from nothing.
- Log `finish_reason` on `usage` and `upstream_attempt` events.

The cap retry is engine behaviour and empty-response recovery is a Floor guard, so the bare loop
runs both. Any change must not make the bare loop worse. Changes to what the model sees on a retry
need measuring before they ship on. The storage-promise-migration recoveries above are the cases
that must keep working.

## How this was found

A head-to-head benchmark of four coding agents on one local model. Each agent ran stock and
headless in a fresh Linux container per run: apogee v0.38.1 (commit `c0b391cd1`) as
`apogee headless --format json --mode auto --no-save`, confined (bubblewrap), with only the web
tools disabled and the session-title call off; pi 0.79.8; Claude Code 2.1.341; opencode 1.19.6.
All four talked to the same server: Splash on an Apple-silicon Mac serving Qwen4-35B-A3B
(35B MoE, about 3B active, a reasoning model, UD-IQ4_XS quantisation, 196,608-token context,
default reasoning effort medium). A logging proxy between the agents and the server recorded
every request's latency and token counts and stripped sampling parameters, so the server's
defaults applied to every agent alike.

There were 32 tasks × 3 repetitions per agent (380 of 384 runs completed; one task's third
repetition was cut short). Each task is a small seeded repository in Go, JavaScript or Python with
a written request: fix bugs, refactor, migrate an API, or implement a module from a numbered
specification. Runs had a 45-minute wall limit. When an agent finished, a hidden acceptance test
suite it never saw scored the workspace as the fraction of checks passed. Mean acceptance over
95 paired runs: Claude Code 0.982, apogee 0.978, pi 0.954, opencode 0.889. 27 of the 32 tasks
were solved fully by every agent; the differences sit on five hard tasks.

The evidence below comes from apogee's JSONL event stream (`usage`, `reaction_fired`,
`stream_reset`, `tool_call`, `tool_result` events) and the proxy's per-request records. v0.39.0
changes none of the code named here.

## Acceptance

- A reasoning-only reply, whether capped or below the cap, no longer makes the model start its
  plan over from nothing. A test drives both paths through `internal/stubllm` and shows what the
  retry sends.
- A reasoning-only reply still never ends the run: the existing recovery tests pass.
- The `usage` and `upstream_attempt` events carry the upstream `finish_reason`.
- On the benchmark described above, `workflow-dsl-engine` no longer hits the 45-minute limit
  through repeated replanning, and apogee's acceptance on the other tasks does not drop.

## Log

- 2026-12-12 Airic Lenz: Plan 2026-12-12 - 00 - bench-efficiency-plan shipped the finish_reason on usage and upstream_attempt events, the cap retry at the same cap, and the reasoning carry on both reasoning-only retries behind the ship-off key retry-carries-reasoning (off; Bypass forces it off). Stays open until the bench arm efficiency-keys-bench-arm measures that key against Bypass on the benchmark; this issue depends on it.
- 2026-12-15 Airic Lenz: 2026-12-15 apogee-sim Agent bench Run 3 (OpenRouter qwen/qwen4-35b-a3b on Darkbloom int4, v0.40.0, 5 tasks × 5 reps, Bypass arm included): retry-carries-reasoning carried the reasoning on all 11 retries (Run 2: 14 of 14). Against Bypass: +0.075 mean acceptance, no task lost; workflow-dsl-engine 0.704 against Bypass 0.407 and stock 0.496. It still hit the 45-minute limit in 2 of 5 non-aborted workflow-dsl-engine attempts (stock 5 of 7), and the retried reply was not shorter (19.5k output tokens against Bypass's 15.5k). Nothing is significant (Fisher two-sided p = 0.56). The key stays off pending a workflow-dsl-engine-only re-run. Write-up: apogee-sim `docs/diagnostics/2026-12-15 - agentbench-run-3.md`.
- 2026-12-16 Airic Lenz: Folded into reasoning-only-first-reply under plan 2026-12-16 - 00 - first-write-nudge-plan.md: retry-carries-reasoning showed no gain (efficiency-keys-bench-arm; 15 of 26 workflow-dsl-engine aborts against stock's 11 on 2026-12-16) and is removed with its reasoning carry; the cap retry re-sends the identical request once. Preventing the reasoning-only first reply moves to reasoning-only-first-reply's first-write-nudge key, measured by first-write-bench-arm. Ready to close at the plan's closeout.
