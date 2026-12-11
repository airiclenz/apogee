package tui

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/schedule"
	"github.com/airiclenz/apogee/internal/scheme"
)

// ----------------------------------------------------------------------------
// Grouped same-label tool calls (tool-call layout item 4)
// ----------------------------------------------------------------------------

// readCall folds a read_file call and its result into tr, so a grouping test reads as the
// batch of reads it is meant to render. The result carries BOTH halves the real tool reports:
// the "showing lines from-to" prose the model reads, and the domain.ReadSpan the view renders
// its branch line from.
func readCall(tr *transcript, id, path string, from, to, depth int) {
	base := domain.EventBase{Depth: depth}
	tr.apply(domain.ToolCallEvent{
		EventBase: base,
		Call:      domain.ToolCall{ID: id, Tool: "read_file", Arguments: []byte(`{"path":"` + path + `"}`)},
	})
	tr.apply(domain.ToolResultEvent{
		EventBase: base,
		Result: domain.ToolResult{
			CallID: id,
			Content: "[File: " + path + ", " + strconv.Itoa(to) + " lines total, showing lines " +
				strconv.Itoa(from) + "-" + strconv.Itoa(to) + "]\n…",
			Summary: domain.ReadSpan{Start: from, End: to, Total: to},
		},
	})
}

// groupMemberLine composes a collapsed member row the way the painter lays it out: the row's own
// text, then the ▶ flush against the block's right edge.
func groupMemberLine(text string) string { return leaderEdgeRow(text, defaultGlyphs.collapsed) }

// leaderEdgeRow is that arithmetic for the indicator a LEADER row carries (leaderRow, render.go) —
// the ▶ of a collapsed one, the ▼ an open one wears on its first row. The field between the outcome
// slot and the mark is the constant groupIndicatorGap rather than a pad measured against the width,
// because a leader row fills its room exactly by construction: the dots take up whatever the target
// and the outcome leave, so nothing but the reserved field can stand at the end of one. A golden
// line then reads as the text it carries and stays true at any width.
func leaderEdgeRow(text, mark string) string {
	return text + strings.Repeat(" ", groupIndicatorGap) + mark
}

// umbrellaHeaderRow is the umbrella's header line as a collapsed-leader golden reads it: the star,
// the umbrella's Group summary ("Read 3 files, ran 4 commands"), the leader's one dot, and the fold's
// mark at the block's edge (umbrellaHeader). One definition, so a golden that moves because the
// header's shape moved fails everywhere at once.
func umbrellaHeaderRow(summary, mark string) string {
	return leaderEdgeRow("✦ "+summary+" ⋯", mark)
}

// blinkedUmbrellaHeaderRow is that line at a live umbrella's blinked-out phase: the star's cell
// blank and its column held (blockState.star), the rest of the row exactly as it was.
func blinkedUmbrellaHeaderRow(summary, mark string) string {
	return leaderEdgeRow("  "+summary+" ⋯", mark)
}

// memberEdgeRow is the same arithmetic for a mark that is NOT on a leader row and so must be padded
// out to the edge by hand — today the see-less marker closing an open member. One definition of
// "flush against the block's right edge", so a golden that moves because the edge moved fails
// everywhere at once instead of in one place.
func memberEdgeRow(t *testing.T, text, mark string, width int) string {
	t.Helper()
	th := newTheme(scheme.Default())
	pad := width - th.measure.Width(text) - th.measure.Width(mark)
	if pad < 0 {
		t.Fatalf("member row %q plus %q does not fit width %d", text, mark, width)
	}
	return text + strings.Repeat(" ", pad) + mark
}

// seeLessFooterLine is the row an expanded SINGLE block closes its body with, as a golden reads it:
// nothing but the see-less marker, flush against the block's right edge (seeLessFooter, render.go).
// It goes through memberEdgeRow so the two see-less rows in the transcript — the open member's, under
// its gutter, and this one — are held to one definition of that edge.
func seeLessFooterLine(t *testing.T, width int) string {
	t.Helper()
	return memberEdgeRow(t, "", promptSeeLess, width)
}

// ----------------------------------------------------------------------------
// The firing block: the tool block's shape under a static ⟳ (layout.md, "The firing block")
// ----------------------------------------------------------------------------

// firingBlock folds one Schedule's whole Firing into a fresh transcript — announced by its
// EventFired, closed by the Event that ends the run — so what these tests paint is the block the
// surface's own fold builds (schedule.go) rather than a hand-dressed view.
func firingBlock(answer string) *transcript {
	tr := &transcript{}
	tr.addFiring(schedule.Event{
		Kind: schedule.EventFired, ScheduleID: "sch-1", ScheduleName: "nightly tidy",
		Prompt: "check the log",
	})
	tr.enrichFiring(schedule.Event{
		Kind: schedule.EventCompleted, ScheduleID: "sch-1", ScheduleName: "nightly tidy",
		Elapsed: 4 * time.Second,
		Outcome: schedule.Outcome{
			RecordID: "s1", Title: "nightly tidy — 14:05", FinalText: answer, Turns: 2,
		},
	})
	return tr
}

// The two states a Firing's reader cares about, in the shape layout.md gives them: collapsed, the
// block is its header and its branch, that branch's slot counting everything beneath it —
// what rode the BRANCH still shows, which is the whole point of following the outcome's two-halves
// grammar — and expanded, the block shows the answer whole with the prompt, the stats and the record
// pointer beneath it. It is one transcript toggled rather than two fixtures, because that is the
// claim: nothing about the entry changes but the flag the painter reads.
func TestFiringBlockCollapsesToItsRemainderCount(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                        string
		answer                      string
		wantCollapsed, wantExpanded []string
	}{
		{
			name:   "a multi-line answer leads the body",
			answer: "found 3 stale entries\nremoved them",
			wantCollapsed: []string{
				"⟳ Schedule",
				groupMemberLine("  ┕ nightly tidy ⋯ +5 more lines"),
			},
			wantExpanded: []string{
				"⟳ Schedule",
				leaderEdgeRow("  ┕ nightly tidy ⋯", glyphExpanded),
				"    found 3 stale entries",
				"    removed them",
				"    prompt: check the log",
				"    2 turns · 4s",
				`    saved as "nightly tidy — 14:05" — find it in /sessions`,
			},
		},
		{
			name:   "a one-line answer fills the outcome slot on the Schedule's row",
			answer: "the log is clean",
			wantCollapsed: []string{
				"⟳ Schedule",
				groupMemberLine("  ┕ nightly tidy ⋯ the log is clean · +3 more lines"),
			},
			wantExpanded: []string{
				"⟳ Schedule",
				leaderEdgeRow("  ┕ nightly tidy ⋯ the log is clean", glyphExpanded),
				"    prompt: check the log",
				"    2 turns · 4s",
				`    saved as "nightly tidy — 14:05" — find it in /sessions`,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			tr := firingBlock(tc.answer)

			if got, want := renderPlain(tr, 80), strings.Join(tc.wantCollapsed, "\n"); got != want {
				t.Errorf("default paint mismatch (collapsed is the default):\n--- got ---\n%s\n--- want ---\n%s", got, want)
			}
			if !tr.toggleExpanded(0) {
				t.Fatal("toggleExpanded(0) = false; want the firing block toggled")
			}
			// A Firing is painted by the tool block's own renderer, so its open body closes with the
			// same see-less footer (seeLessFooter, render.go).
			wantExpanded := append(append([]string(nil), tc.wantExpanded...), seeLessFooterLine(t, 80))
			if got, want := renderPlain(tr, 80), strings.Join(wantExpanded, "\n"); got != want {
				t.Errorf("expanded paint mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
			}
		})
	}
}

