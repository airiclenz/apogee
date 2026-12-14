package tui

import tea "charm.land/bubbletea/v2"

// footercontrols.go holds the footer's clickable controls — the mode marker, the git segment, the
// model segment and the host segment — as rows of ONE table ([footerControls]). The click handler
// ([Model.handleFooterControlClick]) and the pointer-shape classifier ([Model.pointerShapeAt]) both
// ask [Model.footerControlAt], so a control never shows a pointer a click there would not honour,
// and the gate every control shares is stated once ([Model.footerControlsOpen]) rather than once per
// control.

// footerControl is one clickable control of the footer: where it is drawn, whether this host wires
// it, and what a click on it does — either a command verb, driven through the command path a typed
// line takes, or an opener for a surface no verb opens.
type footerControl struct {
	// name says which control the row is, for a test and a reader; nothing dispatches on it.
	name string
	// span places the control in a window w wide: the footer row it stands on, the screen column of
	// its first cell and the cells it covers, read off the one composition the painter draws from.
	// ok is false where no row shows it.
	span func(m Model, w int) (row, col, cells int, ok bool)
	// wired reports whether this host has anything behind the control at all; an unwired control
	// is no target, so the click falls through and the pointer stays an arrow.
	wired func(m Model) bool
	// verb is the command a click drives (commandSpecs), exactly as a bare typed line would — so
	// the click meets the verb's own gates and answers with its own notes. Empty for an opener row.
	verb string
	// open is the surface a click opens on a row with no verb. Nil for a verb row.
	open func(m Model) Model
	// live closes the control outside the two live states (uiState.live), where its surface could
	// not be answered: the mode picker's rung claims keys only there. A verb row leaves it false,
	// since its click is answered in every other state with the verb's own note.
	live bool
	// waitNote answers a click on a verb row while the verb cannot run now (commandRunnable): a
	// click is never queued for the next idle the way a typed line is.
	waitNote string
}

// footerControls is the footer's control table, asked in order; the controls never overlap, since
// each answers only for its own cells. A row's span is tested before its wired check
// ([Model.footerControlAt]): the span is pure geometry, while a wired check may ask its host — the
// host row's reads [ServerHost.List], which takes the server-stats summaries — so a hover or a click
// off a control never reaches that control's host. It is a package value rather than a field (the Model is copied
// on every Update — ADR 0011) and it is filled in init() rather than by its declaration, the paneSpecs
// and commandSpecs rule: a verb row's click reaches the command path, which reaches the painter and
// its pointer chain, which reads this table — a reference loop a declaration-time initializer would
// be refused for.
var footerControls []footerControl

func init() {
	footerControls = []footerControl{
		{
			// The mode marker opens the four-rung mode picker (pickerMode, picker.go), whose accept
			// takes the rung through the same SetMode path shift+tab does: a second ROUTE to the
			// ladder, never a cycle. The WHOLE marker is the target, Auto's blast-radius word included
			// — that word is a fact about the mode, not a second control. No verb opens the picker,
			// so the row carries the opener; shift+tab stays the every-state route to the ladder.
			name:  "mode",
			span:  footerModeCells,
			wired: alwaysWired,
			open:  footerOpenModePicker,
			live:  true,
		},
		{
			// The git segment drives /git: the git actions picker, or the note its opener answers with
			// while a Turn runs, a decision is pending or a git action is still running
			// ([Model.gitActionsRefusal]). With no actions host wired there is nothing to open.
			name:     "git",
			span:     footerSegmentCells(footerSegGit),
			wired:    func(m Model) bool { return m.opts.GitActions != nil },
			verb:     "git",
			waitNote: gitActionsBusyNote,
		},
		{
			// The model segment drives bare /model: the launcher's profiles where a launcher is wired,
			// else the models the server advertises, or the note /model prints instead. The switch is
			// idle-only, so while a hold takes the Agent or a decision is pending the click notes that
			// it waits; a profile load in flight is named by the command path's actuation gate.
			name:     "model",
			span:     footerSegmentCells(footerSegModel),
			wired:    alwaysWired,
			verb:     "model",
			waitNote: modelSwitchBusyNote,
		},
		{
			// The host segment drives bare /server: the switch server picker, live exactly where
			// /server would open it — a host that can switch and at least one configured server, the
			// one this session is on included. Elsewhere /server would only note that there is
			// nothing to switch to, so the segment is no target. The switch is idle-only like /model,
			// so while a hold takes the Agent or a decision is pending the click notes that it waits.
			name:     "host",
			span:     footerSegmentCells(footerSegHost),
			wired:    func(m Model) bool { return m.serverActs().CanSwitch && len(m.servers()) > 0 },
			verb:     "server",
			waitNote: serverSwitchBusyNote,
		},
	}
}

