package tui

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
)

// eventsSource is the domain file the variant-coverage guard reads. It is parsed off disk
// rather than reflected over, because reflection can only see the variants this test already
// names — the whole point is to find the one it does not.
const eventsSource = "../domain/events.go"

// eventBaseType is the embedded marker every Event variant carries (domain/events.go).
const eventBaseType = "EventBase"

// statsFold is the observable half of foldStats: the status-line numbers it can move.
// genStarted stands in for the genStart timestamp, which is a wall clock and so cannot be
// compared against a literal.
type statsFold struct {
	ctxUsed         int
	ctxEstimate     int
	isEstimateNewer bool
	genStarted      bool
	tokPerSec       float64
}

// statsOf snapshots the stats a fold may have moved.
func statsOf(m Model) statsFold {
	return statsFold{
		ctxUsed:         m.ctxUsed,
		ctxEstimate:     m.ctxEstimate,
		isEstimateNewer: m.isEstimateNewer,
		genStarted:      !m.genStart.IsZero(),
		tokPerSec:       m.tokPerSec,
	}
}

// foldCase is one Event variant and everything foldEvent does with it on a fresh Model. A row
// that expects nothing at all (an audit record, a guard's firing outside the debug view) is
// stated as such deliberately: "this variant is inert in the view" is the documentation the
// three separate switches never carried in one place.
type foldCase struct {
	name             string
	event            domain.Event
	wantEntries      int       // transcript entries the fold appended (0 = none)
	wantPending      string    // the in-progress assistant buffer after the fold
	wantPendingDepth int       // whose buffer that is — the nesting level the tokens streamed at
	wantPhrase       string    // the activity phrase after the fold ("" = the slot is left idle)
	wantStats        statsFold // the stats after the fold (the zero value = foldStats moved nothing)
	wantBoard        string    // the in-flight thinking the board holds after the fold ("" = none)
	// wantProgressSave is progressSaveTrigger's answer for this Event: whether folding it leaves
	// the record worth re-persisting mid-Turn. It rides the variant table rather than a table of
	// its own so the coverage guard below holds the predicate to the same standard as the folds —
	// a new Event variant must state what the delegation progress save does with it, "nothing"
	// (the zero value, and the answer for all but three shapes) included.
	wantProgressSave bool
	// wantAttempts is how many records the Inspector's attempt ring holds after the fold
	// (foldAttempt) — 1 for the one variant /inspect lists as an upstream attempt, 0 for every other.
	wantAttempts int
}

