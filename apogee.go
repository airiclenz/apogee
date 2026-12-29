// Package apogee is the public, embeddable surface of the Apogee coding agent.
//
// Apogee is a terminal coding agent for small local LLMs that owns the full
// agentic loop — build request, call the Upstream, parse the response, dispatch
// tools, fire Reactions — and ships as both a product (the cmd/apogee TUI/CLI)
// and this reusable library. The TUI, the `apogee headless` CLI, and the
// external bench (apogee-sim) are all consumers of this one package over the same
// engine. Everything not in this package (and its sibling public subpackages) is
// internal and carries no stability promise.
//
// Layout (ADR 0010): this package is a THIN FACADE. The public types, interfaces,
// enums, and sentinel errors live in internal/domain (the ubiquitous language as
// Go); the engine lives in internal/agent; the provider seam lives in
// internal/provider. The root re-exports the public surface as type aliases,
// re-exported consts/errors, and forwarding constructors, and holds no engine logic.
// The invariant "internal/* never imports root" makes the dependency graph flow
// strictly downward toward internal/domain. example_test.go is a compile-time
// completeness guard: it names the full public surface so a forgotten alias fails the
// build.
//
// Background Workflows (ADR 0089 D1): an embedder whose engine composes its own tool set
// (Config.Tools nil, Config.WorkspaceDir set) opts into fan_out's `background` field and the
// workflow control tool by setting Config.OffersBackground. Only a Driver that keeps a
// conversation going while a workflow runs should set it; it defaults to false, and both tools
// stay default-off until Config.EnabledTools (or the profile's roster) lifts them.
//
// It is grounded in:
//
//	ADR 0001  embeddable, steppable, no ambient state; snapshot/resume + hygiene
//	          (forking is the bench's, composed from these primitives — not exposed)
//	ADR 0002  Tools are an open extension point (its Mechanism-catalogue half: ADR 0076)
//	ADR 0076  one Reaction core over Moments, an origin × class matrix (supersedes 0003)
//	ADR 0012  Auto mode requires Confinement, reported as a capability matrix (supersedes 0004)
//	ADR 0005  sub-agent privileges are always ≤ the parent's
//	ADR 0006  Bypass mode — the honest floor beneath the Reaction surface
//	ADR 0007  Step / Turn / quiescent boundary; cancellation; recover-at-boundary
//	ADR 0008  Tools are stateless across Turns; external effects are non-forkable
//	ADR 0010  package layout: a domain core, an engine, and this thin root facade
//
// Stability: v0.x, no stability promise while pre-production. go.mod retracts
// the burned v1.x versions an accidental early series left behind (v1.1.0,
// v1.7.0, v1.8.0, and v1.8.1, the placeholder): no release reuses them, and
// every other v1.x number, v1.0.0 included, stays releasable; see ADR 0107.
// Events and Moments are additively extensible — a new variant is a
// minor bump (so consumers must treat the Event set and enums as open).
package apogee

import (
	"io"

	"github.com/airiclenz/apogee/internal/agent"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/eventjson"
	"github.com/airiclenz/apogee/internal/profiles"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/undo"
	"github.com/airiclenz/apogee/internal/workflow"
)

// ----------------------------------------------------------------------------
// Engine handle (internal/agent) — re-exported as an alias; methods are the surface
// ----------------------------------------------------------------------------

// Agent is a single embeddable Apogee agent instance — the engine handle. Its
// methods (Submit / Step / Run / Interject / Mode / Snapshot / Close) are the public
// stepping surface; construct one with New or Resume. Interject commits a user message
// into the OPEN Exchange and is valid only between Steps of the goroutine driving it
// (ADR 0025). When a background workflow ends, its one-line finish note is held for the
// Driver (ADR 0089 D3): TakeWorkflowNotes hands it over between Steps of a running Exchange
// for Interject to commit, Wake opens an Exchange on it while the agent is idle, and
// otherwise the next opening message carries it. See internal/agent for the contract.
type Agent = agent.Agent

// New constructs an Agent from cfg, validating the Auto/Confinement gate (ADR 0012)
// and the armed Reaction set (ADR 0076) before returning a ready-to-Step Agent. opts carry the
// construction seed's handles (WithUndoJournal, WithDelegationSeat, WithDelegationTarget), which the
// Agent applies, after cfg.Sync, before it announces the session; a seed whose lanes SetReactions
// would refuse fails with a *SeedRefusedError.
//
// The Agent it returns records undo in memory, for this process only (ADR 0051), unless the seed
// carries a journal. A Driver that wants `/undo` to survive a relaunch — and to cover subprocess
// and MCP writes — opens the session's snapshot store and seeds the journal with WithUndoJournal,
// or injects it with Agent.SetJournal before the first Submit (ADR 0074); an engine nobody hands
// one keeps the in-memory journal, which is a supported configuration rather than a degraded one.
func New(cfg Config, opts ...Option) (*Agent, error) { return agent.New(cfg, opts...) }

// Resume reconstructs an Agent from a prior Session snapshot; cfg re-supplies the
// live delegates and state roots, snap supplies the serializable conversation state. It takes the
// same Options as New and applies the same construction seed in the same order.
//
// The undo journal is NOT part of the snapshot — it is host state keyed by session id, outside
// the session record (ADR 0022 §8) — so a resumed Agent starts on the same in-memory journal New
// gives, and a Driver re-opens the resumed session's store and seeds it (WithUndoJournal) or
// injects it with Agent.SetJournal exactly as it does at a fresh start (ADR 0074).
func Resume(cfg Config, snap Session, opts ...Option) (*Agent, error) {
	return agent.Resume(cfg, snap, opts...)
}

// Option configures New or Resume beyond what Config states — the construction seed's handles
// below. See internal/agent for the contract.
type Option = agent.Option

// SeedRefusedError is New's and Resume's refusal of a construction seed whose reaction lanes
// SetReactions would refuse: its sentence is SetReactions' own, and it unwraps to that error, so a
// Driver tells it from every other construction failure with errors.As.
type SeedRefusedError = agent.SeedRefusedError

// ValidateSeed is the engine's own check of a construction seed's reaction lanes — gen validated as
// SetReactions validates it, then its sync lane scoped to workspaceDir. It returns nil, or the
// *SeedRefusedError New and Resume return for the same seed, so a Driver can check a seed before it
// hands the lanes to anything else. See internal/agent for the contract.
func ValidateSeed(gen Generation, workspaceDir string) error {
	return agent.ValidateSeed(gen, workspaceDir)
}

// WithUndoJournal seeds the session's undo journal and the note that says why it is the journal it
// is (Agent.SetJournal). A nil journal seeds nothing.
func WithUndoJournal(j *undo.Journal, note string) Option { return agent.WithUndoJournal(j, note) }

// WithDelegationSeat seeds the Sub-agent server facts the orientation block renders
// (Agent.SetDelegationSeat). nil seeds none.
func WithDelegationSeat(seat *DelegationSeat) Option { return agent.WithDelegationSeat(seat) }

// WithDelegationTarget seeds the resolved Delegation target (Agent.SetDelegationTarget), applied
// after the seat so a usable target's far width is the one the model is told. nil seeds none.
func WithDelegationTarget(target *DelegationTarget) Option {
	return agent.WithDelegationTarget(target)
}

// WithFallbackResolver hands the Agent the resolver it consults before it abandons a Turn for a
// fault that is the upstream's own (UpstreamFault.FallbackEligible). nil — the default — consults
// none, and the Turn is abandoned as it always was. See internal/agent for the contract.
func WithFallbackResolver(r FallbackResolver) Option { return agent.WithFallbackResolver(r) }

// FallbackResolver is the Driver-side seam that decides, for one seat, whether a failed upstream
// recovered, which fallback the seat moves to, or that there is none. It announces nothing: the
// engine emits one UpstreamSwitchedEvent per seat move whatever resolver it is handed, claiming a
// Sub-agents seat's move once per (resolver, FallbackAnswer.Server) — on the resolver itself when
// its dynamic value is comparable, else on each moving Agent's own holder, so a func adapter is
// accepted and never panics. See internal/agent for the contract.
type FallbackResolver = agent.FallbackResolver

