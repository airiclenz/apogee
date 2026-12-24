package agent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/airiclenz/apogee/internal/console"
	apogeectx "github.com/airiclenz/apogee/internal/context"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/processing"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/reactions/scope"
	"github.com/airiclenz/apogee/internal/realpath"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/tasklist"
	"github.com/airiclenz/apogee/internal/undo"
)

// ----------------------------------------------------------------------------
// Construction & lifecycle (ADR 0001)
// ----------------------------------------------------------------------------

// Agent is a single embeddable Apogee agent instance. It owns the loop,
// conversation state, tool dispatch, and Reaction dispatch. It holds no
// process-global state: every state root is injected through Config, so many
// Agents can run in one process against isolated directories (the property the
// bench relies on for isolation — ADR 0001). The root apogee package re-exports it
// as an alias (type Agent = agent.Agent); its methods are the public surface.
//
// An Agent is not safe for concurrent use by multiple goroutines; drive one Agent
// from one goroutine (Step/Run), and observe it from another only via its EventSink.
// That is a rule about the CALLER, and a depth-0 sub-agent fan-out does not bend it: the
// parent's loop still runs on one goroutine, and the pool it opens mid-dispatch (ADR 0039)
// is internal to that one dispatch — each worker drives a SEPARATE nested Agent, and every
// touch of the parent's own state happens on the dispatching goroutine before the pool opens
// or after it joins. What the children share of the parent is the EventSink always and the
// Upstream conditionally: this said "the Upstream and the EventSink" flatly until ADR 0045 made a
// spawn with a Delegation target latched ROUTED, dialing a provider client of its own
// (newChildAgent), so the Upstream is shared only while nothing is latched. Both tolerate the
// sharing (the sink through the engine's serializing seam), and a routed child's own client is
// reached by nobody else — routing only narrows what concurrent siblings touch.
// The methods touching loop state fall into three call classes, and each one's own doc states
// which class it is in. Idle-only calls (Submit, ClearContext, RestoreSession, Compact, Rebind,
// SwitchUpstream, SwapTools, SetProfile, SetJournal, AbortExchange) need a quiescent boundary
// with no Exchange mid-flight; SwapTools alone (with its CanSwapTools probe) checks that boundary
// under stepMu, so it may be called from any goroutine and is refused, never raced, while a Step
// or Run is in progress. Between-Steps calls by the goroutine DRIVING the loop
// (Snapshot, Interject) are additionally valid at the boundary between two Steps of an open
// Exchange: that goroutine owns the conversation there, so the boundary itself is the
// synchronization — no lock, and no other goroutine may make the call (ADR 0025). The
// anytime-goroutine-safe class — SetMode, SetConfineToWorkspace, SetScratchDir, SetReactions,
// SetCompactionEnabled, SetPruneToolResults, SetContextFiles, SetParallelAgents,
// SetEffortOverride, SetDelegationTarget, SetDelegationSeat and SetAllowRules — is the exception: each moves
// live state behind the mutex that guards it, so the host (the settings surface, Shift+Tab,
// /confine, a heartbeat) may call it while a Step runs and the change lands at that state's next
// consumption boundary. Most members swap one field; three reach further. SetReactions swaps a
// VALUE rather than a field — the Generation carrying Bypass and the Floor enable set together
// (ADR 0076 A8) — for the reason genMu's own comment gives below. SetDelegationTarget moves the
// latch and, for a usable target, states the far width; SetDelegationSeat moves the seat and
// forgets that far width (farWidth, below).
type Agent struct {
	cfg domain.Config
	// seating is this Agent's place on its seat — the Upstream holder (the provider seam, Decision C:
	// fake in tests, real HTTP via New; shared by HANDLE with every unrouted child), the Server fallback
	// resolver, the applied holder generation and whether this Agent owns the client — held as one
	// value and assigned whole wherever the Agent is built or switched (seatBinding, sharedupstream.go).
	seating seatBinding

	// sharedHandles are what the whole tree holds in common — the handles a delegate takes from its
	// parent and a background host from its session, each as ONE value copied whole (delegation.seed,
	// backgroundHost) rather than field by field. Held by value: the root rewrites its contextFiles at
	// a session boundary and its dial on the constructor that took WithDialer, after construction.
	sharedHandles

	// builtins are the engine's OWN Reactions — the seven Floor guards and, when its switch is
	// on, the context-fill notice (builtins.go) — which fire first at every seam Moment. A Floor
	// guard is never switched off by Bypass (ADR 0076 D1/D9); the notice, the one builtin of
	// class advise, is (ADR 0077 D1).
	// armed are the Reactions Config.Reactions arms beside them, validated at construction and
	// fired after every builtin, in registration order. The two are held apart rather than
	// concatenated because the split IS the ladder: which leg a reaction is in decides whether
	// Bypass may skip it and whether a post-response Retry takes the Turn away from the leg
	// below.
	//
	// builtins is the ENABLE SET: a guard whose Floor boolean is off is ABSENT from the slice
	// rather than self-skipping at fire time, so the ladder is rebuilt from the live Generation
	// whenever its Floor moves. That makes it a live field, guarded by genMu below and replaced
	// wholesale rather than mutated in place (SetReactions / builtinLadder). armed is fixed at
	// construction and needs no lock.
	//
	// armed is not the WHOLE armed leg any more: the user's `reactions:` file arms its advise and
	// gate entries LIVE, through the Generation's Sync lane (SetReactions), and the leg a cascade
	// fires is armed followed by that list (armedLadder). armed stays the construction-time route
	// alone — the bench arm and the embedder's Config.Reactions.
	builtins []armedReaction
	armed    []armedReaction

	tools  *domain.ToolRegistry // resolved tool set (Config.Tools, or the default registry composed over the roster ladder)
	guards security.Guards      // always-on, mode-independent guardrails (dangerous-action + circuit-breaker + audit, D6)

	// ownsToolSet says whether the ENGINE composed the tool set in tools — resolveTools' default
	// branch, the build's menu with the roster ladder applied (ADR 0057) — and may therefore
	// RE-compose it when the bound model's roster axis changes at a Rebind. It is false whenever
	// the set belongs to the host instead: an injected Config.Tools, which is the host's authority
	// verbatim (ADR 0001), and a set installed mid-session through SwapTools, which is the host's
	// own assembly with its MCP tools folded in (ADR 0037 binding F). Rebuilding under either would
	// silently drop tools the host put there, so the roster binding stops at this flag.
	//
	// Seeded at construction (composesDefaultRoster) and cleared by SwapTools; never set back.
	ownsToolSet bool

	// textParser and stripper are the parse-seam collaborators selected from cfg.Profile at
	// construction (processing.ParserFor): the text-format tool-call parser recovers a call from
	// the visible content of a non-native model, and stripper lifts the inline thinking/harmony
	// channel out of that content. A native, no-inline-thinking profile (the zero value) yields
	// no-op parsers, so the content path is byte-identical to the pre-profile loop. applyProfile
	// re-selects both from a new profile at an idle boundary, through either door onto it: a
	// `model-profiles:` edit under a stable model (SetProfile) or an observed model change
	// (Rebind, ADR 0044). cfg.Profile moves with them, so the emit half (toolInstructions)
	// follows.
	textParser processing.ToolCallParser
	stripper   processing.ContentStripper

	// modeMu guards mode — one of the two fields shared across goroutines (confineToWorkspace
	// below is the other), the deliberate exception to the single-goroutine contract above. The
	// UI cycles the autonomy mode (Shift+Tab → SetMode) while the worker goroutine reads it
	// during dispatch (Mode() in toolMenu / the Resolution); the RWMutex makes that overlap
	// race-free. cfg.Mode stays the immutable construction seed.
	modeMu sync.RWMutex
	mode   domain.Mode // live autonomy mode; seeded from cfg.Mode at construction, swappable via SetMode

	// confineMu guards confineToWorkspace, the second live field the UI may swap while the
	// worker drives a Step (/confine off|on → SetConfineToWorkspace). It is a SIBLING of modeMu,
	// not the same lock, because the two settings are independent: the Resolution reads them as
	// two separate facts (resolutionInput), never as one pair that must be consistent, and each
	// mutex here stays named for the single field it guards. cfg.Unconfined stays the
	// immutable construction seed (negated: its zero value confines).
	confineMu          sync.RWMutex
	confineToWorkspace bool // live confine-to-workspace flag; seeded from !cfg.Unconfined, swappable via SetConfineToWorkspace

	// scratchMu guards scratchDir, the session scratch directory the confinement box carries as
	// an extra writable root (Config.ScratchDir). It is another live field of the modeMu class,
	// with its own lock for the same reason each sibling has one: the host moves it at a SESSION
	// boundary (/clear|/new mints a new session id, /sessions resume adopts another) from its own
	// goroutine while the worker reads it per tool call (confinementBox, dispatch.go).
	// cfg.ScratchDir stays the immutable construction seed.
	scratchMu  sync.RWMutex
	scratchDir string // live session scratch dir; seeded from cfg.ScratchDir, swappable via SetScratchDir

	// genMu guards gen AND builtins above — the live Generation the settings surface swaps whole
	// (SetReactions) and the builtin ladder derived from its Floor. It is the ONE member of the
	// modeMu class that covers a compound value rather than a single flag (parallelAgentsMu below
	// also guards two fields, but two independent numbers the stated-width seam reads apart): ADR 0037 D2's "one mutex, one field" rule is SUPERSEDED here by ADR 0076 A8,
	// which makes Bypass and the Floor enable set one value a live swap carries. They stopped
	// being independent facts the moment the ladder became derived from one of them, so a
	// per-field lock could hand a reader a half-swapped generation — exactly what A8 exists to
	// prevent. Generation.Observe is held here as the list the observe Runner was last handed
	// (cfg.ObserveRunner) — never armed, only compared against and reported.
	genMu sync.RWMutex
	gen   domain.Generation // live Floor enable set + Bypass + the user's sync lane + the observe list the Runner fires; seeded from cfg.Floor/cfg.Bypass/cfg.Observe, swapped via SetReactions

	// swapMu serializes SetReactions whole. One swap is two applies — the engine half under genMu,
	// then the Runner's Replace outside it — and two concurrent swaps interleaving between them
	// would leave the engine on one generation and the Runner on the other, the half-swapped state
	// ADR 0076 A8 exists to abolish. genMu alone cannot cover it: the Runner's Replace must not run
	// under the lock every armed Reaction's Bypass read takes. A boundary's session-started
	// announcement takes it too (announceSessionStart), so a swap falls wholly before or wholly
	// after the boundary its newly armed entries are read against (sessionBriefing).
	swapMu sync.Mutex

	// stepMu is held by the exported Step and Run for the whole call (never by the private step or
	// finishAtStepCap, which only ever run inside one of them). It is what makes SwapTools callable
	// from a goroutine other than the one driving the loop: SwapTools and CanSwapTools take it with
	// TryLock, so a swap either finds no Step in progress and reads turns.inExchange under it, or is
	// refused without waiting. A bare flag would not do — it leaves a window between the check and the
	// swap in which a Step can start on the worker.
	stepMu sync.Mutex

	// forkNext is the MarkFork mark: it makes the next RestoreSession announce start "fork" rather
	// than "resume". The next ClearContext or RestoreSession takes it at its top, whether or not that
	// boundary succeeds, so a refused fork restore never leaves it set for a later resume.
	forkNext atomic.Bool

	// briefing is the session briefing (briefing.go): the current Session boundary's pre-first-prompt
	// window — opened by the boundary's session-started announcement, shut by the session's first
	// user message, its first Step or Close, so a session-started entry a live swap arms inside it
	// fires for the session it joined — the session-start advise lane, whose background runs the
	// session's next Exchange opening joins, and the compaction lane, whose runs the last top-level
	// fold that ran started, joined by the next user-role message.
	briefing sessionBriefing

	// compactionMu, pruneMu and contextFilesMu guard three further settings the settings surface
	// may swap mid-session (SetCompactionEnabled / SetPruneToolResults / SetContextFiles). They
	// follow the modeMu
	// pattern to the letter — one mutex per field, named for the single field it guards, because the
	// three are independent facts read at three different boundaries and never as one consistent
	// tuple. Their cfg counterparts (cfg.Context.CompactionEnabled,
	// cfg.Context.PruneToolResults, cfg.ContextFiles)
	// stay the immutable construction seeds, so the whole-struct cfg copy a sub-agent spawn takes
	// (newChildAgent) keeps reading fields nothing ever writes.
	compactionMu sync.RWMutex
	compaction   bool // live auto-Compaction gate; seeded from cfg.Context.CompactionEnabled, swappable via SetCompactionEnabled

	pruneMu sync.RWMutex
	prune   bool // live tool-result Pruning gate; seeded from cfg.Context.PruneToolResults, swappable via SetPruneToolResults

	contextFilesMu   sync.RWMutex
	contextFileNames []string // live workspace context-file names; seeded from cfg.ContextFiles, swappable via SetContextFiles

	// parallelAgentsMu guards parallelAgents, another field of the same class and for the same
	// reason: the Parallel agents cap is a property of the SERVER this session is bound to (ADR
	// 0039), and a `/server` switch or a heartbeat that observes another slot count moves it from
	// the host's goroutine while a Step may be running. cfg.ParallelAgents stays the immutable
	// construction seed.
	parallelAgentsMu sync.RWMutex
	parallelAgents   int // live depth-0 fan-out width; seeded from cfg.ParallelAgents, swappable via SetParallelAgents
	// farWidth is the SUB-AGENT SERVER's width as the last usable Delegation target stated it — the
	// second field of the stated-width seam (statedDelegationWidth), latched PER SEAT beside
	// parallelAgents and guarded by the same mutex; 0 means no far width has been stated since the
	// seat last moved, so the session width answers. Which doors write and clear it is the
	// far-width stickiness delegationwidth.go names (ADR 0069 decision 6).
	farWidth int

	// seatMu guards seat — what the orientation block tells the model about the Sub-agent server as
	// a Delegation SEAT (ADR 0069 — internal/agent/delegationseat.go). It pairs with the latch
	// (sharedHandles.delegation) because the two describe the same box, and stays apart from it because they move on different
	// clocks: the latch is a dial fact the host's heartbeat re-states every beat, this is a display
	// fact the human moves with `/sub-agents-server`, and only the second one may reach a standing
	// system message without churning the prefix cache (ADR 0023 §6).
	//
	// nil — the zero, and every Agent's default — means no Sub-agent server is installed and the
	// rendered line names the session seat alone. It is held BY VALUE rather than by the latch's
	// shared pointer, because the seat is offered at depth 0 only: a child renders no Delegations
	// line, so there is nothing for it to inherit.
	seatMu sync.RWMutex
	seat   *DelegationSeat

	// effortMu guards effortOverride, this session's Thinking-effort intent (CONTEXT: Thinking
	// effort): the level a user asked THIS session to think at, layered above whatever the bound
	// model's profile carries (ADR 0050). It belongs to the anytime-safe class above — /effort is
	// settable while a Turn runs and the wire projection reads it once per request — and, like the
	// Delegation latch and the seat above, it has NO cfg seed: an override is intent a user states mid-session, never
	// configuration an Agent is constructed with, so it starts empty and the profile alone governs
	// until someone sets it. The zero value is the ABSENCE of an override, not a fifth level.
	effortMu       sync.RWMutex
	effortOverride domain.ThinkingEffort

	// effortDialect is the wire shape THIS server reads a thinking-effort intent in — the one
	// effort fact that crosses into the engine (ADR 0060). It is a property of the SERVER, not of
	// the model, so it moves the way the other server-scoped bounds do: SEEDED at construction
	// from Config.EffortDialect (the mode/confine/scratch pattern), then overwritten by every
	// RebindSpec the composition root computes whole and Rebind commits. Unlike the override above
	// it carries NO lock, because it moves only at construction and at the idle-only Rebind
	// boundary that a.cfg itself moves at (the boundary IS the synchronization — see Rebind),
	// while the wire projection reads it once per request on the worker goroutine.
	//
	// The seed is what gives a Driver that never rebinds the same wire a session gets (ADR 0031):
	// an unattended Firing, a bench arm and any embedder over run.Once state the detected or
	// configured dialect on the Config and are served it from the first request. The zero value
	// (provider.EffortDialectNone) stays the wire anchor for a caller that names none — it
	// reproduces the request bytes that predate the dialect seam, so nothing that leaves the field
	// alone speaks differently than it always did.
	effortDialect provider.EffortDialect

	// liveMode, when non-nil, is a sub-agent's read-only view of its PARENT's live mode: the
	// parent's effectiveMode accessor, captured at spawn (ADR 0013). The per-call
	// Resolution takes the TIGHTER of this and the child's own spawn mode, so a parent that
	// tightens mid-delegation (Shift+Tab down from Auto to Plan) gates/refuses the still-running
	// child's next call, while a parent loosening can never loosen it. Because the captured
	// accessor is the parent's EFFECTIVE mode, the view COMPOSES transitively: at depth 2 it
	// already folds in the top-level agent's live mode, so a tightening reaches every descendant
	// and no child's privileges can exceed its parent's. It is a closure over the
	// accessor — NOT the shared mode field/mutex — so the child observes the parent's mode
	// race-free but cannot mutate it. nil for a top-level Agent, which then behaves exactly as
	// before (its own mode governs).
	liveMode func() domain.Mode

	// parentSecrets, when non-nil, is a sub-agent's read of its PARENT's secret value set: the
	// parent's liveSecretValues, captured at spawn, which reads the parent's live Config under the
	// parent's bindMu and so folds in every ancestor's values in turn. A delegate's own set is that
	// plus its own bound key (secretValues), so a value the tree above it would redact is redacted
	// in its output too. nil for a top-level Agent, whose set is its own.
	parentSecrets func() []string

	// tokens is the structural token accounting behind the Budget view: a chars→token estimator
	// the loop calibrates against each Turn's server-reported usage (internal/context). It is
	// per-Session and NOT serialized — a resumed Agent recalibrates from its first UsageEvent,
	// reporting the default ratio and a zero Used until then. It is structural rather than a
	// Reaction, so it stays live under Bypass (D5/D6).
	tokens *apogeectx.TokenEstimator

	// usage is THIS Agent's cumulative token accounting — the running sum every UsageEvent it
	// emits is stamped with, so a Driver reads session totals off the latest event per agent
	// instead of summing a stream (domain.UsageEvent). It counts this Agent's own calls only:
	// newChildAgent builds a child through newDelegateAgent, which gives it a fresh zero tally, so a
	// sub-agent's events carry CHILD-LOCAL totals and per-agent grouping stays with the observer,
	// which already has the Depth and CallID stamps to group by. Like tokens it is per-Session
	// and NOT serialized — a resumed Agent counts from zero.
	usage usageTally

	// reading is THIS Agent's context-fill estimate between two Upstream readings: the last
	// reply's reported fill and the characters of every tool result appended since it, behind the
	// ContextEstimateEvent each tool-result append emits (contextcost.go). Like usage it is touched
	// only from the goroutine driving this Agent, is per-Session and NOT serialized, and a
	// sub-agent — a separate Agent — keeps its own.
	reading contextReading

	// prompts is the ONE prompt surface this Agent's Steps designate on their context
	// (domain.PromptSlot): the slot every human gate reached under a Step queues on, whatever KIND
	// of gate it is — an Approval the loop raises itself, or an ask_user question a tool raises one
	// interface boundary away. A Driver draws one prompt, so serializing each kind against itself
	// would still let an approval and a question collide once a fan-out is running (ADR 0039).
	// Since 2026-09-15 (plan 2026-09-14 - 03, item 5) no child holds ask_user, so the question in
	// that collision can only be the top-level agent's own; the slot is kept kind-blind regardless.
	// Every Agent constructs one, but only the OUTERMOST one is designated: WithPromptSlot keeps
	// whichever the context already carries, and a sub-agent runs under a context derived from its
	// parent's, so a whole tree — however deep, however wide — queues on the top-level Agent's and
	// a nested Agent's own stays inert.
	prompts *domain.PromptSlot

	// undoNote says WHY the journal is the journal it is: "" when the session's snapshot store is
	// open and undo reaches every workspace write, or the reason it does not — no git,
	// `undo-snapshots: false`, a store imaging a different workspace (ADR 0074 decision 2). It is
	// set with the journal itself (SetJournal) and read back through UndoNote, so a Driver can say
	// what undo can still reach in the same breath as why the wider coverage is not in force. Like
	// the journal it is live host state and is never serialized: a resumed session's note describes
	// the store THIS process opened.
	undoNote string

	// tasks is the model's own checklist — the complete list of what this run is doing, written
	// only through the task_list tool and re-rendered into the standing content on every request
	// (ADR 0072), or onto every request's tail under `stable-system-message`. Unlike the journal
	// and the registry above it IS session state (ADR 0022 §8): a list of sentences the model
	// wrote costs nothing to carry across a process, and carrying
	// it is the whole point — a resumed session that lost the checklist would have to rebuild it
	// from a history it no longer has. So it round-trips through agentState (state.go).
	// The ENGINE holds it and dispatch installs it on every call context (tasklist.WithList)
	// rather than a tool holding it, for the same ADR 0008 reason the consoles ride there:
	// SwapTools rebuilds tool instances when the roster changes mid-session, and a list held by
	// a tool that was rebuilt away would be a checklist nobody can update. newAgent always
	// supplies it. A delegated child gets its OWN fresh empty list rather than the parent's
	// (newChildAgentOn) — the one place the three diverge: a delegation is its own run with its
	// own decomposition, and a child ticking rows off the parent's checklist would rewrite a
	// list the parent is still working from.
	tasks *tasklist.List

	// tree is the tracked-file mutation floor around subprocess tool calls
	// (treesnapshot.go): git-status snapshots taken before and after each subprocess
	// run so the result names the workspace files the command changed. A structural
	// floor in the ADR 0006 class — always on, every mode including Bypass — active
	// only when the workspace root is a git repository (probed on the first subprocess
	// call, the first definitive answer latched for the Agent's life). newAgent always
	// supplies it; nil is an inactive floor, never an error.
	tree *treeSnapshotter

	// gitHost is the git runner the commit-secrets pre-check (secretsguard.go) resolves and
	// spawns its shadow runs through. newAgent sets gitexec.OS(); a test swaps in a fake Host to
	// script git's outcomes. A literal that omits it — the background host — is no less safe:
	// the zero Host is the real OS.
	gitHost gitexec.Host

	conv         domain.Conversation // serializable conversation state (ADR 0001)
	turns        *turnLifecycle      // owns the Turn/Exchange lifecycle state whole — index, inExchange, exchangeStart, the pending input, the wrap-up, fold and context-fill latches, the last fault — and the verbs that mutate it (internal/agent/turn.go)
	compacting   bool                // the fold re-entrancy guard, held by foldFor for every trigger (compact.go)
	wroteFile    bool                // the first-write latch: set once the conversation holds THIS Agent's first file-mutating call (latchFirstWrite) and never unset by a fold that drops it; seeded from the restored conversation (restoreState), cleared by ClearContext. It gates the `first-write-nudge` note (stampRequestTail)
	depth        int                 // sub-agent nesting level: 0 = top-level; a sub-agent runs at parent+1 (ADR 0013)
	callID       string              // the id of the sub_agent call that spawned this Agent, stamped on every Event it emits (domain.EventBase.CallID); empty at depth 0. The model's or server's id, so it can collide — runID is the run identity
	runID        string              // this Agent's RUN IDENTITY: the engine-minted id of the delegation it runs (runIDMinter), stamped on every Event it emits (domain.EventBase.RunID); empty at depth 0. Unlike callID it is unique across the whole tree, which is what tells two runs whose spawning calls share an id apart
	consoleOwner string              // this Agent's Console PRIVILEGE identity: the engine-minted key (console.Registry.MintOwner) its Consoles are stamped with and its end reaps by; empty at depth 0. Deliberately not callID — that id is the model's to choose, and two siblings of one Turn can collide on it (ADR 0059 §6)
	task         string              // the task this Agent was delegated, from the spawning sub_agent call's arguments — what an Approval prompt names it by (domain.ApprovalRequest.SubAgentTask); empty at depth 0
	seatFallback bool                // this delegation ASKED for the Sub-agent server (run_on) and no usable target was latched, so it was built on the session server instead (ADR 0069 decision 9): delegationResult appends the note that says so — for a workflow item's child, workflowPhaseResult and the workflow's answer (workflowAnswer), or its finish note when it runs in the background (finishNote). False for every other spawn, the absent ask included

	// nameMu guards name, which is the ONE identity field a running Agent may see replaced under
	// it: a delegation the model left unnamed is named out of band, by a completion that lands while
	// the child is already dispatching (ADR 0068). It follows the modeMu pattern for the same reason
	// every sibling above has its own lock — one mutex per field, named for the single field it
	// guards — and every reader goes through displayName(), every writer through setName().
	nameMu sync.RWMutex
	name   string // this Agent's display identity in words: the short name the spawning sub_agent call supplied (normalised to a trimmed first line) or the one the namer generated for it; empty = unnamed, and every display falls back to task. Display only, never privilege (ADR 0005)

	// children and mailbox are the child-addressing pair (ADR 0063 D1 — internal/agent/children.go):
	// children is the set of sub-agents THIS Agent currently has running, keyed by run id, and
	// mailbox is what a human queued for THIS Agent while it runs as somebody's child. They are
	// separate because they sit on opposite ends of the same hop: a message is addressed through the
	// parent's registry and delivered out of the child's mailbox, by the child's own Run.
	children childRegistry
	mailbox  childMailbox

	// mcpUnresolved is the set of reaction ids whose MCP resolution failure — the server not
	// connected, the tool missing, the wrong layer — this Agent has already reported
	// (reportSyncFailure, adr-0076-amend-1029): a resolution failure is reported once per entry per
	// Agent, a call failure every time. Its zero value is ready, because backgroundHost builds an
	// Agent without New.
	mcpUnresolved reportedOnce
	// retained is the set of delegations THIS Agent keeps for the rest of its session, keyed by
	// delegation name (children.go, ADR 0086 D1): what a continuation is spawned from. Filled by
	// runSubAgent after a capped, faulted, stopped, continued or named completed child's result is
	// read; it survives later Exchanges and rides the session snapshot, is emptied by /clear
	// (ClearContext), replaced by a restore with the restored snapshot's set (restoreState), cut
	// by a fork (CutSession), and put back as its Exchange opened by an abort (exchangeAborted) —
	// keeping what a background sub_agent child retained or took meanwhile (retainPastExchange). A
	// cancelled Turn leaves it standing: the cancel settles the delegations, it never drops them.
	retained retainedDelegates
	// background is the set of Workflows THIS Agent runs outside any Turn (background.go, ADR
	// 0089): the live ones — running, or queued behind another on their server — the snapshot's set
	// and held notes a restore loaded for ResumeWorkflows, the approvals and questions they wait on,
	// and the finish notes held for the parent. It rides the session snapshot as identifiers (the
	// `workflows` key) and one-line notes (`workflow_notes`); Close stops it on the top-level Agent
	// only, and ClearContext and RestoreSession stop the outgoing session's before the incoming one
	// resumes — unless KeepWorkflows marked that boundary to keep it.
	background backgroundManager
	// delegations is the ledger of every delegation THIS Agent spawned in its current Exchange —
	// spawn order, outcome, cause and resolved output target (children.go, apogee-clb): what the
	// `[engine — delegations]` note buildRequest stamps on the request tail is rendered from, once
	// the Exchange holds two delegations or one that did not complete. Opened and recorded by
	// runSubAgent, cleared as the next Exchange opens (step), never snapshotted.
	delegations delegationLedger
	// steered counts the mailbox messages that LANDED in this Agent while it ran as somebody's
	// child — what its result tells the parent model about in the steered trailer
	// (subagent.go, ADR 0063 D3). Unguarded on purpose: the child's own Step-driving goroutine is
	// the only writer (drainMailbox) and runSubAgent reads it on that same goroutine, after the
	// child's Run has returned.
	steered int

	// limits is this Agent's DELEGATE bounds (delegatelimits.go): the step, token and time caps
	// Run ends its one Exchange at, the clock the time cap counts from, the bound that ended it and
	// the max_steps ask the step cap clamped. Only newChildAgent seeds it (delegation.seed, from
	// Config.Delegation at spawn) and runSubAgent may clamp its step cap for that one delegation —
	// a top-level Agent keeps the zero value, which bounds nothing, because the main loop is the
	// human's to stop and a delegate's is nobody's. Structural (ADR 0006), not a Reaction: it stays
	// on under Bypass. Run is the ONE enforcement site.
	limits delegateLimits
	// capFold is the ENGINE FOLD of this Agent's conversation, written at the bound limits.hit names
	// before the wrap-up Turn is spent (foldForParent) and read into the capped result under
	// `[engine summary]` (delegationResult) — the report the parent receives whatever the child's
	// closing reply turns out to be. A delegate whose Exchange FAULTED writes it too
	// (finishAtFault): there it reaches no result, only the retention a continuation reads it
	// from (runSubAgent). Empty until a bound or a fault; the unavailable marker
	// (engineFoldUnavailableFormat) when the summary call faulted, or was never made because the
	// faulted delegate had completed no Turn.
	capFold string
	// stoppedByUser marks a delegate the human stopped singly (Agent.StopChild, ADR 0086 D4), or
	// that the cancel of its parent's Turn found running (ADR 0088 D2), and whose run the stop cut
	// short; stopUndelivered is what its mailbox still held at the stop. Both
	// are set by the spawning parent's runSubAgent on the CHILD, after the stopped fold, and read by
	// delegationResult alone: the stopped branch and the undelivered notes of its result.
	stoppedByUser   bool
	stopUndelivered []domain.UserInput
	// bindMu guards the cells a Server fallback rehome writes mid-Turn (applyRehome) — the Config,
	// the tool set, the parsers, the effort dialect and the seat's applied generation — against the
	// exported accessors a Driver calls from its own goroutine while a Step runs (Vision,
	// VisionRefusal, ThinkingEffort, SetAllowRules, SetReactions) and against a background launch
	// (StartRecipe with Background set, RerunFailed), which may run beside a Turn and reads those
	// cells from one copy taken under it (boundSnapshot). The loop's own reads run on the goroutine
	// that writes, so they take no lock; every other cfg write is idle-only (ADR 0011) and needs none
	// either — except the whole-Config commits of Rebind and SwitchUpstream, which take it for the
	// tools' secret feed (liveSecretValues), read on whatever goroutine a tool runs.
	bindMu sync.RWMutex

	// outputPath and outputTarget are the file a delegation was spawned to write — the `output_path`
	// argument of its sub_agent call (tools.SubAgentArgs.OutputPath), set on the CHILD by
	// runSubAgent and empty on every Agent whose spawn named none, the top-level Agent included.
	// outputPath is the path as the call spelled it, the spelling the wrap-up directive and the
	// refusal quote back to the model; outputTarget is that path resolved through the same write
	// fence write_file's own target is (tools.WorkspaceWriteTarget: workspace-joined, symlinks
	// followed), the spelling a wrap-up write_file call's target is compared against. It is not
	// privilege and reaches no ladder row: what it buys is the narrowing of the one write
	// turnLifecycle.wrapUp documents to that file. Structural like that latch: no config key, and
	// it holds under Bypass.
	outputPath   string
	outputTarget string
	// outputBefore is what outputTarget looked like just before this delegate's Run, recorded by
	// runSubAgent (recordOutputBaseline): the reference a FAULTED delegate's result reads its
	// draft note against (draftOutputSurvives), so a file that was already there when the child
	// was spawned is never reported as a draft the child wrote.
	outputBefore outputBaseline

	// workflowItem marks a WORKFLOW ITEM's child (workflowspawn.go, ADR 0087) and holds the finish
	// tool's receipt once one is accepted; nil on every other Agent. Set by the spawner on the CHILD
	// before its Run, it is the flag the finish-only paths branch on: the finish block in place of
	// the delegate report block, the Exchange ending on an accepted receipt (step), and the capped
	// closing Turn that offers finish alone (toolMenu, wrapUpCalls, wrapUpDirective).
	workflowItem *workflowChild

	// midExchangeCompaction lifts shouldAutoCompact's Exchange-boundary-only gate (S2) for this
	// Agent, so the estimate-driven fold may also run at a quiescent TURN boundary — the top of
	// step(), where the previous Turn's tool results are already committed. It is a DELEGATE
	// contract, set by newChildAgent alone: a child's whole life is ONE Exchange, so a
	// boundary-only trigger never fires for it however far its history outgrows the Budget, while
	// the main loop keeps folding at Exchange boundaries only so bench arms stay comparable.
	// Structural (ADR 0006), not a Reaction: there is no config key and it stays on under Bypass.
	midExchangeCompaction bool
}

