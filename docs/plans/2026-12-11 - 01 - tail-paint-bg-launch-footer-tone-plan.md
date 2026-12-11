# Tail-first repaint, mid-Turn /bg launch, confined footer tone

**Goal:** A cold repaint while the view follows the transcript's tail draws only the visible tail and finishes the rest off the critical path; `/bg` and the `/workflows` ctrl+r re-run start a background workflow at once while the model works, reading the Agent under a lock; the footer's "confined" word is painted in the scheme's success tone.
**Date:** 2026-12-11
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 9564f4cb7
**Sources:**
- Issues: `capcom show repaint-linear-in-session`, `capcom show bg-launch-waits-idle`, `capcom show footer-confined-success-tone`, `capcom show safe-commands-queued` (companion, not closed here)
- `capcom know show "ADR 0040" --with-children` (paint cache; `adr-0040-amend-1210` relay), ADR 0030 (one measurement authority), ADR 0011 (Model copied by value; names the /bg hold), ADR 0027 D6 (while-running policy), `adr-0028-amend-1102` (rehome is the one mid-Turn cfg write), `adr-0105-amend-1102b` (host copies holder, resolver, appliedGen as one value), ADR 0031 (engine sufficient for every Driver)
- `docs/reviews/tui-perf-audit-2026-11-23-results.md` §What stays open; `docs/plans/archived/2026-12-11 - 00 - repaint-speed-plan.md`
- `layout.md` (footer mode marker; §The scroll bar and the column it hangs in); `docs/design/test-drivers.md`
**Ratified design calls (owner, 2026-12-11, AskUserQuestion):**
- **Partial-paint scroll bar:** the thumb is drawn from an estimated total while the paint is partial, exact once complete.
- **Scrolled-up resize:** lazy paint only while following the tail; a detached view keeps today's full paint and numeric offset.
- **Acceptance of the leftover walks:** the cheap head walks may stay linear; the issue closes on drawing proportional to the visible rows, with numbers logged.
- **ctrl+r re-run:** the `/workflows` ctrl+r re-run starts mid-Turn through the same locked launch as `/bg`.
- **/bg launch lock:** the launch copies what it reads under `bindMu.RLock` in one short critical section; no hand-off to the worker's Step boundary (ADR 0031: the engine path serves every Driver).
- **Footer tone:** "confined" in the `success` role, split off like "unconfined"; "unconfined" stays error-toned, "gated" keeps the mode colour (owner, 2026-12-10, in the issue).
**Standing requirements:**
- skills: coding-standards
- Test runs narrow to one package and a `-run` pattern (AGENTS.md); durations through `internal/testtime`; no clock in shipped paint or launch code (slow-box rule).
- The Model is copied by value: no no-copy type held by value (ADR 0011, `internal/tui/doc.go`).
- A test that needs a model scripts `internal/stubllm`; TUI claims through `internal/tuitest`.
**Out of scope:**
- Lazy paint for a detached (scrolled-up) view; content-anchored resize.
- Making the head walk sub-linear.
- The other while-running commands of `safe-commands-queued`.
- "gated" tone; any other footer word.
**Regression check (2026-12-11, 9564f4cb7):**
- 1: guard folded (the tone-prose rule replaces the closed list).
- 2: guard folded (writer decision: the `Engine.RerunFailed` comment; reviewer guards: latched-target split budget, Turn index through `publishedTurn()`, no-argument helpers kept, idle-comment rule).
- 3: recast (writer decision: a narrow `holdBgLaunch|holdGitAction` predicate, `canLaunchBg` unchanged); reviewer guards folded (`commandRunnable`, held ^r refused with a note, `workflows_test.go`, the end-of-Turn flush).
- 4: guard folded (`docs/manual/workflows.md` ^r bullet).
- 5: guard folded; supersedes the runtime-theme-switch bullet of `adr-0040-consequences` and `adr-0040-amend-1210`'s "holds as written".
- 6: guard folded (writer decision: the separator rule; reviewer guards: `-run` pattern, `renderView`/`relayView` start at `root.first`, speed claim moved to logged numbers).
- 7: recast (writer decision: window plus margin only, owning prompt painted on its own); reviewer guards folded (where the mark lives, preview placement, rooted and stage views).
- 8: recast (writer decision: lands behind a switch `refreshViewport` never sets at its commit).
- 9: guard folded (writer decision: switch set directly in tests; reviewer guards: `seatBlockCursor` dropped, `openPanelOverlay` added, gating rule).
- 10: guard folded (writer decision: switch set directly in tests; reviewer guards: drain armed after `settleFrame`, drain message carries its stash identity).
- 11: new item inserted (writer decision) — turns the switch on; the old item 11 is now item 12 and depends on it.
- Re-check round (2026-12-11, 9564f4cb7):
- 3: guard folded (launch predicate also requires no queued command, yields to ADR 0025 D10 FIFO; idle-only comment restatement by grep, doc.go added; `canLaunchBg` retired or narrowed, `engineholds_test.go` added).
- 7: guard folded (handed prompt in a named field carried through `reserveWidgetCells`/`splicedPaint` and read by every `stickyHeaderSpan` reader; `tailView` leaves the cache's row/segment counts at the last full paint's).
- 8: guard folded (writer decision: a widget-height growth on a partial stash completes the paint before the frame renders; reviewer guard: rebased thumb start, estimate carried across a splice).
- 11: guard folded (fixtures that set the viewport directly complete the paint first; `spinner_test.go` and the two named tests added).

## 1. Paint the footer's "confined" word in the success tone — ✅ DONE (2026-12-11)

