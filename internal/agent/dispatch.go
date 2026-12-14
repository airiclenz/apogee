package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/airiclenz/apogee/internal/console"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/sanitize"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/tasklist"
	"github.com/airiclenz/apogee/internal/tools"
	"github.com/airiclenz/apogee/internal/undo"
)

// dispatchOutcome reports whether a Turn's tool dispatch ran to completion or was cut short by a
// ctx cancellation, which settles it with every call answered.
type dispatchOutcome int

const (
	dispatchDone dispatchOutcome = iota
	// dispatchCancelled reports a call that ended on a ctx cancellation. It is only ever a slot's
	// own outcome, and the slot then already carries its cancelled result: a leaf the running or the
	// not-run text (cancelledWhileRunningContent, notRunCancelledContent), a delegation the cancel
	// reached before its child was built the not-started text (cancelledQueuedDelegationContent,
	// runDelegation). A delegation whose child
	// the cancel found running is not one: it is stopped and ends dispatchDone (runSubAgent).
	dispatchCancelled
	// dispatchSettled reports a cancel that reached the dispatch (ADR 0088 D1, D2): every call of
	// the reply now has a result in history — the finished calls their real results, a cancelled
	// leaf its cancelled result, a running delegation its stopped result, the calls never reached
	// the not-run result (commitNotRun) — so the Turn is kept, not rolled back (end()'s endSettled
	// row).
	dispatchSettled
	// dispatchConfinementUnavailable reports that a Confine subprocess call could not be
	// confined at run time (the Confiner returned ErrConfinementUnavailable). The call did NOT
	// run; the executor follows the verdict's precomputed fallback — a forced Approval gate
	// whose allow-continuation re-runs the call unconfined (Resolution D4;
	// confinement-execution-contract §4).
	dispatchConfinementUnavailable
)

// dispatchTools runs each requested tool call through the pre-tool-exec reactions, the Approval
// gate, execution, and the post-tool-result reactions — appending each result to the
// conversation as a tool message and emitting the observability events. Approval is
// consulted here, AFTER the stream has closed (the §6 #6 resolution: stream fully, then
// gate), so a blocking Approver never holds an open Upstream connection.
//
// A reply's calls are PARTITIONED first (ADR 0039 decision 11): the leaf tools run first, in
// their emitted order and one at a time (dispatchGroup at width 1), and the sub_agent delegations
// run after them as one group, at the width fanOutWidthFor snapshots for that reply. The order is
// a property of the reply alone, not of the bound server's fan-out width, so the same reply
// produces the same history whether the group then runs concurrently or serially — a write a
// child depends on lands before any child starts, and the model maps results back by call ID
// either way. A fan_out call stays in the leaf group: it runs a whole Workflow at its own width
// (runWorkflowCall), so it never takes a slot in the delegations' pool and the fan-out ceiling
// never counts it. So does a sub_agent call this Agent runs in the background (ADR 0094 D6,
// delegationRequest.background): it is answered at once, so it is no member of the round either.
// Between the two, a group of two or more delegations is announced to the Driver
// (announceSubAgentGroup), so the members a serial group has not reached yet are known from the start.
//
// A cancel is answered where it lands, and every answer keeps the Turn whole: dispatchSettled
// (ADR 0088). One that reaches a leaf call ends the leaf group there — its cancelled call's result
// and the not-run result for its calls never reached — and dispatchTools adds the not-run result for
// every delegation of the reply. One that reaches the delegation group commits every slot of it in
// call order (dispatchGroup): a finished child its report, a running child its stopped result, a
// child not yet started the not-started result. Every other failure — an unknown tool, a
// denied call, a tool error, a recovered tool panic — becomes an error tool-result the
// model sees on the next Turn, and dispatch continues to the next call (ADR 0007).
func (a *Agent) dispatchTools(ctx context.Context, turn int, calls []domain.ToolCall) dispatchOutcome {
	// Every call of the reply is answered by exactly one appendToolResult — a result, a refusal,
	// a cancel's not-run answer — so the count of results still to append starts at the reply's
	// width and each append takes one off it (freshResultBound shares the room left by it).
	a.turns.resultsToAppend = len(calls)
	leaves, delegations := partitionDispatch(calls, a.delegationOffer())
	if a.dispatchGroup(ctx, turn, 1, leaves) == dispatchSettled {
		// A leaf took the cancel, so no delegation of this reply ever started: each is answered
		// not-run, in emitted order, and the Turn is kept whole.
		a.commitNotRun(turn, delegations)
		return dispatchSettled
	}
	width := a.fanOutWidthFor(delegations)
	a.announceSubAgentGroup(turn, len(delegations), width)
	return a.dispatchGroup(ctx, turn, width, delegations)
}

// announceSubAgentGroup emits the SubAgentGroupEvent for a reply's delegation group of two or more,
// before the first of them is prepared, and nothing for a smaller one: a lone delegation is no wave.
// It is called from dispatchTools alone — never dispatchGroup, which runs the leaf group too — with
// the very width the group then runs at. size is capped at the fan-out ceiling when one is set
// (refusePastCeiling refuses every call past it before it starts), so the event counts the members
// that will run.
func (a *Agent) announceSubAgentGroup(turn, size, width int) {
	if size < 2 {
		return
	}
	if ceiling := a.fanOutCeiling(); ceiling > 0 {
		size = min(size, ceiling)
	}
	a.cfg.Events.Emit(domain.SubAgentGroupEvent{EventBase: a.base(turn), Size: size, Width: width})
}

// partitionDispatch splits a reply's calls into the leaf tools and the sub_agent delegations,
// each group keeping its emitted order (ADR 0039 decision 11). It is a pure function of the
// call list and offer — this Agent's delegationOffer, of which only background (whether a sub_agent
// call may run in the background) is read, answered by the caller: nothing about the bound server,
// the depth, or the cap reaches it, so the dispatch ORDER a reply produces is fixed even when the
// fan-out width is not. A sub_agent call that runs in the background is a leaf (isDelegationCall,
// ADR 0094 D6), and so is one marked Malformed, which is answered with its parse error and spawns
// nothing.
func partitionDispatch(calls []domain.ToolCall, offer delegationOffer) (leaves, delegations []domain.ToolCall) {
	for _, call := range calls {
		if isDelegationCall(call, offer) {
			delegations = append(delegations, call)
			continue
		}
		leaves = append(leaves, call)
	}
	return leaves, delegations
}

// seatsAreSplit reports whether calls put children on BOTH Delegation seats, given the target
// latched for the whole group. A call lands on the session server when it ASKED for it and when
// nothing is latched to route it anywhere else; every other call lands on the Sub-agent server. So
// a split needs a latched target and at least one explicit `run_on: "session"` beside at least one
// call that is not one — which is why an unrouted session, a session under `sub-agents-choice:
// fixed`, and every depth below the first can never be split, and never pay for the classification.
//
// The seat is read exactly as runSubAgent reads it, through the same two gates: the roster must
// have PUBLISHED `run_on` for the argument to mean anything, and an unparseable value is not a seat
// at all. It differs only in what it does with a bad one — that call is refused before it spawns
// (subagent.go), so counting it as the configured seat here can only mis-size a group by one slot
// it will never use, where an error would abandon a whole reply's fan-out over one malformed
// argument.
func (a *Agent) seatsAreSplit(calls []domain.ToolCall, target *DelegationTarget) bool {
	offer := a.delegationOffer()
	if target == nil || !offer.seatChoice {
		return false
	}
	var onSession, onSubAgentsServer bool
	for _, call := range calls {
		if parseDelegationRequest(call, offer).askedSeat() == seatSession {
			onSession = true
			continue
		}
		onSubAgentsServer = true
	}
	return onSession && onSubAgentsServer
}

// allAskedSession reports whether EVERY call in the reply EXPLICITLY asked for the session seat.
// The explicitness is the whole point: delegationRequest.askedSeat answers seatConfigured for a
// call that named no seat and for one whose argument does not parse, and neither is an ask — both
// land wherever the configured default routes them, which with a target latched is the Sub-agent
// server. So a reply mixing an explicit `run_on: "session"` with an unnamed call is not an
// all-session reply and is sized by the ordinary rule.
func (a *Agent) allAskedSession(calls []domain.ToolCall) bool {
	offer := a.delegationOffer()
	for _, call := range calls {
		if parseDelegationRequest(call, offer).askedSeat() != seatSession {
			return false
		}
	}
	return true
}

// ----------------------------------------------------------------------------
// The per-call pipeline (ADR 0039 — Parallel agents)
// ----------------------------------------------------------------------------
//
// Every tool call, leaf or delegation, crosses ONE pipeline of three phases. prepareCall carries a
// call from its ToolCallEvent through the pre-tool-exec Moment, the dispatch facts, the Resolution
// and the gate stage to a verdict — or to a final result when nothing may run. runCall executes
// the verdict: a leaf's run/gate/confine arm, or the child run inside its delegation's bracket
// (childBracket). commitCall lands the result: the audit record a delegation earns, the
// post-tool-result Moment, and the append into history. Width is the one parameter (dispatchGroup). At width 1 the
// three phases run per call, in emitted order — a call's result is in history before the next
// call's ToolCallEvent is emitted, the loop this dispatch has always been (ADR 0039 decision 1:
// a cap of 1 reproduces that behaviour exactly; decision 3: a child's own delegations run serially
// inline). Above 1 the group is prepared whole, run through a bounded pool, and committed whole,
// still in emitted order.
//
// The fan-out is deliberately NOT "run the whole pipeline on N goroutines": only the RUN phase is
// concurrent. Everything a call shares with its siblings — the pre-tool-exec Moment, the guardrail
// probe and the Resolution, the audit record, the post-tool-result Moment, and the append into
// history — stays on the dispatching goroutine, in emitted-call order, on either side of the
// pool. That is what keeps the Agent's own state (reactions, guards, conversation) single-goroutine
// while N children run, and what makes the resulting history DETERMINISTIC regardless of which
// child finishes first. A delegation group's cancellation is answered in the run phase — a
// running child is stopped and folded, one not yet started is settled unstarted — and the commit
// phase then lands every slot as it always does, so no finished child's report is lost (ADR 0088
// D2). A leaf's cancellation is answered at its own commit instead: the call commits its cancelled
// result and the group ends there (ADR 0088 D1). Either way the Turn is settled. dispatchTools
// hands the pool delegations only — the leaf group always runs at width 1 — but the phases
// themselves are blind to a call's kind, which is what makes a call's disposition a property of
// the call alone and never of the width its group happened to run under.

// dispatchSlot is one call's state as it crosses the pipeline: what prepareCall decided about the
// call before anything ran, what runCall produced, and how it ended. Each slot is written by
// exactly one goroutine at a time — the dispatching one in the prepare and commit phases, one
// pool worker in between — so a group's slice needs no lock.
type dispatchSlot struct {
	call    domain.ToolCall
	tool    domain.Tool
	verdict resolution
	// runID is the run id of the delegation this slot holds — minted by prepareCall before the
	// ToolCallEvent of a sub_agent call that is not run in the background (isDelegationCall), or by runDelegation for a call a pre-tool-exec
	// Reaction redirected into sub_agent — and "" for every leaf call. Every event about the
	// delegation carries it: the head ToolCallEvent and the ToolResultEvent (SpawnRunID), the
	// lifecycle phases, and, as the child's EventBase.RunID, everything the child emits.
	runID string
	// request is the call's sub_agent arguments, parsed once (parseDelegationRequest) right after
	// the pre-tool-exec Moment — so it reads the call a Reaction left behind — and the zero value for
	// every other call. Every reader after prepareCall takes it from here: whether the slot is a
	// delegation (isDelegation), the resolver's background fact, the bracket every delegation is
	// settled or run in (its task, seat, step cap and ledger label), and the background launch. The
	// reads before the Moment — the partition, the width and the head event's run id — parse the
	// raw call themselves.
	request delegationRequest
	// writeTarget is the call's classified write target — the resolved absolute path of a
	// workspace-scoped writer's target, "" for every other call — carried from the ladder's one
	// resolution to the commit point, so the ToolResultEvent is stamped from the same resolution
	// the ladder decided on. A slot that never resolved (a route before resolve()) carries "".
	writeTarget string
	result      domain.ToolResult
	// run marks a verdict left to execute — a leaf Run, Gate or Confine, or a Delegate whose
	// child still has to run. A refused (or unknown-tool, malformed, or hook-failed) slot already
	// holds its final result. The pool worker that SKIPS a delegation for a pending interjection
	// clears it too, so commitCall treats the skipped slot exactly as a refused one: no audit
	// record for a child that never ran.
	run bool
	// delegated marks a child that ran to a result: runCall sets it as the child returns, and
	// commitCall books the audit record it earns — on the dispatching goroutine, in call order.
	// A leaf's arms book their own record inside runCall (executeRun, executeGate, executeConfine),
	// per outcome rather than per kind, so commitCall never reads the verdict's kind.
	delegated bool
	// hookFailed marks a pre-tool-exec reaction failure, whose result is appended WITHOUT the
	// productivity signal and the post-tool-result reactions.
	hookFailed bool
	outcome    dispatchOutcome
	// widthNote is the group's delegation-width line (fanOutWidthNote), set on the LAST slot of a
	// group that ran wider than its width with every slot a real child, and empty everywhere else.
	// It is decided after the pool joins — only then is it known that no slot was skipped — and
	// appended at commit, so the audit record keeps the child's own result.
	widthNote string
}

// isDelegation reports whether the slot holds a delegation of the reply's tool round — a sub_agent
// call that does not run in the background (isDelegationCall) — read from the slot's request, so
// it answers for the call the pre-tool-exec Moment left behind.
func (s *dispatchSlot) isDelegation() bool {
	return isSubAgentCall(s.call) && s.request.blocking()
}

// dispatchGroup runs one group of calls through the pipeline, width at a time, and reports
// dispatchSettled when the user's cancel reached it — every one of its calls then answered — and
// dispatchDone otherwise. A LEAF call that ends on the cancel ends the group: it settles it
// (settleCancelledLeaf) with the not-run result for the calls after it. A DELEGATION never ends
// it: a child the cancel found running is stopped and folded (runSubAgent) and one it reached
// before starting takes the not-started result (settleCancelledDelegation, runDelegation), and each is
// committed in its turn like any other result (ADR 0088 D2).
//
// Width 1 is the per-call loop: prepare, run and commit each call before the next is looked at,
// so a call's result is in history before its successor's ToolCallEvent — the path every leaf
// group takes, and a delegation group's whenever fanOutWidthFor says 1 (cap < 2, a delegate, or a
// single call). The settle is keyed on the slot's kind, never on the width: a delegation that
// runs at width 1 is settled exactly as a pooled one is. Above 1 the whole group is prepared —
// the calls within the fan-out ceiling to a verdict, the calls past it to their refusal
// (refusePastCeiling) — then run through a pool of width workers, then committed in emitted-call
// order, the cancel's settled slots included.
//
// A group wider than its width states that width once, on its last committed result
// (fanOutWidthNote) — decided here, after the join, because whether every slot ran is only known
// once the pool has dequeued them all: a slot the pool skipped for a pending interjection clears
// its run flag at dequeue, and such a group carries no width line at all. A group with a slot
// refused past the ceiling carries none either — the refusal already names the width.
//
// A ceiling-refused slot's delegate-ledger row is booked as prepareCall refuses it, by its bracket
// (refusePastCeiling, childBracket.neverStarted), at either width. In a pooled group every slot
// before it has already been prepared and its delegation reserved, and every delegation after it
// sits past the ceiling too, so the refused rows still number behind every slot that runs, in the
// model's own call order.
func (a *Agent) dispatchGroup(ctx context.Context, turn, width int, calls []domain.ToolCall) dispatchOutcome {
	if width <= 1 {
		for i, call := range calls {
			slot := a.prepareCall(ctx, turn, call, true, i, len(calls))
			if !a.settleCancelledDelegation(ctx, turn, &slot) {
				a.runCall(ctx, turn, &slot)
			}
			if slot.outcome == dispatchCancelled && slot.verdict.kind != resolveDelegate {
				a.settleCancelledLeaf(turn, &slot, calls[i+1:])
				return dispatchSettled
			}
			a.commitCall(ctx, turn, &slot)
		}
		return settledIfCancelled(ctx)
	}

	slots := make([]dispatchSlot, len(calls))
	for i, call := range calls {
		slots[i] = a.prepareCall(ctx, turn, call, false, i, len(calls))
		// The delegate ledger numbers a delegation by the order the model issued its calls in
		// (children.go): reserved here, in call order, before any worker can dequeue one — a
		// pool's dequeue order is its own, and runDelegation's bracket would otherwise take the
		// next index as each worker happens to reach it.
		if slots[i].verdict.kind == resolveDelegate {
			a.delegations.reserve(call.ID)
		}
		// And held as queued — stoppable before a worker takes it (StopChild) — from here, before
		// runPool's unbuffered send can hand any slot to a worker, so no pooled delegation is ever
		// unreachable between being prepared and being armed.
		if slots[i].run && slots[i].verdict.kind == resolveDelegate {
			a.children.queue(slots[i].runID)
		}
	}
	a.runPool(ctx, turn, width, slots)

	// Join first, commit after: a cancel has already been answered slot by slot in the run phase,
	// so every slot holds its result and the whole group lands in call order (ADR 0088 D2).
	if everySlotRan(slots) {
		slots[len(slots)-1].widthNote = fanOutWidthNote(len(slots), width)
	}
	for i := range slots {
		a.commitCall(ctx, turn, &slots[i])
	}
	return settledIfCancelled(ctx)
}