// sharedHandles are the tree's shared handles: what every Agent of one session tree holds in common,
// composed once and copied WHOLE — by a delegate from its parent (newChildAgentOn → delegation.seed)
// and by a background host from its session (backgroundHost). The pointers and funcs among them are
// shared by reference, so what one Agent of the tree writes through them the others see; the
// durations and the context-file slice are copied as they stand. The one per-site exception is the
// Delegation latch of a child the model put on the SESSION seat: it is handed an empty latch of its
// own, swapped into its copy after the copy (ADR 0069 decision 3). Guards, the prompt slot and the
// checklist are deliberately not here: a delegate takes fresh ones and a background host shares
// the session's, so each site states its own.
type sharedHandles struct {
	// dial is the one seam every provider dial this Agent ever makes crosses (Dialer): New and
	// Resume dial the session's client through it, SwitchUpstream dials the replacement, and a
	// ROUTED spawn dials the child's own client with it before handing the same Dialer down, so a
	// host that injected one sees every connection its engine opens. Seeded with dialProvider at
	// construction and replaced only by WithDialer, on the constructor that took the option.
	dial Dialer

	// delegation is the Delegation-target latch — the Sub-agent server every delegation in this
	// tree routes to, or nil for today's parent-inheriting spawn (ADR 0045 —
	// internal/agent/delegationtarget.go). It is a live field of the anytime-safe class, like
	// Agent's parallelAgents and farWidth, but held by POINTER rather than by value: newChildAgent
	// hands the child the PARENT's holder, so one latch serves the whole tree and a host pushing to
	// the top-level Agent reaches a depth-2 spawn too. It carries its own lock for the same reason
	// those fields carry theirs, and is never nil on a constructed Agent (construction seeds it: a fresh
	// one at the top level, the parent's for a delegate — construct.go).
	delegation *delegationLatch

	// now is the request-render clock the configured system prompt's {{datetime}} placeholder
	// reads (ADR 0023). It is a field rather than a direct time.Now call so a test can pin the
	// rendered date — the injectable-clock shape cmd/apogee's sessionHost.now already uses.
	// newAgent seeds it with time.Now; it is never nil on a constructed Agent.
	now func() time.Time

	// onStandingRender is the standing-render counter seam: nil in production, and called once per
	// walk of the standing table (standingRenders) when a test sets it, so a test can pin how many
	// renders one tool-result commit takes.
	onStandingRender func()

	// contextFiles is the session's cache of discovered workspace context files
	// (Config.ContextFiles — internal/agent/contextfiles.go). It is filled at construction and
	// REFILLED only at a session boundary (ClearContext, a successful RestoreSession), so the
	// standing content a request carries is byte-stable for the life of a session — a
	// mid-session edit to a repo's AGENTS.md lands on the next session, not under a running
	// one. A sub-agent is handed the parent's slice verbatim (newChildAgent), so one session's
	// nested agents all speak from the same bytes. It is not serialized: the resolved-live
	// posture of ADR 0023 §6 means a resumed session re-reads the CURRENT files.
	contextFiles []contextFile

	// journal is the per-Exchange pre-image record behind the human's `/undo` (ADR 0051):
	// what every write replaced, grouped by the Exchange that caused it. It is LIVE HOST STATE,
	// not session state (ADR 0022 §8) — it is never part of the Session snapshot, and the Agent
	// never reads or writes a file for it. What it can REACH is the Driver's call: construction
	// supplies ADR 0051's funnel journal, which this process alone ever holds, and a
	// Driver that opened the session's own snapshot store hands that one over instead
	// (SetJournal), which is what lets a resumed session revert an earlier process's writes
	// (ADR 0074). A nil journal is the honest encoding of an
	// engine that records nothing, and every reader treats it as such rather than as an error.
	// A delegated child is handed the PARENT's instance rather than its own (newChildAgent), so
	// the whole tree's writes land in one Exchange's undo step; only the depth-0 Agent opens a
	// group on it (loop.go).
	journal *undo.Journal

	// snapshotAnnounce is the tree's announce lock for the undo snapshot's capturing/captured
	// notice pair (preCapture, dispatch.go): only the dispatch holding it while it waits on the
	// journal's pre-capture starts the notice grace, so a fan-out sibling or a delegated child
	// blocked on the same journal behind it emits no second pair. The root builds it
	// (seedTopLevel) and every delegate and background host shares the root's, exactly as the
	// journal is shared. nil announces without coordinating.
	snapshotAnnounce *sync.Mutex

	// snapshotGrace is how long a pre-capture runs before its capturing notice is said
	// (preCapture); 0 reads as snapshotNoticeGrace. Only a test sets it, to keep the wait short. A
	// child inherits it at spawn, so a test's short grace holds across the tree.
	snapshotGrace time.Duration

	// consoles is the set of interactive processes the model drives across Turns — the Console
	// family's live state (ADR 0059). Like the journal it is LIVE HOST STATE, not session state
	// (ADR 0022 §8) — in-memory, for this process only, never serialized — because what it holds
	// are running processes: a resumed session inherits no shells from the process that ended,
	// and an id from an earlier run is simply an id this registry does not have. newAgent always
	// supplies it; the nil receiver its close paths tolerate is the honest "no consoles" engine.
	// A delegated child is handed the PARENT's instance (newChildAgent), so one engine has one
	// set of Consoles however deep the delegation nests, and ownership is carried by the Console's
	// Owner field rather than by which Agent holds the registry: a delegation's end closes the
	// Consoles that delegation opened (Close) and nothing else.
	consoles *console.Registry

	// runIDs mints the run id of every delegation this Agent's tree spawns (runIDMinter). The root
	// Agent draws it once (seedTopLevel) and every delegate is handed the ROOT's instance
	// (delegation.seed), exactly as the Console registry is shared, so no two delegations anywhere
	// in one tree are handed the same id. Live host state, never serialized: a run id names a run of
	// this process, and a resumed session's root draws a fresh prefix.
	runIDs *runIDMinter

	// workflowLive reports whether a background workflow of this tree drives the folder id — the
	// ROOT's background manager's liveness (backgroundManager.isLive). The root binds it to its own
	// manager (seedTopLevel); every delegate is handed its parent's (delegation.seed) and a
	// background host copies it (backgroundHost), so a blocking launch anywhere in the tree refuses
	// a folder the root's background run still drives (admitBlocking). A delegate's own manager is
	// empty, which is why it never reads that one. nil admits every folder.
	workflowLive func(id string) bool

	// treeExpiries is the session tree's record of tracked-file mutation snapshots that expired
	// (treeSnapshotExpiries, treesnapshot.go): the root builds it (seedTopLevel) and every delegate
	// and background host shares the root's, so the skip is said once per session and the limit
	// counts the whole tree's expiries, while each Agent keeps a snapshotter of its own. nil never
	// latches and says nothing.
	treeExpiries *treeSnapshotExpiries

	// gitTools is the session's `git-tools-need-repo` decision (gitToolsLatch, treesnapshot.go):
	// whether the git tools leave the menu because the workspace is not a repository. The root
	// builds it (seedTopLevel), decides it before its first request (decideGitTools) and clears it
	// at both session boundaries; every delegate and background host shares the root's, so the
	// whole tree reads one decision and none of them probes. nil is undecided: the tools stay.
	gitTools *gitToolsLatch

	// cancelFoldBound is the longest the fold of each running child a cancel of this Agent's Turn
	// stops may take (foldStoppedChild); 0 reads as defaultCancelFoldBound. A child inherits it at
	// spawn, so one value bounds the whole tree's cancel folds.
	cancelFoldBound time.Duration

	// restreamHoldoff is the base of the wait before a transient fault's re-stream
	// (restreamHoldoffFor); 0 reads as defaultRestreamHoldoff. Only a test sets it, to skip the
	// production second. A child inherits it at spawn, so a test's short wait holds across the tree.
	restreamHoldoff time.Duration

	// shortSecretsWarned is the set of secret sources whose value was too short to redact and has
	// already been reported (secretValues), so each source is reported once per session however
	// many sets the tree builds and at whatever depth. The root builds it (seedTopLevel) and every
	// delegate and background host shares the root's. nil reports every time.
	shortSecretsWarned *reportedOnce
}

