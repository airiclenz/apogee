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
	"time"

	"github.com/airiclenz/apogee/internal/console"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitconfigkeys"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/subprocess"
)

// TestRunSubprocessReapsTheProcessGroupOnACleanExit pins the half of the §2.4 teardown that
// cmd.Cancel cannot reach: a command that BACKGROUNDS something and then exits normally. Nothing
// is cancelled here, so before the post-Wait reap the descendant simply outlived the call — a
// persistence primitive the tool still reported as a success. The one-shot contract (ADR 0008)
// says the tree goes when the call does.
func TestRunSubprocessReapsTheProcessGroupOnACleanExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process groups; the Windows job-object twin lives in terminal_windows_test.go")
	}
	t.Parallel()

	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	// The shell backgrounds a long sleep, records ITS pid, and exits — no `wait`, so the run
	// completes cleanly in milliseconds. The redirection keeps the sleep off the captured
	// pipes, so Wait returns as soon as the shell does: this test is about the reap, not the
	// drain (TestRunSubprocessReportsAWedgedDrain owns that).
	script := fmt.Sprintf(`sleep 300 >/dev/null 2>&1 & echo $! > %s`, strconv.Quote(pidFile))

	res, err := runSubprocess(context.Background(), subprocess.SubprocessSpec{Argv: []string{"/bin/sh", "-c", script}})
	if err != nil {
		t.Fatalf("runSubprocess err = %v, want nil", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exitCode = %d, want 0 — the shell itself exited cleanly (output %q)", res.ExitCode, res.CombinedOutput)
	}

	pid := waitForPIDFile(t, pidFile)
	// Whatever the assertion finds, the sleep must not leak into the machine.
	t.Cleanup(func() { killPID(pid) })

	if pidAlive(pid, 3*time.Second) {
		t.Errorf("backgrounded PID %d survived a CLEAN exit; the process group was reaped only on cancellation", pid)
	}
}

// TestSubprocessEnvDropsTheConfiguredSecretNames pins the caller-named half of the credential
// scrub: a variable the host named — in whatever case the operator's config spells it — never
// reaches the child, while the rest of the operator's environment still does. It is the mechanism
// that keeps an `api-key-env:` credential (ADR 0047) out of a subprocess the model steers.
func TestSubprocessEnvDropsTheConfiguredSecretNames(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_PROVIDER_KEY", "sk-configured-value")
	t.Setenv("APOGEE_TEST_ENDPOINT", "http://192.0.2.1:1111")

	// The configured spelling differs in case from the exported one: the two are one variable on
	// Windows, and dropping both spellings is the safe direction everywhere else.
	env := subprocessEnv([]string{"apogee_test_provider_key", "  ", ""})

	if value, ok := envValue(env, "APOGEE_TEST_PROVIDER_KEY"); ok {
		t.Errorf("APOGEE_TEST_PROVIDER_KEY = %q reached the child environment, want it dropped", value)
	}
	for _, entry := range env {
		if strings.Contains(entry, "sk-configured-value") {
			t.Errorf("the configured key survived under another name: %q", entry)
		}
	}
	if value, _ := envValue(env, "APOGEE_TEST_ENDPOINT"); value != "http://192.0.2.1:1111" {
		t.Errorf("APOGEE_TEST_ENDPOINT = %q, want it inherited (only the NAMED variables are dropped)", value)
	}
	if _, ok := envValue(env, "PATH"); !ok {
		t.Error("PATH did not survive: the tools run in the operator's environment, not an allowlist")
	}
}

// TestSubprocessEnvDropsApogeeCredentialsWithNoConfiguredNames pins the floor the extensible scrub
// must not move: with nothing configured, the environment is exactly what it was before a host
// could name anything — apogee's own key gone, everything else inherited.
func TestSubprocessEnvDropsApogeeCredentialsWithNoConfiguredNames(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_API_KEY", "sk-secret-value")
	t.Setenv("APOGEE_TEST_ENDPOINT", "http://192.0.2.1:1111")

	for _, configured := range [][]string{nil, {}} {
		env := subprocessEnv(configured)
		if value, ok := envValue(env, "APOGEE_API_KEY"); ok {
			t.Errorf("configured=%v: APOGEE_API_KEY = %q reached the child, want apogee's own key always dropped", configured, value)
		}
		if value, _ := envValue(env, "APOGEE_TEST_ENDPOINT"); value != "http://192.0.2.1:1111" {
			t.Errorf("configured=%v: APOGEE_TEST_ENDPOINT = %q, want it inherited", configured, value)
		}
	}
}

