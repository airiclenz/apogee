package domain

// White-box tests for Request.AdviseTail, the request-tail advise slot: where the fence lands for
// each tail role, how it orders against an engine note, and that it never leaves the request copy;
// and for Request.ReplaceNoteOnTail, the replace-by-topic placement of a request-stamped note.

import (
	"reflect"
	"strings"
	"testing"
)

// tailAdviceSpan is the provenance a pre-request advise names its fence with.
var tailAdviceSpan = AdviceSpan{Reaction: "house-rules", Origin: OriginUser, Moment: MomentPreRequest, Turn: 3}

// adviseTailHistory returns a fresh conversation ending in a message of tail's role. The tool
// result carries a committed post-tool-result trailer whose ledger has spare capacity, so a
// placement that appended to the shared ledger instead of copying it would reach back into the
// caller's message. Each call builds new values, so a test can compare one copy against another.
func adviseTailHistory(tail Role) []Message {
	result := Message{Role: RoleTool, Content: "package main", ToolCallID: "c1"}
	result = result.WithAdvice(AdviceSpan{Reaction: "lint", Origin: OriginUser, Moment: MomentPostToolResult, Turn: 2}, "vet it")
	result.Advice = append(make([]AdviceSpan, 0, 4), result.Advice...)

	msgs := []Message{
		{Role: RoleUser, Content: "trawl the repo"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Tool: "read_file"}}},
		result,
	}
	switch tail {
	case RoleUser:
		msgs = append(msgs, Message{Role: RoleUser, Content: "now fix it"})
	case RoleAssistant:
		msgs = append(msgs, Message{Role: RoleAssistant, Content: "half a reply"})
	}
	return msgs
}

// assertLedgerStands fails t unless every row of m's ledger still opens its fence at its offset.
func assertLedgerStands(t *testing.T, m Message) {
	t.Helper()
	for _, row := range m.Advice {
		if !m.fenceStands(row) {
			t.Errorf("ledger row %+v does not stand in %q", row, m.Content)
		}
	}
}