// The ⟳ is STATIC (layout.md, "The firing block"): the spinner belongs to the worker driving this
// session's Exchange and the session is idle while a Firing runs, so the header paints the same at
// both blink phases — most of all while the Firing is still going, which is the one frame a star
// would have blinked in.
func TestFiringBlockHeaderNeverBlinks(t *testing.T) {
	t.Parallel()

	open := &transcript{}
	open.addFiring(schedule.Event{
		Kind: schedule.EventFired, ScheduleID: "sch-1", ScheduleName: "nightly tidy", Prompt: "check the log",
	})
	for _, tc := range []struct {
		name string
		tr   *transcript
		want string
	}{
		// The state indicator is orthogonal to the star and follows the ordinary toggle-target
		// rule: a collapsed block paints no body line at all, so the running Firing's one-line
		// prompt is as much hidden as the returned one's whole record and both wear the ▶ a click
		// acts on.
		{"a Firing still running", open, "⟳ Schedule"},
		{"a Firing that returned", firingBlock("the log is clean"), "⟳ Schedule"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := headerStar(t, tc.tr, false); got != tc.want {
				t.Errorf("header at the settled phase = %q, want %q", got, tc.want)
			}
			if got := headerStar(t, tc.tr, true); got != tc.want {
				t.Errorf("header at the flipped phase = %q, want %q", got, tc.want)
			}
		})
	}
}

// The block borrows the tool block's SHAPE and none of its meaning (ADR 0033), so neither derivation
// that folds entries into a bigger block may admit it: a Firing between two reads breaks their group
// instead of joining it, and no sub-agent span opens behind one. Both are pinned with a block
// DRESSED as exactly what each rule looks for — the reads' own label in the groupable shape, the
// sub-agent tool name over deeper entries — so a rule that stopped checking the entry kind fails
// here rather than quietly regrouping the transcript.
func TestFiringBlockJoinsNoToolGrouping(t *testing.T) {
	t.Parallel()

	fired := schedule.Event{
		Kind: schedule.EventFired, ScheduleID: "sch-1", ScheduleName: "nightly tidy", Prompt: "check the log",
	}

	t.Run("it breaks a run of same-label calls", func(t *testing.T) {
		t.Parallel()

		tr := &transcript{}
		readCall(tr, "c1", "main.go", 1, 154, 0)
		tr.addFiring(fired)
		readCall(tr, "c2", "util.go", 1, 42, 0)
		tr.entries[1].tool.Label = tr.entries[0].tool.Label
		tr.entries[1].tool.Details = toolBody{}

		if run := sameLabelRun(tr.entries, 0); run != 1 {
			t.Errorf("sameLabelRun over the first read = %d calls, want 1 — a Firing breaks the run", run)
		}
		if run := sameLabelRun(tr.entries, 1); run != 0 {
			t.Errorf("sameLabelRun at the firing block = %d calls, want 0 — it heads no group of its own", run)
		}
	})

	t.Run("it opens no sub-agent span", func(t *testing.T) {
		t.Parallel()

		tr := &transcript{}
		tr.addFiring(fired)
		tr.entries[0].tool.name = subAgentToolName
		readCall(tr, "c1", "a.go", 1, 5, 1)

		if got := subAgentSpan(tr.entries, 0); got != 0 {
			t.Errorf("subAgentSpan at the firing block = %d, want 0 — no run hides behind a Firing", got)
		}
	})
}

// ----------------------------------------------------------------------------
// The whole-transcript layout golden (tool-call layout item 5)
// ----------------------------------------------------------------------------

