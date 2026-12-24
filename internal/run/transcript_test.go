package run

import (
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/session"
)

// TestTranscriptFoldRecordsAPrune pins the scrollback entry a pruning pass leaves in a Firing's
// record: a NOTE, not an error — the engine dropped tool results it had already acted on, which is
// housekeeping rather than a fault — worded exactly as the TUI words it (internal/tui's
// transcript.addPrune) and rendered verbatim from the event's own two counts.
//
// The wording is asserted literally on purpose: a human comparing a headless run's stderr against
// the record it saved must not find two spellings of one event.
func TestTranscriptFoldRecordsAPrune(t *testing.T) {
	t.Parallel()

	f := newTranscriptFold("")

	f.fold(domain.PruneEvent{Results: 3, Tokens: 1200})

	entries := f.entries
	if len(entries) != 1 {
		t.Fatalf("the fold wrote %d entries, want the prune note alone: %+v", len(entries), entries)
	}
	const want = "pruned 3 tool results (~1200 tokens)"
	if entries[0].Kind != session.EntryKindNote || entries[0].Text != want {
		t.Errorf("prune entry = %s/%q, want %s reading %q",
			entries[0].Kind, entries[0].Text, session.EntryKindNote, want)
	}
}

// TestTranscriptFoldRecordsAClippedReference pins the entry a clipped @file leaves in a record:
// a NOTE, never an error — the message went ahead with the reference's head and tail, and the
// reader is told what the model was shown — worded by the event itself (RefClippedEvent.Notice),
// so the TUI and the record spell one clip one way.
func TestTranscriptFoldRecordsAClippedReference(t *testing.T) {
	t.Parallel()

	f := newTranscriptFold("")

	f.fold(domain.RefClippedEvent{Ref: "@docs/big.md", Tokens: 32000, Absolute: true})

	entries := f.entries
	if len(entries) != 1 {
		t.Fatalf("the fold wrote %d entries, want the clip note alone: %+v", len(entries), entries)
	}
	const want = "@docs/big.md clipped to 32k tokens — read_file ranges for the rest"
	if entries[0].Kind != session.EntryKindNote || entries[0].Text != want {
		t.Errorf("clip entry = %s/%q, want %s reading %q",
			entries[0].Kind, entries[0].Text, session.EntryKindNote, want)
	}
}

// TestTranscriptFoldRecordsAMalformedChunkNote pins the entry a reply that dropped undecodable
// stream chunks leaves in a record: a NOTE, never an error — the reply was used as delivered —
// worded by the event itself (MalformedChunksEvent.Notice), so the TUI, the headless stderr and
// the record spell one drop one way.
func TestTranscriptFoldRecordsAMalformedChunkNote(t *testing.T) {
	t.Parallel()

	f := newTranscriptFold("")

	f.fold(domain.MalformedChunksEvent{Count: 2})

	entries := f.entries
	if len(entries) != 1 {
		t.Fatalf("the fold wrote %d entries, want the malformed-chunk note alone: %+v", len(entries), entries)
	}
	const want = "the reply dropped 2 malformed stream chunks — text may be missing"
	if entries[0].Kind != session.EntryKindNote || entries[0].Text != want {
		t.Errorf("malformed entry = %s/%q, want %s reading %q",
			entries[0].Kind, entries[0].Text, session.EntryKindNote, want)
	}
}

// TestTranscriptFoldRecordsAReasoningCutNote pins the entry a reply ended at the model's reasoning
// limit leaves in a record: a NOTE, never an error — the engine asks again with reasoning off —
// worded by the event itself (ReasoningCutEvent.Notice), attributed to the run whose reply was cut,
// and still standing after the StreamResetEvent that follows the cut.
func TestTranscriptFoldRecordsAReasoningCutNote(t *testing.T) {
	t.Parallel()

	f := newTranscriptFold("")
	child := domain.EventBase{Depth: 1, CallID: "s1", RunID: "r1"}

	f.fold(domain.ReasoningEvent{EventBase: child, Text: "going round in circles"})
	f.fold(domain.ReasoningCutEvent{EventBase: child, Tokens: 8012, Chars: 32048, Limit: 8000})
	f.fold(domain.StreamResetEvent{EventBase: child})

	entries := f.entries
	if len(entries) != 1 {
		t.Fatalf("the fold wrote %d entries, want the cut note alone: %+v", len(entries), entries)
	}
	got := entries[0]
	const want = "reasoning cut off after about 8012 tokens with nothing shown — asking again with reasoning off"
	if got.Kind != session.EntryKindNote || got.Text != want {
		t.Errorf("cut entry = %s/%q, want %s reading %q", got.Kind, got.Text, session.EntryKindNote, want)
	}
	if got.Depth != 1 || got.SpawnCallID != "s1" || got.RunID != "r1" {
		t.Errorf("cut entry at depth %d/spawn %q/run %q, want the child's own 1/s1/r1",
			got.Depth, got.SpawnCallID, got.RunID)
	}
}

