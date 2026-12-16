package floor

import (
	"slices"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
)

// completionCheckNudge is the correction the retried request carries, ported verbatim from
// apogee-sim's first-attempt nudge (empty_recovery.go @pin) so the guard speaks to the model in the
// wording its A/B measured. Directive nudge rather than a question: small models (7B-14B) respond
// to "Have you completed all parts?" by claiming they're done, even mid-task; telling them to
// review remaining steps produces continuation tool calls (observed with Qwen3.5-9B on multi-file
// creation prompts, 2025-05). The sim's system directive and per-attempt temperature escalation
// are recorded bench-pending divergences (R2), not ported; its attempt-2 context-aware nudge ladder
// is ported in apogee's own wording behind the ship-off key `empty-retry-ladder` (EmptyRetryLine),
// off until a bench arm turns it on, so with the key off every retry still sends this nudge. The
// wording itself is an embedded prompt asset (prompts/*.txt) so it reads and edits as prose.
var completionCheckNudge = mustPrompt("completion-check-nudge.txt")

// emptyRetryWrite is the ladder line a later recovery retry sends when the conversation holds no
// file-mutating call yet and the menu offers emptyRetryWriteTool (EmptyRetryLine): write the first
// file now with write_file. An embedded prompt asset, like the nudge.
var emptyRetryWrite = mustPrompt("empty-retry-write.txt")

// emptyRetryWriteTool is the tool emptyRetryWrite names: the write branch is taken only when the
// menu offers exactly this name, so the line never asks for a call the model was not given.
const emptyRetryWriteTool = "write_file"

// emptyRetryAct is the ladder line a later recovery retry sends otherwise (EmptyRetryLine): make the
// next tool call now without planning again. An embedded prompt asset, like the nudge.
var emptyRetryAct = mustPrompt("empty-retry-act.txt")

// The ids of the three texts an empty-response recovery retry can send, booked as the firing's
// Detail on its reaction_fired event so a bench can tell which text each retry carried
// (internal/agent recoverEmpty): the completion-check nudge, and EmptyRetryLine's write-first-file
// and next-tool-call lines. They are part of the headless event vocabulary
// (docs/manual/headless.md), so a rename is a wire change.
const (
	EmptyRetryNudge       = "nudge"
	EmptyRetryLadderWrite = "ladder-write"
	EmptyRetryLadderAct   = "ladder-act"
)

// RecoverEmpty is the empty-response recovery guard (the `empty-response-recovery` key, ADR 0071):
// when the model returns nothing mid-task — no text and no tool calls — it hands back the
// completion-check nudge the engine re-streams the Turn with, so the model gets a directed second
// chance rather than the empty reply ending the exchange. ok is false for every other response: the
// no-op case. Under `empty-retry-ladder` the engine sends EmptyRetryLine's line in place of this
// nudge on the Turn's later retries (internal/agent recoverEmpty).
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

// EmptyRetryLine is the ladder line an empty-response recovery retry sends under the ship-off key
// `empty-retry-ladder` (internal/agent recoverEmpty reads the key): ok is false on the Turn's first
// recovery retry (resp.EmptyRetries() is 0), which sends the completion-check nudge as it always
// did. On every later retry it is the write-first-file line when the conversation holds no
// file-mutating call and the menu offers write_file — the one tool that line names — and otherwise
// the next-tool-call line, so the ladder never names a tool the menu does not offer: a menu without
// write_file (Plan mode with no scratch dir, or one whose only writer is another file-mutating tool)
// never spends a retry asking for a call the model cannot make. id names the line sent —
// EmptyRetryLadderWrite or EmptyRetryLadderAct — and is "" when ok is false. It is pure: it reads
// only resp and its View.
func EmptyRetryLine(resp *domain.Response) (line, id string, ok bool) {
	if resp.EmptyRetries() == 0 {
		return "", "", false
	}
	view := resp.View()
	if offersTool(view.Tools(), emptyRetryWriteTool) && !hasFileMutatingCall(view.Conversation()) {
		return emptyRetryWrite, EmptyRetryLadderWrite, true
	}
	return emptyRetryAct, EmptyRetryLadderAct, true
}

// offersTool reports whether the menu offers a tool named name.
func offersTool(menu []domain.ToolDef, name string) bool {
	return slices.ContainsFunc(menu, func(def domain.ToolDef) bool { return def.Name == name })
}

// hasFileMutatingCall reports whether any assistant message in conv issued a file-mutating call.
func hasFileMutatingCall(conv domain.ConversationView) bool {
	found := false
	conv.Range(func(_ int, m domain.Message) bool {
		if m.Role != domain.RoleAssistant {
			return true
		}
		found = slices.ContainsFunc(m.ToolCalls, func(tc domain.ToolCall) bool { return isFileMutatingTool(tc.Tool) })
		return !found
	})
	return found
}

// isEmptyResponse reports whether the model returned nothing actionable — no tool calls and no
// non-whitespace text (apogee-sim isEmptyResponse @pin). This is the boundary with the tool-use
// enforcer guard, which handles the text-present-but-no-tools case.
func isEmptyResponse(resp *domain.Response) bool {
	return len(resp.ToolCalls()) == 0 && strings.TrimSpace(resp.Text()) == ""
}