// alwaysWired is the wired check of a control every host has something behind.
func alwaysWired(Model) bool { return true }

// footerModeCells is the mode row's span: the marker's cells on the row naming `mode`, off
// [Model.footerModeSpan].
func footerModeCells(m Model, w int) (row, col, cells int, ok bool) {
	text, col, ok := m.footerModeSpan(w)
	if !ok {
		return 0, 0, 0, false
	}
	return m.footerModeRow(), col, m.th.measure.Width(text), true
}

// footerSegmentCells is a segment row's span: the cells [Model.footerSegmentSpan] reports for id.
func footerSegmentCells(id footerSegmentID) func(m Model, w int) (row, col, cells int, ok bool) {
	return func(m Model, w int) (row, col, cells int, ok bool) { return m.footerSegmentSpan(id, w) }
}

// footerOpenModePicker is the mode row's opener: the mode picker, on the rung the session is on.
func footerOpenModePicker(m Model) Model {
	m.picker = picker{open: true, kind: pickerMode}
	return m
}

// footerControlsOpen is the gate every footer control shares: not in the errored state, and no
// modal pane up but the decision prompt. A control's surface opened under the /sessions browser, a
// picker, the /workflows view or the /settings pane would be a modal the human can neither answer
// nor close, since those claim keys before it (keyClaimOrder). The prompt is the exception: a click
// there is answered — with the verb's wait note — rather than refused, and the mode row's own live
// flag closes it at a decision.
func (m Model) footerControlsOpen() bool {
	if m.state == stateErrored {
		return false
	}
	for p := framePane(0); p < paneKinds; p++ {
		if p != panePrompt && paneSpecs[p].modal && paneSpecs[p].open(m) {
			return false
		}
	}
	return true
}

// footerControlAt names the footer control a click at (x, y) on the frame pre was aimed at, where
// a click there acts: the shared gate, the row's live flag and its wired check read off the live m,
// the geometry off pre — handleMouseClick's rule — through the row's span, so the pointer can never
// address a cell the painter did not draw, and a control the fit dropped names nothing. The span is
// tested first and the wired check only on a hit, so a point off a control never asks its host
// ([footerControls]).
func (m Model) footerControlAt(pre Model, x, y int) (footerControl, bool) {
	if !m.footerControlsOpen() {
		return footerControl{}, false
	}
	for _, control := range footerControls {
		if control.live && !m.state.live() {
			continue
		}
		row, col, cells, ok := control.span(pre, pre.width)
		if !ok || y != pre.footerRowY(row) || x < col || x >= col+cells {
			continue
		}
		if control.wired(m) {
			return control, true
		}
	}
	return footerControl{}, false
}

// handleFooterControlClick gives the footer's controls their pointer. During a watch every control
// answers with the flash every refused act raises ([Model.watchRefusal]) and opens nothing. An
// opener row then opens its surface; a verb row answers with its wait note while the verb cannot run
// now, and otherwise drives the verb through [Model.runCommand], the path a typed line takes — so a
// click meets the verb's own gates and says what the verb would say.
func (m Model) handleFooterControlClick(pre Model, msg tea.MouseClickMsg) (Model, tea.Cmd, bool) {
	control, ok := m.footerControlAt(pre, msg.X, msg.Y)
	if !ok {
		return m, nil, false
	}
	if flash, refused := m.watchRefusal(); refused {
		cmd := m.showFlash(flash)
		return m, cmd, true
	}
	if control.open != nil {
		return control.open(m), nil, true
	}
	parsed := parsedInput{kind: kindCommand, command: control.verb}
	if !m.commandRunnable(parsed) {
		m.transcript.addNote(control.waitNote)
		return m, nil, true
	}
	next, cmd := m.runCommand(parsed)
	return next.(Model), cmd, true
}
