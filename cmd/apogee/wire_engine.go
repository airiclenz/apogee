package main

// The engine seam of the composition root, lifted out of wire.go by concern (ADR 0043).
//
// How the Agent comes into being and what stands in until it does: the one call that constructs or
// resumes it through the public surface, the late-bound [tui.Engine] the renderer drives from launch
// (ADR 0036 decision 3), and the translation of a refused construction into a message a user can act
// on.

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/tui"
	"github.com/airiclenz/apogee/internal/undo"
	"github.com/airiclenz/apogee/internal/workflow"
)

// ----------------------------------------------------------------------------
// Agent construction (dogfooding the public surface — C5)
// ----------------------------------------------------------------------------

// buildAgent constructs a fresh Agent, or resumes one from an already-loaded session record when
// resumed is non-nil (a --resume/--continue start; resolveResume owns the id-or-path lookup and the
// legacy-file wrapping). Both go through the public apogee surface, and both take the same
// construction seed: opts are forwarded to New or Resume unchanged. A future-version snapshot
// surfaces apogee.ErrSessionVersion from Resume, which carries its own clear message.
func buildAgent(cfg apogee.Config, resumed *session.Record, opts ...apogee.Option) (*apogee.Agent, error) {
	if resumed == nil {
		return apogee.New(cfg, opts...)
	}
	return apogee.Resume(cfg, resumed.Session, opts...)
}

// ----------------------------------------------------------------------------
// The late-bound engine (ADR 0036 decision 3: construction waits for a server)
// ----------------------------------------------------------------------------

// lateEngine is the [tui.Engine] the composition root hands the renderer, and the holder of the
// Agent behind it. It exists because the engine cannot always be built at launch: ADR 0024 keeps
// construction impossible without an endpoint, and ADR 0036 lets a session start before anyone has
// said which endpoint that is — so the seam must exist before the thing behind it does.
//
// Unbound, every call that needs a conversation is refused with errNoServerBound and every read
// answers what "nothing is bound" honestly is: no open Exchange, no context files, no snapshot.
// Nothing panics and nothing silently pretends to have worked, because the renderer reaches this
// type through the same interface either way.
//
// The settings a human can move before a server exists — the autonomy mode, Auto's blast radius and
// the session's Thinking effort — are held here and applied to the Agent the moment it is
// constructed. Without that, a mode cycled while the picker was open would show in the footer and be
// nowhere in the engine.
//
// The mutex guards the pointer and those values. Beat-style long calls (Step, Compact) read the
// pointer under the lock and then run OUTSIDE it, like upstreamHolder does with its Monitor, so a
// Step that takes a minute never holds the Update loop's next call behind it.
type lateEngine struct {
	mu      sync.Mutex
	agent   *apogee.Agent
	mode    apogee.Mode
	confine bool

	// effort is the session's Thinking-effort override (ADR 0050), held here for the reason the two
	// above are: /effort runs before a server is chosen, and a level set while the picker was open
	// must not be a level the engine never hears about. It needs no "was it moved" pointer like the
	// three below, because its zero value already MEANS no override — which is exactly the state a
	// freshly constructed Agent is in, so a bind can restate it unconditionally.
	effort domain.ThinkingEffort

	// The settings surface's anytime-safe mutators, held for the same reason the two above are: an
	// edit committed while the server picker is still up must not fall between the file and the
	// engine. A nil pointer means the key was never moved HERE, so a bind leaves the Agent on the
	// seed its Config carried — which is the difference between "not moved" and "moved to false".
	pendingCompaction   *bool
	pendingPrune        *bool
	pendingContextFiles *contextFileChoice
	// pendingGeneration is the whole live shape of the Reaction surface — the Floor enable set,
	// Bypass, and the user-origin observe and sync lists — as the last apply left it (ADR 0076 A8).
	// It is ONE
	// pointer where the Floor gates and Bypass were two, because they are one value now: a
	// generation is what a live swap carries, and a holder remembering its halves separately could
	// hand a bind a shape no apply ever asked for. nil means nothing was ever installed here, on the
	// pointers-above terms — so the composition root seeds it with what the Config and the Runner
	// were built from (seedReactions), and a bypass toggled before the bind cannot re-enable a
	// guard the config file switched off.
	pendingGeneration *apogee.Generation
	// pendingProfile is the same idea for the one IDLE-ONLY mutator that has to be remembered: a
	// dialect swap needs an Agent to build its parsers, but a bind with no memory of the edit would
	// install the profile the process started with (see SetProfile).
	pendingProfile *apogee.ModelProfile
	// pendingDelegation is the last Delegation target pushed while there was no Agent to latch it on
	// (ADR 0045). The second heartbeat beats from the moment the TUI starts, which on a pre-bound
	// session is before any engine exists, so without this the routing a resolved Sub-agent server
	// already earned would wait for the beat AFTER the human picked a server. nil means nothing
	// usable was ever resolved — which is also what a cleared target leaves behind, and both mean the
	// same thing to a bind: latch nothing, delegations run on the session's own Upstream.
	pendingDelegation *apogee.DelegationTarget
	// pendingSeat is the last Delegation SEAT pushed while there was no Agent to install it on
	// (ADR 0069) — what the orientation block tells the model about the Sub-agent server. It is
	// remembered for pendingDelegation's reason and not quite: the seat is resolved once, at the
	// composition root's own construction, which on a pre-bound session is long before any engine
	// exists — so a bind with no memory of it would render a Delegations line naming only the session
	// seat for the whole session, with no beat and no human door coming along to correct it. nil
	// means no seat was ever installed, which is also what a cleared one leaves behind, and both mean
	// the same to a bind: name only the session seat.
	pendingSeat *apogee.DelegationSeat

	// pendingScratch is the last session scratch dir pushed while there was no Agent to carry it
	// (SetScratchDir): a /clear before a server is picked mints a new session id, and its scratch
	// dir must not be a move the eventual engine never hears about. nil means the session host
	// never moved it here, so a bind leaves the Agent on the seed its Config carried.
	pendingScratch *string

	// pendingJournal is the last undo journal opened while there was no Agent to record into it
	// (SetJournal), pendingScratch's exact shape and for its exact reason: the boot journal is
	// opened the moment the session id is known, which on a pre-bound session is before any engine
	// exists, and a /clear before a server is picked opens another one under the new id. nil means
	// no journal was ever handed here, so a bind leaves the Agent on construction's own in-memory
	// funnel journal — ADR 0051 exactly, and a supported configuration (ADR 0074 decision 2).
	pendingJournal *sessionJournal

	// pendingAllowRules is the last effective Allow-rule set installed while there was no Agent to
	// hold it (SetAllowRules), pendingScratch's shape: a rule adopted or added before a server is
	// picked must not be one the eventual engine never hears about. nil means none was installed
	// here, so a bind leaves the Agent on the rules its Config seeded — a pointer, because an
	// installed EMPTY set (every rule removed) is a different instruction from "never moved".
	pendingAllowRules *[]apogee.AllowRule

	// prompted hears every prompt the engine accepted — a top-level one from Submit (false) and an
	// Interjection from Interject (true) — so the session host can hold the record at the first
	// prompt and write each to the live Event journal as a `prompt` line (ADR 0103 decisions 10 and
	// 11). Prompts are not Events (ADR 0025), so the Driver writes them here, and the engine emits
	// nothing new. nil hears nothing.
	prompted func(text string, interjection bool)

	// fallback is the session seat's Server fallback resolver (ADR 0105), set once by the
	// composition root before the first bind and handed to the Agent at construction (seedOptions),
	// so a pre-bound session's first pick constructs with it exactly as a determined startup does.
	// It is the one instance the seat has for the session's life: it re-reads the bound entry at
	// every fault (sessionFallback). nil consults no resolver, which is the Agent without one.
	fallback *sessionFallback
}

