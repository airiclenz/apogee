package subprocess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitlogin"
	"github.com/airiclenz/apogee/internal/platform"
)

// Ceilings for a single subprocess call, bounding what one execution tool call can do so
// it cannot exhaust memory or run unbounded.
const (
	// MaxSubprocessOutputBytes caps the combined stdout+stderr a subprocess call surfaces
	// to the model — a noisy command cannot flood the context window.
	MaxSubprocessOutputBytes = 256 * 1024
	// DefaultSubprocessTimeout bounds a subprocess call when the caller names no timeout;
	// the §2.4 teardown reaps the process group when it fires.
	DefaultSubprocessTimeout = 120 * time.Second
	// MaxSubprocessTimeout is the hard ceiling on a caller-named timeout. It is sized for the
	// slowest hardware apogee is built for rather than for a developer laptop: a cold toolchain
	// build on a throttled single-board box — an empty module and build cache, one or two usable
	// cores — runs well past ten minutes, and a caller that asks for that much is honoured rather
	// than cut short at a budget no such machine can meet. A run that answers quickly pays
	// nothing for the headroom, since the ceiling is only ever spent by a run that hangs.
	MaxSubprocessTimeout = 3600 * time.Second
)

// SubprocessSpec is the platform-agnostic description of one subprocess execution: the argv
// to run, the working directory, the per-call timeout, and the optional stdin. The execution
// tools (terminal, python-exec) build a spec and hand it to RunSubprocess, which owns the
// confinement handoff and the process-group teardown so each tool stays a thin front-end.
type SubprocessSpec struct {
	// Argv is the fully-resolved command and arguments (Argv[0] is the program). It is
	// never empty when a caller reaches RunSubprocess.
	Argv []string
	// Dir is the working directory; empty means the process inherits the caller's.
	Dir string
	// Timeout bounds the run; zero means DefaultSubprocessTimeout.
	Timeout time.Duration
	// Stdin, when non-empty, is fed to the process on its standard input.
	Stdin string
	// Env, when non-nil, is the exact environment the process runs with (each entry
	// "KEY=value"); nil means it inherits the caller's environment. EVERY tool that runs
	// something for the MODEL sets it — none of them inherits whole: git and the Go toolchain
	// take an allowlist scoped by platform.Host.ScopeEnv; the shell and interpreter tools take
	// internal/tools' subprocessEnvScopedPath — the caller's environment minus every credential
	// variable (apogee's own and the host-configured ones), with the child's PATH scoped out of
	// the workspace; and the test runner takes subprocessEnv, the same minus the credentials,
	// because a test suite needs the toolchain variables its user's shell has but no subprocess
	// of the model's needs apogee's key. On a CONFINED run whose box names a ScratchDir, the
	// funnel appends ScratchEnv's temp and cache entries on top of whichever of those it was
	// handed (or the inherited environment); an unconfined run gets exactly what is here.
	Env []string
	// SplitStdout asks for the child's standard output to be captured ON ITS OWN
	// (SubprocessResult.Stdout) instead of interleaved with stderr. A caller that CONSUMES the
	// output as a payload sets it — a caller splicing a child's stdout into a file it will
	// write needs it clean, since a diagnostic in the middle of that would land in the file as
	// if it were code. The execution tools leave it false: they SHOW the model what a command
	// printed, and the interleaved order is the truthful one there — with the confined-run
	// exception: a CONFINED run's stderr passes through the denial watch on its own copier, so
	// its two streams land in CombinedOutput write by write, no longer strictly byte-interleaved
	// (see CappedBuffer). RunSubprocessTo implies it: there the payload leaves through the
	// caller's writer instead.
	SplitStdout bool
	// DecodeConsoleOutput asks for each line of CombinedOutput that is not valid UTF-8 to be
	// decoded from ConsoleCodepage (platform.DecodeConsoleOutput), so a Windows console program
	// that prints in the OEM codepage reaches the model as text rather than mojibake. Valid UTF-8
	// lines in the same capture pass untouched, and the truncation marker and any diagnostic the
	// run appends are added after the decode, never through it. Only a caller that SHOWS the
	// model what a command printed sets it — the terminal tool; a caller that consumes the bytes
	// (a reaction's JSON payload, git, run_tests, python_exec) leaves it false and keeps them raw.
	DecodeConsoleOutput bool
	// ConsoleCodepage is the codepage DecodeConsoleOutput decodes from. Zero means
	// platform.ConsoleOutputCodepage(), which every production caller leaves it at — 65001, a
	// pass-through, off Windows; a test names one (850) to reach the decode on any host. It is
	// ignored while DecodeConsoleOutput is false.
	ConsoleCodepage uint32
	// WatchMergedStdout asks a CONFINED run to watch its standard output for a denial too, not
	// its stderr alone: a caller whose shell line merges its own streams (`2>&1`, `>&2`, `&>`,
	// `|&`) AND chains more commands after the merge sets it, because such a line's denials
	// reach stdout, where the stderr-only watch never sees them, ahead of commands that run on;
	// a single command or pipeline with a merge leaves it false. That second watch is the stricter one
	// (platform.NewAnchoredDenialKillWriter): a stdout line must END in the anchored denial
	// signature — a bare errno name mid-line never kills, since stdout is still the command's
	// data. It is ignored on an unconfined run, and on a run whose stdout is a payload
	// (SplitStdout, RunSubprocessTo), which never merges into what the model reads. Left false,
	// stdout stays unwatched (ADR 0056 D2).
	WatchMergedStdout bool
	// Cmdline, when non-empty, is the verbatim process command line to launch Argv with
	// instead of letting os/exec join it (platform.Shell.CommandLine). It is empty on
	// POSIX and for any argv that is a real argv; a caller handing a SHELL LINE to
	// cmd.exe on Windows sets it, because os/exec's argv joining mangles the quotes the
	// shell needs (cmdline_other.go).
	Cmdline string
	// FailFast reports that the caller prepended platform.FailFastPreamble to the line it is
	// running, so a non-zero exit may be the preamble aborting the script at its first failed
	// command rather than the line as a whole finishing badly. It rides through onto the
	// result, where the caller's rendering says so on the exit-code line — the model acts on the
	// last tool result, not on a system-prompt line from a dozen calls earlier. Only the
	// terminal's POSIX branch sets it: python_exec, git and the Console family prepend nothing.
	FailFast bool
	// NoTerminal asks for the child to start with no controlling terminal, confined or not: on
	// POSIX it is made the leader of a new session (Setsid in place of the teardown's Setpgid,
	// session_unix.go), so a /dev/tty open fails and nothing it runs can prompt on — or read —
	// the operator's terminal; the §2.4 group kill still reaches it, a session leader's PGID
	// being its PID. A run apogee starts on its own sets it — a background git fetch, whose ssh
	// would otherwise ask for a passphrase behind the TUI. On Windows, which has no sessions, it
	// is a no-op. A confined run is started this way whatever it says.
	NoTerminal bool
	// NewTeardown builds the per-run process-tree teardown for the cmd, before the process
	// starts. Nil means platform.NewProcessTeardown (one per build tag), which every production
	// caller leaves it at; a test sets it to hand out a fake platform.ProcessTeardown and observe
	// the release lifecycle on every OS, without a package var other tests also read.
	NewTeardown func(*exec.Cmd) platform.ProcessTeardown
	// WaitDelay bounds the post-exit drain: how long Wait keeps copying output after the
	// process has exited (or been killed) while something it left running still holds the
	// pipe. Zero — or any non-positive value — means platform.ProcessWaitDelay, which every
	// production caller leaves it at; a test shrinks it to reach the drain-wedged path in
	// milliseconds without reassigning a value other tests also read.
	WaitDelay time.Duration
}

