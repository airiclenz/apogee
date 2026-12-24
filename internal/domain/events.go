package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// ----------------------------------------------------------------------------
// Events (ADR 0001 — consumed as Go values in-process)
// ----------------------------------------------------------------------------

// EventSink receives typed Events as the loop produces them, including *inside* a
// Step (streaming). The TUI adapts these to Bubble Tea messages; the bench consumes
// them as Go values. Emit must not block the loop for long — fan out if needed.
//
// A sink NEVER has to be safe for concurrent use: the engine serializes emission on its side,
// so an implementation sees one Emit at a time, each happening-after the last. That guarantee
// survives a concurrent depth-0 sub-agent fan-out (ADR 0039), where several children emit at
// once — the engine funnels them through one seam and the sink still receives a LINEAR stream.
// What a driver must not assume is that a linear stream is a serial one: concurrent emitters
// interleave in an unspecified order, so events belonging to one agent are recognised by their
// identity (EventBase.RunID — or EventBase.Depth and EventBase.CallID for an event recorded
// before the run id existed), never by contiguity.
type EventSink interface {
	Emit(Event)
}

// Event is the sealed sum type of everything the loop reports. It is sealed (an
// unexported marker) so the variant set stays owned by Apogee and additively
// versioned; external code switches on the concrete types but cannot add variants.
type Event interface {
	eventDepth() int // sealing marker; also carries sub-agent nesting depth
	// Identity is the emitting agent's stamp (EventBase), whatever the variant.
	Identity() EventBase
}

// EventBase is embedded in every Event variant. Depth is the sub-agent nesting
// level (0 = top-level agent); a sub-agent's events nest into the parent's stream
// with Depth > 0 (ADR 0005). Turn is the Turn index the event belongs to.
//
// It is exported so the engine and other internal subsystems can construct Event
// variants (setting Turn/Depth/CallID), but it is deliberately NOT re-exported by the
// root facade: the sealing method eventDepth() stays unexported in this package, so no
// package outside internal/* can satisfy Event — the variant set remains closed.
type EventBase struct {
	Depth int
	Turn  int
	// CallID is the id of the sub_agent tool call that spawned the agent that emitted the event.
	// It is stamped once, at that agent's construction, and every event the agent emits carries
	// it — including the events of the tools it runs. It is empty at Depth 0: the top-level agent
	// was spawned by no call. It is the same id the parent's ToolCallEvent and ToolResultEvent
	// carry for that delegation, so it names the tool-call block a run answers.
	//
	// It is NOT a unique run identity. A call id is the model's or the server's to choose, and it
	// can collide: a text-format parser numbering calls per Turn hands two siblings of one reply
	// the same id, and a nested delegation can reuse its parent's. A reader that tells runs apart
	// keys them by RunID and falls back to (Depth, CallID) only when RunID is "" — an event
	// recorded before RunID existed.
	//
	// It names the SPAWNING call and never the event's own subject. A variant that also
	// reports a call of its OWN — AuditEvent's audited call, ToolResultEvent's completed
	// call — carries that one in its own member; AuditEvent's is named CallID too and
	// therefore SHADOWS this field, so the spawning id is reached there as
	// ev.EventBase.CallID.
	CallID string
	// RunID is the RUN IDENTITY of the agent that emitted the event: the engine-minted id of the
	// delegation it runs, stamped once at that agent's construction and carried by every event it
	// emits, exactly as CallID is. It is empty at Depth 0: the top-level agent is no delegation.
	//
	// Depth alone cannot separate runs once children run CONCURRENTLY (ADR 0039): two siblings
	// spawned by one reply share a depth. The spawning CallID cannot either, because call ids can
	// collide. The run id can: the engine mints it (`<prefix>.<n>`, a random per-root-Agent prefix
	// and a counter shared by the whole delegation tree), so two delegations never share one —
	// within one engine or across engines — even when their call ids are equal. The parent's
	// ToolCallEvent and ToolResultEvent for the delegation carry the same id as SpawnRunID, which
	// is how a reader pairs a run with the tool-call block it answers.
	//
	// It is identity only, never sent to any model: the ids on the wire stay the model's and the
	// server's own. A reader holding an event whose RunID is "" at Depth > 0 — one recorded before
	// the id existed — falls back to (Depth, CallID).
	RunID string
}

func (b EventBase) eventDepth() int { return b.Depth }

// Identity returns the stamp itself. Every Event variant embeds EventBase, so every Event answers
// it — which is how a reader that routes events by the run that emitted them (a Driver keeping a
// background workflow's children apart, ADR 0089) reads that run off an Event of any variant
// without a switch over the whole set.
func (b EventBase) Identity() EventBase { return b }

// TokenEvent is one streamed chunk of assistant text. The tokens streamed for a Turn may be
// superseded by a StreamResetEvent (the loop re-streamed the Turn on a retry):
// accumulate TokenEvents per Turn and discard the accumulation when a reset arrives.
type TokenEvent struct {
	EventBase
	Text string
}

// ReasoningEvent is one newly-revealed chunk of the model's reasoning channel — the
// observability seam for "the model is thinking", which the visible TokenEvent stream by
// design never shows. It is emitted for BOTH reasoning paths: the provider's native
// channel (`reasoning_content`, or its `reasoning` alias) and an inline <think>/harmony span
// held off the visible stream. Chunks arrive in order and concatenate to the reasoning the Turn's assistant
// message preserves; a Turn that reasons without emitting visible text produces
// ReasoningEvents and no TokenEvents. The concatenation is a liveness view, not a
// byte-exact copy: on the inline path a channel token split across deltas is revealed as
// span text while it accumulates, so the chunks can carry a partial closer (e.g.
// "secret</thi") that the completed token later removes from the preserved reasoning.
//
// It is OBSERVATION ONLY: it never changes history or what the model receives. The
// reasoning channel is already preserved on the committed assistant message
// (reasoning_content), so an observer that ignores this event loses nothing but liveness.
// Arrival alone is a usable signal — a UI may render "thinking" from the event and never
// read Text at all.
//
// Text is untrusted model output. Any consumer that DISPLAYS it must escape-strip it
// exactly as the TUI's token path (transcript.appendToken) does before it reaches a
// terminal; the raw chunk may carry ESC bytes.
type ReasoningEvent struct {
	EventBase
	Text string
}

// StreamResetEvent signals that the assistant tokens streamed for the current Turn since the
// last boundary are superseded and must be discarded — the loop is re-streaming the Turn
// because a post-response retry re-called the Upstream. A streaming observer
// (the TUI) clears its in-progress token buffer for the Turn on this event; the MessageEvent
// that ends the Turn carries the final, accepted text.
type StreamResetEvent struct {
	EventBase
}

// MessageEvent is a completed assistant message (the no-tool turn ends an Exchange).
type MessageEvent struct {
	EventBase
	Text string
	// FinishReason is why the model stopped writing this message, as the Upstream reported it;
	// FinishLength says the text was cut off at the output cap, so an observer can tell a whole
	// answer from a cut one. The set is open, and "" means the stream named no reason.
	FinishReason FinishReason
}

// ToolCallEvent reports that the model requested a tool call (post-parse).
type ToolCallEvent struct {
	EventBase
	Call ToolCall
	// ResolvedPath is where the call's path argument REALLY points, on the same terms as
	// ApprovalRequest.ResolvedPath: the symlink-resolved absolute path, carried ONLY when it
	// differs from the path the argument names, and empty in the ordinary case.
	//
	// It rides the CALL event and not only the Approval because the surfaces that show a call
	// are not only the gated ones: in Allow-Edits and Auto an in-workspace write runs with no
	// prompt at all, and the tool card is then the only place a human ever reads where it
	// went. Observation only and additive, like every other field here — the engine stays
	// wire-silent (ADR 0031): nothing is added to a tool's arguments, and a Driver that ignores
	// this renders exactly what it rendered before.
	//
	// A tool's RESULT has one deliberate exception, and it is not the engine's doing: a
	// workspace-scoped writer, and read_file, append their own " → resolves to <path>" note to
	// the sentence they report when the path resolved elsewhere (internal/tools,
	// resolvedTargetNote). That disclosure has to reach the MODEL as well as the human — a
	// field only a Driver reads cannot tell the caller its write landed somewhere else — so it
	// travels in the result string, while this field carries the same fact to the surfaces.
	ResolvedPath string
	// SpawnRunID is the run id of the delegation this call spawns (EventBase.RunID of every event
	// that child emits), minted by the engine before this event is emitted. It is set only on a
	// call named sub_agent at emission and "" on every other call — including a call a
	// pre-tool-exec Reaction later redirects INTO sub_agent, whose run id is minted when the
	// delegation starts and first appears on its SubAgentPhaseEvent. Observation only: the call's
	// id on the wire is never rewritten.
	SpawnRunID string
}

