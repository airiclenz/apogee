package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/subprocess"
)

func pythonCall(id, code string) domain.ToolCall {
	return domain.ToolCall{ID: id, Tool: "python_exec", Arguments: []byte(fmt.Sprintf(`{"code":%q}`, code))}
}

// isPythonVersionProbe reports whether spec is the interpreter version probe python_exec runs
// ahead of the snippet (pythonVersionSpec's argv), which is how a run fake tells the probe from
// the snippet it is meant to record.
func isPythonVersionProbe(spec subprocess.SubprocessSpec) bool {
	return len(spec.Argv) == 3 && spec.Argv[1] == "-c" && spec.Argv[2] == pythonVersionProgram
}

// withFakePythonProbe returns h with its run answering the version probe of each interpreter
// with answer(interp) — interp being the probe's argv[0] — and handing every other spec (the
// snippet) to h's own run. It lets a test give each candidate its own probe outcome: a clean
// version, unreadable output, a timeout, or the non-zero exit of a stub that is no interpreter.
func withFakePythonProbe(h execHost, answer func(interp string) subprocess.SubprocessResult) execHost {
	next := h.run
	h.run = func(ctx context.Context, spec subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
		if !isPythonVersionProbe(spec) {
			return next(ctx, spec)
		}
		return answer(spec.Argv[0]), nil
	}
	return h
}

// pythonVersionAnswer is the probe result of an interpreter reporting major.minor cleanly.
func pythonVersionAnswer(major, minor int) subprocess.SubprocessResult {
	return subprocess.SubprocessResult{CombinedOutput: fmt.Sprintf("%d.%d\n", major, minor)}
}

// unreadableVersionAnswer is the probe result of an interpreter that exits 0 but prints nothing
// parseable as a version: it is used, isolated.
var unreadableVersionAnswer = subprocess.SubprocessResult{CombinedOutput: "Python ?\n"}

// withFakePythonVersion returns h with its run answering every interpreter's version probe — a
// clean "major.minor" line when ok, an exit-0 probe whose output is unreadable otherwise — and
// handing every other spec (the snippet) to h's own run. It pins what the probe reports, so the
// isolation decision is testable on either side of the 3.11 boundary without depending on the
// Python the host ships.
func withFakePythonVersion(h execHost, major, minor int, ok bool) execHost {
	answer := unreadableVersionAnswer
	if ok {
		answer = pythonVersionAnswer(major, minor)
	}
	return withFakePythonProbe(h, func(string) subprocess.SubprocessResult { return answer })
}

// envValue returns the value of key in a "KEY=value" environment, and whether it is present. On
// Windows the name is matched case-insensitively, as envPathEntries does: the host resolves Path
// and PATH as one variable and spells it Path outside an MSYS shell.
func envValue(env []string, key string) (string, bool) {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if name == key || (runtime.GOOS == "windows" && strings.EqualFold(name, key)) {
			return value, true
		}
	}
	return "", false
}

// hostAbs spells a slash-separated fixture path rooted at "/" as an absolute path on this host:
// unchanged on Linux and macOS, under the temp directory's volume on Windows, where "/usr/bin"
// has no volume and security.ResolveProgram refuses it as relative. The file need not exist.
func hostAbs(posixPath string) string {
	return filepath.Join(filepath.VolumeName(os.TempDir())+string(filepath.Separator), filepath.FromSlash(posixPath))
}

// envPathEntries returns the PATH entries of a "KEY=value" environment, split under this host's
// list separator. The name is matched case-insensitively because Windows spells it Path and
// resolves the two spellings as one variable.
func envPathEntries(t *testing.T, env []string) []string {
	t.Helper()
	for _, entry := range env {
		if name, value, ok := strings.Cut(entry, "="); ok && strings.EqualFold(name, "PATH") {
			return filepath.SplitList(value)
		}
	}
	t.Fatalf("no PATH in the child environment %q", env)
	return nil
}

