package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/airiclenz/apogee/internal/console"
	apogeectx "github.com/airiclenz/apogee/internal/context"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/processing"
	"github.com/airiclenz/apogee/internal/prompt"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/realpath"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/tasklist"
	"github.com/airiclenz/apogee/internal/tools"
	"github.com/airiclenz/apogee/internal/undo"
)

var (
	errMissingEvents   = errors.New("apogee: Config.Events is required")
	errMissingEndpoint = errors.New("apogee: Config.Endpoint is required")
)

// newAgent validates cfg and constructs a ready-to-Step TOP-LEVEL Agent bound to up. The public
// New delegates here with the real provider client; white-box tests inject a deterministic
// fake. A delegate is built by newDelegateAgent beside it; both are the one construction path
// (buildAgent) told which of the two it is building.
func newAgent(cfg domain.Config, up provider.Responder) (*Agent, error) {
	return buildAgent(cfg, seatBinding{upstream: newSharedUpstream(up)}, nil) // a top-level Agent reads its Upstream through a holder of its own; New and Resume own its client (ownedSeat)
}

// newDelegateAgent constructs a DELEGATE — a sub-agent one nesting level below the parent that
// composed d (newChildAgentOn, subagent.go) — on the seat d carries: the parent's own, inherited
// with its Upstream holder shared by handle, or a fresh one over the client a routed spawn dialled. cfg is the parent's Config with the spawn's posture and dial
// facts already applied; d is everything else the child is: its identity, its bounds and the
// handles it shares with the parent. The constructor copies each of those facts into the Agent
// once, so a child leaves here complete as far as its composer is concerned: newChildAgentOn writes
// nothing to it afterwards, and only runSubAgent writes the call-derived roster, output target,
// baseline and step cap after construction (ADR 0083 §3).
func newDelegateAgent(cfg domain.Config, d *delegation) (*Agent, error) {
	return buildAgent(cfg, d.seating, d)
}

