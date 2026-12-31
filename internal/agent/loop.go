package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/airiclenz/apogee/internal/boundedio"
	apogeectx "github.com/airiclenz/apogee/internal/context"
	"github.com/airiclenz/apogee/internal/doctext"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/floor"
	"github.com/airiclenz/apogee/internal/processing"
	"github.com/airiclenz/apogee/internal/prompt"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/tools"
)

// maxPostResponseRetries caps how many times an Outcome{Retry} post-response decision may
// re-call the Upstream within one Turn, so a response-repair hook that always retries
// cannot spin the loop forever. After the cap the loop proceeds with the last response.
const maxPostResponseRetries = 3

// errHookPanicked is an internal signal — never returned to the host — that a
// panic was recovered at an extension boundary and reported as an ErrorEvent, so
// the loop can degrade to a clean quiescent boundary instead of unwinding.
var errHookPanicked = errors.New("apogee: extension boundary recovered a panic")

// step advances the loop one Turn and returns at a quiescent boundary (ADR 0007). The full
// Turn is: consume queued input → history-rewrite hooks → build request (drain deferred
// corrections + pre-request hooks) → stream the Upstream reply (emitting TokenEvents) →
// parse tool calls → post-response hooks → if the model asked for tools, dispatch each
// through Approval and continue the Exchange (StatusTurnComplete); otherwise commit the
// final message and end it (StatusExchangeComplete).
//
// Every return is at a serializable boundary. A ctx cancellation returns StatusCancelled with
// resumable state: one that lands while the reply streams (or inside a delegation) rolls this
// Turn's work back, and one that lands on a leaf tool call settles the Turn, keeping the reply and
// a result for every call it issued (ADR 0088 D1); a recovered extension panic or
// Upstream fault degrades the Turn to a clean boundary without unwinding the host. Two Upstream
// faults do NOT end the Turn on the spot. A context-window overflow: the respond phase folds the
// history (emergencyFold) and re-sends the same Turn once before falling back to that same clean
// boundary — and the same fold also runs PREDICTIVELY, before the request is sent, when the
// estimate already says it cannot fit, the two sharing one fold per Turn. And a TRANSIENT in-band
// fault (a 429/5xx/provider_unavailable an aggregator wrapped in an HTTP 200 mid-stream, a stream
// the idle timeout cut): the respond phase re-streams the same request up to its own per-Turn
// budget, holding off longer before each re-send, before the fault surfaces exactly as it always
// did.
func (a *Agent) step(ctx context.Context) (domain.StepResult, error) {
	turn := a.turns.index
	t := &turnRun{turn: turn, start: time.Now()}

	// Designate the prompt surface for everything this Turn reaches: the ONE slot an Approval and
	// an ask_user question both queue on, so the human is never shown two prompts at once however
	// many children are running (ADR 0039 decision 12; since 2026-09-15 — plan 2026-09-14 - 03,
	// item 5 — no child holds ask_user, so the question side is the top-level agent's alone and
	// the slot serialises children's Approvals against it). It is installed here — the single funnel
	// every Step goes through, Run's and a Step-driving host's alike — because both gates hang off
	// this context: the loop consults the Approver under it, and a tool's Execute receives it. A
	// sub-agent's Steps run under a context derived from this one, and WithPromptSlot keeps the
	// slot already there, so the whole tree queues on the top-level Agent's.
	ctx = domain.WithPromptSlot(ctx, a.prompts)

	// A Step moves the conversation on, so the session is past its pre-first-prompt window
	// (sessionBriefing) whatever brought it here. Submit and Wake shut it already; this is the one
	// site that shuts it for a session restored mid-Exchange or with its input still queued, which
	// continues through Step with neither — an entry a later swap arms then waits for the next
	// boundary. Shutting a shut window is a no-op, and a delegate's never opens.
	a.briefing.inputArrived()

	// A Server fallback rehome another Agent on this seat made since this one last stepped is
	// followed HERE, before Pruning and Compaction judge the history against the window and before
	// the request is armed, so the boundary fold is judged against the fallback's window and this
	// Turn's request speaks the fallback's model and dialect (followUpstream).
	a.followUpstream()

	// Stale-tool-result Pruning (structural): rewrite tool results the model has finished with into
	// one-line stubs before this Turn's request is built. It runs BEFORE the fold below because it
	// is the cheap, non-generative half of the reducer pair — a history pruning can relieve never
	// pays for a summary call — and, unlike the fold, it needs no quiescent Exchange boundary,
	// because the rewrite is in place and moves no message (prune.go).
	a.autoPrune(turn)

	// Automatic Compaction (structural, on by default — item 9): fold the conversation before this
	// Turn's request is built when the history has outgrown its Budget allocation. It runs BEFORE
	// consuming pending input so a just-submitted user message survives the fold as its own turn
	// (folding it in would leave the request ending at an assistant summary); a fresh Agent's empty
	// history never trips it. Structural, so it runs under Bypass too (D5/D6).
	a.autoCompact(ctx, turn)

	if in := a.turns.open(); in != nil {
		// The queued input opened the Exchange: the boundary it begins at is cached (the current
		// length, before the first user message is appended) and inExchange is flipped (turn.go).
		// The reorder of inExchange ahead of the Append is inert — no reader runs between the two.
		// And open the undo group this Exchange's writes will accumulate into (ADR 0051). It
		// only MARKS the boundary — the group materializes on the first write after it, or, where
		// snapshots are in force, at the Exchange's close when the workspace tree moved at all
		// since the pre-image its first write-capable call took (ADR 0074) — so an Exchange that
		// changes no file never becomes an undo step the human has to walk past, and one that
		// reached no write-capable call opens no group and so closes none.
		// This is the one site that opens one, which is what makes an interjection join the
		// Exchange it steered rather than start a new step (ADR 0025 — it commits mid-Exchange
		// and never reaches here), and what keeps a continuation Turn inside the same group.
		//
		// Depth 0 only: a delegated child shares its parent's journal (newChildAgent) and its
		// Exchange is not one the human opened — it runs INSIDE the parent's. Letting it mark a
		// boundary would split one instruction's writes across two undo steps, so the human would
		// have to `/undo` twice to take back work they asked for once (ADR 0051, ratified call 8).
		// The closing half of the pair carries the same gate for the same reason, at the one owner
		// of Exchange end (Agent.closeUndoGroup, reached through turnLifecycle's exchangeObserver).
		if a.journal != nil && !a.isDelegate() {
			a.journal.BeginGroup()
		}
		// The delegate ledger of the PREVIOUS Exchange is forgotten here, at the one site an
		// Exchange opens (children.go, apogee-clb). Retained delegations are NOT: a named delegation
		// stays continuable for the whole session (ADR 0086 D1; ClearContext drops them).
		a.delegations.clear()
		// Mark the retained set as this Exchange opens: an aborted Exchange restores it
		// (Agent.exchangeAborted), since every Turn that changed it is dropped with the abort — all
		// but what a background sub_agent child, which rides no Turn of it, writes through to the
		// mark meanwhile (retainedDelegates.retainPastExchange).
		a.retained.markExchange()
		// The message itself — skill blocks, @file blocks, then the text — is composed by the
		// helper an interjection shares (composeUserMessage), so both doors read identically.
		// The finish notes of background workflows no drain or wake took yet follow the text
		// (ADR 0089 D3: under `workflow-wake: off` this is how they arrive), after a recipe's
		// result lines too, so the leading "/<id>" a launch keys on is untouched. They are taken
		// INTO the Exchange: an abort that drops this opening holds them again (exchangeAborted).
		opening := a.composeUserMessage(ctx, turn, *in, false)
		if notes := a.background.takeIntoExchange(); len(notes) > 0 {
			opening.Content += workflowNoteSeparator + renderWorkflowNotes(notes)
		}
		a.conv.Append(opening)
		// The session-start advise lane joins here, at the one point a new user message enters
		// the request: the runs the Session boundary started in the background are waited on for
		// what is left of each deadline and fenced ahead of the user's text in this opening — and
		// so does the compaction lane, with the runs a fold between Exchanges started. The
		// runs that answered are taken into the Exchange so an abort puts them back
		// (exchangeAborted); a run reported here — timed out, errored or panicked — is dropped
		// here and never reported nor attached again. The wait is ctx-aware —
		// a cancel ends it and falls to the cancel exit below, leaving the runs for the next
		// opening (sessionBriefing.joinOpening, briefing.go; the landing is landAdvice).
		a.briefing.joinOpening(ctx, a.landAdvice(turn))
		// A cancel that landed while the opening was composed — a recipe launch the user stopped
		// is the case that matters — ends the Turn here, before any request is sent: the model is
		// not asked to answer a run the user has just stopped. The rollback boundary is the
		// current length, so the opening stays for the host's settle to keep or scrap.
		if ctx.Err() != nil {
			t.rollback, t.deferredFloor = a.conv.Len(), a.conv.DeferredLen()
			return a.turns.end(ctx, t, endCancelled), nil
		}
	}

	// The history-rewrite Moment: reactions edit conversation state before it is projected
	// (truncation, generative compaction). An error degrades the Turn with no Upstream call.
	beforeRewrite := a.conv.Len()
	if _, err := a.fire(ctx, domain.MomentHistoryRewrite, &a.conv); err != nil {
		return a.turns.end(ctx, t, endAbandoned), nil
	}
	// Repair the cached Exchange boundary after a mid-Exchange history rewrite shrank the
	// conversation (S2): reanchorAfterShrink shifts exchangeStart down by the drop delta and owns the
	// guard + clamp (turn.go). A grow or an out-of-Exchange rewrite is a no-op there.
	a.turns.reanchorAfterShrink(beforeRewrite - a.conv.Len())

	// The session's git-tools decision is taken before the first request's menu is composed, here on
	// the run goroutine with the Turn's ctx (decideGitTools): a no-op once latched, or with
	// `git-tools-need-repo` off.
	a.decideGitTools(ctx)

	// Derive this Turn's request-scoped working values (rollback boundary, request, deferred
	// floor) from the current conversation — the same trio refold re-derives after a fold.
	a.armRequest(t)

	// The PREDICTIVE half of overflow protection: when the calibrated estimate already says this
	// request cannot fit, fold BEFORE spending the round-trip that would be rejected — and cover
	// the one case the reactive path cannot, a server whose 400 body the provider cannot classify
	// as an overflow (there the stream yields a plain DeltaError and no recovery ever fires). It
	// spends the SAME one fold per Turn: a predictive fold latches t.foldSpent, so a wire overflow
	// after it gives up rather than folding twice. When the fold refuses (opted out, nothing left
	// to shed, or the summary call itself faulted) the request goes out exactly as it always did
	// and the reactive path stays the backstop — the estimate is advisory, never a reason to
	// abandon a Turn on its own.
	//
	// With NO window known the guard is DAMPED once a fold has saturated (ADR 0018 §7: damping,
	// never a gate). There the guard and the saturation check measure the same transcript against
	// the same conservative ceiling, so a protected prefix and summary that together outgrow the
	// ceiling make every fold land over it again — and an undamped guard would spend a summary call on every
	// Turn of every agent, root included, without ever getting under. So a predictive fold whose
	// result still exceeds the ceiling latches the saturation stand-down (compactSat) the
	// estimate-driven trigger already honours, and the guard then stays quiet until the transcript
	// grows past uncalibratedRoomMargin times the estimate recorded at the latch, when it folds
	// once more and re-records (predictiveFoldDue). The latch persists across Exchanges until the
	// history drops back under the ceiling (/clear, Rebind, RestoreSession), so the damping lasts
	// the session. A known window keeps the undamped guard, and the reactive fold below and
	// /compact never read the latch. The foldOverflow row itself still reads no latch (foldTable,
	// compact.go): the damping lives at this call site alone.
	if a.predictiveFoldDue(t.req) {
		switch a.refold(ctx, t) {
		case foldCancelled:
			// A cancel mid-summary: refold re-queued the corrections and left t at its pre-request
			// boundary, so the cancel exit's truncate-then-restore leaves them queued exactly once.
			return a.turns.end(ctx, t, endCancelled), nil
		case foldFolded:
			// Folded — t is re-derived against the folded history and the Turn's one fold is spent.
			// With no window known, a fold that still left the transcript over the ceiling latches
			// the stand-down (and says so once). The estimate is advisory: proceed either way.
			a.latchPredictiveSaturation(t.turn)
		case foldDeclined:
			// Declined (or faulted): the request goes out unfolded and the reactive path stays the
			// backstop. A fold that never ran proves nothing about saturation, so nothing latches.
		}
	}

	if err := a.firePreRequest(ctx, t); err != nil {
		// The request was never sent, so degrade the Turn with no assistant message. The drained
		// corrections need no re-queue here: the abandoned Exchange clears the whole deferred queue
		// regardless (end → closeExchange → F6), so re-queuing them would be dead motion.
		return a.turns.end(ctx, t, endAbandoned), nil
	}

	// The respond phase re-sends the SAME Turn after ONE overflow fold: an overflow is the single
	// Upstream fault the loop can act on — the PROMPT did not fit, so folding the history and
	// re-sending is a real remedy rather than a hopeful re-call. refold rewrites history and
	// re-derives every value the request depends on before the second attempt. Every other way out
	// of this loop — a plain fault, a second overflow (t.foldSpent), a cancel — is exactly the
	// behaviour it always had. The predictive guard above and this reactive path share the
	// one-fold-per-Turn budget through t.foldSpent rather than each holding their own counter.
	var resp *domain.Response
	for {
		reviewed, outcome, faultMsg := a.respondAndReview(ctx, t)
		if outcome == turnOK {
			resp = reviewed
			break
		}
		if outcome == turnCancelled {
			return a.turns.end(ctx, t, endCancelled), nil
		}
		if outcome == turnCutOff {
			// The main agent's reply was cut off after only an opening line, and so was its re-send
			// (reviewedOutcome). The text is committed and shown, so nothing the human watched arrive
			// is lost, and THEN the fault surfaces and the Exchange ends faulted: an opening line is
			// not the answer, and a run that ends on one must not read as completed.
			a.conv.Append(assistantMessage(reviewed, nil))
			a.cfg.Events.Emit(domain.MessageEvent{
				EventBase: a.base(turn), Text: reviewed.Text(), FinishReason: reviewed.FinishReason(),
			})
			a.emitLoopFault(turn, faultMsg)
			return a.turns.end(ctx, t, endAbandoned), nil
		}
		if outcome == turnSwitched {
			// The seat's Upstream moved to a fallback (ADR 0105), by this Agent or by another on the
			// same seat: the partial reply is already discarded (StreamResetEvent), so the request is
			// re-armed for the new binding exactly as refold re-arms it after a fold — the drained
			// corrections re-queued, the fallback's binding applied, the request rebuilt against it —
			// and resent with a fresh re-stream budget, since the budget spent was the primary's.
			if end, done := a.rearmAfterRehome(ctx, t); done {
				return a.turns.end(ctx, t, end), nil
			}
			continue
		}
		if outcome != turnOverflowed || t.foldSpent {
			// A plain Upstream fault (respondAndReview already surfaced it), or an overflow with
			// this Turn's one fold already spent. The overflow's ErrorEvent is withheld at the
			// seam so a RECOVERED Turn can stay quiet, which makes this the give-up path that owns
			// it: the carried message surfaces with the same Source and ordering as a plain fault
			// (and the same text, unless no window is known — overflowGiveUpErr) and the Turn
			// degrades to a clean boundary. No re-queue: the abandoned Exchange clears the deferred
			// queue regardless (end → closeExchange → F6).
			if outcome == turnOverflowed {
				a.emitLoopFault(turn, a.overflowGiveUpErr(faultMsg))
			}
			return a.turns.end(ctx, t, endAbandoned), nil
		}

		// The Turn's one recovery: fold the history and re-derive, then route on the outcome.
		switch a.refold(ctx, t) {
		case foldCancelled:
			// The fold declined silently because ctx was cancelled mid-summary (the cancel
			// masquerades as a stream error, so only ctx can tell them apart — the check the fold
			// delegates to its caller). A cancelled fold leaves the conversation untouched, so
			// t.rollback still points at this Turn's pre-request boundary, and the cancel exit's
			// truncate-then-restore leaves the corrections refold re-queued exactly once.
			return a.turns.end(ctx, t, endCancelled), nil
		case foldDeclined:
			// Nothing was folded — recovery is opted out (`auto-compact: false`), there was nothing
			// left past the protected prefix to shed, or the summary call itself faulted (the fold
			// surfaced that one from source "compaction") — so the same request would overflow
			// identically. Give up exactly as above; the corrections went back on the queue inside
			// refold, and the abandoned Exchange clears them (F6).
			a.emitLoopFault(turn, a.overflowGiveUpErr(faultMsg))
			return a.turns.end(ctx, t, endAbandoned), nil
		case foldFolded:
			// The fold rewrote the conversation and refold re-derived every stale local (rollback,
			// req, deferred, deferredFloor) against the folded history, latching t.foldSpent.
			// The pre-request Moment runs per REQUEST, so it runs again over the rebuilt
			// one and keeps its pre-request failure semantics: no assistant message, Turn degraded (the
			// abandoned Exchange clears the deferred queue — F6).
			if err := a.firePreRequest(ctx, t); err != nil {
				return a.turns.end(ctx, t, endAbandoned), nil
			}
		}
	}

	calls := resp.ToolCalls()
	if malformedTwice, ok := a.malformedTwiceFault(calls); ok {
		// The Two-Turn exit: the previous committed Turn of this Exchange already carried a
		// malformed call and was answered, and this response, past every repair retry, still
		// carries one. One malformed Turn is recovered from; two in a row end the Exchange — the
		// calls are dropped and the Turn reads as a final no-tool reply. Nothing else bounds a
		// model that keeps sending the same broken call: the tool-loop breaker only re-streams,
		// capped per Turn. A reply with no text left once its calls are gone has nothing to
		// commit, so the Exchange ends FAULTED with this as its reason — the outcome an empty
		// reply has (reviewedOutcome) — and a delegation's parent is told why rather than handed
		// stale text from an earlier Turn as the answer.
		a.cfg.Events.Emit(domain.ErrorEvent{EventBase: a.base(turn), Source: "processing", Err: malformedTwice})
		if strings.TrimSpace(resp.Text()) == "" {
			a.turns.noteFault(malformedTwice)
			return a.turns.end(ctx, t, endAbandoned), nil
		}
		calls = nil
	}
	if a.turns.wrappingUp() {
		// The wrap-up Turn (turnLifecycle.wrapUp) keeps at most ONE tool: write_file, and then only
		// the calls aimed at that tool survive — the first write_file call, or with a spawn-named
		// `output_path` the first write to that path and any write aimed elsewhere (wrapUpCalls,
		// subagent.go). Everything else the reply asked for — a second write included — is asking
		// for something the request told it it cannot have, and a withdrawn menu that is still
		// reachable is no withdrawal at all — so those calls are DROPPED undispatched here, and
		// with the menu withdrawn wholesale that is every call.
		calls = a.wrapUpCalls(calls)
	}
	if len(calls) == 0 {
		// Final no-tool response: commit the assistant message and end the Exchange. It is
		// necessarily substantive — an empty reply never reaches here, the empty-reply guard
		// (reviewedOutcome) faults the Turn first, and neither does a reply cut off before its
		// answer (turnCutOff above).
		//
		// The wrap-up Turn takes this exit WHATEVER the reply carried once its calls are dropped
		// above: the assistant message is committed without them. A wrap-up reply with no text —
		// empty OR whitespace-only, the same emptiness
		// replyFault tests — is committed NOWHERE and emits no MessageEvent: a blank assistant
		// message would become the child's last visible text and bury the partial result its
		// capped Turns already earned, so that case falls back to the result instead
		// (subagent.go). The committed and emitted text stays the raw reply, untrimmed. Outside
		// the latch the text is never empty here, so nothing changes for it.
		if text := resp.Text(); strings.TrimSpace(text) != "" {
			a.conv.Append(assistantMessage(resp, nil))
			a.cfg.Events.Emit(domain.MessageEvent{
				EventBase: a.base(turn), Text: text, FinishReason: resp.FinishReason(),
			})
		}
		return a.turns.end(ctx, t, endExchangeDone), nil
	}

	// The model requested tools: commit the assistant tool-call message, then dispatch
	// each call through Approval. A cancel that reaches the dispatch settles the Turn — the reply
	// and a result for every call it issued stay, a delegation's included (ADR 0088 D1, D2).
	a.conv.Append(assistantMessage(resp, calls))
	a.latchFirstWrite()
	if floor.HasIntactFileMutatingCall(calls) {
		a.turns.reasoningStalled.Store(false) // the model is writing again, so the user's effort returns
	}
	if a.dispatchTools(ctx, turn, calls) == dispatchSettled {
		return a.turns.end(ctx, t, endSettled), nil
	}
	if a.workflowFinished() {
		// A workflow item's child whose finish call was accepted (workflowspawn.go) has handed
		// back its receipt, and the receipt is the whole of what the item owes: the Exchange ends
		// here, on the dispatched round, and no further request is made. A refused finish leaves
		// no receipt, so the child reads the refusal on its next Turn and keeps running.
		return a.turns.end(ctx, t, endExchangeDone), nil
	}
	if a.turns.wrappingUp() {
		// The wrap-up's one kept write has been dispatched — run against the output path, refused
		// with a result naming it anywhere else (resolve's wrap-up row) — and the Turn still ENDS
		// THE EXCHANGE: the latch buys one request, never a fifth working Turn, and the reply's text
		// stays committed on the assistant message above as the child's closing report.
		return a.turns.end(ctx, t, endExchangeDone), nil
	}
	return a.turns.end(ctx, t, endTurnDone), nil
}

