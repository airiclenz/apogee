package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tools"
)

// ----------------------------------------------------------------------------
// Depth-0 sub-agent fan-out (ADR 0039 — Parallel agents)
// ----------------------------------------------------------------------------
//
// These tests drive several nested Agents at once, so the call-ORDER responder the rest of the
// package uses (scriptedResponder) cannot serve them: which child reaches the Upstream first is
// exactly the thing under test. routedResponder answers by WHO is asking instead — the last user
// message in the request, which is the delegated task for a child and the human's input for the
// parent — so each agent's script is deterministic however the goroutines interleave.

// routedResponder answers each request from the queue registered for the asker, identified by the
// last user message in the request. Every agent in a fan-out therefore has its own script, and the
// scripts are consumed in that agent's own Turn order rather than in global call order.
type routedResponder struct {
	mu     sync.Mutex
	routes map[string][]turnScript
}

// turnScript is one scripted reply plus an optional gate — a hook that runs on the asking agent's
// goroutine before the reply streams, which is where a test observes or synchronises concurrency.
type turnScript struct {
	gate   func(context.Context)
	deltas []provider.Delta
}

func newRoutedResponder() *routedResponder {
	return &routedResponder{routes: map[string][]turnScript{}}
}

// route appends one scripted Turn for the agent whose last user message is asker.
func (r *routedResponder) route(asker string, gate func(context.Context), deltas []provider.Delta) *routedResponder {
	r.routes[asker] = append(r.routes[asker], turnScript{gate: gate, deltas: deltas})
	return r
}

func (r *routedResponder) Stream(ctx context.Context, req provider.Request) iter.Seq[provider.Delta] {
	asker := lastUserText(req)
	r.mu.Lock()
	queue := r.routes[asker]
	script := turnScript{deltas: []provider.Delta{{
		Kind: provider.DeltaError,
		Err:  "routedResponder: no script left for " + asker,
	}}}
	if len(queue) > 0 {
		script, r.routes[asker] = queue[0], queue[1:]
	}
	r.mu.Unlock()

	return func(yield func(provider.Delta) bool) {
		if script.gate != nil {
			script.gate(ctx)
		}
		for _, d := range script.deltas {
			if !yield(d) {
				return
			}
		}
	}
}

// lastUserText is the routing key: the most recent user message in a request. It identifies the
// agent that built the request, because a child's only user message is its delegated task and the
// parent's is the human's input.
func lastUserText(req provider.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == string(domain.RoleUser) {
			return req.Messages[i].Content
		}
	}
	return ""
}

// concurrencyProbe measures how many agents are inside their Upstream call AT ONCE. Each caller
// records its arrival, then waits for `want` arrivals so a genuinely concurrent fan-out
// rendezvouses immediately; `wait` bounds a serial run to one short pause instead of a hang.
//
// peak is the whole verdict: peak == want proves the children overlapped, peak == 1 proves they
// did not. Counting ARRIVALS would not — a serial run reaches `want` arrivals too, just never at
// the same time.
type concurrencyProbe struct {
	mu       sync.Mutex
	inFlight int
	peak     int
	arrivals int
	want     int
	wait     time.Duration
	open     chan struct{}
}

func newConcurrencyProbe(want int, wait time.Duration) *concurrencyProbe {
	return &concurrencyProbe{want: want, wait: wait, open: make(chan struct{})}
}

func (p *concurrencyProbe) enter(ctx context.Context) {
	p.mu.Lock()
	p.inFlight++
	if p.inFlight > p.peak {
		p.peak = p.inFlight
	}
	p.arrivals++
	if p.arrivals == p.want {
		close(p.open)
	}
	p.mu.Unlock()

	timer := time.NewTimer(p.wait)
	defer timer.Stop()
	select {
	case <-p.open:
	case <-ctx.Done():
	case <-timer.C:
	}

	p.mu.Lock()
	p.inFlight--
	p.mu.Unlock()
}

func (p *concurrencyProbe) peakInFlight() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.peak
}

// fanOutScript emits one assistant reply carrying a sub_agent call per (id, task) pair — the
// multi-delegation reply that triggers the fan-out.
func fanOutScript(pairs ...[2]string) []provider.Delta {
	deltas := make([]provider.Delta, 0, len(pairs)+1)
	for _, p := range pairs {
		deltas = append(deltas, provider.Delta{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{
			ID:       p[0],
			Type:     "function",
			Function: provider.FunctionCall{Name: tools.SubAgentToolName, Arguments: subAgentArgs(p[1])},
		}})
	}
	return append(deltas, provider.Delta{Kind: provider.DeltaDone, FinishReason: "tool_calls"})
}

// subAgentResults returns every sub_agent tool result the sink saw at depth 0, in emission order —
// which, because dispatch commits the group serially after the pool joins, is the order the
// results entered the parent's history.
func subAgentResults(events []domain.Event) []domain.ToolResult {
	var out []domain.ToolResult
	for _, e := range events {
		re, ok := e.(domain.ToolResultEvent)
		if !ok || re.Depth != 0 {
			continue
		}
		out = append(out, re.Result)
	}
	return out
}

// fanOutAgent builds a parent wired for a two-way delegation at the given cap, with the given
// responder, and runs it to its boundary. It returns the parent's StepResult.
func fanOutAgent(t *testing.T, sink domain.EventSink, parallelAgents int, up provider.Responder) *Agent {
	t.Helper()
	cfg := subAgentConfig(sink, domain.ModeAskBefore)
	cfg.ParallelAgents = parallelAgents
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "delegate two things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	return a
}

// TestFanOut_ChildrenOverlapAndCommitInCallOrder is the heart of the item: with a cap of 2 a reply
// carrying two sub_agent calls runs both children AT ONCE (the probe's peak proves the overlap),
// and their results still land in the parent's history in EMITTED-call order — not in completion
// order — because the pool only widens the run, never the commit.
func TestFanOut_ChildrenOverlapAndCommitInCallOrder(t *testing.T) {
	sink := &recordingSink{}
	probe := newConcurrencyProbe(2, testtime.Budget(3*time.Second))
	// The second child answers first if it can: the gate releases both at the same instant, so
	// completion order is genuinely unconstrained and only the commit phase fixes the history.
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "task one"}, [2]string{"c2", "task two"})).
		route("task one", probe.enter, contentScript("child one done")).
		route("task two", probe.enter, contentScript("child two done")).
		route("delegate two things", nil, contentScript("parent done"))

	a := fanOutAgent(t, sink, 2, up)
	res, err := a.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != domain.StatusExchangeComplete {
		t.Fatalf("parent status = %q, want the Exchange to complete", res.Status)
	}

	if peak := probe.peakInFlight(); peak != 2 {
		t.Errorf("peak children in flight = %d, want 2 (the group ran serially, not through the pool)", peak)
	}

	results := subAgentResults(sink.events)
	if len(results) != 2 {
		t.Fatalf("depth-0 tool results = %d, want 2", len(results))
	}
	if results[0].CallID != "c1" || results[1].CallID != "c2" {
		t.Errorf("results committed as %q,%q; want the emitted call order c1,c2", results[0].CallID, results[1].CallID)
	}
	if !strings.Contains(results[0].Content, "child one done") {
		t.Errorf("c1 result = %q, want child one's final message", results[0].Content)
	}
	if !strings.Contains(results[1].Content, "child two done") {
		t.Errorf("c2 result = %q, want child two's final message", results[1].Content)
	}
}

// TestFanOut_CapOneKeepsTheGroupSerial pins the floor Bypass-style: a cap below 2 must leave the
// loop exactly where it was, running the delegations one after another.
func TestFanOut_CapOneKeepsTheGroupSerial(t *testing.T) {
	sink := &recordingSink{}
	probe := newConcurrencyProbe(2, testtime.Fixed(150*time.Millisecond))
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "task one"}, [2]string{"c2", "task two"})).
		route("task one", probe.enter, contentScript("child one done")).
		route("task two", probe.enter, contentScript("child two done")).
		route("delegate two things", nil, contentScript("parent done"))

	a := fanOutAgent(t, sink, 1, up)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if peak := probe.peakInFlight(); peak != 1 {
		t.Errorf("peak children in flight = %d at cap 1, want 1 (the serial floor was widened)", peak)
	}
	results := subAgentResults(sink.events)
	if len(results) != 2 || results[0].CallID != "c1" || results[1].CallID != "c2" {
		t.Errorf("serial results = %+v, want c1 then c2", results)
	}
}

// groupEvents returns every SubAgentGroupEvent the sink saw, in emission order.
func groupEvents(events []domain.Event) []domain.SubAgentGroupEvent {
	var out []domain.SubAgentGroupEvent
	for _, e := range events {
		if ge, ok := e.(domain.SubAgentGroupEvent); ok {
			out = append(out, ge)
		}
	}
	return out
}

// firstEventIndex is the position in events of the first value of type E, or -1.
func firstEventIndex[E domain.Event](events []domain.Event) int {
	for i, e := range events {
		if _, ok := e.(E); ok {
			return i
		}
	}
	return -1
}

// TestFanOut_AnnouncesTheGroupBeforeItsFirstCall pins the group announcement (ADR 0025, amended
// 2026-10-05): a reply of two or more delegations emits ONE SubAgentGroupEvent before the first
// ToolCallEvent, at width 1 as at a pool width, its Size capped at the fan-out ceiling when rounds
// set one and the whole group when rounds is 0, its Width the width the group ran at.
func TestFanOut_AnnouncesTheGroupBeforeItsFirstCall(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name                string
		sessionCap, rounds  int
		delegations         int
		wantSize, wantWidth int
	}{
		{name: "serial group, no ceiling", sessionCap: 1, rounds: 0, delegations: 3, wantSize: 3, wantWidth: 1},
		{name: "serial group capped at the ceiling", sessionCap: 1, rounds: 2, delegations: 3, wantSize: 2, wantWidth: 1},
		{name: "pooled group, no ceiling", sessionCap: 2, rounds: 0, delegations: 3, wantSize: 3, wantWidth: 2},
		{name: "pooled group capped at the ceiling", sessionCap: 4, rounds: 2, delegations: 10, wantSize: 8, wantWidth: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := &recordingSink{}
			a := manyFanOutParent(t, sink, tc.sessionCap, tc.rounds, tc.delegations)
			if _, err := a.Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}

			groups := groupEvents(sink.events)
			if len(groups) != 1 {
				t.Fatalf("group events = %+v, want exactly one", groups)
			}
			got := groups[0]
			if got.Size != tc.wantSize || got.Width != tc.wantWidth {
				t.Errorf("group event = {Size %d, Width %d}, want {Size %d, Width %d}", got.Size, got.Width, tc.wantSize, tc.wantWidth)
			}
			groupAt := firstEventIndex[domain.SubAgentGroupEvent](sink.events)
			callAt := firstEventIndex[domain.ToolCallEvent](sink.events)
			if callAt < groupAt {
				t.Fatalf("first ToolCallEvent at %d, group event at %d; want the group announced before any call", callAt, groupAt)
			}
			first := sink.events[callAt].(domain.ToolCallEvent)
			if got.EventBase != first.EventBase {
				t.Errorf("group event base = %+v, want the parent's own stamp %+v, as its first call carries", got.EventBase, first.EventBase)
			}
		})
	}
}

// TestFanOut_AnnouncesNoGroupForALoneDelegationOrLeaves pins that no SubAgentGroupEvent is emitted
// for a reply that is no wave: a single delegation, or a reply of leaf tools alone.
func TestFanOut_AnnouncesNoGroupForALoneDelegationOrLeaves(t *testing.T) {
	t.Parallel()

	t.Run("a single delegation", func(t *testing.T) {
		t.Parallel()

		sink := &recordingSink{}
		a := manyFanOutParent(t, sink, 2, 0, 1)
		if _, err := a.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if groups := groupEvents(sink.events); len(groups) != 0 {
			t.Errorf("group events = %+v, want none for a lone delegation", groups)
		}
	})

	t.Run("a leaf-only reply", func(t *testing.T) {
		t.Parallel()

		sink := &recordingSink{}
		up := newRoutedResponder().
			route("list things", nil, toolCallScript("l1", "list_dir", `{}`)).
			route("list things", nil, contentScript("parent done"))
		cfg := subAgentConfig(sink, domain.ModeAskBefore, fakeTool{name: "list_dir", readOnly: true, result: "a b"})
		cfg.ParallelAgents = 2
		a, err := newAgent(cfg, up)
		if err != nil {
			t.Fatalf("newAgent: %v", err)
		}
		if err := a.Submit(domain.UserInput{Text: "list things"}); err != nil {
			t.Fatalf("Submit: %v", err)
		}
		if _, err := a.Run(context.Background()); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if groups := groupEvents(sink.events); len(groups) != 0 {
			t.Errorf("group events = %+v, want none for a reply of leaf tools", groups)
		}
		if firstEventIndex[domain.ToolCallEvent](sink.events) < 0 {
			t.Fatal("the leaf call never reached dispatch; the case proved nothing")
		}
	})
}

