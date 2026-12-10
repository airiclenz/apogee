package gitexec

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitconfigkeys"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/subprocess"
)

// UnavailableMessage is the graceful-degradation sentence for a host with no git on PATH (§3a —
// git is a convenience dependency, never a hard one). It is worded for the MODEL, which reads it
// as a tool result, and is deliberately different from the exec fence's refusal below: a fence
// refusal that read "git not available" would send the operator installing a git they already
// have.
const UnavailableMessage = "git not available: no git executable found on PATH"

// probeTimeout bounds one repo-local command-config probe. The probe is a local `git config`
// listing, so a short ceiling is ample and a hung git never wedges the call it guards (the §2.4
// teardown reaps the process group when it fires).
const probeTimeout = 15 * time.Second

// LookFunc is the PATH lookup shape security.ResolveProgram performs for git: the absolute path
// and a nil error, or exec.LookPath's error when git is absent.
type LookFunc func(string) (string, error)

// Host is the set of operating-system facilities one git run goes through: the PATH lookup that
// finds git, the two subprocess launchers that run it, and the per-OS rules its environment is
// scoped by. Every method of the package's funnel — Resolve, Program, Capture, CaptureEnv,
// CaptureEnvTo, CaptureUnchecked, Run, RunTo, RunDiagnosed, Query, SafeEnv — hangs off it, so a caller holding a Host reaches the
// whole hardened runner through one value, and a test holding a fake one scripts git's outcomes
// (absent, fenced, refused, failed) with no real git on the machine.
//
// Every nil field falls back to the real OS, so the zero Host — what [OS] returns — IS the real
// OS. A field only ever REPLACES a facility; none of them bypasses a guarantee: a fake Look's
// answer still passes through the exec fence, and a fake Spawn still receives the hardened argv
// and the scoped environment the real one would.
//
// The config-probe memo (commandConfigProbes) is keyed without the Host: the answer is a fact
// about the repository's files, which the fingerprints re-check on every call, not about the
// launcher that asked. A test scripting different config answers through different fake Hosts
// therefore uses a fresh root per answer.
type Host struct {
	// Look is the PATH lookup for git. nil is passed on as nil to security.ResolveProgram, which
	// takes exec.LookPath — never a path around the fence.
	Look LookFunc
	// Spawn runs one captured git subprocess. nil is subprocess.RunSubprocess.
	Spawn func(context.Context, subprocess.SubprocessSpec) (subprocess.SubprocessResult, error)
	// SpawnTo runs one git subprocess with its standard output streamed to the writer. nil is
	// subprocess.RunSubprocessTo.
	SpawnTo func(context.Context, subprocess.SubprocessSpec, io.Writer) (subprocess.SubprocessResult, error)
	// Env is the per-OS rule set the environment is scoped by. nil is platform.Current().
	Env platform.Host
}

// OS returns the Host that runs the real system git: the zero value, every facility the
// operating system's own.
func OS() Host {
	return Host{}
}

// spawn runs spec through the Host's captured launcher.
func (h Host) spawn(ctx context.Context, spec subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
	if h.Spawn == nil {
		return subprocess.RunSubprocess(ctx, spec)
	}
	return h.Spawn(ctx, spec)
}

// spawnTo runs spec through the Host's streaming launcher.
func (h Host) spawnTo(ctx context.Context, spec subprocess.SubprocessSpec, stdout io.Writer) (subprocess.SubprocessResult, error) {
	if h.SpawnTo == nil {
		return subprocess.RunSubprocessTo(ctx, spec, stdout)
	}
	return h.SpawnTo(ctx, spec, stdout)
}

// env returns the Host's per-OS rules.
func (h Host) env() platform.Host {
	if h.Env == nil {
		return platform.Current()
	}
	return h.Env
}

// safeEnvKeys is the allowlist of environment variables a git subprocess inherits
// (ported from the TS oracle's SAFE_ENV_KEYS). Everything else is dropped, so a
// surprising inherited variable cannot redirect git (config, auth, pager) — the
// process sees only the keys a normal git invocation needs.
//
// The list is POSIX-shaped, which is a policy choice, not a portability one: the
// variables a Windows process cannot start without (%SystemRoot%, %ComSpec%,
// %PATHEXT%, the profile paths git reads its user config from) are the platform's
// floor and are appended by platform.Shell.ScopeEnv rather than restated here.
var safeEnvKeys = []string{
	"PATH", "HOME", "USER", "SHELL", "LOGNAME", "HOSTNAME", "PWD",
	"LANG", "LC_ALL", "LC_CTYPE", "LC_MESSAGES", "LC_COLLATE",
	"TERM", "TERM_PROGRAM", "COLORTERM",
	"TMPDIR", "TMP", "TEMP",
	"XDG_RUNTIME_DIR", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME",
	"EDITOR", "VISUAL", "PAGER",
	"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL",
	"CI", "GITHUB_ACTIONS", "GITLAB_CI", "JENKINS_URL",
}

// SafeEnv returns the allowlisted environment for a git subprocess scoped to root: each
// safeEnvKeys entry that is present in the host environment, in "KEY=value" form,
// followed by the platform's own essentials (none on POSIX — the output there is
// exactly the allowlist).
//
// root is the workspace the PATH value is scoped to: the allowlist decides which VARIABLES
// git inherits, and this decides that the one variable saying where programs come from cannot
// point back inside the box the model writes to. git resolves programs of its own — hooks,
// credential helpers, pagers, diff drivers — so an unscoped PATH would hand every one of those
// resolutions to the workspace. An empty root scopes nothing (the shape a test wants).
func SafeEnv(root string) []string {
	return OS().SafeEnv(root)
}

// SafeEnv is the package-level SafeEnv scoped by the Host's per-OS rules.
func (h Host) SafeEnv(root string) []string {
	return h.env().ScopeEnv(root, safeEnvKeys, os.LookupEnv)
}

// hardeningOptions are the global options every git invocation carries, ahead of its
// subcommand. They close the one seam the allowlisted environment above does not reach: git
// runs programs the REPOSITORY names, not just the ones apogee names.
//
// core.hooksPath= empties the directory git resolves hooks from, so nothing in an
// attacker-authored .git/hooks/ ever executes. git joins the setting with the hook name, so an
// empty value resolves every hook to "/<name>" at the filesystem root — a path no in-workspace
// write can create — and unlike --no-verify it covers every hooks-directory hook, including the
// post-* ones (post-checkout fires on the branch tools, which have no --no-verify to pass). The delivery
// this stops is a repository shipped WITH its .git — a tarball, a mirror, an NFS checkout — or
// a single in-workspace write into an existing .git/hooks/; a plain `git clone` does not carry
// hooks, so the write is the realistic variant. A hook is a shell script git executes on the
// operator's behalf with no gate of ours in front of it, which is exactly the unbounded blast
// radius ADR 0012 requires a gate for.
//
// It does not reach a config-defined hook (git 2.54 and later): hook.<name>.command runs for the
// events hook.<name>.event names, read from every config scope and never from the hooks
// directory. A repository's own one is refused by the probe below ([CommandConfigName] names
// hook.<name>.command); one the operator's global or system config defines is theirs and runs,
// like a global filter.
//
// core.fsmonitor=false covers the other key git runs on nearly every command. The setting takes
// a COMMAND — the repository names a program and git executes it to ask which files changed — so
// an attacker-authored config turns a plain `git status` into a launcher. false disables both the
// hook form and git's own builtin daemon, which is why it is a neutralisation rather than a
// refusal: a repository that legitimately set core.fsmonitor=true (the everyday builtin case)
// keeps working, just without the index-refresh shortcut, instead of losing every git tool.
//
// Both pairs are internal/gitconfigkeys' [gitconfigkeys.EveryCall] rows, the one table of the
// per-call neutralisers every git host reads.
var hardeningOptions = gitconfigkeys.NeutraliserArgs(gitconfigkeys.EveryCall)

// hardeningEnv is appended to the allowlisted environment of every git subprocess.
// GIT_CONFIG_NOSYSTEM drops the system config (/etc/gitconfig, and the Git-for-Windows
// equivalent) from the files git merges, shrinking the set of places a configured hook path,
// pager, credential helper or diff driver can come from. Since 2026-12-01 it is dropped whole but
// for the line-ending keys ([gitconfigkeys.LineEndingKeys]): a run against the workspace's own
// repository carries their effective values back as `-c` pairs (lineEndingPairs), so Git for
// Windows' system `core.autocrlf=true` still decides how a checkout's line endings compare, and
// no other system key — a credential helper among them — is ever read.
//
// One residual is deliberate, not an oversight: HOME stays on safeEnvKeys, so the OPERATOR's
// own ~/.gitconfig still applies — that config is theirs, and the threat model here trusts the
// operator and distrusts the bytes in the workspace. Command-valued config keys are the class
// git has no global switch for: a filter driver (clean/smudge/process), an sshCommand, a
// credential helper, a merge driver, a textconv, a pager, a gpg.program — each names a COMMAND
// that lives in config, and there is no --no-configured-programs to pass. Since 2026-08-14 that
// half is closed one level up instead, and since 2026-08-26 for the whole class rather than
// filters alone — a run through this package is refused when the REPOSITORY's own config defines
// such a key (repoLocalCommandConfig), which is exactly why the operator's global ones keep
// working. A merge driver is the one member answered by neutralisation instead (since
// 2026-11-18): only a content merge can run one, so each repo-local merge.<x>.driver is
// overridden with an empty value on every call (judgeCommandConfig) and only a merge-capable argv
// is refused. DiffHardeningArgs closes the read-path diff drivers, which are the ones a mere
// inspection would otherwise execute.
var hardeningEnv = []string{"GIT_CONFIG_NOSYSTEM=1"}

