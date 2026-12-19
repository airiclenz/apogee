package run

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// The two halves of the cut answer these tests script, and what they read as joined.
const (
	cutHalf    = "The parser reads the file in three steps, of which the first is"
	restHalf   = "tokenizing it."
	joinedText = cutHalf + "\n" + restHalf
)

// cutTurn is a reply that ended at the output cap with an answer on it.
func cutTurn(text string) stubllm.Turn {
	return stubllm.Turn{Text: text, FinishReason: "length"}
}

// writeTurn is a Turn whose one tool call writes content to path.
func writeTurn(id, path, content string) stubllm.Turn {
	return stubllm.Turn{ToolCalls: []stubllm.ToolCall{{
		ID: id, Name: "write_file", Arguments: `{"path":"` + path + `","content":"` + content + `"}`,
	}}}
}

// continuingSpec is planSpec with the continuation asked for, as headless asks for it.
func continuingSpec(endpoint string) Spec {
	spec := planSpec(endpoint, "explain the parser")
	spec.ContinueCutOff = true
	return spec
}

// onceOK runs spec and fails the test on an error from Once itself.
func onceOK(t *testing.T, spec Spec) Result {
	t.Helper()
	res, err := Once(context.Background(), spec)
	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	return res
}

// savedEntries loads a Firing's record and returns it with its decoded transcript.
func savedEntries(t *testing.T, store *session.Store, id string) (session.Record, []session.Entry) {
	t.Helper()
	rec, err := store.Load(id)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	entries, err := session.DecodeTranscript(rec.Transcript)
	if err != nil {
		t.Fatalf("DecodeTranscript: %v", err)
	}
	return rec, entries
}

// A final reply cut off at the output cap is continued once: the model reads its own cut answer and
// the one message asking for the rest, and the run ends whole, with both parts in the final text,
// the record, the live journal and the count of user messages.
func TestOnceContinuesACutOffFinalReply(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{cutTurn(cutHalf), {Text: restHalf}}})
	store := session.NewStore(t.TempDir())
	journal := &recordingJournal{}
	spec := continuingSpec(up.URL)
	spec.Store = store
	spec.RecordID = "firing-1"
	spec.Journal = journal.open

	res := onceOK(t, spec)

	if res.CutOff || res.Faulted || res.Err != nil || res.BudgetStop != nil {
		t.Errorf("Result = (CutOff %v, Faulted %v, Err %v, BudgetStop %v), want a run that ended whole",
			res.CutOff, res.Faulted, res.Err, res.BudgetStop)
	}
	if res.FinalText != joinedText {
		t.Errorf("FinalText = %q, want both parts in order, %q", res.FinalText, joinedText)
	}
	if res.Turns != 2 {
		t.Errorf("Turns = %d, want the whole run's 2", res.Turns)
	}

	requests := up.Requests()
	if len(requests) != 2 {
		t.Fatalf("the stub served %d requests, want 2", len(requests))
	}
	sent := requests[1].Messages
	if got := sent[len(sent)-1]; got.Role != string(domain.RoleUser) || !strings.Contains(got.Content, continuationPrompt) {
		t.Errorf("the second request ends on %+v, want the continuation message", got)
	}
	if got := sent[len(sent)-2]; got.Role != string(domain.RoleAssistant) || got.Content != cutHalf {
		t.Errorf("the message before it is %+v, want the cut reply", got)
	}

	rec, entries := savedEntries(t, store, res.SessionID)
	if rec.Meta.UserMsgs != 2 {
		t.Errorf("Meta.UserMsgs = %d, want 2: the prompt and the continuation", rec.Meta.UserMsgs)
	}
	var said []string
	for _, e := range entries {
		if e.Kind == session.EntryKindUser || e.Kind == session.EntryKindAssistant {
			said = append(said, e.Text)
		}
	}
	if want := []string{"explain the parser", cutHalf, continuationPrompt, restHalf}; !reflect.DeepEqual(said, want) {
		t.Errorf("the record's transcript says %q, want %q", said, want)
	}
	if _, _, prompts, _, _ := journal.snapshot(); !reflect.DeepEqual(prompts, []string{"explain the parser", continuationPrompt}) {
		t.Errorf("the live journal carried prompts %q, want the prompt and the continuation", prompts)
	}
}

