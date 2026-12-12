package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/airiclenz/apogee/internal/console"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/subprocess"
)

var consoleOpenSpec = toolSpec{
	name: "console_open",
	description: "Open a PERSISTENT interactive program — a REPL, a dev server, a database shell — under a" +
		" pseudo-terminal and leave it running across Turns. Returns a console id: type into it with" +
		" console_send, poll it with console_read, and end it with console_close. Use terminal instead for a" +
		" one-shot command that runs to completion on its own.",
	schema: json.RawMessage(`{
  "type": "object",
  "required": ["command"],
  "properties": {
    "command": {"type": "string", "description": "The command line to start, run through the platform shell inside a pseudo-terminal. Supports pipes, redirection, and globs."},
    "workdir": {"type": "string", "description": "` + workdirDescription + `"},
    "wait_ms": {"type": "integer", "description": "Optional milliseconds to collect the program's first output before returning (default 500, max 10000)"}
  }
}`),
}

type consoleOpenArgs struct {
	Command string `json:"command"`
	Workdir string `json:"workdir"`
	WaitMS  int    `json:"wait_ms"`
}

// consoleTermVar is the terminal type every Console's program is told it is talking to. `dumb`
// asks for the plainest output a program knows how to produce: the Console strips the escape
// sequences it gets anyway (console.stripEscapes), and a program that never emits them in the
// first place spends none of the model's context on cursor motion it cannot see.
const consoleTermVar = "TERM=dumb"

// ConsoleOpen starts a persistent interactive program under a pseudo-terminal and hands the model
// an id to drive it by (ADR 0059). Where terminal is one process per call — ADR 0008's stateless
// floor — a Console is LIVE HOST STATE held on the engine: it outlives the Turn that opened it,
// keeps its shell's cwd, its REPL's bindings and its dev server's port, and dies with the process
// or the delegation that owns it, never with a session snapshot.
//
// It is a SubprocessTool (domain.SubprocessTool): the dispatch disposition runs it under
// Confiner.Confine in Auto with confine-to-workspace on and gates it through Approval when
// fs-confinement is unavailable, exactly as terminal is treated — a shell that stays open is at
// least as much command execution as one that does not. The Resolution is taken per call, so the
// mode a Console was opened under never becomes a standing permission: every console_send is
// resolved again on its own (ADR 0059 §4).
//
// It is DEFAULT-OFF (domain.DefaultOffTool, ADR 0057): the family costs four slots in every
// model's tool list, and a model that never needs an interactive program should not pay for them.
// A `tools.enabled:` entry or a profile roster axis lifts it.
//
// Like terminal, the program runs in the operator's own environment minus apogee's credentials
// and with its PATH scoped out of the workspace (subprocessEnvScopedPath), a line an Allow rule
// answered (domain.RuleAnswered) also runs without CDPATH, BASH_ENV, ENV and exported bash
// functions (scrubRuleAnsweredEnv), and its working directory follows the call's fence (resolveWorkdir, ADR 0114). Unlike terminal there is NO fail-fast preamble: `set -e` ends
// a script at its first failure, and a shell that exits the moment a typed command fails is not a
// console. The live kill-on-denial watch still applies to a confined Console, which is what stops
// a fenced program that was denied instead of leaving it running blind (ADR 0056 §2).
type ConsoleOpen struct {
	toolSpec
	root string
	// secretEnv holds the host-configured credential variables to drop from the child's
	// environment beside apogee's own (HostTools.SecretEnv), read at each call; nil or empty drops
	// apogee's own alone.
	secretEnv *domain.SecretEnv
	// host is the operating system the tool launches through: the platform shell it wraps the
	// line with and scopes the Console's environment through, and the opener that starts the
	// Console under the registry (execHost).
	host execHost
}

// NewConsoleOpen returns a console_open tool whose working directory resolves against root and
// whose child environment drops the secretEnv variables on top of apogee's own credentials (nil ⇒
// apogee's own alone) — the same construction terminal takes, for the same reasons. It runs on
// the real operating system (defaultExecHost); builtinTools builds the five execution tools on
// one host through newConsoleOpen.
func NewConsoleOpen(root string, secretEnv []string) *ConsoleOpen {
	return newConsoleOpen(root, domain.NewSecretEnv(secretEnv), defaultExecHost())
}

