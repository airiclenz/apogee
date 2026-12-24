package domain

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// ----------------------------------------------------------------------------
// The Reaction core (ADR 0076 D1/D2; docs/design/reaction-core-greenfield.md §9.2)
// ----------------------------------------------------------------------------

// Moment is a point the loop passes, on which a Reaction may fire (CONTEXT: Moment).
// Two kinds share the one vocabulary:
//
//   - a SEAM Moment is in-loop and synchronous, its payload an editable working value
//     the firing reaction may reshape before the loop moves on;
//   - a NOTICE Moment is post-hoc, its payload sealed — it reports something that has
//     already happened, so a reaction reading it can change nothing about it.
//
// The string is the spelling a user writes in configuration and the value that reaches an
// observer on a ReactionFiredEvent, so it is a stable contract: renaming one breaks every
// configuration in the wild.
type Moment string

// The five seam Moments — the in-loop points, in the order a Turn passes them. The values
// are the hook-point spellings this vocabulary replaced, unchanged.
const (
	MomentPreRequest     Moment = "pre-request"      // shape the outgoing request
	MomentPostResponse   Moment = "post-response"    // inspect the response, choose an action
	MomentPreToolExec    Moment = "pre-tool-exec"    // between decision-to-run and execution
	MomentPostToolResult Moment = "post-tool-result" // act on a result before the model sees it
	MomentHistoryRewrite Moment = "history-rewrite"  // edit conversation state
)

// The six standalone notice Moments — post-hoc points that report a fact of their own rather
// than the closing of a seam. Their values are the spellings a configured `on:` list names;
// `approval-requested` reads as the phase of the ApprovalEvent it reports, beside the
// `approval-decided` that ADR 0076 A6 admitted as the second half of the pair. Three more
// standalone notices joined later and are declared on their own below — session-started,
// compaction-finished and question-asked — so nine report a fact of their own in all.
const (
	MomentExchangeFinished  Moment = "exchange-finished"  // a Depth-0 Turn closed its Exchange
	MomentTurnFinished      Moment = "turn-finished"      // a Depth-0 Turn boundary, whatever its status
	MomentFileChanged       Moment = "file-changed"       // a workspace-scoped write tool succeeded
	MomentApprovalRequested Moment = "approval-requested" // an Approval was raised, before its decision
	MomentApprovalDecided   Moment = "approval-decided"   // an Approval reached its verdict
	MomentError             Moment = "error"              // a localised, recovered engine fault
)

// The five SEAM-CLOSING notices — one per seam, spelled `<seam>-finished`. Each reports that its
// seam finished passing: the cascade ran to its end and the loop moved on with whatever working
// value came out of it. They are notices and not seams, so a reaction reading one changes nothing
// about the pass it reports; what they buy is observability of an in-loop point from the post-hoc
// half of the vocabulary, where a user-origin observe entry may subscribe (ADR 0076 A6).
const (
	MomentPreRequestFinished     Moment = "pre-request-finished"
	MomentPostResponseFinished   Moment = "post-response-finished"
	MomentPreToolExecFinished    Moment = "pre-tool-exec-finished"
	MomentPostToolResultFinished Moment = "post-tool-result-finished"
	MomentHistoryRewriteFinished Moment = "history-rewrite-finished"
)

// MomentSessionStarted is the SESSION-BOUNDARY notice: a standalone notice like the six above,
// reporting that a top-level session started — constructed fresh, resumed, cleared or forked
// (ADR 0076 amendment of 2026-10-19). It is declared after the seam-closing notices because it
// joined the vocabulary after them, and allNotices keeps that order.
const MomentSessionStarted Moment = "session-started"

// MomentCompactionFinished is the FOLD notice: a standalone notice reporting that a compaction
// fold ran and replaced the conversation — fired once per fold, whether the estimate, an
// emergency or a `/compact` started it, and for the top-level Agent only (ADR 0076,
// adr-0076-amend-1021b). It joined the vocabulary after session-started, and allNotices keeps that order.
const MomentCompactionFinished Moment = "compaction-finished"

// MomentQuestionAsked is the QUESTION notice: a standalone notice reporting that a question was
// put to the human and is waited on — the ask_user tool's, a recipe's prompt for a missing input,
// or a Workflow `ask` stage's (QuestionEvent) — before it is answered, the way approval-requested
// reports an Approval (ADR 0076, adr-0076-amend-1124). It joined the vocabulary after
// compaction-finished, and allNotices keeps that order.
const MomentQuestionAsked Moment = "question-asked"

// allSeams is the seam vocabulary in loop order; allNotices is the notice vocabulary in the
// order internal/reactions reports it — the six standalone notices first, in the order that
// package already listed them, then the five seam-closing notices in loop order, then
// session-started, then compaction-finished, then question-asked. Appending rather than
// interleaving keeps the spellings a configuration in the wild already names at the head of every
// listing they appear in, so a notice added later goes at the end.
var (
	allSeams = []Moment{
		MomentPreRequest,
		MomentPostResponse,
		MomentPreToolExec,
		MomentPostToolResult,
		MomentHistoryRewrite,
	}
	allNotices = []Moment{
		MomentExchangeFinished,
		MomentTurnFinished,
		MomentFileChanged,
		MomentApprovalRequested,
		MomentApprovalDecided,
		MomentError,
		MomentPreRequestFinished,
		MomentPostResponseFinished,
		MomentPreToolExecFinished,
		MomentPostToolResultFinished,
		MomentHistoryRewriteFinished,
		MomentSessionStarted,
		MomentCompactionFinished,
		MomentQuestionAsked,
	}
)

// IsSeam reports whether the Moment is one of the five in-loop seams — the kind whose payload
// is an editable working value and whose reactions run on the loop goroutine. Everything else,
// including a spelling outside the vocabulary, is not a seam.
func (m Moment) IsSeam() bool {
	for _, s := range allSeams {
		if m == s {
			return true
		}
	}
	return false
}

// IsNotice reports whether the Moment is one of the notice Moments — the post-hoc kind, whose
// payload is sealed. It is not the negation of IsSeam: a spelling outside the vocabulary is
// neither, so a caller validating a configured Moment must ask both.
func (m Moment) IsNotice() bool {
	for _, n := range allNotices {
		if m == n {
			return true
		}
	}
	return false
}

