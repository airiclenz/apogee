package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// ----------------------------------------------------------------------------
// Construction surface (ADR 0001)
// ----------------------------------------------------------------------------

// Dial is the set of facts the engine dials an Upstream with: the endpoint, the bearer key, the
// wire, the request-extra passthrough and the API prefix. It is one plain value so a surface that
// carries a server binding states the five facts once, by embedding it, rather than field by
// field. The field docs below speak of Config, where the facts were first stated; they hold for
// every embedder.
type Dial struct {
	// Upstream — the local OpenAI-compatible LLM server (CONTEXT: Upstream).
	Endpoint string

	// APIKey is the bearer token sent as `Authorization: Bearer <key>` on every upstream
	// request. Empty — the local-server default — sends no auth header, so a keyless server
	// behaves exactly as it did before this field existed. The provider client redacts it from
	// server-echoed errors; it must never be logged, persisted, or shown by any consumer. One
	// key per session, because a session has exactly one Upstream (ADR 0024) — a different
	// server is a different invocation.
	APIKey string

	// Wire names the outbound protocol family the client at Endpoint speaks (CONTEXT: Wire; ADR
	// 0078): "openai" — chat-completions, the historical default — or "anthropic", the Messages
	// API. It is the bound `servers:` entry's `wire:` key, a per-server fact like Config.EffortDialect
	// and stated on the same construction surface for the same reason: a Driver that never
	// rebinds still dials with the wire its entry names (ADR 0031's Driver parity). The zero value
	// folds to "openai" at the dial (provider.WireFor), so a caller that names no wire opens
	// exactly the connection it opened before this field existed. Spelled as a string rather than
	// as provider.Wire because this package holds no provider import (ADR 0010); the conversion
	// happens once, at the dial seam.
	Wire string

	// RequestExtra is the bound `servers:` entry's `request-extra:` passthrough (ADR 0085): the
	// canonical JSON of an object the provider Client merges over every request body it encodes, or
	// "" when the entry names none. It is opaque here — the engine never reads inside it — and it is
	// a string rather than a map so Config stays comparable. The zero value sends exactly the bytes
	// sent before this field existed.
	RequestExtra string

	// APIPrefix is the bound `servers:` entry's `api-prefix:` — the path the server's standard API
	// hangs off, between Endpoint and `chat/completions`, `models` or `messages`. It rides the server
	// binding like Wire and RequestExtra (the bind, a `/server` switch, a routed delegation) and is
	// read at exactly one point: the dial, which hands it to the provider Client as written. "" is
	// `/v1`, the path every entry was dialled on before the key existed, and `/` means no prefix at
	// all; the two are never collapsed into one spelling here, the Client resolves them.
	APIPrefix string
}

