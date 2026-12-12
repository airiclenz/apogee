package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitconfigkeys"
	"github.com/airiclenz/apogee/internal/gitlogin"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/subprocess"
)

// maxSubprocessOutputBytes caps the combined stdout+stderr a subprocess call surfaces to the
// model — a noisy command cannot flood the context window. It is the core's ceiling under this
// package's own name, so the Console family's separate truncation (console_common.go) is measured
// against the very same number the funnel enforces rather than a second copy of it.
const maxSubprocessOutputBytes = subprocess.MaxSubprocessOutputBytes

// apogeeSecretEnvVars names the environment variables that carry apogee's OWN credentials. A
// subprocess launched for the MODEL — a shell command line, a Python snippet — has no business
// reading the key apogee talks to its inference server with: the model chooses what that
// subprocess does, and an exfiltration from inside the box is one request away (the issue
// register's `apogee-8wy` L3 accepts that reading is possible; it does not oblige apogee to hand
// over its own secrets).
//
// The name is a literal rather than internal/config's EnvAPIKey because internal/config imports
// THIS package (its tool-name reconciliation), so the dependency cannot point back — which is
// also why the CONFIGURED names reach the tools as plain strings from the host rather than being
// read from config here. Those names are the reason this list is only HALF the scrub: a server
// entry's key was file-only when the list was written ("APIKey is FILE-ONLY on purpose"), but
// `api-key-env:` (ADR 0047) lets an entry name an ENVIRONMENT VARIABLE instead, and a variable
// the operator exported is inherited by every subprocess unless it is dropped too. The host names
// those variables (HostTools.SecretEnvVars, or the live HostTools.SecretEnv a session widens) and
// isSecretEnv drops them beside this list.
var apogeeSecretEnvVars = []string{"APOGEE_API_KEY"}

// subprocessEnv returns the environment an execution tool's subprocess runs with: everything
// the caller inherited MINUS the credentials it must not see — apogee's own, plus the
// host-configured secretEnv names (nil ⇒ apogee's own alone) — plus each extra "KEY=value" entry
// appended. Appended, so it wins over an inherited spelling of the same key, which is how
// every exec implementation resolves a duplicate.
//
// It is deliberately NOT git's allowlist (safeEnvKeys): the shell and interpreter tools run
// what the operator asked for in the developer environment they expect to be in, and an
// allowlist there would break ordinary tooling. What is removed is only what apogee itself put
// there, and what the operator told apogee its own keys are called.
func subprocessEnv(secretEnv []string, extra ...string) []string {
	inherited := os.Environ()
	env := make([]string, 0, len(inherited)+len(extra))
	for _, entry := range inherited {
		if isSecretEnv(entry, secretEnv) {
			continue
		}
		env = append(env, entry)
	}
	return append(env, extra...)
}

