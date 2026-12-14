package domain

import (
	"encoding/json"
	"slices"
	"strings"
)

// ----------------------------------------------------------------------------
// Request — the pre-request hook's working value
// ----------------------------------------------------------------------------

// Request is the outgoing Upstream request a pre-request reaction may shape. Reads go
// through View; mutations are the characterised operation set from apogee-sim's
// pre-request lab rows. The loop builds one with NewRequest, hands it to every
// pre-request reaction (their mutations compose), then drains it with State to project
// onto the provider wire shape.
type Request struct {
	model    string
	messages []Message
	tools    []ToolDef
	budget   Budget
	turn     int
	sampling SamplingParams
	extras   map[string]json.RawMessage
	revision int // bumped by each mutator — the acted-fire probe (R4), read via Revision
	depth    int // sub-agent nesting level surfaced through View().Depth() (0 = top-level; ADR 0013/0014)
	// parallelAgents is the delegation width surfaced through View().ParallelAgents(): how many
	// sub_agent calls this agent may run at once (ADR 0039). 0 = unstamped, read as the serial floor.
	parallelAgents int

	// committedLen bounds the history View() exposes to the post-response scanners: it is
	// frozen at the first retry-in-place append (AppendSupersededAssistant), so the
	// request-scoped superseded attempt + correction never masquerade as committed history
	// to a history-scanning lab hook or to the tool-loop breaker Floor guard (item 10, sim parity — the sim's
	// retry builders left the detector's request unmutated). -1 means no retry appendage has been recorded,
	// so View() exposes the whole request. State() (the model-facing projection) is never
	// bounded — the appendage still reaches the Upstream.
	//
	// Once frozen it is MAINTAINED, not static (F2): a below-boundary structural mutation
	// (InjectContext inserting before the Exchange opening, or appendOrCreateSystem
	// prepending a system message) shifts committed indices, so committedLen advances to keep
	// View() pinned to the same logical committed history. This matters for a retry whose
	// superseded reply had no text, where nothing is appended so a correction on a user tail
	// lands below the boundary rather than after it.
	committedLen int
}

// NewRequest builds the pre-request working value from loop state (engine seam). The
// messages and tools slices are copied, so a reaction mutating the Request never reaches
// back into the loop's conversation storage.
func NewRequest(model string, messages []Message, tools []ToolDef, budget Budget, turn int) *Request {
	return &Request{
		model:        model,
		messages:     append([]Message(nil), messages...),
		tools:        append([]ToolDef(nil), tools...),
		budget:       budget,
		turn:         turn,
		committedLen: -1, // no retry appendage yet — View() exposes the whole request
	}
}

// RequestState is the post-hook state of a Request the loop reads to build the
// provider request (engine seam). Hooks shape the Request through its mutators and
// never call State.
type RequestState struct {
	Model    string
	Messages []Message
	Tools    []ToolDef
	Sampling SamplingParams
	Extras   map[string]json.RawMessage
}

// State returns the Request's current state after any hook mutations (engine seam).
// The slices and the extras map are copies, so the loop's projection cannot disturb
// the Request and a later hook (none run after the drain today) would still see a
// faithful value.
func (r *Request) State() RequestState {
	return RequestState{
		Model:    r.model,
		Messages: append([]Message(nil), r.messages...),
		Tools:    append([]ToolDef(nil), r.tools...),
		Sampling: r.sampling,
		Extras:   cloneRawMap(r.extras),
	}
}

// View exposes the read-only conversation/tools/budget window. The conversation is bounded
// to committedLen once a retry-in-place has appended a superseded exchange (item 10): the
// post-response scanners then see only committed history + the response under review, never
// the request-scoped superseded attempt/correction — matching the sim, whose retry builders
// ran their detectors against the unmutated request. The tool menu and budget are unbounded.
func (r *Request) View() LoopView {
	messages := r.messages
	if r.committedLen >= 0 && r.committedLen <= len(r.messages) {
		messages = r.messages[:r.committedLen]
	}
	return loopView{
		messages:       messages,
		tools:          r.tools,
		budget:         r.budget,
		turn:           r.turn,
		depth:          r.depth,
		parallelAgents: r.parallelAgents,
	}
}

