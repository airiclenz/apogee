# Reasoning cut and later return — plan

**Goal:** apogee can end a reply that only reasons once it passes a limit set per model, and go on with reasoning off. A second switch keeps reasoning off until the Exchange ends instead of until the next file change. Both ship off, are switchable apart, and a headless trace shows each cut.
**Date:** 2026-12-24
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 2dc24b75c

**Sources:**
- Issues `runaway-reasoning-cut`, `reasoning-off-later-return`, `reasoning-stall-recovery` (all under `agentbench-efficiency-findings`)
- ADR 0050 with `adr-0050-rejected`, `adr-0050-amend-1220`, `adr-0050-amend-1221`; ADR 0046 with its amendments; ADR 0075 (event lines); ADR 0058 (profile resolution); ADR 0006 (Bypass)

**Ratified design calls** (owner, 2026-12-24):
- **Numeric limit:** yes, as apogee's own cut. No budget is sent to any server and effort stays a named level.
- **Setting:** the number alone, on the model's profile: `model-profiles: <pattern>: thinking: cut-tokens: N`. No boolean beside it.
- **Default:** none. Unset or 0 means no cut; the manual names 8,000 (Qwen4-35B-A3B) and 16,000 (Qwen3.8-27B) as examples.
- **Unit:** apogee's token estimate (`TokenEstimator.EstimateTokens` over the reasoning's bytes); the event carries the bytes too.
- **Return rule:** reasoning stays off until the Exchange ends.
- **Its switch:** a ship-off boolean of its own, `reasoning-off-until-exchange-end`, which acts only with `reasoning-off-after-stall` on.
- **Order:** one plan, the cut first (items 1 to 6), then the return rule (7 and 8).
- **Budget:** a cut has its own, one per Turn; it spends neither the cap retry nor an empty-reply retry. ADR 0046 does not change.
- **Anthropic models with no off switch** (no-effort shape other than `disabled`): never cut. `reasoning-off-after-stall` stays as it is on them.

**Derived calls** (writer, from the constraints):
- **Event:** `domain.ReasoningCutEvent{Tokens, Chars, Limit}`, line kind `reasoning_cut` with `data.tokens`, `data.chars`, `data.limit`; written before the `stream_reset` of the same cut. A cut request has no `usage` line, and its `upstream_attempt` line reads `cancelled` (ADR 0085 decision 4).
- **Refused off rung:** once a server refused reasoning off in an Exchange, nothing is cut there until that Exchange ends.

**Standing requirements:**
- skills: coding-standards
- With a switch off (limit unset, key off, Bypass on), requests and events stay byte-identical to the base's.
- Tests that need a model script `internal/stubllm`; durations go through `internal/testtime`.
- Pi box: one package and one `-run` pattern per test command, with `GOMEMLIMIT=2GiB`; never two test runs at once; never `-race` over a whole heavy package.
- Code comments cite "ADR 0050, amendment 2026-12-24"; the Note itself lands in item 10.

**Out of scope:**
- The bench runs in both issues' Acceptance: both issues stay open after this plan, and no item closes one.
- Changing any default; sending cut reasoning back with the retry; a cut of the compaction summary or the title call.

**Regression check (2026-12-24, 2dc24b75c):** 1, 2, 3, 5, 7, 8, 10: guard folded; 4: recast, yields to ADR 0085 decision 4; 9, 11: decision folded; header, Event call: reworded by decision. Round 2 (regression-4): 4: guard folded by decision (listening stub for the attempt test and the provider pins); 5, 6, 9: decision folded (which tests need a listening stub); 2, 3: recast, the TUI note moves from 3 to 2; 7: Goal and guard reworded by decision. Review against the bench data (2026-12-24): 10, 11: the limit's unit against the server's tokens stated.

## 1. Read a reasoning limit per model from the profile — ✅ DONE (2026-12-24)

NOTES (2026-12-24): consequential edit — internal/profiles/doc.go: made necessary by the third thinking half in Resolve (the package doc said the axis resolves as two sub-axes)
NOTES (2026-12-24): internal/config/defaults_test.go is outside the item's Files list: TestEmbeddedDefaultConfigDocumentsModelProfiles (a Read first anchor) now also pins the template's `cut-tokens: 8000` example
NOTES (2026-12-24): the config template already describes the cut itself ("ends the reply and asks again with reasoning off"), which nothing does until item 5 lands

**What:**
**Goal:** a `model-profiles:` entry's `thinking: cut-tokens: N` loads, is validated, and arrives as `ModelProfile.Thinking.CutTokens`, resolved on its own beside `style:` and `effort:`; absent and 0 both arrive as 0.
**Approach (assumed at the header base):**
- `domain.ThinkingProfile` gains `CutTokens int` (0 = never cut). `thinkingConfig` gains `CutTokens WholeCount` with yaml `cut-tokens`, mapped in `toModelProfile`. `WholeCount` already refuses a fraction.
- `validateThinkingAxes` refuses a negative value, naming `model-profiles.<pattern>.thinking.cut-tokens`.
- `profiles.Resolve` resolves it as a third independent half of the thinking axis (`Entry.spellsThinkingCut`: value above 0), so an entry with only `cut-tokens:` keeps the style and effort of the layer below. The shipped table never carries one; a test pins that.
- The commented template in `internal/config/defaults/config.yaml` shows the key in its `model-profiles:` example.
- Nothing reads the value yet (item 5 does).