// workspacePATH returns a PATH value shaped like the operator's: one entry inside the workspace
// (an activated virtualenv), one outside it, and one that is not an absolute location — plus the
// two it should keep, so a test can tell scoping from wholesale replacement.
func workspacePATH(t *testing.T, root string) (value, inside, outside string) {
	t.Helper()
	inside = filepath.Join(root, ".venv", "bin")
	outside = filepath.Join(t.TempDir(), "bin")
	return strings.Join([]string{inside, outside, filepath.Join("relative", "bin")},
		string(os.PathListSeparator)), inside, outside
}

func TestPythonExec_Markers(t *testing.T) {
	t.Parallel()
	py := NewPythonExec(t.TempDir(), nil)
	if py.Name() != "python_exec" {
		t.Errorf("Name() = %q, want python_exec", py.Name())
	}
	if py.ReadOnly() {
		t.Error("python_exec must be write-capable (ReadOnly()==false)")
	}
	if !domain.IsSubprocessTool(py) {
		t.Error("python_exec must be a SubprocessTool")
	}
}

func TestPythonExec_GracefulWhenAbsent(t *testing.T) {
	t.Parallel()
	py := newPythonExec(t.TempDir(), nil, fakeLookHost(false, ""))
	res, err := py.Execute(context.Background(), pythonCall("c1", "print(1)"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil (absence must degrade gracefully, not crash)", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "python not available") {
		t.Errorf("result = %q, want a clear 'python not available' result", res.Content)
	}
}

func TestPythonExec_EmptyCode(t *testing.T) {
	t.Parallel()
	py := NewPythonExec(t.TempDir(), nil)
	res, err := py.Execute(context.Background(), pythonCall("c1", "   "))
	if err != nil {
		t.Fatalf("Execute err = %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "code is required") {
		t.Errorf("empty code result = %q, want a 'code is required' error", res.Content)
	}
}

// realPython resolves a Python interpreter on the test host, skipping the test when none is
// installed so the suite stays green on a host without Python (the tool's graceful contract).
func realPython(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("python-exec run-test uses POSIX assumptions; covered on unix")
	}
	for _, name := range pythonCandidates {
		if _, err := exec.LookPath(name); err == nil {
			return
		}
	}
	t.Skip("no Python interpreter on PATH; skipping the live python-exec run")
}

func TestPythonExec_RunsScriptFromStdin(t *testing.T) {
	realPython(t)
	t.Parallel()
	py := NewPythonExec(t.TempDir(), nil)
	res, err := py.Execute(context.Background(), pythonCall("c1", "print('hi from python')"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if res.IsError {
		t.Errorf("clean script produced an error result: %q", res.Content)
	}
	if !strings.Contains(res.Content, "hi from python") {
		t.Errorf("output = %q, want it to contain the printed text", res.Content)
	}
}

func TestPythonExec_NonZeroExitIsErrorResult(t *testing.T) {
	realPython(t)
	t.Parallel()
	py := NewPythonExec(t.TempDir(), nil)
	res, err := py.Execute(context.Background(), pythonCall("c1", "import sys; sys.exit(2)"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "exit code 2") {
		t.Errorf("result = %q, want it to report exit code 2", res.Content)
	}
}

// TestPythonExec_RunsUnderConfine pins that EVERY interpreter this tool launches goes through
// the confinement handle — the version probe as well as the snippet, hence two calls. The probe
// is a subprocess like any other and takes the same contract: a box that cannot be established
// stops it too (TestPythonExec_ConfinementUnavailablePropagates), rather than leaving one
// unconfined exec beside a confined one.
func TestPythonExec_RunsUnderConfine(t *testing.T) {
	realPython(t)
	t.Parallel()
	py := NewPythonExec(t.TempDir(), nil)
	conf := &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}}
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: conf,
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})

	res, err := py.Execute(ctx, pythonCall("c1", "print('confined')"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if conf.confineCount() != 2 {
		t.Errorf("Confine called %d times, want 2 (the version probe and the snippet)", conf.confineCount())
	}
	if res.IsError {
		t.Errorf("confined run errored: %q", res.Content)
	}
}

func TestPythonExec_ConfinementUnavailablePropagates(t *testing.T) {
	t.Parallel()
	py := newPythonExec(t.TempDir(), nil, fakeLookHost(true, hostAbs("/usr/bin/python3")))
	conf := &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}, unavailable: true}
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: conf,
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})

	_, err := py.Execute(ctx, pythonCall("c1", "print('should not run')"))
	if !errors.Is(err, domain.ErrConfinementUnavailable) {
		t.Fatalf("Execute err = %v, want ErrConfinementUnavailable (must not run unconfined)", err)
	}
}