// armRequest (re)derives the Turn's request-scoped working values from the current conversation:
// the rollback boundary a cancellation restores to, the request (draining the deferred correction
// queue), and the queue's post-drain floor. It is called once when the Turn first builds its
// request and again by refold after a fold rewrites the conversation, so every value the request
// depends on is re-read from the same post-fold state.
func (a *Agent) armRequest(t *turnRun) {
	// rollback marks the boundary a rolled-back cancellation (one during the stream, or during a
	// fold) restores to: this Turn's assistant message and tool results are dropped and the
	// drained deferred corrections re-queued, so resume re-attempts the Turn from serializable
	// state. A cancel that reached the dispatch keeps the Turn and never reads it (endSettled). The committed user message is kept — the input
	// is not lost to a cancel. After a fold this re-derives PAST the fold (decision 6: the fold is
	// history maintenance, not part of the Turn's attempt, so a later cancel keeps it and must
	// never roll back into a pre-fold index).
	t.rollback = a.conv.Len()
	t.req, t.deferred = a.buildRequest(t.turn)
	// The advice a post-response cascade held for this request is taken the way the deferred
	// corrections are drained: the request owns it now, and every path that discards the request
	// unsent holds it again (refold, rearmAfterRehome, the cancel exit). The pre-request pass
	// fences it on the tail (firePreRequest).
	t.advice = a.turns.takeAdvice()
	// deferredFloor is the deferred queue's length after this Turn's request drained it and BEFORE
	// any post-response hook re-defers — the boundary the cancel exit truncates back to, so a
	// cancelled Turn's own deferrals die with the Turn and only the drained injections are
	// restored (F6).
	t.deferredFloor = a.conv.DeferredLen()
}

// rearmAfterRehome re-derives the Turn's request after its seat's Upstream moved to a fallback
// (turnSwitched), mirroring the folded branch of the respond loop: the drained corrections go back
// on the queue, the fallback's binding is applied (followUpstream), the request is rebuilt against
// it (armRequest), a request the fallback's — possibly smaller — window cannot hold is folded first
// through the predictive guard (ADR 0018), and the pre-request Moment runs again over the rebuilt
// request, since it runs per REQUEST. It returns the end to route to and true when the Turn ends
// here — a cancel during the fold, or a pre-request fault, with its pre-request semantics — and
// false when the request is ready to resend.
func (a *Agent) rearmAfterRehome(ctx context.Context, t *turnRun) (turnEnd, bool) {
	a.turns.restoreDeferred(t.deferred)
	a.turns.restoreAdvice(t.advice)
	a.followUpstream()
	t.restreamsSpent = 0
	a.armRequest(t)
	if a.predictiveFoldDue(t.req) {
		switch a.refold(ctx, t) {
		case foldCancelled:
			return endCancelled, true
		case foldFolded:
			a.latchPredictiveSaturation(t.turn)
		case foldDeclined:
		}
	}
	if err := a.firePreRequest(ctx, t); err != nil {
		return endAbandoned, true
	}
	return 0, false
}

// foldOutcome classifies refold's result for the caller's routing.
type foldOutcome int

const (
	foldFolded    foldOutcome = iota // history rewritten; t re-derived against it; t.foldSpent latched
	foldDeclined                     // nothing folded (opted out / nothing to shed / summary fault); t re-derived unchanged
	foldCancelled                    // ctx cancelled mid-summary; t left untouched — route to end(t, endCancelled)
)

// refold runs the emergency fold-and-rebuild ritual both overflow paths (the predictive guard and
// the reactive respond loop) previously copied: re-queue t's drained corrections so the rebuilt
// request carries them, run the overflow row of the fold table (foldFor, compact.go), and
// re-derive t's working values from the (possibly folded) conversation. It latches t.foldSpent on
// a fold that ran — the Turn's one fold, shared by both paths — and maps foldFor's four-way result
// onto the three-way outcome the caller routes on: folded → foldFolded; declined and faulted →
// foldDeclined (the fold already surfaced a fault from source "compaction", and either way the
// conversation is untouched); cancelled → foldCancelled.
//
// On foldDeclined the conversation is untouched, so the re-derive reproduces the pre-fold values
// exactly and the unfolded Turn proceeds bit-for-bit as before. On foldCancelled nothing was
// folded and no request was sent, so t is left untouched (its pre-fold rollback/floor still valid)
// and the cancel exit's truncate-then-restore leaves the corrections re-queued here exactly once.
func (a *Agent) refold(ctx context.Context, t *turnRun) foldOutcome {
	// Re-queue the drained corrections FIRST so the rebuilt request carries them (armRequest's
	// buildRequest drains the queue again below), and hold the taken advice again for the same
	// reason (armRequest takes it again below).
	a.turns.restoreDeferred(t.deferred)
	a.turns.restoreAdvice(t.advice)
	r := a.foldFor(ctx, t.turn, foldOverflow)
	if r.end == foldEndCancelled {
		return foldCancelled // leave t untouched; the caller routes the cancel
	}
	// A fold that ran ended the conversation on the overflow bridge: the compaction lane's advise
	// runs, started as the fold began, are joined onto it before the request is rebuilt from it, so
	// the retried request carries the re-brief (sessionBriefing.joinBridge, briefing.go).
	if r.end == foldEndFolded {
		a.briefing.joinBridge(ctx, a.landAdvice(t.turn))
	}
	// Re-derive every value the request depends on from the (possibly folded) conversation.
	// exchangeStart is re-anchored by the fold itself (compact.go). When nothing was folded the
	// conversation is untouched, so all three re-derive to what they already were.
	a.armRequest(t)
	if r.end == foldEndFolded {
		t.foldSpent = true // spend the Turn's one fold, shared by the predictive and reactive paths
		return foldFolded
	}
	return foldDeclined
}

// unknownWindowRemedy is appended to the two events a session with no known window can hit — the
// overflow give-up (below) and the compaction saturation notice (compact.go). Without a window the
// Budget is empty, so every growth bound falls back to one conservative assumed ceiling
// (compactUnknownWindowTranscriptTokens): the session is bounded, but bounded by a guess, and a
// guess that is too small silently shrinks what the model may hold while a guess that is too large
// still ends here. Either way the user is the only one who can replace the guess with the truth, so
// both events name the config key that does it rather than leaving a session that behaves oddly or
// fails identically until /clear (audit 2026-08-01).
const unknownWindowRemedy = "no context window is known for this model, so apogee is bounding what " +
	"it sends by a conservative assumption: set `context-window:` (in tokens) in your config, or use " +
	"a server that reports the window, and the growth bounds follow the real one"

// overflowGiveUpErr builds the give-up ErrorEvent's text from the sanitized message the provider
// produced. The provider's message always LEADS, unchanged, so a give-up stays what it always was
// (ADR 0018 decision 2); the remedy is appended only when the window is unknown, which is the one
// case where the user can act and where doing nothing wedges the session.
func (a *Agent) overflowGiveUpErr(overflowMsg string) string {
	if a.cfg.Context.MaxContextTokens > 0 {
		return overflowMsg
	}
	return overflowMsg + " — " + unknownWindowRemedy
}

// turnOutcome classifies how the stream → parse → post-response phase ended.
type turnOutcome int

const (
	turnOK         turnOutcome = iota // a usable response (a nil-safe *Response is returned)
	turnCancelled                     // ctx was cancelled mid-stream, inside the re-stream hold-off or during the fallback resolver's wait
	turnFailed                        // an Upstream fault (already surfaced as an ErrorEvent)
	turnOverflowed                    // the request did not fit the model's context window — NOT surfaced; the caller owns the ErrorEvent
	turnCutOff                        // the main agent's reply was cut off after only an opening line, its re-send spent: the *Response is returned with the fault — NOT surfaced; the caller commits the text, then owns the ErrorEvent
	turnSwitched                      // the seat's Upstream moved to a fallback (or this Agent must follow a move made on it): the caller re-arms the request for the new binding and resends — NOT surfaced
)

// defaultRestreamBudget is how many times one Turn re-sends its request after a transient
// Upstream fault before the fault surfaces: three, so a dead upstream costs a Turn a bounded
// number of idle windows rather than one blip's worth of patience, and a routed provider being
// swapped out upstream has more than one hold-off to finish in.
const defaultRestreamBudget = 3

// restreamBudget reports how many re-streams one Turn may spend on transient faults — the same
// budget at every depth, and the one the compaction summary's re-stream shares. It reads
// Config.RestreamBudget, whose nil (an embedder's zero Config, every test Config) is
// defaultRestreamBudget and whose pointer to 0 never re-streams; a negative value is a budget
// already spent, which the `re-stream-budget:` row refuses before it can reach here.
func (a *Agent) restreamBudget() int {
	if a.cfg.RestreamBudget == nil {
		return defaultRestreamBudget
	}
	return *a.cfg.RestreamBudget
}

// defaultRestreamHoldoff is the base of the ladder the respond phase waits out before re-streaming
// a transient in-band fault: long enough for the momentary condition behind it — an aggregator
// swapping out the provider it routed to, a server shedding load — to pass, short enough that a
// human watching the stream reads the first re-stream as a stutter rather than a stall. Each
// further re-stream in the same Turn doubles it (restreamHoldoffFor), so a condition that outlasts
// one wait gets a longer one before the next attempt instead of three stutters in a row. An
// Agent's restreamHoldoff field overrides it; a zero field reads as this.
const defaultRestreamHoldoff = time.Second

// restreamHoldoffFor returns the wait before the Turn's re-stream number n, counted from zero:
// the Agent's base hold-off (restreamHoldoff, defaultRestreamHoldoff when unset) doubled n times,
// so the first re-stream keeps the base wait and each later one waits twice as long as the one
// before.
func (a *Agent) restreamHoldoffFor(n int) time.Duration {
	base := a.restreamHoldoff
	if base <= 0 {
		base = defaultRestreamHoldoff
	}
	return base << n
}

