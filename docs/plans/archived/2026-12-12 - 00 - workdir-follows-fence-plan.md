# Plan — an exec tool's workdir follows the call's fence

**Goal:** An exec tool's `workdir` may name any directory when the call runs unconfined and must lie inside the workspace only when the call runs confined. An escalated git call in a sibling repository then passes through the Escalation trust guard, which reads that repository's config. A confined call with an out-of-root `workdir` is refused before the Approval gate, with a remedy that works.
**Date:** 2026-12-12
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 439d59efe
**Sources:**
- `.capcom/issues/escalated-git-sibling-repo.md`, `.capcom/issues/approval-ignored-workdir-escape.md`, `.capcom/issues/workdir-fenced-confine-off.md`
- ADR 0113 (`capcom know show "ADR 0113" --with-children`): decisions 2, 4, 8 and amendments 1210, 1210b
- `adr-0012-amend-1123`: the `ErrPathEscape` sentence stays byte-identical
- ADR 0101 decision 1: the guard's remedy leading to a refusal is a regression

**Ratified design calls** (owner, 2026-12-12):
- **Scope:** the three confinement issues above only.
- **Workdir rule:** `workdir` follows the call's fence: anywhere when the call runs unconfined (`/confine off`, `confine-to-workspace: false`, an approved ask-before call, an approved escalation), inside the workspace when it runs confined.
- **Tools:** the rule covers all three exec tools sharing the check: `terminal`, `console` (console_open) and `python_exec`.

