package subprocess

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/testtime"
)

// fakeConfiner is a caps-injected Confiner for the core's own tests. It records each Confine
// call; when unavailable it returns ErrConfinementUnavailable so the demote path is exercisable.
// Its no-op Confine leaves cmd as the real subprocess so a confined run still executes /bin/sh in
// these hermetic tests (the dev host has no landlock, contract §6). onConfine, when set, sees
// the box at the moment Confine is asked — what a backend that prepares the disk would find.
type fakeConfiner struct {
	caps        domain.ConfinementCaps
	unavailable bool
	onConfine   func(domain.ConfinementBox)

	mu       sync.Mutex
	confined int
}

func (c *fakeConfiner) Capabilities() domain.ConfinementCaps { return c.caps }

func (c *fakeConfiner) Confine(_ context.Context, box domain.ConfinementBox, _ *exec.Cmd) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.onConfine != nil {
		c.onConfine(box)
	}
	if c.unavailable {
		return fmt.Errorf("%w: fake", domain.ErrConfinementUnavailable)
	}
	c.confined++
	return nil
}

// TestRunSubprocessNilConfinerFailsClosed pins the §2.2 posture on the one handle shape the
// confine guard used to wave through: a Confinement installed with no Confiner behind it. That
// is broken wiring, not permission to run free — it must surface as ErrConfinementUnavailable,
// which dispatch turns into the truthful demote to Approval, and the command must never run.
func TestRunSubprocessNilConfinerFailsClosed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the guard it pins is platform-independent")
	}
	t.Parallel()

	// The canary is a file the command would create: its absence is the proof that nothing
	// ran, which an error alone cannot give.
	canary := filepath.Join(t.TempDir(), "ran")
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: nil,
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})

	_, err := RunSubprocess(ctx, SubprocessSpec{
		Argv: []string{"/bin/sh", "-c", fmt.Sprintf("touch %s", strconv.Quote(canary))},
	})
	if !errors.Is(err, domain.ErrConfinementUnavailable) {
		t.Fatalf("RunSubprocess err = %v, want ErrConfinementUnavailable (a handle with no Confiner must fail closed)", err)
	}
	if _, statErr := os.Stat(canary); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("stat %s = %v, want not-exist — the command must not have run unconfined", canary, statErr)
	}
}

