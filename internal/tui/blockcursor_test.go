package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
)

// The chord that opens the walk. Alt rather than a bare key because ↑/↓ are already the prompt's
// (recall, the caret), which is the whole reason the cursor is modal.
func keyAltUp() tea.KeyPressMsg   { return tea.KeyPressMsg{Code: tea.KeyUp, Mod: tea.ModAlt} }
func keyAltDown() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModAlt} }

// cursorLine is the content line the highlight is standing on, with the mode asserted on the way —
// every claim below is about WHERE the cursor is, so a test that lost the mode must say that rather
// than compare a zero line against one.
func cursorLine(t *testing.T, m Model) int {
	t.Helper()
	if !m.cursor.active {
		t.Fatal("the block cursor is not active")
	}
	return m.cursor.line
}

// TestBlockCursorEntersAtTheEndItsKeyPointsAwayFrom is the way in (design call 7): the mode is
// entered by ⌥↑/⌥↓ alone, and because the cursor arrives from OUTSIDE the transcript each key lands
// on the end it is pointing away from — ⌥↑ on the newest block, ⌥↓ on the oldest.
func TestBlockCursorEntersAtTheEndItsKeyPointsAwayFrom(t *testing.T) {
	t.Parallel()

	base := modelWithToolGroup(t)
	// The run folds under the umbrella, so its member rows are stops only under an OPEN type row —
	// entries[0] is the prompt, so the run's head is entries[1].
	if !base.transcript.setTypeExpanded(1, true) {
		t.Fatal("setTypeExpanded(1, true) = false; want the run's type row open")
	}
	base.refreshViewport()
	stops := cursorStops(base.lineTargets, base.pads)
	if len(stops) < 2 {
		t.Fatalf("setup: the fixture offers %d stops, too few to tell the two ends apart", len(stops))
	}

	if m := step(t, base, keyAltUp()); cursorLine(t, m) != stops[len(stops)-1] {
		t.Errorf("⌥↑ entered at line %d, want the last stop %d", m.cursor.line, stops[len(stops)-1])
	}
	if m := step(t, base, keyAltDown()); cursorLine(t, m) != stops[0] {
		t.Errorf("⌥↓ entered at line %d, want the first stop %d", m.cursor.line, stops[0])
	}
	if base.cursor.active {
		t.Error("the fixture itself came back with the mode on: a test above mutated shared state")
	}
}

// TestBlockCursorWalksOneStopPerSurface is the difference between a pointer and a cursor: a block
// marks every line it paints for its own entry, so a click lands anywhere on it, but the walk stops
// ONCE per surface rather than crawling line by line through it. A single tool block IS one surface
// — its header, its leader row and, open, every body row and the see-less footer closing them — so
// it offers exactly one stop in either state, beneath the one its group of one's header offers for
// the fold, and movement clamps at the two ends instead of wrapping. The collapsed paint offers no
// third: the `+N more lines` count rides the leader row's outcome slot now rather than a marker line
// of its own (collapsedRemainder).
func TestBlockCursorWalksOneStopPerSurface(t *testing.T) {
	t.Parallel()

	m := modelWithToolBlock(t, "ok   a\nok   b\nok   c\nPASS")
	fold := markedLine(t, m, targetUmbrella)
	header := markedLine(t, m, targetHeader)
	if got := cursorStops(m.lineTargets, m.pads); !slices.Equal(got, []int{fold, header}) {
		t.Fatalf("the collapsed block offers stops %v, want its group header at %d and the block's header at %d",
			got, fold, header)
	}

	m = step(t, m, keyAltUp())
	if got := cursorLine(t, m); got != header {
		t.Fatalf("⌥↑ entered at line %d, want the block's only stop at %d", got, header)
	}

	m = step(t, m, keyEnter())
	if !blockExpanded(t, m, header) {
		t.Fatal("⏎ on the block's stop did not open it")
	}
	if got := cursorStops(m.lineTargets, m.pads); !slices.Equal(got, []int{fold, header}) {
		t.Errorf("the open block offers stops %v, want its group header at %d and its header at %d — its "+
			"body rows are the same surface", got, fold, header)
	}

	m = step(t, m, keyDown())
	if got := cursorLine(t, m); got != header {
		t.Errorf("↓ at the last stop moved to line %d, want it clamped at %d", got, header)
	}

	m = step(t, m, keyUp())
	if got := cursorLine(t, m); got != fold {
		t.Errorf("↑ from the block's header moved to line %d, want its group header at %d", got, fold)
	}

	m = step(t, m, keyUp())
	if got := cursorLine(t, m); got != fold {
		t.Errorf("↑ at the first stop moved to line %d, want it clamped at %d", got, fold)
	}
}

