package eventjson

import (
	"encoding/json"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
)

// The thirty-three line kinds of ADR 0075 §4 — thirty-one Event variants, workflow_phase (ADR 0087),
// malformed_chunks, sub_agent_group (ADR 0103 decision 13), context_estimate, upstream_switched
// (adr-0075-amend-1102), task_list, context_cost (adr-0075-amend-1108), mcp_server
// (adr-0075-amend-1109), upstream_loading (adr-0075-amend-1110), question (adr-0075-amend-1124),
// snapshot (adr-0075-amend-1214) and reasoning_cut (adr-0075-amend-1224) the newest, plus the two frames that bracket a run and are not Events. They are snake_case on
// purpose: a notice Moment's kebab-case name for a neighbouring moment is a DIFFERENT moment, and
// the case difference is the signal.
// seam_closed is the one kind the Writer holds back unless asked for (Options.Seams): the mapping
// here is total, the gating is the Writer's.
const (
	kindToken             = "token"
	kindReasoning         = "reasoning"
	kindStreamReset       = "stream_reset"
	kindMessage           = "message"
	kindToolCall          = "tool_call"
	kindToolResult        = "tool_result"
	kindSubAgentPhase     = "sub_agent_phase"
	kindSubAgentNamed     = "sub_agent_named"
	kindChildInterjection = "child_interjection"
	kindApproval          = "approval"
	kindTurn              = "turn"
	kindReactionFired     = "reaction_fired"
	kindError             = "error"
	kindPrune             = "prune"
	kindRefClipped        = "ref_clipped"
	kindUsage             = "usage"
	kindAudit             = "audit"
	kindSeamClosed        = "seam_closed"
	kindUpstreamAttempt   = "upstream_attempt"
	kindWorkflowPhase     = "workflow_phase"
	kindMalformedChunks   = "malformed_chunks"
	kindSubAgentGroup     = "sub_agent_group"
	kindContextEstimate   = "context_estimate"
	kindUpstreamSwitched  = "upstream_switched"
	kindTaskList          = "task_list"
	kindContextCost       = "context_cost"
	kindMCPServer         = "mcp_server"
	kindUpstreamLoading   = "upstream_loading"
	kindQuestion          = "question"
	kindSnapshot          = "snapshot"
	kindReasoningCut      = "reasoning_cut"
	kindRunStarted        = "run_started"
	kindRunFinished       = "run_finished"
)

// kindPrompt is the journal's own line kind (ADR 0103 decision 11): the Driver writes one for each
// top-level prompt and each Interjection, because prompts are not Events (ADR 0025). It is not part
// of the headless vocabulary, so Kinds does not list it; Decode reads it into Line.Prompt.
const kindPrompt = "prompt"

// Prompt is the `data` of a prompt line: the text the human submitted, and whether it was an
// Interjection into a run already in flight rather than a top-level prompt.
type Prompt struct {
	Text         string `json:"text"`
	Interjection bool   `json:"interjection"`
}

// Kinds returns every line kind the Event lines can carry, the two frames included, in the order
// ADR 0075 §4 lists them, a kind added since placed before the frames. It is the vocabulary itself rather than a derivation of it, so the
// manual's table of kinds is checkable against the code that writes them instead of drifting from
// it silently. The caller receives a fresh slice it may keep or sort.
func Kinds() []string {
	return []string{
		kindToken,
		kindReasoning,
		kindStreamReset,
		kindMessage,
		kindToolCall,
		kindToolResult,
		kindSubAgentPhase,
		kindSubAgentNamed,
		kindChildInterjection,
		kindApproval,
		kindTurn,
		kindReactionFired,
		kindError,
		kindPrune,
		kindRefClipped,
		kindUsage,
		kindAudit,
		kindSeamClosed,
		kindUpstreamAttempt,
		kindWorkflowPhase,
		kindMalformedChunks,
		kindSubAgentGroup,
		kindContextEstimate,
		kindUpstreamSwitched,
		kindTaskList,
		kindContextCost,
		kindMCPServer,
		kindUpstreamLoading,
		kindQuestion,
		kindSnapshot,
		kindReasoningCut,
		kindRunStarted,
		kindRunFinished,
	}
}

// Encode maps one domain.Event to the three things a line is built from: its kind, the EventBase
// the envelope's turn/depth/call_id/run_id are stamped from, and the value that marshals to the
// line's `data` object.
//
// ok is false for the one SINK-ONLY variant, domain.WireEvent, and for a nil or unrecognised
// event. The Inspector's raw provider protocol is excluded by ADR 0075 decision 2: putting a wire
// format on a documented stdout contract would make it part of a public surface. A caller that
// sees false writes no line at all and, per the same decision, consumes no sequence number for it.
// Every other variant maps to a kind, with every member a Driver's fold reads (ADR 0103): a
// sub-agent group's announced size writes a sub_agent_group line (ADR 0103 decision 13, amending
// ADR 0025), and a workflow_phase line is written for every phase, the two that describe a
// Workflow's shape for a drawing Driver — item_started and stage_finished — included.
//
// A domain.SeamClosedEvent maps to the seam_closed kind, but only PART of it: its Value is the
// seam's live working value, read-only and valid only for the duration of Emit, so no line carries
// it — a consumer reads which seam closed and which reactions fired, nothing more. Whether that
// line is written at all is the Writer's call (Options.Seams), not this mapping's.
//
// base is read as ev.EventBase explicitly at every case, which matters for domain.AuditEvent
// alone: that variant declares a CallID of its own — the AUDITED call — which shadows the
// embedded one. The envelope must carry the SPAWNING delegation's id like every other line, so the
// embedded field is what travels here and the audited call rides `data.call_id`.
//
// A usage line's `currency` is the one data member no Event carries: it is the run's configured
// label, which a Writer holds (Options.Currency, Writer.SetCurrency) and passes in through encode.
// Encode itself writes the label as "" — what an unpriced line carries anyway.
func Encode(ev domain.Event) (kind string, base domain.EventBase, data any, ok bool) {
	return encode(ev, "")
}

