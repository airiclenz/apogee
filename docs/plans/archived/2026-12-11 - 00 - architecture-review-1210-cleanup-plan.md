# Plan — architecture review 2026-12-10: the five open cards
**Goal:** Close the five open cards from `docs/reviews/architecture-review-2026-12-10.html` (#1, #3, #6, #7, #9). Each rule that is spelled at several sites today gets one owner: the confined git login, the dial facts, the server-move reset, the footer click controls and the Firing/probe dial seams.
**Date:** 2026-12-11
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** f6abace20

**Sources:** `docs/reviews/architecture-review-2026-12-10.html` (cards 1, 3, 6, 7, 9); issues `confined-git-login-scattered`, `dial-facts-per-field`, `server-move-resets-scattered`, `footer-controls-hand-wired`, `discovery-seams-split-binding`; `docs/design/test-drivers.md`; `docs/design/confinement-execution-contract.md`; `layout.md`.
`capcom know show`: `"ADR 0056" --with-children` (D3, amend-1203, amend-1210, amend-1210b); `"ADR 0113"` (D9); `"ADR 0083" --with-children` (part 4 and its 2026-09-30 amendment); `"ADR 0031"`; `"ADR 0010"`; `"ADR 0078"` (D7); `"ADR 0024" --with-children` (amend-1111, amend-1205); `"ADR 0011"`; `"ADR 0027"`; `"ADR 0053"`.

**Ratified design calls:**
- **ADR 0083 part 4 (owner, 2026-12-11):** amend it with a dated amendment. The Firing beat seam and `probe.Discover` take the dial whole; the six arrival sites and the hand-ranked `EffortDialect` stand.
- **Fallback move (owner, 2026-12-11):** a fallback takes the fallback's own state: its advertised models and effort tell from the landing beat, failures and failure text reset, the server reported up as `/server` does; `everOnline` is kept so the offline debounce applies.
- **Footer gates (owner, 2026-12-11):** keep today's split. Mode needs a live state; git and model answer with their busy note while a decision is pending.
- **Dial facts (owner, 2026-12-11):** one plain `domain.Dial` (fields `Endpoint, APIKey, Wire, RequestExtra, APIPrefix`, all `string`, no methods), embedded in `domain.Config`, `agent.UpstreamSpec`, `agent.DelegationTarget` and `upstreamBinding`, and aliased as `apogee.Dial`. Driver composite literals change.
- **Login module (writer, 2026-12-11):** a new leaf package `internal/gitlogin` that imports only the standard library and `gitconfigkeys`, never `subprocess`, `gitexec`, `security` or `tools`. `GIT_TERMINAL_PROMPT=0` stays tied to the GCM override alone (amend-1210).
- **Mode control (writer, 2026-12-11):** the mode row of the footer table carries an opener, not a verb; no `/mode` command is added.
- **Firing beat dialect (writer, 2026-12-11):** the binding the seam gets carries the entry's `EffortDialect`; probe and label discovery keep an empty model hint.

**Standing requirements:** skills: coding-standards. Bubble Tea v2 names only (`tea.KeyPressMsg`); the `Model` is copied by value (ADR 0011).
This box is a Raspberry Pi: never run `go test -race` or `-cover` over a whole package or pattern; run single tests (`GOMEMLIMIT=2GiB go test -count=1 -run 'TestX' ./pkg/`); never two test runs at once. A test that needs a model scripts `internal/stubllm`, never an `httptest` upstream closure; TUI claims go through `internal/tuitest` (`docs/design/test-drivers.md`).

**Out of scope:** a `/mode` command; issue `safe-commands-queued`; caching footer layouts across hover hits; folding `Model`, `StreamIdleTimeout` or `ServerName` into `domain.Dial`; effort fields in probe output; host-side git env (`gitNoPromptEnv`, `cmd/release` `nonInteractiveEnv`).

**Regression check (2026-12-11, f6abace20):**
- 1: guard folded
- 2: guard folded
- 3: guard folded
- 4: guard folded (supersedes the observeServer and firingInputs.beat docs in wire_firing.go)
- 5: guard folded
- 6: guard folded (writer decision plus the Goal reword, Acceptance greps and CHANGELOG sidecar)
- 7: guard folded (writer decision plus the Goal reword, Acceptance awk and CHANGELOG sidecar)
- 8: guard folded (writer decision plus the Goal reword, Acceptance awk and CHANGELOG sidecar)
- 9: guard folded
- 10: guard folded (writer decision plus the comment rule, Goal reword and Acceptance greps); yields to ADR 0083 part 4's 2026-09-30 amendment
- 11: guard folded
- 12: guard folded (writer decision plus fold-test placement, clampSelection, the comment rule and the fallover Acceptance)
- 13: guard folded
- 14: guard folded

## 1. gitlogin produces the confined git login env — ✅ DONE (2026-12-11)

NOTES (2026-12-11): `subprocess.credentialManagerOverride` keeps its name but now takes `(ctx, handle, dir, environ)` and returns the parsed `[]gitconfigkeys.CredentialHelper` (the host-side read only); `ConfinementHandoff` takes `cmd.Environ()` once before Confine, feeds it to both the read and `gitlogin.ConfinedEnv`, and appends the result after Confine, so the env order (environ, askpass, override, prompt-off, seed) is unchanged; prepare returns `login.PromptOff`.
NOTES (2026-12-11): `docs/design/confinement-execution-contract.md` (~line 1478) still places `askpassReset` in `internal/subprocess/credentialoverride.go` and the prompt-off in `CredentialManagerOverride`; left for item 3 (Record the login module in the docs), which owns that blockquote.

**What:**
**Goal:** `internal/gitlogin` owns the confined git child's login env: `ConfinedEnv` returns the askpass reset, then the GCM override pairs when GCM is configured, then `GIT_TERMINAL_PROMPT=0` only with the override, plus a `Login` value saying whether prompt-off was applied. `gitconfigkeys.CredentialManagerOverride` returns config pairs only. A confined spawn's env is byte-for-byte what it was before.
**Approach (assumed at the header base):** add `gitlogin.ConfinedEnv(helpers []gitconfigkeys.CredentialHelper, environ []string) ([]string, Login)` with `type Login struct{ PromptOff bool }`. Move `askpassReset` and its `gitAskpassVariable`/`sshAskpassVariable` consts out of `internal/subprocess/credentialoverride.go` into gitlogin. Drop the `terminalPromptVariable` append from `CredentialManagerOverride`. `subprocess.credentialManagerOverride` keeps only the host-side read (`handle.ReadGitConfig` on `domain.WithoutConfinement(ctx)`, nil reader means no read); `ConfinementHandoff` appends what `ConfinedEnv` returns, in the same order as today (environ, askpass, override, prompt-off, seed). The prepare hook still returns a bool in this item.
**Regression guard.** `assertHelpersRunWithOverride` has no expected env: append `GIT_TERMINAL_PROMPT=0` to `withOverride` (the run env built at credhelper_test.go:384), the same way `promptOff` already does for the run without the override. Without it `git credential fill` with no helper answering opens /dev/tty and hangs when the suite runs from an interactive terminal.
**Files:** internal/gitlogin/doc.go, internal/gitlogin/env.go, internal/gitlogin/env_test.go, internal/gitconfigkeys/credhelper.go, internal/gitconfigkeys/credhelper_test.go, internal/gitconfigkeys/doc.go, internal/subprocess/credentialoverride.go, internal/subprocess/subprocess.go, internal/subprocess/doc.go
**Read first:** internal/subprocess/subprocess.go — ConfinementHandoff, run (prepare call, SubprocessResult literal); internal/subprocess/credentialoverride.go — credentialManagerOverride, askpassReset; internal/gitconfigkeys/credhelper.go — CredentialManagerOverride, inheritedConfigCount, overridePairs; internal/subprocess/subprocess_test.go — TestConfinementHandoff ("credential override goes ahead of the seed", "no credential override without Git Credential Manager"), stubGitConfigReader, TestRunSubprocessConfinedRunReportsTheCredentialOverride; internal/gitconfigkeys/credhelper_test.go — TestCredentialManagerOverride, TestCredentialManagerOverride_MatchesEveryGCMSpelling, assertHelpersRunWithOverride; internal/gitconfigkeys/doc.go; internal/subprocess/doc.go
**Tests:**
- `TestCredentialManagerOverride` rows lose their trailing `GIT_TERMINAL_PROMPT=0`; `assertHelpersRunWithOverride` appends it to `withOverride`, its run env with the override.
- New `TestConfinedEnv` table: no GCM gives askpass only and `PromptOff=false`; GCM gives askpass, pairs, prompt-off and `PromptOff=true`; a malformed `GIT_CONFIG_COUNT` gives askpass only.
- Every `TestConfinementHandoff` exact-env subtest and `TestRunSubprocessConfinedRunReportsTheCredentialOverride` pass unchanged.
**Acceptance:**
- `go build ./... && go vet ./internal/gitlogin/ ./internal/gitconfigkeys/ ./internal/subprocess/`
- `go test -count=1 ./internal/gitlogin/ ./internal/gitconfigkeys/`
- `go test -count=1 -run 'TestConfinementHandoff|TestConfinedSpawnEnvironment|TestRunSubprocessConfinedRun|TestRunSubprocessOverrideNeverTouches' ./internal/subprocess/`
- `go list -deps ./internal/gitlogin/ | grep -E 'internal/(subprocess|gitexec|security|tools)$'` prints nothing
**Commit:** `refactor(gitlogin): produce the confined git child's login env in one package`

## 2. gitlogin reads a failed run as a box-blocked login — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the moved identifiers drop their `git` prefix inside package gitlogin to avoid stutter: `gitLoginFailureTexts` -> `loginFailureTexts`, `gitOtherFailurePrefixes` -> `otherFailurePrefixes`, `hasGitOtherFailureLine` -> `hasOtherFailureLine`.
NOTES (2026-12-11): internal/tools/console_open.go needed no change — `_, err := prepare(cmd)` compiles unchanged against the hook's new `(gitlogin.Login, error)` return, so it is not in FILES.
NOTES (2026-12-11): TestBlocked adds one row beyond the copied tools rows ("network verb with empty output without prompt-off" -> false) to pin that the verb-only arm needs PromptOff.
NOTES (2026-12-11): consequential edit — internal/gitlogin/doc.go: made necessary by adding Login.Blocked to the package (the package doc described only ConfinedEnv).

Depends on item 1.

**What:**
**Goal:** whether a confined run's failure was a blocked git login is decided by `gitlogin.Login.Blocked(Outcome)`; `SubprocessResult` carries a `GitLogin gitlogin.Login` and no `OverrideApplied` field; the tools package keeps only the label wording. The model sees the same labels as before.
**Approach (assumed at the header base):** move `gitLoginFailureTexts`, `gitOtherFailurePrefixes` and `hasGitOtherFailureLine` from `internal/tools/exec_common.go` into `internal/gitlogin/verdict.go`. Add `type Outcome struct{ ExitCode int; Confined, TimedOut bool; Output string; RanNetworkVerb bool }` and `func (l Login) Blocked(o Outcome) bool` with today's `gitLoginFailed` logic, including the verb-only arm that needs the override. The prepare hook in `ConfinementHandoff` returns `gitlogin.Login`; `run` stores it on `SubprocessResult.GitLogin`; `consolePrepare` (internal/tools/console_open.go) adapts. `gitLoginFailed` becomes one call to `Blocked`; `RanNetworkVerb` still comes from `security.RunsGitNetworkVerb` in tools. `gitLoginLabelStem`, `gitLoginLabel` and `confinementFailureLabel` stay in tools unchanged.
**Regression guard.** Every `prepare` caller in subprocess_test.go (:243, :286, :315, :393) reads `.PromptOff`, and the two funnel tests read `res.GitLogin.PromptOff` (:816, :846). The recognition rows are copied into `TestBlocked`, not moved: `TestTerminal_GitLoginLabel` keeps every row (`OverrideApplied: true` becomes `GitLogin: gitlogin.Login{PromptOff: true}`; no field where the row had none), so the tools adapter's `Outcome` mapping (`TimedOut`, `Confined`) stays pinned.
**Files:** internal/gitlogin/verdict.go, internal/gitlogin/verdict_test.go, internal/subprocess/subprocess.go, internal/subprocess/subprocess_test.go, internal/tools/exec_common.go, internal/tools/console_open.go, internal/tools/terminal_test.go
**Read first:** internal/tools/exec_common.go — gitLoginFailed, gitLoginFailureTexts, gitOtherFailurePrefixes, hasGitOtherFailureLine, confinementFailureLabel; internal/tools/terminal.go — subprocessToolResult, Terminal.Execute (security.RunsGitNetworkVerb); internal/subprocess/subprocess.go — SubprocessResult.OverrideApplied, ConfinementHandoff, run; internal/tools/console_open.go — consolePrepare (compiles unchanged: `_, err := prepare(cmd)`); internal/tools/terminal_test.go — TestTerminal_GitLoginLabel, TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager; internal/subprocess/subprocess_test.go — TestConfinementHandoff, TestConfinedSpawnEnvironmentDependsOnNoHostCredentialHelper, TestRunSubprocessOverrideNeverTouchesAnUnconfinedRun; internal/tools/python_exec_test.go — TestPythonExec_ConfinementLabelsNeverNameEscalation
**Tests:**
- New gitlogin `TestBlocked` table holds copies of the recognition rows of `TestTerminal_GitLoginLabel` (timeout, verb-only without override, failing-test output, merge conflict, unconfined run).
- `TestTerminal_GitLoginLabel` keeps every row, with `GitLogin: gitlogin.Login{PromptOff: true}` where a row had `OverrideApplied: true`; `TestGitLoginLabelEndsByTheEscalationOffer`, `TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager` and `TestTerminal_ConfinedGitSkipsTheAskpassProgram` pass unchanged.
- The subprocess_test.go `prepare` callers (`TestConfinementHandoff`, `TestConfinedSpawnEnvironmentDependsOnNoHostCredentialHelper`) read `.PromptOff`; the funnel tests `TestRunSubprocessConfinedRunReportsTheCredentialOverride` and `TestRunSubprocessOverrideNeverTouchesAnUnconfinedRun` read `res.GitLogin.PromptOff`.
**Acceptance:**
- `go build ./... && go vet ./internal/gitlogin/ ./internal/subprocess/ ./internal/tools/`
- `go test -count=1 ./internal/gitlogin/`
- `go test -count=1 -run 'GitLogin|ConfinedGit|LabelsFollowTheEscalation|PythonExec_Confinement|ConsoleOpen' ./internal/tools/`
- `go test -count=1 -run 'TestConfinementHandoff|TestRunSubprocessConfinedRun|TestConfinedSpawnEnvironment|TestRunSubprocessOverrideNeverTouches' ./internal/subprocess/`
- `grep -rn OverrideApplied --include=*.go .` prints nothing
**Commit:** `refactor(gitlogin): decide a box-blocked login in gitlogin, not in tools`

## 3. Record the login module in the docs — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the contract's 2026-12-03 and 2026-12-10 blockquotes were corrected in place (OverrideApplied -> SubprocessResult.GitLogin / PromptOff; askpassReset now in internal/gitlogin/env.go; GIT_TERMINAL_PROMPT=0 attributed to gitlogin.ConfinedEnv, not CredentialManagerOverride), and a new "Amended 2026-12-11" blockquote names internal/gitlogin as owner of the env and the verdict.
NOTES (2026-12-11): the other code comments the guard grep covers (subprocess.go, credentialoverride.go, gitconfigkeys doc/credhelper, exec_common.go) were already correct after items 1 and 2; only the subprocessToolResult doc comment in terminal.go needed a change. docs/manual/configuration.md states behaviour only and is unchanged.

Depends on item 2.

**What:**
**Goal:** the confinement execution contract, the code comments and ADR 0056 name `internal/gitlogin` as the owner of the confined git login env and verdict; no doc or comment names `SubprocessResult.OverrideApplied` or says `CredentialManagerOverride` sets prompt-off.
**Approach (assumed at the header base):** rewrite the login paragraphs of `docs/design/confinement-execution-contract.md`; fix the doc comments in `internal/tools/terminal.go` that describe the login label's inputs. Add a dated amendment Note `adr-0056-amend-1211` (`capcom know add --id adr-0056-amend-1211 --parent adr-0056`) saying the env and the verdict now live in `gitlogin`, with no change to D3 or to amend-1203/1210/1210b. Name it on the record's Status line and in its reading-order list. Rule for the guard: every comment or doc line naming `OverrideApplied`, or giving `CredentialManagerOverride` the prompt-off entry, is updated (`grep -rn 'OverrideApplied\|terminal prompts disabled\|GIT_TERMINAL_PROMPT' --include=*.go --include=*.md internal docs`).
**Regression guard.** The Goal covers live text only — `internal/`, `docs/design/`, `docs/manual/`; historical text that names `OverrideApplied` (adr-0056-amend-1203, `docs/plans/archived/`) stays as written. Acceptance checks it: `grep -rn 'OverrideApplied' --include=*.go --include=*.md internal docs/design docs/manual` prints nothing.
**Files:** docs/design/confinement-execution-contract.md, internal/tools/terminal.go, .capcom/knowledge/decisions/adr-0056.md, .capcom/knowledge/decisions/adr-0056/adr-0056-amend-1211.md
**Read first:** docs/design/confinement-execution-contract.md — the 2026-12-03 Git Credential Manager note and its "Amended 2026-12-10" blockquote (§2.x, names OverrideApplied, askpassReset, CredentialManagerOverride + GIT_TERMINAL_PROMPT=0); .capcom/knowledge/decisions/adr-0056.md — Status line, reading-order list; .capcom/knowledge/decisions/adr-0056/adr-0056-amend-1203.md, adr-0056-amend-1210.md; internal/tools/terminal.go — subprocessToolResult doc comment (gitLoginFailed, gitLoginLabel); docs/manual/configuration.md — "A confined command's git skips Git Credential Manager" (still accurate: it states behaviour, not code owners)
**Closes:** confined-git-login-scattered
**Tests:** none (docs and comments only).
**Acceptance:**
- `capcom check`
- `capcom know show "ADR 0056" | grep -q amend-1211`
- `go build ./internal/tools/`
- `grep -rn 'OverrideApplied' --include=*.go --include=*.md internal docs/design docs/manual` prints nothing
**Commit:** `docs(confinement): name gitlogin as the confined git login's owner`

## 4. The Firing beat seam takes the binding — ✅ DONE (2026-12-11)

NOTES (2026-12-11): probecontext_test.go, wire_config_test.go and wire_firing_secrets_test.go needed no edit — they pass `firingBeat` by name, whose signature changed in wire_firing_test.go.
NOTES (2026-12-11): TestFiringConfigBeatsTheSubAgentServerOnItsOwnEndpoint's primary entry now names `api-prefix: /` so the new stubBeat.apiPrefixes record is asserted against a non-empty prefix beside the existing endpoint assertion.

**What:**
**Goal:** `firingInputs.beat` and `observeServer` take `(ctx, upstreamBinding)` and return a `heartbeat.Beat`, the same shape as `fallbackLander.beat`; a nil seam beats the entry on its full binding, its `EffortDialect` included; ADR 0083 part 4 carries a dated amendment lifting "the four-argument `firingInputs.beat` seam stands".
**Approach (assumed at the header base):** in `cmd/apogee/wire_firing.go`, change the `beat` field type and `observeServer` to `func(ctx context.Context, dial upstreamBinding) heartbeat.Beat { return dial.Monitor().Beat(ctx) }`. `firingConfig` passes `bindingOfEntry(in.entry, apiKey)` with `Model` set to `spec.Model`; the hand-ranked forced dialect in `firingConfig` stays. Update the no-op literal in `cmd/apogee/schedule.go` and every test double: `firingBeat` and `stubBeat.discover` (wire_firing_test.go), plus the beat literals in entryrank_test.go, naming_test.go, probecontext_test.go, wire_config_test.go and wire_firing_secrets_test.go. Append to `.capcom/knowledge/decisions/adr-0083/adr-0083-part-4.md` a `> **Amended 2026-12-11 (review 2026-12-10 #9).**` blockquote: the seam takes the binding and probe takes the dial (item 5); the six arrival sites, the three `Resolve*` ladders and the hand-ranked `EffortDialect` stand. Name it on ADR 0083's Status line.
**Regression guard.** Every comment that describes the beat seam's positional args or says the own-server beat carries no forced dialect is reworded (`grep -n 'observeServer\|firingInputs.beat\|no forced\|apiPrefix' cmd/apogee/*.go`). This supersedes the observeServer doc's deliberately unforced own-server beat (wire_firing.go:370-376) and the firingInputs.beat wire/apiPrefix doc (:89-91); archived plan 2026-09-30-02 is historical and stays. Acceptance checks the amendment by grep.
**Files:** cmd/apogee/wire_firing.go, cmd/apogee/schedule.go, cmd/apogee/wire_firing_test.go, cmd/apogee/entryrank_test.go, cmd/apogee/naming_test.go, cmd/apogee/probecontext_test.go, cmd/apogee/wire_config_test.go, cmd/apogee/wire_firing_secrets_test.go, .capcom/knowledge/decisions/adr-0083/adr-0083-part-4.md, .capcom/knowledge/decisions/adr-0083.md
**Read first:** cmd/apogee/wire_firing.go — firingInputs.beat, observeServer, firingConfig (effortDialect ranking, routing.Beat); cmd/apogee/dial.go — bindingOfEntry, upstreamBinding.Monitor; cmd/apogee/schedule.go — the session's beat literal in firingInputs; cmd/apogee/wire_firing_test.go — firingBeat, stubBeat.discover, TestFiringConfigDefaultsItsSeams, TestFiringConfigBeatsAnEntryOnItsAPIPrefix (assert the new test on routing.Beat.EffortSupport.Dialect, not cfg.EffortDialect, which the hand-rank already sets pre-item); cmd/apogee/entryrank_test.go — TestEntryRankFiringDoors beat literals; cmd/apogee/naming_test.go — TestFiringConfigNamesARoutedChildOnTheSubAgentServer beat literals; cmd/apogee/fallback.go — fallbackLander.beat (target shape); .capcom/knowledge/decisions/adr-0083/adr-0083-part-4.md — 2026-09-30 amendment
**Tests:**
- `stubBeat` records `dial.Endpoint` and `dial.APIPrefix`; the existing endpoint assertions read them.
- New `TestFiringConfigBeatsAnEntryOnItsEffortDialect` (stubllm): the nil seam's beat carries the entry's forced dialect.
**Acceptance:**
- `go build ./... && go vet ./cmd/apogee/`
- `go test -count=1 -run 'TestFiringConfigBeatsAnEntryOnItsAPIPrefix' ./cmd/apogee/`, then the same single-test form for `TestFiringConfigDefaultsItsSeams`, `TestFiringConfigBeatsAnEntryOnItsEffortDialect`, `TestEntryRankFiringDoors`, `TestFiringConfigNamesARoutedChildOnTheSubAgentServer`
- `capcom check`
- `grep -n 'Amended 2026-12-11' .capcom/knowledge/decisions/adr-0083/adr-0083-part-4.md && grep -n '2026-12-11' .capcom/knowledge/decisions/adr-0083.md`
**Commit:** `refactor(firing): pass the Firing beat seam the whole upstream binding`

## 5. Probe takes the dial; label discovery is a dial.go projection — ✅ DONE (2026-12-11)

NOTES (2026-12-11): `apogee probe`'s discovery now also carries the entry's forced `effort-dialect:` (monitorOptions, as the plan's approach names); provider discovery only overrides the returned EffortSupport with it, which the probe report never reads, so the report is unchanged.
NOTES (2026-12-11): TestDial_LabelDiscoveryKeepsEveryDialFact first fails if any upstreamBinding field is left zero in its fixture (it fills Price on top of projectedBinding), so a field added later must be filled there and is then proven carried by labelDiscovery.

Depends on item 4.

**What:**
**Goal:** `probe.Discover` takes `(ctx, endpoint, apiKey string, dial ...provider.Option)`; `probe.Inputs` carries the dial as `Dial []provider.Option` instead of separate `Wire` and `APIPrefix`; `probe model`'s label discovery builds its binding through a `dial.go` method that copies the binding and clears only `Model` and `RequestExtra`, so a future dial field reaches it by default.
**Approach (assumed at the header base):** add `func (b upstreamBinding) monitorOptions() []provider.Option` in `cmd/apogee/dial.go` (forced dialect, wire, prefix); `Monitor()` uses it. `upstreamBinding.probeDial` sets `Endpoint`, `APIKey` and `Dial = b.monitorOptions()`. In `internal/probe/discovery.go`, `Discover` builds `provider.NewClient(endpoint, "", append([]provider.Option{provider.WithAPIKey(apiKey)}, dial...)...)` with an empty model hint, and reads `Discovery.Wire` from `client.Wire()`. `GatherHost` (host.go) passes `in.Dial`. Replace the hand literal in `cmd/apogee/probemodel.go` with `binding.labelDiscovery().Client()`, where `labelDiscovery` is the new dial.go method.
**Regression guard.** End state: `probe.Inputs` carries the dial as `Dial []provider.Option` and has no `Wire` or `APIPrefix` field. Acceptance checks the projection: `grep -n 'labelDiscovery()' cmd/apogee/probemodel.go` returns a hit and `grep -n 'upstreamBinding{' cmd/apogee/probemodel.go` returns none.
**Files:** internal/probe/discovery.go, internal/probe/host.go, internal/probe/discovery_test.go, internal/probe/host_test.go, cmd/apogee/dial.go, cmd/apogee/dial_test.go, cmd/apogee/probemodel.go
**Read first:** internal/probe/discovery.go — Discover, Discovery.Wire; internal/probe/host.go — Inputs, GatherHost, Discovery.propsLine, Host.apiKeyLine (read Discovery.Wire, only == WireAnthropic); cmd/apogee/dial.go — upstreamBinding.Monitor, probeDial; cmd/apogee/probemodel.go — label discovery literal, binding := bindingOfEntry; cmd/apogee/dial_test.go — TestDial_ProbeDialCarriesTheDialFields, projectedBinding; internal/probe/discovery_test.go — TestDiscoverOnTheAnthropicWireCarriesItsHeadersAndSkipsProps (Inputs.Wire); internal/probe/host_test.go — the two APIPrefix: "/" Inputs literals; internal/provider/client.go — Client.Wire, Client.ModelsPath
**Tests:**
- `TestDial_ProbeDialCarriesTheDialFields` applies `in.Dial` to `provider.NewClient` and reads back `Wire()` and `ModelsPath()`.
- New `TestDial_LabelDiscoveryKeepsEveryDialFact`: a fully filled binding projects with only `Model` and `RequestExtra` cleared.
- Probe tests pass options and stay on stubllm.
**Acceptance:**
- `go build ./... && go vet ./internal/probe/ ./cmd/apogee/`
- `go test -count=1 -run 'TestDiscover|TestGatherHost' ./internal/probe/`
- `go test -count=1 -run 'TestDial_ProbeDialCarriesTheDialFields' ./cmd/apogee/`, then the same form for `TestDial_LabelDiscoveryKeepsEveryDialFact`, `TestProbeCommandDiscoversUnderTheEntrysAPIPrefix`, `TestProbeModelLabelDiscoveryAsksUnderTheEntrysAPIPrefix`, `TestProbeModelSendsTheConfiguredAPIKey`
- `grep -n 'labelDiscovery()' cmd/apogee/probemodel.go` returns a hit; `grep -n 'upstreamBinding{' cmd/apogee/probemodel.go` returns none
**Closes:** discovery-seams-split-binding
**Commit:** `refactor(probe): take the dial as provider options and project the label discovery`

## 6. domain.Dial, embedded in Config — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the five fields' doc comments moved onto the fields of the new `domain.Dial` type (where godoc shows them for every later embedder) rather than onto Config's embedded-field comment, which gets a short pointer to them instead; the Wire doc's "like EffortDialect above" now reads "like Config.EffortDialect", since that field no longer sits above it.

Depends on item 5.

**What:**
**Goal:** `internal/domain` defines `type Dial struct{ Endpoint, APIKey, Wire, RequestExtra, APIPrefix string }` (no methods, no tags); `domain.Config` embeds it and declares no `Endpoint`/`APIKey`/`Wire`/`RequestExtra`/`APIPrefix` field of its own; the root package exports `type Dial = domain.Dial`; every `Config` composite literal that sets a dial field spells it through `Dial: domain.Dial{…}` (or `apogee.Dial{…}`).
**Approach (assumed at the header base):** move the five fields' doc comments onto the embedded field's comment in `internal/domain/config.go`; field reads (`cfg.Endpoint`) keep compiling through promotion. Fix the one non-test literal in `internal/agent/redact.go` and the test literals: root `apogee_test.go`, `benchreadiness_test.go`, `example_test.go`; cmd/apogee `confinement_e2e_test.go`, `dial_test.go`, `projectrules_test.go`, `wire_helpers_test.go`, `undo_test.go`; internal/agent `harness_test.go`, `live_delegate_cap_test.go`, `serverbinding_test.go`, `wire_test.go`; internal/run `harness_test.go`, `live_test.go`; internal/tui `command_test.go`, `e2e_test.go`, `smoke_live_test.go`, `workflowblock_test.go`. Mechanical: change no other line.
**Regression guard.** the Files line lists every path in full (no "plus the test files listed above"). Acceptance checks the alias and that `Config` keeps no dial field of its own (a kept own field shadows the embedded one and still builds). This breaks the embedder API (`apogee.Config{Endpoint: …}` stops compiling; example_test.go:358 is the godoc example), so the item's CHANGELOG sidecar carries a `Changed:` entry naming the new `apogee.Dial` and the literal spelling `apogee.Config{Dial: apogee.Dial{…}}`.
**Files:** internal/domain/config.go, apogee.go, internal/agent/redact.go, apogee_test.go, benchreadiness_test.go, example_test.go, cmd/apogee/confinement_e2e_test.go, cmd/apogee/dial_test.go, cmd/apogee/projectrules_test.go, cmd/apogee/wire_helpers_test.go, cmd/apogee/undo_test.go, internal/agent/harness_test.go, internal/agent/live_delegate_cap_test.go, internal/agent/serverbinding_test.go, internal/agent/wire_test.go, internal/run/harness_test.go, internal/run/live_test.go, internal/tui/command_test.go, internal/tui/e2e_test.go, internal/tui/smoke_live_test.go, internal/tui/workflowblock_test.go
**Read first:** internal/domain/config.go — Config (Endpoint, APIKey, Wire, RequestExtra, APIPrefix field docs); apogee.go — Config, UpstreamSpec, DelegationTarget aliases; internal/agent/redact.go — liveSecretValues; internal/agent/serverbinding_test.go — bindingParent, cellsOf; example_test.go — Example_armReaction; apogee_alias_internal_test.go — domainAliases
**Tests:** no new behaviour; every package's tests must compile and the named ones pass.
**Acceptance:**
- `go build ./... && go vet . ./internal/domain/ ./internal/agent/ ./internal/run/ ./internal/tui/ ./cmd/apogee/`
- `go test -count=1 -run 'TestNewDialsTheConfiguredAPIPrefix|TestSecretValues' ./internal/agent/`
- `go test -count=1 -run 'Example' .`
- `grep -n '^type Dial = domain.Dial' apogee.go` returns a hit; `awk '/^type Config struct/,/^}/' internal/domain/config.go | grep -E '^[[:space:]]+(Endpoint|APIKey|Wire|RequestExtra|APIPrefix)[[:space:]]'` prints nothing
**Commit:** `refactor(domain): carry the dial facts as one embedded Dial in Config`

## 7. UpstreamSpec embeds domain.Dial — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the five per-field docs on UpstreamSpec (switch-specific: endpoint required, key replaced outright, each "" applied rather than skipped) were folded into one doc comment on the embedded `domain.Dial` field, keeping those switch contracts; the general meaning of each fact stays on `domain.Dial`'s own fields. `UpstreamSpec.binding()` is unchanged (it takes the promoted fields' addresses).
NOTES (2026-12-11): gofmt split the one-line `SwitchUpstream` func literal in background_test.go's table onto three lines once the literal grew.

Depends on item 6.

**What:**
**Goal:** `agent.UpstreamSpec` embeds `domain.Dial` and declares no `Endpoint`/`APIKey`/`Wire`/`RequestExtra`/`APIPrefix` field of its own; every `UpstreamSpec` composite literal spells them through `Dial:`.
**Approach (assumed at the header base):** edit `internal/agent/rebind.go`; `UpstreamSpec.binding()` in `serverbinding.go` keeps taking field addresses (item 9 collapses it). Fix `upstreamSpec()` in `cmd/apogee/dial.go` and the test literals in internal/agent `background_test.go`, `construct_test.go`, `dialer_test.go`, `fallback_test.go`, `loop_test.go`, `orientation_test.go`, `redact_test.go`, `serverbinding_test.go`, `sharedupstream_test.go`, `switchupstream_test.go`, `turn_test.go`, `usagetally_test.go`, `wiretap_test.go` and cmd/apogee `dial_test.go`, `wire_server_test.go`. Mechanical.
**Regression guard.** the Files line lists every path in full. Acceptance checks that `UpstreamSpec` keeps no dial field of its own. `apogee.UpstreamSpec` literals change spelling, so the item's CHANGELOG sidecar carries a `Changed:` entry naming `apogee.UpstreamSpec{Dial: apogee.Dial{…}}`.
**Files:** internal/agent/rebind.go, cmd/apogee/dial.go, internal/agent/background_test.go, internal/agent/construct_test.go, internal/agent/dialer_test.go, internal/agent/fallback_test.go, internal/agent/loop_test.go, internal/agent/orientation_test.go, internal/agent/redact_test.go, internal/agent/serverbinding_test.go, internal/agent/sharedupstream_test.go, internal/agent/switchupstream_test.go, internal/agent/turn_test.go, internal/agent/usagetally_test.go, internal/agent/wiretap_test.go, cmd/apogee/dial_test.go, cmd/apogee/wire_server_test.go
**Read first:** internal/agent/rebind.go — UpstreamSpec; internal/agent/serverbinding.go — UpstreamSpec.binding, applyTo; cmd/apogee/dial.go — upstreamBinding.upstreamSpec; internal/agent/switchupstream_test.go; cmd/apogee/wire_server_test.go; apogee.go — UpstreamSpec alias
**Tests:** no new behaviour.
**Acceptance:**
- `go build ./... && go vet ./internal/agent/ ./cmd/apogee/`
- `go test -count=1 -run 'TestSwitchUpstream|TestServerBindingApplyTo' ./internal/agent/`
- `awk '/^type UpstreamSpec struct/,/^}/' internal/agent/rebind.go | grep -E '^[[:space:]]+(Endpoint|APIKey|Wire|RequestExtra|APIPrefix)[[:space:]]'` prints nothing
**Commit:** `refactor(agent): carry UpstreamSpec's dial facts as one embedded Dial`

## 8. DelegationTarget embeds domain.Dial — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the five per-field docs on DelegationTarget (target-specific: endpoint required or the host latches nil, each fact the TARGET's own value with "" applied and never the parent's) were folded into one doc comment on the embedded `domain.Dial` field, which now sits first in the struct; `ServerName` keeps its place. `(*DelegationTarget).binding()` is unchanged (it takes the promoted fields' addresses; item 9 collapses it).
NOTES (2026-12-11): literals that set a single dial fact use the one-line `Dial: domain.Dial{Endpoint: …}` form (`apogee.Dial` in cmd/apogee); gofmt re-aligned the neighbouring keys in the touched literals.

Depends on item 7.

**What:**
**Goal:** `agent.DelegationTarget` embeds `domain.Dial` and declares no `Endpoint`/`APIKey`/`Wire`/`RequestExtra`/`APIPrefix` field of its own; every `DelegationTarget` composite literal spells them through `Dial:`.
**Approach (assumed at the header base):** edit `internal/agent/delegationtarget.go`; fix `delegationTarget()` in `cmd/apogee/dial.go` and the test literals in internal/agent `construct_seed_test.go`, `delegationtarget_test.go`, `dialer_test.go`, `fallback_test.go`, `fanout_test.go`, `redact_test.go`, `routedspawn_test.go`, `serverbinding_test.go`, `sharedupstream_test.go`, `subagent_test.go`, `workflowcall_test.go`, cmd/apogee `delegation_test.go`, `dial_test.go`, `naming_test.go`, `request_extra_test.go`, `wire_engine_test.go` and internal/run `run_test.go`. Mechanical.
**Regression guard.** the Files line lists every path in full and includes internal/run/run_test.go. internal/run/run_test.go:1368 and :1487 set `Endpoint` on a DelegationTarget, so Acceptance vets `./internal/run/`. Acceptance checks that `DelegationTarget` keeps no dial field of its own. `apogee.DelegationTarget` literals change spelling, so the item's CHANGELOG sidecar carries a `Changed:` entry naming `apogee.DelegationTarget{Dial: apogee.Dial{…}}`.
**Files:** internal/agent/delegationtarget.go, cmd/apogee/dial.go, internal/agent/construct_seed_test.go, internal/agent/delegationtarget_test.go, internal/agent/dialer_test.go, internal/agent/fallback_test.go, internal/agent/fanout_test.go, internal/agent/redact_test.go, internal/agent/routedspawn_test.go, internal/agent/serverbinding_test.go, internal/agent/sharedupstream_test.go, internal/agent/subagent_test.go, internal/agent/workflowcall_test.go, cmd/apogee/delegation_test.go, cmd/apogee/dial_test.go, cmd/apogee/naming_test.go, cmd/apogee/request_extra_test.go, cmd/apogee/wire_engine_test.go, internal/run/run_test.go
**Read first:** internal/agent/delegationtarget.go — DelegationTarget; internal/agent/serverbinding.go — (*DelegationTarget).binding; cmd/apogee/dial.go — upstreamBinding.delegationTarget; internal/run/run_test.go — spec.DelegationTarget literals; apogee.go — DelegationTarget alias
**Tests:** no new behaviour.
**Acceptance:**
- `go build ./... && go vet ./internal/agent/ ./internal/run/ ./cmd/apogee/`
- `go test -count=1 -run 'TestRoutedSpawn|TestDelegatedChild|TestServerBindingApplyTo' ./internal/agent/`
- `awk '/^type DelegationTarget struct/,/^}/' internal/agent/delegationtarget.go | grep -E '^[[:space:]]+(Endpoint|APIKey|Wire|RequestExtra|APIPrefix)[[:space:]]'` prints nothing
**Commit:** `refactor(agent): carry DelegationTarget's dial facts as one embedded Dial`

## 9. serverBinding states the dial as one pointer — ✅ DONE (2026-12-11)

NOTES (2026-12-11): UpstreamSpec.binding() points Dial at its value receiver's own copy (&s.Dial); (*DelegationTarget).binding() copies t.Dial first so the binding never aliases the target. The Tests line's "a rebind leaves the dial untouched; a switch replaces all five" landed as two table rows, one per half.

Depends on item 8.

**What:**
**Goal:** `agent.serverBinding` holds one `Dial *domain.Dial` in place of five `*string` fields; a nil `Dial` leaves the config's dial as it is, a non-nil one replaces it whole; `UpstreamSpec.binding()` and `DelegationTarget.binding()` state it, `RebindSpec.binding()` does not.
**Approach (assumed at the header base):** in `internal/agent/serverbinding.go`, `applyTo` becomes `if b.Dial != nil { cfg.Dial = *b.Dial }`; the two constructors set `Dial: &d` from a copy of the spec's embedded value. The absent-versus-zero rule for the ranked half is unchanged. Update the doc comment that explains presence.
**Regression guard.** End state: `serverBinding` carries the dial as one `Dial *domain.Dial` and no per-fact dial field. Acceptance checks it: `grep -nE '(Endpoint|APIKey|Wire|RequestExtra|APIPrefix) +\*string' internal/agent/serverbinding.go` prints nothing.
**Files:** internal/agent/serverbinding.go, internal/agent/serverbinding_test.go
**Read first:** internal/agent/serverbinding.go — serverBinding, applyTo, UpstreamSpec.binding, (*DelegationTarget).binding, RebindSpec.binding; internal/agent/serverbinding_test.go — TestServerBindingApplyTo, bindingCells, cellsOf, bindingParent, TestServerBindingApplyToIsPure; internal/agent/sharedupstream.go — rebind/upstream applyTo composition; internal/agent/dialer_test.go — StreamIdleTimeout projections
**Tests:** add a `TestServerBindingApplyTo` row: a rebind leaves the whole dial untouched; a switch replaces all five facts, an empty `APIPrefix` included.
**Acceptance:**
- `go build ./... && go vet ./internal/agent/`
- `go test -count=1 -run 'TestServerBindingApplyTo|TestServerBindingApplyToIsPure|TestSwitchUpstream|TestRoutedSpawn' ./internal/agent/`
- `grep -nE '(Endpoint|APIKey|Wire|RequestExtra|APIPrefix) +\*string' internal/agent/serverbinding.go` prints nothing
**Commit:** `refactor(agent): state a server binding's dial as one value`

## 10. upstreamBinding embeds domain.Dial — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the RequestExtra and APIPrefix field docs on upstreamBinding were folded into one doc comment on the embedded `domain.Dial` field (keeping the binding-specific facts: canonical JSON, the unresolved prefix spelling, comparability); the embedded field sits first, Model follows it.
NOTES (2026-12-11): bindingOfTarget and bindingOfConfig copy the source's Dial whole (`Dial: target.Dial`, `Dial: cfg.Dial`) as well as the three projections; bindingOfEntry spells `Dial: domain.Dial{…}` field by field since a config.ServerEntry is no Dial.
NOTES (2026-12-11): the dial.go file comment's "a new Client-side entry key is the binding's field and a line in this file" now names a domain.Dial field, alongside the two `new dial key` comments in upstream.go; serverstats_test.go spells its literal `domain.Dial{…}` because it does not import the root package (the other test files use `apogee.Dial{…}`).

Depends on item 9.

**What:**
**Goal:** `cmd/apogee`'s `upstreamBinding` embeds `domain.Dial` and declares no `Endpoint`/`APIKey`/`Wire`/`RequestExtra`/`APIPrefix` field of its own; the dial.go projections copy the dial whole (`cfg.Dial = b.Dial`, `UpstreamSpec{Dial: b.Dial, …}`, `DelegationTarget{Dial: b.Dial, …}`); every `upstreamBinding` composite literal spells the facts through `Dial:`.
**Approach (assumed at the header base):** edit `cmd/apogee/upstream.go` (the struct) and `cmd/apogee/dial.go` (`bindingOfEntry`, `bindingOfTarget`, `bindingOfConfig`, `fillDial`, `upstreamSpec`, `delegationTarget`; `probeDial` keeps building `probe.Inputs`). `upstreamBinding` stays comparable with `==`. Fix the test literals in `schedule_test.go`, `naming_test.go`, `title_test.go`, `dial_test.go`, `upstream_test.go`, `wire_server_test.go`, `request_extra_test.go`, `keysource_test.go`, `wire_settings_test.go`, `serverstats_test.go`, `wire_firing_test.go`. Mechanical outside dial.go.
**Regression guard.** the Files line lists every path in full. Every `upstreamBinding{` literal that sets a dial key is spelled through `Dial:`, including any items 4 and 5 left or added. Every comment saying where a new dial key goes names `domain.Dial` (`grep -rn 'new dial key' cmd/apogee`: upstream.go:49, :72). Acceptance checks `cfg.Dial = b.Dial` and no own dial field. The item yields to ADR 0083 part 4's 2026-09-30 amendment (adr-0083-part-4.md:50-51: a new dial key is one host edit — the binding's field and `cmd/apogee/dial.go`); it does not amend that text.
**Files:** cmd/apogee/upstream.go, cmd/apogee/dial.go, cmd/apogee/schedule_test.go, cmd/apogee/naming_test.go, cmd/apogee/title_test.go, cmd/apogee/dial_test.go, cmd/apogee/upstream_test.go, cmd/apogee/wire_server_test.go, cmd/apogee/request_extra_test.go, cmd/apogee/keysource_test.go, cmd/apogee/wire_settings_test.go, cmd/apogee/serverstats_test.go, cmd/apogee/wire_firing_test.go
**Read first:** cmd/apogee/upstream.go — upstreamBinding, upstreamHolder; cmd/apogee/dial.go — bindingOfEntry, bindingOfConfig, Client, Monitor, fillDial, upstreamSpec, delegationTarget, probeDial; cmd/apogee/dial_test.go — TestDial_EqualStreamIdleWindowsCompareEqual, TestDial_FillDialSetsTheDialFieldsOnly, TestDial_BindingsOfEachSource; cmd/apogee/wire_firing.go — observeServer; cmd/apogee/probemodel.go — label discovery literal; .capcom/knowledge/decisions/adr-0083/adr-0083-part-4.md — Amended 2026-09-30
**Tests:** `TestDial_EqualStreamIdleWindowsCompareEqual` still passes; add `TestDial_ProjectionsCarryTheWholeDial`, checking that a fully filled binding projects every `Dial` fact into Config, UpstreamSpec and DelegationTarget.
**Acceptance:**
- `go build ./... && go vet ./cmd/apogee/`
- `go test -count=1 -run 'TestDial_' ./cmd/apogee/`
- `grep -n 'cfg.Dial = b.Dial' cmd/apogee/dial.go` returns a hit; `awk '/^type upstreamBinding struct/,/^}/' cmd/apogee/upstream.go | grep -E '^[[:space:]]+(Endpoint|APIKey|Wire|RequestExtra|APIPrefix)[[:space:]]'` prints nothing
- `go test -count=1 -run 'TestProbeModelRequestExtra' ./cmd/apogee/`, then the same form for `TestFiringConfigCarries`, `TestE2EAPIPrefix`, `TestE2ERequestExtra`
**Closes:** dial-facts-per-field
**Commit:** `refactor(apogee): carry the host binding's dial facts as one embedded Dial`

## 11. heartbeatState owns one leave-this-server transition — ✅ DONE (2026-12-11)

NOTES (2026-12-11): leave(moveFallback) drops observedModel/observedWindow/observedDialect, and followFallback restates them from the fallback's beat right after, as it overwrote them before. The end state is the same, and the fate table records them as dropped on the fallback, not kept.
NOTES (2026-12-11): doc.go had no sendPending reset line to replace, so its `/server` paragraph gained one sentence naming [heartbeatState.leave] as the transition every server move takes.
NOTES (2026-12-11): the AST check of the three callers is a subtest ("every move goes through leave") of TestServerMoveClassifiesEveryHeartbeatField, so the Acceptance -run pattern covers it.

**What:**
**Goal:** `heartbeatState` has one `leave(move serverMove) heartbeatState` method (moves: switch, fallback, bind) that every server move goes through: the `/server` switch and a profile Move (`foldServerSwitch`), `followFallback`, and `foldServerBind`. A guard test fails when a `heartbeatState` field has no recorded fate for every move. Behaviour is unchanged in this item.
**Approach (assumed at the header base):** in `internal/tui/heartbeat.go`, `leave` is a value-in/value-out method (ADR 0011) returning a zero state plus each field the move keeps: the switch keeps `gen` and sets `switched`; the fallback keeps today's keep-set exactly; the bind keeps all but the send-pending fields. Callers keep their side effects (`armBeat`, `reportUpstream`, the fallback's baseline and settle). Replace the hand list of reset sites in the field doc, and the matching line in `internal/tui/doc.go`, with "only a server move ([heartbeatState.leave]) drops it". The guard follows `TestSessionViewHoldsEveryFieldTheBoundariesReset`: a `serverMoveFate` table per field per move with a reason, checked against `reflect.VisibleFields`, plus a fill-every-field run of `leave` for each move.
**Regression guard.** Every comment that names which server move resets or keeps a `heartbeatState` field points at [heartbeatState.leave] (`grep -n 'server move\|wholesale\|/server. switch\|reset' internal/tui/heartbeat.go internal/tui/prebound.go internal/tui/doc.go`); doc.go holds no sendPending reset line, only the `/server` paragraph. `TestServerMoveClassifiesEveryHeartbeatField` also AST-checks (`packageMethods`, as watch_test.go does) that `foldServerSwitch`, `followFallback` and `foldServerBind` call `hb.leave` and assign `m.hb` wholesale nowhere else.
**Files:** internal/tui/heartbeat.go, internal/tui/prebound.go, internal/tui/doc.go, internal/tui/heartbeat_move_test.go
**Read first:** internal/tui/heartbeat.go — heartbeatState, foldServerSwitch, followFallback, armBeat, reportUpstream; internal/tui/prebound.go — foldServerBind, bindToServer; internal/tui/watch_test.go — TestSessionViewHoldsEveryFieldTheBoundariesReset, packageMethods, fieldsWritten; internal/tui/heartbeat_test.go — TestSubmitOfflineServerMoveDropsPending; internal/tui/doc.go — the `/server` switch paragraph
**Tests:** new `TestServerMoveClassifiesEveryHeartbeatField` (fate table plus the AST check of the three callers); existing `TestServerSwitchHappyPath`, `TestServerSwitchBelievesTheFirstFailureOnTheNewServer`, `TestProfileLoadMovedTakesTheSwitchFold`, `TestFallbackSessionSeatSwitchIsNotedAndFollowed`, `TestFallbackFollowRefusedLeavesTheDisplay`, `TestSubmitOfflineServerMoveDropsPending`, `TestPreboundChoiceBindsRecordsAndEndsTheState` pass unchanged.
**Acceptance:**
- `go build ./... && go vet ./internal/tui/`
- `go test -count=1 -run 'TestServerMoveClassifiesEveryHeartbeatField' ./internal/tui/`, then the same single-test form for each existing test named above
**Commit:** `refactor(tui): route every server move through one heartbeat leave transition`

