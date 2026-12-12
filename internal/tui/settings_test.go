package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/scheme"
)

// keyBackspace is the rune-pop of an edit buffer and the arming key of a reset — the one keypress the
// settings pane gives two meanings, told apart by what the pane is doing (settingsKind).
func keyBackspace() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeyBackspace} }

// typeSetting sends text into an open edit buffer one printable keypress at a time, the way a human
// fills it.
func typeSetting(t *testing.T, m Model, text string) Model {
	t.Helper()
	for _, r := range text {
		m = step(t, m, keyRune(r))
	}
	return m
}

// ----------------------------------------------------------------------------
// /settings — the full-height configuration pane (settings.go)
// ----------------------------------------------------------------------------

// settingsTestRows fabricates n setting rows across two sections — the shape the binary's registry
// hands the pane (cmd/apogee/settingsrows.go), reduced to what the renderer reads. The paths and
// values are indexed so a row can be found in a painted frame by name, and every row carries a
// description, as every registry row does.
func settingsTestRows(n int) []SettingRow {
	rows := make([]SettingRow, 0, n)
	for i := range n {
		section := "Upstream"
		if i >= n/2 {
			section = "Interface"
		}
		rows = append(rows, SettingRow{
			Path:     fmt.Sprintf("key-%02d", i),
			Section:  section,
			Kind:     SettingString,
			Value:    fmt.Sprintf("value-%02d", i),
			Default:  "",
			Editable: true,
			Desc:     fmt.Sprintf("what key-%02d is for", i),
		})
	}
	return rows
}

// settingsModel is a ready 80×24 model with a rows provider wired and the pane CLOSED — the state
// /settings is typed into.
func settingsModel(t *testing.T, rows []SettingRow) Model {
	t.Helper()
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows: func() []SettingRow { return rows },
	}
	return newTestModelEng(t, &fakeEngine{}, opts)
}

// settingsFrameModel is a model of the given size with the pane already OPEN over n fabricated rows
// — the state every frame-level and painted property below asserts against. One row's value carries
// the grapheme the two width measures disagree about, so a pane composed in one measure and painted
// in the other cannot pass by luck (ADR 0030).
func settingsFrameModel(t *testing.T, width, height, n int) Model {
	t.Helper()
	rows := settingsTestRows(n)
	rows[1].Value = "danger " + vs16Warning
	opts := Options{Workspace: "/ws/a", Settings: fakeSettingsHost{rows: func() []SettingRow { return rows }}}
	m := modelWithOverlayRoomAt(t, width, height, opts)
	m.settings = settingsPane{open: true}
	m.layout()
	return m
}

// openSettingsPane opens the pane the way the human does: the whole-line verb, submitted.
func openSettingsPane(t *testing.T, m Model) Model {
	t.Helper()
	m.input.SetValue("/settings")
	m = step(t, m, keyEnter())
	if !m.settings.open {
		t.Fatalf("/settings did not open the pane; notes = %+v", m.transcript.entries)
	}
	return m
}

// /settings is synchronous and idle-safe like /sessions: it opens the pane, launches no worker, and
// empties the box the verb was typed into.
func TestSettingsCommandOpensThePane(t *testing.T) {
	t.Parallel()
	typed := settingsModel(t, settingsTestRows(6))
	typed.input.SetValue("/settings")
	m, cmd := stepCmd(t, typed, keyEnter())

	if !m.settings.open {
		t.Fatalf("the pane is closed after /settings; notes = %+v", m.transcript.entries)
	}
	if m.state != stateIdle {
		t.Errorf("state = %v, want idle (/settings must not launch a worker)", m.state)
	}
	if cmd != nil {
		t.Error("/settings returned a Cmd; it drives no worker and no off-loop read")
	}
	if v := m.input.Value(); v != "" {
		t.Errorf("input not cleared: %q", v)
	}
	if m.settings.selected != 0 {
		t.Errorf("selection opens at row %d, want the first row", m.settings.selected)
	}
	if pane := m.renderSettings(); !strings.Contains(strip(pane), "key-00") {
		t.Errorf("the pane does not list the first key:\n%s", strip(pane))
	}
}

// An unwired provider is the nil-seam degrade every other Options provider takes: one honest note
// and NO overlay. A modal pane with nothing in it would be worse than the sentence explaining it —
// and it would swallow every key while saying nothing.
func TestSettingsCommandWithoutRowsNotesAndOpensNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		rows []SettingRow // nil provider when unwired below
		wire bool
	}{
		{"no provider wired", nil, false},
		{"provider with no rows", []SettingRow{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := testOpts
			if tc.wire {
				opts.Settings = fakeSettingsHost{
					rows: func() []SettingRow { return tc.rows },
				}
			}
			m := newTestModelEng(t, &fakeEngine{}, opts)
			m.input.SetValue("/settings")
			m = step(t, m, keyEnter())

			if m.settings.open {
				t.Fatal("the pane opened with no rows to show")
			}
			if got := lastNote(m); got != noSettingsNote {
				t.Errorf("note = %q, want %q", got, noSettingsNote)
			}
			if pane := m.renderSettings(); pane != "" {
				t.Errorf("a closed pane rendered %q", strip(pane))
			}
		})
	}
}

// ↑/↓ walk the KEYS and wrap at both ends (the pickerKey idiom); a printable key types into the
// filter, and every key that neither walks nor types — tab, a ctrl chord — is swallowed: the pane is
// modal, and the input box behind a full-height pane is a box the human cannot read.
func TestSettingsPaneNavigationWrapsAndSwallowsWhatDoesNotType(t *testing.T) {
	t.Parallel()
	rows := settingsTestRows(4)
	m := openSettingsPane(t, settingsModel(t, rows))

	m = step(t, m, keyUp())
	if want := len(rows) - 1; m.settings.selected != want {
		t.Errorf("↑ from the first row selected %d, want a wrap to %d", m.settings.selected, want)
	}
	m = step(t, m, keyDown())
	if m.settings.selected != 0 {
		t.Errorf("↓ from the last row selected %d, want a wrap to 0", m.settings.selected)
	}
	m = step(t, m, keyDown())
	if m.settings.selected != 1 {
		t.Errorf("↓ selected %d, want 1", m.settings.selected)
	}

	// A printable key types into the filter rather than the draft; tab and a ctrl chord type nothing
	// and move nothing.
	m = step(t, m, keyRune('x'))
	if got := m.settings.filter.value(); got != "x" {
		t.Errorf("filter after %q = %q, want %q", "x", got, "x")
	}
	for _, k := range []tea.KeyPressMsg{keyTab(), keyCtrl('x'), keyCtrlG()} {
		m = step(t, m, k)
		if got := m.settings.filter.value(); got != "x" {
			t.Errorf("after %q the filter = %q, want it untouched (%q)", k.String(), got, "x")
		}
		if m.settings.kind != settingsKeyList || !m.settings.open {
			t.Errorf("after %q pane = %+v, want the key list still open", k.String(), m.settings)
		}
	}

	// ⌫ trims the filter back to empty — "x" matched nothing, so the highlight went to the top, where
	// the first match will be — and ⏎ on a STRING row opens its edit buffer on the spot, driving no
	// Cmd either way: every one of the pane's own acts is synchronous.
	m = step(t, m, keyBackspace())
	if got := m.settings.filter.value(); got != "" || m.settings.selected != 0 {
		t.Errorf("after ⌫ filter = %q, selected = %d; want an empty filter and the top row", got, m.settings.selected)
	}
	m = step(t, m, keyDown())
	m, cmd := stepCmd(t, m, keyEnter())
	if v := m.input.Value(); v != "" {
		t.Errorf("a key reached the input box behind the pane: %q", v)
	}
	if cmd != nil {
		t.Error("a keypress in the pane returned a Cmd; it drives nothing off the loop")
	}
	if !m.settings.open || m.settings.selected != 1 || m.settings.kind != settingsValueBuffer {
		t.Errorf("pane = %+v, want it open on row 1 with the row's edit buffer", m.settings)
	}
}

// esc is the way out, and it closes the pane whole: the next frame is the conversation again.
func TestSettingsPaneEscCloses(t *testing.T) {
	t.Parallel()
	m := step(t, openSettingsPane(t, settingsModel(t, settingsTestRows(6))), keyEsc())

	// DeepEqual rather than ==: the pane carries the edit field's widget now, which is not a
	// comparable type. The claim is unchanged — esc leaves the pane at exactly its zero value.
	if !reflect.DeepEqual(m.settings, settingsPane{}) {
		t.Errorf("pane = %+v, want the zero value (closed)", m.settings)
	}
	if pane := m.renderSettings(); pane != "" {
		t.Errorf("a closed pane still rendered:\n%s", strip(pane))
	}
	if got := m.frameOverlays().block(paneSettings); got != "" {
		t.Errorf("the frame still stacks the pane's block:\n%s", strip(got))
	}
}

// The rows are DERIVED on every key and every frame, so a list that SHRANK under the open pane
// clamps the selection instead of indexing past its end — the picker's own posture, and here the
// list is the binary's live resolution (item 7 persists edits under this very pane).
func TestSettingsPaneClampsSelectionToRowsThatShrank(t *testing.T) {
	t.Parallel()
	rows := settingsTestRows(6)
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows: func() []SettingRow { return rows },
	}
	m := openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))

	for range 5 {
		m = step(t, m, keyDown())
	}
	if m.settings.selected != 5 {
		t.Fatalf("selection = %d, want the last of six rows", m.settings.selected)
	}

	rows = settingsTestRows(2) // the provider now answers with a shorter list
	m = step(t, m, keyDown())
	if m.settings.selected >= 2 {
		t.Errorf("selection = %d, want it clamped inside the two rows that are left", m.settings.selected)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "key-01") {
		t.Errorf("the pane does not list the shorter offering:\n%s", pane)
	}
}

// The row schema: a blank spacer and a single-cell header wherever the section changes, then one row
// per key with its value, its override marker and its read-only pointer each in a column of its own
// (the Column contract, layout.md). The selection indexes KEYS and the display index follows the
// labels, so the ❯ can never land on one there is nothing to do with — and each display row carries
// what it IS (popupRowKind), which is how the painter tells a section label from the keys under it.
//
// The FIRST section takes no spacer: the description header above the list closes with a blank line
// of its own (settingsBody), and a second would open the pane on a gap.
func TestSettingsDisplayRowsInterleaveSectionHeaders(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		{Path: "endpoint", Section: "Upstream", Value: "http://h:1111", Editable: true},
		{Path: "mode", Section: "Upstream", Value: "auto", Editable: true,
			Source: SettingFromEnv, SourceName: "APOGEE_MODE", OutranksGlobal: true, OutranksProject: true},
		{Path: "servers", Section: "Upstream", Value: "3 servers", EditPointer: "⏎ opens $EDITOR", ExternalEdit: true},
		{Path: "ui.spinner", Section: "Interface", Value: "snake", Editable: true},
	}

	got := Model{}.settingsDisplayRows(rows, 3)

	want := []popupRow{
		{"Upstream"},
		{"endpoint", "http://h:1111", "", ""},
		{"mode", "auto", "(env)", ""},
		{"servers", "3 servers", "", "· ⏎ opens $EDITOR"},
		{""},
		{"Interface"},
		{"ui.spinner", "snake", "", ""},
	}
	wantKinds := []popupRowKind{
		popupRowHeading, popupRowPlain, popupRowPlain, popupRowPlain,
		popupRowPlain, popupRowHeading, popupRowPlain,
	}
	if len(got.rows) != len(want) {
		t.Fatalf("display rows = %q, want %q", got.rows, want)
	}
	for i := range want {
		if strings.Join(got.rows[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("row %d = %q, want %q", i, got.rows[i], want[i])
		}
	}
	if !reflect.DeepEqual(got.kinds, wantKinds) {
		t.Errorf("row kinds = %v, want %v", got.kinds, wantKinds)
	}
	if want := 6; got.selected != want {
		t.Errorf("selected display row = %d, want %d — the labels above it shift it down", got.selected, want)
	}
}

// The description header is the pane's own first block: the "Description:" label, what the key under
// the ❯ is FOR beside it, and a blank line closing it off from the list
// (docs/layout/settings-screen-layout.md). It follows the selection, and it is a FIXED-height region
// — a one-line description and a four-line one compose the same number of lines — so walking the
// list moves the highlight and nothing else (ADR 0037 decision 9). What a long description loses is
// its tail, to an ellipsis, rather than the list losing a row to it.
func TestSettingsPaneDescriptionHeaderNamesTheSelectedRowAtAFixedHeight(t *testing.T) {
	t.Parallel()
	rows := settingsTestRows(4)
	rows[0].Desc = "Short."
	rows[1].Desc = strings.Repeat("a description with plenty to say for itself ", 6)
	m := openSettingsPane(t, settingsModel(t, rows))

	first := strings.Split(m.settingsBody(rows), "\n")
	if want := settingsDescLabel + " " + rows[0].Desc; first[0] != want {
		t.Errorf("header line = %q, want %q", first[0], want)
	}
	if want := settingsDescLines + 1; len(first) != want {
		t.Errorf("a one-line description composed %d header lines, want the fixed %d", len(first), want)
	}
	if last := first[len(first)-1]; last != "" {
		t.Errorf("the header does not end on its blank line: %q", last)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, settingsDescLabel+" Short.") {
		t.Errorf("the pane does not paint the header:\n%s", pane)
	}
	if colorActive(m.th) {
		if got := m.renderSettings(); !strings.Contains(got, styleSGR(m.th.popupBodyLead)) {
			t.Errorf("the %q label is not painted as a heading:\n%s", settingsDescLabel, strip(got))
		}
	}

	moved := step(t, m, keyDown())
	second := strings.Split(moved.settingsBody(rows), "\n")
	if want := settingsDescLines + 1; len(second) != want {
		t.Fatalf("a long description composed %d header lines, want the same fixed %d", len(second), want)
	}
	if tail := second[settingsDescLines-1]; !strings.HasSuffix(tail, "…") {
		t.Errorf("the region's last line = %q, want the overflow elided into it", tail)
	}
	if strings.Contains(strip(moved.renderSettings()), settingsDescLabel+" Short.") {
		t.Errorf("the header still describes the row above the selection:\n%s", strip(moved.renderSettings()))
	}
	// The fixed height is what the list is spared: the same keys are on the screen either way.
	if a, b := strings.Count(strip(m.renderSettings()), "key-"), strings.Count(strip(moved.renderSettings()), "key-"); a != b {
		t.Errorf("the list jumped from %d rows to %d when the description changed length", a, b)
	}
}

// The pane names itself in BOLD (docs/layout/settings-screen-layout.md's **SETTINGS**) — and it does
// so through the shared chrome every popup's title is painted with (th.presentTitle) rather than
// through anything of its own. That is the point of pinning it here: a requirement met by the module
// is one this pane cannot drift away from, and the guard says which style carries it.
func TestSettingsPaneTitleIsPaintedBold(t *testing.T) {
	t.Parallel()
	m := settingsFrameModel(t, 80, 30, 6)

	if !colorActive(m.th) {
		t.Skip("no colour on this profile: the weight is the whole claim")
	}
	line := popupLineWith(t, m.renderSettings(), settingsTitle)
	if !strings.Contains(line, styleSGR(m.th.presentTitle)) {
		t.Errorf("the pane's title is not painted as a heading: %q", line)
	}
}

// The sections read as sections: a blank line above each label after the first, the label itself in
// white where the rows under it are faint (docs/layout/settings-screen-layout.md requirements 3 and
// 4). The spacer is a display row like any other — it scrolls with the list — and no keypress can
// land the selection on either.
func TestSettingsPaneSectionsAreSpacedAndLabelledInWhite(t *testing.T) {
	t.Parallel()
	m := settingsFrameModel(t, 80, 40, 8)

	lines := popupLines(m.renderSettings())
	label := -1
	for i, ln := range lines {
		if popupInterior(ln) == "Interface" {
			label = i
			break
		}
	}
	if label < 1 {
		t.Fatalf("no section label on the pane:\n%s", strip(m.renderSettings()))
	}
	if above := popupInterior(lines[label-1]); above != "" {
		t.Errorf("the row above the section label is %q, want the spacer", above)
	}
	if !colorActive(m.th) {
		return // the styling is the rest of the claim, and this profile emits none
	}
	if !strings.Contains(lines[label], styleSGR(m.th.popupHeading)) {
		t.Errorf("the section label is not painted white: %q", lines[label])
	}
	if strings.Contains(lines[label], styleSGR(m.th.statusFaint)) {
		t.Errorf("the section label is still painted as a faint row: %q", lines[label])
	}
}

// The row being EDITED says so in colour (docs/layout/settings-screen-layout.md requirement 2): the
// buffer's row carries the edit tone rather than the plain selection bar, and the pane knows it is
// editing whichever second step holds a row — the buffer typed into on the row, or the enum
// sub-list answering about it.
func TestSettingsPaneLightsTheRowItIsEditing(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStringRow(), settingsEnumRow()}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	if display := m.settingsDisplayRows(rows, 0); display.kinds[display.selected] != popupRowPlain {
		t.Fatalf("a row nothing is editing has kind %v, want it plain", display.kinds[display.selected])
	}

	m = step(t, m, keyEnter())

	display := m.settingsDisplayRows(rows, 0)
	if got := display.kinds[display.selected]; got != popupRowEditing {
		t.Errorf("the buffered row has kind %v, want %v", got, popupRowEditing)
	}
	if !m.settingsEditing(rows[0]) || m.settingsEditing(rows[1]) {
		t.Error("settingsEditing does not name the buffered row alone")
	}
	if colorActive(m.th) {
		line := popupLineWith(t, m.renderSettings(), rows[0].Path)
		if !strings.Contains(line, styleSGR(m.th.popupEdit)) {
			t.Errorf("the edited row is not lit: %q", line)
		}
		if strings.Contains(line, styleSGR(m.th.userBlock)) {
			t.Errorf("the edited row still carries the plain selection bar: %q", line)
		}
	}

	// The enum's second step holds a row too, and it is the parent row that is being edited.
	enum := step(t, step(t, m, keyEsc()), keyDown())
	if enum = step(t, enum, keyEnter()); enum.settings.kind != settingsEnumList {
		t.Fatalf("pane = %+v, want the value sub-list open", enum.settings)
	}
	if !enum.settingsEditing(rows[1]) {
		t.Error("the enum sub-list's parent row does not read as the row being edited")
	}
}

// The header and the legend are the pane's, and the LIST is what gives way: at every window the pane
// is drawn in the legend is on the screen and the description block keeps its lines ahead of the
// rows — and where the frame is too short to seat the whole region, what it dropped is counted
// (popupElisionMarker) rather than dropped quietly.
func TestSettingsPaneSeatsItsHeaderAndLegendAtEveryHeight(t *testing.T) {
	t.Parallel()
	for _, height := range []int{smallestOverlayWindow, 13, 14, 16, 20, 24, 30} {
		t.Run(fmt.Sprintf("%d rows", height), func(t *testing.T) {
			t.Parallel()
			pane := strip(settingsFrameModel(t, 80, height, 40).frameOverlays().block(paneSettings))
			if pane == "" {
				return // the pane gave way whole; the status line carries that fact (its own test)
			}
			if !strings.Contains(pane, settingsHint) {
				t.Errorf("the pane dropped its legend:\n%s", pane)
			}
			if !strings.Contains(pane, settingsDescLabel) && !elisionMarkerPattern.MatchString(pane) {
				t.Errorf("the pane dropped its description header with no accounting:\n%s", pane)
			}
		})
	}

	// With rows to spare the whole region is seated — label, description, blank — and the list
	// scrolls under it.
	pane := strip(settingsFrameModel(t, 80, 30, 40).frameOverlays().block(paneSettings))
	if want := settingsDescLabel + " what key-00 is for"; !strings.Contains(pane, want) {
		t.Errorf("the header does not describe the selected row (%q):\n%s", want, pane)
	}
	for _, want := range []string{"key-00", settingsHint} {
		if !strings.Contains(pane, want) {
			t.Errorf("the pane does not show %q:\n%s", want, pane)
		}
	}
}

// A row's cells are escape-stripped at the producer, as the popup module's contract requires: a
// config value is a FILE's text, and a file on this machine is no more trusted than a model's reply
// (doc.go). One unterminated OSC 8 opener would otherwise turn the rest of the frame into a link.
func TestSettingsRowCellsStripEscapes(t *testing.T) {
	t.Parallel()
	row := SettingRow{
		Path:        "host\x1b]8;;http://evil\x1b\\-alias",
		Value:       "one\x1bctwo",
		EditPointer: "edit \x1b[31min config.yaml",
	}

	for i, cell := range (&Model{}).settingRowCells(row) {
		if strings.ContainsRune(cell, 0x1b) {
			t.Errorf("cell %d carries an ESC byte: %q", i, cell)
		}
	}
}

// TestSettingsPaneBreathesAboveItsHint pins this pane's two ends, which are the house rule spent
// one blank instead of two: the blank the DESCRIPTION region closes with (settingsBody) is the
// pane's breathing row above its list — the pane asks for no popupSpec.rowPadAbove of its own, and
// the region still closes on exactly the two blanks it always did — while the list stands one blank
// clear of the key legend below it (popupRowStyle.padBelow), like every other boxed pane.
func TestSettingsPaneBreathesAboveItsHint(t *testing.T) {
	t.Parallel()
	m := settingsFrameModel(t, 80, 24, 40)
	lines := popupLines(m.frameOverlays().block(paneSettings))

	desc := -1
	for i, line := range lines {
		if strings.HasPrefix(popupInterior(line), settingsDescLabel) {
			desc = i
			break
		}
	}
	if desc < 0 {
		t.Fatalf("the pane paints no %q header:\n%s", settingsDescLabel, strip(m.frameOverlays().block(paneSettings)))
	}
	// The region is settingsDescLines tall and closes with a blank of its own: with a one-line
	// description that is two blanks, the second of them the block's breathing row.
	for i := desc + 1; i <= desc+settingsDescLines; i++ {
		if got := popupInterior(lines[i]); got != "" {
			t.Errorf("line %d under %q is %q, want one of the region's two blanks", i-desc, settingsDescLabel, got)
		}
	}
	if got := popupInterior(lines[desc+settingsDescLines+1]); got == "" {
		t.Errorf("the list opens on a third blank under %q, want it flush against the region's own",
			settingsDescLabel)
	}
	if got := popupInterior(lines[len(lines)-3]); got != "" {
		t.Errorf("the line over the key legend is %q, want the blank the list closes on", got)
	}
	if got := popupInterior(lines[len(lines)-2]); got == "" {
		t.Errorf("the pane closes on a blank rather than on its key legend:\n%s", strip(m.frameOverlays().block(paneSettings)))
	}
}

// The full-height rule: while the pane is open the transcript keeps NO rows at all, and the pane is
// as tall as the whole budget the frame had to give — not the eight-row window the picker and the
// browser cap themselves at (ratified call 1 of the settings-screen plan).
func TestSettingsPaneClaimsTheWholeTranscriptBudget(t *testing.T) {
	t.Parallel()
	// Two rows taller than the package's usual 24-row fixture: the pane now spends one of its lines
	// on the blank over its key legend (settingsKeyListSpec), and at 24 rows the budget left it
	// exactly the picker's eight — a tie the claim below cannot be read off.
	m := settingsFrameModel(t, 80, 26, 40)

	ov := m.frameOverlays()
	budget := m.transcriptBudget()
	if got := lipgloss.Height(ov.block(paneSettings)); got != budget {
		t.Errorf("the pane is %d rows of the %d the frame had to give:\n%s", got, budget, strip(ov.block(paneSettings)))
	}
	if got := ov.transcriptRows(budget); got != 0 {
		t.Errorf("the transcript kept %d rows under a full-height pane, want none", got)
	}
	if got := len(strings.Split(strip(m.View().Content), "\n")); got != m.height {
		t.Errorf("composed frame is %d rows on a %d-row terminal", got, m.height)
	}
	// Well past maxPickerRows: the pane asks for every row it has and the budget is the only cap.
	shown := strings.Count(strip(ov.block(paneSettings)), "key-")
	if shown <= maxPickerRows {
		t.Errorf("the pane showed %d key rows, want more than the picker's %d-row taste:\n%s",
			shown, maxPickerRows, strip(ov.block(paneSettings)))
	}
}

// D2, for the frame's first full-height pane: it never promises rows the frame cannot hold. The pane
// takes the transcript's reserve, and NOTHING else moves — the band keeps its shape, the box keeps
// its rows, and the composed frame fits every window the pane can be drawn in at all.
func TestSettingsPaneFitsEveryWindowItIsDrawnIn(t *testing.T) {
	t.Parallel()
	for _, staged := range []int{0, 5} {
		for _, width := range []int{80, narrowOverlayWindow} {
			for _, height := range []int{8, 10, 11, smallestOverlayWindow, 13, 14, 16, 20, 24, 30} {
				t.Run(fmt.Sprintf("%d staged/%d×%d", staged, width, height), func(t *testing.T) {
					t.Parallel()
					m := withStagedRows(settingsFrameModel(t, width, height, 40), staged)

					plainFrame := strip(m.View().Content)
					frame := strings.Split(plainFrame, "\n")
					if len(frame) > max(height, m.frameFloorRows()) {
						t.Errorf("composed frame is %d rows on a %d-row terminal (+%d):\n%s",
							len(frame), height, len(frame)-height, plainFrame)
					}
					if last := strings.TrimSpace(frame[len(frame)-1]); last == "" {
						t.Errorf("last frame row is blank, want the ▁ bottom-edge hairline:\n%s", plainFrame)
					}
					// Seated or not, the frame says the pane is open: the pane's own title where it was
					// drawn, the status line's give-way note where it was not.
					pane := m.frameOverlays().block(paneSettings)
					switch {
					case pane == "" && !strings.Contains(plainFrame, settingsGiveWayNote):
						t.Errorf("the pane gave way with nothing on the status line:\n%s", plainFrame)
					case pane != "" && !strings.Contains(plainFrame, settingsTitle):
						t.Errorf("the pane is drawn but does not name itself:\n%s", plainFrame)
					}
					// A drawn pane showing no rows owes the count, exactly as every other pane does
					// (popupTitleLine): the window that seats none is the case the scroll cannot answer.
					if pane != "" && !strings.Contains(plainFrame, "key-00") &&
						!elisionMarkerPattern.MatchString(plainFrame) {
						t.Errorf("pane hid every one of its rows with no marker anywhere:\n%s", plainFrame)
					}
				})
			}
		}
	}
}

// A pane that gives way entirely leaves its fact on the status line (layout.md) — and for this pane
// the fact has to carry the way OUT: it is swallowing every key on a window that is showing none of
// it, so a frame that looked idle would leave the human with a dead keyboard.
func TestSettingsGiveWayLeavesItsFactOnTheStatusLine(t *testing.T) {
	t.Parallel()
	// Eleven rows: three of transcript budget, one short of the four an honest pane needs.
	m := settingsFrameModel(t, 80, 11, 40)

	if m.settingsSeated() {
		t.Fatal("the pane is seated at eleven rows — test premise broken")
	}
	if got := m.frameOverlays().block(paneSettings); got != "" {
		t.Errorf("an unseated pane rendered:\n%s", strip(got))
	}
	if got := strip(m.statusLine()); !strings.Contains(got, settingsGiveWayNote) {
		t.Errorf("status line = %q, want it to carry %q", got, settingsGiveWayNote)
	}

	// And it is the OPEN pane's fact alone: a closed one leaves the idle slot as empty as it was.
	m.settings = settingsPane{}
	if got := strip(m.statusLine()); strings.Contains(got, settingsGiveWayNote) {
		t.Errorf("status line = %q with the pane closed, want no give-way note", got)
	}
}

// ----------------------------------------------------------------------------
// Editing: bool toggle and enum sub-list, persisted per edit (ADR 0035)
// ----------------------------------------------------------------------------

// fakeSettingsHost is the binary's settings seam, faked one half at a time: each half is a func a
// test wires, and a half left nil answers exactly as the contract says an unwired one does — no
// rows to show, the nil-seam refusal out of either write, and an apply that reports the key already
// in effect and moves nothing. That per-half blank is how the degrades [SettingsHost] documents are
// provoked without a fake per combination of wired halves.
//
// rows is a provider rather than a slice because it is one on the real seam: a test that swaps the
// list under an open pane is asserting that the pane re-derives, so the fake must ask again too.
type fakeSettingsHost struct {
	rows    func() []SettingRow
	write   func(path, value string) error
	reset   func(path string) error
	saveTo  func(target SettingTarget, path, value string) (SettingOutcome, error)
	resetIn func(target SettingTarget, path string) (SettingOutcome, error)
	// merge, when set, answers Write for the side panel's two lists in write's place, as the
	// binary's merge does: handed a gesture's one-section delta, it answers the whole list the file
	// would then resolve to. Nil leaves those keys to write like any other.
	merge func(path, delta string) (string, error)
	apply func(path, value string) (string, error)
	// applyWatched, when set, answers Apply in apply's place and is told whether a watched save asked.
	applyWatched func(path, value string, watched bool) (string, error)
}

func (h fakeSettingsHost) Rows() []SettingRow {
	if h.rows == nil {
		return nil
	}
	return h.rows()
}

// Write answers the value it was handed as the landed text — the fake keeps no file to re-resolve,
// so a write the seam accepts lands exactly as spelled — save for a side-panel list's delta, which
// merge answers when it is wired.
func (h fakeSettingsHost) Write(path, value string) (string, error) {
	isPanelList := path == domain.UIKeySidePanelSections || path == domain.UIKeySidePanelFolded
	if isPanelList && h.merge != nil {
		return h.merge(path, value)
	}
	if h.write == nil {
		return "", errors.New(noSettingsWriterNote)
	}
	return value, h.write(path, value)
}

func (h fakeSettingsHost) Reset(path string) error {
	if h.reset == nil {
		return errors.New(noSettingsWriterNote)
	}
	return h.reset(path)
}

func (h fakeSettingsHost) SaveTo(target SettingTarget, path, value string) (SettingOutcome, error) {
	if h.saveTo == nil {
		return SettingOutcome{}, errors.New(noSettingsWriterNote)
	}
	return h.saveTo(target, path, value)
}

func (h fakeSettingsHost) ResetIn(target SettingTarget, path string) (SettingOutcome, error) {
	if h.resetIn == nil {
		return SettingOutcome{}, errors.New(noSettingsWriterNote)
	}
	return h.resetIn(target, path)
}

func (h fakeSettingsHost) Apply(path, value string, watched bool) (string, error) {
	if h.applyWatched != nil {
		return h.applyWatched(path, value, watched)
	}
	if h.apply == nil {
		return "", nil
	}
	return h.apply(path, value)
}

// settingsWriteLog is the binary's write half, faked: what the pane asked to be persisted, in order,
// plus the error the next write is refused with. A log is the whole of what this fake needs to be —
// the pane never reads a value back, so there is no file for it to stand in for.
type settingsWriteLog struct {
	writes []settingEdit
	resets []string
	err    error

	// The apply half of the same keypress (ADR 0037): the dispatcher the binary wires behind
	// [SettingsHost.Apply], as a spy. applies records every key routed OUT of the renderer — the
	// renderer-owned keys never reach it — note is the boundary sentence the seam hands back, and
	// applyErr is an apply that failed AFTER the write landed.
	applies   []settingEdit
	applyNote string
	applyErr  error

	// The targeted half ([SettingsHost.SaveTo], [SettingsHost.ResetIn]): every save or reset made into
	// a chosen file, with that file on the entry, and the layered answer the files give back — layered
	// stands in for the binary's re-resolution over both files; nil answers with what was handed
	// over, from the file it went to.
	targeted []settingEdit
	layered  func(edit settingEdit) SettingOutcome
}

