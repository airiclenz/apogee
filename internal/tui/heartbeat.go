package tui

import (
	"fmt"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/notice"
)

// ----------------------------------------------------------------------------
// The upstream heartbeat (ADR 0024)
// ----------------------------------------------------------------------------

// heartbeatState is the Model's live view of the Upstream monitor: which tick chain is current,
// how many consecutive idle beats have failed, whether the footer currently says offline, whether
// any beat has ever landed, why the last one did not, what the server advertises, and what the
// last beat observed as served. It holds plain values and one slice of plain values, so it copies
// safely with the Model (ADR 0011).
//
// It is display and policy state only — no binding moves here. The engine's per-model bindings are
// re-resolved by the composition root through a separate seam, at a quiescent boundary.
type heartbeatState struct {
	// gen is the live tick chain's generation; a Msg carrying any other one is inert. 0 means no
	// chain (the monitor is unwired).
	gen int
	// inFlight reports that a beat of the live chain has been issued and has not landed yet. Every
	// site that issues one sets it (newModel for Init's first beat, the tick fold, [Model.armBeat])
	// and only that chain's own landing clears it — a retired chain's landing is inert, so it can
	// never clear the flag of the chain that replaced it. It is what keeps [Model.requestBeat]
	// single-flight: one beat of the live chain in flight, never two.
	inFlight bool
	// wanted reports that a beat was asked for ([Model.requestBeat]) while one was already in
	// flight. That beat's landing answers the request; if it failed, it may have been sent before
	// the server came back, so the landing issues one immediate follow-up instead of the usual tick.
	wanted bool
	// sendPending reports that a typed message was held — refused offline, or waiting on a server
	// still loading its model — and the check its ⏎ asked for ([Model.checkThenSend]) has not
	// answered it yet. It is its own flag rather than a
	// non-empty sendDraft, because a ⏎ on an empty box that sends held rows or images pends too.
	// The landing that answers the check resolves it ([Model.resolvePendingSend]): the message is
	// sent on recovery, held again while the server is still loading, or refused on failure. Only a
	// server move ([heartbeatState.leave]) drops it unresolved; a beat being armed or requested never
	// does.
	sendPending bool
	// sendDraft is the box's text at the ⏎ that pended the send: the send on recovery goes only while
	// the box still holds exactly this, so a draft edited while the check was out is never sent.
	sendDraft string
	// sendDue is the crossing's verdict on a pending send, recorded by [Model.foldBeat] when a beat
	// crosses back online with the box still holding sendDraft and spent by the landing's
	// [Model.resolvePendingSend] in the same fold.
	sendDue bool
	// failures counts consecutive failed IDLE beats since the last success — the offline debounce's
	// evidence. A landed beat resets it, and so does every server move ([heartbeatState.leave]); a
	// failure while an Exchange runs leaves it where it was.
	failures int
	// offline is what the footer says and what a submit is refused against.
	offline bool
	// loading reports that the last idle beat found the server up but still loading its model
	// (heartbeat.Loading). The footer says `loading` in offline's slot, a typed message is held
	// rather than refused, and the chain beats at heartbeat.OfflineInterval until the load ends. It
	// never counts toward the offline debounce, and it is never set beside offline: whichever of the
	// two the last idle beat found is the one that stands.
	loading bool
	// everOnline records that at least one beat has landed. Before that there is nothing to weigh a
	// failure against, so the first one is believed immediately.
	everOnline bool
	// switched records that this session has moved to another server (/server). Only a switch
	// ([heartbeatState.leave]) sets it and no move clears it — a session that has switched once is no longer a launch,
	// whatever it does afterwards — and its one job is to defeat the quiet first-contact seed: the
	// start-up box a launch's silence relies on is deep in the scrollback by then, and the human
	// asked for this move, so the new server's first bind is the answer to it.
	switched bool
	// reported records that a beat State has been published through [Options.ReportUpstream] since
	// this heartbeat state was made, and reportedState is that State. The flag is what says "nothing
	// published yet" — never reportedState's zero value, which is heartbeat.Absent — so the first
	// idle-folded beat of a launch, or of a server move (whose caller reports up and clears the flag
	// again, [Model.foldServerSwitch], [Model.followFallback]), always publishes, and a session nothing
	// has observed never reads as absent.
	reported      bool
	reportedState heartbeat.State
	// lastFailure is the most recent failure's words, quoted in the offline note and in the
	// refusal of a send. "" once a beat lands.
	lastFailure string
	// models is what the server last advertised — set by a landed beat, or by a followed fallback from
	// the beat it was found by ([Model.followFallback]) — the /model picker's rows, derived from it at
	// render time (picker.go) so a beat landing under an open overlay refreshes the offering in
	// place rather than leaving the human choosing from a list the server has moved on from.
	models []heartbeat.ModelSummary
	// observedModel and observedWindow are what the last beat that mattered reported. They are the
	// baseline a model/window change is measured against; the rebind orchestration owns them.
	observedModel  string
	observedWindow int
	// observedDialect is the effort wire dialect that same beat reported for the SERVER (ADR 0060).
	// It is not part of the change TEST beside it — a dial is a fact about the server, so it moves
	// when the model or the window does and never on its own — it is what a rebind driven with no
	// beat of its own is built from: a `/model` pick re-states the binding, and re-stating it with a
	// zero dialect would silently un-dial a session the heartbeat had already dialled.
	observedDialect domain.EffortDialect
	// effort is what the last landed beat — or, after a followed fallback, the beat the fallback was
	// found by ([Model.followFallback]) — reported about the ACTIVE model's thinking-effort dial
	// (ADR 0060): whether one exists at all, the wire dialect that reaches it on this server, the
	// level vocabulary the model named for itself and the level it defaults to. It is HOST state —
	// the command menu, the footer segment, the picker and the clear-on-switch are what read it,
	// while the only half that crosses into the engine travels on the rebind intent above. Read it
	// through [Model.effortSupport] rather than here. It is a plain struct holding plain values and
	// one slice of them, so it copies with the Model (ADR 0011); the zero value is "no dial", which
	// is also what a beat that could not read the server leaves in place.
	effort domain.EffortSupport
	// pendingRebind is a captured change waiting for the engine to be quiescent — set when a beat
	// lands while a worker owns the engine, while a launcher verb owns the server it talks to, or
	// while a /bg launch is reading the Agent off the loop — and when the session seat falls over to a
	// fallback server mid-Turn, whose profile settles here ([Model.followFallback]). It is applied by [Model.releaseEngine],
	// the one release transition finishWorker, foldActuationDone, foldBgStarted and
	// closeWorkflowPrompt each run, once none of those holds still stands. Latest-wins: a second
	// change inside the same window replaces the first, so only the newest reality is ever bound.
	// nil ⇒ nothing is deferred. A pointer into a value-copied Model is safe because it is only
	// ever replaced, never written through (the pendingSave posture, ADR 0011).
	pendingRebind *rebindIntent
	// lastRebindFailed is the model id whose rebind last failed. While it is set every landed beat
	// retries the rebind, even one identical to the last observation ([Model.observeBinding]), and
	// the refusal is noted once per distinct target instead of once every Interval. Only
	// [Model.applyRebind] sets it; "" once a rebind succeeds.
	lastRebindFailed string
	// firstContactLines are the binding notes of the session's first contact — or of the first
	// landing after a cold-start failure ([contactColdRecovery]) — that took a line of their own
	// rather than joining the start-up log ([destination]), in the order they were placed. Those
	// lines are display-only, so a transcript swap — a /sessions restore or a /fork — would drop them
	// while the binding they describe still stands; [Model.replaceFirstContactLines] puts them back.
	// Only [Model.noteBinding] appends. Neither liveness note is one of them: the footer's offline
	// marker carries that state. A later binding ([Model.applyRebind] for any other contact) and a
	// `/server` switch (which drops them, [heartbeatState.leave]) supersede them all; a refusal noted at any
	// other contact supersedes only the refusal line, which no longer names the target the binding
	// last failed on (a repeat refusal for the same target is not noted, so it keeps it). Only ever
	// replaced or appended to a clipped copy, so it copies with the Model (ADR 0011).
	firstContactLines []firstContactLine
}

// serverMove names a move of the session's server, each of which takes the heartbeat state through
// [heartbeatState.leave]: what it keeps of the server left is that method's decision alone.
type serverMove int