// Closing returns the seam-closing notice that reports the end of this seam's pass —
// MomentPreRequestFinished for MomentPreRequest, and so on for the other four. It answers the
// ZERO Moment for a notice and for any spelling outside the vocabulary: only a seam closes, and
// a notice is already the report of something that finished.
func (m Moment) Closing() Moment {
	switch m {
	case MomentPreRequest:
		return MomentPreRequestFinished
	case MomentPostResponse:
		return MomentPostResponseFinished
	case MomentPreToolExec:
		return MomentPreToolExecFinished
	case MomentPostToolResult:
		return MomentPostToolResultFinished
	case MomentHistoryRewrite:
		return MomentHistoryRewriteFinished
	}
	return ""
}

// Seams returns the five seam Moments in loop order. The slice is a fresh copy, so a caller
// listing them for a help text or a validation message cannot disturb the vocabulary.
func Seams() []Moment { return append([]Moment(nil), allSeams...) }

// Notices returns the fourteen notice Moments in their documented order, as a fresh copy.
func Notices() []Moment { return append([]Moment(nil), allNotices...) }

// Origin is who a Reaction belongs to — one axis of the Reaction surface matrix (CONTEXT:
// Reaction surface; ADR 0076 D2). It decides what the reaction may do, together with its Class,
// and whether Bypass switches it off.
type Origin string

const (
	// OriginEngine is apogee's own: a builtin such as a Floor guard, or a Go reaction the bench
	// arms in-process through the facade.
	OriginEngine Origin = "engine"
	// OriginUser is the user's: an entry they configured.
	OriginUser Origin = "user"
)

// Class is what a Reaction may do — the other axis of the Reaction surface matrix. One Reaction
// takes exactly one cell of origin × class.
type Class string

const (
	// ClassObserve returns nothing; nothing the model sees changes.
	ClassObserve Class = "observe"
	// ClassAdvise returns text the model sees — fenced, capped and fail-open.
	ClassAdvise Class = "advise"
	// ClassGate returns allow / deny / ask at pre-tool-exec, as a stage of the Approver.
	ClassGate Class = "gate"
	// ClassShapeView edits what the model SEES. The seven Floor guards are the engine builtins here.
	ClassShapeView Class = "shape-view"
	// ClassShapeWork edits what the model DOES — tool-call arguments at pre-tool-exec. Engine only:
	// once a later reaction can mutate arguments an earlier gate approved, no gate is sound.
	ClassShapeWork Class = "shape-work"
)

// reactionCells is the origin × class policy matrix (ADR 0076 D2): engine takes every class,
// user takes observe, advise and gate. The user cells for shape are reserved (shape-view) and
// refused outright (shape-work), so neither is listed here.
var reactionCells = map[Origin][]Class{
	OriginEngine: {ClassObserve, ClassAdvise, ClassGate, ClassShapeView, ClassShapeWork},
	OriginUser:   {ClassObserve, ClassAdvise, ClassGate},
}

// isAllowedCell reports whether origin × class is a cell of the Reaction surface matrix. An
// origin or class outside the vocabulary occupies no cell and is refused here.
func isAllowedCell(origin Origin, class Class) bool {
	for _, c := range reactionCells[origin] {
		if c == class {
			return true
		}
	}
	return false
}

// GateVerdict is the answer a gate reaction gives about a pending tool call (ADR 0076 D2). It is
// the first stdout line a user's gate command writes and the value a Go gate handler sets, so the
// three spellings are a stable contract on both sides.
type GateVerdict string

const (
	// GateAllow says nothing about the call: a gate may say No, never Yes, so the mode ladder's own
	// verdict stands unchanged (ADR 0049 §4).
	GateAllow GateVerdict = "allow"
	// GateDeny refuses the call outright.
	GateDeny GateVerdict = "deny"
	// GateAsk raises the call to the human, whatever the mode ladder decided on its own. It is also
	// where every unreadable answer lands — an empty, unparseable, failing or timed-out gate asks.
	GateAsk GateVerdict = "ask"
)

// GateDecision is one gate reaction's answer: the verdict and the reason behind it. The ZERO value
// is "no verdict" — the reaction gave no answer, so it changed nothing.
type GateDecision struct {
	// Verdict is allow, deny or ask. The ZERO GateVerdict means the reaction gave no verdict.
	Verdict GateVerdict
	// Reason is the human-facing explanation a gate offers for its verdict — the lines its command
	// wrote after the verdict line. It reaches the person being asked and NEVER the model, so a
	// gate cannot smuggle instructions into the conversation through it.
	Reason string
}

// Outcome is what one fired Reaction reports back, in one shape for every seam. The ZERO value
// means "did nothing": a reaction that returns it is not booked as a firing and emits no event.
type Outcome struct {
	// Retry re-streams the Turn (post-response only). The first Retry stops the leg it fires in,
	// whatever retry budget the loop has left — the budget decides only whether the loop
	// re-streams, never whether the cascade continues.
	Retry bool
	// Inject is the correction text: injected into the retried request for Retry, or into the
	// next request for Defer. Empty carries no correction.
	Inject string
	// Defer carries a correction into the NEXT request — the feed-forward path, held in
	// conversation state so it survives a snapshot boundary.
	Defer string
	// Edited says "a shape reaction moved the working value's Revision()"
	// (docs/design/reaction-core-greenfield.md §9.2). The DISPATCHER sets it on the Outcome it
	// books whenever the revision bracket sees the payload's Revision() move; a handler MAY also
	// set it explicitly without moving a revision, which is the same act as the retired
	// intercept decision. Either way the firing is booked.
	//
	// It is one term of the firing rule the dispatcher applies:
	// acted = Retry || Inject != "" || Defer != "" || Edited || Gate.Verdict != "" || the revision
	// moved. The action a firing is reported under follows the same order — "retry" when Retry,
	// else "defer" when Defer, else "intercept" when Edited or the revision moved.
	Edited bool
	// Gate is the verdict a gate reaction gives about the pending tool call at pre-tool-exec — the
	// Approver stage of the Reaction surface (ADR 0076 D2). A non-empty Gate.Verdict is an act like
	// any other, so the firing is booked; the ZERO GateDecision is silence. Only a reaction of
	// class gate sets it: every other class leaves it zero.
	Gate GateDecision
	// Detail is optional supporting text a renderer may show verbatim or ignore. It is per
	// FIRING, not per reaction — a guard that names what it salvaged computes it each time.
	Detail string
}

