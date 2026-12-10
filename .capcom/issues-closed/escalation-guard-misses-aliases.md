---
title: The Escalation trust guard does not see a git alias that runs a network verb
status: done
type: bug
priority: 3
labels: [security]
plan: 2026-12-10 - 03 - git-trust-guard-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T19:04:45Z
reason: "Owner decided to resolve: item 7 of plan 2026-12-10 - 03 - git-trust-guard-plan (archived 941a81d37) runs the guard on every escalated git line (alias row tested); adr-0113-amend-1210"
---

Unconfirmed: found by reading code in the 2026-12-10 architecture review (docs/reviews/architecture-review-2026-12-10.html, suspected defect 6), at c0b391cd1; not reproduced.

The trust guard (internal/agent/escalationguard.go) refuses an escalated git call over repo-local transport-trust settings only when `RunsGitNetworkVerb` sees a network verb. A repo-local `alias.<x> = push` makes `git <x>` a network verb the check cannot see, and the alias can sit in the same `.git/config` as an `http.proxy`; a confined model can write both, since `.git/config` is inside the workspace. ADR 0113 D8's last sentence ("a script that runs git inside is what the user approved") may already cover this.

## Acceptance

- Decided by the owner: the guard resolves repo-local aliases, or ADR 0113 D8 is read as covering this and this is closed with the reason
