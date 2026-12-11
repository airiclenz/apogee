package tui

import (
	"image/color"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
)

// ----------------------------------------------------------------------------
// lineEditor — the editable text field both boxes in this package are built from
// ----------------------------------------------------------------------------
//
// The chat prompt was this package's only text field for as long as there was only one thing to
// type into. The /settings pane made that untrue: a value row is a field too, and it needs the same
// caret — ←/→ and the word jumps, home/end, insertion and deletion in the MIDDLE of what is there —
// without inheriting one word of the prompt's own vocabulary (recall, submit, the slash menu, the
// "@" file overlay). So the field itself is the type, and the prompt is a field with the chat
// machinery around it: [promptEditor] EMBEDS this, and the settings pane builds one of its own.
//
// The alternative — the pane holding a configured promptEditor — was considered and rejected (plan
// item 10, owner's call 2026-08-06): a settings row must not depend on prompt internals, and the
// items built on this seam (mouse caret seating, string lists, the multiline system-prompt editor)
// would each have had to reason about which prompt behaviours were switched off.

// lineEditor is a text FIELD and nothing else: a bubbles textarea plus the caret arithmetic over it.
// The caret family is the substance — a mouse click names a VISUAL cell (caretTo, through
// reseatCaret), a splice names a LOGICAL position or a byte offset (seatCaret, caretToOffset) — and
// it is written once here so the prompt and the settings value row cannot drift apart on where the
// caret goes.
//
// The prompt holds it BY VALUE, as the Model has always held it (ADR 0011, doc.go): the widget
// carries no self-referential no-copy type, and what it holds by pointer (its viewport, its wrap
// cache) is shared across the Model's copies deliberately, which is the posture the chat box has run
// in since it was built. The overlay fields — the list filters, the /settings field, the /sessions
// rename row and the /workflows name row — hold it behind a [copyOnWriteField] instead, which keeps
// a whole textarea out of every Model copy and gives each copy a field of its own by replacing the
// field on every write.
//
// It knows nothing about what is being edited: what a value may hold, what commits it and what
// abandons it all belong to the caller. That is the whole boundary — this type turns keystrokes into
// text and says where the caret stands.
type lineEditor struct {
	// input is the widget: the solid-interior field whose simulated cursor is retired in favour of
	// the terminal's own (steadyCursor).
	input textarea.Model

	// oneLine records the confinement [lineEditor.singleLine] applied, because text can still arrive
	// carrying a newline: a paste is not a keystroke, so the newline BINDING being switched off does
	// not cover it. The field keeps its own invariant rather than asking every caller to remember it
	// (lineEditor.editMsg → flattenLine).
	oneLine bool

	// caret is the glyph [lineEditor.textWithCaret] draws where the caret stands, and it belongs to
	// the FIELD rather than to whatever paints it: the four fields this package builds each answer
	// "what does my caret look like" once, at construction, so no surface can paint one field's caret
	// two ways (both overlay filters use pickerFilterCursor, listsurface.go; the /sessions rename row
	// sessionRenameCaret, the /settings value row settingsCaret).
	//
	// A field whose surface seats the terminal's OWN cursor carries none — the chat box, where the
	// caret is on the screen already (steadyCursor) — and textWithCaret then hands back the value
	// unchanged, which is the honest report for it.
	caret string
}

// newLineEditor builds the part every text field in this package shares: a focused, solid-interior
// textarea with no prompt gutter, no line numbers, no character limit of its own, and the terminal's
// real caret in the given shape. What the callers add differs — [newPromptEditor] adds the chat
// placeholder and a newline binding, [lineEditor.singleLine] takes the vertical dimension away.
//
// surface is the active scheme's field tone ([theme.surface]) the widget's four background slots are
// painted with (fillInput): the textarea is Bubble Tea's, so the colour has to be handed to it
// rather than looked up. caret is the glyph a popup-painted surface draws the caret with
// ([lineEditor.caret]); a field the terminal's own cursor sits in passes "".
//
// The Focus Cmd is discarded: the focus STATE is what matters at construction, and a retired virtual
// cursor has no blink to schedule, so that Cmd is nil anyway.
func newLineEditor(shape tea.CursorShape, surface color.Color, caret string) lineEditor {
	ta := textarea.New()
	ta.Prompt = "" // the caller's own frame is the field's border; no inline prompt gutter (layout.md)
	ta.ShowLineNumbers = false
	ta.CharLimit = 0 // no limit; what a value may hold is the caller's business, not the widget's
	fillInput(&ta, surface)
	steadyCursor(&ta, shape)
	ta.Focus()
	return lineEditor{input: ta, caret: caret}
}