// ToolResultEvent reports a tool's result after execution (and after any
// post-tool-result Reactions have acted on it).
//
// Tool is the resolved tool name: the call's name as the pre-tool-exec Moment left it, which is
// the name the executor ran. It rides the result so a reader holding this event alone knows which
// tool it belongs to, without walking back to the ToolCallEvent that shares its CallID.
//
// WriteTarget is the path the call wrote — the resolved absolute path of a workspace-scoped
// writer's inspectable target (the answer tools.WorkspaceWriteTarget gives), and "" for every other
// call: a reader, a shell command, a delegation, a writer whose arguments name no target. It is
// taken from the ONE on-disk resolution dispatch already performs for the ladder, never resolved
// again, and it is stamped whatever the call's fate — a refused or failed write still names the
// target it was aimed at — so "a file changed" is WriteTarget != "" read together with
// !Result.IsError. A call that never reached the ladder (an unknown tool, a refused argument
// object, a pre-tool-exec fault, a delegation skipped for a pending interjection) resolved no
// target and carries "".
//
// SpawnRunID is the run id of the delegation this result answers — the same id the call's
// ToolCallEvent carried and the child's events carry as EventBase.RunID — so a reader pairs the
// result with its run even when two delegations share a call id. It is "" for a call that never
// held a delegation's run id (every leaf call). A sub_agent call a pre-tool-exec Reaction redirected
// to another tool keeps the id its ToolCallEvent carried, so its result still closes the block that
// call opened.
//
// EstimatedTokens is the engine's estimate of the tokens this result's content adds to the
// emitting agent's context — the same estimator its ContextEstimateEvent uses. It is 0 where no
// estimate was made.
type ToolResultEvent struct {
	EventBase
	Result          ToolResult
	Tool            string
	WriteTarget     string
	SpawnRunID      string
	EstimatedTokens int
}

// SubAgentPhase names the point in a delegation's life that a SubAgentPhaseEvent reports.
type SubAgentPhase string

const (
	// SubAgentStarted reports that the delegation's child agent has BEGUN RUNNING — the instant a
	// pool worker dequeued it, or, at width 1, the instant the dispatch loop reached it.
	// A delegation whose ToolCallEvent has arrived but whose start has not is queued behind the
	// Parallel agents cap: it holds no slot yet and has produced nothing.
	SubAgentStarted SubAgentPhase = "started"
	// SubAgentFinished reports that the child reached its boundary and its result is known. The
	// result rides the event, so an observer can show THAT delegation's report the moment it lands
	// instead of waiting for the group's trailing result burst. A delegation the human's cancel
	// reached finishes the same way, on the result the cancel settled it with (ADR 0088).
	SubAgentFinished SubAgentPhase = "finished"
)

// SubAgentPhaseEvent reports one delegation crossing a lifecycle boundary: its child starting, and
// its child finishing with the result the parent will eventually see. It exists because the
// ToolResultEvents of a delegation GROUP are deliberately not a liveness signal — they burst
// together, in emitted-call order, after every child has joined (ADR 0039 decision 4) — so an
// observer reading them alone cannot tell a queued delegation from a running one, and cannot show
// an early-finishing member as done while its siblings still run. This variant carries exactly
// that missing timing, and carries it ADDITIVELY: the ToolCallEvent burst, the commit order, and
// the resulting history are untouched.
//
// It is OBSERVATION ONLY. An observer that ignores it loses liveness and nothing else: the result
// still arrives on the delegation's own ToolResultEvent, which remains the authoritative one — so a
// consumer that applies the payload here must tolerate seeing the same result again.
//
// Its EventBase is the CHILD RUN's identity rather than the emitting parent's: Depth is the child's
// nesting level, RunID the child's run id and CallID the id of the sub_agent call that spawned it —
// the same stamp every event the child itself emits carries. RunID matches the SpawnRunID of the
// parent's tool-call block the phase is about; CallID names that block too, but can collide.
//
// Result is the child's ToolResult on SubAgentFinished and the zero value on SubAgentStarted.
//
// A cancel settles every delegation of the group with a result rather than rolling it back
// (ADR 0088, superseding ADR 0075 decision 12) — a finished child its report, a running child the
// stopped partial result the human's stop gives it, a child the cancel reached before it started
// the not-started result — so every finished phase carries its Result and the delegation's
// ToolResultEvent follows, as for any other outcome. The rolled-back phase's old Cancelled flag is
// gone; the `sub_agent_phase` wire line (internal/eventjson) keeps its `data.cancelled` key as a
// constant false so the v2 line's shape is unchanged.
//
// StepCap and CapRequested are the child's step-cap facts, set on SubAgentStarted only and zero on
// every finished phase: StepCap is the cap the child actually runs under (the configured
// delegate cap, or the call's lower `max_steps`), 0 when it is unbounded; CapRequested is the
// `max_steps` the call asked for ONLY when that ask was above a positive configured cap and was
// clamped to it, 0 otherwise — no ask, an ask that bound, or an ask against an unbounded cap. They
// let a Driver show the human the bound a delegate was spawned under while it runs; the model's
// own account of the clamp stays on the result.
//
// At is the moment the phase was crossed, set on BOTH phases by the emitting agent's clock, so any
// Driver can compute a run's elapsed time — a started phase's At to now while it runs, to its
// finished phase's At once it is done — without keeping a clock of its own. It is the zero time
// only on an event built outside the engine (a decoded line written before the field existed).
type SubAgentPhaseEvent struct {
	EventBase
	Phase        SubAgentPhase
	Result       ToolResult
	StepCap      int
	CapRequested int
	At           time.Time
}

// SubAgentGroupEvent announces a reply's group of sub_agent delegations BEFORE the first of them is
// prepared — before its ToolCallEvent — so a Driver knows how many members the group will run even
// while only some of them are drawn. It exists because the delegations' own events cannot say so at
// every width: a pooled group emits every member's ToolCallEvent before any child runs, but a
// serial group (width 1, `parallel-agents: 1`) emits each member's only when the dispatch loop
// reaches it, so a Driver reading those alone sees one member at a time and cannot tell a wave
// with members still to run from one that is over. The TUI reads it for the queued readout and the
// armed-esc hint (ADR 0025, amended 2026-10-05).
//
// It is emitted once per reply whose group holds two or more delegations (a background sub_agent
// call is a leaf and is never counted, ADR 0094 D6), at every width, and never for a single
// delegation or a reply of leaf tools alone. Size is the number of members that will RUN: the
// group's delegation count, capped at the fan-out ceiling when one is set (a call past it is
// refused before it starts). Width is the pool width the group runs at, 1 for a serial group.
//
// Its EventBase is the EMITTING agent's identity — the one whose reply holds the group — not a
// child's: Depth 0 for the top-level agent's group, deeper for a delegate's own.
//
// It is OBSERVATION ONLY: delivered to the Driver's sink like every variant, it reaches the Event
// lines as a Driver-written `sub_agent_group` line (internal/eventjson, ADR 0103 decision 13), so
// ADR 0031's wire-silent engine holds. An observer that ignores it loses the queued count and
// nothing else.
type SubAgentGroupEvent struct {
	EventBase
	Size  int
	Width int
}

// SubAgentNamedEvent reports that a delegation the model left unnamed has just been GIVEN a name by
// the out-of-band naming call (ADR 0068). It is emitted exactly once per generated name, and never
// for a delegation whose sub_agent call named itself: a name the model gave always wins, so there
// is nothing to announce. The one other sender is a CONTINUATION (a sub_agent call with `continue`
// and no `name`): the fresh child inherits the name of the capped delegation it picks up, and that
// name is announced once for the new spawn so every reader wears it from the start.
//
// Its EventBase is the CHILD run's identity, exactly as SubAgentPhaseEvent's is: Depth is the
// child's nesting level, RunID the child's run id and CallID the id of the sub_agent call that
// spawned it — the same stamp every event that child emits carries, naming the parent's tool-call
// block being renamed.
// That is what lets a reader apply the rename to one member of a concurrent fan-out without
// threading anything through.
//
// It travels the event stream rather than a private channel because every Driver already learns
// that a delegation EXISTS by reading this stream, so a rename has to reach those same readers by
// the same road (ADR 0068 decision 6). It is the naming act's whole wire presence: no TokenEvent,
// no UsageEvent, no movement of any context gauge — the naming call is neither a Turn nor a
// Reaction, and its tokens belong to no conversation.
//
// A reader that ignores it loses nothing but the improved name: the run keeps the delegated task's
// first line, which is what it wore before this variant existed.
type SubAgentNamedEvent struct {
	EventBase
	Name string
}

