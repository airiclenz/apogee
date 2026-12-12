package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/shlex"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/subprocess"
)

var terminalSpec = toolSpec{
	name:        "terminal",
	description: "Run a shell command line and capture its output and exit code. One-shot (a fresh process per call); supports pipes, redirection, and globbing through the platform shell. On POSIX the line runs fail-fast (`set -e`, and `pipefail` where the shell supports it): the first command that exits non-zero stops the rest of the line, so guard expected non-zero exits (`grep … || true`). The shell is POSIX sh (dash on Debian-family hosts — no bash arrays, [[ ]] or process substitution); use python_exec for anything bash-only.",
	schema:      terminalSchema(false, false),
}

// terminalSchemaTemplate is the terminal schema with three holes: the default and the maximum
// timeout, then the escalation properties (terminalEscalationProperties, or
// terminalEscalationPropertiesNetworkOpen for a box that leaves the network open) the escalation
// variant fills and the plain variant leaves empty. The timeout_seconds description is RENDERED from
// internal/subprocess's own constants, never restated by hand: the numbers the model is told are
// the numbers the funnel actually applies, so a resized ceiling cannot leave the advertised one
// behind. The workdir description is the shared workdirDescription, the one wording of the
// workdir rule (ADR 0114). Keeping both variants in one literal is what keeps the plain schema
// identical with or without escalation — it is prefill on every request of every session outside
// confined Auto, and it has moved once since escalation existed, for ADR 0114's workdir rule.
const terminalSchemaTemplate = `{
  "type": "object",
  "required": ["command"],
  "properties": {
    "command": {"type": "string", "description": "The shell command line to run (POSIX sh on Unix, cmd on Windows). Supports pipes, redirection, and globs."},
    "workdir": {"type": "string", "description": "` + workdirDescription + `"},
    "timeout_seconds": {"type": "integer", "description": "Optional timeout in seconds (default %d, max %d)"}%s
  }
}`

// terminalEscalationProperties are the two arguments the escalation variant adds (ADR 0113
// decisions 1 and 3): `unconfined` asks to run this one call outside the workspace confinement,
// and `justification` is the model's reason, shown to whoever answers the Approval gate the call
// meets. Neither is in `required` — a plain call stays valid — so the justification description
// says it is required whenever unconfined is true. The terminal tool reads neither: dispatch
// alone decides how a call is confined.
//
// This is the variant a box whose policy denies network offers (a non-empty
// domain.ConfinementBox.NetworkAllow), byte-identical to the one wording escalation shipped with;
// a box that leaves the network open offers terminalEscalationPropertiesNetworkOpen instead. The
// `unconfined` description is the only part that varies, and only by the box's network policy
// (ADR 0113 D3, amended 2026-12-12).
const terminalEscalationProperties = `,
    "unconfined": {"type": "boolean", "description": "Optional; true asks to run this one call outside the workspace confinement, for a command that needs what the box withholds (a git push or fetch with your credentials, a CLI login). The call waits for the user's approval, or an Allow rule's, and does not run on a no. Leave it unset for every other call."},` +
	terminalJustificationProperty

// terminalEscalationPropertiesNetworkOpen is the escalation variant a box whose policy leaves the
// network open offers (an empty domain.ConfinementBox.NetworkAllow — ADR 0012): its `unconfined`
// description says the network is open inside the box, so the model does not escalate a download
// or web request that would run confined (needless-network-escalation). It names curl and wget,
// never a package fetch: a confined call seeds only the scratch temp and cache variables
// (subprocess.ScratchEnv), so a toolchain's module or package download can still fail confined.
const terminalEscalationPropertiesNetworkOpen = `,
    "unconfined": {"type": "boolean", "description": "Optional; true asks to run this one call outside the workspace confinement, for a command that needs what the box withholds: a write outside the workspace, or your credentials and logins (a git push or fetch with your credentials, a CLI login). The network is open inside the box, so a download or web request (curl, wget) runs without it. The call waits for the user's approval, or an Allow rule's, and does not run on a no. Leave it unset for every other call."},` +
	terminalJustificationProperty

// terminalJustificationProperty is the `justification` argument both escalation variants carry.
const terminalJustificationProperty = `
    "justification": {"type": "string", "description": "Required whenever unconfined is true: one sentence on why this call must run outside the confinement. It is shown to the user who approves the call."}`

