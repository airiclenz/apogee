package tui

import (
	"fmt"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
)

// ----------------------------------------------------------------------------
// The interjection mailbox (ADR 0025)
// ----------------------------------------------------------------------------

// queuedInterjection is one message the human typed while the model was working, staged for
// delivery into the running Exchange — or, inside a run view, one addressed to the child on screen
// (ADR 0063). It carries eight things because different consumers need different halves of it:
//
//   - id names the row across the two copies of the queue — the session view's display slice and the
//     mailbox the worker drains — so the delivery fold can remove exactly the rows that landed
//     without depending on order or on pointer identity. Ids are minted by the staging side
//     (the Update goroutine) and are unique within a session, never reused.
//   - raw is the pre-parse editor text, kept verbatim so popping the newest row back into the
//     editor restores what the human actually typed (@refs and all), not a reconstruction of it.
//   - input is the parsed form the engine consumes; its @file references resolve at DELIVERY,
//     inside Agent.Interject, so the model reads a file as it stands then rather than as it
//     stood when the remark was typed.
//   - skillSpans is where input.Text carries its "/tokens" ([skillSpan]) — display's half, kept
//     off domain.UserInput because the engine has no use for an offset (the wire-silent boundary,
//     ADR 0031) and captured HERE because a delivered row becomes a transcript block later, by
//     which time the parse that located them is long gone.
//   - spawn is the spawn call id of the child whose engine-side mailbox took the row
//     ([Model.stageChildMessage], ADR 0063), and empty for a row staged for the human's own
//     conversation. It is what marks a row as a child's and what the delivery fold reconciles
//     against ([Model.foldChildDelivery]) — a child row is never in the [interjectBox], because the
//     engine mailbox IS its queue. It is not the engine's address for the child: that is the run id
//     the view's head carries (ADR 0086), since a call id can collide with a sibling's.
//   - run is the whole run ref of that child ([runRef], the viewed run at staging), run id included:
//     spawn can collide with a sibling's, so the band's label is resolved from run instead
//     ([Model.runLabel]). Zero on a row for the human's own conversation, exactly as spawn is empty
//     there.
//   - runID is the run id the child was addressed by — the head's, read at staging exactly as
//     [Engine.InterjectChild] was called with it — and the key the delivery fold matches a child's
//     report on ([Model.foldChildDelivery]). It is kept apart from run.id because a view opened on
//     a redirected head holds a ref whose id is still "" after the head adopts one at its started
//     phase, and the band's label is resolved from run, not from this.
//   - now marks a row sent with ctrl+g rather than ⏎ (ADR 0025, amended 2026-10-05): only a now
//     row raises the engine's pre-emption seam ([interjectBox.pendingNow]), so only it skips a
//     sub_agent group's members that have not started; an ordinary row waits for the whole wave.
//     A child's now row went out through [Engine.InterjectChildNow], which is where the engine
//     learns it; on a display row for the human's own conversation the flag also shapes the queued
//     readout ([Model.waitsForWave]).
//
// A child row therefore only ever waits out the window between the ⏎ and the child's own account
// of it, and that window closes strictly inside the Exchange: the delegation's scope reports every
// message the mailbox still held before the child's report reaches the parent (agent/subagent.go's
// deferred close), and Events arrive in order. So the terminal folds below — the flush, the held
// queue — can never find one of these rows to send to the parent as if the human had typed it there.
type queuedInterjection struct {
	id         int
	raw        string
	input      domain.UserInput
	skillSpans []skillSpan
	spawn      string
	run        runRef
	runID      string
	now        bool
}

// interjectBox is the per-Exchange mailbox: the Update goroutine pushes staged rows into it and
// the worker goroutine drains them between Steps, which is the ONE place the two goroutines
// touch the same state — and the one place a third party touches it: the engine's dispatching
// goroutine and, under a fan-out, its pool workers read the box through the Bridge as a yes/no
// (pendingNow, the Config.InterjectionPending seam) to skip the sub-agents they have not started,
// never as rows. Everywhere else the split is clean — the Model owns the display rows,
// the worker owns the engine — so this mutex is the whole of the concurrency in the interjection
// path (the engine needs none for the commit: Agent.Interject is called at the between-Steps
// boundary, where the worker owns the conversation outright; ADR 0025, amended 2026-09-14).
//
// It is held BY POINTER on the Model. The Model is value-copied on every Update (ADR 0011), and a
// sync.Mutex copied by value would hand each copy its own lock — silently unsynchronising the two
// goroutines rather than failing loudly (doc.go's no-copy invariant).
//
// A nil box is the "no worker to deliver to" state and is deliberately usable: push is a no-op and
// drainAll yields nothing, so staging a row while /compact runs (a worker that drives no Exchange
// and so takes no box) stages the display row without wedging it into a mailbox nobody empties.
// Such a row reaches the model at the terminal boundary instead — flushed into a new Exchange on a
// natural completion, held for the next ⏎ after a stop or a fault (flushAfterCompletion).
type interjectBox struct {
	mu    sync.Mutex
	items []queuedInterjection
}

// newInterjectBox returns an empty mailbox for one Exchange. A box is never reused across
// Exchanges: the worker that drains it is the only reader, and it dies with that worker.
func newInterjectBox() *interjectBox {
	return &interjectBox{}
}

// installBox registers the worker value's mailbox with the Bridge, called in the same step as each
// worker verb that changes it (worker.start in enterRunning, worker.finish in finishWorker), so the
// two readers of the mailbox — the worker that drains it and the engine's pre-emption seam that
// asks whether it holds a now row (Bridge.InterjectionPending) — always see the SAME box: the live
// Exchange's, or nil when there is none (finishWorker, the /compact worker). It is the one place
// the worker's box reaches the Bridge, which is what keeps the seam from ever reading a box no
// worker drains.
func (m *Model) installBox() {
	if m.registerBox != nil {
		m.registerBox(m.worker.box)
	}
}

// push stages it for delivery at the next between-Steps boundary. Called from the Update
// goroutine. A nil box drops the row silently — see the type doc: the display copy in the session view
// is what makes that safe, not luck.
func (b *interjectBox) push(it queuedInterjection) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.items = append(b.items, it)
}