func TestAdviseTailPlacesTheFenceByTailRole(t *testing.T) {
	t.Parallel()

	t.Run("tool tail takes a trailing fence inside the tool message", func(t *testing.T) {
		t.Parallel()
		history := adviseTailHistory(RoleTool)
		req := NewRequest("m", history, nil, Budget{}, 3)
		before := req.Revision()

		if !req.AdviseTail(tailAdviceSpan, "keep diffs small") {
			t.Fatal("AdviseTail = false on a tool-result tail, want true")
		}
		if req.Revision() != before+1 {
			t.Errorf("revision = %d, want %d — a landed fence is a mutation", req.Revision(), before+1)
		}
		msgs := req.State().Messages
		if len(msgs) != len(history) {
			t.Fatalf("request holds %d messages, want %d — a tool tail takes no new message", len(msgs), len(history))
		}
		tail := msgs[len(msgs)-1]
		want := history[2].Content + RenderAdvice(tailAdviceSpan, "keep diffs small")
		if tail.Role != RoleTool || tail.Content != want {
			t.Errorf("tail = %q (%s), want the tool result with the fence trailing %q", tail.Content, tail.Role, want)
		}
		if tail.ContentWithoutAdvice() != "package main" {
			t.Errorf("ContentWithoutAdvice = %q, want the bare tool output", tail.ContentWithoutAdvice())
		}
		if tail.ContentBeforeRequestAdvice() != history[2].Content {
			t.Errorf("ContentBeforeRequestAdvice = %q, want the committed result %q", tail.ContentBeforeRequestAdvice(), history[2].Content)
		}
		assertLedgerStands(t, tail)
	})

	t.Run("user tail takes a leading fence inside the user message", func(t *testing.T) {
		t.Parallel()
		history := adviseTailHistory(RoleUser)
		req := NewRequest("m", history, nil, Budget{}, 3)

		if !req.AdviseTail(tailAdviceSpan, "keep diffs small") {
			t.Fatal("AdviseTail = false on a user tail, want true")
		}
		msgs := req.State().Messages
		if len(msgs) != len(history) {
			t.Fatalf("request holds %d messages, want %d — a user tail takes no new message", len(msgs), len(history))
		}
		tail := msgs[len(msgs)-1]
		lead := tailAdviceSpan
		lead.Leading = true
		if want := RenderAdvice(lead, "keep diffs small") + "now fix it"; tail.Role != RoleUser || tail.Content != want {
			t.Errorf("tail = %q (%s), want the fence ahead of the user's text %q", tail.Content, tail.Role, want)
		}
		if tail.ContentWithoutAdvice() != "now fix it" {
			t.Errorf("ContentWithoutAdvice = %q, want the user's own text", tail.ContentWithoutAdvice())
		}
		assertLedgerStands(t, tail)
	})

	t.Run("assistant tail gets one advice-only user message hidden from View", func(t *testing.T) {
		t.Parallel()
		history := adviseTailHistory(RoleAssistant)
		req := NewRequest("m", history, nil, Budget{}, 3)

		if !req.AdviseTail(tailAdviceSpan, "keep diffs small") {
			t.Fatal("AdviseTail = false on an assistant tail, want true")
		}
		msgs := req.State().Messages
		if len(msgs) != len(history)+1 {
			t.Fatalf("request holds %d messages, want %d — one advice-only message appended", len(msgs), len(history)+1)
		}
		added := msgs[len(msgs)-1]
		if added.Role != RoleUser || added.ContentWithoutAdvice() != "" {
			t.Errorf("appended message = %q (%s), want a user message holding only the fence", added.Content, added.Role)
		}
		if !strings.HasPrefix(added.Content, AdviceFencePrefix+"house-rules (") {
			t.Errorf("appended message = %q, want it to open on the advice fence", added.Content)
		}
		assertLedgerStands(t, added)

		conv := req.View().Conversation()
		if conv.Len() != len(history) {
			t.Errorf("View holds %d messages, want %d — the advice-only message is request-scoped", conv.Len(), len(history))
		}
		if _, idx, ok := conv.LastUser(); !ok || idx == len(msgs)-1 {
			t.Errorf("View().Conversation().LastUser() index = %d (ok %v), want the human's ask, not the advice-only message", idx, ok)
		}
	})

	refused := map[string][]Message{
		"empty":       nil,
		"system tail": {{Role: RoleSystem, Content: "you are apogee"}},
	}
	for name, msgs := range refused {
		t.Run(name+" is refused", func(t *testing.T) {
			t.Parallel()
			req := NewRequest("m", msgs, nil, Budget{}, 3)
			before := req.Revision()

			if req.AdviseTail(tailAdviceSpan, "keep diffs small") {
				t.Fatal("AdviseTail = true, want false")
			}
			if req.Revision() != before {
				t.Errorf("revision moved on a refused fence: %d → %d", before, req.Revision())
			}
			if got := req.State().Messages; !reflect.DeepEqual(got, append([]Message(nil), msgs...)) {
				t.Errorf("a refused fence changed the request: %+v", got)
			}
		})
	}
}

// A tool tail that already carries the wrap-up engine note keeps the note last: the advice fence
// goes in ahead of it, the note's row moves with its bytes, and the bare tool output is still what
// the strip leaves.
func TestAdviseTailSitsAheadOfAnEngineNote(t *testing.T) {
	t.Parallel()

	history := adviseTailHistory(RoleTool)
	req := NewRequest("m", history, nil, Budget{}, 3)
	if !req.NoteOnTail("wrap-up", "report back now") {
		t.Fatal("NoteOnTail = false on a tool-result tail")
	}
	if !req.AdviseTail(tailAdviceSpan, "keep diffs small") {
		t.Fatal("AdviseTail = false on a noted tool-result tail, want true")
	}

	msgs := req.State().Messages
	tail := msgs[len(msgs)-1]
	want := history[2].Content + RenderAdvice(tailAdviceSpan, "keep diffs small") +
		RenderEngineNote("wrap-up", "report back now")
	if tail.Content != want {
		t.Errorf("tail = %q, want committed result, advice fence, then the note last %q", tail.Content, want)
	}
	if tail.ContentWithoutAdvice() != "package main" {
		t.Errorf("ContentWithoutAdvice = %q, want the bare tool output", tail.ContentWithoutAdvice())
	}
	if tail.ContentBeforeRequestAdvice() != history[2].Content {
		t.Errorf("ContentBeforeRequestAdvice = %q, want the committed result %q", tail.ContentBeforeRequestAdvice(), history[2].Content)
	}
	assertLedgerStands(t, tail)
	if n := len(tail.Advice); n != 3 || tail.Advice[1].Moment != MomentPreRequest || tail.Advice[2].Topic != "wrap-up" {
		t.Errorf("ledger = %+v, want trailer, advice row, then the note row — offset order", tail.Advice)
	}
	for i := 1; i < len(tail.Advice); i++ {
		if tail.Advice[i].Offset <= tail.Advice[i-1].Offset {
			t.Errorf("ledger rows out of offset order: %+v", tail.Advice)
		}
	}
}

