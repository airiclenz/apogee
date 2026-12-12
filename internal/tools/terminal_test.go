package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/gitlogin"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/subprocess"
	"github.com/airiclenz/apogee/internal/testtime"
)

// fakeConfiner is a caps-injected Confiner for the execution-tool tests. It records each
// Confine call; when unavailable it returns ErrConfinementUnavailable so the demote path is
// exercisable. Its no-op Confine leaves cmd as the real subprocess so a confined run still
// executes /bin/sh in these hermetic tests (the dev host has no landlock, contract §6).
type fakeConfiner struct {
	caps        domain.ConfinementCaps
	unavailable bool

	mu       sync.Mutex
	confined int
}

func (c *fakeConfiner) Capabilities() domain.ConfinementCaps { return c.caps }

func (c *fakeConfiner) Confine(_ context.Context, _ domain.ConfinementBox, _ *exec.Cmd) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.unavailable {
		return fmt.Errorf("%w: fake", domain.ErrConfinementUnavailable)
	}
	c.confined++
	return nil
}

func (c *fakeConfiner) confineCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.confined
}

func terminalCall(id, command string) domain.ToolCall {
	return domain.ToolCall{ID: id, Tool: "terminal", Arguments: []byte(fmt.Sprintf(`{"command":%q}`, command))}
}

func TestTerminal_Markers(t *testing.T) {
	t.Parallel()
	term := NewTerminal(t.TempDir(), nil)
	if term.Name() != "terminal" {
		t.Errorf("Name() = %q, want terminal", term.Name())
	}
	if term.ReadOnly() {
		t.Error("terminal must be write-capable (ReadOnly()==false)")
	}
	if !domain.IsSubprocessTool(term) {
		t.Error("terminal must be a SubprocessTool")
	}
	if IsWorkspaceScopedWriter(term) {
		t.Error("terminal must NOT carry the workspaceScopedWriter marker (it is OS-confined, not path-bounded)")
	}
}

func TestTerminal_RunsAndCapturesOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command; covered on unix")
	}
	t.Parallel()
	term := NewTerminal(t.TempDir(), nil)
	res, err := term.Execute(context.Background(), terminalCall("c1", "echo hello"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if res.IsError {
		t.Errorf("clean command produced an error result: %q", res.Content)
	}
	if !strings.Contains(res.Content, "hello") {
		t.Errorf("output = %q, want it to contain %q", res.Content, "hello")
	}
}

// TestTerminal_DropsApogeeCredentialsFromTheChildEnvironment pins the one subtraction the shell
// tool makes from the operator's environment: apogee's own key, which a model-chosen command
// line has no use for and could send anywhere. Everything else — PATH, HOME, the operator's own
// variables — is still inherited, because a stripped environment would break the developer
// tooling the tool exists to run.
func TestTerminal_DropsApogeeCredentialsFromTheChildEnvironment(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command; covered on unix")
	}
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_API_KEY", "sk-secret-value")
	t.Setenv("APOGEE_ENDPOINT", "http://192.0.2.1:1111")

	term := NewTerminal(t.TempDir(), nil)
	res, err := term.Execute(context.Background(), terminalCall("c1", `echo "key=[$APOGEE_API_KEY] endpoint=[$APOGEE_ENDPOINT] path=[${PATH:+set}]"`))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if strings.Contains(res.Content, "sk-secret-value") {
		t.Errorf("the api key reached the shell: %q", res.Content)
	}
	if !strings.Contains(res.Content, "key=[]") {
		t.Errorf("output = %q, want APOGEE_API_KEY empty in the child", res.Content)
	}
	if !strings.Contains(res.Content, "endpoint=[http://192.0.2.1:1111]") {
		t.Errorf("output = %q, want the non-secret variables still inherited", res.Content)
	}
	if !strings.Contains(res.Content, "path=[set]") {
		t.Errorf("output = %q, want PATH still inherited", res.Content)
	}
}

// TestTerminal_DropsTheConfiguredSecretNamesFromTheChildEnvironment pins the caller-named half of
// the same subtraction: a variable the host named — the `api-key-env:` credential an operator
// exported into the shell apogee was started from (ADR 0047) — is dropped from the command line's
// environment too, while the operator's other variables still travel. Asserted on the captured
// spec, so it holds on every platform.
func TestTerminal_DropsTheConfiguredSecretNamesFromTheChildEnvironment(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_PROVIDER_KEY", "sk-configured-value")
	t.Setenv("APOGEE_TEST_ENDPOINT", "http://192.0.2.1:1111")

	h, captured := capturedRunHost(t)
	term := newTerminal(t.TempDir(), domain.NewSecretEnv([]string{"apogee_test_provider_key"}), h)
	if _, err := term.Execute(context.Background(), terminalCall("c1", "echo hi")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if value, ok := envValue(captured.Env, "APOGEE_TEST_PROVIDER_KEY"); ok {
		t.Errorf("APOGEE_TEST_PROVIDER_KEY = %q reached the shell environment, want the configured name dropped", value)
	}
	if value, _ := envValue(captured.Env, "APOGEE_TEST_ENDPOINT"); value != "http://192.0.2.1:1111" {
		t.Errorf("APOGEE_TEST_ENDPOINT = %q, want it inherited (only the NAMED variables are dropped)", value)
	}
}

// TestTerminal_RuleAnsweredLineDropsEnvVectors pins the scrub a line an Allow rule answered runs
// under: CDPATH, BASH_ENV, ENV and an exported bash function are absent from the child environment
// when the call's context carries domain.WithRuleAnswered, and all four are inherited when it does
// not — a human-approved line keeps the operator's full environment. Asserted on the captured
// spec, never on a shell's `env` output, because dash drops BASH_FUNC_* from its own children.
func TestTerminal_RuleAnsweredLineDropsEnvVectors(t *testing.T) {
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
		name        string
		ctx         context.Context
		wantPresent bool
	}{
		{name: "rule answered", ctx: domain.WithRuleAnswered(context.Background()), wantPresent: false},
		{name: "human approved", ctx: context.Background(), wantPresent: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, captured := capturedRunHost(t)

			if _, err := newTerminal(t.TempDir(), nil, h).Execute(tc.ctx, terminalCall("c1", "cd sub")); err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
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
		})
	}
}

// TestTerminal_ScopesTheWorkspaceOffTheChildPATH pins the second subtraction the shell tool makes
// from the operator's environment (the first is apogee's credentials): a PATH entry that resolves
// inside the workspace is dropped, so a `git` or a `curl` the model planted in the box cannot be
// what the command line — or anything it spawns — resolves. Everything else is still inherited.
func TestTerminal_ScopesTheWorkspaceOffTheChildPATH(t *testing.T) {
	// Not parallel: t.Setenv.
	root := t.TempDir()
	path, inside, outside := workspacePATH(t, root)
	// The tool RESOLVES its shell on this PATH before it builds the spec (execHost.shellArgv), so
	// the fixture carries the host's own shell directory: the assertions below are about which
	// entries survive the scrub, not about a host with no `sh`.
	shell, err := exec.LookPath(defaultExecHost().shell.Shell())
	if err != nil {
		t.Skipf("no platform shell on this host: %v", err)
	}
	t.Setenv("PATH", path+string(os.PathListSeparator)+filepath.Dir(shell))
	t.Setenv("APOGEE_TERMINAL_ENV_PROBE", "kept")

	h, captured := capturedRunHost(t)
	if _, err := newTerminal(root, nil, h).Execute(context.Background(), terminalCall("c1", "echo hi")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	entries := envPathEntries(t, captured.Env)
	if slices.Contains(entries, inside) {
		t.Errorf("PATH = %q still names the in-workspace entry %q", entries, inside)
	}
	if !slices.Contains(entries, outside) {
		t.Errorf("PATH = %q dropped the out-of-workspace entry %q; only the workspace is scoped off", entries, outside)
	}
	if slices.Contains(entries, filepath.Join("relative", "bin")) {
		t.Errorf("PATH = %q kept a non-absolute entry, which names a directory inside the child's own cwd", entries)
	}
	if value, _ := envValue(captured.Env, "APOGEE_TERMINAL_ENV_PROBE"); value != "kept" {
		t.Errorf("APOGEE_TERMINAL_ENV_PROBE = %q, want it inherited (only PATH is rewritten)", value)
	}
}

func TestTerminal_NonZeroExitIsErrorResult(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command; covered on unix")
	}
	t.Parallel()
	term := NewTerminal(t.TempDir(), nil)
	res, err := term.Execute(context.Background(), terminalCall("c1", "exit 3"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil (a non-zero exit is a result, not a Go error)", err)
	}
	if !res.IsError {
		t.Error("a non-zero exit must be an IsError result")
	}
	if !strings.Contains(res.Content, "exit code 3") {
		t.Errorf("result = %q, want it to report exit code 3", res.Content)
	}
}

func TestTerminal_EmptyAndUnparseableCommand(t *testing.T) {
	t.Parallel()
	term := NewTerminal(t.TempDir(), nil)

	res, err := term.Execute(context.Background(), terminalCall("c1", "   "))
	if err != nil {
		t.Fatalf("Execute err = %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "command is required") {
		t.Errorf("empty command: got %q, want a 'command is required' error result", res.Content)
	}

	// An unbalanced quote is not POSIX-parseable; shlex rejects it before the shell runs.
	// cmd.exe has no such grammar, so on Windows the same line reaches the shell instead
	// (the pre-flight matches the target shell — preflightCommandLine).
	res, err = term.Execute(context.Background(), terminalCall("c2", `echo "unterminated`))
	if err != nil {
		t.Fatalf("Execute err = %v", err)
	}
	if hostShellIsPOSIX() {
		if !res.IsError || !strings.Contains(res.Content, "could not parse") {
			t.Errorf("unparseable command: got %q, want a parse-error result", res.Content)
		}
	} else if strings.Contains(res.Content, "could not parse") {
		t.Errorf("cmd.exe line: got %q, want no POSIX pre-flight rejection", res.Content)
	}
}

// hostShellIsPOSIX reports whether this host's shell takes a real argv (sh -c) rather than a
// verbatim command line (cmd.exe) — the same convention Execute derives its pre-flight from.
func hostShellIsPOSIX() bool { return defaultExecHost().shell.CommandLine("probe") == "" }

// TestTerminal_PreflightMatchesTheTargetShell is the table proof that the pre-flight is a
// POSIX-sh gate and not a universal one: every row is a line cmd.exe reads without
// complaint, and the POSIX splitter's verdict on it must not decide a cmd run.
func TestTerminal_PreflightMatchesTheTargetShell(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		command   string
		posixFail bool
	}{
		{name: "apostrophe in a word", command: `echo don't panic`, posixFail: true},
		{name: "quoted path with a trailing backslash", command: `dir "C:\Program Files\"`, posixFail: true},
		{name: "unbalanced double quote", command: `echo "unterminated`, posixFail: true},
		{name: "ordinary line", command: `echo hello`, posixFail: false},
		{name: "balanced quotes", command: `git commit -m "a message"`, posixFail: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := preflightCommandLine(tc.command, false); err != nil {
				t.Errorf("preflightCommandLine(%q, posix=false) = %v, want nil (cmd.exe is not pre-parsed)", tc.command, err)
			}
			err := preflightCommandLine(tc.command, true)
			if tc.posixFail && err == nil {
				t.Errorf("preflightCommandLine(%q, posix=true) = nil, want the POSIX splitter's error", tc.command)
			}
			if !tc.posixFail && err != nil {
				t.Errorf("preflightCommandLine(%q, posix=true) = %v, want nil", tc.command, err)
			}
		})
	}
}