// Model is the target model id (the Library keys its lookup on this).
func (r *Request) Model() string { return r.model }

// Revision reports how many mutations have been applied to the Request — the loop's
// acted-fire probe (R4, engine seam): hookrun snapshots it around each catalogued fire
// and books the fire only when the counter moved. A hook never needs it.
func (r *Request) Revision() int { return r.revision }

// SetDepth records the sub-agent nesting level this request runs at (engine seam, ADR
// 0013/0014): the loop stamps it from Agent.depth so a pre-request hook reading
// req.View().Depth() can tell a top-level (0) from a nested request. It is loop setup, not a
// hook mutation — it carries no acted-fire meaning and so does NOT bump the revision. A
// Request built without it reports Depth 0, the top-level default.
func (r *Request) SetDepth(depth int) { r.depth = depth }

// SetParallelAgents records how many sub_agent delegations the agent building this request may
// run at once (engine seam, ADR 0039 — the SetDepth sibling): the loop stamps the bound server's
// resolved Parallel agents cap at Depth 0 and 1 deeper down, so a post-response hook reading
// req.View().ParallelAgents() knows how wide a batch of delegations it may synthesize. Like
// SetDepth it is loop setup rather than a hook mutation, so it does NOT bump the revision. A
// Request built without it reports 0 — read as 1, the serial floor.
func (r *Request) SetParallelAgents(width int) { r.parallelAgents = width }

// Extra reports a preserved unknown request field — the read half of SetExtra (a
// pre-request reaction checks for an existing response_format before setting one).
func (r *Request) Extra(key string) (json.RawMessage, bool) {
	v, ok := r.extras[key]
	return v, ok
}

// AppendToSystem appends text to the first system message (creating one if absent),
// but is a no-op if marker already occurs there — the idempotent inject the nudge
// reactions share. Reports whether it injected. The caller
// embeds marker within text so a second call with the same marker is a no-op.
func (r *Request) AppendToSystem(marker, text string) (injected bool) {
	if i := firstIndex(r.messages, RoleSystem); i >= 0 && strings.Contains(r.messages[i].Content, marker) {
		return false
	}
	r.appendOrCreateSystem(text)
	r.revision++
	return true
}

// NoteOnTail fences text onto the request's last message as an engine note on topic
// (Message.WithEngineNote) when that message is a tool result, and reports whether the note is
// on the tail. It is the engine's own placement for a per-request structural instruction that
// must sit where the model reads it — after the closing tool result of the Turn, not at the far
// end of the system prompt — and it stays role-safe: the note rides the tool message, and a
// wire that offers no tools degrades that message to user role whole, fence included, so no new
// message is inserted after a tool result. A tail that is not a tool result (a user message, or
// an assistant message on a faulted-then-retried shape) is left alone and false is returned, so
// the caller can fall back to AppendToSystem. Idempotent on topic: a tail already carrying a
// note on topic is not noted twice and the revision is not bumped, yet true is still returned —
// the note IS on the tail. A fresh note bumps the revision like every other mutation.
//
// The note rides the request alone, never the conversation it was built from, so it is recorded
// at MomentPreRequest as ReplaceNoteOnTail records its note: ContentBeforeRequestAdvice cuts at
// it, and a reader keying the tool result across Turns (the tool-loop breaker) never reads the
// delegation ledger or the wrap-up directive as part of the result. The bytes are WithEngineNote's.
func (r *Request) NoteOnTail(topic, text string) bool {
	n := len(r.messages)
	if n == 0 || r.messages[n-1].Role != RoleTool {
		return false
	}
	if r.messages[n-1].hasEngineNote(topic) {
		return true
	}
	r.messages[n-1] = r.messages[n-1].withRequestNote(topic, text, "")
	r.revision++
	return true
}