// The fence lives on the request copy alone: the conversation the request was built from is
// unchanged, and a second request built from it carries no fence.
func TestAdviseTailNeverReachesTheConversation(t *testing.T) {
	t.Parallel()

	for _, role := range []Role{RoleTool, RoleUser, RoleAssistant} {
		t.Run(string(role)+" tail", func(t *testing.T) {
			t.Parallel()
			history := adviseTailHistory(role)
			pristine := adviseTailHistory(role)

			first := NewRequest("m", history, nil, Budget{}, 3)
			first.NoteOnTail("wrap-up", "report back now")
			if !first.AdviseTail(tailAdviceSpan, "keep diffs small") {
				t.Fatalf("AdviseTail = false on a %s tail", role)
			}

			if !reflect.DeepEqual(history, pristine) {
				t.Errorf("AdviseTail reached back into the source conversation:\n got %+v\nwant %+v", history, pristine)
			}
			for _, m := range NewRequest("m", history, nil, Budget{}, 4).State().Messages {
				if strings.Contains(m.Content, AdviceFencePrefix+"house-rules") {
					t.Errorf("a second request built from the conversation carries the fence: %q", m.Content)
				}
			}
		})
	}
}

// carryTopic and the two carry texts stand in for the reasoning a retry carries (internal/agent):
// a request-stamped note that a later call replaces rather than accumulates.
const (
	carryTopic = "reasoning-carry"
	carryOld   = "first pass: open parser.go"
	carryNew   = "second pass: write the tokenizer"
)

// noteOnlyMessages returns the indexes of msgs that are user messages holding only a note on topic.
func noteOnlyMessages(msgs []Message, topic string) []int {
	var at []int
	for i, m := range msgs {
		if m.Role == RoleUser && m.ContentWithoutAdvice() == "" && strings.Contains(m.Content, EngineNoteFencePrefix+topic+"]") {
			at = append(at, i)
		}
	}
	return at
}

