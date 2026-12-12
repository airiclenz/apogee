---
title: A hand edit flipping only builtin-allow-rules also journals an allow line
status: open
type: bug
priority: 3
created: 2026-12-12T18:53:00Z
---

Since the `/settings` `allow` row's offered summary counts the built-in rules (`offeredAllowRules`, internal/config/registry.go:2350-2355, fills `BuiltIn` from `LiveBuiltInAllowRules`), a hand edit to a config file that flips only `builtin-allow-rules` also moves the `allow` row's value. The watched re-read then lists `allow` in its applied list, and `followReloadedAllowRules` (cmd/apogee/projectrules.go:351-359, keyed on `settingKeyAllow`) re-installs the same rule set. Nothing goes wrong — the set installed is the one already in force — but the journal shows an `allow` line beside the key's own `builtin-allow-rules` line, naming a change the user did not make.

Found during plan `2026-12-12 - 01 - builtin-git-fetch-and-network-wording-plan.md`, item 5 (commit 8821b3f7c).

## Why

The re-read journal should name only the keys the edit changed; an extra `allow` line suggests the user's Allow rules moved when they did not.

## Acceptance

- A hand edit that flips only `builtin-allow-rules` journals that key alone, with no `allow` line, and the installed rule set still follows the switch
- A test in cmd/apogee pins the re-read's applied list for that edit
