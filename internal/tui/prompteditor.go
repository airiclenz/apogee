package tui

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/airiclenz/apogee/internal/domain"
)

// ----------------------------------------------------------------------------
// promptEditor — the chat input cluster lifted off the god-Model (review candidate #3)
// ----------------------------------------------------------------------------
//
// promptEditor gathers the loose input-side concerns the architecture review called one coherent
// concept: the textarea, the autocomplete overlay (+ its skillRegion edge-trigger), the workspace
// file cache, and the prompt drag-selection. The Model embeds it ANONYMOUSLY (model.go), so its
// fields and its self-contained methods promote onto the Model — m.input, m.autocomplete,
// m.caretTo(...) all still resolve — which keeps the value-copied Model idiom and every existing
// call site (and its tests) unchanged while the input state gains a home.
//
// The FIELD half of it — the textarea and the caret arithmetic over it — has since moved down one
// level into [lineEditor] (lineeditor.go), which this type embeds and the /settings value row builds
// its own of: a text field is not a chat prompt, and the pane must not inherit this one's vocabulary
// (recall, submit, the slash menu). Promotion means nothing above here moved.
//
// The lift is deliberately PARTIAL (design decision Option C): only methods that touch nothing but
// the editor's own fields live here. Methods that also read Model state the editor does not own —
// the theme, the window width/height, the display Options, the lifecycle state — stay on the Model
// rather than duplicate that state here (computeAutocomplete, acceptAutocomplete,
// insertSkillToken, highlightInput, accentTokens, inputContentRect, the region-arbitrating mouse
// handlers). No
// Model state is copied onto the editor, and the editor never touches the engine — it only turns
// what the human typed into send-ingredients the Model then routes.

// promptEditor owns the chat input cluster. The zero value is not usable — build one with
// newPromptEditor, which focuses the textarea and installs the file cache.
type promptEditor struct {
	// lineEditor is the field itself — the textarea and the caret arithmetic over it (lineeditor.go),
	// shared with the /settings value row. It is EMBEDDED so its field and methods promote onto the
	// promptEditor and on through the Model (m.input, m.caretTo(...) still resolve), which is the same
	// posture the Model embeds this type in: the chat box is a text field with the chat machinery
	// below around it.
	lineEditor

	// autocomplete is the chat mini-language suggestion overlay shown while typing: one merged menu
	// of commands and skills on a "/" token, and workspace files on "@". Every region follows the
	// TOKEN AT THE CARET and opens wherever the box is editable, interjections included. The zero
	// value is hidden.
	autocomplete autocompleteState

	// skillRegion tracks whether the input currently sits in a "/<partial>" menu region, so
	// recomputeAutocomplete can edge-trigger a catalog reload only when the menu OPENS (the
	// false→true transition) rather than on every keystroke inside it. It follows the region
	// itself, not autocomplete.active, so a region that momentarily shows no matches still
	// counts as open and does not re-reload on the next matching keystroke.
	//
	// It is also what says whether a finished re-scan is owed a repaint (foldSkillsReloaded), which
	// is why dismissAutocomplete clears it: a menu esc dismissed, or one a modal took the frame from,
	// is not a region a walk landing afterwards may paint back.
	skillRegion bool

	// fileRegion tracks whether the caret stands in an "@" file token (recomputeAutocomplete), the
	// skillRegion of the file menu: it says whether a workspace walk landing now is owed a repaint
	// (foldFilesListed). dismissAutocomplete and reset clear it for skillRegion's reason — a menu esc
	// dismissed is not one a walk landing afterwards may paint back.
	fileRegion bool

	// files memoises the workspace listing behind the "@" autocomplete so a typing burst reuses
	// one filesystem walk (filecache.go). A pointer — shared across the value-copied Model so
	// the cache survives each Update (ADR 0011); nil-safe (a nil cache holds nothing, walks never).
	files *fileCache

	// rowCount memoises the draft's wrapped row count on (value, width), so the several readers one
	// Update and View make of it — the box's height (rows), the transcript clamp settle re-derives
	// from it, and the hidden-row count on the box's border ([Model.hiddenDraftRows]) — measure the
	// draft once between edits. A pointer for the same reason as files (ADR 0011); nil-safe, so a
	// literal Model that never went through newPromptEditor counts afresh every time.
	rowCount *rowCountMemo

	// resizes counts the SetWidth and SetHeight calls [promptEditor.resize] made on the widget; read
	// by the tests that pin a keystroke which leaves the box's size alone as resizing nothing.
	resizes int

	// sel is the prompt's mouse drag-selection (mouse.go); the zero value is "no selection". It
	// is cleared by any keypress, a submit/reset, or a resize, so its visual coords never go
	// stale. It and the Model's transcriptSel never coexist (region arbitration in the mouse
	// handlers).
	sel fieldSel

	// recall is the prompt-recall state (recall.go): this workspace's recorded inputs, loaded once
	// at start-up from [Options.Recall]. The zero value is "nothing to recall", which is where an
	// unwired host leaves it — a plain value with a replaced-never-mutated slice, so it copies with
	// the Model like sel above (ADR 0011).
	recall promptRecall

	// keyDisambiguation records whether the terminal negotiated the enhanced (kitty) keyboard
	// protocol's key disambiguation — the thing that makes ⇧⏎ reach the program as a key of its
	// own instead of as a plain ⏎. It starts FALSE and is set from tea.KeyboardEnhancementsMsg
	// (foldKeyboardEnhancements, in this file), which capable terminals answer within the first
	// frames; on a terminal that never answers it stays false, which is the honest reading rather
	// than a guess.
	//
	// Only the idle legend reads it (idleLegend). The textarea's InsertNewline binding keeps
	// "shift+enter" either way — a chord the terminal never delivers costs nothing to leave bound,
	// and unbinding it would break the terminals that do.
	keyDisambiguation bool

	// images are the image parts attached for the NEXT message — by ctrl+v off the clipboard or by
	// a bracketed paste that is exactly an image file's path — shown on the one line above the box
	// ([Model.pendingImageRow]) and sent as UserInput.Images by the next idle submit. They are NOT
	// part of the draft: reset() leaves them, so they stay pending through an interjection, a child
	// message or a /command, and only the submit that sends them clears them. Replaced, never
	// mutated in place (attachImage clips before it appends), so a value-copied Model never shares
	// a slot with another (ADR 0011).
	images []domain.Image

	// clipboardSeq numbers the clipboard images this session attached, so each is named
	// clipboard-<n>.png and two pastes never read as one image twice.
	clipboardSeq int
}

