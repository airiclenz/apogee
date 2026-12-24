package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tools"
)

// Where a reasoning cut may not act, a model with a limit set must behave as one with none (ADR 0050,
// amendment 2026-12-24); and where it may, the limit is the one of the model that is reasoning.

// newCutAgent is newStallAgent for the wire and model cfg names, over a client stamped with a server
// identity so each request's measurement is among the events.
func newCutAgent(t *testing.T, cfg domain.Config, turns ...stubllm.Turn) (*Agent, *scriptedUpstream) {
	t.Helper()
	server := stubllm.InProcess(t, stubllm.Script{Model: cfg.Model, Turns: turns})
	up := &scriptedUpstream{server: server, Client: provider.NewClient("http://stubllm", cfg.Model,
		provider.WithHTTPClient(&http.Client{Transport: server.Transport()}),
		provider.WithMaxRetries(0),
		provider.WithWire(provider.WireFor(cfg.Wire)),
		provider.WithServerIdentity("local", "http://stubllm"),
	)}
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	return a, up
}

// normalizeEvents blanks what differs between two runs of one script: how long each request took and
// the random id its attempts share.
func normalizeEvents(events []domain.Event) []domain.Event {
	normalized := slices.Clone(events)
	for i, e := range normalized {
		if attempt, isAttempt := e.(domain.UpstreamAttemptEvent); isAttempt {
			attempt.RequestID = ""
			attempt.TTFB, attempt.TTFT, attempt.Last, attempt.Duration = 0, 0, 0, 0
			normalized[i] = attempt
		}
	}
	return normalized
}

// cutTrace is what one run of a script put on the wire and told its observers.
type cutTrace struct {
	bodies []string
	events []domain.Event // normalized
}

// traceCutRun plays turns, one request each, as one Exchange under cfg with the bound model's limit
// set to cutTokens.
func traceCutRun(t *testing.T, cfg domain.Config, cutTokens int, turns ...stubllm.Turn) cutTrace {
	t.Helper()
	sink := &recordingSink{}
	cfg.Events = sink
	cfg.Profile.Thinking.CutTokens = cutTokens
	a, up := newCutAgent(t, cfg, turns...)

	if res := runExchange(t, a, stallAsk); res.Faulted {
		t.Fatalf("the Exchange faulted with cut-tokens %d", cutTokens)
	}

	trace := cutTrace{events: normalizeEvents(sink.events)}
	for _, r := range up.requests() {
		trace.bodies = append(trace.bodies, string(r.Body))
	}
	if len(trace.bodies) != len(turns) {
		t.Fatalf("provider was called %d times with cut-tokens %d, want %d", len(trace.bodies), cutTokens, len(turns))
	}
	return trace
}

// firstReplyReasoning is how many bytes of reasoning events report before the first Tool call.
func firstReplyReasoning(events []domain.Event) int {
	chars := 0
	for _, e := range events {
		switch event := e.(type) {
		case domain.ReasoningEvent:
			chars += len(event.Text)
		case domain.ToolCallEvent:
			return chars
		}
	}
	return chars
}

// assertSameSequence fails on the first entry in which two runs differ.
func assertSameSequence[T any](t *testing.T, what string, limited, unlimited []T) {
	t.Helper()
	for i := range min(len(limited), len(unlimited)) {
		if !reflect.DeepEqual(limited[i], unlimited[i]) {
			t.Errorf("%s %d with a limit = %+v\nwithout = %+v", what, i, limited[i], unlimited[i])
			return
		}
	}
	if len(limited) != len(unlimited) {
		t.Errorf("%d of %s with a limit, %d without", len(limited), what, len(unlimited))
	}
}

