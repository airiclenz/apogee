package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
)

// handleCapturingTool records the Confinement handle that reached its Execute ctx.
type handleCapturingTool struct {
	handle domain.Confinement
	saw    bool
}

func (h *handleCapturingTool) Name() string { return "fake_capture" }
func (h *handleCapturingTool) Description() string {
	return "test stand-in that records its Confinement handle"
}
func (h *handleCapturingTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }

func (h *handleCapturingTool) Execute(ctx context.Context, call domain.ToolCall) (domain.ToolResult, error) {
	h.handle, h.saw = domain.ConfinementFromContext(ctx)
	return domain.ToolResult{CallID: call.ID, Content: "ok"}, nil
}

// countingGitHost is a gitexec Host whose Look counts its calls and finds no git, so a read
// through it resolves git with the Host's own lookup and then spawns nothing.
func countingGitHost() (gitexec.Host, *atomic.Int64) {
	looks := &atomic.Int64{}
	host := gitexec.Host{Look: func(string) (string, error) {
		looks.Add(1)
		return "", errors.New("no git in this test")
	}}
	return host, looks
}

// assertReadsThroughHost invokes the handle's ReadGitConfig and asserts the Agent's own Host
// resolved git during THAT call: the tree snapshotter shares the Host, so only a Look made inside
// the read proves the reader is bound to it.
func assertReadsThroughHost(t *testing.T, handle domain.Confinement, looks *atomic.Int64) {
	t.Helper()
	if handle.ReadGitConfig == nil {
		t.Fatal("the handle carries no ReadGitConfig; want the Agent's Host reader")
	}
	before := looks.Load()
	if _, err := handle.ReadGitConfig(context.Background(), t.TempDir(), nil, []string{"config", "--list"}); err == nil {
		t.Error("the read succeeded with a Host that finds no git")
	}
	if looks.Load() == before {
		t.Error("the read did not resolve git through the Agent's Host (Look not called during the read)")
	}
}

// TestConfinementHandle_EveryPathCarriesTheHostGitReader pins the one constructor: a handle
// reaching a tool by each of the three paths — the sync reaction permit, a confineChildren Run,
// and a Confine call — carries a ReadGitConfig bound to the Agent's gitHost.
func TestConfinementHandle_EveryPathCarriesTheHostGitReader(t *testing.T) {
	t.Parallel()

	t.Run("sync reaction permit", func(t *testing.T) {
		t.Parallel()
		a := syncAgent(t, &recordingSink{}, &fakeConfiner{caps: capsBoth()}, true)
		host, looks := countingGitHost()
		withEngineGit(host)(a)
		// The caller's Config, not the live one a Rebind writes, names the confiner.
		callerCfg := a.cfg
		callerConfiner := &fakeConfiner{caps: capsBoth()}
		callerCfg.Confiner = callerConfiner

		ctx, err := a.syncPermitCtx(context.Background(), &callerCfg)
		if err != nil {
			t.Fatalf("syncPermitCtx: %v", err)
		}
		handle, ok := domain.ConfinementFromContext(ctx)
		if !ok {
			t.Fatal("no Confinement handle on the sync ctx")
		}
		if handle.Confiner != callerConfiner {
			t.Error("the handle's Confiner is not the caller's Config's")
		}
		assertReadsThroughHost(t, handle, looks)

		permit, ok := domain.SubprocessPermitFromContext(ctx)
		if !ok || permit.Confinement == nil {
			t.Fatal("no confined SubprocessPermit on the sync ctx")
		}
		assertReadsThroughHost(t, *permit.Confinement, looks)
	})

	t.Run("confineChildren Run", func(t *testing.T) {
		t.Parallel()
		a := newWorkspaceAgent(t, t.TempDir())
		host, looks := countingGitHost()
		withEngineGit(host)(a)
		tool := &handleCapturingTool{}
		call := domain.ToolCall{ID: "call-1", Tool: tool.Name()}

		_, outcome := a.executeRun(context.Background(), 0, tool, call, resolution{
			kind:            resolveRun,
			confineChildren: true,
			box:             domain.ConfinementBox{WorkspaceRoot: a.cfg.WorkspaceDir},
		})
		if outcome != dispatchDone {
			t.Fatalf("outcome = %v, want dispatchDone", outcome)
		}
		if !tool.saw {
			t.Fatal("the tool saw no Confinement handle")
		}
		assertReadsThroughHost(t, tool.handle, looks)
	})

	t.Run("Confine call", func(t *testing.T) {
		t.Parallel()
		a := newWorkspaceAgent(t, t.TempDir())
		host, looks := countingGitHost()
		withEngineGit(host)(a)
		tool := &handleCapturingTool{}
		call := domain.ToolCall{ID: "call-1", Tool: tool.Name()}
		box := domain.ConfinementBox{WorkspaceRoot: a.cfg.WorkspaceDir}

		_, outcome := a.executeTool(context.Background(), 0, tool, call, &box)
		if outcome != dispatchDone {
			t.Fatalf("outcome = %v, want dispatchDone", outcome)
		}
		if !tool.saw {
			t.Fatal("the tool saw no Confinement handle")
		}
		assertReadsThroughHost(t, tool.handle, looks)
	})
}
