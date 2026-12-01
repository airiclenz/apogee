package tui

import (
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
)

// The run view: the stack of open views, the two moves between levels, and the one key that walks
// back up (ADR 0063).
//
// A delegation has two shapes and no third: the collapsed row it wears in the conversation, and
// THIS — the whole transcript slot given over to that one run, painted rooted at it
// ([transcript.setRoot], render.go) under the breadcrumb naming the way back. Expanding a framed
// run opens the view instead of flipping a rail open in place ([Model.openRunAt] is the redirect
// both reaches funnel through, mouse.go), and esc or a click on the breadcrumb leaves it.
//
// The stack is what makes "one level up" mean something inside a nested delegation: each level
// remembers where the level BELOW it was parked, so backing out of a child lands the reader on the
// row they opened it from rather than at the tail of a conversation they had scrolled up in.

// runView is one open level of that stack: the run it is rooted at, the workflow stage when the
// level is a stage view rather than a run's, and the scroll position of the level BELOW it — the
// offset and follow-the-tail flag the transcript had when this view opened, handed back when it
// closes.
//
// A STAGE level ([Model.openStageAt]) lists one workflow stage's item runs and is not a run: its
// ref is the run its workflow block stands in — the level beneath's own run, the zero ref for a
// Recipe the human launched — and stage names the block and the stage. The zero stage is "no
// stage", so a level built as runView{ref: …} is the run view it always was.
//
// Four plain fields, riding the value-copied Model (ADR 0011).
type runView struct {
	ref      runRef     // the run this level paints; at a stage level, the run its workflow stands in
	stage    stageLevel // the workflow stage this level lists; the zero value on a run's level
	yOffset  int        // where the level below was scrolled to when this one opened
	detached bool       // …and whether it was following the tail there
}

// stageLevel names the workflow stage a stage view lists: the workflow block, by the call it
// records (domain.WorkflowPhaseEvent.Call), and the stage's place in the block's stage list, stored
// one up so the zero value is no stage at all. The block is found in the run the level's ref names
// ([stageBlockAt]), so a call alone never has to be unique across runs.
//
// A block replayed from a record is named by its entry index as well: a resumed session can run the
// same Recipe under the same call again, and the call alone would then name the new block. The
// replayed entries are the head of the list and nothing is ever placed among them, so the index
// holds for the session.
type stageLevel struct {
	call  string // the workflow block's call
	place int    // the stage's place in the block's stage list plus one; 0 is no stage
	block int    // a replayed block's entry index plus one; 0 for a live block, found by its call
}

// isStage reports whether s names a stage at all.
func (s stageLevel) isStage() bool { return s.place > 0 }

// index is the stage's place in its block's stage list.
func (s stageLevel) index() int { return s.place - 1 }

// stageLegendFormat is what the empty box says at a stage level: the stage is a list of runs, not a
// run, so the box takes no message there — an item is opened to be messaged — and esc is the way
// out. stageMessageNoteFormat is the flash a ⏎ there gets instead of a send.
const (
	stageLegendFormat      = "stage %s · read-only · esc back"
	stageMessageNoteFormat = "stage %s is not a run — open one of its items to message it"
)

// viewedRun is the run the human is LOOKING at: the delegation whose view is open, or the zero
// runRef for the top-level conversation. It is the status line's subject (statusLeft) as much as
// the paint's root, so the row speaks for the run on screen rather than for the session.
//
// At a stage level it is the run the stage's workflow block stands in — the conversation, for a
// Recipe the human launched. A stage is not a run, so the readers that speak for one run (the status
// line, the thinking pane's scope, /inspect's scope) speak there for the run the workflow belongs
// to, which is the run driving the stage's items; the readers that ADDRESS a run ask
// [Model.viewedChild], which answers none at a stage level.
func (m Model) viewedRun() runRef {
	if len(m.viewStack) == 0 {
		return runRef{}
	}
	return m.viewStack[len(m.viewStack)-1].ref
}

// viewedStage is the workflow stage the open level lists, and the zero value everywhere but a stage
// level.
func (m Model) viewedStage() stageLevel {
	if len(m.viewStack) == 0 {
		return stageLevel{}
	}
	return m.viewStack[len(m.viewStack)-1].stage
}

// inRunView reports whether any view is open — a run's or a stage's.
func (m Model) inRunView() bool { return len(m.viewStack) > 0 }

