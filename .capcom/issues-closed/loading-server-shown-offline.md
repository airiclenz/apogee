---
title: A server that is still loading its model is shown as offline and sends are refused
status: done
type: bug
priority: 3
plan: 2026-12-10 - 02 - server-state-verdict-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T16:57:07Z
reason: Loading server shown as loading, send held until up, driven test TestE2ELoadingServerHoldsSend — items 4, 5 by 2026-12-10 - 02 - server-state-verdict-plan (archived at 783079308)
---

Unconfirmed: found by reading code in the 2026-12-10 architecture review (docs/reviews/architecture-review-2026-12-10.html, suspected defect 3), at c0b391cd1; not reproduced. Assumes llama-server answers `/v1/models` with its 503 "Loading model" while loading.

Discovery turns a 503 into a bare StatusError (internal/provider/discovery.go:347-349), so the heartbeat cannot tell "loading" from "broken" and the TUI shows the server as offline and refuses sends. The completion path recognises the same reply (`isLoadingReply`, internal/provider/client.go:818-838) and would wait up to 10 minutes (`LoadingBackstop`). See `beat-flags-composed` and `fold-skips-loading-wait`.

## Why

A slow machine makes apogee slower, never broken: a model still loading on a small box is a wait, not an outage.

## Acceptance

- A driven test with stubllm answering the models route with a loading 503 shows the footer state and whether a send is refused
- A loading server is shown as loading and a send waits for it, or the current behaviour is recorded as intended and this is closed with the reason