// isSecretEnv reports whether a "KEY=value" entry names a credential no subprocess the model
// steers may see: one of apogee's own (isApogeeSecretEnv) or one of the configured names the
// host supplied — the variables its `api-key-env:` key sources read (ADR 0047), which arrive as
// plain strings because internal/config imports this package and the dependency cannot point
// back. They are compared the same case-insensitive way, for the same reason.
//
// An empty or whitespace-only configured name matches nothing: it is a blank entry in somebody's
// configuration, never permission to drop every variable in the environment.
func isSecretEnv(entry string, configured []string) bool {
	if isApogeeSecretEnv(entry) {
		return true
	}
	key, _, ok := strings.Cut(entry, "=")
	if !ok {
		return false
	}
	for _, configuredName := range configured {
		if name := strings.TrimSpace(configuredName); name != "" && strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

// isApogeeSecretEnv reports whether a "KEY=value" entry names one of apogee's own credentials —
// the fixed half of the scrub, which every execution tool drops whatever the host configured.
// The name comparison is case-insensitive because Windows environment names are: APOGEE_API_KEY
// and Apogee_Api_Key are one variable there. On POSIX they are two, and dropping both is the
// safe direction — a lower-cased spelling is one apogee never reads anyway.
func isApogeeSecretEnv(entry string) bool {
	key, _, ok := strings.Cut(entry, "=")
	if !ok {
		return false
	}
	for _, secret := range apogeeSecretEnvVars {
		if strings.EqualFold(key, secret) {
			return true
		}
	}
	return false
}

// ruleAnsweredEnvVars names the inherited variables that change what a POSIX shell line does
// without appearing in the line: CDPATH sends a relative `cd` out of the directory the matcher
// resolved it against, and BASH_ENV and ENV name a file the shell sources before the line runs.
// bashFuncEnvPrefix opens an exported bash function's entry (`BASH_FUNC_name%%=() { … }`), which
// a bash child imports and runs in place of the command the line names.
var ruleAnsweredEnvVars = []string{"CDPATH", "BASH_ENV", "ENV"}

const bashFuncEnvPrefix = "BASH_FUNC_"

// scrubRuleAnsweredEnv returns env without the entries that would run, or steer, code the Allow
// rule matcher never saw (ruleAnsweredEnvVars, bashFuncEnvPrefix). Every tool that runs a shell
// command line (domain.ArgRoleShellCommand: Terminal.Execute, ConsoleOpen.Execute) applies it
// only to a call an Allow rule answered (domain.RuleAnswered): the matcher reads the line alone,
// so what the line inherits must not change what it does, while a human who approved a line did
// so in their own environment and keeps it whole (ADR 0096 §3).
//
// Names compare exactly on the key before `=`: a rule never answers a non-POSIX shell, whose
// case-insensitive names are the only reason to fold case, and a lookalike (`CDPATHX`) is an
// ordinary variable the shell does not read.
func scrubRuleAnsweredEnv(env []string) []string {
	kept := make([]string, 0, len(env))
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		if slices.Contains(ruleAnsweredEnvVars, key) || strings.HasPrefix(key, bashFuncEnvPrefix) {
			continue
		}
		kept = append(kept, entry)
	}
	return kept
}

// builtInGitSettings are the git settings a line a built-in rule answered runs with beside the
// gitconfigkeys neutralisers. None neutralises a program key, so they are not in that table
// (gitconfigkeys.Neutralisers), but each keeps a fetch from starting work the rule never matched:
// an automatic gc or maintenance run, or a fetch recursing into submodules.
var builtInGitSettings = []gitconfigkeys.ConfigPair{
	{Key: "gc.auto", Value: "0"},
	{Key: "maintenance.auto", Value: "false"},
	{Key: "fetch.recurseSubmodules", Value: "false"},
}

// builtInGitEnv returns env with git command-scope config appended (gitconfigkeys.CommandScopeEnv)
// that sets every gitconfigkeys.NeutraliserArgs pair of EveryCall and NetworkCall — git's hooks,
// fsmonitor and ext transport off — and then builtInGitSettings, numbered after any pairs env
// already carries. Terminal.Execute applies it only to a call a built-in Allow rule answered
// (domain.BuiltInRuleAnswered, ADR 0115): that rule's stricter matcher read the repository's
// config, but a hook it cannot see would still run code nobody approved on the fetch's ref
// updates. A user's or project's rule, and a human approval, leave git's config as the operator
// set it. env is returned unchanged when it carries a GIT_CONFIG_COUNT git rejects as bogus: every
// git the line starts then fails on it before reaching a hook.
func builtInGitEnv(env []string) []string {
	args := slices.Concat(
		gitconfigkeys.NeutraliserArgs(gitconfigkeys.EveryCall),
		gitconfigkeys.NeutraliserArgs(gitconfigkeys.NetworkCall),
	)
	pairs := append(gitconfigkeys.ConfigPairsFromArgs(args), builtInGitSettings...)
	return slices.Concat(env, gitconfigkeys.CommandScopeEnv(pairs, env))
}

// confinementDenialLabel is the line a FAILED confined result whose output looks like an OS
// confinement denial carries, on its own line above the exit-code line (subprocessToolResult). It does not claim WHICH operation was refused: the denial
// signature is errno text, and an EPERM from a confined `ps` is no write at all, so the label
// says only that the sandbox refused an operation and then states the sandbox's rules as facts.
// The writable roots are one such fact, named by path: when the denied operation WAS a write,
// they are what the model can act on, and a model only told a fence exists has nowhere to put
// the file. The setuid clause is another: landlock sets PR_SET_NO_NEW_PRIVS, so a setuid program
// runs without its privileges rather than being refused.
func confinementDenialLabel(box domain.ConfinementBox) string {
	return "[likely blocked by workspace confinement: the sandbox refused an operation; it allows" +
		" writes only inside " + confinementWritableRoots(box) +
		"; setuid programs run without their privileges]"
}

// confinementDenialStopLabel is the line a result carries when the live kill-on-denial watch
// stopped the run itself (subprocess.SubprocessResult.DenialStopped, console.Console.DenialStopped): stronger than
// the "likely" label above, because here the harness matched the denial as it streamed and
// killed the process group, so the model is told plainly that the rest of its script did not
// run. Like that one it names no operation — the watch matched errno text, not a write — and
// carries the same sandbox facts: the writable roots by path, which the model can act on when
// the denied operation was a write, and the setuid clause. The OS-denial spellings both labels
// key on live in internal/platform (platform.LooksLikeConfinementDenial), which is also what
// the watch scans with.
//
// Both labels sit beside the funnel rather than beside one tool: the one-shot execution tools
// read them off subprocess.SubprocessResult and the Console family reads the stop label off a live
// Console, and there is one wording for the fence however the model met it.
func confinementDenialStopLabel(box domain.ConfinementBox) string {
	return "[blocked by workspace confinement: an operation was denied, so the command was" +
		" stopped; the sandbox allows writes only inside " + confinementWritableRoots(box) +
		"; setuid programs run without their privileges]"
}

// confinementWritableRoots renders the box's writable roots as both denial labels name them:
// the workspace by path, then every extra writable path the box carries — the session scratch
// dir among them, which Config.ConfinementBox already folds in. A box naming no root at all (an
// unconfined zero box reaching a label, which the callers above never do) falls back to the
// abstract wording rather than pointing the model at an empty path.
func confinementWritableRoots(box domain.ConfinementBox) string {
	roots := make([]string, 0, len(box.WritablePaths)+1)
	if box.WorkspaceRoot != "" {
		roots = append(roots, "the workspace "+box.WorkspaceRoot)
	}
	roots = append(roots, box.WritablePaths...)
	switch len(roots) {
	case 0:
		return "the workspace and the session scratch dir"
	case 1:
		return roots[0]
	default:
		return roots[0] + " and " + strings.Join(roots[1:], ", ")
	}
}

// gitLoginLabelStem is the opening of the line a failed confined git login carries (gitLoginFailed),
// on its own line above the exit-code line like the denial labels: the box keeps git from every
// login helper — the confined spawn's override skips Git Credential Manager, every confined spawn
// empties both askpass variables, and no terminal is there to prompt on — so the label tells the
// model why the login failed and that retrying inside confinement cannot help. gitLoginLabel
// closes it with where the model goes next.
const gitLoginLabelStem = "[git could not log in to the remote: workspace confinement blocks git's" +
	" login helpers, so a push, pull or fetch that needs a login cannot succeed in a confined call"

// escalationHint is the clause a confinement label closes with when the Agent offers escalation
// (domain.EscalationOffered, ADR 0113): the one move that gets the call out of the box, which the
// model makes itself and the user approves.
const escalationHint = "; to run it outside confinement, call terminal again with unconfined: true" +
	" and a justification — the user is asked to approve"

// askUserToRunOutsideHint is the git login label's closing clause where no escalation is offered:
// the user is the only way out of the box.
const askUserToRunOutsideHint = "; ask the user to run it outside confinement"

// gitLoginLabel renders the git login label, pointing the model at escalation when the Agent
// offers it and at the user otherwise.
func gitLoginLabel(escalationOffered bool) string {
	if escalationOffered {
		return gitLoginLabelStem + escalationHint + "]"
	}
	return gitLoginLabelStem + askUserToRunOutsideHint + "]"
}

// withEscalationHint appends escalationHint inside a bracketed confinement label, ahead of its
// closing bracket, so the denial labels keep one rendering whether or not escalation is offered.
func withEscalationHint(label string) string {
	return strings.TrimSuffix(label, "]") + escalationHint + "]"
}

// confinementFailureLabel is the label line a failed run carries above its exit-code line, or ""
// when none applies: the stop label when the kill-on-denial watch stopped the run, else the
// likely-denial label for a confined run whose output reads as an OS denial, else the git login
// label (gitLoginFailed). escalationOffered says whether the calling tool's Agent offers
// escalation; only terminal ever passes true, so the denial labels gain escalationHint for it
// alone and the git login label picks its closing clause from it.
func confinementFailureLabel(res subprocess.SubprocessResult, ranGitNetworkVerb, escalationOffered bool) string {
	var label string
	switch {
	case res.DenialStopped:
		label = confinementDenialStopLabel(res.Box)
	case res.Confined && platform.LooksLikeConfinementDenial(res.CombinedOutput):
		label = confinementDenialLabel(res.Box)
	case gitLoginFailed(res, ranGitNetworkVerb):
		return gitLoginLabel(escalationOffered)
	default:
		return ""
	}
	if escalationOffered {
		return withEscalationHint(label)
	}
	return label
}

// gitLoginFailed reports whether a failed run is a git login the box made impossible, as
// gitlogin.Login.Blocked decides it from what the run's login env applied (res.GitLogin) and
// whether the line ran a git network verb (ranGitNetworkVerb, security.RunsGitNetworkVerb).
func gitLoginFailed(res subprocess.SubprocessResult, ranGitNetworkVerb bool) bool {
	return res.GitLogin.Blocked(gitlogin.Outcome{
		ExitCode:       res.ExitCode,
		Confined:       res.Confined,
		TimedOut:       res.TimedOut,
		Output:         res.CombinedOutput,
		RanNetworkVerb: ranGitNetworkVerb,
	})
}

// workdirDescription is the schema description of the `workdir` argument every execution tool
// taking one publishes (terminal, console_open, python_exec): one string, so the rule the model is
// told is the rule resolveWorkdir applies, worded once (ADR 0114). It is spliced into JSON and
// into fmt templates, so it carries no `"`, `\` or `%`.
const workdirDescription = "Optional working directory (relative to the workspace root or absolute)." +
	" Must lie inside the workspace only when the call runs confined"

// confinedWorkdirClause follows the ErrPathEscape sentence when a confined call's workdir resolves
// outside the workspace, so the refusal says why this call is fenced when another is not.
const confinedWorkdirClause = "; this call runs confined to the workspace, so its workdir must lie inside it"

// resolveWorkdir resolves an execution tool's optional working directory against root, or returns
// the root itself when none is given. The workdir follows the call's fence (ADR 0114): a confined
// call's must lie inside the workspace (security.ResolveInRoot — a path that escapes is refused
// with the ErrPathEscape sentence, then confinedWorkdirClause), while an unconfined call's may name
// any directory (security.ResolveUnfenced). Every tool taking a `workdir` argument resolves it this
// one way, so a call is judged the same wherever the model tried it.
func resolveWorkdir(workdir, root string, confined bool) (string, error) {
	if workdir == "" {
		return root, nil
	}
	if !confined {
		return security.ResolveUnfenced(workdir, root), nil
	}
	dir, err := security.ResolveInRoot(workdir, root)
	if err != nil {
		return "", fmt.Errorf("%w%s", err, confinedWorkdirClause)
	}
	return dir, nil
}

// isConfinedCall reports whether the call ctx carries runs confined: the dispatch disposition
// installed a Confinement handle on it (domain.ConfinementFromContext).
func isConfinedCall(ctx context.Context) bool {
	_, confined := domain.ConfinementFromContext(ctx)
	return confined
}

// resolveToolWorkdir is the ResolveWorkdir every execution tool states (internal/agent's
// workdirResolver): resolveWorkdir in the tool's own root, failing closed when no root is set so a
// caller never reads the process's own working directory.
func resolveToolWorkdir(workdir, root string, confined bool) (string, error) {
	if root == "" {
		return "", errors.New("no workspace root is set")
	}
	return resolveWorkdir(workdir, root, confined)
}

// runSubprocess runs spec as a one-shot subprocess through internal/subprocess, the shared core
// that owns the §2.4 confinement-and-teardown contract for every spawner apogee has: the
// process-tree teardown, the confinement handoff that fails CLOSED, the live kill-on-denial watch
// on a confined run, the output cap and the timeout clamp
// (docs/design/confinement-execution-contract.md). The execution tools build the core's
// subprocess.SubprocessSpec directly and read its subprocess.SubprocessResult back; what this
// funnel adds is the one door the hook door (RunHookSubprocess) goes through. Every TOOL launches
// through its execHost's run instead — terminal, python_exec, run_tests and diagnostics' go vet
// directly, the git family and the staging helper through gitexec (execHost.git) — the same
// subprocess.RunSubprocess in production, and a recorder in a test (capturedRunHost), which is how
// a test pins the exact spec a tool builds without swapping a package-level var.
//
// Two of the spec's fields carry a rule of this package's own. Env: EVERY tool that runs
// something for the MODEL sets it — none of them inherits whole. git and the Go toolchain take an
// allowlist scoped by platform.Host.ScopeEnv; the shell and interpreter tools take
// execHost.subprocessEnvScopedPath() — the caller's environment minus every credential variable (apogee's
// own and the host-configured ones), with the child's PATH scoped out of the workspace; and the
// test runner takes subprocessEnv(), the same minus the credentials, because a test suite needs
// the toolchain variables its user's shell has but no subprocess of the model's needs apogee's
// key. SplitStdout: the execution tools leave it false — they SHOW the model what a command
// printed, and the interleaved order is the truthful one there (write by write on a CONFINED
// run, whose stderr rides through the denial watch on its own copier — subprocess.CappedBuffer);
// only a caller that CONSUMES the output as a payload (RunHookSubprocess) sets it.
//
// The returned error is non-nil only for ctx cancellation (so the loop rolls the Turn back) or a
// confinement-unavailable demotion; a clean non-zero process exit is a normal result (ExitCode
// set), not a Go error — the model reads it and routes around it.
func runSubprocess(ctx context.Context, spec subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
	return subprocess.RunSubprocess(ctx, spec)
}

// errNoSubprocessPermit is RunHookSubprocess's refusal when its context carries no
// domain.SubprocessPermit: nobody authorised the spawn, so nothing is started.
var errNoSubprocessPermit = errors.New("apogee: hook subprocess refused: no subprocess permit on its context")

// maxSubprocessErrorExcerptBytes caps how much of a failed command's diagnostics RunHookSubprocess
// quotes back in its error, so a noisy failure cannot drag the whole capped buffer into a log line.
const maxSubprocessErrorExcerptBytes = 256

// RunHookSubprocess runs argv as one subprocess through the SAME funnel every execution tool goes
// through (runSubprocess) and returns what the command wrote to standard output. It is the door a
// REACTION spawns through — a Reaction runs outside the per-call Resolution and carries a
// domain.SubprocessPermit instead (docs/design/confinement-execution-contract.md §10) — so its
// subprocess gets every protection a tool's does rather than a hand-rolled exec.Command that has
// none: the credential scrub (subprocessEnv — neither apogee's own key nor an operator-declared one
// reaches a child), the §2.4 process-tree teardown, the output cap, the timeout clamp, and the
// confinement handoff, which fails CLOSED: a handle on ctx carrying no Confiner refuses the run
// rather than running unfenced.
//
// The funnel itself stays unexported; this is the whole of its outside surface. The door enforces
// the permit itself: a ctx carrying no domain.SubprocessPermit (domain.SubprocessPermitFromContext
// reports ok=false — a bare context.Background() included) is refused with errNoSubprocessPermit
// before argv[0] is resolved or anything is spawned. A PRESENT permit is a grant whatever it
// carries; a nil Confinement on it is the unfenced grant, not a refusal. The caller installs its
// permit's box on ctx (domain.WithConfinement) beside the permit — no handle means an unfenced run,
// which is exactly what a permit carrying no box authorises. dir empty runs in apogee's own working
// directory. timeout zero takes the funnel's default and a timeout past the ceiling is clamped to
// it. stdin empty gives the child no input.
//
// workspaceRoot names the fence argv[0] is judged against: before the spec is built, argv[0] goes
// through security.ResolveProgram with that root and the box a Confinement handle on ctx carries
// (nil when there is none), and the absolute path it answers with replaces argv[0]. The funnel
// therefore fences its OWN argv[0] rather than trusting the caller to have done it: a caller's
// earlier resolution (a hook that probes its program once at construction) is belt, this is braces,
// and a caller that never fenced at all cannot spawn an unfenced program through this door. A
// refusal — the program resolves inside a path the model can write, or PATH answered with a
// relative entry — is returned as the funnel's error and nothing is spawned. An empty
// workspaceRoot with no box on ctx names no fence, which by security's empty-fence rule refuses
// nothing. opts vary that judgement for one caller alone: AdmitProjectPrograms, which an adopted
// repo reaction's spawn passes, resolves a relative argv[0] against the Project root and admits
// the pinned project programs the fence would refuse. With none, every program inside the fence is
// refused.
//
// secretEnv names the operator-declared credential variables to drop beside apogee's own — the
// same `api-key-env:` names (ADR 0047) the execution tools read off HostTools.SecretEnv, handed in
// here by whichever caller opens this door, read by it at the spawn (domain.Config.SecretEnvNames
// for the sync Reaction lane). A hook's child therefore scrubs exactly what a tool's child scrubs;
// nil names none and leaves the fixed half alone.
//
// extraEnv is the caller's own "KEY=value" additions, appended AFTER the scrub so they win over an
// inherited spelling of the same key — the headline facts a fired reaction finds its Moment under
// (domain.SeamPayload.Env), which is why the door takes them at all: the
// full document is on stdin, and these are the convenience a one-line script reads instead of
// parsing it. They are appended, never substituted, so a variable the caller does not name is
// exactly what the scrub left. nil adds nothing.
//
// The returned output is the child's stdout ALONE, never interleaved with its diagnostics, so a
// caller consuming it as a payload gets exactly the bytes the command produced. err is non-nil for
// a missing permit, a cancelled context, a refused confinement, a timeout, a wedged output drain
// and any non-zero exit: to a caller reading stdout as data every one of those means "no usable
// output", and the message quotes the command's diagnostics to say which.
func RunHookSubprocess(
	ctx context.Context,
	argv []string,
	dir string,
	workspaceRoot string,
	secretEnv []string,
	extraEnv []string,
	timeout time.Duration,
	stdin string,
	opts ...HookOption,
) (string, error) {
	if _, ok := domain.SubprocessPermitFromContext(ctx); !ok {
		return "", errNoSubprocessPermit
	}
	if len(argv) > 0 {
		program, err := resolveHookProgram(ctx, argv[0], workspaceRoot, hookOptionsOf(opts))
		if err != nil {
			return "", err
		}
		argv = append([]string{program}, argv[1:]...)
	}

	res, err := runSubprocess(ctx, subprocess.SubprocessSpec{
		Argv:        argv,
		Dir:         dir,
		Timeout:     timeout,
		Stdin:       stdin,
		Env:         subprocessEnv(secretEnv, extraEnv...),
		SplitStdout: true,
	})
	if err != nil {
		return "", err
	}

	// argv is known non-empty here: runSubprocess refuses an empty one above.
	switch {
	case res.TimedOut:
		return "", fmt.Errorf("apogee: %s timed out%s", argv[0], diagnosticsExcerpt(res.CombinedOutput))
	case res.DrainWedged:
		return "", fmt.Errorf("apogee: %s left its output pipe held open%s", argv[0], diagnosticsExcerpt(res.CombinedOutput))
	case res.ExitCode != 0:
		return "", fmt.Errorf("apogee: %s exited %d%s", argv[0], res.ExitCode, diagnosticsExcerpt(res.CombinedOutput))
	}
	return res.Stdout, nil
}

// HookOption varies one RunHookSubprocess call past its defaults. None is the default: every
// program inside the fence refused.
type HookOption func(*hookOptions)

// hookOptions is what the HookOptions of one call set.
type hookOptions struct {
	// projectRoot is the base a relative argv[0] carrying a path separator resolves against; ""
	// leaves it to apogee's own working directory, as exec does.
	projectRoot string
	// admitted is the absolute paths of the programs the fence lets through although they resolve
	// inside it.
	admitted []string
}

// hookOptionsOf folds opts over the defaults.
func hookOptionsOf(opts []HookOption) hookOptions {
	var o hookOptions
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// AdmitProjectPrograms is the option an adopted repo reaction's spawn runs under (ADR 0104 §4): a
// relative argv[0] carrying a path separator (`./scripts/fmt.sh`) resolves against projectRoot
// rather than apogee's own working directory, and a program the fence refuses for lying inside
// the workspace or the box is admitted when, symlinks evaluated, it IS one of programs — the
// absolute paths of the project files the user adopted the entry with, whose content the caller
// has just checked. Anything else inside the fence stays refused: a bare name a PATH entry inside
// the root answers, an unpinned script beside a pinned one, a relative PATH answer.
func AdmitProjectPrograms(projectRoot string, programs []string) HookOption {
	return func(o *hookOptions) {
		o.projectRoot = projectRoot
		o.admitted = programs
	}
}

// resolveHookProgram turns argv0 into the absolute program RunHookSubprocess spawns, or the fence's
// refusal: security.ResolveProjectProgram against workspaceRoot and the box on ctx, with the
// project root and the admitted programs AdmitProjectPrograms set — with neither set, exactly
// security.ResolveProgram.
func resolveHookProgram(ctx context.Context, argv0, workspaceRoot string, o hookOptions) (string, error) {
	return security.ResolveProjectProgram(argv0, o.projectRoot, workspaceRoot, confinementBox(ctx), o.admitted)
}

// diagnosticsExcerpt renders a failed command's stderr for an error message: a bounded TAIL —
// a failing command's last line is the one naming the failure — or nothing at all when the
// command was silent. The cut is made byte-wise and then swept of the partial rune it may have
// left at the front, so the excerpt is always valid UTF-8.
func diagnosticsExcerpt(diagnostics string) string {
	trimmed := strings.TrimSpace(diagnostics)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) > maxSubprocessErrorExcerptBytes {
		trimmed = "…" + strings.ToValidUTF8(trimmed[len(trimmed)-maxSubprocessErrorExcerptBytes:], "")
	}
	return ": " + trimmed
}