// Config is the full construction surface. It carries the Upstream target, the
// autonomy posture, the host-supplied delegates, the extension registries, and the
// injected state roots. A zero Config is not valid; Endpoint and Events are the
// minimum. A struct (not functional options) because every field is a
// deliberate, reviewable seam and ADR 0001 speaks of state "injected via Config".
type Config struct {
	// Dial is the Upstream's dial facts — where it is, the key, the wire, the request
	// passthrough and the API prefix (Dial's own fields carry the contract). Embedded, so a read
	// spells cfg.Endpoint through promotion and a literal spells Dial: Dial{…}.
	Dial

	// Model is the model id sent on the wire. It MAY be empty at construction when the host
	// late-binds it — a host that starts before its Upstream is reachable constructs model-less
	// and binds the model it observes through Agent.Rebind (ADR 0024). Submit refuses until
	// something is bound, so an empty Model delays requests rather than allowing anonymous ones.
	Model string

	// StreamIdleTimeout bounds how long a streamed reply may stay SILENT — waiting for its
	// headers, or between two chunks — before the provider client cuts it and the loop re-streams
	// the request as a transient fault; bytes of any kind (reasoning deltas, keep-alive comments)
	// reset the clock. It rides every dial the engine makes — construction, a `/server` switch, a
	// routed spawn — and its value is the BOUND server's window: a switch or a routed target that
	// states one replaces it for that server's client (agent.UpstreamSpec / agent.DelegationTarget),
	// so a routed child's window may differ from the session's. ZERO DISABLES the cut: an
	// embedder's zero Config waits for as long as the server takes, and the engine never sees the
	// provider client's own default. The host folds in the bound server's window — its
	// `servers:` entry's own `stream-idle-timeout:`, else the top-level key (default 10m; 0 = off);
	// an embedder sets it directly.
	StreamIdleTimeout time.Duration

	// RestreamBudget is how many times one Turn re-sends its request after a transient Upstream
	// fault — an in-band 5xx/429, a mid-stream cut, a StreamIdleTimeout cut — before the Turn
	// fails, with the hold-off doubling between attempts (1 s, 2 s, 4 s). It is a POINTER so that
	// the zero Config keeps a re-stream: nil is the engine's default of three (an embedder's zero
	// Config, and every test Config, ride out three faults — contrast StreamIdleTimeout, whose
	// zero disables the cut), and a pointer to 0 never re-streams. It applies at every depth — a
	// delegate's Turn and the compaction summary's re-stream share it. The host folds in the
	// `re-stream-budget:` key (default 3; 0 = never); an embedder sets it directly.
	RestreamBudget *int

	// ServerName and ServerDescription name the Upstream in the HUMAN's words — the `servers:`
	// entry this session is bound to and the free-text `description:` beside it (ADR 0069). They
	// are never ROUTING facts: nothing routes, authenticates or budgets by them, so a Driver that
	// names neither — a bench arm, an embedder, every session before this existed — sends
	// byte-identical requests to one that does.
	//
	// The engine reads them in two places. The orientation block's Delegations line tells a model
	// offered `run_on` what the session seat actually IS, so its choice between the two seats is
	// an informed one rather than a guess about two opaque labels. And dialOptions stamps
	// ServerName (with Endpoint) onto every Client it builds as the server's identity for attempt
	// measurement (provider.WithServerIdentity, ADR 0085), so each UpstreamAttemptEvent names the
	// entry it measured — a label on the measurement, never an input to the request. Both are
	// optional and independently so — an unnamed server renders no name, an undescribed one no
	// description, and an unnamed server's attempts carry an empty Server.
	//
	// Like every other input of that block they are per-session constants (ADR 0023 §6): they move
	// only where the human moves the server, through SwitchUpstream's `/server` door, which is what
	// keeps the rendered line prefix-cache-stable for the life of a binding. A routed child is built
	// with its Delegation target's entry name as ServerName (DelegationTarget.binding), fixed for
	// that child's life, so its Config names the server it dials rather than the parent's.
	ServerName        string
	ServerDescription string

	// EffortDialect is the wire shape THIS server reads a thinking-effort intent in (CONTEXT:
	// Thinking effort; ADR 0060). It is a property of the SERVER rather than of the call — the
	// forced `effort-dialect:` a host configured, else what discovery saw — so it is stated once
	// here, at construction, and rides every request unchanged until Agent.Rebind states another.
	//
	// It is the CONSTRUCTION SEED, the mode/confine/scratch pattern: a Driver that never rebinds —
	// an unattended Firing, a bench arm, any embedder driving run.Once — reaches the same wire a
	// session reaches, which is what ADR 0031's Driver parity means here. The zero value
	// (EffortDialectNone) is the wire anchor: it keeps the historical chat_template_kwargs shape,
	// so a caller that names no dialect sends exactly the bytes it sent before this field existed.
	EffortDialect EffortDialect

	// Price is the bound `servers:` entry's `price:` (ADR 0093 decision 3): what a call to the
	// server this Agent is on costs, with whether the entry states one at all. It rides the server
	// binding like Wire and RequestExtra — the bind, a `/server` switch (UpstreamSpec), a model
	// rebind that restates the bound entry (RebindSpec) and a routed delegation (DelegationTarget)
	// each move it — and it is read at exactly one point: when a completed call's usage is
	// recorded, which prices that call once and for good. It never reaches the wire. The zero value
	// is "not priced", so a caller that names no price records every call as unpriced — counted,
	// never guessed (ADR 0093 decision 4).
	Price ServerPrice

	// Vision is whether the bound `servers:` entry accepts image input — a per-server opt-in, stated
	// on the construction surface like Wire. A server without it is never sent an image: a new
	// image is refused before it is sent, and an image already in history (a resumed session,
	// a switch to another server) goes out as the text `[image omitted: <name>]` in its place —
	// the history itself keeps it. The zero value is "no vision", so a caller that names nothing
	// sends exactly what it sent before this field existed.
	Vision bool

	// ServerEphemeral is whether the bound server is the EPHEMERAL entry a raw
	// `--endpoint`/`APOGEE_ENDPOINT` override builds for one run (ADR 0036 decision 6) rather than an
	// entry out of `servers:` — a fact about where the server came from, so advice about the server
	// can tell a user to add an entry instead of editing one that does not exist. It rides the server
	// binding like Vision: the bind and a `/server` switch (UpstreamSpec) state it, a routed child is
	// always on a configured entry (DelegationTarget states false), and a model rebind never touches
	// it. It never reaches the wire. The zero value is "a configured entry".
	ServerEphemeral bool

	// Autonomy.
	Mode   Mode // Plan / Ask-Before / Allow-Edits / Auto (the privilege ladder)
	Bypass bool // ADR 0006/0076 D9: armed advise and shape Reactions off, structure on (the hard-constraint floor)

	// ContextFillNotice switches the engine's context-fill notice on (ADR 0077 D1/D2): an
	// engine-origin ADVISE Reaction on post-tool-result that tells the model how far its
	// conversation has climbed toward the automatic Compaction line. It is NOT a Floor guard — a
	// guard corrects what the model sees after its own failure, this notice steers — so it is off
	// by default (the hard invariant: a model-facing behaviour above the Floor ships off until
	// bench evidence turns it on), it is switched off by Bypass like every advise reaction, and it
	// lives beside Bypass rather than inside Floor. It is the CONSTRUCTION SEED of the live
	// Generation's member of the same name (Generation.ContextFillNotice), which the settings
	// surface swaps whole; a child inherits the parent's LIVE value at spawn.
	ContextFillNotice bool

	// StableSystemMessage, GitToolsNeedRepo, EmptyRetryLadder, FirstWriteNudge and
	// ReasoningOffAfterStall are the construction seeds of the live Generation's members of the same
	// names: five model-facing switches that are off at their zero value and ship OFF until a bench
	// arm turns them on, each taken away by Bypass through its Generation accessor
	// (Generation.StableSystemMessageOn and its siblings). StableSystemMessage has passed its bench on
	// local servers, so apogee's own config resolves it to StableSystemAuto. A child inherits the
	// parent's LIVE values at spawn, as it does ContextFillNotice.
	StableSystemMessage    StableSystemMode
	GitToolsNeedRepo       bool
	EmptyRetryLadder       bool
	FirstWriteNudge        bool
	ReasoningOffAfterStall bool

	// Unconfined tunes Auto's blast radius (ADR 0012), and fences argv reactions in every mode.
	// false — the zero value, so a Config that omits it confines, as FloorConfig's Disable
	// fields keep their guard on — fences subprocess writes to the workspace under OS
	// confinement (network open, MCP gated); true ("I am the sandbox") runs Auto unconfined,
	// safe only inside a VM. The shipped host maps the GLOBAL-only `confine-to-workspace:`
	// key to it by negation (a project config cannot loosen it — the hostile-repo footgun is
	// closed). It is the construction seed: the live value is the Agent's ConfineToWorkspace,
	// which the loop reads in the dispatch disposition.
	Unconfined bool

	// ConfineWritablePaths and ConfineNetworkAllow extend the confinement box beyond the
	// workspace root (confinement-execution-contract §7): the toolchain cache/temp dirs a
	// confined `go build`/`pip` needs to write, and the optional network tightening list.
	// A ConfineWritablePaths entry is normally a directory; a regular file is accepted too,
	// and on the landlock backend grants writes to that file in place only (no unlink or
	// rename-over, and nothing else in its directory). No config key spells either; an embedder sets them on Config. The loop confines
	// a subprocess to WorkspaceDir ∪ ConfineWritablePaths with ConfineNetworkAllow as the
	// box's NetworkAllow. Empty NetworkAllow leaves the network open (the ADR 0012 default).
	ConfineWritablePaths []string
	ConfineNetworkAllow  []string

	// ScratchDir is this session's own scratch directory OUTSIDE the workspace
	// (`~/.apogee/scratch/<session-id>/` under the shipped composition root) — the one place a
	// confined subprocess may write besides the workspace itself, so scratch work has somewhere
	// safe to land instead of improvising into the project tree (the 2026-08-22 clobber incident).
	// ConfinementBox() folds it into WritablePaths and names it on the box's own ScratchDir — the
	// dir a confined spawn seeds the toolchain's temp and cache variables beneath
	// (subprocess.ScratchEnv) — and the host owns its lifecycle: minting the
	// per-session path, creating it, and garbage-collecting stale siblings. Empty — the default,
	// and what a Driver that manages no sessions passes — adds nothing, leaving the box exactly
	// what it was before this field existed. It is the construction seed; the live, session-
	// following value is Agent.SetScratchDir's (the mode/confine pattern).
	ScratchDir string

	// Host-supplied delegates. The host (TUI / bench / embedder) owns these.
	Approver  Approver  // the human-in-the-loop gate; required unless Mode==Plan
	Asker     Asker     // free-text Q&A delegate for the ask_user tool; nil ⇒ ask_user is not registered (P3.11)
	Presenter Presenter // document-presentation delegate for the present_document tool; nil ⇒ present_document is not registered (ADR 0019)
	Confiner  Confiner  // nil ⇒ no confinement ⇒ Auto is refused (ADR 0004)
	// Namer names a delegation whose sub_agent call carried none, out of band and concurrently
	// with the child (ADR 0068). nil ⇒ naming never fires and every unnamed run keeps the
	// delegated task's first line, which is what the bench, an embedder and every test compose.
	Namer  DelegationNamer
	Events EventSink // where typed Events are pushed; required

	// Report is where the engine writes a one-line operational report the USER should see but the
	// MODEL should not: a sync-lane reaction whose command failed, timed out or could not be
	// spawned. It is the in-loop twin of the observe lane's report seam (RunnerOptions.Report), so
	// a Driver renders both failures the same way, and it carries no Event semantics of its own —
	// the firing is booked separately as a ReactionFiredEvent with Action "failed".
	//
	// nil (the default) DROPS the line: a Driver with nowhere to put it — the bench, an embedder,
	// every test that composes a bare Config — is byte-identical to one built before this field
	// existed. It may be called from the loop goroutine, so a Driver that renders on another one
	// hands the line over rather than blocking on it.
	Report func(msg string)

	// InterjectionPending answers "is a user message staged for this top-level agent, waiting for
	// the boundary Interject commits it at?" — a host-supplied predicate the engine consults when
	// it is about to START a delegation. A queued message pre-empts the sub-agents of the running
	// delegation group that have not started yet: each is skipped with an explicit error-shaped
	// tool result instead of run, the children already running finish untouched, and the message
	// lands at that boundary as an ordinary Interjection (ADR 0025). It is a predicate and nothing
	// more — the engine never reads the message through it, never drains the host's queue, and
	// commits nothing before the boundary.
	//
	// nil (the default) never pre-empts: a Driver that stages no messages — the bench, an
	// embedder, every test that composes a bare Config — is byte-identical to one built before
	// this field existed. It may be called from the dispatching goroutine and, under a fan-out,
	// from the pool workers at once, so the host makes it goroutine-safe.
	InterjectionPending func() bool

	// Inspector arms the raw-protocol capture (`ui.inspector` in config.yaml): with it set, the
	// engine observes the Upstream client's own bytes and reports each model call's request body
	// and response payload to Events as a WireEvent, stamped with the emitting Agent's identity
	// like every other Event. It is a DEBUGGING view of traffic the engine already builds and
	// parses — nothing is retained here, and the credentials never travel (headers are not part of
	// the capture, by construction in internal/provider).
	//
	// false (the default) installs no observer at all, so the capture paths never run and a session
	// that leaves it alone is byte-identical to one built before this field existed. It is read at
	// CONSTRUCTION: New, Resume and a routed sub-agent spawn arm from it, and SwitchUpstream
	// re-arms the client it rebuilds, but nothing re-reads it mid-session — a host that flips it
	// applies the change by starting again.
	Inspector bool

	// Extension points. nil ⇒ the built-in defaults.
	Tools *ToolRegistry // open extension point (ADR 0002)

	// ToolsForRoster is the host's builder for the set it injected through Tools, called with the
	// bound Model profile's roster axis at every Server fallback rehome (ADR 0105), whether or not
	// that roster differs from the one the set was built under. It is the one exception to "an injected
	// Tools is the host's verbatim" (ADR 0057 bounds, amended 2026-11-02): the HOST rebuilds its own
	// assembly under the fallback's roster, so the engine still composes nothing over a host set.
	//
	// It is consulted at a rehome only, on the Agent's own goroutine at the request boundary, and
	// only while the set is the host's (an engine-composed set re-composes itself); a nil return
	// keeps the set in place. A sub-agent never inherits it: a child's set is the narrowed subset
	// it was spawned with. nil (the default) leaves an injected set standing across a rehome.
	ToolsForRoster func(roster ToolRosterDelta) *ToolRegistry

	// Reactions are the Reactions armed BESIDE the engine's own builtins (ADR 0076 D1): the
	// seven Floor guards fire first at every seam, then these, in registration order. A host
	// arms a Go reaction here to observe or shape a Turn without touching the engine — the door
	// that replaced the bench's experimental hook (ADR 0076).
	//
	// Each entry must pass Reaction.Validate at construction, and no entry may reuse a builtin's
	// ID or another entry's: the ReactionFiredEvent, the identity projector and the provenance
	// ledger all key on the ID, so two reactions answering to one name make every attribution
	// ambiguous. A failure here fails construction — an invalid or shadowed reaction never
	// silently does nothing.
	//
	// Every entry is inherited by each sub-agent this Agent spawns; Reaction.TopLevelOnly is
	// the per-entry opt-out. Nil/empty arms nothing beyond the builtins, which is what a stock
	// install runs.
	Reactions []Reaction

	// ObserveRunner is the Driver-built Runner that fires the user's observe lane (ADR 0076 A8) —
	// the other half of what one Generation moves. The Agent holds it so that ONE call swaps both
	// halves: SetReactions arms Floor, Bypass and the sync lane, then hands the observe list to
	// ObserveRunner.Replace — and only when the list actually moved, because a Replace retires the
	// Runner's running generation. It is the same Runner a Driver decorates Events with; the
	// Agent never emits an Event through this field. The one other thing it hands it is the
	// session-started notice (ObserveRunner.SessionStarted): the top-level Agent tells it once per
	// Session boundary — at the end of New and Resume, and after a successful ClearContext or
	// RestoreSession — and, between a boundary and the session's first user message, the narrowed
	// notice (ObserveRunner.SessionStartedFor) for the session-started entries a SetReactions swap
	// newly armed. It also hands it the
	// compaction-finished notice (ObserveRunner.CompactionFinished) once after every fold that ran.
	// A delegate never does any of these.
	//
	// nil (the default) holds no Runner: SetReactions still validates and reports the observe lane
	// but swaps nothing, and no session-started or compaction-finished notice is fired, which is
	// what the bench and every test that composes a bare Config run.
	ObserveRunner ObserveRunner

	// Observe is the observe list ObserveRunner was built from — the CONSTRUCTION SEED of the live
	// Generation's member of the same name (Generation.Observe), which SetReactions compares a new
	// generation's list against, so an edit that leaves the observe rows alone never retires the
	// Runner. It is validated at construction like a swapped-in observe lane and never armed by the
	// Agent: the observe lane is the Runner's. Nil/empty with a Runner built over a non-empty list
	// makes the first swap re-hand that list, which costs one Runner generation and nothing else.
	Observe []Reaction

	// Sync is the user's sync lane — the CONSTRUCTION SEED of the live Generation's member of the
	// same name (Generation.Sync), the advise and gate entries a `reactions:` file resolves to. New
	// and Resume arm it before their session-started announcement, with the checks and the
	// workspace scoping SetReactions applies to a swapped-in lane, so a session-started advise entry
	// runs at the construction boundary and a lane SetReactions would refuse fails construction with
	// the same error. Nil/empty arms nothing; a later SetReactions replaces it whole. A sub-agent
	// never takes it: a child inherits the lane on Config.Reactions instead.
	Sync []Reaction

	// BindProjectRun is handed the Agent's fenced runner for an adopted repo reaction's
	// observe-lane `run:` (ProjectRun, ADR 0104 §8) once the Agent New or Resume builds is in
	// place — the Driver's Runner is built before that Agent exists, so it reaches the runner
	// through this late bind rather than at its own construction. A sub-agent never binds. nil
	// binds nothing, and a Runner left unbound refuses every repo `run:` rather than run it
	// outside the fence.
	BindProjectRun func(run ProjectRun)

	// MCP resolves a user reaction's MCPHandler to a call on a connected MCP server
	// (adr-0076-amend-1029). The engine never imports an MCP client, so a Driver that dials servers
	// injects this resolver and the reaction lanes call through it. nil (the default) is a Driver
	// that dials no MCP server — headless, the daemon, the bench and every test that composes a bare
	// Config — where an MCPHandler entry is inert: an advise entry contributes nothing and a gate
	// escalates to ask. A sub-agent inherits it with the rest of its parent's Config.
	MCP MCPResolver

	// PinMoved is told, wire-silently, that an adopted repo reaction's spawn (or MCP call) was just
	// refused because the project files its adoption pin holds moved since the user said yes (or
	// could no longer be checked) — ADR 0104 §4. The refusal promises the entry is proposed again; this is
	// the cue a Driver with an adoption pane turns into a config re-read, so that pane asks again
	// at the next idle moment rather than at the next config edit or restart. It carries nothing:
	// the re-read resolves the Project config afresh and finds the moved entry itself.
	//
	// nil (the default) drops the cue: a Driver with no pane — headless, the daemon, the bench,
	// every test that composes a bare Config — is byte-identical to one built before this field
	// existed. It is called once per refused spawn or call, from the loop goroutine for a sync-lane
	// entry and from the observe lane's workers for a `run:` entry — a command or an `mcp:` tool —
	// so it must be goroutine-safe and must not block. A sub-agent inherits it with the rest of its
	// parent's Config.
	PinMoved func()

	// Skills resolves the user's attached skill IDs (UserInput.SkillIDs) to their injectable
	// bodies; nil ⇒ no skills are wired and any attached ID is reported and dropped. It is an
	// interface defined here (not the concrete internal/skills catalog) so the loop fulfils the
	// SkillIDs seam without domain importing skills — the dependency flows toward domain (ADR
	// 0010). The host (cmd/apogee) loads the catalog and injects it. A resolver that also
	// implements workflow.RecipeSource serves the recipes a leading "/<id>" starts (ADR 0087 D6);
	// one that does not starts none, and every "/<id>" attaches the skill's body as before.
	Skills SkillResolver

	// SkillLookup lets the MODEL search that same catalog mid-Turn through the load_skill tool
	// (ADR 0065); nil ⇒ load_skill is not registered, so the model is never offered a door onto a
	// catalog nothing can answer for. It is separate from Skills above because the two seams are
	// separate questions — resolving ids the user attached versus ranking a query the model wrote
	// — and a Driver may wire either alone. The host (cmd/apogee) injects the same *skills.Provider
	// into both, so a mid-session reload is one catalog for the user's "/id" and the model's query
	// alike.
	SkillLookup SkillLookup

	// ConfigDir is the injected apogee home — no implicit ~/.apogee (ADR 0001). The bench points
	// it at an ephemeral dir so a sim run never touches the user's own state. The probe records
	// `apogee probe model` writes and compares against live under it. Its sibling LibraryDir
	// went with the retired `library` lab row and the observation store only that row read
	// (v0.20.0, ADR 0071).
	ConfigDir string

	// WorkspaceDir is the sandbox root the built-in file tools are scoped to when
	// Config.Tools is nil. Empty ⇒ no default tools are wired (the host must inject
	// Config.Tools to give the Agent any tools). The bench points it at an ephemeral
	// workspace so a file-edit task never escapes its sandbox (ADR 0001 isolation).
	WorkspaceDir string

	// ProjectRoot is the Project root (ADR 0096 §1): the folder whose `.apogee/` holds the project's
	// config and skills — the nearest `.apogee/` from WorkspaceDir up to the git top-level, the
	// workspace itself otherwise. Empty ⇒ no Project root, which is what a workspace that is the
	// user's home resolves to and what an embedder that names none gets. The host resolves it; the
	// engine only reads it.
	ProjectRoot string

	// ReadMounts names the read-only trees OUTSIDE WorkspaceDir that the built-in READ-ONLY file
	// tools (read_file, list_dir, grep, find_files, present_document) may reach — plus copy_file's
	// SOURCE, which is itself a read (2026-08-12); that tool's destination stays workspace-fenced
	// like every other write. Its three mounts and the contract they share (read-only, absolute
	// addresses only, evaluated LIVE once per tool call, zero ⇒ workspace-only) are documented once,
	// on domain.ReadMounts. It applies to the DEFAULT tool set only, like DisabledTools: an injected
	// Config.Tools is the host's own assembly and is taken exactly as given.
	//
	// It is a GENERIC seam and the engine never defaults it: the TUI mounts its skill source dirs
	// (Roots) and apogee's shipped skills (Virtual) through it, but nothing here knows what a skill
	// is — any Driver can mount whatever its user has opened up (ADR 0031). Resolving Roots to real
	// paths is where the TRUST decision lives, and it belongs to the host: a dir a WORKSPACE
	// contributed has to be vouched for by whoever knows which base it may not leave (the TUI's
	// skill provider makes that call in its ReadRoots). Roots is also what the orientation
	// announces as the read-only LIBRARY roots.
	//
	// Scratch is a func rather than a copy of ScratchDir because the dir MOVES: ScratchDir is the
	// construction seed and Agent.SetScratchDir moves the live value at every session boundary,
	// while the tools are built once from this Config — so the host that moves it is the host that
	// answers here (the TUI's engine holder; a Firing's fixed dir). A host sets the mounts it owns
	// as sub-fields, never as a whole value: the TUI and a Firing fill Scratch after the projection
	// filled Roots and Virtual, and a whole-value assign would wipe those.
	ReadMounts ReadMounts

	// ExternalEffects is the single injectable boundary for non-forkable effects
	// (network, MCP). nil ⇒ live. The bench injects a deterministic stub for v1;
	// record/replay slots in behind the same interface later (ADR 0008).
	ExternalEffects ExternalEffects

	// WebSearchEndpoint is the search backend the web_search tool sends a query to
	// (P3.11). DEFAULT-ON: empty ⇒ the tool falls back to its built-in DuckDuckGo
	// provider (no API key needed); the sentinel "off" disables it (a graceful "web
	// search is disabled", never a crash). The host folds a configured endpoint in from
	// config.yaml.
	WebSearchEndpoint string

	// DisabledTools names built-in tools the Agent must not be given — the roster switch the
	// host folds in from `tools.disabled:` in config.yaml. A named tool is left out of the set
	// built when Config.Tools is nil, so it is neither offered to the model nor dispatchable (a
	// call naming it is refused as an unknown tool). Empty/nil ⇒ the whole default menu, the
	// byte-identical default. A name matching no tool is ignored — pruning a roster must not be
	// able to stop an Agent from being constructed — so a host that can warn should check the
	// list against tools.KnownToolNames before it gets here.
	//
	// It is the GLOBAL rung of the roster precedence ladder — profile > global > build default
	// (ADR 0057) — so it is the default word on a tool rather than the last one: a matching
	// Config.Profile's Tools axis re-enables what it names. See EnabledTools for the ladder.
	//
	// It applies to the DEFAULT set only: an injected Config.Tools is the host's own assembly and
	// is taken exactly as given (ADR 0001 — the registry is injectable, and an embedder that
	// builds one has already said what it wants).
	DisabledTools []string

	// EnabledTools names built-in tools the Agent must be given even though this build leaves
	// them OUT of the default menu — the host's `tools.enabled:` list, the lift a tool
	// registered default-off needs (domain.DefaultOffTool, ADR 0057). It is the enable direction
	// of the switch DisabledTools spells: a name here puts such a tool back on the set built
	// when Config.Tools is nil, so it is both offered to the model and dispatchable. Empty/nil ⇒
	// nothing is lifted — the byte-identical default, and today the whole state, since no
	// built-in tool ships default-off.
	//
	// These two lists are the GLOBAL rung of the roster precedence ladder — profile > global >
	// build default (ADR 0057): a matching Config.Profile's Tools axis overrides them per tool,
	// and they in turn override a tool's own default-off registration. A name in BOTH global
	// lists is a conflict DISABLED wins — fail closed — and, like a name matching no tool, one
	// the HOST reports: construction has nowhere to put a warning, and a roster the user is
	// editing must never be able to stop an Agent from being built (see DisabledTools).
	//
	// Like DisabledTools it applies to the DEFAULT set only: an injected Config.Tools is the
	// host's own assembly and is taken exactly as given (ADR 0001).
	EnabledTools []string

	// URLAllowHosts and URLDenyHosts are the host layer of the url-safety guard — the hosts
	// web_fetch / http_request / web_search and the sync lane's advise/gate webhooks may reach, and
	// the hosts they may not — which the host folds in from `url-safety:` in config.yaml. Deny wins
	// over allow; a non-empty allow list restricts to exactly those hosts and their subdomains;
	// empty/nil ⇒ every host, the byte-identical default before the key existed.
	//
	// They can only ever TIGHTEN: the guard's default-on, resolved-IP SSRF floor is not reachable
	// from configuration at all (security.URLGuard.DisableIPFloor is a code-level opt-out), so a
	// Config carrying these fields adds denials and never removes the floor. Entries are normalised
	// to the dialled host form when the guard is built (security.NewURLGuard), so an entry written
	// with mixed case, a trailing root dot, non-ASCII, or an IPv6 literal in brackets still matches.
	//
	// For the network tools, like DisabledTools, they apply to the DEFAULT tool set only: an
	// injected Config.Tools is the host's own assembly and is taken exactly as given (ADR 0001).
	// The sync lane's webhooks read them whatever the tool set: runSyncWebhook builds its guard
	// from these fields, injected Config.Tools or not — with the SSRF floor off, as for a
	// configured MCP endpoint, because a webhook URL is the operator's own (ADR 0012). They are
	// read off the Config the Agent was built with: SwapTools moves the network tools onto another
	// guard but never these fields, so the sync lane's webhooks keep the lists the Agent was
	// constructed under.
	URLAllowHosts []string
	URLDenyHosts  []string

	// SecretEnvVars names environment variables the execution tools (terminal, python_exec,
	// run_tests) must drop from the environment they hand a subprocess — the caller-named half of
	// a scrub whose fixed half is apogee's own APOGEE_API_KEY. The host folds in the variables its
	// configured key sources read (`api-key-env:`, ADR 0047): a key the operator exported into the
	// shell apogee was started from is otherwise inherited by every subprocess whose contents the
	// MODEL chose, where reading it and sending it somewhere is one command away. Empty/nil ⇒ only
	// apogee's own names are dropped, byte-identical to the scrub before this field existed.
	//
	// Names are compared case-insensitively (Windows environment names are one variable in either
	// spelling), and a name nothing in the environment matches is simply not there to drop. Like
	// DisabledTools it applies to the DEFAULT tool set only: an injected Config.Tools is the host's
	// own assembly and is taken exactly as given (ADR 0001).
	SecretEnvVars []string

	// SecretEnv is the same scrub as a live holder the host can widen mid-session (a Project config
	// entry adopted while the session runs, ADR 0104 §12). Set, it OUTRANKS SecretEnvVars: the
	// default execution tools and the sync Reaction lane read it at every call (SecretEnvNames), so
	// the host seeds it with the list it would have put in SecretEnvVars. nil ⇒ SecretEnvVars,
	// fixed for the Agent's life — every embedder that never sets it keeps exactly that.
	SecretEnv *SecretEnv

	// SecretValues is the feed through which the DEFAULT tools read the engine's secret value set —
	// the resolved values output redaction replaces with "[redacted]" — at each call, so a scrub
	// widened or a key rebound mid-session reaches the next call with no rebuild. The Agent FILLS
	// it: a top-level Agent binds it to its own live set at construction, creating one first when
	// the host left this nil, so the roster the engine composes reads it; a host that assembles its
	// own tools through tools.HostToolsOf seeds one here before it constructs the Agent, and its
	// tools then read the set the Agent binds. A delegate never rebinds it. nil ⇒ the tools read no
	// values and check nothing.
	SecretValues *SecretValues

	// Profile describes how apogee equips and speaks to the configured model (CONTEXT: Model
	// profile) — its tool-call format, its inline thinking-channel style, and the tool roster it
	// is equipped with (ADR 0057 decision 1) — so the loop selects the matching tool-call parser
	// and content-stripper at the parse seam. A ZERO Profile == native tool calls with no inline
	// thinking and no roster deltas == today's exact behaviour (the byte-identical anchor): a
	// native profile selects no-op parsers, so the content path is unchanged. The host folds a
	// configured profile in from config.yaml; an embedder sets it directly. It is declarative
	// DATA translated to internal/processing's parsers at the boundary (ADR 0010) — not the
	// parsers' own config types, which cannot move up the DAG since processing imports domain.
	Profile ModelProfile

	// SystemPrompt is the system-prompt TEMPLATE (ADR 0023) — internal/prompt's four
	// placeholders ({{workspace}}, {{datetime}}, {{mode}}, {{scratch}}) — rendered FRESH per request by
	// the loop and seeded as the first system message of the wire request. It is a template,
	// not a rendered string, because two inputs are live (the date, the autonomy mode). It is
	// request-scoped only: never committed to history, never in the snapshot. "" (the
	// default) seeds nothing — the byte-identical no-prompt anchor. The host folds a
	// configured template in from config.yaml (file-only); an embedder sets it directly. An
	// unknown placeholder fails construction (New/Resume), like a bad Profile.
	SystemPrompt string

	// ContextFiles are the workspace context files folded into the standing system content —
	// the RESOLVED names to look for, in inclusion order; nil or empty ⇒ the feature is off.
	// Each name is workspace-relative (joined to WorkspaceDir): it must be relative and must
	// not escape the workspace, or construction fails naming the offender. The list is an
	// INCLUSION set, not a priority chain — every listed name that exists is included, and a
	// name that does not exist is simply skipped, because discovery is the feature.
	//
	// Content is DATA, never a template: it is carried beside SystemPrompt rather than
	// concatenated into it and is never run through internal/prompt, so a repo's own
	// {{braces}} reach the model verbatim and can never fail startup. The files are read at
	// SESSION BOUNDARIES only — construction, /clear|/new, a live restore — so a mid-session
	// edit never swaps the content under a running session (KV-cache stability), and a
	// sub-agent inherits the parent session's bytes rather than re-reading. Like SystemPrompt
	// the content is request-scoped: never committed to history, never in the snapshot. The
	// host folds a configured list in from config.yaml (file-only); an embedder sets it
	// directly.
	ContextFiles []string

	// ParallelAgents is the width of a depth-0 sub-agent fan-out (CONTEXT: Parallel agents, ADR
	// 0039): how many of ONE reply's `sub_agent` calls the loop may run at the same time. < 2 means
	// serial — the byte-identical floor this engine has always run at — and the engine treats it as
	// a WIDTH, never a promise: it is an upper bound the dispatch may fall short of (a reply with
	// one delegation runs one), and nothing reserves capacity against it.
	//
	// It is a property of the SERVER rather than of the session — a llama.cpp server serves
	// `--parallel N` requests at once, each in its own slot — so the host resolves it per bound
	// server (the entry's `parallel-agents:` pin, else that server's /props total_slots, else the
	// entry's default width — 4 for a keyed entry, 1 otherwise) and re-states it when the session
	// moves. An embedder sets it directly; 0 is the safe default that asks for nothing.
	ParallelAgents int

	// Budget / Compaction knobs (context/) are structural and load-bearing — they
	// run even under Bypass. Defaults are sane; overrides are advanced.
	Context ContextConfig

	// Delegation bounds what a sub-agent run may spend. Like Context it is structural — it
	// stays on under Bypass — and it applies to CHILD agents only: the main loop is the
	// human's to stop, a delegate's is nobody's.
	Delegation DelegationConfig

	// Workflow bounds the second chances an engine-run Workflow gives an item and says whether a
	// background workflow's end wakes the agent (ADR 0087, ADR 0089). Its zero value is the
	// documented defaults, so an embedder's bare Config runs a workflow the way the file-less host
	// does.
	Workflow WorkflowConfig

	// ApogeeExecutable is the path of the apogee binary a recipe's script stage names as
	// `{apogee}` — how a shipped recipe calls apogee's own hidden subcommands (`{apogee}
	// audit-split`) on every OS without a shell script. apogee's own Drivers set it to the running
	// binary (os.Executable); the engine reads no process global to find it (ADR 0001). An
	// embedder whose recipes write `{apogee}` must set it to an apogee binary; empty ⇒ such a stage
	// fails with a sentence naming this field, and every other stage runs as before.
	ApogeeExecutable string

	// OffersBackground is an embedder's opt-in to background Workflows (ADR 0089 D1) on the tool
	// set the ENGINE composes (Config.Tools nil, a WorkspaceDir set): true hands it to the roster
	// assembly, so fan_out publishes `background` and the workflow control tool is offered wherever
	// the roster lifts `workflow` (both are default-off, so EnabledTools or the profile axis must
	// still name them). Only a Driver with a conversation to go on sets it — one that keeps talking
	// while a workflow runs and hands the agent the finish note when it ends (TakeWorkflowNotes);
	// a headless run or a daemon firing has nothing for a background workflow to run beside and
	// leaves it false. False ⇒ exactly the roster before the field existed: no `background`, no
	// workflow tool. It rides the Config every roster re-composition reads, so a model switch
	// (Rebind) or a profile edit (SetProfile) keeps it. An injected Config.Tools ignores it — the
	// host's assembly says for itself whether its fan_out offers `background`.
	OffersBackground bool

	// Floor opts individual Floor guards OUT. Like Context and Delegation the guards are
	// structural — they stay on under Bypass — and, being Disable… bools, the ZERO value keeps
	// every one of them ON: an embedder that constructs a bare Config gets the floor.
	Floor FloorConfig

	// DangerousRules is the dangerous-action guard's ruleset (ADR 0012): the rules the floor that
	// hard-refuses or force-gates a catastrophic call runs on, already merged by the host from the
	// shipped set and the `dangerous-rules:` key (security.MergeDangerousRules — a global file may
	// add and remove, a Project config only add, and only stricter). Nil ⇒ the shipped ruleset as
	// it is (security.DefaultDangerousRules), so an embedder that constructs a bare Config gets
	// the floor; a non-nil EMPTY slice ⇒ no rules at all, which is what a global `remove:` of every
	// shipped id asks for and must not bring the shipped set back. Like Floor it is structural and
	// stays on under Bypass; the circuit breaker beside the guard is not configured here.
	DangerousRules []DangerousRule

	// AllowRules is the effective set of Allow rules (ADR 0096 §2, §3): the persisted yeses that
	// answer an ORDINARY Approval gate — ask-before's, allow-edits' and Auto's static gate for a
	// backend that cannot be confined — without consulting the Approver. A `terminal` rule is a
	// word prefix every simple command of the line must match (security.MatchAllowRules); an MCP
	// rule names one server whose every tool call it answers. A rule answers nothing else: a
	// refusal stays a refusal, and a forced gate — a Tier-2 speed-bump, a Reaction's `ask`, the
	// runtime confine-fallback demote — still asks. The host resolves the set (every global rule,
	// then every ADOPTED project rule — a proposed or rejected one never reaches here); nil ⇒ no
	// rules, exactly the gates before the key existed. It only SEEDS the engine: the live set is
	// swapped with Agent.SetAllowRules and is shared by every agent of the tree.
	AllowRules []AllowRule

	// UndoSnapshots is the human's `undo-snapshots:` answer carried to the Driver that opens the
	// session's undo store — the snapshot-backed journal that makes `/undo` survive a relaunch and
	// reach every write, not only the ones that went through apogee's own funnel (ADR 0074).
	//
	// The ENGINE never reads it: it records into whatever journal it was handed (Agent.SetJournal)
	// and knows nothing of git or of where the objects live. It rides on the Config because that is
	// what an unattended Firing is composed from — a headless or daemon run resolves its own home
	// and session id and opens the store itself, and a flag it could not read there would make the
	// key silently a TUI-only one.
	//
	// The zero value is FALSE, unlike the Floor gates above, and honestly so: a Driver that wires
	// no store gets ADR 0051's in-memory journal, which is what an engine constructed bare has
	// always had. The default-on lives in the config key, where the human can see it.
	UndoSnapshots bool
}

