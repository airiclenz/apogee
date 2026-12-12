package domain

// White-box tests for the hook working-value bodies (P1.5). They are package-internal
// so they can set the unexported Message.extra field and build the unexported loopView
// the way the engine seam will — exercising the real accessors and mutators the design
// (docs/design/hook-mutation-api.md) requires, not just the exported shape.

import (
	"bytes"
	"encoding/json"
	"testing"
)

func sysUserReq(t *testing.T) *Request {
	t.Helper()
	return NewRequest("m", []Message{
		{Role: RoleSystem, Content: "base"},
		{Role: RoleUser, Content: "do it"},
	}, nil, Budget{}, 0)
}

func roles(msgs []Message) []Role {
	out := make([]Role, len(msgs))
	for i, m := range msgs {
		out[i] = m.Role
	}
	return out
}

func TestRequestAppendToSystem(t *testing.T) {
	t.Run("appends to existing system message", func(t *testing.T) {
		r := sysUserReq(t)
		if injected := r.AppendToSystem("[m1]", "[m1] extra guidance"); !injected {
			t.Fatal("AppendToSystem reported no injection on a fresh marker")
		}
		got := r.State().Messages[0]
		if got.Role != RoleSystem || got.Content != "base\n\n[m1] extra guidance" {
			t.Errorf("system message = %+v, want appended guidance", got)
		}
	})

	t.Run("is idempotent on the marker", func(t *testing.T) {
		r := sysUserReq(t)
		r.AppendToSystem("[m1]", "[m1] once")
		if injected := r.AppendToSystem("[m1]", "[m1] twice"); injected {
			t.Error("AppendToSystem injected a second time despite the marker present")
		}
		if c := r.State().Messages[0].Content; c != "base\n\n[m1] once" {
			t.Errorf("system content mutated on the idempotent call: %q", c)
		}
	})

	t.Run("creates a system message when absent", func(t *testing.T) {
		r := NewRequest("m", []Message{{Role: RoleUser, Content: "hi"}}, nil, Budget{}, 0)
		if injected := r.AppendToSystem("[m1]", "[m1] new"); !injected {
			t.Fatal("AppendToSystem did not inject when no system message existed")
		}
		msgs := r.State().Messages
		if len(msgs) != 2 || msgs[0].Role != RoleSystem || msgs[0].Content != "[m1] new" {
			t.Errorf("prepended system message wrong: roles=%v content[0]=%q", roles(msgs), msgs[0].Content)
		}
	})
}

func TestRequestInjectContext(t *testing.T) {
	t.Run("inserts before the last user message", func(t *testing.T) {
		r := sysUserReq(t)
		r.InjectContext("hint")
		msgs := r.State().Messages
		// [system, user(hint), user(do it)]
		wantRoles := []Role{RoleSystem, RoleUser, RoleUser}
		if got := roles(msgs); !equalRoles(got, wantRoles) {
			t.Fatalf("roles = %v, want %v", got, wantRoles)
		}
		if msgs[1].Content != "hint" || msgs[2].Content != "do it" {
			t.Errorf("hint not placed before the last user message: %+v", msgs)
		}
	})

	t.Run("appends to system when the conversation ends in a tool result", func(t *testing.T) {
		r := NewRequest("m", []Message{
			{Role: RoleSystem, Content: "base"},
			{Role: RoleUser, Content: "go"},
			{Role: RoleAssistant, Content: "", ToolCalls: []ToolCall{{ID: "c1", Tool: "read"}}},
			{Role: RoleTool, Content: "file body", ToolCallID: "c1"},
		}, nil, Budget{}, 0)
		r.InjectContext("note")
		msgs := r.State().Messages
		if len(msgs) != 4 {
			t.Fatalf("a user message was inserted after a tool result (len=%d); want append-to-system", len(msgs))
		}
		if msgs[0].Content != "base\n\nnote" {
			t.Errorf("system message = %q, want the note appended", msgs[0].Content)
		}
	})

	t.Run("appends at the end when there is no user message", func(t *testing.T) {
		r := NewRequest("m", []Message{{Role: RoleSystem, Content: "base"}}, nil, Budget{}, 0)
		r.InjectContext("note")
		msgs := r.State().Messages
		if len(msgs) != 2 || msgs[1].Role != RoleUser || msgs[1].Content != "note" {
			t.Errorf("expected an appended user message, got roles=%v", roles(msgs))
		}
	})
}

// toolTailReq is a request whose conversation ends in a tool result, under a system message.
func toolTailReq() *Request {
	return NewRequest("m", []Message{
		{Role: RoleSystem, Content: "base"},
		{Role: RoleUser, Content: "go"},
		{Role: RoleAssistant, Content: "", ToolCalls: []ToolCall{{ID: "c1", Tool: "read"}}},
		{Role: RoleTool, Content: "file body", ToolCallID: "c1"},
	}, nil, Budget{}, 0)
}