**Regression guard.** `WholeCount`'s refusal names only the value as written and its line; it cannot see the key (`wholeCountRefusal`). Pin the key name only for `-1` (`validateThinkingAxes`); for `1.5` and `8000.0` assert the quoted value and "whole number", as `TestApplyConfigCountKeysRefuseAFraction` does.

**Files:** internal/domain/config.go, internal/config/config.go, internal/config/config_test.go, internal/config/defaults/config.yaml, internal/profiles/entry.go, internal/profiles/match.go, internal/profiles/match_test.go, internal/profiles/shipped_test.go
**Read first:** internal/config/config.go — thinkingConfig, toModelProfile, validateThinkingAxes, WholeCount, wholeCountRefusal; internal/profiles/match.go — Resolve (supplier, shippedSpoke); internal/profiles/entry.go — spellsThinkingEffort; internal/domain/config.go — ThinkingProfile; internal/config/config_test.go — TestApplyConfigModelProfileEffort, TestApplyConfigBadModelProfileAxisErrors, TestApplyConfigCountKeysRefuseAFraction; internal/profiles/shipped_test.go — TestShippedMinimaxIsPreOpened; internal/profiles/match_test.go — the Resolve table; internal/config/defaults_test.go — TestEmbeddedDefaultConfigDocumentsModelProfiles

**Tests:** load of N, 0 and absent; refusal of `-1` naming the key, and of `1.5` and `8000.0` naming the quoted value and "whole number"; an entry with only `cut-tokens:` over the shipped `minimax-m3` keeps its style, tokens and `pre-opened`; the longest user pattern wins for the cut as for the other halves; no shipped entry sets it.

**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -count=1 ./internal/profiles/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'Profile|Thinking|Defaults|Unknown' ./internal/config/`

**Commit:** `feat(config): read a reasoning limit per model from its profile`

## 2. Add the reasoning-cut event to the engine's stream and the JSON lines — ✅ DONE (2026-12-24)

NOTES (2026-12-24): layout.md is listed but unchanged: it holds no list of the transcript's host notes, so the item's condition for editing it is not met
NOTES (2026-12-24): the manual row and ADR amendment describe the cut in the present tense, but nothing emits the event until item 5 lands

**What:** Recast at the regression check (2026-12-24).
**Goal:** `domain.ReasoningCutEvent` exists with a `Notice()`, is re-exported by the facade, encodes to and decodes from a `reasoning_cut` line without loss, folds to one note with its own `Notice()` in the TUI transcript (a watching window included), and the protocol page and ADR 0075 name the kind.
**Approach (assumed at the header base):**
- `internal/domain/events.go`: `ReasoningCutEvent{EventBase; Tokens, Chars, Limit int}`. `Notice()` reads `reasoning cut off after about N tokens with nothing shown — asking again with reasoning off`.
- `internal/eventjson`: kind `reasoning_cut`, data `{"tokens","chars","limit"}`, added within `v:2`; encode, decode and both tests' variant lists, as `MalformedChunksEvent` has them.
- `apogee.go` alias and the `example_test.go` list.
- `docs/manual/headless.md`: a table row for the kind saying what the three fields are, that `stream_reset` follows, and that the cut request writes no `usage` line while its `upstream_attempt` line reads `outcome: cancelled`. Guard rule: every count of line kinds or events in the tree moves by one (`grep -rn -i 'thirty-two\|thirtytwo\|thirty event\|thirty serialized\|thirty of them\|twenty-nine\|want 32' docs internal cmd`).
- ADR 0075: child Note `adr-0075-amend-1224` for the new kind, named on the record's Status line and in its reading list, in the shape of `adr-0075-amend-1214`.
- TUI: follow `MalformedChunksEvent` in `internal/tui/transcript.go` (`addMalformedChunks`, placed at the emitting run) and add the `foldCases` row. The note survives the `StreamResetEvent` that follows it. If `layout.md` lists the transcript's host notes, it gains this one.
- Nothing emits it yet (item 5 does).

**Regression guard.** headless.md's row and the ADR 0075 amendment say: a cut request writes no `usage` line, and its `upstream_attempt` line reads `outcome: cancelled`. `TestHeadlessFormatJSONStreamsEveryEvent` builds its expected kinds from `eventjson.Kinds()`: emit a `ReasoningCutEvent` in its list (last, as `Kinds()` orders it) and move its "twenty-nine" comment to thirty.

**Files:** internal/domain/events.go, internal/domain/events_test.go, internal/eventjson/encode.go, internal/eventjson/encode_test.go, internal/eventjson/decode.go, internal/eventjson/decode_test.go, apogee.go, example_test.go, internal/tui/transcript.go, internal/tui/transcript_test.go, internal/tui/fold_test.go, layout.md, cmd/apogee/headless_test.go, docs/manual/headless.md, .capcom/knowledge/decisions/adr-0075.md, .capcom/knowledge/decisions/adr-0075/adr-0075-amend-1224.md
**Read first:** internal/eventjson/encode.go — kind constants, Kinds, Encode, malformedChunksData; internal/eventjson/decode.go — decodeWith table; internal/eventjson/encode_test.go — TestEncodeMapsEveryEventVariant, TestKindsAreThirtyTwo; internal/domain/events.go — MalformedChunksEvent, Notice; apogee.go — the Event alias block; apogee_alias_internal_test.go — TestEveryDomainEventVariantIsAliased; cmd/apogee/headless_test.go — TestHeadlessFormatJSONStreamsEveryEvent; cmd/apogee/docs_eventlines_test.go — TestManualListsEveryEventLineKind; internal/tui/transcript.go — transcript.apply, addMalformedChunks, discardPending, place; internal/tui/fold_test.go — foldCases, TestFoldEventCoversEveryEventVariant, TestProgressSaveTriggerAnswersEveryVariant; internal/tui/thinking.go — foldThinking; internal/tui/transcript_test.go — TestMalformedChunksNoteIsOneHostLineAtItsOwnRun

**Tests:** encode row, decode round trip, the variant lists, the `Notice` wording; `TestHeadlessFormatJSONStreamsEveryEvent` with the new event in its list; `TestKindsAreThirtyTwo` renamed and moved to the new count; the `foldCases` row; a TUI test in which the cut is followed by a `StreamResetEvent` and the note stands while the thinking of the cut reply is gone.

**Acceptance:**
- `go build ./... && go vet .`
- `GOMEMLIMIT=2GiB go test -count=1 ./internal/eventjson/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'Event|Notice' ./internal/domain/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'ManualListsEveryEventLineKind|HeadlessFormatJSONStreamsEveryEvent' ./cmd/apogee/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'EveryDomainEventVariantIsAliased' .`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'ReasoningCut|MalformedChunks|Fold' ./internal/tui/`
- `capcom check`

