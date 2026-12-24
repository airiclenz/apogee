package agent

import (
	"context"
	"slices"
	"sync/atomic"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
)

// turnLifecycle owns the loop's Turn/Exchange lifecycle state WHOLE — where the loop stands
// between quiescent boundaries (ADR 0007), the input queued for the next Exchange, and the
// per-Exchange latches the loop's structural reducers set and the Exchange's end or replacement
// clears — and the verbs that mutate it; nothing outside this type writes a field of it. The
// collaborator the exits touch is the conversation (rollback, deferred queue). Same-package,
// unexported: the Turn is the loop's concept, not a public seam.
type turnLifecycle struct {
	conv *domain.Conversation

	index         int  // 0-based index of the next Turn (was Agent.turnIndex); written only through setIndex
	inExchange    bool // true between Submit and the Step that completes the Exchange
	exchangeStart int  // cached rollback boundary of the open Exchange (ADR 0017 §2's recorded fallback)

	// publishedIndex mirrors index for the one reader on another goroutine: the Inspector's wire
	// tap, whose observer runs on whichever goroutine streams over the client — a background
	// workflow's child among them (wireTap). setIndex writes the two together; nothing else reads it.
	publishedIndex atomic.Int64

	// exchangeTurns counts the Turns COMPLETED in the open Exchange — the quantity the delegate
	// step cap bounds (delegateLimits.steps). It is written by Run, the one place the cap is enforced,
	// and reset by openExchange so the bound is per-Exchange rather than per-Agent. It is
	// deliberately not serialized: a snapshot is taken at a quiescent boundary, and a resumed
	// Exchange's cap starts counting again from there.
	exchangeTurns int

	// pendingInput is the user input Submit queued for the next Exchange, consumed by open() on
	// the Turn that opens it. Non-nil only between a Submit and the Step that consumes it: submit
	// refuses a second input while one is queued or an Exchange is open, so a continuation Turn
	// never finds one. Serialized (snapshot/restore): a session snapshotted between Submit and
	// Step resumes with its input still queued.
	pendingInput *domain.UserInput

	// wrapUp latches the ONE closing Turn a delegate stopped at its step cap is given (capped;
	// Agent.finishAtStepCap, subagent.go's wrapUpDirectiveFormat). While it is set, three seams
	// change together and only for the request they compose: toolMenu returns no tools, buildRequest
	// stamps the directive that says why they are gone and what to write instead, and step() takes
	// the final-answer exit even if the reply asks for a tool anyway (loop.go). The Turn is
	// tool-less with ONE exception: write_file, once (wrapUpWriter), so a capped child can still
	// save its report or partial output — and a delegation spawned with an `output_path` keeps it
	// for exactly that file (Agent.outputPath), so the output it was asked for still lands; every
	// other call is still dropped, and with a path named a write elsewhere is refused (resolve,
	// resolution.go). It is latched for exactly ONE request and released before the
	// capped Exchange returns, so it never outlives the Exchange that raised it. Transient like
	// exchangeTurns: neither configured nor serialized, because a resumed session resumes at a
	// boundary, never mid-wrap-up. Structural (ADR 0006), not a Reaction: no config key, and it
	// holds under Bypass.
	wrapUp bool

	// resultsToAppend counts the tool results of the Turn's dispatch not yet committed: set to the
	// reply's call count by dispatchTools and taken down by one at every appendToolResult, so a
	// fresh result's share of the room left (Agent.freshResultBound, dispatch.go) divides it only
	// across the results still to come. 0 reads as 1 — a result appended outside a counted
	// dispatch takes the whole room. Transient like wrapUp: neither configured nor serialized.
	resultsToAppend int

	// commitRoom is the request room of the tool-result commit in flight (commitCall, dispatch.go),
	// nil outside one: set as the commit builds its room and cleared as it returns, so the
	// post-tool-result cascade that runs inside the commit reads the commit's one Budget and
	// standing render — loopView's projection and the fill notice's bound (contextFillNotice) —
	// rather than rendering its own. A reader finding it nil builds a room of its own. Transient like
	// resultsToAppend: neither configured nor serialized, and never read past the commit that set it.
	commitRoom *requestRoom

	// compactSat is the saturation latch (S2): a prior automatic fold could not bring the history
	// under its allocation (an oversized protected prefix), so further automatic folds stand down
	// until the estimate drops back under it (foldSaturated / autoFoldArmed, compact.go). With no
	// window known the predictive guard reads it too and damps rather than re-folding every Turn
	// (predictiveFoldDue, loop.go).
	compactSat bool

	// compactSatTokens is the transcript estimate (Agent.transcriptTokens) recorded when compactSat
	// latched — the damping baseline the predictive guard reads on an unknown window
	// (Agent.predictiveFoldDue, loop.go): it stays quiet until the transcript grows past
	// uncalibratedRoomMargin times this figure. Zero means no baseline, so the guard is undamped.
	// Every site that clears compactSat clears it too.
	compactSatTokens int

	// compactFailed is the stand-down latch: an automatic fold FAULTED, so the estimate-driven
	// trigger stands down for the rest of THIS Exchange rather than re-running the identical
	// failing summary call at every Turn boundary (foldFaulted, compact.go). openExchange clears
	// it; the emergency fold and the on-demand /compact ignore it.
	compactFailed bool

	// fillRung is the context-fill notice's ladder position (fillnotice.go): the highest rung fired
	// on the current climb toward the compaction line, 0 = none. Every path that shrinks or
	// replaces the conversation behind the model's back — a fold, /clear, a restored snapshot, an
	// aborted Exchange, a cancelled Turn's rollback (a settled Turn drops nothing) — re-arms the
	// whole ladder (rearmFill), so the next climb fires from its first reached rung (ADR 0077 D4).
	fillRung int

	// lastFault is the text of the most recent loop-level fault this Agent surfaced as an
	// ErrorEvent — the very sentence the human already read (noteFault; Agent.emitLoopFault). It
	// exists for the PARENT of a delegation: runSubAgent turns a faulted child Exchange into an
	// error tool result, and without this the result could only point at "the preceding error",
	// which the parent MODEL never sees. A fault ends the Exchange, so the last one recorded is
	// always the one that abandoned it; an Exchange abandoned with no ErrorEvent at all (a recovered
	// hook panic) leaves this empty and the caller falls back to wording that names no cause.
	// Written on the Agent's own loop goroutine, read by the parent only after Run has returned.
	lastFault string

	// heldAdvice is the post-response advice waiting for the Exchange's next request (ADR 0076 D6):
	// the spans a post-response cascade's advise reactions contributed (holdAdvice), in firing
	// order, until armRequest takes them for the request it builds (takeAdvice), where the
	// pre-request pass fences them on its tail ahead of that request's own advice. It is the
	// deferred correction queue's pattern for a request-only value: a request that is rebuilt
	// (refold, a rehome) holds them again first, a rolled-back Turn drops what its own response
	// held and holds the taken copy again (end's endCancelled row), the cap retry that discards a
	// reply drops what that reply's pass held (dropQueuedSince), and the Exchange's end clears
	// them (closeExchange), so advice about one Exchange's response never reaches another's
	// request. Transient like wrapUp: never serialized, never in the conversation, and empty
	// whenever no Exchange is open.
	heldAdvice []advice

	// reasoningStalled is the stall latch of `reasoning-off-after-stall`: set when a reply of the
	// open Exchange was reasoning only (isReasoningStall) or was cut off at the output cap having shown
	// little else (isCappedMostlyReasoning), or was ended past its model's reasoning limit
	// (spendReasoningCut), cleared by this Agent's next intact
	// file-mutating call (at the commit in step) unless `reasoning-off-until-exchange-end` holds it
	// past the writes (Agent.reasoningOffUntilExchangeEnd), by a server that refuses the off rung
	// (refusedReasoningOff) and by the Exchange's end (closeExchange). While it is set, requests ask
	// for reasoning off where the key, Bypass and the server allow it (Agent.ReasoningPaused); the
	// latch is set whatever that key says, so a key switched on mid-Exchange applies at once. A cancelled Turn leaves it, since its Exchange stays open. Atomic because a
	// Driver reads it from its own goroutine while a Turn runs. Never serialized: a session restored
	// mid-Exchange starts at the user's effort.
	reasoningStalled atomic.Bool

	// offRefused records that a server refused the off rung in the open Exchange
	// (refusedReasoningOff). While it is set no reply is cut for reasoning past its model's limit
	// (Agent.reasoningCutLimit), because the re-send would only be refused again. The Exchange's end
	// clears it (closeExchange), so the next one tries once more. Never serialized.
	offRefused bool

	// recipeOpening marks an open Exchange whose opening user message carries a recipe launch's
	// result lines (carryRecipeResult, set by launchRecipe once the workflow ran). It is what lets
	// settle keep a cancelled launch that committed no tool result: the opening holds the user's
	// line and the workflow's stopped result, so scrapping it would leave the model's next request
	// knowing nothing of the run. openExchange, closeExchange and abort clear it, so it never
	// outlives the Exchange it describes. Transient like wrapUp: never serialized.
	recipeOpening bool

	// observer is told the three MOMENTS this type owns that mean something outside it: an Exchange
	// ENDING (exchangeClosed, fired by closeExchange), a cancelled Turn's ROLLBACK (turnRolledBack,
	// fired by end()'s endCancelled row, never by the endSettled row that keeps the Turn) and an Exchange's ABORT (exchangeAborted, fired by abort).
	// It is an interface rather than an Agent for the same reason conv is a pointer: this type owns
	// the moments and knows nothing of what an Agent wants to do about them — the undo journal's
	// closing capture hangs off the first (Agent.closeUndoGroup, agent.go), the context-fill
	// ladder's re-arm (Agent.rearmFillNotice, fillnotice.go) and the retained delegations'
	// Turn-start restore off the second, the retained delegations'
	// Exchange-start restore off the third (retainedDelegates, children.go). An Exchange END
	// carries the context its closing capture runs under — the live Step ctx on the in-Step rows,
	// the host's bounded one on its two closes (closeExchange) — and the other two moments carry
	// none: nothing hung off them waits on anything. nil is inert, never an error — a bare lifecycle in a unit test has
	// no Agent behind it, and an engine that records nothing simply hangs nothing here.
	observer exchangeObserver
}