// The prompt's two placeholders — what the empty box invites, which is not the same thing while a
// worker runs. At idle (and while answering an ask_user question) a message is SENT; while the
// model works it is queued as an interjection and delivered at the next boundary (ADR 0025), so
// the legend says what ⏎ will actually do and keeps esc's meaning visible.
//
// Neither is ever stored on the widget: the legend is DERIVED at paint from the Model's state
// ([Model.legend], runview.go) and set on the frame's local copy of the textarea (inputView), so a
// transition that changes what ⏎ does changes what the box says in the same frame, with no site to
// forget.
// Both legends advertise ↑ recall, and both earn it: the placeholder is drawn only on an EMPTY box,
// which is exactly the box where ↑ starts a walk through what this workspace has sent (recall.go),
// and the walk is live at idle and while a worker runs alike.
//
// The idle one comes in two forms because one of the keys it names is not always there: ⇧⏎ reaches
// the program only on a terminal that negotiated the enhanced keyboard protocol, and everywhere
// else the terminal folds it into a plain ⏎ — which is a SEND. Advertising it unconditionally
// therefore promises a newline and delivers a sent message, so the chord is named only once the
// answer to bubbletea's keyboard query says it will arrive (idleLegend).
const (
	idlePlaceholder      = "Send a message…  ⏎ send · ⌥⏎ newline · ↑ recall · ⌃c quit"
	idleShiftPlaceholder = "Send a message…  ⏎ send · ⇧⏎/⌥⏎ newline · ↑ recall · ⌃c quit"
	runningPlaceholder   = "queue a message…  ⏎ queue · ↑ recall · esc×2 cancel"
)

// The prompt's third invitation, in the three forms a run view takes it. Inside a view the box
// addresses the CHILD on screen rather than the conversation (ADR 0063), so the legend names that
// child — and names esc as the way BACK rather than as the stop gesture, which the view's claimant
// has taken off the key for as long as it is open (runview.go).
//
// Only a running child is invited to. A delegation whose report is in hand, and one no worker has
// dequeued yet, have no mailbox to queue into, so their legends say which of the two it is instead
// of promising a send the ⏎ would refuse ([Model.stageChildMessage]). Neither names ⏎ at all, for
// idleShiftPlaceholder's reason: a legend may only advertise a key that does something.
//
// They carry the name as a %s and are spelled HERE beside the other two, so the box has one place
// that decides what it invites and layout.md has one wording to match.
const (
	childRunningPlaceholder   = "Message %s…  ⏎ send · ↑ recall · esc back"
	childFinishedPlaceholder  = "%s has finished · esc back"
	childScheduledPlaceholder = "%s has not started · esc back"
)

// childLegend is what the empty box invites while the run view of the delegation named name is
// open, chosen by that run's own lifecycle ([childPhaseOf]). [Model.legendFor] derives it per
// frame exactly as it derives idleLegend's.
func childLegend(name string, phase childPhase) string {
	switch phase {
	case childRunning:
		return fmt.Sprintf(childRunningPlaceholder, name)
	case childOver:
		return fmt.Sprintf(childFinishedPlaceholder, name)
	default:
		return fmt.Sprintf(childScheduledPlaceholder, name)
	}
}

// cursorShapes maps each name in the caret vocabulary onto the renderer constant it means. Only
// this half lives here: the NAMES live in [domain] (uivocab.go), so internal/config can validate a
// `cursor-shape:` value without importing the renderer, and the tea typing cannot travel with them
// because domain is a leaf that imports nothing beyond the standard library.
// TestCursorShapeNamesAllDraw pins that every name domain offers has an entry here.
var cursorShapes = map[string]tea.CursorShape{
	"block":     tea.CursorBlock,
	"underline": tea.CursorUnderline,
	"bar":       tea.CursorBar,
}

