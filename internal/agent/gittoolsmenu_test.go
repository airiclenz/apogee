package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/subprocess"
	"github.com/airiclenz/apogee/internal/tools"
)

// ----------------------------------------------------------------------------
// `git-tools-need-repo`: the git family leaves the menu outside a repository
// ----------------------------------------------------------------------------
//
// With the key on (and Bypass off), the session's root decides once, before its first request, with
// one work-tree probe of the workspace (decideGitTools, gitToolsLatch): gitexec.NoRepository takes
// the six git tools off the menu for the session, and every other answer keeps them. toolMenu only
// reads the latch, so a Driver's ContextEstimate never waits on git; a delegate and a background
// host share the root's latch and probe nothing.

// gitToolNames are the six tools the key takes away, in registration order.
var gitToolNames = []string{"git_branch", "git_commit", "git_diff_range", "git_status", "git_log", "git_show"}

// gitToolsRegistry is the six shipped git tools at ws plus one non-git tool, so a menu that drops
// the family still has something to offer.
func gitToolsRegistry(ws string) []domain.Tool {
	return []domain.Tool{
		tools.NewGitBranch(ws),
		tools.NewGitCommit(ws),
		tools.NewGitDiffRange(ws),
		tools.NewGitStatus(ws),
		tools.NewGitLog(ws),
		tools.NewGitShow(ws),
		fakeTool{name: "lookup", readOnly: true, result: "42"},
	}
}

// probeAnswer scripts the work-tree probe's answer for the session's root.
type probeAnswer func(command string) subprocess.SubprocessResult

// noRepositoryAnswer is git's exit 128: the root is not inside a work tree.
func noRepositoryAnswer(command string) subprocess.SubprocessResult {
	if command == treeProbeCommand {
		return subprocess.SubprocessResult{ExitCode: 128, CombinedOutput: "fatal: not a git repository"}
	}
	return subprocess.SubprocessResult{}
}

// workTreeAnswer is git naming root as the top of a work tree.
func workTreeAnswer(root string) probeAnswer {
	return func(command string) subprocess.SubprocessResult {
		if command == treeProbeCommand {
			return subprocess.SubprocessResult{Stdout: "true\n" + root + "\n"}
		}
		return subprocess.SubprocessResult{}
	}
}

// switchableAnswer is a probe answer a test can move between sessions.
type switchableAnswer struct {
	mu     sync.Mutex
	answer probeAnswer
}

func (s *switchableAnswer) set(answer probeAnswer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = answer
}

func (s *switchableAnswer) reply(command string) subprocess.SubprocessResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.answer(command)
}

// gitToolsAgent builds a workspace Agent at a fresh root over gitToolsRegistry with the key set to
// keyOn, its engine git pointed at host, and the upstream it streams from.
func gitToolsAgent(t *testing.T, root string, host gitexec.Host, keyOn bool) (*Agent, *scriptedUpstream) {
	t.Helper()
	cfg := configWithTools(&recordingSink{}, gitToolsRegistry(root)...)
	cfg.WorkspaceDir = root
	cfg.GitToolsNeedRepo = keyOn
	upstream := echoResponder(t, "done")
	a, err := newAgent(cfg, upstream)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	withEngineGit(host)(a)
	return a, upstream
}

// offeredGitTools is the git tools among names, in their order there.
func offeredGitTools(names []string) []string {
	var git []string
	for _, name := range names {
		if slices.Contains(gitToolNames, name) {
			git = append(git, name)
		}
	}
	return git
}

// menuNames is the names a composed menu offers, in order.
func menuNames(menu []domain.ToolDef) []string {
	names := make([]string, 0, len(menu))
	for _, def := range menu {
		names = append(names, def.Name)
	}
	return names
}

// assertGitToolsOffered fails unless names carries all six git tools (want true) or none (false).
func assertGitToolsOffered(t *testing.T, label string, names []string, want bool) {
	t.Helper()
	got := offeredGitTools(names)
	switch {
	case want && !slices.Equal(got, gitToolNames):
		t.Errorf("%s offers git tools %v, want all six %v", label, got, gitToolNames)
	case !want && len(got) != 0:
		t.Errorf("%s offers git tools %v, want none outside a repository", label, got)
	}
	if !slices.Contains(names, "lookup") {
		t.Errorf("%s dropped the non-git tool: %v", label, names)
	}
}