// TestTerminal_PreflightSkipsHeredocBodies pins the POSIX verdict on heredoc lines: a body is
// payload, so an unpaired quote inside one never fails the split, while an unterminated quote
// in the command words around a body still does. cmd.exe is never pre-parsed, body or not.
// Every row is an interpreted string: a raw literal's `\n` is two bytes and opens no body.
func TestTerminal_PreflightSkipsHeredocBodies(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		command   string
		posixFail bool
	}{
		{
			name:      "quoted delimiter, apostrophe in the body",
			command:   "capcom know add --id x --title y --body-file - <<'EOF2'\ncapcom's store is git-native.\nEOF2",
			posixFail: false,
		},
		{name: "bare delimiter, double quote in the body", command: "cat <<EOF\nshe said \"hi\nEOF", posixFail: false},
		{name: "tab-stripped delimiter, apostrophe in the body", command: "cat <<-EOF\n\tit's indented\n\tEOF", posixFail: false},
		{name: "unterminated quote holding the operator", command: "echo \"unterminated <<EOF\nx\nEOF", posixFail: true},
		{name: "apostrophe in the words after the operator", command: "cat <<EOF don't\nbody\nEOF", posixFail: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := preflightCommandLine(tc.command, false); err != nil {
				t.Errorf("preflightCommandLine(%q, posix=false) = %v, want nil (cmd.exe is not pre-parsed)", tc.command, err)
			}
			err := preflightCommandLine(tc.command, true)
			if tc.posixFail && err == nil {
				t.Errorf("preflightCommandLine(%q, posix=true) = nil, want the POSIX splitter's error", tc.command)
			}
			if !tc.posixFail && err != nil {
				t.Errorf("preflightCommandLine(%q, posix=true) = %v, want nil", tc.command, err)
			}
		})
	}
}

// TestTerminal_HeredocBodyWithApostropheReachesTheShell drives Execute with the line the
// pre-flight used to refuse: the body's apostrophe must reach the shell, and the shell must
// print it.
func TestTerminal_HeredocBodyWithApostropheReachesTheShell(t *testing.T) {
	t.Parallel()
	if !hostShellIsPOSIX() {
		t.Skip("heredoc lines are POSIX sh; cmd.exe is never pre-parsed")
	}

	const body = "capcom's store is git-native."
	res, err := executeTerminalLine(t, defaultExecHost(), "cat <<'EOF'\n"+body+"\nEOF")
	if err != nil {
		t.Fatalf("Execute err = %v", err)
	}
	if strings.Contains(res.Content, "could not parse") {
		t.Fatalf("Execute = %q, want no pre-flight parse error for an apostrophe in a heredoc body", res.Content)
	}
	if res.IsError || !strings.Contains(res.Content, body) {
		t.Errorf("Execute = %q (IsError %v), want the body %q printed by the shell", res.Content, res.IsError, body)
	}
}

// rawCmdlineHost is platform.Current() with one difference: CommandLine always reports a
// raw command line — the convention that marks a shell the line is delivered to verbatim
// (cmd.exe). It is the injected-Windows-rules seam for the pre-flight, and only for it: the
// argv still comes from the real host, so the command runs in whatever shell the test host
// has, and on POSIX the raw line is never used (setRawCommandLine is a no-op there).
type rawCmdlineHost struct{ platform.Host }

func (h rawCmdlineHost) CommandLine(line string) string {
	if raw := h.Host.CommandLine(line); raw != "" {
		return raw
	}
	return "cmd /c " + line
}

// TestTerminal_CmdLinesAreNotGatedByThePOSIXSplitter drives Execute with the Windows
// raw-command-line convention in force and asserts the two lines the POSIX splitter rejects
// get past the gate and reach spec construction — whatever the shell then makes of them. The
// Windows rules ride in on the tool's own execHost, so nothing package-wide is swapped and the
// test runs in parallel; the real shell runs the lines.
func TestTerminal_CmdLinesAreNotGatedByThePOSIXSplitter(t *testing.T) {
	t.Parallel()
	h := defaultExecHost()
	h.shell = rawCmdlineHost{Host: h.shell}

	for _, command := range []string{`echo don't panic`, `dir "C:\Program Files\"`} {
		res, err := executeTerminalLine(t, h, command)
		if err != nil {
			t.Fatalf("Execute(%q) err = %v, want nil", command, err)
		}
		if strings.Contains(res.Content, "could not parse command line") {
			t.Errorf("Execute(%q) = %q, want no POSIX pre-flight rejection under Windows rules", command, res.Content)
		}
	}
}

// executeTerminalLine runs one command line through a fresh terminal tool rooted at a temp dir
// and launching through h.
func executeTerminalLine(t *testing.T, h execHost, command string) (domain.ToolResult, error) {
	t.Helper()
	return newTerminal(t.TempDir(), nil, h).Execute(context.Background(), terminalCall("c1", command))
}

// TestTerminal_WorkdirEscapeRejected pins the confined half of ADR 0114's workdir rule: a call
// carrying a Confinement handle whose workdir escapes the root is refused as an error result that
// opens with the ErrPathEscape sentence, and nothing is spawned.
func TestTerminal_WorkdirEscapeRejected(t *testing.T) {
	t.Parallel()
	ran := 0
	h := defaultExecHost()
	h.run = func(context.Context, subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
		ran++
		return subprocess.SubprocessResult{}, nil
	}
	term := newTerminal(t.TempDir(), nil, h)
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})
	call := domain.ToolCall{ID: "c1", Tool: "terminal", Arguments: []byte(`{"command":"pwd","workdir":"../../etc"}`)}
	res, err := term.Execute(ctx, call)
	if err != nil {
		t.Fatalf("Execute err = %v", err)
	}
	if !res.IsError || !strings.HasPrefix(res.Content, security.ErrPathEscape.Error()) {
		t.Errorf("result = %q (isError=%v), want a confined workdir escaping the root refused with the ErrPathEscape sentence", res.Content, res.IsError)
	}
	if ran != 0 {
		t.Errorf("spawned %d times, want nothing spawned", ran)
	}
}

func TestTerminal_RunsUnderConfine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command; covered on unix")
	}
	t.Parallel()
	term := NewTerminal(t.TempDir(), nil)
	conf := &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}}
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: conf,
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})

	res, err := term.Execute(ctx, terminalCall("c1", "echo confined"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if conf.confineCount() != 1 {
		t.Errorf("Confine called %d times, want 1 (the tool must confine the cmd it builds)", conf.confineCount())
	}
	if res.IsError || !strings.Contains(res.Content, "confined") {
		t.Errorf("confined run result = %q (err=%v)", res.Content, res.IsError)
	}
}

func TestTerminal_ConfinementUnavailablePropagates(t *testing.T) {
	t.Parallel()
	term := NewTerminal(t.TempDir(), nil)
	conf := &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}, unavailable: true}
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: conf,
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})

	_, err := term.Execute(ctx, terminalCall("c1", "echo should-not-run"))
	if !errors.Is(err, domain.ErrConfinementUnavailable) {
		t.Fatalf("Execute err = %v, want ErrConfinementUnavailable (the tool must NOT run unconfined)", err)
	}
}

func TestTerminal_TimeoutKillsCleanly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell + sleep; covered on unix")
	}
	t.Parallel()
	term := NewTerminal(t.TempDir(), nil)
	start := time.Now()
	call := domain.ToolCall{ID: "c1", Tool: "terminal", Arguments: []byte(`{"command":"sleep 30","timeout_seconds":1}`)}
	res, err := term.Execute(context.Background(), call)
	if err != nil {
		t.Fatalf("Execute err = %v, want nil (a timeout is a result, not a Go error)", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("timed-out command took %v; the process group was not killed promptly", elapsed)
	}
	if !res.IsError || !strings.Contains(res.Content, "timed out") {
		t.Errorf("timeout result = %q, want it to report a timeout", res.Content)
	}
}

// TestTerminal_CancelKillsChildProcessGroup proves the §2.4 teardown: a ctx-cancelled
// command kills its whole process group, so a grandchild process (here a backgrounded sleep
// that writes its PID to a file) is reaped and not orphaned. It writes the child's own group
// leader PID and asserts the group is gone after cancel.
func TestTerminal_CancelKillsChildProcessGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process groups; covered on unix")
	}
	t.Parallel()
	root := t.TempDir()
	pidFile := filepath.Join(root, "child.pid")
	term := NewTerminal(root, nil)

	// The shell backgrounds a long sleep, records ITS pid, then waits — so a naive
	// leader-only kill would orphan the sleep. The process-group kill must reap it.
	script := fmt.Sprintf(`sleep 30 & echo $! > %s; wait`, strconv.Quote(pidFile))
	call := domain.ToolCall{ID: "c1", Tool: "terminal",
		Arguments: []byte(fmt.Sprintf(`{"command":%q}`, script))}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = term.Execute(ctx, call)
	}()

	// Wait for the child sleep's PID to be recorded, then cancel.
	childPID := waitForPIDFile(t, pidFile)
	cancel()
	<-done

	// Give the kernel a moment to reap, then assert the backgrounded sleep is gone.
	if pidAlive(childPID, 2*time.Second) {
		t.Errorf("backgrounded child PID %d survived ctx cancel; the process group was not killed", childPID)
	}
}

func waitForPIDFile(t *testing.T, path string) int {
	t.Helper()
	// Generous: the Windows tree test starts a PowerShell, whose cold start dwarfs a POSIX
	// shell's. The wait ends as soon as the file appears, so the ceiling costs nothing.
	var pid int
	testtime.Eventually(t, testtime.Budget(20*time.Second), func() bool {
		b, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		got, perr := strconv.Atoi(strings.TrimSpace(string(b)))
		if perr != nil || got <= 0 {
			return false
		}
		pid = got
		return true
	}, fmt.Sprintf("child PID file %s to hold a PID", path))
	return pid
}

// pidAlive reports whether pid is still alive within the given window, polling so a
// slightly-late reap does not flake the test. within is a budget its callers write unscaled, so it
// is scaled here, once, by testtime.Budget.
func pidAlive(pid int, within time.Duration) bool {
	expired := testtime.Expiry(testtime.Budget(within))
	for !expired() {
		// Signal 0 probes existence without delivering a signal; ESRCH ⇒ gone.
		if err := syscallKill0(pid); err != nil {
			return false
		}
		time.Sleep(testtime.Fixed(20 * time.Millisecond))
	}
	return syscallKill0(pid) == nil
}

