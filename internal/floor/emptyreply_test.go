package floor

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/domain/domaintest"
)

// An empty reply (no text, no tool calls) mid-task draws the sim's completion-check nudge, which
// the engine re-streams the request with as a role-safe user correction. The hard attempt cap that
// stops an always-empty model is the loop's maxPostResponseRetries (verified in internal/agent); at
// the guard level the guarantee is that the trigger yields the verbatim nudge.
func TestRecoverEmptyNudgesOnEmptyReply(t *testing.T) {
	t.Parallel()
	history := []domain.Message{
		userMsg("please implement the parser"),
		assistantText("Starting on it."),
	}
	nudge, ok := RecoverEmpty(guardResponse(history, guardMenu(), "")) // empty: no text, no calls

	if !ok {
		t.Fatalf("ok = false, want the guard to fire on an empty reply mid-task")
	}
	if nudge != completionCheckNudge {
		t.Errorf("nudge = %q, want the sim's completion-check nudge verbatim", nudge)
	}
}

// The guard stands down for every response that is not an empty reply worth recovering.
func TestRecoverEmptyNoOpCases(t *testing.T) {
	t.Parallel()
	// A progress-bearing, action-request history so only the tweaked condition suppresses the fire.
	progress := []domain.Message{
		userMsg("build the feature"),
		assistantText("On it."),
	}
	tests := []struct {
		name string
		resp *domain.Response
	}{
		{
			name: "response has text (the enforcer's domain, not empty)",
			resp: guardResponse(progress, guardMenu(), "Here is what I found."),
		},
		{
			name: "response has a tool call",
			resp: guardResponse(progress, guardMenu(), "", readCall("c1", "main.go")),
		},
		{
			name: "no tools were offered",
			resp: guardResponse(progress, nil, ""),
		},
		{
			name: "no user message to recover for",
			resp: guardResponse([]domain.Message{assistantText("hello")}, guardMenu(), ""),
		},
		{
			name: "no recent progress — spinning on one file past the early-turn grace",
			resp: guardResponse([]domain.Message{
				userMsg("do it"),
				assistantCall(readCall("c1", "a.go")),
				assistantCall(readCall("c2", "a.go")),
				assistantCall(readCall("c3", "a.go")),
				assistantCall(readCall("c4", "a.go")),
			}, guardMenu(), ""),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			nudge, ok := RecoverEmpty(tt.resp)
			if ok || nudge != "" {
				t.Errorf("RecoverEmpty = (%q, %v), want the no-op (\"\", false)", nudge, ok)
			}
		})
	}
}

// The guard counts an apogee EDIT tool as a file write, so an empty reply after an edit is progress
// worth recovering even past the early-turn grace and with fewer than two distinct calls — the same
// branch a write_file would take. The control repeats one identical read: one distinct call, no
// progress, the guard inert. The edit history repeats one identical edit instead — still one
// distinct call — so the tool name is the only difference, and it is what drives the
// isFileMutatingTool write branch. (Moved here with the guard: this is the write-detection pin the
// 2026-08-10 edit-tool gap called for.)
func TestRecoverEmptyTreatsRecentEditAsProgress(t *testing.T) {
	t.Parallel()
	// repeated is >3 assistant turns (past the grace) each making the same call: one distinct call.
	repeated := func(call func(id string) domain.ToolCall) []domain.Message {
		msgs := []domain.Message{userMsg("do it")}
		for _, id := range []string{"c1", "c2", "c3", "c4"} {
			msgs = append(msgs, assistantCall(call(id)))
		}
		return msgs
	}
	spinning := repeated(func(id string) domain.ToolCall { return readCall(id, "a.go") })
	if _, ok := RecoverEmpty(guardResponse(spinning, guardMenu(), "")); ok {
		t.Fatal("control fired: repeating one read of one file is not progress")
	}

	for _, tool := range []string{"edit_existing_file", "single_find_and_replace"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			withEdit := repeated(func(id string) domain.ToolCall {
				return domaintest.Call(id, tool, map[string]string{"path": "a.go"})
			})
			nudge, ok := RecoverEmpty(guardResponse(withEdit, guardMenu(), ""))
			if !ok || nudge != completionCheckNudge {
				t.Errorf("RecoverEmpty = (%q, %v), want the nudge: a recent %s is progress worth recovering", nudge, ok, tool)
			}
		})
	}
}