// exchangeObserver is what turnLifecycle notifies at the three moments it owns that reach past it
// (turnLifecycle.observer); the Agent is its one implementation (construct.go).
//
// exchangeClosed fires on every row that ends an Exchange and on none that leaves one open, which
// is exactly closeExchange's own contract: neither cancel row (endCancelled, endSettled) is a
// caller, so a cancelled Turn never closes the group the Exchange's next writes go into — the
// host's close (SettleExchange, AbortExchange) or a later Turn's end does.
//
// turnRolledBack fires once per Turn ROLLBACK (endCancelled — a cancel during the stream or a
// fold), after the conversation is dropped back to the Turn's boundary. The rollback
// drops the Turn's committed tool results, including the one a notice rode on, so what tracks
// against the dropped conversation ends here exactly as it does on AbortExchange. A Turn a cancel
// SETTLED (endSettled) drops nothing and fires nothing. A Step-driven host may re-attempt a
// rolled-back Turn and cancel again, so an implementation must be idempotent (the re-arm is).
//
// exchangeAborted fires once per Exchange ABORT (abort — AbortExchange, and a settle that finds no
// finished Turn to keep), after the conversation is dropped back to the Exchange's boundary and
// before the Exchange closes (exchangeClosed follows it). Every Turn the Exchange committed goes
// with the rollback, so what those Turns changed outside the conversation is put back too. A
// settle that keeps the finished Turns fires only exchangeClosed: what they changed stands.
type exchangeObserver interface {
	exchangeClosed(ctx context.Context)
	turnRolledBack()
	exchangeAborted()
}

