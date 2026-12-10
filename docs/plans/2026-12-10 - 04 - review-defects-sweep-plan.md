# Review defects sweep — plan

**Goal:** close the open correctness defects left by the 2026-12-01 and 2026-12-10 architecture reviews and the leftovers of today's three archived plans: the P1 delegation-notice regression's driven proof, a test flake, an MCP refusal, two compaction defects, a cmd-line guard gap and three watch-mode holes.
**Date:** 2026-12-10
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 88b372240

**Sources:**
- `.capcom/issues/` — each item's `**Closes:**` ids
- `docs/reviews/architecture-review-2026-12-01.html`, `docs/reviews/architecture-review-2026-12-10.html`
- ADR 0105 (fallback), ADR 0113 (per-call Escalation), ADR 0041 (config writes), ADR 0101 (regressions)
- `docs/design/test-drivers.md` (stubllm, tuitest, testtime)

**Ratified design calls** (Airic Lenz, 2026-12-10):
- **Fold on a loading server:** a compaction request waits out the load like a request with no fallback, and resends after an Upstream retirement; it never consults the fallback resolver. ADR 0105 is amended to say so.
- **Fold toggle while watching:** allowed; leaving the watch re-applies the viewer's fold preferences to their own session.
- **Prebound settings over a watch:** not opened while watching; opened when the user leaves the watch.
- **cmd expansion moves:** an expanded word in command position counts as a possible move when git runs after it, and so does any `if` segment holding an expansion before git.
- **cmd expansion, git's own word:** an expanded command word whose base name is git (cmdWordIsGit) runs git and never counts as a move.

