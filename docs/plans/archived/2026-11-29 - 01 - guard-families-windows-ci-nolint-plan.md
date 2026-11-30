# Plan — guard family tables, a full Windows CI suite, and enforced nolint reasons

**Goal:** every list-shaped guard reads one declared table that a test checks against the guard's whole family (git against the installed `git help --config`). The Windows CI job runs every package, with Linux-only tests skipped in their own source with a reason. `make lint` refuses a `//nolint` that names no linter or gives no reason.
**Date:** 2026-11-29
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 8e14eb36e
**Closes:** guard-sibling-cases-missed

**Sources:**
- `.capcom/issues/guard-sibling-cases-missed.md`, `.capcom/issues/windows-ci-partial-suite.md`, `.capcom/issues/nolint-reason-unenforced.md`
- `docs/reviews/code-audit-2026-11-27.md` (Executive Summary, the sibling-guard pattern)
- ADR 0049 and its amendments (git program keys); ADR 0012 amend-0926 (argument roles); ADR 0071 Decision 1 (read cache)
- golangci-lint v2.15.0 source in the module cache, `pkg/config/linters_settings.go` (nolintlint keys)
- `.github/workflows/ci.yml` job `test-windows`; `docs/manual/building.md` §Testing

**Ratified design calls** (owner, 2026-11-29):
- **Scope:** the three issues above; `tui-perf-leftovers` is a plan of its own.
- **Unlisted porcelain program keys** (browser/man/guitool/difftool/mergetool `.cmd`/`.path`, sendemail `*Cmd` and `smtpServer`, `instaweb.httpd`, `imap.tunnel`, `trailer.<key>.cmd`/`.command`): added to `WriteViewSuffix`, so a shell `git config` that sets one is judged like `core.hooksPath`.
- **`gc.recentObjectsHook`:** added to `Source` (refused repo-wide, like `uploadpack.packObjectsHook`); auto-gc is not neutralised in `gitexec`.
- **Windows verification:** items are verified locally (`GOOS=windows go vet` / `go test -c`, skip-reason greps); real Windows failures surface when the owner pushes and are fixed in a follow-up run. `windows-ci-partial-suite` is closed by the owner after the first green full Windows run, not by this plan.
- **Windows heavy packages:** every package runs with `-race`; the job gets `timeout-minutes: 60`.
- **Home spellings** (writer, from the survey): the home-anchored rules also match `${HOME}`, a quoted `"$HOME"`, `$env:USERPROFILE` and `~user`.
- **Bare wrapcheck/mnd directives** (writer): deleted, since neither linter is enabled.

**Standing requirements:**
- skills: coding-standards
- This box: run tests as `GOMEMLIMIT=2GiB go test -race -count=1 -run '<TestX>' ./<one package>/`; never `-race` over `./internal/tui/` or `./cmd/apogee/` whole or over a pattern; never two test runs at once. `GOOS=windows go vet`/`go test -c` one package at a time.
- A Windows skip names its reason in the skip text (`t.Skip("windows: <why>")`), and skips only the part that is Linux-shaped — never a whole test whose other assertions are portable.

**Out of scope:**
- The secret-file globs (`security/secrets.go`): their family lives outside the repo.
- Guards that already derive from a source or refuse by shape: `looksLikeOption`, `safeEnvKeys`, `realpath.Spellings`, the shell-view exemption tables.
- The macOS job (`.github/workflows/macos.yml`) and `scripts/test-shards.sh` on Windows.
- Fixing Windows bugs the newly run tests expose (follow-up run after push).

**Regression check (2026-11-29, 8e14eb36e):**
- 1: guard folded
- 2: guard folded
- 3: guard folded
- 4: guard folded (supersedes the last sentence of adr-0049-amend-1114)
- 5: guard folded (writer decision)
- 6: guard folded
- 7: guard folded
- 8: guard folded
- 9: guard folded
- 10: recast (writer decision)
- 11: recast (writer decision)
- 12: recast (writer decision)
- 13: guard folded (writer decision); yields to adr-0103-amend-1017
- 10: re-check — guard folded (grep covers named-mode compares and helper or GOOS-condition guards; no chmod-to-deny file; split into 10 and 10b)
- 10b: re-check — split from 10, guard folded
- 11: re-check — guard folded (`#!/bin/sh` added to the exec grep)
- 12: re-check — recast (writer decision: kept, sites in `internal/tools/git_test.go`)

## 1. Enforce a linter name and a reason on every nolint directive — ✅ DONE (2026-11-30)

NOTES (2026-11-30): the five `//nolint:mnd // <reason>` directives (internal/tui/popup.go ×2, settings.go, picker.go, boxdraw.go) kept their reason text as a plain `// <reason>` comment rather than losing it; likewise the unused `//nolint:errcheck` in mouse_test.go kept its explanation as a plain comment. The unused `//nolint:staticcheck // ST1005 ...` line in internal/config/config.go only explained the suppression, so it was deleted whole.
NOTES (2026-11-30): canary — the reasonless `//nolint:staticcheck` reports as "unused for linter staticcheck" (unused wins over missing-explanation), the bare `//nolint // canary` as "should mention specific linter"; a separate probe with a used reasonless `//nolint:forbidigo` reported "should provide explanation", so the require-explanation half is proven too. Both probe files deleted.

**What:**
**Goal:** `make lint` passes on the tree and fails on a `//nolint` with no linter name or with no `// <reason>`; `docs/manual/building.md` says so.
**Approach (assumed at the header base):**
- `.golangci.yml` (v2 schema): add `nolintlint` to `linters.enable`; `linters.settings.nolintlint`: `require-explanation: true`, `require-specific: true`, `allow-unused: false`. Update the header comment ("standard set plus forbidigo's read rule") to name nolintlint.
- Delete the six reasonless `//nolint:wrapcheck` directives (`internal/tuitest/screen.go`, `internal/tuitest/driver.go` ×3, `internal/tui/tui_test.go`, `cmd/apogee/e2e_copy_test.go`) and any `//nolint:mnd`: neither linter is enabled, so they suppress nothing.
- Fix every other finding the lint run reports (e.g. a now-unused `//nolint:errcheck` in `internal/tui/mouse_test.go`) by deleting the directive or giving it a reason; never by `allow-unused: true`.
- Makefile comments naming "standard set + forbidigo read rule" and `docs/manual/building.md` §make lint name nolintlint and the `//nolint:<linter> // <reason>` rule.
**Regression guard.** The canary also proves the require-specific half: the canary file gets a second line `var _ = 1 //nolint // canary`, and the lint run must report a nolintlint "should mention specific linter" finding for it beside the reasonless-directive finding. Acceptance also runs `grep -n nolintlint docs/manual/building.md Makefile .golangci.yml`, which prints at least one line per file.
**Files:** .golangci.yml, Makefile, docs/manual/building.md, internal/tuitest/screen.go, internal/tuitest/driver.go, internal/tui/tui_test.go, cmd/apogee/e2e_copy_test.go, plus each file a finding names
**Read first:** `.golangci.yml` — linters.enable, linters.settings, exclusions.rules (_test.go and internal/boundedio exclude forbidigo before the nolint filter runs, so a `//nolint:forbidigo` there would read as unused); golangci-lint v2.15.0 `pkg/result/processors/nolint_filter.go` — NolintFilter (reports unused only for enabled linters); `Makefile` — GOLANGCI_LINT_VERSION comment, lint target `##` line, check target comment; `docs/manual/building.md` — `make lint` table row, lint paragraph (forbidigo read rule); `internal/tui/mouse_test.go` — fireBatch; `internal/platform/winlabel/session.go` — Journal.unwind (`//nolint:unused`, used by walk_windows.go)
**Closes:** nolint-reason-unenforced
**Tests:** none beyond the lint run.
**Acceptance:**
- `GOMEMLIMIT=2GiB make lint` exits 0
- canary: add `internal/boundedio/zz_canary.go` with `var _ = 1 //nolint:staticcheck` and `var _ = 1 //nolint // canary`; `GOMEMLIMIT=2GiB make lint` exits non-zero naming nolintlint for both (the second as "should mention specific linter"); delete the file
- `grep -n nolintlint docs/manual/building.md Makefile .golangci.yml` prints at least one line per file
- `grep -rn --include=*.go 'nolint:wrapcheck\|nolint:mnd' . | grep -v testdata` prints nothing
**Commit:** `build(lint): require a linter and a reason on every nolint`

