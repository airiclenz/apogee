package agent

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
)

// completion is the assembled result of consuming one streamed upstream call to its terminal
// Delta — what both the Turn's reply (streamResponse) and the summarizer's call
// (compactCompleter.Complete) read once the stream is drained. content is the VISIBLE text: the
// stripper has already lifted the inline thinking/harmony channel a delimited profile emits out of
// it, and that lifted reasoning is joined (joinThinking) into thinking behind the Upstream-split
// channel. Usage is returned, never recorded: the two callers account for it differently (a Turn
// calibrates the estimator and emits a plain UsageEvent; a summary emits a Maintenance-flagged one),
// and the collector knows neither.
type completion struct {
	content    string
	thinking   string
	toolCalls  []provider.ToolCall
	finish     domain.FinishReason
	usage      *provider.Usage        // nil when the server omits its accounting
	served     string                 // the model id the server answered with; "" when it sent none
	failed     bool                   // a terminal DeltaError / DeltaContextOverflow arrived
	overflow   bool                   // that terminal fault was DeltaContextOverflow: the PROMPT did not fit, so folding the history can make the same request succeed
	retryable  bool                   // that terminal fault was TRANSIENT (429 / 5xx / provider_unavailable in-band, or a mid-stream EOF / net timeout): re-sending the same request can succeed
	cut        bool                   // observe ended the reply early: content and thinking are what arrived up to there, and no terminal was folded — failed is false, finish, usage and toolCalls are empty
	errMsg     string                 // the terminal fault message when failed
	fault      provider.UpstreamFault // that terminal fault's class (Delta.Fault); the zero class on an overflow and on every reply that did not fail
	generation uint64                 // the sharedUpstream generation the request was sent at: the holder's generation beside the Responder it streamed over
	malformed  int                    // stream chunks the provider could not decode and skipped, as the terminal Done reported them; 0 on a fault (its errMsg names the count)

	thinkingBlocks []json.RawMessage // the reply's opaque reasoning blocks (DeltaThinkingBlock), in wire order
	requested      string            // the model the request named — the one thinkingBlocks are bound to
}

// collectCompletion is the ONE consumer of the provider's Delta stream: it streams req over the
// Upstream, folds every Delta into a completion, and hands each Delta to observe (nil for a silent
// call) BEFORE folding it, so an observer sees the stream exactly as the wire delivered it — the
// Turn's observer emits the live Token/Reasoning events and the accounting from there; the
// summarizer's observer passes on only the attempt measurement and the loading-wait notice and stays
// silent in the transcript. A DeltaAttempt (one HTTP attempt's measurement, ADR 0085) and a DeltaLoadingWait (a wait on a
// server still loading its model starting) are handed to observe like any Delta and folded into
// nothing — neither reaches content, tool calls or the completion's accounting —
// and the collector itself emits nothing, so a nil observer is a fully silent call. The body is drained to its terminal
// Delta and closed before this returns — so Approval, consulted afterward in dispatchTools, never
// blocks an open Upstream connection.
//
// A cancellation surfaces as a terminal DeltaError; the CALLER distinguishes it from a real fault
// by checking ctx.Err(), which is why the ctx masquerade check is not here. A prompt the model's
// context window cannot hold surfaces as a terminal DeltaContextOverflow, recorded as failed AND
// overflow so a caller can tell a recoverable request from a generic fault; the provider's
// transient-class verdict (Delta.Retryable) rides out on retryable, because re-streaming is the
// caller's call — only the caller owns the Turn, the fold and the events. An overflow never carries
// it: a prompt too long stays too long.
//
// The Upstream is read once, with the holder's generation beside it (sharedUpstream.current), so the
// completion records which generation the request went out at: a fault on a generation the holder
// has since been replaced past belongs to the retired Upstream, and the respond phase resends rather
// than consult the fallback resolver about it. The fault's class (Delta.Fault) rides out on fault for
// the same caller, which alone decides whether it is the upstream's own failure.
//
// Each DeltaThinkingBlock (the anthropic wire's signed reasoning blocks) is kept opaque, in wire
// order, beside the model req named: a block replays only to the model that produced it, so the
// completion records which one that was.
//
// observe ends the reply early by returning true, on a content or reasoning Delta: that Delta is
// still folded, then the request — never the caller's ctx — is cancelled, and the completion comes
// back cut rather than failed. The range is drained to its end instead of being left, because the
// provider yields the attempt's measurement only to a consumer still ranging (ADR 0085 decision 4);
// so of what arrives after the stop, a DeltaAttempt still reaches observe, and every other Delta —
// the cancel's own DeltaError, or a DeltaDone already buffered — is neither observed nor folded.
func (a *Agent) collectCompletion(ctx context.Context, req provider.Request, observe func(provider.Delta) (stop bool)) completion {
	streamCtx, endStream := context.WithCancel(ctx)
	defer endStream()

	up, generation := a.seating.upstream.current()
	out := completion{requested: req.Model, generation: generation}
	var content, thinking strings.Builder
	for delta := range up.Stream(streamCtx, req) {
		if out.cut {
			if delta.Kind == provider.DeltaAttempt {
				observe(delta)
			}
			continue
		}
		stop := observe != nil && observe(delta)
		switch delta.Kind {
		case provider.DeltaContent:
			content.WriteString(delta.Content)
		case provider.DeltaThinking:
			// The native reasoning channel is already separated by the server, so every chunk is
			// reasoning verbatim — no strip, no prefix bookkeeping.
			thinking.WriteString(delta.Thinking)
		case provider.DeltaThinkingBlock:
			if len(delta.ThinkingBlock) > 0 {
				out.thinkingBlocks = append(out.thinkingBlocks, delta.ThinkingBlock)
			}
		case provider.DeltaToolCall:
			if delta.ToolCall != nil {
				out.toolCalls = append(out.toolCalls, *delta.ToolCall)
			}
		case provider.DeltaDone:
			out.finish = domain.FinishReason(delta.FinishReason)
			out.usage = delta.Usage
			out.served = delta.Model
			out.malformed = delta.MalformedChunks
		case provider.DeltaError, provider.DeltaContextOverflow:
			// Both are terminal, but only the overflow says something about the request that the
			// caller can act on: the prompt exceeded the window, so a shorter history is a real
			// remedy. Keep the bit here rather than re-classifying the message later.
			out.failed = true
			out.overflow = delta.Kind == provider.DeltaContextOverflow
			out.errMsg = delta.Err
			out.retryable = delta.Retryable
			out.fault = delta.Fault
		}
		if stop {
			out.cut = true
			endStream()
		}
	}
	// The parse seam's profile split (D5/D6): the inline thinking a delimited profile emits is
	// lifted out of the content, so no <think> span can ride into a committed message or a summary,
	// and what is lifted joins the Upstream-split channel. For a native, no-inline-thinking profile
	// the stripper is a no-op, so content is the wire content verbatim and thinking is the split
	// channel untouched.
	visible, inline := a.stripper.Strip(content.String())
	out.content = visible
	out.thinking = joinThinking(thinking.String(), inline)
	return out
}

// joinThinking combines the Upstream-split reasoning (the `reasoning_content` field or its
// `reasoning` alias) with the reasoning the stripper lifted out of the inline content, Upstream
// first and blank-line joined. Either being empty returns the other unchanged, so a native reply
// with no inline channel returns the Upstream channel untouched (the byte-identical anchor).
func joinThinking(upstream, inline string) string {
	switch {
	case upstream == "":
		return inline
	case inline == "":
		return upstream
	default:
		return upstream + "\n\n" + inline
	}
}