// inRunScope reports whether the level on screen speaks for one delegation rather than for the
// conversation: a run view, or a stage level whose workflow stands inside one. It is what the panes
// that scope their records to a run ask (/inspect, the thinking pane), so a stage level opened from
// the conversation scopes them exactly as the conversation does.
func (m Model) inRunScope() bool { return !m.viewedRun().isTop() }

// viewedChild is the HEAD of the run the human is looking at — the sub_agent call block the view
// was opened from — and whether there is one at all. It is [Model.viewedRun] resolved to the entry
// that answers for the run: its name, and its lifecycle.
//
// It answers false at the top level, at a stage level — a stage is not a run, so there is no child
// on screen to message, stop or gauge — and for a view whose head the transcript no longer holds — a
// frame between a session reset and [Model.reseatViewStack], which the paint already degrades to
// the whole conversation ([transcript.paintRoot]). Every caller here treats that as "no child to
// address", which is the same answer the top level gives.
func (m Model) viewedChild() (entry, bool) {
	if !m.inRunView() || m.viewedStage().isStage() {
		return entry{}, false
	}
	return runHead(m.transcript.entries, m.viewedRun())
}

// viewedStageName is the name of the stage the open level lists, and "" where it lists none or its
// block is gone.
func (m Model) viewedStageName() string {
	stage := m.viewedStage()
	at, ok := stageBlockAt(m.transcript.entries, m.viewedRun(), stage)
	if !ok {
		return ""
	}
	return m.transcript.entries[at].workflow.stages[stage.index()].name
}

// childPhase is a delegation's life as the PROMPT BOX needs it: three states, because the box has
// three different things to say about them. It is a projection of the two facts the transcript
// keeps — the phase its child reported and the call/result pairing (entry.phase, entry.done) — read
// through the display's own settled question for each end of that life, so the box, the row and the
// status line cannot come to disagree about whether a run is over.
type childPhase int

const (
	childScheduled childPhase = iota // announced, and no worker has dequeued it yet (ADR 0039)
	childRunning                     // a child is driving Steps behind it — the one phase that takes a message
	childOver                        // its report is in hand
)

// childPhaseOf reads that projection off a run's head. Over is asked FIRST and by
// [subAgentReported] rather than by the phase alone: a replayed record carries no phases at all
// (they are view-only and unpersisted, transcript.go), so a resumed session's delegations would
// otherwise every one of them read as "has not started".
func childPhaseOf(head entry) childPhase {
	switch {
	case subAgentReported(head.painted()):
		return childOver
	case head.phase == domain.SubAgentStarted:
		return childRunning
	}
	return childScheduled
}

// runLabel names run, the way every other surface that names one does ([usageAgentName]): the short
// name its call carried, else the task's first line, else the constant. A run the transcript holds
// no head for falls back to that same constant, so a notice worded about a run reads as something
// rather than as a hole in the sentence. At a stage level its callers ask it of [Model.viewedRun] —
// the run the workflow stands in — and only where [Model.inRunScope] says that is a delegation.
func (m Model) runLabel(run runRef) string {
	if head, ok := runHead(m.transcript.entries, run); ok {
		return usageAgentName(head)
	}
	return usageAgentFallback
}

// legend is what the empty box invites, derived from the Model as it stands at paint (inputView
// sets it on the frame's local copy of the widget — ADR 0011). Nothing stores it: the lifecycle
// transitions, the two view moves and the events that move a child's phase or name all change what
// the box should say, and a value set on one of them was one transition away from being stale —
// the three-event re-derivation fold.go used to carry existed to chase exactly that. Read per
// frame, the legend can never be a phase behind the run it names or a transition behind the state.
//
// The state decides first, because two of them BORROW the box. While an ask stands the box is the
// question's and ⏎ SENDS the answer (ask.go), so it wears the idle legend; while an approval stands
// the pane's rows own the keys and the worker is still in flight, so it keeps the running legend.
// Neither consults the view: the keys mean what the pane says they mean — esc CANCELS there,
// because the view's claimant deliberately steps aside for both states ([Model.runViewOwnsEsc]),
// and the child legend's "esc back" would contradict the pane's own row one line above it. The
// yield is that claimant's gate read back — the two DECISION states, not "everything that is not
// live": at errored esc still walks up, so the box there goes on naming the child. The other three
// states hand their own invitation — ⏎ queues while a worker runs, sends at idle and errored — to
// [Model.legendFor], which lets an open run view outrank it.
//
// A watch outranks all of it: the box reads `watching <title> · read-only · esc back` whatever the
// watched run is doing and whichever of its run views is open, because nothing typed here reaches
// that run (watch.go).
func (m Model) legend() string {
	if m.watch.isActive {
		return m.watchLegend()
	}
	switch m.state {
	case stateAwaitingAsk:
		return m.idleLegend()
	case stateAwaitingApproval:
		return runningPlaceholder
	case stateRunning:
		return m.legendFor(runningPlaceholder)
	default:
		return m.legendFor(m.idleLegend())
	}
}