// TestBlockCursorWalksTheDeepestVisibleLevel is the umbrella's own claim (design call 7): the cursor
// walks the same surfaces the mouse has, at whatever level the painter marked them, so a
// super-group shut to its type rows offers its header — the fold's own stop (targetUmbrella) — and
// its type rows and nothing else; opening one adds ITS members to the walk, where a level that is
// folded away paints no lines and so has no stops at all.
func TestBlockCursorWalksTheDeepestVisibleLevel(t *testing.T) {
	t.Parallel()

	m := modelWithSuperGroup(t)
	stops := cursorStops(m.lineTargets, m.pads)
	if len(stops) == 0 || m.lineTargets[stops[0]].kind != targetUmbrella {
		t.Fatalf("a shut umbrella's first stop is %v, want its header as the fold's targetUmbrella", stops)
	}
	for _, line := range stops[1:] {
		if got := m.lineTargets[line].kind; got != targetType {
			t.Fatalf("a shut umbrella offers a %v stop at line %d, want its type rows alone past the header", got, line)
		}
	}

	// The last type row is the Terminal run (entry 3, the second of the two runs the fixture folds).
	m = step(t, m, keyAltUp())
	run := m.lineTargets[cursorLine(t, m)]
	if run.kind != targetType {
		t.Fatalf("⌥↑ entered on a %v stop, want the umbrella's last type row", run.kind)
	}

	m = step(t, m, keyEnter())
	if !m.transcript.entries[run.entry].typeExpanded {
		t.Fatal("⏎ on a type row did not open the run it heads")
	}

	m = step(t, m, keyDown())
	deeper := m.lineTargets[cursorLine(t, m)]
	if deeper.kind != targetHeader || deeper.entry != run.entry {
		t.Errorf("↓ from the opened type row reached %+v, want the run's first member row (entry %d)", deeper, run.entry)
	}
}

// TestBlockCursorScrollsTheViewToFollowIt is the other half of a walk that leaves the screen: the
// transcript scrolls to wherever the cursor has gone, so every step of the walk is a step the human
// can see — including under the sticky header, whose frozen prompt rows the cursor must land below
// rather than behind.
func TestBlockCursorScrollsTheViewToFollowIt(t *testing.T) {
	t.Parallel()

	m := modelWithLongToolGroup(t, 30)
	stops := cursorStops(m.lineTargets, m.pads)
	if len(stops) < m.transcriptRows() {
		t.Fatalf("setup: %d stops fit inside %d rows — the walk never leaves the screen", len(stops), m.transcriptRows())
	}

	m = step(t, m, keyAltUp())
	bottom := m.viewport.YOffset()
	for i := 1; i < len(stops); i++ {
		m = step(t, m, keyUp())
		row := m.blockCursorRow()
		if row < 0 {
			t.Fatalf("step %d walked the cursor to line %d, which the view is not showing (offset %d)",
				i, m.cursor.line, m.viewport.YOffset())
		}
		if got := m.drawnLineAt(row); got != m.cursor.line {
			t.Fatalf("step %d put the cursor on row %d, which draws line %d, not %d", i, row, got, m.cursor.line)
		}
	}
	if m.viewport.YOffset() >= bottom {
		t.Errorf("the view never scrolled: offset %d after walking to the top, %d at the bottom", m.viewport.YOffset(), bottom)
	}
}

// modelWithLongToolGroup builds a ready idle model holding one prompt and count consecutive Runs,
// each with a body of its own — a group taller than the transcript's own row budget, which is what a
// walk needs to leave the screen.
func modelWithLongToolGroup(t *testing.T, count int) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser("check every package", nil)
	for i := range count {
		runCall(&m.transcript, fmt.Sprintf("c%d", i+1), fmt.Sprintf("go test ./pkg%d/...", i+1), "ok\nPASS", 0)
	}
	// The calls are ONE same-type run folded under the umbrella, so their rows are painted — and
	// walked — only under an OPEN type row; entries[0] is the prompt, so the run's head is
	// entries[1].
	if !m.transcript.setTypeExpanded(1, true) {
		t.Fatal("setTypeExpanded(1, true) = false; want the run's type row open")
	}
	m.refreshViewport()
	return m
}

