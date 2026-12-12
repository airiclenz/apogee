package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/airiclenz/apogee/internal/gitconfigkeys"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/tools"
)

// The escalation trust guard (ADR 0113 decision 8, adr-0113-amend-1210): before an escalated
// `terminal` call whose command line runs git at all (security.RunsGit) meets its gate, dispatch
// reads the repository's OWN config at the call's workdir host-side and refuses the call — no
// gate, no run, an error result naming why — when that config sets a transport-trust key
// (gitconfigkeys.IsTransportTrustKey). An unconfined git uses the user's login, and a committed
// repo-local setting (a proxy, a rewritten remote URL, a disabled TLS check) could send that login
// to another host, possibly with no human watching when an Allow rule answers the gate. Any git
// line counts, not only a network verb: a repo-local alias (`alias.x = push`) makes `git x` one
// that the line's text never names. A terminal whose shell is not POSIX (Windows cmd) has its line
// read as cmd reads it too (security.CmdLineRunsGit), so `g^it push` is a git line and a command
// word hidden by a variable expansion before git (`%X% sub & git push`) is a move. The guard
// reads the repository the escalated git will use: the one at the call's workdir, or the one the
// run's inherited GIT_DIR, GIT_WORK_TREE or GIT_COMMON_DIR names (escalationGitEnv). A line that
// moves itself (security.RunsGitElsewhere, or security.CmdLineRunsGit's elsewhere on a cmd
// terminal) is refused with a note to set `workdir` instead; and it fails closed — a config read
// that fails or outlasts its backstop refuses too, with the reason.
//
// It is dispatch-side I/O precompute beside the commit-secrets pre-check (secretsguard.go):
// resolve() stays pure. It runs only in the cell escalation applies to (escalationGated), on any
// guard verdict but a Tier-1 refuse — a Tier-2 forced look does not excuse the call, since an
// approver at that look sees the command line and not the config it would follow. A call that
// asks for no escalation, or asks outside that cell, is untouched.

// escalationTrustTimeout bounds the guard's whole config read — the repository resolution and
// both listings share one context — so a wedged git can never hold the call's resolution beyond
// it. It is generous because apogee runs on loaded, throttled machines where a cold git is slow
// rather than broken; a healthy repository answers in milliseconds. On expiry the read is
// incomplete and the call is refused (fail closed). It is a package var so a test can lower it.
var escalationTrustTimeout = 60 * time.Second

// escalationTrustRuleID prefixes the guard's audit reason, so the trail names which rule refused.
const escalationTrustRuleID = "escalation-trust"

// escalationMovesMessage answers an escalated git line that runs git elsewhere than the
// call's workdir: the guard read nothing there, so the call cannot proceed.
const escalationMovesMessage = "refused by the escalation trust guard: this command runs git in " +
	"another directory or repository (a cd, pushd, git -C, --git-dir, --work-tree, GIT_DIR= or the " +
	"like), but the guard checks only the repository at the call's workdir, or the one the run's " +
	"inherited GIT_DIR, GIT_WORK_TREE or GIT_COMMON_DIR names — call terminal again with " +
	"`workdir` set to that directory and no move inside the command"

// escalationReadFailedFormat answers an escalated git call whose repository config could
// not be read: the directory, then why.
const escalationReadFailedFormat = "refused by the escalation trust guard: the git config of the " +
	"repository at %s could not be read (%s), so the guard cannot tell where git would send the " +
	"user's login — an escalated git command runs only after that check passes"

// escalationTrustKeysFormat answers an escalated git call over repo-local
// transport-trust settings: the `key (scope)` list.
const escalationTrustKeysFormat = "refused by the escalation trust guard: the repository's own " +
	"git config sets %s, which would decide where an unconfined git sends the user's login — " +
	"move each to the global git config (`git config --global`), or run the command yourself " +
	"outside apogee"

// escalatedCommand is the one argument of an escalated terminal call the guard reads: the
// command line and the workdir it runs in.
type escalatedCommand struct {
	Command string `json:"command"`
	Workdir string `json:"workdir"`
}

