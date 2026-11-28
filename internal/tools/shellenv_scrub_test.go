package tools

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/airiclenz/apogee/internal/console"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/subprocess"
)

// TestEveryShellCommandToolScrubsARuleAnsweredEnv pins the scrub across the family rather than
// tool by tool: every builtin tool that declares an argument as a shell command line
// (domain.ArgRoleShellCommand) — the line an Allow rule matches by its words alone — hands its
// launcher an environment without CDPATH, BASH_ENV, ENV and exported bash functions when the call
// is rule-answered (scrubRuleAnsweredEnv). A new tool that takes that role without the scrub fails
// here, without anyone remembering to add a test for it.
//
// Both launch doors are faked on the one host builtinToolsWith hands every execution tool: run
// (the one-shot tools) and openConsole (console_open), each recording the argv and environment it
// was handed and launching nothing.
func TestEveryShellCommandToolScrubsARuleAnsweredEnv(t *testing.T) {
	// Not parallel: t.Setenv.
	vectors := []string{"CDPATH", "BASH_ENV", "ENV", "BASH_FUNC_probe%%"}
	for _, name := range vectors {
		t.Setenv(name, "/elsewhere")
	}

	var launchedArgv, launchedEnv []string
	h := defaultExecHost()
	h.run = func(_ context.Context, spec subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
		launchedArgv, launchedEnv = spec.Argv, spec.Env
		return subprocess.SubprocessResult{}, nil
	}
	h.openConsole = func(_ *console.Registry, spec console.OpenSpec) (*console.Console, error) {
		launchedArgv, launchedEnv = spec.Argv, spec.Env
		// A nil Console with a nil error would reach consoleOpenTail; refusing keeps the fake inert.
		return nil, errors.New("not launched")
	}

	shellToolCount := 0
	for _, tool := range builtinToolsWith(t.TempDir(), HostTools{}, h) {
		keys := domain.ArgKeysWithRole(tool, domain.ArgRoleShellCommand)
		if len(keys) == 0 {
			continue
		}
		shellToolCount++
		t.Run(tool.Name(), func(t *testing.T) {
			launchedArgv, launchedEnv = nil, nil
			arguments := map[string]string{}
			for _, key := range keys {
				arguments[key] = "cd sub"
			}
			encoded, err := json.Marshal(arguments)
			if err != nil {
				t.Fatalf("marshal arguments: %v", err)
			}
			// The registry is what console_open reads its opener's target off; the one-shot tools
			// ignore it.
			ctx, _ := consoleTestCtx(t)
			ctx = domain.WithRuleAnswered(ctx)

			call := domain.ToolCall{ID: "c1", Tool: tool.Name(), Arguments: encoded}
			if _, err := tool.Execute(ctx, call); err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}
			if len(launchedArgv) == 0 {
				t.Fatal("the tool never reached its launcher, so the scrub went unexercised")
			}
			for _, name := range vectors {
				if value, present := envValue(launchedEnv, name); present {
					t.Errorf("%s = %q reached a rule-answered launch, want it scrubbed", name, value)
				}
			}
		})
	}
	if shellToolCount == 0 {
		t.Fatal("no builtin tool declares domain.ArgRoleShellCommand; the family this test pins is gone")
	}
}
