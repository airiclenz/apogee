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
// second cut-off reaches the fault. A sixth pins the same re-send for a reply cut off after only an
// opening line of visible text: decided after the post-response Moment, sharing that latch, and cut
// again it ends the Exchange faulted with the text kept at depth 0.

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

// openingLine is the visible text of a reply cut off before its answer.
const openingLine = "Now let me write the parser."

// cappedPreambleScript is a stream that reasons at length, shows one opening line and is cut off at
// the output cap — how a tool call that did not fit reaches apogee from a server that holds a call
// back until it is whole. The reasoning alone puts the text under its share of the spend, with no
// usage reported.
func cappedPreambleScript() stubllm.Turn {
	return stubllm.Turn{
		Reasoning:    strings.Repeat("the parser needs a tokenizer, a grammar and an error type; ", 20),
		Text:         openingLine,
		FinishReason: "length",
	}
}

// assertIdenticalRequests fails unless the two requests carried the same body, byte for byte.
func assertIdenticalRequests(t *testing.T, first, resent stubllm.Request) {
	t.Helper()
	if string(first.Body) != string(resent.Body) {
		t.Errorf("re-sent request = %s, want the first request's body %s", resent.Body, first.Body)
	}
}

// TestCappedPreambleReplyIsResentOnceAndTheAnswerCommits pins the remedy for the run that ended as
// completed on an opening line (cutoff-reply-ends-run): the identical request goes out once more,
// the first text is superseded, and the answer that comes back commits with no fault. The second row
// has only the server's reported completion tokens to tell the opening line from an answer.
func TestCappedPreambleReplyIsResentOnceAndTheAnswerCommits(t *testing.T) {
	tests := []struct {
		name  string
		depth int
		cut   stubllm.Turn
	}{
		{name: "the reasoning shows the spend", cut: cappedPreambleScript()},
		{name: "only the server's usage shows the spend", cut: stubllm.Turn{
			Text: openingLine, FinishReason: "length", Usage: &stubllm.Usage{Prompt: 100, Completion: 32768}}},
		{name: "a delegate is re-sent too", depth: 1, cut: cappedPreambleScript()},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			responder := scriptedResponder(t, tc.cut, contentTurn("the parser is written"))
			a, err := newAgent(baseConfig(sink), responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			a.depth = tc.depth

			res := runExchange(t, a, "write the parser")

			if res.Faulted {
				t.Error("StepResult.Faulted = true, want false — the re-send answered")
			}
			reqs := responder.requests()
			if len(reqs) != 2 {
				t.Fatalf("provider was called %d times, want 2 (the cut-off reply and its one re-send)", len(reqs))
			}
			assertIdenticalRequests(t, reqs[0], reqs[1])
			if got := countEvents[domain.StreamResetEvent](sink.events); got != 1 {
				t.Errorf("StreamResetEvents = %d, want 1 — the re-send supersedes the opening line", got)
			}
			if errs := errorEvents(sink.events); len(errs) != 0 {
				t.Errorf("ErrorEvents = %v, want none", errs)
			}
			if got := countEvents[domain.MessageEvent](sink.events); got != 1 {
				t.Errorf("MessageEvents = %d, want 1 — the discarded opening line is never committed", got)
			}
			if me, ok := lastMessageEvent(sink.events); !ok || me.Text != "the parser is written" {
				t.Errorf("final MessageEvent = %+v (ok=%v), want the re-send's answer", me, ok)
			}
			if got := a.conv.Len(); got != 2 {
				t.Errorf("conv.Len() = %d, want 2 (user + the answer)", got)
			}
		})
	}
}