// InjectContextOnTail keeps the system message byte-identical: on a tool-result tail the text rides
// that result as a request-stamped engine note; every other tail takes InjectContext's placement.
func TestRequestInjectContextOnTail(t *testing.T) {
	t.Run("rides a tool-result tail as an engine note", func(t *testing.T) {
		r := toolTailReq()
		r.InjectContextOnTail("note", "wrap-up")
		msgs := r.State().Messages
		if len(msgs) != 4 {
			t.Fatalf("len = %d, want no message inserted after the tool result", len(msgs))
		}
		if msgs[0].Content != "base" {
			t.Errorf("system message = %q, want it untouched", msgs[0].Content)
		}
		if want := "file body" + RenderEngineNote(CorrectionNoteTopic, "note"); msgs[3].Content != want {
			t.Errorf("tool tail = %q, want the correction note %q", msgs[3].Content, want)
		}
		if got := msgs[3].ContentBeforeRequestAdvice(); got != "file body" {
			t.Errorf("ContentBeforeRequestAdvice = %q, want the committed result alone", got)
		}
		if r.Revision() != 1 {
			t.Errorf("revision = %d, want one bump", r.Revision())
		}
	})

	t.Run("lands two corrections in call order ahead of the wrap-up note", func(t *testing.T) {
		r := toolTailReq()
		r.NoteOnTail("wrap-up", "report back now")
		r.InjectContextOnTail("first", "wrap-up")
		r.InjectContextOnTail("second", "wrap-up")
		tail := r.State().Messages[3]
		want := "file body" + RenderEngineNote(CorrectionNoteTopic, "first") +
			RenderEngineNote(CorrectionNoteTopic, "second") + RenderEngineNote("wrap-up", "report back now")
		if tail.Content != want {
			t.Errorf("tool tail = %q, want both corrections, then the wrap-up note last %q", tail.Content, want)
		}
		if got := tail.ContentWithoutAdvice(); got != "file body" {
			t.Errorf("ContentWithoutAdvice = %q, want the bare tool output", got)
		}
	})

	t.Run("places like InjectContext on a user tail", func(t *testing.T) {
		on, plain := sysUserReq(t), sysUserReq(t)
		on.InjectContextOnTail("hint", "wrap-up")
		plain.InjectContext("hint")
		if got, want := on.State().Messages, plain.State().Messages; !equalContents(got, want) {
			t.Errorf("messages = %+v, want InjectContext's placement %+v", got, want)
		}
	})

	t.Run("places like InjectContext on an assistant tail", func(t *testing.T) {
		msgs := []Message{{Role: RoleSystem, Content: "base"}, {Role: RoleUser, Content: "go"}, {Role: RoleAssistant, Content: "partial"}}
		on, plain := NewRequest("m", msgs, nil, Budget{}, 0), NewRequest("m", msgs, nil, Budget{}, 0)
		on.InjectContextOnTail("fix it", "wrap-up")
		plain.InjectContext("fix it")
		if got, want := on.State().Messages, plain.State().Messages; !equalContents(got, want) {
			t.Errorf("messages = %+v, want InjectContext's placement %+v", got, want)
		}
	})

	t.Run("joins a note-only message on an assistant tail, ahead of its note", func(t *testing.T) {
		msgs := []Message{{Role: RoleSystem, Content: "base"}, {Role: RoleUser, Content: "go"}, {Role: RoleAssistant, Content: "partial"}}
		r := NewRequest("m", msgs, nil, Budget{}, 0)
		r.ReplaceNoteOnTail("task list", "[ ] fix it", "")
		before := r.Revision()

		r.InjectContextOnTail("first", "wrap-up")
		r.InjectContextOnTail("second", "wrap-up")

		got := r.State().Messages
		if len(got) != 4 {
			t.Fatalf("len = %d, want the one request-scoped user message after the assistant tail: %+v", len(got), got)
		}
		want := "first\n\nsecond" + RenderEngineNote("task list", "[ ] fix it")
		if tail := got[3]; tail.Role != RoleUser || tail.Content != want {
			t.Errorf("tail = %+v, want one user message holding both corrections, then the note %q", tail, want)
		}
		if row := got[3].firstRequestNoteRow(); row < 0 || got[3].Advice[row].Offset != len("first\n\nsecond") {
			t.Errorf("ledger = %+v, want the note's row moved past the corrections", got[3].Advice)
		}
		if n := r.View().Conversation().Len(); n != 3 {
			t.Errorf("View holds %d messages, want 3 — the request-scoped message stays out of it", n)
		}
		if r.Revision() != before+2 {
			t.Errorf("revision = %d, want one bump per correction (%d)", r.Revision(), before+2)
		}
	})
}

// equalContents reports whether two message lists agree on every role and content.
func equalContents(a, b []Message) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Role != b[i].Role || a[i].Content != b[i].Content {
			return false
		}
	}
	return true
}