**Commit:** `feat(events): add the reasoning-cut event`

## 3. Show a cut in the session record and the headless narration — ✅ DONE (2026-12-24)

NOTES (2026-12-24): the manual sentence describes the cut in the present tense, but nothing emits the event until item 5 lands

**What:** Recast at the regression check (2026-12-24). Depends on item 2.
**Goal:** a `ReasoningCutEvent` folds to one note with the event's own `Notice()` in a Driver's saved transcript, and on `apogee headless` stderr under `--format text`.
**Approach (assumed at the header base):** follow `MalformedChunksEvent` at each of its two consumers here: `internal/run/transcript.go` (`transcriptFold`), `narrationSink.narrate` in `cmd/apogee/headless.go` with its doc comment. The note survives the `StreamResetEvent` that follows it.

**Regression guard.** `docs/manual/headless.md` lists each narration line `--format text` prints and the notices `--format json` silences. Add one sentence with the cut's wording beside the malformed-chunk one, and `reasoning_cut` to the list of notices that go quiet under `--format json`.

**Files:** internal/run/transcript.go, internal/run/transcript_test.go, cmd/apogee/headless.go, cmd/apogee/headless_test.go, docs/manual/headless.md
**Read first:** internal/run/transcript.go — transcriptFold.fold, appendText; internal/run/transcript_test.go — the malformed-chunks note test; cmd/apogee/headless.go — narrationSink.narrate and its type comment; cmd/apogee/headless_test.go — TestNarrationSinkForwardsEveryEvent, TestHeadlessFormatJSONSuppressesTheNarration

**Tests:** one per surface.

**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -count=1 ./internal/run/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'Narrat|ReasoningCut' ./cmd/apogee/`

**Commit:** `feat(headless): show a note when a reply's reasoning is cut off`

## 4. Let a reader end a reply's stream early, and name the models that can stop thinking — ✅ DONE (2026-12-24)

**What:** Recast at the regression check (2026-12-24).
**Goal:** the engine's one stream consumer can end a request before its terminal delta without cancelling the Turn's context, and says so in its result; the provider answers whether an anthropic model accepts `thinking: disabled`.
**Approach (assumed at the header base):**
- `collectCompletion`'s `observe` returns `stop bool`. It streams over a child context of ctx: the delta that asked to stop is still folded, then the child context is cancelled and the range is drained to its end, never left with `break` (see the guard). `completion` gains `cut bool`; `failed` stays false and `finish`, `usage` and `toolCalls` stay empty. The stripper still splits what arrived.
- The summarizer's observer (`compactCompleter.Complete`) and `streamResponse`'s always return false here.
- `provider.AnthropicCanDisableThinking(model string) bool`, true exactly where `anthropicNoEffortShapeFor` is `anthropicNoEffortDisabled`. One table, no second list of models.

**Regression guard.** Do not `break`; stop and drain as the Approach says. While draining, only DeltaAttempt is still handed to `observe`; every other delta, the terminal DeltaError and even a DeltaDone already buffered included, is neither observed nor folded, and the caller's ctx.Err() stays nil. The provider thus yields the request's attempt with outcome `cancelled` (ADR 0085 decision 4 holds; server stats already exclude that outcome). The identity-stamped attempt test and the two provider pins run over a listening stub (`stubllm.New`, a real socket) with a `TokenDelay` script, never over `InProcess`/`Transport()`, whose pipe ignores the request's context. The stop-and-drain tests over scripted deltas stay as they are. When the server's terminal chunk was already received before the cancel, the attempt may read `ok`; that is accepted, and the reply still counts as cut. The provider pins have no bite check; the bite checks are the Collect tests and the predicate test.

**Files:** internal/agent/collect.go, internal/agent/collect_test.go, internal/agent/loop.go, internal/agent/compact.go, internal/provider/wire_anthropic.go, internal/provider/wire_anthropic_test.go, internal/provider/stream_test.go
**Read first:** internal/agent/collect.go — collectCompletion, completion; internal/agent/loop.go — streamResponse (observe closure); internal/provider/attempt.go — attemptRecorder.wrap, faultOutcome, end; internal/provider/reply_accumulator.go — replyAccumulator.run, finish; internal/provider/wire_anthropic.go — anthropicNoEffortShapes, anthropicModelRowFor, anthropicNoEffortShapeFor; internal/agent/collect_test.go — scriptedDeltas, TestCollectCompletionFoldsEveryDeltaKind; internal/stubllm/server.go — New, InProcess, writeStream; internal/provider/attempt_test.go — TestAttemptCancelledMidStream, identified, attemptsOf