// stepCapErrFormat is the ErrorEvent text a delegate surfaces when it reaches its step cap — the
// human-facing half of the bound, and the only thing that says the delegation was CAPPED rather
// than finished. It says "capped" where the model-facing result head (stepCapResultFormat) keeps
// "stopped at its": "stopped" is the human's word for their own stop (ADR 0086 D4), and the head is
// the parent model's byte-stable contract. It is emitted at the cap and the Exchange then runs ONE further Turn — tool-less,
// bar write_file to a spawn-named `output_path` (Agent.outputPath) —
// for the child's closing report (finishAtStepCap), which is why the middle clause says what the
// engine does next rather than what it already has. It is a package constant, pinned by test,
// because the line names the key that raises the bound and a watcher acts on it. %d is the cap
// actually applied.
const stepCapErrFormat = "delegate capped at its step cap (%d steps) — asking it to sum up; " +
	"narrow the task or raise delegate-max-steps"

// tokenCapErrFormat and timeCapErrFormat are stepCapErrFormat for the two other bounds a delegate
// runs under (delegateLimits): the same shape and the same middle clause, because
// the engine does the same thing next, and each names the key that raises ITS bound. %d is the
// token budget applied; %s is the time limit, spelled by boundDurationText.
const (
	tokenCapErrFormat = "delegate capped at its token budget (%d tokens) — asking it to sum up; " +
		"narrow the task or raise delegate-max-tokens"
	timeCapErrFormat = "delegate capped at its time limit (%s) — asking it to sum up; " +
		"narrow the task or raise delegate-timeout"
)

// usageTally is one Agent's running token accounting: the sums and the call count behind the
// Cumulative reading of every domain.UsageEvent that Agent emits. It is deliberately a plain
// value struct on the Agent — the loop touches it only from the goroutine driving that Agent
// (the single-goroutine contract above; a fan-out's children are separate Agents with separate
// tallies), so it needs no lock, and holding no pointer keeps it copy-safe.
type usageTally struct {
	prompt     int
	completion int
	total      int
	cached     int
	calls      int
	// costMicros, priced and unpriced are the Spend (money) behind the same readings (ADR 0093):
	// the sum of every priced call's amount and the split of calls into priced and unpriced.
	costMicros int64
	priced     int
	unpriced   int
}

// record folds one completed upstream call's server-reported usage into the running totals and
// returns the UsageEvent to emit for it: the call's OWN counts in the fill fields, the UPDATED
// totals in Cumulative. TotalTokens is folded as the server reported it rather than
// recomputed from the two parts, so the totals stay consistent with the server's own arithmetic
// (a server may count cached or reasoning tokens the split does not show). cached — the share of
// the prompt the server answered from its prefix cache, 0 where it reports none — folds in the
// same way but is INFORMATIONAL throughout: no Budget, reducer or guard reads it, because a cached
// prompt token is still context the model reads; only the bill differs. A caller accounting
// for something other than a Turn's completion — Compaction — sets Maintenance on the returned
// event before emitting it.
//
// model and window are the emitting Agent's bound model and context window, stamped on the reading
// they produced. They are passed in rather than read off a member because the tally holds only its
// own arithmetic, and they are passed at all because a routed sub-agent runs on a model — and in a
// window — of its own (ADR 0045): without the stamp a Driver painting the child's fill has no way
// to say which model filled it, nor what it was full OF. served is the id the reply itself
// carried (provider.Delta.Model) — the model the server answered with, "" when it named none — and
// it is stamped beside model rather than in place of it because the two disagreeing is a fact a
// record should keep, not paper over.
//
// price is the emitting Agent's bound server price (Config.Price), and it is where every call
// apogee makes is priced (ADR 0093 decision 3): once, here, at the server the call went to, so a
// `/server` switch, a routed child or a `price:` edit moves the price of LATER calls and never
// reprices a recorded one. An unpriced server's call counts as unpriced and adds nothing to the
// amount (decision 4).
func (t *usageTally) record(
	base domain.EventBase,
	model, served string,
	window int,
	price domain.ServerPrice,
	prompt, completion, total, cached int,
) domain.UsageEvent {
	t.prompt += prompt
	t.completion += completion
	t.total += total
	t.cached += cached
	t.calls++
	cost, priced := price.Of(prompt, cached, completion)
	if priced {
		t.costMicros += cost
		t.priced++
	} else {
		t.unpriced++
	}
	return domain.UsageEvent{
		EventBase:          base,
		PromptTokens:       prompt,
		CompletionTokens:   completion,
		TotalTokens:        total,
		CachedPromptTokens: cached,
		Model:              model,
		ServedModel:        served,
		ContextWindow:      window,
		Cumulative: domain.Usage{
			Calls:              t.calls,
			PromptTokens:       t.prompt,
			CachedPromptTokens: t.cached,
			CompletionTokens:   t.completion,
			TotalTokens:        t.total,
			CostMicros:         t.costMicros,
			PricedCalls:        t.priced,
			UnpricedCalls:      t.unpriced,
		},
		CostMicros: cost,
		Priced:     priced,
	}
}

// Dialer opens the provider connection an Agent speaks over: a Responder bound to endpoint and
// model, carrying apiKey on every request — the bearer token, and an empty key sends no auth
// header — with opts applied to the client it builds. It is the ONE seam every dial in the engine
// crosses: the session's client (New, Resume), the replacement a `/server` switch binds
// (SwitchUpstream, ADR 0024) and the client a ROUTED spawn builds for its child (ADR 0045), which
// inherits the Dialer in turn. The default is dialProvider, the real OpenAI-compatible client;
// a test injects one through WithDialer and receives every connection the engine would have opened,
// in-process and in order, without standing up an HTTP server.
//
// A Dialer never fails — construction cannot, so neither can a switch or a spawn (rebind.go's
// commit point relies on it): a malformed endpoint surfaces at request time, matching the real
// client. opts is what dialOptions composes for the Config of the Agent that will speak over the
// connection: the wire that server's entry names (provider.WithWire — ADR 0078) and, when
// cfg.Inspector asks for it, the Inspector's wire observer (armWireCapture); a fake that speaks no
// wire may ignore it.
type Dialer func(endpoint, model, apiKey string, opts ...provider.Option) provider.Responder

// dialProvider is the default Dialer: the real OpenAI-compatible provider client at endpoint,
// bound to model and carrying apiKey — the one site in the engine that builds a provider.Client.
func dialProvider(endpoint, model, apiKey string, opts ...provider.Option) provider.Responder {
	return provider.NewClient(endpoint, model, append(opts, provider.WithAPIKey(apiKey))...)
}

// Option configures New or Resume beyond what Config states: the seams a Config cannot carry
// because they are code, not settings, and the construction seed's handles — the undo journal, the
// delegation seat and the delegation target — which are live host objects rather than settings
// (functional-options pattern; every Option has a default and only a host with a reason overrides
// it). The root facade forwards them: apogee.New and apogee.Resume take the same Options, and
// apogee.go aliases the seed's constructors for a Driver that reaches the engine through it.
type Option func(*constructOptions)

// constructOptions is what the Options resolve to before an Agent exists: the values New and
// Resume read while they build. Its zero value is not usable; resolveOptions seeds the defaults.
// Every field past dial and fallback is a member of the construction seed (applyConstructionSeed),
// nil meaning the Option was not given and construction's own default stands.
type constructOptions struct {
	dial     Dialer
	fallback FallbackResolver // the seat's fallback resolver (WithFallbackResolver); nil consults none

	journal  *undo.Journal // the session's undo journal (SetJournal), with undoNote beside it
	undoNote string
	seat     *DelegationSeat   // the Sub-agent server's display facts (SetDelegationSeat)
	target   *DelegationTarget // the resolved Delegation target (SetDelegationTarget)
}

// WithDialer replaces the Dialer every provider dial of the constructed Agent — and of every
// Agent it spawns — crosses (see Dialer). nil is ignored, leaving the default in place.
func WithDialer(dial Dialer) Option {
	return func(o *constructOptions) {
		if dial != nil {
			o.dial = dial
		}
	}
}

// WithUndoJournal seeds the undo journal the constructed Agent records into, with the note that says
// why it is the journal it is — what SetJournal installs, applied before construction announces the
// session. A nil journal is ignored, as SetJournal ignores one: construction's in-memory journal
// stands.
func WithUndoJournal(j *undo.Journal, note string) Option {
	return func(o *constructOptions) {
		if j != nil {
			o.journal, o.undoNote = j, note
		}
	}
}

// WithDelegationSeat seeds what the orientation block tells the model about the Sub-agent server —
// what SetDelegationSeat installs, applied before construction announces the session. nil seeds no
// seat.
func WithDelegationSeat(seat *DelegationSeat) Option {
	return func(o *constructOptions) { o.seat = seat }
}

// WithDelegationTarget seeds the Delegation target the constructed Agent's spawns route to — what
// SetDelegationTarget installs, so a usable target states the far width the model is told, applied
// after the seat (whose door forgets that width) and before construction announces the session. nil
// seeds no target.
func WithDelegationTarget(target *DelegationTarget) Option {
	return func(o *constructOptions) { o.target = target }
}

// WithFallbackResolver hands the constructed Agent the resolver it consults before it abandons a
// Turn for an upstream fault a different server could be expected not to share
// (provider.UpstreamFault.FallbackEligible). The resolver is the Driver's: it knows the seat's
// servers, waits out the grace window and walks the fallback list, so the engine reads no config of
// its own (ADR 0031). nil — the default — consults none, and the Turn is abandoned exactly as it
// always was.
func WithFallbackResolver(r FallbackResolver) Option {
	return func(o *constructOptions) { o.fallback = r }
}

// FallbackResolver is the Driver-side seam the respond phase consults when a Turn would be
// abandoned for a fault that is the upstream's own (provider.UpstreamFault.FallbackEligible): after
// the transient re-stream budget is spent, before the fault surfaces as an ErrorEvent. It is
// wire-silent — it answers with values, never by streaming — and the engine reads nothing from it
// but its answer.
//
// One resolver instance serves one seat — the session's, or the Sub-agents seat — and every Agent
// on that seat consults the same instance, so the instance is where the seat's state lives: it runs
// the grace window and the list walk once per failed upstream (single-flight) and hands every caller
// reporting a fault on that upstream the same answer; and it remembers that the seat has fallen
// over, so a later fault on the fallback
// walks the rest of the list rather than going back. Resolve may block for the whole grace window,
// and must return promptly once ctx is cancelled — the engine reads a cancelled ctx as the user's
// cancel, whatever answer comes back. The shared run itself must not die with the caller that
// started it, so a resolver runs it detached from ctx (context.WithoutCancel, under a backstop of
// its own) and only each caller's own wait honours that caller's ctx.
//
// On the Sub-agents seat a caller cancelled during the wait does not end the engine's interest in
// the run, when the resolver also implements FallbackLandingJoiner: the engine joins the run still
// going about the same report on a context stripped of that cancel, to observe where it lands and
// re-latch the tree from its answer (FallbackAnswer.Target). The engine never calls Resolve for
// that observation, since a Resolve with no run in flight starts one; a resolver without the joiner
// gets no post-cancel re-latch, and its landing re-latches the tree only when a routed child's own
// consult is answered with it.
//
// A resolver announces nothing: the engine emits the one UpstreamSwitchedEvent per seat move itself.
// On the Sub-agents seat, where every routed child moves a holder of its own, it claims that one
// announcement per (resolver, FallbackAnswer.Server), so a resolver whose dynamic value is
// comparable — a pointer, the usual case — must be the one instance its seat's targets carry; one
// whose value is not comparable (a func adapter, a struct holding a slice) is accepted, and its
// claim falls back to each moving Agent's own holder, so routed siblings faulting together each
// announce their own move.
type FallbackResolver interface {
	Resolve(ctx context.Context, report FallbackReport) FallbackAnswer
}

// FallbackLandingJoiner is the optional half of a FallbackResolver the engine's post-cancel
// observation uses (Agent.awaitLanding): on the Sub-agents seat, once every routed caller of a run
// was cancelled during the wait, the engine joins the run about the same report to learn where it
// lands and re-latch the tree from a switch. The engine type-asserts the seat's resolver for it; a
// resolver without it is consulted only through Resolve, and gets no post-cancel re-latch.
//
// JoinLanding only ever joins: it waits for the run still going on report's failed server and
// returns its answer with true, or returns the zero answer and false at once when no run is in
// flight — one that ended without moving the seat and was dropped — so it never starts a grace
// window, a list walk or a landing. A run that moved the seat and is still held answers its switch.
// It must return promptly once ctx is cancelled, with false; the engine calls it on a context free
// of the caller's cancel, so the run's own backstop is what ends the wait.
type FallbackLandingJoiner interface {
	JoinLanding(ctx context.Context, report FallbackReport) (FallbackAnswer, bool)
}

// FallbackListNamer is the optional half of a FallbackResolver that tells the engine whether the
// seat's bound server entry names a non-empty `fallback:` list. A server still loading its model
// answers 503 with its loading reply, which the provider waits out patiently (up to ten minutes)
// unless the request yields that wait (provider.Request.SkipLoadingWait); the engine yields it on a
// Turn's request exactly when NamesFallback answers true, so the resolver's own `fallback-after:`
// grace governs a seat that has somewhere to fall over to, and a seat that has nowhere waits the
// load out (ADR 0105). A compaction summary's call never yields it, since no resolver acts on its
// fault (adr-0105-amend-1210). It is asked on every request, so it must answer from what it holds, without blocking. A
// resolver without it is read as naming one — an embedder that installed a resolver meant its
// grace to govern — and a seat with no resolver never yields the wait.
type FallbackListNamer interface {
	NamesFallback() bool
}

