---
title: The guard refuses a bare-key git config read as a write to .git/config
status: done
type: bug
priority: 2
plan: 2026-12-03 - 00 - git-config-read-and-confined-auth-plan.md
created: 2026-12-03T16:39:31Z
closed: 2026-12-03T20:27:05Z
reason: "Resolved by item 1 of plan 2026-12-03 - 00 - git-config-read-and-confined-auth-plan (archived at 6ef3ad5eb): bare-key and get/list git config reads pass the guard; repo-local command-key writes still refuse; rows in TestWriteTargetsOf and TestShellWriteViewJudgesWhatTheCommandWrites."
---

The dangerous-action guard refuses a plain read of a command-valued git config key as if it were a
write to `.git/config`.

Observed 2026-12-03 in session `20261203T161541Z-f7b2e83a`. This terminal line was refused:

    git worktree list; git stash list; git ls-files "docs/handoffs"; (git config credential.helper || true); …

with "refused by the dangerous-action guard: write or delete under a repository's git control
plane (.git/hooks, .git/config)".

Cause (from reading the code, not yet proven by a test): `gitConfigWritesCommandKey`
(`internal/security/shellwrites.go:1411`) counts a command-valued key with no value word after it as
a write. But `git config <key>` with no value is a read. Only the flag forms in `gitConfigReadForms`
(`--get`, `--get-all`, `--list`, …; line 1002) are treated as reads. The newer subcommand forms
(`git config get …`, `git config list`) are missing too. `gitTargets` then adds `.git/config` as a
write target, and `write-git-control-plane` refuses.

`docs/manual/configuration.md` (§ around line 3650) promises that "reads, `--global` writes and benign
values … pass". Sibling of the closed `guard-refuses-git-reads`.

## Why

A refused read costs the model a turn and teaches it that harmless inspection is dangerous. Checking
the credential helper is a normal step before a push.

## Acceptance

- `git config credential.helper`, `git config get credential.helper` and `git config list` pass the guard.
- `git config credential.helper /path/to/prog` (a repo-local write of a command-valued key) still refuses.
- A test in internal/security covers each read and write form above.