// setGitToolsKey moves `git-tools-need-repo` through the one live-swap door.
func setGitToolsKey(t *testing.T, a *Agent, on bool) {
	t.Helper()
	gen := a.Generation()
	gen.GitToolsNeedRepo = on
	mustSetReactions(t, a, gen)
}

// TestGitToolsMenu_OmittedOutsideARepositoryOnEveryRequest pins the Goal's main case: key on and a
// workspace git says is no repository — no request of the session offers a git tool, and the
// decision cost one probe, taken before the first request.
func TestGitToolsMenu_OmittedOutsideARepositoryOnEveryRequest(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	host, log := scriptedGit(filepath.Join(t.TempDir(), "git"), noRepositoryAnswer)
	a, upstream := gitToolsAgent(t, root, host, true)

	runExchange(t, a, "first")
	runExchange(t, a, "second")

	requests := upstream.requests()
	if len(requests) != 2 {
		t.Fatalf("the upstream saw %d requests, want 2", len(requests))
	}
	for i, req := range requests {
		assertGitToolsOffered(t, fmt.Sprintf("request %d", i+1), req.Tools, false)
	}
	if got := countCommand(log, treeProbeCommand); got != 1 {
		t.Errorf("the work-tree probe ran %d times, want once: the decision latches for the session", got)
	}
}

// TestGitToolsMenu_KeptForEveryOtherProbeAnswer pins the other half of the Goal: a work tree, and
// every answer that is not "no repository" — git unavailable, an Unknown run, an Incomplete one —
// keeps all six tools. Each row first confirms the host gives the kind it is named for.
func TestGitToolsMenu_KeptForEveryOtherProbeAnswer(t *testing.T) {
	t.Parallel()
	rows := []struct {
		name string
		kind gitexec.RepoStateKind
		host func(t *testing.T, root string) gitexec.Host
	}{
		{
			name: "work tree",
			kind: gitexec.WorkTree,
			host: func(t *testing.T, root string) gitexec.Host {
				host, _ := scriptedGit(filepath.Join(t.TempDir(), "git"), workTreeAnswer(root))
				return host
			},
		},
		{
			name: "unavailable",
			kind: gitexec.Unavailable,
			host: func(t *testing.T, _ string) gitexec.Host {
				host, _ := scriptedGit(filepath.Join(t.TempDir(), "git"), noRepositoryAnswer)
				host.Look = func(string) (string, error) { return "", errors.New("git: executable file not found") }
				return host
			},
		},
		{
			name: "unknown",
			kind: gitexec.Unknown,
			host: func(t *testing.T, _ string) gitexec.Host {
				host, _ := scriptedGit(filepath.Join(t.TempDir(), "git"), noRepositoryAnswer)
				spawn := host.Spawn
				host.Spawn = func(ctx context.Context, spec subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
					if gitCommand(spec) == treeProbeCommand {
						return subprocess.SubprocessResult{}, errors.New("spawn refused")
					}
					return spawn(ctx, spec)
				}
				return host
			},
		},
		{
			name: "incomplete",
			kind: gitexec.Incomplete,
			host: func(t *testing.T, _ string) gitexec.Host {
				host, _ := probeScriptedGit(filepath.Join(t.TempDir(), "git"),
					func(command string) (subprocess.SubprocessResult, bool) {
						if command == treeProbeCommand {
							return subprocess.SubprocessResult{}, false
						}
						return subprocess.SubprocessResult{TimedOut: true, ExitCode: -1}, true
					},
					noRepositoryAnswer)
				return host
			},
		},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			host := row.host(t, root)
			if got := host.StateAt(context.Background(), root, nil, time.Minute).Kind; got != row.kind {
				t.Fatalf("the scripted host answers %v, want %v", got, row.kind)
			}
			a, upstream := gitToolsAgent(t, root, host, true)

			runExchange(t, a, "go")

			assertGitToolsOffered(t, "the first request", upstream.last().Tools, true)
			if gitToolsState(a.gitTools.state.Load()) != gitToolsKept {
				t.Errorf("the latch is %d after the first request, want gitToolsKept", a.gitTools.state.Load())
			}
		})
	}
}