// FallbackReport is what the engine tells a FallbackResolver about the fault it would abandon a
// Turn for.
type FallbackReport struct {
	// Server and Model name the upstream the faulted request was sent to — the Agent's bound
	// `servers:` entry (domain.Config.ServerName, "" when the host names none) and the model the
	// request named.
	Server string
	Model  string
	// Fault is the fault's class, as the provider classified it on the terminal DeltaError. It is
	// always FallbackEligible: no other fault reaches a resolver.
	Fault provider.UpstreamFault
	// RecoveredSpent reports that this Turn has already spent its one "recovered" resend: the
	// primary came back once and failed again. The resolver skips the grace window and goes straight
	// to the list walk, and a FallbackRecovered answer to it is read as FallbackNone — a primary
	// that flaps cannot loop the Turn.
	RecoveredSpent bool
}

// FallbackVerdict is the kind of a FallbackAnswer.
type FallbackVerdict int

const (
	// FallbackNone is the zero verdict: nothing to move to — no fallback is live, or the resolver
	// has nothing to say. The Turn is abandoned exactly as it would be without a resolver.
	FallbackNone FallbackVerdict = iota
	// FallbackRecovered says the failed upstream came back inside the grace window: the engine
	// resends the same request on the same upstream with a fresh re-stream budget, once per Turn.
	FallbackRecovered
	// FallbackSwitch says the seat moves to the fallback the answer's Upstream, Rebind and Server
	// describe.
	FallbackSwitch
)

// FallbackAnswer is a FallbackResolver's answer to one FallbackReport.
type FallbackAnswer struct {
	// Verdict is what the engine does next.
	Verdict FallbackVerdict
	// Upstream, Rebind and Server describe the fallback a FallbackSwitch moves the seat to, resolved
	// whole by the Driver once the fallback's heartbeat beat: the endpoint and its dial facts, the
	// per-model bindings for the model that beat observed (what rebindSpecFor builds — prompt
	// template, model profile, window, output cap), and the fallback's `servers:` entry name in the
	// human's words. They are zero on every other verdict.
	Upstream UpstreamSpec
	Rebind   RebindSpec
	Server   string
	// Waited is how long the grace window ran before the resolver answered.
	Waited time.Duration
	// Target is the Delegation target the fallback makes of the Sub-agents seat, resolved whole by
	// the Driver from the same beat — the target a host would latch for the fallback had the human
	// named it — and carrying the seat's own resolver as its Fallback. When the engine first
	// observes a routed landing of this move in the tree — a routed child's consult answered with
	// the switch, or, when every caller was cancelled during the wait, the engine joining the run
	// that went on (FallbackLandingJoiner, Agent.consultResolver) — it re-latches the tree's Delegation
	// target to it and states its ParallelAgents as the far width on the root, so later spawns route
	// to the fallback rather than to the dead server, with no beat and no Driver push. It is honoured
	// only while the landing child's resolver is the one the latch is armed on
	// (delegationLatch.relatch): a `/sub-agents-server` switch or a relist that replaced it since
	// makes the answer stale. nil re-latches nothing, and a session-seat answer's Target is never
	// read.
	Target *DelegationTarget
	// ParallelAgents is the session server's fan-out width the fallback makes true, resolved by the
	// Driver from the same beat as it resolves its primary's — a session-seat answer only. When the
	// Agent whose rehome moves the session seat lands it, the engine applies the width to the root
	// as SetParallelAgents does (delegationLatch.setSessionWidth), so the root's stated width and
	// fan-out ceiling follow the move where no Sub-agent server's far width is stated
	// (statedDelegationWidth). 0 leaves the width alone — what a Driver that re-states the width
	// itself on the move answers (the TUI's caps, ADR 0039 decision 2) — and a Sub-agents seat
	// answer's is never read.
	ParallelAgents int
}

// SeedRefusedError is the refusal New and Resume return when the construction seed's reaction lanes
// (Config.Sync, Config.Observe) are ones SetReactions would refuse. It wraps that same error, so its
// sentence is SetReactions' sentence word for word and errors.Is still finds
// domain.ErrInvalidReaction through it; a Driver tells a seed refusal from every other construction
// failure with errors.As.
type SeedRefusedError struct {
	err error
}

// Error is the wrapped refusal's own sentence.
func (e *SeedRefusedError) Error() string { return e.err.Error() }

// Unwrap returns the error SetReactions would have returned for the same lanes.
func (e *SeedRefusedError) Unwrap() error { return e.err }

// ValidateSeed is the engine's whole check of a construction seed's reaction lanes, exported so a
// Driver can run it before it hands the same lanes anywhere else (the observe Runner's Replace
// among them): gen is validated as SetReactions validates a swapped-in Generation — unscoped, both
// lanes — and only then is its sync lane scoped to workspaceDir. It returns nil, or a
// *SeedRefusedError whose sentence is exactly the one New and Resume return for the same seed:
// construction refuses a seed through this check and no other (buildAgent).
func ValidateSeed(gen domain.Generation, workspaceDir string) error {
	_, err := validateSeed(gen, workspaceDir)
	return err
}

// validateSeed is ValidateSeed returning, beside the verdict, the sync lane scoped to workspaceDir —
// the list construction arms. A refusal from either step is wrapped as a *SeedRefusedError.
func validateSeed(gen domain.Generation, workspaceDir string) ([]domain.Reaction, error) {
	if err := validateGeneration(gen); err != nil {
		return nil, &SeedRefusedError{err: err}
	}
	scoped, err := scopeSync(gen.Sync, workspaceDir)
	if err != nil {
		return nil, &SeedRefusedError{err: err}
	}
	return scoped, nil
}

// resolveOptions applies opts over the defaults.
func resolveOptions(opts []Option) constructOptions {
	o := constructOptions{dial: dialProvider}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// New constructs an Agent from cfg. It validates the configuration — including the
// Auto-mode/Confinement gate (ADR 0004) and the armed Reaction set (ADR 0076,
// a duplicate or ill-formed id is a startup error) — and returns an error rather than
// silently degrading a misconfigured surface. The root facade forwards apogee.New
// here, dialling the session's client at cfg.Endpoint through the Dialer (P1.1; the real
// OpenAI-compatible client unless WithDialer says otherwise) carrying cfg.APIKey —
// unconditionally, since an empty key sends no auth header — under the wire cfg.Wire names
// (dialOptions) and, only when cfg.Inspector asks for it, the Inspector's wire observer (wireTap).
//
// The Agent finishes its own construction from one CONSTRUCTION SEED, applied in one fixed order
// before the announcement below: the sync lane cfg.Sync names (validated as SetReactions validates a
// swapped-in lane, then scoped to the workspace — buildAgent), then the undo journal
// (WithUndoJournal), the delegation seat (WithDelegationSeat) and the delegation target
// (WithDelegationTarget), so the target's far width is the one the model is told. A seed whose lanes
// SetReactions would refuse fails construction with a *SeedRefusedError wrapping that same error —
// the verdict ValidateSeed gives a Driver that checks the seed first.
//
// Construction is a Session boundary: its last act announces the session-started notice with start
// "new" to the observe Runner — after the fenced runner is bound, so a repo `run:` the notice fires
// runs under this Agent's permit, and after the seed, so a seeded session-started advise entry runs
// at this boundary. A construction that refuses returns before it, so it announces nothing; a
// Driver hands New everything that can refuse in the seed, so the Agent it gets back is announced.
func New(cfg domain.Config, opts ...Option) (*Agent, error) {
	o := resolveOptions(opts)
	wire, tap := dialOptions(cfg)
	a, err := newAgent(cfg, o.dial(cfg.Endpoint, cfg.Model, cfg.APIKey, wire...))
	if err != nil {
		return nil, err
	}
	a.dial = o.dial                                       // the seam the dial above crossed is the one every later dial of this Agent crosses
	a.seating = ownedSeat(a.seating.upstream, o.fallback) // this Agent dialled that client, so Close is the one that tears it down
	tap.bind(a)
	a.bindProjectRun()
	a.applyConstructionSeed(o)
	a.announceSessionStart(domain.SessionStartNew)
	return a, nil
}

// Resume reconstructs an Agent from a prior Session snapshot. Config supplies the
// live delegates (Approver, Confiner, EventSink) and state roots again — only the
// serializable conversation state comes from snap. External connections (MCP,
// network) reconnect fresh; no server-side state is restored (ADR 0008). It takes the
// same Options as New: a resumed session dials its own client, through the same seam, and is
// finished from the same construction seed in the same order. Its construction boundary is announced
// as New's is, with start "new": a resumed START constructs its session afresh, unlike a live
// RestoreSession.
func Resume(cfg domain.Config, snap domain.Session, opts ...Option) (*Agent, error) {
	o := resolveOptions(opts)
	wire, tap := dialOptions(cfg)
	a, err := resumeAgent(cfg, snap, o.dial(cfg.Endpoint, cfg.Model, cfg.APIKey, wire...))
	if err != nil {
		return nil, err
	}
	a.dial = o.dial                                       // as in New
	a.seating = ownedSeat(a.seating.upstream, o.fallback) // as in New: a resumed session dials its own client and owns it
	tap.bind(a)
	a.bindProjectRun()
	a.applyConstructionSeed(o)                     // as in New
	a.announceSessionStart(domain.SessionStartNew) // as in New: a resumed start is a CONSTRUCTED session
	return a, nil
}

// Close releases the Agent's resources. Because tools are stateless across Turns (ADR 0008),
// there is no live tool state to flush; what Close tears down is the provider client — but only
// the one this Agent OWNS, meaning the client New, Resume, SwitchUpstream or a routed spawn
// dialled for it (ownsUpstream). A sub-agent speaking over its PARENT's client closes nothing, so
// the session's connection survives every delegation that borrowed it, and an in-process
// Responder injected through the internal seam has no connection to close at all.
//
// The Consoles this Agent's run opened are the one live resource it DOES tear down (ADR 0059 §6),
// because Close is the only place that knows the run has ended: a delegated child closes the
// Consoles its own call id owns and leaves its parent's alone, and the top-level Agent closes
// every Console the engine holds. That makes this both the delegation-end site — subagent.go's
// deferred sub.Close() covers the normal, error, cancelled and faulted exits alike — and the
// engine-exit site (cmd/apogee's lateEngine.Close, internal/run).
//
// It is idempotent, and it does not end the Agent: closing a client only returns its idle
// sockets, so a later request dials again. The other live resources of a running session belong
// to the host that wired them rather than to this call: cmd/apogee closes the MCP connections
// alongside it, and the log sink is torn down by the TUI that opened it (internal/tui).
//
// The background workflows are the other live resource it ends (ADR 0089 D5, background.go): on
// the top-level Agent only — the closeConsoles rule — so a finishing delegate's deferred Close
// never reaches them. Each is stopped with its finished items kept, and Close waits for them to
// end — the ones an earlier ClearContext or RestoreSession stopped without waiting included — before
// it closes the Consoles; a resumed session starts them again from their folders (ResumeWorkflows).
// It also cancels, through the session briefing (sessionBriefing.close), the session-start advise
// runs the last boundary started and the compaction advise runs the last fold started — after it
// shuts the boundary's pre-first-prompt window, so a live swap after Close arms a session-started
// entry for neither lane: no advise run starts and no observe entry reaches the Runner until a
// later boundary reopens the window. No production Driver swaps after Close: cmd/apogee stops its
// settings watchers and closes its Reaction Runner before the engine.
func (a *Agent) Close() error {
	if !a.isDelegate() {
		a.briefing.close() // shuts the window before it stops the session-start and compaction lanes
		a.stopAllBackground()
		a.background.waitAll()
	}
	a.closeConsoles()
	return a.closeOwnedUpstream(a.seating.upstream.responder())
}

// closeConsoles ends the Consoles this Agent's run is responsible for. Ownership is the Console's
// own Owner field, not the registry (one registry serves the whole tree): a child at depth ≥ 1
// closes the Consoles stamped with its own minted owner key, and the top-level Agent — whose key
// is empty, and which is the last thing standing — closes them all.
//
// Best-effort by contract, like every close on the way out: a process that resists teardown must
// not stop the Agent from closing its client, and there is no caller left to report it to.
func (a *Agent) closeConsoles() {
	if a.isDelegate() {
		a.consoles.CloseOwnedBy(a.consoleOwner)
		return
	}
	a.consoles.CloseAll()
}

// closeOwnedUpstream tears down up when this Agent owns it and it actually holds a connection —
// the io.Closer seam provider.Client satisfies and no in-process fake does. It is the single
// teardown path: Close applies it to the current Upstream, SwitchUpstream to the one it retires.
func (a *Agent) closeOwnedUpstream(up provider.Responder) error {
	if !a.seating.ownsUpstream {
		return nil
	}
	closer, ok := up.(io.Closer)
	if !ok {
		return nil
	}
	return closer.Close()
}

// ----------------------------------------------------------------------------
// Stepping & Turns (ADR 0007)
// ----------------------------------------------------------------------------

// Submit enqueues user input to begin (or continue) an Exchange. It does not run
// the loop; the next Step/Run consumes it. Submitting mid-Exchange is an error.
//
// Submitting with no model bound is also an error (errNoModelBound): construction no longer
// requires Config.Model, so a host may run ahead of its Upstream discovery and bind the model
// later through Rebind (ADR 0024) — this is the gate that keeps a model-less request off the
// wire until it does.
//
// An input carrying images (UserInput.Images) is refused here, before any request, when the bound
// server does not accept them (Config.Vision) or when an image breaks a cap (checkInputImages).
func (a *Agent) Submit(in domain.UserInput) error {
	if a.cfg.Model == "" {
		return errNoModelBound
	}
	if err := a.checkInputImages(in); err != nil {
		return err
	}
	if err := a.turns.submit(in); err != nil {
		return err
	}
	a.briefing.inputArrived() // the session's first user message ends its pre-first-prompt window
	return nil
}

// Step advances the loop exactly one Turn and returns at a quiescent boundary — no
// in-flight stream, no in-flight tool call, conversation state fully serializable
// (ADR 0007). Streaming tokens and Approval prompts happen *inside* a Step (via the
// EventSink and Approver). Snapshot and Resume are valid only at the boundary Step
// returns at.
//
// Cancellation: cancelling ctx abandons the in-flight Upstream call or tool and
// returns at the next quiescent boundary with StepResult.Status == StatusCancelled
// and conversation state left serializable — never half-streamed (ADR 0007).
//
// Recovery: a panic in a tool or Reaction is caught at that extension boundary,
// converted to an ErrorEvent, and the loop degrades to the quiescent boundary
// rather than unwinding into the host (ADR 0007 / ADR 0002). Step returns a non-nil
// error only for loop-level faults the Agent itself cannot localise.
//
// Step holds stepMu for the whole call, as Run does, so a SwapTools from another goroutine is
// refused while it runs rather than racing it (swaptools.go).
func (a *Agent) Step(ctx context.Context) (domain.StepResult, error) {
	a.stepMu.Lock()
	defer a.stepMu.Unlock()
	res, err := a.step(ctx)
	a.emitTurn(res)
	return res, err
}

// emitTurn reports one completed Turn boundary as a TurnEvent (observation-only, ADR 0073). It is
// called at the EXPORTED returns — Step's, and each boundary Run hands back — and deliberately not
// inside step(): StepCapped is decided only after step() returns, and the capped fallback boundary
// finishAtStepCap builds from turns.end never passes through step() at all, so an emit down there
// would misreport both. One StepResult, one event.
//
// Each boundary's TurnEvent is followed by one ContextCostEvent at the same identity: the standing
// rows this agent's ContextCost reports as the Turn leaves them, read here — never computed twice —
// so every boundary (Step's, Run's and the step-capped fallback) carries exactly one of each.
func (a *Agent) emitTurn(res domain.StepResult) {
	base := a.base(res.TurnIndex)
	a.cfg.Events.Emit(domain.TurnEvent{
		EventBase:  base,
		Status:     res.Status,
		Faulted:    res.Faulted,
		StepCapped: res.StepCapped,
	})
	a.cfg.Events.Emit(domain.ContextCostEvent{EventBase: base, Cost: a.ContextCost()})
}

// Run steps the loop until the Exchange completes (a final no-tool response),
// cancellation, or a loop-level error — a convenience wrapper over Step for hosts
// that do not need Turn-level control. It returns the StepResult of the Step that ended
// the loop (StatusExchangeComplete or StatusCancelled). Each intermediate Turn still
// returns at its own quiescent boundary, so a cancel delivered through ctx is honoured at
// the next boundary exactly as it is under Step. The bench drives Step directly.
//
// Run owns the between-Steps boundaries it loops over, so a TOP-LEVEL Run offers no seam to
// interject at: an embedder that wants to commit a mid-Exchange user message (Interject) drives
// Step itself and calls it between the Steps it makes.
//
// A CHILD's Run is the one exception, and it exists because nothing outside the engine drives a
// sub-agent's Steps — a delegation runs to its boundary inside the parent's Turn, so there is no
// host loop to hang the delivery on. So a child's Run drains its own mailbox at every boundary it
// is about to step past, committing what a human addressed to that child through InterjectChild
// (children.go). ADR 0063 D1 records this and supersedes ADR 0025's rejected Run-side drain for
// depth > 0 ONLY: the top-level contract in the paragraph above stands unchanged.
//
// It is also the one place the DELEGATE STEP CAP is enforced (delegateLimits.steps) — and, since
// the token and time bounds joined it (delegateLimits.tokens, .time), the one place all three are: a
// child agent that is still asking for tools after its capped number of Turns, or whose prompt
// tokens or wall clock have reached their bound, leaves this loop rather than looping on, is given
// one further tool-less Turn (bar write_file to a spawn-named `output_path` — Agent.outputPath) to
// report what it has (finishAtStepCap), and the boundary returned
// carries StepCapped. A Step-driving host is not capped — it decides when to stop stepping itself
// — and neither is a top-level Agent, whose caps are always 0. A child's FAULT leaves the loop
// through finishAtFault on the way out: the boundary is returned exactly as it was, but the fold
// a continuation needs is written first, so the parent can retain the faulted child as it retains
// a capped one (runSubAgent) — a top-level Run is exempt from that too.
func (a *Agent) Run(ctx context.Context) (domain.StepResult, error) {
	a.stepMu.Lock()
	defer a.stepMu.Unlock()
	// The time bound counts from the child's first request, which this Run is about to make; the
	// reading is taken once, so a resumed loop never restarts the clock.
	a.limits.startClock(a.now)
	for {
		res, err := a.step(ctx)
		a.emitTurn(res)
		if err != nil || res.Status != domain.StatusTurnComplete {
			if err == nil {
				a.finishAtFault(ctx, res)
			}
			return res, err
		}
		// The delegate step cap, counted and enforced HERE and nowhere else (limits): step() is
		// the Turn, and a Turn cannot know how many came before it. The count is taken AFTER the
		// Turn completed, which is after its tool calls were dispatched and their results
		// appended — so the history the parent snapshots ends on a complete tool round and stays
		// alternation-clean. A top-level Agent has no cap and never leaves this loop early.
		// The token and time bounds are checked at the same boundary for the same reason: each
		// is a fact about the Turns already spent, and the history still ends on a complete tool
		// round when one trips.
		a.turns.exchangeTurns++
		if bound, hit := a.delegateBoundHit(); hit {
			a.limits.hit = bound
			capped := a.finishAtStepCap(ctx, res)
			a.emitTurn(capped)
			return capped, nil
		}
		// AFTER the cap check, because this boundary is only a delivery point if another Turn
		// actually follows it: committing a remark into an Exchange that ends here would report it
		// as landed to a model that never reads it. What stays queued is reported undelivered when
		// the run ends (runSubAgent).
		a.drainMailbox(ctx, a.turns.index)
	}
}

// finishAtStepCap ends the open Exchange at a delegate bound — the step cap it is named for, or
// the token or time bound limits.hit says tripped instead, which take the same path with their own
// markers (boundErrText) — but not before spending one further Turn on the child's CLOSING
// REPORT. It surfaces the bound to the human as one ErrorEvent
// (the child's own stream, at its Depth), then latches wrapUp for exactly one step(): the tool
// menu is withdrawn and the request tells the delegate why its tools are gone and asks it to
// report to the agent that delegated the task (subagent.go's wrapUpDirectiveFormat, loop.go's
// three seams). The one tool that survives the withdrawal is write_file, once (wrapUpWriter) —
// for a delegation spawned with an `output_path` (Agent.outputPath) for exactly that file: the
// request also says what may still be written, and step() dispatches that one call before ending.
// What the parent reads is then AUTHORED rather than scavenged from whatever the
// child happened to narrate alongside its last tool call.
//
// That Turn is EXTRA and uncounted: turns.exchangeTurns is advanced only by Run's loop, which this
// exit has already left, so `delegate-max-steps: 3` still buys three working Turns plus this one
// reply. It also cannot repeat — nothing loops here.
//
// last is the StepResult of the Turn that reached the cap. Four outcomes, in the order they are
// decided:
//
//   - CANCELLED — returned as a cancel, exactly as a cancel inside any other child Turn: the
//     parent's runSubAgent stops the child and folds its work as the human's stop does (ADR 0088).
//   - COMPLETED — the wrap-up's own boundary is returned with StepCapped forced true, so the
//     parent still reads the partial marker rather than a finish that did not happen.
//   - FAULTED or errored with the Exchange left OPEN — close it on the exit table's endStepCapped
//     row, which is the clean capped boundary this function produced whole before it had a Turn to
//     spend. The wrap-up's boundary is not trustworthy here, so the Turn reported is still the one
//     that reached the cap, its wall time reconstructed from the elapsed step() already measured.
//   - FAULTED with the Exchange already closed (endAbandoned) — take that boundary, clear Faulted
//     and set StepCapped.
//
// The last two are the ratified fallback: a cap is never reported to the parent as a failure. That
// is also why Faulted must be CLEARED and not merely joined by StepCapped — delegationResult tests
// Faulted BEFORE StepCapped (subagent.go), so a still-faulted boundary would reach the parent as
// the error result this path exists to avoid. It then hands the parent the engine fold under
// `[engine summary]` and, under `[delegate's closing report]`, lastVisibleText() else
// stepCapNoTextMarker.
//
// The ENGINE FOLD comes first, before the wrap-up Turn is spent (foldForParent): the report the
// parent reads is authored by the engine from the conversation as it stands at the bound, so a
// wrap-up that faults, answers with a tool call or narrates instead of reporting costs the parent
// nothing it could have read.
func (a *Agent) finishAtStepCap(ctx context.Context, last domain.StepResult) domain.StepResult {
	a.cfg.Events.Emit(domain.ErrorEvent{
		EventBase: a.base(last.TurnIndex),
		Source:    "loop",
		Err:       a.boundErrText(),
	})

	a.capFold = a.foldForParent(ctx, 0)

	defer a.turns.capped()()

	res, err := a.step(ctx)
	switch {
	case res.Status == domain.StatusCancelled:
		return res
	case err == nil && !res.Faulted:
		res.StepCapped = true
		return res
	case a.turns.inExchange:
		return a.turns.end(ctx, &turnRun{turn: last.TurnIndex, start: time.Now().Add(-last.Elapsed)}, endStepCapped)
	default:
		res.Faulted = false
		res.StepCapped = true
		return res
	}
}

// finishAtFault is the FAULTED delegate's counterpart to finishAtStepCap, run by Run as a child's
// Exchange ends abandoned (res.Faulted): it writes the engine fold of the conversation as it stands
// at the fault (capFold, foldForParent) so the parent can RETAIN the child exactly as it retains a
// capped one (runSubAgent) and continue the work from the fold rather than re-spawn it from
// nothing — a delegate that spent an hour of tool rounds before its upstream died is worth that
// much (issue apogee-60x, ADR 0082). Nothing else changes: res.Faulted stays true, the result the
// parent reads is still the error result (delegationResult) and the loop's own ErrorEvent is the
// only one emitted — this spends no wrap-up Turn, because a faulted delegate has no Turn to
// spend, and emits no marker of its own.
//
// Three gates, each keeping a settled contract:
//
//   - a.isDelegate() — a top-level Run (headless Firing, the TUI) folds nothing, keeping Run's
//     top-level exemption: its caps are 0 and its faults are the human's to read;
//   - ctx.Err() == nil — a cancel still unwinds the whole delegation (subagent.go, D2): nothing
//     is folded and nothing is retained;
//   - a completed Turn — a child that faulted on its FIRST request has no history worth a
//     summary call, so no fold request is made and capFold is set to the unavailable marker
//     saying so, because continuationTask renders the fold under its head unconditionally and a
//     fresh child must never read an empty body there.
//
// The fold runs under the ONE bound Config.StreamIdleTimeout states (0 = none), read off the
// parent ctx for the cancel exit: the summary call is itself a stream that may stall and be
// re-streamed (compactCompleter.Complete), so unbounded it could cost two idle windows before
// the error result lands; bounded it costs at most one, the case the manual states, and a fold
// that exceeds it retains the unavailable marker naming the bound.
func (a *Agent) finishAtFault(ctx context.Context, res domain.StepResult) {
	if !a.isDelegate() || !res.Faulted || ctx.Err() != nil {
		return
	}
	if a.turns.exchangeTurns == 0 {
		a.capFold = fmt.Sprintf(engineFoldUnavailableFormat, zeroTurnFoldCause)
		return
	}
	a.capFold = a.foldForParent(ctx, a.cfg.StreamIdleTimeout)
}

// zeroTurnFoldCause is the cause the unavailable marker names when finishAtFault or finishAtStop
// skipped the fold because the delegate had completed no Turn.
const zeroTurnFoldCause = "the delegate completed no Turn"

// finishAtStop is the STOPPED delegate's counterpart to finishAtFault (ADR 0086 D4), run by the
// spawning parent (foldStoppedChild) once a human's stop (StopChild) or the cancel of the parent's
// whole Turn (ADR 0088 D2) cut the child's Run short: it writes the engine fold of the conversation
// as it stands at the stop into capFold, so the stopped result carries it and the retention a
// continuation reads keeps it. No wrap-up Turn is spent — the human asked for the work to end —
// and the fold runs under bound (0 = none): the caller's choice, since a stop and a cancel are
// held to different ones.
//
// ctx is the fold's own context, armed as the run's stop handle for the fold's duration: a SECOND
// stop cancels it, which skips the fold and leaves the unavailable marker naming that stop
// (secondStopFoldCause). Any other cancel of ctx leaves capFold empty for the caller to name. A
// delegate that completed no Turn is given the zero-Turn marker without a summary call, as
// finishAtFault gives it.
func (a *Agent) finishAtStop(ctx context.Context, bound time.Duration) {
	if a.turns.exchangeTurns == 0 {
		a.capFold = fmt.Sprintf(engineFoldUnavailableFormat, zeroTurnFoldCause)
		return
	}
	a.capFold = a.foldForParent(ctx, bound)
	if a.capFold == "" && errors.Is(context.Cause(ctx), errDelegationStopped) {
		a.capFold = fmt.Sprintf(engineFoldUnavailableFormat, secondStopFoldCause)
	}
}

// secondStopFoldCause is the cause the unavailable marker names when a second stop skipped a
// stopped delegate's fold (finishAtStop).
const secondStopFoldCause = "the user stopped the delegate again before the summary finished"

// foldForParent runs the ENGINE FOLD of a capped or faulted delegate's conversation — the summary
// the parent reads under `[engine summary]` whatever the wrap-up Turn then produces
// (delegationResult), or continues a retained delegate from (continuationTask). It is
// context.Summarize under the delegate-fold brief over the whole conversation as it stands at the
// bound, on the child's own completer (compactCompleter — its model, budget and dialect; the usage
// booked Maintenance and flagged DelegateFold, never a TurnEvent), and it touches NOTHING else: the
// conversation is not replaced, a.compacting is not taken and the fold-fault latch
// (turns.foldFaulted) is never set, because this is not a Compaction — the child's history stands
// exactly as it was for the wrap-up Turn that follows. A cancelled parent ctx skips the call,
// before or during it (finishAtStepCap returns the cancel and nothing surfaces to the parent); any
// other fault becomes the unavailable marker naming its cause, so the parent still reads the
// closing report under a head that says the summary is missing rather than a body missing a part.
//
// bound, when positive, is a deadline of the fold's own, derived from parent: the summary call is
// cut when it is reached and the marker names the bound — the cancel exit reads PARENT, never the
// derived ctx, so a timed-out fold is reported as unavailable and not mistaken for a cancel. Zero
// runs the fold under the parent ctx alone, which is what the cap path asks for: its wrap-up Turn
// follows and the child's own bounds have already been checked.
func (a *Agent) foldForParent(parent context.Context, bound time.Duration) string {
	if parent.Err() != nil {
		return ""
	}
	ctx := parent
	if bound > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(parent, bound)
		defer cancel()
	}
	text, err := apogeectx.Summarize(
		ctx,
		compactCompleter{a: a, delegateFold: true},
		a.conv.Messages(),
		a.conv.PrefixEnd(),
		a.compactTranscriptChars(),
		apogeectx.BriefDelegateFold,
	)
	if err != nil {
		if parent.Err() != nil {
			return ""
		}
		if ctx.Err() != nil {
			return fmt.Sprintf(engineFoldUnavailableFormat, fmt.Sprintf(foldBoundExceededFormat, boundDurationText(bound)))
		}
		return fmt.Sprintf(engineFoldUnavailableFormat, err)
	}
	return text
}

