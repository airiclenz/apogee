package agent

// The retry-in-place corrective exchange (R1, phase-4-review-fixes item 1): an
// Outcome{Retry, Inject} post-response decision re-streams the corrected request in the same
// Turn — the loop appends the superseded reply's text as an assistant message and then the
// correction to the in-flight request, request-scoped, never committed to history. The
// superseded reply's tool calls never ride it: no tool result answers them, and a strict
// provider rejects an unanswered tool call (HTTP 400). These tests drive the seam end-to-end
// through a scripted upstream and assert the shape of every provider request the retry sent
// off its request log.

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// scriptedRetryReaction returns a Retry Outcome with injects[n] on its n-th invocation, then lets
// the response stand — distinct per-attempt texts prove corrections accumulate.
func scriptedRetryReaction(calls *int, injects ...string) domain.Reaction {
	return postResponseReaction("scripted_retry", func(context.Context, *domain.Response) (domain.Outcome, error) {
		i := *calls
		*calls++
		if i >= len(injects) {
			return domain.Outcome{}, nil
		}
		return domain.Outcome{Retry: true, Inject: injects[i]}, nil
	})
}

// alwaysRetryReaction retries with the same correction on every response — the cap driver.
func alwaysRetryReaction(inject string) domain.Reaction {
	return postResponseReaction("always_retry", func(context.Context, *domain.Response) (domain.Outcome, error) {
		return domain.Outcome{Retry: true, Inject: inject}, nil
	})
}

// postResponseReaction wraps a post-response handler as an engine-origin shape-view Reaction —
// the shape every armed post-response double in this package takes.
func postResponseReaction(id string, fn domain.PostResponseFunc) domain.Reaction {
	return domain.Reaction{
		ID:      id,
		Origin:  domain.OriginEngine,
		Class:   domain.ClassShapeView,
		On:      []domain.Moment{domain.MomentPostResponse},
		Handler: fn,
	}
}

// draftWithToolCall is a turn that emits narration content plus one native tool call —
// the superseded draft whose text rides the retried request and whose call does not.
func draftWithToolCall(text, id, name, args string) stubllm.Turn {
	turn := toolCallTurn(id, name, args)
	turn.Text = text
	return turn
}

// retryReactionConfig arms one post-response Reaction on a base Config.
func retryReactionConfig(t *testing.T, sink domain.EventSink, r domain.Reaction) domain.Config {
	t.Helper()
	cfg := baseConfig(sink)
	cfg.Reactions = []domain.Reaction{r}
	return cfg
}

// driveExchange constructs the Agent, submits text, and drives the Exchange to completion.
func driveExchange(t *testing.T, cfg domain.Config, responder provider.Responder, text string) *Agent {
	t.Helper()
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: text}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return a
}

// wireMessageIndex returns the index of the first wire message with role and content, or -1.
func wireMessageIndex(msgs []stubllm.Message, role, content string) int {
	for i, m := range msgs {
		if m.Role == role && m.Content == content {
			return i
		}
	}
	return -1
}

// wireRoleCount counts the wire messages carrying role.
func wireRoleCount(msgs []stubllm.Message, role string) int {
	n := 0
	for _, m := range msgs {
		if m.Role == role {
			n++
		}
	}
	return n
}

// TestRetryExchange_CarriesSupersededAssistantAndCorrection: a draft with narration + a
// tool call is retried with a correction → the second provider request carries the
// superseded assistant message — its text, without the draft's unanswered tool call —
// followed immediately by the user-role correction, and the committed history carries
// neither. The lookup tool is on the menu because the wire is what is read: the provider
// projects an assistant message's tool calls onto a request only when the request offers
// native tools (formatMessage), so a dropped call is proved dropped, not merely unprojected.
func TestRetryExchange_CarriesSupersededAssistantAndCorrection(t *testing.T) {
	sink := &recordingSink{}
	calls := 0
	cfg := retryReactionConfig(t, sink, scriptedRetryReaction(&calls, "use the tool correctly"))
	cfg.Tools = configWithTools(sink, fakeTool{name: "lookup", readOnly: true, result: "42"}).Tools
	responder := scriptedResponder(t,
		draftWithToolCall("narration first", "c1", "lookup", `{"q":"x"}`),
		contentTurn("fixed"),
	)

	a := driveExchange(t, cfg, responder, "go")

	if len(responder.requests()) != 2 {
		t.Fatalf("provider was called %d times, want 2", len(responder.requests()))
	}
	second := responder.requests()[1].Messages
	ai := wireMessageIndex(second, "assistant", "narration first")
	if ai < 0 {
		t.Fatalf("retried request carries no superseded assistant message: %+v", second)
	}
	if tc := second[ai].ToolCalls; len(tc) != 0 {
		t.Errorf("superseded assistant tool calls = %+v, want none (no tool result answers them)", tc)
	}
	assertToolCallsAnswered(t, second)
	if ci := wireMessageIndex(second, "user", "use the tool correctly"); ci != ai+1 {
		t.Errorf("correction at index %d, want %d (immediately after the superseded assistant)", ci, ai+1)
	}

	// Request-scoped, never committed: the history holds only the user message and the
	// retried final response.
	if got := a.conv.Len(); got != 2 {
		t.Errorf("committed history has %d messages, want 2 (user + final assistant)", got)
	}
	if me, ok := lastMessageEvent(sink.events); !ok || me.Text != "fixed" {
		t.Errorf("final MessageEvent = %+v (ok=%v), want the retried %q", me, ok, "fixed")
	}
}

