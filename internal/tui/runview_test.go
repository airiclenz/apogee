package tui

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/scheme"
	"github.com/airiclenz/apogee/internal/testtime"
)

// The run view's own suite: what opens one, what leaves one, and what the frame says while one is
// open (ADR 0063). The paint itself is render_test.go's — everything here is about the WALK.

// modelWithRun is a ready idle model whose scrollback holds one finished delegation with a nested
// read behind it: the framed run a click or a ⏎ opens as a view. The prompt is entries[0] and the
// delegation heads at entries[1].
func modelWithRun(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser("survey the repo", nil)
	subAgentCall(&m.transcript, "s1", "survey", 0)
	readCall(&m.transcript, "r1", "a.go", 1, 5, 1)
	subAgentReport(&m.transcript, "s1", "all clear", 0)
	m.refreshViewport()
	return m
}

// modelWithRunUmbrella is modelWithRun with a Tools umbrella INSIDE the delegation: two reads then two
// Runs at depth 1 — modelWithSuperGroup's shape, one level down — under a threshold of one type
// row, so the umbrella the run view paints is LARGE (transcript.umbrellaIsLarge) and answers to the
// shared fold. It takes opts because the fold's write is the seam's (fakeSettingsHost), which
// modelWithRun's testOpts never wire. The prompt is entries[0], the delegation heads at 1 and the
// umbrella at 2.
func modelWithRunUmbrella(t *testing.T, opts Options) Model {
	t.Helper()
	opts.UI.ToolsFoldOver = 1
	m := newTestModelEng(t, &fakeEngine{}, opts)
	m.transcript.reset()
	m.transcript.addUser("survey the repo", nil)
	subAgentCall(&m.transcript, "s1", "survey", 0)
	readCall(&m.transcript, "r1", "a.go", 1, 5, 1)
	readCall(&m.transcript, "r2", "b.go", 1, 9, 1)
	runCall(&m.transcript, "t1", "go build ./...", "ok\nbuilt", 1)
	runCall(&m.transcript, "t2", "go test ./...", "ok\nPASS", 1)
	subAgentReport(&m.transcript, "s1", "all clear", 0)
	m.refreshViewport()
	return m
}

// enterOnLastBlock is the keyboard route in: ⌥↑ enters the block cursor on the LAST stop and ⏎ acts
// on what it stands on (blockcursor.go), which is the same reach a click takes.
func enterOnLastBlock(t *testing.T, m Model) Model {
	t.Helper()
	return step(t, step(t, m, keyAltUp()), keyEnter())
}

func TestRunViewOpensOnExpand(t *testing.T) {
	t.Parallel()

	t.Run("a framed run opens as a view, at its tail, with the block cursor gone", func(t *testing.T) {
		t.Parallel()

		m := modelWithRun(t)
		m = step(t, m, keyAltUp())
		if !m.cursor.active {
			t.Fatal("setup: ⌥↑ did not enter the block cursor, so ⏎ acts on nothing")
		}

		m = step(t, m, keyEnter())

		if got := m.viewedRun().spawn; got != "s1" {
			t.Fatalf("⏎ on the delegation opened run %q; want the run it heads", got)
		}
		if m.transcript.root.spawn != "s1" {
			t.Errorf("the transcript is rooted at %q; the view's paint is its whole mechanism", m.transcript.root.spawn)
		}
		if m.cursor.active {
			t.Error("the view opened with the block cursor still on: its highlight stood on a line that is gone")
		}
		if m.detached {
			t.Error("the view opened detached; it must follow the run's latest line")
		}
		if !m.viewport.AtBottom() {
			t.Error("the view opened away from the run's tail")
		}
		if body := strings.Join(m.lines, "\n"); !strings.Contains(body, "a.go") {
			t.Errorf("the view does not show the run's own entries:\n%s", body)
		}
	})

	t.Run("a running head with no entries behind it opens too", func(t *testing.T) {
		t.Parallel()

		m := newTestModel(t)
		m.transcript.reset()
		m.transcript.addUser("survey the repo", nil)
		subAgentCall(&m.transcript, "s1", "survey", 0)
		subAgentStarted(&m.transcript, "s1", 1)
		m.refreshViewport()

		m = enterOnLastBlock(t, m)

		if got := m.viewedRun().spawn; got != "s1" {
			t.Fatalf("⏎ on a working delegation opened run %q; a child is addressable before its first entry lands", got)
		}
	})

	t.Run("a delegation that ran and left nothing keeps the inline toggle", func(t *testing.T) {
		t.Parallel()

		m := newTestModel(t)
		m.transcript.reset()
		m.transcript.addUser("survey the repo", nil)
		subAgentCall(&m.transcript, "s1", "survey", 0)
		subAgentReport(&m.transcript, "s1", "refused at the depth bound", 0)
		m.refreshViewport()

		m = enterOnLastBlock(t, m)

		if m.inRunView() {
			t.Error("a delegation with no run behind it opened a view; a view of nothing is a blank screen")
		}
		if !m.transcript.entries[1].expanded {
			t.Error("the unframed delegation did not take today's inline toggle instead")
		}
	})

	t.Run("a delegation reported by its phase alone keeps the inline toggle", func(t *testing.T) {
		t.Parallel()

		// A fan-out member that finished — here skipped, never started — before its group's results
		// burst: its finished phase is in and its result is not yet paired, so done is still false.
		// It left nothing behind it, so it is no run, exactly as the paired case above.
		m := newTestModel(t)
		m.transcript.reset()
		m.transcript.addUser("survey the repo", nil)
		subAgentCall(&m.transcript, "s1", "survey", 0)
		m.transcript.apply(domain.SubAgentPhaseEvent{
			EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
			Phase:     domain.SubAgentFinished,
			Result:    domain.ToolResult{CallID: "s1", Content: "not started", IsError: true},
		})
		m.refreshViewport()

		m = enterOnLastBlock(t, m)

		if m.inRunView() {
			t.Error("a delegation over before its burst opened a view; a view of nothing is a blank screen")
		}
		if !m.transcript.entries[1].expanded {
			t.Error("the unframed delegation did not take the inline toggle instead")
		}
	})

	t.Run("the sub-agent umbrella keeps its own click", func(t *testing.T) {
		t.Parallel()

		m := modelWithSubAgentGroup(t)
		header := memberRows(t, m, 1)[0] - 1 // the umbrella sits directly above the first member row
		if got := strip(m.lines[header]); !strings.Contains(got, "Sub-agents (3)") {
			t.Fatalf("setup: line %d is %q, not the umbrella header", header, got)
		}

		m = clickCell(t, m, 4, screenRow(t, m, header))

		if m.inRunView() {
			t.Error("a click on the umbrella opened a run view; the umbrella lists members, it is not one")
		}
		// The header's own click is the group's fold: it folds the list to its header line, and a
		// second click brings the list back to click a member of.
		if !m.transcript.blockFolded(1) {
			t.Error("a click on the umbrella did not fold the group to its header")
		}
		m = clickCell(t, m, 4, screenRow(t, m, header))
		memberRows(t, m, 3)
	})
}

// TestRunViewOwnHeadDoesNotReopenItself pins the one head the redirect must refuse: the view's own.
// A rooted paint spends its root's head on the breadcrumb and on the task row beneath it, and marks
// that row for the head (render.go) — so a run handed a task too tall to fit carries, inside itself,
// a click surface naming itself. Activating it must leave the stack alone: a second level of the run
// already on screen is a view esc has to be pressed twice to leave. The row's kind is what settles
// it — targetTask folds the task and asks the redirect nothing — and the guard inside the redirect
// stands behind that, for any reach that asks it about the run it is already showing.
func TestRunViewOwnHeadDoesNotReopenItself(t *testing.T) {
	t.Parallel()

	// Long enough to fold at 80 columns, so the task row is a click surface at all (promptCollapsedRows).
	const tallTask = "survey the repository from top to bottom and write down every package it holds, " +
		"what each one is for, which of them the TUI reaches into, and which of them reach back — " +
		"then say which of those edges look like the ones a newcomer would trip over first, and why"

	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser("survey the repo", nil)
	subAgentCall(&m.transcript, "s1", tallTask, 0)
	readCall(&m.transcript, "r1", "a.go", 1, 5, 1)
	subAgentReport(&m.transcript, "s1", "all clear", 0)
	m.refreshViewport()

	m = enterOnLastBlock(t, m)
	if got := m.viewedRun().spawn; got != "s1" {
		t.Fatalf("setup: ⏎ on the delegation opened run %q; want the run it heads", got)
	}

	task := markedLine(t, m, targetTask)
	if got := m.lineTargets[task].entry; got != 1 {
		t.Fatalf("setup: the first foldable row inside the view is marked for entry %d; want the head at 1, whose task it paints", got)
	}

	m = clickCell(t, m, 2, screenRow(t, m, task))

	if n := len(m.viewStack); n != 1 {
		t.Fatalf("a click on the view's own task row left %d levels open; want the one view that was already there", n)
	}
	if got := m.viewedRun().spawn; got != "s1" {
		t.Errorf("the click re-rooted the paint at %q; it stands on the run it was already showing", got)
	}

	m = step(t, m, keyEsc())

	if m.inRunView() {
		t.Errorf("one esc left %d level(s) open; the click stacked a duplicate of the run on itself", len(m.viewStack))
	}
}

