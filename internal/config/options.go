package config

// The root command's flag/option value: the parsed invocation plus every value config
// resolution writes back onto it. It is the one struct the composition root fills before
// it builds anything, so it lives with the resolution that fills it rather than with the
// cobra command that binds a handful of its fields (ADR 0043).

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/mcp"
	"github.com/airiclenz/apogee/internal/profiles"
)

// Options holds the parsed root-command flags plus every value resolution writes back onto
// them. It is a plain value bound to the cobra flag set so the wiring functions (resolveRoots,
// buildAgent, runRoot) are testable without a live command.
type Options struct {
	Endpoint  string
	Model     string
	Mode      string
	Workspace string
	Bypass    bool
	Resume    string
	// continueSession resumes this workspace's most recent saved session without naming an id
	// (the --continue flag). Mutually exclusive with resume.
	ContinueSession bool
	ConfigDir       string

	// Resolved display values handed to the TUI (not bound to flags). hostAlias is the
	// footer's friendly host name — the startup `servers:` entry's own name, which IS a server's
	// alias since ADR 0036, else the endpoint host; contextWindow is the
	// `context-window:` PIN in tokens, and nothing else — startup no longer probes, so a
	// non-zero value means the user pinned the window and the heartbeat must never override it
	// (ADR 0024, decision 9), while 0 means "discover it, live" and the first landed beat binds
	// whatever the server reports.
	HostAlias     string
	ContextWindow int

	// workingWindow is the `working-window:` key in tokens — how much of the context window above a
	// session actually works in. Resolved-not-flag-bound like the pin beside it, and file-only for
	// the same reason: how much room is affordable on a machine is a per-machine tuning fact. 0 means
	// the key is unset and the working room IS the advertised window, which is what every session did
	// before this key existed; a positive value bounds the Budget and every reducer that reads it,
	// while overflow detection and the reply-cap derivation keep measuring against the window. The
	// composition root hands it to ContextConfig.WorkingWindow.
	WorkingWindow int

	// responseReserve is the `response-reserve:` share — how much of the context window, as a
	// fraction of it, is held back for the model's reply. Resolved-not-flag-bound like the pin
	// above, and file-only for the same reason: how a window is divided is a per-machine tuning
	// fact. 0 means the key is unset and apogee's built-in 0.20 share stands; the loader accepts
	// nothing between 0 and a usable share, so a non-zero value here always is one. The
	// composition root hands it to ContextConfig.ResponseReserveFraction, where the Budget applies
	// it whenever no reply reserve in TOKENS is pinned.
	ResponseReserve float64

	// apiKey is the upstream bearer token (the startup `servers:` entry's own `api-key` field,
	// which `APOGEE_API_KEY` overlays), resolved-not-flag-bound like hostAlias above — but for a
	// different reason:
	// there is deliberately no --api-key, because a secret on the command line lands in shell
	// history and in `ps` output. ApplyConfig sets it from the resolved settings (env > file);
	// empty ⇒ no Authorization header, which is the keyless local-server default. Its VALUE is
	// never logged, persisted, or displayed — only its presence is ever reported.
	APIKey string

	// apiKeyCmd and apiKeyEnv are the startup entry's other two KEY SOURCES, carried exactly as the
	// entry wrote them: the command whose output IS the key, and the NAME of the variable holding
	// it. They are flattened beside apiKey above because the invocation overlays them (the
	// flag-bound fields ApplyConfig writes back are what StartupEntry below then carries) — and they
	// stay UNRESOLVED here on purpose: a source runs at the seam that needs the key,
	// never at load, so a config listing six servers runs no command for the five this session
	// never talks to (KeyResolver). At most one of the three is ever set, which ValidateServers has
	// already refused a file for breaking; `APOGEE_API_KEY` overlays apiKey over whichever of them
	// the entry named (ADR 0036 decision 6), and a literal beats the other two at resolution, which
	// is what makes that overlay work without erasing what the file says.
	APIKeyCmd string
	APIKeyEnv string

	// servers is the resolved `servers:` list — the named upstream endpoints besides the one this
	// session started on, in file order. Loaded from the config file only (default-empty ⇒ no
	// alternatives are configured); ApplyConfig sets it from the resolved settings, having already
	// refused an entry that could never be switched to.
	Servers []ServerEntry

	// currency is the resolved root `currency:` key — the label every `servers:` entry's `price:`
	// rates are stated in, and the one the cost surfaces print beside an amount. File-only (no
	// flag/env): what a file's rates are denominated in is a fact about that file, not about one
	// invocation. A display label only, printed as written: apogee converts nothing, so one
	// currency covers every server. Absent ⇒ DefaultCurrency; ParseCurrency is its whole contract.
	Currency string

	// startupServer is the resolved `server:` key — the NAME of the servers entry this session
	// starts on, which /server records after a switch. It is the one key of this pair with sources
	// above the file (--server > APOGEE_SERVER > `server:`), so the flag below binds it directly
	// and ApplyConfig then overwrites it with the resolved value. Empty ⇒ no entry is named.
	StartupServer string

	// SubAgentsServer is the resolved `sub-agents-server:` key — the NAME of the servers entry
	// that takes the DELEGATIONS this session spawns, which /sub-agents-server records after a
	// change. File-only, unlike the pointer above it (no flag, no variable): which machine runs the
	// children is a config act rather than an invocation. Empty ⇒ no target is named, and
	// delegations run on the session's own upstream (SubAgentsServerTarget).
	SubAgentsServer string

	// SubAgentsChoice is the resolved `sub-agents-choice:` key — who picks the server a delegation
	// runs on (ADR 0069). File-only like the pointer above it, and never empty once resolution has
	// run: an absent key resolves to [SubAgentsChoiceFixed], the behaviour that predates the key.
	SubAgentsChoice SubAgentsChoice

	// SubAgentsContext is the resolved `sub-agents-context:` key — whether sub_agent publishes the
	// `context` argument, which names files the engine reads once and hands the child ahead of its
	// task. File-only like the two keys above it, and off when the key is absent: a model-facing
	// surface ships off until bench evidence turns it on (ADR 0087 D8). The gate covers every
	// sub_agent the session builds — a nested child's and a Firing's included.
	SubAgentsContext bool

	// serverFlagBound says the command being run registers the `--server` flag. Only the root
	// command does: `apogee headless` and `apogee probe` declare their own flag surface and take
	// the startup name from `APOGEE_SERVER` / `server:` alone. Exactly one thing reads it — the
	// startup refusal (selectStartupServer), which must offer a remedy the command printing it
	// actually has, since a flag the parser would reject is worse than no suggestion at all. It is
	// set beside the registration itself so the claim cannot drift away from the flag it describes.
	ServerFlagBound bool

	// startupEphemeral records that the server this session started on is the EPHEMERAL unnamed
	// entry a raw `--endpoint`/`APOGEE_ENDPOINT` override builds (ADR 0036 decision 6) rather than
	// an entry out of `servers:`. It is a fact about the invocation, not about the file, and it is
	// exactly what upstreamChoices needs to decide whether the switch list must synthesize a row
	// for the startup server: a configured startup is already IN the list, an ephemeral one is
	// nowhere. Resolved-not-flag-bound; ApplyConfig sets it.
	StartupEphemeral bool

	// StartupEntry is the SELECTED startup entry itself, held ONCE rather than flattened field by
	// field: the `servers:` entry this session starts on — or the ephemeral entry a raw
	// `--endpoint`/`APOGEE_ENDPOINT` override builds (ADR 0036 decision 6) — with every per-entry
	// fact the composition root reads off it exactly as the user wrote it: the launcher key
	// (`llama-launcher:`, ADR 0029 decision 4), the fan-out pin (`parallel-agents:`, ADR 0039), the
	// reply cap (`max-output-tokens:`, ADR 0046), the window pin and the working bound
	// (`context-window:`, `working-window:`, ADR 0045 decision 3), the reply share
	// (`response-reserve:`), the forced wire shape (`effort-dialect:`, ADR 0060 decision 3) and the
	// human's own `description:` of the box (ADR 0069). Each of those is a fact about the entry this
	// session starts ON rather than about the run — the width, the ceiling and the window belong to
	// the SLOT — so they travel together as the one shape the bind step takes (serverBinder.bind),
	// whether it binds the startup server or the one a human picked out of the list, and every
	// command in the composition root that needs the startup server's key resolves it from the
	// entry the same way a switch does (KeyResolver). The ephemeral override entry carries none of
	// them, which leaves an override run discovering, deriving and on the top-level keys.
	//
	// Resolved-not-flag-bound; ApplyConfig writes it LAST, after the alias fallback, so its Name is
	// what HostAlias is — the configured entry's own `name:`, or the endpoint-derived label the
	// ephemeral entry is called in the footer — and the endpoint, key source and model hint the
	// invocation overlays (the flag-bound fields above) are the entry's, not the file's. A pre-bound
	// start holds the zero entry, which names no source and answers "" without running anything.
	StartupEntry ServerEntry

	// prebound says this session starts with NO upstream bound, and why — the zero value being the
	// ordinary start, on the server selection determined. It is the one resolution outcome that
	// does not come out of ApplyConfig's write-back but out of its refusal: the root command
	// recognises StartupUndetermined and turns it into this value (ADR 0036 decisions 3 and 8),
	// while every other Driver returns the refusal and stops. runRoot reads it to decide whether to
	// construct the engine before the TUI starts or to hand the TUI the bind seam instead.
	Prebound domain.PreboundStart

	// editor is the resolved `editor:` key (ADR 0041), exactly as the user wrote it: the command line
	// an external edit is opened with, flags included (`code -w`). Loaded from the config file only,
	// like the servers list above; ApplyConfig sets it from the resolved settings. Empty ⇒ the key
	// names no editor, and the launch site walks the rest of the ladder ($VISUAL, $EDITOR, then the
	// OS default opener) — which is why nothing is substituted for emptiness here.
	Editor string

	// confineToWorkspace tunes Auto's blast radius (ADR 0012); default true. It is NOT a
	// flag — it is loaded from the GLOBAL config file only (a project config cannot loosen
	// it), so ApplyConfig sets it from the resolved settings. It is the EFFECTIVE value:
	// either an explicit `confine-to-workspace: false` or a Host acknowledgement naming this
	// machine resolves it to false (ADR 0012, amendment 2026-07-21).
	ConfineToWorkspace bool

	// unconfinedHosts is the Host acknowledgement list as configured — the machines recorded
	// as disposable (`unconfined-hosts:`). Global-config-file only, like the flag above;
	// ApplyConfig sets it from the resolved settings, having already collapsed a match for
	// THIS host into confineToWorkspace. It is carried so the session can report the list
	// back and extend it.
	UnconfinedHosts []UnconfinedHost

	// webSearchEndpoint is the config'd search backend for the web_search tool (P3.11),
	// loaded from the config file only (empty ⇒ the built-in DuckDuckGo default; "off"
	// disables the tool). ApplyConfig sets it from settings.
	WebSearchEndpoint string

	// useProjectSkills gates discovery of the workspace's bare skills/ folder and the Project
	// root's .claude/skills and .copilot/skills folders (default true), loaded from the config
	// file only. ApplyConfig sets it from the resolved settings.
	UseProjectSkills bool

	// useShippedSkills gates the skill source compiled into the binary (default true, config file
	// only) — the lowest-priority source, which every folder on disk shadows (ADR 0065 §4).
	// ApplyConfig sets it from the resolved settings; the composition roots fold it into the
	// skills.Sources they hand the Provider, sessions and Firings alike.
	UseShippedSkills bool

	// useDefaultPrompt allows the EMBEDDED default system prompt when nothing is configured
	// (default true, config file only) — the last rung of the resolution ladder (ADR 0064 §2).
	// ApplyConfig sets it from the resolved settings; the composition root hands it to
	// ResolveSystemPrompt beside the block above, which is where it is consulted or ignored.
	UseDefaultPrompt bool

	// autoCompact gates the automatic, budget-driven generative Compaction trigger (default true),
	// loaded from the config file only. ApplyConfig sets it from settings; runRoot folds it into
	// apogee.Config.Context.CompactionEnabled.
	AutoCompact bool

	// pruneToolResults gates stale-tool-result Pruning — collapsing the oldest, largest tool
	// results outside the recent window to one-line stubs when history outgrows its share of the
	// Budget (default true), loaded from the config file only. ApplyConfig sets it from settings;
	// the composition roots fold it into apogee.Config.Context.PruneToolResults, sessions and
	// Firings alike.
	PruneToolResults bool

	// The seven FLOOR GUARDS (ADR 0071), each default true and loaded from the config file only.
	// ApplyConfig sets them from the resolved settings; the composition root negates them into
	// apogee.Config.Floor's Disable… fields — this package states a guard POSITIVELY, the domain
	// states its absence, and that one negation is the whole of the translation.
	//
	// ToolUseEnforcer keeps the retry of a turn that narrated where the user asked for an action.
	ToolUseEnforcer bool

	// EmptyResponseRecovery keeps the retry of a reply carrying neither text nor a tool call.
	EmptyResponseRecovery bool

	// ToolCallRepair keeps the correction and retry of an unknown or malformed tool call.
	ToolCallRepair bool

	// ToolCallSalvage keeps the dispatch of a tool call a native-profile model wrote as JSON in
	// its text instead of on the wire.
	ToolCallSalvage bool

	// ToolLoopBreaker keeps the directive that answers a turn repeating the previous turn's calls
	// or closing an exact A-B-A-B alternation.
	ToolLoopBreaker bool

	// ToolResultCap keeps the trimming of older oversized tool results in the projected request.
	ToolResultCap bool

	// ReadCache keeps the cap on a re-read of a file unchanged since apogee last read it.
	ReadCache bool

	// ContextFillNotice switches on the engine's context-fill notice (ADR 0077): the advise line on
	// a tool result that tells the model how far its conversation has climbed toward automatic
	// Compaction, at the 50 / 75 / 90 rungs. NOT a Floor guard — it steers rather than corrects —
	// so it is default FALSE and loaded from the config file only; ApplyConfig sets it from the
	// resolved settings and the composition root hands it to apogee.Config.ContextFillNotice as is,
	// with no negation.
	ContextFillNotice bool

	// StableSystemMessage, GitToolsNeedRepo, EmptyRetryLadder, FirstWriteNudge,
	// ReasoningOffAfterStall and ReasoningOffUntilExchangeEnd are the six ship-off keys
	// (`stable-system-message`, `git-tools-need-repo`, `empty-retry-ladder`, `first-write-nudge`,
	// `reasoning-off-after-stall`, `reasoning-off-until-exchange-end`): model-facing switches above
	// the Floor, so each is default FALSE until a bench arm turns it on, loaded from the config file
	// or a settings row (no flag), and handed to the apogee.Config field of the same name as is.
	// Bypass takes each away at the engine's per-key accessor, not here. That is also where
	// ReasoningOffUntilExchangeEnd reads off while ReasoningOffAfterStall is off.
	StableSystemMessage          bool
	GitToolsNeedRepo             bool
	EmptyRetryLadder             bool
	FirstWriteNudge              bool
	ReasoningOffAfterStall       bool
	ReasoningOffUntilExchangeEnd bool

	// UndoSnapshots keeps the snapshot-backed undo store: the workspace imaged around each
	// exchange in a git object database of the session's own, so `/undo` survives a relaunch and
	// covers writes that never passed through apogee's write funnel (ADR 0074). Off leaves ADR
	// 0051's in-memory funnel journal, which is what a machine with no git runs anyway.
	UndoSnapshots bool

	// delegateMaxSteps bounds a CHILD agent's one Exchange, in Turns (default 80; 0 = unbounded),
	// loaded from the config file only. ApplyConfig sets it from settings; the composition root
	// folds it into apogee.Config.Delegation.MaxSteps. It never bounds the main loop, which is the
	// human's to stop.
	DelegateMaxSteps int

	// delegateFanOutRounds bounds how many delegations ONE reply may fan out, in rounds of the
	// server's parallel-agents width (default 2; 0 = no ceiling), loaded from the config file only.
	// ApplyConfig sets it from settings; the composition root folds it into
	// apogee.Config.Delegation.FanOutRounds. Calls past rounds × width are refused, never queued.
	DelegateFanOutRounds int

	// delegateMaxDepth bounds how deep delegation may nest (default 1: the session delegates,
	// its delegates do not; at least 1), loaded from the config file only. ApplyConfig sets it
	// from settings; the composition root folds it into apogee.Config.Delegation.MaxDepth.
	DelegateMaxDepth int

	// delegateMaxTokens bounds what a CHILD agent's one Exchange may SPEND, in cumulative prompt
	// tokens (default 20000000; 0 = unbounded), loaded from the config file only. ApplyConfig sets
	// it from settings; the composition root folds it into apogee.Config.Delegation.MaxTokens.
	DelegateMaxTokens int

	// delegateTimeout bounds how long a CHILD agent's one Exchange may run on the wall clock, from
	// its first request (default 2h; 0 = unbounded), loaded from the config file only and resolved
	// to a DURATION here, `ui.stall-after`'s posture. ApplyConfig sets it from settings; the
	// composition root folds it into apogee.Config.Delegation.Timeout.
	DelegateTimeout time.Duration

	// streamIdleTimeout bounds how long a streamed reply may stay SILENT — before its headers or
	// between two chunks — before the engine cuts it and re-sends the request (default 10m; 0 = the
	// stream waits for as long as the server takes), loaded from the config file only and resolved
	// to a DURATION here, delegate-timeout's posture. ApplyConfig sets it from settings; the
	// composition root folds it into apogee.Config.StreamIdleTimeout, whose zero DISABLES the cut —
	// so the default is folded in rather than left to the provider client.
	StreamIdleTimeout time.Duration

	// restreamBudget is how many times one Turn re-sends its request after a transient upstream
	// fault before the Turn fails (default 3; 0 = never re-stream), loaded from the config file
	// only, delegate-fanout-rounds's posture: a plain int here, because the loader lands the
	// default when the key is absent. ApplyConfig sets it from settings; the composition root folds
	// its ADDRESS into apogee.Config.RestreamBudget, whose nil keeps the engine's own default.
	RestreamBudget int

	// workflowRetries is how many times an engine-run Workflow restarts an item with a fresh child
	// (default 1; 0 = never), loaded from the config file only, delegate-fanout-rounds's posture:
	// the loader lands the default when the key is absent and refuses a negative count. The
	// composition root folds its ADDRESS into apogee.Config.Workflow.Retries, whose nil keeps the
	// engine's own default.
	WorkflowRetries int

	// workflowContinuations is how many times a capped Workflow child is continued within one
	// attempt (default 2; 0 = never), loaded from the config file only; folded as workflowRetries is.
	WorkflowContinuations int

	// workflowWake says whether a background workflow's end wakes the agent (ADR 0089; default on),
	// loaded from the config file's `on` | `off` only (ParseWorkflowWake); folded into
	// apogee.Config.Workflow.Wake as workflowRetries is.
	WorkflowWake bool

	// headlessMaxTurns is the Turn budget of one `apogee headless` run (default 0 = no budget),
	// resolved flag (`--max-turns`) over APOGEE_HEADLESS_MAX_TURNS over the file. Only headless reads
	// it: every other Driver resolves the key and hands it to nothing.
	HeadlessMaxTurns int

	// headlessMaxWallTime is the wall-clock budget of one `apogee headless` run (default 0 = no
	// budget), resolved to a DURATION here, delegate-timeout's posture, from `--max-wall-time` over
	// APOGEE_HEADLESS_MAX_WALL_TIME over the file. Only headless reads it, as headlessMaxTurns.
	HeadlessMaxWallTime time.Duration

	// serverStats gates the per-server stats store (ADR 0085): on, the Drivers record every
	// upstream HTTP attempt into ~/.apogee/server-stats.jsonl; off, that file is neither written
	// nor read. Loaded from the config file only (default true). The composition root opens or
	// stops the Driver's recorder from it, live on a `/settings` edit.
	ServerStats bool

	// promptRecall gates the stored half of Prompt recall: on, the TUI records every sent input into
	// this workspace's file under ~/.apogee/prompts/ and loads it at start-up; off, those files are
	// neither written nor read, and ↑ walks the running session's own inputs only. Loaded from the
	// config file only (default true); live on a `/settings` edit.
	PromptRecall bool

	// autoTitle gates the automatic session-naming call — the cosmetic out-of-band completion that
	// names a new Session record from its first prompt (default true), loaded from the config file
	// only. ApplyConfig sets it from settings; runRoot folds it into tui.Options.AutoTitle. It gates
	// only the AUTOMATIC firing: the GenerateTitle seam stays wired either way, so /rename can still
	// regenerate a title on demand when this is false.
	AutoTitle bool

	// rememberModel gates remembering the model choice (default true), loaded from the config file
	// only: with it on, an explicit model pick is written back into the session's `servers:` entry —
	// `model:` on a plain server, `launch-profile:` on a launcher-fronted one — and the interactive
	// TUI restores what was recorded at the next startup. ApplyConfig sets it from settings.
	RememberModel bool

	// UpdateCheck gates the interactive TUI's boot check for a newer published release (default
	// true, ADR 0097): one HEAD request to github.com per TUI start, async, its answer only ever a
	// notice on the startup box's version row. Read once at boot, so it is not live-editable. The
	// file sets it; APOGEE_NO_UPDATE_CHECK set to any non-empty value forces it off.
	UpdateCheck bool

	// mcpServers is the set of external MCP servers to connect on startup (P3.15), loaded from
	// the config file only (default-empty ⇒ MCP dormant). ApplyConfig sets it from settings.
	MCPServers []mcp.ServerConfig

	// reactions is the resolved global user-origin list (ADR 0076) — every Reaction the `reactions:`
	// block and the `hooks:` block it succeeds arm, BOTH lanes in one list, loaded from the config
	// file only (default-empty ⇒ nothing fires). One entry contributes one Reaction per action key
	// it spells, all under its id, so a Driver divides the list ([domain.LanesOf]) into the observe
	// lane its Runner fires and the sync lane its Agent runs. ApplyConfig sets it from settings, and
	// the TUI re-reads it in place when the file changes. A Project config's adopted reactions
	// (ADR 0104) follow the global ones, flagged Project.
	Reactions []domain.Reaction

	// toolsDisabled and toolsEnabled are the resolved GLOBAL roster deltas (ADR 0057) — the built-in
	// tools this config takes off the menu, and the ones it puts back on it. Loaded from the config
	// file only (default-empty ⇒ the whole roster the build offers). ApplyConfig sets them from
	// settings, having already reported any name that matches no tool and any name written under
	// both; runRoot folds ToolsDisabled into apogee.Config.DisabledTools, which the registry assembly
	// subtracts, so a disabled tool is neither offered to the model nor dispatchable.
	//
	// ToolsEnabled is the middle rung's ADD direction: a name here lifts a tool the build registers
	// default-off (domain.DefaultOffTool), so "I want this tool everywhere" never forces a catch-all
	// `model-profiles:` entry. A matching profile's own `tools:` axis outranks both, per tool.
	ToolsDisabled []string
	ToolsEnabled  []string

	// urlAllowHosts / urlDenyHosts are the resolved `url-safety:` host layer — the hosts the network
	// tools (web_fetch, http_request, web_search) may reach, and the hosts they may not. Loaded from
	// the config file only (default-empty ⇒ every host, subject to the guard's always-on SSRF floor),
	// like toolsDisabled above. ApplyConfig sets them from settings; the composition root builds the
	// network tools' security.URLGuard from them, where they can only ever TIGHTEN it — the floor is
	// not reachable from configuration at all.
	URLAllowHosts []string
	URLDenyHosts  []string

	// DangerousRules is the resolved `dangerous-rules:` key (ADR 0096 §6): what this configuration
	// adds to and removes from the dangerous-action guard's shipped ruleset. The composition root
	// merges it over the shipped set (security.MergeDangerousRules) and the engine builds its guard
	// from the result. File-only, no flag or env: a hostile invocation environment must not be able
	// to dissolve the floor.
	DangerousRules DangerousRuleSet

	// AllowRules is the resolved `allow:` key (ADR 0096 §2, §4): the effective Allow rules — the
	// global file's, live as written, then the Project config's the user adopted — each tagged with
	// its layer. The project rules still proposed or rejected grant nothing and are not here: they
	// are the [ProjectOffer] the layered loaders return beside the options, as are the Project
	// config's proposed and rejected `mcp-servers:` and `reactions:` entries. File-only, no flag or
	// env: a rule widens what runs unasked, so only the user's own answers build it.
	AllowRules AllowRules

	// BuiltInAllowRules keeps the Allow rules apogee ships (domain.BuiltInAllowRules, ADR 0115)
	// live: the `builtin-allow-rules` key, default true, global-only. AllowRules never carries them;
	// the composition root appends them to the installed set while this is true.
	BuiltInAllowRules bool

	// modelProfiles is the user's `model-profiles:` map (ADR 0044) — the Model profiles they keyed
	// by a pattern the model name contains — ordered by pattern, loaded from the config file only
	// (default-empty). ApplyConfig sets it from settings; the composition root matches the BOUND
	// model against it (profiles.Resolve, user entries first, then apogee's shipped shape table),
	// because which model is bound is not a fact this file holds.
	ModelProfiles []profiles.Entry

	// present is the resolved `present:` block (ADR 0019) — the presentation ladder's config:
	// auto-open, the command override, the opt-in that lets that command run on a model-named
	// document, and the doc server's port and advertised host. Loaded from
	// the config file only, like the blocks above. ApplyConfig sets it from the resolved settings;
	// runRoot turns it into this host's actual mechanisms (presentationRungs) and installs them on
	// the TUI bridge, which is what supplies Config.Presenter and registers present_document.
	Present PresentSettings

	// systemPrompt is the resolved system-prompt block (ADR 0023) — the global prompt (inline or
	// a file) and the per-model overrides. Loaded from the config file only, like present above.
	// ApplyConfig sets it from the resolved settings, having already refused the structural
	// defects; runRoot collapses it into the one template for THIS session's model
	// (ResolveSystemPrompt, after model resolution) and folds that into apogee.Config.SystemPrompt.
	SystemPrompt SystemPromptSettings

	// contextFiles is the RESOLVED workspace context-file name list (the `context-files:` block,
	// file-only like the system prompt above): the names looked for in the workspace root, in
	// inclusion order, or nil when the feature is off (`enable: false`, or an empty `names:`).
	// ApplyConfig sets it from the resolved settings, having already refused a name that cannot be
	// a workspace file; runRoot folds it straight into apogee.Config.ContextFiles, which the engine
	// reads at every session boundary.
	ContextFiles []string

	// ui is the resolved `ui:` block — one domain.UIPrefs, the value the block is from the file to
	// the wire, whose own parser (UIPrefs.Set) the `ui.*` registry rows land through. Loaded from
	// the config file only, like present above. ApplyConfig sets it from the resolved settings
	// (already validated against the styles this build knows); runRoot hands it whole to the
	// renderer as tui.Options.
	UI domain.UIPrefs

	// sessions is the resolved `sessions:` block — how old a saved session may get and how many may
	// stand before a startup sweep discards the rest. Loaded from the config file only, like ui
	// above, and already validated by ApplyConfig; both rules are off at their zero value, which is
	// a store that keeps everything.
	Sessions SessionSettings

	// cursorShape is the resolved `cursor-shape:` key — the shape the prompt's caret is drawn with,
	// as the user spelled it (empty ⇒ the renderer's default). Loaded from the config file only,
	// like ui above, and already validated by ApplyConfig; runRoot parses it into the renderer's
	// own tea.CursorShape for tui.Options.
	CursorShape string

	// tuiTrace and tuiDiag are the two hidden rendering-diagnostic flags (--tui-trace and
	// --tui-diag), each a file path and each empty by default. They are flag-only — there is
	// deliberately no config key and no environment variable, because a permanently-on trace is a
	// growing file nobody asked for; a diagnostic is something you turn on for one run. runRoot
	// hands both straight to tui.Options, which owns what they mean.
	TUITrace string
	TUIDiag  string

	// overrides records which HIGHER-precedence source beat the config file for a key this run,
	// keyed by registry path (`mode` → SourceFlag when --mode was given, `model` → SourceEnv when
	// APOGEE_MODEL was set). It is the one resolution fact the resolved values above cannot carry:
	// precedence collapses the layers into a single value, and the /settings pane has to mark a row
	// whose value this run is not taking from the file. ApplyConfig fills it (overrideSources);
	// absent from the map ⇒ a config file or the built-in default, which is the majority of keys —
	// and which of those is what [Options.SourceOf] reads off GlobalKeys and ProjectKeys.
	Overrides map[string]Source

	// GlobalConfigOnly says this resolution reads the global config alone and takes no Project
	// config layer (ADR 0096). Not flag-bound: a Driver sets it before ApplyConfig — the daemon
	// does for its startup resolution, since a Firing's workspace is not the one the daemon starts
	// in, and layers each Firing's own Project config over it ([OverlayProjectLayer]). False ⇒ the
	// layer is read from the workspace's Project root, which is what every interactive and one-shot
	// command wants.
	GlobalConfigOnly bool

	// Files is the config source this resolution read ([Files]): the global file and the Project
	// root whose project file it layered. ApplyConfig records it on every return, so a later reader
	// of the same session ([Files.Reread], [Options.ConfigFiles]) asks the same files rather than
	// walking to a root again — a `.apogee/` or `git init` that appears below that root mid-session
	// cannot move, drop or add the layer. Not flag-bound: set before ApplyConfig, it is reused in
	// place of a fresh walk; the zero value ⇒ resolved from ConfigDir, Workspace and
	// GlobalConfigOnly, which is what the startup pass and every one-shot command want.
	Files Files

	// ProjectKeys records which keys the Project config layer contributed to this run, keyed by
	// registry path: a project-param key the project file states, and a tighten-only list the
	// project file added entries to that the global file does not carry. Resolution collapses the
	// layers into one value, so this is how a surface tells that a value is not the global file's
	// alone — a /settings commit of a tighten-only list holding project entries would write them
	// into the global file. ApplyConfig fills it; empty when no project layer was read.
	ProjectKeys map[string]bool

	// GlobalKeys records which keys the global config file states, keyed by registry path: a key
	// written with a value, whatever that value is (a bare `key:` states nothing). It is the fact
	// that splits a value the file supplies from the built-in default below it — the two read
	// alike once resolved — so a /settings row can say `global` or `default` ([Options.SourceOf]).
	// ApplyConfig fills it, like Overrides; empty when there is no global file, and left empty by
	// the live block re-reads (LoadFileConfig, LoadLayeredConfig), which project values, not rows.
	GlobalKeys map[string]bool
}