// TestFanOut_DepthOneStaysSerial pins decision 3: only the top-level agent fans out. A depth-1
// child that itself emits two delegations runs its grandchildren one at a time even though the
// cap it inherited says 4. The depth bound is raised to 2 so the grandchildren can exist at all.
func TestFanOut_DepthOneStaysSerial(t *testing.T) {
	sink := &recordingSink{}
	probe := newConcurrencyProbe(2, testtime.Fixed(150*time.Millisecond))
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "the middle task"})).
		route("the middle task", nil, fanOutScript([2]string{"g1", "leaf one"}, [2]string{"g2", "leaf two"})).
		route("leaf one", probe.enter, contentScript("leaf one done")).
		route("leaf two", probe.enter, contentScript("leaf two done")).
		route("the middle task", nil, contentScript("middle done")).
		route("delegate two things", nil, contentScript("parent done"))

	a := fanOutAgent(t, sink, 4, up)
	a.cfg.Delegation.MaxDepth = 2
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if peak := probe.peakInFlight(); peak != 1 {
		t.Errorf("peak grandchildren in flight = %d, want 1 (a depth-1 fan-out must stay serial)", peak)
	}
}

// TestFanOut_SiblingSurvivesAFailedChild pins decision 4: a child's failure becomes THAT child's
// tool result and nothing else — no sibling is cancelled, and the parent Exchange completes.
func TestFanOut_SiblingSurvivesAFailedChild(t *testing.T) {
	sink := &recordingSink{}
	probe := newConcurrencyProbe(2, testtime.Budget(3*time.Second))
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "doomed task"}, [2]string{"c2", "healthy task"})).
		route("doomed task", probe.enter, []provider.Delta{{Kind: provider.DeltaError, Err: "upstream exploded"}}).
		route("healthy task", probe.enter, contentScript("healthy child done")).
		route("delegate two things", nil, contentScript("parent done"))

	a := fanOutAgent(t, sink, 2, up)
	res, err := a.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != domain.StatusExchangeComplete {
		t.Fatalf("parent status = %q, want the Exchange to complete despite one failed child", res.Status)
	}

	results := subAgentResults(sink.events)
	if len(results) != 2 {
		t.Fatalf("depth-0 tool results = %d, want 2 (both delegations must report back)", len(results))
	}
	if !results[0].IsError {
		t.Errorf("failed child's result = %+v, want an error result", results[0])
	}
	if results[1].IsError || !strings.Contains(results[1].Content, "healthy child done") {
		t.Errorf("sibling's result = %+v, want it intact", results[1])
	}
}

// TestFanOut_CancelKeepsFinishedSiblingsAndStopsRunningOnes pins ADR 0088 D2 at N children: Esc
// reaches every in-flight child and the pool waits for all of them, but nothing is rolled back — a
// sibling that finished before the cancel keeps its report, a sibling still running is stopped as
// the human's stop would stop it, and the parent Turn is settled with both results in call order.
// The ledger books the two outcomes as the rows they are.
func TestFanOut_CancelKeepsFinishedSiblingsAndStopsRunningOnes(t *testing.T) {
	sink := newPhaseTripwireSink("c1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The second child is still in flight when the first has reported; only then does the human
	// press Esc, and its stream surfaces the cancellation the way the real provider does.
	interrupted := func(c context.Context) {
		waitFor(c, sink.done, testtime.Budget(3*time.Second))
		cancel()
		<-c.Done()
	}
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "task one"}, [2]string{"c2", "task two"})).
		route("task one", nil, contentScript("child one done")).
		route("task two", interrupted, []provider.Delta{{Kind: provider.DeltaError, Err: "context canceled"}})

	a := fanOutAgent(t, sink, 2, up)
	res, err := a.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if res.Status != domain.StatusCancelled || res.Faulted {
		t.Fatalf("parent result = %+v, want a cancel that is not a fault", res)
	}
	results := subAgentResults(sink.events)
	if len(results) != 2 {
		t.Fatalf("depth-0 tool results = %d, want 2 — the cancel keeps every delegation's result", len(results))
	}
	if results[0].IsError || !strings.Contains(results[0].Content, "child one done") {
		t.Errorf("finished sibling's result = %+v, want its report intact", results[0])
	}
	if results[1].IsError || !strings.HasPrefix(results[1].Content, stoppedResultHead) {
		t.Errorf("running sibling's result = %+v, want the non-error stopped result", results[1])
	}
	assertStoppedBracket(t, sink.events, "c2")
	var kept int
	for _, m := range a.conv.Messages() {
		if m.Role == domain.RoleTool {
			kept++
		}
	}
	if kept != 2 {
		t.Errorf("tool messages in the settled Turn = %d, want 2", kept)
	}
	rows := a.delegations.rows()
	if len(rows) != 2 || rows[0].outcome != delegationCompleted || rows[1].outcome != delegationStopped {
		t.Errorf("ledger rows = %+v, want c1 completed then c2 stopped", rows)
	}
}

// TestFanOut_ASlotDequeuedAfterTheCancelIsNeverStarted pins the pool's dequeue under a cancel (ADR
// 0088 D2): with both workers busy when the human presses Esc, the third delegation is only
// dequeued after it, so it is never started — no started phase, one finished phase carrying the not-started
// result, the not-started result committed in its place, no audit record and a
// `cancelled` ledger row — while the two running children are stopped.
func TestFanOut_ASlotDequeuedAfterTheCancelIsNeverStarted(t *testing.T) {
	sink := &recordingSink{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	probe := newConcurrencyProbe(2, testtime.Budget(3*time.Second))
	cancelling := func(c context.Context) {
		probe.enter(c)
		cancel()
		<-c.Done()
	}
	running := func(c context.Context) {
		probe.enter(c)
		<-c.Done()
	}
	cancelled := []provider.Delta{{Kind: provider.DeltaError, Err: "context canceled"}}
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript(
			[2]string{"c1", "task one"}, [2]string{"c2", "task two"}, [2]string{"c3", "task three"})).
		route("task one", cancelling, cancelled).
		route("task two", running, cancelled).
		route("task three", nil, contentScript("child three done"))

	a := fanOutAgent(t, sink, 2, up)
	res, err := a.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if res.Status != domain.StatusCancelled {
		t.Fatalf("parent status = %q, want %q", res.Status, domain.StatusCancelled)
	}
	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3", len(results))
	}
	for i := range 2 {
		if results[i].IsError || !strings.HasPrefix(results[i].Content, stoppedResultHead) {
			t.Errorf("running child %d's result = %+v, want the stopped result", i+1, results[i])
		}
	}
	if !results[2].IsError || results[2].Content != cancelledQueuedDelegationContent {
		t.Errorf("queued child's result = %+v, want the error-shaped %q", results[2], cancelledQueuedDelegationContent)
	}
	phases := phasesFor(sink.events, "c3")
	if len(phases) != 1 || phases[0].Phase != domain.SubAgentFinished ||
		phases[0].Result.Content != cancelledQueuedDelegationContent {
		t.Errorf("queued child's phases = %+v, want one finished phase carrying the not-started result", phases)
	}
	for _, ae := range auditEvents(sink.events) {
		if ae.CallID == "c3" {
			t.Errorf("the never-started child was audit-recorded (%+v); a child that never ran books no record", ae)
		}
	}
	if rows := a.delegations.rows(); len(rows) != 3 || rows[2].outcome != delegationCancelled {
		t.Errorf("ledger rows = %+v, want the third row cancelled", rows)
	}
}

// gatedTaskResponder runs gate on the asking agent's goroutine before any request whose last user
// message contains key is answered by next — the seam a pooled test holds one child at.
type gatedTaskResponder struct {
	next provider.Responder
	key  string
	gate func(context.Context)
}

func (r gatedTaskResponder) Stream(ctx context.Context, req provider.Request) iter.Seq[provider.Delta] {
	if strings.Contains(lastUserText(req), r.key) {
		r.gate(ctx)
	}
	return r.next.Stream(ctx, req)
}

// TestFanOut_CancelKeepsASiblingRetainedBeforeIt pins retention under the settle rule (ADR 0088
// D2): a sibling capped — and so retained — before the human cancels the Turn stays retained, since
// its result stands in the settled Turn and names it, and the sibling the cancel stopped is
// retained beside it under the name its call gave.
func TestFanOut_CancelKeepsASiblingRetainedBeforeIt(t *testing.T) {
	sink := &recordingSink{}
	reader := fakeTool{name: "read_thing", readOnly: true, result: "package main"}
	cfg := subAgentConfig(sink, domain.ModeAskBefore, reader)
	cfg.ParallelAgents = 2
	cfg.Delegation.MaxSteps = 2
	spawn := []provider.Delta{
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{
			ID: "c1", Type: "function",
			Function: provider.FunctionCall{Name: tools.SubAgentToolName, Arguments: subAgentNamedArgs("task one", "Alpha")},
		}},
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{
			ID: "c2", Type: "function",
			Function: provider.FunctionCall{Name: tools.SubAgentToolName, Arguments: subAgentNamedArgs("task two", "Beta")},
		}},
		{Kind: provider.DeltaDone, FinishReason: "tool_calls"},
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var a *Agent
	var alphaRetained atomic.Bool
	// Beta holds its first request until Alpha is retained, then the human presses Esc.
	holdBeta := func(c context.Context) {
		expired := testtime.Expiry(testtime.Budget(5 * time.Second))
		for !expired() {
			if _, ok := a.retained.lookup("Alpha"); ok {
				alphaRetained.Store(true)
				break
			}
			time.Sleep(testtime.Fixed(time.Millisecond))
		}
		cancel()
		<-c.Done()
	}
	up := newTaskRoutedResponder().
		route("delegate two things", spawn).
		route("task one", append(cappedChildTurns(2), foldScript(700, 40), contentScript(childClosingReport))...).
		route("task two", []provider.Delta{{Kind: provider.DeltaError, Err: "context canceled"}})

	var err error
	a, err = newAgent(cfg, gatedTaskResponder{next: up, key: "task two", gate: holdBeta})
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "delegate two things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	res, err := a.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if res.Status != domain.StatusCancelled {
		t.Fatalf("parent status = %q, want %q", res.Status, domain.StatusCancelled)
	}
	if !alphaRetained.Load() {
		t.Fatal("Alpha was never retained before the cancel; the test did not reach the leak it pins")
	}
	names := a.retained.names()
	slices.Sort(names)
	if !slices.Equal(names, []string{"Alpha", "Beta"}) {
		t.Errorf("retained names = %v after the Turn was cancelled, want Alpha (capped) and Beta (stopped)", names)
	}
}

// TestFanOut_ChildPanicRecoversWithoutKillingTheSibling pins the per-child fault boundary (ADR
// 0007) on the pooled path — the delegation's bracket (childBracket), inside each worker
// goroutine's call chain: a panic raised inside one worker's nested Agent becomes that call's error
// result, and the sibling and the parent Exchange carry on.
// TestDispatch_SerialDelegationPanicRecoversAtTheChildBoundary is its serial-path mirror.
func TestFanOut_ChildPanicRecoversWithoutKillingTheSibling(t *testing.T) {
	sink := &recordingSink{}
	probe := newConcurrencyProbe(2, testtime.Budget(3*time.Second))
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "exploding task"}, [2]string{"c2", "calm task"})).
		route("exploding task", func(c context.Context) { probe.enter(c); panic("child boom") }, nil).
		route("calm task", probe.enter, contentScript("calm child done")).
		route("delegate two things", nil, contentScript("parent done"))

	a := fanOutAgent(t, sink, 2, up)
	res, err := a.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != domain.StatusExchangeComplete {
		t.Fatalf("parent status = %q, want the Exchange to survive a child panic", res.Status)
	}

	results := subAgentResults(sink.events)
	if len(results) != 2 {
		t.Fatalf("depth-0 tool results = %d, want 2", len(results))
	}
	if !results[0].IsError || !strings.Contains(results[0].Content, "panicked") {
		t.Errorf("panicking child's result = %+v, want a recovered-panic error result", results[0])
	}
	if results[1].IsError || !strings.Contains(results[1].Content, "calm child done") {
		t.Errorf("sibling's result = %+v, want it intact", results[1])
	}
	if !hasEvent[domain.ErrorEvent](sink.events) {
		t.Error("no ErrorEvent surfaced for the recovered child panic")
	}
}