// defaultCursorShape is what an unset config value resolves to: what the domain's default NAME
// ([domain.DefaultCursorShapeName]) is drawn as.
var defaultCursorShape = cursorShapes[domain.DefaultCursorShapeName]

// ParseCursorShape maps a config value onto the shape the prompt's caret is drawn with. "" ⇒ the
// default (block); an unknown value is an error naming the shapes. Both halves of that refusal are
// the domain's, asked for rather than restated ([domain.ValidCursorShapeName],
// [domain.UnknownCursorShapeError]), so this package holds neither a second list nor a second
// wording to drift from. The caller names the key it read the value from — this package does not
// know the config schema (as with [ParseSpinnerStyle]).
//
// The set is closed at three because that is what a terminal cursor can be. Inheriting the shape
// the terminal itself is configured with is deliberately NOT among them: a Bubble Tea program names
// a shape on every frame and never emits the DECSCUSR reset while it runs, so there is nothing to
// inherit back into — this key is the honest substitute (the terminal's own cursor returns on exit).
func ParseCursorShape(s string) (tea.CursorShape, error) {
	if s == "" {
		return defaultCursorShape, nil
	}
	if !domain.ValidCursorShapeName(s) {
		return defaultCursorShape, domain.UnknownCursorShapeError(s)
	}
	return cursorShapes[s], nil
}

// newPromptEditor builds the idle input cluster: the shared text field (newLineEditor — focused,
// filled with the active scheme's `surface` tone, the terminal's own steady caret in the given
// shape), given the chat box's own two differences from every other field in this package, and an
// empty workspace file cache.
//
// It is the one field built with NO caret glyph ([lineEditor.caret]): the chat box is painted as
// itself rather than into a popup row, so the caret the human sees is the terminal's own and there
// is nothing for textWithCaret to draw.
func newPromptEditor(shape tea.CursorShape, surface color.Color) promptEditor {
	e := newLineEditor(shape, surface, "")
	// No placeholder is seeded: the legend is derived at every paint ([Model.legend]), so the
	// widget the Model holds never carries one.
	// Plain Enter submits (intercepted in handleKey), so the textarea's newline binding is
	// repurposed: shift+enter works on terminals that support the Kitty keyboard protocol,
	// and alt+enter / ctrl+j are byte-distinct fallbacks that insert a newline everywhere.
	e.input.KeyMap.InsertNewline.SetKeys("shift+enter", "alt+enter", "ctrl+j")
	return promptEditor{lineEditor: e, files: &fileCache{}, rowCount: &rowCountMemo{}}
}

// submitParse parses the editor's current input through the chat mini-language (command.go): the
// verb or the message text, its @file references, and its inline "/id" skill references. It reads the
// editor without mutating it: the caller resets the editor only once it has decided the parse is a
// message to send (a recognised /command routes without a reset). This is the editor's "turn what
// I hold into send-ingredients" seam — unit-testable without a Model or a fake engine.
//
// known is the catalog predicate parseInput resolves skill tokens against. The editor does not own
// the catalog (it owns nothing but the box — the partial-lift rule above), so the Model passes its
// own [Model.knownSkillID] in rather than this type growing a copy of Model state.
//
// The pending images ride the parse ([parsedInput.images]) so the send that commits them reads them
// from the same value as the text; the staging paths, which stay text-only, ignore them.
func (e promptEditor) submitParse(known func(string) bool) parsedInput {
	parsed := parseInput(e.input.Value(), known)
	if parsed.kind == kindMessage {
		parsed.images = e.images
	}
	return parsed
}

// attachImage adds img to the pending images, or refuses it — leaving the pending set as it was —
// when it breaks one of the domain caps: over domain.MaxImageBytes on its own, or past
// domain.MaxMessageImageBytes beside what is already pending. The wording is the engine's own
// refusal of an over-cap image, so the two producers say the same thing.
func (e *promptEditor) attachImage(img domain.Image) error {
	attached := 0
	for _, pending := range e.images {
		attached += len(pending.Data)
	}
	size := len(img.Data)
	if size > domain.MaxImageBytes {
		return fmt.Errorf("image %q is %d bytes, over the %d-byte cap on one image", img.Name, size, domain.MaxImageBytes)
	}
	if attached+size > domain.MaxMessageImageBytes {
		return fmt.Errorf("image %q brings this message's images to %d bytes, over the %d-byte cap on one message",
			img.Name, attached+size, domain.MaxMessageImageBytes)
	}
	e.images = append(slices.Clip(e.images), img)
	return nil
}

// dropLastImage removes the newest pending image and reports whether there was one — Backspace's
// last answer on an empty box, after the queued rows (handleKey).
func (e *promptEditor) dropLastImage() bool {
	n := len(e.images)
	if n == 0 {
		return false
	}
	e.images = slices.Clip(e.images[:n-1])
	if len(e.images) == 0 {
		e.images = nil
	}
	return true
}

// nextClipboardName is the name the next clipboard image is attached under: clipboard-<n>.png,
// counted per session.
func (e *promptEditor) nextClipboardName() string {
	e.clipboardSeq++
	return fmt.Sprintf("clipboard-%d.png", e.clipboardSeq)
}

