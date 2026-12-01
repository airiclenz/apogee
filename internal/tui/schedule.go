package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/schedule"
)

// ----------------------------------------------------------------------------
// /schedule and /schedule-stop — the standing-instruction surface (ADR 0033)
// ----------------------------------------------------------------------------
//
// The TUI's half of the scheduler, and it is deliberately the smaller half: this file DISPLAYS
// Schedules and COLLECTS the three answers a new one needs (prompt, cycle, mode), while every
// when-and-how decision — the cycle floor, the mode validation, the overlap policy, the naming of
// an unnamed Schedule, the Gate the tick waits on — belongs to internal/schedule behind the
// [Scheduler] seam. That split is what keeps the library sufficient for a Driver that has no
// terminal at all (ADR 0031), so nothing here re-checks a rule the library owns: the surface asks,
// and words the answer it gets back.
//
// The verbs are both live while a worker works (commandSpecs). Creating or stopping a Schedule
// touches no engine and opens no Exchange — a Firing is a separate headless run over a fresh Agent
// — so there is no boundary to wait for, and the contention that WOULD matter (a tick landing
// mid-Exchange) is the host Gate's business rather than this table's.
//
// Nothing here announces its own success. A created or stopped Schedule is confirmed by the
// scheduler's own Event arriving as a [scheduleEventMsg] (scheduleEventNote), so the narration of a
// Schedule's whole life — created, fired, completed, skipped, stopped, failed — reads as one voice
// instead of two that can drift. What this side words is only what the library refused, and what it
// cannot do at all.

// scheduleUsage is the one-line grammar every /schedule refusal carries — the confineUsage posture,
// so a mistyped line teaches the three working forms instead of vanishing.
const scheduleUsage = "usage: /schedule [<cycle> [auto]] <prompt> — bare lists what is live"

// noSchedulerNote is what both verbs earn on a build that wired no scheduler. It is a note and not
// an error (the nil-seam posture [Options.GenerateTitle] set): an unwired capability is a fact about
// this build, not a mistake the human made.
const noSchedulerNote = "scheduling is unavailable — this build wired no scheduler"

// autoToken is the literal word that selects auto mode in the argument form. It is a WORD rather
// than a flag because the prompt follows it: "--auto" would invite "--plan", and the mode a
// Schedule runs in is a choice with exactly two answers, one of which is the default.
const autoToken = "auto"

// scheduleCycles are the cycle picker's presets, shortest first. They are a TASTE — the argument
// form takes any Go duration the library's floor accepts — chosen so the list spans a working day
// without becoming a scroll: a minute for something being watched, four hours for something being
// kept an eye on.
var scheduleCycles = []time.Duration{
	time.Minute,
	5 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	time.Hour,
	4 * time.Hour,
}

// scheduleModes are the two modes a Schedule may run in, least privilege first (ADR 0033,
// decision 2). Ask-Before and Allow-Edits are absent by construction: both exist to consult a
// human, and a Firing has none — its Approver denies rather than parks, so a Schedule in either of
// them would be a Schedule whose every gated action fails.
var scheduleModes = []domain.Mode{domain.ModePlan, domain.ModeAuto}

// unavailableRowCell marks the auto row the Auto-eligibility ladder has closed on this host — the
// currentRowCell posture (a plain-text cell of its own, because the popup module styles rows whole
// and aligns them by column). The row stays OFFERED rather than hidden: "auto is not available
// here" is a fact worth reading, and a menu that silently loses a row teaches nothing.
const unavailableRowCell = "· unavailable"

// scheduleDraft is the half-built Schedule the two /schedule popups carry between them: the prompt
// the human already typed and the cycle the first popup took. Plain values, so the overlay state it
// lives in stays copyable with the Model (ADR 0011).
type scheduleDraft struct {
	prompt string
	cycle  time.Duration
}

// ----------------------------------------------------------------------------
// The verbs
// ----------------------------------------------------------------------------

// runSchedule drives /schedule in its three forms, told apart by the line's first token:
//
//   - nothing at all → the status surface, one note listing what is live;
//   - a Go duration ("15m") → a direct create, with an optional "auto" token before the prompt;
//   - anything else → the popup path, where the cycle and the mode are picked in that order.
//
// It reads the line's RAW tail rather than its tokens (parsedInput.rest): the prompt is text a human
// wrote and a Firing submits verbatim, so re-joining split tokens would silently re-space it.
//
// A first token that LOOKS like a cycle attempt and is not one is refused instead of being taken for
// prose. "/schedule 5x tidy the logs" is a typo with an obvious fix, and quietly opening a cycle
// picker over the prompt "5x tidy the logs" would answer a question the human did not ask.
func (m Model) runSchedule(line string) (tea.Model, tea.Cmd) {
	if m.opts.Schedules == nil {
		return m.pickerNote(noSchedulerNote)
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return m.pickerNote(scheduleStatusNote(m.liveSchedules()))
	}

	first, tail := cutToken(line)
	if cycle, err := time.ParseDuration(first); err == nil {
		return m.createFromArgs(cycle, tail)
	}
	if looksLikeCycle(first) {
		return m.pickerNote(fmt.Sprintf(
			"%q is not a cycle — write it as a Go duration (30s, 15m, 2h). %s", first, scheduleUsage))
	}
	// The prompt-only form: the whole line is the instruction, and the two popups collect the rest.
	m.picker = picker{open: true, kind: pickerCycle, draft: scheduleDraft{prompt: line}}
	return m, nil
}

