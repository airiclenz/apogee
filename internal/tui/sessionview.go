package tui

import (
	"slices"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/sidepanel"
)

// sessionView is the session view the Model renders, whole: the event-derived half the fold
// writes as Events arrive — the transcript, the /thinking and /advice boards, the status line's
// gauge and clocks, the session's token accounting and the models that answered, its background
// workflows, the per-run activity board and the lifecycle state — and beside it the rest of what a
// session boundary resets and a watch must keep apart: the open run views and the scroll and
// keyboard pointers over the paint, the flash note, the suggestion band's spent set, the session's
// naming and its cached engine boundary — the session-owned state no session boundary resets: the
// quiet clock, the Inspector's attempt ring and the queued input (held interjections and idle-only
// commands, which survive a boundary by ADR 0025) — and the binding that says whose session it is
// ([viewBinding]), which no session boundary resets either.
//
// It is the unit a watch swaps: watch mode parks the owner's sessionView whole (watchState.parked,
// watch.go) and paints the watched run's in its place, and every swap goes through one method
// ([Model.swapSessionView]). A field seatSession or resumeLoaded writes belongs here, and
// TestSessionViewHoldsEveryFieldTheBoundariesReset fails until it is (or until the guard's
// allow-list says why it stays on the Model). The Model embeds it anonymously, so every
// m.transcript, m.state and m.ctxUsed site reads as it did before the fields gained this owner.
//
// It holds plain values only — reference headers, small structs and no strings.Builder — so it
// rides the value-copied Model safely (ADR 0011); the one pointer to mutable state, panel, is
// copy-on-write, so no copy ever writes through it.
type sessionView struct {
	// transcript is the conversation as the view holds it: the entries, their run blocks and the
	// display preferences a reset keeps (transcript.go).
	transcript transcript

	// chrome is the session's start-up chrome (startupchrome.go): whether its start-up log still
	// takes routine notes, and the router every launch-side note is placed through ([Model.note]).
	// Its zero value is closed, so a fresh view — a watch's (clearWatchView) — starts with no log to
	// join; only a session boundary opens it (seatSession, construction).
	chrome startupChrome

	// thinking is the session's thinking as the view RETAINS it — one bounded, escape-stripped
	// record per agent per Turn of the chunks domain.ReasoningEvent reveals, completed records
	// newest last beside the in-flight one for each run currently thinking (thinking.go). It is
	// what the /thinking pane reads and composes its rows out of; the pane keeps nothing of its
	// own. What the status line says about reasoning it still says from the ARRIVAL of the event
	// (acts, below), never from these bytes.
	thinking thinkingBoard

	// advice is the /advice pane's board (advicepane.go): every advise firing the session's agents
	// handed their model — a user `advise:` entry's fenced text, the context-fill notice's rung — as
	// the fold recorded them off domain.ReactionFiredEvent, oldest first, bounded to the newest
	// maxAdviceRecords. It sits BESIDE the transcript like the Model's wire ring: a firing is not a
	// conversation entry and disturbs no entry pairing, and it is rebuilt rather than appended into,
	// so it rides safely in the value-copied Model (ADR 0011).
	advice []adviceRecord

	// liveStats is what the status line reports about the conversation the session is holding right
	// now: the context gauge's fill and its estimate, the generation clock, and the last completion's
	// throughput. It is EMBEDDED anonymously (the promptEditor posture), so m.ctxUsed, m.genStart and
	// m.tokPerSec read exactly as they always did while the four of them gain one owner — and with it the one
	// reset every session boundary spells out by hand (liveStats.reset).
	liveStats

	// usage is the MAIN agent's cumulative token accounting for the session — the latest reading
	// its Depth-0 UsageEvents carried (domain.Usage, read by usageReading), including the maintenance events the
	// gauge above skips. It is persisted with the session record and restored on reopen, so a
	// resumed session reports what it has already spent. A sub-agent's totals live on its own run
	// head instead (transcript.applyUsage), which is where the per-agent grouping already is.
	usage domain.Usage

	// usageBase is the accounting the session record carried when this session was (re)opened: the
	// main agent's stored totals on either resume door — a --resume start or a /sessions restore, both
	// a record's seat — and the zero value on a fresh launch or after /clear (seatSession). It exists because the ENGINE's
	// cumulative reading restarts at zero on every session boundary — a fresh Agent on --resume,
	// RestoreSession's reset on a browser restore, ClearContext's on /clear — so the
	// usage fold adds that reading ON TOP of this base instead of letting it replace what the record
	// carried in (foldStats). Without it a resumed session's spend collapses to whatever the first
	// post-resume reading says. The offset is the renderer's own because it is the Driver that seeds
	// a view from a record: the engine never sees one.
	usageBase domain.Usage

	// delegateUsage is the delegate half of a RESUMED record's accounting (session.Meta), and only
	// ever a fallback: a live run head's own reading replaces it the moment one reports, so the two
	// are never added together (delegateUsageTotal). It exists for the record whose scrollback did
	// not come back — a legacy or undecodable blob replays no run blocks — where the sum the record
	// stored is the only thing left that knows a delegate spent anything at all.
	delegateUsage domain.Usage

	// delegateSpend memoises the transcript's delegate spend by its generation (delegateSpendMemo,
	// usage.go), so the footer reads it without a walk per frame. It lives here, beside the
	// transcript it sums, so a swapped view carries its own memo and never inherits another's.
	delegateSpend delegateSpendMemo

	// servedModels is every distinct model id the upstream has answered with in this session, in
	// the order first seen — the ServedModel each UsageEvent carries, at EVERY depth (a routed
	// delegation's own model, ADR 0045, is one the session was answered by), folded as a set
	// (foldStats). It is a record fact the renderer keeps because it is the one that sees the
	// readings: it is seeded from a resumed record (ResumedSession.ServedModels, resumeLoaded),
	// saved with every snapshot beside the tallies (savePayload), painted by /usage as `served:`,
	// and zeroed with the tallies on /clear (seatSession). Nil until a reply names a model.
	servedModels []string

	// sessionCurrency is the resumed record's own currency label (ADR 0093, amendment 2026-10-04):
	// the label its priced amount was written in, which outlives a `currency:` changed since. It is
	// an OVERRIDE only — "" reads the configured label live ([Model.currency]) — seated by either
	// resume door from the record's Meta (seatSession), escape-stripped there because it is disk
	// input, and dropped on /clear (seatSession).
	// While it names a label other than the configured one, every later reading counts its calls
	// as unpriced ([Model.countedUsage]): their cost was reckoned in the configured currency, and
	// adding it to an amount in another would misstate both.
	sessionCurrency string

	// workflows is the session's background workflows as their events fold (workflow.go, ADR 0089):
	// each live one's name and item tally, and the runs it spawned. Its events go there and to the
	// Inspector only — never the transcript, the activity board or the stall clock — which is what
	// keeps the conversation's own view, and a stop key, off work that runs beside it.
	workflows backgroundWorkflows

	// panel is the side panel's folded state (ADR 0110; internal/sidepanel): every Event the panel
	// reads, folded by the same foldEvent the transcript is, so live and watch mode paint one
	// panel from one path. It is nil until the first Event the panel reads, and COPY-ON-WRITE:
	// [Model.foldSidePanel] folds into a clone and replaces the pointer, never writes through it, so a
	// discarded Model copy's fold leaves the kept one's panel as it was (ADR 0011). Both session
	// boundaries drop it — /clear and an in-TUI restore, both through seatSession — and a
	// watch starts its own at nil (clearWatchView).
	panel *sidepanel.State

	// panelLingerUntil is the sub-agents section's linger deadline the side panel last armed a
	// repaint for ([Model.armPanelLinger]), zero while none is armed, and panelLingerGen numbers
	// those arms: a panelLingerMsg from an arm since replaced is dropped. They live beside panel
	// because they answer its clock, and a watch parks them with it, so the owner's tick finds the
	// owner's generation.
	panelLingerUntil time.Time
	panelLingerGen   int

	// panelDisk is the changed-files section's re-check of the disk ([Model.recheckPanelDisk]): the
	// listed paths the last landed check found gone, which the section hides
	// ([Model.changedFileRows]), and the single-flight that numbers the checks. It lives beside panel
	// because it answers panel's rows: both session boundaries drop it with panel, and a watch parks
	// it with the owner's view, so the owner's reply finds the owner's generation.
	panelDisk panelDiskCheck

	// mcpServers is the process's MCP server state (ADR 0111 decisions 9 and 10; sidepanel.MCPServers),
	// folded from every domain.MCPServerEvent the view hears — live, from a watched journal, and from
	// the startup seed ([Model.seedMCP]) — by foldEvent. It belongs to the PROCESS, not the conversation: a
	// server stays connected across /clear and an in-TUI restore, so neither boundary
	// (seatSession, resumeLoaded) writes it. It lives here rather than on the Model because a
	// watch swaps it with the rest of the view: the watched process's own fold, built from its
	// journal's mcp_server lines, is painted in its place and the owner's is parked untouched. A
	// plain value whose fold replaces its slice whole, so ADR 0011's copy rule holds.
	mcpServers sidepanel.MCPServers

	// acts is the live activity board the status line renders while a worker runs — thinking,
	// responding, a named tool, retrying, compacting, stopping (activity.go) — one slot per RUN
	// rather than one for the session, keyed by the run identity (runActivities). It is derived
	// from the Event stream (foldActivity) plus the transitions no Event announces, and it is
	// deliberately NOT a uiState: the lifecycle machine (state, below) is untouched by it (ADR 0011).
	//
	// One slot per run is what a fan-out needs: concurrent delegates (ADR 0039) used to overwrite
	// one another in a single slot, so the row jittered between whichever child spoke last. The
	// board keeps each run's phrase and clock apart, and runningPhrase composes the ONE sentence
	// the row has room for out of them. A map, like the Model's spentSkills, and safe on the same terms
	// (runActivities).
	acts runActivities

	// state is the lifecycle: the machine the keys route on (uiState). A watch parks it with the
	// rest of the view, so the owner's run state stands aside while the watched run's is painted.
	state uiState

	// viewStack is the run views that are open, outermost first, and empty at the top level: which
	// delegation — or which workflow stage, at a stage level — the transcript is painted rooted at,
	// and where the level below each one was parked (runview.go, ADR 0063). The paint's own root
	// lives on the transcript; this is the WALK — what esc and the breadcrumb go back to, and how a
	// nested delegation is unwound one level at a time.
	// A plain slice of plain values, so ADR 0011's copy rule needs no exception.
	viewStack []runView

	// detached says the human scrolled off the tail: refreshViewport holds the scroll position
	// where they put it instead of following new content, until a re-arm event (submit, /clear,
	// /continue, a flushed interjection, a resumed session) clears it. The zero value is
	// attached — a fresh Model follows the tail with no construction help. A plain bool by
	// ADR 0011: the Model is copied by value on every Update.
	detached bool

	// flash is a transient status-line note (e.g. "copied 12 chars") shown after a mouse copy or a
	// refused child message (interject.go) and cleared by flashClearMsg after flashDuration (the
	// Model's flashGen numbers it).
	flash string

	// cursor is navigation mode's KEYBOARD pointer over the paint's click targets (the Model's
	// lineTargets, blockcursor.go) and the side panel's stops: whether the walk is on, which region it
	// stands in, the content line its transcript place is on and the panel stop it remembers. Plain
	// fields by ADR 0011, and a content line rather than a screen row so the
	// highlight travels with the text it names through a scroll or a stream — refreshViewport keeps
	// it standing on a real click surface (blockCursor.clamp) exactly as it keeps that map honest.
	cursor blockCursor

	// spentSkills is the suggestion band's dedup set (suggestband.go; the band's live state is the
	// Model's skillHints): a skill named in the band at the moment a message went out is spent and
	// is never suggested again, so the band cannot nag about the same skill for the whole session.
	// It is filled at send (submit and the staged-interjection path) and emptied at every boundary
	// the conversation itself resets on — /clear and /new (commandrun.go) and an in-TUI /sessions
	// restore (resumeLoaded, sessions.go). A nil map reads as empty, so the zero-value Model needs
	// no construction step. A map is a plain reference header, safe in the value-copied Model
	// (ADR 0011).
	spentSkills map[string]bool

	// Session naming (autotitle.go; ADR 0022 addendum). autoTitleFired latches the one
	// cosmetic naming call a Session record gets — set when it fires, and set UP FRONT on a resumed
	// record, which already has a name. titleTouched records that a human named this session (the
	// browser's `r`, either form of /rename), which drops a late-landing automatic title (never
	// clobber). pendingTitle is the title stash: a title that resolved before the first Save minted
	// an id to rename, held with who asked for it and applied at that save's completion. Its rules —
	// what may be stashed, restashed, flushed or dropped — are the value's own (titleStash), and
	// every site that changes it asks for one of its verbs rather than writing the fields.
	// sessionName is the same machinery's DISPLAY side: the name this session is currently known
	// by, and the one the frame renders. It is what the human last saw decided rather than what the
	// store holds — a rename that never reaches disk leaves the frame naming the session the human
	// named — and "" means "not named yet", which the seam that renders it answers for itself. It
	// carries untrusted text (a model's reply, a resumed record's Meta), so that seam sanitizes;
	// nothing else reads it.
	// Four plain values, safe in the value-copied Model (ADR 0011); seatSession's zero seed resets
	// all of them, so the session /clear opens names itself afresh.
	autoTitleFired bool
	titleTouched   bool
	pendingTitle   titleStash
	sessionName    string

	// boundary is the most recent engine snapshot the Model saw taken at a QUIESCENT boundary —
	// a completed Turn's turnSnapshotMsg, the idle capture each worker launch takes
	// (cacheBoundaryAtIdle), or a restored record's own payload — and it is the engine half a
	// progress save pairs with the LIVE transcript while a Turn is still open (progressSave,
	// sessionsave.go). hasBoundary is its presence flag, because a zero domain.Session is itself a
	// legal envelope and so cannot say whether one was ever cached. cacheBoundary is the only site
	// that fills the pair; seatSession is the only one that empties it.
	//
	// A domain.Session is plain values (a version and an opaque blob), so it rides the
	// value-copied Model like the usage readings above (ADR 0011).
	boundary    domain.Session
	hasBoundary bool

	// lastEvent is when the ENGINE was last heard from: any Event, at any depth, of any variant —
	// including a ReasoningEvent, since a reasoning stream is life and the stall the guard was built
	// for (2026-08-14) had NO events at all — plus a move to an activity kind the guard watches, the
	// launch of a worker whose request is away but unanswered (moveActivity, isQuietWatched). It is
	// the quiet clock the stall guard reads: once the gap to now crosses [Options.UI].StallAfter the
	// status line qualifies the running phrase with a bare `quiet` in front of the activity's own
	// clock — "thinking · quiet · 02:59s" (runningPhrase, activity.quiet) — and the silence's own
	// length is shown nowhere. Nothing on a timer touches it: a heartbeat or a spinner frame proves
	// the TUI is alive, not the engine. It is stamped on the session's clock ([Model.sessionNow]), so
	// a watched run's is the folded line's own time; and it is the view's, so an owner Event folded
	// mid-watch (foldForOwner) restamps the parked view's clock and never the watched run's. A plain
	// time.Time (ADR 0011).
	lastEvent time.Time

	// attempts is the Inspector's second bounded ring: the most recent maxAttemptRecords upstream
	// HTTP attempts as the fold recorded them (foldAttempt), each with the run (depth, callID and run
	// id) that made the call and the request id its retries share. Unlike the Model's wire ring it
	// fills whether or not `ui.inspector` is on — the engine emits every attempt's measurement
	// (ADR 0085) — and it is the view's, so a watched run's journal attempts fill the watch's ring
	// and the owner's own land in the parked one. Rebuilt rather than appended into, on the same
	// value-copy terms (ADR 0011).
	attempts []attemptRecord

	// pendingInterjections is the interjection queue's display copy and its queue of record — a plain
	// slice, safe in the copied Model. The other copy is the running Exchange's mailbox
	// (worker.box), held BY POINTER on the Model because it carries a mutex (doc.go's no-copy
	// invariant): created fresh per Exchange, handed to that Exchange's worker, and cleared at the
	// terminal fold. Rows are appended here and pushed to the box together; the worker's
	// interjectedMsg then removes by id exactly the rows that were COMMITTED, so a row that did not
	// land stays queued rather than vanishing. What is left when the Exchange ends is ruled on there:
	// a natural completion flushes it into a new Exchange, a stop or a fault holds it for the next ⏎
	// (flushAfterCompletion / noteHeldQueue). Rows are session-ephemeral: sessions record what was
	// committed (ADR 0022), never what is still waiting to be sent. Their ids are minted by the
	// Model's interjectSeq.
	//
	// A held queue deliberately SURVIVES a session boundary (ADR 0025): seatSession and resumeLoaded
	// never write it, since staged rows are outgoing input the human has not unwritten. A watch
	// parks it with the rest of the view, so the watched view's band shows no row of the parked
	// session and backspace on an empty box pops none, and esc brings it back.
	pendingInterjections []queuedInterjection

	// deferredCommands is the queue of idle-only /commands typed while a worker worked (ADR 0025,
	// amended 2026-09-14): a plain slice, appended copy-on-write exactly as pendingInterjections is,
	// and the host's alone — the engine learns nothing of a queued command (ADR 0031). Rows drain
	// FIFO through the ordinary command path at the next idle (runDeferredCommands), before any held
	// message is sent, so a queued /clear clears before a queued message lands. Like the staged rows
	// above they are session-ephemeral — a quit drops them unrun — survive a session boundary, and
	// are parked by a watch.
	deferredCommands []parsedInput

	// binding says whose session the view shows ([viewBinding]): the own session's, seated once
	// at construction, or a watched one's, seated whole when the watch starts.
	binding viewBinding
}