// TestConfinementHandoff pins the one handoff rule both spawners read a handle through: no
// handle is an unconfined run with nothing to prepare, so nothing joins its environment; a handle
// with no Confiner is refused closed; a live handle yields a hook that confines the cmd and then
// adds the empty askpass entries, any Git Credential Manager override and the scratch seed, in
// that order, on top of the cmd's own environment — the order the console and the funnel both
// depend on.
func TestConfinementHandoff(t *testing.T) {
	t.Parallel()

	t.Run("absent handle is unconfined", func(t *testing.T) {
		t.Parallel()
		prepare, confined, box, err := ConfinementHandoff(context.Background(), "sh")
		if err != nil || prepare != nil || confined || box != nil {
			t.Fatalf("ConfinementHandoff() = (prepare nil=%v, %v, %v, %v), want (nil, false, nil, nil)", prepare == nil, confined, box, err)
		}
	})

	t.Run("nil Confiner fails closed", func(t *testing.T) {
		t.Parallel()
		ctx := domain.WithConfinement(context.Background(), domain.Confinement{
			Box: domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
		})
		prepare, confined, box, err := ConfinementHandoff(ctx, "sh")
		if !errors.Is(err, domain.ErrConfinementUnavailable) {
			t.Fatalf("err = %v, want ErrConfinementUnavailable", err)
		}
		if want := "confine sh: "; !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), ": the installed handle carries no Confiner") {
			t.Errorf("err = %q, want the %q … \"carries no Confiner\" sentence", err, want)
		}
		if prepare != nil || confined || box != nil {
			t.Errorf("a refused handoff must yield nothing to prepare (prepare nil=%v, %v, %v)", prepare == nil, confined, box)
		}
	})

	t.Run("live handle confines then seeds", func(t *testing.T) {
		t.Parallel()
		scratch := filepath.Join(t.TempDir(), "scratch")
		confiner := &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}}
		want := domain.ConfinementBox{WorkspaceRoot: t.TempDir(), ScratchDir: scratch}
		ctx := domain.WithConfinement(context.Background(), domain.Confinement{Confiner: confiner, Box: want})

		prepare, confined, box, err := ConfinementHandoff(ctx, "sh")

		if err != nil {
			t.Fatalf("ConfinementHandoff err = %v, want nil", err)
		}
		if !confined || box == nil || !reflect.DeepEqual(*box, want) {
			t.Fatalf("confined=%v box=%v, want true and %v", confined, box, want)
		}
		cmd := exec.Command("sh")
		cmd.Env = []string{"PATH=/usr/bin", "TMPDIR=/host/tmp"}
		if _, err := prepare(cmd); err != nil {
			t.Fatalf("prepare err = %v, want nil", err)
		}
		if confiner.confined != 1 {
			t.Errorf("Confine called %d times, want 1", confiner.confined)
		}
		seeded := "TMPDIR=" + filepath.Join(scratch, "tmp")
		seedStart := len(cmd.Env) - len(scratchEnvEntries)
		if seedStart < 3 || cmd.Env[0] != "PATH=/usr/bin" || cmd.Env[seedStart] != seeded {
			t.Errorf("cmd.Env = %q, want the caller's entries first and %q leading the seed, last", cmd.Env, seeded)
		}
		if seedStart >= 3 && !slices.Contains(cmd.Env[:seedStart], "GIT_ASKPASS=") {
			t.Errorf("cmd.Env = %q, want the empty askpass entries ahead of the seed", cmd.Env)
		}
		if info, err := os.Stat(filepath.Join(scratch, "tmp")); err != nil || !info.IsDir() {
			t.Errorf("scratch/tmp was not created by the hook: %v", err)
		}
	})

	// The Windows backend labels the box's writable roots Low by walking what exists when Confine
	// runs, with a label that does not inherit, so a scratch subdirectory created after Confine
	// stays Medium and the Low child is refused a write in its own TMPDIR and GOCACHE. Every dir
	// the seed names has to be on disk by the time the backend is asked.
	t.Run("seeded dirs exist before Confine", func(t *testing.T) {
		t.Parallel()
		scratch := filepath.Join(t.TempDir(), "scratch")
		var missing []string
		confiner := &fakeConfiner{
			caps: domain.ConfinementCaps{FSWrite: true},
			onConfine: func(box domain.ConfinementBox) {
				seen := make(map[string]bool, len(scratchEnvEntries))
				for _, entry := range scratchEnvEntries {
					dir := filepath.Join(box.ScratchDir, entry.subdir)
					if seen[dir] {
						continue
					}
					seen[dir] = true
					if info, err := os.Stat(dir); err != nil || !info.IsDir() {
						missing = append(missing, dir)
					}
				}
			},
		}
		ctx := domain.WithConfinement(context.Background(), domain.Confinement{
			Confiner: confiner,
			Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir(), ScratchDir: scratch},
		})
		prepare, _, _, err := ConfinementHandoff(ctx, "sh")
		if err != nil {
			t.Fatalf("ConfinementHandoff err = %v, want nil", err)
		}

		if _, err := prepare(exec.Command("sh")); err != nil {
			t.Fatalf("prepare err = %v, want nil", err)
		}

		if confiner.confined != 1 {
			t.Fatalf("Confine called %d times, want 1", confiner.confined)
		}
		if len(missing) > 0 {
			t.Errorf("Confine ran before the scratch seed created %q; a labelling backend would "+
				"leave them unwritable to the confined child", missing)
		}
	})

	t.Run("backend refusal propagates through the hook", func(t *testing.T) {
		t.Parallel()
		ctx := domain.WithConfinement(context.Background(), domain.Confinement{
			Confiner: &fakeConfiner{unavailable: true},
			Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
		})
		prepare, _, _, err := ConfinementHandoff(ctx, "sh")
		if err != nil {
			t.Fatalf("ConfinementHandoff err = %v, want nil — the backend is only asked inside the hook", err)
		}
		if _, err := prepare(exec.Command("sh")); !errors.Is(err, domain.ErrConfinementUnavailable) {
			t.Errorf("prepare err = %v, want ErrConfinementUnavailable", err)
		}
	})

	// The Git Credential Manager override joins the child's environment AHEAD of the scratch seed,
	// so the seed stays last; the helpers are read host-side, from the cmd as the spawner built it
	// and on a ctx that no longer carries the handle.
	t.Run("credential override goes ahead of the seed", func(t *testing.T) {
		t.Parallel()
		scratch := filepath.Join(t.TempDir(), "scratch")
		reader := &stubGitConfigReader{output: "credential.helper\nmanager\x00credential.helper\nstore\x00"}
		ctx := domain.WithConfinement(context.Background(), domain.Confinement{
			Confiner:      &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
			Box:           domain.ConfinementBox{WorkspaceRoot: t.TempDir(), ScratchDir: scratch},
			ReadGitConfig: reader.read,
		})
		prepare, _, _, err := ConfinementHandoff(ctx, "sh")
		if err != nil {
			t.Fatalf("ConfinementHandoff err = %v, want nil", err)
		}
		callerEnv := []string{"PATH=/usr/bin", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=op"}
		cmd := exec.Command("sh")
		cmd.Dir = t.TempDir()
		cmd.Env = slices.Clone(callerEnv)
		// The child's env as os/exec reports it: on Windows that adds SYSTEMROOT to the caller's.
		childEnv := cmd.Environ()

		overrideApplied, err := prepare(cmd)

		if err != nil {
			t.Fatalf("prepare err = %v, want nil", err)
		}
		if !overrideApplied {
			t.Error("prepare reported no override for a config naming Git Credential Manager")
		}
		if reader.dir != cmd.Dir || !slices.Equal(reader.environ, childEnv) || reader.sawHandle {
			t.Errorf("reader saw dir %q, env %q, handle %v; want the child's dir %q, its env %q and no handle",
				reader.dir, reader.environ, reader.sawHandle, cmd.Dir, childEnv)
		}
		askpass := []string{"GIT_ASKPASS=", "SSH_ASKPASS="}
		override := []string{
			"GIT_CONFIG_KEY_1=credential.helper", "GIT_CONFIG_VALUE_1=",
			"GIT_CONFIG_KEY_2=credential.helper", "GIT_CONFIG_VALUE_2=store",
			"GIT_CONFIG_COUNT=3", "GIT_TERMINAL_PROMPT=0",
		}
		want := slices.Concat(childEnv, askpass, override, []string{"TMPDIR=" + filepath.Join(scratch, "tmp")})
		wantLength := len(childEnv) + len(askpass) + len(override) + len(scratchEnvEntries)
		if len(cmd.Env) != wantLength || !slices.Equal(cmd.Env[:len(want)], want) {
			t.Errorf("cmd.Env = %q, want the caller's entries, then %q, then %q, then the seed", cmd.Env, askpass, override)
		}
	})

	t.Run("no credential override without Git Credential Manager", func(t *testing.T) {
		t.Parallel()
		for name, reader := range map[string]*stubGitConfigReader{
			"empty listing":         {},
			"other helpers only":    {output: "credential.helper\nosxkeychain\x00"},
			"failed or absent read": {output: "credential.helper\nmanager\x00", err: errors.New("exit status 1")},
		} {
			ctx := domain.WithConfinement(context.Background(), domain.Confinement{
				Confiner:      &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
				Box:           domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
				ReadGitConfig: reader.read,
			})
			prepare, _, _, err := ConfinementHandoff(ctx, "sh")
			if err != nil {
				t.Fatalf("%s: ConfinementHandoff err = %v, want nil", name, err)
			}
			cmd := exec.Command("sh")
			cmd.Env = []string{"PATH=/usr/bin"}
			// The child's env as os/exec reports it: on Windows that adds SYSTEMROOT to the caller's.
			childEnv := cmd.Environ()

			overrideApplied, err := prepare(cmd)

			if err != nil || overrideApplied {
				t.Errorf("%s: prepare = (%v, %v), want (false, nil)", name, overrideApplied, err)
			}
			if want := append(childEnv, "GIT_ASKPASS=", "SSH_ASKPASS="); !slices.Equal(cmd.Env, want) {
				t.Errorf("%s: cmd.Env = %q, want the caller's env and the empty askpass entries only: %q", name, cmd.Env, want)
			}
		}
	})

	// An askpass program runs inside the box like any other child, so a confined git must never
	// reach one, Git Credential Manager or not: the empty entries are appended after the caller's
	// own, so os/exec's last-wins resolution hands the child empty values for both.
	t.Run("confined without Git Credential Manager still empties both askpass variables", func(t *testing.T) {
		t.Parallel()
		reader := &stubGitConfigReader{output: "credential.helper\nosxkeychain\x00"}
		ctx := domain.WithConfinement(context.Background(), domain.Confinement{
			Confiner:      &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
			Box:           domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
			ReadGitConfig: reader.read,
		})
		prepare, _, _, err := ConfinementHandoff(ctx, "sh")
		if err != nil {
			t.Fatalf("ConfinementHandoff err = %v, want nil", err)
		}
		cmd := exec.Command("sh")
		cmd.Env = []string{"PATH=/usr/bin", "GIT_ASKPASS=/ide/askpass.sh", "SSH_ASKPASS=/usr/bin/ssh-askpass"}

		overrideApplied, err := prepare(cmd)

		if err != nil || overrideApplied {
			t.Fatalf("prepare = (%v, %v), want (false, nil) — the askpass entries are no override", overrideApplied, err)
		}
		for _, variable := range []string{"GIT_ASKPASS", "SSH_ASKPASS"} {
			if got := lastValue(cmd.Env, variable); got != "" {
				t.Errorf("the child resolves %s to %q, want it set and empty (cmd.Env = %q)", variable, got, cmd.Env)
			}
		}
	})
}