// createFromArgs completes the argument form once its cycle has parsed: an optional literal "auto"
// selects the mode, and everything after it is the prompt. Auto is gated here exactly as the picker
// row is gated, from the one value that carries both the verdict and its reason
// ([Options.ScheduleAutoBlocked]) — the arg form and the popup cannot disagree about a host.
func (m Model) createFromArgs(cycle time.Duration, tail string) (tea.Model, tea.Cmd) {
	mode, prompt := domain.ModePlan, tail
	if word, rest := cutToken(tail); word == autoToken {
		if m.opts.ScheduleAutoBlocked != "" {
			return m.pickerNote(autoBlockedNote(m.opts.ScheduleAutoBlocked))
		}
		mode, prompt = domain.ModeAuto, rest
	}
	return m.createSchedule(schedule.Spec{Cycle: cycle, Mode: mode, Prompt: prompt})
}

// createSchedule is the accept path both forms share — the argument line and the second popup. It
// closes the overlay (harmless for the argument form, which never opened one) and hands the Spec to
// the library, which owns every rule that can refuse it.
//
// Success says nothing: the scheduler's own EventCreated is the confirmation, and it arrives with
// the cycle, the mode and the next fire time this side would otherwise have to restate.
func (m Model) createSchedule(spec schedule.Spec) (tea.Model, tea.Cmd) {
	m.picker = picker{}
	if _, err := m.opts.Schedules.Add(spec); err != nil {
		return m.pickerNote(scheduleAddNote(err))
	}
	return m, nil
}

// runScheduleStop drives /schedule-stop. It takes no argument because the choice is a live
// Schedule rather than a name the human is expected to have kept: with exactly one running there is
// nothing to choose and it stops, with none there is nothing to stop and it says so, and with
// several the picker asks which.
func (m Model) runScheduleStop() (tea.Model, tea.Cmd) {
	if m.opts.Schedules == nil {
		return m.pickerNote(noSchedulerNote)
	}
	live := m.liveSchedules()
	switch len(live) {
	case 0:
		return m.pickerNote("no schedules are running — nothing to stop")
	case 1:
		return m.stopSchedule(live[0])
	}
	m.picker = picker{open: true, kind: pickerScheduleStop}
	return m, nil
}

// stopSchedule takes one Schedule off the clock, from the single-schedule shortcut and from the
// picker's accept alike. Like createSchedule it stays silent on success — EventStopped is the
// answer — and words only the failure, which at this point can only be a Schedule that stopped
// itself between the list and the keypress.
func (m Model) stopSchedule(st schedule.Status) (tea.Model, tea.Cmd) {
	m.picker = picker{}
	if err := m.opts.Schedules.Stop(st.ID); err != nil {
		return m.pickerNote("could not stop " + st.Name + ": " + err.Error())
	}
	return m, nil
}

// acceptScheduleStop takes the stop picker's highlighted row, named by its index into the LIVE set
// rather than by its position among the painted rows — the caller resolves the highlight through the
// filtered view first (acceptPicker), so a filter cannot make ⏎ stop a Schedule the pane never
// showed. It RE-READS the live set instead of trusting the index the clamp was computed against:
// unlike every other offering the overlay lists, these rows come from a seam another goroutine owns,
// so the two reads of one keypress can honestly differ. A row that is no longer there is answered
// rather than indexed — the Schedule the human aimed at has already ended, which is what they were
// asking for.
func (m Model) acceptScheduleStop(offered int) (tea.Model, tea.Cmd) {
	live := m.liveSchedules()
	if offered < 0 || offered >= len(live) {
		m.picker = picker{}
		return m.pickerNote("that schedule is no longer running")
	}
	return m.stopSchedule(live[offered])
}

// acceptCycle takes the cycle picker's row and asks the second question in the same overlay: the
// draft grows a cycle, the kind moves on, and the highlight returns to the first row (plan — the
// least-privilege default, which is also the answer for a human who just presses ⏎ twice).
//
// The FILTER goes with them, and for the same reason the highlight does: it was typed against the
// CYCLES, and "4h" carried into a list of modes would open the second question over zero rows — a
// pane that looks broken and answers nothing. This is the overlay's one PARTIAL reset (every other
// close and accept zeroes the whole struct, which is what clears the filter there), so it is also
// the one place a new field of the overlay's state can be forgotten.
func (m Model) acceptCycle(cycle time.Duration) (tea.Model, tea.Cmd) {
	m.picker.kind, m.picker.selected, m.picker.filter = pickerScheduleMode, 0, copyOnWriteField{}
	m.picker.draft.cycle = cycle
	return m, nil
}