// SubprocessResult is the captured outcome of one subprocess execution.
type SubprocessResult struct {
	// CombinedOutput is stdout and stderr interleaved (capped), what the model reads — write by
	// write rather than byte by byte on a CONFINED run, whose stderr arrives through the denial
	// watch's own copier (see CappedBuffer). A spec
	// that split the streams (SplitStdout), and every RunSubprocessTo run, leaves it holding
	// stderr ALONE — that caller took the child's stdout as data, so what remains here is only
	// what the command complained.
	CombinedOutput string
	// Stdout is the child's standard output alone (capped), captured only when the spec set
	// SplitStdout; it is empty for every caller that reads CombinedOutput, and for a
	// RunSubprocessTo run, whose stdout went to the caller's own writer.
	Stdout string
	// ExitCode is the process exit status; 0 on success, the child's code on a clean
	// non-zero exit, and -1 when the process was killed by a signal (e.g. a timeout), when it
	// never started, or when exec's copy of its input or output failed on an uncancelled run —
	// the last two with the cause appended to CombinedOutput as one line.
	ExitCode int
	// TimedOut reports that the run was cut short by its own timeout (vs the model's ctx).
	TimedOut bool
	// DrainWedged reports that the process had exited but something it left running was still
	// holding the output pipe when the spec's WaitDelay expired, so exec cut the drain
	// short and killed what was left. The captured output may be missing its tail, and the run
	// is not a success however cleanly the leader itself exited.
	DrainWedged bool
	// Truncated reports that the buffer holding the child's standard output overran
	// MaxSubprocessOutputBytes and discarded the rest — Stdout under SplitStdout, CombinedOutput
	// otherwise. The kept text then ends in the cap's truncation marker rather than in what the
	// child printed, so a caller parsing it as data must not read it as the whole answer. A
	// RunSubprocessTo run never sets it: its stdout went to the caller's writer uncapped.
	Truncated bool
	// Confined reports that the run actually executed inside the confinement fence — a
	// Confinement handle was on ctx and its Confiner wrapped the cmd before it started.
	// A caller's denial rendering keys on it to label a likely OS denial (EPERM-shaped output on
	// a failed confined run) so the model learns WHY a write outside the box failed; an
	// unconfined run must never carry that label, however EPERM-shaped its output.
	Confined bool
	// OverrideApplied reports that the confined spawn appended the git config override that makes
	// the child's git skip Git Credential Manager (ConfinementHandoff) — the operator's effective
	// git config named such a helper. The empty askpass entries every confined spawn carries
	// (ConfinementHandoff) do not set it. A caller's git login rendering keys on it only for a failed
	// git network verb whose output names no failure at all (its stderr discarded); git's own login
	// text labels any Confined run, override or not. It is always false on an unconfined run.
	OverrideApplied bool
	// Box is the confinement policy the run actually executed under, carried through so the
	// denial labels can name the writable roots BY PATH instead of describing them. It is the
	// zero box on an unconfined run, where no label is rendered at all.
	Box domain.ConfinementBox
	// DenialStopped reports that the live kill-on-denial watch on a CONFINED run matched an
	// OS-denial signature and issued the process-group kill (fix A of the 2026-08-22
	// workspace-clobber incident). The caller's rendering keys on it for the definitive
	// stopped-by-confinement label — but only on a non-zero exit: a run that still finished
	// cleanly (the match landed after the process was already done, or matched output that
	// was not a fatal denial) keeps its success result untouched.
	DenialStopped bool
	// FailFast carries the spec's FailFast through to the rendering: the run was launched under
	// the fail-fast preamble, so the caller can tell the model that a non-zero exit stopped the
	// rest of the line. It says nothing about whether the preamble actually fired — a line whose
	// LAST command failed exits the same way — so the note it drives is worded as the mode that
	// was in force, not as a verdict on which command failed.
	FailFast bool
	// Dir is the working directory the run was launched in (SubprocessSpec.Dir), carried
	// through so a caller's rendering can open with a `cwd:` line — a model that reads relative
	// paths in a command's output needs to know what they are relative to, and a `workdir` it
	// passed three calls ago is not where it looks. Empty for a result built by a caller that
	// never ran a process (a test table, a stub), where no line is rendered.
	Dir string
}