// TestTerminal_FailFastAbortsTheScriptAtTheFirstFailure pins the incident shape (minus
// confinement): a multi-line script whose first command fails must abort before any
// unguarded later line runs — under `set -e` the write after `false` never happens.
func TestTerminal_FailFastAbortsTheScriptAtTheFirstFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fail-fast preamble; cmd.exe has no set -e analogue")
	}
	t.Parallel()
	root := t.TempDir()
	term := NewTerminal(root, nil)
	res, err := term.Execute(context.Background(), terminalCall("c1", "false\necho reached > blocked.txt"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "exit code") {
		t.Errorf("result = %q (IsError=%v), want a non-zero-exit error result", res.Content, res.IsError)
	}
	if _, statErr := os.Stat(filepath.Join(root, "blocked.txt")); !os.IsNotExist(statErr) {
		t.Errorf("blocked.txt exists (stat err = %v); the script ran past its first failure", statErr)
	}
}

// TestTerminal_PipefailFailsAPipelineWhereSupported asserts the self-detecting half of
// the preamble: where the host sh accepts pipefail, a failing left side of a pipe fails
// the whole call. The preamble always NAMES pipefail now, so it can no longer say whether
// this host honours it — the test asks the host shell itself and skips when it does not
// (test code may spawn; production no longer does).
func TestTerminal_PipefailFailsAPipelineWhereSupported(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fail-fast preamble; cmd.exe has no set -e analogue")
	}
	if exec.Command("sh", "-c", "set -o pipefail").Run() != nil {
		t.Skip("host sh does not accept `set -o pipefail`; the preamble's subshell skips it")
	}
	t.Parallel()
	term := NewTerminal(t.TempDir(), nil)
	res, err := term.Execute(context.Background(), terminalCall("c1", "false | cat"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "exit code") {
		t.Errorf("result = %q (IsError=%v), want pipefail to surface the pipeline failure", res.Content, res.IsError)
	}
}

// TestTerminal_PreambleLeavesSuccessOutputUntouched pins that the preamble is silent: a
// clean command still exits 0 with exactly its own output, nothing prepended.
func TestTerminal_PreambleLeavesSuccessOutputUntouched(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command; covered on unix")
	}
	t.Parallel()
	root := tempRoot(t)
	term := NewTerminal(root, nil)
	res, err := term.Execute(context.Background(), terminalCall("c1", "echo hello"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if want := "cwd: " + root + "\nhello\n"; res.IsError || res.Content != want {
		t.Errorf("result = %q (IsError=%v), want exactly %q with exit 0", res.Content, res.IsError, want)
	}
}

// TestTerminal_ResultOpensWithTheWorkingDirectory pins the `cwd:` line (2026-09-15): the first
// line of every result names the directory the command ran in — the workspace root by default,
// the `workdir` the call named otherwise — and domain.StripCwdLine takes exactly that line off again
// for the host-side surfaces that already name the command.
func TestTerminal_ResultOpensWithTheWorkingDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command; covered on unix")
	}
	t.Parallel()
	root := tempRoot(t)
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	term := NewTerminal(root, nil)

	res, err := term.Execute(context.Background(), callWith(t, "c1", map[string]any{"command": "pwd", "workdir": "sub"}))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	first, rest, _ := strings.Cut(res.Content, "\n")
	if want := "cwd: " + filepath.Join(root, "sub"); first != want {
		t.Errorf("first line = %q, want %q", first, want)
	}
	if got := domain.StripCwdLine(res.Content); got != rest {
		t.Errorf("StripCwdLine = %q, want the output after the cwd line %q", got, rest)
	}
	if !strings.Contains(rest, "sub") {
		t.Errorf("output = %q, want pwd's answer under sub", rest)
	}

	// A failed run opens with the line too, and the strip leaves the exit-code marker in place.
	res, err = term.Execute(context.Background(), terminalCall("c2", "false"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !res.IsError || !strings.HasPrefix(res.Content, "cwd: "+root+"\n") {
		t.Errorf("failed result = %q (IsError=%v), want it to open with the cwd line", res.Content, res.IsError)
	}
	if got := domain.StripCwdLine(res.Content); !strings.HasSuffix(got, "[exit code 1"+failFastExitNote+"]") {
		t.Errorf("stripped failure = %q, want the exit-code marker kept", got)
	}
}

// TestTerminal_EscalationWorkdirMatchesExecute pins that the Escalation trust guard's read of the
// workdir (ResolveWorkdir, unconfined) lands where Execute runs the line with no Confinement
// handle on its ctx: for the root itself, a relative and an absolute directory inside it and a
// sibling `../sib` outside it (ADR 0114) the resolved path is Execute's `cwd:` line, and a tool
// with no root refuses rather than resolving to "".
func TestTerminal_EscalationWorkdirMatchesExecute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command; covered on unix")
	}
	t.Parallel()
	base := tempRoot(t)
	root := filepath.Join(base, "ws")
	sub := filepath.Join(root, "sub")
	for _, dir := range []string{sub, filepath.Join(base, "sib")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("setup: %v", err)
		}
	}
	term := NewTerminal(root, nil)

	for _, workdir := range []string{"", "sub", sub, "../sib"} {
		got, err := term.ResolveWorkdir(workdir, false)
		if err != nil {
			t.Fatalf("ResolveWorkdir(%q, false) err = %v", workdir, err)
		}
		res, err := term.Execute(context.Background(), callWith(t, "c1", map[string]any{"command": "true", "workdir": workdir}))
		if err != nil {
			t.Fatalf("Execute(%q) err = %v", workdir, err)
		}
		first, _, _ := strings.Cut(res.Content, "\n")
		if want := "cwd: " + got; first != want {
			t.Errorf("workdir %q: Execute opens with %q, ResolveWorkdir resolved %q", workdir, first, got)
		}
	}

	if _, err := NewTerminal("", nil).ResolveWorkdir("", false); err == nil || !strings.Contains(err.Error(), "no workspace root is set") {
		t.Errorf("rootless ResolveWorkdir err = %v, want the no-root refusal", err)
	}
}

// TestTerminal_EscalationGitEnvStatesTheRunsGitRepositoryVariables pins what the Escalation trust
// guard's read inherits: the GIT_DIR, GIT_WORK_TREE and GIT_COMMON_DIR entries of the environment
// Execute hands the run, verbatim — a mixed-case `Git_Dir` is kept like `GIT_DIR`, as Windows
// reads it — and nothing else, not even another GIT_ variable.
func TestTerminal_EscalationGitEnvStatesTheRunsGitRepositoryVariables(t *testing.T) {
	// No t.Parallel: t.Setenv changes the process environment.
	if runtime.GOOS == "windows" {
		t.Skip("POSIX environment names; Windows folds the mixed-case name into GIT_DIR")
	}
	t.Setenv("Git_Dir", "/elsewhere/.git")
	t.Setenv("GIT_WORK_TREE", "tree")
	t.Setenv("GIT_COMMON_DIR", "/common")
	t.Setenv("GIT_AUTHOR_NAME", "someone")

	got := NewTerminal(tempRoot(t), nil).EscalationGitEnv()

	want := map[string]bool{"Git_Dir=/elsewhere/.git": true, "GIT_WORK_TREE=tree": true, "GIT_COMMON_DIR=/common": true}
	for _, entry := range got {
		if !want[entry] {
			if strings.HasPrefix(entry, "GIT_DIR=") {
				continue // the outer environment's own GIT_DIR, which the test's Git_Dir does not replace
			}
			t.Errorf("EscalationGitEnv() carries %q, want only the git repository variables", entry)
		}
		delete(want, entry)
	}
	for entry := range want {
		t.Errorf("EscalationGitEnv() = %q, missing %q", got, entry)
	}
}

// TestSubprocessToolResultShellHint pins the bash-ism hint (2026-09-15): a failed run whose
// output carries one of sh's tell-tale complaints about a bash-only construct gains the hint on
// its own line above the exit-code marker; a clean run, and a failure in other words, do not.
func TestSubprocessToolResultShellHint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		res      subprocess.SubprocessResult
		wantHint bool
	}{
		{"bad substitution", subprocess.SubprocessResult{ExitCode: 2, CombinedOutput: "sh: 1: Bad substitution\n"}, true},
		{"process substitution", subprocess.SubprocessResult{ExitCode: 2, CombinedOutput: "sh: 1: Syntax error: \"(\" unexpected\n"}, true},
		{"shopt", subprocess.SubprocessResult{ExitCode: 127, CombinedOutput: "sh: 1: shopt: not found\n"}, true},
		{"other failure", subprocess.SubprocessResult{ExitCode: 1, CombinedOutput: "no such file\n"}, false},
		{"clean run that printed the words", subprocess.SubprocessResult{ExitCode: 0, CombinedOutput: "Bad substitution\n"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			content := subprocessToolResult("c1", tc.res, "", false, false).Content
			if got := strings.Contains(content, shellHintLine); got != tc.wantHint {
				t.Errorf("hint present = %v, want %v: %q", got, tc.wantHint, content)
			}
			if tc.wantHint && !strings.Contains(content, shellHintLine+"\n[exit code") {
				t.Errorf("hint must sit on its own line above the marker: %q", content)
			}
		})
	}
}