// acceptScheduleMode takes the mode picker's row and creates the Schedule the draft describes.
//
// The auto row is offered even where it is unavailable, so taking it must answer rather than act:
// the reason goes into the transcript and the pane STAYS OPEN, which lets the human pick plan
// without retyping the prompt they had already typed once.
func (m Model) acceptScheduleMode(mode domain.Mode) (tea.Model, tea.Cmd) {
	if mode == domain.ModeAuto && m.opts.ScheduleAutoBlocked != "" {
		m.transcript.addNote(autoBlockedNote(m.opts.ScheduleAutoBlocked))
		return m, nil
	}
	draft := m.picker.draft
	return m.createSchedule(schedule.Spec{Cycle: draft.cycle, Mode: mode, Prompt: draft.prompt})
}

// liveSchedules is what the status note, the stop picker's rows and its accept all read — one
// answer to "what is live right now", asked fresh each time rather than captured, so a pane open
// across a Firing shows what the scheduler holds at that frame. An unwired seam knows nothing,
// which every caller renders as "none".
func (m Model) liveSchedules() []schedule.Status {
	if m.opts.Schedules == nil {
		return nil
	}
	return m.opts.Schedules.List()
}

// ----------------------------------------------------------------------------
// The activity report (the host Gate's half)
// ----------------------------------------------------------------------------

// reportActivity publishes next's activity through [Options.ReportActivity] when it has MOVED since
// the last report, and returns the model carrying the new high-water mark. [Model.Update] defers it,
// so every fold in the program passes through here exactly once and no transition can be forgotten.
//
// It takes and returns a tea.Model because that is what a deferred rewrite of Update's return value
// can see. Anything that is not a Model is handed straight back untouched — an impossible case
// today (every arm returns a Model), and the safe answer if that ever stops being true.
func reportActivity(next tea.Model) tea.Model {
	m, ok := next.(Model)
	if !ok {
		return next
	}
	busy := !m.quiescent()
	if busy == m.activityBusy {
		return next
	}
	m.activityBusy = busy
	if m.opts.ReportActivity != nil {
		m.opts.ReportActivity(busy)
	}
	return m
}

// quiescent reports whether nothing this session owns is in flight: no worker drives the engine
// (m.busy covers a running Exchange and both blocked rendezvous), no launcher verb owns the server,
// and no row the human typed — an interjection or a queued command — is still waiting to go out.
//
// The four terms are the four ways a Firing could collide with the human's own work. The first is
// the Exchange, and it is deliberately the WHOLE Exchange rather than a Turn boundary (ADR 0025).
// The second is the actuation latch: a profile load restarts the very server a Firing would dial,
// and the hold set already groups it with the worker wherever it asks "is the engine mine right
// now" (holdsOwningEngine). The third is the interjection queue: rows held over from a stop or a fault are a
// message the next ⏎ sends, so the session is between two halves of one thought rather than done.
// The fourth is the command queue: a /command typed while a worker worked runs at the next idle
// (runDeferredCommands), and one held over into stateErrored runs at the ⏎ that dismisses the
// failure — so a queued /clear is about to reset the very session a Firing would drive.
//
// It is the hold set's quiescent question ([engineHolds.quiescent]), and it deliberately ignores
// two holds the other gates read: a /bg launch in flight and a /sessions load. A Firing builds its
// own Agent and its own session record (ADR 0033 decision 5), so neither reading this session's
// Agent off the loop nor restoring it is something a Firing could collide with.
//
// stateErrored with nothing queued IS quiescent: the worker has unwound and the engine is idle, and
// a human reading a failure is not a reason to hold a standing instruction back.
//
// While watching, the session view in place is the WATCHED run's — its m.state mirrors that run, and
// its queues are empty — so the question is asked of the whole parked view instead: a watched run
// going busy must not defer this session's own Firings, and a held message or a queued command of
// the parked session still holds a due one back. Only this question reads the parked view — every
// other reader of m.state (autocomplete, esc-stop, the watch's own folds) keeps the mirrored one.
// m is a value, so the swap is local.
func (m Model) quiescent() bool {
	if m.watch.isActive {
		m.sessionView = m.watch.parked
	}
	return m.engineHolds().quiescent()
}

// ----------------------------------------------------------------------------
// The event fold
// ----------------------------------------------------------------------------

// foldScheduleEvent records one thing that happened to a Schedule in the scrollback. A FIRING gets
// a block: EventFired appends it and EventCompleted / EventFailed enrich that same block in place —
// addToolResult's pairing pattern under an entry kind of its own — so one run reads as one thing
// that grew an answer, at the position it was announced (ADR 0025). Every other Event stays the
// one-line note it always was: created, skipped and stopped are lifecycle facts with no body, and a
// block around them would be an empty drawer.
//
// A completed or failed Event with NO open block falls back to its note. That is not a defensive
// afterthought: a Gate refusal fails a Firing that never started, so nothing was ever announced for
// it to enrich, and the failure still has to be said.
//
// It moves nothing else: a Firing is a separate run with its own session record, so its narration is
// scrollback here and never state.
//
// Both shapes are PERSISTED (addNote / addFiring, not addEphemeralNote): each records something that
// actually happened in this session's lifetime — the ADR 0022 addendum's test — unlike the
// re-derived chrome a resume rebuilds for itself.
func (m Model) foldScheduleEvent(ev schedule.Event) Model {
	switch ev.Kind {
	case schedule.EventFired:
		m.transcript.addFiring(ev)
		return m
	case schedule.EventCompleted, schedule.EventFailed:
		if m.transcript.enrichFiring(ev) {
			return m
		}
	}
	m.transcript.addNote(m.scheduleEventNote(ev))
	return m
}

