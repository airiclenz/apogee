package tools

import (
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/security"
)

// HostTools carries the host-supplied configuration the network and host-delegate tools need
// but the workspace-scoped file tools do not: the url-safety guard (with its default-on SSRF
// floor) for the network tools, the configured web-search endpoint (empty ⇒ the built-in
// DuckDuckGo default; "off" disables the tool), the Asker delegate (nil ⇒ ask_user is NOT
// registered, so the model is never offered a question it cannot have answered), the
// Presenter delegate (nil ⇒ present_document is NOT registered, so a headless host never
// offers the model a document-showing affordance nobody can honour — ADR 0019), and the
// SkillLookup catalog (nil ⇒ load_skill is NOT registered — ADR 0065). It is the
// seam NewDefaultRegistryWithHost threads from Config so the registry stays the single place
// the default tool set is assembled (P3.11).
type HostTools struct {
	URLGuard          security.URLGuard
	WebSearchEndpoint string
	Asker             domain.Asker
	Presenter         domain.Presenter

	// SkillLookup is the catalog the load_skill tool searches on the model's behalf (ADR 0065 §6);
	// nil ⇒ load_skill is NOT registered, so a Driver with no skill catalog never offers the model
	// a door onto nothing — the same graceful degradation a nil Asker gives ask_user.
	//
	// It carries no knowledge of what a skill IS into this package: the seam is a query in and an
	// answer out (domain.SkillLookup), and the host decides what backs it (ADR 0031 — engine seams
	// stay driver-agnostic).
	SkillLookup domain.SkillLookup

	// Disabled names the built-in tools this host must NOT offer — the global `tools.disabled:`
	// key. A named tool is left OUT of the assembled set entirely, which is both halves of the
	// switch in one act: the model is never offered it, and a call naming it resolves against
	// nothing, so the loop refuses it as an unknown tool. Empty/nil ⇒ the whole roster, which is
	// the default and byte-identical to the set built before this field existed.
	//
	// A name matching no built-in tool is simply ignored here. Reporting it is the HOST's job
	// (KnownToolNames is what it checks against): a registry assembly has nowhere to put a
	// warning, and a roster the user is pruning must not be able to stop a session from starting.
	//
	// It is the GLOBAL rung of the roster precedence ladder — profile > global > build default
	// (ADR 0057) — so it is the default word on a tool rather than the last one: a name in
	// ProfileRoster.Enabled puts back what this list drops.
	Disabled []string

	// Enabled names the built-in tools this host must offer even though the BUILD leaves them out
	// of the default menu — the global `tools.enabled:` key, the lift a tool registered default-off
	// (domain.DefaultOffTool) needs. Empty/nil ⇒ nothing is lifted, which leaves the four tools of
	// the Console family — console_open, console_send, console_read, console_close — registered and
	// unoffered: they are the first built-ins to ship default-off (ADR 0059 §3, on ADR 0057's build
	// rung), so naming one here is what this key is for.
	//
	// It is the enable direction of the same GLOBAL rung Disabled spells, so a name in BOTH lists
	// is a conflict DISABLED wins — fail closed. Like an unknown name, that conflict is the HOST's
	// to report (RosterConflicts is the query it asks); the assembly builds a roster either way.
	Enabled []string

	// ProfileRoster is the matched Model profile's `tools:` axis — the delta pair that makes the
	// roster per-model (ADR 0057). It is the MOST SPECIFIC rung of the ladder, so a name here is
	// the last word on that tool in either direction: a profile `enabled:` entry lifts a globally
	// disabled or default-off tool, a profile `disabled:` entry turns off what global allows. A
	// zero delta ⇒ this rung says nothing and the global lists and the build default decide.
	ProfileRoster domain.ToolRosterDelta

	// ReadMounts are the read-only trees the READ tools resolve a path over beside the workspace:
	// Roots, the extra disk roots; Scratch, the session's live scratch dir as announced; Virtual,
	// the trees mounted under a NAME rather than a host path (`shipped:`). The contract — read-only
	// (copy_file takes it for its SOURCE alone), absolute paths only, each func evaluated live once
	// per call, zero ⇒ workspace-only — is domain.ReadMounts'. It is one field so no read tool can be
	// wired with one kind of mount and without the others.
	ReadMounts ReadMounts

	// SecretEnvVars names environment variables the EXECUTION tools (terminal, python_exec,
	// run_tests) must drop from the environment they hand a subprocess, on top of apogee's own
	// credential names, which are always dropped. It is the host's list of the variables its
	// configured key sources read (`api-key-env:`, ADR 0047): a key the operator exported into the
	// shell apogee was started from would otherwise be inherited by every child whose contents the
	// MODEL chose. Empty/nil ⇒ the fixed scrub alone, byte-identical to the behaviour before this
	// field existed.
	//
	// The names arrive as plain strings rather than as config types because internal/config imports
	// THIS package, so the dependency cannot point back; they are compared case-insensitively
	// (isSecretEnv), and a name matching nothing in the environment is simply not there to drop.
	SecretEnvVars []string

	// SecretEnv is the same scrub as the live holder a running session widens (domain.SecretEnv,
	// ADR 0104 §12). Set, it outranks SecretEnvVars, and the execution tools read it at every call,
	// so a name added mid-session is dropped from the next child with no rebuild; nil ⇒
	// SecretEnvVars, fixed for the tools' life.
	SecretEnv *domain.SecretEnv

	// SecretValues reads the engine's secret value set — the resolved values output redaction
	// replaces with "[redacted]" — and is called per use, never once at assembly, so a value the
	// session gained after the tools were built is in the next call's set. It is the host's
	// domain.Config.SecretValues feed (HostToolsOf), which the Agent binds after this struct is
	// composed. nil ⇒ no values: a tool that checks its text against the set checks nothing.
	SecretValues func() []string

	// SubAgentSeatChoice offers the model the `run_on` argument on sub_agent, and on fan_out where a
	// roster lifts it (ADR 0087 D9) — the host's `sub-agents-choice: model` gate (ADR 0069). False
	// is the default and the whole of `sub-agents-choice: fixed`: the plain variant is registered
	// and the schema is byte-identical to the one built before seat choice existed, so a model that
	// cannot pick a seat is never told about one.
	//
	// It shapes the tool this build carries rather than whether it carries it, which is why it is
	// not a roster delta: sub_agent is offered either way, and the two variants differ only in the
	// argument published. Where the choice IS offered, the seat is still resolved by the engine —
	// this flag decides what the model may ASK for, never where the child ends up.
	SubAgentSeatChoice bool

	// SubAgentContext offers the model the `context` argument on sub_agent — the host's
	// `sub-agents-context: on` gate. False is the default and the whole of `off`: the schema is the
	// one built before the argument existed, and a `context` a call carries anyway is ignored. Like
	// SubAgentSeatChoice it shapes the tool this build carries, never whether it carries it; unlike
	// it, the argument survives into a child's roster (ChildRoster), so a
	// nested delegation is offered it too.
	SubAgentContext bool

	// OffersBackground is the Driver's opt-in to background Workflows (ADR 0089 D1, D4): true only
	// where a conversation goes on while a workflow runs and something can wake the agent when it
	// ends — the TUI, or an embedder that set domain.Config.OffersBackground on the engine's own
	// roster. A headless run and a daemon firing leave it false, as does the engine's default
	// roster when that field is unset: with no conversation to go on, a workflow there blocks.
	// False withholds the pair whatever the roster says — fan_out publishes no `background`, and
	// the workflow control tool is not offered (backedTools) — because the switch and the tool that
	// controls what it starts travel together. True lets the roster decide: `background` and the
	// tool appear exactly where a configuration rung lifts `workflow`.
	//
	// It is a Driver's policy, and it reaches this struct as HostToolsOf's argument rather than
	// from the Config it reads: the composition root passes its own value, and the engine's default
	// roster passes Config.OffersBackground — the one door an embedder has onto it, since the
	// engine reads no config file of its own (ADR 0031). Like SubAgentSeatChoice it shapes the set
	// a build carries, so a Driver that rebuilds its set carries it forward.
	OffersBackground bool
}