// linearSink is recordingSink with a claim attached: it appends WITHOUT a lock of its own, so
// `go test -race` fails the instant the engine lets two emitters overlap, and it counts overlaps
// explicitly so the failure reads as a broken guarantee rather than a raw race dump.
type linearSink struct {
	events   []domain.Event
	inFlight atomic.Int32
	overlaps atomic.Int32
}

func (s *linearSink) Emit(e domain.Event) {
	if s.inFlight.Add(1) != 1 {
		s.overlaps.Add(1)
	}
	s.events = append(s.events, e)
	s.inFlight.Add(-1)
}

// TestFanOut_SinkReceivesALinearStampedStream pins the EventSink guarantee: concurrent children
// emit through one serializing seam, so an unguarded host sink is still safe, and each child's
// events carry ITS spawning call-ID at depth 1 (item 3's stamp) — the identity that separates two
// braided sibling streams.
func TestFanOut_SinkReceivesALinearStampedStream(t *testing.T) {
	sink := &linearSink{}
	probe := newConcurrencyProbe(2, testtime.Budget(3*time.Second))
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "task one"}, [2]string{"c2", "task two"})).
		route("task one", probe.enter, contentScript("child one done")).
		route("task two", probe.enter, contentScript("child two done")).
		route("delegate two things", nil, contentScript("parent done"))

	a := fanOutAgent(t, sink, 2, up)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if peak := probe.peakInFlight(); peak != 2 {
		t.Fatalf("peak children in flight = %d, want 2 (nothing concurrent was exercised)", peak)
	}
	if n := sink.overlaps.Load(); n != 0 {
		t.Errorf("%d overlapping Emit calls reached the sink; the engine must serialize emission", n)
	}

	spawns := map[string]string{}
	for _, e := range sink.events {
		me, ok := e.(domain.MessageEvent)
		if !ok || me.Depth != 1 {
			continue
		}
		spawns[me.Text] = me.CallID
	}
	if spawns["child one done"] != "c1" {
		t.Errorf("child one's message carried CallID %q, want c1", spawns["child one done"])
	}
	if spawns["child two done"] != "c2" {
		t.Errorf("child two's message carried CallID %q, want c2", spawns["child two done"])
	}
}

// TestFanOut_CollidingCallIDsGetDistinctRunIDs pins the defect the run id fixes: a reply whose two
// sub_agent calls carry the SAME call id — a text-format parser numbering per Turn does this — still
// opens two runs the engine tells apart. Under an injected prefix the ids are the tree's counter in
// emitted-call order; each child's events carry its own id; and each result pairs back to its own
// head by SpawnRunID where the shared call id could not.
func TestFanOut_CollidingCallIDsGetDistinctRunIDs(t *testing.T) {
	sink := &linearSink{}
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "task one"}, [2]string{"c1", "task two"})).
		route("task one", nil, contentScript("child one done")).
		route("task two", nil, contentScript("child two done")).
		route("delegate two things", nil, contentScript("parent done"))

	a := fanOutAgent(t, sink, 2, up)
	a.runIDs = newRunIDMinter("0badc0de")
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var heads []string
	var results []domain.ToolResultEvent
	answeredBy := map[string]string{}
	for _, e := range sink.events {
		switch ev := e.(type) {
		case domain.ToolCallEvent:
			if ev.Depth == 0 && ev.Call.Tool == tools.SubAgentToolName {
				heads = append(heads, ev.SpawnRunID)
			}
		case domain.ToolResultEvent:
			if ev.Depth == 0 {
				results = append(results, ev)
			}
		case domain.MessageEvent:
			if ev.Depth == 1 {
				answeredBy[ev.Text] = ev.RunID
			}
		}
	}
	if !slices.Equal(heads, []string{"0badc0de.1", "0badc0de.2"}) {
		t.Fatalf("delegation heads carry SpawnRunIDs %v, want [0badc0de.1 0badc0de.2]", heads)
	}
	if answeredBy["child one done"] != heads[0] || answeredBy["child two done"] != heads[1] {
		t.Errorf("children's messages carry RunIDs %v, want child one on %s and child two on %s", answeredBy, heads[0], heads[1])
	}
	if len(results) != 2 {
		t.Fatalf("depth-0 tool results = %d, want 2", len(results))
	}
	for i, res := range results {
		if res.SpawnRunID != heads[i] {
			t.Errorf("result %d carries SpawnRunID %q, want its own head's %q", i, res.SpawnRunID, heads[i])
		}
	}
	if !strings.Contains(results[0].Result.Content, "child one done") || !strings.Contains(results[1].Result.Content, "child two done") {
		t.Errorf("results = %q / %q, want each child's own report in call order", results[0].Result.Content, results[1].Result.Content)
	}

	phases := map[string]int{}
	for _, ph := range subAgentPhases(sink.events) {
		phases[ph.RunID]++
	}
	if phases[heads[0]] != 2 || phases[heads[1]] != 2 {
		t.Errorf("phases per run = %v, want a started and a finished phase under each run id", phases)
	}
}

// TestPartitionDispatch_LeafToolsRunBeforeDelegations pins decision 11's ordering rule on its own:
// the split is a pure function of the reply, so the same reply orders the same way whatever the
// bound server's cap turns out to be.
func TestPartitionDispatch_LeafToolsRunBeforeDelegations(t *testing.T) {
	t.Parallel()
	calls := []domain.ToolCall{
		{ID: "s1", Tool: tools.SubAgentToolName},
		{ID: "w1", Tool: "write_file"},
		{ID: "s2", Tool: tools.SubAgentToolName},
		{ID: "r1", Tool: "read_file"},
	}
	leaves, delegations := partitionDispatch(calls, delegationOffer{})
	if len(leaves) != 2 || leaves[0].ID != "w1" || leaves[1].ID != "r1" {
		t.Errorf("leaves = %+v, want w1 then r1 in emitted order", leaves)
	}
	if len(delegations) != 2 || delegations[0].ID != "s1" || delegations[1].ID != "s2" {
		t.Errorf("delegations = %+v, want s1 then s2 in emitted order", delegations)
	}
}

// TestFanOutWidth_BoundsTheGroup pins the width rule: min(cap, group) at depth 0, and 1 —
// "serial" — for every other row.
func TestFanOutWidth_BoundsTheGroup(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		depth, cap  int
		delegations int
		want        int
	}{
		{"cap below the group size bounds it", 0, 2, 5, 2},
		{"group below the cap bounds it", 0, 4, 3, 3},
		{"cap 1 is serial", 0, 1, 4, 1},
		{"cap 0 (nothing resolved) is serial", 0, 0, 4, 1},
		{"a single delegation never pools", 0, 4, 1, 1},
		{"depth 1 is serial whatever the cap", 1, 4, 4, 1},
		{"depth 2 is serial whatever the cap", 2, 4, 4, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The latch is part of an Agent's construction (construct.go), so a hand-built one
			// gets an empty holder: nothing routed, the session cap above governs.
			a := &Agent{depth: tc.depth, parallelAgents: tc.cap, sharedHandles: sharedHandles{delegation: &delegationLatch{}}}
			if got := a.fanOutWidth(tc.delegations); got != tc.want {
				t.Errorf("fanOutWidth(%d) at depth %d cap %d = %d, want %d",
					tc.delegations, tc.depth, tc.cap, got, tc.want)
			}
		})
	}
}

// seatCalls builds one sub_agent call per named seat — "" for a call that names none — so a row
// below can state a reply's SHAPE ("one here, two there") and nothing else about it.
func seatCalls(runOn ...string) []domain.ToolCall {
	calls := make([]domain.ToolCall, 0, len(runOn))
	for i, seat := range runOn {
		args := `{"task":"scout"}`
		if seat != "" {
			args = fmt.Sprintf(`{"task":"scout","run_on":%q}`, seat)
		}
		calls = append(calls, domain.ToolCall{
			ID:        fmt.Sprintf("c%d", i),
			Tool:      tools.SubAgentToolName,
			Arguments: json.RawMessage(args),
		})
	}
	return calls
}

// TestFanOutWidth_MixedSeatsTakeTheSmallerCap pins the seat-aware width (ADR 0069): a reply the
// model SPLIT across both Delegation seats is sized by the smaller of the two servers' caps,
// because one pool runs the whole group and a wider one would overrun whichever server the children
// in flight happen to be on. A reply that is not split keeps its own seat's cap: an all-session
// reply is sized by the session server even with a target latched (ADR 0069 decision 7), and every
// other unsplit reply — no target to split onto, no `run_on` on the menu, below depth 0 — falls
// through to fanOutWidth unchanged, which is what the rows without a mixed reply are here to prove.
func TestFanOutWidth_MixedSeatsTakeTheSmallerCap(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		depth      int
		sessionCap int
		target     *DelegationTarget
		seatChoice bool
		runOn      []string
		want       int
	}{
		{
			name:       "split: the target's narrower cap bounds the whole group",
			sessionCap: 4, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: true,
			runOn: []string{"session", "sub-agents-server", "", ""}, want: 3,
		},
		{
			name:       "split: the session's narrower cap bounds it just the same",
			sessionCap: 2, target: &DelegationTarget{ParallelAgents: 5}, seatChoice: true,
			runOn: []string{"session", "sub-agents-server", "", ""}, want: 2,
		},
		{
			name:       "split: the group size still bounds the smaller cap",
			sessionCap: 5, target: &DelegationTarget{ParallelAgents: 4}, seatChoice: true,
			runOn: []string{"session", "sub-agents-server"}, want: 2,
		},
		{
			name:       "split: a smaller cap of 1 is serial",
			sessionCap: 1, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: true,
			runOn: []string{"session", "sub-agents-server", ""}, want: 1,
		},
		{
			name:       "one seat: every call routed keeps the target's cap, not the smaller one",
			sessionCap: 2, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: true,
			runOn: []string{"sub-agents-server", "sub-agents-server", "", ""}, want: 3,
		},
		{
			name:       "one seat: every call on the session seat keeps the SESSION's cap (ADR 0069 decision 7)",
			sessionCap: 2, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: true,
			runOn: []string{"session", "session", "session"}, want: 2,
		},
		{
			name:       "one seat: every call explicitly on the target seat keeps the target's cap",
			sessionCap: 2, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: true,
			runOn: []string{"sub-agents-server", "sub-agents-server", "sub-agents-server"}, want: 3,
		},
		{
			name:       "one seat: all-session with nothing latched is the session cap it always was",
			sessionCap: 2, target: nil, seatChoice: true,
			runOn: []string{"session", "session", "session"}, want: 2,
		},
		{
			name:       "one seat: all-session with seat choice disarmed runs on the target and keeps its cap",
			sessionCap: 2, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: false,
			runOn: []string{"session", "session", "session"}, want: 3,
		},
		{
			name:       "nothing latched: there is no second seat to split onto",
			sessionCap: 3, target: nil, seatChoice: true,
			runOn: []string{"session", "sub-agents-server", "", ""}, want: 3,
		},
		{
			name:       "the plain tool never reads run_on, so no reply is ever split",
			sessionCap: 2, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: false,
			runOn: []string{"session", "sub-agents-server", "", ""}, want: 3,
		},
		{
			name:       "a single delegation never pools, whatever it named",
			sessionCap: 4, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: true,
			runOn: []string{"session"}, want: 1,
		},
		{
			name:  "depth 1 is serial, split or not",
			depth: 1, sessionCap: 4, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: true,
			runOn: []string{"session", "sub-agents-server", ""}, want: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Agent{depth: tc.depth, parallelAgents: tc.sessionCap, sharedHandles: sharedHandles{delegation: &delegationLatch{}}}
			if tc.seatChoice {
				a.tools = seatChoiceRegistry(t)
			}
			a.SetDelegationTarget(tc.target)

			if got := a.fanOutWidthFor(seatCalls(tc.runOn...)); got != tc.want {
				t.Errorf("fanOutWidthFor(%v) at depth %d, session cap %d = %d, want %d",
					tc.runOn, tc.depth, tc.sessionCap, got, tc.want)
			}
		})
	}
}