**Tests:** a stop on the k-th reasoning delta yields exactly the text up to and including it, `cut` true, `failed` false, and `ctx.Err()` nil; a `DeltaDone` buffered after the stop is ignored; while draining, only `DeltaAttempt` reaches `observe`; an identity-stamped Client over a listening stub (`stubllm.New`) with a `TokenDelay` script yields exactly one attempt, `cancelled`, after a stop; as pins of existing behaviour with no bite check, a Client over such a listening stub, which would stream on, sees body and request context released after the stop, on both wires; the predicate over every row of the table and one unlisted model.

**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Collect' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Anthropic|ConsumerStop' ./internal/provider/`

**Commit:** `refactor(agent): let the stream consumer end a reply early`

## 5. Cut a reply that only reasons once it passes the model's limit — ✅ DONE (2026-12-24)

NOTES (2026-12-24): consequential edit — internal/agent/doc.go: made necessary by the new file reasoningcut.go (TestDocMapNamesEveryFile)
NOTES (2026-12-24): consequential edit — internal/agent/wire.go: made necessary by the cut setting the stall latch (ReasoningPaused's comment lists what sets it)
NOTES (2026-12-24): to reuse the strip pass's split, emitVisibleDelta and emitReasoningDelta now take the already-stripped text instead of stripping the accumulation themselves; streamResponse holds the mid-channel check, and a pass strips once instead of up to twice
NOTES (2026-12-24): one strip beyond the throttle: a DeltaThinking on which a cut is due first strips content a throttled pass left unread, since it may hold visible text; only an armed reply past its limit reaches it
NOTES (2026-12-24): the provider yields tool calls only just before Done, so a reply that reasons past the limit after an unfinished tool call would be cut and the call lost; the item's rule judges visible text only and is implemented as written

**What:** Depends on items 1, 2 and 4.
**Goal:** with a limit set and `reasoning-off-after-stall` on, a reply that streams reasoning past the limit and has shown no visible text is ended, one `ReasoningCutEvent` then one `StreamResetEvent` go out, and the same request is sent again asking for reasoning off, spending no other retry.
**Approach (assumed at the header base):** new file `internal/agent/reasoningcut.go` holds the whole rule in two pieces; `loop.go` only calls them.
- **When armed**, `(a *Agent) reasoningCutLimit(t *turnRun, isPaused bool) int`, read once per attempt; 0 means never cut. It is the profile's `CutTokens`, and 0 when: `ReasoningOffAfterStallOn()` is false (Bypass included); the request already asks for reasoning off (`isPaused`, or the user's effort is `off` or `none`); the Turn has spent its cut; the server refused reasoning off earlier in this Exchange; `offMeansOff()` is false; or the wire is anthropic and `provider.AnthropicCanDisableThinking` is false.
- **What is counted**: exactly the bytes `streamResponse` emits as `ReasoningEvent`s for this reply, from `DeltaThinking` and from the inline channel alike. A cut is due when their estimate is at or above the limit, the accumulated content's visible part is blank (`strings.TrimSpace`), and reasoning is still running: this delta is a `DeltaThinking`, or the inline channel is open (`stripper.IsMidChannel`) after this delta. Visibility is judged on the current strip and never latched, because an opener split over two deltas shows for a moment. A pre-opened channel that no server splits emits nothing before its closer, so it is never cut.
- **What follows**, in `respondAndReview` after the `ctx.Err()` check (a user's cancel wins) and before `reply.failed`: set `turns.reasoningStalled`, set the new latch `turnRun.reasoningCutSpent`, emit both events, `continue`. No post-response Moment, no `attempt++`, no `capRetrySpent`, no `emptyRetries`.
- **Refusal**: the `refusedReasoningOff` branch also sets `turnLifecycle.offRefused`, cleared in `closeExchange` and `restore`.
- The doc comments of `respondAndReview` and `turnRun` name the cut beside the other budgets.

**Regression guard.** On the wire of events the cut request's `upstream_attempt` (`cancelled`) comes first, then `reasoning_cut`, then `stream_reset`. The tests of the cut's rule may stay on the in-process stub and then assert only `reasoning_cut` before `stream_reset`, the requests and the effort. One separate test over a listening stub with a `TokenDelay` script asserts the order `upstream_attempt` (`cancelled`), `reasoning_cut`, `stream_reset`. `internal/stubllm/transport.go` is not changed. Keep the strip throttle (`streamStripDue`): judge the cut only inside a strip pass (the `strip` closure, reusing its split) and on a `DeltaThinking`, and test the cheap bound (estimate at or above the limit) first, so an unarmed or under-limit stream does no extra strip.

**Files:** internal/agent/reasoningcut.go, internal/agent/reasoningcut_test.go, internal/agent/loop.go, internal/agent/turn.go
**Read first:** internal/agent/loop.go — respondAndReview, streamResponse, emitReasoningDelta, emitVisibleDelta, spendCapRetry, refusedReasoningOff; internal/agent/turn.go — turnRun, turnLifecycle.reasoningStalled, closeExchange, restore; internal/agent/wire.go — ReasoningPaused, requestEffort, resolvedEffort; internal/agent/compact.go — offMeansOff; internal/context/budget.go — TokenEstimator.EstimateTokens; internal/processing/parserfor.go — IsMidChannel; internal/agent/reasoningstall_test.go — stallConfig, newStallAgent, assertEfforts, TestReasoningStall_RefusedOffFallsBack; internal/stubllm/script.go — Turn.ReasoningChunks, Turn.Chunks

**Tests** (scripted streams, `ReasoningChunks` / `Chunks`): cut at the limit, next request off, write, effort back; the event's three numbers equal the sum over the `ReasoningEvent`s before it; inline `<think>` with its opener split over two deltas is cut; an inline span that closes in the delta that passes the limit is not; text before the limit, then reasoning past it, is not; reasoning under the limit, then a long tool call or long text, is not; whitespace content does not count as shown; after a cut, a model that ignores off and ends at the cap still gets the cap retry and then the empty-reply retries; at most one cut per Turn; off refused with a 400: resent at the user's effort, not cut again in that Exchange, cut again in the next; a cancel mid-reasoning ends cancelled with no cut event. These stay on the in-process stub and assert `reasoning_cut` before `stream_reset`, the requests and the effort. One separate test over a listening stub (`stubllm.New`) with a `TokenDelay` script: the events of a cut arrive as `upstream_attempt` (`cancelled`), `reasoning_cut`, `stream_reset`.

**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'ReasoningCut|ReasoningStall' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'EmptyReply|CutOff|Restream|Cancel' ./internal/agent/`