// TestRequestInjectContextPreservesExchangeOpening pins the second place the Interjection
// skip has to hold: InjectContext's insert anchor. The request shape is the one a mid-run
// interjection produces — the ask, a tool round, then the human's remark at the tail. The
// injected message is UNMARKED, so anchoring on the plain last user message would slot it
// between the remark and the ask, making the injection itself the newest non-interjected
// user message: the derived Exchange would collapse to the interjection alone and every
// reaction scoped to the Exchange would lose the ask it shares context with.
func TestRequestInjectContextPreservesExchangeOpening(t *testing.T) {
	msgs := []Message{
		{Role: RoleSystem, Content: "base"},
		{Role: RoleUser, Content: "the ask"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c1", Tool: "read"}}},
		{Role: RoleTool, ToolCallID: "c1", Content: "file body"},
		{Role: RoleUser, Content: "also check the tests", Interjected: true},
	}
	before := CurrentExchange(messageSlice(msgs))
	if !before.Found() || msgs[before.UserIndex()].Content != "the ask" {
		t.Fatalf("fixture wrong: opening index %d (found=%v)", before.UserIndex(), before.Found())
	}

	r := NewRequest("m", msgs, nil, Budget{}, 0)
	r.InjectContext("hint")
	got := r.State().Messages

	// [system, user(hint), user(the ask), assistant, tool, user(interjected)]
	wantRoles := []Role{RoleSystem, RoleUser, RoleUser, RoleAssistant, RoleTool, RoleUser}
	if have := roles(got); !equalRoles(have, wantRoles) {
		t.Fatalf("roles = %v, want %v", have, wantRoles)
	}

	after := CurrentExchange(messageSlice(got))
	if !after.Found() {
		t.Fatal("no Exchange after the injection")
	}
	if c := got[after.UserIndex()].Content; c != "the ask" {
		t.Errorf("Exchange opening = %q, want %q — the injection moved the boundary", c, "the ask")
	}
	if c := got[after.UserIndex()-1].Content; c != "hint" {
		t.Errorf("message before the opening = %q, want the injected %q", c, "hint")
	}
	if got[after.UserIndex()-1].Interjected {
		t.Error("the injected message is marked Interjected; only Agent.Interject sets the marker")
	}

	// The interjection stays inside the Exchange body, where the model still reads it.
	body := after.After()
	if len(body) == 0 || !body[len(body)-1].Interjected {
		t.Errorf("Exchange body = %+v, want the interjection at its tail", body)
	}
}

func TestRequestSetMessageContent(t *testing.T) {
	r := sysUserReq(t)
	r.SetMessageContent(1, "edited")
	r.SetMessageContent(-1, "ignored")
	r.SetMessageContent(99, "ignored")
	msgs := r.State().Messages
	if msgs[1].Content != "edited" {
		t.Errorf("in-range edit not applied: %q", msgs[1].Content)
	}
	if msgs[0].Content != "base" {
		t.Errorf("out-of-range edit leaked into another message: %q", msgs[0].Content)
	}
}

// TestRequestSetMessageContentDropsStaleAdvice mirrors the Conversation guard: a capped or
// collapsed message written through SetMessageContent is shorter than the fence's offset, so
// the advice ledger that pointed at it is dropped rather than left pointing past the end.
func TestRequestSetMessageContentDropsStaleAdvice(t *testing.T) {
	r := NewRequest("m", []Message{
		Message{Role: RoleTool, Content: "a long tool result", ToolCallID: "call-1"}.WithAdvice(
			AdviceSpan{Reaction: "lint", Origin: OriginUser, Moment: MomentPostToolResult, Turn: 1},
			"two findings",
		),
	}, nil, Budget{}, 0)

	r.SetMessageContent(0, "[capped]")

	msgs := r.State().Messages
	if msgs[0].Content != "[capped]" {
		t.Errorf("edit not applied: %q", msgs[0].Content)
	}
	if spans := msgs[0].Advice; len(spans) != 0 {
		t.Errorf("ledger kept %d stale spans after the rewrite, want none", len(spans))
	}
}

func TestRequestSetToolsAndExtraAndSampling(t *testing.T) {
	r := sysUserReq(t)

	tools := []ToolDef{{Name: "grep"}, {Name: "read_file"}}
	r.SetTools(tools)
	tools[0].Name = "mutated-after-set" // proves SetTools copied
	if got := r.View().Tools(); len(got) != 2 || got[0].Name != "grep" {
		t.Errorf("SetTools did not isolate the menu from the caller's slice: %+v", got)
	}

	r.SetExtra("response_format", json.RawMessage(`{"type":"json"}`))
	if v, ok := r.Extra("response_format"); !ok || string(v) != `{"type":"json"}` {
		t.Errorf("Extra round-trip failed: %q ok=%v", v, ok)
	}
	if _, ok := r.Extra("absent"); ok {
		t.Error("Extra reported a key that was never set")
	}

	temp := 0.2
	max := 256
	r.SetSampling(SamplingParams{Temperature: &temp, MaxTokens: &max})

	st := r.State()
	if st.Sampling.Temperature == nil || *st.Sampling.Temperature != 0.2 {
		t.Errorf("drained sampling temperature wrong: %+v", st.Sampling)
	}
	if st.Sampling.MaxTokens == nil || *st.Sampling.MaxTokens != 256 {
		t.Errorf("drained sampling max-tokens wrong: %+v", st.Sampling)
	}
	if string(st.Extras["response_format"]) != `{"type":"json"}` {
		t.Errorf("drained extras wrong: %v", st.Extras)
	}
	if len(st.Tools) != 2 {
		t.Errorf("drained tools wrong: %+v", st.Tools)
	}
}

func TestRequestSetSamplingMergesFieldWise(t *testing.T) {
	t.Run("a temperature-only set keeps the stamped cap", func(t *testing.T) {
		// The loop stamps the reply ceiling before any hook runs (ADR 0046); a hook
		// setting only Temperature must not silently un-cap the reply.
		r := sysUserReq(t)
		outputCap := 512
		r.SetSampling(SamplingParams{MaxTokens: &outputCap})

		temp := 0.3
		r.SetSampling(SamplingParams{Temperature: &temp})

		st := r.State()
		if st.Sampling.MaxTokens == nil || *st.Sampling.MaxTokens != 512 {
			t.Errorf("the partial set dropped the stamped cap: %+v", st.Sampling)
		}
		if st.Sampling.Temperature == nil || *st.Sampling.Temperature != 0.3 {
			t.Errorf("the set temperature did not land: %+v", st.Sampling)
		}
	})

	t.Run("a max-tokens-only set keeps the stamped temperature", func(t *testing.T) {
		r := sysUserReq(t)
		temp := 0.7
		r.SetSampling(SamplingParams{Temperature: &temp})

		outputCap := 128
		r.SetSampling(SamplingParams{MaxTokens: &outputCap})

		st := r.State()
		if st.Sampling.Temperature == nil || *st.Sampling.Temperature != 0.7 {
			t.Errorf("the partial set dropped the stamped temperature: %+v", st.Sampling)
		}
		if st.Sampling.MaxTokens == nil || *st.Sampling.MaxTokens != 128 {
			t.Errorf("the set max-tokens did not land: %+v", st.Sampling)
		}
	})

	t.Run("a non-nil field overwrites", func(t *testing.T) {
		r := sysUserReq(t)
		first, firstCap := 0.1, 64
		r.SetSampling(SamplingParams{Temperature: &first, MaxTokens: &firstCap})

		second, secondCap := 0.9, 4096
		r.SetSampling(SamplingParams{Temperature: &second, MaxTokens: &secondCap})

		st := r.State()
		if st.Sampling.Temperature == nil || *st.Sampling.Temperature != 0.9 {
			t.Errorf("a later temperature did not overwrite: %+v", st.Sampling)
		}
		if st.Sampling.MaxTokens == nil || *st.Sampling.MaxTokens != 4096 {
			t.Errorf("a later max-tokens did not overwrite: %+v", st.Sampling)
		}
	})

	t.Run("an all-nil set still counts as a mutation", func(t *testing.T) {
		// revision is the acted-fire probe (R4) — it bumps per mutator call, not per
		// field actually written.
		r := sysUserReq(t)
		before := r.Revision()
		r.SetSampling(SamplingParams{})
		if got := r.Revision(); got != before+1 {
			t.Errorf("revision = %d after an all-nil set, want %d", got, before+1)
		}
	})
}

func TestRequestView(t *testing.T) {
	budget := Budget{ContextLimit: 8192, CharsPerToken: 4}
	r := NewRequest("model-x", []Message{
		{Role: RoleSystem, Content: "s"},
		{Role: RoleUser, Content: "u1"},
		{Role: RoleAssistant, Content: "a"},
		{Role: RoleUser, Content: "u2"},
	}, []ToolDef{{Name: "t"}}, budget, 7)
	v := r.View()

	if r.Model() != "model-x" {
		t.Errorf("Model = %q", r.Model())
	}
	if v.Turn() != 7 {
		t.Errorf("Turn = %d, want 7", v.Turn())
	}
	if v.Budget() != budget {
		t.Errorf("Budget = %+v, want %+v", v.Budget(), budget)
	}
	if got := v.Tools(); len(got) != 1 || got[0].Name != "t" {
		t.Errorf("Tools = %+v", got)
	}
	conv := v.Conversation()
	if conv.Len() != 4 {
		t.Errorf("Conversation.Len = %d, want 4", conv.Len())
	}
	if msg, idx, ok := conv.LastUser(); !ok || idx != 3 || msg.Content != "u2" {
		t.Errorf("LastUser = (%+v, %d, %v), want u2 at 3", msg, idx, ok)
	}
	var seen int
	conv.Range(func(i int, m Message) bool { seen++; return i < 1 }) // stop after index 1
	if seen != 2 {
		t.Errorf("Range visited %d messages before stopping, want 2", seen)
	}
	if conv.At(2).Content != "a" {
		t.Errorf("At(2) = %q, want a", conv.At(2).Content)
	}
}

func TestConversationViewPairing(t *testing.T) {
	v := loopView{messages: []Message{
		{Role: RoleUser, Content: "read foo"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call-7", Tool: "read_file", Arguments: json.RawMessage(`{"path":"foo"}`)}}},
		{Role: RoleTool, Content: "foo contents", ToolCallID: "call-7"},
	}}
	conv := v.Conversation()

	call, idx, ok := conv.CallByID("call-7")
	if !ok || idx != 1 || call.Tool != "read_file" {
		t.Errorf("CallByID = (%+v, %d, %v), want read_file at 1", call, idx, ok)
	}
	res, ridx, ok := conv.ResultFor("call-7")
	if !ok || ridx != 2 || res.Content != "foo contents" {
		t.Errorf("ResultFor = (%+v, %d, %v), want the tool result at 2", res, ridx, ok)
	}
	if _, _, ok := conv.CallByID("missing"); ok {
		t.Error("CallByID resolved a nonexistent id")
	}
	if _, _, ok := conv.ResultFor("missing"); ok {
		t.Error("ResultFor resolved a nonexistent id")
	}
}

func TestMessageExtra(t *testing.T) {
	plain := Message{Role: RoleUser, Content: "hi"}
	if _, ok := plain.Extra("reasoning_content"); ok {
		t.Error("a literal Message reported an Extra it never carried")
	}
	withExtra := Message{
		Role:  RoleAssistant,
		extra: map[string]json.RawMessage{"reasoning_content": json.RawMessage(`"thought"`)},
	}
	if v, ok := withExtra.Extra("reasoning_content"); !ok || string(v) != `"thought"` {
		t.Errorf("Extra = %q ok=%v, want the preserved field", v, ok)
	}
}

// TestMessageExtraRoundTrip is the P1.6 schema proof: a Message's preserved wire siblings
// survive a JSON round-trip, are flattened at the top level (the OpenAI chat shape, not
// nested), and the known fields never leak into the Extra set.
func TestMessageExtraRoundTrip(t *testing.T) {
	orig := Message{Role: RoleAssistant, Content: "the answer"}.
		WithExtra("reasoning_content", json.RawMessage(`"chain of thought"`)).
		WithExtra("tool_choice", json.RawMessage(`"auto"`))

	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	// Extras are flattened as top-level siblings of the known fields, not nested.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("Unmarshal to map: %v", err)
	}
	if _, nested := raw["extra"]; nested {
		t.Errorf("extras nested under an \"extra\" key, want flattened siblings: %s", data)
	}
	if string(raw["reasoning_content"]) != `"chain of thought"` {
		t.Errorf("reasoning_content not flattened at top level: %s", data)
	}
	if string(raw["content"]) != `"the answer"` {
		t.Errorf("known field content missing or renamed: %s", data)
	}

	var got Message
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal to Message: %v", err)
	}
	if got.Role != RoleAssistant || got.Content != "the answer" {
		t.Errorf("known fields not restored: %+v", got)
	}
	if v, ok := got.Extra("reasoning_content"); !ok || string(v) != `"chain of thought"` {
		t.Errorf("reasoning_content did not round-trip: %q ok=%v", v, ok)
	}
	if v, ok := got.Extra("tool_choice"); !ok || string(v) != `"auto"` {
		t.Errorf("tool_choice did not round-trip: %q ok=%v", v, ok)
	}
	if _, ok := got.Extra("content"); ok {
		t.Error("a known field leaked into the Extra set")
	}

	t.Run("collects an upstream wire message's unknown siblings into Extra", func(t *testing.T) {
		wire := []byte(`{"role":"assistant","content":"hi","reasoning_content":"because","logprobs":{"x":1}}`)
		var m Message
		if err := json.Unmarshal(wire, &m); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if v, ok := m.Extra("reasoning_content"); !ok || string(v) != `"because"` {
			t.Errorf("reasoning_content not collected: %q ok=%v", v, ok)
		}
		if v, ok := m.Extra("logprobs"); !ok || string(v) != `{"x":1}` {
			t.Errorf("unknown object sibling not collected: %q ok=%v", v, ok)
		}
	})
}