// TestFanOutWidth_UnparseableSeatIsNotASplit: a call whose arguments do not parse, or which names a
// seat outside the enum, is refused by runSubAgent before it spawns — so it must not be able to make
// a group look split and shrink the pool the calls beside it actually use.
func TestFanOutWidth_UnparseableSeatIsNotASplit(t *testing.T) {
	t.Parallel()

	a := &Agent{parallelAgents: 4, sharedHandles: sharedHandles{delegation: &delegationLatch{}}, tools: seatChoiceRegistry(t)}
	a.SetDelegationTarget(&DelegationTarget{ParallelAgents: 3})

	calls := seatCalls("banana", "", "")
	calls = append(calls, domain.ToolCall{
		ID:        "c3",
		Tool:      tools.SubAgentToolName,
		Arguments: json.RawMessage(`{"task":`),
	})

	if got := a.fanOutWidthFor(calls); got != 3 {
		t.Errorf("fanOutWidthFor = %d, want the routed group's 3 — a refused call split the reply", got)
	}
}

// ----------------------------------------------------------------------------
// Routed fan-out width (ADR 0045 §5 — the receiving server's cap)
// ----------------------------------------------------------------------------
//
// A routed delegation spends the SUB-AGENT server's slots, so that server's cap is the one that
// bounds the group. These tests pin the choice (which cap governs), the behaviour it buys (a
// session server pinned to serial still fans out three-wide onto a three-slot grunt box), the
// second reader that follows for free (the hook view a delegation-synthesizing Mechanism batches by), and the
// once-per-reply snapshot that keeps a group at one width while the target moves under it.

// TestDelegationCapPicksTheGoverningServer is the resolution rule alone: routed ⇒ the target's
// cap, unrouted ⇒ the session server's live cap, and the depth-0 eligibility rule ahead of both.
func TestDelegationCapPicksTheGoverningServer(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		depth      int
		sessionCap int
		target     *DelegationTarget
		want       int
	}{
		{"nothing latched: the session server's cap governs", 0, 3, nil, 3},
		{"routed: the target's cap governs", 0, 1, &DelegationTarget{ParallelAgents: 3}, 3},
		{"routed narrow: the target REPLACES a wider session cap", 0, 4, &DelegationTarget{ParallelAgents: 1}, 1},
		{"routed with nothing resolved: the serial floor, not the session's 4", 0, 4, &DelegationTarget{}, 1},
		{"depth 1 is serial whatever is latched", 1, 4, &DelegationTarget{ParallelAgents: 3}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &Agent{depth: tc.depth, parallelAgents: tc.sessionCap, sharedHandles: sharedHandles{delegation: &delegationLatch{}}}
			a.SetDelegationTarget(tc.target)
			if got := a.delegationWidth(); got != tc.want {
				t.Errorf("delegationWidth() = %d, want %d", got, tc.want)
			}
		})
	}
}

// gruntEndpoint is the Sub-agent server address these tests route to. Nothing listens there: a
// routed child dials a client of its own (ADR 0045, subagent.go) rather than borrowing the parent's
// responder, and that dial crosses the parent's Dialer — so routeToGrunt installs a fake one that
// answers the address with an in-process gruntResponder, and the children are observed there.
const gruntEndpoint = "http://grunt.local:1111"

// gruntResponder is the Sub-agent server's stand-in: it answers every child with one canned reply,
// after gate has run on the asking child's goroutine — which is where these tests measure
// concurrency, exactly as routedResponder's gate does for an unrouted child.
type gruntResponder struct {
	gate  func(context.Context)
	reply string
}

func (g gruntResponder) Stream(ctx context.Context, _ provider.Request) iter.Seq[provider.Delta] {
	return func(yield func(provider.Delta) bool) {
		if g.gate != nil {
			g.gate(ctx)
		}
		for _, d := range contentScript(g.reply) {
			if !yield(d) {
				return
			}
		}
	}
}

// routeToGrunt points a's routed spawns at the grunt server: every dial a's children make through
// the Dialer is answered by grunt, and the target latched carries the given fan-out width.
func routeToGrunt(a *Agent, grunt gruntResponder, parallelAgents int) {
	a.dial = dialerTo(grunt).dial
	a.SetDelegationTarget(gruntTarget(gruntEndpoint, parallelAgents))
}

// gruntTarget is a usable Delegation target pointing at endpoint with the given fan-out width.
func gruntTarget(endpoint string, parallelAgents int) *DelegationTarget {
	return &DelegationTarget{
		Dial:           domain.Dial{Endpoint: endpoint},
		Model:          "cheap-4b",
		ContextWindow:  32768,
		ParallelAgents: parallelAgents,
	}
}

// threeWayFanOutParent builds a parent whose reply delegates three tasks, at the given SESSION
// cap, and gates each unrouted child on gate. It returns the agent, submitted and ready to Run.
func threeWayFanOutParent(t *testing.T, sink domain.EventSink, sessionCap int, gate func(context.Context)) *Agent {
	t.Helper()
	return threeWayFanOutParentSeamed(t, sink, sessionCap, gate, nil)
}

// threeWayFanOutParentSeamed is threeWayFanOutParent with the host's Config.InterjectionPending
// seam wired to pending; nil leaves the seam absent, exactly as every fixture before it existed.
func threeWayFanOutParentSeamed(
	t *testing.T,
	sink domain.EventSink,
	sessionCap int,
	gate func(context.Context),
	pending func() bool,
) *Agent {
	t.Helper()
	up := newRoutedResponder().
		route("delegate three things", nil, fanOutScript(
			[2]string{"c1", "task one"}, [2]string{"c2", "task two"}, [2]string{"c3", "task three"})).
		route("task one", gate, contentScript("child one done")).
		route("task two", gate, contentScript("child two done")).
		route("task three", gate, contentScript("child three done")).
		route("delegate three things", nil, contentScript("parent done"))

	cfg := subAgentConfig(sink, domain.ModeAskBefore)
	cfg.ParallelAgents = sessionCap
	cfg.InterjectionPending = pending
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "delegate three things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	return a
}

// TestFanOut_RoutedWidthComesFromTheTargetCap is the item's core acceptance, and the contrast is
// the whole point: the SESSION server is pinned to 1, which TestFanOut_CapOneKeepsTheGroupSerial
// proves is serial with nothing latched — yet a three-slot Sub-agent server runs all three
// children at once, because the slots being spent are its own (ADR 0045 §5).
func TestFanOut_RoutedWidthComesFromTheTargetCap(t *testing.T) {
	sink := &recordingSink{}
	probe := newConcurrencyProbe(3, testtime.Budget(3*time.Second))

	a := threeWayFanOutParent(t, sink, 1 /* the session server is serial */, nil)
	routeToGrunt(a, gruntResponder{gate: probe.enter, reply: "grunt child done"}, 3)

	res, err := a.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != domain.StatusExchangeComplete {
		t.Fatalf("parent status = %q, want the Exchange to complete", res.Status)
	}

	if peak := probe.peakInFlight(); peak != 3 {
		t.Errorf("peak children in flight = %d, want 3 (the session server's cap of 1 governed a routed group)", peak)
	}
	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3", len(results))
	}
	if results[0].CallID != "c1" || results[1].CallID != "c2" || results[2].CallID != "c3" {
		t.Errorf("results committed as %q,%q,%q; want the emitted call order c1,c2,c3",
			results[0].CallID, results[1].CallID, results[2].CallID)
	}
	for i, r := range results {
		if !strings.Contains(r.Content, "grunt child done") {
			t.Errorf("result %d = %q, want the Sub-agent server's reply (the child ran on the parent's Upstream)", i, r.Content)
		}
	}
}

// TestFanOut_LatchClearedMidGroupKeepsTheGroupWidth pins the once-per-reply snapshot: the width is
// resolved before the first child spawns and travels as an argument, so a target cleared while the
// group is in flight cannot narrow the running pool. The children AFTER the clear spawn unrouted
// and answer on the parent's own Upstream — which is exactly why the probe is shared by both
// servers: where each child lands is a race, that all three ran AT ONCE is not.
func TestFanOut_LatchClearedMidGroupKeepsTheGroupWidth(t *testing.T) {
	sink := &recordingSink{}
	probe := newConcurrencyProbe(3, testtime.Budget(3*time.Second))

	var parent atomic.Pointer[Agent]
	var once sync.Once
	// The first routed child to reach the Sub-agent server drops the target — a beat observing the
	// grunt box gone, landing squarely mid-group — and only then joins the rendezvous.
	grunt := gruntResponder{gate: func(ctx context.Context) {
		once.Do(func() {
			if p := parent.Load(); p != nil {
				p.SetDelegationTarget(nil)
			}
		})
		probe.enter(ctx)
	}, reply: "grunt child done"}

	a := threeWayFanOutParent(t, sink, 1 /* falling back to this would be serial */, probe.enter)
	parent.Store(a)
	routeToGrunt(a, grunt, 3)

	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if peak := probe.peakInFlight(); peak != 3 {
		t.Errorf("peak children in flight = %d, want 3 (the group re-read the latch and narrowed mid-flight)", peak)
	}
	if results := subAgentResults(sink.events); len(results) != 3 {
		t.Errorf("depth-0 tool results = %d, want 3", len(results))
	}
	if a.delegationTarget() != nil {
		t.Error("target still latched after the mid-group clear")
	}
}

// TestRoutedWidthReachesTheHookView pins the second reader (ADR 0039's one width everywhere): the
// width stamped onto the hook-facing view is the ROUTED one, so a delegation-synthesizing
// Mechanism's min(cap, remaining) batch follows the Sub-agent server's cap with no rule of its own — and falls
// back to the session server's the moment the target is gone.
func TestRoutedWidthReachesTheHookView(t *testing.T) {
	t.Parallel()

	cfg := subAgentConfig(&recordingSink{}, domain.ModeAskBefore)
	cfg.ParallelAgents = 1
	a, err := newAgent(cfg, scriptedResponder(t))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	a.SetDelegationTarget(gruntTarget("http://grunt.local:1111", 3))
	req, _ := a.buildRequest(0)
	if got := req.View().ParallelAgents(); got != 3 {
		t.Errorf("routed request view width = %d, want the target's 3", got)
	}
	if got := a.loopView(0).ParallelAgents(); got != 3 {
		t.Errorf("routed tool-stage view width = %d, want the target's 3", got)
	}

	a.SetDelegationTarget(nil)
	req, _ = a.buildRequest(0)
	if got := req.View().ParallelAgents(); got != 1 {
		t.Errorf("unrouted request view width = %d, want the session server's 1", got)
	}
}

// ----------------------------------------------------------------------------
// A pending queued message pre-empts the delegations not yet started
// ----------------------------------------------------------------------------
//
// The host answers Config.InterjectionPending; the pool reads it once per slot at dequeue and the
// width-1 loop once per delegation before it resolves (preemptDelegation). Nothing here drains a
// message: the tests flip a flag and read what the group committed.

// phasesFor returns the lifecycle phases the sink saw for one delegation, in emission order.
func phasesFor(events []domain.Event, callID string) []domain.SubAgentPhaseEvent {
	var out []domain.SubAgentPhaseEvent
	for _, pe := range subAgentPhases(events) {
		if pe.CallID == callID {
			out = append(out, pe)
		}
	}
	return out
}

