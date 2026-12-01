---
title: TestAttemptTTFBWithoutIdleCut scripts its upstream with an httptest closure
status: open
type: task
priority: 2
labels: [windows]
plan: 2026-11-30 - 00 - windows-full-suite-failures-plan.md
created: 2026-12-01T18:22:59Z
---

Deferred from item 25 of the windows-full-suite-failures plan (commit 2ff328a48).

`TestAttemptTTFBWithoutIdleCut` in `internal/provider/attempt_test.go:186` now scripts its upstream with an `httptest` SSE closure (`internal/provider/attempt_test.go:189`-`197`: headers, flush, a `testtime.Fixed` 50 ms pause, then `roundTripSSE`) instead of `sseServer` (`internal/provider/stream_test.go:21`) / `internal/stubllm`. [ADR 0062 amendment 1118](.capcom/knowledge/decisions/adr-0062/adr-0062-amend-1118.md) names only `internal/provider/discovery_test.go` as an exception to "no `httptest` upstream closure that stands in for the LLM: script stubllm".

## Why

The standing test rule (ADR 0062 amend-1118, docs/design/test-drivers.md) keeps the wire shape one reviewed thing; a new hand-rolled upstream is the drift it forbids.

## Acceptance

- TestAttemptTTFBWithoutIdleCut holds its first byte back a pause after the headers without a new `httptest` upstream closure (through `internal/stubllm`, or a documented exception recorded as an ADR 0062 amendment), and still asserts TTFB is recorded at least the pause after send with the idle cut off