// TestMessageInterjectedRoundTripsJSON proves the marker survives a session snapshot without a
// SessionVersion bump: it marshals as an omitempty sibling, decodes back, is absent from an
// ordinary message's bytes, and decodes false from a payload written before the key existed —
// all while the unknown-sibling passthrough keeps working alongside it.
func TestMessageInterjectedRoundTripsJSON(t *testing.T) {
	marked := Message{Role: RoleUser, Content: "also check the tests", Interjected: true}

	data, err := json.Marshal(marked)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	const want = `{"role":"user","content":"also check the tests","interjected":true}`
	if string(data) != want {
		t.Errorf("marked Message JSON = %s, want %s", data, want)
	}

	var got Message
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !got.Interjected || got.Content != marked.Content || got.Role != marked.Role {
		t.Errorf("round-trip lost the marker or a known field: %+v", got)
	}
	if _, leaked := got.Extra("interjected"); leaked {
		t.Error("the interjected key leaked into the Extra set — it is a known field")
	}

	t.Run("an ordinary message never emits the key", func(t *testing.T) {
		plain, err := json.Marshal(Message{Role: RoleUser, Content: "the ask"})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if bytes.Contains(plain, []byte("interjected")) {
			t.Errorf("unmarked Message JSON = %s, want no interjected key", plain)
		}
	})

	t.Run("a payload without the key decodes false", func(t *testing.T) {
		var old Message
		if err := json.Unmarshal([]byte(`{"role":"user","content":"the ask"}`), &old); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if old.Interjected {
			t.Error("a pre-marker snapshot decoded Interjected = true")
		}
	})

	t.Run("unknown siblings still pass through alongside the marker", func(t *testing.T) {
		wire := []byte(`{"role":"user","content":"remark","interjected":true,"logprobs":{"x":1}}`)
		var m Message
		if err := json.Unmarshal(wire, &m); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if !m.Interjected {
			t.Error("marker lost when unknown siblings were present")
		}
		if v, ok := m.Extra("logprobs"); !ok || string(v) != `{"x":1}` {
			t.Errorf("unknown sibling not collected: %q ok=%v", v, ok)
		}
		again, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		const wantAgain = `{"role":"user","content":"remark","interjected":true,"logprobs":{"x":1}}`
		if string(again) != wantAgain {
			t.Errorf("re-marshal = %s, want %s", again, wantAgain)
		}
	})
}