// lastValue returns the value os/exec hands a child for key from env, which resolves a duplicate
// key last-wins, or a sentinel naming the key as missing when env does not set it at all.
func lastValue(env []string, key string) string {
	value := "<" + key + " unset>"
	for _, entry := range env {
		if name, rest, found := strings.Cut(entry, "="); found && name == key {
			value = rest
		}
	}
	return value
}

// stubGitConfigReader is a per-handle domain.GitConfigReader: it answers every read with output
// and err, and records what the spawner handed it — the child's dir and env, and whether the
// Confinement handle was still visible on the ctx the read ran on.
type stubGitConfigReader struct {
	output string
	err    error

	mu        sync.Mutex
	dir       string
	environ   []string
	sawHandle bool
}

func (r *stubGitConfigReader) read(ctx context.Context, dir string, environ []string, _ []string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dir = dir
	r.environ = slices.Clone(environ)
	_, r.sawHandle = domain.ConfinementFromContext(ctx)
	return []byte(r.output), r.err
}

// TestConfinedSpawnEnvironmentDependsOnNoHostCredentialHelper pins the nil-reader rule of
// domain.Confinement.ReadGitConfig: a handle without a reader runs no host git config read, so a
// confined spawn's environment is the same whatever credential helpers the host's git names. With
// the host's global config naming Git Credential Manager, the spawn's cmd.Env must equal the one
// the same spawn gets with an empty global config — no override appended either way.
//
// The test owns git's config through the process environment (no t.Parallel): the system config is
// off and the global one is a file it rewrites between the two spawns. It needs git on PATH, since
// only a read that could succeed proves that none ran.
func TestConfinedSpawnEnvironmentDependsOnNoHostCredentialHelper(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	globalConfig := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	workspace := t.TempDir()
	spawnEnv := func(config string) []string {
		t.Helper()
		if err := os.WriteFile(globalConfig, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx := domain.WithConfinement(context.Background(), domain.Confinement{
			Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
			Box:      domain.ConfinementBox{WorkspaceRoot: workspace},
		})
		prepare, _, _, err := ConfinementHandoff(ctx, "sh")
		if err != nil {
			t.Fatalf("ConfinementHandoff err = %v, want nil", err)
		}
		cmd := exec.Command("sh")
		cmd.Dir = workspace
		overrideApplied, err := prepare(cmd)
		if err != nil || overrideApplied {
			t.Fatalf("prepare = (%v, %v), want (false, nil) — a handle without a reader adds no override", overrideApplied, err)
		}
		return cmd.Env
	}

	withManager := spawnEnv("[credential]\n\thelper = manager\n")
	withNothing := spawnEnv("")

	if !slices.Equal(withManager, withNothing) {
		t.Errorf("cmd.Env with the host naming Git Credential Manager = %q,\nwant it identical to the env with an empty global config = %q",
			withManager, withNothing)
	}
}

// TestRunSubprocessReportsAWedgedDrain pins the second half of the same finding: when something
// the command left running still holds the output pipe, exec cuts the drain off at the spec's
// WaitDelay and returns exec.ErrWaitDelay — which is not an *exec.ExitError, so
// the exit code falls through to the leader's own status. The leader exited 0, so the call used
// to render as a green tick with a silently truncated tail.
func TestRunSubprocessReportsAWedgedDrain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell; the exit-code mapping it pins is platform-independent")
	}
	t.Parallel()

	// The sleep INHERITS the captured pipes and outlives the shell, so the output copy cannot
	// finish: Wait blocks until the delay expires. The sleep is short enough that a failed
	// reap cannot leave a process around for long. The spec's own WaitDelay is what keeps the
	// platform's five-second drain out of the suite.
	spec := SubprocessSpec{Argv: []string{"/bin/sh", "-c", `sleep 10 &`}, WaitDelay: 250 * time.Millisecond}
	res, err := RunSubprocess(context.Background(), spec)
	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil (a wedged drain is a result, not a Go error)", err)
	}
	if !res.DrainWedged {
		t.Fatalf("DrainWedged = false, want true — the pipe was still held when the delay expired (exit code %d)", res.ExitCode)
	}
	if res.ExitCode == 0 {
		t.Errorf("ExitCode = 0 for a run whose descendants held the pipe and were killed; the operator would read that as a clean success")
	}
}

// TestRunSubprocessRecordsConfined pins the confined flag on the result: true exactly when a
// Confinement handle wrapped the run, false on a plain unconfined run — the structural half
// the terminal's denial label keys on, so an unconfined EPERM can never be blamed on the box.
func TestRunSubprocessRecordsConfined(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the flag it pins is platform-independent")
	}
	t.Parallel()

	spec := SubprocessSpec{Argv: []string{"/bin/sh", "-c", "true"}}

	res, err := RunSubprocess(context.Background(), spec)
	if err != nil {
		t.Fatalf("unconfined RunSubprocess err = %v, want nil", err)
	}
	if res.Confined {
		t.Error("unconfined run reported Confined = true")
	}

	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir()},
	})
	res, err = RunSubprocess(ctx, spec)
	if err != nil {
		t.Fatalf("confined RunSubprocess err = %v, want nil", err)
	}
	if !res.Confined {
		t.Error("confined run reported Confined = false")
	}
}