// TestTerminal_PrependsFailFastPreambleToThePOSIXLine pins where the preamble lands: the
// spec's argv carries the composed preamble ahead of the model's own line, verbatim.
func TestTerminal_PrependsFailFastPreambleToThePOSIXLine(t *testing.T) {
	t.Parallel()
	if !hostShellIsPOSIX() {
		t.Skip("POSIX shell path; the cmd.exe path is pinned by TestTerminal_NoPreambleOnRawCmdLines")
	}
	h, captured := capturedRunHost(t)
	if _, err := newTerminal(t.TempDir(), nil, h).Execute(context.Background(), terminalCall("c1", "echo hi")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	want := platform.FailFastPreamble() + "echo hi"
	if got := captured.Argv[len(captured.Argv)-1]; got != want {
		t.Errorf("shell line = %q, want %q (preamble + the model's line)", got, want)
	}
}

// TestTerminal_NoPreambleOnRawCmdLines drives Execute under the Windows raw-command-line
// convention and asserts the line reaches spec construction verbatim: cmd.exe has no
// `set -e` analogue, so the fail-fast preamble is POSIX-only by design. The Windows rules and
// the recording runner both ride in on the tool's own execHost, so nothing package-wide is
// swapped.
func TestTerminal_NoPreambleOnRawCmdLines(t *testing.T) {
	t.Parallel()
	h, captured := capturedRunHost(t)
	h.shell = rawCmdlineHost{Host: h.shell}

	if _, err := newTerminal(t.TempDir(), nil, h).Execute(context.Background(), terminalCall("c1", "echo hi")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if got := captured.Argv[len(captured.Argv)-1]; got != "echo hi" {
		t.Errorf("shell line = %q, want the verbatim %q (no preamble on the cmd path)", got, "echo hi")
	}
	if strings.Contains(captured.Cmdline, "set -e") {
		t.Errorf("cmdline = %q, want no preamble on the verbatim cmd.exe line", captured.Cmdline)
	}
}

// TestTerminal_DecodesConsoleOutput pins that the terminal tool opts its run into the console
// codepage decode: what a command printed is shown to the model, so a Windows console program's
// OEM-codepage output must reach it as text. The codepage is left at zero — the host's own
// console codepage — so no platform is pinned to one.
func TestTerminal_DecodesConsoleOutput(t *testing.T) {
	t.Parallel()
	h, captured := capturedRunHost(t)

	if _, err := newTerminal(t.TempDir(), nil, h).Execute(context.Background(), terminalCall("c1", "echo hi")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !captured.DecodeConsoleOutput {
		t.Error("spec.DecodeConsoleOutput = false, want the terminal's output decoded from the console codepage")
	}
	if captured.ConsoleCodepage != 0 {
		t.Errorf("spec.ConsoleCodepage = %d, want 0 (the host's console codepage)", captured.ConsoleCodepage)
	}
}

// TestTerminal_ArmsMergedStdoutWatchOnlyForAChainedMergingLine pins which lines get the
// merged-stdout denial watch: a line that merges its own streams — `2>&1`, `>&2`, `&>`, `|&` —
// arms it only when a command separator (`&&`, `||`, `;`, a separating `&`, a newline) chains
// another command after the merge. A single command or pipeline with a merge, a line whose
// separator trails with nothing after it, and a line without a merge all keep the stderr-only
// watch: the `cat build.log 2>&1` row is the ADR 0056 D2 guard against killing a data line that
// ends in `permission denied`. The `cat build.log` row guards the preamble: the fail-fast
// preamble prepended to that POSIX line itself carries `>&2` (its bash ERR trap) and ends in a
// newline, so a check run over the prefixed script instead of the model's own line would arm
// the watch on every call and bring back the 2026-09-16 stdout false positive.
func TestTerminal_ArmsMergedStdoutWatchOnlyForAChainedMergingLine(t *testing.T) {
	t.Parallel()
	if hostShellIsPOSIX() && !strings.Contains(platform.FailFastPreamble(), ">&2") {
		t.Fatalf("fail-fast preamble %q no longer carries `>&2`; the no-merge rows below have lost the guard they pin",
			platform.FailFastPreamble())
	}

	tests := []struct {
		name    string
		command string
		want    bool
	}{
		{name: "plain line", command: "cat build.log", want: false},
		{name: "stderr to a file", command: "make 2> build.err", want: false},
		{name: "stderr to a file, chained", command: "make 2> build.err && echo done", want: false},
		{name: "merged single command", command: "cat log 2>&1", want: false},
		{name: "merged single command, chained", command: "cat log 2>&1; echo done", want: true},
		{name: "merged pipeline", command: "cat log 2>&1 | tail", want: false},
		{name: "stderr into stdout", command: "make 2>&1 | tail -n 20", want: false},
		{name: "stderr into stdout, chained", command: "make 2>&1 | tail -n 20 && make install", want: true},
		{name: "stdout into stderr", command: "echo oops >&2", want: false},
		{name: "stdout into stderr, chained", command: "echo oops >&2 || exit 1", want: true},
		{name: "both streams to a file", command: "make &> build.log", want: false},
		{name: "both streams to a file, chained", command: "make &> build.log & wait", want: true},
		{name: "both streams through a pipe", command: "make |& tee build.log", want: false},
		{name: "both streams through a pipe, chained", command: "make |& tee build.log\nmake install", want: true},
		{name: "semicolon chain", command: "a 2>&1; b", want: true},
		{name: "the audit's chain", command: "mkdir /x 2>&1 && cd /x", want: true},
		{name: "the audit's longer chain", command: "mkdir /outside 2>&1 && cd /outside && touch clobber", want: true},
		{name: "separator before the merge only", command: "cd sub && cat log 2>&1", want: false},
		{name: "trailing newline", command: "cat log 2>&1\n", want: false},
		{name: "trailing semicolon", command: "cat log 2>&1;", want: false},
		{name: "trailing background", command: "cat log 2>&1 &", want: false},
		{name: "trailing background and newline", command: "cat log 2>&1 & \n", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, captured := capturedRunHost(t)
			if _, err := newTerminal(t.TempDir(), nil, h).Execute(context.Background(), terminalCall("c1", tc.command)); err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}
			if captured.WatchMergedStdout != tc.want {
				t.Errorf("WatchMergedStdout = %v for %q, want %v", captured.WatchMergedStdout, tc.command, tc.want)
			}
		})
	}
}

// TestTerminal_MergedStreamDenialStopsTheScript drives the audit's shape end to end through
// the real subprocess funnel on a confined run: a line whose denial is merged into STDOUT, then
// an unguarded write after a pause standing in for the script's later lines. The denial is
// printed rather than provoked (the fake confiner fences nothing), in the exact form a denied
// mkdir prints it. The stdout watch must match it and kill the script before the write runs,
// and the stop must render the stopped-by-confinement label a stderr kill renders.
func TestTerminal_MergedStreamDenialStopsTheScript(t *testing.T) {
	if !hostShellIsPOSIX() {
		t.Skip("POSIX shell script; the arming decision it rides on is pinned platform-independently above")
	}
	t.Parallel()
	root := t.TempDir()
	term := NewTerminal(root, nil)
	script := `printf '%s\n' "mkdir: cannot create directory '/outside': Permission denied" 2>&1` + "\n" +
		"sleep 2\n" +
		"touch clobber\n"

	box := domain.ConfinementBox{WorkspaceRoot: root, WritablePaths: []string{t.TempDir()}}
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      box,
	})
	res, err := term.Execute(ctx, terminalCall("c1", script))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !res.IsError || !strings.Contains(res.Content, confinementDenialStopLabel(box)) {
		t.Errorf("merged-stream denial result = %q (IsError=%v), want the stopped-by-confinement label naming %v",
			res.Content, res.IsError, box)
	}
	if _, statErr := os.Stat(filepath.Join(root, "clobber")); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("stat clobber = %v, want not-exist: the stdout watch did not stop the script before its later write", statErr)
	}
}

// TestTerminal_DescriptionDisclosesFailFast pins the first half of the disclosure: the tool's
// own description tells the model the POSIX line runs fail-fast and how to guard a command whose
// non-zero exit is expected. Static, and scoped "On POSIX" so it stays true on a Windows host.
func TestTerminal_DescriptionDisclosesFailFast(t *testing.T) {
	t.Parallel()
	desc := NewTerminal(t.TempDir(), nil).Description()
	for _, want := range []string{"fail-fast", "set -e", "|| true", "POSIX sh (dash on Debian-family hosts", "use python_exec for anything bash-only"} {
		if !strings.Contains(desc, want) {
			t.Errorf("description does not name %q: %q", want, desc)
		}
	}
}

// TestSubprocessToolResultFailFastNote pins the second half as a pure table over
// subprocessToolResult: a failed run `set -e` stopped says so INSIDE its exit-code line, a run
// without the preamble keeps the plain line, a clean exit gets no line at all, and a timeout, a
// signalled exit or a run the kill-on-denial watch stopped keeps the plain line — none of those
// stopped at a failed command, and a denial kill carries the confinement label alone. Where the
// preamble's bash trap named the command as the output's last line, that line is rendered ABOVE
// the marker and taken out of the output; anywhere else it is output like any other.
func TestSubprocessToolResultFailFastNote(t *testing.T) {
	t.Parallel()
	box := domain.ConfinementBox{WorkspaceRoot: "/ws"}
	cases := []struct {
		name        string
		res         subprocess.SubprocessResult
		command     string
		wantLine    string
		wantNote    bool
		wantStopped string
		wantContent string
	}{
		{name: "fail-fast failure names the mode", res: subprocess.SubprocessResult{ExitCode: 1, FailFast: true},
			wantLine: "[exit code 1", wantNote: true},
		{name: "failure without the preamble keeps the plain line", res: subprocess.SubprocessResult{ExitCode: 1},
			wantLine: "[exit code 1]"},
		{name: "clean exit under the preamble has no exit-code line", res: subprocess.SubprocessResult{
			CombinedOutput: "hello\n", ExitCode: 0, FailFast: true}},
		{name: "a timeout is not a fail-fast stop", res: subprocess.SubprocessResult{
			ExitCode: -1, FailFast: true, TimedOut: true}, wantLine: "[exit code -1]"},
		{name: "a signalled exit is not a fail-fast stop", res: subprocess.SubprocessResult{
			ExitCode: -1, FailFast: true}, wantLine: "[exit code -1]"},
		{name: "a denial kill is not a fail-fast stop, whatever its code", res: subprocess.SubprocessResult{
			CombinedOutput: "mkdir: /etc/x: Operation not permitted\n", ExitCode: 1, FailFast: true,
			Confined: true, DenialStopped: true, Box: box}, wantLine: confinementDenialStopLabel(box) + "\n[exit code 1]"},
		{name: "the trap's last line names the stopped command above the marker", res: subprocess.SubprocessResult{
			CombinedOutput: "ls: cannot access 'x[1]'\n" + platform.FailFastStopPrefix + "ls x[1]\n",
			ExitCode:       2, FailFast: true},
			wantLine: "[exit code 2", wantNote: true, wantStopped: "ls x[1]",
			wantContent: "ls: cannot access 'x[1]'\n\nfail-fast: the line stopped at `ls x[1]`\n[exit code 2" + failFastExitNote + "]"},
		{name: "a trap line that is not last stays in the output", res: subprocess.SubprocessResult{
			CombinedOutput: platform.FailFastStopPrefix + "false\nstill writing\n", ExitCode: 1, FailFast: true},
			wantLine: "[exit code 1", wantNote: true,
			wantContent: platform.FailFastStopPrefix + "false\nstill writing\n\n[exit code 1" + failFastExitNote + "]"},
		{name: "a denial kill never names a stopped command", res: subprocess.SubprocessResult{
			CombinedOutput: platform.FailFastStopPrefix + "mkdir /etc/x\n", ExitCode: 1, FailFast: true,
			Confined: true, DenialStopped: true, Box: box},
			wantLine: confinementDenialStopLabel(box) + "\n[exit code 1]"},
		{name: "a cut-off status capture is named between the stopped command and the marker", res: subprocess.SubprocessResult{
			CombinedOutput: platform.FailFastStopPrefix + "false\n", ExitCode: 1, FailFast: true},
			command:  `false; echo "exit=$?"`,
			wantLine: "[exit code 1", wantNote: true, wantStopped: "false",
			wantContent: "\nfail-fast: the line stopped at `false`\n" + failFastStatusCaptureNote + "\n[exit code 1" + failFastExitNote + "]"},
		{name: "a status capture under a denial kill is not named", res: subprocess.SubprocessResult{
			ExitCode: 1, FailFast: true, Confined: true, DenialStopped: true, Box: box},
			command:  `mkdir /etc/x; echo $?`,
			wantLine: confinementDenialStopLabel(box) + "\n[exit code 1]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := subprocessToolResult("c1", tc.res, tc.command, false, false)

			if got := strings.Contains(res.Content, failFastExitNote); got != tc.wantNote {
				t.Errorf("fail-fast note present = %v, want %v (content = %q)", got, tc.wantNote, res.Content)
			}
			stopped := fmt.Sprintf(failFastStoppedLine, tc.wantStopped)
			if got := strings.Contains(res.Content, "fail-fast: the line stopped at `"); got != (tc.wantStopped != "") {
				t.Errorf("stopped-command line present = %v, want %v (content = %q)", got, tc.wantStopped != "", res.Content)
			} else if tc.wantStopped != "" && !strings.Contains(res.Content, stopped+"\n[exit code") &&
				!strings.Contains(res.Content, stopped+"\n"+failFastStatusCaptureNote+"\n[exit code") {
				t.Errorf("content = %q, want %q on its own line right above the marker (or the capture note)", res.Content, stopped)
			}
			wantCapture := strings.Contains(tc.wantContent, failFastStatusCaptureNote)
			if got := strings.Contains(res.Content, failFastStatusCaptureNote); got != wantCapture {
				t.Errorf("capture note present = %v, want %v (content = %q)", got, wantCapture, res.Content)
			}
			if tc.wantLine == "" {
				if strings.Contains(res.Content, "[exit code") {
					t.Errorf("content = %q, want no exit-code line", res.Content)
				}
			} else if !strings.Contains(res.Content, tc.wantLine) {
				t.Errorf("content = %q, want it to contain %q", res.Content, tc.wantLine)
			}
			if tc.wantContent != "" && res.Content != tc.wantContent {
				t.Errorf("content = %q, want exactly %q", res.Content, tc.wantContent)
			}
			if tc.res.TimedOut && !strings.Contains(res.Content, "command timed out") {
				t.Errorf("content = %q, want the timeout line", res.Content)
			}
		})
	}
}