// sessionJournal is one opened undo journal together with the note that says why it is the journal
// it is ("git not found", "undo-snapshots is off", "" when snapshots are in force). The pair
// travels together because either half alone is a different instruction: a journal with no note
// would tell the human undo covers everything when it may not, and a note with no journal is a
// sentence about nothing (agent.SetJournal takes both).
type sessionJournal struct {
	journal *undo.Journal
	note    string
}

// contextFileChoice is one remembered SetContextFiles call. The pair travels together because
// either half alone is a different instruction: names with the switch off install nothing.
type contextFileChoice struct {
	enable bool
	names  []string
}

// The composition root's engine holder satisfies every seam it is handed across: the renderer's
// narrow Engine, the switcher half of the shared move (sessionMover), and the live-apply
// dispatcher's mutator surface.
var (
	_ tui.Engine       = (*lateEngine)(nil)
	_ upstreamSwitcher = (*lateEngine)(nil)
	_ settingsEngine   = (*lateEngine)(nil)
)

// errNoServerBound is what every conversation-touching call answers while the session has no
// upstream. It names the way out, because the one surface it can reach is a note the human reads.
var errNoServerBound = errors.New("apogee: no server is bound yet — choose one with /server")

// errAlreadyBound refuses a SECOND construction on a holder that already has an Agent. It names
// `/server` because that verb does what the caller meant: move the session it already has.
var errAlreadyBound = errors.New("apogee: this session already has a server — use /server to switch")

// newLateEngine builds the unbound holder, seeded with the autonomy mode and blast radius this run
// resolved — the same two values the Config carries, so a bind that happens immediately restates
// them and a bind that happens after the human moved one applies what they moved.
func newLateEngine(mode apogee.Mode, confineToWorkspace bool) *lateEngine {
	return &lateEngine{mode: mode, confine: confineToWorkspace}
}

// seedReactions hands the holder the generation the session is already running before any Agent
// exists — the Floor gates and Bypass the Config was constructed with, the observe list the Runner
// was built from (the Runner itself rides the Config, wire_boot.go), and the sync lane the bind
// seeds into the Agent it constructs. The composition root calls it once, right after the holder
// is made (wire_live.go).
//
// It is what makes a PARTIAL edit honest. A settings row that moves one field of the generation
// hands the WHOLE value back (liveSettings.setBypass, setFloorGuard), so a holder never told
// where the other fields stood would answer a bypass toggled
// before the bind by re-enabling every Floor guard the config file switched off. And the bind's
// seed of it keeps a Floor-only edit off the Runner: its observe list is the one the Runner was
// built from (Config.Observe), so the bind hands the Runner nothing (seedGeneration).
func (e *lateEngine) seedReactions(gen apogee.Generation) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.pendingGeneration = &gen
}