// FallbackLandingJoiner is the optional half of a FallbackResolver that joins a run still in flight
// without ever starting one: on the Sub-agents seat the engine joins through it, after every routed
// caller was cancelled during the wait, to re-latch the tree from where the run lands. A resolver
// without it gets no post-cancel re-latch. See internal/agent for the contract.
type FallbackLandingJoiner = agent.FallbackLandingJoiner

// FallbackListNamer is the optional half of a FallbackResolver that says whether the seat's bound
// server entry names a non-empty `fallback:` list: when it does, a server still loading its model
// is not waited out, and the resolver's `fallback-after:` grace governs. A resolver without it is
// read as naming one. See internal/agent for the contract.
type FallbackListNamer = agent.FallbackListNamer

// FallbackReport is what the engine tells a FallbackResolver about the fault it would abandon a
// Turn for.
type FallbackReport = agent.FallbackReport

// FallbackAnswer is a FallbackResolver's answer: its verdict and, for a switch, the fallback.
type FallbackAnswer = agent.FallbackAnswer

// FallbackVerdict is the kind of a FallbackAnswer.
type FallbackVerdict = agent.FallbackVerdict

const (
	FallbackNone      = agent.FallbackNone
	FallbackRecovered = agent.FallbackRecovered
	FallbackSwitch    = agent.FallbackSwitch
)

// UpstreamFault is the class of one upstream fault — where it came from and, for a status or an
// in-band error, the code and slug it carried — with the FallbackEligible predicate a resolver is
// only ever consulted under.
type UpstreamFault = provider.UpstreamFault

// FaultClass names where an UpstreamFault came from.
type FaultClass = provider.FaultClass

const (
	FaultNone      = provider.FaultNone
	FaultTransport = provider.FaultTransport
	FaultTimeout   = provider.FaultTimeout
	FaultStatus    = provider.FaultStatus
	FaultCut       = provider.FaultCut
	FaultInBand    = provider.FaultInBand
	FaultLocal     = provider.FaultLocal
	FaultCancelled = provider.FaultCancelled
)

// RebindSpec carries the per-model bindings Agent.Rebind swaps in when the Upstream starts
// serving a different model — the wire model id, its system-prompt template, its context
// window and its Model profile (ADR 0044). The host computes it whole and applies it at a
// quiescent boundary. See internal/agent for the contract.
type RebindSpec = agent.RebindSpec

// UpstreamSpec carries the new Upstream target Agent.SwitchUpstream moves a session to — the
// endpoint and its bearer token. The switch leaves the session with no model bound; the new
// server's first observed model binds through Rebind, so there is one binding path either way.
// See internal/agent for the contract.
type UpstreamSpec = agent.UpstreamSpec

// DelegationTarget carries the Sub-agent server every delegation routes to — its endpoint, key,
// model, context window, Parallel-agents cap, resolved Model profile, the effort dialect it reads
// a thinking-effort intent in, and the Bypass posture its delegations run with
// (ADR 0045). The host resolves it whole from its own discovery
// and latches it with Agent.SetDelegationTarget, which is never idle-gated; nil clears it and
// delegations fall back to this session's own Upstream. See internal/agent for the contract.
type DelegationTarget = agent.DelegationTarget

// DelegationSeat carries what the model is TOLD about the Sub-agent server when it is offered the
// `run_on` choice — the `servers:` entry's name, its free-text `description:` and its `model:` pin
// (ADR 0069). The host resolves it whole from the flagged entry and installs it with
// Agent.SetDelegationSeat, which is never idle-gated; nil clears it and the orientation block names
// only the session seat. It is deliberately not the DelegationTarget above: that is a dial fact a
// heartbeat re-states per beat, this is display prose that moves only where the human moves the key.
// See internal/agent for the contract.
type DelegationSeat = agent.DelegationSeat

// SeatFallbackNote is the one line a delegation's result carries when its call asked for the
// Sub-agent server and no usable target was latched, so the work ran on the session server instead
// (ADR 0069 decision 9). It is appended to the result BODY, never prefixed. Re-exported so a Driver
// can assert the sentence its model reads without re-typing it. See internal/agent for the contract.
const SeatFallbackNote = agent.SeatFallbackNote

// DelegateReportBlock is the engine-owned standing block every DELEGATED agent carries on its
// standing system message — a child is told that the agent waiting on it receives only its final
// reply, and is asked to report what it found, changed and left unfinished by path:line. It has no
// config key and no Reaction gate: it is on under Bypass, at every depth above 0, routed and
// unrouted alike. Re-exported so a Driver can assert the text its model reads without re-typing
// it. See internal/agent for the contract.
const DelegateReportBlock = agent.DelegateReportBlock

// TaskListFence is the literal opening of the task list block's header line — the engine-owned
// standing block that renders the model's own checklist, written only through the task_list tool
// (ADR 0072). It is what a Driver's own tests find that block on the wire by, and what the engine
// fences a workspace context file against so no repo file can forge a checklist of its own.
// Re-exported so those tests need not retype a string that would then drift. See internal/agent
// for the contract.
const TaskListFence = agent.TaskListFence

// ----------------------------------------------------------------------------
// Construction & autonomy (internal/domain)
// ----------------------------------------------------------------------------

// Config is the full construction surface (Upstream target, autonomy, delegates,
// registries, injected state roots). See domain.Config for the field contract.
type Config = domain.Config

// Dial is the Upstream's dial facts (endpoint, API key, wire, request-extra passthrough, API
// prefix), embedded in Config: a literal spells them apogee.Config{Dial: apogee.Dial{…}}. See
// domain.Dial for the field contract.
type Dial = domain.Dial

// ReadMounts are the read-only trees (extra disk roots, the session's scratch dir, virtual
// mounts) the built-in read tools may reach beside the workspace — Config.ReadMounts. See
// domain.ReadMounts for the contract the three share.
type ReadMounts = domain.ReadMounts

// SecretEnv is the credential scrub as a live, widen-only list — Config.SecretEnv, which outranks
// Config.SecretEnvVars and is read at every call. See domain.SecretEnv.
type SecretEnv = domain.SecretEnv

// NewSecretEnv is a SecretEnv seeded with names.
func NewSecretEnv(names []string) *SecretEnv { return domain.NewSecretEnv(names) }

// SecretValues is the late-bound feed through which host-assembled tools read the engine's secret
// value set — Config.SecretValues, which the Agent built from that Config binds to its own live set.
// See domain.SecretValues.
type SecretValues = domain.SecretValues

// NewSecretValues is an unbound SecretValues feed: it answers no values until an Agent binds it.
// A host seeds a fresh one per Agent, before it builds that Agent's tools.
func NewSecretValues() *SecretValues { return domain.NewSecretValues() }

// ContextConfig governs the structural context reducers (Budget, Compaction).
type ContextConfig = domain.ContextConfig

// DelegationConfig bounds what a sub-agent run may spend (Config.Delegation).
type DelegationConfig = domain.DelegationConfig

// WorkflowConfig carries the second chances an engine-run Workflow gives an item and whether a
// background workflow's end wakes the agent (Config.Workflow). Its zero value is the documented
// defaults: one retry, two continuations, the wake on.
type WorkflowConfig = domain.WorkflowConfig

// FloorConfig switches individual Floor guards off (Config.Floor, ADR 0071). Every field is a
// Disable… bool, so the zero value keeps the whole floor on and an embedder that never names this
// type still gets it.
type FloorConfig = domain.FloorConfig

// DangerousRule is one rule of the dangerous-action guard (Config.DangerousRules, ADR 0012): nil
// there is the shipped ruleset, a non-nil empty slice no rules at all. See domain.DangerousRule.
type DangerousRule = domain.DangerousRule