// TestSubprocessEnvAppendsExtrasAfterTheScrub pins that the extras a tool adds are not themselves
// filtered by the configured names — they are apogee's own additions (PYTHONSAFEPATH and friends),
// appended last so they win over an inherited spelling, and the scrub is a subtraction from the
// INHERITED half alone.
func TestSubprocessEnvAppendsExtrasAfterTheScrub(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_PROVIDER_KEY", "sk-configured-value")

	env := subprocessEnv([]string{"APOGEE_TEST_PROVIDER_KEY"}, "PYTHONSAFEPATH=1")
	if value, ok := envValue(env, "PYTHONSAFEPATH"); !ok || value != "1" {
		t.Errorf("PYTHONSAFEPATH = %q (present=%v), want the tool's own extra appended", value, ok)
	}
	if got := env[len(env)-1]; got != "PYTHONSAFEPATH=1" {
		t.Errorf("last entry = %q, want the extra last so it wins over an inherited spelling", got)
	}
}

// TestScrubRuleAnsweredEnv pins the names a rule-answered line runs without: CDPATH, BASH_ENV,
// ENV and every exported bash function, matched exactly on the key — a lookalike name, a value
// that merely mentions one, and the operator's other variables all travel.
func TestScrubRuleAnsweredEnv(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		entry    string
		wantKept bool
	}{
		{name: "CDPATH", entry: "CDPATH=/elsewhere", wantKept: false},
		{name: "BASH_ENV", entry: "BASH_ENV=/tmp/rc", wantKept: false},
		{name: "ENV", entry: "ENV=/tmp/rc", wantKept: false},
		{name: "empty CDPATH", entry: "CDPATH=", wantKept: false},
		{name: "exported function", entry: "BASH_FUNC_git%%=() { echo planted; }", wantKept: false},
		{name: "lookalike name", entry: "CDPATHX=/elsewhere", wantKept: true},
		{name: "lower-case spelling", entry: "cdpath=/elsewhere", wantKept: true},
		{name: "name in the value", entry: "NOTE=CDPATH=/elsewhere", wantKept: true},
		{name: "ordinary variable", entry: "HOME=/home/someone", wantKept: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := scrubRuleAnsweredEnv([]string{"PATH=/usr/bin", tc.entry})

			if kept := slices.Contains(got, tc.entry); kept != tc.wantKept {
				t.Errorf("scrubRuleAnsweredEnv kept %q = %v, want %v (got %q)", tc.entry, kept, tc.wantKept, got)
			}
			if !slices.Contains(got, "PATH=/usr/bin") {
				t.Errorf("scrubRuleAnsweredEnv(%q) = %q dropped PATH, want the neighbour kept", tc.entry, got)
			}
		})
	}
}

// unfencedPermitCtx is the context a test calls RunHookSubprocess under: a bare background context
// carrying the unfenced domain.SubprocessPermit — the grant syncPermitCtx mints with
// confine-to-workspace off — because the door refuses a context that carries no permit at all.
func unfencedPermitCtx() context.Context {
	return domain.WithSubprocessPermit(context.Background(), domain.SubprocessPermit{})
}

// TestRunHookSubprocessSpawnsOnlyUnderAPermit pins the permit contract at the door a hook spawns
// through (domain.SubprocessPermitFromContext): a context nobody granted a permit on is refused
// with an error naming the missing permit and NO child is started — the canary is a marker file
// the command would have created — while a present permit carrying no Confinement is the unfenced
// grant, not a refusal, and the same command runs.
func TestRunHookSubprocessSpawnsOnlyUnderAPermit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the permit check it pins is platform-independent")
	}
	t.Parallel()

	cases := []struct {
		name      string
		ctx       context.Context
		wantSpawn bool
	}{
		{name: "no permit is refused", ctx: context.Background(), wantSpawn: false},
		{name: "a permit with no confinement spawns unfenced", ctx: unfencedPermitCtx(), wantSpawn: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, ok := domain.ConfinementFromContext(tc.ctx); ok {
				t.Fatalf("test context carries a Confinement handle; the case must run unfenced")
			}
			marker := filepath.Join(t.TempDir(), "spawned")

			out, err := RunHookSubprocess(
				tc.ctx,
				[]string{"/bin/sh", "-c", `: > "$1" && printf ran`, "sh", marker},
				"",
				t.TempDir(),
				nil,
				nil,
				30*time.Second,
				"",
			)

			_, statErr := os.Stat(marker)
			spawned := statErr == nil
			if spawned != tc.wantSpawn {
				t.Errorf("child spawned = %v, want %v (err = %v)", spawned, tc.wantSpawn, err)
			}
			if !tc.wantSpawn {
				if !errors.Is(err, errNoSubprocessPermit) {
					t.Fatalf("err = %v, want errNoSubprocessPermit", err)
				}
				if !strings.Contains(err.Error(), "subprocess permit") {
					t.Errorf("err = %v, want it to name the missing subprocess permit", err)
				}
				if out != "" {
					t.Errorf("stdout = %q, want it empty on a refusal", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("RunHookSubprocess: %v", err)
			}
			if out != "ran" {
				t.Errorf("stdout = %q, want %q", out, "ran")
			}
		})
	}
}