// newConsoleOpen is NewConsoleOpen with the host the tool launches through supplied — one
// execHost shared by the execution tools in production, a host carrying fakes in a test.
func newConsoleOpen(root string, secretEnv *domain.SecretEnv, host execHost) *ConsoleOpen {
	return &ConsoleOpen{toolSpec: consoleOpenSpec, root: root, secretEnv: secretEnv, host: host}
}

// ReadOnly reports that console_open is write-capable (false): the program it starts is a shell,
// so the loop must gate or confine it rather than running it freely.
func (t *ConsoleOpen) ReadOnly() bool { return false }

// Subprocess reports that console_open launches an OS subprocess — the marker the disposition
// keys on to confine it in Auto rather than gating it (domain.SubprocessTool).
func (t *ConsoleOpen) Subprocess() bool { return true }

// ArgRoles declares `command` as the shell command line this tool hands to the shell —
// the role (domain.ArgRoleShellCommand) that lets a write-shaped dangerous-action rule judge what
// the line writes rather than every word it names.
func (t *ConsoleOpen) ArgRoles() map[string]domain.ArgRole {
	return map[string]domain.ArgRole{"command": domain.ArgRoleShellCommand}
}

// ResolveWorkdir resolves a call's `workdir` in this tool's own root exactly as Execute does
// (resolveWorkdir), confined or not as the caller says the call will run; a tool with no root is
// an error (resolveToolWorkdir).
func (t *ConsoleOpen) ResolveWorkdir(workdir string, confined bool) (string, error) {
	return resolveToolWorkdir(workdir, t.root, confined)
}

// DefaultOff reports that console_open ships registered but off the default menu (ADR 0057): the
// Console family is enabled by configuration for the models that want it, not by every roster.
func (t *ConsoleOpen) DefaultOff() bool { return true }

// Execute starts the command under a pseudo-terminal and registers it as a Console, returning the
// id and whatever the program printed inside the wait window.
//
// A command line the shell could not parse, a confined call's working directory outside the
// workspace, a shell that resolves inside the workspace, the open-console cap and a platform with
// no pseudo-terminal backend are all surfaced to the model as error RESULTS — every one of them is something it can
// act on. Only ctx cancellation and a confinement-unavailable demotion are Go errors, the
// terminal convention: the second is what makes the disposition gate the call instead of leaving
// an unfenced shell running past the Turn that asked for it. A cancel during the wait window,
// once the Console is open, ends the wait promptly with a nil error: the result still names the
// console id — a started Console is finished work the model must be told about (ADR 0088) — and
// carries the output collected so far and consoleCutShortNote.
func (t *ConsoleOpen) Execute(ctx context.Context, call domain.ToolCall) (domain.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.ToolResult{}, err
	}

	args, fail, ok := decodeToolArgs[consoleOpenArgs](call)
	if !ok {
		return fail, nil
	}
	if strings.TrimSpace(args.Command) == "" {
		return errorResult(call.ID, "command is required"), nil
	}
	// The pre-flight is derived from the raw command line the platform would hand the shell,
	// exactly as terminal's is: empty means a real argv (POSIX sh -c) and a POSIX splitter is
	// the right second opinion; non-empty means cmd.exe, which has none worth giving.
	rawCommandLine := t.host.shell.CommandLine(args.Command)
	if err := preflightCommandLine(args.Command, rawCommandLine == ""); err != nil {
		return errorResult(call.ID, "could not parse command line: "+err.Error()), nil
	}

	dir, err := resolveWorkdir(args.Workdir, t.root, isConfinedCall(ctx))
	if err != nil {
		return errorResult(call.ID, err.Error()), nil
	}

	argv, fail, ok := t.consoleArgv(ctx, call.ID, args.Command)
	if !ok {
		return fail, nil
	}

	registry := console.FromContext(ctx)
	if registry == nil {
		return errorResult(call.ID, "consoles are not available in this session"), nil
	}

	prepare, confined, err := consolePrepare(ctx, argv[0])
	if err != nil {
		return domain.ToolResult{}, err
	}

	env := t.host.subprocessEnvScopedPath(t.root, t.secretEnv.Names(), consoleTermVar)
	if domain.RuleAnswered(ctx) {
		// No human saw this line: an Allow rule cleared it by its words alone, so nothing the
		// Console's shell inherits may redirect a `cd` or run code ahead of it, exactly as for
		// terminal (scrubRuleAnsweredEnv).
		env = scrubRuleAnsweredEnv(env)
	}

	// The opener is the host's own (t.host.openConsole — the Console registry's Open in
	// production, a capturing fake in a test that reads the exact argv, environment and
	// confinement this tool builds — the door execHost.run already is for the one-shot tools).
	opened, err := t.host.openConsole(registry, console.OpenSpec{
		// A delegation owns what it opened: when the sub-agent ends, its Consoles are closed
		// and the parent's are not (ADR 0059 §6). The key is the engine's, minted per delegation
		// and never the model-supplied call id — two siblings can collide on that. Empty at the
		// top level.
		Owner:   domain.ConsoleOwnerFromContext(ctx),
		Command: args.Command,
		Argv:    argv,
		// The raw line goes to the launcher verbatim on Windows, never re-joined from argv:
		// cmd.exe does not read the escapes an argv join adds. "" on POSIX.
		CommandLine: rawCommandLine,
		Dir:         dir,
		Env:         env,
		Confined:    confined,
		Prepare:     prepare,
	})
	if err != nil {
		if errors.Is(err, domain.ErrConfinementUnavailable) {
			// Fail closed the way runSubprocess does: the loop demotes the call to Approval
			// rather than leaving an unfenced shell alive past this Turn.
			return domain.ToolResult{}, err
		}
		return errorResult(call.ID, "could not open a console: "+err.Error()), nil
	}

	header := fmt.Sprintf("console %d opened: %s", opened.ID, args.Command)
	tail, ending := consoleOpenTail(ctx, opened, consoleWait(args.WaitMS, consoleOpenWaitDefaultMS, consoleOpenWaitMaxMS))
	if tail == "" {
		return okSummary(call.ID, header, ending), nil
	}
	return okSummary(call.ID, header+"\n"+tail, ending), nil
}

