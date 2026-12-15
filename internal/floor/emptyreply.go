package floor

import (
	"strings"
	"unicode/utf8"

	"github.com/airiclenz/apogee/internal/domain"
)

// completionCheckNudge is the correction the retried request carries, ported verbatim from
// apogee-sim's first-attempt nudge (empty_recovery.go @pin) so the guard speaks to the model in the
// wording its A/B measured. Directive nudge rather than a question: small models (7B-14B) respond
// to "Have you completed all parts?" by claiming they're done, even mid-task; telling them to
// review remaining steps produces continuation tool calls (observed with Qwen3.5-9B on multi-file
// creation prompts, 2025-05). The sim's attempt-2 context-aware nudge ladder, system directive, and
// per-attempt temperature escalation are recorded bench-pending divergences (R2), not ported. The
// wording itself is an embedded prompt asset (prompts/*.txt) so it reads and edits as prose.
var completionCheckNudge = mustPrompt("completion-check-nudge.txt")

// reasoningCarryHead is the instruction a reasoning carry opens with (ReasoningCarry): the reply was
// reasoning only and was discarded, its end follows, and the model is to act on it rather than plan
// again. An embedded prompt asset, like the nudge.
var reasoningCarryHead = mustPrompt("reasoning-carry.txt")

// reasoningCarryRunes is how much of the discarded reasoning a carry keeps: its last 8,000
// characters — enough to hold the plan a reasoning model had reached, small enough that the carry
// costs a fraction of the reasoning it saves the model from redoing (the 2026-12-12 bench plan).
const reasoningCarryRunes = 8000

// RecoverEmpty is the empty-response recovery guard (the `empty-response-recovery` key, ADR 0071):
// when the model returns nothing mid-task — no text and no tool calls — it hands back the
// completion-check nudge the engine re-streams the Turn with, so the model gets a directed second
// chance rather than the empty reply ending the exchange. ok is false for every other response: the
// no-op case.
//
// The decision logic is apogee-sim's empty_recovery @pin with one widening: the progress gate
// (hasRecentProgress) counts any two distinct tool calls, not only reads of two read_file paths
// (2026-12-15, ADR 0071 amendment adr-0071-amend-1215). The guard changes only what the model sees
// after its OWN empty reply — firing in more cases replaces more Turn faults with a retry — which
// is why it needs no per-model proof and stays on under Bypass. An always-empty model still terminates — the loop's per-Turn
// maxPostResponseRetries is the bound, and past it the empty reply faults the Turn (loop.go
// reviewedOutcome).
func RecoverEmpty(resp *domain.Response) (nudge string, ok bool) {
	if !shouldRecoverEmpty(resp) {
		return "", false
	}
	return completionCheckNudge, true
}

// shouldRecoverEmpty is the pure shape check behind the guard (apogee-sim shouldRecoverEmpty @pin,
// minus the session retry counter, its progress gate widened on 2026-12-15). It fires only when the
// model was given tools, produced neither text nor a tool call, is answering a real user message,
// and has made recent progress — a file write or two distinct tool calls of any tool past the first
// three assistant turns — so a model repeating one call is not endlessly retried, beyond the loop's
// own attempt cap.
func shouldRecoverEmpty(resp *domain.Response) bool {
	view := resp.View()
	if len(view.Tools()) == 0 {
		return false
	}
	if !isEmptyResponse(resp) {
		return false
	}
	conv := view.Conversation()
	last, _, ok := conv.LastUser()
	// Advice fenced ahead of an image-only prompt is not the user's text: the guard stands down
	// on it exactly as on the unadvised message.
	if !ok || strings.TrimSpace(last.ContentWithoutAdvice()) == "" {
		return false
	}
	return hasRecentProgress(conv)
}

// isEmptyResponse reports whether the model returned nothing actionable — no tool calls and no
// non-whitespace text (apogee-sim isEmptyResponse @pin). This is the boundary with the tool-use
// enforcer guard, which handles the text-present-but-no-tools case.
func isEmptyResponse(resp *domain.Response) bool {
	return len(resp.ToolCalls()) == 0 && strings.TrimSpace(resp.Text()) == ""
}

// ReasoningCarry renders the text a reasoning-only retry carries when the
// `retry-carries-reasoning` key is on (internal/agent places it): the reasoning-carry instruction,
// a blank line, then the tail of thinking — its last 8,000 characters, counted in runes so the cut
// never splits one, with the surrounding whitespace trimmed. It is pure, so the same reasoning
// always renders the same carry.
func ReasoningCarry(thinking string) string {
	return reasoningCarryHead + "\n\n" + strings.TrimSpace(lastRunes(thinking, reasoningCarryRunes))
}

// lastRunes is the suffix of s holding its last n runes, or s whole when it holds no more.
func lastRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	cut := len(s)
	for range n {
		_, size := utf8.DecodeLastRuneInString(s[:cut])
		cut -= size
	}
	return s[cut:]
}