// MCPResolver turns an MCPHandler's server alias and the server's own tool name into the call a
// reaction makes (Config.MCP, adr-0076-amend-1029). project is true for an adopted repo reaction:
// the resolver refuses one whose server is not its own Project config's. A non-nil error — the
// server not connected, the tool missing, the wrong layer — is a handler failure, reported as one;
// it is never a load error, since the live server set can change under a loaded configuration.
type MCPResolver func(server, tool string, project bool) (MCPCall, error)

// MCPCall calls the resolved tool with args — the handler's static arguments plus, under its
// payload argument, the Moment's SeamPayload object — and returns the tool's text blocks joined as
// the answer, read as an argv handler's stdout. An empty answer is silence, not a failure. A
// non-nil error — the tool reporting an error, a transport failure, a missed deadline — is a
// handler failure carrying the server's text. ctx carries the reaction's deadline.
type MCPCall func(ctx context.Context, args json.RawMessage) (string, error)

// ServerPrice is one server's Price with its presence typed in (ADR 0093 decisions 2 and 4): Rate
// is what a call there costs and IsStated says whether the entry has a `price:` at all. The flag is
// what tells an unpriced server from one priced at zero — a free tier is a real price, and an
// unpriced call is counted as unpriced rather than as free. The zero value is the unpriced server.
// It holds no pointer, so Config stays comparable.
type ServerPrice struct {
	Rate     Price
	IsStated bool
}