// Bind constructs the Agent through construct and installs it as this session's engine. cfg is the
// base Config the caller assembled; Bind hands it to construct together with the construction
// Options, so the holder is the one place seed values can be added before the Agent exists — the
// constructor receives the seed rather than closing over a Config of its own. The construction
// happens UNDER the lock, which is what makes "exactly one Agent" a property of the
// type rather than of its callers: a second Bind is refused before construct is ever called, so no
// engine is ever built that nothing holds. It costs nothing to hold the lock across it — apogee.New
// reaches no network (startup makes no probe, ADR 0024) — and a failed construction leaves the
// holder unbound, free to try another server.
//
// What the human moved while there was nothing to move it on is the Agent's CONSTRUCTION SEED
// (ADR 0076): the pending Generation, the profile, the blast radius and the scratch dir ride cfg,
// and the undo journal, the delegation seat and the delegation target ride the Options — so the
// Agent finishes its own construction from them, in its own order, before it announces the
// session-started boundary, and every run that boundary starts reads the session it belongs to.
// Every pending value that can be REFUSED is refused before anything is announced: the observe
// list by the Runner (seedGeneration), everything else by construct. Once construct returns, no
// step below can refuse, so a refused bind constructs no session and announces none.
func (e *lateEngine) Bind(cfg apogee.Config, construct func(apogee.Config, ...apogee.Option) (*apogee.Agent, error)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.agent != nil {
		return errAlreadyBound
	}
	restoreRunner, err := e.seedGeneration(&cfg)
	if err != nil {
		return err
	}
	e.seedConfig(&cfg)
	agent, err := construct(cfg, e.seedOptions()...)
	if err != nil {
		if restoreErr := restoreRunner(); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		return err
	}
	// The settings that stay post-construction replays: none of them is read by a run the
	// construction boundary starts — a session-start reaction spawns under the blast radius and the
	// scratch dir alone (the sync permit), never the mode, the effort, the history gates, the
	// context files or the Allow rules — so applying them after the announcement changes nothing
	// that boundary does.
	agent.SetMode(e.mode)
	agent.SetEffortOverride(e.effort)
	if e.pendingCompaction != nil {
		agent.SetCompactionEnabled(*e.pendingCompaction)
	}
	if e.pendingPrune != nil {
		agent.SetPruneToolResults(*e.pendingPrune)
	}
	if c := e.pendingContextFiles; c != nil {
		agent.SetContextFiles(c.enable, c.names)
	}
	if r := e.pendingAllowRules; r != nil {
		agent.SetAllowRules(*r)
	}
	e.agent = agent
	return nil
}

// seedGeneration writes the Generation the settings surface last installed — the Floor enable set,
// Bypass, the context-fill notice switch, the six ship-off keys and both lanes in one value —
// onto cfg as the construction seed (Config.Floor, Bypass, ContextFillNotice, StableSystemMessage,
// GitToolsNeedRepo, EmptyRetryLadder, FirstWriteNudge, ReasoningOffAfterStall,
// ReasoningOffUntilExchangeEnd, Observe, Sync). It is how the file's `advise:` and `gate:` entries
// FIRST reach a session's Agent: the composition root seeds them here (seedReactions,
// wire_live.go), and so is an edit made while unbound. A nil pending Generation leaves cfg as the
// caller built it.
//
// The observe list has a second holder: the Runner cfg.ObserveRunner names, built over cfg.Observe.
// When the pending list differs from that one, the Runner is handed it (Replace) HERE, before
// construction — so the Runner already holds the session's list when the Agent announces the
// session-started boundary — and construction never does. The seed is checked first with the
// engine's own seed check (apogee.ValidateSeed, over cfg.WorkspaceDir), so a seed construction would
// refuse never reaches the Runner and fails the bind with construction's own *SeedRefusedError, and
// a list the Runner itself refuses (an unresolvable observe `workspace:`) fails the bind naming it.
//
// restoreRunner hands the Runner back the list it was built from, for a construction refused after
// the hand-over: a refused bind moves neither half, so the next bind compares against the list the
// Runner really holds. It is a no-op when nothing was handed, and never nil.
func (e *lateEngine) seedGeneration(cfg *apogee.Config) (restoreRunner func() error, err error) {
	restoreRunner = func() error { return nil }
	gen := e.pendingGeneration
	if gen == nil {
		return restoreRunner, nil
	}
	if runner := cfg.ObserveRunner; runner != nil && !reflect.DeepEqual(cfg.Observe, gen.Observe) {
		if err := apogee.ValidateSeed(*gen, cfg.WorkspaceDir); err != nil {
			return nil, err
		}
		if err := runner.Replace(gen.Observe); err != nil {
			return nil, err
		}
		built := cfg.Observe
		restoreRunner = func() error { return runner.Replace(built) }
	}
	cfg.Floor, cfg.Bypass, cfg.ContextFillNotice = gen.Floor, gen.Bypass, gen.ContextFillNotice
	cfg.StableSystemMessage = gen.StableSystemMessage
	cfg.GitToolsNeedRepo = gen.GitToolsNeedRepo
	cfg.EmptyRetryLadder = gen.EmptyRetryLadder
	cfg.FirstWriteNudge = gen.FirstWriteNudge
	cfg.ReasoningOffAfterStall = gen.ReasoningOffAfterStall
	cfg.ReasoningOffUntilExchangeEnd = gen.ReasoningOffUntilExchangeEnd
	cfg.Observe, cfg.Sync = gen.Observe, gen.Sync
	return restoreRunner, nil
}

// seedConfig writes the pending settings the construction seed carries on cfg — the blast radius,
// the session scratch dir a /clear moved and the profile a dialect edit installed — so a
// session-start reaction the construction boundary spawns runs under the fence the session will,
// and a profile this build cannot parse fails construction as the file carrying it at launch would.
// A nil pending value leaves cfg on what the caller built.
func (e *lateEngine) seedConfig(cfg *apogee.Config) {
	cfg.Unconfined = !e.confine
	if s := e.pendingScratch; s != nil {
		cfg.ScratchDir = *s
	}
	if p := e.pendingProfile; p != nil {
		cfg.Profile = *p
	}
}

