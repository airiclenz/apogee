package agent

// The empty-reply guard: an Upstream reply carrying nothing the user can act on — no visible text
// and no tool calls — is a failure wearing a success's clothes (an aggregator's in-band error on an
// HTTP 200, a stream that ended before its first token). It must fail the Turn loudly rather than
// commit a blank assistant message that leaves the Turn looking answered. These tests pin the two
// halves of that contract: what the guard faults, and what it must let past — a post-response hook
// that retried and recovered real content keeps first claim, so that hook still owns the Turn.
// A third set pins what the guard SAYS: a reply cut off at the engine's own output cap (ADR 0046)
// is told apart from an upstream that answered with nothing, because calling a 20k-token reasoning
// run "empty" names neither the cap nor what was burned reaching it — at every depth, so a child's
// empty capped reply reports its reasoning spend too. A fourth pins the one place the guard judges
// MORE than emptiness: on a delegate, a capped reply that carries visible text but no tool call
// faults, because a truncated answer reaches a parent MODEL that cannot see the cut. A fifth pins
// the one retry the loop runs before any of that judgment: a capped reply that REASONED is re-sent
// once at the cap it was sent with (apogee-tfp; ADR 0046 amend-1212), on its own latch, and only a
// second cut-off reaches the fault.

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/floor"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// thinkingOnlyScript is a stream that reasons and then stops without emitting one visible token —
// the shape a reasoning model produces when it thinks itself into silence.
func thinkingOnlyScript() stubllm.Turn {
	return stubllm.Turn{Reasoning: "the user asked for a summary; I should start by..."}
}

// TestEmptyReplyFailsTheTurn is the regression test for the observed silent turn (owner session
// 20260806T092047Z): an Upstream that answered with nothing committed `{"role":"assistant",
// "content":""}` and said nothing about it. Every row now ends the Turn the way a stream fault
// does — one ErrorEvent from source "loop" naming the finish reason, a faulted boundary, and only
// the user message left in history. The base config offers no tools, so empty-response recovery
// never fires and the fault says so.
func TestEmptyReplyFailsTheTurn(t *testing.T) {
	tests := []struct {
		name    string
		script  stubllm.Turn
		wantErr string
	}{
		{
			name:    "a bare done commits nothing",
			script:  emptyScript(),
			wantErr: "upstream returned an empty reply (finish: stop) — empty-response recovery did not fire",
		},
		{
			name:    "a thinking-only reply is a non-answer",
			script:  thinkingOnlyScript(),
			wantErr: "upstream returned an empty reply (finish: stop) — empty-response recovery did not fire",
		},
		{
			name:    "the finish reason rides along for diagnosis",
			script:  stubllm.Turn{FinishReason: "content_filter"},
			wantErr: "upstream returned an empty reply (finish: content_filter) — empty-response recovery did not fire",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			responder := scriptedResponder(t, tc.script)
			a, err := newAgent(baseConfig(sink), responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			if err := a.Submit(domain.UserInput{Text: "summarize the repository"}); err != nil {
				t.Fatalf("Submit: %v", err)
			}

			res, err := a.Step(context.Background())
			if err != nil {
				t.Fatalf("Step: %v", err)
			}

			if res.Status != domain.StatusExchangeComplete || !res.Faulted {
				t.Errorf("StepResult = {Status:%q Faulted:%v}, want {Status:%q Faulted:true}",
					res.Status, res.Faulted, domain.StatusExchangeComplete)
			}
			errs := errorEvents(sink.events)
			if len(errs) != 1 {
				t.Fatalf("ErrorEvents = %d (%v), want exactly 1", len(errs), errs)
			}
			if errs[0].Source != "loop" || errs[0].Err != tc.wantErr {
				t.Errorf("ErrorEvent = {Source:%q Err:%q}, want {Source:%q Err:%q}",
					errs[0].Source, errs[0].Err, "loop", tc.wantErr)
			}
			if hasEvent[domain.MessageEvent](sink.events) {
				t.Error("a MessageEvent was emitted for a Turn that produced no reply")
			}
			if got := a.conv.Len(); got != 1 {
				t.Errorf("conv.Len() = %d, want 1 — only the user message survives a faulted Turn", got)
			}
			// The guard is terminal, not a retry: the Upstream was called exactly once.
			if got := len(responder.requests()); got != 1 {
				t.Errorf("provider was called %d times, want 1 (the guard re-requests nothing)", got)
			}
		})
	}
}