// The progress gate counts any distinct tool calls, not only read_file paths: the agentbench Run 3
// shape — list_dir, one read_file, then seven terminal calls each cat-ing different files, nine
// assistant turns and no write — followed by an empty reply draws the completion-check nudge
// (empty-recovery-terminal-reads). Before the 2026-12-15 widening it held one read_file path and
// the guard stood down.
func TestRecoverEmptyFiresAfterTerminalReads(t *testing.T) {
	t.Parallel()

	nudge, ok := RecoverEmpty(guardResponse(terminalReadsHistory(), guardMenu(), ""))

	if !ok || nudge != completionCheckNudge {
		t.Errorf("RecoverEmpty = (%q, %v), want the completion-check nudge after terminal reads", nudge, ok)
	}
}

// terminalReadsHistory is the agentbench Run 3 conversation before its empty reply: list_dir, one
// read_file, then seven terminal calls with different cat commands.
func terminalReadsHistory() []domain.Message {
	msgs := []domain.Message{
		userMsg("migrate the event schema"),
		assistantCall(domaintest.Call("l1", "list_dir", map[string]string{"path": "/work"})),
		assistantCall(readCall("r1", "/work/MIGRATION.md")),
	}
	for i := range 7 {
		cmd := fmt.Sprintf("cat src/part%d.go", i)
		msgs = append(msgs, assistantCall(domaintest.Call(fmt.Sprintf("t%d", i), "terminal", map[string]string{"command": cmd})))
	}
	return msgs
}

// An image-only prompt carries no text for the guard to recover for, so it stands down — and the
// session-start advice fenced ahead of it is not the user's text, so the advised image-only prompt
// stands down exactly as the unadvised one does.
func TestRecoverEmptyStandsDownOnAnAdvisedImageOnlyPrompt(t *testing.T) {
	t.Parallel()
	image := domain.Image{Name: "shot.png", MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}
	imageOnly := userMsg("")
	imageOnly.Images = []domain.Image{image}
	advised := advisedUserMsg("", "read AGENTS.md first")
	advised.Images = []domain.Image{image}
	tests := []struct {
		name string
		user domain.Message
	}{
		{name: "unadvised", user: imageOnly},
		{name: "advised", user: advised},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			history := []domain.Message{tt.user, assistantText("On it.")}

			nudge, ok := RecoverEmpty(guardResponse(history, guardMenu(), ""))

			if ok || nudge != "" {
				t.Errorf("RecoverEmpty = (%q, %v), want the no-op (\"\", false)", nudge, ok)
			}
		})
	}
}

// ReasoningCarry opens on the reasoning-carry instruction and keeps the END of the reasoning — the
// plan the model had reached — cut to its last 8,000 characters on a rune boundary, so a carry built
// from multi-byte reasoning never holds half a rune.
func TestReasoningCarry_KeepsTheReasoningTail(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		thinking  string
		wantTail  string
		wantRunes int
	}{
		{name: "short reasoning is kept whole", thinking: "  open parser.go, then write the lexer  ",
			wantTail: "open parser.go, then write the lexer", wantRunes: 36},
		{name: "long ASCII reasoning keeps its last 8,000 characters",
			thinking: "OLD" + strings.Repeat("a", reasoningCarryRunes-3) + "write tokenizer.go",
			wantTail: "write tokenizer.go", wantRunes: reasoningCarryRunes},
		{name: "multi-byte reasoning is cut on a rune boundary",
			thinking: "OLD" + strings.Repeat("é—", reasoningCarryRunes) + "fin",
			wantTail: "é—fin", wantRunes: reasoningCarryRunes},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			carry := ReasoningCarry(tc.thinking)

			head, tail, ok := strings.Cut(carry, "\n\n")
			if !ok || head != reasoningCarryHead {
				t.Fatalf("carry = %q, want the reasoning-carry instruction, a blank line, then the reasoning", carry)
			}
			if !strings.Contains(head, "write the code or make the tool call") {
				t.Errorf("instruction = %q, want it to tell the model to act now", head)
			}
			if !utf8.ValidString(tail) {
				t.Error("the reasoning tail is not valid UTF-8 — the cut split a rune")
			}
			if n := utf8.RuneCountInString(tail); n != tc.wantRunes {
				t.Errorf("reasoning tail holds %d characters, want %d", n, tc.wantRunes)
			}
			if !strings.HasSuffix(tail, tc.wantTail) {
				t.Errorf("reasoning tail ends %q, want the end of the reasoning %q", tail[max(0, len(tail)-40):], tc.wantTail)
			}
			if strings.Contains(tail, "OLD") {
				t.Error("the reasoning tail kept the head of the reasoning past the 8,000-character cut")
			}
		})
	}
}