// seedOptions is the construction seed's live host objects as Options: the undo journal the
// session host opened (nil leaves construction's in-memory journal), the delegation seat and
// target, which the Agent applies seat first so the target's far width is the one the model is
// told (ADR 0069 D6), and the session seat's Server fallback resolver (ADR 0105; nil consults
// none).
func (e *lateEngine) seedOptions() []apogee.Option {
	opts := []apogee.Option{
		apogee.WithDelegationSeat(e.pendingSeat),
		apogee.WithDelegationTarget(e.pendingDelegation),
	}
	if j := e.pendingJournal; j != nil {
		opts = append(opts, apogee.WithUndoJournal(j.journal, j.note))
	}
	if e.fallback != nil {
		opts = append(opts, apogee.WithFallbackResolver(e.fallback))
	}
	return opts
}

// bound reports whether an Agent is installed — the pointer read every method below opens with.
func (e *lateEngine) bound() *apogee.Agent {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.agent
}

// Submit enqueues user input, or refuses when there is no engine to enqueue it in. Input the engine
// accepted is a prompt the listener hears (onPrompt) — before the Step that opens its Turn 1.
func (e *lateEngine) Submit(in apogee.UserInput) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	if err := agent.Submit(in); err != nil {
		return err
	}
	e.notePrompt(in.Text, false)
	return nil
}

// onPrompt installs the listener every accepted prompt and Interjection is told of (prompted). The
// composition root calls it once, once the session host exists and before the first prompt.
func (e *lateEngine) onPrompt(listener func(text string, interjection bool)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.prompted = listener
}

// notePrompt tells the listener of one accepted prompt. It is called outside the lock: the listener
// may take the record's hold, which is file I/O.
func (e *lateEngine) notePrompt(text string, interjection bool) {
	e.mu.Lock()
	listener := e.prompted
	e.mu.Unlock()
	if listener != nil {
		listener(text, interjection)
	}
}

// Step advances the loop one Turn. It runs outside the lock: a Turn is a network call.
func (e *lateEngine) Step(ctx context.Context) (apogee.StepResult, error) {
	agent := e.bound()
	if agent == nil {
		return apogee.StepResult{}, errNoServerBound
	}
	return agent.Step(ctx)
}

// Snapshot captures the conversation, or refuses: an unbound session has no conversation to save.
func (e *lateEngine) Snapshot() (apogee.Session, error) {
	agent := e.bound()
	if agent == nil {
		return apogee.Session{}, errNoServerBound
	}
	return agent.Snapshot()
}

// CutSnapshot captures the conversation cut at an earlier Exchange, or refuses like Snapshot: an
// unbound session has no conversation to fork.
func (e *lateEngine) CutSnapshot(dropExchanges int) (apogee.Session, error) {
	agent := e.bound()
	if agent == nil {
		return apogee.Session{}, errNoServerBound
	}
	return agent.CutSnapshot(dropExchanges)
}

// Interject commits a message into the open Exchange; unbound there is none. A committed message is
// an Interjection the prompt listener hears (onPrompt).
func (e *lateEngine) Interject(ctx context.Context, in apogee.UserInput) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	if err := agent.Interject(ctx, in); err != nil {
		return err
	}
	e.notePrompt(in.Text, true)
	return nil
}

// InterjectChild queues a message for a running sub-agent; unbound there is no tree to reach into.
// The refusal is the same errNoServerBound every other conversation-touching call answers — a
// session with no server has no children either, so the miss is the missing server, not a missing
// child (which would be apogee.ErrNoSuchChild).
func (e *lateEngine) InterjectChild(runID string, in apogee.UserInput) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.InterjectChild(runID, in)
}

// InterjectChildNow queues a message sent now for a running sub-agent; unbound, the refusal is
// errNoServerBound for InterjectChild's reason.
func (e *lateEngine) InterjectChildNow(runID string, in apogee.UserInput) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.InterjectChildNow(runID, in)
}

// StopChild stops one running sub-agent; unbound there is no tree to reach into, and the refusal
// is errNoServerBound for InterjectChild's reason.
func (e *lateEngine) StopChild(runID string) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.StopChild(runID)
}

// ClearContext drops the model's history; unbound there is no history to drop.
func (e *lateEngine) ClearContext() error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.ClearContext()
}

// AbortExchange discards an interrupted Exchange (the /clear close). Unbound it is a no-op rather
// than a refusal: it answers nothing, it is called on a path that is already unwinding, and there
// is nothing to abort.
func (e *lateEngine) AbortExchange() {
	if agent := e.bound(); agent != nil {
		agent.AbortExchange()
	}
}

// SettleExchange closes a cancelled Exchange keeping its finished Turns (the cancel fold's close).
// Unbound it is the same no-op AbortExchange is, reporting false: nothing was dropped because
// there was nothing to close.
func (e *lateEngine) SettleExchange() (dropped bool) {
	if agent := e.bound(); agent != nil {
		return agent.SettleExchange()
	}
	return false
}

// RestoreSession swaps a stored snapshot into the live Agent — which a pre-bound session does not
// have, so the /sessions restore is refused until a server is chosen.
func (e *lateEngine) RestoreSession(sess apogee.Session) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.RestoreSession(sess)
}

