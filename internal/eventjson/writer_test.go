package eventjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
)

// fixedClock is the stamp every test pins `time` to, so a whole line is comparable as a string.
// RFC3339Nano drops trailing zeros, so this renders as "2026-09-07T12:00:00Z".
var fixedClock = func() time.Time { return time.Date(2026, 9, 7, 12, 0, 0, 0, time.UTC) }

// recordingSink is the inner sink a Writer wraps: it keeps every Event it was handed, in order.
type recordingSink struct{ events []domain.Event }

func (r *recordingSink) Emit(ev domain.Event) { r.events = append(r.events, ev) }

// failingWriter refuses every write, which is what a closed pipe looks like from inside Emit.
type failingWriter struct{ err error }

func (f failingWriter) Write([]byte) (int, error) { return 0, f.err }

// lines splits what the Writer produced into its lines, asserting the stream is newline-terminated
// JSONL rather than one blob.
func lines(t *testing.T, out *bytes.Buffer) []string {
	t.Helper()

	text := out.String()
	if text == "" {
		return nil
	}
	if !strings.HasSuffix(text, "\n") {
		t.Fatalf("stream does not end in a newline: %q", text)
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// TestEventLinesVersionIsTwo pins the protocol version itself, apart from the whole-line goldens
// that happen to carry it. The bump to 2 is the fold of the two retired firing kinds into the one
// reaction_fired kind (ADR 0075 D10, ADR 0076 D1): a removal and a rename, which is exactly what
// the contract says bumps `v`. A consumer branches on this number, so it moves only deliberately.
func TestEventLinesVersionIsTwo(t *testing.T) {
	t.Parallel()

	if lineVersion != 2 {
		t.Fatalf("lineVersion = %d, want 2 — a bump is a protocol change, not a refactor", lineVersion)
	}

	var out bytes.Buffer
	w := New(&out, Options{Session: "sess-v", Now: fixedClock})
	w.Emit(domain.MessageEvent{Text: "hello"})

	for i, line := range lines(t, &out) {
		var envelope struct {
			Version int `json:"v"`
		}
		if err := json.Unmarshal([]byte(line), &envelope); err != nil {
			t.Fatalf("line %d is not JSON: %v", i+1, err)
		}
		if envelope.Version != 2 {
			t.Errorf("line %d: v = %d, want 2 — every line of this contract is version 2",
				i+1, envelope.Version)
		}
	}
}

// TestWriterEnvelopeOrderAndNulls pins whole lines, byte for byte: the ten envelope members in
// their contract order, the numbers a line carries for an Event, and the nulls a frame carries in
// their place. It also pins both frame objects, which are this package's own contract and have no
// domain type behind them to derive from.
//
// run_id sits right after call_id and is null at depth 0 and on a frame; a delegated line carries
// the delegation's run id, and a delegation's own tool_call and tool_result carry the same id under
// `data.spawn_run_id` — which is what a reader pairs a delegation's head, its lines and its result
// by when the call ids repeat.
func TestWriterEnvelopeOrderAndNulls(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	w := New(&out, Options{Session: "sess-1", Now: fixedClock})

	w.Emit(domain.TokenEvent{EventBase: domain.EventBase{Turn: 3}, Text: "hel"})
	w.Emit(domain.TokenEvent{EventBase: domain.EventBase{Turn: 4, Depth: 1, CallID: "call-9", RunID: "0badc0de.1"}, Text: "lo"})
	w.Emit(domain.ToolCallEvent{
		EventBase:  domain.EventBase{Turn: 3},
		Call:       domain.ToolCall{ID: "call-9", Tool: "sub_agent"},
		SpawnRunID: "0badc0de.1",
	})
	w.Emit(domain.ToolResultEvent{
		EventBase:  domain.EventBase{Turn: 3},
		Result:     domain.ToolResult{CallID: "call-9", Content: "report"},
		Tool:       "sub_agent",
		SpawnRunID: "0badc0de.1",
	})
	w.RunStarted(RunStarted{
		Session:   "sess-1",
		Workspace: "/w",
		Model:     "gpt-oss-20b",
		Server:    "http://host.internal:1111",
		Mode:      "auto",
		Confined:  true,
		Version:   "0.20.9",
	})
	w.RunFinished(RunFinished{ExitCode: 0, Turns: 2, Saved: true, FinalText: "done"})

	want := []string{
		`{"event":"token","v":2,"seq":1,"time":"2026-09-07T12:00:00Z","session":"sess-1","turn":3,"depth":0,"call_id":null,"run_id":null,"data":{"text":"hel"}}`,
		`{"event":"token","v":2,"seq":2,"time":"2026-09-07T12:00:00Z","session":"sess-1","turn":4,"depth":1,"call_id":"call-9","run_id":"0badc0de.1","data":{"text":"lo"}}`,
		`{"event":"tool_call","v":2,"seq":3,"time":"2026-09-07T12:00:00Z","session":"sess-1","turn":3,"depth":0,"call_id":null,"run_id":null,` +
			`"data":{"call":{"id":"call-9","tool":"sub_agent","arguments":null,"malformed":null},"resolved_path":"","spawn_run_id":"0badc0de.1"}}`,
		`{"event":"tool_result","v":2,"seq":4,"time":"2026-09-07T12:00:00Z","session":"sess-1","turn":3,"depth":0,"call_id":null,"run_id":null,` +
			`"data":{"result":{"call_id":"call-9","content":"report","is_error":false,"summary":null},"tool":"sub_agent","write_target":"","spawn_run_id":"0badc0de.1","estimated_tokens":0}}`,
		`{"event":"run_started","v":2,"seq":5,"time":"2026-09-07T12:00:00Z","session":"sess-1","turn":null,"depth":null,"call_id":null,"run_id":null,` +
			`"data":{"session":"sess-1","workspace":"/w","model":"gpt-oss-20b","server":"http://host.internal:1111","mode":"auto","bypass":false,"confined":true,"version":"0.20.9"}}`,
		`{"event":"run_finished","v":2,"seq":6,"time":"2026-09-07T12:00:00Z","session":"sess-1","turn":null,"depth":null,"call_id":null,"run_id":null,` +
			`"data":{"exit_code":0,"turns":2,"denied":0,"faulted":false,"fault":"","error":null,"title":"","final_text":"done","wrote":null,` +
			`"context_files":{"files":null,"standing_tokens":0,"system_share":0},` +
			`"context_cost":{"rows":null,"bytes":0,"tokens":0,"calibrated":false},"undo_note":"","saved":true,` +
			`"usage":{"calls":0,"prompt_tokens":0,"completion_tokens":0,"total_tokens":0,"cached_prompt_tokens":0,"cost":0,"currency":"","unpriced_calls":0},"sub_agents":null,` +
			`"turn1_prompt_tokens":0,"turn1_cached_prompt_tokens":0,"budget_stop":null,"cut_off":false}}`,
	}

	got := lines(t, &out)
	if len(got) != len(want) {
		t.Fatalf("wrote %d lines, want %d:\n%s", len(got), len(want), out.String())
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, got[i], want[i])
		}
	}
}

