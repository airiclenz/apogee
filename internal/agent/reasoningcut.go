package agent

import (
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
)

// reasoningCutLimit is how much the next attempt of t may reason before the engine ends its reply,
// in apogee's own token estimate: the bound model's `thinking: cut-tokens`, or 0 for no limit
// (ADR 0050, amendment 2026-12-24). A cut only helps where the re-send reasons less, so it is 0
// whatever the profile says when
//
//   - `reasoning-off-after-stall` is off or Bypass on, since the re-send would ask for the same;
//   - this attempt already asks for reasoning off, held there by a stall (isPaused) or by the user;
//   - the Turn has spent its one cut (turnRun.reasoningCutSpent);
//   - the server refused reasoning off earlier in the Exchange (turnLifecycle.offRefused);
//   - the bound server, or on the anthropic wire the bound model, cannot switch reasoning off.
//
// It is read once per attempt, so a setting changed mid-stream reaches the next one.
func (a *Agent) reasoningCutLimit(t *turnRun, isPaused bool) int {
	limit := a.cfg.Profile.Thinking.CutTokens
	if limit <= 0 || !a.reasoningOffAfterStall() || t.reasoningCutSpent || a.turns.offRefused {
		return 0
	}
	if effort := a.resolvedEffort(); isPaused || effort == domain.EffortOff || effort == domain.EffortNone {
		return 0
	}
	if !a.canSwitchReasoningOff() {
		return 0
	}
	return limit
}

// canSwitchReasoningOff reports whether a request with reasoning off really stops the bound model
// reasoning. It is narrower than offMeansOff, which also accepts the anthropic models whose
// no-effort shape is only the least they allow: cutting one of those would discard its reasoning to
// ask for the same again.
func (a *Agent) canSwitchReasoningOff() bool {
	if !a.offMeansOff() {
		return false
	}
	return provider.WireFor(a.cfg.Wire) != provider.WireAnthropic || provider.AnthropicCanDisableThinking(a.cfg.Model)
}

// reasoningWatch weighs one streamed reply against its reasoning limit. streamResponse keeps it
// current: the reasoning bytes it has emitted as ReasoningEvents, and the visible text as its latest
// strip pass left it. The text is never latched as shown, because a channel's opening token split
// over two deltas reads as text until the second one lands.
type reasoningWatch struct {
	limit    int                 // 0 never cuts
	estimate func(chars int) int // the Agent's token estimate
	split    int                 // reasoning bytes the server sent in its own field
	inline   int                 // reasoning bytes lifted out of the content
	visible  string              // the content without its reasoning, as of the last strip pass
}

// watchReasoning is the watch over the next attempt of t, armed with its limit (reasoningCutLimit).
func (a *Agent) watchReasoning(t *turnRun, isPaused bool) *reasoningWatch {
	return &reasoningWatch{limit: a.reasoningCutLimit(t, isPaused), estimate: a.tokens.EstimateTokens}
}

// chars is the reasoning streamed so far, in bytes.
func (w *reasoningWatch) chars() int { return w.split + w.inline }

// isCutDue reports whether the reply is to be ended: its reasoning has reached the limit and it has
// shown no visible text. The caller asks only while reasoning is still running, since a reply that
// has moved on needs no cut.
func (w *reasoningWatch) isCutDue() bool {
	return w.limit > 0 && w.estimate(w.chars()) >= w.limit && strings.TrimSpace(w.visible) == ""
}

// spendReasoningCut spends the Turn's one cut on the reply watch just ended; the caller then goes
// round again with the same request. Setting the stall latch is what makes that request, and those
// after it, ask for reasoning off (ReasoningPaused). The cut is reported before the reset that
// discards the reply, so an observer knows why the text it saw goes.
func (a *Agent) spendReasoningCut(t *turnRun, watch *reasoningWatch) {
	t.reasoningCutSpent = true
	a.turns.reasoningStalled.Store(true)
	a.cfg.Events.Emit(domain.ReasoningCutEvent{
		EventBase: a.base(t.turn),
		Tokens:    watch.estimate(watch.chars()),
		Chars:     watch.chars(),
		Limit:     watch.limit,
	})
	a.cfg.Events.Emit(domain.StreamResetEvent{EventBase: a.base(t.turn)})
}
