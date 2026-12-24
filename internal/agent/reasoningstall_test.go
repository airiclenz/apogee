package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// stallAsk is the opening ask every stall test sends.
const stallAsk = "please implement the parser"

// stallConfig is a session offering read_file and write_file at profile effort high on a server that
// reads its effort in dialect, with `reasoning-off-after-stall` on. A test that wants it off, or
// Bypass on, changes the copy it gets.
func stallConfig(dialect domain.EffortDialect) domain.Config {
	cfg := configWithTools(&recordingSink{},
		fakeTool{name: "read_file", readOnly: true, result: "contents"},
		fakeTool{name: "write_file", result: "wrote parser.go"},
	)
	cfg.SystemPrompt = "You are a test agent."
	cfg.Profile.Thinking.Effort = domain.EffortHigh
	cfg.EffortDialect = dialect
	cfg.ReasoningOffAfterStall = true
	return cfg
}

// newStallAgent builds an Agent over cfg answering with turns.
func newStallAgent(t *testing.T, cfg domain.Config, turns ...stubllm.Turn) (*Agent, *scriptedUpstream) {
	t.Helper()
	up := scriptedResponder(t, turns...)
	a, err := newAgent(cfg, up)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	return a, up
}

// readTurn and writeTurn are the two tool calls the scripts make: one that changes no file, one that
// does. The id names the file too, so no two calls are alike and the tool-loop breaker stays out.
func readTurn(id string) stubllm.Turn {
	return toolCallTurn(id, "read_file", `{"path":"`+id+`.go"}`)
}

func writeTurn(id string) stubllm.Turn {
	return toolCallTurn(id, "write_file", `{"path":"`+id+`.go","content":"package parser"}`)
}

// wireEfforts reads the kwargs dialect's effort off every request: "off" for enable_thinking false,
// the level for reasoning_effort, "" for neither.
func wireEfforts(reqs []stubllm.Request) []string {
	efforts := make([]string, 0, len(reqs))
	for _, r := range reqs {
		switch kwargs := r.Effort.ChatTemplateKwargs; {
		case reflect.DeepEqual(kwargs, kwargsEffort(provider.EffortOff)):
			efforts = append(efforts, "off")
		default:
			level, _ := kwargs["reasoning_effort"].(string)
			efforts = append(efforts, level)
		}
	}
	return efforts
}

// assertEfforts fails unless the requests carried exactly want, in order.
func assertEfforts(t *testing.T, up *scriptedUpstream, want ...string) {
	t.Helper()
	if got := wireEfforts(up.requests()); !reflect.DeepEqual(got, want) {
		t.Errorf("request efforts = %q, want %q", got, want)
	}
}

// bodyWithoutEffort decodes a request body and drops the effort key of every dialect, leaving what
// the stall recovery must not touch.
func bodyWithoutEffort(t *testing.T, r stubllm.Request) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatalf("request body: %v", err)
	}
	for _, key := range []string{"chat_template_kwargs", "reasoning", "reasoning_effort"} {
		delete(body, key)
	}
	return body
}

// After a stall every request asks for reasoning off, the retry included, until the first
// file-changing call; then the user's effort is back. Both endings, and a reply that takes both
// retries, behave alike. A read in between ends nothing.
func TestReasoningStall_OffUntilTheNextWrite(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stalls []stubllm.Turn
		want   []string
	}{
		{name: "ended by stop", stalls: []stubllm.Turn{thinkingOnlyScript()},
			want: []string{"high", "off", "off", "high"}},
		{name: "ended by length", stalls: []stubllm.Turn{cutOffScript()},
			want: []string{"high", "off", "off", "high"}},
		{name: "the cap retry stalls too", stalls: []stubllm.Turn{cutOffScript(), thinkingOnlyScript()},
			want: []string{"high", "off", "off", "off", "high"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := append(tc.stalls, readTurn("c1"), writeTurn("c2"), contentTurn("done"))
			a, up := newStallAgent(t, stallConfig(domain.EffortDialectKwargs), script...)

			res := runExchange(t, a, stallAsk)

			if res.Faulted {
				t.Errorf("the Exchange faulted, want it finished")
			}
			assertEfforts(t, up, tc.want...)
		})
	}
}