// DangerousTier is a DangerousRule's severity: DangerousTierAsk forces approval even in Auto,
// DangerousTierRefuse refuses the call in every mode.
type DangerousTier = domain.DangerousTier

const (
	DangerousTierAsk    = domain.DangerousTierAsk
	DangerousTierRefuse = domain.DangerousTierRefuse
)

// AllowRule is one effective Allow rule (Config.AllowRules, ADR 0096): a `terminal` word prefix or
// an MCP server alias that answers an ordinary Approval gate without asking. See domain.AllowRule.
type AllowRule = domain.AllowRule

// AllowRuleKind is the tool family an AllowRule answers for.
type AllowRuleKind = domain.AllowRuleKind

// AllowRuleLayer is where an AllowRule came from: the global config, the Project config or apogee
// itself (a built-in rule).
type AllowRuleLayer = domain.AllowRuleLayer

// Proposal is one granting entry of a Project config the user rules on — an Allow rule, a repo MCP
// server or a repo reaction — with what its adoption pane shows (ADR 0104). See domain.Proposal.
type Proposal = domain.Proposal

// ProposalKind is the Adoption kind of a Proposal.
type ProposalKind = domain.ProposalKind

// ProposalField is one pinned field of a structured Proposal, as the adoption pane draws it.
type ProposalField = domain.ProposalField

// ProposalFieldShape is how a ProposalField's value is spelled: a scalar, a list, a map or a group
// of fields of its own.
type ProposalFieldShape = domain.ProposalFieldShape

const (
	ProposalMCPServer = domain.ProposalMCPServer
	ProposalReaction  = domain.ProposalReaction
)

const (
	ProposalScalar = domain.ProposalScalar
	ProposalList   = domain.ProposalList
	ProposalMap    = domain.ProposalMap
	ProposalGroup  = domain.ProposalGroup
)

const (
	AllowRuleTerminal  = domain.AllowRuleTerminal
	AllowRuleMCPServer = domain.AllowRuleMCPServer
	AllowRuleGlobal    = domain.AllowRuleGlobal
	AllowRuleProject   = domain.AllowRuleProject
	AllowRuleBuiltIn   = domain.AllowRuleBuiltIn
)

// ContextFilesReport is what a session's workspace context files (Config.ContextFiles)
// contributed and what the standing system content costs against its Budget share — the
// read-only view Agent.ContextFilesReport returns for the host's session notice.
type ContextFilesReport = domain.ContextFilesReport

// ContextFileNote is one file's line of that report: the configured name plus either the
// size loaded or the reason a present file could not be read.
type ContextFileNote = domain.ContextFileNote

// ContextCost is what apogee itself puts in front of the model at Turn 1 — the standing system
// content piece by piece and the tool surface, with bytes and a token estimate per row and in
// total — the read-only report Agent.ContextCost returns for a Driver to surface (ADR 0079).
type ContextCost = domain.ContextCost

// ContextCostRow is one piece of that report: its name, the bytes apogee sends for it and the
// token estimate those bytes come to.
type ContextCostRow = domain.ContextCostRow

// ModelProfile describes how apogee EQUIPS and speaks to the configured model — three orthogonal
// axes: its tool-call format, its inline thinking-channel style, and its tool roster (ADR 0057);
// the host sets it via Config.Profile (a zero profile is native tool calls, no inline thinking,
// no roster deltas).
type ModelProfile = domain.ModelProfile

// DefaultSystemPrompt returns the system-prompt TEMPLATE the product runs on when nothing is
// configured (ADR 0064) — the text cmd/apogee resolves for Config.SystemPrompt on a stock
// install. It is exported so a Driver that cannot import internal/* (the bench, ADR 0031) can
// dial the product's own agent rather than a promptless approximation of it: what it hands the
// engine is then byte-for-byte what the TUI hands it. Like every configured prompt it is a
// template whose placeholders are substituted per request; see Config.SystemPrompt.
func DefaultSystemPrompt() string { return config.DefaultSystemPrompt() }

// FloorGuardKeys lists the seven Floor guards' keys in the order the engine fires them — the key
// column of the engine's guard table, which is also the id each guard's firing is reported under
// and the config key that switches it off (ADR 0071). It is exported so the composition root can
// pin its own key list to the engine's without importing internal/agent.
func FloorGuardKeys() []string { return agent.FloorGuardKeys() }

// ShippedProfile resolves model against the SHIPPED shape table alone — the built-in tier of the
// per-model resolution (ADR 0044), matched case-insensitively on a substring of the model name —
// and reports whether any entry matched. A model the table does not know answers the zero
// profile and false, which is the pass-through the product gives it too. It is the Driver-side
// counterpart of the product's own resolution, which stays in cmd/apogee with the user's
// `model-profiles:` tier layered above this one (ADR 0044 §8): a bench sets Config.Profile from
// this call so the model it drives is read in the shape the TUI would read it in.
func ShippedProfile(model string) (ModelProfile, bool) {
	decision := profiles.Resolve(model, nil, profiles.Shipped())
	return decision.Profile, decision.Source == profiles.SourceShipped
}

// ToolCallFormat selects how a model emits tool calls (native / markdown-fenced / custom-regex).
type ToolCallFormat = domain.ToolCallFormat

const (
	FormatNative         = domain.FormatNative
	FormatMarkdownFenced = domain.FormatMarkdownFenced
	FormatCustomRegex    = domain.FormatCustomRegex
)

// ThinkingProfile selects a model's inline thinking-channel style (none / delimited / harmony).
type ThinkingProfile = domain.ThinkingProfile

// ThinkingStyle names a model's inline reasoning-channel format.
type ThinkingStyle = domain.ThinkingStyle

const (
	ThinkingNone      = domain.ThinkingNone
	ThinkingDelimited = domain.ThinkingDelimited
	ThinkingHarmony   = domain.ThinkingHarmony
)

// ThinkingEffort names how hard a model is asked to think — the seven-name union real servers
// report (off / minimal / low / medium / high / xhigh / max, plus none for off's OpenRouter
// spelling); the zero value is the ABSENCE of the setting, which leaves the model's own template
// default alone.
type ThinkingEffort = domain.ThinkingEffort

const (
	EffortOff     = domain.EffortOff
	EffortNone    = domain.EffortNone
	EffortMinimal = domain.EffortMinimal
	EffortLow     = domain.EffortLow
	EffortMedium  = domain.EffortMedium
	EffortHigh    = domain.EffortHigh
	EffortXHigh   = domain.EffortXHigh
	EffortMax     = domain.EffortMax
)

// Mode is the autonomy level governing whether tool calls need human approval.
type Mode = domain.Mode

const (
	ModePlan       = domain.ModePlan
	ModeAskBefore  = domain.ModeAskBefore
	ModeAllowEdits = domain.ModeAllowEdits
	ModeAuto       = domain.ModeAuto
)

// ----------------------------------------------------------------------------
// Stepping & Turns (internal/domain)
// ----------------------------------------------------------------------------

// UserInput is one user message into an Exchange (text plus optional file refs).
type UserInput = domain.UserInput

// StepResult reports the outcome of one Step at the quiescent boundary.
type StepResult = domain.StepResult

// StepStatus is the disposition of a completed Step (open set).
type StepStatus = domain.StepStatus

const (
	StatusTurnComplete     = domain.StatusTurnComplete
	StatusExchangeComplete = domain.StatusExchangeComplete
	StatusCancelled        = domain.StatusCancelled
)

// ----------------------------------------------------------------------------
// Events (internal/domain)
// ----------------------------------------------------------------------------

// EventSink receives typed Events as the loop produces them, including inside a Step.
type EventSink = domain.EventSink