// NewDefaultRegistry assembles the built-in tool set — the read/write/list/grep base
// (P1.4), the file-editing family (P3.7), and the execution tools (P3.8) — each scoped to
// root, into a domain.ToolRegistry. It is the seam the engine uses to give an Agent its
// default tools (the loop's dispatch wires it in P1.2); an embedder can equally build a
// registry by hand and Register its own.
//
// It wires the network/host tools (P3.11) with a zero HostTools: the network tools run with
// the default URLGuard (SSRF floor on, no extra allow/deny), web_search uses its built-in
// DuckDuckGo default, and ask_user (nil Asker) and present_document (nil Presenter) are
// omitted. NewDefaultRegistryWithHost is the variant the composition root uses to thread the
// host's url-safety policy, search endpoint, Asker, and Presenter.
//
// Registration cannot fail here: the names are distinct and non-empty, the only
// conditions Register rejects.
func NewDefaultRegistry(root string) *domain.ToolRegistry {
	return NewDefaultRegistryWithHost(root, HostTools{})
}

// NewDefaultRegistryWithHost assembles the built-in tool set scoped to root, threading the
// host-supplied url-safety guard, web-search endpoint, Asker, and Presenter into the network
// and host-delegate tools (P3.11, ADR 0019). ask_user is registered only when host.Asker is
// non-nil and present_document only when host.Presenter is (graceful degradation — a host
// with no question or presentation delegate never exposes the matching tool).
func NewDefaultRegistryWithHost(root string, host HostTools) *domain.ToolRegistry {
	registry := domain.NewToolRegistry()
	for _, tool := range DefaultToolsWithHost(root, host) {
		_ = registry.Register(tool)
	}
	return registry
}