// foldCases is the variant table: every domain.Event, what it does to the view, and — by way
// of TestFoldEventCoversEveryEventVariant — the assertion that there is no unanswered variant.
func foldCases() []foldCase {
	return []foldCase{
		{
			name:        "TokenEvent streams into the pending buffer and says responding",
			event:       domain.TokenEvent{Text: "hi"},
			wantPending: "hi",
			wantPhrase:  "responding",
			wantStats:   statsFold{genStarted: true}, // the generation clock starts on the first token
		},
		{
			name: "TokenEvent at Depth 1 buffers at ITS OWN depth and says a sub-agent is responding",
			// The streaming path routes by depth like every other assistant-text case: the buffer
			// records whose tokens it holds, so the live preview paints inside the delegate's run
			// and its residue can never be committed as the parent's answer (transcript.go).
			event:            domain.TokenEvent{EventBase: domain.EventBase{Depth: 1}, Text: "hi"},
			wantPending:      "hi",
			wantPendingDepth: 1,
			wantPhrase:       subAgentActivityName + " · responding",
			// No generation clock: the gauge times the conversation the human is steering, and a
			// delegate's tokens are not it (foldStats).
		},
		{
			name: "ReasoningEvent is activity plus retention — the transcript never shows reasoning",
			// The scrollback gets nothing and the phrase gets "thinking", as it always did; the
			// chunk is RETAINED, escape-stripped, in this run's in-flight record on the thinking
			// board behind the fold (thinking.go), which is what the /thinking pane reads.
			event:      domain.ReasoningEvent{Text: "hmm"},
			wantPhrase: "thinking",
			wantBoard:  "hmm",
			// The generation clock starts here as readily as on a token: reasoning is output the
			// server counts in completion_tokens, so the throughput window has to include it.
			wantStats: statsFold{genStarted: true},
		},
		{
			name: "ReasoningEvent at Depth 1 retains at its own depth and starts no generation clock",
			// The mirror of the Depth-1 TokenEvent row: a delegate's thinking is not the
			// conversation the gauge times, so foldStats leaves the clock alone (foldStats).
			event:      domain.ReasoningEvent{EventBase: domain.EventBase{Depth: 1}, Text: "hmm"},
			wantPhrase: subAgentActivityName + " · thinking",
			wantBoard:  "hmm",
		},
		{
			name:       "StreamResetEvent discards the pending buffer, the run's thinking record, and says retrying",
			event:      domain.StreamResetEvent{},
			wantPhrase: "retrying",
		},
		{
			name: "MessageEvent commits an assistant entry, ends the run's thinking record, and keeps thinking",
			// The Turn is over, so the run's in-flight record is committed to the board's history
			// and nothing is left live (thinking.go).
			event:       domain.MessageEvent{Text: "done"},
			wantEntries: 1,
			wantPhrase:  "thinking",
		},
		{
			name: "ToolCallEvent records the call and names it in the phrase",
			// A leaf tool at depth 0, and so no progress save: this Turn's own calls are saved by
			// the per-Turn snapshot that follows them, and a long leaf tool is out of scope.
			event:       domain.ToolCallEvent{Call: domain.ToolCall{ID: "1", Tool: "read_file", Arguments: []byte(`{"path":"main.go"}`)}},
			wantEntries: 1,
			wantPhrase:  "reading",
		},
		{
			name: "ToolCallEvent for sub_agent at depth 0 also fires the progress save",
			// The delegation is issued: the record is re-persisted here so a reader mid-Turn sees
			// the assistant message that delegated and the prompt it carried, instead of a
			// conversation that stops at the previous tool call (progressSaveTrigger).
			event:            domain.ToolCallEvent{Call: domain.ToolCall{ID: "s1", Tool: subAgentToolName, Arguments: []byte(`{"task":"survey the tests"}`)}},
			wantEntries:      1,
			wantPhrase:       "delegating",
			wantProgressSave: true,
		},
		{
			name: "ToolResultEvent with no call to pair appends the orphan and returns to thinking",
			// The defensive case on a fresh Model: addToolResult finds no open call, so the
			// outcome lands as a standalone block rather than being lost, and no call is left
			// open — which is exactly what foldEvent hands foldActivity.
			event:       domain.ToolResultEvent{Result: domain.ToolResult{CallID: "1", Content: "ok"}},
			wantEntries: 1,
			wantPhrase:  "thinking",
		},
		{
			name: "ToolResultEvent at Depth 1 is a running delegation's progress and fires the save",
			// Same orphan fold as the depth-0 row above — what differs is only the progress save: a
			// CHILD crossing a tool boundary is the one thing that moves a running delegation's
			// record forward, and no per-Turn snapshot is coming until the whole Turn ends.
			event:            domain.ToolResultEvent{EventBase: domain.EventBase{Depth: 1, CallID: "s1"}, Result: domain.ToolResult{CallID: "1", Content: "ok"}},
			wantEntries:      1,
			wantPhrase:       subAgentActivityName + " · thinking",
			wantProgressSave: true,
		},
		{
			name: "SubAgentPhaseEvent moves nothing on a Model with no run to move",
			// The delegation's lifecycle phase lands ON the sub_agent block its call id names, so
			// on this fresh Model — which has no such block — it appends nothing, says nothing and
			// counts nothing. It never appends an entry of its own at any time: the timing it
			// carries is a property of a block the transcript already holds.
			// No progress save either: the head's own ToolCallEvent already fired one, and under a
			// fan-out a queued child's start adds nothing the record does not already show.
			event: domain.SubAgentPhaseEvent{
				EventBase: domain.EventBase{Depth: 1, CallID: "1"},
				Phase:     domain.SubAgentStarted,
			},
		},
		{
			name: "SubAgentPhaseEvent finished moves nothing either, but fires the progress save",
			// The fold is the same as the started phase's on a Model with no run block. The save is
			// not: one delegation of a group has reached its boundary and its report is in the
			// record, while under a fan-out its siblings run on — a progress point of its own.
			event: domain.SubAgentPhaseEvent{
				EventBase: domain.EventBase{Depth: 1, CallID: "1"},
				Phase:     domain.SubAgentFinished,
				Result:    domain.ToolResult{CallID: "1", Content: "report"},
			},
			wantProgressSave: true,
		},
		{
			name: "a finished phase the human's cancel stopped fires the save too",
			// A cancel settles a running delegation with its stopped result (ADR 0088) rather than
			// rolling it back, so what it did reached the record like any other report.
			event: domain.SubAgentPhaseEvent{
				EventBase: domain.EventBase{Depth: 1, CallID: "1"},
				Phase:     domain.SubAgentFinished,
				Result:    domain.ToolResult{CallID: "1", Content: "[stopped by the user — engine summary follows]"},
			},
			wantProgressSave: true,
		},
		{
			name: "SubAgentNamedEvent moves nothing on a Model with no run to rename, but fires the save",
			// The rename lands ON the sub_agent block its call id names (item 5), so on this fresh
			// Model — which has no such block — it appends nothing, says nothing and counts nothing.
			// The save is not nothing: what a run is CALLED is part of the run rather than view
			// state (ADR 0068), so a record persisted before the rename and resumed after it would
			// paint the task's first line the session had already stopped showing.
			event: domain.SubAgentNamedEvent{
				EventBase: domain.EventBase{Depth: 1, CallID: "1"},
				Name:      "repo scout",
			},
			wantProgressSave: true,
		},
		{
			name: "ChildInterjectionEvent that landed commits the message inside the child's run",
			// The delivery report is the ONE thing the view has to show for a message the human
			// addressed to a running delegate: it becomes that child's own user block, placed in
			// its run (transcript.addUserAt). On this fresh Model there is no run to place it in,
			// so it appends — the placement itself is pinned in transcript_test.go. It moves no
			// phrase (the child's own events say what it is doing) and fires no progress save: the
			// record is re-persisted when the child next crosses a tool boundary.
			event: domain.ChildInterjectionEvent{
				EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
				Input:     domain.UserInput{Text: "check the tests too"},
				Landed:    true,
			},
			wantEntries: 1,
		},
		{
			name: "ChildInterjectionEvent that did not land is a host note",
			// The child ended before the boundary the message was waiting for. There is no run
			// left to put it in and nothing the child ever read, so the human who was shown it
			// queued is owed a note instead — one entry either way, and never silence.
			event: domain.ChildInterjectionEvent{
				EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
				Input:     domain.UserInput{Text: "check the tests too"},
			},
			wantEntries: 1,
		},
		{
			name: "ApprovalEvent decided phase is a transcript note; requested phase is nothing",
			// The engine announces one Approval twice (domain.ApprovalPhase). Only the phase that
			// carries a verdict becomes a note, so the human reads one line per gate, not two.
			event:       domain.ApprovalEvent{Phase: domain.ApprovalDecided, Request: domain.ApprovalRequest{Tool: "terminal"}, Decision: domain.ApprovalAllow},
			wantEntries: 1,
		},
		{
			name:        "ApprovalEvent requested phase is deliberately nothing",
			event:       domain.ApprovalEvent{Phase: domain.ApprovalRequested, Request: domain.ApprovalRequest{Tool: "terminal"}},
			wantEntries: 0,
		},
		{
			name: "TurnEvent is deliberately nothing",
			// A Turn boundary is not news the human asked for: the transcript already shows the
			// work the Turn did, and the activity line already says what the loop is doing — so no
			// entry, no phrase, no stats. Nor does a boundary settle a finished tool block under
			// auto-collapse, whatever its status: a tool burst runs across Turns, and the block
			// settles on the reply text that follows it instead (transcript.passBlock,
			// autocollapse_turnboundary_test.go).
			event: domain.TurnEvent{Status: domain.StatusExchangeComplete},
		},
		{
			name: "ReactionFiredEvent is inert outside the debug view and the advice board",
			// Nothing here, and deliberately: a guard's firing is engine behaviour correcting the
			// model's own failure or shaping what it sees, not user news the way a prune pass is
			// (ADR 0071, ADR 0076 D1). It is recorded in the hidden debug view
			// (transcript.addReaction, pinned in transcript_test.go), so a default fold shows no
			// entry, no phrase and no stats. The one firing shape the view DOES keep is the advise
			// kind — Action "advise" or "notice", the text the model was handed — which lands on
			// the /advice board (Model.foldAdvice, pinned in advicepane_test.go) and on nothing
			// else; this row's retry is not one and touches the board no more than the transcript.
			event: domain.ReactionFiredEvent{
				Reaction: "tool-call-repair",
				Origin:   domain.OriginEngine,
				Moment:   domain.MomentPostResponse,
				Action:   "retry",
			},
		},
		{
			name:        "ErrorEvent appends a recovered-fault notice and leaves the phrase alone",
			event:       domain.ErrorEvent{Source: "loop", Err: "recovered"},
			wantEntries: 1,
		},
		{
			name: "PruneEvent appends the host note and moves nothing else",
			// The engine dropped stale tool results: one dim note in the scrollback, at the run that
			// emitted it (transcript.addPrune, placement pinned in transcript_test.go). The gauge is
			// deliberately untouched — pruning frees window the NEXT request will show, and the fill
			// on the status line is what the last reply actually reported. No phrase, no reasoning,
			// no progress save: what it rewrites is the ENGINE's conversation, never the record.
			event:       domain.PruneEvent{Results: 3, Tokens: 1200},
			wantEntries: 1,
		},
		{
			name: "RefClippedEvent appends the host note and moves nothing else",
			// A reference entered the conversation clipped to its bound: one dim note in the
			// scrollback, at the run that emitted it (transcript.addRefClipped, placement pinned in
			// transcript_test.go), and never an error entry — the message went ahead. The gauge
			// is untouched for the same reason a prune leaves it: the fill is what the last reply
			// reported.
			event:       domain.RefClippedEvent{Ref: "@docs/big.md", Tokens: 32000, Absolute: true},
			wantEntries: 1,
		},
		{
			name: "MalformedChunksEvent appends the host note and moves nothing else",
			// A successful reply skipped undecodable stream chunks: one dim note in the scrollback,
			// at the run that emitted it (transcript.addMalformedChunks, pinned in
			// transcript_test.go), never an error entry — the reply was used as delivered. No
			// gauge, no phrase, no progress save, as a clipped reference's note.
			event:       domain.MalformedChunksEvent{Count: 2},
			wantEntries: 1,
		},
		{
			name: "UpstreamSwitchedEvent appends the fallback note and moves nothing else",
			// A seat failed over to a fallback server (ADR 0105): one host note naming both servers
			// and both models (fallbackNote, pinned in fallback_test.go), and no gauge, no phrase, no
			// progress save. Following the session seat's switch is the live eventMsg path's, not
			// this fold's (Model.followFallback), so a watcher of the journal moves nothing.
			event: domain.UpstreamSwitchedEvent{
				FromServer: "box", FromModel: "qwen", ToServer: "cloud", ToModel: "sonnet",
				Fault: "status 503", Seat: domain.UpstreamSeatSession,
			},
			wantEntries: 1,
		},
		{
			name: "UpstreamLoadingEvent appends the loading note and moves nothing else",
			// A model call is waiting out a server still loading its model: one host note in the
			// scrollback, at the run that emitted it (transcript.addUpstreamLoading), worded by the
			// event itself. No gauge, no phrase, no progress save, as a malformed-chunks note.
			event:       domain.UpstreamLoadingEvent{Server: "box", Model: "qwen"},
			wantEntries: 1,
		},
		{
			name: "SnapshotEvent appends the snapshot note and moves nothing else",
			// An undo snapshot report (a slow capture, its end, or the files it left out): one host
			// note in the scrollback, at the run that emitted it (transcript.addSnapshot, pinned in
			// transcript_test.go), worded by the event itself. No gauge, no phrase, no progress save,
			// as a loading note.
			event:       domain.SnapshotEvent{ToolCallID: "c1", Phase: domain.SnapshotCapturing, Bound: 64 << 20},
			wantEntries: 1,
		},
		{
			name: "ReasoningCutEvent appends the cut note and moves nothing else",
			// The engine ended a reply that only reasoned past the model's limit: one host note in the
			// scrollback, at the run that emitted it (transcript.addReasoningCut, pinned in
			// transcript_test.go), worded by the event itself. The thinking board and the phrase move
			// on the StreamResetEvent that follows it, not here. No gauge and no progress save.
			event:       domain.ReasoningCutEvent{Tokens: 8012, Chars: 32048, Limit: 8000},
			wantEntries: 1,
		},
		{
			name: "UsageEvent at depth 0 moves the gauge and appends no entry",
			// The top-level reading is the status line's: it lights the gauge and nothing in the
			// scrollback. A sub-agent's reading (Depth > 0) appends no entry either — it lands ON
			// the run block that is already there (transcript.applyUsage), which is a fold this
			// fresh-Model table has no run to show, so the attribution is pinned in
			// transcript_test.go and model_test.go instead.
			event:     domain.UsageEvent{PromptTokens: 1000, CompletionTokens: 200, TotalTokens: 1200},
			wantStats: statsFold{ctxUsed: 1200},
		},
		{
			name: "ContextEstimateEvent at depth 0 moves the gauge's estimate and appends no entry",
			// The engine's between-readings context estimate is the status line's, like a reading:
			// it puts the gauge on `~` and marks the estimate newer than the reading, and leaves the
			// reading itself, the scrollback, the phrase and the progress save alone. The next
			// counting reading clears the mark (TestFoldStatsEstimateYieldsToTheNextReading).
			event:     domain.ContextEstimateEvent{Tokens: 1500, Calibrated: true},
			wantStats: statsFold{ctxEstimate: 1500, isEstimateNewer: true},
		},
		{
			name: "TaskListEvent is inert in the TUI for now",
			// An agent's task list as a task_list call left it. The TUI does not fold it yet: no
			// entry, no gauge, no phrase, no progress save. The side panel's tasks section is a
			// later change to this row.
			event: domain.TaskListEvent{Items: []domain.TaskItem{{Text: "read the spec", Done: true}, {Text: "write the test"}}},
		},
		{
			name: "ContextCostEvent is inert in the TUI for now",
			// An agent's standing context cost at a Turn's end. The TUI does not fold it yet: no
			// entry, no gauge, no phrase, no progress save. The side panel's usage section is a
			// later change to this row.
			event: domain.ContextCostEvent{Cost: domain.ContextCost{
				Rows:  []domain.ContextCostRow{{Name: "prompt", Bytes: 40, Tokens: 10}},
				Bytes: 40, Tokens: 10,
			}},
		},
		{
			name: "QuestionEvent is inert in the TUI",
			// A question put to the human. The TUI's own Asker shows it in the prompt pane, so the
			// event folds nothing: no entry, no gauge, no phrase, no progress save. It is there for
			// the question-asked Reaction and for a Driver with no Asker of its own.
			event: domain.QuestionEvent{Request: domain.AskRequest{Question: "Which branch?", Choices: []string{"main", "dev"}}},
		},
		{
			name: "MCPServerEvent folds into the MCP state alone",
			// One MCP server's connection lifecycle, emitted by the composition root rather than the
			// engine. It moves the MCP fold the /mcp pane and the side panel's mcp section read
			// (TestMCPFold*) and nothing this table measures: no entry, no gauge, no phrase, no
			// progress save.
			event: domain.MCPServerEvent{Server: "files", Transport: "stdio", Phase: domain.MCPServerConnected, Tools: 7},
		},
		{
			name: "AuditEvent is inert in the TUI",
			// Nothing at all: the audit trail is observable through the EventSink for other
			// hosts (a log shipper), and the transcript deliberately renders none of it.
			event: domain.AuditEvent{Tool: "terminal", CallID: "1", Decision: "allowed"},
		},
		{
			name: "SubAgentGroupEvent records the wave and appends no entry",
			// The announced size of a top-level delegation group is the transcript's source for the
			// wave's queued count (ADR 0025, amended 2026-10-05; transcript.announceWave): it is
			// held as state the queued readout and the armed-esc hint read, and it draws no entry of
			// its own — the members' own tool-call rows are what the transcript shows. What the
			// count then reads is pinned beside the hints (TestEscStopHintNamesWhatASecondEscDoes,
			// TestInterjectQueuedReadoutNamesTheWave).
			event: domain.SubAgentGroupEvent{Size: 3, Width: 1},
		},
		{
			name: "WireEvent is inert in the transcript",
			// Nothing here, and deliberately: a raw-protocol record is not a transcript entry —
			// it says nothing about the conversation and must not disturb entry folding. The
			// Inspector holds the records in a bounded ring beside the transcript and `/inspect`
			// is what shows them, so the scrollback, the gauge and the status phrase all stay put.
			event: domain.WireEvent{Direction: domain.WireDirectionRequest, Payload: `{"model":"m"}`},
		},
		{
			name: "UpstreamAttemptEvent lands in the Inspector's attempt ring and nowhere else",
			// One HTTP attempt's measurement is not a conversation entry, so it must not disturb the
			// scrollback, the gauge, the status phrase or the progress save. The per-server stats and
			// `/inspect` are where the measurement surfaces (ADR 0085): the fold files it in the
			// Inspector's attempt ring, beside the transcript, whether or not the capture is armed.
			event:        domain.UpstreamAttemptEvent{Server: "box", Endpoint: "http://h/v1", Model: "m", Index: 0, Outcome: "ok"},
			wantAttempts: 1,
		},
		{
			name: "a WorkflowPhaseEvent for a Workflow with no block moves nothing",
			// A later phase lands ON the workflow block its Workflow's id names (workflowblock.go), so
			// on this fresh Model — which has no such block — it appends nothing. No progress save: a
			// Workflow's liveness is observation only, and each item child's own events fold (and
			// save) as a delegation's do.
			event: domain.WorkflowPhaseEvent{
				Phase: domain.WorkflowItemFinished, Workflow: "20260927-101500-ab12", Stage: "items", Item: "alpha",
				Receipt: domain.WorkflowReceipt{Status: "ok", Summary: "alpha is fine"},
			},
		},
		{
			name: "a started WorkflowPhaseEvent no fan_out call accounts for opens a workflow block",
			// A Recipe's Workflow runs before the model's first request, so no call block stands for
			// it: its started phase appends the block the rest of its phases grow in place.
			event:       domain.WorkflowPhaseEvent{Phase: domain.WorkflowStarted, Workflow: "20260927-101500-ab12", Name: "audit"},
			wantEntries: 1,
		},
		{
			name: "SeamClosedEvent is inert in the view",
			// Nothing at all, and by contract: the event is a sink's to consume (the headless
			// stream writes it only when asked, and never its Value), and its Value is the seam's
			// live working value — read-only and valid only for the duration of Emit. A view that
			// rendered it would be holding a reference the engine keeps mutating. What the human
			// sees of a seam is the ReactionFiredEvent of whatever acted there, not the pass itself.
			event: domain.SeamClosedEvent{Seam: domain.MomentPostResponse, Fired: []string{"tool-call-repair"}},
		},
	}
}