// TestRetryExchange_EmptySupersededAppendsOnlyCorrection: a wholly empty draft (no text,
// no calls) retried with a correction appends only the user-role correction — no
// superseded assistant message rides the retried request.
func TestRetryExchange_EmptySupersededAppendsOnlyCorrection(t *testing.T) {
	sink := &recordingSink{}
	calls := 0
	cfg := retryReactionConfig(t, sink, scriptedRetryReaction(&calls, "say something"))
	responder := scriptedResponder(t,
		stubllm.Turn{}, // the wholly empty draft
		contentTurn("recovered"),
	)

	driveExchange(t, cfg, responder, "go")

	if len(responder.requests()) != 2 {
		t.Fatalf("provider was called %d times, want 2", len(responder.requests()))
	}
	second := responder.requests()[1].Messages
	if n := wireRoleCount(second, "assistant"); n != 0 {
		t.Errorf("retried request carries %d assistant messages, want 0 (empty superseded response)", n)
	}
	if wireMessageIndex(second, "user", "say something") < 0 {
		t.Errorf("retried request carries no correction: %+v", second)
	}
}

// TestRetryExchange_EmptyInjectIsBareRestream: an Outcome{Retry} with no Inject re-streams
// the request untouched — byte-identical to the superseded attempt's request.
func TestRetryExchange_EmptyInjectIsBareRestream(t *testing.T) {
	sink := &recordingSink{}
	calls := 0
	cfg := retryReactionConfig(t, sink, scriptedRetryReaction(&calls, ""))
	responder := scriptedResponder(t,
		contentTurn("draft"),
		contentTurn("final"),
	)

	driveExchange(t, cfg, responder, "go")

	if len(responder.requests()) != 2 {
		t.Fatalf("provider was called %d times, want 2", len(responder.requests()))
	}
	first, second := responder.requests()[0], responder.requests()[1]
	if !reflect.DeepEqual(first.Messages, second.Messages) || !reflect.DeepEqual(first.Tools, second.Tools) {
		t.Errorf("an Inject-less retry altered the request:\nfirst:  %+v\nsecond: %+v", first, second)
	}
}

// TestRetryExchange_CorrectionsAccumulateAcrossRetries: two correction retries in one Turn
// → the third request carries both superseded exchanges in order (the sim's escalating
// re-asks).
func TestRetryExchange_CorrectionsAccumulateAcrossRetries(t *testing.T) {
	sink := &recordingSink{}
	calls := 0
	cfg := retryReactionConfig(t, sink, scriptedRetryReaction(&calls, "fix one", "fix two"))
	responder := scriptedResponder(t,
		contentTurn("draft one"),
		contentTurn("draft two"),
		contentTurn("final"),
	)

	driveExchange(t, cfg, responder, "go")

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3", len(responder.requests()))
	}
	third := responder.requests()[2].Messages
	d1 := wireMessageIndex(third, "assistant", "draft one")
	f1 := wireMessageIndex(third, "user", "fix one")
	d2 := wireMessageIndex(third, "assistant", "draft two")
	f2 := wireMessageIndex(third, "user", "fix two")
	if d1 < 0 || f1 < 0 || d2 < 0 || f2 < 0 {
		t.Fatalf("third request is missing part of the accumulated exchange (indices %d/%d/%d/%d): %+v",
			d1, f1, d2, f2, third)
	}
	if !(d1 < f1 && f1 < d2 && d2 < f2) {
		t.Errorf("accumulated exchange out of order: draft one=%d fix one=%d draft two=%d fix two=%d",
			d1, f1, d2, f2)
	}
}

