package main

// The composition proper: runRoot, the four phases it walks, the wiring those phases fill in, the
// state-root resolution behind them, the narrow surfaces its seam files share and the process-wide
// seams onto the host that every Driver — not just this one — builds from. Everything else
// the wiring owns lives in a wire_<seam>.go beside it (ADR 0043: a composition root splits by seam
// once it outgrows one file).
//
// The phases, in the order runRoot walks them:
//
//   - wire_boot.go — the host facilities one run owns before a session exists (skills, Bridge,
//     presentation ladder, and the Driver host's Confiner and stats recorder — driverhost.go), the
//     base [apogee.Config] built from them, and what this host's confinement posture says for itself
//     on stderr.
//   - wire_live.go — the live-session assembly: the MCP connections, the tool registry, the
//     retired-roll notices, the session store, the engine and Upstream holders and the bind
//     that fills them, the live-settings holder, the config watcher, and the out-of-band work.
//   - wire_verbs.go — the composition root's own verbs: the rebind, the beat wrapper, and the three
//     ways a session arrives on or records an Upstream.
//   - wire_options.go — the projection of all of it onto [tui.Options], the renderer's whole view.
//
// The seams those phases build, each split off by concern:
//
//   - wire_settings.go — the live `settings` holder and the dispatcher a committed /settings key is
//     applied through, plus the per-model re-resolution a heartbeat rebind drives.
//   - wire_tools.go — the live tool registry and the builders that assemble one (built-ins plus
//     MCP).
//   - wire_mcp.go — the connected MCP sessions, one per server, and the per-server reconnect that
//     moves a session onto another set of servers (adr-0037-amend-1107).
//   - wire_present.go — the presentation ladder this host can walk, and the holder that rebuilds it
//     and re-installs it on the presenter.
//   - wire_session.go — the session-persistence host, and the resume resolution a --resume/--continue
//     start goes through. (Prompt recall has no host here: its seam is the gate in
//     promptrecall.go.)
//   - promptrecall.go — the `prompt-recall:` switch over the workspace-bound recall store.
//   - wire_engine.go — Agent construction through the public surface, and the late-bound
//     [tui.Engine] that stands in until a server is picked.
//   - wire_firing.go — the one construction surface every unattended run is composed through, so
//     that `apogee headless`, the daemon's schedules and the `/schedule` picker raise a Firing from
//     one shape rather than three that drift, plus the per-model rebind notices it hands back.
//   - wire_server.go — the entry a startup selection collapses to, the one step that binds any entry
//     to a session, and the config-change wait the reload chain parks on.
//   - driverhost.go — the Driver host: the process-scope steps every Driver takes at start-up, over
//     this file's roots and sweeps — roots and the scratch sweep, the Confiner, the stats recorder,
//     the session store with its share warning and sweeps, and their one teardown
//     (adr-0083-amend-1123).
//
// The tests mirror that split (S-1): wire_boot_test.go, wire_engine_test.go, wire_live_test.go,
// wire_server_test.go, wire_session_test.go, wire_settings_test.go, wire_tools_test.go and
// wire_verbs_test.go cover wire.go and the twelve wire_ files above, over the doubles and fixtures
// they share in wire_helpers_test.go; the Driver host is pinned in driverhost_test.go, the Firing
// composer at its own construction site instead, in wire_firing_test.go, and the options
// projection has no file of its own — it is exercised through the seams it projects
// (wire_boot_test.go, wire_settings_test.go, settingsrows_test.go).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/filewatch"
	"github.com/airiclenz/apogee/internal/mcp"
	"github.com/airiclenz/apogee/internal/probe"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/run"
	"github.com/airiclenz/apogee/internal/schedule"
	"github.com/airiclenz/apogee/internal/scheme"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/skills"
	"github.com/airiclenz/apogee/internal/snapshot"
	"github.com/airiclenz/apogee/internal/tui"
)

// Compile-time proof that the public Agent satisfies the TUI's narrow engine seam
// (phase-2 detail plan §3 C5): cmd dogfoods apogee.New, and *apogee.Agent (= *agent.Agent)
// is exactly what internal/tui drives — without internal/tui ever importing the root path.
var _ tui.Engine = (*apogee.Agent)(nil)

// ----------------------------------------------------------------------------
// The boot's dependencies
// ----------------------------------------------------------------------------