// Nothing but the effort changes: the same script with the key off sends the same bodies once the
// effort keys are set aside, and carries the user's effort on every one of them.
func TestReasoningStall_ChangesOnlyTheEffort(t *testing.T) {
	script := []stubllm.Turn{cutOffScript(), thinkingOnlyScript(), readTurn("c1"), writeTurn("c2"), contentTurn("done")}
	on, onUp := newStallAgent(t, stallConfig(domain.EffortDialectKwargs), script...)
	runExchange(t, on, stallAsk)

	offCfg := stallConfig(domain.EffortDialectKwargs)
	offCfg.ReasoningOffAfterStall = false
	off, offUp := newStallAgent(t, offCfg, script...)
	runExchange(t, off, stallAsk)

	assertEfforts(t, onUp, "high", "off", "off", "off", "high")
	assertEfforts(t, offUp, "high", "high", "high", "high", "high")
	ons, offs := onUp.requests(), offUp.requests()
	for i := range ons {
		if got, want := bodyWithoutEffort(t, ons[i]), bodyWithoutEffort(t, offs[i]); !reflect.DeepEqual(got, want) {
			t.Errorf("request %d = %v, want the key-off run's %v", i, got, want)
		}
	}
}

// With the key off, under Bypass, and on a server whose dialect cannot switch reasoning off, a stall
// changes no request: each carries the user's effort as that dialect spells it, and the Agent
// reports no pause while the Exchange is open.
func TestReasoningStall_InertWhereItMustBe(t *testing.T) {
	high := kwargsEffort(provider.EffortHigh)
	for _, tc := range []struct {
		name      string
		dialect   domain.EffortDialect
		configure func(*domain.Config)
		want      stubllm.Effort
	}{
		{name: "key off", dialect: domain.EffortDialectKwargs,
			configure: func(cfg *domain.Config) { cfg.ReasoningOffAfterStall = false },
			want:      stubllm.Effort{ChatTemplateKwargs: high}},
		{name: "Bypass", dialect: domain.EffortDialectKwargs,
			configure: func(cfg *domain.Config) { cfg.Bypass = true },
			want:      stubllm.Effort{ChatTemplateKwargs: high}},
		{name: "no dialect named", dialect: domain.EffortDialectNone,
			want: stubllm.Effort{ChatTemplateKwargs: high}},
		{name: "openai dialect", dialect: domain.EffortDialectOpenAI,
			want: stubllm.Effort{ReasoningEffort: "high"}},
		{name: "dialect off", dialect: domain.EffortDialectOff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := stallConfig(tc.dialect)
			if tc.configure != nil {
				tc.configure(&cfg)
			}
			a, up := newStallAgent(t, cfg, thinkingOnlyScript(), readTurn("c1"), contentTurn("done"))

			stepOnce(t, a, stallAsk)
			if a.ReasoningPaused() {
				t.Error("ReasoningPaused() = true after the stall, want false")
			}
			if _, err := a.Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}

			reqs := up.requests()
			if len(reqs) != 3 {
				t.Fatalf("provider was called %d times, want 3", len(reqs))
			}
			for i, r := range reqs {
				if !reflect.DeepEqual(r.Effort, tc.want) {
					t.Errorf("request %d effort = %+v, want %+v", i, r.Effort, tc.want)
				}
			}
		})
	}
}

