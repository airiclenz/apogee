package main

// `reasoning-off-after-stall`, driven through the composed binary: the key and the profile's effort
// come from a real config file, the dial from a real discovery probe, the effort from the requests
// the stub logged and the footer from the painted frame. The engine's own rules — both endings, both
// retries, every way a stall ends — are pinned in internal/agent/reasoningstall_test.go.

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

// TestE2EReasoningStallShowsOffUntilTheWrite holds the retry after a stall, and then the request
// after the write, so each footer claim is read off a run that is waiting in exactly that state.
func TestE2EReasoningStallShowsOffUntilTheWrite(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{
		Model: stallModelID,
		Discovery: stubllm.Discovery{Props: &stubllm.Props{
			NCtx: 32768, TotalSlots: 1, ChatTemplate: "{% if enable_thinking %}{{ reasoning_effort }}{% endif %}",
		}},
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
	footerSays := func(effort string) func() bool {
		return func() bool { return strings.Contains(footerRow(t, drv.Frame()), stallModelID+" ✦ "+effort+" ") }
	}
	drv.WaitFor(footerSays("high"))

	submit(drv, stallPrompt)
	drv.WaitFor(footerSays("off"))

	stub.Release(stallRetryGate)
	drv.WaitFor(footerSays("high"))

	stub.Release(stallAfterGate)
	drv.WaitText(stallReply)
	waitIdle(drv)
	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}

	var efforts []map[string]any
	for _, r := range stub.Requests() {
		if last := r.Messages[len(r.Messages)-1]; !strings.Contains(last.Content, footerModelTitleRequest) {
			efforts = append(efforts, r.Effort.ChatTemplateKwargs)
		}
	}
	want := []map[string]any{{"reasoning_effort": "high"}, {"enable_thinking": false}, {"reasoning_effort": "high"}}
	if !reflect.DeepEqual(efforts, want) {
		t.Errorf("request efforts = %v, want %v", efforts, want)
	}
}