// TestEmptyReply_UnparsedHarmonyToolCallFaults pins what a gpt-oss tool call costs when the
// Upstream leaves Harmony unparsed (harmony-constrain-header-unparsed): the harmony stripper now
// recognises the `to=functions.x <|constrain|>json` header, so the call message routes to the
// commentary channel instead of leaking its control tokens and JSON into the answer. apogee has no
// text parser for a Harmony tool call, so such a reply holds no visible text and no tool call: the
// empty-response recovery guard re-sends it with the completion-check nudge, and once the model has
// answered the same way to the loop's retry cap the empty-reply guard faults the Turn naming an
// empty reply and the three recovery retries it spent, where before the fix it completed with the
// raw call markup committed as the assistant's answer.
func TestEmptyReply_UnparsedHarmonyToolCallFaults(t *testing.T) {
	sink := &recordingSink{}
	cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
	cfg.Profile = domain.ModelProfile{Thinking: domain.ThinkingProfile{Style: domain.ThinkingHarmony}}
	content := "<|channel|>analysis<|message|>I should read the file.<|end|>" +
		`<|start|>assistant<|channel|>commentary to=functions.read_file <|constrain|>json<|message|>{"path":"main.go"}<|call|>`
	responder := echoResponder(t, content)
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	res := runExchange(t, a, "read main.go")

	if res.Status != domain.StatusExchangeComplete || !res.Faulted {
		t.Errorf("StepResult = {Status:%q Faulted:%v}, want {Status:%q Faulted:true}",
			res.Status, res.Faulted, domain.StatusExchangeComplete)
	}
	errs := errorEvents(sink.events)
	if len(errs) != 1 {
		t.Fatalf("ErrorEvents = %d (%v), want exactly 1", len(errs), errs)
	}
	want := "upstream returned an empty reply (finish: stop) — empty-response recovery retried 3 times"
	if errs[0].Source != "loop" || errs[0].Err != want {
		t.Errorf("ErrorEvent = {Source:%q Err:%q}, want {Source:%q Err:%q}", errs[0].Source, errs[0].Err, "loop", want)
	}
	if hasEvent[domain.MessageEvent](sink.events) {
		t.Error("a MessageEvent was emitted for a reply whose only content was an unparsed tool call")
	}
	if got := a.conv.Len(); got != 1 {
		t.Errorf("conv.Len() = %d, want 1 — no assistant message carries the raw call markup", got)
	}
	if !hasGuardFire(sink.events, guardEmptyResponseRecovery, guardActionRetry) {
		t.Error("no ReactionFiredEvent for the empty-response recovery — the stripped reply was not seen as empty")
	}
	if got, want := responder.calls(), maxPostResponseRetries+1; got != want {
		t.Errorf("provider was called %d times, want %d (the recovery retries up to the cap, then the guard faults)", got, want)
	}
}

// TestEmptyReplyGuardYieldsToRecoveredRetry pins the guard's placement, which is the whole reason
// it sits after the Floor guards and the post-response hook loop: whoever answered the empty reply
// with a retry — the empty-response recovery guard, or a hook — gets its second attempt, and content
// that arrives on it commits normally with no fault surfaced. The guard judges what the seam
// RESOLVED to, never the attempt still being worked on.
func TestEmptyReplyGuardYieldsToRecoveredRetry(t *testing.T) {
	sink := &recordingSink{}
	calls := 0
	cfg := retryReactionConfig(t, sink, scriptedRetryReaction(&calls, "say something"))
	responder := scriptedResponder(t,
		emptyScript(),
		contentTurn("recovered answer"),
	)

	a := driveExchange(t, cfg, responder, "please implement the parser")

	if errs := errorEvents(sink.events); len(errs) != 0 {
		t.Errorf("ErrorEvents = %v, want none — the retry recovered content before the guard ran", errs)
	}
	if me, ok := lastMessageEvent(sink.events); !ok || me.Text != "recovered answer" {
		t.Errorf("final MessageEvent = %+v (ok=%v), want %q", me, ok, "recovered answer")
	}
	if got := a.conv.Len(); got != 2 {
		t.Errorf("conv.Len() = %d, want 2 (user + the recovered assistant reply)", got)
	}
}