// Of prices one call at s: the amount in millionths of the currency unit (Price.Of) and true when
// the server is priced, 0 and false when it is not.
func (s ServerPrice) Of(prompt, cached, completion int) (int64, bool) {
	if !s.IsStated {
		return 0, false
	}
	return s.Rate.Of(prompt, cached, completion), true
}

// DangerousTier is the severity a DangerousRule asserts when it matches, spelled the way the
// `dangerous-rules:` key spells it.
type DangerousTier string

const (
	// DangerousTierAsk forces the Approver even in Auto — Tier 2, a speed-bump the human answers.
	DangerousTierAsk DangerousTier = "ask"
	// DangerousTierRefuse refuses the call outright, in every mode — Tier 1, no per-call override.
	DangerousTierRefuse DangerousTier = "refuse"
)

// DangerousRule is one rule of the dangerous-action guard (Config.DangerousRules), the engine-side
// spelling of security.Rule, which the engine converts it to when it builds the guard. ID is the
// stable name a global config removes a rule by; Pattern is a Go regexp matched against the call's
// normalized text (whitespace-collapsed, lower-cased, `\` folded to `/`); Reason is the human-facing
// why and Hint the model-facing way out. WritesOnly, ShellWriteView and SegmentedView carry the
// three inspection classes a shipped rule may opt into (see security.Rule); a rule written in a
// config file sets none of them, so it is matched against the full text of every call.
type DangerousRule struct {
	ID             string
	Pattern        string
	Tier           DangerousTier
	Reason         string
	Hint           string
	WritesOnly     bool
	ShellWriteView bool
	SegmentedView  bool
}

// AllowRuleKind is the tool family an AllowRule answers for, spelled the way the `allow:` key spells
// its two lists.
type AllowRuleKind string

const (
	// AllowRuleTerminal rules are word prefixes of a `terminal` command line.
	AllowRuleTerminal AllowRuleKind = "terminal"
	// AllowRuleMCPServer rules each name one MCP server (its alias) whose every tool call they
	// answer.
	AllowRuleMCPServer AllowRuleKind = "mcp-servers"
)

// AllowRuleLayer is where an AllowRule came from — a config file, or apogee itself for a built-in
// rule — and what the transcript names when the rule answers a call ("allowed by project rule `go
// test`").
type AllowRuleLayer string

const (
	// AllowRuleGlobal is a rule from the user's own global config, live as written.
	AllowRuleGlobal AllowRuleLayer = "global"
	// AllowRuleProject is a rule from the Project config, live only while its exact text is
	// adopted (ADR 0096 §4).
	AllowRuleProject AllowRuleLayer = "project"
	// AllowRuleBuiltIn is a rule apogee itself ships (BuiltInAllowRules), live while the global
	// `builtin-allow-rules` key leaves it on (ADR 0115). Its text names the rule; what it covers is
	// a stricter match the engine owns, never the word prefix a user rule's text is read as.
	AllowRuleBuiltIn AllowRuleLayer = "built-in"
)

// BuiltInGitFetchRule is the text of the built-in rule that answers a plain `git fetch` of a
// remote the repository configures (ADR 0115).
const BuiltInGitFetchRule = "git fetch"

// BuiltInAllowRules is every Allow rule apogee ships, each of layer AllowRuleBuiltIn, in the order
// a surface lists them: the one table the engine's matcher and the settings rows read. Each call
// returns a fresh slice the caller may keep.
func BuiltInAllowRules() []AllowRule {
	return []AllowRule{
		{Kind: AllowRuleTerminal, Text: BuiltInGitFetchRule, Layer: AllowRuleBuiltIn},
	}
}

// AllowRule is one effective Allow rule (Config.AllowRules): the family it answers for, its text
// exactly as the file spells it — a word prefix for a terminal rule, a server alias for an MCP one
// — and the layer it came from.
type AllowRule struct {
	Kind  AllowRuleKind
	Text  string
	Layer AllowRuleLayer
}

// Proposal is the rule as the adoption pane offers it: its kind spelled as a ProposalKind, its text,
// no handle and no fields. The fingerprint is left to the caller that reads the adoption record.
func (r AllowRule) Proposal() Proposal {
	return Proposal{Kind: ProposalKind(r.Kind), Text: r.Text}
}

// String names the rule the way a surface reports it answered a call: its layer and its text —
// "project rule `go test`". The text is the config file's, so a terminal surface strips it before
// painting it.
func (r AllowRule) String() string {
	return string(r.Layer) + " rule `" + r.Text + "`"
}

// ProposalKind is the Adoption kind of a Project config entry — the key it sits under, which is part
// of its pin (ADR 0104 §1). An Allow rule's kind is its AllowRuleKind spelled as a ProposalKind.
type ProposalKind string

const (
	// ProposalMCPServer is one repo `mcp-servers:` entry, its handle the server's `name:`. It is
	// distinct from AllowRuleMCPServer, so an entry and an Allow rule naming one server never share
	// a pin.
	ProposalMCPServer ProposalKind = "mcp-server"
	// ProposalReaction is one repo `reactions:` entry, its handle the reaction's `id:`.
	ProposalReaction ProposalKind = "reaction"
)

// ProposalFieldShape is how a ProposalField's value is spelled, which is how the adoption pane hangs
// it under its label (docs/layout/user-questions-layout.md §Adoption pane). It is carried rather
// than guessed from the values because a guess could be steered: a one-element argv whose element
// reads like a webhook mapping must still be drawn as the argv it is.
type ProposalFieldShape int

const (
	// ProposalScalar is one value, drawn on its label's own line.
	ProposalScalar ProposalFieldShape = iota
	// ProposalList is each value an element, in order, one per line behind `- `.
	ProposalList
	// ProposalMap is each value one `key: value` line, sorted by key.
	ProposalMap
	// ProposalGroup is a mapping of fields of its own (Fields) — a webhook action's `url:`,
	// `headers:` and `headers-env:` — each hung one level in. It has no Values.
	ProposalGroup
)