// HostToolsOf composes the HostTools a Config implies — the ONE translation from what the host put
// on domain.Config into the tool assembly's own configuration, shared by the engine's default roster
// (internal/agent: both gates false, offersBackground from Config.OffersBackground) and the composition
// root's MCP-aware assembly (cmd/apogee).
// It is one function rather than a literal in each of those places because a field added to
// HostTools that only one composer filled is how a configured URL deny, credential scrub or read
// root silently stopped applying on the other path (TestHostToolsOfFillsEveryHostField pins every
// field non-zero for a Config that sets everything it reads).
//
// Field by field: the url-safety guard the network tools filter through is built from
// Config.URLAllowHosts / URLDenyHosts (`url-safety:`) through security.NewURLGuard, so its
// default-on SSRF floor applies in ALL modes — an app-level guard independent of OS confinement that
// configuration can only tighten; empty lists ⇒ the zero guard. It is deliberately NOT seeded from
// ConfineNetworkAllow: that is the confinement box's CIDR list for a confined SUBPROCESS, a different
// concept from the in-process tools' host allow/deny, and conflating them would silently restrict the
// network tools to the confinement list. The web-search endpoint (empty ⇒ web_search's built-in
// DuckDuckGo default; "off" disables it), the Asker, Presenter and SkillLookup delegates (each nil
// ⇒ its tool is not offered — ADR 0019, ADR 0065) and the read-only mounts (Config.ReadMounts —
// carried as funcs, never evaluated here, so WHICH dirs are mounted stays the host's live
// question) are handed through verbatim. The roster ladder's two
// configuration rungs ride Config too: the GLOBAL `tools.disabled:` / `tools.enabled:` lists and,
// most specific, the bound model's profile axis — the third axis of the one Model profile the
// composition root already resolved, on Config.Profile so it cannot drift from the other two (ADR
// 0057); reporting an unknown name or a same-scope conflict is the host's job (KnownToolNames,
// RosterConflicts), never a refusal to build. SecretEnvVars is the caller-named half of the
// execution tools' credential scrub (`api-key-env:`, ADR 0047); empty ⇒ apogee's own alone.
// SecretValues is Config.SecretValues' read, carried as a func and never called here, so the set
// the tools see is the one the Agent binds later and builds per use; no feed ⇒ nil.
//
// seatChoice, subAgentContext and offersBackground are the three Driver policies this composer takes
// from its caller rather than from cfg: `sub-agents-choice:` shapes the sub_agent and fan_out schemas
// this build publishes (ADR 0069), `sub-agents-context:` decides whether sub_agent publishes
// `context`, and whether the Driver offers background Workflows decides fan_out's `background` and
// the workflow tool (ADR 0089 D1). The engine reads no config of its own (ADR 0031), so it passes
// false for the two gates and the embedder's Config.OffersBackground opt-in for offersBackground
// (false unless set), while the composition root passes its own values (offersBackground true for
// the TUI alone).
func HostToolsOf(cfg domain.Config, seatChoice, subAgentContext, offersBackground bool) HostTools {
	return HostTools{
		URLGuard:           security.NewURLGuard(cfg.URLAllowHosts, cfg.URLDenyHosts),
		WebSearchEndpoint:  cfg.WebSearchEndpoint,
		Asker:              cfg.Asker,
		Presenter:          cfg.Presenter,
		SkillLookup:        cfg.SkillLookup,
		Disabled:           cfg.DisabledTools,
		Enabled:            cfg.EnabledTools,
		ProfileRoster:      cfg.Profile.Tools,
		ReadMounts:         cfg.ReadMounts,
		SecretEnvVars:      cfg.SecretEnvVars,
		SecretEnv:          cfg.SecretEnv,
		SecretValues:       secretValuesFeed(cfg.SecretValues),
		SubAgentSeatChoice: seatChoice,
		SubAgentContext:    subAgentContext,
		OffersBackground:   offersBackground,
	}
}