// ChildInterjectionEvent reports the fate of ONE user message a human addressed to a running
// sub-agent, by its run id, through Agent.InterjectChild (ADR 0063 D2, ADR 0086). Landed is true when the message was
// committed into the child's open Exchange at a between-Steps boundary and the child's next
// request therefore carries it, and false when it never reached the model — the child ended
// before the boundary the message was waiting for, or the commit itself was refused.
//
// One event is emitted for EVERY message the mailbox accepted, exactly once, so a Driver can
// paint delivery honestly instead of leaving a message it showed as queued unaccounted for. A
// message InterjectChild refused (ErrNoSuchChild) was never queued and produces no event: the
// error is its whole account.
//
// Its EventBase is the CHILD run's identity, exactly as SubAgentPhaseEvent's is: Depth is the
// child's nesting level, RunID its run id and CallID the id of the sub_agent call that spawned it —
// the stamp every event that child emits carries — so an observer attributes the delivery to the run it steers
// without threading anything through. Turn is the Turn the message is about to reach.
//
// Reason says WHY a message did not land, and is meaningful only when Landed is false: the child's
// run ended before the boundary the message was waiting for — completed, capped, faulted,
// cancelled or stopped, as the delegation itself ended — or the child refused the commit while it was still
// running. It is the zero value on a landed message. The set is open (ADR 0075 §10): a reader
// meeting the zero value or one it does not know on an undelivered message reads it as
// UndeliveredCompleted, which is the only account there was before the reason existed.
//
// It is emitted only for agents at Depth > 0. A top-level Agent's Run performs no drain and emits
// no such event: a top-level interjection is the host's own Interject call between the Steps it
// drives, which stays event-free (ADR 0025).
type ChildInterjectionEvent struct {
	EventBase
	Input  UserInput
	Landed bool
	Reason UndeliveredReason
}

// UndeliveredReason names why a message addressed to a running sub-agent never reached its model —
// the Reason a Landed:false ChildInterjectionEvent carries. The zero value is "no reason": a landed
// message, or an emitter that predates the field.
type UndeliveredReason string

const (
	// UndeliveredCompleted is a child that finished its run — its own reply — before reaching the
	// boundary the message was waiting for.
	UndeliveredCompleted UndeliveredReason = "completed"
	// UndeliveredCapped is a child the engine stopped at its step cap before that boundary.
	UndeliveredCapped UndeliveredReason = "capped"
	// UndeliveredFaulted is a child whose run failed before that boundary: a faulted Exchange, a
	// Run error, or a recovered panic.
	UndeliveredFaulted UndeliveredReason = "faulted"
	// UndeliveredCancelled is a child whose run ended cancelled before that boundary without a
	// stop finding it running — a delegation the cancel of the whole Turn reached before its child
	// started (ADR 0088 D2).
	UndeliveredCancelled UndeliveredReason = "cancelled"
	// UndeliveredStopped is a child a stop found running before that boundary: the human's stop of
	// that one child (Agent.StopChild), after which the parent's Turn went on without it, or the
	// cancel of the whole Turn, which stops every running child the same way (ADR 0088 D2).
	UndeliveredStopped UndeliveredReason = "stopped"
	// UndeliveredRefused is a child that did not take the message: one still running that refused
	// to commit it into its Exchange at the boundary, or one that never ran at all — on the
	// sub_agent and the workflow path alike. The message and everything queued behind it never
	// landed.
	UndeliveredRefused UndeliveredReason = "refused"
)

// ApprovalPhase names the point in one Approval's life that an ApprovalEvent reports.
type ApprovalPhase string

const (
	// ApprovalRequested reports that the gate has been RAISED and the Approver is now being
	// consulted — emitted before the (blocking) consultation, so an observer learns that a human
	// is being waited on while the wait is still happening. Only the gates that actually reach the
	// Approver raise it: a call cleared by the remembered allow-for-session, one answered by an
	// Allow rule, and one refused because no Approver is configured raise no Approval and emit no
	// requested phase.
	ApprovalRequested ApprovalPhase = "requested"
	// ApprovalDecided reports the verdict the Approver returned for that same request. An
	// Approver that FAILED produces neither this phase nor a verdict — the error is reported as
	// an ErrorEvent instead — so a requested phase is not guaranteed a decided one.
	//
	// A gate an Allow rule answered (Config.AllowRules) emits this phase ALONE, with Decision
	// ApprovalAllowedByRule and the answering rules on ApprovalEvent.Rules: nobody was waited on,
	// so there is no requested phase, but the call was cleared without the human and that must be
	// observable — the approval-decided Moment fires for it (ADR 0096 §3). A call cleared by the
	// remembered allow-for-session still emits nothing: the human already answered it.
	ApprovalDecided ApprovalPhase = "decided"
)

// ApprovalAllowedByRule is the decided-phase Decision of a gate an Allow rule answered in the
// Approver's place (ApprovalDecided). It is an EVENT spelling only: no Approver returns it, and an
// Approver that did would be read as a deny like any unknown verdict.
const ApprovalAllowedByRule ApprovalDecision = "allowed-by-rule"

// ApprovalEvent reports that an Approval was requested/decided for a tool call.
// (The decision is obtained synchronously via the Approver; this event is for
// observers — TUI display, bench accounting.)
//
// One Approval produces the event TWICE — once at ApprovalRequested and once at ApprovalDecided,
// carrying the same Request — so that the WAIT itself is observable and not only its outcome.
// Decision is the zero value on the requested phase and carries meaning only on the decided one;
// a consumer that wants one note per Approval (the TUI transcript) folds ApprovalDecided alone.
//
// Rules is set only on a decided phase whose Decision is ApprovalAllowedByRule: the Allow rules
// that answered the gate, in first-use order — one for an MCP server, one or more for a `terminal`
// line whose simple commands different rules covered. Each carries its text and its layer, which
// is what the transcript names ("allowed by project rule `go test`"). A rule's text comes from a
// config file a repository may ship, so a Driver treats it as untrusted display text.
type ApprovalEvent struct {
	EventBase
	Phase    ApprovalPhase
	Request  ApprovalRequest
	Decision ApprovalDecision
	Rules    []AllowRule
}

// QuestionEvent reports that a question was put to the human and is now waited on — the
// counterpart of an ApprovalEvent's requested phase for the Asker rather than the Approver. It is
// emitted BEFORE the wait begins (before the question queues for the prompt slot the Approval
// gate shares), so an observer learns that a human is being waited on while the wait is still
// happening; it is the event the `question-asked` notice fires on.
//
// Three places raise one: the ask_user tool (through the per-call carrier the engine installs,
// WithQuestionAnnouncer), a recipe's prompt for a required input its launch text left unbound,
// and a Workflow's `ask` stage — a foreground one through the same recipe prompt, a background
// one once it queues in the session's background prompts (ADR 0089). Each is raised only where a
// human can be asked: with no Asker configured none of the three asks anything, so none emits.
//
// Request is the question as the human sees it: the text, the offered choices (an `ask` stage's
// options), whether several may be picked, and — for a question a sub-agent asked — who asked it.
// There is no answered counterpart: the answer is the result the asking call returns.
//
// The Request's text comes from the model or from a recipe a repository may ship, so a Driver
// treats it as untrusted display text.
type QuestionEvent struct {
	EventBase
	Request AskRequest
}

// TurnEvent reports that a Turn reached its quiescent boundary — the loop's own Turn boundary made
// observable, emitted once per StepResult the engine hands back. Like SubAgentPhaseEvent it is
// OBSERVATION-ONLY: nothing in the loop reads it, no conversation state depends on it, and a Driver
// that ignores it loses only the boundary notification.
//
// EventBase.Turn is the index of the Turn that just ended, Depth its nesting level and CallID the
// spawning delegation's id — a child's Turns are reported on the same stream at Depth > 0, since a
// sub-agent runs the same loop.
//
// Status, Faulted and StepCapped mirror the StepResult the boundary produced, and carry that
// type's meanings exactly: Faulted marks a Turn the loop ABANDONED rather than completed, and
// StepCapped an Exchange the delegate step cap ended rather than the model. Both are orthogonal to
// Status, so an observer that only wants finished work must read them alongside it. A Turn ended by
// cancellation reports StatusCancelled.
type TurnEvent struct {
	EventBase
	Status     StepStatus
	Faulted    bool
	StepCapped bool
}

