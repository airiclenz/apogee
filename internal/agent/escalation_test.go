package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/tools"
)

// escalationCtxProbe is a tool that records what domain.EscalationOffered read on the context it
// was executed under: the answer runTool stamps for the Agent running the call.
type escalationCtxProbe struct {
	offered *bool
}

func (escalationCtxProbe) Name() string            { return "escalation_ctx_probe" }
func (escalationCtxProbe) Description() string     { return "records the escalation answer on its context" }
func (escalationCtxProbe) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (p escalationCtxProbe) Execute(ctx context.Context, call domain.ToolCall) (domain.ToolResult, error) {
	*p.offered = domain.EscalationOffered(ctx)
	return domain.ToolResult{CallID: call.ID, Content: "ok"}, nil
}

// escalationAgent builds an Agent holding the terminal tool and probe in mode, with confinement on
// or off and a Confiner that can or cannot fence the filesystem. An incapable Confiner still
// admits Auto at construction (it gates each subprocess call instead).
func escalationAgent(t *testing.T, mode domain.Mode, confine, fsConfine bool, extra ...domain.Tool) *Agent {
	t.Helper()
	toolset := append([]domain.Tool{tools.NewTerminal(t.TempDir(), nil)}, extra...)
	cfg := configWithTools(&recordingSink{}, toolset...)
	cfg.Mode = mode
	cfg.Unconfined = !confine
	cfg.Approver = &fakeApprover{decision: domain.ApprovalAllow}
	if fsConfine {
		cfg.Confiner = &fakeConfiner{caps: capsBoth()}
	} else {
		cfg.Confiner = incapableConfiner{}
	}
	a, err := newAgent(cfg, scriptedResponder(t))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	return a
}

// terminalMenuSchema is the schema the Agent's next request offers for terminal, and whether the
// menu carries terminal at all.
func terminalMenuSchema(t *testing.T, a *Agent) (json.RawMessage, bool) {
	t.Helper()
	for _, def := range a.toolMenu() {
		if def.Name == "terminal" {
			return def.Schema, true
		}
	}
	return nil, false
}

// TestEscalationToolMenuOffersTheVariantOnlyInConfinedAuto pins ADR 0113 decision 3 on the menu:
// terminal publishes its escalation variant in exactly one cell — Auto, confine-to-workspace on, a
// backend that fences the filesystem — and its plain schema (the bytes it published before
// escalation existed) everywhere else. Plan does not offer terminal at all.
func TestEscalationToolMenuOffersTheVariantOnlyInConfinedAuto(t *testing.T) {
	t.Parallel()
	terminal := tools.NewTerminal(t.TempDir(), nil)
	plain, variant := terminal.Schema(), terminal.SchemaForEscalation(true)
	if bytes.Equal(plain, variant) {
		t.Fatal("the escalation variant equals the plain schema; the test could not tell them apart")
	}
	for _, testCase := range []struct {
		name      string
		mode      domain.Mode
		confine   bool
		fsConfine bool
		want      bool
	}{
		{name: "auto, confined, fencing backend", mode: domain.ModeAuto, confine: true, fsConfine: true, want: true},
		{name: "auto, confinement off", mode: domain.ModeAuto, confine: false, fsConfine: true},
		{name: "auto, no fencing backend", mode: domain.ModeAuto, confine: true, fsConfine: false},
		{name: "ask-before", mode: domain.ModeAskBefore, confine: true, fsConfine: true},
		{name: "allow-edits", mode: domain.ModeAllowEdits, confine: true, fsConfine: true},
		{name: "plan", mode: domain.ModePlan, confine: true, fsConfine: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			a := escalationAgent(t, testCase.mode, testCase.confine, testCase.fsConfine)
			if got := a.offersEscalation(); got != testCase.want {
				t.Errorf("offersEscalation() = %v, want %v", got, testCase.want)
			}
			schema, offered := terminalMenuSchema(t, a)
			if testCase.mode == domain.ModePlan {
				if offered {
					t.Error("Plan's menu offers terminal")
				}
				return
			}
			if !offered {
				t.Fatal("the menu does not offer terminal")
			}
			want := plain
			if testCase.want {
				want = variant
			}
			if !bytes.Equal(schema, want) {
				t.Errorf("terminal's menu schema:\n%s\nwant (escalation offered = %v):\n%s", schema, testCase.want, want)
			}
		})
	}
}

