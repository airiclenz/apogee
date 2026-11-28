package tui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/airiclenz/apogee/internal/domain"
)

// ----------------------------------------------------------------------------
// The adoption pane's body (adoptionbody.go)
// ----------------------------------------------------------------------------

// docsServer is the repo stdio server of the eighty-column mockup
// (docs/layout/user-questions-layout.md §Adoption pane): proposed for the first time, its `env:`
// loading a project file the program never names, and no `env-allowlist:`.
var docsServer = domain.Proposal{
	Kind:        domain.ProposalMCPServer,
	Handle:      "docs",
	Text:        `{"name":"docs"}`,
	Fingerprint: "docs-pin-1",
	Fields: []domain.ProposalField{
		{Label: "transport", Values: []string{"stdio"}},
		{Label: "command", Values: []string{"node"}},
		{Label: "args", Shape: domain.ProposalList, Values: []string{"tools/docs-server.js", "--root", "./docs"}},
		{Label: "env", Shape: domain.ProposalList, Values: []string{"NODE_OPTIONS=--require ./hook.js"}},
	},
	Files: []string{"hook.js", "tools/docs-server.js"},
}

// docsSearchServer is the fifty-column mockup's server: adopted before, its `env` and its program
// changed since, and a value long enough to wrap.
var docsSearchServer = domain.Proposal{
	Kind:        domain.ProposalMCPServer,
	Handle:      "docs-search",
	Text:        `{"name":"docs-search"}`,
	Fingerprint: "docs-search-pin-2",
	Fields: []domain.ProposalField{
		{Label: "transport", Values: []string{"stdio"}},
		{Label: "command", Values: []string{"node"}},
		{Label: "args", Shape: domain.ProposalList, Values: []string{"tools/docs-server.js", "--root", "./docs"}},
		{Label: "env", Shape: domain.ProposalList,
			Values: []string{"NODE_OPTIONS=--require ./tools/hooks/trace-every-call.js"}},
	},
	Files:   []string{"tools/docs-server.js", "tools/hooks/trace-every-call.js"},
	Changed: []string{"env", "tools/docs-server.js"},
}

// fmtReaction is the second eighty-column mockup's reaction: adopted before, its script edited
// since, a `run:` argv and a webhook `gate:` that sends a variable it names.
var fmtReaction = domain.Proposal{
	Kind:        domain.ProposalReaction,
	Handle:      "fmt",
	Text:        `{"id":"fmt"}`,
	Fingerprint: "fmt-pin-2",
	Fields: []domain.ProposalField{
		{Label: "run", Shape: domain.ProposalList, Values: []string{"sh", "scripts/fmt.sh"}},
		{Label: "gate", Shape: domain.ProposalGroup, Fields: []domain.ProposalField{
			{Label: "url", Values: []string{"https://hooks.example.com/apogee/gate"}},
			{Label: "headers-env", Shape: domain.ProposalMap, Values: []string{"Authorization: HOOK_TOKEN"}},
		}},
	},
	Files:   []string{"scripts/fmt.sh"},
	Changed: []string{"scripts/fmt.sh"},
}