// turnRun is the working state of one Turn attempt — the values step() used to thread as five
// positional locals (and cancelTurn took as five positional parameters). It is created at the
// top of step() and dies at the Turn's exit; nothing in it is serialized.
type turnRun struct {
	turn          int             // this Turn's index (StepResult.TurnIndex)
	start         time.Time       // Turn start (StepResult.Elapsed)
	rollback      int             // conversation boundary a cancel restores to
	req           *domain.Request // the request under attempt this Turn
	deferred      []string        // corrections buildRequest drained; a cancel re-queues them
	deferredFloor int             // queue length after the drain — the cancel truncation floor (F6)
	advice        []advice        // held advice armRequest took; refold, a rehome or a cancel holds it again

	// foldSpent is the one-fold-per-Turn latch: it flips once this Turn has folded its history and
	// re-sent a request the model's context window rejected, and the predictive and reactive
	// overflow paths share it (refold latches it on a fold that ran; the respond phase gives up
	// once it is set). A fold is a lossy rewrite of the user's history, so a second overflow means
	// folding is not the answer here — the protected prefix alone is over the window, or the
	// server rejects even a minimal prompt — and the Turn gives up exactly as it did before
	// recovery existed: the same sanitized ErrorEvent, the same abandoned Exchange.
	foldSpent bool

	// restreamsSpent counts the re-streams this Turn has spent: how many times it has re-sent its
	// request after a TRANSIENT Upstream fault — one whose class the provider would have retried
	// at the HTTP layer (429, 5xx, an aggregator's provider_unavailable) but which arrived in-band
	// on a 200 mid-stream, past every retry the client could make, or a stream the idle timeout
	// cut. Each re-send costs a momentary blip a stutter instead of the whole exchange, and the
	// respond phase re-sends while the count is under the Turn's budget (Agent.restreamBudget),
	// holding off longer before each one (restreamHoldoffFor); the fault that finds the budget
	// spent, of any class, surfaces exactly as it did before the re-stream existed. The counter
	// is deliberately its own budget: maxPostResponseRetries bounds a Reaction-driven
	// Outcome{Retry} and foldSpent bounds the overflow fold — different remedies for different
	// failures, none of them spending another's.
	restreamsSpent int

	// capRetrySpent is the one-cap-retry-per-Turn latch: it flips once this Turn has re-sent its
	// request at the same output cap after a reply the engine's own ceiling cut off before its
	// answer, with no tool call: reasoning and no visible text — a reasoning model that spent the
	// whole cap thinking — or only an opening line of visible text (isCappedReasoningOnly,
	// isCappedBeforeAnswer; ADR 0046 decision 4 as amended 2026-09-19, 2026-12-12 and 2026-12-18).
	// The two shapes share the one latch. One identical re-send is cheap next to the Turn faulting
	// for a reply an identical retry has been seen to answer (30a3b2df); a second cut-off is not a
	// spend that varies, so it faults naming the cap it hit again. Its own budget for the same reason restreamsSpent is: a blip, a cap and a Reaction's Outcome{Retry}
	// are different remedies, and none may spend another's.
	capRetrySpent bool

	// reasoningCutSpent is the one-reasoning-cut-per-Turn latch: it flips once the engine has ended a
	// reply of this Turn for reasoning past its model's limit and re-sent the request with reasoning
	// off (spendReasoningCut; ADR 0050, amendment 2026-12-24). A model that ignores off is not cut
	// again: its reply runs to its own end or to the output cap. Its own budget like the ones above,
	// so a cut spends neither the cap retry nor an empty-reply retry.
	reasoningCutSpent bool

	// replySpend is the completion tokens the server reported for the Turn's latest reply, 0 when it
	// sent no usage. It is what the visible text of a reply cut off at the output cap is weighed
	// against (isCappedBeforeAnswer).
	replySpend int

	// emptyRetries counts the empty-response recovery retries this Turn HONOURED: a post-response
	// pass whose retry the loop acted on with the empty-response recovery guard among the ids it
	// booked (respondAndReview). A firing the loop did not act on — the shared post-response retry
	// budget was already spent — is booked but not counted. The empty-reply fault names the count
	// (emptyRecoveryClause), so a trace can tell a recovery that ran out from one that never fired.
	emptyRetries int

	// recoveredSpent is the one-recovered-resend-per-Turn latch: it flips once the fallback
	// resolver has answered that the failed upstream came back and the Turn has resent its request
	// there (consultFallback). A second upstream fault in the same Turn is reported to the resolver
	// with it set, so the resolver skips the grace window, and a second "recovered" answer is read as
	// none — a primary that recovers and fails again cannot hold the Turn in a loop.
	recoveredSpent bool
}

// turnEnd names the six ways a Turn exits. One row per exit; end() is the whole table.
type turnEnd int

