package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/subprocess"
)

// The escalation trust guard is judged through the dispatch it guards: a real repository under
// the confined-Auto cell, an escalated terminal call driven through prepareCall and runCall, and
// the outcome read off the Approver (was a gate reached?), the terminal double (did it run?) and
// the result the model is answered with.

// trustProxy is the repo-local transport-trust setting the refusing cases install.
const trustProxy = "http://proxy.invalid:8080"

// terminalCall is a `terminal` call running command in workdir (the workspace root when empty),
// escalated when unconfined is set.
func terminalCall(t *testing.T, command, workdir string, unconfined bool) domain.ToolCall {
	t.Helper()
	args := map[string]any{"command": command}
	if workdir != "" {
		args["workdir"] = workdir
	}
	if unconfined {
		args["unconfined"] = true
		args["justification"] = "the push needs the user's login"
	}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return domain.ToolCall{ID: "c1", Tool: shellToolName, Arguments: raw}
}

// failingGitSpawn is a git Host whose every launch fails: the config read cannot happen.
func failingGitSpawn() gitexec.Host {
	return gitexec.Host{
		Spawn: func(context.Context, subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
			return subprocess.SubprocessResult{}, errors.New("git could not start")
		},
	}
}

// TestEscalationTrustGuard drives the guard's outcomes in confined Auto: an escalated line that
// runs git at all — a network verb, a local command or a repo-local alias — over a repo-local
// transport-trust key, a git line that moves first, or a config read that fails is refused before
// any gate and never runs; a clean repository, a non-repository workdir, a workdir holding its
// own clean repository below a risky root repository, and an escalation that runs no git reach
// the ordinary gate; a non-escalated push over the same risky config is untouched and runs
// confined; and a Tier-2-forced escalated push is refused all the same. On a terminal whose shell
// is not POSIX the line is read as cmd reads it: a caret-escaped push is a git line, refused over
// the risky config and asked in a clean repository, a glued `cd..` is a move, and so is a command
// word hidden by a variable expansion before git (`%X% sub & git push`), while an expanded
// argument (`echo %CD% & git push`) is not; the same caret line on a POSIX terminal runs no git.
func TestEscalationTrustGuard(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		command    string
		workdir    string
		unconfined bool
		cmdShell   bool
		repo       bool
		proxy      bool
		alias      string
		subRepo    bool
		dangerous  []domain.DangerousRule
		failRead   bool
		wantAsked  int
		wantRan    int
		wantRefuse []string
	}{
		{
			name: "a local http.proxy refuses an escalated push", command: "git push origin main",
			unconfined: true, repo: true, proxy: true,
			wantRefuse: []string{"http.proxy (local)", "global git config"},
		},
		{
			name: "a clean repository reaches the gate", command: "git push origin main",
			unconfined: true, repo: true, wantAsked: 1,
		},
		{
			name: "a line that moves first is refused", command: "cd sub && git push",
			unconfined: true, repo: true, wantRefuse: []string{"workdir"},
		},
		{
			name: "a failing config read is refused", command: "git fetch",
			unconfined: true, repo: true, failRead: true,
			wantRefuse: []string{"could not be read", "git could not start"},
		},
		{
			name: "a non-escalated push runs confined, unguarded", command: "git push",
			repo: true, proxy: true, wantRan: 1,
		},
		{
			name: "a Tier-2-forced escalated push is still refused", command: "git push",
			unconfined: true, repo: true, proxy: true,
			dangerous:  []domain.DangerousRule{{ID: "pushes", Pattern: `git push`, Tier: domain.DangerousTierAsk, Reason: "push"}},
			wantRefuse: []string{"http.proxy (local)"},
		},
		{
			name:    "an escalated clone in a non-repository workdir reaches the gate",
			command: "git clone https://example.invalid/r.git", unconfined: true, wantAsked: 1,
		},
		{
			name: "a workdir holding its own clean repository reaches the gate", command: "git push",
			workdir: "sub", unconfined: true, repo: true, proxy: true, subRepo: true, wantAsked: 1,
		},
		{
			name: "an escalated alias of a network verb over a local http.proxy is refused", command: "git x",
			unconfined: true, repo: true, proxy: true, alias: "push",
			wantRefuse: []string{"http.proxy (local)"},
		},
		{
			name: "an escalated local git command in a clean repository reaches the gate", command: "git status",
			unconfined: true, repo: true, wantAsked: 1,
		},
		{
			name: "an escalated local git command over a local http.proxy is refused", command: "git status",
			unconfined: true, repo: true, proxy: true, wantRefuse: []string{"http.proxy (local)"},
		},
		{
			name: "an escalated local git command that moves first is refused", command: "cd sub && git status",
			unconfined: true, repo: true, proxy: true, wantRefuse: []string{"workdir"},
		},
		{
			name: "an escalation that runs no git is not examined", command: "ls",
			unconfined: true, repo: true, proxy: true, wantAsked: 1,
		},
		{
			name: "a caret-escaped push on a cmd terminal over a local http.proxy is refused", command: "g^it push",
			unconfined: true, cmdShell: true, repo: true, proxy: true,
			wantRefuse: []string{"http.proxy (local)"},
		},
		{
			name: "a caret-escaped push on a cmd terminal in a clean repository reaches the gate", command: "g^it push",
			unconfined: true, cmdShell: true, repo: true, wantAsked: 1,
		},
		{
			name: "a cmd line that moves first is refused", command: "cd..&git push",
			unconfined: true, cmdShell: true, repo: true, wantRefuse: []string{"workdir"},
		},
		{
			name: "a cmd line whose command word is a variable before git is refused", command: "%X% sub & git push",
			unconfined: true, cmdShell: true, repo: true, wantRefuse: []string{"workdir"},
		},
		{
			name: "a cmd line that spells its cd through a substring expansion is refused", command: "c%PATH:~0,0%d sub & git push",
			unconfined: true, cmdShell: true, repo: true, wantRefuse: []string{"workdir"},
		},
		{
			name: "a cmd line with an expanded argument before git reaches the gate", command: "echo %CD% & git push",
			unconfined: true, cmdShell: true, repo: true, wantAsked: 1,
		},
		{
			name: "a caret-escaped push on a POSIX terminal runs no git and is not examined", command: "g^it push",
			unconfined: true, repo: true, proxy: true, wantAsked: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireGit(t)
			root := t.TempDir()
			if tc.repo {
				root, _ = newGitWorkspace(t)
			}
			if tc.proxy {
				mustGit(t, root, "config", "http.proxy", trustProxy)
			}
			if tc.alias != "" {
				mustGit(t, root, "config", "alias.x", tc.alias)
			}
			if tc.subRepo {
				sub := filepath.Join(root, "sub")
				if err := os.Mkdir(sub, 0o755); err != nil {
					t.Fatal(err)
				}
				mustGit(t, sub, "init", "-q")
			}
			sink := &recordingSink{}
			approver := &fakeApprover{decision: domain.ApprovalDeny}
			ran := 0
			cfg := autoConfigWS(sink, &fakeConfiner{caps: capsBoth()}, true, root,
				ruleTerminal{isPOSIX: !tc.cmdShell, root: root, ran: &ran})
			cfg.Approver = approver
			cfg.DangerousRules = tc.dangerous
			a := newRuleAgent(t, cfg)
			if tc.failRead {
				withEngineGit(failingGitSpawn())(a)
			}

			result, _ := prepareAndRun(a, terminalCall(t, tc.command, tc.workdir, tc.unconfined))

			if approver.calls != tc.wantAsked || ran != tc.wantRan {
				t.Fatalf("asked %d, ran %d — want asked %d, ran %d (result %q)",
					approver.calls, ran, tc.wantAsked, tc.wantRan, result.Content)
			}
			if len(tc.wantRefuse) == 0 {
				if strings.Contains(result.Content, "escalation trust guard") {
					t.Errorf("result = %q, want no trust-guard refusal", result.Content)
				}
				return
			}
			if !result.IsError || !strings.Contains(result.Content, "escalation trust guard") {
				t.Fatalf("result = %+v, want the trust guard's refusal", result)
			}
			for _, want := range tc.wantRefuse {
				if !strings.Contains(result.Content, want) {
					t.Errorf("refusal %q does not name %q", result.Content, want)
				}
			}
		})
	}
}

