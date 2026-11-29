package provider

import (
	"bytes"
	"io"
	"testing"
)

// FuzzOpenAISSE feeds arbitrary bytes to the chat-completions stream parser as an SSE body and
// holds it to the stream invariants (checkStreamInvariants). The seed corpus under
// testdata/fuzz/FuzzOpenAISSE/ is the openai-wire bodies this package's stream tests script.
func FuzzOpenAISSE(f *testing.F) {
	f.Fuzz(func(t *testing.T, body []byte) {
		checkStreamInvariants(t, parseOpenAITerminal, body)
	})
}

// FuzzAnthropicSSE feeds arbitrary bytes to the Messages stream parser as an SSE body and holds
// it to the stream invariants (checkStreamInvariants). The seed corpus under
// testdata/fuzz/FuzzAnthropicSSE/ is the anthropic-wire bodies this package's stream tests
// script.
func FuzzAnthropicSSE(f *testing.F) {
	f.Fuzz(func(t *testing.T, body []byte) {
		checkStreamInvariants(t, parseAnthropicTerminal, body)
	})
}

// checkStreamInvariants runs parse over body with a consumer that never stops listening and
// holds the Delta sequence to what the reply accumulator guarantees on either wire, whatever
// the bytes are:
//
//   - nothing panics out of the parser;
//   - the stream ends exactly once: the last Delta is terminal (DeltaDone, DeltaError or
//     DeltaContextOverflow) and no other Delta is — a body that closes without a terminator
//     still ends on a Done or a fault;
//   - the content plus thinking bytes yielded stay within maxReplyTextBytes, since every such
//     fragment is charged before it is yielded and the one that crosses the cap is not;
//   - at most maxOpenToolCalls tool calls are yielded, each with at most maxToolCallBytes of
//     arguments — the byte cap bounds the sum before the anthropic epilogue turns an
//     input-less call into "{}", so it bounds each call, not the patched sum.
func checkStreamInvariants(t *testing.T, parse func(io.Reader, func(Delta) bool), body []byte) {
	t.Helper()

	var deltas []Delta
	parse(bytes.NewReader(body), func(d Delta) bool {
		deltas = append(deltas, d)
		return true
	})

	if len(deltas) == 0 {
		t.Fatalf("the stream yielded no Delta, want one terminal Delta at least")
	}
	for i, d := range deltas {
		terminal := isTerminalDelta(d.Kind)
		last := i == len(deltas)-1
		if terminal && !last {
			t.Errorf("Delta %d of %d is terminal (%s), want the terminal Delta last and only once",
				i+1, len(deltas), d.Kind)
		}
		if last && !terminal {
			t.Errorf("the last Delta is %s, want %s, %s or %s",
				d.Kind, DeltaDone, DeltaError, DeltaContextOverflow)
		}
	}

	textBytes, calls := 0, 0
	for _, d := range deltas {
		textBytes += len(d.Content) + len(d.Thinking)
		if d.Kind != DeltaToolCall {
			continue
		}
		calls++
		if d.ToolCall == nil {
			t.Errorf("tool call Delta %d carries no call", calls)
			continue
		}
		if n := len(d.ToolCall.Function.Arguments); n > maxToolCallBytes {
			t.Errorf("tool call %d carries %d argument bytes, want at most %d", calls, n, maxToolCallBytes)
		}
	}
	if textBytes > maxReplyTextBytes {
		t.Errorf("the stream yielded %d content plus thinking bytes, want at most %d", textBytes, maxReplyTextBytes)
	}
	if calls > maxOpenToolCalls {
		t.Errorf("the stream yielded %d tool calls, want at most %d", calls, maxOpenToolCalls)
	}
}

// isTerminalDelta reports whether a Delta of kind ends a stream.
func isTerminalDelta(kind DeltaKind) bool {
	switch kind {
	case DeltaDone, DeltaError, DeltaContextOverflow:
		return true
	}
	return false
}