// rootDeps is what the TUI's boot takes from its host rather than deciding for itself: the runner
// a Firing raised inside the session is handed to, and the constructor of the confinement backend
// the session is fenced by — the same two facts, for the same reason, as headlessDeps (headless.go)
// and daemonDeps (daemonfire.go): both are properties of the MACHINE and the PROCESS the session
// happens to run in — a kernel with landlock or without it, and every posture decision read off
// the backend is a decision about exactly that — so a driven run injects them through
// newRootCommandWith rather than swapping a seam under the whole package. A test dictates the
// capability matrix through the constructor and asserts the verdict, which is how the three
// confinement sentences a host says for itself (probe.DegradedNotice, probe.ResidualNotice, the
// unattended Auto refusal) are drivable on every host, in both directions.
//
// A nil field is the production value, resolved where it is used and never at construction: a nil
// runner leaves rootWiring.runner nil and raise runs the Firing through run.Once; a nil confiner
// builds the backend through the production constructor when openDriverHost gets there.
type rootDeps struct {
	// runner is what a Firing raised inside this session runs through (firingInputs.runner).
	runner func(context.Context, run.Spec) (run.Result, error)
	// confiner builds this host's confinement backend, once per run.
	confiner func() apogee.Confiner
	// mcpLogin is the terminal, TTY check and authorization-server client the startup login of an
	// `auth: oauth` MCP server runs over (mcp_cmd.go); its zero value is this process's own.
	mcpLogin mcpLoginDeps
	// delegationNoticeDebounce is the notice debounce the Sub-agent server's routing runs on
	// (delegationWiring.noticeDebounce); zero is the production delegationNoticeDebounce. A driven
	// test shortens it to watch the debounce run out in seconds rather than a whole heartbeat.Interval.
	delegationNoticeDebounce time.Duration
}

// ----------------------------------------------------------------------------
// Root command body
// ----------------------------------------------------------------------------

// runRoot is the root command's body: parse the mode, resolve the state roots, build a
// Config, construct (or resume) the Agent through the public surface, and launch the UI.
// Each of those is a named phase over one wiring, and this is the whole sequence. The runner and
// the confinement backend are the production ones, and the Project config offers nothing;
// runRootWith is the same body with all three stated.
func runRoot(ctx context.Context, opts config.Options, launch launcher) error {
	return runRootWith(ctx, opts, config.ProjectOffer{}, launch, rootDeps{})
}

// runRootWith is runRoot with the Project config's offer the resolution of opts returned beside
// them (config.ApplyConfigOffer), and the host's runner and Confiner constructor stated by the
// caller (rootDeps). Zero deps resolve to the production values; a driven run hands its own through
// newRootCommandWith.
func runRootWith(ctx context.Context, opts config.Options, offer config.ProjectOffer, launch launcher,
	deps rootDeps) error {
	mode, err := domain.ParseMode(opts.Mode)
	if err != nil {
		return err
	}

	// The Driver host (driverhost.go): the roots this run lives in, its Project root the one the
	// config source names, the startup scratch sweep — stale per-session scratch dirs go before this
	// run's own is created (wireSession) — the confinement backend and the stats recorder. The
	// config source is recorded on opts (a resolution has already recorded it; a hand-built opts
	// takes the one walked here), so every later re-read of this session reads the files the boot
	// read.
	boot, err := openDriverHost(opts, true, deps.confiner)
	if err != nil {
		return err
	}
	opts.Files = boot.files

	// The facilities this run owns for its whole life, and — in one defer, before the first
	// fallible step — the teardown for everything the phases below reach (wire_boot.go), the host's
	// among them.
	w := newRootWiringOn(opts, mode, boot, deps)
	w.offer = offer
	defer w.close()

	// The base Config the session is constructed from, and the sentences this host's confinement
	// posture owes the user while stderr is still a safe place to write (wire_boot.go).
	if err := w.resolveConfig(); err != nil {
		return err
	}
	w.announceConfinement()

	// What this run does about a plaintext `api-key:` in the config file (keymigrate.go, ADR 0047):
	// raise the migration offer where the machine has a store that can complete the move, or say on
	// stderr what can be done by hand where it has not. It goes here, beside the confinement
	// sentences, because it is the same kind of thing — a start-up fact about the human's own
	// machine, told while stderr is still a safe place to write.
	// probeKeyStore is a package-level var (keymigrate.go), so a test driving this whole root can
	// swap it for a fake store and assert the offer on any machine.
	w.prepareKeyMigration(probeKeyStore, os.Stderr)
	// And the other start-up question about this file: a `servers:` entry still carrying ADR 0045's
	// retired `sub-agents: true` flag, which the root `sub-agents-server:` key replaced (keymigrate.go).
	// It writes nothing here — it only records what the renderer may offer.
	w.prepareSubAgentsMigration()

	// The running session: connections, registry, holders, hosts, and the one bind that fills
	// them (wire_live.go).
	if err := w.wireSession(ctx); err != nil {
		return err
	}

	// And the launch: the engine seam, the Bridge the program late-binds to, and the projection of
	// everything above onto the renderer's Options (wire_options.go).
	err = launch(ctx, w.engine, w.bridge, w.options())
	// Once the alternate screen is torn down, point the user at how to pick this session back up.
	// ActiveID is non-empty exactly when there is a resumable session — a resumed one, or a fresh
	// one that reached at least one Turn (an empty conversation is never written).
	if w.host.ActiveID() != "" {
		_, _ = fmt.Fprintln(os.Stdout, "Session saved · resume with: apogee --continue   (or /sessions inside apogee)")
	}
	return err
}