// legendFor picks between top — the legend the conversation's own state earns — and the viewed
// child's own invitation: while a run view is open the box addresses the child on screen
// (ADR 0063), so it names that run, by that run's lifecycle and under the name it wears in THIS
// frame. Only [Model.legend] calls it, and only from the states in which the view owns the box.
//
// A stage level is not a run and takes no message, so its box says so, naming the stage.
func (m Model) legendFor(top string) string {
	if m.viewedStage().isStage() {
		return fmt.Sprintf(stageLegendFormat, m.viewedStageName())
	}
	head, ok := m.viewedChild()
	if !ok {
		return top
	}
	return childLegend(usageAgentName(head), childPhaseOf(head))
}

// openRunAt opens the run view for the delegation headed by entries[index], reporting whether that
// entry was a run to open at all. It is the REDIRECT: every reach that used to flip a delegation's
// rail open asks here first ([Model.toggleBlockAt], and the block cursor's ⏎ through it), so the
// keyboard and the mouse cannot come to disagree about what expanding a delegation means.
//
// The predicate is the framing rule evaluated as if the head were already open: a run with entries
// behind it, or one that has not reported yet (subAgentReported — its finished phase, or its paired
// result). The second half is what lets a child be opened BEFORE its first entry lands — a
// delegation announces itself a beat before it says anything, and a reader who clicked it then must
// not get an inline rail that the view would replace a moment later. A delegation that is over and
// left nothing behind it (refused at the depth bound, faulted before its first event, skipped for a
// queued message) is not a run: it keeps the ordinary block's inline toggle, as does the ✦ Sub-agent
// umbrella, whose click is its own kind (targetUmbrella). "Over" is read through the finished phase
// as well as done, because in a fan-out a skipped member's phase lands long before its group's
// results burst and pair it — a head asked by done alone would open an empty view in that gap.
//
// The one run that is NOT a run to open is the one already on screen. A rooted paint spends its
// root's head on the header and on the task row beneath it, and marks that row for the head like any
// other foldable prompt (render.go) — so a view whose child was handed a task too tall to fit has a
// click surface, inside itself, naming itself. Asked without this guard the redirect would answer
// yes and push a SECOND level of the run already open, leaving esc to be pressed twice to leave one
// view. Refusing is only half the answer, though: that row is not asked here at all, because the
// rooted paint marks it targetTask rather than targetHeader — so activating it folds and unfolds
// the task by the view's own state ([transcript.setTaskExpanded]), which is what its see-more
// marker advertises, and never re-opens the run.
func (m Model) openRunAt(index int) (Model, bool) {
	ref, ok := m.runOpenableAt(index)
	if !ok {
		return m, false
	}
	return m.openRun(ref), true
}

// runOpenableAt is [Model.openRunAt]'s question without its move: the run entries[index] heads,
// and whether opening it would push a view. The side panel's hover asks it (sidepanel.go), so the
// pointer shape promises a sub-agent row's click exactly where the click would open its run.
func (m Model) runOpenableAt(index int) (runRef, bool) {
	if index < 0 || index >= len(m.transcript.entries) {
		return runRef{}, false
	}
	head := m.transcript.entries[index]
	if !head.headsRun() {
		return runRef{}, false
	}
	// The refs are compared WHOLE rather than by spawn id: at the top level the viewed run is the
	// zero ref, which no head's ref can equal — a run's entries stand one level below the call that
	// opened them, so the depth here is never 0 — and an id-only comparison would make an entry
	// carrying no call id match it. The ref carries the head's spawned run id too, so a view opened on
	// one of two siblings whose call ids collide scopes to that sibling alone.
	ref := head.spawned()
	if m.viewedRun() == ref {
		return runRef{}, false
	}
	if subAgentSpan(m.transcript.entries, index) == 0 && subAgentReported(head.painted()) {
		return runRef{}, false
	}
	return ref, true
}