// viewBinding is the group of facts that say whose session a [sessionView] shows, read in place by
// the chrome, the Event fold and the git status chain with no test of the watch. seatSession and
// resumeLoaded never write it: the own session's is seated once at construction (newModel) and
// survives /clear and a restore, since the workspace is fixed at launch; a watch seats its own whole
// at entry ([Model.startWatch]), moves only its model and window override as the journal names them,
// its git slot as a status read lands and its clock as a journal batch folds, and carries it over
// every repaint of that watch ([Model.clearWatchView]). Plain values only, so it
// rides the value-copied Model (ADR 0011).
type viewBinding struct {
	// workspace is the session's workspace root: the host's Options.Workspace for the own session,
	// the watched session's (watchSource.workspace) in a watch; "" when unknown, and then the git
	// status chain reads nothing ([Model.gitRoot]).
	workspace string
	// workdir is the footer's spelling of workspace ([workdirDisplay], escape-stripped), resolved
	// once as the binding is seated rather than per repaint, since it reads the home directory off
	// the environment; "" means there is nothing to name and the footer drops the segment.
	workdir string
	// model and window are the bound model and context window as an OVERRIDE, the sessionCurrency
	// posture: "" and 0 for the own session, whose binding is the engine's own in Options (written by
	// the rebind paths, never here), and set only by a watch, for the watched run. Each comes from the
	// last depth-0, non-maintenance usage line that named one ([Model.foldWatchedEvent]), else the
	// journal's opening frame (its model and context_window), else, for the model, the record's
	// Meta.Model as the opening frame read it ([Model.paintWatchStart]); a frame naming neither leaves
	// both as they stand. [Model.topLevelModel] and [Model.topLevelWindow] read the override and then
	// Options, so the watcher's own binding stands in until the watch names one. window is the gauge's
	// limit; model is the yardstick the run's sub-agent rows' model cells are measured against
	// ([transcript.applyUsage]).
	model  string
	window int
	// git is the git status slot of workspace ([gitSlot]): its last good snapshot, has-snapshot
	// flag and refusal sentence, which [Model.keepGitSnapshot] stores in the view in place and the
	// footer's git segment, the git actions gate and the fetch chain read in place. It starts zero
	// for both kinds of seat — the own one at construction, a watch's at entry — and fills when the
	// first read at workspace lands; a repaint of one watch carries it, and the parked view keeps
	// the host's for esc. The status chain's generation and in-flight state, the fetch state and the
	// action state are the host's and stay on the Model ([gitState]).
	git gitSlot
	// clock is the session's clock ([viewClock]): the one every stamp that records when something
	// happened in the session asks ([Model.sessionNow]). Zero — the wall clock — for the own
	// session; a watch's maps the folded journal line's time onto the watcher's clock.
	clock viewClock
}