// RunSubprocess runs spec as a one-shot subprocess (ADR 0008 — fresh process per call, no
// persistent shell/REPL) and captures its combined output and exit code. It is the single
// place the §2.4 confinement-and-teardown contract is honoured for every execution tool:
//
//   - It builds an idiomatic *exec.Cmd with exec.CommandContext, owning all I/O (the
//     contract's tool-builds-and-runs-the-cmd model, §2.2).
//   - It wires the process-tree teardown (Setpgid + a negative-PID kill on POSIX, a Job
//     Object terminated on cancel on Windows, plus WaitDelay on both) so a cancelled or
//     timed-out command takes down every descendant that has not deliberately left the
//     container. The one documented escape is POSIX's: a descendant that calls
//     setsid/setpgid(0,0) is outside the group and outside the kill, so it survives the call
//     unsupervised — still inside whatever fence the Confiner installed, an accepted residual
//     rather than an enforcement gap (platform.NewProcessTeardown states it in full). A run
//     confined by the bwrap backend is the exception: its PID namespace dies with the run and
//     the escapee with it. Windows' Job Object denies breakaway and has no counterpart.
//   - If a Confinement handle is on ctx (the dispatch disposition installed it for an
//     Auto/confine subprocess call), it asks the Confiner to wrap the cmd before running.
//     A backend that cannot establish the box returns ErrConfinementUnavailable, which this
//     function propagates verbatim (wrapped) so dispatch can demote the call to Approval —
//     the "confine if you can, gate if you can't" runtime net (carried finding #2). The
//     subprocess is NOT run unconfined when confinement was required and failed — a handle
//     whose Confiner is nil is that same failure, reported rather than run around.
//   - On POSIX a confined run starts as the leader of a new session (Setsid in place of
//     Setpgid), so it has no controlling terminal: a confined command cannot open /dev/tty
//     and inject keystrokes into the operator's terminal. A spec that sets NoTerminal starts
//     an unconfined run the same way. The teardown is unchanged — the session leader's PGID
//     is its PID, the group the negative-PID kill aims at.
//
// The returned error is non-nil only for ctx cancellation (so the loop rolls the Turn back)
// or a confinement-unavailable demotion; a clean non-zero process exit is a normal result
// (ExitCode set), not a Go error — the model reads it and routes around it.
func RunSubprocess(ctx context.Context, spec SubprocessSpec) (SubprocessResult, error) {
	return run(ctx, spec, nil)
}

