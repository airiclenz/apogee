package domain

import (
	"context"
	"os/exec"
	"path/filepath"
)

// ----------------------------------------------------------------------------
// Confinement (ADR 0012, supersedes ADR 0004 — confinement attaches to blast radius;
// see docs/design/confinement-execution-contract.md §2 for the execution contract)
// ----------------------------------------------------------------------------
//
// The Confiner interface and its value types live in domain (resolving TDD §6.1):
// the root re-exports them as aliases so the interface stays public (the host injects
// it via Config) while its definition sits where both the loop and the backends
// (internal/platform) see it without importing root (ADR 0010).

// Confiner is the OS-level confinement facility for the unbounded subprocess surface
// (ADR 0012). The interface is PUBLIC because the host injects it via Config; the
// backends (seatbelt / landlock / user + mount namespaces through bwrap where landlock is
// absent / a restricted low-integrity Windows token) live in internal/platform.
//
// Granularity is the single, all-OS subprocess (Linux landlock applied to the child
// after fork, before execve, or bwrap wrapping the child in its own namespaces; macOS
// sandbox-exec wrapping the child). There is no
// in-process per-thread confinement — Apogee's own in-process writes are
// path-safety-bounded instead (ADR 0012's blast-radius split).
type Confiner interface {
	// Capabilities reports what this backend can actually enforce, here and now —
	// probed once at construction, never optimistic (confinement-execution-contract
	// §5). A kernel without landlock and without bwrap, or a macOS without sandbox-exec,
	// reports {false, false} — and says why in ConfinementCaps.Unavailable — so the
	// dispatch disposition gates the subprocess surface rather than confining it.
	Capabilities() ConfinementCaps

	// Confine prepares cmd to execute confined to box, then RETURNS — it does not run
	// cmd (confinement-execution-contract §2.2). It rewrites cmd to launch under the
	// host OS confinement facility (macOS: exec under sandbox-exec -p <profile>; Linux:
	// interpose the landlock re-exec wrapper, or launch under bwrap where landlock is
	// absent; Windows: hand CreateProcessAsUser a
	// restricted low-integrity token, leaving the argv untouched — ADR 0020) and sets
	// cmd.SysProcAttr so the caller's process-group kill reaches the wrapped child, or,
	// on Windows, so the child starts under that token. The caller has already wired
	// Stdin/Stdout/Stderr/Dir/Env and afterwards invokes cmd.Run()/Output(). The PARENT
	// process is never restricted.
	//
	// Confine is only invoked when Capabilities() reports box is enforceable on this
	// host (the disposition checks caps first, §4). ErrConfinementUnavailable is the
	// runtime safety net: a backend that finds it cannot establish the box returns it,
	// and the caller falls back to Approval ("confine if you can, gate if you can't").
	Confine(ctx context.Context, box ConfinementBox, cmd *exec.Cmd) error
}

// ConfinementCaps is the capability matrix a Confiner reports (ADR 0012 — extensible
// beyond the two enforcement bits).
type ConfinementCaps struct {
	FSWrite       bool
	NetworkEgress bool

	// Residuals names the accesses this backend knowingly cannot fence on this host while
	// the matching enforcement bit is true, each named by its syscall; empty when both
	// fences are complete. Two classes ride here: WRITE-class residuals, open while FSWrite
	// is true — truncate(2) at landlock ABI 1-2, and the same-user spawning services a confined
	// command can still reach (ResidualUnixEgress, ResidualMachLookup below; ADR 0112) — and
	// the NETWORK-EGRESS-class residual, open inside a network-deny box while NetworkEgress is
	// true (ResidualUDPEgress below). Capability honesty (confinement-execution-contract §5): a
	// backend that leaves an access open says so rather than reporting a fence it does not
	// have. It is disclosure only — AutoEligible reads FSWrite alone, so a residual of
	// either class never blocks Auto, it only gets said. probe.CapabilityLine words every
	// token; probe.ResidualNotice is write-class only and filters the network one out.
	Residuals []string

	// Unavailable is the PROSE disclosure of WHY FSWrite is false — one short sentence naming
	// the reason this backend cannot fence on this host ("landlock ABI 0: ENOSYS", "bwrap not
	// found in /usr/bin, ..."); empty whenever FSWrite is true, and empty too on the backends that cannot
	// fence and have no sentence to offer (the no-backend stub every OS without a real
	// facility gets, a macOS without sandbox-exec, and a Windows token backend the session
	// has already closed). An empty sentence is therefore NOT the absence of a reason — Cause
	// below is set wherever FSWrite is false, including in exactly those cells, and is what a
	// caller reads to tell the reasons apart. It is the other half of capability honesty
	// (contract §5): a backend that cannot fence says so AND says why, so the user diagnosing
	// a gating Auto is told which host fact to change. It is disclosure only — AutoEligible reads FSWrite alone and never
	// this.
	Unavailable string

	// Cause is the MACHINE-readable half of the same disclosure: one enumerated token naming
	// why FSWrite is false, so a caller can tell a probe that ran out of time from a backend
	// that was never here without matching on Unavailable's prose. Every site returning caps
	// that cannot fence sets one — including the three whose sentence is empty — and it is
	// empty exactly when FSWrite is true. Disclosure only, like the sentence: AutoEligible
	// never reads it.
	Cause ConfinementCause
}