// viewClock is when things happen in the session a [sessionView] shows. Its zero value is the wall
// clock, the own session's. In a watch it is the journal's clock while a line folds: anchorLine is
// the newest line time of the last batch that carried one and anchorLocal the watcher's wall clock
// when that batch folded ([Model.anchorWatchClock]); lineAt is the time of the line being folded,
// set for that one item and cleared after it ([Model.foldWatchItem]), so between items — and for an
// untimed line — the watched view reads the wall clock too. A journal time never meets the
// watcher's clock directly, since the owner's may be set to anything, but only through its distance
// from anchorLine: anchorLocal − (anchorLine − lineAt). Timers of the UI itself — panel linger,
// blink, debounce, flash — never ask it. Plain time values, so it rides the value-copied Model
// (ADR 0011).
type viewClock struct {
	anchorLine  time.Time
	anchorLocal time.Time
	lineAt      time.Time
}

// now is the view's present, given wall, the watcher's own clock reading: wall itself unless a
// journal line is folding, when it is that line's time mapped by differences only. wall caps it,
// so no stamp lies in the future and no clock measured from one reads negative.
func (c viewClock) now(wall time.Time) time.Time {
	if c.lineAt.IsZero() || c.anchorLine.IsZero() {
		return wall
	}
	at := c.anchorLocal.Add(-c.anchorLine.Sub(c.lineAt))
	if at.After(wall) {
		return wall
	}
	return at
}

