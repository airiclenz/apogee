---
title: Commands that could apply at once wait for the Turn to end
status: open
type: bug
priority: 3
labels: [tui]
aliases: [confine-switch-queued]
created: 2026-12-11T10:36:56Z
---

Six command forms typed while the model works are queued (a `queued command: /…` row) and take effect only when the Turn ends, though nothing a running Step depends on needs them to wait. The gate is `commandSpec.whileRunning` plus `parsedInput.safeWhileRunning` (internal/tui/command.go); the stated reason for most is "like every other verb that writes config", which has no structural basis: config is already written mid-run by `/sub-agents-server` (`RecordChoice`), the pin and fold gestures and the config watcher, and every landed write refreshes the watcher's baseline (ADR 0041 D8).

| Command form | Why it can apply now |
|---|---|
| `/confine off\|on` (and `--save`) | `Agent.SetConfineToWorkspace` (internal/agent/agent.go) is goroutine-safe under `confineMu` and lands on the next tool call, exactly like `SetMode` (`shift+tab` already switches mode mid-run). A sub-agent in flight keeps its spawn value. |
| `/panel on\|off\|auto`, `pin\|unpin\|hide <section>`, `width <n>\|reset` | A UI field plus one `ui.*` write through `persistUIPref` (uiprefapply.go), the path a pin-glyph click or task-card fold already takes mid-run. |
| `/color-scheme <name>` and its export | `Settings.Write` + `applyColorScheme` touch only the palette (and return `tea.ClearScreen`); export writes one file. No engine call. |
| `/skills export <id>` | Writes a folder through `skills.ExportShipped`; the catalog swaps behind an atomic pointer. |
| `/rename <text>` | `applyTitle` → `scheduleWrite(writeRename)`, the session-record write queue that already orders mid-run saves. |
| `/rename` (bare, model-named) | `maybeAutoTitle` already fires the same naming call in parallel with the first Turn. On a one-slot local server it waits behind the stream, and its `naming` busy phrase must not fight the run's indicator. |

Points the fix must settle:
- A tool call already running when `/confine` lands finishes under the confinement it started with; the notice says so.
- The footer's confinement word, the side panel and the Settings pane show the new value on the next frame.
- The menu's `— runs at idle` tag and the command table in `docs/manual/commands.md` (the ✅/⧖ column) follow the new policy.

Decision records to amend (dated amendment Notes): ADR 0027 decision 6 (the while-running policy), ADR 0065 (pins `/skills export` idle-only). `/color-scheme` and `/panel` have no ADR pin, only comments in command.go, colorscheme.go and sidepanel.go.

Out of scope, filed apart: `/bg` (`bg-launch-waits-idle`, needs a locked cfg copy) and `/settings` (`settings-pane-idle-only`, needs pane layout work). Must keep waiting, because they change the history, the session or the server a running Step holds: `/undo`, `/redo`, `/clear`, `/new`, `/fork`, `/sessions`, `/compact`, `/continue`, `/model`, `/server`, `/unload-model`, `/stop-server`.

## Why

A queued setting does nothing for the Turn the user wanted it for. `/confine off` is usually the answer to a call the sandbox just blocked (`sandbox-git-auth-hangs`): queued, the model keeps retrying under the old fence until the Turn ends. `shift+tab` and `/effort` already apply mid-run, so the rest waiting is inconsistent.

## Acceptance

- Each form in the table, typed while the model works, takes effect at once (`/confine` at the next tool call), runs without a `queued command` row, and the menu shows no `— runs at idle` tag for it.
- A driven test per form shows the mid-Turn effect; for `/confine`, the next tool call runs under the new setting.
- ADR 0027 D6 and ADR 0065 carry dated amendments; `docs/manual/commands.md`, the `safeWhileRunning` comment and the command table agree with the shipped behaviour.

## Log

- 2026-12-11 Airic Lenz: The idle-only /confine off|on form is recorded in ADR 0027 decision 6 (the while-running policy reads the parsed /confine action). The fix amends that decision with a dated adr-0027-amend-MMDD Note.