// ReactionFiredEvent reports that a Reaction acted — the ONE firing event of the Reaction core
// (ADR 0076 D1). A firing is a reaction that did something: an engine builtin such as a Floor guard, or a
// reaction armed beside them, at the Moment it fired on.
//
// Reaction is the reaction's id — for a builtin, the same config key a user writes in config.yaml
// (`tool-call-repair`, `tool-loop-breaker`, …), so an observer never has to map an internal name
// back to the switch that turns the behaviour off. Origin says whose reaction it was, Moment where
// in the loop it fired, Action what it did ("retry", "intercept", "defer", "cap", …), and Detail
// is optional supporting text a renderer may show verbatim or ignore.
type ReactionFiredEvent struct {
	EventBase
	Reaction string // the reaction's id, e.g. "tool-call-repair"
	Origin   Origin // engine (builtin or bench-armed) or user
	Moment   Moment // where in the loop it fired
	Action   string // what it did, e.g. "retry"
	Detail   string // optional supporting text; may be empty
}

// SeamClosedEvent reports that one SEAM finished passing: its Reaction cascade ran to its end
// and the loop is about to move on with whatever working value came out of it. It is the event
// behind the five seam-closing notices (Moment.Closing), so a user-origin observe entry can watch
// an in-loop point from the post-hoc half of the vocabulary (ADR 0076 A6).
//
// Seam is the seam that closed — one of the five seam Moments, never a notice. Fired lists the
// ids of the reactions that were booked as firings during the pass, in the order they fired; a
// pass in which nothing acted carries an empty list, and the event is still emitted, because
// "the seam passed and nothing happened" is the fact an observer most often wants.
//
// Value is the seam's PAYLOAD as fire received it: *Request at pre-request, PostResponseMoment at
// post-response, *ToolCallEdit at pre-tool-exec, ToolResultMoment at post-tool-result and
// *Conversation at history-rewrite. It is a READ-ONLY reference and it is valid only for the
// duration of Emit — a sink must not retain it, hand it to another goroutine, or write through
// it. A sink that wants any of it beyond the call takes its own copy of the fields it needs; the
// engine keeps mutating the working value the moment Emit returns.
//
// On the headless line contract it is OPT-IN: eventjson's Writer forwards it and writes nothing
// unless its Options.Seams is set, and the line it then writes carries Seam (as the closing
// notice's name) and Fired only — never Value, because a serialized payload of arbitrary shape is
// not something a documented stdout contract can promise.
type SeamClosedEvent struct {
	EventBase
	Seam  Moment   // the seam that closed
	Fired []string // the ids of the reactions booked as firings, in firing order
	Value any      // the seam's payload, read-only and valid only during Emit
}

// ErrorEvent reports a localised, recovered fault — a tool or Reaction panic
// caught at the extension boundary, or a tool execution error (ADR 0007). It does
// not imply the loop stopped.
type ErrorEvent struct {
	EventBase
	Source string // tool name / reaction id / "loop"
	Err    string
}

// ApproverErrorPrefix opens the Err of the ErrorEvent the loop (Source "loop") emits when its
// Approver fails on a raised gate — the outcome that closes an ApprovalRequested with no
// ApprovalDecided. It is a shared constant so an observer that folds outstanding gates (the side
// panel's sub-agent rows) recognises that close by the same text the emit writes.
const ApproverErrorPrefix = "approver: "

// PruneEvent reports that the engine dropped stale tool results from the conversation it
// keeps — a structural rewrite of history at a Turn boundary, performed so a long Exchange
// stops spending its window on output the model has already acted on. Like Compaction it is
// engine behaviour rather than an armed Reaction, so it survives Bypass, and like Compaction it
// changes what the next request carries: the pruned results are replaced by a one-line stub
// naming the call, and re-running that call is how a model gets the content back.
//
// Results is how many tool results the pass replaced; Tokens is the engine's estimate of what
// that freed, on the same terms the window budget is measured in. Both are reported as the
// engine counted them — a Driver renders them verbatim and derives nothing from them, so no
// surface has to hold a chars-per-token ratio of its own to say what happened. Notice renders
// the one sentence every Driver shows, so no surface holds its own spelling of the pass.
//
// It carries EventBase like every variant, so a prune inside a delegated run reaches the
// parent's observer at the child's Depth and spawning CallID and is rendered inside that
// child's run rather than the parent's conversation.
type PruneEvent struct {
	EventBase
	Results int
	Tokens  int
}

// Notice is the human-facing sentence for one pruning pass: how many tool results it replaced and
// about how many tokens that freed, both as the engine counted them.
func (e PruneEvent) Notice() string {
	return fmt.Sprintf("pruned %d tool results (~%d tokens)", e.Results, e.Tokens)
}

// RefClippedEvent reports that a reference the user attached to a message — an `@file` or an
// attached Skill body — entered the conversation clipped to its structural bound rather than
// whole. It is a NOTE, never a fault: the message went ahead and the block it carries still
// shows the reference's head and tail with the shared elision marker between them, so the model
// can read the rest through read_file ranges. A Driver renders it beside the missing-reference
// ErrorEvent but as a note, because a clip that worked is not an error.
//
// Ref is the reference as the user wrote it (the @path, or the Skill's `/id`). Tokens is the
// bound the block was clipped to; Absolute says which bound that was — the fixed per-reference
// cap (true) or the reference's share of the History allocation (false), which binds instead on a
// small window. Notice renders the one sentence every Driver shows, so no surface holds its own
// spelling of the clip.
type RefClippedEvent struct {
	EventBase
	Ref      string
	Tokens   int
	Absolute bool
}

// Notice is the model-facing and human-facing sentence for one clip: which reference, the bound
// it was clipped to, and how to read the rest. The share case names its bound so the two never
// read alike — a 32k clip on a large window and a share clip on a small one are different facts.
func (e RefClippedEvent) Notice() string {
	bound := fmt.Sprintf("%d", e.Tokens)
	if e.Tokens >= 1000 && e.Tokens%1000 == 0 {
		bound = fmt.Sprintf("%dk", e.Tokens/1000)
	}
	if e.Absolute {
		return fmt.Sprintf("%s clipped to %s tokens — read_file ranges for the rest", e.Ref, bound)
	}
	return fmt.Sprintf("%s clipped to %s tokens (its share of the context window) — read_file ranges for the rest", e.Ref, bound)
}

// MalformedChunksEvent reports that an Upstream reply which ended SUCCESSFULLY skipped stream
// chunks it could not decode (the provider's Delta.MalformedChunks on the terminal Done). It is a
// NOTE, never a fault: the reply was used as delivered, but text or a tool call those chunks
// carried may be missing from it, so a reply that looks clean is not silently trusted as whole.
// A faulted stream carries the count in its fault message instead and never emits this event.
//
// Count is the number of chunks that reply dropped, always positive — a reply with nothing
// dropped emits no event. Notice renders the one sentence every Driver shows, so no surface holds
// its own spelling of the drop.
type MalformedChunksEvent struct {
	EventBase
	Count int
}

// Notice is the human-facing sentence for one reply's dropped chunks: how many were skipped and
// what that may have cost the reply.
func (e MalformedChunksEvent) Notice() string {
	noun := "chunks"
	if e.Count == 1 {
		noun = "chunk"
	}
	return fmt.Sprintf("the reply dropped %d malformed stream %s — text may be missing", e.Count, noun)
}

// ReasoningCutEvent reports that the engine ended a reply which had streamed reasoning past the
// model's limit while it showed nothing else, and asks again with reasoning off (ADR 0050,
// amendment 2026-12-24). It is a NOTE, never a fault. The StreamResetEvent that discards the cut
// reply follows it, so a Driver's note must outlive that reset.
//
// Tokens is apogee's own estimate of the reasoning streamed so far, never a server's count; Chars
// is the same reasoning in bytes; Limit is the limit in tokens the estimate reached. The cut
// request reports no usage, so no UsageEvent accounts for it. Notice renders the one sentence
// every Driver shows.
type ReasoningCutEvent struct {
	EventBase
	Tokens int
	Chars  int
	Limit  int
}

// Notice is the human-facing sentence for one cut: roughly how much was reasoned, and what the
// engine does next.
func (e ReasoningCutEvent) Notice() string {
	return fmt.Sprintf("reasoning cut off after about %d tokens with nothing shown — asking again with reasoning off", e.Tokens)
}