// ReplaceNoteOnTail places text as the request's ONE engine note on topic — any note on topic the
// request already carries, on whatever message, is removed first, so the newest call wins where
// NoteOnTail would keep the first — and places it by the role of the tail as it then stands:
//
//   - a tool-result tail takes the note fenced inside that tool message, ahead of the engine note
//     on aheadOf when one stands there (so a wrap-up directive stays last), else after everything
//     the message already holds;
//   - an assistant tail gets one new user message holding only the note, appended at the end, with
//     committedLen frozen at the length before that append as AdviseTail freezes it, so View()
//     never shows it;
//   - any other tail (a user message) gets that note-only user message where InjectContext puts
//     request-scoped text — immediately before the message that opens the current Exchange, or at
//     the end when there is none — with the same boundary maintenance.
//
// It is the placement for a note the request carries on its own behalf and REPLACES rather than
// accumulates, such as the reasoning a retry carries (internal/agent): a later retry of the same
// request carries the newer text and only it. The note is recorded at MomentPreRequest — the
// Moment whose working value is the request about to be sent — which is what tells it from an
// engine note committed with a message: ContentBeforeRequestAdvice cuts at it, so a reader keying
// a tool result across Turns never reads a request's own note as part of the result. It is
// request-scoped like every Request mutation: the conversation the request was built from is never
// touched. Each call bumps the revision once.
func (r *Request) ReplaceNoteOnTail(topic, text, aheadOf string) {
	r.dropRequestNote(topic)
	n := len(r.messages)
	switch {
	case n > 0 && r.messages[n-1].Role == RoleTool:
		r.messages[n-1] = r.messages[n-1].withRequestNote(topic, text, aheadOf)
	case n > 0 && r.messages[n-1].Role == RoleAssistant:
		if r.committedLen < 0 {
			r.committedLen = n
		}
		r.messages = append(r.messages, Message{Role: RoleUser}.withRequestNote(topic, text, ""))
	default:
		r.insertBeforeOpening(Message{Role: RoleUser}.withRequestNote(topic, text, ""))
	}
	r.revision++
}

// dropRequestNote removes every engine note on topic the request stamped on itself
// (ReplaceNoteOnTail, MoveNoteToRetryTail): the fence is cut out of the message that holds it, and a
// user message that existed only to hold the note is dropped whole, with the retry boundary kept on
// the same logical history. A user message holding more than the note — a retry's correction, or
// another request note — keeps the rest.
func (r *Request) dropRequestNote(topic string) {
	for i := len(r.messages) - 1; i >= 0; i-- {
		row := r.messages[i].requestNoteRow(topic)
		if row < 0 {
			continue
		}
		cut := r.messages[i].withoutTrailingFence(row)
		if r.messages[i].Role != RoleUser || cut.Content != "" {
			r.messages[i] = cut
			continue
		}
		r.messages = slices.Delete(r.messages, i, i+1)
		if r.committedLen >= 0 && i < r.committedLen {
			r.committedLen--
		}
	}
}

// requestNoteRow is the index of m's ledger row for a standing engine note on topic that a request
// stamped (ReplaceNoteOnTail records it at MomentPreRequest), or -1.
func (m Message) requestNoteRow(topic string) int {
	return slices.IndexFunc(m.Advice, func(row AdviceSpan) bool {
		return row.Topic == topic && row.Moment == MomentPreRequest && m.fenceStands(row)
	})
}

