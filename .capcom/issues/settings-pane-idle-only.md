---
title: /settings opens only at idle, though its keys already apply or refuse mid-run
status: open
type: task
priority: 4
labels: [tui]
created: 2026-12-11T10:41:54Z
---

`/settings` typed while the model works is queued until the Turn ends. The apply seams would already cope mid-Step: `foldConfigChanged` applies external saves during a run, and each key either applies or refuses on its row (ADR 0041; `Rebind` refuses mid-Exchange). What blocks it is the pane itself: it is full-height, hides the transcript and any approval prompt, and takes keys only at `stateIdle` (`settingsOwnsInput`). ADR 0037 Consequences and docs/manual/commands.md (~line 843) pin it idle-only; the `$EDITOR` jump stays idle-only on purpose (ADR 0037 binding C, `settingsEditBusyNote`).

Needs design before a plan: how an approval prompt or a finished Turn surfaces while the pane is open, and which rows refuse mid-run. Companion of `safe-commands-queued`.

## Why

Changing a setting while the model works is often the reason to open the pane; queuing it means the change misses the Turn it was meant for.

## Acceptance

- Decided: /settings opens mid-run (with the design for approvals and refusing rows, and an ADR 0037 amendment) or stays idle-only with the reason recorded