// buildAgent is the one construction path behind newAgent (d == nil) and newDelegateAgent (d set).
// Validation order is deliberate: required fields first, then the Auto/Confinement gate
// (ADR 0012 — Auto needs a non-nil Confiner; a Confiner without FSWrite admits Auto and gates each
// subprocess call through Approval), and finally the armed Reactions, which are validated
// against the engine's own builtins once those exist (ADR 0076 D1). The two kinds of Agent differ
// in exactly two places, both marked below: the fields a top-level Agent owns afresh and a delegate
// takes from d (seedTopLevel / delegation.seed), and the context-file cache, which only a session
// boundary fills from disk — a delegate is handed its parent's. seating is the seat the Agent is
// built on, assigned whole: a holder of its own for newAgent, the one the delegation composed for a
// delegate (seatBinding).
func buildAgent(cfg domain.Config, seating seatBinding, d *delegation) (*Agent, error) {
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}

	if cfg.Mode == domain.ModeAuto && cfg.Confiner == nil {
		// Auto needs a Confiner to enforce the subprocess surface. A PRESENT-but-incapable
		// Confiner (no fs-confinement on this host) is allowed: Auto is entered and the
		// subprocess surface gates through Approval rather than refusing Auto ("confine if
		// you can, gate if you can't" — ADR 0012). Only a NIL Confiner — no facility injected
		// at all — refuses, so ErrAutoUnavailable is now conditional, not constant.
		return nil, domain.ErrAutoUnavailable
	}

	// Translate the model profile into the loop's parse-seam collaborators once (D2). A bad
	// profile (unknown tool-call format / thinking style) fails construction here rather than
	// silently falling back to native; a zero profile yields the native no-op parser + no-op
	// stripper, so the content path stays byte-identical.
	textParser, stripper, err := processing.ParserFor(cfg.Profile)
	if err != nil {
		return nil, err
	}

	// A bad system-prompt template fails construction loudly (like a bad profile above),
	// so an embedder typo never silently ships an un-rendered placeholder to the model.
	// For config users the cmd-side check fires first, naming the offending config key;
	// this is the engine's own gate, mirroring the ParserFor one (ADR 0023).
	if err := prompt.Validate(cfg.SystemPrompt); err != nil {
		return nil, err
	}

	// Likewise for the context-file names: an empty, absolute, or workspace-escaping name
	// fails construction naming the offender rather than letting the loader reach outside
	// the workspace. The host's config-side check fires first for config users.
	if err := validateContextFileNames(cfg.ContextFiles); err != nil {
		return nil, err
	}

	// Every Event this Agent (and every sub-agent it spawns) emits goes through one serializing
	// seam, so a depth-0 fan-out's concurrent children still hand the host a LINEAR stream
	// (domain.EventSink). It is installed once, here, rather than at the ~20 emit sites.
	cfg.Events = SerializeEvents(cfg.Events)
	// And every Approval it raises goes through one queueing seam, for the same reason one level
	// up: concurrent children may reach an Approval gate at the same instant, and the host is
	// promised one request at a time (domain.Approver). The seam queues on the PROMPT SLOT this
	// Agent designates below — the surface an ask_user question queues on too, so the promise holds
	// across both kinds and not merely within each (the question can only be the top-level agent's
	// since 2026-09-15 — plan 2026-09-14 - 03, item 5 — no child holds ask_user).
	cfg.Approver = queuedApprovals(cfg.Approver)
	// The tools read the secret value set through a feed on the Config (Config.SecretValues), and
	// the roster the engine composes below is built from this cfg, so a top-level Agent needs the
	// feed in place BEFORE the literal; seedTopLevel binds it to this Agent's set. A delegate keeps
	// the feed its parent's Config carried: its tools are the parent's instances, which read it.
	if d == nil && cfg.SecretValues == nil {
		cfg.SecretValues = domain.NewSecretValues()
	}

	a := &Agent{
		cfg:                cfg,
		seating:            seating, // the seat whole, as its constructor composed it (seatBinding)
		tools:              resolveTools(cfg),
		ownsToolSet:        composesDefaultRoster(cfg), // …and whether the engine may RE-compose it when the model's roster axis changes (ADR 0057)
		mode:               cfg.Mode,                   // seed the live, swappable mode from the construction config
		confineToWorkspace: !cfg.Unconfined,            // likewise the live, swappable blast-radius flag (/confine)
		scratchDir:         cfg.ScratchDir,             // and the live, session-following scratch root (SetScratchDir)
		gen:                generationSeed(cfg),        // and the live Generation the settings surface swaps whole: Bypass, the notice switch and the ship-off keys beside the Floor enable set (SetReactions, ADR 0076 A8, ADR 0077) …
		compaction:         cfg.Context.CompactionEnabled,
		prune:              cfg.Context.PruneToolResults,
		contextFileNames:   cfg.ContextFiles,
		parallelAgents:     cfg.ParallelAgents, // and the fan-out width the host resolved per bound server
		textParser:         textParser,
		stripper:           stripper,
		tokens:             apogeectx.NewTokenEstimator(),                      // fresh for a delegate too: a routed child starts uncalibrated by construction, so it never needs the reset SwitchUpstream and Rebind perform
		prompts:            domain.NewPromptSlot(),                             // the one prompt surface this Agent tree queues on
		tasks:              tasklist.New(),                                     // the model's checklist, empty and ENGINE-held: the tool may not hold it, because SwapTools rebuilds tool instances mid-session (ADR 0072, ADR 0008). A delegate's is fresh too — the delegation value carries no task-list handle by design (ADR 0072)
		tree:               newTreeSnapshotter(cfg.WorkspaceDir, gitexec.OS()), // the tracked-file mutation floor around subprocess calls (treesnapshot.go)
		gitHost:            gitexec.OS(),                                       // the git the commit-secrets pre-check runs (secretsguard.go)
	}
	// The fields the two kinds of Agent hold differently: a top-level Agent OWNS each afresh — its
	// guards, its undo journal, its Console registry, its Delegation-target latch, its clock and the
	// dialect its own server reads — where a delegate takes the parent's by handle, plus the identity
	// and bounds only a spawn can know. Seeded rather than written in the literal so neither kind
	// builds an instance the other would throw away.
	if d == nil {
		a.seedTopLevel(cfg)
	} else {
		d.seed(a)
	}
	// The engine's own Reactions — the Floor guards cfg.Floor leaves ON, and the context-fill
	// notice when cfg.ContextFillNotice switches it on — are
	// built HERE, after the literal, because each handler closes over this Agent. The ladder is the
	// ENABLE SET (ADR 0076 A8): a guard whose opt-out is set is absent from it, and SetReactions
	// rebuilds it whenever the live Floor or a notice switch moves. The host's own Reactions are
	// validated against ALL SEVEN guard keys whatever the enable set holds (armReactions): an
	// ill-formed entry, or one reusing a guard's or a sibling's ID, fails construction rather than
	// firing under a name something else already answers to.
	a.builtins = a.buildBuiltins(cfg.Floor, cfg.ContextFillNotice)
	armed, err := armReactions(cfg.Reactions)
	if err != nil {
		return nil, err
	}
	a.armed = armed
	// The live Generation's two lanes, seeded: the observe list the Runner was built from
	// (cfg.Observe), what the first swap's list is compared against (SetReactions), and the sync lane
	// the construction seed names (cfg.Sync — a delegate's is always empty, childCfg). The seeded
	// generation is armed in SetReactions' own order: validated UNSCOPED first, as a swapped-in one
	// would be — so an entry SetReactions refuses fails construction even when its `workspace:` names
	// another root — and only then is its sync lane scoped to this workspace. A refusal fails
	// construction with SetReactions' own error, wrapped as a SeedRefusedError, rather than standing
	// as the lane Generation reports and every read-edit-hand-back swap would be refused over. Both
	// steps are validateSeed — the check ValidateSeed exports — so a Driver that checks the seed
	// first gets exactly the verdict construction would give.
	a.gen.Observe = slices.Clone(cfg.Observe)
	a.gen.Sync = slices.Clone(cfg.Sync)
	scoped, err := validateSeed(a.gen, cfg.WorkspaceDir)
	if err != nil {
		return nil, err
	}
	a.gen.Sync = scoped

	// Fill the context-file cache for this session's first boundary: construction. Every later
	// refill goes through the same seam at a session boundary (contextfiles.go). A delegate is NOT
	// a session boundary: it speaks from its parent's bytes (seeded above from d.handles), so an
	// AGENTS.md edited or deleted mid-delegation never reaches it — and the workspace is not read.
	if d == nil {
		a.reloadContextFiles()
	}
	// Wire the Turn lifecycle owner AFTER the literal so conv points at the Agent's field: a later
	// restoreState value-assigns a.conv, and the pointer keeps that write visible through a.turns.
	// The Agent rides along as the lifecycle's exchangeObserver for the same reason: the lifecycle
	// owns the moment an Exchange ends, the moment a cancelled Turn is rolled back and the moment
	// an Exchange is aborted, the Agent owns what each costs — the undo journal's closing capture
	// (ADR 0074); the context-fill ladder a rollback re-arms (ADR 0077 D4); and the retained
	// delegations an abort restores (ADR 0086 D3).
	a.turns = &turnLifecycle{
		conv:     &a.conv,
		observer: a,
	}
	return a, nil
}

