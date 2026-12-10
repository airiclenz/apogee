---
title: E2E goldens race the first heartbeat's unknown-window line
status: done
type: task
priority: 3
labels: [flaky, windows]
plan: 2026-12-10 - 02 - server-state-verdict-plan
created: 2026-12-10T13:02:23Z
closed: 2026-12-10T16:57:07Z
reason: awaitWindowNote helper called by every golden test showing the unknown-window line — item 8 by 2026-12-10 - 02 - server-state-verdict-plan (archived at 783079308)
---

The TUI prints the "context window unknown" line when the first heartbeat lands (internal/tui/heartbeat.go, applyRebind). That beat runs on its own clock. An e2e test that waits only for the idle prompt (waitIdle) and then submits can see the line land before the prompt or after the whole turn, so a golden that shows it above the prompt fails on a slow box.

Seen 2026-12-10 in CI run 48547888225 (windows tests, cmd/apogee): TestE2EWorkflowStages golden workflow-stages had the line after "Every stage ran." instead of above /stages. That test now waits for the line before it submits (fixed in the same commit that filed this issue).

The other goldens under cmd/apogee/testdata/frames/ that show the line above the first prompt have the same exposure: popup-approval, popup-dropdown, popup-picker, popup-sessions, t04-step-cap-block, t15-cancelled-delegation, t19-tools-umbrella-folded.

## Why

A timing flake turns CI red, and red CI blocks a release (release-apogee). The slow-box rule says a test waits on the condition it needs, not on luck.

## Acceptance

- Every e2e test whose golden shows the unknown-window line waits for that line (or for the first beat) before its first submit, through one shared helper.
- make test passes; the windows tests CI job is green.