// The other two wires that can switch reasoning off do so in their own shape: OpenRouter's
// `reasoning` object, and the Messages API, where a stall may be signed blocks with no readable text.
func TestReasoningStall_OtherWires(t *testing.T) {
	t.Run("reasoning dialect", func(t *testing.T) {
		a, up := newStallAgent(t, stallConfig(domain.EffortDialectReasoning),
			thinkingOnlyScript(), writeTurn("c1"), contentTurn("done"))
		runExchange(t, a, stallAsk)

		want := []map[string]any{{"effort": "high"}, {"enabled": false}, {"effort": "high"}}
		for i, r := range up.requests() {
			if !reflect.DeepEqual(r.Effort.Reasoning, want[i]) {
				t.Errorf("request %d reasoning = %v, want %v", i, r.Effort.Reasoning, want[i])
			}
		}
	})

	t.Run("anthropic wire", func(t *testing.T) {
		const model = "claude-haiku-4-5"
		server := stubllm.InProcess(t, stubllm.Script{Model: model, Turns: []stubllm.Turn{
			{Blocks: []stubllm.Block{{Type: "thinking", Signature: "sig"}}},
			writeTurn("c1"),
			contentTurn("done"),
		}})
		client := provider.NewClient("http://stubllm", model,
			provider.WithHTTPClient(&http.Client{Transport: server.Transport()}),
			provider.WithMaxRetries(0),
			provider.WithWire(provider.WireAnthropic),
		)
		cfg := stallConfig(domain.EffortDialectNone)
		cfg.Model = model
		cfg.Wire = string(provider.WireAnthropic)
		up := &scriptedUpstream{Client: client, server: server}
		a, err := newAgent(cfg, up)
		if err != nil {
			t.Fatalf("newAgent: %v", err)
		}
		runExchange(t, a, stallAsk)

		want := []string{"adaptive", "disabled", "adaptive"}
		reqs := up.requests()
		if len(reqs) != len(want) {
			t.Fatalf("provider was called %d times, want %d", len(reqs), len(want))
		}
		for i, r := range reqs {
			var body struct {
				Thinking struct {
					Type string `json:"type"`
				} `json:"thinking"`
			}
			if err := json.Unmarshal(r.Body, &body); err != nil {
				t.Fatalf("request %d body: %v", i, err)
			}
			if body.Thinking.Type != want[i] {
				t.Errorf("request %d thinking type = %q, want %q", i, body.Thinking.Type, want[i])
			}
		}
	})
}

// A stall ends with its Exchange when no file is written, however the Exchange ends, and the next
// one starts at the user's effort.
func TestReasoningStall_EndsWithTheExchange(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(*testing.T, *Agent)
	}{
		{name: "final answer", end: func(t *testing.T, a *Agent) {
			if _, err := a.Run(context.Background()); err != nil {
				t.Fatalf("Run: %v", err)
			}
		}},
		{name: "aborted", end: func(_ *testing.T, a *Agent) { a.AbortExchange() }},
		{name: "settled", end: func(_ *testing.T, a *Agent) { a.SettleExchange() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, up := newStallAgent(t, stallConfig(domain.EffortDialectKwargs),
				thinkingOnlyScript(), readTurn("c1"), stubllm.Turn{Text: "done", Repeat: true})
			stepOnce(t, a, stallAsk)
			if !a.ReasoningPaused() {
				t.Fatal("ReasoningPaused() = false after the stall, want true")
			}

			tc.end(t, a)
			if a.ReasoningPaused() {
				t.Error("ReasoningPaused() = true after the Exchange ended, want false")
			}
			before := up.calls()
			runExchange(t, a, "and now?")

			if got := wireEfforts(up.requests()[before:]); !reflect.DeepEqual(got, []string{"high"}) {
				t.Errorf("next Exchange's efforts = %q, want [high]", got)
			}
		})
	}
}

// A write made before the stall ends nothing, and a stall after the write that ended the first one
// starts over.
func TestReasoningStall_EarlierWriteAndSecondStall(t *testing.T) {
	a, up := newStallAgent(t, stallConfig(domain.EffortDialectKwargs),
		writeTurn("c1"),
		thinkingOnlyScript(), readTurn("c2"), writeTurn("c3"),
		thinkingOnlyScript(), writeTurn("c4"),
		contentTurn("done"))

	runExchange(t, a, stallAsk)

	assertEfforts(t, up, "high", "high", "off", "off", "high", "off", "high")
}