// assertSkippedDelegation pins the whole account of a pre-empted delegation: its committed
// result is the exact skip content as an error, its bracket is ONE finished phase carrying that
// result and no started phase, and no audit record was booked for a child that never ran.
func assertSkippedDelegation(t *testing.T, events []domain.Event, result domain.ToolResult) {
	t.Helper()
	if !result.IsError || result.Content != skippedDelegationContent {
		t.Errorf("%s result = %+v, want the exact skip content as an error result", result.CallID, result)
	}
	phases := phasesFor(events, result.CallID)
	if len(phases) != 1 || phases[0].Phase != domain.SubAgentFinished {
		t.Fatalf("%s phases = %+v, want exactly one finished phase and no started one", result.CallID, phases)
	}
	if phases[0].Result.Content != skippedDelegationContent {
		t.Errorf("%s finished phase = %+v, want the skip result", result.CallID, phases[0])
	}
	for _, ae := range auditEvents(events) {
		if ae.CallID == result.CallID {
			t.Errorf("%s was audit-recorded (%+v); a child that never ran books no record", result.CallID, ae)
		}
	}
}

// TestFanOut_PendingInterjectionSkipsTheQueuedChildren is the item's core: under a cap of 2 a
// three-way group has one child waiting for a worker; the message arrives while the first two run,
// so the third is never started — it commits the skip result in call order, with a finished phase
// alone — while both running children finish and commit their real results, and the Turn completes.
func TestFanOut_PendingInterjectionSkipsTheQueuedChildren(t *testing.T) {
	sink := &recordingSink{}
	var pending atomic.Bool
	arrived := make(chan struct{}, 3)
	release := make(chan struct{})
	// The gate holds the two running children until the test has staged the message, so the
	// third slot can only be dequeued once the seam already answers true.
	gate := func(ctx context.Context) {
		arrived <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	go func() {
		for i := 0; i < 2; i++ {
			<-arrived
		}
		pending.Store(true)
		close(release)
	}()

	a := threeWayFanOutParentSeamed(t, sink, 2, gate, pending.Load)
	res, err := a.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != domain.StatusExchangeComplete {
		t.Fatalf("parent status = %q, want the Exchange to complete", res.Status)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3 (the skipped slot still commits)", len(results))
	}
	if results[0].CallID != "c1" || results[1].CallID != "c2" || results[2].CallID != "c3" {
		t.Errorf("results committed as %q,%q,%q; want the emitted call order c1,c2,c3",
			results[0].CallID, results[1].CallID, results[2].CallID)
	}
	if results[0].IsError || !strings.Contains(results[0].Content, "child one done") {
		t.Errorf("c1 result = %+v, want the running child's real result", results[0])
	}
	if results[1].IsError || !strings.Contains(results[1].Content, "child two done") {
		t.Errorf("c2 result = %+v, want the running child's real result", results[1])
	}
	assertSkippedDelegation(t, sink.events, results[2])
	for _, id := range []string{"c1", "c2"} {
		if phases := phasesFor(sink.events, id); len(phases) != 2 || phases[0].Phase != domain.SubAgentStarted {
			t.Errorf("%s phases = %+v, want a started/finished pair for a child that ran", id, phases)
		}
	}
}

// TestFanOut_PendingInterjectionNeverTouchesARunningChild pins the boundary of the rule: the seam
// flips only after every slot has been dequeued and started, so every child runs to its real
// result — a message never cancels a child, it only pre-empts one that has not begun.
func TestFanOut_PendingInterjectionNeverTouchesARunningChild(t *testing.T) {
	sink := &recordingSink{}
	var pending atomic.Bool
	probe := newConcurrencyProbe(3, testtime.Budget(3*time.Second))
	// enter rendezvouses all three children, so by the time any of them flips the seam all three
	// slots have been dequeued and checked.
	gate := func(ctx context.Context) {
		probe.enter(ctx)
		pending.Store(true)
	}

	a := threeWayFanOutParentSeamed(t, sink, 3, gate, pending.Load)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if peak := probe.peakInFlight(); peak != 3 {
		t.Fatalf("peak children in flight = %d, want 3 (the fixture must start all three before the flip)", peak)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3", len(results))
	}
	for i, want := range []string{"child one done", "child two done", "child three done"} {
		if results[i].IsError || !strings.Contains(results[i].Content, want) {
			t.Errorf("%s result = %+v, want the real result %q (a running child was pre-empted)", results[i].CallID, results[i], want)
		}
	}
}

// TestFanOut_NilSeamRunsEverySlot pins the default: a Config without the delegate never pre-empts,
// so a three-way group under a cap of 2 runs and commits all three children exactly as it did
// before the seam existed.
func TestFanOut_NilSeamRunsEverySlot(t *testing.T) {
	sink := &recordingSink{}
	a := threeWayFanOutParent(t, sink, 2, nil)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3", len(results))
	}
	for i, want := range []string{"child one done", "child two done", "child three done"} {
		if results[i].IsError || !strings.Contains(results[i].Content, want) {
			t.Errorf("%s result = %+v, want the real result %q", results[i].CallID, results[i], want)
		}
		if phases := phasesFor(sink.events, results[i].CallID); len(phases) != 2 {
			t.Errorf("%s phases = %+v, want a started/finished pair", results[i].CallID, phases)
		}
	}
}

// TestDispatchSerially_PendingInterjectionSkipsTheNextDelegation covers the width-1 loop, which a
// cap of 1 keeps every group on: the message arrives while the first child runs, the second is
// skipped with the same result and phase the pool gives, and a leaf tool the parent asks for next —
// with the seam still true — runs regardless: only delegations are ever pre-empted.
func TestDispatchSerially_PendingInterjectionSkipsTheNextDelegation(t *testing.T) {
	sink := &recordingSink{}
	var pending atomic.Bool
	looked := 0
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "task one"}, [2]string{"c2", "task two"})).
		route("task one", func(context.Context) { pending.Store(true) }, contentScript("child one done")).
		route("task two", nil, contentScript("child two done")).
		route("delegate two things", nil, toolCallScript("t1", "look", `{}`)).
		route("delegate two things", nil, contentScript("parent done"))

	cfg := subAgentConfig(sink, domain.ModeAskBefore, fakeTool{name: "look", readOnly: true, ran: &looked, result: "looked"})
	cfg.ParallelAgents = 1
	cfg.InterjectionPending = pending.Load
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "delegate two things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	res, err := a.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != domain.StatusExchangeComplete {
		t.Fatalf("parent status = %q, want the Exchange to complete", res.Status)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3 (two delegations, then the leaf)", len(results))
	}
	if results[0].CallID != "c1" || results[0].IsError || !strings.Contains(results[0].Content, "child one done") {
		t.Errorf("c1 result = %+v, want the running child's real result", results[0])
	}
	if results[1].CallID != "c2" {
		t.Fatalf("second result = %+v, want c2", results[1])
	}
	assertSkippedDelegation(t, sink.events, results[1])
	if looked != 1 || results[2].CallID != "t1" || results[2].IsError {
		t.Errorf("leaf ran %d times, result %+v; want it to run once with the seam still true", looked, results[2])
	}
}

// ledgerRow is the part of a delegate-ledger row the pre-emption tests pin: its spawn index, the
// call it answered, how it ended and the cause it quotes.
type ledgerRow struct {
	spawnIndex int
	callID     string
	outcome    delegationOutcome
	cause      string
}

// assertLedgerRows fails unless a's delegate ledger holds exactly want, in spawn order.
func assertLedgerRows(t *testing.T, a *Agent, want []ledgerRow) {
	t.Helper()
	rows := a.delegations.rows()
	got := make([]ledgerRow, 0, len(rows))
	for _, r := range rows {
		got = append(got, ledgerRow{spawnIndex: r.spawnIndex, callID: r.callID, outcome: r.outcome, cause: r.cause})
	}
	if !slices.Equal(got, want) {
		t.Errorf("ledger rows = %+v, want %+v", got, want)
	}
}

// TestFanOut_PreemptedDelegationBooksASkippedLedgerRow pins the pooled half of the skipped row:
// under a cap of 2 the third delegation of a group is pre-empted at the dequeue, and it books a
// `skipped` row, with no cause, at the index its group reserved for it — so a delegation the
// coordinator issues after the skip, in the same Exchange, numbers on at 4 with no gap.
func TestFanOut_PreemptedDelegationBooksASkippedLedgerRow(t *testing.T) {
	sink := &recordingSink{}
	var pending atomic.Bool
	arrived := make(chan struct{}, 3)
	release := make(chan struct{})
	// The gate holds the two running children until the message is staged, so the third slot is
	// dequeued with the seam already answering true.
	gate := func(ctx context.Context) {
		arrived <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	go func() {
		for i := 0; i < 2; i++ {
			<-arrived
		}
		pending.Store(true)
		close(release)
	}()
	// The coordinator's next request finds the message gone, and delegates once more.
	drained := func(context.Context) { pending.Store(false) }
	up := newRoutedResponder().
		route("delegate three things", nil, fanOutScript(
			[2]string{"c1", "task one"}, [2]string{"c2", "task two"}, [2]string{"c3", "task three"})).
		route("task one", gate, contentScript("child one done")).
		route("task two", gate, contentScript("child two done")).
		route("task three", nil, contentScript("child three done")).
		route("delegate three things", drained, subAgentCallScript("c4", "task four")).
		route("task four", nil, contentScript("child four done")).
		route("delegate three things", nil, contentScript("parent done"))
	cfg := subAgentConfig(sink, domain.ModeAskBefore)
	cfg.ParallelAgents = 2
	cfg.InterjectionPending = pending.Load
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "delegate three things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	assertLedgerRows(t, a, []ledgerRow{
		{spawnIndex: 1, callID: "c1", outcome: delegationCompleted},
		{spawnIndex: 2, callID: "c2", outcome: delegationCompleted},
		{spawnIndex: 3, callID: "c3", outcome: delegationSkipped},
		{spawnIndex: 4, callID: "c4", outcome: delegationCompleted},
	})
}

// TestDispatchSerially_PreemptedDelegationBooksASkippedLedgerRow pins the width-1 half: under a
// cap of 1 the second delegation is pre-empted where prepareCall reaches it, with no reserved
// index, and it still books its `skipped` row at the next fresh one.
func TestDispatchSerially_PreemptedDelegationBooksASkippedLedgerRow(t *testing.T) {
	sink := &recordingSink{}
	var pending atomic.Bool
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "task one"}, [2]string{"c2", "task two"})).
		route("task one", func(context.Context) { pending.Store(true) }, contentScript("child one done")).
		route("task two", nil, contentScript("child two done")).
		route("delegate two things", nil, contentScript("parent done"))
	cfg := subAgentConfig(sink, domain.ModeAskBefore)
	cfg.ParallelAgents = 1
	cfg.InterjectionPending = pending.Load
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "delegate two things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	assertLedgerRows(t, a, []ledgerRow{
		{spawnIndex: 1, callID: "c1", outcome: delegationCompleted},
		{spawnIndex: 2, callID: "c2", outcome: delegationSkipped},
	})
}