// pending answers whether the mailbox holds at least one staged row of either kind. It is no
// longer the engine's question — that is [interjectBox.pendingNow] — and stays the plain "is
// anything waiting in the box" a caller asks when the kind of row does not matter. A nil box holds
// nothing.
func (b *interjectBox) pending() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.items) > 0
}

// pendingNow answers whether the mailbox holds at least one row sent NOW (ctrl+g) — the engine's
// pre-emption question (domain.Config.InterjectionPending), asked through the Bridge from the
// dispatching goroutine and, under a fan-out, from its pool workers at once, which is why it takes
// the lock. An ordinary ⏎ row does not count: it waits for the whole sub_agent wave, queued members
// included (ADR 0025, amended 2026-10-05). It is a predicate and nothing more: it reads no message,
// drains nothing, and commits nothing — the message itself still lands only at the boundary
// drainAll serves. A nil box holds nothing.
func (b *interjectBox) pendingNow() bool {
	if b == nil {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, it := range b.items {
		if it.now {
			return true
		}
	}
	return false
}

// withdraw takes one staged row back out of the mailbox before the worker can deliver it, and
// reports whether the row is still the Model's to take. Called from the Update goroutine — it is
// the mailbox half of the Backspace pop, which lifts the newest row back into the editor.
//
// A row already drained (its delivery is in the worker's hands, or has happened) is NOT withdrawn:
// false says so, and the caller leaves the row where it is rather than handing the human an editor
// copy of a message the model is about to read. A nil box holds nothing to race over — no worker is
// draining it — so the row is unambiguously the Model's and it reports true.
func (b *interjectBox) withdraw(id int) bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, it := range b.items {
		if it.id != id {
			continue
		}
		b.items = append(b.items[:i], b.items[i+1:]...)
		return true
	}
	return false
}

// drainAll removes and returns every staged row, oldest first — FIFO, because the human wrote
// them in that order and the model should read them in it. Called from the worker goroutine.
// It returns nil when there is nothing staged (or the box is nil), which is the caller's cue to
// skip the delivery notification entirely.
//
// The drain is unconditional: rows leave the mailbox even if a delivery later in the batch fails.
// That is deliberate — the session view's display copy is the queue of record, and a row that did not
// land simply stays on it (reported by the delivery Msg naming only what DID land) and goes out at
// the terminal boundary instead (flushAfterCompletion). A row is never silently lost, and never
// delivered twice.
func (b *interjectBox) drainAll() []queuedInterjection {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.items) == 0 {
		return nil
	}
	out := b.items
	b.items = nil
	return out
}

// ----------------------------------------------------------------------------
// Staging — the Update-goroutine half: type, queue, take back, and record on arrival
// ----------------------------------------------------------------------------

// sendAtIdle is what ⏎ — and ctrl+g, which submits exactly like it at idle — does with no worker
// running. Inside a run view the box addresses the CHILD on screen, not the conversation the view
// was opened from (ADR 0063) — at idle as much as while a worker runs, because the view outlives
// the run it was opened on and a send there must not silently start an Exchange the reader thought
// they were steering a delegate with. Everywhere else it submits.
//
// While watching, the line first meets watch mode's allow-list gate: only a view-only verb or a
// /panel width line runs, and anything else flashes and leaves the box as typed (watch.go) — except
// that an empty box resumes a watch whose owner finished in the watcher's own home (resumeWatched).
func (m Model) sendAtIdle() (tea.Model, tea.Cmd) {
	if m.isWatchResumable() && strings.TrimSpace(m.input.Value()) == "" {
		return m.resumeWatched()
	}
	if m.watchRefuses(m.submitLine()) {
		return m.refuseWatchInput()
	}
	if m.inRunView() {
		return m.stageChildMessage(false)
	}
	return m.submit()
}

// stageWhileRunning is what ⏎ (now unset) and ctrl+g (now set) do while a worker runs. The
// single-worker invariant stands — this launches nothing: what the human typed is STAGED, for the
// child on screen inside a run view and as an interjection into the running Exchange everywhere
// else, delivered at the next between-Steps boundary (ADR 0025). now picks whether it waits for a
// running sub_agent wave or skips the wave's members not yet started (amended 2026-10-05).
//
// While watching, the watched run's running state stages nothing: the line meets the same gate
// sendAtIdle's does, and a refused one is never queued (watch.go).
func (m Model) stageWhileRunning(now bool) (tea.Model, tea.Cmd) {
	if m.watchRefuses(m.submitLine()) {
		return m.refuseWatchInput()
	}
	if m.inRunView() {
		return m.stageChildMessage(now)
	}
	return m.stageInterjection(now)
}

