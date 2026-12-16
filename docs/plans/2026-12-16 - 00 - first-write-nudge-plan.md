# First-write nudge — plan

**Goal:** A new ship-off key, `first-write-nudge`, puts a short note on the tail of every request until the first file write, asking the model to write a small first file before planning the whole solution, for a bench arm to measure against the empty reasoning-only first reply. `retry-carries-reasoning` is removed, and `reaction_fired` for empty-response recovery names the retry text it sent.
**Date:** 2026-12-16
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 85cb2cc3d

**Regression check (2026-12-16, 85cb2cc3d):**
- 1: guard folded (writer's decision on `internal/agent/emptyreply_test.go`; loop-breaker test rename and widened prose grep)
- 2: recast — the retired key is exempted from the unknown-key walk; yields to the house rule in `internal/config/unknownkeys.go` (retired template keys are never announced or stripped)
- 3: guard folded (four firings, shared `retryGuard` adapter, named doc homes)
- 4: guard folded (ship-off counts back to four)
- 5: recast — a per-Agent first-write latch replaces the conversation scan; sub-agent writes out of scope; registry Desc clause dropped (item 4 writes it)
- 6: guard folded (bench-arm body retires apogee-sim's `apogee-retry-carries-reasoning` arm; `--plan` on four named issues; `capcom check` baseline)
- 2 (re-check): guard folded — writer's decision: the Goal says the retired key loads silently and is ignored (the `walkUnknownKeys` exemption)
- 5 (re-check): guard folded — writer's decision: `/clear` resets the first-write latch and no note while wrapping up; latch seeded in `restoreState` (state.go added); `floor.HasFileMutatingCall` exported as the agent's seam, yields to `internal/floor/toolnames.go`'s one-question `IsFileMutatingTool`; Goal reworded to the latch

**Sources:**
- `.capcom/issues/agentbench-efficiency-findings/reasoning-only-first-reply.md`, `retry-text-missing-trace.md`, `empty-recovery-gives-up.md`, `reasoning-only-retry-replans.md` (same directory)
- Closed bench arms: `.capcom/issues-closed/agentbench-efficiency-findings/retry-ladder-bench-arm.md`, `efficiency-keys-bench-arm.md` (reports from apogee-sim)
- apogee-sim `docs/diagnostics/2026-12-16 - agentbench-retry-ladder-run.md`
- ADR 0071 (Floor guards), ADR 0077 (ship-off key precedent), ADR 0050 (effort is a semantic dial; numeric reasoning budgets rejected)
- `docs/manual/configuration.md` §The ship-off keys; archived plan `docs/plans/archived/2026-12-15 - 00 - empty-reply-recovery-plan.md` (key template)

**Ratified design calls** (owner, 2026-12-16):
- **Approach:** a prompt push for a small first file, not a lower effort or a reasoning cap (apogee sends no token budget, and the bench proxy strips and forces every effort field, so only a prompt change is measurable on today's bench).
- **When:** a request-scoped tail note on every request while nothing has been written and the menu offers `write_file`; gone after the first write. The system message never changes.
- **Key:** `first-write-nudge` — default false, file-only plus a `/settings` row, forced off by Bypass, inherited by sub-agents, seeded `first-write-nudge: false`.
- **Wording:** "If this task needs new or changed files, do not plan the whole solution first: write a small first file now with write_file (a skeleton of the main part is enough) and build on it step by step."
- **`retry-carries-reasoning`:** dropped — key, reasoning carry, `/settings` row, docs. Empty-response recovery becomes nudge-or-ladder; the cap retry re-sends the identical request once.
- **Issues:** `empty-recovery-gives-up` and `reasoning-only-retry-replans` fold into `reasoning-only-first-reply` and close; `reasoning-only-first-reply` stays open until the new bench arm reports.

**Standing requirements:**
- skills: coding-standards
- Tests that need a model script `internal/stubllm` (never an `httptest` upstream); durations through `internal/testtime`.
- Pi box: run tests only narrowed to one package and one `-run` pattern with `GOMEMLIMIT=2GiB`; never two test runs at once; never `-race` over a whole heavy package.
- `internal/floor` stays pure and never imports `internal/agent` or `internal/tools` (`internal/floor/doc.go`).
- Items 1 and 2 land in the same run (item 1 leaves a key that does nothing until item 2 removes it).

**Out of scope:**
- Lowering effort or capping reasoning per request; any wire or dialect change.
- Running the bench arm (apogee-sim work); flipping `first-write-nudge` or `empty-retry-ladder` on.
- Counting writes made through `terminal` as file writes.
- Counting a sub-agent's writes in the parent's first-write latch: a coordinator that delegates the writing through `sub_agent` keeps carrying the note (the bench arm reads this).

## 1. Remove the reasoning carry from the cap retry and empty-response recovery — ✅ DONE (2026-12-16)

NOTES (2026-12-16): the cap-retry identity assertion kept from the old `TestCapRetryCarriesTheReasoningOnAUserTail` key-off row as `TestCapRetryResendsTheIdenticalRequest` (renamed: the old name described the removed carry); `TestEmptyReplyRecoveryWithoutReasoningSendsTheNudgeUnderTheCarryKey`, `TestPlaceReasoningCarry_PlacesByTailRole`, `TestCapRetryAndRecoveryCarryOnlyTheNewestReasoning`, `TestCapRetryCarryKeepsTheLoopBreakerAlternation` and `TestEmptyReplyRecoveryCarriesTheReasoningOnAToolTail` deleted with the carry helpers.
NOTES (2026-12-16): the `reasoning-carry` row of `TestToolLoopBreakOnAnAlternatingRepeatUnderARequestStampedNote` was dropped rather than renamed, since a "task list" row already exists and a renamed copy would duplicate it; the single-case test was renamed `TestToolLoopBreakOnAnAlternatingRepeatUnderATaskListNote` with its assertion kept. `carryTopic` in internal/domain/request_test.go keeps its identifier with the neutral value `replaced-note`.
NOTES (2026-12-16): `floor.IsEmptyRetryLine` (and its test) and `lastRunes` removed — `isReasoningCarry` / `ReasoningCarry` were their only callers; loop.go no longer imports internal/floor. `docs/manual/configuration.md` still describes the carry and its ladder combination: item 2 owns that doc and removes it in this run.

**What:**
**Goal:** No retry path sends a reasoning carry: empty-response recovery sends the completion-check nudge, or under `empty-retry-ladder` the ladder line on retries 2 and 3; the cap retry after a capped reasoning-only reply re-sends the identical request once. `internal/floor` holds no reasoning-carry prompt or helper.
**Approach (assumed at the header base):** In `internal/agent/builtins.go` make `(*Agent).recoverEmpty` ladder-or-nudge (drop the `reasoningCarry` branch and `ladderSeparator`). In `internal/agent/loop.go` drop `reasoningCarry`, `isReasoningCarry`, `placeReasoningCarry`, `reasoningCarryTopic` and the carry branch of the cap retry in `respondAndReview`, so `applyRetry` routes every recovery text through `correctRetry`; keep `Request.ReplaceNoteOnTail` (the task list uses it). Drop `(*Agent).carriesReasoning` and its callers. In `internal/floor` drop `ReasoningCarry`, `reasoningCarryHead`, `reasoningCarryRunes`, `lastRunes` (if otherwise unused), `IsEmptyRetryLine` if only `isReasoningCarry` used it, and `prompts/reasoning-carry.txt`; rewrite `internal/floor/doc.go` and every comment naming the carry (grep `-rn -i "reasoning carry\|carriesReasoning\|retry-carries" internal/`, excluding the config/domain/wire sites item 2 owns). Delete the carry tests in `internal/agent/emptyreply_test.go` and `internal/floor/emptyreply_test.go`; reduce `TestEmptyReplyRecoveryLadder` to its non-carry rows. The config key and `Generation.RetryCarriesReasoning` stay until item 2.
**Regression guard.** Item 1 removes every `RetryCarriesReasoning` reference from internal/agent/emptyreply_test.go (the carry tests go with it; the config/domain field itself stays until item 2). Rename `TestToolLoopBreakOnAnAlternatingRepeatUnderAReasoningCarry` (internal/floor/loopbreak_test.go:292) and its `reasoning-carry` row and labels to the task-list note (`ReplaceNoteOnTail`'s remaining caller) and keep its assertion, so the Acceptance grep passes. The prose-rule grep is `-rn -i "reasoning carry\|retry carries\|reasoning-carry\|carriesReasoning\|retry-carries" internal/` and covers internal/domain/request.go:195, internal/floor/loopbreak.go:182 and internal/domain/request_test.go:230 (`carryTopic`); unrelated hits (internal/floor/correction.go:12, internal/agent/compactadvise_test.go:156) stay.
**Files:** internal/agent/builtins.go, internal/agent/loop.go, internal/agent/agent.go, internal/agent/emptyreply_test.go, internal/floor/emptyreply.go, internal/floor/emptyreply_test.go, internal/floor/doc.go, internal/floor/prompts/reasoning-carry.txt, internal/floor/loopbreak.go, internal/floor/loopbreak_test.go, internal/domain/request.go, internal/domain/request_test.go
**Read first:** internal/agent/loop.go — respondAndReview, applyRetry, correctRetry, carryTaskListOnRetry, placeReasoningCarry, isReasoningCarry; internal/agent/builtins.go — recoverEmpty, ladderSeparator, floorGuards; internal/agent/agent.go — carriesReasoning, installGeneration; internal/floor/emptyreply.go — ReasoningCarry, lastRunes, IsEmptyRetryLine, EmptyRetryLine;
internal/agent/emptyreply_test.go — TestCapRetryCarriesTheReasoningOnAUserTail, TestEmptyReplyRecoveryLadder, newCarryAgent; internal/floor/loopbreak_test.go — TestToolLoopBreakOnAnAlternatingRepeatUnderAReasoningCarry; internal/domain/request.go — ReplaceNoteOnTail; internal/floor/doc.go — package map
**Tests:** remaining `TestEmptyReplyRecoveryLadder` rows; a capped reasoning-only reply's retry request equals the first request (existing cap-retry test, carry rows removed); the renamed loop-breaker test in internal/floor/loopbreak_test.go keeps its assertion.
**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -count=1 ./internal/floor/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'EmptyReply|CapRetry|Capped|PlaceReasoning' ./internal/agent/`
- `grep -rn "ReasoningCarry\|reasoning-carry.txt" internal/agent internal/floor` prints nothing.
**Commit:** `refactor(agent): drop the reasoning carry from the cap retry and empty-response recovery`

## 2. Remove the retry-carries-reasoning key — ✅ DONE (2026-12-16)

NOTES (2026-12-16): .capcom/knowledge/glossary/glossary-safety/floor-guard.md and internal/agent/subagent_test.go needed no edit — neither names the key (the subagent test reads the shared shipOffKeys table); both left untouched and off FILES.
NOTES (2026-12-16): the retired key is exempted beside stepBudgetNoticeKey through a new retryCarriesReasoningKey constant; the loader contract is pinned by a new TestParseConfigFileIgnoresTheRetiredRetryCarriesReasoning (true and false, startup and live re-read) plus two walk-table rows.

Depends on item 1.

**What:**
Recast at the regression check (2026-12-16).
**Goal:** `retry-carries-reasoning` is no config key, `Generation` field, `/settings` row or seeded entry; a config file that still sets `retry-carries-reasoning` (true or false) loads silently and the value is ignored (the retired-key exemption in `walkUnknownKeys`), and the manual lists three ship-off keys until item 4 adds the fourth.
**Approach (assumed at the header base):** Remove the key from `internal/config/config.go` (`fileConfig`), `options.go`, `registry.go` (`KeyRegistry` row), `defaults/config.yaml` (and its "Four more switches" count), `internal/domain/config.go`, `internal/domain/reaction.go` (`Generation.RetryCarriesReasoning`, `RetryCarriesReasoningOn`), `internal/agent/construct.go`, `agent.go` (`installGeneration` copy), `subagent.go` (child inheritance), `cmd/apogee/wire_config.go`, `wire_engine.go`, `wire_settings.go` (row, setter, apply). Update every test table that lists the ship-off keys (`shipOffKeys`, `shipOffSettingKeys`, the four-key tuple in `cmd/apogee/wire_config_test.go`, `everyKeyFileConfig`, `TestRegistrySetIsTheInverseOfRead`). Docs: `docs/manual/configuration.md` (key listing, §The ship-off keys), `docs/manual/commands.md` (`/settings` count and list), `.capcom/knowledge/glossary/glossary-safety/floor-guard.md`. Rule for prose: every mention of the key or of "four ship-off keys" (grep `-rn -i "retry-carries\|four ship-off\|four more switches" internal cmd docs .capcom/knowledge`) is removed or recounted; historical text (CHANGELOG, closed issues, archived plans) stays.
**Regression guard.** Writer's decision, following the house rule in internal/config/unknownkeys.go (a retired key the starter template wrote into every home is exempted from the unknown-key walk, never announced or stripped): exempt `retry-carries-reasoning` at the top level beside `stepBudgetNoticeKey` in `walkUnknownKeys`, add an `unknownkeys_test.go` row, add internal/config/unknownkeys.go and internal/config/unknownkeys_test.go to Files, and the Tests line becomes "a config file setting `retry-carries-reasoning: false` or `true` loads silently and the value is ignored". The Acceptance grep excludes the exemption in internal/config/unknownkeys*.go.
**Files:** internal/config/config.go, internal/config/options.go, internal/config/registry.go, internal/config/defaults/config.yaml, internal/config/config_test.go, internal/config/registry_test.go, internal/config/unknownkeys.go, internal/config/unknownkeys_test.go, internal/domain/config.go, internal/domain/reaction.go, internal/domain/reaction_test.go, internal/agent/construct.go, internal/agent/agent.go, internal/agent/subagent.go, internal/agent/setlive_test.go, internal/agent/subagent_test.go, cmd/apogee/wire_config.go, cmd/apogee/wire_engine.go, cmd/apogee/wire_settings.go, cmd/apogee/*_test.go, docs/manual/configuration.md, docs/manual/commands.md, .capcom/knowledge/glossary/glossary-safety/floor-guard.md
**Read first:** internal/config/unknownkeys.go — walkUnknownKeys, stepBudgetNoticeKey, fileConfigType; internal/config/unknownkeys_test.go — step-budget-notice exemption rows; internal/config/registry.go — KeyRegistry (retry-carries-reasoning row); internal/config/registry_test.go — TestRegistryShipOffKeyRowsAreBoolsDefaultingOff, TestRegistrySetIsTheInverseOfRead;
internal/config/config_test.go — TestEveryConfigKeyReachesTheOptions, everyKeyFileConfig, TestApplyConfigShipOffKeys; cmd/apogee/wire_settings.go — generationOf, setRetryCarriesReasoning, applyRetryCarriesReasoning; cmd/apogee/wire_settings_test.go — shipOffSettingKeys;
docs/manual/commands.md — "So do the four [ship-off keys]" sentence (split across a line, the prose grep misses it)
**Tests:** the ship-off key tables, minus the key; a config file setting `retry-carries-reasoning: false` or `true` loads silently and the value is ignored.
**Acceptance:**
- `go build ./... && go vet ./internal/config/ ./internal/domain/ ./internal/agent/ ./cmd/apogee/`
- `GOMEMLIMIT=2GiB go test -count=1 ./internal/config/ ./internal/domain/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'ShipOff|SetLive|Subagent.*Inherit' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'Settings|WireConfig|Boot|WireEngine' ./cmd/apogee/`
- `grep -rn -i "retry-carries\|RetryCarriesReasoning" internal cmd docs/manual .capcom/knowledge | grep -v '^internal/config/unknownkeys'` prints nothing.
**Commit:** `refactor(config): remove the retry-carries-reasoning ship-off key`

## 3. Name the retry text on empty-response recovery's reaction_fired — ✅ DONE (2026-12-16)

NOTES (2026-12-16): the shared adapter is now detailedRetryGuard (sets Outcome.Detail); retryGuard stays as its detail-less form for the other three retry guards, and the builtins.go/builtins_test.go comments say so. RecoverEmpty is unchanged (it still returns only the nudge); recoverEmpty pairs it with floor.EmptyRetryNudge.
NOTES (2026-12-16): docs/manual/reactions.md left untouched — the plan's guard names configuration.md's `empty-retry-ladder` bullet OR reactions.md's "booked all the same" paragraph; the configuration.md bullet was used, beside the headless.md `reaction_fired` row.
NOTES (2026-12-16): the recoverEmpty doc comment now says "later recovery retries" (was "second and third"), since the unhonoured fourth firing also picks a ladder line.

Depends on item 1.

**What:**
**Goal:** Every `reaction_fired` event for `empty-response-recovery` carries in `detail` the id of the text that retry sent: `nudge` (the completion-check nudge), `ladder-write` or `ladder-act` (the two `empty-retry-ladder` lines). Other firings' `detail` is unchanged, and the headless manual describes the field for this guard.
**Approach (assumed at the header base):** `internal/floor` exports the three ids as constants; `EmptyRetryLine` returns the id beside the line. `(*Agent).recoverEmpty` returns the id with its text, and the `guardEmptyResponseRecovery` row in the `floorGuards` table uses a `retryGuard` variant (or its own handler) that sets `Outcome.Detail` to it — `emitFiring` already copies `Outcome.Detail` into `domain.ReactionFiredEvent.Detail`, so no event or encoder change. Update the pinned golden `cmd/apogee/testdata/eventlines/identity-empty-reply.txt` (driven by `TestE2EReactionIdentity`) to the new `detail=` values. Docs: `docs/manual/headless.md` (the `reaction_fired` row) and `docs/manual/reactions.md` name the three ids.
**Regression guard.** Every empty-response-recovery firing carries the id of the text it chose, the unhonoured last one included: the guard fires a fourth time with no retry budget left (`maxPostResponseRetries` = 3, internal/agent/loop.go:28), so the test expects four firings (ladder off: `nudge` ×4; on, nothing written: `nudge`, `ladder-write` ×3) and the golden becomes four `detail=nudge` lines. Set `Detail` by wrapping `retryGuard`'s Outcome so all four retry guards still share one adapter, or update the comments that say they do (internal/agent/builtins.go:66, :210; internal/agent/builtins_test.go:68). Doc homes: the `reaction_fired` row of docs/manual/headless.md (:347), plus the `empty-retry-ladder` bullet of docs/manual/configuration.md (:249) or the "booked all the same" paragraph of docs/manual/reactions.md (:731) — reactions.md has no empty-response recovery section.
**Files:** internal/floor/emptyreply.go, internal/floor/emptyreply_test.go, internal/agent/builtins.go, internal/agent/builtins_test.go, internal/agent/emptyreply_test.go, cmd/apogee/testdata/eventlines/identity-empty-reply.txt, docs/manual/headless.md, docs/manual/reactions.md, docs/manual/configuration.md
**Read first:** internal/agent/builtins.go — floorGuards, retryGuard, recoverEmpty; internal/floor/emptyreply.go — EmptyRetryLine, RecoverEmpty; internal/agent/reactions.go — fireLeg booking, bookFiring, emitFiring; internal/agent/emptyreply_test.go — TestEmptyReplyRecoveryLadder, ladderLines; internal/floor/emptyreply_test.go — TestEmptyRetryLine;
cmd/apogee/e2e_reactionidentity_test.go — TestE2EReactionIdentity, projectReactionFirings; internal/agent/builtins_test.go — retryGuard test; docs/manual/headless.md — reaction_fired row
**Closes:** retry-text-missing-trace
**Tests:** an `internal/agent` stubllm test drives an always-empty reasoning-only model through all four firings (three retries and the unhonoured fourth) with the ladder off (four `nudge`) and on (`nudge`, then `ladder-write` ×3 with `write_file` offered and nothing written; `ladder-act` after a write), asserting each `ReactionFiredEvent.Detail`. The reasoning carry is gone (item 1), so the issue's carry case has no id.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -count=1 -run 'EmptyRetryLine|RecoverEmpty' ./internal/floor/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'EmptyReply' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'TestE2EReactionIdentity' ./cmd/apogee/`
**Commit:** `feat(agent): name the text an empty-response recovery retry sent on reaction_fired`

## 4. Add the first-write-nudge ship-off key and its /settings row — ✅ DONE (2026-12-16)

NOTES (2026-12-16): internal/agent/subagent_test.go needed no edit — TestSubAgent_ChildInheritsTheLiveShipOffKey reads the shared shipOffKeys table, so the new row in setlive_test.go covers child inheritance; left off FILES.
NOTES (2026-12-16): added TestAgentFirstWriteNudgeShipOffAccessorResolvesBypass beside the empty-retry-ladder twin so the new locked accessor firstWriteNudge() has a caller (and a pin) before item 5 reads it.
NOTES (2026-12-16): the manual's and the template's description of the note (every request that offers write_file, gone after the first write) describes item 5's behaviour; in this commit the key is carried end to end but changes no request yet, as the item's Goal says.

Depends on item 2.

**What:**
**Goal:** `first-write-nudge` is a ship-off key like `empty-retry-ladder`: default false, a `/settings` row, `Generation.FirstWriteNudgeOn()` false under Bypass, inherited by sub-agents from the parent's live value, seeded `first-write-nudge: false`, and listed in the manual's ship-off keys (four again). It changes no request yet.
**Approach (assumed at the header base):** Follow `empty-retry-ladder`'s path site for site: `internal/config/config.go` `fileConfig` `*bool`, `options.go`, `registry.go` row (KindBool, Default "false", Editable, Desc saying it is not a Floor guard and describing the note), `defaults/config.yaml`, `internal/domain/config.go`, `internal/domain/reaction.go` (`Generation` field + `FirstWriteNudgeOn`), `internal/agent/construct.go` `generationSeed`, `agent.go` `installGeneration` + a locked accessor `firstWriteNudge()`, `subagent.go` child inheritance, `cmd/apogee/wire_config.go`, `wire_engine.go` `seedGeneration`, `wire_settings.go` (row, setter, apply). Add the key to every ship-off test table item 2 touched. Docs: `docs/manual/configuration.md`, `docs/manual/commands.md`.
**Regression guard.** Every comment or doc that counts the ship-off keys names four again, undoing item 2's recount to three — the template's "Three more switches" in internal/config/defaults/config.yaml included: `grep -rn -i "three ship-off\|three more switches" internal cmd docs/manual .capcom/knowledge` prints nothing after this item.
**Files:** internal/config/config.go, internal/config/options.go, internal/config/registry.go, internal/config/defaults/config.yaml, internal/config/config_test.go, internal/config/registry_test.go, internal/domain/config.go, internal/domain/reaction.go, internal/domain/reaction_test.go, internal/agent/construct.go, internal/agent/agent.go, internal/agent/subagent.go, internal/agent/setlive_test.go, internal/agent/subagent_test.go, cmd/apogee/wire_config.go, cmd/apogee/wire_engine.go, cmd/apogee/wire_settings.go, cmd/apogee/*_test.go, docs/manual/configuration.md, docs/manual/commands.md
**Read first:** internal/config/registry.go — KeyRegistry (empty-retry-ladder row), TestRegistryShipOffKeyRowsAreBoolsDefaultingOff (Desc must contain "Not a Floor guard"); internal/agent/agent.go — installGeneration, emptyRetryLadder; internal/agent/setlive_test.go — shipOffKeys, TestAgentEmptyRetryLadderShipOffAccessorResolvesBypass; internal/agent/construct.go — generationSeed;
internal/agent/subagent.go — newChildAgentOn; cmd/apogee/wire_settings.go — generationOf, setEmptyRetryLadder, applyEmptyRetryLadder, settingsTable; cmd/apogee/wire_engine.go — (*lateEngine).seedGeneration; cmd/apogee/docs_settings_test.go — TestManualDocumentsEverySettingsKey
**Tests:** the ship-off key tables with the new key; `TestGenerationShipOffKeyAccessorsResolveBypass` covers `FirstWriteNudgeOn`.
**Acceptance:**
- `go build ./... && go vet ./internal/config/ ./internal/domain/ ./internal/agent/ ./cmd/apogee/`
- `GOMEMLIMIT=2GiB go test -count=1 ./internal/config/ ./internal/domain/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'ShipOff|SetLive|Subagent.*Inherit' ./internal/agent/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'Settings|WireConfig|Boot|WireEngine' ./cmd/apogee/`
- `grep -rn -i "three ship-off\|three more switches" internal cmd docs/manual .capcom/knowledge` prints nothing.
**Commit:** `feat(config): add the first-write-nudge ship-off key and its /settings row`

## 5. Put the first-write note on the request tail under first-write-nudge — ✅ DONE (2026-12-16)

NOTES (2026-12-16): re-derived from the assumption that the agent can hand its conversation to `floor.HasFileMutatingCall(domain.ConversationView)` — `*domain.Conversation` does not implement `ConversationView` (no LastUser/CallByID/ResultFor), so `HasFileMutatingCall` takes the narrow `interface{ Range(func(int, domain.Message) bool) }` that both a `ConversationView` (EmptyRetryLine) and the Agent's `*domain.Conversation` satisfy; `FirstWriteNote(written bool, menu []domain.ToolDef)` as planned.
NOTES (2026-12-16): internal/agent/construct.go needed no edit — `newAgent` always starts with an empty conversation (latch false is right), and `resumeAgent` seeds through `restoreSnapshot` → `restoreState`, the one seeding site; left off FILES.
NOTES (2026-12-16): the latch is set by `latchFirstWrite` right after each tool-call reply is committed (loop.go, before dispatch), so a fold run before the next request cannot drop the write unseen; the fact is the call being issued, so a write the user denies at approval also ends the note.
NOTES (2026-12-16): on an assistant tail that the task list (under `stable-system-message`) has already turned into a note-only user message, `ReplaceNoteOnTail` puts the first-write note before the Exchange's opening ask instead of after the list — still request-scoped and out of the system message; not exercised by the bench config (stable-system-message off).

Depends on item 4.

**What:**
Recast at the regression check (2026-12-16).
**Goal:** With `first-write-nudge` on (and Bypass off), every request carries the ratified wording as a request-scoped tail note until the Agent's first file-mutating call (a fold that drops it does not bring the note back; `/clear` does) while the tool menu offers `write_file`; the first request after a file-mutating call carries none, and the system message is byte-identical with the key on or off. With the key off every request is unchanged.
**Approach (assumed at the header base):** New prompt `internal/floor/prompts/first-write-nudge.txt` holding the ratified wording verbatim, loaded by `mustPrompt`; a pure `floor.FirstWriteNote(conv, menu) (string, bool)` built on `hasFileMutatingCall` and `offersTool(menu, "write_file")`. In `internal/agent/loop.go` `stampRequestTail`, after the task list and before the wrap-up directive, stamp it with `req.ReplaceNoteOnTail(firstWriteNoteTopic, note, wrapUpNoteTopic)` when `a.firstWriteNudge()` and the note applies, so it reaches a user, tool or assistant tail and the wrap-up directive still ends the tail. It is no Floor guard and no Reaction (glossary "Floor guard": it steers before any failure); update `internal/floor/doc.go` accordingly (item 4 writes the registry Desc).
**Regression guard.** The "nothing written yet" fact is a per-Agent latch, set the first time the conversation holds a file-mutating call and seeded from the conversation when the Agent is constructed or a session is resumed, so a compaction fold that drops the write never brings the note back; `floor.FirstWriteNote` takes that fact (not a conversation scan) plus the menu; `EmptyRetryLine`'s write branch is left as it is (out of scope). Request 0 has a user tail, so it carries the note in the note-only user message `ReplaceNoteOnTail` puts ahead of the opening ask (internal/domain/request.go `insertBeforeOpening`), and request 1 inside the read_file result's tail; the test asserts on the rendered fence `domain.RenderEngineNote(firstWriteNoteTopic, wording)`, as internal/agent/tasklistblock_test.go does. A coordinator that delegates its writing through `sub_agent` keeps the note (Out of scope).
Writer's decision (re-check): `/clear` (the Agent's context clear, `ClearContext` or its equivalent) resets the first-write latch, since the cleared conversation holds no write; and the note is not stamped while `a.turns.wrappingUp()` holds, so a wrapping-up delegate gets only the wrap-up directive — both pinned by a test case in the item's agent test.
The one seeding site on resume is `restoreState` (internal/agent/state.go, shared by `resumeAgent` and `RestoreSession`); it seeds from the restored conversation, so a session compacted before its save re-seeds false (accepted). The agent reads the fact through an exported `floor.HasFileMutatingCall(domain.ConversationView)` (`EmptyRetryLine` keeps using it); it never calls `IsFileMutatingTool` directly — the item yields to internal/floor/toolnames.go's documented one-question use of that face (update doc.go's list of exported faces).
**Files:** internal/floor/prompts/first-write-nudge.txt, internal/floor/emptyreply.go, internal/floor/emptyreply_test.go, internal/floor/doc.go, internal/agent/agent.go, internal/agent/construct.go, internal/agent/state.go, internal/agent/loop.go, internal/agent/firstwrite_test.go, docs/manual/configuration.md
**Read first:** internal/agent/loop.go — stampRequestTail, buildRequest, requestContents, applyRetry; internal/domain/request.go — ReplaceNoteOnTail, dropRequestNote, insertBeforeOpening; internal/agent/state.go — restoreState, restoreSnapshot; internal/agent/agent.go — ClearContext, RestoreSession;
internal/floor/emptyreply.go — EmptyRetryLine, offersTool, hasFileMutatingCall; internal/floor/toolnames.go — IsFileMutatingTool; internal/agent/tasklistblock_test.go — TestStableSystem_TaskListRidesTheTailAndTheSystemTextHolds, taskListTailNote;
internal/context/compact.go — Compact (replaces everything past PrefixEnd, so the fold bite fires)
**Tests:** pure `FirstWriteNote` cases (nothing written + `write_file` offered → note; written → none; `write_file` absent from the menu → none); `HasFileMutatingCall` cases. An `internal/agent` stubllm test: key on, a read then a write; request 0 carries the rendered fence in the note-only user message ahead of the opening ask and request 1 in the read_file result's tail, the request after the write carries none, the system message equals the key-off run's; a write, then a fold, and the next request still carries none; a resumed session that already holds a write carries none; a write, `ClearContext`, and the next request carries the note; a wrapping-up delegate whose menu keeps `write_file` gets the wrap-up directive and no note; key on under Bypass and key off → no note.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -count=1 -run 'FirstWrite|HasFileMutatingCall' ./internal/floor/`
- `GOMEMLIMIT=2GiB go test -count=1 -run 'FirstWrite|StampRequestTail' ./internal/agent/`
**Commit:** `feat(agent): put the first-write note on the request tail under first-write-nudge`

## 6. Fold the superseded issues and file the first-write-nudge bench arm — ✅ DONE (2026-12-16)

NOTES (2026-12-16): the bench arm's id is `first-write-bench-arm`, not `first-write-nudge-bench-arm`: capcom refuses an id over four words ("5 words, at most 4"), so the plan's id cannot exist; the Acceptance line `capcom show first-write-nudge-bench-arm` reads `capcom show first-write-bench-arm` instead (that and `capcom dep list reasoning-only-first-reply` pass).
NOTES (2026-12-16): the bench-arm body asks for the note count from request records (the note rides the request tail under engine-note topic `first write`; no event names it), and adds "runs that still met an empty reply before their first write" against the 2026-12-16 baseline of 22 of 26 per arm.

Depends on items 3 and 5.

**What:**
**Goal:** `first-write-nudge-bench-arm` exists under `agentbench-efficiency-findings` asking apogee-sim for stock, Bypass and `first-write-nudge` arms on one build (workflow-dsl-engine ≥26 scored runs per arm, plus the other four tasks), reporting aborts against stock (bar: at most half), acceptance against Bypass, and how many requests carried the note; `reasoning-only-first-reply` names the chosen approach and depends on it; `empty-recovery-gives-up` and `reasoning-only-retry-replans` carry a log line naming the fold, ready for the closeout to close.
**Approach (assumed at the header base):** `capcom create --id first-write-nudge-bench-arm --parent agentbench-efficiency-findings` (body shaped like the closed `retry-ladder-bench-arm`); `capcom dep add reasoning-only-first-reply first-write-nudge-bench-arm`; `capcom update reasoning-only-first-reply` (approach chosen: `first-write-nudge`; reasoning cap rejected per ADR 0050 and the bench proxy); `capcom log` on both folded issues; `capcom update <id> --plan '2026-12-16 - 00 - first-write-nudge-plan.md'` on the four issues.
**Regression guard.** The `first-write-nudge-bench-arm` issue body also asks apogee-sim to retire its `apogee-retry-carries-reasoning` arm (apogee-sim internal/agentbench/agent_apogee.go), since after item 2 apogee ignores that key. The four issues that get `--plan` are reasoning-only-first-reply, retry-text-missing-trace, empty-recovery-gives-up and reasoning-only-retry-replans; the bench arm gets none (it is apogee-sim work, not /implement-plan's). `reasoning-only-retry-replans` lives at the top level, `.capcom/issues/reasoning-only-retry-replans.md`. At the base `capcom check` already prints warnings while exiting 0.
**Files:** .capcom/issues/agentbench-efficiency-findings/, .capcom/issues/reasoning-only-retry-replans.md
**Read first:** .capcom/issues-closed/agentbench-efficiency-findings/retry-ladder-bench-arm.md — body shape, no plan field; .capcom/issues/agentbench-efficiency-findings/reasoning-only-first-reply.md; .capcom/issues/agentbench-efficiency-findings/empty-recovery-gives-up.md — plan field, dep retry-ladder-bench-arm;
.capcom/issues/reasoning-only-retry-replans.md — dep efficiency-keys-bench-arm; .capcom/issues/agentbench-efficiency-findings/retry-text-missing-trace.md
**Closes:** empty-recovery-gives-up; reasoning-only-retry-replans
**Tests:** none (issue register only).
**Acceptance:**
- `capcom show first-write-nudge-bench-arm` succeeds; `capcom dep list reasoning-only-first-reply` names it.
- `capcom check` exits 0 and adds no warning beyond those at the base.
**Commit:** `chore(capcom): file the first-write-nudge bench arm and fold the superseded issues`