// TestUpstreamLoadingNoteIsOnScreen pins what a model call waiting out a server still loading its
// model looks like in a live frame: the event's own sentence, naming the server, as one host line —
// and "this server" where the host names none.
func TestUpstreamLoadingNoteIsOnScreen(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		server string
		want   string
	}{
		{name: "a named server", server: "box", want: "box is still loading its model (HTTP 503) — waiting up to 10m"},
		{name: "an unnamed server", want: "this server is still loading its model (HTTP 503) — waiting up to 10m"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(t)

			m = step(t, m, eventMsg{Event: domain.UpstreamLoadingEvent{Server: tc.server, Model: "qwen"}})

			if frame := plain(m.View()); !strings.Contains(frame, tc.want) {
				t.Errorf("the frame does not show %q:\n%s", tc.want, frame)
			}
		})
	}
}

// TestFoldEventCoversEveryEventVariant is the compiler-adjacent nudge the three-switch fold
// never had: it reads internal/domain/events.go with go/parser, collects every exported struct
// that embeds EventBase — the shape of an Event variant — and fails if one has no row in
// foldCases. Adding a variant without saying what the view does with it (including "nothing")
// is the failure mode this guard exists for; the reverse check catches a row left behind by a
// renamed or deleted variant.
//
// The file is parsed off disk rather than reflected over: reflection can only enumerate the
// types this test already names, which is precisely the set that cannot contain the omission.
func TestFoldEventCoversEveryEventVariant(t *testing.T) {
	t.Parallel()

	declared := declaredEventVariants(t)
	// A guard that parsed no types would pass over a domain it never looked at.
	if len(declared) == 0 {
		t.Fatalf("no Event variants were parsed out of %s; the coverage guard proved nothing", eventsSource)
	}

	covered := make(map[string]bool, len(foldCases()))
	for _, tc := range foldCases() {
		covered[reflect.TypeOf(tc.event).Name()] = true
	}
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if !covered[name] {
			t.Errorf("domain.%s is an Event variant with no row in foldCases: say what foldEvent does with it — a transcript entry, a stats change, an activity phrase, or explicitly nothing", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(covered)) {
		if !declared[name] {
			t.Errorf("foldCases has a row for domain.%s, which %s no longer declares as an Event variant", name, eventsSource)
		}
	}
}

// declaredEventVariants parses the domain's Event declarations and returns the name of every
// exported struct type that embeds EventBase.
func declaredEventVariants(t *testing.T) map[string]bool {
	t.Helper()

	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, eventsSource, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", eventsSource, err)
	}
	variants := make(map[string]bool)
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok || !ts.Name.IsExported() {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok || !embedsEventBase(st) {
				continue
			}
			variants[ts.Name.Name] = true
		}
	}
	return variants
}