// DefaultTools returns the built-in tools scoped to root, in menu order. It is exposed
// so a caller can register a subset, or add them to a registry that already holds
// host-supplied tools. find_files sits beside grep in the base set — the two halves of
// discovery, by NAME and by CONTENT — and is read-only like it. The file-editing family
// (P3.7) follows the base set, closed since 2026-08-10 by the file-operation trio (copy_file,
// move_file and delete_file — the same family's move- and remove-bytes-that-exist half); the write
// tools among them (find-replace, edit_existing_file, copy_file, move_file, delete_file) carry the
// workspaceScopedWriter marker so the dispatch disposition path-bounds rather than confines
// them (ADR 0012 D1).
// The execution tools (P3.8 — terminal, python_exec) and the git tools (P3.9 —
// git_branch, git_commit, git_diff_range, joined 2026-08-10 by git_status and git_log and
// 2026-09-15 by git_show) follow; they are SubprocessTools the
// disposition confines in Auto (or gates when confinement is unavailable), not
// workspace-scoped writers — except the read set: git_diff_range, git_status, git_log and
// git_show declare ReadOnly() and carry the readOnlySubprocess marker (readonly_subprocess.go), which
// classifies them RO-subproc, so they take the read-only row in every mode — offered and run in
// Plan, unconfined in Auto — while their subprocess marker still drives the execution
// mechanics. The
// diagnostics tool (P3.10) closes the file/exec set: a read-only SubprocessTool that checks
// Go in-process (plus optional go vet) and degrades gracefully for other languages, joined
// 2026-08-10 by run_tests — the same verification question asked of the whole project rather
// than of one file, a write-capable SubprocessTool on terminal's disposition whose result is a
// condensed verdict rather than the runner's log. The
// network/host tools (P3.11) and the sub_agent recursion point (P3.13) follow; sub_agent
// carries NO disposition marker — dispatch special-cases it as the recursion point that
// drives a nested Agent, never a leaf tool (ADR 0013).
func DefaultTools(root string) []domain.Tool {
	return DefaultToolsWithHost(root, HostTools{})
}

