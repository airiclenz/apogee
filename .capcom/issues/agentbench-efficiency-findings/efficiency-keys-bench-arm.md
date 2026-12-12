---
title: "apogee-sim bench arm: retry-carries-reasoning, stable-system-message and git-tools-need-repo vs Bypass (could flip the defaults on)"
status: open
type: task
priority: 1
created: 2026-12-12T14:59:17Z
---

Three config keys from the bench-efficiency plan change what the model is sent, so under the hard
invariant each ships off (`docs/manual/configuration.md`, "The ship-off keys"; the precedent is
ADR 0077's `context-fill-notice`). Bypass forces each one off. An apogee-sim bench arm that measures
each key against Bypass is what could turn one on by default. This is apogee-sim work, not apogee.

The keys:

- `retry-carries-reasoning`: a reasoning-only retry (the cap retry and empty-response recovery)
  carries the last part of the reasoning it threw away and tells the model to act on it now.
  Filed by `reasoning-only-retry-replans`.
- `stable-system-message`: the task list and InjectContext's tool-tail fold ride on the tail of the
  conversation, so the system message stays byte-identical for the session. Filed by
  `system-message-cache-break`.
- `git-tools-need-repo`: the git tools are left off the menu when the session-start repo probe says
  the workspace is not a git repository. Filed by `git-tools-without-repo`.

The benchmark is the one the parent issue describes (same server, model, tasks and repetitions).
Each key runs on its own, against a Bypass run of the same build, so a gain or a loss can be
pinned on one key. A key that shows no loss against Bypass and a gain is proposed to the owner for
a default-on flip; the flip itself is apogee work, decided on that evidence.

## Acceptance

- Each of the three keys has run on the benchmark the parent issue describes, on its own, against a Bypass run of the same build, and the result is recorded.
- `retry-carries-reasoning` (from `reasoning-only-retry-replans`): `workflow-dsl-engine` no longer hits the 45-minute limit through repeated replanning, and acceptance on the other tasks does not drop against Bypass.
- `stable-system-message` (from `system-message-cache-break`): on a server with prefix caching, the request after a `task_list` call reuses the cached prefix up to the previous request's end, and acceptance does not drop against Bypass.
- `git-tools-need-repo` (from `git-tools-without-repo`): no git tool call in a non-repository workspace fails with `not a git repository`, and acceptance does not drop against Bypass.
- Each key is either proposed for a default-on flip with its evidence or recorded as staying off, with the reason.