// TestDispatchSerially_EveryUnstartedKindBooksOneRow pins the never-started bracket at width 1
// (childBracket.neverStarted) for every kind the width-1 loop settles before a child starts: a
// delegation pre-empted by a queued message, one refused past the fan-out ceiling and one the
// user's cancel reached first. Each answers its call with its kind's exact not-started result, on
// one finished phase alone under the run id its head ToolCallEvent carried — the bracket never
// mints one — books no audit record and exactly one ledger row, numbered in the model's call order
// behind the delegation that ran. The fourth kind, the queued stop, exists only in a pool
// (TestStopChild_AQueuedPooledDelegationNeverStarts).
func TestDispatchSerially_EveryUnstartedKindBooksOneRow(t *testing.T) {
	const ceilingRefusal = "sub-agent not started: this reply fanned out 2 delegations and the ceiling is 1 (1 rounds × width 1) — the first 1 ran; delegate the rest again once their results are in"
	tests := []struct {
		name string
		// arm wires the kind onto cfg and returns the hook "task one" runs as its child is asked —
		// the moment the second delegation's fate is decided — given the Run's cancel.
		arm         func(cfg *domain.Config, cancel context.CancelFunc) func(context.Context)
		firstScript []provider.Delta
		wantContent string
		wantRows    []ledgerRow
	}{
		{
			name: "skipped",
			arm: func(cfg *domain.Config, _ context.CancelFunc) func(context.Context) {
				var pending atomic.Bool
				cfg.InterjectionPending = pending.Load
				return func(context.Context) { pending.Store(true) }
			},
			firstScript: contentScript("child one done"),
			wantContent: skippedDelegationContent,
			wantRows: []ledgerRow{
				{spawnIndex: 1, callID: "c1", outcome: delegationCompleted},
				{spawnIndex: 2, callID: "c2", outcome: delegationSkipped},
			},
		},
		{
			name: "past the ceiling",
			arm: func(cfg *domain.Config, _ context.CancelFunc) func(context.Context) {
				cfg.Delegation.FanOutRounds = 1
				return nil
			},
			firstScript: contentScript("child one done"),
			wantContent: ceilingRefusal,
			wantRows: []ledgerRow{
				{spawnIndex: 1, callID: "c1", outcome: delegationCompleted},
				{spawnIndex: 2, callID: "c2", outcome: delegationRefused, cause: delegationCause(ceilingRefusal)},
			},
		},
		{
			name: "cancelled",
			arm: func(_ *domain.Config, cancel context.CancelFunc) func(context.Context) {
				return func(c context.Context) {
					cancel()
					<-c.Done()
				}
			},
			firstScript: []provider.Delta{{Kind: provider.DeltaError, Err: "context canceled"}},
			wantContent: cancelledQueuedDelegationContent,
			wantRows: []ledgerRow{
				{spawnIndex: 1, callID: "c1", outcome: delegationStopped},
				{spawnIndex: 2, callID: "c2", outcome: delegationCancelled},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sink := &recordingSink{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cfg := subAgentConfig(sink, domain.ModeAskBefore)
			cfg.ParallelAgents = 1
			hook := tt.arm(&cfg, cancel)
			up := newRoutedResponder().
				route("delegate two things", nil, fanOutScript([2]string{"c1", "task one"}, [2]string{"c2", "task two"})).
				route("task one", hook, tt.firstScript).
				route("task two", nil, contentScript("child two done")).
				route("delegate two things", nil, contentScript("parent done"))
			a, err := newAgent(cfg, up)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			if err := a.Submit(domain.UserInput{Text: "delegate two things"}); err != nil {
				t.Fatalf("Submit: %v", err)
			}

			if _, err := a.Run(ctx); err != nil {
				t.Fatalf("Run: %v", err)
			}

			results := subAgentResults(sink.events)
			if len(results) != 2 || results[1].CallID != "c2" {
				t.Fatalf("depth-0 tool results = %+v, want c1 then c2", results)
			}
			if !results[1].IsError || results[1].Content != tt.wantContent {
				t.Errorf("c2 result = %+v, want exactly the error-shaped %q", results[1], tt.wantContent)
			}
			phases := phasesFor(sink.events, "c2")
			if len(phases) != 1 || phases[0].Phase != domain.SubAgentFinished || phases[0].Result.Content != tt.wantContent {
				t.Fatalf("c2 phases = %+v, want one finished phase carrying the not-started result", phases)
			}
			if head := sink.events[eventIndex(sink.events, "c2")].(domain.ToolCallEvent); phases[0].RunID != head.SpawnRunID {
				t.Errorf("c2 finished phase run id = %q, want the head's %q (a never-started bracket never mints)", phases[0].RunID, head.SpawnRunID)
			}
			for _, ae := range auditEvents(sink.events) {
				if ae.CallID == "c2" {
					t.Errorf("c2 was audit-recorded (%+v); a child that never ran books no record", ae)
				}
			}
			assertLedgerRows(t, a, tt.wantRows)
		})
	}
}

// ----------------------------------------------------------------------------
// The delegation-width line (plan 2026-09-14 - 04 item 4)
// ----------------------------------------------------------------------------
//
// A group wider than the width it ran under states that width ONCE, as the last line of its last
// committed result's body. The tests below read the committed results off the sink exactly as the
// parent model reads them off its history: the line is a model-facing fact, so its placement is
// asserted byte for byte.

// assertNoWidthNote fails when any of results carries a delegation-width line.
func assertNoWidthNote(t *testing.T, results []domain.ToolResult) {
	t.Helper()
	for _, r := range results {
		if strings.Contains(r.Content, "of this group's") {
			t.Errorf("%s result = %q, want no delegation-width line", r.CallID, r.Content)
		}
	}
}

// TestFanOut_LastResultStatesTheWidth is the item's core: three delegations under a width of 2 put
// the exact width line at the end of the THIRD result's body and nowhere else.
func TestFanOut_LastResultStatesTheWidth(t *testing.T) {
	sink := &recordingSink{}

	a := threeWayFanOutParent(t, sink, 2, nil)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3", len(results))
	}
	const want = "[1 of this group's 3 delegations ran after the others finished — the width is 2]"
	if got := results[2].Content; got != "child three done\n"+want {
		t.Errorf("last result = %q, want the child's answer then the exact width line %q", got, want)
	}
	assertNoWidthNote(t, results[:2])
}

// TestFanOut_GroupInsideTheWidthStatesNothing is the floor: a group no wider than its width had
// nothing wait, so no result carries the line and each one is the child's answer alone.
func TestFanOut_GroupInsideTheWidthStatesNothing(t *testing.T) {
	sink := &recordingSink{}

	a := threeWayFanOutParent(t, sink, 3, nil)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3", len(results))
	}
	assertNoWidthNote(t, results)
}

// TestFanOut_WidthLineStatesTheRoutedWidth pins W as the width the group ACTUALLY ran under: the
// session server is pinned to 4, which alone would fit the group, but a latched two-slot Sub-agent
// server replaces that cap (delegationCap), so the line says 2.
func TestFanOut_WidthLineStatesTheRoutedWidth(t *testing.T) {
	sink := &recordingSink{}

	a := threeWayFanOutParent(t, sink, 4 /* would fit all three on the session server */, nil)
	routeToGrunt(a, gruntResponder{reply: "grunt child done"}, 2)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3", len(results))
	}
	const want = "[1 of this group's 3 delegations ran after the others finished — the width is 2]"
	if last := lastLine(results[2].Content); last != want {
		t.Errorf("last result's last line = %q, want the routed width stated: %q", last, want)
	}
	assertNoWidthNote(t, results[:2])
}

// TestFanOut_WidthLineSitsAboveTheSteeredTrailer is the collision ADR 0063 D3 settles: the human
// steers the LAST child while it runs, so its result carries the parent notice — which stays the
// result's final line — and the width line is the last line of the body, immediately above it.
func TestFanOut_WidthLineSitsAboveTheSteeredTrailer(t *testing.T) {
	sink := &recordingSink{}
	var parent atomic.Pointer[Agent]
	looked := 0
	// The third child's first Turn is a tool call so a second Turn follows, and the remark is
	// interjected before that first Turn streams — the shape runSteeredDelegation uses — so it
	// LANDS at the child's next boundary. Its answer is then routed by the landed remark, which is
	// the child's last user message from there on.
	steer := func(context.Context) {
		if err := parent.Load().InterjectChild(thirdRunID, domain.UserInput{Text: "focus on the tests"}); err != nil {
			t.Errorf("InterjectChild while the child runs: %v", err)
		}
	}
	up := newRoutedResponder().
		route("delegate three things", nil, fanOutScript(
			[2]string{"c1", "task one"}, [2]string{"c2", "task two"}, [2]string{"c3", "task three"})).
		route("task one", nil, contentScript("child one done")).
		route("task two", nil, contentScript("child two done")).
		route("task three", steer, toolCallScript("t3", "look", `{}`)).
		route("focus on the tests", nil, contentScript("child three done")).
		route("delegate three things", nil, contentScript("parent done"))
	cfg := subAgentConfig(sink, domain.ModeAskBefore, fakeTool{name: "look", readOnly: true, ran: &looked, result: "looked"})
	cfg.ParallelAgents = 2
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	a.runIDs = newRunIDMinter(testRunIDPrefix)
	parent.Store(a)
	if err := a.Submit(domain.UserInput{Text: "delegate three things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3", len(results))
	}
	const width = "[1 of this group's 3 delegations ran after the others finished — the width is 2]"
	want := "child three done\n" + width + "\n\n" + userSteeredTrailerSingular
	if got := results[2].Content; got != want {
		t.Errorf("steered last result = %q, want the body ending with the width line under the parent notice: %q", got, want)
	}
	assertNoWidthNote(t, results[:2])
}

// TestFanOut_PreemptedGroupStatesNoWidth pins the gate on the line: a group whose third slot was
// skipped for a pending interjection did not run three delegations, so NO result carries the
// width line — the skipped slot commits exactly the skip result, as it always has.
func TestFanOut_PreemptedGroupStatesNoWidth(t *testing.T) {
	sink := &recordingSink{}
	var pending atomic.Bool
	arrived := make(chan struct{}, 3)
	release := make(chan struct{})
	gate := func(ctx context.Context) {
		arrived <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	go func() {
		for i := 0; i < 2; i++ {
			<-arrived
		}
		pending.Store(true)
		close(release)
	}()

	a := threeWayFanOutParentSeamed(t, sink, 2, gate, pending.Load)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3 (the skipped slot still commits)", len(results))
	}
	assertSkippedDelegation(t, sink.events, results[2])
	assertNoWidthNote(t, results)
}