// TestRunHookSubprocessScrubsApogeeCredentials pins the reason the exported door exists at all: a
// hook that spawns must not hand apogee's own key to the child. The check is made from INSIDE the
// process — what the child can actually read — rather than off the spec, and the control variable
// proves the scrub is a subtraction rather than an empty environment.
func TestRunHookSubprocessScrubsApogeeCredentials(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the scrub it pins is platform-independent")
	}
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_API_KEY", "sk-secret-value")
	t.Setenv("APOGEE_TEST_ENDPOINT", "http://192.0.2.1:1111")

	out, err := RunHookSubprocess(
		unfencedPermitCtx(),
		[]string{"/bin/sh", "-c", `printf 'key=[%s] endpoint=[%s]' "$APOGEE_API_KEY" "$APOGEE_TEST_ENDPOINT"`},
		"",
		t.TempDir(),
		nil,
		nil,
		30*time.Second,
		"",
	)
	if err != nil {
		t.Fatalf("RunHookSubprocess: %v", err)
	}
	if want := "key=[] endpoint=[http://192.0.2.1:1111]"; out != want {
		t.Errorf("child saw %q, want %q — apogee's key must not reach a hook's subprocess", out, want)
	}
}

// TestRunHookSubprocessScrubsTheConfiguredSecretNames pins the other half of the door's scrub: the
// operator-declared `api-key-env:` names (ADR 0047) the caller hands in are dropped from a hook's
// child too, so a formatter spawned by autofix sees exactly what a terminal command sees. Before
// the door took them, a hook's child inherited the operator's key while the execution tools' did
// not. Read from INSIDE the child, with two controls: apogee's own key still goes (the fixed half
// is not replaced by the configured one) and an ordinary variable still arrives (it is a
// subtraction, not an allowlist).
func TestRunHookSubprocessScrubsTheConfiguredSecretNames(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the scrub it pins is platform-independent")
	}
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_API_KEY", "sk-secret-value")
	t.Setenv("APOGEE_TEST_PROVIDER_KEY", "sk-configured-value")
	t.Setenv("APOGEE_TEST_ENDPOINT", "http://192.0.2.1:1111")

	// The configured spelling differs in case from the exported one, as it may in a config file.
	out, err := RunHookSubprocess(
		unfencedPermitCtx(),
		[]string{"/bin/sh", "-c", `printf 'own=[%s] configured=[%s] endpoint=[%s]' "$APOGEE_API_KEY" "$APOGEE_TEST_PROVIDER_KEY" "$APOGEE_TEST_ENDPOINT"`},
		"",
		t.TempDir(),
		[]string{"apogee_test_provider_key"},
		nil,
		30*time.Second,
		"",
	)
	if err != nil {
		t.Fatalf("RunHookSubprocess: %v", err)
	}
	if want := "own=[] configured=[] endpoint=[http://192.0.2.1:1111]"; out != want {
		t.Errorf("child saw %q, want %q — an operator-declared key must not reach a hook's subprocess", out, want)
	}
}

// TestRunHookSubprocessReturnsStdoutAloneAndFeedsStdin pins the payload contract the execution
// tools do NOT have: the caller reads the child's stdout as data, so a diagnostic must never be
// spliced into it. Interleaving here would put the warning line into the file autofix writes back.
func TestRunHookSubprocessReturnsStdoutAloneAndFeedsStdin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the stream split it pins is platform-independent")
	}
	t.Parallel()

	out, err := RunHookSubprocess(
		unfencedPermitCtx(),
		[]string{"/bin/sh", "-c", `echo "warning: noisy formatter" >&2; cat`},
		"",
		t.TempDir(),
		nil,
		nil,
		30*time.Second,
		"payload\n",
	)
	if err != nil {
		t.Fatalf("RunHookSubprocess: %v", err)
	}
	if out != "payload\n" {
		t.Errorf("stdout = %q, want the stdin payload alone — stderr must not be interleaved into it", out)
	}
}

