---
title: On Windows the Escalation trust guard reads a cmd line with the POSIX tokenizer
status: done
type: bug
priority: 3
labels: [security, windows]
plan: 2026-12-10 - 04 - review-defects-sweep-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T21:58:17Z
reason: Item 7 of 2026-12-10 - 04 - review-defects-sweep-plan (archived at fd350de27) closed the gap left open (a move word hidden by variable expansion now gets the moves refusal); the cmd reading itself landed in plan 2026-12-10 - 03 item 8.
---

Unconfirmed: found by reading code in the 2026-12-10 architecture review (docs/reviews/architecture-review-2026-12-10.html, suspected defect 7), at c0b391cd1; not reproduced.

On Windows the Low-token backend fences writes (internal/platform/confiner_windows.go:195, `FSWrite: true`), so Escalation is offered there. The trust guard reads every command line with the POSIX tokenizer (internal/agent/escalationguard.go:65-82), so a `cmd /c` line such as `g^it push` is not seen as a git network verb. Bounded: Allow rules never match a non-POSIX line (internal/security/allowmatch.go:197), so a person approves each such call, and a session "yes" covers only that exact call.

## Acceptance

- The guard reads a Windows command line by its shell class, or refuses to judge one it cannot read; a test covers a caret-escaped git network verb

## Log

- 2026-12-10 Airic Lenz: Item 8 of plan 2026-12-10 - 03 - git-trust-guard-plan (archived 941a81d37) landed: on a non-POSIX terminal the guard ORs a cmd reading (security.CmdLineRunsGit) with the POSIX one; caret-escaped git push tested. Left open: the cmd reading misses a move word hidden by variable expansion (c%PATH:~0,0%d sub & git push), which gets the trust read instead of the moves refusal.