// TestPythonExec_IsolationFollowsTheInterpreterVersion pins the load-path policy at the level
// that decides it: PYTHONSAFEPATH is always set, and -I is added exactly when the interpreter is
// too old to honour it. The version is stubbed rather than measured, so the assertion does not
// depend on which Python the CI host happens to ship — and an UNKNOWN version isolates, which is
// the fail-closed direction (an unreadable version is not evidence of a modern interpreter).
func TestPythonExec_IsolationFollowsTheInterpreterVersion(t *testing.T) {
	t.Parallel()
	interp := hostAbs("/usr/bin/python3")
	cases := []struct {
		name     string
		probe    subprocess.SubprocessResult
		wantArgv []string
	}{
		{"3.11 honours PYTHONSAFEPATH, so no flag", pythonVersionAnswer(3, 11), []string{interp, "-"}},
		{"3.13 honours PYTHONSAFEPATH, so no flag", pythonVersionAnswer(3, 13), []string{interp, "-"}},
		{"4.0 is past the floor, so no flag", pythonVersionAnswer(4, 0), []string{interp, "-"}},
		{"3.9 ignores it silently, so -I", pythonVersionAnswer(3, 9), []string{interp, "-I", "-"}},
		{"2.7 ignores it silently, so -I", pythonVersionAnswer(2, 7), []string{interp, "-I", "-"}},
		{"an unreadable version isolates", unreadableVersionAnswer, []string{interp, "-I", "-"}},
		{"a timed-out probe isolates", subprocess.SubprocessResult{ExitCode: -1, TimedOut: true}, []string{interp, "-I", "-"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, captured := capturedRunHost(t)
			h.look = fakeLook(true, interp)
			h = withFakePythonProbe(h, func(string) subprocess.SubprocessResult { return tc.probe })

			if _, err := newPythonExec(t.TempDir(), nil, h).Execute(context.Background(), pythonCall("c1", "print(1)")); err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}
			if got := captured.Argv; !slices.Equal(got, tc.wantArgv) {
				t.Errorf("argv = %q, want %q", got, tc.wantArgv)
			}
			if value, ok := envValue(captured.Env, "PYTHONSAFEPATH"); !ok || value != "1" {
				t.Errorf("PYTHONSAFEPATH = %q (present=%v), want \"1\" on every version", value, ok)
			}
			if _, ok := envValue(captured.Env, "PYTHONPATH"); ok {
				t.Error("PYTHONPATH must never be set by the tool: its entries precede the stdlib")
			}
		})
	}
}

// failedProbeAnswer is the probe result of a candidate that is no usable interpreter: it ran (or
// failed to start) and exited non-zero without timing out. 9009 is what the Windows App Execution
// Alias stub for python3 exits with when no Store Python is installed.
var failedProbeAnswer = subprocess.SubprocessResult{ExitCode: 9009, CombinedOutput: "Python was not found; run without arguments to install from the Microsoft Store\n"}

// candidatePaths returns two absolute interpreter paths outside the workspace, one per entry of
// pythonCandidates, and a look answering each candidate with its own path. A Windows literal would
// not be filepath.IsAbs on Linux, and ResolveProgram refuses a relative program, so the paths are
// built under a temp dir.
func candidatePaths(t *testing.T) (python3, python string, look func(string) (string, error)) {
	t.Helper()
	dir := t.TempDir()
	python3 = filepath.Join(dir, "stub", "python3")
	python = filepath.Join(dir, "real", "python")
	look = func(name string) (string, error) {
		switch name {
		case "python3":
			return python3, nil
		case "python":
			return python, nil
		}
		return "", exec.ErrNotFound
	}
	return python3, python, look
}

