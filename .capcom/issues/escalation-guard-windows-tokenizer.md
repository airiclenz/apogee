---
title: On Windows the Escalation trust guard reads a cmd line with the POSIX tokenizer
status: open
type: bug
priority: 3
labels: [security, windows]
plan: 2026-12-10 - 03 - git-trust-guard-plan
created: 2026-12-10T14:44:07Z
---

Unconfirmed: found by reading code in the 2026-12-10 architecture review (docs/reviews/architecture-review-2026-12-10.html, suspected defect 7), at c0b391cd1; not reproduced.

On Windows the Low-token backend fences writes (internal/platform/confiner_windows.go:195, `FSWrite: true`), so Escalation is offered there. The trust guard reads every command line with the POSIX tokenizer (internal/agent/escalationguard.go:65-82), so a `cmd /c` line such as `g^it push` is not seen as a git network verb. Bounded: Allow rules never match a non-POSIX line (internal/security/allowmatch.go:197), so a person approves each such call, and a session "yes" covers only that exact call.

## Acceptance

- The guard reads a Windows command line by its shell class, or refuses to judge one it cannot read; a test covers a caret-escaped git network verb
