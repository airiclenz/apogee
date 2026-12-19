package main

// The boot phase of the composition root, lifted out of wire.go by concern (ADR 0043).
//
// What one run owns before a session exists — the skill catalogue, the Bridge the renderer is
// late-bound through, the presentation ladder this host can walk, the confinement backend it runs
// behind (the Driver host's, driverhost.go) — then the base [apogee.Config] assembled from them,
// and the sentences this host's confinement posture owes the user while stderr is still a safe
// place to write.

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync/atomic"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/recall"
	"github.com/airiclenz/apogee/internal/skills"
	"github.com/airiclenz/apogee/internal/tui"
)

// The confinement backend label and the Auto-degradation notice used below live in
// internal/probe: `apogee probe` reports the same verdict off-session and the TUI's
// /confine status renders it in-session, so the wording is extracted rather than copied —
// three surfaces, one sentence (Phase-5 item 3 / ADR 0021).

// unconfinedAutoWarning is what Auto says for itself when confinement is switched off
// (`confine-to-workspace: false`) — the only blanket loosen in the system (ADR 0012), so it is
// stated every time it is used rather than assumed remembered. It is a const because three surfaces
// now print it — the interactive launch below, an `apogee headless --mode auto` run and the daemon's
// Auto Firing (daemonfire.go) — and a user who has read it at one of them must not meet a softer
// wording at the others.
const unconfinedAutoWarning = "apogee: WARNING — auto mode is running UNCONFINED " +
	"(confine-to-workspace: false). This is safe only inside a VM/container; " +
	"the dangerous-action guard is a footgun-net, not a security boundary."

// shouldPrewarmLabelWalk reports whether startup should eagerly run the confinement backend's
// one-time label walk (ADR 0020 §2) rather than let the first confined command pay it mid-session.
// It is the MIRROR of probe.DegradedNotice's gate — the same three inputs, FSWrite inverted: the
// degradation notice fires when Auto asks for confinement a host CANNOT enforce (FSWrite false),
// this fires when it CAN (FSWrite true), which on the Windows token backend is the disk-label pass
// worth pre-warming behind a progress notice. It returns true on the Linux and macOS backends too
// (they also report FSWrite under Auto+confine), where PrewarmLabelWalk is a genuine no-op — only
// the Windows-tagged labelBox pays a walk — so the Windows-vs-not distinction lives in that seam,
// not here. Pure so the decision is table-testable off Windows (the DegradedNotice seam pattern).
func shouldPrewarmLabelWalk(mode apogee.Mode, confineToWorkspace, fsWrite bool) bool {
	return mode == domain.ModeAuto && confineToWorkspace && fsWrite
}

