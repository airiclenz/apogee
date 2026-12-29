package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/tools"
)

// The two servers the `auto` tests move between.
const (
	localTestEndpoint  = "http://192.168.1.20:8080"
	hostedTestEndpoint = "https://hosted.example.com/api"
)

// `auto` is on at a local server and off at a hosted one, an explicit mode is what it says at either,
// and Bypass and the zero value are off everywhere.
func TestStableSystemMode_ResolvesPerServer(t *testing.T) {
	tests := []struct {
		name                  string
		mode                  domain.StableSystemMode
		bypass                bool
		wantLocal, wantHosted bool
	}{
		{name: "auto", mode: domain.StableSystemAuto, wantLocal: true},
		{name: "true", mode: domain.StableSystemOn, wantLocal: true, wantHosted: true},
		{name: "false", mode: domain.StableSystemOff},
		{name: "zero value"},
		{name: "auto under Bypass", mode: domain.StableSystemAuto, bypass: true},
		{name: "true under Bypass", mode: domain.StableSystemOn, bypass: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for endpoint, want := range map[string]bool{localTestEndpoint: tt.wantLocal, hostedTestEndpoint: tt.wantHosted} {
				cfg := configWithTools(&recordingSink{}, tools.NewTaskList())
				cfg.SystemPrompt = "You are a test agent."
				cfg.Endpoint = endpoint
				cfg.StableSystemMessage = tt.mode
				cfg.Bypass = tt.bypass
				a, err := newAgent(cfg, echoResponder(t, "ok"))
				if err != nil {
					t.Fatalf("newAgent: %v", err)
				}
				writeTaskList(t, a, taskListItems)
				assertTaskListPlacement(t, a, endpoint, want)
			}
		})
	}
}

// A `/server` move changes the answer with the server, both ways, with no settings push.
func TestStableSystemAuto_FollowsAServerSwitch(t *testing.T) {
	cfg := configWithTools(&recordingSink{}, tools.NewTaskList())
	cfg.SystemPrompt = "You are a test agent."
	cfg.Endpoint = localTestEndpoint
	cfg.StableSystemMessage = domain.StableSystemAuto
	a, err := newAgent(cfg, echoResponder(t, "ok"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	a.dial = dialerAnswering(func(string) provider.Responder { return echoResponder(t, "ok") }).dial
	writeTaskList(t, a, taskListItems)
	assertTaskListPlacement(t, a, "the first server", true)

	for _, move := range []struct {
		endpoint string
		want     bool
	}{{hostedTestEndpoint, false}, {localTestEndpoint, true}} {
		if err := a.SwitchUpstream(UpstreamSpec{Dial: domain.Dial{Endpoint: move.endpoint}}); err != nil {
			t.Fatalf("SwitchUpstream(%s): %v", move.endpoint, err)
		}
		assertTaskListPlacement(t, a, move.endpoint, move.want)
	}
}

// A child routed to another server is judged by that server, and an unrouted one by its parent's.
func TestStableSystemAuto_JudgesAChildByItsOwnServer(t *testing.T) {
	for _, tt := range []struct {
		name, parent, target string
		want                 bool
	}{
		{name: "local parent, hosted target", parent: localTestEndpoint, target: hostedTestEndpoint},
		{name: "hosted parent, local target", parent: hostedTestEndpoint, target: localTestEndpoint, want: true},
		{name: "local parent, no target", parent: localTestEndpoint, want: true},
		{name: "hosted parent, no target", parent: hostedTestEndpoint},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := subAgentConfig(&recordingSink{}, domain.ModeAskBefore)
			cfg.Endpoint = tt.parent
			cfg.StableSystemMessage = domain.StableSystemAuto
			parent, err := newAgent(cfg, echoResponder(t, "ok"))
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			parent.dial = dialerAnswering(func(string) provider.Responder { return echoResponder(t, "ok") }).dial
			if tt.target != "" {
				parent.SetDelegationTarget(&DelegationTarget{Dial: domain.Dial{Endpoint: tt.target}, Model: "grunt"})
			}
			child, err := parent.newChildAgent("spawn-1", "survey the tree", "surveyor")
			if err != nil {
				t.Fatalf("newChildAgent: %v", err)
			}
			if got := child.stableSystem(); got != tt.want {
				t.Errorf("child at %q: stableSystem() = %v, want %v", child.cfg.Endpoint, got, tt.want)
			}
		})
	}
}

// A mid-Turn Server fallback from a local server to a hosted one re-sends the request placed for the
// hosted one: the list the failed request left out of the system message is back in it.
func TestStableSystemAuto_FallbackResendsWithTheNewServersPlacement(t *testing.T) {
	r := newSeatRig(t, func(cfg *domain.Config) {
		cfg.SystemPrompt = "You are on the PRIMARY server."
		cfg.StableSystemMessage = domain.StableSystemAuto
	})
	answer := spareAnswer()
	answer.Upstream.Endpoint = hostedTestEndpoint
	r.resolver.answer = func(context.Context, FallbackReport) FallbackAnswer { return answer }
	r.parent.dial = dialerAnswering(func(endpoint string) provider.Responder {
		if endpoint == hostedTestEndpoint {
			return r.spare
		}
		return r.primary
	}).dial
	writeTaskList(t, r.parent, taskListItems)

	stepOnce(t, r.parent, "ask the model")

	if r.primary.calls() != 1 || r.spare.calls() != 1 {
		t.Fatalf("calls primary=%d spare=%d, want 1 each", r.primary.calls(), r.spare.calls())
	}
	for _, sent := range []struct {
		server   string
		req      provider.Request
		inSystem bool
	}{{"local", r.primary.sent()[0], false}, {"hosted", r.spare.sent()[0], true}} {
		system := sent.req.Messages[0].Content
		if got := strings.Contains(system, TaskListFence); got != sent.inSystem {
			t.Errorf("%s request: list in the system message = %v, want %v:\n%s", sent.server, got, sent.inSystem, system)
		}
		if got := requestCarries(sent.req, taskListTailNote(r.parent)); got == sent.inSystem {
			t.Errorf("%s request: list on the tail = %v, want %v", sent.server, got, !sent.inSystem)
		}
	}
}

// assertTaskListPlacement fails t unless the next request a builds carries its task list off the
// system message exactly when wantStable.
func assertTaskListPlacement(t *testing.T, a *Agent, where string, wantStable bool) {
	t.Helper()
	if a.conv.Len() == 0 {
		a.conv.Append(domain.Message{Role: domain.RoleUser, Content: "go on"})
	}
	req, _ := a.buildRequest(1)
	msgs := req.State().Messages
	inSystem := msgs[0].Role == domain.RoleSystem && strings.Contains(msgs[0].Content, TaskListFence)
	onTail := false
	for _, m := range msgs[1:] {
		onTail = onTail || strings.Contains(m.Content, TaskListFence)
	}
	if inSystem == wantStable || onTail != wantStable {
		t.Errorf("%s: list in the system message = %v, on the tail = %v; want the system message free of it: %v",
			where, inSystem, onTail, wantStable)
	}
}
