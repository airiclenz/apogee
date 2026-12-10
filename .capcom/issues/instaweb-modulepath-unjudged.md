---
title: instaweb.modulepath is exempt though an Apache instaweb loads modules from it
status: open
type: bug
priority: 3
plan: 2026-12-10 - 03 - git-trust-guard-plan
created: 2026-11-30T08:33:55Z
---

Deferred from plan docs/plans/2026-11-29 - 01 - guard-families-windows-ci-nolint-plan.md (item 5). `instaweb.modulepath` sits in the `Exempt` table (internal/gitconfigkeys/keys.go:259) as "a module directory … the program is instaweb.httpd", but an Apache `git instaweb` loads its modules from that directory, so a planted `instaweb.modulepath` in the repository's own config plus a planted `.so` runs on the operator's next `git instaweb`. It is a candidate for `WriteViewSuffix` (judged like the other porcelain program keys) if the owner wants it judged.

## Acceptance

- The owner has decided whether instaweb.modulepath is judged; if so, it moves from Exempt to the write-view keys and a terminal git config that sets it is refused like instaweb.httpd
