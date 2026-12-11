---
title: "The Firing beat and probe discovery seams take dial facts as positional arguments (architecture review 2026-12-10 #9)"
status: done
type: task
priority: 4
labels: [architecture]
plan: 2026-12-11 - 00 - architecture-review-1210-cleanup-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-11T23:06:50Z
reason: "ADR 0083 part 4 amended 2026-12-11 and pursued as a plan: items 4-5 make the Firing beat seam and probe.Discover take the dial whole; resolved by plan 2026-12-11 - 00 - architecture-review-1210-cleanup-plan (archived at b9d90620e)"
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 9), read at c0b391cd1, not built or run.

`observeServer` (cmd/apogee/wire_firing.go:383-390) splits `upstreamBinding` into five positional arguments and rebuilds it; the beat seam (wire_firing.go:92-94, :437-438; schedule.go:197) and `probe.Discover` (internal/probe/discovery.go:74-81, host.go:39, :95) took a new argument for `api-prefix:` (3 of its 5 host files, 2 of its 3 probe files). `probe.Discover` builds its own Client rather than the Monitor's dial. cmd/apogee/probemodel.go:149-151 hand-copies an `upstreamBinding` literal and will silently drop the next dial key. `fallbackLander.beat` (fallback.go:249) and `heartbeat.NewMonitor` already take the binding or provider options and absorbed api-prefix with no signature edit.

The review proposes the Firing beat seam take the binding, probe take the dial as provider options, and the probemodel literal become a dial.go projection. Contradicts ADR 0083 part 4's 2026-09-30 amendment ("the four-argument `firingInputs.beat` seam stands"); its reopen clauses have not fired (only `firingConfig` of the six arrival sites was edited), so this needs an owner's dated amendment before any plan.

## Acceptance

- Decided: ADR 0083 part 4 amended and pursued as a plan, or closed as not worth it.