// generationSeed is the live Generation an Agent starts from: the Floor enable set, Bypass, the
// context-fill notice switch and the six ship-off keys, read off the construction Config. The two
// lanes are left empty: buildAgent clones them onto it after the literal and scopes the sync lane.
func generationSeed(cfg domain.Config) domain.Generation {
	return domain.Generation{
		Bypass:                       cfg.Bypass,
		Floor:                        cfg.Floor,
		ContextFillNotice:            cfg.ContextFillNotice,
		StableSystemMessage:          cfg.StableSystemMessage,
		GitToolsNeedRepo:             cfg.GitToolsNeedRepo,
		EmptyRetryLadder:             cfg.EmptyRetryLadder,
		FirstWriteNudge:              cfg.FirstWriteNudge,
		ReasoningOffAfterStall:       cfg.ReasoningOffAfterStall,
		ReasoningOffUntilExchangeEnd: cfg.ReasoningOffUntilExchangeEnd,
	}
}

// exchangeClosed is the Agent's half of the exchangeObserver contract for an Exchange END
// (turnLifecycle.closeExchange): the undo journal's closing capture (closeUndoGroup, agent.go), and
// the workflow finish notes delivered into it are forgotten — the messages carrying them stand, so
// they are never delivered again (an abort put them back first, exchangeAborted) — and so are the
// session-start and compaction advise runs its user messages carried
// (sessionBriefing.exchangeClosed). ctx is the one the closing capture runs under
// (turnLifecycle.closeExchange says which).
func (a *Agent) exchangeClosed(ctx context.Context) {
	a.closeUndoGroup(ctx)
	a.background.forgetDelivered()
	a.briefing.exchangeClosed()
}

// turnRolledBack is the Agent's half of the exchangeObserver contract for a cancelled Turn's
// ROLLBACK (turnLifecycle.end's endCancelled row — a cancel while the reply streamed or during a
// history fold): the context-fill ladder ends its climb (rearmFillNotice, fillnotice.go). The step-
// and token-budget notices need no re-arm: their latch is the note's own presence (stepnotice.go),
// so a note the rollback dropped is simply gone and the re-attempt's result is told again. The
// retained delegations are left as they stand: a Turn rolled back dispatched no delegation, since
// a cancel that reaches a dispatch settles the Turn instead (ADR 0088).
func (a *Agent) turnRolledBack() {
	a.rearmFillNotice()
}

// exchangeAborted is the Agent's half of the exchangeObserver contract for an Exchange's ABORT
// (turnLifecycle.abort): the retained delegations are put back as the Exchange opened
// (retainedDelegates.rollBackExchange, from the copy step's markExchange took at the opening) —
// all but what a background sub_agent child retained or took meanwhile, which that copy was
// written through with (retainPastExchange / takePastExchange) and so stands — and
// the workflow finish notes delivered into it — by its opening message, the Wake that queued it, or
// a TakeWorkflowNotes interjection — are held again (backgroundManager.restoreDelivered), since
// the abort dropped every message that carried them. A note held again may let the Driver's wake
// open an Exchange on it right after the cancel; that is intended (ADR 0089 D3): nobody read it.
// The session-start and compaction runs its opening or overflow bridge took that answered are put
// back the same way (sessionBriefing.exchangeAborted), so the next opening carries their advice
// instead; a run the join reported (timed out, errored, panicked) was dropped there and stays gone.
func (a *Agent) exchangeAborted() {
	a.retained.rollBackExchange()
	a.background.restoreDelivered()
	a.briefing.exchangeAborted()
}

// seedTopLevel gives a top-level Agent the fields it owns afresh — the ones a delegate takes from
// its parent instead (delegation.seed). Empty and per-process, every one of them, because this
// Agent IS the session's root: nothing above it holds an instance to share.
func (a *Agent) seedTopLevel(cfg domain.Config) {
	a.guards = guardsFor(cfg)
	a.dial = dialProvider                                  // the real provider client, until the constructor that took WithDialer says otherwise (New, Resume)
	a.effortDialect = toProviderDialect(cfg.EffortDialect) // the wire shape this server reads an effort intent in, so a Driver that never rebinds still speaks it (ADR 0060, ADR 0031)
	a.delegation = &delegationLatch{}                      // an empty Delegation-target latch: no routing until the host pushes one (ADR 0045)
	a.journal = undo.New()                                 // the per-Exchange undo record (ADR 0051)
	a.snapshotAnnounce = &sync.Mutex{}                     // the tree's announce lock for the undo snapshot's notice pair (preCapture)
	a.consoles = console.New()                             // the engine's live Consoles (ADR 0059)
	a.briefing.snapshot = a.sessionAdviseCaller            // the session briefing's runs call this Agent's handlers, over a Config copy
	a.runIDs = newRunIDMinter(randomRunIDPrefix())         // the run-id minter every delegation in this tree draws from, prefix drawn once for this root
	a.workflowLive = a.background.isLive                   // the tree's workflow liveness is this root's background set
	a.now = time.Now                                       // the request-render clock for the system prompt's {{datetime}}
	a.treeExpiries = &treeSnapshotExpiries{}               // the session's expired-snapshot record, shared by the whole tree (treesnapshot.go)
	a.shortSecretsWarned = &reportedOnce{}                 // the secret sources already reported too short to redact, shared by the whole tree (secretValues)
	a.gitTools = &gitToolsLatch{}                          // the session's git-tools-need-repo decision, undecided until the first request (treesnapshot.go)
	cfg.SecretValues.Bind(a.liveSecretValues)              // the tools' feed of the secret value set answers this root's live set (buildAgent put it in place)
	// The tree's Allow rules, seeded HERE and never by a delegate: a child's Config is a copy of the
	// parent's construction seed, and storing it again would put back rules a SetAllowRules had
	// since replaced.
	treeAllowRules(cfg.Approver).store(cfg.AllowRules)
	// The tree's latch carries THIS root's far-width setter, bound before any child can share the
	// latch, so a routed fallover's re-latch at any depth states its width here (relatch) — and its
	// session-width setter, so a session-seat rehome landed at any depth does too
	// (stateSessionWidth).
	a.delegation.stateWidth = a.stateFarWidth
	a.delegation.setSessionWidth = a.SetParallelAgents
}

