---
title: The user is asked to approve a terminal call whose workdir the tool then refuses
status: done
type: bug
priority: 2
plan: 2026-12-12 - 00 - workdir-follows-fence-plan.md
created: 2026-12-11T21:40:06Z
closed: 2026-12-12T08:53:03Z
reason: "Resolved by plan 2026-12-12 - 00 - workdir-follows-fence-plan (item 4; archived at 0db0b0df4): a confined exec call's out-of-root workdir is refused in prepareCall before the Approval gate, with no prompt; an approved (unconfined) call now runs there."
---

A `terminal` call whose `workdir` resolves outside the workspace root is shown to the user for approval first, and only then refused by the tool with `security: path resolves outside the workspace root`. The user's "allow" changes nothing.

Seen in a real session (Auto, after `/confine off`): the model called `terminal` with `workdir` set to a sibling repository. The Approval pane asked ("subprocess execution"), the user allowed it, and the result was the `ErrPathEscape` refusal from `resolveWorkdirInRoot` (internal/tools/exec_common.go).

## Why

An approval that cannot change the outcome wastes the user's attention and makes them think a permission problem was solved when it was not. The workdir check is static and cheap, so it can run before the gate.

## Acceptance

- A `terminal` (or other exec tool) call whose `workdir` the tool will refuse is refused before the Approval gate, with no prompt shown.
- A test drives such a call in ask-before and asserts that no approval is requested and that the model gets the refusal.