const (
	// moveSwitch is a `/server` switch or a profile Move ([Model.foldServerSwitch]): the session
	// leaves one server for another the human chose.
	moveSwitch serverMove = iota
	// moveFallback is a Server fallback of the session's own seat ([Model.followFallback]): the
	// engine rehomed mid-Turn and the display follows it.
	moveFallback
	// moveBind is a pre-bound session's first bind ([Model.foldServerBind]): there is no server
	// being left, only a check pended on none.
	moveBind
)

// leave is the one transition every server move takes the heartbeat state through: it returns a
// zero state plus each field move keeps of the state being left. Every move keeps gen — its caller
// arms the fresh chain that retires the old one ([Model.armBeat]) — and drops the send pended on
// the server left: the human's ⏎ asked about that server, so the message stays in the box for them
// to send again ([heartbeatState.sendPending]).
//
//   - moveSwitch keeps nothing else and sets switched: nothing has been observed of the new server,
//     so its offering empties and the offline debounce returns to its cold-start posture
//     ([Model.foldServerSwitch]).
//   - moveFallback keeps the beat in flight, everOnline (so the offline debounce goes on applying on
//     the fallback), switched, the deferred rebind and the first-contact lines. It drops what
//     describes the server left: its failures, failure words, offline and loading flags and wanted
//     request, its offering and effort tell, the State published about it, the observation baseline
//     and the failed-rebind mark. Its caller restates the offering, the effort tell, the baseline
//     and the published State from the fallback's own landing beat ([Model.followFallback]).
//   - moveBind keeps everything else: a pre-bound session has observed nothing to clear
//     ([Model.foldServerBind]).
//
// It is value-in, value-out, so the caller's copy of the Model is the only one it changes
// (ADR 0011); the side effects of a move — the report up, the restated box, the armed beat — stay
// with the caller.
func (hb heartbeatState) leave(move serverMove) heartbeatState {
	next := heartbeatState{gen: hb.gen}
	if move == moveSwitch {
		next.switched = true
		return next
	}
	next.inFlight, next.everOnline, next.switched = hb.inFlight, hb.everOnline, hb.switched
	next.pendingRebind, next.firstContactLines = hb.pendingRebind, hb.firstContactLines
	if move == moveFallback {
		return next
	}
	next.wanted = hb.wanted
	next.failures, next.offline, next.loading = hb.failures, hb.offline, hb.loading
	next.reported, next.reportedState = hb.reported, hb.reportedState
	next.lastFailure, next.models, next.effort = hb.lastFailure, hb.models, hb.effort
	next.observedModel, next.observedWindow = hb.observedModel, hb.observedWindow
	next.observedDialect = hb.observedDialect
	next.lastRebindFailed = hb.lastRebindFailed
	return next
}

// firstContactLine is one standing first-contact note: the kind it was raised as, which is what a
// later refusal supersedes it by, and the text placed.
type firstContactLine struct {
	kind NoticeKind
	text string
}

// rebindIntent is one captured binding change: the model the last beat observed the server to be
// serving, the window it reported for it, the effort wire dialect it reported for the server, and
// how the change came to be raised (its [contact]). It is what the deferred apply stashes and what the [ServerHost.Rebind] seam is called
// with — plain values, so the value-copied Model carries it safely. It is the OBSERVATION, not the
// binding: what the binary makes of it (a pinned window outranking the observed one) comes back in
// the [RebindResult].
type rebindIntent struct {
	model  string
	window int
	// dialect is the wire shape the beat reported this SERVER reads a thinking-effort intent in
	// (ADR 0060) — the one effort fact that crosses into the engine, carried here so a change
	// stashed for the quiescent boundary binds the dialect the observation actually saw rather than
	// one re-read from a later beat. The zero value is "no dial advertised", which keeps the
	// historical `chat_template_kwargs` shape and so reproduces the request bytes that predate the
	// dialect seam; it is a plain value, so the value-copied Model carries it exactly as the two
	// fields above.
	dialect domain.EffortDialect
	// effort is what the observation said about the dial of the model this intent binds INTO — the
	// beat's own EffortSupport, or the picked entry's for a `/model` pick, which has no beat of its
	// own. It is the set [effortExcluded] judges a live session override against, carried on the
	// intent rather than read off the Model so a pick judges against the model it is MOVING TO and
	// a change stashed for the quiescent boundary judges against the model it actually saw.
	//
	// An EMPTY set is not a refusal (binding, ADR 0060 D8): a `/props`-only server and a
	// `/v1/models` entry with no reasoning metadata both report one, and neither is evidence the
	// override is unavailable — the override stands, and the next landed beat judges it against
	// whatever that beat can read. Only a model that REPORTED a vocabulary can rule a level out.
	//
	// The dialect above is the engine's half of the same observation; this half never crosses into
	// the engine — the clear is host policy (ADR 0060 D9). It holds plain values and one slice of
	// them, so it copies with the Model exactly as [heartbeatState.effort] does (ADR 0011).
	effort domain.EffortSupport
	// contact is how this change came to be raised, an observation FACT captured before the fold
	// erases the evidence rather than presentation state. [contactFirst] is the session's
	// FIRST-CONTACT beat itself — no beat had ever landed and none had ever failed — and
	// [contactColdRecovery] the first beat to land after a cold start's failure, both set only by
	// [Model.foldBeat]; [contactSettle] is a fallback settle ([Model.followFallback]), which
	// re-binds the model the switch already announced. First contact and a settle make [rebindNote]
	// quiet about what the restated start-up box already shows; a cold recovery is worded in full,
	// since the box said "connecting" while the server was down. The first-contact beat's and the
	// cold recovery's notes record how the session started, so every one of them is display-only,
	// never saved to the session record — re-derived at the next launch ([destination]) — and only
	// first contact's routine ones join the start-up log while it is open; a settle's notes are news
	// about a move the session just made and are saved. An intent stashed in pendingRebind keeps
	// its contact when it is applied after the Exchange, so its notes land as they would have. The
	// zero value, [contactEvent], is every other door — a `/model` pick, the post-`/server` seed,
	// every beat after the session's first landing — whose change is news worded in full.
	contact contact
}

// offlineFailureThreshold is how many consecutive idle beat failures flip the footer offline once
// a beat has ever landed. One failure is not evidence of an absent server: discovery's own timeout
// can elapse on a server that is merely saturated, and a footer that flickers offline mid-session
// would be worse than useless. Two is the owner's debounce, and the window it buys is read off the
// constants rather than fixed: at best heartbeat.Interval + provider.DiscoveryTimeout after the
// server actually went away, at worst twice that interval plus that timeout (~90–150 s at today's
// values). The window widened with the probe budget, which is the price of not calling a saturated
// local server dead — this supersedes ADR 0024's "~15–25 s" debounce line. Before any beat has landed there is nothing to weigh against, so a cold start says so
// on the first failure, and a launcher verb's release starts the count one short, so the first idle
// failure after it says so too — see foldBeatFailure.
const offlineFailureThreshold = 2

// onlineNote and offlineNote word the two transitions, each recorded exactly once per crossing
// (the saveFailing fail-once posture): a heartbeat that noted every failed beat would fill the
// transcript with one line every heartbeat.OfflineInterval while a server is down.
const onlineNote = "server back online"

// isNotServing reports whether the footer says the server cannot take a request right now: offline,
// or up but still loading its model. It is the one question the crossing back to `Up`, the beat
// cadence and the send gate ask of the two states alike.
func (h heartbeatState) isNotServing() bool { return h.offline || h.loading }

// offlineNote words the offline crossing, naming why the server could not be read when the monitor
// has words for it.
func offlineNote(failure string) string {
	if failure == "" {
		return "server offline"
	}
	return "server offline — " + failure
}

// observesUpstream reports whether anything watches this session's server ([ServerActs.CanObserve]).
// It is the one question every heartbeat gate asks, and it is asked rather than beaten for, because
// an unobserved session is not an offline one — no tick chain is opened, no beat is folded, nothing
// is refused, and the footer keeps what launch gave it.
func (m Model) observesUpstream() bool { return m.serverActs().CanObserve }

