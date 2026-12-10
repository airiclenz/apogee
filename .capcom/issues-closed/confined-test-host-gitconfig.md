---
title: Confined-spawn tests read the host's real git config when no reader is stubbed
status: done
type: bug
priority: 3
labels: [tests]
plan: 2026-12-10 - 03 - git-trust-guard-plan
created: 2026-12-03T20:07:11Z
closed: 2026-12-10T19:04:44Z
reason: "Item 4 of plan 2026-12-10 - 03 - git-trust-guard-plan (archived 941a81d37): a handle with no reader reads no git config; hostGitConfigReader removed; test pins identical cmd.Env with and without Git Credential Manager"
---

Item 3 of plan `2026-12-03 - 00 - git-config-read-and-confined-auth-plan` (f20585422) added a host git config read to every confined spawn: `credentialManagerOverride` falls back to `hostGitConfigReader` when `domain.Confinement.ReadGitConfig` is nil (`internal/subprocess/credentialoverride.go:30-33`). Tests that build a confined handle without a stub reader therefore run the host's real `git config --get-regexp ^credential\..*helper$` — e.g. `TestConfinementHandoff`'s "live handle confines then seeds" subtest (`internal/subprocess/subprocess_test.go:116`) and `TestRunSubprocessConfinedRunSeedsTheScratchEnv` (`internal/subprocess/subprocess_test.go:607`). Their current assertions hold either way, but on a machine whose git config names Git Credential Manager the override entries land in `cmd.Env`, so an exact-env assertion on such a spawn turns host-dependent.

## Why

A test's result must not depend on the developer's or CI runner's own git configuration.

## Acceptance

- Confined-spawn tests without a deliberate host read stub the reader (or the default is made hermetic in tests), so no test's environment depends on the host's credential helpers
- A test proves a confined spawn's cmd.Env is identical with and without Git Credential Manager in the host git config

## Log

- 2026-12-10 Airic Lenz: Architecture review 2026-12-10 card 2 names the cause: production never sets ReadGitConfig, so the fallback hostGitConfigReader runs. Tracked as git-config-reader-duplicated.