// TestEmptyReplyRecoveryFiresAfterTerminalReads is the regression test for
// empty-recovery-terminal-reads (agentbench Run 3): a model that explored through list_dir, one
// read_file and seven terminal cat calls — nine assistant turns, no write, one read_file path —
// then answered with reasoning only got no recovery, because the progress gate counted only
// read_file paths, and the Turn faulted on its first empty reply. The gate now counts any two
// distinct tool calls, so the empty reply is retried once with the completion-check nudge and the
// reply that follows completes the Turn.
func TestEmptyReplyRecoveryFiresAfterTerminalReads(t *testing.T) {
	sink := &recordingSink{}
	cfg := configWithTools(sink,
		fakeTool{name: "list_dir", readOnly: true, result: "MIGRATION.md\nsrc/"},
		fakeTool{name: "read_file", readOnly: true, result: "contents"},
		fakeTool{name: "terminal", readOnly: true, result: "package src"},
	)
	turns := []stubllm.Turn{
		toolCallTurn("l1", "list_dir", `{"path":"/work"}`),
		toolCallTurn("r1", "read_file", `{"path":"/work/MIGRATION.md"}`),
	}
	for i := range 7 {
		turns = append(turns, toolCallTurn(fmt.Sprintf("t%d", i), "terminal", fmt.Sprintf(`{"command":"cat src/part%d.go"}`, i)))
	}
	explored := len(turns)
	turns = append(turns, thinkingOnlyScript(), contentTurn("migration done"))
	responder := scriptedResponder(t, turns...)
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	res := runExchange(t, a, "migrate the event schema")

	if res.Status != domain.StatusExchangeComplete || res.Faulted {
		t.Errorf("StepResult = {Status:%q Faulted:%v}, want {Status:%q Faulted:false}",
			res.Status, res.Faulted, domain.StatusExchangeComplete)
	}
	if errs := errorEvents(sink.events); len(errs) != 0 {
		t.Errorf("ErrorEvents = %v, want none — the recovery retried the empty reply", errs)
	}
	if n := guardFireCountFor(sink.events, guardEmptyResponseRecovery); n != 1 {
		t.Errorf("empty-response recovery fired %d times, want 1", n)
	}
	if got, want := responder.calls(), explored+2; got != want {
		t.Errorf("provider was called %d times, want %d (the exploration, the empty reply, one retry)", got, want)
	}
	if me, ok := lastMessageEvent(sink.events); !ok || me.Text != "migration done" {
		t.Errorf("final MessageEvent = %+v (ok=%v), want %q", me, ok, "migration done")
	}
}

// TestEmptyReplyFaultNamesWhatRecoveryDid pins the clause the empty-reply fault ends with
// (empty-recovery-terminal-reads): the same finish reason reads the same whether recovery never
// fired or ran out, so the fault names which. The count is the recovery retries the Turn HONOURED —
// a firing booked once the shared post-response retry budget is spent counts for nothing — and a
// recovery that fired only after another reaction spent that budget had no retry left.
func TestEmptyReplyFaultNamesWhatRecoveryDid(t *testing.T) {
	// spendRetries arms a reaction that asks for a re-stream on each of the first three replies it
	// sees — the other retry guard that shares the Turn's post-response budget with the recovery.
	spendRetries := func(cfg *domain.Config) {
		calls := 0
		cfg.Reactions = []domain.Reaction{scriptedRetryReaction(&calls, "retry 1", "retry 2", "retry 3")}
	}
	tests := []struct {
		name         string
		configure    func(*domain.Config)
		turns        []stubllm.Turn
		wantRequests int
		wantFirings  int
		wantClause   string
	}{
		{
			name:         "recovery switched off did not fire",
			configure:    func(cfg *domain.Config) { cfg.Floor.DisableEmptyResponseRecovery = true },
			turns:        []stubllm.Turn{emptyScript()},
			wantRequests: 1,
			wantFirings:  0,
			wantClause:   " — empty-response recovery did not fire",
		},
		{
			name:         "an always-empty reasoning model spends every retry",
			turns:        []stubllm.Turn{{Reasoning: "the user asked for a summary; I should start by...", Repeat: true}},
			wantRequests: maxPostResponseRetries + 1,
			wantFirings:  maxPostResponseRetries + 1,
			wantClause:   " — empty-response recovery retried 3 times",
		},
		{
			name:         "one honoured retry, then the budget runs out under another reaction",
			configure:    spendRetries,
			turns:        []stubllm.Turn{emptyScript(), contentTurn("draft one"), contentTurn("draft two"), emptyScript()},
			wantRequests: maxPostResponseRetries + 1,
			wantFirings:  2,
			wantClause:   " — empty-response recovery retried once",
		},
		{
			name:         "another reaction spent the budget first",
			configure:    spendRetries,
			turns:        []stubllm.Turn{contentTurn("draft one"), contentTurn("draft two"), contentTurn("draft three"), emptyScript()},
			wantRequests: maxPostResponseRetries + 1,
			wantFirings:  1,
			wantClause:   " — empty-response recovery had no retry left",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
			if tc.configure != nil {
				tc.configure(&cfg)
			}
			responder := scriptedResponder(t, tc.turns...)
			a, err := newAgent(cfg, responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}

			res := runExchange(t, a, "summarize the repository")

			if res.Status != domain.StatusExchangeComplete || !res.Faulted {
				t.Errorf("StepResult = {Status:%q Faulted:%v}, want {Status:%q Faulted:true}",
					res.Status, res.Faulted, domain.StatusExchangeComplete)
			}
			errs := errorEvents(sink.events)
			if len(errs) != 1 {
				t.Fatalf("ErrorEvents = %d (%v), want exactly 1", len(errs), errs)
			}
			want := "upstream returned an empty reply (finish: stop)" + tc.wantClause
			if errs[0].Source != "loop" || errs[0].Err != want {
				t.Errorf("ErrorEvent = {Source:%q Err:%q}, want {Source:%q Err:%q}",
					errs[0].Source, errs[0].Err, "loop", want)
			}
			if got := responder.calls(); got != tc.wantRequests {
				t.Errorf("provider was called %d times, want %d", got, tc.wantRequests)
			}
			if got := guardFireCountFor(sink.events, guardEmptyResponseRecovery); got != tc.wantFirings {
				t.Errorf("empty-response recovery fired %d times, want %d", got, tc.wantFirings)
			}
		})
	}
}

