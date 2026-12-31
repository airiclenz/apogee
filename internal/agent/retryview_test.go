package agent

// Loop-level tests for item 10 (sim parity): the retry-in-place appendage (the superseded
// attempt + its correction) must NOT be visible to the post-response scanners on the retry
// cycle. The sim's retry builders copied the request and mutated only the throwaway copy sent
// upstream, so its detectors always ran against the unmutated committed request; apogee mutates
// the request in place, so without the committedLen View() bound a never-executed superseded
// read / a superseded tool-call turn would masquerade as committed history to a history-scanning
// post-response hook and to the tool-loop breaker. These drive the real Floor guards, and a lab
// hook beside them, through scripted responders.

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// wireUserCountContaining counts the user wire messages whose content contains substr.
func wireUserCountContaining(msgs []stubllm.Message, substr string) int {
	n := 0
	for _, m := range msgs {
		if m.Role == "user" && strings.Contains(m.Content, substr) {
			n++
		}
	}
	return n
}

// repeatReadProbe is a synthetic post-response Reaction with exactly the sensitivity the retired
// read_repeat row had: when EVERY tool call in the response re-reads a file the conversation it can
// see already read, it retries in place with a "you already read these" correction. It stands in
// for any history-scanning Reaction a Driver or bench arms at this seam, and it is the
// committedLen-bounded View() that is under test here, not the reaction's own wording.
func repeatReadProbe(id string) domain.Reaction {
	return domain.Reaction{
		ID:     id,
		Origin: domain.OriginEngine,
		Class:  domain.ClassShapeView,
		On:     []domain.Moment{domain.MomentPostResponse},
		Handler: domain.PostResponseFunc(func(_ context.Context, resp *domain.Response) (domain.Outcome, error) {
			calls := resp.ToolCalls()
			if len(calls) == 0 {
				return domain.Outcome{}, nil
			}
			alreadyRead := make(map[string]bool)
			resp.View().Conversation().Range(func(_ int, m domain.Message) bool {
				for _, tc := range m.ToolCalls {
					if tc.Tool == "read_file" {
						alreadyRead[readPathOf(tc)] = true
					}
				}
				return true
			})
			for _, tc := range calls {
				if tc.Tool != "read_file" || !alreadyRead[readPathOf(tc)] {
					return domain.Outcome{}, nil
				}
			}
			return domain.Outcome{Retry: true, Inject: "You already read these files."}, nil
		}),
	}
}

// readPathOf reads a read_file call's path argument, or "" when it carries none.
func readPathOf(tc domain.ToolCall) string {
	var args struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(tc.Arguments, &args)
	return args.Path
}

// TestRetryView_ReadRepeatIgnoresSupersededRead: a tool-call-repair retry cycle whose superseded
// attempt read a.go must NOT make a history-scanning post-response hook treat a.go as already-read
// on the retry — the superseded read never executed and lives only in the request-scoped appendage.
// With the fix the probe stays inert, the repair guard passes the corrected call, and the read
// dispatches; without it the probe would hijack the retry (the read never dispatches).
func TestRetryView_ReadRepeatIgnoresSupersededRead(t *testing.T) {
	sink := &recordingSink{}
	ran := 0
	readFile := schemaTool{
		fakeTool: fakeTool{name: "read_file", readOnly: true, ran: &ran, result: "package a\nfunc F() {}"},
		schema:   `{"type":"object","properties":{"path":{"type":"string"},"max_lines":{"type":"integer"}},"required":["path","max_lines"]}`,
	}
	cfg := configWithTools(sink, readFile)
	cfg.Reactions = []domain.Reaction{repeatReadProbe("lab_repeat_read")}
	responder := scriptedResponder(t,
		toolCallTurn("c1", "read_file", `{"path":"a.go"}`),                 // missing max_lines — the repair guard retries; reads a.go
		toolCallTurn("c2", "read_file", `{"path":"a.go","max_lines":100}`), // corrected — must dispatch, not re-fire the probe
		contentTurn("done"), // next turn's final
	)

	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	runExchange(t, a, "edit a.go")

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3 (draft, repair retry, next-turn final)", len(responder.requests()))
	}
	// The superseded read must not be counted: the probe never fires this Exchange.
	if n := fireCountFor(sink.events, "lab_repeat_read"); n != 0 {
		t.Errorf("the probe fired %d times; the superseded a.go read must not read as committed history", n)
	}
	// The repair guard DID drive the retry cycle whose appendage carried the superseded read.
	if !hasGuardFire(sink.events, guardToolCallRepair, guardActionRetry) {
		t.Error("the repair guard did not retry — the test never exercised the retry-appendage path")
	}
	// The corrected read is the call that actually dispatched (the probe did not hijack it).
	calls := dispatchedCalls(sink.events)
	if len(calls) != 1 || calls[0].ID != "c2" || string(calls[0].Arguments) != `{"path":"a.go","max_lines":100}` {
		t.Errorf("dispatched calls = %+v, want only the corrected c2 read of a.go", calls)
	}
	if ran != 1 {
		t.Errorf("read_file ran %d times, want 1 (the corrected read executed)", ran)
	}
}