// adoptionFrame is the frame of a session that started with proposals waiting, at width × height.
func adoptionFrame(t *testing.T, width, height int, proposals ...domain.Proposal) (Model, string) {
	t.Helper()
	m := newTestModelEng(t, &fakeEngine{}, adoptionOpts(&adoptionLog{}, proposals...))
	m = step(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	return m, plain(m.View())
}

// paneInteriors is every boxed row of frame with its border and padding taken off and its trailing
// blanks trimmed — the text a pane painted, row by row, in the order it was painted.
func paneInteriors(frame string) []string {
	var interiors []string
	for _, row := range strings.Split(frame, "\n") {
		if !strings.HasPrefix(row, "│ ") || !strings.HasSuffix(row, "│") {
			continue
		}
		interior := strings.TrimSuffix(strings.TrimPrefix(row, "│ "), "│")
		interiors = append(interiors, strings.TrimRight(interior, " "))
	}
	return interiors
}

// assertPaneRuns holds frame to painting want as consecutive pane rows, starting at want's first.
func assertPaneRuns(t *testing.T, frame string, want []string) {
	t.Helper()
	interiors := paneInteriors(frame)
	start := slices.Index(interiors, want[0])
	if start < 0 || start+len(want) > len(interiors) || !slices.Equal(interiors[start:start+len(want)], want) {
		t.Fatalf("the pane does not paint the mockup's rows %q in order:\n%s", want, frame)
	}
}

// A repo server's pane shows what Adoption pins between its title and its rows, verbatim and
// exactly as the mockups draw it: what it runs, then what it carries — an unset allowlist stated as
// the floor it is — then the pinned files; at fifty columns the title is cut, the reason and the
// floor fact wrap two cells in, and the long `env:` value wraps at its space under its own `- `.
func TestAdoptionPaneShowsARepoServerBody(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		width    int
		proposal domain.Proposal
		want     []string
	}{
		{"eighty columns", 80, docsServer, []string{
			"use MCP server entry `docs` in this project?",
			"transport: stdio",
			"command: node",
			"args:",
			"  - tools/docs-server.js",
			"  - --root",
			"  - ./docs",
			"",
			"env:",
			"  - NODE_OPTIONS=--require ./hook.js",
			"env-allowlist: not set — the platform floor only",
			"",
			"pinned files:",
			"  - hook.js",
			"  - tools/docs-server.js",
			"not pinned: anything it reads or runs beyond these",
			"",
			"  adopt    — it runs here until the entry or a pinned file changes",
			"❯ not now  — it stays inert; the offer comes back at the next start-up",
			"  reject   — it stays inert, and is not offered again until it changes",
			"",
			"↑/↓ select · ⏎ choose · esc close",
		}},
		{"fifty columns", 50, docsSearchServer, []string{
			"use MCP server entry `docs-search` in this pr…",
			"`env` and `tools/docs-server.js` changed since",
			"  you adopted it",
			"",
			"transport: stdio",
			"command: node",
			"args:",
			"  - tools/docs-server.js",
			"  - --root",
			"  - ./docs",
			"",
			"env:",
			"  - NODE_OPTIONS=--require",
			"    ./tools/hooks/trace-every-call.js",
			"env-allowlist: not set — the platform floor",
			"  only",
			"",
			"pinned files:",
			"  - tools/docs-server.js",
			"  - tools/hooks/trace-every-call.js",
			"not pinned: anything it reads or runs beyond",
			"  these",
			"",
			"  adopt    — it runs here until the entry or a",
			"           pinned file changes",
			"❯ not now  — it stays inert; the offer comes",
			"           back at the next start-up",
			"  reject   — it stays inert, and is not",
			"           offered again until it changes",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, frame := adoptionFrame(t, tc.width, 60, tc.proposal)

			assertPaneRuns(t, frame, tc.want)
		})
	}
}

// A reaction adopted before whose pinned script was edited since leads its body with the re-ask
// reason the code builds (changedReason) — painted exactly, as its own row — and then its actions,
// a webhook hanging its own fields one level in and naming, never reading, the variable it sends.
func TestAdoptionPaneShowsTheReaskReason(t *testing.T) {
	t.Parallel()

	_, frame := adoptionFrame(t, 80, 60, fmtReaction)

	reason := changedReason(fmtReaction.Changed)
	if reason != "`scripts/fmt.sh` changed since you adopted it" {
		t.Fatalf("changedReason = %q, want the spec's sentence", reason)
	}
	assertPaneRuns(t, frame, []string{
		"use reaction `fmt` in this project?",
		reason,
		"",
		"run:",
		"  - sh",
		"  - scripts/fmt.sh",
		"",
		"gate:",
		"  url: https://hooks.example.com/apogee/gate",
		"  headers-env:",
		"    Authorization: HOOK_TOKEN",
		"",
		"pinned files:",
		"  - scripts/fmt.sh",
		adoptionUnpinned,
	})
}

