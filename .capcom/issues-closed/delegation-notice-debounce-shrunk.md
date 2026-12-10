---
title: The Sub-agent server's unavailable notice may fire after ~20 s instead of ~120 s while the session's server is offline
status: done
type: bug
priority: 1
labels: [regression]
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T21:58:15Z
reason: "Item 1 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27): TestE2EDelegationNoticeWaitsItsDebounceWhileTheSessionIsOffline drives the session server offline and pins the time debounce of the Sub-agent unavailable notice."
---

Unconfirmed: found by reading code in the 2026-12-10 architecture review (docs/reviews/architecture-review-2026-12-10.html, suspected defect 1), at c0b391cd1; not reproduced. If confirmed it is a regression (ADR 0101): it would date from the offline-recovery plan (2026-12-05, v0.37.x).

`delegationFailureThreshold` (cmd/apogee/delegation.go:505-517) debounces the Sub-agent server's unavailable notice by counting failed beats, not time; at the normal Interval that is about 120 s. The Sub-agent server's beat rides the session's beat (cmd/apogee/wire_verbs.go:117-138), and offline recovery made the session beat every 10 s while the session's server is offline (869045be8, internal/tui/heartbeat.go:313-321) and on every send or command refused offline (c5351553d). While the session's server is offline, the threshold is therefore reached in about 20 s or less. The plan's note that delegation's observe comment is "still true of Interval" overlooks this.

## Why

A notice that fires six times sooner than designed reports a sub-agent server as unavailable during a short blip of the session's server.

## Acceptance

- A driven test with the session's server offline and the Sub-agent server failing shows when the unavailable notice fires
- The notice keeps its pre-2026-12-05 debounce in time, or the change is recorded as intended and this is closed with the reason

## Log

- 2026-12-10 Airic Lenz: Item 6 of 2026-12-10 - 02 - server-state-verdict-plan (archived at 783079308) landed the time debounce (delegationNoticeDebounce, unit tests with injected clock). Still open: no driven test with the session's server offline, and the noticeDebounce override field is never set, so its branch is untested.