// embedsEventBase reports whether a struct embeds the Event sealing marker — an unnamed field
// whose type is the bare identifier EventBase.
func embedsEventBase(st *ast.StructType) bool {
	if st.Fields == nil {
		return false
	}
	for _, f := range st.Fields.List {
		if len(f.Names) > 0 {
			continue // a named field, not an embedding
		}
		if id, ok := f.Type.(*ast.Ident); ok && id.Name == eventBaseType {
			return true
		}
	}
	return false
}

// TestFoldEventFoldsEveryVariant runs the variant table through foldEvent on a fresh Model and
// asserts all three folds at once: what the transcript recorded, what the status-line stats
// moved, and what the activity phrase became.
func TestFoldEventFoldsEveryVariant(t *testing.T) {
	t.Parallel()

	for _, tc := range foldCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := newTestModel(t)
			before := len(m.transcript.entries) // the seeded start-up box

			m = m.foldEvent(tc.event)

			if got := len(m.transcript.entries) - before; got != tc.wantEntries {
				t.Errorf("appended %d transcript entries, want %d", got, tc.wantEntries)
			}
			if got := m.transcript.pending.String(); got != tc.wantPending {
				t.Errorf("pending buffer = %q, want %q", got, tc.wantPending)
			}
			if got := m.transcript.pendingRun.depth; got != tc.wantPendingDepth {
				t.Errorf("pending buffer depth = %d, want %d", got, tc.wantPendingDepth)
			}
			if got := shownAct(m).text(""); got != tc.wantPhrase {
				t.Errorf("activity phrase = %q, want %q", got, tc.wantPhrase)
			}
			if got := statsOf(m); got != tc.wantStats {
				t.Errorf("stats = %+v, want %+v", got, tc.wantStats)
			}
			if got := liveThinking(m.thinking); got != tc.wantBoard {
				t.Errorf("in-flight thinking = %q, want %q", got, tc.wantBoard)
			}
			if got := len(m.attempts); got != tc.wantAttempts {
				t.Errorf("attempt ring holds %d records, want %d", got, tc.wantAttempts)
			}
		})
	}
}

// TestProgressSaveTriggerAnswersEveryVariant runs the same variant table through
// progressSaveTrigger, pinning the delegation progress save's cadence one row at a time: which
// Events re-persist the record mid-Turn and which leave it where the last save put it. It shares
// the table with the folds deliberately — TestFoldEventCoversEveryEventVariant then guarantees the
// predicate has an answer on record for every Event variant the domain declares, including the
// "deliberately nothing" ones.
func TestProgressSaveTriggerAnswersEveryVariant(t *testing.T) {
	t.Parallel()

	for _, tc := range foldCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := progressSaveTrigger(tc.event); got != tc.wantProgressSave {
				t.Errorf("progressSaveTrigger = %v, want %v", got, tc.wantProgressSave)
			}
		})
	}
}

// TestFoldEventPairsResultWithCallBeforeActivity pins the ordering foldEvent owns, which used
// to rest on a comment: transcript.apply pairs a result with its call, and only then may the
// activity decide the tool phase is over. Fold the result before the pairing and a call that
// is still open reads as closed, so a parallel batch would drop the tool phrase early.
func TestFoldEventPairsResultWithCallBeforeActivity(t *testing.T) {
	t.Parallel()

	t.Run("the last result of the batch ends the tool phrase", func(t *testing.T) {
		t.Parallel()

		m := newTestModel(t)
		m = m.foldEvent(domain.ToolCallEvent{Call: domain.ToolCall{ID: "1", Tool: "read_file", Arguments: []byte(`{"path":"a.go"}`)}})
		if got, want := shownAct(m).text(""), "reading"; got != want {
			t.Fatalf("phrase while the call is open = %q, want %q", got, want)
		}

		m = m.foldEvent(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "1", Content: "ok"}})
		if got, want := shownAct(m).text(""), "thinking"; got != want {
			t.Errorf("phrase after the only call was answered = %q, want %q", got, want)
		}
		if m.transcript.hasOpenToolCall() {
			t.Error("the result did not pair with its call: a call is still open")
		}
	})

	t.Run("a result while another call is open keeps the tool phrase", func(t *testing.T) {
		t.Parallel()

		m := newTestModel(t)
		m = m.foldEvent(domain.ToolCallEvent{Call: domain.ToolCall{ID: "1", Tool: "read_file", Arguments: []byte(`{"path":"a.go"}`)}})
		m = m.foldEvent(domain.ToolCallEvent{Call: domain.ToolCall{ID: "2", Tool: "read_file", Arguments: []byte(`{"path":"b.go"}`)}})

		m = m.foldEvent(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "1", Content: "ok"}})
		if got, want := shownAct(m).text(""), "reading"; got != want {
			t.Errorf("phrase with the second call still open = %q, want %q", got, want)
		}
		if !m.transcript.hasOpenToolCall() {
			t.Error("the second call was not left open by the fold")
		}
	})
}

// ----------------------------------------------------------------------------
// The main agent's cumulative accounting (foldStats)
// ----------------------------------------------------------------------------

// mainUsage is one reading the top-level agent reported: the Turn's own fill, and the running
// totals the agent stamped it with (domain.UsageEvent.Cumulative).
func mainUsage(prompt, completion, total, cumPrompt, cumCompletion, cumTotal, calls int) domain.UsageEvent {
	return domain.UsageEvent{
		PromptTokens: prompt, CompletionTokens: completion, TotalTokens: total,
		Cumulative: domain.Usage{
			Calls: calls, PromptTokens: cumPrompt, CompletionTokens: cumCompletion, TotalTokens: cumTotal,
		},
	}
}