// TestRunViewOpenRunAtRefusesTheViewedRunsOwnHead pins the guard itself, which no click can reach.
// The test above proves the ROW is safe — a rooted paint marks the view's own task targetTask, so
// activating it folds the task and asks the redirect nothing — and that is exactly why deleting
// [Model.openRunAt]'s `m.viewedRun() == ref` refusal leaves it green. The guard stands behind the
// row for any OTHER reach that hands the redirect the run already on screen, so it is asserted
// where that reach is: at the seam, called directly with the viewed run's own head.
func TestRunViewOpenRunAtRefusesTheViewedRunsOwnHead(t *testing.T) {
	t.Parallel()

	m := enterOnLastBlock(t, modelWithRun(t))
	if got := m.viewedRun().spawn; got != "s1" {
		t.Fatalf("setup: ⏎ on the delegation opened run %q; want the run it heads", got)
	}
	head, ok := runHeadAt(m.transcript.entries, m.viewedRun())
	if !ok {
		t.Fatal("setup: the transcript holds no head for the run on screen, so there is no self-redirect to ask about")
	}
	before := len(m.viewStack)

	m, opened := m.openRunAt(head)

	if opened {
		t.Error("openRunAt opened the run already on screen; a second level of it leaves esc to be pressed twice to leave one view")
	}
	if n := len(m.viewStack); n != before {
		t.Fatalf("the refused redirect left %d level(s) open; want the %d that were already there", n, before)
	}
	if got := m.viewedRun().spawn; got != "s1" {
		t.Errorf("the refused redirect re-rooted the paint at %q; it stands on the run it was already showing", got)
	}
}

// seeMoreCount reads the number a collapsed prompt's see-more marker advertises off the row carrying
// it — the claim the fold makes to the reader, taken from the marker's own wording (promptSeeMore)
// rather than from a literal spelled twice.
func seeMoreCount(t *testing.T, row string) int {
	t.Helper()
	open := strings.SplitN(promptSeeMoreFormat, "%s", 2)[0]
	i := strings.Index(row, open)
	if i < 0 {
		t.Fatalf("row %q carries no see-more marker, so it advertises nothing to open", row)
	}
	count := row[i+len(open):]
	if j := strings.IndexByte(count, ' '); j >= 0 {
		count = count[:j]
	}
	n, err := strconv.Atoi(count)
	if err != nil {
		t.Fatalf("the see-more marker in %q counts %q, which is not a number", row, count)
	}
	return n
}

// TestRunViewTaskFoldOpensWhatItAdvertises is the marker's promise kept. A rooted paint folds the
// task its run was handed by the ordinary prompt rule (render.go), and that rule paints a see-more
// marker counting the rows it holds back — so activating that row must show exactly those rows.
// While the fold borrowed the HEAD's block state it could not: setExpanded refuses that flag on a
// framed run, which is what keeps a delegation to the two shapes ADR 0063 gives it, and the view was
// left advertising a click nothing would answer. The fold has a state of its own now
// (entry.taskExpanded), and the flag it must NOT have started writing is pinned here beside it —
// that one is the inline rail this plan deleted.
func TestRunViewTaskFoldOpensWhatItAdvertises(t *testing.T) {
	t.Parallel()

	// Tall enough at 80 columns to hide several rows behind the marker, and ending in a word that
	// appears nowhere else, so "did the hidden rows come out?" is one lookup (promptCollapsedRows).
	const lastWord = "loosestrife"
	const tallTask = "survey the repository from top to bottom and write down every package it holds, " +
		"what each one is for, which of them the TUI reaches into, and which of them reach back — " +
		"then say which of those edges look like the ones a newcomer would trip over first, and why; " +
		"finish by naming the three files you would read first tomorrow morning, in order, and give " +
		"each of them one sentence saying what it would tell you, ending on the word " + lastWord

	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser("survey the repo", nil)
	subAgentCall(&m.transcript, "s1", tallTask, 0)
	readCall(&m.transcript, "r1", "a.go", 1, 5, 1)
	subAgentReport(&m.transcript, "s1", "all clear", 0)
	m.refreshViewport()

	m = enterOnLastBlock(t, m)
	if got := m.viewedRun().spawn; got != "s1" {
		t.Fatalf("setup: ⏎ on the delegation opened run %q; want the run it heads", got)
	}
	painted := func() string { return strip(strings.Join(m.lines, "\n")) }

	// The task block's ▄/▀ half rows carry its mark too, so every count below is the rows it shows
	// plus those two, and the marker row is the one above the closing ▀.
	const padRows = 2
	folded := markedRows(t, m, targetTask)
	if len(folded) != promptCollapsedRows+padRows {
		t.Fatalf("the folded task paints %d marked row(s), want the collapsed cap of %d and its two half rows", len(folded), promptCollapsedRows)
	}
	marker := folded[len(folded)-2]
	hidden := seeMoreCount(t, strip(m.lines[marker]))
	if hidden < 1 {
		t.Fatalf("setup: the folded task advertises %d hidden row(s); the fixture's task is not tall enough", hidden)
	}
	if strings.Contains(painted(), lastWord) {
		t.Fatalf("setup: the folded task already shows %q, so the marker is hiding nothing", lastWord)
	}

	m = clickCell(t, m, 2, screenRow(t, m, marker))

	opened := markedRows(t, m, targetTask)
	if want := promptCollapsedRows + hidden + 1 + padRows; len(opened) != want {
		t.Errorf("the marker advertised %d more row(s) and opening it painted %d marked row(s); want %d — the %d it already showed, the %d it counted, and the see-less row closing them",
			hidden, len(opened), want, promptCollapsedRows, hidden)
	}
	if !strings.Contains(painted(), lastWord) {
		t.Errorf("the opened task still hides %q, which its own marker counted:\n%s", lastWord, painted())
	}
	if last := strip(m.lines[opened[len(opened)-2]]); !strings.Contains(last, promptSeeLess) {
		t.Errorf("the opened task ends on %q, want the %q row that folds it again", last, promptSeeLess)
	}
	if last := strip(m.lines[opened[len(opened)-1]]); !strings.HasPrefix(last, glyphPadBelow) {
		t.Errorf("the opened task's last marked row is %q, want its ▀ half row", last)
	}

	// The fold is the view's own, and the rail ADR 0063 deleted stays deleted: the head's block
	// state is untouched, and it still refuses the flag that used to open that rail in place.
	if strings.Contains(painted(), subAgentOpenMarker) {
		t.Errorf("opening the task drew %q — the inline sub-agent rail, back from the dead:\n%s", subAgentOpenMarker, painted())
	}
	if m.transcript.entries[1].expanded {
		t.Error("opening the task wrote the head's expanded flag; that flag is the deleted inline rail's, not the view's")
	}
	if m.transcript.setExpanded(1, true) {
		t.Error("setExpanded(1, true) = true: the framed head takes the rail's flag again, and a replayed record could reopen the shape ADR 0063 removed")
	}

	m = clickCell(t, m, 2, screenRow(t, m, markedRows(t, m, targetTask)[0]))

	if again := markedRows(t, m, targetTask); len(again) != promptCollapsedRows+padRows {
		t.Errorf("the reopened task folds back to %d marked row(s), want the collapsed cap of %d", len(again), promptCollapsedRows)
	}
	if strings.Contains(painted(), lastWord) {
		t.Errorf("the task folded back but still shows %q:\n%s", lastWord, painted())
	}
}