// terminalSchema renders the published terminal schema: the escalation variant when escalation
// is offered — the one for a box that leaves the network open when networkOpen is true — and
// otherwise the plain schema, which networkOpen does not touch.
func terminalSchema(escalation, networkOpen bool) json.RawMessage {
	properties := ""
	switch {
	case escalation && networkOpen:
		properties = terminalEscalationPropertiesNetworkOpen
	case escalation:
		properties = terminalEscalationProperties
	}
	return json.RawMessage(fmt.Sprintf(terminalSchemaTemplate,
		int(subprocess.DefaultSubprocessTimeout.Seconds()),
		int(subprocess.MaxSubprocessTimeout.Seconds()),
		properties,
	))
}

// EscalationSchemaOffering is the optional interface a tool implements when the schema it offers
// depends on whether escalation (ADR 0113 — one call run outside Auto's confinement on a user
// act) is offered to the session: terminal is the one implementation. SchemaForEscalation(false, _)
// is the plain schema, the same bytes Schema returns; SchemaForEscalation(true, networkOpen) is
// the variant carrying the escalation arguments, worded for a box whose policy leaves the network
// open (networkOpen — domain.ConfinementBox.NetworkOpen) or denies it. The caller decides which
// state holds — this package never reads the session's mode or confinement.
type EscalationSchemaOffering interface {
	SchemaForEscalation(offered, networkOpen bool) json.RawMessage
}

// mergedStreamsPattern matches a shell redirect that sends a command's stderr into its stdout:
// `2>&1`, `>&2` (`1>&2` included), `&>` (`&>>` included) and bash's `|&`. A line carrying one
// hands its denials to stdout, where the stderr-only denial watch never sees them — but only a
// CHAINED line needs that stream watched (mergedStdoutNeedsWatch): Execute arms the
// merged-stdout watch (subprocess.SubprocessSpec.WatchMergedStdout) only when a command
// separator follows the merge. It is a substring match over the model's own line, quoting
// unparsed: a merge spelled inside a quoted string counts too, which costs at most the
// stricter, anchored-only scan of that call's stdout (platform.NewAnchoredDenialKillWriter),
// never a missed merge.
var mergedStreamsPattern = regexp.MustCompile(`2>&1|>&2|&>|\|&`)

// mergedStdoutNeedsWatch reports whether the model's line both merges its streams
// (mergedStreamsPattern) AND chains another command after the merge: a command separator
// (`&&`, `||`, `;`, `&` used as a separator, a newline) followed by more of the line. Only then
// can a denial the merge sends to stdout be followed by commands that run on — the 2026-08-22
// clobber shape. A single command or pipeline with a merge (`cat build.log 2>&1`,
// `make 2>&1 | tail`) runs nothing after its denial, so it keeps the stderr-only watch and the
// post-run label, and a data line of its stdout ending in `permission denied` is never killed
// (ADR 0056 D2). A trailing separator with nothing after it (`cat log 2>&1;`, `… 2>&1 &`) chains
// nothing. Quoting and comments are unparsed, as for the merge itself: a separator inside a
// quoted string arms the watch, which costs only the stricter stdout scan.
func mergedStdoutNeedsWatch(line string) bool {
	loc := mergedStreamsPattern.FindStringIndex(line)
	if loc == nil {
		return false
	}
	tail := line[loc[1]:]
	for i := 0; i < len(tail); i++ {
		n := commandSeparatorAt(tail, i)
		if n == 0 {
			continue
		}
		if chainsACommand(tail[i+n:]) {
			return true
		}
		i += n - 1
	}
	return false
}

// commandSeparatorAt returns the byte length of the command separator starting at s[i] — 2 for
// `&&` / `||`, 1 for `;`, a newline or a lone `&` — or 0 when none starts there. An `&` that is
// part of a redirect (`>&`, `<&`, `|&`, `&>`) is not a separator.
func commandSeparatorAt(s string, i int) int {
	switch s[i] {
	case ';', '\n':
		return 1
	case '|':
		if i+1 < len(s) && s[i+1] == '|' {
			return 2
		}
	case '&':
		if i+1 < len(s) && s[i+1] == '&' {
			return 2
		}
		if i+1 < len(s) && s[i+1] == '>' {
			return 0
		}
		if i > 0 && (s[i-1] == '>' || s[i-1] == '<' || s[i-1] == '|') {
			return 0
		}
		return 1
	}
	return 0
}

