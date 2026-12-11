# Output redaction and transcript repaint — plan

**Goal:** redact configured secret values from every tool result and gate answer before a model, a reaction, a record or a log sees them; then give the transcript paint a block-to-row index so a cursor move, a live-star blink, a fold toggle or a keystroke burst costs only the rows that changed.
**Date:** 2026-12-10
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 077e69af8

**Sources:**
- `.capcom/issues/tool-output-unredacted.md`; `.capcom/issues/transcript-paint-unindexed.md`; `.capcom/issues/tui-perf-leftovers/` (`cursor-move-repaints`, `live-star-repaints-transcript`, `keystroke-debounce-doubles-frames`)
- ADR 0076 D8 (advise redaction), ADR 0071 D1 (Floor-guard test), ADR 0031 (engine sufficient for every Driver)
- ADR 0040 (`adr-0040-consequences`: paint cache cleared on scheme apply), ADR 0011 (Model copied by value), ADR 0039 (mid-list `place`)
- `docs/reviews/tui-perf-audit-2026-11-23-results.md` §What stays open; `docs/reviews/architecture-review-2026-12-10.html` card 8
- `docs/design/test-drivers.md` (stubllm, tuitest, testtime)

**Ratified design calls** (Airic Lenz, 2026-12-10):
- **Redacted outputs:** every tool result (built-ins incl. `read_file`, MCP, delegation and workflow results), `gate:` reasons and the tool-error event text. Editing a line that holds a secret fails; that is accepted and documented.
- **Secret set:** the values of the env names apogee already tracks (`api-key-env`, `headers-env`, `client-secret-env`) plus the engine's bound API key and every delegation target's key. Other entries' literal/cmd keys are not resolved for redaction.
- **Minimum length:** values shorter than 8 characters are not redacted (advise included); one warning per skipped source per session.
- **Marker:** `[redacted]`, unchanged.
- **Marker write:** refuse the write; nothing is written.
- **Record:** a dated amendment `adr-0076-amend-1210` to ADR 0076 D8. Redaction is a structural fact on under Bypass, not a Floor guard: no config key, Floor-guard count stays seven.
- **Index scope:** every repaint whose layout inputs (width, scheme, glyphs, measure, padPrompts, scrollbar, side panel, root, stage) are unchanged walks block keys only and re-lays just the blocks whose key moved plus their edge separators; any layout-input change keeps the full walk.
- **Debounce:** one pending tick with a due time; on firing it re-arms for the remainder when keys arrived meanwhile. The band's settle timing is unchanged.
- **Cursor fix:** a narrow park-without-repaint split for the cursor and side-panel callers; the wider reading-position refactor stays with `viewport-position-repaints`.

**Standing requirements:**
- skills: coding-standards
- Drawn output stays byte-identical: every paint change is checked against a nil-cache full repaint (`sameAsFullRepaint`, `coldRender`) and the golden frames.
- No fixed deadline added to shipped code; test durations go through `internal/testtime`; tests that need a model script `internal/stubllm`.
- Acceptance runs one package and one test pattern at a time (`go test -race -count=1 -run … ./pkg/`), never a package pattern.
- Benchmarks named in an item are run before and after; the numbers land as a NOTES line under the item.

**Out of scope:**
- `repaint-linear-in-session` (lazy visible-first cold paint), `repaint-small-leaves`, `viewport-position-repaints`, the rest of `tui-perf-leftovers`
- redacting other server entries' literal or `api-key-cmd:` keys; redacting `observe` (`run:`) payloads
- any Floor-guard count, config key or Bypass switch for redaction

**Regression check (2026-12-10, 077e69af8):**
- 2: recast — the secret set is built per use, a child's set holds the parent's values, the warning goes through cfg.Report
- 3: recast — every regression-1 guard adopted (file-planted `cat` test, emitFinished result, EditRegion lines, mid-function ErrorEvent)
- 4: recast — retitled; write_file, edit_existing_file, single_find_and_replace and multi_find_and_replace refuse a marker write; gate-failure guards folded (reportReaction, redact before the clamp)
- 5: guard folded — documents the marker-write refusal and the redacted edit regions; one grep rule; reactions.go added
- 6: recast — the amendment states the re-lay rule for what a block key does not name; ADR files only
- 7: guard folded — revealEntry's leading repaint made conditional, setTypeExpanded, no layoutCallNames step; supersedes doc.go:1410's wording
- 8: guard folded — the tick tied to the pending arm, settleBand advances `m.now`, doc.go and ADR 0061; supersedes adr-0061-amend-0923
- 9: guard folded — the index rides reserveWidgetCells and is stashed beside m.lines; owns doc.go's paint-cache index prose
- 10: recast — every regression-3 guard adopted; yields to paintcache.go:26-29 / entrykind.go:68-76 (uncacheable kinds change in place)
- 11: guard folded — the hasLiveStar memo is never written through frameKey's value receiver; a scan-count test
- 2 (re-check): recast — also owns the HostTools values seam item 4 consumes; builder takes the caller's Config copy, child reads parent values under its bindMu; warned-once memo in sharedHandles
- 3 (re-check): guard folded — EditRegion test through edit_existing_file/write_file; stored result read via Spec.Store or a ToolResultEvent on Spec.Config.Events
- 4 (re-check): recast — refusal covers write_file, edit_existing_file, single_find_and_replace and multi_find_and_replace; consumes item 2's seam; find_replace.go added
- 5 (re-check): guard folded — docs name the real tool names; the bound key is redacted whatever its value (placeholder-key consequence)
- 6 (re-check): guard folded — the full-walk signal excludes renderView's own prune; a watch swap needs no signal (forgetPaintedFrame)
- 10 (re-check): guard folded — same signal wording as item 6; a head on one side only is a changed run; mutation script hosted on a newModel Model; Workflow-retry and delegation-fold tests

## 1. Record output redaction as an amendment to ADR 0076 D8 — ✅ DONE (2026-12-11)

