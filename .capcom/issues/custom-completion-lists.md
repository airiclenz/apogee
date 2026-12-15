---
title: Custom autocomplete lists from outside tools, each with its own sigil
status: open
type: feature
priority: 3
created: 2026-12-15T08:07:47Z
---

**Owner's feature idea (2026-12-15).** Let outside tools extend the prompt box's autocomplete with their own lists, each opened by its own sigil, the way `/` opens commands and skills and `@` opens files (ADR 0027 §5, `internal/tui/autocomplete.go`). Example: a `#` list of the ready capcom issues; typing `#bench` filters to `efficiency-keys-bench-arm`, `context-fill-bench-arm`, …

## Wanted (owner's answers, 2026-12-15)

- **Source: a shell command in config.** A list names a command that prints its items (e.g. `capcom ready --json`, or a line-per-item text form). apogee runs it; the tool needs no apogee-specific code. No first-party connector: capcom is one config entry, not built in (ADR 0031).
- **Freshness: re-fetch on menu open.** Each time the sigil opens the menu, the command re-runs in the background and the last list shows meanwhile, the same edge-triggered pattern the skills catalogue uses on `/`. A closed capcom issue is gone the next time the menu opens. The command never runs inside `Update` (lesson of `at-file-walk-blocks`).
- **On accept: configurable per list.** Either insert just the token (`#efficiency-keys-bench-arm`), or also attach expanded text at send time (e.g. the output of `capcom show <id>`), like an `@file` attaches its file.
- **Where: global and Project config.** `~/.apogee` and the repo's Project config. A project-defined list runs a command, so it is live only after Adoption (ADR 0096).

## Open design points

- **Sigil rules.** A list may not claim `/` or `@`, nor another list's sigil; refuse the config with a clear message. Decide which characters are allowed, and that a sigil only opens the menu at the start of a token (`#` in a markdown heading or `$` in a shell snippet must not pop a menu mid-word).
- **Item schema.** At least id (what is inserted) and a label; maybe extra columns (capcom: priority, status) for the menu's fixed column schema (`autocomplete.go` cells).
- **Accent.** ADR 0027 §7 accents a token exactly when it resolves; a custom token should resolve against the last fetched list.
- **Slow box.** No tight deadline on the command (house rule *A slow machine makes apogee slower, never broken*); a slow or failing command shows the stale list or an inline "loading"/"failed" row, never blocks typing or the Turn.
- **Untrusted output.** Command output is data. Expanded text sent to the model is untrusted content like a file attachment. Decide whether the command runs confined.
- **Drivers.** The menu is TUI-only; decide whether the expansion step belongs in the engine so other Drivers (daemon, headless) can use the same lists (ADR 0031 north star).
- **Docs.** `docs/manual/` configuration page, and `layout.md`/`docs/layout/prompt-box-layout.md` for the menu.

## Acceptance

- A list defined in config with a sigil and a command appears in the prompt box's autocomplete when that sigil starts a token, filtered as the user types.
- The list is re-fetched each time its menu opens, without blocking input; an item the source no longer prints (e.g. a closed capcom issue) is not offered.
- Per list, accepting inserts only the token, or the token plus expanded text attached when the message is sent.
- Lists work from the global config and from an adopted Project config; an unadopted project's lists do not run.
- A sigil that collides with `/`, `@` or another list is refused with a message naming the clash.
- Documented in `docs/manual/`, with a capcom ready-issues example.