// SerializeEvents wraps sink in the engine's serializing seam — the one New installs on
// Config.Events — unless it already is one, so wrapping twice answers the same sink. A Driver's
// composition root that emits an Event for a fact it owns (MCPServerEvent) wraps its sink with it
// once, puts the result on Config.Events, and emits through that handle: its Events then share the
// engine's mutex, and New re-uses the seam rather than stacking another.
func SerializeEvents(sink EventSink) EventSink { return agent.SerializeEvents(sink) }

// Event is the sealed sum type of everything the loop reports. The seal (an
// unexported method) lives in internal/domain and is intentionally not re-exported,
// so external code switches on the variants but cannot add new ones.
type Event = domain.Event

// The Event variants. The set is additively extensible (a new variant is a minor bump).
type (
	TokenEvent             = domain.TokenEvent
	ReasoningEvent         = domain.ReasoningEvent
	StreamResetEvent       = domain.StreamResetEvent
	MessageEvent           = domain.MessageEvent
	ToolCallEvent          = domain.ToolCallEvent
	ToolResultEvent        = domain.ToolResultEvent
	ApprovalEvent          = domain.ApprovalEvent
	TurnEvent              = domain.TurnEvent
	SubAgentPhaseEvent     = domain.SubAgentPhaseEvent
	SubAgentGroupEvent     = domain.SubAgentGroupEvent
	SubAgentNamedEvent     = domain.SubAgentNamedEvent
	ChildInterjectionEvent = domain.ChildInterjectionEvent
	ReactionFiredEvent     = domain.ReactionFiredEvent
	SeamClosedEvent        = domain.SeamClosedEvent
	ErrorEvent             = domain.ErrorEvent
	PruneEvent             = domain.PruneEvent
	RefClippedEvent        = domain.RefClippedEvent
	MalformedChunksEvent   = domain.MalformedChunksEvent
	UsageEvent             = domain.UsageEvent
	ContextEstimateEvent   = domain.ContextEstimateEvent
	TaskListEvent          = domain.TaskListEvent
	ContextCostEvent       = domain.ContextCostEvent
	AuditEvent             = domain.AuditEvent
	WireEvent              = domain.WireEvent
	UpstreamAttemptEvent   = domain.UpstreamAttemptEvent
	WorkflowPhaseEvent     = domain.WorkflowPhaseEvent
	UpstreamSwitchedEvent  = domain.UpstreamSwitchedEvent
	UpstreamLoadingEvent   = domain.UpstreamLoadingEvent
	MCPServerEvent         = domain.MCPServerEvent
	QuestionEvent          = domain.QuestionEvent
	SnapshotEvent          = domain.SnapshotEvent
	ReasoningCutEvent      = domain.ReasoningCutEvent
)

// TaskItem is one row of a TaskListEvent's list.
type TaskItem = domain.TaskItem

// UpstreamSeat is the seat an UpstreamSwitchedEvent moved.
type UpstreamSeat = domain.UpstreamSeat

// The two seats a fallback switch can move.
const (
	UpstreamSeatSession   = domain.UpstreamSeatSession
	UpstreamSeatSubAgents = domain.UpstreamSeatSubAgents
)

// MCPServerPhase is the phase an MCPServerEvent reports. The engine never emits that Event: the
// composition root that owns the MCP dials does, through the engine's serialised sink.
type MCPServerPhase = domain.MCPServerPhase

// The four phases of an MCP server's connection life.
const (
	MCPServerDialling     = domain.MCPServerDialling
	MCPServerConnected    = domain.MCPServerConnected
	MCPServerFailed       = domain.MCPServerFailed
	MCPServerDisconnected = domain.MCPServerDisconnected
)

// MCPDisconnectReason is why an MCPServerEvent's disconnected phase ended a live session.
type MCPDisconnectReason = domain.MCPDisconnectReason

// The reasons a live MCP session ends: closed on purpose (removed, denied), or lost on its own.
const (
	MCPDisconnectRemoved = domain.MCPDisconnectRemoved
	MCPDisconnectDenied  = domain.MCPDisconnectDenied
	MCPDisconnectLost    = domain.MCPDisconnectLost
)

// SnapshotPhase is the phase a SnapshotEvent reports.
type SnapshotPhase = domain.SnapshotPhase

// The three phases of an undo snapshot capture a SnapshotEvent reports.
const (
	SnapshotCapturing = domain.SnapshotCapturing
	SnapshotCaptured  = domain.SnapshotCaptured
	SnapshotSkipped   = domain.SnapshotSkipped
)

// SubAgentPhase is the phase a SubAgentPhaseEvent reports.
type SubAgentPhase = domain.SubAgentPhase

// The two phases a delegation is reported at.
const (
	SubAgentStarted  = domain.SubAgentStarted
	SubAgentFinished = domain.SubAgentFinished
)

// UndeliveredReason is why a ChildInterjectionEvent's message did not land.
type UndeliveredReason = domain.UndeliveredReason

// The reasons a message addressed to a running sub-agent did not land.
const (
	UndeliveredCompleted = domain.UndeliveredCompleted
	UndeliveredCapped    = domain.UndeliveredCapped
	UndeliveredFaulted   = domain.UndeliveredFaulted
	UndeliveredCancelled = domain.UndeliveredCancelled
	UndeliveredRefused   = domain.UndeliveredRefused
	UndeliveredStopped   = domain.UndeliveredStopped
)

// WorkflowPhase is the phase a WorkflowPhaseEvent reports.
type WorkflowPhase = domain.WorkflowPhase

// WorkflowReceipt is the receipt a WorkflowPhaseEvent's finished item ended on.
type WorkflowReceipt = domain.WorkflowReceipt

// WorkflowTally is the item tally a WorkflowPhaseEvent carries at WorkflowFinished and
// WorkflowStopped.
type WorkflowTally = domain.WorkflowTally

// The phases a Workflow is reported at: started, then its stages and items, then exactly one of
// finished, stopped or failed.
const (
	WorkflowStarted       = domain.WorkflowStarted
	WorkflowStageStarted  = domain.WorkflowStageStarted
	WorkflowItemStarted   = domain.WorkflowItemStarted
	WorkflowItemFinished  = domain.WorkflowItemFinished
	WorkflowStageFinished = domain.WorkflowStageFinished
	WorkflowWaiting       = domain.WorkflowWaiting
	WorkflowFinished      = domain.WorkflowFinished
	WorkflowStopped       = domain.WorkflowStopped
	WorkflowFailed        = domain.WorkflowFailed
)

// WorkflowStageOutcome is how a stage ended, on a WorkflowPhaseEvent at WorkflowStageFinished.
type WorkflowStageOutcome = domain.WorkflowStageOutcome

// The ways a Workflow's stage ends.
const (
	WorkflowStageDone    = domain.WorkflowStageDone
	WorkflowStageFailed  = domain.WorkflowStageFailed
	WorkflowStageStopped = domain.WorkflowStageStopped
	WorkflowStageSkipped = domain.WorkflowStageSkipped
)

// The two values WireEvent.Direction takes.
const (
	WireDirectionRequest  = domain.WireDirectionRequest
	WireDirectionResponse = domain.WireDirectionResponse
)

// ----------------------------------------------------------------------------
// Approval (internal/domain)
// ----------------------------------------------------------------------------

// Approver is the host-supplied human-in-the-loop gate on a single tool call.
type Approver = domain.Approver

// ApprovalRequest describes the pending tool call the human is asked to allow.
type ApprovalRequest = domain.ApprovalRequest

// ApprovalDecision is the Approver's verdict.
type ApprovalDecision = domain.ApprovalDecision

const (
	ApprovalAllow           = domain.ApprovalAllow
	ApprovalDeny            = domain.ApprovalDeny
	ApprovalAllowForSession = domain.ApprovalAllowForSession
	// ApprovalAllowedByRule is an event spelling only: the decided phase of a gate an Allow rule
	// answered in the Approver's place (Config.AllowRules). No Approver returns it.
	ApprovalAllowedByRule = domain.ApprovalAllowedByRule
)

// ApprovalPhase is the phase an ApprovalEvent reports.
type ApprovalPhase = domain.ApprovalPhase