// scheduleEventNote words one Event as a one-line note. The Event carries identity and outcome only,
// so the created line reads the rest off the live listing — the Schedule is on the clock by the time
// its EventCreated is folded, and stating the cycle, the mode and the next fire is what makes the
// confirmation worth reading. A Schedule that is somehow gone by then still gets its line, shorter.
//
// EventFired has no arm here: a Firing that starts is always announced as a block (foldScheduleEvent),
// so the only wording it needs is the block's own. Completed and failed keep theirs for the
// no-open-block fallback.
func (m Model) scheduleEventNote(ev schedule.Event) string {
	head := "schedule " + ev.ScheduleName + " — "
	switch ev.Kind {
	case schedule.EventCreated:
		if st, ok := m.scheduleByID(ev.ScheduleID); ok {
			return head + strings.Join([]string{
				"every " + formatCycle(st.Cycle), modeLabel(st.Mode), "next " + clockOf(st.NextFire),
			}, " · ")
		}
		return head + "created"
	case schedule.EventCompleted:
		if ev.Outcome.Title != "" {
			return head + "finished: " + ev.Outcome.Title
		}
		return head + "finished"
	case schedule.EventSkipped:
		return head + "tick skipped — the previous run is still going"
	case schedule.EventStopped:
		return head + "stopped"
	case schedule.EventFailed:
		return head + "failed: " + scheduleErrText(ev.Err)
	}
	return head + string(ev.Kind)
}

// scheduleByID finds one live Schedule's Status. It is the created note's lookup and nothing else's:
// every other Event says all it needs to say on its own.
func (m Model) scheduleByID(id string) (schedule.Status, bool) {
	for _, st := range m.liveSchedules() {
		if st.ID == id {
			return st, true
		}
	}
	return schedule.Status{}, false
}

// scheduleErrText is the sentence a failure carries. A nil error cannot reach a failed Event from
// the library, but a note reading "failed: " with nothing after it would be worse than the guess.
func scheduleErrText(err error) string {
	if err == nil {
		return "no reason given"
	}
	return err.Error()
}

// ----------------------------------------------------------------------------
// The firing block
// ----------------------------------------------------------------------------
//
// One Firing, one block, with the tool block's shape and none of its meaning: the answer the run
// produced is the payoff, and the prompt, the stats and the record it left behind hang beneath it
// for whoever wants them. The kind is its own (entrySchedule) rather than entryToolCall precisely
// because the shape is shared — a Firing is a separate headless run, not this session's tool call,
// so the live status line, the tool-call grouping and the sub-agent span must go on keying on the
// tool kind alone (ADR 0033).
//
// Everything below is PURE apart from the two transcript methods: the wording is table-testable
// without a Model, as the notes above it are.

// scheduleBlockLabel titles the firing block's header line, where a tool block carries its friendly
// tool label. It names the standing instruction rather than the run, because the Schedule's own name
// leads the branch beneath it.
const scheduleBlockLabel = "Schedule"

// scheduleRunningSummary is what the block's summary slot holds between the Firing's start and its
// return. It is STATIC by design (no spinner, no blinking star): the spinner belongs to the worker
// driving this session's Exchange, and the session is idle while a Firing runs — a block that
// animated would claim work is happening here.
const scheduleRunningSummary = "firing now"

// scheduleNoAnswerSummary is the summary a Firing that produced no answer earns — a run cancelled
// mid-tool, or one that only acted. It is the block's own words, so the slot never goes silently
// empty on a run that did finish.
const scheduleNoAnswerSummary = "finished — no answer"

// scheduleInterruptedSummary is what a block that was still open when the session was recorded comes
// back as on resume (transcriptbridge.go). A Firing dies with the TUI that scheduled it (ADR 0033),
// so a replayed block still holding the running marker would claim a run is in flight that ended the
// moment the program did — the record says how far it got, and this says it never got further.
const scheduleInterruptedSummary = "never finished — schedules die with the TUI"

// schedulePromptLead marks where the prompt starts in the block's body. The body is two quoted
// voices in a row once the answer lands ahead of it (the model's, then the human's), and this is the
// one word that tells them apart once the block is OPEN — a collapsed block paints no body line at
// all. It rides the prompt's FIRST line rather than taking a line of its own so it costs the body
// nothing: a lead on a line of its own would be one more retained line for the collapsed paint's
// "+N more lines" to count, spending the count on a word that says nothing about the run.
const schedulePromptLead = "prompt: "

// scheduleFaultedCell is the stats cell a Firing whose final Turn the engine abandoned earns
// (schedule.Outcome.Faulted). It is the one word that tells a run's last words from its answer, and
// it rides the stats line because that line is what a Firing always costs — the summary slot above
// it belongs to whatever the run did say.
const scheduleFaultedCell = "faulted"

// scheduleFaultLead opens the body line naming WHY that final Turn was abandoned. It reads as a
// sentence on its own so a fault that surfaced no cause still says what happened.
const scheduleFaultLead = "final turn abandoned"

