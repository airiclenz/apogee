package tools

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/console"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/security"
)

// consoleTestCtx returns a context carrying a fresh Console registry, closed when the test ends.
// Every Console tool reads its registry off the context (console.FromContext), which is what the
// engine installs on each dispatch, so this is the whole of the wiring a tool needs.
func consoleTestCtx(t *testing.T) (context.Context, *console.Registry) {
	t.Helper()
	// t.TempDir registers its RemoveAll on the first call only, and cleanups run LIFO: claim it
	// before CloseAll so every TempDir the test takes is removed after its Consoles have exited —
	// Windows refuses to delete a directory a running cmd.exe still has as its working directory.
	t.TempDir()
	registry := console.New()
	t.Cleanup(registry.CloseAll)
	return console.WithRegistry(context.Background(), registry), registry
}

func consoleOpenCall(id, command string, waitMS int) domain.ToolCall {
	return domain.ToolCall{
		ID:        id,
		Tool:      "console_open",
		Arguments: []byte(fmt.Sprintf(`{"command":%q,"wait_ms":%d}`, command, waitMS)),
	}
}

// skipWithoutPOSIXShell skips a test that needs a real `sh` behind a pseudo-terminal, or a
// confined Console fenced by fakeConfiner — which sets no restricted token, so a Windows confined
// open fails closed on it; console_open_windows_test.go drives the real Windows Confiner instead.
// A test whose command reads the same under either platform shell and expects no confined success
// runs on Windows too.
func skipWithoutPOSIXShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("drives a POSIX sh under a pseudo-terminal; the Windows platform shell is cmd.exe")
	}
}

func TestConsoleOpen_Markers(t *testing.T) {
	t.Parallel()
	tool := NewConsoleOpen(t.TempDir(), nil)

	if tool.Name() != "console_open" {
		t.Errorf("Name() = %q, want console_open", tool.Name())
	}
	if tool.ReadOnly() {
		t.Error("console_open must be write-capable (ReadOnly()==false)")
	}
	if !domain.IsSubprocessTool(tool) {
		t.Error("console_open must be a SubprocessTool: it starts a shell")
	}
	if !domain.IsDefaultOff(tool) {
		t.Error("console_open must ship default-off (ADR 0057)")
	}
}

// TestConsoleOpen_OpensAndNamesTheConsole pins the first line of the open result: the model
// addresses everything else in the family by the id it reads here, so the id and the command it
// belongs to have to be the first thing in the result.
func TestConsoleOpen_OpensAndNamesTheConsole(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	ctx, registry := consoleTestCtx(t)
	tool := NewConsoleOpen(t.TempDir(), nil)

	res, err := tool.Execute(ctx, consoleOpenCall("c1", "sh", 200))

	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if res.IsError {
		t.Fatalf("open produced an error result: %q", res.Content)
	}
	if first, _, _ := strings.Cut(res.Content, "\n"); first != "console 1 opened: sh" {
		t.Errorf("first line = %q, want %q", first, "console 1 opened: sh")
	}
	if ids := registry.OpenIDs(); !slices.Equal(ids, []int{1}) {
		t.Errorf("OpenIDs() = %v, want [1]", ids)
	}
}

// TestConsoleOpen_ExitedProgramIsReportedNotHidden covers the other half of the open result: a
// command that is over before the window closes reports its exit code, because "console 2 opened"
// on its own would tell the model it has something to talk to when it has not.
func TestConsoleOpen_ExitedProgramIsReportedNotHidden(t *testing.T) {
	t.Parallel()
	ctx, _ := consoleTestCtx(t)
	tool := NewConsoleOpen(t.TempDir(), nil)

	res, err := tool.Execute(ctx, consoleOpenCall("c1", "exit 3", 2000))

	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !strings.Contains(res.Content, "exited with code 3") {
		t.Errorf("result = %q, want it to report the exit code", res.Content)
	}
}

