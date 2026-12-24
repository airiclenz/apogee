package main

// `reasoning-off-after-stall`, and with it the reasoning cut and
// `reasoning-off-until-exchange-end`, driven through the composed binary: the key and the profile's effort
// come from a real config file, the dial from a real discovery probe, the effort from the requests
// the stub logged and the footer from the painted frame. The engine's own rules — both endings, both
// retries, every way a stall ends — are pinned in internal/agent/reasoningstall_test.go, and the
// cut's in internal/agent/reasoningcut_test.go.

import (
	"reflect"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

const (
	stallModelID   = "stall-model"
	stallPrompt    = "Please implement the parser."
	stallRetryGate = "stall-retry-held"
	stallAfterGate = "stall-after-write-held"
	stallReply     = "The parser is in place."

	// stallConfig switches the key on, pins the model's effort, and lets write_file run unasked.
	stallConfig = sidePanelOffConfig + `
reasoning-off-after-stall: true
mode: allow-edits
model-profiles:
  stall-model:
    thinking:
      effort: high
`
)

// The two efforts these tests see on the wire: the profile's level, and reasoning switched off.
var (
	effortHigh = map[string]any{"reasoning_effort": "high"}
	effortOff  = map[string]any{"enable_thinking": false}
)

// stallDiscovery describes a server whose chat template takes the `kwargs` effort dialect.
func stallDiscovery() stubllm.Discovery {
	return stubllm.Discovery{Props: &stubllm.Props{
		NCtx: 32768, TotalSlots: 1, ChatTemplate: "{% if enable_thinking %}{{ reasoning_effort }}{% endif %}",
	}}
}

// requestEfforts lists the effort of every request the stub served, the title call's left out.
func requestEfforts(stub *stubllm.Server) []map[string]any {
	var efforts []map[string]any
	for _, r := range stub.Requests() {
		if last := r.Messages[len(r.Messages)-1]; !strings.Contains(last.Content, footerModelTitleRequest) {
			efforts = append(efforts, r.Effort.ChatTemplateKwargs)
		}
	}
	return efforts
}

// footerEffort is the condition that the footer shows effort beside the stub model.
func footerEffort(t *testing.T, drv *tuitest.Driver, effort string) func() bool {
	return func() bool { return strings.Contains(footerRow(t, drv.Frame()), stallModelID+" ✦ "+effort+" ") }
}

// TestE2EReasoningStallShowsOffUntilTheWrite holds the retry after a stall, and then the request
// after the write, so each footer claim is read off a run that is waiting in exactly that state.
func TestE2EReasoningStallShowsOffUntilTheWrite(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{
		Model:     stallModelID,
		Discovery: stallDiscovery(),
		Turns: []stubllm.Turn{
			{When: &stubllm.Match{LastMessage: footerModelTitleRequest}, Repeat: true, Text: "Parser"},
			{Reasoning: "I will plan the whole parser first."},
			{Await: stallRetryGate, ToolCalls: []stubllm.ToolCall{
				{Name: "write_file", Arguments: `{"path":"parser.go","content":"package parser\n"}`},
			}},
			{Await: stallAfterGate, Text: stallReply},
		},
	})
	drv := tuitest.NewDriver(t, liveStateSize)
	sess := launchTUIConfigured(t, drv, stub, stallConfig)
	waitIdle(drv)
	drv.WaitFor(footerEffort(t, drv, "high"))

	submit(drv, stallPrompt)
	drv.WaitFor(footerEffort(t, drv, "off"))

	stub.Release(stallRetryGate)
	drv.WaitFor(footerEffort(t, drv, "high"))

	stub.Release(stallAfterGate)
	drv.WaitText(stallReply)
	waitIdle(drv)
	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}

	want := []map[string]any{effortHigh, effortOff, effortHigh}
	if got := requestEfforts(stub); !reflect.DeepEqual(got, want) {
		t.Errorf("request efforts = %v, want %v", got, want)
	}
}

// TestE2EReasoningCutStaysOffUntilTheExchangeEnds cuts the first reply with the return key on. The
// narration in front of the second write is what dates the middle footer claim: a frame that shows
// it was painted after the request that followed the first write. An /effort made then has to name the
// exchange's end alone; its "auto" row leaves the effort as it was.
func TestE2EReasoningCutStaysOffUntilTheExchangeEnds(t *testing.T) {
	t.Parallel()

	const narration = "The parser file is there, now its test."
	secondWrite := writeFileTurn("call_2", "parser_test.go", "package parser\n")
	secondWrite.Text = narration
	stub := stubllm.New(t, stubllm.Script{
		Model:     stallModelID,
		Discovery: stallDiscovery(),
		Turns: []stubllm.Turn{
			{When: &stubllm.Match{LastMessage: footerModelTitleRequest}, Repeat: true, Text: "Parser"},
			overlongReasoning(reasoningCutPace, stubllm.Turn{Text: "never shown"}),
			{Await: stallRetryGate, ToolCalls: writeFileTurn("call_1", "parser.go", "package parser\n").ToolCalls},
			secondWrite,
			{Await: stallAfterGate, Text: stallReply},
		},
	})
	drv := tuitest.NewDriver(t, liveStateSize)
	sess := launchTUIConfigured(t, drv, stub, stallConfig+"      cut-tokens: 50\n"+returnLaterConfig)
	waitIdle(drv)
	drv.WaitFor(footerEffort(t, drv, "high"))

	submit(drv, stallPrompt)
	drv.WaitText("reasoning cut off after about")
	drv.WaitFor(footerEffort(t, drv, "off"))

	stub.Release(stallRetryGate)
	drv.WaitText(narration)
	if !footerEffort(t, drv, "off")() {
		t.Errorf("the footer after the write = %q, want the effort still off", footerRow(t, drv.Frame()))
	}
	typeSubmit(drv, "/effort")
	drv.WaitText("thinking effort — how hard the model thinks")
	drv.Type("auto")
	drv.Press(tuitest.Enter)
	drv.WaitText("applies after the end of this exchange")

	stub.Release(stallAfterGate)
	drv.WaitText(stallReply)
	waitIdle(drv)
	drv.WaitFor(footerEffort(t, drv, "high"))
	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}

	want := []map[string]any{effortHigh, effortOff, effortOff, effortOff}
	if got := requestEfforts(stub); !reflect.DeepEqual(got, want) {
		t.Errorf("request efforts = %v, want %v", got, want)
	}
}