// DiffHardeningArgs are the diff-level refusals the read paths carry. A textconv driver and
// an external diff command are both programs the repository selects (in .gitattributes) and
// configures (in config), and both run on a plain diff or log — so `git_diff_range` and
// `git_log`, tools whose whole promise is that they only LOOK at the repository, would execute
// attacker-chosen commands. Passing both refusals makes the promise true: the caller sees the
// stored bytes rather than a driver's rendering of them.
var DiffHardeningArgs = []string{"--no-textconv", "--no-ext-diff"}

// Program resolves the system git for a call scoped to root and applies the exec fence to what
// it found, rendering a failure as the model-facing sentence its caller shows. ok=false carries
// that sentence in refusal: the graceful UnavailableMessage when no git is on PATH (§3a), and
// the fence's own refusal — which NAMES the resolved path — when the git that was found is one
// the model could have written (a workspace-resident PATH entry).
//
// The Host's Look is the lookup seam; nil takes exec.LookPath. A caller holding its own lookup —
// the tools' execHost — builds its Host with it, so a fake git installed for a test reaches this
// resolution.
func (h Host) Program(ctx context.Context, root string) (gitPath, refusal string, ok bool) {
	path, err := h.Resolve(ctx, root)
	if err != nil {
		return "", err.Error(), false
	}
	return path, "", true
}

// Resolve is Program's error-returning form, for the callers that pass the failure ON as an
// error rather than rendering it into a tool result: it keeps the fence's sentinel
// (security.ErrExecFromWritablePath) intact through errors.Is, which a message string cannot.
// Both forms resolve and fence identically — Program is this function plus the render. A nil
// Look reaches security.ResolveProgram as nil, so the zero Host resolves with exec.LookPath
// behind the same fence.
func (h Host) Resolve(ctx context.Context, root string) (string, error) {
	path, err := security.ResolveProgram(h.Look, "git", root, confinementBox(ctx))
	if err != nil {
		// The fence's refusal passes through with its sentinel and its own sentence — it
		// NAMES the resolved path, so an operator reads which PATH entry to fix. Every other
		// resolver failure is an absent git and becomes the graceful message (§3a); the
		// mapping lives here rather than in Program because the query entries consume this
		// function directly and would otherwise emit the raw resolver wording.
		if errors.Is(err, security.ErrExecFromWritablePath) {
			return "", err
		}
		return "", errors.New(UnavailableMessage)
	}
	return path, nil
}

// confinementBox returns the box a confined call runs inside, or nil when no Confinement handle
// rides on ctx — the gated/unconfined case, where the workspace root is the whole fence. It is
// the small read security.ResolveProgram needs so bytes the model was allowed to write can never
// become the git this package launches.
func confinementBox(ctx context.Context) *domain.ConfinementBox {
	if conf, ok := domain.ConfinementFromContext(ctx); ok {
		return &conf.Box
	}
	return nil
}

// Capture runs git with args in root under the per-call timeout and the scrubbed environment,
// honouring the confinement handle the disposition installed (if any), and returns the CAPTURED
// OUTCOME — exit code, output and all — for a caller that shows the model what git printed.
// Every tool invocation goes through here, so this is where hardeningOptions and hardeningEnv
// are applied: a caller cannot forget them, and a git tool added later inherits them by
// construction. A missing git is signalled by the caller's Resolve, not here. The Go error is
// non-nil only for ctx cancellation or a confinement-unavailable demotion (the subprocess
// contract).
//
// It is also the choke point for the repo-local command-config refusal: a repository whose own
// config names a program git would execute is refused, on the read paths as much as the write
// ones (a clean filter runs on a plain diff or status, a pager on a plain log). A repo-local merge
// driver is the exception (judgeCommandConfig): every call carries an override that empties it,
// and only an argv that would run a content merge is refused ([MergeDriverRefusal]). The
// refusal is returned as an ordinary failed outcome — non-zero exit, the model-facing sentence
// as its output — so every caller's existing "git ... failed" branch surfaces it verbatim, with
// no signature for a future git tool to forget to handle.
//
// The probe behind that refusal is memoised per repository (commandConfigProbes) and re-run
// only when a file that decided its answer changes, so it costs its three subprocesses once per
// config rather than on every git call. A root no repository reaches is never memoised: it is
// probed afresh on every call, so a `git init` made mid-session is seen by the next one. A probe
// that could not complete — a call timed out, wedged its drain or overran the output cap — is
// refused the same way ([CommandConfigIncompleteRefusal]) and never memoised: an answer git did
// not finish giving is never read as a clean one.
func (h Host) Capture(ctx context.Context, gitPath, root string, timeout time.Duration, args ...string) (subprocess.SubprocessResult, error) {
	return h.CaptureEnv(ctx, gitPath, root, nil, CaptureOptions{}, timeout, args...)
}

// CaptureOptions are the spawn choices a captured run may opt into. The zero value is Capture's
// own run, so a caller that names none gets exactly what Capture launches.
type CaptureOptions struct {
	// NoTerminal starts git with no controlling terminal (subprocess.SubprocessSpec.NoTerminal):
	// a run apogee starts on its own — not one the model asked for and is waiting on — must never
	// stop on a password or host-key prompt that would read the operator's terminal behind the
	// TUI's back. git and the ssh it launches then fail at once where they would have asked.
	NoTerminal bool
}

// CaptureEnv is Capture with the caller's env appended last to the hardened environment and the
// spawn choices in opts. The command-config probe runs under the SAME env, so a run redirected
// elsewhere is judged by the repository it actually reaches (as Run's is), and a refused
// repository gets the same failed outcome Capture returns — no git call, the refusal sentence as
// the output. Capture is CaptureEnv with a nil env and zero options.
func (h Host) CaptureEnv(ctx context.Context, gitPath, root string, env []string, opts CaptureOptions, timeout time.Duration, args ...string) (subprocess.SubprocessResult, error) {
	overrides, refused, ok, err := h.refuseCapture(ctx, gitPath, root, env, args)
	if ok || err != nil {
		return refused, err
	}
	return h.spawn(ctx, h.runSpec(gitPath, root, env, timeout, false, opts, overrides, args...))
}

// CaptureEnvTo is CaptureEnv with the child's standard output streamed UNCAPPED into stdout
// rather than captured, for a caller that parses an answer of any size as it arrives: the
// returned result holds the diagnostics alone, and since nothing is capped Truncated never
// reports the payload. The probe, the env and opts are CaptureEnv's; a refused repository
// writes nothing to stdout and returns the refusal as the failed outcome. A nil stdout discards
// the payload.
func (h Host) CaptureEnvTo(ctx context.Context, gitPath, root string, env []string, opts CaptureOptions, timeout time.Duration, stdout io.Writer, args ...string) (subprocess.SubprocessResult, error) {
	overrides, refused, ok, err := h.refuseCapture(ctx, gitPath, root, env, args)
	if ok || err != nil {
		return refused, err
	}
	return h.spawnTo(ctx, h.runSpec(gitPath, root, env, timeout, false, opts, overrides, args...), stdout)
}

// refuseCapture runs the command-config check for a captured run of args under env. ok reports a
// refusal, returned as the failed outcome every captured entry point hands back; otherwise
// overrides are the neutralising options the run must carry (admitCommandConfig). err is the
// probe's own failure (a cancelled ctx, a confinement demotion).
func (h Host) refuseCapture(ctx context.Context, gitPath, root string, env, args []string) (overrides []string, refused subprocess.SubprocessResult, ok bool, err error) {
	overrides, refusal, err := h.admitCommandConfig(ctx, gitPath, root, env, args)
	if err != nil {
		return nil, subprocess.SubprocessResult{}, false, err
	}
	if refusal != "" {
		return nil, subprocess.SubprocessResult{CombinedOutput: refusal, ExitCode: 1}, true, nil
	}
	return overrides, subprocess.SubprocessResult{}, false, nil
}

// CaptureUnchecked is Capture without the command-config probe. Only one caller may use it: a
// test asserting what the probe itself would see (internal/tools' runGitUnchecked). The probe's
// own invocations — which must reach git to ASK about the config, and execute no configured
// program — go through probeGit instead, which keeps git's diagnostics out of the listing it
// parses. Everything a MODEL causes goes through Capture.
func (h Host) CaptureUnchecked(ctx context.Context, gitPath, root string, env []string, timeout time.Duration, args ...string) (subprocess.SubprocessResult, error) {
	return h.spawn(ctx, h.runSpec(gitPath, root, env, timeout, false, CaptureOptions{}, nil, args...))
}

