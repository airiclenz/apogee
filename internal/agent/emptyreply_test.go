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

// The reasoning carry (`retry-carries-reasoning`; the 2026-12-12 bench plan, item 4): both
// reasoning-only retries — the cap retry and the empty-response recovery — carry the tail of the
// reasoning the discarded reply spent, placed by the tail's role, and only the newest. Every state
// below is driven three ways: the key on; the key off, where each retry sends the bytes it sent
// before the key existed; and the key on with Bypass switched on through SetReactions after
// construction, which turns the accessor off at the next retry.

// carryState is one of the three ways the carry tests drive the key.
type carryState struct {
	name        string
	key         bool
	bypassAfter bool
	wantCarry   bool
}

var carryStates = []carryState{
	{name: "key on carries the reasoning", key: true, wantCarry: true},
	{name: "key off sends today's request", key: false},
	{name: "Bypass switched on after construction stops the carry", key: true, bypassAfter: true},
}

// newCarryAgent builds an Agent with the carry key as st sets it, switching Bypass on through
// SetReactions after construction when st asks.
func newCarryAgent(t *testing.T, cfg domain.Config, responder *scriptedUpstream, st carryState) *Agent {
	t.Helper()
	cfg.RetryCarriesReasoning = st.key
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if st.bypassAfter {
		gen := a.Generation()
		gen.Bypass = true
		if err := a.SetReactions(gen); err != nil {
			t.Fatalf("SetReactions(Bypass on): %v", err)
		}
	}
	return a
}

// wantedCarry is the fence a retry of a reply that reasoned thinking carries: the engine note on
// the reasoning-carry topic holding floor.ReasoningCarry's text.
func wantedCarry(thinking string) string {
	return domain.RenderEngineNote(reasoningCarryTopic, floor.ReasoningCarry(thinking))
}

// carryFences counts the reasoning-carry fences across every message of a wire request.
func carryFences(msgs []stubllm.Message) int {
	n := 0
	for _, m := range msgs {
		n += strings.Count(m.Content, domain.EngineNoteFencePrefix+reasoningCarryTopic+"]")
	}
	return n
}

// The cap retry on a user tail: with the key on the re-sent request carries the carry as a
// note-only user message immediately before the opening ask; otherwise it is the first request's
// messages, unchanged.
func TestCapRetryCarriesTheReasoningOnAUserTail(t *testing.T) {
	for _, st := range carryStates {
		t.Run(st.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
			responder := scriptedResponder(t,
				cutOffScript(),
				toolCallTurn("c1", "read_file", `{"path":"a.go"}`),
				contentTurn("done"),
			)
			a := newCarryAgent(t, cfg, responder, st)

			runExchange(t, a, "audit the repository")

			reqs := responder.requests()
			if len(reqs) != 3 {
				t.Fatalf("provider was called %d times, want 3", len(reqs))
			}
			first, retried := reqs[0].Messages, reqs[1].Messages
			if !st.wantCarry {
				if !reflect.DeepEqual(retried, first) {
					t.Errorf("retried request = %+v, want the first request's messages %+v", retried, first)
				}
				return
			}
			carry := wireMessageIndex(retried, "user", wantedCarry(cutOffScript().Reasoning))
			ask := wireMessageIndex(retried, "user", "audit the repository")
			if carry < 0 || ask != carry+1 || ask != len(retried)-1 {
				t.Errorf("retried request = %+v, want the carry as a user message immediately before the closing ask", retried)
			}
			if got := len(retried); got != len(first)+1 {
				t.Errorf("retried request holds %d messages, want %d — the first request's plus the carry", got, len(first)+1)
			}
		})
	}
}

// The empty-response recovery on a tool-result tail: with the key on the retried request carries
// the carry as an engine note on that tool result — never in the system message — and otherwise
// the completion-check nudge, folded where it always was.
func TestEmptyReplyRecoveryCarriesTheReasoningOnAToolTail(t *testing.T) {
	for _, st := range carryStates {
		t.Run(st.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
			responder := scriptedResponder(t,
				toolCallTurn("c1", "read_file", `{"path":"a.go"}`),
				thinkingOnlyScript(),
				contentTurn("done"),
			)
			a := newCarryAgent(t, cfg, responder, st)

			runExchange(t, a, "please implement the parser")

			reqs := responder.requests()
			if len(reqs) != 3 {
				t.Fatalf("provider was called %d times, want 3", len(reqs))
			}
			if !hasGuardFire(sink.events, guardEmptyResponseRecovery, guardActionRetry) {
				t.Error("no ReactionFiredEvent for the empty-response recovery")
			}
			retried := reqs[2].Messages
			tail := retried[len(retried)-1]
			carry := wantedCarry(thinkingOnlyScript().Reasoning)
			if !st.wantCarry {
				if carryFences(retried) != 0 {
					t.Errorf("retried request carries the reasoning with the accessor off: %+v", retried)
				}
				if !strings.Contains(retried[0].Content, wave1Nudge) {
					t.Errorf("retried request = %+v, want the completion-check nudge where it always went", retried)
				}
				return
			}
			if tail.Role != "tool" || !strings.HasSuffix(tail.Content, carry) {
				t.Errorf("retried tail = %+v, want the tool result ending on the carry note %q", tail, carry)
			}
			if carryFences(retried) != 1 {
				t.Errorf("retried request carries %d carries, want 1: %+v", carryFences(retried), retried)
			}
			for _, m := range retried {
				if m.Role == "system" && strings.Contains(m.Content, floor.ReasoningCarry(thinkingOnlyScript().Reasoning)) {
					t.Errorf("the reasoning reached the system message: %q", m.Content)
				}
				if strings.Contains(m.Content, wave1Nudge) {
					t.Errorf("the carry was sent beside the nudge: %q", m.Content)
				}
			}
		})
	}
}