// A write_file call cut off mid-arguments wrote nothing, so reasoning stays off past it.
func TestReasoningStall_MalformedWriteDoesNotEndIt(t *testing.T) {
	cfg := stallConfig(domain.EffortDialectKwargs)
	cfg.Floor.DisableToolCallRepair = true // so the broken call is committed and answered, not re-asked
	a, up := newStallAgent(t, cfg,
		thinkingOnlyScript(),
		toolCallTurn("c1", "write_file", `{"path":"parser.go","content":"package par`),
		writeTurn("c2"),
		contentTurn("done"))

	runExchange(t, a, stallAsk)

	assertEfforts(t, up, "high", "off", "off", "high")
}

// The user's two effort layers are never touched, and a /effort set while the stall holds applies
// once it ends.
func TestReasoningStall_KeepsTheUsersEffort(t *testing.T) {
	a, up := newStallAgent(t, stallConfig(domain.EffortDialectKwargs),
		thinkingOnlyScript(), readTurn("c1"), writeTurn("c2"), contentTurn("done"))
	a.SetEffortOverride(domain.EffortMedium)

	stepOnce(t, a, stallAsk)
	if override, profile := a.ThinkingEffort(); override != domain.EffortMedium || profile != domain.EffortHigh {
		t.Errorf("ThinkingEffort() = (%q, %q) while paused, want (medium, high)", override, profile)
	}
	a.SetEffortOverride(domain.EffortLow)
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	assertEfforts(t, up, "medium", "off", "off", "low")
}

// The key is read per request: switched off while a stall holds it stops at once, and switched back
// on it applies again, since the stall itself is remembered either way.
func TestReasoningStall_LiveKeySwitch(t *testing.T) {
	a, up := newStallAgent(t, stallConfig(domain.EffortDialectKwargs),
		thinkingOnlyScript(), readTurn("c1"), readTurn("c2"), readTurn("c3"), contentTurn("done"))
	step := func() {
		t.Helper()
		if _, err := a.Step(context.Background()); err != nil {
			t.Fatalf("Step: %v", err)
		}
	}

	stepOnce(t, a, stallAsk)
	mustSetReactions(t, a, domain.Generation{})
	step()
	mustSetReactions(t, a, domain.Generation{ReasoningOffAfterStall: true})
	step()
	mustSetReactions(t, a, domain.Generation{ReasoningOffAfterStall: true, Bypass: true})
	step()

	assertEfforts(t, up, "high", "off", "high", "off", "high")
}

// A server that refuses the off rung costs one request: the same request goes out again at the
// user's effort and the Turn goes on. A refusal that has nothing to do with the effort still fails.
func TestReasoningStall_RefusedOffFallsBack(t *testing.T) {
	refusal := stubllm.Turn{HTTP: &stubllm.HTTPReply{Status: http.StatusBadRequest,
		Body: `{"error":{"message":"Reasoning is mandatory for this endpoint and cannot be disabled."}}`}}

	t.Run("the re-send answers", func(t *testing.T) {
		sink := &recordingSink{}
		cfg := stallConfig(domain.EffortDialectKwargs)
		cfg.Events = sink
		a, up := newStallAgent(t, cfg, thinkingOnlyScript(), refusal, readTurn("c1"), contentTurn("done"))
		if res := runExchange(t, a, stallAsk); res.Faulted {
			t.Error("the Exchange faulted, want it finished at the user's effort")
		}
		assertEfforts(t, up, "high", "off", "high", "high")
		// One for the stalled reply the recovery discards, one for the refused request.
		if got := countEvents[domain.StreamResetEvent](sink.events); got != 2 {
			t.Errorf("StreamResetEvents = %d, want 2", got)
		}
	})

	t.Run("the re-send is refused too", func(t *testing.T) {
		a, up := newStallAgent(t, stallConfig(domain.EffortDialectKwargs), thinkingOnlyScript(), refusal, refusal)
		if res := runExchange(t, a, stallAsk); !res.Faulted {
			t.Error("the Exchange finished, want it faulted on the second refusal")
		}
		assertEfforts(t, up, "high", "off", "high")
	})
}