// UsageEvent reports the token accounting an Upstream reply carried — the prompt
// (context) tokens, the generated completion tokens, and their total — once a Turn's
// stream reaches its terminal Done. A server that omits usage emits no UsageEvent, so an
// observer that never sees one simply has no token counts (the zero state). It is the
// observability spine for the live context-usage gauge and a tokens/sec readout: an
// observer reads the latest Depth-0 UsageEvent for the current context fill and times the
// completion against its own clock for throughput. Like every variant it nests by Depth, so
// a sub-agent's usage reaches the parent's observer at its nesting level.
//
// Cumulative carries the EMITTING agent's running totals for the whole session as one Usage —
// every completion it has accounted for, itself included — so a Driver reports session usage
// by keeping the LATEST event per agent instead of summing a stream it may have joined late
// or partially. It obeys the same latest-wins rule as the fill fields above (Usage.Adopt is
// that fold). It is per-emitting-agent: a sub-agent counts only its OWN calls (it starts from
// zero and its totals are never folded into the parent's), so an observer groups readings by
// the Depth and CallID stamps every event already carries and sums the agents it wants.
//
// Maintenance marks an accounting event that is NOT a Turn's completion — today the
// Compaction call, whose tokens are real but whose prompt/completion counts describe the
// summarizer's own request rather than the conversation's current fill. A reader of the
// live gauge or a tokens/sec clock MUST skip a Maintenance event; a reader of the
// cumulative totals accepts it, which is what keeps session usage honest across a fold.
//
// DelegateFold marks the one Maintenance reading that is NOT a Compaction: the engine's fold of
// a capped delegate's conversation, written for the parent as the summary a delegate stopped at
// a bound never got to report (agent.finishAtStepCap). The call spends tokens exactly as a
// Compaction does, so Maintenance is set too and the readings above treat it alike — but the
// emitting agent's conversation is left untouched, so a Driver that writes a "context compacted"
// trace off a Maintenance reading MUST skip one carrying this flag: nothing was compacted.
//
// Model is the model the EMITTING agent is bound to — the id it puts on the wire, not a
// display spelling — so a reading says which model produced it as well as how big it was. It
// rides here rather than on a lifecycle event because it is a property OF the reading: a
// delegation routed to the Sub-agent server (ADR 0045) fills a window on a model of its own,
// and a Driver that paints the child's fill can name that model beside it without tracking a
// second stream. An agent bound late (before the first heartbeat) leaves it empty, which is
// the same absence a Driver already tolerates in its own footer.
//
// ContextWindow is the window that fill sits in — the EMITTING agent's own bound window, on
// Model's terms exactly and for the same reason: a routed sub-agent works against the Delegation
// target's window (ADR 0045), which may be a fraction of the session's, so a fill painted against
// the session's limit would be a wrong number rather than a missing one. 0 means the emitting
// agent knows no window (none discovered, none pinned), and a Driver falls back to its own —
// which is what every unrouted reading amounts to, the child inheriting the parent's window
// verbatim.
//
// ServedModel is the id the server put on the reply itself — what it actually ANSWERED with —
// where Model is what the agent asked for. The two differ whenever the server resolves the
// requested id to something else: an alias, an aggregator routing to a backing model, a
// launcher that swapped what a profile serves. It is the response's own `model` field, taken
// verbatim, and empty when the server sends none — an absence a reader shows as unknown rather
// than filling in from Model, since the point of the field is to catch the two disagreeing.
type UsageEvent struct {
	EventBase
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	// CachedPromptTokens is the share of PromptTokens the server answered from its prefix cache,
	// where it reports one at all (0 everywhere else). It is INFORMATIONAL: the Budget never
	// reads it, because a cached prompt token is still context the model must read — only the
	// bill differs. A surface shows it beside the prompt count, never instead of it.
	CachedPromptTokens int
	Model              string
	ContextWindow      int

	// Cumulative is the emitting Agent's running accounting after this call — Calls included, so
	// a reading with none behind it is the absence of accounting (Usage). Its CachedPromptTokens
	// is the running sum of CachedPromptTokens over this Agent's calls, on the same terms exactly
	// — and informational on the fill field's.
	Cumulative Usage

	// CostMicros is THIS call's priced amount in millionths of the currency unit, and Priced says
	// whether it was priced at all (ADR 0093 decisions 3 and 4): the emitting Agent priced it once,
	// when it recorded the call, at the Price of the server it was bound to (Config.Price). An
	// unpriced call carries 0 and false — counted as unpriced in Cumulative, never as free. Like the
	// fill fields above it is the call's own figure; Cumulative carries the running sums.
	CostMicros int64
	Priced     bool

	Maintenance  bool
	DelegateFold bool
	ServedModel  string

	// FinishReason is the reason the upstream gave for ending the reply this reading describes —
	// "stop", "length", "tool_calls", or whatever else the server named (the set is open) — taken
	// off the call's terminal Done. It is observation only, like the fill fields: a reader tells a
	// reply cut at its output cap ("length") from one that ended on its own.
	FinishReason FinishReason
}

// ContextEstimateEvent reports the engine's estimate of the EMITTING agent's context fill between
// two Upstream readings: the last reported reading at that agent's depth (the prompt plus
// completion of its last non-Maintenance UsageEvent) plus the estimated tokens of every message
// appended since — where the reply the result answers reported no usage, so no reading describes
// the request it came from, the agent's own context estimate. It follows the
// ToolResultEvent of each tool-result append, at the same depth, so a Driver's gauge can move while
// a step's results land instead of waiting for the next reply's UsageEvent.
//
// It is an ESTIMATE and never a reading: the next UsageEvent at the same depth supersedes it, and a
// reader of the cumulative totals never adds it. Calibrated reports whether the estimator has been
// calibrated against a real reading yet — false means the figure rests on the uncalibrated
// chars-per-token default, which a surface may show as rougher.
type ContextEstimateEvent struct {
	EventBase
	Tokens     int
	Calibrated bool
}

// TaskItem is one row of a TaskListEvent: the task's text as the model wrote it and whether the
// model has marked it finished. It mirrors the engine's own task-list row in domain-only types, so
// a Driver folds the list without importing the engine's task-list package (ADR 0010).
type TaskItem struct {
	Text string
	Done bool
}

// TaskListEvent reports the EMITTING agent's task list as it now stands, after a successful
// task_list call replaced it (ADR 0072): Items is the COMPLETE list in the model's order — never a
// delta, because the tool itself replaces the whole list — and empty when the call cleared it.
// Every depth emits its own: a delegation keeps a list of its own, so a child's event carries the
// child's identity and its list, never the parent's. It follows the ContextEstimateEvent of the
// call's tool-result append, so a Driver's panel moves when the model ticks a task off rather
// than at the next reply.
//
// It reports a CHANGE the model made and nothing else: the /clear boundary and a resume do not
// emit one — a Driver resets its fold at /clear and rebuilds it on resume from the stored entries.
type TaskListEvent struct {
	EventBase
	Items []TaskItem
}

// ContextCostEvent reports the EMITTING agent's standing context cost at a Turn's end: Cost is the
// agent's own ContextCost report (ADR 0079) as that boundary leaves it — the standing system rows
// and the tool surface, each with its bytes and token estimate. It is emitted once per Turn
// boundary, right after that boundary's TurnEvent, at every depth with the emitting agent's
// identity, so a Driver can split its latest context estimate into the standing rows and the
// conversation history (history = estimate − Cost.Tokens) without a call into the engine. It is an
// estimate over the session's chars→token ratio, never a reading, and adds nothing to the totals.
type ContextCostEvent struct {
	EventBase
	Cost ContextCost
}

// AuditEvent surfaces one audit entry — a tool call, the guardrail decision it
// cleared/was blocked by, and whether its result errored — to the EventSink as the
// executor decides it (security-review M1). The event stream IS the audit trail: no
// in-process copy is kept, so an observer (or a snapshot or log shipper) is where the
// trail lives. Because a sub-agent emits through the parent's EventSink at Depth > 0, a
// delegated call's audit entry reaches the same observer at its nesting depth instead of
// vanishing with the discarded child Agent.
//
// The payload carries security.AuditDecision in domain-only types: the agent layer
// (which imports both domain and security) constructs it, so domain keeps its
// no-upward-dependency property (ADR 0010). Decision is the audit decision as a
// string (e.g. "allowed", "dangerous-refused", "circuit-tripped").
type AuditEvent struct {
	EventBase
	Tool string
	// CallID is the AUDITED call's id — the tool call this record is about. It shadows
	// EventBase.CallID, which is a different fact (the sub_agent call that spawned the
	// emitting agent, empty at Depth 0): both travel, and the spawning one is reached as
	// ev.EventBase.CallID. Pinned by TestAuditEventCallIDShadowsTheSpawningCall.
	CallID   string
	Decision string
	Reason   string // the guardrail reason, if any
	IsError  bool   // whether the recorded result was a tool-level error
}

