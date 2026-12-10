---
title: An in-session Firing is refused on a server headless and the daemon would run on
status: done
type: bug
priority: 3
labels: [driver-parity]
plan: 2026-12-10 - 02 - server-state-verdict-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T16:57:07Z
reason: Every Driver refuses a Firing only when Beat.State is Absent; latch carries the published State — item 7 by 2026-12-10 - 02 - server-state-verdict-plan (archived at 783079308)
---

Unconfirmed: found by reading code in the 2026-12-10 architecture review (docs/reviews/architecture-review-2026-12-10.html, suspected defect 2), at c0b391cd1; not reproduced.

The in-session `/schedule` latch copies the TUI's Reachable-based footer verdict into a Beat with both Reachable and Answered set (cmd/apogee/schedule.go:198-201), so an in-session Firing is refused on a server that answers 429, 401 or a loading 503. headless and the daemon gate on `Beat.Answered` (cmd/apogee/wire_firing.go:1051) and would run. That contradicts `Beat.Answered`'s own rule (internal/heartbeat/heartbeat.go:89-100). Dates from 488132858 (2026-09-15) and is documented as "the footer's verdict", so whether it is intended is an owner call. See `beat-flags-composed`.

## Why

The same Firing on the same server should get the same verdict whichever Driver runs it (ADR 0031).

## Acceptance

- Decided: the Drivers agree on when a Firing is refused, or the difference is recorded as intended and this is closed with the reason