// ConfinementCause is the typed reason a Confiner cannot fence on this host: a small closed
// set, because the callers that branch on it are answering "is this host incapable, or merely
// slow?" rather than rendering prose (ConfinementCaps.Unavailable is what gets rendered). The
// empty value means no incapacity — the backend fences — so no member of the set may be "".
type ConfinementCause string

const (
	// CauseBackendAbsent is the facility itself not being available here: no bwrap in a trusted
	// system directory (one found only on PATH counts as absent — it is never run), a kernel
	// whose landlock syscall answers ENOSYS or whose LSM was left out of the boot line, a macOS
	// without sandbox-exec, a Windows token that would not mint or has been handed back at
	// shutdown, and every OS that has no real backend compiled in at all. Nothing ran
	// and refused — there was nothing to run.
	CauseBackendAbsent ConfinementCause = "backend-absent"

	// CauseProbeTimedOut is a construction probe that started and did not finish inside its
	// budget. It says nothing about whether the host CAN fence: a cold, loaded box that took
	// too long to answer lands here, which is why it must be distinguishable from an absent
	// backend rather than collapsing into it.
	CauseProbeTimedOut ConfinementCause = "probe-timed-out"

	// CauseLaunchRefused is a construction probe that ran and was REFUSED — the launcher
	// started and exited non-zero, typically a kernel or a seccomp profile denying it the
	// namespaces. The host answered; the answer was no.
	CauseLaunchRefused ConfinementCause = "launch-refused"
)

// The residual tokens internal/platform discloses and internal/probe words and filters,
// spelled once here so the two name ONE definition rather than two that drift apart. They
// fall in two classes (ADR 0112). ResidualUDPEgress is NETWORK-EGRESS-class: below landlock
// ABI 10 a landlock network-deny box fences TCP connect and nothing else, so a box asked to
// deny the network says it still lets datagrams through (confinement-execution-contract §5).
// ResidualUnixEgress and ResidualMachLookup are WRITE-class: each reaches a same-user service
// that runs code for whoever asks it, which is a write outside the box however the request
// travels, so they are disclosed beside truncate(2) rather than beside the network token.
const (
	// ResidualUDPEgress is the datagram egress a network-deny box leaves open where landlock
	// is below ABI 10: from ABI 4 to ABI 9 landlock's network rights cover TCP only. From ABI
	// 10 a network-deny box handles the UDP bind and connect/send rights too, so it refuses a
	// confined datagram and a UDP bind alike and the token is not disclosed. bwrap's unshared
	// net namespace is a total cut rather than a per-protocol one, so it never discloses it.
	ResidualUDPEgress = "connect(2) UDP"

	// ResidualUnixEgress is the AF_UNIX connect the fence leaves open: a pathname socket the
	// box can still reach, or an abstract one, is connectable whatever the network setting,
	// and a same-user service listening on one (tmux, the user bus's systemd-run, docker)
	// can run a command outside the fence on the caller's behalf. Write-class (ADR 0112).
	ResidualUnixEgress = "connect(2) AF_UNIX"

	// ResidualMachLookup is the launchd/Mach service lookup seatbelt leaves open: a confined
	// command can still reach a same-user Mach service that runs code for its caller
	// (`launchctl submit`, `osascript`), outside the fence. Write-class (ADR 0112).
	ResidualMachLookup = "mach-lookup"
)