// Handler is the behaviour a Reaction runs. It is SEALED — only the types declared below
// implement it — so Validate can check that the reaction's On list agrees with what its handler
// can actually be called with. Two kinds share the seal: the six Go func types, each naming
// exactly one Moment — the five per-seam types and SessionStartedFunc, the session-start advise
// slot's — and the out-of-process handlers ArgvHandler, WebhookHandler and MCPHandler, which name
// no Moment at all — their On list, checked against their class, says where they fire.
type Handler interface {
	// seam reports the one Moment a Go handler serves — a seam Moment, or session-started for
	// SessionStartedFunc — or the ZERO Moment for an out-of-process handler, which names none of
	// its own. Unexported: it is the seal.
	seam() Moment
}

// The five per-seam Go handler types, one per seam. Each takes the payload its seam already owns
// and returns the one Outcome shape; an error ends the cascade at once and surfaces to the seam.
type (
	// PreRequestFunc shapes the outgoing request before it is sent.
	PreRequestFunc func(ctx context.Context, req *Request) (Outcome, error)
	// PostResponseFunc inspects the model response and chooses an action. It never sees the
	// loop's remaining retry budget — that rides PostResponseMoment, for the dispatcher alone.
	PostResponseFunc func(ctx context.Context, resp *Response) (Outcome, error)
	// PreToolExecFunc acts between the decision to run a tool and its execution, reshaping the
	// pending call through the edit; the loop view is there because the decision is usually
	// cross-Turn.
	PreToolExecFunc func(ctx context.Context, view LoopView, call *ToolCallEdit) (Outcome, error)
	// PostToolResultFunc acts on a tool result before the model next sees it. It receives the
	// originating call because the tool name and arguments live there, not on the result.
	PostToolResultFunc func(ctx context.Context, view LoopView, call ToolCall, result *ToolResultEdit) (Outcome, error)
	// HistoryRewriteFunc edits conversation state. The Conversation is itself the history, so
	// this handler reads and mutates it directly.
	HistoryRewriteFunc func(ctx context.Context, conv *Conversation) (Outcome, error)
)

func (PreRequestFunc) seam() Moment     { return MomentPreRequest }
func (PostResponseFunc) seam() Moment   { return MomentPostResponse }
func (PreToolExecFunc) seam() Moment    { return MomentPreToolExec }
func (PostToolResultFunc) seam() Moment { return MomentPostToolResult }
func (HistoryRewriteFunc) seam() Moment { return MomentHistoryRewrite }

// SessionStartedFunc is the session-start advise slot's Go handler (ADR 0076 D6, 2026-10-19
// amendment) — the shape the bench arms an engine-origin advise reaction on session-started with.
// It runs in the BACKGROUND from the Session boundary, told how the session started; the Outcome's
// Inject is the advice, fenced ahead of the user's text in the session's next user message, and
// every other field is ignored. It is fail-open, unlike a per-seam handler: an error, a panic or a
// missed deadline contributes nothing and is reported, and the session goes on. Its context
// carries the reaction's Timeout (else DefaultAdviseTimeout) and is cancelled by the next boundary
// or the agent's Close. Validate admits it under class advise alone.
type SessionStartedFunc func(ctx context.Context, start SessionStart) (Outcome, error)

func (SessionStartedFunc) seam() Moment { return MomentSessionStarted }

// ArgvHandler runs a command out of process when a Moment fires — what a user's `run:` argv list
// arms (ADR 0076 D2). Argv[0] is the executable and the rest its arguments; nothing goes through a
// shell, so no quoting or expansion happens on the way. The Moment's payload reaches the command
// through its environment. It serves three of the user's classes, and the class decides both where
// it may fire and what its output is worth: observe fires on notices and its output is ignored;
// advise fires at post-tool-result, file-changed, session-started, compaction-finished, pre-request
// or post-response and its stdout becomes the fenced trailer — or, at session-started, the
// session-start advice, at compaction-finished, the briefing after a fold, and at pre-request or
// post-response, the advice on a request's tail; gate fires at pre-tool-exec and its first stdout
// line is the verdict.
type ArgvHandler struct {
	// Argv is the command and its arguments. Validate refuses a list whose first element is empty
	// or blank — there is no program to run — beside the KIND rules that say where the handler's
	// class and Moments agree, so an unrunnable command is a refusal at arming, not at the first
	// Moment it would have fired on.
	Argv []string
}

// WebhookHandler POSTs the Moment's payload to a URL when a Moment fires — what a user's `run: url:`
// mapping arms (ADR 0076 D2). It is the out-of-process twin of an ArgvHandler and serves the same
// three of the user's classes, with the class deciding where it fires and what its reply is worth:
// observe fires on notices and the reply is discarded — nothing an observe reaction returns reaches
// the model; advise fires at post-tool-result, file-changed, session-started, compaction-finished,
// pre-request or post-response and the reply body becomes the fenced trailer — or, at
// session-started, the session-start advice, at compaction-finished, the briefing after a fold, and
// at pre-request or post-response, the advice on a request's tail; gate fires at pre-tool-exec and
// the reply's first line is the verdict.
type WebhookHandler struct {
	// URL is the endpoint the payload is POSTed to.
	URL string
	// Headers are literal request headers, header name → value.
	Headers map[string]string
	// HeadersEnv are request headers whose VALUE is read from the named environment variable when
	// the reaction fires, header name → variable name — so a token never has to be written into
	// the configuration file to reach the request.
	HeadersEnv map[string]string
}

// seam reports the ZERO Moment: an argv handler names no seam — its class and On list decide
// where it fires.
func (ArgvHandler) seam() Moment { return "" }

// seam reports the ZERO Moment: a webhook handler reacts to notices, and a notice closes no seam.
func (WebhookHandler) seam() Moment { return "" }

