---
title: On Windows a second batch of console input can overwrite the first before it is read
status: open
type: bug
priority: 3
created: 2026-12-01T19:56:00Z
---

ultraviolet's Windows input reader (`terminal_reader_windows.go`, `TerminalReader.streamData`) sends `buf.Bytes()` to its consumer over a channel, then calls `buf.Reset()` and writes the next batch of console input into the same backing array. The consumer (`TerminalReader.StreamEvents`) may still be copying the first batch, so input that arrives in two batches back to back can be garbled or lost. Upstream: charmbracelet/ultraviolet#241 (open on 2026-12-01, with fix PR #242); apogee pins `github.com/charmbracelet/ultraviolet v0.0.0-20260803092147-8b693049ce2a` through `charm.land/bubbletea/v2 v2.0.8`, and upstream `main` still has the reuse.

The race detector reports it in the ConPTY test's child on GitHub's Windows runner; `TestConPTYPaintsTheIntendedFrame` (`internal/tui/conpty_windows_test.go`) tolerates exactly that report (`conptyOnlyUpstreamInputRace`). No user-visible symptom has been observed in apogee itself.

## Why

Fast input on Windows — a paste, key repeat, a terminal answering several queries at once — is where two batches arrive together, so apogee can read keys the user did not type. The fix is upstream's; apogee picks it up by bumping the dependency.

## Acceptance

- ultraviolet is bumped to a version that no longer reuses the sent buffer
- `conptyOnlyUpstreamInputRace` and its tolerance are removed from `internal/tui/conpty_windows_test.go`, and the ConPTY child's non-zero exit fails the test again

## Log

- 2026-12-02 Airic Lenz: 2026-12-02: upstream charmbracelet/ultraviolet#241 and fix PR #242 still open, unmerged; ultraviolet main head 8ed499892fb4 (2026-11-25) still reuses the buffer. Nothing to bump to yet.