// TestRunHookSubprocessFailsOnANonZeroExit pins that a caller reading stdout as data gets ONE
// failure signal: a clean non-zero exit is a normal result to an execution tool (the model reads
// the code) but is "no usable output" here, and the diagnostics say which command complained.
func TestRunHookSubprocessFailsOnANonZeroExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the exit handling it pins is platform-independent")
	}
	t.Parallel()

	out, err := RunHookSubprocess(
		unfencedPermitCtx(),
		[]string{"/bin/sh", "-c", `echo "cannot parse input" >&2; exit 3`},
		"",
		t.TempDir(),
		nil,
		nil,
		30*time.Second,
		"",
	)
	if err == nil {
		t.Fatalf("RunHookSubprocess err = nil, want a non-zero exit reported as an error (out = %q)", out)
	}
	if out != "" {
		t.Errorf("stdout = %q, want it empty on a failed run", out)
	}
	if !strings.Contains(err.Error(), "cannot parse input") {
		t.Errorf("err = %v, want the command's diagnostics quoted", err)
	}
}

// TestConfinementDenialLabelsNameTheWritableRoots pins what the two fence labels now tell the
// model: that the sandbox refused an operation — never which one, since a denied `ps` is no
// write — followed by the sandbox's rules, the roots it MAY write to named by path among them.
// A box with a scratch dir beside the workspace names both, in that order, in exactly the
// ratified wording; a box with the workspace alone stops there rather than trailing an empty
// "and"; and a box naming nothing keeps the abstract wording rather than pointing at "".
func TestConfinementDenialLabelsNameTheWritableRoots(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		box        domain.ConfinementBox
		want       []string
		wantNoAnd  bool
		wantLikely string
		wantStop   string
	}{
		{
			name: "workspace and scratch",
			box:  domain.ConfinementBox{WorkspaceRoot: "/ws", WritablePaths: []string{"/home/u/.apogee/scratch/s1"}},
			want: []string{"the workspace /ws", "/home/u/.apogee/scratch/s1"},
			wantLikely: "[likely blocked by workspace confinement: the sandbox refused an operation; it allows" +
				" writes only inside the workspace /ws and /home/u/.apogee/scratch/s1;" +
				" setuid programs run without their privileges]",
			wantStop: "[blocked by workspace confinement: an operation was denied, so the command was stopped;" +
				" the sandbox allows writes only inside the workspace /ws and /home/u/.apogee/scratch/s1;" +
				" setuid programs run without their privileges]",
		},
		{
			name:      "workspace alone",
			box:       domain.ConfinementBox{WorkspaceRoot: "/ws"},
			want:      []string{"the workspace /ws"},
			wantNoAnd: true,
		},
		{
			name:      "no roots at all",
			box:       domain.ConfinementBox{},
			want:      []string{"the workspace and the session scratch dir"},
			wantNoAnd: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			labels := map[string]string{
				"likely": confinementDenialLabel(tc.box),
				"stop":   confinementDenialStopLabel(tc.box),
			}
			for kind, label := range labels {
				for _, want := range tc.want {
					if !strings.Contains(label, want) {
						t.Errorf("%s label = %q, want it to name %q", kind, label, want)
					}
				}
				if tc.wantNoAnd && strings.Contains(label, " and ") {
					t.Errorf("%s label = %q, want no \" and \" tail when the box names one root", kind, label)
				}
				if !strings.HasPrefix(label, "[") || !strings.HasSuffix(label, "]") {
					t.Errorf("%s label = %q, want it bracketed like every other result marker", kind, label)
				}
				if strings.Contains(label, "writes are allowed only inside") {
					t.Errorf("%s label = %q, want no leading claim that a write was blocked", kind, label)
				}
			}
			if tc.wantLikely != "" && labels["likely"] != tc.wantLikely {
				t.Errorf("likely label = %q, want %q", labels["likely"], tc.wantLikely)
			}
			if tc.wantStop != "" && labels["stop"] != tc.wantStop {
				t.Errorf("stop label = %q, want %q", labels["stop"], tc.wantStop)
			}
			if !strings.Contains(labels["likely"], "the sandbox refused an operation") {
				t.Errorf("likely label = %q, want it to name no particular operation", labels["likely"])
			}
			if !strings.Contains(labels["likely"], "likely blocked by workspace confinement") {
				t.Errorf("likely label = %q, want it to stay the hedged wording", labels["likely"])
			}
			if !strings.Contains(labels["stop"], "the command was stopped") {
				t.Errorf("stop label = %q, want it to stay the definitive wording", labels["stop"])
			}
		})
	}
}