func TestRequestReplaceNoteOnTail_PlacesTheNoteByTailRole(t *testing.T) {
	t.Parallel()

	t.Run("tool tail takes the note inside the tool message", func(t *testing.T) {
		t.Parallel()
		history := adviseTailHistory(RoleTool)
		req := NewRequest("m", history, nil, Budget{}, 3)
		before := req.Revision()

		req.ReplaceNoteOnTail(carryTopic, carryNew, "wrap-up")

		msgs := req.State().Messages
		if len(msgs) != len(history) {
			t.Fatalf("request holds %d messages, want %d — a tool tail takes no new message", len(msgs), len(history))
		}
		tail := msgs[len(msgs)-1]
		if want := history[2].Content + RenderEngineNote(carryTopic, carryNew); tail.Content != want {
			t.Errorf("tail = %q, want the committed result then the note %q", tail.Content, want)
		}
		assertLedgerStands(t, tail)
		if req.Revision() != before+1 {
			t.Errorf("revision = %d, want %d", req.Revision(), before+1)
		}
		if got := history[2].Content; strings.Contains(got, EngineNoteFencePrefix) {
			t.Errorf("the caller's tool result was noted: %q", got)
		}
	})

	t.Run("user tail takes a note-only user message before the Exchange opening", func(t *testing.T) {
		t.Parallel()
		history := adviseTailHistory(RoleUser)
		req := NewRequest("m", history, nil, Budget{}, 3)

		req.ReplaceNoteOnTail(carryTopic, carryNew, "wrap-up")

		msgs := req.State().Messages
		if got := noteOnlyMessages(msgs, carryTopic); !reflect.DeepEqual(got, []int{3}) {
			t.Fatalf("note-only messages at %v, want [3] — immediately before the opening ask: %+v", got, msgs)
		}
		if last := msgs[len(msgs)-1]; last.Content != "now fix it" {
			t.Errorf("tail = %q, want the opening ask still last", last.Content)
		}
		if last, _, _ := req.View().Conversation().LastUser(); last.Content != "now fix it" {
			t.Errorf("View LastUser = %q, want the real ask", last.Content)
		}
	})

	t.Run("assistant tail takes a note-only user message at the end, out of View", func(t *testing.T) {
		t.Parallel()
		history := adviseTailHistory(RoleAssistant)
		req := NewRequest("m", history, nil, Budget{}, 3)

		req.ReplaceNoteOnTail(carryTopic, carryNew, "wrap-up")

		msgs := req.State().Messages
		if got := noteOnlyMessages(msgs, carryTopic); !reflect.DeepEqual(got, []int{len(history)}) {
			t.Fatalf("note-only messages at %v, want [%d] — appended after the assistant tail", got, len(history))
		}
		if n := req.View().Conversation().Len(); n != len(history) {
			t.Errorf("View holds %d messages, want %d — the note-only message stays out of it", n, len(history))
		}
		if last, _, _ := req.View().Conversation().LastUser(); last.Content != "trawl the repo" {
			t.Errorf("View LastUser = %q, want the real ask", last.Content)
		}
	})
}

// MoveNoteToRetryTail carries a request note into the user message that ends a retry exchange: cut
// from the tool result it rode, rendered after the correction, and moved again — leaving the earlier
// correction in place — when a second retry appends its own exchange.
func TestRequestMoveNoteToRetryTail_FollowsTheRetryExchange(t *testing.T) {
	t.Parallel()

	const (
		topic = "task list"
		list  = "[ ] fix the parser"
	)
	history := adviseTailHistory(RoleTool)
	req := NewRequest("m", history, nil, Budget{}, 3)
	req.ReplaceNoteOnTail(topic, list, "")

	if req.MoveNoteToRetryTail(topic, list) {
		t.Fatal("moved the note on a tool tail — only a retry exchange's user message takes it")
	}

	req.AppendSupersededAssistant("draft one", nil)
	req.InjectContext("fix one")
	before := req.Revision()
	if !req.MoveNoteToRetryTail(topic, list) {
		t.Fatal("did not move the note onto the retry exchange's correction")
	}
	msgs := req.State().Messages
	if got := msgs[len(history)-1].Content; got != history[len(history)-1].Content {
		t.Errorf("tool result = %q, want the note cut from it", got)
	}
	if want := "fix one" + RenderEngineNote(topic, list); msgs[len(msgs)-1].Content != want {
		t.Errorf("tail = %q, want the correction then the note %q", msgs[len(msgs)-1].Content, want)
	}
	assertLedgerStands(t, msgs[len(msgs)-1])
	if req.Revision() != before+1 {
		t.Errorf("revision = %d, want %d", req.Revision(), before+1)
	}
	if !req.MoveNoteToRetryTail(topic, list) || req.Revision() != before+1 {
		t.Errorf("a tail already holding the note was moved again (revision %d)", req.Revision())
	}

	req.AppendSupersededAssistant("draft two", nil)
	req.InjectContext("fix two")
	req.MoveNoteToRetryTail(topic, list)
	msgs = req.State().Messages
	if got := msgs[len(msgs)-3].Content; got != "fix one" {
		t.Errorf("first correction = %q, want it kept without the note", got)
	}
	if want := "fix two" + RenderEngineNote(topic, list); msgs[len(msgs)-1].Content != want {
		t.Errorf("tail = %q, want the newest correction then the note %q", msgs[len(msgs)-1].Content, want)
	}
	if n := req.View().Conversation().Len(); n != len(history) {
		t.Errorf("View holds %d messages, want %d — the retry exchange stays out of it", n, len(history))
	}
}

