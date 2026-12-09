---
title: watchLiveRow loops without bound when no row is live
status: done
type: bug
priority: 3
labels: [tui, test]
created: 2026-12-01T22:14:00Z
closed: 2026-12-02T07:42:37Z
reason: "watchLiveRow takes t and stops after the frame's row count, failing with the rows the highlight passed; bite-checked: with no live row matched, TestE2EWatchLeavesTheParkedQueueAlone fails in 2.4s (the /sessions picker wraps, so the old loop never ended)."
---

Deferred out of the watch-view-binding plan run (item 5). `watchLiveRow` in `cmd/apogee/e2e_watch_binding_test.go:136` loops on `pickerDown` (`cmd/apogee/e2e_watch_binding_test.go:140`) until the `/sessions` cursor row wears the `● live` cell, with no bound. If the live row never takes the cursor, the test hangs until the package timeout instead of failing fast with a message naming what it saw.

## Acceptance

- watchLiveRow stops after at most the picker's row count (or a testtime budget) and fails the test naming the rows it saw when no row is live