// MCPHandler calls a tool on a connected MCP server when a Moment fires — what a user's
// `{mcp: {server:, tool:, args:, payload-arg:}}` mapping arms (adr-0076-amend-1029). It is the
// third out-of-process kind beside ArgvHandler and WebhookHandler and serves the same three of the
// user's classes under the same Moment rules: observe fires on notices and the answer is discarded;
// advise fires at post-tool-result, file-changed, session-started, compaction-finished, pre-request
// or post-response and the tool's text answer becomes the fenced trailer — or, at session-started,
// the session-start advice, at compaction-finished, the briefing after a fold, and at pre-request or
// post-response, the advice on a request's tail; gate fires at pre-tool-exec and the answer's first
// line is the verdict. The user authored the call, so it never reaches the Approver.
//
// It is pure data: the engine never dials a server. The Driver injects a Config.MCP resolver that
// turns Server and Tool into a call; a Driver that injects none leaves the handler inert.
type MCPHandler struct {
	// Server is the alias of the connected MCP server the tool lives on, as the `mcp-servers:`
	// configuration names it.
	Server string
	// Tool is the server's own name for the tool — not the name the model is offered it under.
	Tool string
	// Args are the static arguments the tool is called with, argument name → value. nil sends none
	// beyond the payload.
	Args map[string]any
	// PayloadArg, when set, is the argument name the Moment's SeamPayload JSON object is sent under
	// beside Args. Empty sends no payload. Validate refuses a name Args already holds, so the payload
	// can never silently overwrite a static argument.
	PayloadArg string
}

// seam reports the ZERO Moment: an MCP handler names no seam — its class and On list decide where
// it fires.
func (MCPHandler) seam() Moment { return "" }

// isAsyncHandler reports whether the handler is one of the out-of-process kinds. Validate keys the
// per-class Moment rules on the handler KIND and not on the class alone, because every class an
// argv handler takes is also open to a Go handler — the bench arms those — and a Go handler keeps
// the per-seam rule.
func isAsyncHandler(h Handler) bool {
	switch h.(type) {
	case ArgvHandler, WebhookHandler, MCPHandler:
		return true
	}
	return false
}

// servesClass reports whether an out-of-process handler serves the class. A command, a webhook and
// an MCP tool alike serve three of the user's cells — observe, advise and gate (ADR 0076 D2): a
// command's stdout, a webhook's reply body and an MCP tool's text answer are read the same way, as
// nothing, a trailer or a verdict by class. It answers only for the three out-of-process kinds; a
// Go handler is never asked, since its rule is the per-seam one.
func servesClass(h Handler, class Class) bool {
	if !isAsyncHandler(h) {
		return false
	}
	return class == ClassObserve || class == ClassAdvise || class == ClassGate
}

// adviseMoments is where an out-of-process advise handler may fire: the tool-result trailer's two
// (post-tool-result, file-changed), the background briefings' two (session-started,
// compaction-finished) and the request-tail slot's two (pre-request, post-response — ADR 0076 D6's
// second form). history-rewrite is not among them: the conversation it rewrites is not a request,
// and pre-request advises the request the rewrite feeds.
var adviseMoments = []Moment{
	MomentPostToolResult,
	MomentFileChanged,
	MomentSessionStarted,
	MomentCompactionFinished,
	MomentPreRequest,
	MomentPostResponse,
}

// TakesAdvise reports whether m is an advise Moment: one an out-of-process advise handler may fire
// at, and where an advise-class answer has a slot to land in. The Validate rule and the engine's
// advise-injection rule (agent's isAdvice) both read this one list.
func (m Moment) TakesAdvise() bool {
	return slices.Contains(adviseMoments, m)
}

// adviseMomentRefusal is the sentence that refuses an `advise:` entry on m: it lists the Moments the
// key takes and, for history-rewrite, names pre-request as the Moment to advise at instead.
func adviseMomentRefusal(m Moment) string {
	refusal := fmt.Sprintf(
		"advise: reacts at post-tool-result, file-changed, session-started, compaction-finished, "+
			"pre-request or post-response; %q is none of them", m,
	)
	if m == MomentHistoryRewrite {
		refusal += " — advise at pre-request to reach the request after a rewrite"
	}
	return refusal
}

// ToolResultMoment is the post-tool-result seam's payload: the pair a PostToolResultFunc needs,
// carried as one value because the dispatcher's revision bracket reads Revision() off the
// payload and only the edit has one. Edit is never nil.
type ToolResultMoment struct {
	// Call is the originating tool call, read-only here.
	Call ToolCall
	// Edit is the returned result as a revision-bearing working value.
	Edit *ToolResultEdit
}

// Revision forwards to the edit — the working value a post-tool-result reaction reshapes.
func (m ToolResultMoment) Revision() int { return m.Edit.Revision() }

// PostResponseMoment is the post-response seam's payload: the response, plus whether the loop
// has retry budget left. Retryable reaches the DISPATCHER only — it decides whether a builtin
// Retry lets the armed leg run on the untouched response — and never the handler, which takes a
// bare *Response. Resp is never nil.
type PostResponseMoment struct {
	// Resp is the model response as a revision-bearing working value.
	Resp *Response
	// Retryable is the loop's remaining retry budget as a yes/no: true when the loop will
	// re-stream this Turn if a reaction asks it to.
	Retryable bool
}

// Revision forwards to the response — the working value a post-response reaction reshapes.
func (m PostResponseMoment) Revision() int { return m.Resp.Revision() }

// The class default deadlines a SYNC-lane handler runs under when its entry sets no `timeout:`
// of its own (ADR 0076 D7). They are shorter than the observe lane's 30s because these handlers
// HOLD THE LOOP: a gate stands between the decision to run a tool and its execution, with a human
// waiting on the answer, and an advise command stands between a tool result and the model reading
// it. A Reaction.Timeout of its own overrides the default for every reaction of its entry.
const (
	// DefaultAdviseTimeout is the deadline a class-advise handler runs under by default.
	DefaultAdviseTimeout = 10 * time.Second
	// DefaultGateTimeout is the deadline a class-gate handler runs under by default. It is the
	// shorter of the two: a gate's timeout escalates to `ask`, so the person is waiting on it.
	DefaultGateTimeout = 5 * time.Second
)