// TestFoldStatsTracksTheMainAgentsCumulativeTotals pins the totals half of the usage fold: the
// Model holds the LATEST reading the top-level agent stamped, never a sum of the stream, so a view
// that joined late reports what one that saw every event reports. A delegate's reading is not the
// main agent's — it belongs to its own run block — and a reading from an agent that has accounted
// for nothing leaves the standing totals alone rather than blanking them.
func TestFoldStatsTracksTheMainAgentsCumulativeTotals(t *testing.T) {
	t.Parallel()

	t.Run("the newest reading replaces the previous one", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(t)

		m = m.foldEvent(mainUsage(1000, 200, 1200, 1000, 200, 1200, 1))
		m = m.foldEvent(mainUsage(2400, 300, 2700, 3400, 500, 3900, 2))

		want := domain.Usage{Calls: 2, PromptTokens: 3400, CompletionTokens: 500, TotalTokens: 3900}
		if m.usage != want {
			t.Errorf("totals = %+v, want %+v (the agent's own running sum, not a fold-side sum)", m.usage, want)
		}
	})

	t.Run("a delegate's reading is not the main agent's", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(t)

		m = m.foldEvent(mainUsage(1000, 200, 1200, 1000, 200, 1200, 1))
		child := mainUsage(500, 100, 600, 500, 100, 600, 1)
		child.Depth = 1
		m = m.foldEvent(child)

		want := domain.Usage{Calls: 1, PromptTokens: 1000, CompletionTokens: 200, TotalTokens: 1200}
		if m.usage != want {
			t.Errorf("totals = %+v, want %+v — a child counts on its own run head", m.usage, want)
		}
	})

	t.Run("a reading stamped by no accounting leaves the totals standing", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(t)

		m = m.foldEvent(mainUsage(1000, 200, 1200, 1000, 200, 1200, 1))
		m = m.foldEvent(domain.UsageEvent{PromptTokens: 900, CompletionTokens: 100, TotalTokens: 1000})

		want := domain.Usage{Calls: 1, PromptTokens: 1000, CompletionTokens: 200, TotalTokens: 1200}
		if m.usage != want {
			t.Errorf("totals = %+v, want %+v (an uncounted event blanks nothing)", m.usage, want)
		}
		if m.ctxUsed != 1000 {
			t.Errorf("ctxUsed = %d, want 1000 — the fill still follows every reading", m.ctxUsed)
		}
	})
}

// TestFoldStatsCollectsTheModelsThatAnswered pins the served-model fold: every distinct id a
// reading carries joins the session's set in the order first seen, a repeat is not added twice, a
// reading that names none adds nothing — and a delegate's reading counts, because a routed child
// (ADR 0045) is answered by a model the session was answered by, so the set is folded ahead of the
// depth guard that keeps its FILL off the gauge.
func TestFoldStatsCollectsTheModelsThatAnswered(t *testing.T) {
	t.Parallel()

	t.Run("two servers, in order first seen, once each", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(t)

		m = m.foldEvent(servedUsage("a", 0))
		m = m.foldEvent(servedUsage("b", 0))
		m = m.foldEvent(servedUsage("a", 0))
		m = m.foldEvent(servedUsage("", 0))

		if want := []string{"a", "b"}; !slices.Equal(m.servedModels, want) {
			t.Errorf("servedModels = %q, want %q — first seen first, no repeat, no blank", m.servedModels, want)
		}
	})

	t.Run("a routed delegate's id reaches the set", func(t *testing.T) {
		t.Parallel()
		m := newTestModel(t)

		m = m.foldEvent(servedUsage("main-model", 0))
		m = m.foldEvent(servedUsage("grunt-8b", 1))

		if want := []string{"main-model", "grunt-8b"}; !slices.Equal(m.servedModels, want) {
			t.Errorf("servedModels = %q, want %q — a depth-1 reading names a model this session was answered by", m.servedModels, want)
		}
		if m.usage.Calls != 1 {
			t.Errorf("main totals = %+v, want the one depth-0 call — the child's fill still counts on its own head", m.usage)
		}
	})
}

// servedUsage is a counted reading at the given depth whose reply the server stamped with the
// served id — "" for a server that named none.
func servedUsage(served string, depth int) domain.UsageEvent {
	e := mainUsage(1000, 200, 1200, 1000, 200, 1200, 1)
	e.Depth = depth
	e.ServedModel = served
	return e
}

// TestFoldStatsSkipsAMaintenanceReadingForTheGaugeAndClock pins where the two readings part
// company: a maintenance event (the compaction call) is real spend, so the totals take it, but its
// prompt describes the summarizer's own request — so the gauge must not move to it and the
// generation clock must survive it, ready to time the Turn that is still streaming.
func TestFoldStatsSkipsAMaintenanceReadingForTheGaugeAndClock(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)

	m = m.foldEvent(mainUsage(1000, 200, 1200, 1000, 200, 1200, 1))
	m = m.foldEvent(domain.TokenEvent{Text: "hi"}) // the next Turn starts streaming

	maintenance := mainUsage(8000, 400, 8400, 9000, 600, 9600, 2)
	maintenance.Maintenance = true
	m = m.foldEvent(maintenance)

	want := domain.Usage{Calls: 2, PromptTokens: 9000, CompletionTokens: 600, TotalTokens: 9600}
	if m.usage != want {
		t.Errorf("totals = %+v, want %+v — a maintenance call's tokens were really spent", m.usage, want)
	}
	if m.ctxUsed != 1200 {
		t.Errorf("ctxUsed = %d, want the last Turn's 1200 — the gauge skips a maintenance reading", m.ctxUsed)
	}
	if m.tokPerSec != 0 {
		t.Errorf("tokPerSec = %v, want 0 — a maintenance reading times nothing", m.tokPerSec)
	}
	if m.genStart.IsZero() {
		t.Error("the generation clock was cleared by a maintenance reading; the Turn is still streaming")
	}

	// The surviving clock is what the next reading times, but this test folds its events
	// microseconds apart — a window under throughputWindowFloor, which now reads as unmeasured.
	// Back-date the clock so the assertion below is about SURVIVAL, not about the floor.
	m.genStart = time.Now().Add(-time.Second)

	m = m.foldEvent(mainUsage(2000, 300, 2300, 11000, 900, 11900, 3))
	if m.ctxUsed != 2300 {
		t.Errorf("ctxUsed = %d, want 2300 — the next Turn moves the gauge normally", m.ctxUsed)
	}
	if m.tokPerSec <= 0 {
		t.Errorf("tokPerSec = %v, want > 0 — the surviving clock timed the completion", m.tokPerSec)
	}
}

// TestFoldStatsEstimateYieldsToTheNextReading pins the tool-result estimate's lifetime on the
// gauge: a depth-0 ContextEstimateEvent marks its figure newer than the standing reading; a
// delegate's estimate and a Maintenance reading leave that mark (and the fill) alone; the next
// counting depth-0 reading clears it and measures the fill.
func TestFoldStatsEstimateYieldsToTheNextReading(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m = m.foldEvent(mainUsage(1000, 200, 1200, 1000, 200, 1200, 1))

	m = m.foldEvent(domain.ContextEstimateEvent{Tokens: 2600})
	m = m.foldEvent(domain.ContextEstimateEvent{EventBase: domain.EventBase{Depth: 1, RunID: "r1"}, Tokens: 90000})

	want := statsFold{ctxUsed: 1200, ctxEstimate: 2600, isEstimateNewer: true}
	if got := statsOf(m); got != want {
		t.Fatalf("stats after the estimates = %+v, want %+v — a delegate's estimate moves nothing", got, want)
	}

	maintenance := mainUsage(8000, 400, 8400, 9000, 600, 9600, 2)
	maintenance.Maintenance = true
	m = m.foldEvent(maintenance)

	if got := statsOf(m); got != want {
		t.Errorf("stats after a maintenance reading = %+v, want %+v — it leaves the estimate standing", got, want)
	}

	m = m.foldEvent(mainUsage(2400, 300, 2700, 11400, 900, 12300, 3))

	if m.isEstimateNewer || m.ctxUsed != 2700 {
		t.Errorf("after the next reading ctxUsed, isEstimateNewer = %d, %v, want 2700, false", m.ctxUsed, m.isEstimateNewer)
	}
}