// Clone is the one deep copy of an Options: o with every list and map it carries copied, at every
// depth, so what comes back shares no backing storage with o. A type that carries collections of
// its own copies them in its own Clone; this method only calls those and copies the flat lists and
// maps. Nil stays nil wherever o had nil. Interface and func fields (a Reaction's Handler, an
// adoption Pin) are shared by design. A collection added to Options has to be copied here or in its
// type.
func (o Options) Clone() Options {
	o.Servers = slices.Clone(o.Servers)
	o.UnconfinedHosts = slices.Clone(o.UnconfinedHosts)
	o.MCPServers = cloneEach(o.MCPServers, mcp.ServerConfig.Clone)
	o.Reactions = cloneEach(o.Reactions, domain.Reaction.Clone)
	o.ToolsDisabled = slices.Clone(o.ToolsDisabled)
	o.ToolsEnabled = slices.Clone(o.ToolsEnabled)
	o.URLAllowHosts = slices.Clone(o.URLAllowHosts)
	o.URLDenyHosts = slices.Clone(o.URLDenyHosts)
	o.DangerousRules = o.DangerousRules.Clone()
	o.AllowRules = o.AllowRules.Clone()
	o.ModelProfiles = cloneEach(o.ModelProfiles, profiles.Entry.Clone)
	o.SystemPrompt = o.SystemPrompt.Clone()
	o.ContextFiles = slices.Clone(o.ContextFiles)
	o.Sessions = o.Sessions.Clone()
	o.Overrides = maps.Clone(o.Overrides)
	o.ProjectKeys = maps.Clone(o.ProjectKeys)
	o.GlobalKeys = maps.Clone(o.GlobalKeys)
	return o
}