// TestRunHookSubprocessRefusesAProgramInsideTheWorkspace pins the funnel's own fence: the door
// resolves argv[0] itself, so a hook handing it a program that lands inside the workspace is
// refused rather than spawned — even though the caller (autofix) fenced the same path once at
// construction. The construction probe answered before the run; what is on disk at that path may
// have been rewritten since, and this is the check that reads it at spawn time.
func TestRunHookSubprocessRefusesAProgramInsideTheWorkspace(t *testing.T) {
	t.Parallel()

	// tempRoot, not t.TempDir(): the refusal names the real-path-resolved program, which never
	// carries an 8.3 temp spelling. On Windows the look only finds a program with an executable
	// extension.
	root := tempRoot(t)
	rel := "node_modules/.bin/formatter"
	if runtime.GOOS == "windows" {
		rel += ".exe"
	}
	planted := plantExecutable(t, root, rel)

	out, err := RunHookSubprocess(
		unfencedPermitCtx(),
		[]string{planted, "--quiet"},
		"",
		root,
		nil,
		nil,
		30*time.Second,
		"",
	)
	if !errors.Is(err, security.ErrExecFromWritablePath) {
		t.Fatalf("err = %v, want it to wrap security.ErrExecFromWritablePath (out = %q)", err, out)
	}
	if !strings.Contains(err.Error(), planted) {
		t.Errorf("err = %v, want it to name the resolved program %q", err, planted)
	}
	if out != "" {
		t.Errorf("stdout = %q, want it empty — nothing may be spawned on a refusal", out)
	}
}

// TestRunHookSubprocessAdmitsAPinnedProjectProgram pins the admit option an adopted repo reaction
// spawns under (ADR 0104 §4): a relative `./scripts/fmt.sh` resolves against the Project root, not
// apogee's own working directory, and runs although it lies inside the workspace, because it is a
// pinned program; an unpinned script beside it and a bare name a PATH entry inside the root answers
// stay refused, since only a resolved program equal to a pinned path is admitted.
func TestRunHookSubprocessAdmitsAPinnedProjectProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell scripts; the admission it pins is platform-independent")
	}

	root := t.TempDir()
	pinned := filepath.Join(root, "scripts", "fmt.sh")
	if err := os.MkdirAll(filepath.Dir(pinned), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(pinned, []byte("#!/bin/sh\nprintf formatted\n"), 0o755); err != nil {
		t.Fatalf("write the pinned script: %v", err)
	}
	plantExecutable(t, root, "scripts/other.sh")
	onPath := plantExecutable(t, root, "bin/lint")
	t.Setenv("PATH", filepath.Dir(onPath)+string(os.PathListSeparator)+os.Getenv("PATH"))
	admit := AdmitProjectPrograms(root, []string{pinned, onPath + ".unrelated"})

	cases := []struct {
		name      string
		argv0     string
		wantOut   string
		wantFence bool
	}{
		{name: "a relative pinned program runs", argv0: "./scripts/fmt.sh", wantOut: "formatted"},
		{name: "an unpinned script beside it is refused", argv0: "./scripts/other.sh", wantFence: true},
		{name: "an unpinned PATH hit inside the root is refused", argv0: "lint", wantFence: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := RunHookSubprocess(unfencedPermitCtx(), []string{tc.argv0}, root, root,
				nil, nil, 30*time.Second, "", admit)

			if tc.wantFence {
				if !errors.Is(err, security.ErrExecFromWritablePath) {
					t.Fatalf("err = %v, want the workspace fence's refusal (out = %q)", err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("RunHookSubprocess: %v", err)
			}
			if out != tc.wantOut {
				t.Errorf("stdout = %q, want %q", out, tc.wantOut)
			}
		})
	}
}

// TestRunHookSubprocessResolvesABareProgramNameToAnAbsolutePath pins the other half of the door's
// resolution: a bare name on PATH is looked up and argv[0] becomes the absolute program, so the
// child is never started from a name the OS would re-resolve against its own environment. The
// canary is the child's own $0 — it reports the argv[0] it was actually started with, which
// against unresolved wiring reads back as the bare "sh".
func TestRunHookSubprocessResolvesABareProgramNameToAnAbsolutePath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the resolution it pins is platform-independent")
	}
	t.Parallel()

	want, err := exec.LookPath("sh")
	if err != nil {
		t.Skipf("no sh on PATH: %v", err)
	}

	out, err := RunHookSubprocess(
		unfencedPermitCtx(),
		[]string{"sh", "-c", `printf %s "$0"`},
		"",
		t.TempDir(),
		nil,
		nil,
		30*time.Second,
		"",
	)
	if err != nil {
		t.Fatalf("RunHookSubprocess: %v", err)
	}
	if !filepath.IsAbs(out) {
		t.Errorf("child argv[0] = %q, want an absolute program path", out)
	}
	if out != want {
		t.Errorf("child argv[0] = %q, want the looked-up program %q", out, want)
	}
}