// RunSubprocessTo is RunSubprocess with the child's standard output streamed UNCAPPED to stdout
// instead of accumulated in the output cap. Everything else is identical — the same spec, the same
// confinement handoff, the same §2.4 teardown, the same timeout clamp — and stderr is still capped,
// so a runaway diagnostic stream is bounded exactly as it is on the capped path.
//
// It exists for the caller whose payload is the child's output rather than a report of it: a git
// archive or a blob read spliced into a file has no business being truncated at
// MaxSubprocessOutputBytes, and a caller that hands over a writer has stated where those bytes go
// and taken responsibility for bounding them. The run is therefore split-stdout by construction:
// SubprocessResult.CombinedOutput holds the diagnostics ALONE and SubprocessResult.Stdout is empty,
// whatever spec.SplitStdout says. A nil stdout writer discards the child's output.
//
// Writer errors are the writer's own to notice: an io.Writer that fails mid-stream stops the copy
// os/exec is doing and surfaces on the run the same way any other exec failure does — through the
// exit code and the diagnostics, never as a silent truncation.
func RunSubprocessTo(ctx context.Context, spec SubprocessSpec, stdout io.Writer) (SubprocessResult, error) {
	if stdout == nil {
		stdout = io.Discard
	}
	return run(ctx, spec, stdout)
}

// effectiveTimeout resolves the budget one run is governed by: a caller naming none takes
// DefaultSubprocessTimeout, and one naming more than the ceiling is cut back to
// MaxSubprocessTimeout. The clamp is silent — the caller reads the budget it was actually given
// off the timeout message when the run expires — which is the idiom the rest of the codebase
// already uses for a caller-named bound (http_request clamps the same way).
func effectiveTimeout(requested time.Duration) time.Duration {
	if requested <= 0 {
		return DefaultSubprocessTimeout
	}
	if requested > MaxSubprocessTimeout {
		return MaxSubprocessTimeout
	}
	return requested
}