// write and reset are the two [SettingsHost] seams. A refusal records nothing, exactly as a real refused
// splice writes nothing: the assertion "the file is unchanged" is then the log's own emptiness.
func (l *settingsWriteLog) write(path, value string) error {
	if l.err != nil {
		return l.err
	}
	l.writes = append(l.writes, settingEdit{path: path, value: value})
	return nil
}

func (l *settingsWriteLog) reset(path string) error {
	if l.err != nil {
		return l.err
	}
	l.resets = append(l.resets, path)
	return nil
}

// saveTo and resetIn are the targeted seams, refused by err exactly as write and reset are.
func (l *settingsWriteLog) saveTo(target SettingTarget, path, value string) (SettingOutcome, error) {
	return l.landTargeted(settingEdit{path: path, value: value, target: target})
}

func (l *settingsWriteLog) resetIn(target SettingTarget, path string) (SettingOutcome, error) {
	return l.landTargeted(settingEdit{path: path, reset: true, target: target})
}

func (l *settingsWriteLog) landTargeted(edit settingEdit) (SettingOutcome, error) {
	if l.err != nil {
		return SettingOutcome{}, l.err
	}
	l.targeted = append(l.targeted, edit)
	if l.layered != nil {
		return l.layered(edit), nil
	}
	return SettingOutcome{Value: edit.value, Source: SettingSource(edit.target)}, nil
}

// apply is the third seam. The ATTEMPT is recorded whether or not it succeeds, because that is the
// question the failure case asks: the apply was made, the write already stood, and the row has to
// say so.
func (l *settingsWriteLog) apply(path, value string) (string, error) {
	l.applies = append(l.applies, settingEdit{path: path, value: value})
	if l.applyErr != nil {
		return "", l.applyErr
	}
	return l.applyNote, nil
}

// settingsEditModel is a model with the pane OPEN over rows and all three settings seams wired to
// log — the state every edit flow below starts from. The engine comes back too, for the flows that
// have something to assert about it.
func settingsEditModel(t *testing.T, rows []SettingRow, log *settingsWriteLog) (Model, *fakeEngine) {
	t.Helper()
	eng := &fakeEngine{}
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return rows },
		write: log.write, reset: log.reset, apply: log.apply,
		saveTo: log.saveTo, resetIn: log.resetIn,
	}
	return openSettingsPane(t, newTestModelEng(t, eng, opts)), eng
}

// settingsBoolRow is one editable bool row — `auto-title:` as the registry describes it
// (internal/config/registry.go), a key the renderer itself applies.
func settingsBoolRow() SettingRow {
	return SettingRow{
		Path: "auto-title", Section: "Session", Kind: SettingBool, Value: "true", Default: "true",
		Editable: true, Desc: "Name a new session from its first prompt.",
	}
}

// settingsEnumRow is one editable enum row — `ui.spinner:` and its closed vocabulary, which is the
// REAL one this build animates (ParseSpinnerStyle): the key applies live in the renderer itself, so
// a fixture vocabulary would be a value the apply then had to refuse.
func settingsEnumRow() SettingRow {
	return SettingRow{
		Path: "ui.spinner", Section: "Interface", Kind: SettingEnum, Value: "snake", Default: "snake",
		EnumValues: []string{"snake", "glitter", "classic"}, Editable: true,
		Desc: "Which animation paints the status-line spinner.",
	}
}

// ⏎ on a bool toggles it and persists the toggle immediately — no second question, because a two-value
// key has none to ask. What was written is APPLIED on the same keypress (ADR 0037 decision 1), so the
// row shows it with the ` *` that says this session changed it; a second ⏎ toggles back from what was
// WRITTEN, not from the resolution the pane opened over.
func TestSettingsPaneTogglesABoolAndPersistsIt(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsBoolRow()}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	if want := []settingEdit{{path: "auto-title", value: "false"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if got, want := m.settingsValueCell(rows[0]), "false"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the value the session is running, marked as changed here", got, want)
	}
	if got := m.settingsNote(rows[0]); got != "" {
		t.Errorf("marker = %q, want none: an applied edit has nothing to caveat", got)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "false"+settingsEditMarker) {
		t.Errorf("the pane does not show the edited value and its marker:\n%s", pane)
	}

	m = step(t, m, keyEnter())

	want := []settingEdit{{path: "auto-title", value: "false"}, {path: "auto-title", value: "true"}}
	if !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want the second ⏎ to toggle back from what was written: %+v", log.writes, want)
	}
	if got, want := m.settingsValueCell(rows[0]), "true"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — one edit per key, the last one", got, want)
	}
}

// ⏎ on an enum asks WHICH value in a sub-list of its own (the /schedule two-step): the pane keeps its
// place in the frame, the vocabulary replaces the key list, ⏎ commits the highlighted value and esc
// backs out having written nothing. The sub-list opens on the value the key already holds, so a human
// who presses ⏎ twice confirms what was set instead of silently changing it.
func TestSettingsPaneEnumSubListCommitsAndBacksOut(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsEnumRow()}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	opened := step(t, m, keyEnter())

	if opened.settings.kind != settingsEnumList || opened.settings.sub.selected != 0 {
		t.Fatalf("pane = %+v, want the sub-list open on the current value (row 0)", opened.settings)
	}
	pane := strip(opened.renderSettings())
	for _, want := range []string{"ui.spinner", "snake", "glitter", "classic", "(current)", settingsEnumHint} {
		if !strings.Contains(pane, want) {
			t.Errorf("the value sub-list does not show %q:\n%s", want, pane)
		}
	}

	// esc backs out of the QUESTION, not out of the pane, and writes nothing.
	backed := step(t, opened, keyEsc())
	if !backed.settings.open || backed.settings.kind != settingsKeyList || backed.settings.sub.selected != 0 {
		t.Errorf("pane = %+v after esc, want it open again on its key list", backed.settings)
	}
	if len(log.writes) != 0 {
		t.Errorf("esc persisted %+v; backing out must write nothing", log.writes)
	}
	if list := strip(backed.renderSettings()); !strings.Contains(list, settingsHint) {
		t.Errorf("the key list did not come back:\n%s", list)
	}

	// ⏎ straight away commits the value the key already holds — the confirmation the writer no-ops.
	if confirmed := step(t, opened, keyEnter()); confirmed.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v after ⏎, want the sub-list closed", confirmed.settings)
	}
	if want := []settingEdit{{path: "ui.spinner", value: "snake"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v — the highlight opens on what is set", log.writes, want)
	}

	// And a moved highlight commits what it points at.
	log.writes = nil
	committed := step(t, step(t, opened, keyDown()), keyEnter())
	if want := []settingEdit{{path: "ui.spinner", value: "glitter"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if got, want := committed.settingsValueCell(rows[0]), "glitter"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q", got, want)
	}
	// The spinner is a key the RENDERER owns: it moved here, and the apply seam was never asked.
	assertSpinnerPaints(t, committed, SpinnerGlitter, committed.opts.UI.SpinnerColor)
	if len(log.applies) != 0 {
		t.Errorf("applies = %+v, want none: a renderer-owned key never leaves the renderer", log.applies)
	}
}

// The sub-list's question breathes over its values: one blank line between the prose asking which
// value and the first row answering it (popupSpec.rowPadAbove, the house rule renderList books for
// every list pane). The question pads neither end of itself — it is a caption on the pane and not a
// line being typed — so the blank is the ROW block's, exactly as on a pane with no body at all
// (apogee-7ur); without it the values read as more of the sentence above them.
func TestSettingsEnumSubListBreathesUnderItsQuestion(t *testing.T) {
	t.Parallel()
	row := settingsEnumRow()
	m, _ := settingsEditModel(t, []SettingRow{row}, &settingsWriteLog{})

	lines := popupLines(step(t, m, keyEnter()).renderSettings())
	question := -1
	for i, line := range lines {
		if strings.HasPrefix(popupInterior(line), row.Path+" — ") {
			question = i
			break
		}
	}
	if question < 0 {
		t.Fatalf("the sub-list paints no question naming %q:\n%s", row.Path, strings.Join(lines, "\n"))
	}
	if got := popupInterior(lines[question+1]); got != "" {
		t.Errorf("the line under the question is %q, want the blank the values are set off by", got)
	}
	if got := popupInterior(lines[question+2]); !strings.Contains(got, row.Value) {
		t.Errorf("the line after that blank is %q, want the first value row (%q)", got, row.Value)
	}
}

// settingsServerRow is the `server:` row as the registry describes it (internal/config/registry.go): a
// row picked from a sub-list like an enum, but with no vocabulary of its own — what it may hold is
// whatever [ServerHost.List] answers with — and whose ⏎ is the `/server` switch rather than a write.
func settingsServerRow() SettingRow {
	return SettingRow{
		Path: "server", Section: "Upstream", Kind: SettingServer, Value: "test-host",
		Editable: true, Desc: "Which servers: entry a session starts on.",
	}
}

// settingsServerModel is the pane OPEN over that one row with the upstream seams wired: the live
// list of switchable servers and the spy that records every move it is asked to make. The three
// settings seams are wired too, so a test can prove this row reaches none of them.
func settingsServerModel(t *testing.T, servers func() []ServerChoice, sw *fakeSwitch, log *settingsWriteLog) Model {
	t.Helper()
	rows := []SettingRow{settingsServerRow()}
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return rows },
		write: log.write, reset: log.reset, apply: log.apply,
	}
	seams := serverSeams(&opts)
	seams.list, seams.switchTo = servers, sw.switchTo
	return openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))
}

// ⏎ on the `server` row opens the same sub-list an enum opens — never a text buffer — over the
// servers this session can move to, with "(current)" on the one it is ON (ADR 0037 decision 4). The
// list is the PROVIDER's answer at the moment the question is asked, so a `servers:` block that
// gained an entry mid-session offers it the next time the row is opened.
func TestSettingsServerRowPicksFromTheLiveList(t *testing.T) {
	t.Parallel()
	servers := twoServers
	m := settingsServerModel(t, func() []ServerChoice { return servers }, &fakeSwitch{}, &settingsWriteLog{})

	opened := step(t, m, keyEnter())

	if opened.settings.kind != settingsEnumList {
		t.Fatalf("pane = %+v, want the value sub-list — the server row never opens a text buffer", opened.settings)
	}
	if opened.settings.sub.selected != 0 {
		t.Errorf("sub = %d, want the row for the server this session is on", opened.settings.sub.selected)
	}
	pane := strip(opened.renderSettings())
	for _, want := range []string{"server", "test-host", "remote", "(current)", settingsEnumHint} {
		if !strings.Contains(pane, want) {
			t.Errorf("the server sub-list does not show %q:\n%s", want, pane)
		}
	}

	// The block gains an entry under the closed pane; the next open offers it.
	servers = append(append([]ServerChoice{}, twoServers...), ServerChoice{Name: "laptop", Endpoint: "http://laptop:9"})
	reopened := step(t, step(t, opened, keyEsc()), keyEnter())
	if got := len(reopened.settingsVocabulary(settingsServerRow())); got != 3 {
		t.Fatalf("vocabulary = %d values, want the three the provider now answers with", got)
	}
	if pane := strip(reopened.renderSettings()); !strings.Contains(pane, "laptop") {
		t.Errorf("the reopened sub-list does not offer the entry added since:\n%s", pane)
	}
}

// Choosing a server MOVES the session: the switch seam is driven exactly as `/server` drives it, the
// fold states the move in the transcript, and the row shows the chosen name with the marker that says
// this session changed it. Nothing is written through the settings writer — the recorded choice IS
// this key's persistence (ADR 0036 decision 2), which the seam's own half performs.
func TestSettingsServerRowSwitchesTheSession(t *testing.T) {
	t.Parallel()
	sw, log := &fakeSwitch{}, &settingsWriteLog{}
	m := settingsServerModel(t, staticServers(twoServers), sw, log)

	m = step(t, m, keyEnter()) // the sub-list, on test-host
	m = step(t, m, keyDown())  // remote
	m = step(t, m, keyEnter()) // commit

	if want := []string{"remote"}; !reflect.DeepEqual(sw.calls, want) {
		t.Fatalf("SwitchServer calls = %v, want %v", sw.calls, want)
	}
	if len(log.writes) != 0 || len(log.applies) != 0 {
		t.Errorf("writes = %+v, applies = %+v; the server row goes through neither", log.writes, log.applies)
	}
	if m.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the key list back — the question was answered", m.settings)
	}
	if got, want := m.settingsValueCell(settingsServerRow()), "remote"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the server now on the wire, marked as chosen here", got, want)
	}
	if got := m.settingsNote(settingsServerRow()); got != "" {
		t.Errorf("note = %q, want none: the move happened and the value cell says so", got)
	}
	if m.opts.Endpoint != twoServers[1].Endpoint {
		t.Errorf("endpoint = %q, want the moved-to server %q", m.opts.Endpoint, twoServers[1].Endpoint)
	}
	if got := plainTranscript(m); !strings.Contains(got, "switching server") {
		t.Errorf("the switch is not folded into the transcript:\n%s", got)
	}
}

// A refusal from the seam means the session did not move, and it lands on the ROW that asked rather
// than in a transcript this full-height pane is covering. Nothing is journaled: the row still shows
// the server the session is on, with no marker claiming a change.
func TestSettingsServerRowRefusalLandsOnTheRow(t *testing.T) {
	t.Parallel()
	sw := &fakeSwitch{answer: func(string) (ServerSwitchResult, error) {
		return ServerSwitchResult{}, errors.New("dial tcp: refused")
	}}
	log := &settingsWriteLog{}
	m := settingsServerModel(t, staticServers(twoServers), sw, log)

	m = step(t, m, keyEnter())
	m = step(t, m, keyDown())
	m = step(t, m, keyEnter())

	row := settingsServerRow()
	if got, want := m.settingsNote(row), "✗ dial tcp: refused"; got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
	if got := m.settingsValueCell(row); got != row.Value {
		t.Errorf("value cell = %q, want the unchanged %q — a refused switch changed nothing", got, row.Value)
	}
	if m.opts.Endpoint != testOpts.Endpoint {
		t.Errorf("endpoint = %q, want the session left where it was (%q)", m.opts.Endpoint, testOpts.Endpoint)
	}
	if len(log.writes) != 0 {
		t.Errorf("writes = %+v, want none", log.writes)
	}
}

// Backspace is INERT on the `server` row, before and after this session has switched. The key's value
// is the recording of a switch (ADR 0036 decision 2) and the row is a second entrance to that seam and
// nothing else (ADR 0037 decision 5): a reset would splice the line away while the session went on
// running against the server it named — the file and the wire disagreeing, with nothing journaled. The
// legend says so too, naming no key that would do nothing here.
func TestSettingsServerRowTakesNoReset(t *testing.T) {
	t.Parallel()
	sw, log := &fakeSwitch{}, &settingsWriteLog{}
	m := settingsServerModel(t, staticServers(twoServers), sw, log)

	if m.settingsResettable(settingsServerRow()) {
		t.Error("the server row offers a reset: ⌫ would erase the recorded choice the session is running on")
	}
	armed := step(t, m, keyBackspace())
	if armed.settings.kind != settingsKeyList {
		t.Fatalf("pane state = %d, want %d — backspace armed a reset on the server row",
			armed.settings.kind, settingsKeyList)
	}
	if pane := strip(armed.renderSettings()); !strings.Contains(pane, settingsNoResetHint) || strings.Contains(pane, "⌫ reset") {
		t.Errorf("the legend still advertises a reset this row does not take:\n%s", pane)
	}

	// And it stays inert once a switch HAS journaled the key — the journal is what arms ⌫ on every
	// other row (settingsResettable), so this is the case the kind has to answer.
	m = step(t, step(t, step(t, m, keyEnter()), keyDown()), keyEnter()) // switch to remote
	if _, edited := m.settingEditOf("server"); !edited {
		t.Fatalf("the switch journaled nothing; this case needs a journaled edit to be about anything")
	}
	m = step(t, step(t, m, keyBackspace()), keyEnter()) // ⌫ then the ⏎ that would confirm a reset

	if len(log.resets) != 0 {
		t.Errorf("resets = %+v, want none: the server row's line is the switch seam's to write", log.resets)
	}
	if len(log.writes) != 0 {
		t.Errorf("writes = %+v, want none", log.writes)
	}
	if got, want := m.settingsValueCell(settingsServerRow()), "remote"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the row still names the server the session is on", got, want)
	}
}

// Choosing the server the session is already on changes nothing, which is exactly why the row has to
// SAY so: the delegate answers in the transcript ([Model.switchToServer]) and this pane is drawn over
// it, so a ⏎ nobody could see the effect of would read as a keypress that did nothing. Nothing is
// switched and nothing is journaled — no marker claims a change that did not happen.
func TestSettingsServerRowSaysWhenItIsAlreadyOnTheChosenServer(t *testing.T) {
	t.Parallel()
	sw, log := &fakeSwitch{}, &settingsWriteLog{}
	m := settingsServerModel(t, staticServers(twoServers), sw, log)

	m = step(t, step(t, m, keyEnter()), keyEnter()) // the sub-list opens on test-host; ⏎ confirms it

	row := settingsServerRow()
	if len(sw.calls) != 0 {
		t.Errorf("SwitchServer calls = %v, want none: the session is already there", sw.calls)
	}
	if len(m.settingEdits) != 0 {
		t.Errorf("edits = %+v, want none: nothing changed, so no marker may claim it did", m.settingEdits)
	}
	if got, want := m.settingsNote(row), "· "+settingsAlreadyOnNote+"test-host"; got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
	if got := m.settingsValueCell(row); got != row.Value {
		t.Errorf("value cell = %q, want the unchanged %q", got, row.Value)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, settingsAlreadyOnNote+"test-host") {
		t.Errorf("the confirmation is nowhere the human can read it with the pane open:\n%s", pane)
	}
	if got := plainTranscript(m); !strings.Contains(got, settingsAlreadyOnNote+"test-host") {
		t.Errorf("the transcript lost the answer /server gives:\n%s", got)
	}

	// It is the last act's outcome, not the row's condition: the next landed switch replaces it.
	m = step(t, step(t, step(t, m, keyEnter()), keyDown()), keyEnter())
	if got := m.settingsNote(row); got != "" {
		t.Errorf("note = %q, want none — the confirmation outlived the switch that answered it", got)
	}
}

// The pane asks the picker's question — which ENTRY is this session on — and answers it by name, so
// two entries sharing one endpoint are two rows here as well: "(current)" stays on the bound one, and
// choosing its sibling is a move the seam is asked to make and the row journals (ADR 0036 decision 1).
func TestSettingsServerRowTellsSiblingEntriesApartByName(t *testing.T) {
	t.Parallel()
	sw, log := siblingSwitch(), &settingsWriteLog{}
	m := settingsServerModel(t, staticServers(siblingServers), sw, log)

	row := settingsServerRow()
	if got := m.settingsCurrentValue(row); got != "test-host" {
		t.Errorf("current value = %q, want the bound entry rather than its same-endpoint sibling", got)
	}

	m = step(t, step(t, step(t, m, keyEnter()), keyDown()), keyEnter()) // the sub-list, down onto twin, ⏎

	if want := []string{"twin"}; !reflect.DeepEqual(sw.calls, want) {
		t.Fatalf("SwitchServer calls = %v, want %v — a different entry is a move, whatever URL it names", sw.calls, want)
	}
	if want := []settingEdit{{path: row.Path, value: "twin"}}; !reflect.DeepEqual(m.settingEdits, want) {
		t.Errorf("edits = %+v, want %+v — the move landed, so the row says this session chose it", m.settingEdits, want)
	}
	if got := m.settingsNote(row); strings.Contains(got, settingsAlreadyOnNote) {
		t.Errorf("note = %q, want no already-on answer for a switch that happened", got)
	}
}

// An edit APPLIES as well as persists (ADR 0037 decision 1), and every key that is not the renderer's
// own goes out through the binary's dispatcher: the pane hands it the same path and the same value it
// handed the writer, and knows nothing about the seam behind it. `mode` is the one key the pane also
// MIRRORS, because the footer renders the mode from opts.Mode — so the row shows the new value with no
// caveat, because there is nothing left to wait for.
func TestSettingsPaneModeEditAppliesLiveAndMarksNothing(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	m, _ := settingsModeModel(t, log, domain.ModeAskBefore)
	m = openSettingsPane(t, m)

	m = step(t, m, keyEnter()) // the sub-list, highlighted on ask-before
	m = step(t, m, keyDown())  // allow-edits
	m = step(t, m, keyEnter()) // commit

	if want := []settingEdit{{path: "mode", value: "allow-edits"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if want := []settingEdit{{path: "mode", value: "allow-edits"}}; !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want %+v — the persisted value goes straight to the dispatcher", log.applies, want)
	}
	if m.opts.Mode != domain.ModeAllowEdits {
		t.Errorf("opts.Mode = %q, want allow-edits (the footer renders the mode from it)", m.opts.Mode)
	}
	row := settingsModeRowOf(t, m)
	if got := m.settingsNote(row); got != "" {
		t.Errorf("marker = %q, want none: a live-applied edit has nothing to wait for", got)
	}
	if got, want := m.settingsValueCell(row), "allow-edits"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the value the session is now running", got, want)
	}
}

// settingsModeRow is the `mode` row as the registry describes it — the enum whose top rung stops
// asking, which is what makes its escalation the one edit that answers with a sentence.
func settingsModeRow() SettingRow {
	return SettingRow{
		Path: settingKeyMode, Section: "Autonomy", Kind: SettingEnum, Value: "ask-before",
		Default: "ask-before", EnumValues: []string{"plan", "ask-before", "allow-edits", "auto"},
		Editable: true, Desc: "Autonomy mode: how tool calls are gated.",
	}
}

// settingsLiveRows is the binary's live overlay, faked: the `mode` row answers from the ENGINE once
// something has moved it, exactly as the real settings host's Rows() does (overlayLiveSettings,
// cmd/apogee/settingsrows.go). Until something has, the row's own value stands — which is what the
// real overlay reports too, the engine having been constructed on the value the file resolved.
//
// Every test that asserts what the mode row SAYS has to model this, because a row built once and
// held reports the boot rung forever — which is the defect the overlay closes.
func settingsLiveRows(rows []SettingRow, eng *fakeEngine) []SettingRow {
	live := eng.liveMode()
	overlaid := append([]SettingRow(nil), rows...)
	for i := range overlaid {
		if overlaid[i].Path == settingKeyMode && live != "" {
			overlaid[i].Value = string(live)
		}
	}
	return overlaid
}

// settingsModeModel is the pane over that one row wired the way the BINARY wires it: the rows are
// overlaid from the engine, and a landed apply moves that engine exactly as the binary's dispatcher
// does (cmd/apogee/wire_settings.go) — which is what makes the next paint's rows say something new.
// boot is the rung the file resolved, on the row and in the Options the footer renders from.
//
// It hands back the model with the pane CLOSED, because Shift+Tab is one of the keys an open pane
// swallows: a test that moves the rung from outside the pane has to move it before opening.
func settingsModeModel(t *testing.T, log *settingsWriteLog, boot domain.Mode) (Model, *fakeEngine) {
	t.Helper()
	eng := &fakeEngine{}
	row := settingsModeRow()
	row.Value = string(boot)
	rows := []SettingRow{row}
	opts := testOpts
	opts.Mode = boot
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return settingsLiveRows(rows, eng) },
		write: log.write, reset: log.reset,
		apply: func(path, value string) (string, error) {
			note, err := log.apply(path, value)
			if err == nil && path == settingKeyMode {
				eng.SetMode(domain.Mode(value))
			}
			return note, err
		},
	}
	return newTestModelEng(t, eng, opts), eng
}

// settingsModeRowOf is the mode row as the host answers it NOW — the read every assertion below
// makes, because the pane re-derives its rows on every paint and the overlay is what is being
// asserted. Reading a row the test built earlier would assert the fake instead.
func settingsModeRowOf(t *testing.T, m Model) SettingRow {
	t.Helper()
	rows := m.opts.Settings.Rows()
	if len(rows) != 1 || rows[0].Path != settingKeyMode {
		t.Fatalf("host rows = %+v, want the one mode row", rows)
	}
	return rows[0]
}

// Shift+Tab moves the SESSION and writes nothing: no file, no journal entry. The row still has to
// report it, because the pane's promise is "what this session is running" and the boot resolution
// stopped being that the moment the chord was pressed (F-14). No marker either — the marker says
// this session wrote the key through this surface, and nothing was written.
func TestSettingsModeRowReadsTheLiveRungAfterShiftTab(t *testing.T) {
	t.Parallel()
	m, eng := settingsModeModel(t, &settingsWriteLog{}, domain.ModeAskBefore)

	m = openSettingsPane(t, step(t, m, keyShiftTab()))

	if got := eng.liveMode(); got != domain.ModeAllowEdits {
		t.Fatalf("engine mode = %q, want allow-edits — Shift+Tab drives the engine", got)
	}
	if len(m.settingEdits) != 0 {
		t.Fatalf("journal = %+v, want empty: Shift+Tab writes nothing", m.settingEdits)
	}
	row := settingsModeRowOf(t, m)
	if got, want := m.settingsValueCell(row), "allow-edits"; got != want {
		t.Errorf("value cell = %q, want %q — the rung the session is running, unmarked", got, want)
	}
	if got, want := m.settingsCurrentValue(row), "allow-edits"; got != want {
		t.Errorf("current value = %q, want %q — the sub-list marks the rung it is ON", got, want)
	}
}

// The journal and the chord both move the same key, so the LAST mover wins the cell and the journal
// decides only the marker: a session that wrote `mode` here once and then cycled the chord reads the
// chord's rung, still marked as a key this session wrote.
func TestSettingsModeRowFollowsAShiftTabAfterAnInPaneWrite(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	m, eng := settingsModeModel(t, log, domain.ModeAskBefore)

	m = openSettingsPane(t, m)
	m = step(t, m, keyEnter()) // the sub-list, on ask-before
	m = step(t, m, keyDown())  // allow-edits
	m = step(t, m, keyEnter()) // commit: written, applied, engine moved
	m = step(t, m, keyEsc())   // the pane closes; the chord is not swallowed
	m = openSettingsPane(t, step(t, m, keyShiftTab()))

	if got := eng.liveMode(); got != domain.ModeAuto {
		t.Fatalf("engine mode = %q, want auto — the chord moved on from the written rung", got)
	}
	if len(m.settingEdits) != 1 {
		t.Fatalf("journal = %+v, want the one in-pane write", m.settingEdits)
	}
	row := settingsModeRowOf(t, m)
	if got, want := m.settingsValueCell(row), "auto"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the live rung, marked as a key this session wrote", got, want)
	}
}

// And ⏎ on the row marked "(current)" is the no-op it looks like: the sub-list opens on the LIVE
// rung, so confirming it re-applies what the session is already running rather than the rung the
// boot resolution left in the journal (F-31 — the stale re-apply).
func TestSettingsModeSubListAppliesTheLiveRung(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	m, _ := settingsModeModel(t, log, domain.ModeAskBefore)

	m = openSettingsPane(t, step(t, m, keyShiftTab())) // the engine is on allow-edits; the file says ask-before
	m = step(t, m, keyEnter())                         // the sub-list opens on the live rung
	step(t, m, keyEnter())                             // confirm the row marked "(current)"

	want := []settingEdit{{path: settingKeyMode, value: "allow-edits"}}
	if !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want %+v — ⏎ on \"(current)\" re-applies the LIVE rung", log.applies, want)
	}
	if !reflect.DeepEqual(log.writes, want) {
		t.Errorf("writes = %+v, want %+v — and persists the rung it confirmed", log.writes, want)
	}
}

// And no reading of `mode` in this pane comes off the journal — not even the one nothing reaches for
// it. settingsPersistedValue is the base an edit starts from for every other key; for `mode` it hands
// back the engine's rung, because a session that wrote the key here and then cycled Shift+Tab holds a
// journal entry naming a rung it has already left (ADR 0037 — the engine is the only authority on the
// rung a session is running). Defence in depth: settingsCurrentValue answers `mode` before this is
// reached today, and this is what a caller that ever did reach it would get.
func TestSettingsPersistedValueAnswersModeFromTheEngine(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	m, eng := settingsModeModel(t, log, domain.ModeAskBefore)

	m = openSettingsPane(t, m)
	m = step(t, m, keyEnter()) // the sub-list, on ask-before
	m = step(t, m, keyDown())  // allow-edits
	m = step(t, m, keyEnter()) // commit: the journal records allow-edits
	m = step(t, m, keyEsc())   // the pane closes; the chord is not swallowed
	m = openSettingsPane(t, step(t, m, keyShiftTab()))

	if got := eng.liveMode(); got != domain.ModeAuto {
		t.Fatalf("engine mode = %q, want auto — the chord moved on from the written rung", got)
	}
	edit, journaled := m.settingEditOf(settingKeyMode)
	if !journaled || edit.value != "allow-edits" {
		t.Fatalf("journal entry = %+v (present %v), want the allow-edits write the pane made", edit, journaled)
	}
	row := settingsModeRowOf(t, m)

	if got, want := m.settingsPersistedValue(row), "auto"; got != want {
		t.Errorf("persisted value = %q, want %q — the live rung, never the journal's", got, want)
	}
}

// settingsModeEditModel opens the pane over that one row, on the host situation, the live fence state
// and the terminal WIDTH the test chose — the two facts the blast-radius sentence is composed from,
// and the room the pane has to say it in. At 160 the sentence is a whole clause in a right-hand
// column and nothing has to give; 80 is the narrow reading, where the column has to choose what it
// keeps, and the width the tests below pin that choice at.
//
// The rows are overlaid from the ENGINE and a landed apply moves it, the way the binary wires the
// dispatcher (settingsModeModel says the same thing at greater length): a test that takes the auto
// rung and then re-opens the sub-list reads it holding the rung it just took, which is the situation
// where the sentence and the "(current)" marker land in one cell.
//
// extra rows follow the mode row in the list, for a test that needs the key list to overflow.
func settingsModeEditModel(
	t *testing.T, log *settingsWriteLog, info ConfinementInfo, confine bool, width int, extra ...SettingRow,
) Model {
	t.Helper()
	eng := &fakeEngine{confine: confine}
	rows := append([]SettingRow{settingsModeRow()}, extra...)
	opts := testOpts
	opts.Confinement = info
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return settingsLiveRows(rows, eng) },
		write: log.write, reset: log.reset,
		apply: func(path, value string) (string, error) {
			note, err := log.apply(path, value)
			if err == nil && path == settingKeyMode {
				eng.SetMode(domain.Mode(value))
			}
			return note, err
		},
	}
	m := newTestModelEng(t, eng, opts)
	return openSettingsPane(t, step(t, m, tea.WindowSizeMsg{Width: width, Height: 40}))
}

// settingsEnumRowLine is the value sub-list's line for ONE rung, found by its value column — the
// marker is the first field of the row's interior and the value the second, whichever row the cursor
// happens to be sitting on.
func settingsEnumRowLine(t *testing.T, rendered, rung string) string {
	t.Helper()
	for _, line := range popupLines(rendered) {
		interior := popupInterior(line)
		if fields := strings.Fields(interior); len(fields) >= 2 && fields[1] == rung {
			return interior
		}
	}
	t.Fatalf("no sub-list row for %q:\n%s", rung, strip(rendered))
	return ""
}

