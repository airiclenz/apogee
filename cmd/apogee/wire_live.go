package main

// The live-session assembly of the composition root, lifted out of wire.go by concern (ADR 0043).
//
// One function: every holder, host and seam the running session is built from, in the order the
// startup has always built them — the MCP connections and the tool registry folded onto the base
// Config, the session store and the record a
// --resume restores, the engine and Upstream holders and the one bind that fills them, the
// live-settings holder the `/settings` edits move, the config watcher, and the out-of-band work
// (the launcher, the naming call, the scheduler) that reads the binding rather than capturing it.
//
// Nothing here is torn down here: everything closable lands on the wiring, and runRoot's single
// deferred close ends it in reverse — which is what lets any step below return an error and still
// leave exactly the teardown the old inline defers performed.

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/adoption"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/filewatch"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/mcp"
	"github.com/airiclenz/apogee/internal/mcpauth"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/schedule"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/snapshot"
	"github.com/airiclenz/apogee/internal/undo"
)

// configWatchTiming is the seam onto how fast the session's `config.yaml` watchers run — the global
// file's and the Project config's alike (ADR 0041 decision 3). Its zero value — the production
// one — leaves internal/filewatch's own constants in place: a poll every second, a quarter of a second of quiet before a save is reported, which is
// what a feature that ends with a human saving a document should cost. The test suite's TestMain
// replaces it once, for the whole binary, so a watcher step costs a tenth of a second instead of a
// second and a half of the suite's budget — once rather than per test, because a per-test swap is a
// write the parallel driver tests would race on. Production never reassigns it.
//
// It is a pair of durations rather than a filewatch value because the watcher's own knobs are
// exported fields settable before Start, and the seam's job is only to carry the two numbers to
// them: a zero field means "leave the watcher's default alone", so a test may move one and not the
// other.
var configWatchTiming watchTiming

// watchTiming is the poll cadence and settle window [configWatchTiming] carries.
type watchTiming struct {
	Interval time.Duration
	Settle   time.Duration
}

// applyTo moves whichever of the two durations is set onto a watcher that has not been started yet.
func (t watchTiming) applyTo(w *filewatch.Watcher) {
	if w == nil {
		return
	}
	if t.Interval > 0 {
		w.Interval = t.Interval
	}
	if t.Settle > 0 {
		w.Settle = t.Settle
	}
}

// files is the config source this session reads: the one its resolution recorded on w.opts, which
// runRootWith always records, or — for a wiring a test builds by hand with no resolution behind it —
// the files its roots name. Every file the session watches, and the Project root a `/settings` save
// writes under, is asked of it, so they are the files the boot read and a re-read reads.
func (w *rootWiring) files() config.Files {
	if !w.opts.Files.IsZero() {
		return w.opts.Files
	}
	return config.FilesAt(w.roots.config, w.roots.workspace, w.roots.project)
}

// adoptionWatchPath is the adoption record a session watches beside its config files, or "" when
// there is none to watch: no Project config to watch (files.ProjectPath), or a Project root the
// store cannot key a record on. The record need not exist yet — the first answer creates it, and
// that creation is the change the watcher reports.
func adoptionWatchPath(files config.Files) string {
	if files.ProjectPath() == "" {
		return ""
	}
	store, err := adoption.New(files.WorkspacesDir(), files.ProjectRoot())
	if err != nil {
		return ""
	}
	return store.Path()
}

// liveMCPHost is the process an MCP connect runs in: the environment's egress proxy for the HTTP
// transports, the real platform facilities a stdio server is launched, env-scoped and torn down
// through, and the OAuth token store under home — the session's apogee home — with the
// floor-guarded authorization-server client an `auth: oauth` server refreshes over, whose finite
// timeout bounds a refresh at teardown. TerminateDuration stays zero — internal/mcp's own default
// rung wait.
func liveMCPHost(home string) mcp.Host {
	return mcp.Host{
		Proxy:          http.ProxyFromEnvironment,
		Shell:          platform.Current(),
		NewTeardown:    platform.NewProcessTeardown,
		OAuthStore:     mcpauth.NewStore(home),
		NewOAuthClient: mcpauth.NewAuthClient,
	}
}