// TestRunSubprocessDenialWatchKillsConfinedRun proves fix A of the 2026-08-22
// workspace-clobber incident at the funnel: a CONFINED run whose stream carries an
// OS-denial signature is killed by the live watch before its later, unguarded write line
// runs — the job `set -e` cannot do for an AND-OR list, since POSIX exempts every command
// of one but the last. The script mimics the incident: the "denial", intervening work
// (the sleep, which the incident's own commands stood in for — the kill is asynchronous),
// then the destructive write that must never land.
func TestRunSubprocessDenialWatchKillsConfinedRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the watch keys on POSIX EPERM spellings only")
	}
	t.Parallel()

	dir := t.TempDir()
	clobber := filepath.Join(dir, "clobber.txt")
	script := `echo "mkdir: cannot create directory: Operation not permitted" >&2` + "\n" +
		"sleep 5\n" +
		"echo clobbered > " + clobber + "\n"
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      domain.ConfinementBox{WorkspaceRoot: dir},
	})

	res, err := RunSubprocess(ctx, SubprocessSpec{Argv: []string{"/bin/sh", "-c", script}})

	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil (a denial kill is a result, not a Go error)", err)
	}
	if !res.DenialStopped {
		t.Error("DenialStopped = false, want the watch to have matched and killed the run")
	}
	if res.ExitCode == 0 {
		t.Error("ExitCode = 0, want non-zero for the killed run")
	}
	if res.TimedOut {
		t.Error("timedOut = true, want the denial kill reported as a kill, not a timeout")
	}
	if _, statErr := os.Stat(clobber); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("stat %q = %v, want not-exist — the kill must land before the unguarded write", clobber, statErr)
	}
}

// TestRunSubprocessDenialWatchIgnoresStdout pins the stderr-only wiring of the pipe path
// (ADR 0056 D2, amended 2026-09-16): a CONFINED script that prints a real, line-ending Go
// denial on STDOUT — the session-mining fc413fb5 shape, a `cat` of a log whose lines end in
// `open /dev/ptmx: permission denied` — is not killed, its later write lands, and the run is
// not flagged DenialStopped; stdout is the command's data, not its complaint. The denial
// text still reaches CombinedOutput, so the model reads what the command printed.
func TestRunSubprocessDenialWatchIgnoresStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the watch keys on POSIX EPERM spellings only")
	}
	t.Parallel()

	dir := t.TempDir()
	written := filepath.Join(dir, "after.txt")
	script := `echo "open /dev/ptmx: permission denied"` + "\n" +
		"echo landed > " + written + "\n"
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      domain.ConfinementBox{WorkspaceRoot: dir},
	})

	res, err := RunSubprocess(ctx, SubprocessSpec{Argv: []string{"/bin/sh", "-c", script}})

	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil", err)
	}
	if res.DenialStopped {
		t.Error("DenialStopped = true, want the stdout denial text left unwatched")
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0 — the run must complete untouched", res.ExitCode)
	}
	if _, statErr := os.Stat(written); statErr != nil {
		t.Errorf("stat %q = %v, want the write after the stdout denial to land", written, statErr)
	}
	if !strings.Contains(res.CombinedOutput, "open /dev/ptmx: permission denied") {
		t.Errorf("CombinedOutput = %q, want the stdout line captured", res.CombinedOutput)
	}
}

// TestRunSubprocessMergedStdoutWatchKillsConfinedRun pins the opt-in stdout watch: a CONFINED
// run whose spec sets WatchMergedStdout — a line that merged its own streams and chains more
// commands after the merge, so its denial reaches STDOUT — is killed by the anchored stdout watch before its later, unguarded write
// runs, and the stdout-only kill still reports DenialStopped, so the caller renders the
// stopped-by-confinement label as it does for a stderr kill.
func TestRunSubprocessMergedStdoutWatchKillsConfinedRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the watch keys on POSIX EPERM spellings only")
	}
	t.Parallel()

	dir := t.TempDir()
	clobber := filepath.Join(dir, "clobber.txt")
	script := `echo "mkdir: cannot create directory '/outside': Operation not permitted"` + "\n" +
		"sleep 5\n" +
		"echo clobbered > " + clobber + "\n"
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      domain.ConfinementBox{WorkspaceRoot: dir},
	})
	spec := SubprocessSpec{Argv: []string{"/bin/sh", "-c", script}, WatchMergedStdout: true}

	res, err := RunSubprocess(ctx, spec)

	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil (a denial kill is a result, not a Go error)", err)
	}
	if !res.DenialStopped {
		t.Error("DenialStopped = false, want the stdout watch's kill reported as a denial stop")
	}
	if res.ExitCode == 0 {
		t.Error("ExitCode = 0, want non-zero for the killed run")
	}
	if res.TimedOut {
		t.Error("timedOut = true, want the denial kill reported as a kill, not a timeout")
	}
	if _, statErr := os.Stat(clobber); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("stat %q = %v, want not-exist — the kill must land before the unguarded write", clobber, statErr)
	}
}

// TestRunSubprocessMergedStdoutWatchSparesData pins the two ways a WatchMergedStdout run still
// leaves stdout alone: a stdout line that merely names an errno mid-line (the anchored-only
// watch never matches a bare errno name), and a SplitStdout run, whose stdout is a payload and
// is never wrapped even when a line ends in a real denial. Neither is killed; both finish.
func TestRunSubprocessMergedStdoutWatchSparesData(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the watch keys on POSIX EPERM spellings only")
	}
	t.Parallel()

	cases := []struct {
		name        string
		line        string
		splitStdout bool
	}{
		{"errno mid-line", "Error: EACCES: permission denied, open '/x'", false},
		{"split stdout is a payload", "open /dev/ptmx: permission denied", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			written := filepath.Join(dir, "after.txt")
			script := "echo \"" + tc.line + "\"\n" + "echo landed > " + written + "\n"
			ctx := domain.WithConfinement(context.Background(), domain.Confinement{
				Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
				Box:      domain.ConfinementBox{WorkspaceRoot: dir},
			})
			spec := SubprocessSpec{
				Argv:              []string{"/bin/sh", "-c", script},
				WatchMergedStdout: true,
				SplitStdout:       tc.splitStdout,
			}

			res, err := RunSubprocess(ctx, spec)

			if err != nil {
				t.Fatalf("RunSubprocess err = %v, want nil", err)
			}
			if res.DenialStopped || res.ExitCode != 0 {
				t.Errorf("DenialStopped=%v ExitCode=%d, want the run to complete untouched", res.DenialStopped, res.ExitCode)
			}
			if _, statErr := os.Stat(written); statErr != nil {
				t.Errorf("stat %q = %v, want the write after the stdout line to land", written, statErr)
			}
		})
	}
}

