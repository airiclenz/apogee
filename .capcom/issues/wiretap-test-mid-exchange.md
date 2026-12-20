---
title: "TestWireTap_BackgroundChildrenReadNoAgentState fails now and then: SwitchUpstream is refused mid-exchange"
status: open
type: bug
priority: 3
created: 2026-12-20T16:12:02Z
---

`TestWireTap_BackgroundChildrenReadNoAgentState` (`internal/agent/wiretap_test.go`) sometimes fails with `SwitchUpstream while the workflow runs: apogee: cannot submit input mid-exchange`. Seen on commit `40902c4e8` on a Raspberry Pi 5: 1 of 300 runs of the test alone, 2 of 11 runs of the whole package. The cause is not known. Either the test switches while its own Step has left the Exchange open, or the engine really leaves one open there.

## Why

The race suite is the gate before a commit, and one such failure stops it after many minutes.

## Acceptance

- The cause is known and stated here
- 500 runs of the test alone and 20 runs of the package pass on the Pi
