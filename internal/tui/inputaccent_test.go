package tui

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// ----------------------------------------------------------------------------
// Inline token accents (inputaccent.go)
// ----------------------------------------------------------------------------

// accentOpener is the escape sequence style opens a span with — what marks a rendered row as
// carrying that accent. It fails the test outright when the style renders no sequence at all,
// because every assertion below would otherwise pass vacuously against uncoloured output.
func accentOpener(t *testing.T, style lipgloss.Style) string {
	t.Helper()
	rendered := style.Render("x")
	i := strings.Index(rendered, "x")
	if i <= 0 {
		t.Fatalf("style renders no escape sequence around its text (%q) — the accent assertions would be vacuous", rendered)
	}
	return rendered[:i]
}

// rowsWithAccent lists the indexes of the block's rows carrying opener, paired with their plain
// text, so a test can assert WHICH row lit up and not merely that one did.
func rowsWithAccent(block, opener string) map[int]string {
	out := map[int]string{}
	for i, row := range strings.Split(block, "\n") {
		if strings.Contains(row, opener) {
			out[i] = ansi.Strip(row)
		}
	}
	return out
}

// accentTestModel is an idle model at the given window width with a two-skill catalog and a
// workspace root, its prompt already holding value and the box laid out around it.
func accentTestModel(t *testing.T, width int, workspace, value string) Model {
	t.Helper()
	opts := skillOpts()
	opts.Workspace = workspace
	m := newModel(context.Background(), &fakeEngine{}, opts, nil)
	m = step(t, m, tea.WindowSizeMsg{Width: width, Height: 24})
	m.input.SetValue(value)
	m.input.MoveToEnd()
	m.layout()
	return m
}

// The byte range → visual geometry mapping: within one row, across a soft-wrap, and offset by the
// rows the logical lines above it occupy. A range crossing a newline is not a token this pass ever
// drew, and yields nothing rather than a guess.
//
// The two coordinates answer to two oracles, and the VS16 cases are where that shows: the ROW comes
// from the widget's wrap, which counts "⚠️" as two cells whatever the terminal does, while the
// COLUMNS come from the width authority, which counts it as the painter will — one cell on a
// terminal that never answered mode 2027, two on one that did.
func TestInputCellSpans(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		measure    widthAuthority // the zero value is the painter's default, ansi.WcWidth
		value      string
		width      int
		from, to   int // rune offsets
		wantSpans  []inputCellSpan
		wantNothin bool
	}{
		{
			name:      "a token inside one row",
			value:     "run /clean-code now",
			width:     40,
			from:      4,
			to:        15,
			wantSpans: []inputCellSpan{{row: 0, c0: 4, c1: 15}},
		},
		{
			name:      "a token straddling a soft-wrap",
			value:     "@internal/tui/model.go",
			width:     16,
			from:      0,
			to:        22,
			wantSpans: []inputCellSpan{{row: 0, c0: 0, c1: 16}, {row: 1, c0: 0, c1: 6}},
		},
		{
			name:      "a token on the second logical line counts the first line's rows",
			value:     "hello world\n/review",
			width:     5,
			from:      12,
			to:        19,
			wantSpans: []inputCellSpan{{row: 4, c0: 0, c1: 5}, {row: 5, c0: 0, c1: 2}},
		},
		{
			name:      "wide runes measure in cells, not runes",
			value:     "日本 /review",
			width:     40,
			from:      3,
			to:        10,
			wantSpans: []inputCellSpan{{row: 0, c0: 5, c1: 12}},
		},
		{
			name:      "a VS16 glyph ahead of the token takes the painter's one cell",
			value:     "a⚠️ /review", // runes: a, U+26A0, U+FE0F, ' ', then the 7-rune token
			width:     40,
			from:      4,
			to:        11,
			wantSpans: []inputCellSpan{{row: 0, c0: 3, c1: 10}},
		},
		{
			name:      "the same glyph takes two cells once the painter answers mode 2027",
			measure:   widthAuthority{method: ansi.GraphemeWidth},
			value:     "a⚠️ /review",
			width:     40,
			from:      4,
			to:        11,
			wantSpans: []inputCellSpan{{row: 0, c0: 4, c1: 11}},
		},
		{name: "a range across a newline is no token", value: "a\nb", width: 40, from: 0, to: 3, wantNothin: true},
		{name: "an empty range", value: "/review", width: 40, from: 3, to: 3, wantNothin: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			got := inputCellSpans(c.measure, c.value, c.width, c.from, c.to)
			if c.wantNothin {
				if got != nil {
					t.Fatalf("inputCellSpans = %v, want nothing", got)
				}
				return
			}
			if !reflect.DeepEqual(got, c.wantSpans) {
				t.Fatalf("inputCellSpans(%q, %d, %d, %d) = %v, want %v", c.value, c.width, c.from, c.to, got, c.wantSpans)
			}
		})
	}
}

