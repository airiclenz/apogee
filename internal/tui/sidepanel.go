package tui

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/sidepanel"
)

// The side panel's column (ADR 0110, docs/layout/side-panel-layout.md): a column right of the
// transcript slot, `ui.side-panel.width` wide within the window's clamp ([Model.panelWidth]), on every row above the session-name rule, drawn while [Model.panelShown] holds.
// It paints the sections the `ui.side-panel.sections` list shows, from the sidepanel.State the
// Event fold keeps ([Model.foldSidePanel]).

const (
	// sidePanelGateWidth is the column width the show gate counts whatever `ui.side-panel.width`
	// says ([sidePanelLeastWindow]), so a wider or narrower panel never moves the window it shows
	// from. It is its own value, not [domain.DefaultSidePanelWidth]: the gate keeps its 137 / 117
	// columns while the default width grew to 44 (owner call 2026-11-09), and a window between
	// those docks an unset width clamped narrower ([Model.clampPanelWidth]). The painted width is
	// [Model.panelWidth].
	sidePanelGateWidth = 36
	// sidePanelAutoFloor is the transcript width `ui.side-panel.show: auto` gates the column on,
	// counting the scroll-bar column painted or not: the column shows from a 137-column window, and
	// an unset width docks clamped to the room it leaves ([Model.clampPanelWidth]).
	sidePanelAutoFloor = 100
	// sidePanelOnFloor is the transcript width `ui.side-panel.show: on` gates the column on, on the
	// same count: the column shows from a 117-column window, and an unset width docks clamped to the
	// room it leaves.
	sidePanelOnFloor = 80
	// sidePanelTranscriptLeast is the narrowest transcript a set width — dragged or configured —
	// leaves beside the docked column, the scroll-bar column not counted, one value under `auto` and
	// `on` ([Model.clampPanelWidth]). It is the drag's and the layout's minimum, never the show gate's:
	// the column still shows only from the window [sidePanelLeastWindow] names.
	sidePanelTranscriptLeast = 60
	// sidePanelSeparator is the rule on the column's left edge, one cell in either width measure.
	sidePanelSeparator = "│"
	// sidePanelSeparatorWidth is the separator's cells.
	sidePanelSeparatorWidth = 1
	// sidePanelGutterWidth is the gutter's full width — the blank cells between the separator and
	// the content — bodyIndent wide, as transcript text starts right of its marker column. A column
	// too narrow for a full sub-agent row yields it to sidePanelGutterLeast ([Model.panelChrome]).
	sidePanelGutterWidth = len(bodyIndent)
	// sidePanelGutterLeast is the gutter the column never yields: the cell the cursor's ▌ stands in.
	sidePanelGutterLeast = 1
	// sidePanelMarginWidth is the blank cells right of the content at full width: the status line's
	// right pad (bodyIndent), so the column's right-edge cells sit in the status line's last cell's
	// column. A column too narrow for a full sub-agent row yields it first ([Model.panelChrome]).
	sidePanelMarginWidth = len(bodyIndent)
	// sidePanelBodyIndentWidth is the body indent at full width: a section's body rows start this
	// far right of its header's lead pin cell, as a transcript block's body hangs bodyIndent in
	// under its header. A column too narrow for a full sub-agent row yields it after the gutter's
	// extra cell ([Model.panelChrome]).
	sidePanelBodyIndentWidth = len(bodyIndent)
	// sidePanelGripWidth is the grip's cells: the separator and the one cell right of it
	// ([Model.panelGripAt]) — fixed, so the lead pin cell is never a grip whatever the gutter yields.
	sidePanelGripWidth = 2
	// sidePanelOverlayGap is the blank column the overlay leaves between the transcript's text and
	// its separator ([panelGeometry.isOverlayGapHung]).
	sidePanelOverlayGap = " "
	// sidePanelEmpty is the one dim line an empty column paints, below its blank top row.
	sidePanelEmpty = "nothing live"
	// sidePanelMore is the bottom row's word when not every shown section's header fits: `+N more`.
	sidePanelMore = " more"
	// sidePanelPathElision leads a changed file's path trimmed from the left, followed by the
	// separator it cut at (`…/parse/parser.go`, `…\parse\parser.go`) — [trimPathLeft].
	sidePanelPathElision = "…"
	// sidePanelPartSeparator parts the facts of one usage row (`prompt 12k · completion 4k`).
	sidePanelPartSeparator = " · "
	// subAgentFactsFormat lays out a sub-agent row's right-hand facts — phase, elapsed, fill — at
	// fixed widths, so the facts of every row line up down the column.
	subAgentFactsFormat = "%-7s %6s %4s"
	// secondsPerDay is the panel clock's last rollover, from hours to days (panelElapsed).
	secondsPerDay = 24 * secondsPerHour
	// panelElapsedMaxDays is the most days a sub-agent row's clock reads: `99d23h` is the widest
	// form subAgentFactsFormat's elapsed field holds, so a longer run reads that and no more.
	panelElapsedMaxDays = 99
	// percentCap is a whole percentage: the scale a share is spelled in. A fill's percentage is
	// clamped by sidepanel.ClampedPercent, not here.
	percentCap = 100
)

// subAgentFactsWidth is the cells subAgentFactsFormat's facts take, whatever they say.
var subAgentFactsWidth = len(fmt.Sprintf(subAgentFactsFormat, "", "", ""))

// panelChrome is the painted column's horizontal chrome around its content ([Model.panelChrome]).
type panelChrome struct {
	// inset is 1 where the overlay's blank column comes out of the column's own width — the
	// overlay is as wide as the window, so there is no column left of it to hang the blank in
	// ([panelGeometry.isOverlayGapHung]) — and 0 otherwise. It is no column cell ([Model.panelCell]).
	inset int
	// gutter is the blank cells between the separator and the content.
	gutter int
	// margin is the blank cells right of the content.
	margin int
	// indent is the body indent: the cells inside the content a body row starts right of its
	// header's lead pin cell ([Model.panelBodyLeadIn]). It is content, not chrome left of it, so
	// [panelChrome.left] leaves it out.
	indent int
}

// left is the columns the chrome spends left of the content: the inset blank, the separator and
// the gutter.
func (c panelChrome) left() int {
	return c.inset + sidePanelSeparatorWidth + c.gutter
}

// panelGeometryAs is the side panel's geometry this frame ([newPanelGeometry]) with the overlay
// asked for as isOverlaid says, built from the window, the show mode, the width setting and the
// width a full sub-agent row needs — never from the frame's composed rows.
func (m Model) panelGeometryAs(isOverlaid bool) panelGeometry {
	return newPanelGeometry(panelGeometryInput{
		window:       m.width,
		show:         m.opts.UI.SidePanelShow,
		width:        m.opts.UI.SidePanelWidth,
		isOverlaid:   isOverlaid,
		fullRowWidth: m.panelFullSubAgentRowWidth(),
	})
}

// panelGeometry is the side panel's geometry this frame: the one place the overlay request is read
// off the cursor — navigation mode stands in the panel region with the keys its own
// ([Model.blockCursorOwnsKeys]). There is no flag of its own: the overlay lives exactly while the
// cursor stands there, so whatever moves the cursor out of the region, or ends the mode, closes it.
func (m Model) panelGeometry() panelGeometry {
	return m.panelGeometryAs(m.cursor.inPanel() && m.blockCursorOwnsKeys())
}

// panelChrome is the painted column's chrome this frame ([newPanelChrome]).
func (m Model) panelChrome() panelChrome {
	return m.panelGeometry().chrome
}

// panelLeftChrome is the columns the painted column spends before its content
// ([Model.panelChrome]): the content's first cell is that far right of the column's left edge.
func (m Model) panelLeftChrome() int {
	return m.panelChrome().left()
}

// panelFullSubAgentRowWidth is the content width a sub-agent row needs to paint its facts whole
// beside a name clipped to nothing: the full body indent, the lead cell and its space
// ([Model.panelLeadWidth]), the one-cell gap before the facts, and the facts.
func (m Model) panelFullSubAgentRowWidth() int {
	return sidePanelBodyIndentWidth + m.panelLeadWidth() + 1 + 1 + subAgentFactsWidth
}

// configuredPanelWidth is `ui.side-panel.width` as every reader of it takes it: the unset width (a
// config with no key, a reset, a zero UIPrefs) resolved to [domain.DefaultSidePanelWidth] by
// [domain.SidePanelWidth.Resolve].
func (m Model) configuredPanelWidth() int {
	return m.opts.UI.SidePanelWidth.Resolve()
}

// panelWidth is the column's painted width, its separator included, while it shows
// ([Model.panelShown]); 0 while it does not, so the frame key and the slot read one value. The
// configured width ([Model.configuredPanelWidth]) is clamped to the window
// ([Model.clampPanelWidth]): a set `ui.side-panel.width` to the transcript minimum, an unset one to
// the show mode's gate floor. The clamp is the layout's alone — it never writes the setting back,
// so a window grown again paints the width the user chose.
func (m Model) panelWidth() int {
	return m.panelGeometry().dockedWidth
}

// clampPanelWidth is width held to the docked column's limits in this window ([panelGeometry.clamp]).
// The layout ([Model.panelWidth]) and a separator drag ([Model.dragPanelSeparator]), which always
// clamps as set, read it, so the drag stops exactly where the paint does.
func (m Model) clampPanelWidth(width int, isSet bool) int {
	return m.panelGeometry().clamp(width, isSet)
}

// panelOverlayable reports whether the column can open as the narrow-window overlay (ADR 0111 D7):
// the window is under the show mode's gate ([Model.panelShown] is false), and the mode is one that
// draws the column at all — `off`, and the zero UIPrefs' empty mode, never overlay it.
func (m Model) panelOverlayable() bool {
	return m.panelGeometry().isOverlayable
}

// panelOverlaid reports whether the column is painted as the overlay this frame: it is overlayable
// and navigation mode stands in the panel region with the keys its own ([Model.panelGeometry]).
func (m Model) panelOverlaid() bool {
	return m.panelGeometry().isOverlaid
}

// panelPaintWidth is the columns the column is painted across, its separator included: the docked
// column's ([Model.panelWidth]) while it shows; while it is overlaid ([Model.panelOverlaid]) the
// configured width clamped to the window alone — the overlay leaves no transcript beside it,
// so [Model.clampPanelWidth] stays the docked column's and the drag's; 0 otherwise. It is the paint
// geometry: the content's width, the cells a click or a notch lands on and where View hangs the
// column read it. [Model.panelWidth] stays 0 under the overlay, so the slot, the layout and the
// frame key never move and the transcript is not re-wrapped (ADR 0110 D6).
func (m Model) panelPaintWidth() int {
	return m.panelGeometry().paintWidth
}

// panelContentWidth is the columns the panel's content has: the painted column
// ([Model.panelPaintWidth]) less its chrome ([Model.panelChrome]) — the left chrome and the right
// margin — 0 while it is not painted.
func (m Model) panelContentWidth() int {
	return m.panelGeometry().contentWidth
}

// panelSection is one section the column shows: which it is, what its header says and its body
// rows, painted. subAgents and files are the source rows a sub-agents or changed-files body was
// painted from, one per body row, which its stops read ([Model.panelStops]).
type panelSection struct {
	kind               domain.SidePanelSection
	title              string
	summary            string
	isSummaryForClosed bool // the open body states what summary says, so the header drops it while open
	isPinned           bool
	isFolded           bool // listed in `ui.side-panel.folded`: drawn as its header row alone, whatever room is left
	isOpened           bool // in the session's opened tier ([Model.panelOpened]): takes rows after pinned sections, before auto ones
	body               []string
	subAgents          []sidepanel.SubAgentRow
	files              []sidepanel.FileRow
}

// foldSidePanel folds e into the side panel's state, copy-on-write: an Event the panel reads goes
// into a clone of the held State (a fresh one on the first such Event) and the clone replaces the
// pointer, so a State another Model copy still holds is never written (ADR 0011). window is the
// Event's run's bound window, the fill's fallback where a reading names none. A landed write is
// folded under its workspace-relative key ([Model.panelWriteKey]), the key a resumed record's write
// is rebuilt under ([Model.rebuildSidePanel]), so a file rewritten after a resume stays one row.
// A landed write also unhides its key from the disk re-check's gone set ([Model.notePanelWrite]).
func (m Model) foldSidePanel(e domain.Event, window int) Model {
	if !sidepanel.Reads(e) {
		return m
	}
	if result, ok := e.(domain.ToolResultEvent); ok && result.WriteTarget != "" {
		result.WriteTarget = m.panelWriteKey(result.WriteTarget)
		e = result
		m.notePanelWrite(result.WriteTarget)
	}
	next := m.panel.Clone()
	if next == nil {
		// The panel keeps the wall clock, in a watch too (the plan's OQ-1 default): this one clock
		// times the sub-agents section's linger, a UI timer, and dates a delegation row's end and
		// its start where the phase line names no `at`. Moving those two row stamps onto the
		// session's clock (Model.sessionNow) needs a second clock on sidepanel.State.
		next = sidepanel.New(time.Now)
	}
	next.SetFallbackWindow(window)
	next.Fold(e)
	m.panel = next
	return m
}