// cloneEach copies list element by element through clone, so elements that carry collections of
// their own come back deep-copied too. A nil list stays nil.
func cloneEach[T any](list []T, clone func(T) T) []T {
	if list == nil {
		return nil
	}
	out := make([]T, len(list))
	for i, element := range list {
		out[i] = clone(element)
	}
	return out
}

// DangerousRuleSet is the `dangerous-rules:` key resolved, split by the source each half came from,
// because MergeDangerousRules (internal/security) trusts the two files differently. Add and Remove
// are the global file's: it may add rules — a same-id add redefining the shipped rule — and remove
// shipped rules by id. ProjectAdd is the Project config's `add:` alone, carried apart from the
// layered merge so it reaches the seam as a project add: it may only add, and a same-id add stands
// only beside the rule it tightens, at a strictly higher tier. A project `remove:` never gets this
// far (layer.go drops it with a notice). The zero value adds and removes nothing — the shipped set.
type DangerousRuleSet struct {
	Add        []domain.DangerousRule
	Remove     []string
	ProjectAdd []domain.DangerousRule
}

// Clone returns s with each of its three lists copied, so the copy shares no backing array with s.
// A nil list stays nil.
func (s DangerousRuleSet) Clone() DangerousRuleSet {
	s.Add = slices.Clone(s.Add)
	s.Remove = slices.Clone(s.Remove)
	s.ProjectAdd = slices.Clone(s.ProjectAdd)
	return s
}