// MoveNoteToRetryTail moves nothing when the request carries no note on the topic, so a key flipped
// between the build and the retry cannot add a list the system message already carries.
func TestRequestMoveNoteToRetryTail_NoNoteNoMove(t *testing.T) {
	t.Parallel()

	req := NewRequest("m", adviseTailHistory(RoleTool), nil, Budget{}, 3)
	req.AppendSupersededAssistant("draft", nil)
	req.InjectContext("fix it")
	before := req.Revision()

	if req.MoveNoteToRetryTail("task list", "[ ] fix the parser") || req.Revision() != before {
		t.Errorf("moved a note the request never carried (revision %d, want %d)", req.Revision(), before)
	}
}

// Replacing a note that shares a user message with another keeps the other: only a message the note
// alone filled is dropped whole.
func TestRequestReplaceNoteOnTail_KeepsWhatSharesItsMessage(t *testing.T) {
	t.Parallel()

	req := NewRequest("m", adviseTailHistory(RoleAssistant), nil, Budget{}, 3)
	req.ReplaceNoteOnTail(carryTopic, carryOld, "")
	req.ReplaceNoteOnTail("task list", "[ ] fix the parser", "")
	req.MoveNoteToRetryTail("task list", "[ ] fix the parser")

	req.ReplaceNoteOnTail(carryTopic, carryNew, "")

	msgs := req.State().Messages
	var list, carry int
	for _, m := range msgs {
		list += strings.Count(m.Content, EngineNoteFencePrefix+"task list]")
		carry += strings.Count(m.Content, EngineNoteFencePrefix+carryTopic+"]")
		if strings.Contains(m.Content, carryOld) {
			t.Errorf("the replaced carry survives: %q", m.Content)
		}
	}
	if list != 1 || carry != 1 {
		t.Errorf("request carries %d task-list and %d carry notes, want one of each: %+v", list, carry, msgs)
	}
}

// A second call replaces the first note wherever it landed — the same tail role, or a tail that
// has moved since — so the request carries exactly one note on the topic, the newest.
func TestRequestReplaceNoteOnTail_KeepsOnlyTheNewestNote(t *testing.T) {
	t.Parallel()

	for _, tail := range []Role{RoleTool, RoleUser, RoleAssistant} {
		t.Run("twice on a "+string(tail)+" tail", func(t *testing.T) {
			t.Parallel()
			history := adviseTailHistory(tail)
			req := NewRequest("m", history, nil, Budget{}, 3)

			req.ReplaceNoteOnTail(carryTopic, carryOld, "wrap-up")
			req.ReplaceNoteOnTail(carryTopic, carryNew, "wrap-up")

			msgs := req.State().Messages
			all := ""
			for _, m := range msgs {
				all += m.Content
				assertLedgerStands(t, m)
			}
			if strings.Contains(all, carryOld) {
				t.Errorf("the replaced note is still in the request: %+v", msgs)
			}
			if n := strings.Count(all, EngineNoteFencePrefix+carryTopic+"]"); n != 1 {
				t.Errorf("request carries %d notes on %q, want 1: %+v", n, carryTopic, msgs)
			}
			if !strings.Contains(all, carryNew) {
				t.Errorf("the newest note is missing: %+v", msgs)
			}
			if want := len(history) + map[Role]int{RoleTool: 0, RoleUser: 1, RoleAssistant: 1}[tail]; len(msgs) != want {
				t.Errorf("request holds %d messages, want %d", len(msgs), want)
			}
		})
	}

	t.Run("a tool-tail note is replaced after the tail moved to an assistant message", func(t *testing.T) {
		t.Parallel()
		history := adviseTailHistory(RoleTool)
		req := NewRequest("m", history, nil, Budget{}, 3)

		req.ReplaceNoteOnTail(carryTopic, carryOld, "wrap-up")
		req.AppendSupersededAssistant("a superseded draft", nil)
		req.ReplaceNoteOnTail(carryTopic, carryNew, "wrap-up")

		msgs := req.State().Messages
		if got := msgs[2].Content; got != history[2].Content {
			t.Errorf("tool result = %q, want its note removed back to %q", got, history[2].Content)
		}
		assertLedgerStands(t, msgs[2])
		if got := noteOnlyMessages(msgs, carryTopic); !reflect.DeepEqual(got, []int{len(msgs) - 1}) {
			t.Errorf("note-only messages at %v, want only the last message: %+v", got, msgs)
		}
		if n := req.View().Conversation().Len(); n != len(history) {
			t.Errorf("View holds %d messages, want %d — frozen at the first superseded append", n, len(history))
		}
	})

	t.Run("a user-tail note's boundary holds across the replacement", func(t *testing.T) {
		t.Parallel()
		history := adviseTailHistory(RoleUser)
		req := NewRequest("m", history, nil, Budget{}, 3)
		req.AppendSupersededAssistant("", nil) // an empty superseded reply: freezes, appends nothing

		req.ReplaceNoteOnTail(carryTopic, carryOld, "wrap-up")
		req.ReplaceNoteOnTail(carryTopic, carryNew, "wrap-up")

		view := req.View().Conversation()
		if n := view.Len(); n != len(history)+1 {
			t.Errorf("View holds %d messages, want %d — the committed history plus the one note", n, len(history)+1)
		}
		if last, _, _ := view.LastUser(); last.Content != "now fix it" {
			t.Errorf("View LastUser = %q, want the real ask", last.Content)
		}
	})
}

