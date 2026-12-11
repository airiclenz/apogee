package agent

// Output redaction on the dispatch path (adr-0076-amend-1210): a configured secret a tool's output
// carries reaches neither the model, a post-tool-result Reaction's document, the session record's
// events nor the tool-error event — "[redacted]" stands in its place. Each test binds the secret as
// the Agent's own API key, the one source of the secret value set no environment variable needs,
// and plants it in what a tool hands back.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tools"
)

// redactTestSecret is the bound API key every test here plants in a tool's output.
const redactTestSecret = "sk-redact-dispatch-0001"

// redactRunAgent runs one Exchange on cfg — the secret bound as its API key — against turns, and
// returns the upstream so a test can read back what the model was sent.
func redactRunAgent(t *testing.T, cfg domain.Config, turns ...stubllm.Turn) *scriptedUpstream {
	t.Helper()
	cfg.APIKey = redactTestSecret
	upstream := scriptedResponder(t, turns...)
	a, err := newAgent(cfg, upstream)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "go"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return upstream
}

// toolMessageTo is the content of the tool-role message answering callID in the last request the
// upstream received: the result as the model read it.
func toolMessageTo(t *testing.T, upstream *scriptedUpstream, callID string) string {
	t.Helper()
	for _, msg := range upstream.last().Messages {
		if msg.Role == "tool" && msg.ToolCallID == callID {
			return msg.Content
		}
	}
	t.Fatalf("the last request carries no tool message answering %q", callID)
	return ""
}

// toolResultFor is the ToolResultEvent's result for callID: what the session record keeps.
func toolResultFor(t *testing.T, events []domain.Event, callID string) domain.ToolResult {
	t.Helper()
	for _, e := range events {
		if ev, ok := e.(domain.ToolResultEvent); ok && ev.Result.CallID == callID {
			return ev.Result
		}
	}
	t.Fatalf("no ToolResultEvent for %q", callID)
	return domain.ToolResult{}
}

// assertRedacted fails when text still holds the secret or lacks the marker in its place.
func assertRedacted(t *testing.T, where, text string) {
	t.Helper()
	if strings.Contains(text, redactTestSecret) {
		t.Errorf("%s holds the secret: %q", where, text)
	}
	if !strings.Contains(text, "[redacted]") {
		t.Errorf("%s = %q, want the marker where the secret stood", where, text)
	}
}

// TestRedactsAToolResultBeforeTheReactionTheModelAndTheRecord drives one read-only tool whose
// output prints the secret, with an advise entry on post-tool-result that saves the document it
// is handed: the model's tool message, the Reaction's document and the ToolResultEvent all carry
// the marker and none the value.
func TestRedactsAToolResultBeforeTheReactionTheModelAndTheRecord(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()

	ws := t.TempDir()
	documentPath := filepath.Join(ws, "document.json")
	sink := &recordingSink{}
	cfg := configWithTools(sink, fakeTool{name: "lookup", readOnly: true, result: "token=" + redactTestSecret})
	cfg.WorkspaceDir = ws
	cfg.Unconfined = true // the advise command runs unfenced, as adviseArgvAgent's do
	cfg.Reactions = []domain.Reaction{userAdvise("keep", []domain.Moment{domain.MomentPostToolResult},
		"/bin/sh", "-c", `cat > "$1"`, "sh", documentPath)}

	upstream := redactRunAgent(t, cfg, toolCallTurn("c1", "lookup", `{}`), contentTurn("done"))

	assertRedacted(t, "the model's tool message", toolMessageTo(t, upstream, "c1"))
	assertRedacted(t, "the recorded result", toolResultFor(t, sink.events, "c1").Content)
	document, err := os.ReadFile(documentPath)
	if err != nil {
		t.Fatalf("the advise entry saved no document: %v", err)
	}
	assertRedacted(t, "the post-tool-result document", string(document))
}

// TestRedactsAReadFileResult reads a workspace file that holds the secret through the real
// read_file tool: the model and the record read the marker.
func TestRedactsAReadFileResult(t *testing.T) {
	t.Parallel()

	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "creds.env"), []byte("TOKEN="+redactTestSecret+"\n"), 0o600); err != nil {
		t.Fatalf("plant the file: %v", err)
	}
	sink := &recordingSink{}
	cfg := configWithTools(sink, tools.NewReadFile(ws, tools.ReadMounts{}))
	cfg.WorkspaceDir = ws

	upstream := redactRunAgent(t, cfg,
		toolCallTurn("c1", "read_file", `{"path":"creds.env"}`), contentTurn("done"))

	assertRedacted(t, "the model's read_file message", toolMessageTo(t, upstream, "c1"))
	assertRedacted(t, "the recorded read_file result", toolResultFor(t, sink.events, "c1").Content)
}

