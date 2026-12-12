---
title: git tools are offered and called in a workspace that is not a git repository
status: done
type: task
priority: 3
created: 2026-12-11T05:15:52Z
closed: 2026-12-12T15:24:47Z
reason: "Resolved by item 10 of the bench-efficiency plan (docs/plans/archived/2026-12-12 - 00 - bench-efficiency-plan.md, archived at 98f86f2fa): with git-tools-need-repo on, a session whose workspace is not a git repository is offered no git tools (decided once per session); the key ships off, and its bench measurement is tracked in efficiency-keys-bench-arm."
---

The first benchmark run's workspaces are not git repositories (the parent issue describes the setup). apogee called `git_status` 5 times there, and
ran `git` through `terminal` twice; each answered `fatal: not a git repository` and cost a
turn. A small effect: most real workspaces are repositories, so this mainly shows up in benchmark workspaces
and scratch directories.

Options: leave the git tool family out of the tool list when the workspace is not inside a
repository; or note in the prompt that the workspace is not a repository.

## Run 2 evidence (2026-12-12)

Confirmed on the second benchmark run (the parent issue describes the setup), whose workspaces are
also not git repositories: 9 errors in 8 runs. There were 4 `git_status` calls, 1 `git_log` call,
and 4 `git` commands through `terminal`, each answered with `fatal: not a git repository`; 5 of
them cost a whole turn. One appeared at the end of the 49,940-token reply described in
`reasoning-only-retry-replans`. Code: `internal/tools/git.go` around line 757, and the tool menu.

Opened on 2026-12-12: confirmed in two runs. A small effect, since most real workspaces are
repositories.
