package agent

import (
	"context"
	"encoding/json"
	"iter"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
)

// scriptedDeltas is the collector's fake: it plays one fixed Delta script for every request.
type scriptedDeltas []provider.Delta

func (s scriptedDeltas) Stream(context.Context, provider.Request) iter.Seq[provider.Delta] {
	return func(yield func(provider.Delta) bool) {
		for _, d := range s {
			if !yield(d) {
				return
			}
		}
	}
}

// TestCollectCompletionFoldsEveryDeltaKind pins what the one Delta collector returns for each
// shape a stream can take — content, the two reasoning channels, the opaque signed reasoning
// blocks bound to the requested model, tool calls, the terminal Done
// with its accounting and served model, and the three fault classes — and that every Delta reached
// the observer in wire order before the fold. The delimited-profile row is the strip: the inline
// span leaves the content and joins the Upstream-split channel behind it (joinThinking), so no
// caller strips again.
func TestCollectCompletionFoldsEveryDeltaKind(t *testing.T) {
	t.Parallel()

	usage := provider.Usage{PromptTokens: 12, CompletionTokens: 7, TotalTokens: 19}
	call := provider.ToolCall{ID: "c1", Type: "function"}
	call.Function.Name = "read_file"
	call.Function.Arguments = `{"path":"a.go"}`

	cases := []struct {
		name      string
		delimited bool
		deltas    scriptedDeltas
		want      completion
	}{
		{
			name: "content and native reasoning end on Done with accounting",
			deltas: scriptedDeltas{
				{Kind: provider.DeltaThinking, Thinking: "plan"},
				{Kind: provider.DeltaContent, Content: "hel"},
				{Kind: provider.DeltaContent, Content: "lo"},
				{Kind: provider.DeltaDone, FinishReason: "stop", Usage: &usage, Model: "served-model"},
			},
			want: completion{content: "hello", thinking: "plan", finish: domain.FinishStop, usage: &usage, served: "served-model"},
		},
		{
			name: "signed reasoning blocks are kept opaque in wire order beside the requested model",
			deltas: scriptedDeltas{
				{Kind: provider.DeltaThinking, Thinking: "plan"},
				{Kind: provider.DeltaThinkingBlock, ThinkingBlock: json.RawMessage(`{"type":"thinking","thinking":"plan","signature":"s"}`)},
				{Kind: provider.DeltaThinkingBlock, ThinkingBlock: json.RawMessage(`{"type":"redacted_thinking","data":"d"}`)},
				{Kind: provider.DeltaContent, Content: "ok"},
				{Kind: provider.DeltaDone, FinishReason: "stop"},
			},
			want: completion{content: "ok", thinking: "plan", finish: domain.FinishStop, requested: "claude-x", thinkingBlocks: []json.RawMessage{
				json.RawMessage(`{"type":"thinking","thinking":"plan","signature":"s"}`),
				json.RawMessage(`{"type":"redacted_thinking","data":"d"}`),
			}},
		},
		{
			name: "tool calls are kept in order and a nil call is skipped",
			deltas: scriptedDeltas{
				{Kind: provider.DeltaToolCall, ToolCall: &call},
				{Kind: provider.DeltaToolCall},
				{Kind: provider.DeltaDone, FinishReason: "tool_calls"},
			},
			want: completion{toolCalls: []provider.ToolCall{call}, finish: domain.FinishReason("tool_calls")},
		},
		{
			name:      "an inline reasoning span is stripped and joined behind the split channel",
			delimited: true,
			deltas: scriptedDeltas{
				{Kind: provider.DeltaThinking, Thinking: "upstream"},
				{Kind: provider.DeltaContent, Content: "<think>inline</think>visible"},
				{Kind: provider.DeltaDone, FinishReason: "length"},
			},
			want: completion{content: "visible", thinking: "upstream\n\ninline", finish: domain.FinishLength},
		},
		{
			name: "a transient fault is failed and retryable, never overflow",
			deltas: scriptedDeltas{
				{Kind: provider.DeltaContent, Content: "partial"},
				{Kind: provider.DeltaError, Err: "502 bad gateway", Retryable: true},
			},
			want: completion{content: "partial", failed: true, retryable: true, errMsg: "502 bad gateway"},
		},
		{
			name:   "a plain fault is failed and neither retryable nor overflow",
			deltas: scriptedDeltas{{Kind: provider.DeltaError, Err: "boom"}},
			want:   completion{failed: true, errMsg: "boom"},
		},
		{
			name:   "a context overflow is failed and overflow",
			deltas: scriptedDeltas{{Kind: provider.DeltaContextOverflow, Err: "prompt too long"}},
			want:   completion{failed: true, overflow: true, errMsg: "prompt too long"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := baseConfig(&recordingSink{})
			if tc.delimited {
				cfg.Profile = domain.ModelProfile{
					Thinking: domain.ThinkingProfile{Style: domain.ThinkingDelimited, Start: "<think>", End: "</think>"},
				}
			}
			a, err := newAgent(cfg, tc.deltas)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			var seen []provider.DeltaKind

			got := a.collectCompletion(context.Background(), provider.Request{Model: "claude-x"}, func(d provider.Delta) bool {
				seen = append(seen, d.Kind)
				return false
			})

			if got.content != tc.want.content || got.thinking != tc.want.thinking || got.finish != tc.want.finish ||
				got.served != tc.want.served || got.failed != tc.want.failed || got.overflow != tc.want.overflow ||
				got.retryable != tc.want.retryable || got.cut || got.errMsg != tc.want.errMsg {
				t.Errorf("completion = %+v, want %+v", got, tc.want)
			}
			if len(got.thinkingBlocks) > 0 && got.requested != tc.want.requested {
				t.Errorf("requested = %q, want %q (the model the blocks are bound to)", got.requested, tc.want.requested)
			}
			if !reflect.DeepEqual(got.thinkingBlocks, tc.want.thinkingBlocks) {
				t.Errorf("thinkingBlocks = %s, want %s", got.thinkingBlocks, tc.want.thinkingBlocks)
			}
			if (got.usage == nil) != (tc.want.usage == nil) || (got.usage != nil && *got.usage != *tc.want.usage) {
				t.Errorf("usage = %v, want %v", got.usage, tc.want.usage)
			}
			if len(got.toolCalls) != len(tc.want.toolCalls) {
				t.Fatalf("tool calls = %d, want %d", len(got.toolCalls), len(tc.want.toolCalls))
			}
			for i := range got.toolCalls {
				if got.toolCalls[i].ID != tc.want.toolCalls[i].ID || got.toolCalls[i].Function.Name != tc.want.toolCalls[i].Function.Name {
					t.Errorf("tool call %d = %+v, want %+v", i, got.toolCalls[i], tc.want.toolCalls[i])
				}
			}
			if len(seen) != len(tc.deltas) {
				t.Fatalf("observer saw %d deltas, want every one of %d", len(seen), len(tc.deltas))
			}
			for i, kind := range seen {
				if kind != tc.deltas[i].Kind {
					t.Errorf("observer delta %d = %q, want %q (wire order)", i, kind, tc.deltas[i].Kind)
				}
			}
		})
	}
}