// InExchange reports whether an Exchange is open — false with nothing bound, which is exactly true.
func (e *lateEngine) InExchange() bool {
	agent := e.bound()
	return agent != nil && agent.InExchange()
}

// ContextFilesReport reports what the workspace context files contributed. Unbound the report is
// empty, which the renderer already reads as "nothing to note" (it notes a report with no files
// exactly as it notes none at all).
func (e *lateEngine) ContextFilesReport() apogee.ContextFilesReport {
	agent := e.bound()
	if agent == nil {
		return apogee.ContextFilesReport{}
	}
	return agent.ContextFilesReport()
}

// ContextEstimate estimates the next request's tokens. Unbound it is 0, which the gauge reads as
// "no estimate" and leaves the slot to its hints.
func (e *lateEngine) ContextEstimate() int {
	agent := e.bound()
	if agent == nil {
		return 0
	}
	return agent.ContextEstimate()
}

// Compact folds the conversation through the upstream; unbound there is neither.
func (e *lateEngine) Compact(ctx context.Context) (bool, error) {
	agent := e.bound()
	if agent == nil {
		return false, errNoServerBound
	}
	return agent.Compact(ctx)
}

// SetMode changes the autonomy mode. Unbound it is REMEMBERED rather than dropped, so the mode the
// footer shows is the mode the engine is constructed into.
func (e *lateEngine) SetMode(mode apogee.Mode) {
	e.mu.Lock()
	e.mode = mode
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetMode(mode)
	}
}

// SetConfineToWorkspace changes Auto's blast radius, remembered while unbound for SetMode's reason.
func (e *lateEngine) SetConfineToWorkspace(confine bool) {
	e.mu.Lock()
	e.confine = confine
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetConfineToWorkspace(confine)
	}
}

// SetAllowRules installs the effective Allow rules on the whole agent tree (Agent.SetAllowRules),
// remembered while unbound for SetScratchDir's reason: a set installed before a server is chosen
// is the set the engine that eventually binds must answer gates from.
func (e *lateEngine) SetAllowRules(rules []apogee.AllowRule) {
	held := slices.Clone(rules)
	e.mu.Lock()
	e.pendingAllowRules = &held
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetAllowRules(held)
	}
}

// SetScratchDir moves the session scratch dir the confinement box carries — the session host
// calls it at each identity boundary (a /clear|/new rotate, a /sessions resume), remembered while
// unbound for SetMode's reason: a rotate before a server is chosen mints a new session id, and
// the engine that eventually binds must fence the dir that id names, not the boot seed.
func (e *lateEngine) SetScratchDir(dir string) {
	e.mu.Lock()
	e.pendingScratch = &dir
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetScratchDir(dir)
	}
}

// ScratchDir reports the session scratch dir the bound Agent currently carries — the one its
// orientation announces — and, while unbound, the last one the session host pushed here ("" before
// any was). It is the read half of SetScratchDir, and what the composition root wires as the read
// tools' scratch root (apogee.Config.ReadMounts.Scratch): the tools are built once and the dir moves
// at every session boundary, so the func they hold must read the live value, and this holder is
// the one place that has it whether or not an Agent is installed yet.
func (e *lateEngine) ScratchDir() string {
	e.mu.Lock()
	agent, pending := e.agent, e.pendingScratch
	e.mu.Unlock()
	if agent != nil {
		return agent.ScratchDir()
	}
	if pending != nil {
		return *pending
	}
	return ""
}

// SetJournal installs the undo journal this session records into, together with the note that says
// why it is the journal it is — the composition root opens one per session id (snapshot.OpenJournal)
// and pushes it here at every identity boundary. Remembered while unbound for SetScratchDir's
// reason: the boot journal is opened before a server is picked on a pre-bound session, and the
// engine that eventually binds must record into the store the session's id names.
//
// A nil journal is ignored rather than remembered, exactly as [apogee.Agent.SetJournal] refuses
// one: an engine that records nothing is what construction already provides, and forgetting the
// journal would take `/undo` away mid-session.
func (e *lateEngine) SetJournal(j *undo.Journal, note string) {
	if j == nil {
		return
	}
	e.mu.Lock()
	e.pendingJournal = &sessionJournal{journal: j, note: note}
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetJournal(j, note)
	}
}

// SetCompactionEnabled arms or disarms the automatic Compaction trigger (`auto-compact`),
// remembered while unbound on SetScratchDir's terms.
func (e *lateEngine) SetCompactionEnabled(enabled bool) {
	e.mu.Lock()
	e.pendingCompaction = &enabled
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetCompactionEnabled(enabled)
	}
}

// SetPruneToolResults arms or disarms stale-tool-result Pruning (`prune-tool-results`), on the same
// terms as SetCompactionEnabled above.
func (e *lateEngine) SetPruneToolResults(enabled bool) {
	e.mu.Lock()
	e.pendingPrune = &enabled
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetPruneToolResults(enabled)
	}
}

// SetReactions installs one Generation across both halves of the Reaction surface: the engine, which
// runs the Floor enable set, Bypass and the user-origin SYNC lane — the advise and gate entries the
// loop runs — and the Runner, which fires the user-origin observe list (ADR 0076 A8). It is the ONE
// live-swap door, so nothing downstream can read a half-swapped shape, and both halves are swapped
// by the Agent behind it (Agent.SetReactions holds the Runner through Config.ObserveRunner): engine
// first, then the Runner only when the observe list moved. Remembered while unbound for SetMode's
// reason — the whole generation is seeded into the Agent the bind constructs, and the bind is where
// an unbound edit first reaches the Runner (seedGeneration).
//
// The returned error is the Agent's refusal, and it is the sentence the settings row shows the
// human. A refused generation is never remembered, so it is never parked for the bind's seed: a
// Generation the Agent will not arm (a sync entry outside the lane's rules, or named after a
// builtin) moved neither half, and one whose observe list the Runner would not take (an
// unresolvable `workspace:`) left the Runner firing what it was firing — and a later identical
// apply still tries, because the Agent records the list only once Replace commits.
func (e *lateEngine) SetReactions(gen apogee.Generation) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.agent != nil {
		if err := e.agent.SetReactions(gen); err != nil {
			return err
		}
	}
	e.pendingGeneration = &gen
	return nil
}

