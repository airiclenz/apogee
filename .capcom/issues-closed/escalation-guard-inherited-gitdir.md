---
title: The escalation trust guard does not see a GIT_DIR in apogee's own environment
status: done
type: bug
priority: 3
labels: [security]
plan: 2026-12-10 - 03 - git-trust-guard-plan
created: 2026-12-10T11:43:03Z
closed: 2026-12-10T19:04:45Z
reason: "Item 6 of plan 2026-12-10 - 03 - git-trust-guard-plan (archived 941a81d37): the guard's read carries the run's inherited GIT_DIR/GIT_WORK_TREE/GIT_COMMON_DIR, pinned in escalationguard_test.go; ADR 0113 amend-1210b (b143eedef)"
---

Deferred out of plan `2026-12-10 - 01 - confined-call-escalation-plan` (item 7, the escalation trust guard, ADR 0113 decision 8).

Before an escalated `terminal` call that runs a git network verb, the guard reads the repository's own config at the call's `workdir` (`readRepoLocalConfig`, internal/agent/escalationguard.go:142). It passes a nil env to `gitexec.Host.RepoLocalConfig` (internal/agent/escalationguard.go:147), so the read never sees a `GIT_DIR` (or `GIT_WORK_TREE`/`GIT_COMMON_DIR`) set in apogee's own process environment. The escalated run inherits that environment, so git then uses a different repository than the one the guard checked, and a repo-local transport-trust key there is not refused.

A `GIT_DIR=` written on the model's command line is already refused by `security.RunsGitElsewhere`; only the inherited one is missed.

## Why

ADR 0113 decision 8 says the guard reads the repository the escalated git call will use, because an unconfined git sends the user's login and a repo-local setting could send it to another host.

## Acceptance

- The guard reads the config of the repository an escalated git call would use when apogee's own environment sets GIT_DIR (or GIT_WORK_TREE/GIT_COMMON_DIR), or refuses the call with a note.
- A test in internal/agent/escalationguard_test.go pins that case.
