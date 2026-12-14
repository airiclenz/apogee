# Snapshot size bound and footer server click — plan

**Goal:** The undo snapshot leaves out files over 64 MiB, names them to the user, shows a slow capture as a snapshot (not a hung call), and leaves no git temp packs behind. Separately, a click on the footer's host segment opens the bare `/server` picker.
**Date:** 2026-12-14
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** 0861fcf19

**Sources:**
- `.capcom/issues/snapshot-unbounded-workspace.md`, `.capcom/issues/footer-server-click.md`
- ADR 0074 (`capcom know show adr-0074 --with-children`), `adr-0051-amend-1128`, `adr-0056-amend-1128`, ADR 0031 (wire-silent engine)
- `docs/plans/archived/2026-12-09 - 01 - skill-folders-and-footer-model-click-plan.md` items 4–6 (the footer-click pattern)

**Ratified design calls** (owner, 2026-12-14):
- **Size bound:** 64 MiB, the same bound as `security`'s capped read (`maxSafeReadBytes`); one number for "apogee keeps no copy". No config key.
- **Over-bound files:** skipped per file and recorded as capture residue (ADR 0074 D12); the rest of the tree stays covered. No total-size cap and no time cap.
- **esc:** esc twice stops the run, as today; no snapshot-only cancel. A cancelled pre-capture emits no `undo` error and the tool call does not run.
- **Notice:** a new observation-only snapshot event rendered by every Driver (TUI note, headless narration, daemon log, session record, JSON). "Capturing" appears only after a ~2 s grace (a notice delay, never a deadline); skipped paths are named once per session per newly skipped path.
- **Server click live:** exactly when bare `/server` would open its picker (`serverActs().CanSwitch && len(servers()) > 0`), one server included; otherwise no target.

**Standing requirements:**
- skills: coding-standards
- Tests that need a model script `internal/stubllm` (never an `httptest` upstream); TUI claims go through `internal/tuitest`; durations through `internal/testtime`.
- Pi box: run tests only narrowed to one package and one `-run` pattern with `GOMEMLIMIT=2GiB`; never two test runs at once.
- Bubble Tea v2: keys are `tea.KeyPressMsg` matched on `msg.String()`.
- Capture cost: items 1 and 3 add one non-hashing pass per capture (an ls-files listing plus Lstat, and a temp-file glob in the store); neither hashes or reads file content, and neither adds a time limit — the pre-walk runs under the existing work-tree backstop (s.workBound).

**Out of scope:**
- `delete_file` / `move_file` / `copy_file` reading an unbounded file into memory for their pre-image.
- `init --template=` for the store (an operator's `init.templateDir` reaching the store's `info/exclude`) — report, do not fix.
- A snapshot-only cancel key; a config key for the bound.