// TestTranscriptLayoutGolden pins the whole rendered scrollback of one realistic mixed session —
// a user prompt, narration the model padded with a trailing "\n\n", a batch of reads, a Terminal
// call whose output hangs beneath its command, a diff whose "+2 −2" fills the outcome slot over a
// coloured body, two edits showing the lines they change beneath their own reports, a write showing
// the lines it writes beneath the "3 lines" its own slot states, an
// unregistered (MCP) tool that joins the run like any other call, an
// approval note, and a sub-agent read — as an exact line sequence, blank lines included. It is the
// backstop across the layout changes rather than a test of any one of them: the blank-line hygiene
// shows as the single separator row between every block — empty at the top level, the │ rail
// gutter inside the sub-agent run — and the bracketless bold-gold label as the header text.
//
// The nine calls in a row are ONE block now, the umbrella of docs/layout/tool-layout.md: six type
// rows in time order under its Group summary, "✦ Read 3 files, ran 1 command and 3 more +1 −1" — the
// whole phrase list no longer fits the row at 80 columns, so the summary keeps its first two
// phrases and the diffstat (buildGroupSummary's fallback) — each type row counting its run where the run holds more than one call ("Read (3)", "Replace (2)") and
// aggregating it in the outcome slot — the reads' 570 lines summed, the Replace run blank because
// a diffstat and a change count do not add up. The golden
// carries all three of the canon sketch's states at once: the rows collapsed, the Terminal row open
// to the call behind it under a │ gutter, and that call open to its output under a second one,
// closed by the see-less footer. The mcp_search call is the run's last type row: an unregistered
// tool is targeted by its first string argument (unregisteredTarget), so it leads a member row like
// any other call, and the approval note after it is what ends the run.
//
// The uniform shape shows as the fact that every header here — umbrella, standalone, railed — is a
// label and nothing else, with the target always leading its own branch row, the summary standing in
// the outcome slot flush against that row's right edge behind a leader, and the body beneath. The
// ▶/▼ at the right edge of every row that hides something — the umbrella's own header among them,
// at the end of its leader — and its absence
// everywhere else is the affordance rule in the same picture: exactly the rows here that hide
// something say so. A regression in any of them changes this golden, and the golden doubles as the
// living example of what the canon spec sketches.
func TestTranscriptLayoutGolden(t *testing.T) {
	t.Parallel()

	tr := &transcript{}
	tr.addUser("read the docs, then run the tests", nil)
	tr.apply(domain.TokenEvent{Text: "Reading the docs first."})
	tr.apply(domain.TokenEvent{Text: "\n\n"}) // the model's own padding: trimmed at commit
	readCall(tr, "c1", "README.md", 1, 154, 0)
	readCall(tr, "c2", "TODO.md", 1, 408, 0)
	readCall(tr, "c3", "ISSUES.md", 1, 8, 0)
	tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: "c4", Tool: "terminal", Arguments: []byte(`{"command":"go test ./..."}`)}})
	tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{
		CallID:  "c4",
		Content: "ok   apogee/internal/tui     0.412s\nok   apogee/internal/agent   1.203s\nPASS\n",
	}})
	tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: "c5", Tool: "view_diff", Arguments: []byte(`{"path":"main.go"}`)}})
	tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{
		CallID:  "c5",
		Content: "  func main() {\n-     fmt.Println(\"old\")\n-     return\n+     fmt.Println(\"new\")\n+     os.Exit(0)\n  }",
		Summary: domain.DiffStat{Added: 2, Removed: 2},
	}})
	tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: "c6", Tool: "single_find_and_replace",
		Arguments: []byte(`{"path":"main.go","oldText":"fmt.Println(\"old\")","newText":"fmt.Println(\"new\")"}`)}})
	tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "c6", Content: "replaced text in main.go"}})
	tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: "c7", Tool: "multi_find_and_replace",
		Arguments: []byte(`{"path":"main.go","replacements":[{"oldText":"return","newText":"os.Exit(0)"}]}`)}})
	tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "c7", Content: "applied 1 replacement to main.go"}})
	tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: "c8", Tool: "write_file",
		Arguments: []byte(`{"path":"notes.md","content":"# Notes\n\nrewrote main.go\n"}`)}})
	tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "c8",
		Content: "wrote 25 bytes to notes.md", Summary: domain.EditRegions{Regions: []domain.EditRegion{
			{BeforeStart: 1, AfterStart: 1, Inserted: []string{"# Notes", "", "rewrote main.go"}}}}}})
	tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: "c9", Tool: "mcp_search",
		Arguments: []byte(`{"query":"collapse","limit":20}`)}})
	tr.apply(domain.ApprovalEvent{Phase: domain.ApprovalDecided, Request: domain.ApprovalRequest{Tool: "terminal"}, Decision: domain.ApprovalAllow})
	readCall(tr, "c10", "main.go", 1, 154, 1)
	// The Terminal run is opened to its member and the member to its body, so the golden carries all
	// three of the canon sketch's states at once: the umbrella collapsed to its type rows, one row
	// open to the calls behind it, and one of those open to its output.
	if !tr.setTypeExpanded(5, true) || !tr.setExpanded(5, true) {
		t.Fatal("entries[5] is not the Terminal run's head — the fixture's indexing is wrong")
	}

	want := strings.Join([]string{
		strings.Repeat(glyphPadAbove, 80),
		"❯ read the docs, then run the tests",
		strings.Repeat(glyphPadBelow, 80), // the prompt's ▀ half row stands in for the separator
		"✦ Reading the docs first.",
		"",
		umbrellaHeaderRow("Read 3 files, ran 1 command and 3 more +1 −1", glyphExpanded),
		groupMemberLine("  ┝ Read (3) ⋯ 570 lines"),
		leaderEdgeRow("  ┝ Terminal ⋯ exit 0", glyphExpanded),
		leaderEdgeRow("  │ ┕ go test ./... ⋯ exit 0", glyphExpanded),
		"  │ │ ok   apogee/internal/tui     0.412s",
		"  │ │ ok   apogee/internal/agent   1.203s",
		"  │ │ PASS",
		memberEdgeRow(t, "  │ │", promptSeeLess, 80),
		groupMemberLine("  ┝ Diff Preview ⋯ +2 −2"),
		groupMemberLine("  ┝ Replace (2) ⋯"),
		groupMemberLine("  ┝ Write ⋯ 3 lines"),
		groupMemberLine("  ┕ mcp_search ⋯"),
		"",
		"· approval allow: terminal",
		"",
		"│ " + umbrellaHeaderRow("Read 1 file", glyphExpanded),
		"│ ✦ Read",
		"│   ┕ main.go ⋯ 154 lines",
	}, "\n")
	if got := renderPlain(tr, 80); got != want {
		t.Errorf("transcript layout mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
}

// ----------------------------------------------------------------------------
// The streaming preview's tail bound (previewTailLines)
// ----------------------------------------------------------------------------

// streamingPreview is a transcript holding text as its in-flight buffer and nothing else — what a
// repaint sees mid-reply, and the one block a render can never serve from the paint cache
// (paintcache.go keys by entry index, and the live buffer is not an entry).
func streamingPreview(text string) *transcript {
	tr := &transcript{}
	tr.apply(domain.TokenEvent{Text: text})
	return tr
}

// numberedLines is n raw lines each naming its own index, so a paint can be asked which of them it
// kept. The index is zero-padded to a fixed width on purpose: every raw line is then exactly as
// wide as every other, so two buffers of the same LINE count wrap to the same ROW count and a row
// count is a statement about the bound rather than about digits.
func numberedLines(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("line ")
		b.WriteString(strconv.Itoa(100000 + i)[1:])
		b.WriteString("\n")
	}
	return b.String()
}

// A buffer far longer than the bound paints its LAST lines and none of its first: the preview is
// the tail of the reply, which is the only part of it the viewport can show.
func TestPreviewPaintsOnlyItsTail(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	const lines = previewTailLines * 4
	tr := streamingPreview(numberedLines(lines))

	painted := strip(strings.Join(tr.renderLines(th, 80), "\n"))
	for _, want := range []string{"line 01023", "line 00768"} { // the last line, and the first kept one
		if !strings.Contains(painted, want) {
			t.Errorf("preview of %d raw lines dropped %q — the tail is what is on screen:\n%s", lines, want, painted)
		}
	}
	for _, absent := range []string{"line 00000", "line 00767"} { // the buffer's first, and the last cut one
		if strings.Contains(painted, absent) {
			t.Errorf("preview of %d raw lines still paints %q — the whole buffer is being rendered:\n%s", lines, absent, painted)
		}
	}
}