// rootWiring is what runRoot assembles: one value carrying everything the phases wire, so a phase
// can be a named function rather than another two hundred lines of one. It is deliberately a
// STRUCT and not a set of closures over locals, because the teardown is the delicate part — the
// holders below used to be closed by six inline defers, and close() ends exactly the same things in
// exactly the same order, skipping whatever a failed startup never reached.
//
// Nothing outside this file's own phases touches it: the renderer is handed seams (wire_options.go),
// never the wiring.
type rootWiring struct {
	// The launch snapshot and what runRoot resolved from it before anything was built. offer is the
	// Project config's offer the launch resolution returned beside opts (config.ApplyConfigOffer):
	// the proposed and rejected entries opts does not carry, which the adoption pane asks about at
	// start-up and the `/settings` rows count.
	opts  config.Options
	offer config.ProjectOffer
	mode  apogee.Mode
	roots stateRoots

	// The boot phase (wire_boot.go): the facilities one run owns, and the Config built from them.
	// keys is this run's ONE key resolver: every seam that needs a server entry's API key asks it,
	// so an entry whose key comes from a command or a variable pays for that source once per
	// session however many seams read it (config.KeyResolver).
	keys          *config.KeyResolver
	skillProvider *skills.Provider
	// The start-up key migration (keymigrate.go): the machine's secret store, when it has one this
	// run can complete a move into, and the offer the renderer raises over it. Both stay zero on a
	// config that names no plaintext key — the store is not even probed then — and the nil store is
	// what leaves the two migration seams unwired.
	secrets  secretStore
	keyOffer tui.KeyMigrationOffer
	// The start-up sub-agents-flag migration (keymigrate.go): the `servers:` entries whose block
	// still spells ADR 0045's retired `sub-agents: true`. Empty on every config written since the
	// root key replaced it, which is what leaves that offer's seam unwired too.
	subAgentsFlagged []string

	bridge       *tui.Bridge
	presentation *livePresentation
	// boot is the Driver host this run was opened on (openDriverHost): the roots, the confinement
	// backend and the stats recorder below are its, it opens the session store (wireSession), and
	// close tears its backend down.
	boot     *driverHost
	confiner domain.Confiner
	// runner is what a Firing raised inside this session is handed to once its gates have passed —
	// the boot's half of rootDeps, held so the `/schedule` wiring can read it where it composes its
	// firingInputs. nil is the production value, resolved by raise when the Firing is raised.
	runner func(context.Context, run.Spec) (run.Result, error)
	// mcpLogin is the boot's other half of rootDeps the session reads later: what the startup login
	// of an `auth: oauth` MCP server talks through (mcpStartupDial).
	mcpLogin mcpLoginDeps
	// delegationNoticeDebounce is rootDeps' notice debounce, held until the Sub-agent server's
	// routing is wired (wireSession); zero leaves the production value.
	delegationNoticeDebounce time.Duration
	// reactionHost is this session's Reaction host (ADR 0073, reactions.Host): its observe lane,
	// whose Runner is the observe-only decorator installed as Config.Events over the Bridge's own
	// sink, so every engine Event reaches the renderer first and whatever the `reactions:` list
	// subscribes to is fired off the engine's path afterwards. It is built in resolveConfig — before
	// the Config that carries it — and it is the ONE host this session has; a Firing raised inside
	// the session composes its own (wire_firing.go). wireSession binds its MCP half to the resolver
	// over the live MCP set once that set is dialled (adr-0076-amend-1029).
	reactionHost *reactions.Host
	// stats is this session's per-server stats recorder (ADR 0085): the Driver sink that appends
	// every UpstreamAttemptEvent to ~/.apogee/server-stats.jsonl while `server-stats:` is on. It
	// decorates the Reaction host's Runner as Config.Events, and the `/settings` row opens or stops
	// it live.
	stats *statsRecorder
	// recall is the renderer's prompt-recall seam: this workspace's recall store behind the
	// `prompt-recall:` switch, which the `/settings` row flips live.
	recall *recallGate
	// events is the outermost sink of Config.Events, over stats: the live Event journal's (ADR 0103),
	// which the session host points at the active record's journal (sessionHost.attachEventJournal).
	events *liveJournalSink
	// namer names an unnamed delegation out of band on the child's own Upstream (ADR 0068). It is
	// held rather than left inside cfg because the `auto-title:` gate on it is live: the renderer
	// flips it through tui.Options.OnAutoTitle when the pane or the file moves the key, long after
	// the engine captured the namer off the Config (naming.go).
	namer *delegationNamer
	cfg   apogee.Config

	// The live session (wire_live.go). The tool registry is folded onto
	// cfg above rather than held here — the engine reads it off the Config it is built from.
	mcpSet        *liveMCP
	toolSet       *liveTools
	store         *session.Store
	resumed       *session.Record
	watch         *tui.LiveSession
	engine        *lateEngine
	host          *sessionHost
	holder        *upstreamHolder
	caps          *parallelAgentsCap
	hints         hintObserver
	delegation    *delegationWiring
	binder        serverBinder
	live          *liveSettings
	externalEdits *externalEdit
	configWatch   *filewatch.Watcher
	projectWatch  *filewatch.Watcher
	adoptionWatch *filewatch.Watcher
	// reloadWake is the re-read cue the engine pokes when an adopted repo reaction's pinned files
	// moved (apogee.Config.PinMoved); the renderer's config wait selects on it beside the watchers.
	reloadWake reloadWake
	// readFile reads every file an Adoption act's loads read — the held check and the next Snapshot
	// (project.Answer, project.Load; fileReader). Nil reads the disk; a test counts the act's layered
	// resolutions through it.
	readFile      func(string) ([]byte, error)
	mover         sessionMover
	launcherPath  *launcherPath
	launcherSeams launcherWiring
	titles        titleWiring
	gate          *idleGate
	upstream      *upstreamLatch
	schedules     *schedule.Scheduler
	// fallback is the session seat's Server fallback resolver (ADR 0105), shared by the engine
	// holder it seeds and the mover that rearms and follows it.
	fallback *sessionFallback

	// The resolved `ui.color-scheme:` palette and whatever the resolve complained about.
	colorScheme         scheme.Scheme
	colorSchemeWarnings []string

	// What announce printed on stderr before the alternate screen opened, in print order, each with
	// its loudness and any transcript wording of its own, for the TUI to repeat
	// (tui.Options.StartupNotices).
	startupNotices []tui.Notice
}