// run is the body both entry points share. streamStdout non-nil is the streaming variant: the
// child's stdout goes there uncapped and never into a capped buffer.
func run(ctx context.Context, spec SubprocessSpec, streamStdout io.Writer) (SubprocessResult, error) {
	if err := ctx.Err(); err != nil {
		return SubprocessResult{}, err
	}
	if len(spec.Argv) == 0 {
		return SubprocessResult{}, fmt.Errorf("apogee: RunSubprocess: empty argv")
	}

	timeout := effectiveTimeout(spec.Timeout)

	// The run is governed by its own context (a child of the caller's, so a model-side
	// cancel still propagates) carrying the per-call timeout. The §2.4 teardown reaps the
	// process group when either fires.
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, spec.Argv[0], spec.Argv[1:]...)
	cmd.Dir = spec.Dir
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	if spec.Stdin != "" {
		cmd.Stdin = strings.NewReader(spec.Stdin)
	}
	// One capped buffer takes everything the child prints, so a runaway command cannot exhaust
	// memory through its output. A spec that split the streams gets a second one: stdout becomes
	// the caller's payload and `out` is left holding the diagnostics alone. The streaming variant
	// is that same split with the caller's writer standing in for the second buffer.
	var out, stdoutOnly CappedBuffer
	out.Limit = MaxSubprocessOutputBytes
	cmd.Stdout = &out
	cmd.Stderr = &out
	switch {
	case streamStdout != nil:
		cmd.Stdout = streamStdout
	case spec.SplitStdout:
		stdoutOnly.Limit = MaxSubprocessOutputBytes
		cmd.Stdout = &stdoutOnly
	}

	// Wire the process-tree teardown BEFORE confining: the Confiner only appends to
	// SysProcAttr (Setpgid on POSIX, Token on Windows) and never touches cmd.Cancel, so the
	// two compose — and a confined or NoTerminal POSIX run then trades that Setpgid for Setsid below. The returned handle is what the teardown needs once the process exists —
	// nothing on POSIX, the Job Object assignment on Windows (internal/platform/teardown.go).
	newTeardown := spec.NewTeardown
	if newTeardown == nil {
		newTeardown = platform.NewProcessTeardown
	}
	teardown := newTeardown(cmd)
	// After the teardown, which set the platform default: the spec's own bound wins.
	waitDelay := spec.WaitDelay
	if waitDelay <= 0 {
		waitDelay = platform.ProcessWaitDelay
	}
	cmd.WaitDelay = waitDelay
	// The teardown owns an OS resource from the moment it is built (the Windows Job Object
	// handle), so this function owns releasing it: the confine refusal below and a cmd.Start()
	// failure both return without ever reaching Wait, and neither may leak the handle. release
	// is idempotent, so the normal path pays nothing for the guarantee.
	defer teardown.Release()
	// A shell line on Windows must reach the shell verbatim; every other platform and
	// every real argv leaves this empty and the cmd untouched.
	setRawCommandLine(cmd, spec.Cmdline)

	// Confine the command if the disposition installed a handle — the one handoff rule
	// (ConfinementHandoff), so the refusal and the seed here are the Console's too.
	// ErrConfinementUnavailable is propagated so dispatch demotes to Approval rather than
	// running unconfined. The handoff reads the handle off runCtx, a child of ctx, so the
	// Confiner sees the per-call deadline the run itself is governed by.
	prepare, confined, fence, err := ConfinementHandoff(runCtx, spec.Argv[0])
	if err != nil {
		return SubprocessResult{}, err
	}
	var overrideApplied bool
	if prepare != nil {
		if overrideApplied, err = prepare(cmd); err != nil {
			return SubprocessResult{}, err
		}
	}
	// A confined child starts a new session instead of joining a bare process group, so it
	// holds no controlling terminal to inject keystrokes into; the group kill still reaches it,
	// a session leader's PGID being its PID (session_unix.go). A NoTerminal spec asks for the
	// same start on an unconfined run, so nothing it launches can prompt on the terminal.
	if confined || spec.NoTerminal {
		startConfinedSession(cmd)
	}
	// The box the run was fenced by rides along on the result: it is what the denial labels
	// name the writable roots from, and this is the only place it is in hand.
	var box domain.ConfinementBox
	if fence != nil {
		box = *fence
	}

	// A CONFINED run's STDERR is watched live for a line-anchored OS-denial signature; the
	// first match cancels runCtx, which fires cmd.Cancel — the §2.4 process-group kill — so
	// a script whose command the fence denied is stopped there instead of running its
	// remaining lines against a half-done state (fix A of the 2026-08-22 workspace-clobber
	// incident). `set -e` cannot do this alone: POSIX exempts every command of an AND-OR
	// list but the last, so a denied `mkdir d && cd d` chain does not abort the script and
	// the unguarded lines after it run with the cwd unchanged — the incident's clobber.
	// Stdout is not watched by default (2026-09-16, ADR 0056 D2 amendment): it is the
	// command's data, and a confined `cat` of a log whose lines end in a real denial must not
	// be killed for quoting one. The watch wraps the same capped buffer stdout already feeds,
	// so CombinedOutput stays one capture — through two of exec's copiers now, which is why
	// CappedBuffer locks. Unconfined runs are never watched.
	var denialWatch, stdoutWatch *platform.DenialKillWriter
	if confined {
		denialWatch = platform.NewDenialKillWriter(&out, cancel)
		cmd.Stderr = denialWatch
	}
	// The one exception (2026-09-26): a line that merged its own streams sends its denials to
	// stdout, so a caller that saw the merge chained to later commands opts stdout into the
	// anchored-only watch. A split
	// or streamed stdout is a payload, not what the model reads, and is never wrapped.
	if confined && spec.WatchMergedStdout && streamStdout == nil && !spec.SplitStdout {
		stdoutWatch = platform.NewAnchoredDenialKillWriter(&out, cancel)
		cmd.Stdout = stdoutWatch
	}

	runErr := platform.RunWithTeardown(cmd, teardown)

	// A ctx cancellation is the one case surfaced as a Go error (the loop rolls back).
	if ctx.Err() != nil {
		return SubprocessResult{}, ctx.Err()
	}

	res := SubprocessResult{CombinedOutput: combinedOutput(&out, spec), Stdout: stdoutOnly.String(), Confined: confined, Box: box, OverrideApplied: overrideApplied}
	res.TimedOut = runCtx.Err() == context.DeadlineExceeded
	// A streamed stdout went to the caller's writer uncapped, so only the capped paths truncate.
	if streamStdout == nil {
		stdoutHolder := &out
		if spec.SplitStdout {
			stdoutHolder = &stdoutOnly
		}
		res.Truncated = stdoutHolder.Overran()
	}
	res.ExitCode = exitCodeOf(cmd, runErr)
	// exec.ErrWaitDelay is not an *exec.ExitError, so exitCodeOf falls through to the leader's
	// own status — 0 whenever the leader exited cleanly and only its descendants wedged the
	// drain. Reporting that as a success hides exactly the case the operator needs to see:
	// something was still holding the pipe and had to be killed.
	res.DrainWedged = errors.Is(runErr, exec.ErrWaitDelay)
	if res.DrainWedged && res.ExitCode == 0 {
		res.ExitCode = -1
	}
	// A run that failed for a reason other than the child's own status — the program never
	// started (a missing binary, a bad working directory) or exec's copy of its input or output
	// broke (a caller's writer failing mid-stream) — says so on the result: the cause joins the
	// diagnostics the model reads, and the exit status 0 a child may still have reported is no
	// success. A cancelled runCtx (the timeout, a denial-watch kill) is left alone: TimedOut and
	// DenialStopped already report it, and a run that finished cleanly before the cancel landed
	// keeps its success result (the DenialStopped contract).
	if runCtx.Err() == nil && isRunFailure(runErr) {
		res.CombinedOutput = appendDiagnostic(res.CombinedOutput, runFailureLine(cmd, runErr))
		if res.ExitCode == 0 {
			res.ExitCode = -1
		}
	}
	// Either watch's kill is a denial stop: a merged-stdout kill must render the same
	// stopped-by-confinement label a stderr kill does.
	res.DenialStopped = (denialWatch != nil && denialWatch.Detected()) ||
		(stdoutWatch != nil && stdoutWatch.Detected())
	res.FailFast = spec.FailFast
	res.Dir = spec.Dir
	return res, nil
}