const (
	endTurnDone     turnEnd = iota // advance · Exchange stays open   · StatusTurnComplete
	endExchangeDone                // advance · Exchange closes       · StatusExchangeComplete
	endAbandoned                   // advance · Exchange closes       · StatusExchangeComplete + Faulted
	endCancelled                   // roll back + restore deferred · no advance · Exchange stays open · StatusCancelled
	endStepCapped                  // step-cap fallback · no advance · Exchange closes · StatusExchangeComplete + StepCapped
	endSettled                     // keep the Turn · advance · Exchange stays open · StatusCancelled
)

// end exits the Turn t on the row how names — the single table that replaced the three exit
// helpers (completeTurn / abandonTurn / cancelTurn). Each dimension is expressed once: whether
// the Exchange closes, whether the Turn counter advances, and whether the Turn FAULTED. It
// returns the boundary StepResult (ADR 0007). ctx is the Step's own: a row that closes the
// Exchange hands it to closeExchange, so the closing capture is ended by the Step's cancel and
// bounded by nothing else.
func (l *turnLifecycle) end(ctx context.Context, t *turnRun, how turnEnd) domain.StepResult {
	var status domain.StepStatus
	var faulted bool
	var stepCapped bool
	switch how {
	case endTurnDone, endExchangeDone:
		// A tool-call Turn (endTurnDone) leaves the Exchange OPEN — StatusTurnComplete, the next
		// Step calls the Upstream again with the tool results in context. A final no-tool reply
		// (endExchangeDone) ends it — StatusExchangeComplete, awaiting the next Submit.
		if how == endExchangeDone {
			// In practice the deferred queue is already empty here — a no-tool final answer ends
			// the Exchange and F2 never re-defers there — so closeExchange's clear is the F6 backstop.
			l.closeExchange(ctx)
			status = domain.StatusExchangeComplete
		} else {
			status = domain.StatusTurnComplete
		}
		l.setIndex(l.index + 1)
	case endAbandoned:
		// A faulted Turn (an Upstream fault, a recovered reaction panic, a reply that is no answer)
		// produced no usable outcome. The Exchange ends (there is nothing to continue from) and the
		// counter advances so resume does not re-run the failed Turn. The conversation is left as it
		// stands: the main agent's reply cut off after only an opening line was committed before this
		// row ran (turnCutOff), and every other fault committed nothing.
		// A deferral is a decision about the SAME flow's next request — closeExchange expires it
		// with the faulted Exchange (F6), so any correction drained this Turn dies here.
		l.closeExchange(ctx)
		l.setIndex(l.index + 1)
		// The Exchange closed with NO ANSWER to show for it, yet the status it closes on is the
		// same StatusExchangeComplete a real final answer returns (a closed Exchange is a closed
		// Exchange, and a resuming host must treat both the same). Mark the result faulted so a
		// reader that reports the Exchange's OUTCOME onward — the sub-agent orchestrator
		// answering its parent — can tell a fault from an answer instead of passing off a
		// placeholder, or stale mid-task text, as the delegated result.
		status = domain.StatusExchangeComplete
		faulted = true
	case endCancelled:
		// The Turn is rolled back and re-attempted on resume. This is the cancel that left
		// nothing to keep — one that landed while the reply streamed (no call was issued) or during
		// a history fold; a cancel that reaches the tool dispatch keeps the Turn instead
		// (endSettled), a delegation's included (ADR 0088).
		// Roll the conversation back to the boundary the Turn began at (dropping this Turn's
		// assistant message and any tool results). Truncate the queue back to its pre-hooks floor
		// before restoring: the cancelled Turn's own post-response deferrals (e.g. a shrunken
		// directive built from a result that is now dropped) die with the Turn, so
		// restoreDeferred re-queues the drained injections exactly once and a re-attempt or
		// snapshot never carries two contradictory directives (F6).
		l.conv.DropRange(t.rollback, l.conv.Len())
		l.conv.TruncateDeferred(t.deferredFloor)
		l.restoreDeferred(t.deferred)
		// Held advice follows the same rule: what this Turn's own post-response held was about the
		// response the rollback just dropped (a cancel during a re-stream after a retry), so it
		// dies with the Turn, and the advice the request took is held again for the re-attempt.
		// A Turn cancelled before it armed its request took nothing and held nothing: it is an
		// Exchange's opening, and nothing is held while no Exchange is open.
		l.heldAdvice = slices.Clone(t.advice)
		// The dropped tool results may include the one a context-fill notice rode on: let the
		// Agent end the ladder's climb (observer.turnRolledBack → rearmFillNotice), as abort does.
		if l.observer != nil {
			l.observer.turnRolledBack()
		}
		// inExchange is deliberately left untouched (NOT cleared) and the counter is NOT advanced,
		// so the snapshot taken here resumes and re-attempts the Turn from serializable state: a
		// cancelled Turn does not END the Exchange — the user input / tool results committed so far
		// are still mid-flight — so the flag must keep reflecting an open Exchange. On resume that
		// makes the next Step re-attempt the Turn and, crucially, makes Submit reject a new user
		// message that would otherwise interleave into the open Exchange (two consecutive user
		// messages, or a user message wedged after a tool result — both of which a strict chat
		// template rejects). Clearing it here contradicted the un-advanced index (which says
		// "re-attempt"), opening that exact hole.
		status = domain.StatusCancelled
	case endStepCapped:
		// The delegate step cap's FALLBACK exit. The cap no longer ends the Exchange on this row in
		// the ordinary case: finishAtStepCap (agent.go) spends one further tool-less Turn (bar
		// write_file to a spawn-named `output_path`) on the
		// child's closing report, and THAT Turn ends through endExchangeDone — counter
		// advanced, Exchange closed — so a capped child now ends at cap+1 Turns and the boundary
		// the parent reads is the wrap-up's own with StepCapped forced on. This row is what is
		// left for the wrap-up that produced no boundary of its own: a loop-level error that gave
		// up without closing the Exchange. Nothing completed here, so there is nothing to advance
		// past — the counter is left alone so the index keeps naming the next Turn rather than one
		// beyond it, an off-by-one a Snapshot stores and a resume reads back (state.go). What is left is the Exchange half: close it (F6 — the
		// deferred queue dies with it) and report the same StatusExchangeComplete a real final
		// answer does. NOT Faulted: nothing failed — the work up to the cap stands and the parent
		// receives it — so StepCapped is the flag that tells a capped Exchange from a finished one.
		l.closeExchange(ctx)
		status = domain.StatusExchangeComplete
		stepCapped = true
	case endSettled:
		// A cancel that reached the tool dispatch SETTLES the Turn rather than rolling it back
		// (ADR 0088 D1, D2): the dispatch has already answered every call the reply issued — a
		// finished call with its real result, the leaf the cancel ended with its cancelled result,
		// a running delegation with its stopped result, the calls never reached with the not-run
		// result — so the reply and its results stand and
		// nothing is dropped. The Turn COMPLETED as far as the conversation is concerned, so the
		// counter advances past it and the deferred queue is left as a completed Turn leaves it:
		// the corrections its request drained were sent and answered, never re-queued. The
		// observer hears nothing — no result a notice rode was dropped, so every notice latch and
		// the fill ladder's climb stand — and the Exchange stays OPEN exactly as endCancelled leaves
		// it: the host closes it (SettleExchange, which marks the cut on the last result this Turn
		// committed) or a Step-driven host re-Steps and the next Turn reads the results.
		l.setIndex(l.index + 1)
		status = domain.StatusCancelled
	}
	return domain.StepResult{
		Status:     status,
		TurnIndex:  t.turn,
		Elapsed:    time.Since(t.start),
		Faulted:    faulted,
		StepCapped: stepCapped,
	}
}