// TestSubprocessToolResultNamesTheStoppedCommandPerShell drives the preamble through bash and
// dash DIRECTLY (the terminal always runs the platform `sh`, whichever that is on this host) and
// feeds what each shell printed into subprocessToolResult: under bash the note names the
// failing command on its own line above the marker, so the marker stays the last line and a
// `]` in the command never lands inside its brackets; under dash the generic note stands alone.
// Each row skips when its shell is not installed.
func TestSubprocessToolResultNamesTheStoppedCommandPerShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fail-fast preamble; cmd.exe has no set -e analogue")
	}
	t.Parallel()
	const command = "[ -f missing ]; echo after"
	for _, tc := range []struct {
		shell       string
		wantStopped bool
	}{{"bash", true}, {"dash", false}} {
		t.Run(tc.shell, func(t *testing.T) {
			t.Parallel()
			path, err := exec.LookPath(tc.shell)
			if err != nil {
				t.Skipf("%s not installed on this host", tc.shell)
			}
			out, runErr := exec.Command(path, "-c", platform.FailFastPreamble()+command).CombinedOutput()
			if runErr == nil {
				t.Fatalf("%s: `%s` exited 0, want `set -e` to stop it", tc.shell, command)
			}

			res := subprocessToolResult("c1", subprocess.SubprocessResult{CombinedOutput: string(out), ExitCode: 1, FailFast: true}, "", false, false)

			lines := strings.Split(res.Content, "\n")
			last := lines[len(lines)-1]
			if last != "[exit code 1"+failFastExitNote+"]" {
				t.Errorf("%s: last line = %q, want the bracketed marker alone", tc.shell, last)
			}
			stopped := fmt.Sprintf(failFastStoppedLine, "[ -f missing ]")
			if got := lines[len(lines)-2] == stopped; got != tc.wantStopped {
				t.Errorf("%s: line above the marker = %q, want it to be %q = %v (content = %q)",
					tc.shell, lines[len(lines)-2], stopped, tc.wantStopped, res.Content)
			}
			if strings.Contains(res.Content, platform.FailFastStopPrefix) {
				t.Errorf("%s: content = %q, want the raw trap line rendered away", tc.shell, res.Content)
			}
			if strings.Contains(res.Content, "after") {
				t.Errorf("%s: content = %q, want the line after the failure never to have run", tc.shell, res.Content)
			}
		})
	}
}

// TestTerminal_FailFastNoteReachesTheModelEndToEnd drives a real POSIX run of the incident
// shape and asserts both halves the model actually sees: the aborted line never ran, and the
// result says WHY on its own exit-code line rather than leaving an empty failure to guess at.
func TestTerminal_FailFastNoteReachesTheModelEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fail-fast preamble; cmd.exe has no set -e analogue")
	}
	t.Parallel()

	res, err := NewTerminal(t.TempDir(), nil).Execute(context.Background(), terminalCall("c1", "false; echo after"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}

	if !res.IsError || !strings.Contains(res.Content, failFastExitNote) {
		t.Errorf("result = %q (IsError=%v), want a failure whose exit-code line names fail-fast", res.Content, res.IsError)
	}
	if strings.Contains(res.Content, "after") {
		t.Errorf("result = %q, want the line after the failure never to have run", res.Content)
	}
	for _, idiom := range []string{"`|| true`", "`|| ec=$?`"} {
		if !strings.Contains(res.Content, idiom) {
			t.Errorf("result = %q, want the fail-fast note to name %s", res.Content, idiom)
		}
	}
}

// TestTerminal_FailFastNamesTheExitStatusCapture drives real POSIX runs of the capture idioms
// the benchmark caught: a line that reads `$?` after the command fail-fast stopped at gets the
// capture note on its own line above the exit-code line; a plain stopped line gets only the
// general note; and the recommended `|| ec=$?` idiom, which ran its capture and exited non-zero
// on purpose, gets no capture note. Every row's result still ends on the exit-code line.
func TestTerminal_FailFastNamesTheExitStatusCapture(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fail-fast preamble; cmd.exe has no set -e analogue")
	}
	t.Parallel()
	for _, tc := range []struct {
		command         string
		wantCaptureNote bool
	}{
		{`node -e 'process.exit(3)'; echo "exit=$?"`, true},
		{`out=$(false); ec=$?`, true},
		{`false; echo done`, false},
		{`false || ec=$?; exit $ec`, false},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()
			res, err := NewTerminal(t.TempDir(), nil).Execute(context.Background(), terminalCall("c1", tc.command))
			if err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}

			if !res.IsError || !strings.Contains(res.Content, failFastExitNote) {
				t.Errorf("result = %q (IsError=%v), want a failure whose exit-code line names fail-fast", res.Content, res.IsError)
			}
			lines := strings.Split(res.Content, "\n")
			last := lines[len(lines)-1]
			if !strings.HasPrefix(last, "[exit code ") || !strings.HasSuffix(last, failFastExitNote+"]") {
				t.Errorf("last line = %q, want the exit-code line", last)
			}
			if got := strings.Contains(res.Content, failFastStatusCaptureNote); got != tc.wantCaptureNote {
				t.Errorf("capture note present = %v, want %v (content = %q)", got, tc.wantCaptureNote, res.Content)
			}
			if tc.wantCaptureNote && lines[len(lines)-2] != failFastStatusCaptureNote {
				t.Errorf("line above the marker = %q, want the capture note", lines[len(lines)-2])
			}
		})
	}
}

// TestFailFastReadsUnguardedExitStatus pins what counts as a `$?` capture the stop cut off:
// a read outside quotes or inside double quotes counts, unless its list element follows `||`;
// a read in single quotes, after a backslash or inside a heredoc body is text, not a capture.
func TestFailFastReadsUnguardedExitStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		command string
		want    bool
	}{
		{`cmd; echo "exit=$?"`, true},
		{"cmd\necho $?", true},
		{`cmd && echo $?`, true},
		{`cmd | tee log; ec=$?`, true},
		{`cmd || ec=$?`, false},
		{`cmd || ec=$?; exit $ec`, false},
		{`cmd || echo "status $?"`, false},
		{`cmd || true; echo $?`, true},
		{`echo '$?'; cmd`, false},
		{`echo \$?; cmd`, false},
		{`echo "a || b"; echo $?`, true},
		{"cat <<'EOF'\necho $?\nEOF\ncmd", false},
		{`cmd; echo done`, false},
		{"", false},
	} {
		if got := readsUnguardedExitStatus(tc.command); got != tc.want {
			t.Errorf("readsUnguardedExitStatus(%q) = %v, want %v", tc.command, got, tc.want)
		}
	}
}

// TestSubprocessToolResultDenialLabel pins the denial-label rendering as a pure table over
// subprocessToolResult: the label lands only on a CONFINED, non-zero-exit result whose output
// carries an OS-denial signature — every other combination stays label-free, and a clean exit
// never gains one however EPERM-shaped its output.
func TestSubprocessToolResultDenialLabel(t *testing.T) {
	t.Parallel()
	box := domain.ConfinementBox{WorkspaceRoot: "/ws", WritablePaths: []string{"/scratch/s1"}}
	cases := []struct {
		name      string
		res       subprocess.SubprocessResult
		wantLabel bool
	}{
		{"confined error with strerror text", subprocess.SubprocessResult{
			CombinedOutput: "touch: /etc/f: Operation not permitted", ExitCode: 1, Confined: true, Box: box}, true},
		{"confined error with Go errno text", subprocess.SubprocessResult{
			CombinedOutput: "open /etc/f: operation not permitted", ExitCode: 1, Confined: true, Box: box}, true},
		{"confined error with bare EPERM", subprocess.SubprocessResult{
			CombinedOutput: "write failed: EPERM", ExitCode: 2, Confined: true, Box: box}, true},
		{"unconfined error with strerror text", subprocess.SubprocessResult{
			CombinedOutput: "touch: /etc/f: Operation not permitted", ExitCode: 1, Confined: false}, false},
		{"confined success with strerror text", subprocess.SubprocessResult{
			CombinedOutput: "grep found: Operation not permitted", ExitCode: 0, Confined: true, Box: box}, false},
		{"confined error without a signature", subprocess.SubprocessResult{
			CombinedOutput: "no such file or directory", ExitCode: 1, Confined: true, Box: box}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := subprocessToolResult("c1", tc.res, "", false, false)
			if got := strings.Contains(res.Content, confinementDenialLabel(tc.res.Box)); got != tc.wantLabel {
				t.Errorf("label present = %v, want %v (content = %q)", got, tc.wantLabel, res.Content)
			}
			if wantErr := tc.res.ExitCode != 0; res.IsError != wantErr {
				t.Errorf("IsError = %v, want %v", res.IsError, wantErr)
			}
		})
	}
}

// TestSubprocessToolResultDenialLabelBlamesNoWrite pins the apogee-denial-label-blames-writes
// fix: a confined `ps` failing with "Operation not permitted" attempted no write, so its likely
// label must say only that the sandbox refused an operation — never lead with a write rule that
// points the model at a write that never happened. It is a subprocessToolResult case rather
// than a Terminal.Execute journey because end to end the live watch trips the stop label.
func TestSubprocessToolResultDenialLabelBlamesNoWrite(t *testing.T) {
	t.Parallel()
	box := domain.ConfinementBox{WorkspaceRoot: "/ws", WritablePaths: []string{"/scratch/s1"}}
	res := subprocessToolResult("c1", subprocess.SubprocessResult{
		CombinedOutput: "ps: Operation not permitted", ExitCode: 1,
		Confined: true, DenialStopped: false, Box: box}, "", false, false)

	if !res.IsError {
		t.Errorf("IsError = false, want the failed ps to stay an error (content = %q)", res.Content)
	}
	if !strings.Contains(res.Content, "the sandbox refused an operation") {
		t.Errorf("content = %q, want the likely label to name no particular operation", res.Content)
	}
	if strings.Contains(res.Content, "writes are allowed only inside") {
		t.Errorf("content = %q, want no label leading with a claim that a write was blocked", res.Content)
	}
	for _, root := range []string{"the workspace /ws", "/scratch/s1"} {
		if !strings.Contains(res.Content, root) {
			t.Errorf("content = %q, want the label still to name writable root %q", res.Content, root)
		}
	}
}