// combinedOutput renders the buffer that holds what the model reads: raw for a spec that left
// DecodeConsoleOutput false, and otherwise with each non-UTF-8 line decoded from the spec's
// codepage — before the truncation marker is appended, so the marker stays the UTF-8 it was
// written as.
func combinedOutput(out *CappedBuffer, spec SubprocessSpec) string {
	if !spec.DecodeConsoleOutput {
		return out.String()
	}
	codepage := spec.ConsoleCodepage
	if codepage == 0 {
		codepage = platform.ConsoleOutputCodepage()
	}
	return out.stringWith(func(b []byte) string {
		return platform.DecodeConsoleOutput(b, codepage)
	})
}

// ConfinementHandoff is the ONE rule for "a Confinement handle on ctx" — what the one-shot
// runner (run) and the Console (internal/tools' console_open) both spawn under, spelled once so
// the two can never disagree on what a handle means:
//
//   - No handle on ctx is an UNCONFINED run — the `confine-to-workspace: false` opt-in and the
//     gated-then-approved case, where the Resolution already decided. prepare is nil (how the
//     process layers spell "nothing to prepare"), confined is false and box is nil.
//   - A handle whose Confiner is nil is broken wiring, not permission to run free: it fails
//     CLOSED with ErrConfinementUnavailable, the "confine %s: %w: the installed handle carries no
//     Confiner" refusal, so the escape surfaces as a truthful demote to Approval instead of a
//     silent unconfined run (contract §2.2, §4).
//   - Otherwise prepare is the hook the spawner calls on its assembled *exec.Cmd before the
//     process starts: on a box naming a ScratchDir it first creates the toolchain's temp and
//     cache directories beneath it (ScratchEnv) — before Confine, so a backend that prepares the
//     box's writable roots by walking them (the Windows label pass) finds them there — then asks
//     the Confiner to wrap the cmd (an ErrConfinementUnavailable from the backend is propagated
//     wrapped, for the same demote), and only then appends the seeded variables, AFTER
//     cmd.Environ() so they win os/exec's last-wins duplicate resolution and after Confine so the
//     wrapper the backend interposed inherits them too. Ahead of the seed, so the seed stays last,
//     it appends the confined git login env (gitlogin.ConfinedEnv): the empty askpass entries on
//     every spawn, then — when the operator's credential helpers, read host-side before Confine
//     from the cmd as the spawner assembled it (credentialManagerOverride), name Git Credential
//     Manager — the override that makes the child's git skip it and GIT_TERMINAL_PROMPT=0;
//     prepare reports whether that prompt-off was applied (gitlogin.Login.PromptOff) — the askpass
//     entries alone do not count. confined is true and box is the policy the run executes under,
//     for the spawner's denial labels to name the writable roots from.
//
// program is the argv[0] the refusal and the seed errors name.
func ConfinementHandoff(ctx context.Context, program string) (prepare func(*exec.Cmd) (overrideApplied bool, err error), confined bool, box *domain.ConfinementBox, err error) {
	handle, ok := domain.ConfinementFromContext(ctx)
	if !ok {
		return nil, false, nil, nil
	}
	if handle.Confiner == nil {
		return nil, false, nil, fmt.Errorf("confine %s: %w: the installed handle carries no Confiner",
			program, domain.ErrConfinementUnavailable)
	}
	prepare = func(cmd *exec.Cmd) (bool, error) {
		// A confined toolchain is pointed at the scratch dir for its temp and cache files —
		// /tmp and ~/.cache are outside the fence. The directories are created BEFORE Confine:
		// the Windows backend labels the scratch root Low by walking what exists, with a
		// non-inheriting label, so a subdirectory made after that walk stays Medium and the
		// Low child is refused a write in its own TMPDIR and GOCACHE.
		var seed []string
		if handle.Box.ScratchDir != "" {
			var err error
			if seed, err = ScratchEnv(handle.Box); err != nil {
				return false, fmt.Errorf("seed scratch env for %s: %w", program, err)
			}
		}
		environ := cmd.Environ()
		helpers := credentialManagerOverride(ctx, handle, cmd.Dir, environ)
		loginEnv, login := gitlogin.ConfinedEnv(helpers, environ)
		if err := handle.Confiner.Confine(ctx, handle.Box, cmd); err != nil {
			return false, fmt.Errorf("confine %s: %w", program, err)
		}
		env := append(cmd.Environ(), loginEnv...)
		cmd.Env = append(env, seed...)
		return login.PromptOff, nil
	}
	return prepare, true, &handle.Box, nil
}

