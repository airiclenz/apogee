---
title: With reasoning back on at the first file change, the model often stalls again
status: done
type: task
priority: 1
plan: 2026-12-24 - 00 - reasoning-cut-and-later-return-plan.md
created: 2026-12-24T18:58:09Z
closed: 2026-12-26T17:56:45Z
reason: "Built, measured and removed. The bench (apogee-sim run 20261225-050742) showed no large effect: 8.1 against 9.9 minutes per run in reasoning-only replies, p = 0.580. Owner's decision 2026-12-26: remove the key reasoning-off-until-exchange-end (adr-0050-amend-1226)."
---

`reasoning-off-after-stall` switches reasoning off after a stall and back on at the first file-changing tool call. Measured on two local models, the model stalled again after 12 of 30 such returns, on the faster model in the median at the very next request. Each of these stalls costs a full reply again. Wanted: reasoning comes back later, by a rule still to be chosen.

On 2026-12-24 the owner asked for this to be planned and built.

## Why

Measured on the agent bench: one hard task (write a small workflow-language engine in JavaScript), the local Splash server, `reasoning-off-after-stall` on. A stretch is a row of requests sent with reasoning off. The output cap was 32,768 tokens. Source: bench runs `20261220-210443` (35B), `20261221-214649` (27B, 90 minutes) and `20261224-075207` (27B, 180 minutes).

| | Qwen4-35B-A3B, 45 min | Qwen3.8-27B, 90 min | Qwen3.8-27B, 180 min |
|---|---|---|---|
| Runs with the key on | 8 | 10 | 1 |
| Stretches with reasoning off | 15 | 12 | 3 |
| First request of the stretch made an intact tool call | 15 | 12 | 3 |
| Stall replies while reasoning was off | 0 | 0 | 0 |
| Requests per stretch, median (most) | 2 (6) | 3 (6) | 3 (6) |
| Minutes per stretch, median (most) | 1.2 (2.6) | 2.7 (7.7) | 4.4 (7.7) |
| Stretches ended by a file change | 15 | 12 | 3 |
| Another stall reply followed | 8 | 2 | 2 |
| ... after how many requests with reasoning on (median) | 1 | 4 | 4 |
| The time limit cut a long reasoning reply instead | 0 | 3 | 0 |
| Stall replies per run | 1 to 3 | 1 to 2 | 3 |
| Minutes in second stall replies, mean over all runs | 7.0 | 5.8 | 28.0 |
| Minutes in third and later stall replies, mean over all runs | 2.3 | 0 | 28.9 |

- **Reasoning off works every time; the return is the weak point.** No reply with reasoning off stalled, and every stretch got to a file change within minutes. Then reasoning came back and the model stalled again after 12 of 30 stretches.
- **On the 35B the evidence is strong:** 8 of 15, and in the median case the very next request with reasoning on. The file change that ended the stretch had not got the model past its long plan.
- **On the 27B it is thinner:** 2 of 12 at 90 minutes and 2 of 3 at 180. After 3 more stretches at 90 minutes the run's time limit cut a reply that had streamed 8,562 to 23,990 reasoning tokens and shown nothing. They are not counted: of the 27B's replies that far along, 55 % past 8,000 tokens were stalls and 88 % past 24,000.
- **The size of the file change made no difference.** Another stall reply followed 6 of the 15 stretches that ended on a reply under 2,000 tokens and 6 of the 15 that ended on a larger one. 13 of the 30 ended on `write_file`, the others on an edit.
- **What it costs.** One stall reply lasts 9.6 minutes on the 35B and 28.3 on the 27B. Stall replies after the run's first took 9.3 minutes of a 45-minute run on the 35B, 5.8 of a 90-minute run on the 27B, and 57 of the 180 minutes in the long run.
- **Stock is worse still:** after a stall reply, stock's next reply with reasoning on was another stall or was cut by the time limit in 19 of 27 cases on the 35B and 12 of 16 on the 27B.
- **What the score says.** With the key on the 35B scored 0.750 against stock's 0.074 and won the registered test (p = 0.0002). On the 27B the registered test stayed open (0.139 against 0.046 at 8 runs per arm, p = 0.128): every run of both arms hit the 90-minute limit.

A stall reply here is a reply of reasoning only, whether cut at the output cap or ended by itself, or one cut at the cap after reasoning with only an opening line or a cut-off tool call: what starts the stall in apogee today.

## What the data says about a rule, and what it does not

- **Measured:** the stall after reasoning came back. **Inferred:** that a later return would avoid it. No run kept reasoning off for longer.
- **"Off until the Exchange ends after a second stall" would save little here.** Most of the loss is the second stall itself: 7.0 of the 9.3 minutes per run on the 35B, and all of it on the 27B at 90 minutes. Only 2 of 8 runs on the 35B and none of 10 on the 27B reached a third. The one 180-minute run did, and lost 28.9 minutes to it.
- **"Off until the Exchange ends after the first stall" would save the most:** at best all 9.3 and 5.8 minutes per run. But then nearly the whole run goes without reasoning, and these runs say nothing about that: requests with reasoning off made up only 6.8 % of the run's minutes on the 35B and 3.3 % on the 27B.
- **A rule in between** (a number of file changes, a test run that passed, a number of requests) has no evidence either way. The data only says that one file change, of any size, is often not enough: another stall reply followed 12 of 30.
- Both figures of saving are upper bounds: they assume the model does the same work at the same speed without the stall.

## Wanted behaviour

1. After a stall, reasoning stays off for longer than today, by the rule chosen in the plan.
2. Everything else of `reasoning-off-after-stall` stays: what starts a stall, the end of the Exchange as the latest end, the refusal fallback, Bypass, the servers where off means off, and the user's own effort, which is never changed.
3. The new rule is switchable apart from today's, so that a bench can compare the two. Whether that is a second key or a value of `reasoning-off-after-stall` is for the plan.
4. A later stall starts it again, as today.