// appliesRebinds reports whether an observed change can be acted on at all ([ServerActs.CanRebind]).
// False is the display-frozen heartbeat: the beats still land and still light the offline state, but
// nothing captures a change and nothing claims a binding moved.
func (m Model) appliesRebinds() bool { return m.serverActs().CanRebind }

// effortSupport reports what the last landed beat — or the beat a followed fallback was found by —
// saw of the bound model's thinking-effort dial (ADR 0060) — the one seam the host-side readers ask, so the menu, the footer, the picker and the
// clear-on-switch all answer from the same observation rather than reaching into the state
// themselves. Before any beat lands it is the zero value: no dial, which is the quiet answer.
func (m Model) effortSupport() domain.EffortSupport { return m.hb.effort }

// heartbeatLive reports whether gen belongs to the current tick chain of a WIRED monitor — the
// guard both heartbeat Msgs pass through. An unwired Model (gen 0) folds nothing, so a stray beat
// can never flip a TUI that monitors nothing into an offline state it can never leave.
func (m Model) heartbeatLive(gen int) bool {
	return m.observesUpstream() && gen == m.hb.gen
}

// beatCmd runs one observation off the Update loop and reports it as a beatMsg stamped with the
// CURRENT generation. It captures the program context, so a shutdown cancels a beat still in
// flight, and the seam itself by value — an interface header, no pointer into the value-copied
// Model (the saveCmd posture). It returns nil when the monitor is unwired, which is what makes
// Init's tea.Batch collapse to the focus Cmd alone.
//
// It CONTINUES a chain and never opens one: Init issues the session's first beat on the generation
// newModel armed, and the tick fold issues the next one of the chain that scheduled the tick.
// Anything else firing an immediate beat wants [Model.armBeat], which retires the running chain
// first — one live chain per session is the invariant, and this func alone cannot keep it — or
// [Model.requestBeat], which also waits for a beat already in flight. Its callers mark the beat
// in flight (heartbeatState.inFlight); this value receiver cannot.
//
// A PRE-BOUND session issues none either, for the plainer reason that there is nothing to observe:
// the holder behind the seam has no Monitor until the bind installs one (ADR 0036 decision 3), so a
// beat would report an unreachable server and paint the session offline against an endpoint nobody
// has named yet. The chain opens with the bind's own armBeat instead.
func (m Model) beatCmd() tea.Cmd {
	if !m.observesUpstream() || m.prebound() {
		return nil
	}
	observe, ctx, gen := m.opts.Server, m.parent, m.hb.gen
	return func() tea.Msg {
		return beatMsg{gen: gen, beat: observe.Beat(ctx)}
	}
}

// armBeat opens a FRESH tick chain and returns its first beat, fired now rather than one Interval
// from now. It is what every caller that fires an immediate beat outside the chain's own rhythm uses
// — a committed server switch, a completed profile load — because arming is what RETIRES the chain
// already running: a beat issued on the CURRENT generation leaves the running chain's pending tick
// live beside the new one, and two chains poll the server at twice the Interval while halving the
// offline debounce (doc.go's tick-chain invariant, the spinner's doubled frame rate one level
// across). [Model.beatCmd] stays the CONTINUATION — the tick fold re-issues the current chain's next
// observation with it and must not bump.
//
// It takes a pointer because the generation bump must land on the Model copy the caller returns —
// which is also why every caller arms in a statement of its own: in `return m, m.armBeat()` the
// order of the bump and the copy of m is unspecified ([spinnerAnim.arm], ADR 0011).
func (m *Model) armBeat() tea.Cmd {
	m.hb.gen++
	beat := m.beatCmd()
	m.hb.inFlight = beat != nil
	return beat
}

// requestBeat is the one way to ask for a beat NOW, outside the chain's own rhythm, without ever
// putting two beats of the live chain in flight. With none in flight it arms a fresh chain
// ([Model.armBeat] — the generation bump retires the pending tick, so the chain stays one chain).
// With one in flight it only marks the request wanted and issues nothing: that beat's landing
// answers it, plus one immediate follow-up when it failed ([Model.foldBeatMsg]). An unwired
// monitor issues nothing. The [Model.refreshGit] shape, one level across.
//
// It takes a pointer for the reason [Model.armBeat] does, so every caller requests in a statement
// of its own (ADR 0011).
func (m *Model) requestBeat() tea.Cmd {
	if !m.observesUpstream() {
		return nil
	}
	if m.hb.inFlight {
		m.hb.wanted = true
		return nil
	}
	return m.armBeat()
}

// beatTick schedules the next beat one [Model.beatInterval] after the beat that just landed. Timing
// the wait from the landing (rather than from a fixed clock) is what makes overlap impossible: the
// observation and its wait are strictly sequential, whatever the server's latency.
func (m Model) beatTick() tea.Cmd {
	gen := m.hb.gen
	return tea.Tick(m.beatInterval(), func(time.Time) tea.Msg { return heartbeatTickMsg{gen: gen} })
}

// beatInterval is the cadence the tick chain runs on: the host's [Options.BeatInterval] when it
// states one, whatever the offline state; otherwise heartbeat.OfflineInterval while the footer says
// offline or loading — so a server that comes back, or finishes its load, is noticed within
// seconds — and heartbeat.Interval while it says neither. It is read when a landed beat re-arms the chain, AFTER that beat is folded, so the beat
// that crosses offline already schedules the short wait and the one that crosses back online the
// long one.
func (m Model) beatInterval() time.Duration {
	if m.opts.BeatInterval > 0 {
		return m.opts.BeatInterval
	}
	if m.hb.isNotServing() {
		return heartbeat.OfflineInterval
	}
	return heartbeat.Interval
}

// foldBeatMsg folds one landed observation of the Upstream and re-arms the chain from HERE — one
// [Model.beatInterval] after the beat landed (heartbeat.Interval online, heartbeat.OfflineInterval
// offline), never on a fixed clock — so the next beat cannot overlap this one.
// A beat from a retired chain is inert, like a spinner tick.
func (m Model) foldBeatMsg(msg beatMsg) (tea.Model, tea.Cmd) {
	if !m.heartbeatLive(msg.gen) {
		return m, nil
	}
	// A live beat has folded, so the one a launcher verb's release owed the automatic openers is
	// paid: from here the heartbeat's own state says whether the server is there (blockedUpstream).
	// Live means sent after the release, because every release arms a fresh chain and a beat the
	// retired chain sent under the latch failed the guard above ([Model.armOwedBeat]).
	m.actuation.beatOwed = false
	// A beat that MOVED something — the offline state, a binding, the rows of an open picker — is
	// laid out by Update's tail ([Model.settle]): its notes move the transcript generation, and a
	// picker redrawn at a new height leaves the viewport widget's height stale, which the tail's
	// height check catches. A beat that changed nothing misses neither, so it repaints nothing.
	next := m.foldBeat(msg.beat)
	// The live chain's beat has landed, so none is in flight (the guard above kept a retired
	// chain's landing from getting here). A request made while it was in flight is answered by it —
	// unless it failed: it may have left before the server came back, so the request earns one
	// immediate follow-up beat in place of the tick, armed in a statement of its own
	// ([Model.armBeat]). That follow-up's own landing re-arms the chain normally.
	next.hb.inFlight = false
	if next.hb.wanted {
		next.hb.wanted = false
		if msg.beat.State != heartbeat.Up {
			beat := next.armBeat()
			return next, beat
		}
	}
	// A held message is answered by the first landing that owes it no follow-up: a failed
	// in-flight beat with a request outstanding went to its follow-up above, and the send waits for
	// that one.
	if next.hb.sendPending {
		return next.resolvePendingSend(msg.beat)
	}
	return next, next.beatTick()
}