**Commit:** `feat(agent): cut a reply that only reasons past the model's limit`

## 6. Prove that nothing changes where a cut may not act — ✅ DONE (2026-12-24)

**What:** Test-only. Depends on item 5.
One table test, `TestReasoningCut_OffIsByteIdentical`: a script whose first reply reasons past the limit runs once per row with a limit set and once with none, and both runs must send byte-equal request bodies and emit equal events (times and random ids normalised in one helper). Rows: `reasoning-off-after-stall` off; Bypass on; dialects `openai`, `off` and none; user effort `off` and `none`; anthropic wire on one model of each no-off shape (`claude-opus-5-5`, `claude-sonnet-5-5`); a server that streams no reasoning. A control row (kwargs, effort high, key on) must differ, so the table can fail.
A second test: a child agent on another model uses its own profile's limit and its own one cut per Turn, the parent's latch stays clear, and the child's event carries its depth and run id. A third: an anthropic model that accepts `disabled` is cut and its next body carries `thinking: {"type":"disabled"}`.

**Regression guard.** The equality rows compare runs in which nothing is cut, so they may stay on the in-process stub.

**Files:** internal/agent/reasoningcut_off_test.go
**Read first:** internal/agent/reasoningstall_test.go — TestReasoningStall_InertWhereItMustBe, TestReasoningStall_OtherWires (anthropic wire setup), TestReasoningStall_IsPerAgent, bodyWithoutEffort; internal/agent/harness_test.go — scriptedResponder, scriptedUpstream.requests; internal/agent/serverbinding.go — the binding's Profile onto cfg.Profile; internal/provider/wire_anthropic.go — anthropicNoEffortShapes; internal/stubllm/server.go — writeMessagesStream, messageEvents; internal/domain/events.go — EventBase (Depth, RunID)

**Tests:** the item is the tests.

**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'ReasoningCut' ./internal/agent/`

**Commit:** `test(agent): pin that a reasoning cut changes nothing where it may not act`

## 7. Keep reasoning off until the Exchange ends, in the engine — ✅ DONE (2026-12-24)

NOTES (2026-12-24): internal/floor/doc.go is listed but unchanged: it says nothing about when a stall ends and does not count the ship-off keys
NOTES (2026-12-24): the /effort note's text (effortPausedSuffix, internal/tui/effort.go) still says the level "applies after the next file change or the end of this exchange", which is wrong about the file change while the new key is on; no item names it, and it is left alone because it is user-visible text, not a comment

**What:** Depends on item 5.
**Goal:** with `ReasoningOffUntilExchangeEnd` and `ReasoningOffAfterStall` both on, a file-changing call does not end a stall; the Exchange's end and a refused off rung still do. With `ReasoningOffUntilExchangeEnd` off, or without `ReasoningOffAfterStall`, or under Bypass, requests are byte-equal to those sent without the new key.
**Approach (assumed at the header base):**
- `Generation` and `domain.Config` gain `ReasoningOffUntilExchangeEnd bool`; the one read is `Generation.ReasoningOffUntilExchangeEndOn()`: the key and `ReasoningOffAfterStallOn()`, which carries the Bypass rule.
- Wired beside `ReasoningOffAfterStall` in `construct.go`, `agent.go` (`SetReactions`, the live accessor) and `subagent.go` (a child inherits it).
- `step`, where `floor.HasIntactFileMutatingCall` clears the latch: skipped while the new key is on. Nothing else about the latch moves.
- Guard rule: every comment in `internal/domain`, `internal/agent`, `internal/floor` and `internal/tui` that says when a stall ends, or counts the ship-off keys, stays true (`grep -rn -i 'five ship-off\|none of the five\|file-changing tool call\|intact file-mutating' internal/domain internal/agent internal/floor internal/tui`).

**Regression guard.** The new accessor gets a test of its own and joins setlive_test.go's shipOffKeys table but not the domain table. The guard grep of item 7 covers `internal/domain internal/agent internal/floor internal/tui`; the counts in cmd/apogee and internal/config belong to item 8, whose Approach says so. (The domain table, `TestGenerationShipOffKeyAccessorsResolveBypass`, expects a key alone to read on.)

**Files:** internal/domain/reaction.go, internal/domain/reaction_test.go, internal/domain/config.go, internal/agent/agent.go, internal/agent/construct.go, internal/agent/subagent.go, internal/agent/loop.go, internal/agent/turn.go, internal/agent/setlive_test.go, internal/agent/reasoningstall_test.go, internal/floor/doc.go, internal/tui/tui.go
**Read first:** internal/agent/loop.go — step (floor.HasIntactFileMutatingCall site); internal/domain/reaction.go — Generation, ReasoningOffAfterStallOn; internal/agent/agent.go — installGeneration, Generation, reasoningOffAfterStall; internal/agent/construct.go — generationSeed; internal/agent/subagent.go — newChildAgent (childCfg ship-off keys); internal/agent/setlive_test.go — shipOffKeys, TestAgentSetReactionsCarriesTheShipOffKey; internal/agent/subagent_test.go — TestSubAgent_ChildInheritsTheLiveShipOffKey; internal/agent/turn.go — turnLifecycle.reasoningStalled

**Tests:** stall, write, write, answer: off on every request after the stall, the user's effort on the next Exchange's first; a refused off rung still ends it; a later stall in the next Exchange starts it again; a task that writes nothing behaves the same with the key on and off; key on with `reasoning-off-after-stall` off, and both on under Bypass, send bodies byte-equal to the key off; a cut (item 5) starts it as a stall does; a live `SetReactions` that switches the key off lets the next write end the stall; the accessor's own test: on only with both keys on and Bypass off.

**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'ReasoningStall|ReasoningCut|SetReactions|ShipOff' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -count=1 ./internal/domain/`