// TestCappedBufferConcurrentWrites pins the lock a confined run relies on: two writers — the
// shape of exec's stdout copier and the denial watch's stderr copier feeding one buffer —
// land every chunk whole, the cap holds, and the discard count is exact, under -race.
func TestCappedBufferConcurrentWrites(t *testing.T) {
	t.Parallel()

	const writers, perWriter = 4, 100
	chunk := strings.Repeat("x", 8)
	buf := CappedBuffer{Limit: writers * perWriter * len(chunk) / 2}
	var wg sync.WaitGroup
	for writer := 0; writer < writers; writer++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				if _, err := buf.Write([]byte(chunk)); err != nil {
					t.Errorf("Write: %v", err)
				}
			}
		}()
	}
	wg.Wait()

	got := buf.String()
	wantMarker := fmt.Sprintf("… [output truncated: %d more bytes]", buf.Limit)
	if !strings.HasSuffix(got, wantMarker) {
		t.Errorf("String() = %q, want it to end in %q", got, wantMarker)
	}
	if body := strings.TrimSuffix(got, "\n"+wantMarker); len(body) != buf.Limit || strings.Trim(body, "x") != "" {
		t.Errorf("captured body = %d bytes of %q, want exactly %d x's", len(body), body, buf.Limit)
	}
}

// TestRunSubprocessDenialWatchNeverWatchesUnconfined pins the watch's structural gate: the
// identical denial-shaped output on an UNCONFINED run is not scanned, not killed, and not
// flagged — an unconfined EPERM can never be blamed on the box (the same gate the confined
// flag itself pins above).
func TestRunSubprocessDenialWatchNeverWatchesUnconfined(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the gate it pins is platform-independent")
	}
	t.Parallel()

	script := `echo "mkdir: cannot create directory: Operation not permitted" >&2`

	res, err := RunSubprocess(context.Background(), SubprocessSpec{Argv: []string{"/bin/sh", "-c", script}})

	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil", err)
	}
	if res.DenialStopped {
		t.Error("DenialStopped = true on an unconfined run")
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0 — the run must complete untouched", res.ExitCode)
	}
}

// scratchEnvProbe is a POSIX line printing the three variables the confined seed is measured by:
// one temp spelling, the Go build cache and the XDG cache root, space-separated on one line.
const scratchEnvProbe = `echo "$TMPDIR $GOCACHE $XDG_CACHE_HOME"`

// TestRunSubprocessConfinedRunSeedsTheScratchEnv pins the confined-run seed at the funnel: a run
// under a box naming a ScratchDir sees TMPDIR, GOCACHE and XDG_CACHE_HOME pointing beneath that
// dir — `tmp`, `go-build` and `cache` — and the directories exist by the time the child runs, so
// a toolchain that would otherwise reach for /tmp or ~/.cache (both outside the fence) writes
// where the box allows. The spec hands in an explicit Env carrying the host's own TMPDIR, so the
// test also proves the seed wins the last-wins duplicate resolution rather than merely filling a
// gap.
func TestRunSubprocessConfinedRunSeedsTheScratchEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the seed it pins is platform-independent")
	}
	t.Parallel()

	scratch := filepath.Join(t.TempDir(), "scratch")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := domain.WithConfinement(context.Background(), domain.Confinement{
		Confiner: &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Box:      domain.ConfinementBox{WorkspaceRoot: t.TempDir(), ScratchDir: scratch},
	})
	spec := SubprocessSpec{
		Argv: []string{"/bin/sh", "-c", scratchEnvProbe},
		Env:  []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=/host/tmp"},
	}

	res, err := RunSubprocess(ctx, spec)

	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil", err)
	}
	want := strings.Join([]string{
		filepath.Join(scratch, "tmp"),
		filepath.Join(scratch, "go-build"),
		filepath.Join(scratch, "cache"),
	}, " ")
	if got := strings.TrimSpace(res.CombinedOutput); got != want {
		t.Errorf("confined child printed %q, want the three scratch paths %q", got, want)
	}
	for _, sub := range []string{"tmp", "go-build", "cache"} {
		if info, err := os.Stat(filepath.Join(scratch, sub)); err != nil || !info.IsDir() {
			t.Errorf("scratch/%s was not created before the spawn: %v", sub, err)
		}
	}
}

// TestRunSubprocessUnconfinedRunKeepsTheHostEnv is the other half of the seed's contract: with
// no box on the context the child's environment is exactly what the caller handed in — the host
// values print unchanged and nothing is created under the scratch-shaped temp dir.
func TestRunSubprocessUnconfinedRunKeepsTheHostEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the contract it pins is platform-independent")
	}
	t.Parallel()

	spec := SubprocessSpec{
		Argv: []string{"/bin/sh", "-c", scratchEnvProbe},
		Env: []string{
			"PATH=" + os.Getenv("PATH"),
			"TMPDIR=/host/tmp", "GOCACHE=/host/go-build", "XDG_CACHE_HOME=/host/cache",
		},
	}

	res, err := RunSubprocess(context.Background(), spec)

	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil", err)
	}
	if got, want := strings.TrimSpace(res.CombinedOutput), "/host/tmp /host/go-build /host/cache"; got != want {
		t.Errorf("unconfined child printed %q, want the host values %q unchanged", got, want)
	}
}