// resolvePendingSend answers a held message ([Model.checkThenSend]) with the landing of the check it
// asked for, and re-arms the chain on its tick. A `Loading` landing answers nothing yet: the server
// is up and finishing its load, so the message stays held for the next beat. A failed check —
// absent, rejected or throttled — refuses the send with that beat's own words
// ([notice.ServerOffline]), whether or not the beat crossed the footer offline, and leaves the
// message in the box. A check
// that crossed back online with the box still holding the draft sends it as ⏎ would now — through
// [Model.sendAtIdle], so every gate a ⏎ meets (a refusing hold among them) still applies — but only
// where a ⏎ would reach a send at all: idle, not watching, not in a run view, no modal pane up.
// Anywhere else, or with the draft edited, the pending send is dropped and the box left untouched.
//
// The send does not carry the tick in its batch: a batch's goroutine waits on every member, so a
// tick batched there would park it for a whole beat interval beside the send. It carries a
// [beatRearmMsg] instead, which returns at once and whose fold arms the tick on its own.
func (m Model) resolvePendingSend(beat heartbeat.Beat) (tea.Model, tea.Cmd) {
	if beat.State == heartbeat.Loading {
		return m, m.beatTick()
	}
	due := m.hb.sendDue
	m.hb.sendPending, m.hb.sendDraft, m.hb.sendDue = false, "", false
	if beat.State != heartbeat.Up {
		m.transcript.addNote(notice.ServerOffline(m.opts.Endpoint, beat.Failure))
		return m, m.beatTick()
	}
	if !due || m.state != stateIdle || m.watch.isActive || m.inRunView() || m.modalPaneOpen() {
		return m, m.beatTick()
	}
	gen := m.hb.gen
	sent, send := m.sendAtIdle()
	return sent, tea.Batch(send, func() tea.Msg { return beatRearmMsg{gen: gen} })
}

// foldBeatRearm arms the tick a send on recovery deferred ([Model.resolvePendingSend]). It is the
// tick that landing would have armed, on the same chain: a chain retired meanwhile (a beat armed
// or requested since, a server move) is inert here, because the chain that replaced it re-arms
// from its own landing — so the live chain still has one tick and at most one beat in flight.
func (m Model) foldBeatRearm(msg beatRearmMsg) (tea.Model, tea.Cmd) {
	if !m.heartbeatLive(msg.gen) {
		return m, nil
	}
	return m, m.beatTick()
}

// checkThenSend is submit's answer to a typed message while the server is OFFLINE or LOADING: rather
// than only refusing, it checks the server now — one `checking <endpoint>…` note and an immediate
// beat ([Model.requestBeat], so a beat already in flight is waited for rather than stacked) — and
// pends the send on that check ([Model.resolvePendingSend]), which holds it for as long as the
// server is still loading. The message stays in the box meanwhile. A
// second ⏎ while the check is out adds no note and no beat.
func (m Model) checkThenSend(draft string) (tea.Model, tea.Cmd) {
	if m.hb.sendPending {
		return m, nil
	}
	m.hb.sendPending, m.hb.sendDraft = true, draft
	m.transcript.addNote(upstreamCheckNote(m.opts.Endpoint))
	beat := m.requestBeat()
	return m, beat
}

// foldBeat folds one landed observation into the heartbeat state. It reports nothing back: the
// repaint is Update's tail's, which lays out from what the fold moved ([Model.settle]). Three things
// the view shows can move: the offline state, the bindings themselves (through
// [Model.observeBinding]), and the row count of a picker that is OPEN over the offering this beat
// replaces — which changes how tall that pane is drawn, and so how many rows the transcript below
// it keeps ([Model.transcriptRows]).
//
// A beat that crosses back online AND rebinds says so once, not twice: "connected: <model>" is the
// stronger statement, and it already implies the server answered. The recovery note is for the
// ordinary case, where the server came back serving exactly what it served before and there is
// nothing else to report.
//
// FIRST CONTACT says nothing at all. When the session's very first beat lands clean — nothing has
// ever landed, nothing has ever failed — the binding it seeds is not news: the start-up box
// restated in place a few rows above already names the host, the model and the window, so a
// "connected:" line under it would only repeat what the human is looking at. That fact has to be
// read BEFORE the resets below erase it, which is why it is the fold's first statement; it then
// rides the intent all the way to [rebindNote], which owns the wording.
//
// A session that has SWITCHED servers has no such first contact left to be quiet about, even though
// the fresh heartbeat state looks exactly like a launch's. The box is no longer "a few rows above"
// but far up the scrollback, and the human explicitly asked for the move — so every post-switch
// seed announces itself (see heartbeatState.switched).
//
// The FIRST LANDING after a cold start's failure ([contactColdRecovery]) is not quiet — the box it
// restates said "connecting" while the server was down — but it is still how this launch started,
// re-derived at the next launch against a server that is down again, so its notes, the recovery
// note among them, are display-only (ADR 0022 addendum 0801). That too is read before the resets.
func (m Model) foldBeat(beat heartbeat.Beat) Model {
	at := m.landingContact()
	switch beat.State {
	case heartbeat.Up:
	case heartbeat.Loading:
		return m.foldBeatLoading(beat.Failure)
	default:
		return m.foldBeatFailure(beat.State, beat.Failure)
	}
	m.hb.failures = 0
	m.hb.everOnline = true
	m.hb.lastFailure = ""
	m.hb.models = beat.AvailableModels // the /model picker's rows are derived from it (picker.go)
	m.hb.effort = beat.EffortSupport   // what the menu, the footer and the picker read (effortSupport)
	// A shorter offering must not leave an open picker highlighting a row that no longer exists.
	m.picker.clampSelection(m.pickerCount())
	crossed := m.hb.isNotServing()
	m.hb.offline, m.hb.loading = false, false
	// The back-online crossing publishes even mid-actuation, where an Up beat still folds; so does
	// the first beat nothing was published before, and an Up beat after a published State the footer
	// let go of below the offline threshold (a loading server that then failed once).
	if crossed || !m.hb.reported || m.hb.reportedState != heartbeat.Up {
		m.reportUpstream(heartbeat.Up, "")
	}
	// A held message waits on this crossing. The fold only records whether the box
	// still holds what it held at ⏎; the send itself is the landing's ([Model.resolvePendingSend]),
	// since a fold that returns only a Model has nowhere to put the worker it launches.
	if crossed && m.hb.sendPending {
		m.hb.sendDue = m.input.Value() == m.hb.sendDraft
	}

	m, rebound := m.observeBinding(beat, at)
	if crossed && !rebound {
		m.note(kindOnline, at, onlineNote)
	}
	return m
}

// landingContact is the [contact] a beat landing now is raised by, read off the evidence the
// landing fold is about to erase: [contactFirst] when no beat has ever landed or failed,
// [contactColdRecovery] when none has landed yet one has failed, and [contactEvent] once a beat
// has landed or after a `/server` switch (heartbeatState.switched), whose seed is the answer to a
// move the human asked for.
func (m Model) landingContact() contact {
	switch {
	case m.hb.everOnline || m.hb.switched:
		return contactEvent
	case m.hb.failures == 0:
		return contactFirst
	default:
		return contactColdRecovery
	}
}

// reportUpstream publishes the beat State the footer's verdict stands on through
// [Options.ReportUpstream], with the monitor's words when it had any, and records it as the last one
// published (heartbeatState.reported). The sites that call it are the publish rule:
//
//   - the crossings — offline ([Model.foldBeatFailure]), loading ([Model.foldBeatLoading]), back up
//     ([Model.foldBeat], mid-actuation included) and the two server moves that reset the verdict, the
//     `/server` switch ([Model.foldServerSwitch]) and a followed fallback ([Model.followFallback]);
//   - an idle-folded beat whose State differs from the last one published while the footer stays
//     offline (Rejected → Absent, Absent → Rejected), so the latch never goes stale under a footer
//     that has not moved;
//   - the first idle-folded beat when nothing has been published yet, whatever its State.
//
// A failure the debounce absorbs while the footer says online publishes nothing: the footer has not
// moved, so neither does what a Firing is refused on. It is the ONE call every publish shares, so the
// publish and the tracker cannot drift apart at one site and not another; nil is nobody listening.
func (m *Model) reportUpstream(state heartbeat.State, failure string) {
	m.hb.reported, m.hb.reportedState = true, state
	if m.opts.ReportUpstream != nil {
		m.opts.ReportUpstream(state, failure)
	}
}