// newPopupField builds the field a POPUP-painted surface types into: a single-line [lineEditor]
// drawing its caret as glyph and seeded with what that surface starts from, caret at the end of it.
// It is the shared constructor of the four such fields this package builds — the picker's filter and
// the /sessions browser's (typeIntoOverlayFilter), the /sessions rename row, the /settings value row
// (newSettingsEditor) — because what each of them needs is these same three things and nothing else.
//
// Single-line is the whole configuration such a field takes: a popup row is ONE row, so there is no
// second line to walk to, and ⏎ is then free to mean whatever the surface above says it means.
// glyph rather than the terminal's real cursor for the popup module's own reason: it styles rows
// whole and takes plain escape-free cells (popup.go, doc.go), so there is no seat on a popup row for
// the real caret and the field reports where the next keystroke lands as a glyph instead
// ([lineEditor.textWithCaret]).
func newPopupField(shape tea.CursorShape, surface color.Color, glyph, seed string) lineEditor {
	e := newLineEditor(shape, surface, glyph)
	e.singleLine()
	e.setValue(seed)
	return e
}

// isBuilt reports whether this is a real field rather than the inert zero value a whole-struct reset
// leaves behind (`m.picker = picker{}`, a field reset to `lineEditor{}`). It is the focus flag
// because focus is what construction grants and nothing in this package ever takes away: a zero
// textarea answers "" and drops every key it is handed (its Update returns on !focus), so a surface
// that builds its field lazily asks this before handing over a keystroke or a paste
// (typeIntoOverlayFilter).
func (e lineEditor) isBuilt() bool {
	return e.input.Focused()
}

// singleLine confines the editor to ONE line, which is two things at once. The widget's newline
// binding is switched off, so no key it knows can split the value — ⏎ is then free to mean whatever
// the surface above says it means, which for the settings pane is "commit" — and its vertical
// navigation goes with it: a one-line field has no line to move up or down TO, and those bindings
// would otherwise walk the caret across the visual rows a long value wraps to, which is not
// something the single row the field is drawn on can show.
//
// The widget's own ctrl+v STAYS, and what it needs is not a binding but a route: the clipboard read
// it starts comes back as a Msg of the widget package's own unexported type, so it is delivered by
// whichever surface owns the keyboard rather than by the type of the Msg ([Model.Update]'s default
// arm, through Model.settingsEditorMsg). What such a paste may carry that no keystroke can is a
// NEWLINE, which is why the confinement is recorded (oneLine) and re-imposed on the text that
// arrives (lineEditor.editMsg).
func (e *lineEditor) singleLine() {
	e.input.SetHeight(1)
	e.oneLine = true
	for _, b := range []*key.Binding{
		&e.input.KeyMap.InsertNewline,
		&e.input.KeyMap.LineNext,
		&e.input.KeyMap.LinePrevious,
		&e.input.KeyMap.PageUp,
		&e.input.KeyMap.PageDown,
	} {
		b.SetEnabled(false)
	}
}

// value is what the field currently holds.
func (e lineEditor) value() string {
	return e.input.Value()
}

// setValue replaces the whole value and leaves the caret at the END of it — where a human correcting
// what a field already holds starts from, and the one seat a freshly opened field can be sure is
// inside its text.
func (e *lineEditor) setValue(s string) {
	e.input.SetValue(s)
	e.input.MoveToEnd()
}

// editKey hands one keypress to the widget and returns whatever Cmd it asks for. This is the whole
// of what "typing in this field" means: insertion at the caret, backspace and delete around it, ←/→
// and the word jumps, home/end — the widget's own key map, which is exactly what the chat box gives
// and therefore exactly what a value row should.
//
// The caller routes the keys that are ITS OWN — a commit, a cancel — before reaching here, so the
// field never has to know what ends an edit.
func (e *lineEditor) editKey(msg tea.KeyPressMsg) tea.Cmd {
	e.fitWrapMemo()
	var cmd tea.Cmd
	e.input, cmd = e.input.Update(msg)
	return cmd
}

// editMsg hands one NON-key Msg to the field and returns whatever Cmd it asks for — editKey's
// counterpart for the two messages that are text rather than keystrokes: the terminal's bracketed
// paste (tea.PasteMsg) and the clipboard reply the widget's own ctrl+v asked for, whose type is the
// widget package's own and unexported. Neither can be recognised by a surface that switches on Msg
// type, so the ROUTE is the surface that owns the keyboard (Model.settingsEditorMsg), and this is
// where such a Msg enters the field.
//
// A single-line field is flattened afterwards because this is the one door a newline can come
// through: the newline BINDING is off (lineEditor.singleLine) but pasted text carries its own line
// breaks, and a value holding one would break the single row it is painted in (settingBufferCells).
func (e *lineEditor) editMsg(msg tea.Msg) tea.Cmd {
	e.fitWrapMemo()
	var cmd tea.Cmd
	e.input, cmd = e.input.Update(msg)
	if e.oneLine {
		e.flattenLine()
	}
	return cmd
}

// ----------------------------------------------------------------------------
// The wrap memo's capacity — sized to the draft before every widget Update
// ----------------------------------------------------------------------------