// scheduleChangedLead opens the body line that heads what an Auto Firing CHANGED on disk, before
// the count and the one-path-per-line list beneath it. "changed", not "wrote", because the list is
// exactly schedule.Outcome.Wrote — the write funnel journals a deletion's target and a move's
// source as well as a creation — so a "wrote" header over a removed path would be a lie (the
// unattended Drivers' writtenFilesLines makes the same call).
const scheduleChangedLead = "changed"

// scheduleChangedIndent sets each changed path in from the header above it, so the list reads as
// the header's own and a path is never mistaken for a body line the block worded itself.
const scheduleChangedIndent = "  "

// scheduleUndoLead opens the body line offering the revert those changes can still have — the
// exact `apogee undo <record-id>` the runner composed (schedule.Outcome.UndoCommand). The same
// words the unattended Drivers print (undoVerbLine), so every Driver offers one spelling of the
// verb.
const scheduleUndoLead = "undo with: "

// addFiring appends the block one starting Firing gets, carrying the ScheduleID as its pairing key
// (entry.callID) and the prompt as its body. It is left `!done`: the block is open until the
// Firing's completed or failed Event enriches it, which is what enrichFiring scans for.
func (t *transcript) addFiring(ev schedule.Event) {
	t.commit(entry{
		kind:   entrySchedule,
		callID: ev.ScheduleID,
		tool:   presentFiring(ev),
	})
}

// enrichFiring folds a returned Firing into its own block and reports whether it found one. It scans
// from the tail for the open (`!done`) firing block with that ScheduleID — a Schedule fires serially
// (ADR 0033), so at most one of its blocks is ever open — and enriches it IN PLACE, leaving it where
// EventFired put it: the block is a record of when the Firing ran, not of when it finished
// (ADR 0025). It is addToolResult's rule with the Schedule's id for a call id.
//
// false is the caller's cue to fall back to a note (foldScheduleEvent): a Firing the Gate refused
// never announced itself, so there is no block, and there is nothing here to invent one from.
func (t *transcript) enrichFiring(ev schedule.Event) bool {
	for i := len(t.entries) - 1; i >= 0; i-- {
		e := &t.entries[i]
		if e.kind == entrySchedule && !e.done && e.callID == ev.ScheduleID {
			e.tool.enrichWithFiring(ev)
			e.done = true
			t.touch()
			return true
		}
	}
	return false
}

// closeInterruptedFiring closes a firing block that was still open when its session was written to
// disk — the decode-side counterpart of enrichFiring, and the only other thing that ends a block. It
// is a REPLACEMENT rather than an enrichment: there is no outcome to fold in, because the Firing went
// down with its Driver (ADR 0033) and no Event for it will ever arrive, so the summary the running
// marker held becomes the block's own account of that (scheduleInterruptedSummary) and the body keeps
// the prompt it was announced with.
func closeInterruptedFiring(e *entry) {
	e.done = true
	e.tool.Summary = namedSummary(detailLine{Text: scheduleInterruptedSummary})
}

// presentFiring builds the view a starting Firing is announced with — presentToolCall's job for a
// Firing: the Schedule's name leads the branch, the static running marker fills the row's outcome
// slot at its right edge, and the prompt is the body. It leaves through finishDisplay exactly as a
// tool call does, so the name and the prompt are escape-stripped before they reach the terminal
// (a Schedule is named from a prompt a human typed, and the prompt is that text itself).
//
// The workspace root is deliberately NOT threaded through it: nothing here names a path the way a
// tool call's target does — the target is a Schedule's name and the body is quoted text — so there
// is no spelling to shorten, and finishDisplay's shortening half runs against the zero root.
func presentFiring(ev schedule.Event) toolView {
	tv := toolView{
		Label:   scheduleBlockLabel,
		Target:  ev.ScheduleName,
		Summary: namedSummary(detailLine{Text: scheduleRunningSummary}),
		Details: newToolBody(promptDetails(ev.Prompt)),
	}
	tv.finishDisplay(workspaceRoot{})
	return tv
}

