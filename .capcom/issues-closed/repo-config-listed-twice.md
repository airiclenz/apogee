---
title: "The repository's own git config is listed by two readers with different failure rules (architecture review 2026-12-10 #10)"
status: done
type: task
priority: 4
labels: [architecture]
plan: 2026-12-10 - 03 - git-trust-guard-plan
created: 2026-12-10T14:44:07Z
closed: 2026-12-10T19:04:44Z
reason: "Pursued: item 1 of plan 2026-12-10 - 03 - git-trust-guard-plan (archived 941a81d37) lists the repository's own config in one function with one scope list"
---

Found by docs/reviews/architecture-review-2026-12-10.html (card 10, speculative), read at c0b391cd1, not built or run.

`repoLocalCommandConfig` (internal/gitexec/gitexec.go:1086-1123) and `RepoLocalConfig` (:1239-1280, added in 8a671c886 for the Escalation trust guard) both run `git config --<scope> --includes --show-origin --list -z` and parse it with `parseConfigListing`, with the scope list spelled twice (`FilterConfigScopes` :710, `repoLocalScopes` :1217) and different failure rules: the probe passes on any non-zero exit; the trust read fails on a failed `--local` listing, on a failed `--worktree` listing only when its file exists, and alone drops worktree duplicates. A future fix to listing behaviour lands in one copy.

The review proposes one listing that returns entries with their origin or a fail-closed error, which the probe filters. Whether the probe should also fail closed is an owner call. Keeps adr-0012-amend-1118 and ADR 0113 D8.

## Acceptance

- Decided: pursued as a plan or closed as not worth it.