// The accent is resolve-gated, which is what makes it double as live validation: the catalog id
// lights up and the typo beside it stays plain prose.
func TestResolvingSkillTokenIsAccented(t *testing.T) {
	t.Parallel()

	m := accentTestModel(t, 80, "", "/clean-code please check this /code-adit")
	view := m.inputView()
	opener := accentOpener(t, m.th.skillToken)

	if !strings.Contains(view, m.th.skillToken.Render("/clean-code")) {
		t.Errorf("the catalog token is not accented:\n%q", view)
	}
	if strings.Contains(view, m.th.skillToken.Render("/code-adit")) {
		t.Errorf("the mistyped token was accented — the styling is supposed to be the validation")
	}
	if !strings.Contains(ansi.Strip(view), "/code-adit") {
		t.Errorf("the mistyped token vanished from the box; it must render as plain prose")
	}
	if rows := rowsWithAccent(view, opener); len(rows) != 1 {
		t.Errorf("accent painted on %d rows, want exactly the one holding the token: %v", len(rows), rows)
	}
}

// The @ half resolves against the workspace listing the cache holds: a real file lights, a path
// that is not there stays plain.
func TestResolvingFileTokenIsAccented(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "internal", "loop.go"), "package internal")

	m := accentTestModel(t, 80, dir, "look at @internal/loop.go and @internal/gone.go")
	m = warmFiles(t, m) // the "@" overlay's own warm-up

	view := m.inputView()
	if !strings.Contains(view, m.th.fileToken.Render("@internal/loop.go")) {
		t.Errorf("an existing @path is not accented:\n%q", view)
	}
	if strings.Contains(view, m.th.fileToken.Render("@internal/gone.go")) {
		t.Errorf("a path that is not in the workspace was accented")
	}
}

// Nothing in the render path may touch the disk: View runs every frame. A cold cache therefore
// stays cold across a render — the token renders plain and lights up only once the "@" overlay's
// next lookup has warmed the listing.
func TestAccentRenderNeverWalksTheWorkspace(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "main.go"), "package main")

	m := accentTestModel(t, 80, dir, "look at @main.go")
	view := m.inputView()

	if m.files.files != nil {
		t.Fatalf("rendering walked the workspace: the cache now holds %v", m.files.files)
	}
	if strings.Contains(view, m.th.fileToken.Render("@main.go")) {
		t.Errorf("an unwarmed cache accented a token it cannot have resolved")
	}
	// …and once something else has warmed it, the very same draft lights up.
	m = warmFiles(t, m)
	if !strings.Contains(m.inputView(), m.th.fileToken.Render("@main.go")) {
		t.Errorf("the accent did not self-heal after the listing was warmed")
	}
}

