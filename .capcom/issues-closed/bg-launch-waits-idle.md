---
title: /bg waits for the Turn to end because a background launch reads the Agent's config unlocked
status: done
type: task
priority: 3
labels: [tui]
created: 2026-12-11T10:41:54Z
closed: 2026-12-11T20:33:59Z
reason: "Resolved by plan tail-paint-bg-launch-footer-tone-plan (items 2-4), archived at a78c3a7bc: the launch copies Agent state under bindMu.RLock (-race test TestBackground_ALaunchRacesTheRehomeCleanly), /bg and ctrl+r start at once mid-Turn, commands.md, workflows.md and ADR 0011/0027 amendments describe it."
---

`/bg` typed while the model works is queued until the Turn ends. It could start a background workflow at once, but not safely today: `StartRecipe` → `startBackground` → `backgroundHost()` (internal/agent/background.go) copies `cfg: a.cfg` with no lock, while a Server fallback rehome writes `cfg` mid-Turn on the worker goroutine (`bindMu` exists for exactly that). A mid-run launch would be a data race. `holdBgLaunch` and its rule that "no Exchange opens while the launch reads the Agent" also assume idle.

Fix shape: copy the config under `bindMu.RLock` (or hand the launch to the worker at its next Step boundary), restate `holdBgLaunch`'s rules for a launch beside a running Turn, then mark `/bg` safe while running. Companion of `safe-commands-queued`.

## Why

Starting a background workflow is independent of the foreground Turn; making the user wait for the Turn to end defeats the point of a background run.

## Acceptance

- /bg typed while the model works starts the workflow at once with no queued-command row
- The background launch reads the Agent config under a lock; a -race test launches /bg while a fallback rehome writes the config
- docs/manual/commands.md and the holdBgLaunch comment describe the mid-run launch