// encode is Encode with the run's currency label in hand, stated on a usage line only under
// FrameCurrency's rule.
func encode(ev domain.Event, currency string) (kind string, base domain.EventBase, data any, ok bool) {
	switch e := ev.(type) {
	case domain.TokenEvent:
		return kindToken, e.EventBase, tokenData{Text: e.Text}, true
	case domain.ReasoningEvent:
		return kindReasoning, e.EventBase, reasoningData{Text: e.Text}, true
	case domain.StreamResetEvent:
		return kindStreamReset, e.EventBase, streamResetData{}, true
	case domain.MessageEvent:
		return kindMessage, e.EventBase, messageData{Text: e.Text, FinishReason: string(e.FinishReason)}, true
	case domain.ToolCallEvent:
		return kindToolCall, e.EventBase, toolCallData{
			Call:         toolCallOf(e.Call),
			ResolvedPath: e.ResolvedPath,
			SpawnRunID:   e.SpawnRunID,
		}, true
	case domain.ToolResultEvent:
		return kindToolResult, e.EventBase, toolResultData{
			Result:          toolResultOf(e.Result),
			Tool:            e.Tool,
			WriteTarget:     e.WriteTarget,
			SpawnRunID:      e.SpawnRunID,
			EstimatedTokens: e.EstimatedTokens,
		}, true
	case domain.SubAgentPhaseEvent:
		return kindSubAgentPhase, e.EventBase, subAgentPhaseData{
			Phase:        string(e.Phase),
			Result:       toolResultOf(e.Result),
			StepCap:      e.StepCap,
			CapRequested: e.CapRequested,
			At:           timeOrNull(e.At),
		}, true
	case domain.SubAgentGroupEvent:
		return kindSubAgentGroup, e.EventBase, subAgentGroupData{Size: e.Size, Width: e.Width}, true
	case domain.SubAgentNamedEvent:
		return kindSubAgentNamed, e.EventBase, subAgentNamedData{Name: e.Name}, true
	case domain.ChildInterjectionEvent:
		return kindChildInterjection, e.EventBase, childInterjectionData{
			Input:  userInputOf(e.Input),
			Landed: e.Landed,
			Reason: string(e.Reason),
		}, true
	case domain.ApprovalEvent:
		return kindApproval, e.EventBase, approvalData{
			Phase:    string(e.Phase),
			Request:  approvalRequestOf(e.Request),
			Decision: string(e.Decision),
			Rules:    allowRulesOf(e.Rules),
		}, true
	case domain.TurnEvent:
		return kindTurn, e.EventBase, turnData{
			Status:     string(e.Status),
			Faulted:    e.Faulted,
			StepCapped: e.StepCapped,
		}, true
	case domain.ReactionFiredEvent:
		return kindReactionFired, e.EventBase, reactionFiredData{
			Reaction: e.Reaction,
			Origin:   string(e.Origin),
			Moment:   string(e.Moment),
			Action:   e.Action,
			Detail:   e.Detail,
		}, true
	case domain.ErrorEvent:
		return kindError, e.EventBase, errorData{Source: e.Source, Err: e.Err}, true
	case domain.PruneEvent:
		return kindPrune, e.EventBase, pruneData{Results: e.Results, Tokens: e.Tokens}, true
	case domain.RefClippedEvent:
		return kindRefClipped, e.EventBase, refClippedData{Ref: e.Ref, Tokens: e.Tokens, Absolute: e.Absolute}, true
	case domain.UsageEvent:
		return kindUsage, e.EventBase, usageOf(e, currency), true
	case domain.ContextEstimateEvent:
		return kindContextEstimate, e.EventBase, contextEstimateData{Tokens: e.Tokens, Calibrated: e.Calibrated}, true
	case domain.TaskListEvent:
		return kindTaskList, e.EventBase, taskListOf(e), true
	case domain.ContextCostEvent:
		return kindContextCost, e.EventBase, contextCostOf(e.Cost), true
	case domain.AuditEvent:
		return kindAudit, e.EventBase, auditData{
			Tool:     e.Tool,
			CallID:   e.CallID,
			Decision: e.Decision,
			Reason:   e.Reason,
			IsError:  e.IsError,
		}, true
	case domain.SeamClosedEvent:
		return kindSeamClosed, e.EventBase, seamClosedData{
			Seam:  string(e.Seam.Closing()),
			Fired: firedOrEmpty(e.Fired),
		}, true
	case domain.UpstreamAttemptEvent:
		return kindUpstreamAttempt, e.EventBase, upstreamAttemptData{
			Server:       e.Server,
			Endpoint:     e.Endpoint,
			Model:        e.Model,
			RequestID:    e.RequestID,
			Index:        e.Index,
			TTFBMs:       e.TTFB.Milliseconds(),
			TTFTMs:       e.TTFT.Milliseconds(),
			LastMs:       e.Last.Milliseconds(),
			DurationMs:   e.Duration.Milliseconds(),
			OutputTokens: e.OutputTokens,
			Outcome:      e.Outcome,
			FinishReason: string(e.FinishReason),
		}, true
	case domain.WorkflowPhaseEvent:
		return kindWorkflowPhase, e.EventBase, workflowPhaseOf(e), true
	case domain.MalformedChunksEvent:
		return kindMalformedChunks, e.EventBase, malformedChunksData{Count: e.Count}, true
	case domain.UpstreamSwitchedEvent:
		return kindUpstreamSwitched, e.EventBase, upstreamSwitchedData{
			FromServer: e.FromServer,
			FromModel:  e.FromModel,
			ToServer:   e.ToServer,
			ToModel:    e.ToModel,
			Fault:      e.Fault,
			WaitedMs:   e.Waited.Milliseconds(),
			Seat:       string(e.Seat),
		}, true
	case domain.UpstreamLoadingEvent:
		return kindUpstreamLoading, e.EventBase, upstreamLoadingData{Server: e.Server, Model: e.Model}, true
	case domain.QuestionEvent:
		return kindQuestion, e.EventBase, questionData{
			Question:    e.Request.Question,
			Choices:     choicesOrEmpty(e.Request.Choices),
			MultiSelect: e.Request.MultiSelect,
		}, true
	case domain.SnapshotEvent:
		return kindSnapshot, e.EventBase, snapshotData{
			ToolCallID: e.ToolCallID,
			Phase:      string(e.Phase),
			Paths:      pathsOrEmpty(e.Paths),
			BoundBytes: e.Bound,
			TookMs:     e.Took.Milliseconds(),
		}, true
	case domain.ReasoningCutEvent:
		return kindReasoningCut, e.EventBase, reasoningCutData{Tokens: e.Tokens, Chars: e.Chars, Limit: e.Limit}, true
	case domain.MCPServerEvent:
		return kindMCPServer, e.EventBase, mcpServerData{
			Server:    e.Server,
			Transport: e.Transport,
			Project:   e.Project,
			Phase:     string(e.Phase),
			Tools:     e.Tools,
			Cause:     e.Cause,
			Kept:      e.Kept,
			Reason:    string(e.Reason),
		}, true
	default:
		return "", domain.EventBase{}, nil, false
	}
}