// withRequestNote returns a copy of m carrying text as an engine note on topic recorded at
// MomentPreRequest: fenced ahead of m's standing engine note on aheadOf when there is one, else
// after everything m holds (WithEngineNote's placement).
func (m Message) withRequestNote(topic, text, aheadOf string) Message {
	span := AdviceSpan{Origin: OriginEngine, Moment: MomentPreRequest, Topic: topic}
	fence := RenderEngineNote(topic, text)
	if aheadOf != "" {
		row := slices.IndexFunc(m.Advice, func(row AdviceSpan) bool {
			return row.Topic == aheadOf && m.fenceStands(row)
		})
		if row >= 0 {
			return m.withFenceBeforeRow(row, span, fence)
		}
	}
	span.Offset = len(m.Content)
	m.Content += fence
	m.Advice = append(append([]AdviceSpan(nil), m.Advice...), span)
	return m
}

// withoutTrailingFence returns a copy of m with the trailing fence its ledger row at index row
// records cut out: the fence runs from the row's offset to the next fence's, or to the end of the
// content, and every row past it moves back by the bytes removed. The fence's end is read off the
// ledger rather than searched for, so a note whose text spells a closing line cannot shorten the
// cut. The ledger is copied.
func (m Message) withoutTrailingFence(row int) Message {
	at, end := m.Advice[row].Offset, len(m.Content)
	for _, other := range m.Advice {
		if other.Offset > at && other.Offset < end {
			end = other.Offset
		}
	}
	removed := end - at

	ledger := make([]AdviceSpan, 0, len(m.Advice)-1)
	for i, other := range m.Advice {
		if i == row {
			continue
		}
		if other.Offset >= end {
			other.Offset -= removed
			if other.Leading {
				other.End -= removed
			}
		}
		ledger = append(ledger, other)
	}
	m.Content = m.Content[:at] + m.Content[end:]
	m.Advice = ledger
	return m
}

// AdviseTail fences text as advice (RenderAdvice) on the request's last message, placed
// role-safely by the tail's role — the request-tail advise slot for the pre-request and
// post-response Moments (ADR 0076 D6):
//
//   - a tool-result tail takes a trailing fence inside that tool message, ahead of any engine
//     note already on it, so a wrap-up directive stays last;
//   - a user tail takes a leading fence inside that user message, after any leading fences
//     already there (as session-started advice does);
//   - an assistant tail gets one new user message holding only the fence. committedLen is
//     frozen at the length before that append (as AppendSupersededAssistant freezes it), so
//     View() never shows the advice-only message and the post-response scanners keep the
//     Exchange and LastUser they read without it.
//
// The fence is never folded into the system message. The advice lives on the request copy
// alone: NewRequest copied the messages, and every placement copies the tail's ledger, so the
// conversation the request was built from is never touched and the next request built from it
// carries no fence. The span's Reaction, Origin, Moment and Turn name the fence; its Offset,
// End, Leading and Topic are the placement's to set. text is fenced verbatim, so a caller that
// wants it capped passes it through CapAdvice first.
//
// It reports whether the advice landed: an empty request, or a tail of any other role, is
// refused and leaves the request — and its revision — as it was. A landing bumps the revision
// like every other mutation.
func (r *Request) AdviseTail(span AdviceSpan, text string) bool {
	n := len(r.messages)
	if n == 0 {
		return false
	}
	span.Topic = ""
	switch tail := r.messages[n-1]; tail.Role {
	case RoleTool:
		span.Leading = false
		r.messages[n-1] = tail.withAdviceBeforeEngineNotes(span, text)
	case RoleUser:
		span.Leading = true
		r.messages[n-1] = tail.WithAdvice(span, text)
	case RoleAssistant:
		if r.committedLen < 0 {
			r.committedLen = n
		}
		span.Leading = true
		r.messages = append(r.messages, Message{Role: RoleUser}.WithAdvice(span, text))
	default:
		return false
	}
	r.revision++
	return true
}