// The two phases one Approval is announced at — when the gate is raised, and when it is answered.
const (
	ApprovalRequested = domain.ApprovalRequested
	ApprovalDecided   = domain.ApprovalDecided
)

// ----------------------------------------------------------------------------
// Ask-user (internal/domain) — the free-text host question delegate (P3.11)
// ----------------------------------------------------------------------------

// Asker is the host-supplied free-text Q&A delegate the ask_user tool routes a question to.
// It is distinct from Approver (free-text, not a safety gate); a nil Asker means ask_user is
// not registered. A headless host must supply an Asker that fails safe (no hang).
type Asker = domain.Asker

// AskRequest is the free-text question put to the human (a struct for freeze-safety).
type AskRequest = domain.AskRequest

// AskAnswer is the human's free-text reply (a struct for freeze-safety).
type AskAnswer = domain.AskAnswer

// ----------------------------------------------------------------------------
// Presentation (internal/domain) — the host delegate that shows a document (ADR 0019)
// ----------------------------------------------------------------------------

// Presenter is the host-supplied delegate the present_document tool routes a finished
// deliverable to; the host picks the mechanism (the presentation ladder), the model supplies
// only a path. Like Asker it is mode-independent and not a safety gate, and a nil Presenter
// means present_document is not registered.
type Presenter = domain.Presenter

// PresentRequest is the document put in front of the user (a struct for freeze-safety).
type PresentRequest = domain.PresentRequest

// PresentOutcome reports which rung of the presentation ladder carried the document to the
// user (a struct for freeze-safety).
type PresentOutcome = domain.PresentOutcome

// PresentMethod names the presentation-ladder rung that ran.
type PresentMethod = domain.PresentMethod

const (
	PresentOpened = domain.PresentOpened
	PresentServed = domain.PresentServed
	PresentShown  = domain.PresentShown
)

// ----------------------------------------------------------------------------
// Skills (internal/domain) — the host-supplied resolver for attached skill IDs
// ----------------------------------------------------------------------------

// SkillResolver maps a user's attached skill IDs (UserInput.SkillIDs) to their injectable
// bodies; the host injects it via Config.Skills (the binary loads a disk-backed catalog, but
// an embedder may supply any implementation). A nil resolver means an attached ID is reported
// and dropped. The concrete catalog lives in internal/skills, off the public surface.
type SkillResolver = domain.SkillResolver

// ResolvedSkill is one attached skill reduced to the fields the loop injects (ID, DisplayName,
// Body) — the return shape a SkillResolver produces.
type ResolvedSkill = domain.ResolvedSkill

// RecipeSource is the port a skill resolver serves Recipes through (ADR 0087 D6): a
// Config.Skills that also implements it lets a leading "/<id>" and Agent.StartRecipe start the
// recipe that skill carries. The binary's catalog implements both; an embedder may too.
type RecipeSource = workflow.RecipeSource

// Recipe is one recipe as a RecipeSource serves it: its stages, declared inputs and folder.
type Recipe = workflow.Recipe

// InputDecl is one input a Recipe declares, which the user's text binds.
type InputDecl = workflow.InputDecl

// RecipeLaunch is the request Agent.StartRecipe takes: the recipe skill's id, the text its inputs
// bind from, and whether it runs in the background.
type RecipeLaunch = agent.RecipeLaunch

// ----------------------------------------------------------------------------
// Workflows (internal/workflow) — the definition an embedder writes and the listing it reads
// ----------------------------------------------------------------------------

// WorkflowPlan is one Workflow definition (ADR 0087): the stages a `fan_out` call asks for or a
// Recipe declares, run in the order listed. It is Recipe.Plan's type, so an embedder's own
// RecipeSource builds one; the glossary's word for the human-written definition is Recipe.
type WorkflowPlan = workflow.Plan

// WorkflowStage is one stage of a WorkflowPlan; its Kind says which of its fields it reads.
type WorkflowStage = workflow.Stage

// StageKind names what a WorkflowStage does.
type StageKind = workflow.StageKind

// The seven stage kinds (ADR 0087 D6); a `fan_out` call's plan uses only fanout, verify and merge.
const (
	StageFanout = workflow.StageFanout
	StageVerify = workflow.StageVerify
	StageMerge  = workflow.StageMerge
	StagePick   = workflow.StagePick
	StageScript = workflow.StageScript
	StageAsk    = workflow.StageAsk
	StageRepeat = workflow.StageRepeat
)

// ItemSource is where a fanout stage's items come from (WorkflowStage.Over).
type ItemSource = workflow.ItemSource

// ReceiptSpec declares the typed receipt fields a stage wants beyond status and summary, keyed by
// field name: `int`, `text`, `list`, or an enum written `a|b|c`.
type ReceiptSpec = workflow.ReceiptSpec

// WorkflowInfo is one Workflow of the session as Agent.Workflows lists it: its status (every
// stage and item with the receipts so far), its folder, and whether it runs or waits in the
// background.
type WorkflowInfo = agent.WorkflowInfo

// ----------------------------------------------------------------------------
// Tools (internal/domain)
// ----------------------------------------------------------------------------

// Tool is the public, open extension point: embedders may register their own.
type Tool = domain.Tool

// ExternalEffectTool is an optional interface a Tool implements when it reaches
// state Apogee does not own (network, MCP).
type ExternalEffectTool = domain.ExternalEffectTool

// ReadOnlyTool is an optional interface a Tool implements to declare it performs no
// writes — the signal Plan mode and Ask-Before Approval gate on.
type ReadOnlyTool = domain.ReadOnlyTool

// IsReadOnly reports whether a Tool has declared itself read-only; an undeclared tool
// is treated as write-capable.
func IsReadOnly(t Tool) bool { return domain.IsReadOnly(t) }

// ExternalEffectKind classifies a non-forkable external effect.
type ExternalEffectKind = domain.ExternalEffectKind

const (
	EffectNetwork = domain.EffectNetwork
	EffectMCP     = domain.EffectMCP
)

// ToolCall is a parsed request from the model to run a tool.
type ToolCall = domain.ToolCall

// ToolResult is what a tool returns to the loop (pre tool-result-capping).
type ToolResult = domain.ToolResult

// ToolSummary is the sealed sum type of the structured outcome a built-in tool may
// attach to its ToolResult beside the prose Content — the facts a host renders without
// parsing text written for the model. Like Event, the sealing marker stays unexported in
// internal/domain: an embedder can READ every variant and ADD none. Attaching one is
// optional, so a tool that emits no summary (every embedder tool does) renders through
// the prose path exactly as before.
type ToolSummary = domain.ToolSummary

// ReadSpan is read_file's summary: the 1-based inclusive line span returned, and the
// file's total line count.
type ReadSpan = domain.ReadSpan

// ListedEntries is list_dir's summary: the directory's total entry count and how many
// the listing skipped.
type ListedEntries = domain.ListedEntries

// MatchedLines is grep's summary: the total number of matching lines, zero included.
type MatchedLines = domain.MatchedLines

// DiffStat is view_diff's summary: the lines the diff adds and removes.
type DiffStat = domain.DiffStat

// ChangedFiles is git_status' summary: how many paths its staged, unstaged and untracked
// sections hold, as the full counts even where the printed list was capped.
type ChangedFiles = domain.ChangedFiles

// EditRegion is one changed region of an applied edit: its removed and inserted lines with
// up to three unchanged context lines each side, and the line it starts on in each side.
type EditRegion = domain.EditRegion

// EditRegions is the four writing tools' summary: every changed region of the applied write,
// in file order, with Stat reporting the lines it adds and removes.
type EditRegions = domain.EditRegions

// SearchHits is web_search's summary: the number of structured results returned.
type SearchHits = domain.SearchHits

// FetchedBody is web_fetch's and http_request's summary: the status text the result's first
// line names, and whether the body hit the response cap.
type FetchedBody = domain.FetchedBody