// guardsFor is the top-level guardrail bundle cfg asks for: the production breaker, and the
// dangerous-action guard built from cfg.DangerousRules — the shipped ruleset when the field is nil,
// exactly the rules it holds otherwise, so a non-nil empty slice is a guard with no rules (a global
// `remove:` of every shipped id) rather than the shipped set brought back — plus the Project
// config's Tier-1 refusal for cfg.ProjectRoot (projectConfigRule, ADR 0096 §5), which rides beside
// the configured set rather than in it: it is built from the root, so no `dangerous-rules:` entry
// spells or removes it. A delegate never builds its own: it shares this one read-only
// (Guards.ForSubAgent), so the floor cannot be re-derived one level down.
func guardsFor(cfg domain.Config) security.Guards {
	userHome, _ := os.UserHomeDir()
	return guardsUnderHome(cfg, userHome)
}

// guardsUnderHome is guardsFor with the user's home directory named, so a test can hand it a
// linked home: the `write-apogee-control-plane` forced look also matches `<userHome>/.apogee` in
// every absolute spelling apogeeHomeSpellings finds for it (security.WithApogeeHomeSpellings). An
// empty userHome adds no spelling.
func guardsUnderHome(cfg domain.Config, userHome string) security.Guards {
	guards := security.NewDefaultGuards()
	rules := security.DefaultDangerousRules()
	if cfg.DangerousRules != nil {
		rules = security.RulesFromDomain(cfg.DangerousRules)
	}
	if rule, ok := projectConfigRule(cfg); ok {
		rules = append(rules, rule)
	}
	rules = security.WithApogeeHomeSpellings(rules, apogeeHomeSpellings(userHome))
	guards.Dangerous = security.NewDangerousActionGuard(rules)
	return guards
}

// apogeeHomeSpellings is the user's `~/.apogee` under userHome in every absolute spelling the file
// system vouches for: as written, with the home's own links resolved, and with every link resolved
// (realpath.ResolveLenient, so a missing `.apogee` still names where it would be). The guard reads
// no disk, so a dotfiles setup that links `~/.apogee` — or the home — elsewhere reaches it only
// through these. None when userHome is empty.
func apogeeHomeSpellings(userHome string) []string {
	if userHome == "" {
		return nil
	}
	home := filepath.Join(userHome, apogeeHomeDirName)
	var spellings []string
	for _, spelling := range []string{
		home,
		filepath.Join(realpath.ResolveLenient(userHome), apogeeHomeDirName),
		realpath.ResolveLenient(home),
	} {
		if !slices.Contains(spellings, spelling) {
			spellings = append(spellings, spelling)
		}
	}
	return spellings
}

// projectConfigRule is security.ProjectConfigRule for cfg's Project root and workspace, in every
// spelling projectRootPaths finds for them — none when there is no Project root, and none when the
// Project config IS the global config file under another name (the root's `.apogee/` is the apogee
// home or links to it, or its `config.yaml` links to the global one): that file keeps the forced
// look `write-apogee-control-plane` asks, the same skip the host's layered load makes so the global
// file is never layered over itself.
func projectConfigRule(cfg domain.Config) (security.Rule, bool) {
	if isGlobalConfigFile(cfg.ProjectRoot, cfg.ConfigDir) {
		return security.Rule{}, false
	}
	return security.ProjectConfigRule(projectRootPaths(cfg.ProjectRoot, cfg.WorkspaceDir))
}

// projectRootPaths is the Project root root and the workspace in every spelling the file system
// vouches for (realpath.Spellings, which reads the disk), mapped field for field into the value
// the guard — which reads no disk — builds its refusal from (ADR 0096 §5).
func projectRootPaths(root, workspace string) security.ProjectRootPaths {
	spellings := realpath.Spellings(root, workspace)
	return security.ProjectRootPaths{
		Root:          spellings.Root,
		LinkedRoot:    spellings.LinkedRoot,
		FinalRoot:     spellings.FinalRoot,
		Workspace:     spellings.Workspace,
		RealWorkspace: spellings.RealWorkspace,
	}
}

// projectConfigDirName and configFileName spell where a config file lives under a Project root
// and under the apogee home.
const (
	projectConfigDirName = ".apogee"
	configFileName       = "config.yaml"
)

// apogeeHomeDirName is the apogee home's folder in the user's home directory (ADR 0100).
const apogeeHomeDirName = ".apogee"

// isGlobalConfigFile reports whether projectRoot's config is the global config file reached through
// another name: its `.apogee/` is the apogee home at configDir, or its `config.yaml` is the global
// file, each compared as the file system resolves it. Either path empty is no match.
func isGlobalConfigFile(projectRoot, configDir string) bool {
	if projectRoot == "" || configDir == "" {
		return false
	}
	projectDir := filepath.Join(projectRoot, projectConfigDirName)
	return sameFile(projectDir, configDir) ||
		sameFile(filepath.Join(projectDir, configFileName), filepath.Join(configDir, configFileName))
}

// sameFile reports whether a and b both exist and are the same file once every symlink on the
// way is followed.
func sameFile(a, b string) bool {
	aInfo, err := os.Stat(a)
	if err != nil {
		return false
	}
	bInfo, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(aInfo, bInfo)
}