// TestRunSubprocessConfinedRunReportsTheCredentialOverride pins the override at the funnel: a
// confined run whose operator config names Git Credential Manager starts its child with git told
// to skip it and never to prompt, and says so on the result (OverrideApplied); a config naming no
// such helper leaves the prompt, the config count and the result as they were. Either way the
// child's askpass variables are set and empty.
func TestRunSubprocessConfinedRunReportsTheCredentialOverride(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell canary; the override it pins is platform-independent")
	}
	t.Parallel()

	for _, tc := range []struct {
		name         string
		listing      string
		wantOutput   string
		wantOverride bool
	}{
		{name: "manager configured", listing: "credential.helper\nmanager\x00", wantOutput: "0 1 [] []", wantOverride: true},
		{name: "no manager", listing: "credential.helper\nstore\x00", wantOutput: "unset unset [] []"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reader := &stubGitConfigReader{output: tc.listing}
			ctx := domain.WithConfinement(context.Background(), domain.Confinement{
				Confiner:      &fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
				Box:           domain.ConfinementBox{WorkspaceRoot: t.TempDir(), ScratchDir: t.TempDir()},
				ReadGitConfig: reader.read,
			})
			spec := SubprocessSpec{
				Argv: []string{"/bin/sh", "-c", `echo "${GIT_TERMINAL_PROMPT-unset} ${GIT_CONFIG_COUNT-unset} [${GIT_ASKPASS-unset}] [${SSH_ASKPASS-unset}]"`},
				Env:  []string{"PATH=" + os.Getenv("PATH")},
			}

			res, err := RunSubprocess(ctx, spec)

			if err != nil {
				t.Fatalf("RunSubprocess err = %v, want nil", err)
			}
			if got := strings.TrimSpace(res.CombinedOutput); got != tc.wantOutput {
				t.Errorf("confined child printed %q, want %q", got, tc.wantOutput)
			}
			if res.OverrideApplied != tc.wantOverride {
				t.Errorf("OverrideApplied = %v, want %v", res.OverrideApplied, tc.wantOverride)
			}
		})
	}
}

// TestRunSubprocessOverrideNeverTouchesAnUnconfinedRun is the other half: with no Confinement
// handle no git config is read and nothing is added, so the child's environment is byte-for-byte
// the one the caller handed in, and the result reports no override.
func TestRunSubprocessOverrideNeverTouchesAnUnconfinedRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env canary; the contract it pins is platform-independent")
	}
	t.Parallel()
	envProgram, err := exec.LookPath("env")
	if err != nil {
		t.Skip("no env program on PATH")
	}
	hostEnv := []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=credential.helper",
		"GIT_CONFIG_VALUE_0=manager", "TMPDIR=/host/tmp"}

	res, err := RunSubprocess(context.Background(), SubprocessSpec{Argv: []string{envProgram}, Env: hostEnv})

	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil", err)
	}
	if got, want := res.CombinedOutput, strings.Join(hostEnv, "\n")+"\n"; got != want {
		t.Errorf("unconfined child's env = %q, want the caller's %q byte for byte", got, want)
	}
	if res.OverrideApplied {
		t.Error("OverrideApplied = true on an unconfined run")
	}
}

// TestScratchEnvKeysMatchTheSeed pins the allowlist contract: every key ScratchEnv seeds is
// named by ScratchEnvKeys, in the same order, so an environment allowlist built from the keys can
// never strip a seeded value.
func TestScratchEnvKeysMatchTheSeed(t *testing.T) {
	t.Parallel()

	seed, err := ScratchEnv(domain.ConfinementBox{ScratchDir: t.TempDir()})
	if err != nil {
		t.Fatalf("ScratchEnv err = %v, want nil", err)
	}

	keys := ScratchEnvKeys()
	if len(keys) != len(seed) {
		t.Fatalf("ScratchEnvKeys names %d keys, ScratchEnv seeds %d entries", len(keys), len(seed))
	}
	for i, entry := range seed {
		if !strings.HasPrefix(entry, keys[i]+"=") {
			t.Errorf("seed[%d] = %q, want key %q", i, entry, keys[i])
		}
	}
	if seed, err := ScratchEnv(domain.ConfinementBox{}); err != nil || seed != nil {
		t.Errorf("ScratchEnv on a box with no ScratchDir = %v, %v; want nil, nil", seed, err)
	}
}

// oversizeStdoutScript is a POSIX line printing a deterministic payload past the output cap, so
// the two stdout paths — the capped one and the streaming one — can be measured against the SAME
// bytes. yes/head is used rather than a Go writer because the point is what a real child process
// pushes down a pipe.
const oversizeStdoutScript = `yes 0123456789abcdefghijklmnopqrstuvwxyz | head -c 400000`

// oversizeStdoutBytes is what that script prints: 400000 bytes, comfortably past the cap.
const oversizeStdoutBytes = 400000

// TestRunSubprocessCapsAnOversizeStdout pins the ceiling on the capped path: a child printing far
// more than MaxSubprocessOutputBytes keeps exactly the cap's worth and says how much it dropped,
// so a runaway command can neither exhaust memory nor flood a context window.
func TestRunSubprocessCapsAnOversizeStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the cap it pins is platform-independent")
	}
	t.Parallel()

	res, err := RunSubprocess(context.Background(), SubprocessSpec{
		Argv: []string{"/bin/sh", "-c", oversizeStdoutScript},
	})
	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0", res.ExitCode)
	}
	marker := fmt.Sprintf("… [output truncated: %d more bytes]", oversizeStdoutBytes-MaxSubprocessOutputBytes)
	if !strings.HasSuffix(res.CombinedOutput, marker) {
		t.Errorf("CombinedOutput does not end with %q — the model would not know the tail is missing", marker)
	}
	if kept := len(res.CombinedOutput) - len("\n") - len(marker); kept != MaxSubprocessOutputBytes {
		t.Errorf("kept %d bytes before the marker, want %d (MaxSubprocessOutputBytes)", kept, MaxSubprocessOutputBytes)
	}
}

// TestRunSubprocessReportsTruncatedStdout pins Truncated against the buffer that holds stdout:
// an oversize stdout sets it on a plain run and on a SplitStdout run (the command-config probe's
// shape), while an oversize STDERR beside a split stdout does not — the payload a caller parses
// is whole there — and neither does a run inside the cap.
func TestRunSubprocessReportsTruncatedStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the flag it pins is platform-independent")
	}
	t.Parallel()

	cases := []struct {
		name          string
		script        string
		isSplit       bool
		wantTruncated bool
	}{
		{name: "plain oversize stdout", script: oversizeStdoutScript, wantTruncated: true},
		{name: "split oversize stdout", script: oversizeStdoutScript, isSplit: true, wantTruncated: true},
		{name: "split oversize stderr", script: oversizeStdoutScript + " >&2 ; echo payload", isSplit: true},
		{name: "plain within the cap", script: "echo payload"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, err := RunSubprocess(context.Background(), SubprocessSpec{
				Argv:        []string{"/bin/sh", "-c", tc.script},
				SplitStdout: tc.isSplit,
			})

			if err != nil {
				t.Fatalf("RunSubprocess err = %v, want nil", err)
			}
			if res.Truncated != tc.wantTruncated {
				t.Errorf("Truncated = %v, want %v", res.Truncated, tc.wantTruncated)
			}
		})
	}
}