// pendingImageLine is the pending images as the line above the box shows them —
// "attached: <name> (<size>)" joined by " · " — or "" when none is pending.
func (e promptEditor) pendingImageLine() string {
	return attachedLine(imageMarksOf(e.images))
}

// imageMark is one image as the transcript remembers a send carried it: the name it was attached
// under and its size in bytes — never its data, which the engine holds and the scrollback does not
// need to say what went out.
type imageMark struct {
	name string
	size int
}

// imageMarksOf states images as the marks the attach line and the sent user block name them by,
// nil when there are none.
func imageMarksOf(images []domain.Image) []imageMark {
	if len(images) == 0 {
		return nil
	}
	marks := make([]imageMark, 0, len(images))
	for _, img := range images {
		marks = append(marks, imageMark{name: img.Name, size: len(img.Data)})
	}
	return marks
}

// attachedLine is marks the one way apogee names attached images — "attached: <name> (<size>)"
// joined by " · " — or "" when there are none. The pending line above the box
// ([promptEditor.pendingImageLine]) and the sent user block's row (renderUserBlock) both read it,
// so what the human saw waiting is word for word what the block says went out.
func attachedLine(marks []imageMark) string {
	if len(marks) == 0 {
		return ""
	}
	parts := make([]string, 0, len(marks))
	for _, mark := range marks {
		parts = append(parts, mark.name+" ("+imageSize(mark.size)+")")
	}
	return "attached: " + strings.Join(parts, " · ")
}

// imageSize is n bytes the way the pending-image line reads it: bytes below a KiB, else KiB or
// MiB to one decimal.
func imageSize(n int) string {
	const kib, mib = 1024, 1024 * 1024
	switch {
	case n < kib:
		return fmt.Sprintf("%d B", n)
	case n < mib:
		return fmt.Sprintf("%.1f KiB", float64(n)/kib)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/mib)
	}
}

// pastedImagePath reports the image file a bracketed paste names when the paste is EXACTLY one
// path — surrounding whitespace and one pair of matching quotes aside, the shapes a terminal's
// drag-and-drop writes — of an existing regular file whose leading bytes are an image signature
// (imageMediaType). A relative path is read against workspace and a leading "~/" against the home
// directory. ok is false for anything else, and the paste then inserts its text as it always has.
func pastedImagePath(content, workspace string) (path, mediaType string, ok bool) {
	candidate := strings.TrimSpace(content)
	if candidate == "" || strings.ContainsAny(candidate, "\n\r") {
		return "", "", false
	}
	if len(candidate) >= 2 && (candidate[0] == '\'' || candidate[0] == '"') && candidate[len(candidate)-1] == candidate[0] {
		candidate = candidate[1 : len(candidate)-1]
	}
	if rest, found := strings.CutPrefix(candidate, "~/"); found {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", "", false
		}
		candidate = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(candidate) {
		if workspace == "" {
			return "", "", false
		}
		candidate = filepath.Join(workspace, candidate)
	}
	info, err := os.Stat(candidate)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", false
	}
	head, err := readHead(candidate, imageSniffBytes)
	if err != nil {
		return "", "", false
	}
	mediaType = imageMediaType(head)
	if mediaType == "" {
		return "", "", false
	}
	return candidate, mediaType, true
}

// readHead reads at most n leading bytes of the file at path.
func readHead(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, n)
	read, err := f.Read(buf)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	return buf[:read], nil
}

// idleLegend is the idle invitation as it stands for THIS terminal: the ⇧⏎ form once key
// disambiguation was negotiated, the ⌥⏎-only form until then. [Model.legend] reads it per frame
// rather than naming a constant, so there is one place that decides which chords the box may
// claim.
//
// The default is the pessimistic one on purpose: a terminal that supports the protocol confirms it
// within the first frames and the next frame's legend reflects it (setKeyDisambiguation), while one
// that never will keeps a legend naming only keys it actually delivers. ⌥⏎ is byte-distinct and works
// everywhere; ctrl+j remains a working, undocumented third fallback.
func (e promptEditor) idleLegend() string {
	if e.keyDisambiguation {
		return idleShiftPlaceholder
	}
	return idlePlaceholder
}

// setKeyDisambiguation records the terminal's answer to the keyboard-protocol query. The answer
// lands a few frames after start-up, by which time the pessimistic idle legend is already on
// screen; nothing is re-resolved here because nothing was stored — the next frame derives the
// legend afresh and reads the flag (idleLegend).
func (e *promptEditor) setKeyDisambiguation(ok bool) {
	e.keyDisambiguation = ok
}

// reset clears the editor back to empty after a message is sent: it empties the textarea, closes
// the autocomplete overlay and clears the skillRegion edge-trigger with it. Emptying the textarea
// is all it takes to drop the skills too — they are /tokens IN the text, not state beside it. The
// prompt drag-selection is already gone by here — the keypress that reached submit cleared it
// (handleKey).
//
// The edge-trigger is cleared for dismissAutocomplete's reason: an emptied box sits in no menu
// region, so leaving it true would make the NEXT "/" typed a non-opening — recomputeAutocomplete
// would skip its re-scan and the menu would list the catalog as it stood before the submit. Submit
// on an exact "/skill" token is the reachable case: the region is open at the moment ⏎ lands.
func (e *promptEditor) reset() {
	e.input.Reset()
	e.autocomplete = autocompleteState{}
	e.skillRegion = false
	e.fileRegion = false
}

