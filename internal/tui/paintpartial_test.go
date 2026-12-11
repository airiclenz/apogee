package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/scheme"
)

// ----------------------------------------------------------------------------
// The tail-first partial paint (render.go, transcript.tailView)
// ----------------------------------------------------------------------------

// tailWidth is the width every transcript-level case below paints at.
const tailWidth = 60

// longConversation is turns rounds of every seam a tail can open on — a padded prompt beside an
// answer, a delegation list whose members close their spans, a Tools umbrella, two padded prompts
// meeting — and, when streaming, a reply still streaming at the end.
func longConversation(turns int, streaming bool) *transcript {
	tr := &transcript{}
	for turn := range turns {
		tr.addUser(fmt.Sprintf("question %d: what changed?", turn), nil)
		tr.apply(domain.MessageEvent{Text: "let me look, at enough length to wrap once at the width painted here"})
		for _, name := range []string{"a", "b"} {
			spawn := fmt.Sprintf("%s%d", name, turn)
			delegationCall(tr, "", spawn, "scout-"+spawn, "scout "+spawn, 0)
			delegatedRead(tr, spawn, spawn+"-r1", spawn+"-1.go", 1)
		}
		readCall(tr, fmt.Sprintf("u%d-1", turn), "x.go", 1, 5, 0)
		readCall(tr, fmt.Sprintf("u%d-2", turn), "y.go", 1, 5, 0)
		tr.addUser(fmt.Sprintf("and the tests for %d?", turn), nil)
		tr.addUser("the docs as well", nil)
		tr.apply(domain.MessageEvent{Text: "done with that round"})
	}
	if streaming {
		tr.apply(domain.TokenEvent{Text: "the last reply is still "})
	}
	return tr
}

// suffixStart is the index of full's segment the tail opens on: the one whose kind and head the
// tail's first segment names.
func suffixStart(t *testing.T, tail, full renderedTranscript) int {
	t.Helper()
	if len(tail.index) == 0 {
		t.Fatal("the tail laid no segment")
	}
	first := tail.index[0]
	for k, seg := range full.index {
		if seg.kind == first.kind && seg.head == first.head {
			return k
		}
	}
	t.Fatalf("the tail opens on %+v, which the full paint never laid", first)
	return 0
}

// handedFrom is the rows full lays for user block u, as the prompt a partial paint hands over.
func handedFrom(full renderedTranscript, u userBlock) handedPrompt {
	end := u.start + u.count
	return handedPrompt{
		lines:   full.lines[u.start:end],
		targets: full.targets[u.start:end],
		pads:    full.pads[u.start:end],
	}
}

// sameHanded fails unless got hands over exactly want's rows.
func sameHanded(t *testing.T, what string, got, want handedPrompt) {
	t.Helper()
	if !slices.Equal(got.lines, want.lines) || !slices.Equal(got.targets, want.targets) ||
		!slices.Equal(got.pads, want.pads) {
		t.Errorf("%s: the handed prompt is\n%q\nwant the full paint's rows\n%q",
			what, strip(strings.Join(got.lines, "\n")), strip(strings.Join(want.lines, "\n")))
	}
}

// A tail paint lays the full paint's suffix from its first block's first row — the same lines, click
// map, widths, half rows and user blocks, the index rebased to row 0 and no separator above that
// block — and hands over, painted on its own, the last prompt above it.
func TestTailViewLaysTheFullPaintsSuffix(t *testing.T) {
	t.Parallel()

	for _, padded := range []bool{true, false} {
		t.Run(fmt.Sprintf("padded=%t", padded), func(t *testing.T) {
			t.Parallel()
			th := newTheme(scheme.Default())
			th.padPrompts = padded
			tr := warmed(longConversation(12, true))
			full := tr.renderView(th, tailWidth, false, breadcrumbHint)

			tail := tr.tailView(th, tailWidth, false, breadcrumbHint, 10)

			if !tail.partial {
				t.Fatal("a tail of a long conversation is not marked partial")
			}
			k := suffixStart(t, tail, full)
			if k == 0 || len(tail.index) >= len(full.index) {
				t.Fatalf("the tail laid %d of the full paint's %d segments from segment %d; want a strict suffix",
					len(tail.index), len(full.index), k)
			}
			sameSuffix(t, "the tail", tail, full, k)
			if last := tail.index[len(tail.index)-1]; last.kind != segmentPreview {
				t.Errorf("the tail ends in %+v; want the streaming preview", last)
			}
			off := full.index[k].rows.start
			above := -1
			for i, u := range full.userBlocks {
				if u.start < off {
					above = i
				}
			}
			if above < 0 {
				t.Fatal("setup: no prompt above the tail")
			}
			sameHanded(t, "the tail", tail.stickyPrompt, handedFrom(full, full.userBlocks[above]))
		})
	}
}