const (
	// wrapMemoFloor is the least capacity the widget's wrap memo is given: bubbles' own default
	// MaxHeight, so a short draft keeps exactly the memo — and the visible-height clamp — it always
	// had.
	wrapMemoFloor = 99

	// wrapMemoCeiling is the most: the widget's own logical-line limit (bubbles textarea maxLines),
	// which a paste already obeys and a later SetValue truncates at. As MaxHeight it is also where
	// the widget's legacy atContentLimit refuses the next typed newline, so a draft stops at the
	// same line count however its lines arrived.
	wrapMemoCeiling = 10000

	// wrapMemoHeadroom is how many cache slots each logical line is given. One keypress wraps every
	// line above the caret (cursorLineNumber) and then the edited line's NEW version, so a memo
	// holding exactly one slot per line would still evict inside that pass; twice the line count
	// leaves room for the new versions without evicting a line the same pass is about to read.
	wrapMemoHeadroom = 2
)

// fitWrapMemo sizes the widget's wrap memo to the draft it holds, and runs right before EVERY
// textarea Update — lineEditor.editKey and editMsg here, and the prompt's own routes that reach the
// widget without them (Model.editDraft, the door every draft edit takes, and Model.foldWidgetMsg).
//
// Why it has to: bubbles recreates its wrap memo at capacity MaxHeight at the top of every Update
// whenever the two differ, and MaxHeight defaults to 99. A draft past 99 logical lines therefore
// evicted its own lines inside one keypress — every cursorLineNumber rewrapped every line above
// the caret, on every key. The capacity is instead the next power of two at or above twice the line
// count, floored at wrapMemoFloor and capped at wrapMemoCeiling, so it changes (and the memo is
// rebuilt) only when a doubling is crossed; it is NOT unbounded (MaxHeight 0), because the memo
// keeps every stale version of an edited line it has room for, and typing into one long line would
// then retain one wrap per keystroke.
//
// MaxHeight is also the widget's visible-height clamp and its legacy newline refusal
// (atContentLimit). The first is never tighter than the 99 it always was — the box's height is
// bounded by apogee's own sizing (Model.inputRows) — and the second moves to wrapMemoCeiling, which
// lifts the old 99-line refusal of a TYPED newline to the limit a paste already had.
func (e *lineEditor) fitWrapMemo() {
	want := 1
	for want < wrapMemoHeadroom*e.input.LineCount() {
		want *= 2
	}
	e.input.MaxHeight = min(max(want, wrapMemoFloor), wrapMemoCeiling)
}

// flattenLine folds a multi-line value onto one line — each newline, each tab and each carriage
// return becoming the space that stands where it was — and leaves the caret on the same rune it
// stood on: the substitution is one rune for one rune, so every offset into the value still names
// what it named. It is what keeps a field built single-line single-line when text arrives from
// somewhere other than the keyboard (lineEditor.editMsg).
//
// All three, not the newline alone: the door this guards is a bracketed paste, and pasted text
// carries whatever the clipboard held — a tab from a table cell, a CRLF from a Windows terminal —
// none of which a single-line binding can refuse. A tab in particular is the newline's forgery
// sideways: lipgloss counts it as one cell while the terminal expands it to the next tab stop, so a
// value carrying one is laid out at one width and drawn at another (the display-seam sibling
// [flattenField] folds it for that same reason).
//
// Today the widget's own rune sanitizer gets there first — every write into a bubbles textarea runs
// through it, and it maps a tab to four spaces and a carriage return to a newline before this sees
// the value — so the two widened cases are the field's OWN invariant rather than one borrowed from a
// dependency's default configuration, which is the point: what a one-line field may hold is decided
// here, and stays decided if that sanitizer is ever configured differently or replaced. The fold
// stays one rune for one rune, which is what the caret arithmetic below rests on.
//
// A space rather than nothing at all: the two lines were separate words, and a commit trims what a
// trailing newline leaves behind (settingsCommitBuffer's TrimSpace), so a path copied from a terminal
// with its line ending still on it pastes as the path.
func (e *lineEditor) flattenLine() {
	value := e.input.Value()
	if !strings.ContainsAny(value, "\n\t\r") {
		return
	}
	off := e.caretRune()
	e.input.SetValue(lineBreaks.Replace(value))
	e.caretToRune(off)
}

// lineBreaks is flattenLine's substitution, built once: each character it folds is a single byte in
// and a single byte out, so the replacer walks the value in one pass and leaves every other byte —
// an invalid one included — exactly as it found it.
var lineBreaks = strings.NewReplacer("\n", " ", "\t", " ", "\r", " ")

// stepLine walks the caret one LOGICAL line up or down, keeping the column it stands in and clamping
// at the value's first and last lines. It is the step a surface that paints one line per logical line
// scrolls by (the /settings multi-line field under the wheel, mouse.go): the widget's own CursorUp and
// CursorDown walk the VISUAL rows of its own wrap, which is not what such a surface drew.
func (e *lineEditor) stepLine(delta int) {
	value := e.input.Value()
	row := clampInt(e.input.Line()+delta, 0, strings.Count(value, "\n"))
	e.seatCaret(row, e.input.Column())
}

