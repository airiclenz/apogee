---
title: A --resume watch on a config with no servers may leave the settings pane live over the watch
status: done
type: bug
priority: 4
labels: [tui]
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-01T07:54:35Z
closed: 2026-12-10T21:58:17Z
reason: "Item 9 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27): the no-server settings pane is deferred until the start-up watch ends; a Model test pins it closed while watching, no write, and open on esc."
---

Unconfirmed: found by reading code during the 2026-12-01 watch-mode design session; not reproduced, and it is not verified that the binary can deliver both conditions together.

At start-up the watch is entered last, "after the asks, which stay open over the watch" (internal/tui/model.go:966-969). The pickers those asks open have their accept refused while watching (internal/tui/picker.go:1319). But a start with no servers configured opens the settings pane instead (`openPrebound`, internal/tui/prebound.go:117-120). That pane owns the keys whenever the view is idle and it is open (`settingsOwnsInput`, internal/tui/settings.go:754), and neither settings.go nor settingsapply.go tests for a watch. So its keys should reach `Settings.Write/Reset/SaveTo/Apply` and `Server.Switch` (internal/tui/settings.go:960) while the TUI is watching, although `/settings` typed during a watch is refused.

`Prebound` and `Watch` are set independently in cmd/apogee/wire_options.go (:113, :293).

## Why

Watch mode is read-only: every other route into the settings pane is refused while watching.

## Acceptance

- A test starts the TUI with a prebound no-servers start and a `--resume` watch together and pins the decided behaviour (the pane is not opened over the watch, or its writes are refused)
- If the binary cannot produce that combination, a test or a comment at the wiring says so and this is closed with the reason