// foldBoundExceededFormat is the cause the unavailable marker names when a bounded fold
// (foldForParent) ran past its bound; %s is the bound as boundDurationText spells it.
const foldBoundExceededFormat = "the summary call exceeded its %s bound"

// AbortExchange discards an interrupted Exchange and returns the Agent to a clean quiescent
// boundary that accepts the next Submit. It rolls the conversation back to the boundary the
// Exchange began at — dropping the un-answered user message and any tool Turns committed so
// far — and clears inExchange. It is a no-op when no Exchange is open.
//
// It is the interactive host's counterpart to the Step-driven resume path. After a cancel,
// Step leaves the Exchange OPEN on purpose so a Step-driven host (the bench) re-Steps to carry
// on — re-attempting a Turn the cancel rolled back, or continuing from one it settled (end()'s
// endCancelled and endSettled rows, turn.go). A host with no resume affordance
// calls one of the two closes instead, so the next /clear or message is accepted rather than
// rejected with ErrInputPending. Abort is the explicit throw-away — /clear, where the human asks
// for the Exchange to be gone; SettleExchange is "the human moved on" — the stop itself, after
// which the work done so far still counts — and keeps the finished Turns. Like Snapshot, both
// are valid only at a quiescent boundary: no worker may be driving the Agent when either is
// called (the host calls them only after the worker has returned its cancellation), preserving
// the single-goroutine contract.
func (a *Agent) AbortExchange() {
	ctx, cancel := hostCloseContext()
	defer cancel()
	a.turns.abort(ctx)
}

// SettleExchange closes an interrupted Exchange keeping the Turns that finished before the stop
// (turnLifecycle.settle). The cancelled Turn itself is already settled or dropped (end()'s
// endSettled row keeps a Turn cancelled on a tool call with a result for every call, its
// endCancelled row drops one cancelled while its reply streamed); what SettleExchange decides is
// the fate of the rest. When the Exchange holds a finished
// Turn, the conversation stays as it stands and the cut is marked on its last tool result as an
// `[engine — cancelled]` note — the model's next request reads that the results above stand and
// the reply was not given — and the note is ephemeral: a saved record and a resumed conversation
// keep the tool results with no marker (ADR 0076 D6). When it holds nothing beyond the opening
// user message (or that plus an interjection with no tool result to carry the note), it falls
// back to AbortExchange's rollback — unless the opening carries a recipe launch's result lines,
// which is then kept with the note on it, so the model reads what the stopped run did. dropped reports which: true when the Exchange was scrapped,
// false when its Turns were kept. It is a no-op returning false when no Exchange is open, and
// like AbortExchange it is valid only at a quiescent boundary.
func (a *Agent) SettleExchange() (dropped bool) {
	ctx, cancel := hostCloseContext()
	defer cancel()
	return a.turns.settle(ctx)
}

// exchangeBoundary returns the conversation index the open Exchange began at — the rollback
// target AbortExchange drops from and the boundary the snapshot round-trips. It is the ONE
// reader seam over the cached a.turns.exchangeStart (ADR 0017 §2's recorded fallback): the boundary
// canNOT be re-derived as "the index of the last user message" (domain.CurrentExchange),
// because a mid-Exchange drop-the-middle rewrite (a lab `HistoryRewriter`) drops the open
// Exchange's opening user message whenever the Exchange already holds enough assistant
// messages for the rewrite to cut back past it — the inserted
// user-role gap note then anchors the derivation, and an abort would wrongly drop the note
// (pinned by TestExchangeStartRepairedAfterMidExchangeTruncation). So the cache stays —
// written at step()'s Exchange opening, re-anchored by the S2 repair after a history rewrite
// (loop.go), and restored by restoreState — and every consumer reads it here, so a future
// swap to the derivation has exactly one seam.
func (a *Agent) exchangeBoundary() int { return a.turns.exchangeStart }

// Mode reports the Agent's current autonomy mode. It reads the live mode under the lock, so a
// concurrent SetMode (Shift+Tab from the UI) is observed safely from the worker goroutine.
func (a *Agent) Mode() domain.Mode {
	a.modeMu.RLock()
	defer a.modeMu.RUnlock()
	return a.mode
}

// SetMode changes the autonomy mode for subsequent tool calls. It is safe to call from another
// goroutine while a Step runs: the tool menu (Plan filter) and the per-call Resolution both
// read the mode through Mode() under the same lock, so the change lands on the next read with no
// registry rebuild. A switch to Auto is safe even where fs-confinement is unavailable — the
// subprocess surface gates through Approval ("confine if you can, gate if you can't", ADR 0012),
// so no eligibility precheck is needed here.
func (a *Agent) SetMode(m domain.Mode) {
	a.modeMu.Lock()
	a.mode = m
	a.modeMu.Unlock()
}

// Vision reports whether the bound server accepts image input (Config.Vision) — what a host asks
// before it attaches an image to the next message, so an attach the engine would refuse is never
// made. The flag moves with a server switch, which runs at a quiescent boundary on the same
// goroutine that asks, and with a Server fallback rehome, which runs mid-Turn on the worker
// goroutine (adr-0028-amend-1102) — so the read takes the rehome's lock (bindMu).
func (a *Agent) Vision() bool {
	a.bindMu.RLock()
	defer a.bindMu.RUnlock()
	return a.cfg.Vision
}

// VisionRefusal is the refusal an image meets on the bound server when it does not accept images
// (visionRefusal) — the wording Submit, Interject and an image @ref give, served so a host that
// refuses an attach before the engine sees it says exactly what the engine would. It reads the
// binding under the rehome's lock for Vision's reason.
func (a *Agent) VisionRefusal() string {
	a.bindMu.RLock()
	defer a.bindMu.RUnlock()
	return a.visionRefusal()
}

// ConfineToWorkspace reports whether Auto's blast radius is currently fenced to the workspace
// (ADR 0012). It reads the live flag under the lock, so a concurrent SetConfineToWorkspace
// (/confine from the UI) is observed safely from the worker goroutine.
func (a *Agent) ConfineToWorkspace() bool {
	a.confineMu.RLock()
	defer a.confineMu.RUnlock()
	return a.confineToWorkspace
}