// holdOffRestream waits restreamHoldoffFor(n) and reports whether the wait completed — false
// means ctx was cancelled first, and the caller must route the cancel rather than re-stream into
// a context that is already gone.
func (a *Agent) holdOffRestream(ctx context.Context, n int) bool {
	timer := time.NewTimer(a.restreamHoldoffFor(n))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// respondAndReview streams one Upstream reply, parses its tool calls, builds the post-
// response working value, and runs the post-response hooks — re-calling the Upstream in
// place for an Outcome{Retry} decision (bounded by maxPostResponseRetries). A retrying
// decision that carries a correction (Inject != "") re-streams a corrected request in the
// same Turn (R1, amending catalogue C5): the superseded reply's text, when it has any, as an
// assistant message and then the correction are appended to the in-flight request —
// request-scoped, never committed to history — the exchange the sim's retry builders carried,
// minus the superseded tool calls, which no tool result answers and a strict provider rejects
// (applyRetry). Corrections accumulate across attempts (each retry appends
// onto the same request — the sim's escalating re-asks), bounded by the cap; at the cap
// the last response passes through with no further append. It returns the reviewed
// *Response on turnOK and turnCutOff, or nil with turnCancelled / turnFailed / turnOverflowed /
// turnSwitched. Once the hook loop resolves, every response passes the empty-reply guard
// (reviewedOutcome below), which faults a reply carrying neither visible text nor tool calls, and
// one cut off at the output cap before its answer.
//
// The third return is the fault message this call did NOT surface, non-empty on two outcomes. On
// turnOverflowed the ErrorEvent is deliberately withheld because an overflow is
// recoverable (fold the history, retry the request) and a recovered Turn must stay quiet.
// The caller owns that decision, so it also owns the give-up event — emitting the carried
// message verbatim keeps a give-up indistinguishable from the plain-fault path below. On
// turnCutOff it is withheld because the caller commits and shows the reply's text first. Every
// other outcome surfaces its own fault here, exactly as before, and carries "".
//
// One class of fault is re-streamed rather than surfaced: a TRANSIENT fault (the provider's
// Retryable verdict — a 429/5xx/provider_unavailable an aggregator wrapped in an HTTP 200
// partway through the stream, or a body cut mid-stream by an EOF or a network timeout — both
// past where the client's own HTTP retries can reach, or a stream the idle timeout cut). The Turn
// re-sends the SAME request up to its re-stream budget (t.restreamsSpent against restreamBudget),
// waiting out a doubling hold-off before each re-send, at every depth — a child gets the budget
// depth 0 gets — and only the loop does it: the provider stays a wire, and StreamResetEvent — the
// same signal an Outcome{Retry} emits, which a streaming Driver already reads as "discard the
// partial reply, it is coming again" — is the loop's to emit, once per re-stream. A recovered
// re-stream is SILENT, exactly as a recovered overflow fold is; the fault that finds the budget
// spent, of any class, surfaces as every fault always did.
//
// An Agent a host handed a FallbackResolver (WithFallbackResolver) asks it before surfacing a fault
// that is the upstream's own (consultFallback): the resolver may answer that the primary recovered,
// and the same request is resent there once per Turn with a fresh re-stream budget; any other answer,
// any other fault, or no resolver surfaces the fault as above. A fault on an Upstream the Agent's
// sharedUpstream has since been replaced past is resent on the current one without asking
// (faultedOnRetiredUpstream).
//
// One class of REPLY is re-sent too, at the same ceiling: a reply the engine's own output cap cut
// off (FinishLength) before its answer, with no tool call. Its spend under the cap varies from pass
// to pass and the same request has been seen answering on its second run (30a3b2df), so the Turn
// re-sends the IDENTICAL request once, MaxTokens left at the cap it just sent — the benchmark saw
// 4 of 5 retry replies fit that cap, so raising it bought little and cost the larger spend
// (ADR 0046 decision 4 as amended 2026-12-12). Two shapes share the one latch (t.capRetrySpent,
// spendCapRetry), which is its own so neither the transient re-stream nor a Reaction's
// Outcome{Retry} pays for it; they differ in where they are decided:
//
//   - Reasoning only, not one visible token (isCappedReasoningOnly): decided BEFORE the
//     post-response Moment, because the cascade judges a reply the model meant, and a reply with
//     nothing in it but reasoning is not one yet.
//   - Only an opening line of visible text (isCappedBeforeAnswer, 2026-12-18): decided AFTER the
//     Moment, on the response as the cascade left it, because the text may hold a call the tool-call
//     salvage guard reads, or a Reaction may have edited it — a reply that now carries a call runs
//     the call. A retry the cascade asked for and the loop honoured goes first. What the discarded
//     reply's pass queued for the next request goes with it (turnLifecycle.dropQueuedSince).
//
// Both are engine behaviour, so they hold under Bypass. What Bypass takes away is the key
// `reasoning-off-after-stall`, under which the re-send of either shape, like every request after a
// reply of reasoning only or a capped one that showed little else (isCappedMostlyReasoning), asks for
// reasoning off (ReasoningPaused). The re-sent reply then takes the ordinary
// path — a second cut-off faults through reviewedOutcome, naming the cap it hit again.
//
// Under that same key the engine may also end a reply itself: one that reasons past its model's
// limit and has shown no visible text (reasoningCutLimit, ADR 0050, amendment 2026-12-24). The
// stream stops there, a ReasoningCutEvent and a StreamResetEvent go out, and the same request is
// sent again asking for reasoning off, before any post-response Moment. It has its own budget, one
// per Turn (t.reasoningCutSpent, spendReasoningCut), so it spends neither the cap retry nor an
// Outcome{Retry}, and the re-sent reply still has both. A cancel that lands with the cut wins.
func (a *Agent) respondAndReview(ctx context.Context, t *turnRun) (*domain.Response, turnOutcome, string) {
	// The Turn's identity and its request, aliased for readability — everything below reads them
	// unchanged, and the only writes back to t are the re-stream counter, the cap-retry latch, the
	// reasoning-cut latch, the recovery-retry count, the last reply's reported spend and the
	// recovered-resend latch (consultFallback).
	turn, req := t.turn, t.req
	for attempt := 0; ; {
		isPaused := a.ReasoningPaused() // read before the send: what this attempt asks for
		watch := a.watchReasoning(t, isPaused)
		reply := a.streamResponse(ctx, turn, req, watch)
		if ctx.Err() != nil {
			return nil, turnCancelled, "" // a cancel masquerades as a stream error; ctx wins
		}
		if reply.cut {
			a.spendReasoningCut(t, watch)
			continue
		}
		if reply.failed {
			if reply.overflow {
				return nil, turnOverflowed, reply.errMsg
			}
			if a.faultedOnRetiredUpstream(reply) {
				// The seat moved off the Upstream this request went out on while it streamed, so the
				// fault is the retired server's: resend on the current one, spending nothing and
				// asking the resolver nothing — it has already answered for that server. A move that
				// carried a fallback binding this Agent has not applied yet goes back to step, which
				// re-arms the request for it (turnSwitched): the request was built for the primary's
				// window, model and profile.
				a.cfg.Events.Emit(domain.StreamResetEvent{EventBase: a.base(turn)})
				if a.rehomePending() {
					return nil, turnSwitched, ""
				}
				continue
			}
			if isPaused && a.refusedReasoningOff(reply) {
				// The server will not take the off rung — a model whose reasoning is mandatory, say —
				// so this request goes out once more at the user's effort, as it would have without
				// the key. Dropping the latch first is what bounds this: only a further stall sets it.
				// The refusal is remembered, so no later reply of the Exchange is cut to ask again.
				a.turns.reasoningStalled.Store(false)
				a.turns.offRefused = true
				a.cfg.Events.Emit(domain.StreamResetEvent{EventBase: a.base(turn)})
				continue
			}
			if reply.retryable && t.restreamsSpent < a.restreamBudget() {
				// One of the Turn's budgeted re-streams. Spend the counter first, so a fault past
				// the budget takes the give-up path below however this attempt ends, then tell
				// observers the tokens streamed before the fault are superseded and hold off long
				// enough for a routed provider to be swapped out upstream — the rung is the count
				// BEFORE the spend, so the first re-stream waits the base hold-off and each later
				// one twice the previous. A cancel arriving during that wait is a cancel like any
				// other — routed just below, never fallen through to the fault.
				rung := t.restreamsSpent
				t.restreamsSpent++
				a.cfg.Events.Emit(domain.StreamResetEvent{EventBase: a.base(turn)})
				if a.holdOffRestream(ctx, rung) {
					continue
				}
				if ctx.Err() != nil {
					// The wait ended because the ctx was cancelled, not because it elapsed. Cancel
					// semantics are uniform wherever the cancel lands (the guard above is the same
					// call): the Turn rolls back to a serializable boundary and RESUMES, so it must
					// not degrade to an abandoned Turn — and no ErrorEvent, because a cancel is the
					// user's own act, not a fault they must act on. The StreamResetEvent already
					// emitted is consistent with that rolled-back Turn: the partial reply it told
					// observers to discard is exactly what the rollback drops.
					return nil, turnCancelled, ""
				}
			}
			switch a.consultFallback(ctx, t, reply) {
			case fallbackResend:
				continue
			case fallbackSwitched:
				// The seat moved to a fallback: step re-arms the request for it and resends.
				return nil, turnSwitched, ""
			case fallbackCancelled:
				// A cancel during the resolver's wait is a cancel like the one inside the re-stream
				// hold-off above: roll back and resume, no ErrorEvent.
				return nil, turnCancelled, ""
			}
			a.emitLoopFault(turn, reply.errMsg)
			return nil, turnFailed, ""
		}

		// The reply ended on Done, so it is used — but a reply that skipped undecodable chunks may
		// be missing text or a call, and looking clean must not hide that: one note per completion.
		if reply.malformed > 0 {
			a.cfg.Events.Emit(domain.MalformedChunksEvent{EventBase: a.base(turn), Count: reply.malformed})
		}

		// The parse is per call: a call whose arguments are not a JSON object stays in the
		// Response marked (domain.ToolCall.Malformed) and is answered on its own at dispatch, its
		// error tool-result row being its surface — no ErrorEvent — while its siblings run.
		nativeCalls := parseToolCalls(reply.toolCalls)

		resp := a.assembleResponse(turn, req.View(), reply, nativeCalls)
		t.replySpend = 0
		if reply.usage != nil {
			t.replySpend = reply.usage.CompletionTokens
		}

		if !t.capRetrySpent && isCappedReasoningOnly(resp) {
			a.turns.reasoningStalled.Store(true)
			a.spendCapRetry(t)
			continue
		}

		// The post-response Moment: one cascade, whose builtin Floor guards run FIRST (ADR 0071)
		// because they are engine behaviour every model runs with, so a looping or malformed
		// response is repaired before anything armed above them looks at it. Whoever asks, the
		// retry is the SAME budget — the Turn re-streams either way, and separating them would let
		// the ladder spend it twice — which is why the remaining budget rides the payload: it is
		// what decides whether a builtin's retry takes the Turn away from the legs below. The Turn's
		// honoured recovery retries ride the response, so the empty-response recovery can tell its
		// first retry from the later ones under `empty-retry-ladder` (recoverEmpty).
		resp.SetEmptyRetries(t.emptyRetries)
		queued := a.turns.queueMark()
		out, recoveryFired, fireErr := a.firePostResponse(ctx, domain.PostResponseMoment{
			Resp:      resp,
			Retryable: attempt < maxPostResponseRetries,
		})
		// Judged on the response as the cascade left it, so a call a guard salvaged out of the reply is
		// no stall, and before any retry is decided, so the retry is already sent with reasoning off —
		// the tool-call-repair retry of a call the cap cut off and the cap re-send of an opening line
		// included (isCappedMostlyReasoning).
		if isReasoningStall(resp) || a.isCappedMostlyReasoning(resp, t.replySpend) {
			a.turns.reasoningStalled.Store(true)
		}
		// A post-response reaction that faulted (a panic is recovered into an ErrorEvent and the
		// cascade goes on; only a returned error reaches here) asks for nothing: the model did
		// reply, so proceed with the response as reviewed so far rather than abandon.
		if fireErr == nil && out.Retry && attempt < maxPostResponseRetries {
			// The retry attempts are counted HERE rather than in the loop header because the
			// transient-fault re-stream above loops back through that header too, and a blip must
			// not spend a reaction's retry budget: separate remedies, separate budgets. A retry
			// the loop acts on while the empty-response recovery guard was booked is that guard's:
			// the builtin leg stops at the first retry, and with budget left the armed leg never
			// runs, so no later reaction can have asked instead (fireCascade).
			attempt++
			if recoveryFired {
				t.emptyRetries++
			}
			a.applyRetry(turn, req, resp, out.Inject)
			continue
		}
		if !t.capRetrySpent && a.isCappedBeforeAnswer(resp, t.replySpend) {
			// The model never sees the reply being discarded, so advice and corrections about it
			// must not ride the next request.
			a.turns.dropQueuedSince(queued)
			a.spendCapRetry(t)
			continue
		}
		return a.reviewedOutcome(t, resp, recoveryFired)
	}
}

// spendCapRetry spends the Turn's one cap retry, which the caller then runs by going round again
// with the SAME request, its ceiling untouched — the cap the first attempt was sent with, whether
// the loop's stamp or a pre-request hook's. It sets the latch first, so a second cut-off faults
// however this attempt ends, and tells observers that what streamed so far is superseded. No
// hold-off: nothing upstream faulted, the model simply ran out.
func (a *Agent) spendCapRetry(t *turnRun) {
	t.capRetrySpent = true
	a.cfg.Events.Emit(domain.StreamResetEvent{EventBase: a.base(t.turn)})
}

// fallbackStep is what consultFallback leaves the respond phase to do with a fault it would abandon
// the Turn for.
type fallbackStep int

const (
	fallbackAbandon   fallbackStep = iota // surface the fault and abandon the Turn, as with no resolver
	fallbackResend                        // resend the same request; the reset is already emitted
	fallbackCancelled                     // ctx was cancelled during the resolver's wait
	fallbackSwitched                      // the seat moved to a fallback (rehome); the reset is already emitted, and step re-arms the request
)

// rehomePending reports whether the Agent's sharedUpstream carries a rehome binding this Agent has
// not applied yet — a fallback another Agent on the seat moved it onto (followUpstream).
func (a *Agent) rehomePending() bool {
	gen, b := a.seating.upstream.binding()
	return b != nil && gen != a.seating.appliedGen
}

// faultedOnRetiredUpstream reports whether reply faulted on an Upstream the Agent's sharedUpstream
// has been replaced past since the request went out — a fault of the server the seat already left,
// which the resolver has already answered for. Only an Agent with a resolver asks, and only about a
// fault that would have reached it (FallbackEligible): with no resolver the loop is unchanged.
func (a *Agent) faultedOnRetiredUpstream(reply completion) bool {
	return a.seating.fallback != nil && reply.fault.FallbackEligible() && a.seating.upstream.replacedSince(reply.generation)
}

// consultFallback is the respond phase's last stop before it abandons a Turn for a failed reply: when
// the Agent holds a FallbackResolver and the fault is the upstream's own (FallbackEligible — the
// transient re-stream budget already spent on it, or a class that budget never covers), it asks the
// resolver what to do, telling it whether this Turn has already spent its one recovered resend
// (t.recoveredSpent). Any other fault, or no resolver, abandons at once, so the loop is exactly what
// it was without one — and so does a fault on a holder a server switch retired (sharedUpstream.retire):
// a background workflow child left on the client the human moved the session off abandons as it did
// before Server fallback (ADR 0089) and never asks the resolver.
//
// A "recovered" answer resends the same request on the same Upstream with a fresh re-stream budget:
// the latch flips first, so a second fault in this Turn reaches the resolver flagged and a second
// "recovered" is read as none, and the StreamResetEvent tells observers the partial reply is
// superseded, as the re-stream path does. A "switch" rehomes the seat onto the fallback the answer
// names (rehome) — whatever the recovered latch says, since the move is to another server — and
// leaves step to re-arm the request for it; a switch whose answer cannot be applied, and "none",
// abandon. A ctx cancelled during the wait is the user's cancel whatever the resolver answered.
func (a *Agent) consultFallback(ctx context.Context, t *turnRun, reply completion) fallbackStep {
	if a.seating.fallback == nil || !reply.fault.FallbackEligible() || a.seating.upstream.isRetired() {
		return fallbackAbandon
	}
	answer := a.consultResolver(ctx, FallbackReport{
		Server:         a.cfg.ServerName,
		Model:          reply.requested,
		Fault:          reply.fault,
		RecoveredSpent: t.recoveredSpent,
	})
	if ctx.Err() != nil {
		return fallbackCancelled
	}
	if answer.Verdict == FallbackSwitch {
		if !a.rehome(t.turn, reply, answer) {
			return fallbackAbandon
		}
		a.cfg.Events.Emit(domain.StreamResetEvent{EventBase: a.base(t.turn)})
		return fallbackSwitched
	}
	if answer.Verdict != FallbackRecovered || t.recoveredSpent {
		return fallbackAbandon
	}
	t.recoveredSpent = true
	t.restreamsSpent = 0
	a.cfg.Events.Emit(domain.StreamResetEvent{EventBase: a.base(t.turn)})
	return fallbackResend
}

// yieldsLoadingWait reports whether this Agent's requests yield the provider's wait on a server
// still loading its model to the seat's fallback resolver (provider.Request.SkipLoadingWait):
// only when the seat's bound server entry names a non-empty `fallback:` list (FallbackListNamer),
// never merely because a resolver is installed — the TUI installs one on every session. With no
// resolver the request waits; a resolver that cannot say is read as naming one.
func (a *Agent) yieldsLoadingWait() bool {
	if a.seating.fallback == nil {
		return false
	}
	namer, ok := a.seating.fallback.(FallbackListNamer)
	return !ok || namer.NamesFallback()
}

// applyRetry prepares the Turn's next attempt for a retry the caller has already counted, and is
// the ONE place a re-stream is set up: a Floor guard's retry and a post-response Reaction's Outcome{Retry}
// take it identically, because the two differ only in who asked.
//
// It tells observers the tokens emitted this attempt are superseded, so a streaming UI discards them
// before the retry streams afresh, and then — when there is a correction to carry — appends the
// corrective exchange onto the retried request (R1): the superseded reply's text as an assistant
// message, then the correction (correctRetry). The superseded reply's tool calls never ride the
// request: no tool result answers them, and a strict provider rejects an unanswered tool call with
// HTTP 400. A superseded reply with tool calls and no text therefore appends no assistant message,
// and its correction goes at the request's end as the tail stands. An inject-less retry stays a
// bare re-stream of the request. AppendSupersededAssistant freezes the request's committed length,
// so the next attempt's post-response scanners (req.View()) see committed history + the response
// under review, NOT this superseded appendage — the sim ran its retry-cycle detectors against the
// unmutated request (item 10).
//
// The correction is placed by correctRetry: into the system message after an empty reply on a
// tool-result tail, and never there after a reply with tool calls and no text. A task list the request carries on its
// tail then follows the retry exchange (carryTaskListOnRetry), so a retry that appended a superseded
// reply still carries it last.
func (a *Agent) applyRetry(turn int, req *domain.Request, resp *domain.Response, inject string) {
	a.cfg.Events.Emit(domain.StreamResetEvent{EventBase: a.base(turn)})
	if inject == "" {
		return
	}
	req.AppendSupersededAssistant(resp.Text())
	a.correctRetry(req, resp, inject)
	a.carryTaskListOnRetry(req)
}

// correctRetry places a retry's correction once the superseded reply's text, if any, rides req. A
// reply with text takes injectCorrection's placement.
//
// An empty reply — neither text nor a tool call — on a tool-result tail has its correction folded into
// the system message (Request.InjectContext), under `stable-system-message` too. In the hosted bench
// where that key put this nudge on the tool result, the first retry came back empty far more often
// than with the key off (ADR 0072, adr-0072-amend-1230). The change rides the retried request alone:
// the next request is built afresh with the session's system message. On any other tail an empty
// reply's correction takes injectCorrection's placement.
//
// A reply with tool calls and no text left no assistant message behind, so the correction goes at the
// request's end as the tail stands (Request.InjectContextOnTail), whatever `stable-system-message`
// says and under Bypass too: on a tool-result tail it rides that result as an engine note, ahead of
// the wrap-up directive, so the system message and the prompt-cache prefix stay as they were;
// folding it into the system message instead would change both on every loop-breaker firing. On a
// user tail it takes InjectContext's placement, before the message that opens the current Exchange,
// as intended: before the opening ask on an exchange-opening `tool-call-repair` and on an
// Interjection tail (so before the human's ask, behind every tool turn), and before the earlier
// correction on a retry tail an earlier text retry left. A retry tail holding a request-stamped
// note takes the correction inside it, ahead of that note.
func (a *Agent) correctRetry(req *domain.Request, resp *domain.Response, inject string) {
	if resp.Text() == "" && len(resp.ToolCalls()) > 0 {
		req.InjectContextOnTail(inject, wrapUpNoteTopic)
		return
	}
	stable := a.stableSystem() && !(resp.Text() == "" && endsInToolResult(req))
	injectCorrection(req, inject, stable)
}

// endsInToolResult reports whether req's last message is a tool result.
func endsInToolResult(req *domain.Request) bool {
	msgs := req.State().Messages
	return len(msgs) > 0 && msgs[len(msgs)-1].Role == domain.RoleTool
}

// carryTaskListOnRetry moves the task list the request carries on its tail under
// `stable-system-message` into the user message that now ends the retry exchange — the correction
// after a superseded assistant message — so that one request-scoped message holds the correction and
// the list, after the superseded reply, and the system message stays as it was (Request.MoveNoteToRetryTail). A retry that appended no such message
// (a superseded reply with no text, on a tool-result tail) leaves the list where stampRequestTail put it, and
// a request that carries no tail list — the key off, Bypass on, or a tool result still showing the list
// (taskListShown) — is left alone.
func (a *Agent) carryTaskListOnRetry(req *domain.Request) {
	if list, ok := a.taskListNote(); ok {
		req.MoveNoteToRetryTail(taskListNoteTopic, list)
	}
}

// injectCorrection places one request-scoped correction — a deferred correction, or a retry's
// correction (bar one whose superseded reply had tool calls and no text, which correctRetry places on
// the tail as it stands) — role-safely on req. With stable (the live `stable-system-message`
// accessor: the key, and Bypass off; correctRetry clears it for an empty reply on a tool-result tail) a tool-result tail takes it as an engine note on that result
// (Request.InjectContextOnTail), fenced ahead of the wrap-up directive, which stays last, so the
// system message stays as it was; without it a tool-result tail
// folds it into the system message (Request.InjectContext). A user or assistant tail places it the
// same way either way.
func injectCorrection(req *domain.Request, inject string, stable bool) {
	if stable {
		req.InjectContextOnTail(inject, wrapUpNoteTopic)
		return
	}
	req.InjectContext(inject)
}

// emptyReplyErrFmt is the fault text an empty reviewed reply surfaces. It names the finish reason
// because that is the one diagnostic the reply itself carries: "stop" says the Upstream believed it
// answered (an aggregator's in-band error on an HTTP 200, a model that emitted nothing), "length"
// says the reply was cut off before any visible token, and an empty reason says the stream ended
// without one.
//
// The fault always ends with one empty-response recovery clause (emptyRecoveryClause), because the
// same reason reads the same whether the recovery guard never fired or spent every retry it had,
// and a trace has to tell the two apart. The fault also reaches a parent MODEL: a delegated Turn's
// fault becomes the parent's error tool result (subAgentFaultPrefix).
const emptyReplyErrFmt = "upstream returned an empty reply (finish: %s)"

// The four empty-response recovery clauses, one of which ends every emptyReplyErrFmt fault
// (emptyRecoveryClause). The capped wording carries none: its own tail names the cap retry.
const (
	emptyRecoveryRetriedOnce  = " — empty-response recovery retried once"
	emptyRecoveryRetriedTimes = " — empty-response recovery retried %d times"
	emptyRecoveryNoRetryLeft  = " — empty-response recovery had no retry left"
	emptyRecoveryDidNotFire   = " — empty-response recovery did not fire"
)

// emptyRecoveryClause picks the clause that says what empty-response recovery did this Turn.
// retries is the count of recovery retries the Turn honoured (turnRun.emptyRetries) and firedLast
// says whether the guard was booked on the reply being judged. Honoured retries win: a recovery
// that retried and then met the budget's end still retried. With none honoured, a guard that fired
// on this reply found the Turn's shared post-response retry budget already spent by another guard
// or reaction — it had no retry left — and a guard that did not fire on it never fired this Turn,
// since every firing with budget left is honoured.
func emptyRecoveryClause(retries int, firedLast bool) string {
	switch {
	case retries == 1:
		return emptyRecoveryRetriedOnce
	case retries > 1:
		return fmt.Sprintf(emptyRecoveryRetriedTimes, retries)
	case firedLast:
		return emptyRecoveryNoRetryLeft
	default:
		return emptyRecoveryDidNotFire
	}
}

// cappedReplyErrFmt is the fault text for the one empty reply emptyReplyErrFmt would misdescribe:
// a reply that ran into the ceiling the engine itself stated (ADR 0046). The model DID answer — at
// length, for as long as apogee allowed it to — and stopped only because apogee said stop, so
// calling that "an empty reply" hides both the cap and the tokens burned reaching it (the
// 2026-08-12 incident spent 20,653 reasoning tokens and would have reported nothing but "empty").
// So the message names the ceiling and, when the model reasoned, roughly what it spent under it:
// those are the two numbers the remedy turns on — a larger max-output-tokens: for this server, or a
// task small enough to answer inside the current one. When the reply reasoned, the loop has already
// re-sent the request once at the same cap before this fault is reached (respondAndReview; ADR 0046
// decision 4 as amended 2026-09-19 and 2026-12-12) — a reasoning model's spend under the cap varies
// from pass to pass, and the same request has been seen answering on its second run (30a3b2df,
// 2026-09-14) — so the message then ends with cappedReplyRetriedTail, naming the cap the retry hit
// too: the reader is told the cheap remedy was tried and where it got to. A reply with nothing
// visible and no reasoning never retries and ends at the remedy, unless the Turn had already spent
// the retry on an earlier cut-off reply.
const cappedReplyErrFmt = "reply hit the output cap apogee set (%d tokens) with no visible text to " +
	"show for it%s — raise max-output-tokens: for this server or narrow the task%s"

// cappedReplyRetriedTail is the last clause of a cut-off reply's fault when the Turn spent its cap
// retry — cappedReplyErrFmt, cappedPreambleErrFmt, and cappedDelegateReplyErrFmt for an opening line:
// the number is the ceiling the re-sent request carried — the same cap the first attempt was sent
// with — so the reader knows the retry was run and how far it was allowed to go.
const cappedReplyRetriedTail = " — retried once at %d tokens and hit the cap again"

// cappedDelegateReplyErrFmt is the fault text for a CHILD's reply that ran into the same ceiling
// while carrying no tool call but visible text — the one case cappedReplyErrFmt above does not
// cover, an EMPTY capped reply being empty at every depth and keeping that message's reasoning-spend
// number. A truncated answer is not a result: it reads as one to the parent MODEL,
// which sees a tool result and no cut, so on 2026-08-25 a capped delegate reply was accepted as a
// delegation's final answer and flowed back to a coordinator as a 223K-character "finding" that
// stopped mid-sentence. A human reading the main agent's transcript can see the cut and ask for the
// rest, so at depth 0 a long answer cut short still commits; a parent has no such recourse and gets
// a fault instead. A child's reply of only an opening line (isCappedBeforeAnswer) takes this wording
// too, after its one re-send, and then ends with cappedReplyRetriedTail.
const cappedDelegateReplyErrFmt = "delegate's reply hit the output cap apogee set (%d tokens) — " +
	"a truncated answer is not a result; narrow the task or raise max-output-tokens: for this server"

// cappedPreambleErrFmt is the fault text for the MAIN agent's reply cut off after only an opening
// line (isCappedBeforeAnswer) once the Turn's cap retry is spent. The text itself is committed and
// shown ahead of it (turnCutOff), so the message says why that text is not the end of the work. It
// says no COMPLETE tool call arrived, not that none was tried: a server that holds a call back until
// it is whole sends nothing of one the cap cut. The clauses are the cap, the reasoning spent under
// it (reasoningSpentClause) and cappedReplyRetriedTail.
const cappedPreambleErrFmt = "reply hit the output cap apogee set (%d tokens) after only an opening line " +
	"of visible text%s; no complete tool call arrived — the work was cut off, not finished; " +
	"raise max-output-tokens: for this server or narrow the task%s"

// The two bounds under which a cut-off reply's visible text is an opening line rather than an answer
// (isCappedBeforeAnswer): at most cutOffPreambleMaxTokens estimated tokens, and at most one part in
// cutOffPreambleShare of what the reply spent.
const (
	cutOffPreambleMaxTokens = 256
	cutOffPreambleShare     = 8
)

// reviewedOutcome resolves a reviewed response into respondAndReview's return, guarding the two
// cases that must not end the Exchange as answered: a reply cut off before its answer (below), and
// the one the Turn must not commit, a reply with nothing in it for the user — no visible text and no
// tool calls. That is an Upstream failure wearing a success's clothes (an in-band error delivered
// on an HTTP 200, a stream that ended before its first token), and committing it writes a blank
// assistant message that hides the failure behind an apparently-answered Turn. So it fails the Turn
// exactly as a stream fault does: one ErrorEvent from source "loop", then turnFailed with no
// response. A thinking-only reply — reasoning present, but no visible text and no tool calls —
// counts as empty: reasoning is not an answer to the user, and the Turn is just as much a non-answer
// for carrying it.
//
// Placement is load-bearing. It runs only after the Floor guards and the post-response hook loop
// have resolved, so the empty-response recovery guard keeps first claim on an empty reply (its retry
// re-streams the Turn before this is ever reached) and a retry that DID produce content passes
// through untouched. This fault is what remains once the recovery has spent its attempts: the guard
// is on for every model (ADR 0071), so the two are one ladder — recover first, and fail honestly
// only when recovery is exhausted or switched off (`empty-response-recovery: false`).
//
// WHAT counts as a non-answer is replyFault's judgment, and it is one rule wider on a DELEGATE: a
// child's output-capped reply with no tool call faults however much visible text it carries, because
// that text is a truncated answer no parent model can tell from a whole one. At depth 0 such a reply
// faults only when the text is no more than an opening line (isCappedBeforeAnswer). What the fault
// SAYS splits by finish reason too (emptyReplyFault): a reply cut off at the engine's own output cap
// names that cap instead of calling a 20k-token reply "empty" — and, when the Turn already re-sent
// the request at the same cap (t.capRetrySpent, respondAndReview), names the cap it re-sent at too.
//
// What the fault DOES is the same for every reply but one — one ErrorEvent from source "loop", then
// turnFailed, nothing committed. The one is the main agent's opening line: a human watched that text
// arrive, so it returns turnCutOff with the response and the fault, emits nothing, and step commits
// and shows the text ahead of the ErrorEvent. The one retry the loop runs happened before this was
// reached, and here there is no salvage of the reasoning and no Reaction.
//
// recoveryFired says whether the empty-response recovery guard was booked on resp; with the Turn's
// honoured recovery retries (t.emptyRetries) it picks the recovery clause the empty wording ends
// with (emptyRecoveryClause).
func (a *Agent) reviewedOutcome(t *turnRun, resp *domain.Response, recoveryFired bool) (*domain.Response, turnOutcome, string) {
	retriedAt := 0
	if t.capRetrySpent {
		retriedAt = a.sentOutputCap(t.req)
	}
	fault, faulted := a.replyFault(resp, t.replySpend, retriedAt, emptyRecoveryClause(t.emptyRetries, recoveryFired))
	if !faulted {
		return resp, turnOK, ""
	}
	if !a.isDelegate() && a.isCappedBeforeAnswer(resp, t.replySpend) {
		return resp, turnCutOff, fault
	}
	a.emitLoopFault(t.turn, fault)
	return nil, turnFailed, ""
}

// isCappedReasoningOnly reports whether a reply is the first of the two shapes the cap retry
// re-sends for (isCappedBeforeAnswer is the other): cut
// off at the output cap (FinishLength) with no tool call and no visible text, but with reasoning
// present. A capped reply that never reasoned is not that shape — nothing about it says a second
// pass would spend differently — and a reply with a tool call or visible text is not empty at all.
func isCappedReasoningOnly(resp *domain.Response) bool {
	if resp.FinishReason() != domain.FinishLength || len(resp.ToolCalls()) > 0 {
		return false
	}
	if strings.TrimSpace(resp.Text()) != "" {
		return false
	}
	_, reasoned := resp.Thinking()
	return reasoned
}

// isReasoningStall reports whether a reply is a stall: reasoning, but no visible text and no tool
// call, whatever it ended on. Reasoning is the readable channel or the opaque blocks, because some
// Claude models return their thinking as signed blocks with an empty text.
func isReasoningStall(resp *domain.Response) bool {
	if len(resp.ToolCalls()) > 0 || strings.TrimSpace(resp.Text()) != "" {
		return false
	}
	_, isReadable := resp.Thinking()
	_, blocks := resp.ThinkingBlocks()
	return isReadable || len(blocks) > 0
}

// refusedReasoningOff reports whether a failed reply may be a server refusing the off rung a stall
// asked for: a 4xx that is no transient class and no overflow (the caller has routed that one), on a
// request the user's own effort would have worded differently. The title call drops its own off rung
// on a refusal too (cmd/apogee, respondDroppingThinkingOff), but then states no effort at all. Any other 4xx costs one more request
// and then fails as it would have.
func (a *Agent) refusedReasoningOff(reply completion) bool {
	isClientError := reply.fault.Code >= http.StatusBadRequest && reply.fault.Code < http.StatusInternalServerError
	return isClientError && reply.fault.Code != http.StatusTooManyRequests &&
		!reply.retryable && a.resolvedEffort() != domain.EffortOff
}

// isCappedBeforeAnswer reports whether a reply was cut off at the output cap (FinishLength) having
// shown only an opening line: no tool call, and visible text that is both short
// (cutOffPreambleMaxTokens) and a small part of what the reply spent (cutOffPreambleShare). Both
// bounds are needed: a short answer under a small cap is most of its spend, and a long answer cut
// short is an answer whatever it spent on reasoning. reported is the completion tokens the server
// counted, 0 when it sent no usage; the spend is the larger of that and the estimate of the text
// plus the reasoning, because a server may count neither or hide the reasoning it spent.
//
// On a server that passes a tool call on only once it is complete, a call cut at the cap reaches
// apogee as this shape and never as a malformed call. apogee itself drops nothing: openToolCalls.flush
// (internal/provider/reply_accumulator.go) yields every opened call on every finish reason.
func (a *Agent) isCappedBeforeAnswer(resp *domain.Response, reported int) bool {
	if resp.FinishReason() != domain.FinishLength || len(resp.ToolCalls()) > 0 {
		return false
	}
	text := strings.TrimSpace(resp.Text())
	if text == "" {
		return false
	}
	visible := a.tokens.EstimateTokens(len(text))
	return visible <= cutOffPreambleMaxTokens && visible*cutOffPreambleShare <= a.cappedSpend(resp, reported, visible)
}

// cappedSpend is what a reply cut off at the output cap spent, for weighing what it showed against
// (isCappedBeforeAnswer, isCappedMostlyReasoning): the larger of reported, the completion tokens the
// server counted (0 when it sent no usage), and visible plus the estimate of the reasoning, because a
// server may count neither or hide the reasoning it spent. visible is the caller's estimate of what
// the reply showed.
func (a *Agent) cappedSpend(resp *domain.Response, reported, visible int) int {
	thinking, _ := resp.Thinking()
	return max(reported, visible+a.tokens.EstimateTokens(len(thinking)))
}

// isCappedMostlyReasoning reports whether a reply cut off at the output cap (FinishLength) is a stall
// although it shows something (2026-12-21, issue `reasoning-stall-capped-call`): it reasoned (the
// readable channel or signed blocks), it carries no intact tool call — none, or only calls whose
// arguments were cut off before they decoded — and what it showed, its visible text plus the raw
// arguments of those cut calls, is at most one part in cutOffPreambleShare of what it spent
// (cappedSpend). A cut call is weighed by its Malformed.Raw, the text the model sent, because its
// Arguments is "{}". Such a reply is a model that spent the cap reasoning and got only as far as an
// opening line or the start of a call, so for `reasoning-off-after-stall` it is a stall like a reply of
// reasoning only (isReasoningStall). An intact call is work to run, and a reply that showed more is an
// answer cut short, so neither is one.
func (a *Agent) isCappedMostlyReasoning(resp *domain.Response, reported int) bool {
	if resp.FinishReason() != domain.FinishLength {
		return false
	}
	_, isReadable := resp.Thinking()
	_, blocks := resp.ThinkingBlocks()
	if !isReadable && len(blocks) == 0 {
		return false
	}
	shown := len(strings.TrimSpace(resp.Text()))
	for _, call := range resp.ToolCalls() {
		if call.Malformed == nil {
			return false
		}
		shown += len(call.Malformed.Raw)
	}
	visible := a.tokens.EstimateTokens(shown)
	return visible*cutOffPreambleShare <= a.cappedSpend(resp, reported, visible)
}

// sentOutputCap is the reply ceiling the request carries right now — the loop's own stamp
// (newProjection) or a pre-request hook's override, whichever was set last; the cap retry re-sends
// the request with it untouched.
// Every request the loop builds is stamped, so the fallback to the loop's derivation is a guard
// against a Request constructed elsewhere, not a path the loop takes.
func (a *Agent) sentOutputCap(req *domain.Request) int {
	if sent := req.State().Sampling.MaxTokens; sent != nil {
		return *sent
	}
	return a.maxOutputTokens()
}

// replyFault decides whether a reviewed reply is a non-answer and, when it is, what the fault says.
// A reply carrying tool calls is never one: the loop has work to do, so a cut-off reply that still
// asked for a tool runs it and continues, at every depth.
//
// With no tool calls, three rules apply in this order. The historical rule goes first and stands
// unchanged for every depth: only a reply with no visible text either is empty, and emptyReplyFault
// picks between the empty and the capped wording for it. Its placement is load-bearing — a child's
// EMPTY capped reply is the reply whose reasoning spend is worth the most and the delegate wording
// below carries no such number, so emptiness is judged before depth is. Only a reply that did carry
// visible text reaches the DELEGATE rule: a child's (isDelegate) that hit the output cap faults
// for that text — see cappedDelegateReplyErrFmt for why a truncated delegate answer cannot be
// allowed to pose as the delegation's result. The last rule is the main agent's: a reply cut off
// after only an opening line (isCappedBeforeAnswer) faults, while a longer capped one is an answer a
// human can ask the rest of, and stands.
//
// spend is the completion tokens the server reported for the reply (turnRun.replySpend). retriedAt
// is the cap the Turn's one cap retry re-sent at, or 0 when no retry ran; the empty capped wording
// and both opening-line wordings read it. recovery is the
// empty-response recovery clause (emptyRecoveryClause); only the empty uncapped wording reads it.
func (a *Agent) replyFault(resp *domain.Response, spend, retriedAt int, recovery string) (string, bool) {
	if len(resp.ToolCalls()) > 0 {
		return "", false
	}
	if strings.TrimSpace(resp.Text()) == "" {
		return a.emptyReplyFault(resp, retriedAt, recovery), true
	}
	cutBeforeAnswer := a.isCappedBeforeAnswer(resp, spend)
	if a.isDelegate() && resp.FinishReason() == domain.FinishLength {
		fault := fmt.Sprintf(cappedDelegateReplyErrFmt, a.maxOutputTokens())
		if cutBeforeAnswer {
			fault += capRetriedClause(retriedAt)
		}
		return fault, true
	}
	if cutBeforeAnswer {
		return fmt.Sprintf(cappedPreambleErrFmt,
			a.maxOutputTokens(), a.reasoningSpentClause(resp), capRetriedClause(retriedAt)), true
	}
	return "", false
}

// reasoningSpentClause is the clause of a cut-off reply's fault that names roughly what the reply
// spent on reasoning, or "" when it did not reason. The number is an estimate through the calibrated
// chars→token estimator (emptyReplyFault).
func (a *Agent) reasoningSpentClause(resp *domain.Response) string {
	thinking, reasoned := resp.Thinking()
	if !reasoned {
		return ""
	}
	return fmt.Sprintf(", after roughly %d tokens of reasoning", a.tokens.EstimateTokens(len(thinking)))
}

// capRetriedClause is cappedReplyRetriedTail for the cap the Turn's cap retry re-sent at, or "" when
// retriedAt is 0 and no retry ran.
func capRetriedClause(retriedAt int) string {
	if retriedAt == 0 {
		return ""
	}
	return fmt.Sprintf(cappedReplyRetriedTail, retriedAt)
}

// emitLoopFault surfaces a loop-level fault as the ErrorEvent it has always been AND records its
// text on the lifecycle (turnLifecycle.noteFault), so a parent converting a faulted CHILD Exchange into a tool result
// can name the cause rather than point the parent model at an error only the human can see
// (runSubAgent). Every fault that ends an Exchange ABANDONED goes through here; the loop's
// non-fatal notices — an ignored @file reference, an unknown attached skill — deliberately do not,
// because nothing ended because of them.
func (a *Agent) emitLoopFault(turn int, err string) {
	a.turns.noteFault(err)
	a.cfg.Events.Emit(domain.ErrorEvent{EventBase: a.base(turn), Source: "loop", Err: err})
}

// emptyReplyFault picks the fault text for a reply with nothing in it, on the one diagnostic that
// tells the two kinds of empty apart. A finish reason of "length" says the reply was CUT OFF — and
// since ADR 0046 every request states a ceiling, that cut is the engine's own cap far more often
// than anything upstream — so it gets cappedReplyErrFmt, naming the cap and the reasoning spent
// under it. Every other reason (an in-band error on an HTTP 200, a stream that ended before its
// first token, a reason the engine has never heard of) keeps emptyReplyErrFmt, ended by recovery —
// the clause naming what empty-response recovery did this Turn (emptyRecoveryClause).
//
// Two limits of the numbers it reports are deliberate, not defects. The reasoning spend is an
// ESTIMATE through the calibrated chars→token estimator — the Response carries the reasoning text,
// never the server's count of it — hence "roughly". And the cap named is the loop's own value for
// this Agent, so a pre-request hook that overrode MaxTokens for that one request would leave the
// message naming the engine's ceiling rather than the hook's; the engine's is the one an operator
// can act on with max-output-tokens:. The cap the retry re-sent at (retriedAt, 0 when the
// Turn ran none) is the exception: it is the number the request actually carried, because telling
// the reader what the retry was allowed is the whole point of naming it.
func (a *Agent) emptyReplyFault(resp *domain.Response, retriedAt int, recovery string) string {
	if resp.FinishReason() != domain.FinishLength {
		return fmt.Sprintf(emptyReplyErrFmt, resp.FinishReason()) + recovery
	}
	return fmt.Sprintf(cappedReplyErrFmt,
		a.maxOutputTokens(), a.reasoningSpentClause(resp), capRetriedClause(retriedAt))
}

// assembleResponse applies the model profile's parse seam to the collected completion (D5/D6).
// The collector has already stripped the reply's inline thinking/harmony channel out of the
// visible content (collectCompletion); this drops the native calls the loop could not dispatch
// (dispatchableCalls), and — only when the structured native path produced no usable calls —
// recovers a text-format tool call from that stripped content, removing the call's markup from the
// committed text, assigning it a deterministic Turn-derived ID (so snapshot/resume and tests
// stay stable, unlike the oracle's wall-clock ID) and decoding its schema-typed arguments against
// the tool menu (decodeTextCallArgs). The model's reasoning (the Upstream-split
// channel — `reasoning_content` or its `reasoning` alias — joined with any stripped inline
// channel) rides on the Response so assistantMessage can preserve it in history, and so do the
// reply's opaque signed reasoning blocks with the model they are bound to. For a native,
// no-inline-thinking profile the stripper and text parser are no-ops, so visible == the wire
// content and calls == nativeCalls — byte-identical to the pre-profile path.
func (a *Agent) assembleResponse(turn int, view domain.LoopView, rep completion, nativeCalls []domain.ToolCall) *domain.Response {
	visible := rep.content

	calls := a.dispatchableCalls(turn, nativeCalls)
	if len(calls) == 0 {
		// The native channel found nothing, so the text parser is the only tool-call source
		// (D5). It yields at most one call; native profiles return the no-op parser, so this is
		// a no-op there.
		if call, found := a.textParser.ParseToolCall(visible); found {
			visible = a.textParser.StripToolCall(visible)
			call.ID = fmt.Sprintf("text_call_%d", turn)
			call.Arguments = decodeTextCallArgs(call, view.Tools())
			calls = []domain.ToolCall{call}
		}
	}

	resp := domain.NewResponse(visible, rep.thinking, calls, rep.finish, view)
	if len(rep.thinkingBlocks) > 0 {
		resp.SetThinkingBlocks(rep.requested, rep.thinkingBlocks)
	}
	return resp
}

// decodeTextCallArgs returns a recovered text-format call's arguments with each string value
// JSON-decoded whose property in the called tool's menu schema does not admit a string
// (processing.DecodeSchemaTypedArgs): a text format carries every value as text, so the schema
// is the only place `42` the integer differs from `42` the string. A call naming a tool the menu
// does not offer keeps its arguments untouched; native calls never come here, their wire already
// typed them.
func decodeTextCallArgs(call domain.ToolCall, menu []domain.ToolDef) json.RawMessage {
	for _, def := range menu {
		if def.Name == call.Tool {
			return processing.DecodeSchemaTypedArgs(call.Arguments, def.Schema)
		}
	}
	return call.Arguments
}

// dispatchableCalls drops the native tool calls the loop cannot run — an entry missing the tool
// name it routes on or the id its result is keyed to — on processing.WellFormedToolCall's rule,
// the same one the probe's battery refuses to count such an entry as evidence under (C-18). The
// probe had been made stricter than the loop it speaks for: a server answering `tool_calls:[{}]`
// scored nothing in the battery yet reached dispatch here, where an id-less call's result goes
// back as a tool message whose omitempty tool_call_id drops off the wire — a result the server
// cannot match to any call, on a Turn the model never asked for.
//
// A drop is REPORTED, once per reply, as an ErrorEvent from source "processing": the server sent a
// shape the loop could not use, and blaming the model for the silence that follows would misdirect
// the remedy. No ID is ever synthesised for a native call: an invented id echoed back is an id the
// server never issued, which is the unusable echo this filter exists to prevent. A call that has
// both but arguments that are not a JSON object is NOT dropped here: it is kept, marked Malformed,
// and answered on its own at dispatch (prepareCall).
//
// The surviving calls are dispatched as before; a reply whose calls ALL fall here reads to the
// caller exactly like one that carried none — the text parser gets its turn, then replyFault.
func (a *Agent) dispatchableCalls(turn int, calls []domain.ToolCall) []domain.ToolCall {
	var kept []domain.ToolCall
	for _, c := range calls {
		if processing.WellFormedToolCall(c.Tool, c.ID) {
			kept = append(kept, c)
		}
	}
	dropped := len(calls) - len(kept)
	if dropped == 0 {
		return calls
	}
	a.cfg.Events.Emit(domain.ErrorEvent{
		EventBase: a.base(turn),
		Source:    "processing",
		Err: fmt.Sprintf("processing: dropped %d of %d tool_calls entries with no tool name or no id — "+
			"a call the loop can dispatch needs both", dropped, len(calls)),
	})
	return kept
}

// malformedTwiceFault reports the Exchange-ending fault of the Two-Turn exit: ok is true when calls
// carries a Malformed call and so did the previous committed Turn of the current Exchange — its
// last assistant message. The message names the first malformed call of calls and its parse error.
//
// The marker lives on the in-memory committed calls only (json:"-"), so after a session resume the
// previous Turn reads as well formed and the exit waits one Turn more.
func (a *Agent) malformedTwiceFault(calls []domain.ToolCall) (string, bool) {
	current := firstMalformedCall(calls)
	if current == nil || !a.previousTurnWasMalformed() {
		return "", false
	}
	return fmt.Sprintf("%v: the model sent malformed arguments for %s on two Turns in a row (%v); the Exchange ends here",
		processing.ErrMalformedToolCall, current.Tool, current.Malformed.Err), true
}

// previousTurnWasMalformed reports whether the last assistant message committed in the current
// Exchange carried a Malformed call. The walk runs back from the end to the Exchange boundary and
// stops at the first assistant message, so an interjection or a tool result in between is passed
// over and a Turn before the last one is never read.
func (a *Agent) previousTurnWasMalformed() bool {
	for i := a.conv.Len() - 1; i >= a.exchangeBoundary(); i-- {
		if m := a.conv.At(i); m.Role == domain.RoleAssistant {
			return firstMalformedCall(m.ToolCalls) != nil
		}
	}
	return false
}

// firstMalformedCall returns the first call of calls the parser marked Malformed, or nil.
func firstMalformedCall(calls []domain.ToolCall) *domain.ToolCall {
	for i := range calls {
		if calls[i].Malformed != nil {
			return &calls[i]
		}
	}
	return nil
}

// streamResponse is the Turn's Upstream call: collectCompletion with the observer that makes the
// stream LIVE. Each content Delta emits a TokenEvent for the newly-revealed VISIBLE content as it
// arrives (the live half of §6 #6); while the accumulated content ends inside an unclosed inline
// reasoning span (stripper.IsMidChannel), token emission is HELD so a model that inlines
// thinking/harmony channels never leaks that markup onto a live stream (item 3), and the
// channel's visible text is revealed once its span closes. A native / no-inline-thinking
// profile's stripper is never mid-channel and returns the content untouched, so every content
// delta up to the strip throttle's floor (below) emits verbatim and unbuffered — byte-identical to
// the pre-profile loop. Each native
// reasoning Delta emits a ReasoningEvent verbatim (the server already split the channel; the
// provider never yields an empty Thinking chunk), and the terminal Done calibrates the token
// estimator and emits the Turn's UsageEvent right there — observation only: the text still
// reaches history through the completion the collector returns. What the collector records —
// the drained body, the cancel masquerade the caller resolves with ctx.Err(), the overflow and
// retryable bits — is its doc's.
//
// A PRE-OPENED delimited profile (ThinkingProfile.PreOpened — minimax-m3, whose chat template
// opens the channel before the model's first byte) starts the stream mid-think: the content
// carries no opener, only the closer, so the stripper holds every content delta until that
// closer lands, and the hold is SILENT — StripThinking sees no span before the closer, so no
// ReasoningEvent fires for the pre-opened text until the closer turns it into one span, emitted
// whole at that moment. The first DeltaThinking of the stream releases the hold (splitSeen): a
// server that splits reasoning into `reasoning_content` consumed the pre-opened span itself,
// so its content streams live exactly as today. The bound this leaves: on a non-splitting
// server a reply that never emits the closer, and on a splitting server a reply that carries no
// DeltaThinking at all (the model skipped reasoning, or thinking is off for the turn), is held
// to its MessageEvent — nothing on the wire tells those apart from a pre-opened span before
// the first delta, and streaming them live would re-leak the span this hold exists to catch.
//
// Each strip pass re-reads the whole accumulation, so a pass per delta is quadratic in the reply.
// Past streamStripFloor accumulated bytes the pass is THROTTLED (streamStripDue): it re-runs only
// once streamStripStride new bytes have arrived since the last one, so the live stream advances in
// stride-sized steps instead of per delta. At or below the floor every delta is stripped, exactly
// as before. A terminal Delta (Done, error, overflow) flushes the bytes a throttled pass left
// unscanned, so the live stream still ends where it would have unthrottled; the committed message
// never depends on any of this — collectCompletion strips the full text once, after the drain.
//
// watch carries the reply's reasoning limit. The observer keeps it current and ends the reply
// (completion.cut) once a cut is due while reasoning is still running: on a DeltaThinking, or in a
// strip pass that leaves the inline channel open. A pre-opened span no server splits is never
// weighed before its closer, because none of it is emitted before then.
func (a *Agent) streamResponse(ctx context.Context, turn int, req *domain.Request, watch *reasoningWatch) completion {
	// The last reading described the request before this one (contextReading).
	a.reading.forget()

	var content strings.Builder // the observer's own accumulation: the visible/reasoning split is prefix-stable over it
	emitted := 0                // bytes of stripped visible content already sent as TokenEvents this stream
	scanned := 0                // length of the accumulation the last strip pass read
	splitSeen := false          // the server split reasoning into its own field this stream: a pre-opened hold is released
	strip := func() (isMidChannel bool) {
		acc := content.String()
		scanned = len(acc)
		isMidChannel = a.stripper.IsMidChannel(acc, splitSeen)
		visible, reasoning := a.stripper.Strip(acc)
		if !isMidChannel {
			emitted = a.emitVisibleDelta(turn, visible, emitted)
		}
		watch.visible = visible
		watch.inline = a.emitReasoningDelta(turn, reasoning, watch.inline)
		return isMidChannel
	}
	observe := func(delta provider.Delta) (stop bool) {
		switch delta.Kind {
		case provider.DeltaContent:
			content.WriteString(delta.Content)
			if streamStripDue(content.Len(), scanned) {
				return strip() && watch.isCutDue()
			}
		case provider.DeltaThinking:
			splitSeen = true
			a.cfg.Events.Emit(domain.ReasoningEvent{EventBase: a.base(turn), Text: delta.Thinking})
			watch.split += len(delta.Thinking)
			if watch.isCutDue() && scanned < content.Len() {
				strip() // the bytes a throttled pass left unread may hold visible text
			}
			return watch.isCutDue()
		case provider.DeltaError, provider.DeltaContextOverflow:
			if scanned < content.Len() {
				strip()
			}
		case provider.DeltaDone:
			if scanned < content.Len() {
				strip()
			}
			if u := delta.Usage; u != nil {
				// Calibrate the token accounting against the server's own count before surfacing
				// it: the reported prompt tokens are the honest fill, and prompt-tokens vs the
				// characters actually sent recomputes this model's chars→token ratio (bounded and
				// smoothed), so LoopView.Budget() tracks the real tokenizer instead of a fixed
				// guess (TDD §8 #8, plan item 8).
				// The tool surface is counted as sent (toolSurfaceOf): on a text-tool profile the
				// instruction block, never the menu JSON the wire suppresses, and over this request's
				// own menu, so a pre-request Reaction's SetTools is counted.
				st := req.State()
				a.tokens.Calibrate(domain.PromptChars(st.Messages, nil)+a.toolSurfaceOf(st.Tools).chars, u.PromptTokens)
				// The same report is the reading the tool-result appends of this reply estimate
				// from (contextReading), so the gauge moves between replies.
				a.reading.report(u.PromptTokens, u.CompletionTokens)
				// Surface the server's token accounting so a streaming observer can light up
				// the context-usage gauge and time the completion for a tokens/sec readout. A
				// server that omits usage sends no Usage here, so no event fires (events.go).
				// The same report also folds into this Agent's running tally, which the event
				// carries in its cumulative fields: a Driver reads session totals off the latest
				// event per agent rather than summing the stream, and a sub-agent — a separate
				// Agent with its own tally — reports child-local totals at its own Depth.
				// The reading carries the reply's finish reason, so a reader tells a reply cut at its
				// output cap from one that ended on its own.
				event := a.usage.record(
					a.base(turn), a.cfg.Model, delta.Model, a.cfg.Context.MaxContextTokens, a.cfg.Price,
					u.PromptTokens, u.CompletionTokens, u.TotalTokens, u.CachedPromptTokens,
				)
				event.FinishReason = domain.FinishReason(delta.FinishReason)
				a.cfg.Events.Emit(event)
			}
		case provider.DeltaAttempt:
			a.emitAttempt(turn, delta)
		case provider.DeltaLoadingWait:
			a.emitLoadingWait(turn, delta)
		}
		return false
	}
	return a.collectCompletion(ctx, a.toProviderRequest(req), observe)
}

// streamStripFloor is the accumulated reply size past which streamResponse throttles its live
// strip passes; at or below it every content delta is stripped, byte-identical to an unthrottled
// stream.
const streamStripFloor = 256 << 10

// streamStripStride is how many new bytes a throttled stream accumulates between strip passes —
// the bound on how far the live stream trails the wire past streamStripFloor.
const streamStripStride = 64 << 10

// streamStripDue reports whether streamResponse runs a strip pass over an accumulation of length
// bytes whose previous pass read scanned bytes: always at or below streamStripFloor, and past it
// only once streamStripStride new bytes have arrived. It bounds a reply's strip passes to the
// floor's delta count plus one per stride, where a pass per delta is quadratic in the reply.
func streamStripDue(length, scanned int) bool {
	return length <= streamStripFloor || length-scanned >= streamStripStride
}

// emitAttempt reports one HTTP attempt's measurement (a DeltaAttempt) as an UpstreamAttemptEvent
// stamped with this Agent's identity at turn — observation only, so the Delta touches nothing the
// collector folds. It is the one translation from the provider's Attempt to the domain event,
// shared by the Turn's observer (streamResponse) and the summarizer's attempt-only observer
// (compactCompleter.Complete). A delta that is not a DeltaAttempt, or carries no Attempt, emits
// nothing.
func (a *Agent) emitAttempt(turn int, delta provider.Delta) {
	at := delta.Attempt
	if delta.Kind != provider.DeltaAttempt || at == nil {
		return
	}
	a.cfg.Events.Emit(domain.UpstreamAttemptEvent{
		EventBase:    a.base(turn),
		Server:       at.Server,
		Endpoint:     at.Endpoint,
		Model:        at.Model,
		RequestID:    at.RequestID,
		Index:        at.Index,
		TTFB:         at.TTFB,
		TTFT:         at.TTFT,
		Last:         at.Last,
		Duration:     at.Duration,
		OutputTokens: at.OutputTokens,
		Outcome:      at.Outcome,
		FinishReason: domain.FinishReason(at.FinishReason),
	})
}

// emitLoadingWait reports the start of a model call's wait on a server still loading its model (a
// DeltaLoadingWait, yielded once per call) as an UpstreamLoadingEvent stamped with this Agent's
// identity at turn, naming the server and model the Agent is bound to now — observation only, like
// emitAttempt, and shared by the same two observers (streamResponse, compactCompleter.Complete). A
// delta that is not a DeltaLoadingWait emits nothing.
func (a *Agent) emitLoadingWait(turn int, delta provider.Delta) {
	if delta.Kind != provider.DeltaLoadingWait {
		return
	}
	a.cfg.Events.Emit(domain.UpstreamLoadingEvent{
		EventBase: a.base(turn),
		Server:    a.cfg.ServerName,
		Model:     a.cfg.Model,
	})
}

// emitVisibleDelta emits the newly-revealed tail of visible — the accumulated content as the
// stripper left it — as a TokenEvent and returns the running count of visible bytes emitted so far
// this stream. streamResponse does not call it while the accumulation ends inside an unclosed inline
// reasoning span (stripper.IsMidChannel), which holds the channel's opening markup and in-flight
// reasoning off the live stream; once the span closes, only the visible bytes past the count already
// sent go out. The no-op stripper of a native / no-inline-thinking profile never reports mid-channel
// and returns the content untouched, so this emits each content delta verbatim (the provider filters
// empty content chunks, so len(visible) always advances past emitted) — byte-identical to today.
//
// A channel start token split across two deltas (e.g. "<thi" then "nk>") briefly reveals the
// partial prefix live, because IsMidChannel only turns true once the whole token has accumulated;
// this mirrors the oracle's isThinking and is accepted parity — assembleResponse's post-stream
// strip still removes it from the committed message and final MessageEvent, so no suffix buffering
// is added here (item 3's recorded chunk-boundary edge).
func (a *Agent) emitVisibleDelta(turn int, visible string, emitted int) int {
	if len(visible) <= emitted {
		return emitted
	}
	a.cfg.Events.Emit(domain.TokenEvent{EventBase: a.base(turn), Text: visible[emitted:]})
	return len(visible)
}

// emitReasoningDelta is emitVisibleDelta's mirror for the other half of the split: it emits the
// newly-revealed tail of reasoning — the accumulated INLINE reasoning — as a ReasoningEvent and
// returns the running count of reasoning bytes emitted so far this stream. Unlike the visible path it
// runs WHILE stripper.IsMidChannel is true — that is the whole point: the visible stream is
// deliberately silent for the length of a reasoning span, and this is the only signal that the
// model is working rather than stalled. The no-op stripper of a native / no-inline-thinking
// profile always strips to empty reasoning, so this never emits there (that profile's reasoning
// arrives as DeltaThinking instead) and the content path stays byte-identical.
//
// It relies on the same prefix-stability the visible path does: an unclosed span's tail is
// captured as reasoning while it streams (thinking.go:56-59, harmony.go:89-99) and a closed span
// never changes again, so the accumulation normally only grows. Where it does NOT — a closing
// token accumulating byte by byte counts as span text until it completes and then falls away, and
// the harmony stripper appends the commentary channel after the analysis one — the length guard
// is what keeps the slice in bounds: a shrunk or reordered accumulation emits nothing until it
// passes the high-water mark again. Never slice without it. The bytes are reasoning either way,
// so no visible content can leak here; Text is a liveness signal, not a transcript.
func (a *Agent) emitReasoningDelta(turn int, reasoning string, reasoned int) int {
	if len(reasoning) <= reasoned {
		return reasoned
	}
	a.cfg.Events.Emit(domain.ReasoningEvent{EventBase: a.base(turn), Text: reasoning[reasoned:]})
	return len(reasoning)
}

// parseToolCalls adapts the provider's wire tool calls onto processing's native shape and
// parses them into domain.ToolCalls (wire types stay provider-local — ADR 0010). An empty
// batch is a no-op. Every call comes back: one with arguments that are not a JSON object is
// marked Malformed (processing.ParseNativeToolCalls), one with no name has an empty Tool for
// dispatchableCalls to drop.
func parseToolCalls(raw []provider.ToolCall) []domain.ToolCall {
	if len(raw) == 0 {
		return nil
	}
	native := make([]processing.NativeToolCall, len(raw))
	for i, tc := range raw {
		native[i] = processing.NativeToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		}
	}
	return processing.ParseNativeToolCalls(native)
}

