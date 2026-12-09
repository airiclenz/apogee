---
title: A guard fixed for one case misses its sibling cases
status: done
type: task
priority: 3
plan: 2026-11-29 - 01 - guard-families-windows-ci-nolint-plan.md
created: 2026-11-27T18:35:35Z
closed: 2026-11-30T08:49:51Z
reason: "Resolved by plan 2026-11-29 - 01 - guard-families-windows-ci-nolint-plan (archived at 1dcc83730): survey logged (item 2), each surveyed guard reads one declared table with a family test (items 3-9), git tables checked against git help --config (item 5). Open owner call: instaweb.modulepath sits in gitconfigkeys Exempt, a WriteViewSuffix candidate."
---

The Sep 26 audit named the pattern: a guard built for one case "never extended to sibling
cases". The git option denylist shows it best — `git-remote-program-keys`,
`git-ssh-keycommand-denylist` and the `gitexec`/`shellwrites.go` co-edits each added one key
family after an audit found it. The read cache and the hard-refuse guard (an MCP argument rename)
went the same way.

Wanted, for each guard that refuses by a list (git config keys and options that run a program,
hard-refuse argument names, read-cache invalidation triggers, path spellings):
- the list lives in one declared table, which the guard reads;
- a test enumerates the whole family from an outside source — for git, every config key the
  installed `git help --config` reports that names a program or command — and fails when a
  member is not in the table, instead of a test that pins the one key from the bug report.

Survey first: list the list-shaped guards and say for each whether a family enumeration exists.

## Why

A family test catches the sibling before an audit does; a single-case test only proves the fix
from the last report.

## Acceptance

- A survey of the list-shaped guards is recorded in this issue's log.
- Each guard the survey names reads one declared table, and has a test that checks the table against its whole family.
- The git test fails if a git version adds a program-running config key the table lacks (or skips with a clear message when `git` is absent).

## Log

- 2026-11-30 Airic Lenz: Survey of the list-shaped guards (plan 2026-11-29 - 01 - guard-families-windows-ci-nolint-plan, base 8e14eb36e):
  - Git program keys: list in `internal/gitconfigkeys/keys.go` `Source`; family test: no (`TestSourceIsUnchanged` pins the string only); covered by items 3–5 (3 adds `gc.recentObjectsHook`, 5 checks the tables against `git help --config`).
  - Git write view: list in `internal/gitconfigkeys/keys.go` `WriteViewSuffix` (`WriteViewSource` = `Source` + suffix); family test: no; covered by items 4–5 (4 adds the unlisted porcelain program keys, 5 the `git help --config` check).
  - Per-call git neutralisers: scattered over `internal/gitexec/gitexec.go` `hardeningOptions`, `hardeningEnv`, `DiffHardeningArgs` and the `cmd/apogee` git hosts (`gitactions_host.go`, `gitstatus_host.go`: `protocol.ext.allow=never`, `submodule.recurse=false`); family test: no; covered by item 6.
  - Argument roles: list in each builtin tool's `ArgRoles()` plus the `internal/security/dangerous.go` `keySpelling`/`spellingSet` reduction; family test: no (`TestBuiltinToolArgRolesNameSchemaKeys` checks only that a declared role names a schema key, not that every schema key is declared); covered by item 7.
  - Read-cache keys: path and slice key literals in `internal/floor/readcache.go`; family test: no; covered by item 8.
  - Home spellings: lists in `internal/security/rules.go` `homeAnchor` and `deleteTargetAnchor`; family test: no; covered by item 9 (adds `${HOME}`, quoted `"$HOME"`, `$env:USERPROFILE`, `~user`).
  - Secret-file globs (`internal/security/secrets.go`): family test: no; no item — out of scope, their family (the key and env file names in use) lives outside the repo, so no outside source can enumerate it.
  - `looksLikeOption` (`internal/tools/git.go`): family test: no, none needed; no item — it refuses by shape (any leading `-`), not by a list.
  - `safeEnvKeys` (`internal/gitexec/gitexec.go`): family test: no, none needed; no item — an allowlist, so a variable it lacks is dropped (fails closed), never let through.
  - `realpath.Spellings` (`internal/realpath/spellings.go`): family test: no, none needed; no item — it derives each spelling from the file system, not from a list.
  - Shell-view exemption tables (`internal/security/shellwrites.go`, `gitconfigkeys.ValueIsBenign`): family test: no, none needed; no item — they let a case through rather than refuse it, so a missing member over-refuses instead of leaking.
