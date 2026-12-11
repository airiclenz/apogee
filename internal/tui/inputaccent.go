package tui

import (
	"strings"

	"github.com/airiclenz/apogee/internal/refs"
)

// ----------------------------------------------------------------------------
// Inline token accents — the prompt's tokens light up when they RESOLVE
// ----------------------------------------------------------------------------
//
// The mini-language is typed as ordinary prose, so nothing in the box says which words of a draft
// the machine will act on. This is that answer, and it is deliberately a narrow one: a "/token"
// takes the skill accent exactly when it names a catalog id, an "@token" takes the file accent
// exactly when its path is in the workspace listing, and everything else — prose, a path like
// /usr/bin, a mistyped id, a file that does not exist — stays plain. The styling therefore doubles
// as live validation: a typo visibly fails to light up while it is being typed, which is the
// cheapest possible correction loop and needs no note, no popup, and no key.
//
// It is a POST-RENDER pass over the textarea's own rendered block (accentTokens), composed inside
// [Model.inputView] before the drag-selection overlay so the selection strips and re-wins over any
// accent it covers (shadeCells, mouse.go). The widget draws the text; this only re-styles cells the
// widget already drew, which is why no copy of its content is needed here — only a mirror of where
// it WRAPPED it (wrapRowStarts), so a token that straddles a soft-wrap is painted on both rows.
//
// Nothing here may touch the disk: View runs on every frame. The "@" half asks the file cache what
// it already HOLDS (fileCache.holds) and never asks it to walk, so a cold or foreign-rooted cache
// renders the token plain and the accent appears once the "@" overlay's next lookup has warmed the
// listing.

// accentKind names which of the two token shapes an accent paints, and so which theme style it
// wears. It is not a property of the text — the same word is one kind or plain prose depending on
// whether it resolves — which is why the spans are re-derived per frame rather than stored.
type accentKind int

const (
	accentSkill accentKind = iota // a "/id" token naming a catalog skill
	accentFile                    // an "@path" token naming a file the workspace listing holds
)

// accentSpan is one resolving token as a byte range into the prompt value, with the kind that
// decides its colour.
type accentSpan struct {
	start, end int
	kind       accentKind
}

// inputCellSpan is one row-slice of a painted token: an ABSOLUTE visual row of the textarea's
// content (counted from the top of the value, so the caller subtracts ScrollYOffset to reach a
// screen row — the highlightInput posture) and the display-cell range [c0,c1) the token covers on
// it. A token confined to one row yields one of these; a token straddling a soft-wrap yields one
// per row it spans.
type inputCellSpan struct{ row, c0, c1 int }

// resolvingTokens locates the prompt tokens that resolve RIGHT NOW, in the order they will be
// painted. Both halves read the same predicates the rest of the package does — [Model.knownSkillID]
// for the catalog, [Model.knownWorkspaceFile] for the listing — so what lights up is exactly what
// the parse layer would recognise, and a token left plain is one that would travel as prose.
func (m Model) resolvingTokens() []accentSpan {
	value := m.input.Value()
	if value == "" {
		return nil
	}
	var spans []accentSpan
	for _, sp := range refs.SkillSpans(value, m.knownSkillID) {
		spans = append(spans, accentSpan{start: sp.Start, end: sp.End, kind: accentSkill})
	}
	for _, sp := range refs.FileSpans(value) {
		if m.knownWorkspaceFile(sp.Name) {
			spans = append(spans, accentSpan{start: sp.Start, end: sp.End, kind: accentFile})
		}
	}
	return spans
}

// knownWorkspaceFile reports whether path names a file the workspace listing already holds. It is
// the file half's resolve test, and it is deliberately the CACHE's answer rather than the disk's:
// the render path may not walk (fileCache.holds), so an unwarmed listing renders the token plain
// and self-heals on the next "@" lookup instead of stalling a frame on a filesystem walk.
func (m Model) knownWorkspaceFile(path string) bool {
	return m.files.holds(m.opts.Workspace, path)
}