// TestConsoleOpen_FloodCarriesOneTruncationMarker pins the open result over a program that floods
// its terminal inside the window: the collector's own capped buffer bounds it, and the model reads
// exactly one truncation marker ahead of the exit line.
func TestConsoleOpen_FloodCarriesOneTruncationMarker(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	ctx, _ := consoleTestCtx(t)
	tool := NewConsoleOpen(t.TempDir(), nil)

	res, err := tool.Execute(ctx, consoleOpenCall("c1", "yes | head -c 2000000", 10_000))

	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	cutTruncationMarker(t, res.Content)
	if !strings.HasSuffix(res.Content, "exited with code 0") {
		t.Errorf("result did not end with the exit status: %q", lastLine(res.Content))
	}
}

// TestConsoleOpen_ScrubsCredentialsAndAsksForADumbTerminal asserts on the spec the tool hands the
// registry: the console's program runs in the operator's environment minus apogee's own key, and
// is told it is talking to a dumb terminal so it spends none of the model's context on escape
// sequences the Console strips anyway.
func TestConsoleOpen_ScrubsCredentialsAndAsksForADumbTerminal(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_API_KEY", "sk-secret-value")
	t.Setenv("APOGEE_TEST_PROVIDER_KEY", "sk-configured-value")

	var captured console.OpenSpec
	h := defaultExecHost()
	h.openConsole = func(registry *console.Registry, spec console.OpenSpec) (*console.Console, error) {
		captured = spec
		return registry.Open(spec)
	}

	ctx, _ := consoleTestCtx(t)
	tool := newConsoleOpen(t.TempDir(), domain.NewSecretEnv([]string{"APOGEE_TEST_PROVIDER_KEY"}), h)

	if _, err := tool.Execute(ctx, consoleOpenCall("c1", "sh", 10)); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}

	if !slices.Contains(captured.Env, consoleTermVar) {
		t.Errorf("child environment does not carry %q", consoleTermVar)
	}
	for _, entry := range captured.Env {
		if strings.HasPrefix(entry, "APOGEE_API_KEY=") || strings.HasPrefix(entry, "APOGEE_TEST_PROVIDER_KEY=") {
			t.Errorf("a credential reached the console's environment: %q", entry)
		}
	}
	if captured.Command != "sh" {
		t.Errorf("Command = %q, want the model's own line", captured.Command)
	}
	if captured.Owner != "" {
		t.Errorf("Owner = %q, want empty at the top level", captured.Owner)
	}
}

// TestConsoleOpen_RuleAnsweredLineDropsEnvVectors pins the scrub a Console an Allow rule answered
// starts under, as TestTerminal_RuleAnsweredLineDropsEnvVectors does for terminal: CDPATH,
// BASH_ENV, ENV and an exported bash function are absent from the spec the opener receives when
// the call's context carries domain.WithRuleAnswered, and all four are inherited when it does not.
// The fake opener launches nothing, so the assertion reads the captured spec, never a shell's env.
func TestConsoleOpen_RuleAnsweredLineDropsEnvVectors(t *testing.T) {
	// Not parallel: t.Setenv.
	vectors := map[string]string{
		"CDPATH":            "/elsewhere",
		"BASH_ENV":          "/elsewhere/rc",
		"ENV":               "/elsewhere/rc",
		"BASH_FUNC_probe%%": "() { echo planted; }",
	}
	for name, value := range vectors {
		t.Setenv(name, value)
	}

	cases := []struct {
		name           string
		isRuleAnswered bool
		wantPresent    bool
	}{
		{name: "rule answered", isRuleAnswered: true, wantPresent: false},
		{name: "human approved", isRuleAnswered: false, wantPresent: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var captured console.OpenSpec
			h := defaultExecHost()
			h.openConsole = func(_ *console.Registry, spec console.OpenSpec) (*console.Console, error) {
				captured = spec
				return nil, errors.New("not launched")
			}
			ctx, _ := consoleTestCtx(t)
			if tc.isRuleAnswered {
				ctx = domain.WithRuleAnswered(ctx)
			}

			if _, err := newConsoleOpen(t.TempDir(), nil, h).Execute(ctx, consoleOpenCall("c1", "cd sub", 10)); err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}
			if len(captured.Argv) == 0 {
				t.Fatal("the opener was not reached")
			}

			for name, value := range vectors {
				got, present := envValue(captured.Env, name)
				if present != tc.wantPresent {
					t.Errorf("%s present = %v (value %q), want %v", name, present, got, tc.wantPresent)
				}
				if present && got != value {
					t.Errorf("%s = %q, want the inherited %q", name, got, value)
				}
			}
			if !slices.Contains(captured.Env, consoleTermVar) {
				t.Errorf("child environment does not carry %q beside the scrub", consoleTermVar)
			}
		})
	}
}