// TestRetryView_RepeatedRepairFailGetsCorrectionNotToolLoop: a model that repeats its
// repair-rejected call gets the repair correction again on the second retry — NOT the tool-loop
// breaker's escalation. The repeat only matches the SUPERSEDED first attempt (in the appendage),
// never a committed turn, so the breaker must stay inert with the fix. Both guards run at the same
// seam here, the breaker FIRST, so this also proves the ordering does not mis-fire on a retry.
func TestRetryView_RepeatedRepairFailGetsCorrectionNotToolLoop(t *testing.T) {
	sink := &recordingSink{}
	writeFile := schemaTool{
		fakeTool: fakeTool{name: "write_file", result: "ok"},
		schema:   `{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`,
	}
	cfg := configWithTools(sink, writeFile)
	responder := scriptedResponder(t,
		toolCallTurn("c1", "write_file", `{"path":"a.go"}`), // missing content — the repair guard retries
		toolCallTurn("c2", "write_file", `{"path":"a.go"}`), // identical repeat — must get the repair correction, not the loop directive
		contentTurn("giving up"),                            // final
	)

	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	runExchange(t, a, "write a.go")

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3 (draft, repair retry, final)", len(responder.requests()))
	}
	// The repeat matches only the superseded attempt, so the loop breaker must not fire.
	if n := guardFireCountFor(sink.events, guardToolLoopBreaker); n != 0 {
		t.Errorf("the loop breaker fired %d times; the superseded call must not read as the previous turn", n)
	}
	// Both attempts were rejected by the repair guard, so it retried twice — the model kept getting
	// the correction, never the loop directive.
	if n := guardFireCountFor(sink.events, guardToolCallRepair); n != 2 {
		t.Errorf("the repair guard fired %d times, want 2 (both rejected attempts got the correction)", n)
	}
	// The third (last) request carries the accumulated appendage; both corrections must be the
	// repair wording, and the loop directive must never have reached the model.
	third := responder.requests()[2].Messages
	if c := wireUserCountContaining(third, "Your previous tool call had errors"); c != 2 {
		t.Errorf("the retried request carries %d repair corrections, want 2: %+v", c, third)
	}
	if wireUserIndexContaining(third, "STOP. You are in a loop") >= 0 {
		t.Errorf("a loop-breaking directive reached the model — the superseded repeat wrongly read as a committed loop: %+v", third)
	}
}

// ---------------------------------------------------------------------------
// F2 — committedLen boundary maintenance for the empty-superseded retry (item 2).
//
// The empty-superseded path breaks the item-10 boundary: nothing is appended, so the retry
// correction lands BELOW the frozen committedLen — the insert-before-last-user branch would
// evict the real user ask from View(), and the system-prepend branch would shift every index
// while the boundary stayed frozen (evicting the newest tool result). F2's fix maintains the
// boundary: a below-boundary insert or a system prepend advances committedLen so View() stays
// pinned to the same committed history. State() (the model-facing projection) is untouched —
// asserted byte-identical below.
// ---------------------------------------------------------------------------