// cutOffScript is a stream that reasons and is then cut off mid-thought — the shape the 2026-08-12
// incident produces now that the engine states a ceiling: reasoning, not one visible token, and a
// finish reason of "length".
func cutOffScript() stubllm.Turn {
	return stubllm.Turn{
		Reasoning:    "let me enumerate every file in the repository before I answer...",
		FinishReason: "length",
	}
}

// TestCutOffReplyNamesTheOutputCap pins the honest failure for the incident this branch exists for
// (ADR 0046): a reply that reasoned itself into the engine's OWN ceiling is not "an empty reply"
// — the model answered at length and apogee stopped it — so the fault names the cap, the remedy
// key, and what the reasoning cost, while failing the Turn exactly as every other empty reply does.
// The depth arm pins that this reading is not the main agent's alone: a CHILD that reasons itself
// silent is the run whose spend a parent most needs named, and the delegate wording (which reports
// no number) must not claim it just because the reply came from depth 1. The reasoning rows script
// TWO cut-off replies because a reasoning reply is re-sent once at the same cap before it faults
// (apogee-tfp), and the fault then names the cap it was retried at too; the no-reasoning row is
// never retried and keeps the one call and the plain remedy.
func TestCutOffReplyNamesTheOutputCap(t *testing.T) {
	tests := []struct {
		name          string
		depth         int
		scripts       []stubllm.Turn
		wantReasoning bool
	}{
		{
			name:          "a reply cut off mid-reasoning reports what it spent",
			scripts:       []stubllm.Turn{cutOffScript(), cutOffScript()},
			wantReasoning: true,
		},
		{
			name:          "a cut-off reply with no reasoning at all still names the cap",
			scripts:       []stubllm.Turn{{FinishReason: "length"}},
			wantReasoning: false,
		},
		{
			name:          "a delegate cut off mid-reasoning reports what it spent too",
			depth:         1,
			scripts:       []stubllm.Turn{cutOffScript(), cutOffScript()},
			wantReasoning: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := baseConfig(sink)
			cfg.Context.MaxContextTokens = 98304 // the incident's window: a 19,660-token derived cap
			responder := scriptedResponder(t, tc.scripts...)
			a, err := newAgent(cfg, responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			a.depth = tc.depth
			if err := a.Submit(domain.UserInput{Text: "audit the repository"}); err != nil {
				t.Fatalf("Submit: %v", err)
			}

			res, err := a.Step(context.Background())
			if err != nil {
				t.Fatalf("Step: %v", err)
			}

			if res.Status != domain.StatusExchangeComplete || !res.Faulted {
				t.Errorf("StepResult = {Status:%q Faulted:%v}, want {Status:%q Faulted:true}",
					res.Status, res.Faulted, domain.StatusExchangeComplete)
			}
			errs := errorEvents(sink.events)
			if len(errs) != 1 {
				t.Fatalf("ErrorEvents = %d (%v), want exactly 1", len(errs), errs)
			}
			if errs[0].Source != "loop" {
				t.Errorf("ErrorEvent.Source = %q, want %q", errs[0].Source, "loop")
			}
			got := errs[0].Err
			if strings.Contains(got, "empty reply") {
				t.Errorf("ErrorEvent.Err = %q, want the cut-off message, not the empty-reply one", got)
			}
			if strings.Contains(got, "a truncated answer is not a result") {
				t.Errorf("ErrorEvent.Err = %q, want the cut-off message, not the delegate one — "+
					"there is no truncated answer here and the delegate wording reports no spend", got)
			}
			if !strings.Contains(got, "19660") {
				t.Errorf("ErrorEvent.Err = %q, want it to name the cap the engine sent (19660)", got)
			}
			if !strings.Contains(got, "max-output-tokens") {
				t.Errorf("ErrorEvent.Err = %q, want it to name the key that raises the cap", got)
			}
			if spent := strings.Contains(got, "tokens of reasoning"); spent != tc.wantReasoning {
				t.Errorf("ErrorEvent.Err = %q, reasoning spend reported = %v, want %v",
					got, spent, tc.wantReasoning)
			}
			if hasEvent[domain.MessageEvent](sink.events) {
				t.Error("a MessageEvent was emitted for a Turn that produced no reply")
			}
			if got := a.conv.Len(); got != 1 {
				t.Errorf("conv.Len() = %d, want 1 — only the user message survives a faulted Turn", got)
			}
			// Only a reply that reasoned is re-sent — once, at the cap it was sent with — and only
			// then does the fault name the retry's cap; the no-reasoning row is one call and no such
			// clause.
			reqs := responder.requests()
			if got := len(reqs); got != len(tc.scripts) {
				t.Fatalf("provider was called %d times, want %d", got, len(tc.scripts))
			}
			retriedTail := fmt.Sprintf(cappedReplyRetriedTail, 19660)
			if tc.wantReasoning {
				if sent := reqs[1].Sampling.MaxTokens; sent == nil || *sent != 19660 {
					t.Errorf("retry max_tokens = %v, want the cap the first request sent (%d)", sent, 19660)
				}
				if !strings.HasSuffix(got, retriedTail) {
					t.Errorf("ErrorEvent.Err = %q, want it to end with %q", got, retriedTail)
				}
			} else if strings.Contains(got, "retried once") {
				t.Errorf("ErrorEvent.Err = %q, claims a retry the no-reasoning reply never ran", got)
			}
		})
	}
}

