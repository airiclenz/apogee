package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/scheme"
)

// ----------------------------------------------------------------------------
// The block-paint cache (paintcache.go)
// ----------------------------------------------------------------------------

// warm returns a transcript rendered through a live cache, and cold the same one rendered with no
// cache at all. Every test below is the same shape — do something to the transcript, then check
// that what the warm cache hands back is byte-identical to what a cold render produces — so the
// oracle is stated once. cold RENDERS rather than only building: a cache-less transcript is what
// every other test in this package already exercises, so it is the known-good paint.
func warmed(tr *transcript) *transcript {
	tr.paints = newPaintCache()
	return tr
}

// sameRender fails when two renders differ in a single line, a single target mark or their
// block-to-row index, or when got's index does not partition its lines (indexPartitionsLines). The
// two slices are compared element by element rather than with reflect.DeepEqual so a failure names
// the line that moved.
func sameRender(t *testing.T, what string, got, want renderedTranscript) {
	t.Helper()
	if len(got.lines) != len(want.lines) {
		t.Fatalf("%s: %d lines through the cache, %d cold", what, len(got.lines), len(want.lines))
	}
	for i := range want.lines {
		if got.lines[i] != want.lines[i] {
			t.Errorf("%s: line %d = %q through the cache; want %q", what, i, strip(got.lines[i]), strip(want.lines[i]))
		}
	}
	if len(got.targets) != len(want.targets) {
		t.Fatalf("%s: %d targets through the cache, %d cold", what, len(got.targets), len(want.targets))
	}
	for i := range want.targets {
		if got.targets[i] != want.targets[i] {
			t.Errorf("%s: target %d = %+v through the cache; want %+v", what, i, got.targets[i], want.targets[i])
		}
	}
	indexPartitionsLines(t, what, got)
	if !slices.Equal(got.index, want.index) {
		t.Errorf("%s: the block-to-row index differs through the cache:\n got %+v\nwant %+v", what, got.index, want.index)
	}
}

// indexPartitionsLines fails unless r's block-to-row index accounts for every line of r exactly
// once (adr-0040-amend-1210): from the rooted header's end, each segment's separator starts where
// the segment before it ended, its own rows follow the separator, and the last segment ends the
// lines — so the index rows sum to len(lines) with no gap and no overlap.
func indexPartitionsLines(t *testing.T, what string, r renderedTranscript) {
	t.Helper()
	at := r.header.start + r.header.count
	for i, seg := range r.index {
		if seg.sep.start != at || seg.rows.start != seg.sep.start+seg.sep.count || seg.sep.count < 0 || seg.rows.count < 0 {
			t.Fatalf("%s: index segment %d = %+v does not follow row %d", what, i, seg, at)
		}
		at = seg.rows.start + seg.rows.count
	}
	if at != len(r.lines) {
		t.Fatalf("%s: the index accounts for %d rows; the paint has %d", what, at, len(r.lines))
	}
}

// previewRowsOf is how many rows at the end of m's paint are the live buffer's preview, read off
// the paint's index as the splice reads it (Model.splicedPaint), and 0 when the index does not
// end in the preview.
func previewRowsOf(m Model) int {
	if n := len(m.paintIndex); n > 0 && m.paintIndex[n-1].kind == segmentPreview {
		return m.paintIndex[n-1].rows.count
	}
	return 0
}

// coldRender paints the same entries with no cache behind them — the oracle every warm render is
// checked against. It borrows the entries slice rather than copying it: the renderer only reads.
func coldRender(tr *transcript, th theme, width int, blink bool) renderedTranscript {
	cold := &transcript{
		entries:    tr.entries,
		pending:    tr.pending,
		streaming:  tr.streaming,
		pendingRun: tr.pendingRun,
		ws:         tr.ws,
		root:       tr.root, // the oracle paints the same VIEW, not just the same entries
		// the umbrella's fold inputs: the same preference and threshold; a small umbrella's own
		// fold rides its head entry, which the borrowed entries already carry
		toolsOpen:     tr.toolsOpen,
		toolsFoldOver: tr.toolsFoldOver,
	}
	return cold.renderView(th, width, blink, breadcrumbHint)
}

// A second render of an untouched transcript is served entirely from the cache and is identical to
// the first — the base case the whole memo rests on. The start-up box is deliberately in the
// fixture: it is the one kind that may never be cached (refreshStartup rewrites it in place), so
// its presence pins that "all hits" means "every block the cache is allowed to hold".
func TestPaintCacheServesAnUnchangedTranscript(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	tr := warmed(feed(
		domain.MessageEvent{Text: "the first answer, long enough to wrap somewhere in here"},
		domain.ToolCallEvent{Call: domain.ToolCall{ID: "1", Tool: "read_file", Arguments: json.RawMessage(`{"path":"a.go"}`)}},
		domain.ToolResultEvent{Result: domain.ToolResult{CallID: "1", Content: "ok"}},
		domain.MessageEvent{Text: "the second answer"},
	))
	tr.addStartup(startupView{Host: "localhost", Model: "test", Version: "0.0.0"})

	first := tr.renderView(th, 80, false, breadcrumbHint)
	sameRender(t, "first render", first, coldRender(tr, th, 80, false))

	before := tr.paints.misses
	second := tr.renderView(th, 80, false, breadcrumbHint)
	sameRender(t, "second render", second, first)

	// One miss and one only: the start-up box, which is never cacheable.
	if got := tr.paints.misses - before; got != 1 {
		t.Errorf("second render took %d misses; want 1 (the uncacheable start-up box)", got)
	}
	if tr.paints.hits == 0 {
		t.Error("second render served no block from the cache")
	}
}

// A repaint sizes its row slices at the rows the paint before it laid ([paintCache.rowCap]): an
// unchanged scrollback fills each exactly, so none was regrown on the way, and the rows are the
// ones a cold render paints.
func TestPaintCacheSizesTheRowSlicesAtTheLastPaint(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	tr := warmed(allHitFlatFixture())
	if got := tr.paints.rowCap(); got != 0 {
		t.Fatalf("rowCap before any paint = %d, want 0", got)
	}
	first := tr.renderView(th, 80, false, breadcrumbHint)
	if got, want := tr.paints.rowCap(), len(first.lines); got != want {
		t.Fatalf("rowCap after the first paint = %d, want the %d rows it laid", got, want)
	}

	second := tr.renderView(th, 80, false, breadcrumbHint)
	sameRender(t, "the sized repaint", second, coldRender(tr, th, 80, false))
	rows := len(second.lines)
	for _, slice := range []struct {
		name     string
		len, cap int
	}{
		{"lines", len(second.lines), cap(second.lines)},
		{"targets", len(second.targets), cap(second.targets)},
		{"cells", len(second.cells), cap(second.cells)},
		{"pads", len(second.pads), cap(second.pads)},
		{"padSeps", len(second.padSeps), cap(second.padSeps)},
	} {
		if slice.len != rows || slice.cap != rows {
			t.Errorf("%s: len %d cap %d, want both %d — the slice was not allocated at the last paint's "+
				"size", slice.name, slice.len, slice.cap, rows)
		}
	}
}

// The key's inputs each force a fresh paint that matches a cold render: a toggled block, a new
// width, and a blink flip over a LIVE block. This is the hit/miss case in both directions — the
// changed block misses, and what it paints is still right.
func TestPaintCacheRepaintsWhenTheKeyMoves(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	tr := warmed(feed(
		domain.MessageEvent{Text: "an answer"},
		domain.ToolCallEvent{Call: domain.ToolCall{ID: "1", Tool: "read_file", Arguments: json.RawMessage(`{"path":"a.go"}`)}},
		domain.ToolResultEvent{Result: domain.ToolResult{CallID: "1", Content: "line one\nline two\nline three\nline four\nline five"}},
	))
	tr.renderView(th, 80, false, breadcrumbHint) // warm

	// The tool block, expanded: a different `expanded` flag, so a different key.
	if !tr.toggleExpanded(1) {
		t.Fatal("entries[1] is not a toggleable block — fixture is wrong")
	}
	sameRender(t, "after a toggle", tr.renderView(th, 80, false, breadcrumbHint), coldRender(tr, th, 80, false))

	// A narrower window re-wraps everything.
	sameRender(t, "after a width change", tr.renderView(th, 40, false, breadcrumbHint), coldRender(tr, th, 40, false))

	// A live call, and the star's two phases. The blink phase reaches only a live block's header,
	// so the two phases must differ here and be right at both.
	tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: "2", Tool: "shell", Arguments: json.RawMessage(`{"command":"ls"}`)}})
	settled := tr.renderView(th, 80, false, breadcrumbHint)
	sameRender(t, "live block, settled phase", settled, coldRender(tr, th, 80, false))
	blinked := tr.renderView(th, 80, true, breadcrumbHint)
	sameRender(t, "live block, blink phase", blinked, coldRender(tr, th, 80, true))
	if equalLines(settled.lines, blinked.lines) {
		t.Error("the blink phase painted a live block identically — the fixture holds no open call")
	}

	// A delegate's context reading, which the collapsed run states on its summary line. It is the key
	// field with no proxy: the reading appends no entry, extends no span and flips no flag, so a key
	// that did not name it would answer with the previous figure — or, on the first reading, with a
	// line that has no fill cell at all.
	subAgentCall(tr, "s1", "survey the tests", 0)
	readCall(tr, "r1", "suite_test.go", 1, 90, 1)
	before := tr.renderView(th, 80, false, breadcrumbHint) // warm the run's block, with no reading on it yet
	subAgentUsage(tr, 1, 12000, 32768)
	first := tr.renderView(th, 80, false, breadcrumbHint)
	sameRender(t, "after the delegate's first reading", first, coldRender(tr, th, 80, false))
	if equalLines(before.lines, first.lines) {
		t.Error("the first context reading changed no line — the fixture's run paints no fill cell")
	}
	subAgentUsage(tr, 1, 18000, 32768)
	second := tr.renderView(th, 80, false, breadcrumbHint)
	sameRender(t, "after the reading moved", second, coldRender(tr, th, 80, false))
	if equalLines(first.lines, second.lines) {
		t.Error("a moved reading served the previous figure — paintKey does not name it")
	}
}

// A grouped run is ONE cached paint over MANY entries, and each of those entries owns a state the
// paint depends on — so the key has to cover every member's expanded bit, not just the head's. It
// does, through spanFlags over the whole span (blockKey), and this is the test that says so: opening
// the LAST member of a run is the case a head-only key would serve stale, since nothing else about
// the block moved.
func TestPaintCacheCoversEveryGroupMemberState(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	tr := warmed(&transcript{})
	for i, c := range [][2]string{
		{"go build ./...", "ok\nbuilt"},
		{"go vet ./...", "clean\nno findings"},
		{"go test ./...", "ok\nPASS"},
	} {
		id := fmt.Sprintf("c%d", i+1)
		tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: id, Tool: "terminal",
			Arguments: []byte(`{"command":"` + c[0] + `"}`)}})
		tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: id, Content: c[1]}})
	}
	// The run folds under the umbrella, so its members are painted only under an OPEN type row
	// (toolblock.go): opening it is what puts the member states in the paint at all.
	if !tr.setTypeExpanded(0, true) {
		t.Fatal("setTypeExpanded(0, true) = false; want the Terminal run's type row open")
	}
	collapsed := tr.renderView(th, 80, false, breadcrumbHint) // warm

	for member := range 3 {
		if !tr.setExpanded(member, true) {
			t.Fatalf("entries[%d] is not a toggleable block — fixture is wrong", member)
		}
		opened := tr.renderView(th, 80, false, breadcrumbHint)
		sameRender(t, fmt.Sprintf("member %d open", member), opened, coldRender(tr, th, 80, false))
		if equalLines(opened.lines, collapsed.lines) {
			t.Errorf("opening member %d served the collapsed paint; the key does not cover its state", member)
		}
		if !tr.setExpanded(member, false) {
			t.Fatalf("entries[%d] would not close again", member)
		}
	}
	sameRender(t, "closed again", tr.renderView(th, 80, false, breadcrumbHint), collapsed)
}

// A session switch re-uses head indices for a different conversation's entries, and reset is what
// keeps the cache from answering about the old one. Without the clear in transcript.reset this
// test paints the FIRST session's message at index 1.
func TestPaintCacheDoesNotSurviveAReset(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	tr := warmed(&transcript{})
	tr.addStartup(startupView{Host: "localhost", Model: "test"})
	tr.addUser("the first session's prompt", nil)
	tr.renderView(th, 80, false, breadcrumbHint) // warm

	tr.reset()
	tr.addStartup(startupView{Host: "localhost", Model: "test"})
	tr.addUser("a different session entirely", nil)
	sameRender(t, "after a session switch", tr.renderView(th, 80, false, breadcrumbHint), coldRender(tr, th, 80, false))
}