// A run is continued once, never twice: a continuation that is cut off too ends the run faulted,
// naming the cap and the key that raises it, on the Result, the caller's stream and the record.
func TestOnceFaultsWhenTheContinuationIsCutOffToo(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		cutTurn(cutHalf), cutTurn(restHalf), {Text: "a third reply nobody may ask for"},
	}})
	store := session.NewStore(t.TempDir())
	events := &errorSink{}
	spec := continuingSpec(up.URL)
	spec.Config.Context.MaxOutputTokens = 5000
	spec.Store = store
	spec.Config.Events = events

	res := onceOK(t, spec)

	if got := len(up.Requests()); got != 2 {
		t.Errorf("the stub served %d requests, want 2: one continuation and no more", got)
	}
	if !res.Faulted || !res.CutOff || res.Err != nil {
		t.Errorf("Result = (Faulted %v, CutOff %v, Err %v), want a faulted, cut-off run", res.Faulted, res.CutOff, res.Err)
	}
	for _, want := range []string{"5000 tokens", "max-output-tokens:"} {
		if !strings.Contains(res.Fault, want) {
			t.Errorf("Fault = %q, want it to contain %q", res.Fault, want)
		}
	}
	if res.FinalText != joinedText {
		t.Errorf("FinalText = %q, want both cut parts, %q", res.FinalText, joinedText)
	}
	if !reflect.DeepEqual(events.errs, []string{res.Fault}) {
		t.Errorf("the stream carried errors %q, want the fault once", events.errs)
	}
	if _, entries := savedEntries(t, store, res.SessionID); countEntries(entries, session.EntryKindError) != 1 {
		t.Errorf("the record holds %d error entries, want the fault once", countEntries(entries, session.EntryKindError))
	}
}

// errorSink keeps the text of every ErrorEvent it is handed.
type errorSink struct{ errs []string }

func (s *errorSink) Emit(e domain.Event) {
	if ev, ok := e.(domain.ErrorEvent); ok {
		s.errs = append(s.errs, ev.Err)
	}
}

// Nothing is continued that did not end on a cut-off answer, and nothing is continued for a Driver
// that did not ask: a whole reply makes its one request as before, and a cut one without
// Spec.ContinueCutOff — the daemon's and /schedule's Spec — is reported as cut and left there.
func TestOnceLeavesOtherRepliesAlone(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		reply      stubllm.Turn
		isAskedFor bool
		wantCutOff bool
	}{
		{name: "a whole reply", reply: stubllm.Turn{Text: "done"}, isAskedFor: true},
		{name: "a cut reply nobody asked to continue", reply: cutTurn("done"), wantCutOff: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{tc.reply, {Text: "never asked for"}}})
			store := session.NewStore(t.TempDir())
			spec := planSpec(up.URL, "explain the parser")
			spec.ContinueCutOff = tc.isAskedFor
			spec.Store = store

			res := onceOK(t, spec)

			if got := len(up.Requests()); got != 1 {
				t.Errorf("the stub served %d requests, want 1", got)
			}
			if res.CutOff != tc.wantCutOff || res.Faulted || res.Turns != 1 || res.FinalText != "done" {
				t.Errorf("Result = (CutOff %v, Faulted %v, Turns %d, FinalText %q), want (%v, false, 1, done)",
					res.CutOff, res.Faulted, res.Turns, res.FinalText, tc.wantCutOff)
			}
			if rec, _ := savedEntries(t, store, res.SessionID); rec.Meta.UserMsgs != 1 {
				t.Errorf("Meta.UserMsgs = %d, want 1", rec.Meta.UserMsgs)
			}
		})
	}
}