// sessionSeed is what a session boundary seats the view from ([Model.seatSession]): a stored
// record — its Meta, its opaque transcript blob, whether the engine came back mid-Exchange and the
// engine payload the restore left standing — or, as the zero value, the empty session /clear and
// /new open. fromRecord says which: a record's Meta may itself be all zero, so the seed cannot ask
// its fields. Plain values and one pointer that is read, never written through (ADR 0011).
type sessionSeed struct {
	fromRecord bool
	meta       session.Meta
	transcript []byte
	inExchange bool
	boundary   *domain.Session
}

// recordSeed is the seed of a record the engine has just restored: its Meta and scrollback, the
// engine's own mid-Exchange answer, and the record's payload as the boundary the engine now holds.
func recordSeed(rec session.Record, inExchange bool) sessionSeed {
	return sessionSeed{
		fromRecord: true,
		meta:       rec.Meta,
		transcript: rec.Transcript,
		inExchange: inExchange,
		boundary:   &rec.Session,
	}
}

// resumedSeed is the seed of the record the binary resolved for a --resume start: the host's
// [ResumedSession] read as the Meta, scrollback and mid-Exchange answer a /sessions restore reads off
// its record, so construction seats a resumed session through the same operation. A nil payload — a
// fresh start — is the zero seed. Its boundary is nil: the binary hands the view no engine payload,
// so the first worker launch caches the boundary it actually starts from, as after /clear.
func resumedSeed(r *ResumedSession) sessionSeed {
	if r == nil {
		return sessionSeed{}
	}
	return sessionSeed{
		fromRecord: true,
		meta: session.Meta{
			Title:         r.Title,
			CtxUsed:       r.CtxUsed,
			Usage:         r.Usage,
			DelegateUsage: r.DelegateUsage,
			ServedModels:  r.ServedModels,
			Currency:      r.Currency,
		},
		transcript: r.Transcript,
		inExchange: r.InExchange,
	}
}