// TestEscalationTrustGuardRefusesAReadPastItsBudget proves the backstop fails closed: a config
// read that never answers is cut at escalationTrustTimeout and the call is refused with the
// reason, never waved through to its gate.
func TestEscalationTrustGuardRefusesAReadPastItsBudget(t *testing.T) {
	// No t.Parallel: the budget is process-wide.
	requireGit(t)
	orig := escalationTrustTimeout
	escalationTrustTimeout = 50 * time.Millisecond
	t.Cleanup(func() { escalationTrustTimeout = orig })

	root, _ := newGitWorkspace(t)
	sink := &recordingSink{}
	approver := &fakeApprover{decision: domain.ApprovalAllow}
	ran := 0
	cfg := autoConfigWS(sink, &fakeConfiner{caps: capsBoth()}, true, root,
		ruleTerminal{isPOSIX: true, root: root, ran: &ran})
	cfg.Approver = approver
	a := newRuleAgent(t, cfg)
	withEngineGit(gitexec.Host{
		Spawn: func(ctx context.Context, _ subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
			<-ctx.Done()
			return subprocess.SubprocessResult{}, ctx.Err()
		},
	})(a)

	result, _ := prepareAndRun(a, terminalCall(t, "git push", "", true))

	if approver.calls != 0 || ran != 0 {
		t.Fatalf("asked %d, ran %d — want the call refused before its gate", approver.calls, ran)
	}
	if !result.IsError || !strings.Contains(result.Content, "took longer than") {
		t.Errorf("result = %+v, want a refusal naming the expired read", result)
	}
}

