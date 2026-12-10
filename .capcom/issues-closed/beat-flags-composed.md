---
title: "Every heartbeat consumer composes its own server verdict from raw Beat flags (architecture review 2026-12-10 #5)"
status: done
type: task
priority: 3
labels: [architecture]
plan: 2026-12-10 - 02 - server-state-verdict-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T16:57:07Z
reason: "Pursued: Beat carries one State, consumers read it, raw flags removed — item 3 by 2026-12-10 - 02 - server-state-verdict-plan (archived at 783079308)"
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 5), read at c0b391cd1, not built or run.

`heartbeat.Beat` (internal/heartbeat/heartbeat.go:77-101) exposes Reachable, Answered, Throttled and Failure, and each consumer builds its own verdict: Reachable is read at 12 code sites in cmd/apogee and internal/tui; the debounce threshold is stated twice (`offlineFailureThreshold`, internal/tui/heartbeat.go:193; `delegationFailureThreshold`, cmd/apogee/delegation.go:517); the schedule latch turns the TUI's verdict back into a fake Beat (cmd/apogee/schedule.go:198-201). Discovery turns a 503 into a bare StatusError (internal/provider/discovery.go:347-349), so it cannot tell "loading" from "broken", while the completion path's `isLoadingReply` (internal/provider/client.go:818-838) waits up to 10 minutes on a loading server. Offline recovery (2026-12-05 plan) made observation single-flight but added two raw Reachable reads and a cadence rule that now also drives the Sub-agent server's beat.

The review proposes that discovery classify a server once (up, loading, throttled, answered with an error, absent), reusing the provider's loading rule, and consumers pick a state. Keeps ADR 0024 D7. Sibling of the 2026-12-01 review's card 8 (one fault ladder) and `fold-skips-loading-wait`; would settle `delegation-notice-debounce-shrunk`, `firing-refusal-drivers-disagree` and `loading-server-shown-offline`.

## Acceptance

- Decided: pursued as a plan or closed as not worth it.