// refuseUntrustedEscalation reports the refusal the trust guard gives the call in input, or false
// when the call goes on to its gate. It examines only an escalation in its cell (escalationGated)
// whose guard verdict is not already a Tier-1 refuse and whose command line runs git at all
// (escalationGitReading); every other call returns at once and spawns no git.
func (a *Agent) refuseUntrustedEscalation(ctx context.Context, input resolutionInput) (resolution, bool) {
	if !escalationGated(input) || input.guard.Outcome == security.GuardRefuse {
		return resolution{}, false
	}
	var args escalatedCommand
	if err := json.Unmarshal(input.call.Arguments, &args); err != nil {
		return resolution{}, false
	}
	runsGit, elsewhere := a.escalationGitReading(input.call.Tool, args.Command)
	if !runsGit {
		return resolution{}, false
	}
	if elsewhere {
		return escalationRefusal(escalationMovesMessage, "the command line moves before git"), true
	}
	return a.escalationTrustCheck(ctx, input.call.Tool, args.Workdir)
}

// escalationGitReading reports whether command runs git at all and whether it runs git elsewhere
// than the call's workdir, read by the shell the tool named toolName hands it: on a terminal that
// states a non-POSIX shell (posixShellReporter) — Windows cmd — by security.CmdLineRunsGit, which
// unites the POSIX reading with cmd's own escapes and moves; otherwise by the POSIX reading
// (security.RunsGit, security.RunsGitElsewhere).
func (a *Agent) escalationGitReading(toolName, command string) (runsGit, elsewhere bool) {
	if tool, ok := a.lookupTool(toolName); ok {
		if shell, isShell := tool.(posixShellReporter); isShell && !shell.POSIXShell() {
			return security.CmdLineRunsGit(command)
		}
	}
	return security.RunsGit(command), security.RunsGitElsewhere(command)
}

// escalationTrustCheck reads the repository config at workdir (resolved by the call's tool as it
// will resolve it at run time — escalationWorkdir), under the git repository variables the run
// inherits (escalationGitEnv), and returns the refusal when the read fails or a local/worktree
// entry sets a transport-trust key. A workdir no repository reaches has no repo-local config and
// passes.
func (a *Agent) escalationTrustCheck(ctx context.Context, toolName, workdir string) (resolution, bool) {
	dir, err := a.escalationWorkdir(toolName, workdir)
	if err != nil {
		return escalationRefusal(fmt.Sprintf(escalationReadFailedFormat, workdirLabel(workdir), err), err.Error()), true
	}

	readCtx, cancel := context.WithTimeout(ctx, escalationTrustTimeout)
	defer cancel()

	entries, err := readRepoLocalConfig(readCtx, a.gitHost, dir, a.escalationGitEnv(toolName))
	if err != nil {
		if errors.Is(readCtx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("the read took longer than %s", escalationTrustTimeout)
		}
		return escalationRefusal(fmt.Sprintf(escalationReadFailedFormat, dir, err), err.Error()), true
	}
	keys := strings.Join(transportTrustKeys(entries), ", ")
	if keys == "" {
		return resolution{}, false
	}
	return escalationRefusal(fmt.Sprintf(escalationTrustKeysFormat, keys), keys), true
}

// workdirResolver is the optional interface an execution tool (terminal, console_open,
// python_exec) resolves a call's `workdir` through ((*tools.Terminal).ResolveWorkdir and its
// siblings): against the tool's OWN root, exactly as its Execute will, confined or not as the
// caller says the call will run (ADR 0114 — the workdir follows the call's fence: anywhere
// unconfined, inside the workspace confined). A tool with no root answers an error. Two readers ask
// it: the Escalation trust guard, unconfined (escalationWorkdir), and dispatch's confined-workdir
// check, confined (refuseConfinedWorkdirEscape, dispatch.go).
type workdirResolver interface {
	ResolveWorkdir(workdir string, confined bool) (string, error)
}

// escalationTarget is the optional interface a `terminal` tool states for the Escalation trust
// guard: its workdirResolver, through which the guard resolves an escalated call's workdir
// unconfined (an approved escalation runs with no box, ADR 0113 decision 4), so it reads the
// repository the command really runs in even where the tool's root and the Agent's WorkspaceDir
// differ or the workdir leaves the workspace; and EscalationGitEnv, the GIT_DIR, GIT_WORK_TREE and
// GIT_COMMON_DIR entries of the environment that run inherits, which point its git at another
// repository than the workdir reaches.
type escalationTarget interface {
	workdirResolver
	EscalationGitEnv() []string
}

// The execution tools state these interfaces: a renamed method would otherwise drop the guard to
// the workspace resolution without a word, so the compiler holds them to it.
var (
	_ escalationTarget = (*tools.Terminal)(nil)
	_ workdirResolver  = (*tools.ConsoleOpen)(nil)
	_ workdirResolver  = (*tools.PythonExec)(nil)
)