// The budget is checked before the continuation is sent, on the run's one Turn count and clock: with
// no room left the run stops there, on that budget, with nothing sent and the reply reported cut.
func TestOnceWithNoBudgetLeftStopsInsteadOfContinuing(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		budget Budget
		want   BudgetStop
	}{
		{name: "turns", budget: Budget{MaxTurns: 2}, want: BudgetStop{Budget: BudgetMaxTurns, Limit: "2"}},
		{
			name:   "wall time",
			budget: Budget{MaxWallTime: 2 * time.Minute},
			want:   BudgetStop{Budget: BudgetMaxWallTime, Limit: "2m0s"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			script := toolLoopScript(1)
			script.Turns = append(script.Turns, cutTurn(cutHalf), stubllm.Turn{Text: restHalf})
			up := stubllm.New(t, script)
			spec := budgetSpec(t, up)
			spec.ContinueCutOff = true
			spec.Now = steppingClock(time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC), time.Minute)
			spec.Budget = tc.budget

			res := onceOK(t, spec)

			if got := len(up.Requests()); got != 2 {
				t.Errorf("the stub served %d requests, want 2: no continuation", got)
			}
			if !reflect.DeepEqual(res.BudgetStop, &tc.want) {
				t.Errorf("BudgetStop = %+v, want %+v", res.BudgetStop, tc.want)
			}
			if !res.CutOff || res.Faulted || res.FinalText != cutHalf {
				t.Errorf("Result = (CutOff %v, Faulted %v, FinalText %q), want the cut reply alone, not a fault",
					res.CutOff, res.Faulted, res.FinalText)
			}
		})
	}
}

// The continuation runs under the budget the first Exchange has been spending, not a fresh one.
func TestOnceStopsTheContinuationAtTheRunsBudget(t *testing.T) {
	t.Parallel()

	script := toolLoopScript(3)
	script.Turns = append([]stubllm.Turn{cutTurn(cutHalf)}, script.Turns...)
	up := stubllm.New(t, script)
	spec := budgetSpec(t, up)
	spec.ContinueCutOff = true
	spec.Budget = Budget{MaxTurns: 3}

	res := onceOK(t, spec)

	if res.BudgetStop == nil || res.BudgetStop.Budget != BudgetMaxTurns || res.Turns != 3 {
		t.Errorf("Result = (BudgetStop %+v, Turns %d), want the turn budget reached at the run's third Turn",
			res.BudgetStop, res.Turns)
	}
	if !res.CutOff || res.FinalText != cutHalf {
		t.Errorf("Result = (CutOff %v, FinalText %q), want the first part, still cut", res.CutOff, res.FinalText)
	}
}

// A reply cut off after one opening line is the engine's to handle: it re-sends the request once and
// faults when that is cut too. That run is faulted, so it is not continued on top.
func TestOnceDoesNotContinueAnOpeningLineTheEngineAlreadyResent(t *testing.T) {
	t.Parallel()

	opening := stubllm.Turn{
		Text: "Now let me write the parser.", FinishReason: "length",
		Usage: &stubllm.Usage{Prompt: 420, Completion: 6553},
	}
	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{opening, opening, {Text: "never asked for"}}})

	res := onceOK(t, continuingSpec(up.URL))

	if got := len(up.Requests()); got != 2 {
		t.Errorf("the stub served %d requests, want the reply and its one re-send", got)
	}
	if !res.Faulted || !res.CutOff || !strings.Contains(res.Fault, "retried once") {
		t.Errorf("Result = (Faulted %v, CutOff %v, Fault %q), want the engine's own fault", res.Faulted, res.CutOff, res.Fault)
	}
}

// A run cancelled as its cut-off reply lands is not continued.
func TestOnceDoesNotContinueACancelledRun(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{cutTurn(cutHalf), {Text: "never asked for"}}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec := continuingSpec(up.URL)
	spec.Config.Events = &messageHook{do: cancel}

	res, err := Once(ctx, spec)

	if err != nil {
		t.Fatalf("Once: %v", err)
	}
	if got := len(up.Requests()); got != 1 {
		t.Errorf("the stub served %d requests, want 1", got)
	}
	if !res.CutOff || res.FinalText != cutHalf {
		t.Errorf("Result = (CutOff %v, FinalText %q), want the cut reply", res.CutOff, res.FinalText)
	}
}

// messageHook calls do on every MessageEvent.
type messageHook struct{ do func() }

func (h *messageHook) Emit(e domain.Event) {
	if _, ok := e.(domain.MessageEvent); ok {
		h.do()
	}
}