// The per-variant `data` values. Every exported field carries an explicit snake_case tag and NONE
// carries omitempty: ADR 0075 decision 3 promises a consumer never has to test for a missing key,
// so a zero value is written as the zero and not dropped. The tags name the variant's own fields
// under the same names. Every member a Driver's fold reads is on its line (ADR 0103): a member
// added to a variant since joins its object additively (ADR 0075 decision 10), after the members
// already there. Three things stay off by design — domain.SeamClosedEvent's live Value (Encode),
// an image's bytes (inputImage) and the Go type of a malformed call's parse error, which travels
// as its text (malformedArguments).

// tokenData is the token line: one streamed chunk of assistant text.
type tokenData struct {
	Text string `json:"text"`
}

// reasoningData is the reasoning line: one newly-revealed chunk of the model's reasoning channel.
type reasoningData struct {
	Text string `json:"text"`
}

// streamResetData is the stream_reset line. The variant carries nothing but its EventBase, so the
// object is empty — and it is still an object, because `data` is never null on an Event line.
type streamResetData struct{}

// messageData is the message line: a completed assistant message, and why the model stopped writing
// it — "length" for one cut off at the output cap, "" where the stream named no reason. FinishReason
// joined the line additively (ADR 0075 decision 10), so it sits last.
type messageData struct {
	Text         string `json:"text"`
	FinishReason string `json:"finish_reason"`
}

// toolCallData is the tool_call line: the requested call, and where its path argument really
// points when that differs from what the argument names. SpawnRunID is the run id of the
// delegation a sub_agent call spawns — the run_id every line that delegation emits carries in its
// envelope — and "" for a call that spawns none. It joined the line additively (ADR 0075
// decision 10), so it sits last.
type toolCallData struct {
	Call         toolCall `json:"call"`
	ResolvedPath string   `json:"resolved_path"`
	SpawnRunID   string   `json:"spawn_run_id"`
}

// toolResultData is the tool_result line: one tool's outcome after execution, the tool it ran
// under, the path it wrote — "" when the call wrote none — and, for a delegation's result, the
// run id of the delegation it answers, the same spawn_run_id its tool_call line carried ("" for
// any other result). The three trailing members joined the line additively (ADR 0075 decision
// 10), so they sit after the result rather than before it. estimated_tokens — the engine's
// estimate of the tokens the result's content adds to the emitting agent's context, 0 where none
// was made — joined after them on the same terms, so spawn_run_id is no longer last.
type toolResultData struct {
	Result          toolResult `json:"result"`
	Tool            string     `json:"tool"`
	WriteTarget     string     `json:"write_target"`
	SpawnRunID      string     `json:"spawn_run_id"`
	EstimatedTokens int        `json:"estimated_tokens"`
}

// subAgentPhaseData is the sub_agent_phase line: one delegation crossing a lifecycle boundary.
// Cancelled has no source any more and is always false: a cancel settles every delegation with a
// result instead of rolling it back (ADR 0088, superseding ADR 0075 decision 12), so every finished
// phase reports one, and domain.SubAgentPhaseEvent no longer carries a flag for it. The key stays
// on the line because removing a member bumps the contract's `v` (ADR 0075); in a log written
// before that change, true marked a finished phase with no result.
//
// StepCap and CapRequested are the child's step-cap facts on the started phase — the cap it runs
// under (0 for unbounded) and the `max_steps` its call asked for when that ask was clamped to a
// lower configured cap (0 otherwise) — and 0 on every finished phase.
//
// At is the moment the phase was crossed, RFC3339Nano, on both phases (adr-0075-amend-1108). It
// joined the line last, additively, and is always written: a pointer, so a zero time is `null`
// rather than a year-one stamp — never omitted (ADR 0075 decision 3).
type subAgentPhaseData struct {
	Phase        string     `json:"phase"`
	Result       toolResult `json:"result"`
	Cancelled    bool       `json:"cancelled"`
	StepCap      int        `json:"step_cap"`
	CapRequested int        `json:"cap_requested"`
	At           *string    `json:"at"`
}

// timeOrNull renders a moment as an RFC3339Nano string, nil — written `null` — for the zero time.
func timeOrNull(at time.Time) *string {
	if at.IsZero() {
		return nil
	}
	stamp := at.Format(time.RFC3339Nano)
	return &stamp
}

// subAgentGroupData is the sub_agent_group line: a reply's group of two or more delegations
// announced before the first of them is prepared — how many members will run, and the pool width
// they run at (1 for a serial group). Its envelope is the agent whose reply holds the group.
type subAgentGroupData struct {
	Size  int `json:"size"`
	Width int `json:"width"`
}

// workflowPhaseData is the workflow_phase line: one Workflow crossing a lifecycle boundary, on every
// phase domain.WorkflowPhaseEvent reports. Stage, item, index, resumed and receipt are the zero
// values on the phases they do not describe, and the receipt's status is "" on every phase but
// item_finished. Call is on every phase: the call id the Workflow's item children carry as their
// envelope's call_id.
//
// The members after call describe the Workflow's shape, so a Driver can rebuild it from the lines
// alone, each on the phases domain.WorkflowPhaseEvent documents and the zero value elsewhere:
// item_name (the item's short name), background, origin, stages and stage_kinds (null off the
// started phase), items, round, rounds, outcome, run, attempt, resume, and tally — null except on
// finished and stopped.
type workflowPhaseData struct {
	Phase      string          `json:"phase"`
	Workflow   string          `json:"workflow"`
	Name       string          `json:"name"`
	Stage      string          `json:"stage"`
	Item       string          `json:"item"`
	Index      int             `json:"index"`
	Resumed    bool            `json:"resumed"`
	Receipt    workflowReceipt `json:"receipt"`
	Detail     string          `json:"detail"`
	Call       string          `json:"call"`
	ItemName   string          `json:"item_name"`
	Background bool            `json:"background"`
	Origin     string          `json:"origin"`
	Stages     []string        `json:"stages"`
	StageKinds []string        `json:"stage_kinds"`
	Items      int             `json:"items"`
	Round      int             `json:"round"`
	Rounds     int             `json:"rounds"`
	Outcome    string          `json:"outcome"`
	Run        string          `json:"run"`
	Attempt    int             `json:"attempt"`
	Resume     string          `json:"resume"`
	Tally      *workflowTally  `json:"tally"`
}

