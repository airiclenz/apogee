---
title: A compaction summary on a server with a fallback list skips the loading wait but never consults the fallback
status: done
type: bug
priority: 3
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-01T06:11:25Z
closed: 2026-12-10T21:58:16Z
reason: "Item 6 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27): a fold waits out a loading server and follows a retired Upstream's binding, pinned by stubllm tests; ADR 0105 amend-1210 states the rule."
---

Unconfirmed: found by reading code in the 2026-12-01 architecture review (docs/reviews/architecture-review-2026-12-01.html, card 8); not reproduced.

Every request the Agent builds carries `SkipLoadingWait` when the bound server entry names a `fallback:` list (`yieldsLoadingWait`, internal/agent/loop.go:803; set in internal/agent/wire.go:72). A Turn's request pairs that with a consult of the fallback resolver when it faults (`consultFallback`, loop.go:769). The summarizer's request (`compactCompleter.Complete`, internal/agent/compact.go:647) is built the same way but its own retry loop (:685-703) never consults the resolver and never checks for a retired Upstream (`faultedOnRetiredUpstream`, loop.go:749).

So when such a server is still loading its model, a fold should give up the provider's own wait, spend its re-stream budget, fault, and latch the fold stand-down for the Exchange, where a Turn would either wait or move to the fallback. A fold whose request went out before the seat moved to another server should fault where a Turn silently resends.

ADR 0105 lists what triggers a fallover for a Turn's request and says nothing about a fold's own call, so which behaviour is wanted is an owner decision.

## Why

A slow machine loading a model is the normal case apogee is built for; a fold that faults there leaves the session without compaction for the rest of the Exchange.

## Acceptance

- A stubllm test runs a fold against a server that reports "loading" on an entry with a fallback list and pins the decided behaviour (wait, or fall over)
- A stubllm test runs a fold whose Upstream was retired mid-request and pins the decided behaviour
- ADR 0105 is amended to state the rule for a fold's call