## 12. A fallback takes the fallback server's state — ✅ DONE (2026-12-11)

NOTES (2026-12-11): leave(moveFallback) also drops models, effort, reported and reportedState rather than keeping them for followFallback to overwrite; followFallback restates the offering and effort tell from the result and reports up (then clears reported), as foldServerSwitch does. The item 11 fate table's fallback column records all of these, with wanted, failures, offline, loading and lastFailure, as dropped.
NOTES (2026-12-11): the offering test also checks `/model other-model` (a model only the server left advertised) is refused as unknown after the fallback, covering the Goal's "/model <id>" half.

Depends on item 11.

**What:**
**Goal:** after a followed fallback, the `/model` picker and `/model <id>` match the fallback's advertised models; the footer and `/effort` show the fallback's effort tell; the left server's failure count, failure text, offline/loading flags and wanted flag are reset; the server is reported up as after `/server`, so a latched absent state no longer refuses `/schedule`; `everOnline` is kept.
**Approach (assumed at the header base):** add `ObservedModels` to `ServerFallbackResult` (internal/tui/tui.go), filled in `cmd/apogee/upstream.go` from the landing beat's advertised models (`landing.observed`). `leave(moveFallback)` resets the fields above; `followFallback` seeds `models` from `ObservedModels` and `effort` from `ObservedEffort`, then calls `reportUpstream` with up, as `foldServerSwitch` does. `switched` stays unset and `lastRebindFailed` still clears (adr-0024-amend-1111). Update the item 11 fate table for the fallback column.
**Regression guard.** every new test observes the state after the fallback is followed and before the beat followFallback arms lands Up (foldBeat refreshes models, effort and the published state on an Up beat), and the item's CHANGELOG sidecar claims only that window. The offering, effort and report-up tests are fold tests in internal/tui/fallback_test.go (`seededFallback` + `fakeFollow.tweak` setting `ObservedModels`/`ObservedEffort`), read before any beat folds; `TestFallbackRestartsTheOfflineDebounce` seeds one idle failure before the fallback, since a mid-Turn failure is ignored (`foldBeatFailure`'s `beatMayCount`).
`followFallback` calls `m.picker.clampSelection(m.pickerCount())` after seeding models and effort, as `foldBeat` does, so an open `/model` or `/effort` picker never highlights a row past the end. Every comment that says only a landed beat or a `/server` switch sets models, effort, the debounce or the published State, or that a fallback keeps them, is updated (`grep -n 'publish rule\|last landed beat\|/server. switch\|followFallback' internal/tui/heartbeat.go cmd/apogee/schedule.go`).
The fallover is tested in cmd/apogee/fallback_test.go: `TestTUIFallbackFalloverRunsTheHeartbeatTail` asserts `result.ObservedModels` against the backup's advertised models.
**Files:** internal/tui/heartbeat.go, internal/tui/tui.go, internal/tui/heartbeat_move_test.go, internal/tui/fallback_test.go, cmd/apogee/upstream.go, cmd/apogee/fallback_test.go, cmd/apogee/schedule.go
**Read first:** internal/tui/heartbeat.go — followFallback, foldBeat, foldBeatFailure, reportUpstream, effortSupport; internal/tui/fallback_test.go — fakeFollow, seededFallback, TestFallbackSessionSeatSwitchIsNotedAndFollowed, TestFallbackBackgroundSessionSeatSwitchIsFollowed; internal/tui/tui.go — ServerFallbackResult; cmd/apogee/upstream.go — sessionMover.fallover; cmd/apogee/fallback_test.go — TestTUIFallbackFalloverRunsTheHeartbeatTail, tuiFallbackWant; internal/tui/listsurface.go — listCursor.clampSelection, pickerView.offeringIndex; cmd/apogee/schedule.go — upstreamLatch
**Tests:**
- Each new tui test reads the state after `followFallback` and before the beat it arms lands Up.
- `TestFallbackShowsTheFallbacksOffering` (fold test in internal/tui/fallback_test.go, `seededFallback` + `fakeFollow.tweak`): after a fallback, the `/model` picker lists the fallback's models, not the left server's.
- `TestFallbackFooterShowsTheFallbacksEffort`; `TestFallbackRestartsTheOfflineDebounce` (one idle failure seeded before the fallback; one failure after it does not flip the footer offline); `TestFallbackReportsTheServerUp`.
- `TestTUIFallbackFalloverRunsTheHeartbeatTail` (cmd/apogee/fallback_test.go): the fallback result's `ObservedModels` are the backup's advertised models.
**Acceptance:**
- `go build ./... && go vet ./internal/tui/ ./cmd/apogee/`
- `go test -count=1 -run 'TestFallbackShowsTheFallbacksOffering' ./internal/tui/`, then the same single-test form for each new test and `TestServerMoveClassifiesEveryHeartbeatField`
- `go test -count=1 -run 'TestTUIFallbackFallover' ./cmd/apogee/`
**Closes:** server-move-resets-scattered
**Commit:** `fix(tui): take the fallback server's models, effort and health on a fallback`