// newRootWiringOn opens the run over the Driver host the boot opened (openDriverHost): the
// facilities that outlive everything below them, in the order the composition root has always
// built them. The host has already resolved the roots and built the confinement backend and the
// stats recorder; the wiring holds them from it, and builds the rest here. Nothing here can fail
// and nothing here reaches the network — which is why runRoot can register the teardown for all of
// it in one defer before the first fallible step. The runner and the MCP login come from the
// host's rootDeps; zero deps resolve to the production values.
func newRootWiringOn(opts config.Options, mode apogee.Mode, h *driverHost, deps rootDeps) *rootWiring {
	roots := h.roots
	w := &rootWiring{
		opts:       opts,
		mode:       mode,
		roots:      roots,
		boot:       h,
		runner:     deps.runner,
		mcpLogin:   deps.mcpLogin,
		reloadWake: newReloadWake(),

		delegationNoticeDebounce: deps.delegationNoticeDebounce,
	}

	// The one key resolver this run has. Every seam that needs a server's API key — the startup
	// Config below, the bind, a `/server` switch, the Sub-agent server's beat — resolves through
	// THIS value, because the cache is the point: a second resolver would ask the keychain a second
	// time, and a `/server` switch back and forth would prompt the human twice for a key they
	// already gave. It reaches nothing on its own (an entry with a literal key, or none at all,
	// never leaves the process), so it belongs here with the facilities that cannot fail.
	w.keys = config.NewKeyResolver(roots.workspace)

	// Discover the user's skills from the layered source dirs: the global library
	// (~/.apogee/skills), the project's .apogee/skills, and — when use-project-skills is on —
	// the project's bare skills/, .claude/skills and .copilot/skills, plus — when use-shipped-skills is on — the skills apogee
	// ships compiled into the binary, which every folder on disk shadows (ADR 0065 §4). The
	// Provider holds the current catalog and can Reload it from
	// these same dirs on demand: the merged "/" menu refreshes it each time it opens, so a skill
	// added or edited after launch is picked up without restarting. The initial load error is
	// soft (a missing dir is skipped, a malformed skill is skipped), so the catalog is always
	// usable. The SAME *skills.Provider feeds both the loop (Config.Skills resolves attached IDs
	// into the turn) and the TUI's merged "/" menu (Options.Skills lists/labels them), so a
	// refreshed skill both shows in the menu AND resolves when attached.
	w.skillProvider = skills.NewProvider(skills.Sources{
		Home:             roots.config,
		Workspace:        roots.workspace,
		ProjectRoot:      roots.project,
		UseProjectSkills: opts.UseProjectSkills,
		UseShippedSkills: opts.UseShippedSkills,
	})
	// The Go toolchain's own trees — GOROOT and the module cache — probed for the process and off
	// the boot path (toolchain_roots.go): they join the skill libraries on the read roots the
	// Config below composes, and a session whose model asks for a standard-library file before the
	// probe has answered simply finds the roots on its next call. The probe runs in the temp
	// root, not this boot's home — the answer is the machine's, and the goroutine outlives the
	// caller — so the workspace is all it takes: what its PATH is scoped out of. A timed-out
	// `go env` is retried; after the last attempt the give-up line is a transcript note, said
	// through the Bridge created just below — read late through giveUpBridge, which the probe
	// goroutine loads, so the hand-off is race-free. The Bridge always exists by then (three
	// backstops pass first); were it not, the line would fall back to stderr.
	var giveUpBridge atomic.Pointer[tui.Bridge]
	hostToolchain.start(roots.workspace, func(line string) {
		if bridge := giveUpBridge.Load(); bridge != nil {
			bridge.NotifyRuntime(line)
			return
		}
		toolchainGiveUpToStderr(line)
	})

	// The Bridge late-binds the event sink and approval gate to the Bubble Tea program
	// the launcher starts. Its Sink/Approver are installed in Config before construction
	// (apogee.New requires Events; Ask-Before needs the Approver), then bound once the
	// program exists (phase-2 detail plan §3 C2/C3).
	w.bridge = tui.NewBridge()
	giveUpBridge.Store(w.bridge)

	// The presentation ladder's host-side mechanisms (ADR 0019), resolved from the `present:`
	// block and THIS session's environment and installed on the Bridge. Installing them is also
	// what makes bridge.Presenter() non-nil, and with it registers present_document — so the tool
	// exists exactly where a presentation can be carried out, which in the TUI is always (rung 0,
	// the transcript line, needs no mechanism at all).
	// It is a HOLDER rather than a value because the four `present.` keys are editable in the
	// `/settings` pane and apply to the running session (ADR 0037): the holder rebuilds the ladder
	// from the new block and re-installs it on the presenter the engine already captured.
	w.presentation = newLivePresentation(
		opts.Present, roots.workspace, runtime.GOOS, os.Getenv, w.bridge.SetPresentation)

	// The host's real Confiner backend, held on the wiring so its Capabilities() can be read by the
	// /confine surface the renderer is handed — the backend probes once at construction, so this is
	// the same value the engine's dispatch disposition will consult. It is the Driver host's, built
	// by openDriverHost through the constructor the host handed this boot (rootDeps), for the reason
	// that dependency exists: what a backend can enforce is a property of the MACHINE, so a fixture
	// whose question is about GATING rather than fencing dictates the capability matrix and asks
	// its question on every host.
	w.confiner = h.confiner
	// The per-server stats recorder (ADR 0085) is the host's too: built whatever the `server-stats:`
	// key says, because the key is live-editable — an off recorder opens nothing and records nothing
	// until the `/settings` row switches it on. resolveConfig wraps this session's sink in it.
	w.stats = h.stats
	// The prompt-recall seam, built whatever the `prompt-recall:` key says for the same reason. The
	// workspace is bound HERE, into the store itself, since the renderer resolves no paths; neither
	// constructor touches the disk, and the directory is created on the first recorded prompt.
	w.recall = newRecallGate(recall.New(roots.prompts, roots.workspace), opts.PromptRecall)

	return w
}