// A token wider than the box is drawn on two rows, so it is accented on two rows.
func TestAccentedTokenWrapsAcrossRows(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "internal", "tui", "model.go"), "package tui")

	m := accentTestModel(t, 20, dir, "@internal/tui/model.go") // inner width 16, token 22 cells
	m = warmFiles(t, m)

	view := m.inputView()
	if rows := rowsWithAccent(view, accentOpener(t, m.th.fileToken)); len(rows) != 2 {
		t.Fatalf("a wrapped token lit %d rows, want 2: %v", len(rows), rows)
	}
	for _, part := range []string{"@internal/tui/mo", "del.go"} {
		if !strings.Contains(view, m.th.fileToken.Render(part)) {
			t.Errorf("the %q half of the wrapped token is not accented:\n%q", part, view)
		}
	}
}

// The two overlays compose in one order only: the accent paints first and the drag-selection
// paints over it, so a selected token reads as SELECTED rather than keeping its own colour.
func TestSelectionWinsOverTheAccent(t *testing.T) {
	t.Parallel()

	m := accentTestModel(t, 80, "", "/clean-code please check this")
	m.sel = fieldSel{
		active:    true,
		anchorOff: 0, headOff: 11,
		anchorVis: cell{0, 0}, headVis: cell{0, 11},
	}
	view := m.inputView()

	if !strings.Contains(view, m.th.selection.Render("/clean-code")) {
		t.Errorf("the selected token does not carry the selection highlight:\n%q", view)
	}
	if strings.Contains(view, m.th.skillToken.Render("/clean-code")) {
		t.Errorf("the accent survived under a selection covering the whole token")
	}
}

// A draft taller than the box scrolls inside it, and the accent follows the SCROLL: it lands on
// the visible row the token is actually drawn on, not on the row its absolute position names.
func TestAccentFollowsTheScrolledTextarea(t *testing.T) {
	t.Parallel()

	lines := make([]string, 15)
	for i := range lines {
		lines[i] = "line"
	}
	lines[0] = "/clean-code first"
	lines[14] = "and then /review"
	// Pasted rather than assigned: the scroll offset is the widget's own answer, and it only
	// re-clamps along the paths the Update loop drives.
	m := step(t, accentTestModel(t, 80, "", ""), tea.PasteMsg{Content: strings.Join(lines, "\n")})

	if off := m.input.ScrollYOffset(); off == 0 {
		t.Fatalf("the textarea did not scroll; the test needs content taller than %d rows", maxInputRows)
	}
	view := m.inputView()
	rows := rowsWithAccent(view, accentOpener(t, m.th.skillToken))
	if len(rows) != 1 {
		t.Fatalf("accent painted on %d rows, want only the visible token's: %v", len(rows), rows)
	}
	for _, text := range rows {
		if !strings.Contains(text, "/review") {
			t.Errorf("the accent landed on the wrong row: %q", text)
		}
	}
}

// A skill whose id is not in the catalog cannot light up, and a catalog that is not wired at all
// lights nothing — the predicate is the same one submit resolves by.
func TestAccentSpansFollowTheCatalog(t *testing.T) {
	t.Parallel()

	m := accentTestModel(t, 80, "", "/clean-code and /review")
	if got := len(m.resolvingTokens()); got != 2 {
		t.Fatalf("resolvingTokens = %d spans, want 2", got)
	}

	bare := newModel(context.Background(), &fakeEngine{}, testOpts, nil) // testOpts wires no catalog
	bare = step(t, bare, tea.WindowSizeMsg{Width: 80, Height: 24})
	bare.input.SetValue("/clean-code and /review")
	bare.layout()
	if got := bare.resolvingTokens(); got != nil {
		t.Errorf("an empty catalog resolved %v", got)
	}
}

// ----------------------------------------------------------------------------
// Row counting cost (editorgeometry.go inputContentRows, prompteditor.go rowCountMemo)
// ----------------------------------------------------------------------------