// SetAllowRules installs the effective Allow rules (ADR 0096 §2, §3) — the set that answers an
// ordinary Approval gate without consulting the Approver, replacing the one Config.AllowRules
// seeded or an earlier call installed; nil installs none. The host hands the RESOLVED set: every
// global rule and every adopted project rule, never a proposed or rejected one.
//
// It is safe to call from another goroutine while a Step runs, and it reaches the WHOLE tree: the
// set lives on the approver seam every agent of the tree shares (allowRuleSet), so the next
// ordinary gate any of them reaches — a sub-agent already mid-flight included — reads the new set.
// An Agent configured with no Approver has no gate for a rule to answer, and the call is a no-op.
func (a *Agent) SetAllowRules(rules []domain.AllowRule) {
	a.bindMu.RLock()
	approver := a.cfg.Approver // read under the rehome's lock: a Step may be rehoming this Agent's Config
	a.bindMu.RUnlock()
	treeAllowRules(approver).store(rules)
}

// allowRuleSet is the agent tree's effective Allow rules, guarded because SetAllowRules may land
// while any agent of the tree reads it at a gate. It hangs off the approver seam (queuedApprover)
// beside the allow-for-session memory and for that memory's reason — it is the one object a parent
// and all its descendants share. Every method is nil-receiver-safe: a rig with no seam answers
// with no rules, which is the conservative direction (a prompt, never an unapproved call).
type allowRuleSet struct {
	mu    sync.RWMutex
	rules []domain.AllowRule
}

// store replaces the set with a copy of rules, so the caller's slice can never move it later.
func (s *allowRuleSet) store(rules []domain.AllowRule) {
	if s == nil {
		return
	}
	held := slices.Clone(rules)
	s.mu.Lock()
	s.rules = held
	s.mu.Unlock()
}

// load returns the set as last stored. The slice is never mutated in place — store swaps it whole
// — so the caller may range over it after the lock is released.
func (s *allowRuleSet) load() []domain.AllowRule {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.rules
}

// treeAllowRules reaches the tree's Allow rules through the Approver an Agent holds, on
// sessionAllows' terms: anything that is not the seam answers nil, which holds no rules.
func treeAllowRules(ap domain.Approver) *allowRuleSet {
	q, ok := ap.(*queuedApprover)
	if !ok || q == nil {
		return nil
	}
	return q.rules
}

// SetConfineToWorkspace changes Auto's blast radius for subsequent tool calls: true (the
// default) fences confinable subprocess writes to the workspace and gates what cannot be
// fenced; false is the user's explicit "I am the sandbox" — Auto then runs every call
// unconfined with the user's full privileges, which is safe ONLY on a disposable machine
// (ADR 0012, as amended 2026-07-21). It is the engine half of /confine off|on; the Agent never
// flips it on its own initiative, and the ladder itself is untouched either way.
//
// It is safe to call from another goroutine (the UI) while a Step runs: the per-call Resolution
// reads the flag through ConfineToWorkspace() under the same lock, so the change lands on the
// NEXT tool call with no rebuild — exactly like SetMode. It changes only THIS Session; nothing
// is written to disk (persisting the host acknowledgement is the host's job, not the engine's).
//
// Sub-agents: a child spawned AFTER a toggle inherits the new value (newChildAgent reads the
// live flag at spawn, as it does for the mode); one already mid-flight keeps the value it was
// spawned with, so the toggle can neither loosen nor tighten a running delegation.
func (a *Agent) SetConfineToWorkspace(confine bool) {
	a.confineMu.Lock()
	a.confineToWorkspace = confine
	a.confineMu.Unlock()
}

// ScratchDir reports the session scratch directory the confinement box currently carries as an
// extra writable root ("" ⇒ none). It reads the live value under the lock, so a concurrent
// SetScratchDir (a session boundary in the host) is observed safely from the worker goroutine.
func (a *Agent) ScratchDir() string {
	a.scratchMu.RLock()
	defer a.scratchMu.RUnlock()
	return a.scratchDir
}

// guardExemptions returns the paths whose spellings the dangerous-action guard must not see
// for THIS agent's calls: today exactly the session's own scratch dir, read live so it follows
// a SetScratchDir move like every other per-call read. The confinement box already declares
// that dir writable (ADR 0056), so the `~/.apogee` forced look (ADR 0049 §4) would answer
// nothing there while prompting on every scratch-routed command. The dir is named as the host
// spells it and, when that differs, with its links resolved, so a `~/.apogee` linked into a
// dotfiles folder keeps its scratch exempt under the target's spelling too — the spelling the
// forced look also matches (security.WithApogeeHomeSpellings). nil when there is no scratch
// dir — the guard as it was. Each agent, root or sub-agent, passes its OWN: the guard itself is
// shared read-only, so the exemption travels as a per-call argument and never as guard state.
func (a *Agent) guardExemptions() []string {
	dir := a.ScratchDir()
	if dir == "" {
		return nil
	}
	if resolved := realpath.ResolveLenient(dir); resolved != dir {
		return []string{dir, resolved}
	}
	return []string{dir}
}

// SetScratchDir moves the session scratch directory for subsequent tool calls — the extra
// writable root ConfinementBox folds into WritablePaths (Config.ScratchDir documents the field).
// The host calls it at a SESSION boundary so the box handed to each call follows the ACTIVE
// session: /clear|/new mints a fresh session id and with it a fresh scratch dir, a resume adopts
// the restored session's. "" removes the root. The engine never mints, creates, or deletes the
// directory — lifecycle is the host's (ADR 0031: wire-silent, and a Driver that never calls this
// simply keeps its construction seed, so there is no new Driver obligation).
//
// It is safe to call from another goroutine while a Step runs: the per-call Resolution reads the
// value through ScratchDir() under the same lock, so the change lands on the NEXT tool call with
// no rebuild — exactly like SetMode and SetConfineToWorkspace. A sub-agent spawned AFTER the move
// inherits the new value (newChildAgent reads the live value at spawn); one already mid-flight
// keeps the dir it was spawned with.
func (a *Agent) SetScratchDir(dir string) {
	a.scratchMu.Lock()
	a.scratchDir = dir
	a.scratchMu.Unlock()
}

// undoCloseTimeout bounds the capture a HOST close of an Exchange takes (AbortExchange,
// SettleExchange) — the one fence left on the closing capture. Those closes run on the host's
// own loop after a cancel (the TUI's Update goroutine), where the Step ctx is already dead and a
// longer wait would freeze the UI, so they run under this bounded background ctx. It is the
// ceiling on the WHOLE close — one capture, one diff and two tree listings — and generous on
// purpose: the alternative to waiting is a workspace whose undo step has no post image. The
// in-Step closes (a final reply, a faulted Turn, a step-capped delegation) carry no such fence:
// they run under the live Step ctx, bounded by the store's own per-call backstop and ended by
// the human's cancel (closeUndoGroup).
const undoCloseTimeout = 2 * time.Minute

// hostCloseContext is the bounded background ctx a host close runs its closing capture under
// (undoCloseTimeout).
func hostCloseContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), undoCloseTimeout)
}

// undoCoverageLead opens the ErrorEvent a closing capture that did not complete is reported
// with (undo.ErrSnapshotIncomplete); the failed step and its cause follow it.
const undoCoverageLead = "undo: this Exchange's workspace snapshot did not complete — " +
	"/undo covers only the edits apogee's file tools made: "

// SetJournal installs the undo journal this Agent records into, together with the NOTE that says
// why it is the journal it is ("git not found", "workspace mismatch", "" when snapshots are in
// force). A Driver opens one per session — snapshot.OpenJournal — and hands it here; an engine
// nobody hands one keeps construction's in-memory funnel journal, which is ADR 0051 exactly and a
// supported configuration rather than a degraded one (ADR 0074 decision 2).
//
// It is valid at a QUIESCENT boundary only, and for the same reason SetScratchDir is not: the
// journal is not a per-call read but the thing an open Exchange's group is accumulating into, so
// swapping it mid-Step would split one instruction's writes across two records. The boundaries
// are the session's own — before the first Submit, and where a Driver re-opens a session
// (ClearContext, RestoreSession) — which is where a Driver mints a new session id and so a new
// store to open. A nil journal is refused rather than installed: an engine that records nothing
// is what construction already provides, and clearing the field would take `/undo` away mid-run.
//
// A delegated child is never given one of its own — it shares the parent's instance
// (newChildAgent), so one instruction's writes stay one undo step however deep the delegation.
func (a *Agent) SetJournal(j *undo.Journal, note string) {
	if j == nil {
		return
	}
	a.journal = j
	a.undoNote = note
}

// UndoNote reports why undo covers what it covers: "" when the session's snapshot store is open
// and `/undo` reaches every workspace write, or the reason it does not — no git, the key off, a
// store imaging a different tree, an index that would not load. It is a phrase for a Driver to
// put in a sentence, never a sentence of its own, and it is what keeps a thinner answer from
// reading as a broken one (ADR 0074 decision 2).
func (a *Agent) UndoNote() string { return a.undoNote }

// UndoPreview describes what the human's next undo would put back: the top un-undone Exchange
// group, classified against the files as they are NOW (restore / delete / skip, with resolved
// paths — the disclosure the human authorises the revert from), together with the journal
// generation [Agent.UndoRevert] must quote back. It reports false when nothing is left to undo,
// which is also what an engine built without a journal answers.
//
// It is the engine half of `/undo` (ADR 0051). Like Snapshot it is valid at a QUIESCENT boundary
// only — between Steps, with no worker driving the loop — because a Step in flight is writing
// into the very group this describes; the Driver's idle-only command gate is the enforcement.
// It changes nothing on disk and does not move the journal, so previewing twice is free.
func (a *Agent) UndoPreview() (undo.Step, bool) {
	if a.journal == nil {
		return undo.Step{}, false
	}
	return a.journal.Preview()
}

// UndoRevert executes the top un-undone Exchange group — the one [Agent.UndoPreview] just
// described — and reports what it restored, removed, and skipped. generation is the stamp that
// preview carried: it refuses with [undo.ErrStaleGeneration], touching nothing, when the journal
// has moved since (ADR 0051, ratified call 7), so a human always confirms the step they were
// shown rather than whatever the journal happens to hold by the time they answer. A journal with
// nothing left to undo answers [undo.ErrNothingToUndo].
//
// The generation check lives in the journal, in the same hold that pops the group, so nothing
// can move the journal between the compare and the revert — the shape [Agent.RedoRevert] shares.
// It carries UndoPreview's boundary rule for the same reason. Paths whose current content no
// longer matches what the agent wrote are SKIPPED with a reason rather than overwritten — the
// human's own edit outranks the undo — and the group is popped either way, so a repeated undo
// walks further back instead of retrying a skip.
func (a *Agent) UndoRevert(generation uint64) (undo.Report, error) {
	if a.journal == nil {
		return undo.Report{}, undo.ErrNothingToUndo
	}
	return a.journal.Revert(generation)
}

// WroteFiles lists the files this engine's writes have touched, whole run: every path the undo
// journal recorded across all Exchanges, in the order each was first written and with no path
// repeated. An engine built without a journal, and one that wrote nothing, both answer empty.
//
// It is the account of what a Firing CHANGED — what an unattended Driver shows a human who was
// not there to watch (headless, the daemon). Deliberately a report and not a handle: paths only,
// no generation and no [undo.Change], so it cannot be reverted from, and it reads no file and
// hashes nothing, unlike [Agent.UndoPreview]. That also frees it of UndoPreview's boundary rule:
// the journal is concurrency-safe, so this is a valid read at any time — though a read taken
// mid-Step sees only the writes already recorded.
func (a *Agent) WroteFiles() []string {
	if a.journal == nil {
		return nil
	}
	return a.journal.Wrote()
}

// RedoPreview describes what the human's next redo would re-apply: the exchange the last
// `/undo` took away, classified against the files as they are NOW and inverted — it puts back
// what the agent wrote where the undo restored the pre-image, and removes what the agent had
// created. It reports false when there is nothing to redo, which is also what an engine built
// without a journal, and one whose last write cleared the stack, both answer.
//
// It is [Agent.UndoPreview]'s mirror in every respect, boundary rule included: a Step in flight
// is writing into the very journal this reads, and the Driver's idle-only command gate is the
// enforcement (ADR 0074 decision 6, which puts `/redo` under `/undo`'s own protocol).
func (a *Agent) RedoPreview() (undo.Step, bool) {
	if a.journal == nil {
		return undo.Step{}, false
	}
	return a.journal.RedoPreview()
}

// RedoRevert re-applies the exchange [Agent.RedoPreview] just described and reports what it put
// back, removed and skipped. generation is the stamp that preview carried, and a journal that has
// moved since refuses with [undo.ErrStaleGeneration] having touched nothing, so a human always
// confirms the step they were shown. An empty redo stack answers [undo.ErrNothingToRedo].
//
// It is [Agent.UndoRevert]'s mirror: the generation check lives in the journal, under its lock,
// quiescent boundary only, a path the human has edited since is SKIPPED with its reason rather
// than overwritten, and the group moves either way.
func (a *Agent) RedoRevert(generation uint64) (undo.Report, error) {
	if a.journal == nil {
		return undo.Report{}, undo.ErrNothingToRedo
	}
	return a.journal.Redo(generation)
}

// closeUndoGroup takes the closing image of the Exchange that is ending — the post half of ADR
// 0074's capture pair — and is what turnLifecycle.closeExchange fires through its
// exchangeObserver seam (Agent.exchangeClosed, construct.go). It runs on every row that ENDS an
// Exchange (a final reply, a faulted Turn, a step-capped delegation, the host's AbortExchange)
// and on no row that leaves one open: a cancelled Turn — rolled back for a re-attempt or settled
// with its results kept — leaves its Exchange open, so the group stays open for the next Turn's
// writes until the host's close (SettleExchange, AbortExchange) ends it. An Exchange that reached no write-capable
// call opened no group, and its close leaves the previous Exchange's group untouched — the
// journal decides that (undo.Journal.Close), so this call need not.
//
// Depth 0 only, exactly as loop.go's BeginGroup is: a delegated child shares the parent's journal,
// and its Exchange ends inside the parent's, so closing there would cut one instruction's writes
// into two undo steps.
//
// ctx is the one closeExchange was handed. On the in-Step rows it is the live Step ctx, with no
// outer fence: a slow box's capture runs as long as the snapshot store's own backstop allows
// (internal/snapshot's workTreeBackstop), and the human's cancel ends it. The host's closes,
// run after a cancel has already ended the Step ctx, hand a bounded background one instead
// (hostCloseContext), because the image has to be taken anyway or the step the human is about
// to be offered has no post half. A capture that fails is reported as an ErrorEvent from "undo"
// and NEVER fails the Exchange — the group falls back to what the write funnel recorded, which
// is the coverage ADR 0051 shipped (undoCloseText words it).
//
// The paths the closing capture left out for their size, newly this session, are named as the
// snapshot event's skipped phase with no call id (emitSnapshotSkipped) — on the error path too,
// since Close returns them whenever its capture succeeded, even when a later step of the close
// failed, and no later call names them again.
func (a *Agent) closeUndoGroup(ctx context.Context) {
	if a.journal == nil || a.isDelegate() {
		return
	}
	skipped, err := a.journal.Close(ctx)
	a.emitSnapshotSkipped(a.turns.index, "", skipped)
	if err != nil {
		a.cfg.Events.Emit(domain.ErrorEvent{
			EventBase: a.base(a.turns.index),
			Source:    "undo",
			Err:       undoCloseText(err),
		})
	}
}

// undoCloseText words a failed journal Close for its ErrorEvent. A snapshot that did not complete
// (undo.SnapshotError) says what the human loses — /undo reaches only the funnel's edits — and
// keeps the failed step and its cause; any other failure, a save of the journal index among them,
// keeps the journal's own text. Close joins a snapshot failure and a save failure when both
// happen, so each joined part is worded on its own line.
func undoCloseText(err error) string {
	parts := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		parts = joined.Unwrap()
	}
	lines := make([]string, len(parts))
	for i, part := range parts {
		lines[i] = part.Error()
		var snap *undo.SnapshotError
		if errors.As(part, &snap) {
			lines[i] = undoCoverageLead + snap.Err.Error()
		}
	}
	return strings.Join(lines, "\n")
}

