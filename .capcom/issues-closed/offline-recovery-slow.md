---
title: A server that comes back online is picked up only on the next 60 s beat; sends are refused meanwhile
status: done
type: bug
priority: 2
labels: [slow-box]
plan: 2026-12-05 - 00 - offline-recovery-plan.md
created: 2026-12-05T18:32:10Z
closed: 2026-12-05T22:00:28Z
reason: "Resolved by plan '2026-12-05 - 00 - offline-recovery-plan' (archived at 32ecfc807): on-demand single-flight beat, 10 s offline re-check, Enter while offline checks at once and sends on recovery, driven e2e TestE2EOfflineRecoverySendsOnEnter."
---

Reported by the owner on v0.37.1: a session marked offline keeps refusing sends long after its server has come back up. Every ⏎ answers `cannot send — server offline (<endpoint>): <server>: model discovery: … context deadline exceeded`, and the session only recovers when the next heartbeat happens to land.

How it plays out today (TUI):

- `internal/heartbeat/heartbeat.go:39` — `Interval = 2 * provider.DiscoveryTimeout`, and `internal/provider/discovery.go:25` sets `DiscoveryTimeout = 30s`, so beats are 60 s apart.
- `internal/tui/heartbeat.go:252` (`beatTick`) waits that 60 s from when the previous beat *landed*. While the server is unreachable, each beat itself hangs up to 30 s before failing with `context deadline exceeded`.
- So a server that comes up just after a beat started is first seen up to ~90 s later (30 s hung beat + 60 s wait).
- `internal/tui/model.go:2360` — a refused send only adds the offline note (`upstreamBlockNote`) and returns. It does not ask for a fresh beat, so the person's own attempt to send tells apogee nothing; they can only wait and retry blind.

The 30 s budget and 60 s cadence were raised on purpose (`discovery-offline-misread`) so a busy local server is not called dead. That trade-off is right for *going* offline. It is wrong for *coming back*: a server that answers returns at once, so checking again sooner costs nothing when it is up.

Possible directions (design decides):
- A refused send (and the Exchange-opening verbs that share `blockedUpstream`) triggers an immediate beat, and sends the held message if that beat lands.
- While offline, beat on a shorter cadence (or back off from a short start) instead of the full `Interval`.

Check whether headless / daemon / `/schedule` Firings have the same slow pickup (`cmd/apogee/wire_firing.go`), since they share the offline refusal.

## Why

The person sees their server running, presses ⏎, and is refused for up to ~90 s with a stale 'server offline' error. A slow machine should make apogee slower, never broken, but here it looks broken, and retrying a send does nothing to speed it up.

## Acceptance

- In the TUI, a send attempted while the session is marked offline and the server is back up goes through (or is held and sent) within a few seconds, without waiting for the next scheduled beat.
- A server that really is still down keeps being refused with the same offline note, and repeated ⏎ does not stack overlapping beats or spam the transcript.
- A busy (saturated) local server is still not marked offline: the going-offline debounce from discovery-offline-misread is unchanged.
- A stubllm-driven tuitest covers: server down → marked offline → server up → send succeeds without waiting the full heartbeat.Interval.
