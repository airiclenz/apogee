package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/floor"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// firstWriteAsk is the opening ask every first-write test sends.
const firstWriteAsk = "implement the parser"

// firstWriteFence is the first-write note as a request carries it: the note's own text, rendered
// under its engine-note topic.
func firstWriteFence() string {
	note, _ := floor.FirstWriteNote(false, []domain.ToolDef{{Name: "write_file"}})
	return domain.RenderEngineNote(firstWriteNoteTopic, note)
}

// firstWriteConfig is a session offering read_file and write_file, with `first-write-nudge` set to
// on and Bypass to bypass.
func firstWriteConfig(on, bypass bool) domain.Config {
	cfg := configWithTools(&recordingSink{},
		fakeTool{name: "read_file", readOnly: true, result: "contents"},
		fakeTool{name: "write_file", result: "wrote parser.go"},
	)
	cfg.SystemPrompt = "You are a test agent."
	cfg.FirstWriteNudge = on
	cfg.Bypass = bypass
	return cfg
}

// readThenWrite is the script of one Exchange that reads a file, writes one, then finishes.
func readThenWrite() []stubllm.Turn {
	return []stubllm.Turn{
		toolCallTurn("c1", "read_file", `{"path":"a.go"}`),
		toolCallTurn("c2", "write_file", `{"path":"parser.go","content":"package parser"}`),
		contentTurn("done"),
	}
}

// newFirstWriteAgent builds an Agent over cfg answering with turns.
func newFirstWriteAgent(t *testing.T, cfg domain.Config, turns ...stubllm.Turn) (*Agent, *scriptedUpstream) {
	t.Helper()
	responder := scriptedResponder(t, turns...)
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	return a, responder
}

// carriesFirstWriteNote reports whether any message of req carries the first-write fence.
func carriesFirstWriteNote(req stubllm.Request) bool {
	fence := domain.EngineNoteFencePrefix + firstWriteNoteTopic + "]"
	for _, m := range req.Messages {
		if strings.Contains(m.Content, fence) {
			return true
		}
	}
	return false
}

// With `first-write-nudge` on, a session that reads and then writes carries the note on every
// request until the write: request 0 in the note-only user message ahead of the opening ask,
// request 1 inside the read_file result, and the request after the write carries none. Every
// request's system text is the key-off run's, byte for byte.
func TestFirstWrite_NoteRidesTheTailUntilTheFirstWrite(t *testing.T) {
	on, onReqs := newFirstWriteAgent(t, firstWriteConfig(true, false), readThenWrite()...)
	runExchange(t, on, firstWriteAsk)
	off, offReqs := newFirstWriteAgent(t, firstWriteConfig(false, false), readThenWrite()...)
	runExchange(t, off, firstWriteAsk)

	reqs := onReqs.requests()
	if len(reqs) != 3 {
		t.Fatalf("provider was called %d times, want 3 (read_file, write_file, done)", len(reqs))
	}
	fence := firstWriteFence()

	msgs := reqs[0].Messages
	ask := -1
	for i, m := range msgs {
		if m.Role == "user" && strings.Contains(m.Content, firstWriteAsk) {
			ask = i
		}
	}
	if ask < 1 || msgs[ask-1].Role != "user" || msgs[ask-1].Content != fence {
		t.Errorf("request 0 messages = %+v, want the note-only user message %q right before the opening ask", msgs, fence)
	}
	if strings.Contains(msgs[ask].Content, fence) {
		t.Errorf("request 0's opening ask carries the note itself: %q", msgs[ask].Content)
	}

	tail := reqs[1].Messages[len(reqs[1].Messages)-1]
	if tail.ToolCallID != "c1" || tail.Content != "contents"+fence {
		t.Errorf("request 1 tail = %+v, want the read_file result carrying the note %q", tail, "contents"+fence)
	}

	if carriesFirstWriteNote(reqs[2]) {
		t.Errorf("request 2, after the write, carries the note: %+v", reqs[2].Messages)
	}

	offs := offReqs.requests()
	if len(offs) != len(reqs) {
		t.Fatalf("key-off run made %d requests, want %d", len(offs), len(reqs))
	}
	for i := range reqs {
		if got, want := wireSystemText(reqs[i].Messages), wireSystemText(offs[i].Messages); got != want {
			t.Errorf("request %d system text = %q with the key on, want the key-off run's %q", i, got, want)
		}
		if strings.Contains(wireSystemText(reqs[i].Messages), fence) {
			t.Errorf("request %d carries the note in its system text", i)
		}
	}
}

// With the key off, and with the key on under Bypass, no request carries the note.
func TestFirstWrite_KeyOffAndBypassSendNoNote(t *testing.T) {
	for _, tc := range []struct {
		name       string
		on, bypass bool
	}{
		{name: "key off"},
		{name: "key on under Bypass", on: true, bypass: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, responder := newFirstWriteAgent(t, firstWriteConfig(tc.on, tc.bypass), readThenWrite()...)
			runExchange(t, a, firstWriteAsk)
			for i, req := range responder.requests() {
				if carriesFirstWriteNote(req) {
					t.Errorf("request %d carries the note: %+v", i, req.Messages)
				}
			}
		})
	}
}