// Where a tail is no saving, or no suffix, tailView is the full paint and not partial: with no cache
// behind it, on a transcript shorter than the window plus the margin, and on a rooted or stage view.
func TestTailViewFallsBackToTheFullPaint(t *testing.T) {
	t.Parallel()

	// A run view long enough that its tail would be a saving.
	rooted := func() *transcript {
		tr, root := rootedFixture()
		for i := range 80 {
			tr.apply(domain.MessageEvent{
				EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
				Text:      fmt.Sprintf("scout note %02d", i),
			})
		}
		tr.setRoot(root)
		return warmed(tr)
	}
	staged := func() *transcript {
		m := modelWithRecipeStages(t, &fakeEngine{})
		tr := &m.transcript
		tr.setStage(stageLevel{call: recipeCall, place: 2})
		if !tr.paintRoot().stage.isStage() {
			t.Fatal("setup: the recipe's build stage is not a stage view")
		}
		return tr
	}
	const rows = 10
	for _, tc := range []struct {
		name  string
		build func() *transcript
		// long says the paint outruns the window plus the margin, so only the case's own rule can
		// be what keeps it whole
		long bool
	}{
		{"no cache", func() *transcript { return longConversation(12, true) }, true},
		{"a short transcript", func() *transcript { return warmed(suffixFixture()) }, false},
		{"a rooted run view", rooted, true},
		{"a stage view", staged, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := newTheme(scheme.Default())
			tr := tc.build()

			tail := tr.tailView(th, tailWidth, false, breadcrumbHint, rows)

			if tail.partial || len(tail.stickyPrompt.lines) != 0 {
				t.Fatalf("partial = %t with %d handed rows; want the full paint, not partial",
					tail.partial, len(tail.stickyPrompt.lines))
			}
			full := tr.renderView(th, tailWidth, false, breadcrumbHint)
			if tc.long && len(full.lines) <= rows+tailMarginRows {
				t.Fatalf("setup: the full paint is %d rows; want more than %d", len(full.lines), rows+tailMarginRows)
			}
			sameRender(t, tc.name, tail, full)
			if tail.header != full.header || !slices.Equal(tail.userBlocks, full.userBlocks) {
				t.Errorf("header %+v and user blocks %+v; want the full paint's %+v and %+v",
					tail.header, tail.userBlocks, full.header, full.userBlocks)
			}
		})
	}
}

// onePromptTurn is one prompt answered by replies replies — the shape whose sticky header lies above
// every block a tail lays.
func onePromptTurn(replies int) *transcript {
	tr := &transcript{}
	tr.addUser("alpha\nbravo\ncharlie\ndelta\necho\nfoxtrot", nil)
	for i := range replies {
		tr.apply(domain.MessageEvent{Text: fmt.Sprintf("reply %03d", i)})
	}
	return tr
}

// A long Turn under one prompt lays only the window plus the margin: dropping the tail's first block
// would leave it short of that, so no block between the prompt and the tail is laid for the sticky
// header — the prompt is handed over on its own instead.
func TestTailViewOfAOnePromptTurnLaysOnlyTheWindow(t *testing.T) {
	t.Parallel()
	th := newTheme(scheme.Default())
	tr := warmed(onePromptTurn(300))
	full := tr.renderView(th, tailWidth, false, breadcrumbHint)
	const rows = 20

	tail := tr.tailView(th, tailWidth, false, breadcrumbHint, rows)

	if !tail.partial {
		t.Fatal("the tail of a long Turn is not marked partial")
	}
	blockRows := 0
	for _, seg := range tail.index[1:] {
		blockRows += seg.rows.count
	}
	if need := rows + tailMarginRows; blockRows >= need || blockRows+tail.index[0].rows.count < need {
		t.Errorf("the tail's blocks hold %d rows, %d without its first; want the first block to be the one that reaches %d",
			blockRows+tail.index[0].rows.count, blockRows, need)
	}
	if len(tail.userBlocks) != 0 {
		t.Errorf("the tail laid user blocks %+v; want the prompt handed over, not laid", tail.userBlocks)
	}
	sameHanded(t, "the long Turn", tail.stickyPrompt, handedFrom(full, full.userBlocks[0]))
}