## Starting points in the code (at `bd76cc882`)

- `internal/agent/loop.go`, in the Turn loop after `a.latchFirstWrite()`: `floor.HasIntactFileMutatingCall(calls)` clears `a.turns.reasoningStalled`. This is today's end rule.
- `internal/agent/turn.go`: `turnLifecycle.reasoningStalled`, cleared in `closeExchange` and where a snapshot is restored.
- `internal/agent/loop.go`, `respondAndReview`: where the latch is set (`isCappedReasoningOnly`, `isReasoningStall`, `isCappedMostlyReasoning`) and where a refused off rung clears it.
- `internal/agent/wire.go`, `ReasoningPaused`: what a Driver reads to show that reasoning is off.

## To settle in the plan

- **The rule: the owner's decision.** The two amendments of ADR 0050 on this key are owner's decisions, and so is this one. The candidates above, or another. If it counts something, such as file changes or stalls, the count belongs to the Exchange.
- **The decision record.** `adr-0050-amend-1220` fixes the end at the first file-changing call; a new rule amends it.
- **Order with `runaway-reasoning-cut`.** With that cut in place a later stall costs the limit and not the whole cap: at 16,000 tokens about half of a full stall reply on both models. That makes this change matter less. Building the cut first and measuring again may show how much is left for this one.
- **What the user sees.** The footer already says `off` while reasoning is paused (`adr-0050-amend-1220`). Check that this still reads right when it lasts for most of an Exchange.
- **Tasks that write no file** already keep reasoning off until the Exchange ends; check that the new rule does not change that.

## Risks

- **Code quality with reasoning off is not measured.** An earlier hosted smoke with reasoning off throughout scored 1.000 in all 10 runs, but one of them took 380 turns (issue `reasoning-stall-recovery`, Risks).
- **Models that must reason** lose more the longer reasoning stays off.
- **The 27B evidence is thin,** so a rule tuned on the 35B may not fit a slower or denser model.

## Acceptance

- The rule is chosen and recorded in an amendment to ADR 0050.
- Scripted runs show: after a stall, reasoning stays off through the first file change and comes back by the new rule; it still ends with the Exchange; a later stall starts it again.
- With the new rule switched off, requests are byte-identical to today's with `reasoning-off-after-stall` on. With `reasoning-off-after-stall` off or under Bypass, they are byte-identical to today's without it.
- The manual, the `CHANGELOG.md` and the decision record are updated.
- A bench run is named here: on the 35B at 45 minutes, 8 runs per arm, today's rule against the new one, the test registered on minutes inside stall replies, with the score reported beside it to show what the longer time without reasoning does to the code. The score alone has little room: today's rule stands at 0.750, and by a normal approximation 8 runs per arm find, with a chance of 0.8, only a score gap of about 0.27.

## Log

- 2026-12-24 Airic Lenz: Built and off by default; what the bench needs. The rule chosen by the owner: after a stall, reasoning stays off until the Exchange ends. The build must contain commit 28359c624 (ADR 0050 amended there, adr-0050-amend-1224). SETUP: in config.yaml set `reasoning-off-until-exchange-end: true` beside `reasoning-off-after-stall: true`; alone it does nothing, and `--bypass` takes both away. CHECKING AN ARM: the key has no event of its own, so read the effort on the requests: after a stall every request asks for reasoning off, also those after a file change, until the Exchange ends or the server refuses such a request. With `reasoning-off-after-stall` alone, the request after the first file-changing call is back at the user's own effort. On Splash, off is `chat_template_kwargs` with `enable_thinking: false`. The JSON event lines do not carry the effort, so the requests must be recorded, for example by a proxy. ARMS the keys allow: (1) `reasoning-off-after-stall` alone, (2) with the cut (`model-profiles: <pattern>: thinking: cut-tokens: N`, set up as logged on issue runaway-reasoning-cut), (3) with `reasoning-off-until-exchange-end`, (4) with both. This issue's test is (1) against (3); (2) against (4) shows what is left for this rule once stalls are cut short. LEFT: the bench run named under Acceptance and the owner's decision on it.
- 2026-12-25 Airic Lenz: 2026-12-25 bench result (apogee-sim run 20261225-050742, Notes run-20261225-050742 and arm-reasoning-stays-off there): local Qwen4-35B-A3B, workflow-dsl-engine, 45 minutes, 8 runs per arm, apogee 2cfe60930. By the registered test no large effect seen: 8.1 minutes per run inside replies of reasoning only with reasoning-off-until-exchange-end, against 9.9 with reasoning-off-after-stall alone (p = 0.580, bar 0.025). Mean score 0.681 against 0.718, inside the spread of single runs. It works as built: one stall in every run, then no reasoning to the end and no further stall. Runs ended sooner (24.2 against 36.8 minutes), which was not registered. LEFT: the owner's decision; the bench gives no reason to turn it on and suggests deciding on removal after the Glimmer smoke (apogee-sim issue glimmer-against-qwen4).
- 2026-12-26 Airic Lenz: 2026-12-26 owner's decision on the bench result: stays off by default for now; the owner leans towards removing the key and decides after the smoke of Muse Glimmer 1.5 (apogee-sim issue glimmer-against-qwen4).
- 2026-12-26 Airic Lenz: 2026-12-26 owner's decision: remove the key. reasoning-off-until-exchange-end is taken out of the code, the settings, the manual and the tests before any release (adr-0050-amend-1226). reasoning-off-after-stall is back to its own rule: reasoning returns at the next file-changing tool call or when the Exchange ends. This settles the decision left open until the Glimmer smoke.
