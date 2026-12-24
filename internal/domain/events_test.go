package domain

import (
	"strings"
	"testing"
	"time"
)

// TestAuditEventCallIDShadowsTheSpawningCall pins the one name collision in the Event set. Every
// variant promotes EventBase.CallID — the sub_agent call that spawned the emitting agent — but AuditEvent also reports a call of its own (the audited one) under the same
// name, so its own member shadows the promoted one. Both facts travel; only the spelling of the
// reach differs. A future refactor that quietly drops one of them breaks this test, which is the
// point: an observer reading ev.CallID on an AuditEvent must keep getting the audited call, and
// the attribution path must keep getting the spawning one off ev.EventBase.
func TestAuditEventCallIDShadowsTheSpawningCall(t *testing.T) {
	t.Parallel()

	ev := AuditEvent{
		EventBase: EventBase{Depth: 1, Turn: 2, CallID: "spawn_7"},
		Tool:      "write_file",
		CallID:    "audited_9",
		Decision:  "allowed",
	}

	if ev.CallID != "audited_9" {
		t.Errorf("ev.CallID = %q, want the AUDITED call %q", ev.CallID, "audited_9")
	}
	if ev.EventBase.CallID != "spawn_7" {
		t.Errorf("ev.EventBase.CallID = %q, want the SPAWNING call %q", ev.EventBase.CallID, "spawn_7")
	}
}

// TestEventBaseCallIDSeparatesSiblings pins what the field is FOR (ADR 0039): two events from two
// children of one reply are indistinguishable by Depth — they share it — so the spawning call id
// tells them apart whenever the two ids differ (TestEventBaseRunIDSeparatesCollidingCalls covers
// the case where they do not). EventBase stays comparable, which the TUI's token
// coalescing depends on (internal/tui/sink.go merges only tokens sharing a whole base), so the
// separation costs one == rather than a field-by-field comparison.
func TestEventBaseCallIDSeparatesSiblings(t *testing.T) {
	t.Parallel()

	first := TokenEvent{EventBase: EventBase{Depth: 1, Turn: 3, CallID: "c1"}, Text: "a"}
	second := TokenEvent{EventBase: EventBase{Depth: 1, Turn: 3, CallID: "c2"}, Text: "b"}
	top := MessageEvent{EventBase: EventBase{Turn: 3}, Text: "done"}

	if first.EventBase == second.EventBase {
		t.Error("two siblings' EventBases compare equal; the spawning call id must separate them")
	}
	if first.CallID != "c1" || second.CallID != "c2" {
		t.Errorf("promoted CallIDs = %q/%q, want c1/c2", first.CallID, second.CallID)
	}
	if top.CallID != "" {
		t.Errorf("a top-level event carries CallID %q, want empty — it was spawned by no call", top.CallID)
	}
}

// TestEventBaseRunIDSeparatesCollidingCalls pins why RunID exists: a call id is the model's or the
// server's and two siblings of one reply can carry the SAME one, so only the engine-minted run id
// separates their streams. Both identities travel on the comparable base.
func TestEventBaseRunIDSeparatesCollidingCalls(t *testing.T) {
	t.Parallel()

	first := TokenEvent{EventBase: EventBase{Depth: 1, Turn: 3, CallID: "call_0", RunID: "ab12cd34.1"}, Text: "a"}
	second := TokenEvent{EventBase: EventBase{Depth: 1, Turn: 3, CallID: "call_0", RunID: "ab12cd34.2"}, Text: "b"}

	if first.EventBase == second.EventBase {
		t.Error("two siblings with a colliding call id compare equal; the run id must separate them")
	}
	if first.RunID == second.RunID {
		t.Errorf("both siblings carry run id %q, want distinct ids", first.RunID)
	}
}

// TestSubAgentNamedEventCarriesTheChildRunsIdentity pins the one thing a rename reader depends on:
// the event is stamped with the CHILD's identity, exactly as SubAgentPhaseEvent is, so the name
// lands on the run it belongs to. Under a concurrent fan-out (ADR 0039) the siblings share a depth
// and only the spawning call id separates them, so a variant stamped with the emitting PARENT's
// base — depth 0 and no call — would rename whichever member the reader happened to be holding.
func TestSubAgentNamedEventCarriesTheChildRunsIdentity(t *testing.T) {
	t.Parallel()

	ev := SubAgentNamedEvent{
		EventBase: EventBase{Depth: 1, Turn: 4, CallID: "spawn_7"},
		Name:      "repo scout",
	}

	if got := ev.eventDepth(); got != 1 {
		t.Errorf("eventDepth() = %d, want the CHILD's nesting level 1", got)
	}
	if ev.CallID != "spawn_7" {
		t.Errorf("CallID = %q, want the SPAWNING call %q", ev.CallID, "spawn_7")
	}

	sibling := SubAgentNamedEvent{
		EventBase: EventBase{Depth: 1, Turn: 4, CallID: "spawn_8"},
		Name:      "repo scout",
	}
	if ev.EventBase == sibling.EventBase {
		t.Error("two members of one fan-out share an EventBase; the rename cannot be attributed")
	}
}