// assistantMessage builds the committed assistant message from the reviewed response. It
// preserves the model's reasoning channel as reasoning_content in the message's Extra so it
// survives snapshot/resume — that readable channel is recorded in history, never re-sent
// upstream. The reply's opaque signed reasoning blocks, when it carried any (the anthropic wire),
// are preserved the same way under thinkingBlocksExtra together with the model the request named;
// unlike reasoning_content they DO go back upstream, but only to that same model on the anthropic
// wire (toProviderRequest, replayedThinking). calls is nil for a final no-tool message and the
// parsed tool calls otherwise.
func assistantMessage(resp *domain.Response, calls []domain.ToolCall) domain.Message {
	msg := domain.Message{Role: domain.RoleAssistant, Content: resp.Text(), ToolCalls: calls}
	if think, ok := resp.Thinking(); ok {
		if raw, err := json.Marshal(think); err == nil {
			msg = msg.WithExtra("reasoning_content", raw)
		}
	}
	if model, blocks := resp.ThinkingBlocks(); len(blocks) > 0 {
		if raw, err := json.Marshal(signedThinking{Model: model, Blocks: blocks}); err == nil {
			msg = msg.WithExtra(thinkingBlocksExtra, raw)
		}
	}
	return msg
}

// buildRequest projects the conversation onto the hook-facing domain.Request the pre-
// request hooks shape, draining any deferred corrections (the Outcome{Defer} feed-forward)
// and injecting each role-safely. It returns the drained corrections so a cancellation can
// re-queue them. The request carries the tool menu (Plan-filtered) and a trivial Budget so
// a hook can read them through req.View().
//
// It is built from the two halves requestContents shares, so the request sent and the request the
// fresh-result bound weighs cannot disagree on what rides it: the message list (requestMessages)
// and the per-request tail notes (stampRequestTail), stamped over the drained corrections.
func (a *Agent) buildRequest(turn int) (*domain.Request, []string) {
	// The standing system content (ADR 0023) — the configured system prompt and the workspace
	// context files — is seeded at position 0 of the REQUEST projection, never the conversation,
	// so it is re-composed per request (armRequest, and refold after an overflow fold), stays out
	// of history and the snapshot, and both AppendToSystem (mechanism directives) and the wire
	// seam's tool-instruction block fold into THIS one message (the standingBlocks table's five
	// rows in order — standingblocks.go — → directives → tool block). ""
	// seeds nothing: with no prompt AND no context files the native anchor stays byte-identical.
	//
	// Two consequences are deliberate, not defects: the Budget's predictive guard and its
	// calibration now measure the prompt too (req.State() carries it) — honest accounting of
	// what the request actually costs; and a post-response scanner reading req.View() sees a
	// leading system message whenever a prompt is configured — the same shape a seeding
	// pre-request hook already produced.
	req := a.newProjection(requestMessages(a.standingSystem(), a.conv.Messages()), turn, a.budget())
	deferred, _ := a.conv.TakeDeferred()
	a.stampRequestTail(req, deferred)
	return req, deferred
}