// The equivalence matrix — the guard the whole cache rests on. A memo is only as good as its key,
// and a key that misses an input is not a slow render but a WRONG one: last frame's block still on
// screen under this frame's state. So one transcript is walked through every mutation a live session
// performs — a token appended to the tail, a call joining a folded run, a result landing on an entry
// behind the tail, a block toggled open and shut, a resize, the star's phase over live work, a
// sub-agent run opening and reporting, and the start-up box restated in place — and after EVERY one
// of those steps the warm render is compared byte for byte, line and target mark, against a cold
// render of the same entries. The cold render is the oracle because it is what every other test in
// this package already asserts against.
//
// The script is deliberately CUMULATIVE rather than eight independent fixtures: each mutation lands
// on a cache that the previous ones have filled, which is the only way a stale row can be observed
// at all. Several steps assert mid-way as well, at a state the loop would otherwise skip past.
func TestPaintCacheMatchesAColdRenderThroughEveryMutation(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	tr := warmed(&transcript{})
	tr.addStartup(startupView{Host: "localhost", Model: "connecting…", Version: "0.0.0"})
	tr.addUser("read the two files, then survey the tests", nil)

	// The frame's own two parameters travel with the script: a step may move either, and every check
	// after it renders warm and cold at whatever they now are.
	frame := &scriptFrame{width: 80}
	check := func(what string) {
		t.Helper()
		sameRender(t, what, tr.renderView(th, frame.width, frame.blink, breadcrumbHint),
			coldRender(tr, th, frame.width, frame.blink))
	}
	check("the opening scrollback") // also the cold fill: from here the cache holds every block

	for _, s := range paintMutations(t, tr, th, frame, check) {
		s.mutate()
		check(s.name)
	}
}

// scriptFrame is the frame's own two paint parameters, which a step of the mutation script may move
// ([paintMutations]): the width the transcript is laid to and the live star's phase.
type scriptFrame struct {
	width int
	blink bool
}

// paintMutation is one named step of the mutation script.
type paintMutation struct {
	name   string
	mutate func()
}

// paintMutations is the mutation script both TestPaintCacheMatchesAColdRenderThroughEveryMutation
// and TestPaintCacheRelaysThroughEveryMutation walk: every way the transcript moves under a paint
// already laid. Each step mutates tr, may move frame, and calls check wherever it wants a paint
// compared part-way; the caller checks again after every step. tr opens with a start-up box and one
// prompt, and th is the theme the steps' own comparison paints are laid in.
func paintMutations(t *testing.T, tr *transcript, th theme, frame *scriptFrame, check func(string)) []paintMutation {
	t.Helper()
	return []paintMutation{{
		name: "a token appended to the streaming tail",
		mutate: func() {
			tr.apply(domain.TokenEvent{Text: "Let me read "})
			check("one token into the stream")
			tr.apply(domain.TokenEvent{Text: "both of them."})
		},
	}, {
		// The first call commits the narration as an entry AND opens the run; the second joins it,
		// so the block at that head covers two entries where it covered one.
		name: "a new call extending a folded run",
		mutate: func() {
			readCall(tr, "c1", "a.go", 1, 40, 0)
			check("the folded run's only member")
			readCall(tr, "c2", "b.go", 1, 12, 0)
		},
	}, {
		// Two calls open at once and the OLDER one lands first: an entry well behind the tail flips
		// done, under a block whose head is a different entry again. Nothing notifies the cache —
		// the flag simply has to be in the key, across the whole span and not just at the head.
		name: "a result arriving for an older entry",
		mutate: func() {
			tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: "c3", Tool: "read_file", Arguments: json.RawMessage(`{"path":"c.go"}`)}})
			tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: "c4", Tool: "read_file", Arguments: json.RawMessage(`{"path":"d.go"}`)}})
			check("two calls open in one run")
			tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{
				CallID:  "c3",
				Content: "[File: c.go, 3 lines total, showing lines 1-3]\n…",
				Summary: domain.ReadSpan{Start: 1, End: 3, Total: 3},
			}})
		},
	}, {
		// BOTH per-entry view states, on the one entry, because both are in the paint key and each is
		// a level of the same block: the Terminal call opens a super-group's TYPE ROW — the reads
		// before it carry a different label, so the two runs fold under one umbrella — and the member
		// behind that row then opens its own body. A Terminal call keeps a body, so its two states
		// really do paint
		// differently — asserted at each step, because a toggle over something that hides nothing
		// would make this row vacuous.
		name: "a type row and a block expanded and collapsed again",
		mutate: func() {
			runCall(tr, "c5", "go test ./...", "ok   internal/tui\nok   internal/agent\nok   internal/run\nok   internal/schedule\nok   internal/domain\nPASS", 0)
			head := len(tr.entries) - 1
			shut := tr.renderView(th, frame.width, frame.blink, breadcrumbHint)
			if !tr.toggleTypeExpanded(head) {
				t.Fatalf("entries[%d] heads no run — the script's fixture is wrong", head)
			}
			listed := tr.renderView(th, frame.width, frame.blink, breadcrumbHint)
			check("the Run's type row opened")
			if equalLines(shut.lines, listed.lines) {
				t.Error("the type row painted identically open and shut — it lists nothing")
			}
			if !tr.toggleExpanded(head) {
				t.Fatalf("entries[%d] is not a toggleable block — the script's fixture is wrong", head)
			}
			expanded := tr.renderView(th, frame.width, frame.blink, breadcrumbHint)
			check("the Run expanded")
			if equalLines(listed.lines, expanded.lines) {
				t.Error("the Run painted identically open and shut — its output hides nothing")
			}
			tr.toggleExpanded(head)
			tr.toggleTypeExpanded(head)
		},
	}, {
		name:   "a width change",
		mutate: func() { frame.width = 46 },
	}, {
		// c4 never got its result, so the folded run above still holds an open call and its star is
		// the one thing in the paint that follows the phase.
		name: "a blink flip with a live block",
		mutate: func() {
			settled := tr.renderView(th, frame.width, false, breadcrumbHint)
			frame.blink = true
			check("the star's hollow phase")
			if equalLines(settled.lines, tr.renderView(th, frame.width, true, breadcrumbHint).lines) {
				t.Error("the two star phases painted identically — the script holds no open call")
			}
			frame.blink = false
		},
	}, {
		// The head changes PAINTER here without changing kind, depth or flags: a sub-agent call with
		// nothing nested under it yet is an ordinary tool block, and becomes a run's head the moment
		// its first child entry lands. Only paintKey.shape tells those two apart.
		name: "a sub-agent span opening and reporting",
		mutate: func() {
			subAgentCall(tr, "s1", "survey the tests", 0)
			check("a sub-agent call with no span yet")
			readCall(tr, "r1", "suite_test.go", 1, 90, 1)
			check("the run's first nested entry")
			runCall(tr, "r2", "go test -run Suite", "--- FAIL: TestSuite\n    suite_test.go:12: gap\nFAIL", 1)
			check("a second nested block, and the cascading count with it")
			subAgentReport(tr, "s1", "Found 4 gaps\nin the suite", 0)
		},
	}, {
		// A reading from a delegate that is still working: no entry appended, no span extended, no
		// flag flipped — the whole of the movement is two numbers on a head the cache painted twice
		// already, and they are painted (subAgentFill). The run is opened here rather than reusing the
		// one above because that one has reported, and a reported run's figure is history.
		name: "a context reading landing on an open run",
		mutate: func() {
			subAgentCall(tr, "s2", "check the docs", 0)
			readCall(tr, "d1", "README.md", 1, 30, 1)
			quiet := tr.renderView(th, frame.width, frame.blink, breadcrumbHint)
			check("the second run, before its delegate has reported")
			subAgentUsage(tr, 1, 12000, 32768)
			first := tr.renderView(th, frame.width, frame.blink, breadcrumbHint)
			check("the delegate's first reading")
			if equalLines(quiet.lines, first.lines) {
				t.Error("the first reading changed no line — the script's run paints no fill cell")
			}
			subAgentUsage(tr, 1, 18000, 32768)
			if equalLines(first.lines, tr.renderView(th, frame.width, frame.blink, breadcrumbHint).lines) {
				t.Error("a moved reading served the previous figure — paintKey does not name it")
			}
		},
	}, {
		// The one mutation that rewrites an entry's facts in place while touching no flag the key
		// reads. It is why entryStartup is never cached at all — a warm render that served the box
		// from a row would still be saying "connecting…" here, and cold would not.
		name: "the start-up box restated in place",
		mutate: func() {
			tr.refreshStartup(startupView{Host: "localhost", Model: "qwen3.6-27b", Context: "32k", Version: "0.0.0"})
		},
	}, {
		// The umbrella's fold is a paint input no entry carries: the Terminal call made the reads'
		// umbrella two type rows, so a threshold of 1 makes it large once at rest — c4 has been
		// open through every step above (the blink step needs it), so first its result lands — and
		// the preference then folds it to its header and opens it again with no flag flipped and no
		// entry appended (paintKey.large/folded).
		name: "the Tools umbrella folding and opening again",
		mutate: func() {
			tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{
				CallID:  "c4",
				Content: "[File: d.go, 2 lines total, showing lines 1-2]\n…",
				Summary: domain.ReadSpan{Start: 1, End: 2, Total: 2},
			}})
			small := tr.renderView(th, frame.width, frame.blink, breadcrumbHint)
			check("the umbrella at rest, below the threshold")
			tr.setToolsFoldOver(1)
			folded := tr.renderView(th, frame.width, frame.blink, breadcrumbHint)
			check("the umbrella folded to its header")
			if equalLines(small.lines, folded.lines) {
				t.Error("the umbrella painted identically small and folded — the threshold moved nothing")
			}
			tr.setToolsOpen(true)
			opened := tr.renderView(th, frame.width, frame.blink, breadcrumbHint)
			check("the large umbrella opened")
			if equalLines(folded.lines, opened.lines) {
				t.Error("the umbrella painted identically folded and open — the preference moved nothing")
			}
			tr.setToolsOpen(false)
			tr.setToolsFoldOver(0)
		},
	}}

}

// The regression the fold's key terms guard: an umbrella's ▶/▼ and the rows beneath it are served
// from the cache, and the two things that move them — the shared preference, and a threshold edit
// under a shut preference that carries the umbrella across the line — flip no entry flag and
// append no entry; a SMALL umbrella's fold flips its head entry's own flag, which the key reads
// through the same fold slot rather than spanFlags. Each is walked warm against a cold oracle, and
// the flip is asserted to have painted differently so a key that ignored it could not pass by
// painting the same thing twice.
func TestPaintCacheRepaintsWhenTheFoldFlips(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	build := func(t *testing.T) *transcript {
		t.Helper()
		tr := warmed(&transcript{toolsFoldOver: 1})
		tr.addUser("read both, then test", nil)
		readCall(tr, "c1", "a.go", 1, 5, 0)
		readCall(tr, "c2", "b.go", 1, 9, 0)
		runCall(tr, "c3", "go test", "ok   a\nPASS", 0)
		return tr
	}
	check := func(t *testing.T, what string, tr *transcript) renderedTranscript {
		t.Helper()
		got := tr.renderView(th, 80, false, breadcrumbHint)
		sameRender(t, what, got, coldRender(tr, th, 80, false))
		return got
	}
	// Every umbrella's header is the fold's target at either size (renderSuperGroup), so the paint
	// is asked for exactly one targetUmbrella line whether it stands folded or open.
	umbrellaTargets := func(t *testing.T, got renderedTranscript, what string) {
		t.Helper()
		headers := 0
		for _, target := range got.targets {
			if target.kind == targetUmbrella {
				headers++
			}
		}
		if headers != 1 {
			t.Errorf("%s: %d targetUmbrella lines; want the header alone", what, headers)
		}
	}

	t.Run("the toolsOpen flip", func(t *testing.T) {
		t.Parallel()

		tr := build(t)
		folded := check(t, "folded at the default", tr)
		if !tr.setToolsOpen(true) {
			t.Fatal("setToolsOpen(true) = false; want the preference to move")
		}
		opened := check(t, "opened by the preference", tr)
		if equalLines(folded.lines, opened.lines) {
			t.Error("the umbrella painted identically folded and open — the fixture is not large")
		}
		tr.setToolsOpen(false)
		if again := check(t, "folded again", tr); !equalLines(folded.lines, again.lines) {
			t.Error("folding again painted something other than the first fold")
		}
	})

	t.Run("a toolsFoldOver change under toolsOpen = false", func(t *testing.T) {
		t.Parallel()

		tr := build(t)
		large := check(t, "large and folded at the default", tr)
		umbrellaTargets(t, large, "large and folded")
		if !tr.setToolsFoldOver(2) {
			t.Fatal("setToolsFoldOver(2) = false; want the threshold to move")
		}
		small := check(t, "small and open under the raised threshold", tr)
		if equalLines(large.lines, small.lines) {
			t.Error("the umbrella painted identically large and small — the raised threshold served the stale ▶")
		}
		umbrellaTargets(t, small, "small and open")
	})

	t.Run("a small umbrella's head-flag flip", func(t *testing.T) {
		t.Parallel()
		const head = 1 // the prompt is entry 0; the umbrella's head is its first call

		tr := build(t)
		tr.setToolsFoldOver(2) // two type rows: at the threshold, so small
		open := check(t, "small and open by default", tr)
		if !tr.setBlockFolded(head, true) {
			t.Fatal("setBlockFolded(head, true) = false; want the head flag to move")
		}
		folded := check(t, "folded on the head flag", tr)
		if equalLines(open.lines, folded.lines) {
			t.Error("the small umbrella painted identically open and folded — the head flag served the stale rows")
		}
		tr.setBlockFolded(head, false)
		if again := check(t, "opened again on the head flag", tr); !equalLines(open.lines, again.lines) {
			t.Error("opening again painted something other than the first open paint")
		}
	})
}