// closeExchange ends the open Exchange — the ONE engine-side owner of Exchange end (ADR 0017
// §3). It flips inExchange (re-opening Submit) and clears the deferred Response-Action queue,
// owning the F6 invariant: a deferral dies with its Exchange — a directive deferred for this
// flow's next request must never ride into a different Exchange's. Its callers are the
// Exchange ends: end()'s endExchangeDone row (a final no-tool reply), its endAbandoned row (a
// faulted Turn), its endStepCapped fallback, and the host's two ways of ending a cancelled
// Exchange — AbortExchange (scrapping it) and SettleExchange (keeping its finished Turns). The two
// cancel rows are deliberately NOT callers — a cancelled Turn leaves the Exchange open for the
// host's close or a Step-driven host's next Step; a rolled-back one (endCancelled)
// truncates-then-restores the deferred queue instead (F6(b)). Being the one owner is what
// lets the undo journal hang its closing capture here through the observer: four Exchange ends, one
// capture point, and the row that does not end an Exchange does not take an image either.
//
// ctx is what that capture runs under, handed on to the observer. The in-Step rows pass the live
// Step ctx, so the capture has no deadline but the snapshot store's own and ends when the human
// cancels; the host's two closes pass a bounded background one (Agent.AbortExchange), because
// they run after the cancel, when the Step ctx is already dead.
func (l *turnLifecycle) closeExchange(ctx context.Context) {
	l.inExchange = false
	l.recipeOpening = false
	l.reasoningStalled.Store(false)
	l.offRefused = false
	l.conv.ClearDeferred()
	l.heldAdvice = nil // advice about this Exchange's response never rides into another's request
	// And the one thing an Exchange's END means outside this type: the undo journal's closing
	// capture (ADR 0074 decision 3). It runs AFTER the state flips so an observer reached from it
	// sees a closed Exchange, and it is the last word here for the same reason — whatever it does,
	// the Exchange is already over.
	if l.observer != nil {
		l.observer.exchangeClosed(ctx)
	}
}

// restoreDeferred re-queues deferred corrections drained by buildRequest when the Turn did not
// commit (cancelled), so a best-effort correction is consumed only when a request is actually
// sent and processed to a committed boundary — never silently lost.
func (l *turnLifecycle) restoreDeferred(deferred []string) {
	for _, inject := range deferred {
		l.conv.Defer(inject)
	}
}

// holdAdvice holds a post-response cascade's advice for the Exchange's next request, after any
// advice already held, so the fences keep firing order.
func (l *turnLifecycle) holdAdvice(advised []advice) {
	l.heldAdvice = append(l.heldAdvice, advised...)
}

// takeAdvice hands the held advice to the request being armed and holds none, so a request is
// the only place it lives until that request is rebuilt or its Turn rolled back.
func (l *turnLifecycle) takeAdvice() []advice {
	taken := l.heldAdvice
	l.heldAdvice = nil
	return taken
}

// restoreAdvice holds advice a request took again, ahead of anything held since — it is older —
// when that request is about to be rebuilt (refold, rearmAfterRehome), so the rebuilt request
// takes it back. It is restoreDeferred's counterpart for the held advice.
func (l *turnLifecycle) restoreAdvice(taken []advice) {
	l.heldAdvice = slices.Concat(taken, l.heldAdvice)
}

// queueMark is how much was waiting for the Exchange's next request at one moment: held advice spans
// and deferred corrections. queueMark (the method) takes one and dropQueuedSince cuts back to it.
type queueMark struct {
	advice   int
	deferred int
}

