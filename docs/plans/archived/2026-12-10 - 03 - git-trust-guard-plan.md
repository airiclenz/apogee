# Git config reads and the Escalation trust guard — plan

**Goal:** Every confined spawn's host-side git config read goes through one gitexec-backed reader the Agent binds when it builds the Confinement handle, and the repo-local config is listed by one function. The Escalation trust guard reads the repository the escalated git call will really use (the tool's own workdir root, inherited `GIT_DIR` variables), fires on any escalated git line (aliases included) and reads cmd lines on Windows. `instaweb.modulepath` is judged like `instaweb.httpd`.
**Date:** 2026-12-10
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** fb98ab1bd
**Sources:** `docs/reviews/architecture-review-2026-12-10.html` (cards 2, 10; suspected defects 6–8); `capcom know show adr-0113-decision` (D8); `capcom know show "ADR 0012"`; `capcom know show adr-0012-amend-1118`; `capcom know show "ADR 0031"`; `docs/manual/configuration.md` (escalation trust check paragraph)

**Regression check (2026-12-10, fb98ab1bd):**
- 1: guard folded
- 2: guard folded (writer decision + report guard)
- 3: guard folded
- 4: guard folded (writer decision + report guards); supersedes adr-0056-amend-1203's "nil is `subprocess`'s own `os/exec` reader" by a new dated amendment
- 5: guard folded
- 6: guard folded
- 7: guard folded
- 8: recast (writer decision)
- 9: guard folded
- 8 (re-check round): recast (writer decision: union + cmd moves); Goal move list rewritten, doc.go added to Files, `root` set on non-POSIX ruleTerminal rows

**Ratified design calls** (owner, 2026-12-10):
- **Probe rule:** the command-config probe keeps its lenient rule after the merge — a failed listing is skipped and passes, as today; only the trust read fails closed.
- **Reader seam:** the Agent builds every Confinement handle in one place and binds a gitexec-backed reader; a nil `ReadGitConfig` means "no read"; `hostGitConfigReader` is deleted.
- **Inherited GIT_DIR:** the guard's read follows `GIT_DIR`, `GIT_WORK_TREE`, `GIT_COMMON_DIR` from the environment the escalated run inherits.
- **Aliases:** the trust read runs for every escalated line that runs git at all, not only a network verb (amends ADR 0113 D8).
- **Windows:** on a non-POSIX shell the guard normalises the cmd line and judges it (see item 8); no cmd tokenizer.
- **instaweb.modulepath:** judged — moves from `Exempt` to the write-view keys like `instaweb.httpd`.
- **Item 8 cmd reading: union + cmd moves.** On a non-POSIX terminal the guard judges the line by the union of today's POSIX reading and the cmd reading (runsGit = cmdRunsGit || security.RunsGit(line); elsewhere = cmdElsewhere || security.RunsGitElsewhere(line)); the cmd reading's word stripping, git markers and move words are item 8's Goal.

**Standing requirements:**
- skills: coding-standards
- Tests run narrowed: one package, `-run` filtered for `internal/agent` and `internal/tools`; never a multi-package `go test`.
- Any authorized deviation from item text lands as a dated NOTES line under the item.