// panelLingerMsg is the repaint armed for the instant the sub-agents section's linger runs out
// ([Model.armPanelLinger]). gen is the arm that scheduled it (sessionView.panelLingerGen); a tick
// for a deadline an Event has since moved or retired is dropped.
type panelLingerMsg struct{ gen int }

// armPanelLinger keeps one repaint armed for the end of the sub-agents section's linger. The
// section's live rule is judged only at paint time, so without it an idle frame would show the
// section until some unrelated repaint. The deadline and the time left to it are the panel's own
// answer on the panel's own clock ([sidepanel.State.SubAgentLinger]); a deadline unchanged since the
// last arm arms nothing, and any change — a later end, or a delegation starting — retires the tick
// before it by moving the generation.
func (m Model) armPanelLinger() (Model, tea.Cmd) {
	linger := m.panel.SubAgentLinger()
	if linger.Until.Equal(m.panelLingerUntil) {
		return m, nil
	}
	m.panelLingerUntil = linger.Until
	m.panelLingerGen++
	if linger.Until.IsZero() {
		return m, nil
	}
	gen := m.panelLingerGen
	return m, tea.Tick(linger.Left, func(time.Time) tea.Msg { return panelLingerMsg{gen: gen} })
}

// foldPanelLinger takes the armed linger tick. Returning the Model is the repaint; the armed
// deadline is spent, and arming again re-reads the panel, so a tick that landed before the panel's
// clock reached the deadline arms the remainder instead of leaving the section up.
func (m Model) foldPanelLinger(msg panelLingerMsg) (Model, tea.Cmd) {
	if msg.gen != m.panelLingerGen {
		return m, nil
	}
	m.panelLingerUntil = time.Time{}
	return m.armPanelLinger()
}

// panelDiskCheck is the changed-files section's re-check of the disk: a file the session wrote and
// something else since removed — a terminal `rm`, a move_file source, /undo — lands no Event the
// panel folds, so the TUI stats the listed paths off the Update goroutine ([Model.panelDiskCmd]) and
// hides the ones gone ([Model.changedFileRows]). The check is single-flight, as the git status read
// is ([Model.refreshGit]): a launch while one is in flight only marks it dirty, and its landing
// issues the one follow-up. No deadline bounds it: a slow disk lands a late reply, never a failed one.
type panelDiskCheck struct {
	// gone is the listed paths the last landed check found missing, keyed as the panel keys a row
	// ([Model.panelWriteKey]). It is replaced whole or cloned before a delete, never written in
	// place, so a Model copy that shares it never sees it change (ADR 0011).
	gone map[string]bool
	// goneSerial numbers the gone sets: it moves wherever gone is replaced — a landed check, an
	// unhiding write, a reset — and never moves back, so the changed-files paint memo keys on it
	// ([panelFilesKey]) in place of the set itself.
	goneSerial int
	// gen numbers the panel state the checks read: it moves only where that state is replaced
	// ([Model.resetPanelDisk]), never per launch, and a reply stamped with any other is dropped.
	gen int
	// isInFlight reports that a check of the live generation has been issued and has not landed.
	isInFlight bool
	// isDirty reports that a check was asked for, or a write landed, while one was in flight: its
	// landing issues one more at once.
	isDirty bool
}

// panelGoneMsg carries one landed disk re-check into the Update loop: the generation that issued it
// and the listed paths it found missing.
type panelGoneMsg struct {
	gen  int
	gone map[string]bool
}

// changedFileRows is the changed-files section's answer for scope as the panel paints it: the
// folded rows ([sidepanel.State.ChangedFiles]) minus the paths the last disk re-check found gone,
// its summary counting and its live rule judging the rows that remain. The painted section, the
// navigation mode's stops and the click targets all read the section this builds, so a hidden row
// is hidden from all three alike. It reads the gone set only: no paint stats the disk.
func (m Model) changedFileRows(scope sidepanel.RunKey) sidepanel.View[sidepanel.FileRow] {
	panelChangedFilesWalks.Add(1)
	view := m.panel.ChangedFiles(scope)
	if len(m.panelDisk.gone) == 0 {
		return view
	}
	rows := make([]sidepanel.FileRow, 0, len(view.Rows))
	for _, row := range view.Rows {
		if !m.panelDisk.gone[row.Path] {
			rows = append(rows, row)
		}
	}
	shown := sidepanel.View[sidepanel.FileRow]{Rows: rows}
	if len(rows) > 0 {
		shown.Summary, shown.IsLive = strconv.Itoa(len(rows)), true
	}
	return shown
}

// panelDiskCmd stats every top-level changed-files path off the Update goroutine and reports the
// missing ones stamped with the CURRENT generation; nil while the panel lists no file. A
// workspace-relative key is read against the workspace's real root, the root [Model.panelWriteKey]
// made it relative to. Only a path the disk says does not exist counts as gone: a stat that fails
// for any other reason keeps its row.
func (m Model) panelDiskCmd() tea.Cmd {
	rows := m.panel.ChangedFiles(sidepanel.RunKey{}).Rows
	if len(rows) == 0 {
		return nil
	}
	paths := make([]string, 0, len(rows))
	for _, row := range rows {
		paths = append(paths, row.Path)
	}
	root, gen := m.transcript.ws.realRoot, m.panelDisk.gen
	return func() tea.Msg {
		gone := map[string]bool{}
		for _, path := range paths {
			onDisk := path
			if root != "" && !filepath.IsAbs(path) {
				onDisk = filepath.Join(root, path)
			}
			if _, err := os.Lstat(onDisk); errors.Is(err, fs.ErrNotExist) {
				gone[path] = true
			}
		}
		return panelGoneMsg{gen: gen, gone: gone}
	}
}

// recheckPanelDisk asks for a disk re-check now — beside a git status read, at a Turn end and on
// the status chain's cadence ([gitAfterTurn], [Model.foldGitStatusTick]). While one is in flight it
// only marks the check dirty, so the landing issues the one follow-up.
//
// It takes a pointer because the in-flight mark must land on the Model the caller returns, as
// [Model.refreshGit]'s does.
func (m *Model) recheckPanelDisk() tea.Cmd {
	if m.panelDisk.isInFlight {
		m.panelDisk.isDirty = true
		return nil
	}
	check := m.panelDiskCmd()
	m.panelDisk.isInFlight = check != nil
	return check
}

// foldPanelGone keeps a landed re-check's gone set, and issues the follow-up a launch or a write
// asked for while it was in flight; a reply from a replaced panel state is dropped.
func (m Model) foldPanelGone(msg panelGoneMsg) (Model, tea.Cmd) {
	if msg.gen != m.panelDisk.gen {
		return m, nil
	}
	m.panelDisk.isInFlight = false
	m.panelDisk.gone = msg.gone
	m.panelDisk.goneSerial++
	if !m.panelDisk.isDirty {
		return m, nil
	}
	m.panelDisk.isDirty = false
	check := m.panelDiskCmd()
	m.panelDisk.isInFlight = check != nil
	return m, check
}

// notePanelWrite unhides key, a write the panel just folded: the write put the file back on disk,
// whatever the last re-check found. A check in flight may have stat'ed the path before the write
// landed, so it is marked dirty, and its landing checks again.
func (m *Model) notePanelWrite(key string) {
	if m.panelDisk.gone[key] {
		gone := maps.Clone(m.panelDisk.gone)
		delete(gone, key)
		m.panelDisk.gone = gone
		m.panelDisk.goneSerial++
	}
	if m.panelDisk.isInFlight {
		m.panelDisk.isDirty = true
	}
}

// resetPanelDisk drops the re-check's state with the panel state it read — at both session
// boundaries and a rebuild from a resumed record — and opens a fresh generation, so a check still in
// flight against the replaced state is dropped on landing.
func (m *Model) resetPanelDisk() {
	m.panelDisk = panelDiskCheck{gen: m.panelDisk.gen + 1, goneSerial: m.panelDisk.goneSerial + 1}
}

// sidePanelColumn paints the column's rows rows as the frame at this geometry lays them out
// ([Model.sidePanelColumnIn]).
func (m Model) sidePanelColumn(rows int) []string {
	return m.sidePanelColumnIn(m.newPanelFrame(m.panelGeometry(), rows))
}

// sidePanelColumnIn paints frame's column: its rows, each exactly the geometry's paint width in the
// width authority's measure — the separator, the gutter, the content squared to the content width
// and the right margin ([panelChrome]) — led by the overlay's blank
// column where that comes out of the column's own width. With no
// section to show it paints `nothing live` on its second row, below the blank top row every column
// leads with ([panelLayout]), and leaves the rest blank — the column
// stays on the frame either way, because nothing it shows may move it ([Model.panelShown]). The
// separator wears the transcript scroll track's `chrome` role ([theme.scrollTrack]), so the two
// strokes read as one recessive edge where the bar stands beside it, and it is accent-bold while a
// drag holds it ([panelDrag]). The row navigation mode's
// cursor stands on, while it stands in the column, wears the transcript's bar ([markPanelCursorRow],
// [Model.panelCursorRowIn]): the ▌ in the gutter's first cell, right of the separator, and the selection tone
// across the content — on a header, across the part its stop is: the pin cell or the title. The
// separator itself is untouched, so the grip stays where the pointer finds it.
func (m Model) sidePanelColumnIn(frame panelFrame) []string {
	ruleStyle := m.th.scrollTrack
	if m.panelDrag.active {
		ruleStyle = m.th.panelDragRule // the separator the pointer holds is lit (adr-0110-amend-1108 (b))
	}
	separator := ruleStyle.Render(sidePanelSeparator)
	content := m.sidePanelContentIn(frame)
	chrome, contentWidth := frame.geometry.chrome, frame.geometry.contentWidth
	inset, gutter := strings.Repeat(sidePanelOverlayGap, chrome.inset), strings.Repeat(" ", chrome.gutter)
	margin := strings.Repeat(" ", chrome.margin)
	cursorRow, cursorStop := m.panelCursorRowIn(frame)
	column := make([]string, frame.rows)
	for i := range column {
		line := ""
		if i < len(content) {
			line = content[i]
		}
		line = gutter + squareLine(m.th.measure, line, contentWidth)
		if i == cursorRow {
			line = markPanelCursorRow(m.th.measure, line, chrome.gutter, cursorStop, m.th.selection)
		}
		column[i] = inset + separator + line + margin
	}
	return column
}

// sidePanelContent is the column's content rows, at most rows of them, as the frame at this
// geometry lays them out ([Model.sidePanelContentIn]).
func (m Model) sidePanelContent(rows int) []string {
	return m.sidePanelContentIn(m.newPanelFrame(m.panelGeometry(), rows))
}

// sidePanelContentIn is frame's content rows, at most its rows of them: the shown sections as its
// layout lays them out by the overflow rule ([panelAllocation]), or the one `nothing live` line —
// either led by the column's blank top row ([panelLayout]).
func (m Model) sidePanelContentIn(frame panelFrame) []string {
	sections := frame.sections
	if len(sections) == 0 {
		return []string{"", m.th.statusFaint.Render(sidePanelEmpty)}
	}
	lines := make([]string, 0, len(frame.layout))
	for _, line := range frame.layout {
		switch {
		case line.isSpacer:
			lines = append(lines, "")
		case line.more > 0:
			lines = append(lines, m.th.toolMarker.Render("+"+strconv.Itoa(line.more)+sidePanelMore))
		case line.body < 0:
			lines = append(lines, m.panelHeaderRow(frame.geometry, sections[line.section], line.isOpen))
		default:
			lines = append(lines, sections[line.section].body[line.body])
		}
	}
	return lines
}

// panelLine is what one content row of the column is: a section's header (body −1) or one of its
// body rows, or — section −1 — a blank row (isSpacer: the column's top row, or the spacer before a
// header) or, more the count, the `+N more` row. A header's isOpen is whether its fold indicator
// reads open: its body is drawn below it, or it has no body rows to draw — so `▶` marks exactly a
// section with rows the column is not showing, folded by the human or by the overflow.
type panelLine struct {
	section  int
	body     int
	more     int
	isOpen   bool
	isSpacer bool
}