**What:**
**Goal:** `capcom know show adr-0076-amend-1210` states the ratified redaction calls of this plan's header (outputs, secret set, 8-character minimum, marker, not a Floor guard, on under Bypass, where in the pipeline: after a tool's result is produced and before post-tool-result reactions, the conversation, the session record and events), and ADR 0076's Status line and reading-order list name it.
**Approach (assumed at the header base):** `capcom know add --id adr-0076-amend-1210 --parent adr-0076`; then edit `.capcom/knowledge/decisions/adr-0076.md`'s Status line and reading-order sentence. Note in the amendment that D8's "passes the terminal tool's secret redaction" now describes real behaviour.
**Files:** .capcom/knowledge/decisions/adr-0076.md; .capcom/knowledge/decisions/adr-0076/adr-0076-amend-1210.md
**Read first:** .capcom/knowledge/decisions/adr-0076.md — Status line, reading-order sentence; .capcom/knowledge/decisions/adr-0076/adr-0076-decision.md — decision 8 and its 2026-09-12 note naming `RedactSecrets(text, secretEnv)`;
.capcom/knowledge/decisions/adr-0071/adr-0071-decision-1.md — Floor-guard test (a)-(c); .capcom/knowledge/decisions/adr-0076/adr-0076-amend-1124.md — amendment shape
**Tests:** none (docs).
**Acceptance:**
- `capcom know show adr-0076-amend-1210`
- `capcom know show adr-0076 | grep -q amend-1210`
- `capcom check`
**Commit:** `docs(adr): amend ADR 0076 D8 to redact every tool result and gate answer`

## 2. One engine-built secret value set with a minimum length — ✅ DONE (2026-12-11)

NOTES (2026-12-11): re-derived from the assumption that Rebind and SwitchUpstream write a.cfg under bindMu. Both committed the Config unlocked (idle-only discipline), so the tools' feed (liveSecretValues, readable from a background workflow's goroutine) would race them. Both commits now take bindMu around the `a.cfg =` assignment (internal/agent/rebind.go). TestSecretValuesBuiltWhileARebindRunsAreRaceFree shows DATA RACE without the lock and passes with it.
NOTES (2026-12-11): re-derived from the assumption that the feed holder could be filled after construction. resolveTools composes the engine's roster inside buildAgent's literal, so buildAgent (internal/agent/construct.go) puts a fresh domain.SecretValues on a top-level cfg before the literal, and seedTopLevel binds it to a.liveSecretValues. A delegate keeps its parent's feed and never rebinds it, because its tools are the parent's instances; delegation.seed copies the new parentSecrets accessor.
NOTES (2026-12-11): the feed's holder type domain.SecretValues (Bind/Values; nil or unbound answers nil) lives in internal/domain/config.go beside the new Config.SecretValues field. HostTools.SecretValues is a `func() []string` that HostToolsOf fills through secretValuesFeed: nil when the Config carries no feed.
NOTES (2026-12-11): liveSecretValues copies only APIKey, SecretEnvVars, SecretEnv and Report under bindMu, not the whole Config: applyProfile writes a.cfg.Profile unlocked before Rebind's commit.
NOTES (2026-12-11): a source's label is the memo key in sharedHandles.shortSecretsWarned: "the value of <NAME>", "the bound API key", "the delegation target's API key". A routed child whose own bound key is short is reported under "the bound API key" even if the parent already reported that value under the delegation-target label, so the same value can be reported twice under two names.
NOTES (2026-12-11): the minimum length counts characters (utf8.RuneCountInString), not bytes.
NOTES (2026-12-11): consequential edit — internal/agent/doc.go: made necessary by the new internal/agent/redact.go (TestDocMapNamesEveryFile)
NOTES (2026-12-11): consequential edit — internal/tools/doc.go: made necessary by RedactSecrets now taking resolved values
NOTES (2026-12-11): consequential edit — internal/agent/hostcopy_test.go: made necessary by the new Agent.parentSecrets field (TestBackgroundHostCoversEveryAgentField enumerates Agent fields; classed hostZero, since the background host is no delegate)
NOTES (2026-12-11): consequential edit — cmd/apogee/wire_tools_test.go: made necessary by the new HostTools.SecretValues field (TestHostToolsForFillsEveryHostField enumerates HostTools fields; the fixture Config now carries a feed)
NOTES (2026-12-11): consequential edit — internal/agent/agent.go (bindMu doc), internal/agent/rebind.go (effortDialect comment): made necessary by the commits now taking bindMu
NOTES (2026-12-11): the composition root (cmd/apogee wire_config.go → registryWithMCP) builds its tools from a Config with no SecretValues feed, so in the TUI, headless and daemon the host-assembled tools get a nil feed until cmd/apogee seeds Config.SecretValues before agent construction. Seeding one feed from a Config that several Agents are built from (for example the probe agent) would rebind it to whichever Agent was built last.