// stageInterjection is what ⏎ — or ctrl+g, with now set — does while a worker runs: it turns the
// editor's contents into a staged row and empties the box, launching nothing (the single-worker
// invariant is untouched — the running worker delivers the row at its next between-Steps boundary,
// ADR 0025). now is the only difference between the two keys: a now row raises the engine's
// pre-emption seam, so a running sub_agent group skips its members not yet started, while an
// ordinary row lets the whole wave finish first (ADR 0025, amended 2026-10-05).
//
// Six outcomes, and the input's fate is the difference between them: a REPORTING /command runs on
// the spot — /version, /skills, /confine status answer while the model works, because they touch no
// boundary (commandRunnable), and /bg starts its launch beside the Turn unless another launch, a
// git action or a queued command is ahead of it — and the box empties exactly as it does at idle
// since a whole-input invocation IS the command line; any other /command is QUEUED to run at the next idle, and the box
// empties the same way (stageCommand — ADR 0025 D10, amended 2026-09-14); a lone /word that names
// nothing is refused with the typo guard's note and the line left exactly where it was
// (refuseUnknownSlash — a mistyped invocation must no more be queued for the model than sent to
// it); a line opening with a Recipe skill is refused the same way, since a recipe starts only from
// an idle prompt (refuseRecipe); a blank box stages nothing at all; anything else is queued and the
// editor is cleared, the same way a submit clears it. The row carries both halves — the verbatim
// editor text for the Backspace restore, and the parsed input the engine consumes, whose @file
// references deliberately stay unresolved until delivery, so the model reads the file as it stands
// then.
func (m Model) stageInterjection(now bool) (tea.Model, tea.Cmd) {
	// The line verbatim, before anything empties the box: an interjection is an input the human sent,
	// so it is recorded for ↑ exactly as a submitted message is (recall.go, decision 3). Read here for
	// submit's reason — only the paths that queue or run reach the record; the refusals below leave
	// the line standing and record nothing.
	sent := m.input.Value()
	var record tea.Cmd

	parsed := m.submitLine()
	if parsed.kind == kindCommand {
		return m.stageCommand(parsed, sent)
	}
	if parsed.kind == kindUnknownSlash {
		return m.refuseUnknownSlash(parsed)
	}
	if parsed.text == "" {
		return m, nil
	}
	if parsed.recipe != "" {
		// A recipe opens an Exchange of its own, so it is never staged into this one — where it
		// would reach the engine as an interjection, which refuses to launch it — nor held for the
		// flush, which would seat it behind other rows. The line stays in the box for the idle.
		return m.refuseRecipe(recipeBusyNote(parsed.recipe))
	}
	m.interjectSeq++
	row := queuedInterjection{
		id:  m.interjectSeq,
		raw: m.input.Value(),
		// The row carries the full parse — the skill /tokens included. A skill is message content
		// like an @ref, so it rides the interjection and is resolved at delivery (agent/interject.go
		// prepends the bodies exactly as the loop does at open).
		input:      domain.UserInput{Text: parsed.text, FileRefs: parsed.fileRefs, SkillIDs: parsed.skillIDs},
		skillSpans: parsed.skillSpans,
		now:        now,
	}
	// The display copy and the mailbox are written together, which is what makes the two halves
	// reconcilable: the row exists for the human the moment it exists for the worker.
	m.pendingInterjections = append(m.pendingInterjections, row)
	m.worker.box.push(row)
	// A staged row is a send from the human's side — the line has left their hands and the worker
	// delivers it — so the suggestion band is spent exactly as it is at idle (spendSkillHints).
	m.spendSkillHints()
	m.promptEditor.reset()
	m, record = m.recordSend(sent) // the row is queued: the human sent this line, so ↑ hands it back
	return m, record
}

// stageCommand is what ⏎ does with a whole-input /command while a worker runs — the branch both
// staging paths share, at the top level and inside a run view alike, because a command is the
// host's and never the child's. The box empties exactly as it does at idle: nothing else was typed
// (the whole-input command rule), so emptying it is exactly stripping the verb, and the line is
// recorded for ↑ on the same terms a submitted one is (recall.go, decision 3) — a queued command is
// a line the human sent, and the noRecall carve-out submit makes is kept here for the same reason.
// A reporting line, or a /bg the hold set lets launch now, then runs on the spot; every other line
// is queued to run at the next idle (queueCommand, ADR 0025 D10 amended 2026-09-14).
func (m Model) stageCommand(parsed parsedInput, sent string) (tea.Model, tea.Cmd) {
	var record tea.Cmd
	m.promptEditor.reset()
	if parsed.recallable() {
		m, record = m.recordSend(sent)
	}
	if !m.commandRunnable(parsed) {
		next, cmd := m.queueCommand(parsed)
		return next, tea.Batch(cmd, record)
	}
	next, cmd := m.runCommand(parsed)
	return next, tea.Batch(cmd, record)
}

// popDeferredCommand is Backspace's first answer on an empty box: the newest queued command comes
// back into the editor as the line that queued it, and it will not run. It is asked before
// popInterjection because the band paints the queued commands BELOW the staged messages, so a
// queued command is always the row nearest the box — and the row nearest the box is the one a
// Backspace takes back. The states are popInterjection's: idle and running, where the queue is the
// human's to edit.
//
// The restored line is the verb and its arguments re-joined (commandLine) — not the editor text
// verbatim, which a dropdown accept never had: it queues the bare verb cut out of a draft. The
// overlay is not re-derived over it: the line is complete as restored, and ⏎ is what it invites.
func (m Model) popDeferredCommand() (Model, bool) {
	if !m.state.live() {
		return m, false
	}
	n := len(m.deferredCommands)
	if n == 0 {
		return m, false
	}
	parsed := m.deferredCommands[n-1]
	m.deferredCommands = m.deferredCommands[:n-1]
	if len(m.deferredCommands) == 0 {
		m.deferredCommands = nil
	}
	m.editDraft(draftTo(commandLine(parsed)), draftKeep) // a whole-value set asks for no Cmd, and keep adds none
	return m, true
}

// commandLine is a queued command as one line — "/verb", with its arguments after it when the verb
// read any (parsedInput.args is set for the takesArgs verbs alone; a bare verb ignores what
// followed it). It is the line the band's row shows and the line a Backspace hands back.
func commandLine(parsed parsedInput) string {
	line := "/" + parsed.command
	if len(parsed.args) > 0 {
		line += " " + strings.Join(parsed.args, " ")
	}
	return line
}

// stagedRowCount is how many rows the band above the input box has to seat: the staged messages
// and the queued commands together, because they share one band (renderPendingInterjections), one
// row budget (bandShape, via frameRowPlan) and one status-line readout (queuedSegment). The hold
// note is the one reader that does NOT count both: a stop or a fault holds MESSAGES only, and the
// queued commands run at that very idle (noteHeldQueue, runDeferredCommands).
func (m Model) stagedRowCount() int {
	return len(m.pendingInterjections) + len(m.deferredCommands)
}

// ----------------------------------------------------------------------------
// Addressing the child on screen — ⏎ inside a run view (ADR 0063)
// ----------------------------------------------------------------------------

// childGoneNote answers a message the engine refused because the child ended between the frame that
// invited it and the ⏎ that sent it (domain.ErrNoSuchChild). It says the message did NOT go, because
// the draft is still in the box and the human has to know whether pressing ⏎ again would send it
// twice or send it at all.
func childGoneNote(name string) string { return name + " has finished — message not sent" }

// childNotRunningNote answers ⏎ in the view of a delegation that has no child behind it to read the
// message — one that is over, and one no worker has dequeued yet. It names the way out, because the
// box the human is typing in belongs to a run they have to leave before it can send anywhere.
func childNotRunningNote(name string) string {
	return name + " is not running — go back to send a message"
}