// TestCollectCompletionWithoutObserverIsSilent pins the summarizer's use: a nil observer is
// accepted and the collector itself emits nothing — accounting and transcript events are the
// caller's, never recorded inside the fold.
func TestCollectCompletionWithoutObserverIsSilent(t *testing.T) {
	t.Parallel()

	sink := &recordingSink{}
	usage := provider.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}
	a, err := newAgent(baseConfig(sink), scriptedDeltas{
		{Kind: provider.DeltaContent, Content: "quiet"},
		{Kind: provider.DeltaDone, FinishReason: "stop", Usage: &usage},
	})
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	got := a.collectCompletion(context.Background(), provider.Request{}, nil)

	if got.content != "quiet" || got.usage == nil || *got.usage != usage {
		t.Errorf("completion = %+v, want the content and the returned usage", got)
	}
	if len(sink.events) != 0 {
		t.Errorf("events = %d, want none: the collector records nothing", len(sink.events))
	}
}

// contextProbe plays a Delta script and keeps the context it was streamed over, so a test can see
// whether the collector ended the request.
type contextProbe struct {
	scriptedDeltas
	streamed context.Context
}

func (p *contextProbe) Stream(ctx context.Context, req provider.Request) iter.Seq[provider.Delta] {
	p.streamed = ctx
	return p.scriptedDeltas.Stream(ctx, req)
}