// TestBlockCursorEnterTogglesWhatItStandsOn is ⏎'s whole meaning: it flips the surface under the
// highlight exactly as a click on that surface would, and the highlight stays on it — so a block
// opened by keyboard is closed by pressing ⏎ again, with no second gesture to find it.
func TestBlockCursorEnterTogglesWhatItStandsOn(t *testing.T) {
	t.Parallel()

	m := modelWithToolBlock(t, "ok   a\nok   b\nok   c\nPASS")
	header := markedLine(t, m, targetHeader)

	// ⌥↑ lands on the last stop: the call's own header, beneath its group of one's.
	m = step(t, m, keyAltUp())
	if cursorLine(t, m) != header {
		t.Fatalf("setup: the cursor is at line %d, not on the block's header at %d", m.cursor.line, header)
	}

	m = step(t, m, keyEnter())
	if !blockExpanded(t, m, header) {
		t.Fatal("⏎ on the block's header did not expand it")
	}
	if body := strings.Join(m.lines, "\n"); !strings.Contains(body, "PASS") {
		t.Fatalf("the expanded paint did not reach the viewport lines:\n%s", body)
	}
	if got := cursorLine(t, m); got != header {
		t.Errorf("the cursor moved to line %d over the toggle, want it still on the header at %d", got, header)
	}

	m = step(t, m, keyEnter())
	if blockExpanded(t, m, header) {
		t.Error("a second ⏎ did not close the block again")
	}
}

// TestBlockCursorKeysReturnToThePrompt is the way out, both of them (design call 7). esc leaves the
// walk and types nothing; a printable key leaves it AND lands in the box, so a human who starts
// writing mid-walk loses neither the letter nor a keystroke to the mode they were in.
func TestBlockCursorKeysReturnToThePrompt(t *testing.T) {
	t.Parallel()

	base := modelWithToolBlock(t, "ok   a\nok   b\nok   c\nPASS")

	t.Run("esc leaves the walk and types nothing", func(t *testing.T) {
		m := step(t, base, keyAltUp())
		m = step(t, m, keyEsc())
		if m.cursor.active {
			t.Error("esc did not leave the block-cursor mode")
		}
		if got := m.input.Value(); got != "" {
			t.Errorf("esc typed %q into the prompt", got)
		}
	})

	t.Run("a printable key leaves the walk and lands in the prompt", func(t *testing.T) {
		m := step(t, base, keyAltUp())
		m = step(t, m, keyRune('x'))
		if m.cursor.active {
			t.Error("a printable key did not leave the block-cursor mode")
		}
		if got := m.input.Value(); got != "x" {
			t.Errorf("the prompt holds %q — the key that ended the mode was swallowed by it", got)
		}
	})

	t.Run("⏎ inside the walk sends nothing", func(t *testing.T) {
		m := step(t, base, keyAltUp())
		m.input.SetValue("a message")
		m = step(t, m, keyEnter())
		if got := m.input.Value(); got != "a message" {
			t.Errorf("⏎ inside the walk submitted the draft (the box now holds %q)", got)
		}
	})
}

// TestBlockCursorHighlightsTheRowItStandsOn pins the paint: the cursor's row — and only it — carries
// the theme's selection field, the one tone the frame spends on "this is the thing you are pointing
// at" (design call 7), with the ▌ mark over its marker cell (ADR 0111 D6), and the text under the bar
// is otherwise unchanged.
func TestBlockCursorHighlightsTheRowItStandsOn(t *testing.T) {
	t.Parallel()

	m := modelWithToolBlock(t, "ok   a\nok   b\nok   c\nPASS")
	m = step(t, m, keyAltUp()) // the last stop: the call's own header, beneath its group of one's
	row := m.blockCursorRow()
	if row < 0 {
		t.Fatal("the cursor's line is not drawn on any transcript row")
	}

	view := m.View()
	lines := strings.Split(view.Content, "\n")
	if !strings.HasPrefix(strip(lines[row]), glyphCursorMark+" Terminal") {
		t.Fatalf("row %d reads %q, not the block header the cursor stands on under the ▌ mark", row, strip(lines[row]))
	}
	if !colorActive(m.th) {
		return // the styling is the rest of the claim, and this profile emits none
	}
	bar := styleSGR(m.th.selection)
	if !strings.Contains(lines[row], bar) {
		t.Errorf("the cursor's row carries no selection bar: %q", lines[row])
	}
	for i, line := range lines {
		if i != row && strings.Contains(line, bar) {
			t.Errorf("row %d carries the bar as well as the cursor's row %d: %q", i, row, line)
		}
	}
}

