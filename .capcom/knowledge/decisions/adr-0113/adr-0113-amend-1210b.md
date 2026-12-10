---
title: "ADR 0113 amendment of 2026-12-10 (b): the trust guard reads the repository an inherited GIT_DIR names"
refs: [internal/security/gitverbs.go, internal/agent/escalationguard.go]
---

Decision 8 says the guard "reads the repository at the call's `workdir` only". That is incomplete: an escalated `terminal` run inherits apogee's environment, and a `GIT_DIR`, `GIT_WORK_TREE` or `GIT_COMMON_DIR` there points its git at another repository than the `workdir` reaches. **The guard reads the repository git will really use: the `workdir` the `terminal` tool resolves (against the tool's own root), together with the `GIT_DIR`, `GIT_WORK_TREE` and `GIT_COMMON_DIR` entries the call inherits** (`security.GitRepositoryEnv`; the name compared case-insensitively, as Windows reads it).

- What the guard does not follow is a move the line itself makes — a `cd`, `git -C`, `--git-dir`, `--work-tree` or a `GIT_DIR=` assignment in the command text. Such a line is still refused with a note to set `workdir` instead (`security.RunsGitElsewhere`), as decision 8 says.
- Everything else in decision 8 stands: the transport-trust keys, the refusal with each key and scope named, and the fail-closed refusal of a read that fails or outlasts its backstop.

(2026-12-10, plan `2026-12-10 - 03 - git-trust-guard-plan` items 5 and 6; issues `escalation-guard-workdir-root`, `escalation-guard-inherited-gitdir`)
