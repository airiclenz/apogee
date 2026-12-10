# Plan: one terminal call may escalate out of Auto's confinement

**Goal:** In Auto with confinement on, the model can send one `terminal` call with `unconfined: true` and a `justification`; it meets an ordinary Approval gate, an Allow rule can answer it (headless too), and a yes runs it unconfined. Confined git fails fast on a login, and the labels point the model at escalation.
**Date:** 2026-12-10
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** d8cb486d1
**Sources:**
- ADR 0113 (`capcom know show adr-0113 --with-children`), `adr-0012-amend-1210`, `adr-0096-amend-1210`, `adr-0056-amend-1210`; glossary `escalation`
- `.capcom/issues/credentialed-cli-confined-fails.md`, `.capcom/issues/sandbox-git-auth-hangs.md`
- `docs/design/confinement-execution-contract.md` §4, §7; ADR 0031, ADR 0096
- `docs/plans/archived/2026-12-10 - 00 - confined-git-sync-tool-plan.md` items 1, 2, 7, 9 (held, carried here)
**Ratified design calls (owner, 2026-12-10, AskUserQuestion):**
- **Signal:** `terminal` args `unconfined` (bool) + `justification` (string); no offer after a denial.
- **Scope:** a yes runs the call with no box at all; no named extra paths.
- **Rules:** any covering Allow rule answers, global or adopted project.
- **Session yes:** offered, keyed by the exact call with `justification` left out of the key.
- **Schema:** the two args appear only in Auto + confinement effectively on + a fencing backend; every model, Bypass too; elsewhere the schema is unchanged.
- **Trust guard dir:** an escalated git network line that moves first (`cd`, `git -C`, `--git-dir`, `--work-tree`, `GIT_DIR=`) is refused with a note to set `workdir`.
- **Trust guard read failure:** fail closed — refuse with a note naming why.
- **Askpass:** every confined spawn gets `GIT_ASKPASS=` and `SSH_ASKPASS=`; `GIT_TERMINAL_PROMPT=0` stays with the GCM override only.
- **Out of this design:** macOS per-user temp dir (issue `macos-user-temp-confined`); no pac-specific fast-fail.
**Closes:** credentialed-cli-confined-fails; sandbox-git-auth-hangs
**Standing requirements:**
- skills: coding-standards
- Test durations go through `internal/testtime`; no fixed deadline in shipped code (slow-box rule).
- A test that needs a model scripts `internal/stubllm`; TUI claims go through `internal/tuitest`.
- Bubble Tea v2 names only (`tea.KeyPressMsg`).
- Any deviation from item text lands as a dated NOTES line under the item.
**Out of scope:**
- The trust guard for non-escalated calls (Ask-before rule-answered pushes keep today's behaviour).
- Escalation for `console_open`, `python_exec` or any tool but `terminal`.
- A real macOS + Git Credential Manager / pac run: the owner checks it by hand after the run.
- ADR 0113 and its amendments, and the `escalation` glossary term (already written); item 12 owns the remaining glossary edits (agent-mode, approval).

**Regression check (2026-12-10, d8cb486d1):**
- 1: guard folded.
- 2: guard folded.
- 3: guard folded (decision: the dispatch caller moves in this item).
- 4: guard folded (decision: doc.go names escalation.go).
- 5: guard folded.
- 6: guard folded (decision: FilterConfigScopes and the command-config probe stay as they are).
- 7: guard folded (decision: doc.go names escalationguard.go).
- 8: recast (verb-only login arm stays on OverrideApplied; label signatures kept); `adr-0056-amend-1210` already corrected to this rule.
- 9: guard folded.
- 10: guard folded.
- 11: guard folded.
- 12: guard folded (decision: approval.md joins Files).
- 8 (re-check): guard folded — a Terminal.Execute test proves the EscalationOffered(ctx) read, a python_exec row never gets the suffix, Acceptance runs the whole internal/tools package (decision: the `SubprocessResult.OverrideApplied` doc in subprocess.go is rewritten; subprocess.go joins Files).

## 1. Keep the operator's non-GCM helpers when a reset only made way for GCM — ✅ DONE (2026-12-10)
NOTES (2026-12-10): the "another key" guard follows the item's Regression-guard prose literally — any later non-GCM entry of a different key with no reset of that key in between keeps the reset, whether or not that key's URL overlaps the reset's (conservative: keeping the reset is today's behaviour).
NOTES (2026-12-10): no CLOSES — the item text calls itself a fix of the override logged on sandbox-git-auth-hangs, but item 2 is also part of that issue, so item 1 alone does not resolve it; the plan's header Closes line covers it at closeout.


**What:** fix of the 2026-12-03 override (`sandbox-git-auth-hangs`, log 2026-12-10): with helpers `osxkeychain`, empty reset, GCM, the replay ends on the reset and leaves no helper.
**Regression guard.** A reset is also kept when a later non-GCM entry of ANOTHER key follows it with no reset of that key in between (git keeps one helper list per URL across keys: store, plain reset, `credential.https://github.com.helper=osxkeychain`, plain GCM must still give github.com osxkeychain alone), so the gh setup-git shape still drops the plain reset; add this row and the gh+osxkeychain shape to `TestCredentialManagerOverride`. The real-git osxkeychain-shaped row gets its own config file in its own subtest (a reset in the shared config changes the other.org `"first\ngcm\n"` row), with a stub helper that logs its call and does not answer, so `helpersRun`'s expected failure holds.
**Goal:** `gitconfigkeys.CredentialManagerOverride` drops a listed empty-value entry only when at least one later entry of the same key exists up to that key's next empty entry or the end of the list, and every such later entry is Git Credential Manager; a reset with no later same-key entry is always replayed; every other reset and every non-GCM helper is replayed in order as before.
**Approach (assumed at the header base):** filter in `overridePairs` (`internal/gitconfigkeys/credhelper.go`); keys compare by exact key string (`credential.helper` and each `credential.<url>.helper` are separate keys). Update the `overridePairs` and `CredentialManagerOverride` doc comments to state the rule.
**Files:** internal/gitconfigkeys/credhelper.go, internal/gitconfigkeys/credhelper_test.go
**Read first:** internal/gitconfigkeys/credhelper.go — overridePairs, CredentialManagerOverride, isCredentialManager; internal/gitconfigkeys/credhelper_test.go — TestCredentialManagerOverride, TestCredentialManagerOverride_GitSkipsOnlyGCM, helpersRun, isolatedGitEnv; internal/subprocess/credentialoverride.go — credentialManagerOverride
**Tests:** `TestCredentialManagerOverride` rows: (osxkeychain, reset, GCM) keeps osxkeychain; (store, reset, GCM, reset, cache) keeps only cache; (osxkeychain, reset, GCM, reset) replays no helper (trailing reset kept); the gh row (reset, `!gh auth git-credential`) unchanged; (store, plain reset, `credential.https://github.com.helper=osxkeychain`, plain GCM) keeps the reset; the gh+osxkeychain shape. Extend `TestCredentialManagerOverride_GitSkipsOnlyGCM` with the osxkeychain-shaped row as its own subtest over its own config file, using a stub helper script that records it was called and does not answer.
**Acceptance:** `go test -race -count=1 ./internal/gitconfigkeys/`
**Commit:** `fix(gitconfigkeys): keep helpers a GCM-only reset would drop in the confined override`