// TestMessageImagesRoundTripJSON pins the snapshot shape of a message's image parts: they ride
// under the Apogee-owned "images" key with Data base64-encoded, decode back byte-for-byte, never
// leak into the Extra set, stay off a text-only message, and a snapshot written before the key
// existed decodes with no images.
func TestMessageImagesRoundTripJSON(t *testing.T) {
	t.Parallel()

	withImage := Message{Role: RoleUser, Content: "what is this?", Images: []Image{
		{Name: "shot.png", MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
	}}

	data, err := json.Marshal(withImage)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	const want = `{"role":"user","content":"what is this?",` +
		`"images":[{"name":"shot.png","media_type":"image/png","data":"iVBORw=="}]}`
	if string(data) != want {
		t.Errorf("Message JSON = %s, want %s", data, want)
	}

	var got Message
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if len(got.Images) != 1 || got.Images[0].Name != "shot.png" ||
		got.Images[0].MediaType != "image/png" || !bytes.Equal(got.Images[0].Data, withImage.Images[0].Data) {
		t.Errorf("round-trip Images = %+v, want %+v", got.Images, withImage.Images)
	}
	if _, leaked := got.Extra("images"); leaked {
		t.Error("the images key leaked into the Extra set — it is a known field")
	}

	t.Run("a text-only message never emits the key", func(t *testing.T) {
		plain, err := json.Marshal(Message{Role: RoleUser, Content: "the ask"})
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if bytes.Contains(plain, []byte("images")) {
			t.Errorf("text-only Message JSON = %s, want no images key", plain)
		}
	})

	t.Run("a payload without the key decodes no images", func(t *testing.T) {
		var old Message
		if err := json.Unmarshal([]byte(`{"role":"user","content":"the ask"}`), &old); err != nil {
			t.Fatalf("Unmarshal: %v", err)
		}
		if old.Images != nil {
			t.Errorf("a pre-images snapshot decoded Images = %+v, want nil", old.Images)
		}
	})
}

// TestUserInputImagesRoundTripJSON pins that a pending input's images survive a snapshot and that
// a snapshot saved before the field existed still loads with none.
func TestUserInputImagesRoundTripJSON(t *testing.T) {
	t.Parallel()

	in := UserInput{Text: "look", Images: []Image{{Name: "a.jpg", MediaType: "image/jpeg", Data: []byte("jpg")}}}

	data, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var got UserInput
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	if len(got.Images) != 1 || got.Images[0].Name != "a.jpg" || string(got.Images[0].Data) != "jpg" {
		t.Errorf("round-trip Images = %+v, want %+v", got.Images, in.Images)
	}
	var old UserInput
	if err := json.Unmarshal([]byte(`{"Text":"look","FileRefs":null}`), &old); err != nil {
		t.Fatalf("Unmarshal old: %v", err)
	}
	if old.Images != nil {
		t.Errorf("a pre-images UserInput decoded Images = %+v, want nil", old.Images)
	}
}

// TestMessageMarshalDeterministic locks in stable, sorted Extra key order on the wire, so a
// snapshot carrying preserved siblings is byte-reproducible — Go's randomized map iteration
// order must not leak into the serialized form.
func TestMessageMarshalDeterministic(t *testing.T) {
	m := Message{Role: RoleAssistant, Content: "x"}.
		WithExtra("zeta", json.RawMessage(`1`)).
		WithExtra("alpha", json.RawMessage(`2`)).
		WithExtra("mu", json.RawMessage(`3`))

	first, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for i := 0; i < 50; i++ {
		again, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("Marshal #%d: %v", i, err)
		}
		if !bytes.Equal(first, again) {
			t.Fatalf("non-deterministic Message JSON:\n %s\nvs\n %s", first, again)
		}
	}
	// Known fields keep messageJSON order; the extras follow in sorted key order.
	const want = `{"role":"assistant","content":"x","alpha":2,"mu":3,"zeta":1}`
	if string(first) != want {
		t.Errorf("Message JSON = %s, want %s", first, want)
	}
}

func TestResponse(t *testing.T) {
	view := loopView{messages: []Message{{Role: RoleUser, Content: "u"}}}
	calls := []ToolCall{{ID: "c1", Tool: "write_file", Arguments: json.RawMessage(`{"path":"a"}`)}}
	resp := NewResponse("answer", "reasoning", calls, FinishToolCalls, view)

	if resp.Text() != "answer" {
		t.Errorf("Text = %q", resp.Text())
	}
	if think, ok := resp.Thinking(); !ok || think != "reasoning" {
		t.Errorf("Thinking = (%q, %v)", think, ok)
	}
	if resp.FinishReason() != FinishToolCalls {
		t.Errorf("FinishReason = %q", resp.FinishReason())
	}
	if resp.View().Conversation().Len() != 1 {
		t.Errorf("View did not carry the conversation window")
	}

	// Mutate via the intercept surface.
	resp.SetText("intercepted")
	resp.SetToolCallArguments(0, json.RawMessage(`{"path":"b"}`))
	resp.SetToolCallArguments(5, json.RawMessage(`{"ignored":true}`)) // out of range, no-op
	if resp.Text() != "intercepted" {
		t.Errorf("SetText not applied: %q", resp.Text())
	}
	if got := resp.ToolCalls(); len(got) != 1 || string(got[0].Arguments) != `{"path":"b"}` {
		t.Errorf("SetToolCallArguments not applied: %+v", got)
	}

	// A returned ToolCalls copy must not let the caller mutate backing storage.
	got := resp.ToolCalls()
	got[0].Tool = "evil"
	if resp.ToolCalls()[0].Tool != "write_file" {
		t.Error("ToolCalls returned an aliased slice; caller mutated backing storage")
	}

	t.Run("absent thinking reports ok=false", func(t *testing.T) {
		r := NewResponse("x", "", nil, FinishStop, nil) // nil view must not panic
		if _, ok := r.Thinking(); ok {
			t.Error("Thinking ok=true with no thinking channel")
		}
		if r.View() == nil {
			t.Error("View returned nil for a nil-view Response")
		}
	})
}