// rows reports the textarea's height in visual rows for a given text width: the rows its current
// content wraps to (inputContentRows mirrors the widget's own wrap), clamped to
// [minInputRows, maxInputRows]. The box grows as the human types a multi-line message and stops
// growing at the cap, where the textarea scrolls internally. innerWidth is a Model concern (it
// derives from the window), so the Model passes it in rather than the editor duplicating it.
func (e promptEditor) rows(innerWidth int) int {
	return clampInt(e.contentRows(innerWidth), minInputRows, maxInputRows)
}

// resize sizes the box's widget to width text columns and height rows, calling the widget's setter
// only for a dimension that moved, and reports whether either moved — the caller's cue to re-clamp
// the widget's scroll onto the caret ([lineEditor.reseatInput]). An unchanged size is skipped rather
// than re-applied because each setter is not free on a long draft: SetHeight re-runs the widget's
// repositioning, which re-measures every wrapped line above the caret, and a keystroke's own widget
// Update has just done that over the edited draft. The re-clamps that a value set OUTSIDE the
// widget's Update owes — a recall, an ask's restored draft, a seated caret — are the setters' own
// explicit calls ([lineEditor.setValue]'s MoveToEnd, [lineEditor.seatCaret]'s SetHeight), not this.
func (e *promptEditor) resize(width, height int) bool {
	widthBefore, heightBefore := e.input.Width(), e.input.Height()
	if width != widthBefore {
		e.input.SetWidth(width)
		e.resizes++
	}
	if height != heightBefore {
		e.input.SetHeight(height)
		e.resizes++
	}
	return e.input.Width() != widthBefore || e.input.Height() != heightBefore
}

// contentRows is [inputContentRows] of the current draft at innerWidth, served from the rowCount
// memo while neither has changed since it was last measured — unclamped, the figure both rows and
// [Model.hiddenDraftRows] start from.
func (e promptEditor) contentRows(innerWidth int) int {
	return e.rowCount.rows(e.input.Value(), innerWidth)
}

// rowCountMemo is the draft's row count at the last two widths it was measured at: the box measures
// at its full text width to ask whether the overflow bar shows ([Model.inputScrollbarShown]) and at
// the width the bar leaves to size and count the box ([Model.inputInnerWidth]), so one slot would
// recount on every alternate ask. Each slot holds a (value, width) pair, its count, and the wrap of
// every logical line behind that count; the value comparison is a byte compare at worst.
//
// A changed draft misses both slots by value, and the recount at a width starts from the slot
// already holding that width: a line's rows depend on nothing but the line and the width, so the
// lines the edit left alone on either side of it — the unchanged prefix and suffix — keep their
// wrap, and only the lines between are wrapped again. One key typed into a long draft costs one line
// per width, not every line of the draft. No explicit reset is needed.
type rowCountMemo struct {
	slots  [rowCountSlots]rowCountSlot
	last   int // index of the slot hit or filled most recently; the other is the eviction choice
	misses int // recounts taken; read by the tests that pin one measure per width per frame
	wraps  int // logical lines wrapped by those recounts; read by the tests that measure a key's wrapping
}

// rowCountSlots is how many widths the memo keeps a count for: the box's full text width and the
// one its overflow bar leaves.
const rowCountSlots = 2

// rowCountSlot is one memoised measure: the draft value and width it was taken at, the value's
// logical lines ([inputLines]), each line's [wrapRowStarts] at that width, and the rows they add up
// to. It is also the draft's row-start table: rowBases and lineOffsets say where each logical line
// begins in visual rows and in bytes, so the caret's row ([rowCountSlot.rowsAbove]) and an accent's
// rows ([rowCountSlot.cellSpans]) are read off it without splitting or re-wrapping the lines above
// them. Its slices are handed out read-only — a recount builds fresh ones and never writes into a
// slot's, so a reader holding one is never changed under.
type rowCountSlot struct {
	value       string
	width       int
	count       int
	lines       []string
	lineStarts  [][]int
	rowBases    []int // rowBases[i] is the visual rows lines[:i] wrap to
	lineOffsets []int // lineOffsets[i] is the byte offset into value lines[i] starts at
	valid       bool
}

// rows reports inputContentRows(value, width), served from the memo ([rowCountMemo.measure]). A nil
// memo recounts every time and tallies nothing.
func (c *rowCountMemo) rows(value string, width int) int {
	if c == nil {
		return inputContentRows(value, width)
	}
	return c.measure(value, width).count
}

// table is the row-start table of value at width: the memo's slot for the pair ([rowCountMemo.measure]),
// or, from a nil memo, one measured afresh and kept nowhere.
func (c *rowCountMemo) table(value string, width int) rowCountSlot {
	if c == nil {
		return (&rowCountMemo{}).recount(rowCountSlot{}, value, max(width, 1))
	}
	return c.measure(value, width)
}