// With the key on but a reply that never reasoned, recovery has nothing to carry: the nudge goes
// out exactly as it does with the key off.
func TestEmptyReplyRecoveryWithoutReasoningSendsTheNudgeUnderTheCarryKey(t *testing.T) {
	sink := &recordingSink{}
	cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
	responder := scriptedResponder(t, emptyScript(), contentTurn("recovered"))
	a := newCarryAgent(t, cfg, responder, carryStates[0])

	runExchange(t, a, "please implement the parser")

	second := responder.requests()[1].Messages
	if wireMessageIndex(second, "user", wave1Nudge) < 0 {
		t.Errorf("retried request does not carry the completion-check nudge verbatim: %+v", second)
	}
	if carryFences(second) != 0 {
		t.Errorf("retried request carries a reasoning carry for a reply that never reasoned: %+v", second)
	}
}

// placeReasoningCarry places the carry by the tail's role and keeps the retried reply's View on
// the real ask: an engine note on a tool result (ahead of a wrap-up directive, which stays last),
// a user message before the opening ask on a user tail, and one appended after an assistant tail.
func TestPlaceReasoningCarry_PlacesByTailRole(t *testing.T) {
	ask := domain.Message{Role: domain.RoleUser, Content: "please implement the parser"}
	call := domain.Message{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c1", Tool: "read_file"}}}
	result := domain.Message{Role: domain.RoleTool, Content: "contents", ToolCallID: "c1"}
	draft := domain.Message{Role: domain.RoleAssistant, Content: "half a reply"}
	const thinking = "next I write parser.go"
	carry := floor.ReasoningCarry(thinking)
	note := domain.RenderEngineNote(reasoningCarryTopic, carry)

	tests := []struct {
		name     string
		history  []domain.Message
		wrapUp   bool
		wantLast func(msgs []domain.Message) bool
	}{
		{name: "tool tail", history: []domain.Message{ask, call, result},
			wantLast: func(msgs []domain.Message) bool {
				return len(msgs) == 3 && msgs[2].Content == "contents"+note
			}},
		{name: "tool tail under a wrap-up directive", history: []domain.Message{ask, call, result}, wrapUp: true,
			wantLast: func(msgs []domain.Message) bool {
				return len(msgs) == 3 &&
					msgs[2].Content == "contents"+note+domain.RenderEngineNote(wrapUpNoteTopic, "report back now")
			}},
		{name: "user tail", history: []domain.Message{ask},
			wantLast: func(msgs []domain.Message) bool {
				return len(msgs) == 2 && msgs[0].Role == domain.RoleUser && msgs[0].Content == note && msgs[1].Content == ask.Content
			}},
		{name: "assistant tail", history: []domain.Message{ask, call, result, draft},
			wantLast: func(msgs []domain.Message) bool {
				return len(msgs) == 5 && msgs[4].Role == domain.RoleUser && msgs[4].Content == note
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := domain.NewRequest(testModel, tc.history, nil, domain.Budget{}, 1)
			if tc.wrapUp && !req.NoteOnTail(wrapUpNoteTopic, "report back now") {
				t.Fatal("NoteOnTail(wrap-up) = false on a tool-result tail")
			}
			resp := domain.NewResponse("", thinking, nil, domain.FinishLength, req.View())

			placeReasoningCarry(req, resp, carry)

			msgs := req.State().Messages
			if !tc.wantLast(msgs) {
				t.Errorf("request = %+v, want the carry placed for a %s", msgs, tc.name)
			}
			if last, _, ok := req.View().Conversation().LastUser(); !ok || last.Content != ask.Content {
				t.Errorf("View LastUser = %q (ok=%v), want the real ask", last.Content, ok)
			}
		})
	}
}

// Both reasoning-only retries in one Turn, in both orders: the Turn does not end on either, and
// the request the answer comes back to holds exactly one carry — the newest reply's.
func TestCapRetryAndRecoveryCarryOnlyTheNewestReasoning(t *testing.T) {
	capped := func(r string) stubllm.Turn { return stubllm.Turn{Reasoning: r, FinishReason: "length"} }
	silent := func(r string) stubllm.Turn { return stubllm.Turn{Reasoning: r} }
	tests := []struct {
		name          string
		first, second stubllm.Turn
	}{
		{name: "cap retry, then recovery", first: capped("first: list the files"), second: silent("second: write parser.go")},
		{name: "recovery, then cap retry", first: silent("first: list the files"), second: capped("second: write parser.go")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
			responder := scriptedResponder(t, tc.first, tc.second, contentTurn("done"))
			a := newCarryAgent(t, cfg, responder, carryStates[0])

			res := runExchange(t, a, "please implement the parser")

			if res.Faulted || len(errorEvents(sink.events)) != 0 {
				t.Fatalf("the Turn faulted (%v): %v", res.Faulted, errorEvents(sink.events))
			}
			if me, ok := lastMessageEvent(sink.events); !ok || me.Text != "done" {
				t.Errorf("final MessageEvent = %+v (ok=%v), want the answer after both retries", me, ok)
			}
			reqs := responder.requests()
			if len(reqs) != 3 {
				t.Fatalf("provider was called %d times, want 3", len(reqs))
			}
			last := reqs[2].Messages
			if n := carryFences(last); n != 1 {
				t.Errorf("last request carries %d carries, want exactly 1: %+v", n, last)
			}
			if wireMessageIndex(last, "user", wantedCarry(tc.second.Reasoning)) < 0 {
				t.Errorf("last request = %+v, want the newest reply's carry", last)
			}
		})
	}
}