// The two values WireEvent.Direction takes — which half of one Upstream round-trip the event
// carries. They are plain string constants rather than a named type because Direction is the
// event's own field and no other surface switches on the vocabulary; naming them here is what
// stops a consumer spelling the words itself.
const (
	// WireDirectionRequest is the body the engine posted to the Upstream.
	WireDirectionRequest = "request"
	// WireDirectionResponse is what the Upstream answered with.
	WireDirectionResponse = "response"
)

// WireEvent reports the RAW PROTOCOL of one half of one Upstream round-trip — the request body
// the loop's model call put on the wire, or the response payload it read back — so a human can
// see what was actually exchanged when a model behaves in a way the rendered transcript cannot
// explain. It is emitted only while Config.Inspector arms the capture; a Config that leaves it
// false produces none of these at all, and the engine builds nothing to produce them with.
//
// Direction is WireDirectionRequest or WireDirectionResponse. Payload is the bytes as text: the
// marshalled JSON request body, or the response's raw payload lines newline-joined in arrival
// order. Headers are never carried, so the Upstream API key cannot reach an observer through this
// event. Nothing is retained by the engine — the event IS the report, and an observer that wants
// history keeps its own (the TUI's Inspector holds a bounded ring).
//
// Like every variant it carries EventBase, so a record is attributable to the Agent that made the
// call: Turn, Depth and the spawning CallID of a delegated run. Traffic from a sub-agent SHARING
// its parent's Upstream client (an unrouted spawn) is stamped with the parent's identity, which is
// the honest fact about a shared connection; a routed spawn builds its own client and is stamped
// with its own.
//
// That includes a background workflow's unrouted children, which share the session's client while
// the conversation goes on Stepping: their records carry the top-level Agent's Turn index as it
// stands when each record is observed — the Turn the conversation is taking, or the next one when
// it is idle — never the Turn the workflow was launched from. It orders the record against the
// conversation; it does not name a Turn the child took.
//
// It crosses the engine seam as DATA, not as a control surface: ADR 0031's wire-silence invariant
// forbids the engine growing a network-facing control surface, and a domain.Event delivered
// in-process to whatever sink the Driver installed is exactly the benchable-all-the-way-up shape
// invariant 4 asks for — a bench observes this stream the same way the TUI does, with no socket
// between them.
type WireEvent struct {
	EventBase
	Direction string
	Payload   string
}

// UpstreamAttemptEvent reports the measurement of ONE HTTP attempt a model call made against its
// Upstream (ADR 0085): which server it went to, how long the first byte, the first model delta and
// the last one took, how many output tokens the server reported and how the attempt ended. Every
// attempt is reported — a retried POST, a failed one and a cancelled one included — at every depth
// and for compaction's summary call as well as a Turn's, so a Driver that records them (the
// per-server stats store, the Inspector, the headless stream) sees every request the session made.
//
// It is OBSERVATION ONLY: nothing in it reaches history, the transcript, the token accounting or
// the model, and a Driver that ignores it loses nothing but the measurement. It is emitted only
// for a call made over a Client stamped with its server's identity (provider.WithServerIdentity,
// which every engine dial carries); an Upstream that is not such a Client yields none.
//
// Every duration is timed from the attempt's send, so TTFB ≤ TTFT ≤ Last ≤ Duration wherever each
// was reached, and a zero means not reached. Endpoint is already redacted to scheme, host and path.
// OutputTokens 0 means the server reported none — never an estimate to be made. Outcome is one of
// the provider's closed vocabulary: "ok", "http_<code>", "overflow", "in_band", "transport",
// "idle", "stream_fault" or "cancelled" — the last caused by the caller, never by the server.
type UpstreamAttemptEvent struct {
	EventBase
	// Server is the server entry's name; Endpoint its redacted endpoint.
	Server   string
	Endpoint string
	// Model is the model id the server answered with, else the one the request asked for.
	Model string
	// RequestID is shared by every attempt of one model call; Index is the attempt's 0-based
	// position within it.
	RequestID string
	Index     int
	// TTFB is send → first body byte (keep-alives count); TTFT send → first model delta; Last
	// send → last model delta; Duration send → the attempt's end.
	TTFB     time.Duration
	TTFT     time.Duration
	Last     time.Duration
	Duration time.Duration
	// OutputTokens is the completion token count the server reported, 0 when it reported none.
	OutputTokens int
	// Outcome is how the attempt ended (see the vocabulary above).
	Outcome string
	// FinishReason is the reason the upstream gave for ending the reply ("stop", "length",
	// "tool_calls", …; the set is open), taken off the attempt's terminal Done — empty for an
	// attempt that ended any other way, which named none.
	FinishReason FinishReason
}

// UpstreamSeat names which shared Upstream an UpstreamSwitchedEvent moved.
type UpstreamSeat string

const (
	// UpstreamSeatSession is the session's own Upstream — the one the top-level agent and every
	// unrouted sub-agent share — whichever agent on it hit the fault.
	UpstreamSeatSession UpstreamSeat = "session"
	// UpstreamSeatSubAgents is a routed Sub-agents seat: the Upstream a sub-agents-server entry
	// gives the delegations routed to it.
	UpstreamSeatSubAgents UpstreamSeat = "sub-agents"
)

// UpstreamSwitchedEvent reports that a seat's Upstream failed over to a fallback server (ADR 0105; a
// `servers:` entry's `fallback:` list): the entry's server faulted with a fault a different server
// could be expected not to share, it did not recover within the entry's `fallback-after:` grace
// window, and every agent on that seat now continues on the named fallback. A seat switches
// one-way and once — it never moves back by itself — so one switch is one event, however many
// agents share the seat.
//
// FromServer and FromModel name the entry and model the seat was on; ToServer and ToModel the
// fallback it moved to. Fault is a short label of the fault that triggered the switch. Waited is
// how long the grace window ran before the switch — the time spent waiting for the primary to
// recover. Seat names the seat that moved, never the emitter's depth: an unrouted sub-agent that
// hit the fault moves the session's seat. Notice renders the one sentence every Driver shows.
type UpstreamSwitchedEvent struct {
	EventBase
	FromServer string
	FromModel  string
	ToServer   string
	ToModel    string
	Fault      string
	Waited     time.Duration
	Seat       UpstreamSeat
}

// Notice is the human-facing sentence for one switch: which server failed and how, where the run
// continues, and how long it waited first, rounded to the second.
func (e UpstreamSwitchedEvent) Notice() string {
	return fmt.Sprintf("apogee: %s failed (%s); continuing on %s (%s) after waiting %s",
		e.FromServer, e.Fault, e.ToServer, e.ToModel, e.Waited.Round(time.Second))
}

// UpstreamLoadingEvent reports that a model call found its server still loading its model — the
// HTTP 503 llama-server answers with while it loads — and is waiting the load out rather than
// giving up. It is emitted once per model call, as that call's wait starts, at every depth and for
// compaction's summary call as well as a Turn's, so a user staring at a quiet screen learns why.
//
// It is OBSERVATION ONLY: nothing in it reaches history, the transcript the model reads, the
// token accounting or the model, and a Driver that ignores it loses nothing but the explanation.
// A call that yields the wait to a fallback server (an entry naming `fallback:`, whose
// `fallback-after:` grace governs instead) never waits, so it emits none.
//
// Server is the bound `servers:` entry's name, "" when the host names none; Model is the model the
// call asked for. Notice renders the one sentence every Driver shows.
type UpstreamLoadingEvent struct {
	EventBase
	Server string
	Model  string
}

// UpstreamLoadingBound is how long a call waits on a loading server before it gives up, as the
// Notice words it. It restates the provider's loading-wait backstop (provider.LoadingBackstop),
// which the domain does not import (ADR 0010); a test in internal/agent, which imports both, fails
// when the two disagree.
const UpstreamLoadingBound = 10 * time.Minute

// Notice is the human-facing sentence for one wait: which server is loading and how long the call
// will wait for it. A server with no name is "this server".
func (e UpstreamLoadingEvent) Notice() string {
	server := e.Server
	if server == "" {
		server = "this server"
	}
	return fmt.Sprintf("%s is still loading its model (HTTP 503) — waiting up to %s", server, noticeDuration(UpstreamLoadingBound))
}

// noticeDuration renders d the way a Notice words a bound: time.Duration's own form with a
// trailing zero unit dropped, so a whole number of minutes reads "10m" (never "10m0s") and a whole
// number of hours "1h" (never "1h0m0s"), while 90 seconds still reads "1m30s".
func noticeDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// SnapshotPhase names the point in one undo snapshot capture that a SnapshotEvent reports.
type SnapshotPhase string