**Commit:** `feat(agent): add a rule that keeps reasoning off until the exchange ends`

## 8. Add the config key and settings row for the return rule — ✅ DONE (2026-12-24)

**What:** Depends on item 7.
**Goal:** `reasoning-off-until-exchange-end: true` in the config file reaches the engine at start, in a Firing and by a live `/settings` flip; it defaults to false, has no flag and no environment variable, and its row says it needs `reasoning-off-after-stall`.
**Approach (assumed at the header base):** mirror `reasoning-off-after-stall` at every one of its sites, as commit `adc5b4ea5` added it: `fileConfig`, `Options`, the registry row, the template, `wire_config.go`, `wire_engine.go`, `wire_settings.go` (generation, setter, row, apply) and the test tables `shipOffSettingKeys` and `settingsrows_test.go`. Guard rule: every count of the ship-off keys in `internal/config` and `cmd/apogee` becomes six; these two trees are this item's, since item 7's grep leaves them out (`grep -rn -i 'five ship-off\|five more switches\|none of the five' internal/config cmd docs/manual/configuration.md`).

**Regression guard.** Item 8 also adds the key's entry and the count six to "The ship-off keys" in docs/manual/configuration.md (Files gains that path), so that TestManualDocumentsEverySettingsKey passes; its Acceptance runs that test by name. Item 10 completes that entry (links, limits) and keeps owning the rest of the manual.

**Files:** internal/config/config.go, internal/config/config_test.go, internal/config/options.go, internal/config/registry.go, internal/config/registry_test.go, internal/config/defaults/config.yaml, cmd/apogee/wire_config.go, cmd/apogee/wire_config_test.go, cmd/apogee/wire_engine.go, cmd/apogee/wire_settings.go, cmd/apogee/wire_settings_test.go, cmd/apogee/settingsrows_test.go, cmd/apogee/wire_boot_test.go, docs/manual/configuration.md
**Read first:** internal/config/registry.go — the `reasoning-off-after-stall` row; internal/config/config.go — fileConfig.ReasoningOffAfterStall; internal/config/options.go — Options.ReasoningOffAfterStall; cmd/apogee/wire_settings.go — setReasoningOffAfterStall, applyReasoningOffAfterStall, the row table, the generation projection; cmd/apogee/wire_config.go, cmd/apogee/wire_engine.go — the Config and Generation projections; cmd/apogee/wire_settings_test.go — shipOffSettingKeys; internal/config/config_test.go — TestApplyConfigShipOffKeys, TestEveryConfigKeyReachesTheOptions; cmd/apogee/docs_settings_test.go — TestManualDocumentsEverySettingsKey

**Tests:** the existing per-key tables gain the row, each proving that flipping it moves no other key.