// Reaction is the single thing apogee does when the loop passes a Moment (CONTEXT: Reaction):
// one {id, origin, class, on, handler}. Floor guards, the retired lab layer and user Reactions
// are all one of these (ADR 0076 D1).
type Reaction struct {
	// ID is the reaction's stable identifier — the key an observer sees on a ReactionFiredEvent
	// and the key the identity projector and the provenance ledger use, so it is unique across
	// the engine's builtins and everything armed beside them.
	ID string
	// Origin is who the reaction belongs to: the engine (builtin or bench-armed) or the user.
	Origin Origin
	// Class is what the reaction may do. Origin × Class must be a cell of the Reaction surface.
	Class Class
	// On is the Moments the reaction fires on. With a sealed per-seam Go handler this reduces to
	// the handler's one seam; the slice is the shape stage 2's argv handlers need, which span
	// Moments.
	On []Moment
	// Handler is the behaviour — one of the Go func types above, or an out-of-process handler.
	Handler Handler
	// Timeout is the deadline a non-Go handler runs under, on both lanes — the async observe lane
	// and the sync advise and gate lane, whose handlers hold the loop while they run. A per-seam Go
	// handler IGNORES it: the engine's own reactions run without a deadline, exactly as today's
	// Floor guards do. A SessionStartedFunc is the one Go handler that honours it — zero means
	// DefaultAdviseTimeout — because it runs in the background and the session's first request
	// waits on it for no longer than that.
	Timeout time.Duration
	// Workspace scopes the reaction to one workspace root: set, it is armed only for a run rooted
	// exactly there; empty, it is armed in every workspace. Both lanes honour it — the Runner when
	// it builds its set, the Agent when SetReactions installs the sync lane — each comparing it
	// against its own root through scope.Resolve (internal/reactions/scope).
	Workspace string
	// TopLevelOnly opts OUT of sub-agent inheritance. The zero value is inherited by every child
	// agent — today's unconditional membership inheritance — while true keeps the reaction at
	// depth 0.
	TopLevelOnly bool
	// Project marks a user-origin reaction the Project config defined and the user adopted
	// (ADR 0104), as against one from the global config. Only the config layer sets it; the fences
	// that keep a repo reaction to its own repo read it.
	Project bool
	// Pin is the adoption pin a Project reaction's command is checked against before every spawn
	// (ADR 0104 §4): the Project root it runs in and the project files it may run. Only the config
	// layer sets it, beside Project; nil on a Project reaction refuses every spawn of it, and a
	// global reaction leaves it nil.
	Pin ProjectPin
}

// Clone returns r with its Moment list copied, so the copy shares no backing array with r. A nil
// list stays nil. Handler and Pin are interfaces and stay shared, by design: nothing that holds a
// Reaction edits either in place.
func (r Reaction) Clone() Reaction {
	r.On = slices.Clone(r.On)
	return r
}

// ProjectPin is what an adopted repo reaction's command, or an adopted repo stdio MCP server's
// launch (mcp.ServerConfig.Pin), is checked against before every spawn (ADR 0104 §4, §8).
// internal/config implements it over the pin the user adopted; the engine, the observe lane and
// the MCP client only read it, so none of them has to know how a pin is built.
//
// Its values must compare by content (reflect.DeepEqual), because the arming step compares one
// observe lane against the next to decide whether a swap moved anything.
type ProjectPin interface {
	// Admit is the one spawn-time check (ADR 0104 §4): it re-reads the pinned project files once
	// and returns what the launch may use — the Project root and the pinned programs — or a
	// *PinMovedError when a file moved since adoption or the files could not be checked. argv[0]
	// is not resolved here; each launch kind resolves it against PinLaunch.Dir itself.
	Admit() (PinLaunch, error)
}

// PinLaunch is what an admitted Project pin hands its launch: the Project root, which is the
// spawn's working directory and the base its relative argv[0] resolves against, and the absolute
// path of every project file the pin holds — the only programs inside the workspace exec fence
// the spawn admits.
type PinLaunch struct {
	// Dir is the Project root.
	Dir string
	// Programs are the pinned project files by absolute path, sorted.
	Programs []string
}

// PinMovedError is the one refusal a Project pin's Admit returns: the pinned project files no
// longer match what the user adopted, so the entry is proposed again (CONTEXT: Project pin). Files
// names each file, relative to the Project root, that changed, went missing or is newly named;
// Err is set instead when the files could not be checked at all, which refuses the launch the
// same way. Each launch kind wraps it with its own prefix; match it with errors.As.
type PinMovedError struct {
	// Files are the moved project files, by the path the pin holds them under.
	Files []string
	// Err is why the pin could not be checked, or nil when Files names what moved.
	Err error
}

// Error is Err's message for a pin that could not be checked, and otherwise the sentence naming
// the moved files and that the entry waits on a fresh adoption.
func (e *PinMovedError) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return strings.Join(e.Files, ", ") + " changed since you adopted it; it is proposed again for adoption"
}

// Unwrap is the reason the pin could not be checked, or nil.
func (e *PinMovedError) Unwrap() error { return e.Err }

// ProjectRun runs an adopted repo reaction's observe-lane `run:` inside the workspace exec fence
// (ADR 0104 §8): the Agent's own runner, under the permit its sync lane spawns with, so the
// observe lane has no permit source of its own. stdin is the payload document and env the
// headline facts appended to the scrubbed environment. A non-nil error is the whole account of a
// run that failed or never started.
type ProjectRun func(ctx context.Context, r Reaction, stdin string, env []string) error

// ErrInvalidReaction is wrapped by Reaction.Validate for a reaction the engine will not accept:
// one with no ID, no origin or class, an origin × class outside the Reaction surface matrix, no
// handler, an out-of-process handler nothing could run (a command with no program, a webhook whose
// URL is not an absolute http(s) one or whose header maps to no variable name, an MCP tool with a
// blank server or tool or whose payload argument collides with a static one), an empty or
// duplicate-bearing On list, or an On entry its handler cannot serve. Match it with errors.Is.
var ErrInvalidReaction = errors.New("apogee: invalid reaction")