// seatSession is the one operation that writes the session-owned fields at a session boundary —
// construction (a --resume start's record seed or a fresh start's zero seed, resumedSeed), /clear
// and /new (a zero seed) and a /sessions restore or a /fork (a record's seed, resumeLoaded).
// It touches no engine and queues no write: the caller has already done the engine half, and the
// view seated here is the one the frame paints next. A zero seed leaves the frame byte-identical
// to a fresh launch at this window size; a record's seat repaints the stored scrollback and
// relights the gauge, the accounting and the label from the record.
//
// The per-door differences are kept on purpose: only a record re-places the binding's first-contact
// lines (a zero seed's fresh view is the launch's, whose lines a reset never carried), only a
// record seeds the side panel's usage section, a record's empty title keeps the name the frame
// shows, and a restore leaves titleTouched standing where /clear clears it.
func (m *Model) seatSession(seed sessionSeed) {
	meta := seed.meta
	// The new session reseeds the box and opens its own start-up log, as a launch does, before its
	// first notice.
	m.beginSession()
	if seed.fromRecord {
		// The server's first-contact lines still describe the binding this session runs on, and were
		// never in any record, so they come back under the box as a launch placed them.
		m.replaceFirstContactLines()
	}
	// The side panel's folded state falls with the outgoing session, whose Events it was folded from,
	// and so does the disk re-check of its changed files, whose reply would name the closed session's
	// rows — BEFORE a record's replay, which rebuilds the resumed session's tasks and writes from its
	// stored entries (replayScrollback).
	m.panel = nil
	m.resetPanelDisk()
	if seed.fromRecord {
		// Repaint the stored scrollback and say what was reopened (replayScrollback).
		m.replayScrollback(seed.transcript, meta.Title, seed.inExchange)
	}
	// An open run view survives exactly as far as the (re)filled transcript carries its run: an empty
	// session closes every view, and a record holding the same spawn id reopens on the same view
	// (runview.go). It is asked AFTER the replay, since a stack judged against an empty list would
	// pop the view the replay was about to restore.
	m.reseatViewStack()
	// The boundary made the engine re-read the workspace context files, so the notice says what the
	// session is carrying now (the resolved-live posture). A pre-bound session's unbound holder
	// reports nothing and adds nothing.
	m.noteContextFiles()
	// The suggestion band's spent set and the /thinking and /advice boards fall with the conversation
	// they were advising and recording (suggestband.go, resetSessionBoards): none of them is stored,
	// so a restored record has nothing of its own to reopen them at.
	m.spentSkills = nil
	m.resetSessionBoards()
	// A held interjection queue deliberately SURVIVES the boundary (ADR 0025): staged rows are
	// outgoing input, not context — the human wrote them and has not unwritten them.
	//
	// The live reading falls whole and the gauge is relit from the seed's stored fill — zero for an
	// empty session (liveStats.reset).
	m.liveStats.reset()
	m.ctxUsed = meta.CtxUsed
	// The cumulative accounting reopens where the seed left it. The engine's tally restarts at zero on
	// every boundary (ClearContext, RestoreSession), so the fold adds onto this base (foldStats); an
	// empty session's base is zero, so it reports only what it spends — the closing record took the
	// closed session's sums with the save that ran before this seat. The delegate half is a fallback
	// only: a replayed run head's own reading replaces it the moment one reports (delegateUsageTotal).
	m.usageBase = domain.Usage(meta.Usage)
	m.usage = m.usageBase
	m.delegateUsage = domain.Usage(meta.DelegateUsage)
	if seed.fromRecord {
		// The side panel's usage section reopens at the restored accounting. A record seed only: it
		// runs before the workflows' rebase below, so for an empty session a live background
		// workflow's earlier spend would otherwise open a usage section /clear leaves nil.
		m.seedSidePanelUsage()
	}
	// A background workflow running across the boundary (ADR 0089 D5) spent its runs' readings so far
	// in the session just closed, whose record counted them: the view is rebased so the seated session
	// counts only what it spends from here (backgroundWorkflows.rebased).
	m.workflows = m.workflows.rebased()
	// The models that answered come back with the tallies they qualify (a record's set must ride
	// along or the reopened session's first save would drop it), and an empty session has none.
	m.servedModels = slices.Clone(meta.ServedModels)
	// The label a record's amount counts under, by the one rule the host's later saves follow
	// (session.Meta.EffectiveCurrency): asked for the record's own label alone, so a record with no
	// priced amount — and an empty session — answers "" and the view reads the configured label live.
	// Disk input, so escape-stripped.
	m.sessionCurrency = stripEscapes(meta.EffectiveCurrency(""))
	m.detached = false // re-arm follow-the-tail: the seated view opens at its tail like a launch
	m.flash = ""       // drop any transient note; a seated session shows nothing stale
	// A title still waiting for an id was stashed for the session this boundary replaced.
	m.pendingTitle.drop()
	if seed.fromRecord {
		// Saves now target a record that already HAS a name, so the automatic naming call is latched
		// off for the rest of this session. titleTouched is deliberately NOT re-armed: its only
		// effect is to DROP a late automatic title, and the one that can still land after a restore
		// is the outgoing session's in-flight call, which must not name the record just reopened. An empty title keeps the name (nameSession refuses it).
		m.autoTitleFired = true
		m.nameSession(meta.Title)
	} else {
		// A fresh session names itself: unlatch the naming call, forget that the CLOSED session was
		// named by hand, and drop its name — the session /clear opens is unnamed until it names itself.
		m.autoTitleFired = false
		m.titleTouched = false
		m.sessionName = ""
	}
	// The cached boundary belongs to the conversation just closed and must never be paired with the
	// seated session's transcript (progressSave). An empty session forgets it — the next worker
	// launch caches the boundary it actually starts from; a restored record's payload IS the engine's
	// boundary now, so it is cached as it stands rather than re-Snapshotted.
	m.boundary = domain.Session{}
	m.hasBoundary = false
	if seed.boundary != nil {
		m.cacheBoundary(*seed.boundary)
	}
}