// An escalation to `auto` is the one ⏎ that moves the session to the rung where every model-chosen
// call runs without a human gate, and the dispatcher answers `mode` with no note at all — so the row
// states the blast radius itself, in /confine's own words, and the pane paints it. Both fence states,
// because "unfenced, with your full privileges" and "fenced to the workspace" are different claims.
func TestSettingsPaneModeEscalationToAutoStatesTheBlastRadius(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		info    ConfinementInfo
		confine bool
	}{
		{name: "fenced", info: capableHost, confine: true},
		{name: "unfenced", info: capableHost, confine: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			log := &settingsWriteLog{}
			m := settingsModeEditModel(t, log, c.info, c.confine, 160)

			m = step(t, m, keyEnter()) // the sub-list, highlighted on ask-before
			m = step(t, m, keyDown())  // allow-edits
			m = step(t, m, keyDown())  // auto
			m = step(t, m, keyEnter()) // commit

			sentence := autoBlastRadiusLine(c.info, c.confine)
			if got, want := m.settingsNote(settingsModeRow()), "· "+sentence; got != want {
				t.Errorf("note = %q, want %q — the rung that stops asking says so", got, want)
			}
			if got := strip(m.renderSettings()); !strings.Contains(got, sentence) {
				t.Errorf("the pane does not paint the blast radius:\n%s", got)
			}
		})
	}
}

// The same sentence is on the screen BEFORE the ⏎ that takes the rung: the `auto` value carries it in
// the sub-list's own column, and no other rung does — the three below it all still ask.
func TestSettingsEnumAutoRowCarriesTheBlastRadiusCell(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	m := settingsModeEditModel(t, log, capableHost, true, 160)

	m = step(t, m, keyEnter()) // the value sub-list

	rendered := m.renderSettings()
	sentence := autoBlastRadiusLine(capableHost, true)
	if got := settingsEnumRowLine(t, rendered, "auto"); !strings.Contains(got, sentence) {
		t.Errorf("the auto row does not carry the blast radius: %q", got)
	}
	for _, rung := range []string{"plan", "ask-before", "allow-edits"} {
		if got := settingsEnumRowLine(t, rendered, rung); strings.Contains(got, sentence) {
			t.Errorf("the %s row carries auto's blast radius: %q", rung, got)
		}
	}
}

// The marker and the blast-radius sentence share ONE cell on the rung the session is holding, and at
// 80 columns they do not both fit it. The marker is the half that survives — it answers the question
// the sub-list is asking, "which of these is the one running?" — so there it LEADS and the sentence
// takes the ellipsis, while at 160 the reading order stands as it always was. The note the ⏎ leaves
// on the key row makes the same trade in its own column: the sentence's first clause, which
// finishes, rather than the whole of it cut off mid-word.
func TestSettingsEnumCurrentMarkerSurvivesANarrowColumn(t *testing.T) {
	t.Parallel()
	sentence := autoBlastRadiusLine(capableHost, true)
	cases := []struct {
		name   string
		width  int
		cell   string // what the auto row's right-hand cell opens with once that rung is held
		elided bool   // whether the pane had to cut the tail off that cell
		note   string
	}{
		{name: "wide", width: 160, cell: sentence + " " + settingsEnumCurrentMarker, note: "· " + sentence},
		{
			name: "narrow", width: 80, elided: true,
			cell: settingsEnumCurrentMarker + " auto runs",
			note: "· " + autoBlastRadiusClause(capableHost, true),
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			log := &settingsWriteLog{}
			m := settingsModeEditModel(t, log, capableHost, true, c.width)

			m = step(t, m, keyEnter()) // the value sub-list, highlighted on the boot rung
			m = step(t, m, keyDown())  // allow-edits
			m = step(t, m, keyDown())  // auto
			m = step(t, m, keyEnter()) // commit: the session runs auto, and the key row carries the note

			if got := m.settingsNote(settingsModeRow()); got != c.note {
				t.Errorf("note = %q, want %q — a column takes a clause that finishes, never an ellipsis", got, c.note)
			}
			if got := strip(m.renderSettings()); !strings.Contains(got, c.note) {
				t.Errorf("the key list does not paint that note whole:\n%s", got)
			}

			m = step(t, m, keyEnter()) // re-opened, the sub-list holds the rung just taken
			line := settingsEnumRowLine(t, m.renderSettings(), "auto")
			_, cell, ok := strings.Cut(line, "auto")
			if !ok {
				t.Fatalf("no value column in the auto row: %q", line)
			}
			cell = strings.TrimSpace(cell)
			if !strings.HasPrefix(cell, c.cell) {
				t.Errorf("auto cell = %q, want it to open %q", cell, c.cell)
			}
			if !strings.Contains(cell, settingsEnumCurrentMarker) {
				t.Errorf("auto cell = %q — the marker was cut to a fragment; it is the half that must survive", cell)
			}
			if got := strings.HasSuffix(cell, "…"); got != c.elided {
				t.Errorf("auto cell elided = %v, want %v: %q", got, c.elided, cell)
			}
		})
	}
}

// While the key list OVERFLOWS with the bar on, the painter composes the rows two columns short of
// the pane's inner width — the bar and the blank column before it (popupScrollbarGutter) — and the
// note is sized against that narrower block, not the full width: measured at the full width, a
// sentence landing within those two columns of the note column's edge is chosen whole and painted
// with its tail elided. The sweep crosses the widths where the two measures disagree (on a one-row
// list the sentence fills the note column exactly at 109 columns —
// TestSettingsAutoNoteIsMeasuredAgainstTheMarkedValueColumn below), so one of them is the width the
// full-width measure got wrong whatever the fixture's columns come to.
func TestSettingsPaneOverflowingListSizesTheNoteBesideTheBar(t *testing.T) {
	t.Parallel()
	// Taller than the 40-row window, so the list scrolls; each key is wider than the section heading,
	// so the key column is a key's width.
	filler := make([]SettingRow, 60)
	for i := range filler {
		filler[i] = SettingRow{
			Path: fmt.Sprintf("filler-key-%02d", i), Section: "Autonomy", Kind: SettingString,
			Value: "v", Default: "v", Editable: true,
		}
	}
	for width := 105; width <= 135; width++ {
		log := &settingsWriteLog{}
		m := settingsModeEditModel(t, log, capableHost, true, width, filler...)

		m = step(t, m, keyEnter()) // the sub-list, highlighted on ask-before
		m = step(t, m, keyDown())  // allow-edits
		m = step(t, m, keyDown())  // auto
		m = step(t, m, keyEnter()) // commit: the key row carries the note

		rendered := m.renderSettings()
		assertPopupBarGap(t, rendered)
		note := m.settingsNote(settingsModeRow())
		if !strings.Contains(strip(rendered), note) {
			t.Errorf("width %d: the key list does not paint the note %q whole:\n%s", width, note, strip(rendered))
		}
		for _, line := range popupLines(rendered) {
			if interior := popupInterior(line); strings.Contains(interior, "· auto") && strings.Contains(interior, "…") {
				t.Errorf("width %d: the note was elided beside the bar: %q", width, interior)
			}
		}
	}
}

// The note is measured against the value column the apply is about to LEAVE, not the one on screen.
// The ⏎ that takes the auto rung appends ` *` to the row's value cell (settingsEditMarker), and it is
// journaled only AFTER the note is composed (settingsApplied's deliberate order), so a measure taken
// off the rows as they stand reads the value column two cells narrow. At a width where the sentence
// lands within those two cells of the note column's edge, that buys it a column it does not have and
// the painter elides the tail — which is the one thing the sentence-or-clause choice exists to avoid.
//
// 108 columns is such a width, and the mode row is the widest cell in its column because it is the
// only one: the sentence measures 87 cells, the column leaves the note 86 once the marker is on the
// row and 88 before it. 80 and 160 never showed it, which is why the cases above stayed green.
func TestSettingsAutoNoteIsMeasuredAgainstTheMarkedValueColumn(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	m := settingsModeEditModel(t, log, capableHost, true, 108)

	m = step(t, m, keyEnter()) // the sub-list, highlighted on ask-before
	m = step(t, m, keyDown())  // allow-edits
	m = step(t, m, keyDown())  // auto
	m = step(t, m, keyEnter()) // commit: the row takes the marker and the note is chosen

	row := settingsModeRowOf(t, m)
	if got, want := m.settingsValueCell(row), "auto"+settingsEditMarker; got != want {
		t.Fatalf("value cell = %q, want %q — the marked cell is what the note has to be measured against", got, want)
	}
	want := "· " + autoBlastRadiusClause(capableHost, true)
	if got := m.settingsNote(row); got != want {
		t.Errorf("note = %q, want %q — the marker's two cells are the column's, not the note's", got, want)
	}
	rendered := strip(m.renderSettings())
	if !strings.Contains(rendered, want) {
		t.Errorf("the key list does not paint that note whole:\n%s", rendered)
	}
	if sentence := autoBlastRadiusLine(capableHost, true); strings.Contains(rendered, sentence) {
		t.Errorf("the pane took the whole sentence into a column measured before the marker:\n%s", rendered)
	}
}

// A value as long as a config file makes it — the `ui.side-panel.sections:` default grew past the
// room a 140-column pane left — must not widen the value column past the cells after it: the pointer
// names where a row is edited, and `⏎ op…` names nothing. The value column gives way instead, its
// long cells losing their tails to the ellipsis, and an edited row keeps the ` *` that says this
// session wrote it.
func TestSettingsLongValueGivesWayToThePointers(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("section: auto, ", 8) + "tail-end"
	rows := []SettingRow{
		{Path: "servers", Section: "Upstream", Kind: SettingStructured, Value: "3 servers",
			EditPointer: "⏎ opens $EDITOR", ExternalEdit: true, Desc: "The named server list."},
		{Path: "unconfined-hosts", Section: "Confinement", Kind: SettingStructured, Value: "2 hosts",
			EditPointer: "use /confine", Desc: "Machines acknowledged as disposable."},
		{Path: "ui.side-panel.sections", Section: "Interface", Kind: SettingString, Value: long,
			Editable: true, Desc: "The side panel's sections."},
		{Path: "present.command", Section: "Interface", Kind: SettingString, Value: "glow",
			Editable: true, Desc: "The present command."},
	}
	opts := Options{Workspace: "/ws/a", Settings: fakeSettingsHost{rows: func() []SettingRow { return rows }}}
	m := modelWithOverlayRoomAt(t, 100, 40, opts)
	m.settings = settingsPane{open: true}
	m.layout()
	m = m.recordSettingEdit(settingEdit{path: "present.command", value: long})

	rendered := strip(m.renderSettings())
	for _, pointer := range []string{"· ⏎ opens $EDITOR", "· use /confine"} {
		if !strings.Contains(rendered, pointer) {
			t.Errorf("the key list does not paint %q whole:\n%s", pointer, rendered)
		}
	}
	if strings.Contains(rendered, "tail-end") {
		t.Errorf("a value wider than the row leaves it was painted whole:\n%s", rendered)
	}
	if !strings.Contains(rendered, "…"+settingsEditMarker) {
		t.Errorf("the clipped edited value lost its %q marker:\n%s", settingsEditMarker, rendered)
	}
}

// settingsLiveBoolRow is one editable bool row that applies through the dispatcher — `bypass:` as the
// registry describes it, minus the restart gate no key keeps once its edit takes effect.
func settingsLiveBoolRow() SettingRow {
	return SettingRow{
		Path: "bypass", Section: "Mechanisms", Kind: SettingBool, Value: "false", Default: "false",
		Editable: true, Desc: "Run with Mechanisms off.",
	}
}

// A toggle persists and then applies, in that order and on the one keypress: the write seam is asked
// first, and only what the file accepted is handed to the dispatcher (ADR 0037 decision 1). A refused
// write reaches the apply seam not at all — the session must never run what the file does not say.
func TestSettingsPaneToggleAppliesWhatItPersisted(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsLiveBoolRow()}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	want := []settingEdit{{path: "bypass", value: "true"}}
	if !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want %+v — what persisted is what applies", log.applies, want)
	}
	if got, want := m.settingsValueCell(rows[0]), "true"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the value the session is now running", got, want)
	}
	if got := m.settingsNote(rows[0]); got != "" {
		t.Errorf("marker = %q, want none: an applied edit has nothing to caveat", got)
	}

	// A refused write is not applied: the file is unchanged, so the session must be too.
	log.err = errors.New("config.yaml is read-only")
	step(t, m, keyEnter())
	if len(log.applies) != 1 {
		t.Errorf("applies = %+v, want only the first: a refused write has nothing to apply", log.applies)
	}
}

// A key that cannot land NOW lands at a boundary this session will cross, and the row says which
// (ADR 0037 decision 3). The note comes from the apply seam — the renderer holds no idea of what any
// key's boundary is — and it is the only deferral wording the surface has.
func TestSettingsPaneShowsTheApplyBoundaryNote(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{{
		Path: "context-files.enable", Section: "Prompt", Kind: SettingBool, Value: "false", Default: "true",
		Editable: true, Desc: "Fold the workspace context files into the system prompt.",
	}}
	log := &settingsWriteLog{applyNote: "applies at next clear"}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	if got, want := m.settingsNote(rows[0]), "· applies at next clear"; got != want {
		t.Errorf("marker = %q, want %q", got, want)
	}
	if got, want := m.settingsValueCell(rows[0]), "true"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the value the file and the seam now agree on", got, want)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "applies at next clear") {
		t.Errorf("the pane does not carry the boundary note:\n%s", pane)
	}
}

// An apply that fails AFTER a successful write does not unwind it (ADR 0037 decision 1): the file
// expresses what the human asked for, so the edit stands and the row reports the half that did not
// happen. The wording is its own — "saved — live apply failed" is a different sentence from a refused
// write, and has to read like one.
func TestSettingsPaneApplyFailureKeepsTheWriteAndSaysSo(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsLiveBoolRow()}
	log := &settingsWriteLog{applyErr: errors.New("no server is bound yet")}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	if want := []settingEdit{{path: "bypass", value: "true"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v — a failed apply must not unwind the write", log.writes, want)
	}
	if got, want := m.settingsValueCell(rows[0]), "true"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q: the file says it whatever the session runs", got, want)
	}
	want := "✗ saved — live apply failed: no server is bound yet"
	if got := m.settingsNote(rows[0]); got != want {
		t.Errorf("marker = %q, want %q", got, want)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "saved — live apply failed") {
		t.Errorf("the pane does not report the failed apply:\n%s", pane)
	}

	// Re-committing retries the apply against the same persisted value, and a retry that lands
	// clears the failure — the row describes the last attempt, not a condition of the key.
	log.applyErr = nil
	m = step(t, m, keyEnter())
	if got := m.settingsNote(rows[0]); got != "" {
		t.Errorf("marker = %q, want none after a retry that landed", got)
	}
}

// The keys whose whole effect is this screen are applied by the renderer itself and never leave it:
// there is no engine on the other side of a spinner style, and routing one out to the binary and back
// would only be a longer way to reach the Model's own fields.
func TestSettingsPaneRendererOwnedKeysApplyWithoutTheSeam(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		row  SettingRow
		// seed puts the Model in the state the apply has to move it OUT of, for a key whose "on" is
		// not the hand-built testOpts' zero value — without it the check would pass over an apply
		// that did nothing at all.
		seed  func(m Model) Model
		check func(t *testing.T, m Model)
	}{
		{
			name: "auto-title",
			row: SettingRow{
				Path: "auto-title", Section: "Session", Kind: SettingBool, Value: "true", Default: "true",
				Editable: true, Desc: "Name a new session from its first prompt.",
			},
			check: func(t *testing.T, m Model) {
				t.Helper()
				if m.opts.AutoTitle {
					t.Error("opts.AutoTitle is still on; the toggle did not reach the automatic naming call")
				}
			},
		},
		{
			name: "ui.show-scrollbar",
			row: SettingRow{
				Path: "ui.show-scrollbar", Section: "Interface", Kind: SettingBool, Value: "true",
				Default: "true", Editable: true, Desc: "Paint the transcript's scroll bar.",
			},
			check: func(t *testing.T, m Model) {
				t.Helper()
				if m.opts.UI.ShowScrollbar {
					t.Error("opts.UI.ShowScrollbar is still true; the bar was not taken away")
				}
				// The bar's gutter is transcript width: the flip must lay the frame out again, or the
				// body would keep wrapping to a column it no longer pays for.
				if got, want := m.viewport.Width(), 80; got != want {
					t.Errorf("viewport width = %d, want %d — the hidden bar gives its column back", got, want)
				}
			},
		},
		{
			name: "ui.spinner-color",
			row: SettingRow{
				Path: "ui.spinner-color", Section: "Interface", Kind: SettingBool, Value: "true",
				Default: "true", Editable: true, Desc: "Run the spinner's colour loop.",
			},
			check: func(t *testing.T, m Model) {
				t.Helper()
				// The spinner is still running its colour loop if the bare cell does not paint.
				assertSpinnerPaints(t, m, m.opts.UI.Spinner, false)
			},
		},
		{
			name: "ui.skill-suggestions",
			row: SettingRow{
				Path: "ui.skill-suggestions", Section: "Interface", Kind: SettingBool, Value: "true",
				Default: "true", Editable: true, Desc: "Show the skills that fit what you are typing.",
			},
			seed: func(m Model) Model {
				m.opts.UI.SkillSuggestions = true // the knob's own default, which testOpts does not carry
				return m
			},
			check: func(t *testing.T, m Model) {
				t.Helper()
				if m.opts.UI.SkillSuggestions {
					t.Error("opts.UI.SkillSuggestions is still on; the band would go on being painted")
				}
			},
		},
		{
			name: "ui.task-list-open",
			row:  settingsTaskListOpenRow(),
			check: func(t *testing.T, m Model) {
				t.Helper()
				if m.opts.UI.TaskListOpen {
					t.Error("opts.UI.TaskListOpen is still true; the cards would go on opening")
				}
			},
		},
		{
			name: "ui.tools-open",
			row:  settingsToolsOpenRow("true"),
			seed: func(m Model) Model {
				m.setToolsOpen(true) // off the key's folded default, so the apply has a move to make
				return m
			},
			check: func(t *testing.T, m Model) {
				t.Helper()
				// Same polarity as the key, unlike the task list's: false is the fold.
				if m.opts.UI.ToolsOpen || m.transcript.toolsOpen {
					t.Errorf("opts.UI.ToolsOpen = %v, transcript.toolsOpen = %v; want both false — the umbrellas would go on painting open",
						m.opts.UI.ToolsOpen, m.transcript.toolsOpen)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rows := []SettingRow{tt.row}
			log := &settingsWriteLog{}
			m, _ := settingsEditModel(t, rows, log)
			if tt.seed != nil {
				m = tt.seed(m)
			}

			m = step(t, m, keyEnter())

			if want := []settingEdit{{path: tt.row.Path, value: "false"}}; !reflect.DeepEqual(log.writes, want) {
				t.Fatalf("writes = %+v, want %+v", log.writes, want)
			}
			if len(log.applies) != 0 {
				t.Errorf("applies = %+v, want none: the renderer owns this key", log.applies)
			}
			tt.check(t, m)
		})
	}
}

// settingsTaskListOpenRow is the `ui.task-list-open` row as the registry describes it: a bool at its
// `true` default, which the renderer applies to every task-list card itself.
func settingsTaskListOpenRow() SettingRow {
	return SettingRow{
		Path: "ui.task-list-open", Section: "Interface", Kind: SettingBool, Value: "true",
		Default: "true", Editable: true, Desc: "Start with the task-list cards in the transcript open.",
	}
}

// settingsToolsOpenRow is the `ui.tools-open` row as the registry describes it — a bool at its
// `false` default, which the renderer applies to every large Tools umbrella itself — holding value.
func settingsToolsOpenRow(value string) SettingRow {
	return SettingRow{
		Path: "ui.tools-open", Section: "Interface", Kind: SettingBool, Value: value,
		Default: "false", Editable: true, Desc: "Large Tools umbrellas start open.",
	}
}

// settingsToolsFoldOverRow is the `ui.tools-fold-over` row as the registry describes it: an int
// whose default is 5, edited through the value buffer, which the renderer applies to itself. It
// carries no Value, the stall-after row's posture, so the buffer opens empty and a test types the
// whole count rather than appending to the seed.
func settingsToolsFoldOverRow() SettingRow {
	return SettingRow{
		Path: "ui.tools-fold-over", Section: "Interface", Kind: SettingInt, Default: "5",
		Editable: true, Desc: "Type rows a Tools umbrella may show before it folds to its header; 0 never folds.",
	}
}

// TestSettingsToolsKeysApplyLocally is the pane's half of the shared umbrella fold (item 3 of plan
// "2026-09-17 - 01"): both Tools keys are the renderer's own and never reach the seam. `ui.tools-open`
// lands on the Option and the transcript field the paint reads on the same keypress; `ui.tools-fold-over`
// goes through the value buffer an int row opens — a count lands on both halves, and text a count
// cannot be made of, or a negative one, is refused on the row and moves nothing (the stall-after
// row's posture: the binary validates before it writes, but the pane is not the only thing that can
// put a value in that file).
func TestSettingsToolsKeysApplyLocally(t *testing.T) {
	t.Parallel()

	t.Run("ui.tools-open moves the fold on both halves", func(t *testing.T) {
		t.Parallel()
		rows := []SettingRow{settingsToolsOpenRow("false")}
		log := &settingsWriteLog{}
		m, _ := settingsEditModel(t, rows, log)

		m = step(t, m, keyEnter()) // false → true

		if want := []settingEdit{{path: "ui.tools-open", value: "true"}}; !reflect.DeepEqual(log.writes, want) {
			t.Fatalf("writes = %+v, want %+v", log.writes, want)
		}
		if len(log.applies) != 0 {
			t.Errorf("applies = %+v, want none: the renderer owns this key", log.applies)
		}
		if !m.opts.UI.ToolsOpen || !m.transcript.toolsOpen {
			t.Errorf("opts.UI.ToolsOpen = %v, transcript.toolsOpen = %v after `true`; want both true", m.opts.UI.ToolsOpen, m.transcript.toolsOpen)
		}
		if got, want := m.settingsValueCell(rows[0]), "true"+settingsEditMarker; got != want {
			t.Errorf("value cell = %q, want %q", got, want)
		}

		m = step(t, m, keyEnter()) // and back

		if m.opts.UI.ToolsOpen || m.transcript.toolsOpen {
			t.Errorf("opts.UI.ToolsOpen = %v, transcript.toolsOpen = %v after `false`; want both false", m.opts.UI.ToolsOpen, m.transcript.toolsOpen)
		}
	})

	row := settingsToolsFoldOverRow()
	edit := func(t *testing.T, log *settingsWriteLog, text string) Model {
		t.Helper()
		m, _ := settingsEditModel(t, []SettingRow{row}, log)
		// The shipped threshold on both halves, which testOpts' zero value does not carry.
		m.opts.UI.ToolsFoldOver = 5
		m.transcript.setToolsFoldOver(5)
		return step(t, typeSetting(t, step(t, m, keyEnter()), text), keyEnter())
	}

	t.Run("ui.tools-fold-over lands a count on both halves through the value buffer", func(t *testing.T) {
		t.Parallel()
		log := &settingsWriteLog{}
		m := edit(t, log, "8")

		if want := []settingEdit{{path: "ui.tools-fold-over", value: "8"}}; !reflect.DeepEqual(log.writes, want) {
			t.Fatalf("writes = %+v, want %+v", log.writes, want)
		}
		if len(log.applies) != 0 {
			t.Errorf("applies = %+v, want none: the renderer owns this key", log.applies)
		}
		if m.opts.UI.ToolsFoldOver != 8 || m.transcript.toolsFoldOver != 8 {
			t.Errorf("opts.UI.ToolsFoldOver = %d, transcript.toolsFoldOver = %d; want both 8", m.opts.UI.ToolsFoldOver, m.transcript.toolsFoldOver)
		}
		if got := edit(t, &settingsWriteLog{}, "0"); got.opts.UI.ToolsFoldOver != 0 || got.transcript.toolsFoldOver != 0 {
			t.Errorf("opts.UI.ToolsFoldOver = %d, transcript.toolsFoldOver = %d after `0`; want both 0, the key's own \"never\"",
				got.opts.UI.ToolsFoldOver, got.transcript.toolsFoldOver)
		}
	})

	t.Run("ui.tools-fold-over refuses a negative count and text on the row", func(t *testing.T) {
		t.Parallel()
		for _, text := range []string{"-1", "many"} {
			log := &settingsWriteLog{}
			m := edit(t, log, text)
			if len(log.applies) != 0 {
				t.Errorf("%q: applies = %+v, want none: the renderer owns this key", text, log.applies)
			}
			if got := m.settingsNote(row); !strings.Contains(got, "saved — live apply failed") {
				t.Errorf("%q: marker = %q, want the apply's own refusal", text, got)
			}
			if m.opts.UI.ToolsFoldOver != 5 || m.transcript.toolsFoldOver != 5 {
				t.Errorf("%q: opts.UI.ToolsFoldOver = %d, transcript.toolsFoldOver = %d; want both still 5 — a refused apply must not move the threshold",
					text, m.opts.UI.ToolsFoldOver, m.transcript.toolsFoldOver)
			}
		}
	})
}

// TestSettingsTaskListOpenAppliesToEveryCard is the pane's half of the shared fold (item 4 of plan
// "2026-09-14 - 00"): an edit of `ui.task-list-open` lands on EVERY task-list card in the transcript
// on the same keypress — `false` folds them all, `true` opens them all — because the apply runs the
// same sweep a click on a card takes, and the very next frame paints them so through the cached
// paint path. The row shows the toggled value with the pane's own ` *` marker, as any edit does.
func TestSettingsTaskListOpenAppliesToEveryCard(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsTaskListOpenRow()}
	log := &settingsWriteLog{}
	opts := testOpts
	opts.Settings = fakeSettingsHost{rows: func() []SettingRow { return rows }, write: log.write, apply: log.apply}
	m := modelWithTaskListBlock(t, opts)
	addTaskListCard(&m, "2")
	m.refreshViewport()
	cards := taskListEntries(m)
	if len(cards) != 2 || !m.transcript.entries[cards[0]].expanded || !m.transcript.entries[cards[1]].expanded {
		t.Fatalf("setup: want two open cards, got %v", cards)
	}
	m = openSettingsPane(t, m)

	m = step(t, m, keyEnter()) // toggles `ui.task-list-open` to false, persists and applies it

	if want := []settingEdit{{path: "ui.task-list-open", value: "false"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if len(log.applies) != 0 {
		t.Errorf("applies = %+v, want none: the renderer owns this key", log.applies)
	}
	if m.opts.UI.TaskListOpen {
		t.Error("opts.UI.TaskListOpen is still true after the edit")
	}
	for _, at := range cards {
		if m.transcript.entries[at].expanded {
			t.Errorf("the card at entry %d is still open after `false`; the apply sweeps every card", at)
		}
	}
	if got, want := m.settingsValueCell(rows[0]), "false"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q", got, want)
	}
	closed := step(t, m, keyEsc())
	if got, want := taskListHeaders(closed), []string{"✦ Tasks (1/3) " + defaultGlyphs.collapsed, "✦ Tasks (1/3) " + defaultGlyphs.collapsed}; !reflect.DeepEqual(got, want) {
		t.Errorf("the next frame paints headers %q, want both folded %q", got, want)
	}

	m = step(t, m, keyEnter()) // and back to true

	if !m.opts.UI.TaskListOpen {
		t.Error("opts.UI.TaskListOpen is still false after the edit back")
	}
	for _, at := range cards {
		if !m.transcript.entries[at].expanded {
			t.Errorf("the card at entry %d is still folded after `true`; the apply sweeps every card", at)
		}
	}
	if got, want := m.settingsValueCell(rows[0]), "true"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q", got, want)
	}
	closed = step(t, m, keyEsc())
	if got, want := taskListHeaders(closed), []string{"✦ Tasks (1/3) " + glyphExpanded, "✦ Tasks (1/3) " + glyphExpanded}; !reflect.DeepEqual(got, want) {
		t.Errorf("the next frame paints headers %q, want both open %q", got, want)
	}
}

// The cursor shape is the renderer's own too, and it is the one whose effect is not a field the pane
// reads back: it restates the textarea's cursor styles, which is what the terminal draws the caret
// from. A value this build's vocabulary does not know is reported rather than silently ignored.
func TestSettingsPaneCursorShapeAppliesAndRefusesTheUnknown(t *testing.T) {
	t.Parallel()
	row := SettingRow{
		Path: "cursor-shape", Section: "Interface", Kind: SettingEnum, Value: "block", Default: "block",
		EnumValues: []string{"block", "underline", "bar"}, Editable: true,
		Desc: "The shape the prompt's caret is drawn with.",
	}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, []SettingRow{row}, log)

	m = step(t, m, keyEnter()) // the sub-list, on block
	m = step(t, m, keyDown())  // underline
	m = step(t, m, keyEnter()) // commit

	if m.opts.CursorShape != tea.CursorUnderline {
		t.Errorf("opts.CursorShape = %v, want underline", m.opts.CursorShape)
	}
	if got := m.input.Styles().Cursor.Shape; got != tea.CursorUnderline {
		t.Errorf("the input's cursor shape = %v, want underline — steadyCursor was not re-run", got)
	}
	if len(log.applies) != 0 {
		t.Errorf("applies = %+v, want none: the renderer owns this key", log.applies)
	}

	// A name the renderer has no shape for is an apply failure on the row, not a silent no-op: the
	// pane is not the only thing that can put a value in that file.
	unknown := SettingRow{Path: "cursor-shape", Kind: SettingString, Editable: true}
	m, _ = settingsEditModel(t, []SettingRow{unknown}, &settingsWriteLog{})
	m = step(t, typeSetting(t, step(t, m, keyEnter()), "hourglass"), keyEnter())

	if got := m.settingsNote(unknown); !strings.Contains(got, "saved — live apply failed") {
		t.Errorf("marker = %q, want the apply's own refusal", got)
	}
}

// `ui.stall-after` is the renderer's own too, and the one whose value is a LENGTH OF TIME: the row
// carries the text a human types and the Model carries the duration the status line waits out, so
// the parse happens exactly once, here. Its three answers are pinned together — a duration lands,
// `0` is the key's own spelling of "off" rather than a refusal, and text no duration can be made of
// is reported on the row instead of silently ignored (the binary validates before it writes, but
// the pane is not the only thing that can put a value in that file).
func TestSettingsPaneStallAfterAppliesAndRefusesWhatIsNotADuration(t *testing.T) {
	t.Parallel()
	row := SettingRow{
		Path: "ui.stall-after", Section: "Interface", Kind: SettingString, Default: "90s",
		Editable: true, Desc: "Engine silence after which a running turn is marked quiet.",
	}
	edit := func(t *testing.T, log *settingsWriteLog, text string) Model {
		t.Helper()
		m, _ := settingsEditModel(t, []SettingRow{row}, log)
		m.opts.UI.StallAfter = 90 * time.Second // the shipped threshold, so "off" is a visible change
		return step(t, typeSetting(t, step(t, m, keyEnter()), text), keyEnter())
	}

	log := &settingsWriteLog{}
	m := edit(t, log, "2m")

	if want := []settingEdit{{path: "ui.stall-after", value: "2m"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if len(log.applies) != 0 {
		t.Errorf("applies = %+v, want none: the renderer owns this key", log.applies)
	}
	if got, want := m.opts.UI.StallAfter, 2*time.Minute; got != want {
		t.Errorf("opts.UI.StallAfter = %s, want %s — the new threshold did not reach the status line", got, want)
	}

	if got := edit(t, &settingsWriteLog{}, "0").opts.UI.StallAfter; got != 0 {
		t.Errorf("opts.UI.StallAfter = %s, want 0 — `0` did not turn the guard off", got)
	}

	m = edit(t, &settingsWriteLog{}, "soonish")
	if got := m.settingsNote(row); !strings.Contains(got, "saved — live apply failed") {
		t.Errorf("marker = %q, want the apply's own refusal", got)
	}
	if got, want := m.opts.UI.StallAfter, 90*time.Second; got != want {
		t.Errorf("opts.UI.StallAfter = %s, want %s — a refused apply must not move the threshold", got, want)
	}
}

// An edit to an overridden row APPLIES like any other — a pane edit outranks an environment variable
// or a flag for the running session (ADR 0037 decision 4) — and what the row adds is the one thing that
// is not obvious from that: the override wins again at the next start. Without the note, an edit whose
// effect vanished on the next launch would look like an edit that had never landed.
func TestSettingsPaneOverriddenRowSaysTheOverrideOutranksItAtTheNextStart(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{{
		Path: "bypass", Section: "Mechanisms", Kind: SettingBool, Value: "true", Default: "false",
		Source: SettingFromEnv, SourceName: "APOGEE_BYPASS", OutranksGlobal: true, OutranksProject: true,
		Editable: true, Desc: "Run with Mechanisms off.",
	}}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	edits := []settingEdit{{path: "bypass", value: "false"}}
	if !reflect.DeepEqual(log.writes, edits) {
		t.Fatalf("writes = %+v, want %+v", log.writes, edits)
	}
	if !reflect.DeepEqual(log.applies, edits) {
		t.Errorf("applies = %+v, want %+v — the edit outranks the override for THIS session", log.applies, edits)
	}
	if got, want := m.settingsValueCell(rows[0]), "false"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the value the session is running after the edit", got, want)
	}
	want := "· APOGEE_BYPASS outranks at next launch"
	if got := m.settingsNote(rows[0]); got != want {
		t.Errorf("marker = %q, want %q", got, want)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "(env)") || !strings.Contains(pane, want) {
		t.Errorf("the pane does not carry both the override marker and the note:\n%s", pane)
	}
}

// A row the Project config supplies is outranked at the next start just as an override is when the
// pane writes it untargeted: that write lands in the global file, and the project's value sits above
// it (ADR 0096). The note names the project config, since a project row carries no source name of its
// own.
func TestSettingsPaneProjectRowSaysTheProjectConfigOutranksItAtTheNextStart(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{{
		Path: "retries", Section: "Session", Kind: SettingBool, Value: "true", Default: "false",
		Source: SettingFromProject, OutranksGlobal: true, Editable: true, Desc: "Retries.",
	}}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	want := "· project config outranks at next launch"
	if got := m.settingsNote(rows[0]); got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "(project)") || !strings.Contains(pane, want) {
		t.Errorf("the pane does not carry both the project marker and the note:\n%s", pane)
	}
}