// viewCaptureHook records the conversation View() it is handed on each post-response pass that
// reaches it. A builtin Outcome{Retry} short-circuits the cascade before the armed
// reactions, so this only fires on a pass whose response STANDS (the retry pass's recovered reply)
// — exactly the committedLen-bounded View() under test. It keeps the ConversationView itself so
// the test can exercise the real LastUser / ResultFor helpers the scanners key on; the view is
// stable once its pass's response stands (the loop appends the committed message to a.conv, not
// to the request the view is bound to).
type viewCaptureHook struct {
	views *[]domain.ConversationView
}

// reaction arms the capture as a post-response Reaction on Config.Reactions.
func (h viewCaptureHook) reaction() domain.Reaction {
	return domain.Reaction{
		ID:     "view_capture",
		Origin: domain.OriginEngine,
		Class:  domain.ClassObserve,
		On:     []domain.Moment{domain.MomentPostResponse},
		Handler: domain.PostResponseFunc(func(_ context.Context, resp *domain.Response) (domain.Outcome, error) {
			*h.views = append(*h.views, resp.View().Conversation())
			return domain.Outcome{}, nil
		}),
	}
}

// emptyRecoveryWithCapture builds a config carrying a view-capturing Reaction, so a test can drive
// a real empty-retry cycle — the empty-response recovery Floor guard is on for every model (ADR
// 0071) — and observe the committedLen-bounded View() on the retry pass. The guard's Retry stops
// the builtin leg and takes the Turn away from the armed leg below, so the capture sees the RETRY
// pass alone.
func emptyRecoveryWithCapture(t *testing.T, sink domain.EventSink, views *[]domain.ConversationView, tools ...domain.Tool) domain.Config {
	t.Helper()
	cfg := configWithTools(sink, tools...)
	cfg.Reactions = []domain.Reaction{viewCaptureHook{views: views}.reaction()}
	return cfg
}

// convUserCount counts the user messages in cv whose content equals content.
func convUserCount(cv domain.ConversationView, content string) int {
	n := 0
	cv.Range(func(_ int, m domain.Message) bool {
		if m.Role == domain.RoleUser && m.Content == content {
			n++
		}
		return true
	})
	return n
}

