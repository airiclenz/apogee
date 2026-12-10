---
title: The Escalation trust guard and the terminal tool may resolve workdir against different roots
status: done
type: bug
priority: 4
labels: [security]
plan: 2026-12-10 - 03 - git-trust-guard-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T19:04:45Z
reason: "Item 5 of plan 2026-12-10 - 03 - git-trust-guard-plan (archived 941a81d37): the guard reads the workdir the terminal tool resolves against its own root, tested with differing roots"
---

Unconfirmed: found by reading code in the 2026-12-10 architecture review (docs/reviews/architecture-review-2026-12-10.html, suspected defect 8), at c0b391cd1; not reproduced.

`escalationWorkdir` (internal/agent/escalationguard.go:121-130) restates `tools.resolveWorkdirInRoot` (internal/tools/exec_common.go:297) "exactly as the terminal tool will", but resolves against `a.cfg.WorkspaceDir` while the tool resolves against `t.root`. With an injected `cfg.Tools` registry the two can differ, and the guard would read a different repository than the one the command runs in. Low probability. Related: the guard passes a nil env, so an operator-set `GIT_DIR` is not seen by its read but is inherited by the escalated run (noted in the escalation plan's item 7).

## Acceptance

- The guard and the tool resolve the working directory from one source, with a test where the two roots differ