// What a stall is, and what it is not: visible text, a tool call, or no reasoning at all each make
// the reply something else, so a model that never stalls is never switched.
func TestReasoningStall_WhatCountsAsOne(t *testing.T) {
	call := []domain.ToolCall{{ID: "c1", Tool: "read_file", Arguments: json.RawMessage(`{"path":"a.go"}`)}}
	signed := []json.RawMessage{json.RawMessage(`{"type":"thinking","thinking":"","signature":"s"}`)}
	for _, tc := range []struct {
		name           string
		text, thinking string
		calls          []domain.ToolCall
		blocks         []json.RawMessage
		want           bool
	}{
		{name: "reasoning only", thinking: "plan", want: true},
		{name: "reasoning and blank text", text: " \n", thinking: "plan", want: true},
		{name: "signed blocks only", blocks: signed, want: true},
		{name: "reasoning and text", text: "Here it is.", thinking: "plan"},
		{name: "reasoning and a tool call", thinking: "plan", calls: call},
		{name: "reasoning, text and a tool call", text: "Reading.", thinking: "plan", calls: call},
		{name: "nothing at all"},
	} {
		for _, finish := range []domain.FinishReason{domain.FinishStop, domain.FinishLength} {
			resp := domain.NewResponse(tc.text, tc.thinking, tc.calls, finish, nil)
			resp.SetThinkingBlocks("m", tc.blocks)
			if got := isReasoningStall(resp); got != tc.want {
				t.Errorf("%s, ended by %v: isReasoningStall = %v, want %v", tc.name, finish, got, tc.want)
			}
		}
	}
}

// A model that reasons and then acts, and one that answers with nothing at all, keep the user's
// effort on every request although the key is on.
func TestReasoningStall_HealthyRepliesKeepTheEffort(t *testing.T) {
	reasonedRead := readTurn("c1")
	reasonedRead.Reasoning = "I should look at the file first."
	a, up := newStallAgent(t, stallConfig(domain.EffortDialectKwargs),
		reasonedRead, stubllm.Turn{}, readTurn("c2"), contentTurn("done"))
	if res := runExchange(t, a, stallAsk); res.Faulted {
		t.Error("the Exchange faulted, want it finished")
	}
	assertEfforts(t, up, "high", "high", "high", "high")
}