// DelegationOutcome is sub_agent's summary: the bound that stopped the delegated run, whether
// the human stopped it, whether it ended without a report, and how many messages the human
// steered into it.
type DelegationOutcome = domain.DelegationOutcome

// DelegationBound names the engine bound a delegation was stopped at, if any.
type DelegationBound = domain.DelegationBound

// DelegationUnstarted names why a delegation never started; DelegationRan for one that did.
type DelegationUnstarted = domain.DelegationUnstarted

// ProcessEnding is a subprocess or console tool's summary: where its process stood when the
// result was written, the exit code its marker states, and whether it was stopped at its time
// limit or by the kill-on-denial watch.
type ProcessEnding = domain.ProcessEnding

// ProcessState is where a tool's process stood when its result was written: running, exited or
// killed.
type ProcessState = domain.ProcessState

const (
	DelegationUnbounded   = domain.DelegationUnbounded
	DelegationStepCap     = domain.DelegationStepCap
	DelegationTokenBudget = domain.DelegationTokenBudget
	DelegationTimeLimit   = domain.DelegationTimeLimit
)

const (
	DelegationRan           = domain.DelegationRan
	DelegationSkipped       = domain.DelegationSkipped
	DelegationRefused       = domain.DelegationRefused
	DelegationCancelled     = domain.DelegationCancelled
	DelegationStoppedQueued = domain.DelegationStoppedQueued
)

const (
	ProcessRunning = domain.ProcessRunning
	ProcessExited  = domain.ProcessExited
	ProcessKilled  = domain.ProcessKilled
)

// ToolRegistry is the injectable set of available tools.
type ToolRegistry = domain.ToolRegistry

// NewToolRegistry returns an empty registry.
func NewToolRegistry() *ToolRegistry { return domain.NewToolRegistry() }

// ExternalEffects is the single injectable boundary for non-forkable external effects.
type ExternalEffects = domain.ExternalEffects

// ----------------------------------------------------------------------------
// Reactions (internal/domain)
// ----------------------------------------------------------------------------

// Moment is a point the loop passes, on which a Reaction may fire: a SEAM Moment is in-loop and
// synchronous with an editable payload, a NOTICE Moment is post-hoc with a sealed one.
type Moment = domain.Moment

// The five seam Moments, in the order a Turn passes them.
const (
	MomentPreRequest     = domain.MomentPreRequest
	MomentPostResponse   = domain.MomentPostResponse
	MomentPreToolExec    = domain.MomentPreToolExec
	MomentPostToolResult = domain.MomentPostToolResult
	MomentHistoryRewrite = domain.MomentHistoryRewrite
)

// The six standalone notice Moments — post-hoc points that report a fact of their own, whose
// payload is sealed.
const (
	MomentExchangeFinished  = domain.MomentExchangeFinished
	MomentTurnFinished      = domain.MomentTurnFinished
	MomentFileChanged       = domain.MomentFileChanged
	MomentApprovalRequested = domain.MomentApprovalRequested
	MomentApprovalDecided   = domain.MomentApprovalDecided
	MomentError             = domain.MomentError
)

// The five seam-closing notices — one per seam, reporting that its Reaction cascade ran to its
// end and the loop moved on. Moment.Closing maps a seam to the one that reports it.
const (
	MomentPreRequestFinished     = domain.MomentPreRequestFinished
	MomentPostResponseFinished   = domain.MomentPostResponseFinished
	MomentPreToolExecFinished    = domain.MomentPreToolExecFinished
	MomentPostToolResultFinished = domain.MomentPostToolResultFinished
	MomentHistoryRewriteFinished = domain.MomentHistoryRewriteFinished
)

// MomentSessionStarted is the session-boundary notice: a top-level session started — constructed
// fresh, resumed, cleared or forked.
const MomentSessionStarted = domain.MomentSessionStarted

// MomentCompactionFinished is the fold notice: a compaction fold ran — started by the estimate, an
// emergency or `/compact` — for the top-level Agent only.
const MomentCompactionFinished = domain.MomentCompactionFinished

// MomentQuestionAsked is the question notice: a question was put to the human — the ask_user
// tool's, a recipe's prompt for a missing input, or a Workflow `ask` stage's — and is waited on,
// reported before it is answered (QuestionEvent).
const MomentQuestionAsked = domain.MomentQuestionAsked

// Seams returns the five seam Moments in loop order, as a fresh copy.
func Seams() []Moment { return domain.Seams() }

// Notices returns the fourteen notice Moments in their documented order, as a fresh copy.
func Notices() []Moment { return domain.Notices() }

// Origin is who a Reaction belongs to — one axis of the Reaction surface matrix (ADR 0076 D2).
type Origin = domain.Origin

const (
	OriginEngine = domain.OriginEngine
	OriginUser   = domain.OriginUser
)

// Class is what a Reaction may do — the other axis of the Reaction surface matrix.
type Class = domain.Class

const (
	ClassObserve   = domain.ClassObserve
	ClassAdvise    = domain.ClassAdvise
	ClassGate      = domain.ClassGate
	ClassShapeView = domain.ClassShapeView
	ClassShapeWork = domain.ClassShapeWork
)

// GateVerdict is the answer a gate reaction gives about a pending tool call: allow, deny or ask.
type GateVerdict = domain.GateVerdict

const (
	GateAllow = domain.GateAllow
	GateDeny  = domain.GateDeny
	GateAsk   = domain.GateAsk
)

// GateDecision is one gate reaction's answer — the verdict and the human-facing reason behind it.
// The zero value is "no verdict"; the reason never reaches the model.
type GateDecision = domain.GateDecision

// Outcome is what one fired Reaction reports back, in one shape for every seam; the zero value
// means it did nothing.
type Outcome = domain.Outcome

// Handler is the behaviour a Reaction runs. It is sealed in internal/domain — only the handler
// types below implement it — so external code arms a Reaction with one of them but cannot add a
// handler kind of its own.
type Handler = domain.Handler

// The six Go handler types: five per seam, and SessionStartedFunc — the session-start advise
// slot's, which runs in the background from the Session boundary and whose advice is fenced ahead
// of the user's text in the session's next user message (class advise only).
type (
	PreRequestFunc     = domain.PreRequestFunc
	PostResponseFunc   = domain.PostResponseFunc
	PreToolExecFunc    = domain.PreToolExecFunc
	PostToolResultFunc = domain.PostToolResultFunc
	SessionStartedFunc = domain.SessionStartedFunc
	HistoryRewriteFunc = domain.HistoryRewriteFunc
)

// The three out-of-process handler types — a command, a webhook and an MCP tool. None names a
// Moment the way the six Go func types above do: each serves the user's observe, advise and gate
// classes, its On list checked against its class.
type (
	ArgvHandler    = domain.ArgvHandler
	WebhookHandler = domain.WebhookHandler
	MCPHandler     = domain.MCPHandler
)

// MCPResolver is the Driver-injected resolver (Config.MCP) that turns an MCPHandler's server and
// tool into an MCPCall; nil leaves every MCPHandler entry inert. MCPCall calls the resolved tool
// and returns its joined text answer.
type (
	MCPResolver = domain.MCPResolver
	MCPCall     = domain.MCPCall
)

// ToolResultMoment is the post-tool-result seam's payload: the originating call paired with the
// result's revision-bearing edit.
type ToolResultMoment = domain.ToolResultMoment

// PostResponseMoment is the post-response seam's payload: the response, plus whether the loop has
// retry budget left.
type PostResponseMoment = domain.PostResponseMoment

// SeamPayload is the JSON document a SYNC-lane reaction — a user's advise or gate command — reads
// on its standard input: the observe payload's identity block under the same keys, plus the
// pending call's arguments and the tool result the Moment carries. SeamResult is its `result`
// member. The keys are a documented contract for the user's script.
type (
	SeamPayload = domain.SeamPayload
	SeamResult  = domain.SeamResult
)