// withAdviceBeforeEngineNotes is WithAdvice for a trailing span that must sit ahead of m's engine
// notes: the fence goes in where the first engine note's fence opens, and every row at or past
// that point moves with the bytes it fences. The span's row is inserted into the ledger ahead of
// that note's row, so the ledger stays in offset order and its first trailing row is still the
// earliest cut (ContentWithoutAdvice). A message with no engine note — or whose first engine
// note's fence no longer stands — takes a plain trailer (WithAdvice). The ledger is copied, as
// WithAdvice copies it.
func (m Message) withAdviceBeforeEngineNotes(span AdviceSpan, text string) Message {
	note := slices.IndexFunc(m.Advice, func(row AdviceSpan) bool { return row.Topic != "" })
	if note < 0 || !m.fenceStands(m.Advice[note]) {
		return m.WithAdvice(span, text)
	}
	return m.withFenceBeforeRow(note, span, RenderAdvice(span, text))
}

// withFenceBeforeRow returns a copy of m with fence — span's rendered trailing fence — inserted
// where the fence of its ledger row at index row opens: span's row goes into the ledger ahead of
// that row, so the ledger stays in offset order, and every row at or past the insertion point moves
// with the bytes it fences. The caller has checked that row's fence stands. The ledger is copied.
func (m Message) withFenceBeforeRow(row int, span AdviceSpan, fence string) Message {
	at := m.Advice[row].Offset
	span.Offset, span.End = at, 0

	ledger := make([]AdviceSpan, 0, len(m.Advice)+1)
	for i, other := range m.Advice {
		if i == row {
			ledger = append(ledger, span)
		}
		if other.Offset >= at {
			other.Offset += len(fence)
			if other.Leading {
				other.End += len(fence)
			}
		}
		ledger = append(ledger, other)
	}
	m.Content = m.Content[:at] + fence + m.Content[at:]
	m.Advice = ledger
	return m
}

// ContentBeforeRequestAdvice is m's Content up to the first fence the request placed on it alone
// — the request-tail advice fence Request.AdviseTail placed, or an engine note the request stamped
// on itself (Request.NoteOnTail, Request.ReplaceNoteOnTail, Request.InjectContextOnTail): the first trailing row at the pre-request or
// post-response Moment whose fence still stands — or the whole Content when no such fence stands.
// Everything else the content carries ahead of that fence (a post-tool-result trailer committed
// with the result) is kept. It is what a reader comparing a tool result across Turns keys on
// (internal/floor, computeToolResultKey): such a fence rides only the request's tail, never the
// committed copy of the same result, so keying on it would make one result read as two. An engine
// note recorded with no Moment (Message.WithEngineNote, a note committed with the message, such as
// a budget notice or a settled Exchange's cut) is not cut at: the committed copy carries it too.
func (m Message) ContentBeforeRequestAdvice() string {
	for _, row := range m.Advice {
		if row.Leading || !requestTailMoment(row.Moment) {
			continue
		}
		if m.fenceStands(row) {
			return m.Content[:row.Offset]
		}
	}
	return m.Content
}

// requestTailMoment reports whether advice at moment rides the request tail (Request.AdviseTail)
// rather than a committed message.
func requestTailMoment(moment Moment) bool {
	return moment == MomentPreRequest || moment == MomentPostResponse
}

// InjectContext inserts a user message at the role-safe position: appended to the
// system prompt if the conversation ends in a tool result (a user message after a
// tool result breaks strict chat templates); appended at the end if it ends in an
// assistant message (the retry-exchange shape — the correction answers the superseded
// assistant message it follows, R1); otherwise inserted before the message that OPENS
// the current Exchange. With no opening message present it appends at the end.
//
// The insert anchors on lastExchangeOpening (exchange.go), NOT on the last user message:
// an Interjection is a user message committed INSIDE the running Exchange, and inserting
// above it would make this request-scoped injection the newest non-interjected user
// message — the derived opening — collapsing the Exchange every reaction reads down to
// the interjection alone. Anchoring on the opening puts the injection exactly where it has
// always gone (immediately before the human's ask, hence ahead of any interjection) and
// moves no boundary.
func (r *Request) InjectContext(text string) {
	r.revision++
	if n := len(r.messages); n > 0 && r.messages[n-1].Role == RoleTool {
		r.appendOrCreateSystem(text)
		return
	}
	msg := Message{Role: RoleUser, Content: text}
	if n := len(r.messages); n > 0 && r.messages[n-1].Role == RoleAssistant {
		r.messages = append(r.messages, msg)
		return
	}
	r.insertBeforeOpening(msg)
}