// runSpec builds the subprocess spec for one git invocation in root: hardeningOptions and then
// the call's overrides — the line-ending `-c` pairs and the `-c merge.<x>.driver=` pairs
// admitCommandConfig computed for this repository, nil for a run the check did not judge — ahead of the subcommand, and the PATH-scoped allowlist environment with hardeningEnv and then the
// caller's own env appended. It is the one place the hardening is composed, so every entry point
// into the funnel — the git TOOLS through Capture, the engine's own read-side git through Query,
// the snapshot store's GIT_DIR runs through Run — carries the identical argv and environment and
// none can drift from the others.
//
// The caller's env comes LAST because it is an addition, never a removal: a GIT_DIR or
// GIT_INDEX_FILE that redirects the run to a store of apogee's own overrides nothing the
// hardening put there, and no entry it carries can drop GIT_CONFIG_NOSYSTEM. opts rides onto the
// spec as it is; the zero value changes nothing.
func (h Host) runSpec(gitPath, root string, env []string, timeout time.Duration, splitStdout bool, opts CaptureOptions, overrides []string, args ...string) subprocess.SubprocessSpec {
	argv := make([]string, 0, 1+len(hardeningOptions)+len(overrides)+len(args))
	argv = append(argv, gitPath)
	argv = append(argv, hardeningOptions...)
	argv = append(argv, overrides...)
	argv = append(argv, args...)

	full := h.SafeEnv(root)
	full = append(full[:len(full):len(full)], hardeningEnv...)
	full = append(full, env...)

	return subprocess.SubprocessSpec{
		Argv:        argv,
		Dir:         root,
		Timeout:     timeout,
		Env:         full,
		SplitStdout: splitStdout,
		NoTerminal:  opts.NoTerminal,
	}
}

// Run resolves the system git and runs one read-side git command in dir, returning its standard
// output alone. It is the funnel entry for apogee's own bookkeeping git — the tracked-file
// mutation floor (internal/agent/treesnapshot.go) and the session-owned snapshot store — so that
// git gets everything a git TOOL's git gets: the exec fence on the resolved binary,
// hardeningOptions, GIT_CONFIG_NOSYSTEM, the allowlisted workspace-scoped environment (no
// APOGEE_API_KEY, no inherited config redirection), the repo-local command-config refusal, and
// the §2.4 process-tree teardown.
//
// env is appended to that environment and is how a caller redirects the run to an object
// database of its own (GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE); a nil env is the plain
// workspace read. The probe that decides the refusal runs under the SAME env, so a run pointed
// at apogee's own store is judged by that store's config rather than by the workspace's.
//
// Every failure is an error and every one means "no trustworthy answer": git absent, a fenced
// binary, a refused repository, a non-zero exit, a timeout, a wedged drain, a stdout past the
// output cap and a cancelled ctx alike, which is what a snapshot acts on — the floor's contract is
// that any failure skips the check silently for that call (ADR 0056 decision 4). Two outcomes are
// typed for a caller that must tell them from the rest. A refused repository — a
// [CommandConfigRefusal] or a [MergeDriverRefusal] — is a [RefusedError] carrying the sentence
// (errors.As), never a failure of the lookup: an absent git is still [UnavailableMessage] and a
// fenced one still matches security.ErrExecFromWritablePath. And "no complete answer" is told from
// "the answer is no": a timeout, a wedged drain, a stdout that overran the output cap and an
// incomplete command-config check match [ErrIncomplete] and are never a RefusedError, while a
// cancelled ctx shows on the caller's own ctx (the floor's work-tree probe, ADR 0056 amendment
// 2026-11-03). A capped stdout is never returned as success: its kept prefix ends in the cap's
// truncation marker, not in git's answer.
//
// It is NOT for tool results. A tool shows the model what git printed, exit code and stderr
// included, so the git tools take Capture's captured outcome; this returns stdout as DATA, with
// the diagnostics left out of the payload.
func (h Host) Run(ctx context.Context, dir string, env []string, timeout time.Duration, args ...string) (string, error) {
	gitPath, err := h.Resolve(ctx, dir)
	if err != nil {
		return "", err
	}
	return h.Query(ctx, gitPath, dir, env, timeout, args...)
}

// RunTo is Run with the child's standard output streamed UNCAPPED into stdout instead of
// returned as a capped string. It exists for the caller whose payload IS the child's output — a
// blob read out of an object database, a whole-tree diff listing — where truncation at
// subprocess.MaxSubprocessOutputBytes would silently corrupt the answer. Every other guarantee
// is Run's: the same resolution, the same hardening, the same probe under the same env, the same
// teardown, and stderr still capped. A nil stdout discards the payload.
func (h Host) RunTo(ctx context.Context, dir string, env []string, timeout time.Duration, stdout io.Writer, args ...string) error {
	gitPath, err := h.Resolve(ctx, dir)
	if err != nil {
		return err
	}
	_, err = h.query(ctx, gitPath, dir, env, timeout, stdout, args...)
	return err
}

// RunDiagnosed is Run that also returns what git printed on standard error, on a zero exit as
// much as on a failure. It exists for the caller whose command reports a PARTIAL outcome as a
// warning and still exits zero — `add` says it could not open a directory and stages the rest —
// where the warning is the only sign the answer is incomplete. Every other guarantee is Run's,
// and a non-zero exit is still an error carrying the same diagnostics.
//
// stderr is capped at subprocess.MaxSubprocessOutputBytes like every diagnostic stream: a longer
// string was cut there and carries the cap's truncation marker, so a caller that reads it as a
// complete list checks its length first. stdout is capped at the same size but never returned cut:
// a stdout that overran the cap fails with an error matching [ErrIncomplete], stderr still beside it.
func (h Host) RunDiagnosed(ctx context.Context, dir string, env []string, timeout time.Duration, args ...string) (stdout, stderr string, err error) {
	gitPath, err := h.Resolve(ctx, dir)
	if err != nil {
		return "", "", err
	}
	return h.queryDiagnosed(ctx, gitPath, dir, env, timeout, nil, args...)
}

// Query is Run for a caller that has already resolved (and fenced) its own git — the tools
// package, whose git tools resolve through the execHost they were built with rather than
// exec.LookPath. It is Run minus the resolution: the probe, the hardening and the stdout-as-data
// contract are identical.
func (h Host) Query(ctx context.Context, gitPath, dir string, env []string, timeout time.Duration, args ...string) (string, error) {
	return h.query(ctx, gitPath, dir, env, timeout, nil, args...)
}

// query is the body Run, RunTo and Query share. A non-nil stdout takes the child's standard
// output uncapped and leaves the returned string empty.
func (h Host) query(ctx context.Context, gitPath, dir string, env []string, timeout time.Duration, stdout io.Writer, args ...string) (string, error) {
	out, _, err := h.queryDiagnosed(ctx, gitPath, dir, env, timeout, stdout, args...)
	return out, err
}

// queryDiagnosed is query that also returns the child's standard error, which the split or
// streamed stdout leaves alone in the result's CombinedOutput. A run that timed out, wedged its
// drain, overran the output cap or was refused because its command-config check did not complete
// fails with an error matching [ErrIncomplete]; a run refused by the repository's command config
// ([CommandConfigRefusal], [MergeDriverRefusal]) fails with a [RefusedError]; every other failure
// is a plain error. A capped
// stdout is checked after the exit status: a non-zero exit is git's own answer whatever it
// printed, while a zero exit over a cut stdout would hand the caller a prefix as the whole answer.
func (h Host) queryDiagnosed(ctx context.Context, gitPath, dir string, env []string, timeout time.Duration, stdout io.Writer, args ...string) (string, string, error) {
	if len(args) == 0 {
		return "", "", errors.New("apogee: gitexec: no git subcommand")
	}
	overrides, refusal, err := h.admitCommandConfig(ctx, gitPath, dir, env, args)
	if err != nil {
		return "", "", err
	}
	if refusal != "" {
		if isIncompleteRefusal(refusal) {
			return "", "", incompleteError{text: refusal}
		}
		return "", "", RefusedError{Sentence: refusal}
	}

	spec := h.runSpec(gitPath, dir, env, timeout, stdout == nil, CaptureOptions{}, overrides, args...)
	var res subprocess.SubprocessResult
	if stdout != nil {
		res, err = h.spawnTo(ctx, spec, stdout)
	} else {
		res, err = h.spawn(ctx, spec)
	}
	if err != nil {
		return "", "", err
	}
	switch {
	case res.TimedOut:
		return "", res.CombinedOutput, incompleteError{text: fmt.Sprintf("git %s: timed out after %s", subcommand(args), timeout)}
	case res.DrainWedged:
		return "", res.CombinedOutput, incompleteError{text: fmt.Sprintf("git %s: output drain wedged", subcommand(args))}
	case res.ExitCode != 0:
		return "", res.CombinedOutput, exitError{
			subcommand: subcommand(args), code: res.ExitCode, output: strings.TrimSpace(res.CombinedOutput),
		}
	case res.Truncated:
		return "", res.CombinedOutput, incompleteError{text: fmt.Sprintf(
			"git %s: output exceeded %d bytes", subcommand(args), subprocess.MaxSubprocessOutputBytes,
		)}
	}
	return res.Stdout, res.CombinedOutput, nil
}