// A re-read of the files that lands on a project row says nothing about being outranked: the
// provider marks the row off the files as they stand now, so `(project)` there means the project
// file itself supplied the value the re-read applied — the layered value the next start resolves.
// Both triggers of the re-read are held to it, the watcher and the editor's return trip.
func TestSettingsPaneProjectRowReReadSaysNothingOutranksIt(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{{
		Path: "retries", Section: "Session", Kind: SettingBool, Value: settingFalse, Default: settingFalse,
		Source: SettingFromProject, OutranksGlobal: true, Editable: true, Desc: "Retries.",
	}}
	edit := &externalEditLog{applied: []AppliedSetting{{Path: "retries", Value: settingTrue}}}

	watched := configWatchModel(t, rows, &settingsWriteLog{}, edit)
	watched = step(t, watched, configChangedMsg{alive: true})
	returned, _ := configWatchModel(t, rows, &settingsWriteLog{}, edit).applyReloaded(rows, edit.applied, false)

	for name, m := range map[string]Model{"watcher": watched, "editor return": returned} {
		if _, ok := m.settingEditOf("retries"); !ok {
			t.Fatalf("%s: the re-read journaled nothing for retries", name)
		}
		if got := m.settingsNote(rows[0]); got != "" {
			t.Errorf("%s: note = %q, want none — the re-read applied the project's own value", name, got)
		}
	}
}

// An edit to a row the built-in default or the global file supplies lands in the very file the next
// start reads, so it earns no outranks note — the value cell's ` *` says it all — while the row still
// carries its source mark.
func TestSettingsPaneDefaultAndGlobalRowsAddNoNoteOnEdit(t *testing.T) {
	t.Parallel()
	for _, source := range []SettingSource{SettingFromDefault, SettingFromGlobal} {
		rows := []SettingRow{{
			Path: "bypass", Section: "Mechanisms", Kind: SettingBool, Value: "true", Default: "false",
			Source: source, Editable: true, Desc: "Run with Mechanisms off.",
		}}
		log := &settingsWriteLog{}
		m, _ := settingsEditModel(t, rows, log)

		m = step(t, m, keyEnter())

		if len(log.writes) != 1 {
			t.Fatalf("%s row: writes = %+v, want the one edit", source, log.writes)
		}
		if got := m.settingsNote(rows[0]); got != "" {
			t.Errorf("%s row: note = %q, want none", source, got)
		}
		if pane := strip(m.renderSettings()); !strings.Contains(pane, "("+string(source)+")") {
			t.Errorf("%s row: the pane does not carry the source mark:\n%s", source, pane)
		}
	}
}

// Every reported source is marked by name; a row reported without one is marked with nothing.
func TestSettingsSourceMarkerNamesEverySource(t *testing.T) {
	t.Parallel()
	for source, want := range map[SettingSource]string{
		SettingFromDefault: "(default)",
		SettingFromGlobal:  "(global)",
		SettingFromProject: "(project)",
		SettingFromEnv:     "(env)",
		SettingFromFlag:    "(flag)",
		"":                 "",
	} {
		if got := settingsSourceMarker(source); got != want {
			t.Errorf("settingsSourceMarker(%q) = %q, want %q", source, got, want)
		}
	}
}

// Nothing this pane paints defers to a restart any more (ADR 0037 decision 8). Every edit idiom the
// surface has — a renderer-owned toggle, a buffered string, a masked write, an overridden key, a key
// with a boundary note, and a reset — leaves the same thing behind: the value the session is running
// with a ` *` beside it. The old "(next launch)" markers described a state that cannot happen, so no
// row, note or frame may still produce one.
func TestSettingsPaneNeverDefersToTheNextLaunch(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		settingsBoolRow(),   // renderer-owned: applied without the seam
		settingsStringRow(), // the buffered string
		{Path: "api-key", Section: "Upstream", Kind: SettingString, Value: "••••",
			Editable: true, Masked: true, Desc: "Bearer token."},
		{Path: "bypass", Section: "Mechanisms", Kind: SettingBool, Value: "true", Default: "false",
			Source: SettingFromEnv, SourceName: "APOGEE_BYPASS", OutranksGlobal: true, OutranksProject: true,
			Editable: true, Desc: "Mechanisms off."},
		{Path: "context-files.enable", Section: "System prompt", Kind: SettingBool, Value: "false",
			Default: "true", Editable: true, Desc: "Fold the workspace context files in."},
	}
	log := &settingsWriteLog{applyNote: "applies at next clear"}
	m, _ := settingsEditModel(t, rows, log)

	for i := range rows {
		m.settings.selected = i
		m = step(t, m, keyEnter()) // a bool toggles on the spot; a string opens its buffer
		if m.settings.kind == settingsValueBuffer {
			m = step(t, typeSetting(t, m, "x"), keyEnter())
		}
	}
	m.settings.selected = 0
	m = step(t, step(t, m, keyBackspace()), keyEnter()) // and the reset idiom, over the first edit

	if len(m.settingEdits) != len(rows) {
		t.Fatalf("edits = %+v, want one per row: an idiom above did not land", m.settingEdits)
	}
	if pane := strip(m.renderSettings()); strings.Contains(pane, "(next launch)") {
		t.Errorf("a row still defers to the next launch:\n%s", pane)
	}
	for _, row := range rows {
		if got := m.settingsNote(row); strings.Contains(got, "(next launch)") {
			t.Errorf("row %q note = %q, want no deferral marker", row.Path, got)
		}
		if got := m.settingsValueCell(row); !strings.HasSuffix(got, settingsEditMarker) {
			t.Errorf("row %q value cell = %q, want the session-edit marker on an edited row", row.Path, got)
		}
	}
}

// Only a relaunch clears the marker (ADR 0037 decision 8) — dismissing the pane is not one. The
// journal lives on the Model rather than on the overlay for exactly this: the provider still answers
// with the value THIS RUN resolved (`true`), so a reopened pane that had forgotten the edit would tell
// a session running `false` that it was running `true` — the one lie the marker exists to prevent.
func TestSettingsPaneEditMarkerSurvivesAReopen(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsBoolRow()}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter()) // toggles `auto-title` to false, persists and applies it
	want := "false" + settingsEditMarker
	if got := m.settingsValueCell(rows[0]); got != want {
		t.Fatalf("value cell = %q, want %q before the pane is dismissed", got, want)
	}

	m = openSettingsPane(t, step(t, m, keyEsc()))

	if len(m.settingEdits) != 1 {
		t.Fatalf("edits = %+v, want the one this session made: closing the pane dropped its journal", m.settingEdits)
	}
	if got := m.settingsValueCell(rows[0]); got != want {
		t.Errorf("value cell = %q, want %q — the reopened pane forgot what this session changed", got, want)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, want) {
		t.Errorf("the reopened pane does not show the edited value and its marker:\n%s", pane)
	}
	if !m.settingsResettable(rows[0]) {
		t.Error("the reopened pane will not reset a key it wrote: the journal behind ⌫ died with the overlay")
	}
}

// A refused write changes NOTHING but the row's own line: no edit recorded, no value moved, and the
// reason on the row — where the human can read it, which the transcript behind a full-height pane is
// not. A write that lands afterwards clears it.
func TestSettingsPaneWriteErrorStaysOnTheRowAndChangesNothing(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsBoolRow()}
	log := &settingsWriteLog{err: errors.New("config.yaml is read-only")}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	if len(log.writes) != 0 || len(m.settingEdits) != 0 {
		t.Fatalf("a refused write left writes %+v / edits %+v, want neither", log.writes, m.settingEdits)
	}
	if got := m.settingsValueCell(rows[0]); got != "true" {
		t.Errorf("value cell = %q, want the row untouched", got)
	}
	if got := m.settingsNote(rows[0]); !strings.Contains(got, "config.yaml is read-only") {
		t.Errorf("marker = %q, want the refusal's reason", got)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "config.yaml is read-only") {
		t.Errorf("the pane does not show the refusal:\n%s", pane)
	}
	if !m.settings.open {
		t.Error("a refused write closed the pane")
	}

	log.err = nil
	m = step(t, m, keyEnter())

	if got, want := m.settingsValueCell(rows[0]), "false"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — a landed write replaces the refusal", got, want)
	}
	if got := m.settingsNote(rows[0]); got != "" {
		t.Errorf("marker = %q, want the refusal gone", got)
	}
}

// The nil-seam degrade, on the row: a build (or a Driver, ADR 0031) that composed Options without the
// write seam has an honest sentence to say and nothing to write.
func TestSettingsPaneWithoutAWriterSaysSoOnTheRow(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsBoolRow()}
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows: func() []SettingRow { return rows },
	}
	m := openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))

	m = step(t, m, keyEnter())

	if len(m.settingEdits) != 0 {
		t.Fatalf("edits = %+v, want none: nothing was written", m.settingEdits)
	}
	if got := m.settingsNote(rows[0]); !strings.Contains(got, noSettingsWriterNote) {
		t.Errorf("marker = %q, want %q", got, noSettingsWriterNote)
	}
}

// ⏎ never writes a row the registry does not let this surface write, and opens no step on one either: a
// structured block and the confinement keys /confine keeps single-homed (ADR 0012). The pointer cell
// already says where each one IS edited. Backspace is refused on the same rows for the same reason —
// nothing here may remove their lines.
func TestSettingsPaneEnterNeverWritesARowItMayNotEdit(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		{Path: "servers", Section: "Upstream", Kind: SettingStructured, Value: "3 servers",
			EditPointer: "⏎ opens $EDITOR", ExternalEdit: true, Desc: "The named server list."},
		{Path: "unconfined-hosts", Section: "Confinement", Kind: SettingStructured, Value: "2 hosts",
			EditPointer: "use /confine", Desc: "Machines acknowledged as disposable."},
	}
	log := &settingsWriteLog{}
	m, eng := settingsEditModel(t, rows, log)

	for i := range rows {
		for _, key := range []tea.KeyPressMsg{keyEnter(), keyBackspace()} {
			m.settings.selected = i
			m = step(t, m, key)
			if len(log.writes) != 0 || len(log.resets) != 0 {
				t.Fatalf("%v on %s persisted %+v / %+v", key, rows[i].Path, log.writes, log.resets)
			}
			if m.settings.kind != settingsKeyList {
				t.Fatalf("%v on %s opened a step on a row it may not edit", key, rows[i].Path)
			}
		}
	}
	if got := eng.modesSet(); len(got) != 0 {
		t.Errorf("engine SetMode = %v, want none", got)
	}
}

// The sub-list is a view of the SELECTED row, and the rows are re-derived under it — so a key that
// went away takes its question with it: the pane falls back to its list rather than committing a value
// to whatever now sits at that index.
func TestSettingsEnumSubListFallsBackWhenItsKeyGoesAway(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsBoolRow(), settingsEnumRow()}
	log := &settingsWriteLog{}
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return rows },
		write: log.write,
	}
	m := openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))

	m = step(t, m, keyDown())  // the enum row
	m = step(t, m, keyEnter()) // its value sub-list
	if m.settings.kind != settingsEnumList {
		t.Fatalf("pane = %+v, want the sub-list open", m.settings)
	}

	rows = []SettingRow{settingsBoolRow()} // the provider now answers with the bool row alone
	m = step(t, m, keyEnter())

	if m.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the key list back", m.settings)
	}
	if len(log.writes) != 0 {
		t.Errorf("the orphaned sub-list persisted %+v, want nothing", log.writes)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, settingsHint) {
		t.Errorf("the pane is not showing its key list:\n%s", pane)
	}
}

// ----------------------------------------------------------------------------
// Editing: the string/int buffer, validation and reset-to-default (ADR 0035)
// ----------------------------------------------------------------------------

// settingsStringRow is one editable string row. Its path is a fixture, not a live registry key —
// the pane's string editing is key-agnostic, so the row stands for whichever string keys the
// registry carries (`server:` today).
func settingsStringRow() SettingRow {
	return SettingRow{
		Path: "endpoint", Section: "Upstream", Kind: SettingString, Value: "http://box:1111",
		Editable: true, Desc: "The OpenAI-compatible LLM server URL.",
	}
}

// settingsIntRow is one editable int row — `present.port:`, whose default is its "pick one for me".
func settingsIntRow() SettingRow {
	return SettingRow{
		Path: "present.port", Section: "Present", Kind: SettingInt, Value: "0", Default: "0",
		Editable: true, Desc: "The document server's port; 0 picks a free one.",
	}
}

// ⏎ on a string or an int row opens a FIELD on the row (lineeditor.go), seeded with the value the key
// holds and with the caret at the end of it — so a human correcting a port edits it rather than
// retyping it — and ⏎ commits what the field holds through the write seam. The field's text and its
// caret are painted in the value's own column, and the legend switches to the two keys that end the
// edit.
func TestSettingsPaneBufferEditsAStringAndPersistsIt(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStringRow()}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	if m.settings.kind != settingsValueBuffer {
		t.Fatalf("pane = %+v, want the edit buffer open", m.settings)
	}
	if m.settings.editor.value() != "http://box:1111" {
		t.Errorf("buffer = %q, want it seeded with the value the key holds", m.settings.editor.value())
	}
	pane := strip(m.renderSettings())
	for _, want := range []string{"endpoint", "http://box:1111" + settingsCaret, settingsBufferHint} {
		if !strings.Contains(pane, want) {
			t.Errorf("the buffered row does not show %q:\n%s", want, pane)
		}
	}

	// Backspace deletes inside an edit — at the caret, which is at the end here; it does not arm a
	// reset there.
	for range len("1111") {
		m = step(t, m, keyBackspace())
	}
	m = typeSetting(t, m, "2222")
	if m.settings.kind != settingsValueBuffer {
		t.Fatalf("pane = %+v, want the buffer still open (backspace edits inside it)", m.settings)
	}

	m = step(t, m, keyEnter())

	if want := []settingEdit{{path: "endpoint", value: "http://box:2222"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if m.settings.kind != settingsKeyList || m.settings.editor.value() != "" {
		t.Errorf("pane = %+v after the commit, want the buffer closed and empty", m.settings)
	}
	if got, want := m.settingsValueCell(rows[0]), "http://box:2222"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q", got, want)
	}
	// A re-opened buffer starts from what was WRITTEN, not from the resolution the pane opened over.
	if reopened := step(t, m, keyEnter()); reopened.settings.editor.value() != "http://box:2222" {
		t.Errorf("re-opened buffer = %q, want the value this pane persisted", reopened.settings.editor.value())
	}
}

// A name list is edited as the one LINE it is written on: `context-files.names:` reaches the pane as
// a string row (cmd/apogee's settingKind), so the field opens seeded with the list the row shows, and
// the line the human hands back goes to BOTH seams verbatim — the binary parses it once, into the
// file's spelling and into the engine's list, and this renderer parses nothing. The boundary note the
// apply answers with lands on the row, because a name list moves at the next session boundary.
func TestSettingsPaneEditsANameListAsOneLine(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{{
		Path: "context-files.names", Section: "System prompt", Kind: SettingString,
		Value: "[AGENTS.md]", Default: "[AGENTS.md]", Editable: true,
		Desc: "Workspace-root file names folded into the system prompt.",
	}}
	log := &settingsWriteLog{applyNote: "applies at next clear"}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	if m.settings.editor.value() != "[AGENTS.md]" {
		t.Fatalf("buffer = %q, want it seeded with the list the row shows", m.settings.editor.value())
	}
	for range len("]") {
		m = step(t, m, keyBackspace())
	}
	m = typeSetting(t, m, ", docs/CLAUDE.md]")
	m = step(t, m, keyEnter())

	edit := settingEdit{path: "context-files.names", value: "[AGENTS.md, docs/CLAUDE.md]"}
	if want := []settingEdit{edit}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if want := []settingEdit{edit}; !reflect.DeepEqual(log.applies, want) {
		t.Fatalf("applies = %+v, want the same line the write took: %+v", log.applies, want)
	}
	if got, want := m.settingsValueCell(rows[0]), edit.value+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q", got, want)
	}
	if got, want := m.settingsNote(rows[0]), "· applies at next clear"; got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
}

// The caret keys the value field answers — the widget's own key map, which is the chat box's
// (lineeditor.go). alt+← is the word jump on every terminal; the Kitty-only ctrl+← is not needed to
// state that the jump is there.
func keyLeft() tea.KeyPressMsg     { return tea.KeyPressMsg{Code: tea.KeyLeft} }
func keyRight() tea.KeyPressMsg    { return tea.KeyPressMsg{Code: tea.KeyRight} }
func keyHome() tea.KeyPressMsg     { return tea.KeyPressMsg{Code: tea.KeyHome} }
func keyEnd() tea.KeyPressMsg      { return tea.KeyPressMsg{Code: tea.KeyEnd} }
func keyDelete() tea.KeyPressMsg   { return tea.KeyPressMsg{Code: tea.KeyDelete} }
func keyWordLeft() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeyLeft, Mod: tea.ModAlt} }

// The two keys that insert a newline in the CHAT box (newPromptEditor rebinds them there because
// plain ⏎ submits). In a settings value they must do nothing at all.
func keyAltEnter() tea.KeyPressMsg { return tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModAlt} }
func keyCtrlJ() tea.KeyPressMsg    { return tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl} }

// pressSettings drives a run of keypresses through the open pane in order, the way a human presses
// them — a caret walk and the rune it ends in are one gesture, and reading them as one line is what
// makes the case below legible.
func pressSettings(t *testing.T, m Model, keys ...tea.KeyPressMsg) Model {
	t.Helper()
	for _, k := range keys {
		m = step(t, m, k)
	}
	return m
}

// The value row is edited in a real field, not an append-and-pop buffer: the caret MOVES and every
// edit lands where it stands (plan item 10, spec requirement 7). Each case opens the field on a row
// seeded with its own value, walks the caret and types, then asserts both halves — what the field
// holds, and what the row PAINTS, since the caret glyph is drawn at the caret and is therefore the
// only thing on the screen that says where the next keystroke goes.
func TestSettingsPaneValueFieldEditsAtTheCaret(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		seed  string
		keys  []tea.KeyPressMsg
		value string // what the field holds afterwards
		cell  string // what the row's value column paints
	}{{
		name:  "a rune inserts where ← left the caret",
		seed:  "http://box:1234",
		keys:  []tea.KeyPressMsg{keyLeft(), keyLeft(), keyLeft(), keyLeft(), keyRune('9')},
		value: "http://box:91234",
		cell:  "http://box:9" + settingsCaret + "1234",
	}, {
		name:  "→ walks back over what ← passed",
		seed:  "http://box:1234",
		keys:  []tea.KeyPressMsg{keyLeft(), keyLeft(), keyRight(), keyRune('0')},
		value: "http://box:12304",
		cell:  "http://box:1230" + settingsCaret + "4",
	}, {
		name:  "home seats the caret at the front",
		seed:  "http://box:1234",
		keys:  []tea.KeyPressMsg{keyHome(), keyRune('X')},
		value: "Xhttp://box:1234",
		cell:  "X" + settingsCaret + "http://box:1234",
	}, {
		name:  "end brings it back to the tail",
		seed:  "http://box:1234",
		keys:  []tea.KeyPressMsg{keyHome(), keyEnd(), keyRune('5')},
		value: "http://box:12345",
		cell:  "http://box:12345" + settingsCaret,
	}, {
		name:  "backspace takes the rune BEFORE the caret, not the last one",
		seed:  "http://box:1234",
		keys:  []tea.KeyPressMsg{keyLeft(), keyLeft(), keyBackspace()},
		value: "http://box:134",
		cell:  "http://box:1" + settingsCaret + "34",
	}, {
		name:  "delete takes the rune the caret stands on",
		seed:  "http://box:1234",
		keys:  []tea.KeyPressMsg{keyHome(), keyDelete()},
		value: "ttp://box:1234",
		cell:  settingsCaret + "ttp://box:1234",
	}, {
		name:  "the word jump crosses to the start of the last word",
		seed:  "open -a Safari",
		keys:  []tea.KeyPressMsg{keyWordLeft(), keyRune('X')},
		value: "open -a XSafari",
		cell:  "open -a X" + settingsCaret + "Safari",
	}, {
		// The field is single-line (lineEditor.singleLine), and it has to be: a value carrying a
		// newline would break the row it is painted in — the popup module lays out one line per row.
		name:  "no key can split a single-line value",
		seed:  "http://box:1234",
		keys:  []tea.KeyPressMsg{keyAltEnter(), keyCtrlJ()},
		value: "http://box:1234",
		cell:  "http://box:1234" + settingsCaret,
	}}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			row := settingsStringRow()
			row.Value = tc.seed
			m, _ := settingsEditModel(t, []SettingRow{row}, &settingsWriteLog{})

			m = step(t, m, keyEnter()) // the field opens seeded, caret at the end of the value
			m = pressSettings(t, m, tc.keys...)

			if got := m.settings.editor.value(); got != tc.value {
				t.Errorf("field = %q, want %q", got, tc.value)
			}
			if pane := strip(m.renderSettings()); !strings.Contains(pane, tc.cell) {
				t.Errorf("the row does not paint %q:\n%s", tc.cell, pane)
			}
		})
	}
}

// An edit made in the middle of a value commits and cancels exactly as one typed at its end: ⏎
// persists what the field HOLDS (where the caret stands is not part of a value), esc drops the field
// whole and writes nothing. The field goes with either ending — a pane back in its key list is not
// holding a half-typed value.
func TestSettingsPaneValueFieldCommitsAndCancelsAMidStringEdit(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStringRow()} // http://box:1111
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = pressSettings(t, m, keyEnter(), keyLeft(), keyLeft(), keyLeft(), keyLeft(), keyRune('9'))
	m = step(t, m, keyEnter())

	want := []settingEdit{{path: "endpoint", value: "http://box:91111"}}
	if !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want %+v — a mid-string edit applies like any other", log.applies, want)
	}
	if m.settings.kind != settingsKeyList || m.settings.editor.value() != "" {
		t.Errorf("pane = %+v after the commit, want the field closed and empty", m.settings)
	}

	// And the cancel: a caret walk and a typed rune, then esc — the file keeps what the commit above
	// put in it and the row goes on showing that.
	cancelled := pressSettings(t, m, keyEnter(), keyHome(), keyRune('X'), keyEsc())

	if !reflect.DeepEqual(log.writes, want) {
		t.Errorf("writes = %+v, want %+v — esc persists nothing", log.writes, want)
	}
	if cancelled.settings.kind != settingsKeyList || cancelled.settings.editor.value() != "" {
		t.Errorf("pane = %+v after esc, want the field closed and empty", cancelled.settings)
	}
	if got, cell := cancelled.settingsValueCell(rows[0]), "http://box:91111"+settingsEditMarker; got != cell {
		t.Errorf("value cell = %q, want %q — the abandoned edit left no trace", got, cell)
	}
}

// esc abandons the edit: the buffer closes, nothing is written, and the value the run resolved is back
// in its column. An empty buffer commits nothing either — ⏎ on a cleared field is an abandoned edit far
// more often than a request to persist emptiness, and taking a value away is what the reset below is.
func TestSettingsPaneBufferCancelAndEmptyCommitWriteNothing(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsIntRow()}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	cancelled := step(t, typeSetting(t, step(t, m, keyEnter()), "8080"), keyEsc())

	if cancelled.settings.kind != settingsKeyList || cancelled.settings.editor.value() != "" {
		t.Errorf("pane = %+v after esc, want the buffer closed and empty", cancelled.settings)
	}
	if !cancelled.settings.open {
		t.Error("esc out of the buffer closed the whole pane; it backs out of the EDIT")
	}
	if len(log.writes) != 0 {
		t.Fatalf("an abandoned edit persisted %+v", log.writes)
	}
	if got := cancelled.settingsValueCell(rows[0]); got != "0" {
		t.Errorf("value cell = %q, want the row untouched", got)
	}

	emptied := step(t, m, keyEnter())
	for range len("0") {
		emptied = step(t, emptied, keyBackspace())
	}
	emptied = step(t, emptied, keyEnter())

	if len(log.writes) != 0 {
		t.Fatalf("an empty buffer persisted %+v, want nothing", log.writes)
	}
	if emptied.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the buffer closed", emptied.settings)
	}
}

// A value the binary refuses keeps its buffer OPEN with the reason on the row: what a key may hold is
// the registry's business and the write seam is what asks (ADR 0011's thin renderer), so the pane's
// half of a validation failure is to leave the human's own text in front of them to correct. A value
// that lands afterwards closes the buffer and clears the refusal.
func TestSettingsPaneBufferKeepsARefusedValueForCorrection(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsIntRow()}
	log := &settingsWriteLog{err: errors.New("apogee: invalid present.port \"99999\": want a TCP port in 0-65535")}
	m, _ := settingsEditModel(t, rows, log)

	m = typeSetting(t, step(t, m, keyEnter()), "99999")
	m = step(t, m, keyEnter())

	if m.settings.kind != settingsValueBuffer {
		t.Fatalf("pane = %+v, want the buffer still open on a refused value", m.settings)
	}
	if m.settings.editor.value() != "099999" {
		t.Errorf("buffer = %q, want the typed value kept for correction", m.settings.editor.value())
	}
	if len(m.settingEdits) != 0 {
		t.Errorf("edits = %+v, want none: a refused write changed no file", m.settingEdits)
	}
	if got := m.settingsNote(rows[0]); !strings.Contains(got, "0-65535") {
		t.Errorf("marker = %q, want the refusal's reason", got)
	}
	// On the row itself the reason is truncated to the column, so what is asserted there is its FRONT:
	// a refusal is worded key-first for exactly this reason (internal/config/registry.go).
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "invalid present.port") ||
		!strings.Contains(pane, settingsCaret) {
		t.Errorf("the pane shows neither the refusal nor the still-open buffer:\n%s", pane)
	}

	log.err = nil
	m = step(t, m, keyBackspace()) // "09999"
	m = step(t, m, keyEnter())

	if want := []settingEdit{{path: "present.port", value: "09999"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if m.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the buffer closed once the value landed", m.settings)
	}
	if got := m.settingsNote(rows[0]); strings.Contains(got, "0-65535") {
		t.Errorf("marker = %q, want the refusal gone", got)
	}
}

// An abandoned edit takes its refusal with it: the ✗ described THAT buffer, and a row nobody is editing
// must not go on reporting a failure the human walked away from.
func TestSettingsPaneBufferCancelClearsTheRefusal(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsIntRow()}
	log := &settingsWriteLog{err: errors.New("not a port")}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())
	m = step(t, m, keyEnter()) // commit the seeded value; refused
	if got := m.settingsNote(rows[0]); !strings.Contains(got, "not a port") {
		t.Fatalf("marker = %q, want the refusal — test premise broken", got)
	}

	m = step(t, m, keyEsc())

	if got := m.settingsNote(rows[0]); got != "" {
		t.Errorf("marker = %q after esc, want nothing left of the abandoned edit", got)
	}
}

// The masked key is the one row the buffer does not seed: the pane holds a mask and not the secret
// ([SettingRow]), so an api-key is typed whole. What is typed IS visible while typing — a human cannot
// check a token they cannot see — and what the row shows afterwards is the MASK with the session-edit
// marker beside it: the ` *` says the key was changed here, and nothing on the row repeats the secret.
func TestSettingsPaneMaskedRowBuffersVisiblyAndKeepsItsMask(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{{
		Path: "api-key", Section: "Upstream", Kind: SettingString, Value: "••••",
		Editable: true, Masked: true, Desc: "Bearer token sent on every request.",
	}}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())
	if m.settings.editor.value() != "" {
		t.Fatalf("buffer = %q, want it empty: the pane never held the old secret", m.settings.editor.value())
	}
	m = typeSetting(t, m, "sk-live-42")
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "sk-live-42"+settingsCaret) {
		t.Errorf("the buffer does not show what is being typed:\n%s", pane)
	}

	m = step(t, m, keyEnter())

	if want := []settingEdit{{path: "api-key", value: "sk-live-42"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if got, want := m.settingsValueCell(rows[0]), "••••"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the row never repeats a secret", got, want)
	}
	if got := m.settingsNote(rows[0]); got != "" {
		t.Errorf("marker = %q, want none: the marked mask is the whole of what the row says", got)
	}
	if pane := strip(m.renderSettings()); strings.Contains(pane, "sk-live-42") {
		t.Errorf("the committed secret is still on the screen:\n%s", pane)
	}
}

// Reset is two keypresses on purpose: backspace ARMS it and the hint line asks, ⏎ confirms, esc cancels.
// What lands is [SettingsHost.Reset] — the key's line removed — and the row then reports the default it went back
// to, on the same terms a write reports its value.
func TestSettingsPaneResetArmsConfirmsAndCancels(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{{
		Path: "auto-title", Section: "Session", Kind: SettingBool, Value: "false", Default: "true",
		Editable: true, Desc: "Name a new session from its first prompt.",
	}}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	armed := step(t, m, keyBackspace())

	if armed.settings.kind != settingsResetArmed {
		t.Fatalf("pane = %+v, want the reset armed", armed.settings)
	}
	if pane := strip(armed.renderSettings()); !strings.Contains(pane, settingsResetHint) {
		t.Errorf("the hint line does not ask for the confirmation:\n%s", pane)
	}
	if len(log.resets) != 0 {
		t.Fatalf("arming reset %+v; arming is not the act", log.resets)
	}

	// esc cancels the question and leaves the key alone.
	cancelled := step(t, armed, keyEsc())
	if cancelled.settings.kind != settingsKeyList || !cancelled.settings.open {
		t.Errorf("pane = %+v after esc, want the key list back", cancelled.settings)
	}
	if len(log.resets) != 0 {
		t.Fatalf("a cancelled reset called %+v", log.resets)
	}

	confirmed := step(t, armed, keyEnter())

	if want := []string{"auto-title"}; !reflect.DeepEqual(log.resets, want) {
		t.Fatalf("resets = %+v, want %+v", log.resets, want)
	}
	if len(log.writes) != 0 {
		t.Errorf("the reset WROTE %+v; a reset removes the line, it does not write the default", log.writes)
	}
	if confirmed.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the key list back after the confirmation", confirmed.settings)
	}
	if got, want := confirmed.settingsValueCell(rows[0]), "true"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the default the key went back to, marked as changed here", got, want)
	}
}