// Only a refusal that may be about the off rung earns the extra request: not a rate limit, not a
// server fault, not a fault the re-stream budget already covers, and none at all when the user's own
// effort is off, since the re-send would be the same request.
func TestReasoningStall_WhichRefusalsFallBack(t *testing.T) {
	for _, tc := range []struct {
		name      string
		code      int
		retryable bool
		effort    domain.ThinkingEffort
		want      bool
	}{
		{name: "400", code: http.StatusBadRequest, effort: domain.EffortHigh, want: true},
		{name: "422 with no effort set", code: http.StatusUnprocessableEntity, want: true},
		{name: "rate limit", code: http.StatusTooManyRequests, effort: domain.EffortHigh},
		{name: "transient 4xx", code: http.StatusRequestTimeout, retryable: true, effort: domain.EffortHigh},
		{name: "server fault", code: http.StatusInternalServerError, effort: domain.EffortHigh},
		{name: "no status", effort: domain.EffortHigh},
		{name: "the user's effort is off", code: http.StatusBadRequest, effort: domain.EffortOff},
	} {
		cfg := stallConfig(domain.EffortDialectKwargs)
		cfg.Profile.Thinking.Effort = tc.effort
		a, _ := newStallAgent(t, cfg)
		reply := completion{failed: true, retryable: tc.retryable, fault: provider.UpstreamFault{Code: tc.code}}
		if got := a.refusedReasoningOff(reply); got != tc.want {
			t.Errorf("%s: refusedReasoningOff = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A session restored mid-Exchange starts without the stall, and so does one restored over a live
// Agent that was holding it.
func TestReasoningStall_NotCarriedByASnapshot(t *testing.T) {
	a, _ := newStallAgent(t, stallConfig(domain.EffortDialectKwargs), thinkingOnlyScript(), readTurn("c1"))
	a.turns.reasoningStalled.Store(true)
	a.turns.restore(turnSnapshot{})
	if a.ReasoningPaused() {
		t.Error("ReasoningPaused() = true after a restore, want false")
	}
}

// A delegate keeps its own state: its stall leaves the parent's requests alone, and the parent's
// stall the delegate's, and what the delegate may ask is its own server's dialect.
func TestReasoningStall_IsPerAgent(t *testing.T) {
	parent, _ := newStallAgent(t, stallConfig(domain.EffortDialectKwargs), contentTurn("done"))
	child, err := parent.newChildAgent("call_sub", "the delegated task", "")
	if err != nil {
		t.Fatalf("child: %v", err)
	}
	parent.turns.reasoningStalled.Store(true)
	if child.ReasoningPaused() {
		t.Error("the parent's stall pauses the child")
	}
	parent.turns.reasoningStalled.Store(false)
	child.turns.reasoningStalled.Store(true)
	if parent.ReasoningPaused() || !child.ReasoningPaused() {
		t.Errorf("paused: parent %v, child %v; want false and true", parent.ReasoningPaused(), child.ReasoningPaused())
	}
	child.effortDialect = provider.EffortDialectOpenAI // a routed server that cannot switch reasoning off
	if child.ReasoningPaused() {
		t.Error("a child on a server that cannot switch reasoning off reports a pause")
	}
}

// cutCallScript is the stall a Qwen3.8-27B bench run showed (apogee-sim bundle
// mlx-community-qwen3-8-27b-4bit-20261221-103203): a reply cut off at the output cap that is nearly
// all reasoning, then one opening line and a write_file call cut off mid-arguments.
func cutCallScript() stubllm.Turn {
	return stubllm.Turn{
		Reasoning: strings.Repeat("the engine needs a two-pass compiler, a runtime and timers; ", 40),
		Text:      "Now the engine itself:",
		ToolCalls: []stubllm.ToolCall{{ID: "c0", Name: "write_file",
			Arguments: `{"path":"engine.js","content":"'use strict';\n\nfunction compile(src) {`}},
		FinishReason: "length",
		Usage:        &stubllm.Usage{Prompt: 25000, Completion: 32765},
	}
}

// A capped reply that showed little next to what it spent is a stall too, though it carries an
// opening line or a call cut off mid-arguments: the requests after it, the tool-call-repair retry and
// the cap re-send included, ask for reasoning off until the next intact write. With the key off,
// every request keeps the user's effort.
func TestReasoningStall_CappedReplyThatShowedLittle(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stall stubllm.Turn
		keyOn bool
		want  []string
	}{
		{name: "cut call, retried by tool-call-repair", stall: cutCallScript(), keyOn: true,
			want: []string{"high", "off", "off", "high"}},
		{name: "opening line, re-sent at the cap", stall: cappedPreambleScript(), keyOn: true,
			want: []string{"high", "off", "off", "high"}},
		{name: "cut call, key off", stall: cutCallScript(),
			want: []string{"high", "high", "high", "high"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := stallConfig(domain.EffortDialectKwargs)
			cfg.ReasoningOffAfterStall = tc.keyOn
			a, up := newStallAgent(t, cfg, tc.stall, readTurn("c1"), writeTurn("c2"), contentTurn("done"))

			if res := runExchange(t, a, stallAsk); res.Faulted {
				t.Errorf("the Exchange faulted, want it finished")
			}
			assertEfforts(t, up, tc.want...)
		})
	}
}

// Which capped replies count as having shown little: reasoning, no intact call, and text plus the
// cut calls' raw arguments at most one eighth of the spend. A reply that ended by itself, that never
// reasoned, that carries an intact call or that showed more is something else.
func TestReasoningStall_WhatCountsAsCappedMostlyReasoning(t *testing.T) {
	a, _ := newStallAgent(t, stallConfig(domain.EffortDialectKwargs))
	plan := strings.Repeat("plan the compiler, the runtime and the timers; ", 40) // ~1,900 bytes
	cut := func(raw string) domain.ToolCall {
		return domain.ToolCall{ID: "c1", Tool: "write_file", Arguments: json.RawMessage(`{}`),
			Malformed: &domain.MalformedArguments{Err: errors.New("unexpected end of JSON input"), Raw: raw}}
	}
	intact := domain.ToolCall{ID: "c1", Tool: "read_file", Arguments: json.RawMessage(`{"path":"a.go"}`)}
	for _, tc := range []struct {
		name           string
		text, thinking string
		calls          []domain.ToolCall
		finish         domain.FinishReason
		reported       int
		want           bool
	}{
		{name: "the bench shape", text: "Now the engine itself:", thinking: plan,
			calls:  []domain.ToolCall{cut(`{"path":"engine.js","content":"'use strict';`)},
			finish: domain.FinishLength, reported: 32765, want: true},
		{name: "the bench shape, no usage", text: "Now the engine itself:", thinking: plan,
			calls: []domain.ToolCall{cut(`{"path":"engine.js"`)}, finish: domain.FinishLength, want: true},
		{name: "an opening line only", text: "Now let me write the parser.", thinking: plan,
			finish: domain.FinishLength, reported: 32765, want: true},
		{name: "reasoning only", thinking: plan, finish: domain.FinishLength, reported: 32765, want: true},
		{name: "ended by itself", text: "Now the engine itself:", thinking: plan,
			finish: domain.FinishStop, reported: 32765},
		{name: "mostly text", text: strings.Repeat("the answer goes on; ", 200), thinking: "plan",
			finish: domain.FinishLength, reported: 1000},
		{name: "a cut call that showed much", thinking: "plan",
			calls:  []domain.ToolCall{cut(`{"path":"engine.js","content":"` + strings.Repeat("x", 20000))},
			finish: domain.FinishLength, reported: 6000},
		{name: "an intact call", text: "Reading.", thinking: plan, calls: []domain.ToolCall{intact},
			finish: domain.FinishLength, reported: 32765},
		{name: "an intact call beside a cut one", thinking: plan,
			calls:  []domain.ToolCall{intact, cut(`{"path":"b.go"`)},
			finish: domain.FinishLength, reported: 32765},
		{name: "no reasoning", text: "Now:", finish: domain.FinishLength, reported: 32765},
		{name: "nothing at all", finish: domain.FinishLength},
	} {
		resp := domain.NewResponse(tc.text, tc.thinking, tc.calls, tc.finish, nil)
		if got := a.isCappedMostlyReasoning(resp, tc.reported); got != tc.want {
			t.Errorf("%s: isCappedMostlyReasoning = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// untilEndConfig is stallConfig with `reasoning-off-until-exchange-end` on beside the key it extends.
func untilEndConfig() domain.Config {
	cfg := stallConfig(domain.EffortDialectKwargs)
	cfg.ReasoningOffUntilExchangeEnd = true
	return cfg
}

// With `reasoning-off-until-exchange-end` on, writes do not end a stall: reasoning stays off to the
// Exchange's end. The next Exchange starts at the user's effort, and a stall there starts it again.
func TestReasoningStall_UntilExchangeEndOutlastsWrites(t *testing.T) {
	a, up := newStallAgent(t, untilEndConfig(),
		thinkingOnlyScript(), writeTurn("c1"), writeTurn("c2"), contentTurn("done"),
		writeTurn("c3"), thinkingOnlyScript(), writeTurn("c4"), contentTurn("done"))

	runExchange(t, a, stallAsk)
	assertEfforts(t, up, "high", "off", "off", "off")
	if a.ReasoningPausedUntilExchangeEnd() {
		t.Error("ReasoningPausedUntilExchangeEnd() = true after the Exchange ended, want false")
	}

	runExchange(t, a, "and now?")
	assertEfforts(t, up, "high", "off", "off", "off", "high", "high", "off", "off")
}

// A cut starts `reasoning-off-until-exchange-end` as a stall does: the writes after it end nothing.
func TestReasoningCut_OffUntilTheExchangeEnds(t *testing.T) {
	sink := &recordingSink{}
	cfg := cutConfig(sink)
	cfg.ReasoningOffUntilExchangeEnd = true
	a, up := newStallAgent(t, cfg,
		runawayTurn(), writeTurn("c1"), writeTurn("c2"), contentTurn("done"), contentTurn("done"))

	runExchange(t, a, stallAsk)
	runExchange(t, a, "and now?")

	assertEfforts(t, up, "high", "off", "off", "off", "high")
	assertCuts(t, sink.events, 1)
}

// A server that refuses the off rung still ends the stall under `reasoning-off-until-exchange-end`.
func TestReasoningStall_UntilExchangeEndYieldsToARefusal(t *testing.T) {
	refusal := stubllm.Turn{HTTP: &stubllm.HTTPReply{Status: http.StatusBadRequest,
		Body: `{"error":{"message":"Reasoning is mandatory for this endpoint and cannot be disabled."}}`}}
	a, up := newStallAgent(t, untilEndConfig(),
		thinkingOnlyScript(), writeTurn("c1"), refusal, writeTurn("c2"), contentTurn("done"))

	if res := runExchange(t, a, stallAsk); res.Faulted {
		t.Error("the Exchange faulted, want it finished at the user's effort")
	}

	assertEfforts(t, up, "high", "off", "off", "high", "high")
}

// `reasoning-off-until-exchange-end` changes nothing where it has nothing to extend: with
// `reasoning-off-after-stall` off, under Bypass, and in a task that writes no file, every request and
// event is the one sent and told without it.
func TestReasoningStall_UntilExchangeEndInertWhereItMustBe(t *testing.T) {
	writes := []stubllm.Turn{thinkingOnlyScript(), writeTurn("c1"), writeTurn("c2"), contentTurn("done")}
	for _, tc := range []struct {
		name      string
		configure func(*domain.Config)
		script    []stubllm.Turn
	}{
		{name: "reasoning-off-after-stall off", script: writes,
			configure: func(cfg *domain.Config) { cfg.ReasoningOffAfterStall = false }},
		{name: "Bypass", script: writes,
			configure: func(cfg *domain.Config) { cfg.Bypass = true }},
		{name: "a task that writes nothing", configure: func(*domain.Config) {},
			script: []stubllm.Turn{thinkingOnlyScript(), readTurn("c1"), readTurn("c2"), contentTurn("done")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			onCfg := untilEndConfig()
			tc.configure(&onCfg)
			offCfg := onCfg
			offCfg.ReasoningOffUntilExchangeEnd = false

			on, off := traceCutRun(t, onCfg, 0, tc.script...), traceCutRun(t, offCfg, 0, tc.script...)

			if !reflect.DeepEqual(on.bodies, off.bodies) {
				t.Errorf("request bodies with the key on = %q\nwithout = %q", on.bodies, off.bodies)
			}
			if !reflect.DeepEqual(on.events, off.events) {
				t.Errorf("events with the key on = %+v\nwithout = %+v", on.events, off.events)
			}
		})
	}
}

// The key is read as a write commits: switched off while a stall holds, it lets the next write end it.
func TestReasoningStall_UntilExchangeEndLiveSwitch(t *testing.T) {
	a, up := newStallAgent(t, untilEndConfig(),
		thinkingOnlyScript(), writeTurn("c1"), writeTurn("c2"), contentTurn("done"))

	stepOnce(t, a, stallAsk) // the stall, its retry and the first write
	if !a.ReasoningPaused() {
		t.Fatal("ReasoningPaused() = false after the first write, want true")
	}
	if !a.ReasoningPausedUntilExchangeEnd() {
		t.Error("ReasoningPausedUntilExchangeEnd() = false with the key on, want true")
	}
	mustSetReactions(t, a, domain.Generation{ReasoningOffAfterStall: true})
	if !a.ReasoningPaused() || a.ReasoningPausedUntilExchangeEnd() {
		t.Errorf("with the key off: paused %v, until the Exchange's end %v; want true and false",
			a.ReasoningPaused(), a.ReasoningPausedUntilExchangeEnd())
	}
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	assertEfforts(t, up, "high", "off", "off", "high")
}
