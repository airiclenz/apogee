package tui

import (
	"sync"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/schedule"
)

// ----------------------------------------------------------------------------
// The program seam (phase-2 detail plan §3 C2/C3)
// ----------------------------------------------------------------------------

// programSender is the narrow, goroutine-safe send the seam needs from the running Bubble
// Tea program: *tea.Program.Send(tea.Msg) satisfies it. Depending on this interface rather
// than the concrete *tea.Program lets a test stub stand in for the program, so the whole
// seam (sink, approver, worker) is provable under -race without a real terminal.
type programSender interface {
	Send(tea.Msg)
}

// ----------------------------------------------------------------------------
// Late binding to the running program (resolves the construction chicken-and-egg)
// ----------------------------------------------------------------------------

// Bridge is the late-bound link between the Agent and the running Bubble Tea program. The
// composition root (cmd/apogee) must install an EventSink (required by apogee.New) and an
// Approver into Config *before* it constructs the Agent — but the program those delegates
// push to does not exist until Run starts it. Bridge resolves that chicken-and-egg: the
// root builds a Bridge, installs its Sink and Approver into Config, constructs the Agent,
// then Run binds the live program once it exists (phase-2 detail plan §3 C2/C3).
//
// The Sink, Approver, Asker, and Presenter share one late-bound programRef, so a single Bind
// wires all.
type Bridge struct {
	prog     *programRef
	sink     *teaSink
	approver *uiApprover
	asker    *uiAsker
	// presenter is nil until SetPresentation installs the host's ladder rungs — which is the
	// "present_document is not registered" contract itself (ADR 0019), not an oversight.
	presenter *uiPresenter

	// mailbox is the live Exchange's interjection mailbox, or nil between Exchanges and under a
	// worker that drives no Exchange (/compact). It is the POINTER the engine's pre-emption seam
	// reads (InterjectionPending), never the Model: the Model is value-copied on every Update
	// (ADR 0011), so nothing on it can be read from another goroutine. The Model registers each
	// box as it installs one (Model.installBox), and nil when the Exchange ends, so the seam never
	// reads a box no worker drains. The mutex guards the pointer alone — the box has its own.
	mailboxMu sync.Mutex
	mailbox   *interjectBox
}

// NewBridge builds an unbound Bridge whose Sink, Approver, and Asker are usable immediately
// as Config delegates. They only need the program once the Agent is stepped, which cannot
// happen before Run binds it — so construction is safe even though no program exists yet.
func NewBridge() *Bridge {
	prog := &programRef{}
	return &Bridge{
		prog:     prog,
		sink:     &teaSink{prog: prog},
		approver: &uiApprover{prog: prog},
		asker:    &uiAsker{prog: prog},
	}
}

// Sink returns the EventSink the composition root installs in Config.Events (C2).
func (b *Bridge) Sink() domain.EventSink { return b.sink }

// Approver returns the Approver the composition root installs in Config.Approver (C3).
func (b *Bridge) Approver() domain.Approver { return b.approver }

// Asker returns the Asker the composition root installs in Config.Asker — the free-text
// ask-user gate (P3.11), late-bound through the same programRef as the Approver.
func (b *Bridge) Asker() domain.Asker { return b.asker }

// SetPresentation installs the host-side presentation ladder (ADR 0019) and, with it, the
// Presenter. The composition root calls it before reading Presenter — the rungs come from config
// (present.auto-open / command / port / host) and from the environment, neither of which the TUI
// reads itself. A host that presents nothing simply never calls it.
//
// It may be called AGAIN, for the life of the session, to swap the ladder: one of those four keys
// committed in the `/settings` pane rebuilds the rungs and re-installs them here (ADR 0037 decision
// 1). The Presenter itself is created once and never replaced, because the engine captured it at
// construction — a second presenter would be a value nothing dispatches to — so a later call moves
// the rungs on the presenter that is already running (uiPresenter.setRungs, which locks).
func (b *Bridge) SetPresentation(p Presentation) {
	if b.presenter == nil {
		b.presenter = &uiPresenter{prog: b.prog, rungs: p}
		return
	}
	b.presenter.setRungs(p)
}

// Presenter returns the Presenter the composition root installs in Config.Presenter, or nil when
// no presentation was installed. Nil is a first-class answer here: it is exactly the contract that
// leaves present_document UNREGISTERED (domain.Presenter), so a headless host never offers the
// model an affordance nobody can honour. The nil is returned explicitly rather than as a typed nil
// pointer, which would satisfy the interface and defeat that check.
func (b *Bridge) Presenter() domain.Presenter {
	if b.presenter == nil {
		return nil
	}
	return b.presenter
}

// setMailbox registers the mailbox InterjectionPending reads: the live Exchange's box, or nil when
// there is none. Called on the Update goroutine wherever the Model installs a box (installBox).
func (b *Bridge) setMailbox(box *interjectBox) {
	b.mailboxMu.Lock()
	defer b.mailboxMu.Unlock()
	b.mailbox = box
}