// A reset of a key that defaults to NOTHING says so in words: a marker that trailed off into a blank is
// the one thing a row must not do after a deliberate act. The masked key is that case too — a removed
// line left no secret to keep quiet about, so it reads like every other emptied key.
func TestSettingsPaneResetOfAnUnsetDefaultSaysUnset(t *testing.T) {
	t.Parallel()
	for _, row := range []SettingRow{
		settingsStringRow(),
		{Path: "api-key", Section: "Upstream", Kind: SettingString, Value: "••••",
			Editable: true, Masked: true, Desc: "Bearer token."},
	} {
		t.Run(row.Path, func(t *testing.T) {
			t.Parallel()
			log := &settingsWriteLog{}
			m, _ := settingsEditModel(t, []SettingRow{row}, log)

			m = step(t, step(t, m, keyBackspace()), keyEnter())

			if want := []string{row.Path}; !reflect.DeepEqual(log.resets, want) {
				t.Fatalf("resets = %+v, want %+v", log.resets, want)
			}
			if got, want := m.settingsValueCell(row), settingsUnsetValue+settingsEditMarker; got != want {
				t.Errorf("value cell = %q, want %q", got, want)
			}
		})
	}
}

// A row already showing its default has no line to remove, so backspace arms nothing at all: a
// confirmation prompt for a no-op is worse than a keypress that does nothing. Nor is a reset offered on
// a row this surface may not write.
func TestSettingsPaneResetIsANoOpOnADefaultValuedRow(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		settingsIntRow(), // value "0" == default "0"
		{Path: "servers", Section: "Upstream", Kind: SettingStructured, Value: "3 servers",
			EditPointer: "⏎ opens $EDITOR", ExternalEdit: true, Desc: "The named server list."},
	}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	for i := range rows {
		m.settings.selected = i
		m = step(t, m, keyBackspace())
		if m.settings.kind != settingsKeyList {
			t.Fatalf("backspace on %s armed a reset with nothing to reset", rows[i].Path)
		}
		m = step(t, m, keyEnter()) // and the ⏎ that would have confirmed it resets nothing
		if len(log.resets) != 0 {
			t.Fatalf("reset %+v on %s, want none", log.resets, rows[i].Path)
		}
	}

	// It becomes resettable the moment this pane writes it — the file then carries a line to remove.
	m.settings.selected = 0
	m = step(t, typeSetting(t, step(t, m, keyEnter()), "8080"), keyEnter())
	m = step(t, step(t, m, keyBackspace()), keyEnter())

	if want := []string{"present.port"}; !reflect.DeepEqual(log.resets, want) {
		t.Errorf("resets = %+v, want %+v", log.resets, want)
	}
}

// A RESET applies exactly as a write does, through the same dispatcher: the session drops back to the
// ladder's default now, and the row shows it with no caveat.
func TestSettingsPaneResetOfModeAppliesTheDefaultLive(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	m, _ := settingsModeModel(t, log, domain.ModeAuto)
	m = openSettingsPane(t, m)

	m = step(t, step(t, m, keyBackspace()), keyEnter())

	if want := []string{"mode"}; !reflect.DeepEqual(log.resets, want) {
		t.Fatalf("resets = %+v, want %+v", log.resets, want)
	}
	if want := []settingEdit{{path: "mode", value: "ask-before"}}; !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want %+v — a reset applies the default it went back to", log.applies, want)
	}
	if m.opts.Mode != domain.ModeAskBefore {
		t.Errorf("opts.Mode = %q, want ask-before (the footer renders the mode from it)", m.opts.Mode)
	}
	row := settingsModeRowOf(t, m)
	if got := m.settingsNote(row); got != "" {
		t.Errorf("marker = %q, want none: a live-applied reset has nothing to wait for", got)
	}
	if got, want := m.settingsValueCell(row), "ask-before"+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the default the session is now running", got, want)
	}
}

// A reset of a key whose default is UNSET reaches the dispatcher exactly as the mode reset above does.
// The value it carries is empty because that is what the key went back to, and an empty value is how
// the seam is told the file no longer sets the key at all — not a reason to leave the session on a
// value the file has stopped carrying, which no watcher would then heal (the reset refreshes the
// binary's self-write baseline).
func TestSettingsPaneResetOfAnEmptyDefaultKeyAppliesLive(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{{
		Path: "editor", Section: "Interface", Kind: SettingString, Value: "code -w",
		Editable: true, Desc: "The command that opens a file for editing.",
	}}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, step(t, m, keyBackspace()), keyEnter())

	if want := []string{"editor"}; !reflect.DeepEqual(log.resets, want) {
		t.Fatalf("resets = %+v, want %+v", log.resets, want)
	}
	if want := []settingEdit{{path: "editor", value: ""}}; !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want %+v — the empty value IS what the engine has to be told", log.applies, want)
	}
	if got, want := m.settingsValueCell(rows[0]), settingsUnsetValue+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the key is back to being unset", got, want)
	}
}

// What the guard still skips: an empty value that is not a RESET. The pane never writes one — an
// emptied buffer commits nothing at all — so the only source is a re-read that found a key gone from
// the file, and that key is journaled on its row without being dispatched, exactly as before.
func TestSettingsPaneEmptyValueFromTheEditorIsNotApplied(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow(), {
		Path: "editor", Section: "Interface", Kind: SettingString, Value: "code -w",
		Editable: true, Desc: "The command that opens a file for editing.",
	}}
	log := &settingsWriteLog{}
	edit := &externalEditLog{applied: []AppliedSetting{{Path: "editor", Value: ""}}}
	m := externalEditModel(t, rows, log, edit)

	m = step(t, m, settingsEditedMsg{path: "servers"})

	if len(log.applies) != 0 {
		t.Errorf("applies = %+v, want none: only a reset carries an empty value out to the seam", log.applies)
	}
	if got, want := m.settingsValueCell(rows[1]), settingsUnsetValue+settingsEditMarker; got != want {
		t.Errorf("value cell = %q, want %q — the re-read is still journaled on the row", got, want)
	}
}

// A `ui.side-panel.width` returned to its default — a /settings reset, straight or through the
// save-target question, or a re-read that found its line gone — lands the unset width, which the
// layout paints at the default, never a stated default, a width somebody chose; the row still shows
// the default it went back to.
func TestSettingsPaneResetOfTheSidePanelWidthLandsTheUnsetWidth(t *testing.T) {
	t.Parallel()
	widthRow := func(projectCapable bool) SettingRow {
		return SettingRow{
			Path: domain.UIKeySidePanelWidth, Section: "Interface", Kind: SettingInt, Value: "48",
			Default: strconv.Itoa(domain.DefaultSidePanelWidth), Source: SettingFromGlobal, Editable: true,
			ProjectCapable: projectCapable, Desc: "The side panel's width in columns.",
		}
	}
	wantCell := strconv.Itoa(domain.DefaultSidePanelWidth) + settingsEditMarker
	for _, tc := range []struct {
		name           string
		projectCapable bool
		keys           []tea.KeyPressMsg
	}{
		{"a straight reset", false, []tea.KeyPressMsg{keyBackspace(), keyEnter()}},
		{"a reset through the save-target question", true, []tea.KeyPressMsg{keyBackspace(), keyEnter(), keyLeft(), keyEnter()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			row := widthRow(tc.projectCapable)
			log := &settingsWriteLog{layered: func(settingEdit) SettingOutcome {
				return SettingOutcome{Value: row.Default, Source: SettingFromDefault}
			}}
			m, _ := settingsEditModel(t, []SettingRow{row}, log)
			m.opts.UI.SidePanelWidth = domain.StatedSidePanelWidth(48)

			for _, key := range tc.keys {
				m = step(t, m, key)
			}

			if len(log.resets)+len(log.targeted) != 1 {
				t.Fatalf("resets %+v, targeted %+v; want the one reset", log.resets, log.targeted)
			}
			if m.opts.UI.SidePanelWidth.IsStated() || m.configuredPanelWidth() != domain.DefaultSidePanelWidth {
				t.Errorf("stored %+v, resolved %d; want the unset width, resolved to %d",
					m.opts.UI.SidePanelWidth, m.configuredPanelWidth(), domain.DefaultSidePanelWidth)
			}
			if got := m.settingsValueCell(row); got != wantCell {
				t.Errorf("value cell = %q, want %q", got, wantCell)
			}
		})
	}

	t.Run("a re-read that found the line gone", func(t *testing.T) {
		t.Parallel()
		row := widthRow(false)
		rows := []SettingRow{settingsStructuredRow(), row}
		edit := &externalEditLog{applied: []AppliedSetting{{
			Path: domain.UIKeySidePanelWidth, Value: row.Default, Reset: true,
		}}}
		m := externalEditModel(t, rows, &settingsWriteLog{}, edit)
		m.opts.UI.SidePanelWidth = domain.StatedSidePanelWidth(48)

		m = step(t, m, settingsEditedMsg{path: "servers"})

		if m.opts.UI.SidePanelWidth.IsStated() {
			t.Errorf("stored %+v, want the unset width", m.opts.UI.SidePanelWidth)
		}
		if got := m.settingsValueCell(row); got != wantCell {
			t.Errorf("value cell = %q, want %q", got, wantCell)
		}
	})
}

// A re-read that moved `ui.side-panel.width` between the unset width and a stated default lands the
// move although the row reads the default on both sides: a deleted `width: 44` lands the unset width,
// which a 140-column window under `auto` docks clamped to the gate floor, and a newly stated
// `width: 44` lands the set width, which that window docks whole beside the transcript minimum.
func TestSettingsPaneReReadMovesTheSidePanelWidthUnderAnUnmovedRow(t *testing.T) {
	t.Parallel()
	const window = 140
	def := strconv.Itoa(domain.DefaultSidePanelWidth)
	for _, tc := range []struct {
		name           string
		stored, landed domain.SidePanelWidth
		reset, isSet   bool
	}{
		{"the stated default deleted", domain.StatedSidePanelWidth(domain.DefaultSidePanelWidth),
			domain.SidePanelWidth{}, true, false},
		{"the default stated over the unset width", domain.SidePanelWidth{},
			domain.StatedSidePanelWidth(domain.DefaultSidePanelWidth), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			row := SettingRow{
				Path: domain.UIKeySidePanelWidth, Section: "Interface", Kind: SettingInt, Value: def,
				Default: def, Source: SettingFromGlobal, Editable: true, Desc: "The side panel's width in columns.",
			}
			rows := []SettingRow{settingsStructuredRow(), row}
			edit := &externalEditLog{applied: []AppliedSetting{{
				Path: domain.UIKeySidePanelWidth, Value: def, Reset: tc.reset,
			}}}
			m := externalEditModel(t, rows, &settingsWriteLog{}, edit)
			m.opts.UI.SidePanelShow = domain.SidePanelShowAuto
			m.opts.UI.SidePanelWidth = tc.stored
			m = step(t, m, tea.WindowSizeMsg{Width: window, Height: 30})
			if m.clampPanelWidth(domain.DefaultSidePanelWidth, false) == m.clampPanelWidth(domain.DefaultSidePanelWidth, true) {
				t.Fatalf("setup: a %d-column window clamps the set and unset default alike", window)
			}

			m = step(t, m, settingsEditedMsg{path: "servers"})

			if m.opts.UI.SidePanelWidth != tc.landed {
				t.Errorf("stored %+v, want %+v", m.opts.UI.SidePanelWidth, tc.landed)
			}
			want := m.clampPanelWidth(domain.DefaultSidePanelWidth, tc.isSet)
			if got := m.panelWidth(); got != want {
				t.Errorf("panelWidth() = %d, want %d — the width clamped as set=%t", got, want, tc.isSet)
			}
		})
	}
}

// The two new steps are views of the SELECTED row and the rows are re-derived under them, so a key that
// went away takes its buffer (or its armed reset) with it rather than letting a ⏎ land on whatever now
// sits at that index — the enum sub-list's contract, on the same predicate.
func TestSettingsSecondStepsFallBackWhenTheirKeyGoesAway(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		open tea.KeyPressMsg
		kind settingsKind
	}{
		{"the edit buffer", keyEnter(), settingsValueBuffer},
		{"an armed reset", keyBackspace(), settingsResetArmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rows := []SettingRow{settingsBoolRow(), settingsStringRow()}
			log := &settingsWriteLog{}
			opts := testOpts
			opts.Settings = fakeSettingsHost{
				rows:  func() []SettingRow { return rows },
				write: log.write, reset: log.reset,
			}
			m := openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))

			m = step(t, m, keyDown()) // the string row
			m = step(t, m, tc.open)
			if m.settings.kind != tc.kind {
				t.Fatalf("pane = %+v, want %v open", m.settings, tc.kind)
			}

			rows = []SettingRow{settingsBoolRow()} // the provider drops the row under the step
			m = step(t, m, keyEnter())

			if m.settings.kind != settingsKeyList || m.settings.editor.value() != "" {
				t.Errorf("pane = %+v, want the key list back and no buffer", m.settings)
			}
			if len(log.writes) != 0 || len(log.resets) != 0 {
				t.Errorf("the orphaned step persisted %+v / %+v, want nothing", log.writes, log.resets)
			}
			if pane := strip(m.renderSettings()); !strings.Contains(pane, settingsHint) {
				t.Errorf("the pane is not showing its key list:\n%s", pane)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The multi-line text editor (plan item 14, ADR 0037 decision 10)
// ----------------------------------------------------------------------------

// keyCtrlS is the key that COMMITS the multi-line field — ⏎ belongs to the value there.
func keyCtrlS() tea.KeyPressMsg { return tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl} }

// settingsTextRow is the one text row the schema has — `system-prompt-text:` as the registry
// describes it (internal/config/registry.go): a value cell holding a SUMMARY of the prose, and the prose
// itself beside it for the editor to open on.
func settingsTextRow() SettingRow {
	return SettingRow{
		Path: "system-prompt-text", Section: "System prompt", Kind: SettingText,
		Value: "2 lines", Text: "You are apogee.\nWork step by step.\n", Editable: true,
		Desc: "The system prompt written inline — the standing instructions sent ahead of your first message.",
	}
}

// ⏎ on a text row opens a multi-line field over the whole list, seeded with the prose the key holds;
// ⏎ inside it inserts a newline; ctrl+s persists and applies what was written, and the row goes back
// to a summary of it with the session-edit marker.
func TestSettingsPaneTextEditorWritesTheProseOnCtrlS(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsTextRow()}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	m = step(t, m, keyEnter())

	if m.settings.kind != settingsTextEditor {
		t.Fatalf("pane = %+v, want the multi-line field open", m.settings)
	}
	if got := m.settings.editor.value(); got != "You are apogee.\nWork step by step." {
		t.Errorf("field = %q, want it seeded with the prompt, its trailing newline trimmed", got)
	}
	pane := strip(m.renderSettings())
	for _, want := range []string{"Description:", "You are apogee.", "Work step by step.", settingsTextHint} {
		if !strings.Contains(pane, want) {
			t.Errorf("the open field does not show %q:\n%s", want, pane)
		}
	}
	if strings.Contains(pane, settingsHint) {
		t.Errorf("the field is showing the key list's legend:\n%s", pane)
	}

	// ⏎ is the VALUE's key here: it adds a line rather than committing.
	m = pressSettings(t, m, keyEnter(), keyRune('A'), keyRune('n'), keyRune('d'))
	if m.settings.kind != settingsTextEditor {
		t.Fatalf("pane = %+v, want the field still open — ⏎ inserts a newline", m.settings)
	}
	if len(log.writes) != 0 {
		t.Fatalf("⏎ persisted %+v, want nothing", log.writes)
	}

	m = step(t, m, keyCtrlS())

	want := []settingEdit{{path: "system-prompt-text", value: "You are apogee.\nWork step by step.\nAnd"}}
	if !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want %+v — a prompt applies on the keypress that persists it", log.applies, want)
	}
	if m.settings.kind != settingsKeyList || m.settings.editor.value() != "" {
		t.Errorf("pane = %+v after the commit, want the field closed and empty", m.settings)
	}
	if got, cell := m.settingsValueCell(rows[0]), "3 lines"+settingsEditMarker; got != cell {
		t.Errorf("value cell = %q, want %q — a row shows a summary of prose, never the prose", got, cell)
	}
	// A re-opened field starts from what was WRITTEN, not from the resolution the pane opened over.
	if reopened := step(t, m, keyEnter()); reopened.settings.editor.value() != want[0].value {
		t.Errorf("re-opened field = %q, want the prompt this pane persisted", reopened.settings.editor.value())
	}
}

// esc discards the whole edit — the key that walks away from a page of prose must not be the one that
// persists it — and a field cleared to nothing writes nothing either: taking the prompt away is the
// reset backspace arms, which is what the binary's own validator says in as many words.
func TestSettingsPaneTextEditorDiscardsOnEsc(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsTextRow()}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, rows, log)

	discarded := pressSettings(t, step(t, m, keyEnter()), keyRune('X'), keyEsc())

	if discarded.settings.kind != settingsKeyList || discarded.settings.editor.value() != "" {
		t.Errorf("pane = %+v after esc, want the field closed and empty", discarded.settings)
	}
	if !discarded.settings.open {
		t.Error("esc out of the field closed the whole pane; it backs out of the EDIT")
	}
	if len(log.writes) != 0 || len(log.applies) != 0 {
		t.Fatalf("an abandoned edit persisted %+v / applied %+v", log.writes, log.applies)
	}
	if got := discarded.settingsValueCell(rows[0]); got != "2 lines" {
		t.Errorf("value cell = %q, want the row untouched", got)
	}

	emptied := step(t, m, keyEnter())
	for range len(settingsTextRow().Text) {
		emptied = step(t, emptied, keyBackspace())
	}
	emptied = step(t, emptied, keyCtrlS())

	if len(log.writes) != 0 {
		t.Fatalf("an empty field persisted %+v, want nothing", log.writes)
	}
	if emptied.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the field closed", emptied.settings)
	}
}

// A prompt the binary refuses keeps the field OPEN with the reason on the row it came from — the edit
// buffer's contract, for its reason: the human fixes the placeholder they mistyped rather than writing
// the prompt again.
func TestSettingsPaneTextEditorKeepsARefusedPrompt(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsTextRow()}
	log := &settingsWriteLog{err: errors.New(`apogee: invalid system-prompt-text: prompt: unknown placeholder "{{bogus}}"`)}
	m, _ := settingsEditModel(t, rows, log)

	m = pressSettings(t, step(t, m, keyEnter()), keyRune('!'), keyCtrlS())

	if m.settings.kind != settingsTextEditor {
		t.Fatalf("pane = %+v, want the field still open on a refused prompt", m.settings)
	}
	if got := m.settings.editor.value(); !strings.HasSuffix(got, "!") {
		t.Errorf("field = %q, want the typed prose kept for correction", got)
	}
	if len(m.settingEdits) != 0 {
		t.Errorf("edits = %+v, want none: a refused write changed no file", m.settingEdits)
	}
	if got := m.settingsNote(rows[0]); !strings.Contains(got, "unknown placeholder") {
		t.Errorf("note = %q, want the refusal's reason", got)
	}
}

// The field is a FIELD: the caret moves through the prose and the glyph says where the next keystroke
// lands, on the line it stands on rather than always on the last one.
func TestSettingsPaneTextEditorPaintsTheCaretWhereItStands(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsTextRow()}
	m, _ := settingsEditModel(t, rows, &settingsWriteLog{})

	m = pressSettings(t, step(t, m, keyEnter()), keyHome(), keyRune('>'))

	if got := m.settings.editor.value(); got != "You are apogee.\n>Work step by step." {
		t.Errorf("field = %q, want the rune inserted at the second line's start", got)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, ">"+settingsCaret+"Work step by step.") {
		t.Errorf("the caret is not drawn where it stands:\n%s", pane)
	}
}

// The field is held behind a copy-on-write pointer (copyOnWriteField), so a Model copy taken after
// the first keystroke — once the two copies point at one field — must keep that field while the other
// copy is edited, as a value field did. Each edit lands in the MIDDLE of a line, where an insertion
// writes through the backing array of the line it splits: a copy that shared its text with the
// snapshot would rewrite the snapshot's text as well as its caret. The text field's mouse paths ride
// along — a wheel notch seats the caret too, so the snapshot's caret line must not move with it.
func TestSettingsEditorCopyKeepsItsOwnField(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		row   SettingRow
		first rune
		want  string // the edited copy's value after ←, 'x'
	}{
		{"value buffer", settingsStringRow(), '1', "http://box:1111x1"},
		{"multi-line field", settingsTextRow(), '!', "You are apogee.\nWork step by step.x!"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m, _ := settingsEditModel(t, []SettingRow{c.row}, &settingsWriteLog{})
			m = pressSettings(t, step(t, m, keyEnter()), keyRune(c.first))
			snapshot := m
			wantValue, wantCaret := snapshot.settings.editor.value(), snapshot.settings.editor.caretRune()

			edited := pressSettings(t, m, keyLeft(), keyRune('x'))

			if got := edited.settings.editor.value(); got != c.want {
				t.Errorf("edited copy = %q, want %q: the keys landed somewhere else", got, c.want)
			}
			if got := snapshot.settings.editor.value(); got != wantValue {
				t.Errorf("snapshot = %q, want %q: an edit on the other copy wrote through to it", got, wantValue)
			}
			if got := snapshot.settings.editor.caretRune(); got != wantCaret {
				t.Errorf("snapshot caret = %d, want %d: the other copy's caret move reached it", got, wantCaret)
			}
		})
	}

	t.Run("multi-line field under the wheel", func(t *testing.T) {
		t.Parallel()
		m := settingsTextEditModel(t, "one\ntwo\nthree")
		paneTop, _, ok := m.settingsPaneRect()
		if !ok {
			t.Fatal("the pane is not on the frame")
		}
		snapshot := m

		scrolled := step(t, m, tea.MouseWheelMsg{X: 10, Y: paneTop + 1, Button: tea.MouseWheelUp})

		if got := scrolled.settings.editor.caretLine(); got != 1 {
			t.Fatalf("scrolled copy's caret is on line %d, want 1", got)
		}
		if got := snapshot.settings.editor.caretLine(); got != 2 {
			t.Errorf("snapshot's caret is on line %d, want 2: the notch on the other copy moved it", got)
		}
	})
}

// A walk through a SHORT line comes back out on the column it went in at: ↑ from the end of a long
// line lands on a two-rune line's end, and the next ↑ lands on the long line above at the column the
// walk started from, not at the short line's. That remembered column is the widget's own, and a
// field rebuilt on every keystroke would drop it, so the copy-on-write field must carry it across a
// run of vertical moves (copyOnWriteField.editKey).
func TestSettingsPaneTextEditorKeepsItsColumnThroughAShortLine(t *testing.T) {
	t.Parallel()
	m := settingsTextEditModel(t, "Work step by step.\nab\nWork step by step.")
	snapshot := m

	m = pressSettings(t, m, keyUp(), keyUp())

	if got, want := m.settings.editor.caretRune(), len("Work step by step."); got != want {
		t.Errorf("caret = %d, want %d — the first line's end, the column the walk started from", got, want)
	}
	if got, want := snapshot.settings.editor.caretRune(), len("Work step by step.\nab\nWork step by step."); got != want {
		t.Errorf("snapshot caret = %d, want %d: the walk on the other copy moved it", got, want)
	}
}

// ----------------------------------------------------------------------------
// Pasting into a settings field (spec requirement 7 — a field the human can paste into)
// ----------------------------------------------------------------------------

// A bracketed paste lands in whichever field the pane has open, and NEVER in the chat box behind it:
// the pane is full-height, so a paste that fell through would fill a draft the human cannot see. The
// value buffer flattens what it takes — a value carrying a newline, a tab or a carriage return would
// break the one row it is painted in — while the multi-line field keeps the lines, which is what it
// is for. What the buffer is pinned on here is the END STATE, not which layer produced it: the
// widget's own sanitizer runs on every write ahead of [lineEditor.flattenLine] and spends a tab as
// four spaces and a carriage return as a newline, so a pasted tab lands as that widget's four and a
// pasted CRLF as two spaces — either way no control rune reaches the row. The caret then stands
// where the rune count of the flattened value says it does: at its end, where the insertion left it.
func TestSettingsPasteLandsInTheOpenField(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		row     SettingRow
		content string
		want    string // the field's value after the paste
	}{
		{"value buffer", settingsStringRow(), "/one", "http://box:1111/one"},
		{"value buffer flattens a pasted newline", settingsStringRow(), "/one\n", "http://box:1111/one "},
		{"value buffer leaves no pasted tab in the row", settingsStringRow(), "/one\ttwo",
			"http://box:1111/one    two"},
		{"value buffer leaves no pasted carriage return in the row", settingsStringRow(), "/one\r\ntwo",
			"http://box:1111/one  two"},
		{"multi-line field keeps the lines", settingsTextRow(), "\nAnd stop.",
			"You are apogee.\nWork step by step.\nAnd stop."},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m, _ := settingsEditModel(t, []SettingRow{c.row}, &settingsWriteLog{})
			m = step(t, m, keyEnter()) // the field opens seeded with the value, caret at its end

			m = step(t, m, tea.PasteMsg{Content: c.content})

			if got := m.settings.editor.value(); got != c.want {
				t.Errorf("field = %q, want %q", got, c.want)
			}
			if got, want := m.settings.editor.caretRune(), len([]rune(c.want)); got != want {
				t.Errorf("caret = %d, want %d — the end of the pasted value", got, want)
			}
			if got := m.input.Value(); got != "" {
				t.Errorf("the chat box behind the pane took the paste: %q", got)
			}
		})
	}
}

// With no field open a paste is TYPING while the key list is browsed — it lands in the filter, folded
// onto one line, and re-seats the highlight as a keystroke does (ADR 0053 amend-1014) — and is
// SWALLOWED in a step with no field (the armed reset), exactly as that step swallows every key it does
// not act on. Neither reaches the chat box behind the pane: the human cannot read past a full-height
// pane to the draft it would land in.
func TestSettingsPasteLandsInTheFilterWhileBrowsing(t *testing.T) {
	t.Parallel()
	m, _ := settingsEditModel(t, []SettingRow{settingsIntRow(), settingsStringRow()}, &settingsWriteLog{})
	m.input.SetValue("keep")

	browsing := step(t, m, tea.PasteMsg{Content: "endp\noint"})

	if got := browsing.settings.filter.value(); got != "endp oint" {
		t.Errorf("filter = %q, want the paste folded onto one line (%q)", got, "endp oint")
	}
	if browsing.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the key list", browsing.settings)
	}
	if got := browsing.input.Value(); got != "keep" {
		t.Errorf("prompt draft = %q, want it untouched by a paste over the pane", got)
	}

	filtered := step(t, m, tea.PasteMsg{Content: "endpoint"})
	if row, ok := filtered.settingsSelectedRow(filtered.settingRows()); !ok || row.Path != "endpoint" {
		t.Errorf("highlight on %q (ok=%v) after the paste, want the first match %q", row.Path, ok, "endpoint")
	}

	armed := pressSettings(t, m, keyDown(), keyDelete())
	if armed.settings.kind != settingsResetArmed {
		t.Fatalf("pane = %+v, want the reset armed", armed.settings)
	}
	armed = step(t, armed, tea.PasteMsg{Content: "stray"})
	if got := armed.settings.filter.value(); got != "" {
		t.Errorf("a paste into the armed reset reached the filter: %q", got)
	}
	if armed.settings.kind != settingsResetArmed || armed.input.Value() != "keep" {
		t.Errorf("pane = %+v, draft = %q; want the reset still armed and the draft untouched", armed.settings, armed.input.Value())
	}
}

// A paste is an EDIT, so it drops the field's drag-selection for handleKey's own reason: the value is
// about to change under a span whose offsets would then name other runes.
func TestSettingsPasteDropsTheFieldSelection(t *testing.T) {
	t.Parallel()
	m, _ := settingsEditModel(t, []SettingRow{settingsStringRow()}, &settingsWriteLog{})
	m = step(t, m, keyEnter())
	m.settings.sel = fieldSel{active: true, anchorOff: 0, headOff: 4}

	if pasted := step(t, m, tea.PasteMsg{Content: "x"}); pasted.settings.sel.active {
		t.Errorf("the paste left the drag-selection armed: %+v", pasted.settings.sel)
	}
}

// ctrl+v in a settings field asks the widget for the clipboard — the binding is live in BOTH fields
// now that the reply has a route home — and the reply, whose type is the widget package's own and
// unexported, is delivered by the route rather than by its type (settingsEditorMsg, the arm
// [Model.Update] ends on).
func TestSettingsFieldTakesCtrlVAndItsReplyIsRoutable(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		row  SettingRow
	}{{"value buffer", settingsStringRow()}, {"multi-line field", settingsTextRow()}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m, _ := settingsEditModel(t, []SettingRow{c.row}, &settingsWriteLog{})
			m = step(t, m, keyEnter())

			_, cmd := stepCmd(t, m, tea.KeyPressMsg{Code: 'v', Mod: tea.ModCtrl})
			if cmd == nil {
				t.Error("ctrl+v in the field returned no Cmd; the widget's clipboard read is switched off")
			}
			// The reply comes back as an opaque Msg: what makes it reach this field is that the pane
			// claims it on the way past, which is the whole of the route.
			if _, _, claimed := m.settingsEditorMsg(tea.PasteMsg{Content: "x"}); !claimed {
				t.Error("the pane does not claim a Msg for its own open field")
			}
		})
	}
	closed := settingsModel(t, []SettingRow{settingsStringRow()})
	if _, _, claimed := closed.settingsEditorMsg(tea.PasteMsg{Content: "x"}); claimed {
		t.Error("a closed pane claimed a Msg; the chat box's own messages are the chat box's")
	}
}

// ----------------------------------------------------------------------------
// The $EDITOR round trip (ADR 0037 decision 5)
// ----------------------------------------------------------------------------

// settingsStructuredRow is one row holding a shape no field can express — `servers:` as the registry
// describes it: read-only in the pane, and edited in the human's own editor on the key's own line.
func settingsStructuredRow() SettingRow {
	return SettingRow{
		Path: "servers", Section: "Upstream", Kind: SettingStructured, Value: "3 servers",
		EditPointer: pointerForTest, ExternalEdit: true, Desc: "The named server list.",
	}
}

// pointerForTest is the wording the binary projects onto those rows; the pane only paints it.
const pointerForTest = "⏎ opens $EDITOR"

// externalEditLog is the two seams of the round trip as spies: which key was asked for a command
// line, what that command was and how it had to be started, and what the re-read reported back.
type externalEditLog struct {
	asked     []string
	argv      []string
	detached  bool
	specErr   error
	applied   []AppliedSetting
	notices   []string
	reloadErr error
	reloads   int
}

func (l *externalEditLog) spec(path string) (EditorCommand, error) {
	l.asked = append(l.asked, path)
	if l.specErr != nil {
		return EditorCommand{}, l.specErr
	}
	return EditorCommand{Argv: l.argv, Detached: l.detached}, nil
}

func (l *externalEditLog) reload() (ConfigReload, error) {
	l.reloads++
	if l.reloadErr != nil {
		return ConfigReload{}, l.reloadErr
	}
	return ConfigReload{Applied: l.applied, Notices: l.notices}, nil
}

// externalEditModel is settingsEditModel with the round trip's two seams wired as well.
func externalEditModel(t *testing.T, rows []SettingRow, log *settingsWriteLog, edit *externalEditLog) Model {
	t.Helper()
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return rows },
		write: log.write, reset: log.reset, apply: log.apply,
	}
	opts.Config = fakeConfigHost{externalEditSpec: edit.spec, reloadConfig: edit.reload}
	return openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))
}