// queueMark marks what waits for the next request now, so a reply the loop discards can take what
// its own post-response pass queued with it (dropQueuedSince).
func (l *turnLifecycle) queueMark() queueMark {
	return queueMark{advice: len(l.heldAdvice), deferred: l.conv.DeferredLen()}
}

// dropQueuedSince drops the held advice and the deferred corrections queued after mark and keeps
// what was already waiting. Nothing may have taken from either queue in between: the only caller
// brackets one post-response pass, which only adds to them.
func (l *turnLifecycle) dropQueuedSince(mark queueMark) {
	l.heldAdvice = l.heldAdvice[:mark.advice]
	l.conv.TruncateDeferred(mark.deferred)
}

// openExchange marks the boundary a new Exchange opens at — the conversation length BEFORE its
// first user message is appended — and flips inExchange, so AbortExchange can roll a cancelled
// Exchange all the way back to a clean, submittable boundary. It is called once per Exchange:
// pendingInput is non-nil only on the opening Turn (Submit is refused mid-Exchange), so a
// continuation Turn never resets the boundary. The boundary is a CACHED value (ADR 0017 §2's
// recorded fallback) precisely because a later mid-Exchange fold can drop the opening user
// message, leaving nothing to re-derive it from — readers go through Agent.exchangeBoundary.
func (l *turnLifecycle) openExchange() {
	l.exchangeStart = l.conv.Len()
	l.inExchange = true
	l.recipeOpening = false
	// A new Exchange is a new step-cap budget: the cap bounds the Turns of ONE Exchange, so the
	// count starts over here rather than accumulating across a delegation's life (Agent.Run).
	l.exchangeTurns = 0
	// And a new automatic-fold budget, for the same reason: a fold that faulted stood the
	// estimate-driven trigger down for the Exchange it faulted in (compactFailed, compact.go), not
	// forever. The main agent therefore re-arms at every opening; a CHILD never reaches here a
	// second time — its whole life is one Exchange — so its stand-down lasts the delegation, which
	// is the retry runaway this closes.
	l.compactFailed = false
}

// submit queues in as the input the next Step opens an Exchange with (Agent.Submit's engine
// half). Submitting while an input is already queued or an Exchange is open is refused with
// domain.ErrInputPending: a second user message would interleave into the open Exchange (two
// consecutive user messages, or one wedged after a tool result — both of which a strict chat
// template rejects).
func (l *turnLifecycle) submit(in domain.UserInput) error {
	if l.pendingInput != nil || l.inExchange {
		return domain.ErrInputPending
	}
	l.pendingInput = &in
	return nil
}

// open consumes the queued input and opens the Exchange it begins (openExchange), returning the
// input for step() to append as the Exchange's first user message. It returns nil — and opens
// nothing — when no input is queued: a continuation Turn of an open Exchange, whose boundary must
// not be reset. The input is taken BEFORE the boundary flips, so a reader reached from the
// opening never sees an input queued behind an open Exchange.
func (l *turnLifecycle) open() *domain.UserInput {
	in := l.pendingInput
	if in == nil {
		return nil
	}
	l.pendingInput = nil
	l.openExchange()
	return in
}

// carryRecipeResult records that the open Exchange's opening user message carries a recipe
// launch's result lines (recipeOpening), so a cancel that leaves no tool result settles by keeping
// that opening rather than scrapping it (settle). No-op when no Exchange is open.
func (l *turnLifecycle) carryRecipeResult() {
	if l.inExchange {
		l.recipeOpening = true
	}
}

// abort scraps the open Exchange (Agent.AbortExchange's engine half): it rolls the conversation
// back to the boundary the Exchange began at — dropping the un-answered user message and any tool
// Turns committed so far — re-arms the context-fill ladder, closes the Exchange and drops any
// input queued behind it. No-op when no Exchange is open. It is the explicit throw-away; settle
// is the exit that keeps the finished Turns. The observer hears of it (exchangeAborted) so what
// the dropped Turns changed outside the conversation is rolled back with them.
//
// The ladder re-arms because the tool results the scrapped Exchange committed go with it —
// including the one that carried a context-fill notice — so the climb ends here as it does after
// a fold: the next result at or above a rung must be told again, not left silent until the rung
// above. closeExchange runs after the rollback so it expires any deferred Response Action with
// the Exchange (F6) — a mid-fan-out abort must not leave a stale remaining-items directive queued
// for the next Exchange's request. ctx bounds the closing capture (closeExchange).
func (l *turnLifecycle) abort(ctx context.Context) {
	if !l.inExchange {
		return
	}
	l.conv.DropRange(l.exchangeStart, l.conv.Len())
	l.recipeOpening = false
	l.rearmFill()
	if l.observer != nil {
		l.observer.exchangeAborted()
	}
	l.closeExchange(ctx)
	l.pendingInput = nil
}

// cancelledNoteTopic is the engine-note topic a settled Exchange's cut is fenced under —
// `[engine — cancelled]` … `[end engine — cancelled]` — and the Topic its ledger row carries.
const cancelledNoteTopic = "cancelled"

// cancelledNoteLine is the cut's text (prompts/cancelled-note.txt): the model reading the next
// request learns that the tool results above it stand and that the reply after them was never
// given, so it neither re-does the finished work nor mistakes its own silence for an answer.
var cancelledNoteLine = mustPrompt("cancelled-note.txt")