// The reuse property — the reason the cache exists. A long settled scrollback with a reply streaming
// underneath it: one more token must cost the TAIL and nothing else, which is exactly the shape of
// the 100%-GPU report this item answers (the issue register). The miss counter is the instrument,
// because the output alone cannot tell a reused paint from a re-computed identical one.
//
// The streaming tail is not a cached block at all (renderView paints t.pending straight, and it
// changes on every token), so the number a token append must not move is the count of paints
// performed over the COMMITTED entries — and that number is zero.
func TestPaintCacheRepaintsOnlyTheStreamingTail(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	tr := warmed(&transcript{})
	const exchanges = 25 // 25 prompts + 25 answers = 50 settled blocks
	for i := range exchanges {
		tr.addUser(fmt.Sprintf("question %d — what does the fold do here?", i), nil)
		tr.apply(domain.MessageEvent{Text: fmt.Sprintf(
			"Answer %d. The fold turns each `domain.Event` into a transcript entry, and the\n"+
				"renderer turns entries into lines — long enough that re-parsing it is real work.", i)})
	}
	tr.apply(domain.TokenEvent{Text: "the next reply is still "})
	const blocks = 2 * exchanges

	if got := tr.renderView(th, 80, false, breadcrumbHint); len(got.lines) == 0 {
		t.Fatal("the fixture rendered nothing")
	}
	if got := tr.paints.misses; got != blocks {
		t.Fatalf("the cold fill painted %d blocks; want %d (every committed entry, the tail uncached)", got, blocks)
	}

	// One more token, and a repaint. Only the tail moved.
	hits, misses := tr.paints.hits, tr.paints.misses
	tr.apply(domain.TokenEvent{Text: "coming in"})
	appended := tr.renderView(th, 80, false, breadcrumbHint)
	if got := tr.paints.misses - misses; got != 0 {
		t.Errorf("appending one token repainted %d settled blocks; want 0 — only the streaming tail moved", got)
	}
	if got := tr.paints.hits - hits; got != blocks {
		t.Errorf("the repaint served %d blocks from the cache; want all %d", got, blocks)
	}
	sameRender(t, "after one more token", appended, coldRender(tr, th, 80, false))

	// And a second render of the very same state is all hits: the reuse is a steady state, not a
	// one-off that the first repaint's own store happened to satisfy.
	hits, misses = tr.paints.hits, tr.paints.misses
	second := tr.renderView(th, 80, false, breadcrumbHint)
	if got := tr.paints.misses - misses; got != 0 {
		t.Errorf("an identical second render took %d misses; want 0", got)
	}
	if got := tr.paints.hits - hits; got != blocks {
		t.Errorf("an identical second render served %d blocks from the cache; want all %d", got, blocks)
	}
	sameRender(t, "the identical second render", second, appended)
}

// fullRepaint is the paint a model's lines must equal: the transcript the model holds rendered whole
// with NO cache behind it, and held to the widget's width by the same reserve refreshViewport
// applies — the oracle a spliced repaint is checked against, both sides after the reserve.
func fullRepaint(m Model) renderedTranscript {
	cold := m.transcript
	cold.paints = nil
	return cold.renderView(m.th, m.transcriptWidth(), m.liveStarBlink(), m.backHint()).
		reserveWidgetCells(m.viewport.Width())
}

// sameAsFullRepaint fails when anything refreshViewport stashed differs from the full repaint of the
// same model: the lines, the click map, the block-to-row index — which must partition the lines
// after the reserve — the half rows and their separators, the user blocks and the sticky header.
func sameAsFullRepaint(t *testing.T, what string, m Model) {
	t.Helper()
	want := fullRepaint(m)
	sameRender(t, what, renderedTranscript{lines: m.lines, targets: m.lineTargets, header: m.header, index: m.paintIndex}, want)
	if !slices.Equal(m.pads, want.pads) {
		t.Errorf("%s: the half-row map differs from a full repaint", what)
	}
	if !slices.Equal(m.padSeps, want.padSeps) {
		t.Errorf("%s: the stood-in separators differ from a full repaint", what)
	}
	if !slices.Equal(m.userBlocks, want.userBlocks) || m.header != want.header {
		t.Errorf("%s: user blocks %v / header %v; a full repaint gives %v / %v",
			what, m.userBlocks, m.header, want.userBlocks, want.header)
	}
}

// TestStreamSpliceMatchesAFullRepaint pins the stream-only repaint (Model.splicedPaint): a pure
// append re-renders the preview alone onto the rows above it, and every frame it lays is the frame
// a full, cache-less repaint lays. The paint cache's counters are the instrument for which path ran:
// the splice walks nothing and consults no cache at all, and a repaint re-laid against the paint on
// screen (Model.relayBase) walks once and lays no settled block (cacheableLaid).
func TestStreamSpliceMatchesAFullRepaint(t *testing.T) {
	t.Parallel()

	// paintsConsulted is how many cache lookups the transcript's paint has made so far, and
	// walksOf how many paints have walked it.
	paintsConsulted := func(m Model) int { return m.transcript.paints.hits + m.transcript.paints.misses }
	walksOf := func(m Model) int { return m.transcript.paints.walks }

	t.Run("the preview ends the paint: each pure append splices", func(t *testing.T) {
		t.Parallel()
		m := paModel(t, 30)
		m.state = stateRunning
		deltas := []string{
			"## Step 7\n\n",
			"The fold turns each `domain.Event` ",
			"into a transcript entry.\n\n- a list item\n",
			// A row the painter fills in its own measure and the widget counts wider (a VS16 glyph
			// is one cell to the one, two to the other): the reserve breaks it, so the splice's
			// reserve is held to the whole paint's.
			strings.Repeat("⚠️", 100) + "\n\n",
			"```go\nfunc paint() {}\n",
			"```\n\nThat keeps a repaint cheap.",
		}
		for i, delta := range deltas {
			before, walks, laid := paintsConsulted(m), walksOf(m), cacheableLaid(m)
			m = step(t, m, eventMsg{Event: domain.TokenEvent{Text: delta}})
			what := fmt.Sprintf("delta %d", i)
			sameAsFullRepaint(t, what, m)
			if previewRowsOf(m) == 0 {
				t.Errorf("%s: the paint records no preview rows at its end", what)
			}
			consulted, walked, relaid := paintsConsulted(m)-before, walksOf(m)-walks, cacheableLaid(m)-laid
			switch {
			case i == 0 && (walked == 0 || relaid != 0):
				t.Errorf("%s: the first token opened the preview in %d walks laying %d settled blocks; want it re-laid against the paint on screen, no settled block laid", what, walked, relaid)
			case i > 0 && (consulted != 0 || walked != 0):
				t.Errorf("%s: a pure append walked %d times and consulted the paint cache %d times — it walked the scrollback instead of splicing the preview", what, walked, consulted)
			}
		}
		raw := m.transcript
		raw.paints = nil
		if unreserved := raw.renderView(m.th, m.transcriptWidth(), m.liveStarBlink(), m.backHint()); len(unreserved.lines) == len(m.lines) {
			t.Fatal("fixture: the reserve broke no preview row, so the splice's reserve went unchecked")
		}
	})

	t.Run("a parallel sibling's preview mid-list is re-laid, not spliced", func(t *testing.T) {
		t.Parallel()
		m := newModel(context.Background(), &fakeEngine{}, testOpts, nil)
		m = step(t, m, tea.WindowSizeMsg{Width: paWidth, Height: paHeight})
		m.state = stateRunning
		subAgentCall(&m.transcript, "s1", "survey the tests", 0)
		subAgentCall(&m.transcript, "s2", "survey the docs", 0)
		subAgentStarted(&m.transcript, "s1", 1)
		subAgentStarted(&m.transcript, "s2", 1)
		readCall(&m.transcript, "c2", "b.go", 1, 5, 1)
		// Both members open, so the first one's words paint inside its own span — above the second
		// member's, which is a block the splice would drop.
		for i := range m.transcript.entries {
			if m.transcript.entries[i].opensRun() {
				m.transcript.entries[i].expanded = true
			}
		}
		m.transcript.touch()
		m = step(t, m, eventMsg{Event: domain.TokenEvent{EventBase: domain.EventBase{Depth: 1, CallID: "s1"}, Text: "child "}})
		for i, delta := range []string{"words ", "and more ", "words"} {
			walks, laid := walksOf(m), cacheableLaid(m)
			m = step(t, m, eventMsg{Event: domain.TokenEvent{EventBase: domain.EventBase{Depth: 1, CallID: "s1"}, Text: delta}})
			what := fmt.Sprintf("sibling delta %d", i)
			sameAsFullRepaint(t, what, m)
			if rows := previewRowsOf(m); rows != 0 {
				t.Errorf("%s: the paint ends in %d preview rows for a preview with a block below it; want 0", what, rows)
			}
			// A pure append moves no block key, so the walk keeps every block and re-lays the
			// preview between them; a splice would walk nothing at all.
			if walked, relaid := walksOf(m)-walks, cacheableLaid(m)-laid; walked == 0 || relaid != 0 {
				t.Errorf("%s: the repaint walked %d times laying %d settled blocks; want it re-laid against the paint on screen — a walk, no settled block laid", what, walked, relaid)
			}
		}
		if !strings.Contains(strip(strings.Join(m.lines, "\n")), "child words and more words") {
			t.Fatal("fixture: the member's words are not on the paint")
		}
	})
}

// previewMemoModel is a ready model mid-turn in the dark scheme and the unicode glyph set, with a
// scheme host that switches to the built-in light scheme, so every change the preview's segment memo
// must follow can be made on it.
func previewMemoModel(t *testing.T) Model {
	t.Helper()
	opts := colorSchemeOpts(nil, []string{"dark", "light"},
		func(string) (scheme.Scheme, []string) { return lightScheme(t), nil }, nil)
	opts.UI.Glyphs = domain.GlyphsUnicode
	m := newModel(context.Background(), &fakeEngine{}, opts, nil)
	m = step(t, m, tea.WindowSizeMsg{Width: paWidth, Height: paHeight})
	m.state = stateRunning
	return m
}

// streamed folds one token into m at base's run and repaints, as the sink's flush does.
func streamed(t *testing.T, m Model, base domain.EventBase, text string) Model {
	t.Helper()
	return step(t, m, eventMsg{Event: domain.TokenEvent{EventBase: base, Text: text}})
}

// TestPaintCachePreviewSegmentsMatchAFullRepaint pins the preview's segment memo (segmentMemo)
// against a full, cache-less repaint after every change it is keyed on or cleared by: each delta of a
// reply long enough that the 256-line window slides, a colour-scheme switch (applyColorScheme), a
// glyph-set switch (tellGlyphs), and a delegate streaming at depth 1 the very words the parent's
// preview drew at depth 0 at the same frame width — its body is narrower by the rail, so a key on
// the frame width would serve the parent's wrap.
func TestPaintCachePreviewSegmentsMatchAFullRepaint(t *testing.T) {
	t.Parallel()
	memoOf := func(m Model) *segmentMemo { return m.transcript.paints.previewSegments() }

	t.Run("each delta, the window sliding", func(t *testing.T) {
		t.Parallel()
		m := streamed(t, previewMemoModel(t), domain.EventBase{}, numberedLines(previewTailLines+8)+previewMarkdown)
		sameAsFullRepaint(t, "the opening token", m)
		deltas := []string{" a repaint", " cheap.\n", "line", " grows\n\n## next\n", "```\ncode | x\n", "```\n\ndone"}
		for i, delta := range deltas {
			served := memoOf(m).served
			m = streamed(t, m, domain.EventBase{}, delta)
			what := fmt.Sprintf("delta %d", i)
			sameAsFullRepaint(t, what, m)
			if memoOf(m).served == served {
				t.Errorf("%s: the preview served no segment from the memo; want only the moved ones drawn", what)
			}
		}
	})

	switches := []struct {
		name   string
		change func(t *testing.T, m Model) Model
	}{
		{"the colour scheme switches", func(t *testing.T, m Model) Model {
			if _, _, err := m.applyColorScheme("light"); err != nil {
				t.Fatalf("applyColorScheme: %v", err)
			}
			return m
		}},
		{"the glyph set switches", func(t *testing.T, m Model) Model {
			m.opts.UI.Glyphs = domain.GlyphsSafe
			m, _, _, err := tellGlyphs(m, string(domain.GlyphsSafe))
			if err != nil {
				t.Fatalf("tellGlyphs: %v", err)
			}
			return m
		}},
	}
	for _, sw := range switches {
		t.Run(sw.name, func(t *testing.T) {
			t.Parallel()
			m := streamed(t, previewMemoModel(t), domain.EventBase{}, previewMarkdown)
			before := slices.Clone(m.lines)

			m = sw.change(t, m)
			m.refreshViewport()

			if slices.Equal(m.lines, before) {
				t.Fatal("setup: the switch left the paint as it was")
			}
			sameAsFullRepaint(t, sw.name, m)
			m = streamed(t, m, domain.EventBase{}, " a repaint cheap.")
			sameAsFullRepaint(t, sw.name+", then a token", m)
		})
	}

	t.Run("a delegate streams the parent's words at depth 1", func(t *testing.T) {
		t.Parallel()
		words := strings.Repeat("the delegate reads every file the parent named and reports back, ", 6)
		child := domain.EventBase{Depth: 1, CallID: "s1"}
		m := streamed(t, previewMemoModel(t), domain.EventBase{}, words)
		sameAsFullRepaint(t, "the parent's words", m)
		m = step(t, m, eventMsg{Event: domain.ToolCallEvent{
			Call: domain.ToolCall{ID: "s1", Tool: "sub_agent", Arguments: []byte(`{"task":"survey the tests"}`)},
		}})
		m = step(t, m, eventMsg{Event: domain.SubAgentPhaseEvent{EventBase: child, Phase: domain.SubAgentStarted}})
		for i := range m.transcript.entries {
			if m.transcript.entries[i].opensRun() {
				m.transcript.entries[i].expanded = true
			}
		}
		m.transcript.touch()
		if len(memoOf(m).rows) == 0 {
			t.Fatal("setup: the parent's segments left the memo before the delegate streamed")
		}

		m = streamed(t, m, child, words)

		sameAsFullRepaint(t, "the delegate's words", m)
		atDepth1 := slices.ContainsFunc(m.paintIndex, func(seg paintedSegment) bool {
			return seg.kind == segmentPreview && seg.depth == 1 && seg.rows.count > 0
		})
		if !atDepth1 {
			t.Fatal("setup: the paint holds no preview at depth 1; the delegate's words went unchecked")
		}
	})
}