// Wherever a cut may not act, setting a limit changes neither a request nor an event, through a reply
// that reasons past it, a reply that only reasons, and a write.
func TestReasoningCut_OffIsByteIdentical(t *testing.T) {
	onAnthropic := func(model string) func(*domain.Config) {
		return func(c *domain.Config) {
			c.Wire, c.Model, c.EffortDialect = string(provider.WireAnthropic), model, domain.EffortDialectNone
		}
	}
	onDialect := func(dialect domain.EffortDialect) func(*domain.Config) {
		return func(c *domain.Config) { c.EffortDialect = dialect }
	}
	atEffort := func(effort domain.ThinkingEffort) func(*domain.Config) {
		return func(c *domain.Config) { c.Profile.Thinking.Effort = effort }
	}
	longRead := readTurn("c1")
	longRead.ReasoningChunks = cutSteps(8)
	reasoningScript := []stubllm.Turn{longRead, runawayTurn(), writeTurn("c2"), contentTurn("done")}
	wordyRead := readTurn("c1")
	wordyRead.Chunks = cutSteps(8)
	silentScript := []stubllm.Turn{wordyRead, writeTurn("c2"), contentTurn("done")}

	for _, tc := range []struct {
		name      string
		configure func(*domain.Config)
		isSilent  bool // the server streams no reasoning
		isCut     bool // the control: a cut acts, so both sequences must differ
	}{
		{name: "control, a cut may act", configure: func(*domain.Config) {}, isCut: true},
		{name: "key off", configure: func(c *domain.Config) { c.ReasoningOffAfterStall = false }},
		{name: "Bypass", configure: func(c *domain.Config) { c.Bypass = true }},
		{name: "openai dialect", configure: onDialect(domain.EffortDialectOpenAI)},
		{name: "dialect off", configure: onDialect(domain.EffortDialectOff)},
		{name: "no dialect named", configure: onDialect(domain.EffortDialectNone)},
		{name: "user effort off", configure: atEffort(domain.EffortOff)},
		{name: "user effort none", configure: atEffort(domain.EffortNone)},
		{name: "anthropic model whose least is low effort", configure: onAnthropic("claude-opus-5-5")},
		{name: "anthropic model whose least is between tools", configure: onAnthropic("claude-sonnet-5-5")},
		{name: "no reasoning streamed", configure: func(*domain.Config) {}, isSilent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := stallConfig(domain.EffortDialectKwargs)
			tc.configure(&cfg)
			script, wantReasoning := reasoningScript, 8*len(cutStep)
			if tc.isSilent {
				script, wantReasoning = silentScript, 0
			}

			unlimited := traceCutRun(t, cfg, 0, script...)
			limited := traceCutRun(t, cfg, cutLimit, script...)

			if got := firstReplyReasoning(unlimited.events); got != wantReasoning {
				t.Fatalf("the first reply reasoned for %d bytes, want %d", got, wantReasoning)
			}
			if tc.isCut {
				if reflect.DeepEqual(limited.bodies, unlimited.bodies) {
					t.Error("the requests are the same with and without a limit, want them to differ")
				}
				if reflect.DeepEqual(limited.events, unlimited.events) {
					t.Error("the events are the same with and without a limit, want them to differ")
				}
				return
			}
			assertSameSequence(t, "request", limited.bodies, unlimited.bodies)
			assertSameSequence(t, "event", limited.events, unlimited.events)
		})
	}
}

// A sub-agent on another model is held to that model's limit, once per Turn of its own, and leaves the
// parent's reasoning and the parent's own cut alone.
func TestReasoningCut_IsPerAgent(t *testing.T) {
	const childLimit = 2 * cutLimit
	type cut struct {
		depth         int
		runID, callID string
		limit, chars  int
	}
	sink := newLockedSink()
	cfg := cutConfig(sink)
	if err := cfg.Tools.Register(tools.NewSubAgent()); err != nil {
		t.Fatalf("Register: %v", err)
	}
	parent, parentUp := newStallAgent(t, cfg,
		subAgentCallTurn("c_sub", "look into it"), runawayTurn(), contentTurn("parent done"))
	parent.runIDs = newRunIDMinter(testRunIDPrefix)
	childRunaway := stubllm.Turn{ReasoningChunks: cutSteps(16)}
	childLongRead := readTurn("r1")
	childLongRead.ReasoningChunks = cutSteps(16)
	childUp := scriptResponder(t, stubllm.Script{Model: "child-model", Turns: []stubllm.Turn{
		childRunaway, childLongRead, // one Turn: cut, then left to finish
		writeTurn("w1"),
		childRunaway, contentTurn("child done"), // a later Turn: cut again
	}})
	parent.dial = dialerTo(childUp).dial
	target := &DelegationTarget{Dial: domain.Dial{Endpoint: "http://child.local"}, Model: "child-model"}
	target.Profile.Thinking.Effort = domain.EffortHigh
	target.Profile.Thinking.CutTokens = childLimit
	parent.SetDelegationTarget(target)

	stepOnce(t, parent, stallAsk)

	if parent.ReasoningPaused() {
		t.Error("the child's cut pauses the parent's reasoning")
	}
	if _, err := parent.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	assertEfforts(t, childUp, "high", "off", "off", "high", "off")
	assertEfforts(t, parentUp, "high", "high", "off")
	var got []cut
	for _, e := range sink.events {
		if event, isCut := e.(domain.ReasoningCutEvent); isCut {
			got = append(got, cut{event.Depth, event.RunID, event.CallID, event.Limit, event.Chars})
		}
	}
	childCut := cut{depth: 1, runID: firstRunID, callID: "c_sub", limit: childLimit, chars: 8 * len(cutStep)}
	parentCut := cut{limit: cutLimit, chars: 4 * len(cutStep)}
	if want := []cut{childCut, childCut, parentCut}; !reflect.DeepEqual(got, want) {
		t.Errorf("cuts = %+v, want %+v", got, want)
	}
}

// An anthropic model that accepts it is asked again with its thinking disabled.
func TestReasoningCut_AnthropicDisablesThinking(t *testing.T) {
	sink := &recordingSink{}
	cfg := cutConfig(sink)
	cfg.Wire, cfg.Model = string(provider.WireAnthropic), "claude-haiku-4-5"
	a, up := newCutAgent(t, cfg, runawayTurn(), contentTurn("done"))

	stepOnce(t, a, stallAsk)

	assertCuts(t, sink.events, 1)
	var thinking []string
	for i, r := range up.requests() {
		var body struct {
			Thinking json.RawMessage `json:"thinking"`
		}
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Fatalf("request %d body: %v", i, err)
		}
		thinking = append(thinking, string(body.Thinking))
	}
	if len(thinking) != 2 || thinking[0] == thinking[1] || thinking[1] != `{"type":"disabled"}` {
		t.Errorf("thinking of the requests = %q, want the second and only it to be disabled", thinking)
	}
}
