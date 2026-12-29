---
title: Changing the system message mid-session makes the server re-process the whole conversation
status: done
type: task
priority: 2
deps: [efficiency-keys-bench-arm]
created: 2026-12-12T12:14:34Z
closed: 2026-12-29T08:59:22Z
reason: "stable-system-message defaults to auto: on for a server with a local address, off for a hosted one (adr-0072-amend-1229). The pruning question moved to task-list-pruned-early."
---

Some of apogee's requests change the system message, which sits at the very start of the prompt. A
server that reuses the prompt prefix from the previous request (llama.cpp's prompt cache, Splash's
KV cache) can then reuse only the first few thousand tokens, and has to process the whole
conversation after them again. In the run described below this happened 32 times. About 242,000
prompt tokens were processed again, about 530 s at that server's rate. The largest single event
re-processed 59,000 tokens at turn 84 of one run. pi, run on the same server, had none.

The cost grows with conversation length and with slower prompt processing, so it is larger on
slower machines and longer sessions than in this run.

## What happens

- apogee rebuilds the system message for every request (`buildRequest`, `requestMessages` in
  `internal/agent/`). The task-list standing block is one of its rows: `internal/agent/standingblocks.go`
  line 79, `{name: "task list", …, ridesAlong: true, committed: true}`. When the task list changes,
  the system message changes.
- `Request.InjectContext` (`internal/domain/request.go:297`) appends to the system message
  (`appendOrCreateSystem`) whenever the conversation ends in a tool result. In an agentic loop the
  conversation almost always ends in a tool result, and this is the path taken by an
  empty-response-recovery retry and by a deferred correction.

## Evidence

The proxy logged the cached and uncached prompt tokens per request.
- Every `task_list` call at turn N is followed, at turn N+1, by the cached prefix falling back to
  6,848 tokens. That is just the system prompt plus the tool menu.
- Each empty-response retry, and the request after it, fell back the same way.
- Apart from these events apogee caches very well: 96.7% of later requests' prompt tokens came from
  the cache (pi: 91.2%).
- There are no timestamps in the prompt (`{{datetime}}` renders the date only), no tool reordering,
  and old reasoning is not re-sent.
- Generation dominated this server's time (about 19 ms per output token against about 2 ms per
  uncached prompt token), which is why the total here is modest.

One small effect is unexplained, because request bodies were not recorded. At its first request
apogee had about 500–900 prompt tokens processed uncached in every run, and pi did not. That is
about 1–2 s per run. The tool menu's size also varied slightly between runs (5,937–6,004 tokens),
which stops cross-session cache reuse early.

## Direction seen so far (not a prescription)

Request-scoped text could ride on the tail of the conversation rather than in the system message.
The existing `Request.NoteOnTail` seam does this already for the wrap-up directive (ADR 0076 D6
addendum; `internal/agent/subagent.go:518`). Every `task_list` tool result already shows the list,
so the system-message copy may be redundant while the conversation holds it.

Moving text changes where the model reads it, so this touches what the model sees and needs
measuring. The wrap-up precedent suggests the tail is read at least as reliably.

## With the key on: a smaller cost remains

`stable-system-message` ends the large re-reads, but adds small ones. `stampRequestTail` (`internal/agent/loop.go`)
puts the task list on the end of every request, and the note is not part of the stored conversation. The next request
therefore differs from the one before from the place where the list stood, and the server reads everything after that point again.

Measured on Splash with Muse Glimmer 1.5 (apogee v0.42.0, 24 runs per arm on eight tasks, 2026-12-27):

| | Stock | `stable-system-message` |
|---|---|---|
| Requests after a `task_list` call, of them read again from the start | 37, 37 | 32, 0 |
| Later requests that read more than 600 tokens of the previous prompt again | 0 | 177, all after a `task_list` call |
| Tokens read again in those | 0 | 303,010 |
| Time in the two kinds of re-read, all 24 runs | 131 min | about 34 min (estimate) |

The counts are measured. That the moving note causes them is inferred from the counts and the code; request bodies were not recorded.

**Built on 2026-12-27, benched on 2026-12-28** (`adr-0072-amend-1227`): the list is no longer sent again while the conversation still
holds the newest `task_list` result, which already shows it. It goes on the tail only once that result has left the conversation,
for example after pruning or folding. A test reproduces the mechanism: before the change, from the second request after a `task_list` call on,
every request differed from the one before at the moved note, and now each one extends it. The bench on six
tasks that use the task list (18 runs per arm, apogee-sim Note `run-20261227-205217`) had no such re-read left, and no loss in score, although
the model now sees the list less often and farther from the end.

**What remains:** pruning takes the oldest results first and does not spare the list. On a long run or a small context window the
list result is stubbed in the first prune, and the small re-reads then come back on every request until the next `task_list` call.
Sparing the held list from pruning would remove them. It would cost no extra tokens, since the list is sent either way, but the
model would then not get its reminder at the end of a long conversation. Not decided.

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

- Between two requests of one turn, and between turns, apogee's system message stays
  byte-identical unless the session's configuration changes. A test asserts that across a
  `task_list` call, an empty-response retry and a deferred correction.