// ⏎ on a structured row asks the binary for a command line and suspends into it. Nothing is written
// and nothing is journaled yet — the file is the human's to change, and the journal is the return
// trip's business.
func TestSettingsPaneStructuredRowOpensTheExternalEditor(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	log, edit := &settingsWriteLog{}, &externalEditLog{argv: []string{"vi", "+7", "/tmp/config.yaml"}}
	m := externalEditModel(t, rows, log, edit)

	next, cmd := stepCmd(t, m, keyEnter())
	m = next

	if want := []string{"servers"}; !reflect.DeepEqual(edit.asked, want) {
		t.Errorf("spec asked for %v, want %v", edit.asked, want)
	}
	if cmd == nil {
		t.Fatal("⏎ on a structured row returned no Cmd; the editor was never launched")
	}
	if len(log.writes) != 0 || len(m.settingEdits) != 0 {
		t.Errorf("the launch wrote %+v and journaled %+v; both belong to the return trip", log.writes, m.settingEdits)
	}
	if got := m.settingsNote(rows[0]); got != "· "+pointerForTest {
		t.Errorf("note = %q, want the row's own pointer — nothing failed", got)
	}
}

// The offer stands only between runs (ADR 0037 binding C): suspending the whole program into an
// editor mid-stream would take the answer off the screen and leave the applies queued behind it. The
// launcher actuation is the in-flight state a human can actually press ⏎ during — a streaming Step
// leaves this pane's keys unrouted altogether (the overlay is idle-only).
func TestSettingsPaneRefusesTheExternalEditMidRun(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	edit := &externalEditLog{argv: []string{"vi", "/tmp/config.yaml"}}
	m := externalEditModel(t, rows, &settingsWriteLog{}, edit)
	m.actuation.inFlight = true

	// The Cmd may carry the spinner's tick — the in-flight actuation is an idle wait the status line
	// spins for (busy.go) — and nothing else.
	next, cmd := stepCmd(t, m, keyEnter())
	m = next

	if msgs := untickedAll(t, cmd); len(msgs) != 0 || len(edit.asked) != 0 {
		t.Errorf("a mid-run ⏎ launched an editor (msgs=%v, asked=%v)", msgs, edit.asked)
	}
	if got := m.settingsNote(rows[0]); got != "✗ "+settingsEditBusyNote {
		t.Errorf("note = %q, want the wait note %q", got, settingsEditBusyNote)
	}
}

// A build with no spec seam says so on the row, the nil-seam degrade every other act in this pane
// takes — and launches nothing.
func TestSettingsPaneSaysWhenThereIsNoExternalEditor(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows: func() []SettingRow { return rows },
	}
	m := openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))

	next, cmd := stepCmd(t, m, keyEnter())
	m = next

	if cmd != nil {
		t.Error("⏎ launched something with no spec seam wired")
	}
	if got := m.settingsNote(rows[0]); got != "✗ "+noExternalEditNote {
		t.Errorf("note = %q, want %q", got, noExternalEditNote)
	}
}

// The return trip: every key the re-read found changed is journaled — so its row shows the new value
// with the ` *` that says this session changed it — and applied through the same seam an in-pane
// commit applies through, boundary note and all.
func TestSettingsPaneAppliesWhatTheEditorChanged(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		settingsStructuredRow(),
		{Path: "context-files.names", Section: "System prompt", Kind: SettingString,
			Value: "[AGENTS.md]", Editable: true, Desc: "Workspace files folded into the prompt."},
	}
	log := &settingsWriteLog{applyNote: "applies at next clear"}
	edit := &externalEditLog{applied: []AppliedSetting{
		{Path: "servers", Value: "4 servers"},
		{Path: "context-files.names", Value: "[AGENTS.md, CLAUDE.md]"},
	}}
	m := externalEditModel(t, rows, log, edit)

	m = step(t, m, settingsEditedMsg{path: "servers"})

	if edit.reloads != 1 {
		t.Fatalf("reloads = %d, want exactly one re-read per round trip", edit.reloads)
	}
	if want := []settingEdit{
		{path: "servers", value: "4 servers"},
		{path: "context-files.names", value: "[AGENTS.md, CLAUDE.md]"},
	}; !reflect.DeepEqual(log.applies, want) {
		t.Fatalf("applies = %+v, want %+v", log.applies, want)
	}
	if len(log.writes) != 0 {
		t.Errorf("the round trip wrote %+v; the human's own editor already changed the file", log.writes)
	}
	if got, want := m.settingsValueCell(rows[0]), "4 servers"+settingsEditMarker; got != want {
		t.Errorf("servers cell = %q, want %q", got, want)
	}
	if got := m.settingsNote(rows[1]); got != "· applies at next clear" {
		t.Errorf("note = %q, want the boundary note the apply handed back", got)
	}
}

// A renderer-owned key changed in the file reaches its live home too: those keys ARE this Model's
// own fields, so nothing behind the dispatcher would have anything to do with them.
func TestSettingsPaneAppliesItsOwnKeysFromTheEditor(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow(), settingsBoolRow()}
	log := &settingsWriteLog{}
	edit := &externalEditLog{applied: []AppliedSetting{{Path: "auto-title", Value: "false"}}}
	m := externalEditModel(t, rows, log, edit)

	m = step(t, m, settingsEditedMsg{path: "servers"})

	if m.opts.AutoTitle {
		t.Error("auto-title stayed on; a renderer-owned key must apply on the return trip")
	}
	if len(log.applies) != 0 {
		t.Errorf("a renderer-owned key was routed out to the dispatcher: %+v", log.applies)
	}
	if got, want := m.settingsValueCell(rows[1]), "false"+settingsEditMarker; got != want {
		t.Errorf("auto-title cell = %q, want %q", got, want)
	}
}

// A reload that could not parse or validate the file applies nothing and says why, on the row the
// human launched from — which is where they go back in from.
func TestSettingsPaneReportsAReloadItCouldNotMake(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	edit := &externalEditLog{reloadErr: errors.New("apogee: parse config: line 4")}
	m := externalEditModel(t, rows, &settingsWriteLog{}, edit)

	m = step(t, m, settingsEditedMsg{path: "servers"})

	if len(m.settingEdits) != 0 {
		t.Errorf("a refused reload journaled %+v; nothing landed", m.settingEdits)
	}
	if got := m.settingsNote(rows[0]); !strings.Contains(got, "parse config: line 4") {
		t.Errorf("note = %q, want the reload's own reason", got)
	}
}

// An editor that could not run — or that exited non-zero, which is how an editor SAYS to discard
// (`:cq`) — ends the round trip without a re-read.
func TestSettingsPaneDoesNotReReadAfterAFailedEditor(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	edit := &externalEditLog{applied: []AppliedSetting{{Path: "servers", Value: "9 servers"}}}
	m := externalEditModel(t, rows, &settingsWriteLog{}, edit)

	m = step(t, m, settingsEditedMsg{path: "servers", err: errors.New("exit status 1")})

	if edit.reloads != 0 {
		t.Errorf("reloads = %d, want none after an editor that did not finish cleanly", edit.reloads)
	}
	if got := m.settingsNote(rows[0]); !strings.Contains(got, "exit status 1") {
		t.Errorf("note = %q, want the editor's own failure", got)
	}
}

// A FOREGROUND editor is handed to Bubble Tea, which is the only way a program that draws on this
// terminal can run at all: the alternate screen goes, the editor gets the tty, and its exit comes
// back as the round trip's own message (ADR 0041 decision 6).
func TestSettingsPaneForegroundEditorTakesTheTerminal(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	edit := &externalEditLog{argv: []string{"vi", "+7", "/tmp/config.yaml"}} // detached is false
	m := externalEditModel(t, rows, &settingsWriteLog{}, edit)

	_, cmd := stepCmd(t, m, keyEnter())
	if cmd == nil {
		t.Fatal("⏎ on a structured row returned no Cmd; the editor was never launched")
	}
	msg := cmdMsg(cmd) // tea.ExecProcess only PACKAGES the process; nothing is started by asking
	if _, detached := msg.(settingsDetachedMsg); detached {
		t.Fatalf("a foreground editor yielded %T; the pane must suspend into it, not let go of it", msg)
	}
	if got := fmt.Sprintf("%T", msg); !strings.Contains(got, "exec") {
		t.Errorf("the Cmd yielded %s, want Bubble Tea's own exec message", got)
	}
}

// A DETACHED editor is started beside the pane instead: no exec message, no alt-screen release, and
// the pane is still the screen when the launch reports back. Nothing is journaled and nothing is
// re-read — the editor is still open, and what gets saved out there arrives through the watcher.
func TestSettingsPaneDetachedEditorLeavesThePaneUp(t *testing.T) {
	t.Parallel()
	program := detachableProgram(t)
	rows := []SettingRow{settingsStructuredRow()}
	log := &settingsWriteLog{}
	edit := &externalEditLog{argv: []string{program}, detached: true}
	m := externalEditModel(t, rows, log, edit)

	next, cmd := stepCmd(t, m, keyEnter())
	m = next
	if cmd == nil {
		t.Fatal("⏎ on a structured row returned no Cmd; the editor was never launched")
	}
	msg, ok := cmdMsg(cmd).(settingsDetachedMsg)
	if !ok {
		t.Fatalf("the Cmd yielded %T, want the detached launch's own message", cmdMsg(cmd))
	}
	if msg.err != nil {
		t.Fatalf("detached start of %s: %v", program, msg.err)
	}
	m = step(t, m, msg)

	if !m.settings.open {
		t.Error("the pane closed; a detached editor never takes the screen")
	}
	if edit.reloads != 0 || len(m.settingEdits) != 0 || len(log.applies) != 0 {
		t.Errorf("a detached launch re-read %d times, journaled %+v and applied %+v; it changes nothing on its own",
			edit.reloads, m.settingEdits, log.applies)
	}
	if got := m.settingsNote(rows[0]); got != "· "+settingsDetachedEditNote {
		t.Errorf("note = %q, want %q — the row is all the human has to show for the keypress", got,
			"· "+settingsDetachedEditNote)
	}
}

// detachableProgram is a program this machine can really start, for the one test whose subject is the
// start itself. It skips rather than guesses: what is being proved is that a detached launch runs,
// not that any particular platform spells a no-op the same way.
func detachableProgram(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"true", "echo"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	t.Skip("no trivially startable program on this machine")
	return ""
}

// A detached start that failed says so on the row the human pressed ⏎ on — the same failure slot the
// spec's own refusal lands in. There is no exit to wait for, so the start is the only chance this
// path has to report anything at all.
func TestSettingsPaneDetachedEditorReportsAStartItCouldNotMake(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	edit := &externalEditLog{argv: []string{"apogee-no-such-editor"}, detached: true}
	m := externalEditModel(t, rows, &settingsWriteLog{}, edit)

	next, cmd := stepCmd(t, m, keyEnter())
	m = next
	msg, ok := cmdMsg(cmd).(settingsDetachedMsg)
	if !ok {
		t.Fatalf("the Cmd yielded %T, want the detached launch's own message", cmdMsg(cmd))
	}
	if msg.err == nil {
		t.Fatal("starting a program that does not exist reported no error")
	}
	m = step(t, m, msg)

	if got := m.settingsNote(rows[0]); !strings.HasPrefix(got, "✗ ") ||
		!strings.Contains(got, "apogee-no-such-editor") {
		t.Errorf("note = %q, want the start's own failure on the launching row", got)
	}
	if !m.settings.open {
		t.Error("the pane closed over a launch that never happened")
	}
}

// ----------------------------------------------------------------------------
// The watched config file (ADR 0041)
// ----------------------------------------------------------------------------

// configWatchModel is a session whose config file is WATCHED and whose pane is closed — the state
// every watcher report actually lands in, since nobody pressed anything to produce one. The two
// halves of the round trip are wired as the same spies the editor jump uses, so what a saved file
// does and what a returning editor does are asserted against one another.
func configWatchModel(t *testing.T, rows []SettingRow, log *settingsWriteLog, edit *externalEditLog) Model {
	t.Helper()
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return rows },
		write: log.write, reset: log.reset, apply: log.apply,
	}
	opts.Config = fakeConfigHost{
		reloadConfig:      edit.reload,
		awaitConfigChange: func(context.Context) bool { return true },
	}
	return newTestModelEng(t, &fakeEngine{}, opts)
}

// The headline of ADR 0041 decision 5: a file somebody else saved applies to the running session.
// No keypress, no pane, no editor — the report alone re-reads the file, journals every key that came
// back different and pushes it through the same dispatcher an in-pane commit uses. What the row then
// wears is the WATCH marker (` ~`, not ` *`): the key moved under this session rather than through
// it. And because the pane is very likely not open, the transcript gets one line naming every key
// that landed.
func TestConfigWatchAppliesASavedFileWithNoKeyPress(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		settingsStructuredRow(),
		{Path: "context-files.names", Section: "System prompt", Kind: SettingString,
			Value: "[AGENTS.md]", Editable: true, Desc: "Workspace files folded into the prompt."},
	}
	log := &settingsWriteLog{}
	edit := &externalEditLog{applied: []AppliedSetting{
		{Path: "context-files.names", Value: "[AGENTS.md, CLAUDE.md]"},
	}}
	m := configWatchModel(t, rows, log, edit)

	m = step(t, m, configChangedMsg{alive: true})

	if m.settings.open {
		t.Error("the watcher opened the settings pane; nobody asked for it")
	}
	if edit.reloads != 1 {
		t.Fatalf("reloads = %d, want exactly one re-read per report", edit.reloads)
	}
	want := []settingEdit{{path: "context-files.names", value: "[AGENTS.md, CLAUDE.md]"}}
	if !reflect.DeepEqual(log.applies, want) {
		t.Fatalf("applies = %+v, want %+v — the file's edit reaches the same dispatcher a row's does",
			log.applies, want)
	}
	if len(log.writes) != 0 {
		t.Errorf("the watcher wrote %+v; the file it is watching already says all of it", log.writes)
	}
	if got, want := m.settingsValueCell(rows[1]), "[AGENTS.md, CLAUDE.md]"+settingsWatchMarker; got != want {
		t.Errorf("names cell = %q, want %q — a save on disk moved it, not this surface", got, want)
	}
	if got, want := appliedNotes(m), []string{configWatchAppliedNote + "context-files.names"}; !reflect.DeepEqual(got, want) {
		t.Errorf("notes = %v, want %v — a landed re-read names what it applied", got, want)
	}
}

// The note is ONE line naming every key the re-read returned, in the order it returned them, and it
// is composed from the seam's answer rather than from the pane's rows. A re-read that found nothing
// changed says nothing at all: apogee's own writes come back through this watcher as no change
// (ADR 0041 decision 8), and a line per pane commit would be the program narrating itself.
func TestConfigWatchNamesEveryAppliedKeyOnceAndIsSilentOnNoChange(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		{Path: "ui.spinner", Section: "Presentation", Kind: SettingString, Value: "dots", Editable: true},
		{Path: "auto-title", Section: "Presentation", Kind: SettingBool, Value: settingFalse, Editable: true},
	}
	edit := &externalEditLog{applied: []AppliedSetting{
		{Path: "ui.spinner", Value: "line"},
		{Path: "auto-title", Value: settingTrue},
	}}
	m := configWatchModel(t, rows, &settingsWriteLog{}, edit)

	m = step(t, m, configChangedMsg{alive: true})

	want := []string{configWatchAppliedNote + "ui.spinner, auto-title"}
	if got := appliedNotes(m); !reflect.DeepEqual(got, want) {
		t.Fatalf("notes = %v, want %v — one line, every key, in the order the re-read returned them", got, want)
	}
	for _, row := range rows {
		if got := m.settingsValueCell(row); !strings.HasSuffix(got, settingsWatchMarker) {
			t.Errorf("%s cell = %q, want the ` ~` of a key a save on disk moved", row.Path, got)
		}
	}

	edit.applied = nil
	m = step(t, m, configChangedMsg{alive: true})

	if got := appliedNotes(m); !reflect.DeepEqual(got, want) {
		t.Errorf("notes = %v, want the first report's one: a re-read that changed nothing is silent", got)
	}
}

// What the loader had to SAY about the saved file reaches the transcript too (apogee-ibd): one line
// per notice, in the loader's own words, after the applied-keys line — the keys that moved are the
// headline, the key that moved nothing because the schema does not spell it is the footnote. A
// re-read that carries no notice adds no line: the binary already diffed them against its baseline,
// so what arrives here is exactly what is new.
func TestConfigWatchPostsEveryLoaderNotice(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		{Path: "ui.spinner", Section: "Presentation", Kind: SettingString, Value: "dots", Editable: true},
	}
	notices := []string{
		`apogee: config /home/x/.apogee/config.yaml: unknown key "auto-compct" at line 3 is ignored`,
		`apogee: config /home/x/.apogee/config.yaml: unknown key "ui.spiner" at line 5 is ignored`,
	}
	edit := &externalEditLog{
		applied: []AppliedSetting{{Path: "ui.spinner", Value: "line"}},
		notices: notices,
	}
	m := configWatchModel(t, rows, &settingsWriteLog{}, edit)
	notes := func() []string {
		var out []string
		for _, e := range m.transcript.entries {
			if strings.HasPrefix(e.text, configWatchAppliedNote) || strings.HasPrefix(e.text, "apogee: config") {
				out = append(out, e.text)
			}
		}
		return out
	}

	m = step(t, m, configChangedMsg{alive: true})

	want := append([]string{configWatchAppliedNote + "ui.spinner"}, notices...)
	if got := notes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("notes = %q, want %q — the applied line first, then one line per notice, verbatim", got, want)
	}

	edit.applied, edit.notices = nil, nil
	m = step(t, m, configChangedMsg{alive: true})

	if got := notes(); !reflect.DeepEqual(got, want) {
		t.Errorf("notes = %q, want the first report's three: a re-read with nothing new adds no line", got)
	}
}

// The editor's exit is the round trip's other trigger, and a notice earned there lands the same way:
// in the transcript, not on the row the edit was launched from, since an unknown key has no row.
func TestSettingsEditExitPostsTheLoaderNotices(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	notice := `apogee: config /home/x/.apogee/config.yaml: unknown key "servrs" at line 2 is ignored`
	edit := &externalEditLog{argv: []string{"vi", "/tmp/config.yaml"}, notices: []string{notice}}
	m := externalEditModel(t, rows, &settingsWriteLog{}, edit)

	m = step(t, m, settingsEditedMsg{path: "servers"})

	var got []string
	for _, e := range m.transcript.entries {
		if strings.HasPrefix(e.text, "apogee: config") {
			got = append(got, e.text)
		}
	}
	if want := []string{notice}; !reflect.DeepEqual(got, want) {
		t.Errorf("notes = %q, want %q — the editor's exit says what the loader noticed", got, want)
	}
	if m.settings.failure.msg != "" {
		t.Errorf("failure slot = %q, want empty: a notice is news, not a refusal", m.settings.failure.msg)
	}
}

// The journal keeps one entry per key, so the LAST source wins the marker: a human who edits in the
// pane a key a save on disk had moved gets the row back to ` *`. Nothing but the marker changes —
// the value is the one that was written either way.
func TestConfigWatchMarkerYieldsToALaterInPaneEdit(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		{Path: "ui.spinner", Section: "Presentation", Kind: SettingString, Value: "dots", Editable: true},
	}
	edit := &externalEditLog{applied: []AppliedSetting{{Path: "ui.spinner", Value: "line"}}}
	m := configWatchModel(t, rows, &settingsWriteLog{}, edit)

	m = step(t, m, configChangedMsg{alive: true})
	if got, want := m.settingsValueCell(rows[0]), "line"+settingsWatchMarker; got != want {
		t.Fatalf("cell after the save = %q, want %q", got, want)
	}

	m, _ = m.settingsApplied(rows[0], settingEdit{path: "ui.spinner", value: "arc"})

	if got, want := m.settingsValueCell(rows[0]), "arc"+settingsEditMarker; got != want {
		t.Errorf("cell after the in-pane edit = %q, want %q — this surface wrote it last", got, want)
	}
}

// appliedNotes is every transcript line the landed-re-read notice left, in order.
func appliedNotes(m Model) []string {
	var out []string
	for _, e := range m.transcript.entries {
		if strings.HasPrefix(e.text, configWatchAppliedNote) {
			out = append(out, e.text)
		}
	}
	return out
}

// One wait at a time, and the chain is the fold's: every landed report opens the next wait, so a
// second save is seen — and a watch that ENDED opens nothing, because there is nothing left to wait
// for and a chain re-armed over a closed watch would spin.
func TestConfigWatchReArmsUntilTheWatchEnds(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	edit := &externalEditLog{}
	m := configWatchModel(t, rows, &settingsWriteLog{}, edit)

	next, cmd := stepCmd(t, m, configChangedMsg{alive: true})
	m = next
	if _, ok := cmdMsg(cmd).(configChangedMsg); !ok {
		t.Fatalf("a landed report yielded %T, want the next wait on the same chain", cmdMsg(cmd))
	}

	_, cmd = stepCmd(t, m, configChangedMsg{alive: false})
	if cmd != nil {
		t.Errorf("the ended watch re-armed %T; nothing will ever report again", cmdMsg(cmd))
	}
	if edit.reloads != 1 {
		t.Errorf("reloads = %d, want only the live report's one: an ended watch says nothing about the file",
			edit.reloads)
	}
}

// The last-good rule (ADR 0041 decision 7): a file that does not parse applies nothing and is silent
// about it until it has failed three saves running — a watcher will inevitably read a file somebody
// is halfway through writing. Then it says so ONCE, however many more failures follow, and the file
// parsing again is what re-arms the sentence.
func TestConfigWatchNotesAFileThatKeepsFailingToParseExactlyOnce(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	log := &settingsWriteLog{}
	edit := &externalEditLog{reloadErr: errors.New("parse config: line 4")}
	m := configWatchModel(t, rows, log, edit)
	notes := func() []string {
		var out []string
		for _, e := range m.transcript.entries {
			if strings.Contains(e.text, "has not parsed") {
				out = append(out, e.text)
			}
		}
		return out
	}

	m = step(t, m, configChangedMsg{alive: true})
	m = step(t, m, configChangedMsg{alive: true})
	if got := notes(); len(got) != 0 {
		t.Fatalf("notes after two failures = %v, want silence: a save caught mid-write is ordinary", got)
	}

	m = step(t, m, configChangedMsg{alive: true})
	if got := notes(); len(got) != 1 || !strings.Contains(got[0], "parse config: line 4") {
		t.Fatalf("notes after three failures = %v, want one carrying the reload's own reason", got)
	}
	m = step(t, m, configChangedMsg{alive: true})
	if got := notes(); len(got) != 1 {
		t.Fatalf("notes after four failures = %v, want the one: a note per save is an error scrolling past", got)
	}
	if len(m.settingEdits) != 0 || len(log.applies) != 0 {
		t.Errorf("an unreadable file journaled %+v and applied %+v; the last good config stands",
			m.settingEdits, log.applies)
	}

	// The file parses again, and the next run of failures is news once more.
	edit.reloadErr = nil
	m = step(t, m, configChangedMsg{alive: true})
	edit.reloadErr = errors.New("parse config: line 9")
	for range configWatchStallReports {
		m = step(t, m, configChangedMsg{alive: true})
	}
	if got := notes(); len(got) != 2 {
		t.Errorf("notes = %v, want a second one: the file parsed in between, so the count started over", got)
	}
}

// A Driver that wired no watcher is a Driver whose config file is never re-read on its own — and
// nothing about the session changes for it (ADR 0031's nil-seam degrade).
func TestConfigWatchIsNotArmedWithoutTheSeam(t *testing.T) {
	t.Parallel()
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows: func() []SettingRow { return []SettingRow{settingsStructuredRow()} },
	}
	m := newTestModelEng(t, &fakeEngine{}, opts)

	if cmd := m.awaitConfigChange(); cmd != nil {
		t.Errorf("an unwired watcher armed %T", cmdMsg(cmd))
	}
}

// ----------------------------------------------------------------------------
// The colour-scheme row: a dynamic vocabulary and a live apply (ADR 0040)
// ----------------------------------------------------------------------------

// settingsSchemeRow is the `ui.color-scheme:` row as the registry describes it
// (internal/config/registry.go): an enum to the pane, because picking a scheme is picking a value from a
// list — but with EnumValues deliberately empty, because what may be picked is whatever the schemes
// folder holds right now and no static table can name it (settingsVocabulary).
func settingsSchemeRow() SettingRow {
	return SettingRow{
		Path: "ui.color-scheme", Section: "Interface", Kind: SettingEnum, Value: "dark", Default: "dark",
		Editable: true,
		Desc:     "Palette the screen is drawn in; ~/.apogee/schemes/<name>.yaml shadows a built-in.",
	}
}

// stubScheme is a palette whose every role carries value, so a theme built from it is recognisable
// by sampling any one of them — the fixture a live switch is proved BY (a scheme that shared a tone
// with the default could not tell an applied switch from an ignored one).
func stubScheme(value string) scheme.Scheme {
	s := scheme.Default()
	s.Error, s.Surface, s.UserText = value, value, value
	return s
}

// settingsSchemeModel is the pane OPEN over that one row with both colour-scheme seams wired: the
// list the picker offers and the resolve behind an answer to it. The three settings seams are wired
// too, so a test can watch the write and the apply on the same keypress.
func settingsSchemeModel(t *testing.T, log *settingsWriteLog, list []string,
	resolve func(string) (scheme.Scheme, []string)) Model {
	t.Helper()
	rows := []SettingRow{settingsSchemeRow()}
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return rows },
		write: log.write, reset: log.reset, apply: log.apply,
	}
	opts.Schemes = fakeSchemeHost{list: func() []string { return list }, resolve: resolve}
	return openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))
}

// ⏎ on the colour-scheme row opens the same sub-list an enum opens, over the schemes the SESSION
// discovered rather than over a vocabulary the row carried: the built-ins plus every file in the
// human's schemes folder, which is a list that changes while the program runs and therefore cannot
// come from the registry (ADR 0040 design call 6). The scheme in force wears "(current)".
func TestSettingsPaneOffersTheSchemesTheSessionDiscovers(t *testing.T) {
	t.Parallel()
	m := settingsSchemeModel(t, &settingsWriteLog{}, []string{"dark", "light", "mine"},
		func(string) (scheme.Scheme, []string) { return scheme.Default(), nil })

	opened := step(t, m, keyEnter())

	if opened.settings.kind != settingsEnumList {
		t.Fatalf("pane = %+v, want the value sub-list open", opened.settings)
	}
	pane := strip(opened.renderSettings())
	for _, want := range []string{"ui.color-scheme", "dark", "light", "mine", "(current)"} {
		if !strings.Contains(pane, want) {
			t.Errorf("the sub-list does not show %q:\n%s", want, pane)
		}
	}
	// The sub-list opens ON the scheme the key holds, which is what makes ⏎⏎ a confirmation.
	if opened.settings.sub.selected != 0 {
		t.Errorf("sub = %d, want 0 — the highlight opens on the current scheme", opened.settings.sub.selected)
	}
}

// An unwired [SchemeHost.List] leaves the row with nothing to offer, and a sub-list over an
// empty vocabulary is a pane asking a question with no answers: ⏎ opens nothing at all, the same
// degrade a `servers:` block that names nothing takes.
func TestSettingsPaneSchemeRowOpensNothingWithoutADiscoverySeam(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsSchemeRow()}
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows: func() []SettingRow { return rows },
	}
	m := openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))

	if opened := step(t, m, keyEnter()); opened.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the key list still — an empty vocabulary opens no question", opened.settings)
	}
}

// The live apply itself, and the whole of what ADR 0040's picker promises: the chosen scheme is
// persisted, RESOLVED again from the seam (so an edited file lands without a restart), and every
// style is rebuilt from what came back — with the memoised block paints thrown away, because each of
// them is in the palette that just stopped being the one on screen (paintcache.go), and a
// tea.ClearScreen asked for, because the terminal still holds the old one outside the frame.
func TestSettingsPaneAppliesAColorSchemeLive(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	var asked []string
	m := settingsSchemeModel(t, log, []string{"dark", "light"}, func(name string) (scheme.Scheme, []string) {
		asked = append(asked, name)
		return stubScheme("#123456"), nil
	})
	if m.transcript.paints == nil {
		t.Fatal("the test model has no paint cache; the invalidation below would prove nothing")
	}
	m.transcript.paints.store(0, paintKey{width: 40}, blockPaint{})

	// Open the sub-list, walk to the second scheme, commit it.
	switched, cmd := stepCmd(t, step(t, step(t, m, keyEnter()), keyDown()), keyEnter())

	if want := []settingEdit{{path: "ui.color-scheme", value: "light"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v", log.writes, want)
	}
	if !reflect.DeepEqual(asked, []string{"light"}) {
		t.Fatalf("the resolver was asked for %v, want exactly the chosen scheme", asked)
	}
	if got := hexOf(switched.th.errorFg); got != "#123456" {
		t.Errorf("the model's error tone = %s; want the switched scheme's #123456 — the theme did not move", got)
	}
	if got := hexOf(switched.th.errorText.GetForeground()); got != "#123456" {
		t.Errorf("errorText fg = %s; want #123456 — the STYLES were not rebuilt", got)
	}
	if n := len(switched.transcript.paints.rows); n != 0 {
		t.Errorf("the paint cache still holds %d block(s) painted in the previous palette", n)
	}
	if got, want := cmdMsg(cmd), tea.ClearScreen(); !reflect.DeepEqual(got, want) {
		t.Errorf("the switch produced %#v, want tea.ClearScreen's Msg %#v", got, want)
	}
	// A renderer-owned key never leaves the renderer, colour scheme included.
	if len(log.applies) != 0 {
		t.Errorf("applies = %+v, want none — the scheme is applied inside the pane", log.applies)
	}
	// And the Options carry the scheme now in force, so a report can name it.
	if switched.opts.UI.ColorScheme != "light" {
		t.Errorf("UI.ColorScheme = %q, want %q", switched.opts.UI.ColorScheme, "light")
	}
}

// The width authority rides on the theme (theme.go, ADR 0030), so the one live rebuild of a theme
// is the one place it can be lost: applyColorScheme rebuilds for a new PALETTE while the painter
// stays exactly where it was, and a fresh theme starts at the painter's own WcWidth. The switch
// therefore carries the measure across — in both directions, since a carry-over that invented a
// move would be the same defect mirrored.
func TestSettingsPaneKeepsTheWidthAuthorityAcrossASchemeSwitch(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		reported bool
		want     ansi.Method
	}{
		{name: "the terminal confirmed Unicode core", reported: true, want: ansi.GraphemeWidth},
		{name: "the terminal said nothing about mode 2027", reported: false, want: ansi.WcWidth},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := settingsSchemeModel(t, &settingsWriteLog{}, []string{"dark", "light"},
				func(string) (scheme.Scheme, []string) { return stubScheme("#123456"), nil })
			if tt.reported {
				m = step(t, m, tea.ModeReportMsg{Mode: ansi.ModeUnicodeCore, Value: ansi.ModeSet})
			}
			if got := m.th.measure.Method(); got != tt.want {
				t.Fatalf("before the switch the model measures with %v, want %v", got, tt.want)
			}

			// Open the sub-list, walk to the second scheme, commit it.
			switched := step(t, step(t, step(t, m, keyEnter()), keyDown()), keyEnter())

			if got := hexOf(switched.th.errorFg); got != "#123456" {
				t.Fatalf("the model's error tone = %s, want the switched scheme's #123456 — the theme "+
					"was not rebuilt at all, so what the measure did across it proves nothing", got)
			}
			if got := switched.th.measure.Method(); got != tt.want {
				t.Errorf("after the switch the model measures with %v, want %v — the theme rebuild "+
					"moved the width authority, and only the terminal may move it", got, tt.want)
			}
		})
	}
}