// openRun pushes ref onto the view stack and repaints the transcript rooted at it.
//
// The view opens CLEAN and at the bottom: the block cursor is dropped, because the highlight was
// standing on a line of the conversation that is no longer on screen, and following is re-armed so
// the view lands on the run's latest output — a reader who opened a working child is asking what it
// is doing now (ADR 0063, D5). What the level below was looking at is not lost: it rides the stack
// entry and comes back at [Model.upRun].
//
// The run's own depth is read off its head rather than off the caller — the two agree by
// construction ([transcript.closeRun] builds its ref from exactly this) — so the ref the paint is
// keyed by is the ref the entries carry.
func (m Model) openRun(ref runRef) Model {
	return m.pushView(runView{ref: ref})
}

// pushView pushes level onto the view stack — a run's ([Model.openRun]) or a stage's
// ([Model.openStageAt]) — parking the level below's scroll position on it, and repaints the
// transcript rooted at it. It is the one move in, so both kinds of level open the same way.
func (m Model) pushView(level runView) Model {
	level.yOffset, level.detached = m.viewport.YOffset(), m.detached
	m.viewStack = append(m.viewStack, level)
	m.cursor = blockCursor{}
	m.reroot()
	m.detached = false
	// The box now addresses the child rather than the conversation, and the next frame says so on
	// its own: the legend is derived at paint from the stack this just pushed ([Model.legend]), so
	// the move sets nothing.
	//
	// The repaint is the move's own and stays here, beside refreshViewportAnchored: opening a view
	// is a POSITIONING — following was re-armed above, and this is what lands the view on the run's
	// tail — so a Model handed back from openRun is already standing on the run, rather than on a
	// frame Update's tail has yet to settle (the moved root would miss the frame key and repaint
	// there anyway; a positioning repaint is stated where the move is written, not left to it).
	m.refreshViewport() // geometry: detached = false above is read only by refreshViewport (its GotoBottom onto the run's tail); settleFrame's frameKey and stale-height checks never see the flag
	return m
}

// upRun leaves the topmost view and repaints one level down — the meaning of esc inside a view
// (runViewClaimant) and of a click on the breadcrumb header (targetBreadcrumb). At the top level it
// does nothing at all, which is what lets both reaches ask unconditionally.
//
// The level below is restored to where it was, by the rule the scroll flag already states
// everywhere else: a reader who had scrolled AWAY from the tail gets their offset back, and the
// invariant "detached ⇔ off the bottom" is re-derived from where that landed
// (refreshViewportAnchored takes the same care). A reader who was FOLLOWING gets the tail — which
// is where the conversation has grown to while they were away, not the row the tail stood on when
// they left.
//
// Which of the two it is, is read off the STACK ENTRY rather than off the flag the repaint just
// ran under: the offset still standing when the repaint lands is the VIEW's, and a view taller
// than the level below leaves it past that level's bottom, where refreshViewport clamps it and
// clears the flag — taking the reader's parked offset with it if the restore asked the field.
//
// The block cursor is dropped on the way out for the reason it is dropped on the way in: the
// highlight was standing on a line of the view, and the view is gone.
func (m Model) upRun() Model {
	if len(m.viewStack) == 0 {
		return m
	}
	left := m.viewStack[len(m.viewStack)-1]
	m.viewStack = m.viewStack[:len(m.viewStack)-1]
	m.cursor = blockCursor{}
	m.reroot()
	m.detached = left.detached
	// Whatever the box is addressing now — the level below's own child, or the conversation itself
	// at the top — the next frame says so, by the same derivation the move in relies on (openRun).
	//
	// The repaint stays here for the reason openRun's does: it positions, and the restore right
	// below reads the geometry it produced (SetYOffset against the repainted level, AtBottom).
	m.refreshViewport() // geometry: the restore below reads the repainted level (SetYOffset, floorShortScreenOffset, AtBottom), and the restored detached flag is one settleFrame never sees
	if left.detached {
		m.viewport.SetYOffset(left.yOffset)
		m.floorShortScreenOffset()
		m.detached = !m.viewport.AtBottom()
	}
	return m
}