// exitError is the data path's error for a git that ran to completion and exited non-zero. It is
// unexported: a caller outside the package sees a plain error with the text it always had, while
// State reads the exit from the type instead of from that text.
type exitError struct {
	subcommand string
	code       int
	output     string
}

// Error returns the failure as the data path has always worded it.
func (e exitError) Error() string {
	return fmt.Sprintf("git %s: exit %d: %s", e.subcommand, e.code, e.output)
}

// RepoStateKind names what [Host.State] found at a root. The zero value is [Unknown], so a
// RepoState nobody filled in never reads as an answer.
type RepoStateKind int

const (
	// Unknown is no answer: the probe could not be launched or its context ended (a spawn,
	// confinement or admission failure). Err holds the cause.
	Unknown RepoStateKind = iota
	// WorkTree is a root inside a git work tree; TopLevel names the tree's top level.
	WorkTree
	// NoRepository is a root git answered for and that is not inside a work tree: a plain
	// directory, a bare repository, or a directory outside a foreign core.worktree.
	NoRepository
	// Refused is a repository whose own command config apogee refuses to run git in; Refusal
	// is the standing sentence and Err the [RefusedError] carrying it.
	Refused
	// Incomplete is a probe git did not finish answering; Err matches [ErrIncomplete], and the
	// next call may well answer.
	Incomplete
	// Unavailable is a git that could not be resolved — absent, or fenced as one the model could
	// have written. Err is the [Host.Resolve] failure. Only [Host.StateAt] reports it.
	Unavailable
)

// String names the kind for test output and logs. No user-facing sentence is derived from it.
func (k RepoStateKind) String() string {
	switch k {
	case Unknown:
		return "Unknown"
	case WorkTree:
		return "WorkTree"
	case NoRepository:
		return "NoRepository"
	case Refused:
		return "Refused"
	case Incomplete:
		return "Incomplete"
	case Unavailable:
		return "Unavailable"
	}
	return fmt.Sprintf("RepoStateKind(%d)", int(k))
}

// RepoState is what git is at a root, as one value: [Host.State] and [Host.StateAt] return
// exactly one kind, and the other fields are set as that kind's comment says. Err is non-nil for
// exactly Unknown, Refused, Incomplete and Unavailable.
type RepoState struct {
	// Kind is the answer.
	Kind RepoStateKind
	// TopLevel is the work tree's top level in the host's path spelling, as git printed it;
	// set for WorkTree only.
	TopLevel string
	// Refusal is the refusal sentence as the user reads it; set for Refused only.
	Refusal string
	// Err is the cause of a kind that is not an answer about the repository's shape.
	Err error
}

// repoStateArgs is the one git call State makes: whether root is inside a work tree, and that
// tree's top level.
var repoStateArgs = []string{"rev-parse", "--is-inside-work-tree", "--show-toplevel"}

// State reports what git is at root, for a caller that has already resolved (and fenced) its
// git. It runs one rev-parse on the data path under the caller's env — the command-config check
// is keyed on that env, so the caller's later runs are judged by the same check — and classifies
// the outcome: a refused repository is Refused, a check or run git did not finish is Incomplete,
// a non-zero exit or an exit 0 that does not name a work tree is NoRepository, and a probe that
// could not be launched or whose context ended is Unknown.
func (h Host) State(ctx context.Context, gitPath, root string, env []string, timeout time.Duration) RepoState {
	out, _, err := h.queryDiagnosed(ctx, gitPath, root, env, timeout, nil, repoStateArgs...)
	var (
		refused RefusedError
		exited  exitError
	)
	switch {
	case err == nil:
		return workTreeState(out)
	case errors.As(err, &refused):
		return RepoState{Kind: Refused, Refusal: refused.Sentence, Err: err}
	case errors.Is(err, ErrIncomplete):
		return RepoState{Kind: Incomplete, Err: err}
	case errors.As(err, &exited):
		return RepoState{Kind: NoRepository}
	}
	return RepoState{Kind: Unknown, Err: err}
}

// StateAt is State for a caller that has not resolved git: it resolves through [Host.Resolve]
// and reports Unavailable, with the resolution failure in Err, when that finds no usable git.
func (h Host) StateAt(ctx context.Context, root string, env []string, timeout time.Duration) RepoState {
	gitPath, err := h.Resolve(ctx, root)
	if err != nil {
		return RepoState{Kind: Unavailable, Err: err}
	}
	return h.State(ctx, gitPath, root, env, timeout)
}

// workTreeState reads a zero-exit answer to repoStateArgs. Only `true` followed by a non-empty
// path is a work tree; anything else — `false` with a top level under a foreign core.worktree, or
// no output at all — is no repository to work in.
func workTreeState(out string) RepoState {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || strings.TrimSpace(lines[0]) != "true" {
		return RepoState{Kind: NoRepository}
	}
	topLevel := strings.TrimSuffix(lines[1], "\r")
	if topLevel == "" {
		return RepoState{Kind: NoRepository}
	}
	return RepoState{Kind: WorkTree, TopLevel: filepath.FromSlash(topLevel)}
}

// subcommand names the git subcommand an argument list runs, for a failure message: the first
// argument that is not a leading global option. `-c` and `-C` take their value as the next
// argument and are skipped with it; any other argument starting with `-` (`--literal-pathspecs`,
// `--git-dir=<path>`) is skipped alone. A list of options only falls back to its first argument,
// so the message still names what was run. args must not be empty.
func subcommand(args []string) string {
	if at := subcommandAt(args); at >= 0 {
		return args[at]
	}
	return args[0]
}

// subcommandAt is the index of the subcommand in args by [subcommand]'s rule, or -1 when args
// holds leading global options only.
func subcommandAt(args []string) int {
	for i := 0; i < len(args); i++ {
		argument := args[i]
		if argument == "-c" || argument == "-C" {
			i++
			continue
		}
		if !strings.HasPrefix(argument, "-") {
			return i
		}
	}
	return -1
}

// CommandConfigName matches every config name whose VALUE is a program git executes — an
// sshCommand, an editor, a pager, an askpass, a filter or merge or diff driver, a credential
// helper, a gpg.program, an ssh signing-key command, the upload-pack pack-objects hook, the
// auto-gc recent-objects hook (gc.recentObjectsHook, run by the gc a `git commit` may start), a
// proxy command, a remote helper (remote.<name>.vcs, which git runs as
// git-remote-<vcs> and resolves against the working directory when the name holds a slash). A
// key that merely SELECTS one of those (a filter.<driver>.required, a .gitattributes attribute)
// names no program and runs nothing on its own, so it is deliberately absent.
//
// One member is answered differently from the rest: a merge driver (merge.<x>.driver) runs only
// on a content merge, so it is neutralised on every call and refuses only a merge-capable argv
// (judgeCommandConfig) instead of the whole repository.
//
// Two classes are deliberately absent for their own reasons. core.hooksPath and core.fsmonitor
// are neutralised by hardeningOptions above, so refusing them as well would cost a repository
// its git tools for a key that can no longer reach a program. (A config-defined hook,
// hook.<name>.command, is present: the emptied hooks path does not reach it.) alias.* cannot shadow a builtin
// subcommand, and every subcommand these callers invoke is a builtin, so a repo-local alias
// never changes what apogee's own argv runs.
//
// The source string must stay POSIX-ERE-compatible — plain ( ) groups, no (?: — because the
// tools tests hand it to git verbatim (`git config --get-regexp`, internal/tools/git_test.go's
// global-scope guards), where git compiles it with regcomp; the probe itself lists every key and
// re-checks each against this compiled form. That source is [gitconfigkeys.Source], the one
// catalogue in internal/gitconfigkeys: the shell write view builds its own
// [security.GitCommandConfigName] from the same package — the same names PLUS
// core.hookspath, core.fsmonitor, interactive.difffilter, the include paths and the
// program-reaching remote/url/protocol/submodule keys (remote.<n>.uploadpack/receivepack,
// protocol.allow, protocol.ext.allow, ext:: url rewrites, submodule.<n>.update) and the
// porcelain program keys (browser/man/guitool/mergetool/difftool tools, sendemail.*cmd and
// sendemail.smtpserver, instaweb.httpd, instaweb.modulepath, imap.tunnel,
// trailer.<key>.cmd/.command), because a `git config` line that sets one is a write into
// .git/config whatever the hardening options do to it afterwards. The string is in
// internal/gitconfigkeys, a leaf both packages import, because this package imports security and
// security could never import this one.
var CommandConfigName = regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.Source))

