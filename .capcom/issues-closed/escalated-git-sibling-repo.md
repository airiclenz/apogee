---
title: An escalated git call cannot run in a repository outside the workspace, and the guard's remedy is refused too
status: done
type: bug
priority: 1
labels: [security]
plan: 2026-12-12 - 00 - workdir-follows-fence-plan.md
created: 2026-12-11T21:40:06Z
closed: 2026-12-12T08:53:03Z
reason: "Resolved by plan 2026-12-12 - 00 - workdir-follows-fence-plan (item 3; archived at 0db0b0df4): the escalation trust guard resolves an out-of-root workdir unfenced and reads that repository's config; a transport-trust key there is refused, the moves remedy now leads to a read."
---

In confined Auto, an escalated `terminal` call (`unconfined: true`) cannot run git in a repository outside the workspace, even when the user approves it. Every route is refused:

- `cd ../sibling && git commit …` → the Escalation trust guard refuses the move (`security.RunsGitElsewhere`) and says to "call terminal again with `workdir` set to that directory and no move inside the command".
- `workdir: ../sibling` → `escalationWorkdir` (internal/agent/escalationguard.go) resolves the workdir with `security.ResolveInRoot`, which fails with `ErrPathEscape`. The guard then refuses with "the git config of the repository at … could not be read (security: path resolves outside the workspace root)".

So the guard's own remedy leads to a second refusal. The failure is not that the config was unsafe: the guard never read it, because the out-of-root workdir is rejected before the read. This blocks local verbs too (`git add`, `git commit`), not only network verbs.

Seen in a real session: the user asked the agent to commit one issue file in a sibling repo it had just edited with approved escalated calls. `git pull`, `git commit` via `cd`, and `git commit` via `workdir` were all refused, and the model gave up, telling the user to run the command by hand.

## Why

ADR 0113 adds escalation so that one approved call can do what the box withholds. Working in a second, related repo next to the workspace is common (a library and its consumer). Today the user can approve the edits there but not the commit, and the refusal text sends the model in a circle.

This counts as a regression under [ADR 0101](.capcom/knowledge/decisions/adr-0101.md) decision 1: the guard tells the model to set `workdir` to a directory that the `terminal` tool then refuses. So it is fixed next and must not wait in the backlog.

## Acceptance

- An escalated `terminal` call with a `workdir` outside the workspace root either runs through the trust guard (its repo config is read and checked, like a call inside the root) or is refused once, with a message that names a route that works.
- No refusal message suggests a route that is itself refused.
- A test covers an escalated `git commit` with an out-of-root `workdir`: the guard reads that repository's config, and a repo-local transport-trust key there is still refused.