// workflowTally mirrors domain.WorkflowTally: the items a finished or stopped Workflow ran, by the
// receipt each ended on, and those a cancel left unfinished.
type workflowTally struct {
	OK         int `json:"ok"`
	Partial    int `json:"partial"`
	Blocked    int `json:"blocked"`
	Unfinished int `json:"unfinished"`
}

// workflowPhaseOf converts a domain.WorkflowPhaseEvent to its line's data.
func workflowPhaseOf(e domain.WorkflowPhaseEvent) workflowPhaseData {
	return workflowPhaseData{
		Phase:      string(e.Phase),
		Workflow:   e.Workflow,
		Name:       e.Name,
		Stage:      e.Stage,
		Item:       e.Item,
		Index:      e.Index,
		Resumed:    e.Resumed,
		Receipt:    workflowReceiptOf(e.Receipt),
		Detail:     e.Detail,
		Call:       e.Call,
		ItemName:   e.ItemName,
		Background: e.Background,
		Origin:     e.Origin,
		Stages:     e.Stages,
		StageKinds: e.StageKinds,
		Items:      e.Items,
		Round:      e.Round,
		Rounds:     e.Rounds,
		Outcome:    string(e.Outcome),
		Run:        e.Run,
		Attempt:    e.Attempt,
		Resume:     e.Resume,
		Tally:      workflowTallyOf(e.Tally),
	}
}

// workflowTallyOf copies a tally onto the line, nil for none so the member encodes as null.
func workflowTallyOf(tally *domain.WorkflowTally) *workflowTally {
	if tally == nil {
		return nil
	}
	return &workflowTally{
		OK:         tally.OK,
		Partial:    tally.Partial,
		Blocked:    tally.Blocked,
		Unfinished: tally.Unfinished,
	}
}

// workflowReceipt is a workflow item's receipt on the line. Fields is an object on every line,
// empty when the receipt has none.
type workflowReceipt struct {
	Status  string            `json:"status"`
	Summary string            `json:"summary"`
	Fields  map[string]string `json:"fields"`
}

// workflowReceiptOf copies a receipt onto the line, a missing field map written as an empty object.
func workflowReceiptOf(receipt domain.WorkflowReceipt) workflowReceipt {
	fields := receipt.Fields
	if fields == nil {
		fields = map[string]string{}
	}
	return workflowReceipt{Status: receipt.Status, Summary: receipt.Summary, Fields: fields}
}

// subAgentNamedData is the sub_agent_named line: the name the out-of-band namer gave a delegation
// the model left unnamed.
type subAgentNamedData struct {
	Name string `json:"name"`
}

// childInterjectionData is the child_interjection line: the fate of one message a human addressed
// to a running sub-agent. Reason is why an undelivered message did not land and "" on a landed one;
// it is always present, like every other member, and its set is open (ADR 0075 §10).
type childInterjectionData struct {
	Input  userInput `json:"input"`
	Landed bool      `json:"landed"`
	Reason string    `json:"reason"`
}

// approvalData is the approval line. Decision is meaningless on the requested phase and carries
// the verdict on the decided one, exactly as the variant does. Rules lists the Allow rules that
// answered a gate in the Approver's place (decision `allowed-by-rule`), null on every other line.
type approvalData struct {
	Phase    string          `json:"phase"`
	Request  approvalRequest `json:"request"`
	Decision string          `json:"decision"`
	Rules    []allowRule     `json:"rules"`
}

// allowRule mirrors domain.AllowRule — the family a rule answers for, its text and its layer.
type allowRule struct {
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Layer string `json:"layer"`
}

// allowRulesOf lists the rules on the line, nil for none — the member then encodes as null.
func allowRulesOf(rules []domain.AllowRule) []allowRule {
	if len(rules) == 0 {
		return nil
	}
	out := make([]allowRule, len(rules))
	for i, r := range rules {
		out[i] = allowRule{Kind: string(r.Kind), Text: r.Text, Layer: string(r.Layer)}
	}
	return out
}

// turnData is the turn line: a Turn's quiescent boundary. Unlike the Reaction vocabulary's
// turn-finished this is emitted at EVERY depth.
type turnData struct {
	Status     string `json:"status"`
	Faulted    bool   `json:"faulted"`
	StepCapped bool   `json:"step_capped"`
}

// reactionFiredData is the reaction_fired line: the ONE firing line of the Reaction core (ADR 0076
// D1). Reaction is the reaction's id — for an
// engine builtin, the same config key a user writes in config.yaml — so a reader never has to map
// an internal name back to the switch that turns the behaviour off.
type reactionFiredData struct {
	Reaction string `json:"reaction"`
	Origin   string `json:"origin"`
	Moment   string `json:"moment"`
	Action   string `json:"action"`
	Detail   string `json:"detail"`
}

// errorData is the error line: a localised, recovered fault. The member is `err` because the tag
// is the variant's own field name folded to snake_case — the mechanical rule this whole mapping
// follows — and not the `error` a notice Moment spells.
type errorData struct {
	Source string `json:"source"`
	Err    string `json:"err"`
}

// pruneData is the prune line: how many stale tool results the engine replaced and what it
// estimates that freed.
type pruneData struct {
	Results int `json:"results"`
	Tokens  int `json:"tokens"`
}

// refClippedData is the ref_clipped line: which attached reference entered the conversation
// clipped, the bound in tokens it was clipped to, and whether that bound was the absolute
// per-reference cap (true) or the reference's share of the History allocation (false).
type refClippedData struct {
	Ref      string `json:"ref"`
	Tokens   int    `json:"tokens"`
	Absolute bool   `json:"absolute"`
}

// malformedChunksData is the malformed_chunks line: how many undecodable stream chunks a reply
// that still ended successfully skipped — text or a tool call it carried may be missing.
type malformedChunksData struct {
	Count int `json:"count"`
}

// contextEstimateData is the context_estimate line: the engine's estimate of the emitting agent's
// context fill after a tool-result append — the last reading at that depth plus what was appended
// since — and whether the estimator had been calibrated against a real reading. The next usage
// line at the same depth supersedes it.
type contextEstimateData struct {
	Tokens     int  `json:"tokens"`
	Calibrated bool `json:"calibrated"`
}

// taskListData is the task_list line: the emitting agent's whole task list as a successful
// task_list call left it, in the model's order. items is always an array — `[]` for a list the
// call cleared — and never null, so a reader replaces its copy without a nil test.
type taskListData struct {
	Items []taskItemData `json:"items"`
}

