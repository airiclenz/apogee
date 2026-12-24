package main

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
)

const (
	// reasoningCutConfig pins the model's effort and gives it a limit its first reply runs far past.
	reasoningCutConfig = `auto-title: false
reasoning-off-after-stall: true
model-profiles:
  stall-model:
    thinking:
      effort: high
      cut-tokens: 50
`
	returnLaterConfig = "reasoning-off-until-exchange-end: true\n"
)

// reasoningCutPace streams an overlong reply over many seconds, so a cut lands while the server is
// still writing and the attempt reads as cancelled rather than complete.
var reasoningCutPace = testtime.Fixed(20 * time.Millisecond)

// overlongReasoning scripts a reply whose reasoning runs to about forty times the limit in
// reasoningCutConfig before the rest of reply streams.
func overlongReasoning(pace time.Duration, reply stubllm.Turn) stubllm.Turn {
	reply.Reasoning = strings.Repeat("Then I weigh the next option. ", 270)
	reply.ChunkRunes = 10
	reply.TokenDelay = pace
	return reply
}

// headlessReasoningRun drives `apogee headless --format json` with the real engine against turns, on
// a server whose template takes the `kwargs` effort dialect. configYAML is appended to the home's
// config.
func headlessReasoningRun(t *testing.T, configYAML string, turns []stubllm.Turn, args ...string) cutRun {
	t.Helper()
	assertNoAmbientApogeeConfig(t)

	stub := stubllm.New(t, stubllm.Script{Model: stallModelID, Discovery: stallDiscovery(), Turns: turns})
	r := cutRun{upstream: stub, home: eventLinesHome(t, stub.URL, stub.Model), workspace: e2eWorkspace(t)}
	appendHomeConfig(t, r.home, configYAML)

	cmd := newHeadlessCommandWith(headlessDeps{confiner: func() apogee.Confiner { return fenceableHost }})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{
		"--config", r.home, "--workspace", r.workspace, "--format", "json", "--mode", "auto",
	}, args...))
	r.err = cmd.ExecuteContext(context.Background())
	r.out, r.errOut = outBuf.String(), errBuf.String()
	return r
}

// linesOfKind lists the positions of the lines that carry one kind of event.
func linesOfKind(lines []map[string]any, kind string) []int {
	var at []int
	for i, line := range lines {
		if line["event"] == kind {
			at = append(at, i)
		}
	}
	return at
}

// lineData is one Event line's data object.
func lineData(t *testing.T, line map[string]any) map[string]any {
	t.Helper()
	data, ok := line["data"].(map[string]any)
	if !ok {
		t.Fatalf("the line carries no data object: %v", line)
	}
	return data
}