**Out of scope:**
- `allowRulesCovering` (internal/agent/dispatch.go) also uses `a.cfg.WorkspaceDir` as the `AllowSite` root — same divergence as item 5, not changed here.
- `sandbox-git-auth-hangs` (owner's macOS hand check), `delegation-notice-debounce-shrunk`.
- The confined login label and `RunsGitNetworkVerb`'s other callers (ADR 0113 D9) — unchanged.

## 1. One repo-local config listing — ✅ DONE (2026-12-10)

NOTES (2026-12-10): `listRepoLocal` takes no files/top parameters (it uses neither); both callers call `configFiles` first themselves, and `repoLocalCommandConfig` still fingerprints the scope files before it lists. The single scope list is the exported `RepoLocalScopes` (`"local"`, `"worktree"`), replacing `FilterConfigScopes` and `repoLocalScopes`; the probe-memo test reads the new name.
NOTES (2026-12-10): `RepoLocalConfig` now runs the `--worktree` listing even after a failed `--local` one (the plan's regression guard); it still returns the `--local` exit error, but where the `--worktree` listing then times out or fails to launch, that incomplete-probe error is returned instead. Both fail closed.

**What:**
**Goal:** `internal/gitexec` runs `git config --<scope> --includes --show-origin --list -z` over the repo-local scopes in exactly one function with one scope list; `RepoLocalConfig` keeps its fail-closed rules and worktree dedupe, and the command-config probe keeps its lenient rule (a non-zero listing is skipped and passes).
**Approach (assumed at the header base):** Extract a private listing (`listRepoLocal`) from `RepoLocalConfig` returning the entries plus a fail-closed error; `RepoLocalConfig` becomes a thin wrapper. `repoLocalCommandConfig` calls the same listing and, on its error, behaves as today (skip, pass); its own fingerprints, memo and `errIncompleteProbe` handling stay. `FilterConfigScopes` and `repoLocalScopes` collapse to one list (keep the exported name the test at `gitexec_test.go` reads, or update that test). Pure refactor: no behaviour change on either path.
**Regression guard.** `listRepoLocal` lists every scope whatever an earlier one exited, returning the entries plus per-scope exit failures; `RepoLocalConfig` turns the first failure (bar the no-file `--worktree` case) into its `exitError`, so the probe still lists `--worktree` after a failed `--local`. probeGit errors (launch, `errIncompleteProbe`) come back as a separate error the probe returns unchanged — only a non-zero EXIT is the probe's skip-and-pass. `listRepoLocal` takes `configFiles`' files and top as inputs; `repoLocalCommandConfig` keeps calling `configFiles` and fingerprinting BEFORE it lists. `RepoLocalEntry.Scope` stays `"local"`/`"worktree"` and the `exitError` subcommand stays `"config --<scope>"` byte-for-byte (they reach the escalation refusal label and `escalationReadFailedFormat`).
**Files:** internal/gitexec/gitexec.go, internal/gitexec/gitexec_test.go
**Read first:** internal/gitexec/gitexec.go — RepoLocalConfig, repoLocalCommandConfig, configFiles, probeGit, FilterConfigScopes, repoLocalScopes, worktreeConfigExists; internal/gitexec/gitexec_test.go — TestHost_CapturePassesAWorktreeListingThatExits128, TestHost_RefusesAnIncompleteCommandConfigProbe
**Tests:** existing `TestRepoLocalConfig_*` and probe tests pass unchanged, including `TestHost_CapturePassesAWorktreeListingThatExits128`, `TestHost_RefusesAnIncompleteCommandConfigProbe` and `TestIncompleteIsNotARefusal`; add a probe test where `--local` exits non-zero and the capture still passes and a `--worktree` filter key is still refused.
**Acceptance:** `go build ./... && go test -race -count=1 ./internal/gitexec/`; `grep -n -- '--show-origin' internal/gitexec/gitexec.go | grep -v '^[0-9]*:[[:space:]]*//'` prints exactly one line.
**Closes:** repo-config-listed-twice
**Commit:** `refactor(gitexec): list the repository's own config in one place`

## 2. gitexec reader for a confined child's git config — ✅ DONE (2026-12-10)

NOTES (2026-12-10): consequential edit — internal/subprocess/credentialoverride.go: made necessary by exporting CappedBuffer.overran as Overran (hostGitConfigReader's call site renamed; nothing else changed there)
NOTES (2026-12-10): no CHANGELOG entry — the new Host.ChildConfigReader has no caller until item 3 binds it, so nothing user-visible changes in this item

**What:**
**Goal:** `gitexec.Host` offers a method that returns a `domain.GitConfigReader` for a given `domain.ConfinementBox`: it resolves git with the Host's own `Look` and the box (as `Host.Resolve` fences it), runs it directly through `os/exec` with the caller's `environ` as the whole environment (never `runSpec`, whose `SafeEnv` and `GIT_CONFIG_NOSYSTEM` hide system-scope Git Credential Manager), and treats an output over `subprocess.MaxSubprocessOutputBytes` as no read.
**Approach (assumed at the header base):** New method (e.g. `ChildConfigReader(box)`) in a new file `internal/gitexec/childconfig.go`, porting `subprocess.hostGitConfigReader`'s body with `security.ResolveProgram(h.Look, "git", box.WorkspaceRoot, &box)`; `cmd.WaitDelay = platform.ProcessWaitDelay`; capped with `subprocess.CappedBuffer`. Nothing calls it yet (item 3 binds it).
**Regression guard.** export subprocess.CappedBuffer's overrun check (e.g. `Overran()`) as part of item 2 and add internal/subprocess/ (the CappedBuffer file) to its Files
Also: `internal/gitexec/doc.go` names the child-config reader as the package's one deliberate unhardened, un-Spawned read (host-side, never the model's command) and lists `childconfig.go`; this amends doc.go:1-4's "none of them can spawn a git that misses a hardening measure" claim.
**Files:** internal/gitexec/childconfig.go, internal/gitexec/childconfig_test.go, internal/gitexec/doc.go, internal/subprocess/subprocess.go
**Read first:** internal/subprocess/credentialoverride.go — hostGitConfigReader; internal/subprocess/subprocess.go — CappedBuffer, overran, MaxSubprocessOutputBytes; internal/gitexec/gitexec.go — Host, LookFunc, Resolve; internal/security/execsafety.go — ResolveProgram; internal/domain/confinement.go — GitConfigReader; internal/gitexec/gitexec_test.go — posixScriptHost, writeFakeGit
**Tests:** with a fake `Look` resolving to a script git, the reader passes `environ` verbatim (an env var the hardened env would drop reaches the child), runs in `dir`, returns stdout; a refused resolution and a non-zero exit return an error; an overrun returns an error.
**Acceptance:** `go build ./... && go test -race -count=1 ./internal/gitexec/`
**Commit:** `feat(gitexec): read a confined child's git config through the Host`

## 3. The Agent builds every Confinement handle in one place — ✅ DONE (2026-12-10)

NOTES (2026-12-10): consequential edit — internal/domain/confinement.go: made necessary by binding ReadGitConfig in a.confinement (the field comment said nil is "what every production handle carries")

Depends on item 2.

**What:**
**Goal:** Every `domain.Confinement` the Agent produces comes from one constructor that sets `Confiner`, `Box` and `ReadGitConfig` (bound to the Agent's `gitHost` via item 2's method); no other production site builds a handle.
**Approach (assumed at the header base):** Add a private `a.confinement(box)` in `internal/agent/dispatch.go` and use it at the three literal sites: `syncPermitCtx`, `executeRun` (when `verdict.confineChildren`) and `executeTool` (Confine path). Production behaviour is unchanged (the bound reader does what the nil fallback did).
**Regression guard.** The constructor takes the Confiner too — `a.confinement(confiner domain.Confiner, box domain.ConfinementBox)` — with `syncPermitCtx` passing `cfg.Confiner` (the caller's cfg, never the live `a.cfg` a Rebind writes; syncexec.go) and the other two sites `a.cfg.Confiner`.
**Files:** internal/agent/dispatch.go, internal/agent/confinement_handle_test.go
**Read first:** internal/agent/dispatch.go — syncPermitCtx, executeRun, executeTool, confinementBoxOf; internal/agent/syncexec.go — runSyncArgv, RunProjectReaction; internal/agent/construct.go — gitHost; internal/agent/treesnapshot_test.go — withEngineGit
**Tests:** a test with a stub `gitHost` (`withEngineGit`) proves a handle reaching a tool via each of the three paths carries a non-nil `ReadGitConfig`: the test invokes each captured handle's `ReadGitConfig` and asserts the stub `Look` ran during that call (count before/after, or a script git whose marker output the read returns) — the tree snapshotter shares that host, so a bare non-zero `Look` count proves nothing.
**Acceptance:** `go build ./... && go test -race -count=1 -run 'Confinement|Confine' ./internal/agent/`; `grep -n "domain.Confinement{" internal/agent/*.go | grep -v _test.go` lists only the constructor.
**Closes:** git-config-reader-duplicated
**Commit:** `refactor(agent): build every Confinement handle in one place with the Host's git reader`

## 4. A handle without a reader reads no git config — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the new ADR amendment is `adr-0056-amend-1210b` (`adr-0056-amend-1210` already exists from earlier today), named on adr-0056's Status line and reading-order list.
NOTES (2026-12-10): no CHANGELOG entry — every production handle already binds the gitexec reader (item 3), so no user-visible behaviour changes; subprocess no longer imports internal/security.

Depends on item 3.

**What:**
**Goal:** In `internal/subprocess`, a Confinement handle with a nil `ReadGitConfig` runs no host git config read and adds no credential override; `hostGitConfigReader` no longer exists; no test's spawn environment depends on the host's credential helpers.
**Approach (assumed at the header base):** `credentialManagerOverride` returns nil on a nil reader; delete `hostGitConfigReader`; rewrite the `domain.Confinement.ReadGitConfig` doc comment (nil = no read; production handles are built by the Agent with the gitexec reader). `TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager` (internal/tools/terminal_test.go), which steers the real host read with `GIT_CONFIG_GLOBAL`, sets `ReadGitConfig` to `gitexec.OS().ChildConfigReader(box)` explicitly. Prose guard: every comment stating that nil means the os/exec/host reader (`grep -rn "hostGitConfigReader\|ReadGitConfig" internal/`) is updated.
**Regression guard.** item 4 also updates internal/subprocess/doc.go wherever it says the package imports or uses internal/security for the git read, and adds that path to its Files
Also: the prose guard covers every text stating that subprocess reads git config itself on a nil reader or imports security for it, over `internal/`, `docs/design` and `.capcom/knowledge`: fix `docs/design/confinement-execution-contract.md` (≈1452) and add a dated `adr-0056-amend-MMDD` superseding `adr-0056-amend-1203`'s "nil is `subprocess`'s own `os/exec` reader", named on adr-0056's Status line and reading-order list.
**Files:** internal/subprocess/credentialoverride.go, internal/domain/confinement.go, internal/subprocess/subprocess_test.go, internal/tools/terminal_test.go, internal/subprocess/doc.go, docs/design/confinement-execution-contract.md, .capcom/knowledge/decisions/adr-0056.md, .capcom/knowledge/decisions/adr-0056/
**Read first:** internal/subprocess/credentialoverride.go — credentialManagerOverride, hostGitConfigReader; internal/subprocess/subprocess.go — ConfinementHandoff prepare; internal/domain/confinement.go — Confinement.ReadGitConfig, GitConfigReader; internal/subprocess/subprocess_test.go — stubGitConfigReader, TestRunSubprocessConfinedRunReportsTheCredentialOverride; internal/tools/terminal_test.go — TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager; internal/subprocess/doc.go
**Tests:** new subprocess test, named for the Goal's last clause (no spawn environment depends on the host's credential helpers): `t.Setenv` `GIT_CONFIG_GLOBAL` at a file naming helper `manager` and `GIT_CONFIG_NOSYSTEM=1` (no `t.Parallel`), `cmd.Env` left nil or carrying both, skipped without git on PATH; a confined spawn with a nil reader has a `cmd.Env` identical to the same spawn with an empty global config.
**Acceptance:** `go build ./... && go test -race -count=1 ./internal/subprocess/ && go test -race -count=1 -run 'TestTerminal_Confined' ./internal/tools/ && capcom check`; `! grep -rn hostGitConfigReader internal/`
**Closes:** confined-test-host-gitconfig
**Commit:** `refactor(subprocess): a handle with no git config reader reads nothing`

## 5. The trust guard reads the workdir the terminal tool resolves — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the empty-root refusal sits in both places — `(*tools.Terminal).EscalationWorkdir` refuses a rootless tool ("no workspace root is set"), and the guard's `escalationWorkdir` refuses any resolution that comes back "" (the same error, `errNoWorkspaceRoot`), so a tool double or future implementation cannot make the guard read the process's cwd; the WorkspaceDir fallback for a tool without the interface moved into `workspaceWorkdir`.

**What:**
**Goal:** The Escalation trust guard reads the repository at the directory the terminal tool itself resolves the call's `workdir` to (against the tool's own root); when the Agent's `WorkspaceDir` and the tool's root differ, the guard reads the tool's.
**Approach (assumed at the header base):** Add an optional interface the guard looks up on the call's tool (`a.lookupTool(call.Tool)`, as `posixShellReporter` is looked up in `allowRulesCovering`), e.g. `escalationTarget` with `EscalationWorkdir(workdir string) (string, error)` implemented by `*tools.Terminal` via `resolveWorkdirInRoot(workdir, t.root)`. `escalationWorkdir` in `internal/agent/escalationguard.go` uses it; a tool without the interface keeps the `a.cfg.WorkspaceDir` path. Update the `ruleTerminal` double (dispatch_test.go) to implement it.
**Regression guard.** `ruleTerminal` gains a `root string` field, set to the workspace root at every `escalationguard_test.go` construction (both `TestEscalationTrustGuard` and `TestEscalationTrustGuardRefusesAReadPastItsBudget`), so the guard never reads `""` (the test process's cwd). `EscalationWorkdir` (or the guard) still refuses when the resolved root is empty — today's fail-closed "no workspace root is set"; `resolveWorkdirInRoot("", "")` alone returns `("", nil)`.
**Files:** internal/tools/terminal.go, internal/tools/terminal_test.go, internal/agent/escalationguard.go, internal/agent/escalationguard_test.go, internal/agent/dispatch_test.go
**Read first:** internal/agent/escalationguard.go — escalationWorkdir, escalationTrustCheck, refuseUntrustedEscalation; internal/agent/dispatch.go — lookupTool, posixShellReporter; internal/tools/terminal.go — Terminal.Execute, Terminal.POSIXShell; internal/tools/exec_common.go — resolveWorkdirInRoot; internal/agent/dispatch_test.go — ruleTerminal, autoConfigWS; internal/agent/escalationguard_test.go — TestEscalationTrustGuard
**Tests:** guard test where the tool's root is a repo with a trust key and `cfg.WorkspaceDir` is a clean repo (and vice versa): the refusal follows the tool's root; a guard row with an empty tool root stays refused ("no workspace root is set"); both existing `escalationguard_test.go` `ruleTerminal` sites set `root`; terminal test for `EscalationWorkdir` matching the resolution `Execute` uses.
**Acceptance:** `go build ./... && go test -race -count=1 -run 'Escalation' ./internal/agent/ && go test -race -count=1 -run 'TestTerminal' ./internal/tools/`
**Closes:** escalation-guard-workdir-root
**Commit:** `fix(agent): the escalation trust guard reads the workdir the terminal resolves`

## 6. The trust guard follows an inherited GIT_DIR — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the tool interface is extended by a second method rather than a widened return — `escalationTarget` now carries `EscalationGitEnv() []string` beside `EscalationWorkdir` (exported filter `security.GitRepositoryEnv`, case-insensitive, entries passed on verbatim); a tool that states no target falls back to the filtered `os.Environ()`, the environment a child inherits by default.
NOTES (2026-12-10): the guard test adds a third case beyond the plan's two — a clean `GIT_DIR` repository over a risky workdir reaches the gate — which shows the read follows `GIT_DIR` instead of adding to the workdir read; the mixed-case `Git_Dir` filtering is pinned in the terminal test (`TestTerminal_EscalationGitEnvStatesTheRunsGitRepositoryVariables`, POSIX only), since on POSIX git itself ignores a mixed-case name and a guard-level case could not tell filtering apart.

Depends on item 5.

**What:**
**Goal:** When the environment an escalated terminal run inherits sets `GIT_DIR`, `GIT_WORK_TREE` or `GIT_COMMON_DIR`, the guard's config read carries the same values and therefore lists the repository git will use; a repo-local transport-trust key there refuses the call.
**Approach (assumed at the header base):** Extend item 5's tool interface to also return the git repository variables of the env the escalated child gets (the terminal's `subprocessEnvScopedPath` source, filtered to the three names — export or reuse `security.gitRepositoryVariables`). `readRepoLocalConfig` passes them as `RepoLocalConfig`'s `env` (confirm they survive `runSpec`'s env build; relative values resolve against the same dir). The `GIT_DIR=` written on the model's line stays refused by `RunsGitElsewhere`.
**Regression guard.** The three names match case-insensitively (a Windows `Git_Dir=` counts), as gitexec's `redirectsGitDir` already compares. The manual (configuration.md, escalation trust check paragraph), the contract doc (escalation trust guard paragraph) and `escalationMovesMessage` state that the read follows the run's inherited `GIT_DIR`/`GIT_WORK_TREE`/`GIT_COMMON_DIR`, not only the call's workdir. Tests build both repos (`mustGit`/`newGitWorkspace` inherit the process env) BEFORE `t.Setenv`, in a top-level test with no `t.Parallel`.
**Files:** internal/tools/terminal.go, internal/tools/terminal_test.go, internal/agent/escalationguard.go, internal/agent/escalationguard_test.go, internal/agent/dispatch_test.go, internal/security/gitverbs.go, docs/manual/configuration.md, docs/design/confinement-execution-contract.md
**Read first:** internal/tools/exec_host.go — subprocessEnvScopedPath; internal/tools/exec_common.go — subprocessEnv, scrubRuleAnsweredEnv; internal/security/gitverbs.go — gitRepositoryVariables, lineMovesEveryCommand; internal/gitexec/gitexec.go — RepoLocalConfig, runSpec, configFiles, redirectsGitDir; internal/agent/escalationguard.go — readRepoLocalConfig, escalationTrustCheck; internal/agent/treesnapshot_test.go — mustGit, newGitWorkspace
**Tests:** guard test (top-level, no `t.Parallel`; both repos built before `t.Setenv("GIT_DIR", …)`) where the workdir repo is clean and the `GIT_DIR` repo sets `http.proxy`: refused with the note naming the key; same with a clean `GIT_DIR` repo: asked; a mixed-case `Git_Dir` is filtered like `GIT_DIR`. Bite check: fails on the pre-item tree.
**Acceptance:** `go build ./... && go test -race -count=1 -run 'Escalation' ./internal/agent/ && go test -race -count=1 -run 'TestTerminal' ./internal/tools/ && go test -race -count=1 ./internal/security/`
**Closes:** escalation-guard-inherited-gitdir
**Commit:** `fix(agent): the escalation trust guard reads the repository an inherited GIT_DIR names`