// TestRunHookSubprocessAppendsTheCallersExtraEnv pins the door's extraEnv route: the caller's own
// "KEY=value" entries reach the child, and they are appended AFTER the scrub, so a name the caller
// sets wins over the same name inherited from apogee's own environment. It is what carries the
// headline facts a fired reaction's one-line script reads instead of parsing the document on stdin.
func TestRunHookSubprocessAppendsTheCallersExtraEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the env route it pins is platform-independent")
	}
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_REACTION_EVENT", "inherited-and-overridden")

	out, err := RunHookSubprocess(
		unfencedPermitCtx(),
		[]string{"/bin/sh", "-c", `printf 'event=[%s] name=[%s]' "$APOGEE_REACTION_EVENT" "$APOGEE_REACTION_NAME"`},
		"",
		t.TempDir(),
		nil,
		[]string{"APOGEE_REACTION_EVENT=file-changed", "APOGEE_REACTION_NAME=watcher"},
		30*time.Second,
		"",
	)
	if err != nil {
		t.Fatalf("RunHookSubprocess: %v", err)
	}
	if want := "event=[file-changed] name=[watcher]"; out != want {
		t.Errorf("child saw %q, want %q — the caller's extras are appended last and win", out, want)
	}
}

// TestExecToolsWorkdirSchemaDescriptionIsTheSharedConstant pins that the three execution tools
// taking a `workdir` tell the model the one workdir rule (ADR 0114) in the one wording:
// workdirDescription, spliced into each schema rather than restated by hand.
func TestExecToolsWorkdirSchemaDescriptionIsTheSharedConstant(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	for _, tool := range []domain.Tool{NewTerminal(root, nil), NewConsoleOpen(root, nil), NewPythonExec(root, nil)} {
		var schema struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(tool.Schema(), &schema); err != nil {
			t.Fatalf("%s schema is not valid JSON: %v", tool.Name(), err)
		}
		if got := schema.Properties["workdir"].Description; got != workdirDescription {
			t.Errorf("%s workdir description = %q, want workdirDescription %q", tool.Name(), got, workdirDescription)
		}
	}
}

// workdirFenceTool is one execution tool under TestExecToolsWorkdirFollowsTheFence: built on a
// host that records the working directory of every spawn instead of starting anything.
type workdirFenceTool struct {
	name string
	// build returns the tool rooted at root on a host whose spawns append their Dir to dirs.
	build func(root string, dirs *[]string) domain.Tool
	// call is the tool's call with the given workdir.
	call func(workdir string) domain.ToolCall
}

// workdirFenceTools lists the three execution tools that share the workdir rule (ADR 0114 decision
// 2), each with a recording host: terminal and python_exec record through run (python_exec's
// version probe answered, never recorded), console_open through openConsole, which then fails so
// no Console is left running.
func workdirFenceTools() []workdirFenceTool {
	return []workdirFenceTool{
		{
			name: "terminal",
			build: func(root string, dirs *[]string) domain.Tool {
				h := defaultExecHost()
				h.run = func(_ context.Context, spec subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
					*dirs = append(*dirs, spec.Dir)
					return subprocess.SubprocessResult{}, nil
				}
				return newTerminal(root, nil, h)
			},
			call: func(workdir string) domain.ToolCall {
				return domain.ToolCall{ID: "c1", Tool: "terminal", Arguments: []byte(fmt.Sprintf(`{"command":"pwd","workdir":%q}`, workdir))}
			},
		},
		{
			name: "console_open",
			build: func(root string, dirs *[]string) domain.Tool {
				h := defaultExecHost()
				h.openConsole = func(_ *console.Registry, spec console.OpenSpec) (*console.Console, error) {
					*dirs = append(*dirs, spec.Dir)
					return nil, errors.New("recorded, not opened")
				}
				return newConsoleOpen(root, nil, h)
			},
			call: func(workdir string) domain.ToolCall {
				return domain.ToolCall{ID: "c1", Tool: "console_open", Arguments: []byte(fmt.Sprintf(`{"command":"pwd","workdir":%q}`, workdir))}
			},
		},
		{
			name: "python_exec",
			build: func(root string, dirs *[]string) domain.Tool {
				h := fakeLookHost(true, hostAbs("/usr/bin/python3"))
				h.run = func(_ context.Context, spec subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
					*dirs = append(*dirs, spec.Dir)
					return subprocess.SubprocessResult{}, nil
				}
				return newPythonExec(root, nil, withFakePythonVersion(h, 3, 12, true))
			},
			call: func(workdir string) domain.ToolCall {
				return domain.ToolCall{ID: "c1", Tool: "python_exec", Arguments: []byte(fmt.Sprintf(`{"code":"pass","workdir":%q}`, workdir))}
			},
		},
	}
}