// requestMessages is the message list a request carries ahead of its tail notes: the standing
// system content seeded at position 0 as one system message, then conv — conv alone when standing
// is "" (nothing configured), so the native anchor stays byte-identical. buildRequest, the fresh-
// result bound's measure (requestContents) and the request room's weight all seed through it.
func requestMessages(standing string, conv []domain.Message) []domain.Message {
	if standing == "" {
		return conv
	}
	return append([]domain.Message{{Role: domain.RoleSystem, Content: standing}}, conv...)
}

// stampRequestTail stamps the per-request notes the engine itself places on a request, in their
// one fixed order: the task list under `stable-system-message`, the delegation-ledger note, the
// wrap-up directive, then each of deferred injected role-safely. buildRequest stamps them over the corrections it drains, and
// requestContents over the ones it peeks, so the note order has one copy.
//
// The wrap-up directive (subagent.go) is stamped at the same moment and for the same reason as
// the reply ceiling newProjection stamps: after construction, before any pre-request hook,
// because it is the engine's own bound and must hold under Bypass, where no hook runs at all.
// It is the other half of the withdrawn menu toolMenu just returned — without it the child is
// left to guess why its tools vanished — and it carries the write clause exactly when that
// menu kept write_file (wrapUpWriter). It rides the
// closing tool result of the capping Turn as an engine note (Request.NoteOnTail, the advise
// slot's seam under the engine's own fence — ADR 0076 D6 addendum): the tail is where the
// model reads next, whereas a sentence at the far end of a long system prompt is what a
// capped child ignored when it narrated its next tool call instead of reporting. It is
// per-request and stands alone — never in the conversation, never a standingBlocks row. The
// system copy remains only as the FALLBACK for a tail that is not a tool result (a wrap-up
// Submitted on a user message, a faulted-then-retried assistant tail): AppendToSystem CREATES
// the system message when none exists, so a session with no configured prompt and no context
// files still carries the directive on that path.
//
// The delegate ledger (children.go, apogee-clb) rides the same seam by the same rule, and is
// stamped FIRST so the wrap-up directive stays on the very end where a capped child reads
// last. It is the host's record of what every delegation of this Exchange did — rendered per
// request, presence read at render time — for a coordinator that has been seen misremembering
// which delegates faulted or wrote their file; the trigger (two or more delegations, or any
// that did not complete) is the ledger's own (delegationLedger.note). Structural like the
// directive: no key, no Reaction, on under Bypass, and the system copy is the same fallback.
// Both notes ride this request alone, so NoteOnTail records them at MomentPreRequest and the
// tool-loop breaker's result key stops at them, as it does at the task list.
//
// The deferred corrections are stamped last, through injectCorrection: under
// `stable-system-message` a correction on a tool-result tail is fenced ahead of the wrap-up
// directive, so the directive still ends the tail.
//
// The task list (taskListNote) is stamped FIRST, under `stable-system-message` only and only while no
// tool result in the conversation shows it (taskListShown), so the ledger
// and the wrap-up directive follow it and the directive still ends the tail. It takes the list's
// own render through Request.ReplaceNoteOnTail, recorded at MomentPreRequest so the tool-loop
// breaker's result key stops at it: on a tool-result tail an engine note inside that result, on a
// user tail a note-only user message before the Exchange's opening ask, and on an assistant tail (the
// faulted-then-retried shape) a note-only user message after it, which a deferred correction then
// joins (Request.InjectContextOnTail) — one request-scoped message holding both. It has no system
// fallback: the list never reaches the system message with the key on.
//
// The first-write note (firstWriteNote) follows the list and the ledger, under `first-write-nudge`
// only, and ahead of the wrap-up directive by the same ReplaceNoteOnTail placement as the list, so
// it never reaches the system message either: the system message is the same with the key on or
// off. It is never stamped while the Agent wraps up — a capped delegate gets the directive alone.
func (a *Agent) stampRequestTail(req *domain.Request, deferred []string) {
	if list, ok := a.taskListNote(); ok {
		req.ReplaceNoteOnTail(taskListNoteTopic, list, "")
	}
	if note, ok := a.delegations.note(); ok {
		if !req.NoteOnTail(delegationsNoteTopic, note) {
			req.AppendToSystem(delegationsNoteHead, note)
		}
	}
	if note, ok := a.firstWriteNote(req); ok {
		req.ReplaceNoteOnTail(firstWriteNoteTopic, note, wrapUpNoteTopic)
	}
	if a.turns.wrappingUp() {
		if directive := a.wrapUpDirective(); !req.NoteOnTail(wrapUpNoteTopic, directive) {
			req.AppendToSystem(wrapUpMarker, directive)
		}
	}
	stable := len(deferred) > 0 && a.stableSystem()
	for _, inject := range deferred {
		injectCorrection(req, inject, stable)
	}
}