**Regression check (2026-12-10, 88b372240):**
- 1: guard folded (`seatUnreachable` session endpoint, string-taking `seatHome` variant, existing `launchTUIOnWith`)
- 3: guard folded (positive `auto-compact` barrier before each absence; assertions before the first submit)
- 5: guard folded (Acceptance greps the shared reset)
- 6: guard folded (fold follows the binding then resends; test (a) must bite; configuration.md in Files)
- 7: recast (any-word substring rule kept for git; expanded command word is a move only before git); yields to CHANGELOG.md [Unreleased]; re-check: guard folded (an expanded command word that is git itself is no move; a redirection's `&` opens no segment; configuration.md in Files)
- 8: guard folded (sweep only when the preference moved; test fixtures); supersedes leaveWatch's "exactly as parked"; re-check: ADR 0103 amend-1201's watch-write list is amended by a dated blockquote (both ADR paths in Files)
- 9: guard folded (rewrite the two in-code statements the deferral reverses)

**Standing requirements:**
- skills: coding-standards
- Tests that need a model script `internal/stubllm`; durations go through `internal/testtime`; never `WaitQuiet` for readiness.
- Acceptance runs one package and one test pattern at a time (`go test -race -count=1 -run … ./pkg/`), never a package pattern.

**Out of scope:**
- `sandbox-git-auth-hangs` (owner's macOS hand check), `macos-user-temp-confined` (owner decision), `win-input-batch-overwrite` (blocked upstream)
- architecture-review refactors (`*-scattered`, `*-hand-wired`, `dial-facts-per-field`, `transcript-paint-unindexed`) and the repaint cluster
- `apogee mcp logout`'s missing `--workspace` flag
- git spelled wholly through a variable (`%X% push`) — not detected by the cmd reading; file as its own issue

## 1. Driven proof of the delegation notice's time debounce — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the override is assigned unconditionally after newDelegationWiring (zero already means delegationNoticeDebounce in delegationWiring.debounce), rather than behind a non-zero check; rootWiring carries it as a delegationNoticeDebounce field beside runner and mcpLogin.
NOTES (2026-12-10): bite-checked by temporarily setting the debounce to a third of the override (≈8 s): the test failed at 10 s on its "before the debounce ran out" check; reverted. The passing run takes about 31 s.

**What:**
**Goal:** a driven e2e test runs a session whose own server is offline and whose Sub-agent server stops answering, and shows the "sub-agents: <name> unavailable — delegations run on the session server" notice does not appear before the notice debounce and does appear within debounce + 2 × `heartbeat.OfflineInterval` + `tuitest.DefaultTimeout`; the test shortens the debounce through `delegationWiring.noticeDebounce`.
**Approach (assumed at the header base):** add a `delegationNoticeDebounce time.Duration` field to `rootDeps` (cmd/apogee/wire.go), carry it through `newRootWiringOn` (wire_boot.go) and set `w.delegation.noticeDebounce` after `newDelegationWiring` (wire_live.go) when non-zero. Add an e2e launcher in `e2e_support_test.go` that takes deps and beat together (`&e2eSession{…}` through `beginSession`). The test: seat-style home (`seatHome`) whose session endpoint is a dead `freePort` address and whose Sub-agent server is a stubllm server; await "server offline" and "routing to"; close the Sub-agent stub and record t0; submit once so a refused send adds a beat. Debounce override 25 s (2.5 × the 10 s offline cadence); no stated beat, so the real offline cadence runs. Keep `t.Parallel` (a `rootDeps` field, never a package variable).
**Regression guard.** The dead session endpoint is `seatUnreachable` (`http://127.0.0.1:1`, e2e_seat_test.go), never a `freePort` address: a released port can be bound by a parallel test's stub, and the test keeps `t.Parallel`. `seatHome` writes the session entry from a live stub, so add a variant taking the session endpoint and model as strings (`seatHome` delegates to it) and launch with stub nil, as e2e_offline_recovery_test.go does. No beat is stated, so the existing `launchTUIOnWith(t, drv, nil, home, ws, deps)` carries the deps: no new launcher.
**Files:** cmd/apogee/wire.go; cmd/apogee/wire_boot.go; cmd/apogee/wire_live.go; cmd/apogee/e2e_seat_test.go; cmd/apogee/e2e_delegation_offline_test.go
**Read first:** cmd/apogee/delegation.go — delegationWiring.noticeDebounce, delegationNoticeDebounce; cmd/apogee/wire_live.go — the newDelegationWiring call in rootWiring setup; cmd/apogee/wire.go — rootDeps; cmd/apogee/wire_boot.go — newRootWiringOn;
cmd/apogee/e2e_seat_test.go — seatHome, seatUnreachable; cmd/apogee/e2e_support_test.go — launchTUIOnWith
**Closes:** delegation-notice-debounce-shrunk; delegation-debounce-override-untested
**Tests:** `TestE2EDelegationNoticeWaitsItsDebounceWhileTheSessionIsOffline` (new).
**Acceptance:**
- `go build ./cmd/apogee/`
- `go test -race -count=1 -run 'TestE2EDelegationNotice|TestDelegationNotice' ./cmd/apogee/`
**Commit:** `test(apogee): pin the delegation notice's debounce with the session server offline`

## 2. Loading discovery released in place, not by a server swap — ✅ DONE (2026-12-10)

NOTES (2026-12-10): TestE2ELoadingServerHoldsSend now runs t.Parallel — its "Not t.Parallel" comment rested only on the address rebinding this item removes; it uses stubllm.New rather than Serve on a reserved port. freePort stays: TestE2EOfflineRecoverySendsOnEnter and wire_settings_test.go still use it.
NOTES (2026-12-10): a hang the gate opens mid-wait is freed into the list (not left hanging until the client gives up); Discovery.isZero also counts Until, matching yaml omitempty.

**What:**
**Goal:** a stubllm script can hold a discovery reply (status, body or hang) until a named gate is released, after which `/models` answers the model list; `TestE2ELoadingServerHoldsSend` uses one stub and that gate, with no close-then-serve gap.
**Approach (assumed at the header base):** add `Until string` (yaml `until`) to the stubllm `Discovery` script type; `Script.Validate` requires Status or Hang with it. `handleModels` (internal/stubllm/server.go) answers the held reply while the label's gate (the `await:` machinery: `gates`, `gate()`, `Release`) is unreleased, and the model list after. The test scripts the loading discovery plus `Turns: [{Text: loadingAnswer}]` on one stub, calls `Release` where it called `loading.Close()` + `stubllm.Serve`, and drops `freePort` if no rebinding remains. Document the field where test-drivers.md lists the script fields.
**Files:** internal/stubllm/script.go; internal/stubllm/server.go; internal/stubllm/server_test.go; cmd/apogee/e2e_offline_recovery_test.go; docs/design/test-drivers.md
**Read first:** internal/stubllm/server.go — Server.handleModels, Server.Release, Server.gate; internal/stubllm/script.go — Discovery, Discovery.validate, Script.Validate;
cmd/apogee/e2e_offline_recovery_test.go — TestE2ELoadingServerHoldsSend; docs/design/test-drivers.md — §Discovery `status:`/`hang:` bullets
**Closes:** loading-hold-test-flake
**Tests:** a stubllm unit test (held reply before release, model list after; Validate refuses `until` alone); the reworked `TestE2ELoadingServerHoldsSend`.
**Acceptance:**
- `go test -race -count=1 ./internal/stubllm/`
- `go test -race -count=3 -run TestE2ELoadingServerHoldsSend ./cmd/apogee/`
**Commit:** `test(stubllm): release a held discovery in place; close the loading-hold flake`

## 3. Driven proof that remembered picks are not external edits — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the barrier waits for an applied-keys row naming `auto-compact` (not just any `appliedNote` row as the plan's `drv.WaitText(appliedNote)` says), so a separate earlier note about `servers` cannot satisfy the wait before the barrier's own note lands; both tests share it through a new helper `assertOwnWriteUnreported`, and a second helper `waitConfigCarries` polls config.yaml for the write (`model: livestate-model-picked`, `launch-profile: beta`) before the barrier.
NOTES (2026-12-10): the model-pick test uses a home with no model hint (upstreamHome + sidePanelOffConfig + an explicit `remember-model: true`) and waits for the footer to carry the first model before opening `/model`, as TestE2EFooterModelClickListsTheAdvertisedModels does, so the picker's rows have arrived. In the launcher test the assertions sit after `drv.WaitGone("loading beta")` and its existing `waitIdle`, before the first submit.
NOTES (2026-12-10): bite-checked by commenting out `w.refreshBaseline()` in recordModelChoice and recordLaunchProfile: both tests failed on "applied: servers, auto-compact" and the `servers ~` row; reverted. The key-migration writes (SaveServerKeyCommand, SaveServerPlaintextKeyOK) stay pinned by TestKeyOfferAnswersAreNotExternalEdits — say so in the close reason.

**What:**
**Goal:** driven e2e tests pick a model with `remember-model` on and load a Launch profile, and assert config.yaml carries the write while the transcript shows no "config changed on disk" note and the `/settings` `servers` row carries no edited-outside mark.
**Approach (assumed at the header base):** the fix landed in 2ff328a48 (`w.refreshBaseline()` after `recordModelChoice`, `recordLaunchProfile` and both key-migration writes); this item adds only the driven proof. In `e2e_livestate_test.go`: a new model-pick test (stub whose `Discovery.Models` lists two models; `/model`, pick the second; wait past the watcher's settle time with `Eventually`-style polling, not `WaitQuiet`), and the same assertions added to `TestE2ELiveStateLauncherMoveKeepsTheSessionWorking`. Reuse `appliedNote`, `watchedMark`, `settingsRow`, `rowsContaining`. The key-migration writes stay pinned by `TestKeyOfferAnswersAreNotExternalEdits`; say so in the close reason.
**Regression guard.** An absence poll passes on its first read, so every absence claim waits on a positive barrier: after the write lands, append an unrelated live key (`appendHomeConfig`, `auto-compact: false`) and `drv.WaitText(appliedNote)`; then assert exactly one applied row (`rowsContaining`), that it does not name `servers`, and that the `servers` row carries no `watchedMark`. In `TestE2ELiveStateLauncherMoveKeepsTheSessionWorking` these assertions and their barrier go right after `drv.WaitGone("loading beta")`, before the first submit, while a note printed after the load is still on screen.
**Files:** cmd/apogee/e2e_livestate_test.go
**Read first:** cmd/apogee/e2e_livestate_test.go — TestE2ELiveStateLauncherMoveKeepsTheSessionWorking, TestE2ELiveStateSaysWhatTheLoaderNoticed, appliedNote, watchedMark, settingsRow, rowsContaining;
cmd/apogee/wire_verbs.go — recordModelChoice, recordLaunchProfile
**Closes:** model-pick-reported-external
**Tests:** `TestE2ELiveStateModelPickIsNotAnExternalEdit` (new); extended `TestE2ELiveStateLauncherMoveKeepsTheSessionWorking` — in both, each absence is asserted after the `auto-compact: false` barrier.
**Acceptance:**
- `go test -race -count=1 -run 'TestE2ELiveStateModelPick|TestE2ELiveStateLauncherMove' ./cmd/apogee/`
**Commit:** `test(apogee): drive a remembered model pick and profile load past the config watcher`

## 4. MCP login and logout need no startup server — ✅ DONE (2026-12-10)

NOTES (2026-12-10): consequential edit — docs/manual/configuration.md: made necessary by login and logout now working with no startup server (the manual said so only of `apogee mcp list`)

**What:**
**Goal:** `apogee mcp login <name>` and `apogee mcp logout <name>` succeed on a config with MCP servers and no `servers:`, with `servers:` but no `server:`, and with a stale `server:` name, printing none of the startup-server refusal text — the same configs `apogee mcp list` already accepts.
**Approach (assumed at the header base):** `loadMCPConfig` (cmd/apogee/mcp_cmd.go) holds a `*config.StartupUndetermined` from `ApplyConfigOffer` (`errors.As`) silently, for every reason, exactly as `listMCPServers` does; `listMCPServers` then calls `loadMCPConfig` instead of repeating the hold (one place). Every other error still returns.
**Files:** cmd/apogee/mcp_cmd.go; cmd/apogee/mcp_cmd_test.go
**Read first:** cmd/apogee/mcp_cmd.go — loadMCPConfig, listMCPServers, mcpLoginCommand, mcpLogoutCommand; internal/config/config.go — StartupUndetermined;
cmd/apogee/mcp_cmd_test.go — TestMCPCmdLoginSavesTheRecordAndLogoutDeletesIt, TestMCPListNeedsNoStartupServer, writeMCPConfig
**Closes:** mcp-login-startup-refusal
**Tests:** a table test over the three configs, modelled on `TestMCPCmdLoginSavesTheRecordAndLogoutDeletesIt` (`newFakeOAuthMCP`, `testMCPLoginDeps`, `runMCPCommand`, `requireStored`), with a no-startup variant of `writeMCPConfig`.
**Acceptance:**
- `go test -race -count=1 -run 'TestMCP' ./cmd/apogee/`
**Commit:** `fix(mcp): login and logout hold the no-startup-server refusal like list`

## 5. /clear resets the compaction latches — ✅ DONE (2026-12-10)

NOTES (2026-12-10): consequential edit — internal/agent/turn.go: resetFoldLatches' doc comment named recalibrate as its one caller; it now also names restore and Agent.ClearContext, made necessary by routing both through it

**What:**
**Goal:** after `Agent.ClearContext`, `compactSat`, `compactSatTokens` and `compactFailed` are all clear, and clear and restore reset them through one shared function.
**Approach (assumed at the header base):** `turnLifecycle.resetFoldLatches` (internal/agent/turn.go) already clears all three; `turnLifecycle.restore` calls it in place of its inline resets, and `ClearContext` (agent.go) calls `a.turns.resetFoldLatches()` beside `rearmFillNotice()`.
**Regression guard.** The shared-reset clause is checked, not assumed: Acceptance greps that `ClearContext` calls `resetFoldLatches()` and that `turnLifecycle.restore` calls it with no inline `compactSatTokens = 0` left (`autoFoldArmed` keeps its own).
**Files:** internal/agent/agent.go; internal/agent/turn.go; internal/agent/state_test.go
**Read first:** internal/agent/agent.go — Agent.ClearContext; internal/agent/turn.go — turnLifecycle.restore, resetFoldLatches, autoFoldArmed;
internal/agent/state_test.go — TestRestoreSessionClearsCompactionLatches, newSnapshotAgent; internal/agent/rebind.go — recalibrate
**Closes:** clear-keeps-fold-latches
**Tests:** `TestClearContextClearsCompactionLatches` (new, from `TestRestoreSessionClearsCompactionLatches`: latch saturation with a non-zero `compactSatTokens`, fault a fold, `ClearContext`, assert all three clear); extend the restore test to assert `compactSatTokens` too.
**Acceptance:**
- `go test -race -count=1 -run 'CompactionLatches' ./internal/agent/`
- `grep -q 'resetFoldLatches()' internal/agent/agent.go`
- `sed -n '/^func (l \*turnLifecycle) restore(/,/^}/p' internal/agent/turn.go | grep -q 'resetFoldLatches()'`
- `! sed -n '/^func (l \*turnLifecycle) restore(/,/^}/p' internal/agent/turn.go | grep -q 'compactSatTokens = 0'`
**Commit:** `fix(agent): /clear resets the compaction latches like a restore`

## 6. A fold waits out a loading server and follows a retired Upstream — ✅ DONE (2026-12-10)

NOTES (2026-12-10): compactCompleter.Complete's request building moved into a new compactCompleter.request, so the fold can rebuild its request after following a move's binding (followUpstream); the capped-summary fault now reads its cap and its asked-for-no-reasoning cause off that request (*preq.Sampling.MaxTokens, preq.ThinkingEffort) instead of locals.

NOTES (2026-12-10): test (a) uses WithMaxRetries(1) and two loading replies (about 3 s of real loading hold-off); test (b) builds the seat by hand (newSeatRig hard-wires faultScripts) with stubllm upstreams, a held `await` reply on the primary and a sibling child's FallbackSwitch rehome. Both tests fail with compact.go reverted.

NOTES (2026-12-10): consequential edit — internal/agent/agent.go: made necessary by the fold never yielding the loading wait (FallbackListNamer's doc said the engine yields it exactly when NamesFallback is true)

NOTES (2026-12-10): consequential edit — docs/manual/headless.md: made necessary by the fold waiting on a `fallback:` entry (the `upstream_loading` row said such a call never waits)

NOTES (2026-12-10): consequential edit — .capcom/knowledge/decisions/adr-0075/adr-0075-amend-1110.md: made necessary by the fold waiting on a `fallback:` entry (dated blockquote under the clause it corrects)

NOTES (2026-12-10): consequential edit — .capcom/knowledge/decisions/adr-0075.md: made necessary by the dated note in adr-0075-amend-1110, named on the Status line as the house rule requires

**What:**
**Goal:** a compaction request on a server entry with a `fallback:` list waits out a "loading" reply and then completes, and a compaction request whose Upstream was retired mid-request resends on the current Upstream; neither consults the fallback resolver. ADR 0105 carries a dated amendment stating this rule for a fold's call.
**Approach (assumed at the header base):** in `compactCompleter.Complete` (internal/agent/compact.go) set `preq.SkipLoadingWait = false` after `toProviderRequest`, with a comment naming the rule; in its retry loop, `if c.a.faultedOnRetiredUpstream(summary) && !c.a.rehomePending() { continue }` (a move carrying an unapplied binding still faults). Amendment: `capcom know add --id adr-0105-amend-1210 --parent adr-0105`, named on the record's Status line and in its reading-order list.
**Regression guard.** In production every retirement is a sibling's rehome carrying a binding (`sharedUpstream.rehome`; a bare `replace` is test-only), so `&& !rehomePending()` would never resend: the fold follows the binding (`followUpstream`, then rebuilds `preq`) and then resends, as the header's ratified call requires. Test (b) moves the seat as production does — a sibling's FallbackSwitch rehome with its binding set — never by `replace`. Test (a) must fail before the fix: script at least three loading replies before the summary (more than the 2-retry ladder), or use `WithMaxRetries(1)` and two, or also assert the fold's request carries `SkipLoadingWait=false` (`loadingWaitResponder`). docs/manual/configuration.md ("A server still loading its model") says a `fallback:` entry "does not wait": state there that a fold's summary call waits the load out even on such an entry.
**Files:** internal/agent/compact.go; internal/agent/compact_test.go; .capcom/knowledge/decisions/adr-0105.md; .capcom/knowledge/decisions/adr-0105/adr-0105-amend-1210.md; docs/manual/configuration.md
**Read first:** internal/agent/compact.go — compactCompleter.Complete; internal/agent/loop.go — faultedOnRetiredUpstream, rehomePending; internal/agent/rebind.go — followUpstream;
internal/agent/sharedupstream.go — sharedUpstream.rehome; internal/agent/fallback_test.go — TestFallbackFaultOnARetiredUpstreamResendsWithoutTheResolver; internal/provider/client.go — waitsOnLoading;
docs/manual/configuration.md — "A server still loading its model"
**Closes:** fold-skips-loading-wait
**Tests:** stubllm-driven, with `newFallbackAgent`, `namingResolver` from fallback_test.go: (a) at least three loading 503s (`stubllm.HTTPReply`, as `TestLoadingReplyIsWaitedOutByATurn`) then a summary, or `WithMaxRetries(1)` and two, or a `SkipLoadingWait=false` assertion — the fold completes, the resolver is never asked, and the test fails before the fix; (b) a held reply (`Await`) on one stub, a sibling's FallbackSwitch rehome (binding set) moving the seat before release, a second stub answering — the fold follows the binding, resends and completes.
**Acceptance:**
- `go test -race -count=1 -run 'TestCompact|TestFold' ./internal/agent/`
- `capcom know show "ADR 0105" --with-children | grep -q 'amend-1210'`
**Commit:** `fix(agent): a fold waits out a loading server and follows a retired Upstream`

## 7. The cmd reading sees a move or git spelled through expansion — ✅ DONE (2026-12-10)

NOTES (2026-12-10): `start`'s optional quoted title is invisible to the cmd reading (quotes are dropped first), so `start "title" %X% sub & git push` takes `title` as start's command word and reads no expansion move; the plan's rule names only start's switches.

NOTES (2026-12-10): a later segment "runs git" by the existing any-word rule (cmdWordsRunGit), so the move side over-reads like the runs-git side (`%X% sub & echo git` is elsewhere); cmdWords is unchanged — the new cmdSegments split is used only by the move rule, so no line loses a reading it has today.

**What:** Recast at the regression check (2026-12-10).
**Goal:** on a cmd terminal `security.CmdLineRunsGit` reports runs-git and elsewhere for `c%PATH:~0,0%d sub & git push`, `%X% sub & git push`, `!X! sub & git push`, `cmd /v:on /c "!X! sub & git push"` and `if 1==1 %X% sub & git push`; still reports `start /D ..\other g%PATH:~0,0%it push` as refused/elsewhere, as today; and does not report elsewhere for `git push origin %BRANCH%`, `git commit -m "%DATE%"`, `echo %CD% & git push` or `"%ProgramFiles%\Git\cmd\git.exe" push`. The Escalation trust guard refuses the elsewhere lines with its moves note.
**Approach (assumed at the header base):** in internal/security/cmdline_git.go one predicate replaces `hasCmdSubstringExpansion`: a word holding a `%…%` pair or a `!…!` pair. It applies only to command-position words — the first word of each segment split on `&`, `&&`, `||`, `|`, `(`, `)` after leading delimiters, and the word after `call`, `do`, `else`, `/c`, `/k`: such a word counts as possibly git and possibly a move. A segment starting with `if` that holds an expanded word before git counts as a move. Needs a segment-aware split beside `cmdWords`; update the `CmdLineRunsGit` doc and the guard's doc comment (internal/agent/escalationguard.go).
**Regression guard.** Binding over the Approach where they differ: recast the rule so no line loses a reading it has today. (a) runs-git keeps today's any-word substring-expansion rule (`%…:~`, today's hasCmdSubstringExpansion behaviour) unchanged; the plan no longer widens git detection. (b) Move side: a word holding a `%…%` or `!…!` pair counts as a move only when it is in command position AND a later segment of the line runs git; command positions are the first word of each segment split on `&`, `&&`, `||`, `|`, `(`, `)` after leading delimiters and after a leading redirection (`>nul`, `2>&1` …), and the word after `call`, `do`, `else`, `/c`, `/k`, and `start`'s command word (after its switches such as `/D <dir>`, `/b`). (c) An `if` segment holding an expanded word before a later git segment counts as a move. So `g%PATH:~0,0%it push`, `"%ProgramFiles%\Git\cmd\git.exe" push` and `%windir%\system32\robocopy.exe a b` keep today's readings (no move: no later git segment), and the existing row `{"a substring expansion that spells git", "g%PATH:~0,0%it push", true, false}` stays green. The item yields to CHANGELOG.md [Unreleased] ("a substring expansion (`g%PATH:~0,0%it`) counts as git"), which stays true; internal/security/doc.go's list of cmd's moves is updated to the move rule above. (d) An expanded command word whose base name is git (cmdWordIsGit) runs git and is exempt from the move rule, so `"%ProgramFiles%\Git\cmd\git.exe" add -A & "%ProgramFiles%\Git\cmd\git.exe" commit -m x` reads (true, false). (e) The segment-aware split opens no new segment at a redirection's `&` (`2>&1`, `>&2`): `echo x 2>&1 & git push` reads (true, false). docs/manual/configuration.md's sentence listing cmd's move words (`cd`, `chdir`, a drive word, `start /D`) is extended with the expanded-command-word-before-git rule and the `if` rule, as doc.go is extended.
**Files:** internal/security/cmdline_git.go; internal/security/cmdline_git_test.go; internal/security/doc.go; internal/agent/escalationguard.go; internal/agent/escalationguard_test.go; docs/manual/configuration.md
**Read first:** internal/security/cmdline_git.go — CmdLineRunsGit, cmdWords, cmdWordsMove, cmdWordIsGit; internal/security/cmdline_git_test.go — TestCmdLineRunsGit;
internal/agent/escalationguard.go — escalationMovesMessage; internal/security/doc.go — cmdline_git.go paragraph; docs/manual/configuration.md — escalation trust guard "On Windows" paragraph
**Closes:** cmd-move-expansion-gap; escalation-guard-windows-tokenizer
**Tests:** rows in `TestCmdLineRunsGit` for every line in the Goal and for `%windir%\system32\robocopy.exe a b` (no git, no move), `"%ProgramFiles%\Git\cmd\git.exe" add -A & "%ProgramFiles%\Git\cmd\git.exe" commit -m x` (true, false) and `echo x 2>&1 & git push` (true, false); the existing `g%PATH:~0,0%it push` row unchanged and green; `cmdShell: true` rows in `TestEscalationTrustGuard` next to "a cmd line that moves first is refused".
**Acceptance:**
- `go test -race -count=1 -run TestCmdLineRunsGit ./internal/security/`
- `go test -race -count=1 -run TestEscalationTrustGuard ./internal/agent/`
**Commit:** `fix(security): the cmd reading counts an expanded command word before git as a move`

## 8. Leaving a watch re-applies the fold preferences — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the re-apply lives in a small helper, `Model.reapplyFoldPrefs` (internal/tui/watch.go), called from `leaveWatch` right after `swapSessionView` restores the parked view, rather than two inline calls; behaviour is the plan's guarded sweep exactly.

NOTES (2026-12-10): the task-row case builds its own model with `newModel` + a 140x30 resize + `panelTaskCard()` folded through `foldEvent` (the side panel's tasks section reads the TaskListEvent, which `modelWithTaskListBlock`'s card does not emit); the two toggle cases use `modelWithTaskListBlock` / `modelWithLargeUmbrellas` as planned. All three cases were checked to fail without the re-apply (first two) and without the "only when moved" guard (third).

**What:**
**Goal:** a task-list or Tools fold toggled while watching still toggles and writes the preference, and after esc the viewer's own transcript shows the task-list cards and the Tools umbrella in the preferred state.
**Approach (assumed at the header base):** in `leaveWatch` (internal/tui/watch.go), after `swapSessionView` restores the parked view, call `m.transcript.setTaskListOpen(m.opts.UI.TaskListOpen)` and `m.transcript.setToolsOpen(m.opts.UI.ToolsOpen)`. No change to `toggleTaskListFold` / `toggleToolsFold`.
**Regression guard.** Sweep only when the preference moved: `if m.transcript.taskListOpen != m.opts.UI.TaskListOpen` (the parked transcript's seed against the Option), the same shape for `toolsOpen`, so a card opened from the side panel's tasks row under `ui.task-list-open: false` stays open across a watch with no toggle. The tests build with `modelWithTaskListBlock` / `modelWithLargeUmbrellas` (opts carrying the `settingsSpy` host), then `m.enterWatch(f.src)` + `step(t, m, cmd())`, and seed the watched transcript (`addTaskListCard`; `readCall`/`runCall`) before `clickCell`: `enterWatchOn` builds its own model and the watched view starts empty. Superseded by the header's ratified fold call: leaveWatch's doc "come back exactly as parked" (internal/tui/watch.go; rewrite it to name the re-apply). ADR 0103's amend-1201 paragraph "Watching is one question" (.capcom/knowledge/decisions/adr-0103/adr-0103-amend-1201.md) lists the viewer-preference writes a watch allows as "the side-panel width, a section fold". Item 8 adds a dated one-paragraph blockquote under that paragraph — `> **Amended 2026-12-10 (review-defects-sweep plan item 8).** The task-list and Tools umbrella folds are viewer-preference writes too: they toggle and write while watching, and leaving the watch re-applies them to the own session.` — and names the amendment on the record's Status line (.capcom/knowledge/decisions/adr-0103.md).
**Files:** internal/tui/watch.go; internal/tui/watch_test.go; .capcom/knowledge/decisions/adr-0103/adr-0103-amend-1201.md; .capcom/knowledge/decisions/adr-0103.md
**Read first:** internal/tui/watch.go — leaveWatch, clearWatchView; internal/tui/transcript.go — transcript.setTaskListOpen; internal/tui/blockfold.go — transcript.setToolsOpen;
internal/tui/blocktarget_test.go — modelWithTaskListBlock, addTaskListCard; internal/tui/mouse_test.go — modelWithLargeUmbrellas, clickCell
**Closes:** watch-fold-parked-stale
**Tests:** a driven Model test per fold in watch_test.go: own transcript with a task-list card / large umbrella (`modelWithTaskListBlock`, `modelWithLargeUmbrellas`, `settingsSpy` host), `m.enterWatch(f.src)` + `step`, a seeded watched transcript, `clickCell` the fold, esc, assert the own transcript's fold and the written key; plus a row where a card opened from the tasks row under `ui.task-list-open: false` stays open across a watch with no toggle.
**Acceptance:**
- `go test -race -count=1 -run 'TestWatch' ./internal/tui/`
- `grep -q 'Amended 2026-12-10' .capcom/knowledge/decisions/adr-0103/adr-0103-amend-1201.md`
**Commit:** `fix(tui): leaving a watch re-applies the fold preferences to the own session`

## 9. The prebound settings pane waits until the watch ends — ✅ DONE (2026-12-10)

NOTES (2026-12-10): the debt is paid at one helper (openOwedSettings, prebound.go) called from leaveWatch and also from enterStartupWatch's refusal path, so a start-up watch that never starts still opens the pane at once; Model.isPreboundSettingsOwed holds the debt.

**What:**
**Goal:** a TUI started with no servers configured (`PreboundNoServers`) and a start-up watch does not show the settings pane while watching, so no settings key reaches a write; when the user leaves the watch, the settings pane opens as a plain no-server start opens it.
**Approach (assumed at the header base):** in `newModel` (internal/tui/model.go) `openPrebound` (prebound.go) defers the settings pane when `opts.Watch` enters a watch, recording that it is owed; `leaveWatch` (watch.go) opens it then and clears the debt. The picker prebound reasons are unchanged (their accept is already refused while watching). A comment at the `Prebound`/`Watch` wiring (cmd/apogee/wire_options.go) states the pair is reachable.
**Regression guard.** The deferral reverses two in-code statements; rewrite both with it: `newModel`'s "after the asks, which stay open over the watch exactly as they would over that session" (internal/tui/model.go, above `enterStartupWatch`) and `openPrebound`'s "puts the ask up at construction, before the first frame" (internal/tui/prebound.go). The give-way asks after `openPrebound` stay safe: `holdPrebound` blocks `canWake` for adoption, and no-server starts carry no key/sub-agents migration entries.
**Files:** internal/tui/model.go; internal/tui/prebound.go; internal/tui/watch.go; internal/tui/prebound_test.go; cmd/apogee/wire_options.go
**Read first:** internal/tui/prebound.go — openPrebound, Model.prebound; internal/tui/model.go — newModel (openPrebound → openKeyMigration/openAdoption → enterStartupWatch order);
internal/tui/watch.go — leaveWatch, enterStartupWatch; internal/tui/prebound_test.go — preboundOpts, TestPreboundNoServersOpensSettings; internal/tui/watch_test.go — TestResumeWatchOpensAtStartAndEscLandsFresh
**Depends on:** item 8
**Closes:** watch-prebound-settings-live
**Tests:** a Model test combining `preboundOpts(PreboundNoServers, "")` + `fakeSettingsHost` with `opts.Watch = &LiveSession{…}` from `newWatchFixture` (as `TestResumeWatchOpensAtStartAndEscLandsFresh`): pane closed while watching, a settings key writes nothing, esc opens the pane.
**Acceptance:**
- `go test -race -count=1 -run 'TestPrebound|TestResumeWatch' ./internal/tui/`
**Commit:** `fix(tui): open the no-server settings pane after a start-up watch, not over it`

## 10. A footer mode click refuses while watching — ✅ DONE (2026-12-10)

NOTES (2026-12-10): consequential edit — docs/manual/sessions.md: made necessary by the mode click now raising the watch flash (the watching section listed only the git and model clicks)

**What:**
**Goal:** a click on the footer's mode marker while watching flashes the read-only watch line and opens no picker, as the git and model footer clicks do.
**Approach (assumed at the header base):** in `handleFooterModeClick` (internal/tui/mouse.go), after the hit check, `if flash, refused := m.watchRefusal(); refused { return m, m.showFlash(flash), true }`. `footerModeHit` and the pointer shape stay as they are.
**Files:** internal/tui/mouse.go; internal/tui/mouse_test.go
**Read first:** internal/tui/mouse.go — handleFooterModeClick, footerModeHit, Model.showFlash; internal/tui/watch.go — watchRefusal;
internal/tui/mouse_test.go — TestClickOnTheFooterModelAnswersWhereTheSwitchWaits, footerMarkerCells, leftClick; docs/manual/sessions.md — watching (footer clicks that flash)
**Closes:** footer-mode-click-watch
**Tests:** a row like `TestClickOnTheFooterModelAnswersWhereTheSwitchWaits`'s watch row (`m.watch.isActive = true` → `watchRefusedFlash`, no picker) using `footerMarkerCells`, `leftClick`.
**Acceptance:**
- `go test -race -count=1 -run 'TestClickOnTheFooterMode' ./internal/tui/`
**Commit:** `fix(tui): a footer mode click refuses at the click while watching`