// The forgiving load has a voice (ADR 0040 design call 11): a switch that resolved with complaints
// still lands — the palette that comes back is always usable — and each complaint becomes one
// EPHEMERAL transcript note, while the row the human is looking at says how many there were. The
// pane is drawn over that transcript, so without the row's own sentence they would answer the
// picker and see nothing at all.
func TestSettingsPaneNotesWhatALiveSchemeSwitchWarnedAbout(t *testing.T) {
	t.Parallel()
	const first = `color-scheme "mine.yaml": key "error": bad hex "#zz0000" — using default`
	const second = `color-scheme "mine.yaml": unknown key "backdrop" — ignored`
	rows := []SettingRow{settingsSchemeRow()}
	m := settingsSchemeModel(t, &settingsWriteLog{}, []string{"dark", "mine"},
		func(string) (scheme.Scheme, []string) { return stubScheme("#654321"), []string{first, second} })

	switched := step(t, step(t, step(t, m, keyEnter()), keyDown()), keyEnter())

	for _, want := range []string{first, second} {
		if !hasEntry(switched, entryNote, want) {
			t.Errorf("no note carries %q; entries = %+v", want, switched.transcript.entries)
		}
	}
	for _, e := range switched.transcript.entries {
		if e.kind == entryNote && e.text == first && !e.ephemeral {
			t.Error("the switch's warning is persisted; it is re-derived at every resolve")
		}
	}
	if got := switched.settingsNote(rows[0]); !strings.Contains(got, "applied with 2 warnings") {
		t.Errorf("row note = %q, want it to count the warnings the switch collected", got)
	}
	// The switch still LANDED: a warning is not a refusal.
	if got := hexOf(switched.th.errorFg); got != "#654321" {
		t.Errorf("the model's error tone = %s; want the switched scheme's #654321", got)
	}
}

// Without a resolver there is nothing to switch WITH, and the honest sentence is the one the row
// gives every apply that could not happen: the key is in the file, so the next start is drawn in it.
// The write is not unwound (ADR 0037 decision 1).
func TestSettingsPaneSaysASchemeSwitchNeedsAResolver(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsSchemeRow()}
	log := &settingsWriteLog{}
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return rows },
		write: log.write, reset: log.reset, apply: log.apply,
	}
	opts.Schemes = fakeSchemeHost{list: func() []string { return []string{"dark", "light"} }} // no resolve
	m := openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))

	switched := step(t, step(t, step(t, m, keyEnter()), keyDown()), keyEnter())

	if want := []settingEdit{{path: "ui.color-scheme", value: "light"}}; !reflect.DeepEqual(log.writes, want) {
		t.Fatalf("writes = %+v, want %+v — a failed apply does not unwind the write", log.writes, want)
	}
	if got := switched.settingsNote(rows[0]); !strings.Contains(got, settingsApplyFailedNote) {
		t.Errorf("note = %q, want the saved-but-not-applied sentence", got)
	}
}

// Every second step is one row of the table and the key list is none: a kind added without a row
// would be routed as the key list's own keys — swallowed, never answered — with nothing to say so.
// The two arms every step must carry are the ones settingsKey cannot route without.
func TestSettingsStepsCoverEveryKind(t *testing.T) {
	t.Parallel()
	for kind := settingsKeyList + 1; kind <= settingsSaveTarget; kind++ {
		step, ok := settingsSteps[kind]
		if !ok {
			t.Errorf("kind %d has no row in settingsSteps", kind)
			continue
		}
		if step.target == nil || step.key == nil {
			t.Errorf("kind %d's row lacks a target or a key arm", kind)
		}
	}
	if _, ok := settingsSteps[settingsKeyList]; ok {
		t.Error("the key list has a row in settingsSteps; it is the pane's own screen, not a step")
	}
	if n := len(settingsSteps); n != int(settingsSaveTarget) {
		t.Errorf("settingsSteps has %d rows, want one per second step (%d)", n, settingsSaveTarget)
	}
}

// The two steps that REPLACE the key list paint through their own arm of the table, and the two that
// substitute one row of it carry none: renderSettings asks the table which, and the mouse reads the
// same column as "no pointer names a key row here" (settingsPaint). A step whose row is gone from
// under it paints the key list it fell back to rather than a menu about nothing.
func TestSettingsStepsPaintThroughTheTable(t *testing.T) {
	t.Parallel()
	own := map[settingsKind]bool{
		settingsEnumList: true, settingsTextEditor: true,
		settingsValueBuffer: false, settingsResetArmed: false, settingsSaveTarget: false,
	}
	for kind, want := range own {
		if got := settingsSteps[kind].paint != nil; got != want {
			t.Errorf("kind %d carries a paint arm = %v, want %v", kind, got, want)
		}
	}

	rows := []SettingRow{settingsEnumRow()}
	live := rows // what the host answers; swapped under the open step below
	opts := testOpts
	opts.Settings = fakeSettingsHost{rows: func() []SettingRow { return live }}
	opened := step(t, openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts)), keyEnter())
	if opened.settings.kind != settingsEnumList {
		t.Fatalf("pane = %+v, want the sub-list open", opened.settings)
	}

	if got, want := opened.renderSettings(), opened.renderSettingsEnum(rows[0]); got != want {
		t.Errorf("renderSettings under the enum step is not the step's own painter:\n%s", strip(got))
	}
	if _, ok := opened.settingsPaint(); ok {
		t.Error("settingsPaint answers under a step that paints for itself; no pointer names a key row there")
	}

	// The row under the step turns into one the step cannot hold: the painter and the pointer both
	// fall back to the key list on the same predicate the router does.
	live = []SettingRow{{Path: rows[0].Path, Section: rows[0].Section, Kind: SettingString, Editable: true}}
	if got := strip(opened.renderSettings()); !strings.Contains(got, settingsHint) {
		t.Errorf("a step whose row is gone does not paint the key list it fell back to:\n%s", got)
	}
	if _, ok := opened.settingsPaint(); !ok {
		t.Error("settingsPaint answers nothing while the key list is what is on the screen")
	}
}

// A drag-selection in either /settings field is cut by Backspace and by Del, exactly as in the prompt
// box (TestSelectionDeleteKeys): the whole span goes and the caret is seated where it began. The one-line
// buffer and the multi-line prose are both asked, because the two steps route their keys separately
// (settingsBufferKey, settingsTextKey) and the carve-out stands ahead of both.
func TestSettingsFieldSelectionDeleteKeys(t *testing.T) {
	t.Parallel()
	buffer := func(t *testing.T) Model {
		m, _ := settingsEditModel(t, []SettingRow{settingsStringRow()}, &settingsWriteLog{})
		return step(t, m, keyEnter())
	}
	prose := func(t *testing.T) Model { return settingsTextEditModel(t, "You are apogee.\nWork step by step.") }
	cases := []struct {
		name     string
		open     func(t *testing.T) Model
		from, to string // the runs the drag starts on and ends on
		key      tea.KeyPressMsg
		want     string
		wantOff  int
	}{
		{"buffer backspace", buffer, "http://box:1111", "://box", tea.KeyPressMsg{Code: tea.KeyBackspace}, "://box:1111", 0},
		{"buffer delete", buffer, "http://box:1111", "://box", tea.KeyPressMsg{Code: tea.KeyDelete}, "://box:1111", 0},
		{"prose backspace", prose, "Work step", "step by", tea.KeyPressMsg{Code: tea.KeyBackspace}, "You are apogee.\nstep by step.", 16},
		{"prose delete", prose, "Work step", "step by", tea.KeyPressMsg{Code: tea.KeyDelete}, "You are apogee.\nstep by step.", 16},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := c.open(t)
			x, y := frameCell(t, m, c.from)
			m = step(t, m, leftClick(x, y))
			head, headY := frameCell(t, m, c.to)
			m = step(t, m, leftDrag(head, headY))
			m = step(t, m, leftRelease(head, headY))
			if !m.settings.sel.nonEmpty() {
				t.Fatalf("the drag armed no selection to delete: %+v", m.settings.sel)
			}

			m = step(t, m, c.key)

			if got := m.settings.editor.value(); got != c.want {
				t.Fatalf("field = %q, want %q — the selected span gone", got, c.want)
			}
			if got := m.settings.editor.caretRune(); got != c.wantOff {
				t.Errorf("caret at rune %d, want %d — the span's start", got, c.wantOff)
			}
			if m.settings.sel.active {
				t.Errorf("the selection outlived the text it named: %+v", m.settings.sel)
			}
		})
	}
}

// With nothing selected, Backspace and Del in a /settings field keep their caret meanings — one rune
// before or after it — and a bare click, which leaves a COLLAPSED span, is among the "nothing
// selected" cases: a caret, not a selection.
func TestSettingsFieldWithoutSelectionDeletesOneRune(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		key  tea.KeyPressMsg
		want string
	}{
		{"backspace", tea.KeyPressMsg{Code: tea.KeyBackspace}, "http://box:111"},
		{"delete", tea.KeyPressMsg{Code: tea.KeyDelete}, "ttp://box:1111"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m, _ := settingsEditModel(t, []SettingRow{settingsStringRow()}, &settingsWriteLog{})
			m = step(t, m, keyEnter())
			if c.key.Code == tea.KeyDelete {
				// Del takes the rune AFTER the caret, so seat it on the first one with a bare click.
				x, y := frameCell(t, m, "http://box:1111")
				m = step(t, m, leftClick(x, y))
				m = step(t, m, leftRelease(x, y))
			}

			m = step(t, m, c.key)

			if got := m.settings.editor.value(); got != c.want {
				t.Fatalf("field = %q, want %q — one rune deleted", got, c.want)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The save target — global or this project (ADR 0096 §6)
// ----------------------------------------------------------------------------

// settingsProjectBoolRow is a project-capable bool row — `use-project-skills:` as the binary hands it
// over in a session with a Project config to write — supplied by source.
func settingsProjectBoolRow(source SettingSource) SettingRow {
	return SettingRow{
		Path: "use-project-skills", Section: "Tools & skills", Kind: SettingBool, Value: "true",
		Default: "true", Source: source, Editable: true, ProjectCapable: true,
		Desc: "Discover skills from the workspace's bare skills/ folder as well as the libraries.",

		// The binary's precedence answer for this row: a project value outranks the global file.
		OutranksGlobal: source == SettingFromProject,
	}
}

// A commit on a project-capable key asks which file it lands in before anything is written: the
// question opens on the file that supplies the key now, the chosen file is the one written, and the
// row reports `project` from then on — the journal's answer over the boot resolution's.
func TestSettingsPaneSavesAProjectCapableKeyToThisProject(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, []SettingRow{settingsProjectBoolRow(SettingFromGlobal)}, log)

	m = step(t, m, keyEnter())
	asking := strip(m.renderSettings())
	m = step(t, step(t, m, keyRight()), keyEnter())

	if !strings.Contains(asking, "Save to: [global] / this project") {
		t.Errorf("the commit did not ask which file, opening on global:\n%s", asking)
	}
	want := []settingEdit{{path: "use-project-skills", value: "false", target: SettingTargetProject}}
	if !reflect.DeepEqual(log.targeted, want) || len(log.writes) != 0 {
		t.Fatalf("targeted = %+v, writes = %+v; want only %+v", log.targeted, log.writes, want)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "false *") || !strings.Contains(pane, "(project)") {
		t.Errorf("the saved row does not report its new value from the project:\n%s", pane)
	}
	if m.settings.kind != settingsKeyList {
		t.Errorf("pane kind = %v after the save; want the key list", m.settings.kind)
	}
}

// A key only the global file may state is written there exactly as before: no question, no
// targeted save.
func TestSettingsPaneGlobalOnlyKeyOffersNoSaveTarget(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, []SettingRow{settingsBoolRow()}, log)

	m = step(t, m, keyEnter())

	if want := []settingEdit{{path: "auto-title", value: "false"}}; !reflect.DeepEqual(log.writes, want) {
		t.Errorf("writes = %+v, want %+v", log.writes, want)
	}
	if len(log.targeted) != 0 || strings.Contains(strip(m.renderSettings()), settingsTargetLead) {
		t.Errorf("a global-only key was offered a save target (targeted %+v)", log.targeted)
	}
}

// The pane applies what the FILES now say, not what was typed: a tighten-only list saved to the
// project is the union with the global entries, so a global `tools.disabled: [terminal]` with
// `[web_fetch]` saved to the project keeps terminal disabled in the running session.
func TestSettingsPaneProjectSaveAppliesTheLayeredValue(t *testing.T) {
	t.Parallel()
	row := SettingRow{
		Path: "tools.disabled", Section: "Tools & skills", Kind: SettingString, Value: "[terminal]",
		Source: SettingFromGlobal, Editable: true, ProjectCapable: true, Desc: "Tools switched off.",
	}
	log := &settingsWriteLog{layered: func(settingEdit) SettingOutcome {
		return SettingOutcome{Value: "[terminal, web_fetch]", Source: SettingFromProject}
	}}
	m, _ := settingsEditModel(t, []SettingRow{row}, log)

	m = step(t, m, keyEnter())
	for range len(row.Value) {
		m = step(t, m, keyBackspace())
	}
	m = step(t, typeSetting(t, m, "[web_fetch]"), keyEnter())
	m = step(t, step(t, m, keyRight()), keyEnter())

	if want := []settingEdit{{path: "tools.disabled", value: "[web_fetch]", target: SettingTargetProject}}; !reflect.DeepEqual(log.targeted, want) {
		t.Fatalf("targeted = %+v, want %+v", log.targeted, want)
	}
	if want := []settingEdit{{path: "tools.disabled", value: "[terminal, web_fetch]"}}; !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want the layered %+v — terminal must stay disabled", log.applies, want)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "[terminal, web_fetch] *") {
		t.Errorf("the row does not show the layered value:\n%s", pane)
	}
}

// Resetting a row the project supplies removes the project's line and applies what the files then
// say — the global value it uncovered, not the default — with the row now reporting `global`.
func TestSettingsPaneProjectResetAppliesTheLayeredValue(t *testing.T) {
	t.Parallel()
	row := settingsProjectBoolRow(SettingFromProject)
	row.Value = "false"
	log := &settingsWriteLog{layered: func(settingEdit) SettingOutcome {
		return SettingOutcome{Value: "false", Source: SettingFromGlobal}
	}}
	m, _ := settingsEditModel(t, []SettingRow{row}, log)

	m = step(t, step(t, m, keyBackspace()), keyEnter())
	asking := strip(m.renderSettings())
	m = step(t, m, keyEnter())

	if !strings.Contains(asking, "Reset in: global / [this project]") {
		t.Errorf("the reset did not ask which file, opening on the project:\n%s", asking)
	}
	if want := []settingEdit{{path: "use-project-skills", reset: true, target: SettingTargetProject}}; !reflect.DeepEqual(log.targeted, want) {
		t.Fatalf("targeted = %+v, want %+v", log.targeted, want)
	}
	if want := []settingEdit{{path: "use-project-skills", value: "false"}}; !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want the global value %+v", log.applies, want)
	}
	if pane := strip(m.renderSettings()); !strings.Contains(pane, "false *") || !strings.Contains(pane, "(global)") {
		t.Errorf("the reset row does not report the global value it fell back to:\n%s", pane)
	}
}

// A global save under a value the project sets changes nothing in force, and the row says why.
func TestSettingsPaneGlobalSaveUnderAProjectValueNotesTheProjectOutranksIt(t *testing.T) {
	t.Parallel()
	log := &settingsWriteLog{layered: func(settingEdit) SettingOutcome {
		return SettingOutcome{Value: "true", Source: SettingFromProject, Outranked: true}
	}}
	m, _ := settingsEditModel(t, []SettingRow{settingsProjectBoolRow(SettingFromProject)}, log)

	m = step(t, step(t, step(t, m, keyEnter()), keyLeft()), keyEnter())

	if want := []settingEdit{{path: "use-project-skills", value: "false", target: SettingTargetGlobal}}; !reflect.DeepEqual(log.targeted, want) {
		t.Fatalf("targeted = %+v, want %+v", log.targeted, want)
	}
	if want := []settingEdit{{path: "use-project-skills", value: "true"}}; !reflect.DeepEqual(log.applies, want) {
		t.Errorf("applies = %+v, want the project's value %+v still in force", log.applies, want)
	}
	if got, want := m.settingsNote(settingsProjectBoolRow(SettingFromProject)), "· "+settingsProjectOutranksNote; got != want {
		t.Errorf("note = %q, want %q", got, want)
	}
}

// esc on the question goes back to where the commit came from with nothing written — the buffer
// still holding what was typed — and a refused save does the same, with the reason on the row.
func TestSettingsPaneSaveTargetCancelAndRefusalReturnToTheBuffer(t *testing.T) {
	t.Parallel()
	row := SettingRow{
		Path: "context-files.names", Section: "System prompt", Kind: SettingString, Value: "",
		Source: SettingFromDefault, Editable: true, ProjectCapable: true, Desc: "Context files.",
	}
	log := &settingsWriteLog{}
	m, _ := settingsEditModel(t, []SettingRow{row}, log)
	m = step(t, typeSetting(t, step(t, m, keyEnter()), "CLAUDE.md"), keyEnter())

	cancelled := step(t, m, keyEsc())
	log.err = errors.New("read-only config home")
	refused := step(t, m, keyEnter())

	for name, got := range map[string]Model{"cancelled": cancelled, "refused": refused} {
		if got.settings.kind != settingsValueBuffer || got.settings.editor.value() != "CLAUDE.md" {
			t.Errorf("%s: kind %v buffer %q; want the buffer back holding the typed value",
				name, got.settings.kind, got.settings.editor.value())
		}
	}
	if len(log.targeted) != 0 {
		t.Errorf("targeted = %+v, want nothing written", log.targeted)
	}
	if note := refused.settingsNote(row); !strings.Contains(note, "read-only config home") {
		t.Errorf("refused note = %q, want the reason", note)
	}
}

// ----------------------------------------------------------------------------
// The Allow rules section (ADR 0096 §4)
// ----------------------------------------------------------------------------

// settingsRuleRow is one Allow rule's row as the binary hands it over (cmd/apogee/settingsrows.go):
// under the section, its state as the value, its layer as the source mark.
func settingsRuleRow(text string, layer domain.AllowRuleLayer, state SettingRuleState) SettingRow {
	source := SettingFromProject
	if layer == domain.AllowRuleGlobal {
		source = SettingFromGlobal
	}
	return SettingRow{
		Path: "terminal: " + text, Section: "Allow rules", Kind: SettingRule, Value: string(state),
		Source: source, Editable: true, Desc: "Commands starting with `" + text + "` run without asking.",
		Rule:      domain.AllowRule{Kind: domain.AllowRuleTerminal, Text: text, Layer: layer},
		RuleState: state,
	}
}

// settingsRuleModel is a model with the pane OPEN over *rows — re-read on every paint, as the
// binary's rows are — with the settings seams wired to log and the config host to host.
func settingsRuleModel(t *testing.T, rows *[]SettingRow, host fakeConfigHost, log *settingsWriteLog) Model {
	t.Helper()
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return *rows },
		write: log.write, reset: log.reset, apply: log.apply,
		saveTo: log.saveTo, resetIn: log.resetIn,
	}
	opts.Config = host
	return openSettingsPane(t, newTestModelEng(t, &fakeEngine{}, opts))
}

// The section lists every rule under its own header, each with the layer it came from and where it
// stands — in force as written, adopted, proposed or rejected.
func TestSettingsPaneListsAllowRulesWithLayerAndState(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		settingsBoolRow(),
		settingsRuleRow("make", domain.AllowRuleGlobal, SettingRuleLive),
		settingsRuleRow("go test", domain.AllowRuleProject, SettingRuleAdopted),
		settingsRuleRow("npm ci", domain.AllowRuleProject, SettingRuleProposed),
		settingsRuleRow("rm -rf", domain.AllowRuleProject, SettingRuleRejected),
	}
	m := settingsRuleModel(t, &rows, fakeConfigHost{}, &settingsWriteLog{})

	pane := strip(m.renderSettings())
	if !strings.Contains(pane, "Allow rules") {
		t.Fatalf("the pane has no Allow rules section:\n%s", pane)
	}
	for _, want := range []struct{ text, state, layer string }{
		{"make", "live", "(global)"},
		{"go test", "adopted", "(project)"},
		{"npm ci", "proposed", "(project)"},
		{"rm -rf", "rejected", "(project)"},
	} {
		line := ""
		for _, l := range strings.Split(pane, "\n") {
			if strings.Contains(l, "terminal: "+want.text) {
				line = l
			}
		}
		if !strings.Contains(line, want.state) || !strings.Contains(line, want.layer) {
			t.Errorf("the %q rule's row reads %q; want its state %q and its layer %q", want.text, line, want.state, want.layer)
		}
	}
}

// ⌫ then ⏎ on a rule's row removes the rule through the config host — never the settings host's
// reset, since no key's line is what goes — and the row leaves the section with it.
func TestSettingsPaneRuleRemovalRoutesToRemoveRuleNeverReset(t *testing.T) {
	t.Parallel()
	rule := settingsRuleRow("go test", domain.AllowRuleProject, SettingRuleAdopted)
	rows := []SettingRow{settingsBoolRow(), rule}
	var removed []domain.AllowRule
	host := fakeConfigHost{removeRule: func(r domain.AllowRule) error {
		removed = append(removed, r)
		rows = rows[:1] // the live holder, settled: the rule is gone from the rules in force
		return nil
	}}
	log := &settingsWriteLog{}
	m := settingsRuleModel(t, &rows, host, log)

	m = step(t, m, keyDown())
	if got := m.settingsPaneHint(m.settingRows()); got != settingsRuleInForceHint {
		t.Errorf("the legend on an adopted rule = %q, want %q", got, settingsRuleInForceHint)
	}
	armed := step(t, m, keyBackspace())
	if armed.settings.kind != settingsResetArmed {
		t.Fatalf("pane = %+v, want the removal armed", armed.settings)
	}
	if pane := strip(armed.renderSettings()); !strings.Contains(pane, settingsRuleRemoveArmHint) {
		t.Errorf("the armed removal's legend is not the removal's:\n%s", pane)
	}
	if len(removed) != 0 {
		t.Fatalf("arming removed %+v; arming is not the act", removed)
	}

	confirmed := step(t, armed, keyEnter())

	if want := []domain.AllowRule{rule.Rule}; !reflect.DeepEqual(removed, want) {
		t.Fatalf("RemoveRule calls = %+v, want %+v", removed, want)
	}
	if len(log.resets) != 0 || len(log.targeted) != 0 {
		t.Errorf("the removal reached the settings host's reset: resets %+v, targeted %+v", log.resets, log.targeted)
	}
	if pane := strip(confirmed.renderSettings()); strings.Contains(pane, "terminal: go test") {
		t.Errorf("the removed rule is still listed:\n%s", pane)
	}
}

// A built-in rule's row (ADR 0115) is in force already and in no file: ⏎, ⌫ and ⌦ on it arm and
// reach nothing — no adoption, no rejection, no removal, no reset — and its legend offers neither
// "⏎ adopt" nor "⌫ remove".
func TestSettingRuleBuiltInArmsNothing(t *testing.T) {
	t.Parallel()
	builtIn := SettingRow{
		Path: "built-in rule `git fetch`", Section: "Allow rules", Kind: SettingRule,
		Value: string(SettingRuleBuiltIn), Source: SettingFromDefault,
		EditPointer: "switch with builtin-allow-rules", Desc: "A rule apogee ships.",
		Rule:      domain.BuiltInAllowRules()[0],
		RuleState: SettingRuleBuiltIn,
	}
	rows := []SettingRow{settingsBoolRow(), builtIn}
	var calls []string
	host := fakeConfigHost{
		adoptRules:  func([]domain.Proposal) error { calls = append(calls, "adopt"); return nil },
		rejectRules: func([]domain.Proposal) error { calls = append(calls, "reject"); return nil },
		removeRule:  func(domain.AllowRule) error { calls = append(calls, "remove"); return nil },
	}
	log := &settingsWriteLog{}
	m := step(t, settingsRuleModel(t, &rows, host, log), keyDown())

	hint := m.settingsPaneHint(m.settingRows())
	if hint != settingsRuleBuiltInHint || strings.Contains(hint, "⌫ remove") || strings.Contains(hint, "⏎ adopt") {
		t.Errorf("the legend on a built-in rule = %q, want %q", hint, settingsRuleBuiltInHint)
	}
	if m.settingsResettable(builtIn) {
		t.Error("a built-in rule's row is resettable; it is in no file")
	}
	for _, key := range []tea.KeyPressMsg{keyEnter(), keyBackspace(), keyDelete()} {
		after := step(t, m, key)
		if after.settings.kind != settingsKeyList {
			t.Errorf("%q on the built-in row left the pane at %v, want the key list", key.String(), after.settings.kind)
		}
		if confirmed := step(t, after, keyEnter()); confirmed.settings.kind != settingsKeyList {
			t.Errorf("%q then ⏎ on the built-in row left the pane at %v", key.String(), confirmed.settings.kind)
		}
	}
	removed, _ := m.settingsRemoveRule(builtIn)
	if removed.(Model).settings.failure != (settingFailure{}) {
		t.Errorf("a removal on the built-in row reported %+v, want nothing", removed.(Model).settings.failure)
	}
	if len(calls) != 0 || len(log.resets) != 0 || len(log.targeted) != 0 || len(log.writes) != 0 {
		t.Errorf("the built-in row reached a host: config %v, resets %+v, targeted %+v, writes %+v",
			calls, log.resets, log.targeted, log.writes)
	}
}

// A removal the host refuses leaves the rule listed and says why on its row.
func TestSettingsPaneRuleRemovalRefusedStaysOnTheRow(t *testing.T) {
	t.Parallel()
	rule := settingsRuleRow("make", domain.AllowRuleGlobal, SettingRuleLive)
	rows := []SettingRow{rule}
	host := fakeConfigHost{removeRule: func(domain.AllowRule) error { return errors.New("read-only config home") }}
	m := settingsRuleModel(t, &rows, host, &settingsWriteLog{})

	refused := pressSettings(t, m, keyBackspace(), keyEnter())

	if note := refused.settingsNote(rule); !strings.Contains(note, "read-only config home") {
		t.Errorf("refused note = %q, want the reason", note)
	}
}

// ⏎ adopts an inert project rule — proposed, or rejected earlier — through the config host, and does
// nothing on a rule already in force.
func TestSettingsPaneRuleEnterAdoptsOnlyAnInertRule(t *testing.T) {
	t.Parallel()
	proposed := settingsRuleRow("npm ci", domain.AllowRuleProject, SettingRuleProposed)
	rows := []SettingRow{
		settingsRuleRow("go test", domain.AllowRuleProject, SettingRuleAdopted),
		proposed,
		settingsRuleRow("rm -rf", domain.AllowRuleProject, SettingRuleRejected),
		settingsRuleRow("make", domain.AllowRuleGlobal, SettingRuleLive),
	}
	var adopted [][]domain.Proposal
	host := fakeConfigHost{adoptRules: func(r []domain.Proposal) error {
		adopted = append(adopted, r)
		return nil
	}}
	log := &settingsWriteLog{}
	m := settingsRuleModel(t, &rows, host, log)

	m = step(t, m, keyEnter()) // the adopted rule: nothing to adopt
	if len(adopted) != 0 {
		t.Fatalf("⏎ on an adopted rule adopted %+v", adopted)
	}
	m = step(t, m, keyDown())
	if got := m.settingsPaneHint(m.settingRows()); got != settingsRuleHint {
		t.Errorf("the legend on a proposed rule = %q, want %q", got, settingsRuleHint)
	}
	m = pressSettings(t, m, keyEnter(), keyDown(), keyEnter(), keyDown(), keyEnter())

	want := [][]domain.Proposal{{proposed.Rule.Proposal()}, {rows[2].Rule.Proposal()}}
	if !reflect.DeepEqual(adopted, want) {
		t.Errorf("AdoptRules calls = %+v, want %+v — the proposed and the rejected rule, not the live ones", adopted, want)
	}
	if len(log.writes) != 0 || len(log.applies) != 0 {
		t.Errorf("an adoption reached the settings host: writes %+v, applies %+v", log.writes, log.applies)
	}
	if m.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the key list — an adoption opens no step", m.settings)
	}
}

// ----------------------------------------------------------------------------
// The repo entries' rows (ADR 0104 §12)
// ----------------------------------------------------------------------------

// settingsProposalRow is one repo entry's row as the binary hands it over (cmd/apogee/settingsrows.go):
// under its key's section, its state as the value, tagged project, read-only with the project
// pointer, the Proposal riding along for the answer.
func settingsProposalRow(kind domain.ProposalKind, handle string, state SettingRuleState) SettingRow {
	block := "reactions"
	if kind == domain.ProposalMCPServer {
		block = "mcp-servers"
	}
	return SettingRow{
		Path: block + ": " + handle, Section: "Tools & skills", Kind: SettingProposal, Value: string(state),
		Source: SettingFromProject, EditPointer: "set in the project config",
		Desc:      "A project entry `" + handle + "`.",
		RuleState: state,
		Proposal:  domain.Proposal{Kind: kind, Handle: handle, Text: "pin " + handle, Fingerprint: "fp-" + handle},
	}
}

// Each repo server is listed under the `mcp-servers` key's section with its state as the value and
// the project tag as its source mark, read-only — the pointer says where it is edited.
func TestSettingsPaneListsRepoServersWithState(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		{Path: "mcp-servers", Section: "Tools & skills", Kind: SettingStructured, Value: "2 servers",
			Source: SettingFromProject, OutranksGlobal: true, EditPointer: "set in the project config"},
		settingsProposalRow(domain.ProposalMCPServer, "wiki", SettingRuleAdopted),
		settingsProposalRow(domain.ProposalMCPServer, "tracker", SettingRuleProposed),
		settingsProposalRow(domain.ProposalMCPServer, "scraper", SettingRuleRejected),
	}
	m := settingsRuleModel(t, &rows, fakeConfigHost{}, &settingsWriteLog{})

	pane := strip(m.renderSettings())
	if !strings.Contains(pane, "Tools & skills") {
		t.Fatalf("the pane has no section heading over the repo servers:\n%s", pane)
	}
	for _, want := range []struct{ handle, state string }{
		{"wiki", "adopted"}, {"tracker", "proposed"}, {"scraper", "rejected"},
	} {
		line := ""
		for _, l := range strings.Split(pane, "\n") {
			if strings.Contains(l, "mcp-servers: "+want.handle) {
				line = l
			}
		}
		if !strings.Contains(line, want.state) || !strings.Contains(line, "(project)") ||
			!strings.Contains(line, "set in the project config") {
			t.Errorf("the %q server's row reads %q; want its state %q, the project tag and the project pointer",
				want.handle, line, want.state)
		}
	}
}