func TestRunViewEscGoesOneLevelUp(t *testing.T) {
	t.Parallel()

	t.Run("esc returns to the level below, at the offset and follow it was left at", func(t *testing.T) {
		t.Parallel()

		// A scrollback taller than the viewport with the delegation part-way UP it, so "where the
		// human left it" is a real offset rather than a short transcript's only one — and so the
		// click that opens the view is a click that moved nothing.
		m := newTestModel(t)
		m.transcript.reset()
		for range 20 {
			m.transcript.addUser("survey the repo", nil)
		}
		subAgentCall(&m.transcript, "s1", "survey", 0)
		readCall(&m.transcript, "r1", "a.go", 1, 5, 1)
		subAgentReport(&m.transcript, "s1", "all clear", 0)
		for range 20 {
			m.transcript.addUser("and again", nil)
		}
		m.refreshViewport()
		m.completePaint() // the offset below is a row of the full paint, not of the tail paint
		header := markedLine(t, m, targetHeader)
		// Parked on the prompt block above the delegation, its ▄ half row at the top, so the
		// sticky overlay is that block's own rows and the header row below it is clicked as drawn.
		m.viewport.SetYOffset(header - 3)
		m.detached = true
		wantOffset := m.viewport.YOffset()
		if wantOffset == 0 || m.viewport.AtBottom() {
			t.Fatalf("setup: the conversation is parked at offset %d, at its bottom", wantOffset)
		}

		m = clickCell(t, m, 2, screenRow(t, m, header))
		if !m.inRunView() {
			t.Fatal("setup: the delegation did not open as a view")
		}

		m = step(t, m, keyEsc())

		if m.inRunView() {
			t.Fatal("esc did not leave the view")
		}
		if m.transcript.root != (runRef{}) {
			t.Errorf("the transcript is still rooted at %q after esc", m.transcript.root.spawn)
		}
		if !m.detached {
			t.Error("esc re-armed following the tail; the level below was scrolled away from it")
		}
		if got := m.viewport.YOffset(); got != wantOffset {
			t.Errorf("esc parked the conversation at offset %d; want %d, where it was left", got, wantOffset)
		}
		if m.cursor.active {
			t.Error("esc left the block cursor standing on a line of the view it closed")
		}
	})

	t.Run("a view taller than the level below still hands that level's offset back", func(t *testing.T) {
		t.Parallel()

		// A run whose own paint is LONGER than the conversation holding it: the offset still
		// standing when the repaint lands is the view's, past the level below's last line, so the
		// repaint clamps it to the bottom and clears the follow flag on the way (refreshViewport).
		// The row the reader parked on has to survive that.
		m := newTestModel(t)
		m.transcript.reset()
		for range 12 {
			m.transcript.addUser("survey the repo", nil)
		}
		subAgentCall(&m.transcript, "s1", "survey", 0)
		for i := range 60 {
			readCall(&m.transcript, "r"+strconv.Itoa(i), "a.go", 1, 5, 1)
		}
		// The 60 reads are ONE same-type run and fold under the umbrella, so the view paints them as
		// a single collapsed type row until it is opened — and this case needs the tall paint.
		// entries[0:12] are the prompts and entries[12] the delegation, so the run's head is 13.
		const runHead = 13
		if !m.transcript.setTypeExpanded(runHead, true) {
			t.Fatalf("setTypeExpanded(%d, true) = false; want the reads' type row open", runHead)
		}
		subAgentReport(&m.transcript, "s1", "all clear", 0)
		// Few enough prompts below that the level, each prompt three rows with its half rows, stays
		// shorter than the view.
		for range 6 {
			m.transcript.addUser("and again", nil)
		}
		m.refreshViewport()
		m.completePaint() // the offset below is a row of the full paint, not of the tail paint
		below := len(m.lines)
		header := markedLine(t, m, targetHeader)
		// Parked on the prompt block above the delegation, its ▄ half row at the top, so the
		// sticky overlay is that block's own rows and the header row below it is clicked as drawn.
		m.viewport.SetYOffset(header - 3)
		m.detached = true
		wantOffset := m.viewport.YOffset()
		if wantOffset == 0 || m.viewport.AtBottom() {
			t.Fatalf("setup: the conversation is parked at offset %d, at its bottom", wantOffset)
		}

		m = clickCell(t, m, 2, screenRow(t, m, header))
		if !m.inRunView() {
			t.Fatal("setup: the delegation did not open as a view")
		}
		if len(m.lines) <= below {
			t.Fatalf("setup: the view paints %d lines over a level of %d; this case needs the TALLER one", len(m.lines), below)
		}

		m = step(t, m, keyEsc())

		if got := m.viewport.YOffset(); got != wantOffset {
			t.Errorf("esc parked the conversation at offset %d; want %d, where it was left", got, wantOffset)
		}
		if !m.detached {
			t.Error("esc re-armed following the tail; the level below was scrolled away from it")
		}
	})

	t.Run("a nested run opens a second level and two esc unwind it", func(t *testing.T) {
		t.Parallel()

		m := newTestModel(t)
		m.transcript.reset()
		m.transcript.addUser("survey the repo", nil)
		subAgentCall(&m.transcript, "s1", "survey", 0)
		subAgentCall(&m.transcript, "s2", "read the tests", 1)
		readCall(&m.transcript, "r1", "a.go", 1, 5, 2)
		subAgentReport(&m.transcript, "s2", "all clear", 1)
		subAgentReport(&m.transcript, "s1", "all clear", 0)
		m.refreshViewport()

		m = enterOnLastBlock(t, m)
		if got := m.viewedRun().spawn; got != "s1" {
			t.Fatalf("the outer delegation opened run %q", got)
		}

		m = enterOnLastBlock(t, m)
		if got := m.viewedRun().spawn; got != "s2" {
			t.Fatalf("the nested delegation opened run %q from inside its parent's view", got)
		}
		if len(m.viewStack) != 2 {
			t.Fatalf("the stack holds %d levels; a run inside a run is two", len(m.viewStack))
		}

		if m = step(t, m, keyEsc()); m.viewedRun().spawn != "s1" {
			t.Fatalf("one esc landed on run %q; it goes ONE level up", m.viewedRun().spawn)
		}
		if m = step(t, m, keyEsc()); m.inRunView() {
			t.Fatalf("the second esc left the view stack at %q", m.viewedRun().spawn)
		}
	})

	t.Run("esc inside a view never arms the stop", func(t *testing.T) {
		t.Parallel()

		m := modelWithRun(t)
		cancelled := startStubWorker(t, &m)
		m = enterOnLastBlock(t, m)

		m = step(t, m, keyEsc())

		if !m.lastEsc.IsZero() {
			t.Error("esc inside a view armed the stop gesture; the claimant swallows it")
		}
		if cancelled() {
			t.Error("esc inside a view cancelled the worker")
		}
		if m.inRunView() {
			t.Error("esc inside a view did not go up a level")
		}
	})

	t.Run("a pane waiting for an answer keeps its own esc", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name  string
			state uiState
		}{
			{"an ask question", stateAwaitingAsk},
			{"an approval request", stateAwaitingApproval},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				m := modelWithRun(t)
				startStubWorker(t, &m)
				m = enterOnLastBlock(t, m)
				m.state = tc.state

				m = step(t, m, keyEsc())

				if !m.inRunView() {
					t.Error("esc under a live pane left the run view; the pane's own cancel owns that key")
				}
			})
		}
	})
}

func TestRunViewStatusSlotOffersTheWayBack(t *testing.T) {
	t.Parallel()

	m := modelWithRun(t)
	startStubWorker(t, &m)
	if got := plainSlot(m.statusRight(m.width)); got != "esc×2 cancel" {
		t.Fatalf("setup: the top level's right slot is %q; want the stop gesture", got)
	}
	// The parent has reported usage, so the top level's slot now holds ITS gauge. The view below
	// is of a run that reported none: the parent's fill is not that run's to show, and the slot
	// falls through to the key the view actually has.
	m.ctxUsed = 20000

	m = enterOnLastBlock(t, m)

	if got := plainSlot(m.statusRight(m.width)); got != breadcrumbHint {
		t.Errorf("the right slot inside a view is %q; want %q — the key it actually has", got, breadcrumbHint)
	}
}

// viewedRunUsage folds a delegated run's FILL onto its head the way the live fold does (fold.go): a
// reading at the child's depth, keyed to the spawning call — the head a test's subAgentCall builds
// carries no run id, so the call id is the key [entry.headsRunFor] answers to — and stamped with the
// window that child actually worked against. It must land before the run's report: a done head
// takes no further readings (openSubAgentHead).
func viewedRunUsage(m *Model, callID string, depth, total, window int) {
	m.transcript.applyUsage(domain.UsageEvent{
		EventBase:     domain.EventBase{Depth: depth, CallID: callID},
		TotalTokens:   total,
		ContextWindow: window,
	}, m.opts.ContextWindow, m.opts.Model)
}

// TestRunViewGaugeStatesTheViewedRun pins ADR 0063 D4 as amended 2026-09-24: the status line's gauge
// states the fill of the run the human is LOOKING AT. Inside a view that is the viewed run's own
// used/limit — never the parent's — and backing out hands the slot back to the parent's.
func TestRunViewGaugeStatesTheViewedRun(t *testing.T) {
	t.Parallel()

	const parentUsed = 20000
	parentGauge := fmt.Sprintf("%s/%s", format.Tokens(parentUsed), format.Tokens(testOpts.ContextWindow))

	t.Run("a view shows its run's gauge, and backing out restores the parent's", func(t *testing.T) {
		t.Parallel()

		m := newTestModel(t)
		m.transcript.reset()
		m.transcript.addUser("survey the repo", nil)
		subAgentCall(&m.transcript, "s1", "survey", 0)
		viewedRunUsage(&m, "s1", 1, 7000, 8192)
		readCall(&m.transcript, "r1", "a.go", 1, 5, 1)
		subAgentReport(&m.transcript, "s1", "all clear", 0)
		m.ctxUsed = parentUsed
		m.refreshViewport()
		childGauge := fmt.Sprintf("%s/%s", format.Tokens(7000), format.Tokens(8192))

		m = enterOnLastBlock(t, m)
		if got := m.viewedRun().spawn; got != "s1" {
			t.Fatalf("setup: ⏎ opened run %q; want s1", got)
		}

		got := plainSlot(m.statusRight(m.width))
		if !strings.HasPrefix(got, childGauge) {
			t.Errorf("the right slot inside s1's view is %q; want s1's own gauge %q", got, childGauge)
		}
		if strings.Contains(got, parentGauge) {
			t.Errorf("the right slot inside s1's view states the parent's fill %q: %q", parentGauge, got)
		}

		m = step(t, m, keyEsc())
		if m.inRunView() {
			t.Fatal("setup: esc did not leave the view")
		}
		if got := plainSlot(m.statusRight(m.width)); !strings.HasPrefix(got, parentGauge) {
			t.Errorf("the right slot back at the top level is %q; want the parent's gauge %q", got, parentGauge)
		}
	})

	t.Run("a nested view shows the innermost run's gauge", func(t *testing.T) {
		t.Parallel()

		m := newTestModel(t)
		m.transcript.reset()
		m.transcript.addUser("survey the repo", nil)
		subAgentCall(&m.transcript, "s1", "survey", 0)
		viewedRunUsage(&m, "s1", 1, 5000, 16384)
		subAgentCall(&m.transcript, "s2", "read the tests", 1)
		viewedRunUsage(&m, "s2", 2, 3000, 8192)
		readCall(&m.transcript, "r1", "a.go", 1, 5, 2)
		subAgentReport(&m.transcript, "s2", "all clear", 1)
		subAgentReport(&m.transcript, "s1", "all clear", 0)
		m.ctxUsed = parentUsed
		m.refreshViewport()
		outerGauge := fmt.Sprintf("%s/%s", format.Tokens(5000), format.Tokens(16384))
		innerGauge := fmt.Sprintf("%s/%s", format.Tokens(3000), format.Tokens(8192))

		m = enterOnLastBlock(t, m)
		if got := plainSlot(m.statusRight(m.width)); !strings.HasPrefix(got, outerGauge) {
			t.Errorf("the right slot inside s1's view is %q; want s1's gauge %q", got, outerGauge)
		}

		m = enterOnLastBlock(t, m)
		if got := m.viewedRun().spawn; got != "s2" {
			t.Fatalf("setup: the nested delegation opened run %q", got)
		}
		if got := plainSlot(m.statusRight(m.width)); !strings.HasPrefix(got, innerGauge) {
			t.Errorf("the right slot inside s2's view is %q; want the innermost run's gauge %q", got, innerGauge)
		}
	})
}