// panelLayout lays the shown sections out over rows rows by the overflow rule ([panelAllocation]):
// one panelLine per content row, led by one blank row that is no stop — so the first header paints
// on the column's second row, clear of the window's top edge — then the sections over the rows
// below it, a blank spacer before every header but the first where the allocation has room for
// them. It is the one layout the paint ([Model.sidePanelContentIn]) and the stops
// ([Model.layPanelStops]) — so the pointer — both read off one frame ([Model.newPanelFrame]), so a
// click names the row it lands on.
func panelLayout(sections []panelSection, rows int) []panelLine {
	kept, isExpanded, hasSpacers := panelAllocation(sections, max(rows-1, 0))
	lines := make([]panelLine, 0, max(rows, 1))
	lines = append(lines, panelLine{section: -1, body: -1, isSpacer: true}) // the blank top row
	for i := range sections[:kept] {
		if hasSpacers && i > 0 {
			lines = append(lines, panelLine{section: -1, body: -1, isSpacer: true})
		}
		lines = append(lines, panelLine{section: i, body: -1, isOpen: isExpanded[i] || len(sections[i].body) == 0})
		if !isExpanded[i] {
			continue
		}
		for j := range sections[i].body {
			lines = append(lines, panelLine{section: i, body: j})
		}
	}
	if left := len(sections) - kept; left > 0 {
		lines = append(lines, panelLine{section: -1, body: -1, more: left})
	}
	return lines
}

// panelAllocation settles the overflow (docs/layout/side-panel-layout.md, "Overflow"): every shown
// section keeps its header row, and the rows left over go to whole bodies tier by tier
// ([panelTier]) — pinned sections first, then the opened tier, then auto ones, each pass in list
// order — so a section whose body does not fit folds to its header alone, and a section the human
// opened takes its rows ahead of the auto ones it would otherwise have lost them to. A section the
// human folded costs its header row and nothing more: it takes no body rows, and no spare room
// unfolds it. When not even every header fits, the last ones in list order are left out and the
// bottom row is kept for `+N more`. kept is how many sections, from the front, are drawn.
// The spacers between sections are budgeted last: hasSpacers holds only where the overflow squeezed
// no section and every spacer fits in the rows the bodies left over, so the spacers all go before
// any section folds for want of rows, and never cost one its body.
func panelAllocation(sections []panelSection, rows int) (kept int, isExpanded []bool, hasSpacers bool) {
	isExpanded = make([]bool, len(sections))
	if len(sections) > rows {
		return max(rows-1, 0), isExpanded, false
	}
	spare := rows - len(sections)
	for _, tier := range []int{panelTierPinned, panelTierOpened, panelTierAuto} {
		for i, section := range sections {
			if panelTier(section) != tier || section.isFolded || len(section.body) == 0 ||
				len(section.body) > spare {
				continue
			}
			isExpanded[i], spare = true, spare-len(section.body)
		}
	}
	return len(sections), isExpanded, !panelSqueezed(sections, isExpanded) && spare >= len(sections)-1
}

// panelSqueezed reports whether the overflow squeezed any of sections: one with body rows that the
// human did not fold and that isExpanded leaves folded.
func panelSqueezed(sections []panelSection, isExpanded []bool) bool {
	for i, section := range sections {
		if !section.isFolded && len(section.body) > 0 && !isExpanded[i] {
			return true
		}
	}
	return false
}

// The overflow's tiers, in the order they take rows ([panelAllocation]).
const (
	panelTierPinned = iota // a pinned section
	panelTierOpened        // an auto section in the session's opened tier ([Model.panelOpened])
	panelTierAuto          // every other auto section
)

// panelTier is the overflow tier section takes rows in: a pinned section's own whether or not the
// human opened it, since pinned sections already go first.
func panelTier(section panelSection) int {
	switch {
	case section.isPinned:
		return panelTierPinned
	case section.isOpened:
		return panelTierOpened
	default:
		return panelTierAuto
	}
}

// panelSectionPaints counts how many times the side panel's sections were painted
// ([Model.panelSectionsIn]). It exists for the test that pins one paint per View
// (TestPanelSectionsPaintOncePerView) and is read by nothing else; it is atomic because the panel
// paints from parallel tests, and that test reads it only when running alone.
var panelSectionPaints atomic.Int64

// panelChangedFilesWalks counts the changed-files section's walks of the write log
// ([Model.changedFileRows]). It exists for the test that pins no walk on a frame whose panel inputs
// did not move (TestPanelChangedFilesMemoHitsOnAnUnchangedFrame), is read by nothing else, and is
// atomic for panelSectionPaints' reason.
var panelChangedFilesWalks atomic.Int64

// panelSections is the sections the column shows, painted at this frame's geometry
// ([Model.panelSectionsIn]).
func (m Model) panelSections() []panelSection {
	return m.panelSectionsIn(m.panelGeometry())
}

// panelSectionsIn is the sections the column shows, in list order, painted at geometry's content
// width: every entry of `ui.side-panel.sections` that is pinned, or auto while its live rule holds,
// each folded where `ui.side-panel.folded` lists it. Both are read off the Options on every frame,
// so a fold landed by a click, a `/settings` apply or a re-read of the file paints on the next one;
// the parse is memoised by the setting's string ([panelMemo.sectionEntries]).
func (m Model) panelSectionsIn(geometry panelGeometry) []panelSection {
	panelSectionPaints.Add(1)
	entries := m.panelMemo.sectionEntries(string(m.opts.UI.SidePanelSections), parsePanelSections)
	folded := m.panelFoldedSections()
	shown := make([]panelSection, 0, len(entries))
	for _, entry := range entries {
		if entry.Mode == domain.SidePanelModeHidden {
			continue
		}
		section, isLive := m.panelSectionIn(geometry, entry.Section)
		if entry.Mode == domain.SidePanelModeAuto && !isLive {
			continue
		}
		section.kind, section.isPinned = entry.Section, entry.Mode == domain.SidePanelModePinned
		section.isFolded = slices.Contains(folded, entry.Section)
		section.isOpened = slices.Contains(m.panelOpened, entry.Section)
		shown = append(shown, section)
	}
	return shown
}

// parsePanelSections is `ui.side-panel.sections` source read into its entries, the default list
// standing in for one the parse refuses.
func parsePanelSections(source string) []domain.SidePanelEntry {
	entries, err := domain.ParseSidePanelSections(source)
	if err != nil {
		// Unreachable from a running session: the config loader and /settings both refuse a list
		// this parse refuses, so a bad one never reaches the Options. The default list still paints.
		entries, _ = domain.ParseSidePanelSections("")
	}
	return entries
}

// panelSection paints one section at this frame's geometry ([Model.panelSectionIn]), and reports
// whether its live rule holds.
func (m Model) panelSection(section domain.SidePanelSection) (panelSection, bool) {
	return m.panelSectionIn(m.panelGeometry(), section)
}

// panelSectionIn paints one section from the folded state at geometry's content width, and reports
// whether its live rule holds. Every section but sub-agents and mcp reads the run the human is looking at ([Model.viewedRun]) —
// the top-level run outside Run view — and the usage section measures that run's fill as the
// status-line gauge states it ([Model.viewedFill]). Sub-agents lists every run and marks the viewed
// one (ADR 0110 decision 12); mcp reads the process's MCP fold ([sessionView.mcpServers]), which no
// run owns, and is live while any server is not connected (ADR 0111 decision 10). Every body is the
// memo's paint while neither what it shows nor its paint inputs moved: the tasks and mcp Views
// ([panelMemo.tasksSection], [panelMemo.mcpSection]), the sub-agent rows as shown
// ([Model.panelSubAgentsSectionIn]), the usage View and currency ([panelMemo.usageSection]), and
// changed files' own key ([Model.panelFilesSectionIn]).
func (m Model) panelSectionIn(geometry panelGeometry, section domain.SidePanelSection) (panelSection, bool) {
	scope := panelRunKey(m.viewedRun())
	switch section {
	case domain.SidePanelSubAgents:
		return m.panelSubAgentsSectionIn(geometry, scope)
	case domain.SidePanelTasks:
		view := m.panel.Tasks(scope)
		section := m.panelMemo.tasksSection(m.panelPaintKeyIn(geometry), view, func() panelSection {
			paint := func(row sidepanel.TaskRow) string { return m.panelTaskRow(geometry, row) }
			return panelSection{title: "Tasks", summary: view.Summary, body: paintPanelRows(view.Rows, paint)}
		})
		return section, view.IsLive
	case domain.SidePanelChangedFiles:
		return m.panelFilesSectionIn(geometry, scope)
	case domain.SidePanelUsage:
		view := m.panel.Usage(scope).WithFill(m.panelFill())
		key := panelUsageKey{paint: m.panelPaintKeyIn(geometry), view: view, currency: m.currency()}
		section := m.panelMemo.usageSection(key, func() panelSection {
			return panelSection{title: "Usage", summary: view.Summary, isSummaryForClosed: true, body: m.panelUsageRows(geometry, view)}
		})
		return section, view.IsLive
	case domain.SidePanelMCP:
		view := sidepanel.View[sidepanel.MCPServerRow]{Rows: m.mcpServers.Rows(), IsLive: m.mcpServers.IsLive()}
		section := m.panelMemo.mcpSection(m.panelPaintKeyIn(geometry), view, func() panelSection {
			paint := func(row sidepanel.MCPServerRow) string { return m.panelMCPRowIn(geometry, row) }
			return panelSection{title: "MCP", summary: mcpPanelSummary(view.Rows), body: paintPanelRows(view.Rows, paint)}
		})
		return section, view.IsLive
	default:
		return panelSection{}, false
	}
}

// panelSubAgentsSectionIn is the sub-agents section painted at geometry's content width, and whether
// its live rule holds. Its rows are reduced to what they show ([panelSubAgentShown]) — the viewed
// run marked against scope, the spinner frame tinted once for every running row — and the memo's
// paint is reused while those, the summary, the live rule and the paint inputs hold
// ([panelMemo.subAgentsSection]). The section's own rows, which a click resolves its run from
// ([Model.panelStops]), are always this frame's.
func (m Model) panelSubAgentsSectionIn(geometry panelGeometry, scope sidepanel.RunKey) (panelSection, bool) {
	view := m.panel.SubAgents()
	isRunView, spinner := m.inRunView(), ""
	shown := sidepanel.View[panelSubAgentShown]{
		Rows: make([]panelSubAgentShown, 0, len(view.Rows)), Summary: view.Summary, IsLive: view.IsLive,
	}
	for _, row := range view.Rows {
		if spinner == "" && showsPanelSpinner(row) {
			spinner = m.spin.tinted(m.th, m.opts.UI.Spinner, m.opts.UI.SpinnerColor)
		}
		shown.Rows = append(shown.Rows, panelSubAgentShownOf(row, isRunView && row.Run == scope, spinner))
	}
	section := m.panelMemo.subAgentsSection(m.panelPaintKeyIn(geometry), shown, func() panelSection {
		paint := func(row panelSubAgentShown) string { return m.paintPanelSubAgent(geometry, row) }
		return panelSection{title: "Sub-agents", summary: shown.Summary, body: paintPanelRows(shown.Rows, paint)}
	})
	section.subAgents = view.Rows
	return section, view.IsLive
}

// panelFilesSectionIn is the changed-files section for scope painted at geometry's content width, and
// whether its live rule holds: the memo's paint while none of its inputs moved
// ([panelMemo.filesSection]), a fresh walk and paint otherwise — so a frame with no new write, no
// disk re-check landed, and no width, theme or workspace change walks no write log and repaints no
// row.
func (m Model) panelFilesSectionIn(geometry panelGeometry, scope sidepanel.RunKey) (panelSection, bool) {
	key := panelFilesKey{
		state: m.panel, scope: scope, goneSerial: m.panelDisk.goneSerial,
		paint: m.panelPaintKeyIn(geometry), root: m.transcript.ws,
	}
	return m.panelMemo.filesSection(key, func() (panelSection, bool) {
		view := m.changedFileRows(scope)
		paint := func(row sidepanel.FileRow) string { return m.panelFileRowIn(geometry, row) }
		return panelSection{
			title: "Changed files", summary: view.Summary, body: paintPanelRows(view.Rows, paint), files: view.Rows,
		}, view.IsLive
	})
}

// panelRunKey is ref as the side panel keys the Events of its run: [sidepanel.RunOf] over the same
// three values [runOf] reads off an Event's base, so a run's view and its folded state name it alike —
// by run id, or by depth and spawning call for a run recorded before run ids. The top-level run's
// zero ref is the zero key.
func panelRunKey(ref runRef) sidepanel.RunKey {
	return sidepanel.RunOf(domain.EventBase{Depth: ref.depth, CallID: ref.spawn, RunID: ref.id})
}

// panelFill is the usage section's fill: the gauge's own ([Model.viewedFill]), and none where the
// gauge states none.
func (m Model) panelFill() sidepanel.Fill {
	usage, ok := m.viewedFill()
	if !ok {
		return sidepanel.Fill{}
	}
	return sidepanel.Fill{Used: usage.Used, Window: usage.Limit, IsEstimate: usage.Estimated}
}

// paintPanelRows paints each of a section's rows with paint.
func paintPanelRows[R any](rows []R, paint func(R) string) []string {
	painted := make([]string, 0, len(rows))
	for _, row := range rows {
		painted = append(painted, paint(row))
	}
	return painted
}