// Validate reports whether the Reaction is well formed, wrapping ErrInvalidReaction with what is
// wrong. It is the one gate every reaction passes before it can fire — and the ONE table of every
// rule a Reaction value can break on its own, the runnability of its out-of-process handler
// included — so the checks are ordered from the most identifying failure outwards: without an ID
// no later message can name the offender. What it does not hold is a rule that reads outside the
// value: a lane's timeout floor, a duplicate id across a list, or the spelling of an on-disk key
// stay with the lane, the Generation and the config layer that know them.
func (r Reaction) Validate() error {
	if r.ID == "" {
		return fmt.Errorf("%w: a reaction needs a non-empty ID", ErrInvalidReaction)
	}
	if r.Origin == "" {
		return fmt.Errorf("%w %q: no origin", ErrInvalidReaction, r.ID)
	}
	if r.Class == "" {
		return fmt.Errorf("%w %q: no class", ErrInvalidReaction, r.ID)
	}
	if !isAllowedCell(r.Origin, r.Class) {
		return fmt.Errorf(
			"%w %q: origin %q may not take class %q",
			ErrInvalidReaction, r.ID, r.Origin, r.Class,
		)
	}
	if r.Handler == nil {
		return fmt.Errorf("%w %q: no handler", ErrInvalidReaction, r.ID)
	}
	if err := r.validateHandlerRunnable(); err != nil {
		return err
	}
	if len(r.On) == 0 {
		return fmt.Errorf("%w %q: fires on no Moment", ErrInvalidReaction, r.ID)
	}
	if _, ok := r.Handler.(SessionStartedFunc); ok && r.Class != ClassAdvise {
		return fmt.Errorf(
			"%w %q: a session-started handler reacts as class %s, not %q",
			ErrInvalidReaction, r.ID, ClassAdvise, r.Class,
		)
	}

	// Every out-of-process kind serves every class a USER entry can carry, so no configuration can
	// reach this refusal: it holds for the engine's own arming alone, where an ArgvHandler, a
	// WebhookHandler or an MCPHandler under a shape class occupies an allowed cell and would
	// otherwise fail every Moment with the cascade's wrong-handler error rather than at arming.
	async := isAsyncHandler(r.Handler)
	if async && !servesClass(r.Handler, r.Class) {
		return fmt.Errorf(
			"%w %q: run: %s reacts as class %s, %s or %s, not %q",
			ErrInvalidReaction, r.ID, asyncHandlerNoun(r.Handler),
			ClassObserve, ClassAdvise, ClassGate, r.Class,
		)
	}

	seen := make(map[Moment]bool, len(r.On))
	for _, m := range r.On {
		if seen[m] {
			return fmt.Errorf("%w %q: Moment %q listed twice", ErrInvalidReaction, r.ID, m)
		}
		seen[m] = true

		if async {
			switch r.Class {
			case ClassAdvise:
				if !m.TakesAdvise() {
					return fmt.Errorf("%w %q: %s", ErrInvalidReaction, r.ID, adviseMomentRefusal(m))
				}
			case ClassGate:
				if m != MomentPreToolExec {
					return fmt.Errorf(
						"%w %q: gate: reacts at pre-tool-exec; %q is not it",
						ErrInvalidReaction, r.ID, m,
					)
				}
			default:
				switch {
				case m.IsSeam():
					return fmt.Errorf(
						"%w %q: run: reacts to notices; %q is a seam",
						ErrInvalidReaction, r.ID, m,
					)
				case !m.IsNotice():
					return fmt.Errorf(
						"%w %q: run: reacts to notices; %q is not one",
						ErrInvalidReaction, r.ID, m,
					)
				}
			}
			continue
		}

		if m != r.Handler.seam() {
			return fmt.Errorf(
				"%w %q: Moment %q is not the handler's seam %q",
				ErrInvalidReaction, r.ID, m, r.Handler.seam(),
			)
		}
	}
	return nil
}

// validateHandlerRunnable refuses an out-of-process handler nothing could run: a command whose
// first element — the program — is empty or blank, a webhook whose URL is not an absolute
// http(s) URL with a host or whose header is mapped to a blank environment variable name (a header
// whose value would silently be the empty string), and an MCP tool whose server or tool is blank or
// whose payload argument names a key its static arguments already hold. A Go handler is a func and
// is always runnable.
//
// The command sentence names no config key on purpose: an ArgvHandler reaches here from `run:`,
// `advise:` and `gate:` alike. The webhook and MCP sentences name the key a user has to look for,
// and a Reaction carries no key of its own, so it is derived from the class (handlerKey): the
// mapping is written under `run:` for observe, `advise:` for advise and `gate:` for gate.
func (r Reaction) validateHandlerRunnable() error {
	key := handlerKey(r.Class)
	switch handler := r.Handler.(type) {
	case ArgvHandler:
		if len(handler.Argv) == 0 || strings.TrimSpace(handler.Argv[0]) == "" {
			return fmt.Errorf(
				"%w %q: the command's first element is the program to run and must not be blank",
				ErrInvalidReaction, r.ID,
			)
		}
	case WebhookHandler:
		parsed, err := url.Parse(handler.URL)
		switch {
		case err != nil:
			return fmt.Errorf(
				"%w %q: %s url: %q is not a URL: %v", ErrInvalidReaction, r.ID, key, handler.URL, err,
			)
		case parsed.Scheme != "http" && parsed.Scheme != "https":
			return fmt.Errorf(
				"%w %q: %s url: %q must be an absolute http:// or https:// URL",
				ErrInvalidReaction, r.ID, key, handler.URL,
			)
		case parsed.Host == "":
			return fmt.Errorf("%w %q: %s url: %q names no host", ErrInvalidReaction, r.ID, key, handler.URL)
		}
		for header, envName := range handler.HeadersEnv {
			if strings.TrimSpace(envName) == "" {
				return fmt.Errorf(
					"%w %q: headers-env: %q maps to no environment variable name — "+
						"the value is the NAME of the variable holding the header, not the header itself",
					ErrInvalidReaction, r.ID, header,
				)
			}
		}
	case MCPHandler:
		switch {
		case strings.TrimSpace(handler.Server) == "":
			return fmt.Errorf("%w %q: %s mcp server is blank", ErrInvalidReaction, r.ID, key)
		case strings.TrimSpace(handler.Tool) == "":
			return fmt.Errorf("%w %q: %s mcp tool is blank", ErrInvalidReaction, r.ID, key)
		}
		if _, clash := handler.Args[handler.PayloadArg]; handler.PayloadArg != "" && clash {
			return fmt.Errorf(
				"%w %q: %s mcp payload-arg: %q names a key args: already holds",
				ErrInvalidReaction, r.ID, key, handler.PayloadArg,
			)
		}
	}
	return nil
}