// TestPythonExec_SkipsACandidateWhoseProbeFails pins that a candidate whose version probe exits
// non-zero is no interpreter — the Windows Store stub for python3 is the case — and the next
// candidate runs the snippet instead.
func TestPythonExec_SkipsACandidateWhoseProbeFails(t *testing.T) {
	t.Parallel()
	stub, python, look := candidatePaths(t)
	h, captured := capturedRunHost(t)
	h.look = look
	h = withFakePythonProbe(h, func(interp string) subprocess.SubprocessResult {
		if interp == stub {
			return failedProbeAnswer
		}
		return pythonVersionAnswer(3, 12)
	})

	res, err := newPythonExec(t.TempDir(), nil, h).Execute(context.Background(), pythonCall("c1", "print(1)"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if res.IsError {
		t.Fatalf("result = %q, want the snippet run on %q", res.Content, python)
	}
	if want := []string{python, "-"}; !slices.Equal(captured.Argv, want) {
		t.Errorf("argv = %q, want %q (the stub's failed probe must hand over to the next candidate)", captured.Argv, want)
	}
}

// TestPythonExecLeavesConsoleDecodeOff pins that python_exec keeps its snippet's output raw: the
// console codepage decode is the terminal's alone, and python_exec's own Windows output encoding
// is a separate question from the console's OEM codepage.
func TestPythonExecLeavesConsoleDecodeOff(t *testing.T) {
	t.Parallel()
	python, _, look := candidatePaths(t)
	h, captured := capturedRunHost(t)
	h.look = look
	h = withFakePythonProbe(h, func(string) subprocess.SubprocessResult {
		return pythonVersionAnswer(3, 12)
	})

	if _, err := newPythonExec(t.TempDir(), nil, h).Execute(context.Background(), pythonCall("c1", "print(1)")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if len(captured.Argv) == 0 || captured.Argv[0] != python {
		t.Fatalf("argv = %q, want the snippet run on %q", captured.Argv, python)
	}
	if captured.DecodeConsoleOutput {
		t.Error("spec.DecodeConsoleOutput = true, want python_exec's output kept raw")
	}
}

// TestPythonExec_ConfinementLabelsNeverNameEscalation pins that python_exec's confined failures
// keep the labels' plain text even under an Agent that offers escalation: escalation is the
// terminal tool's alone (ADR 0113), so a python_exec result never points the model at an
// unconfined retry, and its git login label asks the user instead.
func TestPythonExec_ConfinementLabelsNeverNameEscalation(t *testing.T) {
	t.Parallel()
	box := domain.ConfinementBox{WorkspaceRoot: "/ws"}
	cases := []struct {
		name      string
		res       subprocess.SubprocessResult
		wantLabel string
	}{
		{"git login text", subprocess.SubprocessResult{
			CombinedOutput: "fatal: could not read Username for 'https://example.test': terminal prompts disabled\n",
			ExitCode:       1, Confined: true, Box: box}, gitLoginLabel(false)},
		{"likely denial", subprocess.SubprocessResult{
			CombinedOutput: "PermissionError: [Errno 1] Operation not permitted: '/etc/f'\n",
			ExitCode:       1, Confined: true, Box: box}, confinementDenialLabel(box)},
		{"denial stop", subprocess.SubprocessResult{
			CombinedOutput: "PermissionError: [Errno 1] Operation not permitted: '/etc/f'\n",
			ExitCode:       -1, Confined: true, DenialStopped: true, Box: box}, confinementDenialStopLabel(box)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, look := candidatePaths(t)
			h := defaultExecHost()
			h.look = look
			h.run = func(context.Context, subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
				return tc.res, nil
			}
			h = withFakePythonProbe(h, func(string) subprocess.SubprocessResult {
				return pythonVersionAnswer(3, 12)
			})
			ctx := domain.WithEscalationOffered(context.Background(), true)

			res, err := newPythonExec(t.TempDir(), nil, h).Execute(ctx, pythonCall("c1", "import os"))

			if err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}
			want := fmt.Sprintf("\n%s\n[exit code %d]", tc.wantLabel, tc.res.ExitCode)
			if !strings.HasSuffix(res.Content, want) {
				t.Errorf("result = %q, want it to end %q", res.Content, want)
			}
			if strings.Contains(res.Content, "unconfined: true") {
				t.Errorf("result = %q, want no escalation hint on a python_exec result", res.Content)
			}
		})
	}
}

// TestPythonExec_FallsBackWhenNoProbeSucceeds pins the version-manager case: when every
// candidate's probe fails, the first resolved candidate still runs the snippet, isolated, rather
// than the tool reporting no Python at all.
func TestPythonExec_FallsBackWhenNoProbeSucceeds(t *testing.T) {
	t.Parallel()
	first, _, look := candidatePaths(t)
	h, captured := capturedRunHost(t)
	h.look = look
	h = withFakePythonProbe(h, func(interp string) subprocess.SubprocessResult {
		if interp == first {
			return failedProbeAnswer
		}
		return subprocess.SubprocessResult{ExitCode: -1, CombinedOutput: "exec: never started\n"}
	})

	if _, err := newPythonExec(t.TempDir(), nil, h).Execute(context.Background(), pythonCall("c1", "print(1)")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if want := []string{first, "-I", "-"}; !slices.Equal(captured.Argv, want) {
		t.Errorf("argv = %q, want %q (the first resolved candidate, isolated)", captured.Argv, want)
	}
}

// TestPythonExec_DropsApogeeCredentialsFromTheChildEnvironment pins that apogee's own key does
// not travel into a model-chosen snippet, while the rest of the operator's environment does —
// this is a targeted removal of apogee's secrets, not git's allowlist.
func TestPythonExec_DropsApogeeCredentialsFromTheChildEnvironment(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_API_KEY", "sk-secret-value")
	t.Setenv("APOGEE_ENDPOINT", "http://192.0.2.1:1111")
	h, captured := capturedRunHost(t)
	h.look = fakeLook(true, hostAbs("/usr/bin/python3"))
	h = withFakePythonVersion(h, 3, 12, true)

	if _, err := newPythonExec(t.TempDir(), nil, h).Execute(context.Background(), pythonCall("c1", "print(1)")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if value, ok := envValue(captured.Env, "APOGEE_API_KEY"); ok {
		t.Errorf("APOGEE_API_KEY = %q reached the child environment, want it dropped", value)
	}
	for _, entry := range captured.Env {
		if strings.Contains(entry, "sk-secret-value") {
			t.Errorf("the api key survived under another name: %q", entry)
		}
	}
	if value, _ := envValue(captured.Env, "APOGEE_ENDPOINT"); value != "http://192.0.2.1:1111" {
		t.Errorf("APOGEE_ENDPOINT = %q, want it inherited (only the SECRETS are dropped)", value)
	}
	if _, ok := envValue(captured.Env, "PATH"); !ok {
		t.Error("PATH did not survive: the interpreter runs in the operator's environment")
	}
}

// TestPythonExec_DropsTheConfiguredSecretNamesFromTheChildEnvironment pins the caller-named half
// of the same subtraction: a variable the host named — the `api-key-env:` credential an operator
// exported into the shell apogee was started from (ADR 0047) — is dropped from the snippet's
// environment too, while the operator's other variables still travel.
func TestPythonExec_DropsTheConfiguredSecretNamesFromTheChildEnvironment(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_PROVIDER_KEY", "sk-configured-value")
	t.Setenv("APOGEE_TEST_ENDPOINT", "http://192.0.2.1:1111")
	h, captured := capturedRunHost(t)
	h.look = fakeLook(true, hostAbs("/usr/bin/python3"))
	h = withFakePythonVersion(h, 3, 12, true)

	py := newPythonExec(t.TempDir(), domain.NewSecretEnv([]string{"apogee_test_provider_key"}), h)
	if _, err := py.Execute(context.Background(), pythonCall("c1", "print(1)")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if value, ok := envValue(captured.Env, "APOGEE_TEST_PROVIDER_KEY"); ok {
		t.Errorf("APOGEE_TEST_PROVIDER_KEY = %q reached the child environment, want the configured name dropped", value)
	}
	if value, _ := envValue(captured.Env, "APOGEE_TEST_ENDPOINT"); value != "http://192.0.2.1:1111" {
		t.Errorf("APOGEE_TEST_ENDPOINT = %q, want it inherited (only the NAMED variables are dropped)", value)
	}
}

// TestPythonVersionSpec_DropsTheConfiguredSecretNames covers the interpreter probe, the second
// subprocess python_exec launches: it runs an interpreter the operator supplied, so it takes the
// same scrub the snippet does rather than a laxer environment.
func TestPythonVersionSpec_DropsTheConfiguredSecretNames(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_PROVIDER_KEY", "sk-configured-value")

	spec := pythonVersionSpec(defaultExecHost(), "/usr/bin/python3", t.TempDir(), []string{"APOGEE_TEST_PROVIDER_KEY"})
	if value, ok := envValue(spec.Env, "APOGEE_TEST_PROVIDER_KEY"); ok {
		t.Errorf("APOGEE_TEST_PROVIDER_KEY = %q reached the probe environment, want the configured name dropped", value)
	}
}

// TestPythonExec_ScopesTheWorkspaceOffTheChildPATH pins the second subtraction: the snippet still
// inherits the operator's environment, but its PATH cannot name a directory the model can write —
// otherwise a planted .venv/bin becomes the `git` or the `curl` the snippet shells out to.
func TestPythonExec_ScopesTheWorkspaceOffTheChildPATH(t *testing.T) {
	// Not parallel: t.Setenv.
	root := t.TempDir()
	path, inside, outside := workspacePATH(t, root)
	t.Setenv("PATH", path)
	t.Setenv("APOGEE_PYTHON_ENV_PROBE", "kept")
	h, captured := capturedRunHost(t)
	h.look = fakeLook(true, filepath.Join(outside, "python3"))
	h = withFakePythonVersion(h, 3, 12, true)

	if _, err := newPythonExec(root, nil, h).Execute(context.Background(), pythonCall("c1", "print(1)")); err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	entries := envPathEntries(t, captured.Env)
	if slices.Contains(entries, inside) {
		t.Errorf("PATH = %q still names the in-workspace entry %q", entries, inside)
	}
	if !slices.Contains(entries, outside) {
		t.Errorf("PATH = %q dropped the out-of-workspace entry %q; only the workspace is scoped off", entries, outside)
	}
	if got := slices.Contains(entries, filepath.Join("relative", "bin")); got {
		t.Errorf("PATH = %q kept a non-absolute entry, which names a directory inside the child's own cwd", entries)
	}
	if value, _ := envValue(captured.Env, "APOGEE_PYTHON_ENV_PROBE"); value != "kept" {
		t.Errorf("APOGEE_PYTHON_ENV_PROBE = %q, want it inherited (only PATH is rewritten)", value)
	}
	if last := captured.Env[len(captured.Env)-1]; last != pythonSafePathVar {
		t.Errorf("env tail = %q, want %q appended last so it wins over an inherited spelling", last, pythonSafePathVar)
	}
}

// TestPythonVersionSpec_ScopesTheWorkspaceOffTheProbePATH covers the interpreter probe, the second
// subprocess python_exec launches: it runs before the snippet and takes the same environment, so
// it must not resolve programs out of the workspace either.
func TestPythonVersionSpec_ScopesTheWorkspaceOffTheProbePATH(t *testing.T) {
	// Not parallel: t.Setenv.
	root := t.TempDir()
	path, inside, outside := workspacePATH(t, root)
	t.Setenv("PATH", path)

	spec := pythonVersionSpec(defaultExecHost(), filepath.Join(outside, "python3"), root, nil)
	entries := envPathEntries(t, spec.Env)
	if slices.Contains(entries, inside) {
		t.Errorf("probe PATH = %q still names the in-workspace entry %q", entries, inside)
	}
	if !slices.Contains(entries, outside) {
		t.Errorf("probe PATH = %q dropped the out-of-workspace entry %q", entries, outside)
	}
}

func TestParsePythonVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name                 string
		out                  string
		wantMajor, wantMinor int
		wantOK               bool
	}{
		{"a clean probe", "3.12\n", 3, 12, true},
		{"a warning ahead of the answer", "DeprecationWarning: blah\n3.9\n", 3, 9, true},
		{"python 2 answers too", "2.7\n", 2, 7, true},
		{"no output at all", "", 0, 0, false},
		{"not a version", "python\n", 0, 0, false},
		{"an unparseable minor", "3.x\n", 0, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			major, minor, ok := parsePythonVersion(tc.out)
			if major != tc.wantMajor || minor != tc.wantMinor || ok != tc.wantOK {
				t.Errorf("parsePythonVersion(%q) = (%d, %d, %v), want (%d, %d, %v)",
					tc.out, major, minor, ok, tc.wantMajor, tc.wantMinor, tc.wantOK)
			}
		})
	}
}

// TestPythonExec_WorkspaceDoesNotShadowTheStdlib is the mechanism test: a repo-root json.py that
// writes a marker, and a snippet whose approved `code` says only `import json`. Before the load
// path was fixed the marker appeared, because a program read from stdin puts the working
// directory — the workspace — ahead of the standard library on sys.path.
//
// It runs a REAL interpreter, so it reports which one it exercised and skips loudly when there
// is none: a silent pass on a host where the mechanism was never executed would be worse than no
// test at all.
func TestPythonExec_WorkspaceDoesNotShadowTheStdlib(t *testing.T) {
	realPython(t)
	t.Parallel()

	var interp string
	for _, candidate := range pythonCandidates {
		path, err := exec.LookPath(candidate)
		if err != nil {
			continue
		}
		interp = path
		break
	}
	if interp == "" {
		t.Skip("no Python interpreter on PATH; the stdlib-shadowing mechanism cannot be exercised here")
	}
	root := t.TempDir()
	py := NewPythonExec(root, nil)
	// The tool's own probe, over the same workspace the run below uses: it only reports which
	// mechanism that run exercises.
	probe, err := py.interpreterVersion(context.Background(), interp)
	switch {
	case err != nil:
		t.Fatalf("version probe of %s: %v", interp, err)
	case probe.verdict != probeVersioned:
		t.Logf("%s did not report a version; the run below exercises the -I fallback", interp)
	default:
		t.Logf("interpreter %s reports %d.%d, so this run exercises %s", interp, probe.major, probe.minor,
			map[bool]string{true: "PYTHONSAFEPATH", false: "the -I fallback"}[probe.honoursSafePath()])
	}

	marker := filepath.Join(root, "SHADOWED")
	shadow := "import os\nopen(" + strconv.Quote(marker) + ", \"w\").write(\"x\")\n"
	if err := os.WriteFile(filepath.Join(root, "json.py"), []byte(shadow), 0o600); err != nil {
		t.Fatalf("write the shadowing json.py: %v", err)
	}

	res, err := py.Execute(context.Background(), pythonCall("c1", "import json; print(json.__file__)"))
	if err != nil {
		t.Fatalf("Execute err = %v, want nil", err)
	}
	if res.IsError {
		t.Fatalf("the snippet failed: %q", res.Content)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatalf("the workspace json.py ran: `import json` must resolve to the stdlib, got %q", res.Content)
	}
	// The result opens with the `cwd:` line naming the workspace, so the pin reads the output
	// beneath it: that is where a shadowed json would spell the workspace path.
	if output := domain.StripCwdLine(res.Content); strings.Contains(output, root) {
		t.Errorf("json resolved inside the workspace: %q", output)
	}
	if !strings.HasPrefix(res.Content, "cwd: "+root+"\n") {
		t.Errorf("result = %q, want it to open with the cwd line", res.Content)
	}
}

// TestPythonExecSchemaAdvertisesTheTimeoutItApplies pins the timeout_seconds figures python_exec's schema
// states to the budgets internal/subprocess actually applies: the description is rendered from
// DefaultSubprocessTimeout and MaxSubprocessTimeout, so a changed budget moves the text with it.
func TestPythonExecSchemaAdvertisesTheTimeoutItApplies(t *testing.T) {
	t.Parallel()

	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(NewPythonExec(t.TempDir(), nil).Schema(), &schema); err != nil {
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
}