// close ends the run: every facility this wiring opened, in the reverse of the order it was opened,
// and only the ones that were actually reached. It is the single deferred call runRoot registers
// before its first fallible step, which is what makes a failure half way down the assembly tear
// down precisely what the six inline defers it replaces used to tear down at that same line.
func (w *rootWiring) close() {
	// A TUI-hosted Schedule dies with the TUI — the honest v1 promise (ADR 0033): Close takes every
	// Schedule off the clock, cancels the context its Firings run under and joins their goroutines,
	// so nothing this session started outlives the alternate screen. It goes first, BEFORE the
	// Agent's own Close: the firings let go of the process while everything they were composed from
	// still stands.
	if w.schedules != nil {
		w.schedules.Close()
	}

	// The config watchers end next, for the schedules' reason: the poll stops while everything it
	// reported into is still standing. Stop waits for the poll goroutine and closes the channel
	// behind it, so the wait the renderer parks on returns rather than leaking, and nothing the
	// assembly let go of outlives runRoot.
	if w.configWatch != nil {
		w.configWatch.Stop()
	}
	if w.projectWatch != nil {
		w.projectWatch.Stop()
	}
	if w.adoptionWatch != nil {
		w.adoptionWatch.Stop()
	}

	// The Reactions go after the Firings and BEFORE the engine, for the Firings' own reason: a
	// Reaction is still holding an event this session produced, and it finishes it while everything it
	// was composed from still stands. The grace is reactions.CloseGrace, the one every root gives
	// (ADR 0073 §7), and what is still running when it expires is killed — a wedged script may not
	// hold the alternate screen down. A Reaction killed at the deadline is reported by Close's error,
	// which there is nowhere left to say: stderr belongs to the shell again the moment the TUI tears
	// down, and the run is over either way.
	if w.reactionHost != nil {
		_ = w.reactionHost.Close()
	}

	// The stats recorder stops beside the Reactions, before the engine: nothing this session
	// measures after this point is recorded. It holds no file open, so stopping is the whole close.
	w.stats.close()

	if w.engine != nil {
		_ = w.engine.Close()
	}

	// The session's live-instance hold goes AFTER the engine: the record stays this run's until
	// nothing here can write it any more, and is free to resume elsewhere the moment that is true.
	if w.host != nil {
		w.host.Close()
	}

	// Whatever set of MCP connections the holder is on NOW — which after a mid-session reconnect is
	// not the set startup dialled — with every dial still in flight cancelled and joined first, and
	// every close already queued off the loop waited for (ADR 0109 decision 10).
	if w.mcpSet != nil {
		_ = w.mcpSet.close()
	}

	// A backend that mutated the machine to build its box has to put it back. Only the
	// Windows token backend does: it expresses the box's writable half as a mandatory label
	// on the disk and reverts it here (ADR 0020 §2), through the Driver host's close, which also
	// stops the stats recorder again (already stopped above, so that half is a no-op here).
	// A teardown that could not put the disk back is the ONE confinement failure with no other
	// surface: the session is ending, the TUI is gone, and the labels are still there. Discarding
	// it would leave the user with a silently mutated disk, so it goes to stderr naming the
	// journal that survived the failure and ADR 0020 §2's manual remedy (the wording lives in
	// internal/platform beside the host report's, so both read the same). The host hands that
	// sentence back rather than printing it: the stream it goes on is this Driver's to choose.
	if notice := w.boot.close(); notice != "" {
		fmt.Fprintln(os.Stderr, notice)
	}

	// The doc server's listener is owned by the app: it binds lazily on the first served
	// presentation and closes with the session, like the MCP connections and the Agent above.
	// Closing through the holder closes whichever server is current, which after a `present.port`
	// edit is not the one this session started with.
	if w.presentation != nil {
		w.presentation.close()
	}
}