// observeBinding measures a landed beat against the last observation that mattered and, when the
// upstream has moved — or the last rebind failed — binds the new reality: now if the engine is
// quiescent, or stashed for the exchange-terminal boundary when a worker owns it. It reports whether
// the view changed.
//
// The comparison is against what was last OBSERVED, not against what is bound, and the observation
// is recorded the moment the intent is captured (before the seam even answers). That one choice is
// what keeps a `context-window:` pin quiet: the server keeps reporting its own window every
// heartbeat.Interval, the pin keeps outranking it, and the difference between the two is never
// mistaken for a fresh change — so the TUI needs no knowledge of the pin at all. A beat that reports
// no window (0) is not evidence the window changed, only that this beat could not name it.
//
// A failed rebind is the one exception to "only a change binds": while
// heartbeatState.lastRebindFailed is set, every beat asks the seam again, so a refusal that was
// transient (a model still loading, a prompt file being edited) heals on a later identical beat
// without the human doing anything. No
// backoff — the beat is already heartbeat.Interval apart and the seam reads local files — and no
// extra words: [Model.applyRebind] still notes the refusal once per distinct target. A retry whose
// beat names no window carries the last observed one, because a windowless beat names nothing and a
// successful retry must not bind — and announce — an unknown window.
//
// at is the contact its caller read off the pre-fold evidence ([Model.landingContact]); it is
// stamped into the intent rather than re-derived here, so the deferred path words and places itself
// exactly like the immediate one — by construction, whenever the change is finally applied.
func (m Model) observeBinding(beat heartbeat.Beat, at contact) (Model, bool) {
	if !m.appliesRebinds() {
		return m, false // a display-frozen heartbeat: nothing to apply a change through
	}
	modelMoved := beat.ActiveModel != m.hb.observedModel
	changed := modelMoved || (beat.ContextWindow > 0 && beat.ContextWindow != m.hb.observedWindow)
	if !changed && m.hb.lastRebindFailed == "" {
		return m, false
	}
	window := beat.ContextWindow
	if window == 0 && !modelMoved {
		window = m.hb.observedWindow // a retry on a windowless beat keeps the last window it knew
	}
	m.hb.observedModel, m.hb.observedWindow = beat.ActiveModel, window
	m.hb.observedDialect = beat.EffortSupport.Dialect
	intent := rebindIntent{
		model:  beat.ActiveModel,
		window: window,
		// The dialect the beat reported for this server, carried whole with the rest of the
		// observation. It is deliberately NOT part of the changed test above: the dial is a fact
		// about the server, so it moves when the model or the window does and never on its own.
		dialect: beat.EffortSupport.Dialect,
		// The whole tell the beat read for the model it is binding, so the clear below decides from
		// the observation that captured the change rather than from a later beat's state.
		effort:  beat.EffortSupport,
		contact: at,
	}
	if !m.engineHolds().canRebind() {
		// The engine is not the Update loop's to re-point right now, and Agent.Rebind is idle-only by
		// construction. Stash the intent for the boundary rather than refuse it — [Model.releaseEngine],
		// which finishWorker runs for a worker's Exchange, foldActuationDone for a launcher verb and
		// foldBgStarted for a /bg launch whose snapshot of the Agent is being taken off the loop, applies
		// it at the last of those releases — so the switch the human made upstream lands the moment the
		// engine is quiescent again (latest-wins, so a second change inside the same window simply
		// supersedes this one).
		//
		// The actuation half is the same claim [Model.foldBeatFailure] makes about a FAILED beat, made
		// about one that lands: a profile load's own completion may re-point the whole session
		// (foldActuationDone → ProfileLoadResult.Move), and a rebind driven into the engine beside that
		// move is exactly the unsynchronized pair the latch exists to prevent.
		m.hb.pendingRebind = &intent
		return m, false
	}
	return m.applyRebind(intent)
}

// applyRebind re-resolves the bindings for one captured change through the [ServerHost.Rebind] seam
// and folds the answer into the display: the model and window the binary actually BOUND, the start-up
// box restated in place, the note that says what moved, and any notices the resolution produced. It
// reports whether it wrote to the view.
//
// It is called only where the engine is quiescent — a beat landing at idle, or the exchange-terminal
// fold for a change captured mid-Exchange — because the seam drives Agent.Rebind, which refuses
// anything else (ADR 0024). The conversation is deliberately left alone: history survives a switch,
// and ctxUsed keeps its last measured fill (an over-window conversation renders clamped at 100%
// until the next usage event or a compaction re-measures it).
//
// A failure leaves every binding exactly where it was, sets heartbeatState.lastRebindFailed — this is
// the one place that sets it, for every caller — and says so ONCE per distinct target: the marker
// makes [Model.observeBinding] retry on every later beat, and a transcript repeating the same refusal
// at that rate would bury the conversation it is meant to annotate (the saveFailing fail-once
// posture). A refusal raised at any contact but the first also drops the first contact's standing
// refusal line ([heartbeatState.firstContactLines]), which it supersedes. The success that finally
// lands clears the marker and writes the ordinary note.
func (m Model) applyRebind(intent rebindIntent) (Model, bool) {
	if !m.appliesRebinds() {
		return m, false
	}
	rebind := m.opts.Server.Rebind
	oldModel, oldWindow := m.opts.Model, m.opts.ContextWindow

	result, err := rebind(intent.model, intent.window, intent.dialect)
	if err != nil {
		if m.hb.lastRebindFailed == intent.model {
			return m, false
		}
		m.hb.lastRebindFailed = intent.model
		if intent.contact != contactFirst {
			// This refusal names the target the binding fails on now; the first contact's refusal
			// names one it no longer is.
			m.hb.firstContactLines = slices.DeleteFunc(slices.Clone(m.hb.firstContactLines), isRefusalLine)
		}
		m.noteBinding(kindRebindFailed, intent.contact, rebindFailNote(oldModel, intent.model, err))
		return m, true
	}

	m.hb.lastRebindFailed = ""
	if intent.contact != contactFirst {
		// The first contact's standing lines describe the binding this one replaces.
		m.hb.firstContactLines = nil
	}
	m.opts.Model, m.opts.ContextWindow = result.Model, result.ContextWindow
	// The box's facts were frozen when it was seeded, so a late seed would otherwise leave a
	// "connecting" box at the top of the scrollback until the next /clear.
	m.restateBox()
	quiet := intent.contact == contactFirst || intent.contact == contactSettle
	if note := rebindNote(oldModel, oldWindow, m.opts.Model, m.opts.ContextWindow, quiet); note != "" {
		m.noteBinding(kindRebindChange, intent.contact, note)
	}
	for _, notice := range result.Notices {
		m.noteBinding(notice.Kind, intent.contact, notice.Text)
	}
	if m.opts.ContextWindow == 0 {
		m.noteBinding(kindWindowUnknown, intent.contact, unknownWindowNote)
	}
	// The session effort override the newly bound model rules out, dropped rather than left to fail
	// the next turn (ADR 0060 D8). It is decided HERE because this is the one seam every model switch
	// funnels through — a beat-observed change and a `/model` pick alike — and from the two facts the
	// host already holds: the override, read back off the engine, and the level set the OBSERVATION
	// carried for the model being bound (rebindIntent.effort) — the beat's for a beat-driven change,
	// the picked entry's for a `/model` pick. Judging against the intent rather than against the
	// Model's own last-beat state is what keeps a pick honest: the state still describes the model
	// being LEFT, whose vocabulary says nothing about the one being moved to. The engine never learns
	// that set; the clear is host policy, exactly as the menu gate, the footer segment and the picker
	// rows are (ADR 0060 D9).
	if override, profile := m.eng.ThinkingEffort(); effortExcluded(intent.effort, override) {
		m.eng.SetEffortOverride("")
		m.noteBinding(kindEffortCleared, intent.contact, effortClearedNote(override, profile, m.opts.Model, intent.effort.Default))
	}
	// A model whose reasoning cannot be turned off is a host-side fact (ADR 0060 D9), so the human
	// learns it the way the excluded-override clear above already tells them: a note at the bind,
	// after the clear so a switch that does both reads clear-then-consequence. Guarded on Supported
	// as well as Mandatory because EffortSupport documents every field below Supported as meaningless
	// when it is false — a beat that reports Mandatory with no dial is reporting nothing.
	if intent.effort.Supported && intent.effort.Mandatory {
		m.noteBinding(kindMandatoryEffort, intent.contact, mandatoryEffortNote(m.opts.Model))
	}
	return m, true
}

