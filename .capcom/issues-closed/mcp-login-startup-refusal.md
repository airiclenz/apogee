---
title: apogee mcp login and logout refuse on a config that names no startup server
status: done
type: bug
priority: 3
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-01T06:11:25Z
closed: 2026-12-10T21:58:16Z
reason: "Item 4 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27): apogee mcp login and logout hold the no-startup-server refusal like list, pinned by a table test over three configs."
---

Unconfirmed: found by reading code in the 2026-12-01 architecture review (docs/reviews/architecture-review-2026-12-01.html, card 9); not reproduced.

`apogee mcp list` resolves the config and holds the "no startup server" refusal (`config.StartupUndetermined`), so it lists MCP servers on a config with no `servers:` or no `server:` (cmd/apogee/mcp_cmd.go:180-186; pinned by mcp_cmd_test.go:586). `apogee mcp login <name>` and `apogee mcp logout <name>` go through `loadMCPConfig` (cmd/apogee/mcp_cmd.go:370), which returns that refusal as an error (callers at :276 and :360). So on the same config, login and logout should fail with the startup-server message, although neither needs a model server.

## Why

An MCP login needs no LLM server. A user who sets up MCP auth before choosing a server is told to fix something unrelated, and the three `apogee mcp` subcommands disagree about the same config.

## Acceptance

- A test runs `apogee mcp login` and `apogee mcp logout` against a config with MCP servers and no startup server and asserts neither prints the startup-server refusal
- If the refusal is intended for login, a decision is recorded and this is closed with the reason