// wireSession assembles the running session on top of the boot phase's Config. Every step that can
// fail returns the error untouched, and every step that opens something records it on the wiring
// first — so a failure two thirds of the way down tears down exactly what a failure at that line
// always tore down.
func (w *rootWiring) wireSession(ctx context.Context) error {
	// Connect the configured external MCP servers (P3.15) and surface their tools into the
	// Agent's registry. With no servers configured this is dormant (a no-op Client, nil tools).
	// On resume the connection is established FRESH here — no server-side state is restored
	// (ADR 0008). An MCP connect failure is fatal: a configured server that cannot be reached is
	// a misconfiguration the user should see, not a silently-dropped capability — startup stays
	// all-or-nothing, though it dials server by server so the session holds one connection per server
	// (ADR 0109). The one exception is a repo server whose pin moved: the connect skips it rather than
	// failing the set (mcp.Client.Skipped): the holder holds it as an ordinary failed server
	// (startLiveMCP, adr-0109-amend-1122), and the wiring announces the skip and cues the re-read that
	// asks about the server again, so the session starts on the rest (announceSkippedMCP).
	//
	// The endpoint of an `sse`/`streamable-http` server is checked against the operator's OWN
	// url-safety host lists — scheme/host allow-deny, with the resolved-IP floor disabled for it
	// and the connection pinned to its own addresses instead (internal/mcp/transport.go, ADR 0012
	// amendment 2026-07-26). Before, both call sites here handed the transport a ZERO guard, so a
	// configured `deny-hosts` entry applied to every network tool and to no MCP endpoint (audit
	// 2026-08-25 F-40); a denied host is now refused at startup with the url-safety message.
	//
	// An `auth: oauth` server with no usable token is offered a login on stderr first, before the
	// alternate screen opens (mcpStartupDial, mcp_cmd.go); declined, or with no terminal to ask
	// on, the launch aborts naming `apogee mcp login <name>`.
	//
	// The connections are held rather than captured, because `mcp-servers:` is editable mid-session
	// (ADR 0037 decision 6): a reconnect dials the servers an edit adds or changes, swaps them in and
	// closes the sessions they replaced, one server at a time (ADR 0109, adr-0037-amend-1107), so what
	// has to be closed at the end of the run is whatever the holder is on NOW — closing the sessions
	// this line connected would leave the live ones orphaned and close some that were already closed
	// hours ago.
	//
	// The reconnect runs LATER, when an `mcp-servers:` edit lands (liveMCP.request), by which time
	// the host lists may have moved through `/settings` — so each dial is guarded by the lists the live
	// tool set is currently on, which the request hands the recipe below, rather than by the snapshot
	// this line closed over. That is the same read the network tools' own rebuild makes. Every dial
	// runs under a context of its own derived from one that outlives it (the TUI program's, which runs
	// the dial as a Cmd), cancelled only by a newer request, by teardown, or once its session is
	// closed — never when the dial returns: go-sdk's SSE transport binds its stream to the Connect
	// context, so the session lives exactly as long as it.
	//
	// Reading the live spec is only HALF of what keeps the MCP endpoint check and the network tools
	// agreeing about which hosts are closed, though, and on its own it would leave them disagreeing
	// until the next `mcp-servers:` edit — which may never come. The other half is that a host-list
	// edit moves the connections on its own account when the new lists change which servers are
	// admitted (applyURLSafetyHosts): a server the operator has just closed is dropped on the
	// keystroke, mid-Turn included, and one the lists newly admit is requested and dialled off the
	// loop, rather than either waiting until something else happens to dial.
	//
	// Every dial the holder starts and finishes, and every server it closes, is an MCPServerEvent
	// (ADR 0111 decision 8), emitted through the engine's own serialised sink — the handle
	// resolveConfig put on Config.Events — so it shares the engine's mutex, reaches the journal and
	// every observer in one linear stream, and leaves the holder's outbox in the order its state moved,
	// never under its lock and never on the Update goroutine (mcpOutbox). The startup connect is the
	// holder's first request, and the outbox is born with it primed with the state startup left — the
	// skipped repo servers' failed state with it — rather than fed Events, which the TUI is seeded with
	// at construction (MCPHost.MCPServerStates) and every live Event journal at its birth
	// (sessionHost.mcpSeed, attached below).
	startupGuard := mcpGuard(w.cfg.URLAllowHosts, w.cfg.URLDenyHosts)
	mcpSet, startup, err := startLiveMCP(ctx, w.opts.MCPServers, startupGuard, w.mcpStartupDial(startupGuard), func(dialCtx context.Context, server mcp.ServerConfig, allowHosts, denyHosts []string) (mcpSession, error) {
		// It never offers a login: a server that needs one fails its dial with the error naming
		// `apogee mcp login <name>`, which that server's transcript note carries.
		client, err := mcp.ConnectWith(dialCtx, w.mcpLogin.mcpHost(w.roots.config), []mcp.ServerConfig{server},
			mcpGuard(allowHosts, denyHosts), w.roots.workspace)
		if err != nil {
			return nil, err
		}
		// A repo server skipped for a moved pin is that server's failed dial (liveMCP.dial), and
		// the re-read cued here asks about it again.
		w.cueSkippedMCP(client.Skipped())
		return client, nil
	}, w.cfg.Events)
	if err != nil {
		return fmt.Errorf("apogee: connect MCP servers: %w", err)
	}
	w.mcpSet = mcpSet
	w.announceTruncatedMCP(startup.truncated)
	w.announceSkippedMCP(startup.skipped)
	// The resolver a user reaction's mcp: handler calls through (adr-0076-amend-1029), over the live
	// set rather than this startup snapshot, so a reconnect's servers are what the next firing
	// resolves against without a restart. It reads w.mcpSet through a closure, never a method value:
	// the holder is assigned on the line above, and the serverBinder below copies this Config, so
	// both the sync lanes (Config.MCP) and the observe Runner's executor (the Reaction host's MCP
	// bind) are set here. A wiring whose boot built no host binds nothing.
	resolveMCP := mcp.Resolver(func() []apogee.Tool { return w.mcpSet.tools() })
	w.cfg.MCP = resolveMCP
	if w.reactionHost != nil {
		w.reactionHost.BindMCP(resolveMCP)
	}
	// The registry is assembled HERE unconditionally rather than left to the engine's own
	// resolveTools — which would build the identical set from this same Config — because the
	// composition root has to keep the pointer. The settings surface re-points a live tool in place
	// when only its configuration moved (the web_search endpoint, ADR 0037), and rebuilds the whole
	// set through Agent.SwapTools when the SET has to change. Neither is reachable through a
	// registry the engine built privately, and with no MCP server configured the two builds are the
	// same tools in the same order, so this changes what the root HOLDS, never what the Agent runs.
	// Whether the delegation tool offers the model a seat to name (ADR 0069). It is resolved once,
	// here, because the set the session STARTS on and the spec a later rebuild carries forward must
	// be the same reading of the key — the gate is a `sub-agents-choice:` word and the tool takes a
	// bool, and two places translating it is two places one of them can be wrong.
	seatChoice := w.opts.SubAgentsChoice == config.SubAgentsChoiceModel
	// Whether sub_agent publishes `context` — the `sub-agents-context:` gate, read once for the same
	// reason, and carried on the spec below so every rebuild publishes what the session started on.
	subAgentContext := w.opts.SubAgentsContext
	// The TUI is the Driver that offers background Workflows (ADR 0089 D1): a conversation goes on
	// while one runs, and the session wakes the agent when it ends. So its set may carry fan_out's
	// `background` and the workflow control tool, wherever the roster lifts `workflow`.
	const offersBackground = true
	// The session scratch dir as the read root the read tools reach it back through — read LIVE off
	// the engine holder rather than copied, because the dir moves at every session boundary while the
	// tools are built once: whatever the orientation announces as the scratch dir on a request is
	// what read_file, grep, list_dir, find_files and present_document accept on that request. It is
	// bound HERE, before the build below, because the tools copy ReadMounts by value
	// (tools.HostToolsOf): bound after it, the set the session starts on carries no scratch root until
	// a rebuild, and a pinned model's first Exchanges cannot read back what they were told to write
	// there. A closure rather than the method value, because the engine holder is only constructed
	// further down; nothing calls it before then, since no tool runs before the engine does.
	w.cfg.ReadMounts.Scratch = func() string { return w.engine.ScratchDir() }
	// The feed through which the set's four file writers read the secret value set, so they refuse
	// a write of "[redacted]" over a secret the file holds (adr-0076-amend-1210). It is seeded HERE,
	// before the build below, because the tools take the feed when they are built
	// (tools.HostToolsOf), and it is a FRESH one: the session's Agent, built once from this Config
	// (lateEngine.Bind), binds it to its own live set, and a rebuild below carries the same pointer
	// forward. No other Agent is built from this Config — a Firing composes its own (firingConfig) —
	// so nothing binds over it.
	w.cfg.SecretValues = apogee.NewSecretValues()
	w.cfg.Tools = registryWithMCP(w.roots.workspace, w.cfg, seatChoice, subAgentContext, offersBackground,
		w.mcpSet.tools())
	// What the set the session runs was BUILT from — the values a later rebuild has to carry rather
	// than take from this snapshot again. The url-safety host lists ride it beside the endpoint and
	// the roster because the guard is built WITH the set (registryWithMCP hands one URLGuard to every
	// network tool), so an edit of either list is a rebuild rather than a write on a tool. The bound
	// model's roster axis rides it for the same reason: a model switch re-composes the set under the
	// profile it lands on (ADR 0057 decision 7), and the rebuild that does it must carry the axis
	// forward, not the one the process launched under. And the `sub-agents-choice:` gate rides it for
	// that same reason once more: which schema sub_agent publishes is settled at construction, so a
	// rebuild driven by anything else must carry the gate the session is on rather than the launch's.
	built := toolSetSpec{
		endpoint:   w.cfg.WebSearchEndpoint,
		disabled:   w.opts.ToolsDisabled,
		roster:     w.cfg.Profile.Tools,
		allowHosts: w.cfg.URLAllowHosts,
		denyHosts:  w.cfg.URLDenyHosts,
		seatChoice: seatChoice,
		// The context gate rides it beside the seat-choice gate, for the same reason.
		subAgentContext: subAgentContext,
		// The background opt-in rides it too, so a rebuild for any reason keeps the pair on offer.
		offersBackground: offersBackground,
	}
	w.toolSet = newLiveTools(w.cfg.Tools, built, func(spec toolSetSpec) *apogee.ToolRegistry {
		// The set as this session would have built it with another search endpoint, another roster,
		// another model's profile axis, another pair of url-safety host lists and the other
		// `sub-agents-choice:` gate: the MCP tools are
		// re-folded from the holder rather than remembered, so a rebuild always carries the
		// connections that are live NOW.
		host := w.cfg
		host.WebSearchEndpoint = spec.endpoint
		host.DisabledTools = spec.disabled
		host.Profile.Tools = spec.roster
		host.URLAllowHosts = spec.allowHosts
		host.URLDenyHosts = spec.denyHosts
		return registryWithMCP(w.roots.workspace, host, spec.seatChoice, spec.subAgentContext,
			spec.offersBackground, w.mcpSet.tools())
	})

	// The id-addressed session store under this run's sessions root, and the record a --resume or
	// --continue start restores from (nil for a fresh start). Resolving it here lets the host begin
	// ACTIVE on that record — continuing its file in place rather than forking a new session — and
	// the Agent resume off rec.Session below. A --resume of a session another instance is running
	// resolves to the live session to watch instead (w.watch), with w.resumed nil: everything below
	// builds a fresh start, which the TUI opens watching.
	//
	// The Driver host opens the store (driverhost.go). With `sessions.share-group:` set the store
	// writes every session file for that group, and the one start-up fact that owes the human — a
	// config.yaml the shared home now exposes — is said here, before the alternate screen, through
	// the same seam as the confinement sentences.
	//
	// The configured watched homes (`sessions.watch-homes:`, ADR 0103 decision 7), each behind a
	// read-only store: --resume looks in them for an id this home lacks, and the host lists them
	// for /sessions. Building them touches no disk.
	watched := watchedHomesOf(w.opts.Sessions.WatchHomes)
	// The resume is resolved inside the open, as the id the host's two startup sweeps must keep —
	// the session sweep and then the undo stores' — and this is the one thing that cannot move
	// earlier: --continue names no id, so the record it resolves to is only known once
	// resolveResume has run. Swept at the boot beat instead, a policy tight enough to reach that
	// record would delete it a moment before it is read and `apogee --continue` would die on "no
	// saved sessions for this workspace". Keeping the resolved id is what makes the manual's "never
	// removes the session being resumed" true for both --resume <id> and --continue, and it keeps
	// that session's undo history too. The snapshot sweep follows the session sweep, so a record it
	// just pruned is already gone when the snapshot sweep looks for it, which is what lets a retired
	// session's objects go with it rather than a boot later.
	store, err := w.boot.openStore(w.announce, func(store *session.Store) ([]string, error) {
		var err error
		w.resumed, w.watch, err = resolveResume(store, watched, w.opts.Resume, w.opts.ContinueSession,
			w.roots.workspace)
		if err != nil || w.resumed == nil {
			return nil, err
		}
		return []string{w.resumed.Meta.ID}, nil
	})
	if err != nil {
		return err
	}
	w.store = store

	// The engine seam the renderer drives. It is a HOLDER rather than the Agent itself, because
	// construction is no longer something startup always gets to do: with no startup server
	// determined the TUI opens pre-bound and the engine arrives with the human's first pick (ADR
	// 0036 decision 3). Everything below this line wires against the holder and never learns which
	// of the two happened — the seams are identical, and the engine is behind them either way.
	w.engine = newLateEngine(w.mode, w.opts.ConfineToWorkspace)
	// The startup snapshot's MUTABLE half (ADR 0037): the `context-window:` pin, the `servers:` list,
	// the `system-prompt-*` inputs — every value below that a committed `/settings` edit can now
	// move mid-session. The seams that used to capture each of them by value read this holder
	// instead, so the next thing
	// that re-resolves — a rebind, a server switch, a scheduled Firing — sees what the human
	// changed rather than what the process launched with. Seeded from opts, so a session nobody
	// edits behaves exactly as it did. It is constructed HERE, ahead of the engine seed below,
	// because that seed is the holder's first reader: the Generation the engine starts on is derived
	// from the overlay (liveSettings.generation), never spelled a second time.
	//
	// The servers this session can be moved to are derived from it the same way they always were: the
	// `servers:` entries plus a synthesized row for the startup endpoint only when that endpoint came
	// from a raw override and is therefore in no entry (upstreamChoices), so the way back is always
	// offered. The verbs in wire_verbs.go resolve a name against THAT list (they need the key and the
	// hint); the TUI is handed the display-and-identity projection of the same list, in the same order.
	w.live = newLiveSettings(w.opts, w.offer)

	// The generation the Reaction surface's two halves are already running, handed to the holder
	// that swaps them together through the Agent (the Runner built at boot rides the Config,
	// wire_boot.go): the Floor gates and Bypass this run's Config was constructed with, and the
	// observe list the Runner was built from. From here on ONE apply moves both (ADR 0076 A8), and a
	// partial edit knows where the fields it does not touch stand. The generation is read off the live holder rather than spelled from
	// Config: the holder derives it from the same Options the Config was built from (generationOf),
	// so the seed and every later apply are one projection.
	//
	// The `reactions:` file arms BOTH lanes, so the resolved list is divided there and each half
	// seeded under its own name: the observe rows the Runner was built from (wire_boot.go), and the
	// sync rows — advise and gate — the Agent runs inside the loop, which reach it when the bind
	// seeds this generation into the Agent it constructs (Config.Sync). That seed is the ONE route
	// the sync lane takes into a session, which is why nothing writes Config.Reactions: a list
	// written to both would arm every entry twice.
	w.engine.seedReactions(w.live.generation())

	// The store-backed session host: it persists the active session (per-Turn, at idle, and on
	// quit) and backs the /sessions browser. It runs on the session.Live that owns id minting and
	// the hold, and keeps the metadata policy — the facts only the binary knows (workspace root,
	// resolved model) — so the renderer stays free of file I/O (phase-2 detail plan §3 C5). Seeded
	// active on a resumed record, it updates that session's file rather than starting a new one.
	// The scratch seam rides the host because the dir is named by the session's id: Live's onMove
	// follower creates the active session's `scratch/<id>/` dir at each identity boundary and pushes
	// the move into the engine holder, so the confinement box follows /clear|/new and /sessions
	// resume. The seed below puts the boot session's dir on the Config the binder captures, which
	// is what makes it writable from the engine's very first tool call (workspace-clobber
	// hardening, 2026-08-22).
	// The undo seam rides the host beside the scratch seam, as Live's second follower, and for the
	// same reason — the store is named by the session's id — but carries the ID rather than a path:
	// opening a journal needs the apogee home and the workspace too, and those are this root's to
	// know (ADR 0074).
	w.host = newSessionHost(w.store, watched, w.roots.workspace, w.opts.Model, w.resumed,
		w.roots.scratch, w.engine.SetScratchDir,
		w.roots.snapshots, func(id string) { w.openSessionJournal(ctx, id) })
	// The configured `currency:` label, which a Save writes beside the session's usage unless a resumed
	// record brought a priced label of its own (sessionHost.sessionLabel, ADR 0093).
	w.host.currency = w.opts.Currency
	// The launch window, beside the launch model newSessionHost took: the binding a live Event
	// journal's opening frame names until a rebind or a move restates it — set here, ahead of the
	// attach below, where a resumed record's journal is born. It is the window the display's gauge
	// launches with (Options.ContextWindow).
	w.host.window = w.live.window()
	// The live Event journal (ADR 0103) rides the host too, since it follows the record's hold: the
	// host points the chain's journal sink at the active record's `<id>.events.jsonl`, opened by the
	// same store-backed opener a Firing's journal is (firingJournal), and the engine holder tells it
	// of every accepted prompt — the moment a fresh session's hold is taken, and a `prompt` line.
	// Each journal opens on the MCP servers' current state, written right after its run_started under
	// the holder's emit-order lock, so no live mcp_server line lands ahead of it (liveMCP.seedJournal).
	w.host.mcpSeed = w.mcpSet.seedJournal
	w.host.attachEventJournal(w.events, firingJournal(w.store, w.bridge.NotifyHook))
	w.engine.onPrompt(w.host.Prompt)
	w.cfg.ScratchDir = w.host.SessionScratchDir()
	// The read tools reach this same dir back through ReadMounts.Scratch, bound above, ahead of the
	// tool build.
	// And the boot session's own journal, opened now that its id is known and pushed onto the
	// engine holder, so the very first Exchange is imaged — a bind that has not happened yet
	// seeds it into the Agent it constructs (lateEngine.pendingJournal).
	w.openSessionJournal(ctx, w.host.SessionID())

	// The upstream monitor: one beat every heartbeat.Interval (every heartbeat.OfflineInterval while
	// the server is offline), from inside the running TUI. The configured model id travels with it
	// as the discovery HINT (decision 10) — discovery resolves
	// ITS window rather than the first advertised model's, which is the whole of the
	// pinned-multi-model-server bug, and keeps the id as configured even when /v1/models stops
	// listing it (ADR 0085): the beat then reports it as configured, never a substitute.
	// The resolved api key rides with it: the monitor talks to the same keyed server the
	// session does, and a beat that could not authenticate would paint a permanently
	// unreachable Upstream under a session that is working.
	//
	// It is held rather than passed directly, because a Monitor is per-SERVER (endpoint and key
	// alike) and a `/server` switch replaces the whole thing. The holder is what keeps that a
	// composition-root move: the renderer's Beat act is wired to holder.Beat, one signature for the
	// life of the session, and the renderer never learns which Monitor answered. It starts empty
	// for the same reason the engine holder above does — the bind step is what fills both.
	w.holder = newUpstreamHolder()

	// The bind step: the one place a ServerEntry becomes a running session (the Agent, the Monitor,
	// and the binding the out-of-band calls read). A determined startup binds HERE, before the TUI
	// starts, which is what keeps the ordinary path exactly what it was; an undetermined one leaves
	// both holders empty and binds through the seam handed to the renderer below.
	// The Parallel agents cap for whichever server this session is on (ADR 0039 decision 2). It is
	// declared beside the two holders above and for their reason: the width belongs to the SERVER, so
	// every point the session arrives on one — this bind, a first pick, a `/server` switch — re-states
	// it, and the beat that discovers a server's slot count re-states it again. Empty until something
	// is bound, which resolves to 1: the serial floor.
	w.caps = newParallelAgentsCap(w.engine)

	// The session seat's Server fallback (ADR 0105): the one resolver the session's Agent — and
	// every unrouted child — consults before it abandons a Turn for a fault that is the upstream's
	// own. It is installed on the engine holder BEFORE the bind below, so a determined startup and a
	// pre-bound first pick construct with it alike, and it answers for whichever entry the session
	// is bound to at the fault (sessionFallback): an entry with no `fallback:` is answered "none" at
	// once, exactly as before the key existed.
	w.fallback = newSessionFallback(w.live, w.holder, w.keys, w.roots)
	w.engine.fallback = w.fallback

	w.binder = serverBinder{cfg: w.cfg, resumed: w.resumed, engine: w.engine, holder: w.holder,
		caps: w.caps, keys: w.keys}
	if w.opts.Prebound.Reason == "" {
		if err := w.binder.bind(w.opts.StartupEntry); err != nil {
			return err
		}
	}

	// The Sub-agent server (ADR 0045): the `servers:` entry the root `sub-agents-server:` key names,
	// the second heartbeat that discovers what it is serving, and the Delegation target every beat
	// resolves for the engine to route spawns against. It is built from the holder's list rather than
	// from the launch snapshot, like every other read of `servers:` since ADR 0037 — the holder's
	// READER goes in rather than one call's answer, since a mid-session retarget resolves its name
	// against the list as it stands then — and the NAME is handed in from the resolved options,
	// which is the one place routing consults the key.
	//
	// It is wired AFTER the bind and reads the engine holder rather than the Agent, for the reason
	// every seam in this block does: a pre-bound session has no Agent yet, and the named server is
	// observable regardless — routing is a fact about the OTHER server, so nothing here waits for
	// this session to have picked its own. With no entry named — the key absent, the default — it
	// holds no server: no monitor, no beat, nothing latched, and delegations stay on the session's
	// Upstream (delegation.go).
	//
	// The notice seam is the Bridge's, like the scheduler's narration below and for its reason: the
	// routing state changes on the second heartbeat's own goroutine, which needs a send that is safe
	// before the program exists and safe from anywhere after it does (tui.Bridge.NotifyRouting).
	//
	// Its seat falls over by its OWN entry's `fallback:` list (ADR 0105), resolved against the live
	// configuration through the session seat's lander, so a move onto a fallback is resolved the same
	// way whichever seat makes it — turned routed (sessionFallback.routedLander), so a rehomed child
	// binds as its Delegation target binds rather than under the session's root window pins.
	w.delegation = newDelegationWiring(w.opts.SubAgentsServer,
		w.live.serverList, w.engine, w.live.modelProfileEntries, w.live.streamIdlePin,
		w.bridge.NotifyRouting, w.keys).withFallback(w.fallback.routedLander)
	// A driven test's shortened notice debounce, set before the first beat can read it; zero keeps
	// delegationNoticeDebounce.
	w.delegation.noticeDebounce = w.delegationNoticeDebounce

	// The `$EDITOR` round trip's own half of the same story (ADR 0037 decision 5): the keys holding a
	// structure no row can express are edited in the file, and this is what opens it at the right line
	// and works out what came back different. It is built here rather than at the seam block below
	// because its baseline is the file as it stands NOW, and now is before anything has been edited.
	//
	// Its re-reads read the files this session's config source fixed at boot (w.opts.Files), never a
	// fresh walk, so a `.apogee/` or `git init` appearing in a subfolder workspace mid-session cannot
	// move the layer out from under every other reader of roots.project.
	w.externalEdits = newExternalEdit(w.opts, w.offer, w.roots.workspace, os.Getenv)

	// The other trigger for that same round trip (ADR 0041 decision 3): the file itself. An editor's
	// EXIT can only speak for the editors apogee waits on, and a desktop opener returns before the
	// human has typed a character — so `config.yaml` is polled for the whole session and every save
	// applies, whoever made it (decision 5). Started here, beside the baseline it will be diffed
	// against, and stopped with the run's other closers.
	//
	// The path is the one this session resolved, which is the same file every seam in the block below
	// writes; the watcher reads no YAML and holds no projection of its own (internal/filewatch).
	w.configWatch = filewatch.New(w.files().GlobalPath())
	configWatchTiming.applyTo(w.configWatch)
	w.configWatch.Start()

	// The Project config is the other file the live re-read is layered from (ADR 0096 §6), so a save
	// to it reaches the same diff and the same dispatcher: one watcher per file, fanned into the one
	// wait the renderer parks on (awaitConfigChangeOn). It watches the path whether or not the file
	// is there yet — a project file created mid-session is reported as the change it is — and a run
	// with no project layer watches nothing.
	if path := w.files().ProjectPath(); path != "" {
		w.projectWatch = filewatch.New(path)
		configWatchTiming.applyTo(w.projectWatch)
		w.projectWatch.Start()
	}

	// The third file the effective Allow rules are resolved from (ADR 0096 §4): the Project root's
	// adoption record under ~/.apogee/workspaces. An answer recorded outside this session —
	// `apogee project adopt` in another terminal, another session's pane — writes only the record,
	// so it is watched beside the two config files and fanned into the same wait; the re-read then
	// installs the rules it settles to (configHost.ReloadConfig). A run with no project layer has no
	// record to watch.
	if path := adoptionWatchPath(w.files()); path != "" {
		w.adoptionWatch = filewatch.New(path)
		configWatchTiming.applyTo(w.adoptionWatch)
		w.adoptionWatch.Start()
	}

	// The one fold that re-points a session at another Upstream, shared by `/server`'s switch and
	// a profile load's follow-the-profile: engine switch, Monitor swap, stored model cleared, in order
	// (see sessionMover.move, which carries the reasoning).
	w.mover = sessionMover{agent: w.engine, holder: w.holder, host: w.host, live: w.live, keys: w.keys,
		caps: w.caps, fallback: w.fallback}

	// Where "is the llama-launcher integration on, and against which config" lives for this session
	// (ADR 0029 D4, per-entry since 2026-08-07). It is declared HERE, above the two verbs that
	// install into it, because enablement follows the session's server entry: the startup entry's own
	// key is what the session begins with, and a `/server` switch or a first bind replaces it. A
	// pre-bound start therefore begins empty — the verbs answer tui.ErrNoLauncher until a bind
	// installs a value — and so does a run on the ephemeral `--endpoint` entry, which names no key.
	// The entry NAME travels with the path from the first moment, because it is what a committed
	// profile load records its `launch-profile:` pointer onto (remember-model). HostAlias is that
	// name: ApplyConfig writes the SELECTED entry's own into it, and the one start that carries a
	// host-derived label instead — the ephemeral `--endpoint` override — carries no launcher key
	// either, so the two are empty together exactly as launcherPath.follow keeps them.
	startPath, startOn := entryLauncherPath(w.opts.StartupEntry.LlamaLauncher)
	startEntry := ""
	if startOn {
		startEntry = w.opts.HostAlias
	}
	w.launcherPath = newLauncherPath(startPath, startEntry)

	// The llama-launcher seams (ADR 0029 D1): the bridge in launcher.go, which is the only file that
	// names the library, and which the projection hands the renderer as one tui.LauncherHost
	// (launcherHost, ADR 0054). An entry's `llama-launcher:` value resolves HERE, at the
	// layer that knows the launcher — into the path holder above, which is where "is the integration
	// on" lives. The members are wired UNCONDITIONALLY for that reason and answer
	// tui.ErrNoLauncher while the holder is empty, which the renderer reads as the host having no
	// launcher — the same degrade a nil host expresses, now able to change its mind when
	// the session moves to another server.
	//
	// The toggle rides in as a closure over the LIVE holder, not as the bool the launch snapshot froze:
	// `remember-model:` is live-editable — the `/settings` pane, and the watcher over the same file —
	// and the boot restore is the one seam of the three that is answered off the Update loop. Reading
	// through the closure is what keeps its question ("is remembering on?") the same question the two
	// record seams ask, asked of the same holder the pane's flip writes to.
	w.launcherSeams = launcherWiring{sessionMover: w.mover, ops: liveLauncherOps, path: w.launcherPath,
		remember: func() bool { return w.live.remember() }}

	// The session-naming seam (ADR 0022 addendum): one out-of-band completion, built per call from
	// whatever server and model the session is bound to at that moment — so a `/server` switch or a
	// rebind carries the naming call with it, and neither needs a seam of its own. It is wired
	// unconditionally: `auto-title:` gates only the AUTOMATIC firing (below), while a bare `/rename`
	// regenerates on demand even with the toggle off (Ratified design 7).
	//
	// Its "answer without thinking" ask needs the server's effort wire DIALECT to land in a shape that
	// server reads (ADR 0060), and that fact is read off the same live latch the rebind path writes on
	// every beat — so the naming call and the conversational path can never disagree about the dial of
	// the server the session is on.
	w.titles = newTitleWiring(w.holder.Binding, w.live.observedDialect, w.roots.workspace)

	// The scheduler this session's Schedules live in (ADR 0033), built beside the naming call for
	// the same reason: both are out-of-band work against the single-slot server the session is bound
	// to, and both read that binding at CALL time rather than capturing it. Three seams make it
	// live — a runner that composes one unattended Firing from the session as it stands at that
	// moment, settings and binding alike (schedule.go), a Gate that holds a due Firing until this
	// session is quiescent, and a Notify that carries the scheduler's narration into the running
	// program through the Bridge the Sink already uses. The runner also reads the beat State behind
	// the footer's liveness verdict off a latch the TUI publishes to (upstreamLatch, wired as
	// tui.Options.ReportUpstream beside the Gate's ReportActivity), so a Firing due while that State
	// is absent — no HTTP reply — is refused up front rather than failing at its first request, as
	// headless and the daemon refuse one.
	//
	// New's only refusal is a Config with no runner, which this one has; the error is returned
	// rather than ignored because a scheduler that failed to build must not be handed on as a
	// working seam.
	w.upstream = newUpstreamLatch()
	firings := scheduleWiring{
		live:     w.live,
		roots:    w.roots,
		binding:  w.holder.Binding,
		width:    w.caps.current,
		keys:     w.keys,
		skills:   w.skillProvider,
		confiner: w.confiner,
		// The runner the host handed this boot (rootDeps), so a Firing this session raises runs
		// through the same one every other Driver's does — stated here rather than left to the
		// production fallback, which would otherwise mask a runner the boot was given but never
		// passed on.
		runner: w.runner,
		store:  w.store,
		// Where a Reaction raised by one of this session's Firings reports its trouble (ADR 0073 §8):
		// the same Bridge seam the session's own Runner reports through, so a failing Reaction reads
		// identically whichever of the two fired it.
		notifyHook: w.bridge.NotifyHook,
		// And where one of those Firings' repo reactions, refused for its moved pinned files, cues
		// this session's config re-read — the wake the session's own engine pokes (reloadWake).
		pinMoved: w.reloadWake.poke,
		upstream: w.upstream,
		stats:    w.stats,
	}
	w.gate = newIdleGate()
	w.schedules, err = schedule.New(schedule.Config{
		Fire:   firings.fire,
		Gate:   w.gate.wait,
		Notify: w.bridge.NotifySchedule,
		Clock:  tuiScheduleClock,
	})
	if err != nil {
		return fmt.Errorf("apogee: build the scheduler: %w", err)
	}

	// The colour scheme, resolved HERE rather than in the renderer: reading a file is the
	// composition root's job, so the TUI is handed a palette and never a path (ADR 0031's
	// wire-silent engine has the same shape — the driver resolves, the component renders). Nothing
	// it answers is fatal: an unknown name, an unreadable file and a defective key each cost a
	// warning and keep the default palette (ADR 0040 design call 8), and those warnings travel with
	// the palette so the transcript can say what went wrong.
	// The live half of the same seam is a pair of closures over the SAME folder (ADR 0037's
	// validate → persist → apply, with the apply landing entirely inside the renderer): the settings
	// picker asks what schemes exist when the human opens it, and the switch resolves the chosen one
	// again from disk — which is what makes an edited scheme file land on the next switch without a
	// restart, and why neither is a value captured here.
	w.colorScheme, w.colorSchemeWarnings = resolveColorScheme(w.opts.UI.ColorScheme, w.roots.schemes)

	return nil
}