// TestTranscriptFoldRecordsAnUpstreamLoadingNote pins the entry a model call waiting out a server
// still loading its model leaves in a record: a NOTE — the run went on once the model loaded —
// worded by the event itself (UpstreamLoadingEvent.Notice), so the TUI, the headless stderr and the
// record spell one wait one way.
func TestTranscriptFoldRecordsAnUpstreamLoadingNote(t *testing.T) {
	t.Parallel()

	f := newTranscriptFold("")

	f.fold(domain.UpstreamLoadingEvent{Server: "box", Model: "qwen"})

	entries := f.entries
	if len(entries) != 1 {
		t.Fatalf("the fold wrote %d entries, want the loading note alone: %+v", len(entries), entries)
	}
	const want = "box is still loading its model (HTTP 503) — waiting up to 10m"
	if entries[0].Kind != session.EntryKindNote || entries[0].Text != want {
		t.Errorf("loading entry = %s/%q, want %s reading %q",
			entries[0].Kind, entries[0].Text, session.EntryKindNote, want)
	}
}

// TestTranscriptFoldRecordsASnapshotNote pins the entry each undo snapshot report leaves in a
// record: a NOTE — the call went on — worded by the event itself (SnapshotEvent.Notice), with no key
// named, and a skipped workspace file name stripped of its escapes to one line.
func TestTranscriptFoldRecordsASnapshotNote(t *testing.T) {
	t.Parallel()

	const bound = 64 << 20
	for _, tc := range []struct {
		name  string
		event domain.SnapshotEvent
		want  string
	}{
		{
			name:  "capturing",
			event: domain.SnapshotEvent{ToolCallID: "c1", Phase: domain.SnapshotCapturing, Bound: bound},
			want:  "taking the undo snapshot of the workspace",
		},
		{
			name:  "captured",
			event: domain.SnapshotEvent{ToolCallID: "c1", Phase: domain.SnapshotCaptured, Bound: bound, Took: 2500 * time.Millisecond},
			want:  "undo snapshot taken (2.5s)",
		},
		{
			name: "skipped, an escape-bearing name stripped to one line",
			event: domain.SnapshotEvent{
				ToolCallID: "c1", Phase: domain.SnapshotSkipped, Bound: bound,
				Paths: []string{"big\x1b[2J\nfile.bin"},
			},
			want: "the undo snapshot leaves out 1 file over 64 MiB: big file.bin",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newTranscriptFold("")

			f.fold(tc.event)

			entries := f.entries
			if len(entries) != 1 {
				t.Fatalf("the fold wrote %d entries, want the snapshot note alone: %+v", len(entries), entries)
			}
			if entries[0].Kind != session.EntryKindNote || entries[0].Text != tc.want {
				t.Errorf("snapshot entry = %s/%q, want %s reading %q",
					entries[0].Kind, entries[0].Text, session.EntryKindNote, tc.want)
			}
		})
	}
}

// TestTranscriptFoldIgnoresAReactionFiring pins the other half of the prune contract: a Reaction
// firing contributes NOTHING to a Firing's record. A reaction repairs the model's own failure or
// shapes what it sees without steering it (ADR 0071, ADR 0076) — engine behaviour the reader of a
// session record is owed no line about — while a prune changes what the conversation still holds
// and earns its note above.
func TestTranscriptFoldIgnoresAReactionFiring(t *testing.T) {
	t.Parallel()

	f := newTranscriptFold("")

	f.fold(domain.ReactionFiredEvent{
		Reaction: "tool-call-repair",
		Origin:   domain.OriginEngine,
		Moment:   domain.MomentPostResponse,
		Action:   "retry",
	})
	f.fold(domain.ReactionFiredEvent{
		Reaction: "bench_row",
		Origin:   domain.OriginEngine,
		Moment:   domain.MomentPostResponse,
		Action:   "intercept",
	})

	if len(f.entries) != 0 {
		t.Errorf("the fold wrote %d entries for firings that contribute none: %+v", len(f.entries), f.entries)
	}
}

// TestTranscriptFoldAttributesAChildsPrune pins the attribution half: a delegate prunes its OWN
// conversation, so the note is stamped with the child's depth and the call that spawned it and
// replays nested under its head rather than flattened into the Firing's own scrollback.
func TestTranscriptFoldAttributesAChildsPrune(t *testing.T) {
	t.Parallel()

	f := newTranscriptFold("")

	f.fold(domain.PruneEvent{
		EventBase: domain.EventBase{Depth: 1, CallID: "call_2"},
		Results:   2,
		Tokens:    800,
	})

	entries := f.entries
	if len(entries) != 1 {
		t.Fatalf("the fold wrote %d entries, want the prune note alone: %+v", len(entries), entries)
	}
	if entries[0].Depth != 1 || entries[0].SpawnCallID != "call_2" {
		t.Errorf("prune entry at depth %d/spawn %q, want depth 1 spawned by call_2",
			entries[0].Depth, entries[0].SpawnCallID)
	}
}