// caretRune is where the caret stands as a RUNE offset into the value — the widget's own (row,
// column) flattened, which is the coordinate every caller that slices the value counts in.
func (e lineEditor) caretRune() int {
	return caretOffset(e.input.Value(), e.input.Line(), e.input.Column())
}

// caretLine is the LOGICAL line the caret stands on — which line of a multi-line value the next
// keystroke lands in. A surface that paints the value one line per line reads it to know which of
// those lines to keep on the screen (renderSettingsText); the chat box has no use for it, because the
// widget draws and scrolls itself there.
func (e lineEditor) caretLine() int {
	return e.input.Line()
}

// textWithCaret is the field as PLAIN TEXT with the field's own caret glyph ([lineEditor.caret])
// drawn into it at the caret's position.
// It is what a surface that takes no styling of its own paints the field with: the popup module
// styles rows whole and its cells must arrive as plain, escape-free text (popup.go, doc.go), so a
// field drawn inside one cannot hand it the widget's own View — and the terminal's real cursor has
// no seat on a popup row to be placed at either. A glyph AT the offset is then the honest report of
// where the next keystroke lands, which is what the caret is for.
func (e lineEditor) textWithCaret() string {
	r := []rune(e.input.Value())
	off := clampInt(e.caretRune(), 0, len(r))
	return string(r[:off]) + e.caret + string(r[off:])
}

// caretGlyph is where textWithCaret drew the field's caret glyph: the rune offset it stands at — the
// caret's own, which is the same number in the value and in the painted text because nothing before
// it moved — and how many runes it takes. It is the ONE place the shift a drawn-in caret puts on a
// painted field is stated: every reader that maps between the text a surface drew and the value the
// field holds (the /settings value row and multi-line field, mouse.go) takes it from here and undoes
// it through [glyphShift]'s two directions, so a click and a highlight cannot correct for the glyph
// in two different ways. A field with no glyph ([lineEditor.caret] "") shifts nothing.
func (e lineEditor) caretGlyph() glyphShift {
	return glyphShift{at: e.caretRune(), runes: len([]rune(e.caret))}
}

// glyphShift is the caret glyph's place in a painted field ([lineEditor.caretGlyph]): every rune of
// the value from the caret on is painted that many runes further along than it stands in the value.
type glyphShift struct {
	at    int // the rune offset the glyph is drawn at, in the value and the painted text alike
	runes int // the runes the glyph itself takes in the painted text
}

// toValue maps a PAINTED offset — the rune a click's column names in the drawn text
// (cellToRuneOffsetIn) — back to an offset into the value. A point on the glyph itself names the
// caret, and every point past the glyph stands the glyph's width further along than its value rune.
func (g glyphShift) toValue(painted int) int {
	switch {
	case painted <= g.at:
		return painted
	case painted < g.at+g.runes:
		return g.at // inside a glyph wider than one rune: the caret it stands for
	default:
		return painted - g.runes
	}
}

// toPainted maps a span [lo, hi) of the VALUE to the span of the painted text that draws exactly
// those runes — the highlight's direction. A rune at or past the caret is drawn after the glyph, so a
// span opening AT the caret opens past it and the glyph itself is never shaded as selected text; an
// end at the caret stays before it.
func (g glyphShift) toPainted(lo, hi int) (int, int) {
	if lo >= g.at {
		lo += g.runes
	}
	if hi > g.at {
		hi += g.runes
	}
	return lo, hi
}