// settledIfCancelled is a group's outcome once every one of its calls is committed: dispatchSettled
// when the user's cancel has reached the dispatch — the Turn is then kept as it stands and ends
// there (end()'s endSettled row) — and dispatchDone otherwise.
func settledIfCancelled(ctx context.Context) dispatchOutcome {
	if ctx.Err() != nil {
		return dispatchSettled
	}
	return dispatchDone
}

// prepareCall carries one call as far as it can go WITHOUT running anything: it surfaces the
// ToolCallEvent, fires the pre-tool-exec Moment, answers the dispatch facts, and computes the
// call's Resolution and gate verdict. A call marked Malformed (its arguments were not a JSON
// object) skips the pre-tool-exec Moment — a reaction would be reshaping arguments the model never
// managed to send — and is answered as a dispatch fact below. Everything here touches Agent-wide state (the armed
// Reactions, the guardrails, the loop view), which is why it runs on the dispatching goroutine —
// for every call of a pooled group before any child starts.
//
// One consequence of the pooled shape is deliberate and worth naming: siblings are resolved
// against the SAME guardrail state, so a delegation cannot observe a breaker its sibling tripped.
// Concurrent calls cannot see each other's outcomes by construction — that is what concurrent
// means — and the shared read-only dangerous-action floor still re-fires on every call a child
// actually makes (ADR 0013 D3).
//
// index and group are the call's position within its group and the group's size — for a
// delegation, its index among the reply's delegations in emitted order — which is what the
// fan-out ceiling is keyed on (refusePastCeiling): the check sits right after the pre-tool-exec
// Moment, at both widths, so every call past the ceiling still surfaces its ToolCallEvent and
// fires its Moment, then takes its refusal on its own row in every Driver. It runs BEFORE the
// pre-emption check, so pre-emption decides only among the calls the ceiling let through.
//
// preempt says whether a pending user message pre-empts a delegation HERE — the width-1 rule,
// where a delegation about to be reached is the one about to start — rather than at the pool's
// dequeue (runPool). Either way the check sits after pre-tool-exec and before the lookup, so a
// skipped delegation is never looked up, resolved, gated or audited, and a leaf is never skipped.
//
// The dispatch facts answered before resolve() run in this order: the registry miss (an unknown
// tool is a dispatch fact — short-circuiting it keeps a withheld tool, e.g. sub_agent at the
// depth bound, resolving as an unknown tool, un-audited; Resolution D8), then a Malformed call
// (malformedArgumentsResult — a tool the mode withdrew still gets this answer, since the lookup is
// the registry's), then arguments whose keys fold together (collidingArgumentKeysResult), then one
// key answered twice with different values (repeatedArgumentKeysResult). All four produce a final
// slot: the Approver is never consulted, no gate key is ever minted, nothing runs, and the
// circuit-breaker records nothing. The Malformed call is the one audited pre-resolve fact
// (answerMalformedCall emits its AuditEvent); the other three are unaudited.
//
// The Resolution is computed once (resolve(), resolution.go) from the facts resolutionInput
// gathers — the registry lookup, the always-on guardrails (tightened, for a git_commit, by the
// commit-secrets shadow-index pre-check in secretsguard.go), the effective mode, the caps probe,
// and the one on-disk write-target check — and the gate stage then folds the user's gate
// reactions into it: a deny refuses the call, an ask forces the Approver, an allow leaves the
// ladder's verdict standing (gate.go). Between the two, an escalated git call meets the
// escalation trust guard (refuseUntrustedEscalation, escalationguard.go), whose refusal stands
// ahead of any gate, and a call the verdict will run confined whose `workdir` lies outside the
// workspace is refused before its gate (refuseConfinedWorkdirEscape, ADR 0114) — an approval
// could not make that run succeed. This function holds no ladder, guard-tier or demote
// decision of its own: resolve() decides, and a Refuse is carried out here because it has
// nothing to run; every other verdict is runCall's.
func (a *Agent) prepareCall(
	ctx context.Context,
	turn int,
	call domain.ToolCall,
	preempt bool,
	index, group int,
) dispatchSlot {
	// A delegation's run id is minted BEFORE its head event, so the ToolCallEvent that opens the
	// delegation already carries the id every later event about it will (dispatchSlot.runID).
	var runID string
	if isDelegationCall(call, a.delegationOffer()) {
		runID = a.runIDs.mint()
	}
	a.cfg.Events.Emit(domain.ToolCallEvent{EventBase: a.base(turn), Call: call, ResolvedPath: a.resolvedPath(call), SpawnRunID: runID})

	// The pre-tool-exec Moment: reactions reshape the pending call through the shared
	// ToolCallEdit, so their edits compose and the pipeline executes what the cascade left behind.
	// A Malformed call never fires it (see the doc above).
	if call.Malformed == nil {
		if _, err := a.fire(ctx, domain.MomentPreToolExec, domain.NewToolCallEdit(&call)); err != nil {
			// A pre-tool-exec reaction faulted: an error result, nothing run, and no postlude, rather
			// than a call run against a half-applied decision.
			return dispatchSlot{
				call:       call,
				runID:      runID,
				result:     errorToolResult(call.ID, "pre-tool-exec reaction failed"),
				hookFailed: true,
			}
		}
	}

	slot := dispatchSlot{call: call, runID: runID}
	if isSubAgentCall(call) {
		// Parsed AFTER the Moment, once: everything below reads the arguments a Reaction left, from
		// the slot (dispatchSlot.request).
		slot.request = parseDelegationRequest(call, a.delegationOffer())
	}
	if a.refusePastCeiling(turn, index, group, &slot) {
		return slot
	}
	if preempt && a.preemptDelegation(turn, &slot) {
		return slot
	}

	tool, ok := a.lookupTool(call.Tool)
	if !ok {
		slot.result = a.unknownToolResult(call)
		return slot
	}
	if call.Malformed != nil {
		slot.result = a.answerMalformedCall(turn, call)
		return slot
	}
	if result, refused := collidingArgumentKeysResult(call); refused {
		slot.result = result
		return slot
	}
	if result, refused := repeatedArgumentKeysResult(call); refused {
		slot.result = result
		return slot
	}

	guard := a.tightenForStagedSecrets(ctx, call, a.guards.PreExecute(call, tool, a.guardExemptions()))
	input := a.resolutionInput(tool, call, guard)
	input.backgroundSubAgent = slot.request.background
	slot.tool, slot.writeTarget = tool, input.writeTarget
	if refusal, refused := a.refuseUntrustedEscalation(ctx, input); refused {
		// The escalation trust guard (escalationguard.go): an escalated git line over a
		// repo-local transport-trust setting, a line that moves first, or a config read that
		// failed is refused before any gate — nothing for a user or a rule to answer.
		slot.verdict = refusal
		slot.result = a.executeRefuse(turn, call, refusal)
		return slot
	}
	verdict := resolve(input)
	if refusal, refused := a.refuseConfinedWorkdirEscape(input, verdict); refused {
		// Taken before applyGates, so a gate reaction's ask on a Confine is refused the same way:
		// no Approver is consulted over a run that would fail on its workdir.
		slot.verdict = refusal
		slot.result = a.executeRefuse(turn, call, refusal)
		return slot
	}
	slot.verdict = a.applyGates(ctx, turn, call, verdict)
	if slot.verdict.kind == resolveRefuse {
		// The guard hard-refuse, the depth-bound refusal, a Plan-mode write, a nil-Approver gate,
		// and a gate reaction's deny (gate.go): the one verdict with nothing to run.
		slot.result = a.executeRefuse(turn, call, slot.verdict)
		return slot
	}
	slot.run = true
	return slot
}

// preemptDelegation is the one rule by which a queued user message pre-empts a delegation that
// has not started: when the slot is a delegation (isDelegationCall — a background sub_agent call
// is answered at once and never skipped, ADR 0094 D6) and a message is waiting for this Agent's
// boundary (interjectionPending), the slot is settled through its bracket at once
// (childBracket.neverStarted, unstartedSkipped) — the skip result, its finished phase alone and its
// delegate-ledger row, `skipped` with no cause, at the index its pooled group reserved for it, else
// the next fresh one at width 1 — its run flag is cleared so commitCall books no audit record for a
// child that never ran, and true is returned. A leaf tool is never pre-empted — it runs to its result
// whatever is waiting at the boundary — and the predicate is read ONCE per slot, here, and never
// again: a child that has started is never affected, and a slot skipped stays skipped even if the
// message is withdrawn.
func (a *Agent) preemptDelegation(turn int, slot *dispatchSlot) bool {
	if !slot.isDelegation() || !a.interjectionPending() {
		return false
	}
	slot.run = false
	slot.result = a.openBracket(turn, slot.call, slot.request, &slot.runID, &a.delegations).neverStarted(unstartedSkipped())
	return true
}

// refusePastCeiling is the one rule by which a reply's fan-out is bounded (ADR 0039, amended
// 2026-09-20, and by ADR 0094 D6): when the slot is a delegation (isDelegationCall — a background
// sub_agent call is never counted) sitting at or past the fan-out ceiling in its group — index
// counts from 0, so the first `ceiling` delegations in emitted order run as they always have — the
// slot is settled through its bracket at once (childBracket.neverStarted, unstartedPastCeiling):
// the ceiling refusal, its finished phase alone and its delegate-ledger row, `refused` with the
// refusal's head line as its cause, booked here because the call never reaches runDelegation; the
// run flag is cleared, so no audit record is booked, and true is returned. A leaf tool is never
// counted or refused, whatever its group holds, and a ceiling of 0 (rounds 0) refuses nothing.
//
// The overflow is REFUSED rather than held back and re-issued by the engine (owner, 2026-09-20):
// the coordinator that asked for more than the ceiling is told so in its own results, in the same
// words every time, and decides what to delegate again once the round it did get has reported.
// The rounds and the stated width are read once, here, so the text names the very ceiling that
// refused the call; whether fan_out is on this Agent's live menu (offersTool — in Plan, only with
// a scratch dir set) is read here too, so the pointer to it is offered only to a model that can
// act on it.
func (a *Agent) refusePastCeiling(turn, index, group int, slot *dispatchSlot) bool {
	if !slot.isDelegation() {
		return false
	}
	rounds, width := a.cfg.Delegation.FanOutRounds, a.statedDelegationWidth()
	ceiling := fanOutCeilingOf(rounds, width)
	if ceiling <= 0 || index < ceiling {
		return false
	}
	refusal := fanOutCeilingResult(slot.call.ID, group, rounds, width, a.offersTool(tools.FanOutToolName))
	slot.run = false
	slot.result = a.openBracket(turn, slot.call, slot.request, &slot.runID, &a.delegations).neverStarted(unstartedPastCeiling(refusal))
	return true
}

// runCall executes one prepared slot's verdict and leaves the result and outcome on the slot; a
// slot that already holds its final result is left untouched. It is the ONE phase a pool runs off
// the dispatching goroutine, so nothing here touches Agent-wide state a sibling could be touching
// at the same time: a leaf's arm records its own audit tail — per outcome, as it always has — and
// dispatchTools hands the pool delegations only. A delegation's record is the commit phase's
// (delegated), because the child ran under a verdict this Agent's guards must be told about in
// call order.
//
// resolve() answers a sub_agent call with Delegate or Refuse and nothing else (its row 2: a
// Tier-2 force is deliberately not applied to a delegation) — Workflow for one run in the
// background — so the leaf arms below never see one; it answers a fan_out call with Workflow or
// Refuse on the same row. A Workflow runs in the leaf
// group, on the dispatching goroutine, and books its own audit record as a leaf arm does.
func (a *Agent) runCall(ctx context.Context, turn int, slot *dispatchSlot) {
	if !slot.run {
		return
	}
	switch slot.verdict.kind {
	case resolveDelegate:
		slot.result, slot.outcome = a.runDelegation(ctx, turn, slot)
		// The record is owed only for a child that ran: one the cancel reached before it was
		// built commits its not-started result with none.
		slot.delegated = slot.outcome != dispatchCancelled
	case resolveWorkflow:
		slot.result, slot.outcome = a.runWorkflowCall(ctx, turn, slot)
	case resolveGate:
		slot.result, slot.outcome = a.executeGate(ctx, turn, slot.tool, slot.call, slot.verdict)
	case resolveConfine:
		slot.result, slot.outcome = a.executeConfine(ctx, turn, slot.tool, slot.call, slot.verdict)
	default: // resolveRun
		slot.result, slot.outcome = a.executeRun(ctx, turn, slot.tool, slot.call, slot.verdict)
	}
}

// commitCall lands one finished slot: the audit record a delegation that ran earns, the
// post-tool-result Moment, and the append into history — the same sequence, in the same order,
// for every call at every width. Running it on the dispatching goroutine, one slot at a time in
// emitted-call order, is what makes a pooled group's history independent of completion order.
//
// A hook-failed slot is appended alone — no productivity signal, no post-tool-result reactions —
// because no decision was ever reached about the call. A refused slot was already recorded by
// executeRefuse in the prepare phase, a leaf by its own arm in the run phase, and a slot the pool
// skipped for a pending interjection never ran and records nothing.
//
// Once the user's cancel has reached the dispatch, a slot is appended without the post-tool-result
// Moment, as settleCancelledLeaf appends a cancelled leaf: the Turn is being settled, and no
// reaction can run under the cancelled context. The audit record a child that ran earns is still
// booked (ADR 0088 D2).
func (a *Agent) commitCall(ctx context.Context, turn int, slot *dispatchSlot) {
	// Output redaction, once more, before anything below reads the result (adr-0076-amend-1210):
	// a leaf's result was redacted as it ran (executeToolDemotable), but a delegation's and a
	// workflow call's reach here straight from their runs, so the audit record, the
	// post-tool-result Reactions, the model and the session record all read the redacted text.
	slot.result = redactResult(slot.result, a.liveSecretValues())
	room := a.requestRoom()
	a.turns.commitRoom = &room
	defer func() { a.turns.commitRoom = nil }()
	if slot.hookFailed {
		a.appendToolResult(turn, room, slot.call, slot.runID, slot.result, "", nil)
		return
	}
	if slot.delegated {
		a.recordExecuted(turn, slot.call, slot.verdict.auditDecision, slot.verdict.auditReason, slot.result)
	}
	if slot.widthNote != "" {
		// The group's width line, appended AFTER the audit record so the record keeps the child's
		// own result, and as the last line of the BODY — the SeatFallbackNote precedent — so the
		// user-steered trailer stays the result's final line where both apply (ADR 0063 D3).
		slot.result.Content = withBodyNote(slot.result.Content, slot.widthNote)
	}
	if ctx.Err() != nil {
		a.appendToolResult(turn, room, slot.call, slot.runID, slot.result, slot.writeTarget, nil)
		return
	}
	advised := a.firePostToolResult(ctx, slot.call, &slot.result)
	a.appendToolResult(turn, room, slot.call, slot.runID, slot.result, slot.writeTarget, advised)
}

// cancelledWhileRunningContent is the whole tool result of a leaf call the user's cancel ended while
// it executed, and notRunCancelledContent the whole tool result of one the cancel reached before it
// executed — at its Approval gate, before its tool was started, or never reached at all (ADR 0088
// D1). Both are constants because each is the model's only account of what became of the call:
// the same words every time, so the next request tells a call that may have done part of its work
// from one that did none.
const (
	cancelledWhileRunningContent = "cancelled by the user while it ran"
	notRunCancelledContent       = "not run: cancelled by the user"
)

// settleCancelledLeaf lands a leaf call that ended on the user's cancel and answers the calls of
// its group the cancel kept from starting (ADR 0088 D1). The cancelled slot carries its result
// already — the arm that saw the cancel wrote the running or the not-run text — and it commits
// through appendToolResult alone: no post-tool-result Moment and no audit record, since no
// decision about a finished call is left to make. rest are then answered not-run (commitNotRun).
func (a *Agent) settleCancelledLeaf(turn int, slot *dispatchSlot, rest []domain.ToolCall) {
	a.appendToolResult(turn, a.requestRoom(), slot.call, slot.runID, slot.result, slot.writeTarget, nil)
	a.commitNotRun(turn, rest)
}