**What:**
Recast at the regression check (2026-12-10).
**Goal:** the engine builds one secret value set from the tracked env names, the bound API key and every delegation target's key; values shorter than 8 characters are left out with one warning per source per session; `tools.RedactSecrets` replaces each value in the set with `[redacted]`, longest first; the advise path uses the same set.
**Approach (assumed at the header base):** change `tools.RedactSecrets(text, secretEnv []string)` (internal/tools/redact.go) to take resolved values; add the value-set builder in `internal/agent` (reads `(*Config).SecretEnvNames()` with `os.LookupEnv`, `cfg.APIKey`, the delegation targets' `APIKey`), deduped and sorted longest first. The warning goes through `cfg.Report` and names the env var (or "bound API key"), never the value. Update the single caller `callAdvise` (internal/agent/reactions.go). One deep function owns the set; callers never build it themselves.

**Regression guard.** The value set is built per use (the SecretEnv holder widens and the upstream rebinds mid-session), never cached for the session; a delegated child redacts with a set that includes the parent's values and its own bound key; the short-value warning goes through cfg.Report, never an Event. Item 2 also owns the seam through which internal/tools receives the secret value set (built per use), so item 4's write refusal consumes it without building its own: a values function on `HostTools`, threaded through `tools.HostToolsOf` from a Config-level holder the Agent fills; constructor signatures stay unchanged and a nil feed means no check. The builder takes the `*domain.Config` its caller holds (callAdvise's cfg copy), never the live `a.cfg` (Rebind/applyRehome write it under bindMu); a child reaches the parent's values through an accessor captured at spawn that reads under the parent's bindMu (the parentLiveMode shape, subagent.go), and the latch through `delegationTarget()`. The "warned once" memo lives in the tree's `sharedHandles` behind a mutex (the `reportedOnce` shape, syncexec.go), so each source is warned once per session across every depth.

**Files:** internal/tools/redact.go; internal/tools/redact_test.go; internal/tools/registry.go; internal/tools/registry_test.go; internal/domain/config.go; internal/agent/redact.go; internal/agent/redact_test.go; internal/agent/reactions.go; internal/agent/agent.go; internal/agent/subagent.go
**Read first:** internal/agent/reactions.go — callAdvise, sessionAdviseCaller; internal/tools/redact.go — RedactSecrets, redactedMarker; internal/agent/subagent.go — newChildAgentOn (childCfg copy, target.binding().applyTo); internal/agent/serverbinding.go — DelegationTarget.binding, serverBinding.applyTo;
internal/agent/rebind.go — applyRehome, SwitchUpstream; internal/agent/delegationtarget.go — DelegationTarget.APIKey, Agent.delegationTarget; internal/domain/secretenv.go — Config.SecretEnvNames, SecretEnv.Widen;
internal/agent/syncexec_test.go — TestSyncLaneReadsTheReloadedScrub
**Tests:** value set holds env, bound and delegation keys; a holder widened and a key rebound after construction are in the next use's set; a delegated child's set holds the parent's values and its own bound key; a 7-char value is skipped and warned once through `cfg.Report`, with no Event, and not warned again by a delegated child or by concurrent fan-out children; a set built while a Rebind runs passes `-race`; `TestHostToolsOfCarriesTheRedactValues` (internal/tools/registry_test.go) shows the values function reaches the tools through `HostToolsOf` and a nil feed yields no values; `TestRedactSecretsReplacesEveryConfiguredValue` rewritten over values (its unset/blank/empty-env rows move to the set-builder test); `TestAdviseArgvRedactsAConfiguredSecretFromTheTrailer`, `TestAdviseMCPRedactsTheAnswer`, `TestSyncLaneReadsTheReloadedScrub` still pass.
**Acceptance:**
- `go build ./...`
- `go test -race -count=1 -run 'Redact' ./internal/tools/`
- `go test -race -count=1 -run 'Redact|Advise|SyncLane' ./internal/agent/`
**Commit:** `feat(agent): build one secret value set for redaction, skipping short values`

## 3. Redact every tool result before reactions, the model and the record — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the set is built per call through liveSecretValues (reads the live Config under bindMu), since executeToolDemotable and the child bracket run on pool goroutines too; redactResult and redactLines live in dispatch.go. executeToolDemotable redacts its result in its deferred function, so every outcome is covered, the recovered panic's included.
NOTES (2026-12-11): childBracket.run also redacts the result before bookRow, beside emitFinished's own pass, because the delegate ledger row books the result's head line as a refusal or fault cause. It redacts the bracket's own recovered-panic ErrorEvent text too.
NOTES (2026-12-11): the short-value warning (item 2) now fires on a session's first dispatched tool call, not only on an advise answer, whenever the bound key or a tracked variable's value is under 8 characters. This is the ratified once-per-source-per-session warning reaching its intended trigger.
NOTES (2026-12-11): not redacted: a ConfineDemoteError's own Approval reason and remedy (the tool's own wording, not output) and the demote fallback's toolErr text before commitCall. That text reaches the model and the record only through commitCall, which redacts it.
NOTES (2026-12-11): consequential edit — internal/agent/redact.go: made necessary by dispatch.go now reading liveSecretValues (its doc named only the tools' feed and the parent set)
NOTES (2026-12-11): consequential edit — internal/agent/doc.go: made necessary by dispatch.go now reading liveSecretValues (the file map named only the tools' feed)
NOTES (2026-12-11): consequential edit — internal/tools/doc.go: made necessary by internal/agent's dispatch now calling RedactSecrets (the map named only a sync Reaction's stdout as its outside caller)

Depends on item 2.

**What:**
Recast at the regression check (2026-12-10).
**Goal:** a configured secret printed by a `terminal` command reaches neither the model request, the session record (envelope and transcript), a post-tool-result reaction's document, nor the tool-error event; `[redacted]` stands in its place. Delegation, workflow, MCP and `read_file` results are redacted the same way, a delegation's Finished phase result and a result Summary's edit regions included.
**Approach (assumed at the header base):** redact the content, the Summary's EditRegion lines and the error text in `executeToolDemotable` (internal/agent/dispatch.go) — `err.Error()` before the mid-function `ErrorEvent` Emit, and the recovered panic text; redact the result `childBracket.emitFinished` (childrun.go) hands its phase event; redact once more at the top of `commitCall` before `firePostToolResult`, which covers `runDelegation` and `runWorkflowCall` results. Redacting twice is idempotent.

**Regression guard.** Adopt every G of regression-1 for item 3 — the acceptance test plants the secret value in a workspace file during setup and `cat`s it through `terminal` under Auto with the stubConfiner (escalationSpec shape), asserting on the tool-role message in up.Requests() and on the stored result — reached by setting `Spec.Store` and reading the saved record, or by capturing `ToolResultEvent` through `Spec.Config.Events` (Once wraps it), since `run.Result` carries no tool-result content; redact the result handed to childBracket.emitFinished (SubAgentPhaseEvent Finished Result) too; redact ToolResult.Summary EditRegion lines together with Content; redact err.Error() before the mid-function ErrorEvent Emit and the recovered panic text, not only the returned result. The write_file guard is NOT in item 3 (see item 4).

**Files:** internal/agent/dispatch.go; internal/agent/childrun.go; internal/agent/dispatch_redact_test.go; internal/run/run_test.go
**Read first:** internal/agent/dispatch.go — executeToolDemotable, commitCall, appendToolResult, recordExecuted; internal/agent/childrun.go — childBracket.run, bookRow, emitFinished, neverStarted; internal/domain/toolsummary.go — EditRegion, EditRegions;
internal/run/run_test.go — escalationSpec, TestOnceRunsAnEscalationACoveringRuleAnswers; internal/run/harness_test.go — planSpec, stubConfiner; internal/run/run.go — Spec.Store, Result; internal/stubllm/log.go — Server.Requests
**Tests:** new stubllm-driven `TestOnceRedactsASecretATerminalCommandPrints` in internal/run/run_test.go (Auto + stubConfiner in the escalationSpec shape; setup writes the value of a `t.Setenv` secret named in `Config.SecretEnvVars` to a workspace file, the scripted `terminal` call `cat`s it; assert absent from the tool-role message in `up.Requests()` and from the stored result, read through `Spec.Store`'s saved record or a `ToolResultEvent` captured on `Spec.Config.Events`; POSIX-gated, not parallel); engine tests for a post-tool-result reaction document, a `read_file` result, a delegation result and its `SubAgentPhaseEvent` Finished Result, an `edit_existing_file` (or `write_file`) Summary's EditRegion lines — both return through `okEditRegions` — and the tool-error `ErrorEvent` and panic text.
**Acceptance:**
- `go test -race -count=1 -run 'Redact' ./internal/agent/`
- `go test -race -count=1 -run 'TestOnceRedacts' ./internal/run/`
**Commit:** `feat(agent): redact configured secrets from every tool result`

## 4. Redact gate answers and refuse writes of the redaction marker — ✅ DONE (2026-12-11)

NOTES (2026-12-11): consequential edit — internal/tools/registry.go: made necessary by the marker check (builtinToolsWith hands HostTools.SecretValues to the four writers as their markerGuard field; constructor signatures unchanged, a tool built elsewhere carries no guard)
NOTES (2026-12-11): consequential edit — internal/tools/redact.go: made necessary by the marker check (markerGuard and markerWriteRefusal live beside redactedMarker, so the four writers share one check instead of four copies)
NOTES (2026-12-11): consequential edit — internal/tools/doc.go: made necessary by the markerGuard addition to redact.go (the file-map entry for redact.go names its write-side half)
NOTES (2026-12-11): a Go (PreToolExecFunc) gate's reason is redacted too, in gateAnswer, so every gate text the prompt and the Detail carry goes through the set — the plan named only the three out-of-process kinds and the error path
NOTES (2026-12-11): parseGateAnswer and gateReasonText take the secret set as a parameter (redaction inside gateReasonText, before ClampRunes) rather than redacting raw lines in gateAnswer — same order, one site; the verdict line is matched before redaction

Depends on item 2.

**What:**
Recast at the regression check (2026-12-10).
**Goal:** a `gate:` reaction's reason and its "did not answer (…)" error text carry `[redacted]` for a configured secret, both in the Approval prompt and in the recorded `ReactionFiredEvent.Detail`; the verdict line is parsed unchanged. `write_file`, `edit_existing_file`, `single_find_and_replace` and `multi_find_and_replace` refuse a write whose new content carries `[redacted]` while the target file holds a secret value.
**Approach (assumed at the header base):** redact the raw reason lines after the verdict in `gateAnswer` before `gateReasonText` clamps them, and the error text in `reportReaction` (internal/agent/syncexec.go) and in `askGate` before its clamp (internal/agent/gate.go), after the verdict is read. Add the marker check to write_file.go, file_edit.go and find_replace.go, fed the set item 2 builds.

**Regression guard.** Besides the gate redaction, write_file, edit_existing_file, single_find_and_replace and multi_find_and_replace (every tool that writes file content) return an error result and write nothing when their new content contains `[redacted]` while the target file's current bytes hold a value of the secret set (Ratified design call, Airic Lenz 2026-12-10: "Marker write: refuse the write; nothing is written"). A failing gate's error is redacted in `reportReaction` (its `cfg.Report` line and "failed" Detail, advise failures included) before `askGate` builds its reason, and every gate text is redacted before `ClampRunes`, so a secret straddling rune 240 leaves no prefix. The new content checked is `write_file`'s content, `edit_existing_file`'s resulting bytes (full replacement or applied `*** Begin Patch`) and the find-and-replace tools' updated file. The write refusal consumes item 2's seam (the values function on `HostTools`, fed through `tools.HostToolsOf`) and builds no set of its own; the tool constructor signatures stay unchanged and a nil feed means no check.

**Files:** internal/agent/gate.go; internal/agent/syncexec.go; internal/agent/gate_redact_test.go; internal/tools/write_file.go; internal/tools/file_edit.go; internal/tools/find_replace.go; internal/tools/write_file_test.go; internal/tools/file_edit_test.go; internal/tools/find_replace_test.go
**Read first:** internal/agent/gate.go — askGate, gateAnswer, parseGateAnswer, gateReasonText, bookGate; internal/agent/syncexec.go — reportReaction, reportSyncFailure; internal/tools/write_file.go — WriteFile.Execute (readCapped before writeCapped); internal/tools/file_edit.go — EditExistingFile.Execute, fileEditSpec;
internal/tools/find_replace.go — SingleFindReplace, MultiFindReplace; internal/tools/registry.go — builtinTools, HostToolsOf, HostTools.secretEnv; internal/agent/gate_test.go — userGate, gateAgent, gateFirings, prepareAndRun
**Tests:** argv gate whose reason echoes a secret → prompt reason and fired-event detail redacted; a failing gate whose stderr holds a secret → redacted error text, `cfg.Report` line and "failed" Detail; a secret straddling rune 240 → no prefix left; a `write_file` of a `.env` holding a secret with `[redacted]` in new content is refused and leaves the file byte-identical; an `edit_existing_file` whose `content` (full replacement, and a `*** Begin Patch` patch) carries the marker, and a `single_find_and_replace` and a `multi_find_and_replace` whose `newText` carries it, are refused likewise; a nil values feed writes as today (every test name carries `Marker`).
**Acceptance:**
- `go test -race -count=1 -run 'Gate' ./internal/agent/`
- `go test -race -count=1 -run 'Marker' ./internal/tools/`
**Commit:** `feat(agent): redact gate answers and refuse writes of the redaction marker`

## 5. Document the redaction coverage — ✅ DONE (2026-12-11)

NOTES (2026-12-11): consequential edit — docs/manual/headless.md: made necessary by the coverage rewrite; "The stream is not redacted" was false once every tool result is redacted, so the heading reads "The stream is not scrubbed" (no in-repo link targeted the old anchor) and it and the journal paragraph say a configured secret's value is the one thing a result no longer holds
NOTES (2026-12-11): consequential edit — internal/domain/secretenv.go: made necessary by the coverage rewrite; SecretEnv's and SecretEnvNames' comments said only the sync Reaction lane redacts with the list
NOTES (2026-12-11): consequential edit — internal/agent/advise_argv_test.go: made necessary by the coverage rewrite; a test comment called advise stdout "the one place" a secret walks back into apogee
NOTES (2026-12-11): SECURITY.md's "Session records and Event journals" paragraph also said records are unscrubbed; it now says a result's secret values are already `[redacted]` (a tool argument is not)
NOTES (2026-12-11): docs/manual/configuration.md's upstream-API-key section does not mention the placeholder-key consequence; SECURITY.md and reactions.md state it, a pointer there would help a local-server user who reads only configuration.md

Depends on items 3 and 4.

**What:**
**Goal:** SECURITY.md's Secrets bullet and docs/manual/reactions.md's Redaction step and `advise:` row state the shipped coverage (every tool result, gate answers, the secret set, the 8-character minimum, the failed-edit consequence); the `RedactSecrets` doc comment and `internal/tools/doc.go` say the same. Every statement in the repo that says tool output is not redacted is rewritten (`grep -rn -i 'redact' SECURITY.md docs/ internal/tools/doc.go internal/tools/redact.go`).
**Approach (assumed at the header base):** edit the named paragraphs; Floor-guard counts are untouched.

**Regression guard.** Also document the marker-write refusal and that the diff view's edit regions are redacted. The docs name the real tool names: the refusal covers `write_file`, `edit_existing_file`, `single_find_and_replace` and `multi_find_and_replace`. They also state that the bound API key is redacted whatever its value, with the consequence that a local server's placeholder key of 8+ characters (e.g. `lm-studio`, `sk-no-key-required`) turns every occurrence of that word in tool output into `[redacted]` and makes a write of the marker into a file holding it fail. Every comment or doc that states redaction scope is rewritten — the rule is `grep -rn -i 'redact' --include=*.go --include=*.md .` minus the historical dirs, not a closed path list — `callAdvise`'s "the one place a configured secret's value can re-enter apogee" comment (internal/agent/reactions.go) included.

**Files:** SECURITY.md; docs/manual/reactions.md; internal/tools/doc.go; internal/tools/redact.go; internal/agent/reactions.go
**Read first:** SECURITY.md — Secrets bullet; docs/manual/reactions.md — advise: row, Redaction step; docs/manual/headless.md — "The stream is not redacted"; internal/tools/doc.go — redact.go paragraph;
internal/agent/reactions.go — callAdvise doc comment; internal/config/reactions_test.go — TestManualStatesTheFloorGuardCount, manualFloorGuardCount (a spelled number before "Floor guard" counts)
**Closes:** tool-output-unredacted
**Tests:** `TestManualStatesTheFloorGuardCount` still passes.
**Acceptance:**
- `go test -race -count=1 -run 'TestManualStatesTheFloorGuardCount' ./internal/config/`
- `go vet ./internal/tools/`
**Commit:** `docs: state that tool output and gate answers are redacted`

## 6. Amend the paint contract for the block-to-row index — ✅ DONE (2026-12-11)

**What:**
Recast at the regression check (2026-12-10).
**Goal:** `capcom know show adr-0040-amend-1210` records the paint contract the later items build: a painted transcript keeps a block-to-row-range index; a repaint with unchanged layout inputs re-lays only blocks whose key moved plus their edge separators; a layout-input change (incl. scheme apply) still relays and repaints in full, so `adr-0040-consequences` holds.
**Approach (assumed at the header base):** `capcom know add --id adr-0040-amend-1210 --parent adr-0040`; update ADR 0040's Status line and reading-order list.

**Regression guard.** The amendment states, once, the re-lay rule for what a block key does not name: a block of a non-cacheable kind (entryKindRules.cacheable false) counts as moved whenever the transcript generation moved (not on a blink-only change); every non-block segment (rooted breadcrumb and trail, rooted prompt, preview, stage round rows) is re-laid on every incremental repaint; backHint is a layout input; any paints.clear() or dropFrom since the last paint, excluding renderView's own prune, forces the full walk; a watch swap needs no signal of its own because forgetPaintedFrame already forces the full walk. Item 6 edits only the ADR files — internal/tui/doc.go leaves item 6's Files; each later item edits the doc.go paragraph its own change affects (7: the positioning-repaints paragraph; 8: the skill-hint/debounce prose if doc.go has any; 9 and 10: the paint-cache paragraph) and lists doc.go in its Files.

**Files:** .capcom/knowledge/decisions/adr-0040.md; .capcom/knowledge/decisions/adr-0040/adr-0040-amend-1210.md
**Read first:** .capcom/knowledge/decisions/adr-0040.md — Status line, reading-order list; .capcom/knowledge/decisions/adr-0040/adr-0040-consequences.md — runtime theme switch bullet;
internal/tui/paintcache.go — paintCache.clear, paintCache.dropFrom, paintCache.prune, frameKey, paintBlock; internal/tui/entrykind.go — entryKindRules.cacheable;
internal/tui/render.go — renderView, appendJoined; internal/tui/model.go — refreshViewport, splicedPaint
**Tests:** none (docs).
**Acceptance:**
- `capcom know show adr-0040-amend-1210`
- `capcom check`
**Commit:** `docs(adr): amend ADR 0040 with the transcript block-to-row index`

## 7. Park the view on a cursor move or panel jump without repainting — ✅ DONE (2026-12-11)

NOTES (2026-12-11): parkAt's staleness test is a named predicate, Model.paintStale (model.go): no lines, paintedLimit ≠ viewport width, or frameKey ≠ painted. revealEntry's leading repaint is that same predicate guarding its existing `// geometry:`-annotated refreshViewport() call. The lineTargets lookup has to read a fresh paint before the first parkAt, so the conditional repaint could not move inside parkAt there. No layoutCallNames entry was added.
NOTES (2026-12-11): refreshViewportAnchored (the mouse toggle path) still repaints unconditionally, then ends in parkAt, which now holds the offset, floor and detached logic once.

**What:**
**Goal:** moving the block cursor, or a side-panel jump to an already-open block, leaves the paint cache's `hits+misses` unchanged and the frame equal to a full repaint; expanding an already-open block does not move the transcript generation.
**Approach (assumed at the header base):** split a `parkAt` out of `refreshViewportAnchored` (internal/tui/model.go) that only repaints when the frame key, `paintedLimit` or a nil `lines` demands it; `followBlockCursor` (blockcursor.go) and `revealEntry` (sidepanel.go) park. `transcript.setExpanded` skips `touch()` when nothing changes.

**Regression guard.** Own the doc.go positioning-repaints paragraph (see 6). `revealEntry`'s leading `m.refreshViewport()` becomes parkAt's conditional repaint (only when frameKey differs from painted, `paintedLimit` from `viewport.Width()`, or `lines` is nil); `setTypeExpanded` (blockfold.go) also skips `touch()` when the value is unchanged and keeps its `true` return; no `layoutCallNames` step — parkAt takes arguments, as refreshViewportAnchored does. Every comment naming refreshViewportAnchored as the cursor-follow or panel-reveal path names parkAt (supersedes doc.go:1410's listing).

**Files:** internal/tui/model.go; internal/tui/blockcursor.go; internal/tui/sidepanel.go; internal/tui/transcript.go; internal/tui/blockfold.go; internal/tui/doc.go; internal/tui/blockcursor_test.go
**Read first:** internal/tui/model.go — refreshViewportAnchored, refreshViewport, layout, seatViewportOffset; internal/tui/blockcursor.go — followBlockCursor, blockCursorRow; internal/tui/sidepanel.go — revealEntry, followPanelTarget; internal/tui/transcript.go — setExpanded, touch;
internal/tui/blockfold.go — revealBlockMember, setTypeExpanded, markBlockTouched; internal/tui/settled_test.go — layoutCallNames, unannotatedLayoutCalls, TestArmsLeaveLayoutToTailBites;
internal/tui/model_test.go — TestTypingDoesNotRepaintTheTranscript; internal/tui/perfaudit_bench_test.go — paModel
**Closes:** cursor-move-repaints
**Tests:** `TestCursorMoveDoesNotRepaintTheTranscript`, `TestPanelJumpDoesNotRepaintTheTranscript` (pattern of `TestTypingDoesNotRepaintTheTranscript`, `paModel(t,300)`; the jump goes to a group of one and to an already-open umbrella member); `TestArmsLeaveLayoutToTail`.
**Acceptance:**
- `go test -race -count=1 -run 'RepaintTheTranscript|TestArmsLeaveLayoutToTail|BlockCursor' ./internal/tui/`
**Commit:** `perf(tui): park the view on a cursor move without repainting`

## 8. One pending skill-hint tick per keystroke burst — ✅ DONE (2026-12-11)

NOTES (2026-12-11): BenchmarkBandKeystroke before 12.47/12.43/12.50 ms/op, ~1.233 MB/op, 10380 allocs/op; after 12.50/12.45/12.95 ms/op, ~1.232 MB/op, 10373 allocs/op — per-key cost is unchanged within noise (it is dominated by the rest of the edit path); the win is in tick deliveries, pinned by TestKeystrokeBurstArmsOneSkillHintTick (20 keys: 1 arm, 2 deliveries, 1 rank at last key + 150 ms).
NOTES (2026-12-11): skillHintGen keeps its name but now numbers tick ARMS, not edits; new Model fields skillHintArmed and skillHintDue; foldSkillHintTick now returns (Model, tea.Cmd) so a re-arm rides out of Update. The Model's nil-safe wall clock is read through a new Model.wallNow helper (suggestband.go) mirroring sessionNow's nil check.
NOTES (2026-12-11): the send-then-edit test is named TestBandRanksAnEditAfterASendInsideTheWindow so the acceptance pattern 'SkillHint|Band' selects it.

**What:**
**Goal:** a burst of keystrokes arms at most one pending skill-hint tick; the band still ranks 150 ms after the last key; a test counts the `skillHintTickMsg` deliveries over a 20-key burst.
**Approach (assumed at the header base):** in `scheduleSkillHints` (internal/tui/suggestband.go) record a due time and arm a tick only when none is pending; `foldSkillHintTick` re-arms for the remainder when the due time moved, else ranks. The pending state survives spends and sends that bump `skillHintGen`. The clock is the Model's existing `now` (model.go), read nil-safe as `sessionNow` does (no package variable).

**Regression guard.** Own any doc.go debounce prose (see 6). The tick is tied to the pending arm, not the edit generation: the pending tick always clears pending when it lands, ranks only if no spend came after the last edit, and re-arms only for an edit made after the spend; a spend clears the rank still owed; a tick that is not the pending one stays inert (`TestStaleBandTickIsInert` stays green). `settleBand` sets `m.now` to the due time before it delivers the pending tick. A dated amendment to ADR 0061 supersedes adr-0061-amend-0923's "each edit arms a one-shot tick"; every comment saying so (`grep -n 'one-shot tick\|each edit' internal/tui/*.go`) says one pending tick per burst.

**Files:** internal/tui/suggestband.go; internal/tui/model.go; internal/tui/suggestband_test.go; internal/tui/doc.go; .capcom/knowledge/decisions/adr-0061.md; .capcom/knowledge/decisions/adr-0061/adr-0061-amend-1210.md
**Read first:** internal/tui/suggestband.go — scheduleSkillHints, foldSkillHintTick, spendSkillHints, skillHintTickMsg; internal/tui/model.go — skillHintGen field comment, now field, skillHintTickMsg Update case;
internal/tui/suggestband_test.go — settleBand, typeDraft, TestStaleBandTickIsInert, TestSendBeforeTheTickSpendsWhatIsShown, BenchmarkBandKeystroke; internal/tui/activity.go — sessionNow;
internal/tui/autocomplete.go — recomputeAutocomplete; internal/tui/doc.go — skill-suggestion band paragraph
**Closes:** keystroke-debounce-doubles-frames
**Tests:** new burst-count test; a send inside the 150 ms window, then a fresh edit → the band ranks again; `TestStaleBandTickIsInert`, `TestSendBeforeTheTickSpendsWhatIsShown`, `TestSkillHintsTrackTheDraft`; the `settleBand` callers `TestSuggestionMenu*`, `TestHintRowIsNearestTheInputBox`, `TestTabAtIdleWithHintsReachesTheFramesOwnVerb`; `BenchmarkBandKeystroke` before/after.
**Acceptance:**
- `go test -race -count=1 -run 'SkillHint|Band' ./internal/tui/`
- `go test -race -count=1 -run 'SuggestionMenu|HintRowIsNearest|TabAtIdleWithHints' ./internal/tui/`
- `capcom check`
- `go test -run '^$' -bench 'BenchmarkBandKeystroke' ./internal/tui/`
**Commit:** `perf(tui): arm one skill-hint tick per keystroke burst`

## 9. Keep a block-to-row index beside the painted transcript — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the index is one `paintedSegment` per appendJoined call (kind block/prompt/preview/stage; head, paint key — zero for non-block kinds —, separator span, own-row span, and the seam railJoin read: joinFrom, depth, closes); with the rooted `header` it partitions the lines. paintStage's join callback is narrowed to (depth, head, block) and renderView wraps it as a stage segment.
NOTES (2026-12-11): `renderedTranscript.previewRows` and `Model.previewRows` are removed rather than kept beside the index (the plan's guard text still names previewRows as carried by the reserve): splicedPaint now reads the preview's rows off the index's last segment (kind preview, ending the lines), so a second record of the same count would be unread state. Tests read it through a `previewRowsOf` helper; sameAsFullRepaint compares the whole index instead.
NOTES (2026-12-11): the index grew TestAllHitRepaintAllocatesLittlePerBlock past its 1024 B/block ceiling (1053/1298/1325 B; base 460/704/722) through slice regrowth of a 232-byte segment, so the paint cache keeps a capacity hint (`paintCache.segments`, `indexCap`, `laid`): now 695/939/958 B per block — under the ceiling, but the multi-entry fixture's margin is ~65 B, which items 10–11 should watch.
NOTES (2026-12-11): sameRender now also asserts index equality against the cold oracle and that the index partitions the lines (indexPartitionsLines), so every warm-vs-cold check in the package — the mutation script, the rooted-paint and reserve tests, and the splice test's post-reserve VS16 delta — covers the index; a mutation that skipped moving the index in reserveWidgetCells was caught by TestStreamSplice/WidgetCells.

Depends on item 6.

**What:**
**Goal:** `renderedTranscript` carries a block index (head entry, paint key, first row, row count, separator depth) plus the row spans of non-block segments (rooted header, preview); `splicedPaint` is expressed through it; frames stay byte-identical.
**Approach (assumed at the header base):** record the index in `transcript.renderView` (internal/tui/render.go) as each block's rows are appended by `appendJoined`; store it in fresh slices (ADR 0011). Re-express `Model.splicedPaint` (model.go) as "replace the preview segment" on the index; its six guards keep their meaning.

**Regression guard.** Own the doc.go paint-cache paragraph for the index (see 6). The index is carried through `reserveWidgetCells` by its `moved` rule (as userBlocks, header and previewRows are) and stashed by `refreshViewport` beside `m.lines`; "rows sum to `len(m.lines)`" is asserted on the Model's post-reserve paint (the splice test's VS16 delta), not only on `tr.renderView`.

**Files:** internal/tui/render.go; internal/tui/model.go; internal/tui/paintcache.go; internal/tui/paintcache_test.go; internal/tui/doc.go
**Read first:** internal/tui/render.go — renderView, appendJoined, reserveWidgetCells, renderPreview, renderedTranscript; internal/tui/model.go — refreshViewport, splicedPaint; internal/tui/watch.go — forgetPaintedFrame;
internal/tui/paintcache_test.go — TestPaintCacheMatchesAColdRenderThroughEveryMutation, coldRender, fullRepaint, sameAsFullRepaint, TestStreamSpliceMatchesAFullRepaint
**Tests:** index rows sum to `len(lines)` through every mutation of `TestPaintCacheMatchesAColdRenderThroughEveryMutation`, and to `len(m.lines)` after the reserve on the VS16 preview row; `TestStreamSpliceMatchesAFullRepaint`, `TestViewFrameGolden`, `TestTranscriptLayoutGolden`.
**Acceptance:**
- `go test -race -count=1 -run 'PaintCache|Splice|Golden' ./internal/tui/`
**Commit:** `refactor(tui): index which rows each transcript block painted`

## 10. Re-lay only the blocks whose key moved — ✅ DONE (2026-12-11)

NOTES (2026-12-11): renderView's walk moved into `transcript.paintView(…, base *relayBase)`; renderView is the full walk (base nil) and `transcript.relayView` the incremental one. A block whose head and key match the paint on screen (and, for an uncacheable kind, whose generation did not move) keeps its post-reserve rows, which are copied and never looked up in the cache. Copied rows carry `heldCell` (0) in `cells`, so the single final reserveWidgetCells neither measures nor breaks them. The seam logic was split into `openSegment`/`closeSegment` closures shared by `appendJoined` and `appendHeld`. A separator is copied from the matched old segment when its joinFrom/depth/closes are unchanged, and is drawn again otherwise.
NOTES (2026-12-11): the full-walk signal is `paintCache.cuts`, counted by clear() and dropFrom() but not by renderView's prune (now `drop`). It is stashed with the root, the stage and the cache pointer as `paintOrigin` in `Model.paintedOrigin`, and `Model.relayBase` also compares `frameKey.layout()` (the key without generation, streamGen and blink) and paintedLimit. A stage view always takes the full walk: every row there is a segment that no block key names.
NOTES (2026-12-11): new diagnostic counters `paintCache.uncached` (misses of kinds the cache never stores) and `paintCache.walks` (paints that walked). The test helper `cacheableLaid` = hits + misses − uncached. The splice test's first-token and mid-list sibling assertions are restated with them: the first token takes one walk and lays no settled block; a mid-list sibling preview takes one walk and lays no settled block, where it previously took a full repaint; a pure append at the end still walks 0 times and consults the cache 0 times. The mutation script was extracted into `paintMutations` (type `scriptFrame`, since the test package already has a `paintFrame` function), shared by the cold test and the new Model-hosted `TestPaintCacheRelaysThroughEveryMutation`.
NOTES (2026-12-11): BenchmarkPerfAuditFold, before → after (3 runs each, -benchmem, Pi 5): N=48 ≈3.08–3.18 ms/op → 3.04–3.10 ms/op; N=300 ≈5.05–5.09 ms/op → 4.79–4.97 ms/op; allocation unchanged (≈637 KB and 5905 allocs; ≈1.596 MB and 7616 allocs). The gain is small because the cache already served every block. The rest of the cost is the key walk itself (resolveBlock/toolBlockAt ≈ 30% of the re-lay) plus View composition. TestAllHitRepaintAllocatesLittlePerBlock is unchanged (695/939/958 B per block).

Depends on item 9.

**What:**
Recast at the regression check (2026-12-10).
**Goal:** a repaint whose layout inputs are unchanged walks block keys only, re-lays just the blocks whose key moved plus the separators on their edges, and splices them into the painted lines; a fold toggle on one block of 300 lays one block; a layout-input change, a root or stage change and a mid-list `place` take the full walk; every frame equals a nil-cache full repaint.
**Approach (assumed at the header base):** in `refreshViewport`, compare the new keys with the index; for each changed run rebuild its rows and the `railJoin` seams with both neighbours (padded-prompt `padSeps` included), shift later spans, write fresh slices. Fall back to the full `renderView` when row spans cannot be matched.

**Regression guard.** Adopt every G of regression-3 for item 10 — non-cacheable blocks re-laid on any generation move but not on blink-only; full walk after any paints.clear() or dropFrom since the last paint, excluding renderView's own prune (one signal, not a trigger list; a watch swap needs no signal of its own because forgetPaintedFrame already forces the full walk); every non-block segment re-laid on each incremental repaint and backHint added to the layout-input list; Tests name TestStreamSpliceMatchesAFullRepaint's mid-list sibling preview and first-token "consulted" assertions and restate them against the incremental path; "laid" blocks are counted as cacheable lookups (the paModel start-up box and session log excluded). The D: line (paintcache.go and entrykind.go record that uncacheable kinds change in place under an unmoved key) is honoured, not superseded: the item yields to it by the rule above (paintcache.go:26-29, entrykind.go:68-76). Also owns the doc.go paint-cache paragraph update for incremental re-lay. A block head present in only one of the old index and the new key walk (a Workflow retry retiring an earlier attempt mid-list via `retiredAttempts`; a delegation member's fold eliding or revealing its span via `resolveGroup`) is a changed run, or falls back to the full walk. The mutation script is hosted on a `newModel` Model: each step mutates `&m.transcript` and calls `m.refreshViewport()` before `sameAsFullRepaint`, since the bare-transcript script has no Model to re-lay through.

**Files:** internal/tui/render.go; internal/tui/model.go; internal/tui/paintcache.go; internal/tui/paintcache_test.go; internal/tui/doc.go
**Read first:** internal/tui/model.go — refreshViewport, splicedPaint, layout, settle; internal/tui/render.go — renderView, appendJoined, resolveBlock, resolveGroup, reserveWidgetCells; internal/tui/paintcache.go — paintBlock, paintCache.prune, paintCache.dropFrom, paintCache.clear, frameKey; internal/tui/workflowblock.go — retiredAttempts;
internal/tui/transcript.go — placeBehind, reset, refreshStartup, addLogNote, setTaskExpanded; internal/tui/watch.go — startWatch, clearWatchView, swapSessionView, forgetPaintedFrame;
internal/tui/paintcache_test.go — TestPaintCacheMatchesAColdRenderThroughEveryMutation, TestStreamSpliceMatchesAFullRepaint, fullRepaint, sameAsFullRepaint, coldRender; internal/tui/perfaudit_bench_test.go — paModel, BenchmarkPerfAuditFold
**Closes:** transcript-paint-unindexed
**Tests:** `TestFoldToggleLaysOnlyTheToggledBlock` (laid = cacheable lookups; the start-up box and session log excluded); every mutation of `TestPaintCacheMatchesAColdRenderThroughEveryMutation` re-run on a `newModel` Model (mutate `&m.transcript`, call `m.refreshViewport()`) and checked with `sameAsFullRepaint`; `TestPaintCacheMatchesAFullRepaintAcrossAWorkflowRetry` (a retry appended at the end retires its earlier attempt mid-list) and `TestPaintCacheMatchesAFullRepaintAcrossADelegationSpanFold` (a member's fold and unfold), each checked by `sameAsFullRepaint`; `TestStreamSpliceMatchesAFullRepaint`'s mid-list sibling preview and first-token "consulted" assertions restated against the incremental path; a start-up box rewritten after the model binds, a session-log note, a rooted task fold and a changed `backHint` each match a full repaint; a `/clear` reset or a session restore takes the full walk; `BenchmarkPerfAuditFold` before/after.
**Acceptance:**
- `go test -race -count=1 -run 'PaintCache|Splice|Golden|FoldToggle' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPerfAuditFold' ./internal/tui/`
**Commit:** `perf(tui): re-lay only the transcript blocks whose key moved`

## 11. A live-star blink re-lays only the live blocks — ✅ DONE (2026-12-11)

NOTES (2026-12-11): re-derived from the assumption that the blink flip still needed routing onto item 10's path. Item 10 had already done it: `frameKey.layout()` zeroes `blink`, so a flip takes `Model.relayBase` → `transcript.relayView`, and a settled block's key leaves out the phase (`blink && live`), so it keeps its rows. This item adds no relay code. It adds the memo and pins the property with `TestBlinkLaysOnlyTheLiveBlocks`: 300+ blocks, one live call. Each flip walks once, consults the cache for exactly one block, lays no uncacheable block, and equals the full repaint (`sameAsFullRepaint`).
NOTES (2026-12-11): the `hasLiveStar` memo is the value field `transcript.liveStar liveStarMemo{known, at, live}`. It is written only by the pointer method `transcript.freshenLiveStar`, through `Model.freshenLiveStar` (spinner.go), which runs at the top of `Model.settle` and of `Model.refreshViewport` and only when `liveStarBlink()` holds. `frameKey` reads it through `transcript.liveStarAt`, which never writes: a stale memo falls back to a scan, never to a wrong answer. Because the memo is a value field, the watch's transcript (copied from the owner, then reset, which touches) carries its own memo, so watch.go needed no change and is not in FILES.
NOTES (2026-12-11): `paintcache.go` was not in the plan's Files. It changed because `frameKey` lives there: one call site now reads `liveStarAt`, the `blink` field's comment was extended, and there is a new diagnostic counter `paintCache.liveStarScans` (bumped by `hasLiveStar` via the nil-safe `scannedLiveStar`). The counter sits on the shared cache pointer because a count kept on the transcript would be lost with the copy a value receiver scans on.
NOTES (2026-12-11): `TestLiveStarScansOncePerGeneration` covers one generation across three flips, with exactly one scan; it fails with 19 when `frameKey` calls `hasLiveStar` directly. The same test checks a watch swap: with the owner's memo live, the watched transcript, which has nothing open, answers not-live, and after `leaveWatch` the owner answers live again. The test sets the owner idle before `enterWatch`, because `canWatch` refuses while running.
NOTES (2026-12-11): BenchmarkPerfAuditIdle, before → after (1 run each, -benchmem, Pi 5): settled/N=48 1.73 → 1.77 ms/op; live/N=48 1.99 → 2.01 ms/op; settled/N=300 1.74 → 1.70 ms/op; live/N=300 2.30 → 2.32 ms/op. Allocations are unchanged (live/N=300 ≈516 KB, 6255 allocs). Item 10's relay had already taken the per-flip cost down to the live block, and a `hasLiveStar` scan is a cheap linear pass, so the memo saves too little to show above noise. The remaining live-versus-settled gap (≈0.6 ms at N=300) was not profiled.

Depends on item 10.

**What:**
**Goal:** a spinner tick that flips the blink phase lays only blocks with a live call (settled blocks neither hit nor miss the cache); `hasLiveStar` is answered once per transcript generation; frames equal a full repaint.
**Approach (assumed at the header base):** the blink flip reaches `refreshViewport` as a key change of the live blocks only, through item 10's path; cache `transcript.hasLiveStar` against `generation`. The preview segment and rooted prompt re-lay with the blink as today.

**Regression guard.** The `hasLiveStar` memo is never written through `frameKey`'s value receiver (paintcache.go): hold it as value fields on `transcript` filled at a pointer site (`settle`, model.go) before `frameKey` reads it, or give a pointer memo its own instance wherever `startWatch` replaces `paints` (watch.go), so the watch's transcript never answers with the parked owner's memo. A test counts `hasLiveStar` scans across ticks of one generation. The settled-blocks counter rests on item 10's rule that uncacheable blocks re-lay on a generation move only.

**Files:** internal/tui/transcript.go; internal/tui/spinner.go; internal/tui/model.go; internal/tui/watch.go; internal/tui/paintcache_test.go
**Read first:** internal/tui/transcript.go — hasLiveStar, hasOpenToolCall, touch; internal/tui/paintcache.go — frameKey, blockKeyOver; internal/tui/spinner.go — foldSpinnerTick, liveStarBlink; internal/tui/model.go — settle, refreshViewport;
internal/tui/watch.go — startWatch, clearWatchView; internal/tui/perfaudit_bench_test.go — BenchmarkPerfAuditIdle, paModel
**Closes:** live-star-repaints-transcript
**Tests:** `TestBlinkLaysOnlyTheLiveBlocks` (300 blocks, one live: counters move by one); `TestLiveStarScansOncePerGeneration` (several blink ticks, one generation: one scan; a watch swap answers for the watched transcript); `BenchmarkPerfAuditIdle` live/settled before/after.
**Acceptance:**
- `go test -race -count=1 -run 'Blink|LiveStar|PaintCache' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPerfAuditIdle' ./internal/tui/`
**Commit:** `perf(tui): repaint only the live blocks on a live-star blink`
