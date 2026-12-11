package tui

// engineHold names one thing that can hold the engine away from the Update loop. Holders are not
// exclusive — a launcher verb can be in flight while a worker runs, a record write can queue
// behind a /bg launch — so the record of who holds the engine is a SET of these bits, never a
// single-valued state.
type engineHold uint16

const (
	// holdWorker: a worker drives the engine — an Exchange runs, or blocks on an approval or an
	// ask_user answer ([Model.busy]).
	holdWorker engineHold = 1 << iota
	// holdActuation: a launcher verb is in flight and the server the engine dials is restarting
	// under it (the actuation latch, ADR 0029).
	holdActuation
	// holdBgLaunch: a /bg launch or a /workflows ^r re-run is reading the Agent off the loop
	// (foldBgStarted releases it). It may stand beside a running Turn: the launch copies what it
	// reads under the Agent's bind lock, so it races no Step, while the worker keeps its own rebind,
	// wake and queueing rules.
	holdBgLaunch
	// holdSessionLoad: a /sessions load is restoring the engine.
	holdSessionLoad
	// holdRecordWrite: a record write or fork is in flight or queued behind one — each snapshots
	// the engine at idle.
	holdRecordWrite
	// holdQuitting: a quit whose exit is deferred to a worker's end or to the closing flush.
	holdQuitting
	// holdPrebound: the session has no engine bound yet ([Model.prebound]).
	holdPrebound
	// holdWatching: the view is watching another session (watch.go), so the engine is parked
	// behind an inert one and nothing idle-only — a wake, a workflow resume, a waiting prompt or
	// adoption pane, a queued command — may act on the parked session until the watch ends.
	holdWatching
	// holdGitAction: a footer git action — fetch, pull, push, sync, switch (its branch listing
	// included) or rebase, chosen from the git actions picker (gitactions.go) — is running off the
	// loop, or waiting for a background fetch to land first. It drives no engine, but what it changes is the workspace the next Turn reads, so a
	// prompt, a wake, a workflow resume and an idle-only command wait for it to land.
	holdGitAction
)

// The hold groups the questions below read. Each is named once so two questions that ask the same
// thing cannot drift apart.
const (
	// holdsOwningEngine are the holds under which the engine or the server it dials belongs to
	// someone else right now: a beat failure says nothing, a config edit could be read mid-run,
	// and no Firing may start.
	holdsOwningEngine = holdWorker | holdActuation
	// holdsTakingAgent are the holds under which a verb driven now would race something reading
	// or driving the Agent — or, for a git action, changing the workspace under it: an idle-only
	// command waits for them.
	holdsTakingAgent = holdWorker | holdBgLaunch | holdGitAction
	// holdsBlockingBgLaunch are the holds a /bg launch or a ^r re-run waits out: another launch still
	// reading the Agent, whose hold would be taken twice, or a git action rewriting the workspace the
	// launched workflow reads. A worker is not among them — the launch reads the Agent under its bind
	// lock, so it starts beside a running Turn.
	holdsBlockingBgLaunch = holdBgLaunch | holdGitAction
	// holdsBlockingRebind are the holds under which Agent.Rebind, idle-only by construction, must
	// be stashed for the boundary rather than applied.
	holdsBlockingRebind = holdsOwningEngine | holdBgLaunch
	// holdsBlockingResume are the holds an idle-only resume or wake waits out: no engine yet, an
	// exit under way, an idle-only operation still in flight (a git action among them), or a watch
	// holding the engine parked.
	holdsBlockingResume = holdPrebound | holdQuitting | holdSessionLoad | holdBgLaunch | holdRecordWrite |
		holdWatching | holdGitAction
	// holdsRefusingExchange are the holds under which no Exchange may open: a session load or a /bg
	// launch is reading the Agent off the loop, a git action is rewriting the workspace the next
	// Turn reads, or a launcher verb is restarting the server it would be sent to (ADR 0029 D5,
	// adr-0029-amend-1123). A human opener refuses with the hold's note; the completion flush and
	// the background-workflow wake wait for its release.
	holdsRefusingExchange = holdSessionLoad | holdBgLaunch | holdGitAction | holdActuation
)

// refusingExchangeOrder is the order refusingExchange names a standing refusing hold in — the
// order an opener's note is chosen in, so two holds at once always answer with the same note.
var refusingExchangeOrder = [...]engineHold{holdSessionLoad, holdBgLaunch, holdGitAction, holdActuation}

// has reports whether every hold in want is in the set.
func (s engineHold) has(want engineHold) bool {
	return s&want == want
}

// hold adds h to the set — the producer taking the engine away from the Update loop.
func (s *engineHold) hold(h engineHold) {
	*s |= h
}

// release removes h from the set — the fold that hands the engine back.
func (s *engineHold) release(h engineHold) {
	*s &^= h
}