// TestGitToolsMenu_OfferedWithTheKeyOffOrUnderBypass pins the ship-off posture: the key off, or on
// under Bypass, offers the six tools outside a repository and spawns no git to decide anything.
func TestGitToolsMenu_OfferedWithTheKeyOffOrUnderBypass(t *testing.T) {
	t.Parallel()
	for _, row := range []struct {
		name          string
		keyOn, bypass bool
	}{
		{name: "key off"},
		{name: "key on under Bypass", keyOn: true, bypass: true},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			host, log := scriptedGit(filepath.Join(t.TempDir(), "git"), noRepositoryAnswer)
			a, upstream := gitToolsAgent(t, root, host, row.keyOn)
			if row.bypass {
				swapBypass(t, a, true)
			}

			runExchange(t, a, "go")
			_ = a.ContextCost()

			assertGitToolsOffered(t, "the first request", upstream.last().Tools, true)
			if got := len(log.all()); got != 0 {
				t.Errorf("the engine git ran %d times, want none: nothing decides with the accessor off", got)
			}
		})
	}
}

// TestGitToolsMenu_ReadsBeforeTheFirstRequestRunNoGit pins the goroutine rule: toolMenu and
// ContextEstimate — a Driver's reads, on its own goroutine — only read the latch, so before the
// first request they offer the tools and leave the git host uncalled.
func TestGitToolsMenu_ReadsBeforeTheFirstRequestRunNoGit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	host, log := scriptedGit(filepath.Join(t.TempDir(), "git"), noRepositoryAnswer)
	a, _ := gitToolsAgent(t, root, host, true)

	assertGitToolsOffered(t, "the undecided menu", menuNames(a.toolMenu()), true)
	if a.ContextEstimate() <= 0 {
		t.Error("ContextEstimate reported nothing for a session with a menu")
	}

	if got := len(log.all()); got != 0 {
		t.Errorf("toolMenu and ContextEstimate ran the engine git %d times, want none", got)
	}
}