// commitNotRun answers each call a cancel kept from starting with the not-run result, in emitted
// order. Each call's ToolCallEvent is surfaced first — the dispatch never reached the call, so
// nothing has announced it — so a Driver pairs the result with a row of its own rather than
// reading it as an orphan; nothing else of the pipeline runs for it. One request room serves every
// append of the run: nothing between them moves the standing render or the Budget.
func (a *Agent) commitNotRun(turn int, calls []domain.ToolCall) {
	if len(calls) == 0 {
		return
	}
	room := a.requestRoom()
	for _, call := range calls {
		a.cfg.Events.Emit(domain.ToolCallEvent{EventBase: a.base(turn), Call: call, ResolvedPath: a.resolvedPath(call)})
		a.appendToolResult(turn, room, call, "", errorToolResult(call.ID, notRunCancelledContent), "", nil)
	}
}

// fanOutWidthNoteFormat is the ONE structural fact a fan-out states to the parent model about HOW
// its group ran: when a reply asked for more delegations than the width the group ran under, the
// slots past the width — up to the fan-out ceiling, past which a slot is refused instead
// (refusePastCeiling) — waited for a worker, so their results arrived after the others finished,
// and the model reading the burst of results as "all at once" would be reading a fact that is not
// so. It is stated exactly once per group, as the last line of the group's LAST committed result's
// body, and only for a group whose every slot actually ran (fanOutWidthNote's caller): a group with
// a skipped, refused or hook-failed slot did not run N delegations, so the count would be a lie —
// and a group with a ceiling-refused slot has already had its width named by the refusal.
//
// Engine-composed and no steering (ADR 0023 2026-08-25 amendment): the line reports the width the
// group actually ran under — the once-per-reply snapshot fanOutWidthFor took at dispatch — and
// says nothing about what the model should do with it. It is deliberately not the orientation
// block's number: the width a group RAN at can change per reply (a mixed-seat group takes the
// smaller cap, a target that dropped mid-session), while the width the orientation block's
// Delegation bounds STATE is the latched-per-seat statedDelegationWidth — moved only by the
// human's doors and a cap's first statement (ADR 0069 decision 6 as superseded in part
// 2026-09-20) — so this line is the account of the run and that bullet the promise before it. The
// arguments are K (the delegations past the width), N (the group's size) and W (the width).
const fanOutWidthNoteFormat = "[%d of this group's %d delegations ran after the others finished — the width is %d]"

// fanOutWidthNote renders the delegation-width line for a group of `group` delegations that ran
// `width` at a time, or "" when the group fit inside the width and no delegation waited.
func fanOutWidthNote(group, width int) string {
	if group <= width {
		return ""
	}
	return fmt.Sprintf(fanOutWidthNoteFormat, group-width, group, width)
}

// everySlotRan reports whether each slot of a group reached the pool and ran a child: no refusal,
// no unknown tool, no hook failure, no interjection skip. Only such a group's width line counts
// real delegations, so it is the gate on stating one at all.
func everySlotRan(slots []dispatchSlot) bool {
	for i := range slots {
		if !slots[i].run || slots[i].hookFailed {
			return false
		}
	}
	return true
}

// runPool drives every slot that still needs running through width worker goroutines, one call
// each, and returns once all of them have reached a boundary. The workers pull indices off one
// channel, so width is a true concurrency bound rather than a goroutine count: a group of nine
// under a cap of three is three children at a time, three times over.
//
// ctx is handed to every child unchanged, so a cancel reaches all of them at once and each
// unwinds at its own next boundary; the join below is what "the pool waits" means. A child's
// failure is ITS result and nothing more — no sibling is cancelled (ADR 0039 decision 4).
//
// The dequeue is also where the user's cancel reaches a pooled delegation no worker has taken yet
// (settleCancelledDelegation): it is settled unstarted, while every child already
// running is stopped at its own boundary (runSubAgent).
//
// The dequeue is where a queued user message PRE-EMPTS a pooled group (preemptDelegation): a
// delegation dequeued while a message waits for the boundary is not run at all — it takes the
// skip result and only a finished phase, at once, so a Driver's row leaves "scheduled"
// immediately — while every child already started runs to its boundary untouched. Dequeue is
// the pooled counterpart of the width-1 rule, where prepareCall pre-empts the delegation the
// instant it is reached: at either width the delegation about to START is the one skipped. The
// dequeue is also where the human's stop reaches a delegation still waiting for a worker
// (stopQueuedDelegation, ADR 0086 D4): a slot marked stopped is settled unstarted, ahead of the
// pre-emption check, and its siblings run on (runPooledSlot).
func (a *Agent) runPool(ctx context.Context, turn, width int, slots []dispatchSlot) {
	jobs := make(chan int)
	var wg sync.WaitGroup
	for w := 0; w < width; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				a.runPooledSlot(ctx, turn, &slots[i])
			}
		}()
	}
	for i := range slots {
		if slots[i].run {
			jobs <- i
		}
	}
	close(jobs)
	wg.Wait()
}

// runPooledSlot is one pool worker's handling of the slot it dequeued: a delegation the human
// stopped while it waited is settled unstarted (stopQueuedDelegation), then one dequeued after the
// user's cancel (settleCancelledDelegation), then one a queued message pre-empts
// (preemptDelegation), and anything else runs. The slot's queued entry is forgotten once it has
// settled, whichever way it went.
func (a *Agent) runPooledSlot(ctx context.Context, turn int, slot *dispatchSlot) {
	defer a.children.unqueue(slot.runID)
	if a.stopQueuedDelegation(turn, slot) || a.settleCancelledDelegation(ctx, turn, slot) ||
		a.preemptDelegation(turn, slot) {
		return
	}
	a.runCall(ctx, turn, slot)
}

// settleCancelledDelegation settles a delegation the user's cancel reached before its child started
// — dequeued by a pool worker, or reached by the width-1 loop, after the cancel (ADR 0088 D2):
// nothing is built or run, it is settled through its bracket at once (childBracket.neverStarted,
// unstartedCancelled) — the not-started result (cancelledQueuedDelegationContent), its finished
// phase alone and its delegate-ledger row, `cancelled`, booked here since the call never reaches
// runDelegation — and its run flag is cleared so commitCall books no audit record. True is returned
// for a slot it settled; a leaf, a slot with nothing left to run, and any slot while the context is
// live are left alone.
func (a *Agent) settleCancelledDelegation(ctx context.Context, turn int, slot *dispatchSlot) bool {
	if ctx.Err() == nil || !slot.run || slot.verdict.kind != resolveDelegate {
		return false
	}
	slot.run = false
	slot.result = a.openBracket(turn, slot.call, slot.request, &slot.runID, &a.delegations).neverStarted(unstartedCancelled())
	return true
}

// stopQueuedDelegation settles a pooled delegation the human stopped before a worker took it (ADR
// 0086 D4): read at the dequeue under the registry's lock (childRegistry.dequeue), a marked slot
// runs nothing and folds nothing. It is settled through its bracket at once
// (childBracket.neverStarted, unstartedStopped) — the stopped-unstarted result, its finished phase
// alone and its delegate-ledger row, `stopped`, at the index its group reserved for it, booked here
// since the call never reaches runDelegation — and its run flag is cleared so commitCall books no
// audit record for a child that never ran. True is returned for a stopped slot.
func (a *Agent) stopQueuedDelegation(turn int, slot *dispatchSlot) bool {
	if slot.runID == "" || !a.children.dequeue(slot.runID) {
		return false
	}
	slot.run = false
	slot.result = a.openBracket(turn, slot.call, slot.request, &slot.runID, &a.delegations).neverStarted(unstartedStopped())
	return true
}

// stoppedQueuedDelegationContent is the whole tool result of a pooled delegation the human stopped
// before it started (stopQueuedDelegation). It takes the unstarted results' shape — error-shaped,
// under the same `sub-agent not started:` head as the pre-emption and the fan-out ceiling — so a
// Driver and the model read every unstarted kind alike, and it is a constant because it is the
// model's only account of a child that never ran.
const stoppedQueuedDelegationContent = "sub-agent not started: the user stopped it before it started; delegate again if the task is still needed"

// cancelledQueuedDelegationContent is the whole tool result of a delegation the user's cancel of the
// whole Turn reached before its child started (settleCancelledDelegation, runDelegation; ADR 0088
// D2): error-shaped under the same `sub-agent not started:` head as every other unstarted kind, so
// a Driver reads it as a delegation that never ran rather than a child's own failure, and a constant
// because it is the model's only account of that child.
const cancelledQueuedDelegationContent = "sub-agent not started: the user cancelled the turn before it started; delegate again if the task is still needed"

// skippedDelegationContent is the whole tool result a delegation pre-empted by a queued user
// message carries. It is a constant because it is the model's only account of a child that never
// ran: the same words every time, so the model can tell a skip from a child's own failure and
// decide whether to delegate again once it has read the message.
const skippedDelegationContent = "sub-agent not started: the user sent a message while this group was running; delegate again if the task is still needed"

// fanOutCeilingResultFormat is the whole tool result a delegation refused past the reply's fan-out
// ceiling carries (refusePastCeiling), in the pre-emption result's shape — the same `sub-agent not
// started:` head, so a Driver and the model read the two unstarted kinds alike — and a constant
// format for the pre-emption's reason: it is the model's only account of a child that never ran,
// so it says the same thing every time and names every number the model needs to act on it. The
// arguments are N (the reply's delegations), C (the ceiling), R (the rounds), W (the width the
// ceiling is R rounds of) and C again (how many of the N ran).
const fanOutCeilingResultFormat = "sub-agent not started: this reply fanned out %d delegations and the ceiling is %d (%d rounds × width %d) — the first %d ran; delegate the rest again once their results are in"

// fanOutCeilingFanOutPointer closes the ceiling refusal while fan_out is on the refusing Agent's
// roster: fan_out runs one brief over a whole list of items as a Workflow (ADR 0087), so a model
// that hit the per-reply ceiling is told where the larger fan-out lives. Without fan_out the
// refusal stays exactly fanOutCeilingResultFormat — a pointer to a tool the model cannot call
// would teach it a lie about its own menu.
const fanOutCeilingFanOutPointer = " — for more items, use " + tools.FanOutToolName

// fanOutCeilingResult renders the ceiling refusal for one call of a reply of `group` delegations, the
// ceiling computed by the one formula that refused it (fanOutCeilingOf), ending with
// fanOutCeilingFanOutPointer when fanOutOffered says fan_out is on the roster.
func fanOutCeilingResult(callID string, group, rounds, width int, fanOutOffered bool) domain.ToolResult {
	ceiling := fanOutCeilingOf(rounds, width)
	content := fmt.Sprintf(fanOutCeilingResultFormat, group, ceiling, rounds, width, ceiling)
	if fanOutOffered {
		content += fanOutCeilingFanOutPointer
	}
	return errorToolResult(callID, content)
}

// interjectionPending answers whether a user message is waiting for this Agent's next boundary —
// the one predicate that decides a delegation about to start is skipped instead. It is one rule
// for every depth: at the top level it is the host's Config.InterjectionPending seam (nil ⇒ never),
// and on a delegate (isDelegate) it is this child's own mailbox (children.go) holding a message
// sent now (InterjectChildNow), because such a message waits on that child's grandchildren exactly
// as the human's now message waits on its children; an ordinary one waits for the wave.
func (a *Agent) interjectionPending() bool {
	if a.isDelegate() {
		return a.mailbox.hasNowPending()
	}
	if a.cfg.InterjectionPending == nil {
		return false
	}
	return a.cfg.InterjectionPending()
}

// runDelegation drives the sub_agent recursion point (a nested Agent) to its boundary inside the
// delegation's bracket (childBracket), opened here on this Agent's delegate ledger with the slot's
// request (dispatchSlot.request), the arguments the pre-tool-exec Moment left: started as the
// child is reached — the instant a pool worker dequeues it, or the instant the width-1 loop arrives
// at it, which is what makes a slot-less delegation observably queued rather than silently pending
// — and finished, carrying the result, as the child returns (domain.SubAgentPhaseEvent). A child
// the user's cancel found running returns its stopped result like any other (runDelegate); a call
// the cancel reached before its child was built returns dispatchCancelled with the not-started
// result (cancelledQueuedDelegationContent), carried on its finished phase like every other (ADR
// 0088 D2, superseding ADR 0075 decision 12) — the slot commits it, so no delegation ends without
// a result.
//
// The recover that keeps a child's panic from crossing a pool worker's top frame — which would
// take the process down with it — is the bracket's (childBracket.run), inside every caller's
// chain, so the per-child fault boundary ADR 0007 promises is the child's boundary at every width:
// a recovered child becomes an error tool-result its sibling and the parent Exchange survive (ADR
// 0039 decision 4). runDelegate keeps its own defensive depth check too — belt-and-braces with the
// resolver's depth-bound row and the withheld-tool floor (ADR 0013 defence in depth) — so the
// bound holds even if the call is reached by another route. The audit record is NOT booked here:
// it is commitCall's, on the dispatching goroutine (dispatchSlot.delegated).
//
// The slot's run id is the child's (dispatchSlot.runID): the bracket reads and writes it through
// the slot. A slot that reaches here without one — a call a pre-tool-exec Reaction redirected INTO
// sub_agent after its ToolCallEvent went out unminted — is minted one by the bracket before the
// started phase (childBracket.mintRunID), so every event of the delegation itself still carries an
// id and commitCall stamps it on the result; only its head event lacks it, and a reader falls back
// to (depth, call id) there.
func (a *Agent) runDelegation(ctx context.Context, turn int, slot *dispatchSlot) (domain.ToolResult, dispatchOutcome) {
	b := a.openBracket(turn, slot.call, slot.request, &slot.runID, &a.delegations)
	result, end := a.runDelegate(ctx, b, a.ownDelegateSite())
	return result, end.dispatchOutcome()
}

// emitSubAgentPhase surfaces one delegation lifecycle boundary. The event is stamped with the
// CHILD's identity — one level deeper than this Agent, under the child's run id and the spawning
// call's id — rather than with the emitting parent's, so it carries the same run identity as the
// events the child itself emits and names the tool-call block an observer attaches it to.
//
// runDelegation brackets every child with the started/finished pair whatever width it ran under,
// so nothing that runs is ever left looking queued. A delegation skipped for a pending
// interjection, refused past the reply's fan-out ceiling, reached by the cancel or stopped while
// queued reports a finished phase alone (childBracket.neverStarted): it never started.
//
// The caller fills what the phase carries — Phase, and Result on a finished one, StepCap and
// CapRequested on a started one (delegationRequest.stepCap) — and this stamps the identity and the moment, At,
// read from the Agent's injected clock so every phase of every caller is timed in one place.
func (a *Agent) emitSubAgentPhase(turn int, call domain.ToolCall, runID string, event domain.SubAgentPhaseEvent) {
	event.EventBase = a.childBase(turn, call.ID, runID)
	event.At = a.now()
	a.cfg.Events.Emit(event)
}

// emitSubAgentNamed surfaces the ONE rename a generated delegation name produces (ADR 0068) — and
// the one other rename the engine makes, the name a CONTINUED delegation inherits from the capped
// run it picks up (runSubAgent, plan 2026-09-18 - 00, P6), announced for the new spawn id. It is
// stamped exactly as emitSubAgentPhase stamps a lifecycle boundary — the CHILD's identity, one
// level deeper than this Agent, under the child's run id and the spawning call's id — because a reader applies the
// rename to the run those events opened, which under a fan-out is one member of several. Turn is
// the parent Turn the spawning call belongs to, read on the dispatch goroutine and handed in, so
// the naming goroutine touches no loop state of its own.
//
// It is the naming act's whole wire presence: no usage, no tokens, no Turn of its own. The call
// that produced the name is neither a Reaction nor an Exchange (ADR 0022 addendum), so nothing
// else about it belongs on the stream.
func (a *Agent) emitSubAgentNamed(turn int, callID, runID, name string) {
	a.cfg.Events.Emit(domain.SubAgentNamedEvent{EventBase: a.childBase(turn, callID, runID), Name: name})
}

// childBase is the EventBase of an event this Agent emits ABOUT one of its delegations rather than
// about itself: the child's identity — one level deeper, under the child's run id and the spawning
// call's id — which is the stamp every event the child itself emits carries.
func (a *Agent) childBase(turn int, callID, runID string) domain.EventBase {
	base := a.base(turn)
	base.Depth++
	base.CallID = callID
	base.RunID = runID
	return base
}

// collidingArgumentKeysPrefix and collidingArgumentKeysAdvice are the two halves of the ONE
// wording a call refused for colliding argument keys carries. They are constants because the
// refusal is the model's only signal about what to do differently: it must name the offending
// spellings and prescribe the single fix, in the same words every time, so a retry loop can
// recognise it rather than re-emit the same call.
const (
	collidingArgumentKeysPrefix = "invalid arguments: "
	collidingArgumentKeysAdvice = " name the same parameter — spell each argument once"
)