// TestRetryExchange_CapPassesLastResponseThrough: an always-retrying hook stops at
// maxPostResponseRetries — no further append, no further Upstream call — and the last
// response passes through to the committed history.
func TestRetryExchange_CapPassesLastResponseThrough(t *testing.T) {
	sink := &recordingSink{}
	cfg := retryReactionConfig(t, sink, alwaysRetryReaction("try again"))
	responder := scriptedResponder(t,
		contentTurn("r1"),
		contentTurn("r2"),
		contentTurn("r3"),
		contentTurn("r4"),
	)

	a := driveExchange(t, cfg, responder, "go")

	if len(responder.requests()) != maxPostResponseRetries+1 {
		t.Fatalf("provider was called %d times, want %d (the retry cap)",
			len(responder.requests()), maxPostResponseRetries+1)
	}
	last := responder.requests()[maxPostResponseRetries].Messages
	if n := wireRoleCount(last, "assistant"); n != maxPostResponseRetries {
		t.Errorf("last request carries %d superseded assistant messages, want %d (no append past the cap)",
			n, maxPostResponseRetries)
	}
	if me, ok := lastMessageEvent(sink.events); !ok || me.Text != "r4" {
		t.Errorf("final MessageEvent = %+v (ok=%v), want the passed-through %q", me, ok, "r4")
	}
	if got := a.conv.Len(); got != 2 {
		t.Errorf("committed history has %d messages, want 2 (user + final assistant)", got)
	}
}

// loopDirectiveOpening is the part of the tool-loop breaker's directive that names the repeated
// call (internal/floor/prompts/loop-header.txt) for the read_file repeat loopRepeatTurns scripts.
const loopDirectiveOpening = "you just called [read_file]"

// loopRepeatTurns scripts a read_file call, its identical repeat — the reply the tool-loop breaker
// retries — and a final answer.
func loopRepeatTurns() []stubllm.Turn {
	return []stubllm.Turn{
		toolCallTurn("c1", "read_file", `{"path":"a.go"}`),
		toolCallTurn("c2", "read_file", `{"path":"a.go"}`),
		contentTurn("done"),
	}
}

// readFileConfig is a stock config offering one read-only read_file tool.
func readFileConfig(sink domain.EventSink) domain.Config {
	return configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "package a"})
}

// retryOnCallReaction retries, once and with inject, the first response that issues a tool call
// with id — so a calls-only draft placed after a committed tool result is what gets superseded.
func retryOnCallReaction(id, inject string) domain.Reaction {
	fired := false
	return postResponseReaction("retry_on_call", func(_ context.Context, resp *domain.Response) (domain.Outcome, error) {
		issued := slices.ContainsFunc(resp.ToolCalls(), func(c domain.ToolCall) bool { return c.ID == id })
		if fired || !issued {
			return domain.Outcome{}, nil
		}
		fired = true
		return domain.Outcome{Retry: true, Inject: inject}, nil
	})
}

// assertToolCallsAnswered fails t when an assistant message's tool call is not answered by a tool
// message before the next non-tool message — the pairing a strict Chat Completions or Messages
// provider requires of every request, and refuses with HTTP 400 when it is broken.
func assertToolCallsAnswered(t *testing.T, msgs []stubllm.Message) {
	t.Helper()
	for i, m := range msgs {
		answered := map[string]bool{}
		for _, next := range msgs[i+1:] {
			if next.Role != "tool" {
				break
			}
			answered[next.ToolCallID] = true
		}
		for _, call := range m.ToolCalls {
			if !answered[call.ID] {
				t.Errorf("message %d's tool call %q has no tool result before the next message: %+v", i, call.ID, msgs)
			}
		}
	}
}

// assertCorrectionOnToolTail fails t unless the request ends in the tool result answering callID,
// that result still holding its own output and now also the correction as an engine note.
func assertCorrectionOnToolTail(t *testing.T, msgs []stubllm.Message, callID, output, correction string) {
	t.Helper()
	tail := msgs[len(msgs)-1]
	if tail.Role != "tool" || tail.ToolCallID != callID {
		t.Fatalf("request ends in %s message answering %q, want the tool result answering %q: %+v",
			tail.Role, tail.ToolCallID, callID, msgs)
	}
	if !strings.Contains(tail.Content, output) || !strings.Contains(tail.Content, correction) {
		t.Errorf("tool-result tail = %q, want its output %q and the correction %q", tail.Content, output, correction)
	}
}