// ----------------------------------------------------------------------------
// The live-apply seams (the composition root's half of ADR 0037)
// ----------------------------------------------------------------------------
//
// The narrow surfaces a committed `/settings` key is applied through, and the two boundary sentences
// the rows carry back, held here because more than one seam file reads them. The dispatcher itself
// and the holders it moves live in wire_settings.go, wire_tools.go, wire_mcp.go and wire_present.go
// (ADR 0043: a composition root splits by seam).

// settingsEngine is the engine surface the live-apply dispatcher drives: the anytime-safe mutator
// class of ADR 0037 decision 2 — one mutex, one field, consumed at a boundary the loop crosses
// constantly, so a call is safe while a Step runs — plus the two idle-only mutators a settings edit
// reaches directly: SwapTools, the single door for a tool-set change (binding F), and SetProfile, the
// single door for a dialect change. Nothing else: the third idle-only door, Rebind, is driven through
// the rebind verb rather than from here, because a rebind is a per-MODEL resolution the heartbeat
// also drives. It is an interface rather than the holder itself so the dispatcher can be
// exercised against a spy with no Agent behind it, the narrowing every seam this file hands the
// renderer already follows.
type settingsEngine interface {
	SetMode(apogee.Mode)
	SetCompactionEnabled(bool)
	SetPruneToolResults(bool)
	// SetReactions installs one Generation — the Floor enable set, Bypass and the user-origin observe
	// and sync lists — across the engine and the Reaction Runner at once (ADR 0076 A8). It is the ONE
	// door the whole Reaction surface moves through, and the only one here that can fail: the engine
	// refuses a Generation it will not arm (Agent.SetReactions) and the Runner a list it cannot, and
	// either refusal is the settings row's sentence.
	SetReactions(apogee.Generation) error
	// SetAllowRules installs the effective Allow rules on the whole agent tree (ADR 0096): the set a
	// re-read of either config file or an adoption answer resolves to.
	SetAllowRules([]apogee.AllowRule)
	SetContextFiles(enable bool, names []string)
	SwapTools(*apogee.ToolRegistry) error
	// CanSwapTools answers what SwapTools would answer about the boundary now, without swapping: nil
	// when a swap would be taken, the idle-only refusal while a Step runs or an Exchange is open. An
	// MCP commit asks it before rebuilding (rootWiring.CommitMCP), so a busy engine costs no rebuild.
	CanSwapTools() error
	SetProfile(apogee.ModelProfile) error
}

// settingsSkills is the skill-catalogue surface the dispatcher drives, narrowed off *skills.Provider
// for settingsEngine's reason. Re-pointing and re-scanning are one act — SetSources, then Reload —
// because the Provider deliberately keeps serving the catalogue it has until someone asks for a
// fresh one. Sources is the read half of that act: two independent keys gate the sources
// (`use-project-skills`, `use-shipped-skills`), so an apply changes ONE field of the value already
// installed rather than composing a fresh literal that would zero the other key's.
type settingsSkills interface {
	Sources() skills.Sources
	SetSources(skills.Sources)
	Reload() error
}