// ProposalField is one pinned field of a structured Proposal as the adoption pane draws it: its
// label, the key as the file spells it, its shape, and its values verbatim — one for a scalar,
// each element in order for a list, one `key: value` per entry for a mapping, sorted by key. An
// explicitly empty list is a list with no values. A group carries its own fields instead, in the
// pane's order.
type ProposalField struct {
	Label  string
	Shape  ProposalFieldShape
	Values []string
	Fields []ProposalField
}

// Clone returns f with its values and its group's fields copied, at every depth, so the copy
// shares no backing array with f. A nil list stays nil.
func (f ProposalField) Clone() ProposalField {
	f.Values = slices.Clone(f.Values)
	f.Fields = cloneProposalFields(f.Fields)
	return f
}

// cloneProposalFields copies a field list element by element (ProposalField.Clone); nil stays nil.
func cloneProposalFields(fields []ProposalField) []ProposalField {
	if fields == nil {
		return nil
	}
	out := make([]ProposalField, len(fields))
	for i, field := range fields {
		out[i] = field.Clone()
	}
	return out
}

// Proposal is one granting entry of a Project config the user rules on (ADR 0096 §4, ADR 0104): an
// Allow rule, a repo MCP server or a repo reaction. Kind and Handle name it — an Allow rule has no
// handle — and Text is what Adoption pins: an Allow rule's text exactly as written, a structured
// entry's canonical pin. Fingerprint is the pin an answer to it is recorded under. Fields, in the
// pane's order, and Files, the slash-separated Project-root-relative paths of the project files
// the pin holds, are what a structured entry's pane shows; an Allow rule has neither. Changed
// names, fields first and then files, what moved since the user last adopted this kind and handle
// — empty for a first proposal, and for an entry never adopted before.
type Proposal struct {
	Kind        ProposalKind
	Handle      string
	Text        string
	Fingerprint string
	Fields      []ProposalField
	Files       []string
	Changed     []string
}

// Clone returns p with its fields (at every depth), files and changed names copied, so the copy
// shares no backing array with p. A nil list stays nil.
func (p Proposal) Clone() Proposal {
	p.Fields = cloneProposalFields(p.Fields)
	p.Files = slices.Clone(p.Files)
	p.Changed = slices.Clone(p.Changed)
	return p
}

// FloorConfig switches the Floor guards off one at a time (ADR 0071). A Floor guard changes only
// what the model sees after its own failure, or shapes the request without steering it, so it needs
// no per-model proof and is NOT an armed Reaction: it is plain engine behaviour that stays on
// under Bypass, and the fields below are the only way to take one away.
//
// Every field is a Disable… bool ON PURPOSE: the guards are the floor, so the zero value is the
// full floor and only a deliberate opt-out removes one. The host folds in the seven file-only config
// keys by negation (tool-use-enforcer, empty-response-recovery, tool-call-repair, tool-call-salvage,
// tool-loop-breaker, tool-result-cap, read-cache); an embedder sets the fields directly.
type FloorConfig struct {
	// DisableToolUseEnforcer stops the engine retrying a Turn that narrated where the user asked
	// for an action, letting the prose stand as the reply.
	DisableToolUseEnforcer bool

	// DisableEmptyResponseRecovery stops the engine retrying an empty reply with a
	// completion-check nudge, letting the empty Turn end the Exchange.
	DisableEmptyResponseRecovery bool

	// DisableToolCallRepair stops the engine correcting a malformed or unknown tool call before
	// it is dispatched, letting the bad call reach the tool path and fail there.
	DisableToolCallRepair bool

	// DisableToolCallSalvage stops the engine running a tool call a native-profile model wrote
	// out as JSON in its text instead of on the wire, letting that text stand as the reply.
	DisableToolCallSalvage bool

	// DisableToolLoopBreaker stops the engine breaking an identical repeated tool call — or an
	// exact A-B-A-B alternation whose repeated pair drew identical results — with a directive
	// naming the repeat, letting the loop run to the Turn budget.
	DisableToolLoopBreaker bool

	// DisableToolResultCap stops the engine truncating stale oversized tool results in the
	// PROJECTED request, sending the full text of every result the conversation holds.
	DisableToolResultCap bool

	// DisableReadCache stops the engine capping a re-read of an unchanged file it has already
	// read, sending the whole file again.
	DisableReadCache bool
}

// FloorGuard pairs one Floor guard's id with the FloorConfig field that opts it out. The id is the
// guard's identity everywhere outside internal/floor: the config key that switches it, the id its
// builtin Reaction fires under, and a name a `reactions:` entry may not take.
type FloorGuard struct {
	// ID is the guard's key, spelled as a config file spells it (e.g. "read-cache").
	ID string
	// Gate addresses the guard's Disable… field on a FloorConfig, so the one accessor serves both a
	// reader of the gate (the engine's ladder) and a writer of it (the host's negation seam).
	Gate func(f *FloorConfig) *bool
}

// floorGuards is the ONE id→field table of the seven Floor guards, one row per FloorConfig field.
// Every place that knows a guard by name derives from it: internal/agent joins its guard table's
// gates on these ids, internal/config refuses them as a `reactions:` id, and the composition root
// builds its negation seam and its seven settings rows by looping over it. It is kept in the order
// the config registry presents the keys (internal/config's KeyRegistry), which is the order the
// settings pane renders them — NOT the ladder's firing order, which is the engine's table's own.
var floorGuards = []FloorGuard{
	{ID: "tool-use-enforcer", Gate: func(f *FloorConfig) *bool { return &f.DisableToolUseEnforcer }},
	{ID: "empty-response-recovery", Gate: func(f *FloorConfig) *bool { return &f.DisableEmptyResponseRecovery }},
	{ID: "tool-call-repair", Gate: func(f *FloorConfig) *bool { return &f.DisableToolCallRepair }},
	{ID: "tool-loop-breaker", Gate: func(f *FloorConfig) *bool { return &f.DisableToolLoopBreaker }},
	{ID: "tool-result-cap", Gate: func(f *FloorConfig) *bool { return &f.DisableToolResultCap }},
	{ID: "read-cache", Gate: func(f *FloorConfig) *bool { return &f.DisableReadCache }},
	{ID: "tool-call-salvage", Gate: func(f *FloorConfig) *bool { return &f.DisableToolCallSalvage }},
}

// FloorGuards returns the Floor-guard table (floorGuards) as a fresh copy, so a caller that sorts
// or edits what it was handed cannot reorder or rewire the table every other reader derives from.
func FloorGuards() []FloorGuard { return slices.Clone(floorGuards) }

// DelegationConfig bounds a sub-agent run. It is NOT an armed Reaction (ADR 0006): a delegate that
// cannot be stopped is a structural hole, so the bound stays on under Bypass.
type DelegationConfig struct {
	// MaxSteps is the number of Turns a child agent may take in its one Exchange before the
	// engine ends it; 0 = unbounded. The host folds in the `delegate-max-steps:` key
	// (default 80); an embedder sets it directly.
	MaxSteps int
	// FanOutRounds bounds how many delegations ONE reply may fan out, in rounds of the width the
	// reply is sized by (the server's parallel-agents cap; 1 on a delegate): the first
	// rounds × width `sub_agent` calls run, and every later one in the reply is refused with an
	// error-shaped result telling the model to delegate it again once the group has reported;
	// 0 = no ceiling. It applies at every depth. The host folds in the `delegate-fanout-rounds:`
	// key (default 2); an embedder sets it directly.
	FanOutRounds int
	// MaxDepth bounds the recursion: a child at this depth is never offered `sub_agent` and the
	// recursion point refuses a spawn from it (the top-level agent is depth 0, so 1 = the top-level
	// agent delegates and its delegates do not). 0 reads as the built-in default of 1 — never as
	// "no delegation", so an embedder's zero Config still delegates once. The host folds in the
	// `delegate-max-depth:` key (default 1, at least 1); an embedder sets it directly.
	MaxDepth int
	// MaxTokens bounds what a child agent may SPEND in its one Exchange: the cumulative prompt
	// tokens of every request it makes (its own usage tally), after which the engine ends it the
	// way the step cap does — one wrap-up Turn, a partial result marked as such; 0 = unbounded. It
	// is the bound the step cap cannot be: a delegate whose every Turn re-reads a swollen history
	// spends far more than its Turn count says. The host folds in the `delegate-max-tokens:` key
	// (default 20000000); an embedder sets it directly.
	MaxTokens int
	// Timeout bounds the WALL CLOCK a child agent's one Exchange may run, measured from its first
	// request, after which the engine ends it through the same wrap-up path; 0 = unbounded. A slow
	// server makes a cheap delegation a long one, and nobody is watching a delegate's clock. The
	// host folds in the `delegate-timeout:` key (default 2h); an embedder sets it directly.
	Timeout time.Duration
}

// DefaultWorkflowRetries and DefaultWorkflowContinuations are the built-in second chances a
// Workflow item gets: one fresh restart after a fault, a missing receipt or a cap its continuations
// did not clear, and two continuations of a capped child within one attempt. The `workflow-retries:`
// and `workflow-continuations:` rows advertise them and a zero WorkflowConfig resolves to them, so
// the host's default and the engine's cannot drift apart.
const (
	DefaultWorkflowRetries       = 1
	DefaultWorkflowContinuations = 2
)

// WorkflowConfig carries the host's workflow keys to the engine. Every field is a POINTER, for
// Config.RestreamBudget's reason: nil is the documented default — so an embedder's zero Config, and
// every test Config, run a workflow with one retry, two continuations and the wake on — while a
// pointer to 0 (or to false) is a value the human chose. Read it through the Resolved… methods, never
// the fields, so the nil rule has one home.
type WorkflowConfig struct {
	// Retries is how many times a Workflow item restarts with a fresh child after a fault, a missing
	// receipt, or a cap its continuations did not clear; 0 never restarts one. The host folds in the
	// `workflow-retries:` key (default 1); an embedder sets it directly.
	Retries *int
	// Continuations is how many times a capped Workflow child is continued within one attempt, each
	// continuation a fresh child seeded with the rounds before it; 0 never continues one. The host
	// folds in the `workflow-continuations:` key (default 2); an embedder sets it directly.
	Continuations *int
	// Wake says whether a background workflow's end wakes the agent with a turn of its own (ADR
	// 0089); false leaves the finish note waiting for the user's next message. The host folds in the
	// `workflow-wake:` key (`on` by default); an embedder sets it directly.
	Wake *bool
}

// ResolvedRetries is the retry bound a Workflow runs under: DefaultWorkflowRetries when the field is
// nil, the stated count otherwise. A negative count — which the config layer never folds in —
// reads as 0, no restart, rather than as a bound every item has already spent.
func (c WorkflowConfig) ResolvedRetries() int {
	if c.Retries == nil {
		return DefaultWorkflowRetries
	}
	return max(0, *c.Retries)
}

// ResolvedContinuations is the continuation bound a Workflow runs under: DefaultWorkflowContinuations
// when the field is nil, the stated count otherwise, a negative one reading as 0 for
// ResolvedRetries's reason.
func (c WorkflowConfig) ResolvedContinuations() int {
	if c.Continuations == nil {
		return DefaultWorkflowContinuations
	}
	return max(0, *c.Continuations)
}

// ResolvedWake reports whether a background workflow's end wakes the agent: on when the field is
// nil, the stated switch otherwise.
func (c WorkflowConfig) ResolvedWake() bool {
	if c.Wake == nil {
		return true
	}
	return *c.Wake
}