// TestCappedReasoningReplyRetriesOnceAtTheSentCap pins the remedy the 30a3b2df incident asked for:
// a reasoning reply the engine's own cap cut off before its first visible token is re-sent once,
// identical, at the very cap the first request carried — the loop's derived cap or a pre-request
// Reaction's own, never a raised one (ADR 0046 amend-1212: 4 of 5 benchmark retries fit the
// original cap) — and a reply that arrives on the retry commits with no fault at all. The
// StreamResetEvent is what tells a streaming Driver the first attempt's reasoning is superseded.
func TestCappedReasoningReplyRetriesOnceAtTheSentCap(t *testing.T) {
	tests := []struct {
		name      string
		reactions []domain.Reaction
		wantCap   int
	}{
		{name: "the loop's derived cap", wantCap: 19660},
		{name: "a pre-request Reaction's cap", reactions: []domain.Reaction{cappingReaction(77)}, wantCap: 77},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := baseConfig(sink)
			cfg.Context.MaxContextTokens = 98304 // a 19,660-token derived cap
			cfg.Reactions = tc.reactions
			responder := scriptedResponder(t, cutOffScript(), contentTurn("the audit found 14 issues"))

			a := driveExchange(t, cfg, responder, "audit the repository")

			reqs := responder.requests()
			if len(reqs) != 2 {
				t.Fatalf("provider was called %d times, want 2 (the capped reply and its one retry)", len(reqs))
			}
			for i, r := range reqs {
				if sent := r.Sampling.MaxTokens; sent == nil || *sent != tc.wantCap {
					t.Errorf("request %d max_tokens = %v, want %d — the retry re-sends the cap the first request sent",
						i, sent, tc.wantCap)
				}
			}
			if got := countEvents[domain.StreamResetEvent](sink.events); got != 1 {
				t.Errorf("StreamResetEvents = %d, want 1 — the retry supersedes the first attempt's reasoning", got)
			}
			if errs := errorEvents(sink.events); len(errs) != 0 {
				t.Errorf("ErrorEvents = %v, want none — the retry answered", errs)
			}
			if me, ok := lastMessageEvent(sink.events); !ok || me.Text != "the audit found 14 issues" {
				t.Errorf("final MessageEvent = %+v (ok=%v), want the retry's answer", me, ok)
			}
			if got := a.conv.Len(); got != 2 {
				t.Errorf("conv.Len() = %d, want 2 (user + the answer the retry produced)", got)
			}
		})
	}
}

// TestCappedReasoningReplyFaultsNamingTheSentCap pins the give-up: a second cut-off after the one
// retry faults the Turn as every empty capped reply always did, and the fault's last clause now says
// what the loop did about it — retried once, at the cap the request was sent with — in place of the
// 2026-09-15 wording that left the retry to the reader ("a retry may succeed on a reasoning model").
// The remedy key and the reasoning spend stay ahead of it.
func TestCappedReasoningReplyFaultsNamingTheSentCap(t *testing.T) {
	sink := &recordingSink{}
	cfg := baseConfig(sink)
	cfg.Context.MaxContextTokens = 98304
	responder := scriptedResponder(t, cutOffScript(), cutOffScript())

	a := driveExchange(t, cfg, responder, "audit the repository")

	errs := errorEvents(sink.events)
	if len(errs) != 1 {
		t.Fatalf("ErrorEvents = %d (%v), want exactly 1", len(errs), errs)
	}
	got := errs[0].Err
	wantTail := " — raise max-output-tokens: for this server or narrow the task" +
		fmt.Sprintf(cappedReplyRetriedTail, 19660)
	if !strings.HasSuffix(got, wantTail) {
		t.Errorf("ErrorEvent.Err = %q, want it to end with %q", got, wantTail)
	}
	if strings.Contains(got, "a retry may succeed") {
		t.Errorf("ErrorEvent.Err = %q, still leaves to the reader the retry the loop now runs", got)
	}
	if !strings.Contains(got, "tokens of reasoning") {
		t.Errorf("ErrorEvent.Err = %q, want the reasoning spend kept ahead of the retried clause", got)
	}
	if got := len(responder.requests()); got != 2 {
		t.Errorf("provider was called %d times, want 2 — one retry, never a second", got)
	}
	if got := a.conv.Len(); got != 1 {
		t.Errorf("conv.Len() = %d, want 1 — only the user message survives a faulted Turn", got)
	}
}