// The two words `workflow-wake:` takes (ADR 0089). They are words rather than a YAML bool because
// the key names a behaviour — the agent is woken, or it is not — and the file should say which.
const (
	WorkflowWakeOn  = "on"
	WorkflowWakeOff = "off"
)

// DefaultCurrency is the label an absent `currency:` key resolves to.
const DefaultCurrency = "USD"

// maxCurrencyRunes bounds the `currency:` label: it is printed beside every amount, on a footer
// that gives up segments by width, so a label longer than a short code or symbol is a sentence
// rather than a currency.
const maxCurrencyRunes = 16

// ParseCurrency admits the file's spelling of `currency:` as the label it prints: trimmed, not
// empty, at most maxCurrencyRunes runes and free of control characters, since the label lands on a
// terminal row as written. It is a label and nothing more — any word or symbol passes (`EUR`,
// `€`, `credits`), because apogee converts nothing and checks no ISO table.
func ParseCurrency(value string) (string, error) {
	label := strings.TrimSpace(value)
	switch {
	case label == "":
		return "", errors.New("apogee: invalid currency: it is empty — give the label your servers' " +
			"price: rates are stated in, for example USD or EUR, or remove the key, which is " +
			DefaultCurrency)
	case utf8.RuneCountInString(label) > maxCurrencyRunes:
		return "", fmt.Errorf("apogee: invalid currency: %q is longer than %d characters — give a "+
			"short label such as USD, EUR or €, or remove the key, which is %s",
			label, maxCurrencyRunes, DefaultCurrency)
	case strings.ContainsFunc(label, unicode.IsControl):
		return "", fmt.Errorf("apogee: invalid currency: %q carries a control character — give a "+
			"printable label such as USD, EUR or €, or remove the key, which is %s",
			label, DefaultCurrency)
	}
	return label, nil
}