// TestBlockCursorYieldsItsKeysToAPendingDecision is the lockout this mode must never cause: an
// approval menu owns ↑/↓ and ⏎ for its own rows, so while one is up the walk holds neither the keys
// nor the highlight — and gets both back, on the line it was standing on, once the decision is taken.
func TestBlockCursorYieldsItsKeysToAPendingDecision(t *testing.T) {
	t.Parallel()

	m := modelWithToolBlock(t, "ok   a\nok   b\nok   c\nPASS")
	m = step(t, m, keyAltUp())
	line := cursorLine(t, m)
	painted := m.View().Content

	m.state = stateAwaitingApproval
	if _, _, handled := m.blockCursorKey(keyEnter()); handled {
		t.Error("the block cursor claimed ⏎ while an approval decision was pending")
	}
	if got := m.View().Content; strings.Contains(got, styleSGR(m.th.selection)) && colorActive(m.th) {
		t.Error("the cursor's bar is still painted while an approval decision is pending")
	}

	m.state = stateIdle
	if got := cursorLine(t, m); got != line {
		t.Errorf("the walk resumed at line %d, want the line %d it was suspended on", got, line)
	}
	if got := m.View().Content; got != painted {
		t.Error("the frame did not come back as it was before the decision interrupted the walk")
	}
}

// TestBlockCursorReachesTheLastBlockUnderAPane is the occlusion defect's keyboard face: the walk
// enters at the NEWEST block, and followBlockCursor scrolls to it through the same clamp the wheel
// obeys. While the widget carried the overlay-blind budget the last block sat under an open pane at
// every offset, so the scroll could not put it on a drawn row — the cursor entered on a line nobody
// could see and ⏎ refused it, which is the one gesture a reader answering a question needs most.
//
// The pane is the /usage report rather than a prompt: the walk stands down entirely while a decision
// is pending (blockCursorOwnsKeys), so a non-modal pane is what leaves the keys in the walk's hands
// with rows taken off the transcript all the same.
func TestBlockCursorReachesTheLastBlockUnderAPane(t *testing.T) {
	t.Parallel()

	m := newTestModel(t)
	m.transcript.reset()
	m.transcript.addUser("run the tests", nil)
	for i := range 40 { // deeper than the drawn rows, so the newest block is in the stranded band
		m.transcript.commitAssistant(fmt.Sprintf("reply line %02d", i), runRef{})
	}
	runCall(&m.transcript, "c1", "go test ./...", "ok   a\nok   b\nok   c\nPASS", 0)
	m.usagePane = usagePane{open: true} // what /usage does, minus the verb (usage.go)
	m.layout()

	drawn, budget := m.transcriptRows(), m.transcriptBudget()
	if drawn >= budget {
		t.Fatalf("setup: the report took no rows off the transcript (drawn %d, budget %d)", drawn, budget)
	}
	stops := cursorStops(m.lineTargets, m.pads)
	if len(stops) == 0 {
		t.Fatal("setup: the paint offers no cursor stops")
	}
	last := stops[len(stops)-1]
	if last < m.viewport.TotalLineCount()-drawn {
		t.Fatalf("setup: the newest stop is at line %d of %d, already inside the last %d drawn rows — "+
			"nothing to reach", last, m.viewport.TotalLineCount(), drawn)
	}

	m = step(t, m, keyAltUp())

	if got := cursorLine(t, m); got != last {
		t.Fatalf("⌥↑ entered at line %d, want the newest stop %d", got, last)
	}
	if row := m.blockCursorRow(); row < 0 {
		t.Fatalf("the cursor's line %d is on no drawn row: the scroll cannot bring the last block out "+
			"from under the pane (offset %d, %d drawn rows of %d lines)",
			last, m.viewport.YOffset(), drawn, m.viewport.TotalLineCount())
	}
	if blockExpanded(t, m, last) {
		t.Fatal("setup: the newest block is expanded before any ⏎; collapsed is the default")
	}

	m = step(t, m, keyEnter())

	if !blockExpanded(t, m, last) {
		t.Error("⏎ on the newest block did not open it — the cursor reached a row the toggle refuses")
	}
}

