---
title: cmd/apogee never seeds Config.SecretValues, so the marker-write guard checks nothing in the TUI, headless and daemon
status: done
type: bug
priority: 2
created: 2026-12-11T07:06:26Z
closed: 2026-12-11T08:53:04Z
reason: "cmd/apogee seeds a fresh Config.SecretValues feed before building its tools: wireSession (TUI, bound by the one Agent lateEngine.Bind builds) and firingConfig (headless, daemon and /schedule Firings, bound by run.Once's Agent). probeContextConfig composes from bindFiringConfig and stays unseeded, so its several Agents each make their own. TestE2EMarkerWriteOverASecretIsRefused (TUI) and TestFiringConfigSeedsAFreshSecretFeedForItsTools (Firing; distinct feeds per Firing, none for the probe) fail without the fix."
---

Deferred out of plan `2026-12-10 - 05 - output-redaction-and-repaint-plan` (item 2, notes-2).

cmd/apogee's composition root builds the TUI's, headless run's and daemon firing's tool registry from a Config that carries no `Config.SecretValues` feed: `registryWithMCP` (cmd/apogee/wire_tools.go:259) composes the tools through `tools.HostToolsOf` (cmd/apogee/wire_tools.go:266), called from cmd/apogee/wire_live.go:233 and cmd/apogee/wire_firing.go:691. `HostToolsOf` maps a nil feed to a nil `HostTools.SecretValues` (internal/tools/registry.go:222, `secretValuesFeed` at internal/tools/registry.go:453), so the four file writers' `markerGuard` (internal/tools/registry.go:344; internal/tools/redact.go:76) checks nothing in those Drivers. `buildAgent` puts a fresh feed on its own Config (internal/agent/construct.go:115) only after the host's tools were already built from the host's copy.

So in the shipped Drivers, `write_file`, `edit_existing_file`, `single_find_and_replace` and `multi_find_and_replace` do not refuse a write of `[redacted]` over a secret the file holds, although SECURITY.md and docs/manual/reactions.md say they do. Tool-result redaction itself is unaffected: dispatch reads the Agent's live set directly.

Constraint on the fix: seeding one feed in a Config that several Agents are built from (for example the probe agent) would leave it bound to whichever Agent was built last.

## Acceptance

- cmd/apogee seeds a Config.SecretValues feed before it builds the tools for the TUI, headless and daemon, bound to the Agent that runs those tools
- A Driver-level test shows write_file refusing `[redacted]` over a configured secret in a file, through the registry cmd/apogee builds
- No feed is shared between two Agents (e.g. the probe agent) so that one binds over the other