// TestExecToolsWorkdirFollowsTheFence pins ADR 0114's rule on each execution tool: with no
// Confinement handle on the call's ctx a sibling `workdir` ("../sib") runs there, and with one the
// same call is refused — the ErrPathEscape sentence first, then the clause saying the call runs
// confined — before anything is spawned.
func TestExecToolsWorkdirFollowsTheFence(t *testing.T) {
	t.Parallel()

	for _, tc := range workdirFenceTools() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := tempRoot(t)
			root := filepath.Join(base, "ws")
			sib := filepath.Join(base, "sib")
			for _, dir := range []string{root, sib} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatalf("setup: %v", err)
				}
			}
			ctx, _ := consoleTestCtx(t)

			var dirs []string
			if _, err := tc.build(root, &dirs).Execute(ctx, tc.call("../sib")); err != nil {
				t.Fatalf("unconfined Execute err = %v", err)
			}
			if !slices.Equal(dirs, []string{sib}) {
				t.Errorf("unconfined run spawned in %q, want once in the sibling %q", dirs, sib)
			}

			var confinedDirs []string
			confined := domain.WithConfinement(ctx, domain.Confinement{
				Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
				Box:      domain.ConfinementBox{WorkspaceRoot: root},
			})
			res, err := tc.build(root, &confinedDirs).Execute(confined, tc.call("../sib"))
			if err != nil {
				t.Fatalf("confined Execute err = %v", err)
			}
			if !res.IsError || !strings.HasPrefix(res.Content, security.ErrPathEscape.Error()) ||
				!strings.Contains(res.Content, confinedWorkdirClause) {
				t.Errorf("confined result = %q (isError=%v), want the ErrPathEscape sentence then the confined clause", res.Content, res.IsError)
			}
			if len(confinedDirs) != 0 {
				t.Errorf("confined call spawned in %q, want nothing spawned", confinedDirs)
			}
		})
	}
}

// lastEnvValue returns the value of the last key entry in env, as os/exec resolves a duplicate.
func lastEnvValue(env []string, key string) (string, bool) {
	value, present := "", false
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, key+"="); ok {
			value, present = v, true
		}
	}
	return value, present
}

// wantBuiltInGitPairs is the config a built-in-rule line must carry, in order: the
// gitconfigkeys neutralisers of EveryCall and NetworkCall, then the three settings that keep a
// fetch from starting other work.
func wantBuiltInGitPairs(t *testing.T) []gitconfigkeys.ConfigPair {
	t.Helper()
	pairs := gitconfigkeys.ConfigPairsFromArgs(slices.Concat(
		gitconfigkeys.NeutraliserArgs(gitconfigkeys.EveryCall),
		gitconfigkeys.NeutraliserArgs(gitconfigkeys.NetworkCall),
	))
	return append(pairs,
		gitconfigkeys.ConfigPair{Key: "gc.auto", Value: "0"},
		gitconfigkeys.ConfigPair{Key: "maintenance.auto", Value: "false"},
		gitconfigkeys.ConfigPair{Key: "fetch.recurseSubmodules", Value: "false"},
	)
}

// TestBuiltInGitEnv pins the command-scope config a line a built-in rule answered runs with:
// every neutraliser pair, core.hooksPath= first, then gc.auto, maintenance.auto and
// fetch.recurseSubmodules, numbered after the pairs the inherited environment already carries,
// which stay as they are, with the count raised to cover both. A bogus inherited count leaves the
// environment alone, since every git the line starts fails on it.
func TestBuiltInGitEnv(t *testing.T) {
	t.Parallel()

	inherited := []string{"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=Operator",
		"GIT_CONFIG_KEY_1=color.ui", "GIT_CONFIG_VALUE_1=never"}
	cases := []struct {
		name       string
		env        []string
		firstIndex int
	}{
		{name: "no inherited pairs", env: []string{"PATH=/usr/bin"}, firstIndex: 0},
		{name: "two inherited pairs", env: append([]string{"PATH=/usr/bin"}, inherited...), firstIndex: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			want := wantBuiltInGitPairs(t)

			got := builtInGitEnv(tc.env)

			if !slices.Equal(got[:len(tc.env)], tc.env) {
				t.Errorf("builtInGitEnv changed the inherited entries: got %q, want %q first", got, tc.env)
			}
			if count, _ := lastEnvValue(got, "GIT_CONFIG_COUNT"); count != strconv.Itoa(tc.firstIndex+len(want)) {
				t.Errorf("GIT_CONFIG_COUNT = %q, want %d", count, tc.firstIndex+len(want))
			}
			if want[0] != (gitconfigkeys.ConfigPair{Key: "core.hooksPath", Value: ""}) {
				t.Errorf("first pair = %+v, want core.hooksPath= first", want[0])
			}
			for offset, pair := range want {
				index := strconv.Itoa(tc.firstIndex + offset)
				key, _ := lastEnvValue(got, "GIT_CONFIG_KEY_"+index)
				value, hasValue := lastEnvValue(got, "GIT_CONFIG_VALUE_"+index)
				if key != pair.Key || !hasValue || value != pair.Value {
					t.Errorf("pair %s = %q=%q (value set %v), want %q=%q", index, key, value, hasValue, pair.Key, pair.Value)
				}
			}
		})
	}

	t.Run("bogus inherited count", func(t *testing.T) {
		t.Parallel()
		env := []string{"PATH=/usr/bin", "GIT_CONFIG_COUNT=-1"}

		got := builtInGitEnv(env)

		if !slices.Equal(got, env) {
			t.Errorf("builtInGitEnv(%q) = %q, want it unchanged", env, got)
		}
	})
}