// mcpSession is one server's connected-MCP surface liveMCP drives: the tools the server advertises,
// whether the connect skipped it for a moved pin (reported as the server's failed dial), whether its
// discovery cut the tool list short (a clause on the server's landed note, mcpLanded), the switch
// that refuses every one of its tools at once while the session stays open (Retire — a removal or a
// deny takes effect on the keystroke, ADR 0109 decision 5), and the teardown that ends the connection,
// run off the Update loop, and the signal that the connection ended on its own (Lost, closed once and
// never by Retire or Close, with LostCause never nil once it has). *mcp.Client over one server is the
// only implementation that ships — it is an interface for settingsEngine's reason, so the lifecycle's
// ORDER (dial, swap, close, loss) is exercisable against a fake without a server process behind it.
type mcpSession interface {
	Tools() []apogee.Tool
	Skipped() []mcp.Denied
	Truncated() []mcp.Truncation
	Retire()
	Close() error
	Lost() <-chan struct{}
	LostCause() error
}

// contextFileNote is the boundary sentence the `context-files:` keys carry back to the row: the name
// list moves now, but the CONTENT is folded into the standing system prompt only at a session
// boundary (ADR 0026's KV-prefix stability, restated by ADR 0037 decision 3). It is the only
// deferral wording this dispatcher has — nothing here ever says "next launch".
const contextFileNote = "applies at next clear"

// toolRosterNote is the boundary sentence `tools.disabled` carries back: the set is swapped the
// moment the key is committed, and the model learns of it at the next request, whose tool list is
// built from the set the session now holds. It is a boundary, not a deferral — nothing waits for a
// session boundary and nothing waits for a launch.
const toolRosterNote = "applies to the next request"

// seatChoiceNote is the boundary sentence `sub-agents-choice:` carries back: what the gate decides —
// whether the delegation tool offers the model a seat to name at all — is settled when the tool is
// CONSTRUCTED, so committing the key swaps the set there and then, and the model learns of it at the
// next request whose tool list is built from the set the session now holds. `tools.disabled`'s
// boundary exactly, and a boundary rather than a deferral: nothing waits for a session boundary and
// nothing waits for a launch.
const seatChoiceNote = "applies to the next request"

// ----------------------------------------------------------------------------
// State-root resolution (phase-2 detail plan §3 C7)
// ----------------------------------------------------------------------------

// stateRoots are the resolved, absolute directories injected into Config.
type stateRoots struct {
	config    string
	sessions  string
	probe     string
	prompts   string
	schemes   string
	scratch   string
	snapshots string
	workspace string
	// project is the Project root (internal/projectroot, ADR 0096 §1): the folder whose .apogee/
	// holds the project's config and skills — the workspace itself outside a repository, and empty
	// when the workspace is the user's home (no project layer). Readers treat empty as workspace.
	// resolveRoots leaves it empty: it is the config source's answer (config.Files.ProjectRoot),
	// filled by sessionRoots for a session and by the daemon's fire for a Firing.
	project string
}

// resolveColorScheme loads one colour scheme by name and renders whatever the load complained about
// to plain lines. It is the single spelling of that pair for both the boot resolution and the live
// switch seam ([tui.SchemeHost.Resolve]), so a scheme picked at start-up and the same scheme
// picked from the settings pane cannot answer differently — the same shadowing rule, the same
// forgiving fallbacks, the same sentences.
//
// It never fails: an unknown name, an unreadable file and a defective key each cost a warning and
// keep the built-in default (ADR 0040 design call 8), so what comes back is always a usable palette.
// Rendering the warnings here rather than passing [scheme.Warning] values on is what keeps the
// renderer out of the scheme package: it is handed sentences it prints, not a type it formats.
func resolveColorScheme(name, schemesDir string) (scheme.Scheme, []string) {
	s, warnings := scheme.Resolve(name, schemesDir)
	lines := make([]string, 0, len(warnings))
	for _, w := range warnings {
		lines = append(lines, w.String())
	}
	return s, lines
}