## 2. Confined spawns run git with no askpass program — ✅ DONE (2026-12-10)
NOTES (2026-12-10): askpass entries live in a separate `askpassReset()` in credentialoverride.go, appended by `ConfinementHandoff` on every confined spawn (caller env, askpass, GCM override, seed), instead of inside `credentialManagerOverride`, so that function's nil result still means "no GCM override" and `OverrideApplied` keeps meaning "GCM was skipped".
NOTES (2026-12-10): consequential edit — internal/subprocess/doc.go: made necessary by credentialoverride.go now also holding the askpass entries (its one-line file description).
NOTES (2026-12-10): the "unconfined gets none" row is the existing absent-handle row of TestConfinementHandoff (prepare is nil, so nothing can join the env) plus TestRunSubprocessOverrideNeverTouchesAnUnconfinedRun (byte-for-byte env); no new row added for it.
NOTES (2026-12-10): `sandbox-git-auth-hangs` is not listed under CLOSES: the plan's header closes it, and items after this one still carry parts of it.

**What:** part of `sandbox-git-auth-hangs` (ADR 0113 decision 9, `adr-0056-amend-1210`): a confined git that falls back to an askpass (VS Code's `askpass.sh`) is denied on its bare `mktemp` or waits, and never fails fast. A set-but-empty `GIT_ASKPASS` makes git skip `core.askPass` and `SSH_ASKPASS` (verified against git's prompt.c in the held plan's review).
**Regression guard.** Every comment saying an askpass program is left alone, or that prepare appends only the GCM override, is rewritten — not only the `CredentialManagerOverride` line (also the `credentialManagerOverride`, `ConfinementHandoff` and `consolePrepare` docs; find them with `grep -rn -i 'askpass\|credential manager override' internal/`). The change costs two things, named here and in item 11's manual paragraph: `SSH_ASKPASS=` also stops a confined ssh, scp, rsync or git-over-ssh from asking a desktop askpass for a key passphrase, and a token-echo `GIT_ASKPASS` that answers a confined push today no longer does. The new test's subtests UNSET the other two askpass variables (`t.Setenv`, then `os.Unsetenv`) and clear an inherited `GIT_ASKPASS` the same way — never set them blank, which is the fix itself and would let the pre-item tree pass.
**Goal:** every confined spawn through `subprocess.ConfinementHandoff` gets `GIT_ASKPASS=` and `SSH_ASKPASS=` (set, empty) in its environment whether or not Git Credential Manager is configured, ahead of the scratch seed (the seed stays last); `GIT_TERMINAL_PROMPT=0` is added only with the GCM override; an unconfined spawn's environment is unchanged. A confined git whose login no helper answers exits well under its timeout even when the host's `GIT_ASKPASS`, `core.askPass` or `SSH_ASKPASS` names a program that blocks.
**Approach (assumed at the header base):** extend `subprocess.credentialManagerOverride` (`internal/subprocess/credentialoverride.go`) so the askpass entries are appended for every confined spawn; `SubprocessResult.OverrideApplied` keeps meaning "GCM was skipped". Rewrite the `CredentialManagerOverride` comment line "askpass settings are left alone".
**Files:** internal/subprocess/credentialoverride.go, internal/subprocess/subprocess.go, internal/subprocess/subprocess_test.go, internal/gitconfigkeys/credhelper.go, internal/tools/terminal_test.go, internal/tools/console_open.go
**Read first:** internal/subprocess/subprocess.go — ConfinementHandoff; internal/subprocess/credentialoverride.go — credentialManagerOverride; internal/subprocess/subprocess_test.go — TestConfinementHandoff, TestRunSubprocessConfinedRunReportsTheCredentialOverride, stubGitConfigReader;
  internal/tools/terminal_test.go — TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager; internal/tools/exec_common.go — gitLoginFailed; internal/tools/console_open.go — consolePrepare
**Tests:** `TestConfinementHandoff` rows: confined without GCM still gets both askpass entries; unconfined gets none; rewrite the assertions these entries break (the "no credential override without Git Credential Manager" row, the GCM row's `len(cmd.Env)`, the seed-last check). `TestRunSubprocessConfinedRunReportsTheCredentialOverride` "no manager" row keeps `GIT_TERMINAL_PROMPT` unset. New `TestTerminal_ConfinedGitSkipsTheAskpassProgram` beside `TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager`: subtests where `GIT_ASKPASS`, then a global `core.askPass`, then `SSH_ASKPASS` name a script that touches a marker then `exec sleep 600`, each subtest unsetting (never blanking) the other two askpass variables and any inherited `GIT_ASKPASS`, against the same 401 `httptest` remote; the call ends within `testtime.Budget` and the marker never appears.
**Acceptance:** `go test -race -count=1 ./internal/subprocess/` ; `go test -race -count=1 -run 'TestTerminal_Confined' ./internal/tools/`
**Commit:** `fix(subprocess): run confined git with no askpass program so a login fails fast`
Depends on item 1.

## 3. The terminal tool's escalation schema — ✅ DONE (2026-12-10)
NOTES (2026-12-10): per the item's regression guard, terminalArgs is unchanged (it does not decode `unconfined`/`justification`); Execute drops both through the ordinary decode, pinned by TestTerminal_IgnoresTheEscalationArguments. The interface is `tools.EscalationSchemaOffering` with `SchemaForEscalation(offered bool) json.RawMessage`; `NoteIgnoredArguments` gained an `offered json.RawMessage` parameter (second), and dispatch passes `tool.Schema()` for now.

**What:** tools side of ADR 0113 decisions 1 and 3. No agent wiring yet.
**Regression guard.** Item 3 updates the single NoteIgnoredArguments caller in internal/agent/dispatch.go to pass the plain terminal schema (behaviour unchanged), so every commit builds; item 4 then passes the offered schema. `terminalArgs` stays as it is (or decodes the two as `json.RawMessage`), replacing the Goal's "decodes both fields": `{"command":"ls","unconfined":"true"}` under the plain schema must still run with an ignored note, and dispatch's own lenient parse (item 5) is the only reader of the flag. There is no flag ArgRole and no `internal/tools/argroles.go`, replacing the Approach's role sentence: `unconfined` gets an `undeclaredArgKeys` entry ("a flag"); `justification` gets `ArgRolePayload` in `Terminal.ArgRoles`, with `TestBuiltinToolArgRolesNameSchemaKeys` taught that the key is only in the variant (as `TestSubAgentContextArgRoleFollowsTheGate` does), and `argRoleWalkTools` gains a wrapper tool whose `Schema()` returns the variant.
**Goal:** `internal/tools` exposes the plain terminal schema (unchanged bytes) and an escalation variant that adds `unconfined` (boolean) and `justification` (string; description says it is required whenever `unconfined` is true and is shown to the user) through one optional interface a tool implements to offer a schema for a given escalation state; `tools.NoteIgnoredArguments` can be told which schema was offered, so `unconfined`/`justification` are noted as ignored only when the plain schema was offered; `terminalArgs` decodes both fields; Execute ignores them (dispatch alone decides confinement).
**Approach (assumed at the header base):** one schema template in `internal/tools/terminal.go` with a `%s` hole, built the `subAgentSchema(opts)` way in `sub_agent.go`; the interface (e.g. `EscalationSchemaOffering`) beside the terminal tool; `declaredArgumentNames` in `internal/tools/ignoredargs.go` reads the offered schema. `unconfined` gets a flag ArgRole; `justification` is prose — give it a role or an `undeclaredArgKeys` entry with a reason so guards never match against it; add the variant to `argRoleWalkTools`.
**Files:** internal/tools/terminal.go, internal/tools/terminal_test.go, internal/tools/ignoredargs.go, internal/tools/ignoredargs_test.go, internal/tools/argroles_test.go, internal/agent/dispatch.go
**Read first:** internal/tools/terminal.go — terminalSpec, terminalArgs, Terminal.ArgRoles; internal/tools/sub_agent.go — subAgentSchema; internal/tools/ignoredargs.go — NoteIgnoredArguments;
  internal/tools/argroles_test.go — undeclaredArgKeys, argRoleWalkTools; internal/agent/dispatch.go — executeToolDemotable
**Tests:** the plain schema is byte-identical to the base's `terminalSpec`; the variant parses as JSON and declares exactly `command`, `workdir`, `timeout_seconds`, `unconfined`, `justification`; `TestTerminalSchemaAdvertisesTheTimeoutItApplies` passes for both; `NoteIgnoredArguments` notes `unconfined` under the plain schema and not under the variant; a plain-schema call with `"unconfined":"true"` still runs and notes it ignored; `justification` declares `ArgRolePayload` and the role walks pass for both schemas; `TestBuiltinToolSchemaKeysDeclareAnArgRoleOrAReason` covers the variant.
**Acceptance:** `go test -race -count=1 ./internal/tools/` ; `go build ./...`
**Commit:** `feat(tools): an escalation variant of the terminal schema`

## 4. The menu offers escalation only in confined Auto — ✅ DONE (2026-12-10)

**What:** agent side of ADR 0113 decision 3.
**Regression guard.** add internal/agent/doc.go to Files and name the new internal/agent/escalation.go in it (internal/agent/docmap_test.go requires it).
**Goal:** the agent has one predicate `offersEscalation` (effective mode Auto, `confine-to-workspace` effectively on, filesystem confinement available); each request's tool menu sends terminal's escalation variant exactly when it holds and the plain schema otherwise (a `/mode` or `/confine` switch shows on the next request; sub-agents use their own live state); dispatch passes the offered schema to `NoteIgnoredArguments`; `Agent.runTool` puts the same answer on the context through a new `domain.WithEscalationOffered` / `EscalationOffered` pair beside `WithFanOutOffered`.
**Approach (assumed at the header base):** `Agent.toolMenu` (`internal/agent/loop.go`, called from `newProjection` and `requestroom.go`) asks the item 3 interface; use `effectiveMode()` (what `resolve` uses), not `Mode()`. The text profile's `processing.toolMenuBlock` follows the menu with no extra code.
**Files:** internal/agent/loop.go, internal/agent/dispatch.go, internal/agent/escalation.go, internal/agent/escalation_test.go, internal/domain/config.go, internal/domain/config_test.go, internal/agent/doc.go
**Read first:** internal/agent/loop.go — Agent.toolMenu, newProjection; internal/agent/requestroom.go — Agent.requestRoom; internal/agent/dispatch.go — Agent.effectiveMode, Agent.fsConfinementAvailable, executeToolDemotable;
  internal/domain/config.go — WithFanOutOffered; internal/agent/writedetection_test.go — TestLoopViewToolDefsCarryTheReadOnlyBit
**Tests:** menu test: Auto+confine+fsConfine → variant; Auto with confine off, Auto without fsConfine, Ask-before, Allow-edits, Plan → plain; a mode switch between two requests flips it; `TestContextCostGolden` and `TestLoopViewToolDefs` unchanged; a ctx test that `EscalationOffered` is true in the cell and false outside; `TestDocMapNamesEveryFile` passes.
**Acceptance:** `go test -race -count=1 -run 'Escalation|TestContextCostGolden|TestLoopViewToolDefs|ToolMenu|DocMap' ./internal/agent/` ; `go test -race -count=1 ./internal/domain/`
**Commit:** `feat(agent): offer terminal escalation only in confined Auto`
Depends on item 3.

## 5. An escalated call resolves to an ordinary gate — ✅ DONE (2026-12-10)
NOTES (2026-12-10): the dispatch tests are one table, TestAllowRuleAnswersAnEscalatedCall (rule answers + runs unboxed; no rule + deny → not run; Tier-2 skips the rule; Reaction `ask` skips the rule; plain call in the same cell runs confined as the contrast), placed beside TestAllowRuleAnswersAutosUnconfinableGate; ruleTerminal gained the `confined *bool` field that records domain.ConfinementFromContext.
NOTES (2026-12-10): the escalation rows join TestResolve_LadderTable through a second widening struct (tableRow embeds ladderRow + escalation), because the scratch rows are positional literals of ladderRow; the unforced-gate shape (no box, no remedy, cache key set), the Tier-2 forced-but-unboxed case and the no-Approver refusal live in a new TestResolve_EscalatedGate.
NOTES (2026-12-10): the helper is tools.CanonicalArgsWithout(raw, omitted...); canonicalObject's emit half was extracted into emitCanonicalObject so both share one emitter. The cache key leaves out only `justification` and only for `terminal` (gateKeyOmittedArguments); `unconfined` stays in the key.

**What:** ADR 0113 decisions 2, 5, 6, 10; `adr-0096-amend-1210`.
**Regression guard.** The dispatch test proves "no Confinement on ctx" through a pointer field on `ruleTerminal` that records `domain.ConfinementFromContext` (the double reads no ctx today, and `subprocTool` is no `posixShellReporter`, so no rule covers it). The `justification`-stripping helper lives beside `tools.CanonicalArgs` in `internal/tools/tools.go` (tests in `tools_test.go`; `canonical.go` does not exist) and strips the key by its folded spelling (`domain.FoldArgumentKey`). The Goal's code-shape clauses bind as outcomes: the gate's reason says the model asks to run this command outside workspace confinement; an allowed escalated call executes with no Confinement on ctx.
**Goal:** `resolutionInput` carries an `escalationRequested` fact parsed from a `terminal` call's `unconfined: true` (no IO); `resolveLadderAuto` maps a `ClassSubprocess` call with it, in the confined cell, to a non-forced `resolveGate` whose reason says the model asks to run this command outside workspace confinement (one new branch in `subprocessGateReason`); every other cell resolves the call exactly as without the flag; a yes runs it with no box (`executeGate` → `executeRun`); the gate's cache key for `terminal` excludes `justification` but keeps every other argument; Tier-2 and a Reaction's `ask` still force the gate; a covering Allow rule answers it.
**Approach (assumed at the header base):** follow the write-target pattern in `Agent.resolutionInput` (`internal/agent/dispatch.go`); `gateCacheKey` / `argumentsDigest` in `internal/agent/resolution.go` strip `justification` via a `tools.CanonicalArgsWithout`-style helper beside `tools.CanonicalArgs`; `applyOverlays` unchanged. Recipe stages never set the flag (`recipe.go` builds `{"command": …}`).
**Files:** internal/agent/resolution.go, internal/agent/resolution_test.go, internal/agent/dispatch.go, internal/agent/dispatch_test.go, internal/tools/tools.go, internal/tools/tools_test.go
**Read first:** internal/agent/resolution.go — resolveLadderAuto, subprocessGateReason, gateCacheKey, argumentsDigest; internal/agent/dispatch.go — Agent.resolutionInput, allowRulesCovering;
  internal/tools/tools.go — CanonicalArgs; internal/agent/dispatch_test.go — ruleTerminal
**Tests:** `TestResolve_LadderTable` rows (widened row struct) for an escalated terminal call over Plan, Ask-before, Allow-edits, Auto confine on (fsConfine true → gate not forced, reason text; false → today's gate), Auto confine off → run; cache key equal for two calls differing only in `justification` (also when spelled `Justification`) and different when `command` differs; dispatch tests beside `TestAllowRuleAnswersAutosUnconfinableGate`: a covering rule answers an escalated call and it runs with no Confinement on ctx (read from `ruleTerminal`'s recorded field); no rule + denying Approver → not run; Tier-2 forced look on an escalated call skips the rule.
**Acceptance:** `go test -race -count=1 -run 'Resolve|Ladder|Gate|AllowRule|Escalat' ./internal/agent/` ; `go test -race -count=1 ./internal/tools/`
**Commit:** `feat(agent): an escalated terminal call meets an ordinary gate in confined Auto`
Depends on item 4.

## 6. Catalogue the repo-local transport-trust keys — ✅ DONE (2026-12-10)
NOTES (2026-12-10): API names chosen: `gitconfigkeys.IsTransportTrustKey(key, value string, hasValue bool) bool` and `gitexec.Host.RepoLocalConfig(ctx, gitPath, root string, env []string) ([]gitexec.RepoLocalEntry, error)`; `RepoLocalEntry{Scope ("local"|"worktree"), Origin, Key, Value, HasValue}`.
NOTES (2026-12-10): the --worktree dedupe drops every --worktree record whose origin the --local listing already showed (not only .git/config itself), because without the extension git also repeats each file .git/config includes; origins are compared as git spells them (both listings run in the same dir).
NOTES (2026-12-10): fail-closed contract for item 7: an unreached root returns no entries and no error; a launch error, a timed-out/wedged/over-cap listing, a non-zero --local exit, and a non-zero --worktree exit while the per-worktree config file exists are errors; a non-zero --worktree exit with no such file is the pass case.
NOTES (2026-12-10): sslVerify is matched only when git reads it as false; a value git cannot parse as a boolean (`maybe`, `0b0`, `08`, `0 `) is not matched, since git itself dies on it (table checked against git 2.56.1's `config --type=bool`).
NOTES (2026-12-10): consequential edit — internal/gitconfigkeys/doc.go: made necessary by the new IsTransportTrustKey (the package doc called itself the catalogue of program keys only).
NOTES (2026-12-10): consequential edit — internal/gitexec/doc.go: made necessary by the new exported Host.RepoLocalConfig entry point (the entry-point list and the file line).

**What:** read side of ADR 0113 decision 8 (held plan item 7, adapted: no `gitremote` package).
**Regression guard.** Item 6 must not add to gitexec's FilterConfigScopes or change repoLocalCommandConfig's refusal scope or listing count (TestCapture_ServesTheCacheWhileTheConfigHolds pins it); the scoped listing is a separate exported Host method reusing parseConfigListing. This replaces the Approach's "extend … FilterConfigScopes". `configEntry` and `RepoLocalConfig`'s record carry whether the key had a value: `sslVerify` reads false for an empty value, false/no/off in any case, or any integer git reads as 0 (`00`, `0x0`, `0k`), and true when bare. A `--worktree` record whose origin is the `--local` config file is dropped (without `extensions.worktreeConfig` git lists `.git/config` again there). The matcher takes keys in git's lowercase listing form (`http.sslverify`, `url.<base>.insteadof`), per `keys.go`'s convention.
**Goal:** `internal/gitconfigkeys` exposes a matcher for the transport-trust keys of ADR 0113 decision 8 (`http[.<url>].` forms; `sslVerify` only when false by git's boolean rules; `url.<base>.insteadOf`/`pushInsteadOf`); `internal/gitexec` exposes `Host.RepoLocalConfig` returning scope, origin, key and value for `local` and `worktree` entries, includes followed, from a NUL-terminated listing so a value cannot pose as a key.
**Approach (assumed at the header base):** extend `repoLocalCommandConfig` / `parseConfigListing` / `FilterConfigScopes` in `internal/gitexec` (the scope comes from the loop); keys beside `Source`/`Anchored` in `internal/gitconfigkeys/keys.go` (which already handles `url.ext::…insteadof`).
**Files:** internal/gitconfigkeys/trust.go, internal/gitconfigkeys/trust_test.go, internal/gitexec/gitexec.go, internal/gitexec/gitexec_test.go
**Read first:** internal/gitexec/gitexec.go — repoLocalCommandConfig, parseConfigListing, configEntry, FilterConfigScopes; internal/gitconfigkeys/keys.go — Source, Anchored, gitBooleans;
  internal/gitexec/gitexec_test.go — TestCapture_ServesTheCacheWhileTheConfigHolds
**Tests:** matcher table (each key, url-scoped form, sslVerify true vs false/no/0/off, bare, empty, `00`, `0x0`; keys in git's lowercase listing form); real-git `RepoLocalConfig` test: local `http.proxy` listed exactly once, with scope `local`; global `http.proxy` (via `HOME` pointed at a temp `.gitconfig`, `t.Setenv`, no `t.Parallel`) not listed; a value holding a newline and `http.proxy=` does not pose as a key; an `include.path` in local config that sets `url.x.insteadOf` is listed and its listed key matches the matcher; `TestCapture_ServesTheCacheWhileTheConfigHolds` unchanged.
**Acceptance:** `go test -race -count=1 ./internal/gitconfigkeys/ ./internal/gitexec/`
**Commit:** `feat(gitexec): list repo-local config with scopes for the trust guard`

## 7. The trust guard refuses risky escalated git calls — ✅ DONE (2026-12-10)
NOTES (2026-12-10): the guard does not tighten the guard verdict (unlike tightenForStagedSecrets): it runs in prepareCall after resolutionInput, keyed on escalationGated(input) and any guard outcome but GuardRefuse, and refuses through executeRefuse with its own wording (guardRefusalMessage would prefix "refused by the dangerous-action guard") and an audit record under AuditDangerousRefused with reason `escalation-trust: …`.
NOTES (2026-12-10): the move detector is exported as security.RunsGitElsewhere; beyond the plan's list it also counts `pushd`/`popd`, GIT_WORK_TREE=/GIT_COMMON_DIR= assignments (anywhere on the line, `export` included), `--bare`, and sudo's `-D`/`--chdir`/`-R`/`--chroot`, per the item's "a rule, not a list".
NOTES (2026-12-10): gitGlobalOptions (internal/security/shellwrites.go, not in Files) now takes the next word as the value of `--git-dir`, `--work-tree`, `--namespace`, `--super-prefix`, `--config-env` and `--attr-source` as git does, not only `-C`/`-c` — without it RunsGitNetworkVerb read `git --git-dir /x push` as subcommand `/x`, so that line never reached the trust guard at all; the write view (gitTargets) now finds the real subcommand on such lines too (tighter, never looser). Two RunsGitNetworkVerb rows pin it.
NOTES (2026-12-10): consequential edit — internal/security/doc.go: made necessary by the new exported RunsGitElsewhere (the gitverbs.go paragraph).
NOTES (2026-12-10): the budget is escalationTrustTimeout = 60 s over the whole read (Resolve + RepoLocalConfig's up to three probes of 15 s each); the guard passes a nil env to RepoLocalConfig, so a GIT_DIR in the operator's own environment is not seen by the read (the escalated run would inherit it).
NOTES (2026-12-10): retry fix — TestEscalationTrustGuard gains a case sending an escalated `git push` with `workdir: "sub"`, where sub holds its own clean repository below a root repository with a local http.proxy, and asserts it reaches the gate (terminalCall now takes the workdir); a mutation leaving sub a plain directory makes the case fail with the root's http.proxy refusal, so it pins that the guard reads the repository at the call's workdir.

**What:** ADR 0113 decision 8 with the two ratified guard calls.
**Regression guard.** add internal/agent/doc.go to Files and name internal/agent/escalationguard.go in it. The trust guard runs on `GuardProceed` AND `GuardForceApproval` verdicts — only a Tier-1 `GuardRefuse` stands unexamined, unlike `tightenForStagedSecrets` — so a Tier-2-forced escalated push is still refused. The move detector is a rule, not a list: any word that changes the directory or repository a git simple command runs against (`cd`, `git -C`, `--git-dir`/`--work-tree` in `=` and space forms, `GIT_DIR=`, `env -C`/`--chdir`), checked on every git simple command of the line, not only those `RunsGitNetworkVerb` flags (`gitGlobalOptions` reads `git --git-dir /x push` as subcommand `/x`). A workdir no repository reaches is an empty listing, not a read failure.
**Goal:** before an escalated `terminal` call (item 5's fact, in the confined cell) whose command runs a git network verb (`security.RunsGitNetworkVerb`), dispatch refuses it — no gate, no run, an error result naming why — when (a) the line moves first (`cd`, `git -C`, `--git-dir`, `--work-tree`, a `GIT_DIR=` assignment): note says set `workdir` instead; (b) the config read at the call's workdir fails or outlasts its backstop: note says it could not be read and why; (c) any `local`/`worktree` entry matches item 6's matcher: note names each key and scope and says to move it to global config or run the command yourself. Non-escalated calls are untouched.
**Approach (assumed at the header base):** the `Agent.tightenForStagedSecrets` precedent (`internal/agent/secretsguard.go`, in `prepareCall` before `resolutionInput`, via `gitexec.Host`, with a slow-box backstop like `commitSecretsTimeout`); the move detector is a pure helper in `internal/security` beside `RunsGitNetworkVerb`.
**Files:** internal/agent/escalationguard.go, internal/agent/escalationguard_test.go, internal/agent/dispatch.go, internal/security/gitverbs.go, internal/security/gitverbs_test.go, internal/agent/doc.go
**Read first:** internal/agent/secretsguard.go — tightenForStagedSecrets, commitSecretsTimeout; internal/agent/dispatch.go — prepareCall; internal/security/gitverbs.go — RunsGitNetworkVerb;
  internal/security/shellwrites.go — gitGlobalOptions, stripWrappers; internal/gitexec/gitexec.go — configFiles; internal/agent/doc.go — file map
**Tests:** detector table (`cd x && git push`, `git -C x fetch`, `GIT_DIR=x git pull`, `git --work-tree=x push`, `git --git-dir x push`, `env -C x git push` → moves; `git push origin main` → not); agent tests with a real repo: local `http.proxy` → refused, note names `http.proxy` and `local`; a clean repo → reaches the gate; a moving line → refused; a failing read (stub host error) → refused; a non-escalated push → no guard; a Tier-2-forced escalated push over local `http.proxy` → refused; an escalated `git clone` in a non-repo workdir → reaches the gate; `TestDocMapNamesEveryFile` passes.
**Acceptance:** `go test -race -count=1 -run 'Escalat|Trust|DocMap' ./internal/agent/` ; `go test -race -count=1 ./internal/security/`
**Commit:** `feat(agent): refuse an escalated git call over repo-local transport-trust settings`
Depends on items 5 and 6.

## 8. Labels point the model at escalation

**What:** Recast at the regression check (2026-12-10). ADR 0113 decision 9, `adr-0056-amend-1210` (held plan item 9, adapted): the git login label blames GCM only, misses the askpass path, and never names escalation.
**Regression guard.** The verb-only arm of gitLoginFailed stays gated on res.OverrideApplied (GCM skipped, GIT_TERMINAL_PROMPT=0); only the login-text arm (gitLoginFailureTexts) fires for any confined run (res.Confined). Keep the signatures of confinementDenialLabel and confinementDenialStopLabel; append the escalation suffix in subprocessToolResult before the closing bracket, only when Terminal.Execute passes escalation-offered true (python_exec passes false; the Console tail is unchanged). Add TestTerminal_GitLoginLabel rows: confined, no override, git network verb, failing-test output → no label; confined, no override, merge-conflict output (CONFLICT / Automatic merge failed) → no label. adr-0056-amend-1210 was already corrected to this rule on 2026-12-10 (no doc change needed in this item). Prove Terminal.Execute reads domain.EscalationOffered(ctx): a newTerminal test whose host's h.run (the exec_host_test.go capturedRunHost pattern) returns a confined login-text failure, run under domain.WithEscalationOffered(ctx, true) and false, asserts each ending; one python_exec row never gets the suffix. Acceptance runs the whole internal/tools package, so the TestSubprocessToolResult* and TestConfinementDenialLabelsNameTheWritableRoots tests the changed subprocessToolResult signature touches run before closeout. Also rewrite the `SubprocessResult.OverrideApplied` doc comment in internal/subprocess/subprocess.go, which says the login rendering keys on it alone: it now gates only the verb-only arm, while the login-text arm keys on `Confined`; add internal/subprocess/subprocess.go to item 8's Files.
**Goal:** a failed confined run (`res.Confined`) whose output carries git's login text, or a run where the GCM override was applied that ran a git network verb and shows no other failure line, carries, above `[exit code N]`, `[git could not log in to the remote: workspace confinement blocks git's login helpers, so a push, pull or fetch that needs a login cannot succeed in a confined call; to run it outside confinement, call terminal again with unconfined: true and a justification — the user is asked to approve]` when `domain.EscalationOffered(ctx)`, else the same text ending `; ask the user to run it outside confinement]`. The denial and stop labels append `; to run it outside confinement, call terminal again with unconfined: true and a justification — the user is asked to approve` inside their brackets only for `terminal` with escalation offered; `python_exec` and the Console tail keep today's text.
**Approach (assumed at the header base):** `gitLoginLabel`/`gitLoginFailed`/`confinementDenialLabel`/`confinementDenialStopLabel` in `internal/tools/exec_common.go`; pass the offered fact into `subprocessToolResult` (`internal/tools/terminal.go`) from `Terminal.Execute`; `python_exec.go` passes false; `renderConsoleTail` (`console_common.go`) unchanged.
**Files:** internal/tools/exec_common.go, internal/tools/terminal.go, internal/tools/terminal_test.go, internal/tools/python_exec.go, internal/tools/python_exec_test.go, internal/subprocess/subprocess.go
**Read first:** internal/tools/terminal.go — subprocessToolResult, Terminal.Execute; internal/tools/exec_common.go — gitLoginFailed, gitLoginFailureTexts, confinementDenialLabel;
  internal/tools/terminal_test.go — TestTerminal_GitLoginLabel, TestSubprocessToolResultDenialLabel; internal/tools/exec_host_test.go — capturedRunHost
**Tests:** `TestTerminal_GitLoginLabel` rows for both endings; a confined row with `OverrideApplied` false and git's login text now labelled; confined, no override, git network verb, failing-test output → no label; confined, no override, merge-conflict output (`CONFLICT` / `Automatic merge failed`) → no label; an unconfined login failure unlabelled; denial label with and without the suffix; item 2's askpass test asserts the exact emitted label; a `Terminal.Execute` test (`newTerminal`, `h.run` returning a confined login-text failure) under `domain.WithEscalationOffered(ctx, true)` and `false` asserts each ending; a `python_exec` row (`python_exec_test.go`) whose confined failure never gets the suffix.
**Acceptance:** `go test -race -count=1 ./internal/tools/`
**Commit:** `fix(tools): point the confined git login and denial labels at escalation`
Depends on items 2 and 4.

## 9. An unattended run's rule answers an escalation

**What:** ADR 0113 consequences; `adr-0096-amend-1210`. The `AllowRules:` comment in `cmd/apogee/wire_config.go` says unattended gates "are refused before a rule is read", which the code contradicts.
**Regression guard.** The rule-answered `run.Once` test skips off POSIX (`skipWithoutPOSIXShell`): on Windows `terminal` is no POSIX shell, so no rule matches while `stubConfiner` still reports `FSWrite`. The no-rule denied test stays cross-platform. The comment fix is checked by `! grep -n 'refused before a rule is read' cmd/apogee/wire_config.go`.
**Goal:** the comment states that an unattended run's denier is consulted after the rules, so a covering rule answers an ordinary gate (the escalation gate included) and nothing else does; `internal/run` tests prove it in `run.Once` with a fencing confiner in Auto: an escalated call covered by `spec.Config.AllowRules` runs; the same call with no rule is denied and does not run.
**Approach (assumed at the header base):** the `TestOnceDeniesAGatedActionWithoutParking` pattern (`internal/run/run_test.go`: `stubllm.New`, `planSpec`, `stubConfiner{}`, `Once`).
**Files:** cmd/apogee/wire_config.go, internal/run/run_test.go
**Read first:** internal/run/run_test.go — TestOnceDeniesAGatedActionWithoutParking; internal/run/harness_test.go — planSpec, stubConfiner, skipWithoutPOSIXShell; internal/run/run.go — Once;
  internal/agent/dispatch.go — approve, allowRulesCovering; cmd/apogee/wire_config.go — projectConfig (AllowRules comment)
**Tests:** the two `run.Once` tests above (the run's marker file proves ran / not ran); the rule-answered one skipped off POSIX.
**Acceptance:** `go test -race -count=1 -run 'TestOnce' ./internal/run/` ; `go build ./cmd/apogee/` ; `! grep -n 'refused before a rule is read' cmd/apogee/wire_config.go`
**Commit:** `test(run): a covering allow rule answers an escalation in an unattended run`
Depends on item 5.

## 10. Drive an escalation end to end in the TUI

**What:** test-only journey per `docs/design/test-drivers.md`.
**Regression guard.** The allow-rule journey skips on Windows with a reason (a cmd.exe line never matches a rule: `AllowSite.IsPOSIXShell`); the other three journeys run on every OS. The outside-the-box marker is checked only when `installFenceableConfiner` returns `real` true; otherwise the test logs and skips that check, as `TestE2EAnnouncedWorkspaceThroughASymlink` does (`fenceableHost` confines nothing). The marker path reaches the scripted command through a stubllm `captures:` value or a `..`-relative path, since a static YAML cannot hold a `t.TempDir` path.
**Goal:** e2e tests in `cmd/apogee` launch a confined Auto session (`installFenceableConfiner` + `launchTUIInWith(..., "--mode", "auto")`) where `internal/stubllm` sends `terminal` with `unconfined: true` and a justification: the Approval pane shows the escalation reason and the justification; `a` runs the call unconfined (observable through the fenceable confiner or a marker outside the box) and `d` does not run it; `s` then lets an identical call with a different justification run without a pane; with `extraConfig` `allow:\n  terminal:\n    - <the command's prefix>` no pane appears and the call runs.
**Approach (assumed at the header base):** `e2e_approval_test.go` helpers (`awaitApprovalPane`, `decide`); `TestE2EGuardSecretsForcesALookAtTheCommit` launch; stub scripts in `cmd/apogee/testdata/stubllm/escalation*.yaml` read by `loadScript`, with `-windows` twins where `hostShellFixture` needs them.
**Files:** cmd/apogee/e2e_escalation_test.go, cmd/apogee/testdata/stubllm/escalation*.yaml
**Read first:** cmd/apogee/e2e_guard_secrets_test.go — TestE2EGuardSecretsForcesALookAtTheCommit; cmd/apogee/e2e_announced_test.go — installFenceableConfiner, TestE2EAnnouncedWorkspaceThroughASymlink;
  cmd/apogee/e2e_approval_test.go — awaitApprovalPane, decide; cmd/apogee/e2e_support_test.go — launchTUIInWith, appendHomeConfig; cmd/apogee/e2e_stream_test.go — loadScript
**Tests:** the four journeys above; the allow-rule journey skipped on Windows; the unconfined-marker check only where the box is real.
**Acceptance:** `go test -race -count=1 -run 'TestE2EEscalation' ./cmd/apogee/`
**Commit:** `test(e2e): drive a terminal escalation from a confined Auto session`
Depends on items 5 and 8.

## 11. Document escalation in the manual

**What:** docs-only, user-facing.
**Regression guard.** The site list is a rule, not a closed list: every manual sentence on askpass, on the login label's conditions, on the session-grant key, on rules never answering unattended runs, or using "escalation" for something else is brought in line — `grep -rn -i 'askpass\|could not log in\|TUI alone\|never reach\|digest of that call\|escalation' docs/manual/`. That includes `docs/manual/headless.md`'s "a rule … has nothing to clear here" (a rule answers the escalation gate), `docs/manual/commands.md`'s session-grant key (a terminal call's `justification` is not part of the remembered call), and item 2's two askpass losses. `docs/layout/tool-layout.md` is not edited (the transcript's terminal block shows only `command`), replacing the Goal's tool-layout clause. Each file is grepped in its own Acceptance command.
**Goal:** `docs/manual/configuration.md` `## Auto mode's blast radius` describes escalation (what the model sends, the pane, a yes runs one call unconfined, the trust guard and its three refusals); its Git Credential Manager paragraph describes the askpass rule and quotes item 8's login label exactly; `## Commands that run without asking — allow:` says a rule also answers an escalation, including in headless and daemon runs (rewriting the "saves a prompt in the TUI alone" sentence); `docs/manual/daemon.md` says a Firing's escalation runs only when a rule covers it; `docs/layout/tool-layout.md` terminal row and `docs/layout/user-questions-layout.md` `# User Approval:` mention the escalation reason line.
**Approach (assumed at the header base):** speak the shipped vocabulary (modes `plan | ask-before | allow-edits | auto`, `allow:`); link ADR 0113 the way neighbouring sections link ADRs.
**Files:** docs/manual/configuration.md, docs/manual/daemon.md, docs/manual/headless.md, docs/manual/commands.md, docs/layout/user-questions-layout.md
**Read first:** docs/manual/configuration.md — "## Auto mode's blast radius", "## Commands that run without asking — allow:"; docs/manual/headless.md — Allow-rule paragraph; docs/manual/daemon.md — firing/Allow-rule paragraph;
  docs/manual/commands.md — "## Approving a call — how far an approval reaches"; docs/layout/user-questions-layout.md — "# User Approval:"; internal/tui/toolregistry.go — toolRegistry "terminal";
  internal/tools/manual_drift_test.go — TestManualListsEveryKnownToolName
**Tests:** none beyond the drift tests.
**Acceptance:** `go test -race -count=1 -run 'Manual|Readme' ./internal/tools/` ; `grep -n 'unconfined: true' docs/manual/configuration.md` ; `grep -n 'unconfined: true' docs/manual/daemon.md` ; `grep -n -i 'justification' docs/manual/commands.md` ; `grep -n 'call terminal again with unconfined' docs/manual/configuration.md`
**Commit:** `docs(manual): document per-call escalation out of confinement`
Depends on items 7 and 8.

## 12. Bring the confinement contract and glossary up to date

**What:** docs-only, design side; the one owner of contract and glossary edits.
**Regression guard.** also edit .capcom/knowledge/glossary/glossary-safety/approval.md (add it to Files) to name the escalation gate. The §4 table gets two escalated-subproc rows, split by caps as the subproc rows are: caps sufficient → Auto ordinary gate with the escalation reason, yes runs unconfined; caps insufficient → today's gate unchanged ("confinement unavailable on this host" reason and its Remedy). The site list is a rule: every contract or glossary sentence escalation makes stale is brought in line — `grep -n 'TWO spellings\|CanonicalArgs\|digest of the call' docs/design/confinement-execution-contract.md` (subproc gains a third gate reason) and `capcom know search "allow for this session"` (the session-grant key leaves `justification` out).
**Goal:** `docs/design/confinement-execution-contract.md` §4 ladder table gains an escalated-subproc row (Plan refuse · Ask-Before gate · Allow-Edits gate · Auto confine=true ordinary gate, yes runs unconfined · Auto confine=false run), its gate/cache-key paragraph states the escalation reason and that `justification` is out of the key, §2.3's label lines match item 8, and §7's 2026-12-03 note gains a dated `adr-0056-amend-1210` blockquote (askpass emptied; label wording); the glossary `agent-mode` Auto bullet names escalation and links the `escalation` term.
**Approach (assumed at the header base):** dated `> **Amended 2026-12-10 (ADR 0113).**` blockquotes for prose that stays historical; glossary edits in place under `.capcom/knowledge/glossary/glossary-safety/`, then `capcom check`.
**Files:** docs/design/confinement-execution-contract.md, .capcom/knowledge/glossary/glossary-safety/agent-mode.md, .capcom/knowledge/glossary/glossary-safety/approval.md
**Read first:** docs/design/confinement-execution-contract.md — §4 ladder table (subproc rows), "A Gate carries Reason + CacheKey" paragraph, §2.3 Amended 2026-08-22 denial labels, §7 "Amended 2026-12-03" note;
  .capcom/knowledge/glossary/glossary-safety/agent-mode.md — Auto bullet; .capcom/knowledge/glossary/glossary-safety/approval.md — session-grant key sentence; .capcom/knowledge/glossary/glossary-safety/escalation.md — term to link
**Tests:** none (docs).
**Acceptance:** `capcom check` ; `grep -n 'ADR 0113' docs/design/confinement-execution-contract.md` ; `grep -n 'escalation' .capcom/knowledge/glossary/glossary-safety/agent-mode.md` ; `grep -n -i 'escalation' .capcom/knowledge/glossary/glossary-safety/approval.md`
**Commit:** `docs(design): record escalation in the confinement contract and glossary`
Depends on items 7 and 8.