// ContextConfig governs the structural context reducers — Budget, Compaction and Pruning —
// which are NOT armed Reactions and stay on under Bypass (CONTEXT: Budget, Compaction).
type ContextConfig struct {
	MaxContextTokens int // 0 ⇒ window unknown; the CLI discovers it or the context-window key supplies it (the Budget then allocates nothing and the engine's growth bounds fall back to one conservative assumed ceiling — internal/agent, ADR 0018)
	ResponseReserve  int

	// WorkingWindow is the soft ceiling the Budget and every reducer read: how much of the window
	// above a session actually works in, in tokens. 0 ⇒ the advertised window is the whole working
	// room, which is what every session did before this key existed; > 0 ⇒ the smaller of the two
	// bounds the allocation, the tool-result cap and the compaction triggers, while the ADVERTISED
	// window still drives overflow detection and the reply-cap derivation. It is fed the
	// `working-window:` key (top-level, or the bound server entry's override), the way
	// MaxContextTokens is fed `context-window:`, and it exists for the model that advertises a very
	// large window: every guard that scales with the window becomes expensive at once, and a run is
	// made affordable by bounding the room rather than by lying about the window.
	WorkingWindow int

	// ResponseReserveFraction is the share of the discovered window held back for the model's
	// reply when no explicit token reserve is pinned — the `response-reserve:` config key
	// (top-level, or the bound server entry's override), expressed as a fraction. The reserve
	// follows one precedence, in this order: an explicit ResponseReserve in TOKENS wins whatever
	// the fraction says; else a fraction in (0, 1) of the window; else the built-in default share
	// (internal/context.Allocate). 0 means unset, and so does any value outside (0, 1) — the
	// config layer rejects an out-of-range fraction, and the allocator treats one that reaches it
	// as unset rather than allocating an absurd reserve.
	ResponseReserveFraction float64

	// MaxOutputTokens CAPS one reply, in tokens — the ceiling the engine states on the wire so a
	// reply stops where the engine already budgeted for it rather than at the server's context wall
	// (ADR 0046). 0 ⇒ nothing pinned, and the engine derives the cap from the Budget's own
	// ResponseReserve, clamped; > 0 ⇒ that ceiling whatever the window says. It is fed the bound
	// server entry's `max-output-tokens:` pin, the way MaxContextTokens is fed `context-window:`,
	// and it is the escape hatch for an unknown window — which the derivation must read as the
	// clamp floor rather than as "unbounded" (internal/context.Allocation).
	MaxOutputTokens int

	CompactionEnabled bool // generative summarisation; default true

	// PruneToolResults arms the cheap, NON-generative reducer: at a Turn boundary the engine
	// rewrites stale tool results into a one-line stub naming the call that produced them
	// (internal/context.Prune), so a long Exchange stops spending its window on output the model
	// has already acted on. Like CompactionEnabled it is STRUCTURAL, not an armed Reaction — it stays on
	// under Bypass and is opted out only by the file-only `prune-tool-results: false` key — and
	// like it, it is only the construction SEED: the live gate is swapped mid-session through
	// Agent.SetPruneToolResults. Default true; the thresholds themselves are code constants, never
	// configuration.
	PruneToolResults bool
}

// ----------------------------------------------------------------------------
// Model profile (CONTEXT: Model profile) — the per-model wire description
// ----------------------------------------------------------------------------

// ModelProfile describes how apogee EQUIPS and speaks to a given model (CONTEXT: Model profile):
// three ORTHOGONAL axes — its tool-call format, its inline thinking-channel style (a model can
// emit native tool calls AND inline thinking; gpt-oss does both), and its tool roster, which is
// capability tuning rather than wire shape (ADR 0057). It is declarative domain
// DATA on Config (host- or embedder-settable) that the loop translates to the internal/processing
// parsers at the parse seam, not the parsers' own config types — those cannot move up the
// dependency DAG because internal/processing imports domain (ADR 0010), and profile-as-data
// snapshots cleanly and seeds the deferred switchable-profile / `apogee probe` work. A ZERO
// ModelProfile == native tool calls, no inline thinking, no roster deltas == today's exact
// behaviour (the byte-identical anchor), every axis independently.
//
// The axes resolve INDEPENDENTLY at the layer above: a host picks each one from the nearest
// configuration layer that spells it (ADR 0057 supersedes ADR 0044's whole-entry replacement).
// What reaches here is one already-resolved profile — the engine sees no layering.
//
// The roster axis carries slices, so a ModelProfile is NOT comparable: test two of them with
// reflect.DeepEqual or axis by axis, never with == / !=.
type ModelProfile struct {
	// ToolCallFormat selects how the model emits tool calls. "" and FormatNative both mean the
	// structured out-of-band tool_calls path (nothing to recover from visible content); a text
	// format (FormatMarkdownFenced / FormatCustomRegex) is parsed from the model's visible
	// content at the seam.
	ToolCallFormat ToolCallFormat

	// Pattern is the custom-regex tool-call pattern — required by FormatCustomRegex, and REFUSED
	// at config load under the other formats, which never read it. Named capture groups name the
	// tool and its arguments; the parser's own group/flag defaults apply at the boundary when its
	// finer knobs are unset.
	Pattern string

	// ToolCallExample is one literal tool call written in Pattern's format, shown to a
	// custom-regex model verbatim in place of the call derived from the pattern. It is read only
	// under FormatCustomRegex; empty means the instructions derive their example from Pattern
	// (processing.InstructionsFor).
	ToolCallExample string

	// Thinking selects the model's inline reasoning-channel style. A zero Thinking (ThinkingNone)
	// leaves the Upstream-split reasoning path (`reasoning_content` or its `reasoning` alias)
	// untouched (the default).
	Thinking ThinkingProfile

	// Tools is this model's roster axis — delta lists against the DEFAULT tool set, so a tool can
	// be off for the small class and on for a big model. A zero ToolRosterDelta means no deltas
	// at all: the roster the host would build anyway, which is what keeps a zero ModelProfile the
	// byte-identical anchor.
	Tools ToolRosterDelta
}

// Clone returns p with its roster lists copied (ToolRosterDelta.Clone), so the copy shares no
// backing array with p.
func (p ModelProfile) Clone() ModelProfile {
	p.Tools = p.Tools.Clone()
	return p
}

// ToolRosterDelta is the Model profile's tool-roster axis (CONTEXT: Model profile): a pair of
// DELTA lists against the default tool set, never a replacement roster — a full list would
// silently starve a profiled model of every tool a later release adds (ADR 0057). The ZERO value
// is no deltas: the default roster stands untouched, which is why adding this axis leaves a zero
// ModelProfile the byte-identical anchor it has always been.
//
// It is the most specific rung of the roster precedence ladder — profile > global
// (Config.DisabledTools / Config.EnabledTools) > build default (a tool registered
// DefaultOffTool). So a profile Enabled entry lifts a globally disabled or default-off tool — the
// ratifying use case, a tool off for the models that would drown in it and on for the one that
// wants it — and a profile Disabled entry turns off what global allows. Within ONE scope a name
// in both lists is a conflict DISABLED wins (fail closed); that conflict and an unknown name are
// both reported by the HOST and are never a refusal, exactly as for the global lists.
//
// Like those lists it applies to the DEFAULT tool set only: an injected Config.Tools is the
// host's own assembly, taken exactly as given (ADR 0001), and MCP-served tools ride their own
// surface untouched. It is plain configuration, not an armed Reaction — no gating, no Bypass
// interaction.
type ToolRosterDelta struct {
	// Disabled names built-in tools this model must NOT be offered, whatever the global lists and
	// the build default say. Empty/nil ⇒ this axis subtracts nothing.
	Disabled []string

	// Enabled names built-in tools this model must be offered even when the build registers them
	// default-off or the global list disables them. Empty/nil ⇒ this axis adds nothing.
	Enabled []string
}

// Clone returns d with both lists copied, so the copy shares no backing array with d. A nil list
// stays nil — nil and empty mean the same here, but a copy changes neither.
func (d ToolRosterDelta) Clone() ToolRosterDelta {
	d.Disabled = slices.Clone(d.Disabled)
	d.Enabled = slices.Clone(d.Enabled)
	return d
}

// ToolCallFormat identifies how a model emits tool calls, so the loop can select the matching
// parser at the seam. Its values mirror internal/processing's ToolCallFormat so the boundary
// translation is a straight map. "" is treated as FormatNative.
type ToolCallFormat string

const (
	// FormatNative is the structured tool_calls path: calls arrive out-of-band and the text
	// parser finds nothing in the visible content ("" is treated the same).
	FormatNative ToolCallFormat = "native"
	// FormatMarkdownFenced is the markdown-fenced code-block tool-call format.
	FormatMarkdownFenced ToolCallFormat = "markdown-fenced"
	// FormatCustomRegex is the user-supplied named-group regex tool-call format (needs Pattern).
	FormatCustomRegex ToolCallFormat = "custom-regex"
)

// ThinkingProfile selects a model's inline thinking-channel style (CONTEXT: Thinking channel):
// the private reasoning the loop strips from visible content and preserves as reasoning in
// history. A zero ThinkingProfile (ThinkingNone) means no inline channel — content passes
// through untouched, the right default when the Upstream already splits reasoning into a
// separate wire field (`reasoning_content`, or its `reasoning` alias). A delimited profile whose
// channel is PreOpened is the one shape that default does not cover: until the reply's first
// closer, or the first split reasoning delta, the loop treats the content as mid-think and holds
// it off the live stream.
type ThinkingProfile struct {
	// Style selects the stripping strategy: ThinkingNone (no inline channel, the default),
	// ThinkingDelimited (a literal Start/End token pair), or ThinkingHarmony (gpt-oss channels,
	// which need no tokens).
	Style ThinkingStyle

	// Start and End are the literal delimiter tokens for ThinkingDelimited (e.g. "<think>" /
	// "</think>"); both must be set for stripping to run. They are ignored for the other styles.
	Start string
	End   string

	// PreOpened records that the model's chat template opens the thinking channel before the
	// model's first byte (minimax-m3's shape): the content starts mid-think and carries only the
	// closer, never its own Start token. Under ThinkingDelimited the loop then holds the live
	// stream until the first End token lands, treating the text before it as reasoning; it is
	// ignored for the other styles. A server that splits the reasoning into its own wire field
	// consumed the pre-opened span itself, so the first split delta releases the hold.
	PreOpened bool

	// Effort is how hard this model is asked to think (CONTEXT: Thinking effort) — a dial the
	// request forwards to the server's chat template, ORTHOGONAL to Style above: Style says how
	// the reasoning arrives in the reply, Effort says how much of it to produce. The zero value
	// ("") is the wire anchor: absent means NOTHING is emitted for it, so an out-of-the-box
	// request stays byte-identical and the model's own template default stands (ADR 0050).
	Effort ThinkingEffort

	// CutTokens is how much a reply of this model may reason, in apogee's own token estimate,
	// before apogee ends a reply that has shown nothing but reasoning (ADR 0050, amendment
	// 2026-12-24). It is apogee's limit alone: no budget is sent to any server. The zero value
	// never cuts.
	CutTokens int
}

// ThinkingStyle names a model's inline reasoning-channel format. "" is treated as ThinkingNone.
type ThinkingStyle string

const (
	// ThinkingNone is the default: no inline channel (the model emits none, or the Upstream
	// already split reasoning into `reasoning_content` or its `reasoning` alias). "" is treated
	// the same.
	ThinkingNone ThinkingStyle = "none"
	// ThinkingDelimited is a literal Start/End token pair bracketing reasoning (e.g.
	// <think>…</think>). The exact tokens vary per model and even per build — the live smoke
	// test found gemma-4-e4b-it-qat emits <|channel>thought…<channel|> — so Start/End must be
	// set to what the model actually emits, not assumed from the model family.
	ThinkingDelimited ThinkingStyle = "delimited"
	// ThinkingHarmony is gpt-oss's harmony channel format (<|channel|>analysis<|message|>…).
	ThinkingHarmony ThinkingStyle = "harmony"
)

// ThinkingEffort names how hard a model is asked to think (CONTEXT: Thinking effort). It is a
// profile axis rather than a global knob because the vocabulary a template understands is a fact
// about the model, and the provider Client owns the mapping from these words onto the wire, one
// per dialect (ADR 0050, amended by ADR 0060). The vocabulary is the seven-name union of what real
// servers report — off, low, medium, high, minimal, xhigh, max — so a model's own reported set is
// always spellable; no single model offers all seven, and a level its template does not understand
// fails the turn rather than this type. "off" is the apogee-canonical spelling of "no reasoning at
// all", and "none" is the same rung under the spelling the OpenRouter dialect renders it as. "" is
// not a level at all — it is the ABSENCE of the setting, and absence emits nothing.
type ThinkingEffort string