func TestConversationEditing(t *testing.T) {
	base := func() *Conversation {
		return NewConversation([]Message{
			{Role: RoleSystem, Content: "s0"},
			{Role: RoleSystem, Content: "s1"},
			{Role: RoleUser, Content: "u0"},
			{Role: RoleAssistant, Content: "a0"},
			{Role: RoleTool, Content: "t0", ToolCallID: "x"},
			{Role: RoleUser, Content: "u1"},
		})
	}

	t.Run("PrefixEnd spans leading system + first user", func(t *testing.T) {
		if got := base().PrefixEnd(); got != 3 {
			t.Errorf("PrefixEnd = %d, want 3", got)
		}
	})

	t.Run("AssistantBoundaries lists assistant indices", func(t *testing.T) {
		got := base().AssistantBoundaries()
		if len(got) != 1 || got[0] != 3 {
			t.Errorf("AssistantBoundaries = %v, want [3]", got)
		}
	})

	t.Run("DropRange drops the middle and clamps bounds", func(t *testing.T) {
		c := base()
		c.DropRange(2, 5) // drop u0, a0, t0
		if c.Len() != 3 {
			t.Fatalf("Len after drop = %d, want 3", c.Len())
		}
		if c.At(2).Content != "u1" {
			t.Errorf("tail after drop = %q, want u1", c.At(2).Content)
		}
		c.DropRange(-5, 100) // clamps to whole range
		if c.Len() != 0 {
			t.Errorf("clamped DropRange should empty the conversation, got Len=%d", c.Len())
		}
		c.DropRange(0, 0) // empty range no-op on empty conv
	})

	t.Run("Insert clamps and shifts", func(t *testing.T) {
		c := base()
		c.Insert(0, Message{Role: RoleSystem, Content: "front"})
		c.Insert(999, Message{Role: RoleUser, Content: "back"})
		if c.At(0).Content != "front" {
			t.Errorf("Insert(0) head = %q", c.At(0).Content)
		}
		if c.At(c.Len()-1).Content != "back" {
			t.Errorf("Insert(oob) tail = %q", c.At(c.Len()-1).Content)
		}
	})

	t.Run("Replace swaps the whole list", func(t *testing.T) {
		c := base()
		c.Replace([]Message{{Role: RoleSystem, Content: "only"}})
		if c.Len() != 1 || c.At(0).Content != "only" {
			t.Errorf("Replace failed: Len=%d", c.Len())
		}
	})

	t.Run("Append grows the conversation at the end", func(t *testing.T) {
		c := base()
		c.Append(Message{Role: RoleAssistant, Content: "a1"})
		if c.Len() != 7 || c.At(6).Content != "a1" {
			t.Errorf("Append failed: Len=%d tail=%q", c.Len(), c.At(c.Len()-1).Content)
		}
		empty := NewConversation(nil)
		empty.Append(Message{Role: RoleUser, Content: "first"})
		if empty.Len() != 1 || empty.At(0).Content != "first" {
			t.Errorf("Append onto an empty conversation failed: Len=%d", empty.Len())
		}
	})

	t.Run("SetMessageContent edits in place", func(t *testing.T) {
		c := base()
		c.SetMessageContent(2, "u0-edited")
		c.SetMessageContent(-1, "x")
		if c.At(2).Content != "u0-edited" {
			t.Errorf("SetMessageContent in-range failed: %q", c.At(2).Content)
		}
	})
}

// TestConversationDeferSurvivesRoundTrip is the domain-level proof of the P1.5
// defer-feed-forward primitive: a deferred correction recorded on the
// Conversation survives a serialize/deserialize boundary (the snapshot/resume path)
// and, drained on the next turn, injects role-safely into the outgoing Request. The
// loop integration that runs post-response reactions and snapshots the unified
// conversation lands in P1.2/P1.6; this proves the primitives those steps compose.
func TestConversationDeferSurvivesRoundTrip(t *testing.T) {
	conv := NewConversation([]Message{{Role: RoleUser, Content: "go"}})
	conv.Defer("apply the correction")
	conv.Defer("and this one")

	data, err := json.Marshal(conv)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var restored Conversation
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	injects, ok := restored.TakeDeferred()
	if !ok || len(injects) != 2 || injects[0] != "apply the correction" || injects[1] != "and this one" {
		t.Fatalf("deferred corrections did not survive the round-trip: %v (ok=%v)", injects, ok)
	}
	if _, ok := restored.TakeDeferred(); ok {
		t.Error("TakeDeferred returned corrections twice; the queue was not drained")
	}

	// Feed-forward: the drained corrections inject into the next request.
	req := NewRequest("m", restored.Messages(), nil, Budget{}, 1)
	for _, in := range injects {
		req.InjectContext(in)
	}
	msgs := req.State().Messages
	if len(msgs) != 3 || msgs[0].Content != "apply the correction" || msgs[1].Content != "and this one" {
		t.Errorf("deferred corrections did not feed-forward into the request: %+v", msgs)
	}
}

// TestConversationDeferredQueueLifetime pins the Exchange-scoped queue operations the loop uses to
// keep a Deferred Response Action from crossing an Exchange boundary (item 7 / F6): DeferredLen
// reports the current depth, TruncateDeferred drops back to a floor (dropping a cancelled Turn's own
// deferrals), and ClearDeferred empties the queue at an Exchange end.
func TestConversationDeferredQueueLifetime(t *testing.T) {
	conv := NewConversation([]Message{{Role: RoleUser, Content: "go"}})
	if conv.DeferredLen() != 0 {
		t.Fatalf("fresh DeferredLen = %d, want 0", conv.DeferredLen())
	}

	conv.Defer("drained directive")
	floor := conv.DeferredLen() // the pre-hooks floor a cancel truncates back to
	conv.Defer("cancelled turn's re-derivation")
	if conv.DeferredLen() != 2 {
		t.Fatalf("DeferredLen after two Defers = %d, want 2", conv.DeferredLen())
	}

	// TruncateDeferred drops the cancelled Turn's own deferral, keeping only the floor.
	conv.TruncateDeferred(floor)
	injects, ok := conv.TakeDeferred()
	if !ok || len(injects) != 1 || injects[0] != "drained directive" {
		t.Fatalf("after TruncateDeferred(%d) the queue = %v (ok=%v), want just the drained directive", floor, injects, ok)
	}

	// TruncateDeferred is clamped and idempotent past the length; a negative floor empties it.
	conv.Defer("a")
	conv.Defer("b")
	conv.TruncateDeferred(5) // >= len: no-op
	if conv.DeferredLen() != 2 {
		t.Errorf("TruncateDeferred past len changed the queue: DeferredLen = %d, want 2", conv.DeferredLen())
	}
	conv.TruncateDeferred(-1) // clamped to 0: empties
	if conv.DeferredLen() != 0 {
		t.Errorf("TruncateDeferred(-1) did not empty the queue: DeferredLen = %d, want 0", conv.DeferredLen())
	}

	// ClearDeferred empties a populated queue and is a no-op on an empty one.
	conv.Defer("stale directive")
	conv.ClearDeferred()
	if conv.DeferredLen() != 0 {
		t.Errorf("ClearDeferred left %d directives queued, want 0", conv.DeferredLen())
	}
	if _, ok := conv.TakeDeferred(); ok {
		t.Error("TakeDeferred returned corrections after ClearDeferred; the queue was not emptied")
	}
	conv.ClearDeferred() // no-op, no panic
}