const (
	// SnapshotCapturing reports that the capture taken before a pending call is still running
	// once a short notice grace has passed: a delay before the Driver says anything, never a
	// deadline on the capture itself. A capture that finishes inside the grace announces nothing.
	SnapshotCapturing SnapshotPhase = "capturing"
	// SnapshotCaptured reports that a capture announced as capturing finished and succeeded; Took
	// is how long it ran. A cancelled or failed capture reports none.
	SnapshotCaptured SnapshotPhase = "captured"
	// SnapshotSkipped reports that a capture left out files over Bound; Paths names the ones newly
	// left out this session.
	SnapshotSkipped SnapshotPhase = "skipped"
)

// snapshotNoticePaths is how many skipped paths a SnapshotSkipped Notice names before it counts
// the rest.
const snapshotNoticePaths = 5

// SnapshotEvent reports the undo snapshot (ADR 0074) a mutating call waits on before it runs: a
// capture that is taking long enough to say so, the capture finishing, or the files it left out
// because they are larger than the bound apogee keeps a copy of.
//
// It is OBSERVATION ONLY: nothing in it reaches history, the transcript the model reads, the token
// accounting or the model, and a Driver that ignores it loses nothing but the explanation of a
// quiet screen and the names of the files undo cannot restore.
//
// ToolCallID is the pending call the capture runs before, "" where no call is pending — its own
// member, never EventBase.CallID, which names the spawning delegation. Phase says which point is reported. Paths is the
// workspace-relative paths left out, set on skipped only; they are workspace file names and
// therefore untrusted text, so a Driver strips terminal escapes before it renders them. Bound is the
// size in bytes over which a file is left out, as the skipped Notice words it. Took is how long the
// capture ran, set on captured only. Notice renders the one sentence every Driver shows; it names
// no key, since how a run is stopped is each Driver's own to say.
type SnapshotEvent struct {
	EventBase
	ToolCallID string
	Phase      SnapshotPhase
	Paths      []string
	Bound      int64
	Took       time.Duration
}

// Notice is the human-facing sentence for one phase. A skipped sentence names the first five
// paths in sorted order and counts the rest.
func (e SnapshotEvent) Notice() string {
	switch e.Phase {
	case SnapshotCapturing:
		return "taking the undo snapshot of the workspace"
	case SnapshotCaptured:
		return fmt.Sprintf("undo snapshot taken (%s)", noticeElapsed(e.Took))
	case SnapshotSkipped:
		return e.skippedNotice()
	default:
		return ""
	}
}

// skippedNotice is the skipped phase's sentence: the count, the bound, the first paths sorted and
// how many more there are.
func (e SnapshotEvent) skippedNotice() string {
	sorted := slices.Clone(e.Paths)
	slices.Sort(sorted)
	noun := "files"
	if len(sorted) == 1 {
		noun = "file"
	}
	named := sorted
	if len(named) > snapshotNoticePaths {
		named = named[:snapshotNoticePaths]
	}
	sentence := fmt.Sprintf("the undo snapshot leaves out %d %s over %s: %s",
		len(sorted), noun, noticeBytes(e.Bound), strings.Join(named, ", "))
	if rest := len(sorted) - len(named); rest > 0 {
		sentence += fmt.Sprintf(" and %d more", rest)
	}
	return sentence
}

// noticeBytes renders a size bound the way a Notice words it: whole mebibytes as "64 MiB", whole
// kibibytes as "512 KiB", anything else in bytes.
func noticeBytes(n int64) string {
	const kib, mib = 1 << 10, 1 << 20
	switch {
	case n > 0 && n%mib == 0:
		return fmt.Sprintf("%d MiB", n/mib)
	case n > 0 && n%kib == 0:
		return fmt.Sprintf("%d KiB", n/kib)
	default:
		return fmt.Sprintf("%d bytes", n)
	}
}

// noticeElapsed renders a measured duration the way a Notice words it: to the millisecond under a
// second, to a tenth of a second under a minute, and to the second beyond, with a trailing zero
// unit dropped as noticeDuration does.
func noticeElapsed(d time.Duration) string {
	switch {
	case d < time.Second:
		return d.Round(time.Millisecond).String()
	case d < time.Minute:
		return d.Round(100 * time.Millisecond).String()
	default:
		return noticeDuration(d.Round(time.Second))
	}
}

// MCPServerPhase names the point in one MCP server's connection life that an MCPServerEvent
// reports (ADR 0111 decision 8).
type MCPServerPhase string

const (
	// MCPServerDialling reports that a dial of the server has begun: at startup, on a reconnect, or
	// when a server is added mid-session.
	MCPServerDialling MCPServerPhase = "dialling"
	// MCPServerConnected reports that a dial finished with a live session; Tools is the number of
	// tools the server offers. Those tools join the menu at the next idle point (ADR 0109), not
	// when this is emitted.
	MCPServerConnected MCPServerPhase = "connected"
	// MCPServerFailed reports that a dial finished without a session; Cause is the failure's text,
	// and Kept says whether an earlier connection still serves.
	MCPServerFailed MCPServerPhase = "failed"
	// MCPServerDisconnected reports that a live session ended — closed on purpose, or lost when the
	// server died or dropped its connection on its own; Reason says which.
	MCPServerDisconnected MCPServerPhase = "disconnected"
)

// MCPDisconnectReason says why an MCPServerEvent's disconnected phase ended a live session.
type MCPDisconnectReason string

const (
	// MCPDisconnectRemoved: the server was removed from the configuration mid-session.
	MCPDisconnectRemoved MCPDisconnectReason = "removed"
	// MCPDisconnectDenied: a `url-safety:` change now denies the endpoint the server is connected
	// on, so its session was closed.
	MCPDisconnectDenied MCPDisconnectReason = "denied"
	// MCPDisconnectLost: the session ended on its own — the server exited, dropped its connection
	// or broke the transport (an oversize message, a failed stream) — while apogee still held it.
	// Its tools are withdrawn and it is never re-dialled on its own: the `/settings` retry does that.
	MCPDisconnectLost MCPDisconnectReason = "lost"
)

// MCPServerEvent reports one MCP server's connection lifecycle (ADR 0111 decision 8): a dial
// starting (dialling), a dial finishing (connected or failed), or a live session closed
// (disconnected), on purpose or lost. A reconnect is dialling then connected or failed, with no disconnected between.
// It is emitted when a dial starts and when it finishes, not at the idle-point commit that brings a
// server's tools into the menu (ADR 0109), so every Driver, watch mode and a resumed session read
// the same per-server state from the Event stream and the journal.
//
// Unlike every other variant, the engine never emits it — the engine stays MCP-blind. The
// composition root that owns the dials emits it through the engine's serialised sink. Its
// EventBase is therefore always zero: a server belongs to the session, not to any agent, Turn or
// delegation.
//
// Server is the configured server's name and Transport its transport ("stdio", "sse", ...);
// Project says the server comes from the Project config rather than the global one. Tools is the
// tool count on connected, 0 otherwise. Cause is the failure's text on failed, and why the
// session ended on a disconnected one whose Reason is lost; "" otherwise.
// Kept is true on a failed reconnect while the previous connection still serves (its tools stay
// in the menu); it is false on every other phase. Reason is set on disconnected only. Server,
// Transport and Cause are untrusted text: a Driver strips terminal escapes before it renders them.
type MCPServerEvent struct {
	EventBase
	Server    string
	Transport string
	Project   bool
	Phase     MCPServerPhase
	Tools     int
	Cause     string
	Kept      bool
	Reason    MCPDisconnectReason
}

// WorkflowPhase names the point in a Workflow's life that a WorkflowPhaseEvent reports.
type WorkflowPhase string