// stageChildMessage is what ⏎ does inside a run view: the message is addressed to the CHILD on
// screen rather than to the conversation the view is opened from (ADR 0063). It queues into that
// child's engine-side mailbox ([Engine.InterjectChild]) and lands at the child's next between-Steps
// boundary as an ordinary interjection, with the child's own tools, mode and confinement unchanged
// — addressing a child grants it nothing (ADR 0005). With now unset it is the ordinary send
// ([Engine.InterjectChild], ⏎): the child's own unstarted grandchildren still run first. With now
// set it is ctrl+g's send ([Engine.InterjectChildNow]), which skips them (ADR 0025, amended
// 2026-10-05).
//
// It is stageInterjection's shape with one seam swapped, and deliberately so: the parse is the same
// ([promptEditor.submitParse]), so a message to a child carries its @file references and its skill
// /tokens exactly as one to the model does; the two /command branches are the same, so a reporting
// verb typed inside a view runs on the spot, an idle-only one is queued to run at the next idle and
// a lone mistyped /word is refused with the typo guard's — none of them reaching the child, because a
// command is a word for the HOST whatever the box happens to be addressing. What differs is where a
// message goes: the top-level [interjectBox] is bypassed whole, because the engine mailbox IS the
// queue for a child, and the display row is labelled with the run it went to.
//
// A view whose delegation is not running takes no message at all — there is no child to read one —
// and the draft is left standing for the human to carry back up. The same is true of the race the
// engine reports (ErrNoSuchChild): the child ended between the frame that invited the message and
// the keypress that sent it, and a draft silently swallowed there would be the one outcome worse
// than a refusal. A stage level is not a run at all and takes none either ([Model.refuseStageMessage]).
func (m Model) stageChildMessage(now bool) (tea.Model, tea.Cmd) {
	// The line verbatim, before anything empties the box — stageInterjection's reading, for
	// stageInterjection's reason (recall.go, decision 3): only the paths that send or run record it.
	sent := m.input.Value()
	var record tea.Cmd

	parsed := m.submitLine()
	if parsed.kind == kindCommand {
		return m.stageCommand(parsed, sent) // a command never reaches the child: it runs or queues at the top level
	}
	if parsed.kind == kindUnknownSlash {
		return m.refuseUnknownSlash(parsed)
	}
	if parsed.text == "" {
		return m, nil
	}
	if parsed.recipe != "" {
		// A running child is inside an Exchange too, and a delegate never launches a Workflow (ADR
		// 0087 D9): the line is refused rather than attached, and stays in the box.
		return m.refuseRecipe(recipeBusyNote(parsed.recipe))
	}
	if m.viewedStage().isStage() {
		return m.refuseStageMessage()
	}
	run := m.viewedRun()
	spawn := run.spawn
	head, ok := m.viewedChild()
	if !ok || childPhaseOf(head) != childRunning {
		return m.refuseChildMessage(childNotRunningNote(m.runLabel(run)))
	}
	in := domain.UserInput{Text: parsed.text, FileRefs: parsed.fileRefs, SkillIDs: parsed.skillIDs}
	// The child is addressed by its RUN ID, read off the head the view resolved rather than off the
	// view's own ref: a head a Reaction redirected into sub_agent is opened with no run id and adopts
	// one only at its started phase (addSubAgentPhase), so the head is where the id lives. A head
	// that never learned one sends "", which the engine refuses as no such child.
	// Called from the Update goroutine, which the seam is written for: InterjectChild only appends
	// to a guarded mailbox and never touches the child's conversation (tui.go, agent/children.go).
	send := m.eng.InterjectChild
	if now {
		send = m.eng.InterjectChildNow
	}
	if err := send(head.spawnRunID, in); err != nil {
		return m.refuseChildMessage(childGoneNote(usageAgentName(head)))
	}
	m.interjectSeq++
	// The display copy alone: nothing is pushed into m.worker.box, because the child's own mailbox is
	// already holding this message and a second queue would deliver it to the parent as well.
	m.pendingInterjections = append(m.pendingInterjections, queuedInterjection{
		id:         m.interjectSeq,
		raw:        m.input.Value(),
		input:      in,
		skillSpans: parsed.skillSpans,
		spawn:      spawn,
		run:        run,
		runID:      head.spawnRunID,
		now:        now,
	})
	m.spendSkillHints() // the line has left the human's hands: the suggestion band is spent as at idle
	m.promptEditor.reset()
	m.detached = false // a sent message re-arms follow-the-tail, exactly as one sent at the top level does
	m, record = m.recordSend(sent)
	m.layout() // geometry: detached = false above is read only by layout's offset seat (seatViewportOffset's GotoBottom, run repaint or not); settleFrame's frameKey and stale-height checks never see the flag
	return m, record
}

// refuseChildMessage is the one posture both refusals inside a view take: the note, and nothing
// else moved but the status line. The draft stays exactly as it was — refuseUnknownSlash's
// posture, applied to a message that is fine and merely has nowhere to go — so the human can carry
// the same line back up a level and send it there.
//
// The note is the host speaking, so it lands at the top level like every other note rather than
// inside the delegate's run (transcript.tailBeforeHostNotes, the 2026-08-18 design call): it is
// waiting when the reader backs out. That design call is unchanged — but a reader still INSIDE the
// view would see nothing at all until they back out, so the same sentence is also written to
// m.flash, the frame-level ephemeral slot painted in every view (statusRight, model.go), and
// cleared by the usual flashClearMsg tick. Only inside a view: at depth 0 the note is already on
// screen and a flash would displace the context gauge for nothing. Inside one it does take the
// gauge's slot for its two seconds — statusRight's existing priority order, unchanged.
func (m Model) refuseChildMessage(note string) (tea.Model, tea.Cmd) {
	m.transcript.addNote(note)
	if !m.inRunView() {
		return m, nil
	}
	cmd := m.showFlash(note)
	return m, cmd
}

// refuseStageMessage is ⏎ at a stage level: a stage lists runs and is none, so there is no child to
// address and nothing is sent. The draft stays in the box, and the refusal is a flash naming the
// stage rather than a note — no transcript note, and never [childNotRunningNote]'s "not running",
// which would name the stage as a run that ended.
func (m Model) refuseStageMessage() (tea.Model, tea.Cmd) {
	cmd := m.showFlash(fmt.Sprintf(stageMessageNoteFormat, m.viewedStageName()))
	return m, cmd
}