## 2. Record the list-shaped guard survey on the issue — ✅ DONE (2026-11-30)

NOTES (2026-11-30): the argument-roles row records `family test: no` although `TestBuiltinToolArgRolesNameSchemaKeys` exists — it checks only the reverse direction (a declared role names a schema key), not that every schema key is declared.

**What:**
**Goal:** `capcom show guard-sibling-cases-missed` carries a log entry listing each list-shaped guard, where its list lives, whether a family test exists, and which item of this plan covers it or why none does.
**Approach (assumed at the header base):** one `capcom log guard-sibling-cases-missed '<text>'` with these rows: git program keys (`gitconfigkeys.Source`, items 3–5); git write view (`WriteViewSuffix`, items 4–5); per-call git neutralisers (scattered over `gitexec.hardeningOptions`/`hardeningEnv`/`DiffHardeningArgs` and the `cmd/apogee` git hosts, item 6); argument roles (`ArgRoles()` + `security.keySpelling`, item 7); read-cache keys (`floor` path and slice key literals, item 8); home spellings (`security.homeAnchor`, `deleteTargetAnchor`, item 9); and the no-gap or out-of-scope rows of the header's Out of scope list, each with its reason.
**Regression guard.** Each survey row also states `family test: yes` or `family test: no` (the issue's own Survey ask). Acceptance adds `capcom show guard-sibling-cases-missed | grep -c 'family test'` printing a non-zero count; the `item [3-9]` grep matches only the single-item rows, never `items 3–5`, so it stays a presence check, not a row count.
**Files:** .capcom/issues/guard-sibling-cases-missed.md
**Read first:** `.capcom/issues/guard-sibling-cases-missed.md` — Acceptance; `internal/gitconfigkeys/keys.go` — Source, WriteViewSuffix, WriteViewSource; `internal/gitexec/gitexec.go` — hardeningOptions, hardeningEnv, DiffHardeningArgs, safeEnvKeys; `internal/security/dangerous.go` — keySpelling, spellingSet; `internal/security/rules.go` — homeAnchor, deleteTargetAnchor; `internal/tools/git.go` — looksLikeOption; `internal/realpath/spellings.go` — RootSpellings
**Tests:** none.
**Acceptance:**
- `capcom show guard-sibling-cases-missed | grep -c 'item [3-9]'` prints a non-zero count
- `capcom show guard-sibling-cases-missed | grep -c 'family test'` prints a non-zero count
- `capcom check` reports no problems
**Commit:** `chore(issues): record the list-shaped guard survey`

## 3. Refuse a repo-local gc.recentObjectsHook — ✅ DONE (2026-11-30)

NOTES (2026-11-30): the `CommandConfigName` doc in gitexec.go also gains "an ssh signing-key command" and "the upload-pack pack-objects hook" beside the gc hook — both were already `Source` members its list omitted, so the list now names every member, as the plan's "every comment that lists Source's members" asks.

**What:**
**Goal:** `gc.recentObjectsHook` is a member of `gitconfigkeys.Source`; a git tool call in a repo whose local config sets it is refused the way `uploadpack.packObjectsHook` is, and the planted program never runs.
**Approach (assumed at the header base):** fix of an unguarded program key: `git commit` may run auto-gc, which runs the hook. Add the key to `Source` in `internal/gitconfigkeys/keys.go`; update the literal pinned by `TestSourceIsUnchanged`. Add a planted-marker test in `internal/tools/git_test.go` beside `TestGit_RefusesRepoLocalCommandConfig`: the hook writes a marker file; assert refusal and no marker.
**Regression guard.** A planted-marker "no marker" assertion cannot bite: `admitCommandConfig` refuses before any git runs, and `git_status` never runs gc, so the marker is absent at the base too. Instead add `{key: "gc.recentObjectsHook", value: "payload", canonical: "gc.recentobjectshook"}` to the `TestGit_RefusesRepoLocalCommandConfig` table; a test added in its place is named `TestGit_Refuses…` so the Acceptance `-run` reaches it. Every comment that lists `Source`'s members gains the gc hook — the `Source` doc in `keys.go` and the `CommandConfigName` doc in `gitexec.go`; find them with `rg -n 'packobjectshook|an sshCommand, an editor' internal/`.
**Files:** internal/gitconfigkeys/keys.go, internal/gitconfigkeys/keys_test.go, internal/tools/git_test.go, internal/gitexec/gitexec.go
**Read first:** `internal/gitconfigkeys/keys.go` — Source; `internal/gitconfigkeys/keys_test.go` — TestSourceIsUnchanged, pinnedSource; `internal/tools/git_test.go` — TestGit_RefusesRepoLocalCommandConfig, TestGit_RepoLocalFsmonitorHookNeverRuns, writeMarkerScript, requireNotRan, posixScriptHost, runInRepo; `internal/gitexec/gitexec.go` — CommandConfigName, admitCommandConfig, judgeCommandConfig
**Tests:** the `gc.recentObjectsHook` row of `TestGit_RefusesRepoLocalCommandConfig`; the extended `TestSourceIsUnchanged`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/gitconfigkeys/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestGit_Refuses' ./internal/tools/`
**Commit:** `fix(gitconfigkeys): refuse a repo-local gc.recentObjectsHook`

## 4. Judge a shell git config that sets a porcelain program key — ✅ DONE (2026-11-30)

NOTES (2026-11-30): `isAbsolutePath` also counts a leading `\` (Windows rooted and UNC `\\host\share` paths, which git send-email's Perl reads as absolute on Windows) besides the ratified POSIX `/…` and drive-letter forms — a widening in the refusing direction only; a host name never starts with `\`.

NOTES (2026-11-30): `sendemail` program keys are matched as `sendemail\.(.*\.)?(smtpserver|[a-z]*cmd)` (toCmd, ccCmd, headerCmd, sendmailCmd and any later *Cmd); guitool gets `.cmd` only, since git has no `guitool.<name>.path`.

NOTES (2026-11-30): consequential edit — docs/manual/configuration.md: made necessary by the new judged keys and the smtpServer benign value (the guard paragraph enumerates the judged keys and the benign values).

NOTES (2026-11-30): the ADR 0049 amend-1114 sentence this supersedes ("`mergetool.<tool>.path` and `difftool.<tool>.path` stay out") is left for item 5's amendment, as the item says. golangci-lint is not on PATH here, so lint was not run.

Depends on item 3.

**What:**
**Goal:** a shell `git config` setting any of the header's unlisted porcelain program keys is judged by the shell write view like `core.hooksPath`; `sendemail.smtpServer` with a value that is not an absolute path stays benign.
**Approach (assumed at the header base):** fix of the sibling gap: extend `WriteViewSuffix` in `internal/gitconfigkeys/keys.go` with the keys listed in the header's ratified call; extend `ValueIsBenign` so `sendemail.smtpServer` is benign unless its value is an absolute path (POSIX `/…` or a drive letter). `security/shellwrites.go` compiles the table already; no change there. Add one `shellwrites_test.go` case per key family and the smtpServer benign/non-benign pair.
**Regression guard.** `git -c` is out: `gitTargets` skips every `-c <k=v>` pair and this item leaves that unchanged. Both the `WriteViewSuffix` pattern and `ValueIsBenign` cover the identity form `sendemail.<identity>.<key>` (`sendemail\.(.*\.)?(smtpserver|…cmd)`), with a benign and a non-benign identity case. The cases go in `TestWriteTargetsOf` (`shellwrites_test.go`), the hard-refuse ones also in `TestShellWriteViewJudgesWhatTheCommandWrites` (`dangerous_test.go`); every comment that lists the write-view keys or the `ValueIsBenign` exemptions follows (`gitConfigWritesCommandKey` and `GitCommandConfigName` docs in `shellwrites.go`, `WriteViewSuffix`/`ValueIsBenign` docs in `keys.go`, `gitexec`'s `CommandConfigName` doc and `doc.go`; find them with `rg -n 'interactive\.difffilter|submodule\.<n>\.update|protocol\.ext\.allow' internal/`). Adding `mergetool.<tool>.path`/`difftool.<tool>.path` supersedes the last sentence of adr-0049-amend-1114 ("`mergetool.<tool>.path` and `difftool.<tool>.path` stay out, like `alias.*`"); item 5's ADR 0049 amendment names that sentence as superseded.
**Files:** internal/gitconfigkeys/keys.go, internal/gitconfigkeys/keys_test.go, internal/security/shellwrites_test.go, internal/security/dangerous_test.go, internal/security/shellwrites.go (comments only), internal/gitexec/gitexec.go, internal/gitexec/doc.go
**Read first:** `internal/gitconfigkeys/keys.go` — WriteViewSuffix, ValueIsBenign; `internal/security/shellwrites.go` — gitTargets, gitConfigWritesCommandKey, GitCommandConfigName; `internal/security/shellwrites_test.go` — TestWriteTargetsOf; `internal/security/dangerous_test.go` — TestShellWriteViewJudgesWhatTheCommandWrites; `internal/gitconfigkeys/keys_test.go` — TestSourceIsUnchanged, TestValueIsBenign; `.capcom/knowledge/decisions/adr-0049/adr-0049-amend-1114.md` — What stays clear
**Tests:** the new `TestWriteTargetsOf` and `TestShellWriteViewJudgesWhatTheCommandWrites` cases, identity forms included; `TestValueIsBenign` smtpServer cases, identity forms included.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/gitconfigkeys/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'WriteTargetsOf|ShellWriteView' ./internal/security/`
**Commit:** `fix(security): judge git config writes of porcelain program keys`

## 5. Check the git key tables against git's own key list — ✅ DONE (2026-11-30)

NOTES (2026-11-30): Exempt holds exactly the 27 selected keys git 2.47.3 lists that the guard does not name; the plan's example selectors (`diff.tool`, `merge.tool`, `help.browser`, `web.browser`, `ssh.variant`) are left out, since the selector never picks them and an entry matching no selected key would only be logged as stale.

NOTES (2026-11-30): Supplement adds `credential.<url>.helper` and the send-email identity forms (`sendemail.<identity>.smtpserver`, `.tocmd`) beside the plan's four, since git lists those only behind a `*` wildcard; the test also errors on an Exempt key the guard names too, and logs a Supplement key git starts listing.

NOTES (2026-11-30): `instaweb.modulepath` is exempt as a module directory (the program is `instaweb.httpd`), but an Apache instaweb loads its modules from it, so a planted path plus a planted `.so` runs on the operator's next `git instaweb`; a candidate for `WriteViewSuffix` if the owner wants it judged.

Depends on item 4.

**What:**
**Goal:** a test in `internal/gitconfigkeys` reads `git help --config`, selects every key that names a program or command, and fails naming any selected key that is in none of `Source`, `WriteViewSuffix` or a declared `Exempt` table; it also logs an `Exempt` entry git no longer lists, and skips with a message naming why when `git` is absent or lacks `--config`.
**Approach (assumed at the header base):**
- `keys.go` gains `Exempt` (key → reason: selectors such as `diff.tool`, `merge.tool`, `help.browser`, `web.browser`, `ssh.variant`, and `*.path` keys that name no program) and `Supplement` (program keys git's list omits: `filter.<driver>.process`, `trailer.<key>.cmd`/`.command`, `sendemail.sendmailCmd`), each entry with a comment.
- Selection: lower-case; replace `<…>` placeholders with a fixed token; keep keys whose last segment ends with one of `program command cmd askpass editor pager proxy helper driver textconv hook hookspath fsmonitor external clean smudge process tunnel httpd uploadpack receivepack vcs update insteadof pushinsteadof difffilter path allow smtpserver`, or that start with `pager.`. The selector lives in the test file.
- `doc.go` states the family rule; add an ADR 0049 amendment (`capcom know add --id adr-0049-amend-1129 --parent adr-0049`) recording the family test and items 3–4's additions, named on the record's Status line and reading-order list.
**Regression guard.** the family test judges membership with the guard's own compiled matchers for `Source`, `WriteViewSuffix` (and a matcher for `Exempt`/`Supplement`) applied to the placeholder-substituted key, never string equality on the table text; a failure names the key and says to classify it in `Source`, `WriteViewSuffix` or `Exempt`; a CI runner whose newer git adds an unclassified selected key failing the test is intended (the issue's Acceptance), not a flake to suppress. Selection matches a last segment that ENDS WITH a listed word (an exact match never selects `core.sshCommand`, so the bite could not fire, nor items 3–4's siblings); on git 2.47.3 that selects 73 keys, about 27 of them needing `Exempt` entries. The reverse check (an `Exempt` entry git no longer lists) is log-only (`t.Log`), since an older git never listed a newer key; selector unit cases cover the absent-key and the no-`--config` skip paths. The ADR 0049 amendment names the last sentence of adr-0049-amend-1114 as superseded by item 4.
**Files:** internal/gitconfigkeys/keys.go, internal/gitconfigkeys/keys_test.go, internal/gitconfigkeys/doc.go, .capcom/knowledge/decisions/adr-0049.md, .capcom/knowledge/decisions/adr-0049/adr-0049-amend-1129.md
**Read first:** `internal/gitconfigkeys/keys.go` — Source, WriteViewSuffix, WriteViewSource, Anchored; `internal/gitconfigkeys/keys_test.go` — TestSourceIsUnchanged, TestImportsStandardLibraryOnly; `internal/gitconfigkeys/doc.go` — package doc; `.capcom/knowledge/decisions/adr-0049.md` — Status line, reading-order list; `.capcom/knowledge/decisions/adr-0049/adr-0049-amend-1114.md`, `adr-0049-amend-1123.md`
**Tests:** the family test; a unit test of the selector over a fixed sample of `git help --config` lines, with cases for an absent key and for a git without `--config`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -v -run 'Family|Selector' ./internal/gitconfigkeys/` passes and is not skipped on this box
- bite: temporarily drop `core.sshCommand` from `Source`; the family test fails naming it; restore
- `capcom check` reports no problems
**Commit:** `test(gitconfigkeys): check the key tables against git help --config`

## 6. Neutralise the write-view keys from one table — ✅ DONE (2026-11-30)

NOTES (2026-11-30): WriteViewSuffix and WriteViewSource changed from const to var: WriteViewSuffix is now built by joining the new `WriteViewKeys` slice (one {Pattern, Unneutralised reason} row per top-level alternative), byte-identical, so TestSourceIsUnchanged holds. regexp/syntax was not used because Parse factors common prefixes (core\.(?:hookspath|fsmonitor)), so its tree does not give the source alternatives.

NOTES (2026-11-30): the table is `gitconfigkeys.Neutralisers` ({Keys, Args, On Carrier}, a slice) read through `NeutraliserArgs(Carrier)`; carriers are EveryCall (gitexec hardeningOptions), NetworkCall (ext:: pair of gitTransportConfig), ActionCall (submodule.recurse=false), FetchVerb and PushVerb (verb flags). protocol.git.allow, gc.auto, maintenance.auto and fetch.writeFetchHead stay in cmd/apogee; hardeningEnv and DiffHardeningArgs untouched.

NOTES (2026-11-30): gitexec_test.go needed no change: its existing exact `-c core.hooksPath= -c core.fsmonitor=false` pins are the gitexec consumer's pin and stay green. The new cmd/apogee exact-argv pins were run against the base hosts (production files stashed) and passed before the move.

NOTES (2026-11-30): consequential edit — internal/gitconfigkeys/doc.go: made necessary by the git hosts now reading the catalogue (its "Two packages judge by it" summary no longer named every reader).

Depends on item 5.

**What:**
**Goal:** the per-call `-c` / env neutralisers for program keys come from one table in `internal/gitconfigkeys` that `gitexec` and the `cmd/apogee` git hosts read; a test fails when a `WriteViewSuffix` key has neither a neutraliser nor a declared reason it needs none.
**Approach (assumed at the header base):** the table maps key → neutralising `-c key=value`. Producers today: `gitexec.hardeningOptions`, `hardeningEnv`, `DiffHardeningArgs`; `cmd/apogee/gitstatus_host.go` `gitQuietConfig`, `gitTransportConfig`; `cmd/apogee/gitactions_host.go`. Each consumer builds its argv from the table (a consumer that needs only a subset filters by a declared field, never a second literal). Non-program settings (`gc.auto=0`, `maintenance.auto=false`, lock avoidance) stay where they are. The emitted argv of every consumer is byte-identical to the base's: pin it with a test per consumer before moving.
**Regression guard.** The table maps a write-view key pattern to its neutraliser argv — a `-c k=v` or a verb flag (`--upload-pack=git-upload-pack`, `--receive-pack=git-receive-pack`, `-c submodule.recurse=false` with `--recurse-submodules=no`, `-c protocol.ext.allow=never`) — with the consumer it rides on, held in a slice, never a map, so the emitted order is fixed; `protocol.git.allow=never` stays a transport setting outside the table. `DiffHardeningArgs` and `hardeningEnv` stay where they are, under their current names (they neutralise `Source` keys or none, and `internal/tools/git.go` and `internal/agent/secretsguard.go` read `DiffHardeningArgs`). The coverage test enumerates `WriteViewSuffix`'s top-level alternatives: build it from a `[]string` joined with `|` (byte-identical, so `TestSourceIsUnchanged` holds) or split it with `regexp/syntax`. The per-consumer pins compare the exact argv (`hasPair` and `assertActionArgv` ignore order) in `cmd/apogee/gitstatus_host_test.go` and `gitactions_host_test.go`, and `gitexec_test.go`'s exact `-c core.hooksPath= -c core.fsmonitor=false` pins stay green.
**Files:** internal/gitconfigkeys/keys.go, internal/gitconfigkeys/keys_test.go, internal/gitexec/gitexec.go, internal/gitexec/gitexec_test.go, cmd/apogee/gitstatus_host.go, cmd/apogee/gitactions_host.go, cmd/apogee/gitstatus_host_test.go, cmd/apogee/gitactions_host_test.go
**Read first:** `internal/gitexec/gitexec.go` — hardeningOptions, hardeningEnv, DiffHardeningArgs, runSpec; `cmd/apogee/gitstatus_host.go` — gitQuietConfig, gitTransportConfig, gitFetchVerb, gitFetchArgs; `cmd/apogee/gitactions_host.go` — gitActionsConfig, gitPushVerb; `internal/gitexec/gitexec_test.go` — exact "-c core.hooksPath= -c core.fsmonitor=false" argv pins; `cmd/apogee/gitstatus_host_test.go` — TestGitStatusHostArgvsCarryTheHardening, hasPair; `cmd/apogee/gitactions_host_test.go` — TestGitActionsHostArgvsCarryTheHardening, assertActionArgv; `internal/tools/git.go` — DiffHardeningArgs use
**Tests:** exact-argv pin tests per consumer (`gitstatus_host_test.go`, `gitactions_host_test.go`, `gitexec_test.go`); the coverage test over `WriteViewSuffix`'s enumerated alternatives.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/gitconfigkeys/`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/gitexec/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'GitStatusHost|GitActionsHost' ./cmd/apogee/`
**Commit:** `refactor(gitexec): read git neutralisers from one table`

## 7. Check argument roles against every builtin tool schema — ✅ DONE (2026-11-30)

NOTES (2026-11-30): the walk reaches the gated variants by appending `NewSubAgentWith(SeatChoice, Background, Context)` and `NewFanOutWith(SeatChoice, Background)` to `builtinTools(t.TempDir(), HostTools{})` (the plan's first option); `TestBuiltinToolArgRolesNameSchemaKeys` is unchanged and still walks the plain roster only.

NOTES (2026-11-30): improvement idea — `read_file`/`git_show` `locate` and `task_list` `tasks` are payload-shaped text with no role (listed in the table, so they stay fully inspected); declaring them `ArgRolePayload` would change guard behaviour and is outside this item.

**What:**
**Goal:** the hard-refuse key spelling has one definition in `internal/domain` that `internal/security` and the tests call; a test walks every builtin tool's schema and fails on a property that is neither role-declared nor in a declared table of non-payload keys with a reason.
**Approach (assumed at the header base):** move `security.keySpelling` (`dangerous.go`) into `domain` beside `ArgKeysWithRole`, exported; delete the test copy `argKeySpelling` and the frozen `payloadSpellings` list in `internal/tools/argroles_test.go`, replaced by the schema walk. Guard behaviour is unchanged.
**Regression guard.** The walk also covers the gated schema variants `builtinTools(t.TempDir(), HostTools{})` never builds — `NewSubAgentWith(SubAgentOptions{SeatChoice: true, Background: true, Context: true})` and `NewFanOutWith(FanOutOptions{SeatChoice: true, Background: true})`, or `builtinTools` with a `HostTools` that sets `SubAgentSeatChoice`, `SubAgentContext` and `OffersBackground` with the workflow tool lifted — so `run_on`, `background` and `context` reach the role-declared or non-payload tables.
**Files:** internal/domain/tools.go, internal/domain/tools_test.go, internal/security/dangerous.go, internal/tools/argroles_test.go
**Read first:** `internal/security/dangerous.go` — keySpelling, keyPunctuation, spellingSet, inspectableText; `internal/tools/argroles_test.go` — TestBuiltinToolsDeclareEveryPayloadSpelledArgRole, payloadSpellings, argKeySpelling, schemaProperties, TestSubAgentContextArgRoleFollowsTheGate; `internal/domain/tools.go` — ArgKeysWithRole, FoldArgumentKey; `internal/tools/registry.go` — builtinTools, builtinToolsWith; `internal/tools/sub_agent.go` — subAgentSchema, SubAgentOptions, ArgRoles; `internal/tools/fan_out.go` — fanOutSchema, FanOutOptions; `internal/security/dangerous_test.go` — TestDangerousActionGuard_PayloadKeySpellingVariants
**Tests:** the schema walk, over the plain and the gated `sub_agent`/`fan_out` variants; a `domain` unit test of the spelling function.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/domain/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'ArgRole|PayloadKeySpelling|DangerousActionGuard' ./internal/tools/ ./internal/security/` run one package at a time
**Commit:** `test(tools): check argument roles against every tool schema`

## 8. Name the read-cache keys and check them against the tool schemas — ✅ DONE (2026-11-30)

NOTES (2026-11-30): the copy tests sit in `internal/floor/readcache_test.go` as one table test (`TestReadCacheKeysAreReturnedAsCopies`, one subtest per exported function), not in `internal/agent` after `TestFileMutatingToolNamesIsASortedCopy`; in-package they can also check that each returned key is one the reading code honours. The tables are not sorted (path keys are in precedence order), so the tests check order-preserving equality instead of sortedness.

NOTES (2026-11-30): the "locate" literal became the table `readLocateKeys` with `ReadLocateKeys()`; the agent test adds its own `toolSchemaProperties` helper, since `internal/tools`' `schemaProperties` is an unexported test helper in another package.

**What:**
**Goal:** the read cache's path keys and slice keys are declared tables in `internal/floor`; a test in `internal/agent` fails when `read_file`'s schema or a workspace-writing builtin's path argument uses a key the tables lack.
**Approach (assumed at the header base):** the literal path keys in `floor/conversation.go` (`path, file_path, filePath, filename, destination`) and `readSliceKeys` plus the literal `"locate"` in `floor/readcache.go` become named exported tables read by the same code. The test sits beside `TestFloorWriteSupersetCoversEveryWorkspaceWritingBuiltin` (`floor` cannot import the registry). Cache behaviour is unchanged.
**Regression guard.** The schema rule: each workspace-writing builtin's schema carries at least one key in the path table, and every `read_file` key is in path ∪ slice ∪ `locate`; `copy_file`/`move_file`'s `source` is deliberately excluded (destination-only, owner call 2026-08-22, cited in `floor/conversation.go`), since adding it would change `toolCallPath` for the loop breaker and the cache. The tables stay unexported and `floor` exports copy-returning functions for them, like `FileMutatingToolNames` (pinned by `TestFileMutatingToolNamesIsASortedCopy`), so no importer can widen or shrink the keys.
**Files:** internal/floor/conversation.go, internal/floor/readcache.go, internal/floor/readcache_test.go, internal/agent/writedetection_test.go
**Read first:** `internal/floor/conversation.go` — toolCallPath; `internal/floor/readcache.go` — readSliceKeys, isFullRead, capReadArguments, hasAnyKey, toolDeclaresMaxLines; `internal/floor/loopbreak.go` — toolCallPath caller (filesRead/filesWritten); `internal/agent/writedetection_test.go` — TestFloorWriteSupersetCoversEveryWorkspaceWritingBuiltin, workspaceWritingBuiltins, TestFileMutatingToolNamesIsASortedCopy; `internal/floor/toolnames.go` — FileMutatingToolNames, isReadTool; `internal/tools/file_ops.go` — source/destination schema; `internal/tools/read_file.go` — schema, readFileArgs
**Tests:** the schema check; a copy test per exported key function, after `TestFileMutatingToolNamesIsASortedCopy`; existing `readcache_test.go` cases still pass.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/floor/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'FloorWriteSuperset|ReadCacheKeys' ./internal/agent/`
**Commit:** `test(floor): check read-cache keys against the tool schemas`

## 9. Match every home spelling in the home-anchored rules — ✅ DONE (2026-11-30)

NOTES (2026-11-30): homeAnchor and deleteTargetAnchor became package vars (built from the homeSpellings table via homeBranch) instead of consts; homeAnchor also takes an optional closing quote so `"$HOME"/.ssh` matches, while the delete branch relies on the existing quoteOpen.

NOTES (2026-11-30): `~user` is spelled `~[a-z0-9._-]*` (username characters), not `~[^/\s]*`; the non-home verdict test pins `$HOMEDIR`, `~/../x` and a relative `build` per family.

**What:**
**Goal:** one declared table of home spellings generates `homeAnchor` and the home branch of `deleteTargetAnchor`; every home-anchored rule matches `$HOME`, `${HOME}`, `"$HOME"`, `~`, `~user`, `%USERPROFILE%`, `$env:USERPROFILE`, `/home/u`, `/Users/u`, `C:\Users\u` and `/root`, and a test runs that corpus against each such rule.
**Approach (assumed at the header base):** fix of missed sibling spellings (`${HOME}` and the others are not matched at the base). The table lives in `internal/security/rules.go`; `normalize` in `dangerous.go` is checked for case folding the table relies on. The test enumerates home-anchored rules from the rule set (rules whose pattern contains the generated anchor), not a hand list.
**Regression guard.** The negative set has per-family verdicts: `$HOMEDIR/.ssh` matches none of the write-* rules, while `rm -rf $HOMEDIR` and `rm -rf ~/../x` stay `TierHardRefuse` for both rm rules (they refuse at the base: `deleteTargetAnchor`'s `\$home` and `~` carry no trailing boundary), so the delete branch's entries take no boundary. `maskExempt` (`dangerous.go`) builds the scratch-dir mask from `homeAnchor` and is in scope: add a `TestInspectMasksTheSessionScratchDir` case for `cd ${HOME}/.apogee/scratch/<id>` (TierNone), and update every comment that enumerates `homeAnchor`'s spellings (`grep -n homeAnchor internal/security/*.go`). The test enumerates rules by the generated home-branch string both anchors share (the rm rules embed `deleteTargetAnchor`, not `homeAnchor`), with a per-rule probe template keyed by rule ID and a completeness check: every enumerated rule has a template, and every template names an enumerated rule.
**Files:** internal/security/rules.go, internal/security/rules_test.go, internal/security/dangerous.go, internal/security/dangerous_test.go
**Read first:** `internal/security/rules.go` — homeAnchor, deleteTargetAnchor, DefaultDangerousRules; `internal/security/dangerous.go` — maskExempt, maskSpelling, normalize, apogeeHomeSegment; `internal/security/rules_test.go` — TestDefaultDangerousRules_HomeAnchoredRulesMatchTheMacOSHome, TestDefaultDangerousRules_HomeAnchoredRulesMatchTheWindowsHome; `internal/security/dangerous_test.go` — TestInspectMasksTheSessionScratchDir, TestDangerousActionGuard_Tier1HardRefuse, TestDangerousActionGuard_PrecisionNearMissesNotBlocked, terminalCall, writeCall
**Tests:** the corpus × rule test with its per-rule templates and completeness check; a non-home negative set with per-family verdicts (`$HOMEDIR`, `~/../x` stays judged as today); a `TestInspectMasksTheSessionScratchDir` case for `${HOME}`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Home|DangerousRules|RmRf' ./internal/security/`
**Commit:** `fix(security): match every home spelling in home-anchored rules`

## 10. Skip POSIX mode-bit assertions on Windows — ✅ DONE (2026-11-30)

NOTES (2026-11-30): where the mode check is a test's last assertion it is a `t.Skip("windows: NTFS has no POSIX mode bits")` just before it (configedit x2, configmigrate, serverstats); where assertions follow it the compare carries a `runtime.GOOS != "windows"` condition under a comment naming the reason (scheme, undo); workflow's `assertPerm` helper logs the reason and returns on Windows, so `TestCreateLaysOutTheFolder`'s stage check still runs there.

NOTES (2026-11-30): the grep rule found no file beyond the survey list in these packages; `configsplice_test.go` (GOOS condition) and `projectwrite_test.go` (both mode compares sit in funcs that already skip on Windows) stay unedited.

**What:** Recast at the regression check (2026-11-29).
**Goal:** every untagged test asserting POSIX permission bits skips that assertion on Windows with `windows: NTFS has no POSIX mode bits`; each package still compiles for Windows.
**Approach (assumed at the header base):** sites from the survey: `internal/config/configedit_test.go`, `internal/config/configmigrate_test.go`, `internal/scheme/store_test.go`, `internal/undo/persist_test.go`, `internal/serverstats/store_test.go`, `internal/workflow/store_test.go` (`internal/security` and `internal/tools` are item 10b). Rule that finds every site: an untagged `_test.go` asserting `Mode().Perm()` or an octal mode. Per-package local guard; no shared helper.
**Regression guard.** the scope is set by the item's grep rule, not the survey list, and also covers untagged tests that chmod a file or directory to deny access, skipped with `windows: chmod cannot deny access on NTFS` — at the base every such site already skips (`internal/snapshot/journal_test.go` through requireUnreadableFiles, and every other chmod-to-deny site), so it adds no file. At the base the rule finds 9 files, so the item is split by package now: 10 takes `internal/config`, `internal/scheme`, `internal/undo`, `internal/serverstats` and `internal/workflow`; 10b takes `internal/security` and `internal/tools`; no dependency between them, and nothing else is renumbered. Guard just the assertion. The grep covers every `.Perm()`/`.perm()` compare, against a literal or a named mode, and exempts a `runtime.GOOS` condition on the compare or a Windows skip reached through a helper the func calls; the five sites already guarded so (`cmd/apogee/wire_helpers_test.go`, `internal/config/configsplice_test.go`, `internal/session/store_test.go`, `internal/tools/undo_journal_test.go`, `cmd/apogee/wire_live_test.go` via shareTestHome) stay unedited.
**Files:** internal/config/configedit_test.go, internal/config/configmigrate_test.go, internal/scheme/store_test.go, internal/undo/persist_test.go, internal/serverstats/store_test.go, internal/workflow/store_test.go, plus each further file the grep rule finds in these packages
**Read first:** `internal/tools/undo_journal_test.go` — TestDeleteFileJournalsThePreImage; `internal/workflow/store_test.go` — assertPerm; `internal/config/configedit_test.go` — TestEditSeedsAnAbsentConfig, TestEditPreservesTheFileMode; `internal/snapshot/journal_test.go` — requireUnreadableFiles; `cmd/apogee/wire_live_test.go` — shareTestHome
**Tests:** the edited tests still pass on Linux; the guard grep finds no unguarded mode-bit compare.
**Acceptance:**
- for each package `p` above: `GOOS=windows GOMEMLIMIT=2GiB go test -c -o /dev/null ./internal/$p/` and `GOMEMLIMIT=2GiB go test -race -count=1 -run '<edited tests>' ./internal/$p/`
- grep over the packages above: every `.Perm()`/`.perm()` compare, against a literal or a named mode, in an untagged `_test.go` sits under a `windows: NTFS has no POSIX mode bits` guard, a `runtime.GOOS` condition on the compare, or a Windows skip in its own func or in a helper the func calls
**Commit:** `test: skip POSIX mode-bit assertions on Windows`

## 10b. Skip POSIX mode-bit assertions on Windows in security and tools — ✅ DONE (2026-11-30)

NOTES (2026-11-30): every mode compare here is followed by further assertions, so each carries a `runtime.GOOS != "windows"` condition under a comment naming `windows: NTFS has no POSIX mode bits` (item 10's undo pattern) rather than a `t.Skip`; the grep rule added two sites beyond the survey: `TestSafeCopyFile_DelegatesWithEqualRoots` (the `0o600` compare) and `TestCopyFile_CopiesADirectory` plus `TestCopyFile_CopiesFromAnExtraRootBySymlinkSpelling` in file_ops_test.go.

NOTES (2026-11-30): left unguarded as portable, since they assert no POSIX bit: safeio_test.go's new-file-vs-ordinary-create compare (TestSafeWriteFile_NewFileTakesPermArgument) and its one-root-vs-two-root compare, and write_target_test.go's `perm()` of a missing file `!= 0`.

**What:** Split from item 10 at the regression check (2026-11-29); no dependency on item 10.
**Goal:** every untagged test in `internal/security` and `internal/tools` asserting POSIX permission bits skips that assertion on Windows with `windows: NTFS has no POSIX mode bits`; both packages still compile for Windows.
**Approach (assumed at the header base):** sites: `internal/security/safeio_test.go`, `internal/tools/file_ops_test.go` (the `Mode().Perm() != 0o755` asserts), `internal/tools/write_target_test.go` (`.perm() != 0o755`). Same rule as item 10; per-package local guard; no shared helper.
**Regression guard.** item 10's guard holds here: the scope is set by the grep rule, a chmod-to-deny site at the base already skips, guard just the assertion, and the grep covers every `.Perm()`/`.perm()` compare, against a literal or a named mode, exempting a `runtime.GOOS` condition on the compare or a Windows skip reached through a helper the func calls; `internal/tools/undo_journal_test.go` (already guarded by a `runtime.GOOS != "windows" &&` condition) stays unedited.
**Files:** internal/security/safeio_test.go, internal/tools/file_ops_test.go, internal/tools/write_target_test.go, plus each further file the grep rule finds in these packages
**Read first:** `internal/tools/undo_journal_test.go` — TestDeleteFileJournalsThePreImage; `internal/security/safeio_test.go` — TestSafeWriteFile_OverwritePreservesMode, TestSafeCopyFile_CopiesContentAndSourceMode, TestSafeCopyFileFrom_CopiesAcrossRootsWithSourceMode; `internal/tools/file_ops_test.go` — TestCopyFile_CopiesContentAndModeCreatingParents, TestCopyFile_CopiesFromAnExtraReadRoot, TestMoveFile_MovesFileAndRemovesSource; `internal/tools/write_target_test.go` — TestWriteTargetStatAndPerm
**Tests:** the edited tests still pass on Linux; the guard grep finds no unguarded mode-bit compare.
**Acceptance:**
- `GOOS=windows GOMEMLIMIT=2GiB go test -c -o /dev/null ./internal/security/` and the same for `./internal/tools/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run '<edited tests>' <pkg>` per package
- grep over `internal/security` and `internal/tools`: every `.Perm()`/`.perm()` compare, against a literal or a named mode, in an untagged `_test.go` sits under a `windows: NTFS has no POSIX mode bits` guard, a `runtime.GOOS` condition on the compare, or a Windows skip in its own func or in a helper the func calls
**Commit:** `test: skip POSIX mode-bit assertions on Windows in security and tools`

## 11. Skip POSIX-shell execs on Windows in run, agent, config and cmd/apogee — ✅ DONE (2026-11-30)

NOTES (2026-11-30): internal/run has no skip helper, so harness_test.go gains `skipWithoutPOSIXShell` beside denyingGate; TestOnceArmsTheSpecsSyncLaneBeforeTheFirstStep skips whole, and TestOnceSeedsASessionStartedAdviseEntryUnlessBypassed skips only its armed row (the bypassed row never spawns the entry, so it still runs on Windows). TestOnceRefusesALaneTheEngineWillNotArm also uses denyingGate but is refused before the exec, so it is not skipped.

NOTES (2026-11-30): the grep rule reached beyond the plan's list: TestGitActionsHostPushTransportRunsNoCommand (gitactions_host_test.go; it runs its program.sh in the plain-push check that proves the attack works, like its gitstatus twin), and TestE2EAnnouncedSkillsRootIsPresentable and TestE2EAnnouncedScratchDirIsReadableByTheReadTools (e2e_announced_test.go; their present_document call starts fakeOpener's `#!/bin/sh` script, which on Windows cannot stand in for rung 1's `cmd /c start`). Per the retry decision those two still run on Windows with fakeOpener installed; only their "opened on the user's machine" assertion sits under `runtime.GOOS != "windows"` with a `windows: …` comment naming the shell.

NOTES (2026-11-30): grep hits judged not to reach the exec, left unedited: briefing_test.go (the entries do spawn, but the test only checks deadlines, and those checks hold on Windows), treesnapshot_test.go, execlayer_test.go, recipe_test.go shellTool (the command is built and handed to a fake Confiner, never run), wire_engine_test.go gateReaction, wire_settings_test.go, wire_live_test.go, wire_firing_test.go TestFiringHooksFenceARepoRun, schedule_test.go:1505, probemodel_test.go, mcp_cmd_test.go writeRepoWikiScript (dials are only queued), update_test.go stubReleaseBinary's unskipped callers (none downloads and runs it), advise_argv/gate_test deadline-only tests. Every other hit already skips through skipWithoutPOSIXShell, requireHookShell or an inline GOOS check.

**What:** Recast at the regression check (2026-11-29).
**Goal:** every untagged test in these packages that execs `/bin/sh` or a shebang script skips on Windows with a reason naming the shell; each package still compiles for Windows.
**Approach (assumed at the header base):** sites from the survey: `internal/run/run_test.go`, `internal/run/harness_test.go`, `internal/agent/briefing_test.go`, `internal/agent/treesnapshot_test.go`, `internal/config/execlayer_test.go`, `cmd/apogee/wire_engine_test.go`, `cmd/apogee/wire_settings_test.go`. Reuse each package's existing skip helper where it has one (`skipWithoutPOSIXShell` in `internal/agent`, `requireHookShell` in `cmd/apogee`).
**Regression guard.** the scope is set by the item's grep rule (untagged test exec of `/bin/sh`, `sh -c` or a shebang script in the named packages), the survey list is a starting point only. The rule reaches `cmd/apogee/wire_firing_test.go` TestFiringSessionStartedFiresOnceWithSchedule (`sh -c 'cat >> "$0"'`, no skip; `requireHookShell` fits) and `internal/run`'s TestOnceSeedsASessionStartedAdviseEntryUnlessBypassed and TestOnceArmsTheSpecsSyncLaneBeforeTheFirstStep (via `denyingGate`); a listed test whose run never reaches the exec (the check found none in `briefing_test.go`, `treesnapshot_test.go`, `execlayer_test.go`, `wire_engine_test.go`, `wire_settings_test.go`) is not skipped. The standing `windows: <why>` skip format wins: the reused helpers `skipWithoutPOSIXShell` (`internal/agent/advise_argv_test.go`) and `requireHookShell` (`cmd/apogee/headless_test.go`) get skip texts reworded to `windows: …` in this item. Acceptance adds a grep over the four packages' untagged tests for `"/bin/sh"|"sh", "-c"|#!/bin/sh` (`#!/bin/sh`: a written executable the test then runs), each hit judged by whether its run reaches the exec, as for `sh -c`: each executing test has a skip in its func. The `#!/bin/sh` hits include `cmd/apogee/gitstatus_host_test.go` TestGitStatusHostFetchTransportRunsNoCommand (`program.sh` run through `core.gitProxy`, no Windows skip).
**Files:** internal/run/run_test.go, internal/run/harness_test.go, cmd/apogee/wire_firing_test.go, internal/agent/advise_argv_test.go, cmd/apogee/headless_test.go, plus each further file the grep rule finds (the survey's internal/agent/briefing_test.go, internal/agent/treesnapshot_test.go, internal/config/execlayer_test.go, cmd/apogee/wire_engine_test.go, cmd/apogee/wire_settings_test.go and the `#!/bin/sh` hit cmd/apogee/gitstatus_host_test.go only where it finds an exec)
**Read first:** `internal/run/run_test.go` — TestOnceSeedsASessionStartedAdviseEntryUnlessBypassed, TestOnceArmsTheSpecsSyncLaneBeforeTheFirstStep; `internal/run/harness_test.go` — denyingGate; `cmd/apogee/wire_firing_test.go` — TestFiringSessionStartedFiresOnceWithSchedule; `cmd/apogee/headless_test.go` — requireHookShell; `internal/agent/advise_argv_test.go` — skipWithoutPOSIXShell; `cmd/apogee/gitstatus_host_test.go` — TestGitStatusHostFetchTransportRunsNoCommand; `internal/agent/recipe_test.go` — shellTool.Execute
**Tests:** edited tests still pass on Linux; the exec grep finds no executing test without a skip.
**Acceptance:**
- `GOOS=windows GOMEMLIMIT=2GiB go test -c -o /dev/null` for each of `./internal/run/ ./internal/agent/ ./internal/config/ ./cmd/apogee/`, one at a time
- `GOMEMLIMIT=2GiB go test -race -count=1 -run '<edited tests>' <pkg>` per package
- grep over the four packages' untagged tests for `"/bin/sh"|"sh", "-c"|#!/bin/sh`, each hit judged by whether its run reaches the exec: each executing test has a skip in its func
**Commit:** `test: skip POSIX-shell execs on Windows in run, agent, config and cmd`

## 12. Skip POSIX-shell execs on Windows in present and tools — ✅ DONE (2026-11-30)

NOTES (2026-11-30): the skip sits inline in each of the two tests (not in recordGitArgv and not through posixScriptHost, whose text names hook/driver fixtures), so each executing test carries its own `windows: …` skip; recordGitArgv's other callers already skip through posixScriptHost. Grep hits judged not to reach the exec, left unedited: internal/present clipboard_test.go plantProgram and opener_test.go planted xdg-open/zed (refused by name, never run), internal/tools exec_fence_test.go plantExecutable callers (refused by the fence), file_ops/undo_journal/write_target fixtures (content only); every other hit already skips (GOOS checks in exec_common_test.go and terminal_test.go, skipWithoutPOSIXShell, posixScriptHost).

**What:** Recast at the regression check (2026-11-29).
**Goal:** every untagged test in `internal/present` and `internal/tools` that execs `/bin/sh` or a shebang script skips on Windows with a reason naming the shell; both packages still compile for Windows.
**Approach (assumed at the header base):** sites: `internal/tools/git_test.go` TestGitShow_ArgvIsHardenedAndCwdRelative and TestGitLog_PathNarrowsAfterTheDoubleDash, which run recordGitArgv's `#!/bin/sh` fake git through fakeLookHost with no skip (the package's other recordGitArgv callers skip through its script helper posixScriptHost); `internal/present` has no site.
**Regression guard.** the item is kept; its sites at the base are the two `internal/tools/git_test.go` tests the re-check report names (item 13 depends on them), so its `**Files:**`, Approach and Acceptance name that file. Same rule as 11 for `internal/present` and `internal/tools`; the `internal/tools` `skipWithoutPOSIXShell` text ("drives a POSIX sh under a pseudo-terminal") is not reused for a non-PTY exec, and any skip text it adds takes the `windows: …` prefix.
**Files:** internal/tools/git_test.go
**Read first:** `internal/tools/git_test.go` — recordGitArgv, posixScriptHost, TestGitShow_ArgvIsHardenedAndCwdRelative, TestGitLog_PathNarrowsAfterTheDoubleDash, TestGitReadTrio_ArgvCarriesTheHardening; `internal/tools/exec_host_test.go` — fakeLookHost; `internal/tools/exec_fence_test.go` — plantExecutable; `internal/tools/console_open_test.go` — skipWithoutPOSIXShell
**Tests:** edited tests still pass on Linux.
**Acceptance:**
- `GOOS=windows GOMEMLIMIT=2GiB go test -c -o /dev/null ./internal/present/` and the same for `./internal/tools/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestGitShow_ArgvIsHardenedAndCwdRelative|TestGitLog_PathNarrowsAfterTheDoubleDash' ./internal/tools/` (the two `internal/tools/git_test.go` tests)
**Commit:** `test: skip POSIX-shell execs on Windows in present and tools`

## 13. Run every package in the Windows CI job — ✅ DONE (2026-11-30)

NOTES (2026-11-30): the derived-list step reads the module path from `go list -m` rather than hard-coding it, and fails the step when the derived list comes out empty (a `go list` failure inside the process substitution would otherwise run `go test` with no packages).
NOTES (2026-11-30): consequential edit — .capcom/knowledge/decisions/adr-0103/adr-0103-amend-1017.md: made necessary by running all of internal/session (its 2026-11-09 paragraph said only TestWindows|TestAtomicWriteRetries run); added a dated 2026-11-30 blockquote.
NOTES (2026-11-30): consequential edit — .capcom/knowledge/decisions/adr-0103.md: Status line names the new 2026-11-30 amendment of adr-0103-amend-1017.
NOTES (2026-11-30): consequential edit — .capcom/knowledge/decisions/adr-0012/adr-0012-amend-1123.md: made necessary by dropping the `-run 'Junction'` filter its Unchanged paragraph names; added a dated 2026-11-30 blockquote.
NOTES (2026-11-30): consequential edit — .capcom/knowledge/decisions/adr-0012.md: Status line names the new 2026-11-30 amendment of adr-0012-amend-1123.
NOTES (2026-11-30): `make actionlint` ran without a local shellcheck binary, so SC checks on the new bash step run only in CI's check job; the step's script passed `bash -n` and its filter was run locally against `GOOS=windows go list ./...` (73 packages, 66 derived, internal/tuitest kept).

Depends on items 10, 10b, 11 and 12.

**What:**
**Goal:** the `test-windows` job runs every package of `go list ./...` with `-race`: the ConPTY trees (`./internal/platform/...`, `./internal/console/...`) in their own `-p 1` step, `./internal/tui/` and `./cmd/apogee/` each in a step of its own, and every other package in one step whose list is derived from `go list`, never hand-kept; the job has `timeout-minutes: 60`; no `-run` filter steps remain.
**Approach (assumed at the header base):** steps use `shell: bash`; each later step keeps `if: ${{ !cancelled() }}`. The derived list is `go list ./...` minus the packages the other steps run. Rewrite the job comment and `docs/manual/building.md`'s Windows-job paragraph to state the new rule (everything runs; a Linux-only test says why in its own source). `capcom log windows-ci-partial-suite` records the base's job time (2m07s, run 46291931697) and that the issue closes after the first green full run.
**Regression guard.** the What states that `release-apogee`'s gate waits for a green CI run, so a red Windows job after the push blocks releases until the follow-up run — the owner accepted that cost (ratified "Windows verification" call). The derived list is built with `mapfile -t pkgs < <(go list ./... | grep -vxE '<mod>/(internal/tui|cmd/apogee|internal/session|internal/(platform|console)(/.*)?)')` and run as `go test … "${pkgs[@]}"` (an unquoted `$(…)` trips shellcheck SC2046 in CI's `make actionlint`), excluding by exact import path so `internal/tuitest` stays in it. The ConPTY, `./internal/tui/` and `./cmd/apogee/` steps each state `-timeout 30m` (the repo's `TEST_TIMEOUT=30m` for these binaries, `scripts/test-shards.sh`), and `timeout-minutes: 60` is checked to cover the steps run back to back, or each step gets its own `timeout-minutes`. `internal/session` keeps its `-v` in a step of its own with no `-run`, out of the derived list, so the item yields to adr-0103-amend-1017 (the logged `os.Remove` errno stays in a green run's log); the Makefile check-target comment "The Windows vet covers the whole module, not only the trees CI's test-windows job runs" is reworded (the job runs every package; the vet still covers what no Windows runner executes).
**Files:** .github/workflows/ci.yml, docs/manual/building.md, .capcom/issues/windows-ci-partial-suite.md, Makefile
**Read first:** `.github/workflows/ci.yml` — test-windows job (every step and its comment), check job actionlint and landlock steps; `scripts/test-shards.sh` — TEST_TIMEOUT, HEAVY_PKGS, the parallel-bound comment; `docs/manual/building.md` — Windows-job paragraph (§Testing, "CI's `windows-latest` job runs the tests of eight trees only"); `Makefile` — check target Windows-vet comment; `.capcom/knowledge/decisions/adr-0103/adr-0103-amend-1017.md` — 2026-11-09 amendment; `.capcom/issues/windows-ci-partial-suite.md` — Acceptance
**Tests:** none local; the Windows run after push is the check.
**Acceptance:**
- `make actionlint` exits 0
- `sed -n '/^  test-windows:/,$p' .github/workflows/ci.yml | grep -c -- '-run '` prints 0
- in the same block, `grep -c 'timeout-minutes: 60'` prints 1 and `grep -c 'go list'` prints a non-zero count
- `capcom check` reports no problems
**Commit:** `ci(windows): run every package on the Windows runner`