// AutoEligible reports whether these capabilities can fence Auto's subprocess surface. Under
// ADR 0012 the network is open by default, so that takes filesystem-write confinement ONLY
// (was FSWrite && NetworkEgress under ADR 0004). NetworkEgress is still reported and
// matters only when a user opts back into network-deny via box.NetworkAllow. It does not
// gate interactive Auto: agent construction refuses Auto only for a nil Confiner, and a
// host without fs-confinement gates each subprocess call through Approval instead. Only
// unattended Auto (headless runs, Schedule Firings) is refused on false
// (confinement-execution-contract §5).
func (c ConfinementCaps) AutoEligible() bool { return c.FSWrite }

// ConfinementBox is the confinement policy for a run. Default = workspace-write-only
// + network OPEN (ADR 0012). NetworkAllow is an optional TIGHTENING list an embedder sets
// (Config.ConfineNetworkAllow; no config key spells it): empty leaves the network open;
// non-empty opts the box into network-deny.
type ConfinementBox struct {
	WorkspaceRoot string
	WritablePaths []string
	NetworkAllow  []string // embedder-set tightening; empty = network open (ADR 0012)
	// ScratchDir is the session scratch dir the box already lists among WritablePaths, named on
	// its own so a confined spawn can point the toolchain's temp and cache variables (TMPDIR,
	// GOCACHE, XDG_CACHE_HOME, … — subprocess.ScratchEnv) beneath it. Empty when the session has
	// no scratch dir, in which case nothing is seeded and the child's environment is left alone.
	ScratchDir string
	// UnixSockets is the pathname-unix-socket closure a backend computes for this box in the
	// parent at Confine time and carries to the confined child inside the encoded box (ADR 0112):
	// the child must not re-read it from its own environment, whose TMPDIR is the scratch dir.
	// Callers leave it zero — Config.ConfinementBox never sets it — and a zero value closes
	// nothing.
	UnixSockets UnixSocketClosure
}

// NetworkOpen reports whether the box's policy leaves the network open: no embedder-set
// tightening list, so a confined call reaches the network as an unconfined one would (ADR 0012).
// The terminal tool's escalation variant reads it to say so (ADR 0113 D3, amended 2026-12-12).
func (b ConfinementBox) NetworkOpen() bool {
	return len(b.NetworkAllow) == 0
}

// UnixSocketClosure names the pathname unix sockets a confined connect(2) must not reach, as a
// backend planned them for one box (ADR 0112). Closed holds canonical paths closed whole — the
// user runtime dir(s) and the system container sockets; Reopened holds the agent sockets
// beneath a Closed path that stay reachable (ssh-agent's, gpg-agent's). Every path is canonical
// and existed when it was planned.
type UnixSocketClosure struct {
	Closed   []string
	Reopened []string
}

// ConfinementBox is the full box this Config declares: the workspace root a subprocess is fenced
// to, the extra writable paths a confined toolchain needs — plus the session's ScratchDir when one
// is set, which also rides on the box's own ScratchDir field so a confined spawn can seed the
// toolchain's temp and cache dirs beneath it — and the embedder-set network tightening list
// (confinement-execution-contract §7). It is the single place those Confine* fields (and
// ScratchDir) are folded into a box, so a new call site can no longer open a silent confinement
// hole by forgetting one of them. The returned slices
// alias Config's — except WritablePaths when a ScratchDir is folded in, which is then a fresh
// slice so the append can never scribble on the host's ConfineWritablePaths backing array; either
// way the box is read-only policy, never mutated by its readers. A caller that wants a
// deliberately NARROWER box calls this and then clears the field it does not want, keeping the
// divergence visible in one line — today a recipe's script stage in Plan mode, fenced to its
// workflow folder alone (internal/agent's planScriptBox, ADR 0012 amendment 2026-09-27); the
// retired `library` row's exec fence, built in internal/agent's deriveDeps, was the one before
// it and retired with it (ADR 0071).
func (c Config) ConfinementBox() ConfinementBox {
	writable := c.ConfineWritablePaths
	if c.ScratchDir != "" {
		writable = append(append(make([]string, 0, len(c.ConfineWritablePaths)+1),
			c.ConfineWritablePaths...), c.ScratchDir)
	}
	return ConfinementBox{
		WorkspaceRoot: c.WorkspaceDir,
		WritablePaths: writable,
		NetworkAllow:  c.ConfineNetworkAllow,
		ScratchDir:    c.ScratchDir,
	}
}