// Reaction is the single thing apogee does when the loop passes a Moment: one
// {id, origin, class, on, handler}, validated against the Reaction surface matrix.
type Reaction = domain.Reaction

// Generation is the whole live shape of the engine at one moment — the Floor enable set, Bypass
// and the two user lanes, observe and sync — applied as ONE value, so nothing downstream reads a
// half-swapped state.
//
// A Driver hands it to Agent.SetReactions, which swaps both halves of the engine, each taking the
// lane that is its own: the Agent arms Floor, Bypass and Sync — the advise and gate entries the loop
// runs inline — and validates but never arms Observe, which it hands to the observe Runner the
// Driver built (Config.ObserveRunner); a bad lane on either side refuses the whole value. Moving
// one field means
// reading Agent.Generation, editing the copy and handing the whole value back, so a swap never
// silently drops the lane it was not about.
type Generation = domain.Generation

// StableSystemMode is the `stable-system-message` key as Config and Generation carry it: whether
// the per-request context moves off the system message, so it stays byte-identical within a session.
// The zero value is off; StableSystemAuto is on while the bound server's address is a local one.
type StableSystemMode = domain.StableSystemMode

// The StableSystemMode values.
const (
	StableSystemAuto = domain.StableSystemAuto
	StableSystemOn   = domain.StableSystemOn
	StableSystemOff  = domain.StableSystemOff
)

// ObserveRunner is the observe Runner's door — the four methods of a ReactionRunner the Agent
// drives (Config.ObserveRunner): Replace when a Generation's observe list moves, the enqueue-only
// SessionStarted at every top-level Session boundary, SessionStartedFor, its narrowing to the
// session-started entries a live swap armed before the session's first user message, and the
// enqueue-only CompactionFinished after every fold that ran on the top-level Agent.
type ObserveRunner = domain.ObserveRunner

// SessionStart names how a top-level session started — the `start` member of a session-started
// payload, handed to ObserveRunner.SessionStarted.
type SessionStart = domain.SessionStart

// The session-started starts: a constructed session (fresh, `--resume` and every Firing), a
// stored session swapped into the live engine, a cleared conversation, and a forked child swapped
// into the live engine.
const (
	SessionStartNew    = domain.SessionStartNew
	SessionStartResume = domain.SessionStartResume
	SessionStartClear  = domain.SessionStartClear
	SessionStartFork   = domain.SessionStartFork
)

// CompactionFold names which trigger ran a compaction fold — the `fold` member of a
// compaction-finished payload, handed to ObserveRunner.CompactionFinished.
type CompactionFold = domain.CompactionFold

// The compaction-finished folds: the estimate-driven fold at a quiescent boundary, the emergency
// fold an overflow forced mid-Exchange, and the fold the user asked for with `/compact`.
const (
	CompactionFoldAuto      = domain.CompactionFoldAuto
	CompactionFoldEmergency = domain.CompactionFoldEmergency
	CompactionFoldManual    = domain.CompactionFoldManual
)

// ----------------------------------------------------------------------------
// Hook working values (internal/domain)
// ----------------------------------------------------------------------------

// Role is a conversation message's role.
type Role = domain.Role

const (
	RoleSystem    = domain.RoleSystem
	RoleUser      = domain.RoleUser
	RoleAssistant = domain.RoleAssistant
	RoleTool      = domain.RoleTool
)

// Message is a read-only snapshot of one conversation message handed to hooks.
type Message = domain.Message

// Image is one image part of a user message: its name, media type and bytes.
type Image = domain.Image

// ToolDef is one entry of the tool menu the model sees.
type ToolDef = domain.ToolDef

// Budget is the read-only context-budget view a hook reads.
type Budget = domain.Budget

// LoopView is the read-only window every hook has onto loop state.
type LoopView = domain.LoopView

// ConversationView is read-only history with tool-call/result pairing helpers.
type ConversationView = domain.ConversationView

// Request is the outgoing Upstream request a pre-request hook may shape.
type Request = domain.Request

// SamplingParams are the optional sampling overrides a pre-request hook may set.
type SamplingParams = domain.SamplingParams

// Response is the model response a post-response hook inspects and may intercept.
type Response = domain.Response

// FinishReason is the model's stop reason (open set).
type FinishReason = domain.FinishReason

const (
	FinishStop      = domain.FinishStop
	FinishLength    = domain.FinishLength
	FinishToolCalls = domain.FinishToolCalls
)

// Conversation is the serializable conversation state a history-rewrite hook edits.
type Conversation = domain.Conversation

// ToolCallEdit is the pending tool call a pre-tool-exec hook may reshape.
type ToolCallEdit = domain.ToolCallEdit

// ToolResultEdit is the tool result a post-tool-result hook may rewrite.
type ToolResultEdit = domain.ToolResultEdit

// ----------------------------------------------------------------------------
// Confinement (internal/domain; backends in internal/platform)
// ----------------------------------------------------------------------------

// Confiner is the OS-level confinement facility required for Auto mode (ADR 0012).
// The interface is public (the host injects it via Config); the backends live in
// internal/platform.
type Confiner = domain.Confiner

// ConfinementCaps is the capability matrix a Confiner reports.
type ConfinementCaps = domain.ConfinementCaps

// ConfinementBox is the confinement policy for a run.
type ConfinementBox = domain.ConfinementBox

// ----------------------------------------------------------------------------
// Sessions (internal/domain)
// ----------------------------------------------------------------------------

// Session is the serializable, copyable conversation state (no live handles).
type Session = domain.Session

// DecodeSession deserializes a session, returning ErrSessionVersion if the schema
// version is newer than this build understands.
func DecodeSession(data []byte) (Session, error) { return domain.DecodeSession(data) }

// CutSession returns a copy of snap with its last dropExchanges Exchanges removed and its loop
// state normalised to an idle boundary (no open Exchange, no pending input, an empty task list) —
// the engine's fork primitive, pure over the opaque State. Exchanges are counted from the END:
// dropExchanges == 0 keeps the whole message history, dropExchanges < 0 or one that would drop
// every Exchange is an error, and a future-version snapshot is refused with ErrSessionVersion.
func CutSession(snap Session, dropExchanges int) (Session, error) {
	return agent.CutSession(snap, dropExchanges)
}

// ----------------------------------------------------------------------------
// The observe lane (internal/reactions) — user-origin Reactions on the notice
// Moments, run out of process by a Driver (ADR 0073, ADR 0076)
// ----------------------------------------------------------------------------

// ReactionPayload is the JSON document a fired out-of-process Reaction receives, on either lane —
// on stdin for an observe command or a sync-lane advise/gate handler, as the POST body for a
// webhook. Its field names are a documented contract for the user's script.
type ReactionPayload = domain.SeamPayload

// RunnerOptions are the facts a ReactionRunner cannot derive: the sink it decorates, the
// workspace it is rooted in, the Schedule a Firing runs for, where failures are reported, and
// how an entry reaches the outside world.
type RunnerOptions = reactions.Options

// ReactionRunner is the observe-only EventSink decorator that fires the user's observe
// Reactions. A Driver installs one as Config.Events, wrapping whatever sink it already had, and
// hands the same Runner as Config.ObserveRunner so Agent.SetReactions swaps its list; Emit never
// blocks the loop, and Close drains the workers within the grace its context allows.
//
// Nothing it runs reaches the model, the conversation or the Session record, and it can neither
// veto nor delay the loop — which is what class observe means. A seam Reaction, by contrast,
// fires INSIDE the loop.
type ReactionRunner = reactions.Runner