// CorrectionNoteTopic is the engine-note topic request-scoped text rides a tool-result tail under
// when InjectContextOnTail places it there rather than in the system message.
const CorrectionNoteTopic = "correction"

// InjectContextOnTail is InjectContext for a request that must keep its system message
// byte-identical: on a tool-result tail the text rides that tool message as an engine note on
// CorrectionNoteTopic, never folded into the system message, and every other tail takes
// InjectContext's placement unchanged (a user message after an assistant tail, before the
// Exchange's opening ask on a user tail).
//
// A tail that is a user message past the frozen retry boundary holding a request-stamped engine note
// (a note-only message ReplaceNoteOnTail appended after an assistant tail, such as the task list, or
// a retry's correction a note was moved into — MoveNoteToRetryTail) takes the text inside that
// message, as plain text ahead of its first such note, so the request carries one user message
// holding the correction and the note rather than a second request-scoped message elsewhere.
//
// On a tool tail the note is fenced ahead of the tail's standing engine note on aheadOf when one
// stands there (so a wrap-up directive stays last), else after everything the message holds. It is not idempotent on
// topic: two corrections in one request both land, in call order. It is recorded at
// MomentPreRequest, as ReplaceNoteOnTail records its note, so ContentBeforeRequestAdvice cuts at it
// and a reader keying the tool result across Turns never reads the correction as part of the
// result. It is request-scoped like InjectContext, and bumps the revision once.
func (r *Request) InjectContextOnTail(text, aheadOf string) {
	n := len(r.messages)
	if r.retryTail() {
		if row := r.messages[n-1].firstRequestNoteRow(); row >= 0 {
			r.messages[n-1] = r.messages[n-1].withTextBeforeRow(row, text)
			r.revision++
			return
		}
	}
	if n == 0 || r.messages[n-1].Role != RoleTool {
		r.InjectContext(text)
		return
	}
	r.messages[n-1] = r.messages[n-1].withRequestNote(CorrectionNoteTopic, text, aheadOf)
	r.revision++
}

// MoveNoteToRetryTail moves the request's engine note on topic into the user message that ends the
// retry exchange, when the request has one: a user message past the frozen retry boundary — the
// correction InjectContext appended after a superseded assistant message, or a note-only message
// ReplaceNoteOnTail appended there. The note is cut from wherever the request stamped it (dropped
// whole from a user message it alone filled) and rendered from text after everything the tail
// message holds, recorded at MomentPreRequest as ReplaceNoteOnTail records it. It is the placement
// for a note the request carries on every attempt, such as the task list (internal/agent): a retry
// that appends a superseded assistant message and its correction keeps that note where the model
// reads last — one request-scoped user message holding the correction and the note — rather than
// behind the superseded reply.
//
// It reports whether the note rides the tail message. It does nothing and reports false when the
// request carries no note on topic (nothing to move) or its tail is not such a message; a tail
// already holding the note is left as it is and reports true. A move bumps the revision once.
func (r *Request) MoveNoteToRetryTail(topic, text string) bool {
	if !r.retryTail() || !slices.ContainsFunc(r.messages, func(m Message) bool { return m.requestNoteRow(topic) >= 0 }) {
		return false
	}
	if r.messages[len(r.messages)-1].requestNoteRow(topic) >= 0 {
		return true
	}
	r.dropRequestNote(topic)
	n := len(r.messages)
	r.messages[n-1] = r.messages[n-1].withRequestNote(topic, text, "")
	r.revision++
	return true
}