// escalationTargetOf reports the escalationTarget the tool named toolName states, if any.
func (a *Agent) escalationTargetOf(toolName string) (escalationTarget, bool) {
	tool, ok := a.lookupTool(toolName)
	if !ok {
		return nil, false
	}
	target, ok := tool.(escalationTarget)
	return target, ok
}

// escalationGitEnv is the git repository variables the escalated run of the tool named toolName
// inherits — the tool's own statement (escalationTarget), otherwise apogee's own environment,
// which a child inherits by default — so the guard's read follows an inherited GIT_DIR to the
// repository git will use. A relative value resolves against the read's directory, the run's own.
func (a *Agent) escalationGitEnv(toolName string) []string {
	if target, ok := a.escalationTargetOf(toolName); ok {
		return target.EscalationGitEnv()
	}
	return security.GitRepositoryEnv(os.Environ())
}

// escalationWorkdir resolves the call's workdir the way the tool named toolName will run it,
// unconfined — an approved escalation runs with no box, so its workdir may leave the workspace
// (ADR 0114): by the tool's own resolution (escalationTarget) when it states one, otherwise
// against the workspace root (workspaceWorkdir). Either way an unset root — an empty resolved
// directory, which would read the process's own working directory — is an error, so the guard
// fails closed.
func (a *Agent) escalationWorkdir(toolName, workdir string) (string, error) {
	resolve := a.workspaceWorkdir
	if target, ok := a.escalationTargetOf(toolName); ok {
		resolve = func(workdir string) (string, error) { return target.ResolveWorkdir(workdir, false) }
	}
	dir, err := resolve(workdir)
	if err != nil {
		return "", err
	}
	if dir == "" {
		return "", errNoWorkspaceRoot
	}
	return dir, nil
}

// errNoWorkspaceRoot is the guard's fail-closed reason when no root resolves the call's workdir.
var errNoWorkspaceRoot = errors.New("no workspace root is set")

// workspaceWorkdir resolves workdir against the Agent's WorkspaceDir, unfenced as the escalated
// run will resolve it (an empty workdir is the root itself, and one outside the root resolves to
// where it lies — security.ResolveUnfenced): the guard's resolution for a tool that states none of
// its own.
func (a *Agent) workspaceWorkdir(workdir string) (string, error) {
	root := a.cfg.WorkspaceDir
	if root == "" {
		return "", errNoWorkspaceRoot
	}
	if workdir == "" {
		return root, nil
	}
	return security.ResolveUnfenced(workdir, root), nil
}

// workdirLabel names a workdir the guard could not resolve in its refusal.
func workdirLabel(workdir string) string {
	if workdir == "" {
		return "the workspace root"
	}
	return workdir
}

// readRepoLocalConfig resolves git through host's fence and lists the repository's own config
// at dir under gitEnv — the run's inherited git repository variables, appended last to the read's
// environment so they name the repository git will use. A git that cannot be resolved is a read
// failure: the guard fails closed.
func readRepoLocalConfig(ctx context.Context, host gitexec.Host, dir string, gitEnv []string) ([]gitexec.RepoLocalEntry, error) {
	gitPath, err := host.Resolve(ctx, dir)
	if err != nil {
		return nil, err
	}
	return host.RepoLocalConfig(ctx, gitPath, dir, gitEnv)
}

// transportTrustKeys lists each transport-trust entry of entries as `key (scope)`, once per key
// and scope, in the order git listed them.
func transportTrustKeys(entries []gitexec.RepoLocalEntry) []string {
	var (
		keys []string
		seen = map[string]bool{}
	)
	for _, entry := range entries {
		if !gitconfigkeys.IsTransportTrustKey(entry.Key, entry.Value, entry.HasValue) {
			continue
		}
		label := fmt.Sprintf("%s (%s)", entry.Key, entry.Scope)
		if seen[label] {
			continue
		}
		seen[label] = true
		keys = append(keys, label)
	}
	return keys
}

// escalationRefusal is the Refuse verdict the guard hands executeRefuse: the model-facing
// message, and an audit record under the Tier-1 refusal decision whose reason names the rule.
func escalationRefusal(message, auditDetail string) resolution {
	return resolution{
		kind:          resolveRefuse,
		reason:        message,
		auditDecision: security.AuditDangerousRefused,
		auditReason:   escalationTrustRuleID + ": " + auditDetail,
	}
}