// cacheableLaid is how many cacheable blocks m's transcript has laid so far: its paint cache's
// lookups less the paints of kinds the cache never stores (paintCache.uncached) — the start-up box,
// the session log and the Workflow kinds, which a repaint lays again whenever the generation moves.
func cacheableLaid(m Model) int {
	c := m.transcript.paints
	return c.hits + c.misses - c.uncached
}

// relaid repaints m through refreshViewport, failing unless that repaint is laid against the paint
// on screen (Model.relayBase) and unless what it lays is the full repaint of the same model.
func relaid(t *testing.T, what string, m Model) Model {
	t.Helper()
	if _, ok := m.relayBase(); !ok {
		t.Fatalf("%s: the repaint takes the full walk; want it re-laid against the paint on screen", what)
	}
	m.refreshViewport()
	sameAsFullRepaint(t, what, m)
	return m
}

// relayModel is a ready Model whose transcript holds one prompt, painted once.
func relayModel(t *testing.T) Model {
	t.Helper()
	m := newModel(context.Background(), &fakeEngine{}, testOpts, nil)
	m = step(t, m, tea.WindowSizeMsg{Width: paWidth, Height: paHeight})
	m.transcript.addUser("what changed?", nil)
	m.refreshViewport()
	return m
}

// The mutation script of TestPaintCacheMatchesAColdRenderThroughEveryMutation, hosted on a Model:
// each step mutates the Model's transcript and repaints through refreshViewport, re-laid against the
// paint on screen wherever no layout input moved — every step but the width change — and every frame
// it lays is the full repaint of the same model.
func TestPaintCacheRelaysThroughEveryMutation(t *testing.T) {
	t.Parallel()

	m := relayModel(t)
	tr := &m.transcript
	m.state = stateRunning // the star's phase reaches the paint only while a Turn runs (liveStarBlink)
	frame := &scriptFrame{width: paWidth}
	check := func(what string) {
		t.Helper()
		if m.width != frame.width {
			m = step(t, m, tea.WindowSizeMsg{Width: frame.width, Height: paHeight}) // a layout input: the full walk
		}
		m.spin.frame = 0
		if frame.blink {
			m.spin.frame = m.spin.framesPerBlinkHalf(m.opts.UI.Spinner)
		}
		m = relaid(t, what, m)
	}

	for _, s := range paintMutations(t, tr, m.th, frame, check) {
		s.mutate()
		check(s.name)
	}
}

// A fold toggle on one block of a long scrollback lays that one block: every other block keeps the
// rows the paint on screen holds for it, and the frame is the full repaint's. The start-up box and
// the session log are laid again on any generation move — kinds the cache never stores change in
// place under an unmoved key — and are not counted (cacheableLaid).
func TestFoldToggleLaysOnlyTheToggledBlock(t *testing.T) {
	t.Parallel()

	m := paModel(t, 300)
	m = paStep(m, keyAltUp())
	found := false
	for range 12 { // the stop near the bottom whose ⏎ moves the frame, as BenchmarkPerfAuditFold finds it
		before := paViewString(m)
		probe := paStep(m, keyEnter())
		if paViewString(probe) != before && probe.cursor.active {
			m = paStep(probe, keyEnter()) // back to closed
			found = true
			break
		}
		m = paStep(m, tea.KeyPressMsg{Code: tea.KeyUp})
	}
	if !found {
		t.Fatal("fixture: no stop near the bottom folds on ⏎")
	}
	blocks := 0
	for _, seg := range m.paintIndex {
		if seg.kind == segmentBlock {
			blocks++
		}
	}
	if blocks < 300 {
		t.Fatalf("fixture: the paint holds %d blocks; want at least 300", blocks)
	}

	for _, what := range []string{"the fold opened", "the fold closed"} {
		before, lines := cacheableLaid(m), m.lines
		m = paStep(m, keyEnter())

		if laid := cacheableLaid(m) - before; laid != 1 {
			t.Errorf("%s: the repaint laid %d of %d blocks; want the toggled block alone", what, laid, blocks)
		}
		if equalLines(lines, m.lines) {
			t.Errorf("%s: the toggle painted nothing new — the fixture's stop folds nothing", what)
		}
		sameAsFullRepaint(t, what, m)
	}
}

// liveStarModel is paModel's scrollback of tools tool blocks with one call still open beneath it, a
// Turn running and the spinner armed, so a tick advances the live star's phase.
func liveStarModel(t *testing.T, tools int) Model {
	t.Helper()
	m := paModel(t, tools)
	m.state = stateRunning
	m = paStep(m, eventMsg{Event: domain.ToolCallEvent{Call: domain.ToolCall{ID: "live1", Tool: "terminal",
		Arguments: []byte(`{"command":"go test ./..."}`)}}})
	if !m.transcript.hasLiveStar() {
		t.Fatal("fixture: the open call leaves no header live")
	}
	_ = m.spin.arm(m.opts.UI.Spinner)
	m.completePaint()
	return m
}

// tickToFlip steps m through spinner ticks until one flips the live star's phase, and returns the
// model after that tick and how many ticks before it left the paint alone.
func tickToFlip(t *testing.T, m Model) (Model, int) {
	t.Helper()
	was := m.liveStarBlink()
	for still := 0; still <= 2*m.spin.framesPerBlinkHalf(m.opts.UI.Spinner); still++ {
		next := paStep(m, spinnerTickMsg{gen: m.spin.gen})
		if next.liveStarBlink() != was {
			return next, still
		}
		m = next
	}
	t.Fatal("no spinner tick flipped the live star's phase")
	return m, 0
}

// A spinner tick that flips the live star's phase under a 300-block scrollback with one call still
// open lays that call's block alone: every settled block keeps the rows the paint on screen holds for
// it — neither a cache hit nor a miss — and the frame is the full repaint's. A tick that flips
// nothing walks nothing at all.
func TestBlinkLaysOnlyTheLiveBlocks(t *testing.T) {
	t.Parallel()

	m := liveStarModel(t, 300)
	blocks := 0
	for _, seg := range m.paintIndex {
		if seg.kind == segmentBlock {
			blocks++
		}
	}
	if blocks < 300 {
		t.Fatalf("fixture: the paint holds %d blocks; want at least 300", blocks)
	}

	for _, what := range []string{"the first flip", "the second flip"} {
		c := m.transcript.paints
		consulted, uncached, walks, lines := c.hits+c.misses, c.uncached, c.walks, m.lines
		var still int
		m, still = tickToFlip(t, m)

		if walked := c.walks - walks; walked != 1 {
			t.Errorf("%s: the ticks walked the transcript %d times; want once, on the flip (%d ticks before it)",
				what, walked, still)
		}
		if laid := c.hits + c.misses - consulted; laid != 1 {
			t.Errorf("%s: the repaint consulted the cache for %d of %d blocks; want the live block alone",
				what, laid, blocks)
		}
		if moved := c.uncached - uncached; moved != 0 {
			t.Errorf("%s: the repaint laid %d blocks of a kind the cache never stores; want none", what, moved)
		}
		if equalLines(lines, m.lines) {
			t.Errorf("%s: the flip painted nothing new — the live header did not blink", what)
		}
		sameAsFullRepaint(t, what, m)
	}
}

// The ticks of one generation ask the transcript whether a header is live ONCE between them
// (transcript.liveStarAt): the frame key reads the memo the Update tail took, however many ticks and
// flips stand on it. A watch swaps in a transcript that answers for itself — the parked owner's
// memo, taken live, never answers for a watched transcript with nothing live in it — and leaving the
// watch hands the owner's answer back.
func TestLiveStarScansOncePerGeneration(t *testing.T) {
	t.Parallel()

	m := liveStarModel(t, 48)
	// A second open call is the generation under test, folded on the blink phase so its own
	// Update's tail takes the memo.
	m.spin.frame = m.spin.framesPerBlinkHalf(m.opts.UI.Spinner)
	if !m.liveStarBlink() {
		t.Fatal("fixture: the spinner frame is not on the blink phase")
	}
	scans := m.transcript.paints.liveStarScans
	m = paStep(m, eventMsg{Event: domain.ToolCallEvent{Call: domain.ToolCall{ID: "live2", Tool: "terminal",
		Arguments: []byte(`{"command":"go vet ./..."}`)}}})
	generation := m.transcript.generation
	for range 3 {
		m, _ = tickToFlip(t, m)
	}
	if m.transcript.generation != generation {
		t.Fatalf("fixture: the ticks moved the generation %d → %d", generation, m.transcript.generation)
	}
	if got := m.transcript.paints.liveStarScans - scans; got != 1 {
		t.Errorf("one generation across three flips scanned for a live star %d times; want once", got)
	}
	if !m.frameKey().blink && m.liveStarBlink() {
		t.Error("the owner's frame key does not blink under its open calls")
	}

	// Into a watch of a session with nothing live, with the watched Turn running: the watched
	// transcript answers no, whatever the owner's memo held. A watch starts at idle only (canWatch),
	// so the owner's Turn is set down first; its transcript and memo park as they stand.
	m.state = stateIdle
	m, cmd := m.enterWatch(newWatchFixture(t, "watched", nil, 0).src)
	if !m.watch.isActive || cmd == nil {
		t.Fatal("setup: enterWatch did not enter watch mode")
	}
	m = step(t, m, cmd())
	m.state = stateRunning
	m.spin.frame = m.spin.framesPerBlinkHalf(m.opts.UI.Spinner)
	m.freshenLiveStar()
	if m.transcript.liveStarAt() || m.frameKey().blink {
		t.Error("the watched transcript, with no open call, answers live: the parked owner's memo answered for it")
	}
	if m.transcript.liveStarAt() != m.transcript.hasLiveStar() {
		t.Error("the watched transcript's memo disagrees with a scan of it")
	}

	m, _, _ = m.leaveWatch()
	m.state = stateRunning
	m.spin.frame = m.spin.framesPerBlinkHalf(m.opts.UI.Spinner)
	m.freshenLiveStar()
	if !m.transcript.liveStarAt() || !m.frameKey().blink {
		t.Error("back from the watch, the owner's open calls no longer answer live")
	}
}

// What no block key names is laid again by rule (adr-0040-amend-1210), and each such change, laid
// against the paint on screen, is the full repaint's frame: the start-up box restated in place, a
// note landing in the session log, a rooted view's task folding open, and — a layout input, so the
// full walk — the breadcrumb's back hint changing.
func TestPaintCacheRelaysWhatNoBlockKeyNames(t *testing.T) {
	t.Parallel()

	t.Run("the start-up box restated after the model binds", func(t *testing.T) {
		t.Parallel()
		m := relayModel(t)
		m.transcript.refreshStartup(startupView{Host: "localhost", Model: "qwen3.6-27b", Context: "32k", Version: "0.0.0"})
		m = relaid(t, "the box restated", m)
		if !strings.Contains(strip(strings.Join(m.lines, "\n")), "qwen3.6-27b") {
			t.Error("the restated box does not name the bound model")
		}
	})

	t.Run("a session-log note", func(t *testing.T) {
		t.Parallel()
		m := relayModel(t)
		m.transcript.addLogNote("connected to the server")
		m = relaid(t, "the first note", m)
		m.transcript.addLogNote("loaded 3 skills")
		relaid(t, "the second note", m)
	})

	t.Run("a rooted view's task fold and its back hint", func(t *testing.T) {
		t.Parallel()
		m := relayModel(t)
		tr := &m.transcript
		// one line, tall enough at this width to fold behind the see-more marker in the view
		task := strings.TrimSpace(strings.Repeat("scout one more corner of the repository and say what it holds; ", 12))
		subAgentCall(tr, "s1", task, 0)
		readCall(tr, "r1", "a.go", 1, 5, 1)
		subAgentReport(tr, "s1", "all clear", 0)
		head := -1
		for i := range tr.entries {
			if tr.entries[i].headsRun() {
				head = i
			}
		}
		m.refreshViewport()
		m = enterOnLastBlock(t, m) // a new root: the full walk
		if got := m.viewedRun().spawn; got != "s1" {
			t.Fatalf("fixture: ⏎ on the delegation opened run %q; want s1", got)
		}
		sameAsFullRepaint(t, "the view opened", m)

		folded := m.lines
		if !tr.setTaskExpanded(head, true) {
			t.Fatalf("entries[%d] heads no run — the fixture is wrong", head)
		}
		m = relaid(t, "the task unfolded", m)
		if equalLines(folded, m.lines) {
			t.Error("the task painted identically folded and open — it folds nothing")
		}

		hint := m.backHint()
		m.state = stateAwaitingAsk // a pane inside the view answers esc, so the header promises no way out
		if m.backHint() == hint {
			t.Fatalf("fixture: the back hint stayed %q", hint)
		}
		if _, ok := m.relayBase(); ok {
			t.Fatal("a new back hint re-lays against the paint under the old one; want the full walk")
		}
		m.refreshViewport()
		sameAsFullRepaint(t, "the back hint changed", m)
	})
}