// resolveRoots computes the state roots the library refuses to assume (ADR 0001): the
// apogee home (configDir override, else ~/.apogee) holds config/sessions, and the
// workspace (workspace override, else the current directory) scopes the file tools. It
// computes paths only — directory creation is deferred to the writer that needs them (P2.5).
// It leaves the Project root empty: that is the config source's to name (sessionRoots).
func resolveRoots(configDir, workspace string) (stateRoots, error) {
	absHome, err := config.ApogeeHome(configDir)
	if err != nil {
		return stateRoots{}, err
	}

	ws := workspace
	if ws == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return stateRoots{}, fmt.Errorf("apogee: resolve working directory: %w", err)
		}
		ws = cwd
	}
	absWorkspace, err := filepath.Abs(ws)
	if err != nil {
		return stateRoots{}, fmt.Errorf("apogee: resolve workspace directory: %w", err)
	}

	return stateRoots{
		config:   absHome,
		sessions: filepath.Join(absHome, "sessions"),
		// The behavioral-probe records `apogee probe model` writes and reads back (ADR 0021
		// §3). Named by internal/probe rather than joined here, so the writer and the record
		// it compares against find the same directory from the apogee home alone.
		probe: probe.ProbeDir(absHome),
		// Prompt recall: one JSONL file per workspace, keyed by a digest of its path
		// (internal/recall). It lives under the apogee home rather than in the project tree —
		// what the human typed is theirs, not the repository's — and, like every root here, it is
		// a path only: internal/recall creates the directory on the first prompt it records, so a
		// run that sends nothing leaves no trace.
		prompts: filepath.Join(absHome, "prompts"),
		// The user's own colour schemes (ADR 0040): one `<name>.yaml` per scheme, shadowing a
		// built-in of the same name. Like every root here it is a path only — nothing creates the
		// folder until `/color-scheme export` writes into it, and a run whose scheme is a built-in
		// never looks inside it beyond listing what is there.
		schemes: filepath.Join(absHome, "schemes"),
		// The session scratch roots (workspace-clobber hardening, 2026-08-22): one
		// `scratch/<session-id>/` per session, the extra writable root the confinement box
		// carries so a confined subprocess has somewhere safe to put scratch work besides the
		// workspace itself. A sibling root like the others — sessions storage itself stays a
		// flat `<id>.json` — and, like every root here, a path only: the session host creates
		// the active session's dir when its id is minted, and gcScratchDirs sweeps the stale
		// ones at startup.
		scratch: filepath.Join(absHome, "scratch"),
		// The per-session undo snapshot stores (ADR 0074): one `snapshots/<session-id>/` bare
		// object database per session, outside the workspace by construction. This is the ROOT
		// alone — the sweep below walks it and the session host removes one store under it, while
		// every per-session path is composed by [snapshot.Dir] from the apogee home, which is the
		// one seam that names a store (TestSnapshotRootMatchesStoreDir pins the two together). Like
		// every root here it is a path only: snapshot.Open creates a session's directory the first
		// time its journal is opened, and a run whose `undo-snapshots:` is off creates nothing.
		snapshots: filepath.Join(absHome, "snapshots"),
		workspace: absWorkspace,
	}, nil
}

// sessionRoots is resolveRoots for a session over opts, with the Project root the config source
// names (opts.ConfigFiles): the one a resolution recorded on opts, or for options no resolution
// filled, the one walked from their workspace now. It returns that source beside the roots, so the
// caller can carry it on and every later reader asks the same files. A workspace the source could
// not read takes no Project root — config's answer, said by the resolution that met it.
func sessionRoots(opts config.Options) (stateRoots, config.Files, error) {
	roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
	if err != nil {
		return stateRoots{}, config.Files{}, err
	}
	files := opts.ConfigFiles()
	roots.project = files.ProjectRoot()
	return roots, files, nil
}

// ----------------------------------------------------------------------------
// Session scratch dirs (workspace-clobber hardening, 2026-08-22)
// ----------------------------------------------------------------------------

// scratchMaxAge is how long an untouched per-session scratch dir survives under
// `~/.apogee/scratch/` before the startup sweep removes it.
const scratchMaxAge = 14 * 24 * time.Hour

// gcScratchDirs removes every entry under the scratch root whose mtime is older than
// scratchMaxAge — the startup GC that keeps abandoned sessions' scratch work from accumulating
// forever. Strictly best-effort: scratch dirs are disposable by definition, so a root that does
// not exist yet, an unreadable entry, and a failed removal are all ignored — GC must never be a
// reason a session fails to start. It runs before the active session's dir is (re)created, so
// even a resumed-after-15-days session simply starts with an empty scratch dir.
func gcScratchDirs(root string, now time.Time) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > scratchMaxAge {
			_ = os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
}

// ----------------------------------------------------------------------------
// Session snapshot stores (the boot sweep, ADR 0074 decision 13)
// ----------------------------------------------------------------------------

// snapshotOrphanMaxAge is how long a snapshot store whose session record is already gone survives
// before the boot sweep removes it. It is short where scratchMaxAge is long, and for a reason the
// two roots do not share: a store the session store has no record for images a conversation nobody
// can open again, so the objects are already unreachable — the only thing the day buys is a margin
// against sweeping the store of a session whose record has not been written yet, which is every
// fresh session until its first Turn lands.
const snapshotOrphanMaxAge = 24 * time.Hour