// ParseWorkflowWake resolves the file's spelling of `workflow-wake:` into the switch it names,
// refusing any word outside the two — `true` and `false` included, since a YAML bool is not how the
// key is spelled. The EMPTY string is the key left out and resolves to on, the default.
func ParseWorkflowWake(value string) (bool, error) {
	switch value {
	case "", WorkflowWakeOn:
		return true, nil
	case WorkflowWakeOff:
		return false, nil
	}
	return false, fmt.Errorf("apogee: invalid workflow-wake: %q — it takes %q (a background "+
		"workflow's end wakes the agent) or %q (its note waits for your next message)",
		value, WorkflowWakeOn, WorkflowWakeOff)
}

// workflowWakeValue spells the switch the way the file does.
func workflowWakeValue(wake bool) string {
	if wake {
		return WorkflowWakeOn
	}
	return WorkflowWakeOff
}

// The two words `sub-agents-context:` takes. They are words rather than a YAML bool for
// workflow-wake's reason: the key names a behaviour — sub_agent offers `context`, or it does not —
// and the file should say which.
const (
	SubAgentsContextOn  = "on"
	SubAgentsContextOff = "off"
)

// ParseSubAgentsContext resolves the file's spelling of `sub-agents-context:` into the switch it
// names, refusing any word outside the two — `true` and `false` included, since a YAML bool is not
// how the key is spelled. The EMPTY string is the key left out and resolves to off, the default.
func ParseSubAgentsContext(value string) (bool, error) {
	switch value {
	case "", SubAgentsContextOff:
		return false, nil
	case SubAgentsContextOn:
		return true, nil
	}
	return false, fmt.Errorf("apogee: invalid sub-agents-context: %q — it takes %q (sub_agent offers "+
		"the context argument) or %q (it does not)", value, SubAgentsContextOn, SubAgentsContextOff)
}