// TestRunSubprocessDecodesConsoleOutputFromTheCodepage pins the opt-in console decode on a real
// child: a spec that sets DecodeConsoleOutput gets each non-UTF-8 line of CombinedOutput decoded
// from its codepage — cp850's 0xFF is U+00A0, the thousands separator the 83 293 mojibake came
// from — while a valid UTF-8 line beside it stays as printed, and a spec that leaves the flag
// false keeps the raw bytes. Codepage 0 is the host's console codepage, a pass-through off
// Windows. The fixtures are POSIX octal escapes: dash prints a `\xff` escape literally.
func TestRunSubprocessDecodesConsoleOutputFromTheCodepage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the decode it pins is platform-independent")
	}
	t.Parallel()

	cases := []struct {
		name     string
		script   string
		decode   bool
		codepage uint32
		want     string
	}{
		{name: "cp850 line decodes", script: `printf '83\377293'`, decode: true, codepage: 850, want: "83\u00a0293"},
		{
			name:   "utf-8 line beside a cp850 line",
			script: `printf 'f\303\274r\n83\377293\n'`, decode: true, codepage: 850,
			want: "f\u00fcr\n83\u00a0293\n",
		},
		{name: "flag off keeps raw bytes", script: `printf '83\377293'`, codepage: 850, want: "83\xff293"},
		{name: "codepage 0 off windows passes through", script: `printf '83\377293'`, decode: true, want: "83\xff293"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, err := RunSubprocess(context.Background(), SubprocessSpec{
				Argv:                []string{"/bin/sh", "-c", tc.script},
				DecodeConsoleOutput: tc.decode,
				ConsoleCodepage:     tc.codepage,
			})

			if err != nil {
				t.Fatalf("RunSubprocess err = %v, want nil", err)
			}
			if res.CombinedOutput != tc.want {
				t.Errorf("CombinedOutput = %q, want %q", res.CombinedOutput, tc.want)
			}
		})
	}
}

// TestRunSubprocessDecodeLeavesTheTruncationMarkerIntact pins the decode on a capped run: a run
// past the cap whose kept bytes are cp850 decodes them, and the cap's marker — appended after the
// decode — still ends the output exactly as written, its UTF-8 ellipsis included.
func TestRunSubprocessDecodeLeavesTheTruncationMarkerIntact(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the marker it pins is platform-independent")
	}
	t.Parallel()

	res, err := RunSubprocess(context.Background(), SubprocessSpec{
		Argv:                []string{"/bin/sh", "-c", `yes "$(printf '83\377293')" | head -c ` + strconv.Itoa(oversizeStdoutBytes)},
		DecodeConsoleOutput: true,
		ConsoleCodepage:     850,
	})

	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil", err)
	}
	marker := fmt.Sprintf("\n… [output truncated: %d more bytes]", oversizeStdoutBytes-MaxSubprocessOutputBytes)
	if !strings.HasSuffix(res.CombinedOutput, marker) {
		t.Errorf("CombinedOutput lacks the UTF-8 marker %q — it was decoded as cp850", marker)
	}
	if !strings.HasPrefix(res.CombinedOutput, "83\u00a0293\n") {
		t.Errorf("CombinedOutput starts %q, want the kept cp850 bytes decoded", res.CombinedOutput[:16])
	}
	if strings.ContainsRune(res.CombinedOutput, utf8.RuneError) {
		t.Error("CombinedOutput holds U+FFFD: a cp850 byte or the marker was mangled")
	}
}

// TestRunSubprocessToStreamsStdoutUncapped pins the streaming variant against the capped one: the
// SAME oversize payload reaches the caller's writer whole and byte-identical, because a caller
// splicing a child's stdout into a file has no business receiving a truncation marker in the
// middle of it. The diagnostics stay capped and stay out of the payload.
func TestRunSubprocessToStreamsStdoutUncapped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script; the streaming path it pins is platform-independent")
	}
	t.Parallel()

	var got bytes.Buffer
	res, err := RunSubprocessTo(context.Background(), SubprocessSpec{
		Argv: []string{"/bin/sh", "-c", oversizeStdoutScript + " ; echo diagnostic >&2"},
	}, &got)
	if err != nil {
		t.Fatalf("RunSubprocessTo err = %v, want nil", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("ExitCode = %d, want 0 (output %q)", res.ExitCode, res.CombinedOutput)
	}
	if got.Len() != oversizeStdoutBytes {
		t.Errorf("streamed %d bytes, want %d — the payload must not be capped", got.Len(), oversizeStdoutBytes)
	}
	want := strings.Repeat("0123456789abcdefghijklmnopqrstuvwxyz\n", 1+oversizeStdoutBytes/37)[:oversizeStdoutBytes]
	if got.String() != want {
		t.Error("streamed bytes differ from what the child printed")
	}
	if strings.TrimSpace(res.CombinedOutput) != "diagnostic" {
		t.Errorf("CombinedOutput = %q, want the diagnostics alone", res.CombinedOutput)
	}
	if res.Stdout != "" {
		t.Errorf("Stdout = %q, want empty — the payload left through the writer", res.Stdout)
	}
	if res.Truncated {
		t.Error("Truncated = true, want false — the streamed payload is never capped")
	}
}

// TestRunSubprocessReportsAStartFailure pins the start-failure half of the run-failure rule: a
// program that cannot be launched — missing, or asked to start in a directory that is not there —
// is a failed result whose diagnostics name the cause, not a bare -1 the model reads as a signal
// kill with no output to explain it.
func TestRunSubprocessReportsAStartFailure(t *testing.T) {
	t.Parallel()

	missingDir := filepath.Join(t.TempDir(), "gone")
	missingProgram := filepath.Join(t.TempDir(), "no-such-binary")
	cases := []struct {
		name      string
		spec      SubprocessSpec
		wantCause string
	}{
		{name: "a missing program", spec: SubprocessSpec{Argv: []string{missingProgram}}, wantCause: missingProgram},
		{name: "a missing working directory", spec: SubprocessSpec{Argv: []string{os.Args[0], "-test.list=^$"}, Dir: missingDir}, wantCause: missingDir},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := RunSubprocess(context.Background(), tc.spec)
			if err != nil {
				t.Fatalf("RunSubprocess err = %v, want nil (a failed start is a result, not a Go error)", err)
			}
			if res.ExitCode == 0 {
				t.Errorf("ExitCode = 0 for a command that never started")
			}
			// The cause names the path raw (Linux's fork/exec, any chdir failure) or %q-quoted (exec's
			// PATH lookup on Windows), so either spelling counts.
			named := strings.Contains(res.CombinedOutput, tc.wantCause) ||
				strings.Contains(res.CombinedOutput, strconv.Quote(tc.wantCause))
			if !strings.Contains(res.CombinedOutput, "could not be started") || !named {
				t.Errorf("CombinedOutput = %q, want the start failure naming %q", res.CombinedOutput, tc.wantCause)
			}
		})
	}
}