// SetContextFiles replaces the workspace context-file names folded in at the next session boundary
// (`context-files:`), on the same terms as the two above. The pair is remembered together because
// the switch and the names are one instruction.
func (e *lateEngine) SetContextFiles(enable bool, names []string) {
	e.mu.Lock()
	e.pendingContextFiles = &contextFileChoice{enable: enable, names: names}
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetContextFiles(enable, names)
	}
}

// SetParallelAgents moves the depth-0 fan-out width (ADR 0039). Unlike the four setters above it is
// deliberately NOT remembered while unbound, and does not need to be: the cap is a property of the
// server, so there is nothing to remember until one is chosen — and the bind that chooses it seeds
// the width straight into the Config the Agent is constructed from (serverBinder.bind). A push at an
// unbound holder is therefore the honest no-op it looks like, which is what lets the cap holder call
// this on every path without asking whether a session has a server yet.
func (e *lateEngine) SetParallelAgents(width int) {
	if agent := e.bound(); agent != nil {
		agent.SetParallelAgents(width)
	}
}

// SetDelegationTarget latches the Sub-agent server delegations route to, or clears it with nil so
// they fall back to this session's own Upstream (ADR 0045). It is the anytime-safe class the four
// setters above belong to — the engine seam behind it takes one lock and is deliberately never
// idle-gated, because a beat lands squarely mid-Exchange for any delegation-heavy Turn.
//
// It is REMEMBERED while unbound, unlike SetParallelAgents beside it, and the difference is where
// the value comes from: a cap is a property of the server the bind itself resolves, while a target
// is resolved by a monitor that is already beating — so there IS something to remember, and a bind
// that forgot it would leave a perfectly usable Sub-agent server unrouted until its next beat.
func (e *lateEngine) SetDelegationTarget(target *apogee.DelegationTarget) {
	e.mu.Lock()
	e.pendingDelegation = target
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetDelegationTarget(target)
	}
}

// SetDelegationSeat installs what the orientation block tells the model about the Sub-agent server,
// or clears it with nil (ADR 0069). It is the anytime-safe class SetDelegationTarget above belongs
// to — the engine seam takes one lock and is never idle-gated, because it changes nothing about a
// running Step, only what the NEXT request renders.
//
// It is REMEMBERED while unbound for that target's reason, and more sharply: the seat is resolved by
// the composition root at ITS construction, which on a pre-bound session happens before any engine
// exists — and unlike a target, nothing beats on it afterwards to state it again.
func (e *lateEngine) SetDelegationSeat(seat *apogee.DelegationSeat) {
	e.mu.Lock()
	e.pendingSeat = seat
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetDelegationSeat(seat)
	}
}

// SwapTools replaces the session's tool set outright (ADR 0037 binding F — the one door for a
// tool-set change). Unlike the four setters above it is NOT remembered while unbound, and does not
// need to be: the tools an unbound session will start with are Config.Tools, the registry the
// composition root holds and rebuilds directly, so nothing is lost by refusing here — there is
// simply no Agent yet whose set could differ from it.
func (e *lateEngine) SwapTools(registry *apogee.ToolRegistry) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.SwapTools(registry)
}

// CanSwapTools asks the bound Agent whether a swap would be taken now ([apogee.Agent.CanSwapTools]).
// Unbound it answers what SwapTools answers there, errNoServerBound, so a probe and the swap it
// stands in front of never disagree.
func (e *lateEngine) CanSwapTools() error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.CanSwapTools()
}

// SetProfile swaps the dialect the session reads responses in (`model-profiles`, ADR 0037's other
// idle-only door — the SAME-model half of ADR 0044's two doors, a model change taking Rebind). Unbound it is REMEMBERED and seeded into the Agent the bind constructs (Config.Profile), like the anytime-safe setters
// above and unlike SwapTools: a tool registry has a carrier across the bind already — Config.Tools,
// which the composition root holds and hands over — while the profile a bind would otherwise install
// is the one the process STARTED with, so a pre-bound edit that was only remembered nowhere would be
// an edit that waits for the next launch, which ADR 0037 exists to abolish.
//
// A remembered profile is validated where a bound one is: at the Agent, whose construction refuses
// it. It is built before anything is submitted, so the only way it can fail there is a dialect this build cannot parse — the same
// failure the file would have produced at construction had it carried that profile at launch, and it
// is reported the same way, as a bind that did not happen.
func (e *lateEngine) SetProfile(profile apogee.ModelProfile) error {
	e.mu.Lock()
	agent := e.agent
	if agent == nil {
		e.pendingProfile = &profile
		e.mu.Unlock()
		return nil
	}
	e.mu.Unlock()
	return agent.SetProfile(profile)
}