**Regression check (2026-12-14, 0861fcf19):**
- 1: recast (writer's decision: `journalSource.Capture` and `undo.Snapshotter` keep their signatures until item 2); guards folded (Lstat error, `safeio_test.go`, blob-absent test, cross-bound residue admitted, pre-walk bound and test).
- 2: recast (writer's decision: `Journal.Close` returns its newly skipped paths; told = returned); guards folded (test call sites and vet, per-Journal told set, Files).
- 3: guard folded (exported age or cutoff, glob-only sweep on the start and capture paths).
- 4: guard folded (Driver-neutral Notice, elapsed field, `Bound`/`ToolCallID` members, count sites, headless JSON test); ADR 0075 decision 4's count of thirty-one (adr-0075-amend-1124) superseded by adr-0075-amend-1214.
- 5: guard folded (escape-strip in every sink, daemon verb and test, headless.md/daemon.md).
- 6: recast (writer's decision: `closeUndoGroup` names close-time skips); guards folded (`captured` only on success, one announcing call, race-safe sink, `notRunCancelledContent`); the dispatch.go "call proceeds" comment superseded for the Turn's cancel.
- 7: guard folded (in-package e2e harness, approval, `TestE2EUndoSnapshot` names).
- 8: guard folded (doc rule with grep, README.md, literal-pinned note test, cross-bound admission from item 1).
- 9: guard folded (writer's decision: busy-note wording byte-identical; span before `wired`; widened comment grep, model.go).
- 10: guard folded (listing asserted by the picker's `· current` cell).
- 1 (second round): writer's decision applied (Goal/Approach and the capture-cost bullet agree with the guard: `journalSource.Capture` and `undo.Snapshotter` keep their signatures until item 2); guards folded (wedged-add test answers the `ls-files` pre-walk, package-comment residue rule with grep, `doc.go`).
- 2 (second round): writer's decision applied (Goal and Approach agree with the guard: per-Journal told set, no rotation; `treesnapshot.go`/`treesnapshot_test.go` dropped).
- 6 (second round): writer's decision applied (Goal: `captured` only when the capture succeeded); guard folded (one announcing call through a shared announce lock in `sharedHandles`, tested through a parent and a delegated child).

## 1. Snapshot store leaves out files over the bound — ✅ DONE (2026-12-14)

NOTES (2026-12-14): `maxSafeReadBytes` renamed to the exported `security.MaxSafeReadBytes` (no separate snapshot constant); its doc now names the snapshot store as its second user.
NOTES (2026-12-14): the pre-walk drops every over-bound path from the persistent index with `rm --cached --ignore-unmatch` (only when there are any), rather than first working out which ones were indexed; it clears a stale index.lock before that rm, as the add already does. `dropFromIndex`'s pathspec-file writing was extracted into `writePathspecFile`, shared with the add's exclusion file (`exclude-` prefix in the store dir).
NOTES (2026-12-14): internal/snapshot/journal_test.go needed no change (no test there calls `Store.Capture` directly); it is not in FILES.
NOTES (2026-12-14): CLOSES names snapshot-unbounded-workspace although items 2–8 carry the rest of its fix (journal naming, temp packs, the notice); the closeout should close it only once those land.

**What:** Recast at the regression check (2026-12-14). fix for `snapshot-unbounded-workspace` (a capture copies every workspace file whatever its size).
**Regression guard.** Item 1 leaves the signatures of `journalSource.Capture` (`internal/snapshot/journal.go`) and `undo.Snapshotter` unchanged — `journalSource` keeps returning only the tree and drops the skipped list until item 2; only item 2 changes those signatures. An `os.Lstat` error in the pre-walk (a deleted indexed file, an entry under an unopenable dir) means "not over the bound": the path is left to `add`, which settles it through `captureFresh`/`settleWarnings`; it never fails the capture. The pre-walk runs through `streamWith` with `s.workBound`, the same backstop every work-tree run takes, and `TestStoreBoundsEachRunByItsWork` gains `"ls-files": workTreeBackstop`. A file that crosses the bound in either direction during an exchange is residue and is not reverted (item 8 states it). The `Store.Capture` doc "one complete image of the workspace as it stands" (store.go) is superseded: reword it to name the size residue, as is every package comment that lists the capture's residue or calls the image whole or complete (`grep -n -i 'whole work-tree\|residue\|complete image' internal/snapshot/*.go`, `internal/snapshot/doc.go` included). `TestCaptureEndsAWedgedAddAtTheBackstop`'s play answers the `ls-files` pre-walk itself (handled, empty success), so only the replaced add meets the scaled-down backstop.
**Goal:** `Store.Capture` never stages a regular file whose apparent size exceeds the shared 64 MiB bound; every such path is absent from the captured tree, recorded as residue so `Diff` leaves it out, and returned to the caller as the capture's skipped list. A path captured earlier while small and now over the bound is dropped from the store's index, not frozen at its old content. Files at or under the bound are captured exactly as before.
**Approach (assumed at the header base):** export the bound from `internal/security` (`maxSafeReadBytes` → an exported constant, or a snapshot constant plus an equality test). In `stageAndWrite`, pre-walk with `git -c core.excludesFile= ls-files -z --others --cached --exclude-standard` under the store env; `os.Lstat` each path (a symlink is never followed) and collect regular files over the bound. Run `add -A` with `--pathspec-from-file` + `--pathspec-file-nul` holding `.` and one `:(exclude,literal)<path>` per over-bound path (never `--literal-pathspecs`); pass the same set to `captureFresh`'s add; route already-indexed over-bound paths through `dropFromIndex`; record them via `recordUnread`. `Store.Capture` returns the skipped list; `journalSource.Capture` (`internal/snapshot/journal.go`) drops it and keeps its signature, as does `undo.Snapshotter` — item 2 changes both.
**Files:** internal/security/safeio.go; internal/security/safeio_test.go; internal/snapshot/store.go; internal/snapshot/store_test.go; internal/snapshot/doc.go; internal/snapshot/journal.go; internal/snapshot/journal_test.go
**Read first:** internal/snapshot/store.go — Store.Capture, stageAndWrite, captureFresh, dropFromIndex, recordUnread; internal/snapshot/store_test.go — TestStoreBoundsEachRunByItsWork, TestCaptureEndsAWedgedAddAtTheBackstop; internal/security/safeio.go — maxSafeReadBytes
**Tests:** real-git store tests: a sparse file (`f.Truncate(64<<20+1)`) is absent from the tree and its blob is absent (`ls-files -s`/`ListBlobs` lacks the path; `cat-file -e` of the zero-filled blob's id fails) — never an `objects/pack`-empty check, which git's loose objects pass today; a file at exactly the bound is captured; a file that grows past the bound between captures leaves the index; a symlink to a sparse file is captured as a link; `Diff` omits the skipped path; the existing `TestCaptureIgnoresTheOperatorsGlobalExcludesFile`, `TestDiffLeavesOutAPathEitherCaptureCouldNotRead` and `TestCaptureLeavesOutTheStaleEntriesOfADirectoryItCouldNotOpen` still pass; `TestStoreBoundsEachRunByItsWork` checks the `ls-files` bound; `TestCaptureEndsAWedgedAddAtTheBackstop` answers the pre-walk in its play and still counts one add; `safeio_test.go` follows any rename of `maxSafeReadBytes`.
**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/snapshot/`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/security/`
**Commit:** `fix(snapshot): leave files over 64 MiB out of the undo snapshot`

## 2. Undo journal reports newly skipped paths — ✅ DONE (2026-12-14)

NOTES (2026-12-14): re-derived from the assumption that the per-Journal told set lives in internal/undo/snapshot.go — the `Journal` struct is declared in internal/undo/journal.go, so the `told` field is added there; the logic (`newlySkipped`) stays in snapshot.go.
NOTES (2026-12-14): `Snapshotter.Capture` gains an extra return (`tree string, skipped []string, err error`), mirroring `snapshot.Store.Capture`, rather than a result struct.
NOTES (2026-12-14): `Journal.Close` returns its newly skipped paths whenever its closing capture succeeded, even alongside an error from the later diff/blob read/save, because those paths are already marked told; item 6's `closeUndoGroup` must name them on its error path too.
NOTES (2026-12-14): the told set is not persisted, so a process that reopens a saved session's index (`undo.Load`) names its skipped paths again — per Journal, as the plan's guard states.

Depends on item 1.
**What:** Recast at the regression check (2026-12-14). **Goal:** `undo.Snapshotter.Capture` returns the capture's skipped paths alongside its tree, and `Journal.MarkPre` returns the paths not yet reported in this session (a per-Journal told set; a new session opens a new Journal), so a caller can name each skipped path once. A cancelled or failed capture reports none.
**Approach (assumed at the header base):** extend the `Snapshotter` interface in `internal/undo/snapshot.go` (a result struct or an extra return), adapt `journalSource` and every fake (`internal/undo/snapshot_test.go`, `internal/undo/persist_test.go`, `internal/agent/undo_group_test.go`); `MarkPre`'s new return is ignored at the `dispatch.go` call site until item 6. Post captures (`Journal.Close`) feed the same told set.
**Regression guard.** The told set marks only paths actually returned to a caller. `Journal.Close` (the post capture) also returns its newly skipped paths, so a file the call grew past 64 MiB is reported by the Exchange's close, not silently marked told. The told set is per Journal (`undo.Journal` has no session id or rotation; a new session id opens a new Journal). `internal/agent/treesnapshot.go` implements no `Snapshotter`: it is not touched. `MarkPre`'s and `Close`'s new returns break their test call sites (`cmd/apogee/undo_test.go`, `internal/snapshot/journal_test.go`), which follow; `agent.go`'s `Close` caller ignores the return until item 6.
**Files:** internal/undo/snapshot.go; internal/undo/snapshot_test.go; internal/undo/persist_test.go; internal/snapshot/journal.go; internal/snapshot/journal_test.go; internal/agent/undo_group_test.go; internal/agent/dispatch.go; internal/agent/agent.go; cmd/apogee/undo_test.go
**Read first:** internal/undo/snapshot.go — Snapshotter, Journal.MarkPre, Journal.Close; internal/snapshot/journal.go — journalSource.Capture; internal/undo/snapshot_test.go — fakeSnapshotter; internal/agent/undo_group_test.go — failingSnapshotter; internal/agent/agent.go — closeUndoGroup; internal/agent/dispatch.go — executeToolDemotable
**Tests:** `MarkPre` returns a skipped path once, then not again on the same Journal; again on a fresh Journal over the same snapshotter; nothing after a cancelled capture; a path first skipped at `Close` is returned by that `Close` once and not again by the next `MarkPre`.
**Acceptance:**
- `go build ./...`
- `go vet ./cmd/apogee/ ./internal/snapshot/`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/undo/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Undo|Snapshot|TreeSnapshot' ./internal/agent/`
**Commit:** `feat(undo): report the paths a capture left out, once per session`

## 3. Interrupted captures leave no git temp files — ✅ DONE (2026-12-14)

NOTES (2026-12-14): took the guard's first option: exported `snapshot.StaleTempAge` (workTreeBackstop + 1 h) and `RemoveStaleTemp(dir, cutoff time.Time)`; gcSnapshotDirs passes `now.Add(-snapshot.StaleTempAge)` and runs it on every store it keeps, the kept ids included.
NOTES (2026-12-14): the boot sweep and the pre-add clean read only `objects/pack` (prefix `tmp_`, which covers tmp_pack_/tmp_idx_/tmp_rev_) and `objects` (prefix `tmp_objdir`); the fan-out `objects/??/tmp_obj_*` is scanned only after an interrupted add or write-tree (per the regression guard), so a loose-object temp left by a capture killed with its process stays until that store's next interrupted run.
NOTES (2026-12-14): matching is by name prefix over os.ReadDir, not filepath.Glob, so glob characters in the store's own path (the home directory) cannot act as wildcards; the capture-path cleans are best-effort (`_ =`, commented), since a leftover temp file costs disk, never the image.
NOTES (2026-12-14): also cleans after an interrupted `write-tree` (it writes loose tree objects too), beyond the goal's "after an add".
NOTES (2026-12-14): gcSnapshotDirs' per-store age rules moved into a helper `unreachableSnapshotDir` (unchanged logic) so the loop can fall through to the temp sweep for every kept store.
NOTES (2026-12-14): consequential edit — internal/snapshot/doc.go: made necessary by the new exported RemoveStaleTemp in store.go's surface list.

**What:** fix for `snapshot-unbounded-workspace` (a killed capture leaves `objects/pack/tmp_pack_*` that nothing removes).
**Goal:** a capture removes the store's git temp files (`objects/pack/tmp_pack_*`, `objects/pack/tmp_idx_*`, `objects/??/tmp_obj_*`, `objects/tmp_objdir*`) before it starts and after an add that ended by cancel or backstop; the boot sweep of snapshot stores removes such files older than the work-tree backstop plus a margin from every store, live ones included, and never a younger one.
**Approach (assumed at the header base):** captures never overlap within a store (`Journal.mu` plus one process per session via `session.Store.Hold`), the same invariant `removeStaleLock` relies on, so `stageAndWrite` cleans beside `removeStaleLock` and after `ErrIncomplete`/ctx errors. Export `snapshot.RemoveStaleTemp(dir string, olderThan time.Duration)`; `gcSnapshotDirs` (`cmd/apogee/wire.go`) calls it with `workTreeBackstop` + margin, because other processes may be capturing into their own stores.
**Regression guard.** `workTreeBackstop` is unexported and `gcSnapshotDirs` is `now`-injected: export the age from `snapshot` (e.g. `snapshot.StaleTempAge`, the backstop plus the margin) or make `RemoveStaleTemp` take a cutoff `time.Time`, and `gcSnapshotDirs` passes its own `now`. Before a capture and at boot (`gcSnapshotDirs` runs synchronously on every Driver's start), glob only `objects/pack/tmp_*` and `objects/tmp_objdir*`; scan the fan-out `objects/??/tmp_obj_*` only after a cancelled or backstopped add, or run the boot temp sweep off the start path (best-effort).
**Files:** internal/snapshot/store.go; internal/snapshot/store_test.go; cmd/apogee/wire.go; cmd/apogee/wire_session_test.go
**Read first:** internal/snapshot/store.go — stageAndWrite, removeStaleLock, workTreeBackstop, Store; cmd/apogee/wire.go — gcSnapshotDirs, snapshotOrphanMaxAge; cmd/apogee/driverhost.go — openStore; cmd/apogee/wire_session_test.go — TestGCSnapshotDirsSweepsWhatNothingCanReach, snapshotDirAt
**Tests:** a planted `tmp_pack_x` is gone after the next capture; a capture ended by ctx cancel leaves none (a fan-out `tmp_obj_*` included); the sweep removes an old temp file and keeps a fresh one (mtimes set with `os.Chtimes` relative to the `now` the sweep is given).
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/snapshot/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestGCSnapshotDirs' ./cmd/apogee/`
**Commit:** `fix(snapshot): remove git temp packs an interrupted capture leaves`

## 4. Snapshot event type — ✅ DONE (2026-12-14)

NOTES (2026-12-14): the skipped sentence pluralizes as MalformedChunksEvent does ("1 file" / "N files") for the plan's "N file(s)"; paths are joined with ", "; the captured duration is rounded to the millisecond under 1 s, a tenth of a second under 1 min, and the second beyond; Notice() for capturing omits " — esc twice stops the run" per the item's regression guard (the TUI appends it, item 5).
NOTES (2026-12-14): apogee.go also aliases SnapshotPhase and its three constants, following the MCPServerPhase precedent; decode.go's lossy-points doc comment names SnapshotEvent.Took and snapshot Paths.
NOTES (2026-12-14): internal/tui TestFoldEventCoversEveryEventVariant now fails ("domain.SnapshotEvent ... no row in foldCases") until item 5 (Every Driver renders the snapshot event, not yet done) adds the TUI fold row; it is that item's coverage guard, not an edit this item may make.

**What:** **Goal:** the engine's event set has an observation-only snapshot event carrying the pending call's id, a phase (`capturing`, `captured`, `skipped`), the skipped paths and the bound, with a `Notice()` sentence per phase; it round-trips through `eventjson` and is listed in the headless kinds table. Wording, binding: capturing — `taking the undo snapshot of the workspace — esc twice stops the run`; captured — `undo snapshot taken (<duration>)`; skipped — `the undo snapshot leaves out N file(s) over 64 MiB: <first 5, sorted>[ and M more]`.
**Approach (assumed at the header base):** model it on `UpstreamLoadingEvent`: `internal/domain/events.go`, the alias in `apogee.go`, `internal/eventjson` encode/decode (the kind-count test moves up by one; `TestEncodeMapsEveryEventVariant` gains the variant), `docs/manual/headless.md` kinds table. The bound in the sentence is formatted from the shared constant, never a literal.
**Regression guard.** `Notice()` stays Driver-neutral: capturing reads `taking the undo snapshot of the workspace`; the TUI appends ` — esc twice stops the run` in its own note (item 5). The event carries an elapsed field (e.g. `Took time.Duration`) for the captured sentence, through eventjson's data and decoder. `Notice()` formats the event's own `Bound` field (dispatch sets it from security's exported constant; domain never imports security, which imports domain); the pending call's member is `ToolCallID`, never `CallID` (it would shadow `EventBase.CallID`). The kind sits after `question` and before `run_started`; headless.md says "thirty-two" at both sites, the encode.go kind-list comment follows, `TestKindsAreThirtyOne` is renamed for the new count, and `cmd/apogee/headless_test.go` emits the variant in `Kinds()` order (its "twenty-eight default-stream variants" comment follows). ADR 0075 decision 4's count of thirty-one (adr-0075-amend-1124) is superseded: add `adr-0075-amend-1214` naming the kind, on adr-0075's Status line and reading-order list, as every kind since has had.
**Files:** internal/domain/events.go; internal/domain/events_test.go; apogee.go; internal/eventjson/encode.go; internal/eventjson/decode.go; internal/eventjson/encode_test.go; internal/eventjson/decode_test.go; docs/manual/headless.md; cmd/apogee/headless_test.go; .capcom/knowledge/decisions/adr-0075.md; .capcom/knowledge/decisions/adr-0075/adr-0075-amend-1214.md
**Read first:** internal/domain/events.go — UpstreamLoadingEvent, UpstreamLoadingEvent.Notice, EventBase; internal/eventjson/encode.go — Kinds, upstreamLoadingData; internal/eventjson/encode_test.go — TestEncodeMapsEveryEventVariant, TestKindsAreThirtyOne; cmd/apogee/headless_test.go — TestHeadlessFormatJSONStreamsEveryEvent; .capcom/knowledge/decisions/adr-0075/adr-0075-amend-1124.md
**Tests:** `Notice()` per phase (Driver-neutral, no key named), including the "and M more" cut; encode/decode round trip including the elapsed field.
**Acceptance:**
- `go build ./...`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/domain/ ./internal/eventjson/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestHeadlessFormatJSONStreamsEveryEvent|TestManualListsEveryEventLineKind' ./cmd/apogee/`
**Commit:** `feat(events): add the undo snapshot event`

## 5. Every Driver renders the snapshot event — ✅ DONE (2026-12-14)

NOTES (2026-12-14): consequential edit — internal/tui/fold_test.go: made necessary by item 4's SnapshotEvent, which TestFoldEventCoversEveryEventVariant requires a foldCases row for (added per the dispatch DECISION; the test passes).
NOTES (2026-12-14): the TUI note is folded to one line with flattenField(stripEscapes(...)), not stripEscapes alone, so an escape-bearing file name with a newline stays one line as the item's Tests require; headless, daemon and record use sanitize.StripEscapesToLine. A phase with an empty Notice renders nothing in every sink.

Depends on item 4.
**What:** **Goal:** the snapshot event's `Notice()` reaches the user in every Driver: a dim note in the TUI transcript (never the red error line), a line in headless text narration, a daemon log line, and a note in the session record; JSON output already carries it (item 4).
**Approach (assumed at the header base):** follow `UpstreamLoadingEvent`'s touchpoints: `internal/tui/transcript.go` (`entryNote`), `internal/run/transcript.go` (record note), `cmd/apogee/headless.go` (narration sink), `cmd/apogee/daemonfire.go` (`daemonSwitchSink`).
**Regression guard.** Every sink renders the snapshot Notice through `sanitize.StripEscapesToLine` (TUI: `stripEscapes`), because the skipped sentence names workspace file names. Headless and daemon print the Driver-neutral Notice (item 4); only the TUI note appends ` — esc twice stops the run` to the capturing sentence. The daemon line takes the verb `snapshot` in the `%-9s` lifecycle column. `docs/manual/headless.md` (the narration paragraph) and `docs/manual/daemon.md` (the live log lines) quote the new lines.
**Files:** internal/tui/transcript.go; internal/tui/transcript_test.go; internal/run/transcript.go; internal/run/transcript_test.go; cmd/apogee/headless.go; cmd/apogee/headless_test.go; cmd/apogee/daemonfire.go; cmd/apogee/daemonfire_test.go; docs/manual/headless.md; docs/manual/daemon.md
**Read first:** internal/tui/transcript.go — transcript.apply, addUpstreamLoading; internal/run/transcript.go — transcriptFold.fold; cmd/apogee/headless.go — narrationSink.narrate; cmd/apogee/daemonfire.go — daemonSwitchSink.Emit, daemonLoadingLine; cmd/apogee/daemonfire_test.go — TestDaemonLoadingLineSaysTheWait; internal/tui/fold_test.go — TestUpstreamLoadingNoteIsOnScreen
**Tests:** each sink renders each phase's sentence; the TUI renders it as a note, not an error; an escape-bearing path in each sink's test comes out stripped to one line.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Snapshot' ./internal/tui/`
- `GOMEMLIMIT=2GiB go test -race -count=1 ./internal/run/`
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Snapshot' ./cmd/apogee/`
**Commit:** `feat(drivers): show the undo snapshot notices`

## 6. Dispatch announces the snapshot and stops cleanly on cancel — ✅ DONE (2026-12-14)

NOTES (2026-12-14): consequential edit — internal/agent/construct.go: made necessary by the new sharedHandles.snapshotAnnounce lock, which seedTopLevel seeds at construction next to the Delegation latch (the plan's "seeded at construction like delegation"; the plan's Files list omitted construct.go).
NOTES (2026-12-14): the notice grace is the constant snapshotNoticeGrace (2 s) with a test-only override, sharedHandles.snapshotGrace (0 reads as the constant), following the restreamHoldoff pattern, so the tests wait about 200 ms (budget-scaled) instead of 2 s.
NOTES (2026-12-14): per the DECISION, closeUndoGroup names the paths Journal.Close returns before its error check, so they are named on the error path too; TestUndoSnapshotSkippedAtAFailedCloseIsStillNamed pins it (closing capture succeeds, diff fails).
NOTES (2026-12-14): CLOSES lists snapshot-unbounded-workspace on the assumption that this item finishes that issue's engine side; items 7 and 8 (driven test, docs) still work on it, so the closeout should close it only once those land.

Depends on items 2 and 4.
**What:** Recast at the regression check (2026-12-14). fix for `snapshot-unbounded-workspace` (a long pre-capture looks like a hung tool call; a cancel during it reports a red `undo` error and still calls the tool).
**Goal:** around the pre-capture of a write-capable call, the engine emits the snapshot event's `capturing` phase only when the capture is still running after the grace, `captured` after it when the capture succeeded, and `skipped` when `MarkPre` returns newly skipped paths. A pre-capture ended by the Turn's cancel emits no `ErrorEvent{Source:"undo"}` and the tool is not run. A non-cancel capture failure keeps today's behaviour (reported once, the call runs funnel-covered).
**Approach (assumed at the header base):** in `executeToolDemotable` (`internal/agent/dispatch.go`) wrap `a.journal.MarkPre(floorCtx)` with a grace timer (one named constant, ~2 s; a notice delay, never a deadline); after it, `if floorCtx.Err() != nil` return the cancelled result without `runTool`.
**Regression guard.** `closeUndoGroup` (`internal/agent/agent.go`) emits the snapshot event's skipped phase (no call id) for the paths `Journal.Close` returns, through the same sink; add `internal/agent/agent.go` to item 6's Files and a test that a path first skipped at close is named once. `captured` is emitted only when `MarkPre` returned nil after `capturing`; a cancelled or failed capture emits none. One call per tree announces a capture: a shared announce lock held in `sharedHandles` (`internal/agent/agent.go`, seeded at construction like `delegation`), which delegates share; a dispatch that does not take it starts no grace timer and emits no pair, so a fan-out child blocked on `Journal.mu` emits no second pair. The cancelled result is `errorToolResult(call.ID, notRunCancelledContent), dispatchCancelled`. The comment above the `MarkPre` call ("A capture that fails is reported and nothing else … the call proceeds") is superseded for the Turn's cancel and is reworded to exempt it.
**Files:** internal/agent/dispatch.go; internal/agent/agent.go; internal/agent/undo_group_test.go
**Read first:** internal/agent/dispatch.go — executeToolDemotable, notRunCancelledContent, dispatchCancelled; internal/agent/agent.go — closeUndoGroup, sharedHandles; internal/undo/snapshot.go — Journal.MarkPre; internal/agent/undo_group_test.go — failingSnapshotter; internal/agent/naming_test.go — lockedSink
**Tests:** a fake snapshotter that blocks until released (durations via `internal/testtime`), events read through `naming_test.go`'s `lockedSink` (never the unguarded `recordingSink`): no `capturing` for a fast capture; `capturing` then `captured` for a slow one; no `captured` after a cancelled or failed capture; a parent and a delegated child sharing `sharedHandles` pre-capture concurrently and emit one pair (never two `SetJournal`'d Agents); `skipped` once; a path first skipped at close named once; a cancelled capture (`a.executeTool` with a cancellable ctx, expecting `dispatchCancelled` and `notRunCancelledContent`, never `executeFake`) → no undo `ErrorEvent`, the tool's run count stays 0.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Undo|Snapshot|Capture' ./internal/agent/`
**Commit:** `fix(agent): announce a slow undo snapshot and stop cleanly when it is cancelled`

## 7. Driven test: a slow snapshot is visible and esc ends it — ✅ DONE (2026-12-14)

NOTES (2026-12-14): the over-bound case uses the real snapshot store (snapshot.OpenJournal over gitexec.OS(), skipped when no git is found) with a sparse file one byte past security.MaxSafeReadBytes, so it proves the store's leave-out end to end; the slow case injects a blocking undo.Snapshotter through Agent.SetJournal, as the plan's Regression guard says.
NOTES (2026-12-14): the slow case waits out the engine's real 2 s notice grace (snapshotNoticeGrace; its test-only override is an unexported internal/agent field, out of reach from internal/tui), bounded by a testtime.Budget(60 s) backstop; runExchangeReacting, a hooked copy of uiHarness.runExchange, lives in the new file so e2e_test.go is untouched.

Depends on items 5 and 6.
**What:** test-only. A `tuitest` + `stubllm` e2e: the scripted model asks for a write-capable call, the snapshot blocks, the transcript shows the `capturing` note's exact sentence, esc twice stops the run, the tool never ran, no red `undo` line appears. A second case: a workspace with a sparse over-bound file shows the `skipped` note naming it.
**Approach (assumed at the header base):** inject a blocking `Snapshotter` through the engine's existing journal seam; if the TUI driver has no seam, the test lives in `cmd/apogee` with a real store and a sparse file for the skipped case only, and the blocking case stays at item 6's level (leave a dated NOTES line).
**Regression guard.** The test uses `internal/tui`'s in-package stubllm harness, not a `tuitest` one (none exists there): `newE2EEngine` + `Agent.SetJournal(undo.New(undo.WithSnapshotter(blocking), undo.WithWorkspace(ws)), "")`, esc twice as `tea.KeyPressMsg` through `Model.Update`, assertions via `plainTranscript`. `newE2EEngine` runs in ask-before mode, so the test approves the write call through the harness Approver (or builds its engine in auto mode) before waiting for the note. Tests are named `TestE2EUndoSnapshot*` (`TestE2ESnapshot` also matches `TestE2ESnapshotResumeContinues`); if the `cmd/apogee` fallback is taken, list its file and `-run` here.
**Files:** internal/tui/e2e_snapshot_test.go
**Read first:** internal/tui/e2e_test.go — newE2EEngine, uiHarness.runExchange, plainTranscript, scriptedModel; internal/agent/agent.go — Agent.SetJournal; internal/undo/snapshot.go — Journal.MarkPre; internal/tui/model.go — escStopHintPlain; docs/design/test-drivers.md — Writing a new e2e test
**Tests:** the two cases above, named `TestE2EUndoSnapshot*`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestE2EUndoSnapshot' ./internal/tui/`
**Commit:** `test(e2e): drive a slow undo snapshot and an over-bound file`

## 8. Wording, docs and decision records for the snapshot bound — ✅ DONE (2026-12-14)

NOTES (2026-12-14): consequential edit — .capcom/knowledge/decisions/adr-0051.md: made necessary by the dated blockquotes added to adr-0051-amend-1128 (the record's Status line names them; its reading-order list already names adr-0051-amend-1128).
NOTES (2026-12-14): adr-0051-amend-1128 gets two dated blockquotes, not one: under the paragraph quoting the old note and under the closing sentence "the workspace snapshot (ADR 0074) is the only cover left", which the bound also made false.
NOTES (2026-12-14): carry-over call on internal/snapshot/doc.go's "whole-tree image" (lines 2 and 6): left unchanged — it names the image's shape (one tree object per capture, against the per-file funnel journal and its dedupe), the same doc's capture paragraph states the size residue explicitly, and the image was already never literally every file (.gitignore residue), so it does not mislead.
NOTES (2026-12-14): commands.md's paragraph heading "It covers the whole workspace, not just apogee's own writes" and the /undo table row's "every write to your workspace" are left as written: both contrast the snapshot with the funnel, and the residue paragraph under the heading now lists the size bound.

Depends on items 1–6.
**Closes:** snapshot-unbounded-workspace
**What:** **Goal:** no text apogee shows or records says the workspace snapshot holds a file over 64 MiB. `write_file`'s over-cap note (`overCapJournalNote`, model-facing) says neither the write journal nor the snapshot kept a copy and `/undo` cannot restore it; its pinned test follows. `docs/manual/commands.md` §Undoing and `docs/manual/configuration.md` (`undo-snapshots`) state the bound, the notice and that temp files are cleaned. ADR 0074 gains a dated amendment (size residue, temp cleanup, the snapshot event) and adr-0051-amend-1128 a dated blockquote for the reworded note; each named on its record's Status line and reading-order list.
**Approach (assumed at the header base):** `capcom know add --id adr-0074-amend-1214 --parent adr-0074`; edit `internal/tools/write_file.go` and `write_file_unix_test.go`.
**Regression guard.** Rule: every user-doc sentence that says the snapshot images the whole tree or lists its residue is corrected — `grep -rn -i 'snapshot\|residue' README.md docs/manual/` (it reaches configuration.md's Consoles paragraph and README.md's `/undo` bullet). The docs and the ADR 0074 amendment state that a file crossing the bound in either direction during an exchange is not reverted (item 1). The note test pins the new sentence as a string literal (or asserts it contains "/undo cannot restore"), never `+ overCapJournalNote`, so the old wording fails it.
**Files:** internal/tools/write_file.go; internal/tools/write_file_unix_test.go; docs/manual/commands.md; docs/manual/configuration.md; README.md; .capcom/knowledge/decisions/adr-0074.md; .capcom/knowledge/decisions/adr-0074/adr-0074-amend-1214.md; .capcom/knowledge/decisions/adr-0051/adr-0051-amend-1128.md
**Read first:** internal/tools/write_file.go — overCapJournalNote, WriteFile.Execute; internal/tools/write_file_unix_test.go — TestWriteFile_OverwritesAnOverCapFileWithoutJournallingIt; docs/manual/commands.md — §Undoing; docs/manual/configuration.md — undo-snapshots paragraph, Consoles paragraph; README.md — /undo bullet; .capcom/knowledge/decisions/adr-0051/adr-0051-amend-1128.md; .capcom/knowledge/decisions/adr-0074.md — Status line, reading order
**Tests:** the pinned note test, pinning the new sentence as a literal.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'WriteFile' ./internal/tools/`
- `grep -rn "only from the workspace snapshot" internal/ docs/manual/` prints nothing
- `capcom check`
**Commit:** `docs(undo): state the snapshot's 64 MiB bound`

## 9. Footer host segment opens the server picker — ✅ DONE (2026-12-14)

NOTES (2026-12-14): footerControlAt now tests every row's span before its wired check (not only the host row's), so a point off any control never asks that control's host; results are unchanged since the controls never overlap.

**What:** **Goal:** a click on any shown cell of the footer's host segment drives bare `/server` through the command path: it opens the `switch server` picker where `/server` would, answers with `/server`'s own note (or the busy note `switching server waits until apogee is idle`) where it would refuse or must wait, and is no target (arrow pointer, click falls through) when `/server` would open no picker. The pointer shape agrees with the click (the shared `footerControlAt`).
**Approach (assumed at the header base):** one new row in `footerControls` (`internal/tui/footercontrols.go`): `span: footerSegmentCells(footerSegHost)`, `verb: "server"`, `wired: m.serverActs().CanSwitch && len(m.servers()) > 0`, `waitNote: serverSwitchBusyNote` (new constant beside `modelSwitchBusyNote` in `picker.go`). Update the comments listing the footer controls (footercontrols.go, mouse.go, pointershape.go, doc.go, footerfit.go) — every comment naming the clickable footer controls (`grep -rn "model segment" internal/tui/*.go`).
**Regression guard.** `serverSwitchBusyNote` reads exactly "switching server waits until apogee is idle", byte-identical in the constant, item 10's e2e assertion and item 11's commands.md sentence. `footerControlAt` tests the span hit (pure geometry) before `control.wired(m)`, so a hover or click off the host segment never calls `ServerHost.List` (which takes the server-stats summaries); pin that order in the table's doc comment. The comment rule widens to `grep -rn "model segment\|the model's\|git segment" internal/tui/*.go` (it reaches footerfit.go and `footerRow`'s doc in model.go).
**Files:** internal/tui/footercontrols.go; internal/tui/picker.go; internal/tui/mouse.go; internal/tui/pointershape.go; internal/tui/doc.go; internal/tui/footerfit.go; internal/tui/model.go; internal/tui/mouse_test.go; internal/tui/pointershape_test.go
**Read first:** internal/tui/footercontrols.go — footerControls, footerControlAt, footerSegmentCells; internal/tui/picker.go — runServerCommand, servers, serverActs, modelSwitchBusyNote; internal/tui/model.go — footerSegmentSpan, footerRow; internal/tui/pointershape.go — hoverPointerShape; internal/tui/mouse_test.go — TestClickOnTheFooterModelOpensWhatBareModelOpens; internal/tui/picker_test.go — seededServers, fakeServerHost; cmd/apogee/wire_server.go — serverHost.List
**Tests:** mirror the model section of `mouse_test.go` (`TestClickOnTheFooterModel…`) for the host: opens what bare `/server` opens (`seededServers`), no host segment names nothing, the busy cases (the exact busy note), no hit under a modal, unwired (no `ServerHost`) is no target; a hover or click off the host segment never calls `ServerHost.List` (a counting `fakeServerHost.list`); host rows in `pointershape_test.go`.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'Footer|PointerShape|ServerPicker' ./internal/tui/`
**Commit:** `feat(tui): open the server picker from the footer's host`

## 10. Driven test: the footer host click — ✅ DONE (2026-12-14)

Depends on item 9.
**What:** test-only. New `cmd/apogee/e2e_footer_server_test.go` modelled on `cmd/apogee/e2e_footer_model_test.go`: a click on the host (`probe-target` in the default e2e home) opens `switch server` listing it; a click mid-Turn (held stub) leaves the busy note and opens nothing. Reuse `footerModelCell`'s scan with the host text.
**Regression guard.** The listing check asserts a cell only a picker row draws — the `· current` mark (`currentRowCell`) on the row after the `switch server` title, or a `Find` scoped to the pane's rows — never a bare `probe-target`, which the footer and start-up card already paint. The busy note is asserted byte-identical to item 9's constant.
**Files:** cmd/apogee/e2e_footer_server_test.go
**Read first:** cmd/apogee/e2e_footer_model_test.go — TestE2EFooterModelClickMidTurnLeavesTheBusyNote, clickFooterModel, footerModelCell; cmd/apogee/testsupport_test.go — upstreamHome; cmd/apogee/e2e_support_test.go — launchTUIConfigured, e2eHome; cmd/apogee/e2e_hostile_test.go — footerRowIndex; internal/tui/picker.go — pickerSpecs[pickerServer], currentRowCell
**Tests:** the two cases above; the listing case asserts the picker's `· current` row.
**Acceptance:**
- `GOMEMLIMIT=2GiB go test -race -count=1 -run 'TestE2EFooterServer' ./cmd/apogee/`
**Commit:** `test(e2e): drive the footer host click`

## 11. Docs name the clickable host segment — ✅ DONE (2026-12-14)

Depends on item 9.
**Closes:** footer-server-click
**What:** **Goal:** every doc that lists the footer's click targets names the host segment and its picker: `layout.md` (mouse table, pointer row, the upstream slot, the click-gates section — counts "three" become "four"), `docs/manual/commands.md` (the `/server` row and the footer click paragraph), `docs/manual/sessions.md` (the watch bullet), `README.md` ("Mouse everywhere"). Rule: every sentence naming the footer's clickable controls (`grep -rn "model segment\|git segment" layout.md docs/ README.md`).
**Files:** layout.md; docs/manual/commands.md; docs/manual/sessions.md; README.md
**Read first:** layout.md — mouse table (`pointer` row), footer "What it carries", "The footer's click gates"; docs/manual/commands.md — `/server` row, mode-marker click paragraph; docs/manual/sessions.md — watch bullet; README.md — "Mouse everywhere" bullet
**Tests:** none (docs).
**Acceptance:**
- `grep -rn "three" layout.md | grep -i "footer\|control"` shows no stale count
- `grep -n "host" README.md docs/manual/commands.md | grep -i "click"` shows the new sentences
**Commit:** `docs: name the footer's clickable host segment`
