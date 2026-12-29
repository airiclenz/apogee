---
title: A write that replaces a file's earlier text does not tell the model so
status: open
type: bug
priority: 2
created: 2026-12-29T10:46:35Z
---

A model that means to add text to a file sometimes sends only the new text to a tool that replaces the whole
file. The earlier text is lost, and nothing in the tool's answer tells the model so.

## What happens

- `write_file` answers `wrote 753 bytes to NOTES.md` (`internal/tools/write_file.go`), in the same words whether the file
  was new or was overwritten.
- `edit_existing_file` answers `updated NOTES.md` (`internal/tools/file_edit.go`), in the same words whether it applied a patch
  or replaced everything. Its description does say that it takes "full replacement content" or a patch.
- Both know which text was removed: it is in the result's `edit_regions` summary, which the TUI's diff is drawn from. The text
  that goes back to the model does not mention it.

## Evidence

Six `apogee headless` runs on 2026-12-29 (unreleased code at `3532a5549`, after v0.42.1, `Qwen4-35B-A3B-Splash`, `--mode auto`). The task was to read five
files one after another and append a two-sentence summary of each to `NOTES.md`.

- In 2 of the 6 runs `NOTES.md` held only the fifth summary at the end. Every write had replaced the one before.
- One run did it with `edit_existing_file` (session `20261229T104031Z-9d644be1`), the other with `write_file`
  (session `20261229T103357Z-3e108fe1`).
- Both runs ended by reporting five summaries. Neither noticed the loss.
- `stable-system-message` is not the cause: one run had it on, the other had it off.

This is one task on one model, so the rate says little about other work.

## Direction (not decided)

The answer could state what was replaced, for example how many earlier lines are gone, when a write removes most of a file's
text. This changes what the model reads, so it falls under the rule that nothing apogee puts in front of a model may make it
perform worse than the bare loop. It needs measuring, and it must not add noise to an intended full rewrite.

## Acceptance

- When write_file or edit_existing_file replaces existing content that the new content does not keep, the text returned to the model says so; a new file and an applied patch read as they do today.
- A test drives both tools through an append attempt that sends only the new text, and checks the returned text.
- The wording is measured, or the reason it needs no measurement is recorded in a decision record.