// Confinement is the handle a subprocess tool uses to confine the *exec.Cmd it builds:
// the Confiner backend plus the box to confine to. The dispatch disposition installs it
// into the Execute context (WithConfinement) for a subprocess tool the Auto disposition
// chose to run confined; the tool retrieves it (ConfinementFromContext) and calls
// Confine on its cmd before running it. Keeping the handle on the context — rather than
// in domain.Tool.Execute's signature — preserves the open Tool extension point (ADR 0002)
// while giving the subprocess tools (P3.8) exactly the contract's tool-builds-and-runs-
// the-cmd model (confinement-execution-contract §2.2).
type Confinement struct {
	Confiner Confiner
	Box      ConfinementBox
	// ReadGitConfig is the host-side git config read the spawner runs before a confined child
	// starts, to learn which credential helpers that child's git would run. Every production
	// handle is built by the Agent, which binds its gitexec Host's reader
	// (gitexec.Host.ChildConfigReader). nil means no read: the spawner reads no git config and
	// adds no credential override. A test sets it to stub the read per handle rather than
	// swapping a package var other tests also read.
	ReadGitConfig GitConfigReader
}

// GitConfigReader runs `git <args>` host-side — outside the box, never through the subprocess
// funnel — in dir, with environ as its whole environment, and returns what git printed on
// stdout. Any error (no git, a refused git, a non-zero exit, a cancelled ctx) means "nothing was
// read", and the caller applies nothing on the strength of it.
type GitConfigReader func(ctx context.Context, dir string, environ []string, args []string) ([]byte, error)

// confinementCtxKey is the unexported context key under which a Confinement handle rides.
type confinementCtxKey struct{}

// WithConfinement returns a context carrying conf, so a subprocess tool's Execute can
// retrieve the Confiner + box to confine the command it launches. The dispatch
// disposition calls this only when it has decided to run a subprocess tool confined.
func WithConfinement(ctx context.Context, conf Confinement) context.Context {
	return context.WithValue(ctx, confinementCtxKey{}, conf)
}

// WithoutConfinement returns a context on which no Confinement handle is visible, whatever
// its parents carry: it shadows the key with a nil value, so ConfinementFromContext's type
// assertion reports ok == false while cancellation and every other value still flow from
// ctx. The dispatch derives apogee's own bookkeeping context from it — the pre-image
// snapshot, the tree-mutation floor — because that git is never the model's command and
// must not run inside the call's box (executeRun installs the handle before executeTool
// runs, so "take the ctx before the handle goes on" is no longer a point in the chain).
func WithoutConfinement(ctx context.Context) context.Context {
	return context.WithValue(ctx, confinementCtxKey{}, nil)
}

// ConfinementFromContext returns the Confinement handle installed by WithConfinement and
// whether one is present. ok is false when the call is not running under a confinement
// disposition (every mode other than Auto/confine-on for a subprocess tool), in which
// case the tool runs its command unconfined — the disposition has already ensured that
// path is only reached where unconfined execution is the intended outcome.
func ConfinementFromContext(ctx context.Context) (Confinement, bool) {
	conf, ok := ctx.Value(confinementCtxKey{}).(Confinement)
	return conf, ok
}

