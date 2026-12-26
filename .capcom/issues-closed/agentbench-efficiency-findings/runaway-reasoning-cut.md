---
title: A reasoning-only reply runs to the output cap, 10 to 28 minutes on a local server, before apogee reacts
status: done
type: task
priority: 1
plan: 2026-12-24 - 00 - reasoning-cut-and-later-return-plan.md
created: 2026-12-20T13:31:27Z
closed: 2026-12-26T14:25:38Z
reason: "Built as the profile setting 'thinking: cut-tokens' (adr-0050-amend-1224), off by default; scripted tests pass. Bench on Qwen4-35B-A3B (apogee-sim run 20261225-050742): no large effect seen, 5.5 against 9.9 minutes per run in reasoning-only replies (p = 0.187). Owner's decision 2026-12-26: keep it as an option, off by default. Not done: the 180-minute runs on Qwen3.8-27B, dropped by the owner, so the manual's example of 16000 for that model has no bench run behind it."
---

While a reply streams, apogee waits until it ends by itself or reaches the output cap, even when it is all reasoning. Only then can `reasoning-off-after-stall` (issue `reasoning-stall-recovery`) act. Wanted: apogee counts the reasoning of the running reply, ends the request once that passes a limit with nothing shown, and goes on as after a stall, with reasoning off.

This was optional until the stall recovery was measured. It is measured now (below), and on 2026-12-24 the owner asked for this to be planned and built.

## Why

Measured on the agent bench: one hard task (write a small workflow-language engine in JavaScript), the local Splash server, `reasoning-off-after-stall` on against stock apogee. The output cap was 32,768 tokens; the 27B's capped replies end at 32,765. Source: bench runs `20261220-210443` (35B), `20261221-214649` (27B, 90 minutes) and `20261224-075207` (27B, 180 minutes), and for the reply counts five more 27B runs on the same task: two pairs at 90 minutes and one stock run at 180 (`20261223-185947`).

| | Qwen4-35B-A3B | Qwen3.8-27B |
|---|---|---|
| Time limit per run | 45 min | 90 min |
| Runs, stock / key on | 8 / 8 | 9 / 10 |
| Speed in long replies | 57 tok/s | 19 tok/s |
| A reasoning-only reply cut at the output cap lasts | 9.6 min | 28.3 min |
| Mean score, stock / key on | 0.074 / 0.750 | 0.045 / 0.119 |
| Share of a run inside stall replies, key on | 45 % | 38 % |
| Minutes per run inside stall replies, key on | 17.3 | 33.8 |

- **The key gets the run out of the stall, but it acts late.** In 30 of 30 cases the first request with reasoning off made a tool call. On the 35B that won the registered test (p = 0.0002). On the 27B the registered test stayed open (p = 0.128 at 8 runs per arm): every run of both arms hit the 90-minute limit. In both, the stall reply has to end before the key can act. On the 27B every reasoning-only reply ran to the output cap. On the 35B 28 of 40 did, and the other 12 ended by themselves after 13,800 to 31,700 tokens.
- **A stall is the rule on such a task, not the exception.** A stall reply came before the first file change in 15 of 16 runs on the 35B and 22 of 26 on the 27B, in the median at request 6 or 7.
- **On a slow model one stall is a third of the run.** At 90 minutes no 27B run scored above 0.333. Over all 26 runs of the 27B, none with fewer than 60 minutes outside stalls scored above the untouched starter code (0.037). That count takes the request the time limit cut after 8,000 or more reasoning tokens as stall time too.

The table has the 19 runs of the 27B's main run. The counts over 26 runs add two pairs of 90-minute runs and three 180-minute runs on the same task and server; they pool two apogee builds and three Splash builds. The relations between stalls and score were looked for after the runs, in sets of 8 to 10.

A stall reply here is a reply of reasoning only, whether cut at the output cap or ended by itself, or one cut at the cap after reasoning with only an opening line or a cut-off tool call: what starts the stall in apogee today.

## What a cut would have done

Computed from the recorded streams of these runs. No run had a cut. For each reply with reasoning on: the reasoning tokens streamed before anything was shown (before the first visible text, or all of them when the reply showed no text). A stall reply is caught at N if it got that far. A working reply (one that went on to an intact tool call or an answer) that got that far would have been ended wrongly.