// exitCodeOf extracts the process exit code from a finished cmd: the child's code on a clean
// exit (zero or non-zero), and -1 when the process was killed by a signal (a timeout or the
// teardown kill), which exec reports without an ExitCode. A wedged drain (exec.ErrWaitDelay) is
// deliberately NOT decided here — it is not a process status at all, so run reads it off the
// run error itself.
func exitCodeOf(cmd *exec.Cmd, runErr error) int {
	if runErr == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return exitErr.ExitCode() // -1 if signalled, the child's code otherwise
	}
	// A non-ExitError (the program could not be started, or an input/output copy broke): the
	// process status when there is one, -1 otherwise. run names the cause in the diagnostics
	// and forces a 0 read here to -1 (isRunFailure).
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	return -1
}

// isRunFailure reports whether runErr is a failure of the run itself rather than a status the
// child reported: not nil, not an *exec.ExitError (the child's own exit or signal, which the
// exit code already carries) and not exec.ErrWaitDelay (a wedged drain, which DrainWedged
// carries). What remains is a start failure or a broken input/output copy.
func isRunFailure(runErr error) bool {
	if runErr == nil || errors.Is(runErr, exec.ErrWaitDelay) {
		return false
	}
	var exitErr *exec.ExitError
	return !errors.As(runErr, &exitErr)
}