// panelRow lays one body row out: lead (painted, measured as it stands — [Model.panelBodyLeadIn]),
// then text — clipped with an ellipsis to the room left
// ([Model.panelTextRoom]) — painted in style, then right (painted) flush against the column's right
// edge, one blank cell at least from the text. On a narrow column the lead and the right-hand facts
// alone can outrun the room: the pad then floors at nothing and the row runs long, for
// sidePanelColumn's squareLine to cut. geometry is the frame's the row is painted at.
func (m Model) panelRow(geometry panelGeometry, lead, text string, style lipgloss.Style, right string) string {
	room := m.panelTextRoomIn(geometry, lead, right)
	text = truncateToWidth(m.th, text, room)
	row := lead + style.Render(text)
	if right == "" {
		return row
	}
	return row + strings.Repeat(" ", max(0, room-m.th.measure.Width(text)+1)) + right
}

// panelTextRoom is the cells a body row's text has between lead and right at this frame's geometry
// ([Model.panelTextRoomIn]).
func (m Model) panelTextRoom(lead, right string) int {
	return m.panelTextRoomIn(m.panelGeometry(), lead, right)
}

// panelTextRoomIn is the cells a body row's text has between lead and right (both painted, right
// empty for none): geometry's content width less the lead, and less the right-hand facts and the
// blank cell before them. It goes negative on a column too narrow for the lead and facts alone.
func (m Model) panelTextRoomIn(geometry panelGeometry, lead, right string) int {
	room := geometry.contentWidth - m.th.measure.Width(lead)
	if right != "" {
		room -= m.th.measure.Width(right) + 1
	}
	return room
}

// panelBodyLeadIn is a body row's lead at geometry: the body indent ([panelChrome.indent]) — its first cell
// holding marker (painted, or empty for none) — then glyph (painted, or empty for a blank lead) in
// a lead cell the panel-wide lead width wide ([Model.panelLeadWidth]), padded on the right, then
// one blank cell. Every section's body rows but usage's ([Model.panelUsageRows]) are led by it, so
// their text starts in one column across the column, and a marker in the indent costs no width and
// moves no column. On a column so
// narrow the indent has yielded too few cells for the marker ([Model.panelChrome]) the marker and a
// blank cell follow the lead instead, so the row still wears it.
func (m Model) panelBodyLeadIn(geometry panelGeometry, marker, glyph string) string {
	indent, markerWidth := geometry.chrome.indent, m.th.measure.Width(marker)
	pad := max(0, m.panelLeadWidth()-m.th.measure.Width(glyph))
	lead := glyph + strings.Repeat(" ", pad) + " "
	switch {
	case marker == "":
		return strings.Repeat(" ", indent) + lead
	case markerWidth > indent:
		return strings.Repeat(" ", indent) + lead + marker + " "
	default:
		return marker + strings.Repeat(" ", indent-markerWidth) + lead
	}
}

// panelHeaderRow is a section's header: `<pin> <Title> (<summary>) ╌ ▼`, led by its pin glyph — ●
// while the section is pinned, ○ while it is auto — on the column's first content cell
// ([Model.panelPinX]), its dashed leader running to the fold's state indicator at the column's
// right edge: ▼ while isOpen, the glyph set's ▶ while the section has body rows the column is not
// showing, whether the human folded it or the overflow squeezed it ([panelLine]). It is the
// transcript's header row (umbrellaHeader):
// the same leader arithmetic ([leaderRowIn]) in the same `tool-leader` dots, and the indicator in
// the same field ([indicatorRow], [toolRowCells]), so a panel header folds like a tool block. It is
// laid out across geometry's content width. An open usage section's header leaves its summary out,
// since the first body row states the same percentage ([Model.panelFillRow]).
func (m Model) panelHeaderRow(geometry panelGeometry, section panelSection, isOpen bool) string {
	text := section.title
	if section.summary != "" && !(isOpen && section.isSummaryForClosed) {
		text += " (" + section.summary + ")"
	}
	pin := m.th.glyphs.panelOpen
	if section.isPinned {
		pin = m.th.glyphs.panelPinned
	}
	width := geometry.contentWidth
	row := leaderRowIn(m.th, text, panelTitlePaint(m.th, section.title), branchSummary{}, pin+" ", paintPanelPin,
		toolRowCells(m.th, width), isOpen, noRemainder)
	return indicatorRow(m.th, row, width, stateIndicator(m.th, isOpen))
}

// panelTitlePaint paints a header's title and summary as the transcript paints a type row's label
// and count ([typeRowPaint]): the title bold in `toolLabel`, and whatever the clip left after it —
// the parenthesised summary, whole or cut — in `toolIndicator`'s muted tone, not bold. A clip that
// cut into the title itself leaves no summary, so the whole of it is the label.
func panelTitlePaint(th theme, title string) func(string) string {
	return func(clipped string) string {
		if rest, ok := strings.CutPrefix(clipped, title); ok && rest != "" {
			return th.toolLabel.Render(title) + th.toolIndicator.Render(rest)
		}
		return th.toolLabel.Render(clipped)
	}
}

// paintPanelPin paints a header's pin glyph — the marker [leaderRowIn] leads the header row with —
// in the faint tone, open or folded alike.
func paintPanelPin(th theme, marker string, _ bool) string {
	return th.statusFaint.Render(marker)
}

// panelSubAgentRow is one delegation: its phase glyph — the status line's spinner frame while it
// runs, in the status line's colour loop — its name, and its phase, elapsed time and context fill.
// The glyph sits in the panel-wide lead cell ([Model.panelBodyLeadIn]), so every row's name starts in
// one column whatever the spinner style. A run waiting on an approval,
// showing or queued, reads `waiting` under the glyph set's waiting mark in the warning tone, in
// place of its queued or running glyph (ADR 0111 decision 11); the fold only ever sets Waiting on
// an active row, so a done or failed row keeps its own mark. The run Run view shows (isViewed) is
// marked as the current task is: `▸` in the first cell of its body indent, and its name, both in
// the current task's style. The phase word speaks in the transcript's outcome tones
// ([summaryStyle]): `done` in `successMark`, `failed` in `errorText` like its `✗`, and the
// unfinished phases faint like the elapsed time and fill after them. It is painted at this frame's
// geometry ([Model.panelSubAgentRowIn]).
func (m Model) panelSubAgentRow(row sidepanel.SubAgentRow, isViewed bool) string {
	return m.panelSubAgentRowIn(m.panelGeometry(), row, isViewed)
}

// panelSubAgentRowIn is the delegation row [Model.panelSubAgentRow] describes, painted at geometry.
func (m Model) panelSubAgentRowIn(geometry panelGeometry, row sidepanel.SubAgentRow, isViewed bool) string {
	spinner := ""
	if showsPanelSpinner(row) {
		spinner = m.spin.tinted(m.th, m.opts.UI.Spinner, m.opts.UI.SpinnerColor)
	}
	return m.paintPanelSubAgent(geometry, panelSubAgentShownOf(row, isViewed, spinner))
}

// showsPanelSpinner reports whether row's glyph cell draws the spinner frame: a running row that is
// not waiting on an approval.
func showsPanelSpinner(row sidepanel.SubAgentRow) bool {
	return row.Phase == sidepanel.PhaseRunning && !row.Waiting
}

// panelSubAgentShownOf is row as its painted row shows it ([panelSubAgentShown]), isViewed where it
// is the run Run view shows; spinner is the tinted frame, kept only where row draws it
// ([showsPanelSpinner]).
func panelSubAgentShownOf(row sidepanel.SubAgentRow, isViewed bool, spinner string) panelSubAgentShown {
	shown := panelSubAgentShown{
		name: row.Name, phase: row.Phase, isWaiting: row.Waiting, fill: row.Fill.Percent(), isViewed: isViewed,
	}
	if row.Elapsed > 0 {
		shown.elapsed = panelElapsed(row.Elapsed)
	}
	if showsPanelSpinner(row) {
		shown.spinner = spinner
	}
	return shown
}

// paintPanelSubAgent paints a delegation row as [Model.panelSubAgentRow] describes it, from what it
// shows, at geometry.
func (m Model) paintPanelSubAgent(geometry panelGeometry, row panelSubAgentShown) string {
	var glyph, phase string
	tone := m.th.statusFaint
	switch {
	case row.isWaiting:
		glyph, phase = m.th.panelWaiting.Render(m.th.glyphs.waiting), "waiting"
	case row.phase == sidepanel.PhaseQueued:
		glyph, phase = m.th.statusFaint.Render(m.th.glyphs.panelOpen), "queued"
	case row.phase == sidepanel.PhaseRunning:
		glyph, phase = row.spinner, "running"
	case row.phase == sidepanel.PhaseDone:
		glyph, phase, tone = m.th.successMark.Render(m.th.glyphs.done), "done", m.th.successMark
	default:
		glyph, phase, tone = m.th.errorText.Render(m.th.glyphs.failure), "failed", m.th.errorText
	}
	fill := ""
	if row.fill > 0 {
		fill = strconv.Itoa(row.fill) + "%"
	}
	// The phase word leads the fixed-width facts, so its tone ends where the word does and the
	// padding, elapsed time and fill after it stay faint.
	laidOut := fmt.Sprintf(subAgentFactsFormat, phase, row.elapsed, fill)
	facts := tone.Render(phase) + m.th.statusFaint.Render(laidOut[len(phase):])
	marker, style := "", lipgloss.NewStyle()
	if row.isViewed {
		marker, style = m.th.panelCurrent.Render(m.th.glyphs.panelCurrent), m.th.panelCurrent
	}
	return m.panelRow(geometry, m.panelBodyLeadIn(geometry, marker, glyph), row.name, style, facts)
}

// panelLeadWidth is the width of a body row's lead cell, in every section but usage, which has none
// ([panelUsageLead]): the widest of the active spinner style's frame as the glyph set draws it and
// the one-cell marks a lead can hold
// (queued, waiting, done, failed, the current task's ▸, a delegated write's ↳), so a two-cell
// spinner widens every row's lead rather than shoving its own name one column right of the rest,
// and those sections' text starts in one column.
func (m Model) panelLeadWidth() int {
	width := m.spin.width(m.th, m.opts.UI.Spinner)
	glyphs := m.th.glyphs
	marks := []string{
		glyphs.panelOpen, glyphs.waiting, glyphs.done, glyphs.failure, glyphs.panelCurrent, glyphs.panelDelegated,
	}
	for _, mark := range marks {
		width = max(width, m.th.measure.Width(mark))
	}
	return width
}

// panelMCPRow is one MCP server: its name behind a blank body lead ([Model.panelBodyLeadIn]), then
// `state · N tools` right-aligned at the column's edge as every section's facts are ([Model.panelRow]),
// the count left off while no connection serves ([mcpPanelServes]). The state is faint, `failed` in
// `errorText` as /mcp paints it ([popupRowFailed]). The name is clipped first so the state and count
// stay in view; on a column too narrow even for them the row runs long, for sidePanelColumn's
// squareLine to cut. The name is untrusted text: the fold strips it and this strips it again, which
// is idempotent. It is painted at this frame's geometry ([Model.panelMCPRowIn]).
func (m Model) panelMCPRow(row sidepanel.MCPServerRow) string {
	return m.panelMCPRowIn(m.panelGeometry(), row)
}

// panelMCPRowIn is the MCP server row [Model.panelMCPRow] describes, painted at geometry.
func (m Model) panelMCPRowIn(geometry panelGeometry, row sidepanel.MCPServerRow) string {
	facts := m.th.statusFaint.Render(string(row.Phase))
	if row.Phase == domain.MCPServerFailed {
		facts = m.th.errorText.Render(string(row.Phase))
	}
	if mcpPanelServes(row) {
		facts += m.th.statusFaint.Render(sidePanelPartSeparator + plural(row.Tools, "tool"))
	}
	lead := m.panelBodyLeadIn(geometry, "", "")
	return m.panelRow(geometry, lead, firstLine(stripEscapes(row.Server)), lipgloss.NewStyle(), facts)
}

// mcpPanelServes reports whether a connection serves row's server, so its tool count means
// something: a connected one, a failed reconnect whose previous connection was kept, or a reconnect
// still dialling with the previous connection's tools in hand ([sidepanel.MCPServerRow.Tools]).
func mcpPanelServes(row sidepanel.MCPServerRow) bool {
	return row.Phase == domain.MCPServerConnected || (row.Phase == domain.MCPServerFailed && row.Kept) || row.Tools > 0
}

// mcpPanelPhases is the order mcpPanelSummary counts the phases that are not connected in.
var mcpPanelPhases = []domain.MCPServerPhase{
	domain.MCPServerDialling, domain.MCPServerFailed, domain.MCPServerDisconnected,
}