// enrichWithFiring folds the Firing's outcome into the view — enrichWithResult's job for a Firing,
// and the same deferred sanitize seam, because everything it lands is the model's own text or an
// error quoting it.
//
// The answer takes the summary slot when it fits on one line and leads the body when it does not
// (firingAnswer). Which half it lands in is what a collapsed block can show of it: a one-line answer
// fills the branch row's outcome slot and is read without a click, while a longer one sits
// wholly behind the "+N more lines" marker until the block is opened. Everything the block already
// held — the prompt — keeps its place beneath, and the facts a human judges a Firing by close it:
// what it cost, why its final Turn was abandoned when one was, what it changed on disk and how to
// put that back, and where the record is.
//
// A failure words the summary itself and shows no answer: the error is what happened, and a partial
// answer under an "error:" line would read as a result. The stats, what the run could not read of
// the workspace's context files, what it changed, and any salvaged record pointer still land,
// because a failed Firing that got half way is exactly the one worth opening — and the one whose
// half-finished writes most need to be seen.
func (tv *toolView) enrichWithFiring(ev schedule.Event) {
	defer tv.finishDisplay(workspaceRoot{})
	lines := make([]detailLine, 0, tv.Details.len()+6+len(ev.Outcome.ContextAnomalies)+len(ev.Outcome.Wrote))
	if ev.Kind == schedule.EventFailed {
		tv.Summary = namedSummary(detailLine{Text: "error: " + scheduleErrText(ev.Err)})
	} else {
		answer := firingAnswer(ev.Outcome.FinalText)
		tv.Summary = answer.Summary
		lines = append(lines, answer.Details...)
	}
	lines = append(lines, tv.Details.all()...)
	lines = append(lines, detailLine{Text: firingStats(ev)})
	if ev.Outcome.Faulted {
		lines = append(lines, detailLine{Text: firingFaultLine(ev.Outcome.Fault)})
	}
	// What the run could not read of the workspace's context files, one line each, in the order the
	// composer put them in (notice.ContextFileNotices, kept to its anomalies by the Driver that
	// filled the Outcome). They are the Firing's half of a fact the chat states at launch and the
	// daemon logs per tick: a Firing whose AGENTS.md never loaded answers from a workspace it cannot
	// see, and until now no surface said so. RAW text, landed like the prompt and the fault and
	// escape-stripped with them at this block's own sanitize seam.
	for _, anomaly := range ev.Outcome.ContextAnomalies {
		lines = append(lines, detailLine{Text: anomaly})
	}
	// What the run CHANGED on disk and the command that puts it back — the Firing's half of the
	// account both unattended Drivers already print (writtenFilesLines, undoVerbLine). An Auto
	// Firing is the one run in this session nobody watched write, so the block that announces it is
	// where its writes have to be visible; a run that recorded none shows nothing, the header
	// included. RAW text like the anomalies — a path traces to a model-chosen tool argument, the
	// id to the record — landed and escape-stripped with them at this block's own sanitize seam.
	lines = append(lines, firingChangedLines(ev.Outcome.Wrote)...)
	if ev.Outcome.UndoCommand != "" {
		lines = append(lines, detailLine{Text: firingUndoLine(ev.Outcome.UndoCommand)})
	}
	if ev.Outcome.RecordID != "" {
		lines = append(lines, detailLine{Text: firingRecordLine(ev.Outcome.Title)})
	}
	tv.Details = newToolBody(lines)
}

// firingAnswer splits the Firing's answer into the two halves outputDetail's grammar dictates: an
// answer that comes to one line is PROMOTED onto the branch as the quoted summary, and a longer one
// becomes the body's leading lines with the summary slot left empty (the collapsed paint then shows
// the bare branch — the Schedule's name and no summary — over a remainder marker counting the answer
// along with everything else the body holds). It is the same rule a command's output takes, for the
// same reason — the text is the model's and the block quotes it, so no seam respells it.
//
// An answer that is nothing at all is the one case outputDetail would word as a tool's "(no output)".
// A Firing is not a command, so it is worded here instead.
func firingAnswer(answer string) toolOutcome {
	if strings.TrimSpace(answer) == "" {
		return summaryOnly(scheduleNoAnswerSummary)
	}
	return outputDetail(answer)
}

// promptDetails is the prompt as body lines: verbatim but for the per-line clip every retained body
// line takes, with the lead marking the first. A prompt is never empty in practice (the library
// refuses a Spec without one), and an Event that carries none simply gets no body.
func promptDetails(prompt string) []detailLine {
	if strings.TrimSpace(prompt) == "" {
		return nil
	}
	lines := splitLines(strings.TrimRight(prompt, "\n"))
	out := make([]detailLine, 0, len(lines))
	for i, ln := range lines {
		text := clipDetail(ln)
		if i == 0 {
			text = schedulePromptLead + text
		}
		out = append(out, detailLine{Text: text})
	}
	return out
}

// firingStats is the one line a returned Firing costs: how many Turns it took and how long it ran,
// always, and how many gated actions its fail-safe denier refused — only when there were any, since
// a denial in an unattended run is an alarm rather than a statistic. The elapsed time is the
// SCHEDULER's measurement (schedule.Event.Elapsed), spelled the way every other duration on this
// surface is (formatCycle).
//
// What the run COST follows on the same self-hiding terms: the tokens it spent and the runs it
// delegated, each cell dropped when the reading is zero, so a Firing whose Upstream reported no
// usage still reads exactly as it did before the two cells existed. The token spelling is
// [format.Tokens], the coarse form /sessions shows a record's spend in.
//
// A faulted Firing gets a last cell for the same reason a denial gets one: the run RETURNED, so
// nothing else on the branch says its final Turn was abandoned and its answer is not one. Why it
// was abandoned is a body line of its own (firingFaultLine) — the cell is what a collapsed block
// can still show, and it stays LAST whatever else the line gained.
func firingStats(ev schedule.Event) string {
	cells := []string{plural(ev.Outcome.Turns, "turn"), formatCycle(ev.Elapsed)}
	if ev.Outcome.Denied > 0 {
		cells = append(cells, fmt.Sprintf("%d denied", ev.Outcome.Denied))
	}
	if ev.Outcome.TotalTokens > 0 {
		cells = append(cells, format.Tokens(ev.Outcome.TotalTokens)+" tokens")
	}
	if ev.Outcome.SubAgents > 0 {
		cells = append(cells, plural(ev.Outcome.SubAgents, "sub-agent"))
	}
	if ev.Outcome.Faulted {
		cells = append(cells, scheduleFaultedCell)
	}
	return strings.Join(cells, " · ")
}