// measure is the slot for (value, width), recounting only when neither slot holds the pair. A
// recount overwrites the slot holding the same width when there is one — it is the stale measure of
// an earlier draft at this width, and the base the new one reuses lines from — and otherwise evicts
// an empty slot first, then one holding another draft, and otherwise the slot not hit last, so after
// a resize the stale pair of one draft gives way to the new full and narrow widths in turn instead
// of the two new widths evicting each other. Its lineStarts are the per-line row starts the count
// adds up, each indexing its own line's runes.
func (c *rowCountMemo) measure(value string, width int) rowCountSlot {
	width = max(width, 1) // inputContentRows' floor, so the two wrap alike
	for i := range c.slots {
		if s := c.slots[i]; s.valid && s.width == width && s.value == value {
			c.last = i
			return s
		}
	}
	victim := c.victim(value, width)
	c.slots[victim] = c.recount(c.slots[victim], value, width)
	c.last = victim
	c.misses++
	return c.slots[victim]
}

// recount measures value at width, reusing base's wrap for every line of the unchanged prefix and
// suffix the two drafts share when base was taken at the same width. Each line actually wrapped is
// tallied on wraps.
func (c *rowCountMemo) recount(base rowCountSlot, value string, width int) rowCountSlot {
	lines := inputLines(value)
	starts := make([][]int, len(lines))
	bases := make([]int, len(lines))
	offsets := make([]int, len(lines))
	prefix, suffix := 0, 0
	if base.valid && base.width == width {
		prefix, suffix = sharedEnds(base.lines, lines)
	}
	count, offset := 0, 0
	for i, line := range lines {
		bases[i], offsets[i] = count, offset
		offset += len(line) + 1 // the +1 is the boundary inputLines split on: one byte, '\n' or '\r'
		switch {
		case i < prefix:
			starts[i] = base.lineStarts[i]
		case i >= len(lines)-suffix:
			starts[i] = base.lineStarts[i-len(lines)+len(base.lines)]
		default:
			starts[i] = wrapRowStarts([]rune(line), width)
			c.wraps++
		}
		count += len(starts[i])
	}
	return rowCountSlot{
		value:       value,
		width:       width,
		count:       count,
		lines:       lines,
		lineStarts:  starts,
		rowBases:    bases,
		lineOffsets: offsets,
		valid:       true,
	}
}

// rowsAbove is the visual rows the logical lines above line wrap to — the caret's row less its
// sub-row within its own line ([lineEditor.wheelRows]). A line past the draft's last counts every row.
func (s rowCountSlot) rowsAbove(line int) int {
	if line >= len(s.rowBases) {
		return s.count
	}
	return s.rowBases[max(line, 0)]
}

// lineAt is the logical line holding byte offset off of the slot's value and the rune column it
// stands at there, as [offsetToLineCol] answers for the rune offset of the same position: an offset
// on a line's end belongs to that line, one past the end of the value clamps to its last rune.
func (s rowCountSlot) lineAt(off int) (line, col int) {
	off = clampInt(off, 0, len(s.value))
	line = sort.Search(len(s.lineOffsets), func(i int) bool { return s.lineOffsets[i] > off }) - 1
	text := s.lines[line]
	return line, utf8.RuneCountInString(text[:min(off-s.lineOffsets[line], len(text))])
}

// cellSpans is [inputCellSpans] read off the row-start table: the byte range [start,end) of the
// slot's value mapped onto the visual rows and display cells the textarea draws it at, at the slot's
// width. The rows above the range come from rowBases and its own line's wrap from lineStarts, so no
// line is split or wrapped again; a range crossing a logical line yields nothing, as there.
func (s rowCountSlot) cellSpans(measure widthAuthority, start, end int) []inputCellSpan {
	if end <= start {
		return nil
	}
	line, col0 := s.lineAt(start)
	endLine, col1 := s.lineAt(end)
	if line != endLine {
		return nil
	}
	return lineCellSpans(measure, []rune(s.lines[line]), s.lineStarts[line], s.rowBases[line], col0, col1)
}

// sharedEnds is how many leading and trailing lines old and next have in common, the two never
// overlapping: together they cover at most the shorter of the two, so an edit that only inserted or
// deleted whole lines leaves the rest matched once, never twice.
func sharedEnds(old, next []string) (prefix, suffix int) {
	limit := min(len(old), len(next))
	for prefix < limit && old[prefix] == next[prefix] {
		prefix++
	}
	for suffix < limit-prefix && old[len(old)-1-suffix] == next[len(next)-1-suffix] {
		suffix++
	}
	return prefix, suffix
}

// victim picks the slot a recount of value at width overwrites: the slot holding width, else an
// empty slot, else one holding a different draft, else the least recently hit.
func (c *rowCountMemo) victim(value string, width int) int {
	for i, s := range c.slots {
		if s.valid && s.width == width {
			return i
		}
	}
	for i, s := range c.slots {
		if !s.valid {
			return i
		}
	}
	for i, s := range c.slots {
		if s.value != value {
			return i
		}
	}
	return (c.last + 1) % rowCountSlots
}

