---
title: The ConPTY test's child exits 1 on GitHub's Windows runner
status: done
type: bug
priority: 2
created: 2026-12-01T15:18:16Z
closed: 2026-12-01T20:36:59Z
reason: "Cause read from the runner's log (CI run 46736130696, fbe5666b6): ultraviolet's input-reader race, charmbracelet/ultraviolet#241 — streamData's write at terminal_reader_windows.go:180 against StreamEvents' read at terminal_reader.go:201. The skip is removed; the test tolerates exactly that race and passes on the runner."
---

On GitHub's `windows-latest` runner, the pseudoconsole child that `TestConPTYPaintsTheIntendedFrame` (`internal/tui/conpty_windows_test.go`) re-executes exited with status 1 before writing its result: the fixed arm in run 46486972199 (commit 0490dd57f), the unfixed — negative-control — arm in run 46517938540 (commit 6fb3a4fef). Either arm, so the exit is not tied to apogee's fix. The cause is unknown: the parent drained the child's output to `io.Discard`, so nothing it printed survived. On the owner's Windows 11 arm64 host both arms run and the test passes.

Plan `2026-11-30 - 00 - windows-full-suite-failures-plan` item 13 makes the parent keep the last 8 KiB of the child's output and log it, with the exit status and the result's `Err` when one was written, on any non-zero exit. A child that exits non-zero without writing a result now skips the test with a `windows:` reason naming this issue; a child that wrote a result and still exited non-zero fails as before. A skipped test's log only prints under `-v`, so CI's `windows tests` job runs `go test -race -count=1 -v -run '^TestConPTY' ./internal/tui/` as a step of its own: that step's log is where the tail is read.

## Why

`TestConPTYPaintsTheIntendedFrame` is the regression test for the Windows ghosting bug. While its child dies before answering on the runner, CI never runs the assertion on the hardware it ships to, so a regression of the fix would pass there unseen.

## Acceptance

- The cause is read from the logged tail and the skip is removed or its reason made exact

## Log

- 2026-12-01 Airic Lenz: CI run 46723335594 (0ac437b71) and 46721925477 (996af9a58): the child now logs why it exits 1 — it writes its result, then the race detector fails TestConPTYChildProcess ('race detected during execution of test'). The racing goroutines are Bubble Tea's input reader in the child: ultraviolet TerminalReader.StreamEvents (terminal_reader.go:149) vs Program.initInputReader (bubbletea v2.0.8 tty.go:79), started from conptyChild (conpty_windows_test.go:450). The 8 KiB tail cuts off the WARNING header and the two access stacks, so the racing field is still unknown; a larger tail (or logging the head of the race report) is the next step. Only blocker left on the windows tests job.
- 2026-12-01 Airic Lenz: Cause identified: the race is ultraviolet's own, charmbracelet/ultraviolet#241 — streamData sends buf.Bytes() on a channel, then Resets and refills the same buffer while StreamEvents still reads it. Matches the logged goroutines (17 created at terminal_reader.go:149, 15 at tty.go:79); no apogee code in either. The skip is removed: the parent now sets GORACE=log_path for the child, logs the race report from that file, and tolerates a non-zero exit only when every report has ultraviolet TerminalReader frames and no apogee frame in its access stacks (conptyOnlyUpstreamInputRace, with a table test). Product exposure filed as win-input-batch-overwrite. Not yet verified on the runner.