// engineHoldSources maps each hold to the Model field (or predicate) it is read from — the one
// place a hold's meaning meets the Model's storage.
var engineHoldSources = [...]struct {
	hold   engineHold
	isHeld func(Model) bool
}{
	{holdWorker, Model.busy},
	{holdActuation, func(m Model) bool { return m.actuation.inFlight }},
	{holdBgLaunch, func(m Model) bool { return m.holds.has(holdBgLaunch) }},
	{holdSessionLoad, func(m Model) bool { return m.holds.has(holdSessionLoad) }},
	{holdRecordWrite, func(m Model) bool { return m.writeBusy || len(m.pendingWrites) > 0 }},
	{holdQuitting, func(m Model) bool { return m.quitting }},
	{holdPrebound, Model.prebound},
	{holdWatching, func(m Model) bool { return m.watch.isActive }},
	{holdGitAction, func(m Model) bool { return m.holds.has(holdGitAction) }},
}

// engineHolds is a snapshot of who holds the engine — the hold set — together with the non-hold
// facts the engine gates also read. It is a value: the questions on it answer for the moment
// [Model.engineHolds] took it, and nothing writes back through it.
type engineHolds struct {
	held engineHold

	// isIdle reports stateIdle. stateErrored is NOT idle here — wake and resume wait for its
	// dismissal — though no worker holds the engine there, so the quiescent question counts it idle.
	isIdle bool
	// isConfirmOpen reports the workflow-boundary stop-or-keep confirm is up.
	isConfirmOpen bool
	// hasInterjections reports a held or staged message is waiting to go out.
	hasInterjections bool
	// hasQueuedCommands reports an idle-only /command typed mid-run is waiting for the next idle.
	hasQueuedCommands bool
	// isModalPaneOpen reports a pane that owns the keyboard is up ([Model.modalPaneOpen]).
	isModalPaneOpen bool
	// isBeatOwed reports a launcher verb has released the latch and no beat sent since has folded
	// (actuation.beatOwed): the server it restarted or stopped is not yet observed, so an automatic
	// opener waits for that beat.
	isBeatOwed bool
}

// engineHolds takes the snapshot the engine gates are asked through: the hold set read from the
// Model's own fields (engineHoldSources) plus the non-hold facts beside it.
func (m Model) engineHolds() engineHolds {
	var held engineHold
	for _, source := range engineHoldSources {
		if source.isHeld(m) {
			held |= source.hold
		}
	}
	return engineHolds{
		held:              held,
		isIdle:            m.state == stateIdle,
		isConfirmOpen:     m.boundaryConfirmOpen(),
		hasInterjections:  len(m.pendingInterjections) > 0,
		hasQueuedCommands: len(m.deferredCommands) > 0,
		isModalPaneOpen:   m.modalPaneOpen(),
		isBeatOwed:        m.actuation.beatOwed,
	}
}

// holding reports whether any hold in group is held.
func (h engineHolds) holding(group engineHold) bool {
	return h.held&group != 0
}

// commandRunnable reports whether parsed's verb may be driven now: every verb while nothing takes
// the Agent, and only the reporting lines (parsedInput.safeWhileRunning) while a worker, a /bg
// launch or a git action does. /bg answers to its own question instead (canLaunchBg): it runs
// beside a worker, and waits — queued — only behind another launch, a git action or a command
// already queued. The name is [Model.commandRunnable]'s (ADR 0027 decision 6).
func (h engineHolds) commandRunnable(parsed parsedInput) bool {
	if parsed.command == bgVerb {
		return h.canLaunchBg()
	}
	return !h.holding(holdsTakingAgent) || parsed.safeWhileRunning()
}

// canRunDeferred reports whether the queued idle-only commands may be drained now: nothing takes
// the Agent, the program is not exiting, no watch has the engine parked, and the stop-or-keep
// confirm is not waiting on an answer.
func (h engineHolds) canRunDeferred() bool {
	return !h.holding(holdsTakingAgent|holdQuitting|holdWatching) && !h.isConfirmOpen
}

// canRebind reports whether an observed rebind may be applied now rather than stashed for the
// boundary that releases the engine.
func (h engineHolds) canRebind() bool {
	return !h.holding(holdsBlockingRebind)
}

// beatMayCount reports whether a failed beat counts toward the offline crossing: not while a
// worker's stream may be holding a single-slot server, nor while an actuation is restarting it.
func (h engineHolds) beatMayCount() bool {
	return !h.holding(holdsOwningEngine)
}

// canEditConfigExternally reports whether an external config edit may be launched now: not while a
// run would read the config mid-flight.
func (h engineHolds) canEditConfigExternally() bool {
	return !h.holding(holdsOwningEngine)
}

