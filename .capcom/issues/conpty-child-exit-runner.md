---
title: The ConPTY test's child exits 1 on GitHub's Windows runner
status: open
type: bug
priority: 2
created: 2026-12-01T15:18:16Z
---

On GitHub's `windows-latest` runner, the pseudoconsole child that `TestConPTYPaintsTheIntendedFrame` (`internal/tui/conpty_windows_test.go`) re-executes exited with status 1 before writing its result: the fixed arm in run 46486972199 (commit 0490dd57f), the unfixed — negative-control — arm in run 46517938540 (commit 6fb3a4fef). Either arm, so the exit is not tied to apogee's fix. The cause is unknown: the parent drained the child's output to `io.Discard`, so nothing it printed survived. On the owner's Windows 11 arm64 host both arms run and the test passes.

Plan `2026-11-30 - 00 - windows-full-suite-failures-plan` item 13 makes the parent keep the last 8 KiB of the child's output and log it, with the exit status and the result's `Err` when one was written, on any non-zero exit. A child that exits non-zero without writing a result now skips the test with a `windows:` reason naming this issue; a child that wrote a result and still exited non-zero fails as before. A skipped test's log only prints under `-v`, so CI's `windows tests` job runs `go test -race -count=1 -v -run '^TestConPTY' ./internal/tui/` as a step of its own: that step's log is where the tail is read.

## Why

`TestConPTYPaintsTheIntendedFrame` is the regression test for the Windows ghosting bug. While its child dies before answering on the runner, CI never runs the assertion on the hardware it ships to, so a regression of the fix would pass there unseen.

## Acceptance

- The cause is read from the logged tail and the skip is removed or its reason made exact