const (
	// EffortOff asks for no chain-of-thought at all.
	EffortOff ThinkingEffort = "off"
	// EffortNone is the same rung as EffortOff under the spelling the OpenRouter dialect uses; a
	// server that reports "none" is configurable with the word it reported.
	EffortNone ThinkingEffort = "none"
	// EffortMinimal is the barely-there rung the OpenAI-shaped servers report below "low".
	EffortMinimal ThinkingEffort = "minimal"
	// EffortLow is the shortest reasoning the template offers.
	EffortLow ThinkingEffort = "low"
	// EffortMedium is the middle rung.
	EffortMedium ThinkingEffort = "medium"
	// EffortHigh is the longest reasoning the template offers.
	EffortHigh ThinkingEffort = "high"
	// EffortXHigh is the rung above "high" on the templates that offer one (Qwen3.8 defaults to it).
	EffortXHigh ThinkingEffort = "xhigh"
	// EffortMax is the topmost rung reported in the wild, above "xhigh" where both exist.
	EffortMax ThinkingEffort = "max"
)

// Valid reports whether e is a value this build understands: any level in the union above, or the
// zero value meaning unset — which is a legitimate configuration, not a defect, because absence is
// how a profile leaves the model's own template default alone. The config loader asks this so a
// typo'd `effort:` is a startup error naming the key rather than a setting that silently does
// nothing. It gates the SPELLING only: whether the bound model actually offers the rung is the
// server's answer, and the enriched turn error naming `thinking.effort` stays that backstop.
func (e ThinkingEffort) Valid() bool {
	switch e {
	case "", EffortOff, EffortNone, EffortMinimal,
		EffortLow, EffortMedium, EffortHigh, EffortXHigh, EffortMax:
		return true
	default:
		return false
	}
}

// EffortDialect names the wire shape a server reads a thinking-effort intent in (CONTEXT: Thinking
// effort). It mirrors provider.EffortDialect's vocabulary on this side of the boundary, exactly as
// ThinkingEffort mirrors provider.Effort: the provider package holds no domain import (ADR 0010),
// so the two vocabularies are the same words spelled twice and converted at the wire seam.
//
// The dialect is a fact about the SERVER, not about the model or the call — it is detected once
// per binding (or forced by a server entry's `effort-dialect:`) and rides every request unchanged
// (ADR 0060). Growth is per-sighting, never a per-model-family table.
type EffortDialect string

const (
	// EffortDialectNone is the zero value: nobody named a dialect, so the request keeps the
	// historical chat_template_kwargs mapping.
	EffortDialectNone EffortDialect = ""
	// EffortDialectKwargs is llama.cpp's: the intent rides inside `chat_template_kwargs`.
	EffortDialectKwargs EffortDialect = "kwargs"
	// EffortDialectReasoning is OpenRouter's: a top-level `reasoning` object.
	EffortDialectReasoning EffortDialect = "reasoning"
	// EffortDialectOpenAI is OpenAI's and Groq's: a top-level `reasoning_effort` string.
	EffortDialectOpenAI EffortDialect = "openai"
	// EffortDialectOff is the absence of a dialect stated deliberately: this server takes no effort
	// key at all, in any shape, however loudly the caller asks. Distinct from the zero value, which
	// says only that nobody named one.
	EffortDialectOff EffortDialect = "off"
)

// Valid reports whether d is a dialect this build understands, the zero value included — absence
// is a legitimate configuration, not a defect, because it is how a caller leaves the historical
// wire shape alone. It gates the SPELLING only, exactly as ThinkingEffort.Valid does: whether the
// bound server actually reads that shape is the server's answer, and the enriched turn error is
// the backstop when it does not.
func (d EffortDialect) Valid() bool {
	switch d {
	case EffortDialectNone, EffortDialectKwargs, EffortDialectReasoning,
		EffortDialectOpenAI, EffortDialectOff:
		return true
	default:
		return false
	}
}

// EffortSupport is what discovery saw about one model's thinking-effort dial (ADR 0060): whether
// the dial exists, which wire dialect reaches it, and the vocabulary and default the server stated.
// It mirrors provider.EffortSupport on this side of the boundary, exactly as EffortDialect mirrors
// provider.EffortDialect: the provider package holds no domain import (ADR 0010), so the heartbeat
// converts the observation once and every reader past it — the TUI's /effort menu, footer and
// picker rows, and the composition root — reads this spelling.
//
// The zero value is both "no dial" and "no tell to read", and changes no behaviour.
type EffortSupport struct {
	// Supported reports that the dial is usable on this model. Everything below is meaningless
	// when it is false.
	Supported bool
	// Dialect is the wire shape that reaches the dial on this server.
	Dialect EffortDialect
	// Efforts is the level set the server reported, in the server's own spelling, and nil when the
	// source states none — a caller that needs a list falls back to the canonical levels itself.
	Efforts []string
	// Default is the level the server said it uses when a request names none, "" when it states none.
	Default string
	// Mandatory reports that this model's reasoning cannot be turned off. Like Efforts and Default it
	// is a reported fact, meaningless when Supported is false.
	Mandatory bool
}

// Mode is the autonomy level governing whether tool calls need human approval
// (CONTEXT: Agent mode). It is orthogonal to Config.Bypass.
type Mode string

const (
	// ModePlan is read-only, except Apogee's own writers into the session scratch dir
	// (ADR 0012 second loosen): no other write, no command execution.
	ModePlan Mode = "plan"
	// ModeAskBefore requires an Approval for every write outside the session scratch dir,
	// every other command and every external reach (a harmless read runs free; a native
	// write into the scratch dir runs unprompted, ADR 0012 second loosen).
	ModeAskBefore Mode = "ask-before"
	// ModeAllowEdits auto-approves Apogee's own workspace-scoped writes (path-safety-
	// bounded); shell/exec, network, MCP, third-party in-process tools, and any
	// out-of-workspace write still gate. It needs NO Confinement — path-safety bounds
	// the auto-approved writes and the human backstops the unbounded surface — so it is
	// identical on every OS (ADR 0012).
	ModeAllowEdits Mode = "allow-edits"
	// ModeAuto runs unbounded tool calls without per-call approval, tuned by
	// Config.Unconfined (ADR 0012). With confinement on (the default), the
	// subprocess surface runs OS-confined to the workspace; an unfenceable tool (MCP) or
	// an out-of-workspace Apogee write still gates through Approval; if fs-confinement is
	// unavailable, the subprocess surface gates ("confine if you can, gate if you can't").
	ModeAuto Mode = "auto"
)

// ParseMode validates a mode spelling against the known autonomy modes (the ladder
// Plan → Ask-Before → Allow-Edits → Auto) — the `--mode` flag, `APOGEE_MODE`, and the
// config file's `mode:` key all name a rung with the same four words, so they all read
// the ladder from here rather than each restating it. Auto parses successfully; whether
// it can RUN depends on the host's fs-confinement (ADR 0012 — Auto needs landlock ABI ≥1
// on Linux, or is refused only when no fs-confinement exists), which is a construction
// question and not a spelling one.
func ParseMode(s string) (Mode, error) {
	switch Mode(s) {
	case ModePlan, ModeAskBefore, ModeAllowEdits, ModeAuto:
		return Mode(s), nil
	default:
		return "", fmt.Errorf("apogee: invalid --mode %q (want plan, ask-before, allow-edits, or auto)", s)
	}
}

// modeLadder is the autonomy privilege ladder in cycle order (least to most autonomous);
// the cycle wraps Auto → Plan. It is the single source of truth for Shift+Tab mode cycling.
var modeLadder = []Mode{ModePlan, ModeAskBefore, ModeAllowEdits, ModeAuto}

// ModeLadder returns the rungs in cycle order (least to most autonomous), so a Driver that OFFERS
// the ladder — the TUI's mode picker — reads the same list [NextMode] cycles rather than restating
// a second one that agrees with it today. The result is a COPY: the ladder is the single source of
// truth for the cycle, and a caller holding a slice into it could otherwise reorder what Shift+Tab
// walks.
func ModeLadder() []Mode {
	return slices.Clone(modeLadder)
}

// NextMode returns the mode one rung up the privilege ladder, wrapping Auto back to Plan.
// An unknown or empty mode starts the cycle at Plan (the safest rung), so a caller can never
// get stuck off-ladder.
func NextMode(cur Mode) Mode {
	for i, m := range modeLadder {
		if m == cur {
			return modeLadder[(i+1)%len(modeLadder)]
		}
	}
	return ModePlan
}

// TighterMode returns the more restrictive of two autonomy modes — the one lower on the
// privilege ladder (Plan < Ask-Before < Allow-Edits < Auto). It is the sub-agent tighten-only
// helper (ADR 0013): a sub-agent's disposition takes the tighter of the parent's LIVE mode and
// the child's spawn mode, so a parent tightening mid-delegation (Shift+Tab down) reaches the
// still-running child, while a parent loosening can never loosen it. An off-ladder mode
// (empty/unknown) ranks with Ask-Before — the same safe default the dispatch disposition
// applies to an unrecognised mode — so a stray value can neither loosen nor over-tighten the
// result.
func TighterMode(a, b Mode) Mode {
	if modeRank(a) <= modeRank(b) {
		return a
	}
	return b
}

// modeRank is a mode's restriction rank: its index on the privilege ladder, where a lower rank
// is tighter. An off-ladder mode (empty/unknown) ranks with Ask-Before, matching the
// disposition's safe default for an unrecognised mode, so TighterMode's ordering agrees with
// the ladder the dispatch table keys on.
func modeRank(m Mode) int {
	rank, fallback := -1, 0
	for i, lm := range modeLadder {
		if lm == m {
			rank = i
		}
		if lm == ModeAskBefore {
			fallback = i
		}
	}
	if rank < 0 {
		return fallback
	}
	return rank
}

// ----------------------------------------------------------------------------
// Stepping & Turns (ADR 0007)
// ----------------------------------------------------------------------------

// UserInput is one user message into an Exchange: free text plus optional file
// references the loop resolves into context, plus reserved skill references. Stays a value
// (no live handles) so it snapshots cleanly.
//
// FileRefs (@file tokens, parsed by internal/refs from the prompt — a session's message or a
// Firing's alike) are resolved at Step time — the loop reads each within the workspace fence
// and prepends its content to the user message.
// SkillIDs are the skills the user attached in chat (inline "/id" tokens); the loop resolves
// each through Config.Skills and prepends its body to the user message for that one turn. The
// refs round-trip through a snapshot, so a resumed session re-resolves them.
//
// A recipe launch (ADR 0087 D6) the user TYPED is spelled in the same fields: when SkillIDs[0]
// names a skill carrying a recipe and Text begins with "/" and that id, the opening Step runs the
// recipe as a Workflow instead of attaching its body, binding its inputs from the rest of Text.
// Recipe is the launch a Driver handed Agent.StartRecipe, carried as a value so the Step reads it
// instead of re-parsing Text: StartRecipe sets it beside Text (the launch's Line) and SkillIDs[0]
// (its id), and the Step launches it only while SkillIDs[0] names the same skill. It is omitted
// from a snapshot when nil, so a snapshot saved before it existed still loads. RecipeInputs, when
// set, are the launch's inputs already bound (StartRecipe binds them, asking for any missing one,
// before it submits), and the Step takes them as they are instead of binding the text again.
//
// Images are the image parts the message carries beside Text (domain.Image), already bounded by
// MaxImageBytes and MaxMessageImageBytes by whichever producer attached them. They are omitted from
// a snapshot when empty, so a snapshot saved before they existed still loads.
type UserInput struct {
	Text         string
	FileRefs     []string
	Images       []Image           `json:",omitempty"`
	SkillIDs     []string          `json:",omitempty"`
	Recipe       *RecipeLaunch     `json:",omitempty"`
	RecipeInputs map[string]string `json:",omitempty"`
}

// RecipeLaunch is a Driver's request to start a recipe (Agent.StartRecipe): the recipe skill's id,
// the user's text its inputs bind from (the line after "/<id>"), and whether it runs in the
// background. It lives here rather than beside StartRecipe so a Driver that holds the engine only
// through a narrow interface of its own (the TUI's Engine seam) can name it without importing the
// engine (ADR 0010, the lowest-layer rule).
type RecipeLaunch struct {
	SkillID    string
	Text       string
	Background bool
}