// taskItemData is one row of a task_list line: the task's text and whether it is finished.
type taskItemData struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// taskListOf maps a TaskListEvent to its line, an empty list included as `[]`.
func taskListOf(e domain.TaskListEvent) taskListData {
	items := make([]taskItemData, 0, len(e.Items))
	for _, item := range e.Items {
		items = append(items, taskItemData{Text: item.Text, Done: item.Done})
	}
	return taskListData{Items: items}
}

// contextCostOf maps a ContextCostEvent's report to its line, in the run_finished frame's own
// context_cost shape (ContextCost, writer.go) so a reader parses the two with one type. Unlike the
// frame — whose null rows mark a run that never built a session — the line always has a session
// behind it, so rows is always an array, `[]` for an agent that seeds nothing, never null.
func contextCostOf(report domain.ContextCost) ContextCost {
	rows := make([]ContextCostRow, 0, len(report.Rows))
	for _, row := range report.Rows {
		rows = append(rows, ContextCostRow{Name: row.Name, Bytes: row.Bytes, Tokens: row.Tokens})
	}
	return ContextCost{Rows: rows, Bytes: report.Bytes, Tokens: report.Tokens, Calibrated: report.Calibrated}
}

// usageData is the usage line: the token accounting an Upstream reply carried, the emitting
// agent's running totals, and the model and window that fill sits in. served_model is the id the
// server put on the reply — what actually answered, beside the model that was asked for — and ""
// where the server named none; added within v 2, since a member a reader did not know is one it
// ignores.
//
// The priced Spend (money, ADR 0093) rides beside the tokens on the same additive terms: cost and
// priced are THIS call's amount and whether it was priced at all, cumulative_cost and
// cumulative_unpriced_calls the emitting agent's running sums, and currency the label every amount
// is in — the configured one only once a call behind the running sums was priced (FrameCurrency).
// Amounts are exact decimals (CostAmount), and an unpriced line writes the zero values rather than
// dropping the keys.
//
// delegate_fold marks the one maintenance reading that is not a Compaction — the fold of a capped
// delegate's conversation, which compacted nothing — and cumulative_priced_calls counts how many
// of cumulative_calls were priced. Both joined the line additively, so they sit last.
//
// finish_reason is the reason the upstream gave for ending the reply ("stop", "length",
// "tool_calls", …; the set is open) — "length" is a reply cut at its output cap. It joined the line
// additively after those, so it sits last, and it is "" where the reply named none.
type usageData struct {
	PromptTokens       int    `json:"prompt_tokens"`
	CompletionTokens   int    `json:"completion_tokens"`
	TotalTokens        int    `json:"total_tokens"`
	CachedPromptTokens int    `json:"cached_prompt_tokens"`
	Model              string `json:"model"`
	ServedModel        string `json:"served_model"`
	ContextWindow      int    `json:"context_window"`

	CumulativePromptTokens       int `json:"cumulative_prompt_tokens"`
	CumulativeCompletionTokens   int `json:"cumulative_completion_tokens"`
	CumulativeTotalTokens        int `json:"cumulative_total_tokens"`
	CumulativeCachedPromptTokens int `json:"cumulative_cached_prompt_tokens"`
	CumulativeCalls              int `json:"cumulative_calls"`

	Cost                    json.Number `json:"cost"`
	Priced                  bool        `json:"priced"`
	CumulativeCost          json.Number `json:"cumulative_cost"`
	CumulativeUnpricedCalls int         `json:"cumulative_unpriced_calls"`
	Currency                string      `json:"currency"`

	Maintenance           bool `json:"maintenance"`
	DelegateFold          bool `json:"delegate_fold"`
	CumulativePricedCalls int  `json:"cumulative_priced_calls"`

	FinishReason string `json:"finish_reason"`
}

// usageOf converts a domain.UsageEvent to its line's data, the run's currency label stated under
// FrameCurrency's rule.
func usageOf(e domain.UsageEvent, currency string) usageData {
	return usageData{
		PromptTokens:                 e.PromptTokens,
		CompletionTokens:             e.CompletionTokens,
		TotalTokens:                  e.TotalTokens,
		CachedPromptTokens:           e.CachedPromptTokens,
		Model:                        e.Model,
		ServedModel:                  e.ServedModel,
		ContextWindow:                e.ContextWindow,
		CumulativePromptTokens:       e.Cumulative.PromptTokens,
		CumulativeCompletionTokens:   e.Cumulative.CompletionTokens,
		CumulativeTotalTokens:        e.Cumulative.TotalTokens,
		CumulativeCachedPromptTokens: e.Cumulative.CachedPromptTokens,
		CumulativeCalls:              e.Cumulative.Calls,
		Cost:                         CostAmount(e.CostMicros),
		Priced:                       e.Priced,
		CumulativeCost:               CostAmount(e.Cumulative.CostMicros),
		CumulativeUnpricedCalls:      e.Cumulative.UnpricedCalls,
		Currency:                     FrameCurrency(e.Cumulative, currency),
		Maintenance:                  e.Maintenance,
		DelegateFold:                 e.DelegateFold,
		CumulativePricedCalls:        e.Cumulative.PricedCalls,
		FinishReason:                 string(e.FinishReason),
	}
}