// TestTerminal_ConfinementDenialLabelEndToEnd drives Execute with a fake Confiner and a
// command whose output mimics the incident's OS denial, proving the denial plumbing travels
// from runSubprocess into the rendered result. On the confined run the live kill-on-denial
// watch matches the streamed EPERM text, so the failure carries the definitive STOP label;
// the identical unconfined failure is never watched and carries no confinement label at all.
func TestTerminal_ConfinementDenialLabelEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell command; the label plumbing it pins is platform-independent")
	}
	t.Parallel()
	term := NewTerminal(t.TempDir(), nil)
	denial := `echo "touch: cannot touch '/etc/f': Operation not permitted" >&2; exit 1`

	box := domain.ConfinementBox{WorkspaceRoot: t.TempDir(), WritablePaths: []string{t.TempDir()}}
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      box,
	})
	res, err := term.Execute(ctx, terminalCall("c1", denial))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !res.IsError || !strings.Contains(res.Content, confinementDenialStopLabel(box)) {
		t.Errorf("confined denial result = %q (IsError=%v), want the stopped-by-confinement label naming %v",
			res.Content, res.IsError, box)
	}

	res, err = term.Execute(context.Background(), terminalCall("c2", denial))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !res.IsError || strings.Contains(res.Content, "blocked by workspace confinement") {
		t.Errorf("unconfined result = %q (IsError=%v), want the same failure WITHOUT any confinement label", res.Content, res.IsError)
	}
}

// TestSubprocessToolResultDenialStopLabel pins the stop-label rendering as a pure table over
// subprocessToolResult: a denial-stopped non-zero result carries confinementDenialStopLabel
// (and it wins over the weaker "likely" heuristic), while a clean exit stays a success with
// no label however the watch flagged it — the watch's kill racing a process that already
// finished must never turn a success into an error. A labelled result still ENDS with its
// exit-code line, the label above it: the TUI reads the code off the last line.
func TestSubprocessToolResultDenialStopLabel(t *testing.T) {
	t.Parallel()
	box := domain.ConfinementBox{WorkspaceRoot: "/ws", WritablePaths: []string{"/scratch/s1"}}
	cases := []struct {
		name          string
		res           subprocess.SubprocessResult
		wantStopLabel bool
		wantErr       bool
		wantAnyLikely bool
	}{
		{"stopped kill (signalled exit)", subprocess.SubprocessResult{
			CombinedOutput: "mkdir: /tmp/srtest: Operation not permitted", ExitCode: -1,
			Confined: true, DenialStopped: true, Box: box}, true, true, false},
		{"stopped but self-exited non-zero", subprocess.SubprocessResult{
			CombinedOutput: "mkdir: /tmp/srtest: Operation not permitted", ExitCode: 1,
			Confined: true, DenialStopped: true, Box: box}, true, true, false},
		{"watch matched but the run finished cleanly", subprocess.SubprocessResult{
			CombinedOutput: "grep found: Operation not permitted", ExitCode: 0,
			Confined: true, DenialStopped: true, Box: box}, false, false, false},
		{"confined failure without the watch verdict keeps the likely label", subprocess.SubprocessResult{
			CombinedOutput: "touch: /etc/f: Operation not permitted", ExitCode: 1,
			Confined: true, Box: box}, false, true, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := subprocessToolResult("c1", tc.res, "", false, false)
			if got := strings.Contains(res.Content, confinementDenialStopLabel(tc.res.Box)); got != tc.wantStopLabel {
				t.Errorf("stop label present = %v, want %v (content = %q)", got, tc.wantStopLabel, res.Content)
			}
			if got := strings.Contains(res.Content, confinementDenialLabel(tc.res.Box)); got != tc.wantAnyLikely {
				t.Errorf("likely label present = %v, want %v (content = %q)", got, tc.wantAnyLikely, res.Content)
			}
			if res.IsError != tc.wantErr {
				t.Errorf("IsError = %v, want %v", res.IsError, tc.wantErr)
			}
			marker := fmt.Sprintf("\n[exit code %d]", tc.res.ExitCode)
			if tc.wantErr && !strings.HasSuffix(res.Content, marker) {
				t.Errorf("content = %q, want it to end with the exit-code line %q", res.Content, marker)
			}
		})
	}
}

