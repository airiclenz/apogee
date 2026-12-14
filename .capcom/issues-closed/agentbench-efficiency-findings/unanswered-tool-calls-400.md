---
title: After a tool-loop-breaker retry apogee sends an unanswered assistant tool call; the provider answers HTTP 400
status: done
type: task
priority: 1
plan: 2026-12-14 - 00 - unanswered-tool-calls-400-plan.md
created: 2026-12-14T06:35:03Z
closed: 2026-12-14T08:27:03Z
reason: "Resolved by plan '2026-12-14 - 00 - unanswered-tool-calls-400-plan.md' (archived at 8e11362c9): a retried request drops the superseded reply's tool calls, so no assistant tool call goes unanswered; loop-breaker and tool-call-repair pairing pinned by retryexchange tests, headless loop-breaker e2e added. The repair e2e correction pin is tracked in repair-e2e-correction-unpinned."
---

Every time the `tool-loop-breaker` guard fires, the retried request it sends is invalid on the OpenAI Chat Completions wire, and a strict provider rejects it:

```
apogee: upstream HTTP 400: Provider returned error
{"error":{"code":"invalid_request_error","message":"assistant tool calls must be answered before the next message","param":"messages","type":"invalid_request_error"}}
```

apogee does not recover from it. The turn is abandoned, and a headless run ends faulted with exit code 3: "the run's final turn was abandoned — apogee: upstream HTTP 400 …".

## Where it was seen

The setup: apogee headless in a container, stock config (the guard is on by default). The model was `qwen/qwen4-35b-a3b` through OpenRouter, pinned to the Darkbloom int4 endpoint (no fallbacks, Chat Completions wire, context window 196608). Each run worked through one coding task. Over 100 runs (about 6,300 requests), the guard fired exactly 3 times, and all 3 of those retries were rejected this way. No other request got a 400.

| Run | Turn | Last tool result before the guard fired | Effect |
|---|---|---|---|
| a JavaScript state-machine DSL task | 131 | a `terminal` run of the engine's demo | run faulted; its work up to then passed 26 of 27 acceptance checks |
| a Python export-pagination task | 84 | a `terminal` test run, "Ran 67 tests … OK" | run faulted |
| a Python layered-config task (config `git-tools-need-repo: true`) | 17 | — (the superseded reply streamed text before its tool calls) | run faulted |

The event sequence is the same in all three:

1. `upstream_attempt` returns a reply with tool calls (244, 50 and 1,038 output tokens).
2. `reaction_fired` `{"reaction":"tool-loop-breaker","origin":"engine","moment":"post-response","action":"retry"}`.
3. `stream_reset`.
4. `upstream_attempt` comes back within 340–520 ms with 0 output tokens: the provider refused the request outright.
5. `error` (source `loop`), then the HTTP 400 above, and `turn` with `faulted: true`, then `run_finished` with `exit_code: 3`.

## Cause (from the code)

- `floor.ToolLoopBreak` (`internal/floor/loopbreak.go`) fires only on a response that has tool calls: it returns `ok == false` when `resp.ToolCalls()` is empty.
- It is registered with `guardActionRetry` (`internal/agent/builtins.go`), so the engine runs `applyRetry` (`internal/agent/loop.go`). That calls `req.AppendSupersededAssistant(resp.Text(), resp.ToolCalls())`, then `injectCorrection(req, inject, …)`.
- `Request.AppendSupersededAssistant` (`internal/domain/request.go`) appends the superseded reply as an assistant message with its tool calls. With an assistant tail, `injectCorrection` places the correction as a following user message.
- So the retried request ends `…, tool result, assistant{tool_calls: [the repeated calls]}, user{loop-breaker directive}`. The tool calls in that assistant message have no tool results. A strict provider rejects that.

Because the loop breaker always supersedes a reply with tool calls, every firing produces this request. Four guards take `guardActionRetry`: `tool-loop-breaker`, `tool-call-repair`, `empty-response-recovery` and `tool-use-enforcer`. The last two fire on replies without tool calls, so they are not affected. `tool-call-repair` supersedes a reply with a malformed tool call; if that call reaches `AppendSupersededAssistant`, the request is malformed the same way (not checked). Not verified: whether the local llama-server and other lenient servers accept the request. If they do, that would explain why this did not show up before.

## Fix options

- Leave the tool calls out of the superseded assistant message, keeping its text, and describe the repeated calls in the correction instead. The directive already names the repeated tools.
- Or answer each superseded tool call with a synthetic tool result ("not run: superseded by a retry"), so the history stays well formed.

## Acceptance

- In a retried request after any retry correction (`tool-loop-breaker` included), every assistant tool call is followed by its tool result before the next user or assistant message. Equivalently, no superseded tool call is sent unanswered.
- A test drives a `tool-loop-breaker` firing (a reply that repeats the previous turn's exact tool calls), captures the retried request, and checks the tool call / tool result pairing.
- The loop breaker's steering still reaches the model (the directive is in the retried request).