// TestEscalationTrustGuardReadsTheToolsRoot proves the guard reads the repository the terminal
// tool itself resolves the call's workdir to: where the tool's root and the Agent's WorkspaceDir
// differ, the refusal follows the tool's root — a risky tool root refuses over a clean workspace,
// a clean tool root reaches the gate over a risky workspace — and a tool with no root is refused
// rather than read in the process's own working directory.
func TestEscalationTrustGuardReadsTheToolsRoot(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		toolRisky    bool
		emptyRoot    bool
		wantAsked    int
		wantRefusing string
	}{
		{
			name: "a risky tool root over a clean workspace is refused", toolRisky: true,
			wantRefusing: "http.proxy (local)",
		},
		{
			name: "a clean tool root over a risky workspace reaches the gate", wantAsked: 1,
		},
		{
			name: "a tool with no root is refused", emptyRoot: true,
			wantRefusing: "no workspace root is set",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			requireGit(t)
			toolRoot, _ := newGitWorkspace(t)
			workspace, _ := newGitWorkspace(t)
			if tc.toolRisky {
				mustGit(t, toolRoot, "config", "http.proxy", trustProxy)
			} else {
				mustGit(t, workspace, "config", "http.proxy", trustProxy)
			}
			if tc.emptyRoot {
				toolRoot = ""
			}
			sink := &recordingSink{}
			approver := &fakeApprover{decision: domain.ApprovalDeny}
			ran := 0
			cfg := autoConfigWS(sink, &fakeConfiner{caps: capsBoth()}, true, workspace,
				ruleTerminal{isPOSIX: true, root: toolRoot, ran: &ran})
			cfg.Approver = approver
			a := newRuleAgent(t, cfg)

			result, _ := prepareAndRun(a, terminalCall(t, "git push origin main", "", true))

			if approver.calls != tc.wantAsked || ran != 0 {
				t.Fatalf("asked %d, ran %d — want asked %d, ran 0 (result %q)",
					approver.calls, ran, tc.wantAsked, result.Content)
			}
			if tc.wantRefusing == "" {
				if strings.Contains(result.Content, "escalation trust guard") {
					t.Errorf("result = %q, want no trust-guard refusal", result.Content)
				}
				return
			}
			if !result.IsError || !strings.Contains(result.Content, "escalation trust guard") ||
				!strings.Contains(result.Content, tc.wantRefusing) {
				t.Errorf("result = %+v, want the trust guard's refusal naming %q", result, tc.wantRefusing)
			}
		})
	}
}