// A promptEditor built literally — no newPromptEditor, so no row-count memo — still counts its
// draft's rows, every time, and the Model reading it through hiddenDraftRows agrees.
func TestInputContentRowsWithoutAMemo(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.promptEditor.rowCount = nil
	value := strings.Repeat("word ", 60)
	m.input.SetValue(value)
	w := m.inputInnerWidth()
	for range 2 {
		if got, want := m.promptEditor.contentRows(w), inputContentRows(value, w); got != want {
			t.Fatalf("contentRows = %d, want %d", got, want)
		}
	}
	if got, want := m.hiddenDraftRows(), max(0, inputContentRows(value, w)-m.input.Height()); got != want {
		t.Fatalf("hiddenDraftRows = %d, want %d", got, want)
	}
	e := promptEditor{lineEditor: newLineEditor(defaultCursorShape, lipgloss.Color("#000000"), "")}
	e.input.SetValue(value)
	if got, want := e.rows(w), clampInt(inputContentRows(value, w), minInputRows, maxInputRows); got != want {
		t.Fatalf("a literal promptEditor's rows = %d, want %d", got, want)
	}
}

// One keypress and the frame it paints measure the draft's rows once: the box's height, the
// transcript clamp and the hidden-row count on the border all read the one memoised count. And that
// measure re-wraps only the line the key changed: at most one line per width measured, however many
// lines the draft holds.
func TestInputContentRowsMeasuredOncePerKeypressAndView(t *testing.T) {
	t.Parallel()
	// A draft that fits is measured at one width; one past the cap is measured at two — the full
	// width that asks whether the overflow bar shows, and the width the bar leaves. A resize while
	// the draft overflows replaces both widths, after which repaints count nothing again. Both
	// drafts hold many logical lines, so a recount that re-wrapped the whole draft would show.
	cases := []struct {
		name     string
		draft    string
		overflow bool
		want     int
		resizeTo int // window width to resize to after the first frame; 0 keeps it
	}{
		{"draft that fits", "a short draft\nof a few\nlines", false, 1, 0},
		{"draft past the cap", strings.Repeat("a long draft that wraps\n", 40), true, 2, 0},
		{"draft past the cap, window resized", strings.Repeat("a long draft that wraps\n", 40), true, 2, 60},
	}
	const changedLines = 1 // the key lands on the draft's last line

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(t)
			m.input.SetValue(c.draft)
			m.input.CursorEnd()
			_ = m.View()                    // measure the draft before the key, so the key's recount has a base to keep
			memo := m.promptEditor.rowCount // this subtest's own memo, so its counters are its own
			memo.misses, memo.wraps = 0, 0

			m = step(t, m, keyRune('x'))
			_ = m.View()

			if m.inputScrollbarShown() != c.overflow {
				t.Fatalf("bar shown = %v, want %v — test premise broken", m.inputScrollbarShown(), c.overflow)
			}
			if memo.misses != c.want {
				t.Fatalf("one keypress + View counted the draft's rows %d times; want %d (one per measured width)",
					memo.misses, c.want)
			}
			if limit := c.want * changedLines; memo.wraps > limit {
				t.Fatalf("one keypress + View wrapped %d logical lines; want at most %d (%d widths × %d changed line)",
					memo.wraps, limit, c.want, changedLines)
			}
			_ = m.View()
			if memo.misses != c.want {
				t.Fatalf("a repaint of an unchanged draft recounted its rows (%d counts)", memo.misses)
			}
			if c.resizeTo == 0 {
				return
			}

			m = step(t, m, tea.WindowSizeMsg{Width: c.resizeTo, Height: 24})
			_ = m.View()
			if !m.inputScrollbarShown() {
				t.Fatalf("bar hidden after the resize to %d columns — test premise broken", c.resizeTo)
			}
			memo.misses = 0
			for range 3 {
				_ = m.View()
			}
			if memo.misses != 0 {
				t.Fatalf("after a resize, three repaints of an unchanged draft recounted its rows %d times; want 0",
					memo.misses)
			}
		})
	}
}

func BenchmarkInputContentRows(b *testing.B) {
	value := string(longProseLine())
	b.ReportAllocs()
	for b.Loop() {
		inputContentRows(value, 120)
	}
}