// settle closes a cancelled Exchange KEEPING its finished Turns (Agent.SettleExchange's engine
// half) — the exit for "the human moved on", where abort is the explicit throw-away. The Turn the
// cancel reached has already been settled or dropped by end(): one cancelled in its tool dispatch
// is kept with a result for every call (endSettled — the not-run and the while-it-ran results are
// tool results like any other), one cancelled while its reply streamed is rolled back
// (endCancelled). So what stands past exchangeStart is the opening user message and the tool
// Turns that completed or settled before the stop; dropping those too (abort) is what saved 48
// sessions as `messages: null`. When the Exchange holds a finished Turn — a RoleTool message
// past exchangeStart — the history stays, the cut is marked as an engine note on the LAST tool result (cancelledNoteTopic; ephemeral, so
// the saved record keeps the results and no marker) and the Exchange closes; any interjection
// delivered after that tool result stays too, so the next Submit opens user→user exactly as an
// abandoned Exchange's tail already does (endAbandoned). Without a finished Turn there is no
// tool result to carry the note, so the lone opening — or the opening plus an interjection
// Turn 0's cancel left behind while its reply streamed — falls through to abort; a Turn 0
// settled on a tool call is a finished Turn, so its prompt is kept. The one exception is a recipe
// launch (recipeOpening): its opening already carries the workflow's result lines — the stopped
// run's `stopped by the user: K of N done` among them — so with no tool result it is the opening
// that is kept and carries the note, whatever Turn of the launch's first the cancel reached, and
// the next request reads the user's line and what the run did. The fill ladder is NOT re-armed: the
// kept results are still the ones the model has seen, so the climb they measured stands.
// dropped reports which way it went: true means abort ran. No-op when no Exchange is open. ctx
// bounds the closing capture (closeExchange).
func (l *turnLifecycle) settle(ctx context.Context) (dropped bool) {
	if !l.inExchange {
		return false
	}
	last := l.lastToolResult()
	if last < 0 && l.recipeOpening && l.exchangeStart < l.conv.Len() {
		last = l.exchangeStart
	}
	if last < 0 {
		l.abort(ctx)
		return true
	}
	l.conv.NoteMessage(last, cancelledNoteTopic, cancelledNoteLine)
	l.closeExchange(ctx)
	l.pendingInput = nil
	return false
}

// lastToolResult returns the index of the last RoleTool message past the open Exchange's
// boundary — the message a settled Exchange's cut rides — or -1 when the Exchange holds none.
func (l *turnLifecycle) lastToolResult() int {
	for i := l.conv.Len() - 1; i > l.exchangeStart; i-- {
		if l.conv.At(i).Role == domain.RoleTool {
			return i
		}
	}
	return -1
}

// capped latches the wrap-up Turn (wrapUp) a delegate stopped at its step cap is given and returns
// the func that releases it — `defer l.capped()()` brackets exactly the one step() the latch is
// for (Agent.finishAtStepCap), so it never outlives the capped Exchange.
func (l *turnLifecycle) capped() (release func()) {
	l.wrapUp = true
	return func() { l.wrapUp = false }
}

// wrappingUp reports whether the current Turn is the capped wrap-up Turn (capped) — the read the
// tool menu, the request builder, the reply-salvage and step()'s exits share.
func (l *turnLifecycle) wrappingUp() bool { return l.wrapUp }

// stalled reports whether the open Exchange's stall latch is set (reasoningStalled). A nil lifecycle
// answers false: the wire projection reads it, and it runs on a bare Agent literal too.
func (l *turnLifecycle) stalled() bool { return l != nil && l.reasoningStalled.Load() }

// noteFault records the text of a loop-level fault as the reason the Exchange it ends was
// ABANDONED (lastFault) — read back by fault for the parent of a faulted delegation, and by
// Agent.LastFault for a Driver.
func (l *turnLifecycle) noteFault(text string) { l.lastFault = text }

// fault returns the text of the most recent loop-level fault, or "" when none has been surfaced.
func (l *turnLifecycle) fault() string { return l.lastFault }

// foldFaulted latches the automatic-fold stand-down (compactFailed): a fold FAULTED against this
// Exchange's history, and retrying the identical summary call at every Turn boundary is the
// 2026-08-29 runaway. openExchange clears it.
func (l *turnLifecycle) foldFaulted() { l.compactFailed = true }

// foldSaturated latches the saturation stand-down (compactSat): a fold ran and could not bring the
// history under its allocation, so growth alone must not re-trigger one. autoFoldArmed clears it
// once the estimate drops back under the allocation.
func (l *turnLifecycle) foldSaturated() { l.compactSat = true }

// autoFoldArmed is the latch half of the automatic-fold trigger (Agent.shouldAutoCompact): whether
// the two stand-down latches let an estimate-driven fold run, given exceedsAllocation, the
// history-versus-allocation compare. The stand-down (compactFailed) is consulted BEFORE the compare
// deliberately: the compare is also where compactSat clears, and a stand-down must not double as a
// reason to leave that saturation latch stale. Under the allocation the saturation latch clears —
// a later overflow may fold afresh — and nothing fires; over it, a fold fires unless a prior fold
// already proved it cannot help (compactSat — an oversized protected prefix). Only dropping back
// under the allocation re-arms a saturated trigger.
func (l *turnLifecycle) autoFoldArmed(exceedsAllocation func() bool) bool {
	if l.compactFailed {
		return false
	}
	if !exceedsAllocation() {
		l.compactSat = false
		l.compactSatTokens = 0
		return false
	}
	return !l.compactSat
}