// runWithEstimate is a model whose top level has reported parentUsed and whose open run s1 — a
// reading of childUsed of 8192 folded first where childUsed > 0, none otherwise — has since landed a
// tool result the engine estimated at estimate tokens, through the Event fold as the engine emits
// it. The run stays open (no report), since a done head takes no further readings or estimates.
func runWithEstimate(t *testing.T, parentUsed, childUsed, estimate int) Model {
	t.Helper()
	m := newTestModel(t)
	m.transcript.reset()
	m.transcript.addUser("survey the repo", nil)
	subAgentCall(&m.transcript, "s1", "survey", 0)
	if childUsed > 0 {
		viewedRunUsage(&m, "s1", 1, childUsed, 8192)
	}
	readCall(&m.transcript, "r1", "a.go", 1, 5, 1)
	m = m.foldEvent(domain.ContextEstimateEvent{EventBase: domain.EventBase{Depth: 1, CallID: "s1"}, Tokens: estimate})
	m.ctxUsed = parentUsed
	m.refreshViewport()
	return m
}

// TestRunViewGaugeStatesTheViewedRunsEstimate pins the run view's `~` gauge: a tool-result estimate
// from the viewed run moves its gauge to `~<estimate>/<limit>` over a standing reading, against the
// window that reading named; before the run's first reading the slot keeps `esc back` (ADR 0063,
// amended 2026-09-24) and in stateErrored `enter dismiss`; the top-level gauge and the run block's
// own fill cell never take the run's estimate.
func TestRunViewGaugeStatesTheViewedRunsEstimate(t *testing.T) {
	t.Parallel()

	const parentUsed = 20000
	parentGauge := fmt.Sprintf("%s/%s", format.Tokens(parentUsed), format.Tokens(testOpts.ContextWindow))
	childReading := fmt.Sprintf("%s/%s", format.Tokens(7000), format.Tokens(8192))
	childEstimate := fmt.Sprintf("~%s/%s", format.Tokens(7600), format.Tokens(8192))

	openS1 := func(t *testing.T, m Model) Model {
		t.Helper()
		m = enterOnLastBlock(t, m)
		if got := m.viewedRun().spawn; got != "s1" {
			t.Fatalf("setup: ⏎ opened run %q; want s1", got)
		}
		return m
	}

	t.Run("over a reading the view states the run's estimate against its reading's window", func(t *testing.T) {
		t.Parallel()
		m := openS1(t, runWithEstimate(t, parentUsed, 7000, 7600))

		if got := plainSlot(m.statusRight(m.width)); !strings.HasPrefix(got, childEstimate+" ") {
			t.Errorf("the right slot inside s1's view is %q; want s1's estimate %q", got, childEstimate)
		}
	})

	t.Run("before any reading the slot reads esc back", func(t *testing.T) {
		t.Parallel()
		m := openS1(t, runWithEstimate(t, parentUsed, 0, 7600))

		got := plainSlot(m.statusRight(m.width))
		if !strings.HasPrefix(got, breadcrumbHint) || strings.Contains(got, "~") {
			t.Errorf("the right slot inside an unread run's view is %q; want the %q hint, no estimate", got, breadcrumbHint)
		}
	})

	t.Run("in stateErrored the estimate never takes the slot", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name      string
			childUsed int
			want      string
		}{
			{name: "no reading leaves enter dismiss", want: "enter dismiss"},
			{name: "a reading states itself", childUsed: 7000, want: childReading + " "},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				m := openS1(t, runWithEstimate(t, parentUsed, tc.childUsed, 7600))
				m.state = stateErrored

				if got := plainSlot(m.statusRight(m.width)); !strings.HasPrefix(got, tc.want) {
					t.Errorf("the errored right slot inside s1's view is %q; want it to open %q", got, tc.want)
				}
			})
		}
	})

	t.Run("the top level and the run's own fill cell keep their readings", func(t *testing.T) {
		t.Parallel()
		m := runWithEstimate(t, parentUsed, 7000, 7600)

		if got := plainSlot(m.statusRight(m.width)); !strings.HasPrefix(got, parentGauge+" ") {
			t.Errorf("the top-level right slot is %q; want the parent's gauge %q", got, parentGauge)
		}
		head := m.transcript.openSubAgentHead(runOf(domain.EventBase{Depth: 1, CallID: "s1"}))
		if head == nil {
			t.Fatal("setup: s1 has no open head")
		}
		if got := subAgentFill(head.painted()); got != childReading {
			t.Errorf("s1's fill cell is %q; want its reading %q — the estimate is the gauge's alone", got, childReading)
		}
	})
}

// plainSlot is a status-line slot with its styling taken back off, for a claim about the exact words
// it spends its columns on.
func plainSlot(slot string) string {
	return strings.TrimSpace(plain(tea.NewView(slot)))
}

func TestRunViewStackFollowsTheEntriesItNames(t *testing.T) {
	t.Parallel()

	t.Run("a reset that drops the run closes its view", func(t *testing.T) {
		t.Parallel()

		m := modelWithRun(t)
		m = enterOnLastBlock(t, m)

		m.transcript.reset()
		m.reseatViewStack()

		if m.inRunView() {
			t.Error("a view outlived the entries it painted")
		}
		if m.transcript.root != (runRef{}) {
			t.Errorf("the paint is still rooted at %q with nothing to root at", m.transcript.root.spawn)
		}
	})

	t.Run("a replay of the same run keeps it", func(t *testing.T) {
		t.Parallel()

		m := modelWithRun(t)
		m = enterOnLastBlock(t, m)

		m.transcript.reset()
		m.transcript.addUser("survey the repo", nil)
		subAgentCall(&m.transcript, "s1", "survey", 0)
		readCall(&m.transcript, "r1", "a.go", 1, 5, 1)
		subAgentReport(&m.transcript, "s1", "all clear", 0)
		m.reseatViewStack()

		if got := m.viewedRun().spawn; got != "s1" {
			t.Errorf("the restored session left the view at %q; the same run reopens on the same view", got)
		}
		if m.transcript.root.spawn != "s1" {
			t.Errorf("the paint is rooted at %q; want the view that survived", m.transcript.root.spawn)
		}
	})
}

// ----------------------------------------------------------------------------
// The prompt box inside a view — what it invites, and what ⏎ does (ADR 0063)
// ----------------------------------------------------------------------------

// viewOn folds one delegation named "repo-scout" (spawn id "s1") onto m's scrollback in the given
// lifecycle and opens its run view through the same reach a click takes. It is the frame every test
// below types into: the box on screen belongs to that child.
func viewOn(t *testing.T, m Model, phase childPhase) Model {
	t.Helper()
	subAgentCall(&m.transcript, "s1", "repo-scout", 0)
	if phase != childScheduled {
		subAgentStarted(&m.transcript, "s1", 1)
		readCall(&m.transcript, "r1", "a.go", 1, 5, 1)
	}
	if phase == childOver {
		subAgentReport(&m.transcript, "s1", "all clear", 0)
	}
	m.refreshViewport()
	m = enterOnLastBlock(t, m)
	if !m.inRunView() {
		t.Fatal("setup: ⏎ on the delegation opened no run view, so the box addresses nobody")
	}
	return m
}

// modelViewingChild is a model left in exactly the state a human steers a delegate from: a real
// submit has opened an Exchange (stateRunning, a live mailbox), a delegation is on the scrollback
// in the given lifecycle, and its view is open. Recall is wired, so what the box does with a sent
// line is observable here too.
func modelViewingChild(t *testing.T, eng *fakeEngine, phase childPhase) Model {
	t.Helper()
	m := newTestModelEng(t, eng, recallOpts(&fakeRecallHost{}))
	m.input.SetValue("survey the repo")
	m, _ = stepCmd(t, m, keyEnter())
	if m.state != stateRunning {
		t.Fatalf("setup: state = %v, want running", m.state)
	}
	return viewOn(t, m, phase)
}

// noteInTranscript reports whether the scrollback carries exactly this note.
func noteInTranscript(m Model, text string) bool {
	for _, e := range m.transcript.entries {
		if e.kind == entryNote && e.text == text {
			return true
		}
	}
	return false
}

// TestRunViewPlaceholderNamesTheChild pins the box's third invitation: inside a view it addresses
// the run on screen, so it names it — and it names esc as the way back, the meaning the view's
// claimant gave that key. Only a running child is invited to; the other two lifecycles say why they
// are not, because a legend may only advertise a key that does something.
func TestRunViewPlaceholderNamesTheChild(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		phase childPhase
		want  string
	}{
		{name: "running", phase: childRunning, want: "Message repo-scout…  ⏎ send · ↑ recall · esc back"},
		{name: "finished", phase: childOver, want: "repo-scout has finished · esc back"},
		{name: "queued", phase: childScheduled, want: "repo-scout has not started · esc back"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := modelViewingChild(t, &fakeEngine{}, tc.phase)

			if got := m.legend(); got != tc.want {
				t.Errorf("placeholder = %q; want %q", got, tc.want)
			}
		})
	}

	t.Run("backing out gives the conversation its own legend back", func(t *testing.T) {
		t.Parallel()

		m := modelViewingChild(t, &fakeEngine{}, childRunning)

		m = step(t, m, keyEsc())

		if m.inRunView() {
			t.Fatal("setup: esc did not leave the view")
		}
		if got := m.legend(); got != runningPlaceholder {
			t.Errorf("placeholder = %q; want the running legend back at the top level", got)
		}
	})

	t.Run("the viewed child finishing re-words the box in place", func(t *testing.T) {
		t.Parallel()

		m := modelViewingChild(t, &fakeEngine{}, childRunning)

		m = step(t, m, eventMsg{Event: domain.SubAgentPhaseEvent{
			EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
			Phase:     domain.SubAgentFinished,
		}})

		want := "repo-scout has finished · esc back"
		if got := m.legend(); got != want {
			t.Errorf("placeholder = %q; want %q — the invitation must not outlive the run it names", got, want)
		}
	})

	t.Run("a completing Exchange below does not re-label a box addressing a child", func(t *testing.T) {
		t.Parallel()

		m := modelViewingChild(t, &fakeEngine{}, childRunning)

		m = step(t, m, exchangeDoneMsg{})

		if got := m.legend(); got == idlePlaceholder || got == idleShiftPlaceholder {
			t.Errorf("placeholder = %q; the conversation's own legend took a box that addresses a child", got)
		}
	})
}