// firingFaultLine says why the engine abandoned the Firing's final Turn. The reason is RAW upstream
// text (schedule.Outcome.Fault), so it lands as a body line like the prompt and the answer do and is
// escape-stripped with them at the block's own sanitize seam — nothing here respells it. A fault that
// surfaced no cause still gets the line: that the Turn was abandoned is the fact, the cause is the
// detail, and a line naming none is not the same as no fault at all.
func firingFaultLine(fault string) string {
	if strings.TrimSpace(fault) == "" {
		return scheduleFaultLead
	}
	// Flattened for the approval pane's reason (flattenField): this line is the block's OWN row —
	// a lead the block wrote and the cause quoted after it — so a line break inside the cause is a
	// body row the block did not author. Clipped after, so the clip counts the runes the row holds.
	return scheduleFaultLead + " — " + clipDetail(flattenField(fault))
}

// firingRecordLine points at the session record the Firing left behind, by the title /sessions lists
// it under — the block's answer to "where is the rest of it". Opening it from here is future work
// (the plan's out-of-scope list), so the line names the browser that can. A record that saved without
// a title still gets a line: the pointer's job is to say the run is on disk.
func firingRecordLine(title string) string {
	if title == "" {
		return "saved — find it in /sessions"
	}
	return fmt.Sprintf("saved as %q — find it in /sessions", title)
}

// firingChangedLines is what the Firing changed on disk as body lines: a header counting the paths
// (schedule.Outcome.Wrote, in the order the run first wrote each), then one indented path per line.
// Nothing at all for a run that recorded no write — a nil slice, not an empty header — which is what
// lets a read-only Firing's block read exactly as it did before the list existed.
//
// Paths only, and no verb column: the session's own undo lines (undo.go) describe UNDOING a change
// — `delete` for a created file, `restore` for a modified one — which is the opposite account of
// the one these lines give. They say what happened; the revert is its own line beneath them
// (firingUndoLine). Each path is flattened for the same reason the fault is (firingFaultLine): a
// path is a NAME, so a line break inside one is a body row the block did not author. Clipped after,
// so the clip counts the runes the row holds.
func firingChangedLines(paths []string) []detailLine {
	if len(paths) == 0 {
		return nil
	}
	lines := make([]detailLine, 0, 1+len(paths))
	lines = append(lines, detailLine{Text: scheduleChangedLead + " — " + plural(len(paths), "file") + ":"})
	for _, path := range paths {
		lines = append(lines, detailLine{Text: scheduleChangedIndent + clipDetail(flattenField(path))})
	}
	return lines
}

// firingUndoLine offers the revert the Firing's writes can still have: the exact
// `apogee undo <record-id>` the runner composed and gated (schedule.Outcome.UndoCommand), under
// the changed-files list it reverts. The block never composes the command itself — the runner
// decides whether there is one to offer, and a surface that spelled its own would name a verb the
// report would not. Flattened like the fault: the command is one row of the block's own.
func firingUndoLine(command string) string {
	return scheduleUndoLead + clipDetail(flattenField(command))
}

// ----------------------------------------------------------------------------
// The rendered notes and rows (pure)
// ----------------------------------------------------------------------------

// scheduleStatusNote renders bare /schedule: a header counting what is live and one row per
// Schedule, each stating the four things a standing instruction is judged by — how often, in which
// mode, when next, and how it has been going. Skips and the in-flight mark appear only when they
// are true, so an ordinary row stays short.
//
// It is pure (the confine.go posture) so the wording is table-testable without a Model.
func scheduleStatusNote(live []schedule.Status) string {
	if len(live) == 0 {
		return "no schedules are running. " + scheduleUsage
	}
	lines := make([]string, 0, len(live)+1)
	lines = append(lines, fmt.Sprintf("/schedule — %d live", len(live)))
	for _, st := range live {
		cells := []string{st.Name, "every " + formatCycle(st.Cycle), modeLabel(st.Mode)}
		if !st.NextFire.IsZero() {
			cells = append(cells, "next "+clockOf(st.NextFire))
		}
		cells = append(cells, fmt.Sprintf("%d fired", st.Fired))
		if st.Skipped > 0 {
			cells = append(cells, fmt.Sprintf("%d skipped", st.Skipped))
		}
		if st.InFlight {
			cells = append(cells, "running now")
		}
		lines = append(lines, "  "+strings.Join(cells, " · "))
	}
	return strings.Join(lines, "\n")
}

// scheduleAddNote words what the library refused. The three conditions it names are the ones a
// human can act on; anything else is reported as it came, because a surface that paraphrases an
// error it does not recognise is a surface that eventually lies about one.
func scheduleAddNote(err error) string {
	switch {
	case errors.Is(err, schedule.ErrPrompt):
		return "a schedule needs a prompt. " + scheduleUsage
	case errors.Is(err, schedule.ErrCycle):
		return fmt.Sprintf(
			"a schedule cycle must be at least %s — this session and every firing share one model slot",
			formatCycle(schedule.MinCycle))
	case errors.Is(err, schedule.ErrMode):
		return "a schedule runs in plan or auto only — the other modes stop to ask a human, and a firing has none"
	}
	return "could not create the schedule: " + err.Error()
}