// collidingArgumentKeysMessage is the error result text for a call whose argument keys fold
// together, listing each colliding group as domain.CollidingArgumentKeys rendered it.
func collidingArgumentKeysMessage(groups []string) string {
	return collidingArgumentKeysPrefix + strings.Join(groups, ", ") + collidingArgumentKeysAdvice
}

// collidingArgumentKeysResult is the refusal itself, in the one shape prepareCall needs: the error
// result for a call whose argument object names one parameter twice under different key cases,
// and false for every ordinary call. It is answered in the prepare phase, before resolve(), so a
// delegation that reaches a pool is refused exactly as a lone call is — the refusal never depends
// on the bound server's Parallel agents cap.
//
// Arguments that do not parse at all are NOT this rule's business: domain.CollidingArgumentKeys
// reports that as an error, and it is left to the tool's own decodeToolArgs, which can name the
// parameters the tool actually has.
func collidingArgumentKeysResult(call domain.ToolCall) (domain.ToolResult, bool) {
	groups, err := domain.CollidingArgumentKeys(call.Arguments)
	if err != nil || len(groups) == 0 {
		return domain.ToolResult{}, false
	}
	return errorToolResult(call.ID, collidingArgumentKeysMessage(groups)), true
}

// repeatedArgumentKeysPrefix and repeatedArgumentKeysAdvice are the two halves of the ONE wording a
// call refused for a repeated argument key carries. Like the colliding pair above they are
// constants because the refusal is the model's only signal about what to do differently: it must
// name the keys it answered twice and prescribe the single fix, in the same words every time, so a
// retry loop can recognise it rather than re-emit the same call.
const (
	repeatedArgumentKeysPrefix = "invalid arguments: repeated with different values: "
	repeatedArgumentKeysAdvice = " — spell each argument once"
)

// repeatedArgumentKeysMessage is the error result text for a call whose argument object answers one
// parameter twice with two different values, listing each repeated key as domain.RepeatedArgumentKeys
// rendered it.
func repeatedArgumentKeysMessage(names []string) string {
	return repeatedArgumentKeysPrefix + strings.Join(names, ", ") + repeatedArgumentKeysAdvice
}

// repeatedArgumentKeysResult is the refusal for the neighbouring malformation: ONE spelling given
// two DIFFERENT answers (`{"task":A,…,"task":B}`), where stdlib JSON's last-wins hands the executor
// one of them and the model wrote both. That is not a call anyone can read one way either — the
// pane, the dangerous-action guard and the allow-for-session digest all take the last value while
// the model meant its first — so it is refused before resolve() in the same shape as
// collidingArgumentKeysResult, and for the same reason: the prepare phase answers it at every
// width, so a disposition never depends on the bound server's Parallel agents cap.
//
// A BYTE-IDENTICAL repeat is deliberately not this rule's business: domain.RepeatedArgumentKeys
// reports no group for it, and last-wins for an exact duplicate stays the pinned contract every
// reader already shares. Arguments that do not parse at all are not either — that is reported as an
// error and left to the tool's own decodeToolArgs, which can name the parameters the tool has.
func repeatedArgumentKeysResult(call domain.ToolCall) (domain.ToolResult, bool) {
	names, err := domain.RepeatedArgumentKeys(call.Arguments)
	if err != nil || len(names) == 0 {
		return domain.ToolResult{}, false
	}
	return errorToolResult(call.ID, repeatedArgumentKeysMessage(names)), true
}

// resolutionInput assembles the facts resolve() decides from for one call: the effective mode,
// the resolved tool, the guardrail verdict, the LIVE confine-to-workspace flag (read through
// ConfineToWorkspace() under its lock, so a /confine toggle from the UI lands on the next call
// exactly as a Shift+Tab mode change does), the backend caps probe, the precomputed on-disk
// write-target check (the one I/O-tainted fact — resolve() does
// none), whether a terminal call asks to escalate (escalationRequested), the sub-agent depth bound, whether an Approver is configured, and the confinement box
// a Confine verdict would run inside. It is dispatch's fact-gathering; the verdict logic lives
// entirely in resolve(). The two facts it never gathers are set by its caller on what this returns:
// workflowScriptDir, since only runScriptCall (recipe.go) knows a call is a recipe's script stage,
// and backgroundSubAgent, since only prepareCall holds the call's parsed request
// (dispatchSlot.request).
func (a *Agent) resolutionInput(tool domain.Tool, call domain.ToolCall, guard security.PreCheck) resolutionInput {
	target := a.classifyWriteTarget(tool, call)
	return resolutionInput{
		mode:                   a.effectiveMode(),
		call:                   call,
		tool:                   tool,
		guard:                  guard,
		confineToWorkspace:     a.ConfineToWorkspace(),
		fsConfineAvailable:     a.fsConfinementAvailable(),
		writeTargetInWorkspace: target.inFence,
		writeTargetInScratch:   target.inScratch,
		writeEscapeTarget:      target.escape,
		writeTarget:            target.real,
		escalationRequested:    escalationRequested(call),
		scratchDir:             a.ScratchDir(),
		atDepthBound:           a.depth >= a.maxDepth(),
		maxDepth:               a.maxDepth(),
		wrapUpOutput:           a.wrapUpOutput(),
		writesWrapUpOutput:     tool.Name() == tools.WriteFileToolName && target.real == a.outputTarget,
		approverPresent:        a.cfg.Approver != nil,
		box:                    a.confinementBox(),
	}
}

// escalationRequested reports whether call is a `terminal` call that sets `unconfined: true` — the
// model asking to run it outside the workspace confinement (ADR 0113 decision 1). It reads the
// call's own arguments only (no I/O), through stdlib JSON as every reader of them does, so the key
// matches in any case the executor's decode would accept. Anything but a JSON true — the flag
// absent, false, a string, arguments that do not decode — is no request, and leaves the call on its
// ordinary row. Whether the request changes the verdict is resolve()'s to decide (escalationGated).
func escalationRequested(call domain.ToolCall) bool {
	if call.Tool != shellToolName {
		return false
	}
	var args struct {
		Unconfined bool `json:"unconfined"`
	}
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return false
	}
	return args.Unconfined
}

// confinedWorkdirEscalationRemedy follows a confined `terminal` call's out-of-root workdir refusal
// where escalation is offered (offersEscalation, ADR 0113 decision 2): the one route that runs the
// command in that directory, on the user's approval.
const confinedWorkdirEscalationRemedy = " — to run it in that directory, call terminal again with " +
	"`unconfined: true` and a `justification` for the user to approve"

// workdirArgument is the one argument of an execution tool's call the confined-workdir check reads.
type workdirArgument struct {
	Workdir string `json:"workdir"`
}

// refuseConfinedWorkdirEscape reports the refusal the call in input earns when verdict will run it
// confined (runsConfined) and its `workdir`, resolved confined by the call's own tool
// (workdirResolver — terminal, console_open, python_exec), lies outside the workspace: the workdir
// follows the call's fence (ADR 0114), so that run would only fail on it, and asking the user first
// would put a question whose yes cannot help. The refusal carries the tool's own error — the
// ErrPathEscape sentence and why this call is fenced — and, for a `terminal` call where escalation
// is offered, the escalation route (confinedWorkdirEscalationRemedy); console_open and python_exec
// have no such route, so their refusal stops at the tool's error. It is built as gateRefusal builds
// its own: a fresh Refuse carrying the verdict's audit metadata, so the call's audit trail records
// it. Any other call — one that runs unconfined, a tool that resolves no workdir, arguments that do
// not decode, a workdir inside the workspace or one that fails for another reason (left for the
// tool to answer) — returns false.
func (a *Agent) refuseConfinedWorkdirEscape(input resolutionInput, verdict resolution) (resolution, bool) {
	if !runsConfined(verdict) {
		return resolution{}, false
	}
	resolver, ok := input.tool.(workdirResolver)
	if !ok {
		return resolution{}, false
	}
	var args workdirArgument
	if err := json.Unmarshal(input.call.Arguments, &args); err != nil {
		return resolution{}, false
	}
	_, err := resolver.ResolveWorkdir(args.Workdir, true)
	if !errors.Is(err, security.ErrPathEscape) {
		return resolution{}, false
	}
	reason := err.Error()
	if input.call.Tool == shellToolName && a.offersEscalation() {
		reason += confinedWorkdirEscalationRemedy
	}
	return resolution{
		kind:          resolveRefuse,
		reason:        reason,
		auditDecision: verdict.auditDecision,
		auditReason:   verdict.auditReason,
	}, true
}

// runsConfined reports whether verdict executes its call inside the confinement box: a Confine, or
// the forced Gate a Tier-2 look upgraded a Confine leaf into (confineOnAllow), whose allow runs
// boxed all the same.
func runsConfined(verdict resolution) bool {
	return verdict.kind == resolveConfine || (verdict.kind == resolveGate && verdict.confineOnAllow)
}

// wrapUpOutput is the path resolve's wrap-up row keys on: the delegation's `output_path` as its
// spawning call spelled it, on the wrap-up Turn that kept write_file for it (wrapUpWriter), and ""
// on every other call — an ordinary Turn, a wrap-up whose menu was withdrawn wholesale, or a
// wrap-up whose spawn named no path (Agent.outputPath is "" there) — so the row is inert
// everywhere the narrowing is not in force.
func (a *Agent) wrapUpOutput() string {
	if !a.turns.wrappingUp() {
		return ""
	}
	if _, ok := a.wrapUpWriter(); !ok {
		return ""
	}
	return a.outputPath
}

// confinementBox is the box every per-call consumer builds from: Config.ConfinementBox() — the
// single fold of the Confine* fields — over the LIVE scratch dir rather than the construction
// seed, read through ScratchDir() under its lock. That one substitution is what makes the box
// handed to each tool call carry the CURRENT session's scratch path: the host moves the dir at a
// session boundary (SetScratchDir) and the very next call is fenced to the new session's scratch,
// exactly as a mode or /confine change lands on the next call.
func (a *Agent) confinementBox() domain.ConfinementBox {
	return a.confinementBoxOf(a.cfg)
}

// confinementBoxOf is confinementBox over cfg — the live Config, or the copy a session advise run
// was built with (sessionAdviseCaller) — with the same live scratch-dir substitution.
func (a *Agent) confinementBoxOf(cfg domain.Config) domain.ConfinementBox {
	cfg.ScratchDir = a.ScratchDir()
	return cfg.ConfinementBox()
}

// confinement is the one place the Agent builds a domain.Confinement handle: confiner and box,
// plus the host-side git config read the spawner runs before a confined child starts
// (ReadGitConfig), bound to the Agent's own gitHost so that read resolves and fences git through
// the same Host as every other git the Agent runs (gitexec.Host.ChildConfigReader).
//
// The confiner is a parameter, not a.cfg.Confiner: a sync reaction is confined by the Config its
// caller was built with (syncPermitCtx), which a Rebind may since have replaced on the live Agent.
func (a *Agent) confinement(confiner domain.Confiner, box domain.ConfinementBox) domain.Confinement {
	return domain.Confinement{
		Confiner:      confiner,
		Box:           box,
		ReadGitConfig: a.gitHost.ChildConfigReader(box),
	}
}

// errConfinementUnavailable is what syncPermitCtx answers when the operator asked for workspace
// confinement and the host cannot provide it: there is no permit to mint, so the reaction's
// command is never spawned. It is the sync lane's one refusal, and it is deliberately a plain
// sentence — it reaches the user through the Driver's report line, where "the host has no
// confinement backend" is the whole of what they can act on.
var errConfinementUnavailable = errors.New("workspace confinement is unavailable on this host")

// syncPermitCtx returns ctx wrapped with the domain.SubprocessPermit a USER-ORIGIN SYNC reaction —
// class advise or gate — spawns its command under, or the refusal that stops the spawn
// (docs/design/confinement-execution-contract.md §10.4). The Confiner and the box's Confine* cells
// are read off cfg, the Config the caller runs under (runSyncArgv); the confinement flag and the
// scratch dir are read live, each under its own lock. It is the engine's ONE minting site: no
// other Moment's reactions carry a permit, so every other spawn stays on the contract's refusal
// default (the post-response cascade's Auto-only row was retired 2026-09-15 — no shipped Reaction
// spawns there). The one observe-lane command that spawns under it is an adopted repo reaction's
// `run:` (RunProjectReaction, ADR 0104 §8), which takes this same row rather than a second one. Its
// row:
//
//	| confine-to-workspace | fs caps     | installed                                    |
//	|----------------------|-------------|----------------------------------------------|
//	| off                  | —           | permit, nil Confinement (unfenced)           |
//	| on                   | available   | permit carrying the workspace box, and the   |
//	|                      |             | matching Confinement handle for the funnel   |
//	| on                   | unavailable | nothing — errConfinementUnavailable          |
//
// The MODE is not a term. A user's sync reaction is the user's own configuration rather than
// anything the model chose, so the ladder — which exists to bound what the MODEL may reach — has
// no verdict to give about it, and the reaction fires in Plan exactly as it fires in Auto (ADR 0076
// D8). What is left of the ladder's row is the fence itself: with `confine-to-workspace` on the
// command runs inside the same box a subprocess tool would have been confined to, and a host that
// cannot build that box gets no unfenced fallback.
//
// The Confinement handle is installed BESIDE the permit because the two are read by different
// halves of the funnel: tools.RunHookSubprocess resolves argv[0] against the box on ctx
// (ConfinementFromContext) and internal/subprocess confines the cmd from it, while the permit is
// the authorisation the spawn itself is checked against.
func (a *Agent) syncPermitCtx(ctx context.Context, cfg *domain.Config) (context.Context, error) {
	if !a.ConfineToWorkspace() {
		return domain.WithSubprocessPermit(ctx, domain.SubprocessPermit{}), nil
	}
	if !canConfineFS(cfg.Confiner) {
		return nil, errConfinementUnavailable
	}
	conf := a.confinement(cfg.Confiner, a.confinementBoxOf(*cfg))
	ctx = domain.WithSubprocessPermit(ctx, domain.SubprocessPermit{Confinement: &conf})
	return domain.WithConfinement(ctx, conf), nil
}

// writeEscapeCtx returns ctx carrying the domain.WriteEscapePermit this verdict authorises, or ctx
// unchanged when it authorises none (ADR 0049). It is the write-time analogue of syncPermitCtx:
// the ladder's answer for a write that lands outside the workspace reaches the shared write funnel
// as a context token, because the funnel is one os.Root-pinned rule that cannot otherwise tell an
// approved escape from an unapproved one.
//
// The permit names ONE resolved absolute path — the writeTarget.Real this call classified as, which
// is the same path the approval pane disclosed — for the duration of this one execution. Dispatch
// invents nothing here: the target rides the verdict, resolve() sets it only on the Run and Gate
// kinds ADR 0049 names, and an empty target installs nothing at all, leaving today's
// workspace-pinned fence governing byte-for-byte.
func writeEscapeCtx(ctx context.Context, verdict resolution) context.Context {
	if verdict.writeEscapeTarget == "" {
		return ctx
	}
	return domain.WithWriteEscapePermit(ctx, domain.WriteEscapePermit{Real: verdict.writeEscapeTarget})
}

// executeRun runs a Run verdict directly — no Approval, no Confine — and records it. It is also
// the shared "run it now" tail for an approved Gate and an approved runtime-demote re-run, both
// of which run unconfined once the human has authorised the call.
//
// Being that one tail is what makes it the single minting point for the write-escape permit
// (writeEscapeCtx): every in-process write that may land outside the workspace — the approved
// gate, the "I am the sandbox" cell, the declared writable path — passes through here, and
// nothing that was refused or denied ever does.
//
// A Run the resolver marked confineChildren also carries the Confinement handle, so a subprocess
// apogee's OWN in-process tool spawns — the workspace-scoped writers' git staging — is fenced by
// the same box a subprocess call would have been Confined in. The box PARAMETER stays nil
// deliberately: it is what executeTool keys the D4 demote translation on, and an unconfinable
// child here is the staging's own best-effort skip, not a call to demote.
func (a *Agent) executeRun(ctx context.Context, turn int, tool domain.Tool, call domain.ToolCall, verdict resolution) (domain.ToolResult, dispatchOutcome) {
	ctx = writeEscapeCtx(ctx, verdict)
	if verdict.confineChildren {
		ctx = domain.WithConfinement(ctx, a.confinement(a.cfg.Confiner, verdict.box))
	}
	result, outcome := a.executeTool(ctx, turn, tool, call, nil /* no confinement box */)
	if outcome == dispatchCancelled {
		return result, dispatchCancelled
	}
	a.recordExecutedTrip(turn, call, verdict, result)
	return result, dispatchDone
}