// TestApplyEstimateMovesOnlyItsRunsHead pins a delegate's tool-result estimate on its own run's head
// (transcript.applyEstimate, through the Event fold): it lands on the head of the run it names and
// no sibling's, moves neither the top-level stats nor the paint's generation, survives a
// Maintenance reading, and the run's next counting reading clears it.
func TestApplyEstimateMovesOnlyItsRunsHead(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	m.transcript.reset()
	m.transcript.addUser("survey the repo", nil)
	subAgentCall(&m.transcript, "s1", "survey", 0)
	subAgentCall(&m.transcript, "s2", "plan", 0)
	viewedRunUsage(&m, "s1", 1, 5000, 16384)
	viewedRunUsage(&m, "s2", 1, 3000, 16384)
	first, second := domain.EventBase{Depth: 1, CallID: "s1"}, domain.EventBase{Depth: 1, CallID: "s2"}
	generation := m.transcript.generation

	m = m.foldEvent(domain.ContextEstimateEvent{EventBase: first, Tokens: 9000})

	headEstimate := func(base domain.EventBase) int {
		t.Helper()
		head := m.transcript.openSubAgentHead(runOf(base))
		if head == nil {
			t.Fatalf("setup: no open head answers %+v", base)
		}
		return head.ctxEstimate
	}
	if got := headEstimate(first); got != 9000 {
		t.Errorf("s1's head estimate = %d, want 9000", got)
	}
	if got := headEstimate(second); got != 0 {
		t.Errorf("s2's head estimate = %d, want 0 — the estimate is s1's alone", got)
	}
	if got := statsOf(m); got != (statsFold{}) {
		t.Errorf("top-level stats = %+v, want none — a delegate's estimate is its run's business", got)
	}
	if m.transcript.generation != generation {
		t.Errorf("generation moved %d → %d; the estimate is outside the paint key", generation, m.transcript.generation)
	}

	maintenance := domain.UsageEvent{EventBase: first, TotalTokens: 12000, ContextWindow: 16384, Maintenance: true}
	m = m.foldEvent(maintenance)

	if got := headEstimate(first); got != 9000 {
		t.Errorf("s1's head estimate after a Maintenance reading = %d, want 9000 standing", got)
	}

	m = m.foldEvent(domain.UsageEvent{EventBase: first, TotalTokens: 9500, ContextWindow: 16384})

	if got := headEstimate(first); got != 0 {
		t.Errorf("s1's head estimate after its next reading = %d, want 0 — the reading measures the fill", got)
	}
}

// TestFoldStatsReasoningStartsTheGenerationClock pins the first half of the tok/s fix: the clock
// starts on the Turn's first OUTPUT event, and a reasoning chunk is one. The server counts
// reasoning in completion_tokens, so timing only from the first visible token divided the whole
// completion by the tail of the generation — a model that thinks for twenty seconds and then
// speaks for one read as twenty times its real speed. A delegate's reasoning still starts
// nothing: the gauge times the conversation the human is steering.
func TestFoldStatsReasoningStartsTheGenerationClock(t *testing.T) {
	t.Parallel()

	m := newTestModel(t)
	m = m.foldEvent(domain.ReasoningEvent{Text: "hmm"})
	if m.genStart.IsZero() {
		t.Error("a depth-0 ReasoningEvent left the generation clock unstarted")
	}

	child := newTestModel(t)
	child = child.foldEvent(domain.ReasoningEvent{EventBase: domain.EventBase{Depth: 1}, Text: "hmm"})
	if !child.genStart.IsZero() {
		t.Error("a delegate's ReasoningEvent started the top-level generation clock")
	}
}

// TestFoldStatsSubFloorWindowReadsUnmeasured pins the second half: a generation window shorter
// than throughputWindowFloor yields NO reading rather than a quotient. Dividing a real completion
// count by a window that is really scheduling jitter is where '1514218 tok/s' came from; the
// suffix hides itself instead. A window comfortably over the floor still reads normally.
func TestFoldStatsSubFloorWindowReadsUnmeasured(t *testing.T) {
	t.Parallel()

	usage := domain.UsageEvent{PromptTokens: 1000, CompletionTokens: 100, TotalTokens: 1100}

	m := newTestModel(t)
	m.genStart = time.Now() // a window of microseconds — below the floor
	m = m.foldEvent(usage)
	if m.tokPerSec != 0 {
		t.Errorf("tokPerSec = %v, want 0 — a sub-floor window is unmeasured, not divided", m.tokPerSec)
	}
	if s := m.throughputSuffix(); s != "" {
		t.Errorf("throughput suffix = %q, want empty — an unmeasured window shows no reading", s)
	}

	// Ten seconds, not one: a -race run can stall long enough that a one-second window drifts
	// out of a tight band, while a ten-second one absorbs it.
	m = newTestModel(t)
	m.genStart = time.Now().Add(-10 * time.Second)
	m = m.foldEvent(usage)
	if m.tokPerSec < 9 || m.tokPerSec > 11 {
		t.Errorf("tokPerSec = %v, want ~10 (100 completion tokens over ten seconds)", m.tokPerSec)
	}
	if s := m.throughputSuffix(); !strings.Contains(s, "tok/s") {
		t.Errorf("throughput suffix = %q, want a reading for a measured window", s)
	}
}

// TestFoldSubAgentNamedEventReResolvesThePlaceholder pins that the legend follows a rename. Inside
// a run view the empty box invites a message to the child BY NAME, and the legend is derived at
// paint off the head the fold updates (Model.legend), so a delegation renamed out of band
// (ADR 0068) is named as it stands now in the very next frame — the fold moves the head's name
// (transcript.addSubAgentName) and nothing stored is left addressing what the run was called a
// moment ago. The frame is asserted as well as the derivation: the painted box is what the human
// reads.
func TestFoldSubAgentNamedEventReResolvesThePlaceholder(t *testing.T) {
	t.Parallel()

	const want = "Message repo scout…  ⏎ send · ↑ recall · esc back"

	m := modelViewingChild(t, &fakeEngine{}, childRunning)
	if got := m.legend(); got == want {
		t.Fatalf("setup: the legend %q already names the run by the name it is about to be given", got)
	}

	m = m.foldEvent(domain.SubAgentNamedEvent{
		EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
		Name:      "repo scout",
	})

	if got := m.legend(); got != want {
		t.Errorf("legend = %q; want %q — the rename left the box addressing a stale name", got, want)
	}
	if got := plain(m.View()); !strings.Contains(got, want) {
		t.Errorf("the frame does not paint the renamed legend %q", want)
	}
}

// TestFoldSubAgentNamedEventLeavesABorrowedBoxAlone is the same fold under an open question: a
// pane that has borrowed the box keeps it, so a rename arriving while the human is answering must
// not put the child's invitation on the box they are typing into — the derivation answers the
// ask state without consulting the view.
func TestFoldSubAgentNamedEventLeavesABorrowedBoxAlone(t *testing.T) {
	t.Parallel()

	m := modelViewingChild(t, &fakeEngine{}, childRunning)

	m.state = stateAwaitingAsk
	m = m.foldEvent(domain.SubAgentNamedEvent{
		EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
		Name:      "repo scout",
	})

	if got, want := m.legend(), m.idleLegend(); got != want {
		t.Errorf("legend = %q; want the answering legend %q — the borrowed box is the question's", got, want)
	}
}

// compactedNotes is every fold trace the transcript holds, in list order — the entries a reader of
// the record finds by kind (entryCompacted) rather than by wording.
func compactedNotes(m Model) []entry {
	var notes []entry
	for _, e := range m.transcript.entries {
		if e.kind == entryCompacted {
			notes = append(notes, e)
		}
	}
	return notes
}