// TestWriterSeqCountsFramesAndSkipsWire holds the two halves of the sequence rule together: seq
// starts at 1 and both frames consume one, while a WireEvent consumes none — so a gap in seq means
// a LOST line and never an Inspector event a consumer was not meant to see.
func TestWriterSeqCountsFramesAndSkipsWire(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	w := New(&out, Options{Now: fixedClock})

	w.RunStarted(RunStarted{})
	w.Emit(domain.TokenEvent{Text: "a"})
	w.Emit(domain.WireEvent{Direction: "request", Payload: `{"wire-only":true}`})
	w.Emit(domain.MessageEvent{Text: "a"})
	w.RunFinished(RunFinished{})

	got := lines(t, &out)
	wantKinds := []string{"run_started", "token", "message", "run_finished"}
	if len(got) != len(wantKinds) {
		t.Fatalf("wrote %d lines, want %d:\n%s", len(got), len(wantKinds), out.String())
	}
	for i, kind := range wantKinds {
		wantPrefix := `{"event":"` + kind + `","v":2,"seq":` + strconv.Itoa(i+1) + `,`
		if !strings.HasPrefix(got[i], wantPrefix) {
			t.Errorf("line %d: got %s\nwant prefix %s", i+1, got[i], wantPrefix)
		}
	}
	if strings.Contains(out.String(), "wire-only") {
		t.Errorf("the WireEvent payload reached the stream:\n%s", out.String())
	}
}