// DefaultToolsWithHost returns the built-in tools scoped to root, in menu order, with the
// network/host tools (P3.11) configured from host. The network tools (web_fetch,
// http_request, web_search) are ExternalEffectTools of kind network — the disposition
// auto-runs them in Auto (url-filtered) and routes them through ExternalEffects for the
// bench; they carry NO workspaceScopedWriter marker (they are not Apogee's own writes) and
// are NOT SubprocessTools (in-process net/http). ask_user is appended only when host.Asker
// is set (a nil Asker omits it — graceful), and is ReadOnly (it runs in Plan, mode-independent
// through the Asker). present_document (ADR 0019) closes the menu on the same terms: appended
// only when host.Presenter is set, ReadOnly and mode-independent through the Presenter, and
// no more an ExternalEffectTool than ask_user is — showing the user a document they already
// own is not a non-forkable remote effect. load_skill (ADR 0065) joins them on the same terms:
// appended only when host.SkillLookup is set, ReadOnly (fetching prompt text writes nothing) and
// no ExternalEffectTool either — the catalog it searches is in this process.
//
// host.ReadMounts — the disk roots, the scratch root and the virtual mounts, as ONE value — is
// threaded into the four read-only file tools (read_file, list_dir, grep, find_files), into
// present_document (a document under a read mount may be shown — 2026-09-15) and — since
// 2026-08-12, for its SOURCE alone — into copy_file, each of which resolves an ABSOLUTE path over
// those roots (or a mount reference over those mounts) when the workspace refuses it; a zero
// ReadMounts leaves them workspace-only. Nothing else receives it, and no WRITE widens: copy_file's
// destination, like every other write and execution tool, stays workspace-fenced — see the field's
// contract.
//
// host.SecretEnvVars — or the live host.SecretEnv that outranks it — is threaded into the
// EXECUTION tools (terminal, python_exec, run_tests, console_open) — the only tools that hand a
// subprocess the operator's inherited environment — where it joins apogee's own credential names
// in the scrub each of them applies at every call; nil leaves that scrub exactly as it was. Nothing else receives it: the git and Go-toolchain subprocesses take an allowlist
// instead, which no configured name can widen.
//
// The roster ladder is applied LAST, to the assembled menu (EffectiveRoster): the build's own
// default-off declarations, then host.Disabled / host.Enabled, then host.ProfileRoster subtract
// from and add back to the set this build offers, rather than deciding per tool whether to
// construct it — so a tool's presence stays one line in builtinTools and its availability one list
// in the user's config. A same-scope conflict is dropped here for the same reason an unknown name
// is: an assembly has nowhere to put a warning (RosterConflicts is the host's query).
func DefaultToolsWithHost(root string, host HostTools) []domain.Tool {
	kept, _ := EffectiveRoster(host.backedTools(builtinTools(root, host)), host.rosterDeltas())
	return kept
}

// builtinTools returns every tool this BUILD carries, scoped to root and configured from host, in
// menu order and before any roster delta — a tool registered default-off included, and the three
// host-delegate tools included whether or not host backs them. It is the rung the ladder starts
// from: DefaultToolsWithHost drops the unbacked delegates and applies the deltas to it, and
// KnownToolNames reads its names off it, so a default-off or unbacked tool is still a name apogee
// knows while nothing offers it.
func builtinTools(root string, host HostTools) []domain.Tool {
	return builtinToolsWith(root, host, defaultExecHost())
}

