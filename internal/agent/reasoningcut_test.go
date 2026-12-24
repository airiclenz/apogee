package agent

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	apogeectx "github.com/airiclenz/apogee/internal/context"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
)

// cutLimit is the reasoning limit the cut tests run under, and cutStep one reasoning delta of a
// quarter of it at the uncalibrated ratio (the scripts report no usage, so it never moves).
const cutLimit = 40

var cutStep = strings.Repeat("r", 10*int(apogeectx.DefaultCharsPerToken))

// cutConfig is stallConfig with the bound model's reasoning limited to cutLimit, recording to sink.
func cutConfig(sink domain.EventSink) domain.Config {
	cfg := stallConfig(domain.EffortDialectKwargs)
	cfg.Events = sink
	cfg.Profile.Thinking.CutTokens = cutLimit
	return cfg
}

// inlineCutConfig is cutConfig for a model that writes its reasoning into the content.
func inlineCutConfig(sink domain.EventSink) domain.Config {
	cfg := cutConfig(sink)
	cfg.Profile.Thinking.Style = domain.ThinkingDelimited
	cfg.Profile.Thinking.Start = "<think>"
	cfg.Profile.Thinking.End = "</think>"
	return cfg
}

// cutSteps is n reasoning deltas of cutStep.
func cutSteps(n int) []string {
	steps := make([]string, n)
	for i := range steps {
		steps[i] = cutStep
	}
	return steps
}

// runawayTurn reasons to twice the limit in the reasoning channel and then ends with nothing shown.
func runawayTurn() stubllm.Turn { return stubllm.Turn{ReasoningChunks: cutSteps(8)} }

// assertCuts fails unless events carry exactly want cuts, each followed at once by the reset that
// discards its reply and each naming what the ReasoningEvents of that reply add up to.
func assertCuts(t *testing.T, events []domain.Event, want int) {
	t.Helper()
	cuts, chars := 0, 0
	for i, e := range events {
		switch event := e.(type) {
		case domain.ReasoningEvent:
			chars += len(event.Text)
		case domain.StreamResetEvent, domain.MessageEvent, domain.ToolCallEvent:
			chars = 0
		case domain.ReasoningCutEvent:
			cuts++
			tokens := domain.Budget{CharsPerToken: apogeectx.DefaultCharsPerToken}.EstimateTokens(chars)
			if event.Chars != chars || event.Tokens != tokens || event.Limit != cutLimit {
				t.Errorf("cut = {Tokens:%d Chars:%d Limit:%d}, want {Tokens:%d Chars:%d Limit:%d}",
					event.Tokens, event.Chars, event.Limit, tokens, chars, cutLimit)
			}
			if i+1 == len(events) || !isStreamReset(events[i+1]) {
				t.Errorf("event %d is a cut with no StreamResetEvent right behind it", i)
			}
		}
	}
	if cuts != want {
		t.Errorf("ReasoningCutEvents = %d, want %d", cuts, want)
	}
}

func isStreamReset(e domain.Event) bool {
	_, ok := e.(domain.StreamResetEvent)
	return ok
}

// A reply that only reasons is ended at the limit, the same request goes out again with reasoning
// off, and the user's effort is back after the next write.
func TestReasoningCut_OffUntilTheNextWrite(t *testing.T) {
	sink := &recordingSink{}
	a, up := newStallAgent(t, cutConfig(sink), runawayTurn(), writeTurn("c1"), contentTurn("done"))

	res := runExchange(t, a, stallAsk)

	if res.Faulted {
		t.Error("the Exchange faulted, want it finished")
	}
	assertEfforts(t, up, "high", "off", "high")
	assertCuts(t, sink.events, 1)
	if got := countEvents[domain.StreamResetEvent](sink.events); got != 1 {
		t.Errorf("StreamResetEvents = %d, want 1", got)
	}
	if got := countEvents[domain.ReasoningEvent](sink.events); got != 4 {
		t.Errorf("ReasoningEvents = %d, want the 4 that reach the limit", got)
	}
	reqs := up.requests()
	if got, want := bodyWithoutEffort(t, reqs[1]), bodyWithoutEffort(t, reqs[0]); !reflect.DeepEqual(got, want) {
		t.Errorf("the re-sent request = %v, want the cut one's %v", got, want)
	}
}