// gcSnapshotDirs removes the snapshot stores under root that nothing can reach any more —
// gcScratchDirs' sibling and gcSessions' companion, run once per boot beside the session sweep
// because the record rule below needs the store and the same keep list.
//
// Two rules, and a store goes when EITHER fires: it has not been touched in scratchMaxAge (the
// scratch root's own age rule, so an abandoned session's objects do not accumulate forever), or
// the session store holds no record under its name AND it is older than snapshotOrphanMaxAge.
// keep names the ids this run must not lose — the id a --resume or --continue start resolved, as
// gcSessions is passed it — so the session being opened never loses its own undo history to the
// sweep that runs a moment before it opens.
//
// Strictly best-effort, exactly as gcScratchDirs is: a root that does not exist, an unreadable
// entry and a failed removal are all ignored, because GC must never be a reason a session fails to
// start. A session store that could not be LISTED disables the record rule alone rather than
// deleting on a guess — every store would otherwise look record-less — and the age rule still runs.
//
// Every store that stays, live ones and the kept ids included, also loses the git temp files a
// capture killed with its process left behind (snapshot.RemoveStaleTemp) — but only those older
// than snapshot.StaleTempAge, because another apogee may be capturing into its own store right
// now, and a younger temp file may be that capture's.
func gcSnapshotDirs(root string, store *session.Store, now time.Time, keep ...string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}

	kept := make(map[string]struct{}, len(keep))
	for _, id := range keep {
		kept[id] = struct{}{}
	}
	// nil means "the store could not be listed", which is not the same as "no records" — the
	// record rule is skipped entirely in that case (see the doc comment).
	var recorded map[string]struct{}
	if metas, err := store.List(); err == nil {
		recorded = make(map[string]struct{}, len(metas))
		for _, meta := range metas {
			recorded[meta.ID] = struct{}{}
		}
	}

	tempCutoff := now.Add(-snapshot.StaleTempAge)
	for _, entry := range entries {
		name := entry.Name()
		dir := filepath.Join(root, name)
		if _, ok := kept[name]; !ok && unreachableSnapshotDir(entry, recorded, now) {
			_ = snapshot.Remove(dir)
			continue
		}
		if entry.IsDir() {
			_ = snapshot.RemoveStaleTemp(dir, tempCutoff)
		}
	}
}

// unreachableSnapshotDir applies gcSnapshotDirs' two rules to one store: untouched past
// scratchMaxAge, or record-less past snapshotOrphanMaxAge. recorded is nil when the session store
// could not be listed, which disables the record rule. An entry whose age cannot be read is kept.
func unreachableSnapshotDir(entry os.DirEntry, recorded map[string]struct{}, now time.Time) bool {
	info, err := entry.Info()
	if err != nil {
		return false
	}
	age := now.Sub(info.ModTime())
	_, hasRecord := recorded[entry.Name()]
	orphaned := recorded != nil && !hasRecord && age > snapshotOrphanMaxAge
	return age > scratchMaxAge || orphaned
}

// ensureScratchDir creates (0700) and returns the scratch dir for one session id under root —
// the path the confinement box will advertise as writable. It answers "" when there is nothing
// to advertise: no root or no id, or a creation failure, because a path that does not exist must
// never be named writable. 0700 because scratch may hold anything a session was working on, and
// the dotdir convention is owner-only.
func ensureScratchDir(root, id string) string {
	if root == "" || id == "" {
		return ""
	}
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	return dir
}

// ----------------------------------------------------------------------------
// Session retention (the boot sweep)
// ----------------------------------------------------------------------------

// gcSessions applies the configured retention policy to the session store once per boot — the
// sibling of gcScratchDirs, and deliberately its posture: silent and best-effort, so a sweep
// that could not read a directory or could not remove a record is never a reason a start fails.
// Nothing is printed even when records go: the policy is opt-in, so its effect is not a surprise to
// the only person who could have asked for it.
//
// keep names the records this run must not lose — the id a --resume or --continue start resolved,
// so the session being opened is never swept out from under the run that is opening it. A fresh
// start has no such id and passes none.
//
// It runs two steps. The orphan-journal sweep (Store.SweepJournals) goes first and under EVERY
// policy: it removes the Event journals of sessions whose lock is free — runs that crashed or were
// killed before releasing — and keeps every journal a live owner holds. keep does not shield a
// journal: the session this run resumes is not held yet, so a journal beside it is a dead run's,
// and the host opens a fresh one under its own hold. Then Store.Prune applies the retention policy,
// a no-op for one that names neither knob. The unconfigured default is therefore no longer free of
// disk reads: the journal sweep reads the sessions directory when it exists — and creates nothing
// when it does not.
func gcSessions(store *session.Store, policy config.SessionSettings, keep ...string) {
	_, _ = store.SweepJournals()
	_, _ = store.Prune(session.Retention{MaxAge: policy.MaxAge, MaxCount: policy.MaxCount}, keep...)
}