// TestRetryView_EmptySupersededExchangeOpeningKeepsRealUserAsk: an Exchange-opening empty reply
// retries in place; because nothing is appended the recovery nudge is inserted BELOW the frozen
// committedLen. With F2's boundary maintenance the retry pass's View() still ends at the REAL
// user ask (the nudge is a mid-history user message, inert to the scanners), and the retried
// request the model sees is byte-identical (State() carries the nudge then the real ask).
func TestRetryView_EmptySupersededExchangeOpeningKeepsRealUserAsk(t *testing.T) {
	sink := &recordingSink{}
	var views []domain.ConversationView
	cfg := emptyRecoveryWithCapture(t, sink, &views,
		fakeTool{name: "read_file", readOnly: true, result: "contents"})
	responder := scriptedResponder(t,
		emptyScript(),            // Exchange-opening empty reply — the recovery guard retries
		contentTurn("recovered"), // the retry pass; its bounded View() is what the capture observes
	)

	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	runExchange(t, a, "please implement the parser")

	if len(responder.requests()) != 2 {
		t.Fatalf("provider was called %d times, want 2 (empty draft, retry)", len(responder.requests()))
	}
	if !hasGuardFire(sink.events, guardEmptyResponseRecovery, guardActionRetry) {
		t.Fatal("the empty-response recovery guard did not retry — the empty-superseded path was never exercised")
	}
	if len(views) != 1 {
		t.Fatalf("captured %d retry-pass views, want 1", len(views))
	}
	cv := views[0]

	// The last user message the scanners key on is the REAL ask, not the recovery nudge —
	// without F2 the below-boundary insert evicts the real ask, leaving only the nudge in View().
	if msg, _, ok := cv.LastUser(); !ok || msg.Content != "please implement the parser" {
		t.Errorf("View() LastUser = %q (ok=%v), want the real user ask", msg.Content, ok)
	}
	// No committed message is missing from View(): the real ask is present.
	if convUserCount(cv, "please implement the parser") != 1 {
		t.Errorf("the committed user ask is missing from the bounded View() (len=%d)", cv.Len())
	}
	// Accepted F2 residual: the nudge is still VISIBLE as a mid-history user message before the
	// real ask — it just no longer evicts or shifts committed history.
	if convUserCount(cv, wave1Nudge) != 1 {
		t.Errorf("the recovery nudge is not visible in View() as the F2 residual expects (len=%d)", cv.Len())
	}

	// State() byte-identical: the retried request carries the nudge then the real ask, unchanged
	// by the View-only committedLen fix (native profile ⇒ wire messages == State().Messages).
	want := []stubllm.Message{
		{Role: "user", Content: wave1Nudge},
		{Role: "user", Content: "please implement the parser"},
	}
	if got := responder.requests()[1].Messages; !reflect.DeepEqual(got, want) {
		t.Errorf("retried request messages = %+v, want %+v", got, want)
	}
}

// TestRetryView_EmptySupersededToolContinuationKeepsToolResult: a tool-continuation turn (its
// request carries no domain system message) returns empty; the recovery nudge is prepended as a
// system message, shifting every index. With F2's boundary maintenance the retry pass's View()
// still ends at the newest tool result (ResultFor resolves it; no dangling assistant tool-call
// tail), and the model-facing retried request carries the full committed exchange in order.
func TestRetryView_EmptySupersededToolContinuationKeepsToolResult(t *testing.T) {
	sink := &recordingSink{}
	var views []domain.ConversationView
	ran := 0
	cfg := emptyRecoveryWithCapture(t, sink, &views,
		fakeTool{name: "read_file", readOnly: true, ran: &ran, result: "package a\nfunc F() {}"})
	responder := scriptedResponder(t,
		toolCallTurn("c1", "read_file", `{"path":"a.go"}`), // turn 0: a tool call commits assistant + tool result
		emptyScript(),            // turn 1: empty reply — the recovery guard retries
		contentTurn("recovered"), // the retry pass; its bounded View() is what the capture observes
	)

	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	runExchange(t, a, "read a.go")

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3 (tool call, empty draft, retry)", len(responder.requests()))
	}
	if ran != 1 {
		t.Errorf("read_file ran %d times, want 1", ran)
	}
	if !hasGuardFire(sink.events, guardEmptyResponseRecovery, guardActionRetry) {
		t.Fatal("the empty-response recovery guard did not retry — the tool-continuation empty path was never exercised")
	}
	if len(views) == 0 {
		t.Fatal("no retry-pass view captured")
	}
	cv := views[len(views)-1] // the turn-1 retry pass

	// View() still ends at the newest tool result — without F2 the system prepend shifts every
	// index and the frozen boundary evicts the tool result, leaving a dangling assistant tail.
	if last := cv.At(cv.Len() - 1); last.Role != domain.RoleTool || last.ToolCallID != "c1" {
		t.Errorf("View() ends at %+v, want the newest tool result (role tool, call c1)", last)
	}
	res, i, ok := cv.ResultFor("c1")
	if !ok || i != cv.Len()-1 || res.Content != "package a\nfunc F() {}" {
		t.Errorf("ResultFor(c1) in View() = %+v idx=%d (ok=%v), want the committed tool result last", res, i, ok)
	}

	// State() unchanged: the retried request leads with the prepended nudge, then the real ask,
	// the superseded assistant call and its tool result — in order.
	retried := responder.requests()[2].Messages
	gotRoles := make([]string, len(retried))
	for j, m := range retried {
		gotRoles[j] = m.Role
	}
	if want := []string{"system", "user", "assistant", "tool"}; !reflect.DeepEqual(gotRoles, want) {
		t.Errorf("retried request role sequence = %v, want %v", gotRoles, want)
	}
	if retried[0].Content != wave1Nudge {
		t.Errorf("retried request does not lead with the prepended nudge: %q", retried[0].Content)
	}
	if wireMessageIndex(retried, "user", "read a.go") < 0 {
		t.Errorf("the real user ask is missing from the retried request: %+v", retried)
	}
	if tc := retried[2].ToolCalls; len(tc) != 1 || tc[0].ID != "c1" {
		t.Errorf("committed assistant tool calls = %+v, want the c1 read call", tc)
	}
	if retried[3].ToolCallID != "c1" || retried[3].Content != "package a\nfunc F() {}" {
		t.Errorf("committed tool result = %+v, want c1's result", retried[3])
	}
}