// TestRedactsADelegationResultAndItsFinishedPhase delegates to a child whose report prints the
// secret: the parent's tool message, the sub_agent result the record keeps and the finished
// phase's result all carry the marker.
func TestRedactsADelegationResultAndItsFinishedPhase(t *testing.T) {
	t.Parallel()

	sink := &recordingSink{}
	cfg := subAgentConfig(sink, domain.ModeAskBefore)

	upstream := redactRunAgent(t, cfg,
		subAgentCallTurn("c1", "find the token"),
		contentTurn("the token is "+redactTestSecret), // the child's report
		contentTurn("done"),
	)

	assertRedacted(t, "the parent's sub_agent message", toolMessageTo(t, upstream, "c1"))
	assertRedacted(t, "the recorded sub_agent result", toolResultFor(t, sink.events, "c1").Content)
	var finished []domain.SubAgentPhaseEvent
	for _, e := range sink.events {
		if pe, ok := e.(domain.SubAgentPhaseEvent); ok && pe.Phase == domain.SubAgentFinished {
			finished = append(finished, pe)
		}
	}
	if len(finished) != 1 {
		t.Fatalf("saw %d finished phases, want 1", len(finished))
	}
	assertRedacted(t, "the finished phase's result", finished[0].Result.Content)
}

// TestRedactsTheEditRegionsOfAWrite overwrites a workspace file whose removed line held the secret
// through the real write_file tool: the summary's edit regions, which the transcript paints and
// the record keeps, carry the marker in that line.
func TestRedactsTheEditRegionsOfAWrite(t *testing.T) {
	t.Parallel()

	ws := t.TempDir()
	before := "first\nTOKEN=" + redactTestSecret + "\nlast\n"
	if err := os.WriteFile(filepath.Join(ws, "creds.env"), []byte(before), 0o600); err != nil {
		t.Fatalf("plant the file: %v", err)
	}
	sink := &recordingSink{}
	cfg := configWithTools(sink, tools.NewWriteFile(ws))
	cfg.WorkspaceDir = ws
	cfg.Mode = domain.ModeAllowEdits

	redactRunAgent(t, cfg,
		toolCallTurn("c1", "write_file", `{"path":"creds.env","content":"first\nTOKEN=rotated\nlast\n"}`),
		contentTurn("done"))

	result := toolResultFor(t, sink.events, "c1")
	if result.IsError {
		t.Fatalf("write_file failed: %q", result.Content)
	}
	edits, ok := result.Summary.(domain.EditRegions)
	if !ok || len(edits.Regions) == 0 {
		t.Fatalf("Summary = %#v, want the write's edit regions", result.Summary)
	}
	var lines []string
	for _, region := range edits.Regions {
		lines = append(lines, region.Leading...)
		lines = append(lines, region.Removed...)
		lines = append(lines, region.Inserted...)
		lines = append(lines, region.Trailing...)
	}
	assertRedacted(t, "the edit regions' lines", strings.Join(lines, "\n"))
	if !strings.Contains(strings.Join(lines, "\n"), "TOKEN=rotated") {
		t.Errorf("edit regions = %q, want the inserted line untouched", lines)
	}
}

// TestRedactsAToolErrorAndAPanic pins the two texts a failing tool hands a Driver beside its
// result: the tool-error ErrorEvent and the recovered panic's.
func TestRedactsAToolErrorAndAPanic(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		execute func(context.Context, domain.ToolCall) (domain.ToolResult, error)
	}{
		{
			name: "tool error",
			execute: func(context.Context, domain.ToolCall) (domain.ToolResult, error) {
				return domain.ToolResult{}, errors.New("auth failed for key " + redactTestSecret)
			},
		},
		{
			name: "panic",
			execute: func(context.Context, domain.ToolCall) (domain.ToolResult, error) {
				panic("auth failed for key " + redactTestSecret)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := &recordingSink{}
			cfg := configWithTools(sink, fakeTool{name: "lookup", readOnly: true, execute: tc.execute})

			upstream := redactRunAgent(t, cfg, toolCallTurn("c1", "lookup", `{}`), contentTurn("done"))

			var errorTexts []string
			for _, e := range sink.events {
				if ev, ok := e.(domain.ErrorEvent); ok && ev.Source == "lookup" {
					errorTexts = append(errorTexts, ev.Err)
				}
			}
			if len(errorTexts) != 1 {
				t.Fatalf("saw %d ErrorEvents from the tool, want 1: %q", len(errorTexts), errorTexts)
			}
			assertRedacted(t, "the ErrorEvent text", errorTexts[0])
			if got := toolMessageTo(t, upstream, "c1"); strings.Contains(got, redactTestSecret) {
				t.Errorf("the model's tool message holds the secret: %q", got)
			}
		})
	}
}