// TestCappedPreambleCutTwiceKeepsItsTextAndFaults pins the give-up. At depth 0 the text a human
// watched arrive is committed and shown first, and then the Exchange ends faulted, naming the cap
// and saying that no complete tool call arrived. A delegate commits nothing and keeps the delegate
// wording, which now says the re-send was run.
func TestCappedPreambleCutTwiceKeepsItsTextAndFaults(t *testing.T) {
	retriedTail := fmt.Sprintf(cappedReplyRetriedTail, 19660)
	tests := []struct {
		name         string
		depth        int
		wantMessages int
		wantInFault  []string
	}{
		{name: "the main agent keeps the text", wantMessages: 1, wantInFault: []string{
			"output cap apogee set (19660 tokens)", "tokens of reasoning",
			"no complete tool call arrived", "max-output-tokens:", "retried once"}},
		{name: "a delegate commits nothing", depth: 1, wantMessages: 0, wantInFault: []string{
			fmt.Sprintf(cappedDelegateReplyErrFmt, 19660), "retried once"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := baseConfig(sink)
			cfg.Context.MaxContextTokens = 98304 // a 19,660-token derived cap
			responder := scriptedResponder(t, cappedPreambleScript(), cappedPreambleScript())
			a, err := newAgent(cfg, responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			a.depth = tc.depth

			res := stepOnce(t, a, "write the parser")

			if res.Status != domain.StatusExchangeComplete || !res.Faulted {
				t.Errorf("StepResult = {Status:%q Faulted:%v}, want {Status:%q Faulted:true}",
					res.Status, res.Faulted, domain.StatusExchangeComplete)
			}
			if got := responder.calls(); got != 2 {
				t.Errorf("provider was called %d times, want 2 — one re-send, never a second", got)
			}
			errs := errorEvents(sink.events)
			if len(errs) != 1 {
				t.Fatalf("ErrorEvents = %d (%v), want exactly 1", len(errs), errs)
			}
			for _, want := range tc.wantInFault {
				if !strings.Contains(errs[0].Err, want) {
					t.Errorf("ErrorEvent.Err = %q, want it to contain %q", errs[0].Err, want)
				}
			}
			if !strings.HasSuffix(errs[0].Err, retriedTail) {
				t.Errorf("ErrorEvent.Err = %q, want it to end with %q", errs[0].Err, retriedTail)
			}
			if got := a.LastFault(); got != errs[0].Err {
				t.Errorf("LastFault() = %q, want the ErrorEvent's text %q", got, errs[0].Err)
			}
			if got := countEvents[domain.MessageEvent](sink.events); got != tc.wantMessages {
				t.Errorf("MessageEvents = %d, want %d", got, tc.wantMessages)
			}
			if got := a.conv.Len(); got != 1+tc.wantMessages {
				t.Fatalf("conv.Len() = %d, want %d", got, 1+tc.wantMessages)
			}
			if tc.wantMessages == 0 {
				return
			}
			if last := a.conv.At(a.conv.Len() - 1); last.Role != domain.RoleAssistant || last.Content != openingLine {
				t.Errorf("last message = {%s %q}, want the assistant's opening line", last.Role, last.Content)
			}
			message := slices.IndexFunc(sink.events, func(e domain.Event) bool { _, ok := e.(domain.MessageEvent); return ok })
			fault := slices.IndexFunc(sink.events, func(e domain.Event) bool { _, ok := e.(domain.ErrorEvent); return ok })
			if message > fault {
				t.Errorf("MessageEvent at %d, ErrorEvent at %d — want the text shown before the fault", message, fault)
			}
		})
	}
}

// TestCappedReplyWithVisibleSpendCommitsAtDepthZero pins what the opening-line rule must not touch:
// a capped reply whose text is long, or is most of what the reply spent, is an answer cut short. It
// commits at depth 0 as it always did, with no re-send and no fault.
func TestCappedReplyWithVisibleSpendCommitsAtDepthZero(t *testing.T) {
	tests := []struct {
		name      string
		outputCap int
		cut       stubllm.Turn
	}{
		{name: "2,000 tokens of text under a large spend", cut: stubllm.Turn{
			Text: strings.Repeat("word ", 1600), Usage: &stubllm.Usage{Completion: 32768}}},
		{name: "short text with no usage and no reasoning", cut: stubllm.Turn{Text: openingLine}},
		{name: "a 300-token pin filled with text", outputCap: 300, cut: stubllm.Turn{
			Text: strings.Repeat("word ", 200), Usage: &stubllm.Usage{Completion: 300}}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := baseConfig(sink)
			cfg.Context.MaxOutputTokens = tc.outputCap
			tc.cut.FinishReason = "length"
			responder := scriptedResponder(t, tc.cut)
			a, err := newAgent(cfg, responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}

			res := runExchange(t, a, "write the parser")

			if res.Faulted {
				t.Error("StepResult.Faulted = true, want false — a long answer cut short stands at depth 0")
			}
			if got := responder.calls(); got != 1 {
				t.Errorf("provider was called %d times, want 1", got)
			}
			if errs := errorEvents(sink.events); len(errs) != 0 {
				t.Errorf("ErrorEvents = %v, want none", errs)
			}
			if got := a.conv.Len(); got != 2 {
				t.Errorf("conv.Len() = %d, want 2 (user + the committed reply)", got)
			}
		})
	}
}