// foldKeyboardEnhancements folds the terminal's answer to bubbletea's kitty-keyboard query into
// the prompt editor: non-zero flags mean key disambiguation is on.
//
// The query is sent on the first frame and again whenever the enhancements or the screen switch
// (bubbletea/v2@v2.0.8/cursed_renderer.go:378-393), so a capable terminal is heard from within the
// first frames and one that is not simply never sends this. Non-zero flags mean key disambiguation
// is on, which is the ONLY condition under which ⇧⏎ arrives as anything other than a plain ⏎; the
// prompt legend is the one thing that must not claim the chord before then (idleLegend). Nothing
// else in the program reads this message — like the mode report it is consumed by its fold rather
// than falling through to the input widget, which ignores it.
func (m Model) foldKeyboardEnhancements(msg tea.KeyboardEnhancementsMsg) (tea.Model, tea.Cmd) {
	m.setKeyDisambiguation(msg.SupportsKeyDisambiguation())
	return m, nil
}

// foldPaste folds one bracketed paste into whichever surface is being typed at: the pane table is
// walked first ([Model.walkText] — the /settings pane, a list pane's filter or field, the approval's
// rule field, the ask's borrowed box), and otherwise the paste goes into the draft (pasteIntoDraft).
//
// Bracketed paste (default-on in bubbletea v2) is an edit, so it must run the same post-edit
// refresh a keypress does — without it a multi-line paste renders unwrapped until the next key, the
// autocomplete overlay is computed from stale input, and a live drag-selection's cached cell
// offsets no longer match the value (a later copy would take the wrong runes). It lands wherever
// the box is editable — including while a worker runs, where the pasted text is staged as an
// interjection (ADR 0025) — and is dropped at the inert states, exactly as keys are. Mirrors
// handleKey's edit path.
//
// The panes are asked FIRST and in the order the keys ask them, for the reason handleKey asks them
// first: while a modal pane is up it is the surface the human is typing at, and nothing is typed into
// the prompt box while a pop-up is up (layout.md) — the /settings pane hides the box altogether.
func (m Model) foldPaste(msg tea.PasteMsg) (tea.Model, tea.Cmd) {
	if next, cmd, claimed := m.walkText(msg); claimed {
		return next, cmd
	}
	return m.pasteIntoDraft(msg)
}

// pasteIntoDraft lands a bracketed paste in the prompt draft wherever the box is editable: as an
// attached image when it is exactly an image file's path (attachPastedImage), and otherwise typed into
// the box (pasteIntoBox). It is the box's half of [Model.foldPaste], and the ask's borrowed box takes a
// paste through it too ([Model.promptText]).
func (m Model) pasteIntoDraft(msg tea.PasteMsg) (Model, tea.Cmd) {
	if !m.inputEditable() {
		return m, nil
	}
	if next, cmd, attached := m.attachPastedImage(msg.Content); attached {
		return next, cmd
	}
	return m.pasteIntoBox(msg)
}

// pasteIntoBox types pasted text into the prompt box and runs the post-edit refresh: the edit path
// a bracketed paste ([Model.foldPaste]) and a ctrl+v of clipboard text ([Model.foldClipboardText])
// share, so both recompute the autocomplete overlay and reschedule the skill-hint band. It asks
// inputEditable itself, because a ctrl+v's text arrives after a clipboard read the box may have
// stopped being editable during.
func (m Model) pasteIntoBox(msg tea.PasteMsg) (Model, tea.Cmd) {
	if !m.inputEditable() {
		return m, nil
	}
	cmd := m.editDraft(draftMsg(msg), draftRederive)
	return m, cmd
}

// draftOverlay is what a draft edit does to the autocomplete overlay once the text has changed — the
// one after-edit duty [Model.editDraft] cannot decide for its caller, because the right answer turns
// on what the edit MEANT rather than on what it wrote.
type draftOverlay uint8

const (
	// draftRederive re-derives the overlay from the edited draft in the live states
	// (recomputeAutocomplete) — what a typed key, a paste and a popped interjection owe it, since
	// each can leave the caret in a region the box was not in before. A completion splice re-derives
	// in every state and so keeps the overlay here and recomputes itself (spliceCompletion).
	draftRederive draftOverlay = iota

	// draftDismiss closes the overlay (dismissAutocomplete) — a draft the question borrowed, a
	// recalled entry whose "/command" would otherwise pop a menu that steals the walk's ↑/↓, and a
	// command token cut out of the draft because running it consumed it.
	draftDismiss

	// draftKeep leaves the overlay exactly as it stands — the ask's answer and restore (the overlay
	// was dismissed when the question borrowed the box) and a popped queued command, which is
	// complete as restored and invites ⏎ rather than a menu. A completion splice keeps it too, then
	// re-derives it itself in every state (spliceCompletion).
	draftKeep
)