// TestRunViewEnterRefusesANonRunningChild pins the two lifecycles with no mailbox behind them: ⏎ is
// a no-op that says so and leaves the draft standing, so the same line can be carried back up. The
// note lands at depth 0 as it always has AND the same sentence flashes on the status line, because
// a reader inside the view would otherwise see nothing at all until they backed out.
func TestRunViewEnterRefusesANonRunningChild(t *testing.T) {
	t.Parallel()

	for _, phase := range []childPhase{childOver, childScheduled} {
		eng := &fakeEngine{}
		m := modelViewingChild(t, eng, phase)

		m.input.SetValue("check the tests too")
		m, cmd := stepCmd(t, m, keyEnter())

		if got := eng.childInterjections(); len(got) != 0 {
			t.Errorf("phase %v: InterjectChild calls = %+v; want none — there is no child to read one", phase, got)
		}
		if got := m.input.Value(); got != "check the tests too" {
			t.Errorf("phase %v: input = %q; a refused message must stay in the box", phase, got)
		}
		if n := len(m.pendingInterjections); n != 0 {
			t.Errorf("phase %v: staged rows = %d; want none", phase, n)
		}
		want := "repo-scout is not running — go back to send a message"
		if !noteInTranscript(m, want) {
			t.Errorf("phase %v: the refusal note %q is not in the scrollback", phase, want)
		}
		if m.flash != want {
			t.Errorf("phase %v: flash = %q; want the refusal sentence %q on the status line", phase, m.flash, want)
		}
		if !clearsTheFlash(t, cmd) {
			t.Errorf("phase %v: the refusal returned no command that clears the flash", phase)
		}
	}
}

// clearsTheFlash reports whether cmd — or any command batched inside it — eventually yields the
// flashClearMsg that takes the sentence back off the status line. The tick is real, so the message
// is drained on a goroutine and waited for rather than run inline.
func clearsTheFlash(t *testing.T, cmd tea.Cmd) bool {
	t.Helper()
	if cmd == nil {
		return false
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		switch msg := msg.(type) {
		case flashClearMsg:
			return true
		case tea.BatchMsg:
			for _, c := range msg {
				if clearsTheFlash(t, c) {
					return true
				}
			}
		}
		return false
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("the flash-clearing command never produced a message")
		return false
	}
}

// TestRefuseChildMessageFlashesOnlyInsideAView is the guard on the flash's one condition: at depth 0
// the note is already on screen, so the slot stays with the context gauge and nothing is flashed.
func TestRefuseChildMessageFlashesOnlyInsideAView(t *testing.T) {
	t.Parallel()

	for _, note := range []string{
		childNotRunningNote("repo-scout"),
		childGoneNote("repo-scout"),
	} {
		m := newTestModel(t)
		if m.inRunView() {
			t.Fatal("setup: the model is not at depth 0")
		}

		next, cmd := m.refuseChildMessage(note)
		got := next.(Model)

		if got.flash != "" {
			t.Errorf("note %q: flash = %q; at depth 0 the gauge keeps the slot", note, got.flash)
		}
		if cmd != nil {
			t.Errorf("note %q: a depth-0 refusal returned a command; want none", note)
		}
		if !noteInTranscript(got, note) {
			t.Errorf("note %q: the depth-0 note is not in the scrollback", note)
		}
	}
}

// TestRunViewDecisionPanesKeepEnter is the regression guard: a child's ask and its approval render
// through the very pane the view is painted under, so ⏎ there must still answer the question in
// front of the human rather than message the run behind it.
func TestRunViewDecisionPanesKeepEnter(t *testing.T) {
	t.Parallel()

	t.Run("an ask is answered, not sent to the child", func(t *testing.T) {
		t.Parallel()

		eng := &fakeEngine{}
		m := modelViewingChild(t, eng, childRunning)
		reply := make(chan domain.AskAnswer, 1)

		m = step(t, m, askReqMsg{Request: domain.AskRequest{Question: "which file?"}, Reply: reply})
		m = armAsk(t, m)
		for _, r := range "42" {
			m = step(t, m, keyRune(r))
		}
		step(t, m, keyEnter())

		select {
		case got := <-reply:
			if got.Text != "42" {
				t.Fatalf("answer = %q; want the typed text", got.Text)
			}
		default:
			t.Fatal("⏎ under the ask pane did not answer it")
		}
		if got := eng.childInterjections(); len(got) != 0 {
			t.Errorf("InterjectChild calls = %+v; an answer is not a message to the run", got)
		}
	})

	t.Run("an approval is decided, not sent to the child", func(t *testing.T) {
		t.Parallel()

		eng := &fakeEngine{}
		m := modelViewingChild(t, eng, childRunning)
		reply := make(chan domain.ApprovalDecision, 1)

		m = step(t, m, approvalReqMsg{Request: domain.ApprovalRequest{Tool: "terminal", CacheKey: ordinaryGateKey}, Reply: reply})
		m = step(t, m, approvalArmedMsg{seq: m.approvalSeq})
		m = step(t, m, keyEnter())

		select {
		case <-reply:
		default:
			t.Fatal("⏎ under the approval pane did not take the highlighted row")
		}
		if got := eng.childInterjections(); len(got) != 0 {
			t.Errorf("InterjectChild calls = %+v; a decision is not a message to the run", got)
		}
	})
}

// TestRunViewDecisionPaneOwnsTheLegend is the other half of that guard, on the row the human READS:
// a pane borrows the box below it, so while an ask or an approval stands the box must not go on
// inviting a message to the child — the child legend names esc as the way back, and esc under a
// pane cancels the question instead (runViewOwnsEsc steps aside for both states). The view is still
// open behind the pane, so the child's own invitation comes back the moment the question is away.
func TestRunViewDecisionPaneOwnsTheLegend(t *testing.T) {
	t.Parallel()

	const childLegendText = "Message repo-scout…  ⏎ send · ↑ recall · esc back"

	t.Run("an ask hands the box the answering legend", func(t *testing.T) {
		t.Parallel()

		m := modelViewingChild(t, &fakeEngine{}, childRunning)
		if got := m.legend(); got != childLegendText {
			t.Fatalf("setup: placeholder = %q; want the child legend", got)
		}
		reply := make(chan domain.AskAnswer, 1)

		m = step(t, m, askReqMsg{Request: domain.AskRequest{Question: "which file?"}, Reply: reply})

		if got := m.legend(); got != m.idleLegend() {
			t.Errorf("placeholder = %q; want the answering legend %q — the box belongs to the question", got, m.idleLegend())
		}
		if strings.Contains(m.legend(), "esc back") {
			t.Errorf("placeholder = %q; esc cancels the question here, so the box must not advertise it as the way back", m.legend())
		}

		// An event arriving under the open pane must not put the child's invitation back either.
		m = step(t, m, eventMsg{Event: domain.SubAgentPhaseEvent{
			EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
			Phase:     domain.SubAgentFinished,
		}})
		if got := m.legend(); got != m.idleLegend() {
			t.Errorf("placeholder = %q after an event under the pane; want the answering legend to stand", got)
		}

		m = armAsk(t, m)
		for _, r := range "42" {
			m = step(t, m, keyRune(r))
		}
		m = step(t, m, keyEnter())

		if got := m.legend(); got != "repo-scout has finished · esc back" {
			t.Errorf("placeholder = %q; the answered question gives the box back to the run on screen", got)
		}
	})

	t.Run("an approval keeps the conversation's own legend", func(t *testing.T) {
		t.Parallel()

		m := modelViewingChild(t, &fakeEngine{}, childRunning)
		reply := make(chan domain.ApprovalDecision, 1)

		m = step(t, m, approvalReqMsg{Request: domain.ApprovalRequest{Tool: "terminal", CacheKey: ordinaryGateKey}, Reply: reply})

		if got := m.legend(); got != runningPlaceholder {
			t.Errorf("placeholder = %q; want %q — the pane's Cancel row owns esc, not the view", got, runningPlaceholder)
		}
		if strings.Contains(m.legend(), "esc back") {
			t.Errorf("placeholder = %q; esc cancels the approval here, so the box must not advertise it as the way back", m.legend())
		}

		m = step(t, m, approvalArmedMsg{seq: m.approvalSeq})
		m = step(t, m, keyEnter())

		if got := m.legend(); got != childLegendText {
			t.Errorf("placeholder = %q; want the child legend back once the decision is away", got)
		}
	})

	// A pane does not always end in an answer: a stop or a fault takes the whole Exchange, question
	// and all, and the box it borrowed goes back to the run STILL OPEN behind it rather than to the
	// conversation below — the legend is derived from the state finishWorker leaves behind, and
	// that state no longer names the pane.
	for _, tc := range []struct {
		name string
		open tea.Msg
	}{
		{name: "an ask", open: askReqMsg{Request: domain.AskRequest{Question: "which file?"}, Reply: make(chan domain.AskAnswer, 1)}},
		{name: "an approval", open: approvalReqMsg{Request: domain.ApprovalRequest{Tool: "terminal", CacheKey: ordinaryGateKey}, Reply: make(chan domain.ApprovalDecision, 1)}},
	} {
		t.Run("a stop under "+tc.name+" hands the box back to the view", func(t *testing.T) {
			t.Parallel()

			m := modelViewingChild(t, &fakeEngine{}, childRunning)
			m = step(t, m, tc.open)

			m = step(t, m, cancelledMsg{})

			if got := m.legend(); got != childLegendText {
				t.Errorf("placeholder = %q; want the child legend %q — the view outlived the question", got, childLegendText)
			}
		})
	}

	t.Run("a fault under a pane hands it back too", func(t *testing.T) {
		t.Parallel()

		m := modelViewingChild(t, &fakeEngine{}, childRunning)
		m = step(t, m, approvalReqMsg{Request: domain.ApprovalRequest{Tool: "terminal", CacheKey: ordinaryGateKey}, Reply: make(chan domain.ApprovalDecision, 1)})

		m = step(t, m, errMsg{Err: errors.New("upstream fell over")})

		// Errored is not a borrowed box: esc still walks one level up there (runViewOwnsEsc), so
		// the legend goes on naming it.
		if got := m.legend(); got != childLegendText {
			t.Errorf("placeholder = %q; want the child legend %q — esc still leaves the view at errored", got, childLegendText)
		}
	})
}