const (
	// WorkflowStarted reports that a Workflow has begun: its folder exists and it has an id. It is
	// the first phase of every run, a resumed one included, and carries Stages.
	WorkflowStarted WorkflowPhase = "started"
	// WorkflowStageStarted reports that one of the Workflow's stages began running, in Round; it
	// carries Items, and Rounds for a stage a repeat re-runs. A stage its `when:` skipped never
	// starts, and neither does a script or ask stage a resume replays from its record.
	WorkflowStageStarted WorkflowPhase = "stage_started"
	// WorkflowItemStarted reports that one run of an item began: Run is the item child's RunID,
	// reported before that child's own SubAgentStarted, and Attempt counts the runs of the item in
	// this Round (a retry and a continuation are each a new one). An item a cancel stops gets no
	// WorkflowItemFinished after it.
	WorkflowItemStarted WorkflowPhase = "item_started"
	// WorkflowItemFinished reports that one item of a stage ended on a receipt — ok, partial or
	// blocked. An item an earlier run of the same Workflow finished is reported too, as Resumed,
	// before its stage's WorkflowStageStarted. Run names the item's last run, "" when none began
	// (a resumed item, or one whose child could not be built).
	WorkflowItemFinished WorkflowPhase = "item_finished"
	// WorkflowStageFinished reports that one of the Workflow's stages ended, in Round, and how:
	// Outcome is done, failed, stopped or skipped. A skipped stage, or a script or ask stage a
	// resume replays, gets it with no WorkflowStageStarted before it.
	WorkflowStageFinished WorkflowPhase = "stage_finished"
	// WorkflowWaiting reports that an `ask` stage has put its question to the user and waits for
	// the answer; Detail carries the question. A background workflow reports it too for an approval
	// one of its runs waits on (no Stage; Detail is "approve <tool>"), and only once the prompt is in
	// the engine's queue, where the Driver finds it (Agent.WorkflowPrompts).
	WorkflowWaiting WorkflowPhase = "waiting"
	// WorkflowFinished reports that the Workflow ran every stage to its end.
	WorkflowFinished WorkflowPhase = "finished"
	// WorkflowStopped reports that a cancel ended the Workflow before every item finished; the
	// finished items are kept (ADR 0088).
	WorkflowStopped WorkflowPhase = "stopped"
	// WorkflowFailed reports that the Workflow could not go on — its store could not be written;
	// Detail carries the cause.
	WorkflowFailed WorkflowPhase = "failed"
)

// WorkflowStageOutcome is how one stage of a Workflow ended, as its WorkflowStageFinished reports
// it. The zero value is no outcome: every other phase, and a WorkflowStageFinished from an emitter
// that does not report one.
type WorkflowStageOutcome string

const (
	// WorkflowStageDone is a stage that ran to its end: every item it ran finished on a receipt, or
	// a stage that runs no child settled.
	WorkflowStageDone WorkflowStageOutcome = "done"
	// WorkflowStageFailed is a stage that could not do its work: a merge that left no report, a
	// script that blocked or could not run, a pick that found nothing to read. The Workflow goes on.
	WorkflowStageFailed WorkflowStageOutcome = "failed"
	// WorkflowStageStopped is a stage a cancel ended with an item, or its script, unfinished.
	WorkflowStageStopped WorkflowStageOutcome = "stopped"
	// WorkflowStageSkipped is a stage that never ran: its `when:` was false, or the stage it works
	// over was skipped.
	WorkflowStageSkipped WorkflowStageOutcome = "skipped"
)

// WorkflowReceipt is the receipt a workflow item ended on, in the shape an Event carries it: its
// status (`ok`, `partial` or `blocked`), its one-line summary, and its typed fields rendered as
// text — a list joined by commas, a number as written. It is the domain's copy of the workflow
// package's own receipt, which that package converts to, because internal/workflow imports this
// package and never the reverse. The zero value is no receipt.
type WorkflowReceipt struct {
	Status  string
	Summary string
	Fields  map[string]string
}

// WorkflowTally counts the items a Workflow ran, as the finished or stopped WorkflowPhaseEvent
// carries them: its fan-out stages' items by the receipt each ended on — ok, partial or blocked —
// and Unfinished for those a cancel left without one; a skipped fan-out, and verify, merge, script
// and ask outcomes, are not items. It is the domain's copy of the workflow package's own tally,
// the one the model's note on the finished Workflow reports, without the resumed count or the
// verify verdicts that tally also keeps.
type WorkflowTally struct {
	OK         int
	Partial    int
	Blocked    int
	Unfinished int
}

// Total is how many items the tally counts: ok, partial, blocked and unfinished.
func (t WorkflowTally) Total() int {
	return t.OK + t.Partial + t.Blocked + t.Unfinished
}

// WorkflowPhaseEvent reports one Workflow (ADR 0087) crossing a lifecycle boundary: starting, a
// stage starting and finishing, an item's run starting, an item finishing on its receipt, an
// `ask` stage waiting for the user, and the Workflow ending — finished, stopped or failed. Every
// Workflow that starts ends on exactly one of those three.
//
// Workflow is the Workflow's id — its folder name in the session's workflow store — and is what
// tells two Workflows' events apart. Name is the Workflow's name (a fan_out's first task line, a
// Recipe's name). Stage names the stage on the stage and item phases; Item, Index, Resumed and
// Receipt are the finished item's label, its 0-based place in the stage, whether an earlier run
// had already finished it, and the receipt it ended on — all zero on every other phase (a started
// item carries its label and place). ItemName is the item's short name (workflow.ItemName) on
// WorkflowItemStarted and WorkflowItemFinished — the name its child is named by and a Driver shows
// it under — and "" otherwise; Item stays the full label, the item's identity. Detail is the
// question on WorkflowWaiting and the cause on WorkflowFailed, "" otherwise.
//
// The rest describe the Workflow's shape, so a Driver can rebuild it from these events alone.
// Stages lists the plan's stage names in order, on WorkflowStarted only, and StageKinds beside it
// each stage's kind (workflow.StageKind as a string — "fanout", "verify", …), index-aligned with
// Stages, so a Driver knows every stage's kind before any of its items arrive. Items is a stage's
// item count on WorkflowStageStarted — 0 for a stage that runs no child (script, ask, pick, repeat).
// Round is the 1-based round of the stage on the stage and item phases: 1 for its own run, one
// more for each time a repeat re-runs it; a Driver keys a stage by (Stage, Round). Rounds is, on
// the WorkflowStageStarted of a stage a repeat re-runs, the most rounds it can run — its own
// included, so Round never exceeds it — and 0 otherwise. Outcome is how the stage ended, on
// WorkflowStageFinished only. Run is the item child's RunID on
// WorkflowItemStarted and WorkflowItemFinished, and Attempt the 1-based run of the item that
// WorkflowItemStarted opens.
//
// Its EventBase is the identity of the agent that runs the Workflow — the one whose fan_out call
// or Recipe launch started it — never an item child's: each child's own events carry the child's
// run identity, as a delegation's do.
//
// Background is true on every phase of a background workflow (ADR 0089) — one that runs beside the
// conversation rather than inside the call or launch that started it — and false on a blocking
// one's. A background workflow's item children run under the synthetic call id
// BackgroundWorkflowCallPrefix + Workflow, so their events carry that EventBase.CallID; that is
// how a Driver keeps them apart from the conversation's own delegations. No headless or daemon
// run starts one (ADR 0089 D1).
//
// Call is the id of the call the Workflow's item children are bracketed under — the EventBase.CallID
// every event of an item child carries: the fan_out call's own id, the synthetic `recipe-…` call a
// Recipe launch stands in for, or a background workflow's BackgroundWorkflowCallPrefix + Workflow.
// It is what a Driver hangs the item runs off: the block that started the Workflow, whose call
// the children name as their spawning call.
//
// Origin is what launched the Workflow when that is not a Recipe or a fan_out, as
// workflow.RunStatus.Origin records it: workflow.OriginSubAgent ("sub_agent") on every phase of a
// background sub_agent's one-item workflow (ADR 0094), "" on a fan_out's and a Recipe's. It is a
// launcher's name, unrelated to the Origin type that classes a Reaction's source.
//
// Resume is, on the WorkflowStarted of a Recipe launch, the text telling the user how to resume
// the Workflow should it stop — "re-run `/<id> <text>` to resume" for a typed launch, "run `/<id>`
// again with the same inputs to resume" for one StartRecipe made — and "" on every other
// phase and on a fan_out's or a background workflow's started phase.
//
// Tally is, on WorkflowFinished and WorkflowStopped, the Workflow's item tally — the same counts
// the model's note on it reports — and nil on WorkflowFailed and every other phase.
//
// It is OBSERVATION ONLY: nothing in the loop reads it, and the result the Workflow's caller reads
// is its result lines, not these events. A Driver that ignores it loses the Workflow's liveness
// and nothing else.
type WorkflowPhaseEvent struct {
	EventBase
	Phase      WorkflowPhase
	Workflow   string
	Name       string
	Stage      string
	Item       string
	ItemName   string
	Index      int
	Resumed    bool
	Receipt    WorkflowReceipt
	Detail     string
	Background bool
	Call       string
	Origin     string
	Stages     []string
	StageKinds []string
	Items      int
	Round      int
	Rounds     int
	Outcome    WorkflowStageOutcome
	Run        string
	Attempt    int
	Resume     string
	Tally      *WorkflowTally
}

// BackgroundWorkflowCallPrefix leads the synthetic call id a background workflow's item children
// are bracketed under — the workflow's id follows it — so every event such a child emits carries
// EventBase.CallID == BackgroundWorkflowCallPrefix + WorkflowPhaseEvent.Workflow. It is never put
// in history and never sent to a model.
const BackgroundWorkflowCallPrefix = "workflow-"