// TestWriterForwardsEveryEventToInner pins the decorator half of the contract: the Writer is a
// pass-through for the sink it displaced, so installing it never costs a Driver an observer — the
// excluded WireEvent included, since the TUI's Inspector is exactly such an observer, and the
// held-back SeamClosedEvent included, since the reactions.Runner beneath builds the seam-closing
// notices from it.
func TestWriterForwardsEveryEventToInner(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	inner := &recordingSink{}
	w := New(&out, Options{Now: fixedClock})
	sink := w.Wrap(inner)

	emitted := []domain.Event{
		domain.TokenEvent{Text: "a"},
		domain.WireEvent{Direction: "response", Payload: "{}"},
		domain.SeamClosedEvent{Seam: domain.MomentPostResponse, Fired: []string{"tool-call-repair"}},
		domain.TurnEvent{Status: "ok"},
	}
	for _, ev := range emitted {
		sink.Emit(ev)
	}

	if len(inner.events) != len(emitted) {
		t.Fatalf("inner sink saw %d events, want %d", len(inner.events), len(emitted))
	}
	for i := range emitted {
		if !reflect.DeepEqual(inner.events[i], emitted[i]) {
			t.Errorf("event %d: inner sink saw %#v, want %#v", i, inner.events[i], emitted[i])
		}
	}
}

// TestWriterDropsSeamClosedByDefault pins the default stream ADR 0076 A5 promised: with no opt-in
// a seam closure writes no line and consumes no seq, like the wire record — and it still reaches
// the inner sink, because the seam-closing notices are built from it there.
func TestWriterDropsSeamClosedByDefault(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	inner := &recordingSink{}
	w := New(&out, Options{Now: fixedClock})
	sink := w.Wrap(inner)

	sink.Emit(domain.TokenEvent{Text: "a"})
	sink.Emit(domain.SeamClosedEvent{Seam: domain.MomentPostResponse, Fired: []string{"tool-call-repair"}})
	sink.Emit(domain.MessageEvent{Text: "a"})

	got := lines(t, &out)
	wantKinds := []string{"token", "message"}
	if len(got) != len(wantKinds) {
		t.Fatalf("wrote %d lines, want %d:\n%s", len(got), len(wantKinds), out.String())
	}
	for i, kind := range wantKinds {
		wantPrefix := `{"event":"` + kind + `","v":2,"seq":` + strconv.Itoa(i+1) + `,`
		if !strings.HasPrefix(got[i], wantPrefix) {
			t.Errorf("line %d: got %s\nwant prefix %s", i+1, got[i], wantPrefix)
		}
	}
	if strings.Contains(out.String(), "seam") {
		t.Errorf("a seam closure reached the default stream:\n%s", out.String())
	}
	if len(inner.events) != 3 {
		t.Fatalf("inner sink saw %d events, want 3 — the held-back SeamClosedEvent must still be forwarded", len(inner.events))
	}
	if _, ok := inner.events[1].(domain.SeamClosedEvent); !ok {
		t.Errorf("inner sink's second event is %T, want domain.SeamClosedEvent", inner.events[1])
	}
}

// TestWriterEmitsSeamClosedWhenSeamsIsSet pins the opt-in: with Seams set a seam closure is one
// more line, stamped with the same envelope every other kind carries — its own seq, the run's
// session and the emitting agent's turn, depth and call_id — with `data.seam` spelled as the
// closing notice and `data.fired` never null.
func TestWriterEmitsSeamClosedWhenSeamsIsSet(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	inner := &recordingSink{}
	w := New(&out, Options{Session: "sess-1", Now: fixedClock, Seams: true})
	sink := w.Wrap(inner)

	sink.Emit(domain.TokenEvent{EventBase: domain.EventBase{Turn: 3}, Text: "a"})
	sink.Emit(domain.SeamClosedEvent{
		EventBase: domain.EventBase{Turn: 3, Depth: 1, CallID: "call-9"},
		Seam:      domain.MomentPostResponse,
		Fired:     []string{"tool-call-repair"},
		Value:     domain.PostResponseMoment{},
	})
	sink.Emit(domain.SeamClosedEvent{EventBase: domain.EventBase{Turn: 3}, Seam: domain.MomentPreToolExec})

	want := []string{
		`{"event":"token","v":2,"seq":1,"time":"2026-09-07T12:00:00Z","session":"sess-1","turn":3,"depth":0,"call_id":null,"run_id":null,"data":{"text":"a"}}`,
		`{"event":"seam_closed","v":2,"seq":2,"time":"2026-09-07T12:00:00Z","session":"sess-1","turn":3,"depth":1,"call_id":"call-9","run_id":null,` +
			`"data":{"seam":"post-response-finished","fired":["tool-call-repair"]}}`,
		`{"event":"seam_closed","v":2,"seq":3,"time":"2026-09-07T12:00:00Z","session":"sess-1","turn":3,"depth":0,"call_id":null,"run_id":null,` +
			`"data":{"seam":"pre-tool-exec-finished","fired":[]}}`,
	}

	got := lines(t, &out)
	if len(got) != len(want) {
		t.Fatalf("wrote %d lines, want %d:\n%s", len(got), len(want), out.String())
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, got[i], want[i])
		}
	}
	if len(inner.events) != 3 {
		t.Errorf("inner sink saw %d events, want 3 — opting in never changes the forward", len(inner.events))
	}
}