// reseatCaret drives the textarea caret to an absolute visual (soft-wrapped) row through the
// widget's own primitives. It serves caretTo — a mouse click names a VISUAL row, which is the
// only thing this walk can express; a caret named by a LOGICAL row and column is seated by
// seatCaret instead. It re-derives none of the textarea's wrap: every count it walks by is the
// widget's own LineInfo, which is the wrap oracle (ADR 0030 §6), so the geometry holds across
// bubbles releases and cannot disagree with what was drawn.
//
// The walk is the one seatCaret used to take, aimed at a visual target instead of a logical one
// (seatCaret now rebuilds the value around its target instead; a VISUAL row names no offset to split
// at, so this one still walks). A bare run of CursorDowns — what this used to be — cannot cross a
// logical line that wraps to a PHANTOM trailing sub-line (bubbles' wrap appends one to a line
// whose content reaches the width), because the step's column guess clamps at len(line)-1 and
// that sub-line starts at len(line): the caret stands still, and a click below such a line lands
// a row short. So the OUTER loop steps whole logical lines — CursorEnd, which IS the last sub-row
// phantom included, then CursorDown, which therefore always reaches the next logical line —
// accumulating each line's visual row count (LineInfo().Height) until the target row falls inside
// the line the caret stands on. A no-progress break ends it on the last logical line,
// where a target row past the value's end clamps into the value instead of running away.
//
// The INNER loop then seats the residual sub-row from the line's start. CursorDown moves off a
// logical line only from its last sub-row, and the residual is never the last one on a line the
// outer loop stopped inside, so the step stays within the line; when it cannot advance, the row it
// failed to enter is that phantom trailing one and CursorEnd is what enters it. That is the
// binding call for a click there: the phantom row is clickable and seats the caret at the logical
// line's END — the same seat ⏎'s neighbour CursorEnd gives the keyboard — never skipped.
//
// MoveToBegin unscrolls the widget's internal viewport to offset 0 first and the walk down
// re-clamps it, so the caret lands on its real visual row with the least scroll that keeps it
// visible. The closing SetHeight — at the height the box already has, hence a no-op to the
// geometry — re-runs the widget's own repositioning on the seated caret without moving it, the
// same re-clamp seatCaret ends with and for the same reason (bubbles repositions only when the
// caret falls OUTSIDE the view, so a box that just grew keeps a stale downward offset).
func (e *lineEditor) reseatCaret(visRow int) {
	e.input.MoveToBegin()
	rows := 0 // visual rows the logical lines already crossed account for
	for {
		height := e.input.LineInfo().Height
		if visRow < rows+height {
			break // the target row falls inside the line the caret stands on
		}
		before := e.input.Line()
		e.input.CursorEnd()  // the logical line's last wrapped sub-row, phantom included
		e.input.CursorDown() // ⇒ the next logical line
		if e.input.Line() == before {
			break // the last logical line: a row past the value's end clamps into it
		}
		rows += height
	}
	e.input.CursorStart() // the walk may have landed mid-line; the residual counts from sub-row 0
	for target := visRow - rows; e.input.LineInfo().RowOffset < target; {
		at := e.input.LineInfo().RowOffset
		e.input.CursorDown()
		if e.input.LineInfo().RowOffset <= at {
			e.input.CursorEnd() // the phantom trailing sub-row: only the line's end enters it
			break
		}
	}
	e.input.SetHeight(e.input.Height())
}

// wheelRows moves the caret delta visual rows — up for a negative delta, down for a positive one —
// the way a wheel notch over an overflowing prompt box does ([Model.draftWheel], mouse.go), so that
// every notch moves the box's window and not only the caret inside it.
//
// It first seats the caret on the window's EDGE row in the notch's direction — the top visible row
// for up, the bottom one for down — and only then steps delta rows. A caret in the middle of the
// window would otherwise spend the notch reaching the edge and leave the window where it was. Both
// halves are the widget's own CursorUp/CursorDown, the very steps ↑/↓ take, stepped from the
// caret's own visual row (rowsAbove, below): the seat stays inside the window, so it scrolls
// nothing, and each further step past the edge scrolls the window one row (bubbles
// repositions onto a caret that leaves it). The caret's goal column survives the walk the way it
// survives a run of ↑ keypresses. A notch therefore costs at most Height()+|delta| steps, never the
// O(lines²) walk a reseat from the top would ([lineEditor.seatCaret]'s doc). Past the draft's first
// or last row a step moves nothing, as ↑ there does.
//
// rowsAbove is the draft's row-start lookup — the visual rows the logical lines above a line wrap
// to, at the widget's text width — which the caller keeps ([rowCountSlot.rowsAbove], the prompt's
// row-count memo), so the caret's row is read off it rather than re-wrapping every line above the
// caret; [lineEditor.caretVisualRow] is the same row worked out cold.
func (e *lineEditor) wheelRows(delta int, rowsAbove func(line int) int) {
	e.fitWrapMemo() // the steps reposition through the widget's wrap memo (lineeditor.go)
	// Re-clamp the window onto the caret first — a no-op SetHeight re-runs the widget's own
	// repositioning, seatCaret's idiom — because a value set outside the widget's Update (a recalled
	// entry, showRecall) leaves the window where it was while the caret stands past it, and an edge
	// read off that stale window would walk the caret to the draft's top on the first notch.
	e.input.SetHeight(e.input.Height())
	top := e.input.ScrollYOffset()
	caret := e.caretRowOn(rowsAbove)
	step, seat := e.input.CursorUp, caret-top
	if delta > 0 {
		step, seat = e.input.CursorDown, top+e.input.Height()-1-caret
	}
	for range max(0, seat) + abs(delta) {
		step()
	}
}

// caretRowOn is [lineEditor.caretVisualRow] read off a row-start lookup: the rows rowsAbove reports
// for the logical lines above the caret's, plus the caret's sub-row within its own line.
func (e lineEditor) caretRowOn(rowsAbove func(line int) int) int {
	return rowsAbove(e.input.Line()) + e.input.LineInfo().RowOffset
}