// TestTranscriptFoldRecordsDelegationRunIDs pins the run-id half of the attribution: a
// delegation's call and result carry the run it spawned, and the entries that run folded carry it
// as their own — so two siblings whose call ids collide still land as two runs in the record.
func TestTranscriptFoldRecordsDelegationRunIDs(t *testing.T) {
	t.Parallel()

	f := newTranscriptFold("")

	f.fold(domain.ToolCallEvent{Call: domain.ToolCall{ID: "call_0", Tool: "sub_agent"}, SpawnRunID: "0badc0de.1"})
	f.fold(domain.ToolCallEvent{Call: domain.ToolCall{ID: "call_0", Tool: "sub_agent"}, SpawnRunID: "0badc0de.2"})
	f.fold(domain.MessageEvent{
		EventBase: domain.EventBase{Depth: 1, CallID: "call_0", RunID: "0badc0de.2"},
		Text:      "second's report",
	})
	f.fold(domain.ToolResultEvent{
		Result:     domain.ToolResult{CallID: "call_0", Content: "second's report"},
		Tool:       "sub_agent",
		SpawnRunID: "0badc0de.2",
	})

	entries := f.entries
	if len(entries) != 4 {
		t.Fatalf("the fold wrote %d entries, want two heads, a message and a result: %+v", len(entries), entries)
	}
	want := []struct{ runID, spawnRunID string }{
		{"", "0badc0de.1"},
		{"", "0badc0de.2"},
		{"0badc0de.2", ""},
		{"", "0badc0de.2"},
	}
	for i, w := range want {
		if entries[i].RunID != w.runID || entries[i].SpawnRunID != w.spawnRunID {
			t.Errorf("entry %d (%s) runID %q / spawnRunID %q; want %q / %q", i, entries[i].Kind,
				entries[i].RunID, entries[i].SpawnRunID, w.runID, w.spawnRunID)
		}
	}
	if entries[2].SpawnCallID != "call_0" {
		t.Errorf("the child's message lost its fallback spawnCallID: %q", entries[2].SpawnCallID)
	}
}

// TestTranscriptFoldClosesACallInItsOwnRun pins how a result closes its call in a Firing's record:
// by run, never by call id alone. Two sibling delegations share the spawning id call_0 — a
// text-format parser numbering calls per Turn — and each child's first leaf call is call_0 too, so
// every open call in the record carries one id. A save taken while the second child is still
// working must replay that child's leaf and both heads as open: the first child's leaf result
// closes the first child's leaf alone, and the first delegation's result closes the first head
// alone.
func TestTranscriptFoldClosesACallInItsOwnRun(t *testing.T) {
	t.Parallel()

	first := domain.EventBase{Depth: 1, CallID: "call_0", RunID: "0badc0de.1"}
	second := domain.EventBase{Depth: 1, CallID: "call_0", RunID: "0badc0de.2"}
	leaf := domain.ToolCall{ID: "call_0", Tool: "read_file"}

	f := newTranscriptFold("")

	f.fold(domain.ToolCallEvent{Call: domain.ToolCall{ID: "call_0", Tool: "sub_agent"}, SpawnRunID: first.RunID})
	f.fold(domain.ToolCallEvent{Call: domain.ToolCall{ID: "call_0", Tool: "sub_agent"}, SpawnRunID: second.RunID})
	f.fold(domain.ToolCallEvent{EventBase: first, Call: leaf})
	f.fold(domain.ToolCallEvent{EventBase: second, Call: leaf})
	f.fold(domain.ToolResultEvent{EventBase: first, Result: domain.ToolResult{CallID: "call_0", Content: "a"}})
	f.fold(domain.ToolResultEvent{
		Result:     domain.ToolResult{CallID: "call_0", Content: "first's report"},
		Tool:       "sub_agent",
		SpawnRunID: first.RunID,
	})

	want := []struct {
		name string
		done bool
	}{
		{"first head", true},
		{"second head", false},
		{"first child's leaf", true},
		{"second child's leaf", false},
	}
	if len(f.entries) < len(want) {
		t.Fatalf("the fold wrote %d entries, want at least the four calls: %+v", len(f.entries), f.entries)
	}
	for i, w := range want {
		if f.entries[i].Kind != session.EntryKindToolCall {
			t.Fatalf("entry %d is a %s, want the %s call", i, f.entries[i].Kind, w.name)
		}
		if f.entries[i].Done != w.done {
			t.Errorf("%s done = %v, want %v", w.name, f.entries[i].Done, w.done)
		}
	}
}