// The note goes ahead of the note named aheadOf — a wrap-up directive stays last however many times
// the note is replaced — and after everything the tail holds when that note is absent.
func TestRequestReplaceNoteOnTail_StaysAheadOfTheNamedNote(t *testing.T) {
	t.Parallel()

	history := adviseTailHistory(RoleTool)
	req := NewRequest("m", history, nil, Budget{}, 3)
	if !req.NoteOnTail("wrap-up", "report back now") {
		t.Fatal("NoteOnTail = false on a tool-result tail")
	}

	req.ReplaceNoteOnTail(carryTopic, carryOld, "wrap-up")
	req.ReplaceNoteOnTail(carryTopic, carryNew, "wrap-up")

	tail := req.State().Messages[len(history)-1]
	want := history[2].Content + RenderEngineNote(carryTopic, carryNew) + RenderEngineNote("wrap-up", "report back now")
	if tail.Content != want {
		t.Errorf("tail = %q, want the result, the newest note, then the wrap-up note last %q", tail.Content, want)
	}
	assertLedgerStands(t, tail)
	for i := 1; i < len(tail.Advice); i++ {
		if tail.Advice[i].Offset <= tail.Advice[i-1].Offset {
			t.Errorf("ledger rows out of offset order: %+v", tail.Advice)
		}
	}
	if tail.ContentWithoutAdvice() != "package main" {
		t.Errorf("ContentWithoutAdvice = %q, want the bare tool output", tail.ContentWithoutAdvice())
	}
}

// A note the request stamped on itself — ReplaceNoteOnTail's, and NoteOnTail's (the delegation
// ledger, the wrap-up directive) — is cut off the result key (ContentBeforeRequestAdvice), as
// request-tail advice is; an engine note committed with the message (Message.WithEngineNote, no
// Moment) is not, since the committed copy of the result carries it too.
func TestRequestReplaceNoteOnTail_CarryIsCutFromTheResultKey(t *testing.T) {
	t.Parallel()

	history := adviseTailHistory(RoleTool)
	stamped := NewRequest("m", history, nil, Budget{}, 3)
	stamped.ReplaceNoteOnTail(carryTopic, carryNew, "wrap-up")
	tailNoted := NewRequest("m", history, nil, Budget{}, 3)
	tailNoted.NoteOnTail("wrap-up", "report back now")
	committed := history[2].WithEngineNote("step budget", "one step left")

	if got := stamped.State().Messages[2].ContentBeforeRequestAdvice(); got != history[2].Content {
		t.Errorf("ContentBeforeRequestAdvice = %q, want the committed result %q", got, history[2].Content)
	}
	if got := tailNoted.State().Messages[2].ContentBeforeRequestAdvice(); got != history[2].Content {
		t.Errorf("ContentBeforeRequestAdvice = %q, want the committed result %q — a NoteOnTail note is cut", got, history[2].Content)
	}
	if got := committed.ContentBeforeRequestAdvice(); got != committed.Content {
		t.Errorf("ContentBeforeRequestAdvice = %q, want a committed engine note kept %q", got, committed.Content)
	}
}