// TestBlockCursorStandsOnTheBreadcrumbTrail pins where ⌥↓ lands inside a view: the band is one click
// surface, but its first row is blank, so the cursor's stop is the TRAIL — the row that says where ⏎
// goes — and the bar is drawn there rather than on an empty slab of black above the words.
func TestBlockCursorStandsOnTheBreadcrumbTrail(t *testing.T) {
	t.Parallel()

	m := modelViewingChild(t, &fakeEngine{}, childOver)

	m = step(t, m, keyAltDown())

	if got := cursorLine(t, m); got != breadcrumbTrailRow {
		t.Fatalf("⌥↓ entered on line %d, want the trail on line %d", got, breadcrumbTrailRow)
	}
	rows := make([]string, m.transcriptRows())
	for i := range rows {
		rows[i] = fmt.Sprintf("row %d", i)
	}
	shaded := strings.Split(m.highlightBlockCursor(strings.Join(rows, "\n")), "\n")
	for i, row := range shaded {
		if lit := row != rows[i]; lit != (i == breadcrumbTrailRow) {
			t.Errorf("row %d shaded = %v, want the bar on the trail row %d alone", i, lit, breadcrumbTrailRow)
		}
	}
}

// TestShortScreenFreezesOnlyTheTrail is the band giving way on a frame with no room for it: at twelve
// rows the transcript keeps four, which the whole four-row header would cover entirely. There the
// trail alone is frozen, and the rows beneath it draw the run.
func TestShortScreenFreezesOnlyTheTrail(t *testing.T) {
	t.Parallel()

	tr, root := rootedFixture()
	m := step(t, newTestModel(t), tea.WindowSizeMsg{Width: 80, Height: 12})
	m.transcript = *tr
	m.transcript.setRoot(root)
	m.viewStack = []runView{{ref: root}}
	m.refreshViewport()
	if got := m.transcriptRows(); got != 4 {
		t.Fatalf("setup: the transcript keeps %d rows at height 12, want 4", got)
	}

	start, count := m.stickyHeaderSpan()

	if start != breadcrumbTrailRow || count != 1 {
		t.Fatalf("sticky header span = (%d, %d), want the trail alone at (%d, 1)", start, count, breadcrumbTrailRow)
	}
	if got := strip(m.lines[m.drawnLineAt(0)]); !strings.Contains(got, "← main › repo-scout") {
		t.Errorf("row 0 draws %q, want the trail", got)
	}
	content := 0
	for row := 1; row < m.transcriptRows(); row++ {
		line := m.drawnLineAt(row)
		if line >= m.header.count && strings.TrimSpace(strip(m.lines[line])) != "" {
			content++
		}
	}
	if content == 0 {
		t.Errorf("no row under the trail draws the run's own content:\n%s", strings.Join(m.lines, "\n"))
	}

	// Scrolled to the top, the band's pad and spacer may not slide under the frozen trail: row 1
	// draws the run's first line, as the same screen did before the band existed.
	// Two ways up: the reader's own scroll, and a repaint landing while the view is parked at the top.
	scrolled := m
	for range len(m.lines) {
		next, _ := scrolled.scrollViewport(tea.KeyPressMsg{Code: tea.KeyPgUp})
		scrolled = next.(Model)
	}
	if got := scrolled.drawnLineAt(1); got < scrolled.header.count {
		t.Errorf("scrolled to the top, row 1 draws header line %d (%q), want the run's own content", got, strip(scrolled.lines[got]))
	}
	m.viewport.GotoTop()
	m.detached = true
	m.refreshViewport()
	if got := m.drawnLineAt(1); got < m.header.count || strings.TrimSpace(strip(m.lines[got])) == "" {
		t.Errorf("at the top, row 1 draws line %d (%q), want the run's first line", got, strip(m.lines[got]))
	}
}