// TestCollectCompletionStopEndsTheReply pins an observer's stop on the second reasoning Delta: the
// completion holds the text up to and including it and reads cut, never failed; the request's
// context ends while the caller's stays live; and of whatever the provider still yields — a fault
// from the cancel, or a Done that was already buffered — only the attempt reaches the observer.
func TestCollectCompletionStopEndsTheReply(t *testing.T) {
	t.Parallel()

	usage := provider.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}
	call := provider.ToolCall{ID: "c1", Type: "function"}
	attempt := provider.Delta{Kind: provider.DeltaAttempt, Attempt: &provider.Attempt{}}
	cases := []struct {
		name      string
		delimited bool
		before    scriptedDeltas // up to and including the second reasoning Delta
		after     scriptedDeltas
		want      completion
	}{
		{
			name: "the cancel's own fault is dropped",
			before: scriptedDeltas{
				{Kind: provider.DeltaThinking, Thinking: "one "},
				{Kind: provider.DeltaThinking, Thinking: "two"},
			},
			after: scriptedDeltas{
				attempt,
				{Kind: provider.DeltaError, Err: "context canceled", Retryable: true},
			},
			want: completion{thinking: "one two"},
		},
		{
			name: "a reply already buffered to its Done is dropped",
			before: scriptedDeltas{
				{Kind: provider.DeltaThinking, Thinking: "one "},
				{Kind: provider.DeltaThinking, Thinking: "two"},
			},
			after: scriptedDeltas{
				{Kind: provider.DeltaThinking, Thinking: " three"},
				{Kind: provider.DeltaThinkingBlock, ThinkingBlock: json.RawMessage(`{"type":"thinking"}`)},
				{Kind: provider.DeltaContent, Content: "late"},
				{Kind: provider.DeltaToolCall, ToolCall: &call},
				attempt,
				{Kind: provider.DeltaDone, FinishReason: "stop", Usage: &usage, Model: "served-model"},
			},
			want: completion{thinking: "one two"},
		},
		{
			name:      "the inline span that arrived is still split",
			delimited: true,
			before: scriptedDeltas{
				{Kind: provider.DeltaContent, Content: "<think>inline</think>visible"},
				{Kind: provider.DeltaThinking, Thinking: "one "},
				{Kind: provider.DeltaThinking, Thinking: "two"},
			},
			after: scriptedDeltas{attempt, {Kind: provider.DeltaError, Err: "context canceled"}},
			want:  completion{content: "visible", thinking: "one two\n\ninline"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := baseConfig(&recordingSink{})
			if tc.delimited {
				cfg.Profile = domain.ModelProfile{
					Thinking: domain.ThinkingProfile{Style: domain.ThinkingDelimited, Start: "<think>", End: "</think>"},
				}
			}
			upstream := &contextProbe{scriptedDeltas: append(append(scriptedDeltas{}, tc.before...), tc.after...)}
			a, err := newAgent(cfg, upstream)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var seen, wantSeen []provider.DeltaKind
			for _, d := range tc.before {
				wantSeen = append(wantSeen, d.Kind)
			}
			wantSeen = append(wantSeen, provider.DeltaAttempt)
			reasoned := 0

			got := a.collectCompletion(ctx, provider.Request{}, func(d provider.Delta) bool {
				seen = append(seen, d.Kind)
				if d.Kind == provider.DeltaThinking {
					reasoned++
				}
				return reasoned == 2
			})

			if !got.cut || got.failed || got.retryable || got.errMsg != "" {
				t.Errorf("completion = %+v, want it cut and not failed", got)
			}
			if got.content != tc.want.content || got.thinking != tc.want.thinking {
				t.Errorf("content/thinking = %q/%q, want %q/%q", got.content, got.thinking, tc.want.content, tc.want.thinking)
			}
			if got.finish != "" || got.usage != nil || got.served != "" || len(got.toolCalls) != 0 || len(got.thinkingBlocks) != 0 {
				t.Errorf("completion = %+v, want nothing folded after the stop", got)
			}
			if !reflect.DeepEqual(seen, wantSeen) {
				t.Errorf("observer saw %v, want %v", seen, wantSeen)
			}
			if upstream.streamed.Err() == nil {
				t.Error("the request's context is still live after the stop")
			}
			if ctx.Err() != nil {
				t.Errorf("the caller's context ended with the reply: %v", ctx.Err())
			}
		})
	}
}

// TestCollectCompletionStopYieldsOneCancelledAttempt pins the measurement of a reply ended early:
// over a real socket, an identity-stamped Client whose server would reason on for minutes yields
// exactly one attempt, cancelled (ADR 0085 decision 4), because the collector drains the range
// rather than leaving it.
func TestCollectCompletionStopYieldsOneCancelledAttempt(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{
		Reasoning:  strings.Repeat("r", 20_000),
		Text:       "answer",
		ChunkRunes: 1,
		TokenDelay: testtime.Fixed(20 * time.Millisecond),
	}}})
	client := provider.NewClient(stub.URL, "m", provider.WithServerIdentity("local", stub.URL))
	a, err := newAgent(baseConfig(&recordingSink{}), client)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	ctx := context.Background()
	var attempts []provider.Attempt
	reasoned := 0

	got := a.collectCompletion(ctx, provider.Request{Messages: []provider.Message{{Role: "user", Content: "go"}}}, func(d provider.Delta) bool {
		switch d.Kind {
		case provider.DeltaAttempt:
			attempts = append(attempts, *d.Attempt)
		case provider.DeltaThinking:
			reasoned++
		}
		return reasoned == 3
	})

	if !got.cut || got.failed || got.thinking != "rrr" {
		t.Errorf("completion = %+v, want it cut on the third reasoning delta", got)
	}
	if len(attempts) != 1 || attempts[0].Outcome != provider.AttemptCancelled {
		t.Errorf("attempts = %+v, want exactly one, cancelled", attempts)
	}
}