## 13. One table of footer click controls — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the mode row's opener is named footerOpenModePicker, because picker_test.go already declares a test helper openModePicker in the same package.
NOTES (2026-12-11): the shared gate is footerControlsOpen (state != stateErrored, and no modal paneSpecs row open but panePrompt). This replaces the old per-control checks (picker.open || sessionBrowser.open || settingsOwnsInput()). It now also counts the /workflows view and reads settings.open instead of settingsOwnsInput. Clicks behave the same: a click or hover outside the open workflows view is already claimed by that pane (hitDismiss), and the idle-only /settings pane is never open outside idle.
NOTES (2026-12-11): the git row's waitNote is gitActionsBusyNote. commandRunnable("git") is always true, because /git is whileRunning, so a click mid-Turn still gets openGitActions' own busy note through runCommand. The model row now reaches the actuation-in-flight note through runCommand's actuation gate (/model is touchesServer), in place of openModelPicker's explicit check.

**What:**
**Goal:** the clickable footer controls (mode marker, git segment, model segment) are rows of one `footerControls` table in `internal/tui/footercontrols.go`; click dispatch and hover pointer shape both read it; the shared gate is stated once (`state != stateErrored` and `!modalPaneOpen()` ignoring the prompt pane), plus a per-row live-state flag set for mode only and a per-row wired check (git: `GitActions != nil`). Clicks behave as before in every state.
**Approach (assumed at the header base):** a row holds a name, a span reader, a wired func, either a command verb (git: `git`; model: `model`) or an opener (mode: the mode picker), the live flag and a wait note. A verb row runs the watch refusal, then the wait note when `!commandRunnable(parsed)`, else `runCommand(parsed)`; a click is never queued. Read only `commandRunnable`, never `spec.whileRunning`. Fill the table in `init()` (the `commandSpecs`/`paneSpecs` rule). Replace `footerModeHit`/`footerGitHit`/`footerModelHit`, their handlers and their registrations in `mouse.go` and `pointershape.go` with one `footerControlAt` and one handler; merge `footerGitSpan`/`footerModelSpan` into one segment-id span reader in `model.go`; delete `openModelPicker` in `picker.go`.
**Regression guard.** Every direct test caller moves to the merged reader: watch_test.go:747 (`m.footerGitSpan`), mouse_test.go `footerGitCells`/`footerModelCells`, and `TestClickOnTheFooterWithNoModelSegmentNamesNothing` (`footerModelHit`, mouse_test.go:7339). Every comment naming a removed footer hit, handler, span or `openModelPicker` is updated (footerfit.go:44, gitactions.go:145, cmd/apogee/e2e_footer_model_test.go:6 among them); Acceptance greps for them.
**Files:** internal/tui/footercontrols.go, internal/tui/footercontrols_test.go, internal/tui/mouse.go, internal/tui/pointershape.go, internal/tui/model.go, internal/tui/picker.go, internal/tui/doc.go, internal/tui/mouse_test.go, internal/tui/watch_test.go, internal/tui/footerfit.go, internal/tui/gitactions.go, cmd/apogee/e2e_footer_model_test.go
**Read first:** internal/tui/mouse.go — handleMouseClick, footerModeHit, footerGitHit, footerModelHit, handleFooterModeClick; internal/tui/pointershape.go — pointerShapeAt; internal/tui/picker.go — openModelPicker, modelSwitchBusyNote, runModelCommand; internal/tui/commandrun.go — commandRunnable, runCommand; internal/tui/gitactions.go — openGitActions, gitActionsRefusal, runGitCommand; internal/tui/model.go — footerModeSpan, footerGitSpan, footerModelSpan, footerRow; internal/tui/workflow.go — modalPaneOpen; internal/tui/mouse_test.go — footerGitCells, footerModelCells, TestClickOnTheFooterModelIsNoHitWhereNoPickerCanBeAnswered, TestClickOnTheFooterWithNoModelSegmentNamesNothing
**Tests:**
- New `TestFooterControlsTableIsWellFormed`: every verb names a `commandSpecs` entry; verb and opener are exclusive.
- Unchanged: `TestClickOnTheFooterModeMarkerIsRefusedWhereThePickerCannotBeAnswered`, `TestClickOnTheFooterModeMarkerFlashesTheWatchRefusalWhileWatching`, `TestClickOnTheFooterGitSegmentNeedsAnActionsHost`, `TestClickOnTheFooterModelOpensWhatBareModelOpens`, `TestClickOnTheFooterModelAnswersWhereTheSwitchWaits`, `TestPointerShapeAtAnswersEachRegionOutsideThePanes`, `TestWatchRefusesTheGitActionsPicker`.
**Acceptance:**
- `go build ./... && go vet ./internal/tui/`
- `go test -count=1 -run 'TestFooterControlsTableIsWellFormed' ./internal/tui/`, then the same single-test form for each unchanged test above
- `go test -count=1 -run 'TestE2EFooterModelClickMidTurnLeavesTheBusyNote' ./cmd/apogee/`
- `grep -rn 'footerModeHit\|footerGitHit\|footerModelHit\|footerGitSpan\|footerModelSpan\|openModelPicker\|handleFooter\(Mode\|Git\|Model\)Click' internal cmd` prints nothing
**Commit:** `refactor(tui): drive footer clicks and hover from one controls table`

