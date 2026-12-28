package tui

import (
	"context"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/present"
	"github.com/airiclenz/apogee/internal/sidepanel"
	"github.com/airiclenz/apogee/internal/skills"
)

// ----------------------------------------------------------------------------
// The Model (phase-2 detail plan §4 P2.2; ADR 0011)
// ----------------------------------------------------------------------------

// uiState is the model's explicit lifecycle state. Every keypress and seam Msg is
// interpreted against it, and it is the single source of truth for what the View renders
// and which keys are live. The four states are exactly those the plan calls for.
type uiState int

const (
	stateIdle             uiState = iota // awaiting input; the worker is not running
	stateRunning                         // a worker drives an Exchange; typing stages an interjection
	stateAwaitingApproval                // a tool call is blocked on the human's decision
	stateAwaitingAsk                     // an ask_user question is blocked on the human's typed answer
	stateErrored                         // the worker returned a loop-level error
)

// The four questions the rest of the package asks of a state. Each is a SET of states, and the SET
// is what the call sites mean: spelled inline, the membership is restated at every site and drifts
// the day a sixth state arrives. Naming them here does nothing else — the enum stays a bare int,
// and the state↔payload invariants (pending in approval, pendingAsk at the ask) stay at their
// reads, where the pairing has to be visible. A site that asks about ONE state still says so.

// live reports whether the prompt is the human's own to compose in: idle (a message to send) and
// running (one staged as an interjection, ADR 0025). The overlays that ride the input box — the
// picker, the autocomplete dropdown, the prompt recall, the interjection queue — are open in
// exactly these two states, which is the set the package's prose calls "BOTH live states".
func (s uiState) live() bool { return s == stateIdle || s == stateRunning }

// editable reports whether a keypress belongs to the textarea: the two live states plus the
// borrowed answer box at an ask. At an approval and at errored the box is inert — a/d/s and
// Enter-dismiss own the keyboard there. [Model.inputEditable] is this question plus the focus half.
func (s uiState) editable() bool { return s.live() || s == stateAwaitingAsk }

// decisionPending reports whether the run is blocked on the human: an approval menu, or an ask_user
// question. Those two own ↑/↓ and ⏎ for their own rows, so a surface that would swallow either key
// stands down while this holds.
func (s uiState) decisionPending() bool {
	return s == stateAwaitingApproval || s == stateAwaitingAsk
}

// busy reports whether a worker is in flight — running, or blocked on one of the two decisions.
// These are the states in which a free submit is refused and the stop key cancels instead of
// quitting; idle and errored are the two where the worker has unwound.
func (s uiState) busy() bool { return s == stateRunning || s.decisionPending() }

// Model is the Bubble Tea model: a thin renderer over the agent's Events that owns the
// input box, the transcript viewport, and the status line. It holds the narrow [Engine]
// and the display [Options] but no agent logic — it folds the five seam Msgs and
// keypresses into state and renders, and drives the engine only by launching the worker
// (C1/C5; ADR 0011). It is a value type with value-receiver Bubble Tea methods, copied on
// every Update, per the framework's idiom.
type Model struct {
	// Wiring resolved by the composition root and handed in at construction.
	parent   context.Context // the program's context; the worker derives from it (C4)
	eng      Engine
	opts     Options
	sessions SessionHost   // persists the session per-Turn, at idle, and on quit; nil ⇒ off
	notify   func(tea.Msg) // sends a Msg into the running program from the worker goroutine (the per-Turn snapshot)

	// flushEvents empties the teaSink's delta-coalescing buffer (sink.go). The worker calls it the
	// moment each Step returns, so a coalesced token or reasoning delta can never be delivered
	// after the Step that emitted it — see stepToBoundary. Only Run can wire it, because the Bridge
	// owns the sink; it stays nil in the model tests, which inject eventMsg past the sink entirely.
	flushEvents func()

	// registerBox tells the Bridge which mailbox the engine's pre-emption seam reads
	// (Bridge.setMailbox), called with every box the worker value takes and with nil when the
	// Exchange ends — see installBox, the ONE place the worker's box reaches the Bridge. Only Build
	// can wire it, for flushEvents' reason: the Bridge is the composition root's. It stays nil in
	// the model tests that never ask the seam, and installBox skips a nil registrar.
	registerBox func(*interjectBox)

	// diag is the --tui-diag log (diagnostics.go), or nil — which is the normal state, the flag
	// being hidden and off by default. It is held by POINTER because it owns a mutex and an open
	// file, which no value-copied Model may carry by value (the no-copy invariant in doc.go), and
	// every method on it is nil-safe so the observation points below are unconditional lines
	// rather than a branch each. Only Run can wire it, like flushEvents above.
	diag *diagLog

	// Session-record write single-flight (the per-Turn save pipeline AND the /sessions verbs).
	// Every write to the store — Save, Rename, Delete — runs off the Update loop on a Cmd
	// goroutine, and no two of them may overlap: Store.Rename is a read-modify-write of the whole
	// record, so a Save running beside it is rolled back, taking a complete Turn off disk (audit
	// 2026-08-01). writeBusy marks one write in flight; anything scheduled while it runs waits in
	// pendingWrites, which coalesces saves (latest-wins — an older intermediate Turn is superseded
	// by the newer snapshot) and keeps renames and deletes in the order they were asked for.
	// saveFailing tracks the last save's success so only the ok→fail and fail→ok transitions are
	// noted — a save failure must never spam the transcript or interrupt the conversation.
	//
	// pendingWrites is a slice in a value-copied Model, so it is REPLACED and re-sliced, never
	// written through (the pendingRebind posture, ADR 0011).
	writeBusy     bool
	saveFailing   bool
	pendingWrites []recordWrite

	// sessionBrowser is the /sessions history-browser overlay's state (sessions.go): the loaded
	// session metas, the current selection, the current-workspace ⇄ all toggle, and any inline
	// delete-confirm or rename edit. Its zero value is "closed", so it lives inline in the
	// value-copied Model like autocompleteState (ADR 0011). It is driven only at idle.
	sessionBrowser sessionBrowser

	// sessionListSeq numbers the /sessions openings (openSessionBrowser): each stamps its listing
	// with the next value, and foldSessionList seats only the reply of the opening still on screen.
	// It lives beside sessionBrowser rather than in it, so the zeroing that closes the pane never
	// resets it and a reopen never reuses the number of an opening whose reply is still in flight.
	sessionListSeq uint64

	// actuation is the launcher latch (actuation.go, ADR 0029 D5): which blocking launcher verb is
	// in flight, on what, and the channel its narration is pumped back through. Its zero value is
	// "nothing in flight", and everything on it is a plain value or a channel — a reference header —
	// so it copies with the Model like the overlays above (ADR 0011). While it is held, sends and
	// every switching or actuating verb are refused, and a failed beat counts toward nothing.
	actuation actuation

	// undoGeneration is the journal stamp the last `/undo` preview quoted (undo.go, ADR 0051): the
	// proof a following `/undo confirm` hands back so the engine can refuse a step the human never
	// read. The zero value is "no preview stands" — and it needs no special case, because a journal
	// that holds anything to undo has moved past zero, so a cold confirm meets the stale guard and
	// earns a fresh preview rather than a revert. A plain uint64, so it rides the value-copied
	// Model (ADR 0011).
	undoGeneration uint64

	// redoGeneration is the same stamp for `/redo` (undo.go, ADR 0074 decision 6), kept as its own
	// field rather than shared with undoGeneration: one field would let the stamp an /undo preview
	// left standing authorise a `/redo confirm` the human never previewed, since both quote the one
	// journal generation. Separate, a cold `/redo confirm` quotes zero, meets the stale guard and
	// earns a fresh preview — and neither verb has to clear the other's stamp, because any revert
	// moves the generation both are checked against. A plain uint64, so it rides the value-copied
	// Model (ADR 0011).
	redoGeneration uint64

	// picker is the shared single-select overlay's state (picker.go): which offering it lists and
	// which row is highlighted. Its rows are derived at render time from the state they describe —
	// the /model picker reads hb.models live, the /server picker opts.Server — so the value itself
	// is three plain values and its zero value is "closed", the sessionBrowser posture (ADR 0011).
	// It is driven only at idle.
	picker picker

	// workflowsPane is the /workflows view's state (workflows.go): the listing as its last load
	// folded it, which level is on screen, each level's cursor and the item level's rows. Plain
	// values whose zero value is "closed", the picker's posture (ADR 0011). It is driven in both
	// live states.
	workflowsPane workflowsPane

	// settings is the /settings pane's state (settings.go): whether it is open and which config key
	// is highlighted. Its rows are derived at render time from [SettingsHost.Rows], so the value
	// itself is two plain values and its zero value is "closed" — the picker posture (ADR 0011). It
	// is driven only at idle, and it is the frame's one full-height pane (frameRowPlan).
	settings settingsPane

	// usagePane is the /usage report overlay's state (usage.go): whether it is up, and how far the
	// wheel has scrolled its row list. The rows themselves are derived at render time from the folds
	// that already hold the per-agent totals, so the value is the report's own small struct and its
	// zero value is "closed at the top", the settings posture (ADR 0011). It is the one report that
	// does not follow its tail ([reportKind.follows]), so the follow flag it carries is never armed.
	// Unlike the panes above it, it is driven in every state: the verb is whileRunning and the pane
	// reads Model state only.
	usagePane usagePane

	// inspector is the /inspect pane's state (inspector.go): whether the raw-protocol view is up, how
	// far its row list is scrolled, whether it is following the tail of the ring and which rendering
	// ctrl+r left it on. Plain values whose zero value is "closed", the usagePane posture (ADR 0011),
	// and driven in every state for the same reason: the verb is whileRunning and the pane reads Model
	// state only.
	inspector inspectorPane

	// thinkingPane is the /thinking pane's state (thinkingpane.go): whether the plain-reasoning view
	// is up, how far its row list is scrolled and whether it is following the tail. The same plain
	// values under the same posture as its two siblings (ADR 0011) — the rows are derived from the
	// thinking board at render time (thinking.go), so there is nothing here to keep in step with them
	// — and driven in every state,
	// because the verb is whileRunning and the pane reads Model state only. It is a reportPane under
	// its own name rather than an alias of one: nothing else names this pane's state.
	thinkingPane reportPane

	// advicePane is the /advice pane's state (advicepane.go): whether the view of advise firings is
	// up, how far its row list is scrolled and whether it is following the tail. The same plain values
	// under the same posture as its three siblings (ADR 0011) — the rows are derived from the advice
	// board at render time, so there is nothing here to keep in step with them — and driven in every
	// state, because the verb is whileRunning and the pane reads Model state only.
	advicePane reportPane

	// mcpPane is the /mcp pane's state (mcppane.go): whether the report of MCP servers is up and how
	// far its row list is scrolled. The same plain values under the same posture as its four siblings
	// (ADR 0011) — the rows are derived from the MCP fold at render time, so there is nothing here to
	// keep in step with them — and driven in every state, watching included, because the verb is
	// whileRunning and a watch verb, and the pane reads view state only.
	mcpPane reportPane

	// wire is the Inspector's bounded ring: the most recent maxWireRecords halves of an Upstream
	// round-trip, as the fold recorded them (foldWire). Each half carries the wire stream it came
	// from — the run (depth, callID and run id) of the agent that made the call — because the one ring
	// holds every run's traffic interleaved, and that run is what pairs a request to its own reply
	// (hasUnrecordedReply). It sits BESIDE the transcript rather than in
	// it — a wire record is not a conversation entry and must not disturb entry folding — and it is
	// rebuilt rather than appended into, so it rides safely in the value-copied Model (ADR 0011). It
	// is empty on every run that leaves `ui.inspector` off, where the engine emits no WireEvents at
	// all.
	wire []wireRecord

	// The Inspector's second ring, the upstream attempts, is the session view's
	// (sessionView.attempts): each session's attempts fill its own.

	// settingEdits is the journal of every config key this SESSION changed through the settings surface
	// — the fact behind each row's ` *` marker (ADR 0037 decision 8). It lives here rather than on the
	// pane above because its lifetime is the session's and the pane's is one overlay: the human opens
	// and dismisses /settings as often as they like, and a journal that died with the overlay would tell
	// a session running an edited value that nothing had been edited. Only a relaunch clears it, which
	// is what building a new Model is. One entry per key, and the slice is REPLACED rather than appended
	// into (recordSettingEdit), so it is safe in the value-copied Model (ADR 0011).
	settingEdits []settingEdit

	// cfgWatch is the config watcher's own state on this side of the seam: how many re-reads in a row
	// the binary could not make, and whether the transcript has said so (ADR 0041 decision 7). It sits
	// beside the journal above rather than on the pane, for the pane's own reason — the watch runs for
	// the whole session and most of its reports land with no overlay open at all.
	cfgWatch configWatchState

	// promptEditor owns the chat input cluster — the textarea, the autocomplete overlay (+ its
	// skillRegion edge-trigger), the workspace file cache, and the prompt drag-selection
	// (prompteditor.go). It is embedded ANONYMOUSLY so its fields and its
	// self-contained methods promote onto the Model (m.input, m.autocomplete, m.caretTo(...) all
	// resolve through it): the value-copied Model idiom and every existing call site stay unchanged
	// while the input state gains its own home. Model state the editor does not own — theme,
	// width/height, opts, lifecycle — stays on the Model rather than be duplicated onto the editor.
	promptEditor

	// Sub-models (Bubbles widgets). The input textarea lives on the embedded promptEditor above.
	viewport viewport.Model

	// spin is the status-line spinner's animation state — the frame counter and the tick chain's
	// generation (spinner.go); the chain lives while the Model is spinning (spinning). Plain ints in
	// a plain value, so it is safe inside the value-copied Model, and every frame is a pure
	// function of the counter rather than of an RNG handle a copy would share (ADR 0011).
	spin spinnerAnim

	// busySince is when the wait an idle session is holding began — the busy indicator's clock (busy.go,
	// [Model.busyWait]). A string and a time, so it copies with the Model (ADR 0011); Update's tail
	// restamps it whenever the wait's phrase changes and clears it when the wait ends.
	busySince busyClock

	// naming marks a bare /rename's naming call in flight: set where runRename issues it and cleared
	// where its manualTitleMsg folds (foldManualTitle, autotitle.go). The call drives no engine and
	// holds nothing back, so no hold records it; this flag is its one latch, read by the busy
	// indicator (busy.go, [Model.busyWait]). The zero value is "not naming".
	naming bool

	// hb is the upstream heartbeat's state — the tick chain's generation, the offline debounce,
	// and what the last landed beat observed (see heartbeatState). Plain values and one slice, so
	// it is safe inside the value-copied Model (ADR 0011). It stays zero when the Upstream seam is
	// unwired, and every reader treats that zero value as "no monitor, nothing to say".
	hb heartbeatState

	// git is the footer's git state and its two poll chains (gitstatus.go). Plain values, so it is
	// safe inside the value-copied Model (ADR 0011); zero when the git seam is unwired.
	git gitState

	// mcp is the MCP reconnect's count of dials in flight and its commit-wanted latch
	// (mcpreconnect.go). Plain values, so it is safe inside the value-copied Model (ADR 0011); zero
	// when the MCP seam is unwired.
	mcp mcpState

	// Lifecycle. The state the keys route on is the session view's (sessionView.state).
	//
	// worker is the in-flight worker as one value (worker.go): the CancelFunc the stop key calls
	// (C4), the running Exchange's interjection mailbox, and the spinner tick chain's generation,
	// written by its three verbs — start (enterRunning), resume (resumeRunning), finish
	// (finishWorker). The state stays on the session view: it is the machine the keys route on, and
	// the worker exists in three of its four states.
	worker worker
	// pendingDecision is the question this Exchange is blocked on and the payload that rides with
	// it. It is EMBEDDED anonymously like liveStats (sessionView), so m.pending, m.pendingAsk and
	// m.askChecked read exactly as they always did while the three of them gain one owner — and
	// with it the one call that lets go of ALL of them whenever the question closes
	// (pendingDecision.reset, through letGoOfQuestion), rather than a run of assignments a new
	// payload can be left out of.
	pendingDecision
	// askSel is where the ask_user offering's highlight stands while awaitingAsk (D5): the row ↑/↓
	// walk and ⏎ sends, pre-selected on the first choice while the answer box is empty. It is the
	// shared [listCursor] (listsurface.go, ADR 0053) rather than a bare int, so the clamp, the
	// non-wrapping arrows and the "nothing to highlight" −1 are the package's one answer rather than
	// this pane's own arithmetic — eight bytes with no no-copy type, riding the value-copied Model
	// exactly as the int did (ADR 0011).
	askSel listCursor
	// approvalSel is the highlighted approvalMenu row while awaitingApproval: the row ↑/↓ move and
	// ⏎ takes. It resets to its zero value — Allow, the mockup's default — on every incoming request
	// rather than persisting across them, because a menu that remembers where the last decision was
	// left points at Deny for a call the human has not read yet. It is the shared [listCursor]
	// (listsurface.go, ADR 0053), so the clamp and the non-wrapping arrows are the package's own;
	// eight bytes with no no-copy type, riding the value-copied Model exactly as the bare int did
	// (ADR 0011).
	approvalSel listCursor
	// approvalSeq is the decision panes' generation clock: incremented every time an approval
	// request or an ask_user question is folded in, or a latched picker opens — the adoption pane and
	// the two start-up migration offers ([Model.openDecisionLatch]) — carried by that pane's arming tick, and matched when the tick lands so a tick
	// outliving its pane arms nothing (approval.go). It is the spinner's and the heartbeat's gen
	// idiom, and like theirs it lives on the Model rather than on the payload it names — a clock
	// that is reset with the question it timed would hand the next pane a number a tick still in
	// flight already carries. A plain int, riding the value-copied Model (ADR 0011).
	approvalSeq int
	// inputDrainAsked and inputDrainSeen are the decision panes' OTHER clock, and the one its keys
	// really arm on: how many input-drain markers have been asked of the terminal
	// (approvalDrainMarker, approval.go) and how many of their answers have come back. A terminal
	// answers in the order it was asked, so the two counters give every pane a place in the queue
	// (decisionLatch.approvalDrainMark, on the question or on a latched picker) that an answer meant
	// for an earlier pane can never reach.
	// They live on the Model rather than on the question for the same reason approvalSeq does — a
	// clock reset with the question it timed would hand the next pane a number an answer still in
	// flight already carries. Two plain ints, riding the value-copied Model (ADR 0011).
	inputDrainAsked int
	inputDrainSeen  int
	// askDraft holds what was in the input box when an ask_user question BORROWED it: the question
	// empties the box for the answer (D5 pre-selects the first choice on an empty box), and an
	// unsent message the human was part-way through typing is not the question's to throw away.
	// restoreAskDraft hands it back the moment the box stops being borrowed. A plain string, so it
	// rides the value-copied Model (ADR 0011).
	askDraft  string
	lastErr   error     // the error behind stateErrored, shown in the status line
	lastCtrlC time.Time // when the last Ctrl+C armed the quit gesture; zero = disarmed, and a second press while armed quits
	lastEsc   time.Time // when the last Esc armed the stop gesture while busy; zero = disarmed, and a second press while armed stops the worker
	quitting  bool      // a quit whose exit is deferred: to the worker's terminal Msg while busy (C4), else to the closing flush reaching disk (quit)
	// ctrlCGen and escGen number the arms of the two gestures: each arm bumps its counter and
	// stamps the value on the reset tick it schedules, so a tick delivered late for an earlier arm
	// is a no-op rather than clearing the fresher one (and its hint) — the house gen pattern
	// (spinnerTickMsg, heartbeatTickMsg). Plain ints, so they ride the value-copied Model (ADR 0011).
	ctrlCGen int
	escGen   int

	// activityBusy is the last value published through [Options.ReportActivity] — the high-water
	// mark that turns a per-Update reading into a per-TRANSITION report (schedule.go). Its zero
	// value is the truth about a fresh Model: a session at its prompt is not busy, so the first
	// report a listener ever gets is the one that says it started working.
	activityBusy bool

	// The interjection queue — what the human typed while the model worked (ADR 0025). It is
	// kept in two reconciled copies, which is what lets one goroutine own each half: worker.box,
	// the running Exchange's mailbox the worker drains, and the display copy that is the queue of
	// record, the session view's (sessionView.pendingInterjections). The view also holds the queued
	// idle-only commands (sessionView.deferredCommands).
	//
	// interjectSeq mints the rows' ids — a plain counter, incremented on the Update goroutine and
	// never reset, so an id names one row for the life of the process and a delivery report can
	// never be reconciled against a row that merely reused a number. It stays here rather than in
	// the view: a watch parks the view, and a counter the swap carried away would mint an id again.
	interjectSeq int

	// The session's background workflows themselves are the session view's (sessionView.workflows).
	//
	// wakePending says a background workflow has ended since the last wake was tried: the Update
	// tail asks the engine to wake on its finish note at the first idle fold with no idle-only
	// operation in flight, no refusing hold standing, no beat owed after a launcher verb's release
	// and a server to send to (wakeIfIdle), and clears it on that one try.
	//
	// flushPending says a completion flush found a refusing hold standing (exchangeRefusal) and left
	// the staged rows where they were under the hold's note: the Update tail retries the flush at
	// the first fold the hold has released at (flushAfterFold), and clears it there or once nothing
	// is staged any more. Rows held by a stop or a fault never set it — they wait for ⏎.
	//
	// promptPending says a background workflow's prompt may be waiting to be offered: a waiting
	// phase folded, a background pane closed, or an Exchange ended with a dismissed prompt still
	// queued. The Update tail reads the engine's queue at the first idle fold (offerWaitingPrompt)
	// and clears it on that one try.
	//
	// holds records the engine holds no other field already carries (engineholds.go; the rest are
	// derived by engineHolds), each set and cleared through hold/release:
	//   - holdSessionLoad marks a /sessions load in flight — the record is being read off the loop,
	//     and the restore that follows (resumeLoaded) takes the engine at idle — so a wake is held
	//     until it lands, and every Exchange opener refuses or waits (exchangeRefusal).
	//   - holdBgLaunch marks a /bg launch or a ^r re-run in flight (runBg and workflowsVerb set it,
	//     foldBgStarted releases it): the launch reads the Agent off the loop where the idle-only
	//     mutators must not run (StartRecipe's launch-time snapshot), so until it lands a heartbeat's
	//     rebind is stashed (observeBinding), a wake is held (canWake), an idle-only command — a
	//     second /bg among them — is queued rather than run (commandRunnable), and every Exchange
	//     opener refuses or waits (exchangeRefusal). It may stand beside a running Turn, since the
	//     engine copies what the launch reads under the Agent's bind lock: the worker keeps its own
	//     rebind, wake and queueing rules, foldBgStarted's rebind and drain defer to it
	//     (releaseEngine, canRunDeferred), and a completion flush the latch turned away goes once it
	//     is released (flushAfterFold).
	//   - holdGitAction marks a footer git action running or waiting on a background fetch
	//     (startGitAction sets it, foldGitActionDone releases it, gitactions.go): until it lands a
	//     wake and a workflow resume are held, an idle-only command is queued, every Exchange opener
	//     refuses or waits (exchangeRefusal), and a quit defers its exit (quitSession).
	//
	// resumePending says a restored session's background workflows are still to be started from
	// their folders (Engine.ResumeWorkflows): set by a --resume start and by every /sessions switch
	// or /fork that restored a record, and honoured by the Update tail at the first fold that finds
	// the engine bound, idle and on the restored session's scratch directory (resumeAfterFold).
	wakePending   bool
	flushPending  bool
	promptPending bool
	holds         engineHold
	resumePending bool

	// startupWatchRead is the follower's first read of the watch a --resume start of a live session
	// entered at construction (enterStartupWatch, watch.go), for Init to send; nil otherwise.
	startupWatchRead tea.Cmd

	// isPreboundSettingsOwed records that a no-server start's settings pane (openPrebound) waits for
	// the start-up watch to end: a pane up over a watch would take every settings key to a write. The
	// way out of the watch (leaveWatch), or a start the watch refuses (enterStartupWatch), opens it.
	isPreboundSettingsOwed bool

	// adoption is the adoption pane's session state (adoption.go, ADR 0096 §4): the proposed project
	// rules waiting for the next idle fold with nothing else up, and every rule a pane has already
	// raised, so a later config change offers only what is new.
	adoption adoptionState

	// The skill-suggestion band's state (suggestband.go, ADR 0061) — a Driver-side hint about the
	// draft, never anything the model is told about.
	//
	// skillHints is what the band is showing RIGHT NOW: the matcher's answer for the draft as it
	// stood at the last pause in the typing, re-ranked once the draft has been still for
	// skillHintDelay ([Model.foldSkillHintTick]) and nil whenever there is nothing to say — the
	// knob is off, no catalog is wired, a "/" or "@" menu is open, the draft is empty, or it holds
	// too little evidence to name a skill honestly. Each edit drops from it any skill the draft now
	// invokes, at once, without waiting for the re-rank ([Model.scheduleSkillHints]).
	//
	// The band's debounce is ONE pending tick per keystroke burst ([Model.scheduleSkillHints]).
	// skillHintDue is when the rank is owed — skillHintDelay past the last edit — and zero when no
	// rank is owed: a spend, or an edit that cleared the row, drops it. skillHintArmed says a tick
	// is pending, so an edit only moves the due time while one is; skillHintGen numbers the arms,
	// and a skillHintTickMsg carrying any number but the pending arm's is a no-op (the
	// ctrlCGen/flashGen pattern). The pending tick survives a spend: it lands, finds nothing owed,
	// or re-arms for the remainder when an edit after the spend moved the due time on.
	//
	// The slice is a plain reference header and the rest plain values, all safe in the value-copied
	// Model (ADR 0011). The band's spent set lives in the session view (sessionView.spentSkills),
	// which a session boundary resets and a watch parks.
	skillHints     []skills.Suggestion
	skillHintGen   int
	skillHintArmed bool
	skillHintDue   time.Time

	// The quiet clock the stall guard reads is the session view's (sessionView.lastEvent).

	// transcriptSel is the transcript viewport's screen-space drag-selection (mouse.go), anchored
	// in content coordinates into m.lines; the zero value is "no selection". A re-render keeps it
	// exactly while the lines it spans are unchanged (refreshViewport's keep-if-unchanged rule), so
	// it outlives the stream appending below it and drops the moment its own ground moves — its
	// content-anchored coords therefore never index lines that say something else. It and sel never
	// coexist (region arbitration).
	transcriptSel transcriptSel
	// mousePressed is the press latch: true from the moment a left press lands (handleMouseClick)
	// until the release that ends it (handleMouseRelease clears it on every exit). It says "a
	// button is still down", which is NOT what a selection's .active says — that one means
	// "highlight shown" and outlives the release that copied it (mouse.go). handleMouseMotion reads
	// it to tell the two button-less motions apart: the missing release while a press is genuinely
	// in flight (the decoder quirk), a hover otherwise (hoverPointerShape). A plain bool, so it rides
	// the value-copied Model (ADR 0011).
	mousePressed bool
	// dragScroll is the edge auto-scroll of a held transcript drag (mouse.go): where past the
	// transcript's edge the pointer last sat, and the generation of the one tick loop scrolling
	// toward it. Plain values, so it rides the value-copied Model (ADR 0011).
	dragScroll dragScroll
	// panelDrag is a resize drag of the side panel's separator (sidepanel.go): armed by a press on
	// its grip, ended by the release or by a resize that hides the column. Plain values (ADR 0011).
	panelDrag panelDrag
	// panelOpened is the side panel's opened tier (sidepanel.go): the sections the human opened out
	// of the overflow's squeeze, or unfolded, this session. They take rows after the pinned sections
	// and before the auto ones; folding one drops it. Session-only — never written to config — and
	// replaced, never written in place ([withPanelOpened]), so it rides the value-copied Model (ADR 0011).
	panelOpened []domain.SidePanelSection
	// panelMemo is the side panel's paint memo (panelframe.go): every section's body as a frame last
	// painted it and the last parse of each section setting. A pointer built once in newModel,
	// so every by-value copy reaches the one memo (ADR 0011); nil in a bare literal, which paints cold.
	panelMemo *panelMemo
	// seals is the frame's memo of its sealed rows (boxdraw.go): the last frame's row-edge seal of
	// each row carrying a background, so an unchanged chrome row skips the parse. A pointer built
	// once in newModel, so every by-value copy reaches the one memo (ADR 0011); nil in a bare
	// literal, which seals cold.
	seals *sealMemo
	// now is the Model's clock: what time a press on the side panel's grip landed, so two of them
	// close together read as a double-click ([panelDoubleClick], sidepanel.go), and the wall clock
	// the session's clock reads against ([Model.sessionNow], activity.go). Seeded time.Now by
	// newModel; a test overwrites it to stub the gap between two presses, or to advance the clock
	// between two activities. A func value, so it rides the value-copied Model (ADR 0011).
	now func() time.Time
	// clickArmed is the row the POINTER itself highlighted on a boxed pane, and the whole of what
	// lets a click activate one: a pane's click handler latches the row here when it moves the
	// highlight onto it, and activates on the next click only where that click lands on the very row
	// this says it armed (ok && the same pane && the same row). So the first click on any pane
	// highlights and nothing more, whatever the keyboard or the pane's own default left highlighted,
	// and no single click can ever take a decision, load a session or answer a question — two clicks
	// always (owner, 2026-09-06).
	//
	// It is DROPPED wherever the highlight moves by any other means: a keypress (handleKey) and a
	// wheel notch (foldMouseWheel) clear it in those two places and nowhere else, so no pane has to
	// remember to. A stale arm cannot outlive its pane either — every hit test asks openPanes first
	// (popupPaneHit, mouse.go) — and a pane clears it after activating.
	//
	// A plain value, so it rides the value-copied Model (ADR 0011).
	clickArmed clickArm
	// flashGen numbers the flashes set by showFlash (mouse.go); a flashClearMsg clears only the
	// flash whose generation it carries, so a late clear for flash A never takes down flash B.
	flashGen int
	// mouseReasserts counts the mouse-tracking re-asserts sent so far (mousereassert.go), which is
	// the only thing --tui-diag can say about them. A plain int, riding the value-copied Model
	// (ADR 0011).
	mouseReasserts int
	// pointerProbe is where this session's one OSC 22 capability question stands (pointerprobe.go,
	// ADR 0106 §2): unasked, pending, or the verdict kept for the rest of the run. With the
	// ui.pointer-shapes setting it decides the mouse mode View asks for. A plain int, riding the
	// value-copied Model (ADR 0011).
	pointerProbe pointerProbe
	// pointerShape is the pointer shape last written to the terminal (hoverPointerShape,
	// pointershape.go), so a hover writes OSC 22 only when the shape under the mouse changes. The
	// zero value is the default arrow. A plain int, riding the value-copied Model (ADR 0011).
	pointerShape pointerShape
	// pointerShapeWritten says a shape apogee wrote is in force on the terminal: set by the first
	// hover write, cleared by every reset (forgetPointerShape). It — not the zero shapeDefault —
	// decides whether a mouse re-assert says the shape again and whether a release writes the reset,
	// so a session that never wrote a shape writes no OSC 22 byte at all.
	pointerShapeWritten bool
	// notifyTmux says $TMUX was set when the Model was built, so an OSC 9 notification is wrapped
	// for tmux passthrough (notify.go). Read once by newModel; a test sets it.
	notifyTmux bool
	// blurred says the terminal last reported the window unfocused (tea.BlurMsg; View asks for the
	// reports with ReportFocus). The zero value is focused, so a terminal that reports nothing never
	// reads as blurred and a Turn end there never notifies (notify.go).
	blurred bool
	// answeredInExchange says the human answered the conversation's own approval or question
	// earlier in the running Exchange, so the next one that folds finds them at the keyboard and
	// opens without a notification (notify.go). finishWorker clears it.
	answeredInExchange bool

	// sessionView is the session view, whole: the transcript, the boards and the accounting the
	// fold writes, the run state, and the rest of what a session boundary resets — the run views,
	// the pointers over the paint, the naming and the cached boundary (sessionview.go). It is
	// EMBEDDED anonymously (the promptEditor posture), so m.transcript, m.state and m.ctxUsed read
	// exactly as they always did while the fields gain the one owner a watch swaps
	// ([Model.swapSessionView]).
	sessionView

	// Content & layout.
	th            theme // the palette and reusable styles; rebuilt whenever the colour scheme changes (ADR 0040)
	width, height int
	ready         bool // a WindowSizeMsg has sized the layout at least once

	// Last render output, stashed by refreshViewport for View's sticky-header overlay and the
	// mouse: the physical lines the viewport holds, the line range of every user block, and — one
	// entry per line, the zero value where a line is no click target — what each line is to a
	// motionless click (the lineTarget/lineMark vocabulary lives in blocktarget.go; render.go
	// remains the producer). lineTargets is the paint's OWN accounting, carried across rather than
	// re-derived, so a click resolves against exactly the lines that were drawn; it is a plain
	// slice of plain values, so ADR 0011's copy rule needs no exception.
	lines       []string
	userBlocks  []userBlock
	lineTargets []lineTarget
	// pads is the paint's own map of the prompt blocks' ▄/▀ half rows, parallel to lines
	// (renderedTranscript.pads): the rows the block cursor steps past and a short screen's sticky
	// header leaves behind. Stashed beside lineTargets for the same reason — read, never re-derived.
	pads []bool
	// padSeps is the depth of the separator each half row stands in for, -1 elsewhere
	// (renderedTranscript.padSeps): what a copy puts on the clipboard for a half row (padRows).
	padSeps []int
	// paintPartial says the lines are a partial paint's: the transcript's tail window alone
	// (renderedTranscript.partial, [transcript.tailView]). stickyPrompt is the prompt that paint
	// handed the sticky-header path (renderedTranscript.stickyPrompt), and the zero value on a full
	// paint: [Model.stickyHeaderSpan] addresses its rows as content lines past the end of lines.
	// Stashed beside the lines they describe, and like them never appended to in place (ADR 0011).
	// paintUnlaidRows is that paint's estimate of the rows it did not lay above its tail
	// (renderedTranscript.unlaidRows), 0 on a full paint: the scroll bar sizes and places its thumb
	// against lines plus this estimate while the paint is partial ([Model.renderScrollbar]).
	paintPartial    bool
	stickyPrompt    handedPrompt
	paintUnlaidRows int
	// canTailPaint lets a cold repaint that follows the tail lay the tail paint alone
	// ([Model.tailPaintApplies], [transcript.tailView]) and finish the rest later
	// ([Model.completePaint], paintdrain.go). newModel sets it beside the paint cache; a test or a
	// benchmark clears it to hold the full paint as its reference.
	canTailPaint bool
	// drain is the chain draining a partial paint into the paint cache a chunk of blocks per message
	// (paintdrain.go): the stash it serves and its sequence number. Update's tail arms it for a
	// partial paint it does not yet serve ([drainAfterFold]). Plain comparable values (ADR 0011).
	drain paintDrain
	// painted is the frame key the lines above were rendered under ([frameKey], paintcache.go):
	// every input of renderView, stashed by refreshViewport beside its output. The end of every
	// Update compares it against the key the model now stands at ([Model.settle]) and lays out on a
	// miss, which is what makes a repaint a CONSEQUENCE of a fold rather than a call each arm has
	// to remember. A comparable struct, so the compare is one `!=`.
	painted frameKey
	// paintedLimit is the widget width those lines were held to (reserveWidgetCells), and
	// paintIndex their block-to-row index (renderedTranscript.index, after the reserve;
	// adr-0040-amend-1210): which rows each block and each other segment of the paint holds, with
	// the separator above it and the seam railJoin read. Together with painted they are what a
	// stream-only repaint splices onto ([Model.splicedPaint]). Stashed beside the lines they describe
	// and only there (refreshViewport), and like the lines never appended to in place (ADR 0011).
	paintedLimit int
	paintIndex   []paintedSegment
	// paintedOrigin is what those lines were laid against beyond the frame key: the root and stage,
	// and the paint cache with its cut count ([paintOrigin]). A repaint re-lays only the blocks whose
	// key moved while it, the widget width and the frame key's layout inputs all stand
	// ([Model.relayBase]).
	paintedOrigin paintOrigin
	// header is the sticky header the PAINT owns rather than the scrollback: the three-row
	// breadcrumb band of a transcript rooted at one run and the blank spacer beneath it
	// (renderedTranscript.header, render.go), and the zero value while
	// the whole transcript is on screen. It takes the overlay slot outright when it is there — inside
	// a run view the breadcrumb is the only header, and the paint registers no user block beside it.
	header userBlock
	// spans is the geometry of the frame a pointer gesture was aimed at: where each boxed overlay of
	// the transcript-side slot landed, published onto the pre-gesture snapshot ([Model.withFrameSpans])
	// so every rectangle the gesture asks for is a READ of one composition rather than a composition
	// of its own. The zero value carries no frame and composes on demand ([Model.frameSpans]). A bool
	// and a fixed-size array of plain ints, so it rides the value-copied Model with no exception to
	// ADR 0011's copy rule.
	spans frameSpans
	// panelSnap is the side panel's horizontal geometry of that same frame, published beside spans
	// onto the pre-gesture snapshot only ([Model.withFrameSpans]), so a click's or a hover's panel
	// hit-test reads one geometry ([Model.panelHitAt]). The zero value derives it on demand.
	panelSnap panelSnap
	// watch is watch mode's slot (watch.go, ADR 0103 decision 5): while isActive, m.eng is the inert
	// engine and the watcher's own engine and session view are parked here. Plain values only, so
	// it rides the value-copied Model under ADR 0011's copy rule.
	watch watchState
}

// liveStats is the reading the status line takes off the engine's UsageEvents for the conversation
// that is live RIGHT NOW (server token accounting, folded in foldStats): ctxUsed is the latest
// top-level (Depth 0) total-token count, driving the context-usage gauge; genStart marks when the
// current Turn began producing output (set on its first depth-0 token OR reasoning chunk, cleared
// on a re-stream or once usage lands); tokPerSec is the last completion's throughput — the server's
// completion tokens, reasoning included, over that whole window, timed on the session's clock
// ([Model.sessionNow]: the journal lines' own times in a watch).
// A window shorter than throughputWindowFloor is left unmeasured (tokPerSec 0), so the suffix
// renders nothing rather than a number scheduling jitter made up. All four are plain values, so
// the whole group rides the value-copied Model (ADR 0011).
//
// ctxEstimate is an estimate of the conversation's tokens, which the gauge shows prefixed `~`
// while ctxUsed is still 0 — the first line of a session, the Turns after /clear or /compact, a
// foreground recipe whose depth-0 agent reports nothing until it ends, and every Turn on a server
// that omits usage — or while isEstimateNewer says it postdates the reading. It has two sources: the
// engine's estimate of the next request (Engine.ContextEstimate), taken at Turn start
// ([Model.takeContextEstimate]) only while no reading exists; and each depth-0
// domain.ContextEstimateEvent the engine emits after a tool-result append (foldStats), which also
// sets isEstimateNewer, so the gauge moves while a step's results land rather than waiting for the
// next reply. The next non-Maintenance depth-0 reading clears the flag and replaces the estimate on
// the gauge with the measured fill.
//
// Its lifetime is one CONVERSATION, which is what separates it from [Model.usage] beside it: these
// describe the exchange history the engine is still carrying, so the boundaries that discard
// that history WHOLE drop all four together (reset), while the cumulative accounting is the
// session's own running total and outlives any single reading.
type liveStats struct {
	ctxUsed         int
	ctxEstimate     int
	isEstimateNewer bool
	genStart        time.Time
	tokPerSec       float64
}

// reset drops the whole live reading: the gauge goes dark (the estimate with the reading), the
// generation clock stops and the throughput is forgotten. It is what the two session boundaries
// call — /clear (startNewSession) and a /sessions restore (resumeLoaded) — so neither has to keep
// the list of what "the stats fall with the discarded conversation" means in its own body. A
// restore then relights ctxUsed from the record it is reopening; /clear has nothing to reopen at
// and stays at zero. The partial boundaries stay their own line: a compaction zeroes the gauge
// alone — reading and estimate (foldCompactDone) — and the end of an Exchange the generation clock
// alone (finishWorker), because neither of them discards the conversation.
//
// It deliberately does NOT reach [Model.usage]: see the reset sites for the asymmetry that is.
func (s *liveStats) reset() {
	*s = liveStats{}
}

// takeContextEstimate refreshes the `~` gauge's value from the engine while no depth-0 reading
// exists, and leaves it alone once one does (from then on the gauge is the reading's, or the
// estimate a ContextEstimateEvent folded after it — foldStats). It is called
// on the Update goroutine at the three Turn starts — launchExchange, runContinue and wakeIfIdle —
// just before the worker is dispatched, so the idle-only Engine.ContextEstimate never races a Step.
func (m *Model) takeContextEstimate() {
	if m.ctxUsed == 0 {
		m.ctxEstimate = m.eng.ContextEstimate()
	}
}

// pendingDecision is what the human owes an answer to while an Exchange is blocked, and everything
// that rides with the question:
//
//   - pending is the in-flight Approval while awaitingApproval (P2.4 acts on it),
//   - pendingAsk the in-flight ask_user question while awaitingAsk (P3.11),
//   - askChecked the ticked set of a MULTI-SELECT ask_user question: one bool per offered choice,
//     ␣-toggled on the highlighted row, and nil for a single-select question — which has no checked
//     set at all, so every single-select path stays exactly what it always was.
//   - decisionLatch is the decision panes' arming latch (approval.go) — the approval pane's and the
//     ask_user pane's alike, since only one of them stands at a time: it rides here because it is
//     per-QUESTION state, so the one call that forgets the question forgets it too and no dead pane
//     leaves its keys armed for the next one. The generation that WRITES it is not per-question and
//     lives on the Model itself (Model.approvalSeq). A latched picker carries its own copy of the same
//     state (picker.latch), for the same reason.
//
// The state↔payload invariant lives where it always did (finishWorker and the two folds that open a
// question): pending is non-nil exactly in stateAwaitingApproval, pendingAsk exactly in
// stateAwaitingAsk. Grouping them changes none of that — it gives the FORGETTING one call site
// instead of three assignments a fourth payload could quietly be left out of.
//
// Two pointers, a bare []bool, plain flags and the rule field (a [lineEditor], which the /settings
// pane already carries on the Model) — no self-referential no-copy type, so it rides the
// value-copied Model (ADR 0011); the ␣ toggle writes askChecked in place, which is safe because the slice is
// allocated fresh for each question (the askReqMsg fold) and no copy of the Model outlives the
// Update that produced it.
type pendingDecision struct {
	pending    *approvalReqMsg
	pendingAsk *askReqMsg
	askChecked []bool
	// decisionLatch is the question's arming state ([decisionLatch]), embedded so the approval and
	// ask_user paths read and write approvalArmed and its two markers as the question's own.
	decisionLatch
	// ruleEdit is the approval pane's "Always in this project…" sub-step — the rule field and the
	// note a refused save left (approval.go). Per-REQUEST state like the latch above, so the reset
	// that forgets the request closes the field with it.
	ruleEdit projectRuleEdit
}

// decisionLatch is the arming state of ONE latched decision surface — an approval or ask_user
// question (pendingDecision), or a picker its opener latched (picker.latch; adoption.go,
// keymigration.go): whether its deciding keys answer yet, and which drain-marker answer brings them
// to life. It lives on the surface rather than on the Model so the one call that forgets the surface
// — the question's reset, a picker's whole-struct zeroing — forgets its latch too, and no dead pane
// leaves its keys armed for the next one. The generation and the marker queue that WRITE it are not
// per-surface and live on the Model (Model.approvalSeq, Model.inputDrainAsked). Plain values (ADR
// 0011).
type decisionLatch struct {
	// approvalArmed reports whether the open surface's DECISION keys (on an approval pane a/s/d and
	// the ⏎ that takes the highlighted row; on an ask_user pane, and on a latched picker, the ⏎ and
	// the second click that send the answer) are live yet. False from the open until the terminal
	// answers the surface's drain marker — or, on a terminal that answers none, until the
	// approvalArmedMsg that approvalArmBackstop schedules lands — so a keystroke already in flight
	// when the surface appeared cannot answer a question the human has not read (approval.go). Esc is
	// deliberately outside it.
	approvalArmed bool
	// approvalDrainMark is the marker answer THIS surface arms on: its place in the queue of markers
	// the session has asked the terminal for (Model.inputDrainAsked). Zero means no surface is waiting
	// on a marker.
	approvalDrainMark int
	// approvalDrainRelayed records that the surface's first marker has come home and the fold has
	// asked the second, the one whose answer arms it: the first left ahead of the surface's own frame,
	// so it proves only that the frame was written (approvalDrainMarker, approval.go).
	approvalDrainRelayed bool
}

// reset lets go of the question and its payload together — the whole value, so a payload added to it
// later is dropped by the same line that drops these four. Its one caller is the one close every
// question pane takes ([Model.letGoOfQuestion], approval.go) — an answer, a withdrawal, a background
// prompt's close, and the Exchange's own boundary (finishWorker), where a stop or a fault kills the
// question along with the worker that asked it — so no path may leave a dead request or a dead
// checked set standing. The DRAFT the question borrowed the input box from is not in here: handing
// that back is restoreAskDraft's, because it writes the box rather than this value; the same close
// does both.
func (d *pendingDecision) reset() {
	*d = pendingDecision{}
}

// questionOpen reports whether a decision pane — an approval or an ask_user question — is standing,
// which with a latched picker is what the decision latch arms ([Model.latchedSurface],
// [Model.foldInputDrained], [Model.foldApprovalArmed]): the latch is shared by every latched
// surface, so an answer or a tick that finds none of them has nothing to arm.
func (d pendingDecision) questionOpen() bool {
	return d.pending != nil || d.pendingAsk != nil
}

// newModel builds the initial idle Model. parent is the program context the worker derives
// its cancellable child from (so a program-wide shutdown also cancels an in-flight
// Exchange — C4). The input box is focused here, not in Init: Init takes a COPY of the Model
// and returns only a Cmd, so the focus *state* has to be set on the stored widget. The caret it
// is focused for is the real terminal cursor in Options.CursorShape (newPromptEditor).
func newModel(parent context.Context, eng Engine, opts Options, notify func(tea.Msg)) Model {
	th := newTheme(opts.colorScheme())
	// The glyph set is the human's `ui.glyphs`, not the scheme's: newTheme seats the default and the
	// configured set is laid over it here, the posture measure and padPrompts take (theme.go).
	th.glyphs = glyphsFor(opts.UI.Glyphs)

	vp := viewport.New()
	// The transcript viewport does NOT wrap: its rows are 1:1 with the stored lines. The painter
	// already hard-wrapped every line at the width authority (ADR 0030 §7, wrap.go), so a second
	// wrap here would be a second opinion — and it was a DIFFERENT one, because the widget re-measures
	// with ansi.StringWidth (GraphemeWidth) while the painter measures in WcWidth. A full line
	// carrying a VARIATION SELECTOR-16 glyph (⚠️ ✔️ ℹ️ — 1 cell to the painter, 2 to the widget) folded
	// into two screen rows, and every reader of `contentLineAt(row) = YOffset() + row` below it (the
	// sticky header, the anchored refresh, the block cursor, the selection highlight, the mouse's own
	// hit test) then addressed the line one row off. With the wrap off, nothing the painter drew is
	// ever re-flowed and the row map cannot drift. The widget no longer draws those rows at all: it
	// holds blank placeholder lines of the same count and keeps only the scroll state, and View
	// composes the visible body from m.lines itself (refreshViewport, transcriptBody). That
	// composition pads each row in the widget's measure (ansi.StringWidth) and CUTS a row it measures
	// wider than the width — the tail simply gone — so the painter reserves those extra cells and
	// breaks such a line into stored lines itself before View ever draws it (reserveWidgetCells,
	// render.go). The cut stays as transcriptBody's own backstop and has nothing left to cut.
	vp.SoftWrap = false
	// Horizontal scrolling is off with it: the transcript's x-offset stays 0 for the life of the
	// session. A step of 0 disables the viewport's Left/Right keys, its wheel-left/right notches and
	// its shift-wheel together (viewport.go), which is what keeps the clipped right edge from being
	// a place the view can wander to and the mouse's column arithmetic from needing an offset term.
	vp.SetHorizontalStep(0)

	m := Model{
		parent:       parent,
		eng:          eng,
		opts:         opts,
		sessions:     opts.Sessions,
		notify:       notify,
		promptEditor: newPromptEditor(opts.CursorShape, th.surface),
		viewport:     vp,
		th:           th,
		sessionView:  sessionView{state: stateIdle},
		notifyTmux:   os.Getenv("TMUX") != "",
		now:          time.Now,
	}

	// Arm the heartbeat's tick chain when the monitor is wired: generation 1 is the chain Init's
	// first beat belongs to. An unwired seam leaves it at 0 — the generation no beat ever carries,
	// so a stray Msg cannot be folded into a Model that monitors nothing.
	// Init's first beat is in flight from the start, and Init's value receiver cannot record that it
	// issued it, so the mark is seeded here wherever Init's beatCmd will issue one: a requestBeat
	// before that beat lands then waits for it instead of putting a second beat in flight.
	if m.observesUpstream() {
		m.hb.gen = 1
		m.hb.inFlight = !m.prebound()
	}

	// Mark the pointer-shape probe pending when the setting is on at start-up: the query leaves from
	// Init (probeQueryCmd), which has a value receiver and so cannot record that it asked. With the
	// setting off nothing is asked at all (ADR 0106 §3).
	if opts.UI.PointerShapes {
		m.pointerProbe = pointerProbePending
	}

	// Arm the git status chain the same way: generation 1 is the chain Init's first read belongs to,
	// and that read is in flight from Init on, so a Turn end before it lands waits for it rather
	// than starting a second one. Unwired, it stays at 0 and no git ever runs. A --resume start
	// into a watch re-derives the mark (enterStartupWatch): Init's read is then the watched one.
	if m.gitWired() {
		m.git.gen = 1
		m.git.inFlight = true
	}

	// Resolve the root every tool card's paths are printed relative to, before anything can record a
	// call against the transcript (workspacepath.go). It is set on the transcript rather than kept
	// on the Model because the fold that records a call reaches no Model, and reset preserves it —
	// /clear opens a new session in the same workspace.
	m.transcript.ws = newWorkspaceRoot(opts.Workspace)

	// Name the gesture this terminal has for a printed path or URL, once, for the same reasons: the
	// presentation entry that words its hint from it is placed and replayed where no Model is in
	// sight, and /clear runs in the same terminal (present.LinkGesture).
	m.transcript.gesture = present.LinkGesture(os.Getenv)

	// Seed the shared task-list fold from the same Options, for the same reason and with the same
	// preservation: the card is added by a fold that reaches no Model, and /clear keeps the human's
	// preference. The option and the transcript field both spell the key's own "open", so the value
	// crosses as it is — the zero value is the folded card, never a default the seed leans on.
	m.transcript.taskListOpen = opts.UI.TaskListOpen

	// And the shared Tools umbrella fold with its threshold and the auto-collapse switch, the same
	// way and for the same reasons: the paint reads all three off the transcript, and /clear keeps
	// the human's preference.
	m.transcript.toolsOpen = opts.UI.ToolsOpen
	m.transcript.toolsFoldOver = opts.UI.ToolsFoldOver
	m.transcript.toolsAutoCollapse = opts.UI.ToolsAutoCollapse

	// Give the transcript its block-paint cache (paintcache.go). It is built ONCE, here, and lives
	// behind a pointer for the same reason ws is set before the first fold: every by-value copy of
	// the Model has to reach the same one (ADR 0011), and a cache rebuilt per copy would never hit.
	m.transcript.paints = newPaintCache()
	// With the cache standing, a cold repaint that follows the tail may lay the tail paint alone
	// and finish the rest off the critical path (tailPaintApplies, paintdrain.go).
	m.canTailPaint = true

	// And the /thinking pane its wrap memo (thinkingpane.go), for the same reason and built the
	// same once: every copy of the Model has to reach the one memo, or no render would ever hit it.
	m.thinking.rows = newThinkingRowCache()

	// And the side panel its paint memo (panelframe.go), for the same reason and built the same once.
	m.panelMemo = newPanelMemo()

	// And the frame its seal memo (boxdraw.go), for the same reason and built the same once.
	m.seals = newSealMemo()

	// Seat the own session's binding once, before seatSession, which never writes it: the workspace
	// is fixed at launch and /clear opens the next session in the same one. The footer's spelling is
	// resolved here rather than per repaint: the home lookup is an environment read, and neither it
	// nor the workspace changes for the life of the session. A failed lookup
	// leaves home "", which simply returns the path unrespelled — a footer that says the long form is
	// right, one that guesses a home is not.
	//
	// The spelling is escape-stripped as it is resolved, on the same seam the footer's other segments
	// cross ([Model.footerLeftText]): a directory NAME is filesystem-authored text like any other, and
	// a workspace root called "ws\x1b[31mRED" would otherwise hand the terminal a colour the theme
	// never chose. Stripping here rather than at paint time keeps the one-resolution promise — every
	// reader of the binding's workdir gets the sanitized spelling, once.
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	m.binding = viewBinding{workspace: opts.Workspace, workdir: stripEscapes(workdirDisplay(opts.Workspace, home))}

	// Seat the session the Model opens on (seatSession): a fresh start's zero seed, or the record a
	// --resume start resolved (resumedSeed), through the one operation /clear and a /sessions restore
	// take too. It seeds the one-time start-up box as entries[0] — a normal transcript entry, so it
	// renders fresh at the live width on every repaint and reflows on resize with no "already shown"
	// guard — then, for a resumed record, repaints the stored scrollback beneath it and relights the
	// gauge, the accounting and the naming from the record, and closes with the workspace context
	// files the engine loaded: last, so the notice closes the opening frame rather than separating the
	// box from the scrollback it belongs to. Construction is the session's first boundary, so the
	// seat also opens the session's start-up log: the routine notes below gather into it until the
	// first Exchange launch closes it (enterRunning).
	m.seatSession(resumedSeed(opts.Resumed))
	// A resumed run's background workflows start again from their folders once the engine is bound
	// and idle (resumeAfterFold) — at the first fold for a determined start, after the pick for a
	// pre-bound one.
	m.resumePending = opts.Resumed != nil
	// What loading the colour scheme cost, if anything (ADR 0040 design call 11). It goes after the
	// notices above because it is about the SCREEN rather than about the session, so it reads as the
	// last word on the frame the human is looking at — and because a scheme that loaded cleanly, the
	// ordinary case, adds nothing here at all.
	m.noteColorSchemeWarnings(opts.ColorSchemeWarnings)
	// What the binary already said on stderr about the confinement posture, before the alternate
	// screen opened over it (apogee-2sj). After the scheme warnings because it is the later word:
	// the shell scrollback carried it a moment ago, and the frame repeats it so the human who
	// looked up at the opening screen still meets it.
	m.noteStartupNotices(opts.StartupNotices)
	// A session the binary could not resolve a server for opens ASKING (ADR 0036 decisions 3 and 7):
	// the `/server` picker, or `/settings` when nothing is configured to pick. It goes last of all —
	// after every notice above — because it is the one thing the human has to act on before the
	// session can do anything at all (prebound.go).
	m.openPrebound()
	// And, on a session that HAS its server, the first of the two questions a start-up may ask
	// unasked: a plaintext `api-key:` this machine's secret store could hold instead (ADR 0047,
	// keymigration.go).
	// It goes last because it gives way to the ask above — a session with no server has a more urgent
	// question, and this one costs nothing by coming back at the next start-up.
	m.openKeyMigration()
	// And the second of those questions, which gives way to the first exactly as the first gives way
	// to the ask above: a `servers:` entry still carrying ADR 0045's retired `sub-agents: true` flag,
	// which now routes nothing (keymigration.go).
	m.openSubAgentsMigration()
	// And the proposed project rules (ADR 0096 §4, adoption.go), which give way to all of the above:
	// a rule that is not adopted only keeps asking before a call runs, while those questions are about
	// a session that cannot run as its owner meant. Where something is up, they wait, and the Update
	// tail raises the pane at the first fold that finds the session idle with nothing else up.
	// The pane it raises is latched, and its arming Cmds leave from Init (startupLatchCmds).
	if opts.Config != nil {
		m.queueAdoption(opts.ProposedRules)
	}
	m.openAdoption()
	// The MCP servers startup dialled before this view could hear their Events are seeded from the
	// host's snapshot (ADR 0111 decision 8), ahead of the watch below, which parks the owner's fold.
	if opts.MCP != nil {
		m.seedMCP(opts.MCP.MCPServerStates())
	}
	// A --resume of a session another instance is running opens watching it (enterStartupWatch,
	// watch.go). It goes last, over the fresh session built above — the one esc goes back to — and
	// after the asks. The `/server` picker of the two askable pre-bound reasons stays open over the
	// watch (its accept refuses while watching); the no-server reason's settings pane does not — it is
	// owed (isPreboundSettingsOwed) and comes up when the watch ends.
	m.enterStartupWatch(opts.Watch)
	return m
}

// replayScrollback repaints a stored session's scrollback into the view that is about to become it,
// and closes it with the notes that say what was reopened. It decodes the opaque transcript blob and
// appends its committed entries under a "resumed: <title>" note. A decode error or a legacy record
// whose blob is empty (no scrollback was recorded) is never fatal — the view is left as the caller
// seeded it and an honest note says the model still remembers even though the scrollback could not be
// repainted. A session restored mid-task (inExchange) closes with the interrupted note, telling the
// human /continue picks the work back up. A record written while a delegation was still running holds
// tool calls stored OPEN; those are closed as interrupted before anything is painted, and one more
// note (progressSavedNote) says the work behind them was not kept.
//
// It is the one repaint BOTH ways into a stored session run, reached through a record's seat
// ([Model.seatSession]): --resume at construction (resumedSeed, reading the host's [ResumedSession])
// and the /sessions browser's restore (recordSeed, reading the record it just loaded). They differ in
// what their seed resolves the three arguments FROM, never in what the human then sees — which is why
// the notes are worded once, here. The seat has already reset the transcript and reseeded the
// start-up box: this only appends beneath it.
//
// All four notices are added EPHEMERALLY (addEphemeralNote): each is derived here from the record
// being resumed, so the next resume derives it again — persisting one would stack another copy into
// the record on every reopen while telling a re-read nothing it does not already know.
//
// The title is untrusted disk input (no codec sanitizes a record's Meta on the way back in) and needs
// no wrapping here: addEphemeralNote escape-strips at the seam.
func (m *Model) replayScrollback(blob []byte, title string, inExchange bool) {
	entries, err := decodeTranscript(blob)
	if err != nil || len(entries) == 0 {
		m.transcript.addEphemeralNote("resumed: " + title + " (no scrollback recorded — the model still remembers)")
	} else {
		// Every call the record stored OPEN is closed BEFORE the entries are replayed: what reaches the
		// view has to be the scrollback as it is now true, and a row painted running for even one frame
		// is a claim nothing later withdraws (closeInterruptedCalls).
		closed := closeInterruptedCalls(entries)
		m.transcript.replay(entries)
		// The side panel has no Event journal to fold here, so its tasks and changed files are
		// rebuilt from the same closed entries (rebuildSidePanel); its usage is seeded by the caller,
		// once the record's accounting is restored.
		m.rebuildSidePanel(entries)
		m.transcript.addEphemeralNote("resumed: " + title)
		if closed > 0 {
			m.transcript.addEphemeralNote(progressSavedNote)
		}
	}
	if inExchange {
		m.transcript.addEphemeralNote(interruptedNote)
	}
}

// noteContextFiles records what the session that just started loaded from the workspace: one
// note naming every context file and its size, a note of its own for each file that is present
// but unreadable (the loud skip), and — when the standing system content has outgrown the
// Budget's fixed advisory ceiling for it — the warning that says so. It is called at each of the
// three boundaries the host owns, immediately after the boundary reseeded the view: construction,
// /clear|/new (startNewSession), and a /sessions restore. Each of those re-read the files, so the
// notice always describes the bytes the NEXT request will actually carry.
//
// The SENTENCES themselves are not spelled here: [notice.ContextFileNotices] composes them, so
// this Driver and the unattended ones word one event one way. What stays here is the host's own
// half — when the notice is taken, that it is ephemeral, and the strip below.
//
// A repo with none of the configured names is the common case, and it stays completely silent —
// no note at all, not an empty one. The early return says so at this seam as well as the
// composer's, because a boundary that loaded nothing has nothing to ask the composer about. The
// warning is advisory: nothing is capped or truncated, and a window nobody could name yet reports
// a zero share, which never warns (Oversize).
//
// A name traces to config and an error text to the filesystem, so every composed notice is
// escape-stripped on the way to the terminal exactly as the start-up box strips its host and
// model — the whole line, since only the composer knows which halves came from where.
//
// Every notice is added EPHEMERALLY (addEphemeralNote), for the same reason the resume notices are
// (replayScrollback): all of it is re-derived from the live workspace at each boundary — the files are
// re-read and the report recomputed — so persisting it would tell a re-read nothing it will not work
// out again while stacking another copy into the record on every startup and every resume. Context
// files are session-scoped prompt data restored by re-reading (ADR 0026), so the record loses
// nothing by not keeping the notice.
func (m *Model) noteContextFiles() {
	report := m.eng.ContextFilesReport()
	if len(report.Files) == 0 {
		return
	}

	for _, n := range notice.ContextFileNotices(report) {
		text := stripEscapes(n.Text)
		// An anomaly — a file present but unreadable, standing content over its share — needs the
		// human, so its kind is loud and keeps its own line; the plain record of what loaded is a
		// routine note.
		kind := kindContextLoaded
		if n.Anomaly {
			kind = kindContextAnomaly
		}
		m.note(kind, contactEvent, text)
	}
}

// note places one start-up note of kind, raised by c, where the start-up chrome says it lands
// ([startupChrome.place]): a routine record of the start inside the session's start-up log while
// the log is open, every other note on its own line (layout.md, "The start-up box"). It is the one
// entry every launch-side and heartbeat note goes through, and every destination escape-strips at
// the transcript's seam. It writes only the session view, so a session boundary may call it: the
// binding's standing first-contact lines are kept by the binding's own path ([Model.noteBinding]).
func (m *Model) note(kind NoticeKind, c contact, text string) {
	m.chrome.place(&m.transcript, kind, c, text)
}

// replaceFirstContactLines re-places the binding's standing first-contact lines
// ([heartbeatState.firstContactLines]) as ephemeral notes in a transcript a swap has just reset.
// They are never saved to the session record (ADR 0022 addendum 0801), so a /sessions restore or a
// /fork, which repaints the view from a record, would otherwise drop a warning — the unknown window,
// a refused rebind, an unapplied roster — that still holds for the session on screen. It runs right
// after the boundary reseeds the box, so the lines sit where the first contact put them at launch:
// under the box, above the conversation.
func (m *Model) replaceFirstContactLines() {
	for _, line := range m.hb.firstContactLines {
		m.transcript.addEphemeralNote(line.text)
	}
}

// noteColorSchemeWarnings surfaces what loading the configured colour scheme cost — an unknown
// name, an unreadable file, a key whose value is not a colour. The load is forgiving by design (ADR
// 0040 design call 8): every one of those keeps the default palette rather than failing the run, so
// a warning is the only thing that tells the human their scheme is not the one on screen.
//
// The lines are rendered by the binary (Options.ColorSchemeWarnings), which is what read the file;
// this only places them. They are EPHEMERAL notes for the reason the context notices are: each is
// re-derived from the config and the schemes folder at every startup, so persisting one would stack
// a duplicate into the record on every resume while telling the next launch nothing it does not
// re-discover.
//
// The text names a file and a key from the user's own schemes folder, so it is untrusted disk input
// like a session title — addEphemeralNote escape-strips it at the seam.
func (m *Model) noteColorSchemeWarnings(warnings []string) {
	for _, w := range warnings {
		m.note(kindColorScheme, contactEvent, w)
	}
}

// noteStartupNotices repeats, in order, what the binary printed on stderr about the start-up posture
// before the alternate screen opened (Options.StartupNotices) — in stderr's words, or in the
// transcript's own for a kind the TUI words itself (transcriptNotes, one note each). The stderr lines
// are composed by the binary; this only words and places them — a LOUD notice on its own line, a routine one inside the
// session log while it is open ([Model.note]) — and both EPHEMERALLY, for the same reason the colour-scheme warnings
// are: each is re-derived from the mode, the config and the host's backend at every launch, so
// persisting one would stack a duplicate into the record on every resume while telling the next
// launch nothing it does not re-discover.
func (m *Model) noteStartupNotices(notices []Notice) {
	for _, n := range notices {
		for _, note := range m.transcriptNotes(n) {
			m.note(n.Kind, contactEvent, note)
		}
	}
}

// fillInput gives the textarea the solid interior the layout calls for: the base, text, cursor
// line, and placeholder all sit on the scheme's `surface` tone so the box reads as one solid field
// inside its chrome border, on any terminal theme. The colour is passed in rather than read off a
// package-level palette because it is the active scheme's ([theme.surface], ADR 0040) — the widget
// belongs to Bubble Tea, so this is the only way the theme reaches it.
func fillInput(ta *textarea.Model, surface color.Color) {
	s := ta.Styles()
	for _, st := range []*textarea.StyleState{&s.Focused, &s.Blurred} {
		st.Base = st.Base.Background(surface)
		st.Text = st.Text.Background(surface)
		st.CursorLine = st.CursorLine.Background(surface)
		st.Placeholder = st.Placeholder.Background(surface)
		st.EndOfBuffer = st.EndOfBuffer.Background(surface)
	}
	ta.SetStyles(s)
}

// steadyCursor retires the textarea's simulated cursor in favour of the terminal's own: the widget
// stops painting a blinking block into its content (SetVirtualCursor(false)) and [Model.View] hands
// Bubble Tea a real cursor at the caret instead, styled from here — which is what makes the caret
// the one the human's terminal draws rather than an imitation of it (ISSUES: "I don't want anything
// blinking"). shape is the `cursor-shape` config key's selection ([Options.CursorShape]); Blink is
// false with no key of its own, because nothing in apogee blinks. Color is left nil deliberately: a
// colour set here would override the cursor colour the terminal is configured with, and the shape is
// the only axis this feature claims.
func steadyCursor(ta *textarea.Model, shape tea.CursorShape) {
	ta.SetVirtualCursor(false)
	s := ta.Styles()
	s.Cursor = textarea.CursorStyle{Shape: shape, Blink: false}
	ta.SetStyles(s)
}

// Init fires the first heartbeat, reads this workspace's prompt recall, opens the wait on the
// config file and asks whether a recorded Launch profile has to be restored, and that is the whole of
// its work. The window is sized by the first WindowSizeMsg the program sends, the input's focus
// STATE is set at construction (newModel — Init holds a copy, so it could not set it here), and the
// caret needs no start-up Cmd either: the virtual cursor is retired, so there is no blink to
// schedule and nothing to animate (steadyCursor, View). The spinner likewise ticks only while
// running. The beat goes out immediately rather than after one Interval, because startup discovery
// IS the first beat (the binary no longer probes before painting): the sooner it lands, the sooner
// the footer stops saying "connecting…".
//
// The four are batched rather than sequenced because none waits on another — the recall read is a
// file the box needs before the first ↑, the beat a network probe the footer needs, the config
// wait parks until somebody saves a file that may never be touched all session, and the restore check
// reads the launcher's own config and answers with a decision the fold acts on (actuation.go). Every
// Cmd is nil when its seam is unwired, and tea.Batch drops nils and collapses to the single survivor
// (or to nil), so an unwired TUI still starts nothing at all — exactly as before.
//
// This is also the ONLY place the boot restore is issued from, which is what makes it interactive-TUI
// only: a headless run builds no Model, so it never reaches an Init and never actuates a server.
//
// A latched surface newModel already raised — a start-up migration pane (keymigration.go) or the
// adoption pane (adoption.go) — took its generation and its place in the marker queue there, but
// construction returns no Cmd, so its drain marker and backstop leave from here (startupLatchCmds).
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.beatCmd(), m.gitStatusCmd(), m.loadRecallCmd(), m.awaitConfigChange(), m.restoreCmd(), m.updateCheckCmd(),
		m.startupLatchCmds(), m.startupWatchRead, m.probeQueryCmd())
}

// startupLatchCmds issues the arming Cmds for a latched surface newModel opened, and nothing when
// none stands or it has armed already.
func (m Model) startupLatchCmds() tea.Cmd {
	latch := m.latchedSurface()
	if latch == nil || latch.approvalArmed {
		return nil
	}
	return decisionLatchCmds(m.approvalSeq)
}

// ----------------------------------------------------------------------------
// Update — fold the five seam Msgs + keypresses (C1–C4)
// ----------------------------------------------------------------------------

// Update folds exactly the messages ADR 0011 defines — the five worker→Update Msgs
// (eventMsg / approvalReqMsg / exchangeDoneMsg / cancelledMsg / errMsg), keypresses, the
// window size, and the spinner tick — and nothing else. It mutates the local copy and
// returns it. It contains no agent logic: a submit launches the worker (C1), the seam Msgs
// move the state machine and render, and the stop key cancels (C4).
//
// The deferred report is the one thing every fold below shares. Each case returns from its own
// arm — there is no common tail — so publishing this session's activity from a defer is what makes
// [Options.ReportActivity] TOTAL rather than a list of transition sites a later change has to
// remember to extend (schedule.go). It is pure bookkeeping: it reads the folded model, calls the
// seam only when the value moved, and returns the model carrying the new high-water mark.
func (m Model) Update(msg tea.Msg) (next tea.Model, cmd tea.Cmd) {
	// Two deferred consequences of whatever the arm below did, in this order: the frame settles
	// (a paint whose input moved is repainted, a widget whose height went stale is laid out —
	// settleFrame), and then the activity is reported. Both are pure bookkeeping over the folded
	// model, and both are TOTAL for the same reason: a fold that forgot to ask for either still
	// gets it here.
	//
	// The wake goes first (wakeAfterFold, workflow.go): a background workflow that ended while this
	// session was busy is held until a fold leaves it idle with nothing idle-only in flight, and
	// that can be ANY fold — a save landing, a load returning, a pane closing — so it is asked here
	// rather than at a list of sites. It launches a worker, so the frame settles over the result.
	// Ahead of it, by the same rule, a background workflow's waiting prompt is offered
	// (offerAfterFold): the pane it opens holds the wake until the human has answered. Ahead of
	// both, a restored session's background workflows are started again (resumeAfterFold), so a
	// note the snapshot held is there for the wake, and then the proposed project rules waiting for
	// their adoption pane are offered (adoptAfterFold) — before the prompt and the wake, because a
	// rule the human adopts is one the turn a wake starts can already use. Between the adoption and
	// the prompt, a completion flush a refusing hold turned away is retried once the hold has
	// released (flushAfterFold, interject.go): the staged rows are the human's own words and go
	// before a workflow's prompt or wake, and the Exchange they open holds both. That idle fold is what
	// makes "the next turn boundary" (ADR 0096 §4): a file that changed mid-turn is asked about at
	// the fold that ends the turn, and one that changed while idle at the fold that saw it. After the
	// wake, the MCP reconnect takes its queued dials and commits what has finished once the engine
	// is free for a tool swap (mcpAfterFold, mcpreconnect.go) — asked at every fold so a commit lands
	// at whichever fold releases the engine, and a dial requested mid-Turn starts at once. After
	// both, and for the same any-fold reason, the busy indicator is kept in step (busyAfterFold,
	// busy.go): a wait an idle fold began gets its clock and its spinner chain — after the wake,
	// because a wake that launched a worker has left the session running, not waiting. Last of all,
	// once the frame has settled, a partial paint the settle left is drained into the paint cache
	// (drainAfterFold, paintdrain.go): it reads the stash the settle stored, so it follows it.
	defer func() {
		next = resumeAfterFold(next)
		next, cmd = adoptAfterFold(next, cmd)
		next, cmd = flushAfterFold(next, cmd)
		next, cmd = offerAfterFold(next, cmd)
		next, cmd = wakeAfterFold(next, cmd)
		next, cmd = mcpAfterFold(next, cmd)
		next, cmd = busyAfterFold(next, cmd)
		next = reportActivity(settleFrame(msg, next))
		next, cmd = drainAfterFold(next, cmd)
	}()

	// The --tui-diag observation point (diagnostics.go). It consumes nothing — every message it
	// recognises still reaches the switch below — so a session with the flag on behaves exactly
	// like one without it, and with the flag off (the normal case) m.diag is nil and this is a
	// nil check. It sits above the switch rather than inside the cases because the colour profile's
	// case hands its message on to the widgets as well, and recording it here keeps every
	// observation in one place.
	m.diag.observe(msg)

	// While watching, a Msg that belongs to the watcher's own session never reaches the watch view:
	// it folds into the parked session, or waits for the watch to end (watch.go, foldWhileWatching).
	if m.watch.isActive {
		if next, cmd, isOwners := m.foldWhileWatching(msg); isOwners {
			return next, cmd
		}
	}
	return m.fold(msg)
}

// fold is Update's switch: one case per Msg the Model folds, each returning from its own arm. It is
// apart from Update so that watch mode can fold a Msg of the parked session with that session
// swapped in (watch.go), under Update's one set of deferred consequences.
func (m Model) fold(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.ready = true
		m.sel = fieldSel{} // the box moved/reflowed: its stored visual coords are stale
		m.dropRecall()     // and the box the human recalled into is no longer the box in front of them
		m.abandonHiddenPanelDrag()
		m.layout()
		// A resize is also the cheapest moment to say the mouse mode again: the renderer only
		// writes it on a MouseMode DIFF, so a terminal that lost tracking while a tool child held
		// it would otherwise never hear it again (mousereassert.go).
		return m.reassertMouse()

	case tea.ModeReportMsg:
		// The terminal answered one of the mode queries bubbletea sends at start-up: the width
		// authority takes the one that concerns the layout, and the frame follows it (width.go).
		return m.foldModeReport(msg)

	case tea.ColorProfileMsg:
		// The terminal's colour profile decides whether a sent prompt block is padded: a profile with
		// no colour paints no half rows and the blank separators return (padsPrompts, theme.go). The
		// frame follows through settle's frameKey compare, and the message still reaches the widgets
		// it reached before this case existed.
		m.th.padPrompts = padsPrompts(msg.Profile)
		return m.foldWidgetMsg(msg)

	case uv.UnknownOscEvent:
		// An OSC ultraviolet does not decode itself, handed on whole: the one apogee asks for is
		// the pointer-shape probe's OSC 22 answer (pointerprobe.go).
		return m.foldPointerShapeReply(string(msg)), nil

	case uv.PrimaryDeviceAttributesEvent:
		// A DA1 reply: the probe's sentinel, which settles a still-pending probe as unsupported
		// (pointerprobe.go).
		return m.foldPointerProbeSentinel(), nil

	case tea.KeyboardEnhancementsMsg:
		// The terminal answered bubbletea's kitty-keyboard query: the prompt legend learns whether
		// ⇧⏎ can arrive as a chord of its own (prompteditor.go).
		return m.foldKeyboardEnhancements(msg)

	case tea.FocusMsg:
		// The terminal's focus reports (View's ReportFocus) decide whether a Turn end notifies.
		m.blurred = false
		return m, nil

	case tea.BlurMsg:
		m.blurred = true
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.PasteMsg:
		// Bracketed paste is an edit: the /settings pane takes it first, and otherwise it runs the
		// same post-edit refresh a keypress does (prompteditor.go).
		return m.foldPaste(msg)

	case clipboardImageMsg:
		// The ctrl+v probe's answer: an image to attach, or a read of the clipboard's text
		// (clipboard.go).
		return m.foldClipboardImage(msg)

	case clipboardTextMsg:
		// The ctrl+v fallback's clipboard text: typed into the box through the bracketed paste's
		// edit path, so autocomplete and the skill-hint band follow it (clipboard.go).
		return m.foldClipboardText(msg)

	case ctrlCResetMsg:
		// The Ctrl+C quit window closed without a second press: this tick is the window's only
		// end, so disarm the gesture here and the "press ctrl+c again to quit" hint clears
		// (frameChord's ctrl+c case). A tick scheduled by an earlier arm is stale — a fresher arm
		// owns the gesture now — and changes nothing.
		if msg.gen == m.ctrlCGen {
			m.lastCtrlC = time.Time{}
		}
		return m, nil

	case escStopResetMsg:
		// The Esc stop window closed without a second press: this tick (or the worker unwinding,
		// finishWorker) is the window's only end, so disarm the gesture here and the "press esc
		// again to cancel" hint clears (handleKey's esc case). A tick scheduled by an earlier arm
		// is stale and changes nothing.
		if msg.gen == m.escGen {
			m.lastEsc = time.Time{}
		}
		return m, nil

	case eventMsg:
		// A background workflow's event — its phases, and every event of the runs it spawned — goes
		// to the workflow's own state and nowhere the conversation is drawn from: not the transcript,
		// not the activity board (so no stop key reaches its runs), not the stall clock (it is not
		// this Exchange's life) — workflow.go, ADR 0089.
		if m.workflows.owns(msg.Event) {
			m = m.foldBackgroundEvent(msg.Event)
			// A workflow child that moved the session's OWN seat is noted
			// (Model.noteWorkflowSessionSwitch) and followed exactly as the conversation's own switch
			// is below.
			var followed tea.Cmd
			if switched, ok := m.noteWorkflowSessionSwitch(msg.Event); ok {
				m, followed = m.followFallback(switched)
			}
			// A workflow's phase moves what the open /workflows view lists: it re-reads (workflows.go).
			refresh := m.refreshWorkflows(msg.Event)
			if _, isToolResult := msg.Event.(domain.ToolResultEvent); isToolResult {
				next, reassert := m.reassertMouse()
				return next, tea.Batch(reassert, refresh)
			}
			return m, tea.Batch(refresh, followed)
		}
		// An MCP server's lifecycle is the composition root's, not the engine's (ADR 0111 decision 8):
		// a dial finishing mid-Turn says nothing about whether the engine is alive, so it folds into
		// the MCP state and touches neither the stall clock nor the run, turn or progress state. A
		// session that ended on its own is the one phase the human is also told in the transcript
		// (noteMCPLost): no dial or commit of theirs announces it. Here and not in the fold, so a
		// watch's journal replay and a startup seed write no note.
		if server, isMCP := msg.Event.(domain.MCPServerEvent); isMCP {
			m = m.foldEvent(msg.Event)
			m.noteMCPLost(server)
			return m, nil
		}
		// Any other Event, any depth, any variant: the engine is not silent. Stamped before the fold and
		// unconditionally, so an Event the folds deliberately ignore — usage accounting, an audit
		// record, a fired mechanism — still counts as life on the stall guard's clock (activity.go).
		m.noteEngineHeard()
		m = m.foldEvent(msg.Event)
		// The session's own seat fell over to a fallback server mid-Turn: the host follows it and the
		// display adopts it (Model.followFallback, heartbeat.go). Here and not in foldEvent, because a
		// watcher folds the same Event and must move nothing; a Sub-agents seat moves no part of the
		// session.
		var followed tea.Cmd
		if switched, ok := msg.Event.(domain.UpstreamSwitchedEvent); ok && switched.Seat == domain.UpstreamSeatSession {
			m, followed = m.followFallback(switched)
		}
		// Nothing is laid out here: the fold moved the transcript's generation (a pure token append,
		// its streamGen), and the repaint tail (settleFrame, deferred above) lays out from that. An Event also feeds the Inspector's ring
		// (foldWire) and the /usage accounting, and both panes derive their rows — and so their drawn
		// height — from what it just wrote; the tail's height half (freshenTranscriptClamp) catches a
		// report pane that grew under an unchanged paint, so the widget's height never goes stale
		// under the scroll clamp.
		// A tool result is a child that just finished with the terminal — at any depth, a
		// sub-agent's included — so it is the moment mouse tracking may have been reset behind
		// apogee's back. Say it again (mousereassert.go); the sequence is idempotent, so the
		// overwhelming majority of these cost two escapes nobody sees.
		var reassert tea.Cmd
		if _, isToolResult := msg.Event.(domain.ToolResultEvent); isToolResult {
			m, reassert = m.reassertMouse()
		}
		// A delegation has reported — a run the human stopped among them — so a pane whose parked
		// call that stop abandoned is taken down and the keys go back to the prompt
		// (withdrawAbandonedDecision, approval.go); the Exchange itself goes on.
		var resumed tea.Cmd
		if phase, isPhase := msg.Event.(domain.SubAgentPhaseEvent); isPhase && phase.Phase == domain.SubAgentFinished {
			m, resumed = m.withdrawAbandonedDecision()
		}
		// A delegation was just issued, or a child of one crossed a tool boundary: re-persist the
		// record so anyone reading it while the Turn runs sees the delegation and its progress
		// (progressSaveTrigger, fold.go). Scheduled AFTER the fold, so the transcript it encodes
		// already holds the event that asked for it; every other Event leaves the record where the
		// last save put it.
		// A blocking fan_out's phase moves what the open /workflows view lists too (workflows.go).
		refresh := m.refreshWorkflows(msg.Event)
		// The Event may have ended the last delegation, or started one: the panel's repaint at the end
		// of the sub-agents section's linger is armed, or retired, to match (sidepanel.go).
		var linger tea.Cmd
		m, linger = m.armPanelLinger()
		if progressSaveTrigger(msg.Event) {
			return m, tea.Batch(m.progressSave(), reassert, resumed, refresh, followed, linger)
		}
		return m, tea.Batch(reassert, resumed, refresh, followed, linger)

	case watchPollMsg:
		// Watch mode's follower asks for its next journal read (watch.go).
		return m.foldWatchPoll(msg)

	case watchBatchMsg:
		// The follower's read: the journal lines the watched session's owner appended, folded through
		// the eventMsg routing above minus the owner-only steps (watch.go, foldWatchBatch).
		return m.foldWatchBatch(msg)

	case approvalReqMsg:
		// The worker's Approver hands the gate to the Update loop: record the request and switch
		// state (approval.go).
		return m.foldApprovalRequest(msg)

	case approvalArmedMsg:
		// The BACKSTOP tick an approval, ask_user, adoption or migration-offer open scheduled ([Model.openDecisionLatch]) has
		// landed without the terminal ever answering the pane's drain marker: the decision keys are armed anyway, because a pane
		// with no way to say yes is not a decision surface (approvalArmBackstop, approval.go).
		return m.foldApprovalArmed(msg)

	case tea.CursorPositionMsg:
		// The terminal's answer to a decision pane's drain marker (approval, ask_user, adoption or a migration offer) — the one thing apogee asks a
		// cursor position for. It reports from BEHIND every byte the human had already typed, so
		// its arrival is what arms the pane those keys must not have answered (approval.go). The
		// position itself is read by nothing.
		return m.foldInputDrained()

	case askReqMsg:
		// The worker's Asker hands a free-text question to the Update loop; record it, switch
		// state, and re-focus the (emptied) input so the human types the answer. View renders
		// the question; submitAnswer replies on msg.Reply when the human submits (P3.11).
		return m.foldAskRequest(msg)

	case scheduleEventMsg:
		// The scheduler narrating one of its Schedules (ADR 0033). Like presentedMsg it is a
		// record rather than a gate: it appends one note and touches neither the state machine
		// nor the running Turn, because the Firing it describes is a separate headless run that
		// this session's conversation knows nothing about.
		m = m.foldScheduleEvent(msg.Event)
		return m, nil

	case routingNoticeMsg:
		// The composition root's second heartbeat reporting that delegations changed destination:
		// one ephemeral note, no state transition (heartbeat.go).
		return m.foldRoutingNotice(msg)

	case hookNoticeMsg:
		// The Reaction Runner reporting that one of the human's `reactions:` entries failed or lost a
		// firing to its queue (ADR 0073 §8): one ephemeral note, no state transition, and nothing
		// the model or the record ever learns about.
		return m.foldHookNotice(msg)

	case runtimeNoticeMsg:
		// The composition root telling the human about the host process (the toolchain probe's
		// give-up): one ephemeral note, no state transition, nothing the model or the record learns.
		return m.foldRuntimeNotice(msg)

	case presentedMsg:
		// The worker's Presenter finished walking the ladder and hands the Update loop rung 0
		// itself: the transcript entry carrying the document's path (ADR 0019 §2). It asks for
		// nothing back — unlike the two rendezvous Msgs above, a presentation is a record, not a
		// gate — so it neither moves the state machine nor interrupts the running Turn.
		m.transcript.addPresented(msg)
		return m, nil

	case exchangeDoneMsg:
		// The Exchange reached its quiescent boundary under its own power. That is the NATURAL
		// completion the interjection contract releases a queue on (ADR 0025): anything the human
		// typed while the model worked and the worker never got to deliver — rows staged while it
		// wrote its final answer, with no further boundary to land at — opens the next Exchange
		// from here, without a second keypress. The commands queued meanwhile run FIRST
		// (runDeferredCommands), so a queued /clear clears before a queued message lands.
		// A blurred window is told the Turn ended (notify.go); read before the flush, which may
		// open the next Exchange.
		notify := m.notifyTurnEnd(msg.Result.Faulted)
		cmd := m.finishWorker(stateIdle)
		next, cmd := m.drainThenFlush(cmd)
		return next, tea.Batch(cmd, notify)

	case cancelledMsg:
		// The worker cancelled at a quiescent boundary and has returned, so the engine is the Update
		// loop's to touch again (C1): settle the interrupted Exchange (its finished Turns kept),
		// run the commands queued meanwhile, and hold whatever messages were staged.
		return gitAfterTurn(m.foldCancelled())

	case errMsg:
		// A loop-level fault also returns the engine to the Update loop (C1): settle the
		// interrupted Exchange, record the error, and hold whatever was staged.
		return gitAfterTurn(m.foldLoopError(msg))

	case compactDoneMsg:
		// The /compact worker returned (startCompact): note what it did, return to idle, drain the
		// queued commands and flush a queue the compaction was a natural completion for (commandrun.go).
		return m.foldCompactDone(msg)

	case interjectedMsg:
		// The worker committed staged rows into the open Exchange at the boundary it just passed
		// (ADR 0025). Move exactly those rows out of the queue and into the transcript, where they
		// now belong: the model has read them, so this is the point in the scrollback at which they
		// happened. Rows the report does not name stay queued.
		m.foldInterjected(msg.items)
		return m, nil

	case turnSnapshotMsg:
		// The worker snapshotted the engine after a completed Turn (driveExchange). Persist it
		// asynchronously through the SessionHost; the worker keeps stepping, so this never stalls
		// the conversation, and the transcript is consistent with the snapshot (the Turn's Events
		// were delivered before this Msg — see turnSnapshotMsg's doc).
		//
		// It is also the freshest boundary the Model will see until the next Turn ends, so it
		// becomes the engine half every progress save inside the NEXT Turn pairs its live
		// transcript with (progressSave).
		//
		// And it ends a Turn, so the footer's git state is read again now (gitstatus.go). The save
		// is scheduled in a statement of its own: persist takes a pointer, and the copy of m an
		// argument list hands on is not ordered against it (ADR 0011).
		m.cacheBoundary(msg.Sess)
		save := m.persist(msg.Sess)
		return gitAfterTurn(m, save)

	case saveDoneMsg:
		// An async save returned. Note the ok↔fail transition once, queue any title waiting for the
		// record this save put on disk, and dispatch the next queued record write (saveComplete).
		return m, m.saveComplete(msg.Err)

	case recordWriteDoneMsg:
		// The other record writes — a Rename, a Delete, or one of the two retargets (Rotate,
		// Activate) — returned. Release the single-flight latch, dispatch whatever waited behind it,
		// and re-list for the browser verbs that repaint over the result (foldRecordWrite).
		return m, m.foldRecordWrite(msg)

	case autoTitleMsg:
		// The out-of-band naming call returned (autotitle.go). Rename the Session record to what it
		// produced, or drop it silently — a failed call, an unusable reply, and a session the human
		// has since named themselves all leave the heuristic title standing. Nothing else moves: the
		// title is not a Turn, so no transcript entry, no event, and no gauge answers to it.
		return m, m.foldAutoTitle(msg)

	case manualTitleMsg:
		// A bare /rename's naming call returned (autotitle.go). This one was asked for, so it answers:
		// the title applies even over a name the human set by hand, and every outcome — the failures
		// included — lands as a note. Still not a Turn: no event, no gauge, no engine.
		return m, m.foldManualTitle(msg)

	case settingsEditedMsg:
		// The external editor the /settings pane suspended into has exited: re-read the config the
		// human just edited and apply every key that came back different (settingswatcher.go). Nothing
		// else moves — the program was paused, not stopped, and the pane is still the screen.
		return m.foldSettingsEdit(msg)

	case settingsDetachedMsg:
		// The other launch: an editor started WITHOUT this terminal (ADR 0041 decision 6) either
		// started or did not. Nothing is re-read — the pane never left, and what gets saved out there
		// arrives through the config watcher — so this only puts the outcome on the launching row.
		return m.foldDetachedEdit(msg)

	case configChangedMsg:
		// The config file changed on disk, whoever changed it — the detached editor above, another
		// window's, or a second terminal's (ADR 0041 decision 3). Re-read it, apply every key that came
		// back different through the journal and the dispatcher a pane edit uses, and open the next
		// wait (settingswatcher.go). Nothing else moves: nobody pressed anything, so the screen is
		// whatever it already was.
		return m.foldConfigChanged(msg)

	case workflowsListMsg:
		// Engine.Workflows returned off the Update loop: open the /workflows view over the listing,
		// or refresh the open one (workflows.go).
		return m, m.foldWorkflowsList(msg)

	case workflowItemMsg:
		// An item's detail, composed off the Update loop from its folder, for the /workflows view's
		// item level (workflows.go).
		m.foldWorkflowItem(msg)
		return m, nil

	case workflowStoppedMsg:
		// A /workflows ^x stop returned off the Update loop: note the engine's refusal, if any
		// (workflows.go).
		m.foldWorkflowStopped(msg)
		return m, nil

	case workflowSavedMsg:
		// A /workflows ^s save returned off the Update loop: note the folder written and re-scan the
		// skills, or report why nothing was (workflows.go).
		return m, m.foldWorkflowSaved(msg)

	case sessionListMsg:
		// Sessions.List() returned off the Update loop: fill the /sessions browser its opening put
		// up as loading (or refresh it, after a rename or delete), or close it and note the
		// empty/error case; a reply to an opening closed or superseded since is dropped (sessions.go).
		return m, m.foldSessionList(msg)

	case sessionLoadedMsg:
		// Sessions.Load(id) returned: restore the record into the live engine and repaint its
		// scrollback, or note the failure with the view left untouched (sessions.go). The load is
		// no longer in flight either way, so a held wake may go at the tail.
		m.holds.release(holdSessionLoad)
		return m, m.resumeLoaded(msg)

	case bgStartedMsg:
		// A /bg launch returned off the Update loop (commandrun.go, runBg): note the workflow's id,
		// or why it did not start.
		return m.foldBgStarted(msg)

	case workflowNoteLostMsg:
		// The worker's drain could not commit a background workflow's finish note (worker.go,
		// deliverWorkflowNotes): say so, since the engine cannot take the note back.
		m.transcript.addNote(workflowNoteLostPrefix + msg.err.Error())
		return m, nil

	case skillsReloadedMsg:
		// The catalog re-scan the merged "/" menu dispatched when it opened has finished and swapped
		// in a fresh snapshot on the shared provider: repaint the dropdown over it, so a skill
		// written since launch shows in the menu that asked for the walk (autocomplete.go). The walk
		// itself ran on the Cmd goroutine, which is the point — a keystroke no longer waits on it.
		m.foldSkillsReloaded()
		return m, nil

	case filesListedMsg:
		// The workspace walk the "@" region dispatched off the loop has landed: install the listing and
		// repaint the file menu over it while that region is still open (foldFilesListed).
		m.foldFilesListed(msg)
		return m, nil

	case skillsRescannedMsg:
		// The catalog re-scan /skills dispatched has finished: record the listing over the snapshot
		// the provider now holds (skills.go). Same walk as the menu's and on the same Cmd goroutine
		// — the verb no longer freezes the render loop for the length of a disk walk (ADR 0011) —
		// and the note it writes here is the report the human ran the verb for.
		m.noteSkillCatalog()
		return m, nil

	case recallLoadedMsg:
		// Recall.LoadPrompts() returned (Init's start-up read): install what this workspace has
		// sent before as the box's recall state (recall.go). It repaints nothing — the entries are
		// invisible until an arrow asks for one — so no layout follows.
		m.foldRecallLoaded(msg)
		return m, nil

	case updateCheckedMsg:
		// Options.Update answered Init's boot check (update_check.go): a newer release restates the
		// start-up box's version row in place; anything else changes nothing. The restated entry is
		// touched, so the deferred settle repaints it.
		m.foldUpdateChecked(msg)
		return m, nil

	case spinnerTickMsg:
		// One frame of the running spinner's chain: advance it and re-arm, or let a retired chain
		// die (spinner.go).
		return m.foldSpinnerTick(msg)

	case beatMsg:
		// One observation of the Upstream landed (beatCmd): fold what it says and re-arm the chain
		// from here (heartbeat.go).
		return m.foldBeatMsg(msg)

	case actuationMsg:
		// One item off the in-flight launcher verb's pump (actuation.go): a narration step to note
		// and re-arm on, or the completion that releases the latch. It arrives off a Cmd goroutine
		// like a beat, and carries the same kind of generation guard.
		return m.foldActuation(msg)

	case restoreMsg:
		// The start-up restore check answered (actuation.go): load the Launch profile this server was
		// left on, state why it is not being loaded, or do nothing at all. It lands off a Cmd goroutine
		// like a beat, and what it may do it does through the latch above rather than beside it.
		return m.foldRestore(msg)

	case gitStatusMsg:
		// One status read of the workspace's git state landed (gitStatusCmd): keep it and re-arm the
		// chain from here (gitstatus.go).
		return m.foldGitStatus(msg)

	case gitStatusTickMsg:
		// The wait since the last landed read has elapsed: issue the next one, unless the tick
		// belongs to a retired chain.
		return m.foldGitStatusTick(msg)

	case gitFetchMsg:
		// One background fetch landed: a successful one asks for a status read, and the chain
		// waits its interval or retires (gitstatus.go).
		return m.foldGitFetch(msg)

	case gitFetchTickMsg:
		// The fetch interval has elapsed: fetch again, or retire the chain when its reason is gone.
		return m.foldGitFetchTick(msg)

	case gitActionDoneMsg:
		// A footer git action landed (gitactions.go): note its result, release its hold and ask
		// for a status read.
		return m.foldGitActionDone(msg)

	case mcpDialDoneMsg:
		// An MCP server's dial finished off the loop (mcpreconnect.go): count it in, so Update's
		// tail commits it once the engine is free for a tool swap.
		return m.foldMCPDialDone()

	case beatRearmMsg:
		// A send on recovery deferred its landing's tick so the send's batch never waits on it.
		return m.foldBeatRearm(msg)

	case heartbeatTickMsg:
		// The interval since the last landed beat has elapsed: issue the next one. Same generation
		// guard as the spinner chain — a tick from a retired chain schedules nothing.
		if !m.heartbeatLive(msg.gen) {
			return m, nil
		}
		// The issued beat is in flight until its landing clears the mark (single-flight,
		// [Model.requestBeat]).
		beat := m.beatCmd()
		m.hb.inFlight = beat != nil
		return m, beat

	case tea.MouseWheelMsg:
		// A notch goes to whichever open pane is under the pointer, to the prompt box under it
		// while the draft overflows the box, and to the transcript everywhere else (mouse.go).
		return m.foldMouseWheel(msg)

	case tea.MouseClickMsg:
		// A left-click starts a selection — in the prompt (positioning the caret) or the
		// transcript, by which rectangle it lands in (mouse.go).
		return m.handleMouseClick(msg)

	case tea.MouseMotionMsg:
		// A drag (button held) moves a held side-panel separator, or else extends whichever
		// selection is live — prompt or transcript; a BUTTON-LESS motion while a press is armed is
		// the release some terminals encode that way and is routed as one, and with none armed it is
		// a hover that may write the pointer shape (mouse.go, pointershape.go).
		return m.handleMouseMotion(msg)

	case tea.MouseReleaseMsg:
		// Releasing after a drag ends a separator drag, writing the width it set, or else copies the
		// live selection — prompt or transcript — to the clipboard (mouse.go).
		return m.handleMouseRelease(msg)

	case skillHintTickMsg:
		// The band's pending tick: re-rank the suggestion band once the draft has stood still for
		// skillHintDelay since the last edit, re-arm for the remainder while the burst ran on, or do
		// nothing when a send spent the rank or the tick is not the pending one (suggestband.go).
		return m.foldSkillHintTick(msg)

	case panelLingerMsg:
		// The sub-agents section's linger has run out with nothing else to repaint the frame: this
		// Msg is that repaint (sidepanel.go) — unless an Event has since moved the deadline.
		return m.foldPanelLinger(msg)

	case panelGoneMsg:
		// A disk re-check of the changed files landed (sidepanel.go): keep the paths it found gone,
		// which the section hides — unless the panel state it read has since been replaced.
		return m.foldPanelGone(msg)

	case flashClearMsg:
		// The transient mouse-copy note has lingered long enough; clear it (mouse.go) — unless a
		// fresher flash has replaced it since this tick was scheduled.
		if msg.gen == m.flashGen {
			m.flash = ""
		}
		return m, nil

	case dragScrollTickMsg:
		// A transcript drag held past the edge scrolls one more step toward the pointer (mouse.go) —
		// unless the release, or the pointer coming back inside, has retired this loop since.
		return m.foldDragScrollTick(msg)

	case panelDragSettleMsg:
		// A separator drag's latest target width is applied, and the repaint tail lays the frame out
		// at it once for every motion queued ahead (sidepanel.go) — unless the drag has ended since.
		return m.foldPanelDragSettle(), nil

	case paintDrainMsg:
		// One chunk of a partial paint's drain into the paint cache, or the full paint that ends it
		// (paintdrain.go) — unless the stash it was sent for is no longer the paint on screen.
		return m.foldPaintDrain(msg)

	default:
		// Every other Bubble Tea Msg belongs to a widget: route it to the focused input, which is
		// the /settings field while the pane has one open (prompteditor.go).
		return m.foldWidgetMsg(msg)
	}
}

// noteWorkflowSessionSwitch notes the one background event that is the session's news: a workflow
// child on the session's live holder hit the fault and moved the session's OWN seat (ADR 0105). It
// reports the switch so the live case can follow it; a watcher, whose journal names a server that is
// not this process's, notes it and follows nothing. A Sub-agents seat's switch moves no part of the
// session and is not noted.
func (m *Model) noteWorkflowSessionSwitch(e domain.Event) (domain.UpstreamSwitchedEvent, bool) {
	switched, ok := e.(domain.UpstreamSwitchedEvent)
	if !ok || switched.Seat != domain.UpstreamSeatSession {
		return domain.UpstreamSwitchedEvent{}, false
	}
	m.note(kindServerFallback, contactEvent, fallbackNote(switched))
	return switched, true
}

// ctrlCQuitWindow is the delay of the tick that disarms the Ctrl+C quit gesture. A lone Ctrl+C
// no longer ends the program; only a second press folded while the gesture is armed confirms the
// exit. The window runs from the first press's fold until its ctrlCResetMsg folds — never a
// wall-clock compare at the second fold, because Bubble Tea delivers messages in order, so a second
// press typed before the tick fired is folded ahead of it however backed up the fold queue is
// (ADR 0099).
const ctrlCQuitWindow = time.Second

// ctrlCResetMsg disarms the Ctrl+C quit gesture when the window closes, clearing the
// "press ctrl+c again to quit" hint when the human does not follow through. gen is the arm that
// scheduled it (Model.ctrlCGen); a tick for an earlier arm is a no-op.
type ctrlCResetMsg struct{ gen int }

// escStopWindow is the delay of the tick that disarms the Esc stop gesture. A lone Esc no longer
// kills a running turn; only a second press folded while the gesture is armed confirms it. The
// window runs from the first press's fold until its escStopResetMsg folds (or the worker unwinds)
// — never a wall-clock compare at the second fold, which re-armed instead of stopping whenever a
// loaded program folded the two presses a window apart (ADR 0099).
const escStopWindow = time.Second

// escStopResetMsg disarms the Esc stop gesture when the window closes, clearing the
// "press esc again to cancel" hint when the human does not follow through. gen is the arm that
// scheduled it (Model.escGen); a tick for an earlier arm is a no-op.
type escStopResetMsg struct{ gen int }

// keyClaimant is one surface's answer to "is this keypress yours?" — the unit [keyClaimOrder]
// states the overlay precedence in, so the order is a list to read rather than a run of hand-written
// guards to trace.
type keyClaimant struct {
	// name is the surface as the precedence documentation names it. It is what
	// TestKeyClaimOrderMatchesTheDocumentedPrecedence reads, and it is why an entry can be pinned
	// without calling it.
	name string
	// open reports whether the surface is up and entitled to be asked at all — the state gate the
	// hand-written guard carried in its `if`. A nil open means "always ask": the surface's own claim
	// function is then the whole test, which is what a pane that is closed answers false to anyway.
	open func(Model) bool
	// claim asks the surface for the key and reports whether it took it. It returns the Model to
	// carry on with: the surface's own when it claimed, and — for the one walker below that leaves
	// state behind on the way past — the walked one even when it did not.
	claim func(Model, tea.KeyPressMsg) (Model, tea.Cmd, bool)
}

// modalClaim adapts a MODAL surface's key handler — one that swallows every key it does not act on
// — to the claimant contract: while the surface is open every key that reaches it is its own, so the
// claim is total. The frame chords never reach it: [Model.frameChord] answers ctrl+c and ctrl+l
// ahead of every claimant.
//
// The type assertion is this package's own contract rather than a hope: every key handler in it
// returns the [Model] it was handed, widened to tea.Model only because that is what Update returns.
func modalClaim(key func(Model, tea.KeyPressMsg) (tea.Model, tea.Cmd)) func(Model, tea.KeyPressMsg) (Model, tea.Cmd, bool) {
	return func(m Model, msg tea.KeyPressMsg) (Model, tea.Cmd, bool) {
		next, cmd := key(m, msg)
		return next.(Model), cmd, true
	}
}

// acceptedModel narrows what a pane's ACCEPT hands back — the widened (tea.Model, tea.Cmd) every one
// of them returns, because that is the signature Update's key path wants — to the concrete Model the
// click chain carries, and passes the Cmd through untouched. A click activates the same accepts the
// keyboard does (submitAnswer, resolveApproval, acceptPicker, the browser's accept, acceptAutocomplete),
// so every pane's click handler goes through this ONE assertion instead of writing its own.
//
// The assertion is this package's own contract rather than a hope, the very one modalClaim makes above:
// every handler in it returns the Model it was handed, widened only at the seam.
func acceptedModel(next tea.Model, cmd tea.Cmd) (Model, tea.Cmd) {
	return next.(Model), cmd
}

// paneClaim adapts a SOFT-MODAL surface's key handler — one that claims the few keys it acts on and
// lets every other key go where it always went — to the claimant contract.
//
// A pane that did not claim keeps nothing: the Model it returns on that path is dropped, exactly as
// the hand-written `if handled` guards dropped it. Only the walker below is trusted with state it
// did not claim for.
func paneClaim(key func(Model, tea.KeyPressMsg) (bool, tea.Model, tea.Cmd)) func(Model, tea.KeyPressMsg) (Model, tea.Cmd, bool) {
	return func(m Model, msg tea.KeyPressMsg) (Model, tea.Cmd, bool) {
		handled, next, cmd := key(m, msg)
		if !handled {
			return m, nil, false
		}
		return next.(Model), cmd, true
	}
}

// reportClaim is the named report's key contract in the shape [paneClaim] adapts — [Model.reportKey]
// with the kind filled in, so a report's row of the pane table ([reportPaneRow]) names its kind and
// no forwarder.
func reportClaim(r reportKind) func(Model, tea.KeyPressMsg) (bool, tea.Model, tea.Cmd) {
	return func(m Model, msg tea.KeyPressMsg) (bool, tea.Model, tea.Cmd) { return m.reportKey(r, msg) }
}

// keyClaimOrder is the overlay precedence [Model.handleKey] walks, top rung first — after the frame
// chords, which no rung is ever asked for ([Model.frameChord]): the modal overlays that own the
// keyboard while they are up, then the report panes that claim only their own keys, then the
// decision prompt's soft rung (an approval's menu and rule field, an ask's ⏎, esc and choice keys),
// then the run view and navigation mode's cursor — and only then the frame's own verbs, the
// switches in handleKey itself, which hold no pane's keys.
//
// The order is load-bearing, which is why it is data: every rung states what its surface claims and
// why it can neither rise nor fall in the list, and TestKeyClaimOrderMatchesTheDocumentedPrecedence
// fails if the sequence changes. The eleven pane rungs are DERIVED from the pane table: each pane's row
// carries its rung ([paneRank], panes.go) beside its gate and its claim, and init() lists the panes in
// rank order ([keyClaimRungs]), each read off its row ([paneClaimant]) — so what a pane DOES with a
// key and WHEN it is asked are both stated once, on its row, together with why it sits where it does.
// The two rungs that are not panes — the run view and navigation mode — follow them, carried with
// their reasons on [transcriptClaimants]. Adding a pane's keys is its row and its rank; adding any
// other surface is one entry there plus its key contract in its own file — never another `if` in
// handleKey.
//
// It is assigned in panes.go's init() rather than by a declaration-time initializer, because every
// variable initializer runs before the init function that fills the pane table: a list built here
// would read zero rows.
//
// The entry buys more than routing: the walk freshens the transcript's scroll clamp after any claim
// that moved a pane's height ([Model.claimKey]), so a surface added here has its height settled
// before the key's own Update ends, and its author lays nothing out.
var keyClaimOrder []keyClaimant

// transcriptClaimants are the rungs of [keyClaimOrder] that are not panes, in the order they close it:
// they sit under every pane's rung, the run view first and navigation mode last of all.
var transcriptClaimants = []keyClaimant{
	{
		// An open run view claims two keys — esc, which goes one level up (runview.go, ADR 0063), and
		// ctrl+x, which stops the run on screen (ADR 0086 D5) — and lets every other key fall
		// through, so typing, scrolling and the block cursor's own gestures work inside a view exactly
		// as they do outside it. Its ctrl+x steps aside for a block cursor standing on a delegation's
		// row, so the rung below stops the row the human is pointing at instead.
		//
		// It sits BELOW every pane's rung because each of them answers its own esc first: a report a
		// keystroke opened is dismissed by the esc the human means for it, and the view is still there
		// behind it. It sits ABOVE navigation mode because esc is the way OUT of the view, and a
		// highlight standing on the view's transcript is left by the same key ([Model.upRun] drops
		// it) — one press, one level, rather than a press spent leaving a mode the human did not think
		// they were in. A cursor standing in the side panel is the exception (ADR 0111): the panel is
		// not the view, so esc there leaves only the mode and the view's claimant steps aside for it.
		//
		// The gate keeps it shut while a pane is waiting for an answer, where esc already means cancel
		// (ask.go, approval.go): that is also what keeps the double-tap stop reachable from those two
		// states alone, and everywhere else inside a view esc never arms it (statusRight says so).
		name:  "run view",
		open:  Model.runViewOwnsEsc,
		claim: paneClaim(Model.runViewKey),
	},
	{
		// Navigation mode — the modal cursor over the transcript and the side panel — claims its keys
		// last of the claimants and ahead of the switches in handleKey, because several of them — ⏎,
		// esc, ←/→ — are the frame's own verbs and the mode exists to borrow them (blockcursor.go,
		// design call 7, ADR 0111). It is entered by ⌥↑/⌥↓ and left by esc or by typing, and the typing
		// case is why its Model is taken whether or not the key was claimed: the printable key that ends
		// the walk goes on to the prompt box with the mode already off. It is the one claimant whose
		// unclaimed Model is kept, which is what [keyClaimant.claim] documents.
		name:  "navigation mode",
		claim: Model.blockCursorKey,
	},
}

// claimKey walks one claim order against a keypress: each surface that is open is asked whether the
// key is its own, the first one that claims it answers, and nothing further down the order ever sees
// the key. It reports the Model to carry on with — the walked one whether or not the key was claimed,
// because one claimant leaves state behind on the way past ([keyClaimant.claim]) — that surface's
// command, and whether anything claimed at all.
//
// The order is a PARAMETER rather than [keyClaimOrder] read directly, so the walk — and the freshness
// repair below, which settles a pane's height for panes nobody has written yet — can be exercised
// against a surface that is not on the list (model_test.go).
func (m Model) claimKey(order []keyClaimant, msg tea.KeyPressMsg) (Model, tea.Cmd, bool) {
	for _, claimant := range order {
		if claimant.open != nil && !claimant.open(m) {
			continue
		}
		next, cmd, claimed := claimant.claim(m, msg)
		m = next
		if !claimed {
			continue
		}
		// A claim is where a pane's HEIGHT moves: a filter rune prunes its rows, ^a widens its listing,
		// esc closes it altogether. The viewport widget is sized to the rows the transcript is DRAWN on
		// (layout), so a pane redrawn at a new height leaves the scroll clamp measuring the frame
		// before it, and strands that many transcript lines under the clamp until the height is
		// settled. Update's tail settles it anyway ([Model.settle]); repairing it HERE as well — the
		// one place every pane's keys are routed through — keeps the claim's own Model fresh for
		// whatever the arm reads of it next, and a surface added to the order inherits the freshening
		// without its author knowing layout() exists.
		m.freshenTranscriptClamp()
		return m, cmd, true
	}
	return m, nil, false
}

// frameChord answers the frame chords — the two keys whose meaning belongs to the frame rather than
// to whatever surface is up — and reports whether msg was one. [Model.handleKey] asks it ahead of
// every claimant in [keyClaimOrder] — the approval pane's rule field among them, on the prompt's rung — so a modal pane that
// claims every other key never sees these two: a quit and a repair must be reachable from under any
// pane, or the one way out of a pane the human cannot read (a terminal that smeared it) is gone.
//
//   - ctrl+c: a lone press no longer quits — a stray hit must never drop the human out of a session.
//     The first press arms the gesture (and shows the hint via statusRight); a second press folded
//     while it is still armed confirms the quit, however long the fold queue held it. Only the tick
//     disarms it (ctrlCResetMsg), and it is ordered behind any press typed before it fired (ADR 0099).
//   - ctrl+l: the readline/terminal meaning of the key — redraw — and here it is a repair tool. The
//     renderer paints each frame as a DIFF against its own model of the screen, so a terminal that
//     disagrees with that model about where a write landed leaves cells the diff believes are already
//     correct and never repaints (the Windows ghosting: see docs/plans/archived/2026-08-06 - 04 -
//     windows-tui-ghosting-plan.md). tea.ClearScreen drives the renderer's MoveTo(0,0) + Erase(),
//     which marks the whole screen for a full repaint on the next frame — the same resync a terminal
//     resize performs, without resizing. It steals nothing: the textarea binds no ctrl+l (its
//     bindings are set in newPromptEditor / lineEditor.singleLine).
//
// Neither touches the state of the pane it passes through. The one exception is the every-keypress
// contract: a drag-selection loses its highlight to either chord exactly as it does to any other key.
// handleKey's own clears (m.sel, dropRecall) have run before this is asked, and the /settings edit
// field's span is dropped HERE, because the chord never reaches [Model.settingsKey], the chokepoint
// that otherwise clears it.
func (m Model) frameChord(msg tea.KeyPressMsg) (Model, tea.Cmd, bool) {
	switch msg.String() {
	case "ctrl+c":
		m.settings.sel = fieldSel{}
		if !m.lastCtrlC.IsZero() {
			next, cmd := m.quit()
			return next.(Model), cmd, true
		}
		m.lastCtrlC = time.Now()
		m.ctrlCGen++
		gen := m.ctrlCGen
		return m, tea.Tick(ctrlCQuitWindow, func(time.Time) tea.Msg { return ctrlCResetMsg{gen: gen} }), true
	case "ctrl+l":
		m.settings.sel = fieldSel{}
		return m, tea.ClearScreen, true
	}
	return m, nil, false
}

// handleKey routes a keypress against the current state. Esc cancels an in-flight worker (and
// is otherwise a no-op); Ctrl+C twice — the second folded before ctrlCResetMsg disarms the first — quits; Ctrl+L forces a full repaint
// and changes nothing else — both under every pane, modal ones included ([Model.frameChord]). Enter submits at idle — the
// box plus any interjections a stop or an error left held, even on an empty box — answers a
// pending ask, dismisses an error, and while a worker runs STAGES what was typed as an
// interjection, launching nothing, so the single-worker invariant the seam relies on still
// holds. Other keys feed the input wherever the box is editable (idle, ask, running —
// inputEditable), and scroll the transcript at the inert states; PgUp/PgDn scroll in every state,
// which is what a running Exchange leaves the keyboard for reading with (ADR 0025).
func (m Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	// Any keypress drops a mouse drag-selection: typing past it, navigating, or submitting all
	// move on from what was selected, and clearing here (before the value can change) keeps the
	// selection's cached visual coordinates from ever going stale (mouse.go). Backspace and Del are
	// carved OUT of that meaning — they DELETE what is selected rather than move on from it — so
	// the span is stashed on the way past. The clear itself stays unconditional: whichever branch
	// below claims the key, the stale coordinates are already gone.
	sel := m.sel
	m.sel = fieldSel{}

	// And any click-armed row goes with it, for the same reason one step along: the latch means "the
	// POINTER put the highlight here", and a key that walks the list — or any other key, which is a
	// human doing something else entirely — has moved on from that. It is dropped HERE rather than in
	// each pane's key handler so no pane can forget, and unconditionally: whichever branch below
	// claims the key, an activating click must not inherit a row the keyboard has since left
	// (mouse.go, clickArm).
	m.clickArmed = clickArm{}

	// Recall mode ends on any keypress for the same reason and by the same shape: it means "the box
	// holds a recalled entry the human has not acted in", and a keypress IS acting in it. The two
	// arrows that are recall itself are carved out the same way the destructive keys are — the walk's
	// position is stashed on the way past and read back by recallKey (recall.go) — so the clear can
	// stay unconditional and no branch below has to remember to end the mode. The entries are not
	// mode: they survive every key.
	rec := m.recall
	m.dropRecall()

	// The frame chords come first, ahead of every claimant: ctrl+c and ctrl+l keep their frame meaning
	// under every pane, modal ones included ([Model.frameChord]).
	if next, cmd, isChord := m.frameChord(msg); isChord {
		return next, cmd
	}

	// The overlay claim order. Each surface in [keyClaimOrder] is asked, in that order, whether the
	// keypress is its own; the first one that claims it answers, and nothing further down the list
	// ever sees the key ([Model.claimKey] walks it). The order is load-bearing — it is stated once,
	// as data, with each entry carrying the reason it sits where it does — and a claimant that did
	// not claim still hands back the Model, because one of them leaves state behind on the way past.
	m, claimCmd, claimed := m.claimKey(keyClaimOrder, msg)
	if claimed {
		return m, claimCmd
	}

	switch msg.String() {
	case "esc":
		// Esc never ends the program; it only cancels an in-flight worker. At idle/errored it
		// is a no-op (use Ctrl+C twice to exit), so a reflexive Esc never quits.
		//
		// While watching there is no worker of the watcher's to cancel: esc leaves the watch and goes
		// back to the parked session (watch.go). A run view or pane open in the watch claimed it above;
		// no decision pane stands in a watch — the requests that open one wait for its end
		// (watchRouteHeld), and the idle offers ask a hold that includes the watch.
		if m.watch.isActive {
			left, redelivered, gitRead := m.leaveWatch()
			return left, tea.Batch(redelivered, gitRead)
		}
		// Everywhere else a worker runs — including under a conversation's approval pane, which
		// declines its esc to this case (approvalKey, approval.go) — a lone Esc no longer kills the
		// turn; the ask pane and a background workflow's prompt claimed theirs above. The
		// first press arms the gesture (and shows the hint via statusRight); a second press
		// folded while it is still armed stops the worker, however long the fold queue held it.
		// Only the tick (escStopResetMsg) or the worker unwinding (finishWorker) disarms it, and
		// the tick is ordered behind any press typed before it fired (ADR 0099).
		if !m.busy() {
			return m, nil
		}
		if !m.lastEsc.IsZero() {
			// Disarm BEFORE stopping: statusRight's armed branch sits above every occupant, so a
			// stamp left standing would keep "press esc again to cancel" on an idle status line for
			// the rest of the window after the worker unwound.
			m.lastEsc = time.Time{}
			m.stopWorker()
			return m, nil
		}
		// The UI's own timer, not a session stamp: the esc-again window is the human's, so it runs on
		// the wall clock even while a watch is folding (sessionNow is for when the session did something).
		m.lastEsc = time.Now()
		m.escGen++
		gen := m.escGen
		return m, tea.Tick(escStopWindow, func(time.Time) tea.Msg { return escStopResetMsg{gen: gen} })
	case "ctrl+g":
		// The NOW send (ADR 0025, amended 2026-10-05). While a worker runs it stages the message as ⏎
		// does, marked now: a running sub_agent group skips its members not yet started instead of
		// letting the whole wave finish first — in the main prompt and, addressed to the child on
		// screen, in a run view. At idle there is no wave to cut short, so it submits exactly as ⏎
		// does. Under a pane — an approval, a question, an error — it does nothing: the box belongs
		// to the decision in front of it, and there is no message to send now. The prompt's rung
		// declines it, so it lands here and does nothing.
		switch m.state {
		case stateIdle:
			return m.sendAtIdle()
		case stateRunning:
			return m.stageWhileRunning(true)
		default:
			return m, nil
		}
	case "enter":
		switch m.state {
		case stateIdle:
			return m.sendAtIdle()
		case stateRunning:
			// Staged, never launched (stageWhileRunning); an ordinary ⏎ row lets a running
			// sub_agent wave finish before it lands — ctrl+g is the send that skips its queued members.
			return m.stageWhileRunning(false)
		// At an approval or an ask the prompt's rung claimed ⏎ above (approvalKey, askKey): it sends
		// the answer or takes the menu's highlighted row, latched until the pane arms.
		case stateErrored:
			// Dismiss the error and return to idle so the next message can be sent. With a queue
			// held by the fault (ADR 0025) that is deliberately TWO presses: this one clears the
			// error, the next sends what was held. An error the human has not finished reading
			// must not be answered by firing off their queued remarks.
			m.lastErr = nil
			m.state = stateIdle
			// The commands queued before the fault run at this idle — after the error is cleared,
			// before any held message is sent (that stays the next ⏎'s) — so a /clear typed at this
			// idle can never run ahead of the commands queued before it.
			return m.runDeferredCommands()
		default:
			return m, nil
		}
	case "tab":
		// The suggestion band's one affordance: with the band showing and no menu of its own open, tab
		// opens the "/" menu over exactly the skills that band names (openSuggestMenu, autocomplete.go),
		// so the advice can be acted on without retyping an id already on the screen.
		//
		// It is answered HERE, past the claim order, which is what leaves every other tab exactly as it
		// was: the dropdown's second accept key while a menu is up (autocompleteKey claims it above),
		// and the textarea's own key everywhere else — the fall-through this case takes when the band
		// is not showing, since the branch simply ends and the routing below carries on.
		//
		// Gated on the live states for the same reason the overlay is (keyClaimOrder): the hints are
		// re-derived at idle and while a worker runs and nowhere else, so at an approval or an ask they
		// are whatever the last edit left — and a menu opened over a decision surface is the one thing
		// dismissAutocomplete exists to prevent.
		if m.state.live() && m.hasSkillHints() {
			m.openSuggestMenu()
			m.layout() // the popup's rows come out of the transcript's (frameRowPlan)
			return m, nil
		}
	case "shift+tab":
		// Cycle the autonomy mode one rung up the privilege ladder (wraps Auto → Plan). Live in
		// every state (idle, running, awaiting approval/answer): SetMode is goroutine-safe, so the
		// change can race-free overlap a running Step and takes effect on the next tool call.
		// While watching, the engine in hand is the inert one and the session is someone else's:
		// the chord is refused like every other engine setter ([Model.watchRefusal]).
		if flash, refused := m.watchRefusal(); refused {
			cmd := m.showFlash(flash)
			return m, cmd
		}
		next := domain.NextMode(m.opts.Mode)
		m.eng.SetMode(next)
		m.opts.Mode = next // the footer renders the mode from opts.Mode (footerContent)
		m.layout()
		return m, nil
	}

	// PageUp/PageDown scroll the transcript in every state. They have no meaning in the input
	// box, so intercept them before the state-gated routing below — the wheel does the same via
	// MouseWheelMsg (Update), everywhere but over an overflowing box, whose draft it scrolls
	// (draftWheel, mouse.go); the other scroll keys stay state-gated so typing is unaffected.
	switch msg.String() {
	case "pgup", "pgdown":
		return m.scrollViewport(msg)
	}

	// Wherever the box is editable the keys type into it: idle (a message to send), awaiting an
	// ask_user answer (the borrowed answer box), and — the deliberate behavioural change this
	// feature ships — while a worker runs, where ⏎ stages the message as an interjection
	// (inputEditable; ADR 0025). Enter is handled above; everything else is an edit.
	if m.inputEditable() {
		// Backspace and Del take the SELECTION when the box holds one — the carve-out the chokepoint
		// above stashed the span for. The predicate is exactly what paints the highlight
		// (highlightInput, mouse.go): an active, non-empty span (fieldSel.nonEmpty). Anything less would let a span the
		// human cannot see swallow the keypress — a release that copied nothing leaves the offsets
		// standing with active false, and a collapsed span is a caret, not a selection.
		//
		// The order against the empty-box case below is deliberate rather than incidental: a
		// selection implies a non-empty box, so the two can never both apply, and saying so here
		// keeps it true if either side ever moves.
		if sel.nonEmpty() {
			switch msg.String() {
			case "backspace", "delete":
				cmd := m.editDraft(draftCut(sel), draftRederive) // the value changed: re-derive the overlay, as a typed edit does
				m.layout()                                       // re-flow: the box shrinks as the cut unwraps rows
				return m, cmd
			}
		}
		// The line count answers "not empty" for a multi-line draft without joining its lines.
		if m.input.LineCount() <= 1 && m.input.Value() == "" && msg.String() == "backspace" {
			// Backspace on an empty input un-does the last thing staged: it lifts the band's row
			// nearest the box back into it — the newest queued command, and with none queued the
			// newest queued interjection — and with no row queued at all it drops the newest pending
			// image. A skill is not staged beside the text — it is a /token IN it, deleted like any
			// other word.
			if popped, ok := m.popDeferredCommand(); ok {
				return popped, nil
			}
			if popped, reload, ok := m.popInterjection(); ok {
				return popped, reload
			}
			// With nothing queued, the newest pending image goes — the attach line above the box is
			// the last staged thing nearest it.
			if m.dropLastImage() {
				return m, nil
			}
		}
		// ctrl+v asks the clipboard for an image before it pastes text: the probe runs off the
		// Update loop and its answer either attaches the image or reads the clipboard's text, which
		// pastes through the bracketed paste's edit path (foldClipboardImage, foldClipboardText).
		if msg.String() == "ctrl+v" {
			return m, clipboardImageCmd(m.opts.Workspace)
		}
		// ↑/↓ walk this workspace's recorded prompts while the box is empty or holds an untouched
		// recalled entry (recall.go). It sits immediately before the fall-through because that is the
		// arrows' other duty — moving the caret — and recall may only take them where it has something
		// to show: recallKey claims nothing on a typed draft, at the ask, or with no entries at all, so
		// a box the human is working in never loses its cursor keys.
		if next, handled := m.recallKey(msg, rec); handled {
			return next, nil
		}
		cmd := m.editDraft(draftMsg(msg), draftRederive) // type the key, then re-derive the overlay from the edited input
		m.layout()                                       // re-flow: the input box auto-grows as the message wraps to more rows
		return m, cmd
	}
	// At the inert states — errored (⏎ dismisses) and a live approval whose rung declined the key
	// (approvalKey) — the keys scroll the transcript instead, and where the scroll leaves the view sets the
	// follow policy (scrollViewport): off the bottom holds the position, back at the bottom follows
	// the tail again. While running the transcript scrolls by PgUp/PgDn (intercepted above) and the
	// mouse wheel, the keyboard being the input's now.
	return m.scrollViewport(msg)
}

// scrollViewport routes a key or wheel event to the viewport and re-derives attachment from
// where that scroll left the view: the scroll position IS the policy. At the very bottom means
// follow — refreshViewport keeps the view on generated output as it streams; anywhere else means
// hold exactly there, so reading history is not yanked back by the streaming reply. Detach is
// therefore not a latch: scrolling up detaches, scrolling back down to the bottom resumes
// following, and on a transcript that fits the window there is nothing to detach from (AtBottom
// is always true there). Its tail, [Model.settleUserScroll], is the ONLY place a scroll sets
// detached — the funnel every user scroll goes through, the drag-select edge auto-scroll
// (mouse.go) included, since that scroll too is the human's pointer — which is what keeps a
// programmatic reposition inside refreshViewport from ever reading as a human scroll. A partial
// paint is completed first ([Model.completePaint]): a scroll away from the tail moves onto rows only
// the full paint lays, and the offset it lands on is numbered against the full paint's lines.
func (m Model) scrollViewport(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.completePaint()
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	m.settleUserScroll()
	return m, cmd
}

// settleUserScroll is the tail every user scroll ends on, whatever moved the offset: the short-screen
// floor first, then the follow policy read off where the view came to rest ([Model.scrollViewport]).
func (m *Model) settleUserScroll() {
	m.floorShortScreenOffset()
	m.detached = !m.viewport.AtBottom()
}

// submit parses the input through the chat mini-language and routes it: a recognised
// /command goes to runCommand; anything else is a message sent to the agent (with its @file
// references extracted for the loop to resolve). It records the user message, switches to
// running, stores the worker's CancelFunc (C4), and batches the worker Cmd with the spinner
// tick. Only reachable from stateIdle, so the single-worker invariant holds.
//
// A queue held over from a stop or an error is itself something to send (ADR 0025), so ⏎ here is
// never merely "send the box": the held rows go out with it as ONE message — them first, oldest
// first, the box's own text last, because it is the newest thing the human wrote. That is also why
// an EMPTY box is not always a no-op: with rows held, ⏎ is what sends them.
func (m Model) submit() (tea.Model, tea.Cmd) {
	// The line VERBATIM, read before anything empties the box: what ↑ hands back has to be what the
	// human typed, @refs and /tokens included, not the parse of it (recall.go). Only the paths that
	// actually send or run record it — a refusal leaves the line in the box, where ↑ would be an
	// insult — and an empty box records nothing, which is also the "⏎ sends the held queue" case:
	// those rows were recorded when they were staged.
	sent := m.input.Value()
	var record tea.Cmd

	parsed := m.submitLine()
	if parsed.kind == kindCommand {
		// A whole-input invocation IS the command line — nothing else was typed — so emptying the
		// box is exactly stripping the verb. runCommand does not touch the editor: its other caller,
		// the dropdown's accept path, cuts the token out and deliberately keeps the rest of the draft.
		m.promptEditor.reset()
		if parsed.recallable() {
			// A /command line is an input the human sent (decision 3) — except the session-reset
			// pair, whose noRecall flag keeps it out of the walk entirely (commandSpec).
			m, record = m.recordSend(sent)
		}
		if !m.commandRunnable(parsed) {
			// Idle, but a /bg launch holds the engine off the loop (holdBgLaunch): an idle-only verb
			// waits for it to land (foldBgStarted drains it), as it waits for a worker.
			next, cmd := m.queueCommand(parsed)
			return next, tea.Batch(cmd, record)
		}
		next, cmd := m.runCommand(parsed)
		return next, tea.Batch(cmd, record)
	}
	if parsed.kind == kindUnknownSlash {
		return m.refuseUnknownSlash(parsed)
	}
	held := len(m.pendingInterjections) > 0
	if parsed.recipe != "" && held {
		// A recipe line launches only while it LEADS the message the engine opens with
		// (domain.UserInput), and the flush would seat it behind the held rows (joinedInterjections),
		// where it would attach the recipe's body instead of running it. It is never merged: the
		// line stays in the box until the held rows are sent or taken back.
		return m.refuseRecipe(recipeHeldNote(parsed.recipe))
	}
	// Nothing to send only when there is neither text NOR a held row NOR a pending image. A message
	// that is only a skill token ("/grill-me") HAS text — the token itself — so it sends, which is
	// the owner's edge default: "just run the skill"; one that is only an image sends the image.
	if parsed.text == "" && !held && len(parsed.images) == 0 {
		return m, nil
	}
	if m.prebound() {
		// There is no engine to send to yet, and the human has not been asked which server to build
		// one on since they closed the pane that asked (ADR 0036 decision 3). Ask again rather than
		// merely refuse: the ONE act standing between this message and the model is a keystroke on
		// the picker that comes back up, and the message stays in the box while they make it
		// (preboundRefusal).
		return m.preboundRefusal()
	}
	if note, refused := m.exchangeRefusal(); refused {
		// A refusing hold stands: a session load or a /bg launch is reading the Agent off the loop, a
		// git action is rewriting the workspace the Turn would read, or a launcher verb owns the
		// server this message would go to (ADR 0029 D5). An Exchange opened now would race it, so the
		// line stays in the box — and a held queue stays held — and ⏎ sends the very same message
		// once the hold has released. The hold is asked before the upstream gate, so when both
		// refuse, the hold's note is the one said.
		m.transcript.addNote(note)
		return m, nil
	}
	if m.blockedUpstream() {
		// There is nothing to send to right now — and the typed message stays exactly where it is:
		// the human wrote it, the server's absence is not their mistake, and re-typing it once the
		// server comes back would be the actual insult. Nothing else about the state moves (no
		// worker, no reset, and a held interjection queue stays held).
		//
		// OFFLINE, the ⏎ is also a question the heartbeat can answer at once: the server is checked
		// now and the message goes the moment that check finds it back, as long as the box still
		// holds what it held here; a failed check refuses it then (checkThenSend). LOADING, the same
		// check holds the message until a beat finds the load finished. Still connecting — no model
		// bound yet, the first beat already out — the refusal is the whole answer.
		if m.hb.isNotServing() {
			return m.checkThenSend(sent)
		}
		m.transcript.addNote(m.upstreamBlockNote())
		return m, nil
	}
	if m.eng.InExchange() {
		// The session was restored mid-task and the human typed a fresh message instead of
		// /continue: their new intent supersedes the stale half-Exchange (Esc-parity). Settle the
		// open Exchange so the Submit below is accepted — a Submit while InExchange is rejected with
		// ErrInputPending — keeping the Turns that finished before the interruption, exactly as the
		// cancel fold does; only /clear throws them away. The note says the work stands and where
		// the new message continues from. The restored prompt is not marked aborted here: the
		// record's own mark (or its absence) already says what happened to it.
		m.eng.SettleExchange()
		m.transcript.addNote(interruptedSettledNote)
	}
	in := parsed.userInput()
	// Where the /tokens sit in the text that is about to become the block — the parse's own offsets
	// for a plain send, re-based onto the composition when the held rows join it below.
	spans := parsed.skillSpans
	if held {
		// The held rows and the box become one unmarked user message (joinedInterjections), which
		// is what keeps the derived Exchange opening trivially correct: exactly one of them opens
		// the Exchange, whether the human sent one message or five.
		in, spans = m.joinedInterjections(parsed)
		in.Images = parsed.images // the held rows stay text-only; the images are the box's own
		m.pendingInterjections = nil
	}
	// The band's advice has been given: every skill it was naming is spent for the session
	// (spendSkillHints, ADR 0061). It happens HERE — past every refusal above, before the box is
	// emptied — because this is the first line submit reaches that is committed to sending, and it
	// is the line both send shapes reach: the plain message and the ⏎ that flushes the held queue.
	m.spendSkillHints()
	m.promptEditor.reset()         // empties the textarea, closes the overlay, clears the skill region
	m.images = nil                 // the pending images ride this send (in.Images): the line above the box goes
	m, record = m.recordSend(sent) // the send is committed: this line is recallable from here on
	m.detached = false             // a fresh prompt re-arms follow-the-tail: sending means "done reading history"
	m.transcript.addUserWithImages(in.Text, spans, in.Images)
	// The first prompt of a fresh Session record also NAMES it: one cosmetic out-of-band completion
	// fired here, in parallel with the Exchange this prompt starts, so a single-slot server answers
	// it between Turns 1 and 2 (autotitle.go). It drives no engine and enters no transcript — it
	// simply rides along in the batch below, and is nil whenever nothing should fire.
	nameCmd := m.maybeAutoTitle(in.Text)
	next, cmd := m.launchExchange(in)
	return next, tea.Batch(cmd, nameCmd, record)
}

// The notes an Exchange opener answers with while an off-loop hold stands ([Model.exchangeRefusal]):
// each names the hold it waits out.
const (
	sessionLoadHoldNote = "still loading a session — send once it has loaded"
	bgLaunchHoldNote    = "still starting a /bg launch — send once it has started"
	gitActionHoldNote   = "still running a git action — send once it has finished"
)

// exchangeRefusal reports whether a refusing hold stands (engineHolds.refusingExchange), with the
// note an opener answers with: the off-loop hold's own note, or the actuation latch's
// (actuationBlockNote). An Exchange opened under any of them would drive the Agent beside a
// goroutine reading it, read a workspace being rewritten, or send to a server being restarted.
// It is the one hold question every Exchange opener asks at the head of its ladder: the typed
// message and the held-queue ⏎ in submit, /continue and /compact in runCommand, and the completion
// flush (flushInterjections) refuse with the note; the wake asks the same holds silently
// (engineHolds.canOpenWake).
func (m Model) exchangeRefusal() (string, bool) {
	hold, refused := m.engineHolds().refusingExchange()
	if !refused {
		return "", false
	}
	switch hold {
	case holdSessionLoad:
		return sessionLoadHoldNote, true
	case holdBgLaunch:
		return bgLaunchHoldNote, true
	case holdGitAction:
		return gitActionHoldNote, true
	default:
		return m.actuationBlockNote(), true
	}
}

// submitLine parses the editor's contents for a send: the chat mini-language's parse
// ([parseInput], through the editor's own seam) with a line that opens with a Recipe skill marked
// as that recipe's launch ([parsedInput.withRecipe]). Every path that sends what the human typed —
// a submit at idle, an interjection, a message to a viewed child — reads the line through it, so
// the three agree on what is a recipe line.
func (m Model) submitLine() parsedInput {
	return m.promptEditor.submitParse(m.knownSkillID).withRecipe(m.recipeSkill)
}

// recipeSkill reports whether id names a catalog skill that carries a Recipe (ADR 0087 D6) — one a
// leading "/<id>" runs as a Workflow rather than attaching.
func (m Model) recipeSkill(id string) bool {
	if m.opts.Skills == nil {
		return false
	}
	skill, ok := m.opts.Skills.Get(id)
	return ok && skill.Recipe != nil
}

// The refusals a recipe line meets where it cannot launch. A recipe opens an Exchange of its own
// around the Workflow it runs, so it starts only from an idle prompt and only as the message's
// opening line: mid-run it would be an interjection (which the engine refuses to launch from), and
// behind held rows it would no longer lead.
const (
	recipeBusyFormat = "/%s is a recipe: it starts only when the agent is idle — send it once this exchange ends"
	recipeHeldFormat = "/%s is a recipe: it starts only on its own — send or take back the held messages first"
)

// recipeBusyNote is the refusal of a recipe line typed while a worker runs.
func recipeBusyNote(id string) string { return fmt.Sprintf(recipeBusyFormat, id) }

// recipeHeldNote is the refusal of a recipe line sent while rows are held for the next message.
func recipeHeldNote(id string) string { return fmt.Sprintf(recipeHeldFormat, id) }

// refuseRecipe refuses a recipe line where it cannot launch, with note saying why. The line is left
// exactly where it was — nothing is sent, staged, recorded or attached — so ⏎ sends it once the
// agent is idle and nothing is held, as the refusals of an offline upstream leave theirs.
func (m Model) refuseRecipe(note string) (tea.Model, tea.Cmd) {
	m.transcript.addNote(note)
	return m, nil
}

// enterRunning is the ONE launch verb: every worker launch — a typed or flushed submit
// (launchExchange), both /continue arms and /compact (commandrun.go) — enters "an Exchange is in
// flight" through it, so the writes that state is made of are spelled once, in their load-bearing
// order: the boundary (cacheBoundaryAtIdle — the last one the Model can see before the worker owns
// the engine), the worker value (worker.start: the CancelFunc the stop key calls (C4) and the
// mailbox — the Exchange's own box, or nil for a /compact nothing can be interjected into), the Bridge's copy of that mailbox (installBox), the state flip and
// the queue legend (markRunning), the opening activity phrase (the caller's: actThinking for a
// request in flight, actCompacting for a summary call — set here because nothing has come back
// yet; the first Event re-derives it, activity.go), the thinking board's commit (the last
// Exchange's thinking is finished, not inherited — thinking.go; every launch commits, which is
// what keeps a /continue or /compact from leaning on finishWorker to close a board it never
// opened), and the spinner tick (spin.arm, on a new generation of the spinner's own). It returns
// the batched Cmd the caller hands back from Update: the worker and the first tick.
//
// cmd and cancel arrive already built (startExchange, startResume, startCompact — worker.go), and
// the boundary is still the pre-Submit one: a tea.Cmd is inert until the program runs it after
// Update returns, so the Snapshot taken here precedes the Submit that rides cmd whatever the
// caller's statement order. Everything upstream of the launch stays the caller's — the parse, the
// upstream and InExchange guards, the transcript block — and the box that reaches this verb is the
// same one the worker was built over, so the two readers of the mailbox agree. Neither side lays
// out: the transcript block moved the generation, and the Update's repaint tail ([Model.settle])
// paints it.
//
// It takes a pointer because the generation bump and the frame reset must land on the Model copy
// the caller returns — so a caller binds the Cmd in a statement of its own, never
// `return m, m.enterRunning(…)` (spinnerAnim.arm).
func (m *Model) enterRunning(cmd tea.Cmd, cancel context.CancelCauseFunc, box *interjectBox, kind activityKind) tea.Cmd {
	// The session's first Exchange launch is where its start-up log stops taking notes: what arrives
	// from here on is the conversation's own and prints on its own line (layout.md, "The start-up
	// box"). Every launch shares this seam — a submit, /continue, a workflow wake, /compact — and a
	// log already closed by an earlier one stays closed.
	m.chrome.close()
	m.cacheBoundaryAtIdle()
	m.worker.start(cancel, box)
	m.installBox()
	m.markRunning()
	m.setActivity(runRef{}, kind, "")
	m.thinking.commitAll()
	tick := m.spin.arm(m.opts.UI.Spinner)
	return tea.Batch(cmd, tick)
}

// resumeRunning is the launch verb's resume half: a blocked Step that a decision has just unblocked
// — an approval verdict (sendApproval), an ask_user answer (submitAnswer) — returns the Model to
// running WITHOUT a launch. The worker never died, so there is no boundary to cache, no box to
// install and no CancelFunc to store; what the pane's departure changes is the state flip and the
// legend (markRunning), the layout — the pane is gone, so a draft it had clamped grows back
// (draftRowsCeiling) — and the spinner, re-armed on a new generation (spin.arm) because the
// tick chain died when the prompt went up. It returns that tick; the same pointer rule as
// enterRunning applies (bind it, then return).
func (m *Model) resumeRunning() tea.Cmd {
	m.markRunning()
	m.layout()
	return m.spin.arm(m.opts.UI.Spinner)
}

// markRunning is the tail the two launch verbs share and the ONLY writer of stateRunning. The
// legend the emptied box invites with follows from the flip at paint — ⏎ queues a message now, it
// does not send one (runningPlaceholder, through [Model.legend], which lets a box addressing a
// delegate keep its own invitation).
func (m *Model) markRunning() {
	m.state = stateRunning
	// The Turn's liveness is a paint input too: the last umbrella of a running Turn stays open until
	// the run's reply text shows past it, something follows it, or the Turn ends
	// (transcript.blockSettled), and this is the one place
	// a Turn — the human's own or a watched owner's — is marked running.
	m.transcript.setTurnLive(true)
}

// stopWorker cancels the in-flight worker. The worker honours the cancel at the next
// quiescent boundary and returns a cancelledMsg, which clears the state; until then the
// model stays running. A cancelled approval gate unblocks the same way (C3/C4).
//
// It switches the status line to "stopping" for that window: the cancel is not instant, the
// worker keeps emitting events until it unwinds, and the human needs to see their stop was
// registered. The phrase is sticky (foldActivity refuses to overwrite it) until finishWorker
// clears it, and it is sticky RUN-WIDE: the stop takes the whole run, delegates included, so a
// child slot still on the board is not allowed to speak over it (Model.shownSlot). Their slots are
// deliberately left standing rather than dropped here — the worker has not unwound yet, and
// finishWorker is what closes the board.
//
// It is the human's stop, so it carries no cause of its own: the engine then gives each
// delegation the cancel finds running the stop-summary a single stop gives it (ADR 0088).
func (m *Model) stopWorker() { m.stopWorkerFor(nil) }

// stopWorkerFor is stopWorker with the context cause the stop carries — nil for the human's stop,
// domain.ErrShuttingDown for a quit, which the engine reads as "fold nothing, leave at once".
//
// The first stop of a worker cancels it. A SECOND stop — esc×2 again, or a quit, while the engine
// is still settling the first (folding each delegation the cancel stopped, up to 20 s apiece) — has
// no cancel left to fire, so it stops every delegation still on the activity board instead
// (stopEveryChild): each fold in flight is cut and each fold not yet begun is skipped, and the
// worker unwinds at once (ADR 0088).
func (m *Model) stopWorkerFor(cause error) {
	if m.worker.stop(cause) {
		m.stopEveryChild()
	}
	m.setActivity(runRef{}, actStopping, "")
}

// stopEveryChild asks the engine to stop every delegation that holds a slot on the activity board
// (runActivities) — each is a run the engine may still be folding. It is called from the Update
// goroutine, which StopChild is written for (tui.go, agent/children.go).
func (m *Model) stopEveryChild() {
	for run := range m.acts {
		if run.id == "" {
			continue
		}
		if err := m.eng.StopChild(run.id); err != nil {
			// A refusal is a run that has already reported, or is being reported: its fold is
			// over, so there is nothing left for this stop to skip.
			continue
		}
	}
}

// finishWorker returns the model to a terminal state once the worker's terminal Msg
// arrives — the inverse of the launch verb (enterRunning): it releases the worker value
// (worker.finish — the CancelFunc called and cleared, the Exchange's interjection mailbox dropped)
// and clears any pending Approval or ask_user question. The new
// state is idle for a completed or cancelled Exchange, errored for a loop fault. The returned Cmd is tea.Quit when a busy quit was deferred (see quit); otherwise, when
// the Exchange settled at idle, it is the final per-session save (saveAtIdle) — the Model owns
// the engine again at this boundary, so it takes its own Snapshot — else nil.
//
// It is also where a binding change the heartbeat observed mid-Exchange is applied
// (releaseEngine): the Model owning the engine again is exactly the precondition
// Agent.Rebind states, so the deferred apply and the idle Snapshot share one boundary — unless a
// launcher verb or a /bg launch still holds the engine, whose own release applies it instead.
//
// It also clears the generation clock: a cancelled or faulted stream emits no terminal
// UsageEvent, so foldStats never zeroes genStart, and a stale start would time the *next*
// turn's tok/s from the dead one. A normal completion has already zeroed it in foldStats, so
// this is a harmless no-op there and the safety net for every abnormal terminal path.
func (m *Model) finishWorker(next uiState) tea.Cmd {
	// The worker has unwound: its child context is released (called before it is cleared — the
	// per-exchange leak worker.finish's doc names) and its mailbox has no reader left, so it goes
	// too, with any row the worker had not drained by the time it unwound. Nothing is lost — the
	// display queue (pendingInterjections) is the queue of record and still holds every undelivered
	// row. What happens to those rows next is the CALLER's ruling, not this one's: a natural
	// completion flushes them into a new Exchange (flushAfterCompletion), a stop or a fault holds
	// them for the next ⏎ (noteHeldQueue) — ADR 0025. The Bridge lets go of the box in the same
	// breath (installBox), so the engine's pre-emption seam can never read a box no worker drains.
	m.worker.finish()
	m.installBox()
	// The question this Exchange was blocked on dies with it — the Approval, the ask_user request,
	// and the ticked set that rides with the latter: no path leaves a dead request or a dead checked
	// set standing. A question that dies with its Exchange — a stop, a fault — lets go of the box
	// exactly as an answered one does, so the message it borrowed the box from comes back here too
	// (letGoOfQuestion).
	m.letGoOfQuestion()
	// And so does the answer that kept the next one silent: the next Exchange's first question
	// notifies again (notify.go).
	m.answeredInExchange = false
	m.genStart = time.Time{}
	// The worker has unwound, so every run's activity is over — the whole board goes, including a
	// sticky "stopping", which only this path clears, and any delegate slot whose child never got
	// to report (activity.go). Idle renders an empty left slot.
	m.acts = nil
	// The run is over however it ended, and what each agent thought before dying is the point of
	// the /thinking pane: a stop and a fault emit no closing MessageEvent, so this is the boundary
	// that commits every in-flight record instead of losing it (thinking.go).
	m.thinking.commitAll()
	// The run is over however it ended, so a first Esc still waiting for its confirming press has
	// nothing left to stop: disarm here instead of waiting for escStopResetMsg. statusRight's armed
	// branch sits above every occupant, so a stamp left standing would hold "press esc again to
	// stop" on an already-idle status line for the rest of the window (handleKey's esc case).
	m.lastEsc = time.Time{}
	m.state = next
	// The Turn is over, so its last umbrella settles (transcript.blockSettled) — markRunning's
	// inverse for the watcher's own run; a watched Turn ends in watchIdle instead.
	m.transcript.setTurnLive(false)
	// A background prompt the human dismissed during or before this Exchange is offered again now
	// that they are idle once more (offerWaitingPrompt, workflow.go).
	m.reofferDismissed()
	// The box invites again from the next frame — nothing is running, so ⏎ sends — by the same
	// derivation as every other state ([Model.legend]): a question that died with its Exchange has
	// just let go of the box, and a run view still open behind it takes the box back right here.
	// The prompt cleared above may have been clamping a multi-line draft to leave itself its four
	// rows (draftRowsCeiling); with it gone the box grows back to what the draft asks for.
	m.layout()
	if m.quitting {
		// A quit was requested while busy (quit deferred the exit to here); the worker has now
		// returned its terminal Msg, so its goroutine has unwound and the teardown cannot race it.
		// A binding change captured during that Exchange is deliberately dropped: the session is
		// ending, and rebinding an engine nobody will send to would only delay the exit.
		//
		// The closing flush is NOT dropped with it. This path used to exit without saving, on the
		// reasoning that the per-Turn snapshots had already captured every completed Turn — which is
		// true only of an Exchange that HAS a Turn boundary. stepToBoundary snapshots at
		// StatusTurnComplete alone, so an Exchange the model answers in one Step emits no
		// turnSnapshotMsg at all: a ⌃c⌃c landing during that first answer left the whole
		// conversation unwritten, and the session was simply gone (the flake this closes:
		// TestE2EPopupFramesLists, CI 2026-09-07, whose relaunch found an empty store). Saving here
		// is safe for exactly the reason the idle save below is — the worker has unwound and the
		// engine is the Update loop's again (C1) — and the exit then waits for the queue to drain
		// (pumpOrQuit), the same deferral quit's own flush takes.
		//
		// Only a settled Exchange is flushed. A quit that lands on a loop fault leaves with the
		// record where the last save put it, which is what the non-quitting path below does with an
		// errored end too.
		if next == stateIdle {
			cmd := m.saveAtIdle()
			if m.writeBusy || len(m.pendingWrites) > 0 {
				return cmd
			}
		}
		return tea.Quit
	}
	// The worker's hold is released, which is the boundary a binding change captured mid-Exchange
	// has been waiting for (ADR 0024). It runs BEFORE the idle save so that, when the rebind lands
	// here, the session record is stamped with the model that is now bound, notes and all. Another
	// hold still standing makes this not that boundary yet — a /bg launch reading the Agent off the
	// loop (a message can open an Exchange beside it), or a launcher verb whose server is restarting
	// (a wake can run during an actuation): the rebind stays stashed for that hold's own release
	// (releaseEngine), and reaches the record at the save that follows it.
	m.releaseEngine()
	if next == stateIdle {
		// A completed or cancelled Exchange settled at idle: persist the final conversation state
		// (the per-Turn saves captured each Turn; this catches the closing boundary, including the
		// Turns a cancel's SettleExchange kept and any note the terminal handler just added).
		return m.saveAtIdle()
	}
	return nil
}

// foldHookNotice folds one Reaction failure or queue drop into the transcript as a single ephemeral
// note (ADR 0073 §8). It is foldRoutingNotice's twin (heartbeat.go): a record and not a gate — one
// note, no state transition, no engine call — because a Reaction is an observer of this session and
// its trouble is the human's to know about, never the conversation's.
//
// The note is EPHEMERAL for the routing notice's reason, sharpened: a Reaction's failure describes
// a script that ran at one moment of one session, so a stored one would come back on every resume
// claiming a failure nobody has seen since, and five resumes would keep five of them.
func (m Model) foldHookNotice(msg hookNoticeMsg) (tea.Model, tea.Cmd) {
	m.transcript.addEphemeralNote(msg.note)
	return m, nil
}

// foldRuntimeNotice folds one line about the host process into the transcript as a single
// ephemeral note: foldHookNotice's twin, for the same reasons — a record and not a gate, and a fact
// of THIS process that a resumed session must not carry forward.
func (m Model) foldRuntimeNotice(msg runtimeNoticeMsg) (tea.Model, tea.Cmd) {
	m.transcript.addEphemeralNote(msg.note)
	return m, nil
}

// foldCancelled folds the worker's return from a cancel: the interrupted Exchange is settled — its
// finished Turns kept, and the cancelled one too once it had issued tool calls — the streamed
// partial is committed, the "cancelled" note lands behind it, and a staged queue is held rather
// than flushed.
//
// The worker cancelled at a quiescent boundary and has returned, so the engine is the Update loop's
// to touch again (C1). Settle the interrupted Exchange so the engine leaves its open-Exchange
// state: without this the Agent stays inExchange after a cancel and the next /clear or message is
// rejected with ErrInputPending — the post-Esc wedge. Settling ([Engine.SettleExchange]) rather
// than aborting is what keeps the work done before the stop: the tool Turns that finished stay in
// the conversation with the cut marked on the last of them. The cancelled Turn is one of them when
// its reply had issued tool calls: the engine settled it (ADR 0088), so every call on screen has
// already paired with the result the cancel gave it — a finished call its own, a running one
// `cancelled by the user while it ran`, an unstarted one `not run: cancelled by the user`, a
// running delegation the stopped partial result that reads `stopped by you` — and nothing on
// screen is rolled back. Only an Exchange cancelled before its first reply finished streaming has
// no Turn to keep, and falls back to the rollback that drops its opening prompt. The model's memory and the screen
// then agree about the kept Turns; the cancelled Turn's partial reached the screen only, which is
// why it is COMMITTED ([transcript.commitCancelled]) rather than left as the live preview it was —
// a preview belongs to no entry, so the next user message would render above it; committed, the
// note stands after it and the next message after both, and the session record keeps that same
// order.
//
// A stop is NOT a completion, so a staged queue is held rather than flushed: Esc stops everything,
// including what was waiting to go out (ADR 0025). The note says so once, and ⏎ on the empty box is
// what sends it afterwards. The COMMANDS queued meanwhile are the exception: they were never
// addressed to the Exchange the stop closed, so they run at this idle (runDeferredCommands),
// before the hold is stated (amended 2026-09-14).
//
// "Held" covers exactly what the worker never DELIVERED. A row it did deliver is committed history
// — kept in the conversation with the settled Turns, or dropped with a lone opening's rollback —
// and is never re-queued either way: sent is sent (owner ruling 2026-08-03). It is not the queue's
// to hold back, and the ⧖ block beside the "cancelled" note is the visible record of the model
// having read it before the stop, not a claim that it is still waiting to go out.
func (m Model) foldCancelled() (tea.Model, tea.Cmd) {
	// Only an Exchange worker has a mailbox: a cancelled /compact returns through here too, and it
	// closed no Exchange. The prompt is marked as never having reached the wire — so a fork counts
	// it out ([transcript.markAborted]) — only when the settle fell back to the rollback that
	// dropped it; a settled prompt's Exchange stands in the engine and is a real fork point.
	dropped := m.eng.SettleExchange()
	if m.worker.box != nil && dropped {
		m.transcript.markAborted()
	}
	m.transcript.commitCancelled()
	m.transcript.addNote("cancelled")
	cmd := m.finishWorker(stateIdle)
	// The commands queued while it ran are not held by the stop — they run at this idle, FIFO,
	// before the hold is stated; only the MESSAGES stay held for the next ⏎ (ADR 0025 D7, amended
	// 2026-09-14). A verb that opens a worker of its own stops the drain, and the rest wait for
	// that worker's fold.
	m, drained := m.runDeferredCommands()
	m.noteHeldQueue()
	return m, tea.Batch(cmd, drained)
}

// foldLoopError folds a loop-level fault: the interrupted Exchange is settled (its finished Turns
// kept), the error is recorded for the errored state, and a staged queue is held rather than
// flushed.
//
// A loop-level fault returns the engine to the Update loop (C1), so — exactly as on a cancel —
// settle the interrupted Exchange. Today Step never returns a mid-Exchange error (a fault surfaces
// as an ErrorEvent at a boundary), so this is a no-op guard, not a live path; but the moment Step
// *can* fault mid-Exchange, the engine would stay inExchange and the next /clear or message would
// be rejected with ErrInputPending — the same post-Esc wedge foldCancelled already prevents.
// SettleExchange is a safe no-op at a quiescent boundary, and the prompt is marked aborted on the
// same rule as there: only when the settle fell back to dropping it.
//
// A fault is not a completion either, so — exactly as on a cancel — a staged queue is held and
// noted rather than flushed: sending the human's remarks into the wreckage of a failed Exchange is
// not what they asked for (ADR 0025). Dismissing the error takes one ⏎ and sending the held queue
// the next. The commands queued before the fault wait with it — the errored state is not idle —
// and run at that dismissing ⏎ (handleKey's stateErrored case), still ahead of any held message.
func (m Model) foldLoopError(msg errMsg) (tea.Model, tea.Cmd) {
	dropped := m.eng.SettleExchange()
	if m.worker.box != nil && dropped { // an Exchange worker's fault, not a /compact's (foldCancelled's gate)
		m.transcript.markAborted()
	}
	m.lastErr = msg.Err
	m.transcript.addError("loop", msg.Err.Error(), runRef{})
	cmd := m.finishWorker(stateErrored)
	m.noteHeldQueue()
	return m, tea.Batch(cmd, m.notifyTurnEnd(true)) // a blurred window is told the Turn failed (notify.go)
}

// quit ends the program. On a clean quit — idle or errored, where the worker has already
// returned — it first snapshots the conversation to the host saver; the Agent is
// single-goroutine, so reading it from the Update goroutine is only safe once no worker
// owns it (the busy() states). While busy it cancels the in-flight worker and DEFERS the
// exit: returning tea.Quit here would let runRoot's deferred mcpClient.Close()/agent.Close()
// run while the worker is still inside Step (benign while Close is a no-op, a use-after-close
// the moment it gains its teardown — cmd/apogee/wire.go). Arming quitting instead makes the
// worker's single terminal Msg fire tea.Quit via finishWorker, once the goroutine has
// unwound. Snapshotting the last boundary mid-run stays deferred (plan §6.1; handoff 16).
//
// The clean quit's closing flush is DEFERRED too, for a second reason: it is scheduled on the
// record-write queue like every other save rather than written straight at the host. A synchronous
// Save beside an in-flight Rename reads the host's active session before that rename has mirrored
// the new title onto it, so the exit could write the pre-rename title back over the name the human
// just chose (audit 2026-08-01 follow-up). So a quit with anything on the queue arms quitting and
// exits from the fold that finds the queue drained (pumpOrQuit) — which is also the point at which
// the browser writes asked for on the way out have landed. With nothing to flush and an idle queue
// it still exits on the spot.
//
// Staged interjections do not hold the exit up and are not sent on the way out: they are
// session-ephemeral by decision (ADR 0025 — a session records what was committed), so a quit
// requested with rows queued simply exits, and the deferred exit beats the terminal fold's flush
// (flushAfterCompletion).
func (m Model) quit() (tea.Model, tea.Cmd) {
	// A watch ends first, so everything below — the stop, the closing flush — acts on the
	// watcher's own session and engine, never on the watched view (watch.go).
	m, redeliver, gitRead := m.leaveWatch()
	next, cmd := m.quitSession()
	return next, tea.Batch(redeliver, gitRead, cmd)
}

// quitSession is quit past the watch: the prompt-pane dismissal, the MCP dials' stop, the busy stop
// or the closing flush.
func (m Model) quitSession() (tea.Model, tea.Cmd) {
	// A background workflow's prompt pane stands at idle with no worker to wait for: it goes back
	// to the engine's queue first, so the quit is the idle one below.
	if m.workflowPromptOrigin() != nil {
		m, _ = m.dismissWorkflowPrompt()
	}
	// Every exit below is the program leaving, so the MCP dials stop here, ahead of all three: the
	// immediate one never sets quitting, which the holdQuitting gates alone would miss.
	m.stopMCP()
	if m.busy() {
		// A quit is the program leaving, so the cancel carries that cause and the engine settles
		// the run without folding a single delegation (ADR 0088).
		m.stopWorkerFor(domain.ErrShuttingDown)
		m.quitting = true
		return m, nil
	}
	cmd := m.saveAtIdle() // the closing flush joins the queue; nil when there is nothing worth saving
	// A footer git action still running defers the exit as a queued write does: the git child is
	// the program's to wait for, and its completion fold fires the exit (foldGitActionDone) once
	// the write queue has drained too.
	if m.writeBusy || len(m.pendingWrites) > 0 || m.holds.has(holdGitAction) {
		m.quitting = true
		return m, cmd
	}
	return m, tea.Quit
}

// busy reports whether a worker is in flight — [uiState.busy] asked of this Model's state. The
// Model-level spelling is what the call sites read; the set itself is stated once, on the state.
func (m Model) busy() bool { return m.state.busy() }

// ----------------------------------------------------------------------------
// Layout
// ----------------------------------------------------------------------------

// The fixed chrome heights below the transcript. One blank gap row separates the transcript from
// whatever comes next — the bottom chrome, or a pane in the transcript-side overlay slot, which
// then seats flush on that chrome (layout.md, View); the ▔ top-edge hairline is one row; the
// status line is one row;
// the footer is frameless content lines, [Model.footerRows]() of them — it has no divider above it
// and no bordered rule below it, because the prompt box closes its own frame; and the ▁ bottom-edge
// hairline is one row,
// closing the screen under the footer. The two hairlines are one role in two positions, which is
// why they are the same height under two names rather than one shared constant: what stands ABOVE
// the input box and what stands BELOW it are different questions, and the mouse mapping asks the
// second one (mouse.go). The input box and the viewport take what remains — the box grows with its
// content, the viewport gets the rest.
const (
	topRuleHeight    = 1 // the ▔ top-edge hairline that caps the bottom chrome, above the status line
	statusHeight     = 1
	gapHeight        = 1
	bottomRuleHeight = 1 // the ▁ bottom-edge hairline that closes the screen under the footer

	scrollbarWidth = 1 // the transcript's right-hand scroll-bar gutter (reserved while the bar is shown)

	minInputRows    = 1
	maxInputRows    = 10 // past this the textarea scrolls internally rather than growing further
	inputBorderRows = 2  // the box's own top AND bottom borders — the frame it closes itself
	borderFrame     = 2  // the input border's left + right columns
	inputPadding    = 2  // the input border's left + right padding columns
)

// footerRows is the footer's row count: the frameless content lines it stands on between the input
// box and the ▁ hairline, the status line's posture below the box. It is the ONE place the frame
// learns how tall the footer is — the transcript budget, the draft ceiling, the pending-image line,
// the frame's floor, the input box's top and the footer's hit row all read it (frameFixedRows(),
// inputContentRect, footerRowY(row)) — so a footer laid out in more rows moves every one of them
// together. The count is the configured layout's ([Model.footerLines]): one row per row
// `ui.footer.rows` names.
func (m Model) footerRows() int {
	return len(m.footerLines())
}

// footerLines is the footer's row layout as `ui.footer.rows` names it (Options.UI.FooterRows): the
// segment names of each row, top to bottom, in the order each row lays them out. An unset value
// reads as the key's default — today's one-row shape — and so does a value the parser refuses, which
// cannot reach here through the config file or a live apply (both refuse it before it lands,
// [domain.UIPrefs.Validate], [domain.UIPrefs.Set]) but would otherwise leave a frame with no footer
// to stand the mode marker on.
func (m Model) footerLines() [][]domain.FooterSegment {
	if rows, err := domain.ParseFooterRows(string(m.opts.UI.FooterRows)); err == nil {
		return rows
	}
	rows, _ := domain.ParseFooterRows("")
	return rows
}

// footerModeRow is the index of the footer row naming `mode` — the row the mode marker, and the
// offline word beside it, sit at the right edge of. The parser holds every layout to exactly one
// `mode`, so the first row stands in only for a layout that names none.
func (m Model) footerModeRow() int {
	for i, row := range m.footerLines() {
		if slices.Contains(row, domain.FooterMode) {
			return i
		}
	}
	return 0
}

// frameFixedRows() is what every frame spends below the transcript whatever is open: the blank gap
// row, both hairlines, the status line and the footer's rows (footerRows()). The input box sits on
// top of that (its content rows plus its own two border rows) and the viewport gets what is left
// (layout).
func (m Model) frameFixedRows() int {
	return gapHeight + topRuleHeight + statusHeight + m.footerRows() + bottomRuleHeight
}

// frameFloorRows() is the shortest frame Apogee can compose: the blank gap row, the ▔ hairline, the
// status line, the input box at its one-row floor plus its top and bottom borders, the footer's rows
// (footerRows()), and the ▁ hairline under them — eight rows under a one-row footer. Every one of
// them is something layout.md forbids giving way — the box and the footer are the frame's floor, and
// the box keeps one content row so what the human is typing is on the screen — so there is nothing
// left to shed below this and the number is a FLOOR, not a budget. The transcript is already gone at
// it (transcriptBudget reaches zero), which is what makes the arithmetic tight: at exactly this many
// rows the frame is the chrome and nothing else.
//
// Below it the frame composes its floor and the terminal has fewer rows than that — the one window
// size at which the frame does not fit, stated in layout.md rather than papered over with a clip,
// because a clip would make the frame-height property trivially true at every size and hide the next
// real overflow (docs/plans, FOLLOW-UP-K).
func (m Model) frameFloorRows() int {
	return m.frameFixedRows() + inputBorderRows + minInputRows
}

// layout sizes the viewport and input box to the current window. The input box auto-grows with its
// content, clamped by its own taste and by what the frame can pay for (draftRowsCeiling), and the
// viewport gets the height left after the gap row, the ▔ top-edge hairline, the status row, the
// input box (its content rows plus its own top and bottom borders), the footer's rows (footerRows())
// and the ▁ bottom-edge hairline under them, less the rows this frame's overlays take from it
// ([Model.transcriptRows]) — the widget is sized to what is DRAWN, so its scroll clamp reaches the
// tail. A floor of one row keeps the WIDGET valid on a tiny window; the frame spends
// transcriptBudget instead, which does not have that floor and so cannot compose a row the window
// never paid for.
//
// It repaints the transcript (refreshViewport) only when the paint's input moved; otherwise it keeps
// the stored lines and re-seats the offset alone ([Model.seatViewportOffset]), so a draft edit that
// grows the box re-fits the transcript above it without re-rendering the scrollback.
func (m *Model) layout() {
	// The scroll-bar gutter column is reserved only while the bar is shown (ui.show-scrollbar,
	// Options.UI.ShowScrollbar as the config spells it): a hidden bar gives the column back to the
	// body rather than eating it invisibly. A `/settings` edit of the key moves it mid-session (ADR 0037) and
	// lays out again from here, so the transcript re-wraps exactly once per deliberate change —
	// see bodyRightGutter (theme.go). The side panel's column comes off first (slotWidth): the
	// transcript slot is what is left of the window beside it.
	width := m.slotWidth()
	if m.opts.UI.ShowScrollbar {
		width -= scrollbarWidth
	}
	viewportWidthBefore := m.viewport.Width()
	m.viewport.SetWidth(max(1, width))
	// The box's text width moves with its own overflow bar ([Model.inputInnerWidth]), so a keystroke
	// that crosses the cap, a recall, or a live ui.show-scrollbar change can re-wrap the draft at an
	// unchanged height: the caret is re-seated on either change. A box whose size held is left
	// un-resized ([promptEditor.resize]) — the common keystroke, whose widget Update already re-clamped
	// its scroll onto the caret.
	if m.promptEditor.resize(m.inputInnerWidth(), m.inputRows()) {
		m.reseatInput() // the box grew/shrank or re-wrapped: re-clamp a stale scroll offset (ISSUES #2)
	}

	// The WIDGET's height IS the drawn height: transcriptRows is the budget less the rows THIS
	// frame's overlays measure at — each pane's height query, which renders none of them. The
	// widget clamps every scroll to total − Height(), so feeding it the drawn height is what lets
	// the tail come up to the last drawn row — fed the whole budget it held back exactly an open
	// pane's height of content at every offset, unreachable by wheel, PageDown or block cursor.
	// The floor of one row stays: a zero-height viewport is not a usable scroll surface, so when
	// the overlays take the whole budget the widget is one row tall and View paints none of it.
	// That floor is a lie about the frame on a window too short to pay for it, so the frame spends
	// transcriptBudget instead — see there.
	m.viewport.SetHeight(m.transcriptWidgetRows())

	// The paint is re-rendered only when its input moved: a frame key the lines no longer answer to
	// ([Model.frameKey], which names every input of renderView and of the widget measure), a widget
	// width the stored lines were not held to (reserveWidgetCells), or no paint at all yet. A draft
	// edit moves none of them — at most the box's height, and with it the widget's — so a keystroke
	// re-seats the offset over the lines already stored instead of walking the whole scrollback.
	if m.lines == nil || m.viewport.Width() != viewportWidthBefore || m.frameKey() != m.painted {
		m.refreshViewport()
		return
	}
	// A partial paint covers the window it was laid for plus a margin ([transcript.tailView]); a
	// height grown past its rows under the same frame key — a pane closed, the box shrank — would
	// show a short window, so the paint is completed before this frame renders.
	if m.paintPartial && m.viewport.Height() > len(m.lines) {
		m.completePaint()
		return
	}
	// The widget's height may have moved under unchanged content, and SetHeight does not clamp: the
	// held offset is clamped back exactly as SetContentLines clamps it on a repaint, so the re-seat
	// below starts from the state a repaint would have left. It runs unconditionally, height moved or
	// not — it is O(1), and an arm that re-armed following (stageChildMessage clears detached) lays
	// out with the key and the heights unchanged and still lands at the bottom.
	if m.viewport.PastBottom() {
		m.viewport.GotoBottom()
	}
	m.seatViewportOffset()
}

// transcriptWidgetRows is the height the viewport WIDGET carries: the rows the transcript is drawn on
// ([Model.transcriptRows]) with layout()'s one-row floor under them. It is stated once because two
// readers must agree on it — layout() sets it, and [Model.freshenTranscriptClamp] asks whether that
// set still holds.
func (m Model) transcriptWidgetRows() int {
	return max(1, m.transcriptRows())
}

// freshenTranscriptClamp lays out again when the viewport widget's height no longer matches the rows
// the transcript is drawn on — the state a pane opened, closed or redrawn at a new height leaves
// behind — or when the input box's height or text width no longer matches the rows its draft wants
// ([Model.inputRows]) or the width its overflow bar leaves ([Model.inputInnerWidth]) — the state an
// editor write leaves behind, a recall that crosses the cap at an unchanged height included. It is
// the height half of the repaint tail ([Model.settle]), and the ONE ground on which an arm that
// opens a pane or writes the box owes no layout of its own (doc.go, "an arm mutates"). layout()
// stays the single setter of both heights and the box's width (design call 3): this asks only
// whether the last set still holds, and hands the setting back to layout() when it does not.
//
// The question is asked rather than the answer simply re-applied because layout() re-measures the
// whole frame — the box's rows, the overlays' heights — and re-seats the transcript's offset: a pane
// key that moved no rows — a selection step in the browser, a scroll in /usage — pays one measure of
// the overlays (each pane's height query, no paint) instead of a second lay-out. Under an unchanged
// frame key layout() repaints nothing either way ([Model.layout]).
func (m *Model) freshenTranscriptClamp() {
	if m.viewport.Height() == m.transcriptWidgetRows() && m.input.Height() == m.inputRows() &&
		m.input.Width() == m.inputInnerWidth() {
		return
	}
	m.layout()
}

// settle is the repaint tail of every Update ([Model.Update]'s deferred settleFrame): the two
// questions a fold may have left unanswered, asked once in the order that makes the second one
// cheap. Has the paint's INPUT moved — the frame key the lines were rendered under against the one
// the model stands at now ([Model.frameKey])? Then layout() ALONE: it finds the same moved key and
// ends in refreshViewport, which stores it, and it sizes both heights on the way, so nothing is left
// for the second question.
// Otherwise, has a HEIGHT gone stale under an unchanged paint — a pane redrawn taller, a draft that
// grew ([Model.freshenTranscriptClamp])?
//
// It is a no-op while no WindowSizeMsg has sized the frame (m.ready): bubbletea v2 sends the first
// size as `go p.Send(resizeMsg)`, racing Init's Cmd and the terminal's mode reports, and a Msg that
// lands first must not find the widget's zero height ≠ its one-row floor and lay out at width 0 —
// the WindowSizeMsg arm lays out and stores the key on the first sized frame, so a measure a mode
// report moved before it is carried by that first layout (foldModeReport, width.go). The one Msg
// exempt from it is tea.MouseMotionMsg, which settleFrame filters before calling: motion moves a
// selection's head or, hovering, the pointer shape last written, and nothing else; View overlays the
// shade, and a key miss that motion happens to be the first Update after waits for the next Msg
// rather than repainting the scrollback at the mouse's sampling rate (TestMouseMotionNeverRepaints).
// A side-panel separator drag takes no exception: its motions move a target width, and the
// [panelDragSettleMsg] the first of them schedules applies the latest, so the panel and the
// transcript re-wrap live once per settled burst of motions (adr-0110-amend-1123,
// TestMouseMotionRepaintsADraggedSeparator).
//
// Before either question it refreshes the footer's delegate-spend memo where the transcript's
// generation has moved ([Model.freshenDelegateSpend]), so View reads the sum without walking the
// transcript per frame, and the live-star memo the frame key reads ([Model.freshenLiveStar]), so a
// spinner tick asks the transcript whether a header is live once per generation, not once per tick.
func (m *Model) settle() {
	if !m.ready {
		return
	}
	m.freshenDelegateSpend()
	m.freshenLiveStar()
	if m.frameKey() != m.painted {
		m.layout()
		return
	}
	m.freshenTranscriptClamp()
}

// settleFrame is [Model.settle] as Update's deferred rewrite of its return value sees it, the shape
// reportActivity takes (schedule.go): anything that is not a Model is handed straight back, and so is
// a Model after a tea.MouseMotionMsg — the one Msg the tail never repaints on (ratified, plan
// "2026-09-16 - 00" item 18). A separator drag's motions are no exception: the drag repaints on its
// own [panelDragSettleMsg] (adr-0110-amend-1123).
func settleFrame(msg tea.Msg, next tea.Model) tea.Model {
	m, ok := next.(Model)
	if !ok {
		return next
	}
	if _, motion := msg.(tea.MouseMotionMsg); motion {
		return next
	}
	m.settle()
	return m
}

// inputBoxRows is the screen rows the input box occupies: its content rows and the two border rows
// of the rounded frame it closes itself (╭─╮ above, ╰─╯ below), plus the pending-image line drawn
// directly above it while an image is attached ([Model.pendingImageRow]) — that line belongs to the
// box, so it is paid for out of the same budget and every reader of the box's rows counts it.
func (m Model) inputBoxRows() int {
	return m.input.Height() + inputBorderRows + m.pendingImageRows()
}

// pendingImageRows is the rows the pending-image line takes: one while any image is attached and
// the frame can pay for it, none otherwise.
//
// The line is not part of the frame's floor (frameFloorRows()) — the box, its one content row and
// the footer are — so it gives way where the floor leaves no row for it, exactly as the draft's
// extra rows do (draftRowsCeiling): at the eight-row floor and below it, a pending image would
// otherwise put the frame one row past the terminal's last line. While the approval or ask prompt
// is up the line also gives way to that pane's four rows, as the draft's extra rows do, so an
// attached image never pushes a decision surface off the frame. The images themselves stay
// pending; only the line that names them is not drawn, and it comes back with the rows.
func (m Model) pendingImageRows() int {
	if len(m.images) == 0 {
		return 0
	}
	spare := m.height - m.frameFixedRows() - inputBorderRows - minInputRows
	if m.promptOpen() {
		spare -= popupChrome
	}
	if spare < 1 {
		return 0
	}
	return 1
}

// pendingImageRow renders the pending-image line — "attached: <name> (<size>)" joined by " · " —
// as one band-styled row the window's width, or "" when nothing is attached or the frame cannot
// pay for the line (pendingImageRows). It sits directly above the input box (View), the staged
// band's own style, because it is the same kind of thing: what the next message will carry beside
// the text being typed.
func (m Model) pendingImageRow() string {
	if m.pendingImageRows() == 0 {
		return "" // nothing attached, or the frame cannot pay for the line (pendingImageRows)
	}
	line := m.pendingImageLine()
	return m.queuedRow(line)
}

// transcriptBudget is the FRAME's row budget for the transcript block: the window less the fixed
// chrome below it and the input box above it, floored at ZERO. Everything that spends the frame's
// rows — View, the mouse mapping ([Model.transcriptRows]) and the surface allocation
// ([Model.frameRowPlan]) — reads it, so the rows the transcript is drawn on and the rows the frame
// believes it has are one number.
//
// It is deliberately NOT m.viewport.Height(). The WIDGET carries the DRAWN height — this budget
// less the frame's overlays ([Model.transcriptRows], set by layout()) — and floors at one row
// because a zero-height viewport is not a scrollable surface; on a window too short to pay for
// that row the frame composed it anyway, one row past the terminal's last line with the footer off
// the alternate screen. The widget keeps its floor and its overlay shrink; the frame spends the
// budget, and so cannot compose a row the window never paid for.
func (m Model) transcriptBudget() int {
	return max(0, m.height-m.frameFixedRows()-m.inputBoxRows())
}

// panelShown reports whether the side panel's column (ADR 0110) is on this frame: the show mode
// names its gate floor — 100 transcript columns under `auto`, 80 under `on` — and the column shows
// while the window pays for that floor, the column at the gate's width and the scroll-bar column.
// The bar's column is counted whether or not the bar is painted (ui.show-scrollbar), so a bar
// switched on or off never carries the panel across a threshold; the configured width is no input
// either, so a wider or narrower panel shows from the same window ([Model.panelWidth] clamps it to
// what the window leaves — a set width down to a 60-column transcript, an unset one to the gate
// floor); and nothing the panel SHOWS is an input here, so the column appears or goes only on a
// resize across a threshold or a change of `ui.side-panel.show` (layout.md, "The side panel").
//
// `off` never shows it, and neither does the zero UIPrefs' empty mode: the config resolves an
// unset key to `auto` before it reaches the renderer (domain.DefaultUIPrefs), and the renderer
// draws a zero UIPrefs as the classic frame rather than special-casing it into a default.
func (m Model) panelShown() bool {
	return m.panelGeometry().isShown
}

// slotWidth is the transcript slot's column budget: the window less the side panel's painted
// column while it shows ([Model.panelWidth], 0 otherwise), so the whole window while it does not.
// The slot is every row above the session-name rule; the rule, the status line, the prompt box and
// the footer below it keep the window's width whatever this says.
func (m Model) slotWidth() int {
	return m.panelGeometry().slotWidth
}

// transcriptWidth is the column budget the transcript body wraps to: the viewport's own width
// less the right gutter (bodyRightGutter), floored at one column so a window too narrow to hold
// the gutter still wraps rather than going zero or negative. The viewport keeps its full width —
// only the content is narrower — so the mouse mapping still measures against the viewport, and
// the gutter shows up as unpainted columns.
func (m Model) transcriptWidth() int {
	return max(1, m.viewport.Width()-bodyRightGutter)
}

// inputInnerWidth is the textarea's text width: the window less the border and padding
// columns, and less the overflow bar's two (inputScrollbarGutter) while the draft overflows the box
// with the bar on ([Model.inputScrollbarShown]), floored at one so a very narrow window does not
// produce a zero-width box. It is the ONE width producer for the box (ADR 0030): layout() sizes the
// widget from it and every reader that maps into the box's text — the row counts, the content rect,
// the accent and selection overlays — follows it unchanged.
func (m *Model) inputInnerWidth() int {
	if m.inputScrollbarShown() {
		return max(1, m.inputFullWidth()-inputScrollbarGutter)
	}
	return m.inputFullWidth()
}

// inputFullWidth is the box's text width with no bar beside it: the window less the border and
// padding columns, floored at one.
func (m *Model) inputFullWidth() int {
	return max(1, m.width-borderFrame-inputPadding)
}

// inputScrollbarGutter is what an OVERFLOWING prompt box gives up at the right edge of its text to
// the overflow bar: the bar's own column and one blank column between it and the text — the pop-up
// rule (popupScrollbarGutter) on the box. The box's right padding stays between the bar and the
// border.
const inputScrollbarGutter = scrollbarWidth + bodyRightGutter

// inputScrollbarShown reports whether the prompt box paints its overflow bar this frame: the
// human's ui.show-scrollbar is on (the one switch every bar answers to, [Model.popupScrollbarOn])
// and the draft's wrapped rows at the FULL text width outnumber the rows the box may grow to — its
// own taste (maxInputRows) or the frame's ceiling ([Model.draftRowsCeiling]), the tighter of the
// two. A draft that fits paints no bar and gives up no column.
//
// It measures at the full width, never at [Model.inputInnerWidth] (which asks this), and that is
// the whole answer rather than half of one: narrowing a wrapped draft can only cost it rows, never
// win them back, so a draft that overflows at the full width overflows at the narrow one too — the
// pop-up's measure-wide-then-narrow rule (popupScrollbarShown). A box too narrow to keep a column of
// text beside the bar keeps its text.
func (m *Model) inputScrollbarShown() bool {
	full := m.inputFullWidth()
	if !m.popupScrollbarOn() || full-inputScrollbarGutter <= 1 {
		return false
	}
	rows := m.promptEditor.contentRows(full)
	if rows <= minInputRows {
		// The ceiling never falls below minInputRows, so a draft this short cannot overflow it —
		// answered without asking the frame which panes are open.
		return false
	}
	return rows > min(maxInputRows, m.draftRowsCeiling())
}

// inputRows is the textarea's height in visual rows at the current window width — the editor's
// own rows() clamp, fed the width the Model derives (inputInnerWidth), and then the FRAME's
// (draftRowsCeiling). The box grows as the human types a multi-line message and stops growing at
// the cap, where the textarea scrolls internally.
func (m *Model) inputRows() int {
	return min(m.promptEditor.rows(m.inputInnerWidth()), m.draftRowsCeiling())
}

// draftRowsCeiling is the tallest the input box may grow in THIS frame, and it is the one place the
// box gives way to anything. Two bounds meet here, and the tighter one wins.
//
// The FRAME's bound binds always: past it the transcript's row budget goes negative, layout()'s
// widget floor invents the row back, and the composed frame is one row taller than the terminal for
// every further row the draft grew — which is what an unbounded draft did on every window under
// eighteen rows, prompt or no prompt (FOLLOW-UP-K). The transcript may go to nothing for a draft —
// it is first in the give-way order — but nothing past it may.
//
// The PROMPT's bound binds while a DECISION SURFACE is up — the approval or the ask prompt, the
// pane the run itself is blocked on and the only pane whose keys are live in a state where the box
// is inert or borrowed — and leaves that pane its irreducible four rows. Both floor at the box's
// own one row.
//
// "The input box never gives way" (layout.md) is about the BOX, not about every row a draft grew it
// to: the box is always on the frame and always at least one row of it, it always keeps the row the
// caret is on (layout's reseatInput re-clamps the widget's scroll onto it), and the draft itself is
// never touched — the rows it cannot draw are counted out on the box's own top border
// ([Model.inputElisionEdge]), the way a pane counts out prose it cannot seat. What a three-line
// draft may not do is push the pane the human is being asked to rule on off the frame entirely —
// which is exactly what it did between 12 and 13 rows, where the frame's allocation found under
// four rows to give and drew no prompt at all, while a/d/s stayed live and the status line's
// "approval needed" was the whole of what the frame said about the decision.
//
// The prompt bound is for the modal prompt ALONE. The dropdown, the /sessions browser and the
// picker are all further down the give-way order than the prompt, and none of them can be open
// beside a draft the human is still growing: the browser and the picker claim every keypress but the
// frame chords while they are open (handleKey), and the dropdown is a completion of the very draft it would be
// shrinking. They still fit, because the frame bound above is not about panes at all.
func (m Model) draftRowsCeiling() int {
	box := inputBorderRows + m.pendingImageRows() // what the box spends besides the draft's own rows
	ceiling := m.height - m.frameFixedRows() - box
	if m.promptOpen() {
		// The prompt needs popupChrome of the transcript's budget to be seated at all (frameRowPlan),
		// so the rows the draft may keep are what is left after it.
		ceiling = min(ceiling, m.height-m.frameFixedRows()-popupChrome-box)
	}
	return max(minInputRows, ceiling)
}

// hiddenDraftRows is how many of the draft's wrapped rows the box is not drawing this frame: what
// the widget scrolls out of sight once the content outgrows the height the frame could pay for
// (draftRowsCeiling) or the box's own taste (maxInputRows). It measures the draft through the same
// mirror of the widget's wrap that sizes the box (inputContentRows), read through the same
// (value, width) memo ([promptEditor.contentRows]), so the count is the box's own arithmetic rather
// than a second guess at it — and costs no second measure of the draft in the frame.
func (m Model) hiddenDraftRows() int {
	return max(0, m.promptEditor.contentRows(m.inputInnerWidth())-m.input.Height())
}

// refreshViewport re-renders the transcript into the viewport and, unless the human has
// scrolled away (detached), ends the repaint at the TRUE tail so generated output stays in view
// as it streams. Nothing is padded below the content: a new prompt is appended at the bottom of
// the history that was already there and the view follows it, rather than the transcript jumping
// so the prompt opens alone at the top of an emptied screen. A prompt reaches the top row only
// once the reply beneath it has grown a screenful, and from there applyStickyHeader overlays the
// owning prompt at row 0. While detached the offset is left exactly where the human put it;
// submit re-arms following. The body is rendered to transcriptWidth — the viewport's width less
// the right gutter — and the viewport does not wrap at all: its rows ARE the stored lines, one for
// one (newModel). The paint is then held to the viewport's own width in the widget's measure
// (reserveWidgetCells, render.go), so the body's cut finds nothing to cut (transcriptBody): a line
// the painter filled to the column and that measure counts wider — a full line ending in a VS16
// glyph — is broken into stored lines rather than losing its tail at the right edge: when its
// block's paint is stored (blockPaint.brokenAt), or HERE for a line no stored block holds.
//
// The widget itself is handed BLANK placeholder lines of the same count (placeholderLines), never
// the paint: it keeps the scroll state — the offset, the bottom, the line count the scroll bar and
// the mouse read — and nothing it does costs a width pass over the scrollback. Handed the real
// lines, SetContentLines measured every one of them (its longest-line scan) on every repaint, for
// a horizontal scroll apogee keeps switched off. View composes the visible rows from m.lines
// instead ([Model.transcriptBody]). That is why no stored line may carry a "\r" or "\n": the widget
// would split it into extra rows of the real content but not of the placeholders, and the counts
// would part.
//
// It is also where a live transcript drag-selection lives or dies, by the keep-if-unchanged rule
// (transcriptSel.spanUnchanged, mouse.go): the predicate is evaluated against the OUTGOING lines
// before the fresh ones replace them, so a selection over settled text survives the repaint a
// streamed token causes and one whose own lines were rewritten (the streaming tail, a rewrap) is
// dropped instead of left pointing at text that has moved. A COLLAPSED span — a press whose button
// is still down — is exempt and always survives: it shades nothing, and the release still needs the
// line the press named to toggle the block under it (spanUnchanged, mouse.go).
//
// A repaint whose key moved only in the live buffer's pure appends (frameKey.streamGen) does not
// walk the scrollback at all: it keeps every row above the preview and re-renders the preview
// alone ([Model.splicedPaint]). Any other repaint whose layout inputs stand walks the block keys
// and re-lays only the blocks whose key moved ([Model.relayBase], [transcript.relayView]). Of the
// rest, a repaint that follows the tail lays only the tail window where the tail paint applies
// ([Model.tailPaintApplies], [transcript.tailView]) and stashes it partial, and every other one lays
// the whole transcript. Everything after the paint — the selection rule, the restash, the cursor
// seat — is the same for all four, and stated once, here.
func (m *Model) refreshViewport() {
	m.freshenLiveStar() // the frame key below reads the predicate through its memo (spinner.go)
	rendered, spliced := m.splicedPaint()
	if !spliced {
		width, blink, hint := m.transcriptWidth(), m.liveStarBlink(), m.backHint()
		if base, ok := m.relayBase(); ok {
			rendered = m.transcript.relayView(m.th, width, blink, hint, base)
		} else if m.tailPaintApplies() {
			rendered = m.transcript.tailView(m.th, width, blink, hint, m.viewport.Height())
		} else {
			rendered = m.transcript.renderView(m.th, width, blink, hint)
		}
		rendered = rendered.reserveWidgetCells(m.viewport.Width())
	}
	m.stashPaint(rendered)
}

// tailPaintApplies reports whether a repaint that would walk the whole transcript may lay the tail
// paint instead ([transcript.tailView]): the switch is set (canTailPaint), a paint cache stands
// behind the transcript, the view follows the tail, no run or stage view is open, and neither the
// navigation cursor nor a drag-selection is on. A detached view keeps the full paint and its
// numeric offset; the cursor and the selection address rows by content line, which a partial paint
// numbers differently.
func (m Model) tailPaintApplies() bool {
	return m.canTailPaint && m.transcript.paints != nil && !m.detached &&
		m.transcript.root.isTop() && !m.transcript.stage.isStage() &&
		!m.cursor.active && !m.transcriptSel.active
}

// completePaint lays the full paint over a partial one and stashes it ([Model.stashPaint]); on a
// full paint it does nothing. The full walk goes through the paint cache, so the tail blocks the
// partial paint laid are served from it rather than drawn again.
//
// Every Update-path site that activates the navigation cursor, keeps an absolute row of the stash
// or scrolls away from the tail calls it first — scrollViewport, the drag-scroll tick, the press in
// the transcript, navigation entry, revealEntry, openPanelOverlay — so the gesture then behaves
// exactly as on a fully painted model. The View-time readers (transcriptBody, applyStickyHeader,
// contentLineAt, and blockTargetAt behind the hover's pointer shape) never call it: a partial paint
// answers them for the rows it laid and the prompt it handed the sticky header.
func (m *Model) completePaint() {
	if !m.paintPartial {
		return
	}
	m.freshenLiveStar() // as refreshViewport: the stash reads the frame key through this memo
	rendered := m.transcript.renderView(m.th, m.transcriptWidth(), m.liveStarBlink(), m.backHint())
	m.stashPaint(rendered.reserveWidgetCells(m.viewport.Width()))
}

// stashPaint makes rendered — a paint already held to the widget width (reserveWidgetCells) — the
// paint on screen: it applies the selection's keep-if-unchanged rule against the outgoing lines,
// restashes the lines with everything the paint published beside them under the frame key the
// Model stands at now, re-seats the block cursor on the new map and hands the widget its
// placeholders. It is the one place the paint is stashed ([Model.refreshViewport]).
func (m *Model) stashPaint(rendered renderedTranscript) {
	if !m.transcriptSel.spanUnchanged(m.lines, rendered.lines) {
		m.transcriptSel = transcriptSel{} // the ground under the span moved: let go (mouse.go)
	}
	m.lines = rendered.lines // stashed for the sticky-header overlay (View)
	m.painted = m.frameKey() // the key these lines answer to: what settle compares against (paintcache.go)
	m.paintedLimit = m.viewport.Width()
	m.paintIndex = rendered.index
	m.paintedOrigin = m.transcript.paintOrigin()
	m.userBlocks = rendered.userBlocks
	m.header = rendered.header       // a rooted paint's breadcrumb, and nothing at all otherwise
	m.lineTargets = rendered.targets // the paint's own click surface, for the mouse (render.go)
	m.pads = rendered.pads
	m.padSeps = rendered.padSeps
	m.paintPartial = rendered.partial
	m.stickyPrompt = rendered.stickyPrompt
	m.paintUnlaidRows = rendered.unlaidRows
	// The keyboard cursor stands on that same map, so it is re-seated against the paint that just
	// landed: this is the ONE place the map is restashed, and a highlight left on a line whose
	// meaning moved would be a ⏎ opening some other block (blockCursor.clamp, blockcursor.go). A
	// cursor standing in a transcript that has no stop left is handed to the side panel's
	// (seatBlockCursor).
	m.cursor = m.seatBlockCursor()
	m.viewport.SetContentLines(placeholderLines(rendered.lines))
	m.seatViewportOffset()
}

// splicedPaint is the stream-only repaint: the paint on screen with its preview segment replaced
// — the preview's rows re-rendered ([transcript.renderPreview]) and every row above them kept —
// and false where that would not be the paint renderView gives — then refreshViewport walks the
// transcript, re-laid against the paint on screen ([Model.relayBase]) or laid in
// full. It reads the preview's rows off the paint's block-to-row index (paintIndex), and splices
// only when all of these hold:
//
//   - the frame key moved, and moved ONLY in streamGen: a pure append to the live buffer, which
//     moves nothing renderView reads but the preview's text (transcript.appendToken);
//   - the paint on screen ends in the preview — the index's last segment is the preview and its
//     rows end the lines: a preview laid mid-list — a parallel sibling talking inside its own span
//     — has blocks below it that a splice would drop, and a paint with no preview has nothing to
//     splice at;
//   - the lines were held to the widget width they would be held to now (paintedLimit), and no
//     swap has forgotten the frame they were painted under ([Model.forgetPaintedFrame]).
//
// The rows above the preview are a function of the settled transcript alone — its separator
// included, which joins the block above to a preview depth a pure append cannot move — so they are
// the rows a full paint would lay again, and so is every segment of the index but the preview's,
// whose rows alone change. A partial paint stays partial, and keeps the prompt it handed the sticky
// header (renderedTranscript.stickyPrompt) and its estimate of the rows above its tail
// (renderedTranscript.unlaidRows): a pure append moves none of them. The result is built in
// FRESH slices: the viewport's placeholders and spanUnchanged read m.lines, and every Model copy
// shares its backing array, so nothing is ever appended to the stash in place (ADR 0011).
func (m Model) splicedPaint() (renderedTranscript, bool) {
	now, was := m.frameKey(), m.painted
	last := len(m.paintIndex) - 1
	if last < 0 {
		return renderedTranscript{}, false
	}
	preview := m.paintIndex[last]
	keep := preview.rows.start
	if preview.kind != segmentPreview || keep < 0 || keep+preview.rows.count != len(m.lines) ||
		was == (frameKey{}) || was.streamGen == now.streamGen ||
		m.paintedLimit != m.viewport.Width() ||
		len(m.lineTargets) != len(m.lines) || len(m.pads) != len(m.lines) || len(m.padSeps) != len(m.lines) {
		return renderedTranscript{}, false
	}
	was.streamGen = now.streamGen
	if was != now {
		return renderedTranscript{}, false
	}
	tail, ok := m.transcript.renderPreview(m.th, m.transcriptWidth(), m.liveStarBlink())
	if !ok {
		return renderedTranscript{}, false
	}
	tail = tail.reserveWidgetCells(m.viewport.Width())
	// The preview's segment keeps where it was laid and the seam above it — a pure append moves
	// neither — and takes the rows it re-rendered to.
	preview.rows.count = len(tail.lines)
	return renderedTranscript{
		lines:        slices.Concat(m.lines[:keep], tail.lines),
		targets:      slices.Concat(m.lineTargets[:keep], tail.targets),
		pads:         slices.Concat(m.pads[:keep], tail.pads),
		padSeps:      slices.Concat(m.padSeps[:keep], tail.padSeps),
		userBlocks:   m.userBlocks,
		header:       m.header,
		index:        slices.Concat(m.paintIndex[:last], []paintedSegment{preview}),
		partial:      m.paintPartial,
		stickyPrompt: m.stickyPrompt,
		unlaidRows:   m.paintUnlaidRows,
	}, true
}

// relayBase is the paint on screen as an incremental repaint may lay against it
// ([transcript.relayView], adr-0040-amend-1210), and false where the repaint must take the full
// walk instead:
//
//   - no frame is on record — nothing has painted, or a swap forgot the frame
//     ([Model.forgetPaintedFrame]);
//   - a layout input moved ([frameKey.layout]: the width, scheme, glyphs, measure, prompt padding,
//     scrollbar, side panel or back hint), or the widget width the lines were held to
//     (paintedLimit);
//   - the paint's origin moved ([paintOrigin]): another root or stage, another paint cache, or a
//     [paintCache.clear] or [paintCache.dropFrom] since the paint — a scheme or glyph apply, a
//     reset, a watch's entry or exit, a mid-list placement (ADR 0039);
//   - the paint is a stage view's, whose every row is a segment no block key names;
//   - the paint is partial ([transcript.tailView]): its rows are the tail alone, and a re-lay
//     against them would lay no block above it;
//   - the stash is not one paint: no index, or a map not parallel to the lines.
//
// The base it hands back reads the stash in place; relayView only reads it and lays its paint into
// fresh slices (ADR 0011).
func (m Model) relayBase() (relayBase, bool) {
	was, now := m.painted, m.frameKey()
	origin := m.transcript.paintOrigin()
	if was == (frameKey{}) || was.layout() != now.layout() || m.paintedLimit != m.viewport.Width() ||
		m.paintedOrigin != origin || origin.cache == nil || origin.stage.isStage() || m.paintPartial ||
		len(m.paintIndex) == 0 || len(m.lineTargets) != len(m.lines) || len(m.pads) != len(m.lines) ||
		len(m.padSeps) != len(m.lines) {
		return relayBase{}, false
	}
	return relayBase{
		paint: renderedTranscript{
			lines: m.lines, targets: m.lineTargets, pads: m.pads, padSeps: m.padSeps, index: m.paintIndex,
		},
		generationMoved: was.generation != now.generation,
	}, true
}

// placeholderStore is the shared backing array placeholderLines slices: blank strings, never
// written once built. It is swapped only for a LARGER fully-built array, never grown in place, so a
// slice an earlier Model value (or a parallel test's Model) still holds keeps pointing at blanks.
var placeholderStore atomic.Pointer[[]string]

// placeholderLines is what refreshViewport hands the viewport widget in place of the paint: as many
// blank lines as lines holds, sliced from one shared array, so the widget's line count, bottom and
// offset clamp are the paint's while its longest-line scan measures nothing but "". The slice is
// capped at its length, so nothing appended to it can reach the shared array; and a blank line
// holds no "\r\n" for SetContentLines to split, so the widget never writes into it.
//
// A paint of at most one line is handed over as it is: the widget turns a lone zero-width line
// into NO content (SetContentLines), and a lone blank placeholder standing for a non-blank line
// would make it count none where the paint has one.
func placeholderLines(lines []string) []string {
	n := len(lines)
	if n <= 1 {
		return lines
	}
	for {
		cur := placeholderStore.Load()
		if cur != nil && len(*cur) >= n {
			return (*cur)[:n:n]
		}
		size := n
		if cur != nil {
			size = max(n, 2*len(*cur))
		}
		grown := make([]string, size)
		if placeholderStore.CompareAndSwap(cur, &grown) {
			return grown[:n:n]
		}
	}
}

// transcriptBody is the transcript's visible rows as the viewport widget's View drew them before
// the widget was handed placeholders (refreshViewport): the window of m.lines from vp's offset, as
// tall as vp, padded to vp's width and height by the same lipgloss pass (bubbles/v2@v2.1.0
// viewport.go View, visibleLines). vp is the viewport the frame is drawn at — View's local copy,
// sized to the rows the overlays leave — so the window and the scroll bar read one geometry.
//
// Only the visible rows are measured, which is the point: the widget's own pass started with a
// width scan of every stored line. A row measured wider than the width is cut to it — the widget's
// old clip, kept as a backstop the painter's reserve leaves nothing for (reserveWidgetCells,
// render.go); without it lipgloss would wrap the row and the body would outgrow its height.
func (m Model) transcriptBody(vp viewport.Model) string {
	w, h := vp.Width(), vp.Height()
	if sw := vp.Style.GetWidth(); sw != 0 {
		w = min(w, sw)
	}
	if sh := vp.Style.GetHeight(); sh != 0 {
		h = min(h, sh)
	}
	if w == 0 || h == 0 {
		return ""
	}
	contentWidth := w - vp.Style.GetHorizontalFrameSize()
	contentHeight := h - vp.Style.GetVerticalFrameSize()
	var window []string
	if contentWidth > 0 && contentHeight > 0 {
		top := min(vp.YOffset(), len(m.lines))
		window = m.lines[top:min(top+contentHeight, len(m.lines))]
		cut := false
		for i, ln := range window {
			if ansi.StringWidth(ln) <= contentWidth {
				continue
			}
			if !cut { // never write through to m.lines: the stash is shared by every Model copy
				window, cut = slices.Clone(window), true
			}
			window[i] = ansi.Cut(ln, 0, contentWidth)
		}
	}
	contents := lipgloss.NewStyle().
		Width(contentWidth).
		Height(contentHeight).
		Render(strings.Join(window, "\n"))
	return vp.Style.UnsetWidth().UnsetHeight().Render(contents)
}

// seatViewportOffset is the tail every lay-out of the transcript ends in, repaint or not
// ([Model.refreshViewport] after it hands the widget fresh lines, [Model.layout] when the paint
// stands and only the widget's height may have moved): unless the human has scrolled away
// (detached), the view ends at the TRUE tail; while detached the offset is left where the human put
// it, floored under a rooted paint's breadcrumb.
//
// Content that SHRANK under the held offset — or a widget that grew under it — has already been
// clamped back to the bottom by the caller (SetContentLines, or layout's own clamp); the human is
// looking at the tail again, so following resumes and the invariant "detached ⇔ off the bottom"
// stays total. Growth never lands here — the offset is untouched and the new tail is below it. This
// is the one place a lay-out touches the flag, and it only ever CLEARS it: no repaint may fake a
// human scroll.
func (m *Model) seatViewportOffset() {
	if m.detached {
		m.floorShortScreenOffset()
		if m.viewport.AtBottom() {
			m.detached = false
		}
		return
	}
	m.viewport.GotoBottom() // the real tail: the content ends where the transcript ends
	m.floorShortScreenOffset()
}

// parkAt holds content line `line` on screen row `row` — the park a block toggle ends in
// ([Model.toggleBlockAt]), and the whole of a move that changes only WHERE the reader stands: the
// block cursor following itself off the screen ([Model.followBlockCursor]) and a side-panel jump to
// a block ([Model.revealEntry]). It repaints first only when the stored paint is stale
// ([Model.paintStale]); a cursor step or a jump to an already-open block moved nothing renderView
// reads, so its lines are the lines a repaint would lay again and the scrollback is not walked for
// them. A toggle always repaints here: every fold writer touches the transcript's generation, which
// the frame key names, so the flip leaves the paint stale.
//
// It is the anchoring half of the block-toggle rule: a block grows and shrinks BELOW its header, so
// pinning the clicked line's row is the whole of what keeps the line under the cursor still while
// the body appears or goes (layout.md, "Collapsed and expanded blocks"). The repaint goes through
// refreshViewport, so the stash, the keep-if-unchanged rule and the short-content padding stay
// stated once; what this overrides is where that path PARKED the view — its attached path ends at
// GotoBottom, which would yank the transcript to the tail on every toggle, when the human clicked a
// header halfway up the scrollback.
//
// The offset is drawnLineAt's mapping read backwards (line = offset + row), so the line lands on
// its own row; SetYOffset clamps, so a line the content cannot scroll to settles at the nearest end
// rather than scrolling into blank — a collapse that took the content out from under the anchor
// settles at the bottom. The mapping's OTHER branch — the rows the sticky header is overlaid on —
// is the caller's to step around: a toggle never arrives through it (a user block marks no click
// surface, render.go, so a resolved target's line is always the offset's own), and the cursor and
// the panel jump ask again below the header after a first park.
//
// detached is then re-derived from where the view actually ended up, exactly as a wheel scroll
// derives it (scrollViewport), which keeps "detached ⇔ off the bottom" total: a park holding the
// view off the tail IS the human looking away from it, and following the stream again would move
// the very line the park promised to keep still.
func (m *Model) parkAt(line, row int) {
	if m.paintStale() {
		m.refreshViewport()
	}
	m.viewport.SetYOffset(line - row)
	m.floorShortScreenOffset()
	m.detached = !m.viewport.AtBottom()
}

// paintStale reports whether the stored paint no longer answers to the Model: no paint yet, lines
// held to a widget width other than the widget's now (paintedLimit, reserveWidgetCells), or a frame
// key the lines were not rendered under ([Model.frameKey], which names every input of renderView).
// It is the question [Model.parkAt] asks before trusting the lines on screen, and the one a caller
// that reads the paint's click map before parking asks too ([Model.revealEntry]).
func (m Model) paintStale() bool {
	return m.lines == nil || m.paintedLimit != m.viewport.Width() || m.frameKey() != m.painted
}

// ----------------------------------------------------------------------------
// View
// ----------------------------------------------------------------------------

// frameOverlays holds the blocks View stacks between the transcript and the input box: one per
// framePane — the approval or ask prompt, the /sessions browser, the /model | /server picker, the
// /settings configuration pane, the four report panes and the autocomplete dropdown — plus the
// staged-interjection strip and the skill-hint row, which are no framePane. Each block is "" when
// its overlay is closed.
//
// They sit in two slots (paneSlot, panes.go), and every one of them is FLUSH on the chrome its slot
// abuts: the transcript-side panes go directly above the ▔ hairline (the frame's blank gap row falls
// above them, not between them and the chrome), the dropdown and the two strips directly above the
// input box.
//
// They are gathered as ONE value for View, which composes them into the frame, and for the
// pointer's span lookup ([Model.frameSpans]). How many screen rows the transcript still owns —
// which is what the mouse maps a click through — is [Model.transcriptRows], which measures the
// panes through their height queries instead of rendering them, and agrees with this value's
// height() by the pane table's height-equals-render contract (paneSpec.height).
//
// How TALL each of them is drawn is settled before any of them is rendered, by the frame-wide row
// allocation they all share ([Model.frameRowPlan]): they are siblings spending the same viewport,
// not each the only thing in it.
type frameOverlays struct {
	panes  [paneKinds]string // one rendered block per framePane (paneSpecs), read through block
	queued string            // the staged-interjection strip (ADR 0025)
	hint   string            // the skill-suggestion row closing the band above the box (ADR 0061)
}

// height is the number of screen rows these overlays take from the transcript; an absent overlay
// costs nothing (blockRows).
func (o frameOverlays) height() int {
	rows := 0
	for _, block := range o.panes {
		rows += blockRows(block)
	}
	return rows + blockRows(o.queued) + blockRows(o.hint)
}

// blockRows is the screen rows one composed overlay block takes: none for an absent one (the empty
// string — lipgloss.Height("") is 1, so the emptiness is tested rather than measured), its line
// count otherwise.
func blockRows(block string) int {
	if block == "" {
		return 0
	}
	return lipgloss.Height(block)
}

// overlayRows is the screen rows this frame's overlays take from the transcript, MEASURED rather
// than rendered: each pane through its row's height query (paneSpec.height, panes.go), which
// answers from the pane's spec without painting it, and the two strips — a line or two of their
// own, no pane — through their composed blocks. It equals frameOverlays().height() on every Model
// value; that is the pane table's height-equals-render contract
// (pinned by sweepOverlayHeightQuery), and it is what lets [Model.transcriptRows] — asked on
// every Update's repaint tail ([Model.settle]) — render no pane, leaving View the one render of
// each.
func (m Model) overlayRows() int {
	rows := 0
	for p := framePane(0); p < paneKinds; p++ {
		rows += paneSpecs[p].height(m)
	}
	return rows + blockRows(m.renderPendingInterjections()) + blockRows(m.renderSkillHints())
}

// transcriptRows reports the rows the transcript keeps once these overlays have taken theirs out of
// the frame's budget ([Model.transcriptBudget]). The floor is ZERO, not one: on a window too short
// to hold both, the transcript goes away rather than the frame growing past the terminal's last
// row (D2).
func (o frameOverlays) transcriptRows(budget int) int {
	return max(0, budget-o.height())
}

// frameOverlays renders every overlay block of the frame as the Model stands — each pane through
// its row of the pane table (paneSpecs), then the two strips. It is a pure function of the Model —
// nothing here mutates and nothing depends on the frame being composed — so View and the pointer's
// span lookup may each call it and are guaranteed the same answer. That guarantee is per Model
// VALUE and says nothing across two of them, which is exactly why the click chain snapshots one: a
// dismissal mid-chain yields a different model, and every rect asked of it after that would be a
// different frame's (handleMouseClick, mouse.go).
func (m Model) frameOverlays() frameOverlays {
	var o frameOverlays
	for p := framePane(0); p < paneKinds; p++ {
		paneRenders[p].Add(1)
		o.panes[p] = paneSpecs[p].render(m)
	}
	o.queued = m.renderPendingInterjections()
	o.hint = m.renderSkillHints()
	return o
}

// transcriptRows is THE derivation of how many screen rows the transcript occupies in the frame:
// the frame's budget ([Model.transcriptBudget]) less the rows this frame's overlays measure at
// ([Model.overlayRows] — each pane's height query, so asking renders no pane).
// View composes the body at exactly this height, [Model.contentLineAt] refuses every row past it,
// pointTranscriptRow (mouse.go) bounds a click by it, and layout() sizes the viewport WIDGET to it
// so the widget's own scroll clamp (maxYOffset = total − Height()) is its fourth reader — one
// number, four readers, so a click on an overlay row cannot name the transcript line the overlay
// is drawn over, and no content line is stranded below the clamp under an open pane.
//
// It stays honest only because nothing reads the widget back: this derives from transcriptBudget —
// the window, the fixed chrome and the input box, never m.viewport.Height() — and View composes
// from a LOCAL copy of the viewport, so neither layout()'s set nor View's per-frame shrink can
// compound with itself. The floor here is ZERO, not the one row layout() floors the WIDGET at
// (see there): a frame whose overlays take the whole budget paints no transcript at all.
func (m Model) transcriptRows() int {
	return max(0, m.transcriptBudget()-m.overlayRows())
}

// blockSpan is where one block of the composed frame landed: the screen row its first line is drawn on
// and how many rows it takes, so the block owns the rows [y0, y0+rows). The zero value says the block
// is not on the frame at all.
type blockSpan struct {
	y0   int // the screen row the block's first line is drawn on
	rows int // how many rows it takes; zero means it is not on this frame
}

// frameSpans is the geometry of ONE composed frame: where each boxed overlay landed, indexed by its
// framePane. It is what View knows while stacking the blocks and used to throw away — three
// near-identical prefix sums re-derived it, one per pane, on every click and every wheel notch, each
// of them re-rendering every overlay of the frame to do so.
//
// It is a bool, a fixed-size ARRAY of plain ints and one plain int: it copies with the Model by
// value and holds no pointer, no map and no no-copy type, so no two Model values can share a byte
// of it (ADR 0011).
//
// composed separates "no pane is on the frame" from "this value was never composed" — the spans alone
// cannot tell those apart, and the difference is what lets a snapshot carry a drawn frame's geometry
// ([Model.withFrameSpans]) while every other Model composes its own rather than answering from a frame
// that was never drawn.
//
// The frame has two overlay slots and both publish into this one value: the transcript-side slot
// above the chrome (stackTranscriptSlot) and the input-side slot below it, which is where the
// autocomplete dropdown hugs the input box (stackInputSlot). The dropdown's entry therefore means
// what every other pane's means — the zero span says it is not on this frame, not that nothing can
// address it. The staged-interjection strip shares the lower slot but is no framePane and has no
// entry here.
type frameSpans struct {
	composed bool
	panes    [paneKinds]blockSpan
	// slotBottom is the screen row directly under the transcript-side slot — the ▔ hairline's row,
	// and the first row the side panel's column does not reach (stackTranscriptSlot's `below`).
	slotBottom int
}

// pane reports where the named pane is drawn: the screen row its top border lands on and how many rows
// it takes. ok is false when it is not on this frame at all — closed, or given way to a window too
// short to seat it (frameRowPlan) — which is the answer every rectangle in the package hands back.
func (s frameSpans) pane(p framePane) (y0, h int, ok bool) {
	span := s.panes[p]
	if span.rows == 0 {
		return 0, 0, false
	}
	return span.y0, span.rows, true
}

// stackTranscriptSlot appends the open panes of the transcript-side slot to rows, in the order the
// frame states for it — the framePane order, walked over the pane table and filtered on the slot
// (paneSpecs, panes.go) — and reports where each of them landed. y0 is the screen
// row the first block of the slot starts on: the rows the transcript kept plus the frame's single
// blank gap row, which falls ABOVE the slot rather than below it.
//
// It also reports `below`, the screen row directly under the slot — the row the ▔ hairline is drawn
// on. That is what places everything the frame stacks after it (the chrome and the input-side slot,
// stackInputSlot) from the blocks this walk ACTUALLY stacked, rather than from a second sum over the
// same panes: an omitted term is exactly the off-by-one that puts a gesture on the wrong row
// (settingsPaneRect, mouse.go), and the slot has gained tenants before.
//
// It is the frame's one composition of that slot, and it publishes the geometry instead of discarding
// it. View paints the blocks it returns; every rect the pointer asks — the /settings pane's, either
// report's — is a lookup into the spans ([Model.frameSpans]). So the rows a pane is DRAWN on and the
// rows a click may address are the same rows by construction, rather than by two arithmetics that
// agree today.
//
// A closed pane contributes nothing: it takes no rows, goes on no frame, and keeps the zero span —
// the same answer as a pane the window was too short to seat (frameRowPlan), which is right, because
// neither is on the frame and the pointer has nothing to name in either case.
func stackTranscriptSlot(rows []string, ov frameOverlays, y0 int) ([]string, frameSpans, int) {
	spans := frameSpans{composed: true}
	for p := framePane(0); p < paneKinds; p++ {
		if paneSpecs[p].slot != slotTranscript {
			continue
		}
		block := ov.block(p)
		if block == "" {
			continue
		}
		h := lipgloss.Height(block)
		spans.panes[p] = blockSpan{y0: y0, rows: h}
		y0 += h
		rows = append(rows, block)
	}
	spans.slotBottom = y0
	return rows, spans, y0
}

// stackInputSlot appends the frame's OTHER overlay slot to rows — the one below the chrome, whose
// blocks hug the input box rather than the transcript — and reports where the autocomplete dropdown
// landed. y0 is the screen row the slot starts on: the row the transcript-side slot ended above plus
// the chrome rows between them (topRuleHeight, statusHeight), handed in by the composer that stacked
// that slot rather than counted up from the window's last row.
//
// It is stackTranscriptSlot's sibling and carries the same doctrine: the slot is composed HERE, once,
// and the rectangle a pointer asks for the dropdown is a lookup into what this walk published
// ([Model.frameSpans]) — so the rows the dropdown is DRAWN on and the rows a notch may address are
// the same rows by construction.
//
// The staged-interjection strip (ADR 0025) is stacked by it too and gets no span: it sits closest to
// the box — it is what ⏎ just put there, and what Backspace on an empty box takes back — and it is no
// framePane, so nothing addresses it by rectangle. It is composed here anyway so the slot has ONE
// walk rather than one per block. A closed block contributes nothing and keeps the zero span, the
// same answer as a dropdown the window was too short to seat (frameRowPlan).
//
// The skill-suggestion row (ADR 0061) closes the slot for the same reason, one step nearer the box
// than the staged rows: it is advice about the draft, and the draft is in the box under it. It is no
// framePane either — Tab reaches it, never a click — so it too has no span. The two share one
// bandPlan, which is what keeps the block they compose to one frame rather than two.
//
// The dropdown is the slot's one framePane tenant (the sole slotInput row of paneSpecs —
// TestEveryFramePaneHasASpec pins it), which is why this walk names it rather than filtering the
// table the way its sibling does.
func stackInputSlot(rows []string, ov frameOverlays, y0 int) ([]string, blockSpan) {
	var dropdown blockSpan
	if block := ov.block(paneDropdown); block != "" {
		dropdown = blockSpan{y0: y0, rows: lipgloss.Height(block)}
		rows = append(rows, block)
	}
	if ov.queued != "" {
		rows = append(rows, ov.queued)
	}
	if ov.hint != "" {
		rows = append(rows, ov.hint)
	}
	return rows, dropdown
}

// frameSpans is where the frame this Model composes draws each of its boxed overlays. A Model a
// pointer gesture has published its frame onto answers from that value; every other one composes the
// overlays and walks both slots here — WITHOUT painting the transcript, which no rectangle depends on
// and every press would otherwise pay for.
//
// The two walks are the same pair View paints with, in the same order and off the same y0 chain, so
// the rectangles this hands the pointer cannot drift from the frame the human is looking at.
func (m Model) frameSpans() frameSpans {
	if m.spans.composed {
		return m.spans
	}
	ov := m.frameOverlays()
	_, spans, belowSlot := stackTranscriptSlot(nil, ov, ov.transcriptRows(m.transcriptBudget())+gapHeight)
	_, spans.panes[paneDropdown] = stackInputSlot(nil, ov, belowSlot+topRuleHeight+statusHeight)
	return spans
}

// withFrameSpans returns this Model carrying the geometry of the frame it composes, so the rectangles
// a pointer gesture asks of it are reads of ONE composition instead of one composition each: a click
// arriving with the /settings pane up rendered every overlay of the frame three times over before it
// found the row it landed on.
//
// It is put on the pre-gesture SNAPSHOT only (handleMouseClick, mouse.go) and never on the Model that
// goes back to Bubble Tea. The value describes one frame and is exactly as current as the gesture that
// was aimed at it: a model carrying it into the next Update would answer the next click with the
// geometry of a frame the human is no longer looking at.
func (m Model) withFrameSpans() Model {
	m.spans = m.frameSpans()
	m.panelSnap = panelSnap{isComposed: true, geometry: m.panelGeometry()}
	return m
}

// frameBlocks is the most blocks one frame stacks — the transcript, the seven overlays, the blank
// gap row, the ▔ hairline, the status line, the input box, the footer, and the ▁ hairline — so the
// frame's slice is allocated once at its worst case.
const frameBlocks = 14

// View stacks the transcript, a single blank line, the ▔ top-edge hairline, the status line,
// the bordered input box, the footer's rows and the ▁ bottom-edge hairline, filling the alternate
// screen (layout.md). Before
// the first WindowSizeMsg there is no geometry to lay out, so it shows a minimal placeholder —
// on the alternate screen as well, so no frame apogee emits ever touches the primary one. The
// approval or ask prompt, when one is pending, sits between the blank line and the ▔ hairline — so
// it seats flush on the bottom chrome — as do the /sessions browser and the picker; the
// autocomplete dropdown and the staged-interjection strip sit just above the input box, flush on it
// in the same way. Every one of them takes its rows from the transcript
// (transcriptRows). It also places the frame's cursor: the real terminal one, at the prompt caret,
// wherever the box is editable (promptCursor).
func (m Model) View() tea.View {
	if !m.ready {
		// The alternate screen from the very FIRST frame, not just the laid-out ones: Bubble Tea v2
		// applies it as a per-frame view field (ADR 0011), so a placeholder that left it unset would
		// paint on the PRIMARY screen, push its lines into scrollback and keep the terminal's own
		// scrollbar alive for the whole run. MouseMode stays laid-out-frame-only — there is nothing
		// here to click.
		v := tea.NewView("apogee — starting…")
		v.AltScreen = true
		return v
	}

	// Rendered once — the frame's one render of each open pane. The mouse maps a click through
	// transcriptRows, which measures the panes through their height queries rather than this
	// composition; that the two land on the same rows is the pane table's height-equals-render
	// contract (paneSpec.height, pinned by sweepOverlayHeightQuery).
	ov := m.frameOverlays()

	rows := make([]string, 0, frameBlocks)
	// head is the frame's top rows once a joiner has squared them — the transcript with its bar hung
	// off it, then everything the side panel's column hangs beside — carrying the width each row
	// paints, so joinFrame squares them without measuring them again (squaredRows).
	var head squaredRows
	// Draw the transcript at the height the overlays leave it, with its sticky header, then hang the
	// scroll-bar gutter off its right edge — the bar is sized from the same local viewport, so the
	// two columns line up row-for-row. With the bar switched off (ui.show-scrollbar) the body goes
	// on alone, into the full window width layout() then gave it.
	// The height goes on that LOCAL copy and is never written back. layout() sizes the WIDGET to
	// this same drawn count, so the set here RE-ASSERTS the number rather than shrinking it — which
	// is what keeps contentLineAt (via transcriptRows) measuring one height instead of compounding
	// a second shrink onto it. At zero rows the transcript is off the
	// frame entirely — the overlays took the whole budget, a draft grew the box into it, or the
	// window is too short to pay for a transcript row at all (transcriptBudget).
	transcriptHeight := ov.transcriptRows(m.transcriptBudget())
	if transcriptHeight > 0 {
		vp := m.viewport
		vp.SetHeight(transcriptHeight)
		body := m.applyStickyHeader(m.transcriptBody(vp))
		body = m.highlightTranscript(body)  // overlay any transcript drag-selection on the composed rows
		body = m.highlightBlockCursor(body) // and the keyboard cursor's bar (blockcursor.go — they never coexist)
		if !m.opts.UI.ShowScrollbar {
			rows = append(rows, body)
		} else {
			head = m.joinScrollbar(body, m.renderScrollbar(vp))
		}
	}
	// The single blank line between chat content and what follows it (layout.md). It sits ABOVE the
	// transcript-side overlay slot, not below it, so a pane opened there seats FLUSH on the ▔
	// hairline rather than painting an empty row against the bottom chrome — the asymmetry the
	// dropdown and the staged band never had, since they already hug the input box. With no pane
	// open the frame is unchanged: the blank row still lands directly above the ▔. Either way the
	// frame spends exactly one gap row, so the row arithmetic (frameFixedRows(), transcriptBudget)
	// does not know or care which side of the slot it falls on.
	// The row is left unpainted, on the terminal's own background like the transcript it closes:
	// apogee never sets the terminal's default background (View leaves tea.View.BackgroundColor
	// unset), and the `surface` band starts at the ▔ rule.
	rows = append(rows, "")
	// Then the transcript-side overlay slot — the approval or ask prompt, the /sessions browser, the
	// picker, the /settings pane and the four reports — stacked in the one order the frame states for
	// it and starting directly below that gap row. The walk also PUBLISHES where each pane landed and
	// which row it ended above; View has no use for the spans because it is painting, and the pointer
	// reads them off the same composition rather than re-deriving a prefix sum per pane
	// (paneSpecs, frameSpans).
	rows, spans, belowSlot := stackTranscriptSlot(rows, ov, transcriptHeight+gapHeight)
	// While the side panel shows, its column is hung off the right edge of every row above the ▔
	// rule — the body, the gap row and the slot's blocks — once they are stacked, and not inside
	// the walk above: that walk is the one frameSpans shares, and the column moves no row of it.
	// Overlaid on a narrow window (ADR 0111 D7) the same column is hung over the right edge of those
	// rows instead: they were laid out at the whole window's width, which the overlay never changes,
	// so it covers their last columns and re-wraps nothing — and one column further left, the blank
	// column it leaves between their text and its separator, where the window has that column to
	// spare (panelGeometry.isOverlayGapHung; otherwise the blank comes out of the overlay's own width). The
	// column is painted from the frame's one panel frame (newPanelFrame), built over the rows this
	// walk left it, so the sections are painted once and the cursor's row lands on the row they paint.
	if geometry := m.panelGeometry(); geometry.paintWidth > 0 {
		column, left := m.sidePanelColumnIn(m.newPanelFrame(geometry, belowSlot)), m.width-geometry.paintWidth
		if geometry.isOverlayGapHung {
			for i := range column {
				column[i] = sidePanelOverlayGap + column[i]
			}
			left -= len(sidePanelOverlayGap)
		}
		head, rows = joinColumn(m.th.measure, head, rows, left, column), rows[:0]
	}
	// Then the ▔ top-edge hairline capping the chrome, and the status line under it.
	rows = append(rows, m.topRule(), m.statusLine())
	// Then the input-side slot — the autocomplete dropdown, then the staged-interjection strip closest
	// to the box — starting on the row that chrome closes on. Its span goes into the same value the
	// walk above filled, so the geometry the pointer asks of [Model.frameSpans] is composed by this
	// very pair of calls rather than by a second arithmetic that agrees with it today.
	rows, spans.panes[paneDropdown] = stackInputSlot(rows, ov, belowSlot+topRuleHeight+statusHeight)
	// Then the pending-image line while an image is attached (inputBoxRows pays for it), the input
	// box, the footer, and the ▁ hairline closing the screen under it.
	if row := m.pendingImageRow(); row != "" {
		rows = append(rows, row)
	}
	rows = append(rows, m.inputView(), m.footerView(), m.bottomRule())

	v := tea.NewView(m.joinFrame(head, rows))
	v.AltScreen = true
	// Wheel scrolling, clicks and drags always (Update routes the mouse Msgs); all-motion hover
	// reports only while the pointer-shape gate is open (mouseMode, pointerprobe.go).
	v.MouseMode = m.mouseMode()
	v.ReportFocus = true // a blurred window is told a Turn ended (notify.go)
	v.Cursor = m.promptCursor()
	return v
}

// promptCursor is the real terminal cursor this frame shows — the caret in the input box — or nil
// to hide it. Visibility follows EDITABILITY (inputEditable: idle, the borrowed ask answer, and
// while a worker runs): at awaitingApproval and errored the keyboard belongs to a/d/s and the
// Enter-dismiss, so a caret there would invite typing that goes nowhere. Hiding is by state rather
// than by Blur() — the textarea stays focused through every state (nothing blurs it), which is
// exactly what lets the box keep its content and its selection while it is inert.
//
// The widget reports the caret in ITS own coordinates (nil when blurred, or while the virtual
// cursor is in use), so the position is translated by the content rectangle's origin — the same
// rectangle a mouse click maps back through (inputContentRect), which is what keeps the drawn caret
// and click-to-position in agreement. The box is bottom-anchored above the footer, so the overlays
// this View stacks above it never move that origin.
func (m Model) promptCursor() *tea.Cursor {
	if !m.inputEditable() {
		return nil
	}
	c := m.input.Cursor()
	if c == nil {
		return nil
	}
	x0, y0, _, _ := m.inputContentRect()
	c.X += x0
	c.Y += y0
	return c
}

// stickyHeaderSpan reports which content lines the sticky-header overlay paints over the top of
// the viewport: the m.lines range [start, start+count), drawn at rows 0..count-1. count is 0 when
// nothing is overlaid — no user block owns the top row, or the incoming prompt has already pushed
// this one fully out — in which case every row shows its natural (scroll-offset) content line.
//
// It is the single source of truth for the overlay's geometry: applyStickyHeader draws from it and
// contentLineAt inverts it, so what the mouse addresses can never drift from what is drawn.
//
// On a partial paint the prompt owning the top row may lie above the tail the paint laid: then it is
// the prompt the paint handed over (Model.stickyPrompt), whose rows are addressed as the content
// lines that follow the end of m.lines ([Model.handedRow]) — so the span reads exactly as the full
// paint's would, its rows merely numbered past the tail rather than above it.
func (m Model) stickyHeaderSpan() (start, count int) {
	// A rooted paint hands the overlay its OWN header — the run view's breadcrumb — and registers no
	// user block at all (render.go), so inside a view there is one header and it never hands over:
	// the trail back up is true at every offset, where a prompt's header is only true above its own
	// replies.
	//
	// A screen too short to show the whole header AND a row of the run under it freezes the trail
	// alone: the band and the spacer are breathing room, and on a frame with none to spare freezing
	// them would cover every row the view has, leaving a header over nothing. The rows are read off
	// the viewport widget, which layout() sizes to [Model.transcriptRows] and the repaint tail keeps
	// there ([Model.freshenTranscriptClamp]): this runs once per row on the mouse's and the block
	// cursor's paths, where re-deriving the overlays' heights every time would be paid per row.
	if m.header.count > 0 {
		if m.viewport.Height() <= m.header.count+1 {
			return m.header.start + breadcrumbTrailRow, 1
		}
		return m.header.start, m.header.count
	}
	handed := len(m.stickyPrompt.lines) > 0
	if len(m.userBlocks) == 0 && !handed {
		return 0, 0
	}
	o := m.viewport.YOffset()
	cur := -1
	for i, b := range m.userBlocks { // the greatest start <= o owns the top of the screen
		if b.start <= o {
			cur = i
		} else {
			break
		}
	}
	var b userBlock
	switch {
	case cur >= 0:
		b = m.userBlocks[cur]
	case handed:
		// No prompt of a partial paint's tail starts at or above the top row: the prompt above the
		// tail owns it, and the tail's first prompt is the one coming up to push it out.
		b = userBlock{start: len(m.lines), count: len(m.stickyPrompt.lines)}
	default:
		return 0, 0 // the top content sits above the first prompt — nothing to stick
	}
	// A prompt block as tall as the screen sticks without its half rows, the prompt's version of the
	// trail-only rule above: the pads are breathing room, and on a frame with none to spare they
	// would cover rows of the prompt itself.
	if b.count >= m.viewport.Height() {
		b = m.withoutPads(b)
	}
	push := 0
	if cur+1 < len(m.userBlocks) {
		nat := m.userBlocks[cur+1].start - o // the next prompt's natural row within the viewport
		if nat < b.count {
			push = b.count - nat // the incoming prompt is shoving this header up
		}
	}
	if push >= b.count {
		return 0, 0 // this header is fully pushed out; the next one is already the natural top
	}
	return b.start + push, b.count - push // the still-visible (bottom) header rows
}

// withoutPads is b less the ▄/▀ half rows at either end of it (Model.pads, and the handed prompt's
// own for its rows, [Model.handedRow]). A span with no pad rows — a colourless profile, or a
// hand-built paint that carries no pad map — comes back as it was.
func (m Model) withoutPads(b userBlock) userBlock {
	isPad := func(i int) bool {
		if row, ok := m.handedRow(i); ok {
			return row < len(m.stickyPrompt.pads) && m.stickyPrompt.pads[row]
		}
		return i >= 0 && i < len(m.pads) && m.pads[i]
	}
	if b.count > 0 && isPad(b.start) {
		b.start, b.count = b.start+1, b.count-1
	}
	if b.count > 0 && isPad(b.start+b.count-1) {
		b.count--
	}
	return b
}

// floorShortScreenOffset keeps the view from scrolling the run's header rows under the frozen trail
// on a screen too short for the whole band ([Model.stickyHeaderSpan]). There the trail alone is
// frozen at row 0 and every row below it draws offset + row, so an offset above the band's last row
// would draw the trail a second time, the band's pad and the spacer where the run belongs. Flooring
// the offset at that last row puts the run's first line on row 1 at the top of the scroll, which is
// what the same screen drew before the band existed. Every path that moves the offset (the repaint,
// the anchored repaint, a user scroll, a view restore) calls it after moving; SetYOffset clamps, so
// on content too short to reach the floor the offset stays where the widget can hold it.
func (m *Model) floorShortScreenOffset() {
	if m.header.count == 0 {
		return
	}
	if _, count := m.stickyHeaderSpan(); count == m.header.count {
		return
	}
	if floor := m.header.start + m.header.count - 1; m.viewport.YOffset() < floor {
		m.viewport.SetYOffset(floor)
	}
}

// contentLineAt maps a viewport row to the index into m.lines of the content ACTUALLY DRAWN there
// (on a sticky row of a partial paint, the handed prompt's content line past the end of m.lines,
// [Model.handedRow]), or −1 when the row draws no transcript content at all. Off the header zone the mapping is just
// the scroll offset plus the row; within it, it is the overlaid header line — the sticky header
// covers the content the offset would otherwise put there, so addressing that content by row would
// name text the human cannot see. Selection (the mouse maps a click through here) and the selection
// highlight both go through this one mapping, which is what keeps copy equal to sight on the header
// rows (mouse.go).
//
// The refusal is the OVERLAY half of the same rule: an approval popup, the /sessions browser or the
// picker takes its rows off the bottom of the transcript (transcriptRows), and those rows draw the
// overlay, not the reply lines the un-shrunk viewport would put there. Returning a line index for
// them is what let a click on a popup border arm a selection over hidden text and copy it.
func (m Model) contentLineAt(row int) int {
	if row < 0 || row >= m.transcriptRows() {
		return -1
	}
	return m.drawnLineAt(row)
}

// drawnLineAt is contentLineAt's mapping half, for a row already established to be the
// transcript's own. It exists so a caller drawing INSIDE the transcript block — the selection
// highlight, walking rows it composed at exactly [Model.transcriptRows] — can bound itself once
// instead of re-deriving the frame's row budget on every row of every frame. There is still one
// mapping and one bound; only where the bound is spent differs.
func (m Model) drawnLineAt(row int) int {
	if start, count := m.stickyHeaderSpan(); row < count {
		return start + row
	}
	return m.viewport.YOffset() + row
}

// applyStickyHeader overlays the user prompt that owns the content at the top of the viewport,
// frozen at row 0, so the prompt the on-screen replies belong to is always visible. As the next
// section's prompt scrolls up into the header zone it pushes the current header off the top — a
// position: sticky hand-off — until the next prompt is itself the natural top line. With the view
// parked on the prompt row this redraws it where it already is, a visual no-op.
func (m Model) applyStickyHeader(view string) string {
	start, count := m.stickyHeaderSpan()
	if count == 0 {
		return view
	}
	viewLines := strings.Split(view, "\n")
	for i := range min(count, len(viewLines)) {
		line := start + i
		if row, ok := m.handedRow(line); ok {
			viewLines[i] = m.stickyPrompt.lines[row]
		} else {
			viewLines[i] = m.lines[line]
		}
	}
	return strings.Join(viewLines, "\n")
}

// handedRow reports whether content line line is a row of the prompt a partial paint handed the
// sticky header (Model.stickyPrompt), and which of its rows: those rows are numbered on from the end
// of m.lines, so every index into m.lines refuses them by its own bound, and only the readers that
// know the handed prompt — the overlay, the click map ([Model.blockTargetAt]) — resolve them.
func (m Model) handedRow(line int) (int, bool) {
	row := line - len(m.lines)
	return row, row >= 0 && row < len(m.stickyPrompt.lines)
}

// contentLines is how many content lines the rows of the transcript can address: the paint's own
// lines and, on a partial paint, the handed prompt's rows numbered after them ([Model.handedRow]).
func (m Model) contentLines() int {
	return len(m.lines) + len(m.stickyPrompt.lines)
}

// renderScrollbar draws the one-column gutter reserved at the transcript's right edge (layout).
// When the content overflows the viewport it shows a thumb sized to the visible fraction and
// positioned by the window's own offset (scrollbarThumb, boxdraw.go); when everything fits it is
// blank, so the bar appears only while there is something to scroll. Thumb and track are the same
// axis in two weights (glyphScrollThumb / glyphScrollTrack, theme.go), so the column reads as one
// line that thickens where the view sits. The returned block is exactly vp.Height() rows tall so it
// lines up with the viewport view it is joined to.
//
// It takes the viewport it is drawing FOR rather than reading the Model's, because the frame is
// composed at the height the overlays leave (transcriptRows) on a local copy: sizing the thumb
// against the stored, un-shrunk height would draw a bar for a taller transcript than the one on
// screen.
//
// While the paint is partial ([transcript.tailView]) the widget holds the tail's rows alone, so the
// thumb is sized against an estimated total — those rows plus the paint's estimate of the rows above
// them (paintUnlaidRows) — and placed with the offset rebased onto it: a view following the tail
// draws its thumb flush with the track's bottom. Once the paint is complete the counts are exact.
func (m Model) renderScrollbar(vp viewport.Model) string {
	h := vp.Height()
	if h < 1 {
		return ""
	}
	start, total := vp.YOffset(), vp.TotalLineCount()
	if m.paintPartial {
		start, total = start+m.paintUnlaidRows, total+m.paintUnlaidRows
	}
	if total <= h { // nothing to scroll — keep the gutter blank
		rows := make([]string, h)
		for i := range rows {
			rows[i] = " "
		}
		return strings.Join(rows, "\n")
	}
	// A painted line of this bar IS a transcript line, so the window over the content and the height
	// the bar is drawn at are the same count here; the shared geometry takes the two apart for the
	// popup bar, where one row can cost several lines.
	return strings.Join(scrollbarCells(m.th, start, h, total, h), "\n")
}

// inputView renders the textarea inside the rounded, dark-gray, black-bg border, a CLOSED frame:
// the box draws its own ╰─╯ bottom edge, and the footer below it is a frameless line rather than
// the bottom half of the box's chrome. The style's Width sets the box's total width including the
// border and padding, so the box always spans the window and the footer below it aligns. The
// ▔ top-edge hairline that caps the bottom chrome is a separate row above the status line
// (topRule), not part of this box, so the status line reads as sitting directly above the box.
//
// Two overlays compose onto the widget's own block, and the ORDER is the contract: accentTokens
// paints the resolving "/id" and @file tokens first (inputaccent.go), then highlightInput paints
// the drag-selection over whatever it covers. shadeCells strips the span it re-renders, so the last
// pass wins on any overlap — and a selection must read as selected even across an accented token.
//
// While the draft overflows the box with ui.show-scrollbar on ([Model.inputScrollbarShown]), the
// overflow bar is hung off the overlaid rows before the border goes round them (joinInputScrollbar):
// the bar describes the window the rows ARE, so it joins after both content overlays and inside the
// box's right padding.
//
// A third pass writes the elision marker onto the box's own TOP BORDER when the frame could not pay
// for every row the draft wraps to (inputElisionEdge). It is last because it addresses the BORDER
// row, which the two content overlays never touch; the bar leaves it alone, so the count stays on
// the border whether or not the bar is drawn.
//
// The legend the empty box invites with is derived here, per frame ([Model.legend]), and set on a
// LOCAL copy of the widget exactly as View sizes its local viewport: View stays a value receiver
// (ADR 0011), so the Model's own textarea never carries a placeholder.
func (m Model) inputView() string {
	in := m.input
	in.Placeholder = m.legend()
	content := m.highlightInput(m.accentTokens(in.View()))
	if m.inputScrollbarShown() {
		content = m.joinInputScrollbar(content)
	}
	box := m.th.inputBorder.Width(m.width).Render(content)
	edge := m.inputElisionEdge(m.hiddenDraftRows())
	if edge == "" {
		return box
	}
	lines := strings.Split(box, "\n")
	lines[0] = edge // the rounded border's top row; the widget's content starts at lines[1]
	return strings.Join(lines, "\n")
}

// joinInputScrollbar hangs the prompt box's overflow bar off the right edge of its text rows: each
// row is squared to the box's text width on the box's own field (squareOnField — a bare pad would
// show the terminal's background inside the box), then the blank gutter column and the row's bar
// cell are appended on the same field, so the box's right padding and border follow unchanged. The
// join measures in the painter's measure rather than lipgloss.JoinHorizontal's, for joinColumn's
// reason (ADR 0030).
//
// The thumb is placed by the shared geometry (scrollbarCells) over the widget's own window — its
// first visible row and height — against the draft's rows at the width the widget wraps to, so a
// caret on the draft's last row seats the thumb flush at the bottom.
func (m Model) joinInputScrollbar(content string) string {
	w, h := m.inputInnerWidth(), m.input.Height()
	cells := scrollbarCells(m.th, m.input.ScrollYOffset(), h, m.promptEditor.contentRows(w), h)
	field := lipgloss.NewStyle().Background(m.th.surface)
	gap := field.Render(strings.Repeat(" ", inputScrollbarGutter-scrollbarWidth))
	rows := strings.Split(content, "\n")
	for i, row := range rows {
		row = squareOnField(m.th.measure, field, row, w)
		if i < len(cells) {
			row += gap + field.Render(cells[i])
		}
		rows[i] = row
	}
	return strings.Join(rows, "\n")
}

// inputEdgeChrome is what the marker's row spends besides the marker itself: the two rounded
// corners, the ─ segment leading into it, and the space either side of it (╭─ … +3 ────╮).
const inputEdgeChrome = 5

// inputElisionEdge composes the input box's top border row carrying the count of draft rows the box
// is not drawing, or "" when there are none to count (or no width to count them in) and the box
// keeps its plain border.
//
// HIDING IS NEVER SILENT, and a draft is the case where that matters most: it is what the HUMAN
// typed, not prose a tool authored, so the box may window it but may never let rows of it go missing
// without saying so. The box has no title row to put the fact on, so it goes on the one row the box
// always owns and that carries nothing else — its top border, which is the box's title row in every
// way that counts. The wording is popupElisionMarkerFitting's, unchanged: one phrase for "there is
// content here you cannot see", shedding its noun before its number exactly as a pane's does, so a
// windowed draft and a shrunken pane state the same fact in the same words.
//
// Under the width even the short form needs, the row stays plain. That is the one place this differs
// from a pane's title, and deliberately: a pane sheds its NAME to keep the number, while this row
// has no name to shed — clipping the marker itself would leave "… +1" of "… +12", which is not a
// quieter statement of the count but a WRONG one.
func (m Model) inputElisionEdge(hidden int) string {
	if hidden <= 0 {
		return ""
	}
	budget := m.width - inputEdgeChrome
	marker := popupElisionMarkerFitting(m.th, hidden, budget)
	fill := budget - m.th.measure.Width(marker)
	if fill < 0 {
		return ""
	}
	border := lipgloss.RoundedBorder()
	return m.th.chromeRule.Render(border.TopLeft+border.Top+" ") +
		m.th.statusBar.Render(marker) +
		m.th.chromeRule.Render(" "+strings.Repeat(border.Top, fill)+border.TopRight)
}

// topRule renders the full-width ▔ hairline that marks the top edge of the bottom chrome: a
// dim-gray hairline on a black field (hairline, dimmer than the prompt box's own chromeRule
// border so it recedes). It sits directly below the transcript's one blank gap row and above the
// status line (layout.md), capping the whole bottom section while the status line stays directly
// above the input box.
//
// The row also CARRIES the session's name, centered, in place of the rule runes it would otherwise
// draw there (sessionrule.go, which owns the whole arithmetic). That is an IDENTITY and not a gauge:
// a screen full of panes says which conversation each one is, and nothing that changes every frame
// belongs here — everything live already has a home in the chrome below. An unnamed session gets the
// plain unbroken rule this function used to be, which is also what /clear returns the row to.
//
// The two styles are why the pieces are rendered separately rather than composed first: the ▔ runs
// keep the recessive hairline role, while the label — the name and its two spaces — takes statusBar,
// so it reads as a label sitting ON the rule rather than as more rule, and the black field stays
// unbroken across the seam.
func (m Model) topRule() string {
	lead, label, trail := sessionRuleLayout(m.th.measure, m.sessionRuleName(), m.width)
	if label == "" {
		return m.th.hairline.Render(lead)
	}
	return m.th.hairline.Render(lead) + m.th.statusBar.Render(label) + m.th.hairline.Render(trail)
}

// bottomRule renders the full-width ▁ hairline that closes the screen under the footer: the top
// rule INVERTED — ▔ is the upper one-eighth block and ▁ the lower one — in the same recessive
// dim-gray-on-black role, so the bottom chrome is bracketed by one hairline above the status line
// and its mirror below the footer (layout.md).
//
// It is what the footer's ╰──╯ rule left behind. Losing the footer's frame put the workdir line
// flush against the terminal's last row with nothing under it, which read as unfinished rather
// than as light; a hairline closes the screen without re-boxing the footer, because a rule is not
// a border — it belongs to the chrome as a whole, not to the one row above it.
func (m Model) bottomRule() string {
	return m.th.hairline.Render(strings.Repeat("▁", m.width))
}

// footerView renders the footer: its frameless rows below the prompt box ([Model.footerRows]). It
// used to be three rows of frame — a ├──┤ divider standing in for the box's missing bottom edge,
// the content line between two │ bars, and a ╰──╯ rule closing the whole unit — and the box now
// closes its own frame instead, so the divider has nothing to join and the bottom rule nothing to
// close (layout.md). What is left is the content rows themselves, which is why this is a one-line
// function rather than a composition: the rows ARE the footer.
func (m Model) footerView() string {
	return m.footerContent(m.width)
}

// footerContent composes the whole footer for a window w wide: one painted row per row
// `ui.footer.rows` names ([Model.footerLines]), top to bottom, joined by newlines — each row fitted
// to the window on its own ([Model.footerRow]) and painted by [Model.footerRowContent].
func (m Model) footerContent(w int) string {
	lines := make([]string, m.footerRows())
	for i := range lines {
		lines[i] = m.footerRowContent(i, w)
	}
	return strings.Join(lines, "\n")
}

// footerRowContent composes one footer row: its named segments on the left — in the default
// one-row layout host ✦ model ✦ effort ✦ workdir ✦ git — and, on the row naming `mode`, the mode
// marker — its symbol, its word (modeMarker), and in Auto the blast radius that word runs with
// (confinementWord) — on the right, over one unbroken black field. It
// takes the STATUS LINE's posture, one row below the box rather than one row above it — a
// bodyIndent lead, the black field filled to the full window width, and the mode marker ending
// bodyIndent short of the window edge, the very column the gauge above it ends in (layout.md,
// "The status line's right slot"). The mode marker takes its own per-mode colour (theme.modeColor), so
// the segments are styled independently and laid out by hand — mirroring statusLine — rather than
// rendered under one style, which would let the mode's colour reset bleed the black field. The host falls back to the endpoint when no alias is
// configured, and every segment nothing has named is dropped with its separator (nonEmpty).
//
// The workdir closes the outward-in facts rather than opening them because the line reads
// outward-in — the server this session talks to, the model it talks to there, how hard that model
// is asked to think, and last the local directory it is pointed at, the one fact of the four that
// no upstream state can change. In a git workspace the branch and its change counts follow the
// workdir they describe ([gitFooterSpans]), and once a call has been priced the session's spend
// closes the run ([Model.footerLeftText]): a running tally, not a fact about where the session
// points.
//
// A narrow window does not give up an end: the row is composed TO the width by [footerFit]
// (footerfit.go), which middle-elides the workdir and then the branch before anything drops, and
// then spends it in priority order — the spend first, then the git segment, then
// the effort word, then the workdir, then the host — and keeps the model, the offline marker and
// the mode marker. Only at the FLOOR, where the marker cannot seat whole between its two margins,
// does the left info truncate with an ellipsis and the mode marker drop WHOLE, because a clipped
// mode word would name a blast radius the session is not in.
//
// The line is one of the view's escape-strip SEAMS (doc.go): the model id and the effort default
// are the SERVER's text, the host is config text and the branch is the repository's, and the footer
// strips all four on their producers' behalf rather than trusting any of them — one unterminated OSC 8 opener painted into
// the footer's black field turns the rest of the frame into a link to somebody else's URL.
//
// A row that does not name `mode` carries no marker (its layout's mode is empty): its left run is
// fitted against the trailing margin alone, and the field is filled black to that margin.
func (m Model) footerRowContent(row, w int) string {
	layout := m.footerRow(row, w)
	if !layout.hasMode {
		// Too narrow to seat the marker at all. The fit has already cut the two left runs to the
		// window; only the lead margin can still overflow a window narrower than itself, so it is
		// clipped here and the field is padded black to the full width.
		lead := strings.Repeat(" ", min(m.th.measure.Width(bodyIndent), max(0, w)))
		info := m.th.measure.Truncate(layout.info, max(0, w-m.th.measure.Width(lead)), "…")
		offline := m.th.measure.Truncate(layout.offline,
			max(0, w-m.th.measure.Width(lead)-m.th.measure.Width(info)), "…")
		spent := m.th.measure.Width(lead) + m.th.measure.Width(info) + m.th.measure.Width(offline)
		return m.footerLeft(lead, footerLayout{info: info, offline: offline, offlineTone: layout.offlineTone}) +
			m.th.footerText.Render(strings.Repeat(" ", max(0, w-spent)))
	}
	// footerText keeps the black background; only the foreground swaps to the mode's colour. Symbol
	// and word go through that ONE Render, so the glyph can never take a tone of its own. The
	// trailing bodyIndent is the slot's own margin, not the marker's — the same seam statusLine
	// appends its right slot's margin at.
	//
	// In Auto the marker carries a second word for the blast radius (confinementWord), read LIVE off
	// the engine — /confine moves it mid-session, so a boot Option would say the wrong thing the
	// moment it mattered. Each of its three words has its own tone: "gated" rides the mode's own
	// colour inside that same single Render; "confined" is split off into the success tone on the
	// footer's own black field, the fence holding; and "unconfined" is split off into the error tone,
	// the offline segment's treatment below, because it is the one state where Auto runs with the
	// user's full privileges. A split word's separator travels with it, exactly as offline's ✦ does,
	// so no styled run ever ends on a space — which is why the split re-joins to exactly the layout's
	// mode text (footerModeText), the one string the pointer addresses.
	mode := m.th.footerText.Render(bodyIndent)
	if layout.mode != "" {
		markerStyle := m.th.footerText.Foreground(m.th.modeColor(m.opts.Mode))
		marker := markerStyle.Render(layout.mode)
		switch word := confinementWord(m.opts.Confinement, m.opts.Mode, m.eng.ConfineToWorkspace()); word {
		case unconfinedWord:
			marker = markerStyle.Render(modeMarker(m.th, m.opts.Mode)) +
				m.th.footerText.Foreground(m.th.errorFg).Render(" · "+word)
		case confinedWord:
			marker = markerStyle.Render(modeMarker(m.th, m.opts.Mode)) +
				m.th.footerSuccess.Render(" · "+word)
		}
		mode = marker + mode
	}

	// The fill is what carries the marker to the column the LAYOUT reports: the painter follows the
	// fit's arithmetic instead of restating it, so the cells the marker lands on and the cells a
	// click may address cannot drift apart.
	gap := layout.col - m.th.measure.Width(bodyIndent) -
		m.th.measure.Width(layout.info) - m.th.measure.Width(layout.offline)
	fill := m.th.footerText.Render(strings.Repeat(" ", max(0, gap)))
	return m.footerLeft(bodyIndent, layout) + fill + mode
}

// footerLeft paints the row's left half, behind its lead margin, from the fit's two plain runs: the
// fact line on the footer's own tone, and the word for the state a send is refused in styled
// independently, like the mode marker, so the state reads at a glance without recolouring the
// line. It is its own styled run at EVERY width — folded into the info run to be truncated with
// it, as the old narrow branch did, offline lost its error tone exactly where the row is most
// cramped.
//
// A segment of the fact line that carries a tone of its own ([Model.footerToned]) is cut out of the
// line at its entry in the layout's span table and painted on its own. Everything between those
// segments stays on the footer's own tone, and every cell keeps the column the fit measured, since
// the painted pieces re-join to exactly the layout's text.
func (m Model) footerLeft(lead string, layout footerLayout) string {
	var left string
	plain, from := lead, 0
	for _, span := range layout.spans {
		toned, ok := m.footerToned(span)
		if !ok {
			continue
		}
		if plain += layout.info[from:span.at]; plain != "" {
			left += m.th.footerText.Render(plain)
		}
		left += toned
		plain, from = "", span.at+len(span.text)
	}
	if plain += layout.info[from:]; plain != "" {
		left += m.th.footerText.Render(plain)
	}
	if layout.offline != "" {
		left += m.th.footerToneStyle(layout.offlineTone).Render(layout.offline)
	}
	return left
}

// footerToned paints one kept segment of the fact line in a tone of its own, and answers false for
// a segment that stays on the footer's own tone. The git segment is painted span by span
// ([Model.footerGit]); a segment `ui.footer.colors` names is painted whole in the role it names
// ([Model.footerOverride]); and the model the file leaves alone is the footer's one accent, painted
// whole in the `footer-accent` role. Painted whole means the cut text too, where the priority-0 rung
// truncated the segment.
//
// While a watch is active the `watching` marker and the watched workdir are painted in the
// `footer-accent` role ahead of any override: they state the watch, and `ui.footer.colors`
// recolours facts, never state.
func (m Model) footerToned(span footerSegmentSpan) (string, bool) {
	if span.id == footerSegGit {
		return m.footerGit(span), true
	}
	if m.watch.isActive && (span.id == footerSegWatching || span.id == footerSegWorkdir) {
		return m.th.footerAccent.Render(span.text), true
	}
	if style, ok := m.footerOverride(domain.FooterSegment(span.id)); ok {
		return style.Render(span.text), true
	}
	if span.id == footerSegModel {
		return m.th.footerAccent.Render(span.text), true
	}
	return "", false
}

// footerOverride is the style `ui.footer.colors` paints the target in — the footer's own field
// with the foreground of the role the override names — and false where the target keeps its own
// tone. The role is resolved here, at paint, in the scheme the screen is drawn in
// ([Options.colorScheme], which a scheme switch updates with the theme), so an override follows a
// live scheme switch and a live edit of the key alike without a colour cached anywhere: the theme's
// shared styles are never written (themeStyles) and the theme header carries no scheme. A role the
// scheme does not declare keeps the default tone; the load has already refused one
// (internal/config).
func (m Model) footerOverride(target domain.FooterSegment) (lipgloss.Style, bool) {
	role := m.opts.UI.FooterColors.Role(target)
	if role == "" {
		return lipgloss.Style{}, false
	}
	colour, ok := m.opts.colorScheme().Role(role)
	if !ok {
		return lipgloss.Style{}, false
	}
	return m.th.footerText.Foreground(lipgloss.Color(colour)), true
}

// footerGit paints the git segment the layout kept: every piece in its span's tone
// ([footerTone], [theme.footerToneStyle]) — the branch and every zero count on the footer's own
// muted tone, a non-zero `Δ` or `↓` in the `warning` role, a non-zero `↑` in `success`, the
// `git refused` marker in `error` — adjacent
// pieces of one tone joined into one styled run. The pieces are the ones the layout KEPT
// ([footerSegmentSpan]) — an elided branch included — never re-worded from the snapshot, which
// would no longer re-join to the text the fit measured once the branch is shortened. Should they
// ever fail to re-join to that text, the segment is painted plain rather than in cells the layout
// did not count. A branch `ui.footer.colors` names is painted in its own run, in the role it names
// ([Model.footerOverride]); the counts keep the tones their meaning gives them.
func (m Model) footerGit(git footerSegmentSpan) string {
	spans := git.pieces
	if footerSpansText(spans) != git.text {
		return m.th.footerText.Render(git.text)
	}
	// The separators are muted, so a piece's tone is its span's, and a run closes only where the
	// tone changes.
	var pieces []footerSpan
	for i, span := range spans {
		if i > 0 {
			pieces = append(pieces, footerSpan{text: " "})
		}
		pieces = append(pieces, span)
	}
	branch, isBranchToned := m.footerOverride(domain.FooterBranch)
	ownRun := func(piece footerSpan) bool { return isBranchToned && piece.isBranch }
	var out string
	for start := 0; start < len(pieces); {
		if ownRun(pieces[start]) {
			out += branch.Render(pieces[start].text)
			start++
			continue
		}
		end, run := start, ""
		for ; end < len(pieces) && pieces[end].tone == pieces[start].tone && !ownRun(pieces[end]); end++ {
			run += pieces[end].text
		}
		out += m.th.footerToneStyle(pieces[start].tone).Render(run)
		start = end
	}
	return out
}

// footerRow composes the footer's row-th row ([Model.footerLines]) for a window w wide — the ONE
// call to the fit ([footerFit]) and the one place the row's width arithmetic happens. Both readers
// of that arithmetic take it from here: [Model.footerRowContent] paints the layout it returns, and
// [Model.footerModeSpan] hands the marker's cells to the pointer and [Model.footerSegmentSpan] the
// git segment's, the model's and the host's, so what is drawn and what is clickable are one
// value rather than two arithmetics that merely agree today.
//
// The row's segments are the ones its layout names, in the order it names them; each row is fitted
// on its own, so a narrow window spends each row's priorities against that row alone. Only the row
// naming `mode` seats the marker, and the offline word with it — `offline` is not a segment, it
// sits just left of the marker — so every other row's input carries neither. The watch's `watching`
// marker is no layout name either: it is seated just before `workdir`, on the row that names it.
//
// Measurement is the theme's own width authority (ADR 0030 §5) and the margin is bodyIndent in that
// same measure — a row laid out in a measure the painter did not choose is off by a column per wide
// grapheme, and the marker is right-anchored, so that column would land on the mode word.
func (m Model) footerRow(row, w int) footerLayout {
	all := m.footerLeftText()
	in := footerInput{glyphs: all.glyphs}
	if lines := m.footerLines(); row >= 0 && row < len(lines) {
		for _, name := range lines[row] {
			id := footerSegmentID(name)
			if id == footerSegMode {
				in.offline, in.offlineTone = all.offline, all.offlineTone
				in.mode = footerModeText(
					modeMarker(m.th, m.opts.Mode),
					confinementWord(m.opts.Confinement, m.opts.Mode, m.eng.ConfineToWorkspace()),
				)
				continue
			}
			ids := []footerSegmentID{id}
			if id == footerSegWorkdir {
				ids = []footerSegmentID{footerSegWatching, footerSegWorkdir}
			}
			for _, seg := range all.segments {
				if slices.Contains(ids, seg.id) {
					in.segments = append(in.segments, seg)
				}
			}
		}
	}
	in.width, in.margin, in.measure = w, m.th.measure.Width(bodyIndent), m.th.measure
	return footerFit(in)
}

// footerLeftText composes the footer's left half as PLAIN, UNJOINED, NAMED segments in row order: the outward-in facts
// (host, model, effort, workdir), the workspace's git segment while a snapshot is held
// ([Model.gitSnapshot], [gitFooterSpans]), the session's spend, and the bare word for the state a send is
// refused in, each one empty where nothing has named it. They stay apart because the fit spends them one at a time — a
// run joined here could only be truncated as a whole, where the ladder drops entire segments WITH
// their separators ([footerFit]) — and the join itself now happens there.
//
// The effort word joins the run with the upstream facts and BEFORE the workdir: how hard the
// model is asked to think is a property of the model answering, not of where the session is
// pointed, so it sits on the upstream side of the outward-in reading. A model whose dial the
// server reports nothing about contributes no word at all — the segment is present exactly when
// /effort is (ADR 0060) — and, like every unnamed segment, it leaves with its separator.
//
// The model slot is the WHOLE of [Model.upstreamSegments] joined, never its first element: that
// slice's stated promise is that a stand-in word may yet be more than one, and its callers never
// index it.
//
// The spend is the WHOLE session's Spend (money) — the main agent's totals with every delegate's
// and every Workflow's, background ones included (delegateUsageTotal), the same sum the /usage
// pane's session row states — so the footer and the pane never name two amounts for one session.
// It is present only once some call was priced (spendText): a session on servers with no `price:`
// shows no segment at all rather than a zero no server charged.
//
// The workdir is the session view's own ([viewBinding]): while a watch is active that is the
// WATCHED session's, led by the `watching` marker ([footerSegWatching]) that says so, and the git
// segment reads the watched snapshot ([Model.footerGitSegment]); a watch of an unknown workspace
// shows the marker alone. The host, model and effort stay the watcher's own.
func (m Model) footerLeftText() footerInput {
	var effort string
	override, profile := m.eng.ThinkingEffort()
	support := m.effortSupport()
	if label, show := footerEffortLabel(override, profile, stripEscapes(support.Default), support.Supported); show {
		effort = label
		// A model that always reasons keeps its level: the engine asks for off there too, and gets
		// a reasoning reply anyway.
		if m.eng.ReasoningPaused() && !support.Mandatory {
			effort = string(domain.EffortOff)
		}
	}
	watching := ""
	if m.watch.isActive {
		watching = watchingLabel
	}
	in := footerInput{
		segments: []footerSegment{
			{id: footerSegHost, text: stripEscapes(hostDisplay(m.opts))},
			{id: footerSegModel, text: footerRun(m.th.glyphs, m.upstreamSegments()...)},
			{id: footerSegEffort, text: effort},
			{id: footerSegWatching, text: watching},
			{id: footerSegWorkdir, text: m.binding.workdir},
			m.footerGitSegment(),
			{id: footerSegSpend, text: spendText(domain.Sum(m.usage, m.delegateUsageTotal()), m.currency())},
		},
		glyphs: m.th.glyphs,
	}
	switch {
	case m.hb.offline:
		in.offline, in.offlineTone = offlineLabel, footerToneError
	case m.hb.loading:
		in.offline, in.offlineTone = loadingLabel, footerToneWarning
	}
	return in
}

// footerGitSegment is the git segment, worded into its toned pieces ([gitFooterSegment]): the
// [gitRefusedLabel] marker alone, in the error tone, while the slot holds a refusal sentence
// ([GitRefusedError]) — so a refused repository never reads as no repository — or an empty one —
// the segment absent WITH its separator — while no snapshot is held: unwired, not yet landed, or a
// workspace outside any work tree. The slot is the git slot of the view in place
// ([viewBinding].git): while a watch is active that is the WATCHED workspace's, never the host's, so
// a watch of an unknown workspace — which reads none — shows no git segment at all.
func (m Model) footerGitSegment() footerSegment {
	snap, ok := m.gitSnapshot()
	refusal := m.binding.git.refusal
	switch {
	case refusal != "":
		return gitFooterSegment([]footerSpan{{text: gitRefusedLabel, tone: footerToneError}})
	case !ok:
		return gitFooterSegment(nil)
	}
	return gitFooterSegment(gitFooterSpans(snap, m.th.glyphs))
}

// footerModeText joins the mode marker with Auto's blast-radius word the way the footer paints
// them: the separator travels WITH the word, exactly as the offline segment's ✦ does, so no styled
// run ever ends on a space. A rung that names no blast radius is its marker alone.
func footerModeText(marker, word string) string {
	if word == "" {
		return marker
	}
	return marker + " · " + word
}

// footerModeSpan words the footer's mode marker and PLACES it in a window w wide. text is the plain
// string the marker is painted with — the mode's symbol and label, plus Auto's blast-radius word —
// and col is the screen column its first cell lands on; the marker is right-anchored, with the
// slot's own trailing bodyIndent margin between its last cell and the window edge.
//
// ok is false only at the fit's FLOOR, where the marker cannot seat whole between its two margins
// and the marker drops WHOLE (a clipped mode word would name a blast radius the session is not in).
// Every wider window keeps it: the ladder gives up segments off the LEFT run instead. A click on
// the footer at that floor names nothing, because there is nothing drawn to click.
//
// It is the pointer's reading of the ONE composition of the row naming `mode` ([Model.footerRow],
// [Model.footerModeRow]) — the same layout [Model.footerRowContent] paints — so the cells the mode
// row of [footerControls] (footercontrols.go) addresses and the cells the marker is drawn on are
// one value rather than two arithmetics that merely agree today.
func (m Model) footerModeSpan(w int) (text string, col int, ok bool) {
	layout := m.footerRow(m.footerModeRow(), w)
	return layout.mode, layout.col, layout.hasMode
}

// footerSegmentSpan places the footer's segment id in a window w wide: the footer row it stands on
// ([Model.footerLines]), the screen column of its first cell and the cells it covers, read off that
// row's span table ([footerLayout.span]) — the one composition [Model.footerRowContent] paints from,
// so the cells a footer control's click addresses ([footerControls], footercontrols.go) are the
// cells the segment is drawn on: an elided branch or a truncated model's `…` is clickable on every
// cell it shows. ok is false where no row shows it: a segment with no text (no git snapshot held),
// a layout that names no such segment, a ladder that dropped it, or the floor, whose truncated run
// carries no span table.
func (m Model) footerSegmentSpan(id footerSegmentID, w int) (row, col, cells int, ok bool) {
	for i := range m.footerLines() {
		if span, shown := m.footerRow(i, w).span(id); shown {
			return i, span.col, span.cells, true
		}
	}
	return 0, 0, 0, false
}

// The words the footer says about the Upstream that are not facts about a model.
const (
	// connectingLabel stands where the model goes while a wired heartbeat has not bound one yet —
	// the honest word for the seconds between the first paint and the first landed beat (startup
	// discovery is now that beat).
	connectingLabel = "connecting…"
	// offlineLabel is the footer's own word for the state a send is refused in.
	offlineLabel = "offline"
	// loadingLabel stands in offline's slot while the server is up but still loading its model —
	// the state a send is held in until the load ends.
	loadingLabel = "loading"
	// watchingLabel is the marker a watch puts before the watched workspace, so the path and branch
	// that follow are never read as apogee's own ([footerSegWatching]).
	watchingLabel = "watching"
)

// upstreamSegments is the footer's upstream fact: the display model, or the single word
// "connecting…" while a wired heartbeat has not bound one yet. The context window used to travel
// beside it and no longer does — it is stated live by the status line's gauge, which measures it
// against what the conversation has actually spent — so a stand-in word now replaces the model
// alone and there is no second word to pair it with.
//
// An actuation in flight outranks both (ADR 0029 D6): "loading <profile>…" is the more specific
// truth than "connecting…", and while a model is still bound it is the honest replacement for a
// binding the launcher is in the middle of invalidating.
//
// It stays a slice because the caller joins it into a run of ✦-separated segments and a stand-in
// word may yet be more than one; the callers never index it.
func (m Model) upstreamSegments() []string {
	if label := m.actuationLabel(); label != "" {
		return []string{label}
	}
	if m.opts.Model == "" && m.observesUpstream() {
		if m.hb.loading {
			// The server has answered — the offline slot says `loading` — so "connecting…" would be
			// untrue, and there is no model yet to name in its place.
			return nil
		}
		return []string{connectingLabel}
	}
	return []string{stripEscapes(displayModel(m.opts.Model))}
}

// newStartupView builds the one-time start-up box's facts from the resolved display Options — the
// single source both newModel's seed and /clear's re-seed (startNewSession) read, so the fresh-launch
// box and the post-/clear box can never drift. Version is BaseVersion (the clean release version), not
// the full provenance-tagged Options.Version the footer shows — followed by the newer release and its
// upgrade command once the boot update check has found one (startupVersion, update_check.go).
func newStartupView(opts Options) startupView {
	return startupView{
		Logo:    strings.TrimRight(apogeeLogo, "\n"),
		Host:    hostDisplay(opts),
		Model:   displayModel(opts.Model),
		Context: format.Tokens(opts.ContextWindow),
		Version: startupVersion(opts),
	}
}

// hostDisplay is the upstream host label the footer and the start-up box both show: the
// configured HostAlias, or the raw endpoint URL when no alias is set. It is the single source of
// that fallback so the box's host and the footer's host can never diverge (they read one function
// of the same Options).
func hostDisplay(opts Options) string {
	if opts.HostAlias != "" {
		return opts.HostAlias
	}
	return opts.Endpoint
}

// modelWeightExt is the set of weight-file extensions displayModel strips. It is a fixed
// whitelist rather than a blind filepath.Ext trim because model ids carry version dots
// ("qwen2.5-coder"), and an unconditional strip would eat the ".5-coder" tail.
var modelWeightExt = map[string]bool{
	".gguf":        true,
	".ggml":        true,
	".bin":         true,
	".safetensors": true,
}

// displayModel renders a model identifier for the footer. A local server often reports its
// active model as a filesystem path (e.g. /models/qwen2.5-coder-7b.gguf); the footer wants just
// the name, so this strips the directory and a known weight-file extension. It is display-only:
// opts.Model stays the canonical id sent to the server on every request (wire.go), so the strip
// never reaches the wire — mirroring modeLabel.
//
// No model at all renders as nothing, so the footer and the start-up box simply omit the segment
// (nonEmpty). The guard is not cosmetic: filepath.Base("") is ".", and with the model bound late
// by the first heartbeat there is now a real window at every cold start in which a lone "." would
// be shown as the model.
func displayModel(s string) string {
	if s == "" {
		return ""
	}
	base := filepath.Base(s)
	if modelWeightExt[strings.ToLower(filepath.Ext(base))] {
		base = base[:len(base)-len(filepath.Ext(base))]
	}
	return base
}

// modeLabel renders an autonomy mode as a human-friendly footer label (spaced, not the
// hyphenated wire form). It is display-only: the --mode flag, config.yaml, and every domain
// string stay canonical ("ask-before"); only the footer reads "ask before".
func modeLabel(m domain.Mode) string {
	switch m {
	case domain.ModePlan:
		return "plan"
	case domain.ModeAskBefore:
		return "ask before"
	case domain.ModeAllowEdits:
		return "allow edits"
	case domain.ModeAuto:
		return "auto"
	default:
		return string(m)
	}
}

// modeSymbol maps an autonomy mode to the glyph that leads its footer marker (the glyphs in
// theme.go): ⊞ plan, ◐ ask before, ✔ allow edits, ⏵⏵ auto. An unknown mode has no glyph — an
// off-ladder value states its word alone rather than borrowing another rung's shape.
//
// It is display-only and deliberately separate from modeLabel: the label is also read aloud in
// sentences (the confinement overlay's "the current mode is ask before"), where a glyph would be
// noise. Only the footer's marker leads with the symbol.
func modeSymbol(th theme, m domain.Mode) string {
	switch m {
	case domain.ModePlan:
		return th.glyphs.modePlan
	case domain.ModeAskBefore:
		return th.glyphs.modeAskBefore
	case domain.ModeAllowEdits:
		return th.glyphs.modeAllowEdits
	case domain.ModeAuto:
		return th.glyphs.modeAuto
	default:
		return ""
	}
}

// modeMarker is the footer's mode marker as one string — the mode's symbol, a space, and its
// friendly label ("◐ ask before"). It is composed here rather than at the call site so the two
// halves are rendered under a SINGLE style: the glyph carries the mode's colour because it is
// part of the same styled run as the word, not because it was coloured to match (footerContent).
// A mode with no symbol (off the ladder) renders its label alone, with no leading space.
func modeMarker(th theme, m domain.Mode) string {
	if sym := modeSymbol(th, m); sym != "" {
		return sym + " " + modeLabel(m)
	}
	return modeLabel(m)
}

// The three words the footer's mode marker can carry about Auto's blast radius (confinementWord).
// They are constants because footerContent reads two of them back — unconfined is the run it
// paints in the error tone, confined the run it paints in the success tone — and a marker that
// named a state by a literal the word function no longer produces would say nothing at all.
const (
	confinedWord   = "confined"
	unconfinedWord = "unconfined"
	gatedWord      = "gated"
)

// confinementWord is the second half of the footer's mode marker: the one word for what Auto's
// blast radius actually IS on this host. It is empty on every other rung, because confinement
// attaches to Auto alone (ADR 0012) — the three lower rungs gate every subprocess call through
// Approval whatever the flag says, so a word there would name a fence nothing reads.
//
// Auto has exactly three cells, and each gets its own word rather than a shared "fenced/not":
// the flag on with a backend that can fence is "confined"; the flag off is "unconfined", the
// user's own "I am the sandbox" and the one state where Auto runs with their full privileges,
// which is why the footer paints that word in the error tone; and the flag on where the
// backend cannot fence the filesystem is "gated" — the vocabulary probe.DegradedNotice already
// uses for it ("auto mode is gating terminal commands"), and not a fault: it is the ladder doing
// what the ADR says ("confine if you can, gate if you can't"). The footer gives each word its own
// tone: "confined" the success tone, "unconfined" the error tone, "gated" the mode's own colour.
//
// Pure, so the wording is table-testable without a Model. confine is the LIVE setting the next
// Resolution would read ([Engine.ConfineToWorkspace]), not a boot Option; info is the host
// situation the composition root resolved ([ConfinementInfo]), whose zero value — a binary that
// wired no backend — cannot promise a fence and so reads as gated, the honest end.
func confinementWord(info ConfinementInfo, mode domain.Mode, confine bool) string {
	switch {
	case mode != domain.ModeAuto:
		return ""
	case !confine:
		return unconfinedWord
	case info.Caps.FSWrite:
		return confinedWord
	default:
		return gatedWord
	}
}

// throughputSuffix is the status line's "· N tok/s" readout while a Turn generates: the last
// completion's server-reported token count over the window from that Turn's first output event
// — reasoning or visible token — as foldStats timed it. It renders nothing below one token per
// second, which covers both a genuinely sub-1 tok/s turn and an UNMEASURED one: a window under
// throughputWindowFloor reaches here as a zero, deliberately, and is shown as no reading at all
// rather than clamped into a plausible-looking number. Keeps the black status field clean.
func (m Model) throughputSuffix() string {
	if m.tokPerSec < 1 {
		return ""
	}
	return m.th.statusBar.Render(fmt.Sprintf(" · %.0f tok/s", m.tokPerSec))
}

// exchangeTotalFormat wraps the Exchange's running total (its argument: the formatElapsed clock)
// where it hangs off the running phrase's own clock (totalSuffix).
const exchangeTotalFormat = " [total %s]"

// totalSuffix is the status line's " [total 03:15s]" readout while a worker runs: how long the
// whole Exchange has been going at now, counted from the TOP-LEVEL slot's run clock
// ([runActivity.since]) — stamped when enterRunning opens that slot, kept by moveActivity through
// every change of phrase, and cleared with the board when the worker unwinds. It deliberately never
// reads the shown slot: inside a run view or a delegate fan-out the phrase's own clock counts that
// child, while the total keeps counting the human's Exchange across all of them. It rides the
// spinner tick like every other readout on the row, so it needs no timer of its own.
//
// It renders nothing while the top-level slot holds no clock — the defensive case activity.elapsed
// guards for the phrase's clock — rather than a total measured from the epoch.
func (m Model) totalSuffix(now time.Time) string {
	since := m.acts.at(runRef{}).since
	if since.IsZero() {
		return ""
	}
	return m.th.statusBar.Render(fmt.Sprintf(exchangeTotalFormat, formatElapsed(now.Sub(since))))
}

// statusLine renders what is happening on the left and the live context gauge (or a key hint)
// on the right, justified across the window. While a worker runs the left slot is the live
// activity phrase plus an elapsed clock ("⣻ reading · 3s" — the verb carries no target of its
// own, toolActivityVerb) — what the human is actually asking, in place of the turn index, which
// answered none of it. Idle renders nothing
// there (the input box below already invites a message) beyond what is queued; the blocked and
// errored states keep their own words, with no spinner and no clock (nothing is ticking). Any
// staged interjections add their count to whatever the slot holds. The left slot hangs off
// the transcript's own text column: it leads with bodyIndent, so the spinner lines up with the
// body text above it rather than with the ✦/❯ marker column (layout.md). The right slot mirrors
// that lead: whatever occupies it — gauge, key hint, copy flash, primed Ctrl+C — ends bodyIndent
// short of the window edge, the column the footer's mode marker below it ends in, so nothing in
// the slot ever touches the terminal's last column. It reads only display values off Options and
// the model's own state — never off the Engine mid-step.
//
// The LEFT slot is composed to the window's width rather than composed long and clipped to it
// (statusLeft) — the popupTitleLine posture, one row down — and, while the gauge holds the right
// slot, to the width the gauge leaves it (statusLeftBeside), so a long phrase gives way to the
// gauge rather than dropping it.
func (m Model) statusLine() string {
	left := m.statusLeft()
	// Fill the whole width with black-bg cells — segments, the justify gap and the right slot's
	// trailing margin alike — so the info line reads as one solid black bar joined to the prompt
	// box below it. A plain justify gap (or a bare-space margin) would show the terminal's default
	// background through the seam. statusRight returns a fully pre-styled string (the gauge carries
	// its own per-cell backgrounds), so it is concatenated raw rather than re-wrapped, which would
	// clobber those backgrounds; the margin is styled separately and appended for the same reason.
	// An empty slot gets no margin: the justify gap already paints black to the last column, so two
	// orphan cells would move nothing. The gap arithmetic below reads the widened right slot, so
	// the too-narrow drop simply happens two columns earlier — the margin's honest price.
	//
	// The slot is composed knowing the room the left slot leaves it — the window less the left
	// slot, the margin and the one-column gap the drop below insists on — because one occupant has
	// a long and a short form and picks between them by that room (escStopHint); every other
	// occupant ignores it and is dropped whole below as before.
	right := m.statusRight(m.rightRoom(left))
	// The gauge is the one occupant the left slot makes room for: a long phrase — a delegate named
	// by a 150-character item label — must not cost the row its only reading of the window's fill.
	// The room comes out of the PHRASE alone (statusLeftBeside); where even the lead and the trail
	// cannot stand beside it, the slot is composed to the full width and the gauge dropped below as
	// before. The hints keep that drop rule: they are not a reading the phrase should yield to —
	// but the Exchange total is, so it gives way to them first (yieldTotal).
	if gauge := m.contextGauge(); right != "" && right == gauge {
		if reserved, ok := m.statusLeftBeside(gauge); ok {
			left = reserved
		}
	} else if right != "" {
		left, right = m.yieldTotal(left, right)
	}
	if right != "" {
		right += m.th.statusBar.Render(bodyIndent)
	}
	gap := m.width - m.th.measure.Width(left) - m.th.measure.Width(right)
	if gap < 1 {
		// Too narrow for the right slot: the slot is dropped, but the BAND is not. Squaring the
		// truncated left slot onto the status bar's own field keeps the row exactly one window wide
		// with every cell painted, so the columns the gauge would have held stay black instead of
		// being padded later with the terminal's default background — "the black field runs past it
		// to the edge regardless" (layout.md).
		return squareOnField(m.th.measure, m.th.statusBar, left, max(0, m.width))
	}
	return left + m.th.statusBar.Render(strings.Repeat(" ", gap)) + right
}

// rightRoom is the columns the status line's right slot may spend beside left: the window less the
// left slot, the right slot's bodyIndent margin and the one-column justify gap statusLine insists on.
func (m Model) rightRoom(left string) int {
	return m.width - m.th.measure.Width(left) - len(bodyIndent) - 1
}

// yieldTotal makes the Exchange total (totalSuffix) give way to a right-slot HINT — the primed
// ctrl+c and esc hints, a flash, `esc×2 cancel`, a run view's breadcrumb hint. The total is a
// reading the human can do without for a moment; a hint says what the next key does. So wherever
// left, carrying the total, would cost the hint its long form (escStopHint, fitBreadcrumbHint) or
// its place on the row (statusLine's too-narrow drop), the left slot is recomposed without the
// total and the hint composed again beside it. A left slot with no total to drop, or a hint that
// already stands whole beside it, comes back unchanged.
func (m Model) yieldTotal(left, right string) (string, string) {
	bare := m.statusLeftWithin(m.width, false)
	if bare == left {
		return left, right
	}
	bareRight := m.statusRight(m.rightRoom(bare))
	if bareRight == right && m.rightRoom(left) >= m.th.measure.Width(right) {
		return left, right
	}
	return bare, bareRight
}

// statusLeft composes the status line's left slot to the window's WIDTH: the two-column body lead,
// the state's own words, and then the "N queued" readout of what is waiting to go out — in every
// state, because a queue that survives a stop or an error (it does) must keep saying so at idle
// too, where the slot is otherwise empty. The background workflows' readout ("1 workflow running",
// "· 1 workflow waiting for you") follows it, under the same keep-it-whole rule (statusTrail).
//
// The width is spent in the order the slot is READ for, exactly as a pane's title row spends its
// own (popupTitleLine, layout.md): the count is the last thing the slot gives up, and the state's
// phrase is the thing trimmed around it. That is not a nicety — the band the count belongs to is
// the first surface the frame's row allocation drops, and on the short windows where it is gone the
// status line is the ONLY place the frame says anything about a queue at all. Composing the slot
// long and clipping it to the window put the count on the end of the clip, so at 20 columns a
// running turn's phrase pushed it off the row and the queue vanished from the frame entirely.
//
// Below two columns of room the phrase would be an ellipsis and nothing else, so it is dropped
// whole and its separator with it — the slot never reads " · 2 queued" with no phrase in front of
// the separator.
func (m Model) statusLeft() string {
	return m.statusLeftWithin(m.width, true)
}

// statusLeftBeside composes the left slot to leave the context gauge its room on the row: the
// window less the gauge, its bodyIndent margin and the one-column justify gap (statusLine). Only
// the phrase is trimmed for it — the lead and the trail stay whole, which is what the slot's own
// spend order already guarantees (statusLeftWithin) — so ok is false wherever the composed slot
// still overruns that width: the idle or trail-only slot the gauge would have to cut into, or a
// window too narrow for the lead and the trail beside the gauge at all. The caller then drops the
// gauge, exactly as it did before the room was reserved.
func (m Model) statusLeftBeside(gauge string) (string, bool) {
	width := m.width - m.th.measure.Width(gauge) - len(bodyIndent) - 1
	left := m.statusLeftWithin(width, true)
	return left, m.th.measure.Width(left) <= width
}

// statusLeftWithin is statusLeft composed to width columns rather than to the window's: the same
// spend order, the phrase trimmed around the lead and the trail. A slot with no phrase is its lead
// and trail whatever the width, so it can overrun a width narrower than those two. withTotal is
// whether a running slot may carry the Exchange total at all (totalSuffix): statusLine composes it
// without one where the total gives way to a right-slot hint (yieldTotal).
func (m Model) statusLeftWithin(width int, withTotal bool) string {
	lead := m.th.statusBar.Render(bodyIndent)

	// richer is the running slot's fuller forms, richest first — the same row one or two rungs up
	// from phrase, which is the plain form — and nil in every other state (runningForms). The rungs
	// sit INSIDE the phrase (the `quiet` qualifier between the activity and its clock, the total
	// before the throughput readout), so they cannot be fragments the width test appends after the
	// fact: the slot is composed every way and the width below picks the first that fits, which is
	// also what drops a rung whole rather than truncating it — see below.
	var phrase string
	var richer []string
	switch m.state {
	case stateIdle:
		// Idle says nothing for itself — the input box below already invites a message — with THREE
		// exceptions. An open /settings pane the frame could not seat leaves its fact here, the licence
		// layout.md gives every surface that gives way entirely (settingsGiveWayPhrase); a session
		// with no server bound carries its standing fact here for as long as that holds, which is what
		// survives the esc that closes the pane asking about it (preboundPhrase, ADR 0036); and a
		// session waiting on something slow — a launcher verb, a git action, a session load, a bare
		// /rename, the first beat — shows the spinner, the word for that wait and its clock, so a slow
		// box never looks stuck (busyPhrase, busy.go). They rank in that order: a modal swallowing every key but the frame chords on a
		// window showing none of it is the most urgent fact, the session's standing fact is still
		// there when it closes, and a wait is narrated only once neither is owed. Every other idle
		// frame leaves the slot to the queue, as before.
		phrase = m.settingsGiveWayPhrase()
		if phrase == "" {
			phrase = m.preboundPhrase()
		}
		if phrase == "" {
			// Paint time, on the wall clock: the busy wait is the watcher's own process waiting, and
			// a frame reads every session stamp against the present (sessionNow stamps, it never paints).
			phrase = m.busyPhrase(time.Now())
		}
	case stateRunning:
		phrase, richer = m.runningForms(withTotal)
	case stateAwaitingApproval:
		phrase = m.th.statusBar.Render("approval needed")
	case stateAwaitingAsk:
		phrase = m.th.statusBar.Render("answer needed")
	case stateErrored:
		phrase = m.th.statusError.Render("error")
	}
	if phrase == "" {
		return lead + m.statusTrail(false)
	}

	queued := m.statusTrail(true)
	room := width - m.th.measure.Width(lead) - m.th.measure.Width(queued)
	// The rungs above the plain phrase are given up whole, richest first: the Exchange total goes
	// FIRST, then the quiet qualifier, and only then is the plain phrase truncated. Neither rung ever
	// truncates into "[total 03:…" or "· quie…", which would report neither the fact nor its own
	// word and would cost the phrase its last columns to say so.
	for _, form := range richer {
		if m.th.measure.Width(form) <= room {
			phrase = form
			break
		}
	}
	if m.th.measure.Width(phrase) <= room {
		return lead + phrase + queued
	}
	if room <= 1 {
		return lead + m.statusTrail(false)
	}
	return lead + m.th.measure.Truncate(phrase, room, "…") + queued
}

// runningForms composes the running left slot — the spinner, the phrase with its clock
// (runningPhrase), the Exchange total (totalSuffix) and the throughput readout — as plain, the form
// every row can fall back to, and richer, the fuller forms statusLeftWithin tries first, richest
// first. A stalled row offers quiet+total, then quiet; an unstalled row offers plain+total. Without
// a total (withTotal false, or a top-level slot with no clock) the total's rungs collapse into the
// ones below them, so the chain reads exactly as it did before the total existed.
func (m Model) runningForms(withTotal bool) (plain string, richer []string) {
	// The paint's present stays the wall clock: the clocks it shows are measured FROM session stamps
	// (Model.sessionNow), which a watch already maps onto this clock, so the row counts up live.
	now := time.Now()
	glyph := m.spin.view(m.th, m.opts.UI.Spinner, m.opts.UI.SpinnerColor)
	spinner, throughput := glyph+m.th.statusBar.Render(" "), m.throughputSuffix()
	total := ""
	if withTotal {
		total = m.totalSuffix(now)
	}
	// The row speaks for the run the human is LOOKING at: the top-level conversation, or the
	// delegation whose run view is open (ADR 0063, runview.go). A stage level is not a run, so
	// it speaks for the run the stage's workflow stands in (Model.viewedRun) — the stage's items
	// are that run's children, and the board names them as it does there. The total alone reads
	// the top-level slot whatever the view (totalSuffix).
	view := m.viewedRun()
	shown := spinner + m.runningPhrase(view, now, false)
	plain = shown + throughput
	if m.isStalled(view, now) {
		quiet := spinner + m.runningPhrase(view, now, true)
		richer = []string{quiet + total + throughput, quiet + throughput}
	} else {
		richer = []string{shown + total + throughput}
	}
	return plain, richer
}

// shownSlot resolves WHICH run the status line speaks for, the slot it renders, and the NAME that
// slot's phrase wears. view is the run the human is looking at — the top-level conversation, or the
// delegation whose run view is open (ADR 0063).
//
// Four cases, in the order they outrank one another:
//
//   - A stopping TOP-LEVEL slot takes the row whatever else is on the board. The stop is the whole
//     run's — a child cannot outlive the Turn it runs inside (ADR 0013 D5) — so a child slot left
//     standing while the worker unwinds must never speak over it (activity.go).
//   - Inside a run view the row is that run's own slot, verbatim: the human is looking at one
//     delegate, so the row says what THAT delegate is doing.
//   - At the top level with delegates running, the row is theirs and not the parent's: a parent
//     inside a delegation is doing nothing of its own to report. Exactly one live delegate keeps
//     its own phrase under its own name — "repo-scout · reading".
//   - Two or more live delegates are MERGED into one count, "2 sub-agents · working", because the
//     row has space for one sentence and picking a delegate out of a fan-out made it flicker
//     between whichever spoke last. The merged slot counts from the OLDEST live child's clock, so
//     the number the human is reading never restarts when a sibling emits.
//
// The name is resolved here rather than at fold time: it is display identity the run head may not
// have folded yet, and an unresolved one costs a fallback word, not a wrong word (transcript.runName).
func (m Model) shownSlot(view runRef) (runRef, runActivity, string) {
	if top := m.acts.at(runRef{}); top.act.kind == actStopping {
		return runRef{}, top, ""
	}
	if view != (runRef{}) {
		return view, m.acts.at(view), m.transcript.runName(view)
	}
	kids := m.acts.children()
	switch len(kids) {
	case 0:
		return runRef{}, m.acts.at(runRef{}), ""
	case 1:
		return kids[0], m.acts.at(kids[0]), m.transcript.runName(kids[0])
	}
	oldest, _ := m.acts.oldestChild()
	slot := m.acts.at(oldest)
	// A synthesised phrase, because no single slot is being shown: the count goes in where a name
	// would, so the merged sentence composes through activity.text's own sub-agent prefix rule.
	slot.act = activity{kind: actWorking, depth: oldest.depth, spawn: oldest.spawn, since: slot.since}
	return oldest, slot, fmt.Sprintf("%d %ss", len(kids), subAgentActivityName)
}

// isStalled is whether the row owes the human the fact that the run it is SHOWING has gone silent
// (activity.quiet). The stall guard evaluates the shown slot and not the board: with a fan-out
// running, a busy sibling is no evidence that the delegate on the row is alive.
func (m Model) isStalled(view runRef, now time.Time) bool {
	run, slot, _ := m.shownSlot(view)
	return slot.act.quiet(m.quietClock(run, slot), now, m.opts.UI.StallAfter)
}

// quietClock is WHEN the run behind a shown slot was last heard from — the origin the stall guard
// measures its silence from (activity.quiet).
//
// A DELEGATE reads its own slot's stamp, which is what gives each child of a fan-out a silence of
// its own. The top-level run reads the engine-wide clock ([sessionView.lastEvent]) instead, because that
// one is restamped by EVERY Event variant — usage accounting, an audit record, a fired mechanism —
// and not only by the ones that move an activity, so the parent's guard keeps exactly the reach it
// had before the board existed. A delegate slot that has not been stamped yet falls back to the
// same clock rather than to the epoch, the elapsed/quiet posture throughout.
func (m Model) quietClock(run runRef, slot runActivity) time.Time {
	if run.depth == 0 || slot.lastEvent.IsZero() {
		return m.lastEvent
	}
	return slot.lastEvent
}

// runningPhrase composes the running left slot's styled text: the activity phrase, the stall
// guard's bare `quiet` qualifier when quiet says the row owes it, and the clock counting THIS
// activity — "thinking · quiet · 02:59s" while the engine is silent, "thinking · 12s" in every
// frame that owes nothing. There is ONE clock either way, and it is the ACTIVITY's: it counts
// continuously and never jumps backwards when the qualifier appears or clears. The guard's own
// span is not shown at all, because in the case it was built for — an engine that never spoke
// after the request went out — the two spans are the same one, and the row stated it twice.
//
// The qualifier's fragment, its separator included, wears the amber statusWarning; the phrase and
// the clock keep the bar's own field, since the clock belongs to the activity rather than to the
// guard. Amber and deliberately not the red statusError the errored state keeps for itself: this
// qualifies a phrase that is still running, it does not announce a fault (theme.go). The qualifier
// disappears by itself the moment an Event lands, since the clock activity.quiet reads is restamped
// there (sessionView.lastEvent).
//
// An activity with no phrase — the defensive case, since every path into stateRunning sets one —
// degrades to the bare clock rather than to a dangling separator, and can never be the qualified
// case: activity.quiet speaks only for thinking and responding, and both always word themselves.
// now is passed in so the composition is testable off the wall clock.
//
// WHICH run's slot it composes is shownSlot's answer, not this function's: view names the run the
// human is looking at, and the board decides whether that is the parent's own phrase, a single
// delegate's under its own name, or a fan-out merged into one count. The phrase itself stays pure
// (activity.go) — the name is resolved per frame against the transcript, because it is display
// identity the run head may not have folded yet.
func (m Model) runningPhrase(view runRef, now time.Time, quiet bool) string {
	_, slot, name := m.shownSlot(view)
	clock := formatElapsed(slot.act.elapsed(now))
	phrase := slot.act.text(name)
	switch {
	case phrase == "":
		return m.th.statusBar.Render(clock)
	case quiet:
		return m.th.statusBar.Render(phrase) + m.th.statusWarning.Render(quietQualifier) + m.th.statusBar.Render(" · "+clock)
	default:
		return m.th.statusBar.Render(phrase + " · " + clock)
	}
}

// escStopHintPlain is the armed-esc hint as it always read: a second press while the gesture is
// armed stops the run. It is the whole hint wherever no delegation group is in flight, and the fallback of the
// two longer forms below where the row has no room for them.
const escStopHintPlain = "press esc again to cancel"

// escStopHintKeepsFormat is the armed-esc hint while a delegation group holds finished delegations
// (its arguments: the count, and `delegation` or `delegations` for it): what a second esc does to
// the group — the finished reports stay with the settled Turn and the members still working are
// stopped, each folded to a partial result, the queued ones never started (ADR 0088 D2).
const escStopHintKeepsFormat = "press esc again to cancel — keeps %d finished %s, stops the rest"

// escStopHintSkipsFormat is the armed-esc hint while a delegation group holds no finished delegation
// yet but does hold QUEUED ones (its argument: how many): a message sent now with ctrl+g pre-empts
// those instead of stopping anything (preemptDelegation), which is the alternative the human is
// choosing against with a second esc. It names ctrl+g, not ⏎: an ordinary ⏎ message waits for the
// whole wave and skips nothing (ADR 0025, amended 2026-10-05).
const escStopHintSkipsFormat = "press esc again to cancel — ctrl+g a message instead skips the %d queued"

// escStopHint words the armed-esc hint for the room the slot has. While a sub_agent group is in
// flight in the open Turn (transcript.inFlightFanOut) the hint says what a second esc would do
// to it: with members finished, that their reports are kept and the rest stopped (a cancel settles,
// ADR 0088); with none finished but some queued, that a message sent now with ctrl+g skips those
// instead. It
// says so only where the whole sentence fits: a long form the slot would drop whole (statusLine)
// or the row would truncate to "keeps 3 fin…" states neither fact, so a row too tight for it falls
// back to the plain hint, exactly as the quiet qualifier falls back to the plain running phrase
// (statusLeft). A serial group (width 1) reads the same as a pooled one: its members not drawn yet
// are queued, counted off the size the engine announced, and a member whose report is already
// paired is a finished one a second esc keeps.
func (m Model) escStopHint(room int) string {
	finished, queued, ok := m.transcript.inFlightFanOut()
	if !ok {
		return escStopHintPlain
	}
	var long string
	switch {
	case finished == 1:
		long = fmt.Sprintf(escStopHintKeepsFormat, finished, "delegation")
	case finished > 1:
		long = fmt.Sprintf(escStopHintKeepsFormat, finished, "delegations")
	case queued >= 1:
		long = fmt.Sprintf(escStopHintSkipsFormat, queued)
	default:
		return escStopHintPlain
	}
	if m.th.measure.Width(long) > room {
		return escStopHintPlain
	}
	return long
}

// quietQualifier is the stall guard's whole surface: the word, and the separator that hangs it off
// the running phrase (runningPhrase). It says nothing about how long, and nothing about what the
// silence means — a 43k-token prompt is legitimately silent for a minute or two, so the honest
// fact is that nothing has arrived, never a verdict about it.
const quietQualifier = " · quiet"

// statusRight is the status line's right slot: the live context gauge when token usage is
// known — the viewed run's inside a run view, never the parent's (contextGauge) — else a
// state-appropriate key hint. Until the first UsageEvent folds a turn's total into ctxUsed (and
// again after /clear and /compact zero it) the gauge shows the engine's `~` estimate once a Turn
// start has taken one, and is empty before that — so the hint shows before anything is measured or
// estimated, and the gauge takes the slot the moment either is. A tool-result estimate
// (ContextEstimateEvent) shows `~` over a standing reading too, until the next reading lands. An
// estimate never takes it from
// stateErrored's `enter dismiss` (contextGauge); a real reading does, as it always has. Every branch
// returns its occupant flush — statusLine appends the trailing margin at one seam, so the whole
// slot moves together and no branch has to remember an inset of its own. room is the columns the
// slot may spend (statusLine), read by the two occupants that have a longer form to offer
// (escStopHint, and the run view's hint through fitBreadcrumbHint); the others are composed as they
// are and dropped whole by statusLine if they do not fit.
func (m Model) statusRight(room int) string {
	// A primed Ctrl+C takes the slot: tell the human a second press while it is armed quits.
	if !m.lastCtrlC.IsZero() {
		return m.th.statusBar.Render("press ctrl+c again to quit")
	}
	// A primed Esc takes it next: tell the human a second press while it is armed stops the run.
	if !m.lastEsc.IsZero() {
		return m.th.statusBar.Render(m.escStopHint(room))
	}
	// A fresh flash — a mouse-copy confirmation, or a child-message refusal raised inside a run
	// view (interject.go) — briefly takes the slot (flashClearMsg clears it).
	if m.flash != "" {
		return m.th.statusBar.Render(m.flash)
	}
	if g := m.contextGauge(); g != "" {
		return g
	}
	// Inside a run view whose run has not reported usage yet, esc goes one level up and never arms
	// the stop — the claimant takes it (runview.go) — so the slot says what the key actually does,
	// standing in the rung the stop hint stood in and wearing the breadcrumb's own wording, since
	// the two rows advertise one key — and, while the viewed run can still be stopped, the stop it has
	// instead (`esc back · ^x stop`, [Model.backHint]), in its short form where the slot cannot hold
	// it (fitBreadcrumbHint). It yields to stateErrored, whose occupant names the thing to dismiss; the view is still there
	// behind the error. It also yields wherever a pane owns esc (runViewOwnsEsc): there the double-tap
	// stop is still reachable and the row must keep saying so.
	if m.runViewOwnsEsc() && m.state != stateErrored {
		return m.th.statusBar.Render(fitBreadcrumbHint(m.th.measure, m.backHint(), room))
	}
	switch m.state {
	case stateRunning:
		return m.th.statusBar.Render("esc×2 cancel")
	case stateErrored:
		return m.th.statusBar.Render("enter dismiss")
	default:
		return ""
	}
}

// contextGauge renders the live token-usage gauge for the status line, and is the one place that
// decides WHOSE fill the chrome states: the run the human is looking at.
//
// At the top level that is the session's own agent: Used is the latest top-level UsageEvent's
// total-token count (foldStats), against [Model.topLevelWindow] — the watched run's window in a
// watch, the session's own otherwise. Until the first turn reports usage — or all session on a server
// that omits it — the gauge shows the engine's estimate of the next request instead, in the same
// format prefixed `~` (ctxEstimate, taken at each Turn start). A depth-0 ContextEstimateEvent puts
// the gauge on its `~` estimate even over a reading (isEstimateNewer, foldStats), until the next
// non-Maintenance reading measures the fill again. Neither estimate shows in stateErrored, where the
// slot keeps `enter dismiss` unless a reading stands. With neither a reading nor an estimate it
// renders nothing, the static window showing in the footer instead.
//
// Inside a run view (ADR 0063 D4, amended 2026-09-24) it is the viewed run's: its head's fill as
// [transcript.applyUsage] froze it, against the window that run actually filled (childWindow) —
// the top-level run's ([Model.topLevelWindow]) only when the reading named none. The top-level fill never shows there: a parent's
// gauge above a child's transcript is a number about someone else. A ContextEstimateEvent from the
// viewed run puts its gauge on that run's `~` estimate over its standing reading
// ([transcript.applyEstimate]), against the same limit, until its next counting reading clears it;
// as at the top level, the estimate never takes stateErrored's `enter dismiss`. Until the viewed run has
// reported usage — or when its head is gone ([Model.viewedChild]) — the gauge renders nothing, and
// the slot falls through to its hints ([Model.statusRight]), which inside a view say `esc back`.
// A stage level shows no gauge either: it lists runs and fills no window of its own
// ([Model.viewedChild] answers none there).
func (m Model) contextGauge() string {
	usage, ok := m.viewedFill()
	if !ok {
		return ""
	}
	return usage.view(m.th)
}

// viewedFill is the fill [Model.contextGauge] states, by the rules its comment gives, and false
// where the gauge states none: inside a view whose run has no head, or at a stage level. It is the
// one reading of whose fill the chrome shows, so the side panel's usage section ([Model.panelSection])
// can never disagree with the gauge.
func (m Model) viewedFill() (contextUsage, bool) {
	if !m.inRunView() {
		limit := m.topLevelWindow()
		if (m.ctxUsed == 0 || m.isEstimateNewer) && m.state != stateErrored {
			return contextUsage{Used: m.ctxEstimate, Limit: limit, Estimated: true}, true
		}
		return contextUsage{Used: m.ctxUsed, Limit: limit}, true
	}
	head, ok := m.viewedChild()
	if !ok {
		return contextUsage{}, false
	}
	limit := head.ctxLimit
	if limit == 0 {
		limit = m.topLevelWindow()
	}
	if head.ctxUsed > 0 && head.ctxEstimate > 0 && m.state != stateErrored {
		return contextUsage{Used: head.ctxEstimate, Limit: limit, Estimated: true}, true
	}
	return contextUsage{Used: head.ctxUsed, Limit: limit}, true
}

// topLevelWindow is the window the top-level fill is measured against, read by the gauge
// (contextGauge) and /usage's main row (usageRows) alike so the two never disagree, and handed to
// the Event fold ([Model.foldEvent]). It is the view's override where one is set — a read-only
// watch's, once a journal usage line or the journal's opening frame has named the watched run's
// window (viewBinding.window) — and otherwise, and as the watch's fallback, the session's own bound
// window.
func (m Model) topLevelWindow() int {
	if m.binding.window > 0 {
		return m.binding.window
	}
	return m.opts.ContextWindow
}

// topLevelModel is the model the top-level run is bound to, the yardstick a sub-agent row's model
// cell is measured against ([transcript.applyUsage]). It is the view's override where one is set —
// a read-only watch's, once a journal usage line, the journal's opening frame or the record has
// named the watched run's model (viewBinding.model) — and otherwise, and as the watch's fallback,
// the session's own bound model.
func (m Model) topLevelModel() string {
	if m.binding.model != "" {
		return m.binding.model
	}
	return m.opts.Model
}

// contextUsage is the live context-window gauge's data: tokens Used out of the window Limit, and
// whether Used is an estimate rather than a server reading (Estimated: the value is prefixed `~`).
// It is self-hiding — view paints nothing while Used or Limit is not known (0), so a gauge with
// neither a reading nor an estimate takes no room.
type contextUsage struct {
	Used      int
	Limit     int
	Estimated bool
}

// gaugeWidth is the status line's bar width in terminal cells, and the fewest cells the side panel
// draws its own bar in ([Model.panelBarRow]). Eighth-block glyphs give eight fill levels per cell,
// so the status line's bar resolves Used/Limit to 1/(gaugeWidth*8) of the window.
const gaugeWidth = 10

// gaugeEighths are the partial-cell glyphs for 1–7 eighths of a filled cell — the sub-cell
// granularity that makes the fill edge advance smoothly (llama-launcher's bar look).
var gaugeEighths = []rune{'▏', '▎', '▍', '▌', '▋', '▊', '▉'}

// view renders the gauge as "<used>/<limit> <pct>% <bar>" — "~<used>/…" for an estimate — or ""
// when usage is unknown. The
// gauge names the window it is measured against — the fill only means something beside the
// limit it fills — so the window is a fact this row states rather than one read off elsewhere.
// The numeric prefix is faint-on-black status text; the bar is a solid two-tone strip
// (renderGaugeBar) carrying its own per-cell backgrounds, so the whole string is pre-styled and
// must be concatenated raw by the caller (never re-wrapped in a background style).
//
// The percentage is clamped to 100 because the bar already is (renderGaugeBar): a conversation
// carried across a switch to a smaller window overfills its new limit, and a full bar labelled
// "137%" is a rendering bug, not a reading. The unclamped Used still shows beside it, so an
// over-window fill is visible as the token count rather than as an impossible percentage — and
// with the limit spelled out it reads as the plain contradiction it is: "137k/98k 100%".
func (c contextUsage) view(th theme) string {
	if c.Used <= 0 || c.Limit <= 0 {
		return ""
	}
	pct := sidepanel.ClampedPercent(c.Used, c.Limit)
	approx := ""
	if c.Estimated {
		approx = "~"
	}
	prefix := th.statusBar.Render(fmt.Sprintf("%s%s/%s %d%% ", approx, format.Tokens(c.Used), format.Tokens(c.Limit), pct))
	return prefix + renderGaugeBar(th, c.Used, c.Limit)
}

// renderGaugeBar paints used/limit as one continuous two-color strip in the llama-launcher
// style: the filled portion as full blocks in the gauge colour, an eighth-block partial cell
// for sub-cell granularity, then the empty remainder as a solid dark-gray track painted
// behind it — so the fill meets the track directly, with no terminal-default gap. Any nonzero
// fraction shows at least a one-eighth sliver; an over-limit Used clamps to a full bar.
// (Ported from llama-launcher internal/launcher/memformat.go writeBar.)
func renderGaugeBar(th theme, used, limit int) string {
	eighths := gaugeEighthsFilled(used, limit, gaugeWidth)
	return paintGaugeBar(th, eighths, gaugeWidth, gaugeSegment{gaugeCellsFilled(eighths), th.gaugeFill})
}

// renderPanelGaugeBar paints used/limit as the side panel's context bar, width cells wide: the
// status line's strip over the same `chrome` track, but its filled cells divided over shares in
// their order ([divideGaugeCells]), each in its share's ink. The full cells are ink alone, because
// the panel keeps the terminal's own background where the status line sits on `surface`
// (docs/layout/side-panel-layout.md).
func renderPanelGaugeBar(th theme, used, limit, width int, shares []panelFigure) string {
	eighths := gaugeEighthsFilled(used, limit, width)
	counts := make([]int, len(shares))
	for i, share := range shares {
		counts[i] = share.count
	}
	segments := make([]gaugeSegment, len(shares))
	for i, cells := range divideGaugeCells(gaugeCellsFilled(eighths), counts) {
		segments[i] = gaugeSegment{cells, shares[i].ink}
	}
	return paintGaugeBar(th, eighths, width, segments...)
}

// gaugeEighthsFilled is how many eighths of a cell used/limit fills of a bar width cells wide,
// rounded to the nearest: at least one for any use, and never more than the bar holds.
func gaugeEighthsFilled(used, limit, width int) int {
	eighths := min((used*width*8+limit/2)/limit, width*8)
	if used > 0 {
		eighths = max(eighths, 1)
	}
	return eighths
}

// gaugeCellsFilled is the cells eighths of a cell stand on, the partial end cell included.
func gaugeCellsFilled(eighths int) int {
	return (eighths + 7) / 8
}

// divideGaugeCells divides a bar's filled cells over counts in proportion to their own sum, by
// largest remainder, so the shares always add up to cells. Every count above zero gets at least one
// cell, taken from the share with the most; with fewer cells than such counts, the largest counts
// get one each. A tie goes to the earlier count, and with every count zero the last share takes all
// the cells. counts must not be empty.
func divideGaugeCells(cells int, counts []int) []int {
	shares := make([]int, len(counts))
	total, present := 0, 0
	for _, count := range counts {
		total += count
		if count > 0 {
			present++
		}
	}
	if total == 0 {
		shares[len(shares)-1] = cells
		return shares
	}
	if cells <= present {
		waiting := slices.Clone(counts)
		for range cells {
			largest := indexOfMax(waiting)
			shares[largest], waiting[largest] = 1, 0
		}
		return shares
	}

	remainders := make([]int, len(counts))
	left := cells
	for i, count := range counts {
		shares[i], remainders[i] = cells*count/total, cells*count%total
		left -= shares[i]
	}
	for range left {
		largest := indexOfMax(remainders)
		shares[largest]++
		remainders[largest] = 0
	}
	for i, count := range counts {
		if count > 0 && shares[i] == 0 {
			shares[indexOfMax(shares)]--
			shares[i] = 1
		}
	}
	return shares
}

// indexOfMax is the index of the first of values' largest. values must not be empty.
func indexOfMax(values []int) int {
	return slices.Index(values, slices.Max(values))
}

// gaugeSegment is one run of a gauge bar's filled cells: how many, and the style of its full ones.
type gaugeSegment struct {
	cells int
	style lipgloss.Style
}

// paintGaugeBar lays a fill of eighths out over width cells — full blocks, one eighth-block partial
// cell, blank track — for both gauges (renderGaugeBar, renderPanelGaugeBar). segments divide the
// filled cells from the left and add up to them ([gaugeCellsFilled]); the partial cell is the last
// one's: its ink is that segment's colour, its paper the track's.
func paintGaugeBar(th theme, eighths, width int, segments ...gaugeSegment) string {
	full, rem := eighths/8, eighths%8

	var b strings.Builder
	for _, segment := range segments {
		solid := min(segment.cells, full)
		full -= solid
		if solid > 0 {
			b.WriteString(segment.style.Render(strings.Repeat("█", solid)))
		}
		if solid < segment.cells {
			b.WriteString(segment.style.Background(th.chrome).Render(string(gaugeEighths[rem-1])))
		}
	}
	if empty := width - gaugeCellsFilled(eighths); empty > 0 {
		b.WriteString(th.gaugeTrack.Render(strings.Repeat(" ", empty)))
	}
	return b.String()
}

// nonEmpty returns the non-empty arguments in order — the footer's left segment skips an
// absent host, model, or context window rather than rendering a dangling separator.
func nonEmpty(parts ...string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ----------------------------------------------------------------------------
// The frame's row allocation (layout.md, "What 'height' means")
// ----------------------------------------------------------------------------

// transcriptReserve is the transcript's SOFT claim on the frame's rows: rows kept for the
// conversation wherever the window can spare them. It is the first thing spent — the transcript
// gives way before any other surface does — so an open pane's floor and the staged band are both
// taken out of it first.
const transcriptReserve = 3

// framePane identifies one boxed overlay in the frame's row allocation, and indexes its row of the
// pane table (paneSpecs, panes.go). The order of the constants is the order the panes GIVE WAY in,
// last first: on a window that cannot seat every open pane the dropdown loses its rows before the
// picker or the browser, and the modal approval or ask prompt — the one the run is blocked on —
// keeps its rows last of all.
//
// It is ALSO the order the transcript-side slot STACKS its panes in, top to bottom
// (stackTranscriptSlot): the pane that gives way first is drawn nearest the chrome, so the surface
// the human is acting in keeps its position when a passive pane opens under it. One order, stated
// here once — every rectangle in the slot is measured through the walk that stacks it (frameSpans),
// and there is no second list for it to disagree with. Each position is a decision:
//
// The /workflows view sits beside the picker, after it: both are modals the human is acting in and
// both open in either live state, so they keep their rows before any passive pane does; and it can
// share a frame with neither the picker nor the /settings pane below it, since each of the three owns
// ⏎ for as long as it is up.
//
// The /usage report sits at the transient end beside the dropdown, and above it: it is a pane
// nothing is being decided on — a question already answered, dismissed by the esc that is its only
// key — so it yields to every surface the human is acting IN, while the dropdown, which the next
// keystroke re-derives anyway, yields before it.
//
// The /inspect pane sits between the two, and yields before the report: both are passive reads, and
// what separates them is what a lost row costs. The report is a dozen rows of totals that stop
// being a report the moment they are cut, while the raw-protocol view is a window onto a ring that
// keeps its records whether or not the pane is drawn — reopened on a taller window, it says exactly
// what it would have said.
//
// The /thinking pane sits under it on exactly that reasoning: it too is a window onto a retained
// board (thinking.go) that keeps every record whether or not the pane is drawn, and it yields
// before the raw-protocol view because its rows are prose a reader returns to rather than the
// evidence of a call that has just gone wrong.
//
// The /advice pane sits under THAT, above only the dropdown, on the same reasoning again: a window
// onto a retained board (advicepane.go) that keeps every firing whether or not the pane is drawn,
// and a record of what the model was TOLD rather than of what it is thinking now — the reading a
// reader comes back to last.
//
// The /mcp report sits under THAT, above only the dropdown: a reading of the MCP fold, which keeps
// every server's state whether or not the pane is drawn, so a lost row costs nothing a reopen on a
// taller window does not give back — and a status a reader asks after rather than a stream they sit
// and watch.
type framePane int

const (
	panePrompt    framePane = iota // the approval or the ask prompt
	paneBrowser                    // the /sessions history browser
	panePicker                     // the /model | /server picker
	paneWorkflows                  // the /workflows view of the session's workflows
	paneSettings                   // the /settings configuration pane — the frame's one full-height pane
	paneUsage                      // the /usage token-accounting report
	paneInspector                  // the /inspect raw-protocol pane
	paneThinking                   // the /thinking plain-reasoning pane
	paneAdvice                     // the /advice pane of advise firings
	paneMCP                        // the /mcp report of MCP server state
	paneDropdown                   // the command / @file / skill autocomplete
	paneKinds                      // not a pane: the count, so a plan can hold one grant per kind
)

// framePaneSet is the set of boxed overlays open in one frame — the siblings an allocation has to
// divide the window between. One bit per framePane, so its width is a ceiling on how many panes the
// frame can declare; the guard below makes that ceiling a build error rather than a pane whose bit
// is silently shifted off the end and never seated.
type framePaneSet uint16

// A framePane past the set's width would compile and never be seated: the array length goes
// negative the day paneKinds outgrows the sixteen bits, so the build fails there instead.
var _ [16 - paneKinds]struct{}

// with returns the set including p.
func (s framePaneSet) with(p framePane) framePaneSet { return s | 1<<p }

// has reports whether p is in the set.
func (s framePaneSet) has(p framePane) bool { return s&(1<<p) != 0 }

// openPanes is the set of boxed overlays this Model has open: every framePane whose row of the pane
// table (paneSpecs, panes.go) says so. Each row's predicate is the same one its renderer returns ""
// on, so the allocation is divided between exactly the panes that will be drawn.
func (m Model) openPanes() framePaneSet {
	var s framePaneSet
	for p := framePane(0); p < paneKinds; p++ {
		if paneSpecs[p].open(m) {
			s = s.with(p)
		}
	}
	return s
}

// frameRowPlan is the ONE row allocation every surface stacked above the input box shares: the
// staged band and each open boxed overlay get their rows out of the same viewport, so the composed
// frame fits the terminal whatever COMBINATION is open. Sizing each surface against the whole
// viewport instead was right one surface at a time and wrong the moment two were open — a dropdown
// beside a staged queue composed a 16-row frame on a 12-row terminal, pushing the input box and the
// footer off the alternate screen.
type frameRowPlan struct {
	band  bandPlan
	panes [paneKinds]int // rows granted to each pane, its own chrome included; 0 = not drawn
}

// frameRowPlan divides the viewport's rows between the frame's surfaces, in the order they give
// way (layout.md): the transcript first, then the staged band, then the panes — and among the
// panes, the dropdown before the settings pane, the browser or the picker, and the modal prompt
// last. The one pane that claims more than an even share of the surplus is /settings, and it claims
// it from the TRANSCRIPT rather than from a sibling: while it is open the conversation keeps no
// reserve, which is the whole of the full-height rule (below). The input box
// and the footer are not in the division at all; layout() has already taken their rows out — and
// what it took for the box is itself capped when a modal prompt is up, which is the one place the
// box gives way and the last step of the same order (draftRowsCeiling).
//
// The order of the passes is the order of the guarantees. Every seated pane's irreducible chrome
// comes off first, so a pane the human is acting on is never squeezed out by a passive band; the
// band then takes what is left, up to what it wants, which is what makes it cost the TRANSCRIPT
// rather than the pane beside it; the transcript keeps its soft reserve out of the remainder; and
// only the surplus past all three grows the seated panes, split evenly when more than one is open.
//
// transcriptBudget is the laid-out budget and always will be: View composes the frame from a LOCAL
// copy of the viewport and never writes the shrink back ([Model.transcriptRows]). It is the frame's
// budget rather than the widget's height, so a window too short to pay for the viewport's one-row
// floor allocates ZERO rows here instead of handing a surface a row the frame has not got.
func (m Model) frameRowPlan(open framePaneSet) frameRowPlan {
	var plan frameRowPlan
	left := m.transcriptBudget()

	seated := 0
	for p := framePane(0); p < paneKinds; p++ {
		if !open.has(p) {
			continue
		}
		if left < popupChrome {
			break // no room for another honest pane: the rest of the order gives way entirely
		}
		plan.panes[p] = popupChrome
		left -= popupChrome
		seated++
	}

	plan.band = bandShape(m.stagedRowCount(), left, m.hasSkillHints())
	left -= plan.band.height()

	// The transcript's soft reserve is the one thing the FULL-HEIGHT pane changes: while /settings is
	// open the conversation keeps nothing at all, so every row past the pane floors and the band's
	// claim goes to the panes (layout.md, "One pane may claim the whole budget"). It is a reserve and
	// never a floor — the transcript is first in the give-way order and already goes to nothing on a
	// short window — so dropping it here shifts rows between two surfaces that were both giving way,
	// and leaves every pane floor, the band's shape and the frame's own chrome exactly where they are.
	reserve := transcriptReserve
	if open.has(paneSettings) {
		reserve = 0
	}

	if growth := max(0, left-reserve); growth > 0 && seated > 0 {
		share, extra := growth/seated, growth%seated
		for p := framePane(0); p < paneKinds; p++ {
			if plan.panes[p] == 0 {
				continue
			}
			plan.panes[p] += share
			if extra > 0 {
				plan.panes[p]++
				extra--
			}
		}
	}
	return plan
}

// popupBudget derives the screen-budget caps overlay p hands renderPopup so the bordered pane never
// pushes the input box off-screen (D2). rows is what the pane's whole row list demands and rowCap
// the overlay's own cap on how much of it it shows at once — both in the LINES that window paints
// (popupSpec.maxRows' own denomination), which is the row COUNT exactly while every row is one line
// and nothing is set off from anything: a spec that wraps its rows, gaps them or pads the block
// states its demand through popupRowBlockLines instead (approvalPrompt, askPrompt). Both are 0 for a
// pane with no rows on offer. maxRows caps the scrolled row window and maxBody the wrapped body
// block, both ≥ 0 and both in renderPopup's zero-means-none sense. seated is false when the frame's
// allocation left this pane no rows at all — a window too short to seat it beside its siblings —
// and the overlay renders nothing rather than a pane drawn past the terminal's last row.
//
// For the MODAL prompt that outcome is reachable only below thirteen rows (twelve under a one-row
// footer), where no pane is drawn at all: the prompt is last in the give-way order and the input
// box's draft rows now give way to it (draftRowsCeiling), so on every window a pane can be drawn in
// the decision the run is blocked on is on the frame. It is not "seated or silent" — a decision
// surface must never be invisible while its keys are live.
//
// The budget comes from the frame-wide allocation (frameRowPlan) rather than from the viewport
// directly, because the pane is never the only thing taking rows off the transcript: the staged
// band shares the same rows, and so does any other pane open beside it. p is added to the open set
// here rather than assumed to be in it, so a pane asking for its budget is always counted as one of
// the siblings — which is what lets a renderer be called for a pane the Model's own flags have not
// opened (the direct-call tests) and still be budgeted like the frame would budget it.
//
// Inside its grant the pane spends its chrome first — whatever frame the spec it is about to compose
// actually draws, which is the chrome parameter and not always the four rows of a titled, hinted
// pane — gives the ROWS priority (they are what the human acts on) and lets the body have what is
// left, overflowing into the explicit "… (+N more lines)" marker.
//
// floor is the ONE thing that comes off ahead of the rows, and it is the caller's for the same reason
// chrome is (popupFloor). Rows-first is right where the rows are the pane and the prose above them is
// a caption — every pane but one passes the zero floor and is budgeted exactly as it always was — and
// wrong where the prose is the thing being decided about: the ask prompt's four answers, the blanks
// between them and the pad around the block ask for nine lines of the ten an eighty-by-twenty-four
// window grants it, so rows-first left the question itself as a count on a terminal with room to
// spare. A body claim (popupBodyLineCount, capped by the pane's own taste) is taken off the top
// instead, bounded by what leaves the rows their anchor row, so the shrink ladder below is
// unchanged at the heights where it bites and the surplus above them goes to the question rather
// than to the breathing room around the answers. It is a claim on the grant and never a promise
// past it — it is spent out of avail like everything else, so both caps still floor at ZERO on a
// window that cannot pay for either, which is the paragraph further down and the whole reason a
// floor here is safe.
//
// chrome is what that frame costs the pane, and it is the CALLER's because only the caller knows the
// spec it is about to compose. All three constants are in use: popupChrome where the title takes a
// content row of its own and a hint row spells the keys below the list (the /sessions browser, the
// picker, the /settings pane, the autocomplete dropdown); popupTitleBorderChrome where no title row is drawn and the
// hint alone keeps one — its only caller is the ask prompt, which draws no title at ALL, its name
// having gone into the question itself (layout.md), so what titleInBorder buys there is a top
// border left plain by an empty title, carrying the question only at the heights that seat no line
// of it (popupRowStyle.titleFromBody); and popupBorderChrome where neither row is drawn — the approval
// prompt's tool name does ride its top border and its shortcut letters are written beside the
// options they take, so its two borders are its whole frame (approvalPrompt). Each spends the row
// it saved on the pane's own content rather than leaving it unclaimed. chrome is also what "seated"
// is measured against, so a pane is refused only on a grant its own chrome cannot fit in.
//
// BOTH caps floor at ZERO rather than at a comfortable minimum, and that is the point of them: a
// row floor of 6 on a window with 4 rows to give promised a pane the frame could not hold, and the
// surplus came off the bottom — the input box and the footer, off the alt screen. A body floor of
// 1 was the same mistake one row smaller: it made a body-bearing pane's irreducible height 5 where
// a boxed overlay's chrome is 4, so the ask and approval prompts overflowed the shortest window a
// pane fits in at all (12 rows — the fixed chrome below the transcript is 8) by exactly one row
// while the browser fitted. A budget that shrinks to nothing lets the TRANSCRIPT shrink to nothing
// instead, which is the outcome D2 asks for.
//
// WHICH nothing a pane reaches at the four-row floor follows from the chrome it spends, because the
// arithmetic below leaves the rows at most avail−1 lines and the body whatever that did not take. A
// popupChrome pane is down to BOTH zeros there: it still names itself in its title row and says how
// to act in its hint row, and everything it dropped — prose and rows alike — is counted onto that
// title (popupTitleLine). A popupTitleBorderChrome pane keeps one body line, so the ask prompt's
// question holds a row while an offering with no window left rides the border instead — and where the
// question is too long for that one row, the row goes to the marker and the question falls back onto
// the border beside it (popupRowStyle.titleFromBody), because a pane's identity may shrink to its lead
// but never to a count. A popupBorderChrome pane keeps two, one body line and one
// row, so the approval menu is in neither case: its count stays in its body and a decision stays on
// the screen. Shrinking costs the prose, and the rows outside the window, but never the fact that
// there are some.
func (m Model) popupBudget(p framePane, rows, rowCap, chrome int, floor popupFloor) (maxBody, maxRows int, seated bool) {
	granted := m.frameRowPlan(m.openPanes().with(p)).panes[p]
	if granted < chrome {
		return 0, 0, false
	}
	avail := granted - chrome
	// The body's claim comes off the top, between the two bounds that keep the arbitration honest at
	// both ends of the ladder: never less than the one line the body has always kept (which is what
	// makes the zero floor today's rule exactly), and never more than what leaves the rows the lines
	// their anchor row costs — so prose can take a roomy window's surplus without emptying a decision
	// surface on a short one. Past that the rows are first, as they always were.
	reserve := clampInt(floor.body, 1, max(1, avail-max(1, floor.rows)))
	maxRows = min(rows, rowCap, max(0, avail-reserve))
	maxBody = max(0, avail-maxRows)
	return maxBody, maxRows, true
}

// popupScrollbarOn is the answer every popup spec carries in popupSpec.scrollbar: the human's
// `ui.show-scrollbar` (Options.UI.ShowScrollbar, the value as the config spells it), read HERE
// rather than inside the popup module, which is not given a Model to read it from.
//
// One switch covers every bar — the transcript's, each pop-up's and the prompt box's
// ([Model.inputScrollbarShown]) — because it is one preference. The key is about whether apogee
// draws an indicator down a right-hand column at all — a reader who took the transcript's away did
// not ask to keep the same stroke beside a list or a draft — so a pane and the box ask the same
// question of the same field and get the same answer, and no surface has a switch of its own to
// fall out of step with.
//
// It says nothing about OVERFLOW: a spec that sets the flag and fits paints no bar and gives up no
// column (popupRowLines). What this decides is only whether the bar is available to the pane, and
// stamping it at every construction site is what makes "every overflowing popup" true by
// construction rather than by a list of panes someone has to remember to extend.
func (m Model) popupScrollbarOn() bool { return m.opts.UI.ShowScrollbar }