// TestEscalationTrustGuardFollowsAnInheritedGitDir proves the guard reads the repository an
// inherited GIT_DIR names, not only the one at the call's workdir: a risky GIT_DIR repository over
// a clean workdir repository is refused with the note naming the key, and a clean GIT_DIR
// repository reaches the gate — over a clean workdir and over a risky one alike, since git reads
// the GIT_DIR repository's config and not the workdir's.
func TestEscalationTrustGuardFollowsAnInheritedGitDir(t *testing.T) {
	// No t.Parallel: t.Setenv changes the process environment.
	requireGit(t)

	cases := []struct {
		name         string
		gitDirRisky  bool
		workdirRisky bool
		wantAsked    int
		wantRefusing string
	}{
		{
			name: "a risky GIT_DIR repository over a clean workdir is refused", gitDirRisky: true,
			wantRefusing: "http.proxy (local)",
		},
		{name: "a clean GIT_DIR repository over a clean workdir reaches the gate", wantAsked: 1},
		{name: "a clean GIT_DIR repository over a risky workdir reaches the gate", workdirRisky: true, wantAsked: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Both repositories are built before t.Setenv: mustGit and newGitWorkspace inherit the
			// process environment, so a GIT_DIR set first would point their own git at it.
			workdir, _ := newGitWorkspace(t)
			gitDirRepo, _ := newGitWorkspace(t)
			if tc.gitDirRisky {
				mustGit(t, gitDirRepo, "config", "http.proxy", trustProxy)
			}
			if tc.workdirRisky {
				mustGit(t, workdir, "config", "http.proxy", trustProxy)
			}
			t.Setenv("GIT_DIR", filepath.Join(gitDirRepo, ".git"))

			sink := &recordingSink{}
			approver := &fakeApprover{decision: domain.ApprovalDeny}
			ran := 0
			cfg := autoConfigWS(sink, &fakeConfiner{caps: capsBoth()}, true, workdir,
				ruleTerminal{isPOSIX: true, root: workdir, ran: &ran})
			cfg.Approver = approver
			a := newRuleAgent(t, cfg)

			result, _ := prepareAndRun(a, terminalCall(t, "git push origin main", "", true))

			if approver.calls != tc.wantAsked || ran != 0 {
				t.Fatalf("asked %d, ran %d — want asked %d, ran 0 (result %q)",
					approver.calls, ran, tc.wantAsked, result.Content)
			}
			if tc.wantRefusing == "" {
				if strings.Contains(result.Content, "escalation trust guard") {
					t.Errorf("result = %q, want no trust-guard refusal", result.Content)
				}
				return
			}
			if !result.IsError || !strings.Contains(result.Content, "escalation trust guard") ||
				!strings.Contains(result.Content, tc.wantRefusing) {
				t.Errorf("result = %+v, want the trust guard's refusal naming %q", result, tc.wantRefusing)
			}
		})
	}
}

// siblingRepoAgent builds the confined-Auto agent the sibling-repository tests drive: a workspace
// repository and a sibling repository beside it — risky (a repo-local http.proxy) when risky is
// set — and a terminal that resolves the workdir itself (ruleTerminal) or, when fallback is set,
// one that states no resolution, so the guard falls back to the Agent's WorkspaceDir. It returns
// the agent, its Approver and the workspace-relative workdir naming the sibling (`../<name>`).
func siblingRepoAgent(t *testing.T, risky, fallback bool) (*Agent, *fakeApprover, string) {
	t.Helper()
	requireGit(t)
	workspace, _ := newGitWorkspace(t)
	sibling := t.TempDir()
	mustGit(t, sibling, "init", "-q")
	if risky {
		mustGit(t, sibling, "config", "http.proxy", trustProxy)
	}
	workdir, err := filepath.Rel(workspace, sibling)
	if err != nil || !strings.HasPrefix(workdir, "..") {
		t.Fatalf("sibling %q is not outside workspace %q (rel %q, err %v)", sibling, workspace, workdir, err)
	}
	var tool domain.Tool = ruleTerminal{isPOSIX: true, root: workspace}
	if fallback {
		tool = markRecordingTerminal{marks: &[]bool{}}
	}
	cfg := autoConfigWS(&recordingSink{}, &fakeConfiner{caps: capsBoth()}, true, workspace, tool)
	approver := &fakeApprover{decision: domain.ApprovalDeny}
	cfg.Approver = approver
	return newRuleAgent(t, cfg), approver, filepath.ToSlash(workdir)
}