// retryTail reports whether the request ends in a user message past its frozen retry boundary
// (committedLen): a message the request appended after an assistant message on its own behalf — a
// retry's correction or a note-only message — and never part of the history View() shows.
func (r *Request) retryTail() bool {
	n := len(r.messages)
	return r.committedLen >= 0 && n > r.committedLen && r.messages[n-1].Role == RoleUser
}

// firstRequestNoteRow is the index of m's first ledger row for an engine note a request stamped on
// itself (recorded at MomentPreRequest) whose fence still stands, or -1.
func (m Message) firstRequestNoteRow() int {
	return slices.IndexFunc(m.Advice, func(row AdviceSpan) bool {
		return row.Topic != "" && row.Moment == MomentPreRequest && m.fenceStands(row)
	})
}

// withTextBeforeRow returns a copy of m with text inserted where the fence of its ledger row at
// index row opens — parted from content ahead of it by a blank line, so a second correction reads
// as its own paragraph — and every row at or past that point moved with the bytes it fences. The
// caller has checked that row's fence stands. The ledger is copied.
func (m Message) withTextBeforeRow(row int, text string) Message {
	at := m.Advice[row].Offset
	if at > 0 {
		text = fenceSeparator + text
	}
	ledger := make([]AdviceSpan, len(m.Advice))
	for i, other := range m.Advice {
		if other.Offset >= at {
			other.Offset += len(text)
			if other.Leading {
				other.End += len(text)
			}
		}
		ledger[i] = other
	}
	m.Content = m.Content[:at] + text + m.Content[at:]
	m.Advice = ledger
	return m
}

// insertBeforeOpening inserts msg immediately before the message that opens the current Exchange
// (lastExchangeOpening), or appends it when there is none — the request-scoped user-text slot
// InjectContext and ReplaceNoteOnTail share — and keeps the retry boundary on the same logical
// history.
func (r *Request) insertBeforeOpening(msg Message) {
	idx := lastExchangeOpening(messageSlice(r.messages))
	if idx < 0 {
		r.messages = append(r.messages, msg)
		return
	}
	r.messages = insertMessage(r.messages, idx, msg)
	// Boundary maintenance (F2): committedLen tracks the same logical message across
	// request-scoped structural mutations. An insert BELOW the frozen boundary shifts every
	// committed message right by one, so the boundary advances to keep View() pinned to the
	// same committed history — without it the correction of a retry whose superseded reply had
	// no text lands below the boundary and evicts the real user ask from the post-response
	// scanners' View().
	if r.committedLen >= 0 && idx < r.committedLen {
		r.committedLen++
	}
}

// AppendSupersededAssistant appends a superseded assistant message — its text only — to the end
// of the request: the loop's retry-exchange seam (engine seam, R1), NOT a reaction-mutation
// primitive. On a retry correction the loop appends the text of the response it is retrying, then
// the correction, so the re-streamed request carries the exchange the sim's retry builders carried.
// The superseded reply's tool calls never ride it: they were never run, so no tool result answers
// them, and a strict Chat Completions or Messages provider rejects a request holding an assistant
// tool call with no following tool result (HTTP 400). The append is request-scoped — it is never
// committed to history. A superseded response with no text (empty, or tool calls alone) appends
// nothing, and the caller places the correction on the tail as it stands.
//
// The FIRST call freezes committedLen at the current length (item 10, sim parity): this
// superseded attempt, its correction, and every later accumulated retry are request-scoped
// and stay out of the post-response scanners' View(). It is frozen once — not advanced per
// retry — because the sim's detectors ran against the ORIGINAL committed request on every
// retry iteration, so the scanner view stays pinned to the pre-retry length throughout. The
// freeze precedes the no-text short-circuit, so a textless superseded reply + a correction is
// bounded too.
func (r *Request) AppendSupersededAssistant(text string) {
	if r.committedLen < 0 {
		r.committedLen = len(r.messages)
	}
	if text == "" {
		return
	}
	r.messages = append(r.messages, Message{Role: RoleAssistant, Content: text})
}