// reseatViewStack drops every open view whose run the transcript no longer holds, and re-roots the
// paint at whatever level survives. It is the ONE rule the stack lives by across a session
// boundary: a view is a way of looking at entries, so it stands exactly as long as the entries it
// names do.
//
// That makes /clear and /new close every view (their reset empties the list) while /continue and a
// restored session KEEP one whose spawn id the replayed scrollback brings back — the same run, the
// same view, no rule of its own. It is called after the transcript has been re-filled, never
// between the reset and the replay, since a stack judged against an empty list would pop a view the
// replay was about to restore.
//
// A stage level stands as long as its workflow block does, with the stage it names still in the
// block's stage list ([stageBlockAt]); the paint re-roots at whatever level survives, a stage level
// included ([Model.reroot]).
func (m *Model) reseatViewStack() {
	for len(m.viewStack) > 0 {
		if m.levelStands(m.viewStack[len(m.viewStack)-1]) {
			break
		}
		m.viewStack = m.viewStack[:len(m.viewStack)-1]
	}
	m.reroot()
}

// levelStands reports whether the transcript still holds what level paints: its run's head, or —
// at a stage level — its workflow block and the stage.
func (m Model) levelStands(level runView) bool {
	if level.stage.isStage() {
		_, ok := stageBlockAt(m.transcript.entries, level.ref, level.stage)
		return ok
	}
	_, ok := runHeadAt(m.transcript.entries, level.ref)
	return ok
}

// reroot roots the transcript's paint at the level on top of the stack — its run, and its stage
// when it is a stage level — or at the whole conversation when the stack is empty. Every move of the
// stack ends here, so the paint and the stack cannot come to name different levels.
func (m *Model) reroot() {
	m.transcript.setRoot(m.viewedRun())
	m.transcript.setStage(m.viewedStage())
}

// runViewOwnsEsc reports whether esc means "one level up" in this frame — the claimant's own gate,
// and the status line's ([Model.statusRight]), so the key the row advertises is the key the walk
// will actually hand over.
//
// A view must be open, and no pane may be waiting for an answer: the ask box advertises `esc cancel`
// and the approval pane a `Cancel  esc` row, so esc there keeps the meaning those panes promise
// (ask.go, approval.go) and the way out of the view is to answer the question first.
func (m Model) runViewOwnsEsc() bool {
	if !m.inRunView() {
		return false
	}
	return m.state != stateAwaitingAsk && m.state != stateAwaitingApproval
}

// backHint is the wording the view's sticky breadcrumb advertises for its keys in THIS frame, and
// the header's half of the one rule [Model.statusRight] keeps for the status line: the two rows
// advertise the same keys, so neither may name a press the other does not have. While the viewed run
// can still be stopped it is [breadcrumbStopHint] — the way back and `^x` — and once the run is over
// it is the plain [breadcrumbHint], since `^x` then does nothing ([Model.runViewKey]). While a child's
// ask or approval pane stands inside the view esc answers the pane ([Model.runViewOwnsEsc]), and the
// header says nothing rather than promising a way out the key no longer takes; the trail itself
// stays, so the reader can still see where they are.
//
// It deliberately does NOT carry statusRight's stateErrored half. There esc still walks one level up
// — the claimant keeps the key — and only the status slot yields, to name the thing to dismiss; the
// header goes on advertising what the press actually does.
//
// The long form is only ever the PREFERRED one: each row that paints it gives way to the plain
// [breadcrumbHint] where it does not fit ([fitBreadcrumbHint]).
func (m Model) backHint() string {
	if !m.runViewOwnsEsc() {
		return ""
	}
	if head, ok := m.viewedChild(); ok && stoppable(head) {
		return breadcrumbStopHint
	}
	return breadcrumbHint
}