**Qwen4-35B-A3B: 44 stall replies, 1,585 working replies, 16 runs.**

| N (tokens) | Stall replies caught | Minutes saved per stall (median) | Working replies ended | Of them file changes |
|---|---|---|---|---|
| 4,000 | 44 | 8.2 | 8 | 1 |
| 8,000 | 44 | 7.0 | 5 | 1 |
| 12,000 | 44 | 5.7 | 5 | 1 |
| 16,000 | 43 | 4.6 | 4 | 1 |
| 24,000 | 37 | 2.5 | 2 | 1 |

**Qwen3.8-27B: 44 stall replies, 531 working replies, 26 runs.**

| N (tokens) | Stall replies caught | Minutes saved per stall (median) | Working replies ended | Of them file changes |
|---|---|---|---|---|
| 4,000 | 44 | 24.8 | 48 | 24 |
| 8,000 | 44 | 21.2 | 36 | 17 |
| 12,000 | 44 | 17.5 | 16 | 5 |
| 16,000 | 44 | 14.0 | 11 | 4 |
| 24,000 | 44 | 7.2 | 6 | 1 |

- **The two models need different limits.** The 35B's working replies almost never reason long before they act: 99 % show something within 1,059 reasoning tokens. The 27B's do: 10 % reason more than 2,650 tokens first and 1 % more than 24,034, and 17 of its file changes came after 8,000 to 26,700 tokens of reasoning. A limit of 8,000 would have ended nearly as many working replies (36) as stall replies (44) on the 27B.
- **8,000 fits the 35B; the 27B needs more.** From 8,000 to 12,000 the working replies ended on the 27B fall from 36 to 16, and to 11 at 16,000 (file changes among them: 17, 5, 4). Which loss is tolerable is part of the decision on the limit.
- **Saving per run with the key on:** 12.5 minutes at 8,000 and 7.5 at 16,000 on the 35B (limit 45 minutes); 27.4 and 17.3 on the 27B (limit 90).
- **These savings are upper bounds.** They assume the request after a cut goes as fast as the one after a full stall did.
- **A wrongly ended reply loses its reasoning, not finished work.** The next request would go out with reasoning off and, going by the 30 of 30 above, act. At 8,000 on the 27B the 36 wrongly ended replies had spent 287 minutes on reasoning, against 930 minutes saved in stall replies. Whether code written without that reasoning is as good is not measured.

## Wanted behaviour

1. **Count the reasoning while nothing is shown.** While a reply streams and has shown no visible text, count its reasoning. The count grows with reasoning only, never with time or with other output.
2. **Past the limit, end the request and treat the reply as a stall.** The stall latch is set and the next request asks for reasoning off, as after a reasoning-only reply cut at the output cap.
3. **A reply that has stopped reasoning is never cut.** Once it shows text, the count stops for that reply. While it writes a tool call the count does not grow, because no reasoning arrives. Some 27B replies reason for 8,000 tokens and then write a file of 10,000 more; a count over the whole reply would end those.
4. **Off by default, with the limit a setting in tokens.** It ships off like the other ship-off keys and is forced off by Bypass. The shape of the key is for the plan (below).
5. **Only where a cut can help.** It acts only while `reasoning-off-after-stall` is on, the bound server reads the off rung as no reasoning (`offMeansOff`), and the server streams its reasoning. Anywhere else a cut would only start the same plan again, so apogee behaves as today. On the anthropic wire some models have no off switch and only drop to a lower effort (`adr-0050-amend-1220`); decide whether the cut acts there.
6. **Each cut is recorded.** The JSON event stream carries an event for it with the count, so a bench can count cuts from a trace, and the user can see that a reply was cut.
7. **The user's setting is never changed:** profile effort and the `/effort` override stay as they are.

## Starting points in the code (at `bd76cc882`)