// runFailureLine is the one diagnostics line naming a run failure (isRunFailure): whether the
// program never started or the run broke after it did, and the error's own text. A start failure
// names the working directory too, because exec blames a directory that is not there on the
// program ("fork/exec /bin/sh: no such file or directory").
func runFailureLine(cmd *exec.Cmd, runErr error) string {
	switch {
	case cmd.Process == nil && cmd.Dir != "":
		return fmt.Sprintf("apogee: the command could not be started in working directory %s: %v", cmd.Dir, runErr)
	case cmd.Process == nil:
		return fmt.Sprintf("apogee: the command could not be started: %v", runErr)
	case cmd.ProcessState != nil:
		return fmt.Sprintf("apogee: copying the command's input or output failed: %v", runErr)
	default:
		return fmt.Sprintf("apogee: the command's run failed: %v", runErr)
	}
}

// appendDiagnostic adds line to the end of diagnostics, on a line of its own.
func appendDiagnostic(diagnostics, line string) string {
	if diagnostics != "" && !strings.HasSuffix(diagnostics, "\n") {
		diagnostics += "\n"
	}
	return diagnostics + line + "\n"
}

// CappedBuffer is an io.Writer that accumulates up to Limit bytes and silently discards the
// rest, so a runaway subprocess cannot exhaust memory through its output. The discarded tail
// is summarised by String. Write and String are safe for concurrent use: a CONFINED run
// feeds one buffer from two of os/exec's copiers (stdout directly, stderr through the denial
// watch), so the combined output of such a run is ordered write by write — each copier's
// chunk lands whole — and is no longer strictly byte-interleaved across the two streams.
type CappedBuffer struct {
	// Limit is the ceiling in bytes; a zero Limit accumulates nothing and counts everything
	// as discarded, so a caller always sets it before the buffer is written to.
	Limit int

	mu        sync.Mutex
	buf       bytes.Buffer
	discarded int
}

// Write accepts bytes up to the buffer's limit, counting (but not storing) any overflow.
func (b *CappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if remaining := b.Limit - b.buf.Len(); remaining > 0 {
		if len(p) <= remaining {
			b.buf.Write(p)
		} else {
			b.buf.Write(p[:remaining])
			b.discarded += len(p) - remaining
		}
	} else {
		b.discarded += len(p)
	}
	// Always report the full length written so the process is never blocked on a short write.
	return len(p), nil
}

// Overran reports whether the buffer discarded any bytes past its limit.
func (b *CappedBuffer) Overran() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.discarded > 0
}

// String returns the captured output, with a truncation marker appended when output was
// discarded so the model knows the tail is missing.
func (b *CappedBuffer) String() string {
	return b.stringWith(func(p []byte) string { return string(p) })
}

// stringWith is String with the captured bytes rendered by render rather than taken as they are:
// render sees only what the child printed, and the truncation marker is appended to its result,
// so a decode of the output can never reach the marker.
func (b *CappedBuffer) stringWith(render func([]byte) string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := render(b.buf.Bytes())
	if b.discarded > 0 {
		s += fmt.Sprintf("\n… [output truncated: %d more bytes]", b.discarded)
	}
	return s
}