// foldChildDelivery takes the staged row a child's delivery report accounts for off the band. Every
// message [Engine.InterjectChild] accepted earns exactly one domain.ChildInterjectionEvent, Landed
// either way (ADR 0063), so the band empties on the engine's account of a message rather than on a
// guess about when it was read — the same discipline the top-level queue keeps (foldInterjected).
//
// Rows are matched by RUN and taken oldest-first, because that is the only correspondence there is:
// a child's mailbox is FIFO and its events come out in the order it took the messages in, while the
// event itself carries no row id (the engine has no use for one — the wire-silent boundary,
// ADR 0031). What the event says about the message's fate is the transcript's business, not the
// band's: landed or not, the row is accounted for and leaves.
//
// The run is named by its RUN ID, the one address sibling delegations never share (ADR 0086): two
// sub_agent calls of one reply can carry the same call id, and matching on it would clear the
// wrong sibling's row. The call id is the fallback only where a run id is missing on either side
// ([childDeliveryMatches]).
func (m *Model) foldChildDelivery(e domain.ChildInterjectionEvent) {
	for i, row := range m.pendingInterjections {
		if !childDeliveryMatches(row, e) {
			continue
		}
		// A fresh slice rather than an in-place splice: the Model is value-copied on every Update
		// (ADR 0011), so shifting rows down inside the shared backing array would rewrite a copy
		// some other frame is still holding (foldInterjected takes the same care).
		kept := make([]queuedInterjection, 0, len(m.pendingInterjections)-1)
		kept = append(kept, m.pendingInterjections[:i]...)
		kept = append(kept, m.pendingInterjections[i+1:]...)
		m.pendingInterjections = kept
		return
	}
}

// childDeliveryMatches reports whether e is the delivery report for the child row: the run ids
// agree when both sides carry one, and only when either is empty does the spawn call id decide.
// A row for the human's own conversation (no spawn) never matches.
func childDeliveryMatches(row queuedInterjection, e domain.ChildInterjectionEvent) bool {
	if row.spawn == "" {
		return false
	}
	if row.runID != "" && e.RunID != "" {
		return row.runID == e.RunID
	}
	return row.spawn == e.CallID
}

// popInterjection lifts the NEWEST staged row back into the editor, reporting whether it did — and
// carrying out the Cmd the restored draft owes, which is a skill-catalog re-scan when the text it put
// back leaves the caret in a "/" menu region (recomputeAutocomplete). It
// is Backspace's meaning on an empty box: the same key that deletes the last character deletes the
// last thing queued, and hands it back editable rather than merely discarding it (latest-wins, the
// mirror of the oldest-first delivery order).
//
// It withdraws the row from the mailbox first and gives up if that fails: a row already drained is
// in the worker's hands — committed, or about to be — and handing the human an editor copy of a
// message the model has just read would invite sending it twice. The delivery report moves that
// row into the transcript a moment later, which is the honest answer to the keypress.
//
// It is deliberately confined to the states where the queue is the human's to edit — idle (a held
// queue) and running (a live one). At an approval or an ask the box belongs to the decision in
// front of it, and popping a queued message into the answer field would answer the wrong question.
func (m Model) popInterjection() (Model, tea.Cmd, bool) {
	if !m.state.live() {
		return m, nil, false
	}
	n := len(m.pendingInterjections)
	if n == 0 {
		return m, nil, false
	}
	row := m.pendingInterjections[n-1]
	if !m.worker.box.withdraw(row.id) {
		return m, nil, false
	}
	m.pendingInterjections = m.pendingInterjections[:n-1]
	reload := m.editDraft(draftTo(row.raw), draftRederive) // the restored text may re-open the overlay it was typed with
	return m, reload, true
}

// foldInterjected records the rows the worker COMMITTED (interjectedMsg) and takes them off the
// queue. Each becomes its own transcript block at this point in the scrollback — 1:1 with the
// messages the engine appended, in delivery order — so the transcript says what the model saw and
// when, rather than what was typed and when.
//
// Reconciliation is by id and only by id: a row the report does not name stays queued, which is
// what makes a refused delivery degrade to "held" instead of "lost". An empty report (a drain that
// delivered nothing) therefore correctly changes nothing at all.
//
// A folded row is committed history from here on. If a stop later closes the Exchange it was
// committed into (SettleExchange), the row shares the fate of every other message committed into
// that Exchange — kept with the finished Turns, or dropped with a lone opening — and either way it
// does not come back to the queue; the ⧖ transcript block is the record of what the model read
// (sent is sent, owner ruling 2026-08-03).
func (m *Model) foldInterjected(items []queuedInterjection) {
	if len(items) == 0 {
		return
	}
	delivered := make(map[int]bool, len(items))
	for _, it := range items {
		delivered[it.id] = true
		m.transcript.addInterjected(it.input.Text, it.skillSpans)
	}
	kept := make([]queuedInterjection, 0, len(m.pendingInterjections))
	for _, row := range m.pendingInterjections {
		if !delivered[row.id] {
			kept = append(kept, row)
		}
	}
	m.pendingInterjections = kept
	// The rows that went out have left the staged band above the input box, so the band is drawn
	// shorter (or not at all) and the transcript's own row count moved with it. Nothing is laid out
	// here: the committed rows moved the transcript's generation, and the repaint tail of the Update
	// this runs inside lays out from that ([Model.settle]), sizing the viewport WIDGET to the rows the
	// band no longer covers.
}

// ----------------------------------------------------------------------------
// Flush and hold — what a terminal boundary does with whatever is still staged
// ----------------------------------------------------------------------------

// flushAfterCompletion is the terminal ruling for a NATURAL completion: an Exchange that reached
// its own quiescent boundary, or a compaction that landed. Rows still staged there have run out of
// boundaries to be delivered at — they were typed while the model wrote its final answer, or during
// a /compact that drives no Exchange at all — so they go out now, as one new Exchange, rather than
// waiting for a keypress the human has no reason to expect is needed (owner decision 1).
//
// done is the Cmd the terminal fold already produced (the idle session save, or tea.Quit), and it
// rides out alongside the launch. That ordering matters and is already established by the time
// this runs: saveAtIdle takes its engine Snapshot synchronously inside finishWorker, so the record
// it persists is the COMPLETED Exchange, not the one this flush is about to open.
//
// A deferred quit wins outright. finishWorker returns tea.Quit for a quit requested while busy, and
// launching a fresh Exchange into a program that is exiting would either be abandoned or delay the
// exit; staged rows are session-ephemeral by decision (ADR 0025), so the honest outcome is to leave.
func (m Model) flushAfterCompletion(done tea.Cmd) (tea.Model, tea.Cmd) {
	if m.quitting || len(m.pendingInterjections) == 0 {
		return m, done
	}
	next, cmd := m.flushInterjections()
	return next, tea.Batch(done, cmd)
}