// TestEscalationToolMenuFollowsALiveSwitch proves the menu reads the live state per request: a
// /mode or /confine switch between two requests flips terminal's schema on the next one, with no
// rebuild.
func TestEscalationToolMenuFollowsALiveSwitch(t *testing.T) {
	t.Parallel()
	a := escalationAgent(t, domain.ModeAuto, true, true)
	terminal := tools.NewTerminal(t.TempDir(), nil)
	plain, variant := terminal.Schema(), terminal.SchemaForEscalation(true)

	steps := []struct {
		name  string
		apply func()
		want  json.RawMessage
	}{
		{name: "confined auto", apply: func() {}, want: variant},
		{name: "after /mode ask-before", apply: func() { a.SetMode(domain.ModeAskBefore) }, want: plain},
		{name: "after /mode auto", apply: func() { a.SetMode(domain.ModeAuto) }, want: variant},
		{name: "after /confine off", apply: func() { a.SetConfineToWorkspace(false) }, want: plain},
		{name: "after /confine on", apply: func() { a.SetConfineToWorkspace(true) }, want: variant},
	}
	for _, step := range steps {
		step.apply()
		schema, offered := terminalMenuSchema(t, a)
		if !offered {
			t.Fatalf("%s: the menu does not offer terminal", step.name)
		}
		if !bytes.Equal(schema, step.want) {
			t.Errorf("%s: terminal's menu schema is the %s, want the %s",
				step.name, schemaVariantName(schema, variant), schemaVariantName(step.want, variant))
		}
	}
}

// schemaVariantName names which terminal schema got is, for a readable failure.
func schemaVariantName(got, variant json.RawMessage) string {
	if bytes.Equal(got, variant) {
		return "escalation variant"
	}
	return "plain schema"
}

// TestEscalationFollowsASubAgentsEffectiveMode proves a sub-agent answers by its own live state
// folded with its parent's: a child spawned in Auto whose parent has since tightened to Ask-before
// runs under the tighter mode, so it offers no escalation.
func TestEscalationFollowsASubAgentsEffectiveMode(t *testing.T) {
	t.Parallel()
	a := escalationAgent(t, domain.ModeAuto, true, true)
	parentMode := domain.ModeAuto
	a.liveMode = func() domain.Mode { return parentMode }
	if !a.offersEscalation() {
		t.Fatal("a confined Auto child under an Auto parent offers no escalation")
	}
	parentMode = domain.ModeAskBefore
	if a.offersEscalation() {
		t.Error("a child whose parent tightened to Ask-before still offers escalation")
	}
}

// TestEscalationOfferedOnTheToolContext proves runTool stamps the Agent's own answer on the context
// a tool runs under: true in the confined-Auto cell, false outside it.
func TestEscalationOfferedOnTheToolContext(t *testing.T) {
	t.Parallel()
	for _, testCase := range []struct {
		name    string
		mode    domain.Mode
		confine bool
		want    bool
	}{
		{name: "confined auto", mode: domain.ModeAuto, confine: true, want: true},
		{name: "unconfined auto", mode: domain.ModeAuto, confine: false},
		{name: "ask-before", mode: domain.ModeAskBefore, confine: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			got := !testCase.want
			probe := escalationCtxProbe{offered: &got}
			a := escalationAgent(t, testCase.mode, testCase.confine, true, probe)
			if _, err := a.runTool(context.Background(), probe, domain.ToolCall{ID: "c1", Tool: probe.Name()}); err != nil {
				t.Fatalf("runTool: %v", err)
			}
			if got != testCase.want {
				t.Errorf("EscalationOffered on the tool's context = %v, want %v", got, testCase.want)
			}
		})
	}
}

// TestEscalationOfferedSchemaNotesIgnoredArgumentsByTheMenu proves the ignored-argument note reads
// the schema the menu offered: terminal's `unconfined` is ignored under the plain schema and
// declared under the variant, and a tool with one schema publishes it in both states.
func TestEscalationOfferedSchemaNotesIgnoredArgumentsByTheMenu(t *testing.T) {
	t.Parallel()
	terminal := tools.NewTerminal(t.TempDir(), nil)
	call := domain.ToolCall{ID: "c1", Tool: "terminal", Arguments: json.RawMessage(`{"command":"ls","unconfined":true}`)}
	result := domain.ToolResult{CallID: "c1", Content: "ok"}

	if noted := tools.NoteIgnoredArguments(terminal, offeredSchema(terminal, false), call, result); noted.Content == result.Content {
		t.Error("under the plain schema, `unconfined` was not noted as ignored")
	}
	if noted := tools.NoteIgnoredArguments(terminal, offeredSchema(terminal, true), call, result); noted.Content != result.Content {
		t.Errorf("under the escalation variant, the result gained a note: %q", noted.Content)
	}

	probe := escalationCtxProbe{offered: new(bool)}
	if !bytes.Equal(offeredSchema(probe, true), probe.Schema()) || !bytes.Equal(offeredSchema(probe, false), probe.Schema()) {
		t.Error("a tool with one schema published something else for an escalation state")
	}
}
