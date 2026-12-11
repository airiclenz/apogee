# Repaint speed — plan

**Goal:** remove the per-frame costs left open by the 2026-11-23 TUI perf audit: the tool-group shape worked out several times per block, unsized paint slices and lipgloss detail tones, a long draft re-wrapped many times per key, four side-panel sections repainted every frame, and the streaming preview's markdown rendered cold every batch. Each fix is measured before and after; the drawn output stays byte-identical.
**Date:** 2026-12-11
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** e8de94760

**Regression check (2026-12-11, e8de94760):**
- 1: guard folded
- 2: guard folded
- 3: recast (per-memo-instance wrap counter)
- 4: guard folded
- 5: guard folded
- 6: guard folded
- 7: guard folded (writer's decision)
- 8: guard folded (writer's decision: spinner style in the panel-memo key)
- 9: guard folded (reuses item 8's key)
- 10: recast (delimiter-row boundary rule, walker-owned fence state)
- 11: guard folded
- 5: rejected — "make the counter test top-level and non-parallel"; item 3's decision counts wraps per memo instance, so a parallel test reads only its own memo's wraps
- 3 (re-check): guard folded (writer's decision: the Approach names the per-memo `wraps` field; counter scope and test name stated)
- 10 (re-check): guard folded (Acceptance widened to the body-render pins; in-fence boundaries kept, walker-reached fence state)

**Sources:**
- `.capcom/issues/repaint-small-leaves.md`; `long-draft-rewrapped.md`; `panel-sections-repaint.md`; `preview-markdown-rerendered.md`; `viewport-position-repaints.md`; `repaint-linear-in-session.md`
- `docs/reviews/tui-perf-audit-2026-11-23-results.md` §What stays open; `docs/reviews/architecture-review-2026-12-10.html` card 4
- `docs/plans/archived/2026-12-10 - 05 - output-redaction-and-repaint-plan.md` (items 7, 9-11: `parkAt`, block-to-row index, incremental re-lay)
- ADR 0040 (`adr-0040-consequences`, `adr-0040-amend-1210`: paint cache), ADR 0011 (Model copied by value; arm mutates, tail repaints)

**Ratified design calls** (Airic Lenz, 2026-12-11):
- **Lazy cold paint:** out of this plan. Item 11 re-measures the cold repaint and logs it on `repaint-linear-in-session`, which stays open for its own design.
- **Viewport position:** `viewport-position-repaints` is closed as not worth a refactor (the symptom went with `parkAt`); item 1 folds `refreshViewportAnchored` into `parkAt`.

**Writer's calls** (mechanical, no user-visible effect):
- **Panel memo key:** each section's derived View (rows, summary, IsLive) compared by value plus its paint inputs, never a list of input identities.
- **Preview segments:** split at every safe boundary with the fence state in the key.
- **Textarea internals:** the bubbles textarea's own per-line hash is not patched or forked.

**Standing requirements:**
- skills: coding-standards
- Drawn output stays byte-identical: paint changes are checked against a nil-cache repaint (`sameAsFullRepaint`, `coldRender`) and the golden frames.
- No `strings.Builder` or other no-copy type held by value in the Model (ADR 0011); a memo is held by pointer.
- Acceptance runs one package and one test pattern at a time; benchmarks run without `-race`.
- Benchmarks named in an item run before and after; the numbers land as a NOTES line under the item.

**Out of scope:**
- lazy / visible-first cold painting (`repaint-linear-in-session`); coalescing `WindowSizeMsg` bursts
- the reading-position refactor of `viewport-position-repaints`
- patching the bubbles textarea; `reserveWidgetCells` re-measuring preview rows

## 1. Work out a tool group's shape once per block — ✅ DONE (2026-12-11)

NOTES (2026-12-11): benchmarks, before → after (-count=3, no -race, Pi 5; a -cpuprofile each): BenchmarkPerfAuditBlocks repaint N=48 1.78 → 1.71 ms/op (5327 → 5183 allocs), N=300 3.42 → 2.96 ms/op (7036 → 6135 allocs), N=900 7.0 → 5.63 ms/op (11054 → 8354 allocs); resize N=48 8.12 → 8.14 ms, N=300 38.6 → 38.1 ms, N=900 110.8 → 109.6 ms (205316 → 202644 allocs); BenchmarkPerfAuditFold N=48 2.93 → 2.87 ms/op, N=300 4.65 → 4.19 ms/op (7614 → 6713 allocs). Profile: toolBlockAt's cumulative share of the blocks run fell from 4.05% to 0.93%, and sameLabelRun, blockFoldBy and umbrellaIsLarge left the hot list.
NOTES (2026-12-11): the counter is `toolBlockAsks` (blockshape.go, atomic.Int64 after widgetMeasures); its test is TestBlockShapeIsAskedOncePerWalkedBlock (paintcache_test.go, not parallel, named to fall under the Acceptance's `BlockShape` pattern). It counts walked blocks from paintWalk and pins a cold paint, an all-hit repaint and a repaint after a shared-fold flip; on the old umbrella path it reads 12 asks for 8 walked blocks.
NOTES (2026-12-11): resolveGroup asks `pos == 0 && blockFoldedOf(b)` instead of `blockFolded(head)`: pos == 0 is exactly head == b.head for a group, so a member further in still answers open. The fold actions' head-taking wrappers (blockFoldBy, blockFolded, umbrellaIsLarge) keep their behaviour and now delegate to the Of variants.
NOTES (2026-12-11): pre-existing gap in the test oracle, not fixed: coldRender (paintcache_test.go) copies toolsOpen and toolsFoldOver but not toolsAutoCollapse, so under auto-collapse its frame differs from a warm render of the same transcript. The new counter test therefore makes no oracle comparison.

**What:**
**Goal:** a repaint resolves each tool block's shape (`toolBlockAt`) once per block and its fold state once per block; the key walkers read entries by pointer; `refreshViewportAnchored` no longer exists and its caller parks through `parkAt`; every frame equals a nil-cache full repaint.
**Approach (assumed at the header base):** add `umbrellaIsLargeOf(b toolBlock)`, `blockFoldByOf` and `blockFoldedOf` variants taking the block `resolveBlock` already holds; `resolveBlock` and `resolveGroup` pass it; the head-taking wrappers stay for the fold actions. `sameLabelRun` (blockshape.go), `subAgentSpan` (subagentblock.go) and `blockSettled` (blockfold.go) index `&entries[j]` instead of copying `entry` values. The fold-toggle caller in mouse.go calls `parkAt`, which already repaints when the paint is stale; update every comment and doc.go passage naming `refreshViewportAnchored` (`grep -rn refreshViewportAnchored internal/`).
**Regression guard.** The grep rule exempts settled_test.go:111 by name: it is a scanner-bite fixture line, not a reference to the method, and stays verbatim (moving it shifts the fixture.go:17-19 findings `TestArmsLeaveLayoutToTailBites` pins). The `toolBlockAt` counter follows `widgetMeasures` (render.go:901: `atomic.Int64`, its test not `t.Parallel`) and asserts one call per `resolveBlock` step (walked blocks), not per tool block. doc.go:1418's "positioning repaint whose paint always moved" is superseded in wording only: every fold writer `touch()`es the generation, so `parkAt`'s `paintStale` still repaints the toggle.
**Files:** internal/tui/render.go; internal/tui/blockfold.go; internal/tui/blockshape.go; internal/tui/subagentblock.go; internal/tui/model.go; internal/tui/mouse.go; internal/tui/runview.go; internal/tui/doc.go; internal/tui/mouse_test.go; internal/tui/paintcache_test.go
**Read first:** internal/tui/render.go — resolveBlock, resolveGroup, widgetMeasures; internal/tui/blockfold.go — blockFoldBy, umbrellaIsLarge, blockSettled; internal/tui/model.go — refreshViewportAnchored, parkAt, paintStale; internal/tui/blockshape.go — toolBlockAt
**Closes:** viewport-position-repaints
**Tests:** a counter test (not parallel, after `widgetMeasures`) that a full repaint of a fixture with umbrella, delegation and same-label groups calls `toolBlockAt` once per `resolveBlock` step; `TestPaintCacheMatchesAColdRenderThroughEveryMutation`, `TestPaintCacheRelaysThroughEveryMutation`, `TestFoldToggleLaysOnlyTheToggledBlock` stay green; the anchoring tests `TestTranscriptToggleKeepsTheClickedHeaderRow`, `TestTranscriptBodyClickKeepsTheAnchorRow`, `TestTranscriptClickTogglesWhileStreaming` and `TestArmsLeaveLayoutToTailBites` stay green; `BenchmarkPerfAuditBlocks` (`repaint`, `resize`) and `BenchmarkPerfAuditFold` before/after with a `-cpuprofile` each.
**Acceptance:**
- `go test -race -count=1 -run 'PaintCache|FoldToggle|Golden|BlockShape' ./internal/tui/`
- `go test -race -count=1 -run 'TranscriptToggle|KeepsTheAnchorRow|ClickToggles|ArmsLeaveLayout' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPerfAuditBlocks|BenchmarkPerfAuditFold' -benchmem ./internal/tui/`
**Commit:** `perf(tui): resolve a tool group's shape once per block`

## 2. Size the paint slices and paint detail tones through the span painter — ✅ DONE (2026-12-11)

NOTES (2026-12-11): benchmarks, before → after (-count=1, no -race, Pi 5; a -cpuprofile of the resize run each): BenchmarkPerfAuditBlocks repaint N=48 1.72 → 1.68 ms/op (303 → 239 KB/op), N=300 2.94 → 2.60 ms/op (1336 → 665 KB/op), N=900 5.63 → 4.72 ms/op (3792 → 1656 KB/op, 8354 → 8273 allocs); resize N=48 8.19 → 8.18 ms/op, N=300 38.4 → 35.4 ms/op (70957 → 66730 allocs), N=900 109.5 → 101.7 ms/op (15.6 → 13.6 MB/op, 202644 → 190086 allocs); view unchanged (~1.39 ms/op). Detail-tone share of the resize profile: leaderRowCells' paint closure 3.21% + paintRowMarker 3.16% = 6.4% before, 0.31% + 0.06% after; leaderRowCells cumulative 12.3% → 6.3%.
NOTES (2026-12-11): the row count lives in a new paintCache field `laidRows` (the plan's assumed `rows` name is taken by the cache's row map); `laid` now takes `(segments, rows)` and `rowCap()` returns the exact previous row count with no headroom (a paint that outgrows it grows each slice once by append). New test TestPaintCacheSizesTheRowSlicesAtTheLastPaint pins len == cap on all five slices of an unchanged repaint, plus byte-identity with a cold render.
NOTES (2026-12-11): `detailSpan` returns `*spanPainter` (the theme's own painter, not a copy of its lipgloss.Style). TestSpanPainterMatchesLipgloss now runs per shipped scheme (scheme.Discover("")), its roles checked in one subtest per scheme rather than one per role.

Depends on item 1.

**What:**
**Goal:** `paintView` allocates its line, target, cell, pad and pad-separator slices once at the size of the previous paint; the detail tones (`detailTone`, `paintRowMarker`, the leader-row paint, `th.subRail`) are painted through `spanPainter` with no lipgloss render per row; the frame is byte-identical.
**Approach (assumed at the header base):** `paintCache` records the rows laid next to `segments` and exposes `rowCap()`; `paintView` passes it as the capacity of `lines`, `targets`, `cells`, `pads`, `padSeps`. Add `toolDetail`, `toolDetailBright` and `subRail` roles to `toolSpans` (theme.go) and a `detailSpan(th, expanded)`; `paintRowMarker` (toolbranch.go) and `leaderRowCells`' paint closure (toolleader.go) use it. `detailStyle` (needs a background) and `hangingWrap` keep their `lipgloss.Style`.
**Regression guard.** The Goal's span-painter claim is narrowed to its sites: `paintRowMarker` and `leaderRowCells`' paint closure paint through `spans.toolDetail`/`toolDetailBright`/`subRail`. `detailStyle`, `hangingWrap` and the other `Render` sites (the `th.subRail` rail gutter in wrap.go, `th.toolDetail` in toolblock.go, toolbody.go and splitdiff.go) keep their `lipgloss.Style`.
**Files:** internal/tui/render.go; internal/tui/paintcache.go; internal/tui/theme.go; internal/tui/toolbranch.go; internal/tui/toolleader.go; internal/tui/theme_test.go; internal/tui/paintcache_test.go
**Read first:** internal/tui/render.go — paintView; internal/tui/paintcache.go — paintCache.indexCap, paintCache.laid; internal/tui/theme.go — toolSpans, newToolSpans, spanPainter; internal/tui/toolbranch.go — paintRowMarker, detailTone; internal/tui/toolleader.go — leaderRowCells
**Closes:** repaint-small-leaves
**Tests:** `TestSpanPainterMatchesLipgloss` extended to the three new roles in every shipped scheme; `TestAllHitRepaintAllocatesLittlePerBlock` stays under its ceiling; golden frames green; `BenchmarkPerfAuditBlocks` before/after with `-cpuprofile`, the detail-tone share of the resize profile recorded.
**Acceptance:**
- `go test -race -count=1 -run 'SpanPainter|AllHitRepaint|PaintCache|Golden' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPerfAuditBlocks' -benchmem ./internal/tui/`
**Commit:** `perf(tui): size paint slices and paint detail tones without lipgloss`

## 3. Measure a key in a long draft, View included — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the per-memo counter is `rowCountMemo.wraps`, fed by a new `wrapInputContent(value, width) (rows, wrapped int)` in editorgeometry.go that `inputContentRows` now delegates to; a nil memo tallies nothing. BenchmarkPromptKeyLongDraft became two sub-benchmarks, `update` (the old body) and `view`, both seeded through `editDraft(draftTo(...), draftRederive)` via a shared `longDraftModel()` helper.
NOTES (2026-12-11): before (Pi 5, no -race; old seed via m.input.SetValue): BenchmarkPromptKeyLongDraft 21.5 ms/op, 2.96 MB/op, 30139 allocs/op; BenchmarkInputContentRows 8.65 ms/op, 277 KB/op, 11 allocs/op.
NOTES (2026-12-11): baseline with the new benchmarks: PromptKeyLongDraft/update 21.4 ms/op, 2.95 MB/op, 29829 allocs/op; /view 37.3 ms/op, 5.05 MB/op, 56661 allocs/op; InputContentRows 8.66 ms/op. TestPromptKeyLongDraftWrapCount: one key + View at 400 lines wraps 800 logical lines through the row-count memo (2 recounts: full width and bar width).
NOTES (2026-12-11): CPU profile of /view (-focus on the view sub-benchmark, 2.11 s cum): Model.Update 58 % (editDraft 37 %, the textarea's own Update 33 %), Model.View 40 % (inputView 36 %, textarea View 30 %); the bubbles textarea's (*Model).view, reached from both, is 55 % (memoizedWrap 14 %, repositionView 6 %), apogee's own row-count recounts (rowCountMemo.rows -> wrapInputContent -> wrapRowStarts) 16 %, split between inputInnerWidth/inputScrollbarShown (13 %) and inputRows; growingWidth.extend 12 %.

**What:**
Recast at the regression check (2026-12-11).
**Goal:** the tree has a draft-wrap call counter and a benchmark that times one keystroke at the end of a 400-line draft through Update and View, seeded through the same edit path a typed draft takes; the before numbers and a CPU profile breakdown are recorded.
**Approach (assumed at the header base):** a `wraps int` field on `rowCountMemo` beside `misses` (prompteditor.go), bumped by the number of logical lines `inputContentRows` wraps on a memo miss in `rowCountMemo.rows` and read by tests; a nil memo counts nothing; a `BenchmarkPromptKeyLongDraft` sub-benchmark `view` that calls `View()` after each `Update`, seeding the draft through `editDraft` rather than `m.input.SetValue`. Test-only besides the counter.
**Regression guard.** The wrap counter counts per memo instance (a field on the prompt memo read by tests), not one process-wide atomic, so the counting tests in items 3-5 stay correct alongside parallel tests. The counter counts the memo's own wraps only: the accent pass (`inputCellSpans`, inputaccent.go) and `lineEditor.caretVisualRow` (lineeditor.go) call `wrapRowStarts` outside the memo, so a later item that pins their wraps routes those calls through the same memo before asserting on it. The counter-logging test is `TestPromptKeyLongDraftWrapCount`.
**Files:** internal/tui/editorgeometry.go; internal/tui/prompteditor.go; internal/tui/lineeditor_test.go
**Read first:** internal/tui/prompteditor.go — rowCountMemo, rowCountMemo.rows, Model.editDraft; internal/tui/editorgeometry.go — inputContentRows, wrapRowStarts; internal/tui/lineeditor_test.go — BenchmarkPromptKeyLongDraft, longDraft; internal/tui/inputaccent.go — inputCellSpans
**Tests:** the new sub-benchmark; `TestPromptKeyLongDraftWrapCount`, logging the prompt memo's own wrap counter for one key at 400 lines (baseline only, no ceiling yet).
**Acceptance:**
- `go test -race -count=1 -run 'InputContentRows|PromptKey' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPromptKeyLongDraft|BenchmarkInputContentRows' -benchmem -cpuprofile /tmp/draft.prof ./internal/tui/`
**Commit:** `test(tui): measure a long-draft keystroke through Update and View`

## 4. Wrap a draft line only when it changed — ✅ DONE (2026-12-11)

NOTES (2026-12-11): each `rowCountMemo` slot now holds the draft's logical lines and each line's `wrapRowStarts` at the slot's width. A recount reuses the unchanged prefix and suffix from the slot already at that width (`sharedEnds`). `victim` now prefers the slot that holds the same width, so the stale measure at a width becomes the base for the next measure there. Per-line row starts are exposed for item 5 as `rowCountMemo.measure(value, width).lineStarts`, read-only.
NOTES (2026-12-11): item 3's `wrapInputContent` is replaced by `inputLines(value)` (editorgeometry.go), the CR-folding split that both `inputContentRows` and the memo use. The memo's `wraps` counter is still per instance and is fed by `recount`. A nil memo still counts cold through `inputContentRows`.
NOTES (2026-12-11): tests. New `TestRowCountMemoMatchesInputContentRowsOverEdits` (prompteditor_test.go): 1500 seeded edits (type, newline, join, paste, delete, resize) at the full width and the bar width. It checks the counts and the per-line starts against the cold oracle, and checks that the memo wrapped fewer than 1/4 of a whole-draft recount. A mutation that mismaps the suffix fails it. `TestInputContentRowsMeasuredOncePerKeypressAndView` now uses multi-line drafts, warms the memo with a View before the key, and asserts wraps ≤ widths × 1 changed line. `TestPromptKeyLongDraftWrapCount` now asserts wraps ≤ recounts instead of only logging.
NOTES (2026-12-11): before (Pi 5, no -race): BenchmarkPromptKeyLongDraft/update 21.3 ms/op, 2.95 MB/op, 29831 allocs/op; /view 36.6 ms/op, 5.05 MB/op, 56632 allocs/op; BenchmarkInputContentRows 8.68 ms/op, 277 KB/op, 11 allocs/op. TestPromptKeyLongDraftWrapCount: 800 lines wrapped over 2 recounts.
NOTES (2026-12-11): after: /update 16.4 ms/op, 2.81 MB/op, 28132 allocs/op; /view 31.9 ms/op, 4.90 MB/op, 54920 allocs/op; BenchmarkInputContentRows 8.67 ms/op, unchanged (it measures the cold oracle). TestPromptKeyLongDraftWrapCount: 2 lines wrapped over 2 recounts.

Depends on item 3.

**What:**
**Goal:** the draft's row count per width is kept per line, so a keystroke re-wraps only the lines it changed at each width the layout asks for; the counted rows equal `inputContentRows` over any edit sequence.
**Approach (assumed at the header base):** replace `rowCountMemo`'s whole-draft slots (prompteditor.go) with per-width per-line rows that keep the unchanged prefix and suffix, after the `thinkingRowEntry.rewrap`/`lineShift` pattern in thinkingpane.go; expose per-line row starts for item 5. `inputContentRows` stays as the cold oracle. The memo is held by pointer.
**Regression guard.** The memo stays nil-safe: a nil memo counts cold, as `rowCountMemo.rows` does today (prompteditor.go:495-497), and `TestInputContentRowsWithoutAMemo` stays green. The restated test reads the line wraps from its own memo instance's counter (item 3), never a process-wide one, since it and its subtests run in parallel.
**Files:** internal/tui/prompteditor.go; internal/tui/editorgeometry.go; internal/tui/lineeditor_test.go; internal/tui/prompteditor_test.go; internal/tui/inputaccent_test.go
**Read first:** internal/tui/prompteditor.go — rowCountMemo.rows, rowCountMemo.victim, promptEditor.contentRows; internal/tui/thinkingpane.go — thinkingRowEntry.rewrap, thinkingRowEntry.lineShift; internal/tui/inputaccent_test.go — TestInputContentRowsMeasuredOncePerKeypressAndView, TestInputContentRowsWithoutAMemo; internal/tui/editorgeometry.go — wrapRowStarts
**Tests:** a property test of the memo against `inputContentRows` over random edits (character, newline insert and join, paste, delete, resize); `TestInputContentRowsMeasuredOncePerKeypressAndView` (inputaccent_test.go) restated as "line wraps per key ≤ widths × changed lines", read from the memo instance's counter; `TestInputContentRowsWithoutAMemo` green; `BenchmarkPromptKeyLongDraft` and `BenchmarkInputContentRows` before/after.
**Acceptance:**
- `go test -race -count=1 -run 'InputContentRows|PromptKey|RowCount' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPromptKeyLongDraft|BenchmarkInputContentRows' -benchmem ./internal/tui/`
**Commit:** `perf(tui): re-wrap only the draft lines a keystroke changed`

## 5. Place the caret and the accents from one row-start table — ✅ DONE (2026-12-11)

NOTES (2026-12-11): each `rowCountSlot` is now the draft's row-start table: `rowBases` (visual rows above each logical line) and `lineOffsets` (byte offset each line starts at) are filled by `recount` alongside `lineStarts`. `rowCountMemo.table(value, width)` serves the slot and is nil-safe (a nil memo measures afresh and keeps nothing). `rowCountSlot.rowsAbove(line)` gives the caret's base row. `rowCountSlot.cellSpans(measure, start, end)` takes the accent's byte range directly, so `accentTokens` no longer converts to runes or calls `offsetToLineCol`.
NOTES (2026-12-11): the caret route follows the guard's first option. `lineEditor.wheelRows(delta, rowsAbove)` takes the row lookup. `Model.draftWheel` passes `rowCount.table(value, input.Width()).rowsAbove`. The new `lineEditor.caretRowOn(rowsAbove)` is the formula both use. `lineEditor.caretVisualRow` stays unchanged as the cold oracle that mouse_test.go calls. `inputCellSpans` also stays as the cold oracle, and its in-line half is shared with the table path as `lineCellSpans`.
NOTES (2026-12-11): consequential edit — internal/tui/prompteditor_test.go: made necessary by the "item-4 edit property set" test requirement. The fixed-seed edit generator of `TestRowCountMemoMatchesInputContentRowsOverEdits` moved, unchanged, into the helper `seededDraftEdits` in the same file, so the new item-5 property test replays the same edits. The item-4 test's checks and rng sequence are as before.
NOTES (2026-12-11): tests. New `TestDraftRowTableMatchesTheColdCaretAndAccentsOverEdits` (inputaccent_test.go) checks every 10th draft of the seeded run, at both widths, over the widget's sanitised value. For each it compares `caretRowOn(table.rowsAbove)` with `caretVisualRow` at a random caret, and 4 random rune ranges of `cellSpans` with `inputCellSpans`. Checking every draft took about 120 s under -race on the Pi; this version takes about 19 s. New `TestAccentViewOfAnUnchangedDraftWrapsNoLine` covers a 400-line draft with 20 tokens: a repeat View makes 0 memo misses and 0 wraps. The memo counter cannot see the old cold wrapping, so new `TestAccentPassAllocsDoNotScaleWithTheDraft` (not parallel, AllocsPerRun) is the test that tells old from new. The table path takes about 900 allocations, below the bound of 4180 (the lines above the tokens). The old cold path took 9400 and failed it, checked by temporarily reverting the call. Most of the ~900 left are the widget's own `textarea.Value()` (about one per line, called twice per pass).
NOTES (2026-12-11): before (Pi 5, no -race): BenchmarkPromptKeyLongDraft/update 16.6 ms/op, 2.81 MB/op, 28139 allocs/op; /view 31.7 ms/op, 4.91 MB/op, 54895 allocs/op. After: /update 16.5 ms/op, 2.82 MB/op, 28136 allocs/op; /view 32.2 ms/op, 4.92 MB/op, 54900 allocs/op. That is flat, as expected: the benchmark's draft has no accent tokens, and the caret row runs on a wheel notch, not a key. The small byte rise (~11 KB/op) is the two new per-recount int slices.

Depends on item 4.

**What:**
**Goal:** `caretVisualRow` and the accent spans read the per-line row starts kept by item 4 instead of splitting and re-wrapping every line above their target; a View of a draft with N accent tokens wraps no draft line.
**Approach (assumed at the header base):** route `caretVisualRow` (lineeditor.go) and `accentTokens`/`inputCellSpans` (inputaccent.go) through the row-start table on the prompt memo; the cold path stays as the test oracle.
**Regression guard.** `caretVisualRow` is a `lineEditor` method reached only through `lineEditor.wheelRows` (from `Model.draftWheel`, mouse.go), which cannot see `promptEditor.rowCount`: `Model.draftWheel` passes the prompt memo's row-start lookup into `wheelRows`/`caretVisualRow`, or both move to `promptEditor`; the cold `lineEditor` form stays as the oracle mouse_test.go:8022 calls. The Goal reads as the end state: the accent spans and the caret row are read from the per-line row-start table, and a View of an unchanged draft calls `wrapRowStarts` zero times (the caret row runs on a wheel notch, not in View).
**Files:** internal/tui/lineeditor.go; internal/tui/inputaccent.go; internal/tui/prompteditor.go; internal/tui/mouse.go; internal/tui/inputaccent_test.go; internal/tui/lineeditor_test.go
**Read first:** internal/tui/inputaccent.go — Model.accentTokens, inputCellSpans; internal/tui/lineeditor.go — lineEditor.caretVisualRow, lineEditor.wheelRows; internal/tui/mouse.go — Model.draftWheel; internal/tui/prompteditor.go — promptEditor.rowCount; internal/tui/mouse_test.go — TestWheelOverAnOverflowingPromptBoxScrollsTheDraft
**Tests:** caret row and accent spans equal the cold computation over the item-4 edit property set; a counter test (the memo instance's counter, item 3) that a View with 20 accent tokens in a 400-line draft calls `wrapRowStarts` zero times when the draft is unchanged; a wheel notch over a long draft places the caret from the row-start table (`TestWheelOverAnOverflowingPromptBoxScrollsTheDraft` green); prompt-box golden frames green; `BenchmarkPromptKeyLongDraft/view` before/after.
**Acceptance:**
- `go test -race -count=1 -run 'Caret|Accent|PromptBox|Golden|WheelOverAnOverflowingPromptBox' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPromptKeyLongDraft' -benchmem ./internal/tui/`
**Commit:** `perf(tui): place the caret and accents from the draft's row starts`

## 6. Stop re-sizing an unchanged prompt box on every key — ✅ DONE (2026-12-11)

NOTES (2026-12-11): layout() now sizes the box through the new `promptEditor.resize(width, height) bool` (prompteditor.go). It calls SetWidth or SetHeight only for a dimension that differs from the widget's Width()/Height(), counts each call in `promptEditor.resizes` (for the tests), and reports whether either moved, which still gates `reseatInput`. Skipping is safe because SetWidth with no DynamicHeight does no repositioning, and SetHeight at the same height only repeats the repositioning that the last widget Update, `setValue`'s MoveToEnd (recall, ask-restore) or `seatCaret`'s closing SetHeight already ran on the same state. Those explicit re-clamps, and `wheelRows`' SetHeight(Height()), are unchanged.
NOTES (2026-12-11): Value() threshold met. Item 3's NOTES did not give Value()'s share, so it was profiled here at d466145a1: `textarea.Model.Value` was 17% of the update sub-benchmark (0.31 s of 1.78 s) and 15% of view. Per key it ran 5 times in handleKey → recomputeAutocomplete (the empty-box backspace check, recomputeAutocomplete, caretByteOffset twice, computeAutocomplete), plus once per `contentRows` call in layout and settle. Now `recomputeAutocomplete()` and `computeAutocomplete(caret)` are wrappers over the new `recomputeAutocompleteFor(value)` and `computeAutocompleteIn(value, caret)`, and `caretByteOffset()` wraps the new `lineEditor.caretByteOffsetIn(value)`, so the test call sites are untouched. editDraft keeps calling the wrapper, which reads the value once after the edit; the read cannot happen in handleKey because the edit happens inside editDraft. The skill-hint path (`scheduleSkillHints(value)`) already took the value, so suggestband.go is unchanged. handleKey's empty-box check now tests `LineCount() <= 1` first, so a multi-line draft is not joined. After the change, Value() is 12% of the update sub-benchmark. What is left is the `contentRows` reads in layout and settle, which are outside this item's scope.
NOTES (2026-12-11): tests. New `TestPromptKeyLeavesAnUnchangedBoxUnresized` (a one-line box and the 400-line capped draft) asserts 0 resize calls for a key that keeps the size. It fails with 2 calls per key when resize is forced to always set, which was checked by a temporary mutation. New `TestPromptKeyThatGrowsTheBoxResizesIt` asserts that the key wrapping a one-row draft onto a second row resizes the widget, grows the box to 2 rows and leaves it scrolled to 0. The acceptance pattern (Recall|AskGivesTheBorrowedDraftBack|AskDraftRestore|PromptKey|Caret|PromptScroll) passes under -race. A wider -run sweep (Autocomplete|SkillHint|Suggest|InputBox|Wheel|Ask|Backspace|Dropdown|Completion|Interject|Golden|Layout|Resize|Draft) also passes.
NOTES (2026-12-11): before (Pi 5, no -race, d466145a1): BenchmarkPromptKeyLongDraft/update 16.4 ms/op, 2.82 MB/op, 28135 allocs/op; /view 31.2 ms/op, 4.88 MB/op, 54866 allocs/op. After: /update 14.5 ms/op, 2.25 MB/op, 23653 allocs/op; /view 30.2 ms/op, 4.30 MB/op, 50432 allocs/op. Against item 3's baseline (/update 21.4 ms/op, /view 37.3 ms/op) this is -32% and -19%.

Depends on item 5.

**What:**
**Goal:** a keystroke that leaves the prompt box's height and width unchanged calls neither `SetHeight` nor `SetWidth` on the textarea, except where a stale scroll window must be re-clamped (recall, ask-restore); a recalled or restored draft still seats its caret on screen. When item 3's profile shows `textarea.Value()` at ≥ 5% of per-key CPU, the key path reads the draft once per key and passes it down.
**Approach (assumed at the header base):** in `layout`, compare with the textarea's current `Height()`/`Width()` before setting; keep the deliberate `SetHeight(Height())` re-clamp after a recall (lineeditor.go) as an explicit call. Under the threshold, thread one `Value()` through `handleKey` → `editDraft` → `recomputeAutocomplete` and the skill-hint path; under it, a NOTES line records the share instead.
**Regression guard.** The Goal keeps only the resize half, which Acceptance checks; the `Value()` threshold and its profile condition (item 3's profile) live in Approach and the NOTES line. If one `Value()` is threaded through, today's `recomputeAutocomplete`/`computeAutocomplete` (autocomplete.go) and `recomputeSkillHints` call (suggestband.go) signatures stay as wrappers over new value-taking forms, so the ~59 test call sites are untouched.
**Files:** internal/tui/model.go; internal/tui/lineeditor.go; internal/tui/prompteditor.go; internal/tui/autocomplete.go; internal/tui/suggestband.go; internal/tui/lineeditor_test.go
**Read first:** internal/tui/model.go — Model.layout, Model.inputRows, Model.handleKey; internal/tui/lineeditor.go — lineEditor.reseatInput, lineEditor.seatCaret, lineEditor.setValue; internal/tui/ask.go — Model.restoreAskDraft; internal/tui/autocomplete.go — Model.recomputeAutocomplete, Model.computeAutocomplete
**Closes:** long-draft-rewrapped
**Tests:** a counter or fake-height test that a plain keystroke does not re-size the textarea; recall of a long draft and ask-restore seat the caret visibly (existing recall tests, `TestAskGivesTheBorrowedDraftBack` and `TestAskDraftRestoreDropsAStaleSelection` green); `BenchmarkPromptKeyLongDraft` final numbers against item 3's baseline recorded.
**Acceptance:**
- `go test -race -count=1 -run 'Recall|AskGivesTheBorrowedDraftBack|AskDraftRestore|PromptKey|Caret|PromptScroll' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkPromptKeyLongDraft' -benchmem ./internal/tui/`
**Commit:** `perf(tui): leave an unchanged prompt box un-resized on a keystroke`

## 7. Fill every side-panel section in the panel benchmark — ✅ DONE (2026-12-11)

NOTES (2026-12-11): BenchmarkSidePanelView before the fixture change (changed files only): panel=auto 1.31 ms, 128.8 KB, 3,486 allocs; panel=off 1.41 ms, 125.3 KB, 3,800 allocs. After (every section live — the baseline items 8 and 9 measure against): panel=auto 1.85 ms, 154.7 KB, 4,088 allocs; panel=off 1.46 ms, 126.9 KB, 3,940 allocs (Pi 5, no -race).
NOTES (2026-12-11): the fixture adds panelBenchSectionEvents (everySectionEvents plus a second running sub-agent and one finished inside the linger) and puts the bench panel on the panelNow clock so the sub-agent rows are deterministic; at 160×40 the Changed files section paints its header but its rows are squeezed out by the other four sections' rows.

**What:**
**Goal:** `BenchmarkSidePanelView`'s fixture shows sub-agents (some running), unfinished tasks, a context fill of 50% or more and a failed MCP server next to the changed files, and its before numbers are recorded.
**Approach (assumed at the header base):** extend `sidePanelBenchModel` (sidepanel test files). Test-only.
**Regression guard.** Widen `everySectionEvents` and `panelDelegationCall` to `testing.TB` (or inline their events) so `sidePanelBenchModel` can use them.
**Files:** internal/tui/sidepanel_test.go
**Read first:** internal/tui/sidepanel_test.go — sidePanelBenchModel, BenchmarkSidePanelView, everySectionEvents, panelText, isPanelHeaderText; internal/tui/sidepanel_test.go — panelDelegationCall, panelUsageReading, panelMCPEvents; internal/tui/sidepanel.go — panelSectionsIn
**Tests:** the extended benchmark; a test asserting the fixture's frame shows all five section headers.
**Acceptance:**
- `go test -race -count=1 -run 'SidePanel' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkSidePanelView' -benchmem ./internal/tui/`
**Commit:** `test(tui): fill every side-panel section in the panel benchmark`

## 8. Repaint the tasks and MCP sections only when they change — ✅ DONE (2026-12-11)

NOTES (2026-12-11): the new shared paint-input key is `panelPaintKey` (panelframe.go): content width, chrome, glyph set, width authority, padPrompts and the spinner style. `Model.panelPaintKeyIn(geometry)` builds it. `panelFilesKey` now embeds it as its `paint` field in place of the same six fields it held inline, so changed files, tasks, MCP and item 9's sections all use one key. The tasks and MCP memos are one generic `panelRowsPaint[R comparable]`. It compares the derived `sidepanel.View` by value (rows with `slices.Equal`, summary, live rule) plus the key. Each memo counts its own fresh paints (`paints`), so the new tests run in parallel. `panelMemo.clear()` (a scheme or glyph-set switch) drops both paints and keeps the counts. The MCP View is built from `mcpServers.Rows()` and `IsLive()`, and its summary is derived from the rows inside the paint.
NOTES (2026-12-11): the tests went into sidepanel_test.go beside the changed-files memo tests, which hold the fixtures. panelframe_test.go was not changed: `TestPanelSectionsPaintOncePerView` passes as it is. New tests: `TestPanelMemoTasksAndMCPHitOnAnUnchangedView` checks that two unchanged Views give 0 fresh paints of either section and a frame equal to a cold one. `TestPanelMemoTasksAndMCPFollowChanges` covers a task added, a task completed, tasks re-scoped by opening a sub-agent's Run view, an MCP server failing, a server recovering, a live `ui.spinner` switch from classic to snake (both sections) and a scheme switch (both sections). In each case the paint differs from the warm one and equals a cold one. Dropping the spinner from the key makes the test fail; this was checked by a temporary mutation. The acceptance pattern `SidePanel|PanelSection|PanelMemo` passes under -race, and so does `PanelChangedFiles|PanelFrame|Golden`.
NOTES (2026-12-11): consequential edit — internal/tui/model.go: made necessary by the panelMemo field comment naming only the changed-files section.
NOTES (2026-12-11): BenchmarkSidePanelView (Pi 5, no -race, -count=3), before at 4cc361f7d: panel=auto 1.81-1.84 ms/op, 155 KB/op, 4088 allocs/op; panel=off 1.44 ms/op, 128 KB/op, 3940 allocs/op. After: panel=auto 1.67-1.69 ms/op, 151 KB/op, 3931 allocs/op; panel=off 1.49-1.86 ms/op (noisy), 128 KB/op, 3940 allocs/op. panel=auto is -8% time and 157 fewer allocations per View (-3.8%). The off figures are noisy on this box.

Depends on item 7.

**What:**
**Goal:** the side panel's tasks and MCP section bodies are painted once and reused until their derived rows or their paint inputs (content width, chrome, glyphs, measure, padPrompts, scheme) change; the panel frame equals a cold paint (`m.panelMemo = nil`) after each input moves.
**Approach (assumed at the header base):** extend `panelMemo` (panelframe.go) beside `filesSection`, keyed on each section's derived View compared by value plus the paint inputs; `panelSectionIn` (sidepanel.go) consults it; cleared wherever `panelMemo.clear()` already runs. Section bodies only; headers, `panelLayout` and stops are not memoised. Update the doc.go panel-memo paragraph.
**Regression guard.** The shared panel-memo paint-input key includes the spinner style (`ui.spinner`, read by `panelLeadWidth`), and item 9 reuses that key.
**Files:** internal/tui/panelframe.go; internal/tui/sidepanel.go; internal/tui/panelframe_test.go; internal/tui/sidepanel_test.go; internal/tui/doc.go
**Read first:** internal/tui/panelframe.go — panelMemo, panelFilesKey, filesSection, clear; internal/tui/sidepanel.go — panelSectionIn, panelTaskRow, panelMCPRowIn, panelBodyLeadIn, panelLeadWidth; internal/tui/panelframe_test.go — TestPanelSectionsPaintOncePerView
**Tests:** per section: a memo hit across two unchanged Views, and a cold-paint match after a task is added, completed and re-scoped, after an MCP server fails and recovers, and after a live `ui.spinner` switch; a scheme switch repaints both; `TestPanelSectionsPaintOncePerView` green.
**Acceptance:**
- `go test -race -count=1 -run 'SidePanel|PanelSection|PanelMemo' ./internal/tui/`
**Commit:** `perf(tui): repaint the panel's tasks and MCP sections only on change`

## 9. Repaint the sub-agents and usage sections only when they change — ✅ DONE (2026-12-11)

NOTES (2026-12-11): The sub-agent rows are first reduced to what their painted row shows (`panelSubAgentShown`, panelframe.go): name, phase, waiting, the displayed elapsed string (`panelElapsed`), the displayed fill percentage, whether it is the run Run view shows, and the tinted spinner frame. The spinner frame is set only on a running row that is not waiting. The memo key is that list of rows plus summary, live rule and item 8's `panelPaintKey`, reusing item 8's generic `panelRowsPaint`. The row painter `paintPanelSubAgent` now paints from that reduced row, so the key and the paint come from one derivation. `panelSubAgentRowIn` keeps its signature and goes through it. The section's `subAgents` field (which a click reads the run from) is always set to this frame's rows, not the memo's.
NOTES (2026-12-11): The usage memo is `panelUsagePaint`, keyed on `panelUsageKey`: the `UsageView` compared by value (fill, split, totals, summary, live rule), `m.currency()` and `panelPaintKey`. `panelMemo.clear()` drops both new paints. Comments naming the memo's sections were updated in panelframe.go (`panelMemo`, `panelRowsPaint`), sidepanel.go (`panelSectionIn`), doc.go and model.go.
NOTES (2026-12-11): consequential edit — internal/tui/model.go: made necessary by the panelMemo field comment naming only the changed-files, tasks and MCP sections.
NOTES (2026-12-11): panelframe_test.go was not changed; `TestPanelSectionsPaintOncePerView` passes as it is. New tests in sidepanel_test.go: `TestPanelMemoSubAgentsAndUsageHitWithinAShownSecond` (0 fresh paints after a 300 ms tick beside a running row, and after a spinner frame with no running row; frame equals cold). `TestPanelMemoSubAgentsAndUsageFollowChanges` covers a sub-agent starting, a second ticking, the spinner frame turning beside a running row, the sub-agent finishing, its linger running out (paint unchanged, frame equals cold), its run opening in Run view, the fill moving, the reading turning stale under an estimate of the same size, a ContextCostEvent moving the split with the fill unchanged, a currency change, a `ui.spinner` switch while only done and queued rows remain (both sections), and a scheme switch (both). Temporary mutations (currency dropped from the usage key; the spinner frame never set on the shown row) made the tests fail. Acceptance `SidePanel|PanelSection|PanelMemo|Linger` passes under -race, and so does `PanelChangedFiles|PanelFrame|Golden|PanelStop|SubAgent|Usage`. golangci-lint reports 0 issues on internal/tui.
NOTES (2026-12-11): BenchmarkSidePanelView (Pi 5, no -race, -count=3). Item 7's baseline at 4cc361f7d: panel=auto 1.81-1.84 ms/op, 155 KB/op, 4088 allocs/op. Before this item at eba365a22: panel=auto 1.67-1.97 ms/op, 151 KB/op, 3931 allocs/op; panel=off 1.64-2.12 ms/op, 128 KB/op, 3940 allocs/op. After: panel=auto 1.56-1.75 ms/op, 149 KB/op, 3803 allocs/op; panel=off 1.42-1.43 ms/op, 128 KB/op, 3940 allocs/op. panel=auto has 128 fewer allocations per View than before this item (-3.3%) and 285 fewer than item 7's baseline (-7.0%). The times are noisy on this box.

Depends on item 8.

**What:**
**Goal:** the sub-agents and usage section bodies are reused until what they show changes: for sub-agents the rows with elapsed time as displayed (`panelElapsed`), the linger, run-view scope and, only while a row runs, the tinted spinner glyph; for usage the viewed fill (ctx fields, estimate state) and currency. The frame equals a cold paint after each input moves.
**Approach (assumed at the header base):** same `panelMemo` mechanism as item 8; the sub-agent key holds the displayed elapsed string, never the Duration, so a second boundary repaints and a sub-second frame does not.
**Regression guard.** Both keys reuse item 8's paint-input key, spinner style included. The usage key is the usage View (`UsageView`) compared by value — fill, split (`HasSplit`, System, Tools, History), totals, summary, IsLive — plus currency, not the fill alone: a `ContextCostEvent` moves the split with the fill unchanged. Every comment naming which panel sections the memo holds or that are "painted every frame" is updated, doc.go's panel-memo paragraph and the `panelMemo` comment included (`grep -n 'painted every frame\|paint memo\|panelMemo' internal/tui/*.go`).
**Files:** internal/tui/panelframe.go; internal/tui/sidepanel.go; internal/tui/doc.go; internal/tui/panelframe_test.go; internal/tui/sidepanel_test.go
**Read first:** internal/tui/sidepanel.go — panelSectionIn, panelSubAgentRowIn, panelElapsed, panelUsageRows, panelLeadWidth; internal/sidepanel/sidepanel.go — UsageView, UsageView.WithFill, lingerAfter; internal/tui/sidepanel_test.go — TestSidePanelRepaintsWhenTheSubAgentsLingerEnds
**Closes:** panel-sections-repaint
**Tests:** per section: memo hit across two Views within the same displayed second and spinner frame; cold-paint match after a sub-agent starts, ticks a second, finishes and lingers out, after a fill update, an estimate turning stale and a `ContextCostEvent`, and after a live `ui.spinner` switch with only done or queued sub-agent rows and with usage shown; `TestSidePanelRepaintsWhenTheSubAgentsLingerEnds` green; `BenchmarkSidePanelView` against item 7's baseline.
**Acceptance:**
- `go test -race -count=1 -run 'SidePanel|PanelSection|PanelMemo|Linger' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkSidePanelView' -benchmem ./internal/tui/`
**Commit:** `perf(tui): repaint the panel's sub-agents and usage only on change`

## 10. Split the markdown body render into independent segments — ✅ DONE (2026-12-11)

NOTES (2026-12-11): renderMarkdownBody = collapseBlankRuns over the whole text, then markdownSegments (segmenter) + renderMarkdownSegment (per-segment walker, starts in the segment's carried fence state); the empty `[""]` fallback is applied to the joined body. A cut is made only at a walk step start (every in-fence code line included) where the walk is inside a fence, or the line above has no unescaped pipe and is no delimiter row. Fence state is the walk's own (markdownStep), not a toggle.
NOTES (2026-12-11): deviation from "boundaries come from the walker's block starts" — to keep the segmenter from rendering tables every frame, a run of piped-or-delimiter lines with no fence-shaped line is stepped over whole (every walk through it, fitting or not, reaches the run's end as a block start outside a fence and no cut inside is safe); only a run carrying a fence-shaped line asks renderTable whether its tables fit. Mutation-checked: forcing "always fits" or dropping table handling from the segmenter fails TestMarkdownSegmentsMatchTheWholeBody.
NOTES (2026-12-11): the property test (render_test.go, old walker kept there as the oracle `wholeMarkdownBody`) checks every byte prefix of 10 fixtures at widths 8/24/80 (tables fit at 24/80, not at 8; the fence-with-pipe and chained-table fixtures got wider cells so the narrow width actually un-fits them), whole committed replies through renderEntryLines, a 256-line previewTail slide over a >296-line reply (cut at each line end and mid-line), and that segments partition the body into ≥2 parts.
NOTES (2026-12-11): BenchmarkRenderViewStreaming gained a "growing tail" sub-benchmark (16-byte tokens of paAnswer text, restart outside the timer at 32 KB); its `settled` builder was split out of `build` so the sub-benchmark streams onto a warmed scrollback. perfaudit_bench_test.go (listed in Files) needed no edit — the sub-benchmark only reuses its paAnswer.
NOTES (2026-12-11): benchmarks (Pi 5, no -race) before -> after: RenderViewStreaming cold 1608333 -> 1585091 ns/op (2193 -> 2270 allocs); warm 58266 -> 58709 ns/op (80 -> 82 allocs); run view 1407558 -> 1420183 ns/op; growing tail 1059949 -> 1092748 ns/op (170555 -> 185210 B/op, 2593 -> 2808 allocs) — the before cost item 11's memo targets; PerfAuditStream session=0 2538919 -> 2584353 ns/delta, session=300 2804543 -> 2824230 ns/delta (within noise; the small alloc rise is the per-segment output slices).

**What:**
Recast at the regression check (2026-12-11).
**Goal:** `renderMarkdownBody` is a segmenter plus a per-segment renderer, and joining the segments' output equals the previous whole-body render byte for byte at every prefix of a streamed reply; a growing-tail benchmark records the before cost.
**Approach (assumed at the header base):** a boundary before line i is safe when line i-1 is inside a fence, or outside a fence with no unescaped pipe; each segment carries the fence state it starts in. `collapseBlankRuns` runs over the whole window first; the empty-output `[""]` fallback applies to the joined body. Keep the old walker in the test file as the oracle. No memo yet.
**Regression guard.** A boundary before line i is also unsafe when line i-1 parses as a delimiter row (`parseDelimiterRow` ok); segment boundaries and the fence state come from the walker's own block starts (a fitting table ends where `matchTableBlock` says), never from a separate fence toggle; add both fixtures (one-column table with a pipe-less "---" delimiter; a fence line carrying a pipe right after a table) to the property test; add internal/tui/paintcache_test.go to Files; the growing-tail sub-benchmark's comment states why it differs from the fixed-tail one; the byte-identity property is checked over whole committed replies (`renderEntryLines` callers) as well as the 256-line preview window, since `renderMarkdownBody` serves both. The fixed-tail comment on `BenchmarkRenderViewStreaming` (paintcache_test.go:1155-1157) stands; the item yields to it and adds its sub-benchmark beside it. A boundary inside a fenced code body is safe, since `renderCodeBlock` renders each code line on its own (markdown.go); such a segment starts in the in-fence state the walker itself reached at that line, so "block starts" above includes the in-fence line boundaries. The property test's name contains "Markdown".
**Files:** internal/tui/markdown.go; internal/tui/render_test.go; internal/tui/paintcache_test.go; internal/tui/perfaudit_bench_test.go
**Read first:** internal/tui/markdown.go — renderMarkdownBody, collapseBlankRuns, renderCodeBlock; internal/tui/mdtable.go — matchTableBlock, parseDelimiterRow; internal/tui/render.go — renderEntryLines; internal/tui/paintcache_test.go — BenchmarkRenderViewStreaming; internal/tui/mdtable_test.go — TestTableStreamingDegradesToParagraphs
**Tests:** `TestMarkdownSegmentsMatchTheWholeBody`, a property test over every byte prefix of fixtures with fences, a partial fence line, a growing table, a one-column table with a pipe-less "---" delimiter, a fence line carrying a pipe right after a table, blank runs, lists, tabs and CJK, over whole committed replies and a 256-line window slide; `TestPreview*` green; a growing-32 KB-tail sub-benchmark of `BenchmarkRenderViewStreaming` (paintcache_test.go), its comment saying why it differs from the fixed tail, with before numbers.
**Acceptance:**
- `go test -race -count=1 -run 'Markdown|Preview|Golden|Table|Fenced|CollapsesBlank|Heading|List|PlainText|WidthNeverExceeds|EmptyMessage|WrappedSurfaces' ./internal/tui/`
- `go test -run '^$' -bench 'BenchmarkRenderViewStreaming|BenchmarkPerfAuditStream' -benchmem ./internal/tui/`
**Commit:** `refactor(tui): render a markdown body as independent segments`

## 11. Render only the streaming preview's changed segments — ✅ DONE (2026-12-11)

NOTES (2026-12-11): re-derived from "`previewBlock` (render.go) uses it" — since item 10 the per-segment loop the memo must sit in is renderMarkdownBody in markdown.go, so markdown.go gained renderMarkdownBodyThrough(memo, …) (renderMarkdownBody is it with a nil memo, which draws every segment), and render.go gained renderAnswer, the assistant-paint branch of renderEntryLines factored out so previewBlock paints the same rows through the memo while committed replies pass nil.
NOTES (2026-12-11): segmentMemo (paintcache.go) is held by pointer in paintCache.preview, keyed by one string built in a reused buffer — body width (after rail and marker), the theme's measure, the starting fence state, then the segment's lines — so a served segment allocates nothing; each render stamps the rows it uses with a generation and a sweep at the end of the body drops the rest. It counts drawn/served on its own and never touches paints.hits/misses/uncached; paintCache.clear() empties it. previewBlock keeps its blink parameter (unused, documented) so renderPreview and model.go stay as they were.
NOTES (2026-12-11): tests — TestPreviewDrawsOnlyTheSegmentATokenMoved (render_test.go: a last-line token draws 1 segment, serves the rest, the old segment is swept, paint == cold) and TestPaintCachePreviewSegmentsMatchAFullRepaint (paintcache_test.go: sameAsFullRepaint per delta over a sliding 256-line window with the memo serving, a scheme switch, a glyph switch, and a depth-1 delegate streaming the parent's words at the same frame width). Mutation-checked: removing the memo clear from paintCache.clear fails the scheme-switch case; dropping the width from the key fails the depth-1 case. The glyph-switch case cannot discriminate the memo (no markdown segment draws a glyph; the marker is added outside it) — it pins the frame only.
NOTES (2026-12-11): benchmarks (Pi 5, no -race) before -> after: RenderViewStreaming growing tail 1109003 -> 195896 ns/op (184116 -> 108604 B/op, 2784 -> 284 allocs); warm 59045 -> 56017 ns/op (82 -> 71 allocs); cold 1579745 -> 1585535; run view 1406771 -> 1457836 (noise); PerfAuditStream session=0 2562357 -> 1657738 ns/delta, session=300 2868407 -> 1924799 ns/delta; PerfAuditBlocks N=900 repaint 4777950 -> 4763449 ns/op, resize 103496388 -> 104388377 ns/op (untouched by this item, as expected).
NOTES (2026-12-11): the closing N=900 numbers were logged on repaint-linear-in-session with `capcom log`, as the item instructs (the issue stays open for the lazy-cold-paint design).

Depends on item 10.

**What:**
**Goal:** the streaming preview renders only the segments whose text, starting fence state, width or measure changed since the last paint; unused segments are dropped; every frame equals a nil-cache repaint, across a scheme switch too; `repaint-linear-in-session` carries a log line with `BenchmarkPerfAuditBlocks` `repaint` and `resize` at N=900 measured at the end of this plan.
**Approach (assumed at the header base):** a segment memo held by pointer in `paintCache`, keyed (width, measure, fence state, segment text), swept of entries unused by the last render; `previewBlock` (render.go) uses it; a segment-render counter for tests. Update the doc.go paint-cache paragraph. Record the closing numbers with `capcom log repaint-linear-in-session "<numbers>"`.
**Regression guard.** The segment memo keeps its own counters (the segment-render counter) and never touches `paints.hits`, `misses` or `uncached`, which `TestStreamSpliceMatchesAFullRepaint` and the `cacheableLaid`/misses pins count. `paintCache.clear()` also empties the segment memo, so a scheme or glyph switch never serves old SGR. The key's width is the width handed to the markdown body (after the rail and the marker, so depth is in it), not `previewBlock`'s width. Every comment saying the preview renders cold or uncached is updated, superseding render.go:1380-1384 (`grep -n -i 'cannot serve\|re-rendered on EVERY\|renders cold' internal/tui/*.go`).
**Files:** internal/tui/render.go; internal/tui/paintcache.go; internal/tui/render_test.go; internal/tui/paintcache_test.go; internal/tui/doc.go; .capcom/issues/tui-perf-leftovers/repaint-linear-in-session.md (written by `capcom log`)
**Read first:** internal/tui/render.go — previewBlock, renderEntryLines, previewTailLines; internal/tui/paintcache.go — paintCache, paintCache.clear; internal/tui/paintcache_test.go — TestStreamSpliceMatchesAFullRepaint, sameAsFullRepaint, coldRender, cacheableLaid; cmd/apogee/e2e_stream_splice_test.go — TestE2EStreamIntoALongSessionMatchesAColdRender
**Closes:** preview-markdown-rerendered
**Tests:** a delta touching only the last line renders one segment; `sameAsFullRepaint` per delta including a window slide, a scheme switch, a glyph switch and a delegate streaming at depth 1 at the same frame width; `TestStreamSpliceMatchesAFullRepaint` and `TestE2EStreamIntoALongSessionMatchesAColdRender` (cmd/apogee) green; `BenchmarkPerfAuditStream` and the item-10 sub-benchmark before/after.
**Acceptance:**
- `go test -race -count=1 -run 'Preview|Splice|PaintCache|Markdown' ./internal/tui/`
- `go test -race -count=1 -run 'TestE2EStreamIntoALongSessionMatchesAColdRender' ./cmd/apogee/`
- `go test -run '^$' -bench 'BenchmarkPerfAuditStream|BenchmarkRenderViewStreaming|BenchmarkPerfAuditBlocks' -benchmem ./internal/tui/`
- `capcom show repaint-linear-in-session` shows the N=900 `repaint`/`resize` log line
**Commit:** `perf(tui): render only the streaming preview's changed segments`