// drainThenFlush is the terminal ruling for a natural completion in full: the commands queued
// while the worker ran go first, FIFO (runDeferredCommands), and the staged messages flush into a
// new Exchange after them (flushAfterCompletion) — so a queued /clear clears before a queued
// message lands, which is the order the human typed them in. A queued verb that opens a worker of
// its own (/compact, /continue) stops the drain and the flush alike: never two workers on one
// Agent, so what is still staged waits for THAT worker's own terminal fold, which reaches this
// same ruling (foldCompactDone, the exchangeDoneMsg case). A queued /clear that asks whether to stop
// the running workflows holds the flush the same way: the confirm records that it did, and its
// answer's fold flushes (answerBoundary, commandrun.go).
func (m Model) drainThenFlush(done tea.Cmd) (tea.Model, tea.Cmd) {
	m, drained := m.runDeferredCommands()
	done = tea.Batch(done, drained)
	if m.busy() {
		return m, done
	}
	if m.boundaryConfirmOpen() {
		m.picker.boundary.flush = true
		return m, done
	}
	return m.flushAfterCompletion(done)
}

// flushInterjections opens a new Exchange carrying everything still staged and empties the queue.
// It is the auto-send half of the contract; the idle ⏎ half lives in submit(), which joins the
// editor's own text in last and shares the same composition (joinedInterjections) and the same
// launch (launchExchange).
//
// It reads the editor NOT AT ALL. A completion can land while the human is mid-sentence, and a
// half-typed line is not something they asked to send — it stays in the box, and the staged rows
// (which they did press ⏎ on) are what goes.
//
// A refusing hold — a session load, a /bg launch, a git action, or a launcher verb restarting the
// server — turns the flush away (exchangeRefusal): the rows stay staged under the hold's note, said
// once, and flushPending has the Update tail retry the flush once the hold has released
// (flushAfterFold). A ⏎ before then sends them as it would any staged row.
func (m Model) flushInterjections() (tea.Model, tea.Cmd) {
	if note, refused := m.exchangeRefusal(); refused {
		m.transcript.addNote(note)
		m.flushPending = true
		return m, nil
	}
	in, spans := m.joinedInterjections(parsedInput{})
	m.pendingInterjections = nil
	m.detached = false // the flushed prompt re-arms follow-the-tail, exactly as a typed one does
	m.transcript.addUser(in.Text, spans)
	return m.launchExchange(in)
}

// flushAfterFold is the Update tail's flush retry: a completion flush a refusing hold turned away
// (flushPending) goes at the first fold that finds the hold released, the session idle with nothing
// ahead of it (engineHolds.canRetryFlush) and something to send to (blockedUpstream). After a
// launcher verb that means a beat sent since its release has folded, so a stopped server is not
// sent to on the latch's word alone. The retry is silent — the hold's note was said when the flush
// was turned away — and the latch clears once nothing is staged any more, whether the retry or a ⏎ sent them.
// Anything but the Model, or a Model with no retry pending, passes through untouched.
func flushAfterFold(next tea.Model, cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m, ok := next.(Model)
	if !ok || !m.flushPending {
		return next, cmd
	}
	if len(m.pendingInterjections) == 0 {
		m.flushPending = false
		return m, cmd
	}
	if !m.engineHolds().canRetryFlush() || m.blockedUpstream() {
		return m, cmd
	}
	m.flushPending = false
	flushed, launch := m.flushInterjections()
	return flushed, tea.Batch(cmd, launch)
}

// joinedInterjections composes the ONE unmarked user message a flush sends: the staged rows'
// texts oldest first — the order the human wrote them — with tail's text last when a ⏎ on a
// non-empty box is what triggered the flush, separated by blank lines. Their @file references and
// their skill references are unioned in the same order and de-duplicated, so a path — or a skill —
// named in two rows is resolved once.
//
// One message rather than several is the point: exactly one unmarked user message opens an
// Exchange, so the derived opening (internal/domain) stays trivially correct and every mechanism
// reading it sees the whole request as the shared context it is. Mid-run delivery is 1:1 for the
// opposite reason — there the Exchange is already open and each remark lands at a distinct
// boundary, which is what the transcript records.
//
// It joins each row's PARSED text, not the verbatim editor line kept for the Backspace pop: a row
// delivered mid-run sends exactly that text, and a row that merely happened to be flushed instead
// must not reach the model differently for it.
//
// It returns the display's half beside the engine's: the rows' skill spans RE-BASED onto the
// composition, since each row located its "/tokens" in its own text and the block this composes is
// one message. The offsets are byte counts of the joined string — every seated text plus the
// separator that follows it — which is why the join runs through interjectionJoin rather than a
// literal here and a literal there.
func (m Model) joinedInterjections(tail parsedInput) (domain.UserInput, []skillSpan) {
	texts := make([]string, 0, len(m.pendingInterjections)+1)
	var refs, ids []string
	var spans []skillSpan
	offset := 0 // where the NEXT seated text will begin in the joined string
	seenRef, seenID := make(map[string]bool), make(map[string]bool)
	add := func(text string, fileRefs, skillIDs []string, skillSpans []skillSpan) {
		if text != "" {
			for _, sp := range skillSpans {
				spans = append(spans, skillSpan{start: sp.start + offset, end: sp.end + offset})
			}
			offset += len(text) + len(interjectionJoin)
			texts = append(texts, text)
		}
		for _, ref := range fileRefs {
			if !seenRef[ref] {
				seenRef[ref] = true
				refs = append(refs, ref)
			}
		}
		for _, id := range skillIDs {
			if !seenID[id] {
				seenID[id] = true
				ids = append(ids, id)
			}
		}
	}
	for _, row := range m.pendingInterjections {
		add(row.input.Text, row.input.FileRefs, row.input.SkillIDs, row.skillSpans)
	}
	add(tail.text, tail.fileRefs, tail.skillIDs, tail.skillSpans)
	return domain.UserInput{Text: strings.Join(texts, interjectionJoin), FileRefs: refs, SkillIDs: ids}, spans
}