// Mode reports the autonomy mode the session is RUNNING — the value the footer and the /settings
// mode row have to read, because Shift+Tab and /settings move the engine without the config file
// ever hearing about it. It answers from the mirror rather than from the Agent for the reason the
// mirror exists at all: SetMode writes it whether or not there is an Agent yet, so the holder can
// answer a mode moved before a server was ever picked, and a bind installs exactly this value.
func (e *lateEngine) Mode() apogee.Mode {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.mode
}

// Vision reports whether the bound server accepts image input (Agent.Vision), and false while the
// session is unbound — there is no server yet to send an image to. The renderer asks it before it
// attaches a pasted image.
func (e *lateEngine) Vision() bool {
	e.mu.Lock()
	agent := e.agent
	e.mu.Unlock()
	return agent != nil && agent.Vision()
}

// VisionRefusal is the bound Agent's refusal for an image on a server without vision
// (Agent.VisionRefusal), and "" while the session is unbound — the renderer reads "" as having no
// engine wording and falls back to its own note.
func (e *lateEngine) VisionRefusal() string {
	e.mu.Lock()
	agent := e.agent
	e.mu.Unlock()
	if agent == nil {
		return ""
	}
	return agent.VisionRefusal()
}

// ConfineToWorkspace reports the blast radius the next tool call will read: the Agent's own once
// there is one, and until then the value a bind would install.
func (e *lateEngine) ConfineToWorkspace() bool {
	e.mu.Lock()
	agent, confine := e.agent, e.confine
	e.mu.Unlock()
	if agent != nil {
		return agent.ConfineToWorkspace()
	}
	return confine
}

// UndoPreview describes what `/undo` would put back, or reports nothing to undo while the session
// is unbound — an unbound holder has run no tool call, so there is no write to reverse.
func (e *lateEngine) UndoPreview() (undo.Step, bool) {
	agent := e.bound()
	if agent == nil {
		return undo.Step{}, false
	}
	return agent.UndoPreview()
}

// UndoRevert executes the previewed step against the bound Agent's journal. Unbound it answers
// undo.ErrNothingToUndo rather than errNoServerBound: nothing was written, so the honest refusal is
// the empty journal's and not "pick a server" — /undo has no business with the upstream.
func (e *lateEngine) UndoRevert(generation uint64) (undo.Report, error) {
	agent := e.bound()
	if agent == nil {
		return undo.Report{}, undo.ErrNothingToUndo
	}
	return agent.UndoRevert(generation)
}

// RedoPreview describes what `/redo` would re-apply, or reports nothing to redo while the session
// is unbound — an unbound holder has run no tool call, so there is no undone write to re-apply.
func (e *lateEngine) RedoPreview() (undo.Step, bool) {
	agent := e.bound()
	if agent == nil {
		return undo.Step{}, false
	}
	return agent.RedoPreview()
}

// RedoRevert re-applies the previewed step against the bound Agent's journal. Unbound it answers
// undo.ErrNothingToRedo for UndoRevert's reason: nothing was undone, so the honest refusal is the
// empty stack's and not "pick a server" — `/redo` has no business with the upstream either.
func (e *lateEngine) RedoRevert(generation uint64) (undo.Report, error) {
	agent := e.bound()
	if agent == nil {
		return undo.Report{}, undo.ErrNothingToRedo
	}
	return agent.RedoRevert(generation)
}

// UndoNote reports why undo covers what it covers — the reason the bound Agent was given at
// SetJournal. Unbound it answers "": a holder with no Agent has no journal whose coverage could
// need explaining, and `/undo` on it reports nothing to undo for that reason alone.
func (e *lateEngine) UndoNote() string {
	agent := e.bound()
	if agent == nil {
		return ""
	}
	return agent.UndoNote()
}

// SetEffortOverride states the session's Thinking effort (the /effort command, ADR 0050), remembered
// while unbound for SetMode's reason — /effort is safe to run before a server is chosen, and a level
// the human set there must reach the Agent the bind constructs. The zero value clears the override
// on both halves at once: it is what a cleared holder passes at the next bind, and what the Agent
// reads as "no override" today.
func (e *lateEngine) SetEffortOverride(effort domain.ThinkingEffort) {
	e.mu.Lock()
	e.effort = effort
	agent := e.agent
	e.mu.Unlock()
	if agent != nil {
		agent.SetEffortOverride(effort)
	}
}

// ThinkingEffort reports the two layers the next request resolves its effort from: the Agent's own
// once there is one, and until then the override a bind would install with no profile behind it —
// because an unbound session has no bound model, so there is no profile setting to report yet.
func (e *lateEngine) ThinkingEffort() (override, profile domain.ThinkingEffort) {
	e.mu.Lock()
	agent, effort := e.agent, e.effort
	e.mu.Unlock()
	if agent != nil {
		return agent.ThinkingEffort()
	}
	return effort, ""
}

// ReasoningPaused reports whether the Agent's requests ask for reasoning off after a reply of
// reasoning only (`reasoning-off-after-stall`). Unbound nothing has replied, so nothing is paused.
func (e *lateEngine) ReasoningPaused() bool {
	agent := e.bound()
	return agent != nil && agent.ReasoningPaused()
}

// ReasoningPausedUntilExchangeEnd reports whether that pause outlasts the Agent's file changes
// (`reasoning-off-until-exchange-end`). Unbound nothing is paused.
func (e *lateEngine) ReasoningPausedUntilExchangeEnd() bool {
	agent := e.bound()
	return agent != nil && agent.ReasoningPausedUntilExchangeEnd()
}

