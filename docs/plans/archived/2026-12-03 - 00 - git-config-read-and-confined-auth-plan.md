# Plan: git config reads pass the guard; confined git fails fast without GCM

**Goal:** A bare-key `git config` read (and the `get`/`list` subcommands) passes the
dangerous-action guard while repo-local writes of command keys still refuse. A confined
terminal call never waits on Git Credential Manager: git fails at once unless an inherited
askpass program answers, and the result tells the model a login cannot happen inside confinement.
**Date:** 2026-12-03
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** c64666987
**Sources:**
- `.capcom/issues/guard-refuses-config-read.md`, `.capcom/issues/sandbox-git-auth-hangs.md`
- ADR 0049 (`adr-0049-amend-1103`, `-1114`, `-1129`), ADR 0056 (fail-fast, denial stop), ADR 0012, ADR 0108
- `docs/design/confinement-execution-contract.md` §2.2, §7
- `docs/manual/configuration.md` (the `git config` paragraph of the control-plane rule)
**Ratified design calls (owner, 2026-12-03):**
- **GCM fast fail:** a confined child gets a git config override in its environment only (`GIT_CONFIG_COUNT`/`KEY_n`/`VALUE_n`) that drops Git Credential Manager helper entries (`manager`, `manager-core`, any helper whose program base name starts `git-credential-manager`) and keeps every other helper, plus `GIT_TERMINAL_PROMPT=0`.
- **Override scope:** every confined call, so git run from scripts is covered; unconfined calls stay byte-identical to the host.
- **Askpass:** the override leaves GIT_ASKPASS, SSH_ASKPASS and core.askPass untouched (an askpass such as VS Code's can prompt and succeed).
**Standing requirements:**
- skills: coding-standards
- This box is a Raspberry Pi: never `go test` a whole heavy package or a pattern; narrow with `-run`, `GOMEMLIMIT=2GiB`, one test run at a time.
- Test durations go through `internal/testtime`; no fixed deadline in shipped code.
- Any deviation from item text lands as a dated NOTES line under the item.
**Out of scope:**
- `git config edit`/`-e`, `rename-section`/`remove-section` passing the guard (existing gaps, not this issue).
- `-f.git/config` (glued short-option value) in `gitConfigOtherFileOptions`.
- Why GCM's `mktemp` hit `/var/folders/…` instead of the scratch `TMPDIR`.
- apogee's own host-side git actions (ADR 0108).
- A real macOS + GCM run: the owner confirms it by hand after the run.
- An inherited askpass (GIT_ASKPASS, SSH_ASKPASS, core.askPass) that waits inside confinement.

**Regression check (2026-12-03, c64666987):**
- 1: recast (writer decision: dropped-word value, options only before the key, amendment path).
- 2: recast (writer decision: reset every listed helper key, replay all non-GCM pairs in order).
- 3: recast (writer decision: `OverrideApplied` on `SubprocessResult`) and guard folded (seam inside `ConfinementHandoff`, `ResolveProgram`, off-funnel read under `runCtx`, seed stays last, cost).
- 4: guard folded (writer decision: early return stays in `gitTargets`; test named `TestRunsGitNetworkVerb`).
- 5: guard folded (label above the exit-code line, explicit verb fact, timeout needs login text; reads item 3's `OverrideApplied`).
- 6: guard folded (amendment path under `adr-0056/`, reading-order sentence).
- 2 (second check): Approach's per-key reset sentence replaced by its guard's rule (writer decision; Approach and guard now agree).
- 3 (second check): guard folded (reader field on `domain.Confinement`, nil = subprocess's own `os/exec` reader, no package var; journey test blanks askpass, isolates git config, named `TestTerminal_…Credential…`); Goal reworded per the Askpass call.
- plan (second check): owner ratified the Askpass call; Goal reworded, askpass wait added to Out of scope.

## 1. Bare-key git config reads pass the dangerous-action guard — ✅ DONE (2026-12-03)

NOTES (2026-12-03): the tokenizer records dropped words as `simpleCommand.dropped` positions; `operandTargets` now takes the `simpleCommand` and `leaderOperandTargets`/`gitTargets` take a `dropped []int` (the project-config view passes nil — it never reaches git's config reading). The config judgement sees each dropped word as an empty `droppedWord` stand-in, which is never handed to `ValueIsBenign` (an empty value would pass its submodule-update and smtpServer exemptions); a dropped word before the key is passed over, as the view always has.

**What:** Recast at the regression check (2026-12-03).
**Goal:** `git config <key>` with no value word, `git config get <key>` and `git config list`
add no `.git/config` write target; every repo-local write or removal of a command-valued key
(`git config <key> <value>`, `set`, `--add`, `--replace-all`, `--unset`, `unset`) still does.
Fix for `guard-refuses-config-read`.
**Approach (assumed at the header base):** in `internal/security/shellwrites.go`,
`gitConfigWritesCommandKey` treats a matched command key with no following word as a write.
Make it mode-aware: find the first non-option word after `config`; `get`/`list` there (and
only there — `git config credential.helper get` sets the helper to `get`) make the line a read;
`set`/`unset` there make it a write/removal. Skip value-taking options with a separate word
(`-t`/`--type`, `--default`, `--comment`, `--value`, `--blob`) when locating the key. A
matched key with no value word is a write only in removal mode (`--unset`, `--unset-all`,
`unset`) or under `--add`/`--replace-all`; otherwise it is a read. Extends the existing
function; no new module.
**Regression guard.** Apply all three of the reviewer's guards as binding text. (a) The tokenizer records a word it drops (a substitution-only or empty word, endWord's `w == ""` case) on its simpleCommand, and gitConfigWritesCommandKey counts it as a value word, so `git config credential.helper "$(printf /x)"` and `git config credential.helper ""` still name `.git/config` (add those TestWriteTargetsOf rows). (b) Options are skipped only BEFORE the located key; in legacy mode any word after the key, dash-led or not, is its value (add the row `git config core.pager '-x; touch p'` → `.git/config`). (c) Files lists `.capcom/knowledge/decisions/adr-0049/adr-0049-amend-1203.md`.
**Files:** internal/security/shellwrites.go, internal/security/shellwrites_test.go, internal/security/dangerous_test.go, .capcom/knowledge/decisions/adr-0049/adr-0049-amend-1203.md, .capcom/knowledge/decisions/adr-0049.md
**Read first:** internal/security/shellwrites.go — gitConfigWritesCommandKey, gitConfigReadForms, gitConfigRemovalForms, gitTargets, shellTokenizer.endWord, simpleCommand, writeTargetsOf, operandTargets;
internal/security/shellwrites_test.go — TestWriteTargetsOf; internal/security/dangerous_test.go — TestShellWriteViewJudgesWhatTheCommandWrites;
.capcom/knowledge/decisions/adr-0049.md — Status line, reading-order list
**Tests:** rows in `TestWriteTargetsOf` (`git config credential.helper`, `git config get credential.helper`,
`git config list`, `git config credential.helper get` → `.git/config`, `git config set --comment hi credential.helper /x` →
`.git/config`, `git config credential.helper "$(printf /x)"` → `.git/config`, `git config credential.helper ""` →
`.git/config`, `git config core.pager '-x; touch p'` → `.git/config`). Rows in `TestShellWriteViewJudgesWhatTheCommandWrites` driving the default guard with the
observed line `git worktree list; git stash list; git ls-files "docs/handoffs"; (git config credential.helper || true)`
→ `TierNone`, and `git config credential.helper /path/to/prog` → refused by `write-git-control-plane`.
The existing `--unset`/`unset` rows must stay green. Docs: a dated amendment Note
`adr-0049-amend-1203` (`capcom know add --id adr-0049-amend-1203 --parent adr-0049`) stating
bare-key and `get`/`list` reads, named on the record's Status line and reading-order list.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestWriteTargetsOf|TestShellWriteViewJudgesWhatTheCommandWrites' ./internal/security/`
- `capcom know show adr-0049-amend-1203` prints the amendment; `capcom check` reports no problems.
**Closes:** guard-refuses-config-read
**Commit:** `fix(security): let bare-key and get/list git config reads pass the guard`

## 2. Build the GCM-skipping git config override — ✅ DONE (2026-12-03)

NOTES (2026-12-03): besides the pure `CredentialManagerOverride(helpers, environ)`, credhelper.go also exports `CredentialHelperListArgs()` (`config --null --get-regexp ^credential\..*helper$`; git exits 1 on no match) and `ParseCredentialHelpers(output)`, so item 3's host-side reader takes the listing argv and its NUL-separated format from this package instead of restating git config knowledge in internal/subprocess.
NOTES (2026-12-03): an inherited GIT_CONFIG_COUNT that git itself rejects (not a non-negative decimal) yields no override — that git already fails at once, and raising the count would hide the operator's error; an empty count reads as 0, as git does. GCM matching ignores case and reads a quoted program word whole.
NOTES (2026-12-03): added `TestCredentialManagerOverride_GitSkipsOnlyGCM`, which runs the installed git's `git credential fill` over an isolated config (GCM stand-in script between a shell helper and a URL-scoped reset) and checks the override drops only the stand-in, per URL; skipped on Windows or without git.
NOTES (2026-12-03): consequential edit — internal/gitconfigkeys/doc.go: made necessary by the new credhelper.go builder (the package doc lists what the package holds).

**What:** Recast at the regression check (2026-12-03).
**Goal:** a pure function returns the environment entries that make git skip every Git
Credential Manager helper and keep the others, given the effective `credential.*helper`
entries and the inherited environment; it returns nothing when no GCM helper is configured.
**Approach (assumed at the header base):** extends `internal/gitconfigkeys` (owns git config
key knowledge); no new package. Input: ordered `(key, value)` pairs as printed by
`git config --get-regexp '^credential\..*helper$'` (the plain `credential.helper` and every
URL-scoped `credential.<url>.helper`) plus the inherited env. When any GCM value is listed,
emit an empty-value entry once for every distinct credential.*helper key listed, then replay
every listed (key, value) pair in original order minus GCM values (listed empty resets kept). Number entries after any `GIT_CONFIG_COUNT` already in
the env (keep the operator's entries, raise the count). When any entry is emitted, also emit
`GIT_TERMINAL_PROMPT=0`. GCM match: value `manager` or `manager-core`, or a program (first
word, after a leading `!` shell form is ignored — not matched) whose base name starts
`git-credential-manager`.
**Regression guard.** When any GCM value is listed, emit an empty-value entry once for EVERY distinct credential.*helper key listed (plain and URL-scoped), then replay every listed (key, value) pair in its original order minus GCM values (listed empty resets kept), because git keeps one helper list per URL across plain and URL-scoped keys and an empty value clears all of it. Rewrite the "URL-scoped GCM only" test row to expect this, and add a row for the gh setup-git config (global `manager`, `[credential "https://github.com"] helper=` then `helper=!gh auth git-credential`) asserting gh's helper is kept for github.com.
**Files:** internal/gitconfigkeys/credhelper.go, internal/gitconfigkeys/credhelper_test.go
**Read first:** internal/gitconfigkeys/doc.go — package doc (leaf: stdlib only); internal/gitconfigkeys/keys.go — Source, ValueIsBenign;
internal/gitconfigkeys/keys_test.go — table-test style; internal/subprocess/scratchenv.go — ScratchEnv (appended, last-wins)
**Tests:** table test: no helpers → nil; only osxkeychain → nil; GCM global + store → reset,
`store`, prompt off; URL-scoped GCM only (plain `store` + `credential.<url>.helper=manager`) → a reset
for both keys, then `store` replayed, prompt off; gh setup-git config (global `manager`,
`credential.https://github.com.helper=` then `!gh auth git-credential`) → resets for both keys, then the
listed empty value and `!gh auth git-credential` replayed in order, so gh's helper is kept for github.com; operator
`GIT_CONFIG_COUNT=2` → new entries at index 2 and count 2+n; absolute GCM path
`/usr/local/share/gcm-core/git-credential-manager` matched; `!f() { … }; f` not matched.
**Acceptance:**
- `go test -count=1 ./internal/gitconfigkeys/`
- `go vet ./internal/gitconfigkeys/`
**Commit:** `feat(gitconfigkeys): build a git config override that skips Git Credential Manager`

## 3. Apply the override to every confined spawn — ✅ DONE (2026-12-03)

NOTES (2026-12-03): the helper read and override live in a new file, internal/subprocess/credentialoverride.go (credentialManagerOverride, hostGitConfigReader), rather than in subprocess.go, matching scratchenv.go's one-concern file; the seam is `domain.Confinement.ReadGitConfig` of the new type `domain.GitConfigReader` (runs `git <args>` in a dir with an env, returns stdout), so domain stays a leaf and the git argv/format come from gitconfigkeys.
NOTES (2026-12-03): ConfinementHandoff's prepare hook now returns `(overrideApplied bool, err error)`; run records it on SubprocessResult.OverrideApplied, and consolePrepare wraps the hook to drop the bool (console.OpenSpec.Prepare keeps `func(*exec.Cmd) error`).
NOTES (2026-12-03): the helpers are read before Confine from cmd.Dir and cmd.Environ() (no backend touches either); the default reader's stdout is capped at MaxSubprocessOutputBytes (an overrun counts as no read) and gets WaitDelay = platform.ProcessWaitDelay.
NOTES (2026-12-03): consequential edit — internal/subprocess/doc.go: made necessary by subprocess now importing internal/security and internal/gitconfigkeys (the LEAF sentence) and by the new credentialoverride.go (the file map).
NOTES (2026-12-03): the journey test TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager was checked to fail (both subtests hit the 60 s Budget) with the override disabled; it also sets NO_PROXY/no_proxy=127.0.0.1 so an operator proxy cannot intercept the local test remote. Existing TestConfinementHandoff subtests without a stub reader still run the host's real git read (harmless: the seed-last assertions hold either way).

**What:** Recast at the regression check (2026-12-03).
**Goal:** every confined child (terminal and every other confined subprocess tool) starts with
the item-2 override when the operator's effective git config names a GCM helper; an unconfined
child's environment is unchanged; a confined `git ls-remote` against a remote that asks for a
login, with a GCM-named helper that blocks forever, fails at once unless an inherited askpass
program answers, ending in seconds with git's own "could not read Username" failure. Fix for `sandbox-git-auth-hangs` (the hang half).
Depends on item 2.
**Approach (assumed at the header base):** in `internal/subprocess`, the `ConfinementHandoff`
prepare hook already appends `ScratchEnv(box)` after `cmd.Environ()`; append the override
there too. Read the helper entries host-side with the child's own env and working directory
(not the hardened `gitexec` env: GCM is often configured in system scope), through an injected
reader so `internal/subprocess` takes no git dependency it lacks today; a missing `git` or a
failed read yields no override. No timer: the read is a local config read.
**Regression guard.** The override hook reports whether it emitted any entry; item 3 carries that fact on SubprocessResult as `OverrideApplied` (set by the confined spawn path), so item 5 only reads it; item 5 no longer edits internal/subprocess/subprocess.go.
Also binding: the reader sits where `ConfinementHandoff` itself reaches it (a reader on the `domain.Confinement` handle, or `internal/subprocess` running the read via `os/exec`), so `consolePrepare` and `RunHookSubprocess` get it too; it resolves git with `security.ResolveProgram` against the box (as `gitexec.Host.Resolve` does) and runs on `domain.WithoutConfinement(ctx)` or raw `os/exec`, never through the funnel, under `runCtx` (`exec.CommandContext`) — a cancelled or failed read yields no override. The override is appended BEFORE the scratch seed, so the seed stays last. Every confined spawn now starts one extra git process; skip the read when resolution finds no git.
Pinned at the second check: the seam is a reader field on `domain.Confinement`; nil means `internal/subprocess`'s own `os/exec` reader, so the dispatch literals (`syncPermitCtx`, `executeRun`, `executeTool` in internal/agent/dispatch.go) need no edit; tests stub the reader per handle, never by swapping a package var (parallel `TestConfinementHandoff` subtests would race). The terminal journey test sets, via `t.Setenv` (no `t.Parallel`), `GIT_ASKPASS=`, `SSH_ASKPASS=`, `GIT_CONFIG_NOSYSTEM=1` and `GIT_CONFIG_GLOBAL=<its own file naming the sleeping helper>` — git runs an inherited askpass before honouring `GIT_TERMINAL_PROMPT=0` — and is named `TestTerminal_…Credential…` to match the Acceptance filter.
**Files:** internal/domain/confinement.go, internal/subprocess/subprocess.go, internal/subprocess/subprocess_test.go, internal/tools/exec_host.go, internal/tools/terminal_test.go (plus internal/tools/console_open.go, internal/tools/exec_common.go if the seam changes them)
**Read first:** internal/subprocess/subprocess.go — ConfinementHandoff, run, SubprocessResult, SubprocessSpec.Env; internal/subprocess/subprocess_test.go — TestConfinementHandoff, fakeConfiner, TestRunSubprocessConfinedRunSeedsTheScratchEnv; internal/tools/console_open.go — consolePrepare;
internal/security/execsafety.go — ResolveProgram; internal/gitexec/gitexec.go — Host.Resolve, confinementBox; internal/domain/confinement.go — Confinement, WithoutConfinement;
internal/tools/terminal_test.go — hostShellIsPOSIX, fakeConfiner; internal/tools/exec_host.go — execHost, defaultExecHost
**Tests:** subprocess (hermetic, through a stub reader): a confined spawn under `fakeConfiner` sees the override
placed before the scratch seed (`TestConfinementHandoff`'s seed-last assertion stays green) and reports
`OverrideApplied`; a stub reader yielding nothing leaves `OverrideApplied` false; an unconfined
one sees the host env byte-for-byte. terminal (POSIX only, `hostShellIsPOSIX()`; named
`TestTerminal_…Credential…`, `t.Setenv` of the askpass and git-config variables above, no
`t.Parallel`): helper script named `git-credential-manager` in a `t.TempDir()` outside the workspace that sleeps;
a local HTTP server answering 401 with `WWW-Authenticate: Basic`; run `git ls-remote <url>`
and `git ls-remote <url> 2>/dev/null` confined with a long `timeout_seconds`; assert both end
well inside a `testtime.Budget` and neither result says "command timed out".
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Confin|Override' ./internal/subprocess/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestTerminal_.*Credential' ./internal/tools/`
**Commit:** `fix(subprocess): skip Git Credential Manager in confined children so git fails fast`

## 4. Recognise git network verbs in a shell line — ✅ DONE (2026-12-03)

NOTES (2026-12-03): consequential edit — internal/security/doc.go: made necessary by the new gitverbs.go (TestDocMapNamesEveryFile requires every package file in doc.go's file map)
NOTES (2026-12-03): gitGlobalOptions returns the option words (values left out) as well as the rest, so gitTargets keeps its `--help`/`--version` early return as a loop over those options; `remote`/`submodule` take the first non-dash word after them as their subcommand (`git submodule --quiet update` counts); `git --git-dir x fetch` (value as a separate word) is not recognised, the same reading gitTargets already has

**What:**
**Goal:** `internal/security` exports a function that reports whether a shell line runs a git
network verb — `push`, `fetch`, `pull`, `clone`, `ls-remote`, `remote update`,
`submodule update` — in any simple command of the line, through wrappers and assignments.
**Approach (assumed at the header base):** reuse `splitSimpleCommands`, `stripWrappers`,
`stripAssignments` and the `-C <dir>`/`-c <k=v>` skipping `gitTargets` does (extract that
global-option skip into one helper both call; one reason to change). No new package.
**Regression guard.** Item 4's shared global-option helper leaves gitTargets' `--`-prefixed read-verb early return in gitTargets.
Also binding: the table test is named `TestRunsGitNetworkVerb`, so the Acceptance filter `GitNetwork` runs it.
**Files:** internal/security/gitverbs.go, internal/security/gitverbs_test.go, internal/security/shellwrites.go
**Read first:** internal/security/shellwrites.go — gitTargets (the `-C`/`-c` skip and its `--help`/`--version` early return), splitSimpleCommands, stripWrappers, stripAssignments, wrapperLeaders;
internal/security/shellwrites_test.go — TestWriteTargetsOf
**Tests:** table `TestRunsGitNetworkVerb`: `git push`, `cd x && git -C y fetch origin`, `env GIT_TERMINAL_PROMPT=0 git ls-remote o`,
`(git pull || true)`, `git remote update`, `git submodule update --remote` → true; `git status`,
`git remote -v`, `echo git push`, `git log --grep push` → false.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'GitNetwork|TestWriteTargetsOf' ./internal/security/`
**Commit:** `feat(security): recognise git network verbs in a shell line`

## 5. Tell the model a confined git login cannot succeed — ✅ DONE (2026-12-03)

NOTES (2026-12-03): the network-verb fact is a third parameter, `subprocessToolResult(callID, res, ranGitNetworkVerb bool)`: Terminal.Execute passes `security.RunsGitNetworkVerb(args.Command)` (the model's own line, before the fail-fast preamble), python_exec passes false; the seven existing test call sites pass false.
NOTES (2026-12-03): the git label is a third case of the existing denial-label switch (after the stop and likely-denial labels), so a run carrying an OS denial keeps the denial label alone and the result never stacks two confinement labels above the exit-code line; pinned by the "OS denial keeps its own label" row.
NOTES (2026-12-03): the rendering-table test is named TestTerminal_GitLoginLabel (not TestSubprocessToolResult…) so the item's Acceptance command `-run 'TestTerminal_'` exercises its rows; "other failure" lines are matched by prefix (`fatal:`, `error:`, `! [rejected]`) on each output line with leading space trimmed.

**What:**
**Goal:** a confined terminal result whose call had the override applied, exited non-zero or
timed out, and either carries git's login failure text (`could not read Username`,
`terminal prompts disabled`) or names a git network verb with no other `fatal:`/`error:`/
`! [rejected]` line in its output, carries, on its own line directly above the `[exit code N]` line, the label
`[git could not log in to the remote: workspace confinement skips Git Credential Manager, which must write outside the workspace, so a push, pull or fetch that needs a login cannot succeed in a confined call; ask the user to run it outside confinement]`.
Fix for `sandbox-git-auth-hangs` (the message half). Depends on items 3 and 4.
**Approach (assumed at the header base):** `subprocessToolResult` in `internal/tools/terminal.go`
renders the confinement labels from `SubprocessResult`; carry an `OverrideApplied` fact from
item 3's spawn on the result and add the label beside `confinementDenialLabel` in
`internal/tools/exec_common.go`. Pinned text lives in one const.
**Regression guard.** The label sits on its own line directly above the `[exit code N]` line, as
`confinementDenialLabel` does (the TUI's `exitCodeMarker` is end-anchored). The network-verb fact is
carried explicitly (a result field set in `Terminal.Execute` from `args.Command`, or a parameter with
`python_exec` passing false); `OverrideApplied` is read from item 3. On a timeout the label needs git's login-failure text; the verb-only arm applies to a non-zero exit only.
**Files:** internal/tools/terminal.go, internal/tools/exec_common.go, internal/tools/terminal_test.go, internal/tools/python_exec.go
**Read first:** internal/tools/terminal.go — subprocessToolResult, Terminal.Execute; internal/tools/exec_common.go — confinementDenialLabel, confinementDenialStopLabel;
internal/tools/python_exec.go — subprocessToolResult call; internal/tui/toolregistry.go — exitCodeMarker; internal/subprocess/subprocess.go — SubprocessResult;
internal/tools/terminal_test.go — subprocessToolResult rendering rows
**Tests:** rendering-table rows (auth text → label; network verb + empty output → label;
rejected push → no label; override not applied → no label; timed-out network verb with progress
output and no login text → no label; label sits directly above the `[exit code N]` line). Extend item 3's journey test:
both `git ls-remote` runs (stderr visible and `2>/dev/null`) carry the exact label.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestTerminal_' ./internal/tools/`
**Commit:** `fix(tools): explain that a confined git login cannot succeed`

## 6. Document the confined git override — ✅ DONE (2026-12-03)

NOTES (2026-12-03): the contract gets a sentence on the §7 `git` row and a dated "Amended 2026-12-03" blockquote under the 2026-09-15 ScratchEnv note (the existing 2026-12-01 amendment's slot); the manual gets a new paragraph in the Auto/confinement section right after the scratch-dir temp-and-cache paragraph, which is the manual's confined-environment statement (the `git config` guard paragraph is about the dangerous-action guard, not the confined environment, so it is unchanged).
NOTES (2026-12-03): the "inherits the operator's environment" sweep found one confined-adjacent line, the contract's dated 2026-08-13 PATH-scoping amendment ("`terminal` and `python_exec` inherit the operator's environment whole"); left as written, as a point-in-time record that already predates the scratch seed, with the 2026-12-03 blockquote stating the current confined environment. adr-0056-decision.md's 2026-09-15 note still holds as written ("an unconfined run's environment stays byte-identical") and is amended through the Status line and the new Note, not edited.

**What:**
**Goal:** the confinement contract, ADR 0056 and the user manual state that confined children
skip Git Credential Manager (other helpers kept), why, and the label the model sees.
Depends on item 5.
**Approach (assumed at the header base):** `docs/design/confinement-execution-contract.md` §7
(the `git` row and the ScratchEnv note: unconfined stays byte-identical, confined gains the
override); a dated amendment Note `adr-0056-amend-1203` named on ADR 0056's Status line and
reading order; the confinement section of `docs/manual/` that lists what a confined call can
and cannot do (find it with `grep -rln 'confine' docs/manual/`). Every doc line claiming a
confined child inherits the operator's environment unchanged gets the exception
(`grep -rn 'inherit' docs/design/confinement-execution-contract.md docs/manual/`).
**Regression guard.** The amendment Note lives at `.capcom/knowledge/decisions/adr-0056/adr-0056-amend-1203.md`
(where `capcom know add --parent adr-0056` writes), and is named both on ADR 0056's Status line and in the
reading-order sentence of `adr-0056.md` ("…then `adr-0056-amend-1103` and `adr-0056-amend-1128`").
**Files:** docs/design/confinement-execution-contract.md, docs/manual/configuration.md, .capcom/knowledge/decisions/adr-0056.md, .capcom/knowledge/decisions/adr-0056/adr-0056-amend-1203.md
**Read first:** docs/design/confinement-execution-contract.md — §7 git row, "Implemented 2026-09-15" ScratchEnv note; .capcom/knowledge/decisions/adr-0056.md — Status line, reading order;
.capcom/knowledge/decisions/adr-0056/adr-0056-decision.md — 2026-09-15 scratch-env note; docs/manual/configuration.md — confine-to-workspace section (git config paragraph)
**Tests:** docs only; run the repo's doc drift tests for the touched pages.
**Acceptance:**
- `capcom know show adr-0056-amend-1203` prints the amendment; `capcom check` reports no problems.
- `grep -n 'Git Credential Manager' docs/design/confinement-execution-contract.md docs/manual/configuration.md` finds the new text in both.
**Closes:** sandbox-git-auth-hangs
**Commit:** `docs(confinement): record that confined children skip Git Credential Manager`