// SetReactions installs one live Generation — the Floor enable set, Bypass, the sync lane and the
// observe lane — for the rest of the session. It is the ONE swap seam for all of them (ADR 0076
// A8), and the only one: a caller moving a single field reads Generation, edits its copy and hands
// the whole value back, so nothing downstream can observe a state that is half one generation and
// half the next.
//
// gen.Observe is VALIDATED here but never armed. The observe lane belongs to the Runner the Driver
// built (Config.ObserveRunner), and this call is what swaps it: the engine half is installed first,
// then the observe list is handed to the Runner's Replace — the two applies ORDERED, so the Runner
// never fires a new list while the engine still runs the old Floor. The Runner is reached only when
// the observe list actually MOVED against the one it was last handed (seeded from Config.Observe):
// a Replace drains the Runner's previous generation and forgets the firings it was still
// correlating, which is a real cost for a Floor-, Bypass- or sync-only edit that never touched the
// lane. The list is recorded as handed only once Replace has COMMITTED, so a refused Replace (an
// unresolvable `workspace:`) is returned with the engine half already installed — the session
// keeps firing exactly what it was firing, and a later identical swap still tries. A nil Runner
// skips the Replace and records the lane as handed. A bad observe lane is refused before either
// half moves, exactly as a bad sync lane is, installing nothing.
//
// gen.Sync is the user's advise and gate list, and it is TAKEN — this is the seam that arms the
// sync lane live. An entry scoped to another workspace is dropped on the way in (scopeSync), so
// Generation reports the lane as it is armed here, which may be shorter than the one handed over. It is stored beside Floor and Bypass under the same lock, so a reader never sees
// one entry's gate armed against another generation's Bypass, and it REPLACES the previous list
// wholesale: a caller dropping a reaction hands back a Generation without it. The armed leg of a
// cascade is then the construction-time list (Config.Reactions — the bench and embedder route)
// followed by this one, in that order (armedLadder, reactions.go). A Sync id that collides with a
// construction-time id is NOT rejected: the two routes never co-exist in a Driver apogee ships —
// cmd/apogee arms the user's file through here and never sets Config.Reactions — so the collision
// this would guard against cannot be configured, and refusing a swap at fire time has nowhere to
// report the refusal to.
//
// The Generation is VALIDATED here, once, by validateGeneration — both lanes — and a refusal
// installs nothing: the previous generation stays exactly as it was, every field of it. This is
// the arming step for the live route, the counterpart of what armReactions is for
// Config.Reactions. A sync ENTRY's own rules (Reaction.Validate) are the caller's, answered where
// the entry was built: the config layer's mapping for a `reactions:` file, the Firing's or
// embedder's own check for a list composed in Go. The error wraps domain.ErrInvalidReaction and
// names the entry, which is the sentence a settings row shows the human.
//
// The builtin ladder is REBUILT from gen.Floor and gen.ContextFillNotice, because a Floor guard
// whose boolean is off — or the fill notice while its switch is off — is absent from the ladder
// rather than self-skipping at fire time (the enable set, ADR 0076 A8): the firing sequence is
// identical either way, a disabled guard having booked nothing before. It is rebuilt only when
// one of the two actually MOVED — a Bypass-only swap leaves the slice exactly as it was, so a
// ladder installed in place of the seven guards survives one. The step-budget notice has no
// switch here: it is structural (stepnotice.go).
//
// Bypass takes effect at the next fire, as it always has: the gate is consulted per armed
// Reaction per Moment (bypassSkips), so a Turn already mid-flight starts honouring the new value
// at its next Moment. The structural machinery (Budget, Compaction, the guardrails) is
// unaffected either way — Bypass has never governed it.
//
// It is safe to call from another goroutine (the settings surface) while a Step runs, like
// SetMode; concurrent calls are serialized whole (swapMu). A sub-agent spawned AFTER the swap
// inherits the new generation (newChildAgent reads it at spawn); one already mid-flight keeps what
// it was spawned with.
func (a *Agent) SetReactions(gen domain.Generation) error {
	a.swapMu.Lock()
	defer a.swapMu.Unlock()
	if err := validateGeneration(gen); err != nil {
		return err
	}
	a.bindMu.RLock()
	workspace := a.cfg.WorkspaceDir // under the rehome's lock: this runs while a Step may be rehoming the Config
	a.bindMu.RUnlock()
	scoped, err := scopeSync(gen.Sync, workspace)
	if err != nil {
		return err
	}
	gen.Sync = scoped
	a.installGeneration(gen)
	if err := a.swapObserve(gen.Observe); err != nil {
		return err
	}
	a.fireNewlyArmed()
	return nil
}

// fireNewlyArmed is SetReactions' last act: while the current boundary's pre-first-prompt window is
// open, it runs the session-started entries the committed lanes hold that have not yet run at this
// boundary — and only those, with the boundary's own start. An advise entry starts in the
// background and joins the boundary's runs, so the session's first opening fences its answer; an
// observe entry fires through the Runner's narrowed door (ObserveRunner.SessionStartedFor), when
// the Agent holds a Runner. Whatever armed them — a repo entry adopted, or a global one added,
// before the first prompt — they join the session they were armed in. The window's fired-id set is
// what keeps it to once: an unchanged generation, or an entry removed and added back, names no id
// that has not run. It reads the armed entries here, under genMu, and hands them to the briefing
// (sessionBriefing.liveArmed), which never takes genMu. It is enqueue-only, as every boundary's
// announcement is: neither lane waits on a handler here.
func (a *Agent) fireNewlyArmed() {
	a.briefing.liveArmed(a.sessionStartedArmed())
}

// sessionStartedArmed reads what a boundary or a live swap hands the briefing: the armed advise
// entries on session-started that Bypass leaves on (sessionAdviseSpecs), the session-started ids of
// the observe list the Runner holds, and the Runner itself.
func (a *Agent) sessionStartedArmed() sessionArmed {
	advise := a.sessionAdviseSpecs(domain.MomentSessionStarted)
	a.genMu.RLock()
	observe := sessionStartedIDs(a.gen.Observe)
	a.genMu.RUnlock()
	a.bindMu.RLock()
	runner := a.cfg.ObserveRunner // under the rehome's lock, for SetReactions' reason
	a.bindMu.RUnlock()
	return sessionArmed{advise: advise, observe: observe, runner: runner}
}

// swapObserve is SetReactions' Runner half: it hands list to the observe Runner when it differs
// from the list the Runner was last handed, and records it as handed only once Replace commits. The
// comparison reaches every field the Runner builds a worker out of — the id, the Moments, the
// workspace filter, the timeout, and the handler's argv or URL and headers — in one reach: the
// handler is an interface over values carrying maps, which no comparison operator reaches. A nil
// Runner has nothing to swap, so the lane is recorded as handed.
func (a *Agent) swapObserve(list []domain.Reaction) error {
	a.bindMu.RLock()
	runner := a.cfg.ObserveRunner // under the rehome's lock, for SetReactions' reason
	a.bindMu.RUnlock()
	if runner != nil {
		a.genMu.RLock()
		moved := !reflect.DeepEqual(a.gen.Observe, list)
		a.genMu.RUnlock()
		if !moved {
			return nil
		}
		if err := runner.Replace(list); err != nil {
			return err
		}
	}
	a.genMu.Lock()
	defer a.genMu.Unlock()
	a.gen.Observe = slices.Clone(list)
	return nil
}

// validateGeneration is the arming step's ONE validation of a whole Generation, lane by lane:
//   - Generation.Validate answers the lane rules — an observe entry is class observe, a sync entry
//     user origin and of class advise or gate, no id twice WITHIN a lane (the same id in both lanes
//     is one configured entry that armed two classes, and stays legal);
//   - reactions.ValidateAll answers each OBSERVE entry's own rules — a known notice event on every
//     Moment (a sync seam Moment is not one), a positive timeout, a runnable handler — which only
//     the Runner's package knows; its refusal is wrapped in domain.ErrInvalidReaction when it does
//     not already carry it, keeping the sentence that names the entry;
//   - refuseReservedIDs answers the one rule only the engine can — a SYNC entry may not take the
//     name of a Floor guard or an engine notice (reservedIDs), switched on or off.
//
// It lives here rather than on domain.Generation because domain cannot import internal/reactions
// and reservedIDs is this package's own.
func validateGeneration(gen domain.Generation) error {
	if err := gen.Validate(); err != nil {
		return err
	}
	if err := reactions.ValidateAll(gen.Observe); err != nil {
		if errors.Is(err, domain.ErrInvalidReaction) {
			return err
		}
		return fmt.Errorf("%w: %w", domain.ErrInvalidReaction, err)
	}
	return refuseReservedIDs(gen.Sync)
}

// scopeSync reduces a sync lane to the entries active in workspaceDir — the Agent's workspace
// (scope.ActiveAt): an entry whose `workspace:` names another root is not armed here at all, exactly
// as the Runner never starts a worker for an observe entry scoped elsewhere. Scoping at the swap
// rather than per fire keeps the path resolution off the loop, and it means Generation, and every
// child that inherits the lane from it, carries only what is live here.
func scopeSync(list []domain.Reaction, workspaceDir string) ([]domain.Reaction, error) {
	if len(list) == 0 {
		return list, nil
	}
	root, err := scope.Resolve(workspaceDir)
	if err != nil {
		return nil, err
	}
	return scope.ActiveAt(list, root)
}

// installGeneration is SetReactions' engine half — the swap itself, under the generation lock,
// with the ladder rebuilt when an enable-set input moved. The ship-off keys are no enable-set input:
// what reads them reads the live Generation when it runs (stableSystem), so they are copied and
// nothing is rebuilt for them. It leaves the observe lane to
// swapObserve, which records it only once the Runner has taken it. It takes the Generation as ALREADY
// validated: SetReactions is the only production caller and validates first; a test that pins a
// dispatcher guarantee against a shape the arming step refuses (an engine-origin Go handler on the
// live lane, advise_test.go) arms through here directly, so the guarantee is pinned independently
// of the refusal rather than by weakening it.
func (a *Agent) installGeneration(gen domain.Generation) {
	a.genMu.Lock()
	defer a.genMu.Unlock()
	if gen.Floor != a.gen.Floor || gen.ContextFillNotice != a.gen.ContextFillNotice {
		a.builtins = a.buildBuiltins(gen.Floor, gen.ContextFillNotice)
	}
	a.gen.Floor, a.gen.Bypass, a.gen.Sync = gen.Floor, gen.Bypass, gen.Sync
	a.gen.ContextFillNotice = gen.ContextFillNotice
	a.gen.StableSystemMessage = gen.StableSystemMessage
	a.gen.GitToolsNeedRepo = gen.GitToolsNeedRepo
	a.gen.EmptyRetryLadder = gen.EmptyRetryLadder
	a.gen.FirstWriteNudge = gen.FirstWriteNudge
	a.gen.ReasoningOffAfterStall = gen.ReasoningOffAfterStall
	a.gen.ReasoningOffUntilExchangeEnd = gen.ReasoningOffUntilExchangeEnd
}

// Generation reports the live Generation this Agent is running — the Floor enable set, Bypass,
// the notice switch, the six ship-off keys and the sync lane as SetReactions last installed them,
// and the observe lane as the Runner was last handed it, seeded at construction from cfg.Floor,
// cfg.Bypass, cfg.ContextFillNotice, the six ship-off keys' cfg fields, cfg.Observe and the
// construction seed's cfg.Sync, scoped to the workspace
// (Config.Reactions is the OTHER route and is not folded in here).
//
// It is the read half of the read-edit-hand-back idiom SetReactions documents, so a caller moving
// one field carries both lanes through untouched — the observe lane included, which is what keeps
// such an edit off the Runner.
func (a *Agent) Generation() domain.Generation {
	a.genMu.RLock()
	defer a.genMu.RUnlock()
	return a.gen
}

// decideGitTools takes the session's `git-tools-need-repo` decision (gitToolsLatch) when the
// Bypass-resolved accessor is on and nothing is latched yet: one work-tree probe of the workspace
// through a.gitHost, latched for the session. It runs on the goroutine driving the Agent, before a
// request is armed (step) and ahead of ContextCost's render, never from toolMenu, requestRoom or
// ContextEstimate, which a Driver reads on its own goroutine. A delegate decides nothing: it shares
// its root's latch, so a child takes its parent's decision and spawns no git. With the accessor off
// it latches nothing, so a key switched on mid-session decides before the next request.
func (a *Agent) decideGitTools(ctx context.Context) {
	if a.isDelegate() || !a.Generation().GitToolsNeedRepoOn() {
		return
	}
	a.gitTools.decide(ctx, a.gitHost, a.cfg.WorkspaceDir)
}

// omitsGitTools reports whether toolMenu leaves the git family out: the accessor is on now and the
// session decided "no repository". It only reads the latch — an undecided session offers the tools
// — so it never waits on the probe; with the key (or Bypass) moved off the tools are offered again.
func (a *Agent) omitsGitTools() bool {
	return a.Generation().GitToolsNeedRepoOn() && a.gitTools.omitted()
}

// stableSystem reports the live `stable-system-message` accessor under the lock
// (Generation.StableSystemMessageOn: the key, and Bypass off). Every request reads it as it places
// its request-scoped corrections (injectCorrection), so a SetReactions that moves the key or Bypass
// reaches the next request.
func (a *Agent) stableSystem() bool {
	a.genMu.RLock()
	defer a.genMu.RUnlock()
	return a.gen.StableSystemMessageOn()
}

// emptyRetryLadder reports the live `empty-retry-ladder` accessor under the lock
// (Generation.EmptyRetryLadderOn: the key, and Bypass off). The empty-response recovery reads it
// when a later retry fires, so a SetReactions that moves the key or Bypass reaches the next retry
// without the ladder being rebuilt.
func (a *Agent) emptyRetryLadder() bool {
	a.genMu.RLock()
	defer a.genMu.RUnlock()
	return a.gen.EmptyRetryLadderOn()
}

// firstWriteNudge reports the live `first-write-nudge` accessor under the lock
// (Generation.FirstWriteNudgeOn: the key, and Bypass off), so a SetReactions that moves the key or
// Bypass reaches the next request.
func (a *Agent) firstWriteNudge() bool {
	a.genMu.RLock()
	defer a.genMu.RUnlock()
	return a.gen.FirstWriteNudgeOn()
}

// reasoningOffAfterStall reports the live `reasoning-off-after-stall` accessor under the lock
// (Generation.ReasoningOffAfterStallOn: the key, and Bypass off), so a SetReactions that moves the
// key or Bypass reaches the next request.
func (a *Agent) reasoningOffAfterStall() bool {
	a.genMu.RLock()
	defer a.genMu.RUnlock()
	return a.gen.ReasoningOffAfterStallOn()
}

// reasoningOffUntilExchangeEnd reports the live `reasoning-off-until-exchange-end` accessor under the
// lock (Generation.ReasoningOffUntilExchangeEndOn: that key and `reasoning-off-after-stall`, and
// Bypass off). It is read as a file-changing call commits (step), so a SetReactions that switches the
// key off lets the next write end a stall already held.
func (a *Agent) reasoningOffUntilExchangeEnd() bool {
	a.genMu.RLock()
	defer a.genMu.RUnlock()
	return a.gen.ReasoningOffUntilExchangeEndOn()
}

// bypassEnabled reports the live Bypass flag under the lock, so the worker goroutine's per-hook
// read is race-free against a concurrent SetReactions. It is the ONE read seam for the flag:
// cfg.Bypass is only the construction seed.
func (a *Agent) bypassEnabled() bool {
	a.genMu.RLock()
	defer a.genMu.RUnlock()
	return a.gen.Bypass
}

// SetCompactionEnabled switches the automatic, budget-driven Compaction trigger (the `auto-compact`
// key) on or off for the rest of the session. It takes effect at the next Exchange boundary: the
// gate is consulted per fold decision (shouldAutoCompact) and by the overflow rescue
// (emergencyFold), so switching it off stops the next automatic fold and switching it on arms it
// again with no rebuild. The on-demand /compact is unaffected — it has never consulted this gate.
//
// It is safe to call from another goroutine (the settings surface) while a Step runs, like SetMode.
// A sub-agent spawned AFTER the switch inherits the new value at spawn.
func (a *Agent) SetCompactionEnabled(enabled bool) {
	a.compactionMu.Lock()
	a.compaction = enabled
	a.compactionMu.Unlock()
}

// compactionEnabled reports the live auto-Compaction gate under the lock, so the fold decision is
// race-free against a concurrent SetCompactionEnabled. cfg.Context.CompactionEnabled is only the
// construction seed.
func (a *Agent) compactionEnabled() bool {
	a.compactionMu.RLock()
	defer a.compactionMu.RUnlock()
	return a.compaction
}

// SetPruneToolResults switches stale-tool-result Pruning (the `prune-tool-results` key) on or off
// for the rest of the session, mirroring SetCompactionEnabled. It takes effect at the next Turn
// boundary — the gate is consulted once per autoPrune — so switching it off stops the next prune
// and switching it on arms it again with no rebuild. Already-written stubs are not restored:
// pruning is a committed rewrite of history, so the switch governs future passes only.
//
// It is safe to call from another goroutine (the settings surface) while a Step runs, like SetMode.
// A sub-agent spawned AFTER the switch inherits the new value at spawn.
func (a *Agent) SetPruneToolResults(enabled bool) {
	a.pruneMu.Lock()
	a.prune = enabled
	a.pruneMu.Unlock()
}

// pruneEnabled reports the live Pruning gate under the lock, so the Turn-boundary decision is
// race-free against a concurrent SetPruneToolResults. cfg.Context.PruneToolResults is only the
// construction seed.
func (a *Agent) pruneEnabled() bool {
	a.pruneMu.RLock()
	defer a.pruneMu.RUnlock()
	return a.prune
}

// setName replaces this Agent's display identity. It exists for ONE writer: the out-of-band namer
// a delegation the model left unnamed is given (ADR 0068), which runs on a goroutine of its own
// while this Agent is already dispatching. The name it writes is display identity like the one the
// spawning call could have supplied — never privilege, never routing, never a key anything is
// looked up by (ADR 0005) — so nothing downstream has to be re-derived when it changes.
func (a *Agent) setName(name string) {
	a.nameMu.Lock()
	a.name = name
	a.nameMu.Unlock()
}

// displayName reports this Agent's display identity under the lock — the ONE read seam for the
// field, so a prompt built mid-run is race-free against a rename landing beside it. Empty is the
// honest "this delegation has no name", and every caller reads that as "fall back to the task".
func (a *Agent) displayName() string {
	a.nameMu.RLock()
	defer a.nameMu.RUnlock()
	return a.name
}

// isDelegate answers whether this Agent is a DELEGATED one — a child spawned by a sub_agent call
// and constructed from a delegation value (newChildAgent) — as opposed to the top-level Agent the
// host drives. It is the ONE child-ness predicate: every "is this a child?" gate in the engine
// reads it, so the fact has a single spelling and a single source, the nesting depth ADR 0013
// stamps on every Event (depth stays a numeric field for base and WithSubAgentDepth). The
// spawning call id and the task are consequences of being a delegate, never tests for it; the
// delegate caps (delegateLimits) are BOUNDS a delegate may or may not carry, so they
// gate their own enforcement and nothing else.
func (a *Agent) isDelegate() bool {
	return a.depth > 0
}

// SetContextFiles replaces the workspace context-file names folded into the standing system
// content. enable false — or an empty list, the second spelling of "off" — installs no names at
// all, exactly as the composition root's resolution collapses the two spellings into one value.
//
// It deliberately does NOT re-read the workspace: the cache moves only at a session boundary
// (construction, ClearContext, RestoreSession — reloadContextFiles), so this session keeps seeding
// byte-identical content and the server's prefix KV cache survives it. The new names are picked up
// by the NEXT /clear or restored session, which is the boundary the host tells the user about.
//
// It is safe to call from another goroutine (the settings surface) while a Step runs, like SetMode:
// the names are copied in and the slice is never mutated in place, so the reload reads a stable
// list. A name that escapes the workspace is refused by the read fence (readContextFile) and
// reported as unreadable, never folded in — the construction-time name gate is the host's to apply
// before calling this.
func (a *Agent) SetContextFiles(enable bool, names []string) {
	var live []string
	if enable && len(names) > 0 {
		live = slices.Clone(names)
	}
	a.contextFilesMu.Lock()
	a.contextFileNames = live
	a.contextFilesMu.Unlock()
}