// asyncHandlerNoun names an out-of-process handler's kind for the class refusal. A command and a
// webhook share one phrase — the sentence that refusal has always read — and an MCP tool takes its
// own, so the refusal never calls an MCP entry a command.
func asyncHandlerNoun(h Handler) string {
	if _, ok := h.(MCPHandler); ok {
		return "an mcp tool"
	}
	return "a command or webhook"
}

// handlerKey is the configuration key an out-of-process handler of the class is written under —
// `run:` for observe, `advise:` for advise, `gate:` for gate — so a refusal can name the line a user
// has to look for without the Reaction carrying the key itself. A class no user entry can take
// reads as `run:`, the key the observe lane's mapping shares its shape with.
func handlerKey(class Class) string {
	switch class {
	case ClassAdvise:
		return "advise:"
	case ClassGate:
		return "gate:"
	default:
		return "run:"
	}
}

// Generation is the whole live shape of the engine at one moment: the Floor enable set, Bypass,
// the user-origin observe and sync lists, the engine notice switch and the six ship-off keys. It
// is the ONE value a live swap carries (ADR 0076 A8), replacing the three separate swap idioms —
// each with its own setter and its own lock — that preceded it, so nothing downstream can read a
// half-swapped state.
type Generation struct {
	// Floor is the Floor guard enable set: which of the seven structural guards are switched off.
	Floor FloorConfig
	// Bypass switches the model-shaping classes off (ADR 0006). The structural guards above stay
	// on under it.
	Bypass bool
	// Observe is the async-lane observe list the Runner fires. The AGENT validates it at the swap
	// but never arms it: the observe lane is the Runner's, and the agent hands it on to the Runner
	// it holds (Config.ObserveRunner) while it arms Floor, Bypass and the sync lane itself.
	Observe []Reaction
	// Sync is the user's advise and gate list — the lane the AGENT runs inside the loop, where a
	// handler holds the Turn while it runs and its output reaches the model or the Approver. The
	// RUNNER is never handed it, exactly as the agent never arms Observe.
	Sync []Reaction
	// ContextFillNotice switches the engine's context-fill notice on (ADR 0077 D1/D2): the one
	// builtin of class advise, off by default and not a Floor guard, which is why it is a member of
	// its own beside Floor rather than a FloorConfig field. Like Floor it is an enable-set input:
	// the agent rebuilds its builtin ladder when it moves, so the notice is absent from the ladder
	// rather than self-skipping while it is off.
	ContextFillNotice bool
	// StableSystemMessage is the `stable-system-message` key: the per-request context that would
	// otherwise ride the system message moves to the conversation's tail, so the system message
	// stays byte-identical within a session. Off by default; read through StableSystemMessageOn.
	StableSystemMessage bool
	// GitToolsNeedRepo is the `git-tools-need-repo` key: the git tools leave the menu when the
	// session's workspace is not a repository. Off by default; read through GitToolsNeedRepoOn.
	GitToolsNeedRepo bool
	// EmptyRetryLadder is the `empty-retry-ladder` key: the second and third empty-reply retries
	// send a context-aware nudge instead of repeating the first. Off by default; read through
	// EmptyRetryLadderOn.
	EmptyRetryLadder bool
	// FirstWriteNudge is the `first-write-nudge` key: until the first file write, every request
	// ends with a note asking the model to write a small first file now rather than plan the whole
	// solution first. Off by default; read through FirstWriteNudgeOn.
	FirstWriteNudge bool
	// ReasoningOffAfterStall is the `reasoning-off-after-stall` key: after a reply of reasoning only,
	// or one cut off at the output cap having shown little else,
	// the Agent's requests ask for reasoning off until its next file-changing tool call
	// (ReasoningOffUntilExchangeEnd takes that ending away) or the Exchange's end. Off by default;
	// read through ReasoningOffAfterStallOn.
	ReasoningOffAfterStall bool
	// ReasoningOffUntilExchangeEnd is the `reasoning-off-until-exchange-end` key: reasoning that
	// ReasoningOffAfterStall switched off stays off past the file-changing tool calls, until the
	// Exchange's end (ADR 0050, amendment 2026-12-24). It does nothing without that key. Off by
	// default; read through ReasoningOffUntilExchangeEndOn.
	ReasoningOffUntilExchangeEnd bool
}

// StableSystemMessageOn, GitToolsNeedRepoOn, EmptyRetryLadderOn, FirstWriteNudgeOn,
// ReasoningOffAfterStallOn and ReasoningOffUntilExchangeEndOn are the ONE read of each ship-off key:
// the key && !Bypass, and for the last also the key it extends. Each shapes what the model is sent,
// so Bypass —
// the bare loop every model-facing behaviour is measured against (ADR 0006) — takes it away. That
// is resolved here, per key, rather than by Reaction class: none of the six is a classed Reaction the
// dispatcher's Bypass gate would skip, so a reader that consulted the raw field would run the
// behaviour under Bypass.

// StableSystemMessageOn reports whether the per-request context moves off the system message.
func (g Generation) StableSystemMessageOn() bool { return g.StableSystemMessage && !g.Bypass }

// GitToolsNeedRepoOn reports whether the git tools leave the menu outside a repository.
func (g Generation) GitToolsNeedRepoOn() bool { return g.GitToolsNeedRepo && !g.Bypass }

// EmptyRetryLadderOn reports whether the later empty-reply retries send the ladder's nudge.
func (g Generation) EmptyRetryLadderOn() bool { return g.EmptyRetryLadder && !g.Bypass }

// FirstWriteNudgeOn reports whether requests carry the first-write note until the first file write.
func (g Generation) FirstWriteNudgeOn() bool { return g.FirstWriteNudge && !g.Bypass }

// ReasoningOffAfterStallOn reports whether a reply of reasoning only, or one cut off at the output cap
// having shown little else, switches reasoning off for the requests after it.
func (g Generation) ReasoningOffAfterStallOn() bool { return g.ReasoningOffAfterStall && !g.Bypass }