## 7. The trust guard checks every escalated git line — ✅ DONE (2026-12-10)

NOTES (2026-12-10): consequential edit — internal/agent/dispatch.go: made necessary by the trigger change (two comments said "an escalated git network call/line" meets the guard; now "git call/line").
NOTES (2026-12-10): consequential edit — internal/security/doc.go: made necessary by adding security.RunsGit (the package doc enumerates gitverbs.go's questions; one sentence names RunsGit as the guard's trigger).
NOTES (2026-12-10): escalationReadFailedFormat's model-facing text "an escalated git network command runs only after that check passes" now reads "an escalated git command …", since the read now precedes any escalated git line; no test asserted the old words.
NOTES (2026-12-10): the existing row "an escalation that runs no network verb is not examined" (`cd sub && git status`) became two rows — that line now expects the moves refusal, and a new `ls` row keeps "not examined"; guard rows added for the alias (`git x` with `alias.x = push` + proxy → refused), `git status` clean → asked, `git status` + proxy → refused. Bite check: reverting the trigger to RunsGitNetworkVerb fails the alias, `git status` + proxy and `cd sub && git status` rows.
NOTES (2026-12-10): adr-0113 D8's own text also still says the guard reads "the repository at the call's `workdir` only", which item 6 (inherited GIT_DIR) made incomplete without an amendment; this item's amendment covers only the trigger, so that sentence is left for the owner.