- The information those paths carry still reaches the model, and a test shows where.
- On a server with prefix caching, the request after a `task_list` call reuses the cached prefix up
  to the previous request's end.

## Log

- 2026-12-12 Airic Lenz: Plan 2026-12-12 - 00 - bench-efficiency-plan moved the task list and InjectContext's tool-tail fold to the tail of the conversation behind the ship-off key stable-system-message (off; Bypass forces it off), keeping the system message byte-identical within a session with it on. Stays open until the bench arm efficiency-keys-bench-arm measures that key against Bypass on the benchmark; this issue depends on it.
- 2026-12-26 Airic Lenz: 2026-12-26 owner: stable-system-message stays off by default for now; a bench run planned for tonight checks it.
- 2026-12-27 Airic Lenz: 2026-12-27 bench result from apogee-sim (Notes run-20261226-175735 and run-20261227-030421 there), stock against stable-system-message on local Muse Glimmer 1.5. One long task, 8 runs per arm: waiting for first tokens 11.5 to 4.7 minutes per run, p = 0.0104, score 0.968 to 0.977. Eight ordinary tasks, 3 runs each per arm: 9.5 to 5.9 minutes, but p = 0.0625 against a registered bar of 0.05, so the key missed its rule for becoming the default; scores 0.996 to 1.000, no run below 0.9, no stall. It saved 3.1 to 13.8 minutes per run on the five tasks where stock used the task list; on the three short ones, where stock never did, it waited 0.2 to 1.4 minutes longer. Owner's decision: the key stays off by default for now. Not shown: anything for Qwen4-35B-A3B locally; two small hosted runs leaned worse with it, cause unknown. The key is global: it cannot be set for one model or server. NEXT: the fix in 'With the key on: a smaller cost remains', then a bench of the improved key.
- 2026-12-27 Airic Lenz: 2026-12-27: with stable-system-message on, the task list is no longer sent again while its task_list result still shows it (adr-0072-amend-1227). make check green; independently verified, including 300 simulated sessions in which every request showed the current list. NEXT: bench the improved key on tasks that use the task list. Open choice: whether pruning should spare the held list (see 'What remains').
- 2026-12-28 Airic Lenz: 2026-12-28 bench result from apogee-sim (Note run-20261227-205217 there): the improved key (c263b28b4) PASSED its registered rule on local Muse Glimmer 1.5, six tasks that use the task list, 3 runs each per arm, against stock. Waiting for first tokens 13.2 to 4.8 minutes per run (p = 0.0000004), mean score 0.994 to 0.996, no run below 0.9 in either arm, no stall or timeout. Whole re-reads after a task_list call: 49 of 50 in stock, 0 of 40 with the key. Small re-reads: 0 (177 in 24 runs before the change). The whole saving is in those requests, so a run without the task list gains nothing. Not shown: anything for Qwen4-35B-A3B or hosted models, rare harm, and long sessions in which pruning removes the list (largest prompt with the key 53,702 tokens). The key stays off by default. NEXT, proposed and not decided: a shorter check on Qwen4-35B-A3B before the default changes.
- 2026-12-29 Airic Lenz: 2026-12-29 bench result from apogee-sim (Note run-20261228-203511 there): the improved key (c263b28b4) PASSED the same registered rule on local Qwen4-35B-A3B, five tasks that use the task list, 3 runs each per arm, against stock. Waiting for first tokens 2.9 to 1.2 minutes per run (p = 0.00004), mean score 0.993 to 1.000, no run below 0.9 in either arm, no timeout. Whole re-reads after a task_list call: 22 of 22 in stock, 0 of 19 with the key. The saving is smaller than on Muse Glimmer 1.5 (8.4 minutes) because the server reads this model's prompts faster and stock called task_list less often. 10 of the 30 runs, in both arms, had replies of reasoning only and recovered. Not shown: the key together with reasoning-off-after-stall, hosted models with the improved key (the earlier version leaned worse there), rare harm, and sessions long enough that pruning removes the list (largest prompt 76,619 tokens). The key has now passed on both local models it was tried on. RECOMMENDED: on by default for local servers only, off for hosted ones; the key is global today, so that needs a small change first. The owner has not confirmed this choice yet; until then the key stays off by default.
- 2026-12-29 Airic Lenz: 2026-12-29 owner's decision: stable-system-message goes on by default for local servers only and stays off by default for hosted ones. This confirms the recommendation in the entry above. Not built yet: the key is global today. NEXT: make the default depend on whether the server is local, settle what counts as local, and keep an explicit setting in the user's config above the default.
- 2026-12-29 Airic Lenz: 2026-12-29: built. stable-system-message takes auto, true or false; the default auto is on for a server with a local address and off for a hosted one (adr-0072-amend-1229). The owner chose the address as the rule. It follows /server, a Server fallback and a sub-agent on another server; an explicit setting wins and Bypass turns it off. make check green; independently verified with headless runs against a stub at a local and a hosted address. Side effect for apogee-sim: its stock arm reaches every model through a proxy on 127.0.0.1, so stock now has the key on, hosted models included; it needs an arm that sets the key to false. Still undecided: whether pruning should spare the held list ('What remains').