// Only a reply that is still reasoning and has shown nothing is cut, whichever channel it reasons in.
func TestReasoningCut_WhichRepliesAreCut(t *testing.T) {
	inline := func(before string, chunks ...string) stubllm.Turn {
		return stubllm.Turn{Chunks: append(append([]string{before}, cutSteps(3)...), chunks...)}
	}
	longCall := toolCallTurn("c1", "read_file", `{"path":"`+strings.Repeat(cutStep, 8)+`"}`)
	longCall.ReasoningChunks = cutSteps(3)
	for _, tc := range []struct {
		name      string
		configure func(domain.EventSink) domain.Config
		reply     stubllm.Turn
		isCut     bool
	}{
		{name: "inline, the opener split over two deltas", configure: inlineCutConfig, isCut: true,
			reply: stubllm.Turn{Chunks: append([]string{"<thi", "nk>"}, cutSteps(8)...)}},
		{name: "inline, behind blank content", configure: inlineCutConfig, isCut: true,
			reply: inline("\n \n<think>", cutStep, cutStep)},
		{name: "inline, closed by the delta that passes the limit", configure: inlineCutConfig,
			reply: inline("<think>", cutStep+"</think>", "The answer.")},
		{name: "inline, behind visible text", configure: inlineCutConfig,
			reply: inline("Let me see. <think>", cutStep, cutStep, "</think>")},
		{name: "a long answer after reasoning under the limit", configure: cutConfig,
			reply: stubllm.Turn{ReasoningChunks: cutSteps(3), Chunks: cutSteps(8)}},
		{name: "a long call after reasoning under the limit", configure: cutConfig, reply: longCall},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := &recordingSink{}
			a, up := newStallAgent(t, tc.configure(sink), tc.reply, stubllm.Turn{Text: "done", Repeat: true})

			stepOnce(t, a, stallAsk)

			if tc.isCut {
				assertCuts(t, sink.events, 1)
				assertEfforts(t, up, "high", "off")
				return
			}
			assertCuts(t, sink.events, 0)
			assertEfforts(t, up, "high")
		})
	}
}

// A span the chat template opened is not weighed while it runs, since none of it is reported before
// its closer lands.
func TestReasoningCut_PreOpenedSpanIsNotCut(t *testing.T) {
	sink := &recordingSink{}
	cfg := inlineCutConfig(sink)
	cfg.Profile.Thinking.PreOpened = true
	a, up := newStallAgent(t, cfg, stubllm.Turn{Chunks: append(cutSteps(8), "</think>", "The answer.")})

	stepOnce(t, a, stallAsk)

	assertCuts(t, sink.events, 0)
	assertEfforts(t, up, "high")
}

// On the Messages API text can come before the reasoning in its own block: blank text does not count
// as shown, anything else does. Reasoning a model cannot switch off is never cut.
func TestReasoningCut_AnthropicWire(t *testing.T) {
	const canStop, cannotStop = "claude-haiku-4-5", "claude-fable-5"
	if !provider.AnthropicCanDisableThinking(canStop) || provider.AnthropicCanDisableThinking(cannotStop) {
		t.Fatalf("the fixture's models are not one that can stop thinking and one that cannot")
	}
	thinking := stubllm.Block{Type: "thinking", Thinking: strings.Repeat(cutStep, 8), Signature: "sig"}
	for _, tc := range []struct {
		name, model string
		before      string
		want        int
	}{
		{name: "blank text first", model: canStop, before: "\n\n", want: 1},
		{name: "visible text first", model: canStop, before: "Let me see."},
		{name: "a model that cannot stop", model: cannotStop, before: "\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := stubllm.InProcess(t, stubllm.Script{Model: tc.model, Turns: []stubllm.Turn{
				{Blocks: []stubllm.Block{{Type: "text", Text: tc.before}, thinking}},
				{Text: "done", Repeat: true},
			}})
			sink := &recordingSink{}
			cfg := cutConfig(sink)
			cfg.Model = tc.model
			cfg.Wire = string(provider.WireAnthropic)
			a, err := newAgent(cfg, provider.NewClient("http://stubllm", tc.model,
				provider.WithHTTPClient(&http.Client{Transport: server.Transport()}),
				provider.WithMaxRetries(0),
				provider.WithWire(provider.WireAnthropic),
			))
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}

			stepOnce(t, a, stallAsk)

			assertCuts(t, sink.events, tc.want)
		})
	}
}

// A model that ignores the off rung is not cut a second time, and its replies still have the cap
// retry and then every empty-reply retry before the Turn faults.
func TestReasoningCut_SpendsNoOtherRetry(t *testing.T) {
	capped := runawayTurn()
	capped.FinishReason = "length"
	endless := runawayTurn()
	endless.Repeat = true
	sink := &recordingSink{}
	a, up := newStallAgent(t, cutConfig(sink), runawayTurn(), capped, endless)

	res := runExchange(t, a, stallAsk)

	if !res.Faulted {
		t.Error("the Exchange finished, want it faulted once every retry is spent")
	}
	assertCuts(t, sink.events, 1)
	const cut, capRetry, first = 1, 1, 1
	if got, want := up.calls(), cut+capRetry+first+maxPostResponseRetries; got != want {
		t.Errorf("provider was called %d times, want %d", got, want)
	}
}

// Where the server refuses the off rung the request goes out at the user's effort and no later reply
// of that Exchange is cut; the next Exchange tries again.
func TestReasoningCut_RefusedOff(t *testing.T) {
	refusal := stubllm.Turn{HTTP: &stubllm.HTTPReply{Status: http.StatusBadRequest,
		Body: `{"error":{"message":"Reasoning is mandatory for this endpoint and cannot be disabled."}}`}}
	longRead := readTurn("c1")
	longRead.ReasoningChunks = cutSteps(8)
	longAnswer := stubllm.Turn{ReasoningChunks: cutSteps(8), Text: "done"}
	sink := &recordingSink{}
	a, up := newStallAgent(t, cutConfig(sink),
		runawayTurn(), refusal, longRead, longAnswer,
		runawayTurn(), contentTurn("done"))

	if res := runExchange(t, a, stallAsk); res.Faulted {
		t.Error("the Exchange faulted, want it finished at the user's effort")
	}
	assertEfforts(t, up, "high", "off", "high", "high")
	assertCuts(t, sink.events, 1)

	runExchange(t, a, "and now?")
	assertEfforts(t, up, "high", "off", "high", "high", "high", "off")
	assertCuts(t, sink.events, 2)
}