// resolveConfig builds the base [apogee.Config] this session is constructed from: the system prompt
// selected for the model as configured, and every value the engine reads that the flags, the file
// and the four facilities above have already settled. It is the first step that can fail, and it
// fails the run rather than degrading — a prompt that cannot be read is structural configuration.
//
// The tool registry is deliberately NOT here: it is folded onto the same
// Config by the live-session assembly below, which is where the MCP connections it depends on are.
func (w *rootWiring) resolveConfig() error {
	// The system prompt this session STARTS with (ADR 0023) and the shape it STARTS reading
	// responses in (ADR 0044), both selected for the model as configured — which on a cold start is
	// no model at all, so this selects the global template and the zero profile, and the per-model
	// pair lands seconds later, on the first beat's rebind (rebindSpecFor re-runs exactly this call
	// with the observed model). A selected file that cannot be read, or a template carrying an
	// unknown placeholder, fails startup naming the config key — the prompt is structural
	// configuration, not something to degrade quietly around. With nothing configured at all, this
	// resolves apogee's own embedded default (ADR 0064) unless `use-default-prompt: false` asked
	// for a promptless run. What the resolution says out loud — a built-in shape match, the roster
	// deltas it brings — goes to stderr, pre-alt-screen like every other launch notice.
	bindings, err := resolveModelBindings(w.opts, w.roots.config, w.opts.Model)
	if err != nil {
		return err
	}
	for _, notice := range bindings.Notices {
		fmt.Fprintln(os.Stderr, notice)
	}

	// The upstream bearer token this session starts with, resolved from the startup entry's own KEY
	// SOURCE — its literal `api-key:`, the output of its `api-key-cmd:`, or the variable its
	// `api-key-env:` names — through the run's one resolver, so the bind below and every later seam
	// share the single answer. This is the first use of that source, and the only one an ordinary
	// launch pays for.
	//
	// A source that refuses fails the RUN, right here, carrying the entry's name and what the
	// command said: a session pointed at a server it cannot authenticate against can do nothing at
	// all, and sending no header instead would put the user's prompts on that server as anonymous
	// requests they would learn about from a 401 (design call 4). A pre-bound start resolves the
	// zero entry, which names no source and answers "" without running anything.
	apiKey, err := w.keys.Resolve(w.opts.StartupEntry)
	if err != nil {
		return err
	}

	// The delegation-naming seam (ADR 0068), built here because the Config below is where it is
	// installed and read through closures because the two holders it reads — the session's Upstream
	// and the Sub-agent server's landing — are filled by the live assembly that runs after this
	// step. It is wired UNCONDITIONALLY, `auto-title:` false at launch included: the key is
	// live-editable, so a namer left nil here could never be switched on again without a relaunch,
	// and the gate the value seeds answers "", nil without making a request for exactly as long as
	// the switch is off (naming.go).
	w.namer = newDelegationNamer(w.sessionNamingUpstream, w.routedNamingUpstream, w.opts.AutoTitle)

	// This session's Reaction host (ADR 0073), built HERE rather than beside the facilities above
	// for two reasons that pull the same way: it can fail — a malformed `reactions:` entry or an
	// unresolvable `workspace:` is structural configuration, and it fails the run the way an
	// unreadable prompt does — and the Config below is where it is installed, so building it any later
	// would either box a nil Runner into Events or leave a Runner the engine never emits into.
	//
	// Its Runner DECORATES the Bridge's sink rather than replacing it: every Event reaches the
	// renderer first and unconditionally (Runner.Emit forwards before it matches), so installing
	// Reactions cannot change what the transcript sees. A run whose `reactions:` list is empty gets a
	// Runner with no workers, which costs one atomic load per Event and nothing else.
	//
	// It needs no handle on the tool registry: the `file-changed` derivation reads the written path
	// off the ToolResultEvent the engine stamps (domain.ToolResultEvent.WriteTarget), so the host can
	// be built here, before wireSession installs a tool set, and follows every `/settings` roster
	// edit and MCP reconnect for free — the engine resolves each call against the set it is actually
	// running.
	//
	// It is handed the whole resolved `reactions:` list and builds its Runner over the OBSERVE half
	// alone (ADR 0076 A8), divided by the same domain.LanesOf that generationOf divides the list the
	// engine holder is seeded with (wire_live.go) — so the list this Runner is built over and the lane
	// the holder is seeded with are one division of one list. The sync half — the advise and gate
	// entries the AGENT runs inside the loop — takes that generation as its one route into this
	// session. The Runner itself is handed to the Agent too, through the Config below, so the Agent's
	// one swap moves both lanes.
	//
	// The host owns the rest of the lane (reactions.Host): its webhooks post through the url-safety
	// guard built from the options' allow/deny host lists — off w.opts, since the projected cfg does
	// not exist yet — so a host the operator closed for the network tools is closed for a Reaction's
	// POST too. An adopted repo reaction's `run:` reaches the session's Agent through the host's
	// project-run bind instead of running on the global posture (ADR 0104 §8): the Agent binds its
	// fenced runner once the late engine builds it (Config.BindProjectRun, installed below), and the
	// command runs inside the workspace exec fence under that Agent's permit.
	//
	// It is built HostMCPLate: an observe entry's `run: mcp:` resolves through the host's MCP bind,
	// which wireSession binds to the resolver over the live MCP set once it has dialled the servers
	// (adr-0076-amend-1029) — the host exists before any server is connected, and a reconnect is
	// seen without rebuilding it. Such an entry from the repo that is refused because its pin moved
	// gives the same re-ask cue the engine gives (Config.PinMoved, below): the session's config wake,
	// reloadWake.poke.
	reactionHost, err := reactions.NewHost(w.opts.Reactions, reactions.HostOptions{
		Inner:         w.bridge.Sink(),
		Workspace:     w.roots.workspace,
		Report:        w.bridge.NotifyHook,
		PinMoved:      w.reloadWake.poke,
		URLAllowHosts: w.opts.URLAllowHosts,
		URLDenyHosts:  w.opts.URLDenyHosts,
		MCP:           reactions.HostMCPLate,
	})
	if err != nil {
		return err
	}
	w.reactionHost = reactionHost

	// The keys both Drivers fill identically come off the one projection (wire_config.go); what a
	// watched session adds on top is the binding it starts on and the human seams the Bridge stands
	// behind. hostToolchain.start has already run (newRootWiringOn), so the read-roots func the
	// projection composes lists the toolchain roots as soon as the probe answers.
	w.cfg = projectConfig(w.opts, w.roots, w.confiner, w.mode, w.skillProvider)
	w.cfg.Endpoint = w.opts.Endpoint
	w.cfg.Model = w.opts.Model
	// The upstream bearer token resolved above, from the startup `servers:` entry's own key
	// source, which APOGEE_API_KEY overlays. Empty — the keyless local default — sends no
	// Authorization header at all.
	w.cfg.APIKey = apiKey
	// The Reaction host built above composes its observe lane into the Config (Host.Install). Its
	// Runner, which DECORATES the Bridge's sink, becomes Events: the renderer sees every Event
	// exactly as it did before this key existed, and the `reactions:` list is fired behind it
	// (ADR 0073 §2 — observe-only, nothing a Reaction does reaches the model or the record). The
	// same Runner becomes the Agent's observe half (ADR 0076 A8), with the list it was built from:
	// Agent.SetReactions swaps it whenever a generation's observe list moves off that list, so the
	// Floor-, Bypass- and sync-only edits a settings row makes never retire it. BindProjectRun is
	// the host's project-run bind the Runner's repo `run:` entries reach the Agent through: every
	// Agent the late engine builds binds its fenced runner into it, so a rebuilt engine rebinds
	// (ADR 0104 §8).
	//
	// Report is where a SYNC-lane reaction's trouble is said out loud too — a gate or advise
	// command that failed, timed out or could not be spawned. It is the same seam the Runner
	// reports the observe lane's failures through, so one `reactions:` file's trouble reads the
	// same way whichever lane it came from. And PinMoved is the re-ask cue (ADR 0104 §4): a repo
	// reaction refused because its pinned files moved wakes the config wait (reloadWake), whose
	// re-read proposes the entry again for the adoption pane — no Project config edit and no
	// restart needed. The host's MCP half holds the same cue for an observe `mcp:` entry, which
	// never reaches the Agent.
	w.reactionHost.Install(&w.cfg)
	// The per-server stats recorder (ADR 0085, the Driver host's — newRootWiringOn) decorates the
	// Runner in turn: every Event still reaches the Runner — and so the renderer — first and
	// unchanged, and an UpstreamAttemptEvent is then appended to ~/.apogee/server-stats.jsonl while
	// `server-stats:` is on.
	// And the live Event journal's sink outermost over both (ADR 0103 decision 1): every Event a
	// watcher may follow is recorded into the session's `<id>.events.jsonl` while one is open, and
	// reaches the recorder — and so the Runner and the renderer — unchanged. It sits over the chain,
	// never inside reactions.Runner (ADR 0075 D9), and is built once: the session host swaps which
	// record's journal it records into as the hold moves (sessionHost.attachEventJournal).
	w.events = newLiveJournalSink(w.stats.wrap(w.cfg.Events))
	// Wrapped once in the engine's own serializing seam (apogee.SerializeEvents), and Config.Events
	// keeps that handle: the engine re-uses the seam rather than stacking another, and the MCP dial
	// owner (liveMCP's outbox, wire_live.go) emits its lifecycle Events through the same handle, so
	// they share the engine's mutex and every observer still receives one linear stream (ADR 0111
	// decision 8).
	w.cfg.Events = apogee.SerializeEvents(w.events)
	w.cfg.Approver = w.bridge.Approver()
	w.cfg.Asker = w.bridge.Asker()
	// The pre-emption seam (ADR 0025): the Bridge answers whether the TUI's queue holds a
	// message, off the live Exchange's mailbox, so a queued message skips the sub-agents of the
	// running group that have not started. The headless and Firing configs leave it nil — no
	// human queue, nothing to pre-empt for.
	w.cfg.InterjectionPending = w.bridge.InterjectionPending
	// The namer built above: an unnamed delegation is named out of band on the CHILD's own
	// Upstream (ADR 0068), so the engine never learns which endpoint answered.
	w.cfg.Namer = w.namer
	w.cfg.Presenter = w.bridge.Presenter()
	// The Model profile (CONTEXT: Model profile) — tool-call format + thinking channel —
	// resolved above for THIS model out of the `model-profiles:` map and the shipped shape
	// table. A model neither tier knows gets the zero profile: native tool calls with no inline
	// thinking, exactly as an unprofiled model has always behaved.
	w.cfg.Profile = bindings.Profile
	// The resolved system-prompt TEMPLATE (ADR 0023), which the loop renders fresh per request
	// and seeds as the first system message — the user's own prompt, or apogee's embedded
	// default when nothing is configured (ADR 0064). Empty ⇒ no prompt, which now takes an
	// explicit `use-default-prompt: false`: the request opens with the user's own message,
	// exactly as it did before this key existed.
	w.cfg.SystemPrompt = bindings.SystemPrompt
	// The `context-window:` PIN (0 when unpinned — nothing probes at startup any more). It is
	// the budget /compact and the automatic Compaction trigger bound their summary request
	// against so compaction survives high fill (the summary call would otherwise overflow near
	// n_ctx); the same value drives the TUI's footer/gauge below. Unpinned it stays 0 until the
	// first heartbeat rebind binds the observed window.
	// MaxOutputTokens is the startup entry's own `max-output-tokens:` pin (0 ⇒ unpinned, and the
	// engine derives the reply cap from the room its Budget reserves — ADR 0046). It is seeded
	// here as well as at the bind so the session runs capped from its first Turn. A scheduled
	// Firing does not copy this Config: firingConfig (wire_firing.go) builds its own from the
	// same Options and the entry it binds to (firingInputs), which is how a run nobody watches
	// gets the same cap without sharing the session's value.
	// WorkingWindow is the top-level `working-window:` key (0 ⇒ unbounded, and the working room
	// IS the advertised window); firingConfig seeds it from the same key, so a run nobody
	// watches works in the room the human bounded.
	// ResponseReserveFraction is the top-level `response-reserve:` share (0 ⇒ unset, and the
	// Budget holds its own built-in fifth back); firingConfig seeds it the same way, so the
	// window is divided alike whether a human is watching or not.
	w.cfg.Context.MaxContextTokens = w.opts.ContextWindow
	w.cfg.Context.WorkingWindow = w.opts.WorkingWindow
	w.cfg.Context.ResponseReserveFraction = w.opts.ResponseReserve
	w.cfg.Context.MaxOutputTokens = int(w.opts.StartupEntry.MaxOutputTokens)
	return nil
}