// TestConsoleOpen_HandsTheRawCommandLineToTheOpener pins that the opener receives the platform's
// verbatim command line for the model's line — the string a Windows launch hands to cmd.exe
// unjoined — and the empty one where the platform's argv joining is faithful. The Windows rules
// ride in on the tool's own execHost; the fake opener launches nothing.
func TestConsoleOpen_HandsTheRawCommandLineToTheOpener(t *testing.T) {
	t.Parallel()
	const command = `echo "hi there"`

	tests := []struct {
		name  string
		shell func(execHost) execHost
	}{
		{"this platform's rules", func(h execHost) execHost { return h }},
		{"Windows raw-command-line rules", func(h execHost) execHost {
			h.shell = rawCmdlineHost{Host: h.shell}
			return h
		}},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			var captured console.OpenSpec
			h := testCase.shell(defaultExecHost())
			h.openConsole = func(_ *console.Registry, spec console.OpenSpec) (*console.Console, error) {
				captured = spec
				return nil, errors.New("not launched")
			}
			ctx, _ := consoleTestCtx(t)

			if _, err := newConsoleOpen(t.TempDir(), nil, h).Execute(ctx, consoleOpenCall("c1", command, 10)); err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}

			if captured.Command != command {
				t.Fatalf("the opener was not reached with the model's line (Command = %q)", captured.Command)
			}
			if want := h.shell.CommandLine(command); captured.CommandLine != want {
				t.Errorf("CommandLine = %q, want the platform's verbatim %q", captured.CommandLine, want)
			}
		})
	}
}

// TestConsoleOpen_StampsTheEngineMintedOwnerKey pins WHICH identity ownership rides on. The tool
// reads the engine-minted owner key, which is what a delegation's end reaps by; the spawn call id
// beside it is display identity the model chose, and two siblings of one Turn can carry the same
// one — so a context carrying only that owns nothing.
func TestConsoleOpen_StampsTheEngineMintedOwnerKey(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		stamp func(context.Context) context.Context
		want  string
	}{
		{
			name:  "the engine's owner key is what the Console records",
			stamp: func(ctx context.Context) context.Context { return domain.WithConsoleOwner(ctx, "run-7") },
			want:  "run-7",
		},
		{
			name:  "a spawn call id alone owns nothing",
			stamp: func(ctx context.Context) context.Context { return domain.WithSpawnCallID(ctx, "call_sub") },
			want:  "",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			var captured console.OpenSpec
			h := defaultExecHost()
			h.openConsole = func(registry *console.Registry, spec console.OpenSpec) (*console.Console, error) {
				captured = spec
				return registry.Open(spec)
			}
			ctx, _ := consoleTestCtx(t)

			_, err := newConsoleOpen(t.TempDir(), nil, h).Execute(testCase.stamp(ctx), consoleOpenCall("c1", "sh", 10))

			if err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}
			if captured.Owner != testCase.want {
				t.Errorf("Owner = %q, want %q", captured.Owner, testCase.want)
			}
		})
	}
}