// mcpPanelSummary is the mcp header's summary: how many servers are not connected, by phase
// (`1 failed`, `2 dialling · 1 failed`), and nothing while every server is connected.
func mcpPanelSummary(servers []sidepanel.MCPServerRow) string {
	parts := make([]string, 0, len(mcpPanelPhases))
	for _, phase := range mcpPanelPhases {
		n := 0
		for _, server := range servers {
			if server.Phase == phase {
				n++
			}
		}
		if n > 0 {
			parts = append(parts, strconv.Itoa(n)+" "+string(phase))
		}
	}
	return strings.Join(parts, sidePanelPartSeparator)
}

// panelElapsed is a sub-agent row's elapsed time in at most six columns, the width of
// subAgentFactsFormat's elapsed field: the status line's clock form (formatElapsed: `38s`,
// `59:59s`) below an hour, then hours and minutes (`1h02m` to `23h59m`), then days and hours
// (`1d02h`), clamped at `99d23h`. The status line keeps formatElapsed's `01:02:03s` — it has the
// room; the column does not, and an overflowing field would push the row's facts out of line.
func panelElapsed(d time.Duration) string {
	secs := int(d / time.Second)
	switch {
	case secs < secondsPerHour:
		return formatElapsed(d)
	case secs < secondsPerDay:
		return fmt.Sprintf("%dh%02dm", secs/secondsPerHour, secs%secondsPerHour/secondsPerMinute)
	case secs/secondsPerDay > panelElapsedMaxDays:
		return fmt.Sprintf("%dd%02dh", panelElapsedMaxDays, secondsPerDay/secondsPerHour-1)
	default:
		return fmt.Sprintf("%dd%02dh", secs/secondsPerDay, secs%secondsPerDay/secondsPerHour)
	}
}

// panelTaskRow is one task: done, the current one (the first unfinished, marked ▸), or still open.
// The text is the model's own, so it is escape-stripped and cut to its first line. It is painted
// at geometry.
func (m Model) panelTaskRow(geometry panelGeometry, row sidepanel.TaskRow) string {
	text := firstLine(stripEscapes(row.Text))
	glyph, style := m.th.statusFaint.Render(m.th.glyphs.panelOpen), lipgloss.NewStyle()
	switch {
	case row.IsDone:
		glyph, style = m.th.successMark.Render(m.th.glyphs.done), m.th.statusFaint
	case row.IsCurrent:
		glyph, style = m.th.panelCurrent.Render(m.th.glyphs.panelCurrent), m.th.panelCurrent
	}
	return m.panelRow(geometry, m.panelBodyLeadIn(geometry, "", glyph), text, style, "")
}

// panelFileRow is one changed file: ↳ in its lead when a sub-agent wrote it (blank otherwise), its
// path, relative to the workspace where it lies inside it and trimmed from the left to the room
// the row has, then the `+N −M` its Edit regions add up to, in `toolMarker` as the transcript's
// outcome slot paints a diff's counts ([summaryStyle]). It is painted at this frame's geometry
// ([Model.panelFileRowIn]).
func (m Model) panelFileRow(row sidepanel.FileRow) string {
	return m.panelFileRowIn(m.panelGeometry(), row)
}

// panelFileRowIn is the changed-file row [Model.panelFileRow] describes, painted at geometry.
func (m Model) panelFileRowIn(geometry panelGeometry, row sidepanel.FileRow) string {
	glyph := ""
	if row.IsDelegated {
		glyph = m.th.statusFaint.Render(m.th.glyphs.panelDelegated)
	}
	lead, right := m.panelBodyLeadIn(geometry, "", glyph), ""
	if row.HasStat {
		right = m.th.toolMarker.Render(diffCounts(row.Stat.Added, row.Stat.Removed))
	}
	path := m.transcript.ws.shorten(firstLine(stripEscapes(row.Path)))
	room := m.panelTextRoomIn(geometry, lead, right)
	return m.panelRow(geometry, lead, trimPathLeft(m.th, path, room), lipgloss.NewStyle(), right)
}

