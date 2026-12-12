---
title: terminal's workdir stays fenced to the workspace with confinement off, and its refusal names no remedy
status: done
type: bug
priority: 2
deps: [escalated-git-sibling-repo]
plan: 2026-12-12 - 00 - workdir-follows-fence-plan.md
created: 2026-12-11T21:40:06Z
closed: 2026-12-12T08:53:03Z
reason: "Resolved by plan 2026-12-12 - 00 - workdir-follows-fence-plan (items 1, 2, 4; archived at 0db0b0df4): ADR 0114 makes workdir follow the call's fence; unconfined calls may leave the workspace, confined refusals name a working route, and the shared schema description states the rule."
---

The `terminal` tool's `workdir` must resolve inside the workspace root (`resolveWorkdirInRoot` → `security.ResolveInRoot`), even when nothing else is fenced: after `/confine off`, or on an approved call in ask-before. But a `cd` inside the command reaches any directory. So `workdir` limits the model only in a way a `cd` gets around.

The refusal `security: path resolves outside the workspace root` also names no way forward. In a real session, after `/confine off`, the model retried with `workdir` set to a sibling repo three times and gave up. It never tried `cd`, partly because the Escalation trust guard had just told it to use `workdir` instead of `cd` (see `escalated-git-sibling-repo`).

## Why

The rule creates friction without adding safety. With confinement off, the model reads the refusal as "this directory is forbidden" and stops, when the user had just removed the fence to let it work there.

## Acceptance

- Decide (ADR or amendment) whether `workdir` outside the root is allowed when the call is not fenced (`/confine off`, `confine-to-workspace: false`, an approved ask-before call), and implement that decision.
- If `workdir` stays fenced, the refusal says why and names what works (for example, a `cd` in the command when the call is not confined).
- The `workdir` description in the terminal schema states the rule.