// firstWriteNoteTopic is the engine-note topic the first-write note rides a request's tail under
// (stampRequestTail).
const firstWriteNoteTopic = "first write"

// firstWriteNote is the note this request carries under the ship-off key `first-write-nudge`:
// floor.FirstWriteNote over the Agent's first-write latch and the request's menu, so it goes out on
// every request until the Agent's first file-mutating call while the menu offers write_file. ok is
// false with the key off or Bypass on (firstWriteNudge), and while the Agent wraps up, so a capped
// delegate whose menu still offers write_file gets the wrap-up directive and no note. A sub-agent's
// writes are its own latch's, never the parent's: a coordinator that delegates its writing keeps the
// note.
func (a *Agent) firstWriteNote(req *domain.Request) (string, bool) {
	if !a.firstWriteNudge() || a.turns.wrappingUp() {
		return "", false
	}
	return floor.FirstWriteNote(a.wroteFile, req.View().Tools())
}

// latchFirstWrite sets the first-write latch once the conversation holds a file-mutating call
// (floor.HasFileMutatingCall), and never clears it: a later fold that drops the write leaves the
// latch standing, so the first-write note does not come back. Only ClearContext clears it, and a
// restore re-seeds it from the restored conversation (restoreState). It runs as each tool-call
// reply is committed, before its calls dispatch, so the next request already reads the latch.
func (a *Agent) latchFirstWrite() {
	if !a.wroteFile {
		a.wroteFile = floor.HasFileMutatingCall(&a.conv)
	}
}

// requestContents is the request the next buildRequest would send once the tool result about to
// be appended is committed — the contents the fresh-result bound weighs (freshResultBound): the
// standing system, the conversation, a stand-in for the pending result, and the tail notes stamped
// over the deferred corrections as they stand. It is built from buildRequest's own two halves
// (requestMessages, stampRequestTail), so it carries exactly what that request will: the task list
// where it rides the tail (taskListNote), the ledger note, the wrap-up directive and every pending
// injection. The one overcount is a task_list result: the list it shows still weighs as the note too.
//
// The stand-in is an empty tool message: it weighs nothing itself (domain.PromptChars counts
// content), but it is the tail the committed result will be, so NoteOnTail and InjectContext take
// the branches they take at send time rather than the AppendToSystem fallback the assistant tail
// before it would — and under `stable-system-message` a deferred correction weighs on the tail note
// it will ride, not on the system message.
//
// It reads room's standing render, menu and Budget, so it renders no standing table of its own,
// and it only peeks the deferred queue (Conversation.PeekDeferred): the request is a measure,
// never armed, hooked or sent — which is why it carries no Turn.
func (a *Agent) requestContents(room requestRoom) *domain.Request {
	conv := append(a.conv.Messages(), domain.Message{Role: domain.RoleTool})
	req := domain.NewRequest(a.cfg.Model, requestMessages(room.standing, conv), room.menu, room.budget, 0)
	a.stampRequestTail(req, a.conv.PeekDeferred())
	return req
}

// standingSystem composes this request's standing system content — what buildRequest seeds as
// the position-0 system message — by walking standingBlocks (standingblocks.go) in table order
// and joining every non-empty render with a blank line. The "" contract is kept on the two
// CONFIGURED rows alone: only when neither the rendered prompt template nor the workspace context
// files' blocks render anything is the result "" and nothing seeded at all (the no-prompt-AND-no-
// context-files native anchor), and that check is taken BEFORE any ride-along row is asked to
// render — the ride-along rule the table's ridesAlong column states. The walk itself is
// standingRenders, shared with ContextCost (contextcost.go) so the report counts exactly the
// blocks the request carries.
func (a *Agent) standingSystem() string {
	return joinStanding(a.standingRenders())
}

// joinStanding joins one standing render's non-empty rows with a blank line — the seeded system
// content standingSystem returns and a request room carries (requestRoom.standing) — or "" when the
// render seeded nothing (nil rows, or only the onTail task list, which the request's tail carries).
func joinStanding(rows []standingRender) string {
	if rows == nil {
		return ""
	}
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.rendered != "" && !row.onTail {
			parts = append(parts, row.rendered)
		}
	}
	return strings.Join(parts, "\n\n")
}

// systemPrompt renders this request's system prompt from the configured template, or ""
// when none is configured. The inputs are live where the placeholders demand it: the mode
// through the lock-guarded Mode() (a Shift+Tab lands on the next request, and a sub-agent
// renders its own inherited mode), the date from a.now (date-only — stable within a day,
// so the KV cache holds), the workspace from Config, and the scratch dir through the
// lock-guarded ScratchDir() — constant for the life of a session (it moves only at a
// session boundary), so {{scratch}} is KV-cache-stable too.
//
// The template was validated at construction (newAgent's prompt.Validate gate), so Render
// cannot meet an unknown placeholder here; if one somehow survived it passes through
// verbatim rather than failing the request.
func (a *Agent) systemPrompt() string {
	if a.cfg.SystemPrompt == "" {
		return ""
	}
	return prompt.Render(a.cfg.SystemPrompt, prompt.Inputs{
		Workspace: a.cfg.WorkspaceDir,
		Mode:      string(a.Mode()),
		Now:       a.now(),
		Scratch:   a.ScratchDir(),
	})
}

// uncalibratedRoomMargin is how many times the working room an estimate must exceed before the
// predictive guard folds on an UNCALIBRATED Budget — one with no server usage reported yet
// (Budget.Used == 0): Turn 1, every sub-agent, and the first Turn after a resume, where the
// estimator is deliberately not serialized while the restored history may already sit near the
// window.
//
// There the chars→token ratio is only the seed (internal/context.DefaultCharsPerToken, 4.0), and a
// calibrated ratio can never leave the estimator's clamp band [2.0, 8.0]. The seed therefore
// overstates the true token count by at most 8.0/4.0 = 2x, so demanding twice the room makes a
// false positive impossible anywhere inside that band, while every pathological case the guard
// exists for still fires with room to spare (a 10 MiB read is ~25x over) — including the
// unclassifiable-400 cover that earns the guard its place. The guard is damped here, never gated
// on calibration: waiting for the first UsageEvent would leave exactly those Turns unprotected.
const uncalibratedRoomMargin = 2

// predictiveFoldDue is the predictive guard's verdict at its call site in step(): whether the
// request about to be sent must be folded first. It is the request room's window check
// (requestRoom.exceeds, requestroom.go — one room built per check, measured against the
// conversation req was projected from), damped on an unknown
// window once a fold has saturated (compactSat): there the guard stays quiet until the transcript
// estimate grows past uncalibratedRoomMargin times the estimate recorded when the latch was set
// (compactSatTokens), then fires again, once, and the fold re-records the baseline — damping, never
// a gate (ADR 0018 §7), so a history that keeps growing is still folded, just not on every Turn.
// The margin is the estimator's own uncertainty bound (documented on uncalibratedRoomMargin),
// reused so the damping never re-fires on what is only a re-calibrated ratio. A known window is never damped: there the
// guard measures the whole request against the advertised room, which the saturation check does
// not, so the latch says nothing about whether this fold can help.
func (a *Agent) predictiveFoldDue(req *domain.Request) bool {
	room := a.requestRoom()
	if !room.exceeds(req, a.conv.Messages()) {
		return false
	}
	if !a.turns.compactSat || room.bounds.windowKnown {
		return true
	}
	return a.transcriptTokens() > uncalibratedRoomMargin*a.turns.compactSatTokens
}

// latchPredictiveSaturation is the predictive guard's saturation check after a fold that RAN:
// with no window known, a transcript still over the conservative ceiling means the protected
// prefix and the summary together cannot fit it, so the stand-down latches (noteFoldSaturated,
// compact.go — the one notice, emitted once per latch). A known window never latches here: the
// guard measured the whole request against the advertised room, a different quantity from the
// allocation the saturation check reads.
func (a *Agent) latchPredictiveSaturation(turn int) {
	if deriveGrowthBounds(a.budget()).windowKnown || !a.historyExceedsAllocation() {
		return
	}
	a.noteFoldSaturated(turn)
}

// transcriptTokens estimates the conversation alone — no tool menu, no standing system content —
// through the Budget's chars→token ratio: the quantity requestRoom.exceeds measures on an unknown
// window, and the one the saturation latch records as its damping baseline.
func (a *Agent) transcriptTokens() int {
	return a.budget().EstimateTokens(domain.PromptChars(a.conv.Messages(), nil))
}

// maxRefFileBytes caps a single @file reference and a single workspace context file (both read
// through readWorkspaceFileBounded), mirroring the read_file tool's ceiling
// (tools.maxFileReadBytes). It is a memory-safety bound, not a context budget — token-aware
// trimming is the deferred context-builder's job (TDD §8 #8), and a context file's share of the
// window stays an advisory warning below it (ADR 0026 §8, adr-0026-amend-1128).
const maxRefFileBytes = 10 * 1024 * 1024

// fileRefMaxTokens is the ABSOLUTE cap on one reference block — an @file's content or an attached
// skill's body — whatever the window. The share of the History allocation (refBound) is a floor
// against wedging the fold, and on a million-token window that share is itself hundreds of
// thousands of tokens: a 1.2 MB reference then enters the conversation whole, spends the window
// on one message and is never what the user meant by "@" a file (session-mining review
// 2026-09-14, headline 10). Past this cap the block is elided to the same head/tail-plus-marker
// shape and the model is told to read_file ranges for the rest. A constant, not a config key
// (plan 2026-09-14 - 02, ratified): it mirrors read_file's own default window and is the same
// kind of structural bound.
const fileRefMaxTokens = 32_000