// auditData is the audit line. CallID is the AUDITED call — the one this record is about — while
// the envelope's call_id is the spawning delegation, read off the embedded EventBase the variant's
// own field shadows.
type auditData struct {
	Tool     string `json:"tool"`
	CallID   string `json:"call_id"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	IsError  bool   `json:"is_error"`
}

// seamClosedData is the seam_closed line: one seam finished passing. Seam is the seam's CLOSING
// notice name (`post-response-finished`, not `post-response`) so the line and the Reaction notice
// it stands beside spell the same fact the same way. Fired is never null: a pass in which nothing
// acted is a fact in its own right, and it reads as `[]`. The variant's Value is deliberately
// absent — see Encode.
type seamClosedData struct {
	Seam  string   `json:"seam"`
	Fired []string `json:"fired"`
}

// upstreamAttemptData is the upstream_attempt line: the measurement of one HTTP attempt a model
// call made against its server (ADR 0085). Every duration is whole milliseconds from the attempt's
// send — ttfb to the first body byte, ttft to the first model delta, last to the last one,
// duration to the attempt's end — and 0 where that point was never reached. endpoint is already
// redacted to scheme, host and path; output_tokens 0 means the server reported none; outcome is
// "ok", a fault class ("http_<code>", "overflow", "in_band", "transport", "idle", "stream_fault")
// or "cancelled". finish_reason is the reason the server gave for ending the reply ("stop",
// "length", "tool_calls", …) on an attempt that ended on the terminal Done, and "" on any other;
// it joined the line additively, so it sits last.
type upstreamAttemptData struct {
	Server       string `json:"server"`
	Endpoint     string `json:"endpoint"`
	Model        string `json:"model"`
	RequestID    string `json:"request_id"`
	Index        int    `json:"index"`
	TTFBMs       int64  `json:"ttfb_ms"`
	TTFTMs       int64  `json:"ttft_ms"`
	LastMs       int64  `json:"last_ms"`
	DurationMs   int64  `json:"duration_ms"`
	OutputTokens int    `json:"output_tokens"`
	Outcome      string `json:"outcome"`
	FinishReason string `json:"finish_reason"`
}

// upstreamSwitchedData is the upstream_switched line: a seat's Upstream failed over to a fallback
// server. from_server/from_model name the entry and model it was on, to_server/to_model the
// fallback it moved to, fault the fault that triggered the switch, waited_ms the grace window it
// waited first in whole milliseconds, and seat which seat moved — "session" (the session's own
// Upstream, whichever agent on it faulted) or "sub-agents" (a routed Sub-agents seat).
type upstreamSwitchedData struct {
	FromServer string `json:"from_server"`
	FromModel  string `json:"from_model"`
	ToServer   string `json:"to_server"`
	ToModel    string `json:"to_model"`
	Fault      string `json:"fault"`
	WaitedMs   int64  `json:"waited_ms"`
	Seat       string `json:"seat"`
}

// upstreamLoadingData is the upstream_loading line: a model call found its server still loading its
// model (an HTTP 503) and is waiting the load out. server is the bound entry's name, "" when the
// host names none; model is the model the call asked for.
type upstreamLoadingData struct {
	Server string `json:"server"`
	Model  string `json:"model"`
}

// questionData is the question line: a question was put to the human and is waited on. question
// is its text, choices the answers offered beside the free-text box — always an array, [] for a
// free-text question — and multi_select whether several of them may be picked. Like an approval
// line's requested phase it is written before the answer; the answer itself is the asking call's
// result.
type questionData struct {
	Question    string   `json:"question"`
	Choices     []string `json:"choices"`
	MultiSelect bool     `json:"multi_select"`
}

// choicesOrEmpty is a question's choices as the line writes them: [] rather than null for none.
func choicesOrEmpty(choices []string) []string {
	if choices == nil {
		return []string{}
	}
	return choices
}

// snapshotData is the snapshot line: the undo snapshot a mutating call waits on before it runs.
// tool_call_id is the pending call, "" where none is; phase is capturing (the capture has run past its notice grace),
// captured (it finished and succeeded) or skipped (it left out files over the bound). paths is the
// workspace-relative paths newly left out, always an array, [] on every phase but skipped;
// bound_bytes is the size over which a file is left out; took_ms is how long a captured capture ran
// in whole milliseconds, 0 on every other phase. The paths are workspace file names: untrusted text.
type snapshotData struct {
	ToolCallID string   `json:"tool_call_id"`
	Phase      string   `json:"phase"`
	Paths      []string `json:"paths"`
	BoundBytes int64    `json:"bound_bytes"`
	TookMs     int64    `json:"took_ms"`
}

// pathsOrEmpty is a snapshot line's paths as the line writes them: [] rather than null for none.
func pathsOrEmpty(paths []string) []string {
	if paths == nil {
		return []string{}
	}
	return paths
}

// mcpServerData is the mcp_server line: one MCP server's connection lifecycle (ADR 0111 decision 8).
// phase is dialling, connected, failed or disconnected; tools is the tool count on connected, cause
// the failure's text on failed and why the session ended on a lost disconnected, kept whether a
// failed reconnect left the previous connection serving, and reason — removed, denied or lost — why
// a disconnected ended the session, "" on every other phase. The composition root emits it, never the engine, so its envelope identity is
// always zero.
type mcpServerData struct {
	Server    string `json:"server"`
	Transport string `json:"transport"`
	Project   bool   `json:"project"`
	Phase     string `json:"phase"`
	Tools     int    `json:"tools"`
	Cause     string `json:"cause"`
	Kept      bool   `json:"kept"`
	Reason    string `json:"reason"`
}

// The nested mirrors. A domain struct that rides inside a variant gets its own tagged shape here
// rather than being marshalled directly, so the wire names are this package's decision and a
// domain field acquiring a json tag for some other reason can never move the contract.

// toolCall mirrors domain.ToolCall. Arguments is the model's raw argument JSON, embedded verbatim
// (ADR 0075 decision 11): what the model wrote is what a consumer reads. Malformed is null for a
// well-formed call; for one whose arguments were not a JSON object (Arguments then reads `{}`) it
// carries what went wrong and what the model sent. It joined the object additively, so it sits
// last.
type toolCall struct {
	ID        string              `json:"id"`
	Tool      string              `json:"tool"`
	Arguments json.RawMessage     `json:"arguments"`
	Malformed *malformedArguments `json:"malformed"`
}

// malformedArguments mirrors domain.MalformedArguments. Err is the parse failure's text — the
// error's Go type and chain stay in process — and Raw the argument text exactly as sent.
type malformedArguments struct {
	Err string `json:"err"`
	Raw string `json:"raw"`
}

// toolResult mirrors domain.ToolResult. Summary is the result's Tool summary as a tagged object —
// one of the *Summary mirrors below, or nil for a result that carries none, which encodes as
// `"summary":null` (ADR 0103 decision 9). It joined the object additively (ADR 0075 decision 10),
// so it sits last.
type toolResult struct {
	CallID  string `json:"call_id"`
	Content string `json:"content"`
	IsError bool   `json:"is_error"`
	Summary any    `json:"summary"`
}

// The Tool summary mirror (ADR 0103 decision 9). domain.ToolSummary is a sealed sum type, so each
// variant gets its own tagged shape here, and `kind` names the variant in snake_case ahead of its
// facts. This package owns the mirror the way internal/session owns session.EditRegion: the facts a
// variant carries are copied onto wire names this package decides, and the domain type stays
// untagged. A nil slice member encodes as null, an empty one as `[]`, so the copy is lossless.
const (
	summaryReadSpan          = "read_span"
	summaryListedEntries     = "listed_entries"
	summaryMatchedLines      = "matched_lines"
	summaryDiffStat          = "diff_stat"
	summaryChangedFiles      = "changed_files"
	summaryEditRegions       = "edit_regions"
	summarySearchHits        = "search_hits"
	summaryDelegationOutcome = "delegation_outcome"
	summaryFetchedBody       = "fetched_body"
	summaryProcessEnding     = "process_ending"
)

// readSpanSummary mirrors domain.ReadSpan: the 1-based inclusive span returned, the file's total
// lines, the locate term ("" when none was asked for) and the absolute lines it was found on.
type readSpanSummary struct {
	Kind      string `json:"kind"`
	Start     int    `json:"start"`
	End       int    `json:"end"`
	Total     int    `json:"total"`
	Locate    string `json:"locate"`
	LocatedOn []int  `json:"located_on"`
}

// listedEntriesSummary mirrors domain.ListedEntries.
type listedEntriesSummary struct {
	Kind    string `json:"kind"`
	Total   int    `json:"total"`
	Skipped int    `json:"skipped"`
}

// matchedLinesSummary mirrors domain.MatchedLines.
type matchedLinesSummary struct {
	Kind  string `json:"kind"`
	Total int    `json:"total"`
}

// diffStatSummary mirrors domain.DiffStat.
type diffStatSummary struct {
	Kind    string `json:"kind"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
}