// executeGate routes a Gate verdict through the Approver and, if allowed, runs it — confined
// when the leaf it upgraded was a Confine.
// The resolver guarantees an Approver is present for a Gate (a gate with none is folded to a
// Refuse — Resolution D5), so nothing runs unapproved here. A forced gate skips the
// allow-for-session cache; a deny (or a nil Approver defensively) refuses the call.
//
// A DENIED forced gate carries the guard rule's Hint into its refusal text, which is the only
// place a Tier-2 rule's way out reaches the model: a forced look that ends in "no" is otherwise
// indistinguishable, to the model, from a human who simply declined this call.
//
// The confineOnAllow branch is a Tier-2 forced look on a call Auto would have Confined: approval
// decides WHETHER it runs, confinement decides WHERE, so the allow executes as the Confine would
// have — box installed, and a run-time ErrConfinementUnavailable following the verdict's own D4
// fallback. That asks the human a second time, by the demote gate, whether to run UNCONFINED; two
// prompts in the rare failure case is the honest shape, because the two questions are different.
func (a *Agent) executeGate(ctx context.Context, turn int, tool domain.Tool, call domain.ToolCall, verdict resolution) (domain.ToolResult, dispatchOutcome) {
	allowed, rules, outcome := a.approve(ctx, turn, call, verdict.force, verdict.cacheKey, verdict.reason, verdict.remedy)
	if outcome == dispatchCancelled {
		return errorToolResult(call.ID, notRunCancelledContent), dispatchCancelled
	}
	if len(rules) > 0 {
		// The audit trail says what cleared the call: no human answered it, a rule did.
		verdict.auditDecision = security.AuditAllowedByRule
		verdict.auditReason = allowRulesPhrase(rules)
	}
	if !allowed {
		// A denied gate the guard FORCED answers the model with the rule's way out appended,
		// so a small model reroutes to the sanctioned route instead of re-issuing rewrites of a
		// call the human just said no to (guardRefusalMessage does the same for a Tier-1
		// refusal). Every other gate — and a forced gate whose rule offers no Hint — keeps
		// today's bare sentence.
		denial := "tool call denied by approver"
		if verdict.hint != "" {
			denial += " — " + verdict.hint
		}
		result := errorToolResult(call.ID, denial)
		a.emitAudit(turn, call, verdict.auditDecision, verdict.auditReason, result)
		return result, dispatchDone
	}
	if len(rules) > 0 {
		// The tool learns that no human saw this call, so it can withhold what the pure matcher
		// that cleared it cannot see. A confineOnAllow gate is always forced and a rule answers no
		// forced gate, so the marker never reaches executeConfineFallback's demote run.
		ctx = domain.WithRuleAnswered(ctx)
		if slices.ContainsFunc(rules, func(r domain.AllowRule) bool { return r.Layer == domain.AllowRuleBuiltIn }) {
			// A built-in rule answered it: the line runs with git's hooks and program keys
			// neutralised, the hardening its narrow match was cut for (ADR 0115).
			ctx = domain.WithBuiltInRuleAnswered(ctx)
		}
	}
	if verdict.confineOnAllow {
		return a.executeConfine(ctx, turn, tool, call, verdict)
	}
	return a.executeRun(ctx, turn, tool, call, verdict)
}

// executeConfine runs a Confine verdict's subprocess inside the verdict's box. If the box
// cannot be established at run time (the subprocess tool returns ErrConfinementUnavailable
// rather than running unconfined), it follows the verdict's precomputed fallback instead of
// deciding anew — the runtime "confine if you can, gate if you can't" net (Resolution D4).
// The tool's own error, which executeToolDemotable hands back beside the result, travels with it.
func (a *Agent) executeConfine(ctx context.Context, turn int, tool domain.Tool, call domain.ToolCall, verdict resolution) (domain.ToolResult, dispatchOutcome) {
	result, outcome, demoteErr := a.executeToolDemotable(ctx, turn, tool, call, &verdict.box)
	if outcome == dispatchCancelled {
		return result, dispatchCancelled
	}
	if outcome == dispatchConfinementUnavailable {
		return a.executeConfineFallback(ctx, turn, tool, call, verdict, demoteErr)
	}
	a.recordExecutedTrip(turn, call, verdict, result)
	return result, dispatchDone
}

// executeConfineFallback carries out a Confine verdict's precomputed runtime-demote fallback
// (Resolution D4) after the box could not be established: it surfaces the demote event, then
// executes the fallback the resolver already chose — a forced Approval gate whose
// allow-continuation re-runs the call UNCONFINED (Approval is now the bound), or, when no
// Approver is configured, a Refuse. The executor follows the plan; it never decides.
//
// toolErr is the tool's ErrConfinementUnavailable error. A refusal or a denial carries what its
// text says beyond the sentinel (withConfineFailureDetail) after its own reason, so the model
// reads the tool's way to a fenced run — console_send's "close it and reopen it" — rather than a
// bare refusal it cannot act on. The approval prompt carries the fallback's generic demote reason
// and remedy, unless toolErr is a domain.ConfineDemoteError: then its own Reason and Remedy name
// the call's cause — console_send's "send to console N, which was opened unconfined" — in their
// place, since the host-incapacity wording would point the human at the wrong fix.
func (a *Agent) executeConfineFallback(ctx context.Context, turn int, tool domain.Tool, call domain.ToolCall, verdict resolution, toolErr error) (domain.ToolResult, dispatchOutcome) {
	a.cfg.Events.Emit(domain.ErrorEvent{
		EventBase: a.base(turn),
		Source:    call.Tool,
		Err:       "confinement unavailable at run time: demoting subprocess call to Approval",
	})

	fb := verdict.fallback
	if fb.kind == resolveRefuse {
		// No Approver: the subprocess could not be confined and no human could authorise the
		// unconfined run.
		result := errorToolResult(call.ID, withConfineFailureDetail(fb.reason, toolErr.Error()))
		a.emitAudit(turn, call, fb.auditDecision, fb.auditReason, result)
		return result, dispatchDone
	}

	reason, remedy := confineDemotePrompt(fb, toolErr)
	// The demote gate is forced, so no Allow rule can answer it.
	allowed, _, outcome := a.approve(ctx, turn, call, fb.force, fb.cacheKey, reason, remedy)
	if outcome == dispatchCancelled {
		return errorToolResult(call.ID, notRunCancelledContent), dispatchCancelled
	}
	if !allowed {
		result := errorToolResult(call.ID, withConfineFailureDetail(confineDemoteRefuseReason, toolErr.Error()))
		a.emitAudit(turn, call, fb.auditDecision, fb.auditReason, result)
		return result, dispatchDone
	}
	// Approval granted: re-run with NO confinement handle installed (the call already failed to
	// confine, and Approval is the bound the human granted).
	return a.executeRun(ctx, turn, tool, call, verdict)
}

// confineDemotePrompt is the Approval reason and remedy for a runtime-demote gate: the tool's own
// pair when toolErr is a domain.ConfineDemoteError carrying a Reason, else the fallback's.
func confineDemotePrompt(fb *resolution, toolErr error) (reason, remedy string) {
	var demote *domain.ConfineDemoteError
	if errors.As(toolErr, &demote) && demote.Reason != "" {
		return demote.Reason, demote.Remedy
	}
	return fb.reason, fb.remedy
}

// withConfineFailureDetail appends to reason what a tool's ErrConfinementUnavailable error text
// says beyond the sentinel itself, after the same " — " a forced gate's hint takes. An error that
// is the bare sentinel adds nothing, so a tool with nothing of its own to say leaves the reason
// exactly as it was.
func withConfineFailureDetail(reason, toolError string) string {
	detail := strings.TrimPrefix(toolError, domain.ErrConfinementUnavailable.Error())
	detail = strings.TrimSpace(strings.TrimPrefix(detail, ":"))
	if detail == "" {
		return reason
	}
	return reason + " — " + detail
}

// executeRefuse carries out a Refuse verdict: an error result plus the exact audit/event trail
// its source produces today (Resolution D8). A guard hard-refuse and a nil-Approver refuse
// carry the guard's pass-through audit decision, so they are recorded and surfaced; an
// unknown-tool (rejected before resolve) and a Plan-mode write refuse carry none, so they are
// neither.
func (a *Agent) executeRefuse(turn int, call domain.ToolCall, verdict resolution) domain.ToolResult {
	result := errorToolResult(call.ID, verdict.reason)
	if verdict.auditDecision != "" {
		a.emitAudit(turn, call, verdict.auditDecision, verdict.auditReason, result)
		a.cfg.Events.Emit(domain.ErrorEvent{EventBase: a.base(turn), Source: call.Tool, Err: verdict.reason})
	}
	return result
}

// guardRefusalMessage renders the model-facing reason a guardrail refused a call. A verdict
// that carries a Hint gets it appended — the way out, so the model reroutes instead of
// looping on rewrites of a reason it cannot satisfy. The circuit-breaker's Reason already
// names the breaker, so it renders as-is; a dangerous-action Reason is prefixed with the guard.
func guardRefusalMessage(guard security.PreCheck) string {
	msg := guard.Reason
	if guard.Audit != security.AuditCircuitTripped {
		msg = "refused by the dangerous-action guard: " + guard.Reason
	}
	if guard.Hint != "" {
		msg += " — " + guard.Hint
	}
	return msg
}

// lookupTool resolves a tool name against the resolved registry (nil registry ⇒ not found).
func (a *Agent) lookupTool(name string) (domain.Tool, bool) {
	if a.tools == nil {
		return nil, false
	}
	return a.tools.Lookup(name)
}

// offersTool reports whether name is on this Agent's live menu: registered, and not filtered out
// by Plan mode (toolMenu's filter — planOffers, or planOffersDelegation for the delegation seats).
func (a *Agent) offersTool(name string) bool {
	tool, ok := a.lookupTool(name)
	if !ok {
		return false
	}
	if a.Mode() != domain.ModePlan {
		return true
	}
	scratchSet := a.ScratchDir() != ""
	return planOffers(tool, scratchSet) || planOffersDelegation(tool, scratchSet)
}

// unknownToolResult renders the registry miss prepareCall answers with at every width, so a pooled
// group and a lone call can never word it differently: the former `unknown tool "<name>"`
// sentence, plus a ` — did you mean: <name>` clause when a
// registered name is a near miss of the one the model wrote (tools.ClosestToolName). The clause is
// data for the model's next call, never a re-route: nothing runs here. It matters only with the
// tool-call repair Floor guard off (the guard answers an unknown name before dispatch sees it),
// which is exactly when a model gets no other pointer back to the menu.
func (a *Agent) unknownToolResult(call domain.ToolCall) domain.ToolResult {
	message := fmt.Sprintf("unknown tool %q", call.Tool)
	if a.tools != nil {
		registered := a.tools.All()
		names := make([]string, 0, len(registered))
		for _, tool := range registered {
			names = append(names, tool.Name())
		}
		if closest := tools.ClosestToolName(names, call.Tool); closest != "" {
			message += " — did you mean: " + closest
		}
	}
	return errorToolResult(call.ID, message)
}

// malformedRawPreviewRunes is how much of a Malformed call's raw argument text its answer quotes
// back to the model: enough to see where the JSON broke, without echoing a runaway payload.
const malformedRawPreviewRunes = 200

// answerMalformedCall answers a call marked Malformed and books its AuditEvent with the
// AuditMalformedArguments decision, the parse error as the reason. The call is never executed,
// so the circuit-breaker records nothing for it.
func (a *Agent) answerMalformedCall(turn int, call domain.ToolCall) domain.ToolResult {
	result := malformedArgumentsResult(call)
	a.emitAudit(turn, call, security.AuditMalformedArguments, call.Malformed.Err.Error(), result)
	return result
}

// malformedArgumentsResult is the error result a Malformed call is answered with:
// `arguments were not valid JSON (<parse error>); you sent: <raw>`, raw cut to
// malformedRawPreviewRunes runes and marked with "…" when cut. The call must carry the marker.
func malformedArgumentsResult(call domain.ToolCall) domain.ToolResult {
	raw := call.Malformed.Raw
	if clamped := sanitize.ClampRunes(raw, malformedRawPreviewRunes); clamped != raw {
		raw = clamped + "…"
	}
	return errorToolResult(call.ID, fmt.Sprintf("arguments were not valid JSON (%s); you sent: %s", call.Malformed.Err, raw))
}

// approve consults the Approver for a Gate verdict, returning whether the call may run. It
// honours allow-for-session — remembered for the rest of the Session under the verdict's
// cacheKey — unless force is set: a forced gate (a Tier-2 speed-bump or a runtime demote) is a
// per-call event, not a pre-allowable convenience. reason and remedy feed the Approval prompt —
// the why, and (only where the condition is one the user can lift) the way out; both come off
// the verdict, so dispatch invents neither. It reports dispatchCancelled if ctx is cancelled
// while the human deliberates.
//
// The memory those allows land in is the SESSION's, not this Agent's: it lives on the Approver
// seam every agent in the tree shares (sessionAllows — internal/agent/approvalcache.go), so a
// sub-agent never re-asks for something the human already granted anywhere in the tree. Dispatch
// only READS it, on the silent fast path below — a remembered allow runs the call with no prompt
// and no ApprovalEvent, exactly as it always has. The WRITES belong to the seam, which is also the
// only place that can catch the twin: a duplicate request already queued behind the very prompt
// that allowed its key.
//
// The request names the asking agent's delegated task (empty at depth 0 — a.task) and, when the
// delegation carried one — or the out-of-band namer generated one for it (ADR 0068) — its short
// name, read under the lock through displayName because that rename can land while this very
// prompt is being built. A prompt raised during a fan-out may be one of several queued behind each
// other and "which agent is asking" is otherwise unanswerable
// from the call alone (ADR 0039 decision 12). The queueing
// itself is the Approver seam's (queuedApprovals): from here a gate is one blocking call whatever
// the siblings are doing.
//
// The resolver only produces a Gate when an Approver is configured (a gate with none is a
// Refuse — Resolution D5), so the nil-Approver guard below is defensive: it refuses rather than
// dereferencing a nil Approver, never running unapproved.
//
// An ordinary gate an effective Allow rule covers is answered by the rule in the Approver's place
// (ADR 0096 §3; allowRulesCovering): the call runs, the decided phase alone is announced with
// Decision ApprovalAllowedByRule and the rules on it — nobody was waited on, but the call was
// cleared without the human and that stays observable — and rules reports them so the caller can
// book the audit and mark the call's context (domain.WithRuleAnswered). The test is `!force` and never the cache key, which is also empty for arguments
// that do not decode: force is what marks a Tier-2 speed-bump, a Reaction's `ask` and the runtime
// confine demote, and a rule answers none of them, exactly as the remembered allow-for-session
// does not. Auto's STATIC gate for a backend that cannot confine is not forced, so a rule answers
// it. A refusal never reaches here at all. The check runs on Agent.approve and nowhere else, so a
// background workflow's children are answered by it too: their gates come through here like any
// sub-agent's.
func (a *Agent) approve(ctx context.Context, turn int, call domain.ToolCall, force bool, cacheKey, reason, remedy string) (allowed bool, rules []domain.AllowRule, outcome dispatchOutcome) {
	if !force && sessionAllows(a.cfg.Approver).Allowed(cacheKey) {
		return true, nil, dispatchDone
	}
	if a.cfg.Approver == nil {
		return false, nil, dispatchDone
	}
	if !force {
		if covering := a.allowRulesCovering(ctx, call); len(covering) > 0 {
			a.cfg.Events.Emit(domain.ApprovalEvent{
				EventBase: a.base(turn),
				Phase:     domain.ApprovalDecided,
				Request:   a.approvalRequest(call, cacheKey, reason, remedy),
				Decision:  domain.ApprovalAllowedByRule,
				Rules:     covering,
			})
			return true, covering, dispatchDone
		}
	}

	// The request's CacheKey is what decides whether its answer may ever be remembered, and this
	// single mapping is the whole of that policy: an ordinary gate travels with its key, a forced
	// one travels with NOTHING. An empty key is the seam's "unrememberable decision" signal, so a
	// forced gate stays out of the memory in both directions — the read above and the seam's write.
	// Otherwise one "allow for session" on a Tier-2 speed-bump (or a runtime demote) would silently
	// pre-clear every later ordinary gate under the same key — for an MCP tool, every tool of that
	// server. A forced allow-for-session therefore behaves exactly as a plain ApprovalAllow: it
	// authorises this call only. The resolution carrying a cacheKey alongside force (the demote
	// fallback, resolution.go) is harmless precisely because the emptying happens here.
	sessionKey := cacheKey
	if force {
		sessionKey = ""
	}
	areq := a.approvalRequest(call, sessionKey, reason, remedy)

	// The gate is announced BEFORE the Approver is consulted, because the consultation blocks for
	// as long as the human takes: an observer that only saw the decided phase would learn about
	// the wait only once it was over. Both phases carry the same request (domain.ApprovalPhase).
	a.cfg.Events.Emit(domain.ApprovalEvent{EventBase: a.base(turn), Phase: domain.ApprovalRequested, Request: areq})

	decision, err := a.cfg.Approver.Approve(ctx, areq)
	if err != nil {
		if ctx.Err() != nil {
			return false, nil, dispatchCancelled
		}
		a.cfg.Events.Emit(domain.ErrorEvent{EventBase: a.base(turn), Source: "loop", Err: domain.ApproverErrorPrefix + err.Error()})
		return false, nil, dispatchDone
	}

	a.cfg.Events.Emit(domain.ApprovalEvent{EventBase: a.base(turn), Phase: domain.ApprovalDecided, Request: areq, Decision: decision})
	switch decision {
	// The two allows are one branch here: whether this verdict is also REMEMBERED was settled by
	// the CacheKey above and acted on by the seam, so all dispatch has left to read from either is
	// "the call may run".
	case domain.ApprovalAllowForSession, domain.ApprovalAllow:
		return true, nil, dispatchDone
	default: // ApprovalDeny or any unknown verdict — refuse
		return false, nil, dispatchDone
	}
}