// interjectionJoin separates the staged rows a flush composes into one message: a blank line, so
// several remarks read as several paragraphs rather than one run-on. It is a named constant because
// the span re-basing counts its bytes (joinedInterjections) — a separator changed in one of the two
// places and not the other would slide every accent after the first row.
const interjectionJoin = "\n\n"

// noteHeldQueue records that a stop or a loop error left the queue standing. It is called from the
// two terminal folds that do NOT flush, so it fires exactly once per hold — at the transition into
// it, never on the keypresses that follow — and says nothing at all when nothing is staged.
func (m *Model) noteHeldQueue() {
	m.flushPending = false // a hold waits for ⏎, never for a retry
	if n := len(m.pendingInterjections); n > 0 {
		m.transcript.addNote(heldNote(n))
	}
}

// heldNote words the hold. Esc stops EVERYTHING, including what was waiting to go out (owner
// decision 2), so the note has two jobs: say that nothing was sent, and say what will send it. The
// count is the same one the status line carries, and the ⏎ it names is the ordinary send key on a
// box the human may leave empty.
func heldNote(n int) string {
	if n == 1 {
		return "1 queued message held — ⏎ sends it"
	}
	return fmt.Sprintf("%d queued messages held — ⏎ sends them", n)
}

// maxQueuedRows caps how many staged rows the strip above the input box shows at once — the band's
// own TASTE, the way maxAutocompleteItems is the dropdown's. The screen's answer to it is
// [Model.frameRowPlan], which the band shares with every open pane: the strip steals its height
// from the transcript viewport, so an unbounded queue — or a capped one on a short window — would
// squeeze the conversation off the screen and then the input box off the frame. Past whichever
// bound binds first the NEWEST rows are the ones shown, under a "… N more queued" marker: the row
// nearest the box is the one Backspace takes back, and the count says nothing was dropped. The cap
// counts CONTENT rows only, so at the cap the band is six rows on screen — the cap, the overflow
// marker, and the two blank rows framing the group — which is its worst case and not its promise:
// the frame's grant cuts it further wherever the window cannot pay for six.
const maxQueuedRows = 3

// bandFrame is the band's two blank framing rows, one above the group and one below. They belong to
// the band (layout.md), so they are part of what it spends its row grant on.
const bandFrame = 2

// bandPlan is the band slot's share of the frame's rows ([Model.frameRowPlan]): the staged rows it
// draws, the rows it is holding back — which its one "… N more queued" marker states — and whether
// the skill-suggestion row is granted the closing row of the group (suggestband.go, ADR 0061). Two
// surfaces share one plan because they share one block on the screen: the hint is about the draft
// and the staged rows are about what is already sent, and stacking them as separate bands would
// frame the same two rows twice.
type bandPlan struct {
	shown  int
	hidden int
	hint   bool
}

// height is the rows the band occupies: its two framing rows, the staged rows it seats, and the
// marker row when it is holding any back. A band with nothing to show, nothing to count and no hint
// is not drawn at all — no rows, and no frame either.
//
// The hint row costs nothing beside a staged queue: it takes the LOWER framing row's place rather
// than adding one, so the group still closes on a full-width band row directly above the input box
// (layout.md). On its own it is the whole band — the upper framing row and the hint row under it —
// which is the two rows bandFrame already counts.
func (b bandPlan) height() int {
	if b.shown == 0 && b.hidden == 0 {
		if !b.hint {
			return 0
		}
		return bandFrame
	}
	h := bandFrame + b.shown
	if b.hidden > 0 {
		h++
	}
	return h
}

// bandShape spends a row budget on n staged messages and, when hints is true, on the one
// skill-suggestion row above the box. The NEWEST staged rows are the ones kept, capped by the band's
// own taste (maxQueuedRows) and then by the budget; whatever is left over is counted on a marker
// row, which costs one row more than the content it describes — so the marker outranks the rows it
// is describing, and a grant that seats one row spends it on the count rather than on one of five.
// Under three rows there is no honest band left (its frame, one row and a marker do not fit), so it
// is not drawn at all and the status line's "N queued" readout carries the count instead.
//
// The hint gives way FIRST, before any staged row: a staged message is a fact the human put there
// and a hint is advice, so the queue takes its rows out of the budget and the hint is offered only
// what the plan can still pay for. Beside a seated queue that price is zero — the hint row takes the
// lower framing row's place (bandPlan.height) — so a queue that is itself shedding rows loses
// nothing by the hint being there. What it is never offered is a budget the QUEUE asked for and did
// not get: a window too short to seat the staged rows is too short to spend on advice about the
// draft instead.
func bandShape(n, budget int, hints bool) bandPlan {
	var plan bandPlan
	if n > 0 && budget >= bandFrame+1 {
		shown := min(n, maxQueuedRows, budget-bandFrame)
		if shown < n {
			shown = max(0, min(shown, budget-bandFrame-1)) // the marker takes a row of the band's own
		}
		plan = bandPlan{shown: shown, hidden: n - shown}
	}
	if !hints || (n > 0 && plan.height() == 0) {
		return plan
	}
	if withHint := (bandPlan{shown: plan.shown, hidden: plan.hidden, hint: true}); withHint.height() <= budget {
		return withHint
	}
	return plan
}