Depends on item 6.

**What:**
**Goal:** Before any escalated terminal call whose line runs git at all (any simple command whose stripped first word has base name `git`), the guard applies the `RunsGitElsewhere` refusal and the repo-local trust read; a repo-local `alias.x = push` plus `http.proxy` refuses `git x`. ADR 0113 D8 and the manual say "a line that runs git", not "a git network verb".
**Approach (assumed at the header base):** Add `security.RunsGit(command string) bool` beside `RunsGitNetworkVerb` in `internal/security/gitverbs.go`, reusing `splitSimpleCommands` + `stripWrappers(lenientStrip)`; `refuseUntrustedEscalation` calls it in place of `RunsGitNetworkVerb`. Add `adr-0113-amend-MMDD` (dated the day it lands, `capcom know add --id … --parent adr-0113 --title …`), naming it on adr-0113's Status line and reading-order list. Prose guard: every sentence in `docs/manual/` and code comments stating the check fires on a git network command/verb before an escalation (`grep -rn -i "network command\|network verb" docs/manual internal/agent`) is updated; the confined-call login label's wording is not.
**Regression guard.** The prose guard covers every doc and comment outside `archived/` and `docs/plans/` (`grep -rn -i "network verb\|network command\|git network$" docs internal --exclude-dir=archived --exclude-dir=plans`), including `docs/design/confinement-execution-contract.md` and `internal/agent/doc.go`; the login label and `RunsGitNetworkVerb`'s other callers keep theirs. The Goal's last sentence is an outcome: after the item the adr-0113 amendment and the manual state the check fires on any escalated git line (adr-0113 D8 and configuration.md say "network verb/command" today, superseded by the amendment).
**Files:** internal/security/gitverbs.go, internal/security/gitverbs_test.go, internal/agent/escalationguard.go, internal/agent/escalationguard_test.go, internal/agent/doc.go, docs/manual/configuration.md, docs/design/confinement-execution-contract.md, .capcom/knowledge/decisions/adr-0113.md, .capcom/knowledge/decisions/adr-0113/
**Read first:** internal/security/gitverbs.go — RunsGitNetworkVerb, RunsGitElsewhere, gitCommandMoves; internal/agent/escalationguard.go — refuseUntrustedEscalation, escalationReadFailedFormat; internal/agent/escalationguard_test.go — TestEscalationTrustGuard; docs/manual/configuration.md — escalated git trust check paragraph; docs/design/confinement-execution-contract.md — escalation trust guard paragraph; internal/agent/doc.go — escalationguard.go paragraph; .capcom/knowledge/decisions/adr-0113/adr-0113-decision.md — decision 8
**Tests:** `RunsGit` table (plain, wrapped, `env … git`, `/usr/bin/git`, non-git); guard rows: `git x` with a repo-local network alias and proxy → refused; `git status` in a clean repo → asked; `git status` with a proxy → refused. The existing row "an escalation that runs no network verb is not examined" (`cd sub && git status`) now expects the moves refusal (or becomes a non-git line such as `ls` for "not examined"), and the `TestEscalationTrustGuard` doc comment follows.
**Acceptance:** `go build ./... && go test -race -count=1 ./internal/security/ && go test -race -count=1 -run 'Escalation' ./internal/agent/ && capcom check`; `grep -n -i "network verb\|network command" docs/manual/configuration.md` finds no sentence saying the escalation trust check fires only on a network verb/command.
**Closes:** escalation-guard-misses-aliases
**Commit:** `fix(agent): the escalation trust guard checks every escalated git line`