// changedFilesSummary mirrors domain.ChangedFiles.
type changedFilesSummary struct {
	Kind      string `json:"kind"`
	Staged    int    `json:"staged"`
	Unstaged  int    `json:"unstaged"`
	Untracked int    `json:"untracked"`
}

// editRegionsSummary mirrors domain.EditRegions: every changed region of the write, in file order.
type editRegionsSummary struct {
	Kind    string       `json:"kind"`
	Regions []editRegion `json:"regions"`
}

// editRegion mirrors one domain.EditRegion.
type editRegion struct {
	BeforeStart int      `json:"before_start"`
	AfterStart  int      `json:"after_start"`
	Leading     []string `json:"leading"`
	Removed     []string `json:"removed"`
	Inserted    []string `json:"inserted"`
	Trailing    []string `json:"trailing"`
}

// searchHitsSummary mirrors domain.SearchHits.
type searchHitsSummary struct {
	Kind  string `json:"kind"`
	Count int    `json:"count"`
}

// fetchedBodySummary mirrors domain.FetchedBody: the status text the fetch's first line names and
// whether the body hit the response cap.
type fetchedBodySummary struct {
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	Truncated bool   `json:"truncated"`
}

// delegationOutcomeSummary mirrors domain.DelegationOutcome. Bound is the engine bound the run was
// stopped at as a name (delegationBoundNames), "" when none stopped it.
type delegationOutcomeSummary struct {
	Kind            string `json:"kind"`
	Bound           string `json:"bound"`
	StoppedByUser   bool   `json:"stopped_by_user"`
	HasNoReport     bool   `json:"has_no_report"`
	SteeredMessages int    `json:"steered_messages"`
	Unstarted       string `json:"unstarted"`
}

// delegationBoundNames spells each domain.DelegationBound on the wire. DelegationUnbounded is
// absent, so it — like any bound added later and not yet named here — reads as "".
var delegationBoundNames = map[domain.DelegationBound]string{
	domain.DelegationStepCap:     "step_cap",
	domain.DelegationTokenBudget: "token_budget",
	domain.DelegationTimeLimit:   "time_limit",
}

// delegationUnstartedNames spells each domain.DelegationUnstarted on the wire. DelegationRan is
// absent, so a run that started writes "" — always written, like `bound` (ADR 0075 decision 3).
var delegationUnstartedNames = map[domain.DelegationUnstarted]string{
	domain.DelegationSkipped:       "skipped",
	domain.DelegationRefused:       "refused",
	domain.DelegationCancelled:     "cancelled",
	domain.DelegationStoppedQueued: "stopped_queued",
}

// processEndingSummary mirrors domain.ProcessEnding. State is where the process stood as a name
// (processStateNames), Code the code the result's exit marker writes.
type processEndingSummary struct {
	Kind          string `json:"kind"`
	State         string `json:"state"`
	Code          int    `json:"code"`
	TimedOut      bool   `json:"timed_out"`
	DenialStopped bool   `json:"denial_stopped"`
}

// processStateNames spells each domain.ProcessState on the wire; every state has a name.
var processStateNames = map[domain.ProcessState]string{
	domain.ProcessRunning: "running",
	domain.ProcessExited:  "exited",
	domain.ProcessKilled:  "killed",
}

// approvalRequest mirrors domain.ApprovalRequest — every disclosure the gate carries, so a reader
// of the line sees exactly what an approval pane would.
type approvalRequest struct {
	Tool           string          `json:"tool"`
	Arguments      json.RawMessage `json:"arguments"`
	Reason         string          `json:"reason"`
	Remedy         string          `json:"remedy"`
	SubAgentTask   string          `json:"sub_agent_task"`
	SubAgentName   string          `json:"sub_agent_name"`
	CacheKey       string          `json:"cache_key"`
	MCPServerGrant bool            `json:"mcp_server_grant"`
	MCPServerAlias string          `json:"mcp_server_alias"`
	ResolvedPath   string          `json:"resolved_path"`
	Scope          string          `json:"scope"`
}

// userInput mirrors domain.UserInput — the message a human addressed to a running sub-agent. Its
// images are listed by name, media type and size only: an image's bytes never reach the stream.
// Recipe is the recipe launch the input carries, null for none, and RecipeInputs the launch's
// inputs already bound, null when none were; both joined the object additively, so they sit last.
type userInput struct {
	Text         string            `json:"text"`
	FileRefs     []string          `json:"file_refs"`
	SkillIDs     []string          `json:"skill_ids"`
	Images       []inputImage      `json:"images"`
	Recipe       *recipeLaunch     `json:"recipe"`
	RecipeInputs map[string]string `json:"recipe_inputs"`
}

// recipeLaunch mirrors domain.RecipeLaunch: the recipe skill's id, the text its inputs bind from,
// and whether it runs in the background.
type recipeLaunch struct {
	SkillID    string `json:"skill_id"`
	Text       string `json:"text"`
	Background bool   `json:"background"`
}

// inputImage mirrors one domain.Image of a userInput without its Data: Size is the byte count.
type inputImage struct {
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Size      int    `json:"size"`
}

// toolCallOf converts a domain.ToolCall to its wire mirror.
func toolCallOf(call domain.ToolCall) toolCall {
	return toolCall{
		ID:        call.ID,
		Tool:      call.Tool,
		Arguments: rawOrNull(call.Arguments),
		Malformed: malformedArgumentsOf(call.Malformed),
	}
}