// TestTerminal_BuiltInGitEnvOnlyForABuiltInRule pins who gets the git neutralisers: a line a
// built-in rule answered carries GIT_CONFIG_COUNT in its spec, while a line a user or project rule
// answered, or a human approved, inherits git's config untouched.
func TestTerminal_BuiltInGitEnvOnlyForABuiltInRule(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("GIT_CONFIG_COUNT", "")

	cases := []struct {
		name        string
		ctx         context.Context
		wantPresent bool
	}{
		{name: "built-in rule answered", ctx: domain.WithBuiltInRuleAnswered(domain.WithRuleAnswered(context.Background())), wantPresent: true},
		{name: "user rule answered", ctx: domain.WithRuleAnswered(context.Background()), wantPresent: false},
		{name: "human approved", ctx: context.Background(), wantPresent: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, captured := capturedRunHost(t)

			if _, err := newTerminal(t.TempDir(), nil, h).Execute(tc.ctx, terminalCall("c1", "git fetch")); err != nil {
				t.Fatalf("Execute err = %v, want nil", err)
			}

			if count, _ := lastEnvValue(captured.Env, "GIT_CONFIG_COUNT"); (count != "") != tc.wantPresent {
				t.Errorf("GIT_CONFIG_COUNT = %q, want it set %v", count, tc.wantPresent)
			}
		})
	}
}

// TestTerminal_BuiltInGitFetchSkipsRepositoryHooks runs a real `git fetch` from a local bare
// remote in a repository with an executable reference-transaction hook, which git fires on the
// remote-tracking ref the fetch writes. Answered by a built-in rule, the hook never runs; answered
// by a user rule, it does — the control that proves the fixture would catch a hook that ran.
func TestTerminal_BuiltInGitFetchSkipsRepositoryHooks(t *testing.T) {
	// Not parallel: t.Setenv.
	if runtime.GOOS == "windows" {
		t.Skip("POSIX hook script; the neutraliser config itself is pinned by TestBuiltInGitEnv")
	}
	emptyGlobal := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(emptyGlobal, nil, 0o600); err != nil {
		t.Fatalf("write empty global config: %v", err)
	}
	// The operator's own git config must not decide whether the hook runs.
	t.Setenv("GIT_CONFIG_GLOBAL", emptyGlobal)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "")

	cases := []struct {
		name        string
		ctx         context.Context
		wantHookRan bool
	}{
		{name: "built-in rule answered", ctx: domain.WithBuiltInRuleAnswered(domain.WithRuleAnswered(context.Background())), wantHookRan: false},
		{name: "user rule answered", ctx: domain.WithRuleAnswered(context.Background()), wantHookRan: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, runIn := gitRepoWithBareRemote(t, "origin")
			// Drop the tracking ref the push wrote, so the fetch has a ref to update.
			runIn("update-ref", "-d", "refs/remotes/origin/main")
			marker := filepath.Join(t.TempDir(), "hook-ran")
			hook := filepath.Join(root, ".git", "hooks", "reference-transaction")
			script := "#!/bin/sh\necho ran >> '" + marker + "'\n"
			if err := os.WriteFile(hook, []byte(script), 0o700); err != nil {
				t.Fatalf("write hook: %v", err)
			}

			res, err := newTerminal(root, nil, defaultExecHost()).Execute(tc.ctx, terminalCall("c1", "git fetch -q origin"))
			if err != nil || res.IsError {
				t.Fatalf("Execute = %q, err %v; want a clean fetch", res.Content, err)
			}

			// Fails the test unless the fetch wrote the ref the hook fires on.
			gitOutputInRepo(t, root, "rev-parse", "--verify", "refs/remotes/origin/main")
			if _, statErr := os.Stat(marker); (statErr == nil) != tc.wantHookRan {
				t.Errorf("hook ran = %v, want %v", statErr == nil, tc.wantHookRan)
			}
		})
	}
}