// openSessionJournal opens the undo journal for one session id and installs it on the engine
// holder — the whole of this Driver's half of persistent undo (ADR 0074). It is called once at
// startup with the boot session's id, and again at every identity boundary the session host
// reports (a /clear|/new rotate, a /sessions resume), so a session's exchanges are recorded into
// the store its own id names and never into the store of the session before it.
//
// It NEVER fails a start. snapshot.OpenJournal already answers the ordinary "no snapshots here"
// cases — the key off, no git on PATH, a store imaging another workspace — with ADR 0051's
// in-memory funnel journal and a reason to tell the human, and the one case it reports as an error
// (a store that could not be prepared, an index this build cannot read) gets the same treatment
// here with the error's own text as that reason. An undo store is never worth a session.
//
// The switch is read off the Config rather than the boot Options: `undo-snapshots:` is a shared
// key the projection fills for both Drivers (projectConfig, wire_config.go), and reading it back
// from the one place it is carried is what keeps a session and a Firing answering the same value.
func (w *rootWiring) openSessionJournal(ctx context.Context, id string) {
	journal, reason, err := snapshot.OpenJournal(ctx, gitexec.OS(), w.roots.config, id, w.roots.workspace, w.cfg.UndoSnapshots)
	if err != nil {
		journal, reason = undo.New(), err.Error()
	}
	w.engine.SetJournal(journal, reason)
}