// TestRetryView_DoubleEmptyRetryKeepsBoundary: two consecutive empty retries in one Turn each
// insert their nudge below the boundary; F2 advances committedLen on each, so after the
// accumulation the retry pass's View() still ends at the real user ask (multi-retry).
func TestRetryView_DoubleEmptyRetryKeepsBoundary(t *testing.T) {
	sink := &recordingSink{}
	var views []domain.ConversationView
	cfg := emptyRecoveryWithCapture(t, sink, &views,
		fakeTool{name: "read_file", readOnly: true, result: "contents"})
	responder := scriptedResponder(t,
		emptyScript(),            // attempt 0 empty → retry
		emptyScript(),            // attempt 1 empty → retry
		contentTurn("recovered"), // attempt 2 stands
	)

	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	runExchange(t, a, "please implement the parser")

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3 (two empty retries + recovery)", len(responder.requests()))
	}
	if n := guardFireCountFor(sink.events, guardEmptyResponseRecovery); n != 2 {
		t.Errorf("the empty-response recovery guard fired %d times, want 2 (both empty replies retried)", n)
	}
	if len(views) != 1 {
		t.Fatalf("captured %d retry-pass views, want 1", len(views))
	}
	cv := views[0]

	// The real ask is still the last user message after two below-boundary inserts.
	if msg, _, ok := cv.LastUser(); !ok || msg.Content != "please implement the parser" {
		t.Errorf("after two retries View() LastUser = %q (ok=%v), want the real user ask", msg.Content, ok)
	}
	// Both nudges are visible mid-history (the accepted F2 residual accumulates below the boundary).
	if n := convUserCount(cv, wave1Nudge); n != 2 {
		t.Errorf("View() carries %d recovery nudges, want 2 (both accumulated below the boundary)", n)
	}
}

// TestRetryView_StableSystemEmptySupersededToolContinuationKeepsToolResult is the
// `stable-system-message` twin of TestRetryView_EmptySupersededToolContinuationKeepsToolResult: the
// recovery nudge goes into a system message with the key on too, the tool result stays bare, and the
// retry pass's View() still ends at that tool result.
func TestRetryView_StableSystemEmptySupersededToolContinuationKeepsToolResult(t *testing.T) {
	sink := &recordingSink{}
	var views []domain.ConversationView
	const body = "package a\nfunc F() {}"
	cfg := emptyRecoveryWithCapture(t, sink, &views, fakeTool{name: "read_file", readOnly: true, result: body})
	cfg.StableSystemMessage = domain.StableSystemOn
	responder := scriptedResponder(t,
		toolCallTurn("c1", "read_file", `{"path":"a.go"}`),
		emptyScript(),
		contentTurn("recovered"),
	)

	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	runExchange(t, a, "read a.go")

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3 (tool call, empty draft, retry)", len(responder.requests()))
	}
	if len(views) == 0 {
		t.Fatal("no retry-pass view captured")
	}
	cv := views[len(views)-1]
	res, i, ok := cv.ResultFor("c1")
	if !ok || i != cv.Len()-1 || res.ContentBeforeRequestAdvice() != body {
		t.Errorf("ResultFor(c1) in View() = %+v idx=%d (ok=%v), want the committed tool result last", res, i, ok)
	}

	retried := responder.requests()[2].Messages
	gotRoles := make([]string, len(retried))
	for j, m := range retried {
		gotRoles[j] = m.Role
	}
	if want := []string{"system", "user", "assistant", "tool"}; !reflect.DeepEqual(gotRoles, want) {
		t.Fatalf("retried request role sequence = %v, want %v", gotRoles, want)
	}
	if retried[0].Content != wave1Nudge {
		t.Errorf("retried system message = %q, want the nudge %q", retried[0].Content, wave1Nudge)
	}
	if retried[3].Content != body {
		t.Errorf("retried tool result = %q, want it bare %q", retried[3].Content, body)
	}
}