// InterjectionPending is the composition root's Config.InterjectionPending: true while the
// registered mailbox holds at least one message sent NOW (ctrl+g), so the engine skips the
// delegations of the running group that have not started and the message lands when the running
// ones finish (ADR 0025, internal/agent/dispatch.go). A message staged with ⏎ does not raise it: it
// waits for the whole wave, queued members included (ADR 0025, amended 2026-10-05). It is a
// predicate over the LIVE box — a Backspace pop (withdraw) or the worker's drain takes the now row
// out, and it answers false again — and reads nothing else: no message, no queue, no commit. With no
// box registered (idle, /compact) it answers false.
//
// It is goroutine-safe by construction — the pointer under its own lock, the box under the box's —
// because the engine asks from the dispatching goroutine and, under a fan-out, from the pool workers.
func (b *Bridge) InterjectionPending() bool {
	b.mailboxMu.Lock()
	box := b.mailbox
	b.mailboxMu.Unlock()
	return box.pendingNow()
}

// Bind connects the live program. Run calls it once, before the program processes any
// input that could launch a worker, so every later Emit/Approve reaches a bound program.
func (b *Bridge) Bind(p programSender) { b.prog.bind(p) }

// NotifySchedule carries one scheduler Event into the running program — the value the composition
// root installs as schedule.Config.Notify (ADR 0033). It rides the SAME late-bound programRef the
// Sink's Events and the worker's snapshots travel, which is the whole reason it lives on the Bridge:
// a Firing narrates from the scheduler's own goroutine, and that goroutine needs exactly what a
// worker needs — a send that is safe before the program exists and safe from anywhere afterwards.
//
// It is safe from any scheduler goroutine and from none of the program's own: the send waits
// for the Update loop to take the message (see programRef.send), which is why internal/schedule
// emits every Event off the goroutine that called Add or Stop.
func (b *Bridge) NotifySchedule(ev schedule.Event) { b.prog.send(scheduleEventMsg{Event: ev}) }

// NotifyRouting carries one Sub-agent-server routing change into the running program — the seam the
// composition root's second heartbeat says "delegations are going to the cheap box now" and "they
// are not any more" through (ADR 0045 §4). It is NotifySchedule's twin in every respect that
// matters here: the caller is another goroutine of the root's own (the beat the renderer's cadence
// drives), and it needs exactly what a scheduler goroutine needs — a send that is safe before the
// program exists and safe from anywhere afterwards.
//
// The note is the root's finished sentence rather than a state this package words, because it names
// a `servers:` entry and the model that server bound; see routingNoticeMsg. It is never called from
// Update, for the reason every send here carries (programRef.send).
func (b *Bridge) NotifyRouting(note string) { b.prog.send(routingNoticeMsg{note: note}) }

// NotifyHook carries one Reaction's trouble into the running program — the reporter the composition
// root installs as reactions.Options.Report (ADR 0073 §8). A Reaction that failed, or a queue that
// dropped a firing, is told to the HUMAN and to nobody else: it is never an ErrorEvent, because a
// Reaction subscribed to `error` would then fire on its own failure and loop.
//
// It is NotifyRouting's twin. The note arrives already worded — it names a Reaction the file
// declares and quotes what its command said, both facts of the config and the outside world this
// package deliberately knows nothing about (ADR 0031) — and the fold places it as one EPHEMERAL
// note: a Reaction's failure is a fact about a script that ran once, not something the conversation
// earned.
//
// It is never called from Update, for the reason every send here carries (programRef.send): the
// callers are the Runner's own worker goroutines and, on a queue drop, whichever goroutine emitted
// the Event — never the Update loop, which is why Runner.Replace drains a retired generation in the
// background rather than reporting its drop totals on the caller's goroutine.
func (b *Bridge) NotifyHook(note string) { b.prog.send(hookNoticeMsg{note: note}) }

// NotifyRuntime carries one already-worded line about the host process into the running program —
// the composition root's toolchain probe giving up after its last timed-out `go env` is the caller
// today. It is NotifyHook's twin: the note names host facts this package knows nothing about
// (ADR 0031), the fold places it as one EPHEMERAL note, and the caller is a goroutine of the root's
// own, never the Update loop (programRef.send).
func (b *Bridge) NotifyRuntime(note string) { b.prog.send(runtimeNoticeMsg{note: note}) }

// programRef is a concurrency-safe, late-bound handle to the running program. send runs on
// the worker goroutine (via Emit/Approve); bind runs once on the program goroutine inside
// Run. The atomic pointer makes that hand-off race-free no matter how Bubble Tea schedules
// the worker Cmd, so the seam stays clean under the race detector.
type programRef struct {
	box atomic.Pointer[senderBox]
}

// senderBox boxes the programSender interface so it can live in an atomic.Pointer (which
// needs a concrete pointer element type).
type senderBox struct {
	sender programSender
}

// bind installs the live program. It is called once, inside Run.
func (r *programRef) bind(s programSender) { r.box.Store(&senderBox{sender: s}) }

// send forwards msg to the bound program. Before Bind it is a no-op — which never happens
// in production (Emit/Approve fire only from the worker, launched after Bind) but keeps the
// seam safe to drive in isolation.
//
// It BLOCKS until the program's Update loop takes the message: tea.Program.Send writes to an
// unbuffered channel that only that loop drains. Every caller here is therefore some other
// goroutine — the worker, a scheduler goroutine — and calling it from inside Update would
// hang the program forever, waiting for the loop that is waiting for it. That is not a
// theoretical hazard: internal/schedule guarantees its Notify never runs on the caller's
// goroutine precisely so that creating a Schedule from Update cannot reach here.
func (r *programRef) send(msg tea.Msg) {
	if box := r.box.Load(); box != nil {
		box.sender.Send(msg)
	}
}