**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'ShipOff|Registry|Defaults|Unknown|ReasoningOff|EveryConfigKey' ./internal/config/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'ShipOff|Settings|Generation|WireConfig|TestManualDocumentsEverySettingsKey' ./cmd/apogee/`

**Commit:** `feat(config): add the key reasoning-off-until-exchange-end`

## 9. Drive both keys through a headless run and the TUI — ✅ DONE (2026-12-24)

NOTES (2026-12-24): under `--bypass` the overlong first reply streams without a TokenDelay, since nothing cuts it and the paced reply would take about 16 s; the two cut rows and the event-line test keep the delay
NOTES (2026-12-24): TestE2EReasoningStallShowsOffUntilTheWrite keeps its claims, but its discovery, effort and footer code moved into helpers the new tests share

**What:** Test-only. Depends on items 3, 5 and 8.
Through the composed binary, each config read from a real file, against `internal/stubllm` with a `/props` that yields the `kwargs` dialect:
- `apogee headless --format json` with `reasoning-off-after-stall: true` and `cut-tokens: 50` on the stub model's profile; the first reply streams reasoning far past it. Stdout holds exactly one `reasoning_cut` line with `limit` 50, `tokens` at least 50 and `chars` equal to the summed `data.text` bytes of the `reasoning` lines before it, then a `stream_reset`; the second request carries `enable_thinking: false`; the run ends 0.
- The same with `reasoning-off-until-exchange-end: true` and two writes: every request after the cut is off. Without it, the request after the first write carries the profile's effort.
- The same config with `--bypass`: no `reasoning_cut` line and every request at the profile's effort.
- TUI: the cut's note is on screen, the footer reads `off`, and with the return key on it still reads `off` after the write and the profile's effort once the Exchange is over.

**Regression guard.** The composed-binary test runs over a listening stub, with a `TokenDelay` on the reply that is cut, so its attempt reads `cancelled`. The headless test also asserts that the cut request has one `upstream_attempt` line with outcome `cancelled` before the `reasoning_cut` line and no `usage` line. A headless run does stamp the server identity: every Client the engine dials gets `provider.WithServerIdentity` (`internal/agent/construct.go`, checked at 2dc24b75c).

**Files:** cmd/apogee/headless_reasoningcut_test.go, cmd/apogee/e2e_reasoningstall_test.go
**Read first:** cmd/apogee/e2e_reasoningstall_test.go — TestE2EReasoningStallShowsOffUntilTheWrite, stallConfig, stallRetryGate; cmd/apogee/headless_continuation_test.go — headlessCutRun (real engine, but its Script has no Discovery/Props), cutRun, cutReply, writeFileTurn (names taken: "cut" there is the output-cap cut); cmd/apogee/e2e_eventlines_test.go — eventLinesHome, headlessEventLines; cmd/apogee/headless_test.go — jsonEventLines, finishedFrame; cmd/apogee/e2e_support_test.go — launchTUIConfigured, appendHomeConfig; internal/stubllm/script.go — Turn.Reasoning, ReasoningChunks, ChunkRunes, Usage, Discovery.Props; internal/stubllm/server.go — writeStream; internal/eventjson/encode.go — reasoningData, streamResetData

**Tests:** the item is the tests.

**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'ReasoningCut|ReasoningStall' ./cmd/apogee/`

**Commit:** `test(headless): drive the reasoning cut and the later return end to end`

## 10. Record the decisions in ADR 0050 and document both keys — ✅ DONE (2026-12-24)

NOTES (2026-12-24): docs/manual/headless.md is listed but unchanged: it holds no list or count of the ship-off keys, and items 2 and 3 already documented the event line and the note
NOTES (2026-12-24): layout.md is listed but unchanged: its footer sentence on `reasoning-off-after-stall` is still true
NOTES (2026-12-24): model-profile.md, ADR 0058's Status line and the amendment say "part" where the plan says "half", since there are now three
NOTES (2026-12-24): the manual also names claude-sonnet-5-5 as never cut: `off` sends it `thinking: between_tools`, so AnthropicCanDisableThinking is false for it