// TestConsoleOpen_RefusesAShellResolvingInsideTheWorkspace pins the exec fence at the one
// resolution site this tool has: an `sh` the model could have written is not an `sh`, so a PATH
// leading into the workspace is refused by name rather than executed.
func TestConsoleOpen_RefusesAShellResolvingInsideTheWorkspace(t *testing.T) {
	skipWithoutPOSIXShell(t)
	// Not parallel: t.Setenv.
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bin, "sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("PATH", bin)

	ctx, _ := consoleTestCtx(t)
	res, err := NewConsoleOpen(root, nil).Execute(ctx, consoleOpenCall("c1", "echo hi", 10))

	if err != nil {
		t.Fatalf("Execute err = %v, want nil (a refused program is a result)", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "resolves inside") {
		t.Errorf("result = %q (isError=%v), want the exec fence refusal", res.Content, res.IsError)
	}
}

// TestConsoleOpen_WorkdirEscapeIsAnErrorResult pins the confined half of ADR 0114's workdir rule:
// a call carrying a Confinement handle whose workdir escapes the root is refused as an error result
// that opens with the ErrPathEscape sentence, and no Console is started.
func TestConsoleOpen_WorkdirEscapeIsAnErrorResult(t *testing.T) {
	t.Parallel()
	ctx, registry := consoleTestCtx(t)
	ctx = domain.WithConfinement(ctx, domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})
	call := domain.ToolCall{
		ID:        "c1",
		Tool:      "console_open",
		Arguments: []byte(`{"command":"pwd","workdir":"../../etc"}`),
	}

	res, err := NewConsoleOpen(t.TempDir(), nil).Execute(ctx, call)

	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !res.IsError || !strings.HasPrefix(res.Content, security.ErrPathEscape.Error()) {
		t.Errorf("result = %q (isError=%v), want a confined workdir escaping the root refused with the ErrPathEscape sentence", res.Content, res.IsError)
	}
	if ids := registry.OpenIDs(); len(ids) != 0 {
		t.Errorf("OpenIDs() = %v, want none — a refused workdir must start nothing", ids)
	}
}

// TestConsoleOpen_ConfinementUnavailablePropagates is the fail-closed case: a Confinement handle
// carrying no Confiner is broken wiring, and opening a shell that then OUTLIVES the Turn is the
// last thing to do about it. The demotion reaches the loop as a Go error, as it does for terminal.
func TestConsoleOpen_ConfinementUnavailablePropagates(t *testing.T) {
	t.Parallel()
	ctx, registry := consoleTestCtx(t)
	ctx = domain.WithConfinement(ctx, domain.Confinement{
		Box: domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})

	_, err := NewConsoleOpen(t.TempDir(), nil).Execute(ctx, consoleOpenCall("c1", "sh", 10))

	if !errors.Is(err, domain.ErrConfinementUnavailable) {
		t.Fatalf("Execute err = %v, want ErrConfinementUnavailable", err)
	}
	if ids := registry.OpenIDs(); len(ids) != 0 {
		t.Errorf("OpenIDs() = %v, want none — a refused confinement must start nothing", ids)
	}
}

// TestConsoleOpen_ConfinesThroughTheHandleOnContext proves the Confine handoff happens on the
// command the pseudo-terminal actually starts: the Prepare hook the tool builds is what the
// process layer calls before the pty is opened.
func TestConsoleOpen_ConfinesThroughTheHandleOnContext(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	ctx, _ := consoleTestCtx(t)
	confiner := &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}}
	ctx = domain.WithConfinement(ctx, domain.Confinement{
		Confiner: confiner,
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})

	res, err := NewConsoleOpen(t.TempDir(), nil).Execute(ctx, consoleOpenCall("c1", "sh", 100))

	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if res.IsError {
		t.Fatalf("open produced an error result: %q", res.Content)
	}
	if confiner.confineCount() != 1 {
		t.Errorf("Confine called %d times, want 1", confiner.confineCount())
	}
}