// TestCapRetryIsSpentOnceAcrossBothCutOffShapes pins the shared latch: whichever cut-off shape comes
// first spends the Turn's one re-send, and the second is judged as it stands. The config offers no
// tools, because with a menu empty-response recovery would take the reply with nothing visible.
func TestCapRetryIsSpentOnceAcrossBothCutOffShapes(t *testing.T) {
	tests := []struct {
		name         string
		turns        []stubllm.Turn
		wantMessages int
		wantInFault  string
	}{
		{name: "reasoning only, then an opening line", wantMessages: 1,
			turns:       []stubllm.Turn{cutOffScript(), cappedPreambleScript()},
			wantInFault: "no complete tool call arrived"},
		{name: "an opening line, then nothing visible", wantMessages: 0,
			turns:       []stubllm.Turn{cappedPreambleScript(), cutOffScript()},
			wantInFault: "with no visible text to show for it"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			responder := scriptedResponder(t, tc.turns...)
			a, err := newAgent(baseConfig(sink), responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}

			res := runExchange(t, a, "write the parser")

			if !res.Faulted {
				t.Error("StepResult.Faulted = false, want true")
			}
			if got := responder.calls(); got != 2 {
				t.Errorf("provider was called %d times, want 2 — the two shapes share one re-send", got)
			}
			errs := errorEvents(sink.events)
			if len(errs) != 1 {
				t.Fatalf("ErrorEvents = %d (%v), want exactly 1", len(errs), errs)
			}
			if !strings.Contains(errs[0].Err, tc.wantInFault) || !strings.Contains(errs[0].Err, "retried once") {
				t.Errorf("ErrorEvent.Err = %q, want it to contain %q and the retried clause", errs[0].Err, tc.wantInFault)
			}
			if got := countEvents[domain.MessageEvent](sink.events); got != tc.wantMessages {
				t.Errorf("MessageEvents = %d, want %d", got, tc.wantMessages)
			}
			if got := a.conv.Len(); got != 1+tc.wantMessages {
				t.Errorf("conv.Len() = %d, want %d", got, 1+tc.wantMessages)
			}
		})
	}
}

// TestCappedPreambleResendThatComesBackEmptyGoesToEmptyRecovery pins that the re-send is no dead
// end: an ordinary empty reply to it is empty-response recovery's, whose correction the third
// request carries, and the Turn goes on.
func TestCappedPreambleResendThatComesBackEmptyGoesToEmptyRecovery(t *testing.T) {
	sink := &recordingSink{}
	cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
	responder := scriptedResponder(t,
		cappedPreambleScript(),
		emptyScript(),
		toolCallTurn("c1", "read_file", `{"path":"a.go"}`),
	)
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	res := stepOnce(t, a, "please implement the parser")

	if res.Status != domain.StatusTurnComplete || !a.InExchange() {
		t.Errorf("Status = %q, InExchange = %v, want a completed Turn in an open Exchange", res.Status, a.InExchange())
	}
	reqs := responder.requests()
	if len(reqs) != 3 {
		t.Fatalf("provider was called %d times, want 3", len(reqs))
	}
	assertIdenticalRequests(t, reqs[0], reqs[1])
	if got := countIn(reqs[2].Messages, wave1Nudge); got != 1 {
		t.Errorf("the third request carries %d recovery corrections, want 1", got)
	}
	if errs := errorEvents(sink.events); len(errs) != 0 {
		t.Errorf("ErrorEvents = %v, want none", errs)
	}
}

// TestCappedPreambleAfterTwoEmptyRepliesStillGetsTheCapRetry pins the separate budgets from the
// other side: two recovery retries leave the Turn's cap retry unspent, and it re-sends the corrected
// request as it stood.
func TestCappedPreambleAfterTwoEmptyRepliesStillGetsTheCapRetry(t *testing.T) {
	sink := &recordingSink{}
	cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
	responder := scriptedResponder(t,
		emptyScript(),
		emptyScript(),
		cappedPreambleScript(),
		toolCallTurn("c1", "read_file", `{"path":"a.go"}`),
	)
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	res := stepOnce(t, a, "please implement the parser")

	if res.Status != domain.StatusTurnComplete || !a.InExchange() {
		t.Errorf("Status = %q, InExchange = %v, want a completed Turn in an open Exchange", res.Status, a.InExchange())
	}
	reqs := responder.requests()
	if len(reqs) != 4 {
		t.Fatalf("provider was called %d times, want 4", len(reqs))
	}
	assertIdenticalRequests(t, reqs[2], reqs[3])
	if errs := errorEvents(sink.events); len(errs) != 0 {
		t.Errorf("ErrorEvents = %v, want none", errs)
	}
}