// A block head on one side only of the paint on screen and the walk is laid as a changed run, and
// the frame is the full repaint's: here a Workflow retry appended at the end retires its earlier
// attempt mid-list (retiredAttempts), and below a delegation member's fold elides or reveals its
// span (resolveGroup).
func TestPaintCacheMatchesAFullRepaintAcrossAWorkflowRetry(t *testing.T) {
	t.Parallel()

	const call = "f1"
	m := relayModel(t)
	tr := &m.transcript
	tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: call, Tool: fanOutToolName, Arguments: []byte(`{"task":"check {item}"}`)}})
	tr.apply(startedUnder(call))
	tr.apply(itemStartedUnder(call, "run.1", "items", "alpha", 0, 1))
	itemSays(tr, call, "run.1", "first try")
	stampedPhase(tr, runRef{depth: 1, spawn: call, id: "run.1"}, domain.SubAgentFinished, "gave up")
	m = relaid(t, "the first attempt", m)
	first := workflowItemHeadAt(tr.entries, "run.1")

	tr.apply(itemStartedUnder(call, "run.2", "items", "alpha", 0, 2))
	m = relaid(t, "the retry started", m)
	itemSays(tr, call, "run.2", "second try")
	stampedPhase(tr, runRef{depth: 1, spawn: call, id: "run.2"}, domain.SubAgentFinished, "fixed it")
	tr.apply(itemFinishedUnder(call, "run.2", "items", "alpha", 0, "ok", "all fixed"))
	m = relaid(t, "the retry's receipt", m)

	for _, seg := range m.paintIndex {
		if seg.kind == segmentBlock && seg.head == first {
			t.Errorf("the retired attempt's head %d is still a block of the paint", first)
		}
	}
}

// The delegation half of the rule above: a member of a group of delegations opened and shut again,
// which reveals its span's blocks below its row and elides them once more.
func TestPaintCacheMatchesAFullRepaintAcrossADelegationSpanFold(t *testing.T) {
	t.Parallel()

	m := relayModel(t)
	tr := &m.transcript
	delegationCall(tr, "", "s1", "scout-a", "scout a", 0)
	delegatedRead(tr, "s1", "a1", "a.go", 1)
	member := len(tr.entries) - 2
	delegationCall(tr, "", "s2", "scout-b", "scout b", 0)
	delegatedRead(tr, "s2", "b1", "b.go", 1)
	tr.apply(domain.MessageEvent{Text: "both scouts are out"})
	m = relaid(t, "the group", m)

	for _, open := range []bool{true, false} {
		shut := m.lines
		tr.entries[member].expanded = open
		tr.touch()
		what := fmt.Sprintf("the first member open = %v", open)
		m = relaid(t, what, m)
		if equalLines(shut, m.lines) {
			t.Errorf("%s: the member painted identically open and shut — its span elides nothing", what)
		}
	}
}

// A repaint after a cut — a /clear or a session restore reseating the session (Model.seatSession,
// which resets the transcript and so clears its paint cache), or a delegated entry placed mid-list
// (transcript.place, dropFrom) — takes the full walk: the rows the paint on screen holds for a head
// may be about another entry now. The repaint after it may be re-laid again.
func TestPaintCacheRelayTakesTheFullWalkAfterACut(t *testing.T) {
	t.Parallel()

	cuts := []struct {
		name string
		cut  func(m *Model)
	}{{
		name: "a /clear or a session restore",
		cut:  func(m *Model) { m.seatSession(sessionSeed{}) },
	}, {
		name: "a delegated entry placed mid-list",
		cut: func(m *Model) {
			delegatedRead(&m.transcript, "s1", "a2", "c.go", 1) // s2 stands below s1's run
		},
	}}
	for _, c := range cuts {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := relayModel(t)
			tr := &m.transcript
			delegationCall(tr, "", "s1", "scout-a", "scout a", 0)
			delegatedRead(tr, "s1", "a1", "a.go", 1)
			delegationCall(tr, "", "s2", "scout-b", "scout b", 0)
			m = relaid(t, "the scrollback", m)

			c.cut(&m)

			if _, ok := m.relayBase(); ok {
				t.Fatalf("%s re-lays against the paint on screen; want the full walk", c.name)
			}
			m.refreshViewport()
			sameAsFullRepaint(t, c.name, m)
			tr.apply(domain.MessageEvent{Text: "and on we go"})
			relaid(t, "the repaint after", m)
		})
	}
}

// BenchmarkRenderViewStreaming is the evidence line for the item's perf claim: what ONE repaint of a
// long scrollback costs while a reply streams, with the cache behind it and without. The streamed
// token is what puts this render on a hot loop — the sink delivers a batch, refreshViewport repaints,
// and before the cache every settled message up the scrollback was re-parsed as markdown, re-styled
// and re-wrapped for a paint identical to the one it had a frame earlier (precedent for the shape:
// BenchmarkRenderTable, mdtable_test.go).
//
// The tail is held FIXED across iterations rather than grown a token at a time: a growing buffer
// would make late iterations measure a longer transcript instead of the same repaint, and the cost
// under test is the per-frame one, which the pending tail's own length does not change.
func BenchmarkRenderViewStreaming(b *testing.B) {
	th := newTheme(scheme.Default())
	settled := func() *transcript {
		tr := &transcript{}
		for i := range 25 {
			tr.addUser(fmt.Sprintf("question %d — what does the fold do here?", i), nil)
			tr.apply(domain.MessageEvent{Text: fmt.Sprintf(
				"Answer %d. The fold turns each `domain.Event` into a transcript entry, and the\n"+
					"renderer turns entries into lines — long enough that re-parsing it is real work.", i)})
		}
		return tr
	}
	build := func() *transcript {
		tr := settled()
		tr.apply(domain.TokenEvent{Text: "the next reply is still coming in"})
		return tr
	}
	repaint := func(b *testing.B, tr *transcript) {
		b.ReportAllocs()
		for b.Loop() {
			if got := tr.renderView(th, 100, false, breadcrumbHint); len(got.lines) == 0 {
				b.Fatal("rendered nothing")
			}
		}
	}

	// Cold: no cache at all — the paint every repaint performed before this item.
	b.Run("cold", func(b *testing.B) { repaint(b, build()) })
	// Warm: the cache filled once outside the timer, so the loop measures the steady state a
	// streaming session actually sits in.
	b.Run("warm", func(b *testing.B) {
		tr := warmed(build())
		tr.renderView(th, 100, false, breadcrumbHint)
		repaint(b, tr)
	})
	// Run view: the same repaint rooted at a delegation, the walk the run view drives
	// (runview.go) — its own blocks served warm, the header and prompt painted per frame.
	b.Run("run view", func(b *testing.B) {
		tr, root := allHitRunViewFixture()
		tr = warmed(tr)
		tr.setRoot(root)
		tr.renderView(th, 100, false, breadcrumbHint)
		repaint(b, tr)
	})
	// Growing tail: unlike the fixed tail above, every repaint here first streams one more token
	// into the reply, so the preview's markdown is a NEW text on every frame — the frame a streaming
	// session actually paints, and the cost a per-segment preview memo exists to cut. The fixed tail
	// measures the settled scrollback's repaint with the preview held still; this one measures the
	// preview itself. The reply restarts (outside the timer) once 32 KB has streamed, so every
	// iteration sits in the same range — long past the 256-line preview window, which therefore
	// slides on every frame — rather than a later iteration measuring a longer reply.
	b.Run("growing tail", func(b *testing.B) {
		const tailBytes, token = 32 << 10, 16
		reply := strings.Repeat(paAnswer(7)+"\n\n", tailBytes/len(paAnswer(7))+1)[:tailBytes]
		restart := func() *transcript {
			tr := warmed(settled())
			tr.renderView(th, 100, false, breadcrumbHint)
			return tr
		}
		tr, at := restart(), 0
		b.ReportAllocs()
		for b.Loop() {
			if at+token > len(reply) {
				b.StopTimer()
				tr, at = restart(), 0
				b.StartTimer()
			}
			tr.apply(domain.TokenEvent{Text: reply[at : at+token]})
			at += token
			if got := tr.renderView(th, 100, false, breadcrumbHint); len(got.lines) == 0 {
				b.Fatal("rendered nothing")
			}
		}
	})
}

// ----------------------------------------------------------------------------
// A cache-hit block allocates nothing large (render.go, resolveBlock / resolveGroup)
// ----------------------------------------------------------------------------

// allHitBlocks is how many blocks each all-hit fixture below paints: the scrollback the base
// measurement was taken over (≈ 28 MB for one all-hit repaint of a run view this long).
const allHitBlocks = 800

// maxAllHitBytesPerBlock is the ceiling one cache-hit block may cost a repaint: nothing a block
// resolves on a hit may be theme-sized (≈ 32 KB) or record-sized per covered entry (≈ 832 B each);
// what remains is the frame's own line and target slices, amortised over its blocks.
const maxAllHitBytesPerBlock = 1 << 10

// allHitFlatFixture is allHitBlocks top-level blocks: prompts and answers, one entry each.
func allHitFlatFixture() *transcript {
	tr := &transcript{}
	for i := range allHitBlocks / 2 {
		tr.addUser(fmt.Sprintf("question %d — what does the fold do here?", i), nil)
		tr.apply(domain.MessageEvent{Text: fmt.Sprintf(
			"answer %d, long enough to wrap at least once at the width painted here", i)})
	}
	return tr
}

// allHitRunViewFixture is one delegation whose span holds allHitBlocks blocks — answers and lone
// reads alternating, so no two reads fold into an umbrella — and the ref of the run a view opens
// on.
func allHitRunViewFixture() (*transcript, runRef) {
	tr := &transcript{}
	tr.addUser("what changed?", nil)
	delegationCall(tr, "", "s1", "repo-scout", "scout the repo", 0)
	for i := range allHitBlocks / 2 {
		tr.apply(domain.MessageEvent{EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
			Text: fmt.Sprintf("the child's answer %d", i)})
		delegatedRead(tr, "s1", fmt.Sprintf("r%d", i), fmt.Sprintf("f%d.go", i), 1)
	}
	return tr, runRef{depth: 1, spawn: "s1"}
}

// allHitMultiFixture is allHitBlocks top-level blocks where most cover MANY entries: a two-member
// delegation list (resolveGroup) and a lone collapsed run, each span eight reads deep, and a
// two-read Tools umbrella, among the prompts and answers that keep them apart.
func allHitMultiFixture() *transcript {
	tr := &transcript{}
	delegate := func(spawn string) {
		delegationCall(tr, "", spawn, "scout-"+spawn, "scout "+spawn, 0)
		for k := range 8 {
			delegatedRead(tr, spawn, fmt.Sprintf("%s-r%d", spawn, k),
				fmt.Sprintf("%s-%d.go", spawn, k), 1)
		}
	}
	for i := range allHitBlocks / 6 {
		tr.addUser(fmt.Sprintf("question %d", i), nil)
		delegate(fmt.Sprintf("a%d", i)) // the group: two adjacent delegations
		delegate(fmt.Sprintf("b%d", i))
		tr.apply(domain.MessageEvent{Text: fmt.Sprintf("answer %d", i)})
		readCall(tr, fmt.Sprintf("u%d-1", i), "x.go", 1, 5, 0) // the umbrella: two adjacent reads
		readCall(tr, fmt.Sprintf("u%d-2", i), "y.go", 1, 5, 0)
		tr.apply(domain.MessageEvent{Text: fmt.Sprintf("more %d", i)})
		delegate(fmt.Sprintf("c%d", i)) // a lone collapsed run
	}
	return tr
}

// allHitRenderBytes is what one all-hit repaint of tr allocates, averaged over a few repaints after
// one that fills the cache, and how many blocks that repaint served — every one of them a hit.
func allHitRenderBytes(t *testing.T, tr *transcript, th theme) (bytes uint64, blocks int) {
	t.Helper()
	const width, repaints = 100, 5
	tr.renderView(th, width, false, breadcrumbHint) // fill the cache
	hits, misses := tr.paints.hits, tr.paints.misses
	var stats runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&stats)
	before := stats.TotalAlloc
	for range repaints {
		runtime.KeepAlive(tr.renderView(th, width, false, breadcrumbHint))
	}
	runtime.ReadMemStats(&stats)
	if got := tr.paints.misses - misses; got != 0 {
		t.Fatalf("the all-hit repaints took %d misses; want 0", got)
	}
	return (stats.TotalAlloc - before) / repaints, (tr.paints.hits - hits) / repaints
}

