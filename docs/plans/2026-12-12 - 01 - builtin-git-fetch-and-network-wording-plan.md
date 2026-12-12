# Built-in `git fetch` Allow rule, and an `unconfined` description that says the network is open
**Goal:** An escalated `git fetch` runs without a prompt by default, under a stricter match and a hardened environment, visible in `/settings` and switchable off. The `terminal` tool's `unconfined` description tells the model the network is open inside the box wherever the box's policy leaves it open, and a bench arm is filed to measure that wording.
**Date:** 2026-12-12
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 5d7189161
**Sources:** `.capcom/issues/git-sync-always-prompts.md`; `.capcom/issues/needless-network-escalation.md`; ADR 0113 (escalation; D3 publication, D8 + `adr-0113-amend-1210` trust guard); ADR 0096 (Project config, Adoption, Allow rules); ADR 0114 D5 (a workdir outside the workspace never matches a rule); ADR 0012 (network open in the box); ADR 0049 amend-1114 (`git-remote-program-keys`); ADR 0031 (Driver sufficiency)
**Closes:** git-sync-always-prompts
**Out of scope:** a built-in rule for `git pull` or `git push`; a fetch in a sibling repository (ADR 0114 D5 still asks); a config key that sets a network-deny policy; running the apogee-sim bench; closing `needless-network-escalation` (it waits on the bench arm); any VERSION or release change.

**Ratified design calls (owner, 2026-12-12):**
- **Scope:** the built-in rule covers `git fetch` only; `git pull` and `git push` keep asking.
- **Drivers:** the built-in rule answers in every Driver (TUI, headless, daemon), like a user rule, before anyone is asked.
- **Opt-out key:** `builtin-allow-rules` — bool, default `true`, global-only (a project config can neither set nor unset it); one switch for every built-in rule.
- **Transcript:** a call it answers reads ``approval allowed by built-in rule `git fetch`: terminal`` (new `domain.AllowRuleLayer` value `built-in`).
- **Bench gate:** ship the new `unconfined` wording with its pinning test, file an apogee-sim bench arm; `needless-network-escalation` stays open and depends on the arm.
- **Modes (owner direction recorded in the issue):** the built-in rule answers every gate a user-written `git fetch` rule would answer, in any mode, under its stricter match.
- **Match (writer, 2026-12-12, safety-forced):** one simple command `git fetch` with no git global options; only allowlisted flags (`-q`/`--quiet`, `-v`/`--verbose`, `--all`, `-p`/`--prune`, `-P`/`--prune-tags`, `-t`/`--tags`, `-n`/`--no-tags`); a first positional that names a remote configured in the repository; later positionals are refspecs that do not start with `-`. A URL, a path, `--upload-pack`, any other flag, a wrapper, redirect, substitution or second command → the rule does not cover (the call asks).
- **Step aside (writer, 2026-12-12):** the rule does not cover when the repository's `local` or `worktree` git config carries a key matching `gitconfigkeys.WriteViewSource` or `gitconfigkeys.IsTransportTrustKey`; a line it answers runs with the git neutralisers in its environment.
- **Deny-box wording (writer, 2026-12-12):** a box whose policy denies network keeps today's `unconfined` description byte-identical.
- **Settings row (writer, 2026-12-12, yields to the layout spec):** the built-in row is listed only while `builtin-allow-rules` is true; with the key off the row is absent, the section follows `docs/layout/settings-screen-layout.md`'s no-rules rule, and the off state shows on the key's own settings row.

**Standing requirements:**
- skills: coding-standards
- This machine: tests only as `GOMEMLIMIT=2GiB go test -race -count=1 -run <TestX> ./<one package>/`; never a package pattern, never two runs at once.
- Tests that need a model script `internal/stubllm` (never an `httptest` upstream); TUI/session claims go through `internal/tuitest`.
- An ADR change is a dated amendment named on the record's Status line (AGENTS.md *Where knowledge lives*).
- Bubble Tea v2 names only (`tea.KeyPressMsg`, `msg.String()`).

**Regression check (2026-12-12, 5d7189161):**
- 1: guard folded — ADR 0012 joins `Refines:`; ADR 0096's actual sentences named; refines `adr-0012-amend-0721` (d) and `adr-0012-amend-1210` ("only a user act grants")
- 2: recast — the built-in rule rides the allow-rule set as layer `built-in`; no `domain.Config` field; re-check: guards folded — exported word reader, leading `cd` and `$` refused, ctx-bounded git read, empty-set returns, trust-guard Goal wording; binding exclusion in `terminalRulesCovering`
- 4: recast — `allowRulesFromOptions` appends `domain.BuiltInAllowRules()`; the live apply re-installs the set; re-check: guard folded — pinned config, settings-row and project_cmd tests in Files, widened `-run`, `BuiltIn` casing
- 5: guard folded — no adopt, reject or remove; the row reads the live value; yields to `docs/layout/settings-screen-layout.md` (125-132) and the `allowRuleRows` comment; re-check: recast — row listed only while the key is on (yields to the layout spec); not removable; count surface `allowRulesSummary`
- 6: recast — the run test turns the rule on through `spec.Config.AllowRules`; re-check: guard folded — skip without git; no upstream tracking; the run test builds its own spec
- 7: guard folded — widened grep; `docs/manual/commands.md` joins the scope
- 8: guard folded — supersedes, by the owner's ratified Bench gate, the ship-off rule (AGENTS.md hard invariant; `docs/manual/configuration.md` §"The ship-off keys") for this wording
- 9: guard folded — Acceptance reads the issue's Log

## 1. Record the built-in Allow rule decision as ADR 0115 — ✅ DONE (2026-12-12)

