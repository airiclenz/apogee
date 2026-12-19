package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/daemon"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/run"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tools"
)

// The two halves of the cut-off answer these tests script, and how a run reports them together.
const (
	cutFirst  = "The parser reads the file in three steps, of which the first is"
	cutRest   = "tokenizing it."
	cutJoined = cutFirst + "\n" + cutRest
)

// cutReply is a reply that ended at the output cap with an answer on it.
func cutReply(text string) stubllm.Turn {
	return stubllm.Turn{Text: text, FinishReason: "length"}
}

// writeFileTurn is a Turn whose one tool call writes content to path.
func writeFileTurn(id, path, content string) stubllm.Turn {
	return stubllm.Turn{ToolCalls: []stubllm.ToolCall{{
		ID: id, Name: "write_file", Arguments: fmt.Sprintf(`{"path":%q,"content":%q}`, path, content),
	}}}
}

// cutRun is what one `apogee headless` invocation over a scripted upstream left behind.
type cutRun struct {
	out, errOut, home, workspace string
	err                          error
	upstream                     *stubllm.Server
}

// headlessCutRun drives the real engine through `apogee headless` against turns. homeYAML is
// appended to the home's config.
func headlessCutRun(t *testing.T, homeYAML string, turns []stubllm.Turn, args ...string) cutRun {
	t.Helper()
	assertNoAmbientApogeeConfig(t)
	t.Setenv(config.EnvMode, "")

	srv := stubllm.New(t, stubllm.Script{Model: "cut-model", Turns: turns})
	r := cutRun{upstream: srv, home: eventLinesHome(t, srv.URL, srv.Model), workspace: e2eWorkspace(t)}
	appendHomeConfig(t, r.home, "auto-title: false\n"+homeYAML)

	cmd := newHeadlessCommandWith(headlessDeps{confiner: func() apogee.Confiner { return fenceableHost }})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{"--config", r.home, "--workspace", r.workspace}, args...))
	r.err = cmd.ExecuteContext(context.Background())
	r.out, r.errOut = outBuf.String(), errBuf.String()
	return r
}

// messageLines lists the text and finish reason of every `message` line.
func messageLines(lines []map[string]any) [][2]string {
	var got [][2]string
	for _, line := range lines {
		if line["event"] != "message" {
			continue
		}
		data, _ := line["data"].(map[string]any)
		text, _ := data["text"].(string)
		reason, _ := data["finish_reason"].(string)
		got = append(got, [2]string{text, reason})
	}
	return got
}

// A headless run whose final reply was cut off goes on once and ends whole: stdout carries both
// parts in order and the run exits 0. Nobody has to ask for it, and --bypass changes nothing.
func TestHeadlessContinuesACutOffReply(t *testing.T) {
	for _, args := range [][]string{{"explain"}, {"--bypass", "explain"}, {"--no-save", "explain"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := headlessCutRun(t, "", []stubllm.Turn{cutReply(cutFirst), {Text: cutRest}}, args...)

			if r.err != nil {
				t.Fatalf("headless: %v (stderr: %q)", r.err, r.errOut)
			}
			r.upstream.AssertConsumed(t)
			if got := strings.TrimSpace(r.out); got != cutJoined {
				t.Errorf("stdout = %q, want %q", got, cutJoined)
			}
			if !strings.Contains(r.errOut, "turns: 2") || strings.Contains(r.errOut, "cut off") {
				t.Errorf("stderr = %q, want a summary counting both Turns and no cut-off mark", r.errOut)
			}
		})
	}
}