// consoleArgv resolves the argv the Console actually runs: the platform shell wrapped around the
// model's command line, with the shell resolved to an absolute program.
//
// The resolution and the fence are the shared ones (execHost.shellArgv, exec_host.go): the platform
// hands back a BARE "sh", and the fence measures argv[0] against the writable box — a bare name
// would be measured against apogee's own working directory, which is the workspace itself, and
// every open would be refused. Resolving first also puts the fence where it belongs: on the
// program PATH actually leads to, so an `sh` planted inside the workspace is refused by name
// rather than executed.
func (t *ConsoleOpen) consoleArgv(ctx context.Context, callID, command string) ([]string, domain.ToolResult, bool) {
	argv, err := t.host.shellArgv(ctx, t.root, command)
	if err != nil {
		return nil, errorResult(callID, err.Error()), false
	}
	return argv, domain.ToolResult{}, true
}

// consolePrepare returns the hook that fences a Console's command before it starts, and whether
// the Console will run confined — the one handoff rule the subprocess funnel spawns under
// (subprocess.ConfinementHandoff): no handle on ctx is an unconfined run with nil Prepare (how the
// process layer spells "nothing to prepare"); a handle carrying no Confiner fails CLOSED as
// ErrConfinementUnavailable, the same refusal runSubprocess makes; a live handle yields the hook
// that confines the assembled cmd and seeds the scratch env after it (the empty askpass entries
// and the Git Credential Manager override ahead of the seed). The box and whether the override
// was applied ride only on the funnel's result — a Console renders no denial or login label — so
// both are dropped here.
func consolePrepare(ctx context.Context, program string) (func(*exec.Cmd) error, bool, error) {
	prepare, confined, _, err := subprocess.ConfinementHandoff(ctx, program)
	if prepare == nil {
		return nil, confined, err
	}
	return func(cmd *exec.Cmd) error {
		_, err := prepare(cmd)
		return err
	}, confined, err
}

var (
	_ domain.Tool           = (*ConsoleOpen)(nil)
	_ domain.SubprocessTool = (*ConsoleOpen)(nil)
	_ domain.DefaultOffTool = (*ConsoleOpen)(nil)
)