// TestResponseAppendToolCall proves the post-response tool-call synthesis seam (ADR 0014
// item 2): a synthesized call appended to a response with none becomes visible through
// ToolCalls() (so the loop dispatches it like a model-emitted call), and the mutation bumps
// the revision so hookrun books it as an acted fire (R4).
func TestResponseAppendToolCall(t *testing.T) {
	resp := NewResponse("here is the plan", "", nil, FinishStop, nil)
	if len(resp.ToolCalls()) != 0 {
		t.Fatalf("precondition: response should start with no tool calls, got %d", len(resp.ToolCalls()))
	}
	before := resp.Revision()

	call := ToolCall{ID: "text_call_0", Tool: "sub_agent", Arguments: json.RawMessage(`{"task":"do the first subtask"}`)}
	resp.AppendToolCall(call)

	if resp.Revision() == before {
		t.Error("AppendToolCall did not bump the revision; the acted-fire probe would miss it")
	}
	got := resp.ToolCalls()
	if len(got) != 1 || got[0].Tool != "sub_agent" || string(got[0].Arguments) != `{"task":"do the first subtask"}` {
		t.Fatalf("appended call not visible via ToolCalls(): %+v", got)
	}

	// A second append accumulates rather than replacing — the loop dispatches each.
	resp.AppendToolCall(ToolCall{ID: "text_call_1", Tool: "sub_agent", Arguments: json.RawMessage(`{"task":"second"}`)})
	if got := resp.ToolCalls(); len(got) != 2 {
		t.Errorf("second AppendToolCall did not accumulate: %+v", got)
	}

	// The returned slice is a copy — a caller mutating it cannot reach the response's storage.
	got = resp.ToolCalls()
	got[0].Tool = "evil"
	if resp.ToolCalls()[0].Tool != "sub_agent" {
		t.Error("AppendToolCall exposed aliased backing storage through ToolCalls()")
	}
}

// TestLoopViewDepth proves the Depth() seam ADR 0014's gate reads: a Request stamped with a
// nesting level surfaces it through View().Depth() (and the Response produced against that
// view), while an unstamped Request and the degraded no-view Response report the top-level 0.
func TestLoopViewDepth(t *testing.T) {
	req := NewRequest("m", []Message{{Role: RoleUser, Content: "hi"}}, nil, Budget{}, 0)
	if got := req.View().Depth(); got != 0 {
		t.Errorf("a Request built without SetDepth reports Depth %d, want 0 (top-level default)", got)
	}

	req.SetDepth(1)
	if got := req.View().Depth(); got != 1 {
		t.Errorf("after SetDepth(1), View().Depth() = %d, want 1", got)
	}
	// SetDepth is loop setup, not a hook mutation — it must not read as an acted fire.
	if req.Revision() != 0 {
		t.Errorf("SetDepth bumped the revision to %d; it must not book an acted fire", req.Revision())
	}

	// A Response produced against the request's view inherits its depth.
	resp := NewResponse("answer", "", nil, FinishStop, req.View())
	if got := resp.View().Depth(); got != 1 {
		t.Errorf("Response.View().Depth() = %d, want 1 (inherited from the request view)", got)
	}
	// The degraded nil-view Response reports the top-level default rather than panicking.
	if got := NewResponse("x", "", nil, FinishStop, nil).View().Depth(); got != 0 {
		t.Errorf("nil-view Response reports Depth %d, want 0", got)
	}
}

// TestLoopViewParallelAgents proves the ParallelAgents() seam a batching reaction reads (ADR 0039 /
// ADR 0014 amendment 2026-08-07): the SetDepth sibling stamps the delegation width onto a Request,
// the view — and the Response produced against it — surfaces it, and an unstamped Request or the
// degraded no-view Response reports 0, the serial floor.
func TestLoopViewParallelAgents(t *testing.T) {
	req := NewRequest("m", []Message{{Role: RoleUser, Content: "hi"}}, nil, Budget{}, 0)
	if got := req.View().ParallelAgents(); got != 0 {
		t.Errorf("a Request built without SetParallelAgents reports %d, want 0 (the serial floor)", got)
	}

	req.SetParallelAgents(4)
	if got := req.View().ParallelAgents(); got != 4 {
		t.Errorf("after SetParallelAgents(4), View().ParallelAgents() = %d, want 4", got)
	}
	// Like SetDepth it is loop setup, not a hook mutation — it must not read as an acted fire.
	if req.Revision() != 0 {
		t.Errorf("SetParallelAgents bumped the revision to %d; it must not book an acted fire", req.Revision())
	}

	// A Response produced against the request's view inherits the width — the intercept that
	// synthesizes a batch reads it there, not on the Request.
	resp := NewResponse("answer", "", nil, FinishStop, req.View())
	if got := resp.View().ParallelAgents(); got != 4 {
		t.Errorf("Response.View().ParallelAgents() = %d, want 4 (inherited from the request view)", got)
	}
	if got := NewResponse("x", "", nil, FinishStop, nil).View().ParallelAgents(); got != 0 {
		t.Errorf("nil-view Response reports ParallelAgents %d, want 0", got)
	}
}

func equalRoles(a, b []Role) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestMessageAdviceNeverReachesTheRecord pins the session-record strip at the message
// encoder: an advised message serializes as the content it carried BEFORE the fence, with no
// trace of the span, while a message with no ledger serializes exactly as it always did.
func TestMessageAdviceNeverReachesTheRecord(t *testing.T) {
	bare := Message{Role: RoleTool, Content: "3 files changed", ToolCallID: "call-1", ToolOutcome: ToolOutcomeSucceeded}

	plain, err := json.Marshal(bare)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	const want = `{"role":"tool","content":"3 files changed","tool_call_id":"call-1","tool_outcome":"ok"}`
	if string(plain) != want {
		t.Errorf("unadvised Message JSON = %s, want %s", plain, want)
	}

	advised := bare.WithAdvice(
		AdviceSpan{Reaction: "lint", Origin: OriginUser, Moment: MomentPostToolResult, Turn: 3},
		"two findings",
	)

	data, err := json.Marshal(advised)
	if err != nil {
		t.Fatalf("Marshal advised: %v", err)
	}
	if string(data) != string(plain) {
		t.Errorf("advised Message JSON = %s, want the unadvised bytes %s", data, plain)
	}
	if bytes.Contains(data, []byte("advice")) {
		t.Errorf("an advice span reached the record: %s", data)
	}

	var restored Message
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if restored.Content != bare.Content || len(restored.Advice) != 0 {
		t.Errorf("resumed message = %q with %d spans, want %q with none",
			restored.Content, len(restored.Advice), bare.Content)
	}
}