// TestUpstreamSwitchedEventNoticeNamesBothServers pins the one sentence every Driver shows for a
// seat that failed over: the failed server and its fault, the fallback and its model, and the wait
// rounded to the second.
func TestUpstreamSwitchedEventNoticeNamesBothServers(t *testing.T) {
	t.Parallel()

	event := UpstreamSwitchedEvent{
		FromServer: "box", FromModel: "qwen", ToServer: "cloud", ToModel: "sonnet",
		Fault: "status 503", Waited: 2*time.Minute + 400*time.Millisecond, Seat: UpstreamSeatSession,
	}

	got := event.Notice()

	want := "apogee: box failed (status 503); continuing on cloud (sonnet) after waiting 2m0s"
	if got != want {
		t.Errorf("Notice() = %q, want %q", got, want)
	}
}

// TestUpstreamLoadingEventNoticeNamesTheBound pins the one sentence every Driver shows while a call
// waits on a server still loading its model: the server, or "this server" when the host names
// none, and the bound worded "10m" byte for byte — the Drivers' own tests pin the same text.
func TestUpstreamLoadingEventNoticeNamesTheBound(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		server string
		want   string
	}{
		{"a named server", "box", "box is still loading its model (HTTP 503) — waiting up to 10m"},
		{"no server named", "", "this server is still loading its model (HTTP 503) — waiting up to 10m"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := UpstreamLoadingEvent{Server: tc.server, Model: "qwen"}.Notice()

			if got != tc.want {
				t.Errorf("Notice() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestSnapshotEventNoticeNamesEachPhase pins the one sentence every Driver shows for each phase of
// an undo snapshot capture: Driver-neutral (no key named — the TUI adds its own), the elapsed time
// on captured, and on skipped the count, the bound formatted from the event's own Bound, the first
// five paths sorted and the count of the rest.
func TestSnapshotEventNoticeNamesEachPhase(t *testing.T) {
	t.Parallel()

	const bound = 64 << 20
	tests := []struct {
		name  string
		event SnapshotEvent
		want  string
	}{
		{
			name:  "capturing",
			event: SnapshotEvent{ToolCallID: "call-1", Phase: SnapshotCapturing, Bound: bound},
			want:  "taking the undo snapshot of the workspace",
		},
		{
			name:  "captured",
			event: SnapshotEvent{ToolCallID: "call-1", Phase: SnapshotCaptured, Bound: bound, Took: 3240 * time.Millisecond},
			want:  "undo snapshot taken (3.2s)",
		},
		{
			name:  "captured past a minute",
			event: SnapshotEvent{Phase: SnapshotCaptured, Took: 61*time.Second + 400*time.Millisecond},
			want:  "undo snapshot taken (1m1s)",
		},
		{
			name:  "one skipped file",
			event: SnapshotEvent{Phase: SnapshotSkipped, Bound: bound, Paths: []string{"data/big.bin"}},
			want:  "the undo snapshot leaves out 1 file over 64 MiB: data/big.bin",
		},
		{
			name: "five skipped files, sorted",
			event: SnapshotEvent{Phase: SnapshotSkipped, Bound: bound,
				Paths: []string{"e.bin", "c.bin", "a.bin", "d.bin", "b.bin"}},
			want: "the undo snapshot leaves out 5 files over 64 MiB: a.bin, b.bin, c.bin, d.bin, e.bin",
		},
		{
			name: "seven skipped files cut after five",
			event: SnapshotEvent{Phase: SnapshotSkipped, Bound: bound,
				Paths: []string{"g.bin", "f.bin", "e.bin", "d.bin", "c.bin", "b.bin", "a.bin"}},
			want: "the undo snapshot leaves out 7 files over 64 MiB: a.bin, b.bin, c.bin, d.bin, e.bin and 2 more",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := tc.event.Notice()

			if got != tc.want {
				t.Errorf("Notice() = %q, want %q", got, tc.want)
			}
			if strings.Contains(got, "esc") {
				t.Errorf("Notice() = %q names a key; the sentence must stay Driver-neutral", got)
			}
		})
	}
}

// TestSnapshotEventNoticeLeavesPathsUnsorted pins that the skipped sentence sorts a copy: the
// event's own Paths keep the order the capture reported them in.
func TestSnapshotEventNoticeLeavesPathsUnsorted(t *testing.T) {
	t.Parallel()

	paths := []string{"b.bin", "a.bin"}

	_ = SnapshotEvent{Phase: SnapshotSkipped, Bound: 64 << 20, Paths: paths}.Notice()

	if paths[0] != "b.bin" || paths[1] != "a.bin" {
		t.Errorf("Notice() reordered the event's Paths to %v", paths)
	}
}

// TestNoticeBytesWordsABound pins how a Notice words a size bound: whole mebibytes and kibibytes in
// their unit, anything else in bytes.
func TestNoticeBytesWordsABound(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   int64
		want string
	}{
		{64 << 20, "64 MiB"},
		{512 << 10, "512 KiB"},
		{1000, "1000 bytes"},
		{0, "0 bytes"},
	}
	for _, tc := range tests {
		if got := noticeBytes(tc.in); got != tc.want {
			t.Errorf("noticeBytes(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestNoticeDurationDropsATrailingZeroUnit pins how a Notice words a bound: a whole number of
// minutes or hours drops its zero seconds and minutes, and a bound that is not whole keeps every
// unit time.Duration prints.
func TestNoticeDurationDropsATrailingZeroUnit(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   time.Duration
		want string
	}{
		{10 * time.Minute, "10m"},
		{90 * time.Second, "1m30s"},
		{time.Hour, "1h"},
		{90 * time.Minute, "1h30m"},
		{10 * time.Second, "10s"},
	}
	for _, tc := range tests {
		t.Run(tc.in.String(), func(t *testing.T) {
			t.Parallel()

			if got := noticeDuration(tc.in); got != tc.want {
				t.Errorf("noticeDuration(%v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestPruneEventNoticeNamesResultsAndTokens pins the one sentence every Driver shows for a pruning
// pass: the results it replaced and the tokens it freed, both verbatim from the event, so no surface
// spells the pass its own way.
func TestPruneEventNoticeNamesResultsAndTokens(t *testing.T) {
	t.Parallel()

	cases := []struct {
		results int
		tokens  int
		want    string
	}{
		{results: 3, tokens: 1200, want: "pruned 3 tool results (~1200 tokens)"},
		{results: 12, tokens: 98000, want: "pruned 12 tool results (~98000 tokens)"},
	}
	for _, tc := range cases {
		got := PruneEvent{Results: tc.results, Tokens: tc.tokens}.Notice()

		if got != tc.want {
			t.Errorf("Notice() for Results %d, Tokens %d = %q, want %q", tc.results, tc.tokens, got, tc.want)
		}
	}
}

// TestMalformedChunksEventNoticeNamesTheCount pins the one sentence every Driver shows for a
// successful reply that dropped undecodable stream chunks: the count, and the singular noun for a
// single chunk, so no surface spells the drop its own way.
func TestMalformedChunksEventNoticeNamesTheCount(t *testing.T) {
	t.Parallel()

	cases := []struct {
		count int
		want  string
	}{
		{count: 1, want: "the reply dropped 1 malformed stream chunk — text may be missing"},
		{count: 2, want: "the reply dropped 2 malformed stream chunks — text may be missing"},
	}
	for _, tc := range cases {
		got := MalformedChunksEvent{Count: tc.count}.Notice()

		if got != tc.want {
			t.Errorf("Notice() for Count %d = %q, want %q", tc.count, got, tc.want)
		}
	}
}

// TestReasoningCutEventNoticeNamesTheEstimate pins the one sentence every Driver shows for a reply
// ended at the model's reasoning limit: the estimate it was cut at, not the limit or the bytes.
func TestReasoningCutEventNoticeNamesTheEstimate(t *testing.T) {
	t.Parallel()

	const want = "reasoning cut off after about 8012 tokens with nothing shown — asking again with reasoning off"

	got := ReasoningCutEvent{Tokens: 8012, Chars: 32048, Limit: 8000}.Notice()

	if got != want {
		t.Errorf("Notice() = %q, want %q", got, want)
	}
}
