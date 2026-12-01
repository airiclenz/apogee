# The session view carries its own binding, clock and queued input; watching is one question

**Goal:** The session view a watch swaps (`sessionView`) also holds the facts that say whose session it is — workspace, bound model and window, git snapshot, clock — and the session-owned state that still sits on the `Model` (quiet clock, attempt ring, queued input). Chrome and folds read the view in place instead of testing the watch, and every human act a watch refuses asks one named question. A watched run's tok/s, quiet clock and entry times come from the journal's own times.
**Date:** 2026-12-01
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** ab6cdc2ab
**Closes:** watch-view-binding

**Regression check (2026-12-01, ab6cdc2ab):**
- 1: guard folded — `TestWatchCarriesTheWatchedWorkspace`'s after-esc assertion changes (the host root, no longer empty); `TestWatchOwnerGitReadNeverLandsInTheWatchedView` holds a git action before it folds the landing; the prose rule is stated by meaning as well as by grep and `internal/tui/doc.go` joins Files (writer's decision).
- 2: guard folded — `internal/tui/mcppane.go` joins Files: its file comment names `foldEventAgainst`.
- 3: guard folded — the prose rule is stated by meaning as well as by grep, the grep gains three spellings, and `internal/tui/doc.go` joins Files (writer's decision).
- 4: guard folded — `internal/tui/model.go` and `internal/tui/busy.go` join Files, comment-only.
- 5: guard folded (writer's decision) — `Model.quiescent` asks with the whole parked view in place; the item yields to `schedule.go`'s doc on `quiescent` and the CHANGELOG's Fixed entry on `quiescent()` counting `deferredCommands` (a held message and a queued command hold a Firing back on purpose); the prose rule is widened and seven files join Files.
- 7: guard folded (writer's decision, OQ-3) — the sweep counts acts only and names the row-listing reads it does not count; one row is seated per picker kind; the dropdown's splice is a third allowed outcome; the fixture seats effort support; the second bite turns `watchRefuses` off.

**Open questions for the owner (2026-12-01) — the plan runs on the stated default; answer only to change it:**
- **OQ-1, the side panel's own clock.** `foldSidePanel` builds the panel with `sidepanel.New(time.Now)`. That one clock dates a delegation row's start (when its phase line carries no `at`) and its end, and also times the linger. Q6 names four stamps and keeps "panel linger" on the wall clock; the row's start and end are session stamps by the rule's wording but sit behind the same clock in `internal/sidepanel`. **Default:** the panel stays on the wall clock and item 4 writes the comment saying why. Moving the two row stamps needs a second clock on `sidepanel.State` (candidate 7's surface).
- **OQ-2, which watched Events restamp the quiet clock.** A live session restamps it on every Event; a watch only when an activity moves to thinking or responding (`foldWatchedEvent` leaves the every-Event stamp out). Q6 and Q8 decide which clock stamps it and where it lives, not which Events stamp it. **Default:** unchanged.
- **OQ-3, what the sweep counts as a reach.** Q7 says no recording fake of a host seam is reached while watching, but a picker lists its own rows from its host before `acceptPicker` can refuse (`pickerKey`), so a strict log can never be empty for a picker that stands open over a watch. **Default:** the sweep counts acts only and names the row-listing reads it does not count (item 7).

**Sources:**
- `docs/reviews/architecture-review-2026-12-01.html` — card 1
- `docs/plans/archived/2026-11-02 - 06 - watch-run-projection-plan.md` (predecessor) · `docs/plans/archived/2026-11-05 - 06 - watch-total-clock-origin-plan.md` (the differences-only clock rule)
- ADR 0103 (D3, D5, D6, D7; `adr-0103-amend-1102`) · ADR 0011 · ADR 0025 (held queue) · glossary Note `watch-mode`
- `layout.md` §"The status line's right slot", §"The footer's upstream slot" ("While you watch") · `docs/manual/sessions.md` §Watching a live session · `docs/design/test-drivers.md`
- Issues `watch-view-binding`, `watch-throughput-watcher-clock`

**Ratified design calls (owner, 2026-12-01):**
- **Q1 Shape:** keep one embedded `sessionView` swapped whole by `swapSessionView`; no separate projection type with its own apply, no owner adapter. The view may also hold the facts that say whose session it is.
- **Q2 Facts that move into the view:** (a) bound model and context window; (b) workspace root and its footer spelling; (c) the git snapshot slot only — snapshot, has-snapshot, refusal sentence; the status chain (`gen`, `inFlight`, `dirty`), fetch state and git-action state stay on the `Model`, they are the host's; (d) the clock — the journal-time mapping (`anchorLine`, `anchorLocal`, `lineAt`).
- **Q3 Footer while watching:** unchanged. Host, model, effort, mode and confinement stay the watcher's own; workdir, git and spend are the watched session's; spend keeps the watcher's configured currency label.
- **Q4 Read-only gate:** "the gates stay" is reopened — one named question.
- **Q5 Model/window posture:** an override, the `sessionCurrency` posture: set only for a watched run; empty means the engine's own binding in `m.opts`. The four `m.opts` writers and the footer stay untouched. `topLevelModel`/`topLevelWindow` stay two-line readers but stop testing the watch; `foldEventAgainst`'s parameters go. `adr-0103-amend-1102`'s authority chain is unchanged.
- **Q6 Clock rule:** "A stamp that records when something happened in the session asks the view's clock: activity start, generation start (tok/s), a run's quiet clock, a transcript entry's time. For the own session that is the wall clock. In a watch it is the journal line's time, mapped onto the watcher's clock by differences only (the rule ratified 2026-11-05, plan 2026-11-05 - 06). Timers of the UI itself — panel linger, blink, debounce, flash — stay on the wall clock."
- **Q7 Gate shape:** one question `watchRefusal()` (flash string, refused bool), shaped like `exchangeRefusal()` and `gitActionsRefusal()`, asked at the doors that exist: run a command, queue a command, accept a picker, stop a run (one site in `stopRun`'s path), cycle the mode, open git actions, panel pin. The automatic git fetch becomes a hold question in `engineholds.go` that includes `holdWatching`. The two esc tests on panes that cannot open in a watch (`askKey`, `approvalKey`) are deleted if proven unreachable, else they ask the question. One sweep test over `commandSpecs` and `pickerOfferings`: while watching no recording fake of a host seam (Server, Launcher, Config, Settings, GitActions, Schedules, Delegation, Engine, SessionHost) is reached, except the allowed viewer-preference writes (side-panel width, section fold). Not chosen: parking the host seams behind refusing stand-ins. `watchRefuses`/`watchVerbs` stay as they are.
- **Q8 Stray session state:** the quiet clock (`lastEvent`), the Inspector's attempt ring (`attempts`), queued interjections (`pendingInterjections`) and deferred commands (`deferredCommands`) all move into the view.
- **Q9 Seating:** the new facts form one group in the view. `seatSession` leaves the group alone. A watch keeps its own hand-built seat (`clearWatchView`/`startWatch`/`paintWatchStart`), sets the group whole, and does not go through `seatSession`.
- **Q10 Delivery:** this plan, then stop for review; one capcom issue; the ADR 0103 amendment and the glossary update are plan items.
- **Reopened 2026-11-02 calls:** "Projection contents: exactly today's 23 parked fields" and "the 11 `watch.isActive` gates stay" are reopened; "Projection shape" and "Footer while watching" are kept. Why: since that plan the watched stand-ins on `watchState` grew from 2 to 9 fields, `isActive` reads outside `watch.go` from 11 to 25, and 8 watch issues closed, 6 of them after it landed.
- **Writer's calls (keep the ratified intent):** the group is a named field `binding viewBinding` on `sessionView`; `clearWatchView` carries it over every repaint of one watch; a git status landing is kept only by a view bound to the root it read (item 1).

**Standing requirements:**
- skills: coding-standards
- Run only the Acceptance lines as written: one package and one test per `go test` call (AGENTS.md; `docs/manual/building.md` §Testing has the knobs for a slow machine). Never `go test` over a package pattern, never two test runs at once. Brief every sub-agent with this. The closeout gate is `make check`, once.
- Bubble Tea v2 names only (`tea.KeyPressMsg`, `msg.String()`). The `Model` is copied by value on every `Update` (ADR 0011): the view holds plain values, no `strings.Builder`, no func value, no pointer to mutable state; rebuild a slice rather than append in place.
- ADR 0103 D5/D6/D7 hold: a watch is no Driver, holds an inert Engine, never loads, holds or saves a record.
- Rendered output outside a watch is byte-identical in every item; inside a watch it changes only where an item's Goal says so.
- `TestWatchIsolatesRoutesEveryFoldedMsg`, `TestSessionViewHoldsEveryFieldTheBoundariesReset` and `TestWatchRepaintsOnEverySessionViewSwap` stay and pass after every item. The new view fields are guarded by behaviour (item 1's swap, seat and repaint tests, extended by items 2–5), not by a new AST guard: `seatSession` and `resumeLoaded` write none of them.
- Test durations go through `internal/testtime`; a test that needs a model scripts `internal/stubllm`; driven tests follow `docs/design/test-drivers.md`.
- `internal/tui/model.go` is ~5.9k lines: read only the symbols an item names. An authorized deviation from item text lands as a dated NOTES line under the item.
- A user-visible item states its CHANGELOG entry; it travels in the item's sidecar and lands under `[Unreleased]` at closeout.

**Out of scope:**
- Footer host, model and effort while watching (Q3). A run-projection type, an owner adapter. Review candidate 7 (the side panel's paint input).
- Issues `watch-fold-parked-stale` and `watch-prebound-settings-live` (filed separately).
- Refusing stand-ins for the host seams. Any change to `watchRefuses`/`watchVerbs`.
- The Inspector's wire ring (`Model.wire`): `/inspect` in a watch keeps listing the watcher's own wire records.
- Other readers of `m.opts.Workspace` (clipboard, `@` listing, panel write keys, git fetch and actions) keep the host root.
- Reaches the sweep's two tables do not drive: Recall's `AppendPrompt` for `/version` and `/panel width`, the skills reload on typing `/`, the transcript fold preferences (`ui.task-list-open`, `ui.tools-open`).

## 1. The session view carries the workspace it is bound to — ✅ DONE (2026-12-01)

NOTES (2026-12-01): `TestWatchOwnerGitReadNeverLandsInTheWatchedView` lives in `gitstatus_test.go` beside `TestWatchReadsGitInTheWatchedWorkspace`, with a small `foldStatusReads` helper there; a root-mismatched landing also drops the chain's dirty mark, since the read it issues at once already is the follow-up.


**What:**
**Goal:** `sessionView` holds one binding group that says whose session the view shows; it states the session's workspace root and the footer's spelling of it. The footer's workdir segment and the git status chain's root are read from the view in place, with no test of the watch. The own session's group is seated once at construction and survives `/clear` and a restore; a watch's group is seated whole at entry and survives every repaint of that watch. A git status read never stores a snapshot in a view bound to another root. Rendered output is byte-identical inside and outside a watch.
**Approach (assumed at the header base):**
- `sessionview.go`: `type viewBinding struct{ workspace, workdir string }` and the named field `binding viewBinding` on `sessionView` (plain values). Its doc says: the group names whose session the view is, `seatSession` and `resumeLoaded` never write it, a watch seats it whole.
- Own seat: `newModel` sets `m.binding.workspace = opts.Workspace` and `m.binding.workdir` (the `workdirDisplay` + `stripEscapes` value it computes today) before `seatSession`. `Model.workdir` is deleted.
- Watch seat: `startWatch` assigns a fresh `viewBinding{workspace: src.workspace, workdir: watchedWorkdir(src.workspace)}` literal after its first `clearWatchView` — never a field-by-field edit of the owner's group. `clearWatchView` carries `m.binding` into the view it builds, so `paintWatchStart`'s repaint and a truncation's keep it. `watchState.workdir` and `Model.watchedWorkspace` are deleted; `watchSource.workspace` stays.
- Changed representation — producers of the root: `newModel`, `startWatch`. Consumers: `footerLeftText` (reads `m.binding.workdir`; the `watching` marker still reads the watch) and `gitRoot` (returns `m.binding.workspace` and whether it is non-empty), which feeds `gitStatusCmd` (callers `Init`, `refreshGit`, `retargetGit`, `foldGitStatus`, `foldGitStatusTick`, `enterStartupWatch`). `gitWired`, `gitFetchCmd` and `gitActionCmd` keep `m.opts.Workspace`.
- Owner-fold guard: `foldForOwner` folds with the parked view in place, so a `refreshGit` there (`gitAfterTurn`, `foldGitActionDone`) reads the host root on the live generation, and its landing is a view-route Msg. `gitStatusMsg` carries the `root` it read; `foldGitStatus`, past its generation check, drops a landing whose root is not `gitRoot()`'s now (stores nothing, clears `inFlight`) and issues one read of the current root at once (none for an unknown workspace; the chain is then idle).
- Prose rule, by meaning: every comment or doc paragraph that says where the footer's workdir lives or which root the status chain reads, `doc.go`'s git-chain paragraph included, is rewritten for the view's binding. By grep, the ones that name `m.workdir`, `watchState.workdir` or `watchedWorkspace` — `grep -n 'watchedWorkspace\|watchState.workdir\|m\.workdir' internal/tui/*.go`.

**Regression guard.** One assertion does change: `TestWatchCarriesTheWatchedWorkspace`'s after-esc half pins `"", false` on the deleted `watchedWorkspace()`; re-pointed, the watch is inactive, `m.binding.workspace` is the host's `opts.Workspace` and `gitRoot()` answers it, while the while-watching half stays as written. `foldGitActionDone` is inert unless `holdGitAction` is held, so `TestWatchOwnerGitReadNeverLandsInTheWatchedView` holds an action before it folds the landing (Tests). The prose rule binds by meaning, not only by its grep: `internal/tui/doc.go`'s git-chain paragraph states the root the chain reads with no symbol the grep finds. Worked before and must still: the watched footer and git root (`TestWatchCarriesTheWatchedWorkspace`, `TestWatchFooterNamesTheWatchedWorkspace`, `TestWatchReadsGitInTheWatchedWorkspace`), the own footer (`TestFooterWorkdirIsEscapeStripped`), the first read (`TestGitStatusInitIssuesTheFirstRead`), the swap repaint (`TestWatchRepaintsOnEverySessionViewSwap`), the size budget (`TestModelFitsTheStack`). Tests reading a deleted symbol are re-pointed at `m.binding`; their assertions stay, but for the one named above.
**Files:** internal/tui/sessionview.go; internal/tui/model.go; internal/tui/watch.go; internal/tui/gitstatus.go; internal/tui/doc.go; internal/tui/sessionview_test.go; internal/tui/watch_test.go; internal/tui/gitstatus_test.go; internal/tui/model_test.go
**Read first:** internal/tui/gitstatus.go — gitRoot, gitStatusCmd, gitStatusMsg, foldGitStatus, refreshGit, gitAfterTurn; internal/tui/watch.go — startWatch, clearWatchView, foldForOwner, leaveWatch, enterStartupWatch; internal/tui/model.go — newModel, footerLeftText, watchedWorkspace; internal/tui/gitactions.go — foldGitActionDone; internal/tui/sessionview.go — sessionView, seatSession; internal/tui/watch_test.go — TestWatchCarriesTheWatchedWorkspace, watchFooterOpts, watchFooterInto, newWatchFixture; internal/tui/gitstatus_test.go — fakeGitHost, land, awaitGitMsg, TestWatchReadsGitInTheWatchedWorkspace; internal/tui/gitactions_test.go — gitActionsModelWith
**Tests:** Model-stepped, in `internal/tui` (these pin an internal invariant; the footer claims stay with the tests above):
- `TestSessionViewBindingFollowsTheSwap` (`sessionview_test.go`): with no watch active, `swapSessionView` puts in a view whose binding names another workspace; the footer's workdir and `gitRoot()` follow it, and follow back on the swap back. Items 2–5 add their fields as rows.
- `TestSeatSessionLeavesTheBindingAlone`: a zero seed and a record seed leave `m.binding` as it was.
- `TestWatchRepaintKeepsTheWatchedBinding`: after `f.reopen` (a truncation) and a poll, the footer still names the watched workdir and `gitRoot()` the watched root.
- `TestWatchOwnerGitReadNeverLandsInTheWatchedView`: built on `gitActionsModelWith` (`gitactions_test.go`) with the `fakeGitHost`'s `byRoot` set, so it answers different snapshots per root. A git action is started BEFORE the watch is entered (the hold taken, its Cmd left unlanded); mid-watch its owner-route `gitActionDoneMsg` is folded through `Update` and the test asserts the fold returned a status read. A `cancelledMsg` folded mid-watch needs no setup. With every Cmd run, both leave the footer's git segment the watched root's; after esc it is the host's. Bite: fails without the root check.
**Acceptance:**
- `go vet ./internal/tui/`
- `go test -race -count=1 -run '^TestSessionViewBindingFollowsTheSwap$' ./internal/tui/`
- `go test -race -count=1 -run '^TestSeatSessionLeavesTheBindingAlone$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchRepaintKeepsTheWatchedBinding$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchOwnerGitReadNeverLandsInTheWatchedView$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchFooterNamesTheWatchedWorkspace$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchCarriesTheWatchedWorkspace$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchReadsGitInTheWatchedWorkspace$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchRepaintsOnEverySessionViewSwap$' ./internal/tui/`
- `go test -race -count=1 -run '^TestSessionViewHoldsEveryFieldTheBoundariesReset$' ./internal/tui/`
**Commit:** `refactor(tui): seat the workspace binding in the session view`

## 2. The bound model and window are an override on the view — ✅ DONE (2026-12-01)

NOTES (2026-12-01): TestSessionViewBindingFollowsTheSwap's rows now take a *testing.T, and the sub-agent row's yardstick is read by folding a delegated child into a fresh Model that carries the read view's binding (foldChildUnder), since folding into the swap's own/swapped/back copies would share the view's transcript maps and rings across the parallel subtests.
NOTES (2026-12-01): viewBinding's doc and startWatch's seat comment now say a watch moves only the model and window override after seating the group whole (paintWatchStart, foldWatchedEvent write those two fields), replacing "never edited field by field".
NOTES (2026-12-01): the open issue body .capcom/issues/tui-perf-responsiveness/delta-repaints-transcript.md still names `foldEventAgainst` (`internal/tui/fold.go:51`) as a code anchor; left as written (issue text is not this item's to edit) — that path now reads `foldEvent`.


Depends on item 1.

**What:**
**Goal:** The view's binding group carries the bound model and context window as an override: empty and zero outside a watch, where the engine's own binding in `m.opts` answers; set only by a watch, from the journal frame, the record's model or a depth-0 usage line (the authority chain of `adr-0103-amend-1102`, unchanged). `topLevelModel` and `topLevelWindow` read the override and then `m.opts`, with no test of the watch, and one `foldEvent` measures every Event against them. Rendered output is byte-identical inside and outside a watch.
**Approach (assumed at the header base):**
- `viewBinding` gains `model string` and `window int`; their docs take over `watchState.model`'s and `watchState.window`'s, which are deleted.
- `paintWatchStart` and `foldWatchedEvent` write `m.binding.model` and `m.binding.window`. A frame naming neither leaves both standing (item 1's carry in `clearWatchView`).
- `topLevelModel`: `m.binding.model` when non-empty, else `m.opts.Model`. `topLevelWindow`: `m.binding.window` when above zero, else `m.opts.ContextWindow`.
- `foldEventAgainst` folds back into `foldEvent(e)`, which hands `m.topLevelWindow()` and `m.topLevelModel()` to `foldSidePanel` and `transcript.applyUsage`; `foldWatchedEvent` calls `m.foldEvent(e)`.
- Not touched: the four `m.opts` binding writers (the applied rebind in `heartbeat.go`, `foldServerSwitch`, `followFallback`, `foldServerBind`), `upstreamSegments`, and every other reader of `m.opts.Model`/`ContextWindow`. Nothing outside a watch writes the override.
- Prose rule: every comment naming `foldEventAgainst`, `watchState.model` or `watchState.window` — `grep -n 'foldEventAgainst\|watchState.model\|watchState.window\|watch\.model\|watch\.window' internal/tui/*.go`.

**Regression guard.** `internal/tui/mcppane.go`'s file comment names `foldEventAgainst`, so the Acceptance grep stays red until that comment is rewritten too (the prose rule's grep finds it, beside `sessionview.go`'s two). An owner Event folded mid-watch keeps `m.opts` — now because the parked view's override is empty (third case of `TestWatchMeasuresSubAgentsAgainstTheWatchedRun`). Also pinned: `TestWatchLightsTheGaugeFromTheWatchedRun`, `TestWatchBindsTheFramesModelAndWindowAtEntry`, `TestFallbackWatchedSwitchIsNotedAndNotFollowed`, `TestUsageEventDrivesGaugeAndThroughput`, `TestFoldEventCoversEveryEventVariant`.
**Files:** internal/tui/sessionview.go; internal/tui/watch.go; internal/tui/fold.go; internal/tui/model.go; internal/tui/mcppane.go; internal/tui/sessionview_test.go; internal/tui/watch_test.go
**Read first:** internal/tui/fold.go — foldEvent, foldEventAgainst; internal/tui/watch.go — paintWatchStart, foldWatchedEvent, clearWatchView, watchState; internal/tui/model.go — topLevelWindow, topLevelModel, viewedFill; internal/tui/mcppane.go — the file comment naming foldEventAgainst; internal/tui/heartbeat.go — foldServerSwitch; internal/tui/watch_test.go — TestWatchMeasuresSubAgentsAgainstTheWatchedRun, reopenBound, subAgentRowOf, pollWatch
**Tests:**
- `TestSessionViewBindingFollowsTheSwap` gains rows: a swapped-in view's override moves the gauge's limit (`viewedFill`) and the yardstick of a sub-agent row's model cell; an empty override reads `m.opts`.
- `TestOwnSessionNeverSetsTheBindingOverride`: outside a watch a depth-0 usage naming a model and a window, and a `foldServerSwitch`, leave `m.binding.model` empty and `m.binding.window` zero, and the gauge on `m.opts.ContextWindow`.
- `TestWatchRepaintKeepsTheWatchedBinding` gains: a reopened journal whose frame names no model and no window keeps the watched pair.
**Acceptance:**
- `go vet ./internal/tui/`
- `go test -race -count=1 -run '^TestSessionViewBindingFollowsTheSwap$' ./internal/tui/`
- `go test -race -count=1 -run '^TestOwnSessionNeverSetsTheBindingOverride$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchRepaintKeepsTheWatchedBinding$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchMeasuresSubAgentsAgainstTheWatchedRun$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchBindsTheFramesModelAndWindowAtEntry$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchLightsTheGaugeFromTheWatchedRun$' ./internal/tui/`
- `go test -race -count=1 -run '^TestFoldEventCoversEveryEventVariant$' ./internal/tui/`
- `grep -c 'foldEventAgainst' internal/tui/*.go` prints only `:0` lines
**Commit:** `refactor(tui): read the watched model and window from the view's override`

## 3. The git snapshot slot lives in the view — ✅ DONE (2026-12-01)

NOTES (2026-12-01): the slot is a named type `gitSlot` (snap, hasSnap, refusal) held as `viewBinding.git`; `gitSlot` is declared in gitstatus.go beside `gitState`, which keeps the chain, fetch, action and noted-refusal state.
NOTES (2026-12-01): `viewBinding` is no longer comparable (`gitstatus.Snapshot` carries entry slices), so `TestSeatSessionLeavesTheBindingAlone` compares with `reflect.DeepEqual`; it asserts the footer's git segment in both seed cases, the zero seed included.
NOTES (2026-12-01): prose re-worded beyond the plan's grep, by meaning — `gitSnapshot`, `gitFetchWanted`, `foldGitStatus` and `gitActionsRefusal` docs (gitstatus.go, gitactions.go) and `doc.go`'s file-map line for gitstatus.go, all in Files already.

Depends on item 1.

**What:**
**Goal:** The git snapshot, its has-snapshot flag and its refusal sentence are part of the view's binding group. A landed status read is stored in the view in place; the footer's git segment, the git actions gate and the fetch chain's "has an upstream" test read the view in place, with no test of the watch. The status chain's generation and in-flight state, the fetch state, the action state and the noted-refusal latch stay on the `Model`. Rendered output is byte-identical inside and outside a watch.
**Approach (assumed at the header base):**
- `viewBinding` gains a slot of three plain values (`snap gitstatus.Snapshot`, `hasSnap bool`, `refusal string`), with `gitState.snap`/`hasSnap`/`refusal`'s docs; those three and `watchState.gitSnap`/`hasGitSnap`/`gitRefusal` are deleted. `gitState.notedRefusal` stays.
- Changed representation — the one producer is `keepGitSnapshot`, which writes the view's slot with no branch. Consumers: `gitSnapshot`, `footerGitSegment` (its watch branch goes), `gitFetchWanted` (keeps its `!m.watch.isActive` term until item 6), and in `gitactions.go` `gitActionsRefusal`, `gitActionsOffered`, `gitActionsPickerTitle`, `offerGitBranches`, `gitBranchPickerTitle`, `gitRebaseRows`, `gitRebasePickerTitle`. Each `gitactions.go` reader runs only outside a watch or inside an owner fold (the picker is refused, a landed listing is held), so it reads the host's slot.
- Own seat: the slot starts zero and `seatSession` leaves it, so `/clear` does not blank the git segment. Watch seat: zero from `startWatch`'s fresh group until the first watched read lands; carried over a repaint; the parked view keeps the host's last snapshot for esc.
- `noteGitRefusal` and `foldGitStatusTick` keep their reads of the watch (reads about the watch itself).
- Prose rule, by meaning: every comment or doc paragraph that says where the git snapshot or refusal sentence is stored, `doc.go`'s git-chain paragraph included. By grep, the ones that name `gitState.snap`, `gitState.refusal`, `watchState.gitSnap` or `watchState.gitRefusal`, or spell the fact as "the watch's own slot" or "read only the [gitState] the folds keep" (wrapped over two lines in `doc.go`, so the grep takes its first half) — `grep -n "gitState.snap\|gitState.refusal\|watchState\]\?\.git\|watch\.gitSnap\|watch\.hasGitSnap\|watch\.gitRefusal\|watch's own slot\|read only the \[gitState\]" internal/tui/*.go`.

**Regression guard.** The prose rule binds by meaning, not only by its grep: comments state the moved fact without the symbol the first grep named — `[watchState].gitSnap` (`gitstatus.go`), "the watch's own slot" (`watch.go`, `doc.go`) and "read only the [gitState] the folds keep" (`doc.go`) — so the grep carries those spellings and `internal/tui/doc.go` is in Files. Pinned: `TestGitStatusErrorKeepsTheLastCounts`, `TestGitStatusNotInsideClearsTheSnapshot`, `TestGitStatusRefusalClearsTheSnapshotAndRecordsTheSentence`, `TestGitStatusRefusalNotesOncePerSentence`, `TestGitStatusRefusalAnswersGitActions`, `TestGitStatusFetchNeedsThePrefAndAnUpstream`, `TestGitStatusWatchedRefusalLandsInTheWatchSlot`, `TestWatchRefusesTheGitActionsPicker`, `TestWatchRoutesGitActionLandingsToTheOwner`, `TestE2EGitStatusFollowsTheUpstream`. Tests reading `m.git.snap`, `m.git.hasSnap`, `m.git.refusal` or the watch slot (`gitstatus_test.go`, `mode_test.go`, `watch_test.go`) are re-pointed; `TestGitStatusWatchedRefusalLandsInTheWatchSlot` then also asserts the parked view's slot is the host's, untouched.
**Files:** internal/tui/sessionview.go; internal/tui/gitstatus.go; internal/tui/gitactions.go; internal/tui/model.go; internal/tui/watch.go; internal/tui/doc.go; internal/tui/sessionview_test.go; internal/tui/gitstatus_test.go; internal/tui/mode_test.go; internal/tui/watch_test.go
**Read first:** internal/tui/gitstatus.go — gitState, keepGitSnapshot, gitSnapshot, gitFetchWanted, noteGitRefusal, foldGitStatus; internal/tui/model.go — footerGitSegment; internal/tui/gitactions.go — gitActionsRefusal, gitActionsOffered, offerGitBranches, gitRebaseRows, openGitActions; internal/tui/watch.go — watchState, watchRouteOf, leaveWatch; internal/tui/doc.go — the git status chain paragraph; internal/tui/mode_test.go — withGitSnapshot; internal/tui/gitstatus_test.go — TestGitStatusWatchedRefusalLandsInTheWatchSlot, TestWatchReadsGitInTheWatchedWorkspace, watchWithWorkspace; internal/tui/watch_test.go — TestWatchRefusesTheGitActionsPicker
**Tests:**
- `TestSessionViewBindingFollowsTheSwap` gains a row: the footer's git segment follows the swapped-in view's slot.
- `TestSeatSessionLeavesTheBindingAlone` gains: after a zero seed the footer still shows the git segment.
- `TestWatchLeavesTheHostGitSnapshotParked` (`gitstatus_test.go`): the host snapshot stands, a watched read lands another, and right after esc — before the host re-read lands — the footer shows the host's again.
**Acceptance:**
- `go vet ./internal/tui/`
- `go test -race -count=1 -run '^TestSessionViewBindingFollowsTheSwap$' ./internal/tui/`
- `go test -race -count=1 -run '^TestSeatSessionLeavesTheBindingAlone$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchLeavesTheHostGitSnapshotParked$' ./internal/tui/`
- `go test -race -count=1 -run '^TestGitStatusWatchedRefusalLandsInTheWatchSlot$' ./internal/tui/`
- `go test -race -count=1 -run '^TestGitStatusRefusalAnswersGitActions$' ./internal/tui/`
- `go test -race -count=1 -run '^TestGitStatusFetchNeedsThePrefAndAnUpstream$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchRefusesTheGitActionsPicker$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchOwnerGitReadNeverLandsInTheWatchedView$' ./internal/tui/`
- `go test -race -count=1 -run '^TestE2EGitStatusFollowsTheUpstream$' ./cmd/apogee/`
**Commit:** `refactor(tui): keep the git snapshot slot in the session view`

## 4. Session stamps ask the view's clock — ✅ DONE (2026-12-01)

NOTES (2026-12-01): `Model.activityNow` is replaced by `Model.sessionNow`, a one-line reader that asks `m.binding.clock.now(wall)` with the Model's `now` hook as the wall reading (time.Now when nil): `viewClock.now` takes the wall reading as a parameter instead of reading time.Now itself, because the stubbable `now` hook is a func value that cannot live in the view (ADR 0011) and `TestFoldActivityClockRunsPerPhrase` advances it between moves.
NOTES (2026-12-01): the quiet-clock stamps (`slot.lastEvent`, `noteEngineHeard`) and both `genStart` stamps and the tok/s window now read through that same `now` hook (time.Now in production) rather than a direct `time.Now()`; `moveActivity` reads the session clock once and uses it for both `since` and `slot.lastEvent`.
NOTES (2026-12-01): sidepanel.go — the OQ-1 "why" comment sits on `foldSidePanel`'s `sidepanel.New(time.Now)`, the one in a watch's path; the two resume-path constructors (`rebuildSidePanel`, `seedSidePanelUsage`) are left without one.
NOTES (2026-12-01): wire_session_test.go — `runElsewhere`'s hold-and-open is extracted into `holdElsewhere`, which the new `journalElsewhere` helper (the record holder returning a `*eventjson.Journal` on a test-set clock) shares.
NOTES (2026-12-01): `TestWatchStampsAskTheViewsClock` checks the top-level `isStalled` row in its own subtest on a journal with no delegates: with two live delegates the top-level row shows the merged fan-out phrase, which the stall guard never qualifies; the delegate row's `isStalled` is asked on s1's own view.

Depends on item 1.

**What:**
Fix for `watch-throughput-watcher-clock` (not a regression: these stamps stayed on the watcher's clock when `watch-total-clock-origin` moved the activity clock on 2026-11-05).
**Goal:** Every stamp that records when something happened in the session — an activity's start, the generation start the tok/s reading divides by and that reading's window, a run's quiet clock, a transcript entry's commit time — is taken from the clock of the view in place: the wall clock for the own session, and in a watch the folded journal line's time, mapped onto the watcher's clock only through distances between the journal's own stamps. A watched Turn folded in one batch shows a tok/s reading over the journal's generation window. Timers of the UI itself stay on the wall clock. Outside a watch nothing changes.
**Approach (assumed at the header base):**
- `viewBinding` gains `clock viewClock` (`anchorLine`, `anchorLocal`, `lineAt`) with a `now()` method holding `activityNow`'s body; the zero value is the wall clock. `watchState.anchorLine`/`anchorLocal`/`lineAt` and `Model.activityNow` are deleted; `anchorWatchClock` and `foldWatchItem` write `m.binding.clock`, which `clearWatchView` carries (item 1), so the line time survives `paintWatchStart`'s repaint.
- Stamps that ask it: `moveActivity` (`next.since` and `slot.lastEvent`), `noteEngineHeard`, and `foldStats` (both `genStart` stamps; the window is `clock.now().Sub(genStart)`).
- `transcript.stamp`: the transcript cannot see its sibling, so `foldWatchItem` hands it the mapped time as a plain `time.Time` field for the one item and clears it with `lineAt` (no func value, ADR 0011). Order in `stamp`: the entry's own stamp, the handed time, the `now` test hook, the wall clock.
- Unchanged (OQ-2): which Events restamp the quiet clock. Stay on the wall clock, each with a comment saying why (the issue's acceptance): `anchorWatchClock`'s `anchorLocal` (the mapping's anchor), the paint-time "now" in `runningForms` and `busy.go`, `lastEsc`, and `sidepanel.New(time.Now)` (OQ-1).
- Prose rule: every comment naming `activityNow`, the anchors or "the owner's own clocks on time.Now()" — `grep -n 'activityNow\|anchorLine\|anchorLocal\|lineAt' internal/tui/*.go`.
- CHANGELOG entry (sidecar): **Fixed:** while watching a session, the `tok/s` readout and the `quiet` qualifier are measured between the watched session's own journal times, so a Turn read in one batch shows its real throughput.

**Regression guard.** Four of the wall-clock reads that take a "why" comment sit outside the files the stamps move in: `runningForms`, the `lastEsc` stamp and `busyPhrase(time.Now())` in `model.go`, and `busyAfterFold` in `busy.go`. Both files are in Files comment-only: no stamp in them moves. Pinned: `TestWatchTotalCountsFromTheWatchedPrompt`, `TestWatchPhraseClockCountsFromItsJournalLine`, `TestWatchClockIgnoresOwnerClockOffset`, `TestWatchInterjectionKeepsTheTotalOrigin`, `TestUsageEventDrivesGaugeAndThroughput`, `TestUsageThroughputClockResetsOnReStream`, `TestActivityQuiet`, `TestStatusLineQuietSuffix`, `TestTranscriptBridgeStampsEveryCommitFromOneClock`, `TestTranscriptBridgeReplaysAStampAsStored`.
**Files:** internal/tui/sessionview.go; internal/tui/watch.go; internal/tui/activity.go; internal/tui/fold.go; internal/tui/transcript.go; internal/tui/sidepanel.go; internal/tui/model.go; internal/tui/busy.go; internal/tui/watch_test.go; cmd/apogee/e2e_watch_binding_test.go; cmd/apogee/wire_session_test.go
**Read first:** internal/tui/activity.go — activityNow, moveActivity, noteEngineHeard; internal/tui/fold.go — foldStats, throughputWindowFloor; internal/tui/watch.go — anchorWatchClock, foldWatchItem, paintWatchStart, clearWatchView, foldWatchBatch; internal/tui/transcript.go — stamp, reset, transcript.now; internal/tui/model.go — runningForms, isStalled, quietClock, throughputSuffix; internal/tui/watch_test.go — stampedWatchFixture, reopenBound, watchedClocks, enterWatchOn; cmd/apogee/wire_session_test.go — runElsewhere; internal/eventjson/journal.go — JournalOptions, record, flushLocked
**Closes:** watch-throughput-watcher-clock
**Tests:**
- Driven (`internal/tuitest` + `internal/stubllm`), `TestE2EWatchThroughputCountsTheJournalWindow` in `cmd/apogee/e2e_watch_binding_test.go`: a helper beside `runElsewhere` holds a record and returns its `*eventjson.Journal` opened with `JournalOptions.Now` on a clock the test sets. The journal is written whole before launch: a prompt, a depth-0 token line stamped 4 s before the newest line, a depth-0 usage with 200 completion tokens stamped newest, no Turn end. The watcher (`--resume <id>`, stub with one `repeat` turn) shows `50 tok/s` on its status line. Trap: a delta's line is stamped when its coalescing window flushes, so write a non-delta line under the earlier stamp before moving the clock. Bite: fails at the header base (a sub-floor window shows no reading).
- Model-stepped `TestWatchStampsAskTheViewsClock` (`watch_test.go`, `stampedWatchFixture`), rows: a 4 s journal window gives `tokPerSec` 50; a 100 ms window gives no reading; the top-level quiet clock is the mapped time of the last thinking/responding line (`isStalled` true at once when that line is older than `StallAfter`); a delegate's `slot.lastEvent` likewise; a folded prompt entry's `at` is the mapped line time; an owner clock 3 h ahead or behind changes none of them.
- `TestWatchOwnerFoldStampsOnTheWallClock`: an owner `eventMsg` folded mid-watch stamps on the wall clock.
**Acceptance:**
- `go vet ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchStampsAskTheViewsClock$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchOwnerFoldStampsOnTheWallClock$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchClockIgnoresOwnerClockOffset$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchTotalCountsFromTheWatchedPrompt$' ./internal/tui/`
- `go test -race -count=1 -run '^TestUsageEventDrivesGaugeAndThroughput$' ./internal/tui/`
- `go test -race -count=1 -run '^TestTranscriptBridgeStampsEveryCommitFromOneClock$' ./internal/tui/`
- `go test -race -count=1 -run '^TestE2EWatchThroughputCountsTheJournalWindow$' ./cmd/apogee/`
- `grep -n 'time\.Now()' internal/tui/activity.go internal/tui/fold.go internal/tui/transcript.go` — every hit is the view clock's own read, the `now`-hook fallback, or carries the comment this item requires
**Commit:** `fix(tui): time a watched run's throughput and quiet clock on the journal's clock`

## 5. The quiet clock, the attempt ring and the queued input live in the view — ✅ DONE (2026-12-01)

NOTES (2026-12-01): consequential edit — internal/tui/engineholds.go: made necessary by Model.quiescent now asking with the whole parked view in place (the engineHolds.quiescent doc named "the parked session's state")
NOTES (2026-12-01): internal/tui/watch.go needed no edit — clearWatchView already builds the watch view with every field zero but binding, and foldForOwner's swap carries the moved fields with the parked view; no comment there put the four fields on the Model.
NOTES (2026-12-01): interjectSeq stays on the Model (as the item says); its doc now says why — a counter parked with the view would mint an id again.
NOTES (2026-12-01): TestE2EWatchLeavesTheParkedQueueAlone launches on e2eWorkspace and runs the watched session (runElsewhere) in that same workspace, since /sessions lists this workspace only; the backspace-in-watch check types a marker key after it and waits for it in the box, so the absence of `held words` is read after the backspace has folded. Bite confirmed: it fails with the item's production files reverted.
NOTES (2026-12-01): TestWatchParksTheSessionOwnedQueuesAndClocks asserts all four empty right after enterWatch, before the first journal read: the watched prompt line moves the watched run's activity to thinking, which stamps the watched view's own quiet clock (expected); the owner-Event check then compares the watched clock before and after the owner's Event.

Depends on item 1.

**What:**
Fix (not a regression: these four have been `Model` fields since watch shipped on 2026-10-17).
**Goal:** `lastEvent`, `attempts`, `pendingInterjections` and `deferredCommands` are fields of `sessionView`: parked with the owner's session, empty in a watch view, back on esc. While watching, the band above the box shows no queued row of the parked session and backspace on an empty box pops none; an owner Event folded mid-watch restamps only the parked view's quiet clock; each session's upstream attempts fill its own ring. Outside a watch nothing changes: a held queue still survives `/clear` and a restore (ADR 0025).
**Approach (assumed at the header base):**
- Move the four field declarations and their docs from `Model` to `sessionView`. The `Model` embeds the view, so every `m.pendingInterjections`-style site reads as it did. `interjectSeq`, `worker` and `wire` stay on the `Model`.
- `seatSession` and `resumeLoaded` write none of the four (no allow-list change in `TestSessionViewHoldsEveryFieldTheBoundariesReset`). `clearWatchView` builds the watch view with all four zero: it carries `binding` only.
- `engineHolds()`'s `hasInterjections` and `hasQueuedCommands` then answer for the view in place; two of the three questions that read them (`canWake`, `canRetryFlush`) are already held by `holdWatching`, the third (`quiescent`) asks of the whole parked view (regression guard), and an owner fold sees the owner's queues, so drains and flushes after esc run as before.
- A composite literal naming a moved field no longer compiles (a promoted field): `grep -n 'Model{[^}]*\(pendingInterjections\|deferredCommands\|attempts\|lastEvent\)' internal/tui/*_test.go` and set the field after construction.
- Prose rule: every comment that puts one of the four fields on the `Model` in any wording — "Model-level", `Model.lastEvent`, "on the Model", "the Model's" — `grep -n "Model.lastEvent\|Model\.attempts\|Model\.pendingInterjections\|Model\.deferredCommands\|on the Model\|the Model's" internal/tui/*.go`, the last two alternatives read against the four names (a hit about another field stays as written).
- CHANGELOG entry (sidecar): **Fixed:** while watching a session, backspace on the empty prompt box no longer pulls a held message or queued command of your own session into it; your queued rows are hidden while you watch and are back after `esc`.

**Regression guard.** `Model.quiescent` (internal/tui/schedule.go) asks its question with the WHOLE parked view in place on its value copy (`m.sessionView = m.watch.parked`), not the parked `state` alone, so a held message or a queued command of the parked session still holds a due Firing back while watching, as schedule.go's doc and the CHANGELOG record on purpose; the item yields to both. Pinned: `TestBackspaceEmptyPopsTheQueuedCommand`, `TestBackspaceEmptyPopsNewestIntoEditor`, `TestBackspaceDoesNotPopADrainedRow`, `TestQueuedCommandRunsAtIdle`, `TestStopRunsTheQueuedCommandAndHoldsTheMessage`, `TestHeldQueueAfterACancelIsNotRetriedAtTheLatchRelease`, `TestEngineHolds_Questions`, `TestWatchGateRefusesEverythingButTheViewVerbs`, `TestWatchIsolatesOwnerEventsInTheParkedSession`, `TestWatchIsolatesAPendingWakeUntilEsc`, `TestAttemptRingKeepsTheLatestRecords`, `TestSeatSessionZeroSeedEmptiesEverySessionField`.
**Files:** internal/tui/sessionview.go; internal/tui/model.go; internal/tui/watch.go; internal/tui/schedule.go; internal/tui/doc.go; internal/tui/activity.go; internal/tui/command.go; internal/tui/worker.go; internal/tui/interject.go; internal/tui/activity_test.go; internal/tui/interject_test.go; internal/tui/watch_test.go; internal/tui/sessionview_test.go; cmd/apogee/e2e_watch_binding_test.go
**Read first:** internal/tui/sessionview.go — sessionView, seatSession; internal/tui/model.go — Model (the four field docs), submit, handleKey (backspace arm), quietClock; internal/tui/watch.go — clearWatchView, startWatch, foldForOwner, leaveWatch; internal/tui/schedule.go — quiescent, reportActivity; internal/tui/engineholds.go — Model.engineHolds, engineHolds.quiescent; internal/tui/interject.go — popInterjection, popDeferredCommand, stagedRowCount; internal/tui/inspector.go — foldAttempt; cmd/apogee/wire_session_test.go — runElsewhere
**Tests:**
- Driven (`internal/tuitest` + `internal/stubllm`), `TestE2EWatchLeavesTheParkedQueueAlone`: a stub turn that hangs; a prompt; `held words` ⏎ (a staged row); esc twice (the stop holds the row); `/sessions` and ⏎ on the `● live` row of a session `runElsewhere` holds in the same home; wait for `watching <title>`. Then: the band row is not in the frame; backspace leaves the box without `held words`; esc; the band row is back; backspace now lifts `held words` into the box. Waits per `docs/design/test-drivers.md` §Waiting. Bite: fails at the header base.
- Model-stepped `TestWatchParksTheSessionOwnedQueuesAndClocks` (`watch_test.go`): owner seeds for all four; in the watch all four read empty and `m.watch.parked` holds the seeds; backspace on the empty box changes neither; an owner `eventMsg` through `Update` advances `m.watch.parked.lastEvent` only; a journal `UpstreamAttemptEvent` lands in the watched ring only and an owner one in the parked ring only; a held row plus a watch gives `quiescent()` false; esc brings all four back.
- `TestSessionViewBindingFollowsTheSwap` gains a row: `stagedRowCount()` follows the view in place. `TestSeatSessionLeavesTheBindingAlone` gains: a held row survives a zero seed.
**Acceptance:**
- `go vet ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchParksTheSessionOwnedQueuesAndClocks$' ./internal/tui/`
- `go test -race -count=1 -run '^TestSessionViewBindingFollowsTheSwap$' ./internal/tui/`
- `go test -race -count=1 -run '^TestSeatSessionLeavesTheBindingAlone$' ./internal/tui/`
- `go test -race -count=1 -run '^TestBackspaceEmptyPopsNewestIntoEditor$' ./internal/tui/`
- `go test -race -count=1 -run '^TestStopRunsTheQueuedCommandAndHoldsTheMessage$' ./internal/tui/`
- `go test -race -count=1 -run '^TestEngineHolds_Questions$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchIsolatesOwnerEventsInTheParkedSession$' ./internal/tui/`
- `go test -race -count=1 -run '^TestSessionViewHoldsEveryFieldTheBoundariesReset$' ./internal/tui/`
- `go test -race -count=1 -run '^TestE2EWatchLeavesTheParkedQueueAlone$' ./cmd/apogee/`
**Commit:** `fix(tui): park the quiet clock, the attempt ring and the queued input with the session view`

## 6. Every refused act asks one read-only question — ✅ DONE (2026-12-01)

NOTES (2026-12-01): the two esc tests (askKey, approvalKey) are deleted, with TestPromptKeyClaimIsSoftModal's synthetic watching case, on this proof of unreachability: the only writers of stateAwaitingApproval/stateAwaitingAsk are foldApprovalRequest and foldAskRequest; their Msg callers (approvalReqMsg, askReqMsg in Model.fold) are watchRouteHeld, so they never fold with the watch view in place; their other caller, openWorkflowPrompt, runs only from offerWaitingPrompt and answerShownWorkflow, both behind canWake, whose holdsBlockingResume includes holdWatching (true inside an owner fold too); finishWorker writes only stateIdle/stateErrored; and the watch view's own state is written only by clearWatchView/watchIdle (idle) and markRunning (running), a watch starting only at idle (canWatch). The doc comments in ask.go, approval.go and handleKey's esc arm now say no decision pane stands in a watch.
NOTES (2026-12-01): TestEngineHolds_Questions had no watching row; it gains the fetchesGit (canFetchGit) column on every row and a "watching" row (no deferred run, resume, wake, open-wake, tool swap or git fetch; quiescent still yes, asked of the parked view).
NOTES (2026-12-01): the run view's ctrl+x now hands its viewed head (zero at a stage level) straight to stopRun, which asks watchRefusal() first and returns (Model, tea.Cmd); the navigation ctrl+x arm returns what stopRun answers. TestWatchRefusalAnswersEveryDoor seats the stage level in a real watch by emitting the workflow phase events through the watched journal.

Depends on items 3 and 5.

**What:**
**Goal:** While watching, every human act that would reach the engine, the session or the host asks one named question, `watchRefusal()`, which answers the refusal flash and whether it refuses; the automatic git fetch is held by an engine-hold question that includes `holdWatching`. Outside `watch.go`, production code tests `m.watch.isActive` only where the read is about the watch itself. Which acts are refused, and with which flash, is unchanged.
**Approach (assumed at the header base):**
- `watch.go`: `func (m Model) watchRefusal() (flash string, refused bool)` answers `watchRefusedFlash, true` while a watch is active. `watchRefuses` asks it for its "not watching" half and keeps the `watchVerbs`/`isWatchPanelWidth` allow-list as it is; `refuseWatchInput` flashes its string.
- Doors, each replacing its own test of the watch: `queueCommand` (watching: the line goes to `runCommand`, whose gate refuses or runs it; nothing is queued); `acceptPicker`; the `shift+tab` arm of `handleKey`; `openGitActions`; `panelTargetLive` and `followPanelTarget` (pin).
- The one stop door: `stopRun` asks the question before it looks at the head and returns `(Model, tea.Cmd)`; `navMode`'s `ctrl+x` on a run row and the run view's `ctrl+x` both return what it answers. A watched run view therefore flashes with or without a run to stop, as now.
- `engineholds.go`: `canFetchGit()` (`!h.holding(holdWatching)`), documented beside the other questions; `gitFetchWanted` asks it in place of its watch term.
- The two esc tests (`askKey`, `approvalKey`): delete both, with `TestPromptKeyClaimIsSoftModal`'s synthetic watching case, only if unreachable is shown — every writer of `stateAwaitingApproval`/`stateAwaitingAsk` (`grep -n 'stateAwaiting\(Approval\|Ask\)' internal/tui/*.go`) runs from a `watchRouteHeld` Msg or inside an owner fold, never with the watch view in place — and record that proof as a dated NOTES line. Otherwise both sites ask `watchRefusal()` and the case stays.
- Reads of the watch that stay: `Update`'s door, `handleKey`'s esc, `footerToned`, `footerLeftText`'s marker, `legend`, `quiescent`, `foldGitStatusTick`, `noteGitRefusal`, `engineHoldSources`.

**Regression guard.** Pinned: `TestWatchGateRefusesEverythingButTheViewVerbs`, `TestWatchIsolatesTheEngineSetters`, `TestWatchRefusesTheStopKeyInRunViewsAndTheBlockCursor`, `TestNavModeCtrlXInWatchModeRefused`, `TestNavModeCtrlXStopsPanelSubAgent`, `TestSidePanelPinClickRefusedInWatchMode`, `TestSidePanelPinTogglesAndWritesBack`, `TestWatchRefusesTheGitActionsPicker`, `TestWatchReadsGitInTheWatchedWorkspace`, `TestGitStatusFetchNeedsThePrefAndAnUpstream`, `TestWatchIsolatesHoldsTheOwnersSurfacesUntilEsc`, `TestPromptKeyClaimIsSoftModal`, `TestEngineHolds_Questions`.
**Files:** internal/tui/watch.go; internal/tui/engineholds.go; internal/tui/commandrun.go; internal/tui/picker.go; internal/tui/runview.go; internal/tui/navmode.go; internal/tui/model.go; internal/tui/gitactions.go; internal/tui/gitstatus.go; internal/tui/sidepanel.go; internal/tui/ask.go; internal/tui/approval.go; internal/tui/watch_test.go; internal/tui/engineholds_test.go; internal/tui/keyclaim_test.go
**Read first:** internal/tui/watch.go — watchRefuses, refuseWatchInput, watchRefusedFlash; internal/tui/runview.go — runViewKey, stopRun, legend; internal/tui/navmode.go — navigation.key (ctrl+x arm); internal/tui/commandrun.go — queueCommand, runCommand; internal/tui/picker.go — acceptPicker; internal/tui/sidepanel.go — followPanelTarget, panelTargetLive; internal/tui/gitstatus.go — gitFetchWanted, foldGitStatusTick, noteGitRefusal; internal/tui/engineholds_test.go — TestEngineHolds_Questions, engineAnswers, atRest
**Tests:**
- `TestWatchRefusalAnswersEveryDoor` (`watch_test.go`): not watching, `watchRefusal()` refuses nothing; watching, each door flashes exactly its string — `shift+tab`, ⏎ on a hand-opened picker, `ctrl+x` in a run view with a head and at a stage level with none, `ctrl+x` on a run row, a footer git click, a pin click, and an idle-only verb sent while the watched run shows running (refused, nothing queued).
- `TestEngineHolds_Questions` gains the `canFetchGit` rows.
**Acceptance:**
- `go vet ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchRefusalAnswersEveryDoor$' ./internal/tui/`
- `go test -race -count=1 -run '^TestEngineHolds_Questions$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchGateRefusesEverythingButTheViewVerbs$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchIsolatesTheEngineSetters$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchRefusesTheStopKeyInRunViewsAndTheBlockCursor$' ./internal/tui/`
- `go test -race -count=1 -run '^TestSidePanelPinClickRefusedInWatchMode$' ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchReadsGitInTheWatchedWorkspace$' ./internal/tui/`
- `go test -race -count=1 -run '^TestPromptKeyClaimIsSoftModal$' ./internal/tui/`
- `grep -n 'm\.watch\.isActive' internal/tui/*.go | grep -v '_test.go' | grep -v 'internal/tui/watch.go:'` lists only the nine reads named above (`model.go` ×4, `runview.go`, `schedule.go`, `gitstatus.go` ×2, `engineholds.go`)
- `grep -n 'watchRefusedFlash' internal/tui/*.go | grep -v '_test.go' | grep -v 'internal/tui/watch.go:'` prints nothing
**Commit:** `refactor(tui): ask one read-only question at every door a watch refuses`

## 7. A sweep proves no command or picker reaches a host while watching — ✅ DONE (2026-12-01)

NOTES (2026-12-01): bite results — with acceptPicker's watchRefusal() check removed, the sweep fails naming seams on seven picker kinds (ServerHost.RecordChoice, LauncherHost.Load, Scheduler.Add, Scheduler.Stop, ConfigHost.MigrateKey, DelegationHost.Retarget+RecordChoice, ConfigHost.AdoptRules) and the fork kind's act panics on the watch's nil session host (reported by name); with watchRefuses made to answer false it fails naming verbs (/color-scheme, /model, /panel off, /schedule-stop, /server, /stop-server, /sub-agents-server, /unload-model). The tree was restored after each; no production code changed.
NOTES (2026-12-01): the recorders wrap the existing fakes in the new file alone (a named inner seam, not an embedded one, so a method added to an interface fails the build there); none of the other listed test files needed an edit.
NOTES (2026-12-01): /panel sends three argument lines, not one — `width 40` and `width reset` (each must log exactly its SettingsHost Write/Reset of ui.side-panel.width) and `off` (refused); the dropdown accept is swept at idle and while running, as the typed line is.
NOTES (2026-12-01): an act's Cmds run concurrently on their own goroutines and their Msgs are dropped (ticks not followed), every act's Cmds launched before one shared testtime budget is waited on, so the flash's 2 s tick is paid once rather than per act; an act that panics fails by name with what it logged (sweepStep) so it cannot hide the other rows' reaches.

Depends on item 6.

**What:**
A test-only item. It pins Q7's claim over the two tables every verb and every picker kind is registered in, so a new row is covered the day it is added.

**Regression guard.** The sweep's log counts ACTS only — the reads a pane makes to list its own rows (the per-draw reads: `ServerHost.List`/`Acts`, `DelegationHost.Targets`, `Scheduler.List`, `LauncherHost.Enabled`/`Acts`, `SettingsHost.Rows`) are named in the test, each with its reason, and not counted, and every other call fails the row (OQ-3). Each picker kind has one row seated before ⏎, the dropdown's splice of a `takesArgs` row is a third allowed outcome, the fixture seats effort support, and the second bite turns `watchRefuses` off, not `runCommand`'s gate (Tests).

**Tests:** `TestWatchReachesNoHostThroughAnyCommandOrPicker` in a new `internal/tui/watch_sweep_test.go`, Model-stepped against recording host fakes:
- The fixture is a watching `Model` whose nine seams record every act into one log: `Options.Server`, `Launcher`, `Config`, `Settings`, `GitActions`, `Schedules`, `Delegation`, and the parked engine and session host. Build on the existing fakes (`fakeServerHost`, `fakeLauncherHost`, `fakeConfigHost`, `fakeSettingsHost`, `fakeGitActionsHost`, `fakeScheduler`, `fakeDelegationHost`, `fakeEngine`, `fakeSessionHost`); a seam method that would not show in the log is wrapped so it does. The reads a pane makes on every draw to list its own rows are not acts: one table in the test names each with its reason — `ServerHost.List` and `Acts`, `DelegationHost.Targets`, `Scheduler.List`, `LauncherHost.Enabled` and `Acts`, `SettingsHost.Rows` — and they are not counted; any other call fails the row. The fixture seats effort support, so the dropdown offers `/effort`.
- Rows from `commandSpecs`: each row's bare `/name` typed and sent with the watched run idle, sent again with it running, and taken through the dropdown's accept (`acceptAutocomplete`). Each `takesArgs` row also sends one argument line from a table in the test; a `takesArgs` row with no entry fails the test by name.
- Rows from `pickerOfferings`: each kind opened by hand over the watch with one row seated (`pickerGitBranch` with branches seated) and answered with ⏎; an empty list swallows ⏎ with no flash, so a kind with no row would prove nothing.
- After each act, with every Cmd it returned run (ticks not followed), the log is empty, and the act either ran a `watchVerbs` verb or flashed `watchRefusal()`'s string. A third outcome is allowed for the dropdown's accept alone: a `takesArgs` row without `runsBareAtAccept` is spliced before any gate, so the draft holds the spliced `/verb`, the log is empty and nothing ran. The one exception: `/panel width <n>` and `/panel width reset` log exactly the Settings write or reset of `ui.side-panel.width`. The section fold's write stays pinned by its own side-panel test.
- A reach the sweep finds is a defect in an item 6 door: the run stops and reports it. It is never allow-listed here.

Bite: with `acceptPicker`'s refusal removed in the working tree the sweep fails naming a seam; with `watchRefuses` made to answer false it fails naming a verb (removing `runCommand`'s gate alone bites nothing: every sweep act meets `watchRefuses` in its caller first). Restore the tree and record both results as a NOTES line. No production code changes in this item.
**Files:** internal/tui/watch_sweep_test.go; internal/tui/seam_test.go; internal/tui/picker_test.go; internal/tui/actuation_test.go; internal/tui/keymigration_test.go; internal/tui/settings_test.go; internal/tui/gitactions_test.go; internal/tui/schedule_test.go
**Read first:** internal/tui/command.go — commandSpecs, commandSpec; internal/tui/picker.go — pickerOfferings, pickerKey, acceptPicker, pickerOfferingRows, servers, subAgentsTargets; internal/tui/autocomplete.go — acceptAutocomplete, commandSuggestions; internal/tui/interject.go — sendAtIdle, stageWhileRunning, stageCommand; internal/tui/watch.go — watchRefuses, isWatchPanelWidth, inertEngine; internal/tui/listsurface.go — listCursor.key; internal/tui/watch_test.go — newWatchFixture, enterWatchOn, pollWatch; internal/tui/picker_test.go — fakeServerHost, fakeDelegationHost
**Acceptance:**
- `go vet ./internal/tui/`
- `go test -race -count=1 -run '^TestWatchReachesNoHostThroughAnyCommandOrPicker$' ./internal/tui/`
- `go test -race -count=1 -run '^TestEveryCommandRowRuns$' ./internal/tui/`
**Commit:** `test(tui): sweep every command and picker for a host reach while watching`

## 8. The records say what the code now does — ✅ DONE (2026-12-01)

NOTES (2026-12-01): CLOSES names watch-view-binding, the plan header's **Closes:** issue, since this last item completes the plan's Goal; item 8 has no **Closes:** line of its own — drop it if the closeout collects the header's issue itself.
NOTES (2026-12-01): the amendment states OQ-2 as "unchanged" (a watch restamps the top-level quiet clock only when an activity moves to thinking or responding), so layout.md says the `quiet` silence counts "from the journal line that last restamped it" rather than from the engine's last line; the ask/approval esc arms are recorded as deleted (item 6's NOTES), not as asking the question.
NOTES (2026-12-01): the prose-rule sweep also grepped the live docs for the nine deleted `watchState` fields (window, model, gitSnap, hasGitSnap, gitRefusal, workdir, anchorLine, anchorLocal, lineAt) and the four moved Model fields; nothing matched, so no other live document needed an edit.

Depends on items 1–7.

**What:**
**Goal:** ADR 0103 carries a dated amendment for the clock rule, the view's binding and the reopened 2026-11-02 calls, named on the record's Status line and in its reading order; the glossary Note `watch-mode`, `layout.md` and the sessions manual describe the view's binding, the clock rule and the one read-only question as the code has them. No live document names a symbol this plan deleted.
**Approach (assumed at the header base):**
- New Note: `capcom know add --id adr-0103-amend-1201 --parent adr-0103 --title "ADR 0103 amendment of 2026-12-01: the session view carries its binding and clock, and watching is one question" --body-file -`. Its body states: it qualifies decision 5 and D5/D6/D7 hold; the clock rule in Q6's words; what the view now holds (Q2, Q8) and the override posture (Q5); the seating rule (Q9); the footer is unchanged (Q3); the one question and the sweep test (Q7); the two 2026-11-02 calls it reopens, why (the header's numbers), and the two it keeps; OQ-1, OQ-2 and OQ-3 as they were decided.
- `.capcom/knowledge/decisions/adr-0103.md`: the Status line names `adr-0103-amend-1201` and what it qualifies; the reading-order sentence ends with it.
- Glossary Note `watch-mode`, its "In code" paragraph: a fact that says whose session the view shows belongs in the view's binding group, which `seatSession` leaves alone, a watch seats whole and `clearWatchView` carries; session-owned state belongs in `sessionView`; a stamp of when something happened in the session asks the view's clock; a new human act that reaches the engine, the session or the host asks `watchRefusal()` and is covered by `TestWatchReachesNoHostThroughAnyCommandOrPicker`. The three existing guard names stay. Dated, citing this plan.
- `layout.md`, the status-line paragraph ending "both can run a little behind the owner's": the tok/s window and the `quiet` qualifier are measured between the journal's own stamps too. "While you watch" keeps its footer rule and gains one sentence: the staged band shows none of your own queued rows while you watch. `docs/manual/sessions.md` §Watching a live session gains the same two facts in user words.
- Prose rule: no live document (`layout.md`, `docs/layout/`, `docs/manual/`, `docs/design/` outside `archived/`, glossary Notes) names `watchedWorkspace`, `activityNow`, `foldEventAgainst`, or a deleted `watchState` field; historical records stay as written.

**Regression guard.** `capcom know show "ADR 0103"` prints only the record, so an amendment its Status line and reading order do not name is never read. The public docs' pinned counts (tools, Floor guards, Moments) are not touched.
**Files:** .capcom/knowledge/decisions/adr-0103.md; .capcom/knowledge/decisions/adr-0103/adr-0103-amend-1201.md; .capcom/knowledge/glossary/glossary-identity/watch-mode.md; layout.md; docs/manual/sessions.md
**Read first:** .capcom/knowledge/decisions/adr-0103.md — Status line, reading-order sentence; .capcom/knowledge/decisions/adr-0103/adr-0103-amend-1102.md — the amendment shape to follow; .capcom/knowledge/glossary/glossary-identity/watch-mode.md — "In code" paragraph; layout.md — the paragraph ending "both can run a little behind the owner's", "While you watch"; docs/manual/sessions.md — §Watching a live session
**Tests:** none (prose).
**Acceptance:**
- `capcom check`
- `capcom know show "ADR 0103" | grep -c 'adr-0103-amend-1201'` prints 2 or more
- `capcom know show adr-0103-amend-1201` prints the Note
- `capcom know show "Watch mode" | grep -c 'watchRefusal'` prints 1 or more
- `grep -rn 'watchedWorkspace\|activityNow\|foldEventAgainst' layout.md docs/layout docs/manual .capcom/knowledge/glossary` prints nothing
- `git show --stat --format= HEAD -- layout.md docs/manual/sessions.md` lists both files
**Commit:** `docs: record the view's binding, the clock rule and the one read-only question`