// Wake opens an Exchange on the held finish notes of ended background workflows. Unbound there is
// no Agent to have launched one, so nothing is held and nothing wakes.
func (e *lateEngine) Wake(ctx context.Context) (bool, error) {
	agent := e.bound()
	if agent == nil {
		return false, nil
	}
	return agent.Wake(ctx)
}

// TakeWorkflowNotes hands over the held finish notes for the open Exchange; unbound there is none.
func (e *lateEngine) TakeWorkflowNotes() (apogee.UserInput, bool) {
	agent := e.bound()
	if agent == nil {
		return apogee.UserInput{}, false
	}
	return agent.TakeWorkflowNotes()
}

// StartRecipe starts a recipe on the bound Agent. Unbound there is no model for its children to
// run on, so it is refused as every other conversation-touching call is.
func (e *lateEngine) StartRecipe(ctx context.Context, launch apogee.RecipeLaunch) (string, error) {
	agent := e.bound()
	if agent == nil {
		return "", errNoServerBound
	}
	return agent.StartRecipe(ctx, launch)
}

// WorkflowPrompts lists what the bound Agent's background workflows wait on; unbound there is no
// Agent to have launched one, so nothing waits.
func (e *lateEngine) WorkflowPrompts() []domain.WorkflowPrompt {
	agent := e.bound()
	if agent == nil {
		return nil
	}
	return agent.WorkflowPrompts()
}

// AnswerWorkflowPrompt answers a waiting prompt on the bound Agent; unbound nothing waits, so
// nothing is answered.
func (e *lateEngine) AnswerWorkflowPrompt(id uint64, answer domain.WorkflowPromptAnswer) bool {
	agent := e.bound()
	if agent == nil {
		return false
	}
	return agent.AnswerWorkflowPrompt(id, answer)
}

// Workflows lists the bound Agent's Workflows; unbound there is no session scratch directory to
// have held one, so there are none.
func (e *lateEngine) Workflows() ([]workflow.Info, error) {
	agent := e.bound()
	if agent == nil {
		return nil, nil
	}
	return agent.Workflows()
}

// StopWorkflow stops one background workflow on the bound Agent; unbound no workflow can be running,
// and the refusal is errNoServerBound for StopChild's reason.
func (e *lateEngine) StopWorkflow(id string) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.StopWorkflow(id)
}

// RerunFailed re-runs a finished workflow's failed items, or resumes a failed workflow, on the bound
// Agent; unbound there is no server for its children to run on, so it is errNoServerBound.
func (e *lateEngine) RerunFailed(id string) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.RerunFailed(id)
}

// KeepWorkflows marks the bound Agent's next session boundary to keep its background workflows;
// unbound no workflow can be running, so there is nothing to keep and it does nothing.
func (e *lateEngine) KeepWorkflows() {
	if agent := e.bound(); agent != nil {
		agent.KeepWorkflows()
	}
}

// MarkFork marks the bound Agent's next session boundary as a fork; unbound there is no Agent to
// restore into — RestoreSession is refused — so there is nothing to mark and it does nothing.
func (e *lateEngine) MarkFork() {
	if agent := e.bound(); agent != nil {
		agent.MarkFork()
	}
}

// ResumeWorkflows starts the background workflows and adopts the held notes the bound Agent's
// restored snapshot carried; unbound there is no snapshot restored into anything yet (a resumed
// record is seeded into the Agent the later Bind builds), so there is nothing to resume.
func (e *lateEngine) ResumeWorkflows() error {
	agent := e.bound()
	if agent == nil {
		return nil
	}
	return agent.ResumeWorkflows()
}

// Close releases the Agent, or nothing at all when a session ends without ever binding one.
func (e *lateEngine) Close() error {
	agent := e.bound()
	if agent == nil {
		return nil
	}
	return agent.Close()
}

// Rebind swaps in the per-model bindings a heartbeat observation implies (the composition root's
// rebind closure). A beat cannot land before a Monitor exists, so unbound this is a backstop.
func (e *lateEngine) Rebind(spec apogee.RebindSpec) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.Rebind(spec)
}

// SwitchUpstream re-points the session at another server (sessionMover.move). Unbound there is
// nothing to re-point: the first server arrives through Bind above, not through a move.
func (e *lateEngine) SwitchUpstream(spec apogee.UpstreamSpec) error {
	agent := e.bound()
	if agent == nil {
		return errNoServerBound
	}
	return agent.SwitchUpstream(spec)
}

// errAutoUnavailable is the friendly framing of ErrAutoUnavailable, which construction returns
// only when no Confiner was injected — the CLI always injects one, so this is a backstop. The
// string is announced wording and stays: it names the host facts a confinement backend needs
// (landlock or bwrap with user namespaces on Linux, sandbox-exec on macOS — ADR 0012, ADR 0081).
// A host whose backend cannot fence still enters Auto and gates each subprocess call through
// Approval. The lower rungs of the ladder still work.
var errAutoUnavailable = errors.New(
	"apogee: auto mode requires filesystem-write confinement, which is unavailable on this host " +
		"(Linux needs landlock — kernel ≥5.13 — or bwrap with user namespaces; macOS needs sandbox-exec) — " +
		"use --mode plan, --mode ask-before, or --mode allow-edits")

// friendlyConstructErr maps construction errors to actionable CLI messages. The headline
// case is Auto mode: New returns ErrAutoUnavailable when Mode==Auto and no Confiner was
// injected; a Confiner that cannot enforce filesystem confinement admits Auto and gates instead.
func friendlyConstructErr(err error) error {
	if errors.Is(err, apogee.ErrAutoUnavailable) {
		return errAutoUnavailable
	}
	return err
}