// TestTerminal_GitLoginLabel pins when a confined terminal result says a git login cannot
// succeed (gitLoginLabel): only where the run failed and either a confined run printed git's
// login-failure text — whether or not the Git Credential Manager override was applied — or the
// override was applied, the line ran a git network verb and its output names no other failure. A
// timeout needs the login text, an OS denial keeps its own label, and a confined failure that is
// no login (a failing test, a merge conflict) carries none. Where the label is rendered it sits on
// its own line directly above the exit-code line, which the TUI's end-anchored exitCodeMarker
// reads, and ends by the escalation offer: an unconfined retry where it is offered, the user
// otherwise.
func TestTerminal_GitLoginLabel(t *testing.T) {
	t.Parallel()
	box := domain.ConfinementBox{WorkspaceRoot: "/ws"}
	const loginFailure = "fatal: could not read Username for 'https://example.test': terminal prompts disabled\n"
	cases := []struct {
		name              string
		res               subprocess.SubprocessResult
		ranGitNetworkVerb bool
		wantLabel         bool
	}{
		{"login failure text", subprocess.SubprocessResult{
			CombinedOutput: loginFailure, ExitCode: 128, Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, true, true},
		{"login failure text from a line with no network verb", subprocess.SubprocessResult{
			CombinedOutput: loginFailure, ExitCode: 128, Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, false, true},
		{"network verb with empty output", subprocess.SubprocessResult{
			ExitCode: 128, Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, true, true},
		{"timed out with login failure text", subprocess.SubprocessResult{
			CombinedOutput: loginFailure, ExitCode: -1, TimedOut: true, Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, true, true},
		{"rejected push", subprocess.SubprocessResult{
			CombinedOutput: " ! [rejected]        main -> main (fetch first)\nerror: failed to push some refs to 'origin'\n",
			ExitCode:       1, Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, true, false},
		{"network verb with another fatal error", subprocess.SubprocessResult{
			CombinedOutput: "fatal: 'origin' does not appear to be a git repository\n",
			ExitCode:       128, Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, true, false},
		{"confined login failure text without the override", subprocess.SubprocessResult{
			CombinedOutput: loginFailure, ExitCode: 128, Confined: true, Box: box}, true, true},
		{"confined network verb without the override and a failing test", subprocess.SubprocessResult{
			CombinedOutput: "--- FAIL: TestPush (0.00s)\nFAIL\n", ExitCode: 1, Confined: true, Box: box}, true, false},
		{"confined network verb without the override and a merge conflict", subprocess.SubprocessResult{
			CombinedOutput: "CONFLICT (content): Merge conflict in main.go\nAutomatic merge failed; fix conflicts and then commit the result.\n",
			ExitCode:       1, Confined: true, Box: box}, true, false},
		{"unconfined login failure text", subprocess.SubprocessResult{
			CombinedOutput: loginFailure, ExitCode: 128}, true, false},
		{"timed-out network verb with progress output and no login text", subprocess.SubprocessResult{
			CombinedOutput: "remote: Counting objects:  10% (1/10)\n",
			ExitCode:       -1, TimedOut: true, Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, true, false},
		{"empty output from a line with no network verb", subprocess.SubprocessResult{
			ExitCode: 1, Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, false, false},
		{"clean exit", subprocess.SubprocessResult{
			CombinedOutput: "abc123\trefs/heads/main\n", Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, true, false},
		{"OS denial keeps its own label", subprocess.SubprocessResult{
			CombinedOutput: "touch: /etc/f: Operation not permitted\n",
			ExitCode:       1, Confined: true, GitLogin: gitlogin.Login{PromptOff: true}, Box: box}, true, false},
	}
	for _, tc := range cases {
		for _, escalationOffered := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/escalation offered %v", tc.name, escalationOffered), func(t *testing.T) {
				t.Parallel()

				res := subprocessToolResult("c1", tc.res, "", tc.ranGitNetworkVerb, escalationOffered)

				if got := strings.Contains(res.Content, gitLoginLabelStem); got != tc.wantLabel {
					t.Errorf("label present = %v, want %v (content = %q)", got, tc.wantLabel, res.Content)
				}
				aboveMarker := fmt.Sprintf("\n%s\n[exit code %d]", gitLoginLabel(escalationOffered), tc.res.ExitCode)
				if tc.wantLabel && !strings.HasSuffix(res.Content, aboveMarker) {
					t.Errorf("content = %q, want the label ending %q on its own line directly above the exit-code line",
						res.Content, aboveMarker)
				}
			})
		}
	}
}

// TestGitLoginLabelEndsByTheEscalationOffer pins the git login label's two exact endings (ADR 0113
// decision 9): it blames the box for blocking git's login helpers rather than one helper, and
// points the model at an unconfined retry of the call where escalation is offered, at the user
// where it is not.
func TestGitLoginLabelEndsByTheEscalationOffer(t *testing.T) {
	t.Parallel()
	const stem = "[git could not log in to the remote: workspace confinement blocks git's login helpers," +
		" so a push, pull or fetch that needs a login cannot succeed in a confined call"
	cases := []struct {
		escalationOffered bool
		want              string
	}{
		{true, stem + "; to run it outside confinement, call terminal again with unconfined: true and a" +
			" justification — the user is asked to approve]"},
		{false, stem + "; ask the user to run it outside confinement]"},
	}
	for _, tc := range cases {
		if got := gitLoginLabel(tc.escalationOffered); got != tc.want {
			t.Errorf("gitLoginLabel(%v) = %q, want %q", tc.escalationOffered, got, tc.want)
		}
	}
}

// TestSubprocessToolResultDenialLabelsNameEscalationWhenOffered pins that both confinement denial
// labels close by the escalation offer inside their brackets only when the caller says escalation
// is offered, and keep today's text otherwise; either way the label stays on its own line above
// the exit-code line.
func TestSubprocessToolResultDenialLabelsNameEscalationWhenOffered(t *testing.T) {
	t.Parallel()
	box := domain.ConfinementBox{WorkspaceRoot: "/ws", WritablePaths: []string{"/scratch/s1"}}
	const suffix = "; to run it outside confinement, call terminal again with unconfined: true and a" +
		" justification — the user is asked to approve]"
	cases := []struct {
		name  string
		res   subprocess.SubprocessResult
		label string
	}{
		{"likely denial", subprocess.SubprocessResult{
			CombinedOutput: "touch: /etc/f: Operation not permitted", ExitCode: 1, Confined: true, Box: box},
			confinementDenialLabel(box)},
		{"denial stop", subprocess.SubprocessResult{
			CombinedOutput: "touch: /etc/f: Operation not permitted", ExitCode: -1, Confined: true,
			DenialStopped: true, Box: box}, confinementDenialStopLabel(box)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			offered := strings.TrimSuffix(tc.label, "]") + suffix
			marker := fmt.Sprintf("\n[exit code %d]", tc.res.ExitCode)

			withOffer := subprocessToolResult("c1", tc.res, "", false, true).Content
			withoutOffer := subprocessToolResult("c1", tc.res, "", false, false).Content

			if !strings.HasSuffix(withOffer, "\n"+offered+marker) {
				t.Errorf("offered content = %q, want the label %q above the exit-code line", withOffer, offered)
			}
			if !strings.HasSuffix(withoutOffer, "\n"+tc.label+marker) || strings.Contains(withoutOffer, "unconfined: true") {
				t.Errorf("unoffered content = %q, want today's label %q with no escalation hint", withoutOffer, tc.label)
			}
		})
	}
}

// TestTerminal_LabelsFollowTheEscalationOfferOnTheContext proves Terminal.Execute reads
// domain.EscalationOffered off its ctx: the same confined login failure, returned by the host's
// run, ends by the unconfined retry under an Agent that offers escalation and by asking the user
// under one that does not.
func TestTerminal_LabelsFollowTheEscalationOfferOnTheContext(t *testing.T) {
	t.Parallel()
	failure := subprocess.SubprocessResult{
		CombinedOutput: "fatal: could not read Username for 'https://example.test': No such device or address\n",
		ExitCode:       128, Confined: true, Box: domain.ConfinementBox{WorkspaceRoot: "/ws"},
	}
	for _, escalationOffered := range []bool{true, false} {
		t.Run(fmt.Sprintf("escalation offered %v", escalationOffered), func(t *testing.T) {
			t.Parallel()
			h := defaultExecHost()
			h.run = func(context.Context, subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
				return failure, nil
			}
			ctx := domain.WithEscalationOffered(context.Background(), escalationOffered)

			res, err := newTerminal(t.TempDir(), nil, h).Execute(ctx, terminalCall("c1", "git push"))

			if err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}
			want := "\n" + gitLoginLabel(escalationOffered) + "\n[exit code 128]"
			if !res.IsError || !strings.HasSuffix(res.Content, want) {
				t.Errorf("result = %q (IsError=%v), want it to end %q", res.Content, res.IsError, want)
			}
		})
	}
}

// TestSubprocessToolResultCarriesItsEnding pins that every result subprocessToolResult builds —
// clean or failed — carries the run's domain.ProcessEnding beside its prose: the code is the one the
// exit marker states (a killed run keeps the marker's -1), a timeout sets TimedOut, a confinement
// denial stop sets DenialStopped, and a run apogee killed is ProcessKilled. A run reporting -1 for a
// reason other than a kill (a drain-wedged leader) still words its -1 as the marker does.
func TestSubprocessToolResultCarriesItsEnding(t *testing.T) {
	t.Parallel()
	box := domain.ConfinementBox{WorkspaceRoot: "/ws", WritablePaths: []string{"/scratch/s1"}}
	cases := []struct {
		name    string
		res     subprocess.SubprocessResult
		want    domain.ProcessEnding
		wantErr bool
	}{
		{"exit 0", subprocess.SubprocessResult{CombinedOutput: "ok\n", Dir: "/ws"},
			domain.ProcessEnding{State: domain.ProcessExited}, false},
		{"exit 3", subprocess.SubprocessResult{CombinedOutput: "boom\n", ExitCode: 3, Dir: "/ws"},
			domain.ProcessEnding{State: domain.ProcessExited, ExitCode: 3}, true},
		{"timeout", subprocess.SubprocessResult{CombinedOutput: "slow\n", ExitCode: -1, TimedOut: true},
			domain.ProcessEnding{State: domain.ProcessKilled, ExitCode: -1, TimedOut: true}, true},
		{"denial stop", subprocess.SubprocessResult{
			CombinedOutput: "mkdir: /tmp/srtest: Operation not permitted", ExitCode: -1,
			Confined: true, DenialStopped: true, Box: box},
			domain.ProcessEnding{State: domain.ProcessKilled, ExitCode: -1, DenialStopped: true}, true},
		{"denial watch matched a run that finished cleanly", subprocess.SubprocessResult{
			CombinedOutput: "grep found: Operation not permitted", Confined: true, DenialStopped: true, Box: box},
			domain.ProcessEnding{State: domain.ProcessExited}, false},
		{"drain-wedged clean leader", subprocess.SubprocessResult{CombinedOutput: "x\n", ExitCode: -1, DrainWedged: true},
			domain.ProcessEnding{State: domain.ProcessKilled, ExitCode: -1}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := subprocessToolResult("c1", tc.res, "", false, false)
			if res.IsError != tc.wantErr {
				t.Errorf("IsError = %v, want %v (content = %q)", res.IsError, tc.wantErr, res.Content)
			}
			got, ok := res.Summary.(domain.ProcessEnding)
			if !ok {
				t.Fatalf("Summary = %#v, want a domain.ProcessEnding", res.Summary)
			}
			if got != tc.want {
				t.Errorf("ending = %+v, want %+v", got, tc.want)
			}
			marker := fmt.Sprintf("\n[exit code %d]", got.ExitCode)
			if tc.wantErr && !strings.HasSuffix(res.Content, marker) {
				t.Errorf("content = %q, want it to end with the marker %q the ending's code matches", res.Content, marker)
			}
		})
	}
}

// TestTerminalSchemaAdvertisesTheTimeoutItApplies pins the timeout_seconds figures terminal's schema
// states to the budgets internal/subprocess actually applies: the description is rendered from
// DefaultSubprocessTimeout and MaxSubprocessTimeout, so a changed budget moves the text with it. Every
// variant is checked — the plain schema and both escalation variants render from one template.
func TestTerminalSchemaAdvertisesTheTimeoutItApplies(t *testing.T) {
	t.Parallel()

	for _, variant := range []struct{ escalation, networkOpen bool }{
		{escalation: false},
		{escalation: true, networkOpen: false},
		{escalation: true, networkOpen: true},
	} {
		t.Run(fmt.Sprintf("escalation=%v,networkOpen=%v", variant.escalation, variant.networkOpen), func(t *testing.T) {
			t.Parallel()

			var schema struct {
				Properties map[string]map[string]any `json:"properties"`
			}
			raw := NewTerminal(t.TempDir(), nil).SchemaForEscalation(variant.escalation, variant.networkOpen)
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatalf("schema is not valid JSON: %v", err)
			}
			prop, ok := schema.Properties["timeout_seconds"]
			if !ok {
				t.Fatal("schema is missing the timeout_seconds property")
			}
			if prop["type"] != "integer" {
				t.Errorf("timeout_seconds type = %v, want integer", prop["type"])
			}
			description, _ := prop["description"].(string)
			for _, want := range []string{
				fmt.Sprintf("default %d", int(subprocess.DefaultSubprocessTimeout.Seconds())),
				fmt.Sprintf("max %d", int(subprocess.MaxSubprocessTimeout.Seconds())),
			} {
				if !strings.Contains(description, want) {
					t.Errorf("the timeout_seconds description must state %q (rendered, not restated by hand): %q", want, description)
				}
			}
		})
	}
}

// pinnedTerminalPlainSchema is terminal's plain schema, copied by hand — deliberately NOT composed
// from terminalSchemaTemplate or workdirDescription — with only the two timeout figures left as
// holes (rendered from internal/subprocess, as the tool does). The plain schema is prefill on every
// request outside confined Auto, so it must not move a byte by accident: it has moved once since
// escalation existed, when ADR 0114 reworded the workdir description to state the workdir rule.
const pinnedTerminalPlainSchema = `{
  "type": "object",
  "required": ["command"],
  "properties": {
    "command": {"type": "string", "description": "The shell command line to run (POSIX sh on Unix, cmd on Windows). Supports pipes, redirection, and globs."},
    "workdir": {"type": "string", "description": "Optional working directory (relative to the workspace root or absolute). Must lie inside the workspace only when the call runs confined"},
    "timeout_seconds": {"type": "integer", "description": "Optional timeout in seconds (default %d, max %d)"}
  }
}`

// TestTerminalPlainSchemaIsUnchanged pins the plain schema — what Schema and
// SchemaForEscalation(false, _) both return — byte for byte to pinnedTerminalPlainSchema: identical
// with or without escalation offered (ADR 0113 decision 3: elsewhere the schema is unchanged),
// whatever the box's network policy, and moved once since, for ADR 0114's workdir rule.
func TestTerminalPlainSchemaIsUnchanged(t *testing.T) {
	t.Parallel()

	want := fmt.Sprintf(pinnedTerminalPlainSchema,
		int(subprocess.DefaultSubprocessTimeout.Seconds()),
		int(subprocess.MaxSubprocessTimeout.Seconds()),
	)
	term := NewTerminal(t.TempDir(), nil)

	if got := string(term.Schema()); got != want {
		t.Errorf("Schema() moved:\n got %s\nwant %s", got, want)
	}
	for _, networkOpen := range []bool{false, true} {
		if got := string(term.SchemaForEscalation(false, networkOpen)); got != want {
			t.Errorf("SchemaForEscalation(false, %v) moved:\n got %s\nwant %s", networkOpen, got, want)
		}
	}
}

// pinnedUnconfinedNetworkDenied and pinnedUnconfinedNetworkOpen are the two `unconfined`
// descriptions, copied by hand. The denied one is the wording escalation shipped with, offered
// byte-identical by a box whose policy denies network; the open one tells the model the network is
// open inside the box (ADR 0113 D3, amended 2026-12-12) and names curl and wget, never a package
// fetch, which can still fail confined.
const (
	pinnedUnconfinedNetworkDenied = "Optional; true asks to run this one call outside the workspace confinement, for a command that needs what the box withholds (a git push or fetch with your credentials, a CLI login). The call waits for the user's approval, or an Allow rule's, and does not run on a no. Leave it unset for every other call."
	pinnedUnconfinedNetworkOpen   = "Optional; true asks to run this one call outside the workspace confinement, for a command that needs what the box withholds: a write outside the workspace, or your credentials and logins (a git push or fetch with your credentials, a CLI login). The network is open inside the box, so a download or web request (curl, wget) runs without it. The call waits for the user's approval, or an Allow rule's, and does not run on a no. Leave it unset for every other call."
)

// TestTerminalEscalationSchemaWordsUnconfinedByTheNetworkPolicy pins the one part of the
// escalation variant that varies (ADR 0113 D3, amended 2026-12-12): the `unconfined` description
// reads exactly pinnedUnconfinedNetworkOpen for a box that leaves the network open and exactly
// pinnedUnconfinedNetworkDenied for one that denies it, and the two variants differ in nothing
// else.
func TestTerminalEscalationSchemaWordsUnconfinedByTheNetworkPolicy(t *testing.T) {
	t.Parallel()

	term := NewTerminal(t.TempDir(), nil)
	for _, testCase := range []struct {
		networkOpen bool
		want        string
	}{
		{networkOpen: false, want: pinnedUnconfinedNetworkDenied},
		{networkOpen: true, want: pinnedUnconfinedNetworkOpen},
	} {
		raw := term.SchemaForEscalation(true, testCase.networkOpen)
		var schema struct {
			Properties map[string]map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("networkOpen=%v: escalation schema is not valid JSON: %v\n%s", testCase.networkOpen, err, raw)
		}
		if got, _ := schema.Properties["unconfined"]["description"].(string); got != testCase.want {
			t.Errorf("networkOpen=%v: unconfined description:\n got %q\nwant %q", testCase.networkOpen, got, testCase.want)
		}
	}

	denied := string(term.SchemaForEscalation(true, false))
	open := string(term.SchemaForEscalation(true, true))
	if got := strings.Replace(open, pinnedUnconfinedNetworkOpen, pinnedUnconfinedNetworkDenied, 1); got != denied {
		t.Errorf("the two escalation variants differ beyond the unconfined description:\nopen %s\ndenied %s", open, denied)
	}
}

// TestTerminalEscalationSchemaDeclaresTheEscalationArguments pins the escalation variant (ADR 0113
// decisions 1 and 3), worded for either network policy: it is valid JSON declaring exactly the
// plain arguments plus a boolean `unconfined` and a string `justification` whose description says
// it is required whenever unconfined is true and is shown to the user, and `required` still names
// command alone, so a plain call stays valid under it.
func TestTerminalEscalationSchemaDeclaresTheEscalationArguments(t *testing.T) {
	t.Parallel()

	for _, networkOpen := range []bool{false, true} {
		t.Run(fmt.Sprintf("networkOpen=%v", networkOpen), func(t *testing.T) {
			t.Parallel()
			assertTerminalEscalationArguments(t, NewTerminal(t.TempDir(), nil).SchemaForEscalation(true, networkOpen))
		})
	}
}

// assertTerminalEscalationArguments checks one escalation variant's declared arguments.
func assertTerminalEscalationArguments(t *testing.T, raw json.RawMessage) {
	t.Helper()
	var schema struct {
		Required   []string                  `json:"required"`
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("escalation schema is not valid JSON: %v\n%s", err, raw)
	}

	if got, want := declaredArgumentNames(raw), []string{"command", "workdir", "timeout_seconds", "unconfined", "justification"}; !slices.Equal(got, want) {
		t.Errorf("declared arguments = %v, want %v", got, want)
	}
	if want := []string{"command"}; !slices.Equal(schema.Required, want) {
		t.Errorf("required = %v, want %v", schema.Required, want)
	}
	if got := schema.Properties["unconfined"]["type"]; got != "boolean" {
		t.Errorf("unconfined type = %v, want boolean", got)
	}
	justification := schema.Properties["justification"]
	if got := justification["type"]; got != "string" {
		t.Errorf("justification type = %v, want string", got)
	}
	description, _ := justification["description"].(string)
	for _, want := range []string{"Required whenever unconfined is true", "shown to the user"} {
		if !strings.Contains(description, want) {
			t.Errorf("the justification description must say %q: %q", want, description)
		}
	}
}

// TestTerminal_IgnoresTheEscalationArguments pins that Execute reads neither escalation argument
// (dispatch alone decides confinement): a call carrying them runs exactly as the same call without
// them, and a flag sent as a string decodes no differently from one sent as a boolean.
func TestTerminal_IgnoresTheEscalationArguments(t *testing.T) {
	t.Parallel()

	term := NewTerminal(t.TempDir(), nil)
	plain, err := term.Execute(context.Background(), terminalCall("c1", "echo hi"))
	if err != nil {
		t.Fatalf("plain Execute: %v", err)
	}
	for _, arguments := range []string{
		`{"command":"echo hi","unconfined":true,"justification":"push the branch"}`,
		`{"command":"echo hi","unconfined":"true"}`,
	} {
		call := domain.ToolCall{ID: "c1", Tool: "terminal", Arguments: json.RawMessage(arguments)}
		got, err := term.Execute(context.Background(), call)
		if err != nil {
			t.Fatalf("Execute(%s): %v", arguments, err)
		}
		if got.IsError != plain.IsError || got.Content != plain.Content {
			t.Errorf("Execute(%s) = (IsError %v, %q), want the plain call's (IsError %v, %q)",
				arguments, got.IsError, got.Content, plain.IsError, plain.Content)
		}
	}
}

// TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager is the journey behind
// sandbox-git-auth-hangs: a confined `git ls-remote` against a remote that asks for a login, with
// the operator's git config naming a Git Credential Manager that never answers, must not wait on
// it. The confined spawn's override drops the helper and turns terminal prompts off, so git fails
// at once with its own "could not read Username" — whether its stderr is shown or discarded —
// instead of waiting out the call's timeout, and either way the result tells the model a login
// cannot succeed in a confined call (gitLoginLabel).
//
// The test owns git's whole config through the environment (no t.Parallel): the system config is
// off, the global one is a file naming the sleeping helper, and both askpass variables are blank,
// because git asks an inherited askpass before it honours GIT_TERMINAL_PROMPT=0. The handle binds
// the real host-side reader (gitexec.Host.ChildConfigReader), as every handle the Agent builds
// does: a handle without one reads no git config and would never see the helper.
func TestTerminal_ConfinedGitFailsFastWithoutTheCredentialManager(t *testing.T) {
	if !hostShellIsPOSIX() {
		t.Skip("POSIX shell and a shell-script credential helper")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	helperDir := t.TempDir()
	helper := filepath.Join(helperDir, "git-credential-manager")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\nexec sleep 600\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	globalConfig := filepath.Join(helperDir, "gitconfig")
	if err := os.WriteFile(globalConfig, []byte("[credential]\n\thelper = "+helper+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_ASKPASS", "")
	t.Setenv("SSH_ASKPASS", "")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	t.Setenv("NO_PROXY", "127.0.0.1")
	t.Setenv("no_proxy", "127.0.0.1")
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="apogee-test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer remote.Close()
	root := t.TempDir()
	term := NewTerminal(root, nil)
	url := remote.URL + "/repo.git"

	for _, tc := range []struct {
		name        string
		command     string
		wantMessage string
	}{
		{name: "stderr shown", command: "git ls-remote " + url, wantMessage: "could not read Username"},
		{name: "stderr discarded", command: "git ls-remote " + url + " 2>/dev/null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(60*time.Second))
			defer cancel()
			box := domain.ConfinementBox{WorkspaceRoot: root}
			ctx = domain.WithConfinement(ctx, domain.Confinement{
				Confiner:      &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
				Box:           box,
				ReadGitConfig: gitexec.OS().ChildConfigReader(box),
			})
			call := domain.ToolCall{ID: "c1", Tool: "terminal",
				Arguments: []byte(fmt.Sprintf(`{"command":%q,"timeout_seconds":600}`, tc.command))}

			res, err := term.Execute(ctx, call)

			if err != nil {
				t.Fatalf("Execute err = %v, want nil — git waited on the credential helper past the test's budget", err)
			}
			if !res.IsError || strings.Contains(res.Content, "command timed out") {
				t.Errorf("result = %q (IsError=%v), want git's own prompt failure, not a timeout", res.Content, res.IsError)
			}
			if !strings.Contains(res.Content, tc.wantMessage) {
				t.Errorf("result = %q, want it to carry %q", res.Content, tc.wantMessage)
			}
			if !strings.Contains(res.Content, "\n"+gitLoginLabel(false)+"\n[exit code ") {
				t.Errorf("result = %q, want the git login label on its own line above the exit-code line", res.Content)
			}
		})
	}
}

// TestTerminal_ConfinedGitSkipsTheAskpassProgram is the other half of sandbox-git-auth-hangs: a
// confined `git ls-remote` against a remote that asks for a login, where no credential helper
// answers and the host names an askpass program that never returns (an IDE's askpass script
// waiting on a window), must not run that program. Every confined spawn empties GIT_ASKPASS and
// SSH_ASKPASS, so git looks no further than the empty GIT_ASKPASS — not at core.askPass, not at
// SSH_ASKPASS — and fails at once on the terminal prompt the confined run cannot open.
//
// Each subtest names the blocking script in one of git's three askpass sources and UNSETS the
// other two variables (never blanks them: a blank GIT_ASKPASS is the fix itself, and would let a
// tree without it pass). The test owns git's whole config through the environment (no
// t.Parallel): the system config is off and the global one is a file of the subtest's own.
func TestTerminal_ConfinedGitSkipsTheAskpassProgram(t *testing.T) {
	if !hostShellIsPOSIX() {
		t.Skip("POSIX shell and a shell-script askpass program")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="apogee-test"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer remote.Close()
	command := "git ls-remote " + remote.URL + "/repo.git"

	for _, tc := range []struct {
		name         string
		askpassEnv   string
		globalConfig func(askpass string) string
	}{
		{name: "GIT_ASKPASS", askpassEnv: "GIT_ASKPASS", globalConfig: func(string) string { return "" }},
		{name: "core.askPass", globalConfig: func(askpass string) string { return "[core]\n\taskPass = " + askpass + "\n" }},
		{name: "SSH_ASKPASS", askpassEnv: "SSH_ASKPASS", globalConfig: func(string) string { return "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scriptDir := t.TempDir()
			marker := filepath.Join(scriptDir, "askpass-ran")
			askpass := filepath.Join(scriptDir, "askpass")
			script := "#!/bin/sh\ntouch " + strconv.Quote(marker) + "\nexec sleep 600\n"
			if err := os.WriteFile(askpass, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			globalConfig := filepath.Join(scriptDir, "gitconfig")
			if err := os.WriteFile(globalConfig, []byte(tc.globalConfig(askpass)), 0o600); err != nil {
				t.Fatal(err)
			}
			unsetEnvForTest(t, "GIT_ASKPASS")
			unsetEnvForTest(t, "SSH_ASKPASS")
			if tc.askpassEnv != "" {
				t.Setenv(tc.askpassEnv, askpass)
			}
			t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
			t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
			t.Setenv("NO_PROXY", "127.0.0.1")
			t.Setenv("no_proxy", "127.0.0.1")
			root := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(60*time.Second))
			defer cancel()
			ctx = domain.WithConfinement(ctx, domain.Confinement{
				Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
				Box:      domain.ConfinementBox{WorkspaceRoot: root},
			})
			call := domain.ToolCall{ID: "c1", Tool: "terminal",
				Arguments: []byte(fmt.Sprintf(`{"command":%q,"timeout_seconds":600}`, command))}

			res, err := NewTerminal(root, nil).Execute(ctx, call)

			if err != nil {
				t.Fatalf("Execute err = %v, want nil — git waited on the askpass program past the test's budget", err)
			}
			if !res.IsError || strings.Contains(res.Content, "command timed out") {
				t.Errorf("result = %q (IsError=%v), want git's own login failure, not a timeout", res.Content, res.IsError)
			}
			if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("stat %s = %v, want not-exist — the confined git ran the askpass program", marker, statErr)
			}
			if !strings.Contains(res.Content, "\n"+gitLoginLabel(false)+"\n[exit code ") {
				t.Errorf("result = %q, want the git login label asking the user on its own line above the exit-code line",
					res.Content)
			}
		})
	}
}

// unsetEnvForTest removes key from the process environment for the rest of the test and restores
// its earlier value afterwards: t.Setenv records the restore, os.Unsetenv then clears it.
func unsetEnvForTest(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("unset %s: %v", key, err)
	}
}