NOTES (2026-12-12): consequential edit — .capcom/knowledge/decisions/adr-0012/adr-0012-amend-0721.md: made necessary by the item's own scope rule (its grep for "user act" hits (d)'s "The only thing that ever loosens is a user act"); dated ADR 0115 blockquote added under (d), though the item's Files line omits the file
NOTES (2026-12-12): ADR 0096's "grant the user made" sits in adr-0096.md's Amends header line (a grep hit); its blockquote goes under the record's summary paragraph, since a header line cannot carry one
NOTES (2026-12-12): ADR 0115 decision 3 reads the header's match call as "a first positional, when there is one, names a configured remote", so a bare `git fetch` and `git fetch --all` (an allowlisted flag that takes no remote) are covered; item 2 should match that reading
NOTES (2026-12-12): ADR 0115 decision 3 states that any leading `cd`, even one into the workspace, takes a line out of the built-in rule's match (per the plan's item 2 re-check, "leading `cd` ... refused"); a user rule keeps `adr-0096-amend-1010`'s `cd` allowance

**What:**
**Goal:** `capcom know show "ADR 0115" --with-children` prints a record "Built-in Allow rules" (Context, Decision, Consequences, Rejected children) stating every ratified call of this plan's header that concerns the git rule; ADR 0113 and ADR 0096 each name the refinement on their Status line and carry a dated `> **Amended 2026-12-12 (ADR 0115).**` blockquote under the paragraph it changes (ADR 0096: "rules are the user's own or adopted"; ADR 0113: the decision naming what answers an escalation).
**Approach (assumed at the header base):** `capcom know add --parent decisions` for `adr-0115` and its four children, following the layout of `.capcom/knowledge/decisions/adr-0114/`; header lines `Status:` and `Refines: ADR 0113, ADR 0096`. Rejected: a fetch+pull default (merge runs hooks and drivers the trust guard does not check); interactive-only (headless runs would keep failing a needed fetch); a plain word-prefix match (`git fetch --upload-pack=<cmd>` runs a program).
**Regression guard.** ADR 0115 also refines ADR 0012: add it to `Refines:` (`Refines: ADR 0113, ADR 0096, ADR 0012`), with a dated blockquote under `adr-0012-amend-1210` (bullets 1, 3 and 4: "an Allow rule the user wrote or adopted", "only a user act grants", "a rule the user made") and its Status line, plus ADR 0113 decision 10 ("a rule the user wrote or adopted"). For ADR 0096 the quoted "rules are the user's own or adopted" is not in the record: amend decision 2 ("written by hand"), decision 3 ("only the user's own answers build it") and `adr-0096-amend-1210` ("global or adopted project"). Scope is the rule — every sentence `grep -n 'wrote or adopted\|user made\|user act\|global or adopted\|user.s own answers'` hits in adr-0012*, adr-0096*, adr-0113* (children included); this refines the documented "only a user act grants" (`adr-0012-amend-0721` (d), `adr-0012-amend-1210`) for the built-in rule.
**Files:** .capcom/knowledge/decisions/adr-0115.md; .capcom/knowledge/decisions/adr-0115/ (four children); .capcom/knowledge/decisions/adr-0113.md; .capcom/knowledge/decisions/adr-0113/adr-0113-decision.md; .capcom/knowledge/decisions/adr-0096.md; .capcom/knowledge/decisions/adr-0096/adr-0096-decision.md; .capcom/knowledge/decisions/adr-0096/adr-0096-amend-1210.md; .capcom/knowledge/decisions/adr-0012.md; .capcom/knowledge/decisions/adr-0012/adr-0012-amend-1210.md
**Read first:** .capcom/knowledge/decisions/adr-0113/adr-0113-decision.md — decision 5, decision 10; .capcom/knowledge/decisions/adr-0096/adr-0096-decision.md — decision 2, decision 3; .capcom/knowledge/decisions/adr-0096/adr-0096-amend-1210.md;
  .capcom/knowledge/decisions/adr-0012/adr-0012-amend-1210.md; .capcom/knowledge/decisions/adr-0012/adr-0012-amend-0721.md — (d); .capcom/knowledge/decisions/adr-0114.md — Status/Refines header layout
**Tests:** none (docs only).
**Acceptance:**
- `capcom know show "ADR 0115" --with-children` prints the record and four children
- `capcom check` reports no problems
- `grep -n 'ADR 0115' .capcom/knowledge/decisions/adr-0113.md .capcom/knowledge/decisions/adr-0096.md .capcom/knowledge/decisions/adr-0012.md` hits all three Status lines
**Commit:** `docs(adr): record built-in Allow rules as ADR 0115`

## 2. Cover an escalated `git fetch` with a built-in rule in the engine — ✅ DONE (2026-12-12)

