# Plan: a retried request never carries an unanswered tool call

**Goal:** A retry correction (the `tool-loop-breaker`, `tool-call-repair` or any other retry that appends the superseded reply) sends a request a strict Chat Completions or Messages provider accepts: every assistant tool call in it is followed by its tool result. The loop breaker's directive still reaches the model.
**Date:** 2026-12-14
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** bcb07f1c7
**Closes:** unanswered-tool-calls-400

**Sources:**
- `.capcom/issues/agentbench-efficiency-findings/unanswered-tool-calls-400.md` (the defect, the bench evidence, the acceptance)
- `internal/domain/request.go` — `Request.AppendSupersededAssistant`
- `internal/agent/loop.go` — `applyRetry`, `injectCorrection`, `placeReasoningCarry`
- `internal/floor/loopbreak.go` — `ToolLoopBreak`, `buildToolLoopDirective`

**Ratified design calls:**
- **Scope:** this plan fixes `unanswered-tool-calls-400` alone, `tool-call-repair` path included (owner, 2026-12-14).
- **Fix shape:** the superseded assistant message keeps its text and drops its tool calls; no synthetic tool results. The correction names the repeated calls (the loop breaker's directive already does) (owner, 2026-12-14).
- **R1 exchange superseded:** superseded tool calls dropped (owner, 2026-12-14).

**Regression check (2026-12-14, bcb07f1c7):**
- 1: recast — a calls-only superseded reply appends no assistant message and its correction goes on a tool-result tail as an engine note (`InjectContextOnTail`), never the system message, whatever `stable-system-message` says and under Bypass; the user-tail placement before the opening ask is named as intended; three `floorguards_test.go` tests recast; prose-guard greps widened; the R1 exchange in `docs/design/archived/mechanism-catalogue.md:89-96` superseded, `internal/floor/correction.go:8-10` updated.
- 1 (re-check): guard folded — the user-tail placement also covers an Interjection tail and a retry tail left by an earlier text retry, both named in the Goal and pinned by retryexchange tests; `TestFloorGuard_ToolLoopBreakerOnAnIdenticalRepeat` checks the directive in the tail tool message, not by an any-role search; the prose rule widened to comments on when the superseded append is skipped or where a retry's correction lands, with a third finder grep in Acceptance.

**Standing requirements:**
- skills: coding-standards
- Tests that need a model script `internal/stubllm`; never an `httptest` upstream closure.
- On this machine run tests narrowed to one package and one test, `GOMEMLIMIT=2GiB`, never two runs at once.

**Out of scope:**
- Recovering from an upstream HTTP 400 (retrying, repairing history after the fact).
- A request-wide sanitizer for tool-call pairing outside the retry exchange.
- Changing any retry guard's firing rule or directive wording.

## 1. Retried request drops the superseded reply's tool calls — ✅ DONE (2026-12-14)

NOTES (2026-12-14): a retry tail left by an earlier text retry: the calls-only correction lands immediately before that retry's correction (lastExchangeOpening reads the newest request-scoped user message as the opening), not before the Exchange's opening ask. That matches the Goal's "before that retry's correction"; the retryexchange test pins go < draft one < fix two < fix one.
NOTES (2026-12-14): the new placement is keyed on "tool calls and no text" in a new helper `Agent.correctRetry` (loop.go); a wholly empty superseded reply (no text, no calls) keeps injectCorrection's placement unchanged, including the system-message fold with `stable-system-message` off.
NOTES (2026-12-14): reused the existing `wireSystemText` helper (retryview_test.go) instead of adding a second one; the floorguards recasts use `wireMessageContaining`/`wireRoleCount` from the same package.

**What:** Recast at the regression check (2026-12-14). Regression from the retry-exchange seam (R1): every `tool-loop-breaker` firing sends `…, tool result, assistant{tool_calls}, user{directive}`, and a strict provider answers HTTP 400 "assistant tool calls must be answered before the next message"; the headless run faults with exit code 3.

**Regression guard.** (a) Placement — when the superseded reply had tool calls but no text (so no assistant message is appended), the correction is placed at the request's end on a tool-result tail as an engine note on that result (`Request.InjectContextOnTail`, ahead of the wrap-up directive) whatever `stable-system-message` says and under Bypass too — never folded into the system message, so the prompt-cache prefix and system message stay as they were before the fix; on a user tail (exchange-opening `tool-call-repair`) it takes the existing user-tail placement before the Exchange's opening ask, and the Goal names that as intended. That placement also governs a user tail that is not the opening ask, and the Goal names both as intended: an Interjection tail (the correction lands before the human's ask, behind every tool turn) and a retry tail an earlier text retry left (the new correction lands before that retry's correction); a retryexchange test pins each. A superseded reply with text keeps today's path (assistant text, then `injectCorrection`). Add a stable-off (stock config) test and a Bypass test pinning the tool-tail placement and an unchanged system message. (b) Tests — recast `TestFloorGuard_ToolCallRepairRetriesUnderBypass`, `TestFloorGuard_ToolLoopBreakerOnAnIdenticalRepeat` and `TestFloorGuard_ToolLoopBreakerOnAnAlternatingRepeat` in `internal/agent/floorguards_test.go`: no superseded assistant message, the correction at the place (a) sets, the directive found in any role (`wireMessageContaining`, `internal/agent/wave1delivery_test.go`), except `TestFloorGuard_ToolLoopBreakerOnAnIdenticalRepeat`, which checks the directive in the tail tool message (last message, role tool, holding "you just called [read_file]" and "a.go") because an any-role "a.go" search matches the user's ask "read a.go"; the new retryexchange tests search every role the same way. (c) Prose guard — the rule is "every comment that says the superseded message carries its tool calls, line-wrapped ones included, code and tests"; finder `grep -rn -A1 "uperseded" internal | grep -iE "tool( calls)?$|calls"` plus `grep -rn "content + tool calls\|text + tool" internal`; the rule also covers every comment saying when the superseded append is skipped or where a retry's correction lands (`loop.go` `applyRetry`, `injectCorrection`, `placeReasoningCarry`, `carryTaskListOnRetry`; `request.go` `committedLen`), finder `grep -rn "no text and no call\|empty superseded\|empty-superseded\|role-safe user message\|folds it into the system" internal`; the Acceptance greps use all three. (d) The D: finding is superseded explicitly: the R1 retry exchange recorded in `docs/design/archived/mechanism-catalogue.md:89-96` changes only by dropping the superseded tool calls, because that shape is invalid on strict providers (owner chose this fix shape 2026-12-14); the archived catalogue stays as a historical record and is not edited; the comment at `internal/floor/correction.go:8-10` is updated to say so.

**Goal:** after any retry correction, the retried request holds no assistant tool call without a following tool result; the superseded reply's text still rides the request when it had text; a superseded reply with tool calls and no text appends no assistant message, and its correction goes at the request's end: on a tool-result tail as an engine note on that result (`Request.InjectContextOnTail`, ahead of the wrap-up directive) whatever `stable-system-message` says and under Bypass too, never folded into the system message; on a user tail (exchange-opening `tool-call-repair`) it lands before the Exchange's opening ask, as intended — and so on an Interjection tail (before the human's ask, behind every tool turn) and on a retry tail an earlier text retry left (before that retry's correction), both as intended; the directive is in the retried request.

**Approach (assumed at the header base):** `Request.AppendSupersededAssistant` takes the text only and never writes `ToolCalls`; its committed-length freeze and its "append nothing when empty" short-circuit stay, the latter now keyed on empty text alone. Both callers — `applyRetry` and `placeReasoningCarry` in `internal/agent/loop.go` — pass `resp.Text()` only. Extend `Request` in `internal/domain`; no new module, no wire-encoder filtering. Every comment that says the superseded message carries its tool calls, line-wrapped ones included, code and tests (find them: `grep -rn -A1 "uperseded" internal | grep -iE "tool( calls)?$|calls"` plus `grep -rn "content + tool calls\|text + tool" internal`), is rewritten to say text only and why (a strict provider rejects an unanswered call).

**Files:** internal/domain/request.go; internal/domain/request_test.go; internal/agent/loop.go; internal/agent/retryexchange_test.go; internal/agent/floorguards_test.go; internal/floor/correction.go
**Read first:** internal/agent/loop.go — applyRetry, injectCorrection; internal/domain/request.go — AppendSupersededAssistant, InjectContextOnTail, insertBeforeOpening;
internal/agent/floorguards_test.go — TestFloorGuard_ToolLoopBreakerOnAnIdenticalRepeat; internal/agent/retryexchange_test.go — TestRetryExchange_CarriesSupersededAssistantAndCorrection;
internal/agent/wave1delivery_test.go — wireMessageContaining

**Tests:**
- `internal/agent/retryexchange_test.go`: a stubllm test where the second reply repeats the first turn's exact tool calls, so `tool-loop-breaker` fires; on the captured retried request assert that each assistant message's tool calls are each answered by a tool message before the next user or assistant message, and that the loop-breaker directive text is present, searched in every role (`wireMessageContaining`). Flip the existing assertion that the superseded message carries the draft's lookup call.
- Same file: a `tool-call-repair` firing, same pairing assertion.
- Same file: a superseded reply with tool calls and empty text appends no assistant message; the correction lands as an engine note on the tool-result tail (any-role search).
- Same file: on a stock config (`stable-system-message` off) a calls-only superseded reply after a tool result puts the correction on the tool-result tail via `InjectContextOnTail`, and the system message is unchanged from the request before the retry.
- Same file: the same pin under Bypass — correction on the tool-result tail, system message unchanged.
- Same file: an Interjection, then a calls-only repeat that fires `tool-loop-breaker`: the correction lands before the Exchange's opening ask (the intended placement), the request holds no unanswered tool call.
- Same file: a text+calls retry, then a calls-only retry: the second correction lands before the first retry's correction (the intended placement), no unanswered tool call.
- `internal/agent/floorguards_test.go`: recast `TestFloorGuard_ToolCallRepairRetriesUnderBypass`, `TestFloorGuard_ToolLoopBreakerOnAnIdenticalRepeat` and `TestFloorGuard_ToolLoopBreakerOnAnAlternatingRepeat`: no superseded assistant message, the correction at the place the Regression guard sets (before the opening ask on a user tail, an engine note on a tool-result tail), the directive found in any role (`wireMessageContaining`); `TestFloorGuard_ToolLoopBreakerOnAnIdenticalRepeat` instead asserts the last message is role tool and holds "you just called [read_file]" and "a.go".
- `internal/domain/request_test.go`: update call sites to the new signature.

**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/domain/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Retry|Superseded|LoopBreak|Repair|FloorGuard' ./internal/agent/`
- `grep -rn -A1 "uperseded" internal | grep -iE "tool( calls)?$|calls"` and `grep -rn "content + tool calls\|text + tool" internal` print no line that says the superseded message carries its tool calls; `grep -rn "no text and no call\|empty superseded\|empty-superseded\|role-safe user message\|folds it into the system" internal` prints no comment that misstates when the superseded append is skipped or where a retry's correction lands.

**Commit:** `fix(agent): send a retried reply's text without its unanswered tool calls`

## 2. Headless run survives a loop-breaker firing end to end — ✅ DONE (2026-12-14)

NOTES (2026-12-14): the new test `TestHeadlessToolLoopBreakerRetryKeepsEveryToolCallAnswered` also checks that the retried request carries the loop breaker's directive ("you just called [read_file]", any role), the plan Goal's second half; the pairing helper is `assertToolCallsAnswered`, applied to all three captured requests.
NOTES (2026-12-14): confirmed the test fails against the pre-item-1 sources (request.go, loop.go, correction.go checked out from acf7fdeeb~1, then restored): "request 3: assistant message 4's tool call call_2 (read_file) has no tool result before the next user or assistant message".

**What:** Depends on item 1. The journey test for `unanswered-tool-calls-400`: the bench saw the defect as a faulted headless run, so drive that surface.

**Goal:** a test in `cmd/apogee` runs `apogee headless` against a stubllm script in which the model repeats its previous tool calls so `tool-loop-breaker` fires, then finishes; the run exits 0, the event stream records the `reaction_fired` `tool-loop-breaker` retry and no `error`, and every request the stub received pairs each assistant tool call with a tool result before the next user or assistant message.

**Approach (assumed at the header base):** follow the existing headless e2e tests in `cmd/apogee` (`headless_test.go`, `wire_firing_test.go`) for building the run and reading the stub's captured requests; put the pairing check in one test helper in that file, reused for every captured request. No change to `internal/stubllm`.

**Files:** cmd/apogee/headless_test.go
**Read first:** cmd/apogee/headless_test.go — TestHeadlessUnpinnedRunBindsTheServedModel, newHeadlessCommandWith, headlessDeps; cmd/apogee/e2e_stream_test.go — loadScript;
internal/stubllm/match.go — matcher (ordered turns); internal/stubllm/log.go — Message (ToolCalls, ToolCallID); internal/eventjson/encode.go — kindReactionFired, kindError

**Tests:**
- The new headless test above. Against the pre-item-1 tree its pairing assertion fails.

**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Headless.*LoopBreak' ./cmd/apogee/`

**Commit:** `test(e2e): drive a tool-loop-breaker retry through a headless run`