**What:**
**Goal:** In Auto with confinement on and a fencing backend, the footer mode marker's " · confined" run renders in `m.th.footerSuccess` under every built-in scheme; " · unconfined" renders in the error tone; " · gated" renders in the mode's colour; the painted text still re-joins to exactly `footerModeText`, so the marker's click and hover cells are unchanged.
**Approach (assumed at the header base):** in `Model.footerRowContent` (internal/tui/model.go), beside the `word == unconfinedWord` split, add a `confinedWord` branch painting `markerStyle.Render(modeMarker(...)) + m.th.footerSuccess.Render(" · "+word)`. Rewrite the split's comment and the `confinementWord` doc comment to state all three tones. Update `layout.md`'s footer-marker paragraph and the footer paragraph of `docs/manual/configuration.md` to name the green "confined".
**Regression guard.** The prose update is a rule, not a list: every comment or doc line that gives the tone of the confinement word is restated. Find them with `grep -rn "mode's own colour\|mode's colour\|error tone" internal/tui cmd/apogee layout.md docs/manual` and update each hit that names "confined" — among them step 5's comment in `cmd/apogee/e2e_livestate_test.go` and the `footerLayout` doc in `internal/tui/footerfit.go`.
**Files:** internal/tui/model.go, internal/tui/model_test.go, internal/tui/mode_test.go, internal/tui/footerfit.go, cmd/apogee/e2e_livestate_test.go, layout.md, docs/manual/configuration.md
**Read first:** internal/tui/model.go — Model.footerRowContent, confinementWord, footerModeText; internal/tui/model_test.go — TestFooterMarkerSaysWhetherAutoIsConfined; internal/tui/mode_test.go — TestFooterModelTakesTheAccentRoleUnderEveryBuiltinScheme; internal/tui/theme.go — footerSuccess; internal/tui/confine_test.go — capableHost; cmd/apogee/e2e_livestate_test.go — assertNoErrorTone
**Closes:** footer-confined-success-tone
**Tests:** extend `TestFooterMarkerSaysWhetherAutoIsConfined` with the success-tone run and an unchanged "gated" case; extend `TestFooterModeMarkerSpanAgreesWithThePaintedCells`; add a per-scheme check modelled on `TestFooterModelTakesTheAccentRoleUnderEveryBuiltinScheme` (loops `scheme.Discover`). The e2e and footerfit.go edits are comments only.
**Acceptance:**
- `go test -race -count=1 -run 'TestFooterMarker|TestFooterModeMarker|TestFooterModelTakes|TestFooter.*Confined' ./internal/tui/`
- `go vet ./internal/tui/ ./cmd/apogee/`
**Commit:** `feat(tui): paint the footer's confined word in the success tone`

## 2. A background launch copies the Agent's state under the bind lock — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the locked copy is `boundState` / `Agent.boundSnapshot()` in rebind.go beside its writer `applyRehome`. `buildLaunch` takes it once and threads `bound.cfg` into `launchRunner` / `newLaunchRunner` / the recipe lookup (`recipeIn(recipeSourceOf(cfg), id)`) and `bound` into `backgroundHostOf`. `backgroundHost()`, `workflowContextLimit()` and `recipeSource()` keep their no-argument forms; each takes its own snapshot. StartRecipe's first recipe lookup, before the build, is a separate locked read of `cfg.Skills` through `recipeSource()`: a host port a rehome never changes, so the lookup is race-free, but strictly speaking a launch takes two locked reads, not one.
NOTES (2026-12-11): `backgroundServer` is unchanged. It is only ever called on the launch-time host, whose Config nothing writes, and a comment now says so. `followUpstream` writes `appliedGen` under `bindMu` on every path: committed inside `applyRehome`'s lock with the Config, and in a short lock of its own on the bare-replace path and the parser-error path. `applyRehome` now takes the generation as a parameter.
NOTES (2026-12-11): consequential edit — internal/agent/sharedupstream.go: made necessary by moving the `appliedGen` write under bindMu (the field comment said only the driving goroutine reads it).
NOTES (2026-12-11): the new -race test `TestBackground_ALaunchRacesTheRehomeCleanly` was confirmed red (21 DATA RACE reports) with the source changes stashed, and green 5/5 with them. Plain `go test ./internal/agent/` (no -race) is green as well.

**What:**
**Goal:** `StartRecipe` with `Background: true` and `RerunFailed` read every Agent field a running Turn can write (`cfg`, `tools`, `textParser`, `stripper`, `effortDialect`, `seating` with its `appliedGen`) from one snapshot taken under `bindMu.RLock`, and the Turn index through `publishedTurn()`, so a launch racing a Server fallback rehome on the worker goroutine is free of data races; the split budget reads the snapshot's cfg through the existing rule — the latched Delegation target's binding applied to cfg when one is latched, else `workingLimit(cfg.Context)` — with no `budget()` and no `a.tokens` read.
**Approach (assumed at the header base):** in internal/agent, add one locked snapshot method used by `startBackground` / `buildLaunch` / `newLaunchRunner` / `backgroundServer` / `backgroundHost` / `recipeSource` / `workflowContextLimit`, threading the copied cfg instead of reading `a.cfg`. Move `followUpstream`'s `seating.appliedGen` write inside `applyRehome`'s `bindMu.Lock`. Read the Turn index through `publishedTurn()`. Replace `budget().ContextLimit` on the launch path with `workingLimit(cfg.Context)` (it never touches `standingRenders` or the token estimator). Never hold `bindMu` across `runner.Open` or a nested accessor that takes it again. Rewrite the `Engine.StartRecipe` "Called ONLY at idle" contract comment (internal/tui/tui.go) to say a background launch may run beside a Turn.
**Regression guard.** Item 2 also rewrites the Engine.RerunFailed "ONLY at idle" contract comment in internal/tui/tui.go beside the StartRecipe one. Beyond those two, every comment that says a background launch or RerunFailed runs only at idle, or reads the Agent unguarded, is restated: `grep -n -i 'idle'` in background.go, launch.go, recipe.go and hostcopy_test.go, plus the `bindMu` doc block in agent.go. `backgroundHost()` and `workflowContextLimit()` stay callable with no argument (each takes its own snapshot and calls a cfg-taking inner form), so their callers in fallback_test.go, sharedupstream_test.go, syncexec_test.go and workflowcall_test.go compile unchanged, and `TestWorkflowContextLimit`'s routed case stays green.
**Files:** internal/agent/background.go, internal/agent/launch.go, internal/agent/rebind.go, internal/agent/recipe.go, internal/agent/workflowcall.go, internal/agent/agent.go, internal/agent/background_test.go, internal/agent/hostcopy_test.go, internal/tui/tui.go
**Read first:** internal/agent/background.go — startBackground, backgroundHost, RerunFailed; internal/agent/launch.go — buildLaunch; internal/agent/rebind.go — applyRehome; internal/agent/workflowcall.go — workflowContextLimit; internal/agent/construct.go — publishedTurn; internal/agent/fallback_test.go — TestFallbackSwitchAccessorReadsRaceTheRehomeCleanly
**Tests:** a -race test in internal/agent that loops `StartRecipe{Background: true}` on one goroutine while `stepOnce` drives a fallback rehome (pattern: `TestFallbackSwitchAccessorReadsRaceTheRehomeCleanly`, `newSeatRig`; helpers `recipeConfig`, `newBackgroundParent`); keep `TestBackgroundHostCoversEveryAgentField` and `TestWorkflowContextLimit` green.
**Acceptance:**
- `go test -race -count=1 -run 'TestBackground|TestFallback|TestBackgroundHostCoversEveryAgentField|TestWorkflowContextLimit' ./internal/agent/`
- `go vet ./internal/agent/ ./internal/tui/`
**Commit:** `fix(agent): copy what a background launch reads under the bind lock`