// builtinToolsWith is builtinTools with the execHost the execution tools are built on supplied —
// the five that launch a program for the model (terminal, python_exec, diagnostics, run_tests,
// console_open), console_send (which types into a Console with the host's Enter key and its
// confinement rule), the six git tools and the two file operations that stage through git
// (move_file, delete_file): ONE host, built once here and handed to each, so the operating system
// every one of them resolves and launches through is the same value — which is what lets a test
// hand all of them a host carrying fakes.
func builtinToolsWith(root string, host HostTools, h execHost) []domain.Tool {
	mounts := host.ReadMounts
	// background is the one gate sub_agent's and fan_out's `background` arguments share (ADR 0089
	// D1, ADR 0094 D1): the Driver offers background workflows, and a configuration rung lifts the
	// workflow tool that checks on and stops them.
	background := host.OffersBackground && host.rosterDeltas().lifts(WorkflowToolName)
	// offer is the one delegation offer both recursion tools are built from: sub_agent publishes
	// `run_on` under the seat-choice gate, `context` under the `sub-agents-context` gate and
	// `background` under fan_out's (ADR 0094 D1); fan_out publishes `run_on` under the same
	// seat-choice gate and `background` only where the workflow tool is offered (ADR 0089). With
	// none of them set both are the plain variants every other session sees.
	offer := DelegationOffer{
		SubAgent: SubAgentOptions{
			SeatChoice: host.SubAgentSeatChoice,
			Background: background,
			Context:    host.SubAgentContext,
		},
		FanOut: FanOutOptions{
			SeatChoice: host.SubAgentSeatChoice,
			Background: background,
		},
	}
	// secrets is the one scrub holder the four tools that hand a child the inherited environment
	// share, so a widening reaches all of them at once.
	secrets := host.secretEnv()
	// The four tools that write file content share the engine's secret value set feed, so each
	// refuses a write of the redaction marker over a secret the file holds (markerGuard). Their
	// constructors stay root-only: a tool built anywhere else carries no guard and checks nothing.
	marker := markerGuard(host.SecretValues)
	writeFile := NewWriteFile(root)
	writeFile.marker = marker
	singleFindReplace := NewSingleFindReplace(root)
	singleFindReplace.marker = marker
	multiFindReplace := NewMultiFindReplace(root)
	multiFindReplace.marker = marker
	editExistingFile := NewEditExistingFile(root)
	editExistingFile.marker = marker
	return []domain.Tool{
		NewReadFile(root, mounts),
		writeFile,
		NewListDir(root, mounts),
		NewGrep(root, mounts),
		NewFindFiles(root, mounts),
		singleFindReplace,
		multiFindReplace,
		editExistingFile,
		NewViewDiff(root),
		NewCopyFile(root, mounts),
		newMoveFile(root, h),
		newDeleteFile(root, h),
		newTerminal(root, secrets, h),
		newPythonExec(root, secrets, h),
		newGitBranch(root, h),
		newGitCommit(root, h),
		newGitDiffRange(root, h),
		newGitStatus(root, h),
		newGitLog(root, h),
		newGitShow(root, h),
		newDiagnostics(root, h),
		newRunTests(root, secrets, h),
		NewWebFetch(host.URLGuard),
		NewHTTPRequest(host.URLGuard),
		NewWebSearch(host.URLGuard, host.WebSearchEndpoint),
		// sub_agent, in the variant the delegation offer above names.
		NewSubAgentWith(offer.SubAgent),
		// fan_out (ADR 0087) is registered DEFAULT-OFF beside the recursion point it spawns through,
		// so it reaches no default menu; its variant is the offer's too.
		NewFanOutWith(offer.FanOut),
		// workflow (ADR 0089 D4) is the control over what fan_out's and sub_agent's `background`
		// starts: DEFAULT-OFF like fan_out, built whoever the host is (so KnownToolNames spells it),
		// and dropped by backedTools where the Driver offers no background workflows.
		NewWorkflow(),
		// task_list (ADR 0072) is the last DEFAULT-ON slot: it holds the model's own checklist as
		// engine state, so it is offered to every model and `tools.disabled:` is what turns it off.
		NewTaskList(),
		// The Console family (ADR 0059) sits last because it is the first family registered
		// DEFAULT-OFF: nothing here reaches a default menu, so its place in build order costs no
		// model a slot, and a roster that lifts it appends it after the tools every model gets.
		newConsoleOpen(root, secrets, h),
		newConsoleSend(h),
		NewConsoleRead(),
		NewConsoleClose(),
		// The three host-delegate tools close the build whether or not this host backs them: a nil
		// delegate is a legal constructor input, and leaving an unbacked tool OUT is the composed
		// menu's business (backedTools), not the build's — so this rung is the whole build and
		// KnownToolNames reads it unfiltered.
		NewLoadSkill(host.SkillLookup),
		NewAskUser(host.Asker),
		NewPresentDocument(root, mounts, host.Presenter),
	}
}

// backedTools drops from all the host-delegate tools this host leaves without a delegate — the
// graceful-degradation half of HostTools' contract: no Asker ⇒ no ask_user, no Presenter ⇒ no
// present_document (ADR 0019), no SkillLookup ⇒ no load_skill (ADR 0065), and a Driver that offers
// no background workflows ⇒ no workflow tool (ADR 0089 D1) — so the model is never offered a door
// nothing behind it can answer for. It runs before the roster ladder, so no `tools.enabled:` entry
// can bring back a tool dropped here. It is a step of its own, between the build and
// the roster ladder, rather than a condition inside builtinTools, so that the build rung stays the
// whole build (KnownToolNames must list these three names whoever the host is). Menu order is kept.
func (h HostTools) backedTools(all []domain.Tool) []domain.Tool {
	kept := make([]domain.Tool, 0, len(all))
	for _, tool := range all {
		switch tool.(type) {
		case *LoadSkill:
			if h.SkillLookup == nil {
				continue
			}
		case *AskUser:
			if h.Asker == nil {
				continue
			}
		case *PresentDocument:
			if h.Presenter == nil {
				continue
			}
		case *Workflow:
			if !h.OffersBackground {
				continue
			}
		}
		kept = append(kept, tool)
	}
	return kept
}