// A delegate's cut-off reply is the engine's fault on the delegation, never a continuation: the
// parent ends on a whole answer, so the run does too.
func TestOnceLeavesADelegatesCutReplyToTheEngine(t *testing.T) {
	t.Parallel()

	script := delegatingSession()
	cut := make([]stubllm.Turn, 0, len(script.Turns))
	for _, turn := range script.Turns {
		if len(turn.ToolCalls) == 0 && turn.When != nil {
			turn.FinishReason = "length"
		}
		cut = append(cut, turn)
	}
	script.Turns = cut
	run := func(isAskedFor bool) (Result, int) {
		up := stubllm.New(t, script)
		spec := delegatingSpec(t, up)
		spec.ContinueCutOff = isAskedFor
		return onceOK(t, spec), len(up.Requests())
	}

	before, wantRequests := run(false)
	after, requests := run(true)

	if requests != wantRequests || after.CutOff || after.FinalText != before.FinalText || after.Faulted != before.Faulted {
		t.Errorf("asking for the continuation gave (requests %d, CutOff %v, FinalText %q, Faulted %v), want (%d, false, %q, %v)",
			requests, after.CutOff, after.FinalText, after.Faulted, wantRequests, before.FinalText, before.Faulted)
	}
}

// A continued run is one undo step: the writes of both Exchanges are in one group, so the one
// confirm `apogee undo` offers can put the workspace back to before the run.
func TestOnceContinuedRunIsOneUndoStep(t *testing.T) {
	t.Parallel()
	requireSnapshots(t)

	cases := []struct {
		name  string
		turns []stubllm.Turn
		want  []string
	}{
		{
			name: "both Exchanges wrote",
			turns: []stubllm.Turn{
				writeTurn("call_1", "first.txt", "one"), cutTurn(cutHalf),
				writeTurn("call_2", "second.txt", "two"), {Text: restHalf},
			},
			want: []string{"first.txt", "second.txt"},
		},
		{
			name: "only the continuation wrote",
			turns: []stubllm.Turn{
				cutTurn(cutHalf), writeTurn("call_1", "second.txt", "two"), {Text: restHalf},
			},
			want: []string{"second.txt"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			up := stubllm.New(t, stubllm.Script{Turns: tc.turns})
			home, dir := t.TempDir(), t.TempDir()
			spec := continuingSpec(up.URL)
			spec.Config.Mode = domain.ModeAuto
			spec.Config.Confiner = stubConfiner{}
			spec.Config.WorkspaceDir = dir
			spec.Config.ConfigDir = home
			spec.Config.UndoSnapshots = true
			spec.Store = session.NewStore(t.TempDir())
			spec.RecordID = "firing-1"

			res := onceOK(t, spec)

			if len(res.Wrote) != len(tc.want) {
				t.Errorf("Wrote = %v, want %v", res.Wrote, tc.want)
			}
			for _, name := range tc.want {
				if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
					t.Errorf("the run did not write %s: %v", name, err)
				}
			}
			index := readJournalIndex(t, filepath.Join(home, "snapshots", "firing-1", "journal.json"))
			if len(index.Groups) != 1 {
				t.Fatalf("journal.json holds %d groups, want the whole run in one", len(index.Groups))
			}
			if index.Groups[0].Pre == "" || index.Groups[0].Post == "" {
				t.Errorf("the recorded group is %+v, want both halves of the capture pair", index.Groups[0])
			}
		})
	}
}

// joinReplies never runs two words together and never adds a break the model already sent.
func TestJoinReplies(t *testing.T) {
	t.Parallel()

	cases := []struct{ name, first, rest, want string }{
		{name: "no whitespace at the seam", first: "one", rest: "two", want: "one\ntwo"},
		{name: "space before the seam", first: "one ", rest: "two", want: "one two"},
		{name: "line break after the seam", first: "one", rest: "\n\ntwo", want: "one\n\ntwo"},
		{name: "nothing came back", first: "one", rest: "", want: "one"},
		{name: "nothing carried", first: "", rest: "two", want: "two"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := joinReplies(tc.first, tc.rest); got != tc.want {
				t.Errorf("joinReplies(%q, %q) = %q, want %q", tc.first, tc.rest, got, tc.want)
			}
		})
	}
}