// seed copies the delegation into the Agent under construction — every fact once, before anything
// can observe the child. The order matters in one place: the routed spawn's capture seam is bound
// LAST, after the identity it stamps on WireEvents (depth, run id, spawning call id) is in place, so
// a routed child's events never carry the zero values a top-level Agent would.
func (d *delegation) seed(a *Agent) {
	a.depth = d.depth
	a.callID = d.spawnCallID
	a.runID = d.runID
	a.task = d.task
	a.name = d.name // written bare: the child is unpublished until it is returned, so no reader can race the lock setName takes later
	a.consoleOwner = d.consoleOwner
	a.seatFallback = d.seatFallback
	a.limits = d.limits
	a.effortDialect = d.effortDialect
	a.guards = d.guards
	a.liveMode = d.parentLiveMode
	a.parentSecrets = d.parentSecrets
	a.sharedHandles = d.handles // whole: the parent's dial seam (so a grandchild's routed dial crosses the one the host injected), its clock and bounds, its context files and the tree's latch, journal, consoles, run-id minter, workflow liveness, expired-snapshot record and git-tools decision
	// The child's other structural bound on runaway context: it folds under budget pressure at
	// quiescent TURN boundaries, not only at Exchange boundaries (shouldAutoCompact's S2 guard). A
	// delegation is ONE Exchange from its first Turn to its report, so the boundary the main loop's
	// trigger waits for never arrives for a child — without this its history simply grows until the
	// window is blown. Set on EVERY child, routed or not: it is the child's contract, not a Reaction
	// and not a per-server posture, so there is no key to disagree about.
	a.midExchangeCompaction = true
	d.tap.bind(a)
}

// serialEventSink serializes concurrent Emit calls onto one host EventSink. It is the engine's
// half of the EventSink contract: the loop may emit from several goroutines once a depth-0
// fan-out is running (ADR 0039), and a host that only ever receives a linear stream — the TUI's
// transcript, the bench's tap, a recording sink in a test — must not have to guard itself.
//
// Ordering between concurrent emitters is deliberately unspecified: the mutex makes the stream
// linear and gives each observer a happens-before edge to the previous event, and the events
// themselves carry the identity an observer demultiplexes by (EventBase.RunID).
type serialEventSink struct {
	mu    sync.Mutex
	inner domain.EventSink
}

func (s *serialEventSink) Emit(e domain.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.inner.Emit(e)
}

// Unwrap answers the host sink the seam serializes onto, so a composition root can check the chain
// it built beneath the seam.
func (s *serialEventSink) Unwrap() domain.EventSink { return s.inner }

// SerializeEvents wraps sink in the serializing seam, unless it already IS one. The idempotence
// is what keeps a nested sub-agent on the SAME mutex as its parent: newChildAgent copies the
// parent's Config, so the child's construction sees an already-wrapped sink and re-uses it rather
// than stacking a private, uncontended lock in front of it at every depth.
//
// It is exported for a Driver's composition root that emits an Event for a fact it owns (the MCP
// server lifecycle, ADR 0111 decision 8): the root wraps its sink once, puts the result on
// Config.Events, and emits through the same handle, so its Events share the engine's mutex and the
// host still receives one linear stream. Construction then re-uses that seam rather than stacking
// a second one in front of it.
func SerializeEvents(sink domain.EventSink) domain.EventSink {
	if _, already := sink.(*serialEventSink); already {
		return sink
	}
	return &serialEventSink{inner: sink}
}

// queuedApprover queues concurrent Approve calls onto one host Approver: it takes the single prompt
// slot — "the prompt on the screen" (domain.PromptSlot) — and admits one caller at a time. It is
// the engine's half of the Approver contract, the exact counterpart of serialEventSink's: once a
// depth-0 fan-out is running (ADR 0039), several children can reach an Approval gate at the same
// instant, and a host that has only ever fielded one request at a time must not have to grow a
// queue of its own.
//
// The slot it takes is the one the RUNNING AGENT designates on the call's context, not this
// wrapper's own: a Driver draws one prompt, and an Approval shares that surface with an ask_user
// question raised through the tool seam in internal/tools — by a sibling child until 2026-09-15,
// by the top-level agent alone since (plan 2026-09-14 - 03, item 5 withholds ask_user from every
// child). Queueing approvals only
// against other approvals would leave exactly that pair colliding — one of the two reply channels
// orphaned, its child blocked until the Turn is cancelled — so the queue is kind-blind. The
// wrapper's own slot is the fallback for a seam used outside a running Agent (a unit test, a Driver
// embedding the engine differently), where it is the only prompt surface there is.
//
// Cancelled-while-queued returns exactly what a cancelled visible prompt returns, (deny, ctx.Err()),
// which the caller reads as dispatchCancelled; the deny is the safe verdict for a request nobody
// will ever see, and the cancellation, not the verdict, is what ends the Turn. Why the wait is
// ctx-aware at all, and why the slot is held for the human's whole deliberation, are properties of
// domain.PromptSlot — documented there, where both kinds of prompt inherit them.
//
// The seam is also where the Session's allow-for-session memory lives (approvalCache), for the same
// reason the queue does: it is the one object the WHOLE tree shares, so a memory kept here is the
// Session's rather than one Agent's. It owns every WRITE to that memory — an inner Approver
// answering ApprovalAllowForSession seeds the key on the way back out — and one read of its own,
// the twin re-check below.
type queuedApprover struct {
	slot  *domain.PromptSlot // this seam's own surface; the context's wins where one is designated
	inner domain.Approver
	cache *approvalCache // the Session's allow-for-session memory, shared by the whole agent tree
	rules *allowRuleSet  // the effective Allow rules, shared by the whole agent tree (Agent.SetAllowRules)
}