// editDraft is the one door every write to the prompt draft goes through: it runs the duties every
// edit owes, then change, then the overlay policy the caller names, and returns whatever Cmd the
// change and the policy ask for.
//
// The duties, in order, and why each runs BEFORE the value changes:
//   - the drag-selection is dropped: its cached visual offsets name the old text, and a later copy
//     would take the wrong runes (mouse.go);
//   - recall mode ends: whatever the box holds after an edit is the human's own draft, not an
//     untouched recalled entry (dropRecall). A caller that is ENTERING recall marks the walk after
//     this returns (showRecall) — a marker set ahead of the call would be cleared here;
//   - the widget's wrap memo is sized to the draft (fitWrapMemo), since an Update rebuilds it to
//     MaxHeight.
//
// The send-boundary empty ([promptEditor.reset]) is not an edit and does not come here, and neither
// does a Msg the widget is only told about ([Model.foldWidgetMsg]). The re-layout the box's new
// height owes stays with the caller, which knows whether the frame is laid out again anyway.
func (m *Model) editDraft(change func(*promptEditor) tea.Cmd, overlay draftOverlay) tea.Cmd {
	m.sel = fieldSel{}
	m.dropRecall()
	m.fitWrapMemo()
	cmd := change(&m.promptEditor)
	switch overlay {
	case draftRederive:
		if m.state.live() {
			var reload tea.Cmd
			*m, reload = m.recomputeAutocomplete()
			cmd = tea.Batch(cmd, reload) // a "/" menu the edit opened owes a catalog re-scan, off the loop
		}
	case draftDismiss:
		m.dismissAutocomplete()
	case draftKeep:
	}
	return cmd
}

// draftMsg is the edit a keypress or a paste makes: the Msg is handed to the widget, which types it
// at the caret, and whatever Cmd the widget asks for is carried out.
func draftMsg(msg tea.Msg) func(*promptEditor) tea.Cmd {
	return func(e *promptEditor) tea.Cmd {
		var cmd tea.Cmd
		e.input, cmd = e.input.Update(msg)
		return cmd
	}
}

// emptyDraft is the edit that empties the box — the ask borrowing it and handing it back answered,
// and ↓ walking off the newest recalled entry.
func emptyDraft(e *promptEditor) tea.Cmd {
	e.input.Reset()
	return nil
}

// draftTo is the edit that replaces the whole draft with s, caret at its end ([lineEditor.setValue]).
func draftTo(s string) func(*promptEditor) tea.Cmd {
	return func(e *promptEditor) tea.Cmd {
		e.setValue(s)
		return nil
	}
}

// draftSpliced is the edit that replaces the whole draft with s and seats the caret at byte offset
// caret — a completion written over, or cut out of, the middle of a draft, where the end of the text
// is the wrong place for the caret ([lineEditor.caretToOffset]).
func draftSpliced(s string, caret int) func(*promptEditor) tea.Cmd {
	return func(e *promptEditor) tea.Cmd {
		e.input.SetValue(s)
		e.caretToOffset(caret)
		return nil
	}
}

// draftCut is the edit Backspace and Del make while the box holds a drag-selection: the span is cut
// out and the caret left where it began ([lineEditor.deleteSelection]).
func draftCut(sel fieldSel) func(*promptEditor) tea.Cmd {
	return func(e *promptEditor) tea.Cmd {
		e.deleteSelection(sel)
		return nil
	}
}

// attachPastedImage claims a bracketed paste that is exactly the path of an image file
// (pastedImagePath) while the bound server accepts images ([Model.serverAcceptsImages]): the file
// is read and attached as a pending image named by its base name instead of the path being typed
// into the box. A server without `vision: true` gets the text, as before images existed, and so
// does any paste that is not one image path. A file that breaks a cap, or that cannot be read, is
// refused with a status-line flash and nothing is typed — the paste was claimed as an image.
func (m Model) attachPastedImage(content string) (Model, tea.Cmd, bool) {
	if !m.serverAcceptsImages() {
		return m, nil, false
	}
	path, mediaType, ok := pastedImagePath(content, m.opts.Workspace)
	if !ok {
		return m, nil, false
	}
	name := filepath.Base(path)
	info, err := os.Stat(path)
	if err == nil && info.Size() > domain.MaxImageBytes {
		err = fmt.Errorf("image %q is %d bytes, over the %d-byte cap on one image", name, info.Size(), domain.MaxImageBytes)
		return m, m.showFlash(err.Error()), true
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return m, m.showFlash(fmt.Sprintf("image %q could not be read: %v", name, err)), true
	}
	if err := m.attachImage(domain.Image{Name: name, MediaType: mediaType, Data: data}); err != nil {
		return m, m.showFlash(err.Error()), true
	}
	return m, nil, true
}

// foldWidgetMsg routes a Msg no arm of [Model.Update] names to the focused input widget, so it
// sees its own (a focus/blur report, say).
//
// The cursor is no longer among them: with the virtual cursor retired no blink Msg is ever
// scheduled, and the real cursor is placed by View rather than driven by a Msg chain.
//
// The pane table is walked first ([Model.walkText]): "the focused input" is the /settings field while
// the pane has one open, or the approval's rule field, and this walk is the only route such a field can
// be reached by: the clipboard reply its own ctrl+v asks for is a Msg of the
// widget package's own unexported type, which no arm of the switch can name (settingsEditorMsg,
// lineEditor.editMsg).
func (m Model) foldWidgetMsg(msg tea.Msg) (tea.Model, tea.Cmd) {
	if next, cmd, claimed := m.walkText(msg); claimed {
		return next, cmd
	}
	m.fitWrapMemo() // the widget rebuilds its wrap memo to MaxHeight on Update (lineeditor.go)
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}
