---
title: Watch sweep misses reaches to the inert engine and nil session host
status: done
type: task
priority: 3
labels: [tui, test]
created: 2026-12-01T22:14:00Z
closed: 2026-12-02T08:11:56Z
reason: "sweepLineOutcome and the dropdown branch read a test-owned sweepVerbOutcomes table (a missing or stale row fails by name); the fixture wraps the inert engine and seats a recording stand-in for the nil session host, checked after every step. Bites: a ClearContext or Rotate in runVersion and an extra watchVerbs row each fail naming the act; with the old file the ClearContext passed silently."
---

Deferred out of the watch-view-binding plan run (item 7). `TestWatchReachesNoHostThroughAnyCommandOrPicker` (`internal/tui/watch_sweep_test.go:92`) derives a typed line's expected outcome in `sweepLineOutcome` (`internal/tui/watch_sweep_test.go:221`) from `watching.watchRefuses` itself (line 226), not from the `watchVerbs` table it checks elsewhere (line 158), so the expectation follows the code under test. Calls to the inert engine or to the watch's nil session host are not recorded either, so a verb that reaches only those would pass the bite silently.

## Acceptance

- sweepLineOutcome takes the expected outcome from a table independent of watchRefuses
- a reach to the inert engine or the nil session host while watching is recorded and fails the sweep naming the verb
