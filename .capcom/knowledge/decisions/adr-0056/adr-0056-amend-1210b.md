---
title: "ADR 0056 amendment of 2026-12-10 (b): a confinement handle without a git config reader reads nothing"
---

One parenthesis of `adr-0056-amend-1203` changes: "`domain.Confinement.ReadGitConfig`; nil is `subprocess`'s own `os/exec` reader" is superseded. A nil `ReadGitConfig` now means **no read**: the prepare hook runs no host-side git config read for that handle and appends no Git Credential Manager override (the empty askpass entries of `adr-0056-amend-1210` are still appended). `internal/subprocess` starts no git of its own and no longer imports `internal/security` to resolve one.

Every production handle is built in one place, the Agent's `confinement` constructor (`internal/agent/dispatch.go`), which binds `ReadGitConfig` to its `gitexec` Host's `ChildConfigReader`: git resolved with that Host's `Look` and fenced against the box as `Host.Resolve` fences it, run through `os/exec` with the child's own environment, so the system scope is still read. What a production confined child gets is unchanged.

Why: two readers did the same read (issue `git-config-reader-duplicated`), and a test that built a handle without a reader had its spawn environment silently depend on the credential helpers configured on the machine running it (issue `confined-test-host-gitconfig`). A test that wants the host's helpers read now binds `gitexec.OS().ChildConfigReader(box)` explicitly.

(2026-12-10, plan `2026-12-10 - 03 - git-trust-guard-plan`, item 4)
