---
title: TestAttemptTTFBWithoutIdleCut scripts its upstream with an httptest closure
status: done
type: task
priority: 2
labels: [windows]
created: 2026-12-01T18:22:59Z
closed: 2026-12-02T07:41:25Z
reason: TestAttemptTTFBWithoutIdleCut scripts stubllm (WithLatency holds the reply a 50 ms pause); still asserts one attempt with TTFB >= 3/4 pause, idle cut off. The pause now precedes the headers; header-vs-body timing stays pinned by TestAttemptKeepalivesAdvanceTTFBNotTTFT (verified by mutation).
---

Deferred from item 25 of the windows-full-suite-failures plan (commit 2ff328a48).

`TestAttemptTTFBWithoutIdleCut` in `internal/provider/attempt_test.go:186` now scripts its upstream with an `httptest` SSE closure (`internal/provider/attempt_test.go:189`-`197`: headers, flush, a `testtime.Fixed` 50 ms pause, then `roundTripSSE`) instead of `sseServer` (`internal/provider/stream_test.go:21`) / `internal/stubllm`. [ADR 0062 amendment 1118](.capcom/knowledge/decisions/adr-0062/adr-0062-amend-1118.md) names only `internal/provider/discovery_test.go` as an exception to "no `httptest` upstream closure that stands in for the LLM: script stubllm".

## Why

The standing test rule (ADR 0062 amend-1118, docs/design/test-drivers.md) keeps the wire shape one reviewed thing; a new hand-rolled upstream is the drift it forbids.

## Acceptance

- TestAttemptTTFBWithoutIdleCut holds its first byte back a pause after the headers without a new `httptest` upstream closure (through `internal/stubllm`, or a documented exception recorded as an ADR 0062 amendment), and still asserts TTFB is recorded at least the pause after send with the idle cut off