// cancellingSink records events and cancels the Step on the reasoning delta that reaches the limit.
type cancellingSink struct {
	recordingSink
	cancel context.CancelFunc
}

func (s *cancellingSink) Emit(e domain.Event) {
	s.recordingSink.Emit(e)
	if countEvents[domain.ReasoningEvent](s.events) == 4 {
		s.cancel()
	}
}

// A cancel that lands on the very delta a cut is due on wins: the Turn is cancelled, with no cut
// reported and nothing re-sent.
func TestReasoningCut_CancelWins(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := &cancellingSink{cancel: cancel}
	a, up := newStallAgent(t, cutConfig(sink), runawayTurn(), contentTurn("done"))
	if err := a.Submit(domain.UserInput{Text: stallAsk}); err != nil {
		t.Fatalf("Submit: %v", err)
	}

	res, err := a.Step(ctx)

	if err != nil {
		t.Fatalf("Step: %v", err)
	}
	if res.Status != domain.StatusCancelled {
		t.Errorf("Status = %q, want %q", res.Status, domain.StatusCancelled)
	}
	assertCuts(t, sink.events, 0)
	if got := up.calls(); got != 1 {
		t.Errorf("provider was called %d times, want 1", got)
	}
	if a.ReasoningPaused() {
		t.Error("ReasoningPaused() = true after the cancel, want false")
	}
}

// The limit applies only where the re-send would reason less, and only while the Turn has its cut.
func TestReasoningCutLimit(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*domain.Config)
		arrange   func(*Agent, *turnRun)
		isPaused  bool
		want      int
	}{
		{name: "armed", want: cutLimit},
		{name: "no limit set", configure: func(c *domain.Config) { c.Profile.Thinking.CutTokens = 0 }},
		{name: "key off", configure: func(c *domain.Config) { c.ReasoningOffAfterStall = false }},
		{name: "Bypass", configure: func(c *domain.Config) { c.Bypass = true }},
		{name: "a stall already holds reasoning off", isPaused: true},
		{name: "the user's effort is off", arrange: func(a *Agent, _ *turnRun) { a.SetEffortOverride(domain.EffortOff) }},
		{name: "the user's effort is none", arrange: func(a *Agent, _ *turnRun) { a.SetEffortOverride(domain.EffortNone) }},
		{name: "the Turn's cut is spent", arrange: func(_ *Agent, turn *turnRun) { turn.reasoningCutSpent = true }},
		{name: "the server refused off", arrange: func(a *Agent, _ *turnRun) { a.turns.offRefused = true }},
		{name: "a restored session forgets the refusal", want: cutLimit, arrange: func(a *Agent, _ *turnRun) {
			a.turns.offRefused = true
			a.turns.restore(turnSnapshot{})
		}},
		{name: "a dialect with no off", configure: func(c *domain.Config) { c.EffortDialect = domain.EffortDialectOpenAI }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := cutConfig(&recordingSink{})
			if tc.configure != nil {
				tc.configure(&cfg)
			}
			a, _ := newStallAgent(t, cfg)
			turn := &turnRun{}
			if tc.arrange != nil {
				tc.arrange(a, turn)
			}

			if got := a.reasoningCutLimit(turn, tc.isPaused); got != tc.want {
				t.Errorf("reasoningCutLimit = %d, want %d", got, tc.want)
			}
		})
	}
}

// Over a real socket, against a server that would reason on for minutes, the cut request's own
// measurement comes first and reads cancelled, then the cut, then the reset.
func TestReasoningCut_EventOrder(t *testing.T) {
	stub := stubllm.New(t, stubllm.Script{Model: testModel, Turns: []stubllm.Turn{
		{Reasoning: strings.Repeat("r", 20_000), ChunkRunes: 10, TokenDelay: testtime.Fixed(20 * time.Millisecond)},
		contentTurn("done"),
	}})
	sink := &recordingSink{}
	a, err := newAgent(cutConfig(sink), provider.NewClient(stub.URL, testModel, provider.WithServerIdentity("local", stub.URL)))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	runExchange(t, a, stallAsk)

	assertCuts(t, sink.events, 1)
	for i, e := range sink.events {
		if _, isCut := e.(domain.ReasoningCutEvent); !isCut {
			continue
		}
		attempt, isAttempt := sink.events[i-1].(domain.UpstreamAttemptEvent)
		if !isAttempt || attempt.Outcome != provider.AttemptCancelled {
			t.Errorf("the event before the cut = %+v, want its cancelled attempt", sink.events[i-1])
		}
	}
}