// TestEscalationTrustGuardReadsASiblingRepository proves the guard reads the repository an
// escalated call's workdir names outside the workspace (ADR 0114: an escalation runs unconfined,
// so its workdir may lie anywhere): a sibling repository setting a transport-trust key is refused
// with that key named and no gate reached, and a clean sibling reaches the gate — both where the
// terminal resolves the workdir itself and where the guard falls back to the workspace root.
func TestEscalationTrustGuardReadsASiblingRepository(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		risky      bool
		fallback   bool
		wantAsked  int
		wantRefuse string
	}{
		{name: "a risky sibling is refused", risky: true, wantRefuse: "http.proxy (local)"},
		{name: "a clean sibling reaches the gate", wantAsked: 1},
		{name: "a risky sibling is refused on the workspace fallback", risky: true, fallback: true,
			wantRefuse: "http.proxy (local)"},
		{name: "a clean sibling reaches the gate on the workspace fallback", fallback: true, wantAsked: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, approver, workdir := siblingRepoAgent(t, tc.risky, tc.fallback)

			result, _ := prepareAndRun(a, terminalCall(t, "git commit -m x", workdir, true))

			if approver.calls != tc.wantAsked {
				t.Fatalf("asked %d, want %d (result %q)", approver.calls, tc.wantAsked, result.Content)
			}
			if tc.wantRefuse == "" {
				if strings.Contains(result.Content, "escalation trust guard") {
					t.Errorf("result = %q, want no trust-guard refusal", result.Content)
				}
				return
			}
			if !result.IsError || !strings.Contains(result.Content, "escalation trust guard") ||
				!strings.Contains(result.Content, tc.wantRefuse) {
				t.Errorf("result = %+v, want the trust guard's refusal naming %q", result, tc.wantRefuse)
			}
		})
	}
}

// TestEscalationTrustGuardMovesRemedyLeadsToARead walks the guard's own remedy (ADR 0101: no
// refusal may name a route the tool then refuses): a line that cds into a sibling repository is
// refused with escalationMovesMessage, and the same command re-sent as that message says — the
// sibling as `workdir`, no move in the line — is read and reaches the gate, not refused again.
func TestEscalationTrustGuardMovesRemedyLeadsToARead(t *testing.T) {
	t.Parallel()

	for _, fallback := range []bool{false, true} {
		name := "terminal resolves the workdir"
		if fallback {
			name = "workspace fallback"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, approver, workdir := siblingRepoAgent(t, false, fallback)

			moved, _ := prepareAndRun(a, terminalCall(t, "cd "+workdir+" && git commit -m x", "", true))
			if !moved.IsError || moved.Content != escalationMovesMessage {
				t.Fatalf("moving line: result = %+v, want escalationMovesMessage", moved)
			}
			if approver.calls != 0 {
				t.Fatalf("moving line: asked %d, want 0", approver.calls)
			}

			retried, _ := prepareAndRun(a, terminalCall(t, "git commit -m x", workdir, true))
			if strings.Contains(retried.Content, "escalation trust guard") {
				t.Fatalf("remedy: result = %q, want no trust-guard refusal", retried.Content)
			}
			if approver.calls != 1 {
				t.Errorf("remedy: asked %d, want 1 — the call should reach its gate", approver.calls)
			}
		})
	}
}