// maxNamedCommandKeys caps how many config keys a refusal names, so a repository that defines
// a thousand of them cannot turn the refusal sentence into the whole result.
const maxNamedCommandKeys = 5

// commandConfigProbes memoises the repo-local command-config probe, keyed by the git binary, the
// repository root AND the caller's extra environment together — the same root probed with a
// different git is a different question, a Driver may hold several roots at once, and a run
// redirected by GIT_DIR asks about a DIFFERENT repository than the plain run in the same
// directory does. Each value is a commandConfigProbe, which every reader treats as read-only.
//
// Why memoise at all: Capture is the choke point EVERY git tool call passes through, and the
// probe costs three subprocesses of its own — so probing per call would multiply the process
// cost of every git tool (a git_commit runs four real git commands).
//
// Why the memo is keyed on the config's identity rather than on the process: the writer that
// matters never goes through this package. A confined terminal running an opaque program can
// write a filter.<x>.clean into .git/config after the first probe — a write the shell write view
// cannot see — and a memo held for the process lifetime would serve the stale clean answer to the
// next git TOOL, unconfined and on the host, whose add or diff then executes it. So each answer
// carries the fingerprints (fileprint) of the files that DECIDED it — the scope files, HEAD and
// every include they name, present or absent — and probeCommandConfig re-stats them on every
// call, serving the cache only while every print still matches. Invalidating after the
// write-capable calls that pass through this package instead would miss exactly that writer.
//
// Why a probe that reached no repository is never stored: it has no file to fingerprint — git
// named none, and no .git path is assumed or directory printed in its place — so its empty
// answer would hold for the process lifetime, and a `git init` in root or an ancestor followed
// by a command-valued key would let the next git TOOL execute that program unconfined. Such a
// probe costs one subprocess (configFiles' rev-parse) and no listing, so re-running it per call
// is cheap.
//
// Two goroutines probing the same not-yet-probed key both run the probe and store the same
// answer; the duplicated work is wasted, never the outcome.
var commandConfigProbes sync.Map

// commandConfigProbe is one probe's answer: the command-valued names the repository's own
// config carries, the prints of the files that decided them, and whether the probe reached a
// repository at all — an unreached probe answers the call that ran it and is never memoised.
type commandConfigProbe struct {
	names   []string
	prints  []fileprint
	reached bool
}

// holds reports whether every file the answer depends on still prints as it did when the probe
// ran. No prints at all on a reached probe — git exited zero but named no file, as a fake git in
// a test does — holds trivially; an unreached probe is never stored, so never asked.
func (p commandConfigProbe) holds() bool {
	for _, print := range p.prints {
		if !print.holds() {
			return false
		}
	}
	return true
}

// fileprint is the identity of one file the probe's answer depends on, as os.Stat reports it:
// size, modification time, mode, the inode/device pair os.SameFile compares and — where the
// platform exposes it (changeTime) — the inode change time — so an edit in place, a rename over
// the file and a truncation each read as a change whatever the clock's granularity. ctime is the
// field a writer cannot put back: a same-length rewrite that restores the mtime with a utimes
// call still moves it. An absent file is a print of its own: git skips a missing include silently, so
// the file the model creates later must be watched from the start. A stat that failed for any
// other reason keeps no info and never matches, which re-probes.
type fileprint struct {
	path   string
	absent bool
	info   os.FileInfo
}

// takeFileprint stats path into its print.
func takeFileprint(path string) fileprint {
	info, err := os.Stat(path)
	switch {
	case err == nil:
		return fileprint{path: path, info: info}
	case errors.Is(err, os.ErrNotExist):
		return fileprint{path: path, absent: true}
	default:
		return fileprint{path: path}
	}
}

// holds re-stats the file and reports whether it still prints as it did.
func (p fileprint) holds() bool {
	now := takeFileprint(p.path)
	if p.absent || now.absent {
		return p.absent && now.absent
	}
	if p.info == nil || now.info == nil {
		return false
	}
	return os.SameFile(p.info, now.info) &&
		p.info.Size() == now.info.Size() &&
		p.info.ModTime().Equal(now.info.ModTime()) &&
		p.info.Mode() == now.info.Mode() &&
		sameChangeTime(p.info, now.info)
}

// sameChangeTime reports whether two stats of one file carry the same inode change time. A
// platform without one (changeTime) compares equal, leaving the rest of the print to decide.
func sameChangeTime(then, now os.FileInfo) bool {
	thenCtime, thenOK := changeTime(then)
	nowCtime, nowOK := changeTime(now)
	return thenOK == nowOK && thenCtime.Equal(nowCtime)
}

// admitCommandConfig judges one run of args at root under env against the repository it would
// actually reach: the overrides the run must carry, or the model-facing refusal sentence —
// [CommandConfigIncompleteRefusal] when the probe could not complete, otherwise
// judgeCommandConfig's verdict on the names the probe found. An admitted run in a repository the
// probe reached, whose env redirects no GIT_DIR, also carries the effective line-ending pairs
// (lineEndingPairs) ahead of the judge's overrides.
func (h Host) admitCommandConfig(ctx context.Context, gitPath, root string, env, args []string) (overrides []string, refusal string, err error) {
	names, reached, refusal, err := h.probeCommandConfig(ctx, gitPath, root, env)
	if err != nil || refusal != "" {
		return nil, refusal, err
	}
	overrides, refusal = judgeCommandConfig(names, args)
	if refusal != "" || !reached || redirectsGitDir(env) {
		return overrides, refusal, nil
	}
	return append(h.lineEndingPairs(ctx, gitPath, root, env), overrides...), "", nil
}

// lineEndingRead is the one git call that reads the effective [gitconfigkeys.LineEndingKeys]
// values: every scope's entry for each key, lowest precedence first, so the LAST one per key is
// the value git itself would use. It lists config and executes nothing.
var lineEndingRead = []string{
	"config", "-z", "--get-regexp", gitconfigkeys.Anchored(gitconfigkeys.LineEndingSource),
}

// lineEndingPairs reads the effective line-ending values of the repository the run at root under
// env reaches — system, global and repository config together, git's own precedence deciding —
// and returns one `-c key=value` pair per key whose value is documented
// ([gitconfigkeys.LineEndingValueIsDocumented]), in table order. hardeningEnv drops the system
// config whole, and with it Git for Windows' `core.autocrlf=true`, so without these pairs a CRLF
// checkout reads as modified. Carrying the effective value rather than the system one alone keeps a
// global or repository value winning over it, and no other system key is read.
//
// The read runs without GIT_CONFIG_NOSYSTEM and with the operator's GIT_CONFIG_SYSTEM passed
// through, ahead of the caller's env, which still comes last. It is never memoised: gitexec knows
// no print of the system and global files to key a memo on. A read that fails, times out, wedges,
// overruns the cap or exits non-zero (no key set) yields no pairs and never refuses or fails the
// call.
func (h Host) lineEndingPairs(ctx context.Context, gitPath, root string, env []string) []string {
	spec := h.runSpec(gitPath, root, nil, probeTimeout, true, CaptureOptions{}, nil, lineEndingRead...)
	spec.Env = h.SafeEnv(root)
	if system, ok := os.LookupEnv("GIT_CONFIG_SYSTEM"); ok {
		spec.Env = append(spec.Env, "GIT_CONFIG_SYSTEM="+system)
	}
	spec.Env = append(spec.Env, env...)
	res, err := h.spawn(ctx, spec)
	if err != nil || res.TimedOut || res.DrainWedged || res.Truncated || res.ExitCode != 0 {
		return nil
	}
	return parseLineEndingPairs(res.Stdout)
}

// parseLineEndingPairs turns a `config -z --get-regexp` listing — <key>\n<value>\0 per entry, or
// <key>\0 for a bare key, which git reads as boolean true — into the `-c key=value` pairs of the
// keys whose LAST value is documented. An undocumented last value carries nothing for its key,
// never an earlier scope's value. The bytes after the final NUL are never an entry.
func parseLineEndingPairs(listing string) []string {
	entries := strings.Split(listing, "\x00")
	effective := make(map[string]string, len(gitconfigkeys.LineEndingKeys))
	for _, entry := range entries[:len(entries)-1] {
		key, value, valued := strings.Cut(entry, "\n")
		if !valued {
			value = "true"
		}
		effective[strings.ToLower(key)] = value
	}
	var pairs []string
	for _, key := range gitconfigkeys.LineEndingKeys {
		if value, ok := effective[key.Name]; ok && gitconfigkeys.LineEndingValueIsDocumented(key.Name, value) {
			pairs = append(pairs, "-c", key.Name+"="+value)
		}
	}
	return pairs
}

// redirectsGitDir reports whether env points the run at another repository through GIT_DIR — the
// snapshot store's runs — whose bytes must round-trip exactly, so no line-ending pair reaches it.
// The name is compared case-insensitively, as Windows reads environment names.
func redirectsGitDir(env []string) bool {
	return slices.ContainsFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, "GIT_DIR")
	})
}