// A repaint whose blocks all hit the cache costs each block no theme copy and no materialised
// records: resolving a block used to build its paint closure over the ≈ 32 KB theme and the head
// record, both moved to the heap on every call, hit or miss, and a multi-entry block stated one
// ≈ 832 B record per covered entry just to key it. Not parallel: TotalAlloc is process-wide, and a
// neighbour's allocations would be read as this one's.
func TestAllHitRepaintAllocatesLittlePerBlock(t *testing.T) {
	th := newTheme(scheme.Default())
	runView := func() *transcript {
		tr, root := allHitRunViewFixture()
		tr.setRoot(root)
		return tr
	}
	for _, fx := range []struct {
		name  string
		build func() *transcript
	}{
		{"single-entry blocks", allHitFlatFixture},
		{"a run view", runView},
		{"multi-entry blocks", allHitMultiFixture},
	} {
		t.Run(fx.name, func(t *testing.T) {
			tr := warmed(fx.build())
			bytes, blocks := allHitRenderBytes(t, tr, th)
			if blocks < allHitBlocks*3/4 {
				t.Fatalf("the fixture painted %d blocks; want about %d", blocks, allHitBlocks)
			}
			t.Logf("%d blocks, %d B per block", blocks, bytes/uint64(blocks))
			if per := bytes / uint64(blocks); per > maxAllHitBytesPerBlock {
				t.Errorf("an all-hit repaint of %d blocks allocated %d KB, %d B per block; "+
					"want ≤ %d B", blocks, bytes>>10, per, maxAllHitBytesPerBlock)
			}
		})
	}
}

// suffixFixture is a short conversation of every seam a walk from a later head must start on:
// padded prompts beside answers, a delegation list whose members close their spans, a Tools
// umbrella, a lone collapsed run, and a streaming reply at the end.
func suffixFixture() *transcript {
	tr := &transcript{}
	tr.addUser("what changed?", nil)
	tr.apply(domain.MessageEvent{Text: "let me look, at enough length to wrap once at the width painted here"})
	for _, spawn := range []string{"a", "b"} { // the group: two adjacent delegations
		delegationCall(tr, "", spawn, "scout-"+spawn, "scout "+spawn, 0)
		delegatedRead(tr, spawn, spawn+"-r1", spawn+"-1.go", 1)
		delegatedRead(tr, spawn, spawn+"-r2", spawn+"-2.go", 1)
	}
	readCall(tr, "u1", "x.go", 1, 5, 0) // the umbrella: two adjacent reads
	readCall(tr, "u2", "y.go", 1, 5, 0)
	tr.addUser("and the tests?", nil)
	tr.addUser("the docs as well", nil) // two padded prompts meet

	delegationCall(tr, "", "c", "scout-c", "scout c", 0) // a lone collapsed run
	delegatedRead(tr, "c", "c-r1", "c-1.go", 1)
	tr.apply(domain.MessageEvent{Text: "nearly done"})
	tr.apply(domain.TokenEvent{Text: "the last reply is still "})
	return tr
}

// A walk started at a block head lays the full walk's suffix from that block's first row: the same
// lines, click map, widget widths, half rows and user blocks, and the same index rebased to row 0 —
// with no separator before the block, since the block above it is not laid. The stood-in depth on a
// half row opening the block and the joinFrom of its segment are that missing seam's record, so they
// are the walk's opening values. A walk from the window's first head is the full walk itself.
func TestPaintWalkFromAHeadLaysTheFullWalksSuffix(t *testing.T) {
	t.Parallel()

	runView := func() *transcript {
		tr, root := rootedFixture()
		tr.apply(domain.TokenEvent{EventBase: domain.EventBase{Depth: 1, CallID: "s1"}, Text: "still looking"})
		tr.setRoot(root)
		return tr
	}
	for _, padded := range []bool{true, false} {
		th := newTheme(scheme.Default())
		th.padPrompts = padded
		for _, fx := range []struct {
			name  string
			build func() *transcript
			// padsBlocks says a padded prompt opens some block past the first head
			padsBlocks bool
		}{
			{"the whole conversation", suffixFixture, true},
			{"a run view", runView, false},
		} {
			t.Run(fmt.Sprintf("%s, padded=%t", fx.name, padded), func(t *testing.T) {
				t.Parallel()
				tr := warmed(fx.build())
				const width = 60
				// The full walk through the cache, which stores the widget widths a cold walk leaves
				// at -1, so every walk below is laid warm against it.
				full := tr.renderView(th, width, false, breadcrumbHint)
				sameRender(t, "the full walk", full, coldRender(tr, th, width, false))
				first := tr.paintRoot().first
				fromFirst := tr.paintView(th, width, false, breadcrumbHint, nil, first)
				sameRender(t, "the walk from the first head", fromFirst, full)
				if !slices.Equal(fromFirst.cells, full.cells) || !slices.Equal(fromFirst.pads, full.pads) ||
					!slices.Equal(fromFirst.padSeps, full.padSeps) || !slices.Equal(fromFirst.userBlocks, full.userBlocks) ||
					fromFirst.header != full.header {
					t.Error("the walk from the first head differs from the full walk off its lines and index")
				}

				separated, stoodIn := 0, 0
				for k, seg := range full.index {
					if seg.kind != segmentBlock || seg.head == first {
						continue
					}
					if seg.sep.count > 0 {
						separated++
					}
					if seg.rows.count > 0 && full.padSeps[seg.rows.start] >= 0 {
						stoodIn++
					}
					what := fmt.Sprintf("the walk from head %d", seg.head)
					got := tr.paintView(th, width, false, breadcrumbHint, nil, seg.head)
					sameSuffix(t, what, got, full, k)
				}
				if separated == 0 {
					t.Fatal("no block of the fixture had a separator above it to leave out")
				}
				if padded && fx.padsBlocks && stoodIn == 0 {
					t.Fatal("no block of the fixture opened on a half row standing in for its separator")
				}
			})
		}
	}
}

// sameSuffix fails unless got is full's suffix from the first row of full's index segment k, as
// [TestPaintWalkFromAHeadLaysTheFullWalksSuffix] states it.
func sameSuffix(t *testing.T, what string, got, full renderedTranscript, k int) {
	t.Helper()
	off := full.index[k].rows.start
	if !slices.Equal(got.lines, full.lines[off:]) {
		t.Fatalf("%s: lines differ from the full walk's suffix:\n got %q\nwant %q",
			what, strip(strings.Join(got.lines, "\n")), strip(strings.Join(full.lines[off:], "\n")))
	}
	if !slices.Equal(got.targets, full.targets[off:]) {
		t.Fatalf("%s: targets = %+v; want %+v", what, got.targets, full.targets[off:])
	}
	if !slices.Equal(got.cells, full.cells[off:]) {
		t.Fatalf("%s: cells = %v; want %v", what, got.cells, full.cells[off:])
	}
	if !slices.Equal(got.pads, full.pads[off:]) {
		t.Fatalf("%s: pads = %v; want %v", what, got.pads, full.pads[off:])
	}
	if len(got.padSeps) == 0 || got.padSeps[0] != -1 || !slices.Equal(got.padSeps[1:], full.padSeps[off+1:]) {
		t.Fatalf("%s: padSeps = %v; want -1 then %v", what, got.padSeps, full.padSeps[off+1:])
	}
	if got.header != (userBlock{}) {
		t.Errorf("%s: header = %+v; want none", what, got.header)
	}
	var users []userBlock
	for _, u := range full.userBlocks {
		if u.start >= off {
			users = append(users, userBlock{start: u.start - off, count: u.count})
		}
	}
	if !slices.Equal(got.userBlocks, users) {
		t.Errorf("%s: user blocks = %+v; want %+v", what, got.userBlocks, users)
	}
	want := slices.Clone(full.index[k:])
	for i := range want {
		want[i].sep.start -= off
		want[i].rows.start -= off
	}
	want[0].sep = userBlock{}
	if len(got.index) > 0 {
		want[0].joinFrom = got.index[0].joinFrom
	}
	indexPartitionsLines(t, what, got)
	if !slices.Equal(got.index, want) {
		t.Errorf("%s: the index differs from the full walk's suffix:\n got %+v\nwant %+v", what, got.index, want)
	}
}

// equalLines is the plain slice comparison the blink assertion needs (the house has no shared one).
func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A row is memoised by head ENTRY INDEX, and an entry has exactly one of those however the paint is
// rooted — so the root has to be in the key or a view opened on a child would be handed the railed
// paint the top level left behind at those very indices. Both directions are checked, because the
// hazard is symmetric: what a view memoises must not be served back to the conversation either.
func TestPaintCacheKeysOnTheRoot(t *testing.T) {
	t.Parallel()

	tr, root := rootedFixture()
	tr = warmed(tr)
	th := newTheme(scheme.Default())

	tr.renderView(th, 80, false, breadcrumbHint) // cold, filling the cache at the top level
	sameRender(t, "the top level served warm", tr.renderView(th, 80, false, breadcrumbHint), coldRender(tr, th, 80, false))

	misses := tr.paints.misses
	tr.setRoot(root)
	sameRender(t, "rooted at the child", tr.renderView(th, 80, false, breadcrumbHint), coldRender(tr, th, 80, false))
	if tr.paints.misses == misses {
		t.Error("the rooted paint drew nothing fresh; want the root in the key, not the top level's rows served back")
	}

	tr.setRoot(runRef{})
	sameRender(t, "back at the top level", tr.renderView(th, 80, false, breadcrumbHint), coldRender(tr, th, 80, false))
}

// ----------------------------------------------------------------------------
// One render of each open pane per frame (model.go, transcriptRows; panes.go, paneSpec.height)
// ----------------------------------------------------------------------------

// TestOverlayPanesRenderOncePerUpdateAndView pins the frame's pane-render budget: with each row of
// the pane table open, one non-pointer Update — an engine Event, a reasoning chunk, a keypress —
// plus the View that follows renders every pane at most once, and a pane still open after the
// Update exactly once (View's). A closed pane's render is asked too, by View's one walk of the
// table, and answers "" at once; it is counted like any other, which is why the ceiling is per row
// and not per open pane. The repaint tail of the Update ([Model.settle]) sizes the transcript clamp
// from the panes' height queries, which render nothing; before them it rendered every open pane
// through frameOverlays, and View and a second layout() rendered them again — the /thinking pane
// three times per reasoning chunk.
//
// It reads the process-wide counter (paneRenders), so it does not run in parallel: the tests that
// do are held until every serial one has finished.
func TestOverlayPanesRenderOncePerUpdateAndView(t *testing.T) {
	msgs := []struct {
		name string
		msg  tea.Msg
	}{
		{"a token event", eventMsg{Event: domain.TokenEvent{Text: "a streamed word "}}},
		{"a reasoning chunk", eventMsg{Event: reasoningAt(runRef{}, 90, "one more reasoning chunk")}},
		{"a keypress", keyDown()},
	}
	for _, fx := range paneFixtures() {
		for _, in := range msgs {
			t.Run(fx.name+"/"+in.name, func(t *testing.T) {
				m := fx.build(t)
				for p := range paneRenders {
					paneRenders[p].Store(0)
				}
				next := step(t, m, in.msg)
				next.View()
				for p := framePane(0); p < paneKinds; p++ {
					got := paneRenders[p].Load()
					if got > 1 {
						t.Errorf("the %s rendered %d times over one Update and its View, want at most once",
							paneSpecs[p].name, got)
					}
					if paneSpecs[p].open(next) && got != 1 {
						t.Errorf("the open %s rendered %d times over one Update and its View, want View's one",
							paneSpecs[p].name, got)
					}
				}
			})
		}
	}
}

// BenchmarkThinkingPaneUpdateAndView times what a reasoning chunk costs the frame with the
// /thinking pane open at its record cap: the Update that folds it (its repaint tail sizing the
// transcript clamp through the panes' height queries) and the View that draws the pane.
func BenchmarkThinkingPaneUpdateAndView(b *testing.B) {
	m := newModel(context.Background(), &fakeEngine{}, testOpts, nil)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m = next.(Model)
	line := strings.Repeat("reasoning word ", 20) + "\n"
	record := strings.Repeat(line, thinkingRecordCap/len(line)+1)
	for turn := range maxThinkingRecords {
		m.thinking.append(record, runRef{}, turn)
		m.thinking.commit(runRef{})
	}
	m.opts.UI.ShowScrollbar = true
	m.thinkingPane = reportPane{open: true, follow: true}
	m.layout()
	if m.renderReport(thinkingReport) == "" {
		b.Fatal("the frame seated no /thinking pane")
	}
	chunk := eventMsg{Event: reasoningAt(runRef{}, maxThinkingRecords, "another chunk ")}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		next, _ := m.Update(chunk)
		m = next.(Model)
		m.View()
	}
}

// ----------------------------------------------------------------------------
// Widget cells are measured once per painted block (render.go, reserveWidgetCells)
// ----------------------------------------------------------------------------

// widgetCellsFixture is a scrollback whose lines overrun the viewport in BYTES — styled rows, and
// answers filled to the column and ending in VS16 glyphs the widget counts two cells each — so
// every repaint before stored widths had to measure them, and some really are broken by the
// reserve.
func widgetCellsFixture(width int) *transcript {
	return widgetCellsFixtureEnding(width, vs16Warning+vs16Warning)
}

// widgetCellsFixtureEnding is [widgetCellsFixture] with each answer filled to the column by ending
// instead of the two VS16 glyphs: an ending the two measures agree about gives the same scrollback
// with nothing for the reserve to break.
func widgetCellsFixtureEnding(width int, ending string) *transcript {
	tr := &transcript{}
	for i := range 12 {
		tr.addUser(fmt.Sprintf("question %d — what does the fold do here?", i), nil)
		tr.commitAssistant(strings.Repeat("a", width-4)+ending, runRef{})
		readCall(tr, fmt.Sprintf("r%d", i), fmt.Sprintf("f%d.go", i), 1, 5, 0)
	}
	return tr
}

// baseReserve is the reserve as it measured before any block stored a width: the same paint with
// its stored cells dropped, so every line is measured where it stands.
func baseReserve(r renderedTranscript, limit int) renderedTranscript {
	r.cells = nil
	return r.reserveWidgetCells(limit)
}