// SubprocessPermit is the hook-time counterpart of Confinement: the token a HOOK must find on
// its context before it may spawn a subprocess at all (docs/design/confinement-execution-contract.md
// §10). A hook runs outside the per-call Resolution — no verdict, no Approval, no audit trip — so
// the permit carries the ladder's answer to it instead, in three states:
//
//   - ABSENT (the default, and what a bare context yields): the holder may NOT spawn a subprocess.
//     Which contexts carry one is the MINTING SITE's row rather than this type's, and the engine
//     has ONE such site: a USER-ORIGIN SYNC reaction's permit is minted in EVERY mode
//     (syncPermitCtx), because its command is the user's own configuration rather than anything
//     the model chose, and it is withheld only where the box it would have to run inside cannot be
//     built at all. No cascade installs one — the post-response cascade's Auto-only row was
//     retired 2026-09-15 (no shipped Reaction spawns at that Moment), so every handler a cascade
//     runs reads absent.
//   - PRESENT with a nil Confinement: run UNFENCED — the confine-to-workspace:false "I am the
//     sandbox" opt-in, mirroring resolveLadderAuto's unfenced row.
//   - PRESENT carrying a Confinement: confine the cmd to that box first (Confiner.Confine), and
//     skip the spawn entirely if the box cannot be established. Never fall back to unfenced.
//
// Absence means REFUSAL here, while an absent Confinement handle in ConfinementFromContext means
// "run unconfined". The asymmetry is deliberate: a tool reads its handle only after dispatch has
// already resolved a verdict for that call, so the missing handle records a decision that was
// taken; no such resolution runs ahead of a hook, so a missing permit records that nobody ever
// authorised the spawn.
type SubprocessPermit struct {
	// Confinement, when non-nil, is the box the permitted subprocess must be confined to before
	// it runs. Nil means the permit authorises an unfenced spawn.
	Confinement *Confinement
}

// subprocessPermitCtxKey is the unexported context key under which a SubprocessPermit rides.
type subprocessPermitCtxKey struct{}

// WithSubprocessPermit returns a context carrying p, authorising the hooks that run under it to
// spawn a subprocess on the terms p describes. Only the engine installs it, and only at the one
// site whose own row permits execution: a user-origin sync reaction in every mode (syncPermitCtx,
// internal/agent/dispatch.go).
func WithSubprocessPermit(ctx context.Context, p SubprocessPermit) context.Context {
	return context.WithValue(ctx, subprocessPermitCtxKey{}, p)
}

// SubprocessPermitFromContext returns the SubprocessPermit installed by WithSubprocessPermit and
// whether one is present. ok is false on any context nobody granted a permit on — including a bare
// context.Background() — and a hook that reads false must not spawn a subprocess. The rule is
// enforced at the one door a hook spawns through: tools.RunHookSubprocess reads this first and
// refuses, before anything is resolved or started, on a context where ok is false.
func SubprocessPermitFromContext(ctx context.Context) (SubprocessPermit, bool) {
	p, ok := ctx.Value(subprocessPermitCtxKey{}).(SubprocessPermit)
	return p, ok
}

// WriteEscapePermit is the write-time counterpart of SubprocessPermit (ADR 0049): the token the
// shared write funnel must find on its context before an in-process write may land OUTSIDE the
// workspace fence. It authorises exactly ONE resolved absolute path — the `writeTarget.Real` the
// approval pane disclosed — for the duration of ONE tool execution, and nothing else:
//
//   - ABSENT (the default, and what a bare context yields): the workspace fence ALONE governs the
//     write — today's behaviour, byte-for-byte, for every call nobody granted an escape to.
//   - PRESENT: the write argument re-resolves and may land only on an exact match with Real,
//     written through an os.Root pinned at that target's parent with the final component
//     non-following. Any divergence is an error, never a write.
//
// Only the engine mints it, and only where the ladder has already answered for this call: an
// approved WS-write-out Gate, the Auto + confine-to-workspace:false run verdict, and a target
// inside the box's declared writable paths (docs/design/confinement-execution-contract.md §4). A
// denied or refused call never carries one. The permit is a bound, not a widening: it names a
// single target rather than opening a directory, and it grants no read that the fence refuses.
type WriteEscapePermit struct {
	// Real is the resolved absolute path this permit authorises — the one the human was shown.
	// Empty means the permit authorises nothing: WriteEscapePermitFrom reports it absent.
	Real string
}