// TestFoldStatsWritesTheFoldsTraceAtEveryDepth pins where an automatic fold leaves its mark. The
// fold itself is quiet on success (agent/compact.go, autoCompact), so its one signal is the
// maintenance reading the summary call emits — and that reading is where the trace is written, at
// the depth that folded: the main agent's Exchange-opening fold lands a depth-0 note at the tail,
// and a child's Turn-boundary fold lands one INSIDE the child's own block, under the run its
// spawning call opened, so the record can answer whose context was folded and when.
func TestFoldStatsWritesTheFoldsTraceAtEveryDepth(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)

	// The main agent's own fold, outside any /compact worker.
	mainFold := mainUsage(8000, 400, 8400, 9000, 600, 9600, 2)
	mainFold.Maintenance = true
	m = m.foldEvent(mainFold)

	notes := compactedNotes(m)
	if len(notes) != 1 {
		t.Fatalf("a depth-0 maintenance reading left %d compacted notes, want 1", len(notes))
	}
	if n := notes[0]; n.depth != 0 || n.spawnCallID != "" || n.text != compactedNoteText {
		t.Errorf("the main agent's trace = %+v; want %q at depth 0 under no run", n, compactedNoteText)
	}

	// A delegation opens, and its child folds at a Turn boundary while it is still running.
	m = m.foldEvent(domain.ToolCallEvent{Call: domain.ToolCall{ID: "s1", Tool: "sub_agent",
		Arguments: []byte(`{"task":"survey the tests"}`)}})
	m = m.foldEvent(domain.SubAgentPhaseEvent{EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
		Phase: domain.SubAgentStarted})
	childFold := mainUsage(6000, 300, 6300, 7000, 500, 7500, 3)
	childFold.EventBase = domain.EventBase{Depth: 1, CallID: "s1"}
	childFold.Maintenance = true
	m = m.foldEvent(childFold)

	notes = compactedNotes(m)
	if len(notes) != 2 {
		t.Fatalf("the child's maintenance reading left %d compacted notes in total, want 2", len(notes))
	}
	if n := notes[1]; n.depth != 1 || n.spawnCallID != "s1" {
		t.Errorf("the child's trace = %+v; want depth 1 under run s1", n)
	}
	// Inside the run's block: the head's span reaches it, so a collapsed run elides it with the
	// rest of the child's work rather than showing a fold note the parent never made.
	entries := m.transcript.entries
	head := -1
	for i, e := range entries {
		if e.headsRunFor(runRef{depth: 1, spawn: "s1"}) {
			head = i
		}
	}
	if head < 0 {
		t.Fatal("the delegation's head is not in the transcript")
	}
	last := head + subAgentSpan(entries, head)
	if entries[last].kind != entryCompacted {
		t.Errorf("the child's trace is not the last entry of its run's span; the span ends on %+v", entries[last])
	}
	if !m.transcript.hasOpenToolCall() {
		t.Error("the delegation was closed by its child's fold; a trace is a note, not a result")
	}
}

// TestFoldStatsWritesNoTraceForADelegatesEngineFold pins the other exception to the reading-keyed
// rule: the engine's fold of a capped delegate's conversation (domain.UsageEvent.DelegateFold)
// emits the same Maintenance reading a Compaction does — the summary call spent real tokens and the
// totals must take it — but it replaced nothing in the child's history, so no "context compacted"
// note may be written under the run: a trace there would report a fold that never happened.
func TestFoldStatsWritesNoTraceForADelegatesEngineFold(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)

	m = m.foldEvent(domain.ToolCallEvent{Call: domain.ToolCall{ID: "s1", Tool: "sub_agent",
		Arguments: []byte(`{"task":"survey the tests"}`)}})
	m = m.foldEvent(domain.SubAgentPhaseEvent{EventBase: domain.EventBase{Depth: 1, CallID: "s1"},
		Phase: domain.SubAgentStarted})
	engineFold := mainUsage(6000, 300, 6300, 7000, 500, 7500, 3)
	engineFold.EventBase = domain.EventBase{Depth: 1, CallID: "s1"}
	engineFold.Maintenance = true
	engineFold.DelegateFold = true

	m = m.foldEvent(engineFold)

	if notes := compactedNotes(m); len(notes) != 0 {
		t.Errorf("the engine fold's reading left %d compacted notes, want none — the child's conversation was not folded: %+v", len(notes), notes)
	}
	if !m.transcript.hasOpenToolCall() {
		t.Error("the delegation was closed by its child's engine fold; a reading is not a result")
	}
}

// TestCompactCommandLeavesExactlyOneTrace pins the one exception to the reading-keyed rule: the
// /compact worker's summary call emits the same maintenance reading an automatic fold does, but
// its terminal Msg is what says whether the fold LANDED (a skip and a fault carry the same reading
// and fold nothing), so the reading's note is skipped while that worker runs and foldCompactDone
// writes the one note — under the fold's own kind, with the wording the notice always had.
func TestCompactCommandLeavesExactlyOneTrace(t *testing.T) {
	t.Parallel()
	m := newTestModelEng(t, &fakeEngine{}, testOpts)
	m.input.SetValue("/compact")
	m, _ = stepCmd(t, m, keyEnter())
	if got := m.acts.at(runRef{}).act.kind; got != actCompacting {
		t.Fatalf("top-level activity = %v after /compact, want compacting (the guard keys on it)", got)
	}

	reading := mainUsage(8000, 400, 8400, 9000, 600, 9600, 2)
	reading.Maintenance = true
	m = m.foldEvent(reading)
	if n := len(compactedNotes(m)); n != 0 {
		t.Fatalf("the /compact worker's reading left %d notes before the worker reported, want 0", n)
	}

	m = step(t, m, compactDoneMsg{})

	notes := compactedNotes(m)
	if len(notes) != 1 {
		t.Fatalf("/compact left %d compacted notes, want exactly 1", len(notes))
	}
	if got := notes[0].text; got != "context compacted" {
		t.Errorf("the note reads %q, want the wording the notice always had", got)
	}
	if got := plain(m.View()); !strings.Contains(got, "context compacted") {
		t.Errorf("the trace is not painted as the note it reads as:\n%s", got)
	}
}

// mcpConnected is one MCP server's connected Event, offering tools.
func mcpConnected(server string, tools int) domain.MCPServerEvent {
	return domain.MCPServerEvent{Server: server, Transport: "stdio", Phase: domain.MCPServerConnected, Tools: tools}
}

// mcpServerNames lists the servers the Model's MCP fold holds, in its order.
func mcpServerNames(m Model) []string {
	var names []string
	for _, row := range m.mcpServers.Rows() {
		names = append(names, row.Server)
	}
	return names
}

// TestMCPFoldSurvivesClearAndResume pins that the MCP fold is the process's, not the
// conversation's: a server dialled before /clear or an in-TUI restore is still connected after it,
// so neither session boundary drops its row.
func TestMCPFoldSurvivesClearAndResume(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		drive func(t *testing.T, m Model) Model
	}{
		{"/clear", clearSession},
		{"a /sessions restore", restoreSession},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModelEng(t, &fakeEngine{}, testOpts)
			m = step(t, m, eventMsg{Event: mcpConnected("files", 7)})

			m = tc.drive(t, m)

			rows := m.mcpServers.Rows()
			if len(rows) != 1 || rows[0].Server != "files" || rows[0].Tools != 7 ||
				rows[0].Phase != domain.MCPServerConnected {
				t.Errorf("after %s the MCP fold holds %+v, want files connected with 7 tools", tc.name, rows)
			}
		})
	}
}

// TestMCPFoldEventIsNotEngineActivity pins the regression guard of the MCP fold: an MCPServerEvent
// reaching the live eventMsg path mid-Turn is the composition root's news, so it moves the MCP fold
// and leaves the stall clock, the run state, the activity phrase and the transcript as they were,
// and schedules no progress save.
func TestMCPFoldEventIsNotEngineActivity(t *testing.T) {
	t.Parallel()
	m := runningModel(t)
	heard := time.Now().Add(-time.Minute)
	m.lastEvent = heard
	phrase := shownAct(m).text("")
	entries := len(m.transcript.entries)

	m, cmd := stepCmd(t, m, eventMsg{Event: domain.MCPServerEvent{
		Server: "files", Transport: "stdio", Phase: domain.MCPServerDialling,
	}})

	if !m.lastEvent.Equal(heard) {
		t.Errorf("the stall clock moved to %v, want it left at %v", m.lastEvent, heard)
	}
	if m.state != stateRunning {
		t.Errorf("state = %v, want running", m.state)
	}
	if got := shownAct(m).text(""); got != phrase {
		t.Errorf("activity phrase = %q, want %q", got, phrase)
	}
	if got := len(m.transcript.entries); got != entries {
		t.Errorf("transcript entries %d → %d, want none added", entries, got)
	}
	if cmd != nil {
		t.Error("the MCP Event scheduled a Cmd; want none (no progress save, no re-assert)")
	}
	if got := mcpServerNames(m); !slices.Equal(got, []string{"files"}) {
		t.Errorf("MCP fold holds %v, want [files]", got)
	}
}

