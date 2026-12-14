package tui

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/scheme"
	"github.com/airiclenz/apogee/internal/testtime"
)

// ----------------------------------------------------------------------------
// Mouse: click-to-position + drag-to-select in the prompt (mouse.go)
// ----------------------------------------------------------------------------

// modelWithInput builds a ready idle model whose prompt already holds value, laid out so the
// input box height and the content rectangle are settled before any mouse event.
func modelWithInput(t *testing.T, value string) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.input.SetValue(value)
	m.layout()
	return m
}

// click/drag/release Msg constructors at an absolute screen cell with the left button.
func leftClick(x, y int) tea.MouseClickMsg {
	return tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft}
}
func leftDrag(x, y int) tea.MouseMotionMsg {
	return tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseLeft}
}
func leftRelease(x, y int) tea.MouseReleaseMsg {
	return tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft}
}

// noneMotion is the button-less motion some terminals send INSTEAD of a release (SGR
// "ESC[<35;x;ym" — the release with the motion bit set): a motion carrying no button at all.
func noneMotion(x, y int) tea.MouseMotionMsg {
	return tea.MouseMotionMsg{X: x, Y: y, Button: tea.MouseNone}
}

// TestClickPositionsCaret feeds a click through Update and checks the caret landed on the
// clicked character. The content rectangle for an 80x24, single-row prompt starts at x=2
// (border + padding) and the text row sits at
// y = height - bottomRuleHeight - footerRows() - inputBorderRows = 20 — the box's own bottom
// border, the footer's single line and the ▁ hairline are what stand below it.
func TestClickPositionsCaret(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	textRowY := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows // single content row, bottom-anchored above the footer

	m = step(t, m, leftClick(2+6, textRowY)) // x0(2) + column 6 → the 'w'
	if got := m.input.Line(); got != 0 {
		t.Fatalf("Line() = %d, want 0", got)
	}
	if got := m.input.Column(); got != 6 {
		t.Fatalf("Column() = %d, want 6 (the 'w' in 'hello world')", got)
	}
	if !m.sel.active || m.sel.anchorOff != 6 || m.sel.headOff != 6 {
		t.Fatalf("a bare click should arm a collapsed selection at offset 6, got %+v", m.sel)
	}
}

// TestClickPositionsCaretMultiline checks row mapping (and the +1-per-newline offset) on a
// two-row prompt.
func TestClickPositionsCaretMultiline(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "ab\ncd")
	// Two content rows, bottom-anchored: the LAST one ("cd") sits at
	// y = height - bottomRuleHeight - footerRows() - inputBorderRows, whatever the box's height.
	row1Y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+1, row1Y)) // x0(2) + column 1 → the 'd'
	if m.input.Line() != 1 || m.input.Column() != 1 {
		t.Fatalf("caret at row %d col %d, want row 1 col 1", m.input.Line(), m.input.Column())
	}
	if m.sel.anchorOff != 4 { // a(0) b(1) \n(2) c(3) d(4)
		t.Fatalf("anchorOff = %d, want 4", m.sel.anchorOff)
	}
}

// fillsTheInputWidth returns a run of the given rune long enough to make its display width REACH
// the prompt's wrap width exactly — the geometry bubbles' wrap answers with a PHANTOM trailing
// sub-line, the seat it keeps for a caret past a full line. The width is asked of the widget
// (Width() is the wrap width after the prompt gutter and borders come off) rather than restated,
// so the fill holds whatever the frame around the box costs.
func fillsTheInputWidth(t *testing.T, m Model, r rune) string {
	t.Helper()
	cells := uniseg.StringWidth(string(r))
	if cells < 1 {
		t.Fatalf("fill rune %q measures %d cells", r, cells)
	}
	fill := strings.Repeat(string(r), m.input.Width()/cells)
	if pad := m.input.Width() - uniseg.StringWidth(fill); pad > 0 {
		fill += strings.Repeat("a", pad) // an odd width tops up with a narrow rune
	}
	return fill
}

// TestClickBelowPhantomWrappedLineSeatsCaret is the mouse-path regression for the phantom
// trailing sub-line. bubbles' wrap appends one to a logical line whose content REACHES the width,
// and its CursorDown can never enter it — the step's column guess clamps at len(line)-1 while that
// sub-line starts at len(line) — so a walk of bare CursorDowns stood still on such a line and a
// click on the row BELOW it landed a row short, on the wrong logical line entirely. The Height-aware
// walk crosses the whole logical line instead, and the phantom row is itself clickable: a click
// there seats the caret at that line's END, where CursorEnd puts the keyboard's.
//
// The CJK case is the same geometry with wide runes, which shift the fill point: the line reaches
// the width in half as many runes, so a walk that counted runes rather than cells would miss it.
func TestClickBelowPhantomWrappedLineSeatsCaret(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		fill rune
	}{
		{"narrow runes", 'a'},
		{"wide runes", '日'},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fill := fillsTheInputWidth(t, modelWithInput(t, ""), tc.fill)
			m := modelWithInput(t, fill+"\nsecond")

			// The geometry the test rests on: the first logical line wraps to TWO visual rows (its
			// content plus the phantom), both on screen, unscrolled.
			m.input.MoveToBegin()
			if got := m.input.LineInfo().Height; got != 2 {
				t.Fatalf("first logical line occupies %d visual rows, want 2 (content + phantom)", got)
			}
			x0, y0, _, h := m.inputContentRect()
			if h < 3 || m.input.ScrollYOffset() != 0 {
				t.Fatalf("box shows %d rows at scroll offset %d, want ≥3 rows unscrolled",
					h, m.input.ScrollYOffset())
			}

			// A click on the row BELOW the phantom names the second logical line's first cell.
			below := step(t, m, leftClick(x0, y0+2))
			if below.input.Line() != 1 || below.input.Column() != 0 {
				t.Fatalf("click below the phantom row seated the caret at row %d col %d, want row 1 col 0",
					below.input.Line(), below.input.Column())
			}
			if want := len([]rune(fill)) + 1; below.sel.anchorOff != want {
				t.Fatalf("anchorOff = %d, want %d (the rune after the newline)", below.sel.anchorOff, want)
			}
			// The auto-grow re-clamp runs on that same seat and must not move it.
			below.reseatInput()
			if below.input.Line() != 1 || below.input.Column() != 0 {
				t.Fatalf("reseatInput moved the caret to row %d col %d", below.input.Line(), below.input.Column())
			}

			// A click ON the phantom row seats the caret at the first logical line's end.
			phantom := step(t, m, leftClick(x0, y0+1))
			if phantom.input.Line() != 0 || phantom.input.Column() != len([]rune(fill)) {
				t.Fatalf("click on the phantom row seated the caret at row %d col %d, want row 0 col %d",
					phantom.input.Line(), phantom.input.Column(), len([]rune(fill)))
			}
			phantom.reseatInput()
			if phantom.input.Line() != 0 || phantom.input.Column() != len([]rune(fill)) {
				t.Fatalf("reseatInput moved the caret to row %d col %d", phantom.input.Line(), phantom.input.Column())
			}
		})
	}
}

// TestDragSelectsAndCopies drives press → drag → release and checks the selection span, the
// copy Cmd, and the confirmation flash.
func TestDragSelectsAndCopies(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+0, y)) // anchor at column 0
	m = step(t, m, leftDrag(2+5, y))  // drag head to column 5 → "hello"
	if m.sel.anchorOff != 0 || m.sel.headOff != 5 {
		t.Fatalf("selection offsets = (%d,%d), want (0,5)", m.sel.anchorOff, m.sel.headOff)
	}
	if got := selectionText(m.input.Value(), m.sel.anchorOff, m.sel.headOff); got != "hello" {
		t.Fatalf("selected text = %q, want %q", got, "hello")
	}

	m, cmd := stepCmd(t, m, leftRelease(2+5, y))
	if cmd == nil {
		t.Fatal("release of a non-empty selection should return a copy Cmd, got nil")
	}
	if !strings.Contains(m.flash, "copied 5 chars") {
		t.Fatalf("flash = %q, want it to mention 'copied 5 chars'", m.flash)
	}
}

// recordSystemClipboard substitutes the system-clipboard seam (clipboard.go) with a recorder that
// returns err, restoring the real one when the test ends. The returned channel carries every text
// handed over. The seam exists precisely because the real write shells out to a platform program
// (pbcopy, xclip, clip.exe) that a unit test cannot count on having. It also swaps the tmux seam
// for a no-op: a copy test fires the whole batch, and a suite run inside tmux must never spawn the
// real `tmux load-buffer -w` and overwrite the developer's own buffer.
func recordSystemClipboard(t *testing.T, err error) <-chan string {
	t.Helper()
	previous, previousTmux := writeSystemClipboard, writeTmuxClipboard
	t.Cleanup(func() { writeSystemClipboard, writeTmuxClipboard = previous, previousTmux })
	wrote := make(chan string, 4)
	writeSystemClipboard = func(_, text string) error {
		wrote <- text
		return err
	}
	writeTmuxClipboard = func(string, string) error { return nil }
	return wrote
}

// recordTmuxClipboard substitutes the tmux seam (clipboard.go) with a recorder that returns err,
// restoring the real one when the test ends; the returned channel carries every text handed over.
// It records the system clipboard first (recordSystemClipboard) so the copy it watches reaches no
// real clipboard program either — and since cleanups run last-in first-out, the recorder here is
// undone before that helper restores both real seams.
func recordTmuxClipboard(t *testing.T, err error) <-chan string {
	t.Helper()
	recordSystemClipboard(t, nil)
	previous := writeTmuxClipboard
	t.Cleanup(func() { writeTmuxClipboard = previous })
	wrote := make(chan string, 4)
	writeTmuxClipboard = func(_, text string) error {
		wrote <- text
		return err
	}
	return wrote
}

// fireBatch runs the Cmds inside a tea.Batch the way the runtime does — each on its own goroutine,
// no ordering — and returns WITHOUT waiting for them. Waiting would mean sitting out copyFlash's
// two-second flash tick, which shares the batch with the three clipboard writes (OSC52, the system
// clipboard, tmux); the caller waits on the one Cmd it cares about instead.
func fireBatch(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		t.Fatalf("copy Cmd produced %T, want a tea.BatchMsg of the clipboard writes and the tick", msg)
	}
	for _, c := range batch {
		go c() // the msgs go nowhere in a test that drives the seam directly
	}
}

// TestDragCopyAlsoWritesTheSystemClipboard pins the fallback the ISSUES defect asked for: the copy
// a drag-release produces hands the SAME text to the host's clipboard program, so a terminal that
// silently drops OSC 52 still ends up holding the selection. OSC 52 stays in the batch beside it —
// this asserts the addition, not a replacement.
//
// serial: recordSystemClipboard swaps the package-level writeSystemClipboard and writeTmuxClipboard
// seams.
func TestDragCopyAlsoWritesTheSystemClipboard(t *testing.T) {
	wrote := recordSystemClipboard(t, nil)

	m := modelWithInput(t, "hello world")
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+0, y))
	m = step(t, m, leftDrag(2+5, y))
	_, cmd := stepCmd(t, m, leftRelease(2+5, y))
	if cmd == nil {
		t.Fatal("release of a non-empty selection should return a copy Cmd, got nil")
	}
	fireBatch(t, cmd)

	select {
	case got := <-wrote:
		if got != "hello" {
			t.Fatalf("system clipboard received %q, want the selection %q", got, "hello")
		}
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("the copy never reached the system clipboard")
	}
}

// TestSystemClipboardFailureStillConfirmsTheCopy pins the fallback as BEST-EFFORT: on a machine
// with no clipboard program the copy must degrade to exactly the old OSC-52-only behaviour — the
// confirmation flash stands, the error surfaces nowhere, and nothing panics.
//
// serial: recordSystemClipboard swaps the package-level writeSystemClipboard and writeTmuxClipboard
// seams.
func TestSystemClipboardFailureStillConfirmsTheCopy(t *testing.T) {
	wrote := recordSystemClipboard(t, errors.New("no clipboard program on this host"))

	m := modelWithInput(t, "hello world")
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+0, y))
	m = step(t, m, leftDrag(2+5, y))
	m, cmd := stepCmd(t, m, leftRelease(2+5, y))
	if cmd == nil {
		t.Fatal("release of a non-empty selection should return a copy Cmd, got nil")
	}
	if !strings.Contains(m.flash, "copied 5 chars") {
		t.Fatalf("flash = %q, want a failed system write to leave 'copied 5 chars' standing", m.flash)
	}
	fireBatch(t, cmd)

	select {
	case <-wrote:
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("the copy never reached the system clipboard")
	}
	if msg := systemClipboardCmd("", "hello")(); msg != nil {
		t.Fatalf("a failed system write produced msg %#v, want nil — it must dispatch nothing", msg)
	}
	<-wrote
}

// TestTmuxClipboardReceivesTheDragCopy pins the tmux route (apogee-tmux-copy-dropped): the copy a
// prompt drag-release produces hands the SAME text to the tmux seam, beside OSC 52 and the system
// write, so tmux on its default `set-clipboard external` — which drops an application's OSC 52 —
// still forwards the selection to the outer terminal's clipboard.
//
// serial: recordTmuxClipboard swaps the package-level writeSystemClipboard and writeTmuxClipboard
// seams.
func TestTmuxClipboardReceivesTheDragCopy(t *testing.T) {
	wrote := recordTmuxClipboard(t, nil)
	m := modelWithInput(t, "héllo wörld")
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+0, y))
	m = step(t, m, leftDrag(2+5, y))
	_, cmd := stepCmd(t, m, leftRelease(2+5, y))
	if cmd == nil {
		t.Fatal("release of a non-empty selection should return a copy Cmd, got nil")
	}
	fireBatch(t, cmd)

	select {
	case got := <-wrote:
		if got != "héllo" {
			t.Fatalf("tmux received %q, want the selection %q", got, "héllo")
		}
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("the copy never reached the tmux seam")
	}
}

// TestTmuxClipboardFailureStillConfirmsTheCopy pins the tmux route as BEST-EFFORT: a tmux that
// refuses the buffer (set-clipboard off, a dead server) leaves the confirmation flash standing,
// surfaces the error nowhere, and the Cmd dispatches nothing.
//
// serial: recordTmuxClipboard swaps the package-level writeSystemClipboard and writeTmuxClipboard
// seams.
func TestTmuxClipboardFailureStillConfirmsTheCopy(t *testing.T) {
	wrote := recordTmuxClipboard(t, errors.New("tmux: no server running"))
	m := modelWithInput(t, "hello world")
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+0, y))
	m = step(t, m, leftDrag(2+5, y))
	m, cmd := stepCmd(t, m, leftRelease(2+5, y))
	if cmd == nil {
		t.Fatal("release of a non-empty selection should return a copy Cmd, got nil")
	}
	if !strings.Contains(m.flash, "copied 5 chars") {
		t.Fatalf("flash = %q, want a failed tmux write to leave 'copied 5 chars' standing", m.flash)
	}
	fireBatch(t, cmd)

	select {
	case <-wrote:
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("the copy never reached the tmux seam")
	}
	if msg := tmuxClipboardCmd("", "hello")(); msg != nil {
		t.Fatalf("a failed tmux write produced msg %#v, want nil — it must dispatch nothing", msg)
	}
	<-wrote
}

// TestBareClickReleaseDoesNotCopy ensures a click without a drag leaves the caret but copies
// nothing (no flash, no Cmd) and collapses the selection.
func TestBareClickReleaseDoesNotCopy(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+3, y))
	m, cmd := stepCmd(t, m, leftRelease(2+3, y))
	if cmd != nil {
		t.Fatal("a bare click+release should not copy, got a Cmd")
	}
	if m.flash != "" {
		t.Fatalf("flash = %q, want empty after a bare click", m.flash)
	}
	if m.sel.active {
		t.Fatal("a bare click+release should collapse the selection")
	}
}

// TestClickOnBottomChromeSelectsNothing is the mouse half of the box closing its own frame. The
// box grew a ╰──╯ bottom border row and the footer shed its three rows for one line plus the ▁
// hairline under it, so below the prompt's last text row there are now exactly three chrome rows —
// the box's bottom border, the footer's line, and the hairline — and none of them addresses
// anything: a click on any one positions no caret, arms no prompt selection, and (being past the
// drawn transcript) arms no transcript selection either. The box's TOP border is asserted beside
// them because it is the same rule one row up.
//
// The rows are DERIVED from inputContentRect and the layout constants rather than counted by hand,
// and the run below them is asserted CONTIGUOUS down to the terminal's last row — which is what
// makes this catch a row the frame gains or loses rather than only the rows it has today.
func TestClickOnBottomChromeSelectsNothing(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	m.input.MoveToEnd()
	wantCol := m.input.Column()

	_, y0, _, h := m.inputContentRect()
	rows := []struct {
		name string
		y    int
	}{
		{"box top border", y0 - 1},
		{"box bottom border", y0 + h},
		{"footer line", m.height - bottomRuleHeight - m.footerRows()},
		{"bottom hairline", m.height - bottomRuleHeight},
	}
	for i := 2; i < len(rows); i++ {
		if rows[i].y != rows[i-1].y+1 {
			t.Fatalf("the %s is at row %d and the %s at %d; the bottom chrome must be one contiguous run",
				rows[i].name, rows[i].y, rows[i-1].name, rows[i-1].y)
		}
	}
	if last := rows[len(rows)-1].y; last != m.height-1 {
		t.Fatalf("the bottom chrome ends at row %d, want the terminal's last row %d", last, m.height-1)
	}

	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			live := m
			live.sel = fieldSel{active: true, anchorOff: 0, headOff: 5}

			live = step(t, live, leftClick(2+3, r.y))

			if live.sel.active {
				t.Errorf("a click on the %s armed a prompt selection: %+v", r.name, live.sel)
			}
			if live.transcriptSel.active {
				t.Errorf("a click on the %s armed a transcript selection: %+v", r.name, live.transcriptSel)
			}
			if got := live.input.Column(); got != wantCol {
				t.Errorf("a click on the %s moved the caret to column %d, want it left at %d", r.name, got, wantCol)
			}
		})
	}
}

// TestClickOffFieldDeselects checks that clicking outside the text rows clears a selection.
func TestClickOffFieldDeselects(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	m.sel = fieldSel{active: true, anchorOff: 0, headOff: 5}

	m = step(t, m, leftClick(5, 0)) // y=0 is the transcript, well above the input box
	if m.sel.active {
		t.Fatal("a click off the prompt should clear the selection")
	}
}

// TestClickPositionsCaretWhileRunning replaces TestClickIgnoredWhileRunning: the prompt is
// editable while a worker runs (the human is typing an interjection into it), so a click there
// positions the caret and arms a prompt selection exactly as it does at idle — the prompt half of
// "select at any point in time" (ADR 0025; the plan's decision 9).
func TestClickPositionsCaretWhileRunning(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	startStubWorker(t, &m)
	m.input.MoveToEnd()

	m = step(t, m, leftClick(2+0, 24-bottomRuleHeight-m.footerRows()-inputBorderRows)) // column 0 of the single content row
	if got := m.input.Column(); got != 0 {
		t.Fatalf("click did not position the caret while running (col %d, want 0)", got)
	}
	if !m.sel.active || m.sel.anchorOff != 0 || m.sel.headOff != 0 {
		t.Fatalf("a click while running should arm a collapsed selection at offset 0, got %+v", m.sel)
	}
}

// TestKeypressClearsSelection checks the single chokepoint in handleKey drops a live selection.
// It is the rule for every key that MOVES ON from what was selected. The two destructive keys are
// carved out of it and CONSUME the span instead — backspace and del delete the selected text
// (TestSelectionDeleteKeys) — which is a different fate, not an exception to the clear: the
// chokepoint drops the stale coordinates either way.
func TestKeypressClearsSelection(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	m.sel = fieldSel{active: true, anchorOff: 0, headOff: 5}

	m = step(t, m, tea.KeyPressMsg{Code: 'x'})
	if m.sel.active {
		t.Fatal("a keypress should clear the mouse selection")
	}
}

// dragSelect drives a real click-drag-release across the prompt's first content row, from display
// cell fromCol to toCol — the mouse path a human takes to highlight text. The row and the left
// margin are ASKED of the layout (inputContentRect) rather than restated, so the helper follows the
// box wherever it sits.
func dragSelect(t *testing.T, m Model, fromCol, toCol int) Model {
	t.Helper()
	x0, y0, _, _ := m.inputContentRect()
	m = step(t, m, leftClick(x0+fromCol, y0))
	m = step(t, m, leftDrag(x0+toCol, y0))
	return step(t, m, leftRelease(x0+toCol, y0))
}

// TestSelectionDeleteKeys is the issue register's "backspace/del on selected text should delete
// it": with a highlight standing, both destructive keys take the whole span and seat the caret
// where the span began — whichever direction the drag ran, since a right-to-left drag names the
// same text.
func TestSelectionDeleteKeys(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		fromCol, toCol int
		key            tea.KeyPressMsg
	}{
		{"backspace", 0, 5, tea.KeyPressMsg{Code: tea.KeyBackspace}},
		{"delete", 0, 5, tea.KeyPressMsg{Code: tea.KeyDelete}},
		{"backwards drag names the same span", 5, 0, tea.KeyPressMsg{Code: tea.KeyBackspace}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := dragSelect(t, modelWithInput(t, "hello world"), c.fromCol, c.toCol)
			if !m.sel.active || m.sel.anchorOff == m.sel.headOff {
				t.Fatalf("the drag armed no selection to delete: %+v", m.sel)
			}

			m = step(t, m, c.key)

			if got := m.input.Value(); got != " world" {
				t.Fatalf("input = %q, want the selected range gone", got)
			}
			if row, col := m.input.Line(), m.input.Column(); row != 0 || col != 0 {
				t.Errorf("caret at (%d,%d), want it at the span's start (0,0)", row, col)
			}
			if m.sel.active {
				t.Errorf("the selection outlived the text it named: %+v", m.sel)
			}
		})
	}
}

// The cut is by RUNE, not by byte: a span over multi-byte text loses whole characters, never half
// of one. The difference is invisible in ASCII and corrupts the draft in Japanese.
func TestSelectionDeleteCutsRunes(t *testing.T) {
	t.Parallel()
	m := dragSelect(t, modelWithInput(t, "日本語のテキスト"), 0, 4) // 4 cells = the two double-width glyphs

	m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})

	if got, want := m.input.Value(), "語のテキスト"; got != want {
		t.Fatalf("input = %q, want %q", got, want)
	}
}

// The prompt is editable while a worker runs — the human is typing an interjection into it (ADR
// 0025) — so the selection delete lands there exactly as it does at idle.
func TestSelectionDeleteWhileRunning(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	startStubWorker(t, &m)

	m = dragSelect(t, m, 0, 5)
	m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})

	if got := m.input.Value(); got != " world" {
		t.Fatalf("input = %q, want the selected range gone while a worker runs", got)
	}
}

// With nothing highlighted, backspace keeps both of its existing meanings — the carve-out stands in
// front of them and must stay out of their way. A bare click is among the "nothing highlighted"
// cases: it leaves a COLLAPSED span, which is a caret, not a selection.
func TestBackspaceWithoutSelectionIsUnchanged(t *testing.T) {
	t.Parallel()
	t.Run("non-empty box deletes one rune", func(t *testing.T) {
		t.Parallel()
		m := modelWithInput(t, "hello")
		m.input.MoveToEnd()

		m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
		if got := m.input.Value(); got != "hell" {
			t.Fatalf("input = %q, want a single rune deleted", got)
		}
	})
	t.Run("a bare click deletes one rune", func(t *testing.T) {
		t.Parallel()
		m := dragSelect(t, modelWithInput(t, "hello"), 5, 5) // press and release on the same cell

		m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
		if got := m.input.Value(); got != "hell" {
			t.Fatalf("input = %q, want a single rune deleted", got)
		}
	})
	t.Run("empty box pops the queued interjection", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(t)
		m.pendingInterjections = []queuedInterjection{staged(1, "held row")}

		m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
		if got := m.input.Value(); got != "held row" {
			t.Fatalf("input = %q, want the queued row popped back into the box", got)
		}
	})
}

// TestShadeCellsPreservesGlyphs checks that shading a cell range neither adds nor drops visible
// characters — only styling changes.
func TestShadeCellsPreservesGlyphs(t *testing.T) {
	t.Parallel()
	const line = "hello world"
	th := newTestModel(t).th
	out := shadeCells(th.measure, line, 2, 5, th.selection)
	if got := ansi.Strip(out); got != line {
		t.Fatalf("shadeCells changed the glyphs: %q, want %q", got, line)
	}
}

// TestHighlightInputPreservesGlyphs checks the rendered prompt block keeps its text when a
// selection is overlaid (the highlight is styling-only).
func TestHighlightInputPreservesGlyphs(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	m.sel = fieldSel{
		active:    true,
		anchorOff: 0, headOff: 5,
		anchorVis: cell{0, 0}, headVis: cell{0, 5},
	}
	view := m.input.View()
	if got, want := ansi.Strip(m.highlightInput(view)), ansi.Strip(view); got != want {
		t.Fatalf("highlightInput changed the glyphs:\n got %q\nwant %q", got, want)
	}
}

// selectionBg is the truecolor SGR the dark scheme's `selection` role paints as — the marker that
// the selection background actually reached the rendered output. It is DERIVED from the scheme
// rather than written out: the schemes stay under tuning, so retuning `selection` must never fail a
// test (owner call, 2026-08-11), and what the tests below are about is whether that tone arrives at
// all, not which tone it is.
var selectionBg = func() string {
	r, g, b, _ := lipgloss.Color(scheme.Default().Selection).RGBA()
	return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
}()

// TestViewRendersSelectionHighlight drives a full drag through Update and confirms the
// selection background appears in the whole-screen View — end-to-end, not just the helper.
func TestViewRendersSelectionHighlight(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows
	m = step(t, m, leftClick(2+0, y))
	m = step(t, m, leftDrag(2+5, y))

	if before := newTestModel(t).View().Content; strings.Contains(before, selectionBg) {
		t.Fatal("the selection colour must not appear without a selection")
	}
	if got := m.View().Content; !strings.Contains(got, selectionBg) {
		t.Fatal("active selection did not reach the rendered View (no highlight background)")
	}
}

// ----------------------------------------------------------------------------
// Cell-vs-rune caret mapping: clicks/drags land on the right rune with wide glyphs
// ----------------------------------------------------------------------------

// TestClickPositionsCaretCJK is the end-to-end regression for the caret fix: a click at a display
// column on a line of wide glyphs lands the caret on the rune under that column, not the rune at
// that column's numeric value (offset 4 = 't' under the buggy cell-as-rune path).
func TestClickPositionsCaretCJK(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "日本語 text")
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+4, y)) // display cell 4 = the start of 語
	if m.input.Line() != 0 || m.input.Column() != 2 {
		t.Fatalf("caret at row %d col %d, want row 0 col 2 (the rune 語)", m.input.Line(), m.input.Column())
	}
	if !m.sel.active || m.sel.anchorOff != 2 {
		t.Fatalf("click should arm a collapsed selection at rune offset 2, got %+v", m.sel)
	}
}

// TestDragCopyCJKMatchesHighlight is the clipboard-vs-highlight regression: a drag over wide
// glyphs must copy the runes actually under the highlighted cells. Dragging cells [0,6) over
// "日本語 text" highlights the three Han glyphs, so the clipboard must hold exactly "日本語" —
// the buggy path copied "日本語 te" (six runes, treating the cell span as a rune span).
func TestDragCopyCJKMatchesHighlight(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "日本語 text")
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+0, y)) // anchor at cell 0
	m = step(t, m, leftDrag(2+6, y))  // head at cell 6 → the three wide glyphs
	if m.sel.anchorOff != 0 || m.sel.headOff != 3 {
		t.Fatalf("selection rune offsets = (%d,%d), want (0,3)", m.sel.anchorOff, m.sel.headOff)
	}
	if got := selectionText(m.input.Value(), m.sel.anchorOff, m.sel.headOff); got != "日本語" {
		t.Fatalf("copied text = %q, want %q (must match the highlighted cells)", got, "日本語")
	}

	m, cmd := stepCmd(t, m, leftRelease(2+6, y))
	if cmd == nil {
		t.Fatal("release of a non-empty selection should return a copy Cmd, got nil")
	}
	if !strings.Contains(m.flash, "copied 3 chars") {
		t.Fatalf("flash = %q, want 'copied 3 chars'", m.flash)
	}
}

// TestDragCopyAcrossSoftWrap drives a click and drag on the second visual row of a soft-wrapped
// logical line and checks the copied runes are the ones under the cells. The wrap width is
// discovered at runtime (a max-x click lands the caret at the end of row 0), so the test does not
// hard-code the textarea's wrap column.
func TestDragCopyAcrossSoftWrap(t *testing.T) {
	t.Parallel()
	// One logical line (no '\n') long enough to wrap; a distinctive tail makes the copied slice
	// unambiguous.
	value := strings.Repeat("a", 90) + "0123456789tail"
	m := modelWithInput(t, value)

	x0, y0, w, h := m.inputContentRect()
	if h < 2 {
		t.Fatalf("value did not wrap: box height %d, want ≥2 visual rows", h)
	}

	// Calibrate: a click past the right edge of row 0 clamps to the row end; Column() is then the
	// rune count of the first visual sub-line (the wrap width).
	m = step(t, m, leftClick(x0+w, y0))
	wrap := m.input.Column()
	if wrap <= 0 || wrap >= len([]rune(value)) {
		t.Fatalf("calibrated wrap width = %d, want a genuine soft wrap", wrap)
	}

	// Now click+drag on row 1 (the last visual row, at y0+1): cells [3,8) → rune offsets
	// [wrap+3, wrap+8) of the single logical line.
	row1Y := y0 + 1
	m = step(t, m, leftClick(x0+3, row1Y))
	if got, want := m.input.Column(), wrap+3; got != want {
		t.Fatalf("caret column after row-1 click = %d, want %d (wrap %d + 3)", got, want, wrap)
	}
	m = step(t, m, leftDrag(x0+8, row1Y))
	if m.sel.anchorOff != wrap+3 || m.sel.headOff != wrap+8 {
		t.Fatalf("selection offsets = (%d,%d), want (%d,%d)", m.sel.anchorOff, m.sel.headOff, wrap+3, wrap+8)
	}
	runes := []rune(value)
	want := string(runes[wrap+3 : wrap+8])
	if got := selectionText(value, m.sel.anchorOff, m.sel.headOff); got != want {
		t.Fatalf("copied text = %q, want %q (the runes under cells [3,8) of row 1)", got, want)
	}
}

// ----------------------------------------------------------------------------
// Bracketed paste runs the same edit path as a keypress (model.go Update)
// ----------------------------------------------------------------------------

// TestPasteInsertsAndRefreshes checks a PasteMsg inserts the content, drops any live selection,
// and runs layout() — the box grows to fit a multi-line paste, which the buggy default-case path
// deferred until the next keypress.
func TestPasteInsertsAndRefreshes(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "")
	before := m.input.Height()
	m.sel = fieldSel{active: true, anchorOff: 0, headOff: 3} // a stale selection to be dropped

	m = step(t, m, tea.PasteMsg{Content: "line1\nline2\nline3"})

	if got := m.input.Value(); got != "line1\nline2\nline3" {
		t.Fatalf("paste did not insert: value = %q", got)
	}
	if m.sel.active {
		t.Fatal("paste should clear the live selection before its coords go stale")
	}
	if m.input.Height() <= before {
		t.Fatalf("box did not grow for the multi-line paste (layout ran?): before %d, after %d", before, m.input.Height())
	}
}

// TestPasteRecomputesAutocomplete checks the paste path re-derives the autocomplete overlay: a
// pasted "/comp" opens the command overlay exactly as typing it would.
func TestPasteRecomputesAutocomplete(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "")
	m = step(t, m, tea.PasteMsg{Content: "/comp"})
	if !m.autocomplete.active || m.autocomplete.kind != acCommand {
		t.Fatalf("paste did not recompute the command autocomplete: %+v", m.autocomplete)
	}
}

// TestPasteIgnoredWhereInputIsInert checks a paste is dropped in the states that refuse keypress
// edits too — an approval decision and the errored dismiss own the keyboard there. The running
// state is deliberately NOT among them any more: TestPasteWhileRunningTypes (interject_test.go)
// replaced TestPasteIgnoredWhileRunning when typing while the model works landed (ADR 0025).
func TestPasteIgnoredWhereInputIsInert(t *testing.T) {
	t.Parallel()
	for _, state := range []uiState{stateAwaitingApproval, stateErrored} {
		m := modelWithInput(t, "keep")
		m.state = state
		m = step(t, m, tea.PasteMsg{Content: "junk"})
		if got := m.input.Value(); got != "keep" {
			t.Fatalf("paste at state %v must not edit the input, got %q", state, got)
		}
	}
}

// ----------------------------------------------------------------------------
// Transcript: screen-space drag-to-select-to-copy in the viewport (mouse.go)
// ----------------------------------------------------------------------------

// modelWithTranscript builds a ready idle model whose transcript holds a single user prompt,
// rendered into m.lines and laid out so the viewport rectangle is settled before any mouse event.
func modelWithTranscript(t *testing.T, prompt string) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.addUser(prompt, nil)
	m.refreshViewport()
	return m
}

// TestTranscriptSelectionText is the extraction math: it slices display-cell ranges out of fake
// rendered lines (ANSI-styled, wide glyphs, a blank between-blocks line, trailing pad) and checks
// the plain text copied — trailing pad trimmed, styling stripped, reading order normalised.
func TestTranscriptSelectionText(t *testing.T) {
	t.Parallel()
	sty := lipgloss.NewStyle().Foreground(lipgloss.Color("5"))
	lines := []string{
		sty.Render("hello world") + "     ", // ANSI-styled content with 5 cells of trailing pad
		"日本語 text",                          // wide (2-cell) glyphs
		"",                                  // a blank between-blocks line
		"tail",
	}
	// Every glyph in the fixtures measures the same under both width methods, so the extraction
	// math is the only thing under test here; the case the two measures disagree about has its
	// own painted test (TestTranscriptClickSelectsThePaintedGlyph).
	measure := newWidthAuthority()
	cases := []struct {
		name string
		a, b contentCell
		want string
	}{
		{"single line trims trailing pad", contentCell{0, 0}, contentCell{0, 20}, "hello world"},
		{"reversed span reads the same", contentCell{0, 20}, contentCell{0, 0}, "hello world"},
		{"mid-line cut", contentCell{0, 0}, contentCell{0, 5}, "hello"},
		{"wide glyphs by display cell", contentCell{1, 0}, contentCell{1, 6}, "日本語"},
		{"multi-line spans to the last cut", contentCell{0, 0}, contentCell{1, 6}, "hello world\n日本語"},
		{"blank line preserved across blocks", contentCell{0, 0}, contentCell{3, 4}, "hello world\n日本語 text\n\ntail"},
		{"rows past the end are clamped", contentCell{3, 0}, contentCell{9, 9}, "tail"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got := transcriptSelectionText(measure, lines, padRows{}, c.a, c.b)
			if got != c.want {
				t.Fatalf("transcriptSelectionText(%+v,%+v) = %q, want %q", c.a, c.b, got, c.want)
			}
			if strings.Contains(got, "\x1b") {
				t.Fatalf("copied text still carries ANSI escapes: %q", got)
			}
		})
	}
}

// TestTranscriptDragSelectsAndCopies drives a click → drag → release over the rendered prompt row
// and checks the extracted plain text, the copy Cmd, and the confirmation flash.
func TestTranscriptDragSelectsAndCopies(t *testing.T) {
	t.Parallel()
	m := modelWithTranscript(t, "hello world")
	w := m.viewport.Width()
	row := promptRow(t, m)

	m = step(t, m, leftClick(0, row)) // anchor at the prompt row's first cell
	m = step(t, m, leftDrag(w, row))  // drag past the right edge → the whole row
	if !m.transcriptSel.active {
		t.Fatal("a transcript drag did not arm a selection")
	}
	got := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
	if want := defaultGlyphs.user + " hello world"; got != want {
		t.Fatalf("selected text = %q, want %q (the rendered user block, pad trimmed)", got, want)
	}

	m, cmd := stepCmd(t, m, leftRelease(w, row))
	if cmd == nil {
		t.Fatal("release of a non-empty transcript selection should return a copy Cmd, got nil")
	}
	if !strings.Contains(m.flash, "copied") {
		t.Fatalf("flash = %q, want a copy confirmation", m.flash)
	}
}

// TestTranscriptBareClickCopiesNothing checks a click without a drag copies nothing (no flash, no
// Cmd) and collapses the selection — the same bare-click rule the prompt follows. It holds on a
// block's header too: a motionless click there toggles the block (its own tests below), and
// toggling is not copying — nothing reaches the clipboard and no confirmation is flashed.
func TestTranscriptBareClickCopiesNothing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		build func(t *testing.T) (Model, int, int) // the model and the screen cell the click lands on
	}{
		{"on an ordinary line", func(t *testing.T) (Model, int, int) {
			return modelWithTranscript(t, "hello world"), 2, 0
		}},
		{"on a block header", func(t *testing.T) (Model, int, int) {
			m := modelWithToolBlock(t, "ok   a\nok   b\nok   c\nPASS")
			return m, 2, screenRow(t, m, markedLine(t, m, targetHeader))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m, x, y := c.build(t)

			m = step(t, m, leftClick(x, y))
			m, cmd := stepCmd(t, m, leftRelease(x, y))
			if cmd != nil {
				t.Fatal("a bare transcript click+release should not copy, got a Cmd")
			}
			if m.flash != "" {
				t.Fatalf("flash = %q, want empty after a bare click", m.flash)
			}
			if m.transcriptSel.active {
				t.Fatal("a bare transcript click+release should collapse the selection")
			}
		})
	}
}

// ----------------------------------------------------------------------------
// A motionless click toggles the block under it (mouse.go, layout.md "Collapsed and expanded
// blocks")
// ----------------------------------------------------------------------------

// modelWithToolBlock builds a ready idle model holding one user prompt and one tool block whose
// result is output. A multi-line body is what gives the block something to reveal, and therefore
// what makes every row it paints a click target at all (render.go's target rule). The seeded start-up box is dropped so the block sits high enough to be on screen at any
// scroll position the tests park at.
func modelWithToolBlock(t *testing.T, output string) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser("run the tests", nil)
	m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "c1", Tool: "terminal", Arguments: []byte(`{"command":"go test ./..."}`)}})
	m.transcript.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "c1", Content: output}})
	m.refreshViewport()
	return m
}

// markedLine returns the index of the first rendered line the painter marked with kind, failing
// when the paint carries none — the fixture no longer exercises the surface under test.
func markedLine(t *testing.T, m Model, kind targetKind) int {
	t.Helper()
	for i, target := range m.lineTargets {
		if target.kind == kind {
			return i
		}
	}
	t.Fatalf("no rendered line is marked %v", kind)
	return -1
}

// blockExpanded reports the state of the block the marked line at index belongs to, read off the
// entry the painter's mark names.
func blockExpanded(t *testing.T, m Model, line int) bool {
	t.Helper()
	if line < 0 || line >= len(m.lineTargets) {
		t.Fatalf("line %d is outside the stashed target map (%d lines)", line, len(m.lineTargets))
	}
	return m.transcript.entries[m.lineTargets[line].entry].expanded
}

// clickCell drives a motionless click — press and release in the same cell, which is what the rule
// is written in terms of — and returns the model it left behind.
func clickCell(t *testing.T, m Model, x, y int) Model {
	t.Helper()
	m = step(t, m, leftClick(x, y))
	return step(t, m, leftRelease(x, y))
}

// TestTranscriptClickTogglesTheBlock is the rule itself: a motionless click anywhere on a block that
// hides something toggles it — its header, its target row, its body once the body is on the screen.
// Every row means the one thing now that the `+N more lines` count rides the leader row's outcome
// slot instead of a line of its own (collapsedRemainder).
func TestTranscriptClickTogglesTheBlock(t *testing.T) {
	t.Parallel()
	const output = "ok   a\nok   b\nok   c\nPASS"

	t.Run("a header toggles, and toggles back", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolBlock(t, output)
		header := markedLine(t, m, targetHeader)
		if blockExpanded(t, m, header) {
			t.Fatal("setup: the block is expanded before any click; collapsed is the default")
		}

		m = clickCell(t, m, 2, screenRow(t, m, header))
		if !blockExpanded(t, m, header) {
			t.Fatal("a click on the header did not expand the block")
		}
		if body := strings.Join(m.lines, "\n"); !strings.Contains(body, "PASS") || strings.Contains(body, "more line") {
			t.Fatalf("the expanded paint did not reach the viewport lines:\n%s", body)
		}

		m = clickCell(t, m, 2, screenRow(t, m, header))
		if blockExpanded(t, m, header) {
			t.Fatal("a second click on the header did not collapse the block")
		}
		if body := strings.Join(m.lines, "\n"); !strings.Contains(body, "more line") {
			t.Fatalf("the re-collapsed paint kept no remainder marker:\n%s", body)
		}
	})

	// The leader row is where the remainder count now lives, and it is the block's row like any
	// other: the click that used to land on a marker beneath it lands here and TOGGLES, so the same
	// spot closes the block again (collapsedRemainder).
	t.Run("the leader row carrying the count toggles", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolBlock(t, output)
		header := markedLine(t, m, targetHeader)
		leader := header + 1
		if got := m.lineTargets[leader]; got.kind != targetHeader || got.entry != m.lineTargets[header].entry {
			t.Fatalf("setup: line %d is marked %+v, not the block's own leader row", leader, got)
		}
		if !strings.Contains(strip(m.lines[leader]), "+4 more lines") {
			t.Fatalf("setup: the leader row is %q, without the remainder count in its slot", strip(m.lines[leader]))
		}

		m = clickCell(t, m, 6, screenRow(t, m, leader))
		if !blockExpanded(t, m, header) {
			t.Fatal("a click on the leader row did not expand the block")
		}
		m = clickCell(t, m, 6, screenRow(t, m, leader))
		if blockExpanded(t, m, header) {
			t.Fatal("a second click on the leader row did not collapse the block again")
		}
	})

	// A collapsed block paints no body line at all, so the case is asked of the EXPANDED one: the
	// output is where the pointer already is when a reader has finished with it, and the whole
	// block is the click surface (render.go, renderToolBlock).
	t.Run("a body line closes the block", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolBlock(t, output)
		header := markedLine(t, m, targetHeader)
		m = clickCell(t, m, 2, screenRow(t, m, header))
		if !blockExpanded(t, m, header) {
			t.Fatal("setup: the click on the header did not expand the block")
		}
		body := header + 2 // header, branch line, then the body's first line
		if got := m.lineTargets[body]; got.kind != targetHeader || got.entry != m.lineTargets[header].entry {
			t.Fatalf("setup: line %d is marked %+v, not a body row of the block under test", body, got)
		}
		if !strings.Contains(strip(m.lines[body]), "ok   a") {
			t.Fatalf("setup: line %d is %q, not the body's first line", body, strip(m.lines[body]))
		}

		m = clickCell(t, m, 6, screenRow(t, m, body))
		if blockExpanded(t, m, header) {
			t.Fatal("a click on a body line did not collapse the block")
		}
		if painted := strings.Join(m.lines, "\n"); !strings.Contains(painted, "more line") {
			t.Fatalf("the re-collapsed paint kept no remainder marker:\n%s", painted)
		}
	})

	// The see-less footer is the block's last row and exists for nothing but this click
	// (seeLessFooter, render.go): it is where the pointer of a reader who has just read to the end
	// of the output already is.
	t.Run("the see-less footer closes the block", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolBlock(t, output)
		header := markedLine(t, m, targetHeader)
		m = clickCell(t, m, 2, screenRow(t, m, header))
		if !blockExpanded(t, m, header) {
			t.Fatal("setup: the click on the header did not expand the block")
		}
		rows := memberRows(t, m, m.lineTargets[header].entry)
		footer := rows[len(rows)-1]
		if !strings.Contains(strip(m.lines[footer]), promptSeeLess) {
			t.Fatalf("setup: the block's last marked row is %q, not the see-less footer", strip(m.lines[footer]))
		}

		m = clickCell(t, m, 74, screenRow(t, m, footer))
		if blockExpanded(t, m, header) {
			t.Fatal("a click on the see-less footer did not collapse the block")
		}
		if painted := strings.Join(m.lines, "\n"); strings.Contains(painted, promptSeeLess) {
			t.Fatalf("the collapsed block kept a see-less footer:\n%s", painted)
		}
	})

	// A collapsed block's TARGET row is the same surface from the other side: the row a reader is
	// looking at when they want the rest is the clipped path itself, not the label above it. The
	// row does not MOVE when the click lands, either — a leader row is the same one row open and
	// closed (leaderRow, render.go) — so the pointer is still over the surface that toggles it
	// back. What the row says changes: the open block hides nothing, so its slot gives up the
	// "+N more lines" it was counting (collapsedRemainder) and the target takes the cells back.
	t.Run("a clipped target row toggles the block", func(t *testing.T) {
		t.Parallel()
		m := modelWithClippedToolBlock(t)
		rows := markedRows(t, m, targetHeader)
		if len(rows) != 2 {
			t.Fatalf("the collapsed block marks %d rows, want its header and its one target row:\n%s",
				len(rows), strings.Join(m.lines, "\n"))
		}
		target := rows[1] // the branch row itself, the one carrying the cut
		if !strings.Contains(strip(m.lines[target]), clipTail) {
			t.Fatalf("setup: line %d is %q, not a clipped target row", target, strip(m.lines[target]))
		}
		before := strip(m.lines[target])
		if !strings.Contains(before, "more line") {
			t.Fatalf("setup: the collapsed row is %q, without the count of the body behind it", before)
		}

		m = clickCell(t, m, 6, screenRow(t, m, target))
		if !blockExpanded(t, m, rows[0]) {
			t.Fatal("a click on a clipped target row did not expand the block")
		}
		if painted := strings.Join(m.lines, "\n"); !strings.Contains(painted, "PASS") {
			t.Fatalf("the expanded paint revealed no body:\n%s", painted)
		}
		after := strip(m.lines[target])
		if !strings.HasSuffix(after, glyphExpanded) || strings.Contains(after, "more line") {
			t.Errorf("the row under the pointer is %q; want the same leader row wearing %q and counting nothing",
				after, glyphExpanded)
		}
		if got := m.lineTargets[target]; got.kind != targetHeader || got.entry != m.lineTargets[rows[0]].entry {
			t.Errorf("line %d is marked %+v once the block is open, not the block's own row any more", target, got)
		}

		m = clickCell(t, m, 6, screenRow(t, m, target))
		if blockExpanded(t, m, rows[0]) {
			t.Fatal("a second click on the clipped target row did not collapse the block")
		}
	})
}

// modelWithClippedToolBlock builds a ready idle model whose one tool block carries a command far too
// long for the width, so its branch row spends every cell it has and still cuts the target — the row
// a click has to reach being that cut one rather than the header above it.
//
// The output is a BODY of several lines, because a cut target is no longer a reason to toggle
// anything on its own: a leader row is identical open and closed, so a block with nothing beneath it
// wears no indicator and marks no rows at all (TestClippedTargetAloneIsNoToggleTarget is the paint's
// own side of that rule). The body is what makes this block a target; the cut is what puts the
// target row where this test needs it.
func modelWithClippedToolBlock(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	command := "cd . && " + strings.Repeat("echo one-more-fragment && ", 12) + "true"
	m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "c1", Tool: "terminal", Arguments: []byte(`{"command":"` + command + `"}`)}})
	m.transcript.apply(domain.ToolResultEvent{Result: domain.ToolResult{
		CallID: "c1", Content: "ok   a\nok   b\nok   c\nPASS"}})
	m.refreshViewport()
	return m
}

// markedRows returns every rendered line the painter marked with kind, in paint order — markedLine's
// plural, for the cases that aim at a row other than the first of a block's surface.
func markedRows(t *testing.T, m Model, kind targetKind) []int {
	t.Helper()
	var rows []int
	for i, target := range m.lineTargets {
		if target.kind == kind {
			rows = append(rows, i)
		}
	}
	if len(rows) == 0 {
		t.Fatalf("no rendered line is marked %v", kind)
	}
	return rows
}

// TestTranscriptDragFromHeaderStillSelects is the arbitration: MOTION decides. A drag that starts
// on a header line is a drag-select like any other — it copies the text it ran over and the block
// it started on keeps its state — because a toggle is a click that never moved.
func TestTranscriptDragFromHeaderStillSelects(t *testing.T) {
	t.Parallel()
	m := modelWithToolBlock(t, "ok   a\nok   b\nok   c\nPASS")
	header := markedLine(t, m, targetHeader)
	row := screenRow(t, m, header)

	m = step(t, m, leftClick(0, row))
	m = step(t, m, leftDrag(m.viewport.Width(), row))
	m, cmd := stepCmd(t, m, leftRelease(m.viewport.Width(), row))
	if cmd == nil {
		t.Fatal("a drag across the header returned no copy Cmd")
	}
	if !strings.Contains(m.flash, "copied") {
		t.Fatalf("flash = %q, want a copy confirmation", m.flash)
	}
	if blockExpanded(t, m, header) {
		t.Fatal("a drag that started on the header toggled the block; motion must win")
	}
}

// TestButtonlessMotionIsTheRelease covers the decoder quirk (mouse.go, handleMouseMotion): a
// terminal that encodes the release with the motion bit set delivers a BUTTON-LESS motion where a
// release belongs, so while the press latch is armed that motion IS the release — a motionless one
// toggles, a moved one copies — and with nothing armed it stays the no-op it reads as.
func TestButtonlessMotionIsTheRelease(t *testing.T) {
	t.Parallel()
	const output = "ok   a\nok   b\nok   c\nPASS"

	t.Run("a motionless press ended by it toggles the block", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolBlock(t, output)
		header := markedLine(t, m, targetHeader)
		row := screenRow(t, m, header)
		if blockExpanded(t, m, header) {
			t.Fatal("setup: the block is expanded before any click; collapsed is the default")
		}

		m = step(t, m, leftClick(2, row))
		m, cmd := stepCmd(t, m, noneMotion(2, row))
		if cmd != nil {
			t.Fatal("a toggle copies nothing, so the converted release should return no Cmd")
		}
		if !blockExpanded(t, m, header) {
			t.Fatal("a press ended by a button-less motion did not toggle the block")
		}
		if m.transcriptSel.active {
			t.Fatal("the converted release left the transcript selection armed")
		}
		if m.mousePressed {
			t.Fatal("the converted release left the press latch armed")
		}
	})

	t.Run("with nothing armed it is a no-op", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolBlock(t, output)
		header := markedLine(t, m, targetHeader)
		row := screenRow(t, m, header)

		m, cmd := stepCmd(t, m, noneMotion(2, row))
		if cmd != nil {
			t.Fatal("a button-less motion with no press in flight should return no Cmd")
		}
		if blockExpanded(t, m, header) {
			t.Fatal("a button-less motion with no press in flight toggled the block")
		}
		if m.transcriptSel.active || m.sel.active || m.settings.sel.active {
			t.Fatal("a button-less motion with no press in flight armed a selection")
		}
		if m.flash != "" {
			t.Fatalf("flash = %q, want empty after a no-op motion", m.flash)
		}
		if m.mousePressed {
			t.Fatal("a button-less motion armed the press latch")
		}
	})

	t.Run("a drag ended by it copies instead of toggling", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolBlock(t, output)
		header := markedLine(t, m, targetHeader)
		row := screenRow(t, m, header)
		w := m.viewport.Width()

		m = step(t, m, leftClick(0, row))
		m = step(t, m, leftDrag(w, row)) // anchor != head: this is a drag, not a click
		m, cmd := stepCmd(t, m, noneMotion(w, row))
		if cmd == nil {
			t.Fatal("a drag ended by a button-less motion returned no copy Cmd")
		}
		if !strings.Contains(m.flash, "copied") {
			t.Fatalf("flash = %q, want a copy confirmation", m.flash)
		}
		if blockExpanded(t, m, header) {
			t.Fatal("a drag ended by a button-less motion toggled the block; motion must win")
		}
		if m.mousePressed {
			t.Fatal("the converted release left the press latch armed")
		}
	})

	t.Run("after the copy a later motion is a no-op", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolBlock(t, output)
		header := markedLine(t, m, targetHeader)
		row := screenRow(t, m, header)
		w := m.viewport.Width()

		m = step(t, m, leftClick(0, row))
		m = step(t, m, leftDrag(w, row))
		m = step(t, m, leftRelease(w, row))
		if !m.transcriptSel.active {
			t.Fatal("setup: the copied span's highlight should outlive the release that took it")
		}
		m.flash = "" // the copy's own confirmation, cleared so a second one would show

		m, cmd := stepCmd(t, m, noneMotion(w, row))
		if cmd != nil {
			t.Fatal("a button-less motion after the release copied again; .active is not the latch")
		}
		if m.flash != "" {
			t.Fatalf("flash = %q, want empty: the motion after the release copies nothing", m.flash)
		}
		if blockExpanded(t, m, header) {
			t.Fatal("a button-less motion after the release toggled the block")
		}
	})
}

// TestTranscriptToggleKeepsTheClickedHeaderRow is the anchoring invariant: the line under the
// cursor never moves. The body grows and shrinks BELOW the header, so the header must be painted on
// the same screen row after the toggle as before it — in both directions, whether the view was
// following the tail or parked where the human scrolled it.
func TestTranscriptToggleKeepsTheClickedHeaderRow(t *testing.T) {
	t.Parallel()
	const output = "ok   a\nok   b\nok   c\nPASS"
	cases := []struct {
		name  string
		build func(t *testing.T) Model
	}{
		{"following the tail", func(t *testing.T) Model {
			// Deep enough that the tail is a real scroll position: this is the case the anchoring
			// exists for, since refreshViewport's attached path ends at GotoBottom and would slide
			// the header up by every line the expansion added.
			m := newTestModel(t)
			m.transcript.reset()
			m.transcript.addUser("run the tests", nil)
			for i := range 20 {
				m.transcript.commitAssistant(fmt.Sprintf("earlier line %02d", i), runRef{})
			}
			m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{
				ID: "c1", Tool: "terminal", Arguments: []byte(`{"command":"go test ./..."}`)}})
			m.transcript.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "c1", Content: output}})
			for i := range 5 { // the block stays on screen at the tail, with room below it
				m.transcript.commitAssistant(fmt.Sprintf("later line %02d", i), runRef{})
			}
			m.refreshViewport()
			if m.detached || m.viewport.YOffset() == 0 {
				t.Fatalf("setup: want the view following the tail at a real offset, got detached=%v offset=%d",
					m.detached, m.viewport.YOffset())
			}
			return m
		}},
		{"scrolled up, detached", func(t *testing.T) Model {
			m := newTestModel(t)
			m.transcript.reset()
			m.transcript.addUser("run the tests", nil)
			for i := range 20 { // scrollback above the block, so it can be scrolled up TO
				m.transcript.commitAssistant(fmt.Sprintf("earlier line %02d", i), runRef{})
			}
			m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{
				ID: "c1", Tool: "terminal", Arguments: []byte(`{"command":"go test ./..."}`)}})
			m.transcript.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "c1", Content: output}})
			for i := range 40 { // depth below it, so the parked offset has somewhere to hold
				m.transcript.commitAssistant(fmt.Sprintf("later line %02d", i), runRef{})
			}
			m.refreshViewport()
			m.completePaint() // the offset set below is a row of the full paint
			m.detached = true
			m.viewport.SetYOffset(markedLine(t, m, targetHeader) - 5) // park the header five rows down
			if m.viewport.AtBottom() {
				t.Fatal("setup: the parked view is still at the tail; the detached case tests nothing")
			}
			return m
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := c.build(t)
			header := markedLine(t, m, targetHeader)
			row := screenRow(t, m, header)

			m = clickCell(t, m, 2, row)
			if !blockExpanded(t, m, header) {
				t.Fatal("the click did not expand the block")
			}
			if got := screenRow(t, m, markedLine(t, m, targetHeader)); got != row {
				t.Errorf("expanding moved the clicked header from screen row %d to %d", row, got)
			}

			m = clickCell(t, m, 2, row)
			if blockExpanded(t, m, header) {
				t.Fatal("the second click did not collapse the block")
			}
			if got := screenRow(t, m, markedLine(t, m, targetHeader)); got != row {
				t.Errorf("collapsing moved the clicked header from screen row %d to %d", row, got)
			}
		})
	}
}

// TestTranscriptBodyClickKeepsTheAnchorRow is that same invariant asked of the rows the whole-block
// surface added: a reader who closes a block from the bottom of its output must not have the view
// yanked out from under them. The clicked line goes back on the screen row the pointer is resting on
// (parkAt), and because a block shrinks BELOW its header, everything above the
// pointer holds still with it — so the header is on the row it was on before the click.
func TestTranscriptBodyClickKeepsTheAnchorRow(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.transcript.reset()
	m.transcript.addUser("run the tests", nil)
	for i := range 20 { // scrollback above the block, so the view is parked at a real offset
		m.transcript.commitAssistant(fmt.Sprintf("earlier line %02d", i), runRef{})
	}
	m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "c1", Tool: "terminal", Arguments: []byte(`{"command":"go test ./..."}`)}})
	m.transcript.apply(domain.ToolResultEvent{Result: domain.ToolResult{
		CallID: "c1", Content: "ok   a\nok   b\nok   c\nPASS"}})
	for i := range 40 { // depth below it, so a collapse cannot run the parked offset off the end
		m.transcript.commitAssistant(fmt.Sprintf("later line %02d", i), runRef{})
	}
	m.refreshViewport()
	m.completePaint() // the offset set below is a row of the full paint
	m.detached = true
	m.viewport.SetYOffset(markedLine(t, m, targetHeader) - 5) // park the header five rows down

	header := markedLine(t, m, targetHeader)
	headerRow := screenRow(t, m, header)
	m = clickCell(t, m, 2, headerRow)
	if !blockExpanded(t, m, header) {
		t.Fatal("setup: the click on the header did not expand the block")
	}
	body := header + 5 // header, branch line, then the body's four rows: PASS is the last
	if got := strip(m.lines[body]); !strings.Contains(got, "PASS") {
		t.Fatalf("setup: line %d is %q, not the body's last row", body, got)
	}

	m = clickCell(t, m, 6, screenRow(t, m, body))
	if blockExpanded(t, m, header) {
		t.Fatal("a click on the body's last row did not collapse the block")
	}
	if got := screenRow(t, m, markedLine(t, m, targetHeader)); got != headerRow {
		t.Errorf("collapsing from a body row moved the header from screen row %d to %d", headerRow, got)
	}
}

// TestTranscriptDragAcrossBodyRowsStillSelects is the arbitration read over the surface the
// whole-block rule widened: the body toggles now, and MOTION still decides. A drag down an expanded
// block's output copies the rows it ran over and leaves the block open, exactly as a drag across the
// header always has (TestTranscriptDragFromHeaderStillSelects) — a toggle is a click that never
// moved, whichever row it started on.
func TestTranscriptDragAcrossBodyRowsStillSelects(t *testing.T) {
	t.Parallel()
	m := modelWithToolBlock(t, "ok   a\nok   b\nok   c\nPASS")
	header := markedLine(t, m, targetHeader)
	m = clickCell(t, m, 2, screenRow(t, m, header))
	if !blockExpanded(t, m, header) {
		t.Fatal("setup: the click on the header did not expand the block")
	}
	first, last := screenRow(t, m, header+2), screenRow(t, m, header+5) // the body's four rows

	m = step(t, m, leftClick(0, first))
	m = step(t, m, leftDrag(m.viewport.Width(), last))
	m, cmd := stepCmd(t, m, leftRelease(m.viewport.Width(), last))
	if cmd == nil {
		t.Fatal("a drag down the body returned no copy Cmd")
	}
	if !strings.Contains(m.flash, "copied") {
		t.Fatalf("flash = %q, want a copy confirmation", m.flash)
	}
	if !blockExpanded(t, m, header) {
		t.Fatal("a drag across the body toggled the block; motion must win")
	}
}

// streamOneScreen folds enough streamed tokens for the tail to outgrow the viewport, which is what
// drives refreshViewport's attached path into GotoBottom and slides the content under a motionless
// pointer. It returns the model the stream left behind.
func streamOneScreen(t *testing.T, m Model) Model {
	t.Helper()
	for range m.viewport.Height() + 4 {
		m = step(t, m, eventMsg{Event: domain.TokenEvent{Text: "a streamed line of reply\n"}})
	}
	return m
}

// expandedFlags snapshots every entry's expanded state, so a test can assert that exactly one block
// flipped and every other one was left alone.
func expandedFlags(m Model) []bool {
	flags := make([]bool, len(m.transcript.entries))
	for i, e := range m.transcript.entries {
		flags[i] = e.expanded
	}
	return flags
}

// modelWithTwoToolBlocks builds a ready idle model holding one user prompt and two finished tool
// blocks, so a test can name a block the click did NOT land on. The start-up box is dropped for the
// same reason modelWithToolBlock drops it: the blocks then sit high enough to be aimed at.
//
// An approval note stands between the two calls, and it is what keeps them TWO blocks: consecutive
// groupable calls fold under one umbrella however much body they carry (groupable, render.go), so
// two of them would be one block with no branch row of its own to click. Anything that is not a
// tool call ends a run, so the note both separates them and is the least eventful thing that can
// (TestRenderGroupBreakers).
func modelWithTwoToolBlocks(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser("run the tests", nil)
	for i, output := range []string{"ok   a\nok   b\nok   c\nPASS", "ok   d\nok   e\nok   f\nPASS"} {
		if i > 0 {
			m.transcript.apply(domain.ApprovalEvent{Phase: domain.ApprovalDecided,
				Request: domain.ApprovalRequest{Tool: "terminal"}, Decision: domain.ApprovalAllow})
		}
		id := fmt.Sprintf("c%d", i+1)
		m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{
			ID: id, Tool: "terminal", Arguments: []byte(`{"command":"go test ./..."}`)}})
		m.transcript.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: id, Content: output}})
	}
	m.refreshViewport()
	return m
}

// TestTranscriptClickTogglesWhileStreaming is the streaming miss's regression test. refreshViewport
// ends every streamed event at GotoBottom, so in the time a human takes to let the button up the
// content has scrolled out from under a motionless pointer and the release point names a different
// line — almost always no target at all, which is why the toggle silently missed. Resolving from
// the press anchor (content coordinates, which do not move when the view does) is what makes the
// click land: same press, same intent, same answer at any stream rate.
func TestTranscriptClickTogglesWhileStreaming(t *testing.T) {
	t.Parallel()
	m := modelWithToolBlock(t, "ok   a\nok   b\nok   c\nPASS")
	header := markedLine(t, m, targetHeader)
	entry := m.lineTargets[header].entry
	row := screenRow(t, m, header)
	if m.transcript.entries[entry].expanded {
		t.Fatal("setup: the block is expanded before any click; collapsed is the default")
	}

	m = step(t, m, leftClick(2, row))
	m = streamOneScreen(t, m)
	if !m.transcriptSel.active {
		t.Fatal("setup: the press anchor did not survive the stream, so this case tests nothing")
	}
	if line, _, ok := m.pointTranscriptRow(2, row); ok && line == header {
		t.Fatalf("setup: screen row %d still names the pressed header line %d — the stream never scrolled",
			row, header)
	}

	m = step(t, m, leftRelease(2, row)) // the same screen cell, different content beneath it
	if !m.transcript.entries[entry].expanded {
		t.Fatal("a click whose release outlived a scroll did not toggle the pressed block")
	}
}

// TestTranscriptStreamingClickTogglesOnlyThePressedBlock is that rule's other half: the release
// point names some OTHER block's rows once the stream has scrolled, and none of them may flip. The
// press decides, alone.
func TestTranscriptStreamingClickTogglesOnlyThePressedBlock(t *testing.T) {
	t.Parallel()
	m := modelWithTwoToolBlocks(t)
	header := markedLine(t, m, targetHeader)
	pressed := m.lineTargets[header].entry
	row := screenRow(t, m, header)
	before := expandedFlags(m)

	m = step(t, m, leftClick(2, row))
	m = streamOneScreen(t, m)
	if line, _, ok := m.pointTranscriptRow(2, row); ok && line == header {
		t.Fatalf("setup: screen row %d still names the pressed header line %d — the stream never scrolled",
			row, header)
	}

	m = step(t, m, leftRelease(2, row))
	for i, was := range before {
		want := was
		if i == pressed {
			want = !was // the pressed block, and only it, changes state
		}
		if got := m.transcript.entries[i].expanded; got != want {
			t.Errorf("entry %d expanded = %v, want %v (only the pressed entry %d may flip)",
				i, got, want, pressed)
		}
	}
}

// modelWithToolGroup builds a ready idle model holding one user prompt and three consecutive
// Terminal calls,
// each with output — one grouped block whose members every one has a body and so a state of its
// own. The start-up box is dropped so the block sits high enough to be aimed at.
func modelWithToolGroup(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser("check the build", nil)
	for i, c := range [][2]string{
		{"go build ./...", "ok\nbuilt"},
		{"go vet ./...", "clean\nno findings\ndone"},
		{"go test ./...", "ok\nPASS"},
	} {
		id := fmt.Sprintf("c%d", i+1)
		m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: id, Tool: "terminal",
			Arguments: []byte(`{"command":"` + c[0] + `"}`)}})
		m.transcript.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: id, Content: c[1]}})
	}
	m.refreshViewport()
	return m
}

// memberRows returns the content lines the group's member'th call is painted on, read off the marks
// the painter made — the same accounting the mouse resolves against, so a test aims where a human's
// pointer would land rather than at a hand-counted offset.
func memberRows(t *testing.T, m Model, member int) []int {
	t.Helper()
	var rows []int
	for i, target := range m.lineTargets {
		if target.kind == targetHeader && target.entry == member {
			rows = append(rows, i)
		}
	}
	if len(rows) == 0 {
		t.Fatalf("no rendered row is marked for member %d:\n%s", member, strings.Join(m.lines, "\n"))
	}
	return rows
}

// typeRow is the line the umbrella's type row is painted on, read off the marks the painter made.
// A member is reached in TWO clicks — the type row first, then the row itself — so a test that aims
// at a member has to open the row above it exactly as a human does.
func typeRow(t *testing.T, m Model) int {
	t.Helper()
	for i, target := range m.lineTargets {
		if target.kind == targetType {
			return i
		}
	}
	t.Fatalf("no rendered row is the umbrella's type row:\n%s", strings.Join(m.lines, "\n"))
	return -1
}

// TestGroupMemberClickTogglesOnlyThatMember is per-member expansion, whole: a run's members each
// own a state, so a click opens the one under the pointer and leaves its siblings exactly as they
// were. Every row of the open member closes it again, the see-less row it grew included, because
// the whole member is its own click surface. Reaching a member takes the two clicks any umbrella
// member takes: the type row, then the member.
func TestGroupMemberClickTogglesOnlyThatMember(t *testing.T) {
	t.Parallel()
	// entries[0] is the prompt, so the run's three calls are entries 1..3 and the sketch's "middle
	// one expanded" (docs/layout/tool-layout.md) is entry 2.
	const groupHead, middle = 1, 2

	open := func(t *testing.T, m Model) Model {
		t.Helper()
		m = clickCell(t, m, 4, screenRow(t, m, typeRow(t, m)))
		if !m.transcript.entries[groupHead].typeExpanded {
			t.Fatal("a click on the type row did not open the run's members")
		}
		row := memberRows(t, m, middle)[0]
		m = clickCell(t, m, 4, screenRow(t, m, row))
		if !m.transcript.entries[middle].expanded {
			t.Fatal("a click on the middle member's row did not open it")
		}
		for _, sibling := range []int{groupHead, groupHead + 2} {
			if m.transcript.entries[sibling].expanded {
				t.Fatalf("opening entry %d opened entry %d as well", middle, sibling)
			}
		}
		return m
	}

	t.Run("a click opens the member it landed on, alone", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolGroup(t)
		before := strings.Join(m.lines, "\n")
		m = open(t, m)
		if body := strings.Join(m.lines, "\n"); !strings.Contains(body, "no findings") {
			t.Fatalf("the open member's body never reached the viewport:\n%s", body)
		}
		if strings.Contains(strings.Join(m.lines, "\n"), "built") {
			t.Fatalf("a sibling's body came with it:\n%s", strings.Join(m.lines, "\n"))
		}
		if len(m.lines) <= len(strings.Split(before, "\n")) {
			t.Fatal("the group did not grow; the member painted no extra row")
		}
	})

	// Every row of the open member — its first row, its body, and the see-less row closing it —
	// is the same click surface, so the human closes it wherever the pointer happens to be.
	t.Run("any row of the open member closes it", func(t *testing.T) {
		t.Parallel()
		rows := memberRows(t, open(t, modelWithToolGroup(t)), middle)
		if len(rows) < 3 {
			t.Fatalf("the open member paints %d rows; the case needs a first row, a body and a see-less row", len(rows))
		}
		last := rows[len(rows)-1]
		for _, row := range []int{rows[0], rows[len(rows)/2], last} {
			m := open(t, modelWithToolGroup(t)) // a fresh open member per row: each closes from the same state
			if row == last && !strings.Contains(strip(m.lines[row]), promptSeeLess) {
				t.Fatalf("setup: the member's last row is %q, not the see-less row", strip(m.lines[row]))
			}
			m = clickCell(t, m, 4, screenRow(t, m, row))
			if m.transcript.entries[middle].expanded {
				t.Errorf("a click on the open member's row %d did not close it", row)
			}
		}
	})

	t.Run("the header folds the umbrella and leaves the member's state alone", func(t *testing.T) {
		t.Parallel()
		m := modelWithToolGroup(t)
		before := expandedFlags(m)
		m = open(t, m)
		for i, was := range expandedFlags(m) {
			want := before[i]
			if i == middle {
				want = !before[i]
			}
			if was != want {
				t.Errorf("entry %d expanded = %v, want %v (only the clicked member may flip)", i, was, want)
			}
		}
		// The umbrella's header is a click target of its own — the fold — so a click there hides
		// the open member beneath the header line without resetting it: a fold hides state.
		header := typeRow(t, m) - 1
		if m.lineTargets[header].kind != targetUmbrella {
			t.Fatalf("setup: line %d is marked %v, not the umbrella header this case needs",
				header, m.lineTargets[header].kind)
		}
		m = clickCell(t, m, 2, screenRow(t, m, header))
		if !m.transcript.blockFolded(groupHead) {
			t.Fatal("a click on the umbrella header did not fold it")
		}
		if !m.transcript.entries[middle].expanded || !m.transcript.entries[groupHead].typeExpanded {
			t.Error("the fold closed the member or its type row; a fold hides state, it does not reset it")
		}
		if body := strings.Join(m.lines, "\n"); strings.Contains(body, "no findings") {
			t.Errorf("the folded umbrella still paints the open member's body:\n%s", body)
		}
	})
}

// modelWithLiveToolBlock builds a RUNNING model whose transcript holds a sub-agent run still doing
// its work: the head call has no report yet and a child call is open inside its span, so the block
// is LIVE and its star alternates with the spinner phase — every tick rewrites the very header line
// a press rests on. A lone delegation is a group of one, and its group header is the live line that
// is also CLICKABLE: it folds and opens the group (targetUmbrella), where a plain call still in
// flight has no body to hide and so is no target at all.
func modelWithLiveToolBlock(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.input.SetValue("survey the tests")
	m = step(t, m, keyEnter()) // submit: the state the spinner chain ticks in
	if m.state != stateRunning {
		t.Fatalf("precondition: state = %v after a submit, want running", m.state)
	}
	m.transcript.reset() // drop the seeded start-up box and the send: the block sits high enough to aim at
	m.transcript.addUser("survey the tests", nil)
	m.transcript.apply(domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "s1", Tool: subAgentToolName, Arguments: []byte(`{"prompt":"survey the tests"}`)}})
	m.transcript.apply(domain.ToolCallEvent{ // inside the run, and still waiting for its result
		EventBase: domain.EventBase{Depth: 1},
		Call:      domain.ToolCall{ID: "c1", Tool: "terminal", Arguments: []byte(`{"command":"go test ./..."}`)}})
	m.refreshViewport()
	return m
}

// TestTranscriptClickTogglesALiveBlockAcrossTheBlink is the live-header regression test. A block
// still holding an open call paints ✦ or a bare cell from the spinner's phase, so the tick rewrites
// its header every half second — and the keep-if-unchanged rule used to zero the press anchor on
// exactly that line, which is the answer the release needs. Collapsed spans are now exempt
// (spanUnchanged), so the press outlives the blink and lands on a running tool like any other: the
// header it lands on here is a live delegation's group of one, so what the release does is fold it.
func TestTranscriptClickTogglesALiveBlockAcrossTheBlink(t *testing.T) {
	t.Parallel()
	m := modelWithLiveToolBlock(t)
	header := markedLine(t, m, targetUmbrella)
	entry := m.lineTargets[header].entry
	row := screenRow(t, m, header)
	if m.transcript.blockFolded(entry) {
		t.Fatal("setup: the live group is folded before any click; a live group stands open")
	}

	m = step(t, m, leftClick(2, row))
	painted := m.lines[header]
	m.spin.frame = m.spin.framesPerBlinkHalf(m.opts.UI.Spinner) - 1 // …so the next tick is the one that crosses the phase
	m = step(t, m, spinnerTickMsg{gen: m.spin.gen})                 // the star flips: the pressed line is rewritten
	if m.lines[header] == painted {
		t.Fatal("setup: the tick left the header line alone, so this case tests nothing")
	}
	if !m.transcriptSel.active {
		t.Fatal("the blinking star zeroed the press before the button came up")
	}

	m = step(t, m, leftRelease(2, row))
	if !m.transcript.blockFolded(entry) {
		t.Fatal("a click held across a star blink did not fold the live group")
	}
}

// hugePromptBody is a send whose body wraps well past promptCollapsedRows at any test width — the
// prompt that collapses, and therefore the one whose every row is a click target (render.go).
const hugePromptBody = "alpha\nbravo\ncharlie\ndelta\necho\nfoxtrot"

// modelWithHugePrompt builds a ready idle model holding one over-threshold prompt and a short reply
// beneath it. The seeded start-up box is dropped so the block sits high enough to be on screen at
// any parked offset.
func modelWithHugePrompt(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser(hugePromptBody, nil)
	m.transcript.commitAssistant("a short reply", runRef{})
	m.refreshViewport()
	return m
}

// promptBlockLine returns the rendered line at offset rows into the latest user block's rows past
// its ▄/▀ half rows (Model.withoutPads), checking it
// is inside the block as painted — a test aiming at a row of the block must fail loudly if the
// block stopped painting that many rather than silently clicking somewhere else.
func promptBlockLine(t *testing.T, m Model, offset int) int {
	t.Helper()
	if len(m.userBlocks) == 0 {
		t.Fatal("the transcript holds no user block to aim at")
	}
	b := m.withoutPads(m.userBlocks[len(m.userBlocks)-1])
	if offset < 0 || offset >= b.count {
		t.Fatalf("offset %d is outside the prompt block's %d painted rows", offset, b.count)
	}
	return b.start + offset
}

// TestTranscriptClickTogglesThePromptBlock is the prompt's own toggle rule (layout.md, "Collapsed
// and expanded blocks"): the WHOLE block is the click surface, so a motionless click on any of its
// rows — the first, the truncated row carrying the see-more marker — opens the prompt, and a second
// click on that same row closes it again.
func TestTranscriptClickTogglesThePromptBlock(t *testing.T) {
	t.Parallel()
	rows := map[string]int{
		"the block's first row": 0,
		"the marker row":        promptCollapsedRows - 1,
	}
	for name, offset := range rows {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := modelWithHugePrompt(t)
			line := promptBlockLine(t, m, offset)
			if blockExpanded(t, m, line) {
				t.Fatal("setup: the prompt is expanded before any click; collapsed is the default")
			}
			if body := strings.Join(m.lines, "\n"); !strings.Contains(body, "see more") {
				t.Fatalf("setup: the prompt did not collapse, so there is nothing to toggle:\n%s", strip(body))
			}

			m = clickCell(t, m, 2, screenRow(t, m, line))
			if !blockExpanded(t, m, line) {
				t.Fatal("a click on the prompt did not expand it")
			}
			if body := strip(strings.Join(m.lines, "\n")); !strings.Contains(body, "foxtrot") || !strings.Contains(body, "see less") {
				t.Fatalf("the expanded paint did not reach the viewport lines:\n%s", body)
			}

			m = clickCell(t, m, 2, screenRow(t, m, line))
			if blockExpanded(t, m, line) {
				t.Fatal("a second click on the prompt did not collapse it")
			}
			if body := strip(strings.Join(m.lines, "\n")); strings.Contains(body, "foxtrot") {
				t.Fatalf("the re-collapsed paint still shows the hidden rows:\n%s", body)
			}
		})
	}
}

// TestTranscriptDragFromAPromptRowStillSelects is the arbitration on the new surface: motion decides
// there exactly as it does on a tool header. A drag across a prompt row copies the text it ran over
// and leaves the block's state alone — a toggle is a click that never moved.
func TestTranscriptDragFromAPromptRowStillSelects(t *testing.T) {
	t.Parallel()
	m := modelWithHugePrompt(t)
	line := promptBlockLine(t, m, 0)
	row := screenRow(t, m, line)

	m = step(t, m, leftClick(0, row))
	m = step(t, m, leftDrag(m.viewport.Width(), row))
	m, cmd := stepCmd(t, m, leftRelease(m.viewport.Width(), row))
	if cmd == nil {
		t.Fatal("a drag across the prompt returned no copy Cmd")
	}
	if !strings.Contains(m.flash, "copied") {
		t.Fatalf("flash = %q, want a copy confirmation", m.flash)
	}
	if blockExpanded(t, m, line) {
		t.Fatal("a drag that started on the prompt toggled it; motion must win")
	}
}

// TestTranscriptSelectionWinsOverTheSkillAccent is the two overlays' composition order on the
// transcript — the prompt box's own rule (TestSelectionWinsOverTheAccent) read on the other
// surface. The block paints its skill accent as it renders; the drag-selection shades the composed
// frame afterwards, so a selected token reads as SELECTED rather than keeping its violet.
func TestTranscriptSelectionWinsOverTheSkillAccent(t *testing.T) {
	t.Parallel()
	const text = "/review this diff"
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser(text, []skillSpan{{start: 0, end: len("/review")}})
	m.refreshViewport()

	line := promptBlockLine(t, m, 0)
	row := screenRow(t, m, line)
	m = step(t, m, leftClick(0, row))
	m = step(t, m, leftDrag(m.th.measure.Width(defaultGlyphs.user+" "+text), row))

	frame := m.View().Content
	if run := shadedRun(t, frame); !strings.Contains(run, "/review") {
		t.Errorf("the selection does not cover the accented token: %q", run)
	}
	if strings.Contains(frame, m.th.skillAccent.Render("/review")) {
		t.Error("the accent survived under a selection covering the whole token")
	}
}

// TestTranscriptPromptToggleKeepsTheClickedRow is the anchoring invariant on the prompt: the body
// grows and shrinks BELOW the clicked row, so that row is painted on the same screen row after the
// toggle as before it — in both directions, with the view following a tail deep enough that the
// attached repaint would otherwise slide the block by every line the expansion added.
func TestTranscriptPromptToggleKeepsTheClickedRow(t *testing.T) {
	t.Parallel()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	for i := range 20 { // scrollback above the prompt, so the tail is a real scroll position
		m.transcript.commitAssistant(fmt.Sprintf("earlier line %02d", i), runRef{})
	}
	m.transcript.addUser(hugePromptBody, nil)
	for i := range 5 { // the block stays on screen at the tail, with room below it
		m.transcript.commitAssistant(fmt.Sprintf("later line %02d", i), runRef{})
	}
	m.refreshViewport()
	if m.detached || m.viewport.YOffset() == 0 {
		t.Fatalf("setup: want the view following the tail at a real offset, got detached=%v offset=%d",
			m.detached, m.viewport.YOffset())
	}

	line := promptBlockLine(t, m, promptCollapsedRows-1) // the marker row: the last row above the growth
	row := screenRow(t, m, line)

	m = clickCell(t, m, 2, row)
	if !blockExpanded(t, m, line) {
		t.Fatal("the click did not expand the prompt")
	}
	if got := screenRow(t, m, line); got != row {
		t.Errorf("expanding moved the clicked row from screen row %d to %d", row, got)
	}

	m = clickCell(t, m, 2, row)
	if blockExpanded(t, m, line) {
		t.Fatal("the second click did not collapse the prompt")
	}
	if got := screenRow(t, m, line); got != row {
		t.Errorf("collapsing moved the clicked row from screen row %d to %d", row, got)
	}
}

// TestTranscriptSelectionSurvivesWheelScroll checks the content-anchored selection is untouched by
// a mid-drag wheel scroll: the anchor names a content line, not a screen row, so scrolling moves
// what is on screen without moving (or clearing) the selection.
func TestTranscriptSelectionSurvivesWheelScroll(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.transcript.addUser("top prompt", nil)
	for i := 0; i < 40; i++ {
		m.transcript.commitAssistant("reply "+strings.Repeat("x", 5), runRef{})
	}
	m.refreshViewport()
	m.viewport.GotoBottom() // scroll down so there is room to wheel back up

	m = step(t, m, leftClick(0, 0)) // start a selection on the top visible row
	m = step(t, m, leftDrag(3, 0))
	if !m.transcriptSel.active {
		t.Fatal("precondition: no transcript selection armed")
	}
	anchor := m.transcriptSel.anchor

	before := m.viewport.YOffset()
	m = step(t, m, tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.viewport.YOffset() == before {
		t.Fatal("precondition: wheel-up did not scroll the viewport")
	}
	if !m.transcriptSel.active {
		t.Fatal("a wheel-scroll cleared the transcript selection")
	}
	if m.transcriptSel.anchor != anchor {
		t.Fatalf("wheel-scroll moved the content-anchored anchor: %+v → %+v", anchor, m.transcriptSel.anchor)
	}
}

// ----------------------------------------------------------------------------
// The pointer, the highlight and the clipboard agree — in PAINTED columns (mouse.go, width.go)
// ----------------------------------------------------------------------------
//
// A mouse report names a painted cell. Everything the selection does with that number — cutting
// the copied text, shading the highlight — has to speak the same measure, which is the width
// authority's whole job (width.go). These two tests assert that at the painted layer, on the one
// grapheme the two measures disagree about, under both of them.

// vs16TranscriptRow builds a model whose transcript carries a ⚠️ row, moves its width authority to
// method (the state the real program is in once the terminal has answered mode 2027, or has not),
// and returns it with the painted row that carries the grapheme and the painted column target
// starts at on it. Locating the column by PAINT rather than by counting runes is the point: it is
// the coordinate the terminal would report for a click on that word.
func vs16TranscriptRow(t *testing.T, method ansi.Method, target string) (m Model, row, col int) {
	t.Helper()
	m = paintedAs(t, modelWithTranscript(t, "danger "+vs16Warning+" "+target), method)
	for y, painted := range transcriptPaintRows(t, m, method) {
		if !strings.Contains(painted, vs16Warning) {
			continue
		}
		col = paintedColumn(painted, target, method)
		if col < 0 {
			t.Fatalf("painted row %d carries the ⚠️ but not %q: %q", y, target, painted)
		}
		return m, y, col
	}
	t.Fatal("no painted transcript row carries the ⚠️ — the fixture no longer exercises the drift")
	return m, 0, 0
}

// TestTranscriptClickSelectsThePaintedGlyph is symptom 2's regression: a click at painted column n
// selects the glyph the terminal painted at column n, on a row carrying the disputed grapheme.
//
// Before the authority the cut ran in GraphemeWidth whatever the painter was doing, so on a
// WcWidth painter — every terminal that does not answer mode 2027 — the ⚠️ ate a column the
// terminal never drew, and every column past it named the glyph one cell to its left.
func TestTranscriptClickSelectsThePaintedGlyph(t *testing.T) {
	t.Parallel()
	const target = "zebra" // one occurrence on the row, so the painted column is unambiguous
	for _, tc := range paintMethods {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, row, col := vs16TranscriptRow(t, tc.method, target)

			m = step(t, m, leftClick(col, row))
			m = step(t, m, leftDrag(col+paintedWidth(target, tc.method), row))

			got := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
			if got != target {
				t.Fatalf("a drag from painted column %d copied %q, want the %q painted there", col, got, target)
			}
		})
	}
}

// TestTranscriptHighlightExtentMatchesTheCopy is the third party to the agreement: what the human
// SEES selected is exactly what the clipboard took. Both are measured against the span the drag
// described in painted columns, so a highlight that shaded a cell more or less than the copy — the
// old failure mode, where highlight and clipboard agreed with each other and disagreed with the
// pointer — fails here.
func TestTranscriptHighlightExtentMatchesTheCopy(t *testing.T) {
	t.Parallel()
	const target = "zebra"
	for _, tc := range paintMethods {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, row, col := vs16TranscriptRow(t, tc.method, target)
			end := col + paintedWidth(target, tc.method) // drag the whole row up to the target's end

			m = step(t, m, leftClick(0, row))
			m = step(t, m, leftDrag(end, row))

			text := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
			if got := m.th.measure.Width(text); got != end {
				t.Errorf("the copied text paints %d columns, want the %d the drag covered: %q", got, end, text)
			}
			if got := m.th.measure.Width(shadedRun(t, m.View().Content)); got != end {
				t.Errorf("the highlight paints %d columns, want the %d the drag covered", got, end)
			}
		})
	}
}

// shadedRun returns the glyphs the selection style covers in a rendered frame: the run between the
// SGR sequence that carries selectionBg and the reset that closes it. shadeCells strips the span it
// re-renders, so the run holds no escapes of its own and its width is the highlight's painted extent.
func shadedRun(t *testing.T, frame string) string {
	t.Helper()
	i := strings.Index(frame, selectionBg)
	if i < 0 {
		t.Fatal("the frame carries no selection highlight")
	}
	open := strings.IndexByte(frame[i:], 'm') // the terminator of the SGR that opens the run
	if open < 0 {
		t.Fatalf("unterminated SGR sequence at the highlight: %q", frame[i:min(i+32, len(frame))])
	}
	run := frame[i+open+1:]
	if end := strings.IndexByte(run, '\x1b'); end >= 0 {
		run = run[:end]
	}
	return run
}

// ----------------------------------------------------------------------------
// Keep-if-unchanged: a transcript selection survives the stream (mouse.go, refreshViewport)
// ----------------------------------------------------------------------------

// screenRow maps a rendered content line onto the viewport row it is drawn on, so a test can aim
// the mouse at a line it located by CONTENT rather than by guessing at the scroll position.
func screenRow(t *testing.T, m Model, line int) int {
	t.Helper()
	row := line - m.viewport.YOffset()
	if row < 0 || row >= m.viewport.Height() {
		t.Fatalf("content line %d is off screen (offset %d, height %d)", line, m.viewport.YOffset(), m.viewport.Height())
	}
	return row
}

// promptRow is the viewport row the latest user prompt's first line past its ▄ half row is drawn
// on. A short
// transcript is no longer scrolled so its prompt tops the screen (the submit-time pad is gone),
// so a test aiming at the prompt block asks the paint where the block actually landed.
func promptRow(t *testing.T, m Model) int {
	t.Helper()
	if len(m.userBlocks) == 0 {
		t.Fatal("the transcript holds no user block to aim at")
	}
	return screenRow(t, m, m.withoutPads(m.userBlocks[len(m.userBlocks)-1]).start)
}

// armTranscriptSelection drags across the whole of one viewport row and returns the model with
// that selection live. The row is the caller's to name — the pad that used to put the latest
// prompt on row 0 is gone, so which content a row holds is a fact about the paint, not a constant.
func armTranscriptSelection(t *testing.T, m Model, row int) Model {
	t.Helper()
	m = step(t, m, leftClick(0, row))
	m = step(t, m, leftDrag(m.viewport.Width(), row))
	if !m.transcriptSel.active {
		t.Fatal("precondition: no transcript selection armed")
	}
	return m
}

// armPromptSelection arms that selection across the latest user prompt's own row.
func armPromptSelection(t *testing.T, m Model) Model {
	t.Helper()
	return armTranscriptSelection(t, m, promptRow(t, m))
}

// TestTranscriptSelectionSurvivesStreamAppend is the keep-if-unchanged rule's headline case: a
// selection over settled text lives through the repaint every streamed token causes, stays
// highlighted while the reply grows beneath it, and copies exactly the text still on screen. It
// replaces TestTranscriptSelectionClearsOnStreamToken, which pinned the old clear-on-every-repaint
// behaviour a drag could not survive.
func TestTranscriptSelectionSurvivesStreamAppend(t *testing.T) {
	t.Parallel()
	m := modelWithTranscript(t, "hello world")
	m = armTranscriptSelection(t, m, promptRow(t, m))

	m = step(t, m, eventMsg{Event: domain.TokenEvent{Text: "a streamed reply"}})
	if !m.transcriptSel.active {
		t.Fatal("a stream token dropped a selection over settled lines")
	}
	if !strings.Contains(m.View().Content, selectionBg) {
		t.Fatal("the kept selection is no longer highlighted in the View")
	}

	m, cmd := stepCmd(t, m, leftRelease(m.viewport.Width(), 0))
	if cmd == nil {
		t.Fatal("release of the kept selection should return a copy Cmd, got nil")
	}
	got := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
	if want := defaultGlyphs.user + " hello world"; got != want {
		t.Fatalf("copied %q, want %q — a kept selection must copy what is on screen", got, want)
	}
}

// TestTranscriptSelectionDropsWhenSpanChanges is the rule's other half: a selection over the
// still-moving streaming tail drops the moment the next token rewrites those lines — no highlight
// left behind, and the release copies nothing.
func TestTranscriptSelectionDropsWhenSpanChanges(t *testing.T) {
	t.Parallel()
	m := modelWithTranscript(t, "hello world")
	m = step(t, m, eventMsg{Event: domain.TokenEvent{Text: "half a"}})
	row := screenRow(t, m, len(m.lines)-1) // the in-progress assistant buffer's last line

	m = step(t, m, leftClick(0, row))
	m = step(t, m, leftDrag(6, row))
	if !m.transcriptSel.active {
		t.Fatal("precondition: no transcript selection armed over the streaming tail")
	}

	m = step(t, m, eventMsg{Event: domain.TokenEvent{Text: " reply"}})
	if m.transcriptSel.active {
		t.Fatal("a selection whose own lines were rewritten must drop")
	}
	if strings.Contains(m.View().Content, selectionBg) {
		t.Fatal("a dropped selection is still highlighted in the View")
	}

	m, cmd := stepCmd(t, m, leftRelease(6, row))
	if cmd != nil {
		t.Fatal("releasing a dropped selection should copy nothing, got a Cmd")
	}
	if m.flash != "" {
		t.Fatalf("flash = %q, want empty after a dropped selection", m.flash)
	}
}

// TestTranscriptMidDragSurvivesRepaint checks the drag itself lives through a repaint: motion,
// a streamed token folded mid-drag, more motion, release — and the copy is the settled span, so
// the drag never died and never lost its anchor.
func TestTranscriptMidDragSurvivesRepaint(t *testing.T) {
	t.Parallel()
	m := modelWithTranscript(t, "hello world")
	w := m.viewport.Width()
	row := promptRow(t, m)

	m = step(t, m, leftClick(0, row))
	m = step(t, m, leftDrag(5, row))
	m = step(t, m, eventMsg{Event: domain.TokenEvent{Text: "tokens landing mid-drag"}})
	if !m.transcriptSel.active {
		t.Fatal("a repaint between two drag motions killed the drag")
	}

	m = step(t, m, leftDrag(w, row)) // the drag carries on to the end of the row
	m, cmd := stepCmd(t, m, leftRelease(w, row))
	if cmd == nil {
		t.Fatal("release after a surviving drag should return a copy Cmd, got nil")
	}
	got := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
	if want := defaultGlyphs.user + " hello world"; got != want {
		t.Fatalf("copied %q, want %q", got, want)
	}
}

// TestTranscriptSelectionResize checks the rule against the two resizes: a width change rewraps
// the lines under the span, so the selection drops; a height-only change re-renders to identical
// lines, so it is kept. It replaces TestTranscriptSelectionClearsOnResize, which could not tell
// the two apart because every repaint cleared.
func TestTranscriptSelectionResize(t *testing.T) {
	t.Parallel()
	t.Run("a width change rewraps and drops it", func(t *testing.T) {
		t.Parallel()
		m := armPromptSelection(t, modelWithTranscript(t, "hello world"))
		m = step(t, m, tea.WindowSizeMsg{Width: 100, Height: 24})
		if m.transcriptSel.active {
			t.Fatal("a rewrap did not drop the transcript selection")
		}
	})
	t.Run("a height-only change keeps it", func(t *testing.T) {
		t.Parallel()
		m := armPromptSelection(t, modelWithTranscript(t, "hello world"))
		m = step(t, m, tea.WindowSizeMsg{Width: 80, Height: 30})
		if !m.transcriptSel.active {
			t.Fatal("a height-only resize dropped a selection whose lines are unchanged")
		}
	})
}

// TestTranscriptHighlightPersistsWhileStreaming checks the lingering post-copy highlight obeys the
// same rule as a live drag: what was copied stays visibly marked while the reply streams below it.
func TestTranscriptHighlightPersistsWhileStreaming(t *testing.T) {
	t.Parallel()
	m := modelWithTranscript(t, "hello world")
	row := promptRow(t, m)
	m = armTranscriptSelection(t, m, row)
	m, cmd := stepCmd(t, m, leftRelease(m.viewport.Width(), row))
	if cmd == nil {
		t.Fatal("precondition: the release did not copy")
	}

	for _, tok := range []string{"one ", "two ", "three"} {
		m = step(t, m, eventMsg{Event: domain.TokenEvent{Text: tok}})
	}
	if !m.transcriptSel.active {
		t.Fatal("the stream dropped the copied highlight")
	}
	if !strings.Contains(m.View().Content, selectionBg) {
		t.Fatal("the copied span is no longer shaded in the View")
	}
}

// TestNotedBeatRepaintKeepsSelection checks the heartbeat's repaint is now harmless to a selection:
// a beat that MOVED something (the upstream going offline) appends its note and re-renders, and a
// selection over the settled lines above it is untouched. The beat fold's repaint guard is economy
// from here on, not what keeps a drag alive.
func TestNotedBeatRepaintKeepsSelection(t *testing.T) {
	t.Parallel()
	m := wireHeartbeat(t, testOpts, &fakeHeartbeat{})
	m.transcript.addUser("hello world", nil)
	m.refreshViewport()
	m = armTranscriptSelection(t, m, promptRow(t, m))

	before := len(noteTexts(m))
	m = foldBeatMsg(t, m, downBeat("dial tcp: connection refused"))
	if len(noteTexts(m)) == before {
		t.Fatal("precondition: the beat noted nothing, so it never repainted")
	}
	if !m.transcriptSel.active {
		t.Fatal("a noted-beat repaint dropped a selection over settled lines")
	}
}

// TestSpanUnchangedTable is the predicate itself: what "the ground did not move" means, line by
// line, independent of any repaint that consults it.
func TestSpanUnchangedTable(t *testing.T) {
	t.Parallel()
	span := func(a, b contentCell) transcriptSel {
		return transcriptSel{active: true, anchor: a, head: b}
	}
	cases := []struct {
		name                string
		sel                 transcriptSel
		oldLines, nextLines []string
		want                bool
	}{
		{
			"an inactive selection has nothing to keep",
			transcriptSel{anchor: contentCell{0, 0}, head: contentCell{1, 2}},
			[]string{"a", "b"}, []string{"a", "b"}, false,
		},
		{
			"an unchanged span is kept while the tail below it grows",
			span(contentCell{0, 0}, contentCell{1, 2}),
			[]string{"a", "b"}, []string{"a", "b", "c"}, true,
		},
		{
			"one changed line inside the span drops it",
			span(contentCell{0, 0}, contentCell{2, 1}),
			[]string{"a", "b", "c"}, []string{"a", "X", "c"}, false,
		},
		{
			"a change outside the span is none of its business",
			span(contentCell{0, 0}, contentCell{1, 1}),
			[]string{"a", "b", "c"}, []string{"a", "b", "X"}, true,
		},
		{
			"a reversed anchor/head normalises to the same rows",
			span(contentCell{2, 1}, contentCell{0, 0}),
			[]string{"a", "b", "c"}, []string{"a", "X", "c"}, false,
		},
		{
			"a span past the incoming lines drops it",
			span(contentCell{0, 0}, contentCell{2, 1}),
			[]string{"a", "b", "c"}, []string{"a", "b"}, false,
		},
		{
			"a span past the outgoing lines drops it",
			span(contentCell{0, 0}, contentCell{2, 1}),
			[]string{"a", "b"}, []string{"a", "b", "c"}, false,
		},
		{
			"a collapsed span is a click in progress and outlives any change",
			span(contentCell{1, 2}, contentCell{1, 2}),
			[]string{"a", "b", "c"}, []string{"a", "X", "c"}, true,
		},
		{
			"a dragged span over those same changed lines still drops",
			span(contentCell{1, 0}, contentCell{1, 2}),
			[]string{"a", "b", "c"}, []string{"a", "X", "c"}, false,
		},
		{
			"a collapsed span past the incoming lines is kept too — the release bounds-checks it",
			span(contentCell{2, 0}, contentCell{2, 0}),
			[]string{"a", "b", "c"}, []string{"a", "b"}, true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := c.sel.spanUnchanged(c.oldLines, c.nextLines); got != c.want {
				t.Fatalf("spanUnchanged(%q, %q) = %v, want %v", c.oldLines, c.nextLines, got, c.want)
			}
		})
	}
}

// TestPromptAndTranscriptSelectionsAreExclusive checks the region arbitration: starting one
// selection clears the other, so the prompt and transcript selections never coexist.
func TestPromptAndTranscriptSelectionsAreExclusive(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.transcript.addUser("hello world", nil)
	m.input.SetValue("prompt text")
	m.layout() // sizes the input box and populates m.lines

	// Arm a transcript selection.
	m = step(t, m, leftClick(0, 0))
	m = step(t, m, leftDrag(5, 0))
	if !m.transcriptSel.active {
		t.Fatal("precondition: transcript selection not armed")
	}

	// A click into the prompt arms the prompt selection and clears the transcript one.
	yInput := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows
	m = step(t, m, leftClick(2, yInput))
	if m.transcriptSel.active {
		t.Fatal("a prompt click did not clear the transcript selection")
	}
	if !m.sel.active {
		t.Fatal("a prompt click did not arm the prompt selection")
	}

	// And the reverse: a click into the transcript clears the prompt selection.
	m = step(t, m, leftClick(0, 0))
	m = step(t, m, leftDrag(3, 0))
	if m.sel.active {
		t.Fatal("a transcript click did not clear the prompt selection")
	}
	if !m.transcriptSel.active {
		t.Fatal("a transcript click did not arm the transcript selection")
	}
}

// ----------------------------------------------------------------------------
// Selection scope across the state ladder (mouse.go inputEditable; ADR 0025)
// ----------------------------------------------------------------------------
//
// "Select text at any point in time" reaches the two rectangles differently. The transcript is
// selectable in EVERY state: the mouse cases in Update are the one input path that is not gated by
// state, and (since the keep-if-unchanged rule) a repaint no longer takes a selection away, so
// there is always something on screen a drag can copy. The prompt follows EDITABILITY — idle, the
// borrowed ask answer box, and while a worker runs — because a selection there carries a caret with
// it. At an approval decision and after an error the box is inert (a/d/s and Enter-dismiss own the
// keyboard, and the cursor is hidden), so a click in it selects nothing and falls through to the
// same region arbitration as a click on any other non-field cell. The three tests below pin exactly
// that scope so it cannot narrow again by accident.

// TestPromptDragSelectsWhileRunning is the prompt half of "at any point in time": text typed into
// the box while the model works selects and copies there exactly as it does at idle — the drag runs
// while a worker owns the exchange and the staged interjection is still being written.
func TestPromptDragSelectsWhileRunning(t *testing.T) {
	t.Parallel()
	m := modelWithInput(t, "hello world")
	startStubWorker(t, &m)
	y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows

	m = step(t, m, leftClick(2+0, y)) // anchor at column 0
	m = step(t, m, leftDrag(2+5, y))  // head at column 5 → "hello"
	if !m.sel.active || m.sel.anchorOff != 0 || m.sel.headOff != 5 {
		t.Fatalf("prompt selection while running = %+v, want an active span over offsets (0,5)", m.sel)
	}
	if got := selectionText(m.input.Value(), m.sel.anchorOff, m.sel.headOff); got != "hello" {
		t.Fatalf("selected text = %q, want %q — the runes actually typed", got, "hello")
	}

	m, cmd := stepCmd(t, m, leftRelease(2+5, y))
	if cmd == nil {
		t.Fatal("releasing a prompt drag while running should return a copy Cmd, got nil")
	}
	if !strings.Contains(m.flash, "copied 5 chars") {
		t.Fatalf("flash = %q, want it to mention 'copied 5 chars'", m.flash)
	}
	if m.state != stateRunning {
		t.Fatalf("state = %v after a prompt drag, want it left at running", m.state)
	}
}

// TestTranscriptDragCopiesInEveryState is the transcript half: a drag-release over the settled
// conversation copies in all five states — including the running one, where the issue this pin
// answers used to lose the selection to the next streamed token.
func TestTranscriptDragCopiesInEveryState(t *testing.T) {
	t.Parallel()
	states := []struct {
		name  string
		state uiState
	}{
		{"idle", stateIdle},
		{"running", stateRunning},
		{"awaiting approval", stateAwaitingApproval},
		{"awaiting ask", stateAwaitingAsk},
		{"errored", stateErrored},
	}
	for _, s := range states {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			m := modelWithTranscript(t, "hello world")
			m.state = s.state
			w := m.viewport.Width()
			row := promptRow(t, m)

			m = step(t, m, leftClick(0, row)) // the settled user block, wherever it landed
			m = step(t, m, leftDrag(w, row))
			if !m.transcriptSel.active {
				t.Fatal("a transcript drag armed no selection")
			}
			got := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
			if want := defaultGlyphs.user + " hello world"; got != want {
				t.Fatalf("selected text = %q, want %q", got, want)
			}

			m, cmd := stepCmd(t, m, leftRelease(w, row))
			if cmd == nil {
				t.Fatal("release of a non-empty transcript selection should return a copy Cmd, got nil")
			}
			if !strings.Contains(m.flash, "copied") {
				t.Fatalf("flash = %q, want a copy confirmation", m.flash)
			}
		})
	}
}

// TestPromptClickRefusedAtApprovalAndErrored pins the scope's boundary: where the box is inert the
// mouse leaves it alone — no caret move, no selection armed, nothing copied. The click is not
// swallowed either; it goes on to the region arbitration exactly as a click on any other cell does,
// which is what keeps the transcript copyable in those states (the test above).
func TestPromptClickRefusedAtApprovalAndErrored(t *testing.T) {
	t.Parallel()
	for _, state := range []uiState{stateAwaitingApproval, stateErrored} {
		m := modelWithInput(t, "hello world")
		m.state = state
		y := 24 - bottomRuleHeight - m.footerRows() - inputBorderRows
		caret := m.input.Column() // SetValue leaves it after the text

		m = step(t, m, leftClick(2+0, y))
		if m.sel.active {
			t.Fatalf("state %v: a click armed a prompt selection in an inert box: %+v", state, m.sel)
		}
		if got := m.input.Column(); got != caret {
			t.Fatalf("state %v: a click moved the caret to column %d, want it left at %d", state, got, caret)
		}

		m = step(t, m, leftDrag(2+5, y))
		m, cmd := stepCmd(t, m, leftRelease(2+5, y))
		if cmd != nil {
			t.Fatalf("state %v: a drag in an inert box copied something", state)
		}
		if m.flash != "" {
			t.Fatalf("state %v: flash = %q, want empty — nothing was selected", state, m.flash)
		}
	}
}

// TestTranscriptSelectionOnStickyHeaderRow checks the sticky-header row copies WHAT IS DRAWN ON
// IT: a drag over header row 1 (under the ▄ half row) takes the overlaid prompt, not the reply line the scroll offset hides
// beneath the overlay, and the highlight reaches the composed View (which layers the highlight
// over the sticky-header overlay). Both scroll regimes are covered — parked on the prompt row,
// where the overlay is a visual no-op, and following the tail of a reply taller than the screen,
// where the overlay genuinely covers a different content line (the default for a long reply).
func TestTranscriptSelectionOnStickyHeaderRow(t *testing.T) {
	t.Parallel()
	base := func(t *testing.T) Model {
		t.Helper()
		m := newTestModel(t)
		m.transcript.addUser("HEADERPROMPT", nil)
		for i := 0; i < 40; i++ {
			m.transcript.commitAssistant("reply "+strings.Repeat("x", 5), runRef{})
		}
		m.refreshViewport()
		m.completePaint() // the offset set below is a row of the full paint
		return m
	}
	cases := []struct {
		name string
		park func(m *Model)
	}{
		{"parked on the prompt row", func(m *Model) {
			m.detached = true
			m.viewport.SetYOffset(m.userBlocks[len(m.userBlocks)-1].start)
		}},
		{"following the tail", func(m *Model) {
			if m.viewport.YOffset() <= m.userBlocks[len(m.userBlocks)-1].start {
				t.Fatalf("setup: the tail offset %d must sit below the prompt row %d for the overlay to cover anything",
					m.viewport.YOffset(), m.userBlocks[len(m.userBlocks)-1].start)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := base(t)
			c.park(&m)

			// Header row 1: the sticky prompt opens on its ▄ half row, and the words are the row under it.
			w := m.viewport.Width()
			m = step(t, m, leftClick(0, 1))
			m = step(t, m, leftDrag(w, 1))
			got := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
			if !strings.Contains(got, "HEADERPROMPT") {
				t.Fatalf("selecting the sticky-header row copied %q, want it to contain the prompt text", got)
			}
			if !strings.Contains(m.View().Content, selectionBg) {
				t.Fatal("a selection over the sticky-header row did not reach the rendered View")
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The prompt block's half rows in a copy
// ----------------------------------------------------------------------------

// copyWhole copies every row of a paint through transcriptSelectionText, with the paint's own half-row
// map and separator depths, the way a drag from the first row to past the end of the last one does.
func copyWhole(t *testing.T, r renderedTranscript) string {
	t.Helper()
	pads := padRows{rows: r.pads, seps: r.padSeps}
	last := contentCell{line: len(r.lines) - 1, col: 1 << 16}
	return transcriptSelectionText(newWidthAuthority(), r.lines, pads, contentCell{}, last)
}

// TestTranscriptCopySkipsPromptPadRows is the copy rule for the prompt block's half rows: a half row
// standing in for a separator copies as that blank separator and one the paint added copies as
// nothing, so a selection over the whole transcript puts on the clipboard exactly what the unpadded
// transcript did — no ▄/▀ in it — including at the seam between two interjections, whose lower ▄ is
// the added one.
func TestTranscriptCopySkipsPromptPadRows(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		build func(tr *transcript)
		want  string
	}{
		{"answer, prompt, answer", func(tr *transcript) {
			tr.commitAssistant("answer", runRef{})
			tr.addUser("prompt", nil)
			tr.commitAssistant("answer", runRef{})
		}, defaultGlyphs.assistant + " answer\n\n" + defaultGlyphs.user + " prompt\n\n" + defaultGlyphs.assistant + " answer"},
		{"two adjacent interjections", func(tr *transcript) {
			tr.addInterjected("a", nil)
			tr.addInterjected("b", nil)
		}, defaultGlyphs.interject + " a\n\n" + defaultGlyphs.interject + " b"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr := &transcript{}
			c.build(tr)

			padded, unpadded := copyWhole(t, paintPadded(tr, true)), copyWhole(t, paintPadded(tr, false))

			if padded != c.want {
				t.Errorf("the padded copy = %q, want %q", padded, c.want)
			}
			if padded != unpadded {
				t.Errorf("the padded copy %q differs from the unpadded one %q", padded, unpadded)
			}
		})
	}
}

// TestTranscriptCopySkipsPadRowsAtTheSpanEnds pins the ends of a span: a selection that starts or
// ends ON a half row copies from or to the nearest content row, whole, and never opens or closes
// on the blank separator the half row would otherwise stand in for.
func TestTranscriptCopySkipsPadRowsAtTheSpanEnds(t *testing.T) {
	t.Parallel()
	tr := &transcript{}
	tr.commitAssistant("answer", runRef{})
	tr.addUser("prompt", nil)
	tr.commitAssistant("answer", runRef{})
	r := paintPadded(tr, true)
	pads := padRows{rows: r.pads, seps: r.padSeps}
	// answer, ▄, ❯ prompt, ▀, answer
	if len(r.lines) != 5 || !pads.isPad(1) || !pads.isPad(3) {
		t.Fatalf("setup: want answer, ▄, prompt, ▀, answer; got %q", strip(strings.Join(r.lines, "\n")))
	}
	cases := []struct {
		name string
		a, b contentCell
		want string
	}{
		{"starting on the ▀", contentCell{3, 5}, contentCell{4, 80}, defaultGlyphs.assistant + " answer"},
		{"ending on the ▄", contentCell{0, 0}, contentCell{1, 3}, defaultGlyphs.assistant + " answer"},
		{"from ▄ to ▀", contentCell{1, 40}, contentCell{3, 2}, defaultGlyphs.user + " prompt"},
		{"only half rows", contentCell{1, 0}, contentCell{1, 80}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got := transcriptSelectionText(newWidthAuthority(), r.lines, pads, c.a, c.b)

			if got != c.want {
				t.Fatalf("copy %+v..%+v = %q, want %q", c.a, c.b, got, c.want)
			}
		})
	}
}

// TestTranscriptCopyPadRowsKeepTheSeparatorsRail pins a stand-in's copy to the depth of the
// separator it replaced, as the paint recorded it: a railed prompt between two railed answers copies
// its half rows as the "│" spacer the unpadded paint drew, and one between two depth-0 rows copies
// them bare — even where those rows' own text opens with a "│ ", which is content and no rail.
func TestTranscriptCopyPadRowsKeepTheSeparatorsRail(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		neighbours int    // the depth of the answers either side of the depth-1 prompt
		text       string // what the neighbouring answers' rows read, verbatim
		want       string
	}{
		{"depth-1 neighbours", 1, "answer",
			"│ " + defaultGlyphs.assistant + " answer\n│\n│ " + defaultGlyphs.user + " deep prompt\n│\n│ " + defaultGlyphs.assistant + " answer"},
		{"depth-0 neighbours opening with a bar", 0, "│ a quoted rail",
			"│ a quoted rail\n\n│ " + defaultGlyphs.user + " deep prompt\n\n│ a quoted rail"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tr := &transcript{}
			tr.entries = append(tr.entries,
				entry{kind: entryAssistant, text: "answer", depth: c.neighbours},
				entry{kind: entryUser, text: "deep prompt", depth: 1},
				entry{kind: entryAssistant, text: "answer", depth: c.neighbours},
			)
			copies := make([]string, 0, 2)
			for _, padded := range []bool{true, false} {
				r := paintPadded(tr, padded)
				if c.neighbours == 0 {
					// The answers' rows are rewritten to open with a bar of their own: no painter draws a
					// depth-0 row that way today, and the copy must not depend on that staying true.
					r.lines[0], r.lines[len(r.lines)-1] = c.text, c.text
				}
				copies = append(copies, copyWhole(t, r))
			}

			if copies[0] != c.want {
				t.Errorf("the padded copy = %q, want %q", copies[0], c.want)
			}
			if copies[0] != copies[1] {
				t.Errorf("the padded copy %q differs from the unpadded one %q", copies[0], copies[1])
			}
		})
	}
}

// TestTranscriptSelectionLeavesPadRowsUnshaded is copy equal to sight on the half rows: a drag over
// answer, prompt and answer shades the prompt's own row and leaves its ▄ and ▀ exactly as painted,
// because the clipboard holds no text of theirs.
func TestTranscriptSelectionLeavesPadRowsUnshaded(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.transcript.commitAssistant("answer", runRef{})
	m.transcript.addUser("prompt", nil)
	m.transcript.commitAssistant("answer", runRef{})
	m.refreshViewport()
	m = step(t, m, leftClick(0, screenRow(t, m, 0)))
	m = step(t, m, leftDrag(m.viewport.Width(), screenRow(t, m, len(m.lines)-1)))
	if !m.transcriptSel.active {
		t.Fatal("precondition: no transcript selection armed")
	}
	rows := make([]string, m.transcriptRows())
	for r := range rows {
		if line := m.drawnLineAt(r); line >= 0 && line < len(m.lines) {
			rows[r] = m.lines[line]
		}
	}

	shaded := strings.Split(m.highlightTranscript(strings.Join(rows, "\n")), "\n")

	sawPad, sawPrompt := false, false
	for r := range rows {
		line := m.drawnLineAt(r)
		switch {
		case m.padRows().isPad(line):
			sawPad = true
			if shaded[r] != rows[r] {
				t.Errorf("half row %d was shaded: %q", r, shaded[r])
			}
		case strings.Contains(strip(rows[r]), defaultGlyphs.user+" prompt"):
			sawPrompt = true
			if !strings.Contains(shaded[r], selectionBg) {
				t.Errorf("the prompt row %d under the selection is unshaded: %q", r, shaded[r])
			}
		}
	}
	if !sawPad || !sawPrompt {
		t.Fatalf("setup: the screen showed half rows %v and the prompt row %v; want both", sawPad, sawPrompt)
	}
}

// TestTranscriptCopyFromStickyHeaderSkipsPadRows drags over the sticky header while the prompt's
// replies scroll beneath it: a drag starting on the header's ▄ copies from the ❯ row, with no
// leading blank line, and one ending on its ▀ copies to the end of that row.
func TestTranscriptCopyFromStickyHeaderSkipsPadRows(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		lastRow int
	}{
		{"from the ▄ to the ❯ row", 1},
		{"from the ▄ to the ▀", 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(t)
			m.transcript.addUser("HEADERPROMPT", nil)
			for i := 0; i < 40; i++ {
				m.transcript.commitAssistant("reply", runRef{})
			}
			m.refreshViewport()
			if start, count := m.stickyHeaderSpan(); count != 3 || !m.padRows().isPad(start) {
				t.Fatalf("setup: the sticky header spans %d rows from %d; want the 3-row padded prompt", count, start)
			}
			m = step(t, m, leftClick(0, 0))
			m = step(t, m, leftDrag(m.viewport.Width(), c.lastRow))

			got := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)

			if want := defaultGlyphs.user + " HEADERPROMPT"; got != want {
				t.Fatalf("the copy from the sticky header = %q, want %q", got, want)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// One frame-row derivation: View, the mouse, and the overlays (item 7)
// ----------------------------------------------------------------------------

// TestMouseClickOnOverlayRowsArmsNoSelection is the audit's 80×24 repro. The approval popup is
// painted over the BOTTOM rows of the transcript's slot, but the mouse used to bound a click by the
// height layout() stored — the un-shrunk one — so a left-click on the popup's top border armed a
// transcript selection anchored on the reply line hidden underneath it, and the release put text
// nobody could see on the system clipboard over OSC 52. Every screen row an overlay occupies must
// map to no transcript position at all.
func TestMouseClickOnOverlayRowsArmsNoSelection(t *testing.T) {
	t.Parallel()
	m, _ := newApprovalModel(t, domain.ApprovalRequest{Tool: "write_file", Reason: "write the notes file"})
	for i := range 40 { // a transcript deep enough that the covered rows all name real content
		m.transcript.commitAssistant(fmt.Sprintf("reply line %02d", i), runRef{})
	}
	m.refreshViewport()

	// The comparison is against the FRAME's budget, not m.viewport.Height(): the widget is now sized
	// to the drawn rows (layout(), so the scroll clamp reaches the tail), and the rows this test
	// walks are the ones the budget has and the transcript does not — the popup's own.
	drawn, budget := m.transcriptRows(), m.transcriptBudget()
	if drawn >= budget {
		t.Fatalf("setup: the approval popup took no rows off the transcript (drawn %d, budget %d)", drawn, budget)
	}
	if m.contentLineAt(drawn) >= 0 {
		t.Errorf("the first overlay row still maps to content line %d", m.contentLineAt(drawn))
	}
	for y := drawn; y < budget; y++ {
		if line, _, ok := m.pointTranscriptRow(4, y); ok {
			t.Errorf("row %d is painted by the popup, yet it maps to content line %d", y, line)
		}
		if next := step(t, m, leftClick(4, y)); next.transcriptSel.active {
			t.Errorf("a click on popup row %d armed a transcript selection", y)
		}
	}

	// The whole gesture, not just the press: a drag across the popup copies nothing and flashes
	// nothing, because it never anchored anywhere.
	m = step(t, m, leftClick(4, drawn))
	m = step(t, m, leftDrag(40, budget-1))
	m, cmd := stepCmd(t, m, leftRelease(40, budget-1))
	if cmd != nil {
		t.Error("a drag over the popup returned a Cmd; nothing may reach the clipboard from there")
	}
	if m.flash != "" {
		t.Errorf("flash = %q after a drag over the popup, want no copy confirmation", m.flash)
	}
}

// TestFrameRowBoundaryAgreesWithTheMouseMapping is the seam itself, over a table of overlay
// heights: the row at which View stops drawing the transcript is exactly the row at which the mouse
// stops finding transcript content. One derivation, so the two cannot drift — and the composed
// frame still fits the terminal.
//
// What View draws on that boundary row is the frame's blank gap row: the transcript-side slot sits
// BELOW the gap so its panes seat flush on the ▔ hairline, which puts the pane's first line one row
// further down. The gap row belongs to neither side — it maps to no content line, exactly as the
// pane rows do — so the seam is unmoved by where it falls.
func TestFrameRowBoundaryAgreesWithTheMouseMapping(t *testing.T) {
	t.Parallel()
	deepTranscript := func(m *Model) {
		for i := range 60 {
			m.transcript.commitAssistant(fmt.Sprintf("reply line %02d", i), runRef{})
		}
		m.refreshViewport()
	}
	cases := []struct {
		name  string
		build func(t *testing.T) (Model, string) // the model, and the overlay block drawn below the transcript
	}{
		{"approval prompt, one-line reason", func(t *testing.T) (Model, string) {
			m, _ := newApprovalModel(t, domain.ApprovalRequest{Tool: "run", Reason: "go"})
			deepTranscript(&m)
			return m, m.frameOverlays().block(panePrompt)
		}},
		{"approval prompt, a body that wraps", func(t *testing.T) (Model, string) {
			m, _ := newApprovalModel(t, domain.ApprovalRequest{
				Tool:   "write_file",
				Reason: strings.Repeat("a rather long reason that has to wrap across several lines ", 4),
			})
			deepTranscript(&m)
			return m, m.frameOverlays().block(panePrompt)
		}},
		{"ask prompt with choices", func(t *testing.T) (Model, string) {
			m := newTestModel(t)
			deepTranscript(&m)
			m = step(t, m, askReqMsg{
				Request: domain.AskRequest{Question: "which one?", Choices: []string{"a", "b", "c", "d", "e"}},
				Reply:   make(chan domain.AskAnswer, 1),
			})
			return m, m.frameOverlays().block(panePrompt)
		}},
		{"sessions browser", func(t *testing.T) (Model, string) {
			m := newTestModel(t)
			deepTranscript(&m)
			m.sessionBrowser = browserWithSessions(12)
			return m, m.frameOverlays().block(paneBrowser)
		}},
		{"no overlay at all", func(t *testing.T) (Model, string) {
			m := newTestModel(t)
			deepTranscript(&m)
			return m, ""
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m, overlay := c.build(t)
			drawn := m.transcriptRows()

			// The mouse's own boundary: the last transcript row maps, the first row past it does not.
			if drawn > 0 {
				if _, _, ok := m.pointTranscriptRow(0, drawn-1); !ok {
					t.Errorf("row %d is the last transcript row but the mouse maps nothing there", drawn-1)
				}
			}
			if line, _, ok := m.pointTranscriptRow(0, drawn); ok {
				t.Errorf("row %d is past the transcript but the mouse maps it to content line %d", drawn, line)
			}

			// View's own boundary: the gap row is painted on exactly that row, and the overlay's
			// first line on the one below it.
			frame := strings.Split(m.View().Content, "\n")
			if overlay != "" {
				want := strings.Split(overlay, "\n")[0]
				if drawn+1 >= len(frame) {
					t.Fatalf("frame has %d rows, too short to hold the boundary row %d and the pane below it", len(frame), drawn)
				}
				if got := ansiPattern.ReplaceAllString(frame[drawn], ""); strings.TrimSpace(got) != "" {
					t.Errorf("frame row %d = %q, want the frame's blank gap row on the transcript's boundary", drawn, got)
				}
				if frame[drawn+1] != want {
					t.Errorf("frame row %d = %q, want the overlay's first line %q",
						drawn+1, ansiPattern.ReplaceAllString(frame[drawn+1], ""), ansiPattern.ReplaceAllString(want, ""))
				}
			}
			if len(frame) > m.height {
				t.Errorf("composed frame is %d rows on a %d-row terminal", len(frame), m.height)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The shared row hit-test — popupPaneHit and the click arm (mouse.go)
// ----------------------------------------------------------------------------

// popupPaneHit asks openPanes BEFORE it touches a rectangle, and the model here proves the order: it
// carries the published spans of a frame the pane WAS drawn on while the pane itself is shut, so a hit
// test that read the rect first would put the pointer inside a box that is no longer there — claiming,
// or dismissing, on somebody else's frame. Nothing is named, and the pane is never even composed.
func TestPopupPaneHitAnswersNothingWithThePaneShut(t *testing.T) {
	t.Parallel()
	m := settingsFrameModel(t, 80, 30, 8)
	paint, ok := m.settingsPaint()
	if !ok {
		t.Fatal("the /settings pane is not on the frame")
	}
	renders := 0
	render := func() (string, popupPlacement) {
		renders++
		return paint.render()
	}
	_, y := frameCell(t, m, "key-02")
	row, _, inRect, ok := popupPaneHit(m.withFrameSpans(), paneSettings, render, y)
	if !ok || !inRect {
		t.Fatalf("with the pane up, y=%d named row %d (inRect=%v, ok=%v), want the row inside the box", y, row, inRect, ok)
	}
	if key, isKey := paint.display.settingKeyAt(row); !isKey || key != 2 {
		t.Fatalf("display row %d is key %d (isKey=%v), want the key-02 row the pointer is on", row, key, isKey)
	}

	shut := m.withFrameSpans() // the frame's spans, still placing the pane...
	shut.settings = settingsPane{}
	renders = 0

	row, top, inRect, ok := popupPaneHit(shut, paneSettings, render, y)

	if ok || inRect || row != 0 || top != 0 {
		t.Errorf("with the pane shut: row %d, top %d, inRect %v, ok %v — want nothing named at all", row, top, inRect, ok)
	}
	if renders != 0 {
		t.Errorf("the shut pane was composed %d times; the gate must answer before the rect", renders)
	}
}

// acceptedModel is the ONE assertion the click chain makes about an accept: every pane's accept returns
// the widened (tea.Model, tea.Cmd) the key path wants, and a click activating the same accept has to
// carry the concrete Model on down the chain — with the Cmd the accept handed back, which is the whole
// reason the chain has a Cmd currency at all.
func TestAcceptedModelNarrowsAnAcceptsAnswer(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.flash = "the accept ran"
	accept := func() (tea.Model, tea.Cmd) { return m, tea.Quit }

	next, cmd := acceptedModel(accept())

	if next.flash != "the accept ran" {
		t.Errorf("flash = %q, want the Model the accept returned", next.flash)
	}
	if cmd == nil {
		t.Error("the accept's Cmd was dropped")
	}
}

// The click arm is what makes the pointer take two clicks to act (owner, 2026-09-06), and it means "the
// POINTER put the highlight on this row". So it is dropped the moment anything else moves a highlight:
// any keypress, and any wheel notch. Both drops live in one place each — handleKey (model.go) and
// foldMouseWheel — so a pane added later inherits them without knowing they exist.
func TestClickArmClearsOnKeyAndWheel(t *testing.T) {
	t.Parallel()
	armed := func(t *testing.T) Model {
		t.Helper()
		m := newTestModel(t)
		m.clickArmed = clickArm{pane: panePrompt, row: 2, ok: true}
		if !m.clickArmed.holds(panePrompt, 2) {
			t.Fatalf("the arm did not latch: %+v", m.clickArmed)
		}
		return m
	}

	cases := []struct {
		name string
		msg  tea.Msg
	}{
		{"a typed rune", tea.KeyPressMsg{Code: 'x', Text: "x"}},
		{"an arrow", tea.KeyPressMsg{Code: tea.KeyDown}},
		{"esc", keyEsc()},
		{"a wheel notch up", tea.MouseWheelMsg{X: 10, Y: 3, Button: tea.MouseWheelUp}},
		{"a wheel notch down", tea.MouseWheelMsg{X: 10, Y: 3, Button: tea.MouseWheelDown}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := step(t, armed(t), c.msg)

			if m.clickArmed.ok || m.clickArmed.holds(panePrompt, 2) {
				t.Errorf("the arm survived %s: %+v", c.name, m.clickArmed)
			}
		})
	}
}

// A key or a wheel notch after a click drops the arm, and with it the pointer's pin on the row window
// (popupSpec.pinTop): the window re-centres on the highlight exactly as a list the pointer never
// touched does. The dropdown is clicked on /confine — a row below the window's middle, whose pinned
// window opens at the top — and then walked one row on; the window must then be the one a keyboard
// walk to that same row shows.
func TestClickArmDropsThePinSoTheWindowRecentres(t *testing.T) {
	t.Parallel()
	walked := dropdownPaneModel(t, testOpts, "/")
	target := dropdownItemRow(t, walked, "confine") + 1
	for range target {
		walked = step(t, walked, keyDown())
	}
	_, want := walked.renderAutocompletePlaced()

	cases := []struct {
		name string
		msg  func(y int) tea.Msg
	}{
		{"a key", func(int) tea.Msg { return keyDown() }},
		{"a wheel notch", func(y int) tea.Msg { return tea.MouseWheelMsg{X: 10, Y: y, Button: tea.MouseWheelDown} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := dropdownPaneModel(t, testOpts, "/")
			x, y := frameCell(t, m, "/confine")
			m = step(t, m, leftClick(x, y))
			if _, pinned := m.renderAutocompletePlaced(); pinned.start != 0 {
				t.Fatalf("precondition: the clicked window opens at %d, want it held at the top", pinned.start)
			}

			m = step(t, m, c.msg(y))

			if m.autocomplete.selected != target {
				t.Fatalf("selected = %d after %s, want %d", m.autocomplete.selected, c.name, target)
			}
			if m.clickArmed.ok {
				t.Errorf("the arm survived %s: %+v", c.name, m.clickArmed)
			}
			if _, got := m.renderAutocompletePlaced(); got.start != want.start || got.end != want.end {
				t.Errorf("after %s the window is [%d,%d), want the re-centred [%d,%d)",
					c.name, got.start, got.end, want.start, want.end)
			}
		})
	}
}

// lowestSeatedRow is the LAST row pane's window seats and the screen row its first line is painted
// on — the row a window re-centred on a click would move furthest. It fails unless the window seats
// at least three rows with more below them, the shape in which re-centring moves the row at all.
func lowestSeatedRow(t *testing.T, m Model, pane framePane, render func(Model) (string, popupPlacement)) (row, y int) {
	t.Helper()
	paneTop, h, ok := m.frameSpans().pane(pane)
	if !ok {
		t.Fatal("the pane is not on the frame")
	}
	_, place := render(m)
	if place.end-place.start < 3 || place.end >= len(place.blocks) {
		t.Fatalf("the window seats rows [%d,%d) of %d; the case needs three or more with rows below them",
			place.start, place.end, len(place.blocks))
	}
	for line := range h {
		if r, _, onRow := place.rowAt(line); onRow && r == place.end-1 {
			return r, paneTop + line
		}
	}
	t.Fatalf("no painted line of the pane carries row %d", place.end-1)
	return 0, 0
}

// frameLine is the plain text of screen row y of the frame View composes.
func frameLine(t *testing.T, m Model, y int) string {
	t.Helper()
	lines := strings.Split(plain(m.View()), "\n")
	if y < 0 || y >= len(lines) {
		t.Fatalf("the frame has %d rows; row %d is off it", len(lines), y)
	}
	return lines[y]
}

// The first click on a row highlights it WITHOUT moving the rows on the screen, in every list pane
// the pointer arms a row on (apogee-slash-dropdown-click-recentre). Each pane is clicked on the lowest
// row its window seats — the row a window re-centred on the new highlight would slide furthest up
// from under the pointer — and the ❯ has to land on the screen row the pointer is on, so the SECOND
// click, at the very same position, takes the row the first one highlighted.
func TestClickOnALowRowKeepsTheRowWindowStill(t *testing.T) {
	t.Parallel()
	resized := func(t *testing.T, m Model, height int) Model {
		t.Helper()
		return step(t, m, tea.WindowSizeMsg{Width: 80, Height: height})
	}
	cases := []struct {
		name     string
		open     func(t *testing.T) Model
		pane     framePane
		render   func(Model) (string, popupPlacement)
		accepted func(Model) bool
	}{
		{
			name: "the picker",
			open: func(t *testing.T) Model {
				m := pickerPaneModel(t, pickerCycle)
				m.picker.draft.prompt = "tidy the logs"
				return resized(t, m, 22)
			},
			pane:     panePicker,
			render:   Model.renderPickerPlaced,
			accepted: func(m Model) bool { return m.picker.kind == pickerScheduleMode },
		},
		{
			name:     "the /sessions browser",
			open:     func(t *testing.T) Model { return browserPaneModel(t, 12) },
			pane:     paneBrowser,
			render:   Model.renderSessionBrowserPlaced,
			accepted: func(m Model) bool { return !m.sessionBrowser.open },
		},
		{
			name:     "the /workflows view",
			open:     func(t *testing.T) Model { return resized(t, workflowsPaneModel(t, workflowsAtDetail), 21) },
			pane:     paneWorkflows,
			render:   Model.renderWorkflowsPlaced,
			accepted: func(m Model) bool { return m.workflowsPane.level != workflowsAtDetail },
		},
		{
			name: "the ask prompt",
			open: func(t *testing.T) Model {
				m, _ := askClickModel(t, domain.AskRequest{
					Question: "which?",
					Choices:  []string{"one", "two", "three", "four", "five", "six", "seven", "eight"},
				})
				return m
			},
			pane: panePrompt,
			render: func(m Model) (string, popupPlacement) {
				return m.askPromptPlaced(m.pendingAsk.Request)
			},
			accepted: func(m Model) bool { return m.state != stateAwaitingAsk },
		},
		{
			name: "the approval prompt",
			open: func(t *testing.T) Model {
				m, _ := approvalClickModel(t)
				return resized(t, armApproval(t, m), 18)
			},
			pane: panePrompt,
			render: func(m Model) (string, popupPlacement) {
				return m.approvalPromptPlaced(m.pending.Request)
			},
			accepted: func(m Model) bool { return m.state != stateAwaitingApproval },
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := c.open(t)
			row, y := lowestSeatedRow(t, m, c.pane, c.render)
			const x = 10

			m = step(t, m, leftClick(x, y))

			if !m.clickArmed.holds(c.pane, row) {
				t.Fatalf("the click armed %+v, want row %d", m.clickArmed, row)
			}
			if line := frameLine(t, m, y); !strings.Contains(line, "❯") {
				t.Fatalf("screen row %d reads %q after the click; the ❯ has to land under the pointer:\n%s",
					y, line, plain(m.View()))
			}
			if c.accepted(m) {
				t.Fatal("a single click accepted the row")
			}

			m = step(t, m, leftClick(x, y))

			if !c.accepted(m) {
				t.Errorf("the second click at the same position did not take row %d:\n%s", row, plain(m.View()))
			}
		})
	}
}

// ----------------------------------------------------------------------------
// Mouse in the /settings pane (mouse.go)
// ----------------------------------------------------------------------------

// frameCell is where want is PAINTED in the composed frame: the screen row it lands on and the
// display column its first cell occupies. Every pane's click test aims at it rather than at coordinates
// of its own, so what the pointer is told to hit is what the frame actually drew there — the mapping
// under test never gets to define its own target. The column is measured in the width authority (the
// painter's, ADR 0030) because that is what a terminal reports a click in.
func frameCell(t *testing.T, m Model, want string) (x, y int) {
	t.Helper()
	frame := plain(m.View())
	for row, line := range strings.Split(frame, "\n") {
		if i := strings.Index(line, want); i >= 0 {
			return m.th.measure.Width(line[:i]), row
		}
	}
	t.Fatalf("no frame row paints %q:\n%s", want, frame)
	return 0, 0
}

// A click selects the key under the pointer, at every window the pane is drawn in — including the
// short one where the list is scrolled, which is exactly where a mapping that re-derived the pane's
// geometry instead of reading the painter's would name the wrong row. A click on a section label, on
// the spacer above it or on the pane's own chrome selects nothing: they are rows no keypress can put
// the ❯ on either.
func TestSettingsClickSelectsTheRowUnderThePointer(t *testing.T) {
	t.Parallel()
	for _, height := range []int{24, 30, 40} {
		t.Run(fmt.Sprintf("%d rows", height), func(t *testing.T) {
			t.Parallel()
			m := settingsFrameModel(t, 80, height, 8)
			x, y := frameCell(t, m, "key-02")

			m = step(t, m, leftClick(x, y))
			if m.settings.selected != 2 {
				t.Fatalf("selected = %d, want the row the pointer was on (2)", m.settings.selected)
			}
			// The pane claims its own rows: no prompt or transcript selection is armed under it.
			if m.sel.active || m.transcriptSel.active {
				t.Errorf("a click on the pane armed another surface's selection: %+v / %+v", m.sel, m.transcriptSel)
			}

			labelX, labelY := frameCell(t, m, "Interface")
			if onLabel := step(t, m, leftClick(labelX, labelY)); onLabel.settings.selected != 2 {
				t.Errorf("a click on the %q section label moved the selection to %d", "Interface", onLabel.settings.selected)
			}
			hintX, hintY := frameCell(t, m, settingsHint)
			if onHint := step(t, m, leftClick(hintX, hintY)); onHint.settings.selected != 2 {
				t.Errorf("a click on the pane's legend moved the selection to %d", onHint.settings.selected)
			}
		})
	}
}

// A click in the open edit buffer seats the caret at the glyph under the pointer — the /sessions
// rename idiom's field with a pointer on it (spec requirement 7) — and arms a collapsed selection
// there, exactly as a click in the prompt does. The CJK case is the point of the conversion: a column
// is display cells and the caret is a rune offset, so a value of two-cell glyphs is where a mapping
// that counted runes would land one glyph out.
func TestSettingsClickSeatsTheCaretInTheEditField(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		value   string
		want    string // the run the pointer is put on
		wantOff int    // the rune offset the caret must land at
	}{
		{"ascii", "http://box:1111", "box", 7},
		{"double-width glyphs", "日本語abc", "本", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			row := settingsStringRow()
			row.Value = c.value
			m, _ := settingsEditModel(t, []SettingRow{row}, &settingsWriteLog{})

			m = step(t, m, keyEnter()) // the buffer opens seeded with the value, caret at its end
			if m.settings.kind != settingsValueBuffer {
				t.Fatalf("pane = %+v, want the edit buffer open", m.settings)
			}
			x, y := frameCell(t, m, c.want)

			m = step(t, m, leftClick(x, y))

			if got := m.settings.editor.caretRune(); got != c.wantOff {
				t.Errorf("caret at rune %d, want %d (the %q the pointer was on)", got, c.wantOff, c.want)
			}
			if !m.settings.sel.active || m.settings.sel.anchorOff != c.wantOff || m.settings.sel.headOff != c.wantOff {
				t.Errorf("a bare click should arm a collapsed selection at %d, got %+v", c.wantOff, m.settings.sel)
			}
			if m.settings.editor.value() != c.value {
				t.Errorf("the click changed the field's value to %q", m.settings.editor.value())
			}
		})
	}
}

// A drag inside the edit row selects the value's text and the release copies exactly those runes — the
// prompt's own release, one surface along. The drag's target is found in the frame the PRESS left
// behind, because the caret glyph stands in the painted cell and moves the text under it: what the
// human aims at is what is on the screen at the moment they aim.
func TestSettingsDragSelectsAndCopies(t *testing.T) {
	t.Parallel()
	m, _ := settingsEditModel(t, []SettingRow{settingsStringRow()}, &settingsWriteLog{})
	m = step(t, m, keyEnter())

	x, y := frameCell(t, m, "http://box:1111")
	m = step(t, m, leftClick(x, y)) // anchor on the first rune
	if m.settings.sel.anchorOff != 0 {
		t.Fatalf("anchor at %d, want the value's first rune", m.settings.sel.anchorOff)
	}
	head, _ := frameCell(t, m, "://box")
	m = step(t, m, leftDrag(head, y))

	if got := m.settings.sel.headOff; got != 4 {
		t.Fatalf("head at %d, want 4 — the drag ran over %q", got, "http")
	}
	if got := selectionText(m.settings.editor.value(), m.settings.sel.anchorOff, m.settings.sel.headOff); got != "http" {
		t.Fatalf("selected text = %q, want %q", got, "http")
	}
	if colorActive(m.th) {
		line := popupLineWith(t, m.renderSettings(), "http")
		if !strings.Contains(line, styleSGR(m.th.selection)) {
			t.Errorf("the dragged span is not shaded on the row: %q", line)
		}
	}

	m, cmd := stepCmd(t, m, leftRelease(head, y))
	if cmd == nil {
		t.Fatal("release of a non-empty selection should return a copy Cmd, got nil")
	}
	if !strings.Contains(m.flash, "copied 4 chars") {
		t.Fatalf("flash = %q, want it to mention 'copied 4 chars'", m.flash)
	}

	// A keypress moves on from the span, the prompt's rule at this pane's own chokepoint.
	if typed := step(t, m, keyRune('x')); typed.settings.sel.active {
		t.Errorf("a keypress left the drag-selection armed: %+v", typed.settings.sel)
	}
}

// The wheel walks the key list under the pointer, one key per notch, and CLAMPS at both ends where the
// arrows wrap — a scroll gesture must not land the human on the far end of the list. A notch outside
// the pane is the transcript's, which is what keeps the conversation above a short pane scrollable.
func TestSettingsWheelWalksTheKeyList(t *testing.T) {
	t.Parallel()
	m := settingsFrameModel(t, 80, 30, 8)
	_, y := frameCell(t, m, "key-00")
	wheel := func(m Model, button tea.MouseButton, y int) Model {
		return step(t, m, tea.MouseWheelMsg{X: 10, Y: y, Button: button})
	}

	m = wheel(m, tea.MouseWheelDown, y)
	if m.settings.selected != 1 {
		t.Fatalf("selected = %d after one notch down, want 1", m.settings.selected)
	}
	m = wheel(wheel(m, tea.MouseWheelUp, y), tea.MouseWheelUp, y)
	if m.settings.selected != 0 {
		t.Fatalf("selected = %d after rolling past the top, want it clamped at 0", m.settings.selected)
	}
	for range 12 {
		m = wheel(m, tea.MouseWheelDown, y)
	}
	if m.settings.selected != 7 {
		t.Fatalf("selected = %d after rolling past the end, want it clamped at the last key (7)", m.settings.selected)
	}

	// Above the pane the transcript still owns the wheel.
	paneTop, _, ok := m.settingsPaneRect()
	if !ok {
		t.Fatal("the pane is not on the frame")
	}
	if paneTop > 0 {
		if off := wheel(m, tea.MouseWheelUp, paneTop-1); off.settings.selected != 7 {
			t.Errorf("a notch above the pane moved the selection to %d", off.settings.selected)
		}
	}
}

// Under a filter the pointer acts on the matching rows alone: a click names the shown row it lands
// on, and the wheel walks the matches, clamping at the first and the last MATCH rather than at the
// list's own ends.
func TestSettingsPointerActsOnTheFilteredRows(t *testing.T) {
	t.Parallel()
	filtered := func(t *testing.T) Model {
		t.Helper()
		m := settingsFrameModel(t, 80, 30, 8)
		for _, r := range "interf" {
			m = step(t, m, keyRune(r))
		}
		if m.settings.selected != 4 {
			t.Fatalf("selected = %d after filtering to the Interface section, want its first key (4)", m.settings.selected)
		}
		return m
	}
	t.Run("click", func(t *testing.T) {
		t.Parallel()
		m := filtered(t)
		if strings.Contains(strip(m.View().Content), "key-01") {
			t.Fatal("a key the filter hides is still on the frame")
		}
		x, y := frameCell(t, m, "key-06")

		m = step(t, m, leftClick(x, y))

		if m.settings.selected != 6 {
			t.Errorf("selected = %d, want the shown row the pointer was on (6)", m.settings.selected)
		}
	})
	t.Run("wheel", func(t *testing.T) {
		t.Parallel()
		m := filtered(t)
		_, y := frameCell(t, m, "key-04")
		wheel := func(m Model, button tea.MouseButton) Model {
			return step(t, m, tea.MouseWheelMsg{X: 10, Y: y, Button: button})
		}

		m = wheel(m, tea.MouseWheelDown)
		if m.settings.selected != 5 {
			t.Fatalf("selected = %d after one notch down, want the next match (5)", m.settings.selected)
		}
		m = wheel(wheel(m, tea.MouseWheelUp), tea.MouseWheelUp)
		if m.settings.selected != 4 {
			t.Fatalf("selected = %d after rolling past the top, want it clamped at the first match (4)", m.settings.selected)
		}
		for range 6 {
			m = wheel(m, tea.MouseWheelDown)
		}
		if m.settings.selected != 7 {
			t.Errorf("selected = %d after rolling past the end, want it clamped at the last match (7)", m.settings.selected)
		}
	})
}

// A filter that matches nothing leaves one faint row saying so, and a click on it takes nothing: it
// names no setting, so the selection, the step and the filter stay as they were, and the click arms
// no other surface's selection under the pane.
func TestSettingsClickOnTheZeroMatchRowTakesNothing(t *testing.T) {
	t.Parallel()
	m := settingsFrameModel(t, 80, 30, 8)
	for _, r := range "zzz" {
		m = step(t, m, keyRune(r))
	}
	before := m.settings.selected
	x, y := frameCell(t, m, `no setting matches "zzz"`)

	m = step(t, m, leftClick(x, y))

	if m.settings.kind != settingsKeyList || m.settings.selected != before || m.settings.filter.value() != "zzz" {
		t.Errorf("a click on the zero-match row left pane = %+v (filter %q); want it untouched", m.settings, m.settings.filter.value())
	}
	if m.sel.active || m.transcriptSel.active {
		t.Errorf("a click on the pane armed another surface's selection: %+v / %+v", m.sel, m.transcriptSel)
	}
}

// settingsTextEditModel is a model with the multi-line field OPEN over the given prose — the state the
// pointer tests below act in. The prose is the row's own, so what the field is seeded with is what the
// registry would have handed it.
func settingsTextEditModel(t *testing.T, prose string) Model {
	t.Helper()
	row := settingsTextRow()
	row.Text = prose
	m, _ := settingsEditModel(t, []SettingRow{row}, &settingsWriteLog{})
	m = step(t, m, keyEnter())
	if m.settings.kind != settingsTextEditor {
		t.Fatalf("pane = %+v, want the multi-line field open", m.settings)
	}
	return m
}

// A click in the multi-line field seats the caret at the glyph under the pointer, wherever in the prose
// that is (spec requirement 7 — the same mouse the prompt box has). The three cases are the three ways a
// painted line can differ from the value's own: a line of its own, a line the pane had to WRAP — where
// the break dropped a blank that is still in the value — and a line of two-cell glyphs, where a mapping
// that counted runes rather than display cells would land one glyph out.
func TestSettingsTextClickSeatsTheCaretInTheProse(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		prose   string
		want    string // the run the pointer is put on
		wantOff int    // the rune offset into the prose the caret must land at
		wrapped bool   // the clicked line is one the pane had to break
	}{
		{"a line of its own", "You are apogee.\nWork step by step.", "step by", 21, false},
		{"a wrapped continuation", "You are apogee.\n" + strings.Repeat("alpha ", 20) + "omega.", "omega.", 136, true},
		{"double-width glyphs", "You are apogee.\n日本語abc", "本", 17, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := settingsTextEditModel(t, c.prose)
			paint, ok := m.settingsFieldPaint()
			if !ok {
				t.Fatal("the field is not on the frame")
			}
			if wrapped := len(paint.place.blocks[1]) > 1; wrapped != c.wrapped {
				t.Fatalf("the prose's second line paints on %d rows, want wrapped = %v", len(paint.place.blocks[1]), c.wrapped)
			}
			x, y := frameCell(t, m, c.want)

			m = step(t, m, leftClick(x, y))

			if got := m.settings.editor.caretRune(); got != c.wantOff {
				t.Errorf("caret at rune %d, want %d (the %q the pointer was on)", got, c.wantOff, c.want)
			}
			if !m.settings.sel.active || m.settings.sel.anchorOff != c.wantOff || m.settings.sel.headOff != c.wantOff {
				t.Errorf("a bare click should arm a collapsed selection at %d, got %+v", c.wantOff, m.settings.sel)
			}
			if m.settings.editor.value() != c.prose {
				t.Errorf("the click changed the prose to %q", m.settings.editor.value())
			}
			if m.sel.active || m.transcriptSel.active {
				t.Errorf("a click on the field armed another surface's selection: %+v / %+v", m.sel, m.transcriptSel)
			}
		})
	}
}

// A drag in the multi-line field selects ACROSS its lines — the newline between them included, since
// that is what the value holds — the span is shaded on every line it covers, and the release copies
// exactly those runes.
func TestSettingsTextDragSelectsAcrossLines(t *testing.T) {
	t.Parallel()
	m := settingsTextEditModel(t, "You are apogee.\nWork step by step.")

	x, y := frameCell(t, m, "You are apogee.")
	m = step(t, m, leftClick(x, y))
	if m.settings.sel.anchorOff != 0 {
		t.Fatalf("anchor at %d, want the prose's first rune", m.settings.sel.anchorOff)
	}
	head, headY := frameCell(t, m, "step by")
	m = step(t, m, leftDrag(head, headY))

	const want = "You are apogee.\nWork "
	if got := selectionText(m.settings.editor.value(), m.settings.sel.anchorOff, m.settings.sel.headOff); got != want {
		t.Fatalf("selected text = %q, want %q", got, want)
	}
	if colorActive(m.th) {
		for _, line := range []string{"You are apogee.", "Work "} {
			if row := popupLineWith(t, m.renderSettings(), line); !strings.Contains(row, styleSGR(m.th.selection)) {
				t.Errorf("the dragged span is not shaded on the line holding %q: %q", line, row)
			}
		}
	}

	m, cmd := stepCmd(t, m, leftRelease(head, headY))
	if cmd == nil {
		t.Fatal("release of a non-empty selection should return a copy Cmd, got nil")
	}
	if flash := fmt.Sprintf("copied %d chars", len([]rune(want))); !strings.Contains(m.flash, flash) {
		t.Fatalf("flash = %q, want %q", m.flash, flash)
	}
}

// The two /settings fields share one pointer geometry (settingsFieldPaint), and this is its contract
// stated as one table: the cells a drag-selection is SHADED on are the cells the selected text is
// painted on, and a click on the first and the last of them seats the caret on the span's first and
// last runes. The caret glyph is drawn inside the painted text, so each field is walked with the span
// on both sides of it — the glyph standing just past the span and just before it — and with two-cell
// glyphs, where a mapping that counted runes rather than display cells would shade and seat one glyph
// out.
func TestSettingsFieldShadesTheCellsAClickSeats(t *testing.T) {
	t.Parallel()
	valueRow := func(t *testing.T, value string) Model {
		t.Helper()
		row := settingsStringRow()
		row.Value = value
		m, _ := settingsEditModel(t, []SettingRow{row}, &settingsWriteLog{})
		return step(t, m, keyEnter())
	}
	fields := []struct {
		name string
		open func(t *testing.T, value string) Model
	}{
		{"value row", valueRow},
		{"multi-line", settingsTextEditModel},
	}
	texts := []struct {
		name   string
		value  string
		lo, hi int // the selected span, in runes of the value
	}{
		{"ascii", "http://box:1111", 7, 10},
		{"double-width", "日本語abc", 1, 3},
		{"ascii on a second line", "You are apogee.\nWork step by step.", 21, 25},
		{"double-width on a second line", "You are apogee.\n日本語abc", 17, 19},
	}
	sides := []struct {
		name    string
		caretLo bool // the caret stands at the span's start (a right-to-left drag) rather than its end
	}{
		{"span before caret", false},
		{"span after caret", true},
	}
	for _, f := range fields {
		for _, tx := range texts {
			if f.name == "value row" && strings.Contains(tx.value, "\n") {
				continue // the value row is one line: a paste's newline folds (lineEditor.flattenLine)
			}
			for _, side := range sides {
				t.Run(f.name+"/"+tx.name+"/"+side.name, func(t *testing.T) {
					t.Parallel()
					m := f.open(t, tx.value)
					anchor, head := tx.lo, tx.hi
					if side.caretLo {
						anchor, head = tx.hi, tx.lo
					}
					m.settings.editor.edit(func(e *lineEditor) tea.Cmd {
						e.caretToRune(head)
						return nil
					})
					m.settings.sel = fieldSel{active: true, anchorOff: anchor, headOff: head}
					selected := string([]rune(tx.value)[tx.lo:tx.hi])
					x, y := frameCell(t, m, selected)
					paint, ok := m.settingsFieldPaint()
					if !ok {
						t.Fatal("the field is not on the frame")
					}

					shades := m.settingsFieldShades(paint)

					want := []fieldShade{{y: y, x0: x, x1: x + m.th.measure.Width(selected)}}
					if !reflect.DeepEqual(shades, want) {
						t.Fatalf("shaded %+v, want %+v — the cells %q is painted on", shades, want, selected)
					}
					for _, aim := range []struct {
						x, off int
					}{{want[0].x0, tx.lo}, {want[0].x1 - 1, tx.hi - 1}} {
						clicked := step(t, m, leftClick(aim.x, y))
						if got := clicked.settings.editor.caretRune(); got != aim.off {
							t.Errorf("a click on shaded column %d seated the caret at rune %d, want %d", aim.x, got, aim.off)
						}
					}
				})
			}
		}
	}
}

// The wheel walks the multi-line field one prose line per notch — the caret is what its scroll window
// follows, so moving the caret IS the scroll — and clamps at the first and last lines, where a wheel
// must not roll round. A notch above the pane is still the transcript's.
func TestSettingsTextWheelWalksTheProse(t *testing.T) {
	t.Parallel()
	lines := make([]string, 12)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%02d", i)
	}
	m := settingsTextEditModel(t, strings.Join(lines, "\n"))
	if got := m.settings.editor.caretLine(); got != len(lines)-1 {
		t.Fatalf("the field opened with the caret on line %d, want the last (%d)", got, len(lines)-1)
	}
	paneTop, _, ok := m.settingsPaneRect()
	if !ok {
		t.Fatal("the pane is not on the frame")
	}
	wheel := func(m Model, button tea.MouseButton, y int) Model {
		return step(t, m, tea.MouseWheelMsg{X: 10, Y: y, Button: button})
	}
	inside := paneTop + 1

	m = wheel(m, tea.MouseWheelUp, inside)
	if got := m.settings.editor.caretLine(); got != len(lines)-2 {
		t.Fatalf("caret on line %d after one notch up, want %d", got, len(lines)-2)
	}
	for range len(lines) + 4 {
		m = wheel(m, tea.MouseWheelUp, inside)
	}
	if got := m.settings.editor.caretLine(); got != 0 {
		t.Fatalf("caret on line %d after rolling past the top, want it clamped at 0", got)
	}
	for range len(lines) + 4 {
		m = wheel(m, tea.MouseWheelDown, inside)
	}
	if got := m.settings.editor.caretLine(); got != len(lines)-1 {
		t.Fatalf("caret on line %d after rolling past the end, want it clamped at %d", got, len(lines)-1)
	}
	if m.settings.editor.value() != strings.Join(lines, "\n") {
		t.Errorf("the wheel changed the prose to %q", m.settings.editor.value())
	}
	if paneTop > 0 {
		above := wheel(m, tea.MouseWheelUp, paneTop-1)
		if got := above.settings.editor.caretLine(); got != len(lines)-1 {
			t.Errorf("a notch above the pane moved the caret to line %d", got)
		}
	}
}

// The transcript above a short pane keeps its drag while the pane's edit field holds a highlight of its
// own — the pane claims only its OWN rows, in BOTH directions. The direction this guards is the one a
// live selection makes silent: a settings span left armed answers every motion and every release from
// then on, so a click the pane did not claim has to drop it, exactly as the transcript's and the
// prompt's are dropped when another surface takes a click. Without that, a drag over the conversation
// moves nothing and its release copies the field's stale runes.
func TestTranscriptDragOutlivesASettingsHighlight(t *testing.T) {
	t.Parallel()
	m := settingsFrameModel(t, 80, 30, 8)
	m = step(t, m, keyEnter()) // the buffer opens on key-00, seeded with its value

	// A real, non-empty highlight in the field — the state that used to swallow everything after it.
	fieldX, fieldY := frameCell(t, m, "value-00")
	m = step(t, m, leftClick(fieldX, fieldY))
	m = step(t, m, leftDrag(fieldX+4, fieldY))
	if !m.settings.sel.active || m.settings.sel.anchorOff == m.settings.sel.headOff {
		t.Fatalf("the field holds no drag-selection to guard against: %+v", m.settings.sel)
	}

	row := m.transcriptRows() - 1 // the last conversation row, immediately above the pane
	if _, _, ok := m.pointTranscriptRow(0, row); !ok {
		t.Fatalf("row %d is not a transcript row on this frame", row)
	}

	m = step(t, m, leftClick(2, row))
	if m.settings.sel.active {
		t.Fatalf("a click the pane did not claim left its highlight armed: %+v", m.settings.sel)
	}
	m = step(t, m, leftDrag(20, row))
	if !m.transcriptSel.active || m.transcriptSel.head.col != 20 {
		t.Fatalf("transcript selection = %+v, want its head at the dragged cell (col 20)", m.transcriptSel)
	}

	want := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
	if len([]rune(want)) <= 4 {
		t.Fatalf("the transcript span is %q, too short to tell from the field's stale one", want)
	}
	m, cmd := stepCmd(t, m, leftRelease(20, row))
	if cmd == nil {
		t.Fatal("release of a non-empty transcript selection should return a copy Cmd, got nil")
	}
	if flash := fmt.Sprintf("copied %d chars", len([]rune(want))); !strings.Contains(m.flash, flash) {
		t.Fatalf("flash = %q, want %q — the transcript's own span, not the field's", m.flash, flash)
	}
}

// modelWithSuperGroup builds a ready idle model holding one user prompt and four calls in two runs
// of different labels — two reads, then two Runs each carrying output — which is exactly what the
// transcript folds into an umbrella (toolSuperGroup). The Runs carry bodies so their members have
// something to reveal and therefore states of their own. The start-up box is dropped so the block
// sits high enough to be aimed at.
func modelWithSuperGroup(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser("read the files, then check the build", nil)
	readCall(&m.transcript, "c1", "a.go", 1, 5, 0)
	readCall(&m.transcript, "c2", "b.go", 1, 9, 0)
	runCall(&m.transcript, "c3", "go build ./...", "ok\nbuilt", 0)
	runCall(&m.transcript, "c4", "go test ./...", "ok\nPASS", 0)
	m.refreshViewport()
	return m
}

// typeRowLine is the content line the run headed by entry head is listed on inside its umbrella,
// read off the marks the painter made — the same accounting the mouse resolves against.
func typeRowLine(t *testing.T, m Model, head int) int {
	t.Helper()
	for i, target := range m.lineTargets {
		if target.kind == targetType && target.entry == head {
			return i
		}
	}
	t.Fatalf("no rendered row is marked as the type row of entry %d:\n%s", head, strings.Join(m.lines, "\n"))
	return -1
}

// isUmbrellaHeaderLine reports whether a rendered transcript line reads as an umbrella's header by
// the shape its Group summary always wears, whatever words it says: the block's star (or the blank
// cell holding its column while it blinks) at the row's start, then the summary, then the leader's
// dots running straight to the fold's ▶/▼ — no outcome slot between them, which is what sets the
// header apart from a lone call's leader row, and a word straight after that cell rather than a
// branch marker, which is what sets it apart from a type row.
func isUmbrellaHeaderLine(line string) bool {
	text := strings.TrimRight(collapseLeader(strip(line)), " ")
	words, ok := strings.CutPrefix(text, defaultGlyphs.assistant+" ")
	if !ok {
		words, ok = strings.CutPrefix(text, "  ")
	}
	if first, _ := utf8.DecodeRuneInString(words); !ok || !unicode.IsLetter(first) {
		return false
	}
	edge := defaultGlyphs.leaderDot + strings.Repeat(" ", groupIndicatorGap)
	return strings.HasSuffix(text, edge+defaultGlyphs.collapsed) || strings.HasSuffix(text, edge+glyphExpanded)
}

// umbrellaHeaderLine is the content line the umbrella's own header paints on, found by its TEXT
// rather than by its mark, so a test that goes on to assert the mark (targetUmbrella, on every
// umbrella's header) is not reading its answer off the thing it asserts.
func umbrellaHeaderLine(t *testing.T, m Model) int {
	t.Helper()
	for i, line := range m.lines {
		if isUmbrellaHeaderLine(line) {
			return i
		}
	}
	t.Fatalf("the transcript paints no umbrella header:\n%s", strings.Join(m.lines, "\n"))
	return -1
}

// TestSuperGroupClickTogglesEachLevel is the umbrella's whole interaction (design call 6, and
// design call 9 as the ratified fold of plan "2026-09-18 - 01" superseded it): the deepest element
// under the pointer wins, so a click on a type row opens that RUN to its member rows and a click on
// a member opens that CALL to its body, each leaving the other level alone; and a click on the
// umbrella header folds the whole umbrella to its header line — over whatever its children hold,
// which is there again on the reopen — and back.
func TestSuperGroupClickTogglesEachLevel(t *testing.T) {
	t.Parallel()
	// entries[0] is the prompt, so the two reads are entries 1..2 and the two Runs 3..4: one umbrella
	// of two runs, headed at 1 and 3.
	const readRun, runRun = 1, 3

	clickLine := func(t *testing.T, m Model, line int) Model {
		t.Helper()
		return clickCell(t, m, 4, screenRow(t, m, line))
	}

	t.Run("a click on a type row lists the calls behind it", func(t *testing.T) {
		t.Parallel()
		m := modelWithSuperGroup(t)
		m = clickLine(t, m, typeRowLine(t, m, readRun))
		if !m.transcript.entries[readRun].typeExpanded {
			t.Fatal("a click on the Read type row did not open it")
		}
		if m.transcript.entries[runRun].typeExpanded {
			t.Error("opening one type row opened the other as well")
		}
		body := strings.Join(m.lines, "\n")
		for _, want := range []string{"a.go", "b.go"} {
			if !strings.Contains(body, want) {
				t.Errorf("the open run never listed %q:\n%s", want, body)
			}
		}
		if m = clickLine(t, m, typeRowLine(t, m, readRun)); m.transcript.entries[readRun].typeExpanded {
			t.Error("a second click on the type row did not close it again")
		}
	})

	t.Run("a click on a member row opens that call alone", func(t *testing.T) {
		t.Parallel()
		m := modelWithSuperGroup(t)
		m = clickLine(t, m, typeRowLine(t, m, runRun))
		m = clickLine(t, m, memberRows(t, m, runRun)[0])
		if !m.transcript.entries[runRun].expanded {
			t.Fatal("a click on the member row did not open the call")
		}
		if m.transcript.entries[runRun+1].expanded {
			t.Error("opening one member opened its sibling as well")
		}
		if !m.transcript.entries[runRun].typeExpanded {
			t.Error("opening a member closed the type row it sits under")
		}
		if body := strings.Join(m.lines, "\n"); !strings.Contains(body, "built") {
			t.Errorf("the open member's body never reached the viewport:\n%s", body)
		}
	})

	t.Run("the header folds the umbrella over its open children and reopens it", func(t *testing.T) {
		t.Parallel()
		m := modelWithSuperGroup(t)
		m = clickLine(t, m, typeRowLine(t, m, readRun))
		m = clickLine(t, m, typeRowLine(t, m, runRun))
		m = clickLine(t, m, memberRows(t, m, runRun)[0])
		openState := make([]entry, len(m.transcript.entries))
		copy(openState, m.transcript.entries)

		m = clickLine(t, m, umbrellaHeaderLine(t, m))
		if got, want := umbrellaHeaders(t, m), []string{umbrellaHeaderRow("Read 2 files, ran 2 commands", defaultGlyphs.collapsed)}; !reflect.DeepEqual(got, want) {
			t.Fatalf("after the header click the headers are %q, want the folded %q", got, want)
		}
		// The fold hides every row but the header: no type row and no member is left to click.
		for i, target := range m.lineTargets {
			if target.kind == targetType || target.kind == targetHeader {
				t.Errorf("line %d is still marked %v under the fold: %q", i, target.kind, strip(m.lines[i]))
			}
		}
		for i, e := range m.transcript.entries {
			if e.expanded != openState[i].expanded || e.typeExpanded != openState[i].typeExpanded {
				t.Errorf("entry %d changed under the fold (expanded=%v, type=%v); a fold hides state, it does not reset it",
					i, e.expanded, e.typeExpanded)
			}
		}

		m = clickLine(t, m, umbrellaHeaderLine(t, m))
		body := strings.Join(m.lines, "\n")
		for _, want := range []string{"a.go", "b.go", "built"} {
			if !strings.Contains(body, want) {
				t.Errorf("the reopened umbrella does not paint %q its open children held:\n%s", want, body)
			}
		}
	})

	t.Run("the shut header is a fold target too", func(t *testing.T) {
		t.Parallel()
		m := modelWithSuperGroup(t)
		header := umbrellaHeaderLine(t, m)
		if kind := m.lineTargets[header].kind; kind != targetUmbrella {
			t.Errorf("the header of a shut umbrella is marked %v, want targetUmbrella", kind)
		}
		before := len(m.lines)
		m = clickLine(t, m, header)
		if !m.transcript.blockFolded(readRun) {
			t.Fatal("a click on the shut umbrella's header did not fold it; every umbrella folds")
		}
		if got, want := umbrellaHeaders(t, m), []string{umbrellaHeaderRow("Read 2 files, ran 2 commands", defaultGlyphs.collapsed)}; !reflect.DeepEqual(got, want) {
			t.Errorf("headers = %q, want the folded %q", got, want)
		}
		if len(m.lines) >= before {
			t.Errorf("the fold left %d lines where the open umbrella had %d; its type rows should be gone", len(m.lines), before)
		}
	})
}

// modelWithLargeUmbrellas builds a ready idle model over opts holding TWO umbrellas of
// modelWithSuperGroup's shape — two reads then two Runs — with a prompt between them so they never
// join, under a threshold of one type row: both stand at rest over two type rows, so both are LARGE
// (transcript.umbrellaIsLarge), the one shape the shared fold applies to. The heads are entries 1
// and 6, the prompts 0 and 5.
func modelWithLargeUmbrellas(t *testing.T, opts Options) Model {
	t.Helper()
	opts.UI.ToolsFoldOver = 1
	m := newTestModelEng(t, &fakeEngine{}, opts)
	m.transcript.reset()
	for _, batch := range []string{"first", "second"} {
		m.transcript.addUser("read the files, then check the build — "+batch, nil)
		readCall(&m.transcript, batch+"-r1", "a.go", 1, 5, 0)
		readCall(&m.transcript, batch+"-r2", "b.go", 1, 9, 0)
		runCall(&m.transcript, batch+"-t1", "go build ./...", "ok\nbuilt", 0)
		runCall(&m.transcript, batch+"-t2", "go test ./...", "ok\nPASS", 0)
	}
	m.refreshViewport()
	return m
}

// umbrellaHeaders is the stripped text of every umbrella header line on screen, in order, its
// leader collapsed to one dot (umbrellaHeaderRow) — the glyph at the row's edge is what a large
// umbrella's fold is read off.
func umbrellaHeaders(t *testing.T, m Model) []string {
	t.Helper()
	var headers []string
	for _, line := range m.lines {
		if isUmbrellaHeaderLine(line) {
			headers = append(headers, strings.TrimSpace(collapseLeader(strip(line))))
		}
	}
	if len(headers) == 0 {
		t.Fatalf("the transcript paints no umbrella header:\n%s", strings.Join(m.lines, "\n"))
	}
	return headers
}

// umbrellaHeaderLineOf is the content line the umbrella headed by entry head paints its header on,
// read off the marks the painter made: a LARGE umbrella's header is marked whether or not a child
// is open, since the click there has a fold to move.
func umbrellaHeaderLineOf(t *testing.T, m Model, head int) int {
	t.Helper()
	for i, target := range m.lineTargets {
		if target.kind == targetUmbrella && target.entry == head {
			return i
		}
	}
	t.Fatalf("no rendered row is marked as the umbrella header of entry %d:\n%s", head, strings.Join(m.lines, "\n"))
	return -1
}

// TestLargeUmbrellasShareOneFold is the large umbrella's interaction (the ratified "Folded paint"
// call of plan "2026-09-17 - 01"): a click on the header of any large umbrella — or ⏎ at the block
// cursor on one — flips the ONE fold every large umbrella shares, the next frame paints them all so
// through the cached paint path, and the flip is written back through the settings seam as
// `ui.tools-open`, once per toggle, with NO note in the transcript on success and the `/settings`
// row journaled like a pane edit. A nil seam flips with no write at all; a refused write warns
// once and the flip stands.
func TestLargeUmbrellasShareOneFold(t *testing.T) {
	t.Parallel()
	const firstHead, secondHead = 1, 6
	folded := []string{umbrellaHeaderRow("Read 2 files, ran 2 commands", defaultGlyphs.collapsed), umbrellaHeaderRow("Read 2 files, ran 2 commands", defaultGlyphs.collapsed)}
	open := []string{umbrellaHeaderRow("Read 2 files, ran 2 commands", glyphExpanded), umbrellaHeaderRow("Read 2 files, ran 2 commands", glyphExpanded)}

	t.Run("a gesture on any header flips them all and writes the key back", func(t *testing.T) {
		t.Parallel()

		log := &settingsWriteLog{}
		opts := testOpts
		opts.Settings = fakeSettingsHost{write: log.write}
		m := modelWithLargeUmbrellas(t, opts)
		if got := umbrellaHeaders(t, m); !reflect.DeepEqual(got, folded) {
			t.Fatalf("setup: headers = %q, want both folded %q — the key's default is the auto-fold", got, folded)
		}
		entries := len(m.transcript.entries)

		m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, secondHead)))

		if got := umbrellaHeaders(t, m); !reflect.DeepEqual(got, open) {
			t.Errorf("after the click on the second header the next frame paints %q, want both open %q — the fold is shared", got, open)
		}
		for _, head := range []int{firstHead, secondHead} {
			typeRowLine(t, m, head) // both umbrellas list their type rows again
		}
		if !m.opts.UI.ToolsOpen || !m.transcript.toolsOpen {
			t.Errorf("opts.UI.ToolsOpen = %v, transcript.toolsOpen = %v after the open; want both true", m.opts.UI.ToolsOpen, m.transcript.toolsOpen)
		}
		if want := []settingEdit{{path: "ui.tools-open", value: "true"}}; !reflect.DeepEqual(log.writes, want) {
			t.Errorf("writes = %+v, want exactly %+v", log.writes, want)
		}
		if got := len(m.transcript.entries); got != entries {
			t.Errorf("the transcript grew from %d to %d entries on a landed write; a fold says nothing on success", entries, got)
		}

		// The block cursor's ⏎ arrives through the same toggle: walk it up to the first header.
		m = step(t, m, keyAltUp())
		for m.lineTargets[m.cursor.line].kind != targetUmbrella || m.lineTargets[m.cursor.line].entry != firstHead {
			if m.cursor.line == 0 {
				t.Fatal("the block cursor never reached the first umbrella's header")
			}
			m = step(t, m, keyAltUp())
		}
		m = step(t, m, keyEnter())

		if got := umbrellaHeaders(t, m); !reflect.DeepEqual(got, folded) {
			t.Errorf("after ⏎ on the first header the next frame paints %q, want both folded %q", got, folded)
		}
		if m.opts.UI.ToolsOpen {
			t.Error("opts.UI.ToolsOpen is still true after the fold")
		}
		if want := []settingEdit{{path: "ui.tools-open", value: "true"}, {path: "ui.tools-open", value: "false"}}; !reflect.DeepEqual(log.writes, want) {
			t.Errorf("writes = %+v, want exactly %+v", log.writes, want)
		}
		if got := len(m.transcript.entries); got != entries {
			t.Errorf("the transcript grew from %d to %d entries across two landed writes; want no note", entries, got)
		}
		row := SettingRow{Path: "ui.tools-open", Section: "Interface", Kind: SettingBool, Value: "false", Default: "false", Editable: true}
		if got, want := m.settingsValueCell(row), "false"+settingsEditMarker; got != want {
			t.Errorf("the /settings value cell = %q, want %q — the toggle is journaled like a pane edit", got, want)
		}
	})

	t.Run("child type-row state survives underneath the fold", func(t *testing.T) {
		t.Parallel()

		m := modelWithLargeUmbrellas(t, testOpts)
		m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, firstHead))) // opens both
		m = clickCell(t, m, 4, screenRow(t, m, typeRowLine(t, m, firstHead)))          // lists the reads
		if !m.transcript.entries[firstHead].typeExpanded {
			t.Fatal("setup: the Read type row did not open")
		}

		m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, firstHead))) // folds both
		if !m.transcript.entries[firstHead].typeExpanded {
			t.Error("the fold closed the type row beneath it; a fold hides state, it does not reset it")
		}
		if got := umbrellaHeaders(t, m); !reflect.DeepEqual(got, folded) {
			t.Fatalf("headers = %q, want both folded %q", got, folded)
		}
		m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, secondHead))) // opens both
		if !strings.Contains(strings.Join(m.lines, "\n"), "a.go") {
			t.Errorf("the reopened umbrella does not list the reads its open type row held:\n%s", strings.Join(m.lines, "\n"))
		}
	})

	t.Run("a nil settings host flips and writes nothing", func(t *testing.T) {
		t.Parallel()

		m := modelWithLargeUmbrellas(t, testOpts) // testOpts wires no SettingsHost
		entries := len(m.transcript.entries)

		m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, firstHead)))

		if got := umbrellaHeaders(t, m); !reflect.DeepEqual(got, open) || !m.opts.UI.ToolsOpen {
			t.Errorf("headers = %q, opts.UI.ToolsOpen = %v; the fold did not flip under a nil seam", got, m.opts.UI.ToolsOpen)
		}
		if got := len(m.transcript.entries); got != entries {
			t.Errorf("the transcript grew from %d to %d entries under a nil seam; want no note", entries, got)
		}
		if len(m.settingEdits) != 0 {
			t.Errorf("edits = %+v, want none journaled: nothing was written", m.settingEdits)
		}
	})

	// The fold is the umbrella's by its SIZE alone, so it moves while the Turn is still running and
	// a call inside the umbrella is still open — the header paints live, star and count, and folds
	// all the same — where the shipped rest gate left such an umbrella open with no toggle at all.
	t.Run("while the Turn runs, with a call open in the umbrella", func(t *testing.T) {
		t.Parallel()

		log := &settingsWriteLog{}
		opts := testOpts
		opts.Settings = fakeSettingsHost{write: log.write}
		opts.UI.ToolsFoldOver = 1
		m := newTestModelEng(t, &fakeEngine{}, opts)
		m.input.SetValue("read the files, then check the build")
		m = step(t, m, keyEnter()) // submit: the Turn is running from here on
		if m.state != stateRunning {
			t.Fatalf("setup: state = %v after a submit, want running", m.state)
		}
		m.transcript.reset()
		m.transcript.addUser("read the files, then check the build", nil)
		readCall(&m.transcript, "r1", "a.go", 1, 5, 0)
		readCall(&m.transcript, "r2", "b.go", 1, 9, 0)
		runCall(&m.transcript, "t1", "go build ./...", "ok\nbuilt", 0)
		openCall(&m, "t2", "go test ./...") // still waiting for its result: the umbrella is live
		m.refreshViewport()
		const head = 1
		if got := umbrellaHeaders(t, m); len(got) != 1 || !strings.HasSuffix(got[0], "Read 2 files, running 2 commands ⋯ "+defaultGlyphs.collapsed) {
			t.Fatalf("setup: headers = %q, want one folded live header ending in %q", got, "Read 2 files, running 2 commands ⋯ "+defaultGlyphs.collapsed)
		}
		if !m.transcript.umbrellaIsLarge(head) {
			t.Fatal("setup: the live umbrella is not large; its size alone decides")
		}

		m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, head)))

		if got := umbrellaHeaders(t, m); len(got) != 1 || !strings.HasSuffix(got[0], "Read 2 files, running 2 commands ⋯ "+glyphExpanded) {
			t.Errorf("after the click the header is %q, want it open, ending in %q", got, glyphExpanded)
		}
		typeRowLine(t, m, head) // the type rows are listed again
		if !m.opts.UI.ToolsOpen || !m.transcript.toolsOpen {
			t.Errorf("opts.UI.ToolsOpen = %v, transcript.toolsOpen = %v; the live umbrella did not flip the shared fold", m.opts.UI.ToolsOpen, m.transcript.toolsOpen)
		}
		if want := []settingEdit{{path: "ui.tools-open", value: "true"}}; !reflect.DeepEqual(log.writes, want) {
			t.Errorf("writes = %+v, want exactly %+v", log.writes, want)
		}
		if m.state != stateRunning {
			t.Errorf("state = %v after the toggle, want the Turn still running", m.state)
		}
	})

	// The same fold reaches an umbrella INSIDE a sub-agent's run view — the one place a large
	// umbrella ordinarily forms — and its toggle there is the same shared flip, written back.
	t.Run("inside a run view", func(t *testing.T) {
		t.Parallel()

		log := &settingsWriteLog{}
		opts := testOpts
		opts.Settings = fakeSettingsHost{write: log.write}
		m := modelWithRunUmbrella(t, opts)
		const head = 2
		m = enterOnLastBlock(t, m)
		if got := m.viewedRun().spawn; got != "s1" {
			t.Fatalf("setup: ⏎ on the delegation opened run %q; want its view", got)
		}
		if got, want := umbrellaHeaders(t, m), []string{umbrellaHeaderRow("Read 2 files, ran 2 commands", defaultGlyphs.collapsed)}; !reflect.DeepEqual(got, want) {
			t.Fatalf("setup: the view paints headers %q, want the folded %q", got, want)
		}

		m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, head)))

		if got, want := umbrellaHeaders(t, m), []string{umbrellaHeaderRow("Read 2 files, ran 2 commands", glyphExpanded)}; !reflect.DeepEqual(got, want) {
			t.Errorf("after the click the view paints %q, want the open %q", got, want)
		}
		typeRowLine(t, m, head)
		if !m.opts.UI.ToolsOpen {
			t.Error("opts.UI.ToolsOpen is still false after the click inside the view")
		}
		if want := []settingEdit{{path: "ui.tools-open", value: "true"}}; !reflect.DeepEqual(log.writes, want) {
			t.Errorf("writes = %+v, want exactly %+v", log.writes, want)
		}
		if !m.inRunView() {
			t.Error("the toggle left the run view; a fold is not the way back up")
		}

		// ⏎ at the block cursor folds it back from inside the view too.
		m = step(t, m, keyAltUp())
		for m.lineTargets[m.cursor.line].kind != targetUmbrella || m.lineTargets[m.cursor.line].entry != head {
			if m.cursor.line == 0 {
				t.Fatal("the block cursor never reached the umbrella's header inside the view")
			}
			m = step(t, m, keyAltUp())
		}
		m = step(t, m, keyEnter())

		if got, want := umbrellaHeaders(t, m), []string{umbrellaHeaderRow("Read 2 files, ran 2 commands", defaultGlyphs.collapsed)}; !reflect.DeepEqual(got, want) {
			t.Errorf("after ⏎ on the header the view paints %q, want the folded %q", got, want)
		}
		if want := []settingEdit{{path: "ui.tools-open", value: "true"}, {path: "ui.tools-open", value: "false"}}; !reflect.DeepEqual(log.writes, want) {
			t.Errorf("writes = %+v, want exactly %+v", log.writes, want)
		}
	})

	t.Run("a failed write warns once and the flip stands", func(t *testing.T) {
		t.Parallel()

		log := &settingsWriteLog{err: errors.New("config.yaml: permission denied")}
		opts := testOpts
		opts.Settings = fakeSettingsHost{write: log.write}
		m := modelWithLargeUmbrellas(t, opts)

		m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, firstHead)))

		if got := umbrellaHeaders(t, m); !reflect.DeepEqual(got, open) || !m.opts.UI.ToolsOpen {
			t.Errorf("headers = %q, opts.UI.ToolsOpen = %v; the refused write unwound the flip", got, m.opts.UI.ToolsOpen)
		}
		var warnings []string
		for _, e := range m.transcript.entries {
			if e.kind == entryError {
				warnings = append(warnings, e.text)
			}
		}
		if want := []string{"tools-open: not saved: config.yaml: permission denied"}; !reflect.DeepEqual(warnings, want) {
			t.Errorf("transcript warnings = %q, want exactly %q", warnings, want)
		}
		if len(m.settingEdits) != 0 {
			t.Errorf("edits = %+v, want none journaled: the file is unchanged", m.settingEdits)
		}
	})
}

// modelWithMixedUmbrellas builds a ready idle model over opts holding two SMALL umbrellas and one
// LARGE one under a threshold of one type row, a prompt between each so they never join: two reads
// (one type row, head 1), two Runs (one type row, head 4), then modelWithSuperGroup's reads-and-Runs
// shape (two type rows, head 7) — the one that is large (transcript.umbrellaIsLarge). The prompts
// are entries 0, 3 and 6.
func modelWithMixedUmbrellas(t *testing.T, opts Options) Model {
	t.Helper()
	opts.UI.ToolsFoldOver = 1
	m := newTestModelEng(t, &fakeEngine{}, opts)
	m.transcript.reset()
	m.transcript.addUser("read the files", nil)
	readCall(&m.transcript, "a-r1", "a.go", 1, 5, 0)
	readCall(&m.transcript, "a-r2", "b.go", 1, 9, 0)
	m.transcript.addUser("check the build", nil)
	runCall(&m.transcript, "b-t1", "go build ./...", "ok\nbuilt", 0)
	runCall(&m.transcript, "b-t2", "go test ./...", "ok\nPASS", 0)
	m.transcript.addUser("read the files, then check the build", nil)
	readCall(&m.transcript, "c-r1", "a.go", 1, 5, 0)
	readCall(&m.transcript, "c-r2", "b.go", 1, 9, 0)
	runCall(&m.transcript, "c-t1", "go build ./...", "ok\nbuilt", 0)
	runCall(&m.transcript, "c-t2", "go test ./...", "ok\nPASS", 0)
	m.refreshViewport()
	return m
}

// TestSmallUmbrellaHeaderFoldsItselfOnly is the small umbrella's fold: an umbrella with no more type
// rows than the threshold folds to its header line on a click there like any other, but on its OWN
// head flag (transcript.setBlockFolded) — so the fold moves that umbrella alone, leaves the
// shared preference and every other umbrella where they stood, writes nothing to the settings seam
// and journals nothing, and hides the children opened beneath it without resetting them: they paint
// again on the reopen.
func TestSmallUmbrellaHeaderFoldsItselfOnly(t *testing.T) {
	t.Parallel()
	const readsHead, runsHead, largeHead = 1, 4, 7

	log := &settingsWriteLog{}
	opts := testOpts
	opts.Settings = fakeSettingsHost{write: log.write}
	m := modelWithMixedUmbrellas(t, opts)
	start := []string{
		umbrellaHeaderRow("Read 2 files", glyphExpanded),
		umbrellaHeaderRow("Ran 2 commands", glyphExpanded),
		umbrellaHeaderRow("Read 2 files, ran 2 commands", defaultGlyphs.collapsed),
	}
	if got := umbrellaHeaders(t, m); !reflect.DeepEqual(got, start) {
		t.Fatalf("setup: headers = %q, want two open small ones over a folded large one %q", got, start)
	}
	m = clickCell(t, m, 4, screenRow(t, m, typeRowLine(t, m, runsHead)))
	m = clickCell(t, m, 4, screenRow(t, m, memberRows(t, m, runsHead)[0]))
	if !m.transcript.entries[runsHead].typeExpanded || !m.transcript.entries[runsHead].expanded {
		t.Fatal("setup: the Runs type row and its first member did not open")
	}

	m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, runsHead)))

	folded := []string{start[0], umbrellaHeaderRow("Ran 2 commands", defaultGlyphs.collapsed), start[2]}
	if got := umbrellaHeaders(t, m); !reflect.DeepEqual(got, folded) {
		t.Errorf("after the click on the Runs header the headers are %q, want that one alone folded %q", got, folded)
	}
	if m.transcript.blockFolded(readsHead) || !m.transcript.blockFolded(runsHead) || !m.transcript.blockFolded(largeHead) {
		t.Errorf("folded: reads=%v runs=%v large=%v; want only the clicked small umbrella to move (the large one stays under the shut preference)",
			m.transcript.blockFolded(readsHead), m.transcript.blockFolded(runsHead), m.transcript.blockFolded(largeHead))
	}
	if m.opts.UI.ToolsOpen || m.transcript.toolsOpen {
		t.Error("a small umbrella's header moved the shared fold; only a large one's does")
	}
	if len(log.writes) != 0 || len(m.settingEdits) != 0 {
		t.Errorf("writes = %+v, edits = %+v; want nothing written or journaled for a small umbrella", log.writes, m.settingEdits)
	}
	if !m.transcript.entries[runsHead].typeExpanded || !m.transcript.entries[runsHead].expanded {
		t.Error("the fold closed the type row or the member beneath it; a fold hides state, it does not reset it")
	}
	if body := strings.Join(m.lines, "\n"); strings.Contains(body, "built") {
		t.Errorf("the folded umbrella still paints its open member's body:\n%s", body)
	}

	m = clickCell(t, m, 4, screenRow(t, m, umbrellaHeaderLineOf(t, m, runsHead)))

	if got := umbrellaHeaders(t, m); !reflect.DeepEqual(got, start) {
		t.Errorf("after the reopen the headers are %q, want %q", got, start)
	}
	if body := strings.Join(m.lines, "\n"); !strings.Contains(body, "built") {
		t.Errorf("the reopened umbrella does not paint the member it held open:\n%s", body)
	}
	if len(log.writes) != 0 {
		t.Errorf("writes = %+v after the reopen; a small umbrella's fold is never persisted", log.writes)
	}
}

// modelWithSubAgentGroup builds a ready idle model whose scrollback holds a fan-out of three
// delegations, each with one nested read behind it — the shape the folded "✦ Sub-agents (3)" list is
// derived from (subAgentGroup). The delegations stand at entries 1, 3 and 5, the prompt at 0.
func modelWithSubAgentGroup(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t) // 80x24
	m.transcript.reset()
	m.transcript.addUser("survey the repo three ways", nil)
	for _, d := range [][3]string{
		{"s1", "survey", "a.go"},
		{"s2", "build", "b.go"},
		{"s3", "check", "c.go"},
	} {
		subAgentCall(&m.transcript, d[0], d[1], 0)
		readCall(&m.transcript, "r"+d[0], d[2], 1, 5, 1)
		subAgentReport(&m.transcript, d[0], "all clear", 0)
	}
	m.refreshViewport()
	return m
}

// modelWithTwoGroups builds a ready idle model whose scrollback holds a fan-out of two delegations
// (heads 1 and 3, each with a nested read behind it), a note, and two adjacent skill fetches (heads
// 6 and 7) — a Sub-agents group and a Skill group, each with a header fold of its own.
func modelWithTwoGroups(t *testing.T, opts Options) Model {
	t.Helper()
	m := newTestModelEng(t, &fakeEngine{}, opts)
	m.transcript.reset()
	m.transcript.addUser("survey and tidy", nil)
	for _, d := range [][3]string{{"s1", "survey", "a.go"}, {"s2", "build", "b.go"}} {
		subAgentCall(&m.transcript, d[0], d[1], 0)
		readCall(&m.transcript, "r"+d[0], d[2], 1, 5, 1)
		subAgentReport(&m.transcript, d[0], "all clear", 0)
	}
	m.transcript.addNote("saved")
	skillFetch(&m.transcript, "k1", "format Go", "<skill: Coding Standards>\nUse gofmt.\n</skill>\n")
	skillFetch(&m.transcript, "k2", "cut a release", "<skill: Brew Release>\nTag it.\n</skill>\n")
	m.refreshViewport()
	return m
}

// TestGroupHeaderFoldsItsGroupAlone pins the group header's fold as a reader reaches it: a click or
// ⏎ on one group's header folds that group alone on its head's session-only flag and writes nothing
// to the settings seam; the block cursor stands on the header as a stop of its own while a member
// row still answers ^x's run question; and a side-panel jump to a member of a folded group opens the
// group before it opens the member's run.
func TestGroupHeaderFoldsItsGroupAlone(t *testing.T) {
	t.Parallel()
	const subAgentHead, middleAgent, skillHead = 1, 3, 6

	setup := func(t *testing.T) (Model, *settingsWriteLog) {
		t.Helper()
		log := &settingsWriteLog{}
		opts := testOpts
		opts.Settings = fakeSettingsHost{write: log.write}
		return modelWithTwoGroups(t, opts), log
	}
	headerLine := func(t *testing.T, m Model, head int) int {
		t.Helper()
		line := slices.IndexFunc(m.lineTargets, func(target lineTarget) bool {
			return target.kind == targetUmbrella && target.entry == head
		})
		if line < 0 {
			t.Fatalf("no header is marked for the group headed by %d:\n%s", head, strings.Join(m.lines, "\n"))
		}
		return line
	}

	t.Run("a click folds the group under it alone and writes nothing", func(t *testing.T) {
		t.Parallel()
		m, log := setup(t)
		toolsOpen := m.opts.UI.ToolsOpen

		m = clickCell(t, m, 4, screenRow(t, m, headerLine(t, m, skillHead)))

		if !m.transcript.blockFolded(skillHead) || m.transcript.blockFolded(subAgentHead) {
			t.Errorf("folded: skill=%v sub-agents=%v; want the clicked Skill group alone",
				m.transcript.blockFolded(skillHead), m.transcript.blockFolded(subAgentHead))
		}
		if len(log.writes) != 0 || len(m.settingEdits) != 0 || m.opts.UI.ToolsOpen != toolsOpen {
			t.Errorf("writes = %+v, edits = %+v; want nothing written or journaled for a group's fold",
				log.writes, m.settingEdits)
		}

		m = clickCell(t, m, 4, screenRow(t, m, headerLine(t, m, skillHead)))

		if m.transcript.blockFolded(skillHead) {
			t.Error("a second click on the folded Skill header did not open it again")
		}
	})

	t.Run("⏎ on a header folds that group alone", func(t *testing.T) {
		t.Parallel()
		m, log := setup(t)

		m = step(t, cursorOnTarget(t, m, targetUmbrella, subAgentHead), keyEnter())

		if !m.transcript.blockFolded(subAgentHead) || m.transcript.blockFolded(skillHead) {
			t.Errorf("folded: sub-agents=%v skill=%v; want the Sub-agents group alone",
				m.transcript.blockFolded(subAgentHead), m.transcript.blockFolded(skillHead))
		}
		if len(log.writes) != 0 {
			t.Errorf("writes = %+v; a group's fold is never persisted", log.writes)
		}
	})

	t.Run("a member row still answers the run question, the header does not", func(t *testing.T) {
		t.Parallel()
		m, _ := setup(t)

		onMember := cursorOnTarget(t, m, targetHeader, middleAgent)
		if head, ok := onMember.navigation().runHead(); !ok || head.callID != "s2" {
			t.Errorf("the run head on the middle member = %q, %v; want its delegation s2", head.callID, ok)
		}
		if _, ok := cursorOnTarget(t, m, targetUmbrella, subAgentHead).navigation().runHead(); ok {
			t.Error("the run head on the group header named a run; the header is the group's fold")
		}
	})

	t.Run("a panel jump to a member of a folded group opens the group first", func(t *testing.T) {
		t.Parallel()
		m, _ := setup(t)
		m.transcript.setBlockFolded(subAgentHead, true)
		m.refreshViewport()

		next, _ := m.followPanelTarget(panelTarget{kind: panelTargetRun, entry: middleAgent})

		m = next.(Model)
		if m.transcript.blockFolded(subAgentHead) {
			t.Error("the jump left the group folded over the member it opened")
		}
		if !m.inRunView() {
			t.Error("the jump did not open the member's run view")
		}
	})
}

// TestSubAgentGroupMemberClickOpensItsSpan is the folded list's interaction: a member row is its own
// click surface, so a click opens THAT delegation's span — as its run view, which is the one shape a
// framed delegation opens into (ADR 0063) — and its siblings come nowhere near it. The breadcrumb
// brings the list back. The group header is the group's own fold: it folds the list to its header
// line and opens it again exactly as it stood.
func TestSubAgentGroupMemberClickOpensItsSpan(t *testing.T) {
	t.Parallel()
	// The prompt is entries[0], so the three delegations head at 1, 3 and 5.
	const first, middle, last = 1, 3, 5

	clickLine := func(t *testing.T, m Model, line int) Model {
		t.Helper()
		return clickCell(t, m, 4, screenRow(t, m, line))
	}

	t.Run("a click opens the delegation it landed on, alone", func(t *testing.T) {
		t.Parallel()
		m := modelWithSubAgentGroup(t)
		m = clickLine(t, m, memberRows(t, m, middle)[0])
		if got := m.viewedRun().spawn; got != "s2" {
			t.Fatalf("a click on the middle delegation's row opened run %q; want the run it heads", got)
		}
		body := strings.Join(m.lines, "\n")
		if !strings.Contains(body, "b.go") {
			t.Errorf("the open delegation's span never reached the viewport:\n%s", body)
		}
		if strings.Contains(body, "a.go") || strings.Contains(body, "c.go") {
			t.Errorf("a sibling's span came with it:\n%s", body)
		}
	})

	t.Run("the breadcrumb brings the list back", func(t *testing.T) {
		t.Parallel()
		m := modelWithSubAgentGroup(t)
		m = clickLine(t, m, memberRows(t, m, middle)[0])
		m = clickLine(t, m, markedLine(t, m, targetBreadcrumb))
		if m.inRunView() {
			t.Fatal("a click on the breadcrumb did not leave the middle delegation's view")
		}
		for _, member := range []int{first, middle, last} {
			memberRows(t, m, member) // the folded list is painted again, all three rows of it
		}
	})

	t.Run("every row of the breadcrumb band brings the list back", func(t *testing.T) {
		t.Parallel()
		for _, line := range []int{0, breadcrumbTrailRow + 1} {
			m := modelWithSubAgentGroup(t)
			m = clickLine(t, m, memberRows(t, m, middle)[0])
			if kind := m.lineTargets[line].kind; kind != targetBreadcrumb {
				t.Fatalf("setup: band line %d is marked %v, not the breadcrumb", line, kind)
			}
			// The band is frozen at the top of the view, so line L of it is drawn on row L.
			if got := m.drawnLineAt(line); got != line {
				t.Fatalf("setup: row %d draws line %d, not band line %d", line, got, line)
			}
			m = clickCell(t, m, 4, line)
			if m.inRunView() {
				t.Errorf("a click on band line %d did not leave the middle delegation's view", line)
			}
		}
	})

	t.Run("the group header folds the list and opens it again", func(t *testing.T) {
		t.Parallel()
		m := modelWithSubAgentGroup(t)
		line := memberRows(t, m, first)[0] - 1 // the header sits directly above the first row
		if got := strip(m.lines[line]); !strings.Contains(got, "Sub-agents (3)") {
			t.Fatalf("setup: the line above the first member is %q, not the group header", got)
		}
		if target := m.lineTargets[line]; target.kind != targetUmbrella || target.entry != first {
			t.Errorf("the group header is marked %+v, want the group's fold on its head %d", target, first)
		}
		before := strings.Join(m.lines, "\n")

		folded := clickLine(t, m, line)

		want := umbrellaHeaderRow("Sub-agents (3)", defaultGlyphs.collapsed)
		if got := strings.TrimRight(collapseLeader(strip(folded.lines[line])), " "); got != want {
			t.Errorf("the folded header reads %q, want %q", got, want)
		}
		for _, target := range folded.lineTargets {
			if target.kind == targetHeader {
				t.Errorf("the folded group still paints a member row %+v:\n%s", target, strings.Join(folded.lines, "\n"))
			}
		}
		if got := strings.Join(clickLine(t, folded, line).lines, "\n"); got != before {
			t.Errorf("the reopened group does not paint the list it folded:\n%s", got)
		}
	})
}

// ----------------------------------------------------------------------------
// Mouse in the /usage report (usage.go)
// ----------------------------------------------------------------------------

// usageReportModel opens the report over more delegates than the pane can seat rows for, which is the
// state both the hit-test and the scroll below are about.
func usageReportModel(t *testing.T, delegates int) Model {
	t.Helper()
	m := usageModel(t, mainTotals, 8192)
	for i := range delegates {
		m = delegate(t, m, fmt.Sprintf("s%d", i), fmt.Sprintf("survey %d", i), childTotals, 0)
	}
	m.layout()
	return m
}

// A click ON the report is swallowed — it has nothing to select, and a press that armed a drag would
// take the transcript lines hidden under the pane — while a click anywhere else dismisses it. That
// second click still does what it was aimed at: the pane is not modal (layout.md), so the caret is
// seated in the prompt exactly as it would have been with no report up.
func TestUsageReportUnderTheClick(t *testing.T) {
	t.Parallel()
	m := usageReportModel(t, 20)
	paneTop, h, ok := m.reportPaneRect(usageReport)
	if !ok {
		t.Fatal("the report is not on the frame")
	}

	inside := step(t, m, leftClick(10, paneTop+h/2))
	if !inside.usagePane.open {
		t.Error("a click on the report closed it")
	}
	if inside.sel.active || inside.transcriptSel.active {
		t.Errorf("a click on the report armed a selection beneath it: prompt %+v, transcript %+v",
			inside.sel, inside.transcriptSel)
	}

	_, inputTop, _, _ := m.inputContentRect()
	outside := step(t, m, leftClick(4, inputTop))
	if outside.usagePane.open {
		t.Error("a click outside the report left it up")
	}
	if !outside.sel.active {
		t.Error("the dismissing click was swallowed; it should still seat the caret it was aimed at")
	}
}

// The wheel scrolls the report one row per notch while the pointer is over it and CLAMPS at both ends
// — rolling past the last row must not land the reader back on the first — and the last window it
// reaches is a FULL one, the end of the list against the bottom of the pane. A notch outside the pane
// is the transcript's, which is what keeps the conversation behind the report scrollable.
func TestUsageWheelScrollsTheReport(t *testing.T) {
	t.Parallel()
	m := usageReportModel(t, 20)
	paneTop, h, ok := m.reportPaneRect(usageReport)
	if !ok {
		t.Fatal("the report is not on the frame")
	}
	win, ok := m.reportWindow(usageReport)
	if !ok {
		t.Fatal("the report reports no window")
	}
	if win.start != 0 || win.end >= win.total {
		t.Fatalf("precondition: window [%d,%d) of %d rows — the report must open at the top with rows below it",
			win.start, win.end, win.total)
	}
	seats := win.end - win.start
	wheel := func(m Model, button tea.MouseButton, y int) Model {
		return step(t, m, tea.MouseWheelMsg{X: 10, Y: y, Button: button})
	}
	y := paneTop + h/2

	down := wheel(m, tea.MouseWheelDown, y)
	if down.usagePane.top != 1 {
		t.Fatalf("top = %d after one notch down, want 1", down.usagePane.top)
	}
	if back := wheel(wheel(down, tea.MouseWheelUp, y), tea.MouseWheelUp, y); back.usagePane.top != 0 {
		t.Errorf("top = %d after rolling past the first row, want it clamped at 0", back.usagePane.top)
	}

	end := m
	for range win.total + 5 {
		end = wheel(end, tea.MouseWheelDown, y)
	}
	last, ok := end.reportWindow(usageReport)
	if !ok {
		t.Fatal("the scrolled report reports no window")
	}
	if last.end != last.total {
		t.Errorf("scrolled to the end the window is [%d,%d) of %d rows, want it to reach the last row",
			last.start, last.end, last.total)
	}
	if got := last.end - last.start; got != seats {
		t.Errorf("the last window shows %d rows, want a full %d — the rows end at the pane's bottom", got, seats)
	}

	// Above the pane the transcript still owns the wheel.
	if paneTop > 0 {
		if off := wheel(down, tea.MouseWheelUp, paneTop-1); off.usagePane.top != down.usagePane.top {
			t.Errorf("a notch above the report scrolled it to %d", off.usagePane.top)
		}
	}
}

// ----------------------------------------------------------------------------
// Mouse in the /inspect pane (inspector.go)
// ----------------------------------------------------------------------------

// inspectorPaneModel opens the raw-protocol pane over more records than it can seat rows for, which
// is the state both the hit-test and the scroll below are about. The scroll starts at the TOP rather
// than where the verb opens it (runInspectCommand seats the last window), because a wheel test needs
// rows below the window to roll on to.
func inspectorPaneModel(t *testing.T, records int) Model {
	t.Helper()
	m := newTestModel(t)
	m.opts.UI.Inspector = true
	for i := range records {
		m = m.foldEvent(wireEvent(domain.WireDirectionRequest, fmt.Sprintf(`{"n":%d}`, i), i, 0))
	}
	m.inspector = inspectorPane{open: true}
	m.layout()
	return m
}

// A click ON the pane is swallowed — it has nothing to select, and a press that armed a drag would
// take the transcript lines hidden under it — while a click anywhere else dismisses it. That second
// click still does what it was aimed at: the pane is not modal (layout.md), so the caret is seated in
// the prompt exactly as it would have been with no pane up.
func TestInspectorPaneUnderTheClick(t *testing.T) {
	t.Parallel()
	m := inspectorPaneModel(t, 12)
	paneTop, h, ok := m.reportPaneRect(inspectReport)
	if !ok {
		t.Fatal("the pane is not on the frame")
	}

	inside := step(t, m, leftClick(10, paneTop+h/2))
	if !inside.inspector.open {
		t.Error("a click on the pane closed it")
	}
	if inside.sel.active || inside.transcriptSel.active {
		t.Errorf("a click on the pane armed a selection beneath it: prompt %+v, transcript %+v",
			inside.sel, inside.transcriptSel)
	}

	_, inputTop, _, _ := m.inputContentRect()
	outside := step(t, m, leftClick(4, inputTop))
	if outside.inspector.open {
		t.Error("a click outside the pane left it up")
	}
	if !outside.sel.active {
		t.Error("the dismissing click was swallowed; it should still seat the caret it was aimed at")
	}
}

// The wheel scrolls the record list one row per notch while the pointer is over it and CLAMPS at both
// ends — rolling past the last row must not land the reader back on the first — and the last window it
// reaches is a FULL one, the end of the list against the bottom of the pane. A notch outside the pane
// is the transcript's, which is what keeps the conversation behind the pane scrollable.
func TestInspectorWheelScrollsTheRecords(t *testing.T) {
	t.Parallel()
	m := inspectorPaneModel(t, 12)
	paneTop, h, ok := m.reportPaneRect(inspectReport)
	if !ok {
		t.Fatal("the pane is not on the frame")
	}
	win, ok := m.reportWindow(inspectReport)
	if !ok {
		t.Fatal("the pane reports no window")
	}
	if win.start != 0 || win.end >= win.total {
		t.Fatalf("precondition: window [%d,%d) of %d rows — the pane must open at the top with rows below it",
			win.start, win.end, win.total)
	}
	seats := win.end - win.start
	wheel := func(m Model, button tea.MouseButton, y int) Model {
		return step(t, m, tea.MouseWheelMsg{X: 10, Y: y, Button: button})
	}
	y := paneTop + h/2

	down := wheel(m, tea.MouseWheelDown, y)
	if down.inspector.top != 1 {
		t.Fatalf("top = %d after one notch down, want 1", down.inspector.top)
	}
	if back := wheel(wheel(down, tea.MouseWheelUp, y), tea.MouseWheelUp, y); back.inspector.top != 0 {
		t.Errorf("top = %d after rolling past the first row, want it clamped at 0", back.inspector.top)
	}

	end := m
	for range win.total + 5 {
		end = wheel(end, tea.MouseWheelDown, y)
	}
	last, ok := end.reportWindow(inspectReport)
	if !ok {
		t.Fatal("the scrolled pane reports no window")
	}
	if last.end != last.total {
		t.Errorf("scrolled to the end the window is [%d,%d) of %d rows, want it to reach the last row",
			last.start, last.end, last.total)
	}
	if got := last.end - last.start; got != seats {
		t.Errorf("the last window shows %d rows, want a full %d — the rows end at the pane's bottom", got, seats)
	}

	// Above the pane the transcript still owns the wheel.
	if paneTop > 0 {
		if off := wheel(down, tea.MouseWheelUp, paneTop-1); off.inspector.top != down.inspector.top {
			t.Errorf("a notch above the pane scrolled it to %d", off.inspector.top)
		}
	}
}

// ----------------------------------------------------------------------------
// Mouse in the /thinking pane (thinkingpane.go)
// ----------------------------------------------------------------------------

// The third report answers the pointer exactly as the two drawn above it do, through its own thin
// wrappers over the shared module (thinkingpane.go). A click ON the pane is swallowed — it has
// nothing to select, and a press that armed a drag would take the transcript lines hidden under it —
// while a click anywhere else dismisses it. That second click still does what it was aimed at: the
// pane is not modal (layout.md), so the caret is seated in the prompt exactly as it would have been
// with no pane up.
func TestThinkingPaneUnderTheClick(t *testing.T) {
	t.Parallel()
	m := thinkingPaneModel(t, 12)
	paneTop, h, ok := m.reportPaneRect(thinkingReport)
	if !ok {
		t.Fatal("the pane is not on the frame")
	}

	inside := step(t, m, leftClick(10, paneTop+h/2))
	if !inside.thinkingPane.open {
		t.Error("a click on the pane closed it")
	}
	if inside.sel.active || inside.transcriptSel.active {
		t.Errorf("a click on the pane armed a selection beneath it: prompt %+v, transcript %+v",
			inside.sel, inside.transcriptSel)
	}

	_, inputTop, _, _ := m.inputContentRect()
	outside := step(t, m, leftClick(4, inputTop))
	if outside.thinkingPane.open {
		t.Error("a click outside the pane left it up")
	}
	if !outside.sel.active {
		t.Error("the dismissing click was swallowed; it should still seat the caret it was aimed at")
	}
}

// The wheel scrolls the thinking rows one row per notch while the pointer is over the pane and
// CLAMPS at both ends — rolling past the last row must not land the reader back on the first — and
// the last window it reaches is a FULL one, the end of the board against the bottom of the pane. A
// notch outside the pane is the transcript's, which is what keeps the conversation behind the pane
// scrollable while the reader is in it.
func TestThinkingWheelScrollsTheRows(t *testing.T) {
	t.Parallel()
	m := thinkingPaneModel(t, 40)
	paneTop, h, ok := m.reportPaneRect(thinkingReport)
	if !ok {
		t.Fatal("the pane is not on the frame")
	}
	win, ok := m.reportWindow(thinkingReport)
	if !ok {
		t.Fatal("the pane reports no window")
	}
	if win.start != 0 || win.end >= win.total {
		t.Fatalf("precondition: window [%d,%d) of %d rows — the pane must open at the top with rows below it",
			win.start, win.end, win.total)
	}
	seats := win.end - win.start
	wheel := func(m Model, button tea.MouseButton, y int) Model {
		return step(t, m, tea.MouseWheelMsg{X: 10, Y: y, Button: button})
	}
	y := paneTop + h/2

	down := wheel(m, tea.MouseWheelDown, y)
	if down.thinkingPane.top != 1 {
		t.Fatalf("top = %d after one notch down, want 1", down.thinkingPane.top)
	}
	if back := wheel(wheel(down, tea.MouseWheelUp, y), tea.MouseWheelUp, y); back.thinkingPane.top != 0 {
		t.Errorf("top = %d after rolling past the first row, want it clamped at 0", back.thinkingPane.top)
	}

	end := m
	for range win.total + 5 {
		end = wheel(end, tea.MouseWheelDown, y)
	}
	last, ok := end.reportWindow(thinkingReport)
	if !ok {
		t.Fatal("the scrolled pane reports no window")
	}
	if last.end != last.total {
		t.Errorf("scrolled to the end the window is [%d,%d) of %d rows, want it to reach the last row",
			last.start, last.end, last.total)
	}
	if got := last.end - last.start; got != seats {
		t.Errorf("the last window shows %d rows, want a full %d — the rows end at the pane's bottom", got, seats)
	}

	// Above the pane the transcript still owns the wheel.
	if paneTop > 0 {
		if off := wheel(down, tea.MouseWheelUp, paneTop-1); off.thinkingPane.top != down.thinkingPane.top {
			t.Errorf("a notch above the pane scrolled it to %d", off.thinkingPane.top)
		}
	}
}

// ----------------------------------------------------------------------------
// Mouse in the /advice pane (advicepane.go)
// ----------------------------------------------------------------------------

// The fourth report answers the pointer exactly as the three drawn above it do, through its own thin
// wrappers over the shared module (advicepane.go). A click ON the pane is swallowed — it has nothing
// to select, and a press that armed a drag would take the transcript lines hidden under it — while a
// click anywhere else dismisses it. That second click still does what it was aimed at: the pane is
// not modal (layout.md), so the caret is seated in the prompt exactly as it would have been with no
// pane up.
func TestAdvicePaneUnderTheClick(t *testing.T) {
	t.Parallel()
	m := advicePaneModel(t, 12)
	paneTop, h, ok := m.reportPaneRect(adviceReport)
	if !ok {
		t.Fatal("the pane is not on the frame")
	}

	inside := step(t, m, leftClick(10, paneTop+h/2))
	if !inside.advicePane.open {
		t.Error("a click on the pane closed it")
	}
	if inside.sel.active || inside.transcriptSel.active {
		t.Errorf("a click on the pane armed a selection beneath it: prompt %+v, transcript %+v",
			inside.sel, inside.transcriptSel)
	}

	_, inputTop, _, _ := m.inputContentRect()
	outside := step(t, m, leftClick(4, inputTop))
	if outside.advicePane.open {
		t.Error("a click outside the pane left it up")
	}
	if !outside.sel.active {
		t.Error("the dismissing click was swallowed; it should still seat the caret it was aimed at")
	}
}

// The wheel scrolls the advice rows one row per notch while the pointer is over the pane and CLAMPS
// at both ends — rolling past the last row must not land the reader back on the first — and the last
// window it reaches is a FULL one, the end of the board against the bottom of the pane. A notch
// outside the pane is the transcript's, which is what keeps the conversation behind the pane
// scrollable while the reader is in it.
func TestAdviceWheelScrollsTheRows(t *testing.T) {
	t.Parallel()
	m := advicePaneModel(t, 40)
	paneTop, h, ok := m.reportPaneRect(adviceReport)
	if !ok {
		t.Fatal("the pane is not on the frame")
	}
	win, ok := m.reportWindow(adviceReport)
	if !ok {
		t.Fatal("the pane reports no window")
	}
	if win.start != 0 || win.end >= win.total {
		t.Fatalf("precondition: window [%d,%d) of %d rows — the pane must open at the top with rows below it",
			win.start, win.end, win.total)
	}
	seats := win.end - win.start
	wheel := func(m Model, button tea.MouseButton, y int) Model {
		return step(t, m, tea.MouseWheelMsg{X: 10, Y: y, Button: button})
	}
	y := paneTop + h/2

	down := wheel(m, tea.MouseWheelDown, y)
	if down.advicePane.top != 1 {
		t.Fatalf("top = %d after one notch down, want 1", down.advicePane.top)
	}
	if back := wheel(wheel(down, tea.MouseWheelUp, y), tea.MouseWheelUp, y); back.advicePane.top != 0 {
		t.Errorf("top = %d after rolling past the first row, want it clamped at 0", back.advicePane.top)
	}

	end := m
	for range win.total + 5 {
		end = wheel(end, tea.MouseWheelDown, y)
	}
	last, ok := end.reportWindow(adviceReport)
	if !ok {
		t.Fatal("the scrolled pane reports no window")
	}
	if last.end != last.total {
		t.Errorf("scrolled to the end the window is [%d,%d) of %d rows, want it to reach the last row",
			last.start, last.end, last.total)
	}
	if got := last.end - last.start; got != seats {
		t.Errorf("the last window shows %d rows, want a full %d — the rows end at the pane's bottom", got, seats)
	}

	// Above the pane the transcript still owns the wheel.
	if paneTop > 0 {
		if off := wheel(down, tea.MouseWheelUp, paneTop-1); off.advicePane.top != down.advicePane.top {
			t.Errorf("a notch above the pane scrolled it to %d", off.advicePane.top)
		}
	}
}

// ----------------------------------------------------------------------------
// Mouse across the two panes that share the slot (mouse.go, handleMouseClick)
// ----------------------------------------------------------------------------

// bothPanesModel opens the /usage report and the /inspect pane TOGETHER — the one pair the frame
// draws in the same bottom-anchored slot — over a transcript long enough that the rows either pane
// gives back name real content. records sizes the ring, which is what decides how far the pane
// regrows once the report above it goes: many records and it takes the whole slot back, one and it
// stays about the height it already had.
func bothPanesModel(t *testing.T, records int) Model {
	t.Helper()
	m := usageModel(t, mainTotals, 8192)
	for i := range 20 {
		m.transcript.addUser(fmt.Sprintf("prompt %d", i), nil)
	}
	m.opts.UI.Inspector = true
	for i := range records {
		m = m.foldEvent(wireEvent(domain.WireDirectionRequest, fmt.Sprintf(`{"n":%d}`, i), i, 0))
	}
	m.inspector = inspectorPane{open: true}
	m.refreshViewport()
	m.layout()
	return m
}

// A click in the band the /inspect pane grows into dismisses and nothing more. The slot is
// bottom-anchored, so dropping the report grows the pane UPWARD — past the rows the report was drawn
// on, since it was drawn shorter than its grant — and the chain asked the pre-click frame rather
// than the model the dismissal left: the blank gap row above the report is neither the regrown box's
// nor the transcript's.
func TestClickInTheBandTheInspectorGrowsIntoFallsThrough(t *testing.T) {
	t.Parallel()
	m := bothPanesModel(t, 30)
	usageTop, _, ok := m.reportPaneRect(usageReport)
	if !ok {
		t.Fatal("the report is not on the frame")
	}
	preTop, _, ok := m.reportPaneRect(inspectReport)
	if !ok {
		t.Fatal("the pane is not on the frame")
	}
	postTop, _, ok := m.dismissReport(usageReport).reportPaneRect(inspectReport)
	if !ok {
		t.Fatal("the pane leaves the frame when the report above it is dismissed")
	}
	y := usageTop - gapHeight // the blank gap row: no pane's, and no transcript row either
	if y < postTop || y >= preTop {
		t.Fatalf("precondition: the gap row %d is outside the band [%d,%d) the pane regrows into",
			y, postTop, preTop)
	}

	after := step(t, m, leftClick(10, y))

	if after.usagePane.open {
		t.Error("the click in the band left the report up")
	}
	if after.inspector.open {
		t.Error("the regrown /inspect pane claimed a click aimed at the gap row above the report")
	}
	if after.transcriptSel.active {
		t.Errorf("the click armed a transcript selection the pre-click frame showed no row for: %+v",
			after.transcriptSel)
	}
	if after.sel.active {
		t.Errorf("the click armed a prompt selection: %+v", after.sel)
	}
}

// Inside the pane's PRE-CLICK rectangle the click is still the pane's: the report above it is
// dismissed under the same press — a click outside the report always dismisses it — and the box that
// answers is the one the human aimed at.
func TestClickInsideTheInspectorSurvivesTheReportDismissal(t *testing.T) {
	t.Parallel()
	m := bothPanesModel(t, 30)
	paneTop, h, ok := m.reportPaneRect(inspectReport)
	if !ok {
		t.Fatal("the pane is not on the frame")
	}

	after := step(t, m, leftClick(10, paneTop+h/2))

	if !after.inspector.open {
		t.Error("a click inside the /inspect pane closed it")
	}
	if after.usagePane.open {
		t.Error("the click left the report up; a click outside the report dismisses it")
	}
	if after.sel.active || after.transcriptSel.active {
		t.Errorf("the click armed a selection beneath the pane: prompt %+v, transcript %+v",
			after.sel, after.transcriptSel)
	}
}

// A row the pre-click frame drew as chrome names no transcript line, whatever the frame left by the
// dismissal maps it to. Over a ring too short for the pane to regrow into them, the rows both panes
// give back go to the TRANSCRIPT — so the gap row above the report becomes a content row in the
// model the rest of the chain runs on, and selecting there would copy a line the human never saw at
// that Y.
func TestClickOnAVacatedRowSelectsNoTranscriptLine(t *testing.T) {
	t.Parallel()
	m := bothPanesModel(t, 1)
	usageTop, _, ok := m.reportPaneRect(usageReport)
	if !ok {
		t.Fatal("the report is not on the frame")
	}
	y := usageTop - gapHeight
	if _, _, ok := m.pointTranscriptRow(10, y); ok {
		t.Fatalf("precondition: the pre-click frame already names a transcript row at y=%d", y)
	}
	d := m.dismissReport(usageReport).dismissReport(inspectReport)
	d.layout() // dismissReport leaves the re-lay to Update's tail; settle the copy before mapping a row
	if _, _, ok := d.pointTranscriptRow(10, y); !ok {
		t.Fatalf("precondition: y=%d is no transcript row once both panes are dismissed either", y)
	}

	after := step(t, m, leftClick(10, y))

	if after.usagePane.open || after.inspector.open {
		t.Errorf("the click left a pane up: report %v, inspector %v", after.usagePane.open, after.inspector.open)
	}
	if after.transcriptSel.active {
		t.Errorf("the click selected a transcript row the pre-click frame drew as chrome: %+v",
			after.transcriptSel)
	}
}

// ----------------------------------------------------------------------------
// The frame's published geometry (model.go, frameSpans)
// ----------------------------------------------------------------------------

// TestPublishedFrameSpansMatchAFreshComposition pins the one thing publishing the geometry onto the
// pre-gesture snapshot is allowed to change: nothing. A Model carrying a composed frame answers every
// rectangle exactly as the same Model composing one on demand does — otherwise the saving would have
// bought a click a frame of its own.
func TestPublishedFrameSpansMatchAFreshComposition(t *testing.T) {
	t.Parallel()
	m := bothPanesModel(t, 30)

	published := m.withFrameSpans()
	for p := framePane(0); p < paneKinds; p++ {
		wantY, wantH, wantOK := m.frameSpans().pane(p)
		gotY, gotH, gotOK := published.frameSpans().pane(p)
		if gotY != wantY || gotH != wantH || gotOK != wantOK {
			t.Errorf("pane %d reads (%d, %d, %v) off the published frame, want (%d, %d, %v)",
				p, gotY, gotH, gotOK, wantY, wantH, wantOK)
		}
	}
}

// TestTheClickChainKeepsItsFrameToItself is the other half of that bargain. The published spans
// describe ONE frame and are exactly as current as the gesture aimed at it, so they ride the pre-click
// snapshot and nothing else: a model that carried them back to Bubble Tea would answer the NEXT click
// with the geometry of a frame the human is no longer looking at.
func TestTheClickChainKeepsItsFrameToItself(t *testing.T) {
	t.Parallel()
	m := bothPanesModel(t, 30)
	usageTop, _, ok := m.reportPaneRect(usageReport)
	if !ok {
		t.Fatal("the report is not on the frame")
	}

	for _, tc := range []struct {
		name string
		y    int
	}{
		{"a click the report claims", usageTop},
		{"a click that falls through to the transcript", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			after := step(t, m, leftClick(10, tc.y))
			if after.spans.composed {
				t.Error("the model returned to Bubble Tea carries the click's frame onward")
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The one pointer table both gestures walk (mouse.go, pointerPanes)
// ----------------------------------------------------------------------------

// TestPointerPanesWalkInTheClickChainOrder pins the list's order literally: it is the CLICK-CHAIN
// order — settings, then the five reports in the order the slot draws them, then the three modals, the
// prompt slot and the dropdown — and NOT the slot's stacking order (the framePane order), which puts
// the prompt first. The reports are asked before the modal half and the prompt after it because a
// click on a lower report dismisses the one above it before it reaches it, and no pane is entered
// twice: a pane asked twice would be dismissed by its own first answer. The list is derived from each
// row's pointer rank (paneRank, panes.go), so a rank changed on a row is a change this test sees. What
// each pane answers WITH is its row of the pane table, which TestEveryFramePaneHasASpec pins as filled.
func TestPointerPanesWalkInTheClickChainOrder(t *testing.T) {
	t.Parallel()
	want := []framePane{paneSettings, paneUsage, paneInspector, paneThinking, paneAdvice, paneMCP, paneBrowser, panePicker, paneWorkflows, panePrompt, paneDropdown}

	if len(pointerPanes) != len(want) {
		t.Fatalf("pointerPanes holds %d entries, want the %d panes of the click chain", len(pointerPanes), len(want))
	}
	seen := make(map[framePane]bool, len(want))
	for i, p := range pointerPanes {
		if p != want[i] {
			t.Errorf("pointerPanes[%d] is pane %d, want pane %d", i, p, want[i])
		}
		if seen[p] {
			t.Errorf("pane %d is entered twice", p)
		}
		seen[p] = true
	}
}

// The /settings row's click drops the pane's own highlight on a click it does NOT claim — the one
// thing the chain does on the pane's behalf, because a settings span left armed would keep answering
// every motion and every release taken elsewhere on the frame. Asked of the row's click itself, so
// the drop is pinned where it lives rather than inferred from what the transcript did next
// (TestTranscriptDragOutlivesASettingsHighlight covers that end).
func TestSettingsEntryDropsTheHighlightOnAClickItDoesNotClaim(t *testing.T) {
	t.Parallel()
	m := settingsFrameModel(t, 80, 30, 8)
	m = step(t, m, keyEnter()) // the buffer opens on key-00, seeded with its value
	fieldX, fieldY := frameCell(t, m, "value-00")
	m = step(t, m, leftClick(fieldX, fieldY))
	m = step(t, m, leftDrag(fieldX+4, fieldY))
	if !m.settings.sel.active || m.settings.sel.anchorOff == m.settings.sel.headOff {
		t.Fatalf("the field holds no drag-selection to drop: %+v", m.settings.sel)
	}
	row := m.transcriptRows() - 1 // the last conversation row, immediately above the pane
	if _, _, ok := m.pointTranscriptRow(0, row); !ok {
		t.Fatalf("row %d is not a transcript row on this frame", row)
	}
	next, _, claimed := paneSpecs[paneSettings].click(m, m.withFrameSpans(), leftClick(2, row))

	if claimed {
		t.Fatal("a click on the transcript was claimed by the /settings pane")
	}
	if next.settings.sel.active {
		t.Errorf("the entry left the pane's highlight armed on a click it did not claim: %+v", next.settings.sel)
	}
}

// ----------------------------------------------------------------------------
// Mouse in the /sessions browser (sessions.go)
// ----------------------------------------------------------------------------

// browserPaneModel opens the /sessions overlay over more records than the pane can seat rows for,
// with a screenful of transcript behind it. The transcript is the point: the browser is modal, so a
// notch it swallows has to be checked against lines that WOULD have scrolled had it fallen through.
func browserPaneModel(t *testing.T, sessions int) Model {
	t.Helper()
	m := streamOneScreen(t, newTestModel(t))
	m.sessionBrowser = browserWithSessions(sessions)
	m.layout()
	return m
}

// browserRect is where the open overlay is drawn: its top row, and a row squarely inside it for a
// notch to be aimed at.
func browserRect(t *testing.T, m Model) (paneTop, inside int) {
	t.Helper()
	y0, h, ok := m.frameSpans().pane(paneBrowser)
	if !ok {
		t.Fatal("the browser is not on the frame")
	}
	return y0, y0 + h/2
}

// wheelAt rolls one notch with the pointer on the given screen row.
func wheelAt(t *testing.T, m Model, button tea.MouseButton, y int) Model {
	t.Helper()
	return step(t, m, tea.MouseWheelMsg{X: 10, Y: y, Button: button})
}

// A notch over the pane walks the session list one row, which is the whole of the reported defect:
// before this the browser was one of the overlays a wheel fell straight through.
func TestBrowserWheelWalksTheSessionList(t *testing.T) {
	t.Parallel()
	m := browserPaneModel(t, 12)
	_, y := browserRect(t, m)

	down := wheelAt(t, m, tea.MouseWheelDown, y)
	if down.sessionBrowser.selected != 1 {
		t.Fatalf("selected = %d after one notch down, want 1", down.sessionBrowser.selected)
	}

	back := wheelAt(t, wheelAt(t, down, tea.MouseWheelUp, y), tea.MouseWheelUp, y)
	if back.sessionBrowser.selected != 0 {
		t.Errorf("selected = %d after two notches up, want it back on the first row", back.sessionBrowser.selected)
	}
}

// The wheel CLAMPS where ↑/↓ WRAP, and the difference is the gesture rather than an inconsistency
// (ratified 2026-08-22): rolling past the last session and landing back on the first would move the
// human somewhere they did not aim. Both answers are asserted at both ends, so neither can drift
// into the other unnoticed.
func TestBrowserWheelClampsWhereTheKeysWrap(t *testing.T) {
	t.Parallel()
	m := browserPaneModel(t, 12)
	_, y := browserRect(t, m)
	last := len(m.sessionBrowserView().rows) - 1
	if last < 2 {
		t.Fatalf("the pane offers %d rows; the clamp needs a list to walk", last+1)
	}

	if got := wheelAt(t, m, tea.MouseWheelUp, y).sessionBrowser.selected; got != 0 {
		t.Errorf("selected = %d after a notch up on the first row, want it clamped at 0", got)
	}
	if got := step(t, m, keyUp()).sessionBrowser.selected; got != last {
		t.Errorf("selected = %d after ↑ on the first row, want the keys to wrap to %d", got, last)
	}

	end := m
	for range last + 5 {
		end = wheelAt(t, end, tea.MouseWheelDown, y)
	}
	if end.sessionBrowser.selected != last {
		t.Errorf("selected = %d after rolling past the end, want it clamped at the last row (%d)",
			end.sessionBrowser.selected, last)
	}
	if got := step(t, end, keyDown()).sessionBrowser.selected; got != 0 {
		t.Errorf("selected = %d after ↓ on the last row, want the keys to wrap to 0", got)
	}
}

// Above the pane the transcript still owns the wheel: the browser claims the notches inside its
// rectangle and no others.
func TestBrowserWheelAboveThePaneScrollsTheTranscript(t *testing.T) {
	t.Parallel()
	m := browserPaneModel(t, 12)
	paneTop, y := browserRect(t, m)
	if paneTop == 0 {
		t.Fatal("the pane starts on the first row; there is no transcript above it to aim at")
	}
	m = wheelAt(t, m, tea.MouseWheelDown, y) // somewhere for a stray notch to move the highlight from

	off := wheelAt(t, m, tea.MouseWheelUp, paneTop-1)
	if off.sessionBrowser.selected != m.sessionBrowser.selected {
		t.Errorf("a notch above the pane moved the highlight to %d, want it left at %d",
			off.sessionBrowser.selected, m.sessionBrowser.selected)
	}
	if off.viewport.YOffset() == m.viewport.YOffset() {
		t.Errorf("the transcript stayed at %d; a notch the pane does not own is the transcript's",
			off.viewport.YOffset())
	}
}

// A live rename edit or delete confirm is a modal surface within the modal: it owns the pane until
// it is answered, so a notch over it moves NOTHING — and, the browser being modal, still never
// reaches the transcript behind it.
func TestBrowserWheelIsSwallowedByARenameOrAConfirm(t *testing.T) {
	t.Parallel()
	base := browserPaneModel(t, 12)
	_, y := browserRect(t, base)
	base = wheelAt(t, base, tea.MouseWheelDown, y) // off the first row, so a stray move would show

	for _, tc := range []struct {
		name string
		arm  func(Model) Model
	}{
		{"a rename edit", func(m Model) Model { m.sessionBrowser.renaming = true; return m }},
		{"a delete confirm", func(m Model) Model { m.sessionBrowser.confirming = true; return m }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.arm(base)

			after := wheelAt(t, m, tea.MouseWheelDown, y)

			if after.sessionBrowser.selected != m.sessionBrowser.selected {
				t.Errorf("selected = %d, want the armed surface to swallow the notch and leave it at %d",
					after.sessionBrowser.selected, m.sessionBrowser.selected)
			}
			if after.viewport.YOffset() != m.viewport.YOffset() {
				t.Errorf("the transcript scrolled to %d; a notch over the modal must never reach it",
					after.viewport.YOffset())
			}
		})
	}
}

// The notch walks the rows the pane PAINTS — the filtered view every key route and the painter share
// — so a wheel and an ↑ can never disagree about which record is highlighted, and the clamp is the
// filtered list's length rather than the store's.
func TestBrowserWheelWalksTheFilteredList(t *testing.T) {
	t.Parallel()
	m := browserPaneModel(t, 12)
	for _, r := range "number 1" {
		m = step(t, m, keyRune(r))
	}
	rows := len(m.sessionBrowserView().rows)
	if rows != 2 {
		t.Fatalf("the filter leaves %d rows, want the 2 the clamp is measured against", rows)
	}
	_, y := browserRect(t, m)

	m = wheelAt(t, m, tea.MouseWheelDown, y)
	if m.sessionBrowser.selected != 1 {
		t.Fatalf("selected = %d after one notch down, want the second surviving row", m.sessionBrowser.selected)
	}

	if got := wheelAt(t, m, tea.MouseWheelDown, y).sessionBrowser.selected; got != 1 {
		t.Errorf("selected = %d after rolling past the filtered end, want it clamped at %d", got, rows-1)
	}
}

// ----------------------------------------------------------------------------
// Mouse in the /model | /server picker (picker.go)
// ----------------------------------------------------------------------------

// pickerPaneModel opens the picker on kind, with a screenful of transcript behind it. The transcript
// is the point, exactly as it is for the browser: the picker is modal, so a notch it swallows has to
// be checked against lines that WOULD have scrolled had it fallen through.
func pickerPaneModel(t *testing.T, kind pickerKind) Model {
	t.Helper()
	m := streamOneScreen(t, newTestModel(t))
	m.picker = picker{open: true, kind: kind}
	m.layout()
	return m
}

// pickerRect is where the open overlay is drawn: its top row, and a row squarely inside it for a
// notch to be aimed at.
func pickerRect(t *testing.T, m Model) (paneTop, inside int) {
	t.Helper()
	y0, h, ok := m.frameSpans().pane(panePicker)
	if !ok {
		t.Fatal("the picker is not on the frame")
	}
	return y0, y0 + h/2
}

// A notch over the pane walks the offering one row, which is the reported defect one pane along:
// before this the picker was one of the overlays a wheel fell straight through.
func TestPickerWheelWalksTheOffering(t *testing.T) {
	t.Parallel()
	m := pickerPaneModel(t, pickerCycle)
	_, y := pickerRect(t, m)

	down := wheelAt(t, m, tea.MouseWheelDown, y)
	if down.picker.selected != 1 {
		t.Fatalf("selected = %d after one notch down, want 1", down.picker.selected)
	}

	back := wheelAt(t, wheelAt(t, down, tea.MouseWheelUp, y), tea.MouseWheelUp, y)
	if back.picker.selected != 0 {
		t.Errorf("selected = %d after two notches up, want it back on the first row", back.picker.selected)
	}
}

// The wheel CLAMPS where ↑/↓ WRAP, and the difference is the gesture rather than an inconsistency
// (ratified 2026-08-22). Both answers are asserted at both ends, so neither can drift into the other
// unnoticed.
func TestPickerWheelClampsWhereTheKeysWrap(t *testing.T) {
	t.Parallel()
	m := pickerPaneModel(t, pickerCycle)
	_, y := pickerRect(t, m)
	last := m.pickerCount() - 1
	if last < 2 {
		t.Fatalf("the pane offers %d rows; the clamp needs a list to walk", last+1)
	}

	if got := wheelAt(t, m, tea.MouseWheelUp, y).picker.selected; got != 0 {
		t.Errorf("selected = %d after a notch up on the first row, want it clamped at 0", got)
	}
	if got := step(t, m, keyUp()).picker.selected; got != last {
		t.Errorf("selected = %d after ↑ on the first row, want the keys to wrap to %d", got, last)
	}

	end := m
	for range last + 5 {
		end = wheelAt(t, end, tea.MouseWheelDown, y)
	}
	if end.picker.selected != last {
		t.Errorf("selected = %d after rolling past the end, want it clamped at the last row (%d)",
			end.picker.selected, last)
	}
	if got := step(t, end, keyDown()).picker.selected; got != 0 {
		t.Errorf("selected = %d after ↓ on the last row, want the keys to wrap to 0", got)
	}
}

// Above the pane the transcript still owns the wheel: the picker claims the notches inside its
// rectangle and no others.
func TestPickerWheelAboveThePaneScrollsTheTranscript(t *testing.T) {
	t.Parallel()
	m := pickerPaneModel(t, pickerCycle)
	paneTop, y := pickerRect(t, m)
	if paneTop == 0 {
		t.Fatal("the pane starts on the first row; there is no transcript above it to aim at")
	}
	m = wheelAt(t, m, tea.MouseWheelDown, y) // somewhere for a stray notch to move the highlight from

	off := wheelAt(t, m, tea.MouseWheelUp, paneTop-1)
	if off.picker.selected != m.picker.selected {
		t.Errorf("a notch above the pane moved the highlight to %d, want it left at %d",
			off.picker.selected, m.picker.selected)
	}
	if off.viewport.YOffset() == m.viewport.YOffset() {
		t.Errorf("the transcript stayed at %d; a notch the pane does not own is the transcript's",
			off.viewport.YOffset())
	}
}

// The notch walks the rows the pane PAINTS — the filtered view pickerKey and the painter share — so
// a wheel and an ↑ can never disagree about which row is highlighted, and the clamp is the filtered
// offering's length rather than the kind's whole list.
func TestPickerWheelWalksTheFilteredOffering(t *testing.T) {
	t.Parallel()
	m := pickerPaneModel(t, pickerCycle)
	for _, r := range "hour" {
		m = step(t, m, keyRune(r))
	}
	rows := m.pickerCount()
	if rows != 2 {
		t.Fatalf("the filter leaves %d rows, want the 2 the clamp is measured against", rows)
	}
	_, y := pickerRect(t, m)

	m = wheelAt(t, m, tea.MouseWheelDown, y)
	if m.picker.selected != 1 {
		t.Fatalf("selected = %d after one notch down, want the second surviving row", m.picker.selected)
	}

	if got := wheelAt(t, m, tea.MouseWheelDown, y).picker.selected; got != rows-1 {
		t.Errorf("selected = %d after rolling past the filtered end, want it clamped at %d", got, rows-1)
	}
}

// No kind is special-cased: with a /schedule step open the notch walks THAT step's rows, and the
// half-built Schedule the two popups carry between them is untouched — the wheel moves a highlight
// and nothing else.
func TestPickerWheelWalksAScheduleStep(t *testing.T) {
	t.Parallel()
	m := streamOneScreen(t, newTestModel(t))
	draft := scheduleDraft{prompt: "tidy the logs", cycle: 15 * time.Minute}
	m.picker = picker{open: true, kind: pickerScheduleMode, draft: draft}
	m.layout()
	if m.pickerCount() < 2 {
		t.Fatalf("the mode step offers %d rows; the walk needs two", m.pickerCount())
	}
	_, y := pickerRect(t, m)

	after := wheelAt(t, m, tea.MouseWheelDown, y)

	if after.picker.selected != 1 {
		t.Errorf("selected = %d after one notch down, want the step's second row", after.picker.selected)
	}
	if after.picker.draft != draft {
		t.Errorf("draft = %+v, want the notch to leave the half-built Schedule at %+v", after.picker.draft, draft)
	}
}

// The pointer takes two clicks to answer the picker, and the first one only moves the highlight
// (call J, owner 2026-09-06): a click on a row seats the ❯ on it and arms it, and the SECOND click
// on that same row is the ⏎ — here the cycle question's accept, which carries the draft on to the
// mode question.
func TestPickerClickHighlightsThenTheSecondClickAccepts(t *testing.T) {
	t.Parallel()
	m := pickerPaneModel(t, pickerCycle)
	m.picker.draft.prompt = "tidy the logs"
	x, y := frameCell(t, m, "15m")

	m = step(t, m, leftClick(x, y))

	if m.picker.selected != 2 {
		t.Fatalf("selected = %d after a click on the third cycle, want the highlight seated on 2", m.picker.selected)
	}
	if !m.clickArmed.holds(panePicker, 2) {
		t.Errorf("the click armed %+v, want the row it highlighted", m.clickArmed)
	}
	if m.picker.kind != pickerCycle {
		t.Fatalf("kind = %v after one click, want the cycle question still up", m.picker.kind)
	}

	m = step(t, m, leftClick(x, y))

	if m.picker.kind != pickerScheduleMode {
		t.Fatalf("kind = %v after the second click, want the accept to move on to the mode question", m.picker.kind)
	}
	if m.picker.draft.cycle != 15*time.Minute {
		t.Errorf("draft cycle = %v, want the clicked row's %v", m.picker.draft.cycle, 15*time.Minute)
	}
	if m.clickArmed.ok {
		t.Errorf("the arm outlived the accept: %+v", m.clickArmed)
	}
}

// The adoption pane is LATCHED (picker.latched): its second click on a row is gated on the arming
// latch exactly as the approval pane's is (TestApprovalClickBeforeTheLatchRulesNothing). Before the
// pane arms, the first click still moves the highlight, but the second adopts nothing and leaves the
// arm standing, so the first click after the tick takes the row.
func TestAdoptionClickBeforeTheLatchAdoptsNothing(t *testing.T) {
	t.Parallel()
	log := &adoptionLog{}
	m := newTestModelEng(t, &fakeEngine{}, adoptionOpts(log, goTestRule))
	if m.picker.isArmed() {
		t.Fatal("setup: the pane armed itself; there is no latch left to assert against")
	}
	x, y := frameCell(t, m, "runs without asking here")

	m = step(t, m, leftClick(x, y))

	if m.picker.selected != adoptionAdopt {
		t.Fatalf("selected = %d before the latch, want the highlight to move anyway (adopt)", m.picker.selected)
	}

	m = step(t, m, leftClick(x, y))

	assertNothingAnswered(t, log)
	if !m.clickArmed.holds(panePicker, adoptionAdopt) {
		t.Errorf("the swallowed click dropped the arm (%+v); the latch must not cost a third click", m.clickArmed)
	}

	m = armAdoption(t, m)
	m = step(t, m, leftClick(x, y))

	if !reflect.DeepEqual(log.adopted, []domain.Proposal{goTestRule}) {
		t.Errorf("AdoptRules calls = %v after the pane armed, want the clicked rule", log.adopted)
	}
}

// The clicked row is resolved through the FILTER, exactly as ⏎ resolves it (ADR 0053 D5): with
// "hour" typed the pane paints 1h and 4h, and a click on the first painted row takes 1h — not the
// 1m that stands first in the unfiltered offering.
func TestPickerClickTakesTheFilteredRow(t *testing.T) {
	t.Parallel()
	m := pickerPaneModel(t, pickerCycle)
	m.picker.draft.prompt = "tidy the logs"
	for _, r := range "hour" {
		m = step(t, m, keyRune(r))
	}
	if got := m.pickerCount(); got != 2 {
		t.Fatalf("the filter leaves %d rows, want the 2 the mapping is asserted over", got)
	}
	x, y := frameCell(t, m, "1h")

	m = step(t, m, leftClick(x, y))
	m = step(t, m, leftClick(x, y))

	if m.picker.kind != pickerScheduleMode {
		t.Fatalf("kind = %v after two clicks, want the cycle accepted", m.picker.kind)
	}
	if m.picker.draft.cycle != time.Hour {
		t.Errorf("draft cycle = %v, want the filtered row's %v rather than the unfiltered first row",
			m.picker.draft.cycle, time.Hour)
	}
}

// The zero-match row is prose, not a choice (ADR 0053, 2026-10-14 amendment rule 7): two clicks on
// it — the gesture that takes a row — take nothing, arm nothing and leave the pane up, in the picker
// and in the /sessions browser alike.
func TestPickerAndBrowserZeroMatchRowTakesNoClick(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		open func(t *testing.T) Model
		note string
		pane framePane
		up   func(Model) bool
	}{
		{"picker", func(t *testing.T) Model {
			t.Helper()
			return pickerPaneModel(t, pickerCycle)
		}, `no cycle matches "zzz"`, panePicker, func(m Model) bool { return m.picker.open && m.picker.kind == pickerCycle }},
		{"sessions", func(t *testing.T) Model {
			t.Helper()
			return browserPaneModel(t, 12)
		}, `no session matches "zzz"`, paneBrowser, func(m Model) bool { return m.sessionBrowser.open }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := tc.open(t)
			for _, r := range "zzz" {
				m = step(t, m, keyRune(r))
			}
			x, y := frameCell(t, m, tc.note)

			m, first := stepCmd(t, m, leftClick(x, y))
			armed := m.clickArmed
			m, second := stepCmd(t, m, leftClick(x, y))

			if first != nil || second != nil {
				t.Error("a click on the zero-match row dispatched a Cmd; there is no row to take")
			}
			if armed.ok && armed.pane == tc.pane {
				t.Errorf("the first click armed %+v; prose is not a row to arm", armed)
			}
			if !tc.up(m) {
				t.Fatal("two clicks on the zero-match row closed or advanced the pane")
			}
		})
	}
}

// The /sessions browser answers the same two clicks, and the second one is acceptBrowser — the very
// call ⏎ makes (sessions.go), whose loadSession Cmd has to survive the click or the pane closes over
// a session that never loads.
func TestBrowserClickHighlightsThenTheSecondClickResumes(t *testing.T) {
	t.Parallel()
	m := browserPaneModel(t, 12)
	x, y := frameCell(t, m, "session number 03")

	m = step(t, m, leftClick(x, y))

	if m.sessionBrowser.selected != 3 {
		t.Fatalf("selected = %d after a click on the fourth session, want the highlight seated on 3",
			m.sessionBrowser.selected)
	}
	if !m.clickArmed.holds(paneBrowser, 3) {
		t.Errorf("the click armed %+v, want the row it highlighted", m.clickArmed)
	}
	if !m.sessionBrowser.open {
		t.Fatal("the first click closed the browser; a single click may never resume a session")
	}

	m, cmd := stepCmd(t, m, leftClick(x, y))

	if m.sessionBrowser.open {
		t.Error("the browser is still up after the resuming click")
	}
	if cmd == nil {
		t.Error("the click dropped acceptBrowser's Cmd; without it the record never loads")
	}
	if m.clickArmed.ok {
		t.Errorf("the arm outlived the accept: %+v", m.clickArmed)
	}
}

// A live rename edit or delete confirm is a modal surface within the modal: it owns the pane until
// it is answered, so a click over it moves nothing, resumes nothing and — the browser being modal —
// never reaches the transcript behind it.
func TestBrowserClickIsSwallowedByARenameOrAConfirm(t *testing.T) {
	t.Parallel()
	base := browserPaneModel(t, 12)
	x, y := frameCell(t, base, "session number 03")

	for _, tc := range []struct {
		name string
		arm  func(Model) Model
	}{
		{"a rename edit", func(m Model) Model { m.sessionBrowser.renaming = true; return m }},
		{"a delete confirm", func(m Model) Model { m.sessionBrowser.confirming = true; return m }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.arm(base)

			after := step(t, m, leftClick(x, y))

			if after.sessionBrowser.selected != m.sessionBrowser.selected {
				t.Errorf("selected = %d, want the armed surface to swallow the click and leave it at %d",
					after.sessionBrowser.selected, m.sessionBrowser.selected)
			}
			if !after.sessionBrowser.open {
				t.Error("the click closed the browser out from under a question the human is answering")
			}
			if after.transcriptSel.active {
				t.Error("the swallowed click armed a transcript selection; the modal owns it")
			}
			if after.clickArmed.ok {
				t.Errorf("the swallowed click armed a row: %+v", after.clickArmed)
			}
		})
	}
}

// Outside the box these two are MODAL, so the click that closes them is spent on closing them (call
// C as the owner amended it): the pane goes, and nothing underneath — no transcript selection, no
// caret seat — hears the click that dismissed it.
func TestListPaneClickOutsideTheBoxClosesItAndReachesNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		pane framePane
		open func(Model) bool
		make func(t *testing.T) Model
	}{
		{
			name: "the /sessions browser",
			pane: paneBrowser,
			open: func(m Model) bool { return m.sessionBrowser.open },
			make: func(t *testing.T) Model { t.Helper(); return browserPaneModel(t, 12) },
		},
		{
			name: "the picker",
			pane: panePicker,
			open: func(m Model) bool { return m.picker.open },
			make: func(t *testing.T) Model { t.Helper(); return pickerPaneModel(t, pickerCycle) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := tc.make(t)
			paneTop, _, ok := m.frameSpans().pane(tc.pane)
			if !ok {
				t.Fatal("the pane is not on the frame")
			}
			if paneTop == 0 {
				t.Fatal("the pane starts on the first row; there is nothing above it to aim at")
			}

			after := step(t, m, leftClick(0, paneTop-1))

			if tc.open(after) {
				t.Error("a click outside the box left the modal standing")
			}
			if after.transcriptSel.active {
				t.Error("the dismissing click also armed a transcript selection; a modal's dismissal is the whole of it")
			}
			if after.clickArmed.ok {
				t.Errorf("the dismissing click armed a row: %+v", after.clickArmed)
			}
		})
	}
}

// An outside click on the workflow boundary's stop-or-keep confirm cancels it exactly as esc does
// (answerBoundary): the confirm closes, nothing is cleared, the command queued behind the /clear
// runs, and the message the confirm held back flushes into a new Exchange.
func TestBoundaryConfirmPickerClickOutsideCancelsLikeEsc(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		answer func(t *testing.T, m Model) (Model, tea.Cmd)
	}{
		{"esc", func(t *testing.T, m Model) (Model, tea.Cmd) { t.Helper(); return stepCmd(t, m, keyEsc()) }},
		{"a click outside the box", func(t *testing.T, m Model) (Model, tea.Cmd) {
			t.Helper()
			paneTop, _, ok := m.frameSpans().pane(panePicker)
			if !ok || paneTop == 0 {
				t.Fatalf("the confirm is not on the frame below a row to aim at (top %d, on %v)", paneTop, ok)
			}
			return stepCmd(t, m, leftClick(0, paneTop-1))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, eng := queuedRun(t, "/clear", "/settings", "a message")
			m = foldEvents(t, m, bgPhase(domain.WorkflowStarted))
			m = step(t, m, exchangeDoneMsg{})
			assertBoundaryConfirm(t, m)
			if n := len(m.deferredCommands); n != 1 {
				t.Fatalf("queued commands = %d while the confirm is up; want /settings held", n)
			}

			next, cmd := tc.answer(t, m)

			if next.picker.open {
				t.Error("the confirm stayed open after the cancel")
			}
			if eng.clearCalls != 0 {
				t.Errorf("ClearContext calls = %d, want the clear cancelled", eng.clearCalls)
			}
			if n := len(next.deferredCommands); n != 0 {
				t.Errorf("queued commands = %d after the cancel; want /settings run", n)
			}
			if !slices.Contains(noteTexts(next), noSettingsNote) {
				t.Errorf("notes %q; want the queued /settings to have run", noteTexts(next))
			}
			if next.state != stateRunning || len(next.pendingInterjections) != 0 {
				t.Fatalf("state %v, staged %d after the cancel; want the message flushed into a new Exchange",
					next.state, len(next.pendingInterjections))
			}
			drainCmd(t, next, cmd)
			if n := len(eng.submitted); n != 1 || eng.submitted[0].Text != "a message" {
				t.Errorf("submitted = %+v; want the held message sent", eng.submitted)
			}
		})
	}
}

// With the pane SHUT, a click in the band it would have filled is nobody's but the transcript's: the
// open gate is asked before the rectangle, so a handler cannot dismiss a pane that is not there or
// swallow a click using a rectangle belonging to whatever the slot is holding instead.
func TestClickWhereAClosedListPaneWouldStandFallsThrough(t *testing.T) {
	t.Parallel()
	open := browserPaneModel(t, 12)
	paneTop, h, ok := open.frameSpans().pane(paneBrowser)
	if !ok {
		t.Fatal("the browser is not on the frame; there is no band to aim at")
	}
	shut := streamOneScreen(t, newTestModel(t))

	after := step(t, shut, leftClick(0, paneTop+h/2))

	if !after.transcriptSel.active {
		t.Error("the click armed no transcript selection; with no pane up the band is the transcript's")
	}
	if after.clickArmed.ok {
		t.Errorf("a click on a frame carrying no list pane armed a row: %+v", after.clickArmed)
	}
}

// ----------------------------------------------------------------------------
// Mouse in the approval and ask prompts (approval.go)
// ----------------------------------------------------------------------------

// approvalPaneModel raises an approval prompt over a screenful of transcript. The transcript is the
// point: these two panes are SOFT-modal, so every notch has to be checked against lines that WOULD
// have scrolled — the ones inside the box for having left them alone, the ones outside it for
// having scrolled them exactly as they always did.
func approvalPaneModel(t *testing.T) Model {
	t.Helper()
	m := streamOneScreen(t, newTestModel(t))
	return step(t, m, approvalReqMsg{
		Request: domain.ApprovalRequest{Tool: "write_file", Reason: "it overwrites a tracked file", CacheKey: ordinaryGateKey},
		Reply:   make(chan domain.ApprovalDecision, 1),
	})
}

// askPaneModel raises an ask_user question over the same screenful of transcript.
func askPaneModel(t *testing.T, req domain.AskRequest) Model {
	t.Helper()
	m := streamOneScreen(t, newTestModel(t))
	return step(t, m, askReqMsg{Request: req, Reply: make(chan domain.AskAnswer, 1)})
}

// promptRect is where the open decision pane is drawn — the ONE rectangle the two share — and a row
// squarely inside it for a notch to be aimed at.
func promptRect(t *testing.T, m Model) (paneTop, inside int) {
	t.Helper()
	y0, h, ok := m.frameSpans().pane(panePrompt)
	if !ok {
		t.Fatal("no decision prompt is on the frame")
	}
	return y0, y0 + h/2
}

// A notch inside the approval box walks the decision menu one row and CLAMPS at both ends — which
// is what its ↑/↓ already do (listStopsAtEnds), so on this security surface the wheel and the arrows
// agree at the ends rather than offering two answers.
func TestPromptWheelWalksTheApprovalMenu(t *testing.T) {
	t.Parallel()
	m := approvalPaneModel(t)
	_, y := promptRect(t, m)
	last := approvalMenuLen(t, m) - 1

	down := wheelAt(t, m, tea.MouseWheelDown, y)
	if down.approvalSel.selected != 1 {
		t.Fatalf("approvalSel = %d after one notch down, want 1", down.approvalSel.selected)
	}
	if got := wheelAt(t, down, tea.MouseWheelUp, y).approvalSel.selected; got != 0 {
		t.Errorf("approvalSel = %d after a notch back up, want 0", got)
	}

	if got := wheelAt(t, m, tea.MouseWheelUp, y).approvalSel.selected; got != 0 {
		t.Errorf("approvalSel = %d after a notch up on Allow, want it clamped at 0", got)
	}
	end := m
	for range last + 5 {
		end = wheelAt(t, end, tea.MouseWheelDown, y)
	}
	if end.approvalSel.selected != last {
		t.Errorf("approvalSel = %d after rolling past Cancel, want it clamped at the last row (%d)",
			end.approvalSel.selected, last)
	}
	if got := step(t, end, keyDown()).approvalSel.selected; got != last {
		t.Errorf("approvalSel = %d after ↓ on the last row, want these keys to clamp there too", got)
	}
}

// The same for the ask offering, which shares the rectangle and the handler with the menu above.
func TestPromptWheelWalksTheAskOffering(t *testing.T) {
	t.Parallel()
	choices := []string{"left", "middle", "right"}
	m := askPaneModel(t, domain.AskRequest{Question: "which way?", Choices: choices})
	_, y := promptRect(t, m)
	last := len(choices) - 1

	down := wheelAt(t, m, tea.MouseWheelDown, y)
	if down.askSel.selected != 1 {
		t.Fatalf("askSel = %d after one notch down, want 1", down.askSel.selected)
	}
	if got := wheelAt(t, down, tea.MouseWheelUp, y).askSel.selected; got != 0 {
		t.Errorf("askSel = %d after a notch back up, want 0", got)
	}

	if got := wheelAt(t, m, tea.MouseWheelUp, y).askSel.selected; got != 0 {
		t.Errorf("askSel = %d after a notch up on the first choice, want it clamped at 0", got)
	}
	end := m
	for range last + 5 {
		end = wheelAt(t, end, tea.MouseWheelDown, y)
	}
	if end.askSel.selected != last {
		t.Errorf("askSel = %d after rolling past the last choice, want it clamped at %d",
			end.askSel.selected, last)
	}
}

// The D5 asymmetry, pinned: ↑/↓ give the offering up the moment a draft answer is typed, because
// those keys double as the textarea's cursor keys — a wheel has no such second duty, so the notch
// walks the choices whether or not the box holds a draft.
func TestPromptWheelWalksTheOfferingWithADraftTyped(t *testing.T) {
	t.Parallel()
	m := askPaneModel(t, domain.AskRequest{Question: "which way?", Choices: []string{"left", "middle", "right"}})
	m = typeInput(t, m, "neither, actually")
	if m.input.Value() == "" {
		t.Fatal("the draft did not reach the input box; the asymmetry has nothing to assert against")
	}
	_, y := promptRect(t, m)

	after := wheelAt(t, m, tea.MouseWheelDown, y)

	if after.askSel.selected != 1 {
		t.Errorf("askSel = %d after a notch down with a draft typed, want the wheel to walk anyway (1)",
			after.askSel.selected)
	}
	if got := step(t, m, keyDown()).askSel.selected; got != 0 {
		t.Errorf("askSel = %d after ↓ with a draft typed, want the arrows to stay the textarea's (0)", got)
	}
	if after.input.Value() != m.input.Value() {
		t.Errorf("the draft became %q, want the notch to leave it at %q", after.input.Value(), m.input.Value())
	}
}

// The soft-modal floor: a notch OUTSIDE the box scrolls the transcript and moves neither pane's
// highlight, which is what makes "the pane under the pointer owns the notch" compatible with these
// two panes leaving the surface beneath them alive.
func TestPromptWheelOutsideTheBoxScrollsTheTranscript(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		build func(t *testing.T) Model
		sel   func(Model) (int, int) // the two decision cursors, whichever pane is up
	}{
		{
			name:  "an approval menu",
			build: approvalPaneModel,
			sel:   func(m Model) (int, int) { return m.approvalSel.selected, m.askSel.selected },
		},
		{
			name: "an ask offering",
			build: func(t *testing.T) Model {
				t.Helper()
				return askPaneModel(t, domain.AskRequest{
					Question: "which way?",
					Choices:  []string{"left", "middle", "right"},
				})
			},
			sel: func(m Model) (int, int) { return m.approvalSel.selected, m.askSel.selected },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := tc.build(t)
			paneTop, inside := promptRect(t, m)
			if paneTop == 0 {
				t.Fatal("the pane starts on the first row; there is no transcript above it to aim at")
			}
			m = wheelAt(t, m, tea.MouseWheelDown, inside) // off the first row, so a stray move would show
			wantApproval, wantAsk := tc.sel(m)

			off := wheelAt(t, m, tea.MouseWheelUp, paneTop-1)

			gotApproval, gotAsk := tc.sel(off)
			if gotApproval != wantApproval || gotAsk != wantAsk {
				t.Errorf("cursors moved to (%d, %d), want them left at (%d, %d)",
					gotApproval, gotAsk, wantApproval, wantAsk)
			}
			if off.viewport.YOffset() == m.viewport.YOffset() {
				t.Errorf("the transcript stayed at %d; a notch outside the box is still the transcript's",
					off.viewport.YOffset())
			}
		})
	}
}

// The wheel walks and ␣ ticks: a notch over a multi-select question moves the highlight and leaves
// the checked set exactly as the human left it.
func TestPromptWheelLeavesTheCheckedSetAlone(t *testing.T) {
	t.Parallel()
	m := askPaneModel(t, domain.AskRequest{
		Question:    "which files?",
		Choices:     []string{"one", "two", "three"},
		MultiSelect: true,
	})
	m = step(t, m, keySpace()) // tick the first row, so an overwritten set would show
	before := append([]bool(nil), m.askChecked...)
	if len(before) != 3 || !before[0] {
		t.Fatalf("askChecked = %v, want the first of three rows ticked", before)
	}
	_, y := promptRect(t, m)

	after := wheelAt(t, m, tea.MouseWheelDown, y)

	if after.askSel.selected != 1 {
		t.Errorf("askSel = %d after one notch down, want 1", after.askSel.selected)
	}
	for i, want := range before {
		if after.askChecked[i] != want {
			t.Fatalf("askChecked = %v after the notch, want it left at %v", after.askChecked, before)
		}
	}
}

// A question offering no choices has no highlight to walk, and the notch is still the pane's: it is
// swallowed, moves nothing, panics on nothing, and never reaches the transcript behind the box.
func TestPromptWheelOverAChoicelessQuestion(t *testing.T) {
	t.Parallel()
	m := askPaneModel(t, domain.AskRequest{Question: "what colour?"})
	_, y := promptRect(t, m)

	after := wheelAt(t, m, tea.MouseWheelDown, y)

	if after.askSel.selected != 0 {
		t.Errorf("askSel = %d, want a question with no choices to leave it at 0", after.askSel.selected)
	}
	if after.viewport.YOffset() != m.viewport.YOffset() {
		t.Errorf("the transcript scrolled to %d; a notch inside the box is the pane's whether or not it has rows",
			after.viewport.YOffset())
	}
}

// ----------------------------------------------------------------------------
// Clicking the ask prompt (mouse.go, ask.go)
// ----------------------------------------------------------------------------

// askClickModel raises a question the pointer can be aimed at and hands back the reply channel with
// it: what a click SENDS is only provable at the other end of the rendezvous the blocked ask_user
// tool is waiting on (newAskModel), so every test below reads its answer from there rather than from
// a field on the Model.
func askClickModel(t *testing.T, req domain.AskRequest) (Model, chan domain.AskAnswer) {
	t.Helper()
	m, reply := newAskModel(t, req)
	if _, _, ok := m.frameSpans().pane(panePrompt); !ok {
		t.Fatal("the ask pane is not on the frame; there is nothing to aim at")
	}
	return m, reply
}

// sentAnswer is what the worker received, if anything: the channel is buffered (cap 1) and the send
// is synchronous, so a read that finds it empty right after an Update proves nothing was sent.
func sentAnswer(t *testing.T, reply chan domain.AskAnswer) (string, bool) {
	t.Helper()
	select {
	case a := <-reply:
		return a.Text, true
	default:
		return "", false
	}
}

// The pointer takes two clicks to answer a question, and the first one only moves the highlight
// (call J, owner 2026-09-06): a click on an offered answer seats the ❯ on it and arms it, and the
// SECOND click on that same row is the ⏎ — the label reaches the blocked worker.
func TestAskClickHighlightsThenTheSecondClickSends(t *testing.T) {
	t.Parallel()
	m, reply := askClickModel(t, domain.AskRequest{
		Question: "which way?",
		Choices:  []string{"left", "middle", "right"},
	})
	x, y := frameCell(t, m, "middle")

	m = step(t, m, leftClick(x, y))

	if m.askSel.selected != 1 {
		t.Fatalf("askSel = %d after a click on the second answer, want the highlight seated on 1", m.askSel.selected)
	}
	if !m.clickArmed.holds(panePrompt, 1) {
		t.Errorf("the click armed %+v, want the row it highlighted", m.clickArmed)
	}
	if answer, sent := sentAnswer(t, reply); sent {
		t.Fatalf("the FIRST click sent %q; a single click may never answer a question", answer)
	}
	if m.state != stateAwaitingAsk {
		t.Fatalf("state = %v after one click, want the question still up", m.state)
	}

	m, cmd := stepCmd(t, m, leftClick(x, y))

	answer, sent := sentAnswer(t, reply)
	if !sent {
		t.Fatal("the second click on the highlighted row sent nothing")
	}
	if answer != "middle" {
		t.Errorf("the worker received %q, want the clicked answer %q", answer, "middle")
	}
	if cmd == nil {
		t.Error("the click dropped submitAnswer's Cmd; the spinner tick it re-arms has to survive a click")
	}
	if m.state != stateRunning {
		t.Errorf("state = %v after the answer, want running", m.state)
	}
	if m.clickArmed.ok {
		t.Errorf("the arm outlived the answer: %+v", m.clickArmed)
	}
}

// The ask pane's arming latch gates the SENDING click exactly as it gates ⏎: before the pane arms,
// the first click still seats the highlight and arms the row (it sends nothing), but the second is
// swallowed — and it leaves the row armed, so the first click after the arm sends without costing
// the human a third.
func TestAskClickSendsNothingUntilThePaneArms(t *testing.T) {
	t.Parallel()
	m, reply := newUnarmedAskModel(t, domain.AskRequest{
		Question: "which way?",
		Choices:  []string{"left", "middle", "right"},
	})
	if _, _, ok := m.frameSpans().pane(panePrompt); !ok {
		t.Fatal("the ask pane is not on the frame; there is nothing to aim at")
	}
	x, y := frameCell(t, m, "middle")

	m = step(t, m, leftClick(x, y))
	if m.askSel.selected != 1 {
		t.Fatalf("askSel = %d after a click before the arm, want the highlight seated on 1", m.askSel.selected)
	}
	m = step(t, m, leftClick(x, y))

	if answer, sent := sentAnswer(t, reply); sent {
		t.Fatalf("a click sent %q with the pane's sending keys still dead", answer)
	}
	if m.state != stateAwaitingAsk {
		t.Fatalf("state = %v after the swallowed click, want the question still up", m.state)
	}
	if !m.clickArmed.holds(panePrompt, 1) {
		t.Errorf("the swallowed click dropped the arm (%+v); the latch must not cost a third click", m.clickArmed)
	}

	m = armAsk(t, m)
	step(t, m, leftClick(x, y))

	if answer, sent := sentAnswer(t, reply); !sent || answer != "middle" {
		t.Errorf("the first click after the arm sent %q (sent=%v), want %q", answer, sent, "middle")
	}
}

// The pane's OWN default highlight is not an answer the pointer gave, so a click on the first choice
// — the one the ❯ already sits on — arms it and sends nothing. It is the whole point of the arm: two
// clicks always, whatever the keyboard or the pane left highlighted (call J).
func TestAskClickOnTheDefaultHighlightArmsAndSendsNothing(t *testing.T) {
	t.Parallel()
	m, reply := askClickModel(t, domain.AskRequest{
		Question: "which way?",
		Choices:  []string{"left", "middle", "right"},
	})
	if m.askSel.highlight(3) != 0 {
		t.Fatalf("setup: the highlight starts on %d, want the first choice", m.askSel.highlight(3))
	}
	x, y := frameCell(t, m, "left")

	m = step(t, m, leftClick(x, y))

	if answer, sent := sentAnswer(t, reply); sent {
		t.Fatalf("a first click on the default-highlighted answer sent %q", answer)
	}
	if !m.clickArmed.holds(panePrompt, 0) {
		t.Errorf("the click armed %+v, want the default row it landed on", m.clickArmed)
	}

	m = step(t, m, leftClick(x, y))

	if answer, sent := sentAnswer(t, reply); !sent || answer != "left" {
		t.Errorf("the second click sent %q (sent=%v), want %q", answer, sent, "left")
	}
}

// On a MULTI-SELECT question the first click does what ␣ does as well as what ↑/↓ do: it ticks the
// row it highlights. The second click on that row sends the TICKED SET, which is submitAnswer's own
// rule rather than a second one written for the pointer.
func TestAskClickTicksAMultiSelectRowThenSendsTheSet(t *testing.T) {
	t.Parallel()
	m, reply := askClickModel(t, domain.AskRequest{
		Question:    "which findings?",
		Choices:     []string{"the nil check", "the missing layout call", "the empty path"},
		MultiSelect: true,
	})
	x, y := frameCell(t, m, "the missing layout call")

	m = step(t, m, leftClick(x, y))

	if !m.askChecked[1] {
		t.Errorf("askChecked = %v after a click on the second finding, want its box ticked", m.askChecked)
	}
	if m.askChecked[0] || m.askChecked[2] {
		t.Errorf("askChecked = %v; the click ticked a row it did not land on", m.askChecked)
	}
	if m.askSel.selected != 1 {
		t.Errorf("askSel = %d, want the highlight on the row the click ticked", m.askSel.selected)
	}
	if answer, sent := sentAnswer(t, reply); sent {
		t.Fatalf("the ticking click sent %q", answer)
	}

	m = step(t, m, leftClick(x, y))

	answer, sent := sentAnswer(t, reply)
	if !sent {
		t.Fatal("the second click on the ticked row sent nothing")
	}
	if answer != "the missing layout call" {
		t.Errorf("the worker received %q, want the one ticked label", answer)
	}
}

// The empty-box guard askChoiceKey makes for the arrows is the pointer's too (call G): the moment the
// human types, the offering is no longer what ⏎ would send, so a click on a choice row is swallowed —
// the highlight stays dropped and the draft in the box is untouched.
func TestAskClickIsSwallowedWhileTheBoxHoldsText(t *testing.T) {
	t.Parallel()
	m, reply := askClickModel(t, domain.AskRequest{
		Question: "which way?",
		Choices:  []string{"left", "middle", "right"},
	})
	x, y := frameCell(t, m, "middle")
	m = typeInput(t, m, "my own answer")

	m = step(t, m, leftClick(x, y))

	if m.input.Value() != "my own answer" {
		t.Errorf("the box reads %q after a click on a choice, want the draft untouched", m.input.Value())
	}
	if m.clickArmed.ok {
		t.Errorf("the swallowed click armed %+v; nothing on this pane is armable while the box holds text", m.clickArmed)
	}
	if answer, sent := sentAnswer(t, reply); sent {
		t.Fatalf("a click while the box holds text sent %q", answer)
	}
}

// A question offering no choices has no row to name, and a click inside its box does nothing at all —
// it is still the pane's, so nothing under it is selected either.
func TestAskClickOnAChoicelessQuestionDoesNothing(t *testing.T) {
	t.Parallel()
	m, reply := askClickModel(t, domain.AskRequest{Question: "what should it be called?"})
	_, y := promptRect(t, m)

	m = step(t, m, leftClick(4, y))

	if m.state != stateAwaitingAsk {
		t.Errorf("state = %v, want the question still up", m.state)
	}
	if m.transcriptSel.active {
		t.Error("a click inside the pane armed a transcript selection")
	}
	if answer, sent := sentAnswer(t, reply); sent {
		t.Fatalf("a click on a choiceless question sent %q", answer)
	}
}

// A click OUTSIDE the box is not the pane's (call C as the owner narrowed it, 2026-09-06). It may not
// cancel the question — that stays esc's — but it is otherwise the frame's own click, so the two
// rectangles the human always has stay reachable for as long as a question stands: the transcript
// takes a drag, and the answer box takes a caret seat, which is what inputEditable promises at an ask.
func TestAskClickOutsideTheBoxReachesTheTranscriptAndThePrompt(t *testing.T) {
	t.Parallel()
	reply := make(chan domain.AskAnswer, 1)
	m := step(t, modelWithTranscript(t, "hello world"), askReqMsg{
		Request: domain.AskRequest{Question: "which way?", Choices: []string{"left", "middle", "right"}},
		Reply:   reply,
	})
	if m.state != stateAwaitingAsk {
		t.Fatalf("state = %v, want the question up", m.state)
	}
	paneTop, _ := promptRect(t, m)
	row := promptRow(t, m)
	if row >= paneTop {
		t.Fatalf("the user block is drawn on row %d, at or inside the pane at %d; nothing outside the box to aim at", row, paneTop)
	}

	m = step(t, m, leftClick(0, row))
	m = step(t, m, leftDrag(m.viewport.Width(), row))

	if !m.transcriptSel.active {
		t.Fatal("a drag over the transcript armed no selection; the question must not swallow the rows above it")
	}
	got := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
	if want := defaultGlyphs.user + " hello world"; got != want {
		t.Errorf("selected text = %q, want %q", got, want)
	}

	m = typeInput(t, m, "my own answer")
	x0, y0, _, _ := m.inputContentRect()

	m = step(t, m, leftClick(x0+4, y0))

	if col := m.input.Column(); col != 4 {
		t.Errorf("caret column = %d after a click on the answer box, want 4", col)
	}
	if !m.sel.active {
		t.Error("the click on the answer box armed no prompt selection; the caret seat is the prompt's")
	}
	if m.input.Value() != "my own answer" {
		t.Errorf("the box reads %q, want the draft untouched by the seating click", m.input.Value())
	}

	if m.state != stateAwaitingAsk || m.pendingAsk == nil {
		t.Fatalf("state = %v (pending question: %v), want the question still up after both clicks", m.state, m.pendingAsk != nil)
	}
	if _, _, ok := m.frameSpans().pane(panePrompt); !ok {
		t.Error("the ask pane left the frame; an outside click may not dismiss it")
	}
	if answer, sent := sentAnswer(t, reply); sent {
		t.Fatalf("a click outside the box sent %q", answer)
	}
}

// ----------------------------------------------------------------------------
// Clicking the approval prompt (mouse.go, approval.go)
// ----------------------------------------------------------------------------

// approvalClickModel raises a tool call over a screenful of transcript and hands back the rendezvous
// channel with it: what a click RULES is only provable at the other end of the channel the blocked
// tool is waiting on, so every test below reads the decision from there rather than from a field on
// the Model. The transcript above the pane is the surface an outside click has to keep reaching.
func approvalClickModel(t *testing.T) (Model, chan domain.ApprovalDecision) {
	t.Helper()
	reply := make(chan domain.ApprovalDecision, 1)
	m := step(t, streamOneScreen(t, newTestModel(t)), approvalReqMsg{
		Request: domain.ApprovalRequest{Tool: "write_file", Reason: "it overwrites a tracked file", CacheKey: ordinaryGateKey},
		Reply:   reply,
	})
	if m.state != stateAwaitingApproval {
		t.Fatalf("state = %v, want the call waiting on the human", m.state)
	}
	if _, _, ok := m.frameSpans().pane(panePrompt); !ok {
		t.Fatal("the approval pane is not on the frame; there is nothing to aim at")
	}
	return m, reply
}

// sentDecision is what the blocked tool received, if anything: the channel is buffered (cap 1) and
// the send is synchronous, so a read that finds it empty right after an Update proves nothing was
// ruled.
func sentDecision(t *testing.T, reply chan domain.ApprovalDecision) (domain.ApprovalDecision, bool) {
	t.Helper()
	select {
	case d := <-reply:
		return d, true
	default:
		return "", false
	}
}

// The pointer takes two clicks to rule on a call, and the first one only moves the highlight (call J,
// owner 2026-09-06): a click on Deny seats the ❯ on it and arms it, and the SECOND click on that same
// row is the ⏎ — the decision reaches the blocked tool.
func TestApprovalClickHighlightsThenTheSecondClickRules(t *testing.T) {
	t.Parallel()
	m, reply := approvalClickModel(t)
	m = armApproval(t, m)
	const denyRow = 2
	x, y := frameCell(t, m, "Deny")

	m = step(t, m, leftClick(x, y))

	if got := m.approvalSel.highlight(approvalMenuLen(t, m)); got != denyRow {
		t.Fatalf("approvalSel = %d after a click on Deny, want the highlight seated on %d", got, denyRow)
	}
	if !m.clickArmed.holds(panePrompt, denyRow) {
		t.Errorf("the click armed %+v, want the row it highlighted", m.clickArmed)
	}
	if d, sent := sentDecision(t, reply); sent {
		t.Fatalf("the FIRST click ruled %q; a single click may never answer an approval", d)
	}
	if m.state != stateAwaitingApproval {
		t.Fatalf("state = %v after one click, want the call still up", m.state)
	}

	m, cmd := stepCmd(t, m, leftClick(x, y))

	d, sent := sentDecision(t, reply)
	if !sent {
		t.Fatal("the second click on the highlighted row ruled nothing")
	}
	if d != domain.ApprovalDeny {
		t.Errorf("the tool received %q, want the clicked row's decision %q", d, domain.ApprovalDeny)
	}
	if cmd == nil {
		t.Error("the click dropped sendApproval's Cmd; the spinner tick it re-arms has to survive a click")
	}
	if m.state != stateRunning {
		t.Errorf("state = %v after the decision, want running", m.state)
	}
	if m.clickArmed.ok {
		t.Errorf("the arm outlived the decision: %+v", m.clickArmed)
	}
}

// The pane's OWN default highlight is not a decision anybody gave, so a click on Allow — the row the
// ❯ already sits on when the pane opens — arms it and grants nothing. On this surface that is the
// whole point of the arm: one click can never run a tool call, whatever the highlight was left on.
func TestApprovalClickOnTheDefaultHighlightArmsAndGrantsNothing(t *testing.T) {
	t.Parallel()
	m, reply := approvalClickModel(t)
	m = armApproval(t, m)
	if m.approvalSel.highlight(approvalMenuLen(t, m)) != 0 {
		t.Fatalf("setup: the pane opened on row %d, want Allow", m.approvalSel.highlight(approvalMenuLen(t, m)))
	}
	x, y := frameCell(t, m, "Allow")

	m = step(t, m, leftClick(x, y))

	if d, sent := sentDecision(t, reply); sent {
		t.Fatalf("a first click on the default-highlighted Allow granted %q", d)
	}
	if !m.clickArmed.holds(panePrompt, 0) {
		t.Errorf("the click armed %+v, want the default row it landed on", m.clickArmed)
	}

	m = step(t, m, leftClick(x, y))

	if d, sent := sentDecision(t, reply); !sent || d != domain.ApprovalAllow {
		t.Errorf("the second click ruled %q (sent=%v), want %q", d, sent, domain.ApprovalAllow)
	}
}

// The pane's arming latch gates the activating click exactly as it gates ⏎ (call D): before the
// approvalArmedMsg tick lands, the highlight still MOVES — the pointer's ↑/↓ are outside the latch —
// but the second click on the armed row rules nothing. The arm survives it, so the first click after
// the tick takes the row rather than a third one.
func TestApprovalClickBeforeTheLatchRulesNothing(t *testing.T) {
	t.Parallel()
	m, reply := approvalClickModel(t)
	if m.approvalArmed {
		t.Fatal("setup: the pane armed itself; there is no latch left to assert against")
	}
	x, y := frameCell(t, m, "Deny")

	m = step(t, m, leftClick(x, y))

	if got := m.approvalSel.highlight(approvalMenuLen(t, m)); got != 2 {
		t.Fatalf("approvalSel = %d before the latch, want the highlight to move anyway (2)", got)
	}

	m = step(t, m, leftClick(x, y))

	if d, sent := sentDecision(t, reply); sent {
		t.Fatalf("a click ruled %q with the pane's keys still dead", d)
	}
	if !m.clickArmed.holds(panePrompt, 2) {
		t.Errorf("the swallowed click dropped the arm (%+v); the latch must not cost a third click", m.clickArmed)
	}

	m = armApproval(t, m)
	m = step(t, m, leftClick(x, y))

	if d, sent := sentDecision(t, reply); !sent || d != domain.ApprovalDeny {
		t.Errorf("the first click after the tick ruled %q (sent=%v), want %q", d, sent, domain.ApprovalDeny)
	}
}

// The Cancel row stops the in-flight worker, which is what ⏎ on it already does (resolveApproval) —
// and it takes two clicks like every other row. The prompt stays up until the worker reports back.
func TestApprovalClickOnCancelStopsTheWorker(t *testing.T) {
	t.Parallel()
	m, reply := approvalClickModel(t)
	m = armApproval(t, m)
	cancelled := startStubWorker(t, &m)
	x, y := frameCell(t, m, "Cancel")

	m = step(t, m, leftClick(x, y))

	if cancelled() {
		t.Fatal("the FIRST click on Cancel stopped the worker; it may only move the highlight")
	}

	m = step(t, m, leftClick(x, y))

	if !cancelled() {
		t.Error("the second click on Cancel did not stop the worker")
	}
	if d, sent := sentDecision(t, reply); sent {
		t.Errorf("the Cancel row ruled %q; it decides nothing", d)
	}
	if m.state != stateAwaitingApproval {
		t.Errorf("state = %v, want the prompt standing until the worker reports back", m.state)
	}
}

// A click OUTSIDE the box is not the pane's (call C as the owner narrowed it, 2026-09-06). It may not
// cancel the call — that stays esc's — but it is otherwise the frame's own click, so the transcript
// the human reads the call's context in keeps taking a drag for as long as the pane stands.
func TestApprovalClickOutsideTheBoxLeavesTheCallStanding(t *testing.T) {
	t.Parallel()
	m, reply := approvalClickModel(t)
	m = armApproval(t, m)
	paneTop, _ := promptRect(t, m)
	_, row := frameCell(t, m, "a streamed line of reply")
	if row >= paneTop {
		t.Fatalf("the transcript's first line is drawn on row %d, at or inside the pane at %d", row, paneTop)
	}

	m = step(t, m, leftClick(0, row))
	m = step(t, m, leftDrag(m.viewport.Width(), row))

	if !m.transcriptSel.active {
		t.Error("a drag over the transcript armed no selection; the pane must not swallow the rows above it")
	}
	if d, sent := sentDecision(t, reply); sent {
		t.Fatalf("a click outside the box ruled %q", d)
	}
	if m.state != stateAwaitingApproval || m.pending == nil {
		t.Fatalf("state = %v (pending call: %v), want the call still up", m.state, m.pending != nil)
	}
	if _, _, ok := m.frameSpans().pane(panePrompt); !ok {
		t.Error("the approval pane left the frame; an outside click may not dismiss it")
	}
}

// ----------------------------------------------------------------------------
// Mouse in the "/" | "@" autocomplete dropdown (autocomplete.go)
// ----------------------------------------------------------------------------

// dropdownPaneModel opens the autocomplete menu draft summons over a screenful of transcript, on a
// window with room for both. The transcript is the point: this dropdown is the frame's one NON-modal
// overlay, so every notch has to be checked against lines that WOULD have scrolled — the ones inside
// its box for having been left alone, the ones outside it for having scrolled as they always did.
func dropdownPaneModel(t *testing.T, opts Options, draft string) Model {
	t.Helper()
	m := modelWithOverlayRoomAt(t, 100, 30, opts)
	if strings.HasPrefix(draft, "@") {
		m = warmFiles(t, m) // the "@" menu filters the listing the off-loop walk landed
	}
	m.input.SetValue(draft)
	m.autocomplete = m.computeAutocomplete(m.caretByteOffset())
	m.layout()
	if len(m.autocomplete.items) < 3 {
		t.Fatalf("the %q menu opened %d rows; the walk needs a list to walk", draft, len(m.autocomplete.items))
	}
	return m
}

// fileDropdownOpts is testOpts pointed at a workspace holding more files than a notch needs, so the
// "@" menu has a list of its own rather than borrowing the repo's.
func fileDropdownOpts(t *testing.T) Options {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"alpha.go", "beta.go", "gamma.go", "delta.go", "epsilon.go"} {
		mustWrite(t, filepath.Join(dir, name), "package main")
	}
	opts := testOpts
	opts.Workspace = dir
	return opts
}

// dropdownRect is where the open menu is drawn — the rectangle item 2 of the pane-wheel plan
// published for it — and a row squarely inside it for a notch to be aimed at.
func dropdownRect(t *testing.T, m Model) (paneTop, inside int) {
	t.Helper()
	y0, h, ok := m.frameSpans().pane(paneDropdown)
	if !ok {
		t.Fatal("the open dropdown is not on the frame")
	}
	return y0, y0 + h/2
}

// A notch over the "/" menu walks its highlight one row and CLAMPS at both ends, where its own ↑/↓
// WRAP (listWrapsAround, autocompleteKey). Both answers are asserted at both ends, so the deliberate
// difference between the gestures cannot drift into an accident.
func TestDropdownWheelWalksTheSlashMenu(t *testing.T) {
	t.Parallel()
	m := dropdownPaneModel(t, testOpts, "/")
	_, y := dropdownRect(t, m)
	last := len(m.autocomplete.items) - 1

	down := wheelAt(t, m, tea.MouseWheelDown, y)
	if down.autocomplete.selected != 1 {
		t.Fatalf("selected = %d after one notch down, want 1", down.autocomplete.selected)
	}
	if got := wheelAt(t, down, tea.MouseWheelUp, y).autocomplete.selected; got != 0 {
		t.Errorf("selected = %d after a notch back up, want 0", got)
	}

	if got := wheelAt(t, m, tea.MouseWheelUp, y).autocomplete.selected; got != 0 {
		t.Errorf("selected = %d after a notch up on the first row, want it clamped at 0", got)
	}
	if got := step(t, m, keyUp()).autocomplete.selected; got != last {
		t.Errorf("selected = %d after ↑ on the first row, want the keys to wrap to %d", got, last)
	}

	end := m
	for range last + 5 {
		end = wheelAt(t, end, tea.MouseWheelDown, y)
	}
	if end.autocomplete.selected != last {
		t.Errorf("selected = %d after rolling past the last row, want it clamped at %d",
			end.autocomplete.selected, last)
	}
	if got := step(t, end, keyDown()).autocomplete.selected; got != 0 {
		t.Errorf("selected = %d after ↓ on the last row, want the keys to wrap to 0", got)
	}
}

// The "@" file menu is the same overlay over a different namespace, and it answers the notch the same
// way — the handler branches on neither kind, and this is what says so.
func TestDropdownWheelWalksTheFileMenu(t *testing.T) {
	t.Parallel()
	m := dropdownPaneModel(t, fileDropdownOpts(t), "@")
	if m.autocomplete.kind != acFile {
		t.Fatalf("the draft opened the %v menu, want the file menu", m.autocomplete.kind)
	}
	_, y := dropdownRect(t, m)
	last := len(m.autocomplete.items) - 1

	down := wheelAt(t, m, tea.MouseWheelDown, y)
	if down.autocomplete.selected != 1 {
		t.Fatalf("selected = %d after one notch down, want 1", down.autocomplete.selected)
	}
	if got := wheelAt(t, m, tea.MouseWheelUp, y).autocomplete.selected; got != 0 {
		t.Errorf("selected = %d after a notch up on the first file, want it clamped at 0", got)
	}

	end := m
	for range last + 5 {
		end = wheelAt(t, end, tea.MouseWheelDown, y)
	}
	if end.autocomplete.selected != last {
		t.Errorf("selected = %d after rolling past the last file, want it clamped at %d",
			end.autocomplete.selected, last)
	}
}

// Above the menu the transcript still owns the wheel. This is the whole of what keeps the dropdown's
// posture unchanged: it is the one overlay the human is still typing underneath, so it claims the
// notches inside its own rectangle and gives every other one up to the surface behind it.
func TestDropdownWheelAboveTheMenuScrollsTheTranscript(t *testing.T) {
	t.Parallel()
	m := dropdownPaneModel(t, testOpts, "/")
	paneTop, inside := dropdownRect(t, m)
	if paneTop == 0 {
		t.Fatal("the menu starts on the first row; there is no transcript above it to aim at")
	}
	m = wheelAt(t, m, tea.MouseWheelDown, inside) // off the first row, so a stray move would show

	off := wheelAt(t, m, tea.MouseWheelUp, paneTop-1)

	if off.autocomplete.selected != m.autocomplete.selected {
		t.Errorf("a notch above the menu moved the highlight to %d, want it left at %d",
			off.autocomplete.selected, m.autocomplete.selected)
	}
	if off.viewport.YOffset() == m.viewport.YOffset() {
		t.Errorf("the transcript stayed at %d; a notch outside the menu is still the transcript's",
			off.viewport.YOffset())
	}
}

// A notch MOVES THE HIGHLIGHT AND NOTHING ELSE: the menu stays open on the same rows and the draft in
// the box is untouched. The overlay is re-derived from that draft on the next keystroke
// (recomputeAutocomplete), so a wheel that filtered, spliced or dismissed would be undoing work the
// human never asked for.
func TestDropdownWheelLeavesTheMenuAndTheDraftAlone(t *testing.T) {
	t.Parallel()
	m := dropdownPaneModel(t, testOpts, "/c")
	_, y := dropdownRect(t, m)

	after := wheelAt(t, m, tea.MouseWheelDown, y)

	if !after.autocomplete.active {
		t.Fatal("the notch dismissed the menu")
	}
	if len(after.autocomplete.items) != len(m.autocomplete.items) {
		t.Errorf("the menu offers %d rows after the notch, want the %d it opened with",
			len(after.autocomplete.items), len(m.autocomplete.items))
	}
	if after.input.Value() != m.input.Value() {
		t.Errorf("the draft became %q, want the notch to leave it at %q", after.input.Value(), m.input.Value())
	}
	if after.autocomplete.selected != 1 {
		t.Errorf("selected = %d, want the notch to have moved the highlight and nothing else", after.autocomplete.selected)
	}
}

// The chain's order, stated where it is decided: with a menu frozen on the frame beneath a modal
// decision pane, a notch inside the PROMPT's rectangle is the prompt's. The two rectangles live in
// different slots and cannot overlap, and today the fold that raises either prompt clears the menu
// outright (dismissAutocomplete) — so this asserts the routing itself, against a frame assembled by
// hand, rather than leaving the order resting on that clearing.
func TestDropdownWheelYieldsToAModalPrompt(t *testing.T) {
	t.Parallel()
	open := dropdownPaneModel(t, testOpts, "/")
	m := step(t, open, approvalReqMsg{
		Request: domain.ApprovalRequest{Tool: "write_file", Reason: "it overwrites a tracked file", CacheKey: ordinaryGateKey},
		Reply:   make(chan domain.ApprovalDecision, 1),
	})
	m.autocomplete = open.autocomplete // the frozen menu the fold cleared
	m.layout()
	_, inPrompt := promptRect(t, m)

	after := wheelAt(t, m, tea.MouseWheelDown, inPrompt)

	if after.approvalSel.selected != 1 {
		t.Errorf("approvalSel = %d after a notch inside the prompt, want the prompt to have taken it (1)",
			after.approvalSel.selected)
	}
	if after.autocomplete.selected != 0 {
		t.Errorf("the dropdown's highlight moved to %d, want a notch in the prompt's box to leave it at 0",
			after.autocomplete.selected)
	}
}

// dropdownItemRow reports which of the open menu's rows carries value — the index the highlight is
// asserted against, read off the menu itself rather than counted out of the alphabetical table by
// hand, so a new verb cannot quietly move what these cases are aiming at.
func dropdownItemRow(t *testing.T, m Model, value string) int {
	t.Helper()
	for i, it := range m.autocomplete.items {
		if it.value == value {
			return i
		}
	}
	t.Fatalf("the open menu offers no %q row; it offers %d", value, len(m.autocomplete.items))
	return 0
}

// The pointer takes two clicks to answer the dropdown, and the first one only moves the highlight
// (call J, owner 2026-09-06). The row clicked is /color-scheme — a verb that takes arguments and does not
// run bare, so its accept SPLICES "/color-scheme " into the box (acceptAutocomplete) and the box is where
// the answer can be read. It is also why an unconditional accept on the first press would be a
// defect rather than a shortcut: the menu opens on /clear, whose accept throws the session away.
func TestDropdownClickHighlightsThenTheSecondClickAccepts(t *testing.T) {
	t.Parallel()
	m := dropdownPaneModel(t, testOpts, "/")
	want := dropdownItemRow(t, m, "color-scheme")
	if want == m.autocomplete.selected {
		t.Fatalf("/color-scheme is already the highlighted row (%d); the case needs a row the pane did not pick", want)
	}
	x, y := frameCell(t, m, "/color-scheme")

	m = step(t, m, leftClick(x, y))

	if m.autocomplete.selected != want {
		t.Fatalf("selected = %d after a click on /color-scheme, want the highlight seated on %d", m.autocomplete.selected, want)
	}
	if !m.clickArmed.holds(paneDropdown, want) {
		t.Errorf("the click armed %+v, want the row it highlighted", m.clickArmed)
	}
	if !m.autocomplete.active {
		t.Fatal("the first click closed the menu; a single click may never accept from it")
	}
	if m.input.Value() != "/" {
		t.Errorf("the box reads %q after one click, want the draft untouched", m.input.Value())
	}

	m = step(t, m, leftClick(x, y))

	if m.input.Value() != "/color-scheme " {
		t.Fatalf("the box reads %q after the second click, want tab's own splice %q", m.input.Value(), "/color-scheme ")
	}
	if m.autocomplete.active {
		t.Error("the accept left the menu open")
	}
	if m.clickArmed.ok {
		t.Errorf("the arm outlived the accept: %+v", m.clickArmed)
	}
}

// The first click on a row below the window's middle leaves the rows where they were
// (apogee-slash-dropdown-click-recentre): the ❯ lands on the very screen row the pointer is on, so a
// second click at the same position accepts /confine instead of whichever row a re-centred window
// slid under the pointer.
func TestDropdownClickBelowTheMiddleKeepsTheRowUnderThePointer(t *testing.T) {
	t.Parallel()
	m := dropdownPaneModel(t, testOpts, "/")
	x, y := frameCell(t, m, "/confine")

	m = step(t, m, leftClick(x, y))

	if line := frameLine(t, m, y); !strings.Contains(line, "❯") || !strings.Contains(line, "/confine") {
		t.Fatalf("screen row %d reads %q after the click, want the ❯ on /confine under the pointer:\n%s",
			y, line, plain(m.View()))
	}

	m = step(t, m, leftClick(x, y))

	if m.input.Value() != "/confine " {
		t.Errorf("the box reads %q after the second click at the same position, want %q", m.input.Value(), "/confine ")
	}
}

// The activating click is the TAB spelling, unconditionally — never ⏎'s fall-through to submit on a
// token that is already fully typed (autocompleteExactMatch). With "/confine" typed out the keyboard
// ⏎ hands the draft to the box; the pointer, which has no other way to accept the row it is aiming
// at, splices it.
func TestDropdownClickAcceptsThroughAnExactMatchTheEnterKeyWouldDecline(t *testing.T) {
	t.Parallel()
	m := modelWithOverlayRoomAt(t, 100, 30, testOpts)
	m.input.SetValue("/confine")
	m.autocomplete = m.computeAutocomplete(m.caretByteOffset())
	m.layout()
	if !m.autocompleteExactMatch() {
		t.Fatal("the draft is not an exact match; this case is about the one ⏎ declines")
	}
	x, y := frameCell(t, m, "report or change auto mode's blast radius")

	m = step(t, m, leftClick(x, y))
	m = step(t, m, leftClick(x, y))

	if m.input.Value() != "/confine " {
		t.Errorf("the box reads %q after two clicks, want the tab splice %q", m.input.Value(), "/confine ")
	}
	if m.state != stateIdle {
		t.Errorf("state = %v, want the clicks to have completed the token rather than submitted it", m.state)
	}
}

// Inside the box but on no row — here the menu's own key legend — the click is the pane's and does
// nothing: no highlight moves, no arm is taken, and the menu stays exactly as it stood. Dismissal is
// reserved for a click OUTSIDE the rectangle, which is a different click entirely.
func TestDropdownClickOnTheHintRowDoesNothing(t *testing.T) {
	t.Parallel()
	m := dropdownPaneModel(t, testOpts, "/")
	x, y := frameCell(t, m, "esc dismiss")

	after := step(t, m, leftClick(x, y))

	if !after.autocomplete.active {
		t.Fatal("a click on the menu's own legend dismissed it")
	}
	if after.autocomplete.selected != m.autocomplete.selected {
		t.Errorf("selected = %d after a click on the legend, want it left at %d",
			after.autocomplete.selected, m.autocomplete.selected)
	}
	if after.clickArmed.ok {
		t.Errorf("a click on the pane's chrome armed a row: %+v", after.clickArmed)
	}
	if after.transcriptSel.active || after.sel.active {
		t.Error("the swallowed click armed a selection underneath the pane")
	}
}

// Outside the box the dropdown DISMISSES and lets the click CONTINUE down the chain (call C as the
// owner amended it, 2026-09-06). The click aimed at here is the one a human actually makes: into the
// chat box the menu hangs over. The menu closes AND the caret seats where they pointed — a
// dismiss-and-claim would have cost them the seat and left them clicking twice for it.
func TestDropdownClickInTheBoxDismissesTheMenuAndSeatsTheCaret(t *testing.T) {
	t.Parallel()
	m := dropdownPaneModel(t, testOpts, "/c")
	x0, y0, _, _ := m.inputContentRect()
	if _, _, ok := m.frameSpans().pane(paneDropdown); !ok {
		t.Fatal("the menu is not on the frame; there is nothing for the click to dismiss")
	}

	m = step(t, m, leftClick(x0+2, y0))

	if m.autocomplete.active {
		t.Fatal("the click in the box left the menu standing")
	}
	if m.input.Value() != "/c" {
		t.Errorf("the box reads %q, want the dismissing click to leave the draft alone", m.input.Value())
	}
	if col := m.input.Column(); col != 2 {
		t.Errorf("caret column = %d after the click, want 2 — the dismissal may not swallow the seat", col)
	}
	if !m.sel.active {
		t.Error("the click armed no prompt selection; the caret seat is the prompt's")
	}
	if m.transcriptSel.active {
		t.Error("the click armed a transcript selection as well as the caret seat")
	}
}

// With the menu SHUT, a click in the band it would have filled is nobody's but the transcript's: the
// open gate is asked before the rectangle (dropdownWheel's reason), so a handler cannot dismiss a
// menu that is not there — the skillRegion edge-trigger a dismissal clears survives untouched — or
// pay a layout() on every click in the program.
func TestClickWhereAClosedDropdownWouldStandDismissesNothing(t *testing.T) {
	t.Parallel()
	open := dropdownPaneModel(t, testOpts, "/")
	paneTop, h, ok := open.frameSpans().pane(paneDropdown)
	if !ok {
		t.Fatal("the menu is not on the frame; there is no band to aim at")
	}
	shut := modelWithOverlayRoomAt(t, 100, 30, testOpts)
	shut.skillRegion = true

	after := step(t, shut, leftClick(0, paneTop+h/2))

	if !after.transcriptSel.active {
		t.Error("the click armed no transcript selection; with no menu up the band is the transcript's")
	}
	if !after.skillRegion {
		t.Error("the click cleared the skillRegion edge-trigger; with no menu up there is nothing to dismiss")
	}
	if after.clickArmed.ok {
		t.Errorf("a click on a frame carrying no dropdown armed a row: %+v", after.clickArmed)
	}
}

// ----------------------------------------------------------------------------
// The footer's mode marker as a pointer target (its footerControls row, footercontrols.go)
// ----------------------------------------------------------------------------

// footerMarkerCells reports the footer row the mode marker stands on and the first, middle and last
// column the marker is painted on in m's frame. It asks footerModeSpan — the ONE value the painter draws from
// — rather than restating the arithmetic, so a case below can only fail for the reason it names.
func footerMarkerCells(t *testing.T, m Model) (y, first, middle, last int) {
	t.Helper()
	text, col, ok := m.footerModeSpan(m.width)
	if !ok {
		t.Fatalf("the mode marker does not fit a %dx%d window; these cases need it drawn", m.width, m.height)
	}
	width := m.th.measure.Width(text)
	return m.footerRowY(m.footerModeRow()), col, col + width/2, col + width - 1
}

// TestClickOnTheFooterModeMarkerOpensThePickerOnlyOnItsRow: under a two-row footer the marker
// stands on the row naming `mode`, and only that row answers its columns — the same columns on the
// other footer row open nothing and show no pointer, wherever the layout puts the marker.
func TestClickOnTheFooterModeMarkerOpensThePickerOnlyOnItsRow(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		rows    domain.FooterRows
		modeRow int
	}{
		{"mode on the first row", "[[host, model, effort, mode], [workdir, git, spend]]", 0},
		{"mode on the second row", "[[host, model, effort], [workdir, git, spend, mode]]", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			opts := testOpts
			opts.UI = testUIPrefs
			opts.UI.FooterRows = tc.rows
			base := newTestModelEng(t, &fakeEngine{}, opts)
			first := base.height - bottomRuleHeight - base.footerRows()

			y, left, middle, last := footerMarkerCells(t, base)
			if want := first + tc.modeRow; y != want {
				t.Fatalf("the marker stands on row %d, want %d — footer row %d", y, want, tc.modeRow)
			}
			other := first + 1 - tc.modeRow
			for _, x := range []int{left, middle, last} {
				if live := step(t, base, leftClick(x, y)); !live.picker.open || live.picker.kind != pickerMode {
					t.Errorf("a click at column %d on the marker's row gave picker %+v, want the mode picker", x, live.picker)
				}
				if live := step(t, base, leftClick(x, other)); live.picker.open {
					t.Errorf("a click at column %d on the other footer row opened %+v", x, live.picker)
				}
				if shape := base.pointerShapeAt(base.withFrameSpans(), x, other); shape == shapePointer {
					t.Errorf("column %d of the other footer row shows the pointer the marker's cells show", x)
				}
			}
		})
	}
}

// TestClickOnTheFooterModeMarkerOpensTheModePicker is the marker's pointer contract: every cell of
// it opens the mode picker, the cell beside it does not, and a window whose margins cannot seat the
// marker at all leaves the whole footer row naming nothing.
func TestClickOnTheFooterModeMarkerOpensTheModePicker(t *testing.T) {
	t.Parallel()
	base := newTestModel(t)
	y, first, middle, last := footerMarkerCells(t, base)

	for _, tc := range []struct {
		name string
		x    int
	}{
		{"first cell", first},
		{"middle cell", middle},
		{"last cell", last},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := step(t, base, leftClick(tc.x, y))

			if !live.picker.open || live.picker.kind != pickerMode {
				t.Fatalf("a click at column %d gave picker %+v, want the mode picker open", tc.x, live.picker)
			}
		})
	}

	t.Run("one cell to its left", func(t *testing.T) {
		live := step(t, base, leftClick(first-1, y))

		if live.picker.open {
			t.Fatalf("a click one cell left of the marker opened %+v", live.picker)
		}
	})

	// Six columns cannot seat the shortest marker on the ladder between the row's two margins, so
	// the fit drops it whole (footerFit) — the one window that still leaves the footer with nothing
	// to click. A merely narrow window no longer does: the left run gives way to keep the marker.
	t.Run("a window that cannot seat the marker at all", func(t *testing.T) {
		narrow := step(t, base, tea.WindowSizeMsg{Width: 6, Height: 24})
		if _, _, ok := narrow.footerModeSpan(narrow.width); ok {
			t.Fatalf("6 columns still fit the marker; this case needs a window that drops it whole")
		}

		for x := 0; x < narrow.width; x++ {
			if live := step(t, narrow, leftClick(x, narrow.footerRowY(narrow.footerModeRow()))); live.picker.open {
				t.Fatalf("a click at column %d of a footer with no marker opened %+v", x, live.picker)
			}
		}
	})
}

// TestClickOnTheFooterModeMarkerIsRefusedWhereThePickerCannotBeAnswered pins the claim's gate to the
// PICKER's own entitlement rather than to "no picker open": renderPicker paints on m.picker.open
// alone while the picker rung claims keys only in a live state and below the two higher modal rungs
// (keyClaimOrder, model.go), so a marker that opened the overlay from under one of those — or with a
// call awaiting approval — would put up a modal the human can neither answer nor close.
func TestClickOnTheFooterModeMarkerIsRefusedWhereThePickerCannotBeAnswered(t *testing.T) {
	t.Parallel()
	base := newTestModel(t)
	y, _, middle, _ := footerMarkerCells(t, base)

	for _, tc := range []struct {
		name     string
		block    func(Model) Model
		wantOpen bool
		wantKind pickerKind
	}{
		{
			// The footer is OUTSIDE the open overlay's box, and since the pointer's outside-click
			// rule landed (call C, owner 2026-09-06) that click is the picker's own: it dismisses
			// the overlay and is spent on doing so (handlePickerClick), so the marker's handler is
			// never reached. What this case guards is unchanged — no second overlay is stacked
			// under the same key routing.
			name:  "a picker is already open",
			block: func(m Model) Model { m.picker = picker{open: true, kind: pickerModel}; m.layout(); return m },
		},
		{
			name:  "a call is awaiting approval",
			block: func(m Model) Model { m.state = stateAwaitingApproval; return m },
		},
		{
			name:  "the /settings pane owns input",
			block: func(m Model) Model { m.settings.open = true; m.layout(); return m },
		},
		{
			name:  "the /sessions browser is up",
			block: func(m Model) Model { m.sessionBrowser = sessionBrowser{open: true}; m.layout(); return m },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := step(t, tc.block(base), leftClick(middle, y))

			if live.picker.open != tc.wantOpen || (tc.wantOpen && live.picker.kind != tc.wantKind) {
				t.Fatalf("a click on the marker while %s gave picker %+v, want open=%v kind=%v",
					tc.name, live.picker, tc.wantOpen, tc.wantKind)
			}
		})
	}
}

// TestClickOnTheFooterModeMarkerFlashesTheWatchRefusalWhileWatching: during a watch a click on the
// marker is answered at the click, as the git and model segments' clicks are — the read-only flash
// alone, no picker and no note — while the marker keeps its pointer, since the click is answered there.
func TestClickOnTheFooterModeMarkerFlashesTheWatchRefusalWhileWatching(t *testing.T) {
	t.Parallel()
	base := newTestModel(t)
	base.watch.isActive = true
	y, first, middle, last := footerMarkerCells(t, base)

	for _, x := range []int{first, middle, last} {
		if shape := base.pointerShapeAt(base.withFrameSpans(), x, y); shape != shapePointer {
			t.Errorf("column %d of the marker shows shape %v while watching, want the pointer", x, shape)
		}
		live := step(t, base, leftClick(x, y))
		if live.picker.open {
			t.Errorf("a click at column %d of the marker while watching opened picker %+v", x, live.picker)
		}
		if live.flash != watchRefusedFlash || len(noteTexts(live)) != len(noteTexts(base)) {
			t.Errorf("a click at column %d of the marker while watching gave flash %q and notes %v, want the flash %q alone",
				x, live.flash, noteTexts(live), watchRefusedFlash)
		}
	}
}

// ----------------------------------------------------------------------------
// The footer's git segment as a pointer target (its footerControls row, footercontrols.go)
// ----------------------------------------------------------------------------

// footerGitCells reports the footer row the git segment stands on and the first and last column it
// is painted on in m's frame. It asks footerSegmentSpan — the row's span table, the ONE value the
// painter draws from — rather than restating the arithmetic, footerMarkerCells' rule.
func footerGitCells(t *testing.T, m Model) (y, first, last int) {
	t.Helper()
	row, col, cells, ok := m.footerSegmentSpan(footerSegGit, m.width)
	if !ok {
		t.Fatalf("the git segment is not drawn in a %dx%d window; these cases need it shown", m.width, m.height)
	}
	return m.footerRowY(row), col, col + cells - 1
}

// TestClickOnTheFooterGitSegmentOpensTheGitActionsPicker is the segment's pointer contract: every
// cell of it, on the row it stands on under the layout's per-row span table, opens the git actions
// picker and shows the pointer; the cells beside it and the same columns on another footer row do
// neither.
func TestClickOnTheFooterGitSegmentOpensTheGitActionsPicker(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		rows   domain.FooterRows
		gitRow int
	}{
		{"the default layout", "", -1},
		{"git on the second row", "[[host, model, effort, mode], [workdir, git, spend]]", 1},
		{"git on the first row", "[[workdir, git], [host, model, effort, spend, mode]]", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base, _ := gitActionsModelWith(t, tracked(), &fakeGitActionsHost{}, func(opts *Options) {
				opts.UI.FooterRows = tc.rows
			})
			top := base.height - bottomRuleHeight - base.footerRows()
			if tc.gitRow < 0 { // the default layout: whichever row names git
				tc.gitRow = slices.IndexFunc(base.footerLines(), func(row []domain.FooterSegment) bool {
					return slices.Contains(row, domain.FooterGit)
				})
			}

			y, first, last := footerGitCells(t, base)
			if want := top + tc.gitRow; y != want {
				t.Fatalf("the git segment stands on row %d, want %d — footer row %d", y, want, tc.gitRow)
			}
			pre := base.withFrameSpans()
			for _, x := range []int{first, (first + last) / 2, last} {
				if live := step(t, base, leftClick(x, y)); !live.picker.open || live.picker.kind != pickerGitActions {
					t.Errorf("a click at column %d on the segment gave picker %+v, want the git actions picker", x, live.picker)
				}
				if shape := base.pointerShapeAt(pre, x, y); shape != shapePointer {
					t.Errorf("column %d of the segment shows shape %v, want the pointer", x, shape)
				}
				for row := range base.footerRows() {
					if other := top + row; other != y {
						if live := step(t, base, leftClick(x, other)); live.picker.open && live.picker.kind == pickerGitActions {
							t.Errorf("a click at column %d on footer row %d opened the git actions picker", x, row)
						}
					}
				}
			}
			for _, x := range []int{first - 1, last + 1} {
				if live := step(t, base, leftClick(x, y)); live.picker.open && live.picker.kind == pickerGitActions {
					t.Errorf("a click at column %d beside the segment opened the git actions picker", x)
				}
			}
		})
	}
}

// TestClickOnTheFooterGitSegmentNeedsAnActionsHost: with no git actions host wired the segment still
// shows, but a click on it opens nothing, says nothing and shows no pointer.
func TestClickOnTheFooterGitSegmentNeedsAnActionsHost(t *testing.T) {
	t.Parallel()
	base, _ := gitActionsModelWith(t, tracked(), nil, func(*Options) {})
	y, first, last := footerGitCells(t, base)

	for _, x := range []int{first, last} {
		live := step(t, base, leftClick(x, y))
		if live.picker.open || len(noteTexts(live)) != len(noteTexts(base)) {
			t.Errorf("a click at column %d gave picker %+v and notes %v, want nothing", x, live.picker, noteTexts(live))
		}
		if shape := base.pointerShapeAt(base.withFrameSpans(), x, y); shape == shapePointer {
			t.Errorf("column %d shows the pointer with no git actions to open", x)
		}
	}
}

// ----------------------------------------------------------------------------
// The footer's model segment as a pointer target (its footerControls row, footercontrols.go)
// ----------------------------------------------------------------------------

// footerModelCells reports the footer row the model segment stands on and the first and last column
// it is painted on in m's frame, off footerSegmentSpan — the row's span table — footerGitCells' rule.
func footerModelCells(t *testing.T, m Model) (y, first, last int) {
	t.Helper()
	row, col, cells, ok := m.footerSegmentSpan(footerSegModel, m.width)
	if !ok {
		t.Fatalf("the model segment is not drawn in a %dx%d window; these cases need it shown", m.width, m.height)
	}
	return m.footerRowY(row), col, col + cells - 1
}

// footerModelOpts is the test options with the footer laid out as rows says ("" keeps the default).
func footerModelOpts(rows domain.FooterRows) Options {
	opts := withTestUI(testOpts)
	if rows != "" {
		opts.UI.FooterRows = rows
	}
	return opts
}

// TestClickOnTheFooterModelOpensWhatBareModelOpens is the segment's pointer contract: every cell of
// it, on whichever row the layout puts it, opens what bare /model opens — the advertised models
// without a launcher, the launcher's profiles with one — and shows the pointer; the cells beside it
// and the same columns on another footer row do neither.
func TestClickOnTheFooterModelOpensWhatBareModelOpens(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		build    func(t *testing.T) Model
		wantKind pickerKind
	}{
		{
			name:     "the advertised models, default layout",
			build:    func(t *testing.T) Model { m, _ := seededPicker(t, footerModelOpts("")); return m },
			wantKind: pickerModel,
		},
		{
			name: "the advertised models, model on the second row",
			build: func(t *testing.T) Model {
				m, _ := seededPicker(t, footerModelOpts("[[host, effort, mode], [model, workdir, git, spend]]"))
				return m
			},
			wantKind: pickerModel,
		},
		{
			name: "the launcher's profiles",
			build: func(t *testing.T) Model {
				m, _ := seededPicker(t, launcherOpts(newLauncher()))
				return m
			},
			wantKind: pickerLoad,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := tc.build(t)
			top := base.height - bottomRuleHeight - base.footerRows()
			y, first, last := footerModelCells(t, base)
			pre := base.withFrameSpans()
			for _, x := range []int{first, (first + last) / 2, last} {
				if live := step(t, base, leftClick(x, y)); !live.picker.open || live.picker.kind != tc.wantKind {
					t.Errorf("a click at column %d on the model gave picker %+v, want kind %v", x, live.picker, tc.wantKind)
				}
				if shape := base.pointerShapeAt(pre, x, y); shape != shapePointer {
					t.Errorf("column %d of the model shows shape %v, want the pointer", x, shape)
				}
				for row := range base.footerRows() {
					if other := top + row; other != y {
						if live := step(t, base, leftClick(x, other)); live.picker.open && live.picker.kind == tc.wantKind {
							t.Errorf("a click at column %d on footer row %d opened the model picker", x, row)
						}
					}
				}
			}
			for _, x := range []int{first - 1, last + 1} {
				if live := step(t, base, leftClick(x, y)); live.picker.open && live.picker.kind == tc.wantKind {
					t.Errorf("a click at column %d beside the model opened the model picker", x)
				}
			}
		})
	}
}

// TestClickOnACutFooterModelStillOpens: in a window narrow enough that the fit truncates the model
// to a `…`, every cell it still shows opens the picker, the `…` included.
func TestClickOnACutFooterModelStillOpens(t *testing.T) {
	t.Parallel()
	base, _ := seededPicker(t, footerModelOpts(""))
	cut := false
	for w := base.width; w > 8 && !cut; w-- {
		base = step(t, base, tea.WindowSizeMsg{Width: w, Height: base.height})
		row, _, _, ok := base.footerSegmentSpan(footerSegModel, base.width)
		if !ok {
			break
		}
		span, _ := base.footerRow(row, base.width).span(footerSegModel)
		cut = strings.HasSuffix(span.text, "…")
	}
	if !cut {
		t.Fatal("setup: no window width cut the model to a `…` while still showing it")
	}
	y, first, last := footerModelCells(t, base)
	for _, x := range []int{first, last} {
		if live := step(t, base, leftClick(x, y)); !live.picker.open || live.picker.kind != pickerModel {
			t.Errorf("a click at column %d on the cut model (width %d) gave picker %+v, want the model picker",
				x, base.width, live.picker)
		}
	}
}

// TestClickOnTheFooterWithNoModelSegmentNamesNothing: a layout that names no model shows no model
// segment, so no footer cell opens the model picker or shows a pointer for it.
func TestClickOnTheFooterWithNoModelSegmentNamesNothing(t *testing.T) {
	t.Parallel()
	base, _ := seededPicker(t, footerModelOpts("[[host, effort, mode], [workdir, git, spend]]"))
	if _, _, _, ok := base.footerSegmentSpan(footerSegModel, base.width); ok {
		t.Fatal("a layout naming no model still placed a model span")
	}
	pre := base.withFrameSpans()
	top := base.height - bottomRuleHeight - base.footerRows()
	for row := range base.footerRows() {
		for x := range base.width {
			if control, ok := base.footerControlAt(pre, x, top+row); ok && control.verb == "model" {
				t.Fatalf("cell (%d, %d) is a model hit with no model segment shown", x, top+row)
			}
		}
	}
}

// TestClickOnTheFooterModelAnswersWhereTheSwitchWaits: while a hold takes the Agent or a decision is
// pending the click notes that switching waits, during a watch it flashes the watch refusal, and with
// a profile load in flight it names the load — opening nothing each time, while the segment keeps
// its pointer, since the click is answered there.
func TestClickOnTheFooterModelAnswersWhereTheSwitchWaits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		set       func(m Model) Model
		wantNote  string
		wantFlash string
	}{
		{"a Turn runs", func(m Model) Model { m.state = stateRunning; return m }, modelSwitchBusyNote, ""},
		{"a git action runs with no Turn", func(m Model) Model { m.holds.hold(holdGitAction); return m }, modelSwitchBusyNote, ""},
		{"a /bg launch is in flight", func(m Model) Model { m.holds.hold(holdBgLaunch); return m }, modelSwitchBusyNote, ""},
		{"a call awaits approval", func(m Model) Model { m.state = stateAwaitingApproval; return m }, modelSwitchBusyNote, ""},
		{"a watch is active", func(m Model) Model { m.watch.isActive = true; return m }, "", watchRefusedFlash},
		{"a profile load is in flight", func(m Model) Model {
			m.actuation.inFlight, m.actuation.verb, m.actuation.profile = true, verbLoad, "beta"
			return m
		}, "profile load in flight — beta", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			seeded, _ := seededPicker(t, footerModelOpts(""))
			base := tc.set(seeded)
			y, x, _ := footerModelCells(t, base)
			if shape := base.pointerShapeAt(base.withFrameSpans(), x, y); shape != shapePointer {
				t.Errorf("the model shows shape %v while %s, want the pointer", shape, tc.name)
			}
			live := step(t, base, leftClick(x, y))
			if live.picker.open {
				t.Errorf("a click on the model while %s opened picker %+v", tc.name, live.picker)
			}
			if tc.wantNote != "" && lastNote(live) != tc.wantNote {
				t.Errorf("a click on the model while %s noted %q, want %q", tc.name, lastNote(live), tc.wantNote)
			}
			if tc.wantFlash != "" && (live.flash != tc.wantFlash || len(noteTexts(live)) != len(noteTexts(base))) {
				t.Errorf("a click on the model while %s gave flash %q and notes %v, want the flash %q alone",
					tc.name, live.flash, noteTexts(live), tc.wantFlash)
			}
		})
	}
}

// TestClickOnTheFooterModelIsNoHitWhereNoPickerCanBeAnswered: in the errored state, with a picker
// up, under the /settings pane or the /sessions browser the model is not a control — no pointer,
// and a click there opens no model picker and says nothing about the switch.
func TestClickOnTheFooterModelIsNoHitWhereNoPickerCanBeAnswered(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(m Model) Model
	}{
		{"the session is errored", func(m Model) Model { m.state = stateErrored; return m }},
		{"a picker is already open", func(m Model) Model { m.picker = picker{open: true, kind: pickerMode}; m.layout(); return m }},
		{"the /settings pane owns input", func(m Model) Model { m.settings.open = true; m.layout(); return m }},
		{"the /sessions browser is up", func(m Model) Model { m.sessionBrowser = sessionBrowser{open: true}; m.layout(); return m }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			seeded, _ := seededPicker(t, footerModelOpts(""))
			y, x, _ := footerModelCells(t, seeded)
			base := tc.set(seeded)
			if shape := base.pointerShapeAt(base.withFrameSpans(), x, y); shape == shapePointer {
				t.Errorf("the model shows the pointer while %s", tc.name)
			}
			live := step(t, base, leftClick(x, y))
			if live.picker.open && live.picker.kind == pickerModel {
				t.Errorf("a click on the model while %s opened the model picker", tc.name)
			}
			if slices.Contains(noteTexts(live), modelSwitchBusyNote) {
				t.Errorf("a click on the model while %s noted %q", tc.name, modelSwitchBusyNote)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The footer's host segment as a pointer target (its footerControls row, footercontrols.go)
// ----------------------------------------------------------------------------

// footerHostCells reports the footer row the host segment stands on and the first and last column
// it is painted on in m's frame, off footerSegmentSpan — footerModelCells' rule.
func footerHostCells(t *testing.T, m Model) (y, first, last int) {
	t.Helper()
	row, col, cells, ok := m.footerSegmentSpan(footerSegHost, m.width)
	if !ok {
		t.Fatalf("the host segment is not drawn in a %dx%d window; these cases need it shown", m.width, m.height)
	}
	return m.footerRowY(row), col, col + cells - 1
}

// seededHostServers is seededServers over the footer layout rows names and the servers list holds.
func seededHostServers(t *testing.T, rows domain.FooterRows, list []ServerChoice) Model {
	t.Helper()
	opts := footerModelOpts(rows)
	seams := serverSeams(&opts)
	seams.list, seams.switchTo = staticServers(list), (&fakeSwitch{}).switchTo
	m, _ := seededPicker(t, opts)
	return m
}

// TestClickOnTheFooterHostOpensWhatBareServerOpens is the segment's pointer contract: every cell of
// it, on whichever row the layout puts it, opens exactly what bare /server opens — the server picker
// on the row this session is on, a single configured server included — and shows the pointer; the
// cells beside it and the same columns on another footer row do neither.
func TestClickOnTheFooterHostOpensWhatBareServerOpens(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		rows domain.FooterRows
		list []ServerChoice
	}{
		{name: "two servers, default layout", list: twoServers},
		{name: "one server, the one this session is on", list: twoServers[:1]},
		{name: "two servers, host on the second row", rows: "[[model, effort, mode], [host, workdir, git, spend]]", list: twoServers},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := seededHostServers(t, tc.rows, tc.list)
			typed, _ := typeCommand(t, base, "/server")
			if !typed.picker.open || typed.picker.kind != pickerServer {
				t.Fatalf("setup: bare /server gave picker %+v, want the server picker", typed.picker)
			}
			top := base.height - bottomRuleHeight - base.footerRows()
			y, first, last := footerHostCells(t, base)
			pre := base.withFrameSpans()
			for _, x := range []int{first, (first + last) / 2, last} {
				live := step(t, base, leftClick(x, y))
				if !live.picker.open || live.picker.kind != pickerServer || live.picker.selected != typed.picker.selected {
					t.Errorf("a click at column %d on the host gave picker %+v, want what /server opens (%+v)",
						x, live.picker, typed.picker)
				}
				if shape := base.pointerShapeAt(pre, x, y); shape != shapePointer {
					t.Errorf("column %d of the host shows shape %v, want the pointer", x, shape)
				}
				for row := range base.footerRows() {
					if other := top + row; other != y {
						if live := step(t, base, leftClick(x, other)); live.picker.open && live.picker.kind == pickerServer {
							t.Errorf("a click at column %d on footer row %d opened the server picker", x, row)
						}
					}
				}
			}
			for _, x := range []int{first - 1, last + 1} {
				if live := step(t, base, leftClick(x, y)); live.picker.open && live.picker.kind == pickerServer {
					t.Errorf("a click at column %d beside the host opened the server picker", x)
				}
			}
		})
	}
}

// TestClickOnTheFooterWithNoHostSegmentNamesNothing: a layout that names no host shows no host
// segment, so no footer cell is a host hit.
func TestClickOnTheFooterWithNoHostSegmentNamesNothing(t *testing.T) {
	t.Parallel()
	base := seededHostServers(t, "[[model, effort, mode], [workdir, git, spend]]", twoServers)
	if _, _, _, ok := base.footerSegmentSpan(footerSegHost, base.width); ok {
		t.Fatal("a layout naming no host still placed a host span")
	}
	pre := base.withFrameSpans()
	top := base.height - bottomRuleHeight - base.footerRows()
	for row := range base.footerRows() {
		for x := range base.width {
			if control, ok := base.footerControlAt(pre, x, top+row); ok && control.verb == "server" {
				t.Fatalf("cell (%d, %d) is a host hit with no host segment shown", x, top+row)
			}
		}
	}
}

// TestClickOnTheFooterHostIsNoTargetWhereServerOpensNoPicker: where bare /server would open no
// picker — no Upstream host wired, a host that cannot switch, or one that lists no server — the host
// segment is no target: an arrow pointer, and a click opens nothing and notes nothing.
func TestClickOnTheFooterHostIsNoTargetWhereServerOpensNoPicker(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		wire func(opts *Options)
	}{
		{"no Upstream host is wired", func(opts *Options) { opts.Server = nil }},
		{"the host lists servers but cannot switch", func(opts *Options) {
			serverSeams(opts).list = staticServers(twoServers)
		}},
		{"the host can switch but lists no server", func(opts *Options) {
			serverSeams(opts).switchTo = (&fakeSwitch{}).switchTo
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := footerModelOpts("")
			tc.wire(&opts)
			base := newTestModelEng(t, &fakeEngine{}, opts)
			y, first, last := footerHostCells(t, base)
			pre := base.withFrameSpans()
			for _, x := range []int{first, last} {
				if shape := base.pointerShapeAt(pre, x, y); shape == shapePointer {
					t.Errorf("column %d of the host shows the pointer while %s", x, tc.name)
				}
				live := step(t, base, leftClick(x, y))
				if live.picker.open || len(noteTexts(live)) != len(noteTexts(base)) {
					t.Errorf("a click at column %d on the host while %s gave picker %+v and notes %v, want nothing",
						x, tc.name, live.picker, noteTexts(live))
				}
			}
		})
	}
}

// TestClickOnTheFooterHostAnswersWhereTheSwitchWaits: while a hold takes the Agent or a decision is
// pending the click notes that switching waits, during a watch it flashes the watch refusal, and with
// a profile load in flight it names the load — opening nothing each time, while the segment keeps
// its pointer, since the click is answered there.
func TestClickOnTheFooterHostAnswersWhereTheSwitchWaits(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		set       func(m Model) Model
		wantNote  string
		wantFlash string
	}{
		{"a Turn runs", func(m Model) Model { m.state = stateRunning; return m }, serverSwitchBusyNote, ""},
		{"a git action runs with no Turn", func(m Model) Model { m.holds.hold(holdGitAction); return m }, serverSwitchBusyNote, ""},
		{"a /bg launch is in flight", func(m Model) Model { m.holds.hold(holdBgLaunch); return m }, serverSwitchBusyNote, ""},
		{"a call awaits approval", func(m Model) Model { m.state = stateAwaitingApproval; return m }, serverSwitchBusyNote, ""},
		{"a watch is active", func(m Model) Model { m.watch.isActive = true; return m }, "", watchRefusedFlash},
		{"a profile load is in flight", func(m Model) Model {
			m.actuation.inFlight, m.actuation.verb, m.actuation.profile = true, verbLoad, "beta"
			return m
		}, "profile load in flight — beta", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := tc.set(seededHostServers(t, "", twoServers))
			y, x, _ := footerHostCells(t, base)
			if shape := base.pointerShapeAt(base.withFrameSpans(), x, y); shape != shapePointer {
				t.Errorf("the host shows shape %v while %s, want the pointer", shape, tc.name)
			}
			live := step(t, base, leftClick(x, y))
			if live.picker.open {
				t.Errorf("a click on the host while %s opened picker %+v", tc.name, live.picker)
			}
			if tc.wantNote != "" && lastNote(live) != tc.wantNote {
				t.Errorf("a click on the host while %s noted %q, want %q", tc.name, lastNote(live), tc.wantNote)
			}
			if tc.wantFlash != "" && (live.flash != tc.wantFlash || len(noteTexts(live)) != len(noteTexts(base))) {
				t.Errorf("a click on the host while %s gave flash %q and notes %v, want the flash %q alone",
					tc.name, live.flash, noteTexts(live), tc.wantFlash)
			}
		})
	}
}

// TestClickOnTheFooterHostIsNoHitWhereNoPickerCanBeAnswered: in the errored state, with a picker
// up, under the /settings pane or the /sessions browser the host is not a control — no pointer, and
// a click there opens no server picker and says nothing about the switch.
func TestClickOnTheFooterHostIsNoHitWhereNoPickerCanBeAnswered(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(m Model) Model
	}{
		{"the session is errored", func(m Model) Model { m.state = stateErrored; return m }},
		{"a picker is already open", func(m Model) Model { m.picker = picker{open: true, kind: pickerMode}; m.layout(); return m }},
		{"the /settings pane owns input", func(m Model) Model { m.settings.open = true; m.layout(); return m }},
		{"the /sessions browser is up", func(m Model) Model { m.sessionBrowser = sessionBrowser{open: true}; m.layout(); return m }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			seeded := seededHostServers(t, "", twoServers)
			y, x, _ := footerHostCells(t, seeded)
			base := tc.set(seeded)
			if shape := base.pointerShapeAt(base.withFrameSpans(), x, y); shape == shapePointer {
				t.Errorf("the host shows the pointer while %s", tc.name)
			}
			live := step(t, base, leftClick(x, y))
			if live.picker.open && live.picker.kind == pickerServer {
				t.Errorf("a click on the host while %s opened the server picker", tc.name)
			}
			if slices.Contains(noteTexts(live), serverSwitchBusyNote) {
				t.Errorf("a click on the host while %s noted %q", tc.name, serverSwitchBusyNote)
			}
		})
	}
}

// TestFooterPointerOffTheHostNeverListsServers: the host row's wired check reads ServerHost.List,
// which takes the server-stats summaries, so footerControlAt tests a row's span before its wired
// check — a hover or a click on any footer cell off the host segment never asks the list.
func TestFooterPointerOffTheHostNeverListsServers(t *testing.T) {
	t.Parallel()
	var lists atomic.Int64
	opts := footerModelOpts("")
	seams := serverSeams(&opts)
	seams.list = func() []ServerChoice { lists.Add(1); return twoServers }
	seams.switchTo = (&fakeSwitch{}).switchTo
	base, _ := seededPicker(t, opts)
	hostY, first, last := footerHostCells(t, base)
	pre := base.withFrameSpans()
	top := base.height - bottomRuleHeight - base.footerRows()
	for row := range base.footerRows() {
		y := top + row
		for x := range base.width {
			if y == hostY && x >= first && x <= last {
				continue
			}
			lists.Store(0)
			base.pointerShapeAt(pre, x, y)
			if n := lists.Load(); n != 0 {
				t.Fatalf("a hover at (%d, %d), off the host, asked ServerHost.List %d times", x, y, n)
			}
			lists.Store(0)
			step(t, base, leftClick(x, y))
			if n := lists.Load(); n != 0 {
				t.Fatalf("a click at (%d, %d), off the host, asked ServerHost.List %d times", x, y, n)
			}
		}
	}
	lists.Store(0)
	base.pointerShapeAt(pre, first, hostY)
	if lists.Load() == 0 {
		t.Error("a hover on the host never asked ServerHost.List; the counter does not see the wired check")
	}
}

// A click on a workflow's stage row opens what the stage leads to: a single stage — one item, one
// round, one attempt — its item's run view, under a trail that ends on the stage; a stage no item
// of which has started, nothing at all.
func TestStageRowClickOpensBySingleStagePredicate(t *testing.T) {
	t.Parallel()

	t.Run("a one-item stage opens its item's run", func(t *testing.T) {
		t.Parallel()
		m := modelWithRecipeStages(t, &fakeEngine{})

		m = clickLine(t, m, stageRowLine(t, m, 0))

		if got := m.viewedRun(); got != itemRef("run.p") || m.viewedStage().isStage() {
			t.Fatalf("the plan row opened %+v (stage %+v); want its one item's run", got, m.viewedStage())
		}
		if got, want := trailOnScreen(m), "← main › audit › plan"; !strings.HasPrefix(got, want) ||
			strings.Contains(got, "planner") {
			t.Errorf("the item's trail = %q; want it to end on the stage, %q", got, want)
		}
		m = step(t, m, keyEsc())
		if m.inRunView() {
			t.Error("esc from a single stage's run did not return to main")
		}
	})

	t.Run("a pending stage opens nothing", func(t *testing.T) {
		t.Parallel()
		m := modelWithRecipeStages(t, &fakeEngine{})
		before := strings.Join(m.lines, "\n")

		m = clickLine(t, m, stageRowLine(t, m, 2))

		if m.inRunView() {
			t.Errorf("a click on the pending stage opened %+v (stage %+v)", m.viewedRun(), m.viewedStage())
		}
		if got := strings.Join(m.lines, "\n"); got != before {
			t.Errorf("a click on the pending stage repainted the transcript:\n%s", got)
		}
	})

	t.Run("the stage view's band goes up one level", func(t *testing.T) {
		t.Parallel()
		m := modelWithRecipeStages(t, &fakeEngine{})
		m = clickLine(t, m, stageRowLine(t, m, 1))
		if !m.viewedStage().isStage() {
			t.Fatal("setup: the build row opened no stage view")
		}

		m = clickLine(t, m, markedLine(t, m, targetBreadcrumb))

		if m.inRunView() || m.transcript.stage.isStage() {
			t.Errorf("a click on the band left the stage view standing (stage %+v)", m.transcript.stage)
		}
	})
}

// The open rule field's save is ⏎'s alone: a click on the field — first or second — is the pane's
// and takes nothing, and the wheel walks no menu under it.
func TestApprovalClickOnTheRuleFieldSavesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows: a terminal Allow rule never answers a line bound for cmd.exe (ADR 0096 §2), so the approval pane has no project-rule field")
	}
	t.Parallel()

	m, reply, saved := projectRulePane(t, terminalGate("go test ./..."), nil)
	m = step(t, m, keyRune('p'))
	x, y := frameCell(t, m, "Rule: go test")

	m = step(t, m, leftClick(x, y))
	m = step(t, m, leftClick(x, y))
	m = step(t, m, tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelDown})

	if !m.editingProjectRule() || len(*saved) != 0 {
		t.Errorf("a click on the field changed it: editing %v, saved %+v", m.editingProjectRule(), *saved)
	}
	select {
	case d := <-reply:
		t.Fatalf("a click on the field ruled %q", d)
	default:
	}
}

// Drag-select edge auto-scroll (mouse.go, trackDragEdge / foldDragScrollTick). The tick loop is driven by sending dragScrollTickMsg directly: no test here sleeps on the
// interval, and the Cmd a motion returns is only checked for being there or not.

// dragScrollModel builds a transcript far taller than the screen. withPrompt puts a user prompt at
// its top, which sticks over row 0 at every offset; without it there is no sticky header at all.
// The view follows the tail, as a fresh paint leaves it.
func dragScrollModel(t *testing.T, withPrompt bool) Model {
	t.Helper()
	m := newTestModel(t)
	if withPrompt {
		m.transcript.addUser("HEADERPROMPT", nil)
	}
	for i := 0; i < 60; i++ {
		m.transcript.commitAssistant(fmt.Sprintf("reply %02d", i), runRef{})
	}
	m.refreshViewport()
	if m.viewport.AtBottom() && m.viewport.YOffset() == 0 {
		t.Fatal("setup: the transcript must be taller than the screen")
	}
	return m
}

// parkAtTop scrolls the view to the top of the transcript, detached, the way a wheel would: a wheel
// completes a partial paint first ([Model.scrollViewport]), and so does this.
func parkAtTop(m Model) Model {
	m.completePaint() // offset 0 is the top of the full paint, not of the tail paint
	m.viewport.SetYOffset(0)
	m.detached = true
	return m
}

// dragTick folds the live loop's next tick and returns the model and the Cmd it scheduled.
func dragTick(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	return stepCmd(t, m, dragScrollTickMsg{gen: m.dragScroll.gen})
}

// TestDragScrollUpFromTopRow: a drag held on row 0 of a scrolled-up view scrolls one line per tick
// and the head lands on the revealed top line.
func TestDragScrollUpFromTopRow(t *testing.T) {
	t.Parallel()
	m := dragScrollModel(t, false)
	m = step(t, m, leftClick(0, 5))
	m, cmd := stepCmd(t, m, leftDrag(4, 0))
	if cmd == nil || !m.dragScroll.running {
		t.Fatal("a drag held on row 0 of a scrolled-up view started no auto-scroll")
	}
	before := m.viewport.YOffset()
	for i := 1; i <= 3; i++ {
		m, cmd = dragTick(t, m)
		if cmd == nil {
			t.Fatalf("tick %d: the loop stopped short of the top", i)
		}
		if got := m.viewport.YOffset(); got != before-i {
			t.Fatalf("tick %d: offset %d, want %d (1 line per tick)", i, got, before-i)
		}
		if want := (contentCell{m.viewport.YOffset(), 4}); m.transcriptSel.head != want {
			t.Fatalf("tick %d: head %+v, want the revealed top line %+v", i, m.transcriptSel.head, want)
		}
	}
	if !m.detached {
		t.Fatal("scrolling up off the tail must detach")
	}
}

// TestDragScrollDownScalesStep: held below the transcript, each tick scrolls
// min(5, 1 + rows past the edge) lines and the head lands on the transcript's last row.
func TestDragScrollDownScalesStep(t *testing.T) {
	t.Parallel()
	m := parkAtTop(dragScrollModel(t, false))
	rows := m.transcriptRows()
	m = step(t, m, leftClick(0, 2))
	cases := []struct {
		y, step int
	}{
		{rows, 1},      // the row right under the transcript
		{rows + 2, 3},  // two rows further: +1 each
		{rows + 4, 5},  // at the cap
		{rows + 20, 5}, // far past it, still capped
	}
	for _, c := range cases {
		m = step(t, m, leftDrag(7, c.y))
		before := m.viewport.YOffset()
		var cmd tea.Cmd
		m, cmd = dragTick(t, m)
		if cmd == nil {
			t.Fatalf("y=%d: the loop stopped before the bottom", c.y)
		}
		if got := m.viewport.YOffset() - before; got != c.step {
			t.Fatalf("y=%d: scrolled %d lines, want %d", c.y, got, c.step)
		}
		if want := (contentCell{m.viewport.YOffset() + rows - 1, 7}); m.transcriptSel.head != want {
			t.Fatalf("y=%d: head %+v, want the last transcript row %+v", c.y, m.transcriptSel.head, want)
		}
	}
}

// TestDragScrollStopsOnRelease: the release ends the loop — a tick still in flight changes nothing
// — and copies the whole selection, both screens of it.
func TestDragScrollStopsOnRelease(t *testing.T) {
	t.Parallel()
	m := parkAtTop(dragScrollModel(t, false))
	rows := m.transcriptRows()
	w := m.viewport.Width()
	m = step(t, m, leftClick(0, 0))
	m = step(t, m, leftDrag(w, rows+4)) // at the right edge, so the head's own line is taken whole
	for i := 0; i < 4; i++ {
		m, _ = dragTick(t, m)
	}
	staleGen := m.dragScroll.gen
	m, cmd := stepCmd(t, m, leftRelease(w, rows+4))
	if cmd == nil {
		t.Fatal("releasing an auto-scrolled drag copied nothing")
	}
	if m.dragScroll.running {
		t.Fatal("the release left the auto-scroll running")
	}
	head := m.transcriptSel.head.line
	if head < rows {
		t.Fatalf("precondition: the head (line %d) never left the first screen (%d rows)", head, rows)
	}
	last := "" // the last reply the head reached, below the first screen
	for i := rows; i <= head; i++ {
		if strings.Contains(m.lines[i], "reply ") {
			last = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.lines[i]), "✦"))
		}
	}
	got := transcriptSelectionText(m.th.measure, m.lines, m.padRows(), m.transcriptSel.anchor, m.transcriptSel.head)
	if last == "" || !strings.Contains(got, "reply 00") || !strings.Contains(got, last) {
		t.Fatalf("the copy does not span both screens (want %q too): %q", last, got)
	}
	off := m.viewport.YOffset()
	m, cmd = stepCmd(t, m, dragScrollTickMsg{gen: staleGen})
	if cmd != nil || m.viewport.YOffset() != off {
		t.Fatal("a tick scheduled before the release still scrolled")
	}
}

// TestDragScrollStaleTickIgnored: the pointer coming back inside the transcript retires the loop,
// and the tick it had in flight is dropped.
func TestDragScrollStaleTickIgnored(t *testing.T) {
	t.Parallel()
	m := dragScrollModel(t, false)
	m = step(t, m, leftClick(0, 5))
	m = step(t, m, leftDrag(0, 0))
	staleGen := m.dragScroll.gen
	m = step(t, m, leftDrag(0, 3))
	if m.dragScroll.running || m.dragScroll.gen == staleGen {
		t.Fatal("re-entering the transcript did not retire the loop")
	}
	off, head := m.viewport.YOffset(), m.transcriptSel.head
	m, cmd := stepCmd(t, m, dragScrollTickMsg{gen: staleGen})
	if cmd != nil || m.viewport.YOffset() != off || m.transcriptSel.head != head {
		t.Fatal("a stale tick scrolled or moved the head")
	}
}

// TestDragScrollBottomResumesFollowing: the step that reaches the bottom re-attaches the view to
// the tail and ends the loop.
func TestDragScrollBottomResumesFollowing(t *testing.T) {
	t.Parallel()
	m := dragScrollModel(t, false)
	m.completePaint() // the offsets below are rows of the full paint, not of the tail paint
	bottom := m.viewport.YOffset()
	m.viewport.SetYOffset(bottom - 2)
	m.detached = true
	rows := m.transcriptRows()
	m = step(t, m, leftClick(0, 2))
	m = step(t, m, leftDrag(0, rows+4))
	m, cmd := dragTick(t, m)
	if m.viewport.YOffset() != bottom {
		t.Fatalf("offset %d, want the bottom %d", m.viewport.YOffset(), bottom)
	}
	if m.detached {
		t.Fatal("reaching the bottom must resume following")
	}
	if cmd != nil || m.dragScroll.running {
		t.Fatal("the loop kept running at the bottom")
	}
}

// TestDragScrollSingleLoop: motion reports inside the zone within one tick restate the pointer's
// distance without starting a second loop; the next tick scrolls by the latest distance.
func TestDragScrollSingleLoop(t *testing.T) {
	t.Parallel()
	m := parkAtTop(dragScrollModel(t, false))
	rows := m.transcriptRows()
	m = step(t, m, leftClick(0, 2))
	m, first := stepCmd(t, m, leftDrag(0, rows))
	if first == nil {
		t.Fatal("the first motion past the edge started no loop")
	}
	gen := m.dragScroll.gen
	for _, y := range []int{rows + 1, rows + 3} {
		var cmd tea.Cmd
		m, cmd = stepCmd(t, m, leftDrag(0, y))
		if cmd != nil {
			t.Fatalf("y=%d: a motion inside the zone scheduled a second loop", y)
		}
		if m.dragScroll.gen != gen {
			t.Fatalf("y=%d: a motion inside the zone bumped the generation", y)
		}
	}
	before := m.viewport.YOffset()
	m, _ = dragTick(t, m)
	if got := m.viewport.YOffset() - before; got != 4 {
		t.Fatalf("scrolled %d lines, want 4 (the latest distance)", got)
	}
}

// TestDragScrollStopsWhenSpanChanges: a re-render that drops the selection mid-drag ends the loop.
func TestDragScrollStopsWhenSpanChanges(t *testing.T) {
	t.Parallel()
	m := parkAtTop(dragScrollModel(t, false))
	m = step(t, m, leftClick(0, 0))
	m = step(t, m, leftDrag(5, 1))
	m = step(t, m, leftDrag(5, m.transcriptRows()+1))
	if !m.dragScroll.running {
		t.Fatal("precondition: no auto-scroll running")
	}
	m = step(t, m, tea.WindowSizeMsg{Width: 60, Height: 24}) // a rewrap rewrites the spanned lines
	if m.transcriptSel.active {
		t.Fatal("precondition: the rewrap did not drop the selection")
	}
	off := m.viewport.YOffset()
	m, cmd := dragTick(t, m)
	if cmd != nil || m.dragScroll.running || m.viewport.YOffset() != off {
		t.Fatal("the loop scrolled on after its selection dropped")
	}
}

// TestDragScrollUpUnderStickyHeader: with the owning prompt stuck over row 0, scrolling up moves the
// head to the first line drawn under the header — the revealed line — never to the prompt.
func TestDragScrollUpUnderStickyHeader(t *testing.T) {
	t.Parallel()
	m := dragScrollModel(t, true)
	if _, count := m.stickyHeaderSpan(); count == 0 {
		t.Fatal("setup: no sticky header over the top rows")
	}
	m = step(t, m, leftClick(0, 10))
	m = step(t, m, leftDrag(0, 0))
	m, _ = dragTick(t, m)
	_, count := m.stickyHeaderSpan()
	if want := m.viewport.YOffset() + count; m.transcriptSel.head.line != want {
		t.Fatalf("head on line %d, want the revealed line %d under the header", m.transcriptSel.head.line, want)
	}
	if strings.Contains(m.lines[m.transcriptSel.head.line], "HEADERPROMPT") {
		t.Fatal("the head landed on the sticky prompt, not the revealed line")
	}
}

// ----------------------------------------------------------------------------
// Hover: the pointer shape a click implies (pointershape.go, ADR 0106)
// ----------------------------------------------------------------------------

// withPointerShapesLive opens the pointer-shape gate on m: the setting on and the terminal's answer
// folded as full support, the two halves [Model.pointerShapesLive] reads.
func withPointerShapesLive(m Model) Model {
	m.opts.UI.PointerShapes = true
	m.pointerProbe = pointerProbeSupported
	return m
}

// moveWrites steps each motion through Update and returns the model and every OSC 22 write the
// motions answered, in order. A motion's Cmd is run only when it is a raw write, so a stray tick
// can neither block the test nor be mistaken for one.
func moveWrites(t *testing.T, m Model, motions ...tea.MouseMotionMsg) (Model, []string) {
	t.Helper()
	var writes []string
	for _, motion := range motions {
		var cmd tea.Cmd
		m, cmd = stepCmd(t, m, motion)
		if cmd == nil {
			continue
		}
		raw, isRaw := cmd().(tea.RawMsg)
		if !isRaw {
			t.Fatalf("motion at (%d,%d) answered a non-write Cmd", motion.X, motion.Y)
		}
		if seq, isText := raw.Msg.(string); isText && strings.HasPrefix(seq, "\x1b]22;") {
			writes = append(writes, seq)
		}
	}
	return m, writes
}

// hoverAcross is three button-less motions on each of the prompt's text row, a tool block's header
// line and a plain transcript line, in that order — three regions whose shapes are text, pointer,
// text — on the tool-block fixture.
func hoverAcross(t *testing.T, m Model) []tea.MouseMotionMsg {
	t.Helper()
	x0, y0, _, _ := m.inputContentRect()
	header := screenRow(t, m, markedLine(t, m, targetHeader))
	line := screenRow(t, m, unmarkedLine(t, m))
	var motions []tea.MouseMotionMsg
	for _, y := range []int{y0, header, line} {
		for dx := range 3 {
			motions = append(motions, noneMotion(x0+dx, y))
		}
	}
	return motions
}

// TestHoverPointerShapeWritesOncePerChange: with the gate open, hovering from the prompt onto a
// block header and then onto a plain transcript line writes text, pointer, text — one write per
// change of shape, however many motions each region takes.
func TestHoverPointerShapeWritesOncePerChange(t *testing.T) {
	t.Parallel()
	m := withPointerShapesLive(modelWithToolBlock(t, "one\ntwo\nthree\nfour"))

	m, writes := moveWrites(t, m, hoverAcross(t, m)...)

	want := []string{ansi.SetPointerShape("text"), ansi.SetPointerShape("pointer"), ansi.SetPointerShape("text")}
	if !slices.Equal(writes, want) {
		t.Errorf("hover wrote %q, want %q", writes, want)
	}
	if m.pointerShape != shapeText {
		t.Errorf("last written shape kept as %v, want shapeText", m.pointerShape)
	}
}

// TestHoverPointerShapeStaysQuietInsideOneRegion: fifty motions across the prompt's text row are
// one shape, so they write once.
func TestHoverPointerShapeStaysQuietInsideOneRegion(t *testing.T) {
	t.Parallel()
	m := withPointerShapesLive(modelWithInput(t, "hello"))
	x0, y0, w, _ := m.inputContentRect()
	var motions []tea.MouseMotionMsg
	for i := range 50 {
		motions = append(motions, noneMotion(x0+i%w, y0))
	}

	_, writes := moveWrites(t, m, motions...)

	if want := []string{ansi.SetPointerShape("text")}; !slices.Equal(writes, want) {
		t.Errorf("fifty motions in the prompt wrote %q, want %q", writes, want)
	}
}

// TestHoverPointerShapeIgnoresHeldButtons: under all-motion a right or middle drag reports its own
// button, and a left drag with no press latched is no hover either, so none of them classifies or
// writes — only a button-less motion is a hover.
func TestHoverPointerShapeIgnoresHeldButtons(t *testing.T) {
	t.Parallel()
	for name, button := range map[string]tea.MouseButton{
		"right": tea.MouseRight, "middle": tea.MouseMiddle, "left, no press latched": tea.MouseLeft,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := withPointerShapesLive(modelWithToolBlock(t, "one\ntwo\nthree\nfour"))
			motions := hoverAcross(t, m)
			for i := range motions {
				motions[i].Button = button
			}

			m, writes := moveWrites(t, m, motions...)

			if len(writes) != 0 {
				t.Errorf("a %s drag wrote %q, want no pointer-shape write", name, writes)
			}
			if m.pointerShape != shapeDefault {
				t.Errorf("a %s drag kept shape %v, want it untouched", name, m.pointerShape)
			}
		})
	}
}

// TestHoverPointerShapeWritesNothingWhileTheGateIsShut: the setting off, or the terminal not (yet)
// confirming the shapes, and a hover across every region writes no OSC 22 byte at all.
func TestHoverPointerShapeWritesNothingWhileTheGateIsShut(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		setting bool
		probe   pointerProbe
	}{
		{"setting off, terminal supports", false, pointerProbeSupported},
		{"setting on, probe unasked", true, pointerProbeUnasked},
		{"setting on, probe pending", true, pointerProbePending},
		{"setting on, terminal unsupported", true, pointerProbeUnsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := modelWithToolBlock(t, "one\ntwo\nthree\nfour")
			m.opts.UI.PointerShapes = tc.setting
			m.pointerProbe = tc.probe

			_, writes := moveWrites(t, m, hoverAcross(t, m)...)

			if len(writes) != 0 {
				t.Errorf("hover with the gate shut wrote %q, want nothing", writes)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The wheel over the prompt box: the draft's while it overflows, the transcript's while it fits
// ----------------------------------------------------------------------------

// overflowingDraftModel builds a laid-out 80×24 model over a long transcript whose prompt box holds
// a draft of rows rows, pasted so the widget's own Update scrolls its window onto the caret at the
// draft's end, and returns it with the box's content rectangle's top row and height.
func overflowingDraftModel(t *testing.T, rows int) (m Model, y0, h int) {
	t.Helper()
	m = step(t, modelWithOverlayRoomAt(t, 80, 24, testOpts), tea.PasteMsg{Content: draftLines(rows)})
	if m.hiddenDraftRows() == 0 {
		t.Fatalf("precondition: a %d-row draft fits the %d-row box", rows, m.input.Height())
	}
	_, y0, _, h = m.inputContentRect()
	return m, y0, h
}

// inputThumbTop is the content row the prompt box's thumb starts on.
func inputThumbTop(t *testing.T, m Model) int {
	t.Helper()
	for i, cell := range assertInputBoxBarShown(t, m) {
		if string(cell) == glyphScrollThumb {
			return i
		}
	}
	t.Fatal("the prompt box's bar carries no thumb")
	return 0
}

// TestWheelOverAnOverflowingPromptBoxScrollsTheDraft: a notch anywhere on the box — a content row or
// either border row — is the draft's while it overflows. Every notch moves the window by the
// transcript's own notch, the FIRST one included although the caret starts on the window's bottom
// row, and the thumb climbs with it; the transcript never moves, and enough notches reach the top.
func TestWheelOverAnOverflowingPromptBoxScrollsTheDraft(t *testing.T) {
	t.Parallel()
	m, y0, h := overflowingDraftModel(t, maxInputRows+8)
	transcript := m.viewport.YOffset()
	delta := m.viewport.MouseWheelDelta

	offset, thumb := m.input.ScrollYOffset(), inputThumbTop(t, m)
	first := wheelAt(t, m, tea.MouseWheelUp, y0)
	if got := first.input.ScrollYOffset(); got != offset-delta {
		t.Fatalf("first notch left the window at %d, want %d (one notch of %d rows above %d)", got, offset-delta, delta, offset)
	}
	if got := inputThumbTop(t, first); got >= thumb {
		t.Errorf("thumb starts on row %d after the notch, want above row %d", got, thumb)
	}

	m = first
	rows := []int{y0 - 1, y0 + h, y0} // the top border, the bottom border, a content row
	for i := 0; m.input.ScrollYOffset() > 0; i++ {
		if i > maxInputRows+8 {
			t.Fatalf("the window never reached the draft's top: stuck at offset %d", m.input.ScrollYOffset())
		}
		before := m.input.ScrollYOffset()
		m = wheelAt(t, m, tea.MouseWheelUp, rows[i%len(rows)])
		if got := m.input.ScrollYOffset(); got >= before {
			t.Fatalf("a notch on screen row %d left the window at %d, want it above %d", rows[i%len(rows)], got, before)
		}
	}
	if got := m.viewport.YOffset(); got != transcript {
		t.Errorf("transcript offset = %d after the notches, want it left at %d", got, transcript)
	}

	down := wheelAt(t, m, tea.MouseWheelDown, y0)
	if got := down.input.ScrollYOffset(); got != delta {
		t.Errorf("a notch down from the top left the window at %d, want %d", got, delta)
	}
}

// TestWheelOverAFittingPromptBoxScrollsTheTranscript: a box whose draft fits has nothing out of
// sight to scroll to, so a notch over it is the transcript's exactly as before the box could scroll.
func TestWheelOverAFittingPromptBoxScrollsTheTranscript(t *testing.T) {
	t.Parallel()
	m := step(t, modelWithOverlayRoomAt(t, 80, 24, testOpts), tea.PasteMsg{Content: "a short draft"})
	_, y0, _, _ := m.inputContentRect()
	line, col := m.input.Line(), m.input.Column()

	next := wheelAt(t, m, tea.MouseWheelUp, y0)
	if next.viewport.YOffset() == m.viewport.YOffset() {
		t.Errorf("transcript stayed at %d: a notch over a fitting box is the transcript's", m.viewport.YOffset())
	}
	if next.input.Line() != line || next.input.Column() != col {
		t.Errorf("caret moved to (%d,%d), want it left at (%d,%d)", next.input.Line(), next.input.Column(), line, col)
	}
}

// TestWheelOverAnInertOverflowingPromptBoxScrollsTheTranscript: the box takes a notch only where it
// takes a click — while it is editable — so at the errored dismiss an overflowing draft stays still
// and the notch scrolls the transcript.
func TestWheelOverAnInertOverflowingPromptBoxScrollsTheTranscript(t *testing.T) {
	t.Parallel()
	m, y0, _ := overflowingDraftModel(t, maxInputRows+8)
	m.state = stateErrored
	line, col, offset := m.input.Line(), m.input.Column(), m.input.ScrollYOffset()

	next := wheelAt(t, m, tea.MouseWheelUp, y0)
	if next.viewport.YOffset() == m.viewport.YOffset() {
		t.Errorf("transcript stayed at %d: a notch over an inert box is the transcript's", m.viewport.YOffset())
	}
	if next.input.Line() != line || next.input.Column() != col || next.input.ScrollYOffset() != offset {
		t.Errorf("caret (%d,%d) window %d after the notch, want (%d,%d) window %d",
			next.input.Line(), next.input.Column(), next.input.ScrollYOffset(), line, col, offset)
	}
}

// TestWheelOverARecalledPromptBoxEndsRecall: a notch in the box is acting in it, as a click is, so a
// recalled entry becomes an ordinary draft — the next ↑ moves the caret instead of walking recall.
func TestWheelOverARecalledPromptBoxEndsRecall(t *testing.T) {
	t.Parallel()
	entry := draftLines(maxInputRows + 8)
	m := step(t, modelWithOverlayRoomAt(t, 80, 24, testOpts), recallLoadedMsg{entries: []string{"older entry", entry}})
	m = step(t, m, keyUp())
	if !m.recall.active || m.input.Value() != entry {
		t.Fatalf("precondition: ↑ on the empty box did not recall the newest entry (active %v)", m.recall.active)
	}
	_, y0, _, _ := m.inputContentRect()
	// The frame paints between the two messages, as the program's does: the paint is what hands the
	// widget's window the recalled entry's rows to scroll over (its View sets the shared viewport's
	// content), and the notch then re-clamps that window onto the caret before it steps.
	_ = m.inputView()

	m = wheelAt(t, m, tea.MouseWheelUp, y0)
	if m.recall.active {
		t.Fatal("recall still active after a notch in the box")
	}
	row := m.caretVisualRow()
	m = step(t, m, keyUp())
	if got := m.input.Value(); got != entry {
		t.Fatalf("↑ after the notch replaced the draft with %q, want the recalled entry kept", got)
	}
	if got := m.caretVisualRow(); got != row-1 {
		t.Errorf("caret on row %d after ↑, want row %d", got, row-1)
	}
}

// TestArrowKeysReachEveryRowOfAnOverflowingDraft: ↑/↓ are the caret's on a typed draft, whatever
// recall holds, so they walk the window to the draft's first row and back to its last.
func TestArrowKeysReachEveryRowOfAnOverflowingDraft(t *testing.T) {
	t.Parallel()
	m, _, _ := overflowingDraftModel(t, maxInputRows+8)
	m = step(t, m, recallLoadedMsg{entries: []string{"a recorded prompt"}})
	draft, last := m.input.Value(), m.input.LineCount()-1
	bottom := m.input.ScrollYOffset()

	for i := 0; m.caretVisualRow() > 0; i++ {
		if i > maxInputRows+8 {
			t.Fatalf("↑ never reached the first row: caret stuck on row %d", m.caretVisualRow())
		}
		m = step(t, m, keyUp())
	}
	if m.input.ScrollYOffset() != 0 || m.input.Line() != 0 {
		t.Errorf("at the first row: window %d, line %d, want 0 and 0", m.input.ScrollYOffset(), m.input.Line())
	}
	for i := 0; m.input.Line() < last; i++ {
		if i > maxInputRows+8 {
			t.Fatalf("↓ never reached the last row: caret stuck on line %d", m.input.Line())
		}
		m = step(t, m, keyDown())
	}
	if got := m.input.ScrollYOffset(); got != bottom {
		t.Errorf("at the last row: window %d, want %d", got, bottom)
	}
	if got := m.input.Value(); got != draft {
		t.Errorf("the arrows changed the draft to %q: recall took a key", got)
	}
}