// approvalRequest is the ApprovalRequest one gate on call presents, its CacheKey already the
// sessionKey approve settled (empty for a forced gate).
func (a *Agent) approvalRequest(call domain.ToolCall, sessionKey, reason, remedy string) domain.ApprovalRequest {
	// How far the "allow for this session" answer reaches beyond the call this request paints: an
	// MCP gate's memory is keyed at SERVER grain, so one yes clears every sibling tool of that
	// server (ADR 0012). A gate whose answer is remembered NOWHERE discloses no grant, and the
	// sessionKey approve empties for a forced gate is exactly that condition — a forced
	// allow-for-session behaves as a plain allow, so claiming the server grain on that pane would
	// over-state what the yes does.
	grantAlias, serverGrant := a.mcpServerGrant(call)
	if sessionKey == "" {
		grantAlias, serverGrant = "", false
	}

	return domain.ApprovalRequest{
		Tool:         call.Tool,
		Arguments:    call.Arguments,
		Reason:       reason,
		Remedy:       remedy,
		SubAgentTask: a.task,
		SubAgentName: a.displayName(),
		CacheKey:     sessionKey,
		// What that CacheKey's grain means for the human's answer: false on every request whose
		// allow authorises no more than the call above, which is all but an MCP server's
		// (domain.ApprovalRequest.MCPServerGrant).
		MCPServerGrant: serverGrant,
		MCPServerAlias: grantAlias,
		// Where the write really lands, when that is not where the argument says: the one fact
		// this request carries that the model did not write, and the reason the pane can no
		// longer be shown a path the executor will not use (domain.ApprovalRequest.ResolvedPath).
		ResolvedPath: a.resolvedPath(call),
		// What the call reaches beyond what its arguments name, in the TOOL's own line — the
		// second fact on this request the model did not write. Empty for every tool that
		// declares no scope, which is all but one of them (domain.ApprovalRequest.Scope).
		Scope: a.approvalScope(call),
	}
}

// posixShellReporter is the optional interface a `terminal` tool states its shell through
// ((*tools.Terminal).POSIXShell): whether the line goes to a POSIX shell the Allow-rule matcher
// can read. A tool that does not state it is matched by no rule.
type posixShellReporter interface {
	POSIXShell() bool
}

// allowRulesCovering is the effective Allow rules (allowRuleSet) that answer call, in first-use
// order, or nil when none does (ADR 0096 §2). An MCP server's call is answered by a rule naming its
// alias (the mcpServerGrant marker, so a rule clears exactly the grain an allow-for-session would)
// — for a repo-defined server, only a rule adopted in that project (ADR 0104 §10);
// a `terminal` line by the rules the word-prefix matcher reports every simple command covered by,
// read from the call's own command and workdir under the workspace root, and — only when no user
// or project rule covers it — by a built-in rule's stricter matcher (builtInRuleCovering, ADR
// 0115), which may read the repository's git config under ctx. Every other tool — file edits
// included — and an unknown one are answered by no rule.
func (a *Agent) allowRulesCovering(ctx context.Context, call domain.ToolCall) []domain.AllowRule {
	rules := treeAllowRules(a.cfg.Approver).load()
	if len(rules) == 0 {
		return nil
	}
	tool, ok := a.lookupTool(call.Tool)
	if !ok {
		return nil
	}
	if alias, isServer := mcpServerAlias(tool); isServer {
		return mcpRuleCovering(rules, alias, mcpServerIsProject(tool))
	}
	shell, isShell := tool.(posixShellReporter)
	if call.Tool != shellToolName || !isShell {
		return nil
	}
	var args struct {
		Command string `json:"command"`
		Workdir string `json:"workdir"`
	}
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return nil
	}
	site := security.AllowSite{Root: a.cfg.WorkspaceDir, Workdir: args.Workdir, IsPOSIXShell: shell.POSIXShell()}
	if covering := terminalRulesCovering(rules, args.Command, site); len(covering) > 0 {
		return covering
	}
	return a.builtInRuleCovering(ctx, rules, args.Command, site)
}

// mcpRuleCovering is the first MCP rule naming alias, or nil. An unnamed server's empty alias
// matches nothing: a rule's text is never empty (the loader refuses one). For a repo-defined server
// (project) only the Project config's rules are candidates (ADR 0104 §10): a global rule never
// covers it, even by name, and it is passed over BEFORE matching, so a global rule of the same
// alias listed first never hides the project one.
func mcpRuleCovering(rules []domain.AllowRule, alias string, project bool) []domain.AllowRule {
	for _, r := range rules {
		if project && r.Layer != domain.AllowRuleProject {
			continue
		}
		if r.Kind == domain.AllowRuleMCPServer && alias != "" && r.Text == alias {
			return []domain.AllowRule{r}
		}
	}
	return nil
}

// terminalRulesCovering is the user's and the project's terminal rules that cover every simple
// command of command at site, in first-use order, or nil when the line asks
// (security.MatchAllowRules). A built-in rule never reaches the word-prefix matcher: its text only
// names it, and only its own stricter matcher may cover a line (builtInRuleCovering) — read as a
// prefix, `git fetch` would cover `git fetch <url>`.
func terminalRulesCovering(rules []domain.AllowRule, command string, site security.AllowSite) []domain.AllowRule {
	terminal := make([]domain.AllowRule, 0, len(rules))
	texts := make([]string, 0, len(rules))
	for _, r := range rules {
		if r.Kind == domain.AllowRuleTerminal && r.Layer != domain.AllowRuleBuiltIn {
			terminal = append(terminal, r)
			texts = append(texts, r.Text)
		}
	}
	if len(texts) == 0 {
		return nil
	}
	used, isAllowed := security.MatchAllowRules(command, texts, site)
	if !isAllowed {
		return nil
	}
	covering := make([]domain.AllowRule, len(used))
	for i, index := range used {
		covering[i] = terminal[index]
	}
	return covering
}

// allowRulesPhrase names the rules that cleared a call for its audit reason — "project rule `go
// test`", several joined by ", ".
func allowRulesPhrase(rules []domain.AllowRule) string {
	phrases := make([]string, len(rules))
	for i, r := range rules {
		phrases[i] = r.String()
	}
	return strings.Join(phrases, ", ")
}

// snapshotNoticeGrace is how long the undo journal's pre-capture runs before the engine says it is
// still running (domain.SnapshotCapturing): a delay before the notice, never a deadline on the
// capture — that runs as long as the snapshot store's own backstop allows, and one that finishes
// inside the grace announces nothing. The Agent's snapshotGrace field overrides it; a zero field
// reads as this.
const snapshotNoticeGrace = 2 * time.Second

// preCapture takes the undo journal's pre image before the write-capable call callID
// (undo.Journal.MarkPre) and returns MarkPre's error, announcing the capture as the snapshot event
// (domain.SnapshotEvent, ADR 0074):
//
//   - capturing, once the capture is still running after the notice grace (snapshotGrace);
//   - captured, after a capture announced as capturing that succeeded — never after one that was
//     cancelled or failed;
//   - skipped, naming the paths MarkPre returns as newly left out for their size.
//
// Only the dispatch that takes the tree's announce lock (sharedHandles.snapshotAnnounce) starts the
// grace and may say the capturing/captured pair, so a fan-out sibling or a delegated child waiting
// on the same journal behind it says nothing a second time. The skipped phase is not gated: MarkPre
// hands newly skipped paths to one caller only, and they are named whoever holds the lock.
//
// The capturing notice is emitted from the grace timer's goroutine while this one waits on MarkPre,
// so it rides an EventBase computed here, before the timer starts.
func (a *Agent) preCapture(ctx context.Context, turn int, callID string) error {
	var notice *snapshotNotice
	if a.snapshotAnnounce == nil || a.snapshotAnnounce.TryLock() {
		if a.snapshotAnnounce != nil {
			defer a.snapshotAnnounce.Unlock()
		}
		notice = a.startSnapshotNotice(turn, callID)
	}
	skipped, err := a.journal.MarkPre(ctx)
	if notice != nil {
		notice.finish(err == nil)
	}
	a.emitSnapshotSkipped(turn, callID, skipped)
	return err
}

// snapshotNotice is one announced pre-capture's grace timer and what it has said. mu orders the
// timer's capturing notice before finish's captured notice, and keeps a timer that fires after the
// capture ended from saying anything.
type snapshotNotice struct {
	emit    func(domain.Event)
	base    domain.EventBase
	callID  string
	started time.Time
	timer   *time.Timer

	mu        sync.Mutex
	announced bool // the capturing notice was emitted
	done      bool // the capture ended; the timer says nothing from here on
}

// startSnapshotNotice starts the grace timer for one pre-capture: when it fires before finish, it
// emits the capturing notice.
func (a *Agent) startSnapshotNotice(turn int, callID string) *snapshotNotice {
	grace := a.snapshotGrace
	if grace <= 0 {
		grace = snapshotNoticeGrace
	}
	n := &snapshotNotice{emit: a.cfg.Events.Emit, base: a.base(turn), callID: callID, started: time.Now()}
	n.timer = time.AfterFunc(grace, n.capturing)
	return n
}

// capturing is the grace timer's body: the capturing notice, unless the capture already ended.
func (n *snapshotNotice) capturing() {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.done {
		return
	}
	n.announced = true
	n.emit(domain.SnapshotEvent{EventBase: n.base, ToolCallID: n.callID, Phase: domain.SnapshotCapturing})
}

// finish ends the notice once the capture returned: it stops the timer and, when the capturing
// notice was said and the capture succeeded, says captured with how long the capture ran.
func (n *snapshotNotice) finish(succeeded bool) {
	n.timer.Stop()
	n.mu.Lock()
	n.done = true
	announced := n.announced
	n.mu.Unlock()
	if announced && succeeded {
		n.emit(domain.SnapshotEvent{
			EventBase:  n.base,
			ToolCallID: n.callID,
			Phase:      domain.SnapshotCaptured,
			Took:       time.Since(n.started),
		})
	}
}

// emitSnapshotSkipped names the paths a capture left out for their size (domain.SnapshotSkipped),
// when there are any. callID is the call a pre-capture ran before, "" for the closing capture. The
// journal hands each path out once per session, so naming every path it is handed names each once.
func (a *Agent) emitSnapshotSkipped(turn int, callID string, skipped []string) {
	if len(skipped) == 0 {
		return
	}
	a.cfg.Events.Emit(domain.SnapshotEvent{
		EventBase:  a.base(turn),
		ToolCallID: callID,
		Phase:      domain.SnapshotSkipped,
		Paths:      skipped,
		Bound:      security.MaxSafeReadBytes,
	})
}

// executeTool runs one tool under a recover boundary (ADR 0007): a panic becomes an ErrorEvent
// and an error tool-result so the loop survives; a ctx cancellation propagates as
// dispatchCancelled with the result the Turn settles with — the not-run text when the cancel
// landed before the tool started, the while-it-ran text when it ended the tool; any other Execute
// error is surfaced to the model as an error result rather than failing the Turn (a tool returns a
// Go error only for cancellation).
//
// When box is non-nil the call is a Confine verdict: the Confinement handle (Confiner + box) is
// installed in its context, so a subprocess tool confines the *exec.Cmd it builds
// (confinement-execution-contract §2.2). A subprocess tool that cannot establish the box at run
// time returns ErrConfinementUnavailable rather than running unconfined; executeTool surfaces
// that as dispatchConfinementUnavailable so the caller follows the verdict's demote fallback,
// with the tool's error text as the result's Content for that fallback to quote.
// That translation happens ONLY when box is non-nil: with no box no confinement was asked for,
// no caller has a demote to follow, and a tool claiming otherwise (a third-party or
// host-registered one) is treated as any other erroring tool — an ErrorEvent and an error
// result — so the claim is never swallowed into an empty result.
// An ExternalEffectTool routes through the injected ExternalEffects boundary (ADR 0008) when
// the host supplied one; else it runs live.
//
// executeConfine, the one caller with a demote to follow, calls executeToolDemotable instead, to
// receive the tool's ErrConfinementUnavailable error itself rather than only its text.
func (a *Agent) executeTool(ctx context.Context, turn int, tool domain.Tool, call domain.ToolCall, box *domain.ConfinementBox) (domain.ToolResult, dispatchOutcome) {
	result, outcome, _ := a.executeToolDemotable(ctx, turn, tool, call, box)
	return result, outcome
}