// chainsACommand reports whether rest — what follows a separator — holds anything but
// whitespace and further separators, i.e. a command that would run after it.
func chainsACommand(rest string) bool {
	return strings.TrimLeft(rest, " \t\r\n;&|") != ""
}

// terminalArgs is the part of a terminal call Execute reads. The escalation variant's
// `unconfined` and `justification` are deliberately absent: dispatch alone reads them and decides
// how the call is confined (ADR 0113), so the decode drops them as it drops any other key, and a
// call carrying them under the plain schema still runs and has them noted as ignored.
type terminalArgs struct {
	Command        string `json:"command"`
	Workdir        string `json:"workdir"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// Terminal runs a one-shot shell command line through the platform shell (sh -c on POSIX,
// cmd /c on Windows) and captures its combined output and exit code. It is a SubprocessTool
// (domain.SubprocessTool): the dispatch disposition runs it under Confiner.Confine in Auto
// with confine-to-workspace on, and gates it through Approval when fs-confinement is
// unavailable ("confine if you can, gate if you can't"). It is stateless across Turns
// (ADR 0008) — a fresh process per call, no persistent shell — and its working directory
// follows the call's fence (resolveWorkdir, ADR 0114): anywhere when the call runs unconfined,
// inside root when it runs confined. The command line runs in the operator's own environment, minus
// apogee's own credentials and with its PATH scoped out of the workspace
// (subprocessEnvScopedPath): a shell line the model chose has no use for the key apogee
// authenticates to its inference server with, and must not resolve its programs out of the box
// the model can write. A line an Allow rule answered (domain.RuleAnswered) also runs without
// CDPATH, BASH_ENV, ENV and exported bash functions (scrubRuleAnsweredEnv), which the matcher that
// cleared it cannot see; a line a built-in Allow rule answered (domain.BuiltInRuleAnswered)
// further runs with git's hooks and program keys neutralised through command-scope config
// (builtInGitEnv).
//
// On the POSIX path every script runs under a fail-fast preamble
// (platform.FailFastPreamble: `set -e`, plus `set -o pipefail` where the host sh accepts
// it), so a failed plain command aborts the whole script instead of letting an unguarded
// later line run against a half-done state. The preamble is DISCLOSED rather than silent:
// the tool description says the POSIX line runs fail-fast and how to guard an expected
// non-zero exit, and a failed run's exit-code line repeats it at the point of failure
// (failFastExitNote; under bash the note also names the command that stopped the line,
// failFastStoppedLine) — a script that aborted early prints nothing about having done so, and
// the reviewed 2026-08-25 session shows a model spending six calls re-running one. `set -e` does NOT cover a failure inside an
// AND-OR list other than its last command (POSIX exempts them), so a denied
// `mkdir d && cd d && …` chain still falls through to the lines after it — the 2026-08-22
// incident's shape; that gap is closed by the live kill-on-denial watch every CONFINED
// run is wired through (platform.DenialKillWriter in subprocess.RunSubprocess), which kills the
// process group at the first OS-denial signature. That watch reads stderr alone — stdout is
// the command's data (ADR 0056 D2) — so a line that merges its own streams (`2>&1`, `>&2`,
// `&>`, `|&`; mergedStreamsPattern) would hand its denials to an unwatched stream: for such a
// line, only when it chains more commands after the merge (mergedStdoutNeedsWatch), Execute
// also arms the stricter, anchored-only watch on stdout (WatchMergedStdout); a single command
// or pipeline with a merge keeps the stderr-only watch and the post-run label. The merge is
// detected on the model's own line, never on the preamble-prefixed script, whose ERR trap
// itself writes `>&2`. Windows is asymmetric by necessity:
// cmd.exe has no `set -e` analogue (`if errorlevel` is per-line, not a mode), so cmd
// lines pass through verbatim with no fail-fast floor — and no denial watch either (its
// denials print "Access is denied.", which the POSIX signature set deliberately skips).
type Terminal struct {
	toolSpec
	root string
	// secretEnv holds the host-configured credential variables to drop from the child's
	// environment beside apogee's own (HostTools.SecretEnv), read at each call; nil or empty drops
	// apogee's own alone.
	secretEnv *domain.SecretEnv
	// host is the operating system the tool launches through: the platform shell it wraps the
	// line with and scopes the child's environment through (execHost).
	host execHost
}

// NewTerminal returns a terminal tool whose working directory resolves against root and whose
// child environment drops the secretEnv variables on top of apogee's own credentials (nil ⇒
// apogee's own alone — the scrub as it was before the host could name any). It runs on the real
// operating system (defaultExecHost); builtinTools builds the five execution tools on one host
// through newTerminal.
func NewTerminal(root string, secretEnv []string) *Terminal {
	return newTerminal(root, domain.NewSecretEnv(secretEnv), defaultExecHost())
}

// newTerminal is NewTerminal with the host the tool launches through supplied — one execHost
// shared by the execution tools in production, a host carrying fakes in a test.
func newTerminal(root string, secretEnv *domain.SecretEnv, host execHost) *Terminal {
	return &Terminal{toolSpec: terminalSpec, root: root, secretEnv: secretEnv, host: host}
}

// ReadOnly reports that terminal is write-capable (false) — a shell command can write, so
// the loop must gate/confine it rather than running it freely.
func (t *Terminal) ReadOnly() bool { return false }

// Subprocess reports that terminal launches an OS subprocess — the marker the disposition
// keys on to confine it in Auto rather than gating it (domain.SubprocessTool).
func (t *Terminal) Subprocess() bool { return true }

// POSIXShell reports whether this tool hands its line to a POSIX shell (sh -c) rather than cmd.exe:
// the platform shell's raw command line is empty exactly on POSIX — the `cmdline == ""` convention
// Execute's pre-flight and fail-fast preamble key on. The Allow-rule matcher reads it (ADR 0096 §2),
// since a line it cannot split the way the shell will never matches a rule.
func (t *Terminal) POSIXShell() bool {
	return t.host.shell.CommandLine("") == ""
}

// ResolveWorkdir resolves a call's `workdir` in this tool's own root exactly as Execute does
// (resolveWorkdir — an empty workdir is the root itself), confined or not as the caller says the
// call will run: the Escalation trust guard asks for the unconfined resolution, since an approved
// escalation runs with no box (ADR 0113 decision 4), and reads the repository the command will
// really run in. A tool with no root is an error: the caller fails closed rather than read the
// process's own working directory.
func (t *Terminal) ResolveWorkdir(workdir string, confined bool) (string, error) {
	return resolveToolWorkdir(workdir, t.root, confined)
}

// EscalationGitEnv returns the git repository variables (security.GitRepositoryEnv: GIT_DIR,
// GIT_WORK_TREE, GIT_COMMON_DIR) of the environment Execute hands an escalated run
// (subprocessEnvScopedPath — the Allow-rule scrub drops none of them), so the Escalation trust
// guard's config read lists the repository the run's git will really use, not only the one its
// workdir reaches.
func (t *Terminal) EscalationGitEnv() []string {
	return security.GitRepositoryEnv(t.host.subprocessEnvScopedPath(t.root, t.secretEnv.Names()))
}

// ArgRoles declares `command` as the shell command line this tool hands to the shell —
// the role (domain.ArgRoleShellCommand) that lets a write-shaped dangerous-action rule judge what
// the line writes rather than every word it names.
//
// `justification` is the model's prose reason for an escalated call (ADR 0113), declared as inert
// payload: it is text shown to the user, never something the host acts on, so no guard matches
// against it. It is declared on every Terminal although only the escalation variant publishes it
// (SchemaForEscalation): one Terminal serves both variants, and Execute reads the key under
// neither.
func (t *Terminal) ArgRoles() map[string]domain.ArgRole {
	return map[string]domain.ArgRole{
		"command":       domain.ArgRoleShellCommand,
		"justification": domain.ArgRolePayload,
	}
}

// SchemaForEscalation returns the escalation variant of terminal's schema when offered is true —
// worded for a box that leaves the network open when networkOpen is true — and otherwise the plain
// schema Schema returns (EscalationSchemaOffering).
func (t *Terminal) SchemaForEscalation(offered, networkOpen bool) json.RawMessage {
	if !offered {
		return t.Schema()
	}
	return terminalSchema(true, networkOpen)
}

// Execute runs the command line through the platform shell, honouring ctx cancellation and
// the confinement handle the disposition installed (if any). A command line the target shell
// could not parse (preflightCommandLine — POSIX sh only), a confined call's working directory
// that resolves outside the workspace (resolveWorkdir), or a non-zero exit are surfaced to the
// model as results; only ctx cancellation or a confinement-unavailable demotion is a Go error.
func (t *Terminal) Execute(ctx context.Context, call domain.ToolCall) (domain.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.ToolResult{}, err
	}

	args, fail, ok := decodeToolArgs[terminalArgs](call)
	if !ok {
		return fail, nil
	}
	if strings.TrimSpace(args.Command) == "" {
		return errorResult(call.ID, "command is required"), nil
	}
	// The line is handed to the shell verbatim where the platform needs it (Windows:
	// os/exec's argv joining would escape the model's quotes into cmd.exe's face). That
	// raw command line is also what says WHICH shell is about to read the line, so the
	// pre-flight below is derived from it rather than from a second OS switch.
	cmdline := t.host.shell.CommandLine(args.Command)
	if err := preflightCommandLine(args.Command, cmdline == ""); err != nil {
		return errorResult(call.ID, "could not parse command line: "+err.Error()), nil
	}

	dir, err := resolveWorkdir(args.Workdir, t.root, isConfinedCall(ctx))
	if err != nil {
		return errorResult(call.ID, err.Error()), nil
	}

	// Fail fast, POSIX only (cmdline == "" is the same convention the pre-flight keys
	// on): the preamble goes in AFTER the pre-flight parsed the model's own line, so a
	// parse verdict is about what the model wrote, and cmd.exe — which has no `set -e`
	// analogue — gets the line verbatim.
	//
	// The merge check reads args.Command — the model's own line — for the same reason, and must
	// run before the preamble joins it: the preamble's bash ERR trap writes `>&2` and the
	// preamble ends in a newline, so a check over the prefixed script would arm the stdout watch
	// on every POSIX call and bring back the stdout false positives ADR 0056 D2 (2026-09-16
	// amendment) closed. It arms only a merge that a later command is chained after
	// (mergedStdoutNeedsWatch).
	watchMergedStdout := mergedStdoutNeedsWatch(args.Command)
	command := args.Command
	failFast := cmdline == ""
	if failFast {
		command = platform.FailFastPreamble() + command
	}

	// The shell is resolved to an absolute program and fenced before it becomes argv[0]
	// (shellArgv): a refusal names the resolved path, so the operator reads which PATH entry
	// to fix and the model reads a refusal rather than "not available". The Windows raw
	// command line is unaffected — argv[0] is now the absolute cmd.exe and the verbatim line
	// is still what cmd reads (internal/subprocess/cmdline_other.go).
	argv, err := t.host.shellArgv(ctx, t.root, command)
	if err != nil {
		return errorResult(call.ID, err.Error()), nil
	}

	spec := subprocess.SubprocessSpec{
		Argv:     argv,
		Cmdline:  cmdline,
		Dir:      dir,
		Timeout:  time.Duration(args.TimeoutSeconds) * time.Second,
		FailFast: failFast,
		// A line that merged its own streams and chains more commands after the merge sends its
		// denials to stdout ahead of commands that run on, so that stream is watched too
		// (anchored signature only); every other line keeps the stderr-only watch.
		WatchMergedStdout: watchMergedStdout,
		// What the command printed is shown to the model, and a Windows console program prints
		// in the console's OEM codepage, so each non-UTF-8 line is decoded from it; a UTF-8 line
		// (git's, say) passes untouched, and off Windows the codepage is a pass-through.
		DecodeConsoleOutput: true,
		// The command line runs in the operator's own environment — minus the credential
		// variables, which a model-chosen command line has no use for and could exfiltrate,
		// and minus the PATH entries that resolve inside the workspace, which would let the
		// model plant the programs its own command line then executes.
		Env: t.host.subprocessEnvScopedPath(t.root, t.secretEnv.Names()),
	}
	if domain.RuleAnswered(ctx) {
		// No human saw this line: an Allow rule cleared it by its words alone, so nothing the line
		// inherits may redirect a `cd` or run code ahead of it (scrubRuleAnsweredEnv).
		spec.Env = scrubRuleAnsweredEnv(spec.Env)
	}
	if domain.BuiltInRuleAnswered(ctx) {
		// A rule apogee ships answered this line, so git runs it with hooks and program keys
		// neutralised: the rule read the repository's config, never the hooks a fetch fires.
		spec.Env = builtInGitEnv(spec.Env)
	}
	res, err := t.host.run(ctx, spec)
	if err != nil {
		return domain.ToolResult{}, err
	}
	return subprocessToolResult(call.ID, res, args.Command, security.RunsGitNetworkVerb(args.Command), domain.EscalationOffered(ctx)), nil
}

// preflightCommandLine reports why the target shell could not parse command, so an
// obviously malformed line fails with a clear message rather than a confusing shell error.
//
// The gate is POSIX-only, and posix says which shell the line is bound for: it is derived
// from platform.Shell.CommandLine, which is empty exactly where the platform hands the
// shell a real argv (sh -c) and non-empty where the line is delivered verbatim to cmd.exe
// (internal/subprocess/cmdline_other.go). shlex is the POSIX splitter — it is a parser for a DIFFERENT
// language than cmd's, and running it over a cmd line rejects ordinary, valid input:
// `echo don't panic` reads as an unterminated single quote, and `dir "C:\Program Files\"`
// as an escaped quote that never closes. cmd.exe has no stable quoting grammar worth
// pre-parsing (its rules differ per built-in, and a trailing backslash, a caret, a `%VAR%`
// and an unbalanced quote are all legal), so there is deliberately no cmd pre-flight: cmd
// reports its own errors, which is strictly better than a wrong second opinion.
//
// A heredoc body is payload, not shell words (ADR 0049 note of 2026-09-14), so the POSIX
// split reads the line with every body removed (security.WithoutHeredocBodies): the prose a
// `<<'EOF'` carries — `capcom's store is git-native.` — holds an apostrophe shlex would
// otherwise read as an unterminated quote and refuse a valid line over. The command words
// around a body are still split, so a line malformed outside every body is refused as before.
// An interpreter's script body (`bash <<EOF`) is stripped too: the shell reports its own
// error for a malformed script, and a line the stripping misreads reaches the shell, which
// is the fail direction a clarity aid takes.
func preflightCommandLine(command string, posix bool) error {
	if !posix {
		return nil
	}
	_, err := shlex.Split(security.WithoutHeredocBodies(command))
	return err
}

// failFastExitNote is what the exit-code line adds when the run was launched under the
// fail-fast preamble (subprocess.SubprocessResult.FailFast): the non-zero code may be `set -e` stopping
// the line at its first failed command, which is invisible in the output — the aborted lines
// simply never printed. Naming it at the point of failure is what a small model acts on; a
// sentence in the tool description a dozen calls back is not (ratified design call 5).
const failFastExitNote = " — fail-fast: the line stopped at the first command that failed;" +
	" guard expected non-zero exits with `|| true`, or keep the status with `|| ec=$?`"

// failFastStatusCaptureNote is the line a fail-fast stop gains when the model's own line reads
// `$?` outside the right side of a `||` (readsUnguardedExitStatus): `cmd; echo "exit=$?"` and
// `out=$(cmd); ec=$?` expect the line to go on past a failure, so under `set -e` the capture never
// ran and the model is left wondering why its status did not print. It goes on its own line above
// the exit-code line, for the reason failFastStoppedLine does.
const failFastStatusCaptureNote = "fail-fast: the line stopped before its `$?` capture ran;" +
	" write `cmd || ec=$?` to keep the status, or run the capture as its own call"

// failFastStoppedLine is the line that names the command `set -e` stopped at, rendered above
// the exit-code line from the `failed at: <cmd>` line bash's ERR trap in the preamble left as
// the LAST line of the output (platform.FailFastStopPrefix; only bash installs that trap, so
// under dash the generic note stands alone). It goes on its own line BEFORE the bracketed
// marker, never inside it: a `]` in the quoted command (`[ -f missing ]`, `ls x[1]`) would
// otherwise break the marker the TUI reads the exit code from (internal/tui exitCodeMarker).
const failFastStoppedLine = "fail-fast: the line stopped at `%s`"

// isFailFastStop reports whether a failed run's exit was `set -e` stopping the line at a failed
// command, which is when the fail-fast note applies. A timeout, a signalled exit (-1) and a run
// the kill-on-denial watch stopped were not stopped by `set -e`, whatever the preamble said:
// blaming fail-fast for a confinement kill would send the model guarding a command that was
// refused, not failed.
func isFailFastStop(res subprocess.SubprocessResult) bool {
	return res.FailFast && !res.TimedOut && !res.DenialStopped && res.ExitCode > 0
}

// splitFailFastStop takes the preamble's `failed at: <cmd>` line off the end of output. It
// returns the command it named and the output without that line, or ok=false — leaving output
// untouched — when the last line is not the trap's: the trap prints at the moment the script
// stops, so its line is the last one written, and anything after it (a background child still
// writing, a cap notice) means the run did not end the way the trap describes.
func splitFailFastStop(output string) (command, rest string, ok bool) {
	trimmed := strings.TrimSuffix(output, "\n")
	start := strings.LastIndexByte(trimmed, '\n') + 1
	last := trimmed[start:]
	if !strings.HasPrefix(last, platform.FailFastStopPrefix) {
		return "", output, false
	}
	command = strings.TrimPrefix(last, platform.FailFastStopPrefix)
	if command == "" {
		return "", output, false
	}
	return command, trimmed[:start], true
}

// readsUnguardedExitStatus reports whether the model's own line reads `$?` anywhere other than
// in a list element that follows `||`. The idiom failFastStatusCaptureNote recommends,
// `cmd || ec=$?; exit $ec`, runs its capture under fail-fast and then exits non-zero on purpose,
// so it must not draw the note. Heredoc bodies are payload, not shell (security.WithoutHeredocBodies),
// and a `$?` inside single quotes or after a backslash is literal text, so neither counts. The
// scan reads the separators `;`, `&`, `|`, `&&`, `||` and newline outside quotes and nothing more:
// a missed or extra note is a hint the model weighs, never a gate.
func readsUnguardedExitStatus(command string) bool {
	line := security.WithoutHeredocBodies(command)
	afterOr, inDouble := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\\':
			i++
		case c == '"':
			inDouble = !inDouble
		case c == '\'' && !inDouble:
			if end := strings.IndexByte(line[i+1:], '\''); end >= 0 {
				i += end + 1
			} else {
				i = len(line)
			}
		case c == '$' && i+1 < len(line) && line[i+1] == '?':
			if !afterOr {
				return true
			}
			i++
		case inDouble:
		case c == ';' || c == '\n':
			afterOr = false
		case c == '|' || c == '&':
			afterOr = c == '|' && i+1 < len(line) && line[i+1] == '|'
			if i+1 < len(line) && line[i+1] == c {
				i++
			}
		}
	}
	return false
}