// modelWithRunningFanOut is a model mid-Exchange whose scrollback holds a ✦ Sub-agents umbrella over
// two delegations the engine stamped as it does live — scout-a (run-a) and scout-b (run-b), both
// started — so each member row names a run a stop can reach.
func modelWithRunningFanOut(t *testing.T, eng *fakeEngine) Model {
	t.Helper()
	m := newTestModelEng(t, eng, recallOpts(&fakeRecallHost{}))
	m.input.SetValue("survey the repo")
	m, _ = stepCmd(t, m, keyEnter())
	first := stampedDelegation(&m.transcript, runRef{}, "s1", "run-a", "scout-a")
	second := stampedDelegation(&m.transcript, runRef{}, "s2", "run-b", "scout-b")
	stampedPhase(&m.transcript, first, domain.SubAgentStarted, "")
	stampedPhase(&m.transcript, second, domain.SubAgentStarted, "")
	m.refreshViewport()
	if painted := strip(strings.Join(m.lines, "\n")); !strings.Contains(painted, "Sub-agents (2)") {
		t.Fatalf("setup: the two delegations are not under one ✦ Sub-agents umbrella:\n%s", painted)
	}
	return m
}

// cursorOnRun walks the block cursor up from the prompt until it stands on runID's row.
func cursorOnRun(t *testing.T, m Model, runID string) Model {
	t.Helper()
	m = step(t, m, keyAltUp())
	for range len(m.lineTargets) {
		if head, ok := m.navigation().runHead(); ok && head.spawnRunID == runID {
			return m
		}
		m = step(t, m, keyUp())
	}
	t.Fatalf("setup: the block cursor never stood on %s's row", runID)
	return m
}

// TestBlockCursorCtrlXStopsTheMemberRowItStandsOn pins `^x` on a ✦ Sub-agents umbrella's member row:
// it stops that row's run and no other, leaves the walk standing, and does nothing on a member that
// is already over.
func TestBlockCursorCtrlXStopsTheMemberRowItStandsOn(t *testing.T) {
	t.Parallel()

	t.Run("a running member", func(t *testing.T) {
		t.Parallel()
		eng := &fakeEngine{}
		m := cursorOnRun(t, modelWithRunningFanOut(t, eng), "run-a")

		m = step(t, m, keyCtrlX())

		if got := eng.stoppedChildren(); !slices.Equal(got, []string{"run-a"}) {
			t.Errorf("StopChild calls = %v; want only the row's run, run-a", got)
		}
		if !m.cursor.active {
			t.Error("^x ended the walk; the row is still there to read")
		}
		if m.inRunView() {
			t.Error("^x opened a run view; it stops the row, it does not open it")
		}
	})

	t.Run("a finished member", func(t *testing.T) {
		t.Parallel()
		eng := &fakeEngine{}
		m := modelWithRunningFanOut(t, eng)
		stampedPhase(&m.transcript, runRef{depth: 1, spawn: "s2", id: "run-b"}, domain.SubAgentFinished, "done")
		m.refreshViewport()
		m = cursorOnRun(t, m, "run-b")

		step(t, m, keyCtrlX())

		if got := eng.stoppedChildren(); len(got) != 0 {
			t.Errorf("StopChild calls = %v; want none — the run is over", got)
		}
	})
}

// TestBlockCursorHighlightsPaddedPromptRow is the padded prompt's stop: its ▄ half row opens the
// click surface but carries none of its words, so the cursor landing on a collapsible prompt stands
// on — and shades — the ❯ row beneath it, its ▌ mark over the ❯.
func TestBlockCursorHighlightsPaddedPromptRow(t *testing.T) {
	t.Parallel()

	m := modelWithHugePrompt(t)
	block := m.userBlocks[len(m.userBlocks)-1]

	m = step(t, m, keyAltUp())

	if got, want := cursorLine(t, m), block.start+1; got != want {
		t.Fatalf("the cursor stands on line %d (%q); want the ❯ row at %d", got, strip(m.lines[got]), want)
	}
	row := m.blockCursorRow()
	if row < 0 {
		t.Fatal("the cursor's line is not on screen")
	}
	if got := strings.Split(plain(m.View()), "\n")[row]; !strings.HasPrefix(got, glyphCursorMark+" alpha") {
		t.Errorf("the highlighted row reads %q; want the prompt's ❯ row as ▌ alpha", got)
	}
}

// paintLookups is how many times the paint cache has been asked for a block — the instrument for
// whether a gesture walked the scrollback at all: a repaint asks once per settled block, a park asks
// nothing.
func paintLookups(m Model) int {
	return m.transcript.paints.hits + m.transcript.paints.misses
}