// renderPendingInterjections draws the staged rows shown directly above the input box, as one band:
// faint ⧖ lines in delivery order (oldest first, newest nearest the box), each indented into the
// body column and painted edge to edge on black, framed by one blank band row above and one below
// so the group separates from the chrome it sits between. It returns "" when nothing is queued —
// no queue, no band, no frame — so View treats it exactly like the dropdown slot. The lower framing
// row is the one thing it may not draw: the skill-suggestion row takes that row's place when the
// frame granted it (bandPlan.hint), so the two surfaces read as one block rather than as two
// framed strips stacked on each other.
//
// How many of those rows it draws is the FRAME's call, not the queue's (bandShape): the band is one
// of the surfaces sharing the viewport with whatever pane is open, and on a window that cannot seat
// both it is the band that gives way — a passive reminder, against a pane the human is acting on.
// Rows the budget drops are counted in the very same "… N more queued" marker the cap's are, one
// wording for one fact; and a window with no rows at all for the band leaves the count to the status
// line's "N queued" readout, which is in every frame the band could have been in — and which is
// composed TO the window's width so that a narrow one sheds the activity phrase around the count
// rather than the count off the end of the row ([Model.statusLeft]).
func (m Model) renderPendingInterjections() string {
	if m.stagedRowCount() == 0 {
		return ""
	}
	band := m.frameRowPlan(m.openPanes()).band
	if band.height() == 0 {
		return ""
	}
	rows := make([]string, 0, band.height())
	rows = append(rows, m.queuedRow(""))
	if band.hidden > 0 {
		rows = append(rows, m.queuedRow(bodyIndent+fmt.Sprintf("… %d more queued", band.hidden)))
	}
	bodies := m.stagedRowBodies()
	for _, body := range bodies[len(bodies)-band.shown:] {
		rows = append(rows, m.queuedRow(bodyIndent+m.th.glyphs.interject+" "+body))
	}
	// The closing framing row, unless the skill-suggestion row has been granted it: the two
	// surfaces share ONE block above the box, so the group closes on the hint instead and
	// [Model.renderSkillHints] paints that row (suggestband.go).
	if !band.hint {
		rows = append(rows, m.queuedRow(""))
	}
	return strings.Join(rows, "\n")
}

// queuedRow renders one line of the staged-row band: clipped ANSI-aware to the window so a long
// message never breaks the chrome's layout (the statusLine posture), then padded with spaces
// back out to that same width and styled as a whole. Text, indent, and pad alike therefore carry
// the black background, so the row reads as one solid bar instead of leaving the terminal's own
// background showing past the text — the statusLine posture. A "" text renders a blank band row.
//
// Both the clip and the pad go through m.th.measure, the package's width authority (width.go),
// because this row is composed TO the window width and then painted: measuring it in a method the
// painter is not on puts the bar's right edge a cell off the frame's on any row carrying VARIATION
// SELECTOR-16, and cutting in a different method than it measured in is that same defect one step
// later (ADR 0030 §3).
func (m Model) queuedRow(text string) string {
	w := max(1, m.width)
	line := m.th.measure.Truncate(text, w, "…")
	if pad := w - m.th.measure.Width(line); pad > 0 {
		line += strings.Repeat(" ", pad)
	}
	return m.th.queuedText.Render(line)
}

// stagedRowBodies is every row of the band in paint order: the staged messages first, oldest to
// newest, then the queued commands below them, oldest to newest — so a queued command is always
// the row nearest the box, the one Backspace takes back first (popDeferredCommand). A queued
// command's row names itself as one, because a bare "/verb" reads like a skill token, and the band
// is the one place on screen that says the line is waiting to RUN rather than to be sent.
func (m Model) stagedRowBodies() []string {
	bodies := make([]string, 0, m.stagedRowCount())
	for _, it := range m.pendingInterjections {
		bodies = append(bodies, m.queuedRowBody(it))
	}
	for _, parsed := range m.deferredCommands {
		bodies = append(bodies, queuedCommandRow(parsed))
	}
	return bodies
}

// queuedCommandRow is what a queued command's band row says: the line it will run, labelled.
func queuedCommandRow(parsed parsedInput) string {
	return "queued command: " + commandLine(parsed)
}

// queuedRowBody is what one staged row says. A row waiting for the MODEL says the message and
// nothing else — the band sits above the box the human typed it in, and there is only one place it
// could be going. A row addressed to a child says where it is going first, because with several
// runs live (ADR 0039) and a view that can be left the moment the message is queued, the row is the
// only thing on screen that still knows which delegation it belongs to.
//
// The name is read at PAINT rather than captured at staging, so the label and the breadcrumb over
// the same run are one string: a delegation the reader has since backed out of is still named the
// way the /usage pane and the trail name it ([Model.runLabel]).
func (m Model) queuedRowBody(it queuedInterjection) string {
	text := queuedRowText(it.raw)
	if it.spawn == "" {
		return text
	}
	return "queued for " + m.runLabel(it.run) + " — " + text
}

// queuedRowText flattens one staged row's raw text to a single line: the band is chrome, not
// content, and a queued message may well be multi-line — one row per staged message is what the
// cap counts. The message itself is untouched — this is only how the waiting row is previewed.
func queuedRowText(raw string) string {
	return strings.Join(strings.Fields(raw), " ")
}

// queuedWaveHint is what the queued readout adds while a staged message is waiting out a sub_agent
// group's queued members ([Model.waitsForWave]): when it will land, and the key that sends it now
// instead (ADR 0025, amended 2026-10-05).
const queuedWaveHint = "after the wave · ctrl+g sends now"

// queuedSegment is the status line's "N queued" readout, rendered whenever anything is waiting to
// go out — including at idle, where a queue held over from a stop or an error must keep saying so.
// It counts both kinds of staged row, the messages and the queued commands (stagedRowCount): the
// band it stands in for on a short window seats both. While a staged message waits for a sub_agent
// wave it adds [queuedWaveHint], so the human learns the message is not cutting the wave short and
// how to make it. afterPhrase asks for the " · " separator, for the states whose slot already
// carries words.
func (m Model) queuedSegment(afterPhrase bool) string {
	n := m.stagedRowCount()
	if n == 0 {
		return ""
	}
	text := fmt.Sprintf("%d queued", n)
	if m.waitsForWave() {
		text += " · " + queuedWaveHint
	}
	if afterPhrase {
		text = " · " + text
	}
	return m.th.statusBar.Render(text)
}

// waitsForWave reports whether a staged message is waiting out a sub_agent wave: the open Turn's
// delegation group still has members queued behind the cap (transcript.inFlightFanOut), and the
// staged messages for the human's own conversation are all ordinary ⏎ rows. One now row among them
// answers false — it raises the pre-emption seam, so the queued members are skipped rather than
// waited for and "after the wave" would be untrue. A child's row and a queued command never wait
// for this group, so they neither raise the hint nor cancel it.
func (m Model) waitsForWave() bool {
	if _, queued, ok := m.transcript.inFlightFanOut(); !ok || queued == 0 {
		return false
	}
	waiting := false
	for _, row := range m.pendingInterjections {
		if row.spawn != "" {
			continue
		}
		if row.now {
			return false
		}
		waiting = true
	}
	return waiting
}