// TestRetryExchange_LoopBreakerRetryAnswersEveryToolCall: the tool-loop breaker retries an
// identical repeat on a stock config → the retried request holds no assistant tool call without a
// following tool result, and the directive still reaches the model.
func TestRetryExchange_LoopBreakerRetryAnswersEveryToolCall(t *testing.T) {
	sink := &recordingSink{}
	responder := scriptedResponder(t, loopRepeatTurns()...)

	driveExchange(t, readFileConfig(sink), responder, "read a.go")

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3 (call, repeat, retry)", len(responder.requests()))
	}
	if n := guardFireCountFor(sink.events, guardToolLoopBreaker); n != 1 {
		t.Fatalf("the loop breaker fired %d times, want 1", n)
	}
	retried := responder.requests()[2].Messages
	assertToolCallsAnswered(t, retried)
	if wireMessageContaining(retried, loopDirectiveOpening) < 0 {
		t.Errorf("the retried request carries no loop directive: %+v", retried)
	}
}

// TestRetryExchange_RepairRetryAnswersEveryToolCall: tool-call repair retries a call to an unknown
// tool placed after a committed tool result → the retried request holds no unanswered tool call,
// and the correction rides it.
func TestRetryExchange_RepairRetryAnswersEveryToolCall(t *testing.T) {
	sink := &recordingSink{}
	cfg := configWithTools(sink, fakeTool{name: "lookup", readOnly: true, result: "42"})
	responder := scriptedResponder(t,
		toolCallTurn("c1", "lookup", `{"q":1}`),
		toolCallTurn("c2", "frobnicate", `{}`), // not in the menu — the guard repairs
		toolCallTurn("c3", "lookup", `{"q":2}`),
		contentTurn("done"),
	)

	driveExchange(t, cfg, responder, "look it up")

	if len(responder.requests()) != 4 {
		t.Fatalf("provider was called %d times, want 4 (call, bad call, retry, final)", len(responder.requests()))
	}
	retried := responder.requests()[2].Messages
	assertToolCallsAnswered(t, retried)
	if wireMessageContaining(retried, "Your previous tool call had errors") < 0 {
		t.Errorf("the retried request carries no repair correction: %+v", retried)
	}
}

// TestRetryExchange_CallsOnlySupersededRidesTheToolResult: a superseded reply with tool calls and
// no text appends no assistant message; the correction lands on the tool-result tail as an engine
// note, so the request still ends in that result.
func TestRetryExchange_CallsOnlySupersededRidesTheToolResult(t *testing.T) {
	const correction = "use the result you already have"
	sink := &recordingSink{}
	cfg := retryReactionConfig(t, sink, retryOnCallReaction("c2", correction))
	cfg.Tools = configWithTools(sink, fakeTool{name: "lookup", readOnly: true, result: "42"}).Tools
	responder := scriptedResponder(t,
		toolCallTurn("c1", "lookup", `{"q":1}`),
		toolCallTurn("c2", "lookup", `{"q":2}`), // the calls-only draft the reaction supersedes
		contentTurn("done"),
	)

	driveExchange(t, cfg, responder, "look it up")

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3", len(responder.requests()))
	}
	before, retried := responder.requests()[1].Messages, responder.requests()[2].Messages
	if got, want := wireRoleCount(retried, "assistant"), wireRoleCount(before, "assistant"); got != want {
		t.Errorf("retried request carries %d assistant messages, want %d (no superseded message)", got, want)
	}
	assertCorrectionOnToolTail(t, retried, "c1", "42", correction)
	if ci := wireMessageContaining(retried, correction); ci != len(retried)-1 {
		t.Errorf("correction found at index %d, want only on the tail %d", ci, len(retried)-1)
	}
}