// Approve takes the prompt slot, re-checks the Session's memory on the far side of the wait, and
// asks the inner Approver.
//
// A gate a BACKGROUND workflow's child or script stage reaches (ADR 0089) takes neither slot: its
// context carries the manager's scope (withBackgroundPrompts, background.go), and the request waits
// in that manager's queue until the Driver takes it up, so it can never land on the prompt the
// conversation is showing. The memory is consulted and written for it all the same.
func (q *queuedApprover) Approve(ctx context.Context, req domain.ApprovalRequest) (domain.ApprovalDecision, error) {
	ask := q.inner.Approve
	if scope, background := backgroundPromptsFrom(ctx); background {
		ask = scope.approve
	} else {
		slot := domain.PromptSlotFor(ctx, q.slot)
		if err := slot.Acquire(ctx); err != nil {
			return domain.ApprovalDeny, err
		}
		defer slot.Release()
	}

	// The TWIN: a request that was queued behind the very prompt whose answer allowed its key.
	// Its caller checked the memory before queueing, when the key was not yet allowed, so without
	// this second check the human would be asked again for something they just allowed — the one
	// duplicate a session-wide memory cannot prevent by reading early alone. Re-checking here, on
	// the far side of the wait, coalesces it away. The caller emits its usual ApprovalEvent for
	// the verdict, which is what leaves a visible trace of the prompt that never appeared.
	if req.CacheKey != "" && q.cache.Allowed(req.CacheKey) {
		return domain.ApprovalAllowForSession, nil
	}

	decision, err := ask(ctx, req)
	// Only an ANSWERED allow-for-session is remembered: an errored call is not a decision (the
	// caller discards the verdict with it), and an empty key is a request whose answer may never be
	// remembered at all — a forced gate, which authorises its own call and nothing later.
	if err == nil && decision == domain.ApprovalAllowForSession && req.CacheKey != "" {
		q.cache.Allow(req.CacheKey)
	}
	return decision, err
}

// queuedApprovals wraps ap in the queueing seam, unless it already IS one. The idempotence keeps a
// nested sub-agent on the SAME wrapper as its parent, exactly as SerializeEvents keeps it on the
// same mutex: newChildAgent copies the parent's Config, so a child re-uses the parent's seam instead
// of stacking a private one at every depth. What actually keeps a whole tree in ONE queue is the
// designated prompt slot, which rides the context a child inherits from its parent
// (domain.WithPromptSlot) and therefore also held for the ask_user questions the children raised —
// no longer reachable since 2026-09-15 (plan 2026-09-14 - 03, item 5): the tool is withheld from
// every sub-agent, so the slot now serialises children's Approvals against the top-level agent's
// own question.
//
// That same idempotence is what gives the tree ONE allow-for-session memory: the cache is created
// here, with the wrapper, so re-using a parent's wrapper re-uses its memory — a child neither
// inherits a copy nor starts empty, it reads and writes the very map its parent does. The tree's
// effective Allow rules ride the wrapper for the same reason (allowRuleSet): created empty here,
// seeded by the top-level Agent alone (seedTopLevel), and swapped by SetAllowRules, so a rule the
// host installs mid-session answers a sub-agent that was already running.
//
// A nil Approver stays nil. "No Approver configured" is a FACT the resolver reads
// (resolutionInput.approverPresent — a Gate with no Approver folds to a Refuse, Resolution D5), so
// wrapping nil into a non-nil forwarder would tell the ladder a human gate exists where none does.
func queuedApprovals(ap domain.Approver) domain.Approver {
	if ap == nil {
		return nil
	}
	if _, already := ap.(*queuedApprover); already {
		return ap
	}
	return &queuedApprover{slot: domain.NewPromptSlot(), inner: ap, cache: &approvalCache{}, rules: &allowRuleSet{}}
}

// resolveTools picks the Agent's tool set: an explicitly injected Config.Tools wins;
// otherwise, when Config.WorkspaceDir is set, the built-in file tools scoped to it (with the
// network/host tools configured from Config — the url-safety policy, the web-search endpoint,
// and the Asker and Presenter delegates); else no tools (the host gave neither, so the Agent
// runs tool-less).
//
// The roster ladder (ADR 0057) applies to the DEFAULT branch alone. An injected Config.Tools is
// the host's own assembly and is returned VERBATIM — before any roster is composed, so neither
// the global `tools.disabled:`/`tools.enabled:` lists nor the bound model's profile axis can
// subtract from a set the host built itself (ADR 0001). That is also why the engine may
// re-compose only what it composed: see composesDefaultRoster.
func resolveTools(cfg domain.Config) *domain.ToolRegistry {
	if cfg.Tools != nil {
		return cfg.Tools
	}
	if cfg.WorkspaceDir != "" {
		return defaultRoster(cfg)
	}
	return nil
}

// defaultRoster assembles the engine's OWN tool set for cfg: the build's menu scoped to the
// workspace and configured from Config, with the roster ladder applied over it (profile > global >
// build default — tools.DefaultToolsWithHost). It is one function rather than a line inside
// resolveTools because a model switch RE-runs it: the roster is a per-model binding, so the same
// assembly answers "which tools does this Agent start with" and "which tools does it have now that
// another model is bound", exactly as processing.ParserFor answers the parse seam's version of both
// (applyProfile). Startup and switch therefore cannot disagree about what a roster means.
//
// The Config → HostTools translation is tools.HostToolsOf — the one composer the composition root's
// MCP-aware assembly shares, so no host policy can apply on one path and not the other. The engine
// passes seatChoice and subAgentContext false: `sub-agents-choice:` and `sub-agents-context:` shape
// the sub_agent schema a Driver publishes, and Config carries no field for either because the engine
// reads no config of its own (ADR 0031). It
// passes offersBackground from Config.OffersBackground, the embedder's opt-in: only a Driver with a
// conversation to go on offers background workflows (ADR 0089 D1), so the field defaults to false
// and the facade's own roster — the one a headless run or a daemon firing gets — publishes no
// `background` on fan_out and no workflow tool unless the embedder set it. Because a rebind re-runs
// this function over the same cfg (applyRoster), the opt-in outlives a model switch.
func defaultRoster(cfg domain.Config) *domain.ToolRegistry {
	return tools.NewDefaultRegistryWithHost(cfg.WorkspaceDir, tools.HostToolsOf(cfg, false, false, cfg.OffersBackground))
}