// judgeCommandConfig decides a run of args in a repository whose own config carries the
// command-valued names. Any name other than a neutralisable merge driver refuses the run with
// [CommandConfigRefusal] naming every key, as the whole class did before 2026-11-18. A repository
// carrying merge drivers alone is admitted with one `-c merge.<x>.driver=` pair per driver — an
// empty driver value makes git print `cannot run :` instead of executing anything, and git still
// exits zero on every read verb — except an argv whose job is a content merge
// (mergeCapableVerb), which is refused with [MergeDriverRefusal] so the merge fails with a
// sentence rather than git's own `cannot run`. Security rests on the override alone: a
// merge-capable argv missing from that list costs a confusing error, never an execution.
func judgeCommandConfig(names, args []string) (overrides []string, refusal string) {
	var drivers []string
	for _, name := range names {
		if !neutralisableMergeDriver(name) {
			return nil, CommandConfigRefusal(names)
		}
		drivers = append(drivers, name)
	}
	if len(drivers) == 0 {
		return nil, ""
	}
	if verb, capable := mergeCapableVerb(args); capable {
		return nil, MergeDriverRefusal(verb, drivers)
	}
	overrides = make([]string, 0, 2*len(drivers))
	for _, driver := range drivers {
		overrides = append(overrides, "-c", driver+"=")
	}
	return overrides, ""
}

// mergeDriverName matches a merge.<x>.driver key as the probe's listing spells it (section and
// variable lowercased, subsection kept). The pattern is internal/gitconfigkeys'; which of its
// names can be neutralised is this package's rule (neutralisableMergeDriver).
var mergeDriverName = regexp.MustCompile(gitconfigkeys.Anchored(gitconfigkeys.MergeDriverSource))

// neutralisableMergeDriver reports whether name is a merge driver a `-c` override can empty. git
// splits a `-c` argument at its FIRST `=`, so a subsection holding one (merge.a=b.driver) would
// override some other key and leave the driver live: such a name stays in the refusing class.
func neutralisableMergeDriver(name string) bool {
	return mergeDriverName.MatchString(name) && !strings.Contains(name, "=")
}

// mergeCapableVerb names the subcommand of args and reports whether the argv can run a content
// merge, and so a merge driver: rebase, cherry-pick, revert, am and merge-tree always; merge and
// pull unless --ff-only; stash apply, pop and branch; checkout and switch with -m or --merge; apply
// with -3 or --3way. An argv carrying --abort or --quit unwinds and merges nothing, so it is never
// merge-capable. Options are read up to a `--`, past which every argument is a pathspec.
func mergeCapableVerb(args []string) (verb string, capable bool) {
	at := subcommandAt(args)
	if at < 0 {
		return "", false
	}
	verb, rest := args[at], args[at+1:]
	if end := slices.Index(rest, "--"); end >= 0 {
		rest = rest[:end]
	}
	carries := func(options ...string) bool {
		return slices.ContainsFunc(rest, func(argument string) bool { return slices.Contains(options, argument) })
	}
	if carries("--abort", "--quit") {
		return verb, false
	}
	switch verb {
	case "rebase", "cherry-pick", "revert", "am", "merge-tree":
		return verb, true
	case "merge", "pull":
		return verb, !carries("--ff-only")
	case "stash":
		action := ""
		if word := slices.IndexFunc(rest, func(argument string) bool { return !strings.HasPrefix(argument, "-") }); word >= 0 {
			action = rest[word]
		}
		return verb, action == "apply" || action == "pop" || action == "branch"
	case "checkout", "switch":
		return verb, carries("-m", "--merge")
	case "apply":
		return verb, carries("-3", "--3way")
	}
	return verb, false
}

// probeCommandConfig answers which command-valued names the repository the run at root under env
// would actually reach carries in its own config (repoLocalCommandConfig) and whether a repository
// was reached at all (a memoised answer always was), or the
// [CommandConfigIncompleteRefusal] sentence when the probe could not complete. It goes to git only when
// the (gitPath, root, env) triple has no memoised answer or a file that decided the memoised one
// has changed since.
//
// A FAILED probe is never cached. Its error is the subprocess contract's — ctx cancellation or a
// confinement-unavailable demotion — which says nothing about the repository, so caching it
// would let one cancelled Turn refuse every later git call on that root. Nor is an INCOMPLETE
// one (errIncompleteProbe): a slow or oversized answer refuses the call that ran it, and the next
// call asks git again. Nor is a probe that reached no repository: its empty answer serves the
// call that ran it only (commandConfigProbes).
//
// The memo key leaves the Host out on purpose (see Host): the answer describes the repository's
// files, and the fingerprints are what keep it honest.
func (h Host) probeCommandConfig(ctx context.Context, gitPath, root string, env []string) (names []string, reached bool, incompleteRefusal string, err error) {
	key := gitPath + "\x00" + root + "\x00" + strings.Join(env, "\x00")
	if cached, ok := commandConfigProbes.Load(key); ok {
		if probe := cached.(commandConfigProbe); probe.holds() {
			return probe.names, true, "", nil
		}
	}
	probe, err := h.repoLocalCommandConfig(ctx, gitPath, root, env)
	var incomplete errIncompleteProbe
	if errors.As(err, &incomplete) {
		return nil, false, CommandConfigIncompleteRefusal(incomplete.reason), nil
	}
	if err != nil {
		return nil, false, "", err
	}
	if probe.reached {
		commandConfigProbes.Store(key, probe)
	}
	return probe.names, probe.reached, "", nil
}

// errIncompleteProbe is the error probeGit returns for a probe call whose answer git did not
// finish giving; reason names the call and what cut it short. It never leaves the package:
// probeCommandConfig turns it into a refusal.
type errIncompleteProbe struct {
	reason string
}

// Error returns the reason.
func (e errIncompleteProbe) Error() string {
	return e.reason
}

// probeGit runs one of the probe's own git invocations with stdout split from the diagnostics,
// so a warning git prints can never pose as a record of the listing. It spawns through the Host,
// so a fake launcher scripts the probe's answers as it scripts the command's.
//
// A run that timed out, wedged its drain or overran the output cap returns errIncompleteProbe:
// whatever stdout holds is a prefix of git's answer at best, and the key or path that would
// refuse the call may be exactly the part that is missing. Only a run that finished is an answer,
// whatever its exit code.
func (h Host) probeGit(ctx context.Context, gitPath, root string, env []string, args ...string) (subprocess.SubprocessResult, error) {
	res, err := h.spawn(ctx, h.runSpec(gitPath, root, env, probeTimeout, true, CaptureOptions{}, nil, args...))
	if err != nil {
		return res, err
	}
	step := "git " + strings.Join(args[:min(len(args), probeStepWords)], " ")
	switch {
	case res.TimedOut:
		return res, errIncompleteProbe{reason: fmt.Sprintf("%s timed out after %s", step, probeTimeout)}
	case res.DrainWedged:
		return res, errIncompleteProbe{reason: step + ": output drain wedged"}
	case res.Truncated:
		return res, errIncompleteProbe{reason: fmt.Sprintf(
			"%s printed more than %d bytes", step, subprocess.MaxSubprocessOutputBytes,
		)}
	}
	return res, nil
}

// probeStepWords is how many of a probe call's arguments its incomplete-probe reason names —
// enough to tell `rev-parse --git-path` from `config --local` from `config --worktree`.
const probeStepWords = 2

// repoLocalCommandConfig lists the repo-local config names whose VALUE is a program git would
// execute (CommandConfigName) for the repository the run at root under env reaches, together
// with the prints of the files that decided the answer, by asking git itself rather than
// parsing .git/config — git is the only thing that agrees with git about includes, casing and
// quoting. Listing config executes none of them: a filter fires on add/checkout/diff and a
// credential helper on a network call, never on `git config`. The listing is listRepoLocal's —
// the one place the repository's own config is listed — whose one subprocess per scope yields
// the names, the include paths and the origins; its -z framing keeps an attacker-chosen VALUE
// from posing as a key (parseConfigListing).
//
// The scope files are printed BEFORE the listings, so a write racing a listing shows up as a
// mismatch on the next call rather than as a stale hit; the includes are only known afterwards.
//
// A root no repository reaches (configFiles reports it unreached) runs no listing at all: there is
// no repo-local config to list, and the answer comes back unreached so it is never memoised.
//
// A non-zero listing exit is the pass case, not an error: git exits 128 when the scope does not
// apply (--worktree on a git that refuses the option), so the probe reads the entries of the
// scopes that listed and skips listRepoLocal's exits — the lenient rule RepoLocalConfig does not
// share. The error return is the subprocess
// contract's — ctx cancellation or a confinement-unavailable demotion — or probeGit's
// errIncompleteProbe for a call that timed out, wedged its drain or overran the output cap, and
// either stops the caller, so a probe that could not run or could not finish never lets the real
// command run un-probed.
func (h Host) repoLocalCommandConfig(ctx context.Context, gitPath, root string, env []string) (commandConfigProbe, error) {
	files, top, reached, err := h.configFiles(ctx, gitPath, root, env)
	if err != nil {
		return commandConfigProbe{}, err
	}
	if !reached {
		return commandConfigProbe{}, nil
	}
	probe := commandConfigProbe{reached: true}
	for _, file := range files {
		probe.prints = append(probe.prints, takeFileprint(file))
	}

	listing, err := h.listRepoLocal(ctx, gitPath, root, env)
	if err != nil {
		return commandConfigProbe{}, err
	}
	var names, includes orderedSet
	for _, entry := range listing.entries {
		switch {
		case CommandConfigName.MatchString(entry.Key):
			names.add(entry.Key)
		case isIncludeKey(entry.Key) && entry.Value != "":
			includes.add(resolveInclude(top, entry.Origin, entry.Value))
		}
	}

	probe.names = names.list
	for _, path := range includes.list {
		probe.prints = append(probe.prints, takeFileprint(path))
	}
	return probe, nil
}