// malformedArgumentsOf converts a malformed-call marker to its wire mirror, nil for none so the
// member encodes as null. A marker with no error writes its err as "".
func malformedArgumentsOf(marker *domain.MalformedArguments) *malformedArguments {
	if marker == nil {
		return nil
	}
	mirror := &malformedArguments{Raw: marker.Raw}
	if marker.Err != nil {
		mirror.Err = marker.Err.Error()
	}
	return mirror
}

// toolResultOf converts a domain.ToolResult to its wire mirror, its Summary included.
func toolResultOf(res domain.ToolResult) toolResult {
	return toolResult{
		CallID:  res.CallID,
		Content: res.Content,
		IsError: res.IsError,
		Summary: toolSummaryOf(res.Summary),
	}
}

// toolSummaryOf converts a domain.ToolSummary to its tagged wire mirror. A nil summary returns nil,
// which encodes as null; so does a variant this switch does not name, since the sum is sealed and
// every variant it holds today is listed.
func toolSummaryOf(summary domain.ToolSummary) any {
	switch s := summary.(type) {
	case domain.ReadSpan:
		return readSpanSummary{
			Kind: summaryReadSpan, Start: s.Start, End: s.End, Total: s.Total,
			Locate: s.Locate, LocatedOn: s.LocatedOn,
		}
	case domain.ListedEntries:
		return listedEntriesSummary{Kind: summaryListedEntries, Total: s.Total, Skipped: s.Skipped}
	case domain.MatchedLines:
		return matchedLinesSummary{Kind: summaryMatchedLines, Total: s.Total}
	case domain.DiffStat:
		return diffStatSummary{Kind: summaryDiffStat, Added: s.Added, Removed: s.Removed}
	case domain.ChangedFiles:
		return changedFilesSummary{
			Kind: summaryChangedFiles, Staged: s.Staged, Unstaged: s.Unstaged, Untracked: s.Untracked,
		}
	case domain.EditRegions:
		return editRegionsSummary{Kind: summaryEditRegions, Regions: editRegionsOf(s.Regions)}
	case domain.SearchHits:
		return searchHitsSummary{Kind: summarySearchHits, Count: s.Count}
	case domain.DelegationOutcome:
		return delegationOutcomeSummary{
			Kind: summaryDelegationOutcome, Bound: delegationBoundNames[s.Bound],
			StoppedByUser: s.IsStoppedByUser, HasNoReport: s.HasNoReport, SteeredMessages: s.SteeredMessages,
			Unstarted: delegationUnstartedNames[s.Unstarted],
		}
	case domain.FetchedBody:
		return fetchedBodySummary{Kind: summaryFetchedBody, Status: s.Status, Truncated: s.Truncated}
	case domain.ProcessEnding:
		return processEndingSummary{
			Kind: summaryProcessEnding, State: processStateNames[s.State], Code: s.ExitCode,
			TimedOut: s.TimedOut, DenialStopped: s.DenialStopped,
		}
	default:
		return nil
	}
}

// editRegionsOf converts edit regions to their wire mirrors, nil for nil so the member encodes as
// null, and an empty non-nil slice as `[]`.
func editRegionsOf(regions []domain.EditRegion) []editRegion {
	if regions == nil {
		return nil
	}
	out := make([]editRegion, 0, len(regions))
	for _, region := range regions {
		out = append(out, editRegion{
			BeforeStart: region.BeforeStart,
			AfterStart:  region.AfterStart,
			Leading:     region.Leading,
			Removed:     region.Removed,
			Inserted:    region.Inserted,
			Trailing:    region.Trailing,
		})
	}
	return out
}

// approvalRequestOf converts a domain.ApprovalRequest to its wire mirror.
func approvalRequestOf(req domain.ApprovalRequest) approvalRequest {
	return approvalRequest{
		Tool:           req.Tool,
		Arguments:      rawOrNull(req.Arguments),
		Reason:         req.Reason,
		Remedy:         req.Remedy,
		SubAgentTask:   req.SubAgentTask,
		SubAgentName:   req.SubAgentName,
		CacheKey:       req.CacheKey,
		MCPServerGrant: req.MCPServerGrant,
		MCPServerAlias: req.MCPServerAlias,
		ResolvedPath:   req.ResolvedPath,
		Scope:          req.Scope,
	}
}

// userInputOf converts a domain.UserInput to its wire mirror.
func userInputOf(in domain.UserInput) userInput {
	return userInput{
		Text:         in.Text,
		FileRefs:     in.FileRefs,
		SkillIDs:     in.SkillIDs,
		Images:       inputImagesOf(in.Images),
		Recipe:       recipeLaunchOf(in.Recipe),
		RecipeInputs: in.RecipeInputs,
	}
}

// recipeLaunchOf converts a recipe launch to its wire mirror, nil for none so the member encodes
// as null.
func recipeLaunchOf(launch *domain.RecipeLaunch) *recipeLaunch {
	if launch == nil {
		return nil
	}
	return &recipeLaunch{SkillID: launch.SkillID, Text: launch.Text, Background: launch.Background}
}

// inputImagesOf lists images by name, media type and size, nil for none — the member then encodes
// as null, as file_refs and skill_ids do.
func inputImagesOf(images []domain.Image) []inputImage {
	if len(images) == 0 {
		return nil
	}
	out := make([]inputImage, 0, len(images))
	for _, img := range images {
		out = append(out, inputImage{Name: img.Name, MediaType: img.MediaType, Size: len(img.Data)})
	}
	return out
}

// firedOrEmpty returns fired, or an empty non-nil slice when it holds nothing, so the member
// encodes as `[]` and never as null.
func firedOrEmpty(fired []string) []string {
	if fired == nil {
		return []string{}
	}
	return fired
}

// rawOrNull returns raw, or nil when it holds no bytes so the member encodes as null. It is not a
// cosmetic normalisation: encoding/json writes a nil json.RawMessage as `null`, but an EMPTY
// non-nil one contributes no bytes at all and would make the whole line unmarshalable.
func rawOrNull(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

// reasoningCutData is the reasoning_cut line: a reply the engine ended because it had only reasoned
// past the model's limit. tokens is apogee's estimate of the reasoning streamed so far, chars the
// same reasoning in bytes, and limit the limit in tokens the estimate reached.
type reasoningCutData struct {
	Tokens int `json:"tokens"`
	Chars  int `json:"chars"`
	Limit  int `json:"limit"`
}