// A tail paint leaves the cache's row and segment counts at the last full paint's, so the paint that
// completes it is allocated once at full size.
func TestTailViewLeavesTheCacheSizedAtTheFullPaint(t *testing.T) {
	t.Parallel()
	th := newTheme(scheme.Default())
	tr := warmed(longConversation(12, true))
	tr.renderView(th, tailWidth, false, breadcrumbHint)
	rowCap, indexCap := tr.paints.rowCap(), tr.paints.indexCap()

	tail := tr.tailView(th, tailWidth, false, breadcrumbHint, 10)

	if !tail.partial {
		t.Fatal("setup: the tail is not partial")
	}
	if tr.paints.rowCap() != rowCap || tr.paints.indexCap() != indexCap {
		t.Errorf("after the tail paint rowCap = %d and indexCap = %d; want the full paint's %d and %d",
			tr.paints.rowCap(), tr.paints.indexCap(), rowCap, indexCap)
	}
}

// A row the widget-width break splits leaves the paint partial, and the handed prompt is broken by
// the same rule as the paint's own rows.
func TestPartialPaintKeepsItsMarkThroughTheWidgetBreak(t *testing.T) {
	t.Parallel()
	th := newTheme(scheme.Default())
	tr := warmed(longConversation(12, true))
	tail := tr.tailView(th, tailWidth, false, breadcrumbHint, 10)
	const limit = tailWidth / 2

	got := tail.reserveWidgetCells(limit)

	if len(got.lines) <= len(tail.lines) {
		t.Fatalf("setup: the reserve at %d broke no row of the tail", limit)
	}
	if !got.partial {
		t.Error("the reserve dropped the partial mark")
	}
	want := tail.stickyPrompt.reserved(limit)
	sameHanded(t, "after the reserve", got.stickyPrompt, want)
	if len(want.lines) <= len(tail.stickyPrompt.lines) {
		t.Errorf("the handed prompt kept %d rows at limit %d; want them broken", len(want.lines), limit)
	}
	for i, ln := range got.stickyPrompt.lines {
		if w := widgetWidth(ln); w > limit {
			t.Errorf("handed row %d is %d cells wide; want at most %d", i, w, limit)
		}
	}
}

// A preview the full walk lays between the block above the tail and the tail's first block is laid
// once, in its place: the tail takes that block in too. One laid above the block before it is no
// part of the tail at all.
func TestTailViewLaysAPreviewAboveItsFirstBlockOnce(t *testing.T) {
	t.Parallel()
	th := newTheme(scheme.Default())
	tr := longConversation(12, false)
	// A delegated run streaming mid-list: its span is elided under its collapsed row, so the walk
	// lays the preview at the first head past the run's end. The head is held open so the buffer
	// is painted at all (transcript.previewAt).
	delegationCall(tr, "", "mid", "scout-mid", "scout mid", 0)
	delegatedRead(tr, "mid", "mid-r1", "mid-1.go", 1)
	for i := range len(tr.entries) {
		if tr.entries[i].opensRun() && tr.entries[i].callID == "mid" {
			tr.entries[i].expanded = true
		}
	}
	for i := range 120 {
		tr.apply(domain.MessageEvent{Text: fmt.Sprintf("after %03d", i)})
	}
	tr.apply(domain.TokenEvent{EventBase: domain.EventBase{Depth: 1, CallID: "mid"}, Text: "still looking"})
	tr = warmed(tr)
	full := tr.renderView(th, tailWidth, false, breadcrumbHint)
	previews := 0
	for _, seg := range full.index {
		if seg.kind == segmentPreview {
			previews++
		}
	}
	if previews != 1 || full.index[len(full.index)-1].kind == segmentPreview {
		t.Fatalf("setup: the full paint lays %d previews, last segment %+v; want one, mid-list", previews,
			full.index[len(full.index)-1])
	}

	laidAbove := 0 // the partial tails checked
	for rows := 1; rows <= len(full.lines); rows++ {
		tail := tr.tailView(th, tailWidth, false, breadcrumbHint, rows)
		if !tail.partial {
			break
		}
		what := fmt.Sprintf("the tail for %d rows", rows)
		k := suffixStart(t, tail, full)
		sameSuffix(t, what, tail, full, k)
		if full.index[k-1].kind == segmentPreview {
			t.Fatalf("%s opens on the block under the preview and leaves the preview out; want the block above the preview laid with it", what)
		}
		laidAbove++
	}
	if laidAbove == 0 {
		t.Fatal("setup: no window gave a partial paint")
	}
}