// caretVisualRow is the caret's row among the draft's wrapped rows, counted from the draft's first
// row — the same coordinate [textarea.Model.ScrollYOffset] counts the window in. It is the rows the
// logical lines above the caret's wrap to, mirrored the way [inputCellSpans] counts them
// (wrapRowStarts at the widget's own text width), plus the caret's sub-row within its own line,
// which the widget reports itself (LineInfo().RowOffset). It wraps every line above the caret, so
// the wheel reads the same row off its caller's row-start table instead ([lineEditor.caretRowOn]);
// this cold form is the oracle that table is held to.
func (e lineEditor) caretVisualRow() int {
	width := max(1, e.input.Width())
	row := e.input.LineInfo().RowOffset
	for _, line := range strings.Split(e.input.Value(), "\n")[:e.input.Line()] {
		row += len(wrapRowStarts([]rune(line), width))
	}
	return row
}

// caretTo positions the textarea caret at the given absolute visual cell and returns the
// caret's rune offset into the value. It re-seats to the target visual row through reseatCaret
// (the widget's own wrap-aware walk), then LineInfo locates the landed visual line — so the
// result matches what the textarea actually draws without re-deriving its wrap.
func (e *lineEditor) caretTo(visRow, visCol int) int {
	e.reseatCaret(visRow)
	li := e.input.LineInfo()
	// visCol is a display-cell offset from the row's start, but SetCursorColumn indexes runes
	// into the logical line — the two diverge on any CJK/emoji row. Walk the landed visual
	// sub-line's runes, accumulating display width, to convert the cell column to a rune offset;
	// StartColumn (a rune offset) then anchors it back into the logical line. Feeding the raw
	// cell column would drop the caret on the wrong rune, and a drag-copy would then put
	// different text on the clipboard than the highlight showed.
	sub := visualSubline(e.input.Value(), e.input.Line(), li.StartColumn, li.Width)
	e.input.SetCursorColumn(li.StartColumn + cellToRuneOffset(sub, visCol))
	return caretOffset(e.input.Value(), e.input.Line(), e.input.Column())
}

// caretByteOffset reports where the caret stands as a BYTE offset into the editor's value. The
// widget positions its cursor by logical row and RUNE column while the chat mini-language scans the
// value by byte (command.go, autocomplete.go), so every completion region reads the caret through
// this one conversion instead of each doing its own — and every one of them is then a pure function
// of (value, offset), unit-testable without driving a widget.
func (e lineEditor) caretByteOffset() int {
	return e.caretByteOffsetIn(e.input.Value())
}

// caretByteOffsetIn is [lineEditor.caretByteOffset] over value, which must be the widget's current
// value: a caller that has already read the draft passes it in instead of the draft being joined
// again, once for the rune offset and once for the byte offset.
func (e lineEditor) caretByteOffsetIn(value string) int {
	return byteOffsetOf(value, caretOffset(value, e.input.Line(), e.input.Column()))
}

// seatCaret drives the textarea caret to a LOGICAL (row, column) and re-clamps the widget's
// internal scroll onto it — the one seat the completion splice (caretToOffset), the auto-grow
// re-clamp (reseatInput) and the /settings line step (stepLine) are expressed in. A row outside the
// value clamps to its first or last line and a column outside the line to that line's start or end,
// which is where the widget's own SetCursorColumn puts such a caret.
//
// It costs one pass over the draft, and that is the whole point: bubbles v2.1.0 has no row setter
// (the row is unexported, only the column is settable), so the seat this replaced walked there —
// CursorEnd+CursorDown once per logical line above the target — and every CursorDown re-counted
// every visual row above the caret to reposition the view, O(lines²) per seat. A 40k-character
// paste spent most of its time here, because the box grows under a paste and every height change
// re-seats (reseatInput). Instead the value is split at the target and rebuilt around it: the TAIL
// is set as the whole value, MoveToBegin stands the caret at its start, and inserting the HEAD there
// leaves the caret exactly after it — at (row, col). The rebuilt value is the same text (it was the
// widget's own, already through its sanitizer, so the second pass changes nothing), and the widget
// still re-derives all its own wrap: no wrap arithmetic of apogee's own enters the seat.
//
// The scroll lands where the walk left it. SetValue scrolls the view to the top, and neither
// MoveToBegin nor the insert moves it, so the closing SetHeight — at the height the box already
// has, hence a no-op to the geometry — re-runs the widget's own repositioning with the caret at its
// target: the least scroll that keeps it visible (bubbles repositions only when the caret falls
// OUTSIDE the view, so a box that just grew keeps a stale downward offset — ISSUES #2). The walk's
// incremental scrolls down, each clamped by the same viewport, arrived at that same offset
// (TestLineEditorSeatCaretMatchesTheLineWalk pins the two frame for frame).
func (e *lineEditor) seatCaret(row, col int) {
	value := e.input.Value()
	lines := strings.Split(value, "\n")
	row = clampInt(row, 0, len(lines)-1)
	cut := 0
	for _, ln := range lines[:row] {
		cut += len(ln) + 1 // the +1 is the '\n' that split removed
	}
	cut += byteOffsetOf(lines[row], col) // clamps a column outside the line to its start or end
	e.input.SetValue(value[cut:])
	e.input.MoveToBegin()
	e.input.InsertString(value[:cut])
	e.input.SetHeight(e.input.Height())
}