// configFiles asks git which files carry the repository's own config for the run at root under
// env — the --local and --worktree files, and HEAD, which decides whether an
// includeIf.onbranch:<b>.path include is followed — plus the work-tree top the listing's relative
// origins are spelled from. No .git/ path is assumed: a run redirected by GIT_DIR names that
// store's files and is fingerprinted by its own config. --show-toplevel comes LAST because it
// dies without a work tree (a bare store) after the paths have been printed, so the exit code is
// not consulted for the paths, which are read from whatever stdout holds: a relative path is
// relative to root, and a missing top (that bare store, whose origins are absolute anyway) falls
// back to root. A git that printed nothing names no file — and so no print, never root itself.
//
// reached is false only when rev-parse FINISHED having printed no path AND exited non-zero —
// root is no repository, or GIT_DIR names a store not yet created. That is the one answer with
// nothing to fingerprint, so the caller neither lists config for it nor memoises it. A zero exit
// that printed nothing (a fake git in a test) still counts as reached. A rev-parse that timed out,
// wedged or overran the cap is no answer at all: its errIncompleteProbe comes back as err, never
// as an unreached root.
func (h Host) configFiles(ctx context.Context, gitPath, root string, env []string) (files []string, top string, reached bool, err error) {
	res, err := h.probeGit(ctx, gitPath, root, env, "rev-parse",
		"--git-path", "config", "--git-path", "config.worktree", "--git-path", "HEAD", "--show-toplevel")
	if err != nil {
		return nil, "", false, err
	}
	var lines []string
	for _, line := range strings.Split(res.Stdout, "\n") {
		if line = strings.TrimRight(line, "\r"); line != "" {
			lines = append(lines, line)
		}
	}
	top = root
	if len(lines) > configFileCount {
		top = lines[configFileCount]
		lines = lines[:configFileCount]
	}
	for _, line := range lines {
		if !filepath.IsAbs(line) {
			line = filepath.Join(root, line)
		}
		files = append(files, filepath.Clean(line))
	}
	return files, top, len(files) > 0 || res.ExitCode == 0, nil
}

// configFileCount is how many --git-path answers configFiles asks rev-parse for ahead of the
// work-tree top.
const configFileCount = 3

// configEntry is one record of a `git config --show-origin --list -z` listing: the file it came
// from as git spells it — relative to the work-tree top, or absolute under GIT_DIR — the key as
// git canonicalises it, the value, and whether the key had one at all: a bare key (`[http]
// sslVerify` with no `=`) has none and git reads it as true, while `sslVerify =` has an empty
// value git reads as false.
type configEntry struct {
	origin, key, value string
	hasValue           bool
}

// parseConfigListing cuts a -z listing into its records: <origin>\0<key>\n<value>\0, or
// <origin>\0<key>\0 for a valueless key. Each record is cut at its FIRST newline — a value may
// hold newlines of its own — and the NUL framing is what keeps an attacker-chosen value from
// posing as a key. The bytes after the final NUL are never a record: nothing for a complete
// listing and a fake git's free-form echo in a test — both dropped, as is an origin that is no
// file (a `command line:` override). A listing that overran subprocess.MaxSubprocessOutputBytes
// never reaches here: probeGit refuses it as incomplete.
func parseConfigListing(listing string) []configEntry {
	tokens := strings.Split(listing, "\x00")
	tokens = tokens[:len(tokens)-1]
	entries := make([]configEntry, 0, len(tokens)/2)
	for i := 0; i+1 < len(tokens); i += 2 {
		origin, ok := strings.CutPrefix(tokens[i], "file:")
		if !ok {
			continue
		}
		key, value, hasValue := strings.Cut(tokens[i+1], "\n")
		entries = append(entries, configEntry{origin: origin, key: key, value: value, hasValue: hasValue})
	}
	return entries
}

// RepoLocalEntry is one entry of the repository's own config as [Host.RepoLocalConfig] lists it:
// the scope that read it ("local" or "worktree"), the file it came from as git spells it —
// relative to the work-tree top, an included file's path as the include joined it, or absolute
// under GIT_DIR — the key in git's listing form (section and variable lowercase, a subsection as
// written), the value, and whether the key had a value at all (false for a bare key).
type RepoLocalEntry struct {
	Scope, Origin, Key, Value string
	HasValue                  bool
}

// RepoLocalScopes are the config scopes listRepoLocal lists, in order — the REPOSITORY's own
// files, which is what the workspace bytes can carry, and so the scopes a command-valued key is
// refused from and the escalation trust guard reads. local is .git/config with whatever it
// include.path-s — followed only because the listing passes --includes, which a scoped read
// leaves off by default, so the probe's refusal reaches a key an included file carries and the
// include's own path joins the fingerprinted set; worktree is the per-worktree file, read only
// where the worktreeConfig extension is on and otherwise either a duplicate of local or an
// outright error. local comes first because a worktree listing on a repository without the
// extension is the local listing again and is told apart by the origins local already showed.
// The operator's global and system scopes are deliberately absent: that config is theirs, on the
// same trust boundary the hardeningEnv comment draws.
var RepoLocalScopes = []string{"local", "worktree"}

// repoLocalListing is listRepoLocal's answer: the entries of every scope whose listing exited
// zero, in scope order and undeduplicated, and one scopeExit per scope whose listing finished
// with a non-zero exit. What such an exit means is the caller's call.
type repoLocalListing struct {
	entries []RepoLocalEntry
	exits   []scopeExit
}

// scopeExit is one scope listing git finished with a non-zero exit: the scope that ran it and the
// exitError naming it ("config --<scope>").
type scopeExit struct {
	scope string
	err   exitError
}

// listRepoLocal runs `git config --<scope> --includes --show-origin --list -z` for every scope
// of RepoLocalScopes, for the run at root under env — the one place the repository's own config
// is listed. Every scope is listed whatever an earlier one exited, so a failed local listing
// never hides the worktree one from a caller that reads past it. A non-zero exit is reported,
// not judged: the command-config probe skips it and passes, RepoLocalConfig fails closed on it.
//
// The error return is probeGit's — a launch failure or cancelled ctx, or errIncompleteProbe for
// a listing that timed out, wedged its drain or overran the output cap — and stops the listing at
// once: such a listing is no answer, and each caller returns it unchanged.
//
// It asks configFiles nothing: each caller has already asked it whether root is reached, and the
// probe prints the scope files before any listing runs.
func (h Host) listRepoLocal(ctx context.Context, gitPath, root string, env []string) (repoLocalListing, error) {
	var listing repoLocalListing
	for _, scope := range RepoLocalScopes {
		res, err := h.probeGit(ctx, gitPath, root, env,
			"config", "--"+scope, "--includes", "--show-origin", "--list", "-z")
		if err != nil {
			return repoLocalListing{}, err
		}
		if res.ExitCode != 0 {
			listing.exits = append(listing.exits, scopeExit{scope: scope, err: exitError{
				subcommand: "config --" + scope,
				code:       res.ExitCode,
				output:     strings.TrimSpace(res.CombinedOutput),
			}})
			continue
		}
		for _, entry := range parseConfigListing(res.Stdout) {
			listing.entries = append(listing.entries, RepoLocalEntry{
				Scope: scope, Origin: entry.origin, Key: entry.key, Value: entry.value, HasValue: entry.hasValue,
			})
		}
	}
	return listing, nil
}