// TestCapRetryLatchIsSeparateFromTheReStreamLatch pins that the cap retry has its own budget: a
// Turn that spent a re-stream of its budget on a blip still gets its one cap retry, and the two
// together cost exactly two StreamResetEvents and three provider calls — neither the re-stream
// counter nor the cap latch pays for the other's remedy.
func TestCapRetryLatchIsSeparateFromTheReStreamLatch(t *testing.T) {
	sink := &recordingSink{}
	cfg := baseConfig(sink)
	cfg.Context.MaxContextTokens = 98304
	responder := scriptedResponder(t,
		retryableErrorTurn(transientFaultMsg), // the blip spends one re-stream of the budget
		cutOffScript(),                        // the capped reasoning reply spends the cap retry
		contentTurn("answered on the third pass"),
	)

	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	shortRestreamHoldoff(t, a)
	if err := a.Submit(domain.UserInput{Text: "audit the repository"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	if got := len(responder.requests()); got != 3 {
		t.Fatalf("provider was called %d times, want 3 (blip, capped reply, cap retry)", got)
	}
	if got := countEvents[domain.StreamResetEvent](sink.events); got != 2 {
		t.Errorf("StreamResetEvents = %d, want 2 — one per latch spent", got)
	}
	if errs := errorEvents(sink.events); len(errs) != 0 {
		t.Errorf("ErrorEvents = %v, want none — both remedies recovered", errs)
	}
	if me, ok := lastMessageEvent(sink.events); !ok || me.Text != "answered on the third pass" {
		t.Errorf("final MessageEvent = %+v (ok=%v), want the recovered answer", me, ok)
	}
	if got := a.conv.Len(); got != 2 {
		t.Errorf("conv.Len() = %d, want 2 (user + the recovered answer)", got)
	}
}

// TestCappedReplyWithoutReasoningDoesNotRetry pins the trigger's reasoning clause: a capped reply
// that never reasoned gives the loop no ground to expect a different spend on a second pass, so it
// is not re-sent — one provider call, no StreamResetEvent, and a fault that claims no retry.
func TestCappedReplyWithoutReasoningDoesNotRetry(t *testing.T) {
	sink := &recordingSink{}
	cfg := baseConfig(sink)
	cfg.Context.MaxContextTokens = 98304
	responder := scriptedResponder(t, stubllm.Turn{FinishReason: "length"})

	driveExchange(t, cfg, responder, "audit the repository")

	if got := len(responder.requests()); got != 1 {
		t.Errorf("provider was called %d times, want 1 — no reasoning, no retry", got)
	}
	if got := countEvents[domain.StreamResetEvent](sink.events); got != 0 {
		t.Errorf("StreamResetEvents = %d, want 0", got)
	}
	errs := errorEvents(sink.events)
	if len(errs) != 1 {
		t.Fatalf("ErrorEvents = %d (%v), want exactly 1", len(errs), errs)
	}
	if strings.Contains(errs[0].Err, "retried once") {
		t.Errorf("ErrorEvent.Err = %q, claims a retry that never ran", errs[0].Err)
	}
	if !strings.HasSuffix(errs[0].Err, "narrow the task") {
		t.Errorf("ErrorEvent.Err = %q, want it to end at the remedy", errs[0].Err)
	}
}

// cappedWithTextScript is a stream that answers at length and is cut off mid-sentence: visible
// text present, no tool call, finish reason "length". It is the shape the 2026-08-25 delegate
// incident produced — an answer that LOOKS complete to whoever reads only the tokens.
func cappedWithTextScript() stubllm.Turn {
	return stubllm.Turn{
		Text:         "the audit found 14 issues; the first is that the parser",
		FinishReason: "length",
	}
}

// TestCappedReplyWithTextFaultsOnlyOnADelegate pins the depth split the delegate rule introduces.
// At depth 0 a truncated reply commits exactly as it always did — the human reading it can see the
// cut and ask for the rest. At depth > 0 it faults instead, because the reader is the parent MODEL:
// it receives one tool result with no cut to see, and on 2026-08-25 accepted 223K characters of
// half-finished audit as a delegation's finding.
func TestCappedReplyWithTextFaultsOnlyOnADelegate(t *testing.T) {
	tests := []struct {
		name      string
		depth     int
		wantFault bool
	}{
		{name: "a delegate's truncated answer is not a result", depth: 1, wantFault: true},
		{name: "the main agent's truncated answer still commits", depth: 0, wantFault: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := baseConfig(sink)
			cfg.Context.MaxContextTokens = 98304 // the incident's window: a 19,660-token derived cap
			responder := scriptedResponder(t, cappedWithTextScript())
			a, err := newAgent(cfg, responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			a.depth = tc.depth
			if err := a.Submit(domain.UserInput{Text: "audit the repository"}); err != nil {
				t.Fatalf("Submit: %v", err)
			}

			res, err := a.Step(context.Background())
			if err != nil {
				t.Fatalf("Step: %v", err)
			}

			if res.Status != domain.StatusExchangeComplete || res.Faulted != tc.wantFault {
				t.Errorf("StepResult = {Status:%q Faulted:%v}, want {Status:%q Faulted:%v}",
					res.Status, res.Faulted, domain.StatusExchangeComplete, tc.wantFault)
			}
			errs := errorEvents(sink.events)
			if !tc.wantFault {
				if len(errs) != 0 {
					t.Fatalf("ErrorEvents = %v, want none — depth 0 is untouched by the delegate rule", errs)
				}
				if got := a.conv.Len(); got != 2 {
					t.Errorf("conv.Len() = %d, want 2 (the user message + the committed reply)", got)
				}
				return
			}
			if len(errs) != 1 {
				t.Fatalf("ErrorEvents = %d (%v), want exactly 1", len(errs), errs)
			}
			want := fmt.Sprintf(cappedDelegateReplyErrFmt, 19660)
			if errs[0].Source != "loop" || errs[0].Err != want {
				t.Errorf("ErrorEvent = {Source:%q Err:%q}, want {Source:%q Err:%q}",
					errs[0].Source, errs[0].Err, "loop", want)
			}
			if got := a.conv.Len(); got != 1 {
				t.Errorf("conv.Len() = %d, want 1 — the truncated text is discarded, never committed", got)
			}
			// The rule changes what is JUDGED, not what a fault does: still no retry.
			if got := len(responder.requests()); got != 1 {
				t.Errorf("provider was called %d times, want 1 (the rule re-requests nothing)", got)
			}
		})
	}
}

// The cap retry on a user tail re-sends the first request's messages unchanged: no retry path adds
// anything to a capped reasoning-only reply's request.
func TestCapRetryResendsTheIdenticalRequest(t *testing.T) {
	sink := &recordingSink{}
	cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
	responder := scriptedResponder(t,
		cutOffScript(),
		toolCallTurn("c1", "read_file", `{"path":"a.go"}`),
		contentTurn("done"),
	)
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	runExchange(t, a, "audit the repository")

	reqs := responder.requests()
	if len(reqs) != 3 {
		t.Fatalf("provider was called %d times, want 3", len(reqs))
	}
	if first, retried := reqs[0].Messages, reqs[1].Messages; !reflect.DeepEqual(retried, first) {
		t.Errorf("retried request = %+v, want the first request's messages %+v", retried, first)
	}
}

// ladderLines are the two lines floor.EmptyRetryLine sends on a later recovery retry, read off the
// floor function itself so the test never copies their wording: write is drawn by a menu offering
// write_file over a conversation with no write, act by the same menu after a write_file call.
func ladderLines(t *testing.T) (write, act string) {
	t.Helper()
	menu := []domain.ToolDef{{Name: "read_file"}, {Name: "write_file"}}
	ask := domain.Message{Role: domain.RoleUser, Content: "please implement the parser"}
	wrote := domain.Message{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c1", Tool: "write_file"}}}
	line := func(history ...domain.Message) string {
		resp := domain.NewResponse("", "", nil, domain.FinishStop, domain.NewRequest("m", history, menu, domain.Budget{}, 0).View())
		resp.SetEmptyRetries(1)
		got, _, ok := floor.EmptyRetryLine(resp)
		if !ok {
			t.Fatalf("floor.EmptyRetryLine fired no line on a later retry")
		}
		return got
	}
	return line(ask), line(ask, wrote)
}

// countIn counts s across every message of a wire request.
func countIn(msgs []stubllm.Message, s string) int {
	n := 0
	for _, m := range msgs {
		n += strings.Count(m.Content, s)
	}
	return n
}

// TestEmptyReplyRecoveryLadder drives an always-empty reasoning model through the Turn's three
// recovery retries and asserts what each retry injected. With `empty-retry-ladder` off every retry
// sends the completion-check nudge; with it on the first still does and the second and third send
// the write-first-file line when nothing has been written, else the next-tool-call line.
func TestEmptyReplyRecoveryLadder(t *testing.T) {
	write, act := ladderLines(t)
	alwaysEmpty := stubllm.Turn{Reasoning: "the user asked for a parser; I should start by...", Repeat: true}

	tests := []struct {
		name   string
		ladder bool
		turns  []stubllm.Turn
		want   [3]string // the text each of the three retries injects
	}{
		{name: "key off sends the nudge every time", turns: []stubllm.Turn{alwaysEmpty},
			want: [3]string{wave1Nudge, wave1Nudge, wave1Nudge}},
		{name: "key on with no writes asks for the first file", ladder: true, turns: []stubllm.Turn{alwaysEmpty},
			want: [3]string{wave1Nudge, write, write}},
		{name: "key on after a write asks for the next tool call", ladder: true,
			turns: []stubllm.Turn{toolCallTurn("c1", "write_file", `{"path":"parser.go","content":"x"}`), alwaysEmpty},
			want:  [3]string{wave1Nudge, act, act}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := configWithTools(sink,
				fakeTool{name: "read_file", readOnly: true, result: "contents"},
				fakeTool{name: "write_file", result: "wrote parser.go"})
			cfg.EmptyRetryLadder = tc.ladder
			responder := scriptedResponder(t, tc.turns...)
			a, err := newAgent(cfg, responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}

			runExchange(t, a, "please implement the parser")

			reqs := responder.requests()
			if len(reqs) < 4 {
				t.Fatalf("provider was called %d times, want the first reply and three retries", len(reqs))
			}
			retries := reqs[len(reqs)-3:]
			before := reqs[len(reqs)-4].Messages
			for i, want := range tc.want {
				msgs := retries[i].Messages
				for _, line := range []string{wave1Nudge, write, act} {
					wantDelta := 0
					if line == want {
						wantDelta = 1
					}
					if got := countIn(msgs, line) - countIn(before, line); got != wantDelta {
						t.Errorf("retry %d added %d of %q, want %d: %+v", i+1, got, line, wantDelta, msgs)
					}
				}
				before = msgs
			}
		})
	}
}

// recoveryDetails lists, in order, the Detail of every reaction_fired event booked for the
// empty-response recovery.
func recoveryDetails(events []domain.Event) []string {
	var details []string
	for _, e := range events {
		if re, ok := e.(domain.ReactionFiredEvent); ok && re.Reaction == guardEmptyResponseRecovery {
			details = append(details, re.Detail)
		}
	}
	return details
}

// TestEmptyReplyRecoveryNamesTheRetryText pins what every empty-response recovery firing books as
// its Detail (retry-text-missing-trace): the id of the text that retry sent, so a bench reading
// reaction_fired can tell the completion-check nudge from the two ladder lines. An always-empty
// reasoning model fires the guard four times — the Turn's three honoured retries and the fourth
// past the retry budget — and the unhonoured fourth names its text too.
func TestEmptyReplyRecoveryNamesTheRetryText(t *testing.T) {
	alwaysEmpty := stubllm.Turn{Reasoning: "the user asked for a parser; I should start by...", Repeat: true}

	tests := []struct {
		name   string
		ladder bool
		turns  []stubllm.Turn
		want   []string
	}{
		{name: "key off names the nudge every time", turns: []stubllm.Turn{alwaysEmpty},
			want: []string{floor.EmptyRetryNudge, floor.EmptyRetryNudge, floor.EmptyRetryNudge, floor.EmptyRetryNudge}},
		{name: "key on with no writes names the write line", ladder: true, turns: []stubllm.Turn{alwaysEmpty},
			want: []string{floor.EmptyRetryNudge, floor.EmptyRetryLadderWrite, floor.EmptyRetryLadderWrite, floor.EmptyRetryLadderWrite}},
		{name: "key on after a write names the act line", ladder: true,
			turns: []stubllm.Turn{toolCallTurn("c1", "write_file", `{"path":"parser.go","content":"x"}`), alwaysEmpty},
			want:  []string{floor.EmptyRetryNudge, floor.EmptyRetryLadderAct, floor.EmptyRetryLadderAct, floor.EmptyRetryLadderAct}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := configWithTools(sink,
				fakeTool{name: "read_file", readOnly: true, result: "contents"},
				fakeTool{name: "write_file", result: "wrote parser.go"})
			cfg.EmptyRetryLadder = tc.ladder
			responder := scriptedResponder(t, tc.turns...)
			a, err := newAgent(cfg, responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}

			runExchange(t, a, "please implement the parser")

			if got := recoveryDetails(sink.events); !slices.Equal(got, tc.want) {
				t.Errorf("empty-response recovery firings booked Detail %q, want %q", got, tc.want)
			}
		})
	}
}