// executeToolDemotable is executeTool, also returning the tool's ErrConfinementUnavailable error
// when the outcome is dispatchConfinementUnavailable (nil on every other outcome), so the demote
// fallback can read a domain.ConfineDemoteError's own Approval reason and remedy off it.
//
// Output redaction (adr-0076-amend-1210) starts here, on the one leaf path every executed call
// runs through: the result it returns — on every outcome, the recovered panic's included — has
// each value of the secret value set replaced by "[redacted]" (redactResult), and so does the
// text of the tool-error and panic ErrorEvents it emits, which a Driver shows and the record
// keeps. The set is built once per call (liveSecretValues), so a key rebound or a scrub widened
// mid-session is in the next call's set. It is structural — every mode, Bypass included, no
// config key — because a secret a command printed is not the model's to read in any mode.
func (a *Agent) executeToolDemotable(ctx context.Context, turn int, tool domain.Tool, call domain.ToolCall, box *domain.ConfinementBox) (result domain.ToolResult, outcome dispatchOutcome, demoteErr error) {
	outcome = dispatchDone
	secrets := a.liveSecretValues()
	defer func() {
		if r := recover(); r != nil {
			a.cfg.Events.Emit(domain.ErrorEvent{
				EventBase: a.base(turn),
				Source:    call.Tool,
				Err:       tools.RedactSecrets(fmt.Sprintf("panic: %v", r), secrets),
			})
			result = errorToolResult(call.ID, fmt.Sprintf("tool %q panicked", call.Tool))
			outcome = dispatchDone
			demoteErr = nil
		}
		result = redactResult(result, secrets)
	}()

	// A cancel that landed before the call started — between two calls, or while an earlier one
	// ran and ignored it — keeps the call from running at all, so the result it settles with says
	// the call did nothing (ADR 0088 D1) rather than letting a tool start under a dead context.
	if ctx.Err() != nil {
		return errorToolResult(call.ID, notRunCancelledContent), dispatchCancelled, nil
	}

	// The carriers installed below, and every other context key the engine installs (the box, the
	// permits, the prompt slot), are listed with their readers and lifetimes in one table:
	// docs/design/confinement-execution-contract.md §11, "Per-call context carriers".
	//
	// Install this Agent's placement — its nesting depth and the id of the sub_agent call that
	// spawned it (a call id can collide; the unique run identity is EventBase.RunID) — for EVERY call, the top-level agent's included: depth 0 and an empty spawn id
	// are the honest identity of the outermost run, not a missing value, so a tool that builds its
	// own host request (present_document, ask_user) reads a number it can trust rather than one it
	// must guess at. Depth places such a request at the right level, the spawn id inside the right
	// run when a depth-0 fan-out has siblings running at once (ADR 0039). A non-zero pair on
	// either request is no longer reachable (2026-09-15, plan 2026-09-14 - 03, item 5): neither
	// tool is on any sub-agent's roster, so the two host requests are only ever built at depth 0;
	// the carriers stay because the identity is the run's, not the two tools'.
	ctx = domain.WithSubAgentDepth(ctx, a.depth)
	ctx = domain.WithSpawnCallID(ctx, a.callID)
	// And beside them the Console PRIVILEGE key, which the spawn call id must not double as: this
	// one is minted by the registry that compares it, so no two runs can share it however the
	// model numbers its calls (ADR 0059 §6). Installed unconditionally too — "" is the top-level
	// agent, whose Consoles no delegation's end may reap.
	ctx = domain.WithConsoleOwner(ctx, a.consoleOwner)
	// And the question announcer, for the same reason the placement rides here: ask_user builds
	// its own request one interface boundary away from the Agent that knows this Turn and owns the
	// event sink, so the tool reports the question through the call's context — a QuestionEvent
	// stamped with this Agent's identity, emitted before the question queues for the prompt slot
	// (domain.AnnounceQuestion), the way an Approval's requested phase is emitted before the
	// Approver is consulted.
	ctx = domain.WithQuestionAnnouncer(ctx, func(req domain.AskRequest) {
		a.cfg.Events.Emit(domain.QuestionEvent{EventBase: a.base(turn), Request: req})
	})

	if a.isDelegate() {
		// Install this Agent's delegated task so a tool that puts a QUESTION to the human can name
		// the agent asking it (domain.AskRequest.SubAgentTask), the way an ApprovalRequest already
		// names it. The Approval path needs no carrier — the loop builds that request itself
		// (approve) — but ask_user builds its own, one interface boundary away from the Agent that
		// knows the task, so the identity rides the call's context (ADR 0039 decision 12).
		// Nothing is installed on a top-level Agent (isDelegate false): there, it is the only thing
		// that could be asking. No AskRequest is built under this value any more (2026-09-15, plan
		// 2026-09-14 - 03, item 5: ask_user is withheld from every sub-agent); it is still
		// installed because it is the child's identity on the ctx, not the question's.
		ctx = domain.WithSubAgentTask(ctx, a.task)
		// The delegation's short name rides beside it, installed even when EMPTY: an unnamed child
		// must report its own namelessness rather than let an outer value stand in for it, and ""
		// is exactly the "fall back to the task" signal the prompt reads.
		ctx = domain.WithSubAgentName(ctx, a.displayName())
	}

	// Install the undo journal for EVERY call (ADR 0051), the same way the box and the permit
	// reach a tool: the shared write funnel is one os.Root-pinned rule with no engine of its
	// own, so the thing it records into has to ride the execution context. Installing it
	// unconditionally is what makes the coverage boundary the FUNNEL rather than a list kept
	// here — a tool that writes through it is journalled, and a tool that reaches the
	// filesystem some other way (a subprocess, an MCP server, a third-party tool) records
	// nothing HERE precisely because it never asks — those writes are reached instead by the
	// whole-tree images the journal takes around the Exchange (ADR 0074), which is what puts
	// them back within `/undo`'s reach without widening what rides this context. A nil journal
	// installs nothing.
	ctx = undo.WithJournal(ctx, a.journal)

	// Install the console registry for EVERY call too (ADR 0059), and for the same reason the
	// journal rides here rather than sitting on a tool: SwapTools rebuilds tool instances
	// mid-session, so a registry held by a console tool would be a set of running processes
	// nothing could reach to close. The engine owns it and the call context carries it. Beside it
	// the dispatch already carries the spawn call id (WithSpawnCallID, above), which is what a
	// console tool stamps on the Consoles it opens — so a delegation's end can close its own.
	ctx = console.WithRegistry(ctx, a.consoles)

	// And the task list on EVERY call as well (ADR 0072), third for the same structural reason:
	// the list is the ENGINE's session state, so a task_list tool instance that held it would
	// lose the checklist the moment SwapTools rebuilt the roster. Installing it unconditionally
	// is also what keeps the tool stateless (ADR 0008) — it reads the list out of the call it
	// was given and writes back through it, and an execution that carries none (a tool driven
	// outside an engine) finds nil and says so rather than writing into a list nothing renders.
	ctx = tasklist.WithList(ctx, a.tasks)

	// The floor's own context, stripped of any Confinement handle — executeRun installs one
	// for confineChildren Runs before this point, so taking ctx as it stands is not enough:
	// apogee's bookkeeping git (`MarkPre`, `tree.beforeCall`, `mutationWarning`) is never the
	// model's command and must never run inside the call's box. Inside it, the snapshot
	// store's own index (`GIT_INDEX_FILE=<store>/index`, outside the box) is unwritable
	// (`index.lock: Permission denied` on every confined Auto write — apogee-y72), a confined
	// snapshot would pay the re-exec
	// wrapper twice per call — and two extra token label walks per call on Windows
	// (ADR 0020) — for a read that changes nothing, and a backend that could not establish
	// the box would turn the floor's silent skip into the D4 demote signal, gating a call on
	// apogee's own bookkeeping. Stripping the handle also narrows the bookkeeping git's exec
	// fence (gitexec.Host.Resolve → security.ResolveProgram) from the box to the workspace root
	// alone — identical to what the Confine (box != nil) path below has always done, so the
	// narrowing is intended, not a regression. Cancellation still reaches it: floorCtx is the
	// same ctx chain, so a cancelled Turn skips the check, per contract.
	floorCtx := domain.WithoutConfinement(ctx)

	if box != nil {
		// Install the Confinement handle so the subprocess tool confines the command it
		// launches. resolve() chose Confine only after confirming caps (§4), so the Confiner is
		// non-nil and fs-confinement-capable here.
		ctx = domain.WithConfinement(ctx, a.confinement(a.cfg.Confiner, *box))
	}

	// The undo journal's PRE image, taken lazily on the first write-capable call of the Exchange
	// and skipped entirely for a read (ADR 0074 decision 3): an Exchange that only looks at the
	// workspace costs no git and leaves no step the human has to walk past. The journal itself
	// takes the image once per open group, so the test here is only "could this call write",
	// never "has one written yet".
	//
	// No depth gate, unlike the group's opening and closing: a delegated child shares the parent's
	// journal (newChildAgent), and its writes belong inside the parent's Exchange pair, so a
	// child's first write is exactly when the pair's pre image is owed. It rides floorCtx for the
	// reason the tree floor below does — apogee's own bookkeeping git is not the model's command
	// and must never run inside the call's box.
	//
	// A capture that fails is reported and nothing else: the group stays funnel-only, which is the
	// coverage ADR 0051 shipped, and the call proceeds. Failing the tool call over apogee's own
	// bookkeeping is the one thing this must never do. The Turn's cancel is the exception: a
	// capture it ended is the human stopping the run, not a failure, so it is not reported and
	// the call does not run — it settles with the not-run text, exactly as a cancel that landed
	// before the call started does above.
	if a.journal != nil && !domain.IsReadOnly(tool) {
		err := a.preCapture(floorCtx, turn, call.ID)
		if floorCtx.Err() != nil {
			return errorToolResult(call.ID, notRunCancelledContent), dispatchCancelled, nil
		}
		if err != nil {
			a.cfg.Events.Emit(domain.ErrorEvent{EventBase: a.base(turn), Source: "undo", Err: err.Error()})
		}
	}

	// Tracked-file mutation floor (treesnapshot.go — structural, every mode including
	// Bypass, ADR 0006 class): snapshot the git tree around a subprocess run so the
	// result can name the workspace files the command changed. Best-effort by contract:
	// a non-repo workspace or a git error skips the check for this call silently, an
	// expired snapshot skips it and is said once per session (noteTreeSnapshotExpiry), the
	// session's treeSnapshotExpiryLimit-th expiry turns the check off for the session, and
	// the floor never turns a clean result into an error.
	var preTree treeSnapshot
	watchTree := false
	if domain.IsSubprocessTool(tool) && !a.treeExpiries.off() {
		var expired bool
		preTree, watchTree, expired = a.tree.beforeCall(floorCtx)
		a.noteTreeSnapshotExpiry(turn, expired)
	}

	res, err := a.runTool(ctx, tool, call)
	if err != nil {
		if ctx.Err() != nil {
			return errorToolResult(call.ID, cancelledWhileRunningContent), dispatchCancelled, nil
		}
		// A subprocess tool that could not confine its command (the backend returned
		// ErrConfinementUnavailable when asked to wrap the cmd) reports it as a Go error rather
		// than running unconfined. Surface it as the demote signal so the caller follows the
		// verdict's fallback (Resolution D4). The box test is what MAKES that true rather than
		// assuming it: only a Confine call installs a handle, so only a Confine call can have a
		// demote to fall back to. Outside one, no caller reads the outcome, so translating there
		// would swallow the claim into an empty result — the sentinel takes the ordinary
		// tool-error branch below instead, reaching the human and the model.
		if box != nil && errors.Is(err, domain.ErrConfinementUnavailable) {
			return domain.ToolResult{CallID: call.ID, Content: err.Error()}, dispatchConfinementUnavailable, err
		}
		a.cfg.Events.Emit(domain.ErrorEvent{EventBase: a.base(turn), Source: call.Tool, Err: tools.RedactSecrets(err.Error(), secrets)})
		errResult := errorToolResult(call.ID, err.Error())
		if watchTree {
			// The error result carries the warning too: a command that failed may
			// still have written before it failed — the incident's exact shape.
			warning, expired := a.tree.mutationWarning(floorCtx, preTree)
			a.noteTreeSnapshotExpiry(turn, expired)
			appendTreeMutationWarning(&errResult, warning)
		}
		return errResult, dispatchDone, nil
	}
	// A structural tool-result fact (every mode, Bypass included, no config key): a built-in
	// called with a top-level argument its schema does not declare ran with that key dropped, so
	// its result gains one line naming it. Appended here — once, on the one leaf path every
	// dispatch outcome runs through, and before the tree warning, audit, reactions and the clamp
	// — so the session record and transcript carry the same line the model reads. A declared-only
	// call, an MCP or host tool and finish come back unchanged. The declared keys are those of the
	// schema the menu offers this Agent now (offeredSchema): terminal's escalation arguments are
	// noted as ignored under the plain schema and never under the escalation variant.
	offered := offeredSchema(tool, a.offersEscalation(), a.confinementBox().NetworkOpen())
	res = tools.NoteIgnoredArguments(tool, offered, call, res)
	if watchTree {
		warning, expired := a.tree.mutationWarning(floorCtx, preTree)
		a.noteTreeSnapshotExpiry(turn, expired)
		appendTreeMutationWarning(&res, warning)
	}
	return res, dispatchDone, nil
}

// redactResult returns result with each of values — the secret value set (secretValues) — replaced
// by "[redacted]" wherever a tool's output reaches a reader: its Content, which the model, the
// post-tool-result Reactions and the session record read, and the lines of an EditRegions summary,
// which the transcript paints and the record keeps (session.EditRegion). Every other summary
// carries counts, states and the call's own arguments, not output, so it passes unchanged. The
// regions are rebuilt rather than rewritten in place, since their slices are the tool's own.
//
// A result is redacted at each place it changes hands (executeToolDemotable, the delegation's
// finished phase, commitCall); a later pass over a result an earlier one redacted finds nothing
// more to replace.
func redactResult(result domain.ToolResult, values []string) domain.ToolResult {
	if len(values) == 0 {
		return result
	}
	result.Content = tools.RedactSecrets(result.Content, values)
	if edits, ok := result.Summary.(domain.EditRegions); ok {
		regions := make([]domain.EditRegion, len(edits.Regions))
		for i, region := range edits.Regions {
			region.Leading = redactLines(region.Leading, values)
			region.Removed = redactLines(region.Removed, values)
			region.Inserted = redactLines(region.Inserted, values)
			region.Trailing = redactLines(region.Trailing, values)
			regions[i] = region
		}
		result.Summary = domain.EditRegions{Regions: regions}
	}
	return result
}

// redactLines is lines with each of values replaced by "[redacted]", as a new slice; nil stays nil,
// so a pure insertion's empty Removed still reads as none.
func redactLines(lines, values []string) []string {
	if lines == nil {
		return nil
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = tools.RedactSecrets(line, values)
	}
	return out
}

// noteTreeSnapshotExpiry counts one tracked-file mutation snapshot whose backstop fired toward the
// session tree's record (treeSnapshotExpiries) and, for the session's first, tells the user the
// check was skipped: a domain.ErrorEvent from "workspace-check" — the undo report's shape, which
// never fails the Exchange or changes a Driver's exit status. The model's tool result is not
// touched: it reads exactly what a skipped check always gave it. expired=false does nothing.
func (a *Agent) noteTreeSnapshotExpiry(turn int, expired bool) {
	if !expired || !a.treeExpiries.note() {
		return
	}
	a.cfg.Events.Emit(domain.ErrorEvent{EventBase: a.base(turn), Source: "workspace-check", Err: treeSnapshotSkipText()})
}

// runTool routes the call to the injected ExternalEffects boundary for an external-effect
// tool when one is configured (ADR 0008 — the single non-forkable-effect seam, both network
// and MCP kinds), otherwise to the tool's live Execute. The gating decision keyed on the
// effect KIND (the Resolution); routing here is the SEPARATE concern of where the effect
// actually runs, so the two stay distinct (confinement-execution-contract §8 / task P3.4).
//
// The context the tool runs under records whether THIS Agent offers fan_out
// (domain.WithFanOutOffered): one tool instance may serve a parent and its children, whose menus
// differ, so a tool that words its answer by the caller's menu — load_skill naming how a recipe is
// started — reads the caller's own answer here rather than one bound when it was built. It records
// whether THIS Agent offers escalation (domain.WithEscalationOffered, offersEscalation — ADR 0113)
// the same way and for the same reason.
func (a *Agent) runTool(ctx context.Context, tool domain.Tool, call domain.ToolCall) (domain.ToolResult, error) {
	ctx = domain.WithFanOutOffered(ctx, a.offersTool(tools.FanOutToolName))
	ctx = domain.WithEscalationOffered(ctx, a.offersEscalation())
	if _, isExternal := tool.(domain.ExternalEffectTool); isExternal && a.cfg.ExternalEffects != nil {
		return a.cfg.ExternalEffects.Do(ctx, call)
	}
	return tool.Execute(ctx, call)
}

// effectiveMode is the autonomy mode the per-call Resolution runs under. For a top-level Agent
// it is simply the Agent's own live mode. For a sub-agent (liveMode != nil) it is the TIGHTER of
// the child's spawn mode and the parent's EFFECTIVE mode (ADR 0013), so a parent tightening
// mid-delegation (Shift+Tab from Auto down to Plan) gates/refuses the still-running child's next
// call, while a parent loosening never loosens the child. Composing on the parent's effective
// mode rather than its own makes the rule transitive: a depth-2 grandchild folds in the top-level
// agent's live mode through its parent, so no descendant can ever run looser than an ancestor.
// The recursion terminates at the top-level agent, whose liveMode is nil. Every mode is read
// under the modeMu of the agent that owns it (Mode(), reached through the captured accessors), so
// a concurrent SetMode anywhere on the chain is observed race-free.
func (a *Agent) effectiveMode() domain.Mode {
	own := a.Mode()
	if a.liveMode == nil {
		return own
	}
	return domain.TighterMode(own, a.liveMode())
}

// writeTargetClass is what classifyWriteTarget answers about a workspace-scoped writer's target:
// the three facts the ladder and the executor read, all taken from ONE path resolution. Each
// field is defined by the matching bullet on classifyWriteTarget.
type writeTargetClass struct {
	inFence   bool   // inside the ladder's fence (workspace root ∪ declared writable paths)
	inScratch bool   // inside the LIVE session scratch dir (false when none is set)
	escape    string // the resolved path a permit must name, "" for an in-root write
	real      string // the resolved path itself, "" when the call has no inspectable target
}

// classifyWriteTarget answers ALL the facts a workspace-scoped writer's target decides, from the
// ONE resolution that discovers them (EvalRealPath touches disk — this is the single I/O-tainted
// fact dispatch precomputes for the hermetically pure resolve(), and resolving twice to answer
// twice would invite the two answers to describe different paths):
//
//   - inFence — whether the target lands inside the FENCE the ladder classifies against, which is
//     the workspace root UNION the box's declared writable paths (ADR 0049 Q3). A call with no
//     inspectable target (ok==false) is in-bounds, exactly as before: the Resolution runs it and
//     path-safety bounds it at Execute. A tool that is not a workspace-scoped writer is never
//     in-workspace by this seam.
//   - inScratch — whether the target lands inside the session's own scratch dir, read live so a
//     SetScratchDir move lands on the next call. It is decided BEFORE the workspace check so a
//     scratch dir that happens to sit under the workspace root still classifies as scratch; a
//     call with no inspectable target is never in-scratch (Plan runs nothing on its account).
//   - escape — the resolved path a permit must name for the write to LAND, set whenever the
//     target is outside the workspace ROOT. That is deliberately wider than !inFence: a writable
//     path outside the workspace is in-fence for the ladder (it gates nothing) and still needs the
//     permit at Execute, because the fence itself keeps one rule — the workspace root, plus
//     whatever single target the context's permit names.
//   - real — the resolved path itself, wherever it lands, so a consumer that compares the target
//     against another reading of the same resolver (the wrap-up's output path, Agent.outputTarget)
//     compares two outputs of one resolution rather than resolving again.
func (a *Agent) classifyWriteTarget(tool domain.Tool, call domain.ToolCall) writeTargetClass {
	abs, ok := tools.WorkspaceWriteTarget(tool, call)
	if !ok {
		return writeTargetClass{inFence: true} // nothing inspectable to classify ⇒ in-bounds (Execute path-bounds it)
	}
	inScratch := pathWithin(abs, a.ScratchDir()) // pathWithin answers false for an unset ("") dir
	if pathWithin(abs, a.cfg.WorkspaceDir) {
		return writeTargetClass{inFence: true, inScratch: inScratch, real: abs}
	}
	// The union is read off the LIVE box — the same fold every per-call consumer builds from —
	// rather than the raw ConfineWritablePaths slice, so the session's scratch dir (folded in by
	// ConfinementBox and moved by SetScratchDir) is in-fence for the native writers exactly as the
	// orientation's `Scratch dir: … — writable` line announces it. Reading the config slice alone
	// left that dir gating in Allow-Edits/Auto and refused by a Firing's denier.
	for _, writable := range a.confinementBox().WritablePaths {
		if pathWithin(abs, writable) {
			return writeTargetClass{inFence: true, inScratch: inScratch, escape: abs, real: abs}
		}
	}
	return writeTargetClass{inScratch: inScratch, escape: abs, real: abs}
}