// runViewKey is the view's whole key contract: esc goes one level up, `^x` stops the run on screen
// (ADR 0086 D5), and every other key falls through untouched — to the block cursor below it in the
// claim order, and to the prompt box below that. Claiming esc is also what keeps the WHOLE-Turn
// cancel out of a view: m.lastEsc never arms while the claimant is open, so esc×2 cannot cancel the
// Turn from inside it (ADR 0063 — back out first); `^x` is the stop a view does have, and it reaches
// that one run alone.
//
// esc steps aside for navigation mode's cursor while it stands in the side panel (ADR 0111): the
// panel is not the view, so the press there leaves the mode alone and the view stays open
// ([Model.blockCursorKey] takes it). A cursor standing on the view's own transcript is still left
// by going one level up.
//
// `^x` needs no confirmation: what it discards is only the rest of one delegation's work, and the
// engine folds what that run had done into the result its parent reads. On a run that is over, or
// one that never learned a run id, it does nothing. The one place `^x` steps aside is a cursor
// standing on a delegation's row — a grandchild's row in the view's transcript, or a side-panel
// sub-agent row (ADR 0111 D3): there the human is pointing at THAT run, so the key is left to
// [Model.blockCursorKey], which stops the row rather than the view. The cursor is resolved as
// [Model.blockCursorKey] will resolve it ([Model.navigation]), so the row stepped aside for is the
// row it stops.
func (m Model) runViewKey(msg tea.KeyPressMsg) (bool, tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		if region, on := m.navigation().standingOn(); on && region == regionPanel {
			return false, m, nil
		}
		return true, m.upRun(), nil
	case "ctrl+x":
		if _, onRow := m.navigation().runHead(); onRow {
			return false, m, nil
		}
		// A stage level views no run, so its zero head stops nothing; stopRun still asks the watch
		// first, so a watched view flashes with or without a run to stop.
		head, _ := m.viewedChild()
		next, cmd := m.stopRun(head)
		return true, next, cmd
	}
	return false, m, nil
}

// stoppable reports whether head is a delegation a stop can still reach: a run head that carries
// the run id the engine addresses it by and has not reported. A pooled delegation still QUEUED for a
// worker is one — the engine settles it without starting it (ADR 0086 D4) — so the answer reads the
// display's own "is this delegation over?" ([subAgentReported]) rather than the running phase alone.
func stoppable(head entry) bool {
	return head.headsRun() && head.spawnRunID != "" && !subAgentReported(head.painted())
}

// stopRun asks the engine to stop head's run, and does nothing for a head that is not [stoppable].
// It is the one stop door both `^x` keys reach (the run view's and the block cursor's), so it asks
// the watch's read-only question ([Model.watchRefusal]) before it looks at the head: a watched run
// is someone else's, and the refusal's flash is what it answers. It is called from the Update
// goroutine, which the seam is written for: StopChild cancels one child's context and returns
// (tui.go, agent/children.go). The frame changes only when the stopped run reports — its row then
// says `stopped by you` — so nothing is folded here.
func (m Model) stopRun(head entry) (Model, tea.Cmd) {
	if flash, refused := m.watchRefusal(); refused {
		cmd := m.showFlash(flash)
		return m, cmd
	}
	if !stoppable(head) {
		return m, nil
	}
	if err := m.eng.StopChild(head.spawnRunID); err != nil {
		// A refusal is the race the frame lost: the run finished — or its report is already being
		// rendered — between the paint that showed it live and this key. Its own finished row is
		// the whole account of how it ended, so the refusal adds nothing to the frame.
		return m, nil
	}
	return m, nil
}

// openStageAt opens what the stage row of the workflow block at entries[index] leads to, reporting
// whether it opened anything — the targetStage half of [Model.toggleBlockAt], which the block
// cursor's ⏎ reaches through as well. Which of three it is, is one predicate ([singleStage]):
//
//   - a stage none of whose items has started (a pending stage, an `ask` stage) opens nothing;
//   - a single stage — one item, one round, one attempt — opens that item's run view directly
//     ([Model.openRunAt]), since a list of one row would be a level that says nothing;
//   - every other started stage pushes a stage level listing its items ([Model.pushView]).
//
// The stage is the row's place in the block's stage list ([lineTarget.stage]).
func (m Model) openStageAt(index, stage int) (Model, bool) {
	entries := m.transcript.entries
	if index < 0 || index >= len(entries) {
		return m, false
	}
	block := entries[index]
	level := stageLevel{call: block.callID, place: stage + 1}
	if block.workflow.replayed {
		level.block = index + 1
	}
	if at, ok := stageBlockAt(entries, block.run(), level); !ok || at != index {
		return m, false
	}
	heads := stageItemHeads(entries, index, block.workflow.stages[stage].name)
	switch {
	case len(heads) == 0:
		return m, false
	case singleStage(entries, index, stage):
		return m.openRunAt(heads[0])
	}
	return m.pushView(runView{ref: block.run(), stage: level}), true
}