// SetParallelAgents moves the Parallel agents cap — the width of a depth-0 sub-agent fan-out (ADR
// 0039) — for the rest of the session, or until the session moves to another server. Anything < 2
// means serial, which is the floor this loop has always run at, so a host that resolves nothing
// leaves the engine exactly where it was.
//
// It is the cap the SESSION server advertises, which is the width of every fan-out that actually
// runs there: while a Delegation target is latched the children run somewhere else and the width
// comes from that server instead (ADR 0045 §5, delegationCap). Hosts push both regardless — the
// two monitors observe two servers — and the one that governs is decided per dispatch.
//
// It is the SERVER's number rather than the session's: the host resolves it from the bound entry's
// `parallel-agents:` pin, else that server's advertised slot count, and re-states it whenever the
// session moves or a heartbeat observes a different one. That is why it belongs to the anytime-safe
// class alongside SetMode: the beat that observes a restarted server lands on its own goroutine,
// and the cap is read once per dispatch rather than held across one, so a change lands on the next
// fan-out and never mid-flight.
func (a *Agent) SetParallelAgents(width int) {
	a.parallelAgentsMu.Lock()
	a.parallelAgents = width
	a.parallelAgentsMu.Unlock()
}

// contextFileList reports the live context-file names under the lock. The returned slice is never
// mutated in place — SetContextFiles installs a fresh one — so the caller may read it after the
// lock is dropped. cfg.ContextFiles is only the construction seed.
func (a *Agent) contextFileList() []string {
	a.contextFilesMu.RLock()
	defer a.contextFilesMu.RUnlock()
	return a.contextFileNames
}

// SetEffortOverride states this SESSION's Thinking effort — the level layered ABOVE the bound
// model's profile (`model-profiles:` → `thinking.effort:`), and the engine half of /effort. The
// eight levels (domain.EffortOff … domain.EffortMax) each stand until another call moves them;
// the ZERO value clears the override and hands the resolution back to the profile. Nothing is
// persisted: an override is what a user asked for NOW, so the next session starts from the
// profile again (ADR 0050).
//
// It is configuration rather than a Reaction, so it holds under Bypass — Bypass turns the advise
// and shape Reactions off, while how hard the model thinks is a dial ON the request, the same class
// as the reply ceiling (ADR 0046). And it is an engine door rather than TUI-local state so that any
// Driver reaches it — a bench sweeping the levels, a daemon taking it off an API (ADR 0031).
//
// It is safe to call from another goroutine while a Step runs, like SetMode: the wire projection
// reads it once per request under the same lock, so a change lands on the NEXT request and never
// mid-flight. It is PRIMARY-loop state: a delegated child is a separate Agent built from the
// parent's Config, which carries no override, so a sub-agent thinks at ITS OWN profile's effort
// and the session override never leaks into a delegation.
func (a *Agent) SetEffortOverride(e domain.ThinkingEffort) {
	a.effortMu.Lock()
	a.effortOverride = e
	a.effortMu.Unlock()
}

// ThinkingEffort reports the two layers behind the effort a request carries: this session's
// override (SetEffortOverride) and the bound model profile's own setting, each "" when unset. A
// Driver showing the resolution — bare /effort — needs BOTH, because a level means something
// different when the user asked for it than when the profile did; the EFFECTIVE value is the
// override when non-empty, else the profile's, the one order the projection resolves in.
//
// The profile half moves through the idle-only doors (SetProfile, Rebind) the host itself drives
// and through one that is not: a Server fallback rehome binds the fallback's profile mid-Turn on the
// worker goroutine (adr-0028-amend-1102). So it is read under the rehome's lock (bindMu).
func (a *Agent) ThinkingEffort() (override, profile domain.ThinkingEffort) {
	a.bindMu.RLock()
	profile = a.cfg.Profile.Thinking.Effort
	a.bindMu.RUnlock()
	return a.effortOverrideValue(), profile
}

// effortOverrideValue reports the live session override under the lock, so the per-request read is
// race-free against a concurrent SetEffortOverride. It is the ONE read seam for the field — there
// is no cfg counterpart to seed it from.
func (a *Agent) effortOverrideValue() domain.ThinkingEffort {
	a.effortMu.RLock()
	defer a.effortMu.RUnlock()
	return a.effortOverride
}

// ----------------------------------------------------------------------------
// Sessions (ADR 0001 — snapshot/resume is the user feature; the bench composes fork)
// ----------------------------------------------------------------------------

// Snapshot captures the Agent's conversation state at the current quiescent
// boundary as a copyable, serializable value (ADR 0001/0007). It is valid only at a
// boundary (between Steps). Apogee exposes snapshot/resume and, through CutSnapshot, a
// cut of the snapshot at an earlier Exchange; the bench composes forking by deep-copying
// a Session and the sandbox directory.
//
// Domain owns the Session envelope and its version; the engine owns the opaque State
// payload, so Snapshot serializes the engine's loop state (conversation + turnIndex +
// inExchange + pending input — internal/agent/state.go) into it (ADR 0010).
func (a *Agent) Snapshot() (domain.Session, error) {
	state, err := a.encodeState()
	if err != nil {
		return domain.Session{}, err
	}
	return domain.Session{Version: domain.SessionVersion, State: state}, nil
}

// CutSnapshot captures the Agent's conversation state like Snapshot and cuts its last
// dropExchanges Exchanges off (CutSession) — the value a session fork at an earlier prompt
// starts from. Like Snapshot it is valid only at a boundary; the live Agent is untouched.
func (a *Agent) CutSnapshot(dropExchanges int) (domain.Session, error) {
	snap, err := a.Snapshot()
	if err != nil {
		return domain.Session{}, err
	}
	return CutSession(snap, dropExchanges)
}

// ----------------------------------------------------------------------------
// Context controls (/clear, /compact — the chat mini-language seams)
// ----------------------------------------------------------------------------

// ClearContext drops the model-facing conversation history while preserving the rest of
// the loop state — the Turn counter keeps advancing, allow-for-session approvals and the
// autonomy mode survive, and the visible TUI transcript (a separate structure the host
// owns) is untouched. It is the engine half of the /clear command: the model forgets
// prior turns; the human keeps their scrollback. Valid only at a quiescent boundary;
// calling it mid-Exchange is refused (ErrInputPending) so a half-streamed Turn is never
// orphaned. The Agent stays snapshot-safe after it returns.
//
// It is also a session boundary, so the workspace context files are re-read here: the new
// session speaks from whatever the repo's AGENTS.md says NOW, and a successful clear announces the
// session-started notice with start "clear" to the observe Runner (announceSessionStart) as its
// last act. A refused call changes nothing and announces nothing.
//
// It is a boundary for the Consoles too, and every Console is closed here (ADR 0059 §1). A Console
// is a live process the model steers by id, and the ids live in the history this call drops —
// leaving four shells running that nothing in the new session can name is exactly the
// forgotten-process leak the cap exists to prevent.
//
// The undo journal is neither closed nor swapped HERE, and that is not the same as surviving: a
// /clear mints a new session id, and the Driver that owns identity re-opens the journal under the
// new id's own store around this call (ADR 0074 decision 10 — one journal.json holds one session's
// Exchanges). What `/undo` reaches after a /clear is therefore the new session's store, and the
// writes of the conversation just forgotten stay reachable through the session they belong to.
//
// The task list is emptied here for the same reason (ADR 0072): it is the checklist for the work
// the conversation just forgotten was doing, so carrying it into the new session would leave the
// model reading a plan for a job it can no longer see. The list is the model's to write, and a
// new session starts with a blank one.
//
// The retained delegations are dropped whole here too (ADR 0086 D3): a `continue` names work the
// forgotten conversation delegated, and the new session never delegated it.
//
// The background workflows are session-owned live state as well, and are stopped here with their
// finished items kept and their held finish notes dropped (ADR 0089 D5, background.go): each is
// cancelled before the call returns — never waited for, so a run whose last event is blocked on the
// calling Driver cannot hang it — and its folder reaches Stopped once its Runner settles; no note
// it leaves is held — with two
// exceptions. When the Driver called KeepWorkflows just before (the human's "keep them" answer to
// `/clear`), this clear leaves the running set and its held notes untouched, so they run on and
// their notes reach the new conversation; the mark is consumed even by a refused clear. And when no
// workflow is live — the clear no one was asked about — it stops nothing and drops no held note:
// the finish notes of workflows that already ended reach the new conversation.
//
// The cumulative usage tally is zeroed here too, exactly as RestoreSession zeroes it: the tally is
// PER CONTEXT — the sums and the call count belong to the conversation this call drops — so the
// first UsageEvent of the new session counts one call, not the forgotten session's calls plus one.
// An embedder keeping its own accounting reads the cumulative fields as "since this context was
// opened"; a Driver that wants the closed conversation's totals takes them from its last event
// before the clear (the TUI's saveAtIdle captures its record before this call).
//
// The automatic-fold latches are cleared here too, through the reset a restore makes
// (turnLifecycle.resetFoldLatches): a fold that faulted against, or could not shrink, the history
// this call drops says nothing about the new conversation, so a stood-down Agent folds afresh.
func (a *Agent) ClearContext() error {
	keep := a.background.takeKeep()
	a.forkNext.Store(false) // a clear is never a fork, so a mark it meets is dropped (MarkFork)
	if a.turns.inExchange {
		return domain.ErrInputPending
	}
	if !keep {
		a.endSessionWorkflows()
	}
	a.consoles.CloseAll()
	_ = a.tasks.Replace(nil) // clearing cannot break a cap, so the validated error is not one
	a.retained.clear()       // a continuation belongs to the session this call drops (ADR 0086 D3)
	a.usage = usageTally{}   // the sums belong to the conversation that just left
	a.reloadContextFiles()
	a.conv = *domain.NewConversation(nil)
	a.rearmFillNotice()        // the climb the ladder tracked is gone with the conversation
	a.turns.resetFoldLatches() // so is the history a faulted or saturated fold judged
	a.wroteFile = false        // the cleared conversation holds no write, so the first-write note returns
	a.gitTools.clear()         // the next session decides its git tools afresh (decideGitTools)
	a.announceSessionStart(domain.SessionStartClear)
	return nil
}

// RestoreSession swaps a prior Session snapshot into this LIVE Agent, replacing its conversation
// and loop counters (turn index, in-Exchange flag, Exchange boundary, pending input) without a
// rebuild — so the resolved tools, Reactions, and MCP wiring stand. It is the in-TUI resume
// primitive: the live-restore counterpart to construction-time Resume, letting the host switch
// sessions without relaunching (ADR 0001's snapshot/resume feature, live variant).
//
// Like ClearContext it is valid only at a quiescent boundary with no worker driving the Agent
// (the TUI calls it at idle); calling it mid-Exchange is refused (ErrInputPending) so a
// half-streamed Turn is never orphaned. A snapshot newer than this build understands is refused
// (ErrSessionVersion) and a malformed payload returns a decode error; in EITHER failure the live
// conversation is left untouched — restoreSnapshot decodes into a temporary and swaps only on
// full success. It does NOT touch the allow-for-session approval cache, the autonomy mode, or the
// confinement flag: those are live host state re-confirmed per ADR 0008, not part of the Session.
//
// It DOES reset two things the outgoing conversation owned, exactly as ClearContext does at the
// /new boundary: every Console is closed (ADR 0059 §1 — a Console is live host state the model
// steers by id, and the ids live in the history the swap drops, so leaving the shells running
// would be the same unnameable-process leak the cap exists to prevent), and the cumulative usage
// tally is zeroed (the sums belong to the conversation that just left; a Driver restoring a
// record seeds its own accounting from that record's stored totals). Both sit AFTER the swap:
// a REFUSED restore leaves the Consoles running and the tally standing.
//
// A successful restore starts a new session, so the workspace context files are re-read: the
// resolved-live posture of ADR 0023 §6 — the standing content is not serialized, so a resumed
// session speaks from the CURRENT files, not the ones its snapshot was taken under. A REFUSED
// restore (mid-Exchange, or a corrupt/future-version snapshot) leaves the cache untouched
// along with the conversation.
//
// The outgoing session's background workflows are stopped too: cancelled after the swap and before
// the call returns, never waited for, and Stopped once each one's Runner settles (their finished
// items kept in the outgoing session's folders, their held notes dropped and none they leave held),
// and the incoming snapshot's set and held notes are only loaded: the Driver starts and adopts them
// with ResumeWorkflows once it has moved the scratch directory to the incoming session. A REFUSED
// restore leaves them running. A restore the Driver called KeepWorkflows just before — a `/sessions`
// switch or a `/fork` the human answered "keep them" — stops nothing: the running set and its held
// notes carry over into the incoming session. The mark is consumed even by a refused restore.
//
// A successful restore is a session boundary, and its last act announces the session-started
// notice to the observe Runner (announceSessionStart) — with start "fork" when the Driver called
// MarkFork just before, "resume" otherwise; a refused one announces nothing. Like the KeepWorkflows
// mark, the fork mark is consumed even by a refused restore.
func (a *Agent) RestoreSession(snap domain.Session) error {
	keep := a.background.takeKeep()
	start := domain.SessionStartResume
	if a.forkNext.Swap(false) {
		start = domain.SessionStartFork
	}
	if a.turns.inExchange {
		return domain.ErrInputPending
	}
	if err := a.restoreSnapshot(snap); err != nil {
		return err
	}
	if !keep {
		a.stopAllBackground()
	}
	a.consoles.CloseAll()
	a.usage = usageTally{}
	a.reloadContextFiles()
	a.gitTools.clear() // the incoming session decides its git tools afresh (decideGitTools)
	a.announceSessionStart(start)
	return nil
}

// MarkFork makes the next session boundary — the next ClearContext or RestoreSession, and only that
// one — a fork: the restore of a child cut off the live session (`/fork`) announces its
// session-started notice with start "fork" rather than "resume". The Driver calls it just before
// that RestoreSession, which keeps its signature; a ClearContext that meets the mark drops it. The
// mark is consumed by the boundary whether or not it succeeds, so a refused fork restore leaves a
// later `/sessions` resume a plain "resume". It only sets a flag — it never waits, emits or reports,
// so it is safe on the Bubble Tea Update goroutine. A delegate starts no session; it is a no-op
// there. Call it at an idle boundary, from the goroutine that calls the boundary.
func (a *Agent) MarkFork() {
	if a.isDelegate() {
		return
	}
	a.forkNext.Store(true)
}

// sessionStartedIDs returns the ids of the entries in list that subscribe to the session-started
// notice, in list order.
func sessionStartedIDs(list []domain.Reaction) []string {
	var ids []string
	for _, r := range list {
		if slices.Contains(r.On, domain.MomentSessionStarted) {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// InExchange reports whether a multi-Turn Exchange is currently open (mid-flight). It is a
// boundary-only read: the host calls it after a RestoreSession (or at startup after Resume) to
// detect a Session snapshotted mid-task, so it can drive the step-only continue path rather than
// waiting on a Submit the open Exchange would reject. It reads a.turns.inExchange directly and,
// like Snapshot, is meant for use only at a quiescent boundary with no worker driving the Agent.
func (a *Agent) InExchange() bool { return a.turns.inExchange }

// LastFault reports the text of the most recent loop-level fault this Agent surfaced as an
// ErrorEvent — the very sentence the human already read (emitLoopFault) — and "" when no
// loop-level fault has been surfaced at all. A fault ends the Exchange, so after Run returns
// with domain.StepResult.Faulted set this is the reason that Turn was ABANDONED; an Exchange
// abandoned with no ErrorEvent behind it (a recovered hook panic) leaves it empty, and a caller
// must render whatever it says without one rather than assert a cause.
//
// It exists so a Driver learns the reason as DATA rather than by tapping the event stream (ADR
// 0031): internal/run copies it onto run.Result so an unattended caller — `apogee headless`, the
// daemon — can say WHY its answer is not an answer. Like InExchange it is a boundary-only read,
// meant for use after Run has returned with no worker driving the Agent.
func (a *Agent) LastFault() string { return a.turns.fault() }

// Compact (the /compact command's engine half) lives in compact.go alongside its provider
// adapter and the generative reducer it drives (internal/context.Compact).

// runIDMinter mints the run ids of one Agent tree's delegations: `<prefix>.<n>`, where prefix is
// drawn once per root Agent and n is a 1-based counter the whole tree shares. The counter makes the
// ids distinct within the tree whatever call ids the model or server chose — the collision the
// spawning call id cannot rule out — and the random prefix keeps two engines' ids apart (a bench
// driving several roots, a resumed session beside the recording it resumed). Safe for concurrent
// use: a pooled fan-out's children mint their own delegations' ids at the same time.
type runIDMinter struct {
	prefix string
	next   atomic.Uint64
}

// runIDPrefixBytes is how many random bytes a root Agent's run-id prefix is drawn from: four, so
// the prefix is eight hex characters.
const runIDPrefixBytes = 4

// newRunIDMinter returns a minter whose ids all start with prefix. A test injects a fixed prefix
// here; a root Agent takes randomRunIDPrefix's.
func newRunIDMinter(prefix string) *runIDMinter {
	return &runIDMinter{prefix: prefix}
}

// mint returns the next run id. A nil minter mints "", the "no run id" a reader falls back from —
// the honest answer for an Agent built without a tree to draw from.
func (m *runIDMinter) mint() string {
	if m == nil {
		return ""
	}
	return m.prefix + "." + strconv.FormatUint(m.next.Add(1), 10)
}

// randomRunIDPrefix draws a root Agent's run-id prefix from crypto/rand. crypto/rand.Read does not
// fail on a supported platform; should it ever, the prefix falls back to the clock's nanoseconds,
// which still separates two roots in practice, rather than refusing to build the Agent.
func randomRunIDPrefix() string {
	var b [runIDPrefixBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%08x", uint32(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}