// resolvedPath is the DISCLOSURE twin of classifyWriteTarget: the same resolved target,
// surfaced as a path instead of consumed as a bool, and only when it differs from the path the
// model's argument names (tools.ResolvedWriteTarget). It rides the ToolCallEvent and the
// ApprovalRequest so a Driver can say where a write really goes; it is "" for every ordinary
// call, which is what keeps an unremarkable prompt unremarkable.
//
// It looks the tool up itself because the two seams that need it stand on either side of the
// registry lookup — the ToolCallEvent is emitted before the call is resolved, the Approval
// after — and an unknown tool simply discloses nothing, exactly as it classifies as nothing.
// The resolution is the same disk-touching one dispatch already performs for the ladder, so a
// gated write costs one more EvalRealPath and a non-writer costs a type assertion.
func (a *Agent) resolvedPath(call domain.ToolCall) string {
	tool, ok := a.lookupTool(call.Tool)
	if !ok {
		return ""
	}
	return tools.ResolvedWriteTarget(tool, call)
}

// approvalScope is the ApprovalRequest's other tool-derived fact (domain.ApprovalScoper): the
// one line a tool states about what THIS call reaches beyond what its arguments name — go vet's
// package directory around the file the call named. It looks the tool up itself for the same
// reason resolvedPath does, and an unknown tool declares nothing, exactly as it classifies as
// nothing. It rides the Approval only: the gate is the surface where the widening is decided,
// while a tool that runs ungated states the same scope on its own result string.
func (a *Agent) approvalScope(call domain.ToolCall) string {
	tool, ok := a.lookupTool(call.Tool)
	if !ok {
		return ""
	}
	return domain.ApprovalScopeOf(tool, call)
}

// mcpServerGrant is the ApprovalRequest's third tool-derived fact: whether an allow-for-session on
// this call would be remembered at MCP SERVER grain, and the alias of the server such an answer
// would clear (domain.ApprovalRequest.MCPServerGrant / .MCPServerAlias). It reads the very marker
// the cache key is minted from (mcpServerAlias, resolution.go), so what the pane discloses and what
// the memory keys on are one fact rather than two readings of it.
//
// The alias is deliberately NOT recovered from the key by stripping its prefix: a forced gate
// travels with an EMPTY CacheKey (approve), so a key-derived alias would read as the unnamed server
// exactly where nothing is remembered at all. It looks the tool up itself for the same reason
// resolvedPath and approvalScope do, and an unknown tool discloses nothing, exactly as it
// classifies as nothing.
func (a *Agent) mcpServerGrant(call domain.ToolCall) (alias string, serverGrant bool) {
	tool, ok := a.lookupTool(call.Tool)
	if !ok {
		return "", false
	}
	return mcpServerAlias(tool)
}

// fsConfinementAvailable reports whether the injected Confiner can enforce filesystem
// confinement on this host — the caps gate the Resolution checks before choosing to confine a
// subprocess tool (confinement-execution-contract §4/§5).
func (a *Agent) fsConfinementAvailable() bool {
	return canConfineFS(a.cfg.Confiner)
}

// canConfineFS reports whether confiner can enforce filesystem confinement on this host: the caps
// gate fsConfinementAvailable and syncPermitCtx both read. A nil confiner cannot.
func canConfineFS(confiner domain.Confiner) bool {
	return confiner != nil && confiner.Capabilities().FSWrite
}

// pathWithin reports whether abs (an already-resolved real path) is the workspace root or lives
// beneath it, resolving the root through symlinks the same way the write tool's target resolver
// does so the two agree (e.g. macOS /tmp). An empty root cannot contain anything, so a write is
// treated as out-of-workspace — the safe default that gates.
func pathWithin(abs, root string) bool {
	if root == "" {
		return false
	}
	realRoot := security.EvalRealPath(filepath.Clean(root))
	if abs == realRoot {
		return true
	}
	return strings.HasPrefix(abs, realRoot+string(filepath.Separator))
}

// appendToolResult commits a tool result to the conversation as a tool message (linked to
// its call by ID) and emits the ToolResultEvent observers see, after clamping a result past its
// share of the room left in the request (clampToolResult, freshResultBound). The clamp lands here, at the ONE
// seam every tool result crosses on its way into history, so no route — a plain call, a Confine
// verdict's, an approved gate's, a sub-agent delegation's, an error result — can bypass it.
//
// The same one-seam property is why the IsError flag is projected onto the committed message
// here (domain.ToolOutcomeOf): the flag is the only authority on whether a call failed, and it
// used to die at this line, leaving a history-scanning Reaction to guess from the result text —
// which for a successful read IS a file body, error strings and all. Every route committing a
// result gets the marker, so the guess is now only ever a legacy-record fallback.
//
// The same seam is where the context estimate moves (contextReading): the event carries the
// committed message's token estimate as EstimatedTokens, and a ContextEstimateEvent at the same
// depth follows it — on every route, structural and under Bypass too, since it shapes nothing the
// model sees — so a Driver's gauge tracks a step's results as they land. A successful task_list
// call's result adds one more: a TaskListEvent with the list as it now stands, after the estimate.
//
// call is the call the result answers, as the pre-tool-exec Moment left it: its Tool is the
// resolved name the ToolResultEvent carries. writeTarget is the call's classified write target —
// the resolved path prepareCall carried from the ladder's one resolution, "" for a call
// that is not a write or never resolved one — stamped onto the event as it is, whatever the
// result's fate (domain.ToolResultEvent).
//
// spawnRunID is the run id of the delegation the result answers (dispatchSlot.runID), "" for a leaf
// call — observation only, stamped on the event as SpawnRunID and never on the committed message.
//
// room is the request room the commit was built with (commitCall, or the caller's own entry): the
// clamp, the event's EstimatedTokens and the ContextEstimateEvent all read its one Budget and its
// one standing render, so a commit renders the standing table once (ADR 0084 D1's append-commit
// note).
//
// advised is the post-tool-result cascade's advise slot (reactions.go) — the spans this result's
// message carries as a fenced trailer, nil for the two routes that commit a result no cascade ran
// on (a pre-tool-exec fault, a hook-failed delegation slot).
//
// The step-budget notice (stepnotice.go) lands here too, AFTER the advice and under the engine's
// own fence (Message.WithEngineNote): it is structural — consulted for every result on every
// route, under Bypass too, booking no firing — and the fence header is what tells the model it
// is the engine speaking and not a Reaction, which a delegate reading a source file full of
// reaction prose has mistaken an advice fence for. Its token- and time-budget twins follow it
// (budgetNotices, in bound-row order), so the fence order on a closing result is fixed: tool
// output, advice, step note, token note, time note — and the wrap-up directive, stamped on the request tail
// at send time (Request.NoteOnTail), always last. The advice and the budget notes count inside the
// clamp's bound (requestRoom.trailedShare): a clamped body is shorter by their weight, so the
// committed message, trailers included, stays within the result's share of the room. The wrap-up
// directive is decided after the Turn and stays outside the bound.
func (a *Agent) appendToolResult(
	turn int,
	room requestRoom,
	call domain.ToolCall,
	spawnRunID string,
	result domain.ToolResult,
	writeTarget string,
	advised []advice,
) {
	// The trailers are collected BEFORE the clamp and weighed into its bound (trailedShare), so the
	// result and its trailers together stay within the result's share of the room: trailers
	// appended uncounted would land the next request past the room and fold it before the model
	// read the result.
	notes := a.budgetNotices()
	bare := domain.Message{
		Role:        domain.RoleTool,
		ToolCallID:  result.CallID,
		ToolOutcome: domain.ToolOutcomeOf(result.IsError),
	}
	trailers := room.trailerWeight(bare, withTrailers(bare, advised, notes))
	result.Content = a.clampToolResult(room, result.Content, trailers)
	a.turns.resultsToAppend = max(a.turns.resultsToAppend-1, 0)
	msg := bare
	msg.Content = result.Content
	msg = withTrailers(msg, advised, notes)
	a.conv.Append(msg)
	// The estimate measures the message as committed, trailers included: it is what the context
	// grew by, and the ContextEstimateEvent that follows counts the same characters.
	chars := domain.PromptChars([]domain.Message{msg}, nil)
	a.reading.appended(chars)
	// The event carries the tool's own result, never the trailer: advice is a model-facing
	// injection, so what an observer records, the transcript shows and the session record keeps is
	// the output the tool actually produced.
	a.cfg.Events.Emit(domain.ToolResultEvent{
		EventBase:       a.base(turn),
		Result:          result,
		Tool:            call.Tool,
		WriteTarget:     writeTarget,
		SpawnRunID:      spawnRunID,
		EstimatedTokens: room.budget.EstimateTokens(chars),
	})
	a.cfg.Events.Emit(a.contextEstimateEvent(turn, room))
	// A successful task_list call replaced this Agent's list, so the list as it now stands follows
	// the estimate — never between the ToolResultEvent and it, which a Driver reads as one pair.
	// A refused or failed call changed nothing and reports nothing.
	if call.Tool == tools.TaskListToolName && !result.IsError {
		a.cfg.Events.Emit(a.taskListEvent(turn))
	}
}

// taskListEvent is the TaskListEvent a successful task_list call's append emits: this Agent's
// whole list as it now stands, in domain types, stamped with this Agent's own identity — a
// delegation's list is its own (ADR 0072), so its event carries the child's depth and run id.
func (a *Agent) taskListEvent(turn int) domain.TaskListEvent {
	held := a.tasks.Items()
	items := make([]domain.TaskItem, 0, len(held))
	for _, item := range held {
		items = append(items, domain.TaskItem{Text: item.Text, Done: item.Done})
	}
	return domain.TaskListEvent{EventBase: a.base(turn), Items: items}
}

// withTrailers returns msg with its trailers rendered on in the fence order: the advise slot the
// post-tool-result cascade filled, in ladder order, then the fired budget notes in bound-row order
// (budgetNotices). They land AFTER the clamp: a trailer is guidance for the next Step, so it must
// not be what the structural floor elides, and its offset must measure the content as committed.
// WithAdvice and WithEngineNote stamp each span's Offset from the message as it stands — past the
// clamp and past every earlier fence — so the ledger keeps pointing at its own fence however many
// spans land.
func withTrailers(msg domain.Message, advised []advice, notes []budgetNote) domain.Message {
	for _, adv := range advised {
		msg = msg.WithAdvice(adv.span, adv.text)
	}
	for _, note := range notes {
		msg = msg.WithEngineNote(note.topic, note.text)
	}
	return msg
}

// clampToolResult is the STRUCTURAL bound on a single tool result: a result whose estimated tokens
// exceed its share of the room left in the request (freshResultBound) less trailers, the weight of
// the trailers it will carry (requestRoom.trailedShare) — never more than the ENTIRE History
// allocation, never less than the result floor — is committed to the conversation as the shared
// elision instead of whole.
//
// It is structural, not a Reaction (ADR 0006's floor): it consults no config and is never
// disabled under Bypass. The tool-result-cap Floor guard is the
// tighter working cap above it and cannot substitute for it — the guard caps only the turns BEFORE
// the most recent tool call, so the freshly appended result (the one that overflows) is exactly the
// one it never touches. Both are structural now, and the difference is WHAT each edits: the clamp
// edits the conversation, the guard the projected request; only the guard has a key
// (`tool-result-cap`) a user can switch off.
//
// Unlike the guard, which edits only the projected request, this clamp edits the conversation
// itself: the raw result never reaches history, and so never reaches a snapshot or the rendered
// transcript. That is the price of a floor that must hold for every later reducer — and the model
// is told, in the marker, to re-read the omitted range.
//
// A tool result is not the only body with this floor: resolveFileRefs and resolveSkillRefs
// (loop.go) clamp every @file block and every attached skill body against the same bound, divided
// across ALL the references of one message (refBound), so an assembled block of references can no
// more outgrow the allocation than a result can. The seams share structuralFloor as their ceiling
// and requestRoom.fit as their rendering because they have one reason to change — the fold's
// arithmetic.
func (a *Agent) clampToolResult(room requestRoom, content string, trailers int) string {
	return room.fit(content, room.trailedShare(a.freshResultBound(room), trailers))
}

// freshResultFloorDivisor sets the least a fresh tool result is ever bounded to: 1/8 of the
// History allocation. Below it the result is not starved further — the predictive guard folds
// the conversation before the next request instead (ADR 0018 §7), which frees the room a share
// could not.
const freshResultFloorDivisor = 8

// freshResultBound is the bound, in tokens, a tool result about to be appended is clamped to before
// its trailers' weight is taken off (requestRoom.trailedShare): its
// share of room's room left in the request (requestRoom.freshShare, requestroom.go), weighed over
// the request buildRequest will send once the result is committed (requestContents — the
// conversation as it stands with every note and deferred injection pending on it) and split across
// the Turn's results still to append (turnLifecycle.resultsToAppend). room is the caller's — the
// commit's own (commitCall) — so the clamp and the fill notice that predicts it read one standing
// render and one Budget. Each read weighs the contents afresh: the clamp follows the cascade, and
// a correction a post-tool-result Reaction defers in it rides the next request too.
func (a *Agent) freshResultBound(room requestRoom) int {
	return room.freshShare(a.requestContents(room), a.turns.resultsToAppend)
}

// errorToolResult builds a tool-level failure result surfaced to the model (IsError) rather
// than returned as a Go error, which the loop reserves for ctx cancellation (ADR 0007).
func errorToolResult(callID, message string) domain.ToolResult {
	return domain.ToolResult{CallID: callID, Content: message, IsError: true}
}

// recordExecutedTrip records an executed call's audit event + circuit-breaker outcome and surfaces the
// single ErrorEvent on the breaker's trip edge (so a runaway identical-failure loop is halted,
// not crashed). It is the shared post-execution tail of a Run and a Confine verdict.
func (a *Agent) recordExecutedTrip(turn int, call domain.ToolCall, verdict resolution, result domain.ToolResult) {
	if tripped := a.recordExecuted(turn, call, verdict.auditDecision, verdict.auditReason, result); tripped {
		a.cfg.Events.Emit(domain.ErrorEvent{
			EventBase: a.base(turn),
			Source:    call.Tool,
			Err: fmt.Sprintf("circuit-breaker tripped: tool %q failed %d times in a row with identical arguments; "+
				"that exact call is refused until a different call runs", call.Tool, a.guards.Breaker.Threshold()),
		})
	}
}

// recordExecuted feeds the circuit-breaker an executed call's outcome AND emits its
// AuditEvent (security-review M1). It returns whether the breaker tripped on this call. A
// sub-agent feeds its own breaker but emits through the SAME EventSink at Depth > 0, so a
// delegated call's audit reaches the parent's observer instead of vanishing with the child.
func (a *Agent) recordExecuted(turn int, call domain.ToolCall, decision security.AuditDecision, reason string, result domain.ToolResult) (tripped bool) {
	tripped = a.guards.RecordExecution(call, result)
	a.emitAudit(turn, call, decision, reason, result)
	return tripped
}

// emitAudit surfaces one call's audit decision to the EventSink as a domain.AuditEvent
// (M1) — for an executed call through recordExecuted, and directly for a call the guardrails
// refused or a gate denied, so a blocked call is observable rather than dropped. The event
// stream IS the audit trail; nothing else holds it. The agent layer constructs the
// domain-only event so domain keeps its no-upward-dependency property (ADR 0010).
func (a *Agent) emitAudit(turn int, call domain.ToolCall, decision security.AuditDecision, reason string, result domain.ToolResult) {
	a.cfg.Events.Emit(domain.AuditEvent{
		EventBase: a.base(turn),
		Tool:      call.Tool,
		CallID:    call.ID,
		Decision:  string(decision),
		Reason:    reason,
		IsError:   result.IsError,
	})
}