## 3. /bg and the ctrl+r re-run start at once while the model works — ✅ DONE (2026-12-11)

NOTES (2026-12-11): `canLaunchBg` was narrowed, not retired: it now reads `!holding(holdsBlockingBgLaunch) && !hasQueuedCommands`, with the new group `holdsBlockingBgLaunch = holdBgLaunch | holdGitAction`. `engineHolds.commandRunnable` answers a `/bg` line with `canLaunchBg` before the general rule, so the `whileRunning` flag `/bg` now carries only removes the menu tag and never lets a second launch take the hold twice. `TestEngineHolds_Questions` gains `launchesBg: true` on the worker-running, awaiting-approval and worker+actuation rows and `false` on the command-queued row, and every row now also checks that `commandRunnable(/bg)` agrees with `canLaunchBg`.
NOTES (2026-12-11): added a `bgVerb = "bg"` constant (commandrun.go), used by the command table row, the `/bg` branch in `commandRunnable` and the `actuationBlocked(bgVerb)` call in workflowsVerb, replacing the `"bg"` literal there. New wording of `workflowRerunNotIdle`: "a re-run waits for the /bg launch, git action or queued command ahead of it — press ^r again once it lands".
NOTES (2026-12-11): `TestBgLaunchKeepsARebindStashedPastAnExchangeEnd` now starts its stub worker before typing `/bg`, which is the order a real mid-Turn launch has, instead of forcing a worker under a launch already in flight. Its comment is restated to match. `interject_test.go` is listed in the plan but needed no change: `TestCommandWhileRunningIsQueued` stays green as written.
NOTES (2026-12-11): consequential edit — internal/tui/interject.go: made necessary by marking /bg runnable mid-Turn (the stageInterjection and stageCommand docs said only reporting lines run on the spot).
NOTES (2026-12-11): pre-existing, not changed: the launch predicate does not test `holdQuitting`, so a `/bg` typed during a quit that waits for the worker to end now launches instead of queueing (and the queue is dropped at exit anyway). A `/bg` at idle under a deferred quit already launched before this item.

**What:** Recast at the regression check (2026-12-11). Depends on item 2.
**Goal:** `/bg` typed while a Turn runs calls `StartRecipe` at once with no `queued command:` row and no "runs at idle" tag in the menu; the `/workflows` ctrl+r re-run calls `RerunFailed` at once mid-Turn instead of noting `workflowRerunNotIdle`; while a `/bg` launch or a git action already holds (`holdBgLaunch|holdGitAction`) or a command is queued, a second `/bg` is still queued exactly as today, and a ctrl+r re-run is refused with a note (a key chord has no queue).
**Approach (assumed at the header base):** in internal/tui, mark `/bg`'s `commandSpec` `whileRunning` and gate `/bg` and the ctrl+r re-run on a launch predicate that tests only `holdBgLaunch|holdGitAction` and `hasQueuedCommands` (engineholds.go), so the hold bit is never set twice; `canLaunchBg` is retired or becomes that predicate (see the guard). Keep `workflowRerunNotIdle`, reworded so it no longer says "only while the agent is idle". Restate the `holdBgLaunch` comment, the `runBg` doc, the `workflowsVerb` doc and the hold rules in model.go so they describe a launch beside a running Turn (the worker keeps rebind, wake and queueing; `foldBgStarted` defers to it via `canRunDeferred`).
**Regression guard.** canLaunchBg includes holdWorker, so /bg and the ctrl+r re-run are gated on a predicate that tests only holdBgLaunch|holdGitAction plus no queued command (a new narrow predicate, or canLaunchBg narrowed to it — see below), and the item's What must not claim canLaunchBg already gates runBg unchanged. `runBg` has no gate of its own today (a second `/bg` queues only through `commandRunnable`), so `commandRunnable` answers `/bg` with that predicate rather than with `safeWhileRunning`, and a held-launch `/bg` still reaches `queueCommand`. A launch still in flight when the Turn ends now turns the completion flush away with `bgLaunchHoldNote`; the staged rows flush once `bgStartedMsg` folds (`flushAfterFold`).
The launch predicate also requires that no command is queued (`engineHolds.hasQueuedCommands`), so a `/bg` typed behind a queued `/clear` queues FIFO behind it and a ctrl+r with commands queued is refused with the reworded note — the item yields to ADR 0025 D10 (amended 2026-09-14: commands typed mid-run drain FIFO). Every comment in internal/tui saying `/bg` or ctrl+r is idle-only, waits for a worker, or that only reporting lines run mid-run is restated, found by `grep -n -i 'reporting\|idle-only\|second /bg\|only at idle\|overlap is forced' internal/tui/*.go` (command.go's `whileRunning` doc, engineholds.go's `holdsTakingAgent` and `commandRunnable` docs, commandrun.go's `commandRunnable` doc, doc.go, autocomplete.go's `commandSuggestions` doc among them). `canLaunchBg`'s only production caller is workflows.go's ctrl+r, so once ctrl+r moves to the narrow predicate do one of two things, not both: retire `canLaunchBg` (drop `TestEngineHolds_Questions`' `launchesBg` column and its name from doc.go's question list), or make it the narrow predicate and update that test's "worker running" and "awaiting approval" rows.
**Files:** internal/tui/command.go, internal/tui/commandrun.go, internal/tui/engineholds.go, internal/tui/workflows.go, internal/tui/model.go, internal/tui/autocomplete.go, internal/tui/doc.go, internal/tui/command_test.go, internal/tui/interject_test.go, internal/tui/workflows_test.go, internal/tui/engineholds_test.go
**Read first:** internal/tui/engineholds.go — commandRunnable, canLaunchBg; internal/tui/commandrun.go — runBg, runDeferredCommands; internal/tui/interject.go — flushAfterFold; internal/tui/workflows.go — workflowRerunNotIdle; internal/tui/command.go — safeWhileRunning; internal/tui/workflows_test.go — TestWorkflowsViewCtrlRRerunsTheFailedItems
**Tests:** busy + `/bg` → `StartRecipe` called, no deferred row, no idle tag; busy + `/bg` during a held launch → queued; busy + ctrl+r → `RerunFailed` called and the latch set (rewrite the busy half of `TestWorkflowsViewCtrlRRerunsTheFailedItems`); ctrl+r under `holdBgLaunch` or `holdGitAction` → refused with the reworded `workflowRerunNotIdle`; busy + `/bg` with `StartRecipe` held, worker completes → the staged row flushes once `bgStartedMsg` folds (name it `TestBg…` so the Acceptance pattern runs it); busy + `/clear` queued, then `/bg` → `/bg` queued behind it and run after `/clear` at idle (a `TestBg…` case); ctrl+r with a command queued → refused with the reworded note; `TestEngineHolds_Questions` updated to the `canLaunchBg` choice; keep `TestBgStartsARecipeInTheBackground`, `TestBgLaunchQueuesIdleOnlyCommandsUntilItLands`, `TestSendDuringBgLaunch`, `TestCommandWhileRunningIsQueued` green.
**Acceptance:**
- `go test -race -count=1 -run 'TestBg|TestSendDuringBgLaunch|TestCommandWhileRunning|TestReleaseEngine|TestWorkflows|TestEngineHolds' ./internal/tui/`
**Commit:** `feat(tui): start /bg and the workflow re-run at once while the model works`