// sameReserve fails when two reserved paints differ in a line, a target, a user-block span or the
// header.
func sameReserve(t *testing.T, what string, got, want renderedTranscript) {
	t.Helper()
	sameRender(t, what, got, want)
	if !slices.Equal(got.userBlocks, want.userBlocks) {
		t.Errorf("%s: userBlocks = %+v; want %+v", what, got.userBlocks, want.userBlocks)
	}
	if got.header != want.header {
		t.Errorf("%s: header = %+v; want %+v", what, got.header, want.header)
	}
}

// A repaint served from the cache measures none of its cached lines in the widget's measure: each
// block stored its lines' widths when it was painted — and broke the overrunning ones there, its
// cut rows carrying the columns the cut gave them — so the reserve reads them instead of
// re-measuring the scrollback every frame. A block that changes is measured again — its own lines,
// and nothing of the blocks around it. Not parallel: widgetMeasures is process-wide, and a
// neighbour's render would be counted as this one's.
func TestWidgetCellsAreMeasuredOncePerPaintedBlock(t *testing.T) {
	th := newTheme(scheme.Default())
	const width = 60
	limit := width + bodyRightGutter
	tr := warmed(widgetCellsFixture(width))
	paint := func() renderedTranscript { return tr.renderView(th, width, false, breadcrumbHint) }
	measured := func(f func()) int64 {
		before := widgetMeasures.Load()
		f()
		return widgetMeasures.Load() - before
	}
	// overWidth is the lines of a cold paint the painted block measures: those longer in bytes
	// than the width it was painted to (measuredCells).
	overWidth := func(lines []string) int {
		n := 0
		for _, ln := range lines {
			if len(ln) > width {
				n++
			}
		}
		return n
	}

	cold := coldRender(tr, th, width, false)
	if got := len(baseReserve(cold, limit).lines); got == len(cold.lines) {
		t.Fatal("setup: the reserve broke no line; the fixture does not exercise a break")
	}
	first := paint()
	overBytes := 0
	for i, ln := range first.lines {
		if len(ln) <= limit {
			continue
		}
		overBytes++
		if c := first.cells[i]; c < 0 || c > limit {
			t.Errorf("line %d (%q) overruns the limit in bytes and stores cells %d; "+
				"want a width in [0, %d], so no repaint measures it again", i, strip(ln), c, limit)
		}
	}
	if overBytes == 0 {
		t.Fatal("setup: no line overruns the limit in bytes; " +
			"the fixture measures nothing either way")
	}

	var repaint renderedTranscript
	if got := measured(func() { repaint = paint().reserveWidgetCells(limit) }); got != 0 {
		t.Errorf("an all-hit repaint measured %d lines; "+
			"want 0 (the %d byte-overrunning lines are stored)", got, overBytes)
	}
	sameReserve(t, "all-hit repaint", repaint, baseReserve(cold, limit))

	// One block more: only its lines are measured, once, when it is painted — the lines it was
	// painted with, before the stored break cut any of them.
	tr.commitAssistant(strings.Repeat("b", width-4)+vs16Warning+vs16Warning, runRef{})
	var grown renderedTranscript
	got := measured(func() { grown = paint() })
	coldGrown := coldRender(tr, th, width, false)
	want := overWidth(coldGrown.lines[len(cold.lines)+1:]) // past the separator the block opened with
	if want == 0 || int(got) != want {
		t.Errorf("painting one new block measured %d lines; want its own %d over-width lines",
			got, want)
	}
	if got := measured(func() { grown.reserveWidgetCells(limit) }); got != 0 {
		t.Errorf("the reserve over the grown paint measured %d lines; want 0", got)
	}
}

// A repaint asks each block it walks for its shape ONCE: resolveBlock answers the shape
// (toolBlockAt) at the walk's index and asks the fold of that answer, rather than re-deriving it
// for the size and the fold questions — which asked it up to three times more per umbrella and
// once more per group. It is counted per walked block, not per tool block: an ordinary entry
// asks the shape too, and answers that it is none. The fixture holds an umbrella of one
// same-label row, a LARGE umbrella of two rows, a two-member delegation group and a lone collapsed
// run, under auto-collapse, so every fold rule is asked. Not parallel: toolBlockAsks is
// process-wide, and a neighbour's render would be counted as this one's.
func TestBlockShapeIsAskedOncePerWalkedBlock(t *testing.T) {
	th := newTheme(scheme.Default())
	const width = 100
	tr := &transcript{toolsAutoCollapse: true, toolsFoldOver: 1}
	delegate := func(spawn string) {
		delegationCall(tr, "", spawn, "scout-"+spawn, "scout "+spawn, 0)
		for k := range 3 {
			delegatedRead(tr, spawn, fmt.Sprintf("%s-r%d", spawn, k), fmt.Sprintf("%s-%d.go", spawn, k), 1)
		}
	}
	tr.addUser("question", nil)
	delegate("a") // the group: two adjacent delegations
	delegate("b")
	tr.apply(domain.MessageEvent{Text: "answer"})
	readCall(tr, "u1", "x.go", 1, 5, 0) // a one-row umbrella: two same-label reads
	readCall(tr, "u2", "y.go", 1, 5, 0)
	tr.apply(domain.MessageEvent{Text: "more"})
	readCall(tr, "m1", "z.go", 1, 5, 0) // a large umbrella: a read row and a terminal row
	runCall(tr, "m2", "go test", "ok", 0)
	tr.apply(domain.MessageEvent{Text: "then"})
	delegate("c") // a lone collapsed run

	walked := paintWalk(t, tr)
	shapes := map[blockShape]int{}
	for _, b := range walked {
		shapes[b.shape]++
	}
	if shapes[shapeToolSuper] != 2 || shapes[shapeSubAgentGroup] < 2 {
		t.Fatalf("setup: the walk resolved %v; want two umbrellas and both delegation groups", shapes)
	}
	asked := func(f func()) int64 {
		before := toolBlockAsks.Load()
		f()
		return toolBlockAsks.Load() - before
	}
	paint := func() { tr.renderView(th, width, false, breadcrumbHint) }
	for _, step := range []struct {
		what   string
		before func()
	}{
		{"a cold paint", func() {}},
		{"an all-hit repaint", func() {}},
		{"a repaint after the shared fold flipped", func() { tr.setToolsOpen(!tr.toolsOpen) }},
	} {
		step.before()
		if got := asked(paint); got != int64(len(walked)) {
			t.Errorf("%s asked the shape %d times; want once per walked block, %d", step.what, got, len(walked))
		}
	}
}

// The stored widths change nothing the reserve decides: over wide and narrow viewports, and under
// either painter measure (WcWidth before a terminal answers mode 2027, GraphemeWidth after), the
// reserved lines, targets and spans equal what measuring every line of the cold paint where it stands
// produced — through a warm paint and the rooted run view alike.
func TestWidgetCellsReserveAsTheWidgetMeasures(t *testing.T) {
	t.Parallel()
	for _, method := range []struct {
		name   string
		method ansi.Method
	}{{"wcwidth", ansi.WcWidth}, {"grapheme", ansi.GraphemeWidth}} {
		for _, width := range []int{24, 60, 120} {
			t.Run(fmt.Sprintf("%s/%d", method.name, width), func(t *testing.T) {
				t.Parallel()
				th := newTheme(scheme.Default())
				th.measure = widthAuthority{method: method.method}
				// The one limit a paint at width is reserved at (transcriptWidth); a cached paint is
				// broken for it when stored (TestStoredPaintsArrivePreBroken).
				limit := width + bodyRightGutter
				tr := warmed(widgetCellsFixture(width))
				cold := coldRender(tr, th, width, false)
				tr.renderView(th, width, false, breadcrumbHint) // fill the cache
				warm := tr.renderView(th, width, false, breadcrumbHint)
				sameReserve(t, "warm", warm.reserveWidgetCells(limit), baseReserve(cold, limit))

				view, root := allHitRunViewFixture()
				view = warmed(view)
				view.setRoot(root)
				coldView := coldRender(view, th, width, false)
				view.renderView(th, width, false, breadcrumbHint)
				rooted := view.renderView(th, width, false, breadcrumbHint)
				sameReserve(t, "run view",
					rooted.reserveWidgetCells(limit), baseReserve(coldView, limit))
			})
		}
	}
}

// A cached block's overrunning lines are broken once, when its paint is stored: a warm paint holds
// no line wider than the viewport before the reserve runs, and reserved it lays down exactly the
// rows, marks, half rows and spans the cold paint reserved does. At transcriptWidth's floor, where
// the paint width does not say which viewport it is shown in, nothing is broken when stored and
// every limit still yields the cold path's lines.
func TestStoredPaintsArrivePreBroken(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		width  int
		limits []int
	}{
		{"narrow", 24, []int{24 + bodyRightGutter}},
		{"wide", 60, []int{60 + bodyRightGutter}},
		{"floor", 1, []int{1, 1 + bodyRightGutter}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := newTheme(scheme.Default())
			// the floor paints the narrow fixture: one filled to a single column holds no text
			tr := warmed(widgetCellsFixture(max(tc.width, 24)))
			cold := coldRender(tr, th, tc.width, false)
			tr.renderView(th, tc.width, false, breadcrumbHint) // fill the cache
			warm := tr.renderView(th, tc.width, false, breadcrumbHint)

			if limit := storedBreakLimit(tc.width); limit > 0 {
				if len(baseReserve(cold, limit).lines) == len(cold.lines) {
					t.Fatal("setup: the reserve broke no cold line; the fixture does not overrun")
				}
				for i, ln := range warm.lines {
					if w := ansi.StringWidth(ln); w > limit {
						t.Errorf("warm line %d (%q) is %d cells before the reserve; want at most %d",
							i, strip(ln), w, limit)
					}
				}
			}
			for _, limit := range tc.limits {
				got, want := warm.reserveWidgetCells(limit), cold.reserveWidgetCells(limit)
				what := fmt.Sprintf("limit %d", limit)
				sameReserve(t, what, got, want)
				if !slices.Equal(got.pads, want.pads) {
					t.Errorf("%s: pads = %v; want %v", what, got.pads, want.pads)
				}
				if !slices.Equal(got.padSeps, want.padSeps) {
					t.Errorf("%s: padSeps = %v; want %v", what, got.padSeps, want.padSeps)
				}
			}
		})
	}
}

// A measured paint stays measured through the two rebuilds a block can go through after it is
// drawn: railing re-measures every line it had a width for as the railed line, and retargeting —
// which keeps the lines — keeps the widths.
func TestWidgetCellsSurviveRailedAndRetargeted(t *testing.T) {
	t.Parallel()
	th := newTheme(scheme.Default())
	lines := []string{"short", strings.Repeat("x", 30) + vs16Warning}
	p := blockPaint{
		lines: lines, targets: make([]lineMark, len(lines)), cells: measuredCells(lines, 10),
	}
	if p.cells[0] != -1 || p.cells[1] != ansi.StringWidth(lines[1]) {
		t.Fatalf("setup: cells = %v; want [-1 %d]", p.cells, ansi.StringWidth(lines[1]))
	}

	railed := p.railed(th, 2)
	wantRailed := []int{-1, ansi.StringWidth(railed.lines[1])}
	if !slices.Equal(railed.cells, wantRailed) {
		t.Errorf("railed cells = %v; want %v", railed.cells, wantRailed)
	}
	if got := p.retargeted(targetTask).cells; !slices.Equal(got, p.cells) {
		t.Errorf("retargeted cells = %v; want %v", got, p.cells)
	}
	if got := (blockPaint{lines: lines}).railed(th, 2).cells; got != nil {
		t.Errorf("an unmeasured paint railed carries cells %v; want none", got)
	}

	// Joining keeps lines and cells in lockstep, whichever side was measured.
	var joined blockPaint
	joined.add([]string{"head"}, targetHeader)
	joined.join(p)
	joined.add([]string{"tail"}, targetNone)
	if len(joined.cells) != len(joined.lines) || joined.cells[0] != -1 ||
		joined.cells[2] != p.cells[1] || joined.cells[3] != -1 {
		t.Errorf("joined cells = %v over %d lines; want [-1 -1 %d -1]",
			joined.cells, len(joined.lines), p.cells[1])
	}
}

// BenchmarkReserveWidgetCellsAllHit is what the reserve costs a repaint served from the cache: the
// scrollback's stored widths read instead of every overrunning line measured again.
func BenchmarkReserveWidgetCellsAllHit(b *testing.B) {
	const width = 100
	benchmarkReserveAllHit(b, widgetCellsFixture(width), width)
}

// BenchmarkReserveWidgetCellsAllHitNoOverrun is the same repaint over a twin scrollback whose
// answers end in two ASCII cells instead of two VS16 glyphs: nothing in it overruns the viewport,
// so it is the cost the all-hit repaint of an overrunning scrollback is held to.
func BenchmarkReserveWidgetCellsAllHitNoOverrun(b *testing.B) {
	const width = 100
	benchmarkReserveAllHit(b, widgetCellsFixtureEnding(width, "!!"), width)
}