// The trace of a cut: the reasoning that streamed, the cancelled attempt, the cut that measures that
// reasoning, the reset that discards it, and then the same request again with reasoning off.
func TestHeadlessReasoningCutAsEventLines(t *testing.T) {
	r := headlessReasoningRun(t, reasoningCutConfig, []stubllm.Turn{
		overlongReasoning(reasoningCutPace, stubllm.Turn{Text: "never shown", Usage: &stubllm.Usage{Prompt: 900, Completion: 2000}}),
		{Text: stallReply, Usage: &stubllm.Usage{Prompt: 900, Completion: 10}},
	}, stallPrompt)

	if r.err != nil {
		t.Fatalf("headless: %v (stderr: %q)", r.err, r.errOut)
	}
	lines := jsonEventLines(t, r.out)
	assertEventLineEnvelopes(t, lines)
	cuts := linesOfKind(lines, "reasoning_cut")
	if len(cuts) != 1 {
		t.Fatalf("stdout carried %d reasoning_cut lines, want 1:\n%s", len(cuts), r.out)
	}
	cutAt := cuts[0]

	reasoned := 0
	for _, i := range linesOfKind(lines[:cutAt], "reasoning") {
		text, _ := lineData(t, lines[i])["text"].(string)
		reasoned += len(text)
	}
	cut := lineData(t, lines[cutAt])
	if tokens, _ := cut["tokens"].(float64); cut["limit"] != float64(50) || tokens < 50 {
		t.Errorf("reasoning_cut = %v, want limit 50 and at least 50 tokens", cut)
	}
	if reasoned == 0 || cut["chars"] != float64(reasoned) {
		t.Errorf("reasoning_cut chars = %v, want the %d bytes of the reasoning lines before it", cut["chars"], reasoned)
	}

	attempts := linesOfKind(lines[:cutAt], "upstream_attempt")
	if len(attempts) != 1 {
		t.Fatalf("%d upstream_attempt lines precede the cut, want 1", len(attempts))
	}
	if outcome := lineData(t, lines[attempts[0]])["outcome"]; outcome != "cancelled" {
		t.Errorf("the cut request's attempt = %v, want cancelled", outcome)
	}
	resets := linesOfKind(lines, "stream_reset")
	if len(resets) != 1 || resets[0] < cutAt {
		t.Errorf("stream_reset lines at %v, want one after the cut at %d", resets, cutAt)
	}
	// Both replies script a usage block, so the one line is the second request's.
	if usage := linesOfKind(lines, "usage"); len(usage) != 1 || usage[0] < cutAt {
		t.Errorf("usage lines at %v, want one after the cut at %d", usage, cutAt)
	}

	if got, want := requestEfforts(r.upstream), []map[string]any{effortHigh, effortOff}; !reflect.DeepEqual(got, want) {
		t.Errorf("request efforts = %v, want %v", got, want)
	}
	_, finished := finishedFrame(t, lines)
	wantExitCode(t, finished, 0)
	if finished["final_text"] != stallReply {
		t.Errorf("final_text = %q, want %q", finished["final_text"], stallReply)
	}
}

// How long reasoning stays off after a cut: until the first write, or with the return key on past
// every write of the Exchange. Bypass takes both keys away, so its first reply plays to its end.
func TestHeadlessReasoningCutReturn(t *testing.T) {
	tests := []struct {
		name     string
		config   string
		pace     time.Duration
		args     []string
		wantCuts int
		want     []map[string]any
	}{
		{
			name: "back after the first write", config: reasoningCutConfig, pace: reasoningCutPace,
			wantCuts: 1, want: []map[string]any{effortHigh, effortOff, effortHigh, effortHigh},
		},
		{
			name: "off until the exchange ends", config: reasoningCutConfig + returnLaterConfig, pace: reasoningCutPace,
			wantCuts: 1, want: []map[string]any{effortHigh, effortOff, effortOff, effortOff},
		},
		{
			name: "bypass", config: reasoningCutConfig + returnLaterConfig, args: []string{"--bypass"},
			wantCuts: 0, want: []map[string]any{effortHigh, effortHigh, effortHigh, effortHigh},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := headlessReasoningRun(t, tc.config, []stubllm.Turn{
				overlongReasoning(tc.pace, writeFileTurn("call_0", "zero.txt", "zero")),
				writeFileTurn("call_1", "first.txt", "one"),
				writeFileTurn("call_2", "second.txt", "two"),
				{Text: stallReply},
			}, append(tc.args, stallPrompt)...)

			if r.err != nil {
				t.Fatalf("headless: %v (stderr: %q)", r.err, r.errOut)
			}
			r.upstream.AssertConsumed(t)
			lines := jsonEventLines(t, r.out)
			if got := len(linesOfKind(lines, "reasoning_cut")); got != tc.wantCuts {
				t.Errorf("stdout carried %d reasoning_cut lines, want %d", got, tc.wantCuts)
			}
			if got := requestEfforts(r.upstream); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("request efforts = %v, want %v", got, tc.want)
			}
			_, finished := finishedFrame(t, lines)
			wantExitCode(t, finished, 0)
		})
	}
}