// TestSplitUserSteeredTrailer pins the recognition withBodyNote rests on: only the exact notice,
// set apart by its blank line, is split off — a body that merely mentions the words stays whole.
func TestSplitUserSteeredTrailer(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		content string
		body    string
		trailer string
	}{
		{"no trailer", "child done", "child done", ""},
		{"singular", "child done\n\n" + userSteeredTrailerSingular, "child done", "\n\n" + userSteeredTrailerSingular},
		{"plural", "child done\n\n" + userSteeredTrailer(12), "child done", "\n\n" + userSteeredTrailer(12)},
		{"mentioned in the body", "(the user sent 2 messages to this sub-agent while it ran) is what I read", "(the user sent 2 messages to this sub-agent while it ran) is what I read", ""},
		{"not set apart", "child done\n" + userSteeredTrailerSingular, "child done\n" + userSteeredTrailerSingular, ""},
		{"no count", "child done\n\n(the user sent  messages to this sub-agent while it ran)", "child done\n\n(the user sent  messages to this sub-agent while it ran)", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			body, trailer := splitUserSteeredTrailer(tc.content)

			if body != tc.body || trailer != tc.trailer {
				t.Errorf("splitUserSteeredTrailer(%q) = %q, %q; want %q, %q", tc.content, body, trailer, tc.body, tc.trailer)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// The fan-out ceiling (plan 2026-09-20 - 00 item 2)
// ----------------------------------------------------------------------------
//
// A reply may fan out at most `delegate-fanout-rounds` × the stated width delegations; every later
// sub_agent call in the reply is refused with the ceiling result, on its own row, before pre-emption
// or the pool ever sees it. The tests below read the committed results and the lifecycle phases
// off the sink exactly as a Driver and the parent model do, and the delegate ledger off the Agent,
// because the refused rows are the ceiling's own write.

// manyFanOutParent builds a parent whose reply delegates n tasks ("task 1" … "task n") at the given
// session cap and fan-out rounds, every child answering "child <i> done". reactions are armed on
// the parent as given — the ceiling tests use one to watch the pre-tool-exec Moment.
func manyFanOutParent(
	t *testing.T,
	sink domain.EventSink,
	sessionCap, rounds, n int,
	reactions ...domain.Reaction,
) *Agent {
	t.Helper()
	return manyFanOutParentOffering(t, sink, sessionCap, rounds, n, nil, reactions...)
}

// manyFanOutParentOffering is manyFanOutParent with extra tools registered on the parent's roster
// beside sub_agent — the ceiling test that needs fan_out on the menu passes it here.
func manyFanOutParentOffering(
	t *testing.T,
	sink domain.EventSink,
	sessionCap, rounds, n int,
	extra []domain.Tool,
	reactions ...domain.Reaction,
) *Agent {
	t.Helper()
	pairs := make([][2]string, 0, n)
	for i := 1; i <= n; i++ {
		pairs = append(pairs, [2]string{fmt.Sprintf("c%d", i), fmt.Sprintf("task %d", i)})
	}
	up := newRoutedResponder().
		route("delegate many things", nil, fanOutScript(pairs...)).
		route("delegate many things", nil, contentScript("parent done"))
	for i := 1; i <= n; i++ {
		up.route(fmt.Sprintf("task %d", i), nil, contentScript(fmt.Sprintf("child %d done", i)))
	}

	cfg := subAgentConfig(sink, domain.ModeAskBefore, extra...)
	cfg.ParallelAgents = sessionCap
	cfg.Delegation.FanOutRounds = rounds
	cfg.Reactions = reactions
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "delegate many things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	return a
}

// preToolExecWatcher is a pre-tool-exec Reaction that records the id of every call it was fired
// for, so a test can prove the Moment fired for a call the ceiling then refused.
func preToolExecWatcher(seen *[]string, mu *sync.Mutex) domain.Reaction {
	return domain.Reaction{
		ID:     "watch",
		Origin: domain.OriginEngine,
		Class:  domain.ClassShapeWork,
		On:     []domain.Moment{domain.MomentPreToolExec},
		Handler: domain.PreToolExecFunc(
			func(_ context.Context, _ domain.LoopView, edit *domain.ToolCallEdit) (domain.Outcome, error) {
				mu.Lock()
				*seen = append(*seen, edit.ID())
				mu.Unlock()
				return domain.Outcome{}, nil
			}),
	}
}

// eventIndex is the position in events of the first depth-0 ToolCallEvent for callID, or -1.
func eventIndex(events []domain.Event, callID string) int {
	for i, e := range events {
		if ce, ok := e.(domain.ToolCallEvent); ok && ce.Depth == 0 && ce.Call.ID == callID {
			return i
		}
	}
	return -1
}

// finishedIndex is the position in events of the finished phase for callID, or -1.
func finishedIndex(events []domain.Event, callID string) int {
	for i, e := range events {
		if pe, ok := e.(domain.SubAgentPhaseEvent); ok && pe.CallID == callID && pe.Phase == domain.SubAgentFinished {
			return i
		}
	}
	return -1
}

// assertCeilingRefusal pins the whole account of a delegation refused past the ceiling: its
// committed result is exactly want as an error, its ToolCallEvent was surfaced and the
// pre-tool-exec Moment fired for it before the refusal, its bracket is ONE finished phase carrying
// that result, and no audit record was booked.
func assertCeilingRefusal(t *testing.T, events []domain.Event, seen []string, result domain.ToolResult, want string) {
	t.Helper()
	if !result.IsError || result.Content != want {
		t.Errorf("%s result = %+v, want exactly the ceiling refusal as an error result:\n%s", result.CallID, result, want)
	}
	call, finished := eventIndex(events, result.CallID), finishedIndex(events, result.CallID)
	if call < 0 || finished < 0 || call > finished {
		t.Errorf("%s ToolCallEvent at %d, finished phase at %d; want the call surfaced before the refusal", result.CallID, call, finished)
	}
	if !slices.Contains(seen, result.CallID) {
		t.Errorf("the pre-tool-exec Moment never fired for %s; a refused call still crosses it", result.CallID)
	}
	phases := phasesFor(events, result.CallID)
	if len(phases) != 1 || phases[0].Phase != domain.SubAgentFinished {
		t.Fatalf("%s phases = %+v, want exactly one finished phase and no started one", result.CallID, phases)
	}
	if phases[0].Result.Content != want {
		t.Errorf("%s finished phase = %+v, want the refusal result", result.CallID, phases[0])
	}
	for _, ae := range auditEvents(events) {
		if ae.CallID == result.CallID {
			t.Errorf("%s was audit-recorded (%+v); a child that never ran books no record", result.CallID, ae)
		}
	}
}

// TestDelegationWidth_AnswersStatedBatchAndCeiling drives the delegation-width module's three
// answers together from one latch state each: the width STATED to the model (statedDelegationWidth),
// the width one reply's batch RUNS at (fanOutWidthFor, seat-aware) and the fan-out ceiling
// (fanOutCeiling). The rows where the stated and the run width differ are the point: a split or
// all-session reply runs narrower than the far width the model is told, and the ceiling follows the
// stated number, never the batch's.
func TestDelegationWidth_AnswersStatedBatchAndCeiling(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		depth       int
		sessionCap  int
		target      *DelegationTarget
		seatChoice  bool
		rounds      int
		runOn       []string
		wantStated  int
		wantBatch   int
		wantCeiling int
	}{
		{
			name:       "nothing latched: the session cap answers all three",
			sessionCap: 3, rounds: 2, runOn: []string{"", "", "", ""},
			wantStated: 3, wantBatch: 3, wantCeiling: 6,
		},
		{
			name:       "routed: the target's cap replaces the session's everywhere",
			sessionCap: 1, target: &DelegationTarget{ParallelAgents: 4}, rounds: 2,
			runOn:      []string{"", "", "", ""},
			wantStated: 4, wantBatch: 4, wantCeiling: 8,
		},
		{
			name:       "split reply: the batch takes the smaller cap, the stated width stays the far one",
			sessionCap: 2, target: &DelegationTarget{ParallelAgents: 5}, seatChoice: true, rounds: 3,
			runOn:      []string{"session", "sub-agents-server", ""},
			wantStated: 5, wantBatch: 2, wantCeiling: 15,
		},
		{
			name:       "all-session reply: the batch keeps the session cap (ADR 0069 decision 7)",
			sessionCap: 2, target: &DelegationTarget{ParallelAgents: 3}, seatChoice: true, rounds: 2,
			runOn:      []string{"session", "session", "session"},
			wantStated: 3, wantBatch: 2, wantCeiling: 6,
		},
		{
			name:       "zero rounds: no ceiling, the widths unchanged",
			sessionCap: 3, rounds: 0, runOn: []string{"", ""},
			wantStated: 3, wantBatch: 2, wantCeiling: 0,
		},
		{
			name:       "serial target: the stated width is floored at 1, the batch is serial",
			sessionCap: 4, target: &DelegationTarget{}, rounds: 2, runOn: []string{"", "", ""},
			wantStated: 1, wantBatch: 1, wantCeiling: 2,
		},
		{
			name:  "delegate: serial whatever is latched, the ceiling is the rounds outright",
			depth: 1, sessionCap: 4, target: &DelegationTarget{ParallelAgents: 3}, rounds: 2,
			runOn:      []string{"", "", ""},
			wantStated: 1, wantBatch: 1, wantCeiling: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a := &Agent{depth: tc.depth, parallelAgents: tc.sessionCap, sharedHandles: sharedHandles{delegation: &delegationLatch{}}}
			a.cfg.Delegation.FanOutRounds = tc.rounds
			if tc.seatChoice {
				a.tools = seatChoiceRegistry(t)
			}
			a.SetDelegationTarget(tc.target)

			if got := a.statedDelegationWidth(); got != tc.wantStated {
				t.Errorf("statedDelegationWidth() = %d, want %d", got, tc.wantStated)
			}
			if got := a.fanOutWidthFor(seatCalls(tc.runOn...)); got != tc.wantBatch {
				t.Errorf("fanOutWidthFor(%v) = %d, want %d", tc.runOn, got, tc.wantBatch)
			}
			if got := a.fanOutCeiling(); got != tc.wantCeiling {
				t.Errorf("fanOutCeiling() = %d, want %d", got, tc.wantCeiling)
			}
		})
	}
}

// TestStatedDelegationWidth_LatchesPerSeat pins the one width seam the engine states: seeded from
// cfg.ParallelAgents and moved by SetParallelAgents; the far width written by a non-nil
// SetDelegationTarget, kept across a nil one and across a session-width beat, cleared by
// SetDelegationSeat; and 1 on a delegate whatever is latched.
func TestStatedDelegationWidth_LatchesPerSeat(t *testing.T) {
	sink := &recordingSink{}
	cfg := subAgentConfig(sink, domain.ModeAskBefore)
	cfg.ParallelAgents = 2
	a, err := newAgent(cfg, newRoutedResponder())
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if got := a.statedDelegationWidth(); got != 2 {
		t.Errorf("stated width at construction = %d, want cfg.ParallelAgents 2", got)
	}

	a.SetParallelAgents(3)
	if got := a.statedDelegationWidth(); got != 3 {
		t.Errorf("stated width after SetParallelAgents(3) = %d, want 3", got)
	}

	a.SetDelegationTarget(gruntTarget(gruntEndpoint, 5))
	if got := a.statedDelegationWidth(); got != 5 {
		t.Errorf("stated width with a five-slot target latched = %d, want the far width 5", got)
	}
	a.SetDelegationTarget(nil)
	if got := a.statedDelegationWidth(); got != 5 {
		t.Errorf("stated width across a target-down beat = %d, want the far width 5 kept", got)
	}
	a.SetParallelAgents(1)
	if got := a.statedDelegationWidth(); got != 5 {
		t.Errorf("stated width across a session-width beat = %d, want the far width 5 kept", got)
	}

	a.SetDelegationSeat(nil)
	if got := a.statedDelegationWidth(); got != 1 {
		t.Errorf("stated width after the seat moved = %d, want the session width 1", got)
	}

	a.SetDelegationTarget(gruntTarget(gruntEndpoint, 0))
	if got := a.statedDelegationWidth(); got != 1 {
		t.Errorf("stated width with a serial target latched = %d, want 1, never below", got)
	}

	a.SetParallelAgents(4)
	a.depth = 1
	if got := a.statedDelegationWidth(); got != 1 {
		t.Errorf("stated width on a delegate = %d, want 1 (a child's delegations run serially)", got)
	}
}

// TestFanOut_CeilingReadsTheLatchedFarWidth pins the ceiling's multiplier as the STATED width: a
// far target latched at 3 with the session at 1 gives two rounds a ceiling of 6, and it stays 6
// across a target-down beat, because the number the model is told does not follow a flap.
func TestFanOut_CeilingReadsTheLatchedFarWidth(t *testing.T) {
	sink := &recordingSink{}
	cfg := subAgentConfig(sink, domain.ModeAskBefore)
	cfg.ParallelAgents = 1
	cfg.Delegation.FanOutRounds = 2
	a, err := newAgent(cfg, newRoutedResponder())
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if got := a.fanOutCeiling(); got != 2 {
		t.Errorf("ceiling at session width 1 = %d, want 2", got)
	}

	a.SetDelegationTarget(gruntTarget(gruntEndpoint, 3))
	if got := a.fanOutCeiling(); got != 6 {
		t.Errorf("ceiling with a three-slot target latched = %d, want 6", got)
	}
	a.SetDelegationTarget(nil)
	if got := a.fanOutCeiling(); got != 6 {
		t.Errorf("ceiling across a target-down beat = %d, want 6 kept", got)
	}

	a.cfg.Delegation.FanOutRounds = 0
	if got := a.fanOutCeiling(); got != 0 {
		t.Errorf("ceiling at rounds 0 = %d, want 0 (no ceiling)", got)
	}
}

// TestFanOut_CeilingRefusesTheCallsPastIt is the item's core: ten delegations at width 4 under two
// rounds. The first eight run and commit in call order; the ninth and tenth carry the exact
// refusal — each still surfaced as a call and crossed by the pre-tool-exec Moment before it — with
// a finished phase alone, no width line anywhere, and the ledger's rows 9 and 10 `refused` behind
// the eight reserved slots.
func TestFanOut_CeilingRefusesTheCallsPastIt(t *testing.T) {
	sink := &recordingSink{}
	var seen []string
	var mu sync.Mutex

	a := manyFanOutParent(t, sink, 4, 2, 10, preToolExecWatcher(&seen, &mu))
	res, err := a.Run(context.Background())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Status != domain.StatusExchangeComplete {
		t.Fatalf("parent status = %q, want the Exchange to complete", res.Status)
	}

	results := subAgentResults(sink.events)
	if len(results) != 10 {
		t.Fatalf("depth-0 tool results = %d, want 10 (the refused slots still commit)", len(results))
	}
	for i := 0; i < 8; i++ {
		want := fmt.Sprintf("child %d done", i+1)
		if results[i].CallID != fmt.Sprintf("c%d", i+1) || results[i].IsError || !strings.Contains(results[i].Content, want) {
			t.Errorf("result %d = %+v, want c%d's real result %q in call order", i+1, results[i], i+1, want)
		}
		if phases := phasesFor(sink.events, results[i].CallID); len(phases) != 2 || phases[0].Phase != domain.SubAgentStarted {
			t.Errorf("%s phases = %+v, want a started/finished pair for a child that ran", results[i].CallID, phases)
		}
	}
	const want = "sub-agent not started: this reply fanned out 10 delegations and the ceiling is 8 (2 rounds × width 4) — the first 8 ran; delegate the rest again once their results are in"
	mu.Lock()
	fired := slices.Clone(seen)
	mu.Unlock()
	for _, r := range results[8:] {
		assertCeilingRefusal(t, sink.events, fired, r, want)
	}
	if results[8].CallID != "c9" || results[9].CallID != "c10" {
		t.Errorf("refused results committed as %q,%q; want c9 then c10", results[8].CallID, results[9].CallID)
	}
	assertNoWidthNote(t, results)

	rows := a.delegations.rows()
	if len(rows) != 10 {
		t.Fatalf("ledger rows = %d, want 10 (eight ran, two refused)", len(rows))
	}
	for i, r := range rows[8:] {
		spawn := i + 9
		if r.spawnIndex != spawn || r.callID != fmt.Sprintf("c%d", spawn) || r.outcome != delegationRefused {
			t.Errorf("ledger row %d = %+v, want #%d c%d refused", spawn, r, spawn, spawn)
		}
		if r.cause != delegationCause(want) {
			t.Errorf("ledger row %d cause = %q, want the refusal's head line", spawn, r.cause)
		}
	}
}

// TestFanOut_CeilingRefusalPointsToFanOut pins the refusal's second exact text: with fan_out on
// the parent's roster, a delegation refused past the ceiling carries the same refusal followed by
// the pointer to fan_out — and nothing else about the refused slot changes. The text without the
// pointer is pinned by TestFanOut_CeilingRefusesTheCallsPastIt, whose roster has no fan_out.
func TestFanOut_CeilingRefusalPointsToFanOut(t *testing.T) {
	sink := &recordingSink{}
	var seen []string
	var mu sync.Mutex

	a := manyFanOutParentOffering(t, sink, 1, 2, 3, []domain.Tool{tools.NewFanOut()}, preToolExecWatcher(&seen, &mu))
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	results := subAgentResults(sink.events)
	if len(results) != 3 {
		t.Fatalf("depth-0 tool results = %d, want 3 (the refused slot still commits)", len(results))
	}
	const want = "sub-agent not started: this reply fanned out 3 delegations and the ceiling is 2 (2 rounds × width 1) — the first 2 ran; delegate the rest again once their results are in — for more items, use fan_out"
	mu.Lock()
	fired := slices.Clone(seen)
	mu.Unlock()
	if results[2].CallID != "c3" {
		t.Fatalf("refused result committed as %q; want c3", results[2].CallID)
	}
	assertCeilingRefusal(t, sink.events, fired, results[2], want)
}

// TestFanOut_PlanCeilingRefusalPointsToFanOutOnlyWhereTheMenuOffersIt pins the pointer against the
// refusing Agent's live menu rather than its roster: in Plan, fan_out is offered only with a session
// scratch dir set (planOffersDelegation), so the same roster yields the pointer with a scratch dir
// and the bare refusal without one — never a pointer to a tool the model cannot call.
func TestFanOut_PlanCeilingRefusalPointsToFanOutOnlyWhereTheMenuOffersIt(t *testing.T) {
	const refusal = "sub-agent not started: this reply fanned out 3 delegations and the ceiling is 2 (2 rounds × width 1) — the first 2 ran; delegate the rest again once their results are in"
	tests := []struct {
		name    string
		scratch bool
		want    string
	}{
		{"with a scratch dir", true, refusal + " — for more items, use fan_out"},
		{"without a scratch dir", false, refusal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sink := &recordingSink{}
			var seen []string
			var mu sync.Mutex

			a := manyFanOutParentOffering(t, sink, 1, 2, 3, []domain.Tool{tools.NewFanOut()}, preToolExecWatcher(&seen, &mu))
			a.SetMode(domain.ModePlan)
			if tt.scratch {
				a.SetScratchDir(t.TempDir())
			}
			if offered := slices.ContainsFunc(a.toolMenu(), func(d domain.ToolDef) bool { return d.Name == tools.FanOutToolName }); offered != tt.scratch {
				t.Fatalf("Plan menu offers fan_out = %t, want %t", offered, tt.scratch)
			}
			if _, err := a.Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}

			results := subAgentResults(sink.events)
			if len(results) != 3 {
				t.Fatalf("depth-0 tool results = %d, want 3 (the refused slot still commits)", len(results))
			}
			mu.Lock()
			fired := slices.Clone(seen)
			mu.Unlock()
			if results[2].CallID != "c3" {
				t.Fatalf("refused result committed as %q; want c3", results[2].CallID)
			}
			assertCeilingRefusal(t, sink.events, fired, results[2], tt.want)
		})
	}
}