// refBound is the structural bound ONE reference block of a message gets: the whole History
// allocation (structuralFloor) SPLIT across the references that message carries, so however many
// it carries their assembled blocks still fit the allocation — and never more than
// fileRefMaxTokens, the absolute cap a large window would otherwise let the share exceed.
//
// The divisor counts EVERY reference the message submitted — attached skills and @file refs
// together, because both kinds are resolved into the one user message and spend the one
// allocation; splitting each list against the whole floor separately would let a message carrying
// one of each commit twice the allocation the fold can render. It counts the references
// SUBMITTED, not the ones that resolve: a ref that fails leaves the survivors a stricter bound,
// never a looser one, and a lone reference keeps the whole floor — the ceiling a tool result's
// share of the room left is held under (freshResultBound, dispatch.go).
//
// Computed ONCE per message by the caller (loop.go's pending-input consumption, Interject) from
// the request room it built for that message, and handed to both resolvers, so the two seams
// cannot drift into two different arithmetics.
func refBound(room requestRoom, refs int) int {
	return min(max(room.structuralFloor()/max(refs, 1), 1), fileRefMaxTokens)
}

// clampRef bounds one reference block against bound through room's elision (requestRoom.fit) —
// the one a tool result's clamp renders, byte for byte — and reports the clip as a
// domain.RefClippedEvent NOTE when it happened: a clip that worked is housekeeping the human is owed a line about, never a fault,
// so it does not ride the missing-reference ErrorEvent (refIgnored). The note names the bound
// that clipped: the absolute cap when bound IS fileRefMaxTokens, else the reference's share of
// the History allocation, which binds instead on a small window.
func (a *Agent) clampRef(turn int, room requestRoom, ref, content string, bound int) string {
	clamped := room.fit(content, bound)
	if len(clamped) < len(content) {
		a.cfg.Events.Emit(domain.RefClippedEvent{
			EventBase: a.base(turn),
			Ref:       ref,
			Tokens:    bound,
			Absolute:  bound == fileRefMaxTokens,
		})
	}
	return clamped
}

// resolveFileRefs reads each @file reference within the workspace fence and returns the
// content blocks to prepend to the user message. Each ref is read through security.SafeOpen —
// the os.Root-pinned, TOCTOU-safe open the read_file tool builds on — so a ref can never
// escape the workspace (a symlink swapped mid-read is refused, not followed). A missing, escaping,
// oversized, directory, or otherwise unreadable ref is surfaced as a loop ErrorEvent and
// skipped: the Turn proceeds with whatever resolved, and a partly-consumed input is never
// mistaken for working. The refs round-trip through a snapshot on UserInput, so a resumed
// session re-resolves them.
//
// A ref whose BYTES are a PDF injects the document's extracted text instead — the same
// extraction, the same "[Page N]" markers and the same failure wording the read_file tool
// produces, because both seams call internal/doctext. The sniff is on content, never on the
// name: a text file someone called notes.pdf still injects its text, and a PDF saved without
// the extension still extracts. A document that yields no text (a scan) is skipped like any
// other unresolvable ref — an ErrorEvent carrying the extractor's own model-facing sentence,
// and nothing injected — because a wall of raw PDF bytes teaches the model nothing and costs
// it a context window to learn it. The block header quotes doctext's annotation for an
// extracted document, so the model is told the format, the page count, and that the lines
// below are read-only before it tries to edit what it cannot write back.
//
// Every block carries the same STRUCTURAL clamp a tool result has (requestRoom.fit, through the
// caller's room), against a bound of its own: content past its share of the History allocation — or past fileRefMaxTokens, whichever is
// smaller — is elided to the shared head/tail-plus-marker shape BEFORE the header is added, so
// the model still reads which file an elided block came from and, for a document, how many pages
// it had. The bound is the CALLER'S (refBound), not this function's: one message's attached
// skill blocks and @file blocks divide a single allocation between them, so neither kind is
// bounded generously merely because the other kind carried the rest of the references. A clip is
// reported to the human as a note (clampRef, domain.RefClippedEvent), never as the
// missing-reference error. The floor is structural (ADR 0006), not a Reaction:
// it consults no config and is never disabled under Bypass.
// Like the tool floor it edits the conversation itself — the raw block never reaches history, and
// so never reaches a snapshot or the rendered transcript. That is the price of a floor every later
// reducer can rely on, and it is why one reference can no longer defeat the emergency fold, which
// never sheds the most recent message (it only byte-elides one too big for its transcript, as a
// last resort): the block the fold cannot shed is now bounded by construction. The marker's "re-read with start_line/end_line" hint is actionable here, because
// read_file reaches the very same file.
//
// Document EXTRACTION is bounded by that same clamp budget rather than by the raw-read ceiling
// (maxRefFileBytes, 10 MiB): text past the clamp cannot survive the next line, so walking a
// thousand-page document to produce it costs the Turn its time and memory for bytes that are
// dropped on arrival. The walk also stops on the step's ctx, so a cancelled Turn does not finish
// extracting a document nobody will read.
//
// A ref whose BYTES are a PNG, JPEG, GIF or WebP image (imageMediaType — again the content, never
// the name) becomes an image part instead of a block: it is returned beside the text, named by the
// ref as written, and nothing is added to the text for it. It is skipped through refIgnored when the
// bound server does not accept images (Config.Vision) or when it breaks a cap (imageCapError) —
// attached is the bytes the message already carries before the refs (UserInput.Images), so the
// per-message cap counts them too.
func (a *Agent) resolveFileRefs(
	ctx context.Context,
	turn int,
	room requestRoom,
	refs []string,
	bound, attached int,
) (string, []domain.Image) {
	if len(refs) == 0 {
		return "", nil
	}
	var b strings.Builder
	var images []domain.Image
	// TWICE the clamp's char budget, so a document elided to the head/tail shape has real content
	// at both ends rather than a head the extractor stopped in the middle of.
	extractBytes := 2 * int(float64(bound)*room.budget.CharsPerToken)
	for _, ref := range refs {
		data, err := a.readFileRef(ref)
		if err != nil {
			a.refIgnored(turn, ref, err.Error())
			continue
		}
		if mediaType := imageMediaType(data); mediaType != "" {
			if reason := a.refImageRefusal(ref, len(data), attached); reason != "" {
				a.refIgnored(turn, ref, reason)
				continue
			}
			images = append(images, domain.Image{Name: ref, MediaType: mediaType, Data: data})
			attached += len(data)
			continue
		}
		content, annotation := string(data), ""
		if doctext.IsPDF(data) {
			extracted, pages, failMessage := doctext.ExtractPDF(ctx, data, extractBytes)
			if failMessage != "" {
				a.refIgnored(turn, ref, failMessage)
				continue
			}
			content, annotation = extracted, " ("+doctext.PDFAnnotation(pages)+")"
		}
		b.WriteString(a.refBlock(turn, room, "@"+ref, ref, annotation, content, bound))
	}
	return b.String(), images
}

// refBlockFormat is one file's reference block: the path, doctext's annotation for an extracted
// document (empty for text), and the bounded content fenced below them.
const refBlockFormat = "Referenced file `%s`%s:\n```\n%s\n```\n\n"

// refBlock renders one file's reference block — the one fence an @file reference
// (resolveFileRefs) and a sub_agent's `context` file (contextPrefix) both enter a user message in,
// so the model reads a file handed to it the same way whichever seam handed it. content is clamped
// to bound first (clampRef), so the header survives an elision; label is the reference as the
// human or model spelled it, which a clip note names (domain.RefClippedEvent), and ref is the path
// the header names.
func (a *Agent) refBlock(turn int, room requestRoom, label, ref, annotation, content string, bound int) string {
	return fmt.Sprintf(refBlockFormat, ref, annotation, a.clampRef(turn, room, label, content, bound))
}

// visionRefusalFormat is the refusal an image meets on a server whose entry does not opt into image
// input (Config.Vision), naming the server and the key that would let it through.
const visionRefusalFormat = "server %q does not accept images: set vision: true on its servers: entry"

// unnamedVisionRefusal is visionRefusalFormat's wording when the bound server has no name
// (Config.ServerName is empty), so the refusal names no blank server. It matches the TUI's
// fallback clipboard flash (noVisionNote in internal/tui), shown when no engine is bound to say.
const unnamedVisionRefusal = "this server does not accept images: set vision: true on its servers: entry"

// ephemeralVisionRefusalFormat is visionRefusalFormat's wording when the bound server is the
// one-run `--endpoint` entry (Config.ServerEphemeral): there is no servers: entry to edit, and no
// flag turns vision on, so the advice is to add an entry and start on it. The trailing `<name>` is a
// literal placeholder for the name the user gives that entry.
const ephemeralVisionRefusalFormat = "server %q does not accept images: an --endpoint server cannot turn vision on" +
	" — add a servers: entry for it with vision: true and start with --server <name>"

// visionRefusal is the refusal an image meets on a server without `vision: true` — naming the
// server when it has a name, and "this server" when it has none; a named `--endpoint` server gets
// the add-an-entry advice instead of the edit-your-entry one. It is the one source of the wording:
// the TUI's clipboard flash asks for it through VisionRefusal.
func (a *Agent) visionRefusal() string {
	if a.cfg.ServerName == "" {
		return unnamedVisionRefusal
	}
	if a.cfg.ServerEphemeral {
		return fmt.Sprintf(ephemeralVisionRefusalFormat, a.cfg.ServerName)
	}
	return fmt.Sprintf(visionRefusalFormat, a.cfg.ServerName)
}

// imageSignatures are the leading bytes of the four image formats an @ref or an attached image may
// carry, with the media type each is sent as. WebP is a RIFF container, so its signature is checked
// at two offsets (imageMediaType).
var imageSignatures = []struct {
	prefix    string
	mediaType string
}{
	{"\x89PNG\r\n\x1a\n", "image/png"},
	{"\xff\xd8\xff", "image/jpeg"},
	{"GIF87a", "image/gif"},
	{"GIF89a", "image/gif"},
}