// benchmarkReserveAllHit times the all-hit repaint — renderView served wholly from the cache, then
// the reserve — over tr grown by forty plain answers.
func benchmarkReserveAllHit(b *testing.B, tr *transcript, width int) {
	b.Helper()
	th := newTheme(scheme.Default())
	tr = warmed(tr)
	for range 40 {
		tr.commitAssistant(strings.Repeat("word ", 60), runRef{})
	}
	tr.renderView(th, width, false, breadcrumbHint)
	b.ReportAllocs()
	for b.Loop() {
		tr.renderView(th, width, false, breadcrumbHint).reserveWidgetCells(width + bodyRightGutter)
	}
}

// ----------------------------------------------------------------------------
// The tail paint in the repaint (Model.refreshViewport, Model.completePaint)
// ----------------------------------------------------------------------------

// tailResize is the resize the cases below repaint on: a new width moves the frame key's layout, so
// the repaint cannot re-lay against the paint on screen and would walk the whole transcript cold.
var tailResize = tea.WindowSizeMsg{Width: 72, Height: 24}

// tailPaintModel is an 80x24 Model holding twelve prompts, each answered by twenty replies that wrap
// once, so a window's tail is a small fraction of the transcript; it is painted in full with the
// paint cache behind it, follows the tail, and has the tail-paint switch off.
func tailPaintModel(t *testing.T) Model {
	t.Helper()
	m := newTestModel(t)
	m.canTailPaint = false // the full paint is the fixture's reference: a case sets the switch itself
	m.transcript.reset()
	for turn := range 12 {
		m.transcript.addUser(fmt.Sprintf("question %d: what changed?", turn), nil)
		for i := range 20 {
			m.transcript.commitAssistant(
				fmt.Sprintf("turn %d reply %02d, at enough length to wrap once at the width painted here", turn, i),
				runRef{},
			)
		}
	}
	m.refreshViewport()
	if m.paintPartial || m.transcript.paints == nil {
		t.Fatalf("setup: partial = %t, cache = %v; want a full paint through the cache", m.paintPartial, m.transcript.paints)
	}
	return m
}

// coldTwin is m with no paint cache behind its transcript: every repaint it makes is the full,
// cache-less paint, the reference a partial frame is held to.
func coldTwin(m Model) Model {
	m.transcript.paints = nil
	return m
}

// A cold repaint that follows the tail lays the tail paint where the switch is set and every gate
// holds, and stashes it partial with an estimate of the rows above; each gate that fails keeps the
// full paint.
func TestPartialRepaintFollowsTheTailOnlyWhereItsGatesHold(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		arrange     func(m *Model)
		wantPartial bool
	}{
		{"every gate holds", func(m *Model) {}, true},
		{"the switch is off", func(m *Model) { m.canTailPaint = false }, false},
		{"no paint cache", func(m *Model) { m.transcript.paints = nil }, false},
		{"the view is detached", func(m *Model) { m.detached = true }, false},
		{"the navigation cursor is on", func(m *Model) { m.cursor.active = true }, false},
		{"a selection is active", func(m *Model) {
			m.transcriptSel = transcriptSel{active: true, anchor: contentCell{0, 0}, head: contentCell{0, 0}}
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := tailPaintModel(t)
			m.canTailPaint = true
			tc.arrange(&m)

			m = step(t, m, tailResize)

			if m.paintPartial != tc.wantPartial {
				t.Fatalf("partial = %t after the resize; want %t", m.paintPartial, tc.wantPartial)
			}
			full := fullRepaint(m)
			switch {
			case tc.wantPartial && (len(m.lines) >= len(full.lines) || m.paintUnlaidRows <= 0):
				t.Errorf("the partial paint holds %d of %d lines with %d rows estimated above; want fewer lines and a positive estimate",
					len(m.lines), len(full.lines), m.paintUnlaidRows)
			case !tc.wantPartial && m.paintUnlaidRows != 0:
				t.Errorf("a full paint carries an estimate of %d unlaid rows; want 0", m.paintUnlaidRows)
			}
		})
	}
}

// The incremental repaint never lays against a partial paint: its rows are the tail alone.
func TestRelayBaseRefusesAPartialPaint(t *testing.T) {
	t.Parallel()
	m := tailPaintModel(t)
	if _, ok := m.relayBase(); !ok {
		t.Fatal("setup: the full paint on screen is no relay base, so the refusal below proves nothing")
	}

	m = partialModel(t, m)

	if _, ok := m.relayBase(); ok {
		t.Error("a partial paint was handed out as a relay base")
	}
}

// A stream-only splice onto a partial paint stays partial, keeps the estimate of the rows above the
// tail, and lays the full paint's suffix.
func TestSpliceOnAPartialPaintKeepsTheEstimate(t *testing.T) {
	t.Parallel()
	m := tailPaintModel(t)
	m.canTailPaint = true
	m.transcript.apply(domain.TokenEvent{Text: "the last reply is "})
	m = partialModel(t, m)
	estimate := m.paintUnlaidRows
	walks := m.transcript.paints.walks
	m.transcript.apply(domain.TokenEvent{Text: "still streaming"})

	m.refreshViewport()

	if m.transcript.paints.walks != walks {
		t.Fatal("the pure append walked the transcript instead of splicing")
	}
	if !m.paintPartial || m.paintUnlaidRows != estimate {
		t.Errorf("after the splice partial = %t with %d rows estimated above; want partial with %d",
			m.paintPartial, m.paintUnlaidRows, estimate)
	}
	full := fullRepaint(m)
	if len(m.lines) > len(full.lines) || !slices.Equal(m.lines, full.lines[len(full.lines)-len(m.lines):]) {
		t.Error("the spliced partial paint is not the full paint's suffix")
	}
}

// completePaint lays the full paint over a partial one, serving the tail it already laid from the
// cache, and stashes exactly what a full repaint stashes.
func TestPaintCompletesAPartialPaint(t *testing.T) {
	t.Parallel()
	m := tailPaintModel(t)
	m.canTailPaint = true
	m = step(t, m, tailResize)
	if !m.paintPartial {
		t.Fatal("setup: the resize did not lay a partial paint")
	}
	tailBlocks := 0
	for _, seg := range m.paintIndex {
		if seg.kind == segmentBlock {
			tailBlocks++
		}
	}
	hits := m.transcript.paints.hits

	m.completePaint()

	if m.paintPartial || m.paintUnlaidRows != 0 || len(m.stickyPrompt.lines) != 0 {
		t.Errorf("after completePaint partial = %t, %d rows estimated, %d handed rows; want a full paint",
			m.paintPartial, m.paintUnlaidRows, len(m.stickyPrompt.lines))
	}
	sameAsFullRepaint(t, "completed paint", m)
	if got := m.transcript.paints.hits - hits; got < tailBlocks {
		t.Errorf("completing served %d blocks from the cache; want at least the %d the tail laid", got, tailBlocks)
	}
}

// ----------------------------------------------------------------------------
// The gestures that complete a partial paint (Model.completePaint)
// ----------------------------------------------------------------------------

// addGestureTurns appends twelve turns to tr, each a prompt, one terminal call and twenty replies
// that wrap once, so the transcript offers click targets and block-cursor stops all the way up and
// a window's tail is a small fraction of it.
func addGestureTurns(tr *transcript) {
	for turn := range 12 {
		tr.addUser(fmt.Sprintf("question %d: what changed?", turn), nil)
		id := fmt.Sprintf("g%d", turn)
		tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: id, Tool: "terminal",
			Arguments: []byte(`{"command":"go test ./..."}`)}})
		tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: id, Content: "ok\nPASS"}})
		for i := range 20 {
			tr.commitAssistant(
				fmt.Sprintf("turn %d reply %02d, at enough length to wrap once at the width painted here", turn, i),
				runRef{},
			)
		}
	}
}

// gesturePair is m twice: a cache-less twin holding its full paint, the reference a gesture is held
// to, and m itself with the tail paint of its own window stashed and the tail-paint switch set.
func gesturePair(t *testing.T, m Model) (partial, full Model) {
	t.Helper()
	m.canTailPaint = false // the full paint first: partialModel lays the tail paint itself
	m.refreshViewport()
	if m.paintPartial || m.detached {
		t.Fatalf("setup: partial = %t, detached = %t; want a full paint following the tail", m.paintPartial, m.detached)
	}
	full = coldTwin(m)
	full.refreshViewport()
	partial = partialModel(t, m)
	partial.canTailPaint = true
	return partial, full
}

// sameGestureOutcome fails unless got — the partial model after a gesture — completed its paint and
// came to rest exactly where want, the fully painted model after the same gesture, did: the same
// offset and follow policy, the same cursor and selection, and the same frame, scroll bar included.
func sameGestureOutcome(t *testing.T, what string, got, want Model) {
	t.Helper()
	if got.paintPartial {
		t.Fatalf("%s: the paint is still partial after the gesture", what)
	}
	if got.viewport.YOffset() != want.viewport.YOffset() || got.detached != want.detached {
		t.Errorf("%s: offset %d detached %t; want the full paint's offset %d detached %t",
			what, got.viewport.YOffset(), got.detached, want.viewport.YOffset(), want.detached)
	}
	if got.cursor != want.cursor {
		t.Errorf("%s: cursor %+v; want the full paint's %+v", what, got.cursor, want.cursor)
	}
	if got.transcriptSel != want.transcriptSel {
		t.Errorf("%s: selection %+v; want the full paint's %+v", what, got.transcriptSel, want.transcriptSel)
	}
	if g, w := plain(got.View()), plain(want.View()); g != w {
		t.Errorf("%s: the frame is\n%s\nwant the full paint's\n%s", what, g, w)
	}
}

// Every gesture that reads absolute rows or scrolls away from the tail completes a partial paint
// first, then behaves exactly as on a fully painted model.
func TestPartialPaintCompletesBeforeAGesture(t *testing.T) {
	t.Parallel()
	const x, y = 10, 5 // a transcript row of the 80x24 frame, clear of the sticky header
	steps := func(msgs ...tea.Msg) func(*testing.T, Model) Model {
		return func(t *testing.T, m Model) Model {
			for _, msg := range msgs {
				m = step(t, m, msg)
			}
			return m
		}
	}
	cases := []struct {
		name    string
		gesture func(*testing.T, Model) Model
	}{
		{"page up", steps(tea.KeyPressMsg{Code: tea.KeyPgUp})},
		{"a wheel notch up", steps(tea.MouseWheelMsg{X: x, Y: y, Button: tea.MouseWheelUp})},
		{"a press in the transcript", steps(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})},
		{"a click on a transcript row", steps(
			tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft},
			tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft},
		)},
		{"a drag to the top edge and one auto-scroll step", func(t *testing.T, m Model) Model {
			m = steps(
				tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft},
				tea.MouseMotionMsg{X: x, Y: 0, Button: tea.MouseLeft},
			)(t, m)
			if !m.dragScroll.running {
				t.Fatal("setup: the drag to the top edge started no auto-scroll")
			}
			return step(t, m, dragScrollTickMsg{gen: m.dragScroll.gen})
		}},
		{"navigation entry", steps(keyAltUp())},
		{"navigation entry and a step up", steps(keyAltUp(), keyUp())},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(t)
			m.transcript.reset()
			addGestureTurns(&m.transcript)
			partial, full := gesturePair(t, m)

			sameGestureOutcome(t, tc.name, tc.gesture(t, partial), tc.gesture(t, full))
		})
	}
}

// A panel jump reveals an entry the partial paint never laid exactly where it reveals it on a fully
// painted model: the park addresses a row of the full paint.
func TestPartialPaintCompletesBeforeARevealEntry(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.transcript.reset()
	addGestureTurns(&m.transcript)
	partial, full := gesturePair(t, m)
	first := slices.IndexFunc(full.lineTargets, func(lt lineTarget) bool { return lt.kind != targetNone })
	if first < 0 {
		t.Fatal("setup: the full paint marks no click surface to reveal")
	}
	index := full.lineTargets[first].entry
	if slices.ContainsFunc(partial.lineTargets, func(lt lineTarget) bool {
		return lt.kind != targetNone && lt.entry == index
	}) {
		t.Fatalf("setup: the partial paint already lays entry %d, so the reveal proves nothing", index)
	}

	partial.revealEntry(index)
	full.revealEntry(index)

	sameGestureOutcome(t, "the reveal", partial, full)
}

// Bare /panel's overlay keeps ←'s return place as a row of the full paint, and ← lands on it as it
// does on a fully painted model.
func TestPartialPaintCompletesBeforeThePanelOverlay(t *testing.T) {
	t.Parallel()
	m := overlayModel(t, domain.SidePanelShowAuto, 100, domain.SidePanelWidth{}, panelStopEvents(t)...)
	addGestureTurns(&m.transcript)
	partial, full := gesturePair(t, m)

	partial, full = partial.openPanelOverlay(), full.openPanelOverlay()
	if !full.cursor.inPanel() || !full.panelOverlaid() {
		t.Fatal("setup: bare /panel does not open the overlay")
	}
	sameGestureOutcome(t, "the overlay", partial, full)

	sameGestureOutcome(t, "← out of the overlay", step(t, partial, keyLeft()), step(t, full, keyLeft()))
}

// A hover reads the partial paint as it stands — the pointer shape answers from the rows it laid
// and the prompt it handed the sticky header — and never completes it.
func TestPartialPaintSurvivesAHover(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.transcript.reset()
	addGestureTurns(&m.transcript)
	partial, _ := gesturePair(t, m)

	for _, y := range []int{0, 5, partial.transcriptRows() - 1} {
		partial = step(t, partial, tea.MouseMotionMsg{X: 10, Y: y, Button: tea.MouseNone})
	}

	if !partial.paintPartial {
		t.Error("a hover completed the partial paint")
	}
}