// TestFanOut_CeilingOffRunsEveryCall pins the off switch: rounds 0 is no ceiling, so ten
// delegations at width 4 all run and all report.
func TestFanOut_CeilingOffRunsEveryCall(t *testing.T) {
	sink := &recordingSink{}

	a := manyFanOutParent(t, sink, 4, 0, 10)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	results := subAgentResults(sink.events)
	if len(results) != 10 {
		t.Fatalf("depth-0 tool results = %d, want 10", len(results))
	}
	for i, r := range results {
		if r.IsError || !strings.Contains(r.Content, fmt.Sprintf("child %d done", i+1)) {
			t.Errorf("%s result = %+v, want the real result (a call was refused with the ceiling off)", r.CallID, r)
		}
	}
}

// TestDispatchSerially_CeilingAppliesAtDepthOne pins "at every depth": a delegate's stated width
// is 1, so under two rounds its own reply of three delegations runs two grandchildren and refuses
// the third with `width 1`. The depth bound is raised to 2 so the grandchildren can exist at all.
func TestDispatchSerially_CeilingAppliesAtDepthOne(t *testing.T) {
	sink := &recordingSink{}
	up := newRoutedResponder().
		route("delegate two things", nil, fanOutScript([2]string{"c1", "the middle task"})).
		route("the middle task", nil, fanOutScript([2]string{"g1", "leaf one"}, [2]string{"g2", "leaf two"}, [2]string{"g3", "leaf three"})).
		route("leaf one", nil, contentScript("leaf one done")).
		route("leaf two", nil, contentScript("leaf two done")).
		route("leaf three", nil, contentScript("leaf three done")).
		route("the middle task", nil, contentScript("middle done")).
		route("delegate two things", nil, contentScript("parent done"))

	a := fanOutAgent(t, sink, 4, up)
	a.cfg.Delegation.MaxDepth = 2
	a.cfg.Delegation.FanOutRounds = 2
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	var results []domain.ToolResult
	for _, e := range sink.events {
		if re, ok := e.(domain.ToolResultEvent); ok && re.Depth == 1 {
			results = append(results, re.Result)
		}
	}
	if len(results) != 3 {
		t.Fatalf("depth-1 tool results = %d, want 3", len(results))
	}
	for i, want := range []string{"leaf one done", "leaf two done"} {
		if results[i].IsError || !strings.Contains(results[i].Content, want) {
			t.Errorf("%s result = %+v, want the real result %q", results[i].CallID, results[i], want)
		}
	}
	const want = "sub-agent not started: this reply fanned out 3 delegations and the ceiling is 2 (2 rounds × width 1) — the first 2 ran; delegate the rest again once their results are in"
	if results[2].CallID != "g3" || !results[2].IsError || results[2].Content != want {
		t.Errorf("g3 result = %+v, want exactly the depth-1 refusal:\n%s", results[2], want)
	}
}

// TestFanOut_LeafToolsNeverCountTowardTheCeiling pins the partition: a reply of three leaf calls
// and two delegations at width 1 under two rounds runs every one of them — the leaves are neither
// counted nor refused, and the delegations are indexed among themselves.
func TestFanOut_LeafToolsNeverCountTowardTheCeiling(t *testing.T) {
	sink := &recordingSink{}
	looked := 0
	reply := []provider.Delta{
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{ID: "t1", Type: "function", Function: provider.FunctionCall{Name: "look", Arguments: `{}`}}},
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{ID: "c1", Type: "function", Function: provider.FunctionCall{Name: tools.SubAgentToolName, Arguments: subAgentArgs("task one")}}},
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{ID: "t2", Type: "function", Function: provider.FunctionCall{Name: "look", Arguments: `{}`}}},
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{ID: "c2", Type: "function", Function: provider.FunctionCall{Name: tools.SubAgentToolName, Arguments: subAgentArgs("task two")}}},
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{ID: "t3", Type: "function", Function: provider.FunctionCall{Name: "look", Arguments: `{}`}}},
		{Kind: provider.DeltaDone, FinishReason: "tool_calls"},
	}
	up := newRoutedResponder().
		route("delegate two things", nil, reply).
		route("task one", nil, contentScript("child one done")).
		route("task two", nil, contentScript("child two done")).
		route("delegate two things", nil, contentScript("parent done"))

	cfg := subAgentConfig(sink, domain.ModeAskBefore, fakeTool{name: "look", readOnly: true, ran: &looked, result: "looked"})
	cfg.ParallelAgents = 1
	cfg.Delegation.FanOutRounds = 2
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "delegate two things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if looked != 3 {
		t.Errorf("the leaf tool ran %d times, want 3 (a leaf was counted toward the ceiling)", looked)
	}
	results := subAgentResults(sink.events)
	if len(results) != 5 {
		t.Fatalf("depth-0 tool results = %d, want 5", len(results))
	}
	for _, r := range results {
		if r.IsError {
			t.Errorf("%s result = %+v, want no refusal in a reply of two delegations", r.CallID, r)
		}
	}
}

// TestFanOut_StartedPhaseCarriesTheAppliedCap pins the step-cap facts a delegation's started
// phase carries for a Driver (domain.SubAgentPhaseEvent.StepCap / CapRequested): the cap the
// child runs under, and the ask it clamped only when the ask was above the configured cap — the
// same rule runSubAgent seeds the child with (resolveStepCap), read before the child exists. The
// finished phase carries neither.
func TestFanOut_StartedPhaseCarriesTheAppliedCap(t *testing.T) {
	sink := &recordingSink{}
	calls := []provider.Delta{
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{
			ID: "c1", Type: "function",
			Function: provider.FunctionCall{Name: tools.SubAgentToolName, Arguments: subAgentArgsCapped("task one", 120)},
		}},
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{
			ID: "c2", Type: "function",
			Function: provider.FunctionCall{Name: tools.SubAgentToolName, Arguments: subAgentArgsCapped("task two", 40)},
		}},
		{Kind: provider.DeltaToolCall, ToolCall: &provider.ToolCall{
			ID: "c3", Type: "function",
			Function: provider.FunctionCall{Name: tools.SubAgentToolName, Arguments: subAgentArgs("task three")},
		}},
		{Kind: provider.DeltaDone, FinishReason: "tool_calls"},
	}
	up := newRoutedResponder().
		route("delegate three things", nil, calls).
		route("task one", nil, contentScript("child one done")).
		route("task two", nil, contentScript("child two done")).
		route("task three", nil, contentScript("child three done")).
		route("delegate three things", nil, contentScript("parent done"))

	cfg := subAgentConfig(sink, domain.ModeAskBefore)
	cfg.ParallelAgents = 3
	cfg.Delegation.MaxSteps = 80
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "delegate three things"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	cases := []struct {
		callID             string
		applied, requested int
	}{
		{"c1", 80, 120}, // asked above the cap: clamped, and the ask remembered
		{"c2", 40, 0},   // asked below the cap: the ask binds and nothing was clamped
		{"c3", 80, 0},   // asked nothing: the configured cap
	}
	for _, tc := range cases {
		phases := phasesFor(sink.events, tc.callID)
		if len(phases) != 2 || phases[0].Phase != domain.SubAgentStarted || phases[1].Phase != domain.SubAgentFinished {
			t.Fatalf("%s phases = %+v, want a started/finished pair", tc.callID, phases)
		}
		if phases[0].StepCap != tc.applied || phases[0].CapRequested != tc.requested {
			t.Errorf("%s started phase caps = (StepCap %d, CapRequested %d), want (%d, %d)",
				tc.callID, phases[0].StepCap, phases[0].CapRequested, tc.applied, tc.requested)
		}
		if phases[1].StepCap != 0 || phases[1].CapRequested != 0 {
			t.Errorf("%s finished phase caps = (%d, %d), want both 0 — the facts ride the started phase only",
				tc.callID, phases[1].StepCap, phases[1].CapRequested)
		}
	}
}