// An entry that names no project file still says what its pin leaves out: the disclosure stands
// as a part of its own, one blank line under the last field — an `endpoint:` server and a
// `gate:`-only reaction, which spawn nothing, as much as a stdio one.
func TestAdoptionPaneDisclosesTheUnpinnedWithoutPinnedFiles(t *testing.T) {
	t.Parallel()
	httpServer := domain.Proposal{
		Kind:        domain.ProposalMCPServer,
		Handle:      "remote",
		Text:        `{"name":"remote"}`,
		Fingerprint: "remote-pin-1",
		Fields: []domain.ProposalField{
			{Label: "transport", Values: []string{"streamable-http"}},
			{Label: "endpoint", Values: []string{"https://mcp.example.com/v1"}},
		},
	}
	gateOnly := domain.Proposal{
		Kind:        domain.ProposalReaction,
		Handle:      "review",
		Text:        `{"id":"review"}`,
		Fingerprint: "review-pin-1",
		Fields: []domain.ProposalField{
			{Label: "gate", Shape: domain.ProposalGroup, Fields: []domain.ProposalField{
				{Label: "url", Values: []string{"https://hooks.example.com/apogee/gate"}},
			}},
		},
	}
	for _, tc := range []struct {
		name     string
		proposal domain.Proposal
		want     []string
	}{
		{"an endpoint server", httpServer, []string{
			"endpoint: https://mcp.example.com/v1",
			"",
			adoptionUnpinned,
			"",
			"  adopt    — it runs here until the entry or a pinned file changes",
		}},
		{"a gate-only reaction", gateOnly, []string{
			"  url: https://hooks.example.com/apogee/gate",
			"",
			adoptionUnpinned,
			"",
			"  adopt    — it runs here until the entry or a pinned file changes",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, frame := adoptionFrame(t, 80, 60, tc.proposal)

			if strings.Contains(frame, adoptionPinnedFilesLabel+":") {
				t.Errorf("an entry naming no file draws a pinned-files part:\n%s", frame)
			}
			assertPaneRuns(t, frame, tc.want)
		})
	}
}

// The disclosure is painted faint, and only it: the body handed to the popup stays plain text for
// its wrap, and the faint is laid on after it — on each wrapped line of the disclosure at fifty
// columns, never on the pinned files above it.
func TestAdoptionPanePaintsTheUnpinnedLineFaint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		width int
		faint []string
	}{
		{"eighty columns", 80, []string{adoptionUnpinned}},
		{"fifty columns", 50, []string{"not pinned: anything it reads or runs beyond", "  these"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, _ := adoptionFrame(t, tc.width, 60, docsServer)
			if !colorActive(m.th) {
				t.Skip("no ANSI styling in this environment")
			}

			if body := m.adoptionBody(); strings.Contains(body, "\x1b") {
				t.Fatalf("the body handed to the popup carries an escape; its wrap cannot measure it: %q", body)
			}
			if got := m.adoptionBodyFaintTail(); got != len(tc.faint) {
				t.Errorf("faint tail = %d, want the disclosure's %d wrapped lines", got, len(tc.faint))
			}
			view := m.View().Content
			for _, line := range tc.faint {
				if want := m.th.statusFaint.Render(line); !strings.Contains(view, want) {
					t.Errorf("the disclosure line %q is not painted faint (%q):\n%q", line, want, view)
				}
			}
			if faint := m.th.statusFaint.Render("  - tools/docs-server.js"); strings.Contains(view, faint) {
				t.Errorf("a pinned file is painted faint like the disclosure:\n%q", view)
			}
		})
	}
}

// A window too short for the whole body keeps its last line under the marker — the disclosure —
// and that kept line is still the faint one; the marker is faint as ever and the head is prose.
func TestAdoptionPaneKeepsTheUnpinnedLineFaintWhenElided(t *testing.T) {
	t.Parallel()
	th := newTestModel(t).th
	if !colorActive(th) {
		t.Skip("no ANSI styling in this environment")
	}
	blackFill := lipgloss.NewStyle().Background(th.surface)
	body := strings.Join([]string{"transport: stdio", "command: node", "args:", "  - a", adoptionUnpinned}, "\n")

	lines, hidden := popupBodyLines(th, body, "", 1, 3, 70, blackFill)

	if hidden != 3 || len(lines) != 3 {
		t.Fatalf("lines = %q, hidden = %d; want the head, the marker and the tail with 3 hidden", lines, hidden)
	}
	if want := blackFill.Render(th.popupBody.Render("transport: stdio")); lines[0] != want {
		t.Errorf("head = %q, want plain prose %q", lines[0], want)
	}
	if want := blackFill.Render(th.statusFaint.Render(adoptionUnpinned)); lines[2] != want {
		t.Errorf("kept tail = %q, want the disclosure faint %q", lines[2], want)
	}
}