// caretToOffset drives the caret to a BYTE offset into the current value — caretByteOffset's
// inverse, and what re-seats the caret after a completion splices over a token in the MIDDLE of a
// draft (acceptAutocomplete), where the widget's own MoveToEnd would jump to the wrong place.
// offsetToLineCol names the logical row and column; seatCaret seats the caret there. An offset past
// the end lands at the end.
func (e *lineEditor) caretToOffset(byteOff int) {
	value := e.input.Value()
	row, col := offsetToLineCol(value, runeOffsetOf(value, byteOff))
	e.seatCaret(row, col)
}

// caretToRune drives the caret to a RUNE offset into the current value — caretToOffset for a caller
// that counts in runes rather than in bytes, which is what a SELECTION counts in (fieldSel) and what
// a click on a painted cell resolves to (cellToRuneOffsetIn, editorgeometry.go). The conversion
// lives here so no caller has to pair the two functions itself and get the order right.
func (e *lineEditor) caretToRune(off int) {
	e.caretToOffset(byteOffsetOf(e.input.Value(), off))
}

// deleteSelection cuts a drag-selection's span out of the value and leaves the caret where that span
// began. It is what Backspace and Del mean while the field holds a highlight: the human can SEE what
// is selected, so the destructive keys must take exactly that rather than the one rune beside the
// caret (the issue register — the highlight used to vanish and the selected text survive).
//
// The span arrives as an argument rather than being read off the caller's selection state because
// the caller's chokepoint has already dropped the live selection by the time the two keys are routed
// (handleKey for the prompt, model.go; settingsKey for the /settings field, settings.go): what it
// stashed there is the authority, and passing it in keeps that the ONLY copy.
// The span is read in reading order (fieldSel.span — a right-to-left drag stores head before anchor,
// the same posture the release copies under) and sliced in RUNES, so a multi-byte selection loses whole
// characters instead of splitting one.
//
// The rebuild-and-reseat shape is removeCompletionToken's (autocomplete.go): SetValue over the two
// surviving flanks, then drive the caret back to the cut by offset, since the widget leaves its
// cursor wherever the new value put it. caretToOffset counts BYTES while a selection counts RUNES,
// so byteOffsetOf bridges the two — read against the NEW value, whose first lo runes are exactly
// the head that survived the cut.
func (e *lineEditor) deleteSelection(sel fieldSel) {
	lo, hi := sel.span()
	r := []rune(e.input.Value())
	lo = clampInt(lo, 0, len(r))
	hi = clampInt(hi, lo, len(r))
	e.input.SetValue(string(r[:lo]) + string(r[hi:]))
	e.caretToOffset(byteOffsetOf(e.input.Value(), lo))
}

// reseatInput re-clamps the textarea's internal scroll after a SetHeight changed the box's height.
// bubbles repositions the view only when the caret falls outside it, so a box that auto-grows keeps
// a stale downward offset — the first content line scrolls out of sight with a phantom blank row
// below (ISSUES #2). Re-seating the caret where it already stands is the whole fix: seatCaret
// scrolls to the top and repositions onto the caret, which re-clamps the offset to the current
// height and leaves the caret exactly where it was. layout() calls this only on a height or a width
// change (the prompt box's text width moves with its overflow bar), neither of which happens during
// vertical caret navigation, so the textarea's remembered goal column is untouched.
func (e *lineEditor) reseatInput() {
	e.seatCaret(e.input.Line(), e.input.Column())
}

// movesCaretOnly reports whether a keypress is one of the widget's VERTICAL caret moves — a line or
// a page up or down — which read the text and write none of it. These are what a field that walks
// lines answers with the caret's remembered goal column, and a single-line field has them switched
// off ([lineEditor.singleLine]), so it reports none. The widget's key map is the authority, so a
// rebinding there is followed here.
func (e lineEditor) movesCaretOnly(msg tea.KeyPressMsg) bool {
	km := e.input.KeyMap
	return key.Matches(msg, km.LineNext, km.LinePrevious, km.PageUp, km.PageDown)
}

// clone is a copy of the field that shares no TEXT with it: the same value, the caret at the same
// logical (row, column), and a value grid of its own. A plain `next := e` is not one — the widget
// keeps its text as a grid of rune slices, and an insertion or a deletion in the middle of a line
// writes through the backing array the two copies would share, so typing into one would rewrite
// the other. seatCaret is the rebuild: it sets the value afresh (SetValue allocates a new grid) and
// seats the caret back where it stood, re-clamping the scroll onto it.
//
// What the field holds by pointer — its viewport, its wrap memo — stays shared, which is the
// posture [lineEditor] has always run in. The rebuild does reset one thing: the caret's remembered
// goal column for vertical moves, which the widget offers no setter for and a single-line field
// never reads. An unbuilt field has no grid to share and no viewport to seat, so it is handed back
// as it is.
func (e lineEditor) clone() lineEditor {
	if !e.isBuilt() {
		return e
	}
	e.seatCaret(e.input.Line(), e.input.Column())
	return e
}