// TestWriterStopsAfterFirstWriteErrorAndReportsOnce pins the one boundary losslessness has: a
// closed pipe costs the Driver exactly one report, silences the stream for good, and leaves the run
// — and every other observer — running.
func TestWriterStopsAfterFirstWriteErrorAndReportsOnce(t *testing.T) {
	t.Parallel()

	broken := errors.New("broken pipe")
	var reported []error
	inner := &recordingSink{}
	w := New(failingWriter{err: broken}, Options{
		Now:    fixedClock,
		Report: func(err error) { reported = append(reported, err) },
	})
	sink := w.Wrap(inner)

	sink.Emit(domain.TokenEvent{Text: "a"})
	sink.Emit(domain.TokenEvent{Text: "b"})
	w.RunFinished(RunFinished{ExitCode: 1})

	if len(reported) != 1 {
		t.Fatalf("Report called %d times, want exactly 1: %v", len(reported), reported)
	}
	if !errors.Is(reported[0], broken) {
		t.Errorf("reported %v, want the writer's own error %v", reported[0], broken)
	}
	if len(inner.events) != 2 {
		t.Errorf("inner sink saw %d events, want 2 — forwarding must survive the stop", len(inner.events))
	}
}

// TestWriterSessionNullUntilSet pins when a line acquires an identity: null before the Driver mints
// the id, the id from the next line on, and no back-dating of the lines already written.
func TestWriterSessionNullUntilSet(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	w := New(&out, Options{Now: fixedClock})

	w.Emit(domain.TokenEvent{Text: "a"})
	w.SetSession("sess-2")
	w.Emit(domain.TokenEvent{Text: "b"})

	got := lines(t, &out)
	if len(got) != 2 {
		t.Fatalf("wrote %d lines, want 2:\n%s", len(got), out.String())
	}
	if !strings.Contains(got[0], `"session":null,`) {
		t.Errorf("line 1 carries a session before one was set: %s", got[0])
	}
	if !strings.Contains(got[1], `"session":"sess-2",`) {
		t.Errorf("line 2 does not carry the session that was set: %s", got[1])
	}
}

// TestWriterStatesTheCurrencyOnUsageLines pins both ways the run's label reaches a usage line: an
// embedder that holds it at construction (Options.Currency), and a Driver that resolves it only
// after it built the Writer (SetCurrency) — where a line written before the label arrived keeps
// the "" it was stamped with.
func TestWriterStatesTheCurrencyOnUsageLines(t *testing.T) {
	t.Parallel()

	priced := domain.UsageEvent{
		CostMicros: 1_000,
		Priced:     true,
		Cumulative: domain.Usage{Calls: 1, CostMicros: 1_000, PricedCalls: 1},
	}

	t.Run("Options.Currency", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		w := New(&out, Options{Now: fixedClock, Currency: "EUR"})

		w.Emit(priced)

		got := lines(t, &out)
		if len(got) != 1 || !strings.Contains(got[0], `"cost":0.001,`) ||
			!strings.Contains(got[0], `"currency":"EUR",`) {
			t.Errorf("usage line does not carry the constructed label and cost:\n%s", out.String())
		}
	})

	t.Run("SetCurrency", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		w := New(&out, Options{Now: fixedClock})

		w.Emit(priced)
		w.SetCurrency("CHF")
		w.Emit(priced)

		got := lines(t, &out)
		if len(got) != 2 {
			t.Fatalf("wrote %d lines, want 2:\n%s", len(got), out.String())
		}
		if !strings.Contains(got[0], `"currency":"",`) {
			t.Errorf("line 1 names a currency before one was set: %s", got[0])
		}
		if !strings.Contains(got[1], `"currency":"CHF",`) {
			t.Errorf("line 2 does not carry the currency that was set: %s", got[1])
		}
	})
}

