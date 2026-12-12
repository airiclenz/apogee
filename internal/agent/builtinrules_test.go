package agent

import (
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
)

// The built-in `git fetch` rule (ADR 0115) is judged through the gate it answers: an Ask-before
// `terminal` call in a real repository, driven through prepareCall and runCall, with the outcome
// read off the Approver (was it asked?) and the decided ApprovalEvent (which rule answered?).

// builtInFetchRemoteURL is the URL the test repositories configure for `origin`; nothing is ever
// fetched from it.
const builtInFetchRemoteURL = "https://example.invalid/r.git"

// builtInGitFetch is the built-in rule as domain.BuiltInAllowRules ships it.
var builtInGitFetch = domain.BuiltInAllowRules()[0]

// newFetchWorkspace is a git repository with one commit and `origin` configured, plus every
// extra repo-local config pair in extraConfig (key, value, key, value, …).
func newFetchWorkspace(t *testing.T, extraConfig ...string) string {
	t.Helper()
	requireGit(t)
	root, _ := newGitWorkspace(t)
	mustGit(t, root, "remote", "add", "origin", builtInFetchRemoteURL)
	for i := 0; i+1 < len(extraConfig); i += 2 {
		mustGit(t, root, "config", extraConfig[i], extraConfig[i+1])
	}
	return root
}

// TestBuiltInGitFetchRule pins the built-in rule's stricter match on an ordinary Ask-before gate:
// a plain `git fetch` of a configured remote, with only allowlisted flags and plain refspecs, is
// answered by the rule even when it is the only one installed; every other form — a URL, a path,
// a program-naming flag, a git global option, a second command, a leading `cd`, a variable, an
// unconfigured remote, another git verb — asks, as does a repository whose own config sets a key
// that reaches a program or a transport-trust key, a workdir outside the workspace, a config read
// that fails, and a set that leaves the built-in rule out. A user rule covering the same line
// answers in its place.
func TestBuiltInGitFetchRule(t *testing.T) {
	t.Parallel()

	globalFetch := domain.AllowRule{Kind: domain.AllowRuleTerminal, Text: "git fetch", Layer: domain.AllowRuleGlobal}
	cases := []struct {
		name        string
		command     string
		outsideDir  bool
		extraConfig []string
		rules       []domain.AllowRule
		failRead    bool
		wantRule    *domain.AllowRule
	}{
		{name: "a bare fetch is covered", command: "git fetch", wantRule: &builtInGitFetch},
		{name: "a quiet fetch of origin is covered", command: "git fetch -q origin", wantRule: &builtInGitFetch},
		{name: "a pruning fetch with a refspec is covered", command: "git fetch --prune origin main", wantRule: &builtInGitFetch},
		{name: "a URL asks", command: "git fetch https://example.invalid/x"},
		{name: "a path asks", command: "git fetch ../other"},
		{name: "an upload-pack flag asks", command: "git fetch --upload-pack=x origin"},
		{name: "a -C global option asks", command: "git -C ../x fetch"},
		{name: "a -c global option asks", command: "git -c a=b fetch"},
		{name: "a second command asks", command: "git fetch origin; rm -f x"},
		{name: "a leading cd asks", command: "cd sub && git fetch origin"},
		{name: "a variable asks", command: "git fetch origin $X"},
		{name: "an unconfigured remote asks", command: "git fetch nosuchremote"},
		{name: "a pull asks", command: "git pull"},
		{name: "a push asks", command: "git push"},
		{name: "a local core.sshCommand asks", command: "git fetch origin", extraConfig: []string{"core.sshCommand", "ssh -v"}},
		{name: "a local http.proxy asks", command: "git fetch origin", extraConfig: []string{"http.proxy", trustProxy}},
		{name: "a workdir outside the workspace asks", command: "git fetch origin", outsideDir: true},
		{name: "a failed config read asks", command: "git fetch origin", failRead: true},
		{name: "a set without the built-in rule asks", command: "git fetch origin", rules: []domain.AllowRule{goTestRule}},
		{
			name: "a user rule covering the line answers in its place", command: "git fetch -q origin",
			rules: []domain.AllowRule{builtInGitFetch, globalFetch}, wantRule: &globalFetch,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := newFetchWorkspace(t, tc.extraConfig...)
			workdir := ""
			if tc.outsideDir {
				workdir = newFetchWorkspace(t)
			}
			rules := tc.rules
			if rules == nil {
				rules = []domain.AllowRule{builtInGitFetch}
			}
			sink := &recordingSink{}
			approver := &fakeApprover{decision: domain.ApprovalDeny}
			cfg := allowRuleConfig(t, sink, approver, rules, ruleTerminal{isPOSIX: true, root: root})
			cfg.WorkspaceDir = root
			a := newRuleAgent(t, cfg)
			if tc.failRead {
				withEngineGit(failingGitSpawn())(a)
			}

			result, _ := prepareAndRun(a, terminalCall(t, tc.command, workdir, false))

			if tc.wantRule == nil {
				if approver.calls != 1 {
					t.Fatalf("asked %d, want the gate asked once (result %q)", approver.calls, result.Content)
				}
				return
			}
			if approver.calls != 0 {
				t.Fatalf("asked %d, want the gate answered by a rule (result %q)", approver.calls, result.Content)
			}
			assertAnsweredBy(t, sink, *tc.wantRule)
		})
	}
}

// assertAnsweredBy fails the test unless the call's decided ApprovalEvent was answered by want
// alone.
func assertAnsweredBy(t *testing.T, sink *recordingSink, want domain.AllowRule) {
	t.Helper()
	for _, e := range approvalEvents(sink.events) {
		if e.Decision != domain.ApprovalAllowedByRule {
			continue
		}
		if len(e.Rules) != 1 || e.Rules[0] != want {
			t.Fatalf("answered by %v, want only %v", e.Rules, want)
		}
		return
	}
	t.Fatalf("no ApprovalEvent decided by a rule, want one answered by %v", want)
}