// subAgentsContextValue spells the switch the way the file does.
func subAgentsContextValue(offered bool) string {
	if offered {
		return SubAgentsContextOn
	}
	return SubAgentsContextOff
}

// SubAgentsChoice is who gets to pick the server a delegation runs on (ADR 0069) — the `fixed` |
// `model` vocabulary of the root `sub-agents-choice:` key, as a type of its own so a seam taking the
// answer cannot be handed any other string. It is a string underneath because that is what the file
// spells and what the registry row offers; the two values below are the whole vocabulary.
type SubAgentsChoice string

const (
	// SubAgentsChoiceFixed leaves the seat to the `sub-agents-server:` key alone — the behaviour of
	// every session before this key existed, and what an absent key resolves to.
	SubAgentsChoiceFixed SubAgentsChoice = "fixed"
	// SubAgentsChoiceModel lets the top-level model name a seat per delegation (`run_on`), with the
	// key above as the default it falls back to.
	SubAgentsChoiceModel SubAgentsChoice = "model"
)

// ParseSubAgentsChoice resolves the file's spelling of `sub-agents-choice:` into the typed value,
// refusing any word outside the two. The EMPTY string is not a defect and not a third state: it is
// the key left out — and the reset a settings surface commits — so it resolves to
// [SubAgentsChoiceFixed], the behaviour every session had before the key existed.
//
// The refusal spells both words and says what each one does, because the value is a choice between
// two named behaviours rather than a magnitude or a name this process could look up: only saying
// what would have worked tells a typo apart from a misunderstanding.
func ParseSubAgentsChoice(value string) (SubAgentsChoice, error) {
	switch choice := SubAgentsChoice(value); choice {
	case "":
		return SubAgentsChoiceFixed, nil
	case SubAgentsChoiceFixed, SubAgentsChoiceModel:
		return choice, nil
	}
	return "", fmt.Errorf("apogee: invalid sub-agents-choice: %q — it takes %q (the sub-agents-server: "+
		"key alone picks where a delegation runs) or %q (the top-level model may say run_on per "+
		"delegation)", value, SubAgentsChoiceFixed, SubAgentsChoiceModel)
}