// A cap retry's carry rides the alternation's newest tool result, and the tool-loop breaker's
// result key stops at it: A-B-A-B on identical results still draws the loop-break directive.
func TestCapRetryCarryKeepsTheLoopBreakerAlternation(t *testing.T) {
	sink := &recordingSink{}
	cfg := configWithTools(sink,
		fakeTool{name: "alpha", readOnly: true, result: "same"},
		fakeTool{name: "beta", readOnly: true, result: "other"},
	)
	responder := scriptedResponder(t,
		toolCallTurn("c1", "alpha", `{}`),
		toolCallTurn("c2", "beta", `{}`),
		toolCallTurn("c3", "alpha", `{}`),
		cutOffScript(),
		toolCallTurn("c4", "beta", `{}`),
		contentTurn("done"),
	)
	a := newCarryAgent(t, cfg, responder, carryStates[0])

	runExchange(t, a, "please implement the parser")

	reqs := responder.requests()
	if len(reqs) < 5 {
		t.Fatalf("provider was called %d times, want at least 5", len(reqs))
	}
	if n := carryFences(reqs[4].Messages); n != 1 {
		t.Errorf("cap retry request carries %d carries, want 1: %+v", n, reqs[4].Messages)
	}
	if !hasGuardFire(sink.events, guardToolLoopBreaker, guardActionRetry) {
		t.Error("no tool-loop breaker retry — the carry on the newest result parted the alternation's keys")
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
		got, ok := floor.EmptyRetryLine(resp)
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
// the write-first-file line when nothing has been written, else the next-tool-call line; with
// `retry-carries-reasoning` on as well, the first sends the carry and the later two the carry, a
// blank line and the ladder line, as the request's one carry.
func TestEmptyReplyRecoveryLadder(t *testing.T) {
	write, act := ladderLines(t)
	const reasoning = "the user asked for a parser; I should start by..."
	alwaysEmpty := stubllm.Turn{Reasoning: reasoning, Repeat: true}
	carry := floor.ReasoningCarry(reasoning)

	tests := []struct {
		name   string
		ladder bool
		carry  bool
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
		{name: "key on with the carry appends the ladder line to the carry", ladder: true, carry: true,
			turns: []stubllm.Turn{alwaysEmpty},
			want:  [3]string{carry, carry + "\n\n" + write, carry + "\n\n" + write}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := configWithTools(sink,
				fakeTool{name: "read_file", readOnly: true, result: "contents"},
				fakeTool{name: "write_file", result: "wrote parser.go"})
			cfg.EmptyRetryLadder = tc.ladder
			cfg.RetryCarriesReasoning = tc.carry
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
				if tc.carry {
					if carryFences(msgs) != 1 || countIn(msgs, domain.RenderEngineNote(reasoningCarryTopic, want)) != 1 {
						t.Errorf("retry %d = %+v, want one carry holding %q", i+1, msgs, want)
					}
					if countIn(msgs, wave1Nudge) != 0 {
						t.Errorf("retry %d sent the nudge beside the carry: %+v", i+1, msgs)
					}
					continue
				}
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