// announceConfinement says what this host's confinement posture actually is, on stderr, while the
// alternate screen has not opened yet and a raw write is still safe — and pre-warms the one cost
// that posture implies. Both branches are per-session and mutually exclusive: Auto unconfined by
// choice, or Auto asking for a confinement this host cannot enforce.
//
// Every sentence it prints is ALSO kept on w.startupNotices, in print order, for the TUI to repeat
// as ephemeral transcript notes (tui.Options.StartupNotices): the stderr line is right while the
// screen is still the shell's, but the alternate screen opens over it a moment later and the
// human's first look at the session would otherwise never show what was said (apogee-2sj). The
// stderr line stays — headless and daemon runs have no transcript, and a scrollback keeps it.
func (w *rootWiring) announceConfinement() {
	// What the Driver host's backend says about this mode under `confine-to-workspace:` — every
	// sentence the posture owes, as a value. Ruling on it is the TUI's: each sentence is a notice
	// here, and the session still starts.
	posture := w.boot.posture(w.mode, w.opts.ConfineToWorkspace)

	// A per-session startup warning whenever Auto runs unconfined (ADR 0012): confine=false
	// is safe only inside a VM, and it is the only blanket loosen in the system.
	if posture.unconfined != "" {
		w.announce(tui.Notice{Text: posture.unconfined, Kind: tui.NoticeAutoUnconfined})
	}

	// The mirror branch: Auto WITH confinement asked for, on a host whose backend cannot
	// enforce it. The ladder gates every terminal command instead — correct, but silent until
	// now, which is what made Auto look broken (the issue register, 2026-07-21). Say it once,
	// name the backend, and point at /confine.
	if posture.degraded != "" {
		w.announce(tui.Notice{Text: posture.degraded, Kind: tui.NoticeAutoDegraded})
	}

	// The third cell, and the sibling of the branch above rather than a third exclusive one: a
	// backend that DOES fence, on a host where it knowingly leaves a write-class access open
	// (landlock ABI 1–2 cannot fence truncate(2); a reachable unix socket or Mach service lets a
	// same-user service run commands outside the fence — ADR 0112). Auto is not degraded and
	// nothing is refused — the operator is told what the fence does not stop, once, at the same
	// moment the posture is announced. It cannot fire together with the degradation notice: that one needs
	// FSWrite false, this one needs it true.
	//
	// It is ROUTINE in the transcript, gathered into the session log with the other start-up
	// records: a residual inside the log counts as disclosed (ADR 0112, amended 2026-11-12), and
	// stderr carries it exactly as before. The log's own wording, one note per residual, is the TUI's
	// (its kind's): it composes probe.ResidualNotes from the same backend and capabilities handed it
	// as tui.Options.Confinement, since stderr's header over indented clause lines reads as one
	// run-on sentence once folded into a single note.
	if posture.residual != "" {
		w.announce(tui.Notice{Text: posture.residual, Kind: tui.NoticeFenceResidual})
	}

	// The unknown-window honesty line used to print here, before the alt-screen. It has moved into
	// the TUI's rebind fold (ADR 0024): at this point in startup NOTHING has asked the server yet,
	// so a launch-time notice would fire on every cold start and be wrong one beat later. The
	// first beat that binds a window without one is where the sentence is actually true.

	// Eager pre-warm of the confinement label walk (ADR 0020 §2, the plan's approach A). On the
	// Windows token backend the box is a mandatory Low label on the workspace tree, and labelling a
	// large .git or node_modules costs ~1 ms/object; a FIRST confined command that silently blocks
	// for seconds mid-session is the click-through-frustration trap Auto was built to avoid. Under
	// Auto+confine a confined command is effectively certain, so the walk is hoisted to startup —
	// pre-alt-screen, behind WindowsLabelProgressNotice — and the first in-session Confine then hits
	// the memo and no-ops. Every line the walk prints is a startup notice of its own kind, announced
	// as it arrives: on stderr BEFORE the wait it explains (a buffered line would print after it),
	// and kept for the transcript like every other sentence here. This moves only the TIMING of the
	// already-ratified label pass, never WHAT is labelled (Close still reverts at shutdown),
	// consistent with the owner's "keep semantics". It is a genuine no-op on every other host:
	// PrewarmLabelWalk is empty off Windows, and the Windows backend refuses when FSWrite is false —
	// the same host the degradation notice above speaks for. It runs through the Driver host's
	// prewarmLabelWalk seam (driverhost.go), so a test can prove a confined-Auto boot reaches it.
	if posture.prewarm {
		progress := &noticeLineWriter{announce: w.announce, kind: tui.NoticeLabelWalk}
		w.boot.prewarm(w.roots.workspace, progress)
		progress.flush()
	}
}