// TestCappedReplyWithASalvagedCallIsNotResent pins why the opening-line shape is judged after the
// post-response Moment: a complete call written into the text is read by the salvage guard, also
// under Bypass, and runs instead of being discarded. With the guard off no call is read, nothing
// would have run, and the reply is re-sent.
func TestCappedReplyWithASalvagedCallIsNotResent(t *testing.T) {
	tests := []struct {
		name       string
		configure  func(*domain.Config)
		wantResent bool
	}{
		{name: "default", configure: func(*domain.Config) {}},
		{name: "Bypass", configure: func(cfg *domain.Config) { cfg.Bypass = true }},
		{name: "salvage off", configure: func(cfg *domain.Config) { cfg.Floor.DisableToolCallSalvage = true }, wantResent: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			reads := 0
			cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents", ran: &reads})
			tc.configure(&cfg)
			cut := cappedPreambleScript()
			cut.Text = "Reading it first.\n" +
				`<tool_call>{"name":"read_file","arguments":{"path":"a.go"}}</tool_call>`
			responder := scriptedResponder(t, cut, contentTurn("done"))
			a, err := newAgent(cfg, responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}

			stepOnce(t, a, "please implement the parser")

			reqs := responder.requests()
			resets := countEvents[domain.StreamResetEvent](sink.events)
			if tc.wantResent {
				if len(reqs) != 2 || resets != 1 || reads != 0 {
					t.Fatalf("requests = %d, resets = %d, reads = %d, want 2, 1 and 0", len(reqs), resets, reads)
				}
				assertIdenticalRequests(t, reqs[0], reqs[1])
				return
			}
			if len(reqs) != 1 || resets != 0 || reads != 1 {
				t.Errorf("requests = %d, resets = %d, reads = %d, want 1, 0 and 1 — the salvaged call runs",
					len(reqs), resets, reads)
			}
		})
	}
}

// TestCappedPreambleResendDropsTheDiscardedReplysAdvice pins that advice and deferred corrections
// about a reply the model never sees go with it: the next request carries what the passes over the
// other replies queued, the pass an earlier honoured retry superseded included, and nothing of the
// cut-off reply's.
func TestCappedPreambleResendDropsTheDiscardedReplysAdvice(t *testing.T) {
	call := toolCallTurn("c1", "read_file", `{"path":"a.go"}`)
	tests := []struct {
		name       string
		turns      []stubllm.Turn
		retryFirst bool  // a Reaction asks for a re-stream of the first reply
		wantPasses []int // the post-response passes whose advice and correction the next request carries
	}{
		{name: "the cut-off reply's is dropped",
			turns:      []stubllm.Turn{cappedPreambleScript(), call, contentTurn("done")},
			wantPasses: []int{2}},
		{name: "what an earlier retry queued is kept", retryFirst: true,
			turns:      []stubllm.Turn{contentTurn("a draft"), cappedPreambleScript(), call, contentTurn("done")},
			wantPasses: []int{1, 3}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			cfg := configWithTools(sink, fakeTool{name: "read_file", readOnly: true, result: "contents"})
			advised, deferred, retried := 0, 0, 0
			adviser := postResponseReaction("adviser", func(context.Context, *domain.Response) (domain.Outcome, error) {
				advised++
				return domain.Outcome{Inject: fmt.Sprintf("advice on pass %d;", advised)}, nil
			})
			adviser.Class = domain.ClassAdvise
			deferrer := postResponseReaction("deferrer", func(context.Context, *domain.Response) (domain.Outcome, error) {
				deferred++
				return domain.Outcome{Defer: fmt.Sprintf("correction on pass %d;", deferred)}, nil
			})
			cfg.Reactions = []domain.Reaction{adviser, deferrer}
			if tc.retryFirst {
				cfg.Reactions = append(cfg.Reactions, scriptedRetryReaction(&retried, "try again"))
			}
			responder := scriptedResponder(t, tc.turns...)
			a, err := newAgent(cfg, responder)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}

			stepOnce(t, a, "please implement the parser")
			if _, err := a.Step(context.Background()); err != nil {
				t.Fatalf("Step: %v", err)
			}

			next := responder.last().Messages
			if got := countIn(next, domain.AdviceFencePrefix); got != len(tc.wantPasses) {
				t.Errorf("the next request carries %d advice fences, want %d: %+v", got, len(tc.wantPasses), next)
			}
			for pass := 1; pass < len(tc.turns); pass++ {
				want := 0
				if slices.Contains(tc.wantPasses, pass) {
					want = 1
				}
				for _, kind := range []string{"advice", "correction"} {
					if got := countIn(next, fmt.Sprintf("%s on pass %d;", kind, pass)); got != want {
						t.Errorf("the next request carries pass %d's %s %d times, want %d", pass, kind, got, want)
					}
				}
			}
		})
	}
}