// stageBlockAt is where the workflow block a stage level lists a stage of sits: the block standing
// in run under the level's call, whose stage list still holds the level's stage — the replayed block
// at the level's entry index, or else the latest live one. −1 and false where the list holds no such
// block — a level naming no stage, a block a reset took away, one replayed from a record that
// carries no stage list.
func stageBlockAt(entries []entry, run runRef, level stageLevel) (int, bool) {
	if !level.isStage() || level.call == "" {
		return -1, false
	}
	stands := func(e entry) bool { return e.kind == entryWorkflow && e.callID == level.call && e.run() == run }
	if level.block > 0 {
		at := level.block - 1
		if at >= len(entries) || !stands(entries[at]) || !entries[at].workflow.replayed {
			return -1, false
		}
		return at, level.index() < len(entries[at].workflow.stages)
	}
	for i := len(entries) - 1; i >= 0; i-- {
		if e := entries[i]; stands(e) && !e.workflow.replayed {
			return i, level.index() < len(e.workflow.stages)
		}
	}
	return -1, false
}

// stageItemHeads is the indices of the item heads of stage name that the workflow block at entries[at]
// heads, in list order: every attempt of every item, in every round.
func stageItemHeads(entries []entry, at int, name string) []int {
	var heads []int
	block := entries[at]
	for i := at + 1; i <= at+subAgentSpan(entries, at); i++ {
		if e := entries[i]; block.seatsItemHead(e) && e.item.stage == name {
			heads = append(heads, i)
		}
	}
	return heads
}

// singleStage is THE predicate a stage's shape turns on, stated once: the stage at place stage of
// the workflow block at entries[at] is single when its StageStarted counted one item, it has run
// one round, and that item has made one attempt — so exactly one item head stands for it. A single
// stage opens its item's run directly ([Model.openStageAt]) and that run's breadcrumb ends on the
// stage ([headCrumbs]); every other stage is a stage level of its own and its items wear their own
// crumb beneath it. Both the choice and the crumb ask here, so they cannot come to disagree.
func singleStage(entries []entry, at, stage int) bool {
	stages := entries[at].workflow.stages
	if stage < 0 || stage >= len(stages) {
		return false
	}
	row := stages[stage]
	return row.items == 1 && row.round <= 1 && len(stageItemHeads(entries, at, row.name)) == 1
}

// itemBlockAt is where the Recipe's workflow block that seats the item head at entries[at] sits
// ([entry.seatsItemHead]), and false for an item a fan_out card heads — a card has one stage and no
// stage name to add to a trail.
func itemBlockAt(entries []entry, at int) (int, bool) {
	for i := at - 1; i >= 0; i-- {
		if e := entries[i]; e.kind == entryWorkflow && e.seatsItemHead(entries[at]) {
			return i, true
		}
	}
	return -1, false
}

// stageListRow is one row a stage view lists, in paint order: a `round N` sub-header (head −1), or an
// item's row — the head of its latest attempt — with the heads its earlier attempts left, oldest
// first, each painted beneath it as a dim `attempt N` sub-row of its own.
type stageListRow struct {
	round    int   // the round a sub-header names
	head     int   // the item row's head; −1 on a sub-header
	attempts []int // the earlier attempts' heads, oldest first
}

// stageRows lays out the stage view of stage name under the workflow block at entries[at]: its
// items grouped by round, oldest round first, each round headed by a `round N` sub-header when the
// stage has run more than one, and each item — in its place in the stage — one row opening its
// latest attempt, with its earlier attempts under it.
func stageRows(entries []entry, at int, name string) []stageListRow {
	type itemKey struct{ round, index int }
	var keys []itemKey
	attempts := map[itemKey][]int{}
	for _, i := range stageItemHeads(entries, at, name) {
		key := itemKey{round: entries[i].item.round, index: entries[i].item.index}
		if _, seen := attempts[key]; !seen {
			keys = append(keys, key)
		}
		attempts[key] = append(attempts[key], i)
	}
	slices.SortStableFunc(keys, func(a, b itemKey) int {
		if a.round != b.round {
			return a.round - b.round
		}
		return a.index - b.index
	})
	headed := len(keys) > 0 && keys[0].round != keys[len(keys)-1].round
	var rows []stageListRow
	for n, key := range keys {
		if headed && (n == 0 || keys[n-1].round != key.round) {
			rows = append(rows, stageListRow{round: key.round, head: -1})
		}
		heads := attempts[key]
		slices.SortStableFunc(heads, func(a, b int) int { return entries[a].item.attempt - entries[b].item.attempt })
		rows = append(rows, stageListRow{head: heads[len(heads)-1], attempts: heads[:len(heads)-1]})
	}
	return rows
}