// stableState is one of the three ways the `stable-system-message` tests drive the key.
type stableState struct {
	name        string
	key         bool
	bypassAfter bool
	wantStable  bool
}

var stableStates = []stableState{
	{name: "key on keeps the system text", key: true, wantStable: true},
	{name: "key off folds into the system text", key: false},
	{name: "Bypass switched on after construction folds as with the key off", key: true, bypassAfter: true},
}

// newStableAgent builds an Agent with the key as st sets it, switching Bypass on through
// SetReactions after construction when st asks.
func newStableAgent(t *testing.T, cfg domain.Config, responder *scriptedUpstream, st stableState) *Agent {
	t.Helper()
	cfg.StableSystemMessage = stableSystemMode(st.key)
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if st.bypassAfter {
		gen := a.Generation()
		gen.Bypass = true
		if err := a.SetReactions(gen); err != nil {
			t.Fatalf("SetReactions(Bypass on): %v", err)
		}
	}
	return a
}

// deferOnToolCall is an observe Reaction (on under Bypass) that defers text onto the next request
// whenever a reply asks for a tool — the deferred correction a post-response Reaction queues.
func deferOnToolCall(id, text string) domain.Reaction {
	return domain.Reaction{
		ID:     id,
		Origin: domain.OriginEngine,
		Class:  domain.ClassObserve,
		On:     []domain.Moment{domain.MomentPostResponse},
		Handler: domain.PostResponseFunc(func(_ context.Context, resp *domain.Response) (domain.Outcome, error) {
			if len(resp.ToolCalls()) == 0 {
				return domain.Outcome{}, nil
			}
			return domain.Outcome{Defer: text}, nil
		}),
	}
}

// wireSystemText is the content of a wire request's first system message, or "" when it has none.
func wireSystemText(msgs []stubllm.Message) string {
	for _, m := range msgs {
		if m.Role == "system" {
			return m.Content
		}
	}
	return ""
}