// Names reports whether resolved — an already-resolved absolute path, the output of the same
// resolution dispatch classified the write with — is exactly the path this permit authorises. It
// is the whole of what a permit decides: one path, compared clean-for-clean, and an empty permit
// names nothing, so a bare or revoked permit can never answer yes. The fence asks it after
// re-resolving the argument (security.Fence.Governs); the permit itself never resolves, because
// what it was minted from is already the real path the approval pane showed.
func (p WriteEscapePermit) Names(resolved string) bool {
	return p.Real != "" && filepath.Clean(resolved) == filepath.Clean(p.Real)
}

// writeEscapePermitCtxKey is the unexported context key under which a WriteEscapePermit rides.
type writeEscapePermitCtxKey struct{}

// WithWriteEscapePermit returns a context carrying p, authorising the tool execution that runs
// under it to write to p.Real outside the workspace fence. Installing a permit whose Real is empty
// REVOKES any permit an outer context granted — the value still rides, so an inner scope can never
// inherit an escape it was not itself granted.
func WithWriteEscapePermit(ctx context.Context, p WriteEscapePermit) context.Context {
	return context.WithValue(ctx, writeEscapePermitCtxKey{}, p)
}

// WriteEscapePermitFrom returns the WriteEscapePermit installed by WithWriteEscapePermit and
// whether one authorises anything. ok is false on any context nobody granted a permit on —
// including a bare context.Background() — and false too for a permit with an empty Real, so an
// unset target can never read as an escape. A caller that reads false applies the workspace fence
// alone.
func WriteEscapePermitFrom(ctx context.Context) (WriteEscapePermit, bool) {
	p, ok := ctx.Value(writeEscapePermitCtxKey{}).(WriteEscapePermit)
	if !ok || p.Real == "" {
		return WriteEscapePermit{}, false
	}
	return p, true
}

// ruleAnsweredCtxKey is the unexported context key under which the rule-answered marker rides.
type ruleAnsweredCtxKey struct{}

// WithRuleAnswered returns a context marking the tool execution that runs under it as cleared by
// an Allow rule rather than by a human (ADR 0096 §3). Only the engine installs it, and only where
// a rule answered the call's gate: a human approval, a remembered allow-for-session and the
// forced runtime-demote gate never carry it, since a rule answers none of them. A tool reads the
// marker to withhold what the pure matcher that cleared the call cannot see.
func WithRuleAnswered(ctx context.Context) context.Context {
	return context.WithValue(ctx, ruleAnsweredCtxKey{}, true)
}

// RuleAnswered reports whether ctx carries the marker WithRuleAnswered installs. It is false on
// any context nobody marked — including a bare context.Background() — so an unmarked call keeps
// whatever a human-approved call gets.
func RuleAnswered(ctx context.Context) bool {
	marked, _ := ctx.Value(ruleAnsweredCtxKey{}).(bool)
	return marked
}

// builtInRuleAnsweredCtxKey is the unexported context key under which the built-in-rule marker
// rides.
type builtInRuleAnsweredCtxKey struct{}

// WithBuiltInRuleAnswered returns a context marking the tool execution that runs under it as
// cleared by a built-in Allow rule (AllowRuleBuiltIn, ADR 0115) — a rule apogee ships rather than
// one the user wrote. Only the engine installs it, beside WithRuleAnswered, and only where a
// covering rule has layer AllowRuleBuiltIn. A tool reads it to run the line it answered under the
// hardened environment that rule's narrow match was cut for.
func WithBuiltInRuleAnswered(ctx context.Context) context.Context {
	return context.WithValue(ctx, builtInRuleAnsweredCtxKey{}, true)
}

// BuiltInRuleAnswered reports whether ctx carries the marker WithBuiltInRuleAnswered installs. It
// is false on any context nobody marked, so a call a user or project rule answered, or a human
// approved, keeps its ordinary environment.
func BuiltInRuleAnswered(ctx context.Context) bool {
	marked, _ := ctx.Value(builtInRuleAnsweredCtxKey{}).(bool)
	return marked
}