**What:** Depends on items 5, 7 and 8.
**Goal:** ADR 0050 carries the owner's decisions of 2026-12-24, and the manual says what each key does, where it is set, when it does nothing and what it costs.
**Approach (assumed at the header base):**
- Child Note `adr-0050-amend-1224` holding every ratified call of this plan's header and both derived ones, with the figures behind them from the two issues (copy, do not re-derive). It says how the cut fits the rejected `--reasoning-budget` and answers `reasoning-only-first-reply`'s reading; that it replaces `adr-0050-amend-1220`'s end at the first file change while the second key is on; that `cut-tokens` is a third independent half of the profile's thinking axis (ADR 0058); and that ADR 0046 is unchanged because a cut never spends the cap retry. Named on ADR 0050's Status line and in its reading list.
- `docs/manual/configuration.md`: "The ship-off keys" has `reasoning-off-until-exchange-end` and the count six from item 8, and this item completes that entry (links, limits); "How hard a model thinks" gains `cut-tokens` with a config example (8000 and 16000, named as measured on one task and one server, and counted there in the server's tokens: with the estimate's ratio near 3.4 on those runs against 3.94 and 3.74 characters per reasoning token, 8000 cuts at about 6,900 of the server's tokens on Qwen4-35B-A3B and 16000 at about 14,500 on Qwen3.8-27B; copy these figures, do not re-derive), and the ship-off entry links to it. Say plainly: it needs `reasoning-off-after-stall`; no effect under Bypass, on a server whose off does not stop reasoning, on Claude models without an off switch, on a server that streams no reasoning, and on an inline channel the template opens unseen; effort keys pinned in `request-extra:` still win; a limit at or above the output cap never acts; the limit counts in apogee's estimate, whose ratio is learned from the prompts sent (4 until the server's first usage report), so where a model's reasoning has more characters per token than its prompts the cut comes before that many of the server's tokens, and the `reasoning_cut` line's `tokens` and `chars` show the ratio at each cut; the cut reply's tokens are missing from apogee's usage totals, while its attempt is recorded as cancelled; whether a hosted provider stops generating and billing when the request ends is up to that provider (OpenRouter documents it for some). The paragraph on the output cap's re-send says a cut does not spend it.
- `docs/manual/commands.md`, `docs/manual/headless.md`: every list or count of the ship-off keys. Glossary Note `thinking-effort`: the cut and the second end rule. Glossary Note `model-profile` and ADR 0058: see the guard. `layout.md`: the footer sentence on `reasoning-off-after-stall` stays true.
- `CHANGELOG.md` entry through the sidecar: both keys, both off by default.

**Regression guard.** The manual's limit reads: the cut reply's tokens are missing from apogee's usage totals, while its attempt is recorded as cancelled. Acceptance runs the TestManual… drift tests by a pattern that matches them. Every Note saying how many halves the thinking axis has, or when a stall ends, stays true (`grep -rn -i 'two halves\|two sub-axes\|file-changing tool call' .capcom/knowledge/glossary .capcom/knowledge/decisions/adr-0058.md`): `model-profile.md` says "two halves". ADR 0058 ("two sub-axes") is not superseded and its Decision text stays as written; its Status line names `adr-0050-amend-1224`, which widens the axis to three.

**Files:** .capcom/knowledge/decisions/adr-0050.md, .capcom/knowledge/decisions/adr-0050/adr-0050-amend-1224.md, .capcom/knowledge/glossary/glossary-identity/thinking-effort.md, .capcom/knowledge/glossary/glossary-identity/model-profile.md, .capcom/knowledge/decisions/adr-0058.md, docs/manual/configuration.md, docs/manual/commands.md, docs/manual/headless.md, layout.md
**Read first:** .capcom/knowledge/decisions/adr-0050.md — Status line, reading-order sentence; .capcom/knowledge/decisions/adr-0050/adr-0050-amend-1220.md, adr-0050-rejected.md; docs/manual/configuration.md — "The ship-off keys" (yaml block and the `reasoning-off-after-stall` bullet), "How hard a model thinks — effort", the output-cap re-send paragraph; docs/manual/commands.md — "So do the five ship-off keys" sentence; layout.md — footer sentence on `reasoning-off-after-stall`; .capcom/knowledge/glossary/glossary-identity/thinking-effort.md, model-profile.md; cmd/apogee/docs_settings_test.go — TestManualDocumentsEverySettingsKey, manualDocumentsSetting

**Tests:** the documentation drift tests (`TestManualDocumentsEverySettingsKey`, `TestManualListsEveryEventLineKind`).

**Acceptance:**
- `capcom check`
- `capcom know show "ADR 0050" | grep -c 'adr-0050-amend-1224'` prints at least 2
- `grep -c 'cut-tokens' docs/manual/configuration.md` and `grep -c 'reasoning-off-until-exchange-end' docs/manual/configuration.md` print at least 2 each
- `GOMEMLIMIT=2GiB go test -count=1 -run 'TestManual' ./cmd/apogee/`

**Commit:** `docs(adr): record the reasoning cut and the later return in ADR 0050`

## 11. Log on both issues what the bench needs — ✅ DONE (2026-12-24)

NOTES (2026-12-24): the implementer wrote the two log entries with `capcom log` although its general brief bars touching tickets, because the entries are this item's whole deliverable; nothing was closed or otherwise edited
NOTES (2026-12-24): beyond the listed points the entries say to count cuts by `reasoning_cut` and not by the outcome `cancelled`, to check the pattern against `data.model`, and which two arms each issue's test compares

**What:** Depends on items 9 and 10.
**Goal:** each issue's log says how to set up its bench arm, and both issues are still open.
**Approach (assumed at the header base):** one `capcom log` per issue, read off the finished tree and not off this plan.
- `runaway-reasoning-cut`: the key path `model-profiles: <pattern>: thinking: cut-tokens`, that it needs `reasoning-off-after-stall: true`, the values 8000 (35B) and 16000 (27B), the unit (apogee's token estimate: bytes over a ratio learned from the server's prompt counts, starting at 4), that the issue's tables count in the server's tokens while this limit cuts roughly a tenth earlier on both models (the manual's sentence from item 10, with its figures), that `<pattern>` must match the model name apogee resolves, the event `reasoning_cut` with `data.tokens`, `data.chars`, `data.limit`, and that a cut request has no `usage` line, and its `upstream_attempt` line has outcome `cancelled` and its duration.
- `reasoning-off-later-return`: `reasoning-off-until-exchange-end: true` beside `reasoning-off-after-stall: true`; no event of its own, so an arm is checked by the effort on the requests.
- Both: the four arms the keys allow (stall key alone, with the cut, with the return rule, with both), the commit of item 10, and that the bench run and the owner's decision are what is left.

**Files:** .capcom/issues/agentbench-efficiency-findings/runaway-reasoning-cut.md, .capcom/issues/agentbench-efficiency-findings/reasoning-off-later-return.md
**Read first:** .capcom/issues/agentbench-efficiency-findings/runaway-reasoning-cut.md, reasoning-off-later-return.md — no `## Log` yet, so `capcom show --section log` fails until the first `capcom log`; .capcom/issues/agentbench-efficiency-findings/reasoning-stall-recovery.md — its `## Log` as the model; internal/context/budget.go — TokenEstimator.EstimateTokens, DefaultCharsPerToken (4.0); internal/eventjson/encode.go — kindUpstreamAttempt, kindStreamReset

**Tests:** none; the log is checked by reading it back.

**Acceptance:**
- `capcom show runaway-reasoning-cut --section log | grep -c 'reasoning_cut'` prints at least 1
- `capcom show reasoning-off-later-return --section log | grep -c 'reasoning-off-until-exchange-end'` prints at least 1
- `capcom list runaway-reasoning-cut reasoning-off-later-return` shows both open
- `capcom check`

**Commit:** `chore(capcom): log what the bench needs for the reasoning cut and the later return`