// accentTokens overlays the resolving tokens' accents on the textarea's rendered block, working
// purely in visual-cell space like [Model.highlightInput]: each token's byte range becomes the
// row-slices the widget drew it on ([rowCountSlot.cellSpans]), ScrollYOffset maps those absolute
// rows onto the visible ones, and shadeCells re-renders exactly those cells under the token's style.
// Rows scrolled out of view are skipped, so a draft taller than the box costs only the spans it shows.
//
// The rows come off the draft's row-start table — the prompt's row-count memo, which the box's
// height has already measured the draft at this width into — so an unchanged draft is wrapped again
// by no accent, however many it holds. [inputCellSpans] is the same mapping worked out cold.
//
// Overlapping accents cannot occur (the two grammars claim disjoint tokens), and two accents on one
// row compose: shadeCells slices by display cell through the width authority, which leaves the
// flanking parts — the first accent among them — exactly as they were.
func (m Model) accentTokens(view string) string {
	spans := m.resolvingTokens()
	if len(spans) == 0 {
		return view
	}
	width := m.input.Width() // the widget's own text width: what it wrapped by, so what to mirror
	if width < 1 {
		return view // no text width, no row a token was drawn on (inputCellSpans)
	}
	draft := m.promptEditor.rowCount.table(m.input.Value(), width)
	scroll := m.input.ScrollYOffset()
	lines := strings.Split(view, "\n")
	for _, sp := range spans {
		style := m.th.skillToken
		if sp.kind == accentFile {
			style = m.th.fileToken
		}
		for _, cs := range draft.cellSpans(m.th.measure, sp.start, sp.end) {
			r := cs.row - scroll
			if r < 0 || r >= len(lines) {
				continue // above or below the rows the box currently shows
			}
			// The clamp, the columns and the cut are all the PAINTER's measure (width.go): the
			// cells being re-styled are cells the terminal already painted, so a bound or a
			// slice in any other measure names a different run of cells than the one on screen.
			// Only the ROW came from the widget's own wrap (the row-start table → wrapRowStarts), and
			// that split is the whole rule for a widget mirror: WHICH runes the widget put on a
			// row is the widget's answer, WHERE those runes then land is the painter's.
			w := m.th.measure.Width(lines[r])
			c0 := clampInt(cs.c0, 0, w)
			c1 := clampInt(cs.c1, c0, w)
			if c1 <= c0 {
				continue
			}
			lines[r] = shadeCells(m.th.measure, lines[r], c0, c1, style)
		}
	}
	return strings.Join(lines, "\n")
}

// inputCellSpans maps a rune range of value onto the visual rows and display cells the textarea
// draws it at, at the widget's text width. It is [offsetToLineCol] carried the rest of the way: that
// one names the LOGICAL row and column, this one folds in the soft-wrap the widget applied to that
// logical line (wrapRowStarts) to reach the visual geometry the rendered block is addressed by.
//
// The two halves answer to two different oracles, deliberately. The ROWS are the widget's: only it
// decides which runes it put on which line, so they are mirrored from its own wrap. The COLUMNS are
// the painter's — measure, the width authority (width.go) — because they address cells on a row the
// terminal has already drawn, which is what the caller then re-styles.
//
// A token never crosses a newline — both grammars break on one (refs.IsSpace includes '\n', and a
// quoted @ref stops at it, refs.ScanToken) — so a range spanning two logical lines is not a token this
// pass drew and yields nothing rather than a guess. Within its line the range may still straddle any
// number of soft-wraps, and it yields one span per row it touches.
func inputCellSpans(measure widthAuthority, value string, width, from, to int) []inputCellSpan {
	if to <= from || width < 1 {
		return nil
	}
	row, col0 := offsetToLineCol(value, from)
	endRow, col1 := offsetToLineCol(value, to)
	lines := strings.Split(value, "\n")
	if row != endRow || row >= len(lines) {
		return nil
	}
	base := 0
	for i := 0; i < row; i++ {
		base += len(wrapRowStarts([]rune(lines[i]), width))
	}
	runes := []rune(lines[row])
	return lineCellSpans(measure, runes, wrapRowStarts(runes, width), base, col0, col1)
}

// lineCellSpans is the in-line half of [inputCellSpans] and [rowCountSlot.cellSpans]: the rune
// columns [col0,col1) of one logical line, wrapped at starts and beginning on visual row base, as one
// span per row they touch, the columns measured in the painter's cells.
func lineCellSpans(measure widthAuthority, runes []rune, starts []int, base, col0, col1 int) []inputCellSpan {
	var out []inputCellSpan
	for k, s := range starts {
		e := len(runes)
		if k+1 < len(starts) {
			e = starts[k+1]
		}
		lo, hi := max(col0, s), min(col1, e)
		if lo >= hi {
			continue
		}
		c0 := measure.Width(string(runes[s:lo])) // lo < hi <= len(runes), so the row start is in range too
		out = append(out, inputCellSpan{row: base + k, c0: c0, c1: c0 + measure.Width(string(runes[lo:hi]))})
	}
	return out
}