// TestRunViewBreadcrumbHintFollowsTheKey is the same guard on the row ABOVE the transcript. The
// header and the status line's right slot advertise ONE key (statusRight, "the two rows advertise
// one key"), so the breadcrumb may not go on promising `esc back` while a child's ask or approval
// pane holds esc for its own answer. The trail itself stays either way — it says where the reader
// is, which is true under a pane — and the hint comes back the moment the question is away.
func TestRunViewBreadcrumbHintFollowsTheKey(t *testing.T) {
	t.Parallel()

	// header is the trail row of the band the sticky overlay freezes at the top of the view
	// (render.go), plainly.
	header := func(t *testing.T, m Model) string {
		t.Helper()
		m.refreshViewport()
		if len(m.lines) == 0 {
			t.Fatal("the view painted no lines at all")
		}
		return strip(m.lines[breadcrumbTrailRow])
	}

	for _, tc := range []struct {
		name   string
		open   tea.Msg
		answer []tea.Msg
	}{
		{
			name:   "an ask",
			open:   askReqMsg{Request: domain.AskRequest{Question: "which file?"}, Reply: make(chan domain.AskAnswer, 1)},
			answer: []tea.Msg{keyRune('4'), keyEnter()},
		},
		{
			name: "an approval",
			open: approvalReqMsg{Request: domain.ApprovalRequest{Tool: "terminal", CacheKey: ordinaryGateKey}, Reply: make(chan domain.ApprovalDecision, 1)},
		},
	} {
		t.Run(tc.name+" takes the hint off the header", func(t *testing.T) {
			t.Parallel()

			m := modelViewingChild(t, &fakeEngine{}, childRunning)
			before := header(t, m)
			if !strings.Contains(before, breadcrumbHint) {
				t.Fatalf("setup: the header is %q; want it to advertise %q", before, breadcrumbHint)
			}
			trail := strings.TrimSpace(before[:strings.Index(before, breadcrumbHint)])

			m = step(t, m, tc.open)

			under := header(t, m)
			if strings.Contains(under, breadcrumbHint) {
				t.Errorf("the header is %q under %s; esc answers the pane here, so it must not advertise the way back", under, tc.name)
			}
			if !strings.Contains(under, trail) {
				t.Errorf("the header is %q under %s; want it to keep the trail %q — where the reader is is still true", under, tc.name, trail)
			}
			if got := plainSlot(m.statusRight(m.width)); strings.Contains(got, breadcrumbHint) {
				t.Errorf("the status slot is %q under %s; the two rows advertise one key and must fall silent together", got, tc.name)
			}

			// The answer, and the header wears the key again — the view stood behind the pane. Both
			// panes arm on the one decision latch before ⏎ may answer them.
			m = step(t, m, approvalArmedMsg{seq: m.approvalSeq})
			if tc.answer == nil {
				m = step(t, m, keyEnter())
			}
			for _, msg := range tc.answer {
				m = step(t, m, msg)
			}
			if after := header(t, m); !strings.Contains(after, breadcrumbHint) {
				t.Errorf("the header is %q once the question is away; want %q back", after, breadcrumbHint)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// ^x — stopping the run on screen (ADR 0086 D5)
// ----------------------------------------------------------------------------

func keyCtrlX() tea.KeyPressMsg { return tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl} }

// finishStampedChild folds the finished phase of the run modelViewingStampedChild opened the view on,
// the way the engine reports a delegation that is over.
func finishStampedChild(m Model, runID string) Model {
	stampedPhase(&m.transcript, runRef{depth: 1, spawn: "s1", id: runID}, domain.SubAgentFinished, "all clear")
	m.refreshViewport()
	return m
}

// TestRunViewCtrlXStopsTheViewedRun pins the view's second key: `^x` inside the view of a running
// delegation asks the engine to stop THAT run, by its run id, with no confirmation; on a run that is
// over it does nothing; and esc goes on meaning back either way.
func TestRunViewCtrlXStopsTheViewedRun(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name     string
		finished bool
		want     []string
	}{
		{name: "a running view stops its run", want: []string{"run-s1"}},
		{name: "a finished view stops nothing", finished: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			eng := &fakeEngine{}
			m := modelViewingStampedChild(t, eng, "run-s1")
			if tc.finished {
				m = finishStampedChild(m, "run-s1")
			}

			m = step(t, m, keyCtrlX())

			if got := eng.stoppedChildren(); !slices.Equal(got, tc.want) {
				t.Errorf("StopChild calls = %v; want %v", got, tc.want)
			}
			if !m.inRunView() {
				t.Fatal("^x left the view; it stops the run and leaves the reader where they are")
			}
			if m = step(t, m, keyEsc()); m.inRunView() {
				t.Error("esc after ^x left the view open; esc still means back")
			}
		})
	}
}

// TestRunViewCtrlXStopsTheCursorsRowInsteadOfTheView pins the one place the view's `^x` steps aside:
// inside a running child's view, a block cursor standing on a running GRANDCHILD's row points at that
// run, so the key stops the grandchild alone and the child the view is open on runs on.
func TestRunViewCtrlXStopsTheCursorsRowInsteadOfTheView(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{}
	m := modelViewingStampedChild(t, eng, "run-s1")
	child := runRef{depth: 1, spawn: "s1", id: "run-s1"}
	grandchild := stampedDelegation(&m.transcript, child, "g1", "run-g1", "grand-scout")
	stampedPhase(&m.transcript, grandchild, domain.SubAgentStarted, "")
	m.refreshViewport()

	m = step(t, m, keyAltUp())
	if head, ok := m.navigation().runHead(); !ok || head.spawnRunID != "run-g1" {
		t.Fatalf("setup: the cursor stands on %+v (a run row: %v); want the grandchild's row", head.spawnRunID, ok)
	}
	m = step(t, m, keyCtrlX())

	if got := eng.stoppedChildren(); !slices.Equal(got, []string{"run-g1"}) {
		t.Errorf("StopChild calls = %v; want only the grandchild's run, run-g1", got)
	}
	if !m.inRunView() || m.viewedRun().id != "run-s1" {
		t.Errorf("the view is on %+v; want it still open on run-s1", m.viewedRun())
	}
}

// TestRunViewHintOffersTheStopWhileTheRunRuns pins the header and the status slot to the keys the
// view has in each frame: `esc back · ^x stop` while the viewed run can still be stopped, the plain
// `esc back` once it is over — and the plain form, too, wherever the long one does not fit.
func TestRunViewHintOffersTheStopWhileTheRunRuns(t *testing.T) {
	t.Parallel()

	header := func(t *testing.T, m Model) string {
		t.Helper()
		m.refreshViewport()
		return strip(m.lines[breadcrumbTrailRow])
	}

	t.Run("running, then finished", func(t *testing.T) {
		t.Parallel()
		m := modelViewingStampedChild(t, &fakeEngine{}, "run-s1")
		if got := header(t, m); !strings.HasSuffix(strings.TrimRight(got, " "), breadcrumbStopHint) {
			t.Errorf("the running header is %q; want it to end in %q", got, breadcrumbStopHint)
		}
		if got := plainSlot(m.statusRight(m.width)); got != breadcrumbStopHint {
			t.Errorf("the running status slot is %q; want %q", got, breadcrumbStopHint)
		}

		m = finishStampedChild(m, "run-s1")
		if got := header(t, m); strings.Contains(got, helpKeyStopRun) || !strings.HasSuffix(strings.TrimRight(got, " "), breadcrumbHint) {
			t.Errorf("the finished header is %q; want it to end in %q alone", got, breadcrumbHint)
		}
		if got := plainSlot(m.statusRight(m.width)); got != breadcrumbHint {
			t.Errorf("the finished status slot is %q; want %q", got, breadcrumbHint)
		}
	})

	t.Run("a narrow row falls back to the way back", func(t *testing.T) {
		t.Parallel()
		th := newTheme(scheme.Default())
		const trail = "← main › repo-scout"
		width := th.measure.Width(bodyIndent+trail) + th.measure.Width(breadcrumbHint+bodyIndent) + 2

		row := strip(breadcrumbRow(th, trail, width, breadcrumbStopHint))
		if strings.Contains(row, helpKeyStopRun) || !strings.HasSuffix(row, breadcrumbHint+bodyIndent) {
			t.Errorf("the row is %q at %d columns; want the short hint %q", row, width, breadcrumbHint)
		}

		m := modelViewingStampedChild(t, &fakeEngine{}, "run-s1")
		if got := plainSlot(m.statusRight(th.measure.Width(breadcrumbStopHint) - 1)); got != breadcrumbHint {
			t.Errorf("the status slot is %q with no room for the long hint; want %q", got, breadcrumbHint)
		}
	})
}

// TestWorkflowItemRowOpensAsARunView pins a Workflow item's row to a delegation's reaches: ⏎ on it
// roots the view at that item's child, the breadcrumb names the item, the gauge reads the child's
// fill, a message typed there goes to the child by its run id, and ^x stops that run alone. The row
// is a fan_out card's, whose item rows stand in the transcript; a Recipe block's stand behind its
// stage rows.
func TestWorkflowItemRowOpensAsARunView(t *testing.T) {
	t.Parallel()
	const call = "f1"
	eng := &fakeEngine{}
	m := newTestModelEng(t, eng, recallOpts(&fakeRecallHost{}))
	m.input.SetValue("/audit src")
	m, _ = stepCmd(t, m, keyEnter())
	item := runRef{depth: 1, spawn: call, id: "run.1"}
	m.transcript.apply(domain.ToolCallEvent{
		Call: domain.ToolCall{ID: call, Tool: fanOutToolName, Arguments: []byte(`{"task":"check {item}"}`)},
	})
	m.transcript.apply(startedUnder(call))
	m.transcript.apply(itemStartedUnder(call, item.id, "items", "alpha", 0, 1))
	stampedPhase(&m.transcript, item, domain.SubAgentStarted, "")
	itemSays(&m.transcript, call, item.id, "alpha is looking")
	m.transcript.applyUsage(workflowRunUsage(stampedBase(item), 1, 1000, 100), 8000, "")
	m.refreshViewport()

	m = enterOnLastBlock(t, m)
	if got := m.viewedRun(); got != item {
		t.Fatalf("⏎ on the item row opened %+v; want the item's run %+v", got, item)
	}
	if got := breadcrumbTrail(m.transcript.entries, m.viewedRun()); !strings.HasSuffix(got, breadcrumbSep+" alpha") {
		t.Errorf("breadcrumb = %q; want it to end on the item's name", got)
	}
	if got := strip(m.contextGauge()); !strings.Contains(got, format.Tokens(1100)) {
		t.Errorf("gauge = %q; want the item child's own fill", got)
	}

	m.input.SetValue("check the tests too")
	m = step(t, m, keyEnter())
	if got := eng.childInterjections(); len(got) != 1 || got[0].runID != item.id {
		t.Errorf("InterjectChild calls = %+v; want one, addressed to %s", got, item.id)
	}
	m = step(t, m, keyCtrlX())
	if got := eng.stoppedChildren(); !slices.Equal(got, []string{item.id}) {
		t.Errorf("StopChild calls = %v; want only the item's run, %s", got, item.id)
	}
}

// ----------------------------------------------------------------------------
// Workflow stages: a stage row opens its item's run, or a stage view listing its items
// ----------------------------------------------------------------------------

// recipeCall is the call a stage test's Recipe brackets its item children under.
const recipeCall = "w1"

// itemStartedIn is one item run of stage starting under recipeCall in round, as attempt.
func itemStartedIn(runID, stage, item string, round, index, attempt int) domain.WorkflowPhaseEvent {
	e := itemStartedUnder(recipeCall, runID, stage, item, index, attempt)
	e.Round = round
	return e
}

// itemRef is the run an item child of recipeCall runs as.
func itemRef(runID string) runRef { return runRef{depth: 1, spawn: recipeCall, id: runID} }

// startItem starts runID's item and has its child say one thing, so its row has a run to open.
func startItem(tr *transcript, runID, stage, item string, round, index, attempt int) {
	tr.apply(itemStartedIn(runID, stage, item, round, index, attempt))
	itemSays(tr, recipeCall, runID, item+" is at work")
}

// modelWithRecipeStages is an idle model holding a Recipe's live workflow block, "audit", under
// recipeCall, with three stages: "plan" ran one item, "planner" (run.p); "build" is running two,
// "alpha" (run.a) and "beta" (run.b); "check" has not started. The block's stage rows are 0, 1, 2.
func modelWithRecipeStages(t *testing.T, eng *fakeEngine) Model {
	t.Helper()
	m := newTestModelEng(t, eng, recallOpts(&fakeRecallHost{}))
	m.transcript.reset()
	tr := &m.transcript
	tr.addUser("/audit src", nil)
	started := startedUnder(recipeCall)
	started.Stages = []string{"plan", "build", "check"}
	tr.apply(started)
	tr.apply(stageStarted("plan", 1, 1, 0))
	startItem(tr, "run.p", "plan", "planner", 1, 0, 1)
	tr.apply(itemFinishedUnder(recipeCall, "run.p", "plan", "planner", 0, "ok", "planned it"))
	tr.apply(stageFinished("plan", 1))
	tr.apply(stageStarted("build", 1, 2, 0))
	startItem(tr, "run.a", "build", "alpha", 1, 0, 1)
	startItem(tr, "run.b", "build", "beta", 1, 1, 1)
	m.refreshViewport()
	return m
}

// stageRowLine is the content line of the stage row at place stage.
func stageRowLine(t *testing.T, m Model, stage int) int {
	t.Helper()
	for i, target := range m.lineTargets {
		if target.kind == targetStage && target.stage == stage {
			return i
		}
	}
	t.Fatalf("no rendered line is stage row %d", stage)
	return -1
}

// clickLine clicks the content line motionlessly, wherever it stands on screen.
func clickLine(t *testing.T, m Model, line int) Model {
	t.Helper()
	return clickCell(t, m, 4, screenRow(t, m, line))
}

// trailOnScreen is the breadcrumb band's trail row, plain.
func trailOnScreen(m Model) string {
	return strings.TrimSpace(strip(m.lines[breadcrumbTrailRow]))
}

// openedHeads is the entries a paint offers to open as runs, one per surface, in paint order.
func openedHeads(m Model) []int {
	var heads []int
	for _, target := range m.lineTargets {
		if target.kind == targetHeader && !slices.Contains(heads, target.entry) {
			heads = append(heads, target.entry)
		}
	}
	return heads
}

// A multi-item stage opens a stage view: the band names the workflow and the stage, it lists one
// delegation row per item carrying its summary, and each row opens its run under a trail that adds
// the item. esc walks back one level at a time — to the stage view, then to main.
func TestStageRowOpensAStageViewOfItsItems(t *testing.T) {
	t.Parallel()
	m := modelWithRecipeStages(t, &fakeEngine{})
	build := stageLevel{call: recipeCall, place: 2}

	m = clickLine(t, m, stageRowLine(t, m, 1))

	if got := m.viewedStage(); got != build {
		t.Fatalf("the build row opened stage %+v; want %+v", got, build)
	}
	if got, want := trailOnScreen(m), "← main › audit › build"; !strings.HasPrefix(got, want) {
		t.Errorf("the stage view's trail = %q; want it to read %q", got, want)
	}
	alpha, beta := workflowItemHeadAt(m.transcript.entries, "run.a"), workflowItemHeadAt(m.transcript.entries, "run.b")
	if got := openedHeads(m); !slices.Equal(got, []int{alpha, beta}) {
		t.Errorf("the stage view offers %v to open; want its two items %v", got, []int{alpha, beta})
	}
	painted := strip(strings.Join(m.lines, "\n"))
	if !strings.Contains(painted, "┕ beta ") || strings.Contains(painted, "planner") {
		t.Errorf("the stage view paints something other than its own items' rows:\n%s", painted)
	}

	m = clickLine(t, m, headerLineOf(t, m, alpha))

	if got := m.viewedRun(); got != itemRef("run.a") {
		t.Fatalf("the alpha row opened %+v; want its run", got)
	}
	if got, want := trailOnScreen(m), "← main › audit › build › alpha"; !strings.HasPrefix(got, want) {
		t.Errorf("the item's trail = %q; want it to read %q", got, want)
	}

	m = step(t, m, keyEsc())
	if got := m.viewedStage(); got != build || m.transcript.stage != build {
		t.Fatalf("esc from the item left the stack at %+v, the paint at %+v; want the stage view %+v",
			got, m.transcript.stage, build)
	}
	m = step(t, m, keyEsc())
	if m.inRunView() || m.transcript.stage.isStage() || !m.transcript.root.isTop() {
		t.Errorf("esc, esc left a view open (stack %d, stage %+v); want main", len(m.viewStack), m.transcript.stage)
	}
}

// A repeated stage's view groups its items under `round N`, oldest first; a retried item keeps one
// row with its earlier attempt as a dim `attempt N` sub-row that opens that attempt's own run. A
// stage of one item is single only in one round and one attempt, so this one opens its stage view,
// and an item opened from there wears its own crumb.
func TestStageViewGroupsRoundsAndAttempts(t *testing.T) {
	t.Parallel()
	m := modelWithRecipeStages(t, &fakeEngine{})
	tr := &m.transcript
	tr.apply(stageFinished("build", 1))
	tr.apply(stageStarted("check", 1, 1, 2))
	startItem(tr, "run.c1", "check", "gamma", 1, 0, 1)
	startItem(tr, "run.c2", "check", "gamma", 1, 0, 2)
	tr.apply(stageFinished("check", 1))
	tr.apply(stageStarted("check", 2, 1, 2))
	startItem(tr, "run.c3", "check", "gamma", 2, 0, 1)
	m.refreshViewport()

	m = clickLine(t, m, stageRowLine(t, m, 2))

	if !m.viewedStage().isStage() {
		t.Fatalf("a one-item stage of two rounds opened %+v; want its stage view", m.viewedRun())
	}
	painted := strip(strings.Join(m.lines, "\n"))
	first, second := strings.Index(painted, "round 1"), strings.Index(painted, "round 2")
	if first < 0 || second < first {
		t.Errorf("the rounds are headed at %d and %d; want `round 1` above `round 2`:\n%s", first, second, painted)
	}
	if n := strings.Count(painted, "attempt "); n != 1 {
		t.Errorf("the view paints %d attempt sub-rows; want one, the retried item's first:\n%s", n, painted)
	}
	c1, c3 := workflowItemHeadAt(tr.entries, "run.c1"), workflowItemHeadAt(tr.entries, "run.c3")
	attempt := headerLineOf(t, m, c1)
	if got := strings.TrimSpace(strip(m.lines[attempt])); got != "attempt 1" {
		t.Errorf("the first attempt's row reads %q; want `attempt 1`", got)
	}

	opened := clickLine(t, m, attempt)
	if got := opened.viewedRun(); got != itemRef("run.c1") {
		t.Errorf("the attempt sub-row opened %+v; want the first attempt's run", got)
	}

	m = clickLine(t, m, headerLineOf(t, m, c3))
	if got, want := trailOnScreen(m), "← main › audit › check › gamma"; !strings.HasPrefix(got, want) {
		t.Errorf("an item opened from its stage view wears %q; want %q", got, want)
	}
}

// At a stage level there is no run to address: ⏎ sends nothing and writes no note — a flash names
// the stage — the box says it is read-only, the gauge is empty, and the status line speaks for the
// run the stage's workflow stands in, naming the item that is working rather than a blank slot.
func TestStageViewAddressesNoRun(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{}
	m := modelWithRecipeStages(t, eng)
	startStubWorker(t, &m)
	m.ctxUsed = 20000
	m.acts.put(itemRef("run.a"), runActivity{
		act:   activity{kind: actThinking, depth: 1, spawn: recipeCall},
		since: time.Now(),
	})
	m = clickLine(t, m, stageRowLine(t, m, 1))
	notes := len(m.transcript.entries)

	m.input.SetValue("check the tests too")
	m = step(t, m, keyEnter())

	if got := eng.childInterjections(); len(got) != 0 {
		t.Errorf("InterjectChild calls = %+v; want none — a stage is not a run", got)
	}
	if got := m.input.Value(); got != "check the tests too" {
		t.Errorf("input = %q; a refused message must stay in the box", got)
	}
	if n := len(m.transcript.entries); n != notes {
		t.Errorf("⏎ added %d entries; want no note", n-notes)
	}
	if !strings.Contains(m.flash, "build") || strings.Contains(m.flash, "not running") {
		t.Errorf("flash = %q; want a refusal naming the stage, never `not running`", m.flash)
	}
	if got, want := m.legend(), "stage build · read-only · esc back"; got != want {
		t.Errorf("legend = %q; want %q", got, want)
	}
	if got := m.contextGauge(); got != "" {
		t.Errorf("gauge = %q; want none at a stage level", strip(got))
	}
	if got := leftStatus(m); !strings.Contains(got, "alpha · thinking") {
		t.Errorf("status = %q; want the working item named, as the conversation's row names it", got)
	}
}

// An item whose label is an absolute path is shown by its short name everywhere its run is named —
// its head's card, its row in the stage view, the trail of the run it opens and the status line's
// phrase — and the path never reaches the screen. An item phase carrying no short name (an older
// transcript's) shows its label.
func TestStageViewShowsAnItemByItsShortName(t *testing.T) {
	t.Parallel()
	const path = "/home/u/.apogee/scratch/s1/workflows/w1/part-foo"
	m := modelWithRecipeStages(t, &fakeEngine{})
	startStubWorker(t, &m)
	tr := &m.transcript
	tr.apply(stageFinished("build", 1))
	tr.apply(stageStarted("check", 1, 2, 0))
	named := itemStartedIn("run.c1", "check", path, 1, 0, 1)
	named.ItemName = "part-foo"
	tr.apply(named)
	itemSays(tr, recipeCall, "run.c1", "part-foo is at work")
	startItem(tr, "run.c2", "check", "gamma", 1, 1, 1)
	m.acts.put(itemRef("run.c1"), runActivity{
		act:   activity{kind: actThinking, depth: 1, spawn: recipeCall},
		since: time.Now(),
	})
	m.refreshViewport()

	c1, c2 := workflowItemHeadAt(tr.entries, "run.c1"), workflowItemHeadAt(tr.entries, "run.c2")
	if got := tr.entries[c1].tool; got.Target != "part-foo" || got.agentName != "part-foo" {
		t.Errorf("the item head names %q (run %q); want the short name part-foo", got.Target, got.agentName)
	}
	if got := tr.entries[c2].tool.Target; got != "gamma" {
		t.Errorf("a head whose phase carries no short name names %q; want its label gamma", got)
	}
	if got := leftStatus(m); !strings.Contains(got, "part-foo · thinking") || strings.Contains(got, path) {
		t.Errorf("status = %q; want the working item named part-foo, never by its path", got)
	}

	m = clickLine(t, m, stageRowLine(t, m, 2))

	painted := strip(strings.Join(m.lines, "\n"))
	if !strings.Contains(painted, "part-foo") || !strings.Contains(painted, "gamma") || strings.Contains(painted, path) {
		t.Errorf("the stage view names its items other than part-foo and gamma:\n%s", painted)
	}

	m = clickLine(t, m, headerLineOf(t, m, c1))
	if got, want := trailOnScreen(m), "← main › audit › check › part-foo"; !strings.HasPrefix(got, want) {
		t.Errorf("the item's trail = %q; want it to read %q", got, want)
	}
}

// A stage level stands exactly as long as its workflow block does, and the paint re-roots at it.
func TestStageViewFollowsItsBlock(t *testing.T) {
	t.Parallel()
	m := modelWithRecipeStages(t, &fakeEngine{})
	m = clickLine(t, m, stageRowLine(t, m, 1))

	m.reseatViewStack()
	if !m.viewedStage().isStage() || !m.transcript.stage.isStage() {
		t.Fatal("a reseat with the block standing closed its stage view")
	}

	m.transcript.reset()
	m.reseatViewStack()
	if m.inRunView() || m.transcript.stage.isStage() {
		t.Errorf("a stage view outlived its block (stack %d, stage %+v)", len(m.viewStack), m.transcript.stage)
	}
}

// The block cursor stops on every stage row, and ⏎ on one opens it as a click does.
func TestBlockCursorReachesTheStageRows(t *testing.T) {
	t.Parallel()
	m := modelWithRecipeStages(t, &fakeEngine{})
	stops := cursorStops(m.lineTargets, m.pads)
	for stage := range 3 {
		if line := stageRowLine(t, m, stage); !slices.Contains(stops, line) {
			t.Errorf("stage row %d (line %d) is no cursor stop %v", stage, line, stops)
		}
	}

	m = step(t, step(t, step(t, m, keyAltUp()), keyAltUp()), keyEnter())

	if got := m.viewedStage(); got != (stageLevel{call: recipeCall, place: 2}) {
		t.Errorf("⌥↑ ⌥↑ ⏎ opened %+v; want the build stage's view", got)
	}
}