// NewReactionRunner builds a ReactionRunner over a list of user-origin observe Reactions,
// keeping the entries active at the given workspace and starting one worker per survivor. See
// internal/reactions for the contract.
//
// The list is taken AS VALIDATED — the Runner does not re-check it, because the arm does: hand the
// same list as Config.Observe beside the Runner as Config.ObserveRunner, and New validates it as the
// observe lane of the seeded Generation (one Generation, validated once, at the seam that arms it),
// refusing the Agent over a bad entry — Close the Runner then. Every later list reaches the Runner
// through Agent.SetReactions, which validates it before Replace. Nothing fires in between: the
// Runner reacts only to the Events it is handed, and the engine hands none before the Agent exists.
//
// RunnerOptions.Exec is the embedder's own executor, required whenever an entry is active: an
// embedder that wants the stock executor — the workspace exec fence, the url-safety guard, the
// MCP disarm and the late binds — builds the observe lane through NewReactionHost instead.
func NewReactionRunner(list []Reaction, o RunnerOptions) (*ReactionRunner, error) {
	return reactions.New(list, o)
}

// ReactionHost is one Driver root's observe lane, owned whole: the ReactionRunner over the stock
// executor, the MCP disarm and its notices, and the project-run and MCP late binds — the same
// lane every Driver in the apogee binary composes, so an embedder arms it with the fence, the
// guard and the one notice per entry rather than rebuilding them (ADR 0073 §9). Build one per
// root — one per Firing, one per interactive session — with NewReactionHost.
type ReactionHost = reactions.Host

// ReactionHostOptions are the facts a ReactionHost cannot derive from the reaction list: the sink
// its Runner decorates, the workspace it is rooted in, the Schedule a Firing runs for, where its
// notices and failures are reported, the re-ask cue, the url-safety lists its webhooks post
// under, whether the root dials MCP servers, and whether it is Unattended. The zero value is a
// root that dials no MCP server, reports nothing and fires every notice.
//
// Unattended marks a root where nobody can answer an Approval — one whose Approver refuses every
// gated call at once, as the apogee binary's headless, daemon and `/schedule` runs do. Its Runner
// fires no approval-requested Reaction there, since no human is being waited on; the ApprovalEvent
// still reaches the decorated sink, and approval-decided still fires with the deny. Leave it false
// for a root that puts Approvals to a human.
type ReactionHostOptions = reactions.HostOptions

// ReactionHostMCP says whether the root a ReactionHost serves dials MCP servers, which decides
// what becomes of a user reaction's mcp: handler on its observe lane.
type ReactionHostMCP = reactions.HostMCP

const (
	// ReactionHostMCPNone is a root that dials no MCP server: NewReactionHost disarms the list's
	// mcp: entries before arming, one notice per entry to ReactionHostOptions.Report.
	ReactionHostMCPNone = reactions.HostMCPNone
	// ReactionHostMCPLate is a root that dials its MCP set after the host is built: an mcp:
	// firing is refused as not connected yet until ReactionHost.BindMCP binds the live set.
	ReactionHostMCPLate = reactions.HostMCPLate
)

// NewReactionHost builds a ReactionHost over list, the root's whole user `reactions:` list, taken
// as validated like NewReactionRunner's. The host carries:
//   - the stock executor: the workspace exec fence, which refuses a `run:` program inside the
//     workspace (ADR 0073 §6), and the url-safety guard every webhook posts through;
//   - under ReactionHostMCPNone, the MCP disarm, with one notice per disarmed entry;
//   - the late binds: the project-run runner the Agent binds once it is built, and, under
//     ReactionHostMCPLate, the MCP resolver the root binds through BindMCP.
//
// ReactionHost.Install fills the observe-lane keys of a Config — Events, ObserveRunner, Observe,
// BindProjectRun, and Report and PinMoved when the options gave them — and never Config.MCP,
// which stays the root's to set: the engine reads a nil resolver as a root that dials no server
// and an unbound one as a connection not made yet. A Driver that renders Events wraps
// Config.Events after Install. ReactionHost.Lanes divides the settled list, and its Sync lane is
// what the root arms Config.Sync from. Close the host after the run, which drains the Runner
// within the grace every root gives its Reactions.
func NewReactionHost(list []Reaction, o ReactionHostOptions) (*ReactionHost, error) {
	return reactions.NewHost(list, o)
}

// ----------------------------------------------------------------------------
// Event lines (internal/eventjson) — the versioned JSONL rendering (ADR 0075)
// ----------------------------------------------------------------------------

// EventLines is the EventSink that renders the engine's Event stream as the Event lines: one
// versioned JSON line per Event on an io.Writer the Driver owns, bracketed by a run_started /
// run_finished frame pair. It is what `apogee headless --format json` writes to stdout, and it is
// re-exported so any Driver can produce the same documented stream. Wrap gives it the sink it
// displaces — every Event is forwarded on, whether or not a line was written for it — and it
// belongs OUTSIDE a ReactionRunner, never inside one: writing is lossless and therefore blocking.
type EventLines = eventjson.Writer

// EventLinesOptions are the facts an EventLines cannot derive: the run's session id (empty until
// SetSession, so the lines carry null), the clock its `time` stamps come from, where the one
// report of a failed write goes, and Currency — the `currency:` label the run's Config.Price rates
// are stated in, which every usage line names once a call was priced (empty until SetCurrency, so
// an embedder that holds the label at construction sets it here).
type EventLinesOptions = eventjson.Options

// RunStarted is the data of the opening frame — what the run was asked to be. The Driver fills it;
// the engine composes no frame of its own.
type RunStarted = eventjson.RunStarted

// RunFinished is the data of the closing frame — the whole outcome, written on every exit path so
// a consumer never has to interpret a stream that simply stopped.
type RunFinished = eventjson.RunFinished

// NewEventLines builds an EventLines over w. See internal/eventjson for the line contract.
func NewEventLines(w io.Writer, o EventLinesOptions) *EventLines { return eventjson.New(w, o) }

// ----------------------------------------------------------------------------
// Sentinel errors (internal/domain)
// ----------------------------------------------------------------------------

var (
	// ErrAutoUnavailable is returned by New when Mode==Auto and no Confiner was injected at
	// all. A Confiner without filesystem-write confinement does not refuse Auto: each
	// subprocess call gates through Approval instead (ADR 0012).
	ErrAutoUnavailable = domain.ErrAutoUnavailable

	// ErrConfinementUnavailable is the runtime safety net a Confiner backend returns
	// when it cannot establish a confinement box for a subprocess, so dispatch gates
	// the call through Approval instead of running it unconfined (ADR 0012).
	ErrConfinementUnavailable = domain.ErrConfinementUnavailable

	// ErrSessionVersion is returned by Resume / DecodeSession for a snapshot whose
	// schema version this build does not understand.
	ErrSessionVersion = domain.ErrSessionVersion

	// ErrInputPending is returned by Submit when an Exchange is already in progress.
	ErrInputPending = domain.ErrInputPending

	// ErrNoOpenExchange is returned by Interject when no Exchange is in progress — the
	// mirror of ErrInputPending. Match with errors.Is.
	ErrNoOpenExchange = domain.ErrNoOpenExchange

	// ErrNoSuchChild is returned by Agent.InterjectChild, Agent.InterjectChildNow and Agent.StopChild when the run id
	// names no RUNNING sub-agent in this agent tree — the child finished, was cancelled, or never
	// existed. Addressing a child is inherently racy, so this is a normal outcome a Driver
	// reports rather than a fault; nothing was queued. Match with errors.Is.
	ErrNoSuchChild = domain.ErrNoSuchChild

	// ErrDuplicateTool is returned by ToolRegistry.Register on a duplicate tool name.
	ErrDuplicateTool = domain.ErrDuplicateTool

	// ErrInvalidTool is returned by ToolRegistry.Register for an unaddressable tool
	// (currently an empty Name).
	ErrInvalidTool = domain.ErrInvalidTool

	// ErrInvalidReaction is wrapped by Reaction.Validate for a reaction the engine will not
	// accept: no ID, no origin or class, an origin x class outside the Reaction surface matrix,
	// no handler, an empty or duplicate-bearing On list, or an On entry its handler cannot
	// serve. Match with errors.Is.
	ErrInvalidReaction = domain.ErrInvalidReaction
)