// resetFoldLatches clears both fold latches together, with the saturation latch's damping
// baseline (compactSatTokens). Agent.recalibrate, the one reset Rebind and SwitchUpstream make,
// calls it beside the token estimator's: each latch recorded a verdict on a fold against the server
// and model just departed — that it faulted, or that it could not bring the history under THAT
// window's allocation — which says nothing about the pair now bound. The Exchange-scoped clear
// (openExchange) would reach the stand-down at the next Exchange anyway — a rebind is a quiescent
// boundary — so this keeps the two latches moving together. The two conversation swaps call it too,
// for the same reason against the history rather than the pair: restore (Resume and
// RestoreSession) and Agent.ClearContext (/clear) drop the history the latches judged.
func (l *turnLifecycle) resetFoldLatches() {
	l.compactSat = false
	l.compactSatTokens = 0
	l.compactFailed = false
}

// noteFill records the rung a context-fill reading reached on the current climb (fillRung) and
// reports whether the notice fires: only a NEW high does. A reading UNDER a fired rung is the
// estimate moving — a usage report recalibrated the chars→token ratio — not a shorter history
// (every path that shrinks the conversation re-arms the whole ladder through rearmFill), so the
// rungs the reading fell under re-arm silently: the model was told the higher figure already, and
// a "50" at 74% would only repeat it lower. A reading AT the fired rung is the same climb and fires
// nothing.
func (l *turnLifecycle) noteFill(reached int) (fires bool) {
	fires = reached > l.fillRung
	l.fillRung = reached
	return fires
}

// rearmFill ends the current context-fill climb: every rung is armed again, so the next result the
// notice measures fires whichever rung its fill reaches, as the first result of a session does.
// Idempotent — a Step-driven host may roll the same Turn back twice.
func (l *turnLifecycle) rearmFill() { l.fillRung = 0 }

// turnSnapshot is the serializable half of the lifecycle — the fields a Session snapshot carries
// (state.go's agentState) and restore puts back whole. The latches (wrapUp, compactSat,
// compactFailed, fillRung, lastFault) and exchangeTurns are deliberately absent: a snapshot is
// taken at a quiescent boundary, and what they recorded belongs to the conversation the snapshot
// replaces.
type turnSnapshot struct {
	index         int
	inExchange    bool
	exchangeStart int
	pendingInput  *domain.UserInput
}

// snapshot returns the serializable half of the lifecycle for Agent.encodeState.
func (l *turnLifecycle) snapshot() turnSnapshot {
	return turnSnapshot{
		index:         l.index,
		inExchange:    l.inExchange,
		exchangeStart: l.exchangeStart,
		pendingInput:  l.pendingInput,
	}
}

// setIndex moves the Turn counter and publishes it to the wire tap (publishedIndex) in one step,
// so the mirror never names a Turn the counter does not.
func (l *turnLifecycle) setIndex(n int) {
	l.index = n
	l.publishedIndex.Store(int64(n))
}

// restore puts a snapshot's lifecycle state back whole (Agent.restoreState — Resume onto a fresh
// Agent and RestoreSession onto a live one) and clears the latches that judged the conversation
// the snapshot replaces: a fold that faulted or saturated against the outgoing history says
// nothing about the incoming one, and the context-fill ladder climbed the conversation just
// swapped out, not this one. RestoreSession left the two fold latches standing before this verb
// owned the reset, so a session restored over a stood-down Agent stayed stood down.
func (l *turnLifecycle) restore(s turnSnapshot) {
	l.setIndex(s.index)
	l.inExchange = s.inExchange
	l.exchangeStart = s.exchangeStart
	l.pendingInput = s.pendingInput
	l.heldAdvice = nil // it was about the conversation the snapshot replaces
	l.reasoningStalled.Store(false)
	l.offRefused = false
	l.resetFoldLatches()
	l.rearmFill()
}

// reanchorAfterShrink repairs the cached Exchange boundary (S2) after a mid-Exchange history
// rewrite (a lab `HistoryRewriter`) dropped `dropped` messages, shifting the current Exchange's messages
// down: it shifts exchangeStart down by the delta, clamped to [conv.PrefixEnd()+1, conv.Len()], so
// AbortExchange still rolls back to this Exchange's boundary rather than over-dropping into the
// protected prefix or leaving orphaned tool results. The floor is just past the protected prefix +
// gap note (PrefixEnd()+1): after a truncation everything from there to Len is current-Exchange
// tail, so exchangeStart validly sits anywhere in that span. Only a shrink is repaired — a grow (no
// registered rewrite does this) would mis-shift, and on an Exchange-opening Turn a zero-drop clamp
// could wrongly push exchangeStart past the just-appended user message — so a non-positive `dropped`
// or an out-of-Exchange rewrite is a no-op. The cache + this repair are deliberate (ADR 0017 §2's
// recorded fallback): this very rewrite can drop the open Exchange's opening user message, so the
// boundary cannot be re-derived from the conversation — readers go through Agent.exchangeBoundary.
func (l *turnLifecycle) reanchorAfterShrink(dropped int) {
	if dropped <= 0 || !l.inExchange {
		return
	}
	l.exchangeStart = min(max(l.exchangeStart-dropped, l.conv.PrefixEnd()+1), l.conv.Len())
}

// anchorAtBridge re-anchors the cached Exchange boundary to the just-appended overflow bridge after
// a mid-Exchange emergency fold (ADR 0018), so AbortExchange rolls back to the folded prefix +
// summary rather than into the protected prefix. That repair is required, not optional: the boundary
// is a CACHED value (ADR 0017 §2's recorded fallback) precisely because a rewrite like the fold can
// drop the Exchange's opening user message, leaving nothing to re-derive it from. It mirrors
// reanchorAfterShrink, the S2 repair step() performs after a mid-Exchange history-rewrite shrink.
// No-op outside an Exchange.
func (l *turnLifecycle) anchorAtBridge() {
	if l.inExchange {
		l.exchangeStart = l.conv.Len() - 1
	}
}