**Regression check (2026-12-12, 439d59efe):**
- 1: guard folded (blockquote target named) and decision folded (a rule-answered call is not a human-approved one; adr-0096-amend-1010 stands).
- 2: recast — decision folded (allowmatch asks on an out-of-root workdir; test, schema-pin and Windows-volume guards; `ResolveWorkdir(…, confined bool)` is the one tool interface); yields to adr-0096-amend-1010.
- 4: recast — decision folded (uses item 2's `ResolveWorkdir(…, confined=true)`, no interface reshape); guards folded (keyed on "will run confined", terminal-only `unconfined` remedy, test recast).
- 5: guard folded (Windows fixture twin via `hostShellFixture`).
- 2 (re-check): decision folded (`ResolveWorkdir(workdir string, confined bool)` as a `workdirResolver` interface all three tools implement, `escalationTarget` embeds it beside `EscalationGitEnv`, item 4 resolves console's and python_exec's workdir through it); guards folded (agent vet + test in Acceptance, workdir-rule comment sweep with its grep, schema-constant test).
- 3 (re-check): recast — decision folded (Approach and Read first name item 2's `ResolveWorkdir(…, confined=false)`; item 3 changes only the fallback `a.workspaceWorkdir` and adds the tests).
- 4 (re-check): guards folded (Goal names `unconfined: true` for `terminal` only; refusal built as `gateRefusal` does, carrying the audit metadata; AuditEvent asserted).

**Standing requirements:**
- skills: coding-standards
- This box is a Raspberry Pi 5: never race- or cover-run a whole heavy package; narrow to one package and one test with `GOMEMLIMIT=2GiB go test -race -count=1 -run TestX ./<pkg>/`; never two test runs at once.
- Tests that need a model script `internal/stubllm`; TUI claims go through `internal/tuitest`.
- Bubble Tea v2 names only (`tea.KeyPressMsg`).

**Out of scope:**
- The other open issues filed 2026-12-11 (safe-commands-queued, settings-pane-idle-only, paint-drain-view-churn, tail-paint-rowcap-alloc, tidy-reorders-retract-block).
- Any change to `security.ResolveInRoot` or the `ErrPathEscape` sentence.
- Path fencing of the file tools (read/write/edit), which this plan does not touch.

## 1. Record the workdir rule as ADR 0114 — ✅ DONE (2026-12-12)

NOTES (2026-12-12): ADR 0114 carries a fourth child, `adr-0114-rejected`, beside context/decision/consequences, matching adr-0113's actual shape (it has a rejected section too).
NOTES (2026-12-12): ADR 0113 got both blockquotes the guard names — under amend-1210b's bold "workdir the terminal tool resolves" paragraph and under decision 8 — and its Status line names ADR 0114 for both; the reading-order sentence is unchanged (blockquotes are not child Notes).
NOTES (2026-12-12): no sentence in docs/manual/ stated where a `workdir` may point (grep found only the escalation trust-check lines), so configuration.md gains one paragraph stating the rule (before "One call may leave the fence"), a clause in the trust check that the `workdir` may be a sibling repository, and one sentence in the Allow-rules section that an out-of-root `workdir` asks; these describe the behaviour items 2-4 implement.

**What:**
**Goal:** A decision record `adr-0114` states that an exec tool's `workdir` follows the call's fence (anywhere unconfined, inside the workspace confined), names the three tools, says a confined call's out-of-root `workdir` is refused before the Approval gate, and says the Escalation trust guard reads the repository at an out-of-root `workdir`. ADR 0113's Status line names ADR 0114 as refining decision 8's workdir reading.
**Approach (assumed at the header base):** `capcom know add --parent decisions --id adr-0114` with child Notes in the shape of `adr-0113` (context, decision, consequences), each added under `adr-0114`. Add a dated `> **Amended 2026-12-12 (ADR 0114).**` blockquote under ADR 0113 decision 8's paragraph that reads "the workdir the tool resolves" and name it on ADR 0113's Status line. Search `docs/manual/` for every sentence that states where a `workdir` may point (`grep -rn "workdir" docs/manual/`) and bring each in line with the rule.
**Regression guard.** The ADR 0113 blockquote goes under `adr-0113-amend-1210b.md`'s bold sentence ("the `workdir` the `terminal` tool resolves (against the tool's own root)", line 6), optionally a second under decision 8's "at the call's `workdir` only" (`adr-0113-decision.md`); ADR 0113's Status line names each. ADR 0114 also records that a rule-answered call (an Allow rule in ask-before, or a rule answering Auto's escalation gate per adr-0096-amend-1210) is NOT a human-approved call for this rule: a non-empty workdir that does not resolve inside the workspace makes the line ask the user, consistent with adr-0096-amend-1010 (a rule-answered line's starting directory moves only by a cd landing inside the workspace), which ADR 0114 cites and leaves standing.
**Files:** `.capcom/knowledge/decisions/adr-0114.md`, `.capcom/knowledge/decisions/adr-0114/`, `.capcom/knowledge/decisions/adr-0113.md`, `.capcom/knowledge/decisions/adr-0113/`, `docs/manual/`
**Read first:** .capcom/knowledge/decisions/adr-0113.md — Status line, reading-order sentence; .capcom/knowledge/decisions/adr-0113/adr-0113-amend-1210b.md — bold "workdir the terminal tool resolves" paragraph;
.capcom/knowledge/decisions/adr-0113/adr-0113-decision.md — decision 8 (trust guard), decision 3 (schema unchanged elsewhere); docs/manual/configuration.md — escalation trust guard, "The line moves before git runs"
**Tests:** none (docs only).
**Acceptance:**
- `capcom know show "ADR 0114" --with-children` prints the record.
- `capcom know show "ADR 0113"` Status line names ADR 0114.
- `capcom check` reports no problems.
**Commit:** `docs(decisions): ADR 0114, an exec tool's workdir follows the call's fence`

## 2. Resolve an unconfined call's workdir outside the workspace — ✅ DONE (2026-12-12)

NOTES (2026-12-12): deviation — internal/agent/testdata/contextcost.golden: the shared `workdir` description grows the Turn-1 tool menu by 128 bytes (terminal and python_exec are on the default menu; console_open is default-off), which TestContextCostGolden pins; the golden was regenerated with its documented `-update` flag after shortening the wording to the minimum that states the rule.
NOTES (2026-12-12): the agent-level Allow-rule test lives in internal/agent/dispatch_test.go (TestAllowRuleAsksOnASiblingWorkdir), beside the matcher rows in allowmatch_test.go, since "ask-before … asks" is a dispatch outcome; escalationguard.go also gained compile-time assertions that *tools.Terminal is an escalationTarget and console_open / python_exec are workdirResolvers.

**What:**
Recast at the regression check (2026-12-12).
Partly fixes workdir-fenced-confine-off and approval-ignored-workdir-escape (closed by item 4).
**Goal:** `terminal`, `console` and `python_exec` run a call whose `workdir` lies outside the workspace root when the call carries no Confinement handle on its ctx, and refuse it, without spawning, when the call runs confined. The refusal keeps the `ErrPathEscape` sentence byte-identical and adds a clause saying the call runs confined to the workspace. All three tools' schema `workdir` description states the rule.
**Approach (assumed at the header base):** In `internal/security` (pathsafety.go) add one resolver for an unfenced workdir: relative paths join the workspace root, the result is cleaned and symlink-resolved with the same existence semantics `ResolveInRoot` has; `ResolveInRoot` is unchanged. In `internal/tools/exec_common.go` replace `resolveWorkdirInRoot(workdir, root)` with one resolver taking whether the call is confined (`domain.ConfinementFromContext(ctx)` ok ⇒ confined): confined → `security.ResolveInRoot` plus the clause; unconfined → the new resolver. Every caller goes through it: `Terminal.Execute`, `Terminal.EscalationWorkdir` (terminal.go), console_open.go's Execute, python_exec.go's Execute. The shared schema string "Optional working directory (relative to the workspace root or absolute)" becomes one constant used by all three, stating that `workdir` must lie inside the workspace only when the call runs confined. `EscalationWorkdir` resolves unconfined (an approved escalation runs with no box, ADR 0113 D4).
**Regression guard.** Fold every G: line of the check as binding — (a) internal/security/allowmatch.go + allowmatch_test.go: in allowCandidates, a non-empty AllowSite.Workdir that does not resolve via ResolveInRoot to an existing directory inside Root makes the line ask (so SuggestAllowRules agrees), test drives `terminal {"command":"go test ./...","workdir":"../sib"}` in ask-before with an Allow rule `go test` and asserts it asks; update AllowSite.Workdir's doc comment; (b) replace TestTerminal_EscalationWorkdirMatchesExecute's "../../etc errors" assertion with one that the unconfined resolution of "../sib" lands where Execute runs it with no handle on ctx; (c) update pinnedTerminalPlainSchema (TestTerminalPlainSchemaIsUnchanged) and its doc plus the terminalSchemaTemplate comment to say the plain schema moved once for ADR 0114 and is still identical with or without escalation; (d) the new unfenced resolver starts with security.OnRootVolume(input, root) exactly as ResolveInRoot does, plus a windows-only table row for a rooted no-volume input; (e) recast TestTerminal_WorkdirEscapeRejected and TestConsoleOpen_WorkdirEscapeIsAnErrorResult to install a Confinement handle (domain.WithConfinement with a fake confiner) and assert the refusal starts with the ErrPathEscape sentence and nothing spawned. Also item 2 defines the FINAL tool interface used by items 3 and 4: Terminal.EscalationWorkdir is replaced by one method `ResolveWorkdir` taking EscalationWorkdir's existing parameters plus `confined bool`, implemented by terminal, console and python_exec as the agent's `workdirResolver{ResolveWorkdir(workdir string, confined bool) (string, error)}` interface; `escalationTarget` embeds `workdirResolver` beside `EscalationGitEnv` (terminal only), console and python_exec implement only `workdirResolver`, and item 4 asserts `workdirResolver`; item 2 updates its caller in internal/agent/escalationguard.go (calling with confined=false) and the ruleTerminal test double in internal/agent/dispatch_test.go in the same commit. The item yields to adr-0096-amend-1010 (a rule-answered line's starting directory moves only by a `cd` landing inside the workspace), which ADR 0114 cites and leaves standing. Re-check (2026-12-12): the ResolveWorkdir method's parameters must let item 4 resolve console's and python_exec's workdir from the call's arguments as well as terminal's. Every comment saying an exec tool's workdir resolves within, is path-scoped to, or escapes the root is updated to the rule (terminal.go, console_open.go, python_exec.go, exec_common.go, escalationguard.go); `grep -rn -i "working directory.*\(within\|escap\|path-scoped\)\|out-of-root\|workdir outside the root" internal/tools internal/agent internal/security` finds none left stating the old rule. A test asserts the three tools' schema `workdir` description equals the shared constant.
**Files:** `internal/security/pathsafety.go`, `internal/security/pathsafety_test.go`, `internal/security/allowmatch.go`, `internal/security/allowmatch_test.go`, `internal/tools/exec_common.go`, `internal/tools/terminal.go`, `internal/tools/terminal_test.go`, `internal/tools/console_open.go`, `internal/tools/console_open_test.go`, `internal/tools/python_exec.go`, `internal/tools/exec_common_test.go`, `internal/agent/escalationguard.go`, `internal/agent/dispatch_test.go`
**Read first:** internal/tools/exec_common.go — resolveWorkdirInRoot; internal/tools/terminal.go — Terminal.Execute, Terminal.EscalationWorkdir, terminalSchemaTemplate; internal/agent/escalationguard.go — escalationTarget, escalationTargetOf, escalationWorkdir;
internal/security/allowmatch.go — AllowSite, allowCandidates, allowedCdDestination; internal/security/pathsafety.go — ResolveInRoot, OnRootVolume; internal/tui/approval.go — projectRuleOffer;
internal/agent/dispatch_test.go — ruleTerminal; internal/tools/terminal_test.go — TestTerminal_EscalationWorkdirMatchesExecute, TestTerminal_WorkdirEscapeRejected, fakeConfiner
**Tests:** table tests for the new resolver (relative sibling `../sib`, absolute, symlink, missing dir, and a windows-only rooted no-volume input); per-tool tests: unconfined ctx + `workdir: "../sib"` runs in the sibling; confined ctx refuses without spawning and the message starts with the exact `ErrPathEscape` sentence. An allowmatch test: `terminal {"command":"go test ./...","workdir":"../sib"}` in ask-before with Allow rule `go test` asks. Recast `TestTerminal_EscalationWorkdirMatchesExecute` (unconfined `../sib` lands where Execute runs it), `TestTerminal_WorkdirEscapeRejected` and `TestConsoleOpen_WorkdirEscapeIsAnErrorResult` (Confinement handle installed; refusal starts with the `ErrPathEscape` sentence; nothing spawned); update `pinnedTerminalPlainSchema`. A test in exec_common_test.go, named to match `Workdir`, asserts the three tools' schema `workdir` description equals the shared constant.
**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/security/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Workdir|Terminal|PythonExec|Console' ./internal/tools/`
- `go vet ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'EscalationTrustGuard|Escalation|Allow' ./internal/agent/`
**Commit:** `fix(tools): let an unconfined exec call's workdir leave the workspace`

## 3. The Escalation trust guard reads a repository outside the workspace — ✅ DONE (2026-12-12)

NOTES (2026-12-12): item 2 had already routed `escalationWorkdir` through the tool's `ResolveWorkdir(…, false)`; this item changed only the `workspaceWorkdir` fallback to `security.ResolveUnfenced` (with the two doc comments that described the old fenced fallback) and added the tests. `escalationMovesMessage` and `escalationReadFailedFormat` stay unchanged: both remain true.
NOTES (2026-12-12): the tests are two new functions, not new rows in `TestEscalationTrustGuard`: `TestEscalationTrustGuardReadsASiblingRepository` and the journey `TestEscalationTrustGuardMovesRemedyLeadsToARead`. Each runs with a terminal that resolves the workdir itself (`ruleTerminal`) and with one that does not (`markRecordingTerminal`), which exercises the fallback. The sibling is a separate `t.TempDir()` reached as a `../…` relative workdir, so parallel subtests never share a directory. The fallback cases fail when the old `ResolveInRoot` fallback is restored.

**What:**
Recast at the regression check (2026-12-12).
Regression (ADR 0101 D1): the guard's moves remedy ("call terminal again with `workdir` set to that directory") leads to a second refusal, because `escalationWorkdir` resolves the workdir with `security.ResolveInRoot` and fails with `ErrPathEscape` before reading the config.
**Goal:** An escalated `terminal` call (`unconfined: true`) whose `workdir` lies outside the workspace has that repository's repo-local config read and checked: a transport-trust key there is refused, a clean repository passes to the escalation gate. No guard refusal names a route the tool then refuses.
**Approach (assumed at the header base):** In `internal/agent/escalationguard.go`, `escalationWorkdir` uses item 2's `ResolveWorkdir(…, confined=false)` (item 2 removes `Terminal.EscalationWorkdir` and moves the `ruleTerminal` double with it); item 3 changes only the fallback `a.workspaceWorkdir`, which resolves through the same unfenced resolver from item 2, and adds the tests. Recheck `escalationMovesMessage` and `escalationReadFailedFormat` against the new behaviour; both stay unless a sentence becomes false.
**Files:** `internal/agent/escalationguard.go`, `internal/agent/escalationguard_test.go`
**Read first:** internal/agent/escalationguard.go — escalationWorkdir, workspaceWorkdir, escalationTrustCheck, escalationMovesMessage, escalationReadFailedFormat; internal/agent/dispatch_test.go — ruleTerminal.ResolveWorkdir, autoConfigWS, newRuleAgent;
internal/agent/escalationguard_test.go — TestEscalationTrustGuard, terminalCall, TestEscalationTrustGuardReadsTheToolsRoot; internal/agent/treesnapshot_test.go — newGitWorkspace, mustGit; internal/agent/gate_test.go — prepareAndRun; internal/tools/terminal.go — Terminal.ResolveWorkdir
**Tests:** in `TestEscalationTrustGuard` (or a sibling test) with `newGitWorkspace`/`mustGit`: an escalated `git commit` with `workdir: "../sib"` where `sib` sets `http.proxy` → refused with the transport-trust message, and `approver.calls == 0`; the same with a clean `sib` → reaches the approver. A journey test: `cd ../sib && git commit -m x` gets `escalationMovesMessage`, then the same command with `workdir: "../sib"` and no `cd` is not refused by the guard.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'EscalationTrustGuard' ./internal/agent/`
**Closes:** escalated-git-sibling-repo
**Depends on item 2.**
**Commit:** `fix(agent): let the escalation trust guard read a repository outside the workspace`

## 4. Refuse a confined call's out-of-root workdir before the Approval gate — ✅ DONE (2026-12-12)

NOTES (2026-12-12): the check (refuseConfinedWorkdirEscape, with runsConfined) lives in dispatch.go beside escalationRequested and reads escalation availability through a.offersEscalation() — the same live facts resolutionInput carries (mode, confineToWorkspace, fsConfineAvailable), read by their one owner; escalationguard.go changed only in workdirResolver's doc comment, which now names its second reader.
NOTES (2026-12-12): the refusal tests drive a workdirExecDouble (a counting subprocTool that resolves through the real tools.NewTerminal / NewConsoleOpen / NewPythonExec) rather than ruleTerminal, so the refusal carries each tool's real words and "nothing ran" is countable; a recipe's script stage (runScriptCall, recipe.go) does not pass through prepareCall and gets no such pre-gate check — outside this item's Files and Approach.

**What:**
Recast at the regression check (2026-12-12).
Fixes approval-ignored-workdir-escape and workdir-fenced-confine-off.
**Goal:** A call to `terminal`, `console` or `python_exec` that the resolver will run confined and whose `workdir` lies outside the workspace is refused before the Approval gate: no approval is requested and nothing runs. The refusal keeps the `ErrPathEscape` sentence and names a route that works: a `terminal` call where escalation is available (Auto, confinement on, a fencing backend — ADR 0113 D2) names `unconfined: true` with a `justification` for the user to approve; every other confined call says it runs confined to the workspace and `workdir` must lie inside it. A Gate-verdict call (ask-before) with an out-of-root `workdir` is approved once and runs there.
**Approach (assumed at the header base):** In `prepareCall` (internal/agent/dispatch.go), after `resolve(input)` and before `applyGates`, when the verdict is Confine and the tool exposes its workdir, resolve it confined; on `ErrPathEscape` return `executeRefuse` with the message above. Escalation availability comes from the same facts `resolutionInput` already carries (`mode`, `confineToWorkspace`, `fsConfineAvailable`).
**Regression guard.** Item 4 uses item 2's ResolveWorkdir(…, confined=true) and does not reshape the interface again. Key the check on "will run confined": `kind == resolveConfine` OR (`kind == resolveGate && confineOnAllow`), taken before `applyGates` (which covers `gateAsk`'s Confine too), so a Tier-2 ask rule on a Confine leaf is refused too. Name `unconfined: true` with a `justification` only for a `terminal` call where `offersEscalation` holds; `console_open`/`python_exec` get the "runs confined, workdir must lie inside the workspace" clause (`escalationRequested` reads `unconfined` only on `terminal`). Re-check (2026-12-12): the check asserts item 2's `workdirResolver`, not `escalationTarget`. Build the refusal as `gateRefusal` does (internal/agent/gate.go): a fresh `resolveRefuse` carrying `verdict.auditDecision`/`auditReason`, so `executeRefuse` records the AuditEvent the executed call's trail carries today; the ErrorEvent `executeRefuse` then emits is intended.
**Files:** `internal/agent/dispatch.go`, `internal/agent/escalationguard.go`, `internal/agent/dispatch_test.go`
**Read first:** internal/agent/dispatch.go — prepareCall, resolutionInput, escalationRequested, executeRefuse; internal/agent/resolution.go — applyOverlays, finishConfine, escalationGated; internal/agent/gate.go — applyGates, gateAsk, gateRefusal;
internal/agent/escalationguard.go — escalationTargetOf, escalationRefusal; internal/agent/escalation.go — offersEscalation; internal/agent/recipe.go — runScriptCall;
internal/agent/dispatch_test.go — TestDispatch_CollidingArgumentKeysAreRefusedBeforeResolution, ruleTerminal; internal/agent/escalation_test.go — escalationAgent
**Tests:** modelled on `TestDispatch_CollidingArgumentKeysAreRefusedBeforeResolution`: Auto confined, `workdir: "../sib"` → `approver.calls == 0`, no `domain.ApprovalEvent`, nothing ran, message names `unconfined: true` with a `justification`, and the refusal's `domain.AuditEvent` carries the Confine verdict's audit decision; a `DangerousTierAsk` forced-look case on a Confine leaf is refused the same way; a confined-Auto `console_open` or `python_exec` call whose refusal names no `unconfined`; ask-before Gate with `fakeApprover` allow, driven with a real `tools.NewTerminal` (the `escalationAgent` pattern in escalation_test.go) running `pwd` → one approval, the call ran in `sib`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Dispatch_.*Workdir|EscalationTrustGuard' ./internal/agent/`
**Closes:** approval-ignored-workdir-escape; workdir-fenced-confine-off
**Depends on item 3.**
**Commit:** `fix(agent): refuse a confined call's out-of-root workdir before the approval gate`

## 5. Drive a sibling-repo workdir end to end — ✅ DONE (2026-12-12)

NOTES (2026-12-12): the test launches through launchTUIIn, launchTUIInWith's zero-deps wrapper: an Ask-Before terminal call always gates and an approved one runs unconfined, so no fenceable confiner (rootDeps) is needed.

**What:**
**Goal:** An e2e test drives the TUI in ask-before with a scripted model that calls `terminal` with `workdir: "../<sibling>"`; one Approval pane appears, the user allows it, and the tool result shows the command ran in the sibling directory.
**Approach (assumed at the header base):** Model on `TestE2EEscalationAllowRuleAnswersWithoutAPane` (cmd/apogee/e2e_escalation_test.go): a new stubllm script under `cmd/apogee/testdata/stubllm/`, `tuitest.NewDriver`, `launchTUIInWith(..., "--mode", "ask-before")`, approve the pane, assert with `toolResults(stub)` that the output is the sibling's `pwd`.
**Regression guard.** The windows-tests CI job runs `cmd/apogee`, where `pwd` fails under cmd.exe: add `workdir-sibling-windows.yaml` (cmd's bare `cd` prints the cwd) loaded via `hostShellFixture`, or a `t.Skip("windows: <why>")` per ci.yml's rule. The static YAML names a fixed sibling the test creates at `filepath.Join(filepath.Dir(ws), name)`, as escalation.yaml's `..` does.
**Files:** `cmd/apogee/e2e_escalation_test.go`, `cmd/apogee/testdata/stubllm/workdir-sibling.yaml`, `cmd/apogee/testdata/stubllm/workdir-sibling-windows.yaml`
**Read first:** cmd/apogee/e2e_escalation_test.go — TestE2EEscalationAllowRuleAnswersWithoutAPane, TestE2EEscalationPaneAllowRunsTheCallUnconfined; cmd/apogee/testdata/stubllm/escalation.yaml; cmd/apogee/e2e_announced_test.go — hostShellFixture, toolResults, watchApprovalPanes;
cmd/apogee/e2e_support_test.go — launchTUIInWith, e2eWorkspace; cmd/apogee/e2e_approval_test.go — awaitApprovalPane, decide
**Tests:** the e2e test above.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestE2E.*Workdir' ./cmd/apogee/`
**Depends on item 4.**
**Commit:** `test(e2e): drive a sibling-repository workdir through an approval`
