---
title: git 2.56 lists program config keys the guard does not classify
status: done
type: bug
priority: 1
created: 2026-11-30T15:44:52Z
closed: 2026-11-30T21:33:04Z
reason: hook.<friendly-name>.command added to the probe Source (git 2.54+ config hooks bypass core.hooksPath); alias.*.command and clone.rejectshallow Exempt; trailer keys kept in Supplement for older gits; git 2.56.1 sample test; ADR 0049 amend-1130, ADR 0108 amended
---

CI run 46445738998 (commit 7cedd0255, 2026-11-30) fails `fmt / build / test` and `lint / test (newest stable Go)` on one test: `internal/gitconfigkeys` TestTablesClassifyGitProgramKeyFamily (keys_test.go:266). The ubuntu runner's git is now 2.56.1, and its `git help --config` lists three program-family keys that none of `Source`, `WriteViewSuffix` and `Exempt` classify:

- `alias.*.command`
- `hook.<friendly-name>.command` (config-defined hooks: a config key that names a program git runs)
- `clone.rejectshallow`

The same run also logs that `Supplement`'s `trailer.<key>.cmd` and `trailer.<key>.command` are now listed by git and can move to the listed family (keys_test.go:288, a log, not a failure).

The dev box runs git 2.47.3, so `make check` here does not see it.

## Why

Main CI is red on Linux until they are classified, and hook.<friendly-name>.command may be a way for a repo-local config to name a program apogee's own git runs.

## Acceptance

- Each of the three keys is classified in Source, WriteViewSuffix or Exempt (with a reason), judged against what apogee's own git can reach
- TestTablesClassifyGitProgramKeyFamily passes against git 2.56.1 and still against 2.47