// TestMCPFoldSeedsFromASnapshot pins the seed entry point: a startup snapshot folds through the
// same fold a live Event takes, in order, and a later live Event moves the seeded row.
func TestMCPFoldSeedsFromASnapshot(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	entries := len(m.transcript.entries)

	m.seedMCP([]domain.MCPServerEvent{
		mcpConnected("files", 7),
		{Server: "web", Transport: "sse", Project: true, Phase: domain.MCPServerFailed, Cause: "refused"},
	})

	rows := m.mcpServers.Rows()
	if len(rows) != 2 || rows[0].Server != "files" || rows[0].Tools != 7 ||
		rows[1].Server != "web" || !rows[1].Project || rows[1].Cause != "refused" {
		t.Fatalf("seeded fold holds %+v, want files connected (7 tools) then web failed", rows)
	}
	if !m.mcpServers.IsLive() {
		t.Error("a seeded failed server leaves the fold not live")
	}
	if got := len(m.transcript.entries); got != entries {
		t.Errorf("the seed added %d transcript entries, want none", got-entries)
	}

	m = step(t, m, eventMsg{Event: mcpConnected("web", 2)})

	if m.mcpServers.IsLive() {
		t.Errorf("after web connected the fold is still live: %+v", m.mcpServers.Rows())
	}
}

// mcpLost is files' session ending on its own, carrying cause.
func mcpLost(cause string) domain.MCPServerEvent {
	return domain.MCPServerEvent{
		Server: "files", Transport: "stdio", Phase: domain.MCPServerDisconnected,
		Reason: domain.MCPDisconnectLost, Cause: cause,
	}
}

// mcpNotesSince is the text of every note committed after the first `before` transcript entries,
// failing the test on one the record would keep: every MCP note is ephemeral.
func mcpNotesSince(t *testing.T, m Model, before int) []string {
	t.Helper()
	var notes []string
	for _, e := range m.transcript.entries[before:] {
		if e.kind != entryNote {
			continue
		}
		notes = append(notes, e.text)
		if !e.ephemeral {
			t.Errorf("note %q is not ephemeral", e.text)
		}
	}
	return notes
}

// TestMCPLostShowsInThePaneThePanelAndTheTranscript pins a lost session's three surfaces: the
// live `disconnected (lost)` Event reads `disconnected (lost)` in /mcp with its cause wrapped beneath,
// keeps the server's panel row with no tool count, and writes ONE ephemeral transcript note naming
// the server and the cause — mid-Turn, without moving the stall clock.
func TestMCPLostShowsInThePaneThePanelAndTheTranscript(t *testing.T) {
	t.Parallel()
	m := runningModel(t)
	m = step(t, m, eventMsg{Event: mcpConnected("files", 7)})
	heard := time.Now().Add(-time.Minute)
	m.lastEvent = heard
	before := len(m.transcript.entries)

	m, cmd := stepCmd(t, m, eventMsg{Event: mcpLost("server exited: exit status 1")})

	if want := []string{"mcp server files disconnected (lost): server exited: exit status 1"}; !slices.Equal(
		mcpNotesSince(t, m, before), want) {
		t.Errorf("the loss wrote notes %q, want %q", mcpNotesSince(t, m, before), want)
	}
	if !m.lastEvent.Equal(heard) || m.state != stateRunning || cmd != nil {
		t.Errorf("the loss moved the run: lastEvent %v (want %v), state %v, cmd %v", m.lastEvent, heard, m.state, cmd)
	}

	rows := m.mcpServers.Rows()
	if len(rows) != 1 || rows[0].Tools != 0 || rows[0].Cause != "server exited: exit status 1" {
		t.Fatalf("MCP fold holds %+v, want files disconnected with 0 tools and its cause", rows)
	}
	panel := panelModel(t, "[mcp: pinned]", 30, mcpConnected("files", 7), mcpLost("server exited: exit status 1"))
	section, live := panel.panelSection(domain.SidePanelMCP)
	if got := stripPanelRows(section.body); !live || !slices.Equal(got, []string{strippedFactsRow(panel, "files", "disconnected")}) {
		t.Errorf("panel mcp section live=%v rows %q; want one live row `files … disconnected`, no tool count", live, got)
	}

	want := []string{
		strings.TrimRight(fmt.Sprintf("%-6s  %-9s  %-6s  %-19s  %s",
			"server", "transport", "source", "state", "tools"), " "),
		fmt.Sprintf("%-6s  %-9s  %-6s  %-19s  %s", "files", "stdio", "global", "disconnected (lost)", "0 tools"),
		"  cause: server exited: exit status 1",
	}
	if got := mcpRowTexts(m); !slices.Equal(got, want) {
		t.Errorf("/mcp rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestMCPLostStripsEscapes pins that a lost session's untrusted server name and cause reach the
// pane, the panel and the transcript note escape-stripped, the note on one line.
func TestMCPLostStripsEscapes(t *testing.T) {
	t.Parallel()
	m := newTestModel(t)
	before := len(m.transcript.entries)
	lost := mcpLost("bad\x1b[2Jthing\x07\nexit\x1b]0;title\x07 status 1")
	lost.Server = "fi\x1b[31mles"

	m = step(t, m, eventMsg{Event: lost})

	notes := mcpNotesSince(t, m, before)
	if want := []string{"mcp server files disconnected (lost): badthing exit status 1"}; !slices.Equal(notes, want) {
		t.Errorf("the loss wrote notes %q, want %q", notes, want)
	}
	panel := panelModel(t, "[mcp: pinned]", 30, lost)
	section, _ := panel.panelSection(domain.SidePanelMCP)
	if got := stripPanelRows(section.body); !slices.Equal(got, []string{strippedFactsRow(panel, "files", "disconnected")}) {
		t.Errorf("panel mcp rows = %q, want the stripped name `files … disconnected`", got)
	}
	for _, row := range mcpRowTexts(m) {
		if strings.ContainsAny(row, "\x1b\x07") {
			t.Errorf("row %q carries an escape or control byte", row)
		}
	}
	if joined := strings.Join(mcpRowTexts(m), "\n"); !strings.Contains(joined, "  cause: badthing") {
		t.Errorf("/mcp rows lack the stripped cause:\n%s", joined)
	}
}

// strippedFactsRow is a body row as stripPanelRows reads it: the text, then the facts right-aligned
// at the content's edge ([panelFactsRow]), the blank body indent and lead trimmed.
func strippedFactsRow(m Model, text, facts string) string {
	return strings.TrimLeft(panelFactsRow(m, text, facts), " ")
}

// stripPanelRows is a panel section's painted rows as plain text, the blank body indent and lead
// ([Model.panelBodyLeadIn]) and the trailing padding trimmed.
func stripPanelRows(body []string) []string {
	rows := make([]string, 0, len(body))
	for _, row := range body {
		rows = append(rows, strings.Trim(strip(row), " "))
	}
	return rows
}

// TestMCPLostNoteOnlyForALiveLoss pins where the lost note is written: every other phase and
// disconnect reason, a startup seed and a watched journal's Event move the MCP fold alone.
func TestMCPLostNoteOnlyForALiveLoss(t *testing.T) {
	t.Parallel()
	denied := domain.MCPServerEvent{
		Server: "files", Transport: "stdio", Phase: domain.MCPServerDisconnected, Reason: domain.MCPDisconnectDenied,
	}
	removed := denied
	removed.Reason = domain.MCPDisconnectRemoved
	failed := domain.MCPServerEvent{Server: "files", Transport: "stdio", Phase: domain.MCPServerFailed, Cause: "refused"}
	tests := []struct {
		name  string
		drive func(t *testing.T, m Model) Model
	}{
		{"a live denied disconnect", func(t *testing.T, m Model) Model { return step(t, m, eventMsg{Event: denied}) }},
		{"a live removed disconnect", func(t *testing.T, m Model) Model { return step(t, m, eventMsg{Event: removed}) }},
		{"a live failed dial", func(t *testing.T, m Model) Model { return step(t, m, eventMsg{Event: failed}) }},
		{"a seeded loss", func(_ *testing.T, m Model) Model {
			m.seedMCP([]domain.MCPServerEvent{mcpLost("gone")})
			return m
		}},
		{"a watched journal's loss", func(_ *testing.T, m Model) Model { return m.foldWatchedEvent(mcpLost("gone")) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newTestModel(t)
			m = step(t, m, eventMsg{Event: mcpConnected("files", 7)})
			before := len(m.transcript.entries)

			m = tc.drive(t, m)

			if got := len(m.transcript.entries); got != before {
				t.Errorf("transcript entries %d → %d, want none added", before, got)
			}
		})
	}
}