// The same run as Event lines: each part is a `message` line with its own finish reason, and the
// closing frame holds both parts and says the answer is whole.
func TestHeadlessContinuedRunAsEventLines(t *testing.T) {
	r := headlessCutRun(t, "", []stubllm.Turn{cutReply(cutFirst), {Text: cutRest}}, "--format", "json", "explain")

	if r.err != nil {
		t.Fatalf("headless: %v (stderr: %q)", r.err, r.errOut)
	}
	lines := jsonEventLines(t, r.out)
	assertEventLineEnvelopes(t, lines)
	if got, want := messageLines(lines), [][2]string{{cutFirst, "length"}, {cutRest, "stop"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("message lines = %q, want %q", got, want)
	}
	_, data := finishedFrame(t, lines)
	wantExitCode(t, data, 0)
	if data["final_text"] != cutJoined || data["cut_off"] != false || data["turns"] != float64(2) {
		t.Errorf("run_finished = (final_text %q, cut_off %v, turns %v), want (%q, false, 2)",
			data["final_text"], data["cut_off"], data["turns"], cutJoined)
	}
}

// A continuation that is cut off too ends the run faulted, in both formats: exit 3, the cap and the
// key that raises it named, and both parts still printed.
func TestHeadlessFaultsWhenCutOffTwice(t *testing.T) {
	turns := []stubllm.Turn{cutReply(cutFirst), cutReply(cutRest), {Text: "never asked for"}}

	t.Run("text", func(t *testing.T) {
		r := headlessCutRun(t, "", turns, "explain")

		if code := exitCodeFor(r.err); r.err == nil || code != exitRunFaulted {
			t.Fatalf("err = %v (exit code %d), want exit %d", r.err, code, exitRunFaulted)
		}
		if !strings.Contains(r.err.Error(), "max-output-tokens:") || !strings.Contains(r.err.Error(), "output cap") {
			t.Errorf("err = %q, want it to name the cap and the key that raises it", r.err)
		}
		if got := strings.TrimSpace(r.out); got != cutJoined {
			t.Errorf("stdout = %q, want %q", got, cutJoined)
		}
		if !strings.Contains(r.errOut, " · cut off") {
			t.Errorf("stderr = %q, want the summary marked cut off", r.errOut)
		}
		if got := len(r.upstream.Requests()); got != 2 {
			t.Errorf("the run made %d requests, want 2", got)
		}
	})
	t.Run("json", func(t *testing.T) {
		r := headlessCutRun(t, "", turns, "--format", "json", "explain")

		lines := jsonEventLines(t, r.out)
		_, data := finishedFrame(t, lines)
		wantExitCode(t, data, exitRunFaulted)
		if data["faulted"] != true || data["cut_off"] != true || data["final_text"] != cutJoined {
			t.Errorf("run_finished = (faulted %v, cut_off %v, final_text %q), want (true, true, %q)",
				data["faulted"], data["cut_off"], data["final_text"], cutJoined)
		}
		var errs []any
		for _, line := range lines {
			if line["event"] == "error" {
				errs = append(errs, line["data"].(map[string]any)["err"])
			}
		}
		if !reflect.DeepEqual(errs, []any{data["fault"]}) {
			t.Errorf("error lines = %v, want run_finished.fault once, %q", errs, data["fault"])
		}
	})
}

// With no room in the budget for another Turn nothing more is sent: the budget's own exit code, and
// the reply reported as cut.
func TestHeadlessBudgetLeavesNoRoomToContinue(t *testing.T) {
	turns := []stubllm.Turn{cutReply(cutFirst), {Text: "never asked for"}}

	r := headlessCutRun(t, "", turns, "--format", "json", "--max-turns", "1", "explain")

	if code := exitCodeFor(r.err); code != exitBudgetStop {
		t.Fatalf("err = %v (exit code %d), want exit %d", r.err, code, exitBudgetStop)
	}
	if got := len(r.upstream.Requests()); got != 1 {
		t.Errorf("the run made %d requests, want 1", got)
	}
	_, data := finishedFrame(t, jsonEventLines(t, r.out))
	wantExitCode(t, data, exitBudgetStop)
	if data["cut_off"] != true || data["faulted"] != false || data["final_text"] != cutFirst {
		t.Errorf("run_finished = (cut_off %v, faulted %v, final_text %q), want (true, false, %q)",
			data["cut_off"], data["faulted"], data["final_text"], cutFirst)
	}
}

// A --recipe run is continued like any other, and the recipe itself runs once: the continuation is a
// plain message, not a second launch.
func TestHeadlessContinuesACutOffRecipeReply(t *testing.T) {
	upstream := stubllm.New(t, stubllm.Script{
		Discovery: stubllm.Discovery{Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}}},
		Turns: []stubllm.Turn{
			{When: &stubllm.Match{LastMessage: "check alpha in src"}, ToolCalls: []stubllm.ToolCall{{
				ID: "call_1", Name: tools.FinishToolName, Arguments: `{"status":"ok","summary":"alpha checked"}`,
			}}},
			cutReply(cutFirst), {Text: cutRest},
		},
	})

	out, errOut, err := recipeHeadless(t, upstream, sweepRecipeSkill("    default: src\n"), "--recipe", "sweep")

	if err != nil {
		t.Fatalf("headless --recipe: %v (stderr: %q)", err, errOut)
	}
	upstream.AssertConsumed(t)
	if len(upstream.Unmatched()) > 0 || len(upstream.Requests()) != 3 {
		t.Errorf("the run made %d requests (%d unanticipated), want 3", len(upstream.Requests()), len(upstream.Unmatched()))
	}
	if got := strings.TrimSpace(out); got != cutJoined {
		t.Errorf("stdout = %q, want %q", got, cutJoined)
	}
}