## 14. Footer click docs and a mode-click driver test — ✅ DONE (2026-12-11)

NOTES (2026-12-11): layout.md gains one "The footer's click gates" paragraph after "And it is a control."; the model, git, mode and while-you-watch paragraphs and the two pane click table rows now point to it instead of restating the gates. TestE2EFooterModeClickOpensTheModePicker reuses footerModelCell (a generic footer-row text scan) to find the mode marker.

Depends on item 13.

**What:**
**Goal:** `layout.md` and `docs/manual/commands.md` state the footer click gates once, matching the table: mode needs a live state; git and model answer with their busy note while a turn runs or a decision is pending; every control is refused while watching. `layout.md` no longer says a click with a decision pending opens the mode picker. A driver test clicks the mode marker.
**Approach (assumed at the header base):** merge the footer-click statements in `layout.md` (decision-pending, watching and live-state wording) into one paragraph and fix the wrong decision-pending sentence; align the footer paragraph of `docs/manual/commands.md`. Add `TestE2EFooterModeClickOpensTheModePicker` to `cmd/apogee/e2e_footer_model_test.go` through internal/tuitest + internal/stubllm.
**Regression guard.** Every sentence in layout.md and docs/manual/commands.md that says when a footer control answers a click matches the table (`grep -n 'live state\|mode picker\|git segment\|model segment' layout.md docs/manual/commands.md`) — layout.md's model-segment "answers on the git segment's terms (a live state, …)" included, since mouse.go gates the model click only on `stateErrored`. The pane click table rows (layout.md:198, :215) stay, worded to match the paragraph.
**Files:** layout.md, docs/manual/commands.md, cmd/apogee/e2e_footer_model_test.go
**Read first:** layout.md — the approval/ask row of the pane click table, the model-segment paragraph ("answers on the git segment's terms"), "And the git state is a control too", "And it is a control." (mode marker); docs/manual/commands.md — the footer click paragraph under the mode ladder; cmd/apogee/e2e_footer_model_test.go — clickFooterModel, footerModelCell, TestE2EFooterModelClickMidTurnLeavesTheBusyNote; cmd/apogee/e2e_hostile_test.go — footerRowIndex, footerUpstream; cmd/apogee/e2e_popups_test.go — click; internal/tui/picker.go — modePickerTitle
**Closes:** footer-controls-hand-wired
**Tests:** new `TestE2EFooterModeClickOpensTheModePicker`.
**Acceptance:**
- `go test -count=1 -run 'TestE2EFooterModeClickOpensTheModePicker' ./cmd/apogee/`
- `grep -n 'opens the mode picker' layout.md` shows no decision-pending claim
**Commit:** `docs(tui): state the footer click gates once and drive a mode click`