// TestConversationAdviceStrippedFromTheRecord walks the whole record path: a Conversation
// holding one advised tool result persists the bare content, and a resume from that record
// carries no advice to re-read.
func TestConversationAdviceStrippedFromTheRecord(t *testing.T) {
	conv := NewConversation([]Message{
		{Role: RoleUser, Content: "run the linter"},
		Message{Role: RoleTool, Content: "exit 0", ToolCallID: "call-1"}.WithAdvice(
			AdviceSpan{Reaction: "lint", Origin: OriginUser, Moment: MomentFileChanged, Turn: 1},
			"style drift in two files",
		),
	})

	data, err := json.Marshal(conv)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if bytes.Contains(data, []byte("style drift")) || bytes.Contains(data, []byte("[advice")) {
		t.Errorf("advice persisted into the session record: %s", data)
	}

	var restored Conversation
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if restored.Len() != 2 {
		t.Fatalf("restored %d messages, want 2", restored.Len())
	}
	if got := restored.At(1).Content; got != "exit 0" {
		t.Errorf("restored tool content = %q, want %q", got, "exit 0")
	}
	if spans := restored.At(1).Advice; len(spans) != 0 {
		t.Errorf("restored %d advice spans, want none", len(spans))
	}
}

// TestConversationAdviceSurvivesAPrunedMessage covers the prune's path: the stub written
// through SetMessageContent is shorter than the fence's offset, so the ledger is dropped and
// the record is written whole instead of slicing past the end.
func TestConversationAdviceSurvivesAPrunedMessage(t *testing.T) {
	conv := NewConversation([]Message{
		Message{Role: RoleTool, Content: "a long tool result", ToolCallID: "call-1"}.WithAdvice(
			AdviceSpan{Reaction: "lint", Origin: OriginUser, Moment: MomentPostToolResult, Turn: 1},
			"two findings",
		),
	})

	conv.SetMessageContent(0, "[pruned]")

	if spans := conv.At(0).Advice; len(spans) != 0 {
		t.Errorf("ledger kept %d stale spans after the prune, want none", len(spans))
	}
	data, err := json.Marshal(conv)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !bytes.Contains(data, []byte(`"content":"[pruned]"`)) {
		t.Errorf("pruned message JSON = %s, want the stub written whole", data)
	}
}

// TestConversationNoteMessage pins the history-side note: NoteMessage fences the text onto the
// message at the index as an engine note on the topic — content, ledger row and revision all
// move — and an out-of-range index changes nothing.
func TestConversationNoteMessage(t *testing.T) {
	const topic = "cancelled"
	conv := NewConversation([]Message{
		{Role: RoleUser, Content: "do it"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call-1", Tool: "read_file"}}},
		{Role: RoleTool, Content: "ok", ToolCallID: "call-1"},
	})
	before := conv.Revision()

	conv.NoteMessage(2, topic, "the run stopped here")

	noted := conv.At(2)
	if want := "ok" + RenderEngineNote(topic, "the run stopped here"); noted.Content != want {
		t.Errorf("noted content = %q, want %q", noted.Content, want)
	}
	if len(noted.Advice) != 1 || noted.Advice[0].Topic != topic || noted.Advice[0].Origin != OriginEngine || noted.Advice[0].Offset != len("ok") {
		t.Errorf("ledger = %+v, want one engine row on %q at offset 2", noted.Advice, topic)
	}
	if !conv.HasEngineNote(topic) {
		t.Error("HasEngineNote does not see the note NoteMessage landed")
	}
	if conv.Revision() == before {
		t.Error("NoteMessage did not bump the revision")
	}

	after := conv.Revision()
	conv.NoteMessage(3, topic, "out of range")
	conv.NoteMessage(-1, topic, "out of range")
	if conv.Revision() != after || conv.Len() != 3 {
		t.Errorf("an out-of-range NoteMessage changed the conversation (revision %d → %d, len %d)", after, conv.Revision(), conv.Len())
	}
}

// TestConversationHasEngineNote pins the query a once-per-conversation note latches on: true
// for the topic a tool message carries, false for another topic, false once SetMessageContent
// shortened the message below the note's offset (the ledger went with the fence), and false once
// it replaced the message with a body LONGER than the offset that spells no header — the prune
// stub over a short noted body, where the offset still falls inside the content but the fence no
// longer stands there, so dropStaleAdvice clears the ledger all the same.
func TestConversationHasEngineNote(t *testing.T) {
	const topic = "step budget"
	noted := Message{Role: RoleTool, Content: "ok", ToolCallID: "call-1"}.WithEngineNote(topic, "3 of 4 used")
	build := func() *Conversation {
		return NewConversation([]Message{
			{Role: RoleUser, Content: "do it"},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call-1", Tool: "read_file"}}},
			noted,
		})
	}
	stub := "[pruned: 1 lines from read_file main.go — re-run the call if you need it]"
	if len(stub) <= noted.Advice[0].Offset {
		t.Fatalf("stub of %d bytes must exceed the note's offset %d so the offset alone cannot tell the fence is gone", len(stub), noted.Advice[0].Offset)
	}

	cases := []struct {
		name      string
		rewritten bool   // SetMessageContent replaces the noted message with content
		content   string // the replacement, when rewritten
		topic     string
		want      bool
	}{
		{name: "the noted topic", topic: topic, want: true},
		{name: "another topic", topic: "wrap-up", want: false},
		{name: "shortened below the offset", rewritten: true, content: "", topic: topic, want: false},
		{name: "a longer body without the header", rewritten: true, content: stub, topic: topic, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conv := build()
			if tc.rewritten {
				conv.SetMessageContent(2, tc.content)
			}

			if got := conv.HasEngineNote(tc.topic); got != tc.want {
				t.Errorf("HasEngineNote(%q) = %v, want %v (content %q, ledger %+v)", tc.topic, got, tc.want, conv.At(2).Content, conv.At(2).Advice)
			}
			if tc.rewritten && len(conv.At(2).Advice) != 0 {
				t.Errorf("ledger = %+v after the rewrite lost the fence, want it empty", conv.At(2).Advice)
			}
		})
	}
}