NOTES (2026-12-12): internal/eventjson/decode.go left unchanged — allowRulesFrom (and encode.go) carry an AllowRule's layer as a plain string with no validation, so `built-in` already round-trips; internal/sidepanel names no layer.
NOTES (2026-12-12): consequential edit — internal/agent/doc.go: made necessary by the new internal/agent/builtinrules.go (the package map names every file's role).
NOTES (2026-12-12): the built-in matcher also refuses a remote name holding anything but ASCII letters, digits, `-`, `_` and `.` (or led by `-`/`.`), mirroring git's valid_remote_nick so a positional can only be read as a nickname; a configured remote with such a name asks. The step-aside match lower-cases the config key before matching gitconfigkeys.WriteViewSource (via security.GitCommandConfigName), erring towards asking.
NOTES (2026-12-12): the shared reader readAllowLine (allowmatch.go) now owns the empty-line and empty-command refusals allowCandidates did in its loop; MatchAllowRules/SuggestAllowRules answers are unchanged.

**What:** Recast at the regression check (2026-12-12).
**Goal:** With the installed allow-rule set including the built-in rule (`domain.BuiltInAllowRules()`) and no user or project rules, an escalated (`unconfined: true`) `terminal` call `git fetch -q origin` in a repository with a configured `origin` is answered without asking the Approver; its `ApprovalEvent` carries `Decision: domain.ApprovalAllowedByRule` and one rule whose `String()` is ``built-in rule `git fetch` ``. Every form the header's Match and Step-aside calls exclude is not answered by the built-in rule (an escalated one in a repository with a transport-trust key is refused by the trust guard first; any other gate asks). With the installed set excluding the built-in rule, nothing changes.
**Depends on:** item 1.
**Approach (assumed at the header base):** add `AllowRuleBuiltIn AllowRuleLayer = "built-in"` beside `AllowRuleGlobal` in `internal/domain/config.go`, and one table `domain.BuiltInAllowRules()` (the single source the agent and item 5's settings rows read). New file `internal/agent/builtinrules.go` holds the stricter matcher; `allowRulesCovering` (`internal/agent/dispatch.go`) appends a built-in rule after `terminalRulesCovering` finds none of the user's. Parse the line with the parser `security.MatchAllowRules` already uses (no second shell parser); honour the same `AllowSite.Workdir` refusal (ADR 0114 D5). Read remotes and step-aside keys through `readRepoLocalConfig` (`internal/agent/escalationguard.go`) — no new git config reader. Check `internal/eventjson` encode/decode and `internal/sidepanel` accept the new layer value.
**Regression guard.** Recast the switch — there is no `domain.Config.BuiltInAllowRules` field. The built-in rules are ordinary `domain.AllowRule` entries with layer `AllowRuleBuiltIn`, returned by `domain.BuiltInAllowRules()` and installed through the existing allow-rule set (`Agent.SetAllowRules`, `treeAllowRules`, the `lateEngine.pendingAllowRules` replay in cmd/apogee/wire_engine.go), so they are live, tree-wide and survive an unbound Bind. `allowRulesCovering` matches a rule of layer `built-in` only with the stricter matcher in `internal/agent/builtinrules.go`, never with `security.MatchAllowRules`'s word prefix. The Goal's "field true / field false" becomes "the installed set includes / excludes the built-in rule". Add `AllowRuleBuiltIn` to the root package's AllowRuleLayer aliases beside AllowRuleGlobal/AllowRuleProject (apogee.go) so cmd/apogee can name it; update Files.
**Regression guard.** The word-prefix exclusion sits in `terminalRulesCovering` (internal/agent/dispatch.go) — a rule of layer `built-in` never reaches `security.MatchAllowRules`; only the stricter matcher can cover it, so `git fetch <url>` is never covered by the built-in rule's Text. Neither `allowRulesCovering`'s `len(rules) == 0` return nor `terminalRulesCovering`'s `len(texts) == 0` return may skip the built-in check: a set holding only built-in rules is still matched.
**Regression guard.** No second parser: export one word reader from internal/security/allowmatch.go (e.g. `AllowCommandWords(command, site) ([][]string, bool)` over the scan `allowCandidates` uses, returning every simple command, leading `cd`s kept), tested in `allowmatch_test.go`. The matcher refuses a line holding anything beside the one `git fetch` command (a leading `cd` included) and any word containing `$`.
**Regression guard.** Thread ctx from `approve` into `allowRulesCovering`. Spawn git only after the words match syntactically; read through `readRepoLocalConfig` at `a.escalationWorkdir` under `a.escalationGitEnv`, bounded by `escalationTrustTimeout`; a failed or timed-out read = not covered (asks). Test the transport-trust rows at the matcher level (or through a non-escalated Ask-before gate) and assert the escalated case keeps `refuseUntrustedEscalation`'s refusal.
**Files:** internal/security/allowmatch.go; internal/security/allowmatch_test.go; internal/domain/config.go; apogee.go; internal/agent/builtinrules.go; internal/agent/builtinrules_test.go; internal/agent/dispatch.go; internal/agent/dispatch_test.go; internal/eventjson/decode.go
**Read first:** internal/agent/dispatch.go — approve, allowRulesCovering, terminalRulesCovering, allowRulesPhrase; internal/security/allowmatch.go — MatchAllowRules, allowCandidates, AllowSite, isWorkdirInRoot; internal/agent/escalationguard.go — refuseUntrustedEscalation, escalationTrustCheck, readRepoLocalConfig, escalationWorkdir, escalationGitEnv, escalationTrustTimeout;
  internal/agent/agent.go — allowRuleSet, treeAllowRules, SetAllowRules; internal/domain/config.go — AllowRuleLayer, AllowRule.String; internal/gitconfigkeys/keys.go — WriteViewSource, Anchored; internal/gitconfigkeys/trust.go — IsTransportTrustKey;
  internal/agent/dispatch_test.go — TestAllowRuleAnswersAnEscalatedCall, ruleTerminal, newRuleAgent, autoConfigWS
**Tests:** table in `builtinrules_test.go` — covered: `git fetch`, `git fetch -q origin`, `git fetch --prune origin main`; not covered: `git fetch https://example.invalid/x`, `git fetch ../other`, `git fetch --upload-pack=x origin`, `git -C ../x fetch`, `git -c a=b fetch`, `git fetch origin; rm -f x`, `cd sub && git fetch origin`, `git fetch origin $X`, `git fetch nosuchremote`, `git pull`, `git push`, repo with local `core.sshCommand`, repo with local `http.proxy`, workdir outside the workspace, built-in rule not in the installed set, a set holding only the built-in rule (covered), a failed config read; `allowmatch_test.go` covers the exported reader; `dispatch_test.go` mirrors `TestAllowRuleAnswersAnEscalatedCall` for the built-in case (asked=false, ran unconfined, rule layer `built-in`) in a workspace that ran `git init` + `git remote add origin`, skipping without git.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'BuiltIn|AllowRule' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/eventjson/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Allow' ./internal/security/`
- `go build ./...`
**Commit:** `feat(agent): answer an escalated git fetch with a built-in Allow rule`

## 3. Run a built-in-answered git line with the git neutralisers — ✅ DONE (2026-12-12)

NOTES (2026-12-12): gitconfigkeys gains exported `ConfigPair`, `ConfigPairsFromArgs` (turns `-c key=value` argv into pairs; a bare `-c key` reads as `true`, as git reads it) and `CommandScopeEnv` (numbers pairs after the inherited GIT_CONFIG_COUNT via inheritedConfigCount); CredentialManagerOverride now numbers its entries through CommandScopeEnv (overridePairs returns []ConfigPair) — same output, one writer, rather than exporting inheritedConfigCount and re-writing the numbering in internal/tools.
NOTES (2026-12-12): tests added beyond the plan's Files: internal/gitconfigkeys/credhelper_test.go (TestConfigPairsFromArgs, TestCommandScopeEnv) and internal/agent/dispatch_test.go (TestBuiltInRuleMarksTheCallContext; ruleTerminal gains a `builtIn` recorder) — the latter pins that only a built-in-rule answer carries the new marker into the tool, which the `-run 'BuiltIn' ./internal/agent/` Acceptance runs.
NOTES (2026-12-12): consequential edit — internal/gitconfigkeys/doc.go: made necessary by internal/tools now building neutralisers from the Neutralisers table and by the new CommandScopeEnv builder (the package doc names every consumer and builder).
NOTES (2026-12-12): the marker is a second context key (domain.WithBuiltInRuleAnswered / BuiltInRuleAnswered), installed in executeGate beside WithRuleAnswered when a covering rule has layer `built-in`; only Terminal reads it (the built-in rule covers `terminal` alone, never console_open). A bogus inherited GIT_CONFIG_COUNT leaves the env unchanged, as CredentialManagerOverride does: every git the line starts fails on it before any hook.

**What:**
**Goal:** A `terminal` call whose covering rules include a built-in rule runs with an environment whose `GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_<n>`/`GIT_CONFIG_VALUE_<n>` pairs carry every `gitconfigkeys.NeutraliserArgs(EveryCall)` and `NeutraliserArgs(NetworkCall)` setting plus `gc.auto=0`, `maintenance.auto=false`, `fetch.recurseSubmodules=false`, appended after any pairs the inherited environment already carries; a call answered only by user or project rules, or by the user, gets no such pairs.
**Depends on:** item 2.
**Approach (assumed at the header base):** a context marker set beside `domain.WithRuleAnswered` in `executeGate` when a covering rule has layer `built-in` (`internal/domain/confinement.go`); `Terminal.Execute` applies a new `builtInGitEnv` next to `scrubRuleAnsweredEnv` in `internal/tools/exec_common.go`. Convert the `-c key=value` argv from `gitconfigkeys.NeutraliserArgs` — never restate the keys. Reuse the inherited-count logic of `gitconfigkeys` (`inheritedConfigCount`, exporting it if needed) rather than a second parser.
**Files:** internal/domain/confinement.go; internal/agent/dispatch.go; internal/tools/exec_common.go; internal/tools/exec_common_test.go; internal/tools/terminal.go; internal/gitconfigkeys/credhelper.go
**Read first:** internal/agent/dispatch.go — executeGate; internal/domain/confinement.go — WithRuleAnswered, RuleAnswered; internal/tools/terminal.go — (*Terminal).Execute; internal/tools/exec_common.go — scrubRuleAnsweredEnv;
  internal/gitconfigkeys/keys.go — Neutralisers, NeutraliserArgs, EveryCall, NetworkCall; internal/gitconfigkeys/credhelper.go — inheritedConfigCount, CredentialManagerOverride
**Tests:** env with no inherited pairs → pairs 0..n with `core.hooksPath=` first; env with `GIT_CONFIG_COUNT=2` → new pairs start at index 2 and the count is updated; marker absent → env unchanged; one end-to-end-in-package test runs a real `git fetch` built-in-answered against a local bare remote whose repo has an executable `.git/hooks/reference-transaction` and asserts the hook never ran.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'BuiltInGit|RuleAnswered' ./internal/tools/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'BuiltIn' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/gitconfigkeys/`
**Commit:** `feat(tools): run a built-in-answered git line with hooks and program keys neutralised`

## 4. Add the `builtin-allow-rules` config key and wire it to every Driver — ✅ DONE (2026-12-12)

NOTES (2026-12-12): the live-apply test (TestBuiltInAllowRulesRowReinstallsTheSet) lives in cmd/apogee/wire_settings_test.go beside the other settings-row apply tests, a file the item's Files line did not name.
NOTES (2026-12-12): liveSettings.holdInForce (wire_settings.go) now also carries the `builtin-allow-rules` switch onto the holder, and installSnapshot (projectrules.go) re-installs the set when that switch moved even though project.Diff's Allow did not, so a settling keeps the holder a Firing composes from and the engine on one set.
NOTES (2026-12-12): the global-only/default/off resolution is pinned by TestBuiltInAllowRulesIsGlobalOnly (internal/config/config_test.go); headless's installed set by TestProjectCmdHeadlessInstallsTheBuiltInAllowRules; the settings-row fixture leaves the key unset, so its row reads `false`.

**What:** Recast at the regression check (2026-12-12).
**Goal:** `builtin-allow-rules` is a registry key (bool, default `true`, editable, global-only), documented in the template and the manual, live-applied from `/settings`, and every Driver's installed allow-rule set (`projectConfig` for the TUI, headless and firings) includes `domain.BuiltInAllowRules()` while it is true; a project config that sets it is ignored like every global-only key.
**Depends on:** item 2.
**Approach (assumed at the header base):** follow `retry-carries-reasoning` end to end, with a default-true registry row like `tool-call-repair`: `fileConfig` field and `Options` field (`internal/config/config.go`, `internal/config/options.go`), registry row (`internal/config/registry.go`, zero `Class` = global-only), template entry in registry order (`internal/config/defaults/config.yaml`; its `allow:` comment "Default: no rules" becomes a line naming the built-in `git fetch` rule and this key), live apply entry in `cmd/apogee/wire_settings.go`, and `allowRulesFromOptions` in `cmd/apogee/wire_config.go` appending the built-in rules. Manual: one key entry in `docs/manual/configuration.md` (the full §allow rewrite is item 7).
**Regression guard.** `allowRulesFromOptions` (cmd/apogee/wire_config.go) appends `domain.BuiltInAllowRules()` after the global and adopted rules when `builtin-allow-rules` is true; the live apply re-installs the effective set through the same path `settleAllowRules` / `installAllowRulesFrom` (cmd/apogee/projectrules.go) use; headless, daemon and firings get it through `projectConfig`. Tests assert on the installed rule set, not on a Config field.
**Regression guard.** The new row reds pins outside the original Files: `owns["builtin-allow-rules"]` (registry_test.go); `everyKeyFileConfig` sets it false, the TestEveryConfigKeyReachesTheOptions want-set gains the field and `wantDefaults` gains it true (config_test.go); TestSettingsRowsFormatEffectiveValues' `want` gains the row (settingsrows_test.go); TestProjectCmdHeadlessIsSilentAboutProposedRules asserts no project-layer rule rides `spec.Config.AllowRules` rather than an empty set. One casing, `BuiltIn`, names the Options field (`BuiltInAllowRules`) and every new test.
**Files:** internal/config/config.go; internal/config/options.go; internal/config/registry.go; internal/config/defaults/config.yaml; internal/config/config_test.go; internal/config/registry_test.go; cmd/apogee/wire_settings.go; cmd/apogee/wire_config.go; cmd/apogee/projectrules.go; cmd/apogee/settingsrows_test.go; cmd/apogee/project_cmd_test.go; docs/manual/configuration.md
**Read first:** cmd/apogee/wire_config.go — allowRulesFromOptions, engineAllowRules, projectConfig; cmd/apogee/wire_settings.go — settingsTable, mirrorSetting, landSetting, applyRetryCarriesReasoning, liveSettings.holdInForce; cmd/apogee/projectrules.go — installSnapshot, installAllowRulesFrom, followReloadedAllowRules;
  cmd/apogee/wire_engine.go — lateEngine.Bind, pendingAllowRules; internal/config/registry.go — KeyRegistry (tool-call-repair row), ClassGlobalOnly; internal/config/config_test.go — wantDefaults, TestEveryConfigKeyReachesTheOptions, everyKeyFileConfig; internal/config/registry_test.go — TestRegistrySetIsTheInverseOfRead;
  cmd/apogee/settingsrows_test.go — TestSettingsRowsFormatEffectiveValues; cmd/apogee/project_cmd_test.go — TestProjectCmdHeadlessIsSilentAboutProposedRules
**Tests:** registry/template drift tests pass with the pins above updated; default resolves true; `builtin-allow-rules: false` in the global file → the installed rule set excludes the built-in rule; the key in a project config does not change the effective value; a live `/settings` edit re-installs the effective set (built-in rule added or removed) without a restart.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Registry|Template|BuiltIn|GlobalOnly|Default|Precedence|EveryConfigKey|FieldCopy|SpliceScalarSetting' ./internal/config/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestManualDocumentsEverySettingsKey|BuiltIn|LiveSettings|TestProjectCmd|TestSettingsRows|TestSettingsTable|TestEveryEditableSettingKeyHasAnApply' ./cmd/apogee/`
**Commit:** `feat(config): add builtin-allow-rules, on by default`

## 5. Show the built-in rule in the `/settings` Allow rules section — ✅ DONE (2026-12-12)

NOTES (2026-12-12): re-derived from "the section's source is settingsHost.Rows (wire_options.go)" — the live value the row reads lives in liveSettings.allowRules (cmd/apogee/wire_settings.go), which now fills a new config.OfferedAllowRules.BuiltIn from config.LiveBuiltInAllowRules(s.now); wire_options.go needed no change.
NOTES (2026-12-12): re-derived from "allowRulesSummary alone is the count surface" — the `allow` row reads through offeredAllowRules / the registry row (internal/config/registry.go), so offeredAllowRules fills BuiltIn; the row's bare Read (no offer) stays the `allow:` field alone, because TestFieldCopyMovesOnlyItsOwnField pins that each row's Read moves only with its own key. Every surface reads ReadOf (ReadOffer), which names the built-in rule.
NOTES (2026-12-12): consequential edit — internal/tui/settingsapply.go: made necessary by the new SettingRuleBuiltIn state; settingsRemoveRule does nothing for a non-removable rule, a backstop to settingsResettable.
NOTES (2026-12-12): consequential edit — cmd/apogee/settingsedit_test.go: made necessary by the summary naming the built-in rule (default on); the pinned `allow` reload value "1 proposed" follows to "1 built-in, 1 proposed", as the item's "pinned strings follow" guard directs for allowRulesSummary.
NOTES (2026-12-12): consequential edit — docs/layout/settings-screen-layout.md: made necessary by the built-in row; the Allow rules paragraph names the row, its value, mark, pointer, inert keys and legend, and keeps "a session with no rules shows no such section".
NOTES (2026-12-12): the built-in row is Editable false with a new pointer `switch with builtin-allow-rules` (SettingRow's contract: EditPointer non-empty exactly when not Editable); new legend settingsRuleBuiltInHint ("↑/↓ select · esc close"); settingsResetArmedHint left as is, since the armed state is unreachable on that row.
NOTES (2026-12-12): ruleRows (projectrules_test.go) skips the built-in state so the existing section maps stay about file rules; the built-in row is asserted by TestSettingsRowsListTheBuiltInAllowRuleWhileTheKeyIsOn (settingsrows_test.go) and TestProjectRuleRemoveRefusesABuiltInAllowRule.
NOTES (2026-12-12): since the offered `allow` summary now moves with `builtin-allow-rules`, a hand edit that flips only that key also reports `allow` in the watched re-read's applied list; followReloadedAllowRules then re-installs the same set — harmless, but the journal shows an `allow` line beside the key's own.

**What:** Recast at the regression check (2026-12-12).
**Goal:** While `builtin-allow-rules` is true the `/settings` Allow rules section lists ``built-in rule `git fetch` `` with source "default", live; with the key off the row is absent (with no other rules, no section, per the layout spec) and the off state shows on the key's own settings row. The row offers neither adopt, reject nor remove, and the `allow` row's summary (`allowRulesSummary`) names it apart from the user's and the project's rules.
**Depends on:** items 2 and 4.
**Approach (assumed at the header base):** extend `allowRuleRows` / `allowRuleRow` / `allowRuleDesc` in `cmd/apogee/settingsrows.go`, reading `domain.BuiltInAllowRules()` (no second list) and `tui.SettingFromDefault`; add a rule state if the existing `tui.SettingRule*` states cannot express "built-in" — it must be neither `adoptable` nor `rejectable` (`internal/tui/tui.go`).
**Regression guard.** The built-in row offers no adopt, reject or remove: `configHost.RemoveRule` (cmd/apogee/projectrules.go), which today sends every non-`global` layer to `removeProjectRule`, must refuse a `built-in` layer rule; tested. Whether the row is listed reads the live value item 4 installs, not the startup Options. The decision does not supersede `docs/layout/settings-screen-layout.md` (125-132) or the `allowRuleRows` comment (`cmd/apogee/settingsrows.go`), which say a session with no rules shows no Allow rules section and ⌫ removes from the file: the item yields to them.
**Regression guard.** The built-in row is listed only while `builtin-allow-rules` is true; with the key off the row is absent, the section follows the spec's no-rules rule, and the off state is visible on the `builtin-allow-rules` key's own settings row.
**Regression guard.** `settingsResettable` (internal/tui/settings.go), true for every `SettingRule` row, skips the built-in state, and the rule legends (`settingsRuleHint`, `settingsRuleInForceHint`) and `settingsResetArmedHint` drop "⌫ remove" there. With the key on by default, TestSettingsHostRowsAppendTheAllowRulesSection's counts (`len(registry)+2+4`, "registry rows alone") and the `ruleRows` maps (projectrules_test.go) count the built-in row, or `ruleRows` skips that layer. The count surface is `allowRulesSummary` (internal/config/allow.go); its pinned strings (allow_test.go, settingsrows_test.go "1 rule, 1 proposed") follow.
**Files:** cmd/apogee/settingsrows.go; cmd/apogee/settingsrows_test.go; cmd/apogee/wire_options.go; cmd/apogee/projectrules.go; cmd/apogee/projectrules_test.go; internal/tui/tui.go; internal/tui/settings.go; internal/tui/settings_test.go; internal/config/allow.go; internal/config/allow_test.go
**Read first:** cmd/apogee/settingsrows.go — allowRuleRows, allowRuleRow, allowRuleDesc; cmd/apogee/wire_options.go — settingsHost.Rows; internal/tui/settings.go — settingsResettable, settingsRuleInForceHint, settingsResetArmedHint; internal/tui/settingsapply.go — settingsReset, settingsRemoveRule, settingsAdoptRule;
  internal/tui/tui.go — SettingRuleState, adoptable, rejectable; cmd/apogee/projectrules.go — configHost.RemoveRule, removeProjectRule; cmd/apogee/projectrules_test.go — TestSettingsHostRowsAppendTheAllowRulesSection, ruleRows;
  internal/config/allow.go — allowRulesSummary
**Tests:** rows with key on → built-in row live; key off → no built-in row (no other rules → no Allow rules section) and the key's own row reads off; adopt, reject and ⌫ on the row arm nothing (a tui test named `TestSettingRule…`); `configHost.RemoveRule` refuses a `built-in` layer rule; the row appears and disappears with a live flip of the value item 4 installs, not the startup Options; the `allow` summary names it.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'AllowRule|SettingsRows' ./cmd/apogee/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'SettingRule' ./internal/tui/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'AllowRules' ./internal/config/`
**Commit:** `feat(settings): list the built-in git fetch rule under Allow rules`

## 6. Drive the built-in rule through the TUI and an unattended run — ✅ DONE (2026-12-12)

**What:** Recast at the regression check (2026-12-12). Test-only. In `cmd/apogee/e2e_escalation_test.go`, beside `TestE2EEscalationAllowRuleAnswersWithoutAPane`: a workspace that is a git repository whose `origin` is a local bare repository; a stubllm script (new fixture under `cmd/apogee/testdata/stubllm/`) sends an escalated `git fetch -q origin` → no approval pane, the transcript shows the exact string ``approval allowed by built-in rule `git fetch`: terminal``, the call ran; the same script with `git push origin HEAD` → a pane appears; with `builtin-allow-rules: false` in the config → the fetch shows a pane. In `internal/run/run_test.go`, beside `TestOnceRunsAnEscalationACoveringRuleAnswers`: `Once` with `domain.BuiltInAllowRules()` as its only `spec.Config.AllowRules` runs an escalated fetch; with them left out the escalation is denied. POSIX only, like its neighbours.
**Regression guard.** The internal/run test turns the rule on by putting `domain.BuiltInAllowRules()` in `spec.Config.AllowRules` and off by leaving it out — there is no Config bool.
**Regression guard.** Both tests skip when `exec.LookPath("git")` fails, beside the Windows skip and `skipWithoutPOSIXShell` (as cmd/apogee/e2e_gitstatus_test.go does). The TUI workspace adds `origin` with no upstream tracking (or sets `ui: git-fetch: false`), so the footer fetch (`gitFetchWanted`, internal/tui/gitstatus.go) never races the model's fetch on the refs lock; the run test builds its own spec, since `escalationSpec` hardcodes `escalatedTouchArgs`.
**Depends on:** items 3, 4 and 5.
**Files:** cmd/apogee/e2e_escalation_test.go; cmd/apogee/testdata/stubllm/escalation-builtin.yaml; internal/run/run_test.go
**Read first:** cmd/apogee/e2e_escalation_test.go — TestE2EEscalationAllowRuleAnswersWithoutAPane, assertEscalationRan, watchApprovalPanes; cmd/apogee/e2e_support_test.go — launchTUIInWith, e2eWorkspace; cmd/apogee/e2e_approval_test.go — sidePanelOffConfig;
  internal/run/run_test.go — escalationSpec, TestOnceRunsAnEscalationACoveringRuleAnswers, TestOnceDeniesAnEscalationNoRuleCovers; internal/run/harness_test.go — skipWithoutPOSIXShell; internal/tui/transcript.go — addApproval;
  internal/tui/gitstatus.go — gitFetchWanted, armGitFetch
**Tests:** the tests above.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestE2EEscalation' ./cmd/apogee/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestOnce.*Escalation' ./internal/run/`
**Commit:** `test(e2e): drive the built-in git fetch rule through the TUI and an unattended run`

## 7. Document the built-in rule in the manual and the glossary — ✅ DONE (2026-12-12)

NOTES (2026-12-12): item 4 had already added a short `builtin-allow-rules` paragraph under §"Commands that run without asking"; it was expanded in place (match, step-aside, every Driver, transcript and JSON line, `/settings` row, switch) rather than duplicated, and §"One call may leave the fence" gained a short "A plain `git fetch` is answered by default" paragraph pointing at it.

**What:**
**Goal:** `docs/manual/configuration.md` §"Commands that run without asking — `allow:`" and §"One call may leave the fence — escalation" describe the built-in `git fetch` rule: what it covers and what makes it step aside, that it answers in every Driver, its transcript line, its `/settings` row and the `builtin-allow-rules` switch; the `Allow rule` and `Escalation` glossary Notes name the built-in layer. Every sentence in those places that says rules are only the user's own or adopted (rule: any prose claiming a rule is "only written by hand", "yours", or one of two layers — find with `grep -n 'global rule\|written by hand\|project rule' docs/manual/configuration.md .capcom/knowledge/glossary/glossary-safety/*.md`) is corrected.
**Depends on:** items 4 and 5.
**Approach (assumed at the header base):** edit in place; Notes via their files under `.capcom/knowledge/glossary/glossary-safety/` (`allow-rule.md`, `escalation.md`), then `capcom check`.
**Regression guard.** The Goal's grep is narrower than its rule; find with `grep -n 'global rule\|written by hand\|project rule\|yours\|global or adopted\|row counts' docs/manual/configuration.md docs/manual/commands.md .capcom/knowledge/glossary/glossary-safety/*.md`, which also hits configuration.md's "Rules in `~/.apogee/config.yaml` are yours and live as written", "A rule — global or adopted — that covers its command line" and "The `/settings` row counts the live rules and the proposed ones". The rule, not the grep, stays the scope. `docs/manual/commands.md` §"Allow rules have a section of their own" ("A session with no rules shows no such section", "`live` for one of your global rules", backspace removes) is corrected too.
**Files:** docs/manual/configuration.md; docs/manual/commands.md; .capcom/knowledge/glossary/glossary-safety/allow-rule.md; .capcom/knowledge/glossary/glossary-safety/escalation.md
**Read first:** docs/manual/configuration.md — "Commands that run without asking — `allow:`", "One call may leave the fence — escalation"; .capcom/knowledge/glossary/glossary-safety/allow-rule.md; .capcom/knowledge/glossary/glossary-safety/escalation.md;
  docs/manual/commands.md — "Allow rules have a section of their own"; cmd/apogee/docs_settings_test.go — TestManualDocumentsEverySettingsKey
**Tests:** none (docs); the settings-key drift test still passes.
**Acceptance:**
- `capcom check` reports no problems
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestManualDocumentsEverySettingsKey' ./cmd/apogee/`
- `grep -n 'built-in rule' docs/manual/configuration.md .capcom/knowledge/glossary/glossary-safety/allow-rule.md` hits both
**Commit:** `docs(manual): describe the built-in git fetch Allow rule`

## 8. Tell the model the network is open in a box whose policy leaves it open — ✅ DONE (2026-12-12)

NOTES (2026-12-12): consequential edit — docs/manual/configuration.md: made necessary by the new `unconfined` wording; one sentence in §"One call may leave the fence — escalation" says the description tells the model the network is open inside the fence.
NOTES (2026-12-12): the `justification` property is now a shared const (`terminalJustificationProperty`) concatenated into both escalation variants, so the deny variant stays byte-identical without duplicating that line; `terminal_test.go` pins the two `unconfined` texts and that the variants differ in nothing else.
NOTES (2026-12-12): no domain test was added for `ConfinementBox.NetworkOpen` (the plan's Files list none); it is covered through `TestEscalationToolMenuOffersTheVariantOnlyInConfinedAuto`'s empty and non-empty `ConfineNetworkAllow` rows.

**What:** Fixes `needless-network-escalation` (the model escalates `curl` because nothing says the network is open; it is not closed by this plan).
**Goal:** In the escalation cell (Auto, confinement on, a backend that fences the filesystem), the `terminal` schema's `unconfined` description reads exactly — when the session's `domain.ConfinementBox` has an empty `NetworkAllow` — "Optional; true asks to run this one call outside the workspace confinement, for a command that needs what the box withholds: a write outside the workspace, or your credentials and logins (a git push or fetch with your credentials, a CLI login). The network is open inside the box, so a download or web request (curl, wget) runs without it. The call waits for the user's approval, or an Allow rule's, and does not run on a no. Leave it unset for every other call." With a non-empty `NetworkAllow` it is today's text byte-identical; outside the cell the plain schema is byte-identical. ADR 0113 D3 carries a dated amendment blockquote saying the description varies only by the box's network policy.
**Approach (assumed at the header base):** add `func (b ConfinementBox) NetworkOpen() bool` in `internal/domain/confinement.go`; keep the existing const as the deny variant beside a new open-variant const in `internal/tools/terminal.go`; widen `terminalSchema` and `(*Terminal).SchemaForEscalation` / the `tools.EscalationSchemaOffering` interface to take the network fact; `offeredSchema` (`internal/agent/escalation.go`) passes `a.confinementBox().NetworkOpen()`. Producers/consumers of the schema bytes: `toolMenu` (`internal/agent/loop.go`), `NoteIgnoredArguments` (`internal/agent/dispatch.go`), every implementer of `EscalationSchemaOffering`, `TestEscalationToolMenuOffersTheVariantOnlyInConfinedAuto`.
**Regression guard.** `offeredSchema` (`internal/agent/escalation.go`) is a free function with no receiver: it takes the network fact as a parameter; `toolMenu` (`internal/agent/loop.go`) reads `a.confinementBox().NetworkOpen()` ONCE before its loop, next to `escalation`, and passes it, and `executeToolDemotable` (`internal/agent/dispatch.go`) passes it too. Every test caller of `SchemaForEscalation` (`internal/tools/argroles_test.go`, `internal/tools/ignoredargs_test.go`) passes an explicit network fact. The open variant drops "a package fetch" — a confined call seeds only TMPDIR/GOCACHE/XDG_CACHE_HOME under scratch (`subprocess.scratchEnvEntries`), so `go mod download`, npm and cargo still fail confined — reading "(curl, wget)", and `terminal_test.go` pins that exact text. This wording ships on for every model, Bypass included, before bench evidence: by the owner's ratified Bench gate it supersedes, for this text, the ship-off rule of AGENTS.md's hard invariant and `docs/manual/configuration.md` §"The ship-off keys", and the ADR 0113 D3 amendment names that.
**Files:** internal/domain/confinement.go; internal/tools/terminal.go; internal/tools/terminal_test.go; internal/tools/argroles_test.go; internal/tools/ignoredargs_test.go; internal/agent/escalation.go; internal/agent/escalation_test.go; internal/agent/loop.go; internal/agent/dispatch.go; .capcom/knowledge/decisions/adr-0113.md; .capcom/knowledge/decisions/adr-0113/adr-0113-decision.md
**Read first:** internal/tools/terminal.go — terminalEscalationProperties, terminalSchema, EscalationSchemaOffering, (*Terminal).SchemaForEscalation; internal/agent/escalation.go — offeredSchema, offersEscalation; internal/agent/loop.go — toolMenu; internal/agent/dispatch.go — confinementBox, confinementBoxOf, executeToolDemotable;
  internal/domain/confinement.go — ConfinementBox, Config.ConfinementBox; internal/agent/escalation_test.go — escalationAgent, TestEscalationToolMenuOffersTheVariantOnlyInConfinedAuto, TestEscalationToolMenuFollowsALiveSwitch;
  internal/tools/terminal_test.go — TestTerminalPlainSchemaIsUnchanged, TestTerminalEscalationSchemaDeclaresTheEscalationArguments; internal/tools/argroles_test.go — escalationVariantTool, TestBuiltinToolArgRolesNameSchemaKeys
**Tests:** `terminal_test.go` pins both variants' exact text (the open one without "a package fetch"); `escalation_test.go`: confined Auto with empty `ConfineNetworkAllow` → menu carries the open variant, with a non-empty one → the deny variant, Ask-before → plain schema; `contextcost.golden` unchanged (Ask-before fixture).
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Escalation|Terminal' ./internal/tools/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Escalation|TestContextCostGolden' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Confinement' ./internal/domain/`
- `grep -n 'Amended 2026-12-12' .capcom/knowledge/decisions/adr-0113/adr-0113-decision.md` hits the D3 blockquote
- `capcom check` reports no problems
**Commit:** `fix(tools): say the network is open inside the box in the unconfined description`

## 9. File the network-escalation bench arm — ✅ DONE (2026-12-12)

**What:**
**Goal:** An open capcom issue `network-escalation-bench-arm` describes the apogee-sim arm comparing the item-8 wording against the base wording in confined Auto (a curl-only check task and a credentialed `git push`/`fetch` task), with an Acceptance of fewer `unconfined: true` network-only calls and no drop in `git push`/`fetch` escalations; `needless-network-escalation` depends on it and carries a log entry naming item 8's commit wording and the arm.
**Depends on:** item 8.
**Approach (assumed at the header base):** shape after `.capcom/issues/agentbench-efficiency-findings/efficiency-keys-bench-arm.md` ("apogee-sim work, not apogee"); `capcom create --id network-escalation-bench-arm`, `capcom dep add needless-network-escalation network-escalation-bench-arm`, `capcom log needless-network-escalation …`.
**Regression guard.** The Goal's log entry is checked: Acceptance runs `capcom show needless-network-escalation --section log`, whose Log names the arm and item 8's commit subject.
**Files:** .capcom/issues/network-escalation-bench-arm.md; .capcom/issues/needless-network-escalation.md
**Read first:** .capcom/issues/agentbench-efficiency-findings/efficiency-keys-bench-arm.md — body shape, Acceptance; .capcom/issues/needless-network-escalation.md — Acceptance (bench comparison bullet); capcom — create --id, dep add, log, dep list
**Tests:** none.
**Acceptance:**
- `capcom show network-escalation-bench-arm` prints the issue
- `capcom dep list needless-network-escalation` names the arm
- `capcom show needless-network-escalation --section log` shows a Log entry naming `network-escalation-bench-arm` and item 8's commit subject
- `capcom check` reports no problems
**Commit:** `chore(issues): file the network-escalation bench arm`