// mcpGuard builds the url-safety guard an MCP connect is made under, from the host lists whichever
// call site holds — the startup snapshot at wireSession, the live tool set's spec at a reconnect,
// and the lists a `url-safety:` edit lands at the deny and the re-admission that edit drives
// (applyURLSafetyHosts). It exists so those cannot drift: the guard is built through the same
// constructor, off the same two fields, that registryWithMCP hands every network tool
// (wire_tools.go), so a host the operator closed is closed on every path or on none.
//
// It takes no receiver precisely so the settings dispatcher can reach it: the applier is composed
// from the root's members rather than from the root (wire_options.go), and a guard the apply built
// through some other constructor would be the very drift this function exists to prevent.
func mcpGuard(allow, deny []string) security.URLGuard {
	return security.NewURLGuard(allow, deny)
}

// groupReadBit is the permission bit that lets a file's group read it.
const groupReadBit os.FileMode = 0o040

// sessionStoreOptions answers the session.Store options this home's `sessions.share-group:` asks
// for — none when the key is unset — and, when it is set, the start-up warning owed if the home's
// config.yaml is group-readable ("" when it is not). Every Driver that builds the home's store
// (the TUI here, headless, the daemon) builds it with these, so no writer of the home's sessions
// leaves a file the group cannot read; home is the apogee home (stateRoots.config).
//
// The gid is resolved again rather than carried from start-up: config.ResolveShareGroup already
// accepted the key there (SessionSettings.ValidateHost), so an error here is the machine changing
// under the run, returned as the same startup error.
func sessionStoreOptions(policy config.SessionSettings, home string) ([]session.Option, string, error) {
	if policy.ShareGroup == "" {
		return nil, "", nil
	}
	gid, err := config.ResolveShareGroup(policy.ShareGroup)
	if err != nil {
		return nil, "", err
	}
	warning := shareGroupConfigWarning(config.FilePath(home), policy.ShareGroup)
	return []session.Option{session.WithShareGroup(gid)}, warning, nil
}

// shareGroupConfigWarning is the warning a shared home owes when its config file at path is
// group-readable: the home's 0710 lets every member of group reach a file it can name, so a mode
// that grants the group read hands it the file — a plaintext `api-key:` included. "" when the file
// is not group-readable or cannot be examined: the warning is advice about a file's mode, and a
// file that cannot be read is the config loader's to report, which it has already done.
func shareGroupConfigWarning(path, group string) string {
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&groupReadBit == 0 {
		return ""
	}
	return fmt.Sprintf("apogee: WARNING — sessions.share-group %q lets that group into this apogee home, "+
		"and %s is group-readable, so its members can read it (any api-key: in it too). "+
		"Run chmod g-r %s to keep it yours.", group, path, path)
}