// noteBinding places one note a binding raised at contact c ([Model.note]) and, when the session's
// first contact or the first landing after a cold-start failure raised it and it took a line of its
// own rather than joining the start-up log ([destination]), keeps it as one of the binding's standing lines
// ([heartbeatState.firstContactLines]) for a transcript swap to re-place. The stash lives here, on
// the binding's own path, rather than in [Model.note]: a session boundary places its notes through
// note too, and must write only the session view a watch parks
// (TestSessionViewHoldsEveryFieldTheBoundariesReset).
func (m *Model) noteBinding(kind NoticeKind, c contact, text string) {
	startsTheSession := c == contactFirst || c == contactColdRecovery
	if startsTheSession && destination(kindRow(kind), c, m.chrome.isLogOpen) != destLog {
		m.hb.firstContactLines = append(slices.Clip(m.hb.firstContactLines), firstContactLine{kind: kind, text: text})
	}
	m.note(kind, c, text)
}

// isRefusalLine reports whether a standing first-contact line is a refused rebind's note.
func isRefusalLine(line firstContactLine) bool { return line.kind == kindRebindFailed }

// effortExcluded reports whether a live session effort override is one the bound model has ruled
// out — the only case a switch clears it in. It answers true only where the model REPORTED a
// vocabulary and the override is not in it: an absent override has nothing to clear, and an empty
// set is a `/props` sighting, which proves the dial exists and names no levels at all — absence of
// evidence is not evidence the level is refused, and the enriched turn error stays that case's
// backstop (ADR 0060 D8).
//
// The comparison is against the SERVER's own spelling, taken as it stands the way the picker takes
// its rows (effortLevels): a level this build has no constant for is still the level that server
// asked to be called by.
func effortExcluded(support domain.EffortSupport, override domain.ThinkingEffort) bool {
	if override == "" || len(support.Efforts) == 0 {
		return false
	}
	return !slices.Contains(support.Efforts, string(override))
}

// effortClearedNote words a dropped override: the level that went, the model that does not offer it,
// and where the dial stands now. A plain fact in the shape of the other rebind notes beside it
// (rebindNote), with no verdict: the human asked for the level and for the switch, not for the
// collision between them.
//
// The tail names the level the next request will ACTUALLY carry, resolved through the footer's own
// ladder (footerEffortLabel with no override, since this note is written the instant the override
// goes): the profile's `thinking.effort:` when the bound profile states one, else the level the
// server reported as this model's default, else "auto" for the dial nothing has named a level for.
// It shares that one function with the footer painted a row below, so the note and the footer cannot
// tell the human two different things about the same dial — the old wording said "back to auto"
// unconditionally and was simply wrong wherever a profile level sat underneath.
//
// The model is rendered through displayModel like every id the chrome shows, so this note and the
// footer beside it can never name the same model two different ways. The level is quoted because it
// is a vocabulary word rather than one of apogee's own; neither half is escape-stripped here, since
// the note goes through the start-up chrome ([Model.note]), whose every destination strips at the
// transcript's seam for every producer.
func effortClearedNote(override, profile domain.ThinkingEffort, model, reportedDefault string) string {
	// The dial is supported by construction: only a model that reported a vocabulary can rule a
	// level out, so the label's "is there a segment at all" answer is never in doubt here.
	fallback, _ := footerEffortLabel("", profile, reportedDefault, true)
	return fmt.Sprintf("effort override %q is not offered by %s — cleared; back to %s",
		override, displayModel(model), fallback)
}

// mandatoryEffortNote words the one thing a human can act on about a model that cannot switch its
// reasoning off: the engine's internal calls — the compaction fold and the title call — bound their
// replies with an output cap (ADR 0046), and a thinking pass they cannot decline spends part of it.
// A plain fact in the shape of the rebind notes beside it, with no verdict and no remedy: the level
// vocabulary and the caps stay host-side facts the human already sees elsewhere.
//
// The model is rendered through displayModel like every id the chrome shows, so this note, the
// cleared-override note above it and the footer below cannot name the same model three ways. It is
// not escape-stripped here: every destination the start-up chrome places it in ([Model.note])
// strips at the seam for every producer.
func mandatoryEffortNote(model string) string {
	return displayModel(model) + " always reasons — compaction and titles spend part of their output cap on it"
}

// applyPendingRebind binds a change that was captured while the engine was not the Update loop's to
// re-point — a worker owned it, a launcher verb owned the server it talks to, or a /bg launch was
// reading it off the loop. It is reached only through [Model.releaseEngine], once the last of those
// holds is released: each terminal fold IS the boundary Agent.Rebind demands — the same one
// SettleExchange and the idle save already use — and the Msg travelling through the Bubble Tea
// channel is what establishes the happens-before in both directions, which is why the engine's
// per-model bindings need no lock (ADR 0024). A no-op when nothing was deferred.
func (m *Model) applyPendingRebind() {
	intent := m.hb.pendingRebind
	if intent == nil {
		return
	}
	m.hb.pendingRebind = nil
	// What applyRebind wrote — a note, the restated start-up box — moved the transcript's
	// generation, and the repaint tail of the Update this runs inside answers it ([Model.settle]).
	next, _ := m.applyRebind(*intent)
	*m = next
}

// unknownWindowNote is the honesty line for a binding whose context window nobody could name. The
// wording is notice.WindowUnknown's, because the unattended Drivers say the same sentence about the
// same silence (cmd/apogee/wire_firing.go) and announced text gets one spelling; what stays here is
// this Driver's own half of it. It rides the rebind rather than the start-up sequence because the
// window is known — or not — only once a beat has landed: printed at launch it would fire on every
// cold start and be wrong a second later.
const unknownWindowNote = notice.WindowUnknown

// rebindNote words what a successful rebind actually moved, in the three shapes it can take: the
// late seed that binds the session's first model (the async cold start — same code path, different
// words), a model change, and a window-only change. It returns "" whenever nothing the human is not
// already shown moved, which is three cases. The pinned window: the server switched to a
// differently-sized window, the pin outranked it, and the binding the human can see is unchanged —
// a note there would describe a change that did not happen. And the quiet first-contact seed
// (quietSeed): the session's very first beat landed clean, so the start-up box restated in place is
// already saying host, model and window a few rows up, and "connected:" would only say it again.
// A seed that follows a failed beat, one where a model finally appeared on a server that was up but
// serving nothing, or one that lands on a server the human just SWITCHED to (heartbeatState.switched
// — the box is far up the scrollback by then and the move was asked for), is genuine news and keeps
// its line. The window clause is carried only when the BOUND window moved, so a pin never narrates
// the change it suppressed. And the quiet first-contact window: a launch with its model named but
// its window unknown learns the window on that same first clean beat, and the restated box already
// shows it — "context window changed: unknown → 1M" would describe a change nobody made. A window
// that was KNOWN and moves, or one learned after a failed beat, keeps its line.
//
// Both ids are rendered the way the footer and the start-up box render them (displayModel), so the
// note and the chrome beside it can never name the same model two different ways. Neither is
// escape-stripped here: the new id is whatever the server advertised, so it is untrusted, but every
// destination the start-up chrome places it in ([Model.note]) strips at the seam for every producer.
func rebindNote(oldModel string, oldWindow int, newModel string, newWindow int, quietSeed bool) string {
	switch {
	case oldModel == "":
		if quietSeed {
			return ""
		}
		note := "connected: " + displayModel(newModel)
		if newWindow > 0 {
			note += ", context " + format.Tokens(newWindow)
		}
		return note
	case oldModel != newModel:
		note := "model changed: " + displayModel(oldModel) + " → " + displayModel(newModel)
		if newWindow != oldWindow {
			note += ", context " + windowWord(oldWindow) + " → " + windowWord(newWindow)
		}
		return note
	case newWindow != oldWindow:
		if quietSeed && oldWindow <= 0 {
			return "" // the restated box already names the window the first clean beat learned
		}
		return "context window changed: " + windowWord(oldWindow) + " → " + windowWord(newWindow)
	}
	return ""
}

// rebindFailNote words a refused rebind. The bindings did not move, so the note's job is to say
// what the server is serving, that apogee is NOT following it, and why — a session silently talking
// to a model the server no longer loads is the failure this whole feature exists to prevent. The
// late seed says it differently because there is no old binding to still be on.
func rebindFailNote(oldModel, target string, err error) string {
	if oldModel == "" {
		return "could not bind " + displayModel(target) + ": " + err.Error() + " — no model is bound yet"
	}
	return "model change detected (" + displayModel(oldModel) + " → " + displayModel(target) +
		") but rebind failed: " + err.Error() + " — still bound to " + displayModel(oldModel)
}