// TestConsoleOpen_ConfinedConsoleCarriesTheSeededScratchEnv pins that a Console gets what the
// subprocess funnel gives every other confined run: the Prepare hook the tool builds seeds the
// child's environment with TMPDIR (and the rest of subprocess.ScratchEnv) beneath the box's
// ScratchDir, after Confine and on top of the tool's own scrubbed environment, and the dir exists
// by the time the hook returns. The hook is exercised on a command of the test's own — it is what
// the process layer calls with the assembled *exec.Cmd, so the seed measured here is the seed the
// pseudo-terminal starts with.
func TestConsoleOpen_ConfinedConsoleCarriesTheSeededScratchEnv(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	var captured console.OpenSpec
	h := defaultExecHost()
	h.openConsole = func(registry *console.Registry, spec console.OpenSpec) (*console.Console, error) {
		captured = spec
		return registry.Open(spec)
	}
	scratch := filepath.Join(t.TempDir(), "scratch")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, _ := consoleTestCtx(t)
	ctx = domain.WithConfinement(ctx, domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir(), ScratchDir: scratch},
	})

	res, err := newConsoleOpen(t.TempDir(), nil, h).Execute(ctx, consoleOpenCall("c1", "sh", 100))

	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if res.IsError {
		t.Fatalf("open produced an error result: %q", res.Content)
	}
	if !captured.Confined || captured.Prepare == nil {
		t.Fatalf("the opened Console is not confined (Confined=%v, Prepare nil=%v)", captured.Confined, captured.Prepare == nil)
	}
	cmd := exec.Command("sh")
	cmd.Env = captured.Env
	if err := captured.Prepare(cmd); err != nil {
		t.Fatalf("Prepare err = %v, want nil", err)
	}
	want := "TMPDIR=" + filepath.Join(scratch, "tmp")
	if !slices.Contains(cmd.Env, want) {
		t.Errorf("the confined Console's environment lacks %q:\n%q", want, cmd.Env)
	}
	if !slices.Contains(cmd.Env, consoleTermVar) {
		t.Errorf("the seed dropped the tool's own environment; %q is missing", consoleTermVar)
	}
	if info, err := os.Stat(filepath.Join(scratch, "tmp")); err != nil || !info.IsDir() {
		t.Errorf("scratch/tmp was not created by the hook: %v", err)
	}
}

// TestConsoleOpen_RefusesPastTheCapAndNamesTheOpenConsoles pins the fixed cap of four (ADR 0059
// §6). The refusal names the ids, because a model that has lost track of its consoles needs to be
// told which one to close, not merely that it may not have another.
func TestConsoleOpen_RefusesPastTheCapAndNamesTheOpenConsoles(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	ctx, _ := consoleTestCtx(t)
	tool := NewConsoleOpen(t.TempDir(), nil)

	for open := 1; open <= console.MaxOpen; open++ {
		res, err := tool.Execute(ctx, consoleOpenCall(fmt.Sprintf("c%d", open), "sh", 10))
		if err != nil || res.IsError {
			t.Fatalf("open %d = %q (err=%v), want a live console", open, res.Content, err)
		}
	}

	res, err := tool.Execute(ctx, consoleOpenCall("c5", "sh", 10))

	if err != nil {
		t.Fatalf("Execute err = %v, want nil (the cap is a result)", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "1, 2, 3, 4") {
		t.Errorf("result = %q (isError=%v), want the cap refusal naming the open ids", res.Content, res.IsError)
	}
}

func TestConsoleOpen_EmptyCommandIsAnErrorResult(t *testing.T) {
	t.Parallel()
	ctx, _ := consoleTestCtx(t)
	call := domain.ToolCall{ID: "c1", Tool: "console_open", Arguments: []byte(`{"command":"   "}`)}

	res, err := NewConsoleOpen(t.TempDir(), nil).Execute(ctx, call)

	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "command is required") {
		t.Errorf("result = %q, want the missing-command refusal", res.Content)
	}
}

// TestConsoleOpen_CancelDuringTheWaitStillNamesTheConsole pins console_open's cancel settlement
// (ADR 0088): the Console is started, which is finished work, so a cancel during the wait window
// returns promptly with a nil error and a result naming the console and the cut-short wait.
func TestConsoleOpen_CancelDuringTheWaitStillNamesTheConsole(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()
	base, _ := consoleTestCtx(t)
	const cancelDelay = 50 * time.Millisecond
	ctx := cancelAfter(t, base, cancelDelay)

	started := time.Now()
	res, err := NewConsoleOpen(t.TempDir(), nil).Execute(ctx, consoleOpenCall("c1", "sleep 30", 10000))
	elapsed := time.Since(started)

	if err != nil {
		t.Fatalf("Execute err = %v, want nil: the started console is finished work", err)
	}
	if elapsed >= cancelDelay+consoleCancelBudget {
		t.Errorf("Execute returned after %v, want under %v of the cancel", elapsed, consoleCancelBudget)
	}
	if first, _, _ := strings.Cut(res.Content, "\n"); first != "console 1 opened: sleep 30" {
		t.Errorf("first line = %q, want %q", first, "console 1 opened: sleep 30")
	}
	if !strings.HasSuffix(res.Content, consoleCutShortNote) {
		t.Errorf("result = %q, want it to end with %q", res.Content, consoleCutShortNote)
	}
}