// partialModel is m with its paint replaced by the tail paint of its own transcript at its own
// window — what a repaint following the tail stashes once the tail paint is in use.
func partialModel(t *testing.T, m Model) Model {
	t.Helper()
	tail := m.transcript.tailView(m.th, m.transcriptWidth(), m.liveStarBlink(), m.backHint(), m.viewport.Height())
	if !tail.partial {
		t.Fatal("setup: the tail paint is not partial")
	}
	m.stashPaint(tail.reserveWidgetCells(m.viewport.Width()))
	return m
}

// onePromptModel is an 80x24 Model holding a collapsed six-line prompt answered by a long run of
// replies, painted in full and following the tail, so the prompt is the sticky header.
func onePromptModel(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t)
	m.transcript.reset()
	m.transcript.addUser("alpha\nbravo\ncharlie\ndelta\necho\nfoxtrot", nil)
	for i := range 200 {
		m.transcript.commitAssistant(fmt.Sprintf("reply line %03d", i), runRef{})
	}
	m.refreshViewport()
	return m
}

// stickyRow is what one sticky-header row of a frame shows and answers: its text, the pointer shape
// a hover there takes, and the click target under it.
type stickyRow struct {
	text   string
	shape  pointerShape
	target lineTarget
}

// stickyRows is every sticky-header row of m's frame.
func stickyRows(t *testing.T, m Model) []stickyRow {
	t.Helper()
	_, count := m.stickyHeaderSpan()
	pre := m.withFrameSpans()
	rows := make([]stickyRow, count)
	for r := range count {
		target, _ := m.blockTargetAt(m.contentLineAt(r))
		rows[r] = stickyRow{text: viewLineAt(m, r), shape: m.pointerShapeAt(pre, 2, r), target: target}
	}
	return rows
}

// The prompt a partial paint hands over is the sticky header a full paint shows: the same rows on
// screen, the same pointer shape on a hover over each and the same click target under it.
func TestPartialPaintStickyHeaderMatchesTheFullPaint(t *testing.T) {
	t.Parallel()
	m := onePromptModel(t)
	want := stickyRows(t, m)
	if len(want) == 0 || !strings.Contains(strings.Join(func() []string {
		texts := make([]string, len(want))
		for i, r := range want {
			texts[i] = r.text
		}
		return texts
	}(), "\n"), "alpha") {
		t.Fatalf("setup: the full paint's sticky header is %+v; want the prompt", want)
	}
	if !slices.ContainsFunc(want, func(r stickyRow) bool { return r.target.kind != targetNone }) {
		t.Fatal("setup: no sticky row is a click surface, so a hover cannot tell the two paints apart")
	}

	m = partialModel(t, m)

	if !m.paintPartial || len(m.userBlocks) != 0 {
		t.Fatalf("setup: partial = %t with user blocks %+v; want the prompt handed over", m.paintPartial, m.userBlocks)
	}
	if got := stickyRows(t, m); !slices.Equal(got, want) {
		t.Errorf("the partial paint's sticky header is\n%+v\nwant the full paint's\n%+v", got, want)
	}
}

// A stream-only splice onto a partial paint keeps it partial and keeps the prompt it handed over.
func TestPartialPaintSpliceKeepsTheHandedPrompt(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.transcript.reset()
	m.transcript.addUser("what changed?", nil)
	for i := range 200 {
		m.transcript.commitAssistant(fmt.Sprintf("reply line %03d", i), runRef{})
	}
	m.transcript.apply(domain.TokenEvent{Text: "the last reply is "})
	m = partialModel(t, m)
	handed := m.stickyPrompt
	m.transcript.apply(domain.TokenEvent{Text: "still streaming"})

	got, ok := m.splicedPaint()

	if !ok {
		t.Fatal("a pure append onto the partial paint did not splice")
	}
	if !got.partial {
		t.Error("the splice dropped the partial mark")
	}
	sameHanded(t, "after the splice", got.stickyPrompt, handed)
	if len(handed.lines) == 0 {
		t.Error("setup: the partial paint handed no prompt over")
	}
}