// composesDefaultRoster reports whether the tool set an Agent built from cfg is the engine's OWN
// assembly — the default registry above — rather than a set the host handed over. It is the line
// between the two tool doors, and it is what makes the roster safe to re-compose at a rebind:
//
//   - an injected Config.Tools is the host's authority verbatim (ADR 0001, ADR 0057's stated
//     bound), so the engine never rebuilds under it — a model switch leaves it exactly as it is;
//   - a set installed mid-session through SwapTools is the host's assembly too (ADR 0037 binding
//     F, MCP tools folded in and all), so taking that door clears the flag on the Agent;
//   - and a tool-less Agent (no workspace, no injected set) has no roster to compose at all.
//
// Only the remaining case — the engine composed the set from the build's menu — may be re-composed
// when the bound model's roster axis changes, because only there does the engine hold every fact
// the assembly needs. The one exception on the host side is a Server fallback rehome under a host
// that injected its set WITH a builder (Config.ToolsForRoster): there the host, not the engine,
// rebuilds its own assembly under the fallback's roster (hostRoster; ADR 0057 bounds, amended
// 2026-11-02), so the engine still composes nothing over a host set.
func composesDefaultRoster(cfg domain.Config) bool {
	return cfg.Tools == nil && cfg.WorkspaceDir != ""
}

// resumeAgent rebuilds an Agent from snap, then restores its loop state through the shared
// restoreSnapshot path — which rejects a snapshot newer than this build understands
// (ErrSessionVersion) before decoding the conversation. cfg supplies the live delegates afresh
// (ADR 0001); only the serializable conversation comes from snap.
func resumeAgent(cfg domain.Config, snap domain.Session, up provider.Responder) (*Agent, error) {
	a, err := newAgent(cfg, up)
	if err != nil {
		return nil, err
	}
	if err := a.restoreSnapshot(snap); err != nil {
		return nil, err
	}
	return a, nil
}

// wireTap is the Inspector's capture seam: the provider observer that turns the raw bytes of one
// Upstream round-trip into a domain.WireEvent on the emitting Agent's EventSink. It exists as a
// bindable object rather than a plain closure because of an ordering fact — a provider.Client's
// observer is fixed by an Option at construction, while the Agent whose identity stamps the events
// is built FROM that client. So the tap is created first, installed on the client, and pointed at
// the Agent (bind) the moment it exists; the window between the two is closed before any caller
// can Step, and observe answers a nil binding by capturing nothing rather than by panicking.
//
// One tap serves one CLIENT, and a client is shared by an Agent and its unrouted sub-agents — so a
// delegated call made over the parent's connection is stamped with the parent's identity, which is
// the honest fact about a shared connection. A ROUTED spawn (ADR 0045) builds a client of its own
// and therefore gets a tap of its own, stamped at the child's depth and spawning call id.
//
// observe runs on whichever goroutine streams over the client, and a background workflow's
// unrouted children stream over the session's (backgroundHost) while the conversation Steps and
// the idle-only mutators replace the bound Agent's Config whole. So observe reads no live Agent
// state: bind snapshots what it needs (wireBinding) and publishes it atomically, and the one value
// that moves after bind, the Turn, is read from the counter's atomic mirror
// (turnLifecycle.publishedIndex). A background child's record therefore carries the Turn index the
// conversation stands on when the record is observed (domain.WireEvent).
type wireTap struct {
	bound atomic.Pointer[wireBinding]
}

// wireBinding is what observe needs from the Agent a tap is bound to, captured by bind: the sink
// and the Agent's identity are fixed for its life, so a copy of them is the live value, and turn
// reads the Agent's published Turn index rather than the counter the loop writes.
type wireBinding struct {
	events domain.EventSink
	base   domain.EventBase // the Agent's depth, spawning call id and run id; Turn is stamped per record
	turn   func() int
}

// dialOptions composes the provider Options every dial in the engine crosses with: the wire the
// Config names for the server about to be dialled (provider.WithWire over provider.WireFor, so an
// unnamed wire folds to openai and the Client never speaks a protocol it does not have — ADR 0078),
// the silence bound the Config states for a streamed reply from that server
// (provider.WithStreamIdleTimeout over cfg.StreamIdleTimeout — always, so a zero field disables the
// cut rather than leaving the Client on its own default), the server entry's `request-extra:` passthrough (provider.WithRequestExtra
// over cfg.RequestExtra, ADR 0085 — always, since "" merges nothing and sends the codec's bytes;
// this is the engine's single producer of that Option), the path the server's standard API hangs
// off (provider.WithAPIPrefix over cfg.APIPrefix — always, since "" is the Client's own `/v1` and
// `/` its no-prefix, so the field is forwarded as written), the server's identity for attempt
// measurement (provider.WithServerIdentity over cfg.ServerName and cfg.Endpoint, ADR 0085 — always,
// so every Client the engine dials yields a DeltaAttempt per HTTP attempt, the one producer of that
// Option too), and, only when cfg.Inspector asks for
// it, the Inspector's wire observer (armWireCapture). It is called at every dial site — New, Resume, SwitchUpstream and the routed
// spawn — with the Config of the Agent that will speak over the connection, which is what keeps
// the wire a per-server fact: a switch dials the arrived-at server's wire, a routed child its
// target's, and neither inherits the departed or parent server's protocol. The silence bound rides
// every one of them too, and is a per-server fact on the same terms (ADR 0082 Decision 1, amended):
// its value is the bound server's window — the one a switch or a routed target stated, else the
// one the Config already held.
func dialOptions(cfg domain.Config) ([]provider.Option, *wireTap) {
	capture, tap := armWireCapture(cfg)
	opts := []provider.Option{
		provider.WithWire(provider.WireFor(cfg.Wire)),
		provider.WithStreamIdleTimeout(cfg.StreamIdleTimeout),
		provider.WithRequestExtra(cfg.RequestExtra),
		provider.WithAPIPrefix(cfg.APIPrefix),
		provider.WithServerIdentity(cfg.ServerName, cfg.Endpoint),
	}
	return append(opts, capture...), tap
}