// ⏎ adopts a proposed repo reaction through the config host as the Proposal the adoption pane would
// offer, ⌫ then ⏎ rejects one, and ⏎ adopts a rejected one — each answer recorded once, and none of
// them reaching the settings host.
func TestSettingsPaneAdoptsARepoReaction(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		settingsProposalRow(domain.ProposalReaction, "fmt", SettingRuleProposed),
		settingsProposalRow(domain.ProposalReaction, "lint", SettingRuleProposed),
		settingsProposalRow(domain.ProposalReaction, "notify", SettingRuleRejected),
	}
	var adopted, rejected [][]domain.Proposal
	host := fakeConfigHost{
		adoptRules: func(p []domain.Proposal) error {
			adopted = append(adopted, p)
			return nil
		},
		rejectRules: func(p []domain.Proposal) error {
			rejected = append(rejected, p)
			return nil
		},
	}
	log := &settingsWriteLog{}
	m := settingsRuleModel(t, &rows, host, log)

	if got := m.settingsPaneHint(m.settingRows()); got != settingsProposalHint {
		t.Errorf("the legend on a proposed entry = %q, want %q", got, settingsProposalHint)
	}
	m = step(t, m, keyEnter())
	m = step(t, m, keyDown())
	armed := step(t, m, keyBackspace())
	if armed.settings.kind != settingsResetArmed {
		t.Fatalf("pane = %+v, want the rejection armed", armed.settings)
	}
	if pane := strip(armed.renderSettings()); !strings.Contains(pane, settingsProposalRejectArmHint) {
		t.Errorf("the armed rejection's legend is not the rejection's:\n%s", pane)
	}
	if len(rejected) != 0 {
		t.Fatalf("arming rejected %+v; arming is not the act", rejected)
	}
	m = step(t, armed, keyEnter())
	m = step(t, m, keyDown())
	if got := m.settingsPaneHint(m.settingRows()); got != settingsProposalRejectedHint {
		t.Errorf("the legend on a rejected entry = %q, want %q", got, settingsProposalRejectedHint)
	}
	m = step(t, m, keyEnter())

	if want := [][]domain.Proposal{{rows[0].Proposal}, {rows[2].Proposal}}; !reflect.DeepEqual(adopted, want) {
		t.Errorf("AdoptRules calls = %+v, want %+v", adopted, want)
	}
	if want := [][]domain.Proposal{{rows[1].Proposal}}; !reflect.DeepEqual(rejected, want) {
		t.Errorf("RejectRules calls = %+v, want %+v", rejected, want)
	}
	if len(log.writes)+len(log.resets)+len(log.applies)+len(log.targeted) != 0 {
		t.Errorf("an answer reached the settings host: %+v", log)
	}
	if m.settings.kind != settingsKeyList {
		t.Errorf("pane = %+v, want the key list — an answer opens no step", m.settings)
	}
}

// A repo entry is never edited or removed from the pane: ⏎ on an adopted one does nothing, ⌫ and ⌦
// arm nothing on it, and a proposed one's ⌫ then ⏎ is its rejection — never RemoveRule, never a
// reset, never the human's editor.
func TestSettingsPaneRepoEntryIsNotEditable(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{
		settingsProposalRow(domain.ProposalMCPServer, "wiki", SettingRuleAdopted),
		settingsProposalRow(domain.ProposalReaction, "fmt", SettingRuleProposed),
	}
	var calls []string
	host := fakeConfigHost{
		adoptRules:  func([]domain.Proposal) error { calls = append(calls, "adopt"); return nil },
		rejectRules: func([]domain.Proposal) error { calls = append(calls, "reject"); return nil },
		removeRule:  func(domain.AllowRule) error { calls = append(calls, "remove"); return nil },
		externalEditSpec: func(string) (EditorCommand, error) {
			calls = append(calls, "edit")
			return EditorCommand{}, nil
		},
	}
	log := &settingsWriteLog{}
	m := settingsRuleModel(t, &rows, host, log)

	if got := m.settingsPaneHint(m.settingRows()); got != settingsProposalAdoptedHint {
		t.Errorf("the legend on an adopted entry = %q, want %q", got, settingsProposalAdoptedHint)
	}
	for _, key := range []tea.KeyPressMsg{keyEnter(), keyBackspace(), keyDelete()} {
		m = step(t, m, key)
		if m.settings.kind != settingsKeyList {
			t.Fatalf("%v on an adopted entry opened %+v, want nothing", key, m.settings)
		}
	}
	m = pressSettings(t, m, keyDown(), keyBackspace(), keyEnter())

	if want := []string{"reject"}; !reflect.DeepEqual(calls, want) {
		t.Errorf("config host calls = %v, want %v — the proposed entry's rejection alone", calls, want)
	}
	if len(log.writes)+len(log.resets)+len(log.applies)+len(log.targeted) != 0 {
		t.Errorf("a repo entry reached the settings host: %+v", log)
	}
}

// ----------------------------------------------------------------------------
// The key list's filter (ADR 0053 amend-1014)
// ----------------------------------------------------------------------------

// settingsFilterRows is four keys across two sections whose paths a filter tells apart, with values
// a filter must never read: model.name holds "qwen", which no path or heading carries.
func settingsFilterRows() []SettingRow {
	return []SettingRow{
		{Path: "model.name", Section: "Upstream", Kind: SettingString, Value: "qwen", Editable: true, Desc: "The model."},
		{Path: "model.port", Section: "Upstream", Kind: SettingInt, Value: "8080", Default: "8080", Editable: true, Desc: "The port."},
		{Path: "ui.theme", Section: "Interface", Kind: SettingString, Value: "dark", Editable: true, Desc: "The theme."},
		{Path: "ui.spinner", Section: "Interface", Kind: SettingString, Value: "snake", Editable: true, Desc: "The spinner."},
	}
}

// settingsShown is the key list as the pane composes it for this frame: the SETTING rows it paints,
// by their index in the full row slice, the section headings over them, and how many display rows
// (keys, headings and spacers) there are in all.
func settingsShown(m Model) (keys []int, headings []string, displayRows int) {
	rows := m.settingRows()
	d := m.settingsDisplayRows(rows, m.settingsSelection(rows))
	for i, key := range d.keys {
		switch {
		case key >= 0:
			keys = append(keys, key)
		case d.kinds[i] == popupRowHeading:
			headings = append(headings, d.rows[i][0])
		}
	}
	return keys, headings, len(d.rows)
}

// A printable key filters the key list by each row's matched text — its key path, or its section
// heading, case-insensitively — and never by its value: a heading match keeps its whole section, a
// section heading shows only while one of its rows does, and the spacer above a heading only where
// a section above it is shown.
func TestSettingsFilterMatchesKeyPathAndSectionHeading(t *testing.T) {
	t.Parallel()
	cases := []struct {
		filter      string
		keys        []int
		headings    []string
		displayRows int
	}{
		{"spin", []int{3}, []string{"Interface"}, 2},
		{"SPIN", []int{3}, []string{"Interface"}, 2},
		{"model", []int{0, 1}, []string{"Upstream"}, 3},
		{".n", []int{0}, []string{"Upstream"}, 2},
		{"interf", []int{2, 3}, []string{"Interface"}, 3},
		{"Upstream", []int{0, 1}, []string{"Upstream"}, 3},
		{"e", []int{0, 1, 2, 3}, []string{"Upstream", "Interface"}, 7},
		{"qwen", nil, nil, 1}, // no key: only the zero-match row (TestSettingsZeroMatchPaintsOneFaintRow)
	}
	for _, c := range cases {
		t.Run(c.filter, func(t *testing.T) {
			t.Parallel()
			m := openSettingsPane(t, settingsModel(t, settingsFilterRows()))

			m = typeSetting(t, m, c.filter)

			keys, headings, displayRows := settingsShown(m)
			if !reflect.DeepEqual(keys, c.keys) || !reflect.DeepEqual(headings, c.headings) || displayRows != c.displayRows {
				t.Errorf("filter %q shows keys %v under %v in %d display rows; want %v under %v in %d",
					c.filter, keys, headings, displayRows, c.keys, c.headings, c.displayRows)
			}
			if got := m.settings.filter.value(); got != c.filter {
				t.Errorf("filter = %q, want %q", got, c.filter)
			}
		})
	}
}

// The highlight follows the one rule every filtering list keeps: it stays on its row while that row
// matches, else takes the first match; ↑/↓ wrap over the matches alone; and it stays put when the
// filter empties.
func TestSettingsFilterKeepsTheHighlightAndWalksTheMatches(t *testing.T) {
	t.Parallel()
	m := openSettingsPane(t, settingsModel(t, settingsFilterRows()))

	m = typeSetting(t, m, "ui")
	if m.settings.selected != 2 {
		t.Fatalf("after %q selected = %d, want the first match (2)", "ui", m.settings.selected)
	}
	m = step(t, m, keyDown())
	if m.settings.selected != 3 {
		t.Errorf("↓ selected %d, want the next match (3)", m.settings.selected)
	}
	m = step(t, m, keyDown())
	if m.settings.selected != 2 {
		t.Errorf("↓ from the last match selected %d, want a wrap to the first match (2)", m.settings.selected)
	}
	m = pressSettings(t, m, keyUp(), keyRune('.'))
	if m.settings.selected != 3 {
		t.Errorf("after ↑ and %q selected = %d, want the highlight kept on its matching row (3)", ".", m.settings.selected)
	}
	m = pressSettings(t, m, keyBackspace(), keyBackspace(), keyBackspace())
	if got := m.settings.filter.value(); got != "" || m.settings.selected != 3 {
		t.Errorf("after trimming filter = %q, selected = %d; want an empty filter and the highlight kept (3)", got, m.settings.selected)
	}
	if keys, _, _ := settingsShown(m); len(keys) != 4 {
		t.Errorf("an empty filter shows keys %v, want all four", keys)
	}
}

// ⌫ trims a filter that holds text and arms nothing; on an empty filter it keeps the meaning it had
// before the pane filtered — it arms the selected row's reset.
func TestSettingsBackspaceTrimsTheFilterThenArmsTheReset(t *testing.T) {
	t.Parallel()
	m, _ := settingsEditModel(t, settingsFilterRows(), &settingsWriteLog{})

	m = typeSetting(t, m, "name")
	m = step(t, m, keyBackspace())
	if got := m.settings.filter.value(); got != "nam" || m.settings.kind != settingsKeyList {
		t.Fatalf("after ⌫ filter = %q, pane = %+v; want %q trimmed and the key list", got, m.settings, "nam")
	}
	m = pressSettings(t, m, keyBackspace(), keyBackspace(), keyBackspace())
	if got := m.settings.filter.value(); got != "" || m.settings.kind != settingsKeyList {
		t.Fatalf("after trimming filter = %q, pane = %+v; want it empty and nothing armed", got, m.settings)
	}

	m = step(t, m, keyBackspace())

	if m.settings.kind != settingsResetArmed || m.settings.selected != 0 {
		t.Errorf("⌫ on an empty filter left pane = %+v, want model.name's reset armed", m.settings)
	}
}

// ⌦ arms the selected row's reset whether or not a filter is set — the key a filtered list resets
// with — and the reset confirmed under a filter lands on the row the filter showed.
func TestSettingsDeleteArmsTheResetFilteredAndUnfiltered(t *testing.T) {
	t.Parallel()
	t.Run("unfiltered", func(t *testing.T) {
		t.Parallel()
		m, _ := settingsEditModel(t, settingsFilterRows(), &settingsWriteLog{})

		m = step(t, m, keyDelete())

		if m.settings.kind != settingsResetArmed || m.settings.selected != 0 {
			t.Errorf("⌦ left pane = %+v, want model.name's reset armed", m.settings)
		}
	})
	t.Run("filtered", func(t *testing.T) {
		t.Parallel()
		log := &settingsWriteLog{}
		m, _ := settingsEditModel(t, settingsFilterRows(), log)

		m = pressSettings(t, typeSetting(t, m, "theme"), keyDelete())
		if m.settings.kind != settingsResetArmed || m.settings.filter.value() != "theme" {
			t.Fatalf("⌦ under a filter left pane = %+v, want ui.theme's reset armed and the filter kept", m.settings)
		}
		m = step(t, m, keyEnter())

		if want := []string{"ui.theme"}; !reflect.DeepEqual(log.resets, want) {
			t.Errorf("resets = %v, want %v", log.resets, want)
		}
		if m.settings.kind != settingsKeyList || m.settings.filter.value() != "theme" {
			t.Errorf("after the reset pane = %+v, want the key list with the filter kept", m.settings)
		}
	})
}

// ⌦ on a filtered rule's row arms its removal and ⏎ removes it. The row that slides into its index
// is one the filter hides, and no frame after the removal reads it: the highlight re-seats on the
// next MATCHING row.
func TestSettingsDeleteRemovesARuleUnderAFilter(t *testing.T) {
	t.Parallel()
	goTest := settingsRuleRow("go test", domain.AllowRuleProject, SettingRuleAdopted)
	goVet := settingsRuleRow("go vet", domain.AllowRuleProject, SettingRuleAdopted)
	rows := []SettingRow{goTest, settingsRuleRow("make", domain.AllowRuleGlobal, SettingRuleLive), goVet, settingsBoolRow()}
	var removed []domain.AllowRule
	host := fakeConfigHost{removeRule: func(r domain.AllowRule) error {
		removed = append(removed, r)
		rows = rows[1:] // the live holder, settled: the rule is gone from the rules in force
		return nil
	}}
	m := settingsRuleModel(t, &rows, host, &settingsWriteLog{})

	m = pressSettings(t, typeSetting(t, m, "go "), keyDelete())
	if m.settings.kind != settingsResetArmed {
		t.Fatalf("⌦ on a filtered rule left pane = %+v, want its removal armed", m.settings)
	}
	m = step(t, m, keyEnter())

	if want := []domain.AllowRule{goTest.Rule}; !reflect.DeepEqual(removed, want) {
		t.Fatalf("RemoveRule calls = %+v, want %+v", removed, want)
	}
	row, ok := m.settingsSelectedRow(m.settingRows())
	if !ok || row.Path != goVet.Path {
		t.Errorf("the highlighted row after the removal = %q (%v), want the next match %q", row.Path, ok, goVet.Path)
	}
	if body := strip(m.settingsBody(m.settingRows())); !strings.Contains(body, "go vet") {
		t.Errorf("the description header reads a row the filter hides:\n%s", body)
	}
}

// settingsSubStepCase is one second step of the /settings pane: the row it is opened on, a filter
// that keeps that row in view, the keys that open the step from the filtered key list, and the
// settingsKind the pane must then be in.
type settingsSubStepCase struct {
	name   string
	row    SettingRow
	filter string
	open   []tea.KeyPressMsg
	kind   settingsKind
}

// settingsSubStepCases is every second step of the pane, one case each — the table the filter's
// survival (TestSettingsFilterSurvivesEverySubStep) and the frame chords' pass-through
// (framechords_test.go) both walk, so a step added to the pane is added to both at once.
func settingsSubStepCases() []settingsSubStepCase {
	return []settingsSubStepCase{
		{"enum sub-list", settingsEnumRow(), "spin", []tea.KeyPressMsg{keyEnter()}, settingsEnumList},
		{"value field", settingsStringRow(), "endp", []tea.KeyPressMsg{keyEnter()}, settingsValueBuffer},
		{"text field", settingsTextRow(), "prompt", []tea.KeyPressMsg{keyEnter()}, settingsTextEditor},
		{"armed reset", settingsStringRow(), "endp", []tea.KeyPressMsg{keyDelete()}, settingsResetArmed},
		{"save target", settingsProjectBoolRow(SettingFromGlobal), "skills", []tea.KeyPressMsg{keyEnter()}, settingsSaveTarget},
	}
}

// The filter survives every second step: a step claims its keys first, so nothing typed inside one
// reaches the filter, and backing out of it lands on the key list still filtered.
func TestSettingsFilterSurvivesEverySubStep(t *testing.T) {
	t.Parallel()
	for _, c := range settingsSubStepCases() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rows := []SettingRow{settingsIntRow(), c.row}
			m, _ := settingsEditModel(t, rows, &settingsWriteLog{})
			m = typeSetting(t, m, c.filter)

			m = pressSettings(t, m, c.open...)
			if m.settings.kind != c.kind {
				t.Fatalf("pane = %+v, want the %s open", m.settings, c.name)
			}
			m = pressSettings(t, m, keyRune('z'), keyBackspace(), keySpace())
			if got := m.settings.filter.value(); got != c.filter {
				t.Errorf("inside the %s the filter became %q, want it untouched (%q)", c.name, got, c.filter)
			}
			m = step(t, m, keyEsc())

			if m.settings.kind != settingsKeyList || !m.settings.open {
				t.Fatalf("esc from the %s left pane = %+v, want the key list", c.name, m.settings)
			}
			if got := m.settings.filter.value(); got != c.filter || m.settings.selected != 1 {
				t.Errorf("back on the key list filter = %q, selected = %d; want %q on row 1", got, m.settings.selected, c.filter)
			}
		})
	}
}

// esc closes the pane with a filter set — filter and all — so the next /settings opens unfiltered.
func TestSettingsEscClosesWithAFilterSet(t *testing.T) {
	t.Parallel()
	m := openSettingsPane(t, settingsModel(t, settingsFilterRows()))
	m = typeSetting(t, m, "ui")

	m = step(t, m, keyEsc())

	if !reflect.DeepEqual(m.settings, settingsPane{}) {
		t.Errorf("pane = %+v, want the zero value (closed, no filter)", m.settings)
	}
	if reopened := openSettingsPane(t, m); reopened.settings.filter.value() != "" {
		t.Errorf("a reopened pane carries the filter %q", reopened.settings.filter.value())
	}
}

// The key list's legend follows the filter's state, per row kind: led by "type to filter" while it
// is empty; with text typed "type to filter" drops, "⌫ trim" takes backspace and the row's backspace
// verb moves to ⌦ just behind it; and at zero matches only the trim and esc stay.
func TestSettingsLegendFollowsTheFilterState(t *testing.T) {
	t.Parallel()
	const zero = "⌫ trim · esc close"
	cases := []struct {
		name   string
		row    SettingRow
		filter string
		empty  string
		set    string
	}{
		{"key row", settingsStringRow(), "endp",
			"type to filter · ↑/↓ select · ⏎ edit · ⌫ reset · esc close",
			"↑/↓ select · ⏎ edit · ⌫ trim · ⌦ reset · esc close"},
		{"server row", settingsServerRow(), "serv",
			"type to filter · ↑/↓ select · ⏎ edit · esc close",
			"↑/↓ select · ⏎ edit · ⌫ trim · esc close"},
		{"proposed rule", settingsRuleRow("npm ci", domain.AllowRuleProject, SettingRuleProposed), "npm",
			"type to filter · ↑/↓ select · ⏎ adopt · ⌫ remove · esc close",
			"↑/↓ select · ⏎ adopt · ⌫ trim · ⌦ remove · esc close"},
		{"rule in force", settingsRuleRow("go test", domain.AllowRuleProject, SettingRuleAdopted), "go",
			"type to filter · ↑/↓ select · ⌫ remove · esc close",
			"↑/↓ select · ⌫ trim · ⌦ remove · esc close"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rows := []SettingRow{c.row}
			m := settingsRuleModel(t, &rows, fakeConfigHost{}, &settingsWriteLog{})

			for _, state := range []struct {
				name, typed, want string
			}{
				{"empty", "", c.empty},
				{"set", c.filter, c.set},
				{"zero matches", "zzz", zero},
			} {
				typed := typeSetting(t, m, state.typed)
				if got := typed.settingsPaneHint(typed.settingRows()); got != state.want {
					t.Errorf("%s filter: legend = %q, want %q", state.name, got, state.want)
				}
				if pane := strip(typed.renderSettings()); !strings.Contains(pane, state.want) {
					t.Errorf("%s filter: the pane does not paint the legend %q:\n%s", state.name, state.want, pane)
				}
			}
		})
	}
}

// settingsTitleLine is the pane's title row as painted: the first line of the rendered pane that
// names it, under the top border.
func settingsTitleLine(m Model) string {
	for _, line := range strings.Split(strip(m.renderSettings()), "\n") {
		if strings.Contains(line, settingsTitle) {
			return line
		}
	}
	return ""
}

// The filter rides the title row — "Settings · filter: endp▌" — with its caret only while the key
// list is browsed, as text alone while a step drawn over the list takes the keys (the value field,
// the armed reset, the save target), and not at all while a step replaces the list it narrows (the
// enum sub-list, the text editor). An empty filter puts nothing there.
func TestSettingsTitleRowStatesTheFilterPerStep(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		row    SettingRow
		filter string
		open   []tea.KeyPressMsg
		kind   settingsKind
		want   string // the title tail; "" for none
	}{
		{"key list", settingsStringRow(), "endp", nil, settingsKeyList, "Settings · filter: endp▌"},
		{"value field", settingsStringRow(), "endp", []tea.KeyPressMsg{keyEnter()}, settingsValueBuffer, "Settings · filter: endp"},
		{"armed reset", settingsStringRow(), "endp", []tea.KeyPressMsg{keyDelete()}, settingsResetArmed, "Settings · filter: endp"},
		{"save target", settingsProjectBoolRow(SettingFromGlobal), "skills", []tea.KeyPressMsg{keyEnter()}, settingsSaveTarget, "Settings · filter: skills"},
		{"enum sub-list", settingsEnumRow(), "spin", []tea.KeyPressMsg{keyEnter()}, settingsEnumList, ""},
		{"text field", settingsTextRow(), "prompt", []tea.KeyPressMsg{keyEnter()}, settingsTextEditor, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m, _ := settingsEditModel(t, []SettingRow{settingsIntRow(), c.row}, &settingsWriteLog{})
			if title := settingsTitleLine(m); strings.Contains(title, pickerFilterLead) {
				t.Errorf("an empty filter put a tail on the title row: %q", title)
			}
			m = pressSettings(t, typeSetting(t, m, c.filter), c.open...)
			if m.settings.kind != c.kind {
				t.Fatalf("pane = %+v, want the %s open", m.settings, c.name)
			}

			title := settingsTitleLine(m)
			switch {
			case c.want == "" && strings.Contains(title, pickerFilterLead):
				t.Errorf("the %s shows the filter on its title row: %q", c.name, title)
			case c.want != "" && !strings.Contains(title, c.want):
				t.Errorf("title row = %q, want it to carry %q", title, c.want)
			case c.kind != settingsKeyList && strings.Contains(title, pickerFilterCursor):
				t.Errorf("the %s draws the filter's caret, where typing does not reach it: %q", c.name, title)
			}
		})
	}
}

// A filter that matches nothing paints one faint, unselectable row in this pane's noun, keeps the
// description region blank in its place, and leaves only the trim and esc on the legend.
func TestSettingsZeroMatchPaintsOneFaintRow(t *testing.T) {
	t.Parallel()
	m := openSettingsPane(t, settingsModel(t, settingsFilterRows()))
	m = typeSetting(t, m, "zzz")

	rows := m.settingRows()
	d := m.settingsDisplayRows(rows, m.settingsSelection(rows))
	want := popupRow{`no setting matches "zzz"`}
	if len(d.rows) != 1 || !reflect.DeepEqual(d.rows[0], want) || d.kinds[0] != popupRowPlain || d.selected != -1 {
		t.Fatalf("display = %+v, want the one plain, unselected row %q", d, want[0])
	}
	if _, ok := d.settingKeyAt(0); ok {
		t.Error("the zero-match row names a setting row")
	}
	body := m.settingsBody(rows)
	if lines := strings.Split(body, "\n"); len(lines) != settingsDescLines+1 || strings.TrimSpace(body) != "" {
		t.Errorf("description region = %q, want %d blank lines", body, settingsDescLines+1)
	}
	pane := strip(m.renderSettings())
	for _, want := range []string{`no setting matches "zzz"`, "Settings · filter: zzz▌", "⌫ trim · esc close"} {
		if !strings.Contains(pane, want) {
			t.Errorf("the pane does not paint %q:\n%s", want, pane)
		}
	}
	if strings.Contains(pane, settingsDescLabel) || strings.Contains(pane, "↑/↓ select") {
		t.Errorf("the zero-match pane describes a row or offers a verb:\n%s", pane)
	}
	if next := step(t, m, keyEnter()); next.settings.kind != settingsKeyList {
		t.Errorf("⏎ over the zero-match row opened pane = %+v", next.settings)
	}
}

// settingsFrameAnchors is where the pane's title row and its description header land in the
// composed frame, and how many rows the pane claims.
func settingsFrameAnchors(t *testing.T, m Model) (title, header, height int) {
	t.Helper()
	title, header = -1, -1
	for y, line := range strings.Split(plain(m.View()), "\n") {
		if title < 0 && strings.Contains(line, settingsTitle) {
			title = y
		}
		if header < 0 && strings.Contains(line, settingsDescLabel) {
			header = y
		}
	}
	return title, header, m.settingsHeight()
}

// The first keystroke moves nothing: the filter rides the title row the pane already draws, so the
// title row, the description header and — while the filtered list still overflows its window — the
// pane's height all stay where they were. A filter matching nothing keeps the header region under
// the title too, blank, where its height may then shrink with the list.
func TestSettingsFilterMovesNeitherTitleNorHeader(t *testing.T) {
	t.Parallel()
	m := settingsFrameModel(t, 80, 30, 40)
	title, header, height := settingsFrameAnchors(t, m)
	if title < 0 || header < 0 {
		t.Fatalf("no title row (%d) or header (%d) in the frame:\n%s", title, header, plain(m.View()))
	}

	for _, typed := range []string{"k", "key-"} {
		f := typeSetting(t, m, typed)
		gotTitle, gotHeader, gotHeight := settingsFrameAnchors(t, f)
		if gotTitle != title || gotHeader != header || gotHeight != height {
			t.Errorf("filter %q: title row %d, header %d, height %d; want %d, %d, %d — nothing moves while the list overflows",
				typed, gotTitle, gotHeader, gotHeight, title, header, height)
		}
	}

	zero := typeSetting(t, m, "zzz")
	plainFrame := strings.Split(plain(zero.View()), "\n")
	zeroTitle := -1
	for y, line := range plainFrame {
		if strings.Contains(line, "Settings · filter: zzz") {
			zeroTitle = y
			break
		}
	}
	if zeroTitle < 0 {
		t.Fatalf("no title row carries the filter:\n%s", strings.Join(plainFrame, "\n"))
	}
	// The region under the title is as tall as before, all blank, and the zero-match row follows it.
	note := zeroTitle + (header - title) + settingsDescLines + 1
	if note >= len(plainFrame) || !strings.Contains(plainFrame[note], `no setting matches "zzz"`) {
		t.Errorf("the zero-match row is not %d rows under the title — the header region moved:\n%s",
			note-zeroTitle, strings.Join(plainFrame, "\n"))
	}
}

// The painter lays the section headings it interleaves (settingsDisplayRows) into the key column
// with the keys, so a heading wider than every key under it — "Autonomy" over the lone `mode` row
// here — widens that column, and the note is sized against the column as painted: measured over the
// keys alone it is handed the cells the heading takes, and a sentence landing in them is chosen
// whole and painted with its tail elided. The sweep crosses every width where the two measures
// disagree.
func TestSettingsNoteIsMeasuredOverTheSectionHeadings(t *testing.T) {
	t.Parallel()
	for width := 100; width <= 130; width++ {
		log := &settingsWriteLog{}
		m := settingsModeEditModel(t, log, capableHost, true, width)

		m = step(t, m, keyEnter()) // the sub-list, highlighted on ask-before
		m = step(t, m, keyDown())  // allow-edits
		m = step(t, m, keyDown())  // auto
		m = step(t, m, keyEnter()) // commit: the key row carries the note

		rendered := strip(m.renderSettings())
		for _, line := range strings.Split(rendered, "\n") {
			if strings.Contains(line, "· auto") && strings.Contains(line, "…") {
				t.Errorf("width %d: the note was elided against the heading-widened key column: %q", width, line)
			}
		}
	}
}

// TestSettingsApplyLocalPointerShapesOffResetsTheShape: turning ui.pointer-shapes off in /settings
// resets the shape the hover left in force and drops the mouse back to cell motion; a session whose
// terminal never confirmed the shapes wrote none, so turning it off writes no OSC 22 byte either.
func TestSettingsApplyLocalPointerShapesOffResetsTheShape(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		answer    tea.Msg
		hover     bool
		wantReset bool
	}{
		{"a shape written", oscReply(pointerShapeFullSupport, "\x1b\\"), true, true},
		{"terminal unsupported", da1Reply(), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, _ := startedModel(t, pointerShapesOpts(true))
			m = step(t, m, tc.answer)
			if tc.hover {
				m = hoverThePrompt(t, m)
			}

			m, _, off, _, err := m.settingsApplyLocal(domain.UIKeyPointerShapes, settingFalse)
			if err != nil {
				t.Fatalf("apply off: %v", err)
			}

			var writes []string
			for _, msg := range expandBatch(off) {
				if raw, isRaw := msg.(tea.RawMsg); isRaw {
					writes = append(writes, fmt.Sprint(raw.Msg))
				}
			}
			var want []string
			if tc.wantReset {
				want = []string{ansi.SetPointerShape("")}
			}
			if !reflect.DeepEqual(writes, want) {
				t.Errorf("turning pointer shapes off wrote %q, want %q", writes, want)
			}
			if got := m.View().MouseMode; got != tea.MouseModeCellMotion {
				t.Errorf("after turning pointer shapes off View asked for %v, want cell motion", got)
			}
		})
	}
}

// sequenceOf opens the tea.Sequence cmd yields and returns the Msg each of its Cmds delivers, in
// order. Bubble Tea's sequence message is unexported, so it is recognised as what it is — a []Cmd
// that is not a tea.BatchMsg — rather than by name. Running a member only packages it: an exec Cmd
// yields the message the runtime acts on, and starts nothing.
func sequenceOf(t *testing.T, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	msg := cmdMsg(cmd)
	if _, batched := msg.(tea.BatchMsg); batched {
		t.Fatalf("the Cmd yielded a tea.BatchMsg, want a tea.Sequence: a batch does not order its members")
	}
	value := reflect.ValueOf(msg)
	if value.Kind() != reflect.Slice || value.Type().Elem() != reflect.TypeFor[tea.Cmd]() {
		t.Fatalf("the Cmd yielded %T, want a tea.Sequence", msg)
	}
	msgs := make([]tea.Msg, 0, value.Len())
	for i := range value.Len() {
		msgs = append(msgs, value.Index(i).Interface().(tea.Cmd)())
	}
	return msgs
}

// TestPointerShapeResetPrecedesTheForegroundEditor: with a shape in force, ⏎ on a structured row
// hands the editor the terminal only after the both-screens pointer reset — the reset is sequenced
// ahead of the exec, so it is queued before the release flushes — and the shape is forgotten, so the
// re-assert after the trip says the bare tracking sequence until the next hover writes one afresh.
func TestPointerShapeResetPrecedesTheForegroundEditor(t *testing.T) {
	t.Parallel()
	rows := []SettingRow{settingsStructuredRow()}
	edit := &externalEditLog{argv: []string{"vi", "+7", "/tmp/config.yaml"}} // detached is false
	log := &settingsWriteLog{}
	opts := testOpts
	opts.Settings = fakeSettingsHost{
		rows:  func() []SettingRow { return rows },
		write: log.write, reset: log.reset, apply: log.apply,
	}
	opts.Config = fakeConfigHost{externalEditSpec: edit.spec, reloadConfig: edit.reload}
	m := hoverThePrompt(t, withPointerShapesLive(newTestModelEng(t, &fakeEngine{}, opts)))
	m = openSettingsPane(t, m)

	m, cmd := stepCmd(t, m, keyEnter())

	msgs := sequenceOf(t, cmd)
	if len(msgs) != 2 {
		t.Fatalf("the handoff sequenced %d Msgs, want 2 (the pointer reset, then the exec)", len(msgs))
	}
	const wantReset = "\x1b]22;\a\x1b[?1049h\x1b]22;\a\x1b[?1049l"
	if raw, isRaw := msgs[0].(tea.RawMsg); !isRaw || raw.Msg != wantReset {
		t.Errorf("the handoff's first Msg is %#v, want the both-screens reset %q", msgs[0], wantReset)
	}
	if got := fmt.Sprintf("%T", msgs[1]); !strings.Contains(got, "exec") {
		t.Errorf("the handoff's second Msg is %s, want Bubble Tea's own exec message", got)
	}
	_, reassert := m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if got := trackingWrites(t, reassert); len(got) != 1 || got[0] != allMotionTrackingSeq {
		t.Errorf("the re-assert after the handoff wrote %q, want the bare %q", got, allMotionTrackingSeq)
	}
}