// The undo line a continued run prints, followed as printed, takes back what both Exchanges wrote.
func TestHeadlessContinuedRunIsUndoneInOneConfirm(t *testing.T) {
	requireSnapshotStore(t)
	r := headlessCutRun(t, "", []stubllm.Turn{
		writeFileTurn("call_1", "first.txt", "one"), cutReply(cutFirst),
		writeFileTurn("call_2", "second.txt", "two"), {Text: cutRest},
	}, "--mode", "auto", "write both files")
	if r.err != nil {
		t.Fatalf("headless: %v (stderr: %q)", r.err, r.errOut)
	}
	files := []string{filepath.Join(r.workspace, "first.txt"), filepath.Join(r.workspace, "second.txt")}
	for _, file := range files {
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("the run did not write %s: %v", file, err)
		}
	}

	id := undoIDFromReport(t, r.errOut)
	preview, err := runUndoCmd(t, r.home, id)
	if err != nil {
		t.Fatalf("undo preview: %v", err)
	}
	if _, err := runUndoCmd(t, r.home, id, "confirm", undoGenerationFromPreview(t, preview, id)); err != nil {
		t.Fatalf("undo confirm: %v", err)
	}

	for _, file := range files {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Errorf("%s survived the one confirm (err %v)", file, err)
		}
	}
	rec, err := session.NewStore(filepath.Join(r.home, "sessions")).Load(id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if rec.Meta.UserMsgs != 2 {
		t.Errorf("Meta.UserMsgs = %d, want 2", rec.Meta.UserMsgs)
	}
}

// A continuation is an Exchange of its own, so an `exchange-finished` Reaction fires for both, and a
// continuation cut off too fires the `error` one (docs/manual/headless.md says so).
func TestHeadlessContinuationFiresReactions(t *testing.T) {
	requireHookShell(t)
	marker := filepath.Join(t.TempDir(), "fired")
	home := fmt.Sprintf("reactions:\n  - id: count\n    on: [exchange-finished, error]\n"+
		"    run: [\"sh\", \"-c\", \"echo $APOGEE_REACTION_EVENT >> \\\"$0\\\"\", %q]\n", marker)

	r := headlessCutRun(t, home, []stubllm.Turn{cutReply(cutFirst), cutReply(cutRest)}, "explain")

	if code := exitCodeFor(r.err); code != exitRunFaulted {
		t.Fatalf("err = %v (exit code %d), want exit %d", r.err, code, exitRunFaulted)
	}
	fired, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("no Reaction fired: %v (stderr: %q)", err, r.errOut)
	}
	if got, want := strings.Fields(string(fired)), []string{"exchange-finished", "exchange-finished", "error"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the Reactions fired for %v, want %v", got, want)
	}
}

// Only headless asks for the continuation: its own runner sets it on the Spec, and the Spec raise
// builds for every Driver — the daemon's and a /schedule Firing's included — leaves it unset.
func TestOnlyHeadlessAsksForAContinuation(t *testing.T) {
	t.Run("headless", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{Turns: 1}}
		if _, _, err := headlessRun(t, stub, "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}
		if !stub.spec.ContinueCutOff {
			t.Error("headless did not ask for the continuation")
		}
	})
	t.Run("a raised Firing", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{Turns: 1}}
		in := raiseInputs(t, stub, heartbeat.Beat{State: heartbeat.Up})
		if _, _, err := raise(context.Background(), in, "a prompt", nil, nil, nil, nil); err != nil {
			t.Fatalf("raise: %v", err)
		}
		if !stub.called || stub.spec.ContinueCutOff {
			t.Errorf("raise handed the runner (called %v, ContinueCutOff %v), want a Spec that does not ask",
				stub.called, stub.spec.ContinueCutOff)
		}
	})
	t.Run("the daemon", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		if harness.fire(t, entryFor(t, "nightly", daemon.Action{Server: "box"})).ContinueCutOff {
			t.Error("a daemon Firing asks for the continuation")
		}
	})
}