// SetMessageContent edits one message's content in place by index — tool-result
// capping and history-collapse of older messages. An out-of-range index is a no-op.
//
// Rewriting the content invalidates any advice spans the message carried, so a ledger whose
// fence the new content no longer opens at its offset is dropped — the same guard
// Conversation.SetMessageContent carries, kept identical so the two edit seams cannot drift.
func (r *Request) SetMessageContent(index int, content string) {
	if index < 0 || index >= len(r.messages) {
		return
	}
	r.messages[index].Content = content
	r.messages[index].dropStaleAdvice()
	r.revision++
}

// SetTools replaces and reorders the tool menu (a shape-view reaction). The slice
// is copied so the caller cannot mutate the menu after the call.
func (r *Request) SetTools(tools []ToolDef) {
	r.tools = append([]ToolDef(nil), tools...)
	r.revision++
}

// SetExtra sets an unknown request field, allocating the carrier if needed (e.g. a
// pre-request reaction setting a provider-specific response_format).
func (r *Request) SetExtra(key string, v json.RawMessage) {
	if r.extras == nil {
		r.extras = make(map[string]json.RawMessage)
	}
	r.extras[key] = v
	r.revision++
}

// SetSampling merges sampling overrides field-wise: a non-nil field overwrites the
// current value, a nil field leaves it untouched — the contract SamplingParams states.
// The merge is what makes a partial set safe: the loop stamps the reply ceiling before
// any hook runs (ADR 0046, loop.go), and the summarizer sets both fields
// (agent/compact.go), so a hook setting only Temperature must not nil the cap. There is
// no clearing surface — a hook cannot reset a field back to nil.
func (r *Request) SetSampling(p SamplingParams) {
	if p.Temperature != nil {
		r.sampling.Temperature = p.Temperature
	}
	if p.MaxTokens != nil {
		r.sampling.MaxTokens = p.MaxTokens
	}
	r.revision++
}

// MergeSystem folds text into the system channel of msgs the one way llama.cpp chat templates
// reliably render — ONE merged system message: appended (after a blank line) to the first system
// message when there is one, else prepended as a new sole system message at position 0. It is
// pure: msgs is never written to, the result is a fresh slice, and only that slice's length tells a
// caller which branch ran. Both injection seams route through it — the Request's own mutators here
// (appendOrCreateSystem) and the wire projection's tool-block merge (internal/agent) — so the merge
// shape is spelled once.
func MergeSystem(msgs []Message, text string) []Message {
	if i := firstIndex(msgs, RoleSystem); i >= 0 {
		out := append([]Message(nil), msgs...)
		if out[i].Content == "" {
			out[i].Content = text
		} else {
			out[i].Content += "\n\n" + text
		}
		return out
	}
	return append([]Message{{Role: RoleSystem, Content: text}}, msgs...)
}

// appendOrCreateSystem appends text to the first system message, creating one at the
// front of the conversation if none exists (MergeSystem), and maintains the retry boundary
// when the second branch ran.
func (r *Request) appendOrCreateSystem(text string) {
	before := len(r.messages)
	r.messages = MergeSystem(r.messages, text)
	if len(r.messages) == before {
		return
	}
	// Boundary maintenance (F2): committedLen tracks the same logical message across
	// request-scoped structural mutations. A prepended system message shifts every committed
	// message right by one, so the boundary advances to keep View() pinned to the same
	// committed history — without it a retry of a wholly empty reply that prepends its
	// correction (the ends-in-tool-result shape) shifts every index while the frozen boundary evicts the
	// newest tool result from the post-response scanners' View(). The append-to-existing-system
	// branch above changes no indices, so it needs no adjustment (its content-visibility
	// residual is the accepted F2 residual).
	if r.committedLen >= 0 {
		r.committedLen++
	}
}

// SamplingParams are the optional sampling overrides a pre-request hook may set; a
// nil field leaves the loop's value untouched.
type SamplingParams struct {
	Temperature *float64
	MaxTokens   *int
}