// ReasoningOffUntilExchangeEndOn reports whether reasoning switched off after a stall stays off until
// the Exchange ends, rather than until the next file-changing tool call. It takes both keys, since
// without ReasoningOffAfterStall nothing is switched off; that accessor carries the Bypass rule.
func (g Generation) ReasoningOffUntilExchangeEndOn() bool {
	return g.ReasoningOffUntilExchangeEnd && g.ReasoningOffAfterStallOn()
}

// ObserveRunner is the observe lane's door on the Driver-built Runner (apogee.ReactionRunner): the
// four methods of it the Agent drives (Config.ObserveRunner).
//
// Replace is the live-swap door, so a swap of the whole Generation reaches both halves behind one
// call (ADR 0076 A8). It retires the running list and starts the new one, and refuses a list it
// cannot run — an unresolvable `workspace:` — leaving the running one in place.
//
// SessionStarted is the session-boundary door: the top-level Agent calls it once per Session
// boundary with how the session started, and the Runner fires its `session-started` entries with
// that start on the payload (MomentSessionStarted). It is ENQUEUE-ONLY, because every boundary a
// TUI crosses runs on the Bubble Tea Update goroutine: it never blocks, never reports — a full
// queue is counted and stated at the drain, never on the caller's goroutine — and never forwards
// anything to the Driver's sink, since the notice is no Event.
//
// SessionStartedFor is the same door narrowed to the entries named by ids: the top-level Agent calls
// it when a live swap ARMS `session-started` entries after its boundary was announced but before the
// session's first user message (a repo entry adopted, or a global one added, before the first
// prompt), so those entries fire once for the session they joined, with that boundary's start,
// while every entry that already fired at the boundary hears nothing. An id the running list holds
// no subscribing entry for fires nothing. It keeps SessionStarted's enqueue-only contract whole.
//
// CompactionFinished is the fold door: the top-level Agent calls it once after every compaction
// fold that ran — its Replace done — with which trigger ran it and the Turn it ran at, and the
// Runner fires its `compaction-finished` entries with both on the payload
// (MomentCompactionFinished). A fold that faulted, was cancelled or folded nothing calls it not at
// all, and neither does a delegate's fold. It is enqueue-only for the same reason as
// SessionStarted: `/compact` folds on the TUI's Update goroutine.
type ObserveRunner interface {
	Replace(list []Reaction) error
	SessionStarted(start SessionStart)
	SessionStartedFor(start SessionStart, ids []string)
	CompactionFinished(fold CompactionFold, turn int)
}

// Validate reports whether the Generation is well formed, wrapping ErrInvalidReaction with what
// is wrong. Floor, Bypass and the notice switch are booleans and cannot be malformed, so every
// check is about the two lanes: each entry takes a class its lane accepts — observe for the
// Runner's lane, advise or gate for the sync lane, which is the user's alone — and no two entries
// WITHIN one lane share an ID, which is what a firing is reported under. The same ID may appear in
// both lanes: one configured entry resolves to up to one reaction per class and they all carry the
// entry's id.
//
// It does NOT re-run Reaction.Validate per entry: an entry's own rules are answered ONCE, where the
// entry is built — the config layer's mapping for a `reactions:` file, the agent's arming step for
// Config.Reactions — and the lanes here are the checks only the whole value can make. A Generation
// handed to the swap seam (Agent.SetReactions) is validated there, and nowhere below it: the seam's
// one validation runs this, the observe lane's per-entry rules (internal/reactions' ValidateAll,
// which this package cannot import) and the engine's reserved sync ids.
func (g Generation) Validate() error {
	seen := make(map[string]bool, len(g.Observe))
	for _, r := range g.Observe {
		if r.Class != ClassObserve {
			return fmt.Errorf(
				"%w %q: the observe list takes class %q, not %q",
				ErrInvalidReaction, r.ID, ClassObserve, r.Class,
			)
		}
		if seen[r.ID] {
			return fmt.Errorf("%w %q: listed twice in the observe list", ErrInvalidReaction, r.ID)
		}
		seen[r.ID] = true
	}

	seenSync := make(map[string]bool, len(g.Sync))
	for _, r := range g.Sync {
		if r.Origin != OriginUser {
			return fmt.Errorf(
				"%w %q: the sync list takes origin %q, not %q",
				ErrInvalidReaction, r.ID, OriginUser, r.Origin,
			)
		}
		if r.Class != ClassAdvise && r.Class != ClassGate {
			return fmt.Errorf(
				"%w %q: the sync list takes class %q or %q, not %q",
				ErrInvalidReaction, r.ID, ClassAdvise, ClassGate, r.Class,
			)
		}
		if seenSync[r.ID] {
			return fmt.Errorf("%w: the sync list names %q twice", ErrInvalidReaction, r.ID)
		}
		seenSync[r.ID] = true
	}
	return nil
}

// SplitLanes divides one reaction list into the two lanes a Generation carries: class observe
// goes to the async lane the Runner fires, classes advise and gate to the sync lane the Agent
// runs inside the loop. Order is preserved within each lane, so a cascade fires in the order the
// configuration file wrote. A class outside those three occupies neither lane and is dropped —
// a configured entry resolves to nothing else, and Generation.Validate would refuse one in either
// list. Each result is nil when its lane is empty.
func SplitLanes(list []Reaction) (observe, sync []Reaction) {
	for _, r := range list {
		switch r.Class {
		case ClassObserve:
			observe = append(observe, r)
		case ClassAdvise, ClassGate:
			sync = append(sync, r)
		}
	}
	return observe, sync
}

// LanesOf is the Generation one resolved reaction list arms: its observe and sync lanes, divided
// by SplitLanes, with every other member zero. It is the one seam a Driver divides its list at, so
// a host hands the arm (Agent.SetReactions, run.Spec.Generation) the two lanes as one value rather
// than splitting them itself. A host that needs the observe lane alone — the list a Reaction Runner
// is built over, which fires whatever it is handed whatever its class — reads it off the result.
// The Floor, Bypass and notice members are the caller's to fill: the list does not carry them.
func LanesOf(list []Reaction) Generation {
	observe, sync := SplitLanes(list)
	return Generation{Observe: observe, Sync: sync}
}
