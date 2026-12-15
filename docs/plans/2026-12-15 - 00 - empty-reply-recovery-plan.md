# Empty-reply recovery — plan

**Goal:** Empty-response recovery fires for a model that explored through any tool, not only `read_file`, and the empty-reply fault says whether recovery ran and how many retries it spent. A new ship-off key, `empty-retry-ladder`, makes the second and third empty-reply retries send a context-aware nudge instead of repeating the first, for a bench arm to measure.
**Date:** 2026-12-15
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** ca05f22a6
**Closes:** empty-recovery-terminal-reads

**Sources:**
- `.capcom/issues/agentbench-efficiency-findings/empty-recovery-terminal-reads.md`, `.capcom/issues/agentbench-efficiency-findings/empty-recovery-gives-up.md`
- ADR 0071 (Floor guards; Decision 1 clause (c)), ADR 0077 (ship-off key precedent), ADR 0046 (the empty/capped fault wording)
- `docs/manual/configuration.md` §The ship-off keys; `.capcom/issues/agentbench-efficiency-findings/efficiency-keys-bench-arm.md` (bench-arm issue shape)

**Ratified design calls** (owner, 2026-12-15):
- **Progress gate:** past the first three assistant messages, progress is a file write or at least two DISTINCT tool calls (tool name plus arguments; whitespace and key order do not make calls distinct), whatever the tool. A model repeating one identical call still gets no recovery.
- **Fault clause:** the empty-reply fault (`emptyReplyErrFmt` path only; the capped wording is unchanged) ends with one of four clauses: ` — empty-response recovery retried once`, ` — empty-response recovery retried N times`, ` — empty-response recovery had no retry left`, or ` — empty-response recovery did not fire`.
- **No retry left:** when empty-response recovery fired on the faulting reply but the Turn's shared post-response retry budget was already spent and it had made no honoured retry this Turn, the fault ends ` — empty-response recovery had no retry left`; ` — did not fire` is only for a Turn where the guard never fired; ` — retried once` / ` — retried N times` count honoured retries.
- **Ladder:** retry 1 sends the completion-check nudge as today. Retries 2 and 3: when the conversation holds no file-mutating call, a nudge to write the first file now with `write_file`; otherwise a nudge to make the next tool call now without planning again.
- **Ship state:** the ladder is behind a new ship-off key `empty-retry-ladder` (default false, off under Bypass, a `/settings` row), never on for the bare loop until a bench arm turns it on.
- **Both keys on:** with `retry-carries-reasoning` also on and the reply reasoned, a ladder retry sends the reasoning carry with the ladder line appended after it, separated by a blank line.
- **Issues:** item 5 files the bench arm and moves `empty-recovery-terminal-reads`' bench re-run bullet onto it; `empty-recovery-gives-up` stays open until that bench result is in.

**Standing requirements:**
- skills: coding-standards
- Tests that need a model script `internal/stubllm` (never an `httptest` upstream); durations through `internal/testtime`.
- Pi box: run tests only narrowed to one package and one `-run` pattern with `GOMEMLIMIT=2GiB`; never two test runs at once; never `-race` over a whole heavy package.
- `internal/floor` stays pure and never imports `internal/agent` or `internal/tools` (`internal/floor/doc.go`).
- Items 3 and 4 land in the same run: the run must not close out between them, because item 3 documents the ladder (manual bullet, registry row Desc) that item 4 implements.

**Out of scope:**
- Per-retry temperature or effort changes (the bench proxy overwrites sampling).
- Counting writes made through `terminal` as file writes.
- Running the bench arm (apogee-sim work); flipping `empty-retry-ladder` on.