// rosterDeltas reads the two CONFIGURATION rungs of the ladder off HostTools: the global lists the
// host folds in from `tools.disabled:`/`tools.enabled:`, and the matched Model profile's axis.
func (h HostTools) rosterDeltas() RosterDeltas {
	return RosterDeltas{
		Global:  domain.ToolRosterDelta{Disabled: h.Disabled, Enabled: h.Enabled},
		Profile: h.ProfileRoster,
	}
}

// secretValuesFeed is HostTools.SecretValues for the feed a Config carries: the feed's own read,
// or nil when the Config carries none, so "no feed" stays a nil func a tool can test for.
func secretValuesFeed(feed *domain.SecretValues) func() []string {
	if feed == nil {
		return nil
	}
	return feed.Values
}

// secretEnv is the scrub holder the execution tools read per call: the live SecretEnv when the
// host set one, else a holder over the fixed SecretEnvVars.
func (h HostTools) secretEnv() *domain.SecretEnv {
	if h.SecretEnv != nil {
		return h.SecretEnv
	}
	return domain.NewSecretEnv(h.SecretEnvVars)
}

// RosterDeltas carries the two CONFIGURATION rungs of the roster precedence ladder — the global
// `tools.disabled:`/`tools.enabled:` lists and the matched Model profile's `tools:` axis (ADR
// 0057). The third rung, the build default, travels with the tool itself as its DefaultOffTool
// declaration rather than in this struct. The zero value is no deltas at all: the roster the build
// offers, unchanged.
type RosterDeltas struct {
	// Global is the host-wide rung (domain.Config.DisabledTools / EnabledTools). It overrides a
	// tool's build default and is itself overridden, per tool, by Profile.
	Global domain.ToolRosterDelta

	// Profile is the matched Model profile's roster axis — the most specific rung, so a name here
	// is the last word on that tool whichever direction it points.
	Profile domain.ToolRosterDelta
}

// RosterScope names the rung a conflict was found in, so the host's one-line NOTICE can say which
// list the user has to fix.
type RosterScope string

const (
	// RosterScopeGlobal is the global `tools.disabled:` / `tools.enabled:` pair.
	RosterScopeGlobal RosterScope = "global"
	// RosterScopeProfile is the matched Model profile's `tools:` axis.
	RosterScopeProfile RosterScope = "profile"
)

// RosterConflict reports ONE tool named in BOTH directions of ONE scope — `disabled:` and
// `enabled:` of the same rung, which cannot both be honoured. Disabled wins (fail closed) and the
// conflict is handed back to the caller, because that is the only layer that can tell the user:
// neither a registry assembly nor a rebind may refuse a session over a roster the user is editing
// (ADR 0057).
type RosterConflict struct {
	// Scope is the rung whose two lists disagree.
	Scope RosterScope
	// Tool is the offending name, trimmed as the ladder compares it.
	Tool string
}

// EffectiveRoster answers the whole roster question in one pure pass: which of the tools in all a
// host actually offers, given the ladder profile > global > build default (ADR 0057). It starts
// from the BUILD default — every tool except those registered default-off (domain.IsDefaultOff) —
// then lets the global lists override that per tool, then the profile lists override those, so the
// most specific word about a tool wins in either direction. Within ONE scope a name in both lists
// resolves to DISABLED and is returned as a RosterConflict for the caller to report.
//
// Menu order is preserved and nothing is reordered or constructed: the ladder only subtracts from
// and adds back to the set it is given. When it drops nothing it returns the very slice it was
// given, so the default roster — no deltas, no default-off tool — costs nothing. A name matching
// no tool matches nothing; reporting the typo is the caller's job (KnownToolNames).
//
// It applies to the DEFAULT tool set only. An injected domain.Config.Tools is the host's own
// assembly, taken exactly as given (ADR 0001), and never reaches this function.
//
// Names are trimmed before they are compared, because the lists reach here from YAML sequences a
// human wrote: a stray space around a name is a spelling of that name, not a different tool.
func EffectiveRoster(all []domain.Tool, deltas RosterDeltas) ([]domain.Tool, []RosterConflict) {
	conflicts := RosterConflicts(deltas)
	verdict := rosterVerdicts(deltas)

	kept := make([]domain.Tool, 0, len(all))
	for _, tool := range all {
		on, named := verdict[tool.Name()]
		if !named {
			on = !domain.IsDefaultOff(tool)
		}
		if on {
			kept = append(kept, tool)
		}
	}
	if len(kept) == len(all) {
		return all, conflicts
	}
	return kept, conflicts
}