// imageMediaType reports the media type of data when its leading bytes are a PNG, JPEG, GIF or WebP
// signature, and "" for anything else — the sniff an @ref takes before the PDF and text paths, so a
// text file named shot.png stays text and a screenshot saved without an extension is still an image.
func imageMediaType(data []byte) string {
	for _, sig := range imageSignatures {
		if bytes.HasPrefix(data, []byte(sig.prefix)) {
			return sig.mediaType
		}
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	return ""
}

// imageCapError refuses an image of size bytes named name that breaks one of the domain caps: over
// domain.MaxImageBytes on its own, or past domain.MaxMessageImageBytes once added to the attached
// bytes the message already carries. nil when it fits both.
func imageCapError(name string, size, attached int) error {
	if size > domain.MaxImageBytes {
		return fmt.Errorf("image %q is %d bytes, over the %d-byte cap on one image", name, size, domain.MaxImageBytes)
	}
	if attached+size > domain.MaxMessageImageBytes {
		return fmt.Errorf("image %q brings this message's images to %d bytes, over the %d-byte cap on one message",
			name, attached+size, domain.MaxMessageImageBytes)
	}
	return nil
}

// refImageRefusal is why an @ref image of size bytes cannot ride the message — the bound server
// does not accept images, or the image breaks a cap — or "" when it can. The reason reaches the
// human through refIgnored, never as a refusal of the message (composeUserMessage).
func (a *Agent) refImageRefusal(ref string, size, attached int) string {
	if !a.cfg.Vision {
		return a.visionRefusal()
	}
	if err := imageCapError(ref, size, attached); err != nil {
		return err.Error()
	}
	return ""
}

// checkInputImages refuses a UserInput whose attached images (UserInput.Images) cannot be sent: any
// image at all when the bound server does not accept them (Config.Vision), or one that breaks a cap.
// It is the gate Submit and Interject share, so the refusal comes before any request and the
// conversation is untouched. An input with no images always passes.
func (a *Agent) checkInputImages(in domain.UserInput) error {
	if len(in.Images) == 0 {
		return nil
	}
	if !a.cfg.Vision {
		return errors.New(a.visionRefusal())
	}
	attached := 0
	for _, img := range in.Images {
		if err := imageCapError(img.Name, len(img.Data), attached); err != nil {
			return err
		}
		attached += len(img.Data)
	}
	return nil
}

// refIgnored reports an @file reference that produced no block — unreadable bytes, or a
// document whose text could not be extracted — and lets the Turn proceed without it. Both
// failures share the one sentence, so a skipped ref reads the same way whatever skipped it.
// reason is handed on unwrapped: for an extraction failure it is the model-facing wording
// doctext wrote, which no re-phrasing here can improve.
func (a *Agent) refIgnored(turn int, ref, reason string) {
	a.cfg.Events.Emit(domain.ErrorEvent{
		EventBase: a.base(turn),
		Source:    "loop",
		Err:       fmt.Sprintf("@%s could not be resolved and was ignored: %s", ref, reason),
	})
}

// readFileRef resolves one workspace-relative reference to its bounded content. An empty
// WorkspaceDir means no file tools are wired, so references cannot be honoured; everything
// else is readWorkspaceFileBounded's.
//
// It returns the BYTES, not a string: the caller sniffs them for a document format, and a PDF
// round-tripped through a Go string before that sniff would be re-encoded, not read.
func (a *Agent) readFileRef(ref string) ([]byte, error) {
	if a.cfg.WorkspaceDir == "" {
		return nil, errors.New("no workspace is configured for file references")
	}
	return readWorkspaceFileBounded(a.cfg.WorkspaceDir, ref)
}

// readWorkspaceFileBounded reads one workspace-relative name whole through the workspace fence,
// refusing a file larger than maxRefFileBytes with a "file too large" error. It is the one
// bounded read behind both an @file reference (readFileRef) and a workspace context file
// (readContextFile). The size check and the read share ONE pinned handle (security.SafeOpen,
// which also refuses a FIFO or a device without blocking on it): the cap is decided from an
// fstat of the very descriptor the content is then read through, and the read itself is
// hard-bounded to the cap, so an oversized file is refused without being pulled into memory and
// a name flipped mid-call cannot swap a small stat for a large read — a file grown past the cap
// mid-read is refused too, with a fresh fstat of the same fd (see the SCOPE note in
// security/safeio.go).
func readWorkspaceFileBounded(workspaceDir, name string) ([]byte, error) {
	f, err := security.SafeOpen(workspaceDir, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > maxRefFileBytes {
		return nil, fmt.Errorf("file too large: %d bytes (max %d)", info.Size(), maxRefFileBytes)
	}
	data, err := boundedio.ReadAll(f, maxRefFileBytes)
	if errors.Is(err, boundedio.ErrTooLarge) {
		// The file grew past the cap between the fstat and the read; re-fstat the same fd
		// for the size the refusal reports, falling back to the bytes actually drained (the
		// cap plus the one byte that showed it was passed).
		size := int64(maxRefFileBytes + 1)
		if fresh, statErr := f.Stat(); statErr == nil {
			size = fresh.Size()
		}
		return nil, fmt.Errorf("file too large: %d bytes (max %d)", size, maxRefFileBytes)
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// resolveSkillRefs resolves each attached skill ID through Config.Skills and returns the
// labeled instruction blocks to prepend to the user message — mirroring resolveFileRefs. The
// blocks are emitted in the order the IDs were attached. An unknown ID (or any ID at all when
// no resolver is wired) is surfaced as a loop ErrorEvent and dropped, so an attached skill is
// never silently ignored — the same "report-and-proceed" contract the @file path keeps. The
// IDs round-trip through a snapshot on UserInput, so a resumed session re-resolves them.
//
// Each block is domain.ResolvedSkill.Block's — the one renderer the load_skill tool shares, so a
// skill reads the same whichever door it came through: the opener, the files: line naming the
// folder its bundled resources live under (when the resolver handed over a Dir), the body with
// every {{SKILL_DIR}} expanded to that Dir (ResolvedSkill.Expand), and the closer. The blank line
// separating one block from the next is this function's.
//
// A body meets the same STRUCTURAL floor an @file block does (requestRoom.fit): content
// past its share of the History allocation is elided to the shared head/tail-plus-marker shape
// BEFORE the header and the files: line are added, so the model still reads which skill an elided
// block came from and where its bundled files live. A skill body is instruction text a human
// wrote, but nothing bounds its size — a SKILL.md is any file on disk — and the emergency fold
// never sheds the most recent message a skill block rides in (it only byte-elides it, as a last
// resort), so an unclamped body could wedge the very Turn it was invoked to steer. The bound arrives from the
// caller (refBound), shared with the @file blocks of the same message and capped at
// fileRefMaxTokens like them; a clipped body is reported as the same note (clampRef).
// {{SKILL_DIR}} is expanded BEFORE the clamp measures the body: the model is bounded against the
// text it actually reads (Block's own expansion then passes the clamped text through unchanged).
func (a *Agent) resolveSkillRefs(turn int, ids []string, bound int) string {
	if len(ids) == 0 {
		return ""
	}
	if a.cfg.Skills == nil {
		a.cfg.Events.Emit(domain.ErrorEvent{
			EventBase: a.base(turn),
			Source:    "loop",
			Err: fmt.Sprintf("%d attached skill(s) could not be resolved (no skills are configured) "+
				"and were ignored", len(ids)),
		})
		return ""
	}

	resolved := a.cfg.Skills.ResolveSkills(ids)
	byID := make(map[string]domain.ResolvedSkill, len(resolved))
	for _, s := range resolved {
		byID[s.ID] = s
	}

	// One room for the whole list: the clamp reads only its Budget's ratio, and nothing between two
	// skills moves it.
	room := a.requestRoom()
	var b strings.Builder
	for _, id := range ids {
		s, ok := byID[id]
		if !ok {
			a.cfg.Events.Emit(domain.ErrorEvent{
				EventBase: a.base(turn),
				Source:    "loop",
				Err:       fmt.Sprintf("attached skill %q is not known and was ignored", id),
			})
			continue
		}
		body := a.clampRef(turn, room, "/"+id, s.Expand(s.Body), bound)
		b.WriteString(s.Block(body))
		b.WriteString("\n")
	}
	return b.String()
}

// composeUserMessage builds the ONE user message a submitted or interjected input lands as, in
// the fixed block order attached-skill blocks → @file-ref blocks → the human's text, with the
// input's attached images (UserInput.Images) followed by its @ref images as the message's image
// parts. Skills are
// per-turn instructions, so prepending them scopes them to this one message (the right
// semantics; it avoids a skill leaking into every later turn as a system-prompt edit). One
// structural bound for the whole message (refBound), computed from BOTH reference counts and
// handed to both resolvers: the blocks land in one message and split one allocation between
// them rather than each list getting the whole floor. ctx bounds only the @file resolution (a
// cancelled Step stops a document extraction mid-walk — resolveFileRefs); an unresolvable
// reference of either kind is reported as an ErrorEvent and skipped, never a refusal.
// interjected marks the message as committed inside a running Exchange (Interject) so the
// derived Exchange opening does not move (domain.Message.Interjected).
//
// An opening input that launches a recipe (recipeLaunch — its first skill carries one, and its text
// opens with that skill's "/<id>" or it carries StartRecipe's launch of it) runs the recipe here, before anything else is resolved, and the
// leading skill is not attached: the message is the other skills' blocks, the @file blocks, the
// human's line, and the workflow's result lines after it (recipe.go). An interjection never
// launches one — Interject refuses such an input before it reaches here.
func (a *Agent) composeUserMessage(ctx context.Context, turn int, in domain.UserInput, interjected bool) domain.Message {
	skillIDs, launched := in.SkillIDs, ""
	if recipe, ok := a.recipeLaunch(in); ok && !interjected {
		launched = a.launchRecipe(ctx, turn, in, recipe)
		skillIDs = skillIDs[1:]
	}
	room := a.requestRoom()
	bound := refBound(room, len(skillIDs)+len(in.FileRefs))
	skillBlocks := a.resolveSkillRefs(turn, skillIDs, bound)
	refs, refImages := a.resolveFileRefs(ctx, turn, room, in.FileRefs, bound, imageBytes(in.Images))
	var images []domain.Image
	if len(in.Images)+len(refImages) > 0 {
		images = append(slices.Clone(in.Images), refImages...)
	}
	return domain.Message{
		Role:        domain.RoleUser,
		Content:     skillBlocks + refs + in.Text + launched,
		Images:      images,
		Interjected: interjected,
	}
}

// budget reports the model's context Budget: the discovered window (n_ctx), the token accounting
// the estimator has calibrated against server usage (an honest Used fill and chars→token ratio),
// and the window Allocation the context reducers consume (internal/context.Allocate). It is
// structural — read even under Bypass (D5/D6) — and advisory here: no request is reshaped by it
// until the reducers land (plan item 9).
//
// The two ceilings are deliberately separate. Window is the ADVERTISED window, the wall the server
// enforces; ContextLimit is the WORKING room the session chose to live in — the smaller of the
// advertised window and the `working-window:` key (ContextConfig.WorkingWindow), which is what the
// Allocation is computed from and therefore what every reducer and Reaction reading the Budget
// honours. They are the same number on a session that configures no working room, which is every
// session that existed before the key did. A working window LARGER than the advertised one is
// ignored rather than refused: the top-level key describes no particular server, so a session that
// binds a small one simply keeps the small one (config refuses the per-entry contradiction, where
// both numbers do describe one server). A working window with NO advertised window is honoured as
// written — the operator named the only room anyone named.
//
// The two standing parts are MEASURED here (standingMeasured), so each reserves what this
// session's own standing content costs rather than a fixed share of the working room: a session
// with no workspace context files leaves that room to History instead of holding a quarter of the
// window for content that does not exist. History is the remainder, and this is where it is
// PRODUCED — every reader (the fill notice, Prune, HistoryExceedsAllocation, the fold trigger and
// structuralFloor) reads the one number set here.
func (a *Agent) budget() domain.Budget {
	return a.budgetOf(a.standingRenders())
}

// budgetOf is budget's body over a standing render already taken (standingRenders): a request
// room derives its Budget from the very rows it carries (Agent.requestRoom), so one render serves
// both the Budget's measured reservations and the room's measure.
func (a *Agent) budgetOf(rows []standingRender) domain.Budget {
	window := a.cfg.Context.MaxContextTokens
	limit := workingLimit(a.cfg.Context)
	alloc := apogeectx.Allocate(limit, a.cfg.Context.ResponseReserve, a.cfg.Context.ResponseReserveFraction,
		a.standingMeasured(rows))
	history := alloc.History
	// The cap keeps ADR 0018 §8's survivability ordering at every window: History — the bound both
	// structural clamps and the boundary trigger read — must stay at or under what the emergency
	// fold can still render, or content that survives the clamp is content the fold cannot shed.
	// It is gated on and computed from the ADVERTISED window, the only window the fold renders
	// against: a session bounded by `working-window:` alone has no advertised window, and capping
	// it against a zero would collapse History to compactMinTranscriptTokens for every reader.
	if window > 0 {
		history = min(history, HistoryCap(window))
	}
	return domain.Budget{
		Window:           window,
		ContextLimit:     limit,
		Used:             a.tokens.Used(),
		CharsPerToken:    a.tokens.CharsPerToken(),
		ResponseReserve:  alloc.ResponseReserve,
		SystemPrompt:     alloc.SystemPrompt,
		FileContext:      alloc.FileContext,
		History:          history,
		StandingAdvisory: alloc.StandingAdvisory,
	}
}

// workingLimit is the working ceiling a context configuration yields — Budget.ContextLimit's rule
// (budget): the advertised window, lowered to the `working-window:` bound when that is smaller,
// and the working bound as written when no window is advertised.
func workingLimit(config domain.ContextConfig) int {
	window, working := config.MaxContextTokens, config.WorkingWindow
	if working > 0 && (window <= 0 || working < window) {
		return working
	}
	return window
}

// standingMeasured measures this request's standing content for the Allocation: the context-files
// row of the standing table (standingblocks.go) is the file-context part and every other row
// together is the system-prompt part, each converted through the Agent's own estimator — the same
// chars→token ratio the reducers read, so a reservation and the trigger it protects share one
// scale.
//
// It measures the ONE render of the table its caller took (rows, from standingRenders) and memoises
// nothing: the standing content moves on SetMode, SetScratchDir, the date, an opened delegation
// seat, ReadMounts.Roots and every task_list call, so a cached measurement would reserve room for a
// render the request no longer carries. When nothing seeds the message the table renders nothing
// (the ride-along rule), and both parts measure zero — MEASURED zero, which floors at its 2%
// share, never the unmeasured fallback. The task list the request's tail carries under
// `stable-system-message` (the onTail render) is measured with the system-prompt part, so the room
// it takes is reserved; while a tool result shows the list there is no such render, and the list
// takes its room from History like any other result.
func (a *Agent) standingMeasured(rows []standingRender) apogeectx.Measured {
	system, files := 0, 0
	for _, row := range rows {
		if row.name == standingContextFilesRow {
			files += len(row.rendered)
			continue
		}
		system += len(row.rendered)
	}
	return apogeectx.Measured{
		SystemPrompt: a.tokens.EstimateTokens(system),
		FileContext:  a.tokens.EstimateTokens(files),
	}
}

// minOutputTokenCap and maxOutputTokenCap bound the cap the engine derives from the reply budget
// (ADR 0046), so neither end of the window range produces a ceiling nobody would want. The floor
// is the room a thinking model needs to reason AND still answer — internal/title measured a
// qwen3.6-35B naming call spending 4,045 characters of reasoning before its first word, and a
// working Turn's reply is the larger job — so a small window must not derive a cap that truncates
// every reply. The ceiling is where a bigger window stops buying anything: a reply past ~32k
// tokens is a runaway rather than an answer, and the point of the cap is to end that at a bound
// the engine chose. A window that names a reserve between the two is taken as written — it IS the
// number the Budget already reserved.
const (
	minOutputTokenCap = 4096
	maxOutputTokenCap = 32768
)

// maxOutputTokens reports the ceiling on ONE reply, in tokens — the number every request states on
// the wire (ADR 0046). The pin wins outright when the bound server's entry carries one, at exactly
// the value written: it is an operator's statement about the slot, and clamping it would silently
// refuse the small cap a cheap endpoint is worth as readily as the large one a cloud endpoint can
// serve.
//
// With no pin it is the Budget's OWN ResponseReserve — the room the engine already holds back for
// the reply when it sizes the prompt (internal/context.Allocate) — clamped to [minOutputTokenCap,
// maxOutputTokenCap]. Deriving it there is what stops the request and the budget disagreeing: the
// engine stops reserving room it never told the server about.
//
// That reserve is the reserve of the WORKING room, because the Allocation is: a session bounded by
// `working-window:` derives its reply cap from the room it actually works in rather than from a
// window it has no intention of filling. On a model advertising a very large window that is the
// difference between deriving maxOutputTokenCap every single time — the ceiling swallows any share
// of a million tokens — and deriving a number the operator's own bound implies.
//
// An unknown window (a zero Allocation, so a zero reserve) takes the floor rather than going
// uncapped, because Allocation's contract forbids reading unknown as "unbounded" — the defect that
// wedged an unbudgeted session — and the pin is the escape hatch for a server that advertises no
// window at all.
func (a *Agent) maxOutputTokens() int {
	return a.maxOutputTokensFor(a.budget())
}

// OutputCap reports the reply ceiling, in tokens, the Agent states on its requests (ADR 0046): the
// `max-output-tokens:` pin, else the value derived from the Budget's response reserve. It is for a
// Driver that names the cap to a human, and is an idle-only read like Snapshot.
func (a *Agent) OutputCap() int { return a.maxOutputTokens() }

// maxOutputTokensFor is maxOutputTokens's body over a Budget already read: a projection built
// from a request room's Budget (newProjection) derives its reply cap from that Budget rather than
// reading — and rendering — a second one.
func (a *Agent) maxOutputTokensFor(b domain.Budget) int {
	if pin := a.cfg.Context.MaxOutputTokens; pin > 0 {
		return pin
	}
	switch reserve := b.ResponseReserve; {
	case reserve < minOutputTokenCap: // including the unknown window's zero
		return minOutputTokenCap
	case reserve > maxOutputTokenCap:
		return maxOutputTokenCap
	default:
		return reserve
	}
}

// toolMenu builds the model's tool menu from the resolved registry (nil ⇒ no tools). In
// Plan mode it offers only the tools Plan can actually run — the model is never shown a call
// it cannot make on any target (ADR 0012: Plan is read-only except for the session scratch dir;
// the one subprocess it runs, a recipe's script stage confined to its workflow folder, is the
// engine's own call and never a menu entry — amendment 2026-09-27).
// A sub-agent's registry is already the narrowed one its spawn built — the parent's minus the
// human-seat tools and the workflow control tool no child gets, with sub_agent and fan_out
// publishing neither `run_on` nor `background`, minus whatever the call's `tools` argument took away
// (defaultSubAgentTools, tools.ChildRoster, requestedChildTools) — so the child's menu reads that
// set and needs no filter of its own.
//
// The filter keys on planOffers (resolution.go) — the SAME blast-radius classification the
// ladder's Plan row keys on — not on the bare ReadOnly() self-declaration it read until
// 2026-08-02. A declaration-based filter offered diagnostics (read-only declaration +
// OS-subprocess marker) in Plan and the ladder refused it on the call; keying both on one fact
// means the menu can never offer what the ladder refuses on every target (contract §4 fn 2).
//
// Two classes pass the filter unconditionally: tools.ClassReadOnly, and
// tools.ClassReadOnlySubprocess — RO-subproc, i.e. read-only by construction, subprocess by
// mechanism (the git read set: git_status, git_log, git_diff_range, git_show), which Plan offers
// and runs (contract §4 amendment 2026-09-06). A third passes iff a session scratch dir is set:
// tools.ClassWorkspaceWrite — Apogee's own writers, which Plan runs on that one target and
// refuses elsewhere with a reason naming it (ADR 0012 second loosen, 2026-09-14). Beside the
// classes, the delegation seats pass by name (planOffersDelegation): sub_agent always, fan_out
// and workflow iff a scratch dir is set, since resolve() refuses both in Plan without one.
//
// Each tool publishes the schema offeredSchema answers: terminal's escalation variant exactly when
// this Agent offers escalation (offersEscalation, escalation.go — ADR 0113), worded for whether the
// session box leaves the network open, its plain schema otherwise, and every other tool its one
// Schema.
//
// Under `git-tools-need-repo` the git family (isGitTool) leaves the menu when the session decided
// its workspace is not a repository (omitsGitTools). toolMenu only READS that decision — the probe
// runs on the run goroutine before the request is armed (decideGitTools), never here, since a
// Driver composes the menu on its own goroutine through ContextEstimate — so an undecided session
// offers the tools.
//
// The mode, the scratch dir, the escalation answer, the box's network policy and the git-tools
// answer are each read ONCE, before the loop: a mid-build tighten or session move must not compose
// a menu from two different states (all are live — agent.go).
func (a *Agent) toolMenu() []domain.ToolDef {
	if a.tools == nil {
		return nil
	}
	// The wrap-up Turn withdraws the menu WHOLESALE (turnLifecycle.wrapUp): a delegate stopped at its step
	// cap gets one closing request with no tools at all, and an empty menu is what "the tools are
	// gone" means on a wire that carries no tool_choice — the seam renders no tool-instruction
	// block for it and sends no native array. The withdrawal is the prohibition; step() drops any
	// call a model makes anyway, so no path can reach a tool from here. The ONE exception is
	// write_file (wrapUpWriter, subagent.go): that menu is exactly the one tool, offered only
	// where the child holds it and its Mode admits a write, and step() dispatches one call to it
	// — for a delegation spawned with an `output_path` a write elsewhere is refused by resolve's
	// wrap-up row, never run.
	if a.turns.wrappingUp() {
		// A workflow item's child closes on its receipt, never a report: its capped closing Turn
		// offers finish alone (finishMenu, workflowspawn.go), ahead of the write_file exception.
		if a.workflowItem != nil {
			return a.finishMenu()
		}
		writer, ok := a.wrapUpWriter()
		if !ok {
			return nil
		}
		return []domain.ToolDef{{
			Name:        writer.Name(),
			Description: writer.Description(),
			Schema:      writer.Schema(),
			ReadOnly:    domain.IsReadOnly(writer),
		}}
	}
	planMode := a.Mode() == domain.ModePlan
	scratchSet := a.ScratchDir() != ""
	escalation := a.offersEscalation()
	networkOpen := a.confinementBox().NetworkOpen()
	omitGit := a.omitsGitTools()
	all := a.tools.All()
	menu := make([]domain.ToolDef, 0, len(all))
	for _, t := range all {
		if omitGit && isGitTool(t) {
			continue
		}
		// EXCEPT the delegation seats (planOffersDelegation): the sub_agent recursion point, which
		// is bounded one level down (a Plan sub-agent inherits Plan, so its children are bounded
		// the same way), and — with a scratch dir set — fan_out and workflow, whose workflow folder
		// lives in that dir (ADR 0087 D4) and whose item children inherit Plan the same way. None
		// is a leaf tool — resolve() answers each ahead of the ladder — so hiding them would
		// wrongly deny a Plan-mode parent the ability to delegate read/research work (ADR 0013).
		if planMode && !planOffers(t, scratchSet) && !planOffersDelegation(t, scratchSet) {
			continue
		}
		menu = append(menu, domain.ToolDef{
			Name:        t.Name(),
			Description: t.Description(),
			Schema:      offeredSchema(t, escalation, networkOpen),
			ReadOnly:    domain.IsReadOnly(t),
		})
	}
	return menu
}

// isGitTool reports whether t is one of apogee's six git tools — git_branch, git_commit,
// git_diff_range, git_status, git_log, git_show — the family `git-tools-need-repo` takes off the
// menu outside a repository. It matches the shipped types, so a host or MCP tool that happens to
// share a name is never taken away with them.
func isGitTool(t domain.Tool) bool {
	switch t.(type) {
	case *tools.GitBranch, *tools.GitCommit, *tools.GitDiffRange, *tools.GitStatus, *tools.GitLog, *tools.GitShow:
		return true
	}
	return false
}

// loopView builds the read-only window the tool-stage hooks read — the conversation so far
// (including this Turn's committed assistant + tool messages), the tool menu, the budget,
// and the Turn index. It is rebuilt per call from current state so a hook counting prior
// failures across Turns sees up-to-date history.
//
// It is deliberately NOT seeded with the configured system prompt (ADR 0023): the prompt is a
// REQUEST-projection concern owned by buildRequest, while this view is "the conversation so
// far" — which is why the profile's tool-instruction block is likewise absent from it.
func (a *Agent) loopView(turn int) domain.LoopView {
	// Stamped by the same helper as buildRequest's projection, so the two projections of one Turn
	// never state different ceilings (ADR 0046). This one reaches no server — a LoopView is read by
	// the tool-stage hooks and drained by nobody — so its stamps are a consistency measure, not a
	// wire bound.
	//
	// Inside a tool-result commit (commitCall) the view reads the commit's request room Budget
	// (turnLifecycle.commitRoom), so the post-tool-result cascade renders no standing table of its
	// own; outside one it reads the Budget live.
	if room := a.turns.commitRoom; room != nil {
		return a.newProjection(a.conv.Messages(), turn, room.budget).View()
	}
	return a.newProjection(a.conv.Messages(), turn, a.budget()).View()
}

// newProjection constructs the domain.Request both projections of a Turn — buildRequest's
// hook-facing request and loopView's tool-stage window — are built from: msgs over the
// Plan-filtered tool menu and the Budget, stamped with the three facts the engine states itself,
// HERE, after construction and before any pre-request hook sees the Request. The reply ceiling
// (ADR 0046) is stamped here for two reasons: it is the engine's own bound, so it holds under
// Bypass, where no hook runs at all; and being the loop's value rather than a projection-time
// constant, a hook that sets MaxTokens overrides it, which is what makes SamplingParams's "a nil
// field leaves the loop's value untouched" true of this field at last. Temperature stays nil: the
// server's own default is still the right answer for it. Depth surfaces this Agent's nesting
// level through req.View().Depth() (ADR 0013/0014) and ParallelAgents the width a delegation
// batch may take through req.View().ParallelAgents() (ADR 0039). budget is the caller's one
// Budget read: the request carries it and the reply cap is derived from it (maxOutputTokensFor),
// so a projection reads the Budget once.
func (a *Agent) newProjection(msgs []domain.Message, turn int, budget domain.Budget) *domain.Request {
	req := domain.NewRequest(a.cfg.Model, msgs, a.toolMenu(), budget, turn)
	outputCap := a.maxOutputTokensFor(budget)
	req.SetSampling(domain.SamplingParams{MaxTokens: &outputCap})
	req.SetDepth(a.depth)
	req.SetParallelAgents(a.delegationWidth())
	return req
}

// base is the EventBase every Event this Agent emits carries: the given Turn index, the
// Agent's sub-agent nesting Depth (0 for the top-level Agent, parent+1 for a sub-agent — ADR
// 0013), its run identity — the engine-minted run id of the delegation it runs — and the id of
// the sub_agent call that spawned it (both empty at depth 0), so a sub-agent's events nest into
// the parent's stream at Depth > 0, attributable to the delegation that asked for them, with no
// per-call threading. Every fact is read from the EMITTING Agent rather than passed around: a
// nested sub-agent re-emits through its OWN Agent, constructed at the deeper depth with the
// deeper delegation's run id and call id (newChildAgentOn).
func (a *Agent) base(turn int) domain.EventBase {
	return domain.EventBase{Depth: a.depth, Turn: turn, CallID: a.callID, RunID: a.runID}
}