// A first proposal carries no reason, and what a pin leaves out is only a structured entry's to
// say: an Allow rule's body is its rule alone, behind its label, between the title and the answers.
func TestAdoptionPaneBodyIsOnlyAStructuredEntrys(t *testing.T) {
	t.Parallel()

	_, server := adoptionFrame(t, 80, 60, docsServer)
	m, rule := adoptionFrame(t, 80, 60, goTestRule)

	if strings.Contains(server, adoptionChangedTail) {
		t.Errorf("a first proposal names a change:\n%s", server)
	}
	if body, want := m.adoptionBody(), "rule: go test"; body != want {
		t.Errorf("an Allow rule's body = %q, want %q", body, want)
	}
	if strings.Contains(rule, adoptionUnpinned) || m.adoptionBodyFaintTail() != 0 {
		t.Errorf("an Allow rule's pane says what a pin leaves out; it pins its rule whole:\n%s", rule)
	}
	assertPaneRuns(t, rule, []string{
		"allow `go test` without asking in this project?",
		"rule: go test",
		"",
		"  adopt    — it runs without asking here, until the entry changes",
	})
}

// A value is bounded at eight of its own lines, head, marker and tail, so a padded `args:` cannot
// push the fields after it off the pane; its marker hangs where its elements do.
func TestAdoptionPaneBoundsAPaddedValue(t *testing.T) {
	t.Parallel()
	padded := docsServer
	padded.Fields = slices.Clone(docsServer.Fields)
	args := make([]string, 0, 20)
	for i := range 20 {
		args = append(args, "--pad-"+string(rune('a'+i)))
	}
	padded.Fields[2] = domain.ProposalField{Label: "args", Shape: domain.ProposalList, Values: args}

	_, frame := adoptionFrame(t, 80, 60, padded)

	assertPaneRuns(t, frame, []string{
		"args:",
		"  - --pad-a",
		"  - --pad-b",
		"  - --pad-c",
		"  - --pad-d",
		"  - --pad-e",
		"  - --pad-f",
		"  … (+13 more lines)",
		"  - --pad-t",
		"",
		"env:",
	})
}

// No line the file wrote starts at column zero: a value spelled like one of the pane's labels, its
// line breaks included, hangs under its own label, so it reads as the value it is — and an Allow
// rule spelled like one reads behind the pane's `rule: ` label, every wrapped line of it hung in.
func TestAdoptionPaneNeverStartsTheFilesTextAtColumnZero(t *testing.T) {
	t.Parallel()
	forged := docsServer
	forged.Fields = []domain.ProposalField{
		{Label: "transport", Values: []string{"stdio"}},
		{Label: "command", Values: []string{"node\npinned files:\n- nothing.js"}},
	}

	_, frame := adoptionFrame(t, 80, 60, forged)

	assertPaneRuns(t, frame, []string{
		"command: node",
		"  pinned files:",
		"  - nothing.js",
	})

	forgedRule := domain.AllowRule{Kind: domain.AllowRuleTerminal, Layer: domain.AllowRuleProject,
		Text: "go test\npinned files: " + strings.Repeat("nothing.js ", 12) + "\nadopt"}.Proposal()

	m, frame := adoptionFrame(t, 80, 60, forgedRule)

	lines := strings.Split(m.adoptionBody(), "\n")
	if len(lines) < 2 {
		t.Fatalf("the forged rule did not wrap, so no continuation is held to its hang:\n%s", frame)
	}
	if !strings.HasPrefix(lines[0], adoptionRuleLabel) {
		t.Errorf("the rule's first line %q does not open on the pane's label", lines[0])
	}
	for _, line := range lines[1:] {
		if !strings.HasPrefix(line, strings.Repeat(" ", adoptionHang)) {
			t.Errorf("the rule's continuation %q starts at column zero", line)
		}
	}
	assertPaneRuns(t, frame, lines)
}