// rosterVerdicts returns one verdict per NAMED tool, written in ladder order: enabled first and
// disabled second within a scope (so disabled wins the same-scope tie), global before profile (so
// the profile has the last word). A tool no list names is absent and keeps its build default.
func rosterVerdicts(deltas RosterDeltas) map[string]bool {
	verdict := make(map[string]bool)
	for _, scope := range []domain.ToolRosterDelta{deltas.Global, deltas.Profile} {
		for _, name := range trimmedNames(scope.Enabled) {
			verdict[name] = true
		}
		for _, name := range trimmedNames(scope.Disabled) {
			verdict[name] = false
		}
	}
	return verdict
}

// lifts reports whether the ladder puts name ON the menu for a tool the build registers
// DEFAULT-OFF — the answer EffectiveRoster would give that tool, asked by name. It lets one tool's
// published schema depend on whether another default-off tool is offered (fan_out's `background`
// on the workflow tool) without constructing the other tool first.
func (d RosterDeltas) lifts(name string) bool {
	return rosterVerdicts(d)[name]
}

// RosterConflicts returns every tool named in both directions of one scope, global rung first and
// within a rung in the order `disabled:` spells them — a deterministic line for the host's NOTICE.
// It is the query the config layer asks at load time, before any tool exists to compose: the rule
// that disabled wins a same-scope tie lives here alone, so the notice and the roster cannot drift.
// No conflicts ⇒ nil.
func RosterConflicts(deltas RosterDeltas) []RosterConflict {
	scopes := []struct {
		scope RosterScope
		delta domain.ToolRosterDelta
	}{
		{RosterScopeGlobal, deltas.Global},
		{RosterScopeProfile, deltas.Profile},
	}
	var conflicts []RosterConflict
	for _, s := range scopes {
		enabled := make(map[string]bool, len(s.delta.Enabled))
		for _, name := range trimmedNames(s.delta.Enabled) {
			enabled[name] = true
		}
		seen := make(map[string]bool, len(enabled))
		for _, name := range trimmedNames(s.delta.Disabled) {
			if enabled[name] && !seen[name] {
				seen[name] = true
				conflicts = append(conflicts, RosterConflict{Scope: s.scope, Tool: name})
			}
		}
	}
	return conflicts
}

// trimmedNames returns the roster list with each name trimmed and the empty ones dropped: an empty
// YAML item names no tool, and letting it through would make two blank lines look like a conflict.
func trimmedNames(names []string) []string {
	trimmed := make([]string, 0, len(names))
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" {
			trimmed = append(trimmed, name)
		}
	}
	return trimmed
}

// KnownToolNames returns the name of every tool this BUILD carries, in menu order. It is the
// catalogue a host checks a configured roster entry against — `tools.disabled:`, `tools.enabled:`
// and a profile's `tools:` axis alike — so a misspelled name is reported to the user instead of
// silently disabling nothing.
//
// It reads the build rung rather than the composed menu, so a tool registered default-off is still
// a name apogee knows: `tools.enabled:` exists precisely to name one, and must never be told its
// only valid entry is a typo.
//
// The three host-delegate tools are included by CONSTRUCTION rather than by composition: a nil
// Asker, Presenter or SkillLookup leaves them out of a registry (graceful degradation, backedTools),
// but builtinTools constructs them regardless, so their names are still names apogee knows — the
// answer is a fact about the build, not about one Driver's wiring, and it is derived from the one
// list rather than appended by hand. TestKnownToolNamesCoversTheComposedSet pins it to the assembly
// above.
func KnownToolNames() []string {
	all := builtinTools("", HostTools{})
	names := make([]string, 0, len(all))
	for _, tool := range all {
		names = append(names, tool.Name())
	}
	return names
}
