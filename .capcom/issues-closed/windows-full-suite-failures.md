---
title: 161 tests fail on the first full Windows CI run
status: done
type: bug
priority: 2
plan: 2026-11-30 - 00 - windows-full-suite-failures-plan
created: 2026-11-30T15:44:53Z
closed: 2026-12-01T20:36:59Z
reason: "CI run 46736130696 (fbe5666b6): the windows tests job is green on the full raced suite."
---

The first CI run with every package on the Windows runner (run 46445738998, job `windows tests`, commit 7cedd0255, 2026-11-30; plan item 13 of `2026-11-29 - 01 - guard-families-windows-ci-nolint-plan.md`) failed 161 top-level tests in 14 packages (job took 39.5 min):

| package | failing tests | first few |
|---|---|---|
| internal/tui | 50 | TestModelApprovalRuleFieldSavesEachRuleOfTheLine, TestFoldActivityClockRunsPerPhrase, TestWatch* (many), TestFooter* |
| internal/agent | 47 | TestValidateSeed_RefusesAnUnresolvableWorkspaceAsConstructionDoes, TestShellQuote, TestBindPlanInputs |
| cmd/apogee | 24 | TestE2EAutoDegradationJourneyOnAnIncapableHost, TestDaemonFire*, TestE2EAnnounced*Root* |
| internal/tools | 13 | TestPythonExec_ConfinementUnavailablePropagates, TestReadScopeLocate, TestGrep_Execute_PathsUnionEachThroughItsOwnFence, TestWriteTargetNotFound, TestViewDiff_HeaderNamesThePathAsPassed |
| internal/config | 11 | TestKeyResolver* |
| internal/mcp | 5 | TestConnect_* (repo stdio server pinning) |
| internal/workflow | 3 | TestFormatFailedMerge, TestFormatPast40ListsOnlyTheNonOKItems |
| internal/security | 2 | TestResolveProjectProgram, TestSafeOpen_HandleSurvivesRename |
| cmd/stubllm, internal/daemon, internal/serverstats, internal/snapshot, internal/subprocess | 1 each | |
| internal/gitconfigkeys | 1 | same git-version drift as on Linux (git-256-program-keys) |

Many look like path-separator spelling (`\` vs `/` in expected strings), POSIX-shell execs and confinement expectations; some may be real Windows defects (the Oct 12 review found most Windows "flakes" were real bugs). Each failure is to be triaged as a product bug (fix) or a Linux-shaped test (skip with a `windows: …` reason). Full log: `gh run view 46445738998 --log-failed`.

## Why

The Windows CI job stays red until they are triaged, so it catches no new Windows defect.

## Acceptance

- Each failing test is fixed or skips with a windows: reason naming why
- The windows tests CI job is green

## Log

- 2026-11-30 Airic Lenz: Run 46486972199 (0490dd57f): same 14 packages fail plus the repo root, where TestBenchReadinessRunsAWorkflow/fan_out failed its TempDir cleanup ("being used by another process") — passed on run 46445738998, so a Windows flake, not new code.
- 2026-12-01 Airic Lenz: Plan executed and archived (closeout 996af9a58, CI fixes 0ac437b71). CI run 46723335594: every job green except windows tests, which fails only the ConPTY step (TestConPTYPaintsTheIntendedFrame; child race, see conpty-child-exit-runner). Close once that step is green.