// RepoLocalConfig lists every entry of the repository's OWN config for the run at root under env
// — the --local and --worktree scopes, includes followed — with the scope, origin, key and value
// of each, for a caller that judges keys other than [CommandConfigName]'s (the escalation trust
// guard of ADR 0113 decision 8). The operator's global and system config is never listed. It
// shares the command-config probe's listing (listRepoLocal) but not its answer: it is not
// memoised, fingerprints nothing and never refuses a call itself, so it adds no subprocess to an
// ordinary git call.
//
// Each listing is -z framed (parseConfigListing), so a value holding a newline and a
// `key=value` line cannot pose as a key. A --worktree entry whose origin the --local listing
// already showed is dropped: without the worktreeConfig extension git lists .git/config — and
// every file it includes — again under --worktree.
//
// A root no repository reaches returns no entries and no error: there is no repo-local config.
// Otherwise every answer that is not a complete listing is an error, so a caller that must fail
// closed never reads a partial list as a clean one: a launch failure or cancelled ctx, a listing
// that timed out, wedged its drain or overran the output cap, a --local listing that exited
// non-zero, and a --worktree listing that exited non-zero while the per-worktree config file
// exists. A --worktree listing that exits non-zero with no such file is the pass case — git
// refuses the scope where the extension is off and several work trees share .git/config, which
// --local has already listed.
func (h Host) RepoLocalConfig(ctx context.Context, gitPath, root string, env []string) ([]RepoLocalEntry, error) {
	files, _, reached, err := h.configFiles(ctx, gitPath, root, env)
	if err != nil {
		return nil, err
	}
	if !reached {
		return nil, nil
	}

	listing, err := h.listRepoLocal(ctx, gitPath, root, env)
	if err != nil {
		return nil, err
	}
	for _, exit := range listing.exits {
		if exit.scope == "worktree" && !worktreeConfigExists(files) {
			continue
		}
		return nil, exit.err
	}

	var entries []RepoLocalEntry
	localOrigins := make(map[string]bool)
	for _, entry := range listing.entries {
		if entry.Scope == "local" {
			localOrigins[entry.Origin] = true
		} else if localOrigins[entry.Origin] {
			continue
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// worktreeConfigExists reports whether the per-worktree config file configFiles named — its
// second --git-path answer — is present. A git that named fewer files names none.
func worktreeConfigExists(files []string) bool {
	if len(files) < 2 {
		return false
	}
	_, err := os.Lstat(files[1])
	return err == nil
}

// isIncludeKey reports whether key is an include.path or includeIf.<condition>.path key — the
// two forms git follows into another file — as the listing lowercases them.
func isIncludeKey(key string) bool {
	return key == "include.path" ||
		(strings.HasPrefix(key, "includeif.") && strings.HasSuffix(key, ".path"))
}

// resolveInclude turns an include value into the path git opens for it: a leading ~/ is the
// home directory, a relative path is relative to the config file that carries it, and a
// relative origin is itself spelled from top. A nested include is listed with the included file
// as its origin, so it resolves the same way.
func resolveInclude(top, origin, value string) string {
	if rest, ok := strings.CutPrefix(value, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	carrier := origin
	if !filepath.IsAbs(carrier) {
		carrier = filepath.Join(top, carrier)
	}
	return filepath.Join(filepath.Dir(carrier), value)
}

// orderedSet collects strings once each, in first-seen order — the probe's names and include
// paths, which a repository may repeat across scopes.
type orderedSet struct {
	seen map[string]struct{}
	list []string
}

// add records value unless it was seen before.
func (s *orderedSet) add(value string) {
	if s.seen == nil {
		s.seen = make(map[string]struct{})
	}
	if _, dup := s.seen[value]; dup {
		return
	}
	s.seen[value] = struct{}{}
	s.list = append(s.list, value)
}

// CommandConfigRefusal is the model-facing sentence for a repository whose own config names a
// program git would execute. Like the exec fence's refusal it NAMES what it refused — a message
// that only said "refused" would send the model retrying the same call — and states the rule,
// including the half that still works, so the operator's own global config is not read as broken.
func CommandConfigRefusal(names []string) string {
	return commandConfigRefusalLead + namedKeys(names) + "). " +
		"Repo-local command-valued keys are refused for every git tool; the operator's global git config is untouched and still applies."
}

// commandConfigRefusalLead opens every [CommandConfigRefusal] sentence, up to the keys it names.
const commandConfigRefusalLead = "git refused: this repository's own config names a program git would execute ("

// MergeDriverRefusal is the model-facing sentence for a merge-capable argv — verb is its
// subcommand — in a repository whose own config names the merge drivers in names and no other
// command-valued key. It names the keys as [CommandConfigRefusal] does and states the rest of the
// rule: every other git call still runs, with those drivers neutralised, and a merge driver the
// operator's global config names is theirs and still runs. It is a refusal that stands while the
// config does, never an incomplete one.
func MergeDriverRefusal(verb string, names []string) string {
	return refusalPrefix + verb + mergeDriverRefusalMid + namedKeys(names) + "). " +
		"Repo-local merge drivers are neutralised on every other git call; a merge driver in the operator's global git config still runs."
}

// refusalPrefix opens every refusal sentence this package renders.
const refusalPrefix = "git refused: "

// mergeDriverRefusalMid follows the verb in every [MergeDriverRefusal] sentence, up to the keys
// it names.
const mergeDriverRefusalMid = " would run the merge driver this repository's own config names ("

// namedKeys renders the keys a refusal names, capped at maxNamedCommandKeys with a count of the
// rest.
func namedKeys(names []string) string {
	if len(names) <= maxNamedCommandKeys {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(names[:maxNamedCommandKeys], ", "), len(names)-maxNamedCommandKeys)
}

// IsCommandConfigRefusal reports whether text is a refusal that stands while the repository's own
// config does — a [CommandConfigRefusal] or a [MergeDriverRefusal] — rather than a
// [CommandConfigIncompleteRefusal], which the next call asks again, or anything git itself
// printed. Its one production caller is cmd/apogee's Rebase, which reads a captured run's output
// for a merge-driver refusal: that refusal is per argv, not a state of the repository. A caller
// asking what is at a root reads a [RepoState] from [Host.State] or [Host.StateAt] instead, and a
// data-path caller matches [RefusedError] with errors.As.
func IsCommandConfigRefusal(text string) bool {
	if strings.HasPrefix(text, commandConfigRefusalLead) {
		return true
	}
	rest, ok := strings.CutPrefix(text, refusalPrefix)
	if !ok {
		return false
	}
	_, after, ok := strings.Cut(rest, " ")
	return ok && strings.HasPrefix(after, strings.TrimPrefix(mergeDriverRefusalMid, " "))
}

// CommandConfigIncompleteRefusal is the model-facing sentence for a call whose command-config
// probe could not complete — reason names the probe call and what cut it short. It shares
// [CommandConfigRefusal]'s "git refused:" prefix and is a refusal, not a pass: the part of the
// answer git never delivered may be exactly the key that names a program. It is never memoised,
// so the next call probes afresh.
func CommandConfigIncompleteRefusal(reason string) string {
	return fmt.Sprintf(incompleteRefusalLead+"%s). "+
		"No git tool runs on a repository that check could not finish; the next git call checks again.",
		reason)
}

// incompleteRefusalLead opens every [CommandConfigIncompleteRefusal] sentence, up to the reason.
// It is what isIncompleteRefusal matches, so the sentence and its predicate cannot drift apart.
const incompleteRefusalLead = "git refused: the check of this repository's own config for programs git would execute did not complete ("

// ErrIncomplete is matched (errors.Is) by the error of a Run, RunTo, RunDiagnosed or Query whose
// git gave no complete answer for a reason outside the repository: the run timed out, wedged its
// output drain, overran the output cap (subprocess.MaxSubprocessOutputBytes on a capped stdout;
// RunTo streams uncapped and never overruns), or was refused because its command-config check did
// not complete ([CommandConfigIncompleteRefusal]). After a timeout, a wedged drain or an unfinished
// check the next call may well answer, so a caller that caches its answer leaves such a failure
// uncached; an overrun is the same on every retry — the answer is simply larger than the cap — so a
// caller that needs the whole payload streams it through RunTo instead of asking again. The
// wrapping error's text is the run's own — the sentinel adds nothing to the message.
var ErrIncomplete = errors.New("apogee: gitexec: git gave no complete answer")

// RefusedError is the error of a Run, RunTo, RunDiagnosed or Query that apogee refused to launch
// because of the repository's own command config: a key naming a program git would execute
// ([CommandConfigRefusal]) or a merge driver an argv that can merge would run
// ([MergeDriverRefusal]). A caller matches it with errors.As instead of reading the text. It
// stands while the repository's config does, so it never matches [ErrIncomplete]; a check that
// did not complete is that sentinel's failure, and a git that is absent or fenced is neither.
type RefusedError struct {
	// Sentence is the refusal as the user reads it, byte for byte what the capture path prints.
	Sentence string
}

// Error returns the refusal sentence.
func (e RefusedError) Error() string {
	return e.Sentence
}

// incompleteError is a failure that matches [ErrIncomplete] while keeping its own text.
type incompleteError struct {
	text string
}

// Error returns the failure's own text.
func (e incompleteError) Error() string {
	return e.text
}

// Unwrap returns [ErrIncomplete], which is what lets errors.Is match the failure.
func (e incompleteError) Unwrap() error {
	return ErrIncomplete
}

// isIncompleteRefusal reports whether text is a [CommandConfigIncompleteRefusal] — a probe that
// could not finish, which the next call asks again — rather than a [CommandConfigRefusal], which
// stands while the repository's config does. It sorts the data path's refusals into an error
// matching [ErrIncomplete] and a [RefusedError]; a caller outside the package reads those, or a
// [RepoState]'s kind, never the sentence.
func isIncompleteRefusal(text string) bool {
	return strings.HasPrefix(text, incompleteRefusalLead)
}