// With `stable-system-message` on, a deferred correction on a tool-result tail rides that result as a
// correction note, while an empty reply's nudge goes into the system message of the retried request
// alone: every other request, the one after the retry included, carries the first request's system
// text byte for byte. Key off — or Bypass switched on after construction — both fold into the system
// message, as before the key existed.
func TestStableSystem_EmptyReplyNudgeAloneReachesTheSystemText(t *testing.T) {
	const deferText = "remember the workspace root"
	for _, st := range stableStates {
		t.Run(st.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
			cfg.SystemPrompt = "You are a test agent."
			cfg.Reactions = []domain.Reaction{deferOnToolCall("defer-probe", deferText)}
			responder := scriptedResponder(t,
				toolCallTurn("c1", "read_file", `{"path":"a.go"}`),
				emptyScript(),
				toolCallTurn("c2", "read_file", `{"path":"b.go"}`),
				contentTurn("done"),
			)
			a := newStableAgent(t, cfg, responder, st)

			runExchange(t, a, "read a.go")

			reqs := responder.requests()
			if len(reqs) != 4 {
				t.Fatalf("provider was called %d times, want 4 (tool call, empty draft, retry, the turn after it)", len(reqs))
			}
			system := wireSystemText(reqs[0].Messages)
			if system == "" {
				t.Fatal("the first request carries no system message — the configured prompt is missing")
			}
			deferred, retried := reqs[1].Messages, reqs[2].Messages
			deferredTail, retriedTail := deferred[len(deferred)-1], retried[len(retried)-1]
			if !st.wantStable {
				if got, want := wireSystemText(deferred), system+"\n\n"+deferText; got != want {
					t.Errorf("deferred request's system text = %q, want the correction folded in %q", got, want)
				}
				if got, want := wireSystemText(retried), system+"\n\n"+deferText+"\n\n"+wave1Nudge; got != want {
					t.Errorf("retried request's system text = %q, want both folded in %q", got, want)
				}
				if retriedTail.Content != "contents" {
					t.Errorf("retried tool result = %q, want it bare", retriedTail.Content)
				}
				return
			}
			for i, want := range []string{system, system, system + "\n\n" + wave1Nudge, system} {
				if got := wireSystemText(reqs[i].Messages); got != want {
					t.Errorf("request %d system text = %q, want %q", i, got, want)
				}
			}
			note := domain.RenderEngineNote(domain.CorrectionNoteTopic, deferText)
			if deferredTail.Role != "tool" || deferredTail.Content != "contents"+note {
				t.Errorf("deferred request's tail = %+v, want the tool result carrying the correction note", deferredTail)
			}
			if want := "contents" + note; retriedTail.Content != want {
				t.Errorf("retried tool result = %q, want the deferred correction alone on it %q", retriedTail.Content, want)
			}
		})
	}
}

// A capped request (the wrap-up Turn) with a deferred correction under `stable-system-message`:
// the correction rides the tool result ahead of the wrap-up directive, which still ends the tail,
// and nothing reaches the system message.
func TestStableSystem_DeferredCorrectionStaysAheadOfTheWrapUpDirective(t *testing.T) {
	const deferText = "remember the workspace root"
	sink := &recordingSink{}
	cfg := subAgentConfig(sink, domain.ModeAskBefore, fakeTool{name: "read_thing", readOnly: true, result: "package main"})
	cfg.SystemPrompt = "You are a test agent."
	cfg.StableSystemMessage = domain.StableSystemOn
	a, err := newAgent(cfg, echoResponder(t, "done"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	withBounds(a, testBounds{steps: 3})
	a.turns.capped()
	a.conv.Append(domain.Message{Role: domain.RoleUser, Content: "trawl the repo"})
	a.conv.Append(domain.Message{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c1", Tool: "read_thing", Arguments: json.RawMessage(`{}`)}}})
	a.conv.Append(domain.Message{Role: domain.RoleTool, ToolCallID: "c1", Content: "package main"})
	a.conv.Defer(deferText)

	req, _ := a.buildRequest(1)

	msgs := req.State().Messages
	tail := msgs[len(msgs)-1]
	wrapUp := domain.RenderEngineNote(wrapUpNoteTopic, a.wrapUpDirective())
	if want := "package main" + domain.RenderEngineNote(domain.CorrectionNoteTopic, deferText) + wrapUp; tail.Content != want {
		t.Errorf("tail = %q, want the correction note, then the wrap-up directive last %q", tail.Content, want)
	}
	if !strings.HasSuffix(tail.Content, domain.EngineNoteFenceClosePrefix+wrapUpNoteTopic+"]") {
		t.Errorf("tail = %q, want it to end in the wrap-up fence", tail.Content)
	}
	if sys := msgs[0]; sys.Role != domain.RoleSystem || strings.Contains(sys.Content, deferText) {
		t.Errorf("system message = %+v, want it free of the correction", sys)
	}
}