- `internal/agent/loop.go`, `streamResponse`: its `observe` closure sees the deltas as they arrive. Reasoning arrives as `DeltaThinking` where the server splits it off, and inline in `DeltaContent` where it does not (`emitReasoningDelta` strips it out). Both must count. Visible content stops the count.
- **A tool call is not visible while it streams.** `internal/provider/stream.go`: `DeltaToolCall` carries one fully accumulated call and is yielded only just before the terminal `Done`. So "the model has started a call" is not something the engine sees today. Counting reasoning alone needs no such signal; anything that counts time or total output would.
- **Ending a request.** `internal/agent/collect.go`, `collectCompletion`, ranges over `up.Stream(ctx, req)`. Today a cancelled context reads as the user's cancel: `respondAndReview` returns `turnCancelled` when `ctx.Err() != nil`. The cut needs its own way to end the stream that the Turn can tell apart from that.
- `internal/agent/loop.go`, `respondAndReview`: where a stall is judged today. `isCappedReasoningOnly` sets the latch and spends the cap retry; `isReasoningStall` and `isCappedMostlyReasoning` set it after the post-response cascade.
- `internal/agent/turn.go`, `turnLifecycle.reasoningStalled`: the stall latch. `internal/agent/wire.go`, `ReasoningPaused`.
- `reasoning-off-after-stall` and `first-write-nudge` show every place a ship-off key is wired; `docs/manual/configuration.md`, "The ship-off keys".

## To settle in the plan

- **The owner's decision on a numeric limit.** [ADR 0050](.capcom/knowledge/decisions/adr-0050.md) keeps thinking effort a named level and turned down llama.cpp's `--reasoning-budget`. This cut sends no budget to the server, but it is a number all the same, so the record needs an amendment. The tables above are what the decision can use.
- **The unit.** Tokens are not known while a reply streams. In these runs one streamed reasoning delta was one token on Splash, and the reasoning held 3.94 characters per token on the 35B and 3.74 on the 27B. Decide whether to count deltas, characters or apogee's own estimate.
- **The shape of the key, and the value.** The five ship-off keys are booleans with a `/settings` row each, and token settings end in `-tokens`: `max-output-tokens` on a `servers:` entry is the precedent for a limit per server. One number for all models can make a model worse, which apogee must never do. Candidates: a boolean ship-off key with the limit beside it (say `reasoning-cut-tokens`), global or per `servers:` entry; or the limit alone, where unset means no cut. Decide also whether there is a default value at all.
- **The retry budgets.** A cut reply would be re-sent as a capped one is. Decide whether it spends the cap retry (`capRetrySpent`) or its own budget, so that a later real stall in the same Turn still has its retry, and how many cuts one Turn may make. The cap retry is ADR 0046's; a change to it amends that record too.
- **What is kept of the cut reply.** An earlier key that sent the tail of the reasoning back with the retry (`retry-carries-reasoning`) showed no gain and was removed.
- **Cost.** Check whether a hosted provider stops generating and billing when the request is ended.
- **Sub-agents:** each Agent keeps its own count and its own state.
- **With `reasoning-off-later-return`:** the two change the same stretch of a run and must be switchable apart, so that a bench can measure each alone.

## Earlier evidence

From before the key existed, on the 35B:

- **Long reasoning seldom pays off.** In a replay of stalled requests on the local server 20 of 25 replies with long reasoning (over 50,000 characters) ended empty, and none of the 15 short ones did. 17 of 20 stalled replies ran to the output cap.
- **But some long replies act.** 5 of those 25 did, after 11,000 to 31,500 tokens.
- **A hosted bench run agrees** (`20261216-155533`): 126 of 164 replies over 15,000 tokens were empty, against 17 of 9,356 shorter ones; 38 of the 164 acted.
- **A budget on the server had the wanted effect.** With Splash's `thinking_token_budget` of 8,192 tokens 0 of 10 replies were empty, against 5 of 10. That field exists only on some servers; a cut made by apogee needs only streamed reasoning.
- **A reasoning cap was turned down once.** Issue `reasoning-only-first-reply` rejected one, reading ADR 0050 as ruling out numeric reasoning budgets. The decision on the numeric limit (above) has to answer that.

## Risks

- **It ends working replies.** At 16,000 tokens 4 of 1,585 on the 35B and 11 of 531 on the 27B, 4 of the 11 file changes.
- **The quality of what follows a cut is not measured.** Only the time is computed.
- **A model that must reason long gains nothing** and may lose; the limit must be easy to raise or switch off per model.