## 4. Document the mid-Turn background launch — ✅ DONE (2026-12-11)

NOTES (2026-12-11): commands.md also gains a `/bg` sentence in the "Some commands answer at once, even mid-run" bullet near the top of the Slash commands section, and the `/workflows` row's `^r` clause is restated with the reworded `workflowRerunNotIdle` note; the `/bg` table row keeps its place in the table (only its last column changes, from ⧖ to a ✅ cell naming what it still queues behind). No CHANGELOG entry: item 3's entry already announces the behaviour.

**What:** Depends on item 3.
**Goal:** `docs/manual/commands.md` lists `/bg` as runnable while the model works and describes the launch hold beside a running Turn and the ctrl+r re-run; `docs/manual/workflows.md`'s `/workflows` detail ^r bullet says the re-run starts mid-Turn; ADR 0011 and ADR 0027 each carry a dated amendment Note recording that a background launch no longer waits for idle, named on the record's Status line and in its reading-order list.
**Approach (assumed at the header base):** edit the while-running table row and the two `/bg` / launch-hold passages in commands.md; `capcom know add --id adr-0011-amend-1211 --parent adr-0011` and `--id adr-0027-amend-1211 --parent adr-0027`, then name each on its record. The ADR 0027 amendment covers `/bg` only and leaves the rest of `safe-commands-queued` open.
**Regression guard.** `docs/manual/workflows.md` (the `/workflows` detail's ^r bullet, today "in the background and only while the agent is idle") is restated with commands.md, so no manual page still says the re-run waits for idle.
**Files:** docs/manual/commands.md, docs/manual/workflows.md, .capcom/knowledge/decisions/adr-0011.md, .capcom/knowledge/decisions/adr-0027.md, .capcom/knowledge/decisions/adr-0011/adr-0011-amend-1211.md, .capcom/knowledge/decisions/adr-0027/adr-0027-amend-1211.md
**Read first:** docs/manual/commands.md — the "While the model works" table's /bg row, the queued-messages passage naming a /bg launch; docs/manual/workflows.md — the /workflows detail keys (^r); .capcom/knowledge/decisions/adr-0011.md — Status line, reading-order sentence; .capcom/knowledge/decisions/adr-0011/adr-0011-decision.md — the engine-holds paragraph naming the /bg hold; .capcom/knowledge/decisions/adr-0027.md — Status line
**Closes:** bg-launch-waits-idle
**Tests:** docs only; the public-doc drift tests stay green.
**Acceptance:**
- `capcom check`
- `capcom know show "ADR 0011" | grep -q 1211 && capcom know show "ADR 0027" | grep -q 1211`
- `go test -count=1 -run 'Drift|Doc' ./cmd/apogee/`
**Commit:** `docs: record that a background launch starts beside a running Turn`

## 5. Amend ADR 0040 for the tail-first partial paint — ✅ DONE (2026-12-11)

**What:**
**Goal:** ADR 0040 carries `adr-0040-amend-1211`, named on its Status line and in its reading-order list, stating: while the view follows the tail, a full walk (layout-input change, cut, scheme apply) lays only the tail window and marks the paint partial; a transcript whose tail covers every block lays a full paint; a drain finishes the paint in fixed-size chunks of blocks with no clock; every gesture that addresses rows finishes the paint first; a nil cache always paints in full (the test oracle is unchanged); a partial paint's rows are identical to the same rows of a full paint; the scroll bar is an estimate until the paint is complete; a detached view keeps the full walk; ADR 0011's fresh-slice rule holds.
**Approach (assumed at the header base):** `capcom know add --id adr-0040-amend-1211 --parent adr-0040`; it amends `adr-0040-amend-1210`'s "a layout-input change keeps the full walk".
**Regression guard.** `adr-0040-amend-1211` and ADR 0040's Status line also name the runtime-theme-switch bullet of `adr-0040-consequences` ("a relayout plus a full repaint") as amended, superseding it and `adr-0040-amend-1210`'s statement that the bullet "holds as written": a scheme apply still clears the cache and relays out, but its repaint may be partial and then drained. The cache clear stays the apply's own step.
**Files:** .capcom/knowledge/decisions/adr-0040.md, .capcom/knowledge/decisions/adr-0040/adr-0040-amend-1211.md
**Read first:** .capcom/knowledge/decisions/adr-0040.md — Status line, reading-order list; .capcom/knowledge/decisions/adr-0040/adr-0040-amend-1210.md — "A layout-input change keeps the full walk"; .capcom/knowledge/decisions/adr-0040/adr-0040-consequences.md — runtime theme switch bullet
**Tests:** none (decision record).
**Acceptance:**
- `capcom check`
- `capcom know show "ADR 0040" | grep -q 'adr-0040-amend-1211'`
**Commit:** `docs(adr): amend ADR 0040 with the tail-first partial paint`

## 6. Let the paint walk start at a given block head — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the head enumeration was not factored out into its own function. `paintView` takes a `from` head instead: it clamps it to `[root.first, root.last]`, and `renderView`/`relayView` pass `fromFirstHead` (0), so no caller computes the root. A walk from a later head skips the rooted header/prompt and any preview laid at or before that head. It lays no separator before block k, and the index starts at row 0. The stood-in depth on a half row opening block k, and block k's `joinFrom`, are the walk's opening values. A stage view ignores `from`. Item 7 can factor the enumeration if it needs one.
NOTES (2026-12-11): a suffix walk still calls `t.paints.laid`, so it records its own smaller row/segment counts. The plan leaves keeping the last full paint's counts to item 7 (`tailView`).
NOTES (2026-12-11): `paintcache.go` needed no change. The new test `TestPaintWalkFromAHeadLaysTheFullWalksSuffix` (+ `suffixFixture`, `sameSuffix`) compares against a warm full walk, because a cold walk leaves the widget widths (`cells`) at -1.
NOTES (2026-12-11): benchmark numbers for the commit body. `go test -run '^$' -bench BenchmarkPerfAuditBlocks -benchtime 3x ./internal/tui/`, Pi 5, ns/op. BASE is HEAD 8a0a362ad before this change; `render.go`/`paintcache.go` are unchanged since header base 9564f4cb7. view N=48/300/900: 1407709/1421962/1453999 at BASE, 1367503/1494088/1424355 after. repaint N=48/300/900: 1627405/2781548/4493137 at BASE, 1580038/2496588/4515327 after. resize N=48/300/900: 5913914/24717466/70307647 at BASE, 12224731/24972489/70982284 after. Allocs/op are unchanged within ±10. The resize N=48 gap is noise from a 3x run.

**What:** Depends on item 5.
**Goal:** `paintView` can lay the transcript from any block head, and a walk from the first head produces byte-identical output to the walk at the header base (lines, targets, pads, padSeps, user blocks, header, paint index); the all-hit repaint benchmark's numbers at BASE and at this commit are logged in the commit message.
**Approach (assumed at the header base):** in internal/tui/render.go, factor the head enumeration (`resolveBlock` / `blockKeyOver` loop) so `paintView` takes a starting head and rebases the `paintedSegment` index to it; `renderView` and `relayView` start at the root's first head — `paintView` clamps the start to `root.first` (or reads a sentinel as `root.first`), so no caller computes the root. No behaviour change.
**Regression guard.** A walk started at head k lays no separator before block k, and its output equals the full walk's suffix from block k's first row (the separator before block k excluded); item 7 states the same rule. `paintView`'s callers are `renderView` and `relayView`, not `refreshViewport`; a rooted paint's first head is `root.first`, which only `paintView` computes (`t.paintRoot()`). The `renderView` callers in render_test.go, toolblock_test.go and subagentblock_test.go run at the plan's closeout `make check`.
**Files:** internal/tui/render.go, internal/tui/paintcache.go, internal/tui/paintcache_test.go
**Read first:** internal/tui/render.go — transcript.paintView, renderView, relayView, resolveBlock; internal/tui/paintcache_test.go — sameAsFullRepaint, TestAllHitRepaintAllocatesLittlePerBlock; internal/tui/perfaudit_bench_test.go — BenchmarkPerfAuditBlocks; internal/tui/userblock.go — addPad
**Tests:** all of paintcache_test.go (`sameAsFullRepaint`, `coldRender`, `TestFoldToggleLaysOnlyTheToggledBlock`, `TestBlockShapeIsAskedOncePerWalkedBlock`, `TestStreamSpliceMatchesAFullRepaint`, `TestAllHitRepaintAllocatesLittlePerBlock`, `TestBlinkLaysOnlyTheLiveBlocks`, `TestWidgetCells*`, `TestStoredPaints*`, `TestLiveStar*`); a new case: a walk from head k equals the full walk's suffix from block k's first row, the separator before block k excluded.
**Acceptance:**
- `go test -race -count=1 -run 'TestPaint|TestFold|TestBlockShape|TestStreamSplice|TestAllHit|TestBlink|TestWidgetCells|TestStoredPaints|TestLiveStar' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPerfAuditBlocks' -benchtime 3x ./internal/tui/` at BASE and at this commit, both logged in the commit message
**Commit:** `refactor(tui): let the paint walk start at a given block head`

## 7. Lay only the transcript's tail window — ✅ DONE (2026-12-11)

NOTES (2026-12-11): consequential edit — internal/tui/mouse.go: made necessary by the handed prompt's rows being content lines numbered past the end of `m.lines` (`Model.handedRow`, `Model.contentLines`). The guard names `pointTranscriptRow` and `blockTargetAt` as readers, but `**Files:**` leaves out mouse.go. `pointTranscriptRow` now bounds by `contentLines()`, and `blockTargetAt` answers a handed row from `stickyPrompt.targets`.
NOTES (2026-12-11): refreshViewport's stash half moved into a new `Model.stashPaint(rendered)` with no behaviour change. The partial-paint Model tests need it to stash a `tailView` paint until item 8 wires `tailView` into the repaint. `stashPaint` also stashes `paintPartial` and `stickyPrompt`, and `splicedPaint` carries both.
NOTES (2026-12-11): a rooted view and a stage view both take the full paint, the guard's "or takes the full paint" branch (`root.rooted()` covers the stage). A nil cache, and a tail that reaches the first block, also take the full paint.
NOTES (2026-12-11): the preview rule is implemented in `tailStart`, not in `paintView`. When j < previewAt <= k, the tail takes in block j as well, so the preview is laid in its place between j and k, exactly once. Item 6's `paintView` rule (a preview at or above the start is dropped) is unchanged. `TestTailViewLaysAPreviewAboveItsFirstBlockOnce` fails if this step is disabled.
NOTES (2026-12-11): the handed prompt is always the last prompt above the tail. `stickyHeaderSpan` uses it only when no prompt of the tail starts at or above the top row, and then the tail's first prompt can still push it out. Press and drag handlers can now anchor on a handed row. Every consumer is bounds-checked, and item 9 finishes the paint before such gestures.
NOTES (2026-12-11): `tailStart` counts block rows only, not separators or the preview, so the tail covers at least window + `tailMarginRows` (48). A tail block of an uncacheable kind is drawn twice: once to count its rows, once when laid. On a tail walk `paintView` still allocates its row slices at the full paint's `rowCap` (capacity only, nothing drawn). Worth knowing for item 12's numbers.
NOTES (2026-12-11): the stage case in `TestTailViewFallsBackToTheFullPaint` uses the short recipe fixture, so the short-transcript rule alone would also keep it whole. The no-cache and rooted cases are checked to be longer than window + margin.

**What:** Recast at the regression check (2026-12-11). Depends on item 6.
**Goal:** a `transcript.tailView` (internal/tui/render.go) draws blocks from the end until their rows cover the window height plus a margin, then lays only those blocks; the user prompt owning the top visible row is painted on its own into the cache and handed to the sticky-header path; its result equals the full paint's suffix from the first tail block's first row, the separator before it excluded (lines, targets, pads, padSeps, rebased index); a nil cache, or a tail that reaches the first block, yields a full paint not marked partial.
**Approach (assumed at the header base):** reuse item 6's walk from a head; the margin is a named constant in rows; preview and open-span seams take the same `railJoin` path as a full walk.
**Regression guard.** The tail covers the window height plus the margin only; the user prompt owning the top visible row (for the sticky header) is painted on its own into the cache and handed to the sticky-header path, never by laying the blocks between it and the tail, so a one-prompt long Turn still lays only the window plus margin; the sticky header renders identically to a full paint, with a test for a one-prompt long Turn asserting the laid blocks stay within window plus margin. A walk started at head k lays no separator before block k, and its output equals the full walk's suffix from block k's first row (the separator before block k excluded).
The partial mark is a `renderedTranscript` field carried through `reserveWidgetCells` and `splicedPaint` (model.go), which both rebuild the struct field by field. The preview is painted before head k only when previous head j < previewAt <= k, and skipped when previewAt <= j. A rooted paint keeps its header band and rooted prompt above the tail (header and index rebased) or takes the full paint; a stage view always takes the full paint.
The handed prompt lives in a named `renderedTranscript` field (`stickyPrompt`: its lines, targets and pads), carried through `reserveWidgetCells` and `splicedPaint` like the partial mark; every `stickyHeaderSpan` reader that addresses header rows as `m.lines` indices reads it on a partial paint — `applyStickyHeader`, `drawnLineAt`/`contentLineAt` and through them `pointTranscriptRow` and `blockTargetAt` (find them with `grep -n 'stickyHeaderSpan()\|drawnLineAt(\|contentLineAt(' internal/tui/*.go`). `tailView` leaves the cache's `laidRows`/`segments` at the last full paint's counts (it may still count the walk), so the paint that completes it is allocated once at full size.
**Files:** internal/tui/render.go, internal/tui/paintcache.go, internal/tui/model.go, internal/tui/paintpartial_test.go, internal/tui/doc.go
**Read first:** internal/tui/render.go — transcript.paintView, renderedTranscript.reserveWidgetCells; internal/tui/model.go — Model.stickyHeaderSpan, drawnLineAt, Model.splicedPaint; internal/tui/mouse.go — pointTranscriptRow; internal/tui/paintcache.go — paintCache.laid; internal/tui/paintcache_test.go — sameAsFullRepaint
**Tests:** new internal/tui/paintpartial_test.go: tail equals the full-paint suffix from its first block's first row; nil cache → full; short transcript → full, not partial; one-prompt long Turn → laid blocks within window plus margin and the sticky header identical to a full paint; a row the widget-width break splits keeps the partial mark; preview tail (including previewAt at or above the previous head: no duplicate) and open span seams correct; a rooted run view keeps its header band or paints in full; a stage view paints in full; a hover on a sticky row of a partial paint gives the full paint's pointer shape and target; a splice after a partial paint keeps the handed prompt; after `tailView` the cache's `rowCap`/`indexCap` still answer the last full paint's counts. doc.go names the new test file only if `TestDocMapNamesEveryFile` requires test files.
**Acceptance:**
- `go test -race -count=1 -run 'TestTail|TestPartial|TestDocMapNamesEveryFile|TestPaint' ./internal/tui/`
**Commit:** `feat(tui): lay only the transcript's tail window`

## 8. Use the tail paint for a cold repaint that follows the tail — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the estimate is stored as rows above the tail, not as a total. `renderedTranscript.unlaidRows` is set in `tailView` as blocks above the tail × (laid rows ÷ laid blocks), carried through `reserveWidgetCells` and `splicedPaint`, and stashed as `Model.paintUnlaidRows`. `renderScrollbar` uses total = len(m.lines) + paintUnlaidRows and start = YOffset + paintUnlaidRows, which is the plan's `YOffset + estimate − len(m.lines)`. A splice therefore keeps the estimated rows above the tail unchanged.
NOTES (2026-12-11): the switch is `Model.canTailPaint`, and the gate is `Model.tailPaintApplies`. The gate checks: switch set, cache non-nil, `!detached`, `transcript.root.isTop()`, `!transcript.stage.isStage()`, `!cursor.active`, `!transcriptSel.active`. `refreshViewport` uses it only after the splice and `relayBase` have both refused. Nothing in the shipped code sets the switch. The tests set it directly.
NOTES (2026-12-11): the "widget grew past the partial stash" rule is `m.paintPartial && m.viewport.Height() > len(m.lines)` in `layout`'s paint-stands branch, and it calls `completePaint`. A growth that stays within the laid rows keeps the partial paint, because every visible row is still laid.
NOTES (2026-12-11): no docs updated. The switch is off at this commit, so there is no user-visible change. layout.md's scroll-bar section and the measurements are item 12's.

**What:** Recast at the regression check (2026-12-11). Depends on item 7.
**Goal:** when the Model's tail-paint switch is set and `refreshViewport` would take the full walk with a non-nil cache, the view following the tail (`!m.detached`), no run or stage view, the navigation cursor off and no selection active, it lays `tailView` and records the stash as partial; `relayBase` refuses a partial stash; `splicedPaint` still works on one; the visible part of `View` equals a nil-cache model's; the scroll-bar thumb is drawn from an estimated total (painted rows plus unpainted blocks × the painted rows-per-block average) while partial; a `completePaint` method lays the full paint, reusing the cached tail.
**Approach (assumed at the header base):** add the switch, a partial flag and its estimate beside `paintIndex` in the Model stash (internal/tui/model.go); `renderScrollbar` reads the estimate when partial; `completePaint` calls the full `renderView`.
**Regression guard.** Item 8 lands the partial path behind a Model switch that refreshViewport never sets at item 8's commit (its tests set the switch directly), so no gesture can meet a partial stash before the gates exist; the "visible frame equals nil-cache frame" test excludes the scroll-bar column (the thumb is an estimate by design); TestViewFrameGolden is unaffected at this commit because the switch is off.
When the transcript widget's height grows past the rows a partial stash covers with no frame-key change (a pane closes, the prompt box shrinks), the wiring completes the paint (completePaint) before that frame renders, so no blank or short window is ever shown; a test grows the widget height on a partial stash and asserts the visible frame equals a fully painted model's (scroll-bar column excluded).
While partial, `renderScrollbar` passes `scrollbarThumb` a rebased start (`YOffset + estimate − len(m.lines)`) with the estimated total, so a view following the tail draws its thumb flush with the track's bottom; the estimate is carried across a splice (`splicedPaint`), as item 7 carries the partial mark.
**Files:** internal/tui/model.go, internal/tui/render.go, internal/tui/paintcache_test.go, internal/tui/model_test.go
**Read first:** internal/tui/model.go — refreshViewport, splicedPaint, renderScrollbar, layout (the paint-stands branch); internal/tui/boxdraw.go — scrollbarThumb; internal/tui/paintcache.go — frameKey; internal/tui/paintcache_test.go — sameAsFullRepaint; internal/tui/view_golden_test.go — goldenTranscript
**Tests:** with the switch set directly: resize on a long cached transcript → partial, visible frame equals nil-cache frame outside the scroll-bar column; splice on a partial stash; `completePaint` converges to `sameAsFullRepaint`; scroll bar estimate within the track, and a following partial view's thumb flush with the track's bottom; a splice on a partial stash keeps the estimate; the widget height grown on a partial stash with no frame-key change → visible frame equals a fully painted model's (scroll-bar column excluded). With the switch off: `TestViewFrameGolden` unchanged.
**Acceptance:**
- `go test -race -count=1 -run 'TestPaint|TestRelay|TestSplice|TestPartial|TestViewFrameGolden|TestScrollbar' ./internal/tui/`
**Commit:** `feat(tui): lay a partial tail paint behind a switch`

## 9. Finish a partial paint before any gesture that addresses rows

**What:** Depends on item 8.
**Goal:** every gesture that reads absolute rows or scrolls away from the tail — scroll up, wheel, Home, page up, drag-scroll, a mouse press in the transcript, entering navigation mode, `revealEntry`, `openPanelOverlay`, selection — first completes a partial paint, then behaves exactly as on a fully painted model (same frame, same offset, same target).
**Approach (assumed at the header base):** call `completePaint` at the head of `scrollViewport` (model.go), the transcript press/drag handlers (mouse.go), navigation entry (navmode.go), `revealEntry` and `openPanelOverlay` (sidepanel.go); gate any other site by the rule in the guard below.
**Regression guard.** Item 9 adds the gesture gates and tests them with the switch set directly; the switch stays off in refreshViewport. `seatBlockCursor` is not gated: it runs only inside refreshViewport's restash and returns the cursor by value, and the entry gates already keep an active cursor off a partial paint. `openPanelOverlay` is gated: it keeps a row of `cursorStops(m.lineTargets, …)` as ←'s return place. Rule: gate every Update-path site that activates `m.cursor` or keeps an absolute row of the stash; never gate the View-time readers (`transcriptBody`, `applyStickyHeader`, `contentLineAt`, `blockTargetAt` from the hover pointer shape).
**Files:** internal/tui/model.go, internal/tui/mouse.go, internal/tui/navmode.go, internal/tui/sidepanel.go, internal/tui/paintcache_test.go
**Read first:** internal/tui/model.go — scrollViewport, settleUserScroll; internal/tui/sidepanel.go — revealEntry, openPanelOverlay; internal/tui/navmode.go — Model.navigation; internal/tui/blockcursor.go — seatBlockCursor; internal/tui/mouse.go — pointTranscriptRow, blockTargetAt
**Tests:** with the switch set directly, one test per gesture (`openPanelOverlay` and its ← return included): partial model + gesture yields the frame and offset of a fully painted model + the same gesture; a hover over a partial paint does not complete it; detached goldens unchanged.
**Acceptance:**
- `go test -race -count=1 -run 'TestPartial|TestNav|TestReveal|TestBlockCursor|TestMouse|TestViewFrameGolden' ./internal/tui/`
**Commit:** `fix(tui): finish a partial paint before a gesture reads its rows`

## 10. Drain the rest of a partial paint in chunks of blocks

**What:** Depends on item 8.
**Goal:** after a partial paint, a message-driven drain paints the unpainted blocks into the cache a fixed number of blocks per message (a named constant, no clock), restarts on a new generation when a resize or cut lands mid-drain, and ends in a full repaint that hits the cache for every block; the stash then equals `sameAsFullRepaint`.
**Approach (assumed at the header base):** new internal/tui/paintdrain.go owns the drain message and step; arm it from the deferred tail of `Model.Update` (model.go) next to the other layout arms; register the message in messages.go; name the file in doc.go.
**Regression guard.** Item 10 tests the drain with the switch set directly; the switch stays off in refreshViewport. The drain is armed last in Update's deferred tail, after `settleFrame` (`next, cmd = drainAfterFold(next, cmd)`), reading the stash's partial flag, since `settleFrame` runs after every `*AfterFold` hook and returns no Cmd. The drain message carries the identity of the partial stash it serves (painted frame key + `paintedOrigin`) and is dropped once the stash is no longer that partial paint.
**Files:** internal/tui/paintdrain.go, internal/tui/messages.go, internal/tui/model.go, internal/tui/doc.go, internal/tui/paintdrain_test.go, cmd/apogee/e2e_repaint_test.go
**Read first:** internal/tui/model.go — Model.Update (deferred tail), settleFrame, refreshViewport; internal/tui/settled_test.go — TestArmsLeaveLayoutToTail; cmd/apogee/e2e_stream_splice_test.go — TestE2EStreamIntoALongSessionMatchesAColdRender, steadyTranscriptRows; internal/tui/paintcache_test.go — TestPaintCacheRelayTakesTheFullWalkAfterACut
**Tests:** with the switch set directly: stash converges to `sameAsFullRepaint`; resize mid-drain restarts; an idle `WindowSizeMsg` whose settle lays the partial paint arms the drain; a drain message arriving after a gesture or a detached full walk completed the stash is dropped (no extra full repaint); cache misses per message ≤ the chunk size; `TestArmsLeaveLayoutToTail` and `TestDocMapNamesEveryFile` green; an e2e in `cmd/apogee` in the style of `TestE2EStreamIntoALongSessionMatchesAColdRender` (resize a long session, frame matches a cold render once settled).
**Acceptance:**
- `go test -race -count=1 -run 'TestDrain|TestArmsLeaveLayoutToTail|TestDocMapNamesEveryFile|TestPartial' ./internal/tui/`
- `go test -race -count=1 -run 'TestE2E.*Resize|TestE2EStreamIntoALongSession' ./cmd/apogee/`
**Commit:** `perf(tui): drain the rest of a partial paint in chunks of blocks`

## 11. Turn on the tail paint for a cold repaint that follows the tail

**What:** Depends on items 9 and 10.
**Goal:** `refreshViewport` sets the tail-paint switch, so a cold repaint that follows the tail with a non-nil cache lays `tailView` under item 8's conditions, with item 9's gesture gates and item 10's drain already in place; every existing golden stays byte-equal, and one new golden pins the estimated thumb of a partial paint.
**Approach (assumed at the header base):** set the switch in `refreshViewport` (internal/tui/model.go); have `paModel`, `liveStarModel` and `goldenTranscript` call `completePaint`; fix every other fixture the rule below finds.
**Regression guard.** Any test or benchmark that reads the stash (lines, lineTargets, paintIndex, userBlocks, pads) or the cache counters after a following full walk over a transcript taller than the window completes the paint first; find them with `grep -n 'paModel(\|liveStarModel(\|sameAsFullRepaint(\|markedLine(\|goldenTranscript(' internal/tui/*_test.go`. `paModel`, `liveStarModel` and `goldenTranscript` call `completePaint`, so every existing golden stays byte-equal.
The rule also covers tests that set the viewport directly after a following paint of a tall transcript (find them with `grep -n 'viewport.SetYOffset\|viewport.GotoTop\|parkAtTop(' internal/tui/*_test.go`, `TestTickRepaintReachesADetachedViewport` and `parkAtTop`/`TestDragScrollStopsOnRelease` among them): those fixtures call `completePaint` before setting the offset.
**Files:** internal/tui/model.go, internal/tui/perfaudit_bench_test.go, internal/tui/paintcache_test.go, internal/tui/blockcursor_test.go, internal/tui/mouse_test.go, internal/tui/panes_test.go, internal/tui/model_test.go, internal/tui/view_golden_test.go, internal/tui/spinner_test.go, plus the new golden file under internal/tui/testdata
**Read first:** internal/tui/model.go — refreshViewport; internal/tui/perfaudit_bench_test.go — paModel; internal/tui/view_golden_test.go — goldenTranscript; internal/tui/paintcache_test.go — sameAsFullRepaint, liveStarModel; internal/tui/spinner_test.go — TestTickRepaintReachesADetachedViewport; internal/tui/mouse_test.go — parkAtTop, TestDragScrollStopsOnRelease
**Tests:** one new golden pinning the estimated thumb of a partial paint; every existing golden byte-equal; `BenchmarkPerfAudit*`, `TestFoldToggleLaysOnlyTheToggledBlock`, `TestBlinkLaysOnlyTheLiveBlocks`, `TestTickRepaintReachesADetachedViewport`, `TestDragScrollStopsOnRelease` and the blockcursor, mouse, panes and model fixtures the greps find stay green.
**Acceptance:**
- `go test -race -count=1 -run '<the names of every test this item touches, TestViewFrameGolden, TestFoldToggleLaysOnlyTheToggledBlock, TestBlinkLaysOnlyTheLiveBlocks, TestTickRepaintReachesADetachedViewport and TestDragScrollStopsOnRelease among them>' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPerfAuditBlocks' -benchtime 3x ./internal/tui/`
**Commit:** `perf(tui): lay only the tail on a cold repaint that follows the tail`

## 12. Measure the tail paint and document it

**What:** Depends on item 11.
**Goal:** `BenchmarkPerfAuditBlocks` has `resize+drain` and `resume` sub-benchmarks beside `resize`; `internal/tui/doc.go` and `layout.md` §The scroll bar and the column it hangs in describe the partial paint and the estimated thumb; the measured N=900 numbers (repaint, resize, resize+drain) are logged on `repaint-linear-in-session`.
**Approach (assumed at the header base):** extend internal/tui/perfaudit_bench_test.go; `capcom log repaint-linear-in-session '<numbers>'`.
**Files:** internal/tui/perfaudit_bench_test.go, internal/tui/doc.go, layout.md
**Read first:** internal/tui/perfaudit_bench_test.go — BenchmarkPerfAuditBlocks, paModel, paStep; layout.md — §The scroll bar and the column it hangs in; internal/tui/docmap_test.go — TestDocMapNamesEveryFile; internal/tui/boxdraw.go — scrollbarThumb
**Closes:** repaint-linear-in-session
**Tests:** the benchmark itself.
**Acceptance:**
- `go test -run '^$' -bench 'BenchmarkPerfAuditBlocks' -benchtime 3x ./internal/tui/`
- `go test -count=1 -run 'TestDocMapNamesEveryFile' ./internal/tui/`
**Commit:** `test(tui): measure the tail-first repaint and document it`