// copyOnWriteField holds a [lineEditor] by POINTER and replaces it rather than writing through it.
//
// The pointer is the size: a lineEditor is a whole textarea, some 13 KB by value, and every field
// the Model holds by value is copied on every Update (ADR 0011) and counts toward the 32 KiB by-value
// budget the Model must stay under (TestModelFitsTheStack), which allows the chat input's textarea
// and no other (TestModelHoldsOneTextareaAndNoStyleByValue). The replace is
// the semantics: a value field gives each Model copy a field of its own, and so does this — [edit]
// builds a deep copy ([lineEditor.clone]), applies the change to the copy and points THIS holder at
// it, so a Model copy taken before the keystroke still holds the field exactly as it stood.
//
// Its zero value is the empty, unbuilt field a whole-struct reset leaves behind (`m.picker =
// picker{}`): it answers "" and reports itself unbuilt, as a zero lineEditor does, so a surface that
// builds its field lazily still asks [copyOnWriteField.isBuilt] before the first keystroke.
//
// Everything outside this type reads the field through the accessors below and writes it through
// edit, or editKey for a keypress; nothing reaches the held editor directly, which is what keeps every
// write a replace.
type copyOnWriteField struct {
	editor *lineEditor
}

// newCopyOnWriteField holds a freshly built field. The editor is taken by value, so the caller's own
// copy is never the one held.
func newCopyOnWriteField(e lineEditor) copyOnWriteField {
	return copyOnWriteField{editor: &e}
}

// isBuilt reports whether the holder carries a real field ([lineEditor.isBuilt]); the zero holder
// does not.
func (f copyOnWriteField) isBuilt() bool {
	return f.editor != nil && f.editor.isBuilt()
}

// value is what the field holds ([lineEditor.value]); "" for the zero holder.
func (f copyOnWriteField) value() string {
	if f.editor == nil {
		return ""
	}
	return f.editor.value()
}

// textWithCaret is the value with the field's caret glyph drawn in ([lineEditor.textWithCaret]); ""
// for the zero holder, which has neither text nor glyph.
func (f copyOnWriteField) textWithCaret() string {
	if f.editor == nil {
		return ""
	}
	return f.editor.textWithCaret()
}

// caretRune is where the caret stands as a rune offset into the value ([lineEditor.caretRune]); 0
// for the zero holder, whose value is empty.
func (f copyOnWriteField) caretRune() int {
	if f.editor == nil {
		return 0
	}
	return f.editor.caretRune()
}

// caretLine is the logical line the caret stands on ([lineEditor.caretLine]); 0 for the zero holder,
// whose value is one empty line.
func (f copyOnWriteField) caretLine() int {
	if f.editor == nil {
		return 0
	}
	return f.editor.caretLine()
}

// caretGlyph is where textWithCaret drew the caret glyph ([lineEditor.caretGlyph]); the zero holder
// draws none, so it shifts nothing.
func (f copyOnWriteField) caretGlyph() glyphShift {
	if f.editor == nil {
		return glyphShift{}
	}
	return f.editor.caretGlyph()
}

// edit applies one change to the field copy-on-write: change runs against a deep copy of the held
// field, and this holder is pointed at that copy, so the field a previous Model copy points at is
// never written. On the zero holder the change meets a zero lineEditor, which drops every key, as a
// zero value field would.
func (f *copyOnWriteField) edit(change func(*lineEditor) tea.Cmd) tea.Cmd {
	var next lineEditor
	if f.editor != nil {
		next = f.editor.clone()
	}
	cmd := change(&next)
	f.editor = &next
	return cmd
}

// editKey hands one keypress to the field copy-on-write ([lineEditor.editKey]). It is [edit] for
// every key but one class: the widget's vertical caret moves (lineEditor.movesCaretOnly), which write
// no text and are the only keys whose effect rests on what [lineEditor.clone] cannot carry over — the
// column the caret remembers across a run of ↑/↓, so a walk through a short line lands back on the
// column it left. Those run against a shallow copy instead: it shares the snapshot's text grid, which
// a caret move only reads, and keeps the remembered column, so a multi-line field walks exactly as a
// value field did while an earlier Model copy still keeps its own caret.
func (f *copyOnWriteField) editKey(msg tea.KeyPressMsg) tea.Cmd {
	if f.editor == nil || !f.editor.movesCaretOnly(msg) {
		return f.edit(func(e *lineEditor) tea.Cmd { return e.editKey(msg) })
	}
	next := *f.editor
	cmd := next.editKey(msg)
	f.editor = &next
	return cmd
}