// shellHintLine is the line a failed result gains when its output carries one of the tell-tale
// complaints sh makes about a bash-only construct (bashismSignatures): the model wrote bash,
// and the description's disclosure of the shell is a dozen calls back. It is rendered on its
// own line ABOVE the exit-code marker, never inside the brackets, for the reason
// failFastStoppedLine is (the TUI reads the code out of the last bracketed line).
const shellHintLine = "hint: the shell is sh, not bash"

// bashismSignatures are the stderr fragments dash (and any POSIX sh) prints when handed a
// bash-only construct: `${var//x/y}` and `${!ref}` ("Bad substitution"), `<(cmd)` and `arr=(a b)`
// (`Syntax error: "(" unexpected`) and `shopt` itself. Each is matched as a substring of the
// captured output, so the exact wording of the surrounding line does not matter.
var bashismSignatures = []string{
	"Bad substitution",
	`Syntax error: "(" unexpected`,
	"shopt: not found",
}

// looksLikeBashism reports whether a failed run's output carries one of bashismSignatures.
func looksLikeBashism(output string) bool {
	for _, signature := range bashismSignatures {
		if strings.Contains(output, signature) {
			return true
		}
	}
	return false
}

// subprocessToolResult renders a captured subprocess outcome as a ToolResult. A result from a
// run that had a working directory (subprocess.SubprocessResult.Dir) opens with the `cwd:` line
// (domain.CwdLinePrefix); one built with no dir opens with the output itself. A non-zero
// exit is an error result (so the model sees the command failed) carrying the captured
// output and exit code; a clean exit is a success result with the output. A failed run whose
// output carries a bash-ism complaint (looksLikeBashism) says the shell is sh on the line above
// the exit-code line (shellHintLine). A failed run that
// `set -e` stopped (isFailFastStop) says so inside the exit-code line (failFastExitNote) and,
// where the preamble's bash-only trap named the command, on the line above it
// (failFastStoppedLine) — a timeout, a signalled exit or a denial kill gets neither. An error
// result the kill-on-denial watch stopped carries confinementDenialStopLabel; any other error
// result from a CONFINED run whose output looks like an OS denial carries
// confinementDenialLabel — both best-effort, never forced onto a clean exit, and both on their
// own line ABOVE the exit-code line, for the reason failFastStoppedLine is: the exit-code line
// is always the result's last, where the TUI's end-anchored exitCodeMarker reads it. Both are
// rendered from the box the run was fenced by (subprocess.SubprocessResult.Box), so the model
// reads the writable roots by path. Every result, clean or failed, carries the run's
// domain.ProcessEnding (processEndingOf) beside the prose, so a host — the TUI's slot, a recipe's
// script code — reads the ending off the value rather than parsing the marker back.
//
// Any other error result that reads as a login git could not make inside the box carries
// gitLoginLabel on that same line above the exit-code line (confinementFailureLabel picks the one
// label). The verdict is gitlogin.Login.Blocked's (gitLoginFailed hands it what the run's login
// env applied, res.GitLogin, and the run's outcome); this package owns only the label wording.
// ranGitNetworkVerb says whether the model's own line ran a git network verb
// (security.RunsGitNetworkVerb): Terminal.Execute reads it off the command line, and a tool whose
// input is no shell line (python_exec) passes false, so only git's login text can label its run.
// modelCommand is the model's own shell line, before the preamble joined it: where a fail-fast stop
// cut off a `$?` capture it reads (readsUnguardedExitStatus), the result names that on the line
// above the exit-code line (failFastStatusCaptureNote). A tool whose input is no shell line
// (python_exec) passes "".
// escalationOffered says whether the calling Agent offers escalation (domain.EscalationOffered):
// Terminal.Execute reads it off ctx, so a label it renders points the model at an unconfined retry
// of the call; python_exec, which has no escalation, passes false and keeps the labels' plain text.
func subprocessToolResult(callID string, res subprocess.SubprocessResult, modelCommand string, ranGitNetworkVerb, escalationOffered bool) domain.ToolResult {
	var b strings.Builder
	if res.Dir != "" {
		b.WriteString(domain.CwdLinePrefix + res.Dir + "\n")
	}
	if res.TimedOut {
		b.WriteString("command timed out\n")
	}
	if res.DrainWedged {
		// The exit code alone cannot say this: the leader may have exited 0 and left the
		// pipe held by something else, which subprocess.RunSubprocess reports as -1 rather than as a
		// success. Name the reason so the reader is not left guessing at the code.
		b.WriteString("output was cut short: something the command left running still held the pipe and was killed\n")
	}
	output, note, stoppedAt := res.CombinedOutput, "", ""
	cutStatusCapture := false
	if isFailFastStop(res) {
		note = failFastExitNote
		cutStatusCapture = readsUnguardedExitStatus(modelCommand)
		if command, rest, ok := splitFailFastStop(output); ok {
			output, stoppedAt = rest, command
		}
	}
	b.WriteString(output)
	if res.ExitCode != 0 {
		if looksLikeBashism(res.CombinedOutput) {
			b.WriteString("\n" + shellHintLine)
		}
		if stoppedAt != "" {
			fmt.Fprintf(&b, "\n"+failFastStoppedLine, stoppedAt)
		}
		if cutStatusCapture {
			b.WriteString("\n" + failFastStatusCaptureNote)
		}
		if label := confinementFailureLabel(res, ranGitNetworkVerb, escalationOffered); label != "" {
			b.WriteString("\n" + label)
		}
		fmt.Fprintf(&b, "\n[exit code %d%s]", res.ExitCode, note)
		return errSummary(callID, b.String(), processEndingOf(res))
	}
	return okSummary(callID, b.String(), processEndingOf(res))
}

// processEndingOf is the domain.ProcessEnding a one-shot run's result carries: the facts
// subprocessToolResult states in its prose, as data a host reads instead of the exit marker. The
// code is the marker's, so a run reporting -1 — signalled, timed out, denial-stopped, a start
// failure, a broken I/O copy or a drain-wedged leader — is ProcessKilled with -1, as is any other
// failed run the time limit or the denial watch stopped; every other run exited on its own.
// TimedOut is set where the prose says "command timed out"; DenialStopped only on the failed run
// whose prose carries the stop label (confinementDenialStopLabel), since a run that finished
// cleanly before the kill landed keeps its success result.
func processEndingOf(res subprocess.SubprocessResult) domain.ProcessEnding {
	failed := res.ExitCode != 0
	denialStopped := failed && res.DenialStopped
	state := domain.ProcessExited
	if res.ExitCode == -1 || (failed && (res.TimedOut || denialStopped)) {
		state = domain.ProcessKilled
	}
	return domain.ProcessEnding{State: state, ExitCode: res.ExitCode, TimedOut: res.TimedOut, DenialStopped: denialStopped}
}

var (
	_ domain.Tool           = (*Terminal)(nil)
	_ domain.SubprocessTool = (*Terminal)(nil)
)