// windowWord renders a context window inside a change clause, naming an unknown one in words rather
// than as the empty string [format.Tokens] yields — "context  → 16k" reads as a rendering bug, which
// is the very thing the gauge's clamp was fixed for.
func windowWord(n int) string {
	if n <= 0 {
		return "unknown"
	}
	return format.Tokens(n)
}

// foldServerSwitch folds a COMMITTED server switch (`/server`, picker.go) into the display. It is
// reached only after [ServerHost.Switch] has returned successfully, so the engine is already
// pointed at the new endpoint and nothing here can fail: every statement below describes a world
// that is already true. from is the label the footer used for the server being left, captured by
// the caller before the Options move.
//
// The heartbeat state is replaced WHOLESALE rather than patched ([heartbeatState.leave]'s switch
// move), and that is what makes the switch
// need no unwinding. The fresh generation retires the old chain, so every beat and tick still in
// flight against the old server lands inert ([Model.heartbeatLive]). The offering empties with the
// server that advertised it. The offline debounce returns to its cold-start posture, which is the
// honest one here — nothing has been observed of this server yet, so its first failed beat is
// believed at once rather than debounced against evidence gathered about a different machine. The
// one fact carried across is switched, which keeps the seed that follows from being read as a
// launch (see [Model.foldBeat]).
//
// The model is UNBOUND, deliberately: the switch guesses nothing about what the new server serves
// (ADR 0024), so the footer says "connecting…", [Model.blockedUpstream] refuses a send, and the
// first beat binds through the ordinary rebind path — one code path with the cold start. ctxUsed
// survives, exactly as it survives a model rebind. The returned Cmd is that first beat, fired NOW
// rather than one Interval from now: the human just acted and should not watch "connecting…" for
// a whole beat interval.
func (m Model) foldServerSwitch(from string, result ServerSwitchResult, record choiceRecord) (tea.Model, tea.Cmd) {
	m.opts.Endpoint = result.Endpoint
	m.opts.HostAlias = result.HostAlias
	m.opts.ContextWindow = result.ContextWindow
	m.opts.Model = ""
	m.hb = m.hb.leave(moveSwitch)
	// The reset is a crossing too: whatever the footer said about the server being LEFT says
	// nothing about the one being joined, so a listener holding an offline verdict is told to
	// drop it before the first beat of the new chain has landed. The tracker the publish sets is
	// cleared again: nothing has been observed of THIS server, so its first idle-folded beat
	// publishes whatever it finds.
	m.reportUpstream(heartbeat.Up, "")
	m.hb.reported = false
	// The box's facts were frozen when it was seeded; restate it so the top of the scrollback names
	// the server this session is now on rather than the one it launched against (applyRebind's own
	// reason, one level up).
	m.restateBox()
	m.note(kindServerSwitch, contactEvent, serverSwitchNote(from, m.opts, record.saved))
	if w, ok := record.warn(); ok {
		m.note(kindChoiceUnrecorded, contactEvent, w)
	}
	// The fresh generation IS the retirement of the old chain, so the first beat is armed rather than
	// merely issued — in a statement of its own, per [Model.armBeat].
	beat := m.armBeat()
	return m, beat
}

// followFallback folds a Server fallback of the session's OWN seat (ADR 0105) into the live session:
// the engine already rehomed onto the fallback mid-Turn and bound its model, and this has the host
// follow it ([ServerHost.FollowFallback]) and the display adopt what the host answers. It is the live
// eventMsg path's alone — a watcher shows the note foldEvent wrote and moves nothing — and it is
// reached for the session seat whichever agent on it hit the fault; a Sub-agents seat's switch moves
// no part of the session.
//
// Unlike [Model.foldServerSwitch] the model is NOT unbound: the engine bound the fallback's model in
// the same step it moved, so the Options adopt it with the window the engine was handed, and the
// observation baseline becomes what the fallback's own beat reported — the next beat off the
// fallback is then no change, and no second "model changed" note follows the fallback note. Nothing
// is recorded either: the human chose no server, so the `server:` key keeps the one they did, and
// a `/server` back to it is a move rather than "already on". A fresh tick chain is armed, so a beat
// still in flight against the server left lands inert ([Model.heartbeatLive]).
//
// The display takes the fallback's own state the way a landed beat would set it: the `/model` picker
// lists what the fallback advertised and the footer and `/effort` read its effort tell, both from the
// beat it was found by; the left server's failures, failure words and offline and loading flags are
// gone, and the server is reported up as the `/server` reset reports it, so a latched absent verdict
// about the server left refuses no `/schedule` Firing on the fallback. everOnline is kept, so a
// single failure on the fallback is debounced rather than believed at once.
//
// What the engine's mid-Turn rehome could NOT do is settle the fallback's profile: the roster swap
// refuses mid-Exchange, and the effort clear and the profile and hint notices are this host's own
// (ADR 0060 D8/D9). So the same rebind a `/server` move ends in is run for the fallback at the
// Turn's end boundary — stashed as the pending rebind, which REPLACES any change stashed before the
// switch (that one described the server the seat left), and applied by [Model.releaseEngine] once
// the engine is quiescent; applied at once where nothing holds it, as a background workflow's
// switch under an idle session finds it. The intent carries the window the fallback's beat
// OBSERVED, never the bound one: the binary records the rebind's window as the server's own
// observation, and a pin recorded there would bind the pin after a later `/settings` clear. The
// model is already the bound one, so the rebind writes no second model-change note.
//
// A host with nothing to follow says why in one note and the display stays where it was.
func (m Model) followFallback(e domain.UpstreamSwitchedEvent) (Model, tea.Cmd) {
	if m.opts.Server == nil {
		return m, nil
	}
	result, err := m.opts.Server.FollowFallback(e.ToServer)
	if err != nil {
		m.note(kindFallbackUnfollowed, contactEvent, "server fallback: the display could not follow "+e.ToServer+": "+err.Error())
		return m, nil
	}
	m.opts.Endpoint = result.Endpoint
	m.opts.HostAlias = result.HostAlias
	m.opts.Model = result.Model
	m.opts.ContextWindow = result.ContextWindow
	// The fallback is a server move: what the state keeps of the server left is [heartbeatState.leave]'s
	// to say, and what it drops of that server is restated from the fallback's own landing beat — the
	// observation baseline, the offering the /model picker lists and the effort tell the footer and
	// /effort read.
	m.hb = m.hb.leave(moveFallback)
	m.hb.observedModel, m.hb.observedWindow = result.Model, result.ObservedWindow
	m.hb.observedDialect = result.ObservedDialect
	m.hb.models, m.hb.effort = result.ObservedModels, result.ObservedEffort
	// A shorter offering must not leave an open picker highlighting a row that no longer exists.
	m.picker.clampSelection(m.pickerCount())
	// The fallback answered the beat it was found by, so the move is reported up, as the `/server`
	// reset is ([Model.foldServerSwitch]): a listener holding an absent verdict about the server left
	// drops it. The tracker is cleared again, so the fallback's first idle-folded beat publishes
	// whatever it finds.
	m.reportUpstream(heartbeat.Up, "")
	m.hb.reported = false
	// The box's facts were frozen when it was seeded; restate it so the top of the scrollback names
	// the server this session is now on ([Model.foldServerSwitch]'s reason).
	m.restateBox()
	settle := rebindIntent{
		model:   result.Model,
		window:  result.ObservedWindow,
		dialect: result.ObservedDialect,
		effort:  result.ObservedEffort,
		contact: contactSettle,
	}
	if m.engineHolds().canRebind() {
		m, _ = m.applyRebind(settle)
	} else {
		m.hb.pendingRebind = &settle
	}
	if !m.observesUpstream() {
		return m, nil
	}
	// The fresh generation IS the retirement of the chain that observed the server left, so the next
	// beat is armed — in a statement of its own, per [Model.armBeat].
	beat := m.armBeat()
	return m, beat
}

// serverSwitchNote words a committed switch: the server left, by the label the footer called it, and
// the one now on the wire — its alias with the endpoint spelled out beside it, because the alias is
// the human's own word for a URL and the switch is exactly the moment to show which URL it stands
// for. An aliasless server would name the endpoint twice, so it says it once. A switch that was also
// recorded says so at the end of the same line (savedClause, prebound.go).
func serverSwitchNote(from string, to Options, saved bool) string {
	note := "switching server: " + from + " → " + hostDisplay(to)
	if hostDisplay(to) != to.Endpoint {
		note += " (" + to.Endpoint + ")"
	}
	return note + savedClause(saved)
}