## Acceptance

- The owner's decision on the numeric limit is recorded in an amendment to ADR 0050.
- A scripted stream shows: a reply of reasoning only is ended at the limit, and the next request asks for reasoning off; a reply that shows text before the limit, or stops reasoning and writes a tool call, is never cut, however long it runs.
- With the key unset, under Bypass, with `reasoning-off-after-stall` off, on a server that cannot switch reasoning off or does not stream reasoning: requests and events are byte-identical to today's.
- Each cut appears in the JSON event stream with its count.
- The manual, the `CHANGELOG.md` and the decision record are updated.
- A bench run is named here: on the 35B at 45 minutes, 8 runs per arm, `reasoning-off-after-stall` alone against the same with the cut, the test registered on minutes inside stall replies, with score and time-outs reported beside it to show what the cut does to the code. The score alone has little room there: the key alone stands at 0.750, and by a normal approximation 8 runs per arm find, with a chance of 0.8, only a score gap of about 0.27. Then one 180-minute run per arm on the 27B, the model here that reasons long before it writes.

## Log

- 2026-12-24 Airic Lenz: Built and off by default; what the bench needs. The build must contain commit 28359c624 (ADR 0050 amended there, adr-0050-amend-1224). SETUP: in config.yaml set `reasoning-off-after-stall: true`, without which the limit does nothing, and the limit on the model's profile: `model-profiles: <pattern>: thinking: cut-tokens: N`, with N = 8000 for Qwen4-35B-A3B and 16000 for Qwen3.8-27B. There is no default and no boolean beside it. <pattern> must be contained in the model name apogee resolves (case ignored); if it matches nothing, nothing is cut and nothing says so, so compare it with `data.model` on the `upstream_attempt` lines. UNIT: N counts in apogee's own token estimate, the reasoning's bytes divided by a ratio that starts at 4 and is learned from the server's prompt counts. The tables in this issue count in the server's tokens, and the limit cuts roughly a tenth earlier than that on both models: on those runs the ratio was near 3.4, while the reasoning held 3.94 characters per token (35B) and 3.74 (27B), so 8000 cuts at about 6,900 server tokens on the 35B and 16000 at about 14,500 on the 27B. COUNTING CUTS: in `apogee headless --format json` each cut is one `reasoning_cut` line with `data.tokens` (the estimate), `data.chars` (bytes) and `data.limit`, followed by the `stream_reset` that discards the reply. A cut request has no `usage` line, so its tokens are missing from every total; its `upstream_attempt` line has `data.outcome` `cancelled` and its time in `data.duration_ms`, which is what to add up for minutes in cut replies. Count cuts by `reasoning_cut`, not by `cancelled`, which any other cancelled request has too. At most one cut per Turn. ARMS the keys allow: (1) `reasoning-off-after-stall` alone, (2) with the cut, (3) with `reasoning-off-until-exchange-end: true` (issue reasoning-off-later-return), (4) with both. This issue's test is (1) against (2). LEFT: the bench run named under Acceptance and the owner's decision on it.
- 2026-12-25 Airic Lenz: 2026-12-25 bench result (apogee-sim run 20261225-050742, Notes run-20261225-050742 and arm-reasoning-cut there): local Qwen4-35B-A3B, workflow-dsl-engine, 45 minutes, 8 runs per arm, apogee 2cfe60930. By the registered test no large effect seen: 5.5 minutes per run inside replies of reasoning only with cut-tokens 8000, against 9.9 with reasoning-off-after-stall alone (p = 0.187, bar 0.025). Mean score 0.597 against 0.718, inside the spread of single runs. It works as built: 20 cuts in 8 runs, each followed by a request with reasoning off that made a tool call. Runs ended sooner (22.5 against 36.8 minutes), which was not registered; one of them stopped at 6.7 minutes with an engine that did not work. After three late cuts the next first token took 130 to 144 s, most likely the prompt being read again. The 27B run was dropped by the owner, so 16000 is not measured. LEFT: the owner's decision; the bench suggests keeping it as an option, off by default.
- 2026-12-26 Airic Lenz: 2026-12-26 owner's decision on the bench result: keep the cut as an option, off by default. Nothing in the code changes.