**Regression check (2026-12-15, ca05f22a6):**
- 1: recast — writer's decision applied (**Closes:** moved to the header; ADR 0071 amendment `adr-0071-amend-1215`), superseding for this guard ADR 0071 Decision 1's "keeping their decision logic verbatim" and `internal/floor/emptyreply.go:35`'s "unchanged by the promotion"; guards folded (one canonicaliser, no `json.Compact`; the agent-level test named inside the Acceptance pattern).
- 2: guard folded (fired-but-unhonoured recovery reads "did not fire", pinned; `TestAReplyWhoseOnlyNativeCallLacksAnIDFaults` added to Acceptance; delegated-fault tool results carry the clause).
- 3: recast — draft items 3 and 4 merged into one commit (writer's decision); guards folded (one package per Acceptance line; the ship-off comment rule stated with its grep; the cmd/apogee `-run` pattern corrected from the non-existent `TestWireConfig`).
- draft 4: removed — folded into item 3 (writer's decision); draft items 5 and 6 renumbered 4 and 5.
- 4 (draft 5): guard folded (write branch only when the menu offers a file-mutating tool; `internal/floor/doc.go` and every recovery comment updated), superseding the "not ported" divergence note at `internal/floor/emptyreply.go:14-17` for the attempt-2 ladder under the key.
- 5 (draft 6): guard folded (the bench re-run bullet moved by `capcom update`, checked in Acceptance).
- 1 (round 2): guards folded (every comment describing the progress gate as reads/paths rewritten, found by the stated grep; `domaintest.go` and `tooluse_test.go` added to Files; `callArgumentsKey` and the tool-loop breaker stay raw-byte, the canonicaliser a new helper in `conversation.go`).
- 2 (round 2): recast — owner decision: a fourth fault clause ` — empty-response recovery had no retry left` (header Ratified design calls), replacing the round-1 "did not fire" reading for a booked-but-unhonoured firing; its test pinned.
- 3 (round 2): guard folded (`cmd/apogee/wire_boot_test.go` added, the ship-off comment grep widened to `cmd/apogee/*_test.go` and `internal/agent/*_test.go`); writer's decision: items 3 and 4 land in the same run (also a header standing requirement).

## 1. Count any distinct tool calls as progress for empty-reply recovery — ✅ DONE (2026-12-15)

NOTES (2026-12-15): consequential edit — internal/floor/toolnames.go: made necessary by the progress gate no longer using isReadTool (its readToolNames/isReadTool comments named "recent progress" / "progress detection")
NOTES (2026-12-15): TestRecoverEmptyTreatsRecentEditAsProgress restructured — appending an edit to four identical reads now makes two distinct calls, so the test no longer isolated the write branch; it now compares four identical reads (control) against four identical edits (one distinct call, write branch only)
NOTES (2026-12-15): added floor test TestRecoverEmptyFiresAfterTerminalReads (the plan's "TestRecoverEmpty… floor test"); the agent test TestEmptyReplyRecoveryFiresAfterTerminalReads was confirmed to fail against the base hasRecentProgress

**What:** Recast at the regression check (2026-12-15). Fixes `empty-recovery-terminal-reads`: a model that read the workspace through `terminal` (`cat`) faults on its first empty reply because the recovery's progress gate counts only `read_file`-family paths.

**Regression guard.** (writer's decision) remove item 1's **Closes:** line and put `**Closes:** empty-recovery-terminal-reads` in the header block instead, since items 1, 2 and 6 together meet that issue's acceptance; item 1 also adds a dated ADR 0071 amendment child Note `adr-0071-amend-1215` (`capcom know add --id adr-0071-amend-1215 --parent adr-0071`), named on ADR 0071's Status line and added to its reading-order list, recording that the empty-response recovery progress gate widened to "a file write or two distinct tool calls" (owner, 2026-12-15) and why it meets Decision 1 clause (c): the guard only replaces a Turn fault with a retry, so firing in more cases cannot make the bare loop worse; add the ADR files to item 1's Files and `capcom check` to its Acceptance. (Item 6 of the draft is item 5 after the renumbering.) The amendment supersedes, for this guard, ADR 0071 Decision 1's "keeping their decision logic verbatim" (`.capcom/knowledge/decisions/adr-0071/adr-0071-decision-1.md:11`) and the "unchanged by the promotion" comment at `internal/floor/emptyreply.go:35`.
One canonicaliser: unmarshal the arguments into `any` and `json.Marshal` them (encoding/json sorts map keys), keying by the raw bytes on an unmarshal error — never `json.Compact`, which keeps key order. The agent-level test is named `TestEmptyReplyRecoveryFiresAfterTerminalReads` so the Acceptance pattern runs it.
Every comment describing the recovery's progress gate as reads or paths is rewritten (not only the ones the Approach names), found by `grep -rn -i 'distinct path\|distinct reads\|progress signal\|read-counting\|two distinct' internal/floor internal/domain/domaintest internal/agent` — e.g. `domaintest.go`'s `ReadCall`, `tooluse_test.go`'s `readCall`, `TestHasRecentProgress`'s doc comment.
`callArgumentsKey` (and so the tool-loop breaker, pinned byte-identical at `loopbreak.go` and `loopbreak_test.go`) stays raw-byte and is not changed; the canonicaliser is a new helper in `conversation.go` used only by `hasRecentProgress`.

**Goal:** `hasRecentProgress` returns true for a conversation with more than three assistant messages when any assistant tool call is file-mutating or the assistant messages hold at least two distinct tool calls (by tool name and canonical arguments); a conversation past three assistant messages whose only tool calls are one identical call repeated returns false.

**Approach (assumed at the header base):** In `internal/floor/conversation.go`, replace the `readPaths` set in `hasRecentProgress` with a set keyed by tool name plus canonicalised arguments (unmarshal into `any` and remarshal with `json.Marshal`, so key order and whitespace do not count; arguments that are not valid JSON key by their raw bytes). Keep the `assistantCount <= 3` and `hasWrites` cases. Rewrite its doc comment and the `shouldRecoverEmpty` / `RecoverEmpty` comments in `internal/floor/emptyreply.go` that describe the gate as apogee-sim's `@pin` rule unchanged: state the new rule and that it widened on 2026-12-15 (this plan). `isReadTool` and `toolCallPath` are not changed (other guards use them).

**Files:** internal/floor/conversation.go, internal/floor/emptyreply.go, internal/floor/conversation_test.go, internal/floor/emptyreply_test.go, internal/floor/tooluse_test.go, internal/domain/domaintest/domaintest.go, internal/agent/emptyreply_test.go, .capcom/knowledge/decisions/adr-0071.md, .capcom/knowledge/decisions/adr-0071/adr-0071-amend-1215.md
**Read first:** internal/floor/conversation.go — hasRecentProgress; internal/floor/emptyreply.go — RecoverEmpty, shouldRecoverEmpty; internal/floor/loopbreak.go — callArgumentsKey (leave as is);
internal/floor/conversation_test.go — TestHasRecentProgress; internal/floor/emptyreply_test.go — TestRecoverEmptyNoOpCases;
internal/agent/floorguards_test.go — hasGuardFire; internal/agent/harness_test.go — toolCallTurn

**Tests:**
- `TestHasRecentProgress` gains cases: Run 3 shape (`list_dir`, one `read_file`, seven `terminal` calls with different `cat` commands) → true; Run 2 shape (four `terminal` calls, then `task_list`) → true; one `read_file` of the same path repeated five times → false; two calls differing only in JSON key order → false.
- `TestRecoverEmpty…` floor test: the Run 3 shape followed by an empty response fires the guard.
- Agent-level stubllm test `TestEmptyReplyRecoveryFiresAfterTerminalReads` in `internal/agent/emptyreply_test.go`: the Run 3 shape scripted, then a reasoning-only empty reply (`stubllm.Turn{Reasoning: …}`), then a text reply; the Turn completes, the guard fire is booked once, and the request count shows one retry.

**Acceptance:**
- `GOMEMLIMIT=2GiB go test -count=1 ./internal/floor/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'TestEmptyReply|TestFloorGuard_' ./internal/agent/`
- `capcom check`

**Commit:** `fix(floor): count any distinct tool calls as progress for empty-reply recovery`

## 2. Name empty-response recovery's retries in the empty-reply fault — ✅ DONE (2026-12-15)

NOTES (2026-12-15): the fired ids reach the loop through a new fourth return of `fireCascade` (the ids it already collected for SeamClosedEvent) and a sibling `firePostResponse` that reports whether `empty-response-recovery` was booked; `reviewedOutcome` takes that flag and passes the picked clause (`emptyRecoveryClause`) to `replyFault`/`emptyReplyFault`, which append it to the `emptyReplyErrFmt` wording only.
NOTES (2026-12-15): the four clause tests sit in one new table test, `TestEmptyReplyFaultNamesWhatRecoveryDid` (switched off → did not fire; always-empty reasoning-only → retried 3 times; one recovery retry then an armed reaction spends the rest → retried once; armed reaction spends all three first → had no retry left). `TestFloorGuard_AlwaysEmptyTerminatesAtCap` is left as it was (it pins no fault text, and its file is not in the item's Files).

**What:** Recast at the regression check (2026-12-15). Part of `empty-recovery-terminal-reads`' acceptance: the fault reads the same whether recovery never fired or ran out, so a trace cannot tell the two apart. The fault is model-facing too: a delegated Turn's fault becomes the parent's error tool result (`subAgentFaultPrefix+cause`, `internal/agent/subagent.go` and `internal/agent/workflowspawn.go`), so the clause reaches the parent model — accepted as such.

**Regression guard.** The count is the empty-response recovery retries the Turn HONOURED: a recovery firing that is booked (`fireLeg` → `bookFiring`) but not honoured, because another retry guard spent the post-response retry budget, does not count. (owner, 2026-12-15) When empty-response recovery fired on the faulting reply but the Turn's shared post-response retry budget was already spent and it had made no honoured retry this Turn, the fault ends ` — empty-response recovery had no retry left`; ` — did not fire` is only for a Turn where the guard never fired; ` — retried once` / ` — retried N times` count honoured retries. A test pins the "had no retry left" clause (another post-response retry spends the budget first, then an empty reply). Add `TestAReplyWhoseOnlyNativeCallLacksAnIDFaults` (its pinned `"upstream returned an empty reply (finish: tool_calls)"` gains the clause) to the first Acceptance command's `-run` pattern.

**Goal:** A Turn that faults with the empty-reply wording ends its fault with exactly one of the four clauses in the header's Fault-clause call, the count being the empty-response recovery retries the Turn honoured; the capped-reply wording and every non-empty path are byte-identical to before.

**Approach (assumed at the header base):** Add a per-Turn counter to `turnRun` (`internal/agent/turn.go`). In `respondAndReview` (`internal/agent/loop.go`), when the post-response cascade's retry is honoured, increment it if the builtin `empty-response-recovery` reaction is among the ids the cascade booked: give `fire` a sibling (or extend `fireCascade`'s caller in `internal/agent/reactions.go`) that returns the `fired` ids `fireCascade` already collects. Pass the count into `replyFault` / `emptyReplyFault` from `reviewedOutcome` and append the clause to `emptyReplyErrFmt`'s output only. Update every doc quoting the full fault text with its finish suffix (`grep -rn "upstream returned an empty reply (finish" docs/ README.md`) to show the clause.

**Files:** internal/agent/turn.go, internal/agent/loop.go, internal/agent/reactions.go, internal/agent/emptyreply_test.go, internal/agent/loop_test.go, cmd/apogee/e2e_schedule_test.go, docs/manual/configuration.md
**Read first:** internal/agent/loop.go — respondAndReview, emptyReplyFault, emptyReplyErrFmt; internal/agent/reactions.go — fireCascade, bookFiring; internal/agent/turn.go — turnRun;
internal/agent/subagent.go — subAgentFaultPrefix; internal/agent/loop_test.go — TestAReplyWhoseOnlyNativeCallLacksAnIDFaults

**Tests:**
- `TestEmptyReplyFailsTheTurn` (no tools): fault ends ` — empty-response recovery did not fire`.
- `TestEmptyReply_UnparsedHarmonyToolCallFaults` / an always-empty reasoning-only stubllm test: fault ends ` — empty-response recovery retried 3 times`.
- A test with `empty-response-recovery: false`: ` — did not fire` clause.
- A `TestEmptyReply…` stubllm test where another retry guard spends the three post-response retries and the fourth reply is empty: the recovery firing is booked, and the fault ends ` — empty-response recovery had no retry left`.
- `loop_test.go` and `e2e_schedule_test.go` pins updated to the exact emitted string.

**Acceptance:**
- `GOMEMLIMIT=2GiB go test -count=1 -run 'TestEmptyReply|TestFloorGuard_AlwaysEmpty|TestAReplyWhoseOnlyNativeCallLacksAnIDFaults' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'TestE2EFiringMarksAnAbandonedFinalTurn|TestDaemonFaultedVerbColumn' ./cmd/apogee/`

**Commit:** `fix(agent): name empty-response recovery's retries in the empty-reply fault`

## 3. Add the empty-retry-ladder ship-off key and its /settings row — ✅ DONE (2026-12-15)

NOTES (2026-12-15): the Agent's accessor is `emptyRetryLadder()` (internal/agent/agent.go, beside `stableSystem()`); its only caller in this commit is `TestAgentEmptyRetryLadderShipOffAccessorResolvesBypass`, and item 4 adds the engine consumer.
NOTES (2026-12-15): the guard's grep also found "three ship-off keys" in the Generation doc comment (internal/domain/reaction.go) and in generationOf's comment (cmd/apogee/wire_settings.go), both listed files; both now say four.
NOTES (2026-12-15): gofmt re-aligned one adjacent line of the `owns` map in TestRegistrySetIsTheInverseOfRead (internal/config/registry_test.go) after the new pair went in; only whitespace changed.
NOTES (2026-12-15): the manual bullet leaves out the retry budget count, because the three retries come from the Turn's shared post-response retry budget (maxPostResponseRetries), not from the guard itself.

**What:** Recast at the regression check (2026-12-15). The key's config and domain half and its engine, settings and manual wiring, no behaviour: a fourth ship-off key beside `retry-carries-reasoning`, `stable-system-message`, `git-tools-need-repo`, built the same way. Carry the key from Options to the Agent's live Generation, to child agents, and onto its own `/settings` row; document it.

**Regression guard.** (writer's decision, following the 2026-12-12 bench-efficiency plan's item 3 precedent) merge item 4 into item 3 so no intermediate commit is red: the merged item carries both items' Goal clauses, Files, Tests and Acceptance (including the cmd/apogee tests), the Agent's RLock'd accessor plus an internal/agent test whose name contains ShipOff that flips the key and then Bypass through SetReactions and asserts the accessor's answer (gives `unused` a caller and checks the Bypass clause), and the manual bullet; its commit line is `feat(config): add the empty-retry-ladder ship-off key and its /settings row`. Remove item 4 and renumber items 5→4 and 6→5, fixing every "Depends on item N" and cross-reference (the ladder item depends on items 2 and 3; the bench-arm item on the ladder item).
Every comment, test files included, that counts or lists the ship-off keys names four, found by `grep -n -i 'three\|GitToolsNeedRepo\|git-tools-need-repo'` over each listed file and over `cmd/apogee/*_test.go` and `internal/agent/*_test.go` (it finds `cmd/apogee/wire_boot_test.go`'s "The three ship-off keys ride the same trip", which no listed file carries). One package per Acceptance line; the cmd/apogee pattern names the projection and registry-order tests that exist (`TestWireConfig` matches none).
(writer's decision) Items 3 and 4 land in the same run: the run must not close out between them, because item 3 documents the ladder (manual bullet, registry row Desc) that item 4 implements.

**Goal:** `empty-retry-ladder: true` in a config file reaches `Options` and `domain.Config`/`domain.Generation`; the Generation accessor reads false under Bypass; the registry row is a bool defaulting to false, editable; the seeded template carries `empty-retry-ladder: false`. The Agent exposes an RLock'd accessor for the key that reads false under Bypass; a sub-agent inherits it; the `/settings` row applies it live; `docs/manual/configuration.md` §The ship-off keys and `docs/manual/commands.md` list four keys, the new bullet describing the ladder exactly as the header's Ladder and Both-keys calls state.

**Approach (assumed at the header base):** Mirror `RetryCarriesReasoning` in `internal/config/config.go` (fileConfig field), `internal/config/options.go`, `internal/config/registry.go` (row after `git-tools-need-repo`, template order; Desc ends "Not a Floor guard: off until bench evidence turns it on."), `internal/config/defaults/config.yaml` (prose block "Three more switches" becomes four, plus the line), `internal/domain/reaction.go` (`Generation.EmptyRetryLadder`, accessor `EmptyRetryLadderOn()`), `internal/domain/config.go`. Then mirror `RetryCarriesReasoning` / `carriesReasoning()` through `internal/agent/construct.go` (`generationSeed`), `internal/agent/agent.go` (`installGeneration`, a sibling accessor of `stableSystem()`), `internal/agent/subagent.go` (child inheritance), `cmd/apogee/wire_config.go`, `cmd/apogee/wire_engine.go` (`seedGeneration`), `cmd/apogee/wire_settings.go` (`generationOf`, a `setEmptyRetryLadder`, the `settingsEntry` row, `applyEmptyRetryLadder`). No engine consumer of the accessor yet (item 4); its one caller here is the ShipOff test. Every comment, test files included, that counts or lists the ship-off keys in these files names four (the guard's grep).

**Files:** internal/config/config.go, internal/config/options.go, internal/config/registry.go, internal/config/defaults/config.yaml, internal/domain/reaction.go, internal/domain/config.go, internal/config/registry_test.go, internal/config/config_test.go, internal/domain/reaction_test.go, internal/agent/construct.go, internal/agent/agent.go, internal/agent/subagent.go, cmd/apogee/wire_config.go, cmd/apogee/wire_engine.go, cmd/apogee/wire_settings.go, internal/agent/setlive_test.go, cmd/apogee/wire_settings_test.go, cmd/apogee/wire_config_test.go, cmd/apogee/settingsrows_test.go, cmd/apogee/wire_boot_test.go (comment only), docs/manual/configuration.md, docs/manual/commands.md
**Read first:** internal/config/registry.go — KeyRegistry git-tools-need-repo row; internal/domain/reaction.go — GitToolsNeedRepoOn; internal/agent/agent.go — installGeneration;
internal/agent/subagent.go — childCfg ship-off inheritance; cmd/apogee/wire_settings.go — generationOf, applyGitToolsNeedRepo; cmd/apogee/wire_settings_test.go — shipOffSettingKeys;
internal/agent/setlive_test.go — TestAgentSetReactionsCarriesTheShipOffKey

**Tests:**
- add the key's row to `TestRegistryShipOffKeyRowsAreBoolsDefaultingOff`, `TestRegistrySetIsTheInverseOfRead`, `TestEveryConfigKeyReachesTheOptions` / `everyKeyFileConfig`, `TestApplyConfigShipOffKeys`, `TestGenerationShipOffKeyAccessorsResolveBypass`.
- add the key to `shipOffKeys` (`setlive_test.go`), `shipOffSettingKeys` (`wire_settings_test.go`), `projectionOptions` / `assertCarriesProjection` (`wire_config_test.go`), `fabricatedSettings` and `TestSettingsRowsFormatEffectiveValues` (`settingsrows_test.go`).
- a new `internal/agent` test whose name contains `ShipOff`: flip `empty-retry-ladder` on through `SetReactions` and assert the Agent's accessor reads true, then switch Bypass on through `SetReactions` and assert it reads false.

**Acceptance:**
- `GOMEMLIMIT=2GiB go test -count=1 -run 'ShipOff|TestRegistry|TestEveryConfigKey|TestTemplateMentions|TestEmbeddedDefaultConfig' ./internal/config/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'Generation' ./internal/domain/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'ShipOff' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'ShipOff|TestEveryEditableSettingKeyHasAnApply|TestLiveSettingsOptionsFollowEveryApply|TestManualDocumentsEverySettingsKey|TestSettingsRows|TestBootConfig|TestEveryDriverCarriesTheProjectedConfig|TestProjectConfig|TestSettingsTableIsInRegistryOrder' ./cmd/apogee/`

**Commit:** `feat(config): add the empty-retry-ladder ship-off key and its /settings row`

## 4. Send a context-aware nudge on later empty-reply retries under the ladder key — ✅ DONE (2026-12-15)

NOTES (2026-12-15): the floor function is `floor.EmptyRetryLine(resp) (line, ok)` — ok is false on the first retry (`resp.EmptyRetries() == 0`), so `recoverEmpty` falls back to the nudge or the carry; a second exported helper, `floor.IsEmptyRetryLine`, lets `isReasoningCarry` recognise carry + blank line + ladder line as the one carry.
NOTES (2026-12-15): the Response seam is `SetEmptyRetries`/`EmptyRetries` (beside `SetThinkingBlocks`), stamped in `respondAndReview` just before `firePostResponse`; it bumps Revision like every mutator, which is harmless because the dispatcher's revision bracket opens after it.
NOTES (2026-12-15): the write branch of EmptyRetryLine now keys on the menu offering `write_file` itself (new const emptyRetryWriteTool, helper offersTool replacing offersFileMutatingTool); a menu whose only writer is another file-mutating tool (edit_file, create_file, ...) gets the act line. Smallest change: the prompt asset is unchanged; floor imports nothing new.
NOTES (2026-12-15): consequential edit — docs/manual/configuration.md: made necessary by the write branch now requiring `write_file` on the menu (the empty-retry-ladder bullet names that condition).
NOTES (2026-12-15): consequential edit — .capcom/knowledge/glossary/glossary-safety/floor-guard.md: made necessary by the same change ("the menu offers a write tool" -> "offers `write_file`").
NOTES (2026-12-15): CHANGELOG folded into item 4's entry — notes-4.md's CHANGELOG text (run-local, gitignored) now reads "the tool menu offers `write_file`" in place of "offers a write tool"; this fix adds no entry of its own.
NOTES (2026-12-15): the open issue retry-ladder-bench-arm's body still summarises the write line without the menu condition (it never stated one); left untouched since implementers do not edit tickets — closeout may tighten it.

**What:** Depends on items 2 and 3. Part of `empty-recovery-gives-up` (it stays open; see header). The second and third retries repeat the first nudge and recover 31 % and 9 %.

**Regression guard.** Retries 2 and 3 take the write branch only when `resp.View().Tools()` offers a file-mutating tool (`isFileMutatingTool` over the menu); otherwise they send the act line, so a menu without `write_file` (Plan mode with no scratch dir) never spends a retry on a refused call. Every comment that says what empty-response recovery sends names the ladder under its key (`grep -rn "completion-check nudge\|not ported" internal/floor internal/agent/builtins.go`), `internal/floor/doc.go`'s file map included; this supersedes, for the attempt-2 ladder under the key, the bench-pending "not ported" divergence note at `internal/floor/emptyreply.go:14-17`.

**Goal:** With `empty-retry-ladder` off, every empty-response retry sends what it sends today. With it on, retry 1 sends the completion-check nudge and retries 2 and 3 send the write-first-file nudge when the conversation holds no file-mutating call, else the next-tool-call nudge; with `retry-carries-reasoning` also on and the reply reasoned, retries 2 and 3 send the carry followed by a blank line and the ladder line.

**Approach (assumed at the header base):** Stamp the item-2 per-Turn empty-recovery count on the Response before the post-response Moment through an engine-seam setter in `internal/domain/response.go` (beside `SetThinkingBlocks`), set in `respondAndReview`; `PostResponseFunc`'s signature is unchanged. In `internal/floor/emptyreply.go` add a pure exported function giving the ladder line for a response (two new prompt assets, e.g. `prompts/empty-retry-write.txt`, `prompts/empty-retry-act.txt`; not `tail-write-implementation.txt`, which belongs to the loop breaker), using `isFileMutatingTool` over the whole conversation. `(*Agent).recoverEmpty` (`internal/agent/builtins.go`) composes it with the key accessor and the carry. `isReasoningCarry` / `placeReasoningCarry` (`internal/agent/loop.go`) must still place a carry that ends with a ladder line as the one carry. Update the empty-response recovery entry in `.capcom/knowledge/glossary/glossary-safety/floor-guard.md` and `internal/floor/doc.go`'s file map entry for the guard.

**Files:** internal/domain/response.go, internal/agent/loop.go, internal/agent/builtins.go, internal/floor/emptyreply.go, internal/floor/doc.go, internal/floor/prompts/empty-retry-write.txt, internal/floor/prompts/empty-retry-act.txt, internal/floor/emptyreply_test.go, internal/agent/emptyreply_test.go, .capcom/knowledge/glossary/glossary-safety/floor-guard.md
**Read first:** internal/agent/builtins.go — recoverEmpty; internal/agent/loop.go — respondAndReview, isReasoningCarry, placeReasoningCarry; internal/floor/emptyreply.go — RecoverEmpty, completionCheckNudge;
internal/floor/toolnames.go — isFileMutatingTool; internal/agent/emptyreply_test.go — TestEmptyReplyRecoveryCarriesTheReasoningOnAToolTail

**Tests:**
- Agent-level stubllm test, always-empty reasoning-only (`stubllm.Turn{Reasoning: …, Repeat: true}`): asserts the injected text of each of the three retries, for key off (the completion-check nudge three times), key on with no writes (nudge, write, write), key on after a `write_file` call (nudge, act, act), and key on plus `retry-carries-reasoning` (carry; carry + ladder line twice).
- Floor tests for the ladder function's two branches, plus a menu offering no file-mutating tool with no writes in the conversation → the act line.
- Existing `TestEmptyReplyRecovery…`, `TestFloorGuard_EmptyReply…`, `TestRetryView_…` pass unchanged.

**Acceptance:**
- `GOMEMLIMIT=2GiB go test -count=1 ./internal/floor/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'TestEmptyReply|TestFloorGuard_|TestRetryView_|TestCapRetry|TestPlaceReasoningCarry' ./internal/agent/`

**Commit:** `feat(agent): send a context-aware nudge on later empty-reply retries under empty-retry-ladder`

## 5. File the empty-retry-ladder bench arm — ✅ DONE (2026-12-15)

NOTES (2026-12-15): re-derived from the plan's issue id `empty-retry-ladder-bench-arm`: capcom refuses it ("5 words, at most 4"), so the bench arm is filed as `retry-ladder-bench-arm` (the `<subject>-bench-arm` shape of `context-fill-bench-arm`); the Regression guard's replacement bullet on `empty-recovery-terminal-reads` and the dep on `empty-recovery-gives-up` name that id, so the item's Acceptance commands read `capcom show retry-ladder-bench-arm` in place of the plan's id.

**What:** Depends on item 4. File the apogee-sim bench arm that can turn the key on, and hand it the two issues' bench bullets.

**Regression guard.** Move `empty-recovery-terminal-reads`' bench bullet off it before closeout closes it: `capcom update empty-recovery-terminal-reads --body-replace-old "- On a bench re-run, no run faults on an empty reply without a recovery firing first." --body-replace-new "- The bench re-run is tracked by empty-retry-ladder-bench-arm."`, checked by `capcom show empty-recovery-terminal-reads --section acceptance` in Acceptance.

**Goal:** `capcom show empty-retry-ladder-bench-arm` shows an open issue under `agentbench-efficiency-findings` whose Acceptance carries `empty-recovery-gives-up`'s bench bullets (workflow-dsl-engine aborts halved against stock in the same bundle, ≥26 runs per arm; no acceptance drop on the other four tasks against Bypass) and `empty-recovery-terminal-reads`' bullet (no run faults on an empty reply without a recovery firing first); `empty-recovery-gives-up` depends on it and names this plan.

**Approach (assumed at the header base):** `capcom create --id empty-retry-ladder-bench-arm --parent agentbench-efficiency-findings --priority 1 --title …` with a body in the shape of `efficiency-keys-bench-arm` ("This is apogee-sim work, not apogee."); `capcom dep add empty-recovery-gives-up empty-retry-ladder-bench-arm`; `capcom update empty-recovery-gives-up --plan '2026-12-15 - 00 - empty-reply-recovery-plan.md'`; `capcom log` on both issues naming the shipped commits.

**Files:** .capcom/issues/agentbench-efficiency-findings/empty-retry-ladder-bench-arm.md, .capcom/issues/agentbench-efficiency-findings/empty-recovery-gives-up.md, .capcom/issues/agentbench-efficiency-findings/empty-recovery-terminal-reads.md
**Read first:** .capcom/issues/agentbench-efficiency-findings/efficiency-keys-bench-arm.md — body shape, "This is apogee-sim work, not apogee."; .capcom/issues/agentbench-efficiency-findings/empty-recovery-gives-up.md — Acceptance bench bullets; .capcom/issues/agentbench-efficiency-findings/empty-recovery-terminal-reads.md — Acceptance last bullet;
capcom create --help — --parent, --priority, --acceptance; capcom update --help — --plan, --body-replace-old

**Tests:** none (issue register only).

**Acceptance:**
- `capcom show empty-retry-ladder-bench-arm`
- `capcom dep list empty-recovery-gives-up`
- `capcom show empty-recovery-terminal-reads --section acceptance`
- `capcom check`

**Commit:** `chore(capcom): file the empty-retry-ladder bench arm`