// TestGitToolsMenu_ChildTakesTheParentsDecision pins the tree rule: a delegate and a background
// workflow's child share the root's latch, so a parent that decided "no repository" spawns children
// whose decision is already latched before their first request — and whose menus carry no git tool —
// without a probe of their own (a child's own git is gitexec.OS(), which no fake sees).
func TestGitToolsMenu_ChildTakesTheParentsDecision(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	host, log := scriptedGit(filepath.Join(t.TempDir(), "git"), noRepositoryAnswer)
	cfg := subAgentConfig(&recordingSink{}, domain.ModeAllowEdits, gitToolsRegistry(root)...)
	cfg.WorkspaceDir = root
	cfg.GitToolsNeedRepo = true
	parent, err := newAgent(cfg, echoResponder(t, "done"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	withEngineGit(host)(parent)

	runExchange(t, parent, "go")
	if !parent.gitTools.omitted() {
		t.Fatal("the parent did not latch \"no repository\" on its first request")
	}

	delegate, err := parent.newChildAgent("spawn-1", "survey the tree", "surveyor")
	if err != nil {
		t.Fatalf("newChildAgent: %v", err)
	}
	background := spawnOn(t, parent.backgroundHost(), seatConfigured)
	for _, child := range []struct {
		name  string
		agent *Agent
	}{{"the delegate", delegate}, {"the background workflow's child", background}} {
		if child.agent.gitTools != parent.gitTools {
			t.Errorf("%s holds a git-tools latch of its own, want the session's", child.name)
		}
		if !child.agent.gitTools.omitted() {
			t.Errorf("%s's decision is not latched before its first request", child.name)
		}
		assertGitToolsOffered(t, child.name+"'s menu", menuNames(child.agent.toolMenu()), false)
	}

	if got := countCommand(log, treeProbeCommand); got != 1 {
		t.Errorf("the work-tree probe ran %d times, want the parent's one", got)
	}
}

// TestGitToolsContextCost_CountsNoGitToolsOutsideARepository pins the report's agreement with the
// wire: ContextCost forces the same latched decision the first request takes, so with the key on
// outside a repository its tool row counts no git tool and the first request's menu agrees.
func TestGitToolsContextCost_CountsNoGitToolsOutsideARepository(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	offHost, _ := scriptedGit(filepath.Join(t.TempDir(), "git"), noRepositoryAnswer)
	keyOff, _ := gitToolsAgent(t, root, offHost, false)
	host, log := scriptedGit(filepath.Join(t.TempDir(), "git"), noRepositoryAnswer)
	keyOn, upstream := gitToolsAgent(t, root, host, true)

	offRow := contextCostRow(t, keyOff.ContextCost(), contextCostToolMenu)
	onRow := contextCostRow(t, keyOn.ContextCost(), contextCostToolMenu)

	if got := countCommand(log, treeProbeCommand); got != 1 {
		t.Fatalf("ContextCost ran the work-tree probe %d times, want once: it forces the decision", got)
	}
	if want := keyOn.toolSurfaceOf(keyOn.toolMenu()).chars; onRow != want {
		t.Errorf("the key-on tool row = %d B, want the git-less menu's %d B", onRow, want)
	}
	if onRow >= offRow {
		t.Errorf("the key-on tool row = %d B, the key-off one %d B; the omitted git tools must not be counted", onRow, offRow)
	}
	runExchange(t, keyOn, "go")
	assertGitToolsOffered(t, "the first request", upstream.last().Tools, false)
	if got := countCommand(log, treeProbeCommand); got != 1 {
		t.Errorf("the first request probed again (%d probes); it must take ContextCost's decision", got)
	}
}

// contextCostRow is the bytes of the named row of report, failing when it has none.
func contextCostRow(t *testing.T, report domain.ContextCost, name string) int {
	t.Helper()
	for _, row := range report.Rows {
		if row.Name == name {
			return row.Bytes
		}
	}
	t.Fatalf("the context cost has no %q row: %+v", name, report.Rows)
	return 0
}

// TestGitToolsMenu_LiveEditMovesTheNextRequest pins the live-edit case: the key switched on
// mid-session decides before the next request, switched off offers the tools again, and switched on
// once more reuses the latched decision rather than probing again.
func TestGitToolsMenu_LiveEditMovesTheNextRequest(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	host, log := scriptedGit(filepath.Join(t.TempDir(), "git"), noRepositoryAnswer)
	a, upstream := gitToolsAgent(t, root, host, false)

	runExchange(t, a, "key off")
	assertGitToolsOffered(t, "the key-off request", upstream.last().Tools, true)

	setGitToolsKey(t, a, true)
	runExchange(t, a, "key on")
	assertGitToolsOffered(t, "the request after the key went on", upstream.last().Tools, false)

	setGitToolsKey(t, a, false)
	runExchange(t, a, "key off again")
	assertGitToolsOffered(t, "the request after the key went off", upstream.last().Tools, true)

	setGitToolsKey(t, a, true)
	runExchange(t, a, "key on again")
	assertGitToolsOffered(t, "the request after the key went on again", upstream.last().Tools, false)

	if got := countCommand(log, treeProbeCommand); got != 1 {
		t.Errorf("the work-tree probe ran %d times, want once: the decision never moves within a session", got)
	}
}

// TestGitToolsMenu_SessionBoundariesDecideAfresh pins the latch's lifetime: ClearContext and a
// successful RestoreSession each start a session, whose first request decides again.
func TestGitToolsMenu_SessionBoundariesDecideAfresh(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	answer := &switchableAnswer{answer: noRepositoryAnswer}
	host, log := scriptedGit(filepath.Join(t.TempDir(), "git"), answer.reply)
	a, upstream := gitToolsAgent(t, root, host, true)

	runExchange(t, a, "outside a repository")
	assertGitToolsOffered(t, "the first session's request", upstream.last().Tools, false)
	snap, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	answer.set(workTreeAnswer(root))
	if err := a.ClearContext(); err != nil {
		t.Fatalf("ClearContext: %v", err)
	}
	runExchange(t, a, "after the clear")
	assertGitToolsOffered(t, "the request after ClearContext", upstream.last().Tools, true)

	answer.set(noRepositoryAnswer)
	if err := a.RestoreSession(snap); err != nil {
		t.Fatalf("RestoreSession: %v", err)
	}
	runExchange(t, a, "after the restore")
	assertGitToolsOffered(t, "the request after RestoreSession", upstream.last().Tools, false)

	if got := countCommand(log, treeProbeCommand); got != 3 {
		t.Errorf("the work-tree probe ran %d times, want one per session (3)", got)
	}
}