// The bound stated as behaviour: a 10,000-line buffer costs the same paint as a buffer one line
// over the bound. What a repaint pays is a function of the screen, not of the reply's length —
// which is what removes the O(N²) term over a streaming turn.
func TestPreviewRowCountIsBounded(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	huge := streamingPreview(numberedLines(10000)).renderLines(th, 80)
	justOver := streamingPreview(numberedLines(previewTailLines+1)).renderLines(th, 80)

	if len(huge) != len(justOver) {
		t.Errorf("preview of 10,000 raw lines paints %d rows and of %d raw lines %d rows — the render is not bounded",
			len(huge), previewTailLines+1, len(justOver))
	}
}

// A buffer under the bound — every reply anyone actually reads — paints byte-identically to what
// it painted before the bound existed: the whole buffer, trailing blank lines held back.
func TestPreviewUnderTheBoundIsUnchanged(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	const text = "# Heading\n\nsome prose that is long enough to wrap once at this width, and then some.\n\n- a\n- b\n\n\n"

	if got, want := previewTail(text), trimTrailingBlankLines(text); got != want {
		t.Errorf("previewTail cut a sub-bound buffer:\n--- got ---\n%q\n--- want ---\n%q", got, want)
	}
	want := renderEntryLines(th, paintInput{kind: entryAssistant, text: trimTrailingBlankLines(text)}, 80, false).lines
	if got := streamingPreview(text).renderLines(th, 80); !slices.Equal(got, want) {
		t.Errorf("preview frame changed for a sub-bound buffer:\n--- got ---\n%s\n--- want ---\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// An empty buffer still renders its lone marker line, so the human sees that streaming has begun
// (the contract paintPreview has always carried).
func TestPreviewOfAnEmptyBufferKeepsItsMarker(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	tr := &transcript{streaming: true}

	got := tr.renderLines(th, 80)
	want := renderEntryLines(th, paintInput{kind: entryAssistant}, 80, false).lines
	if !slices.Equal(got, want) || len(got) != 1 {
		t.Errorf("empty preview paints %d line(s) %q, want the lone marker %q", len(got), got, want)
	}
}

// previewTail's own edges, which the frame tests cover only indirectly: a buffer that is nothing
// but blank lines, one with no newline at all, and the trailing-blank trim landing exactly on the
// bound. None may panic, and none may return more than the bound.
func TestPreviewTailEdges(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"all blank", "\n\n  \n\n", ""},
		{"no newline at all", "one long unbroken line", "one long unbroken line"},
		{"trailing blanks only", "a\nb\n\n\n", "a\nb"},
		{"leading blank kept", "\na", "\na"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := previewTail(c.in); got != c.want {
				t.Errorf("previewTail(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}

	// Over the bound, the count is the bound exactly — trailing blank lines are held back BEFORE
	// the tail is taken, so they never spend lines the reader would otherwise see.
	over := numberedLines(previewTailLines+50) + "\n\n\n"
	if got := strings.Count(previewTail(over), "\n") + 1; got != previewTailLines {
		t.Errorf("previewTail kept %d raw lines, want the bound %d", got, previewTailLines)
	}
}

// previewMarkdown is a streamed reply's opening: a heading, a paragraph, a fenced block, a list and
// a table, so the preview's markdown cuts into several segments ([markdownSegments]) of styled rows.
const previewMarkdown = "## Step 7\n\nThe fold turns each `domain.Event` into a transcript entry.\n\n" +
	"```go\nfunc paint() {}\n```\n\n- a list item\n- a **bold** item\n\n" +
	"| name | value |\n|---|---|\n| depth | 1 |\n\nThat keeps"

// A token that only extends the preview's last line draws one markdown segment and serves every
// other from the paint cache's segment memo (segmentMemo), the memo drops the segment no paint uses
// any more — the last line as it stood — and the paint is the cold one.
func TestPreviewDrawsOnlyTheSegmentATokenMoved(t *testing.T) {
	t.Parallel()
	th := newTheme(scheme.Default())
	tr := warmed(streamingPreview(previewMarkdown))
	tr.renderView(th, 80, false, breadcrumbHint)
	memo := tr.paints.previewSegments()
	drawn, served, kept := memo.drawn, memo.served, len(memo.rows)

	tr.apply(domain.TokenEvent{Text: " a repaint cheap."})
	got := tr.renderView(th, 80, false, breadcrumbHint)

	if n := memo.drawn - drawn; n != 1 {
		t.Errorf("the token drew %d segments; want only the last line's one", n)
	}
	if n := memo.served - served; n < 4 {
		t.Errorf("the token served %d segments from the memo; want every segment above the last line", n)
	}
	if len(memo.rows) != kept {
		t.Errorf("the memo keeps %d segments, %d before the token; want the last line's old segment dropped as its new one is drawn",
			len(memo.rows), kept)
	}
	sameRender(t, "after the token", got, coldRender(tr, th, 80, false))
}

// ----------------------------------------------------------------------------
// A transcript rooted at ONE run — the run view's paint (ADR 0063)
// ----------------------------------------------------------------------------

// delegationCall folds the sub_agent call that opens a NAMED run, stamped with the run it is being
// made from: callID is the id the child's own events will carry, parent the run the call itself
// belongs to ("" for the human's own conversation). Both halves matter to a rooted paint — the id
// is what the root is named by, and the parent is the link the breadcrumb climbs.
func delegationCall(tr *transcript, parent, callID, name, task string, depth int) {
	args := `{"task":"` + task + `","name":"` + name + `"}`
	tr.apply(domain.ToolCallEvent{
		EventBase: domain.EventBase{Depth: depth, CallID: parent},
		Call:      domain.ToolCall{ID: callID, Tool: "sub_agent", Arguments: []byte(args)},
	})
}

// delegatedRead folds one read_file call and its result as the work OF a run: the EventBase carries
// both halves of the run identity (ADR 0039), which is what the rooted paint reads to tell one
// child's entries from its sibling's.
func delegatedRead(tr *transcript, spawn, callID, path string, depth int) {
	base := domain.EventBase{Depth: depth, CallID: spawn}
	tr.apply(domain.ToolCallEvent{
		EventBase: base,
		Call:      domain.ToolCall{ID: callID, Tool: "read_file", Arguments: []byte(`{"path":"` + path + `"}`)},
	})
	tr.apply(domain.ToolResultEvent{
		EventBase: base,
		Result: domain.ToolResult{
			CallID:  callID,
			Content: "[File: " + path + ", 5 lines total, showing lines 1-5]\n…",
			Summary: domain.ReadSpan{Start: 1, End: 5, Total: 5},
		},
	})
}

// rootedFixture is one conversation with two live delegations in it: the human's prompt, a running
// "repo-scout" that has read a file and delegated onwards to "deep-dive", and a sibling "sweeper"
// beside it. It is the shape every question about a rooted paint needs — a parent above, a sibling
// beside, a nested run within — and the run it returns the ref of is the one a view opens on.
func rootedFixture() (*transcript, runRef) {
	tr := &transcript{}
	tr.addUser("what changed?", nil)
	delegationCall(tr, "", "s1", "repo-scout", "scout the repo", 0)
	delegatedRead(tr, "s1", "r1", "a.go", 1)
	delegationCall(tr, "s1", "s2", "deep-dive", "read the tests", 1)
	delegatedRead(tr, "s2", "r2", "b.go", 2)
	delegationCall(tr, "", "s3", "sweeper", "sweep the docs", 0)
	delegatedRead(tr, "s3", "r3", "c.go", 1)
	return tr, runRef{depth: 1, spawn: "s1"}
}

// A rooted paint IS the run view: the child's own entries, painted as if that child were the whole
// conversation. It opens with the prompt the child was handed, its work stands at the top level with
// no rail to say otherwise, its live tail follows, and everything else in the transcript — the
// human's prompt above it, the sibling delegation beside it, the nested run's own span — is not
// there at all.
func TestRootedPaintShowsOneRunAndNothingElse(t *testing.T) {
	t.Parallel()

	tr, root := rootedFixture()
	tr.apply(domain.TokenEvent{EventBase: domain.EventBase{Depth: 1, CallID: "s1"}, Text: "still looking"})
	tr.setRoot(root)
	got := renderPlain(tr, 80)

	for _, want := range []string{
		"← main › repo-scout", // the head became the header
		"scout the repo",      // the prompt the run was handed, as its first user row
		"a.go",                // its own work
		"deep-dive",           // the run it opened, as a row
		"still looking",       // its live tail
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the rooted paint does not show %q:\n%s", want, got)
		}
	}
	for _, absent := range []string{
		"what changed?", // the parent's prompt
		"sweeper",       // a sibling delegation
		"c.go",          // that sibling's work
		"b.go",          // the nested run's span, which its collapsed row elides
		glyphSubRail,    // every row of the view stands at the top level
	} {
		if strings.Contains(got, absent) {
			t.Errorf("the rooted paint shows %q, which belongs to another run:\n%s", absent, got)
		}
	}
}

// The breadcrumb is the ONLY sticky header inside a view. The child's task row is a user block by
// paint and not by accounting: it never freezes at the top of the viewport, because the thing a
// reader needs frozen in a run view is the way back out.
func TestRootedPaintRegistersNoUserBlock(t *testing.T) {
	t.Parallel()

	tr, root := rootedFixture()
	tr.setRoot(root)
	view := tr.renderView(newTheme(scheme.Default()), 80, false, breadcrumbHint)

	if len(view.userBlocks) != 0 {
		t.Errorf("the rooted paint registered %d user blocks, want none: %+v", len(view.userBlocks), view.userBlocks)
	}
	if want := (userBlock{start: 0, count: 4}); view.header != want {
		t.Errorf("the rooted paint's header span = %+v, want %+v", view.header, want)
	}
	for line := range breadcrumbBandRows {
		if view.targets[line].kind != targetBreadcrumb {
			t.Errorf("band line %d is a %v, want the breadcrumb's own kind", line, view.targets[line].kind)
		}
	}

	// The header's fourth row: blank, clickable by nobody, and ALONE — the block beneath it must
	// not add a railed separator of its own on top of the spacer, or the view opens with two blank
	// rows where the spec draws one.
	if got := strip(view.lines[3]); got != "" {
		t.Errorf("the header's fourth row is %q, want the blank spacer", got)
	}
	if view.targets[3].kind != targetNone {
		t.Errorf("the spacer row is a %v, want no target at all", view.targets[3].kind)
	}
	// Under the spacer the task opens on its ▄ half row — added, there being no separator here for
	// it to stand in for — and its words are the row below that.
	if got := strip(view.lines[4]); !strings.HasPrefix(got, glyphPadAbove) {
		t.Errorf("the row under the spacer is %q, want the task's %s half row", got, glyphPadAbove)
	}
	if got := strip(view.lines[5]); !strings.Contains(got, "scout the repo") {
		t.Errorf("the row under the task's half row is %q, want the task the run was handed", got)
	}
}

// A view is opened and left, and leaving it must cost the reader nothing: the transcript rooted back
// at the zero value paints byte for byte what it painted before the view was ever opened — the same
// lines, the same click surface, the same user blocks, and no header of its own.
func TestUnrootedPaintIsUnchangedByAVisit(t *testing.T) {
	t.Parallel()

	tr, root := rootedFixture()
	tr.paints = newPaintCache()
	th := newTheme(scheme.Default())

	before := tr.renderView(th, 80, false, breadcrumbHint)
	tr.setRoot(root)
	tr.renderView(th, 80, false, breadcrumbHint)
	tr.setRoot(runRef{})
	after := tr.renderView(th, 80, false, breadcrumbHint)

	sameRender(t, "back at the top level", after, before)
	if !slices.Equal(after.userBlocks, before.userBlocks) {
		t.Errorf("user blocks = %+v after the visit, want %+v", after.userBlocks, before.userBlocks)
	}
	if after.header != (userBlock{}) {
		t.Errorf("the unrooted paint published a header span %+v, want none", after.header)
	}
}

// The breadcrumb reaches the screen the way every sticky header does — as a Model overlay frozen at
// row 0 over the lines the paint laid down (applyStickyHeader) — and not as a row the renderer
// happens to draw first. It reads as the spec words it: the trail in the body column, the key that
// leaves the view held two columns off the right edge, the very margin the status line's right slot
// keeps below it (layout.md, "The status line's right slot").
func TestRunViewHeaderIsDrawnByTheStickyOverlay(t *testing.T) {
	t.Parallel()

	tr, root := rootedFixture()
	m := newTestModel(t)
	m.transcript = *tr
	m.transcript.setRoot(root)
	// The view stack too, not just the paint's root: the header's hint is a fact about the FRAME
	// (Model.backHint), so a Model rooted at a run with no view open would paint a trail with no key
	// beside it and this test would be asserting on a state the program never reaches.
	m.viewStack = []runView{{ref: root}}
	m.refreshViewport()

	start, count := m.stickyHeaderSpan()
	if start != 0 || count != 4 {
		t.Fatalf("sticky header span = (%d, %d), want the breadcrumb band and its spacer at (0, 4)", start, count)
	}
	row := strip(m.lines[breadcrumbTrailRow])
	if want := bodyIndent + "← main › repo-scout"; !strings.HasPrefix(row, want) {
		t.Errorf("the header row is %q; want it to lead with %q", row, want)
	}
	if want := breadcrumbHint + bodyIndent; !strings.HasSuffix(row, want) {
		t.Errorf("the header row is %q; want it to end with %q", row, want)
	}
	if got, want := m.th.measure.Width(row), m.transcriptWidth(); got != want {
		t.Errorf("the header row is %d columns wide, want the transcript's own %d", got, want)
	}
	overlaid := strings.Split(m.applyStickyHeader("a\nb\nc\nd\ne"), "\n")
	for line := range 4 {
		if overlaid[line] != m.lines[line] {
			t.Errorf("the overlay drew %q at row %d, want the header's own row %q",
				strip(overlaid[line]), line, strip(m.lines[line]))
		}
	}
	// Row 3 freezes with the band: the spacer is part of the header, so scrolling can never bring
	// a block up against the band.
	if got := strip(overlaid[3]); got != "" {
		t.Errorf("the overlay drew %q at row 3, want the header's blank spacer", got)
	}
	if overlaid[4] != "e" {
		t.Errorf("the overlay drew %q at row 4, want the row under the header left as it was", strip(overlaid[4]))
	}
}

// ----------------------------------------------------------------------------
// The prompt block's half rows in the transcript's rhythm
// ----------------------------------------------------------------------------

// paintPadded renders tr at 80 columns under the default theme with the prompt padding on or off.
func paintPadded(tr *transcript, padded bool) renderedTranscript {
	th := newTheme(scheme.Default())
	th.padPrompts = padded
	return tr.renderView(th, 80, false, breadcrumbHint)
}

// TestRenderViewPaddedPromptReplacesSeparators is the stand-in rule: between two blocks the prompt's
// ▄ and ▀ half rows take the places the blank separators held, so the scrollback is exactly as tall
// as it was unpadded, no blank row sits against either half row, and the prompt's user-block range —
// the sticky header — spans the half rows with the words between them.
func TestRenderViewPaddedPromptReplacesSeparators(t *testing.T) {
	t.Parallel()

	tr := &transcript{}
	tr.commitAssistant("the answer before", runRef{})
	tr.addUser("the prompt", nil)
	tr.commitAssistant("the answer after", runRef{})

	padded, unpadded := paintPadded(tr, true), paintPadded(tr, false)

	if len(padded.lines) != len(unpadded.lines) {
		t.Fatalf("the padded paint is %d rows; want the unpadded %d:\n%s",
			len(padded.lines), len(unpadded.lines), strip(strings.Join(padded.lines, "\n")))
	}
	if len(padded.userBlocks) != 1 {
		t.Fatalf("the paint registered %d user blocks; want the one prompt", len(padded.userBlocks))
	}
	b := padded.userBlocks[0]
	first, last := strip(padded.lines[b.start]), strip(padded.lines[b.start+b.count-1])
	if !strings.HasPrefix(first, glyphPadAbove) || !strings.HasPrefix(last, glyphPadBelow) {
		t.Errorf("the user block spans %q … %q; want its %s and %s half rows at either end",
			first, last, glyphPadAbove, glyphPadBelow)
	}
	for _, at := range []int{b.start - 1, b.start + b.count} {
		if strip(padded.lines[at]) == "" {
			t.Errorf("row %d beside the padded prompt is blank; the half row stands in for it", at)
		}
	}
	for i, pad := range padded.pads {
		if want := i == b.start || i == b.start+b.count-1; pad != want {
			t.Errorf("pads[%d] = %v; want %v", i, pad, want)
		}
	}
}

// TestRenderViewLonePromptPaintsThreeRows is the added-row half of the rule: a prompt with nothing
// above or below it has no separator for its half rows to stand in for, so they are added — ▄, the
// prompt, ▀.
func TestRenderViewLonePromptPaintsThreeRows(t *testing.T) {
	t.Parallel()

	tr := &transcript{}
	tr.addUser("ping", nil)

	view := paintPadded(tr, true)

	want := []string{strings.Repeat(glyphPadAbove, 80), "❯ ping", strings.Repeat(glyphPadBelow, 80)}
	got := make([]string, len(view.lines))
	for i, ln := range view.lines {
		got[i] = strings.TrimRight(strip(ln), " ")
	}
	if !slices.Equal(got, want) {
		t.Errorf("the lone prompt paints:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestRenderViewAdjacentPaddedBlocksAddOneRow is the seam between two padded blocks — two
// interjections from one delivery: the upper block's ▀ stands in for the one separator and the lower
// block's ▄ is added, so the seam reads ▀ then ▄ and the paint is exactly one row taller than
// unpadded.
func TestRenderViewAdjacentPaddedBlocksAddOneRow(t *testing.T) {
	t.Parallel()

	tr := &transcript{}
	tr.commitAssistant("working on it", runRef{})
	tr.addInterjected("first remark", nil)
	tr.addInterjected("second remark", nil)
	tr.commitAssistant("noted", runRef{})

	padded, unpadded := paintPadded(tr, true), paintPadded(tr, false)

	if len(padded.lines) != len(unpadded.lines)+1 {
		t.Errorf("the padded paint is %d rows; want the unpadded %d plus the one added ▄",
			len(padded.lines), len(unpadded.lines))
	}
	seam := -1
	for i := 1; i < len(padded.lines); i++ {
		if strings.HasPrefix(strip(padded.lines[i-1]), glyphPadBelow) &&
			strings.HasPrefix(strip(padded.lines[i]), glyphPadAbove) {
			seam = i
		}
	}
	if seam < 0 {
		t.Fatalf("no ▀ then ▄ seam between the two remarks:\n%s", strip(strings.Join(padded.lines, "\n")))
	}
	if above, below := strip(padded.lines[seam-2]), strip(padded.lines[seam+1]); !strings.Contains(above, "first remark") ||
		!strings.Contains(below, "second remark") {
		t.Errorf("the seam sits between %q and %q; want the two remarks", above, below)
	}
}

// ----------------------------------------------------------------------------
// A Sub-agents group's paint key reads its hidden entries in place (render.go, blockKeyOver)
// ----------------------------------------------------------------------------

// delegationsFixture is one prompt and a Sub-agents group of four settled delegates, each with
// calls nested reads behind it: the group's block covers every one of those entries, and a
// collapsed member's span is all hidden behind its row.
func delegationsFixture(calls int) *transcript {
	tr := &transcript{}
	tr.addUser("survey the repo", nil)
	for d := range 4 {
		spawn := "s" + strconv.Itoa(d)
		delegationCall(tr, "", spawn, "scout-"+spawn, "scout "+spawn, 0)
		for k := range calls {
			delegatedRead(tr, spawn, spawn+"-r"+strconv.Itoa(k), "f"+strconv.Itoa(k)+".go", 1)
		}
	}
	for d := range 4 {
		tr.apply(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "s" + strconv.Itoa(d), Content: "done"}})
	}
	return tr
}

// BenchmarkRenderViewDelegationsAllHit is one all-hit repaint of a Sub-agents group of four
// delegates: every block is served from the cache, so what the repaint costs is the paint KEYS.
// The two sizes are the claim — allocs/op stay flat as the hidden entries behind each row grow,
// because a hit states no painter record for an entry it covers.
func BenchmarkRenderViewDelegationsAllHit(b *testing.B) {
	th := newTheme(scheme.Default())
	for _, calls := range []int{30, 300} {
		b.Run(strconv.Itoa(calls)+" calls", func(b *testing.B) {
			tr := warmed(delegationsFixture(calls))
			tr.renderView(th, 100, false, breadcrumbHint)
			b.ReportAllocs()
			for b.Loop() {
				if got := tr.renderView(th, 100, false, breadcrumbHint); len(got.lines) == 0 {
					b.Fatal("rendered nothing")
				}
			}
		})
	}
}

// TestDelegationKeysMatchTheRecordPath pins the walk's key to the record path it replaced: at every
// block the paint walk resolves — a settled Sub-agents group with readings and phases on its heads,
// live and nested delegations at the top level and in a run view, a fan_out card's collapsed item
// runs, the umbrella and the rest of the shape table — the key read off the covered entries in
// place (resolvedBlock.key) is the key blockKey names over the records appendInputs states for the
// span the block's shape covers, and the block's liveness is the record path's rule. Both star
// phases are asked, so a live block's blink term is compared too.
func TestDelegationKeysMatchTheRecordPath(t *testing.T) {
	t.Parallel()

	th := newTheme(scheme.Default())
	fixtures := map[string]func() *transcript{
		"a settled group with readings": func() *transcript {
			tr := delegationsFixture(3)
			heads := 0
			for i := range tr.entries {
				if e := &tr.entries[i]; e.headsRun() {
					heads++
					if heads == 2 { // a reading on a member past the first, at its own offset
						e.ctxUsed, e.ctxLimit, e.ctxModel = 1200, 32768, "small-model"
						e.phase = domain.SubAgentFinished
					}
				}
			}
			return tr
		},
		"live and nested delegations":  func() *transcript { tr, _ := rootedFixture(); return tr },
		"a run view over a nested run": func() *transcript { tr, root := rootedFixture(); tr.setRoot(root); return tr },
		"groups, umbrellas and runs":   allHitMultiFixture,
		"a fan_out card's item runs": func() *transcript {
			const call = "f1"
			tr := &transcript{}
			tr.addUser("fan it out", nil)
			tr.apply(domain.ToolCallEvent{Call: domain.ToolCall{ID: call, Tool: fanOutToolName, Arguments: []byte(`{"task":"check {item}"}`)}})
			tr.apply(startedUnder(call))
			tr.apply(itemStartedUnder(call, "run.1", "items", "alpha", 0, 1))
			itemSays(tr, call, "run.1", "still working")
			tr.apply(itemStartedUnder(call, "run.2", "items", "beta", 1, 1))
			itemSays(tr, call, "run.2", "all done")
			stampedPhase(tr, runRef{depth: 1, spawn: call, id: "run.2"}, domain.SubAgentFinished, "fixed it")
			return tr
		},
	}
	for _, tc := range blockShapeCases() {
		fixtures["shape table: "+tc.name] = func() *transcript { tr := &transcript{}; tc.build(tr); return tr }
	}

	shapes := map[blockShape]int{}
	for name, build := range fixtures {
		tr := build()
		root := tr.paintRoot()
		retired := retiredAttempts(tr.entries)
		var records []paintInput
		for i := root.first; i < root.last; {
			if retired[i] {
				i += 1 + subAgentSpan(tr.entries, i)
				continue
			}
			in := root.painted(&tr.entries[i])
			block := tr.resolveBlock(i, in, 80, false, root, records)
			records = block.ins

			// The span the record path stated for this shape, derived from the list alone.
			end := i + 1
			switch block.shape {
			case shapeToolSuper, shapeSubAgentGroup, shapeSkillGroup:
				end = toolBlockAt(tr.entries, i).end
			case shapeSubAgentRun:
				end = i + 1 + subAgentSpan(tr.entries, i)
			}
			ins := root.appendInputs(nil, tr.entries[i:end])
			live := block.live
			switch block.shape {
			case shapeToolSuper, shapeSubAgentGroup, shapeSkillGroup:
				live = anyOpenCall(ins)
			case shapeSubAgentRun:
				live = !subAgentReported(ins[0]) || anyOpenCall(ins[1:])
			}
			if block.live != live {
				t.Errorf("%s: block at %d (shape %v) live = %v; the record path says %v", name, i, block.shape, block.live, live)
			}
			for _, blink := range []bool{false, true} {
				want := blockKey(block.shape, ins, th, 80, blink, live, root, block.fold)
				if got := block.key(th, 80, blink, root); got != want {
					t.Errorf("%s: block at %d (shape %v, blink %v) keys\n %+v\nthe record path keys\n %+v",
						name, i, block.shape, blink, got, want)
				}
			}
			shapes[block.shape]++
			i = block.next
		}
	}
	for _, shape := range []blockShape{shapeEntry, shapeToolSuper, shapeSubAgentGroup, shapeSubAgentRun} {
		if shapes[shape] == 0 {
			t.Errorf("no fixture resolved a block of shape %v; the comparison never reached it", shape)
		}
	}
}

// ----------------------------------------------------------------------------
// Markdown body segments (markdown.go)
// ----------------------------------------------------------------------------

// wholeMarkdownBody is renderMarkdownBody as it was before the body was cut into segments: one walk
// over the whole body. It is kept here as the oracle the segmented render is held to, byte for
// byte.
func wholeMarkdownBody(th theme, text string, width int) []string {
	if width < 1 {
		width = 1
	}
	lines := collapseBlankRuns(strings.Split(text, "\n"))
	var out []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		switch {
		case isFence(line):
			var code []string
			j := i + 1
			for ; j < len(lines) && !isFence(lines[j]); j++ {
				code = append(code, lines[j])
			}
			out = append(out, renderCodeBlock(th, code, width)...)
			if j < len(lines) {
				i = j
			} else {
				i = j - 1
			}
		case isHeading(line):
			out = append(out, renderHeadingLine(th, headingText(line), width)...)
		default:
			if tbl, span, ok := matchTableBlock(lines, i); ok {
				if rendered, fits := renderTable(th, tbl, width); fits {
					out = append(out, rendered...)
					i += span - 1
					continue
				}
			}
			if li, ok := matchListItem(line); ok {
				out = append(out, renderListItem(th, li, width)...)
				continue
			}
			out = append(out, renderParagraphLine(th, line, width)...)
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

// markdownSegmentFixtures are the bodies the segment property is checked over: each names the
// construct whose boundary it exercises.
var markdownSegmentFixtures = []struct{ name, text string }{
	{"fence", "Intro text\n\n```go\nfunc a() {\n\treturn 1\n}\n```\n\nAfter the fence.\n"},
	{"unclosed fence", "text before\n```\nstill streaming | in\n\nmore code"},
	{"growing table", "| a | b |\n|---|:-:|\n| 1 | 2 |\n| 3 | 4 |\nafter the table\nand more"},
	{"one-column table, pipe-less delimiter", "| a |\n---\n| b |\n| c |\nplain line\n---\nrule-ish"},
	{"fence line with a pipe after a table", "| name one | value two |\n|---|---|\n| 1 | 2 |\n```go|x\ncode | y\n```\nend\n```\nopen"},
	{"chained tables", "|alpha|beta|\n|-|-|\n|x|\n---\n|y|\n```|z\nend\n```\nlast"},
	{"blank runs", "a\n\n\n\nb\n```\n\n\n\n```\n\n\nc\n\n\n"},
	{"lists", "- one\n- two\n  - nested **bold**\n1. first\n2) second\n- | -\nafter"},
	{"tabs and CJK", "\tindented `code`\n```\n\tx := 1\n```\n漢字のテキストです。とても長い行が折り返されます。\n| 名前 | 値 |\n|---|---|\n| 漢字 | 二 |\n終わり"},
	{"headings", "# Title\n## Sub | pipe\ntext\n### Three\n"},
}

// sameMarkdownBody fails when the segmented render of text differs from the whole-body walk.
func sameMarkdownBody(t *testing.T, th theme, what, text string, width int) {
	t.Helper()
	got, want := renderMarkdownBody(th, text, width), wholeMarkdownBody(th, text, width)
	if !slices.Equal(got, want) {
		t.Fatalf("%s at width %d, body %q:\nsegmented %q\nwhole     %q", what, width, text, got, want)
	}
}

// Cutting a markdown body into segments and rendering each on its own draws exactly what one walk
// over the whole body draws: at every byte prefix of a streamed reply (fences, a partial fence
// line, a growing table, a one-column table under a pipe-less delimiter, a fence-shaped table row,
// blank runs, lists, tabs and CJK), at widths where the tables fit and where they do not, over
// whole committed replies as renderEntryLines paints them, and over the 256-line window the
// streaming preview slides down a long reply.
func TestMarkdownSegmentsMatchTheWholeBody(t *testing.T) {
	t.Parallel()
	th := newTheme(scheme.Default())
	widths := []int{8, 24, 80}

	t.Run("every prefix", func(t *testing.T) {
		t.Parallel()
		for _, fx := range markdownSegmentFixtures {
			for _, w := range widths {
				for n := 0; n <= len(fx.text); n++ {
					sameMarkdownBody(t, th, fx.name, fx.text[:n], w)
				}
			}
		}
	})

	// A one-column table fits at these widths with its header alone but not with the fence-shaped
	// row below its delimiter, so the whole walk reads no table and opens a fence on that row: a
	// cut after the delimiter row would render the header and delimiter as a table on their own.
	t.Run("no cut after a delimiter row", func(t *testing.T) {
		t.Parallel()
		const text = "| a |\n---\n```wide wide|x\nmore"
		for w := 1; w <= 3; w++ {
			for n := 0; n <= len(text); n++ {
				sameMarkdownBody(t, th, "one-column table over a fence-shaped row", text[:n], w)
			}
		}
	})

	t.Run("segments partition the body and cut it", func(t *testing.T) {
		t.Parallel()
		for _, fx := range markdownSegmentFixtures {
			lines := collapseBlankRuns(strings.Split(fx.text, "\n"))
			segs := markdownSegments(th, lines, 80)
			var joined []string
			for _, seg := range segs {
				joined = append(joined, seg.lines...)
			}
			if !slices.Equal(joined, lines) {
				t.Errorf("%s: segments join to %q; want the body's lines %q", fx.name, joined, lines)
			}
			if len(segs) < 2 {
				t.Errorf("%s: %d segment(s); want the body cut at its safe boundaries", fx.name, len(segs))
			}
		}
	})

	t.Run("whole committed replies", func(t *testing.T) {
		t.Parallel()
		marker := th.glyphs.assistant + " "
		for _, fx := range markdownSegmentFixtures {
			for _, w := range widths {
				width := w + th.measure.Width(marker)
				got := renderEntryLines(th, paintInput{kind: entryAssistant, text: fx.text}, width, false).lines
				want := withMarker(th, marker, wholeMarkdownBody(th, fx.text, w))
				if !slices.Equal(got, want) {
					t.Fatalf("%s at width %d:\nentry %q\nwhole %q", fx.name, width, got, want)
				}
			}
		}
	})

	t.Run("preview window slide", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		for b.Len() == 0 || strings.Count(b.String(), "\n") < previewTailLines+40 {
			for _, fx := range markdownSegmentFixtures {
				b.WriteString(fx.text)
				b.WriteString("\n\n")
			}
		}
		reply := b.String()
		for cut := 0; cut < len(reply); {
			nl := strings.IndexByte(reply[cut:], '\n')
			if nl < 0 {
				break
			}
			mid := cut + nl/2 // a cut inside the line, mid-token
			for _, end := range []int{mid, cut + nl} {
				sameMarkdownBody(t, th, "preview window", previewTail(reply[:end]), 40)
			}
			cut += nl + 1
		}
	})
}