// autoBlockedNote is the refusal an auto Schedule earns on a host where auto is not eligible — the
// same ladder that gates launching in auto (ADR 0033, decision 3). It names the reason the binary
// gave and points at the mode that still works, because the prompt is worth scheduling either way.
func autoBlockedNote(reason string) string {
	return "a schedule cannot run in auto here: " + reason +
		"\n  leave the auto out and it runs in plan — read-only but for its scratch dir, and it runs"
}

// cycleRows is one row per preset: the duration as the argument form spells it, and the same fact in
// words. Two cells, so the glosses line up in one column under the shortest and the longest cycle
// alike.
func cycleRows() []popupRow {
	rows := make([]popupRow, 0, len(scheduleCycles))
	for _, cycle := range scheduleCycles {
		rows = append(rows, popupRow{formatCycle(cycle), "— " + cycleGloss(cycle)})
	}
	return rows
}

// scheduleModeRows is one row per offerable mode: the mode's own label, what it means for an
// unattended run, and — on auto where the host's ladder has closed it — the unavailable mark.
func scheduleModeRows(autoBlocked string) []popupRow {
	rows := make([]popupRow, 0, len(scheduleModes))
	for _, mode := range scheduleModes {
		blocked := ""
		if mode == domain.ModeAuto && autoBlocked != "" {
			blocked = unavailableRowCell
		}
		rows = append(rows, popupRow{modeLabel(mode), "— " + scheduleModeGloss(mode), blocked})
	}
	return rows
}

// scheduleModeGloss says what each mode costs and buys inside a Firing, which is not quite what it
// means in this session: nothing here can ask a human, so auto's promise is that it acts and plan's
// is that it cannot — beyond its own scratch dir, the one place a Plan Firing writes (ADR 0012).
func scheduleModeGloss(mode domain.Mode) string {
	if mode == domain.ModeAuto {
		return "acts unattended — confined, and gated actions fail rather than ask"
	}
	return "read-only — it reads and reports; its only writes go to its own scratch dir"
}

// scheduleStopRows is one row per live Schedule: its name, its cycle, its mode, and the running mark
// on the one that is firing right now — the fact most worth seeing when choosing what to stop, since
// stopping ends the cycle and leaves the run in flight to finish (ADR 0033).
func scheduleStopRows(live []schedule.Status) []popupRow {
	rows := make([]popupRow, 0, len(live))
	for _, st := range live {
		running := ""
		if st.InFlight {
			running = runningRowCell
		}
		rows = append(rows, popupRow{
			stripEscapes(st.Name), "— every " + formatCycle(st.Cycle), "· " + modeLabel(st.Mode), running,
		})
	}
	return rows
}

// ----------------------------------------------------------------------------
// Formatting helpers (pure)
// ----------------------------------------------------------------------------

// formatCycle spells a cycle the way the argument form takes it — "90s", "15m", "1h30m" — rather
// than the way time.Duration prints it ("1h30m0s"). A zero-valued tier is dropped, and a cycle of
// exactly nothing still says "0s" instead of nothing at all.
func formatCycle(d time.Duration) string {
	d = d.Round(time.Second)
	parts := make([]string, 0, 3)
	if h := d / time.Hour; h > 0 {
		parts = append(parts, fmt.Sprintf("%dh", h))
		d -= h * time.Hour
	}
	if mins := d / time.Minute; mins > 0 {
		parts = append(parts, fmt.Sprintf("%dm", mins))
		d -= mins * time.Minute
	}
	if secs := d / time.Second; secs > 0 || len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("%ds", secs))
	}
	return strings.Join(parts, "")
}

// cycleGloss says a preset out loud, for the picker's second column.
func cycleGloss(d time.Duration) string {
	switch {
	case d == time.Hour:
		return "every hour"
	case d == time.Minute:
		return "every minute"
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("every %d hours", d/time.Hour)
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("every %d minutes", d/time.Minute)
	}
	return "every " + formatCycle(d)
}

// clockOf renders a fire time as the local wall clock, to the minute — the same spelling a Firing's
// record title carries (internal/run), so a note about the next run and the record the last one left
// behind read in one language.
func clockOf(t time.Time) string {
	return t.Local().Format("15:04")
}

// cutToken splits s into its first whitespace-delimited token and everything after it, with the
// separating whitespace removed and the remainder otherwise UNTOUCHED — the property the prompt
// depends on, since it is submitted to a model exactly as it was typed.
func cutToken(s string) (token, rest string) {
	s = strings.TrimLeft(s, " \t\n\r")
	i := strings.IndexAny(s, " \t\n\r")
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimLeft(s[i:], " \t\n\r")
}

// looksLikeCycle reports whether a token that failed to parse as a duration was plainly MEANT as
// one — it opens with a digit. It is the narrowest rule that separates a typo from prose: a prompt
// beginning with a number ("5 things to check in the logs") is refused by it too, and that is the
// right trade, since the refusal names the token and teaches the grammar.
func looksLikeCycle(token string) bool {
	return token != "" && token[0] >= '0' && token[0] <= '9'
}