// TestRetryExchange_CallsOnlyCorrectionKeepsTheSystemMessage: on a stock config
// (`stable-system-message` off) and under Bypass alike, the loop breaker's correction after a
// calls-only repeat rides the tool-result tail, and the system message is byte-identical to the
// one the request before the retry carried — never folded into.
func TestRetryExchange_CallsOnlyCorrectionKeepsTheSystemMessage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bypass bool
	}{
		{name: "stock config"},
		{name: "Bypass", bypass: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := readFileConfig(sink)
			cfg.Bypass = tc.bypass
			responder := scriptedResponder(t, loopRepeatTurns()...)

			driveExchange(t, cfg, responder, "read a.go")

			if len(responder.requests()) != 3 {
				t.Fatalf("provider was called %d times, want 3", len(responder.requests()))
			}
			before, retried := responder.requests()[1].Messages, responder.requests()[2].Messages
			assertCorrectionOnToolTail(t, retried, "c1", "package a", loopDirectiveOpening)
			if got, want := wireSystemText(retried), wireSystemText(before); got != want {
				t.Errorf("system message changed across the retry:\nbefore: %q\nafter:  %q", want, got)
			}
		})
	}
}

// TestRetryExchange_CallsOnlyCorrectionAfterAnInterjection: an Interjection, then an identical
// repeat that fires the loop breaker → the request ends in the human's interjection, so the
// correction takes the user-tail placement, before the Exchange's opening ask (behind every tool
// turn) as intended, and the request holds no unanswered tool call.
func TestRetryExchange_CallsOnlyCorrectionAfterAnInterjection(t *testing.T) {
	const interjection = "and keep it short"
	sink := &recordingSink{}
	responder := scriptedResponder(t, loopRepeatTurns()...)
	a, err := newAgent(readFileConfig(sink), responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	stepOnce(t, a, "read a.go")
	if err := a.Interject(context.Background(), domain.UserInput{Text: interjection}); err != nil {
		t.Fatalf("Interject: %v", err)
	}
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3", len(responder.requests()))
	}
	if n := guardFireCountFor(sink.events, guardToolLoopBreaker); n != 1 {
		t.Fatalf("the loop breaker fired %d times, want 1", n)
	}
	retried := responder.requests()[2].Messages
	assertToolCallsAnswered(t, retried)
	directive := wireMessageContaining(retried, loopDirectiveOpening)
	ask := wireMessageIndex(retried, "user", "read a.go")
	if directive < 0 || ask < 0 || directive >= ask {
		t.Errorf("directive at %d, opening ask at %d — want the directive before the ask: %+v", directive, ask, retried)
	}
	if last := retried[len(retried)-1]; last.Role != "user" || last.Content != interjection {
		t.Errorf("request ends in %+v, want the interjection", last)
	}
}

// TestRetryExchange_CallsOnlyCorrectionAfterATextRetry: a text+calls retry, then a calls-only retry
// → the request ends in the first retry's correction, so the second correction takes the user-tail
// placement — immediately before that correction, the newest user message, as intended — and the
// request holds no unanswered tool call.
func TestRetryExchange_CallsOnlyCorrectionAfterATextRetry(t *testing.T) {
	sink := &recordingSink{}
	calls := 0
	cfg := retryReactionConfig(t, sink, scriptedRetryReaction(&calls, "fix one", "fix two"))
	cfg.Tools = configWithTools(sink, fakeTool{name: "lookup", readOnly: true, result: "42"}).Tools
	responder := scriptedResponder(t,
		draftWithToolCall("draft one", "c1", "lookup", `{"q":"x"}`),
		toolCallTurn("c2", "lookup", `{"q":"y"}`), // the calls-only second draft
		contentTurn("final"),
	)

	driveExchange(t, cfg, responder, "go")

	if len(responder.requests()) != 3 {
		t.Fatalf("provider was called %d times, want 3", len(responder.requests()))
	}
	third := responder.requests()[2].Messages
	assertToolCallsAnswered(t, third)
	f2 := wireMessageIndex(third, "user", "fix two")
	ask := wireMessageIndex(third, "user", "go")
	d1 := wireMessageIndex(third, "assistant", "draft one")
	f1 := wireMessageIndex(third, "user", "fix one")
	if f2 < 0 || ask < 0 || d1 < 0 || f1 < 0 {
		t.Fatalf("third request is missing part of the exchange (fix two=%d go=%d draft one=%d fix one=%d): %+v",
			f2, ask, d1, f1, third)
	}
	if !(ask < d1 && d1 < f2 && f2 == f1-1) {
		t.Errorf("exchange out of order: go=%d draft one=%d fix two=%d fix one=%d, want fix two just before fix one",
			ask, d1, f2, f1)
	}
}