## 8. The trust guard reads a cmd line on Windows — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the union lives inside the helper, not the guard: security.CmdLineRunsGit itself ORs its cmd reading with RunsGit/RunsGitElsewhere (the item's helper table expects `env --chdir=x git push` elsewhere and `;git push` git from the helper), and the guard's new escalationGitReading calls it when the tool's posixShellReporter reports false. A tool that states no shell keeps the POSIX reading, as before.
NOTES (2026-12-10): the cmd move check applies to a line that runs git by the union (runsGit), not only by the cmd reading, so a cmd move never escapes on a line only the POSIX reading calls git. The glue rule (`.` `\` `/`) applies to pushd/popd as well as cd/chdir; `/D…` counts anywhere after a `start` word on the line.
NOTES (2026-12-10): TestEscalationTrustGuard gained a `cmdShell` column (inverse of isPOSIX, so existing rows stay POSIX) — root is set to the workspace root for every row; rows added: cmd `g^it push` + proxy → refused, clean → asked, cmd `cd..&git push` → moves refusal, and POSIX `g^it push` + proxy → not examined (bite check that the shell decides the reading).
NOTES (2026-12-10): consequential edit — docs/manual/configuration.md: made necessary by the guard reading cmd lines on Windows (user-facing; one sentence after "The check reads the model's command line only").
NOTES (2026-12-10): consequential edit — docs/design/confinement-execution-contract.md: made necessary by the guard's trigger now also being security.CmdLineRunsGit on a non-POSIX terminal.

Depends on item 7.

**What:** Recast at the regression check (2026-12-10).
**Goal:** On a terminal whose shell is not POSIX, the guard judges the line by the union of today's POSIX reading and a cmd reading: runsGit = cmdRunsGit || security.RunsGit(line); elsewhere = cmdElsewhere || security.RunsGitElsewhere(line). The cmd reading removes carets and double quotes, splits words on whitespace and `&`, `|`, `(`, `)`, and strips a leading `;` `,` `=` `@` from each word; it runs git when any word's base name (`/` or `\` separators, case-insensitive, `.exe` stripped) is `git`, or when any word contains cmd substring expansion (`%…:~`). Its move words are: directoryBuiltins plus the cmd builtins `cd` and `chdir` (case-folded), also when glued to `.` `\` or `/` (`cd..`, `cd\o`); a bare drive word `X:`; `/D…` after `start`; gitRepositoryOptions (-C, --git-dir, --work-tree, --bare, with or without `=`, case-sensitive); a word equal to or starting `NAME=` for GIT_DIR/GIT_WORK_TREE/GIT_COMMON_DIR (case-insensitive). A git line with a move word is refused as running git elsewhere; otherwise it gets the trust read. POSIX lines are unchanged.
**Approach (assumed at the header base):** A new exported helper in `internal/security` (new file `cmdline_git.go`, OS-agnostic) returning `(runsGit, elsewhere bool)`; when the tool's `posixShellReporter` reports false the guard ORs its answers with `security.RunsGit` / `security.RunsGitElsewhere`.
**Regression guard.** Ratified (owner, 2026-12-10): union + cmd moves. The union means the cmd reading never refuses less than today's POSIX reading: `;git push` stays a git line and Git for Windows `env --chdir=x git push` stays elsewhere. directoryBuiltins and gitRepositoryOptions are shared, not restated; directoryBuiltins holds only pushd/popd, so `cd` and `chdir` are added by the cmd reading itself. Only the builtins and variable names fold case; `git -c k=v push` is not elsewhere. internal/security/doc.go names `cmdline_git.go` and its helper beside the gitverbs.go RunsGitElsewhere paragraph, for TestDocMapNamesEveryFile.
**Files:** internal/security/cmdline_git.go, internal/security/cmdline_git_test.go, internal/security/doc.go, internal/agent/escalationguard.go, internal/agent/escalationguard_test.go
**Read first:** internal/agent/escalationguard.go — refuseUntrustedEscalation; internal/security/gitverbs.go — RunsGitElsewhere, gitRepositoryOptions, directoryBuiltins; internal/agent/dispatch.go — posixShellReporter;
   internal/security/doc.go — gitverbs.go paragraph; internal/agent/escalationguard_test.go — TestEscalationTrustGuard; internal/agent/dispatch_test.go — ruleTerminal
**Tests:** helper table: `g^it push`, `"git" push`, `git.exe fetch`, `C:\Program Files\Git\cmd\git.exe push`, `cd x & git push` (elsewhere), `git -C x push` (elsewhere), `set GIT_DIR=x & git push` (elsewhere), `git --bare push` (elsewhere), `popd & git push` (elsewhere), `git -c http.sslVerify=true push` (not elsewhere), `;git push` (git), `env --chdir=x git push` (elsewhere), `cd..&git push` (elsewhere), `D: & git push` (elsewhere), `g%PATH:~0,0%it push` (git), `dir` (no git); guard rows on a non-POSIX terminal (any OS): `g^it push` with a repo-local proxy → refused; in a clean repo → asked. Every new `ruleTerminal{isPOSIX:false, …}` sets `root` to the workspace root, as item 5 requires (simplest: an isPOSIX column in TestEscalationTrustGuard's table).
**Acceptance:** `go build ./... && GOOS=windows go build ./... && go test -race -count=1 ./internal/security/ && go test -race -count=1 -run 'Escalation' ./internal/agent/`
**Closes:** escalation-guard-windows-tokenizer
**Commit:** `fix(agent): the escalation trust guard reads a cmd line on Windows`

## 9. instaweb.modulepath is judged — ✅ DONE (2026-12-10)

**What:**
**Goal:** `instaweb.modulepath` is a write-view key judged like `instaweb.httpd` (same row shape, porcelain-only); a terminal `git config instaweb.modulepath …` is refused like `instaweb.httpd`; it is no longer in `Exempt`.
**Approach (assumed at the header base):** Move the row in `internal/gitconfigkeys/keys.go` from `Exempt` to `WriteViewKeys` beside `instaweb.httpd`; update `pinnedWriteViewSuffix` in `keys_test.go` and the reasoned/neutralised tables. Prose guard: every comment or doc that lists the porcelain program keys by name (`grep -rn "instaweb.httpd" internal/ docs/manual .capcom/knowledge`) gains `instaweb.modulepath` where it is a closed list; an ADR whose list is closed gets a dated `> **Amended YYYY-MM-DD (plan 2026-12-10 - 03).**` blockquote, named on its Status line.
**Regression guard.** The closed list in `adr-0049-amend-1129` ("Write-view suffix: the porcelain program keys") gains `instaweb.modulepath` by the dated blockquote, named on `adr-0049.md`'s Status line; both files are in scope.
**Files:** internal/gitconfigkeys/keys.go, internal/gitconfigkeys/keys_test.go, internal/security/shellwrites_test.go, internal/security/dangerous_test.go, internal/gitexec/gitexec.go, internal/gitexec/doc.go, .capcom/knowledge/decisions/adr-0049/adr-0049-amend-1129.md, .capcom/knowledge/decisions/adr-0049.md
**Read first:** internal/gitconfigkeys/keys.go — WriteViewKeys, porcelainOnly, Exempt; internal/gitconfigkeys/keys_test.go — pinnedWriteViewSuffix, TestWriteViewKeysAreNeutralisedOrReasoned; internal/security/shellwrites.go — GitCommandConfigName; internal/security/shellwrites_test.go — TestWriteTargetsOf; internal/security/dangerous_test.go — TestShellWriteViewJudgesWhatTheCommandWrites; .capcom/knowledge/decisions/adr-0049/adr-0049-amend-1129.md — porcelain-keys paragraph
**Tests:** rows next to the `instaweb.httpd` cases: in `shellwrites_test.go` (`TestWriteTargetsOf`) `git config instaweb.modulepath /tmp/x` names `.git/config` among its targets (`"instaweb.modulepath /tmp/x .git/config"`); in `dangerous_test.go` (`TestShellWriteViewJudgesWhatTheCommandWrites`) the same line is `TierHardRefuse`, `"write-git-control-plane"`.
**Acceptance:** `go build ./... && go test -race -count=1 ./internal/gitconfigkeys/ && go test -race -count=1 ./internal/security/`
**Closes:** instaweb-modulepath-unjudged
**Commit:** `fix(gitconfigkeys): judge instaweb.modulepath like instaweb.httpd`