// TestCursorMoveDoesNotRepaintTheTranscript pins a cursor step's cost against the scrollback: a walk
// that leaves the screen moves the view (followBlockCursor's park) and nothing renderView reads, so
// the step re-parks the offset over the lines already stored — not one paint-cache lookup — and the
// frame stays the one a full repaint lays.
func TestCursorMoveDoesNotRepaintTheTranscript(t *testing.T) {
	t.Parallel()
	m := step(t, paModel(t, 300), keyAltUp())
	lines, lookups, offset := m.lines, paintLookups(m), m.viewport.YOffset()

	scrolled := false
	for i := 0; i < 4*m.transcriptRows() && !scrolled; i++ {
		m = step(t, m, keyUp())
		scrolled = m.viewport.YOffset() != offset
	}

	if !scrolled {
		t.Fatalf("setup: the walk never left the screen (offset %d)", offset)
	}
	if m.blockCursorRow() < 0 {
		t.Errorf("the park left the cursor's line %d off the screen (offset %d)", m.cursor.line, m.viewport.YOffset())
	}
	if !sameLines(lines, m.lines) {
		t.Error("a cursor step replaced the transcript's lines: the scrollback was repainted for a move")
	}
	if got := paintLookups(m); got != lookups {
		t.Errorf("paint cache consulted by cursor steps: %d lookups → %d; want unchanged", lookups, got)
	}
	sameAsFullRepaint(t, "after the cursor scrolled the view", m)
}

// TestPanelJumpDoesNotRepaintTheTranscript pins a side-panel jump to an already-open block: the
// block's state is set to what it already holds, which moves no generation, so the jump only parks
// the view on the block — not one paint-cache lookup — and the frame stays the one a full repaint
// lays. It is asked of a group of one far up the scrollback and of a member of an umbrella's type
// row, the jump that also re-opens the type row; the first jump to each opens what it needs and is
// the setup, the second one, from elsewhere in the scrollback, is the claim.
func TestPanelJumpDoesNotRepaintTheTranscript(t *testing.T) {
	t.Parallel()
	base := paModel(t, 300)
	one := slices.IndexFunc(base.transcript.entries, func(e entry) bool { return e.kind == entryToolCall })
	head := len(base.transcript.entries)
	readCall(&base.transcript, "u1", "internal/a.go", 1, 40, 0)
	readCall(&base.transcript, "u2", "internal/b.go", 1, 40, 0)
	runCall(&base.transcript, "u3", "go vet ./...", "ok", 0)
	member := head + 2 // the second read's call: entries run call, result, call, result
	if base.transcript.entries[member].kind != entryToolCall {
		t.Fatalf("setup: entries[%d] is kind %v, want the second read's call", member, base.transcript.entries[member].kind)
	}

	for _, tc := range []struct {
		name  string
		entry int
		away  func(*Model) // stands the view somewhere the entry is not
	}{
		{"group of one", one, func(m *Model) { m.viewport.GotoBottom(); m.detached = false }},
		{"umbrella member", member, func(m *Model) { m.viewport.SetYOffset(0); m.detached = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jump := func(m Model) Model {
				next, _ := m.followPanelTarget(panelTarget{kind: panelTargetBlock, entry: tc.entry, run: m.viewedRun()})
				return next.(Model)
			}
			m := jump(base)
			tc.away(&m)
			offset := m.viewport.YOffset()
			lines, lookups, gen := m.lines, paintLookups(m), m.transcript.generation

			m = jump(m)

			if m.viewport.YOffset() == offset {
				t.Fatalf("setup: the jump did not move the view (offset %d)", offset)
			}
			if gen != m.transcript.generation {
				t.Errorf("the jump to an open block moved the generation %d → %d", gen, m.transcript.generation)
			}
			if !sameLines(lines, m.lines) {
				t.Error("the jump replaced the transcript's lines: the scrollback was repainted for a park")
			}
			if got := paintLookups(m); got != lookups {
				t.Errorf("paint cache consulted by the jump: %d lookups → %d; want unchanged", lookups, got)
			}
			if !slices.ContainsFunc(m.lineTargets[m.viewport.YOffset():], func(target lineTarget) bool {
				return target.kind != targetNone && target.entry == tc.entry
			}) {
				t.Errorf("the jump left entries[%d] above the view", tc.entry)
			}
			sameAsFullRepaint(t, "after the jump", m)
		})
	}
}