// An Allow rule too long for the pane's cut title is read whole in its body: at sixty columns every
// word of a 200-character rule's tail is painted inside the pane below its title row, not merely in
// the frame, whose notice above the pane already prints the rule whole.
func TestAdoptionPaneShowsALongAllowRuleWhole(t *testing.T) {
	t.Parallel()
	var words []string
	text := "go test -run"
	for i := 0; len(text) < 200; i++ {
		word := fmt.Sprintf("seg%02d", i)
		words = append(words, word)
		text += " " + word
	}
	long := domain.AllowRule{Kind: domain.AllowRuleTerminal, Text: text, Layer: domain.AllowRuleProject}.Proposal()

	_, frame := adoptionFrame(t, 60, 40, long)

	interiors := paneInteriors(frame)
	title := slices.IndexFunc(interiors, func(row string) bool { return strings.HasPrefix(row, "allow `go test") })
	if title < 0 {
		t.Fatalf("the pane's title is not painted:\n%s", frame)
	}
	if strings.Contains(interiors[title], words[len(words)-1]) {
		t.Fatalf("the title holds the whole rule at sixty columns, so the body is not what shows it:\n%s", frame)
	}
	below := strings.Fields(strings.Join(interiors[title+1:], " "))
	for _, word := range words {
		if !slices.Contains(below, word) {
			t.Errorf("the rule's word %q is not painted in the pane below its title:\n%s", word, frame)
		}
	}
}

// On a window too short for the whole body the three answers are the floor: every one stays on the
// screen, the body keeps its first line — the re-ask reason — and counts what it cannot seat.
func TestAdoptionPaneKeepsItsAnswersOnAShortTerminal(t *testing.T) {
	t.Parallel()

	_, frame := adoptionFrame(t, 80, 20, docsSearchServer)

	interiors := paneInteriors(frame)
	for _, row := range adoptionRows(docsSearchServer) {
		if !slices.ContainsFunc(interiors, func(line string) bool { return strings.Contains(line, row[1]) }) {
			t.Errorf("the answer %q is off the screen:\n%s", row[0], frame)
		}
	}
	if !strings.Contains(frame, changedReason(docsSearchServer.Changed)) {
		t.Errorf("the re-ask reason is off the screen:\n%s", frame)
	}
	if !strings.Contains(frame, "more lines)") {
		t.Errorf("the body hid lines without counting them:\n%s", frame)
	}
}

// On a window too short for the answers with their glosses wrapped, the glosses give up lines
// before an answer does: at fifty columns and twenty-one or twenty-two rows every answer's label
// opens a row of the pane, and no scroll thumb stands beside the answers to say one is off it.
func TestAdoptionPaneKeepsEveryAnswerAtFiftyByTwentyOne(t *testing.T) {
	t.Parallel()
	for _, height := range []int{21, 22} {
		m, frame := adoptionFrame(t, 50, height, docsSearchServer)

		interiors := paneInteriors(frame)
		for _, row := range adoptionRows(docsSearchServer) {
			if !slices.ContainsFunc(interiors, func(line string) bool { return adoptionAnswerOpens(m.th, line, row[0]) }) {
				t.Errorf("50x%d: the answer %q opens no row of the pane:\n%s", height, row[0], frame)
			}
		}
		for _, line := range interiors {
			if strings.Contains(line, glyphScrollThumb) {
				t.Errorf("50x%d: a scroll thumb stands in the pane, so an answer is off it:\n%s", height, frame)
				break
			}
		}
	}
}

// adoptionAnswerOpens reports whether a pane interior row is the first line of the answer label:
// the row's marker column (the ❯ or two blanks) and then the label, ending there or at a blank.
func adoptionAnswerOpens(th theme, line, label string) bool {
	rest, ok := strings.CutPrefix(line, th.glyphs.user+" ")
	if !ok {
		rest, ok = strings.CutPrefix(line, "  ")
	}
	if !ok {
		return false
	}
	rest, ok = strings.CutPrefix(rest, label)
	return ok && (rest == "" || strings.HasPrefix(rest, " "))
}