// A write, then a fold that drops it from the history: the next request still carries no note, since
// the Agent's latch — not a scan of the folded conversation — says a file was written.
func TestFirstWrite_FoldThatDropsTheWriteDoesNotBringTheNoteBack(t *testing.T) {
	a, responder := newFirstWriteAgent(t, firstWriteConfig(true, false),
		toolCallTurn("c1", "write_file", `{"path":"parser.go","content":"package parser"}`),
		contentTurn("wrote it"),
		contentTurn("noted"),
		contentTurn("FOLDED-SUMMARY"),
		contentTurn("ok"),
	)
	runExchange(t, a, firstWriteAsk)
	runExchange(t, a, "now note the design")
	if skipped, err := a.Compact(context.Background()); err != nil || skipped {
		t.Fatalf("Compact = (skipped %v, %v), want a fold", skipped, err)
	}
	if floor.HasFileMutatingCall(&a.conv) {
		t.Fatalf("test setup: the fold kept the write in the history; it must drop it: %+v", a.conv.Messages())
	}

	runExchange(t, a, "carry on")

	reqs := responder.requests()
	if last := reqs[len(reqs)-1]; carriesFirstWriteNote(last) {
		t.Errorf("the request after the fold carries the note: %+v", last.Messages)
	}
}

// A session resumed from a snapshot that already holds a write carries no note.
func TestFirstWrite_ResumedSessionWithAWriteSendsNoNote(t *testing.T) {
	cfg := firstWriteConfig(true, false)
	a, _ := newFirstWriteAgent(t, cfg, readThenWrite()...)
	runExchange(t, a, firstWriteAsk)
	snap, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	responder := scriptedResponder(t, contentTurn("ok"))
	resumed, err := resumeAgent(cfg, snap, responder)
	if err != nil {
		t.Fatalf("resumeAgent: %v", err)
	}
	runExchange(t, resumed, "carry on")

	if reqs := responder.requests(); len(reqs) != 1 || carriesFirstWriteNote(reqs[0]) {
		t.Errorf("the resumed session's requests = %+v, want one carrying no note", reqs)
	}
}

// A write, then ClearContext: the cleared conversation holds no write, so the next request carries
// the note again.
func TestFirstWrite_ClearContextBringsTheNoteBack(t *testing.T) {
	a, responder := newFirstWriteAgent(t, firstWriteConfig(true, false),
		append(readThenWrite(), contentTurn("fresh start"))...)
	runExchange(t, a, firstWriteAsk)
	if err := a.ClearContext(); err != nil {
		t.Fatalf("ClearContext: %v", err)
	}

	runExchange(t, a, "a new task")

	reqs := responder.requests()
	if last := reqs[len(reqs)-1]; !carriesFirstWriteNote(last) {
		t.Errorf("the first request after ClearContext carries no note: %+v", last.Messages)
	}
}

// A wrapping-up delegate whose menu still offers write_file gets the wrap-up directive and no note;
// the same delegate before its cap carries the note, so it is the wrap-up that stands it down.
func TestFirstWrite_WrappingUpDelegateGetsTheDirectiveAndNoNote(t *testing.T) {
	cfg := subAgentConfig(&recordingSink{}, domain.ModeAskBefore,
		fakeTool{name: "read_file", readOnly: true, result: "package main"},
		fakeTool{name: "write_file", result: "wrote"},
	)
	cfg.SystemPrompt = "You are a test agent."
	cfg.FirstWriteNudge = true
	a, err := newAgent(cfg, echoResponder(t, "done"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	withBounds(a, testBounds{steps: 3})
	a.conv.Append(domain.Message{Role: domain.RoleUser, Content: "trawl the repo"})
	a.conv.Append(domain.Message{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c1", Tool: "read_file", Arguments: json.RawMessage(`{}`)}}})
	a.conv.Append(domain.Message{Role: domain.RoleTool, ToolCallID: "c1", Content: "package main"})

	before, _ := a.buildRequest(1)
	if !stampedRequestCarries(before, firstWriteFence()) {
		t.Fatalf("test setup: the delegate before its cap carries no note: %+v", before.State().Messages)
	}

	a.turns.capped()
	req, _ := a.buildRequest(1)

	if !offersWriteFile(req) {
		t.Fatalf("test setup: the wrapping-up menu dropped write_file")
	}
	msgs := req.State().Messages
	tail := msgs[len(msgs)-1]
	if wrapUp := domain.RenderEngineNote(wrapUpNoteTopic, a.wrapUpDirective()); !strings.HasSuffix(tail.Content, wrapUp) {
		t.Errorf("tail = %q, want it to end in the wrap-up directive", tail.Content)
	}
	if stampedRequestCarries(req, firstWriteFence()) {
		t.Errorf("the wrapping-up request carries the note: %+v", msgs)
	}
}

// stampedRequestCarries reports whether any message of req holds text.
func stampedRequestCarries(req *domain.Request, text string) bool {
	for _, m := range req.State().Messages {
		if strings.Contains(m.Content, text) {
			return true
		}
	}
	return false
}

// offersWriteFile reports whether req's menu offers write_file.
func offersWriteFile(req *domain.Request) bool {
	for _, def := range req.View().Tools() {
		if def.Name == "write_file" {
			return true
		}
	}
	return false
}
