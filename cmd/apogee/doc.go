// Command apogee is the terminal coding agent for small local LLMs.
//
// It is the product binary and the composition root (phase-2 detail plan §3 C5): it
// resolves the state roots (no implicit ~/.apogee in the library — ADR 0001 / C7),
// builds a Config, constructs the Agent through the public apogee package (dogfooding
// the shipped surface), and hands it to the internal/tui renderer. The root command
// launches the TUI; the subcommands it also carries are assembled here, from the
// subcommands() registration seam (`apogee probe`, `apogee headless` and `apogee daemon`
// today, phase-2 detail plan §6 and ADR 0034).
//
// Everything this layer owns is a fact nothing above it holds: where state lives on
// disk, which server a run starts on, how this host draws and edits a config key, which
// of them a live session may change, and what an out-of-band call — a naming completion,
// a scheduled Firing — is built against. Each of them crosses to the renderer or the
// engine as plain data behind a seam, which is what keeps internal/tui a thin renderer
// (ADR 0011) and keeps internal/* off the root module path (ADR 0010).
//
// The files, one line each.
//
// Entry and command surface: main.go is the process entry — dispatch the
// __confined-exec sentinel, build the root, turn an error into an exit code; root.go
// the root command itself, its flag set, the [config.Options] value the flags bind to,
// and the `launcher` seam main backs with tui.Run; subcommands.go the one registration seam
// naming the children the shipped binary carries; wire.go the composition proper —
// runRoot walking four named phases over one wiring value, that wiring and the single
// teardown that ends it, the state-root resolution behind it, the narrow surfaces its
// seam files share, and the map naming them all.
//
// The phases runRoot walks, one file each (ADR 0043): wire_boot.go the facilities one
// run owns before a session exists — skills, Bridge, presentation ladder, Confiner —
// the base Config built from them, and what this host's confinement posture says for
// itself on stderr; wire_config.go the one Options→Config projection that base and the
// Firing composer share — every key both Drivers fill identically, filled once (ADR 0031);
// wire_live.go the live-session assembly, from the MCP connections
// and the tool registry through the engine and Upstream holders and the bind that fills
// them to the config watchers (the global file, the Project config and its adoption
// record) and the out-of-band work; wire_verbs.go the composition
// root's own verbs — the rebind, the beat wrapper, and the three ways a session arrives
// on or records an Upstream; wire_options.go the projection of all of it onto
// tui.Options, the renderer's whole view of this host, and the two host capabilities
// that view names as interfaces rather than as bare funcs (ADR 0054).
//
// The seams those phases build, split off by concern (ADR 0043): wire_settings.go the
// live settings holder, the dispatcher a committed /settings key is applied through,
// and the per-model re-resolution a heartbeat rebind drives; wire_tools.go the live
// tool registry and the builders that assemble one — built-ins plus MCP;
// toolchain_roots.go the once-per-process probe of the Go toolchain's GOROOT and module
// cache and the composed read-roots func that lists them after the skill libraries;
// wire_mcp.go the connected MCP sessions, one per server,
// and their per-server request, dial and commit lifecycle (ADR 0109, adr-0037-amend-1107);
// wire_present.go the presentation ladder this host can walk and the holder that
// rebuilds and re-installs it; wire_session.go the session-persistence host plus
// the resume resolution a --resume/--continue start goes through (the prompt-recall
// seam is promptrecall.go's);
// promptrecall.go the `prompt-recall:` switch over the workspace-bound recall store — on, the
// store itself; off, neither read nor written, with the box's in-memory walk kept;
// wire_update.go the boot update check behind [tui.Options.Update] — the gate that wires it only
// for a clean release build with `update-check:` on, and the host that asks internal/update for
// the latest release and names this install's upgrade command (ADR 0097);
// wire_engine.go Agent construction through the public surface and the
// late-bound engine that stands in until a server is picked; wire_server.go the entry a
// startup selection collapses to, the one step that binds any entry to a session, the
// config-change wait the reload chain parks on, and the [tui.ServerHost] the six Upstream
// acts cross to the renderer as; wire_firing.go the ONE composer every unattended run's
// Config comes out of — the inputs a Driver decides and the twenty fields it does not, so
// headless, a daemon Firing and a session's Schedule cannot read one configuration three
// ways (ADR 0031, ADR 0033) — and raise, the one act that composes AND runs a Firing: the
// Reaction Runner, the record id, the offline gate and the runner seam, in one order.
//
// The config cluster is no longer here: the schema, the precedence, the key registry, the
// splice writer, the legacy fold and the [config.Options] the flags bind to all
// live in internal/config (ADR 0043) — a fact about the config file is not a fact about this
// Driver. The poll that reports the file changed sits one package over in internal/filewatch,
// which knows nothing about YAML and which the daemon's schedules watch shares (ADR 0041). This
// binary calls both packages and keeps only its own display projection of them.
//
// The /settings seams: settingsrows.go projects the key registry plus the values THIS
// run resolved onto the renderer's plain rows, masking what must never be shown;
// settingsedit.go is the `$EDITOR` round trip for the keys no row can express — the
// argv out, the list of changed keys back (ADR 0037 decision 5); projectrules.go the four
// Allow-rule acts of the config host (ADR 0096 §4) — a project rule written into the Project
// config, adopted or rejected, and a rule removed from whichever file holds it (a project rule
// from the Project config and its adoption record, a global rule from the global config), then
// the baseline re-taken and the effective rules re-resolved and installed on the engine — and
// the same install behind a watched re-read that moved the `allow:` key.
//
// The session's wiring: upstream.go the holder owning the CURRENT heartbeat Monitor and
// binding — so a `/server` switch is a composition-root move the renderer never sees —
// plus the server choices, the parallel-agents cap, and the hint-resolution observer
// behind the "model not advertised" notice; dial.go an entry's dial facts — the one
// binding its Client and heartbeat Monitor are built from and the engine's and the probe's
// dial fields are filled from (ADR 0083 §4); fallback.go the Server fallback's Driver half
// (ADR 0105) — one seat's resolver, its grace window and list walk, and the arrival resolution
// (entryUpstream) a `/server` move shares; title.go the
// out-of-band session-naming completion behind [tui.Options.GenerateTitle]; naming.go its delegation
// twin — the one completion an unnamed sub-agent's name is generated by, built on the
// CHILD's own Upstream and gated by the same live `auto-title:` switch (ADR 0068);
// modelprofile.go the per-model resolution — which shape a model speaks the wire in
// and which tools it is offered, matched axis-wise out of the `model-profiles:` map and
// the shipped table, plus the two one-line notices that resolution produces: a built-in
// match announcing itself (ADR 0044) and a switch's non-empty roster deltas (ADR 0057);
// and the one call (resolveModelBindings) that pairs it with the model's system-prompt
// template, which startup and the rebind both read so the binary spells the pair once;
// delegation.go the Sub-agent
// server — the second heartbeat on the entry `sub-agents-server:` names, the Delegation
// target each of its beats resolves for the engine to route spawns against, the one
// notice each change of routing state is worth, and the re-point a live `servers:` edit
// drives (ADR 0045);
// keymigrate.go the start-up key migration (ADR 0047) — which `servers:` entries still
// hold their API key in the file, the notice that goes out instead of an offer and the two
// reasons it carries — this machine has no secret store, or a headless run cannot prompt to
// offer one — and the consented move itself: store write, read-back through the very
// command about to be persisted, then the entry rewrite; and the second start-up offer
// beside it, for a `servers:` entry still carrying ADR 0045's retired `sub-agents: true`
// flag — the raw-YAML detection, the rewrite-then-retarget the answer runs, and the notice
// a headless run prints on stderr in place of the offer it never reaches;
// launcher.go the only file
// importing the llama-launcher facade, kept behind
// the nil-degrading [tui.LauncherHost] the seven launcher acts cross to the renderer as
// (ADR 0029, ADR 0054); schedule.go the scheduler's three
// composition seams — what a Firing runs against, when it may start, where it narrates
// (ADR 0033); daemonfire.go that same composition for the daemon — the adopted
// name→Entry set a Firing resolves its schedule against, the `servers:` entry it binds to
// by name, and the unattended run composed over the pair (ADR 0034, ADR 0055);
// driverhost.go the Driver host — the process-scope steps every Driver opens once at start-up
// and tears down in one close (adr-0083-amend-1123);
// serverstats.go the per-server stats recorder — the Driver sink the session's boot and
// every Firing wrap Config.Events in, appending each upstream attempt to
// ~/.apogee/server-stats.jsonl while `server-stats:` is on (ADR 0085);
// gitstatus_host.go the footer's git-status host — one porcelain v2 status read, counted as a
// stream, and one background fetch, both through internal/gitexec, never prompting (no
// controlling terminal for the fetch) and never taking index.lock, with the fetch's transport
// flags closing the repo-local uploadpack, ext:: and gitProxy commands gitexec's refusal does
// not cover; gitactions_host.go the footer's git actions host beside it — the user's own fetch,
// pull (fast-forward only), push (never forced) and sync on that same transport, plus the branch
// list, switch and rebase (aborted on conflict), all with submodule recursion off (ADR 0108).
//
// The subcommands: headless.go is `apogee headless`, one prompt run to completion with
// nobody watching, and the binary's only distinct exit codes — with sigpipe_unix.go
// disarming SIGPIPE for its `--format json` Event stream, so a consumer that stops reading
// breaks the stream rather than the run (ADR 0075), and sigpipe_windows.go the no-op twin
// on the OS that has no such signal; daemon.go `apogee daemon`,
// the standing process behind the schedules file — seed, single-instance lock, load,
// adopt, live-reload, shut down — plus the timestamped stdout log that is its whole user
// interface (ADR 0034); daemoninstall.go `apogee daemon install`, which renders the host
// supervisor's unit from an embedded template and prints the one command that activates
// it, generating for any of the three OSes from a plan the caller resolved;
// probe.go `apogee probe`
// and the free host report its bare noun prints (ADR 0021); probemodel.go
// `apogee probe model`, the half that spends live tokens and records a fingerprint;
// probeterminal.go `apogee probe terminal`, which measures the terminal by painting on
// it and reading the cursor back, with probeterminal_windows.go putting the console
// into the mode a bubbletea session runs it in and probeterminal_other.go its POSIX
// no-op twin; probeconfig.go `apogee probe config`, which reads config.yaml the way a live
// reload does and reports its notices, a pending migration and every key's resolved value;
// probecontext.go `apogee probe context`, which composes a session's Config through the Firing
// composer's server-bound half, constructs an idle Agent and prints its Turn-1 context cost —
// the offline estimate of what apogee itself puts in front of the model (ADR 0079), or with
// `--live` the server's own Turn-1 count for one fixed one-word request, twice (as configured,
// then Bypass) when advise/shape Reactions are armed;
// mcp_login_fetch.go the terminal half of an MCP OAuth login — the loopback `/callback`
// listener the authorization server redirects to, the printed authorize URL, Enter to open
// it on a local desktop and a pasted redirect URL as the fallback, whichever arrives first;
// mcp_cmd.go `apogee mcp login|logout <name>` over that fetcher, and the startup login that
// offers an `auth: oauth` server with no usable token a login on stderr before the connect;
// project_cmd.go `apogee project adopt`, the terminal answer to each Allow rule the Project
// config proposes — adopt, not now or reject — which a running session applies live;
// undo.go `apogee undo <session-id> [confirm <generation>]`, the revert an unattended
// Firing has nobody to offer — it holds the session, opens its snapshot store from a fresh
// process and shows `/undo`'s own listing; the confirm quotes the generation the preview
// printed, as `/undo confirm` does (ADR 0074);
// update.go `apogee update [--yes] [--check]`, which refuses a managed install with its channel's
// upgrade command and replaces a release-archive install — staged, `--version`-checked, swapped —
// plus the start-up sweep of a Windows swap's `<exe>.old`; update_swap_unix.go its one-rename
// swap, and update_swap_windows.go the move-aside swap that renames back on failure (ADR 0097).
// auditsplit.go is the hidden `apogee audit-split`, the shipped `audit` recipe's scope split in
// Go — a thin shell over internal/auditsplit's Main, left out of --help as no public contract.
//
// The platform helper: confined_exec_linux.go intercepts the __confined-exec sentinel
// before Cobra, so the landlock backend can confine a subprocess by re-invoking this
// binary, and confined_exec_other.go is the no-op twin everywhere else — the macOS and
// Windows backends need no helper (confinement-execution-contract §2.3 / §2.6).
//
// And doc.go this map.
package main