// emptyRetryResponse is an empty reply over history and menu that the Turn's nth recovery retry
// drew (n honoured retries before it), as the loop stamps it before the post-response Moment.
func emptyRetryResponse(history []domain.Message, menu []domain.ToolDef, n int) *domain.Response {
	resp := guardResponse(history, menu, "")
	resp.SetEmptyRetries(n)
	return resp
}

// The ladder leaves the Turn's first recovery retry alone, and on every later retry asks for the
// first file when nothing has been written and the menu offers write_file, and for the next tool
// call otherwise — including a menu with no file-mutating tool, or one whose only writer is another
// file-mutating tool: the line names write_file, so it must never reach a menu without it.
func TestEmptyRetryLine(t *testing.T) {
	t.Parallel()
	explored := []domain.Message{
		userMsg("please implement the parser"),
		assistantCall(readCall("c1", "a.go")),
		toolResult("c1", "contents"),
	}
	wrote := []domain.Message{
		userMsg("please implement the parser"),
		assistantCall(writeCall("c1", "parser.go")),
		toolResult("c1", "wrote parser.go"),
	}
	readOnlyMenu := []domain.ToolDef{{Name: "read_file"}, {Name: "list_dir"}}
	editOnlyMenu := []domain.ToolDef{{Name: "read_file"}, {Name: "edit_file"}}

	tests := []struct {
		name     string
		history  []domain.Message
		menu     []domain.ToolDef
		retries  int
		wantLine string
		wantOK   bool
	}{
		{name: "first retry keeps the completion-check nudge", history: explored, menu: guardMenu(), retries: 0},
		{name: "second retry with no writes asks for the first file", history: explored, menu: guardMenu(),
			retries: 1, wantLine: emptyRetryWrite, wantOK: true},
		{name: "third retry with no writes asks for the first file", history: explored, menu: guardMenu(),
			retries: 2, wantLine: emptyRetryWrite, wantOK: true},
		{name: "a later retry after a write asks for the next tool call", history: wrote, menu: guardMenu(),
			retries: 1, wantLine: emptyRetryAct, wantOK: true},
		{name: "a menu without a write tool asks for the next tool call", history: explored, menu: readOnlyMenu,
			retries: 1, wantLine: emptyRetryAct, wantOK: true},
		{name: "a menu whose only writer is not write_file asks for the next tool call", history: explored,
			menu: editOnlyMenu, retries: 1, wantLine: emptyRetryAct, wantOK: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			line, ok := EmptyRetryLine(emptyRetryResponse(tc.history, tc.menu, tc.retries))
			if line != tc.wantLine || ok != tc.wantOK {
				t.Errorf("EmptyRetryLine = (%q, %v), want (%q, %v)", line, ok, tc.wantLine, tc.wantOK)
			}
		})
	}
}

// IsEmptyRetryLine recognises exactly the two ladder lines — never the completion-check nudge.
func TestIsEmptyRetryLine(t *testing.T) {
	t.Parallel()
	for _, s := range []string{emptyRetryWrite, emptyRetryAct} {
		if !IsEmptyRetryLine(s) {
			t.Errorf("IsEmptyRetryLine(%q) = false, want true", s)
		}
	}
	for _, s := range []string{completionCheckNudge, "", emptyRetryAct + " "} {
		if IsEmptyRetryLine(s) {
			t.Errorf("IsEmptyRetryLine(%q) = true, want false", s)
		}
	}
}