// armWireCapture returns the provider Options that arm the Inspector for an Agent about to be
// constructed from cfg, together with the tap the caller must bind to it. A cfg that does not ask
// for the Inspector arms nothing and returns (nil, nil): no observer reaches the Client, so its
// capture paths stay dead and the session is byte-identical to one built before the key existed.
// bind on the nil tap is a no-op, so a caller needs no branch of its own.
func armWireCapture(cfg domain.Config) ([]provider.Option, *wireTap) {
	if !cfg.Inspector {
		return nil, nil
	}
	t := &wireTap{}
	return []provider.Option{provider.WithWireObserver(t.observe)}, t
}

// bind points the tap at the Agent whose identity stamps its events. It is a no-op on a nil tap —
// the shape armWireCapture returns when the Inspector is disarmed.
func (t *wireTap) bind(a *Agent) {
	if t == nil {
		return
	}
	t.bound.Store(&wireBinding{events: a.cfg.Events, base: a.base(0), turn: a.publishedTurn})
}

// publishedTurn is the Agent's Turn index as the wire tap may read it from any goroutine: the
// atomic mirror setIndex writes beside the counter. The a.turns pointer itself is written once,
// at construction, before the Agent's client can carry a call.
func (a *Agent) publishedTurn() int {
	return int(a.turns.publishedIndex.Load())
}

// observe is the provider.WireRecord callback: one record becomes one WireEvent on the bound
// Agent's sink, stamped with that Agent's published Turn, nesting depth and spawning call id — the
// same EventBase every other Event it emits carries, read from the binding and never from the Agent. The payload is carried as text; it is the
// Client's own buffer, which the contract on provider.WireRecord permits keeping, and the string
// conversion copies it anyway.
//
// An unbound tap captures nothing: bind publishes atomically, so a record observed before it lands
// — the construction window described on wireTap, where no call has been made yet — has no Agent to
// be stamped for, nothing to report and no reason to fail.
func (t *wireTap) observe(rec provider.WireRecord) {
	b := t.bound.Load()
	if b == nil {
		return
	}
	base := b.base
	base.Turn = b.turn()
	b.events.Emit(domain.WireEvent{
		EventBase: base,
		Direction: string(rec.Direction),
		Payload:   string(rec.Payload),
	})
}

// validateConfig enforces the minimum construction surface (Config: Endpoint and Events).
// Events is load-bearing — the loop emits through it; Endpoint is validated here for an honest
// contract even when a test injects a fake responder that ignores it (the real provider dials it).
//
// Model is deliberately NOT required: a host may construct before it knows which model the
// Upstream serves and bind it later through Rebind (ADR 0024) — that is what lets the TUI paint
// instantly against a server that is still starting. The requirement did not vanish, it moved to
// where it is actually load-bearing: Submit refuses with errNoModelBound while nothing is bound,
// so a model-less request can never reach the wire.
func validateConfig(cfg domain.Config) error {
	if cfg.Events == nil {
		return errMissingEvents
	}
	if cfg.Endpoint == "" {
		return errMissingEndpoint
	}
	return nil
}

// applyConstructionSeed is New's and Resume's last step before the announcement: it installs the
// construction seed's handles in their one fixed order — the undo journal, then the delegation seat,
// then the delegation target. The seat comes before the target because the seat's door forgets the
// far width a target states (SetDelegationSeat), so a seed carrying both leaves the target's width
// as the one the model is told. An Option not given leaves construction's own default standing. The
// seed's sync lane is not here: buildAgent armed it, with the Generation it belongs to.
func (a *Agent) applyConstructionSeed(o constructOptions) {
	a.SetJournal(o.journal, o.undoNote)
	if o.seat != nil {
		a.SetDelegationSeat(o.seat)
	}
	if o.target != nil {
		a.SetDelegationTarget(o.target)
	}
}

// announceSessionStart is one Session boundary's announcement, made exactly once per boundary: each
// boundary's own call site makes this one call. Only the top-level Agent announces — a delegate
// starts no session. It hands the session briefing (sessionBriefing.boundaryArmed, briefing.go) the
// boundary's armed session-started entries: the briefing discards the compaction lane's runs — the
// history they would re-brief is gone with the boundary —, starts the boundary's
// session-start advise runs in the background, each under its own deadline (syncTimeout), and
// hands the session-started notice to the observe Runner (Config.ObserveRunner.SessionStarted)
// when the Agent holds one; the advise lane is the engine's own, so it starts with or without a
// Runner.
//
// The briefing also opens the boundary's pre-first-prompt window over both lanes — the advise runs
// it started and the session-started entries of the observe list the Runner holds — so an entry a
// later live swap arms before the first user message runs once for this session (fireNewlyArmed),
// and one the boundary already ran never runs again. It holds swapMu across all of it, so a swap is
// wholly before the announcement — and run by it — or wholly after, and read against its fired-id
// set.
func (a *Agent) announceSessionStart(start domain.SessionStart) {
	if a.isDelegate() {
		return
	}
	a.swapMu.Lock()
	defer a.swapMu.Unlock()
	a.briefing.boundaryArmed(start, a.turns.index, a.sessionStartedArmed()) // background-only: the boundary never waits on an advise handler
}