// trimPathLeft cuts path from the left, a whole component at a time, behind `…` and the separator
// it cut at until it fits room; a final component too long even alone is clipped from its right
// with an ellipsis.
func trimPathLeft(th theme, path string, room int) string {
	if th.measure.Width(path) <= room {
		return path
	}
	rest := path
	for {
		cut := strings.IndexAny(rest, `/\`)
		if cut < 0 {
			return truncateToWidth(th, rest, room)
		}
		separator := rest[cut : cut+1]
		rest = rest[cut+1:]
		if trimmed := sidePanelPathElision + separator + rest; th.measure.Width(trimmed) <= room {
			return trimmed
		}
	}
}

// panelUsageRows is the usage section's body: the fill's figures, the bar that draws them, the
// system / tools / history split, the prompt and completion tokens, the cached share of the prompt
// and the cost — each row only where the reading has it. No usage row has a status glyph, so they
// are led by the body indent alone ([panelUsageLead]) and start where the other sections' glyphs do.
// The figures read as the status-line gauge's do ([contextUsage.view]),
// their percentage clamped by the same helper; the bar has the next row to itself
// ([Model.panelBarRow]), a body row like any other, so the overflow counts it and never drops it to
// keep the section open. The split row's words wear the bar's colours ([panelUsageShares]), so it
// reads as the bar's legend. The other rows take /usage's words and leave a zero figure out
// (layout.md, "The /usage popup"). They are painted at geometry.
func (m Model) panelUsageRows(geometry panelGeometry, view sidepanel.UsageView) []string {
	plain, lead := lipgloss.NewStyle(), panelUsageLead(geometry)
	shares := panelUsageShares(m.th, view)
	rows := make([]string, 0, 6)
	if fill := view.Fill; fill.Window > 0 && fill.Used > 0 {
		rows = append(rows, m.panelFillRow(geometry, lead, fill))
		if bar := m.panelBarRow(geometry, lead, fill, shares); bar != "" {
			rows = append(rows, bar)
		}
	}
	if view.HasSplit {
		if split := panelParts(shares...); split != "" {
			rows = append(rows, m.panelRow(geometry, lead, split, plain, ""))
		}
	}
	totals := view.Totals
	if totals.Calls > 0 {
		if spent := panelParts(panelFigure{label: "prompt", count: totals.PromptTokens}, panelFigure{label: "completion", count: totals.CompletionTokens}); spent != "" {
			rows = append(rows, m.panelRow(geometry, lead, spent, plain, ""))
		}
	}
	if totals.PromptTokens > 0 && totals.CachedPromptTokens > 0 {
		cached := totals.CachedPromptTokens * percentCap / totals.PromptTokens
		rows = append(rows, m.panelRow(geometry, lead, "cached "+strconv.Itoa(cached)+"%", plain, ""))
	}
	if spend := spendText(totals, m.currency()); spend != "" {
		rows = append(rows, m.panelRow(geometry, lead, "cost "+spend, plain, ""))
	}
	return rows
}

// panelUsageLead is a usage row's lead at geometry: the body indent ([panelChrome.indent]), with no
// lead cell after it.
func panelUsageLead(geometry panelGeometry) string {
	return strings.Repeat(" ", geometry.chrome.indent)
}

// panelFillRow is the usage section's fill row: `<used>/<window> <pct>%` — `~` before an estimate —
// the status-line gauge's own figures. It is painted at geometry.
func (m Model) panelFillRow(geometry panelGeometry, lead string, fill sidepanel.Fill) string {
	approx := ""
	if fill.IsEstimate {
		approx = "~"
	}
	figures := fmt.Sprintf("%s%s/%s %d%%", approx, format.Tokens(fill.Used), format.Tokens(fill.Window),
		sidepanel.ClampedPercent(fill.Used, fill.Window))
	return m.panelRow(geometry, lead, figures, m.th.statusFaint, "")
}

// panelBarRow is the usage section's bar row: the fill drawn across the row's whole text room
// ([Model.panelTextRoomIn]), so the bar follows the column's width. With fewer than gaugeWidth cells
// of room there is no bar row (""), and the figures above it stand alone. shares divide its filled
// cells ([renderPanelGaugeBar]). It is painted at geometry.
func (m Model) panelBarRow(geometry panelGeometry, lead string, fill sidepanel.Fill, shares []panelFigure) string {
	room := m.panelTextRoomIn(geometry, lead, "")
	if room < gaugeWidth {
		return ""
	}
	return lead + renderPanelGaugeBar(m.th, fill.Used, fill.Window, room, shares)
}

// panelFigure is one labelled count of a usage row (`prompt 4k`), its label painted in ink; the
// zero ink leaves it in the row's own tone.
type panelFigure struct {
	label string
	count int
	ink   lipgloss.Style
}

// panelUsageShares is what fills the context window by type — system, tools, history — in the order
// and the colours the usage section's bar and its split row both draw them in. History comes last,
// so a view without a split, its counts all zero, fills the bar in the gauge's own colour
// ([divideGaugeCells]).
func panelUsageShares(th theme, view sidepanel.UsageView) []panelFigure {
	return []panelFigure{
		{label: "sys", count: view.System, ink: th.gaugeSystem},
		{label: "tools", count: view.Tools, ink: th.gaugeTools},
		{label: "hist", count: view.History, ink: th.gaugeFill.UnsetBackground()},
	}
}

// panelParts spells figures as one usage row's facts parted by sidePanelPartSeparator
// (`prompt 4k · completion 300`), each label in its figure's ink and each count in the gauge's
// coarse form. A zero count leaves its figure out, as a zero leaves its /usage cell empty: a row
// states what was spent, and a `0` is a figure the reader has to scan past. Every count zero is no
// row at all ("").
func panelParts(figures ...panelFigure) string {
	parts := make([]string, 0, len(figures))
	for _, f := range figures {
		if text := format.Tokens(f.count); text != "" {
			parts = append(parts, f.ink.Render(f.label)+" "+text)
		}
	}
	return strings.Join(parts, sidePanelPartSeparator)
}

// panelTargetKind is what a click on one cell of the column does (docs/layout/side-panel-layout.md,
// "Pointer").
type panelTargetKind int

const (
	panelTargetNone  panelTargetKind = iota // the `+N more` row, a blank cell: nothing
	panelTargetPin                          // a header's pin glyph: toggle pinned ↔ auto, written back
	panelTargetFold                         // a header anywhere but its pin glyph: fold ↔ open, written back
	panelTargetRun                          // a sub-agent row: open that run's Run view
	panelTargetBlock                        // a task or changed-file row: unfold its block and scroll to it
	panelTargetUsage                        // a usage row: open /usage
	panelTargetMCP                          // an mcp row: open /mcp
)

// panelTarget is one column cell's click: what it does, and what it does it to — the section a pin
// or a fold toggles, or the transcript entry a run row opens or a block row unfolds, with the run whose view
// shows that block.
type panelTarget struct {
	kind     panelTargetKind
	section  domain.SidePanelSection
	isPinned bool
	isOpen   bool // a fold's section reads open at its header ([panelLine]): the click folds it
	entry    int
	run      runRef
}

// panelCell reports whether (x, y) is one of the column's cells: within the painted column's width
// of the window's right edge ([Model.panelPaintWidth] — right of the transcript slot while docked,
// over the transcript's right edge while overlaid), on a row above the session-name rule — the row
// bound of the frame m composes ([Model.frameSpans]). The column is checked first, so a cell off it
// composes no frame. It reads the geometry alone and never paints a section: the wheel asks it
// rather than the hit-test ([Model.panelHitAt]), so a notch over the column paints nothing.
func (m Model) panelCell(x, y int) bool {
	geometry := m.framedPanelGeometry()
	return geometry.onColumn(x) && geometry.cell(x, y, m.frameSpans().slotBottom)
}

// panelPinX is the window column of a header's pin glyph: the painted column's first content cell,
// its left edge ([Model.panelPaintWidth]) past the left chrome ([Model.panelLeftChrome]). It reads
// the painted column, never the slot: under the overlay the slot is the whole window, and the pin
// sits over the transcript's right edge.
func (m Model) panelPinX() int {
	return m.panelGeometry().pinX
}

// panelTargetAt answers what a click at (x, y) does on the column of the frame m composes (pre in
// the click chain, which carries that frame's spans), and whether (x, y) is a column cell at all. A
// cell is claimed whether or not it targets anything, so no click on the column falls through to
// the panes or the transcript under it; the hover shape asks the same question (pointershape.go),
// so the pointer promises a click exactly where one acts. It is the panel hit-test's target and
// cell ([Model.panelHitAt], [panelFrame.at]): a body row resolves to its stop's target, a header row
// to its pin stop's toggle on the lead pin glyph's cell and its title stop's fold toggle on every
// other cell, and a row no stop spans to nothing.
func (m Model) panelTargetAt(x, y int) (panelTarget, bool) {
	hit := m.panelHitAt(x, y)
	return hit.target, hit.isCell
}

// panelRunHeadAt is where the delegation heading run sits in the transcript, −1 where none does.
func (m Model) panelRunHeadAt(run sidepanel.RunKey) int {
	entries := m.transcript.entries
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].headsRun() && panelRunKey(entries[i].spawned()) == run {
			return i
		}
	}
	return -1
}

// panelTaskCardAt is where the viewed run's latest task-list card sits: the card the task section
// reads, since each task-list call replaces the list.
func (m Model) panelTaskCardAt() (int, bool) {
	entries, scope := m.transcript.entries, m.viewedRun()
	for i := len(entries) - 1; i >= 0; i-- {
		if entries[i].tool.collapsesToHeader && entries[i].run() == scope {
			return i, true
		}
	}
	return -1, false
}

// panelWriteAt is where the tool block of row's latest write sits: the call of that id in the run
// that landed it, and only where the view could show it — the viewed run's own, or a run with a
// head to open.
func (m Model) panelWriteAt(row sidepanel.FileRow) (int, bool) {
	if row.CallID == "" {
		return -1, false
	}
	entries := m.transcript.entries
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.kind != entryToolCall || e.callID != row.CallID || panelRunKey(e.run()) != row.Run {
			continue
		}
		if run := e.run(); run != m.viewedRun() && run != (runRef{}) {
			if _, ok := runHeadAt(entries, run); !ok {
				return -1, false
			}
		}
		return i, true
	}
	return -1, false
}

// handleSidePanelClick answers a left-click on the column, asked before every other region of the
// click chain: the column claims each of its cells, and a click there drops the prompt's and the
// transcript's selections, so nothing under it — a pane's row, a block's header, a drag anchor —
// is reached through it. A press on the grip — the separator or the cell right of it — starts a
// resize drag ([panelDrag]) and follows no target, unless it is the second press of a double-click
// ([Model.panelDoubleClicked]), which resets the width instead and starts nothing; elsewhere a
// target acts on the press (followPanelTarget), and a cell that targets nothing is claimed and does
// nothing. pre is the pre-click frame the chain reads geometry off; the cell, the grip and the
// target are its one hit-test's answer ([Model.panelHitAt]).
func (m Model) handleSidePanelClick(pre Model, msg tea.MouseClickMsg) (tea.Model, tea.Cmd, bool) {
	hit := pre.panelHitAt(msg.X, msg.Y)
	if !hit.isCell {
		return m, nil, false
	}
	m.sel, m.transcriptSel = fieldSel{}, transcriptSel{}
	if hit.isGrip {
		at := m.now()
		if m.panelDoubleClicked(at) {
			m.panelDrag = panelDrag{}
			return m.resetPanelWidth(), nil, true
		}
		return m.startPanelDrag(hit.grab, at), nil, true
	}
	next, cmd := m.followPanelTarget(hit.target)
	return next, cmd, true
}

// panelDrag is a resize drag of the column's separator (adr-0110-amend-1108 (b)): armed by a press
// on the grip ([Model.panelGripAt]), moved by the held-button motions after it
// ([Model.dragPanelSeparator]) and ended by the release ([Model.endPanelDrag]) or by a resize that
// hides the column ([Model.abandonHiddenPanelDrag]). Plain values, so it rides the value-copied
// Model (ADR 0011).
type panelDrag struct {
	// active is true from the press on the grip until the drag ends.
	active bool
	// grabOffset is the pointer's column less the separator's at the press: 0 on the separator, 1 on
	// the cell right of it — kept, so the separator stays that far left of the pointer however it moves.
	grabOffset int
	// startWidth is the painted width at the press ([Model.panelWidth]): the release writes only a
	// width that differs from it.
	startWidth int
	// startStored is `ui.side-panel.width` as it stood at the press, put back by a drag that ends at
	// startWidth or is abandoned, so a stored width the window clamps is never rewritten by a drag
	// that changed nothing.
	startStored domain.SidePanelWidth
	// moved is true once a motion of this drag has moved the separator, even back where it began:
	// such a drag was a resize, never the first press of a double-click.
	moved bool
	// pressedAt is when the press that armed this drag landed ([Model.now]). The release of a drag
	// that never moved keeps it, so a second press within [panelDoubleClick] reads as a
	// double-click; every other end zeroes it.
	pressedAt time.Time
	// target is the clamped width the latest motion landed, not yet applied: the settle
	// ([panelDragSettleMsg]) or the release applies it, so a burst of queued motions costs one
	// relayout at the latest width (adr-0110-amend-1123). Read only while settling is true.
	target int
	// settling is true while a [panelDragSettleMsg] is in flight for this drag: a motion then only
	// moves target, and schedules no second settle.
	settling bool
}

// panelDragSettleMsg applies a separator drag's latest target width ([panelDrag].target), so the
// repaint tail relayouts the frame once for every motion queued ahead of it (adr-0110-amend-1123).
// It is inert unless the drag it was scheduled for is still active with a target pending: it can
// land after the release applied the target, or after a resize abandoned the drag.
type panelDragSettleMsg struct{}

// settlePanelDrag is the Cmd a separator drag's first unsettled motion returns. It sends its Msg
// at once: the motions already queued fold before it, and the latest of them is what it applies.
func settlePanelDrag() tea.Msg { return panelDragSettleMsg{} }

// panelDoubleClick is the longest gap between two presses on the grip that reads as a double-click
// (adr-0110-amend-1108 (b)).
const panelDoubleClick = 500 * time.Millisecond

// panelDoubleClicked reports whether a press on the grip at time at is the second press of a
// double-click: the first armed a drag that ended without moving the separator, no longer than
// [panelDoubleClick] before it.
func (m Model) panelDoubleClicked(at time.Time) bool {
	first := m.panelDrag.pressedAt
	return !m.panelDrag.active && !first.IsZero() && at.Sub(first) <= panelDoubleClick
}

// panelGripAt answers whether column x of a press already on the column ([Model.panelTargetAt]) is
// its grip — the separator or the one cell right of it ([sidePanelGripWidth]), whatever the gutter
// yields, so the lead pin cell is never one — and how far right of the separator it is.
// Watching changes nothing here: the width is the viewer's own preference, not the watched
// session's, so the grip drags and resets while watching as it does outside one.
// The overlay has no grip at all (ADR 0111 D7): the separator belongs to the docked column, and an
// overlay the window cannot dock has no width a drag could set.
func (m Model) panelGripAt(x int) (grab int, isGrip bool) {
	return m.panelGeometry().gripAt(x)
}

// startPanelDrag arms a separator drag grabbed grab columns right of the separator at time at,
// recording the press-time widths the release and an abandon read.
func (m Model) startPanelDrag(grab int, at time.Time) Model {
	m.panelDrag = panelDrag{
		active:      true,
		grabOffset:  grab,
		startWidth:  m.panelWidth(),
		startStored: m.opts.UI.SidePanelWidth,
		pressedAt:   at,
	}
	return m
}

// dragPanelSeparator moves the separator of an active drag to the pointer's column x less the grab
// offset, clamped as a set width ([Model.clampPanelWidth]) — a drag sets the width it lands. The
// width is recorded as the drag's target, not applied: the first motion that moves it off the
// width standing schedules one [panelDragSettleMsg], and every motion folded before that Msg lands
// only moves the target, so a burst of queued motions costs one relayout at the latest width
// (adr-0110-amend-1123). A motion is never a repaint itself ([settleFrame]); a pointer held past a
// limit moves no target, so a stored width the window clamps stays untouched.
func (m Model) dragPanelSeparator(x int) (Model, tea.Cmd) {
	width := m.clampPanelWidth(m.width-(x-m.panelDrag.grabOffset), true)
	if m.panelDrag.settling {
		if width != m.panelDrag.target {
			m.panelDrag.target = width
			m.panelDrag.moved = true
		}
		return m, nil
	}
	if width == m.panelWidth() {
		return m, nil
	}
	m.panelDrag.target, m.panelDrag.settling, m.panelDrag.moved = width, true, true
	return m, settlePanelDrag
}

// foldPanelDragSettle applies the target of the drag a [panelDragSettleMsg] was scheduled for, and
// Update's repaint tail lays the frame out at it; the Msg is inert once the drag ended or its target
// was applied.
func (m Model) foldPanelDragSettle() Model {
	if !m.panelDrag.active || !m.panelDrag.settling {
		return m
	}
	return m.applyPanelDragTarget()
}

// applyPanelDragTarget applies an active drag's pending target and clears it. It changes the stored
// width only when the target differs from the one painted, so a drag that came back to a clamped
// stored width leaves it as it stood.
func (m Model) applyPanelDragTarget() Model {
	if !m.panelDrag.settling {
		return m
	}
	if m.panelDrag.target != m.panelWidth() {
		m.opts.UI.SidePanelWidth = domain.StatedSidePanelWidth(m.panelDrag.target)
	}
	m.panelDrag.target, m.panelDrag.settling = 0, false
	return m
}

// endPanelDrag ends an active separator drag on the release, applying any target a settle has not
// yet ([Model.applyPanelDragTarget]): a painted width that differs from the press's is written as
// `ui.side-panel.width` ([Model.setPanelWidth]), once; one that does not puts the press-time stored
// width back and writes nothing. A drag that never moved the separator keeps its press time, the
// first half of a double-click ([Model.panelDoubleClicked]).
func (m Model) endPanelDrag() Model {
	m = m.applyPanelDragTarget()
	drag := m.panelDrag
	m.panelDrag = panelDrag{}
	if !drag.moved {
		m.panelDrag.pressedAt = drag.pressedAt
	}
	width := m.panelWidth()
	if width == drag.startWidth {
		m.opts.UI.SidePanelWidth = drag.startStored
		return m
	}
	return m.setPanelWidth(width)
}

// abandonHiddenPanelDrag ends an active separator drag without a write when the window no longer
// shows the column — the resize that hid it took the separator from under the pointer — and puts
// the press-time stored width back.
func (m *Model) abandonHiddenPanelDrag() {
	if !m.panelDrag.active || m.panelShown() {
		return
	}
	m.opts.UI.SidePanelWidth = m.panelDrag.startStored
	m.panelDrag = panelDrag{}
}

// setPanelWidth sets `ui.side-panel.width` and writes it back through the gestures' one door
// (persistUIPref): the column moves first, a landed write is journalled, a failed one speaks as
// one transcript error naming the key and the width stands for the session, and a nil seam changes
// the session alone (ADR 0031).
func (m Model) setPanelWidth(width int) Model {
	m.opts.UI.SidePanelWidth = domain.StatedSidePanelWidth(width)
	return m.persistUIPref(uiPrefWrite{key: domain.UIKeySidePanelWidth, value: strconv.Itoa(width)})
}

// resetPanelWidth returns `ui.side-panel.width` to its default — the double-click on the grip
// (adr-0110-amend-1108 (b)) and `/panel width reset` — as a reset through the gestures' one door
// (persistUIPref), which removes the key's line rather than writing the default into it (ADR 0035),
// with setPanelWidth's contract otherwise: the column moves first, a landed reset is journalled as
// the reset it is, a failed one speaks as one transcript error naming the key and the default
// stands for the session, and a nil seam changes the session alone (ADR 0031). The session lands
// the unset width, which [Model.configuredPanelWidth] resolves to the default, never a stated
// default: a reset width is one nobody chose. The journal keeps the default's number, the text the
// width's row reads.
func (m Model) resetPanelWidth() Model {
	m.opts.UI.SidePanelWidth = domain.SidePanelWidth{}
	return m.persistUIPref(uiPrefWrite{key: domain.UIKeySidePanelWidth, reset: true})
}

// followPanelTarget does what a click on target means: a pin toggles its section between pinned
// and auto, a sub-agent row opens its Run view, a task or changed-file row unfolds that one block
// — never the shared task-list fold, whose toggle writes `ui.task-list-open`, nor the shared Tools
// umbrella fold, whose toggle writes `ui.tools-open`: a folded umbrella holding it opens alone —
// and scrolls it into view (opening the run that holds it first), a usage row opens /usage and an mcp row opens /mcp.
// ⏎ on the row's stop in navigation mode is the same call ([panelRegion.activate]), so the
// click and the key cannot come to mean different things.
//
// Under a modal pane ([Model.modalPaneOpen]) no target acts: the pane owns the keyboard, and a
// detail view or a settings write under it would change what the human is answering. And while
// watching, a pin is refused with the watch flash ([Model.watchRefusal]): the watch is read-only,
// so the column it shows writes nothing back (ADR 0111). A fold is not: like a task-list card's, it
// is the viewer's own preference, so it toggles and writes while watching too.
func (m Model) followPanelTarget(target panelTarget) (tea.Model, tea.Cmd) {
	if !m.panelTargetLive(target) {
		flash, refused := m.watchRefusal()
		if target.kind != panelTargetPin || !refused || m.modalPaneOpen() {
			return m, nil
		}
		cmd := m.showFlash(flash)
		return m, cmd
	}
	switch target.kind {
	case panelTargetPin:
		mode := domain.SidePanelModePinned
		if target.isPinned {
			mode = domain.SidePanelModeAuto
		}
		return m.setPanelSectionMode(target.section, mode), nil
	case panelTargetFold:
		return m.toggleSidePanelFold(target.section, target.isOpen), nil
	case panelTargetRun:
		// A member of a folded Sub-agents group paints no row: the reveal act opens the group
		// first, on its own fold ([transcript.applyFoldAct]), so the run the reader leaves to come
		// back to is on screen.
		m, _ = m.actOnFold(foldAct{kind: foldActReveal, index: target.entry})
		next, _ := m.openRunAt(target.entry)
		return next, nil
	case panelTargetBlock:
		if target.run != m.viewedRun() {
			m = m.openRun(target.run)
		}
		// A member of a Tools umbrella paints no line while the umbrella is folded or its type row
		// is shut: the reveal act opens both first, on the umbrella's own fold — the jump never
		// moves the shared `ui.tools-open` fold, whose flip is a write ([transcript.applyFoldAct]).
		m, _ = m.actOnFold(foldAct{kind: foldActReveal, index: target.entry})
		m.transcript.setExpanded(target.entry, true)
		m.revealEntry(target.entry)
		return m, nil
	case panelTargetUsage:
		return m.runUsageCommand()
	case panelTargetMCP:
		return m.runMCPCommand()
	default:
		return m, nil
	}
}

// panelTargetLive reports whether target acts at all on the model as it stands: it targets
// something, no modal pane is open, and it is not a pin while watching. The click
// ([Model.followPanelTarget]) and the hover shape ([Model.pointerShapeAt]) ask it alike, so the
// pointer promises a click exactly where one acts.
func (m Model) panelTargetLive(target panelTarget) bool {
	switch {
	case target.kind == panelTargetNone, m.modalPaneOpen():
		return false
	case target.kind == panelTargetPin:
		_, refused := m.watchRefusal()
		return !refused
	default:
		return true
	}
}

// revealEntry scrolls the transcript so entries[index]'s first marked line sits on the top row the
// sticky header leaves uncovered — [Model.followBlockCursor]'s park ([Model.parkAt]), asked again
// after the first one because the header's span is a function of the offset. It repaints only when
// the paint is stale ([Model.paintStale]): a jump that unfolded something moved the frame key and
// repaints once, and a jump to a block already open moves no key and only parks. An entry the
// paint marks no line for leaves the view where it was.
func (m *Model) revealEntry(index int) {
	if m.paintStale() {
		m.refreshViewport() // geometry: the lookup below reads lineTargets off the repaint that carries the block just unfolded, and the anchor reads its line
	}
	m.completePaint() // the park addresses a row of the full paint ([Model.completePaint])
	line := slices.IndexFunc(m.lineTargets, func(t lineTarget) bool {
		return t.kind != targetNone && t.entry == index
	})
	if line < 0 {
		return
	}
	m.parkAt(line, 0)
	if _, header := m.stickyHeaderSpan(); header > 0 && header < m.transcriptRows() {
		m.parkAt(line, header)
	}
}

// setPanelSectionMode sets one section's mode — what a pin-glyph click, and `/panel pin|unpin|hide`,
// mean (ADR 0110) — and writes it back through the gestures' one door (persistUIPref) as the
// one-section delta `<section>: <mode>` ([sidePanelDelta]), which the binary merges into the file's
// own list. The column moves first: the screen shows what the human asked for whatever the file
// then does. A landed write puts the list the files resolve to in force and journals it; a failed
// one speaks as one transcript error naming the key, and the change stands for the session. A nil
// seam changes the session alone, the Driver degrade (ADR 0031).
func (m Model) setPanelSectionMode(section domain.SidePanelSection, mode domain.SidePanelMode) Model {
	m.opts.UI.SidePanelSections = withSectionMode(m.opts.UI.SidePanelSections, section, mode)
	delta := sidePanelDelta(section, string(mode))
	return m.persistUIPref(uiPrefWrite{key: domain.UIKeySidePanelSections, value: delta})
}

// The states a fold write's delta names for its section ([sidePanelDelta]): folded, or open.
const (
	sidePanelFoldedState = "folded"
	sidePanelOpenState   = "open"
)

// sidePanelDelta is a side-panel gesture's write: one section's change, spelled `<section>: <state>`
// — the section's mode for `ui.side-panel.sections`, [sidePanelFoldedState] or [sidePanelOpenState]
// for `ui.side-panel.folded`. A gesture hands the binary this delta rather than the whole list, so
// the binary merges it into the file's own list under its edit lock and a hand-kept list keeps what
// it says of every other section.
func sidePanelDelta(section domain.SidePanelSection, state string) string {
	return string(section) + ": " + state
}

// panelFoldedSections is `ui.side-panel.folded` read into the sections it folds, memoised by the
// setting's string ([panelMemo.foldedSections]): the list is shared, so a caller never writes it.
func (m Model) panelFoldedSections() []domain.SidePanelSection {
	return m.panelMemo.foldedSections(string(m.opts.UI.SidePanelFolded), parsePanelFolded)
}

// parsePanelFolded is `ui.side-panel.folded` source read into the sections it folds, none for one
// the parse refuses.
func parsePanelFolded(source string) []domain.SidePanelSection {
	folded, err := domain.ParseSidePanelFolded(source)
	if err != nil {
		// Unreachable from a running session, for panelSections' reason: nothing folds.
		return nil
	}
	return folded
}

// toggleSidePanelFold folds an open section, or opens a folded one — what a click on a header
// anywhere but its pin glyph means — isOpen being whether its header reads open ([panelLine]). A
// section the overflow squeezed, not the human, opens into the session's opened tier
// ([Model.panelOpened]) and writes nothing. Every other toggle writes the fold back through
// the gestures' one door (persistUIPref) as the delta `<section>: folded` or `<section>: open` to
// `ui.side-panel.folded` ([sidePanelDelta]) — and moves the tier with it, so one click always shows a change: unfolding a section the human folded
// also opens it into the tier, so the overflow cannot squeeze it straight back, and folding a
// section leaves the tier. The column moves first; a landed write puts the list the files resolve to
// in force and journals it (recordSettingEdit), silently, the header's indicator being the whole
// report; a failed one speaks as one transcript error naming the key, and the flip stands for the
// session. A nil seam flips the session alone, the Driver degrade (ADR 0031). The fold is held as
// the canonical string on the Options, never as state of its own, so it rides the value-copied
// Model (ADR 0011).
func (m Model) toggleSidePanelFold(section domain.SidePanelSection, isOpen bool) Model {
	wasFolded := slices.Contains(m.panelFoldedSections(), section)
	if !wasFolded && !isOpen {
		m.panelOpened = withPanelOpened(m.panelOpened, section, true)
		return m
	}
	isFolded := !wasFolded
	m.panelOpened = withPanelOpened(m.panelOpened, section, !isFolded)
	m.opts.UI.SidePanelFolded = m.withSectionFolded(section, isFolded)
	state := sidePanelOpenState
	if isFolded {
		state = sidePanelFoldedState
	}
	delta := sidePanelDelta(section, state)
	return m.persistUIPref(uiPrefWrite{key: domain.UIKeySidePanelFolded, value: delta})
}

// withSectionFolded is `ui.side-panel.folded` with section folded or not, every other section kept
// as it is, in the canonical spelling — the panel's default section order, each named once.
func (m Model) withSectionFolded(section domain.SidePanelSection, isFolded bool) domain.SidePanelFolded {
	folded := m.panelFoldedSections()
	var next []domain.SidePanelSection
	for _, name := range domain.SidePanelSectionNames() {
		if (name == section && isFolded) || (name != section && slices.Contains(folded, name)) {
			next = append(next, name)
		}
	}
	return domain.SpellSidePanelFolded(next)
}

// withPanelOpened is the opened tier opened with section in it or not, every other member kept: a
// new slice, never opened written in place, so a tier another Model copy holds is never changed
// (ADR 0011).
func withPanelOpened(
	opened []domain.SidePanelSection, section domain.SidePanelSection, isOpened bool,
) []domain.SidePanelSection {
	next := make([]domain.SidePanelSection, 0, len(opened)+1)
	for _, name := range opened {
		if name != section {
			next = append(next, name)
		}
	}
	if isOpened {
		next = append(next, section)
	}
	return next
}

// withSectionMode is list with section's entry set to mode, every other entry kept with its mode
// and in its order, in the canonical spelling.
func withSectionMode(
	list domain.SidePanelSections, section domain.SidePanelSection, mode domain.SidePanelMode,
) domain.SidePanelSections {
	entries, err := domain.ParseSidePanelSections(string(list))
	if err != nil {
		// Unreachable from a running session, for panelSections' reason: the default list stands in.
		entries, _ = domain.ParseSidePanelSections("")
	}
	for i := range entries {
		if entries[i].Section == section {
			entries[i].Mode = mode
		}
	}
	return domain.SpellSidePanelSections(entries)
}

// sidePanelLeastWindow is the narrowest window show draws the column in: the show mode's gate floor
// ([sidePanelTranscriptFloor]) plus the column at the gate's width ([sidePanelGateWidth]) and the
// scroll-bar column, counted painted or not ([Model.panelShown]). ok is false for a mode that never
// draws it: `off`, and the zero UIPrefs' empty mode.
func sidePanelLeastWindow(show domain.SidePanelShow) (least int, ok bool) {
	floor, ok := sidePanelTranscriptFloor(show)
	if !ok {
		return 0, false
	}
	return floor + sidePanelGateWidth + scrollbarWidth, true
}

// sidePanelTranscriptFloor is show's gate floor, the scroll-bar column not counted:
// sidePanelAutoFloor under `auto`, sidePanelOnFloor under `on` — the transcript the gate counts
// ([sidePanelLeastWindow]) and an unset width docks beside ([Model.clampPanelWidth]); a set width
// may narrow it to [sidePanelTranscriptLeast]. ok is false for a mode that never draws the column.
func sidePanelTranscriptFloor(show domain.SidePanelShow) (floor int, ok bool) {
	switch show {
	case domain.SidePanelShowAuto:
		return sidePanelAutoFloor, true
	case domain.SidePanelShowOn:
		return sidePanelOnFloor, true
	default:
		return 0, false
	}
}

// ----------------------------------------------------------------------------
// /panel — the side panel's settings from the prompt box (ADR 0110 decision 8)
// ----------------------------------------------------------------------------

// panelAction is the subcommand of a parsed /panel line. The zero value is panelReport, so a bare
// "/panel" — and a line the parser never ran this grammar over, which is what the completion menu's
// accept builds — reports rather than writes anything (the /skills posture).
type panelAction int

const (
	panelReport     panelAction = iota // report the show mode and every section's mode
	panelSetShow                       // set `ui.side-panel.show`
	panelSetSection                    // set one section's mode in `ui.side-panel.sections`
	panelSetWidth                      // set `ui.side-panel.width`
	panelResetWidth                    // return `ui.side-panel.width` to its default
)

// panelArgs is the parsed argument list of a /panel line: what was asked for, and the show mode,
// the section and mode, or the width it was asked of.
type panelArgs struct {
	action  panelAction
	show    domain.SidePanelShow
	section domain.SidePanelSection
	mode    domain.SidePanelMode
	width   int
}

// panelUsage is the one-line grammar every /panel argument error carries, so a mistyped line teaches
// the syntax instead of quietly reporting as though nothing had been asked.
const panelUsage = "usage: /panel | /panel on|off|auto | /panel pin|unpin|hide <section> | /panel width <n>|reset"

// panelVerb is the side panel's command verb, read by the command table and the watch gate
// ([isWatchPanelWidth]); panelWidthVerb is the subcommand that sets `ui.side-panel.width`, and
// panelWidthReset the word that takes it back to its default in place of a number of columns.
const (
	panelVerb       = "panel"
	panelWidthVerb  = "width"
	panelWidthReset = "reset"
)

// panelSectionVerbs maps each section subcommand onto the mode it sets: `unpin` takes a section back
// to `auto`, the mode a pin-glyph click unpins it to (followPanelTarget).
var panelSectionVerbs = map[string]domain.SidePanelMode{
	"pin":   domain.SidePanelModePinned,
	"unpin": domain.SidePanelModeAuto,
	"hide":  domain.SidePanelModeHidden,
}

// parsePanel parses the argument tokens that followed a "/panel" verb. No arguments means the
// report; a show mode (`on`, `off`, `auto`) alone sets the show mode; `pin`, `unpin` or `hide` takes
// exactly one section this build knows; `width` takes a width or `reset` ([parsePanelWidth]).
// Everything else is an error carrying panelUsage — a refused section names the sections there are.
func parsePanel(args []string) (panelArgs, error) {
	if len(args) == 0 {
		return panelArgs{action: panelReport}, nil
	}
	if args[0] == panelWidthVerb {
		return parsePanelWidth(args[1:])
	}
	if show, err := domain.ParseSidePanelShow(args[0]); err == nil {
		if len(args) != 1 {
			return panelArgs{}, fmt.Errorf("/panel %s takes nothing after it. %s", args[0], panelUsage)
		}
		return panelArgs{action: panelSetShow, show: show}, nil
	}
	mode, ok := panelSectionVerbs[args[0]]
	if !ok {
		return panelArgs{}, fmt.Errorf("unknown /panel subcommand %q. %s", args[0], panelUsage)
	}
	if len(args) != 2 {
		return panelArgs{}, fmt.Errorf("/panel %s takes exactly one section. %s", args[0], panelUsage)
	}
	sections := domain.SidePanelSectionNames()
	section := domain.SidePanelSection(args[1])
	if !slices.Contains(sections, section) {
		known := make([]string, 0, len(sections))
		for _, name := range sections {
			known = append(known, string(name))
		}
		return panelArgs{}, fmt.Errorf("unknown side-panel section %q (known sections: %s). %s",
			args[1], strings.Join(known, ", "), panelUsage)
	}
	return panelArgs{action: panelSetSection, section: section, mode: mode}, nil
}

// parsePanelWidth parses the tokens that followed "/panel width": exactly one, either `reset` or a
// width [domain.ParseSidePanelWidth] takes — so a non-integer, 0 or a width below the minimum is
// refused in the sentence a config file stating it is, with panelUsage after it. A width the
// window cannot paint is no error: the layout clamps it and never rewrites the setting.
func parsePanelWidth(args []string) (panelArgs, error) {
	if len(args) != 1 {
		return panelArgs{}, fmt.Errorf("/panel %s takes a number of columns or %s. %s",
			panelWidthVerb, panelWidthReset, panelUsage)
	}
	if args[0] == panelWidthReset {
		return panelArgs{action: panelResetWidth}, nil
	}
	width, err := domain.ParseSidePanelWidth(args[0])
	if err != nil {
		return panelArgs{}, fmt.Errorf("%w. %s", err, panelUsage)
	}
	return panelArgs{action: panelSetWidth, width: width.Resolve()}, nil
}

// runPanelCommand routes a parsed /panel line: set the show mode, one section's mode or the width,
// or reset the width, and every way — the bare report included — answer with the settings now in force (panelReportNote), so
// the human sees what the panel does even where this window is too narrow to dock it. The bare
// report on such a window also opens the column as the overlay ([Model.openPanelOverlay]).
//
// No upstream call and no worker: a write is one config key through the seams the settings pane and
// the pin glyph use, synchronous like theirs.
func (m Model) runPanelCommand(args panelArgs) (tea.Model, tea.Cmd) {
	switch args.action {
	case panelSetShow:
		m = m.setPanelShow(args.show)
	case panelSetSection:
		m = m.setPanelSectionMode(args.section, args.mode)
	case panelSetWidth:
		m = m.setPanelWidth(args.width)
	case panelResetWidth:
		m = m.resetPanelWidth()
	case panelReport:
		m = m.openPanelOverlay()
	}
	m.transcript.addNote(m.panelReportNote())
	return m, nil
}

// openPanelOverlay is bare /panel's way into the narrow-window overlay (ADR 0111 D7): on a window
// under the column's gate it starts navigation mode in the panel region on the column's first stop,
// which is what paints the column as the overlay ([Model.panelOverlaid]). The transcript place it
// remembers for ← is the transcript's last stop, where ⌥↑ would have entered. Where the column docks,
// where `off` or the zero UIPrefs' empty mode never draws it, while a decision owns the keys, or
// while the column has no stop, it parks no cursor: one standing in a panel nobody can see would
// swallow the arrows for nothing. The stops are the overlay's frame's ([Model.panelFrameAs]), read
// before any cursor moves.
func (m Model) openPanelOverlay() Model {
	if !m.blockCursorOwnsKeys() {
		return m
	}
	frame := m.panelFrameAs(true)
	if !frame.geometry.isOverlaid || len(frame.stops) == 0 {
		return m
	}
	m.completePaint() // ←'s return place is a row of the full paint ([Model.completePaint])
	cursor := blockCursor{active: true, region: regionPanel}
	if stops := cursorStops(m.lineTargets, m.pads); len(stops) > 0 {
		cursor.line = stops[len(stops)-1]
	}
	m.transcriptSel = transcriptSel{}
	m.cursor = cursor.standOnPanel(frame.stops[0])
	return m
}

// setPanelShow sets `ui.side-panel.show` and writes it back through the gestures' one door
// (persistUIPref): the column moves first, a landed write is journalled, a failed one speaks as
// one transcript error naming the key and the change stands for the session, and a nil seam changes
// the session alone (ADR 0031).
func (m Model) setPanelShow(show domain.SidePanelShow) Model {
	m.opts.UI.SidePanelShow = show
	return m.persistUIPref(uiPrefWrite{key: domain.UIKeySidePanelShow, value: string(show)})
}

// panelReportNote words the side panel's settings in force: the show mode, then every section with
// its mode in display order — `side panel: auto — sub-agents auto · tasks pinned · …` — and, where
// the mode would dock the column but this window is too narrow for it, the width it needs: the
// column is then not docked, though it may be painted as the overlay ([Model.panelOverlaid]).
func (m Model) panelReportNote() string {
	show := m.opts.UI.SidePanelShow
	if show == "" {
		show = domain.SidePanelShowOff // the renderer draws the zero UIPrefs' empty mode as off (panelShown)
	}
	entries, err := domain.ParseSidePanelSections(string(m.opts.UI.SidePanelSections))
	if err != nil {
		// Unreachable from a running session, for panelSections' reason: the default list stands in.
		entries, _ = domain.ParseSidePanelSections("")
	}
	modes := make([]string, 0, len(entries))
	for _, entry := range entries {
		modes = append(modes, string(entry.Section)+" "+string(entry.Mode))
	}
	note := "side panel: " + string(show) + " — " + strings.Join(modes, sidePanelPartSeparator)
	if least, ok := sidePanelLeastWindow(show); ok && !m.panelShown() {
		note += " (not docked: the window is narrower than " + strconv.Itoa(least) + " columns)"
	}
	return note
}

// ----------------------------------------------------------------------------
// Resume — the panel rebuilt from a stored record (ADR 0110 decision 4)
// ----------------------------------------------------------------------------

// taskListToolName is the model's own checklist tool (ADR 0072), whose cards a resumed session's
// task lists are rebuilt from.
const taskListToolName = "task_list"

// deleteFileToolName is the writer tool whose landed card removes its target's changed-file row on
// resume, as its live result does in sidepanel.State, rather than folding one more write.
const deleteFileToolName = "delete_file"

// panelWriterTargetArgs names, for each of apogee's workspace-scoped writer tools — the tools whose
// landed results carry a write target (domain.ToolResultEvent.WriteTarget) — the argument naming
// that target. A stored card keeps its call's arguments (toolView.argsWire) and not the engine's
// resolved target, so a resumed session's writes are rebuilt from this argument.
var panelWriterTargetArgs = map[string]string{
	"write_file":              "path",
	"edit_existing_file":      "path",
	"single_find_and_replace": "path",
	"multi_find_and_replace":  "path",
	"delete_file":             "path",
	"copy_file":               "destination",
	"move_file":               "destination",
}

// rebuildSidePanel folds a resumed record's replayed entries into a fresh panel state, in place of
// the Event journal a resumed session does not have (docs/layout/side-panel-layout.md, "Replay").
// Every card that came off counts and none that failed, was refused or was interrupted does — the
// live fold's rule, which reads only a successful result: each run's task list is its LAST such
// task_list card, keyed by the run that called it, so a child's card sets the child's list alone;
// each such writer card is a landed write, keyed as the live fold keys one
// ([Model.panelWriteKey]); and each such delete_file card removes its path's row, so a file the
// live session deleted is no more listed after resume than it was before. Sub-agents starts
// empty — the record keeps no phase to fold — and usage is seeded by the caller once the record's
// accounting is restored ([Model.seedSidePanelUsage]).
//
// The state is replaced whole, and left nil where the record holds nothing the panel shows: the
// caller has already dropped the outgoing session's. The disk re-check's state falls with it
// ([Model.resetPanelDisk]): the rebuilt rows are judged afresh by the next re-check.
func (m *Model) rebuildSidePanel(entries []entry) {
	var state *sidepanel.State
	ensure := func() *sidepanel.State {
		if state == nil {
			state = sidepanel.New(time.Now)
		}
		return state
	}
	for _, e := range entries {
		if e.kind != entryToolCall || !e.done || e.tool.Summary.failed {
			continue
		}
		run := panelRunKey(e.run())
		if e.tool.name == taskListToolName {
			ensure().SetTasks(run, panelTaskItems(e.tool.Details.all()))
			continue
		}
		path, ok := m.replayedWriteKey(e.tool)
		if !ok {
			continue
		}
		if e.tool.name == deleteFileToolName {
			// A delete with no write before it has no row to drop: the state stays nil.
			if state != nil {
				state.RemoveWrite(path)
			}
			continue
		}
		ensure().AddWrite(run, e.depth, e.callID, path, regionsStat(e.tool.Regions))
	}
	if state != nil {
		m.panel = state
	}
	m.resetPanelDisk()
}

// panelTaskItems reads a task_list card's tasks back off the rows its body lays out — the rows
// taskListCount counts, by the same two markers — in order. A card with no rows is a cleared list.
func panelTaskItems(lines []detailLine) []domain.TaskItem {
	items := make([]domain.TaskItem, 0, len(lines))
	for _, ln := range lines {
		switch {
		case strings.HasPrefix(ln.Text, taskListDoneMarker):
			items = append(items, domain.TaskItem{Text: strings.TrimPrefix(ln.Text, taskListDoneMarker), Done: true})
		case strings.HasPrefix(ln.Text, taskListOpenMarker):
			items = append(items, domain.TaskItem{Text: strings.TrimPrefix(ln.Text, taskListOpenMarker)})
		}
	}
	return items
}

// replayedWriteKey is the key a stored writer card's write folds under: its target argument
// (panelWriterTargetArgs) as panelWriteKey keys it. A card of any other tool, or one whose stored
// arguments no longer name the target — elided whole, or the path itself bounded to a byte count
// (boundedArgValue's `…[N bytes]`) — names no write.
func (m Model) replayedWriteKey(tv toolView) (string, bool) {
	arg, ok := panelWriterTargetArgs[tv.name]
	if !ok {
		return "", false
	}
	path, ok := parseArgs(tv.argsWire)[arg].(string)
	if !ok || path == "" || strings.HasPrefix(path, "…[") {
		return "", false
	}
	return m.panelWriteKey(path), true
}

// regionsStat is the diffstat a write's Edit regions add up to — what the live fold reads off the
// result's domain.EditRegions — and nil for a write that kept none.
func regionsStat(regions []domain.EditRegion) *domain.DiffStat {
	if len(regions) == 0 {
		return nil
	}
	stat := domain.EditRegions{Regions: regions}.Stat()
	return &stat
}

// panelWriteKey is the one key a changed file is folded under, live and on resume alike: its real
// path (security.EvalRealPath) relative to the workspace's real path where it lies inside it, the
// cleaned absolute real path where it lies outside, and the path merely cleaned where no workspace
// is known. A relative path is read against the workspace, as the writer tools read it. One key on
// both sides is what keeps a file rewritten after a resume on one row, whether the stored argument
// spelled it relative, absolute through a symlinked root, or absolute through the real root the
// live result's WriteTarget names; the painter shortens either the same way (panelFileRow).
func (m Model) panelWriteKey(path string) string {
	ws := m.transcript.ws
	if ws.root == "" {
		return filepath.Clean(path)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(ws.root, path)
	}
	path = security.EvalRealPath(path)
	rel, err := filepath.Rel(ws.realRoot, path)
	if err != nil || !filepath.IsLocal(rel) {
		return path
	}
	return rel
}

// seedSidePanelUsage seeds the usage section's totals from a resumed record's accounting, once both
// resume doors have restored it (seatSession from a record): the main agent's base and the
// delegates' total, as /usage sums the session. The restored ctxUsed rides along for the State's
// own fill, but this Driver's section reads the gauge's ([Model.panelFill]), which that same
// restored ctxUsed relights. A record that counted no call seeds nothing.
func (m *Model) seedSidePanelUsage() {
	totals := domain.Sum(m.usageBase, m.delegateUsageTotal())
	if totals.Calls <= 0 {
		return
	}
	next := m.panel.Clone()
	if next == nil {
		next = sidepanel.New(time.Now)
	}
	next.SetUsage(sidepanel.RunKey{}, totals, m.ctxUsed)
	m.panel = next
}