// foldBeatFailure folds a beat that could not read the server. Four rules, in order:
//
//   - While an Exchange is in flight the failure is IGNORED — counter, state and words untouched.
//     A streaming reply is stronger evidence that the server is there than a timed-out /v1/models
//     on a single-slot server busy serving that very stream.
//   - While an ACTUATION is in flight it is ignored for the mirror-image reason (ADR 0029 D5): the
//     server is EXPECTED to be down mid-restart, so a beat that cannot read it is evidence of
//     nothing. A beat that LANDS in that shadow is folded normally — a server answering mid-load is
//     harmless news — though the BINDING it observes is stashed for the completion fold rather than
//     driven into an engine the completion may be about to re-point (observeBinding).
//   - Before any beat has ever landed, one failure is enough: a cold start against a server that
//     is not running should say so at once rather than after a debounce it has no evidence for.
//     The first idle failure after a launcher verb's release is believed at once too, because the
//     release primed the count one short ([Model.primeOfflineCrossing]): the verb may have stopped
//     the server, and the human who ran it is owed no second chance for it.
//   - Otherwise the crossing waits for offlineFailureThreshold consecutive idle failures.
//
// The crossing is noted exactly once — and published, with the beat's State, through
// [Options.ReportUpstream] — every further failed beat is silent until a success crosses back
// (foldBeat), save that one whose State differs from the last published is published too (the
// footer still says offline, but a 401 server that went away is now absent). A cold start's
// crossing — before any beat has landed, and not on a server `/server` moved to — is part of how
// the session started ([contactFirst]): re-derived at every launch against a server that is down,
// so it is display-only and never stashed for a transcript swap (the footer's offline marker
// carries the state there). Every later crossing is news about the session and is saved.
func (m Model) foldBeatFailure(state heartbeat.State, failure string) Model {
	if !m.engineHolds().beatMayCount() {
		return m
	}
	// The server that was loading no longer says so; whether it now reads offline is the debounce's
	// call below, with the count the loading beats left untouched.
	m.hb.loading = false
	m.hb.failures++
	m.hb.lastFailure = failure
	if m.hb.offline {
		if m.hb.reportedState != state {
			m.reportUpstream(state, failure)
		}
		return m
	}
	if m.hb.everOnline && m.hb.failures < offlineFailureThreshold {
		return m
	}
	m.hb.offline = true
	at := contactEvent
	if !m.hb.everOnline && !m.hb.switched {
		at = contactFirst
	}
	m.note(kindOffline, at, offlineNote(failure))
	m.reportUpstream(state, failure)
	return m
}

// foldBeatLoading folds a beat the server answered with its "still loading the model" reply. The
// server is up, so the beat is no failure: the offline debounce's count is left where it was, and a
// footer that said offline stops saying so. While an Exchange or an actuation is in flight it is
// ignored, exactly as a failure is ([Model.foldBeatFailure]), so nothing moves under work that holds
// the engine. The crossing into loading — from online or from offline — is noted once, with the kind
// the offline crossing uses, and published as Loading with the beat's words — a server that
// answered, which no Firing is refused on as absent. Every further loading beat is silent until
// another state crosses out.
func (m Model) foldBeatLoading(failure string) Model {
	if !m.engineHolds().beatMayCount() || m.hb.loading {
		return m
	}
	m.hb.offline, m.hb.loading = false, true
	at := contactEvent
	if !m.hb.everOnline && !m.hb.switched {
		at = contactFirst
	}
	m.note(kindOffline, at, notice.ServerLoading(m.opts.Endpoint))
	m.reportUpstream(heartbeat.Loading, failure)
	return m
}

// blockedUpstream reports whether there is nothing to send to right now: the heartbeat says the
// server is offline or still loading its model, or no model is bound yet because the first beat has not landed (the async
// cold start). It gates the three paths a HUMAN opens an Exchange with — a message, /continue, and
// /compact — so a send fails loudly at the boundary instead of silently against a dead endpoint.
// Everything else stays live: scrollback, /clear, /sessions, /version, /confine, Shift+Tab.
//
// The interjection auto-flush (flushAfterCompletion, ADR 0025) is a FOURTH path that opens an
// Exchange. Its first try does NOT consult this: it runs inside a natural completion's own fold,
// and foldBeat ignores a failed beat while an Exchange is in flight, so the offline state cannot
// have moved since the Exchange that just completed was itself allowed to start. That is an
// invariant, not a coincidence — if the offline crossing ever becomes able to land mid-Exchange,
// the flush needs this guard too. Its RETRY is gated (flushAfterFold, adr-0029-amend-1123): a
// flush a refusing hold turned away goes at a later fold, by which time a launcher verb may have
// stopped the server, so the retry waits for a beat after the latch's release and then for this to
// say there is something to send to. A background workflow's WAKE is a fifth opener and asks this
// at every try (wakeIfIdle), waiting silently while it holds.
//
// With the monitor unwired it is always false: nothing observes the server, so the TUI has no
// standing to refuse anything (and every pre-heartbeat test keeps its behaviour).
func (m Model) blockedUpstream() bool {
	return m.observesUpstream() && (m.hb.isNotServing() || m.opts.Model == "")
}

// upstreamBlockNote words the refusal blockedUpstream produced: offline names the endpoint and,
// when the monitor has them, the failure's own words; loading names the endpoint and the load, never
// "still connecting" — the server has answered; the pre-bind case says the truth instead — the
// server has not answered YET, which on a cold start is a matter of seconds.
//
// The offline sentence is SHARED with every unattended Firing, which is refused on the same
// finding (cmd/apogee/wire_firing.go's raise, off Beat.State.Answered — headless and the daemon
// hand it a probe, a `/schedule` Firing the beat State THIS fold published through
// [Options.ReportUpstream]).
// All of them READ it from one composer, notice.ServerOffline — the guard, the endpoint and
// failure sources and the delivery still differ per Driver, only the wording is shared — so the
// wording is edited there and nowhere else. Each Driver keeps its own test spelling the sentence
// out, which is what catches a drift the composer cannot.
func (m Model) upstreamBlockNote() string {
	if m.prebound() {
		// The blocked-upstream ladder reads a session with no server as one whose first beat has not
		// landed, and would name an endpoint that does not exist. There is no server AT ALL here, so
		// the pre-bound state's own words are the honest answer (prebound.go). This is the note the
		// two Exchange-opening verbs earn; a typed message is answered one step earlier, by the ask
		// itself (submit → preboundRefusal).
		return preboundNotice(m.opts.Prebound)
	}
	switch {
	case m.hb.loading:
		return "cannot send — server loading its model (" + m.opts.Endpoint + ")"
	case !m.hb.offline:
		return "cannot send — still connecting to " + m.opts.Endpoint
	}
	return notice.ServerOffline(m.opts.Endpoint, m.hb.lastFailure)
}

// upstreamCheckNote words the check a typed message refused offline starts ([Model.checkThenSend]):
// the server it is about to read again, by the endpoint the refusal that may follow names too.
func upstreamCheckNote(endpoint string) string {
	return "checking " + endpoint + "…"
}

// foldRoutingNotice folds one change of the Sub-agent server's routing state into the transcript
// as a single ephemeral note.
//
// It is the composition root's second heartbeat reporting that delegations changed destination
// (ADR 0045 §4). Like a schedule Event it is a record and not a gate — one note, no state
// transition, no engine call — because routing is a fact about the OTHER server and this session's
// conversation carries on regardless.
//
// The note is EPHEMERAL, like the "context: …" line: the routing state is re-derived from live
// beats every time a session starts or resumes, so a stored "routing to grunt" is a claim about a
// server nobody has beaten since — and five resumes would keep five of them. Its kind,
// [kindRouting], is a loud workspace note, which the start-up chrome keeps on its own ephemeral
// line ([destination]).
func (m Model) foldRoutingNotice(msg routingNoticeMsg) (tea.Model, tea.Cmd) {
	m.note(kindRouting, contactEvent, msg.note)
	return m, nil
}