// TestWriterMalformedDataFallsBackToNullData pins the fallback the losslessness rule rests on: a
// `data` value that refuses to marshal costs THIS line's data and nothing else. The envelope still
// lands with `"data":null`, its seq is spent exactly as a marshalable line would have spent it, the
// Driver is told nothing, and the stream keeps writing. The two variants that can carry a model's
// verbatim argument blob (ADR 0075 decision 11) are the two that can reach it, so both are pinned.
func TestWriterMalformedDataFallsBackToNullData(t *testing.T) {
	t.Parallel()

	// What a small model's truncated tool arguments look like by the time a ToolCallEvent is
	// emitted: nothing has parsed those bytes yet, so json.RawMessage carries them verbatim into
	// json.Marshal, which refuses them.
	malformed := json.RawMessage(`{"truncated":`)

	tests := []struct {
		name  string
		event domain.Event
		want  string
	}{
		{
			name: "tool_call",
			event: domain.ToolCallEvent{
				EventBase: domain.EventBase{Turn: 1, Depth: 2, CallID: "call-1"},
				Call:      domain.ToolCall{ID: "call-1", Tool: "read_file", Arguments: malformed},
			},
			want: `{"event":"tool_call","v":2,"seq":1,"time":"2026-09-07T12:00:00Z","session":"sess-3",` +
				`"turn":1,"depth":2,"call_id":"call-1","run_id":null,"data":null}`,
		},
		{
			name: "approval",
			event: domain.ApprovalEvent{
				EventBase: domain.EventBase{Turn: 5},
				Phase:     domain.ApprovalRequested,
				Request:   domain.ApprovalRequest{Tool: "terminal", Arguments: malformed},
			},
			want: `{"event":"approval","v":2,"seq":1,"time":"2026-09-07T12:00:00Z","session":"sess-3",` +
				`"turn":5,"depth":0,"call_id":null,"run_id":null,"data":null}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			var reported []error
			inner := &recordingSink{}
			w := New(&out, Options{
				Session: "sess-3",
				Now:     fixedClock,
				Report:  func(err error) { reported = append(reported, err) },
			})
			sink := w.Wrap(inner)

			sink.Emit(tt.event)
			sink.Emit(domain.TokenEvent{EventBase: domain.EventBase{Turn: 6}, Text: "next"})

			got := lines(t, &out)
			if len(got) != 2 {
				t.Fatalf("wrote %d lines, want 2 — the unmarshalable line must still land:\n%s", len(got), out.String())
			}
			if got[0] != tt.want {
				t.Errorf("line 1:\n got %s\nwant %s", got[0], tt.want)
			}
			wantNext := `{"event":"token","v":2,"seq":2,"time":"2026-09-07T12:00:00Z","session":"sess-3",` +
				`"turn":6,"depth":0,"call_id":null,"run_id":null,"data":{"text":"next"}}`
			if got[1] != wantNext {
				t.Errorf("line 2:\n got %s\nwant %s", got[1], wantNext)
			}
			if len(reported) != 0 {
				t.Errorf("Report called for a dropped data value: %v", reported)
			}
			if strings.Contains(out.String(), "truncated") {
				t.Errorf("the unmarshalable blob reached the stream:\n%s", out.String())
			}
			if len(inner.events) != 2 {
				t.Errorf("inner sink saw %d events, want 2", len(inner.events))
			}
		})
	}
}

// TestCostAmount pins the `cost` number's spelling: whole currency units cut from the integer
// millionths (ADR 0093 decision 5), exact to the last millionth, with no trailing zeros and no
// display rounding — a frame is data, so 1 234 millionths is 0.001234, never "<0.01".
func TestCostAmount(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		micros int64
		want   json.Number
	}{
		{0, "0"},
		{1, "0.000001"},
		{1234, "0.001234"},
		{2_200, "0.0022"},
		{1_500_000, "1.5"},
		{3_000_000, "3"},
		{12_345_678, "12.345678"},
		{-2_500_000, "-2.5"},
	} {
		if got := CostAmount(tc.micros); got != tc.want {
			t.Errorf("CostAmount(%d) = %q, want %q", tc.micros, got, tc.want)
		}
	}
}

// A priced frame's `cost` lands in the JSON as a NUMBER, exactly as CostAmount spelled it, beside
// the label and the unpriced count; an unpriced one writes the zero values rather than dropping
// the keys (encode.go: no member carries omitempty).
func TestUsageFrameWritesCostAsANumber(t *testing.T) {
	t.Parallel()

	priced, err := json.Marshal(Usage{Calls: 3, Cost: CostAmount(2_200), Currency: "EUR", UnpricedCalls: 1})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if want := `"cost":0.0022,"currency":"EUR","unpriced_calls":1}`; !strings.HasSuffix(string(priced), want) {
		t.Errorf("priced frame = %s, want it to end %s", priced, want)
	}
	unpriced, err := json.Marshal(SubAgentUsage{Calls: 2, UnpricedCalls: 2})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if want := `"cost":0,"currency":"","unpriced_calls":2}`; !strings.HasSuffix(string(unpriced), want) {
		t.Errorf("unpriced frame = %s, want it to end %s", unpriced, want)
	}
}