// canLaunchBg reports whether a /bg launch or a ^r re-run may start now — a running Turn
// included: no other launch or git action holds (holdsBlockingBgLaunch), and no command is queued,
// so a launch typed behind a queued command runs after it, FIFO (ADR 0025 D10, amended 2026-09-14).
func (h engineHolds) canLaunchBg() bool {
	return !h.holding(holdsBlockingBgLaunch) && !h.hasQueuedCommands
}

// quiescent reports whether nothing this session owns is in flight, the fact the Gate holds a due
// Firing on ([Model.quiescent], ADR 0033). It deliberately ignores the /bg launch and session-load
// holds (ADR 0033 decision 5), and stateErrored with nothing queued counts as quiescent. While
// watching, [Model.quiescent] takes the snapshot over the whole parked session view rather than the
// watched run's, so holdWorker and the two queue facts here answer for this session's own.
func (h engineHolds) quiescent() bool {
	return !h.holding(holdsOwningEngine) && !h.hasInterjections && !h.hasQueuedCommands
}

// canResumeWorkflows reports whether the engine is the loop's to resume workflows on: idle, and no
// hold an idle-only operation waits out.
func (h engineHolds) canResumeWorkflows() bool {
	return h.isIdle && !h.holding(holdsBlockingResume)
}

// canWake reports whether the engine is the loop's to wake: the resume conditions, plus no held
// message (the human's next ⏎ sends it) and no modal pane the human is answering.
func (h engineHolds) canWake() bool {
	return h.canResumeWorkflows() && !h.hasInterjections && !h.isModalPaneOpen
}

// refusingExchange reports the first refusing hold standing (refusingExchangeOrder), the one an
// opener names in its note, and whether any stands.
func (h engineHolds) refusingExchange() (engineHold, bool) {
	for _, hold := range refusingExchangeOrder {
		if h.held.has(hold) {
			return hold, true
		}
	}
	return 0, false
}

// mayOpenExchange reports whether no refusing hold stands, so an Exchange may open as far as the
// holds are concerned.
func (h engineHolds) mayOpenExchange() bool {
	return !h.holding(holdsRefusingExchange)
}

// canOpenWake reports whether a pending wake may open its Exchange now: the wake conditions, no
// refusing hold, and no beat still owed after a launcher verb's release — a /stop-server or
// /unload-model releases the latch while the heartbeat has not yet seen the server gone.
func (h engineHolds) canOpenWake() bool {
	return h.canWake() && h.mayOpenExchange() && !h.isBeatOwed
}

// canRetryFlush reports whether a completion flush a refusing hold turned away may go now: idle,
// something still staged, no refusing hold and no beat owed after a launcher verb's release, no
// worker, exit, watch or missing engine, no stop-or-keep confirm waiting, and no queued command
// still to run ahead of the flush.
func (h engineHolds) canRetryFlush() bool {
	return h.isIdle && h.hasInterjections && h.mayOpenExchange() && !h.isBeatOwed &&
		!h.holding(holdWorker|holdQuitting|holdWatching|holdPrebound) && !h.isConfirmOpen && !h.hasQueuedCommands
}

// canStartMCPDials reports whether an MCP server's dial may start now (mcpreconnect.go): any time
// but an exit. A dial touches no engine — it runs off the loop and only stores its result — so it
// starts mid-Turn and under a watch alike (ADR 0109 decision 3).
func (h engineHolds) canStartMCPDials() bool {
	return !h.holding(holdQuitting)
}

// canFetchGit reports whether the automatic git fetch chain may run ([Model.gitFetchWanted]): not
// while a watch holds the engine parked, since the view then reads another workspace's status and
// the fetch would reach the host's remote for a repository the footer does not show.
func (h engineHolds) canFetchGit() bool {
	return !h.holding(holdWatching)
}

// canSwapTools reports whether finished MCP dials may be committed now — one rebuild and one tool
// swap into the engine: nothing takes the Agent, no session load restores it and no record write
// snapshots it, the program is not exiting, no watch has the real engine parked behind an inert one,
// and an engine is bound to swap into.
func (h engineHolds) canSwapTools() bool {
	return !h.holding(holdsTakingAgent | holdSessionLoad | holdRecordWrite | holdQuitting | holdWatching | holdPrebound)
}

// releaseEngine is the one transition every fold that hands the engine back runs once its own hold
// is released — finishWorker for a worker's Exchange, foldActuationDone for a launcher verb,
// foldBgStarted for a /bg launch, closeWorkflowPrompt for a background prompt's pane. It applies a
// rebind [Model.observeBinding] stashed meanwhile exactly when canRebind holds, so a rebind is
// never driven into an engine a coexisting worker, actuation or /bg launch still holds: with two of
// them at once, the stash lands at the second release (ADR 0024, rebind at a quiescent boundary).
// A no-op when nothing was stashed.
func (m *Model) releaseEngine() {
	if m.engineHolds().canRebind() {
		m.applyPendingRebind()
	}
}