// Line is the user line this launch stands for: "/<id>" and, when Text holds anything but
// whitespace, a space and Text trimmed — the line a session's user types to run the recipe. It is
// the one renderer of that line: StartRecipe submits it, a Firing's record is titled by it
// (run.Spec) and a schedules-file workflow is labelled by it (daemon.WorkflowAction.Launch).
func (l RecipeLaunch) Line() string {
	line := "/" + l.SkillID
	if text := strings.TrimSpace(l.Text); text != "" {
		line += " " + text
	}
	return line
}

// SkillResolver maps attached skill IDs to their injectable form. It is implemented by the
// skills catalog (internal/skills) and injected via Config.Skills; the interface lives in
// domain so the loop can fulfil the UserInput.SkillIDs seam without importing the skills
// package (ADR 0010 — the dependency flows toward domain).
type SkillResolver interface {
	// ResolveSkills returns the resolved skills for ids, in the given order, skipping any
	// unknown ID. The caller compares the result against what it requested to report a miss,
	// so a typo in an attached ID is never silently swallowed.
	ResolveSkills(ids []string) []ResolvedSkill
}

// ResolvedSkill is one attached skill reduced to the fields the loop injects: the ID and
// DisplayName label the prepended block, and Body is the skill's instruction text scoped to
// the turn it was attached to.
//
// Dir is the absolute path of the skill's folder, which the loop names in the injected block so
// the model can read the files bundled beside the skill (refs, prompts, scripts) with the
// read-only tools. It is empty when the resolver has none, and an empty Dir simply omits that
// line — the block is then exactly what it was before the field existed.
//
// Recipe reports that the skill carries a Recipe (ADR 0087 D6) — a stage list the engine runs as
// a Workflow rather than instructions the model follows. The load_skill tool reads it to say how
// the recipe is started; the loop's attach ignores it.
type ResolvedSkill struct {
	ID          string
	DisplayName string
	Body        string
	Dir         string
	Recipe      bool
}

// SkillDirToken is the placeholder a skill author may write anywhere in a SKILL.md body to name
// the skill's own folder: every consumer that hands a body to the model replaces it with the
// resolved Dir first, so an instruction can point at a file bundled beside the SKILL.md without
// the author knowing where the folder will live (a host path for a library skill, the virtual
// `shipped:<id>` address for one of apogee's own).
//
// It lives here rather than in either consumer because there are two of them and they must agree:
// the loop expands it in the block it injects for an attached "/id" (internal/agent), and the
// load_skill tool expands it in the body it returns for a query (internal/tools). A token one of
// the two failed to expand would hand the model a literal `{{SKILL_DIR}}/file` path every read
// tool refuses.
const SkillDirToken = "{{SKILL_DIR}}"

// skillFilesLine is the fixed sentence a skill block carries directly after its opener when the
// skill has a Dir: it names the folder, the tools that can read or copy from it, and warns the
// model off the terminal (a shell command naming the home skill library trips the dangerous-action
// guard's ~/.apogee write rule, the dedicated reads do not). It is hard-wired harness text, never
// the user-definable system prompt: the address is only useful together with the read-only tools'
// extra-roots mount (tools.HostTools.ReadMounts.Roots), which the same harness wires.
const skillFilesLine = "files: %s — this skill's bundled files; read one (read_file, " +
	"list_dir, grep or find_files) or copy one out (copy_file) only when these " +
	"instructions call for it — use these tools, never terminal commands, to " +
	"touch this folder\n"

// Expand replaces every literal SkillDirToken in body with the skill's Dir — a plain replace, no
// other tokens, no escaping. A skill with no Dir leaves the token literal, by design: an
// unexpandable token is the skill author's portability problem, other hosts leave it untouched
// too, so a cross-host skill carries its own fallback text. It is separate from Block because the
// loop bounds a body against the text the model actually reads (the expanded one) and clamps it
// BEFORE wrapping; a body Expand already touched passes through unchanged.
func (s ResolvedSkill) Expand(body string) string {
	if s.Dir == "" {
		return body
	}
	return strings.ReplaceAll(body, SkillDirToken, s.Dir)
}

// Block renders the one skill block every door onto the catalog hands the model — the loop for an
// attached "/id", the load_skill tool for a query — so a body means the same thing whichever door
// it came through: the `<skill: DisplayName>` opener on its own first line (the TUI reads the
// display name back out of it), the files: sentence when the skill has a Dir, the Expand-ed body,
// and the closing `</skill>` plus one newline. A skill without a Dir omits the files: line and
// leaves the body's tokens literal, so its block is exactly what it was before the field existed.
// body is passed rather than read from s so a caller may hand over a clamped copy.
func (s ResolvedSkill) Block(body string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<skill: %s>\n", s.DisplayName)
	if s.Dir != "" {
		fmt.Fprintf(&b, skillFilesLine, s.Dir)
	}
	b.WriteString(s.Expand(body))
	b.WriteString("\n</skill>\n")
	return b.String()
}

// SkillLookup searches the skill catalog on the MODEL's behalf — the load_skill door of
// [ADR 0065]. It is the second seam onto the same catalog SkillResolver resolves against, and it
// is deliberately separate: SkillResolver answers "the user attached these ids", this answers
// "something matched this query, and here is how confident that is". A host that wires one need
// not wire the other, and a nil SkillLookup simply leaves load_skill out of the tool menu, exactly
// as a nil Asker leaves out ask_user.
//
// Like SkillResolver it is defined here and implemented by internal/skills, so the tool package
// fulfils the seam without importing the catalog (ADR 0010 — the dependency flows toward domain).
//
// [ADR 0065]: .capcom/knowledge/decisions/adr-0065.md
type SkillLookup interface {
	// LookupSkill matches query against the catalog and returns the one answer load_skill sends
	// back: a body when the match is certain enough to spend the tokens on, candidate ids when it
	// is not, and neither when nothing matched at all.
	LookupSkill(query string) SkillLookupResult
}

// fanOutOfferedCtxKey carries whether the Agent running a tool call offers fan_out.
type fanOutOfferedCtxKey struct{}

// WithFanOutOffered records on ctx whether the Agent dispatching a tool call has fan_out on its
// live menu. Unlike WithPromptSlot it always overrides what ctx carries: the answer belongs to the
// calling Agent, and a child's menu may differ from its parent's. The load_skill tool reads it to
// tell the model how a recipe skill is started — one tool instance serves a parent and every
// child, so the answer cannot be bound when the tool is built.
func WithFanOutOffered(ctx context.Context, offered bool) context.Context {
	return context.WithValue(ctx, fanOutOfferedCtxKey{}, offered)
}

// FanOutOffered reports whether the Agent running the call under ctx offers fan_out; false when
// no Agent recorded it (a tool called outside a running Agent).
func FanOutOffered(ctx context.Context) bool {
	offered, _ := ctx.Value(fanOutOfferedCtxKey{}).(bool)
	return offered
}

// escalationOfferedCtxKey carries whether the Agent running a tool call offers escalation.
type escalationOfferedCtxKey struct{}

// WithEscalationOffered records on ctx whether the Agent dispatching a tool call offers escalation
// (ADR 0113 — one terminal call run outside Auto's confinement on a user act): its effective mode is
// Auto, confine-to-workspace is on and the host can fence the filesystem. Like WithFanOutOffered it
// always overrides what ctx carries: the answer belongs to the calling Agent, whose live mode and
// confinement may differ from its parent's. A tool reads it to word its answer by the menu the
// model was shown — one tool instance serves a parent and every child, so the answer cannot be
// bound when the tool is built.
func WithEscalationOffered(ctx context.Context, offered bool) context.Context {
	return context.WithValue(ctx, escalationOfferedCtxKey{}, offered)
}

// EscalationOffered reports whether the Agent running the call under ctx offers escalation; false
// when no Agent recorded it (a tool called outside a running Agent).
func EscalationOffered(ctx context.Context) bool {
	offered, _ := ctx.Value(escalationOfferedCtxKey{}).(bool)
	return offered
}

// SkillLookupResult is one lookup's answer, in the three shapes load_skill can return.
//
// Found ⇒ Skill carries the body to hand the model, and Also names any OTHER skill the query
// matched — the "you got this one, these were close" line that keeps a confident pick honest
// without spending a second body on it. Also is empty when the query was an exact id (nothing was
// ranked at all) or when exactly one skill cleared the evidence gate.
//
// Not found with Candidates ⇒ nothing was confident enough to spend a body on, so the model gets
// ids and summaries and may call again with one it can now spell. Not found with no Candidates ⇒
// nothing matched; the tool says so, naming the query back.
type SkillLookupResult struct {
	Found      bool
	Skill      ResolvedSkill
	Also       []string
	Candidates []SkillCandidate
}

// SkillCandidate is one skill named but NOT spent: the id to call load_skill with next and the
// one-line summary that says whether it is worth the call. No body travels on it — that is the
// whole point of the rung it belongs to.
type SkillCandidate struct {
	ID      string
	Summary string
}

// StepResult reports the outcome of one Step at the quiescent boundary.
type StepResult struct {
	Status    StepStatus
	TurnIndex int           // 0-based index of the Turn just completed
	Elapsed   time.Duration // wall time for this Turn
	// Faulted marks a Turn ABANDONED rather than completed: it produced no usable outcome (an
	// Upstream fault, a recovered extension panic, an overflow the loop could not fold its way
	// out of, or a reply that is no answer), so the loop degraded it to a clean boundary. A faulted
	// Exchange may still hold a committed reply: one the output cap cut off after only an opening
	// line is kept and shown on the top-level agent before the fault (ADR 0046). It is deliberately ORTHOGONAL to
	// Status — an abandoned Turn ends its Exchange, so it reports StatusExchangeComplete exactly
	// as a real final answer does, and this flag is the only thing that tells the two apart.
	// A host that merely resumes at the boundary can ignore it; anything that reports the
	// Exchange's RESULT onward — a sub-agent delegation answering its parent — must not present a
	// faulted Exchange as a success. The fault itself was already surfaced as an ErrorEvent.
	Faulted bool

	// StepCapped marks an Exchange the engine ENDED at the delegate step cap
	// (Config.Delegation.MaxSteps) rather than one the model finished: the child was still
	// asking for tools when the bound was reached, so what it has is a PARTIAL result. Like
	// Faulted it is orthogonal to Status — a capped Exchange closes on StatusExchangeComplete
	// exactly as a real final answer does — and unlike Faulted it is NOT a failure: the work up
	// to the cap stands. A host that merely resumes at the boundary can ignore it; anything
	// reporting the Exchange's RESULT onward — a sub-agent delegation answering its parent —
	// must say the result is partial rather than present it as the finished task. The cap
	// itself was already surfaced as an ErrorEvent.
	StepCapped bool
}

// StepStatus is the disposition of a completed Step. The set is open (additively
// extensible — treat unknown values defensively).
type StepStatus string

const (
	// StatusTurnComplete: the Turn finished and more Turns are pending (the model
	// requested tools; the loop will continue on the next Step).
	StatusTurnComplete StepStatus = "turn-complete"
	// StatusExchangeComplete: the model produced a final no-tool response; the
	// Agent now awaits the next Submit.
	StatusExchangeComplete StepStatus = "exchange-complete"
	// StatusCancelled: ctx was cancelled; state is serializable, resume is valid.
	StatusCancelled StepStatus = "cancelled"
)

// SecretValues is a late-bound feed of the engine's secret value set (Config.SecretValues): a
// holder the tool assembly reads through and the Agent binds once it exists, because the tools are
// composed before the Agent that owns the set is built. The set is built at each Values call,
// never cached, so what it answers is what the Agent holds now.
//
// The zero value and nil both answer no values. It is safe for concurrent use.
type SecretValues struct {
	mu     sync.RWMutex
	values func() []string
}

// NewSecretValues is an unbound feed: it answers no values until an Agent binds it.
func NewSecretValues() *SecretValues {
	return &SecretValues{}
}

// Bind makes values the feed's source, replacing any earlier one. A nil holder ignores the call.
func (s *SecretValues) Bind(values func() []string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values = values
}

// Values is the secret value set the bound source builds now; nil for a nil or unbound holder.
// Callers must not modify it.
func (s *SecretValues) Values() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	values := s.values
	s.mu.RUnlock()
	if values == nil {
		return nil
	}
	return values()
}