// failingWriter is a stdout writer that refuses every write with its error, the shape of a
// caller's file or archive sink that runs out of room mid-stream.
type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

// TestRunSubprocessToReportsACopyFailure pins the copy-failure half of the run-failure rule and
// the promise RunSubprocessTo's doc makes: a caller's writer that fails mid-stream surfaces
// through the exit code and the diagnostics, even though the child itself exited 0 — the payload
// never arrived, so the run is no success.
func TestRunSubprocessToReportsACopyFailure(t *testing.T) {
	t.Parallel()

	// The child lists this test's own name: one short line written in one write, so it lands in
	// the pipe whole and the child exits 0 however early the copy gives up.
	spec := SubprocessSpec{Argv: []string{os.Args[0], "-test.list=^TestRunSubprocessToReportsACopyFailure$"}}
	res, err := RunSubprocessTo(context.Background(), spec, failingWriter{err: errors.New("sink is full")})
	if err != nil {
		t.Fatalf("RunSubprocessTo err = %v, want nil (a broken copy is a result, not a Go error)", err)
	}
	if res.ExitCode == 0 {
		t.Errorf("ExitCode = 0 for a run whose payload the writer refused")
	}
	if !strings.Contains(res.CombinedOutput, "copying the command's input or output failed: sink is full") {
		t.Errorf("CombinedOutput = %q, want the copy failure named", res.CombinedOutput)
	}
}

// zombieWaitTeardown is a platform.ProcessTeardown whose Contain holds the run between Start and
// Wait until the child has EXITED (a zombie not yet reaped) and the run's own deadline has passed,
// so the deadline's cancel lands after a clean exit — the ordering the DenialStopped contract
// speaks to, made deterministic. Linux-only: it reads the child's state off /proc.
type zombieWaitTeardown struct {
	t     *testing.T
	after time.Duration
}

func (z zombieWaitTeardown) Contain(cmd *exec.Cmd) {
	stat := filepath.Join("/proc", strconv.Itoa(cmd.Process.Pid), "stat")
	for expired := testtime.Expiry(testtime.Budget(10 * time.Second)); !expired(); time.Sleep(testtime.Fixed(5 * time.Millisecond)) {
		raw, err := os.ReadFile(stat)
		if err != nil {
			z.t.Errorf("read %s: %v", stat, err)
			return
		}
		// The state letter follows the parenthesised command name: "pid (comm) Z ...".
		if i := strings.LastIndexByte(string(raw), ')'); i >= 0 && i+2 < len(raw) && raw[i+2] == 'Z' {
			time.Sleep(z.after)
			return
		}
	}
	z.t.Errorf("child %d never exited", cmd.Process.Pid)
}

func (zombieWaitTeardown) Reap(*exec.Cmd) {}

func (zombieWaitTeardown) Release() {}

// TestRunSubprocessLateCancelKeepsACleanExit pins the guard on the run-failure rule: a cancel of
// the run's context that lands after the child already exited 0 makes exec report the context's
// error, and that is not a run failure — the run keeps ExitCode 0 and gains no cause line.
func TestRunSubprocessLateCancelKeepsACleanExit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads the child's state off /proc; the guard it pins is platform-independent")
	}
	t.Parallel()

	const timeout = 500 * time.Millisecond
	spec := SubprocessSpec{
		Argv:    []string{"/bin/sh", "-c", "true"},
		Timeout: timeout,
		// Well past the hold below, so the drain timer the cancel starts cannot win the race
		// against copiers that finished when the child exited.
		WaitDelay: 30 * time.Second,
		NewTeardown: func(cmd *exec.Cmd) platform.ProcessTeardown {
			// The group kill a real teardown sends a zombie's group succeeds, so exec counts the
			// cancel as delivered and hands Wait the context's error.
			cmd.Cancel = func() error { return nil }
			return zombieWaitTeardown{t: t, after: 2 * timeout}
		},
	}
	res, err := RunSubprocess(context.Background(), spec)
	if err != nil {
		t.Fatalf("RunSubprocess err = %v, want nil", err)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0 — the child exited cleanly before the cancel landed", res.ExitCode)
	}
	if strings.Contains(res.CombinedOutput, "apogee:") {
		t.Errorf("CombinedOutput = %q, want no cause line on a cancelled run", res.CombinedOutput)
	}
}

// TestRunSubprocessRefusesAnEmptyArgv pins the one argument check the core makes for itself: a
// spec with no program is a caller bug, refused before a process is built rather than handed to
// exec as an empty name.
func TestRunSubprocessRefusesAnEmptyArgv(t *testing.T) {
	t.Parallel()

	if _, err := RunSubprocess(context.Background(), SubprocessSpec{}); err == nil {
		t.Fatal("RunSubprocess err = nil for an empty argv, want a refusal")
	}
}

// TestEffectiveTimeoutAdmitsASlowBoxSubprocessBudget pins the reach of the funnel's ceiling. The budget a
// caller names is what a cold toolchain build on throttled hardware needs, so a request past the
// ten-minute maximum this ceiling used to hold is honoured unclamped; only a request past the
// constant itself is cut back, and to the constant rather than to a literal a future resize would
// leave behind.
func TestEffectiveTimeoutAdmitsASlowBoxSubprocessBudget(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		requested time.Duration
		want      time.Duration
	}{
		{
			name:      "a cold-build budget past the old ten-minute ceiling is honoured",
			requested: 30 * time.Minute,
			want:      30 * time.Minute,
		},
		{
			name:      "a budget past the ceiling is clamped to the ceiling",
			requested: MaxSubprocessTimeout + time.Minute,
			want:      MaxSubprocessTimeout,
		},
		{
			name:      "a caller naming no budget takes the default",
			requested: 0,
			want:      DefaultSubprocessTimeout,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := effectiveTimeout(tc.requested)

			if got != tc.want {
				t.Fatalf("effectiveTimeout(%s) = %s, want %s", tc.requested, got, tc.want)
			}
		})
	}
}