// announce prints one startup notice on stderr and keeps it for the transcript — the one seam
// through which every start-up notice speaks, so the two surfaces cannot drift: the opening frame
// repeats what the shell scrollback shows, in the same words unless the TUI words the notice's kind
// itself (the residual disclosure, from the same confinement facts). Kind reaches only the
// transcript, where a notice of a loud kind keeps its own line and a routine one joins the session
// log (the TUI's own table classes each kind); stderr prints Text alike for both.
func (w *rootWiring) announce(notice tui.Notice) {
	fmt.Fprintln(os.Stderr, notice.Text)
	w.startupNotices = append(w.startupNotices, notice)
}

// noticeLineWriter is the writer a start-up step that prints its own progress is handed in place of
// stderr, so every line it prints speaks through announce like any other start-up notice: each
// complete line is announced the moment its newline arrives — never held until the step returns,
// which would print a "please wait" line after the wait — with the writer's kind. A line with no
// newline yet is held until the next write completes it, or until flush. Not safe for concurrent
// writers: the step it is handed to prints from the one goroutine that boots.
type noticeLineWriter struct {
	announce func(tui.Notice)
	kind     tui.NoticeKind
	pending  []byte
}

// Write announces every line p completes and holds what follows the last newline. It never fails.
func (n *noticeLineWriter) Write(p []byte) (int, error) {
	n.pending = append(n.pending, p...)
	for {
		end := bytes.IndexByte(n.pending, '\n')
		if end < 0 {
			return len(p), nil
		}
		n.emit(n.pending[:end])
		n.pending = n.pending[end+1:]
	}
}

// flush announces a trailing line the step left without a newline; the caller calls it once the
// step has returned.
func (n *noticeLineWriter) flush() {
	if len(n.pending) == 0 {
		return
	}
	n.emit(n.pending)
	n.pending = nil
}

// emit announces one line as a notice of the writer's kind, a CRLF line's carriage return dropped
// along with its newline.
func (n *noticeLineWriter) emit(line []byte) {
	n.announce(tui.Notice{Text: strings.TrimSuffix(string(line), "\r"), Kind: n.kind})
}
