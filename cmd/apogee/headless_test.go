package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/eventjson"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/probe"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/reactions/scope"
	"github.com/airiclenz/apogee/internal/run"
	"github.com/airiclenz/apogee/internal/sanitize"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/skills"
	"github.com/airiclenz/apogee/internal/snapshot"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tools"
)

// stubRunner stands in for internal/run.Once: it records the Spec the command composed and
// returns a canned outcome, so every assertion below is about the CLI — parsing, composition,
// output routing, exit codes — and none of them needs a model, a server, or a real run.
type stubRunner struct {
	called bool
	spec   run.Spec
	res    run.Result
	err    error
	// emit, when set, is handed the Config's Event sink before the stub returns — the way a test
	// drives an Event the COMMAND's own sink is supposed to render (the prune notice) without a
	// model or a real loop. nil emits nothing, which is what every other test here wants.
	emit func(domain.EventSink)
	// projectRun, when set, is bound into the Config's project-run slot before emit runs — the bind
	// the Agent a real run builds makes (domain.Config.BindProjectRun), so an adopted repo reaction's
	// `run:` reaches it instead of being refused as unbound. nil binds nothing.
	projectRun domain.ProjectRun
}

func (s *stubRunner) once(_ context.Context, spec run.Spec) (run.Result, error) {
	s.called = true
	s.spec = spec
	if s.projectRun != nil && spec.Config.BindProjectRun != nil {
		spec.Config.BindProjectRun(s.projectRun)
	}
	if s.emit != nil && spec.Config.Events != nil {
		s.emit(spec.Config.Events)
	}
	return s.res, s.err
}

// fakeConfiner is a Confiner whose capability matrix the test dictates — the seam that makes the
// Auto gate assertable off the machine the suite happens to run on, where the real backend may or
// may not be able to fence. Its type name is also what the backend label derives from
// ("fakeConfiner" → "fake"), which is what the refusal is asserted to name.
type fakeConfiner struct{ caps apogee.ConfinementCaps }

func (f fakeConfiner) Capabilities() apogee.ConfinementCaps { return f.caps }

func (fakeConfiner) Confine(context.Context, apogee.ConfinementBox, *exec.Cmd) error { return nil }

// fenceableHost is the backend most of this file assumes: one that can enforce a filesystem box,
// so the Auto gate has nothing to say and every other assertion is about what it was written for.
// It is a POINTER because apogee.ConfinementCaps carries a Residuals slice and is therefore not
// comparable: a test that asserts "the Config got THIS backend" compares the interface value, and
// pointer identity is both comparable and the stronger claim.
var fenceableHost = &fakeConfiner{caps: apogee.ConfinementCaps{FSWrite: true}}

// headlessRun executes one `apogee headless` invocation against the stub and hermetic roots, and
// returns what landed on each stream plus the error the command returned. The apogee home and the
// workspace are temporary so no real ~/.apogee config can reach the resolution, and stdin is
// empty unless a test replaces it.
func headlessRun(t *testing.T, stub *stubRunner, args ...string) (out, errOut string, err error) {
	t.Helper()
	return headlessRunOn(t, stub, nil, fenceableHost, "", args...)
}

// headlessRunOn is headlessRun with the three facts the composition reads under the caller's
// control: the upstream the run is bound to, the host's confinement backend, and the apogee home
// whose config.yaml carries the confinement posture (`confine-to-workspace:` is file-only by design
// — ADR 0012 — so an unconfined run is expressed by writing that file, never by a flag).
//
// srv is the stubllm upstream the home's `servers:` entry names, and it is REAL: the one beat the
// composition takes dials it (observeServer), so a test with an opinion about what the server
// advertises — the slot count, the effort dialect, a refused or held probe — states it in the
// Script and reads what the composer made of it. A nil srv starts headlessBeatServer's default, and
// an empty configDir writes the default home against srv (testConfigHomeOn); a caller that writes
// its own home names srv.URL in it, because a file already written is never patched here.
//
// The runner and the Confiner reach the command as its dependencies (headlessDeps), never through
// a package var; the environment it pins (t.Setenv) is still process-wide, so nothing here runs in
// parallel.
func headlessRunOn(
	t *testing.T,
	stub *stubRunner,
	srv *stubllm.Server,
	confiner apogee.Confiner,
	configDir string,
	args ...string,
) (out, errOut string, err error) {
	t.Helper()
	if srv == nil {
		srv = headlessBeatServer(t)
	}
	if configDir == "" {
		configDir = testConfigHomeOn(t, srv, "")
	}
	// The environment must not decide what the mode assertions measure.
	t.Setenv(config.EnvMode, "")

	cmd := newHeadlessCommandWith(headlessDeps{
		runner:   stub.once,
		confiner: func() apogee.Confiner { return confiner },
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{"--config", configDir, "--workspace", t.TempDir()}, args...))

	err = cmd.ExecuteContext(context.Background())
	return outBuf.String(), errBuf.String(), err
}

// headlessBeatModel is the one model headlessBeatServer advertises.
const headlessBeatModel = "stub-model"

// headlessBeatServer starts the upstream a test with no opinion about the server runs against: one
// that ANSWERS its beat — a single advertised model, no /props — so the offline gate has nothing to
// refuse and the assertion is about whatever the test was written for. It scripts no Turns: the
// runner stays stubRunner, so only the beat's GETs ever reach it. Every test that drives the
// headless command WITHOUT headlessRunOn — the ones that build the cobra command themselves to
// reach a process stream or a stdin pipe — starts one too and writes its home against it, since
// the beat would otherwise dial the pinned port nothing listens on.
func headlessBeatServer(t *testing.T) *stubllm.Server {
	t.Helper()
	return stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}},
	}})
}

// unconfinedHome writes an apogee home whose config switches confinement off — the user's own
// explicit "I am the sandbox", which is the only way that posture is ever reached — bound to srv.
func unconfinedHome(t *testing.T, srv *stubllm.Server) string {
	t.Helper()
	return testConfigHomeOn(t, srv, "confine-to-workspace: false\n")
}

// subAgentStderrLines picks the per-delegation lines out of a headless run's stderr, in the order
// they were printed, so an assertion can be about the WHOLE line rather than a substring of the
// stream — which is what "byte-identical to what this line has always printed" needs.
func subAgentStderrLines(errOut string) []string {
	var lines []string
	for _, l := range strings.Split(errOut, "\n") {
		if strings.HasPrefix(l, "sub-agent:") {
			lines = append(lines, l)
		}
	}
	return lines
}

// The prompt is the argument, or stdin, or a usage error — never an empty request to the model.
func TestHeadlessPromptResolution(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		args    []string
		stdin   string
		want    string
		wantErr bool
	}{
		{name: "the positional argument is the prompt", args: []string{"list the files"}, want: "list the files"},
		{name: "no argument reads all of stdin", stdin: "summarise the repo\nin one line\n", want: "summarise the repo\nin one line"},
		{name: "the argument wins over stdin", args: []string{"from the argument"}, stdin: "from stdin", want: "from the argument"},
		{name: "the prompt is trimmed", args: []string{"  spaced out \n"}, want: "spaced out"},
		{name: "nothing in either is a usage error", stdin: "", wantErr: true},
		{name: "whitespace in either is a usage error", args: []string{" \n\t "}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := resolveHeadlessPrompt(tc.args, strings.NewReader(tc.stdin))
			if tc.wantErr {
				if !errors.Is(err, errHeadlessNoPrompt) {
					t.Fatalf("err = %v; want errHeadlessNoPrompt", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveHeadlessPrompt: %v", err)
			}
			if got != tc.want {
				t.Errorf("prompt = %q; want %q", got, tc.want)
			}
		})
	}
}

// A stdin prompt of exactly maxHeadlessPromptBytes is the largest one taken, and taken whole.
func TestHeadlessPromptAtTheStdinCapIsAccepted(t *testing.T) {
	t.Parallel()
	stdin := strings.Repeat("a", maxHeadlessPromptBytes)

	got, err := resolveHeadlessPrompt(nil, strings.NewReader(stdin))
	if err != nil {
		t.Fatalf("resolveHeadlessPrompt at the cap: %v", err)
	}
	if len(got) != maxHeadlessPromptBytes {
		t.Errorf("prompt is %d bytes; want all %d", len(got), maxHeadlessPromptBytes)
	}
}

// One byte past the stdin cap stops the command before the run starts — exit 2, the runner never
// called — with the refusal main prints naming the cap, so a script that piped the wrong thing
// reads why rather than a run that ate it.
func TestHeadlessRefusesAnOversizedStdinPrompt(t *testing.T) {
	stub := &stubRunner{}
	t.Setenv(config.EnvMode, "")

	cmd := newHeadlessCommandWith(headlessDeps{runner: stub.once})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(strings.Repeat("a", maxHeadlessPromptBytes+1)))
	cmd.SetArgs([]string{"--config", testConfigHomeOn(t, headlessBeatServer(t), ""), "--workspace", t.TempDir(), "--no-save"})

	err := cmd.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("a stdin prompt past the cap was accepted")
	}
	const want = "apogee headless: the prompt on stdin is over the 16 MiB cap — pass a shorter prompt"
	if err.Error() != want {
		t.Errorf("error = %q; want %q", err.Error(), want)
	}
	if code := exitCodeFor(err); code != exitNotStarted {
		t.Errorf("exit code = %d; want %d", code, exitNotStarted)
	}
	if stub.called {
		t.Error("the runner ran for a stdin prompt past the cap")
	}
}

// An empty prompt stops the command before anything is composed, and says so with exit 2: the run
// never started, which is a different thing for a script to read than a run that failed.
func TestHeadlessEmptyPromptNeverStartsARun(t *testing.T) {
	stub := &stubRunner{}
	_, _, err := headlessRun(t, stub)

	if err == nil {
		t.Fatal("an empty prompt was accepted")
	}
	if code := exitCodeFor(err); code != exitNotStarted {
		t.Errorf("exit code = %d; want %d", code, exitNotStarted)
	}
	if stub.called {
		t.Error("the runner ran for an empty prompt")
	}
}

// A negative run budget given as a flag is refused before the run starts. The file and the
// environment variables refuse one at resolution, but the flag pass copies a parsed flag
// unjudged, so the command judges it itself — exit 2, the runner never called, and the refusal names
// the flag the caller typed.
func TestHeadlessRefusesANegativeBudget(t *testing.T) {
	for _, tc := range []struct{ flag, value string }{
		{"--max-turns", "-1"},
		{"--max-wall-time", "-5m"},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			stub := &stubRunner{}
			_, _, err := headlessRun(t, stub, tc.flag, tc.value, "do a thing")

			if err == nil {
				t.Fatalf("%s %s was accepted", tc.flag, tc.value)
			}
			if code := exitCodeFor(err); code != exitNotStarted {
				t.Errorf("exit code = %d; want %d", code, exitNotStarted)
			}
			if stub.called {
				t.Errorf("the runner ran under %s %s", tc.flag, tc.value)
			}
			if !strings.Contains(err.Error(), tc.flag) {
				t.Errorf("the refusal does not name %s: %q", tc.flag, err.Error())
			}
		})
	}
}

// Only plan and auto reach the runner. The other two rungs of the ladder exist to consult a
// human, and the refusal happens at the flag — before a Confiner is built or a model is bound.
func TestHeadlessRefusesModesWithNobodyToAsk(t *testing.T) {
	for _, mode := range []string{"ask-before", "allow-edits"} {
		t.Run(mode, func(t *testing.T) {
			stub := &stubRunner{}
			_, errOut, err := headlessRun(t, stub, "--mode", mode, "do a thing")

			if err == nil {
				t.Fatalf("--mode %s was accepted", mode)
			}
			if code := exitCodeFor(err); code != exitNotStarted {
				t.Errorf("exit code = %d; want %d", code, exitNotStarted)
			}
			if stub.called {
				t.Error("the runner ran in a mode a headless run may not use")
			}
			for _, want := range []string{"plan", "auto"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not name %q: %q", want, err.Error())
				}
			}
			if errOut != "" && strings.Contains(errOut, "turns:") {
				t.Errorf("a refused run printed a summary line: %q", errOut)
			}
		})
	}

	t.Run("a mode that is no mode at all", func(t *testing.T) {
		stub := &stubRunner{}
		_, _, err := headlessRun(t, stub, "--mode", "yolo", "do a thing")
		if err == nil {
			t.Fatal("--mode yolo was accepted")
		}
		if code := exitCodeFor(err); code != exitNotStarted {
			t.Errorf("exit code = %d; want %d", code, exitNotStarted)
		}
	})
}

// The bottom layer is this command's own: an unset --mode is plan, not the interactive ladder's
// ask-before, so a bare invocation on a host that has never spelled a mode out runs read-only
// rather than refusing.
func TestHeadlessModeResolution(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want apogee.Mode
	}{
		{name: "unset is plan", args: []string{"a prompt"}, want: apogee.ModePlan},
		{name: "explicit plan", args: []string{"--mode", "plan", "a prompt"}, want: apogee.ModePlan},
		{name: "explicit auto", args: []string{"--mode", "auto", "a prompt"}, want: apogee.ModeAuto},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubRunner{}
			_, _, err := headlessRun(t, stub, tc.args...)
			if err != nil {
				t.Fatalf("headless: %v", err)
			}
			if !stub.called {
				t.Fatal("the runner did not run")
			}
			if stub.spec.Config.Mode != tc.want {
				t.Errorf("Config.Mode = %q; want %q", stub.spec.Config.Mode, tc.want)
			}
		})
	}
}

// The eligibility ladder for --mode auto, ruled on by the surface that offers the mode (ADR 0033,
// decision 3). Three cells, and each one is a different answer: a host that can fence runs auto and
// says nothing, a host that cannot refuses it outright rather than running a plan run under auto's
// name, and a host the user has declared disposable runs it and warns.
func TestHeadlessAutoEligibilityGate(t *testing.T) {
	const warning = "running UNCONFINED"

	tests := []struct {
		name        string
		caps        apogee.ConfinementCaps
		unconfined  bool
		wantRun     bool
		wantWarning bool
	}{
		{
			name:    "a backend that can fence runs auto, silently",
			caps:    apogee.ConfinementCaps{FSWrite: true},
			wantRun: true,
		},
		{
			name: "a backend that cannot fence refuses auto",
			caps: apogee.ConfinementCaps{},
		},
		{
			name:        "an acknowledged disposable host runs auto unfenced, and says so",
			caps:        apogee.ConfinementCaps{},
			unconfined:  true,
			wantRun:     true,
			wantWarning: true,
		},
		{
			name:        "the warning is about the posture, not the backend",
			caps:        apogee.ConfinementCaps{FSWrite: true},
			unconfined:  true,
			wantRun:     true,
			wantWarning: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := headlessBeatServer(t)
			home := testConfigHomeOn(t, srv, "")
			if tc.unconfined {
				home = unconfinedHome(t, srv)
			}
			stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
			out, errOut, err := headlessRunOn(t, stub, srv, fakeConfiner{caps: tc.caps}, home, "--mode", "auto", "a prompt")

			if tc.wantRun {
				if err != nil {
					t.Fatalf("headless: %v (stderr: %q)", err, errOut)
				}
				if !stub.called {
					t.Fatal("the runner did not run on a host that may run auto")
				}
				if stub.spec.Config.Mode != apogee.ModeAuto {
					t.Errorf("Config.Mode = %q; want auto", stub.spec.Config.Mode)
				}
			} else {
				if err == nil {
					t.Fatal("auto was accepted on a host that cannot fence")
				}
				if code := exitCodeFor(err); code != exitNotStarted {
					t.Errorf("exit code = %d; want %d (err: %v)", code, exitNotStarted, err)
				}
				if stub.called {
					t.Error("the runner ran in a mode this host may not run unattended")
				}
				if !strings.Contains(err.Error(), "nobody to ask") || !strings.Contains(err.Error(), "fake") {
					t.Errorf("the refusal does not state the reason or name the backend: %q", err.Error())
				}
				if !strings.Contains(err.Error(), "--mode plan") {
					t.Errorf("the refusal names no way forward: %q", err.Error())
				}
			}

			if got := strings.Contains(errOut, warning); got != tc.wantWarning {
				t.Errorf("unconfined-auto warning present = %v; want %v (stderr = %q)", got, tc.wantWarning, errOut)
			}
			if strings.Contains(out, warning) {
				t.Errorf("the warning reached stdout, where a pipeline would read it as the answer: %q", out)
			}
		})
	}
}

// The refusal is the schedule surface's sentence with its noun adapted, from one source: the two
// unattended surfaces must never tell a user two different stories about the same host.
func TestHeadlessAutoRefusalSharesTheScheduleSentence(t *testing.T) {
	t.Parallel()
	unfenceable := apogee.ConfinementCaps{}

	const want = "the landlock backend on this host reports no filesystem confinement, " +
		"so auto falls back to approval — and a headless run has nobody to ask"
	got := probe.AutoUnattendedBlocked("a headless run", "landlock", unfenceable, true)
	if got != want {
		t.Errorf("the refusal reads\n  %q\nwant\n  %q", got, want)
	}
	if firing := scheduleAutoBlocked("landlock", unfenceable, true); strings.Replace(firing, "a firing", "a headless run", 1) != got {
		t.Errorf("the two unattended surfaces word the same verdict differently:\n  %q\n  %q", firing, got)
	}

	// The cells that are not a refusal: a backend that can fence, and a posture that asked for no
	// confinement at all (the user's own explicit loosen, never blocked).
	if blocked := probe.AutoUnattendedBlocked("a headless run", "landlock", apogee.ConfinementCaps{FSWrite: true}, true); blocked != "" {
		t.Errorf("a fenceable host was refused auto: %q", blocked)
	}
	if blocked := probe.AutoUnattendedBlocked("a headless run", "deny", unfenceable, false); blocked != "" {
		t.Errorf("an unconfined run was refused auto: %q", blocked)
	}
}

// The degraded cell — auto, confinement asked for, a backend that cannot fence — is where the TUI
// prints probe.DegradedNotice and the session runs on, because every gated command falls back to
// approval. A headless run has no approval to fall back to, so the SAME cell is a refusal here.
//
// This is the routing claim, and the reason no degradation notice is printed by this command:
// wherever DegradedNotice would speak, the run never starts, and the notice's remedies (`/confine
// off`) are slash commands nobody is present to type. If the two predicates ever drift apart, this
// test fails rather than leaving a headless run silently gating every write.
func TestHeadlessAutoDegradedCellIsARefusalNotANotice(t *testing.T) {
	for _, caps := range []apogee.ConfinementCaps{
		{},
		{FSWrite: true},
		{NetworkEgress: true},
		{FSWrite: true, NetworkEgress: true},
	} {
		confiner := fakeConfiner{caps: caps}
		degraded := probe.DegradedNotice(probe.BackendName(confiner), caps, apogee.ModeAuto, true)

		t.Run(probe.CapabilityLine(probe.BackendName(confiner), caps), func(t *testing.T) {
			stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
			_, errOut, err := headlessRunOn(t, stub, nil, confiner, "", "--mode", "auto", "a prompt")

			if degraded == "" {
				if err != nil {
					t.Fatalf("a host with nothing to degrade about refused the run: %v", err)
				}
				return
			}
			if err == nil || exitCodeFor(err) != exitNotStarted {
				t.Fatalf("the degraded cell did not refuse the run: err = %v (exit %d)", err, exitCodeFor(err))
			}
			if stub.called {
				t.Error("the runner ran in the cell the TUI only survives by asking a human")
			}
			if strings.Contains(errOut, "auto mode is gating terminal commands") || strings.Contains(errOut, "/confine off") {
				t.Errorf("the TUI's degradation notice was printed to a run that cannot act on it: %q", errOut)
			}
		})
	}
}

// The residual cell is the degraded cell's mirror in FSWrite, and the opposite decision: a backend
// that DOES fence — so the run is never refused — on a host where it knowingly leaves a write-class
// access open (truncate(2) at landlock ABI 1–2; connect(2) AF_UNIX, a same-user spawning service
// the box can still reach — ADR 0112). Nothing is gated and nothing falls back to approval, so
// there is nothing to refuse; what the fence does not stop is disclosed instead, on stderr, where
// it cannot contaminate the answer a pipeline reads off stdout. Each row names the exact clause its
// token must be worded with, so a row can never pass on another token's sentence.
//
// Both directions are driven through the confiner seam rather than read off this machine's kernel,
// because the silent half is the half a real host almost always lands in: a suite that only ever
// saw a residual-free backend would pass with the print deleted.
func TestHeadlessAutoDisclosesTheFenceResidual(t *testing.T) {
	const disclosure = "cannot fence"

	tests := []struct {
		name string
		caps apogee.ConfinementCaps
		want bool
		// wantClause is the token's line exactly as the notice words it; "" on a silent row.
		wantClause string
	}{
		{
			name:       "a fence with a known hole in it discloses the hole",
			caps:       apogee.ConfinementCaps{FSWrite: true, Residuals: []string{"truncate(2)"}},
			want:       true,
			wantClause: "  truncate(2) — a confined command can still empty an existing file outside the workspace (kernel < 6.2)",
		},
		{
			name:       "a reachable unix socket discloses the spawn-elsewhere escape",
			caps:       apogee.ConfinementCaps{FSWrite: true, Residuals: []string{domain.ResidualUnixEgress}},
			want:       true,
			wantClause: "  connect(2) AF_UNIX — a same-user socket service (tmux; systemd-run, docker if not masked) can run commands outside the fence",
		},
		{
			name: "the network-class udp residual alone says nothing",
			caps: apogee.ConfinementCaps{FSWrite: true, NetworkEgress: true, Residuals: []string{domain.ResidualUDPEgress}},
		},
		{
			name: "a fence with no known hole says nothing",
			caps: apogee.ConfinementCaps{FSWrite: true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
			out, errOut, err := headlessRunOn(
				t, stub, nil, fakeConfiner{caps: tc.caps}, "", "--mode", "auto", "a prompt")
			if err != nil {
				t.Fatalf("headless: %v (stderr: %q)", err, errOut)
			}
			if !stub.called {
				t.Fatal("the runner did not run on a backend that can fence")
			}
			if got := strings.Contains(errOut, disclosure); got != tc.want {
				t.Errorf("residual disclosure on stderr = %v; want %v (stderr = %q)", got, tc.want, errOut)
			}
			if tc.want && !strings.Contains(errOut, tc.wantClause) {
				t.Errorf("the disclosure does not word its access as\n%s\n(stderr = %q)", tc.wantClause, errOut)
			}
			if strings.Contains(out, disclosure) {
				t.Errorf("the disclosure reached stdout, where a pipeline would read it as the answer: %q", out)
			}
			if !strings.Contains(out, "the answer") {
				t.Errorf("stdout = %q; want the run's answer, untouched", out)
			}
		})
	}
}

// The confined Auto headless run pre-warms the Windows label walk, behind the launch path's own
// gate — the two boot paths label the same tree at the same moment in their startup, so an
// unattended run does not stall on its first confined command the way a session no longer does.
//
// The claim needs the seam. platform.PrewarmLabelWalk is an empty function off Windows
// (internal/platform/prewarm_other.go), so a test that only watched the output would pass
// byte-for-byte against a tree that never calls it at all. Swapping prewarmLabelWalk is what turns
// "reached it" into an observable fact; the seam also carries the one deliberate difference from
// the launch path, which announces each progress line as a startup notice (stderr and the
// transcript) while this command writes to its own cobra stream, where the suite can see it.
//
// The gate's own truth table is not re-tested here: TestShouldPrewarmLabelWalk owns it, and the
// FSWrite-false cell is unreachable through this command — probe.AutoUnattendedBlocked refuses
// `--mode auto` under a confining config before the gate is ever consulted.
func TestHeadlessConfinedAutoPrewarmsTheLabelWalk(t *testing.T) {
	// A line the real off-Windows implementation would never print, so its presence on stderr can
	// only mean the writer this command handed the pre-warm was the command's own.
	const progressLine = "prewarm: walking the workspace"

	type prewarmCall struct {
		confiner  apogee.Confiner
		workspace string
	}

	t.Run("the run reaches the pre-warm with its own confiner and workspace", func(t *testing.T) {
		var calls []prewarmCall
		prev := prewarmLabelWalk
		prewarmLabelWalk = func(c apogee.Confiner, workspaceRoot string, out io.Writer) {
			calls = append(calls, prewarmCall{confiner: c, workspace: workspaceRoot})
			_, _ = io.WriteString(out, progressLine+"\n")
		}
		t.Cleanup(func() { prewarmLabelWalk = prev })

		stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
		_, errOut, err := headlessRunOn(
			t, stub, nil, fenceableHost, "", "--mode", "auto", "a prompt")

		if err != nil {
			t.Fatalf("headless: %v (stderr: %q)", err, errOut)
		}
		if len(calls) != 1 {
			t.Fatalf("the confined auto run pre-warmed %d times; want exactly 1", len(calls))
		}
		if calls[0].confiner != apogee.Confiner(fenceableHost) {
			t.Errorf("the pre-warm walked for %#v, not the confiner the run was given", calls[0].confiner)
		}
		if calls[0].workspace == "" {
			t.Error("the pre-warm was handed no workspace root, so it would label nothing")
		}
		if !strings.Contains(errOut, progressLine) {
			t.Errorf("the pre-warm's notice did not reach the command's stderr: %q", errOut)
		}
	})

	// And off Windows it costs the output nothing, because the real function is empty there: the
	// same invocation says exactly what it says with the branch replaced by a seam that does
	// nothing at all. This is the half that keeps every other test in this file honest — a
	// pre-warm that printed here would rewrite the expected stderr of the whole suite.
	t.Run("the real pre-warm adds no line off windows", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("on Windows the label walk is real work and reports its own progress")
		}
		silentRun := func(t *testing.T) string {
			t.Helper()
			stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
			_, errOut, err := headlessRunOn(
				t, stub, nil, fenceableHost, "", "--mode", "auto", "a prompt")
			if err != nil {
				t.Fatalf("headless: %v (stderr: %q)", err, errOut)
			}
			return errOut
		}

		prev := prewarmLabelWalk
		t.Cleanup(func() { prewarmLabelWalk = prev })

		prewarmLabelWalk = func(apogee.Confiner, string, io.Writer) {}
		withoutPrewarm := silentRun(t)
		prewarmLabelWalk = prev
		withPrewarm := silentRun(t)

		if withPrewarm != withoutPrewarm {
			t.Errorf("the real pre-warm changed this run's stderr: %q, want %q", withPrewarm, withoutPrewarm)
		}
	})
}

// What the command hands the runner: the resolved prompt, the roots this invocation was pointed
// at, and none of the delegates that assume a human — run.Once pins its own, and a Firing reaches
// no MCP server (ADR 0033/0034).
func TestHeadlessComposesTheRunnerSpec(t *testing.T) {
	stub := &stubRunner{}
	_, _, err := headlessRun(t, stub, "explain this repo")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}
	if !stub.called {
		t.Fatal("the runner did not run")
	}
	if stub.spec.Prompt != "explain this repo" {
		t.Errorf("Spec.Prompt = %q; want %q", stub.spec.Prompt, "explain this repo")
	}
	if stub.spec.ScheduleID != "" || stub.spec.ScheduleName != "" || stub.spec.Title != "" {
		t.Errorf("a bare headless run carries a Schedule identity or a title: %+v", stub.spec)
	}
	cfg := stub.spec.Config
	if cfg.Approver != nil || cfg.Asker != nil || cfg.Presenter != nil {
		t.Error("the command wired a delegate run.Once pins for itself")
	}
	// The Events sink is the ONE delegate the command does wire, and wiring it is not the same as
	// claiming run.Once's: Spec says the Config's sink is WRAPPED by the runner's tap, not replaced
	// (internal/run/run.go), so the command's own narration sink sits inside the tap rather than
	// displacing it. What must hold is that it is the headless one and nothing else.
	if _, ok := cfg.Events.(*narrationSink); !ok {
		t.Errorf("Config.Events = %T; want the headless narration sink", cfg.Events)
	}
	if cfg.Tools != nil {
		t.Error("the command wired a tool registry; with `sub-agents-choice:` unset a headless run " +
			"takes the engine's own")
	}
	if cfg.Confiner == nil {
		t.Error("no Confiner was wired; the run would not be fenced")
	}
	if cfg.WorkspaceDir == "" || cfg.ConfigDir == "" {
		t.Errorf("the state roots did not reach the Config: %+v", cfg)
	}
}

// The Parallel agents cap reaches this Driver too, resolved exactly as a session resolves it (ADR
// 0039 decision 2, ADR 0031's benchable-all-the-way-up): the bound entry's pin, else what the server
// advertises, else one delegation at a time.
func TestHeadlessInstallsTheParallelAgentsCap(t *testing.T) {
	pinnedServer := func(endpoint string) string {
		return "servers:\n  - name: testbox\n    endpoint: " + endpoint +
			"\n    parallel-agents: 3\nserver: testbox\n"
	}

	tests := []struct {
		name string
		// pinned writes the bound entry with a `parallel-agents:` pin; unpinned takes the default
		// startup server.
		pinned bool
		// props is what the server's /props reports; nil is a server that serves none.
		props *stubllm.Props
		want  int
	}{
		{name: "a pin decides, and the beat is taken anyway", pinned: true, props: &stubllm.Props{TotalSlots: 9}, want: 3},
		{name: "no pin takes what the server advertises", props: &stubllm.Props{TotalSlots: 4}, want: 4},
		{name: "no pin and a silent server is serial", want: 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
				Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}},
				Props:  tc.props,
			}})
			var configYAML string
			if tc.pinned {
				configYAML = pinnedServer(srv.URL)
			}

			stub := &stubRunner{}
			home := testConfigHomeOn(t, srv, configYAML)
			if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "a prompt"); err != nil {
				t.Fatalf("headless: %v", err)
			}
			if got := stub.spec.Config.ParallelAgents; got != tc.want {
				t.Errorf("Config.ParallelAgents = %d; want %d", got, tc.want)
			}
			if len(srv.Probes()) == 0 {
				t.Error("the composer took no beat; the round trip is unconditional because it IS the " +
					"liveness gate the unattended Drivers refuse a Firing on — a pin decides the VALUE, " +
					"it does not buy the run out of observing its server")
			}
		})
	}
}

// The Firing's beat IS the Monitor a session's heartbeat drives — the same provider.Discover under
// the same two probes — rather than a second discovery grown for the unattended Drivers (ADR 0031's
// Driver parity, as a tested fact). Read off the upstream: `apogee headless` leaves exactly the
// Monitor's probe pair in the stub's discovery log, the model list and then llama.cpp's /props, and
// the `total_slots` scripted on that /props is the width the run is composed at. The composition
// has no beat seam of its own any more — a nil firingInputs.beat dials the server (observeServer) —
// so there is nothing here to bite; the pin is what a second discovery would have to get past.
func TestHeadlessBeatIsTheRealMonitor(t *testing.T) {
	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}},
		Props:  &stubllm.Props{TotalSlots: 6},
	}})

	stub := &stubRunner{}
	if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, "", "a prompt"); err != nil {
		t.Fatalf("headless: %v", err)
	}

	var probed []string
	for _, probe := range srv.Probes() {
		probed = append(probed, probe.Path)
	}
	if want := []string{"/v1/models", "/props"}; !slices.Equal(probed, want) {
		t.Errorf("the Firing probed %v; want the Monitor's own pair %v, once — one beat, no retry, and no "+
			"discovery of the Driver's own", probed, want)
	}
	if got := stub.spec.Config.ParallelAgents; got != 6 {
		t.Errorf("Config.ParallelAgents = %d; want the 6 the server's /props reported through the Monitor's beat", got)
	}
}

// The effort wire dialect reaches this Driver too, on the same terms (ADR 0060, ADR 0031's
// benchable-all-the-way-up): the bound entry's forced `effort-dialect:`, else what discovery saw,
// else the zero — the historical `chat_template_kwargs` shape a request has always carried.
//
// It is asserted on the Config the CLI hands the runner because that IS this Driver's seam: an
// unattended run never rebinds, so the construction surface is the only place the dialect can be
// stated, and internal/agent's TestNewSeedsTheEffortDialectFromTheConfig carries the same value the
// rest of the way onto the wire. Before the seed existed every Firing sent the zero whatever the
// server read (2026-08-25 audit C-03).
func TestHeadlessSendsTheServersEffortDialect(t *testing.T) {
	forcedServer := func(endpoint string) string {
		return "servers:\n  - name: testbox\n    endpoint: " + endpoint +
			"\n    effort-dialect: off\nserver: testbox\n"
	}

	tests := []struct {
		name string
		// forced writes the bound entry with `effort-dialect: off`; unforced takes the default
		// startup server.
		forced bool
		// reasoning advertises the model with an OpenRouter-shaped `reasoning` object (it names
		// `supported_efforts`) — the tell discovery reads the reasoning dialect from
		// (internal/provider); false is a server with no tell.
		reasoning bool
		want      domain.EffortDialect
	}{
		{
			name:      "a forced effort-dialect: decides, whatever the beat saw",
			forced:    true,
			reasoning: true,
			want:      domain.EffortDialectOff,
		},
		{
			name:      "nothing forced takes the shape discovery saw",
			reasoning: true,
			want:      domain.EffortDialectReasoning,
		},
		{
			name: "nothing forced and a server with no tell keeps the historical shape",
			want: domain.EffortDialectNone,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			model := stubllm.DiscoveredModel{ID: headlessBeatModel}
			if tc.reasoning {
				model.Reasoning = &stubllm.ModelReasoning{SupportedEfforts: []string{"low", "high"}}
			}
			srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
				Models: []stubllm.DiscoveredModel{model},
			}})
			var configYAML string
			if tc.forced {
				configYAML = forcedServer(srv.URL)
			}

			stub := &stubRunner{}
			home := testConfigHomeOn(t, srv, configYAML)
			if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "a prompt"); err != nil {
				t.Fatalf("headless: %v", err)
			}
			if got := stub.spec.Config.EffortDialect; got != tc.want {
				t.Errorf("Config.EffortDialect = %q; want %q", got, tc.want)
			}
			if len(srv.Probes()) == 0 {
				t.Error("the composer took no beat; one observation is taken per Firing whatever the " +
					"bound entry pins, because that round trip is the liveness gate")
			}
		})
	}
}

// refusedDialTail is the last words of a refused dial as the OS words them — the tail the offline
// refusal ends on after notice.ServerOffline's stem and the dial's address. Pinning it, rather than
// only the stem, is what fails a refusal that lost the dial's own words.
func refusedDialTail() string {
	if runtime.GOOS == "windows" {
		return "actively refused it."
	}
	return "connection refused"
}

// The offline gate: a server that answered NOTHING refuses the run before a prompt is spent on it.
// An unattended run has nobody watching it fail, so sending into a dead endpoint costs a session
// record, a token budget and — on a schedule — a silent gap in the record where an answer was
// expected. The refusal is the never-started exit (2), the TUI's own wording, and no call to the
// runner at all.
//
// The condition is Beat.State.Answered and nothing weaker: false ONLY for a transport-level failure.
// Every server that returned ANY HTTP response keeps today's proceed-and-degrade, which the two rows
// below pin from the other side — a 429 on the model list, and a completions-only endpoint that
// serves no list at all, both of which answer completions perfectly well today.
//
// The sentence is pinned by its two ends even though all three Drivers now compose it through one
// helper (notice.ServerOffline): the composer keeps the wording identical, and this pin is what says
// what that wording IS, so a change to it fails here rather than reaching an operator's stderr
// unannounced. The middle is the dial's own words — a real Monitor's failure reads
// `apogee: model discovery: Get "…": dial tcp …: connection refused` — whose address and OS call a
// verbatim pin would tie the suite to; the tail end is the OS's own last words for a refused dial,
// pinned per OS (refusedDialTail). The zero Beat, which no server can produce, is pinned where a
// Beat can be dictated (TestRaiseRefusesWhenOffline, wire_firing_test.go); what the command EMITS on
// each output format is TestHeadlessOfflineRefusalIsOneSentenceOnEveryFormat below.
func TestHeadlessRefusesAServerThatAnsweredNothing(t *testing.T) {
	// A server that was there and is gone: the stub's port is known and nothing listens on it, so
	// the beat's dial is refused — the transport-level failure State.Answered is false for.
	srv := headlessBeatServer(t)
	srv.Close()

	stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
	out, _, err := headlessRunOn(t, stub, srv, fenceableHost, testConfigHomeOn(t, srv, ""), "a prompt")
	if err == nil {
		t.Fatal("a run whose server answered nothing was allowed to start")
	}
	// The refusal travels as the returned error: the command silences cobra's own error printing
	// (SilenceErrors) and main writes it to stderr, so the error's message IS the stderr line and
	// asserting on it is asserting on what the operator reads.
	wantLead := "cannot send — server offline (" + srv.URL + "): "
	if got := err.Error(); !strings.HasPrefix(got, wantLead) || !strings.HasSuffix(got, refusedDialTail()) {
		t.Errorf("the refusal reads %q; want %q…%q — the wording is the TUI's own "+
			"(upstreamBlockNote, internal/tui/heartbeat.go) and the two must not drift",
			got, wantLead, refusedDialTail())
	}
	if code := exitCodeFor(err); code != exitNotStarted {
		t.Errorf("exit code = %d; want %d — a run that never began is an invocation to fix, "+
			"not an outcome to read", code, exitNotStarted)
	}
	if stub.called {
		t.Error("the refused run still reached the runner; the whole point of the gate is that " +
			"no prompt is submitted and no record is written")
	}
	if out != "" {
		t.Errorf("stdout carried %q; a refused run answers nothing", out)
	}
}

// The refusal as the command EMITS it, on both output formats, against a server that is really
// gone: in text mode the returned error is the line main prints to stderr, in json mode the closing
// frame carries it as `error`, and the two are one sentence — one composer (notice.ServerOffline),
// one wording, so an operator reading stderr and a script reading the stream read the same refusal.
// It is asserted on what the command wrote, not on what the composer was fed: a pin on the routing's
// Beat.Failure handed to notice.ServerOffline says nothing about the line an operator sees.
//
// The zero Beat — State Absent with no Failure, the colon-less sentence — is not reachable from
// here: a real Monitor always carries the discovery error's text in Failure (internal/heartbeat), so
// no stubllm Script produces it. It is pinned where a Beat can be dictated, at the act that composes
// the refusal (TestRaiseRefusesWhenOffline, wire_firing_test.go).
func TestHeadlessOfflineRefusalIsOneSentenceOnEveryFormat(t *testing.T) {
	// The server was there and is gone: its port is known and nothing listens on it, so the beat's
	// dial is refused — the transport-level failure State.Answered is false for, reached without
	// waiting out the discovery timeout a held probe would cost (stubllm's Hang).
	srv := headlessBeatServer(t)
	srv.Close()
	wantLead := notice.ServerOffline(srv.URL, "") + ": "
	wantTail := refusedDialTail()

	textStub := &stubRunner{}
	textOut, textErrOut, textErr := headlessRunOn(t, textStub, srv, fenceableHost,
		testConfigHomeOn(t, srv, ""), "a prompt")
	jsonStub := &stubRunner{}
	jsonOut, jsonErrOut, jsonErr := headlessRunOn(t, jsonStub, srv, fenceableHost,
		testConfigHomeOn(t, srv, ""), "--format", "json", "a prompt")

	if textErr == nil || jsonErr == nil {
		t.Fatalf("a run whose server answered nothing was allowed to start (text err %v, json err %v)",
			textErr, jsonErr)
	}
	if textStub.called || jsonStub.called {
		t.Error("the refused run still reached the runner; the gate exists so no prompt is submitted")
	}
	// Text mode: the command returns the sentence and prints nothing of its own (SilenceErrors), so
	// the error IS the stderr line main writes. Its two ends are the gate's stem and the OS's own
	// last words for a refused dial (refusedDialTail); the middle is the dial's address and OS
	// call, which no verbatim pin may tie the suite to.
	if got := textErr.Error(); !strings.HasPrefix(got, wantLead) || !strings.HasSuffix(got, wantTail) {
		t.Errorf("text mode refuses with %q; want %q…%q", got, wantLead, wantTail)
	}
	if textOut != "" {
		t.Errorf("text mode wrote %q to stdout; a refused run answers nothing", textOut)
	}
	// JSON mode: the stream is the closing frame alone, and its `error` is the very sentence the
	// text path returns — not a paraphrase, not a wrapped one.
	lines := jsonEventLines(t, jsonOut)
	if len(lines) != 1 {
		t.Fatalf("json mode wrote %d lines; a refusal ahead of the opening frame is the closing "+
			"frame alone: %q", len(lines), jsonOut)
	}
	_, data := finishedFrame(t, lines)
	wantExitCode(t, data, exitNotStarted)
	frameErr, _ := data["error"].(string)
	if frameErr != textErr.Error() {
		t.Errorf("the closing frame's error is %q; want the text path's own %q — one composer, one sentence",
			frameErr, textErr.Error())
	}
	if !strings.HasPrefix(frameErr, wantLead) || !strings.HasSuffix(frameErr, wantTail) {
		t.Errorf("the closing frame's error is %q; want %q…%q", frameErr, wantLead, wantTail)
	}
	// Neither stderr carries the sentence: main prints it in text mode and the frame carries it in
	// json mode, so a line from the command itself would make the operator read the refusal twice.
	for name, errOut := range map[string]string{"text": textErrOut, "json": jsonErrOut} {
		if strings.Contains(errOut, "server offline") {
			t.Errorf("%s mode's stderr carried the refusal itself: %q", name, errOut)
		}
	}
}

// The other side of the gate: a server that ANSWERED runs, whatever it answered. A 429 on the model
// list is the server saying "not now" rather than "not here" (internal/heartbeat's Throttled state),
// and a completions-only endpoint that advertises no list at all was never unreachable — both served
// completions before this gate existed and both must go on serving them. The home pins the model,
// because a server that answered without naming one has nothing for an unpinned run to bind
// (TestHeadlessRefusesAnUnpinnedRunTheServerNamedNoModelFor) and this test is about the gate.
func TestHeadlessRunsAgainstAServerThatAnsweredAtAll(t *testing.T) {
	tests := []struct {
		name      string
		discovery stubllm.Discovery
	}{
		{
			name:      "a throttled model list still answered",
			discovery: stubllm.Discovery{Status: http.StatusTooManyRequests},
		},
		{
			name:      "a server that serves no model list still answered",
			discovery: stubllm.Discovery{Status: http.StatusNotFound},
		},
		{
			name: "a healthy server, for the floor",
			discovery: stubllm.Discovery{
				Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}},
				Props:  &stubllm.Props{TotalSlots: 2},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := stubllm.New(t, stubllm.Script{Discovery: tc.discovery})

			stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
			home := testConfigHomeOn(t, srv, "servers:\n  - name: "+testServerName+"\n    endpoint: "+srv.URL+
				"\n    model: "+headlessBeatModel+"\nserver: "+testServerName+"\n")
			out, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "a prompt")
			if err != nil {
				t.Fatalf("headless refused a server that answered: %v", err)
			}
			if !stub.called {
				t.Error("the run never reached the runner; only a beat that answered NOTHING refuses")
			}
			if !strings.Contains(out, "the answer") {
				t.Errorf("stdout = %q; the run should have answered", out)
			}
		})
	}
}

// With no model set anywhere — no `model:` on the entry, no --model, no APOGEE_MODEL — a run binds
// the model the server says it is serving, as `apogee --help` promises. The real engine runs here,
// run.Once against a scripted upstream, because the defect was the engine refusing an unbound
// model: a stub of the run would compose the Config and never reach that refusal.
func TestHeadlessUnpinnedRunBindsTheServedModel(t *testing.T) {
	srv := stubllm.New(t, stubllm.Script{
		Model: headlessBeatModel,
		Turns: []stubllm.Turn{{Text: "the answer"}},
	})
	assertNoAmbientApogeeConfig(t)
	t.Setenv(config.EnvMode, "")
	t.Setenv(config.EnvModel, "")
	// Naming off: a second request would be a second thing to script, and this case is about the
	// model the run binds, not about how many requests it makes.
	home := testConfigHomeOn(t, srv, "auto-title: false\n")

	cmd := newHeadlessCommandWith(headlessDeps{runner: run.Once})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", home, "--workspace", e2eWorkspace(t), "--format", "json", "a prompt"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("headless: %v (stderr: %q)", err, errBuf.String())
	}

	lines := jsonEventLines(t, outBuf.String())
	if len(lines) == 0 || lines[0]["event"] != "run_started" {
		t.Fatalf("the stream does not open with run_started:\n%s", outBuf.String())
	}
	started, _ := lines[0]["data"].(map[string]any)
	if got := started["model"]; got != headlessBeatModel {
		t.Errorf("run_started names model %v; want the served %q", got, headlessBeatModel)
	}
	_, data := finishedFrame(t, lines)
	wantExitCode(t, data, 0)
	requests := srv.Requests()
	if len(requests) != 1 {
		t.Fatalf("the run made %d completion request(s); want 1", len(requests))
	}
	if got := requests[0].Model; got != headlessBeatModel {
		t.Errorf("the completion request named model %q; want the served %q", got, headlessBeatModel)
	}
}

// A server that answered its beat but named no model leaves an unpinned run nothing to send as, so
// the run is refused before anything is sent — exit 2, never-started — with a sentence that says
// how to fix it and carries the beat's own failure, so a 401 is named rather than read as a server
// serving nothing. It is never the engine's "no model is bound — Rebind" refusal.
func TestHeadlessRefusesAnUnpinnedRunTheServerNamedNoModelFor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		failure string
	}{
		{name: "a 401 on the model list", status: http.StatusUnauthorized, failure: "401"},
		{name: "no model list at all", status: http.StatusNotFound, failure: "404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Status: tc.status}})
			t.Setenv(config.EnvModel, "")

			stub := &stubRunner{}
			_, _, err := headlessRunOn(t, stub, srv, fenceableHost, testConfigHomeOn(t, srv, ""), "a prompt")
			if err == nil {
				t.Fatal("an unpinned run against a server naming no model was accepted")
			}
			if code := exitCodeFor(err); code != exitNotStarted {
				t.Errorf("exit code = %d; want %d (err: %v)", code, exitNotStarted, err)
			}
			if !errors.Is(err, errFiringNoActiveModel) {
				t.Errorf("err = %v; want the no-active-model refusal", err)
			}
			if !strings.Contains(err.Error(), tc.failure) {
				t.Errorf("err = %q; want the beat's own failure (%s) named", err, tc.failure)
			}
			if stub.called {
				t.Error("the runner ran with no model to send as")
			}
		})
	}
}

// The three bounds the bound entry carries reach this Driver as well, on the same terms every other
// per-entry fact does (ADR 0031's benchable-all-the-way-up): the window is the entry's own
// `context-window:` resolved over the top-level key — config.ResolveContextWindow, the same
// precedence a session's bind resolves — the share that window is split by is its
// `response-reserve:` resolved the same way (config.ResolveResponseReserve), and the reply ceiling is
// the entry's `max-output-tokens:` (ADR 0046). One configuration cannot mean two windows, or two
// splits of one window, depending on which Driver reads it.
//
// The unpinned row keeps the precedence honest in the other direction: an entry pinning nothing
// leaves the top-level keys answering for the window and the share, and leaves the cap at 0, where
// the engine derives it from the room its Budget reserves.
func TestHeadlessBudgetsAgainstTheBoundEntrysPins(t *testing.T) {
	tests := []struct {
		name        string
		entryKeys   string
		wantWindow  int
		wantOutput  int
		wantReserve float64
	}{
		{
			name: "the bound entry's own pins outrank the top-level key",
			entryKeys: "    context-window: 65536\n    max-output-tokens: 4096\n" +
				"    response-reserve: 0.35\n",
			wantWindow:  65536,
			wantOutput:  4096,
			wantReserve: 0.35,
		},
		{
			name:        "an entry pinning nothing leaves the top-level key answering",
			wantWindow:  16384,
			wantReserve: 0.25,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := headlessBeatServer(t)
			home := testConfigHomeOn(t, srv, "context-window: 16384\nresponse-reserve: 0.25\nservers:\n"+
				"  - name: testbox\n    endpoint: "+srv.URL+"\n"+tc.entryKeys+"server: testbox\n")

			stub := &stubRunner{}
			if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "a prompt"); err != nil {
				t.Fatalf("headless: %v", err)
			}
			if got := stub.spec.Config.Context.MaxContextTokens; got != tc.wantWindow {
				t.Errorf("Config.Context.MaxContextTokens = %d; want %d — the window this run budgets "+
					"against", got, tc.wantWindow)
			}
			if got := stub.spec.Config.Context.MaxOutputTokens; got != tc.wantOutput {
				t.Errorf("Config.Context.MaxOutputTokens = %d; want %d — the ceiling one reply of an "+
					"unattended run may reach", got, tc.wantOutput)
			}
			if got := stub.spec.Config.Context.ResponseReserveFraction; got != tc.wantReserve {
				t.Errorf("Config.Context.ResponseReserveFraction = %v; want %v — the share of that window "+
					"this run holds back for the reply", got, tc.wantReserve)
			}
		})
	}
}

// One run cannot hold two opinions about how it splits its window. The headless path resolves the
// share once, writes it onto the copy rebindSpecFor reads (the overlay a session gets from
// liveSettings.rebindInputs, a seam this Driver never passes through), and the Config then reads the
// share back OFF the resulting RebindSpec — so what the spec states and what the run divides by are
// the same number by construction.
//
// The entry override is what makes the assertion bite: feed the spec the top-level share instead and
// the Config states 0.2 here, because it is the spec's own field it reads.
func TestHeadlessSpecStatesTheShareTheConfigDividesBy(t *testing.T) {
	const (
		topLevelShare = 0.2
		entryShare    = 0.35
	)
	srv := headlessBeatServer(t)
	home := testConfigHomeOn(t, srv, "response-reserve: 0.2\nservers:\n"+
		"  - name: testbox\n    endpoint: "+srv.URL+"\n    response-reserve: 0.35\n"+
		"server: testbox\n")

	stub := &stubRunner{}
	if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "a prompt"); err != nil {
		t.Fatalf("headless: %v", err)
	}
	got := stub.spec.Config.Context.ResponseReserveFraction
	if got == topLevelShare {
		t.Fatalf("Config.Context.ResponseReserveFraction = %v — the TOP-LEVEL share; the spec this "+
			"Config reads its share off must state the bound entry's %v", got, entryShare)
	}
	if got != entryShare {
		t.Errorf("Config.Context.ResponseReserveFraction = %v; want the entry-resolved %v that the "+
			"RebindSpec states — spec and Config must not drift apart", got, entryShare)
	}
}

// A headless run gets a scratch dir of its own, named after the record it will be saved under
// (residuals sweep item 6, 2026-08-24). It had none at all before: nothing on this path mints a
// session id, so the model was offered no writable scratch inside the box and put its working files
// wherever else it could reach — the workspace itself, under an Auto fence. The same start also
// sweeps the stale dirs the TUI's boot sweeps, because a host only ever driven headlessly never
// reaches that boot and would otherwise accumulate one dir per run forever.
func TestHeadlessRunGetsItsOwnScratchDirAndSweepsStaleOnes(t *testing.T) {
	srv := headlessBeatServer(t)
	home := testConfigHomeOn(t, srv, "")
	scratchRoot := filepath.Join(home, "scratch")
	stale := filepath.Join(scratchRoot, "2026-01-01T00-00-00-stale")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	aged := time.Now().Add(-scratchMaxAge - time.Hour)
	if err := os.Chtimes(stale, aged, aged); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	stub := &stubRunner{}
	if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "a prompt"); err != nil {
		t.Fatalf("headless: %v", err)
	}

	assertFiringScratchDir(t, stub.spec.RecordID, stub.spec.Config.ScratchDir, scratchRoot)
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a stale scratch dir survived a headless start (stat err = %v); a host driven only "+
			"headlessly never passes the TUI's boot sweep", err)
	}
}

// TestHeadlessRunSweepsStaleSnapshotDirs is the scratch test's twin for the undo stores (ADR
// 0074): a headless run opens a snapshot store per record and a host driven only headlessly never
// passes the TUI's boot, so the sweep that reclaims the stores earlier runs left behind has to run
// here — before this it ran nowhere on such a host, and the stores grew without bound. The stale
// store is backdated past the age rule alone (its record never existed, so the orphan rule would
// also fire); either is enough for the claim, which is that the sweep RUNS.
func TestHeadlessRunSweepsStaleSnapshotDirs(t *testing.T) {
	srv := headlessBeatServer(t)
	home := testConfigHomeOn(t, srv, "")
	stale := snapshotDirAt(t, filepath.Join(home, "snapshots"), "stale", time.Now().Add(-scratchMaxAge-time.Hour))

	stub := &stubRunner{}
	if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "a prompt"); err != nil {
		t.Fatalf("headless: %v", err)
	}

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a stale snapshot store survived a headless start (stat err = %v); a host driven only "+
			"headlessly never passes the TUI's boot sweep", err)
	}
}

// TestHeadlessStartupNoticesKeepTheirOrder pins the order a headless start says its notices in on
// stderr, now that the Driver host opens the roots, the confiner and the store: the skipped
// Project reaction first, then the config hygiene, then Auto's own sentence, then the share
// warning the session store owes. One run states all four: a Project config proposing a reaction
// nobody adopted, a plaintext api-key in the home's config.yaml, `confine-to-workspace: false`
// under `--mode auto`, and `sessions.share-group:` over that group-readable config.yaml.
func TestHeadlessStartupNoticesKeepTheirOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sessions.share-group is refused on Windows")
	}
	srv := headlessBeatServer(t)
	home := t.TempDir()
	body := "confine-to-workspace: false\n" +
		"sessions:\n  share-group: \"" + fmt.Sprint(os.Getegid()) + "\"\n" +
		"servers:\n  - name: " + testServerName + "\n    endpoint: " + srv.URL + "\n" +
		"    api-key: sk-plaintext\n" +
		"server: " + testServerName + "\n"
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatalf("chmod config.yaml: %v", err)
	}
	workspace := t.TempDir()
	writeProjectConfig(t, workspace, projectFmtReactionYAML)
	t.Setenv(config.EnvMode, "")

	stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
	cmd := newHeadlessCommandWith(headlessDeps{
		runner:   stub.once,
		confiner: func() apogee.Confiner { return fenceableHost },
	})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", home, "--workspace", workspace, "--mode", "auto", "a prompt"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("headless: %v\n%s", err, errOut.String())
	}

	stderr := errOut.String()
	notices := []struct{ name, marker string }{
		{"the skipped-reactions notice", "this run skips"},
		{"the hygiene notice", "is stored in plain text in"},
		{"the Auto sentence", unconfinedAutoWarning},
		{"the share warning", "group-readable"},
	}
	last := -1
	for _, n := range notices {
		at := strings.Index(stderr, n.marker)
		if at < 0 {
			t.Fatalf("%s (%q) is missing from stderr:\n%s", n.name, n.marker, stderr)
		}
		if at < last {
			t.Errorf("%s came before the notice it must follow:\n%s", n.name, stderr)
		}
		last = at
	}
}

// headlessSummarySession lifts the record id out of the summary line a headless run prints on
// stderr (`session: <id> · turns: N · denied: M`): the name the run's scratch dir carries.
var headlessSummarySession = regexp.MustCompile(`session: (\S+) · turns:`)

// TestHeadlessPlanRunWritesItsOwnScratchDir is the Firing half of the announced-scratch journey:
// a headless `--mode plan` run whose scripted model writes into the dir the orientation announced
// lands the file under the run's own scratch dir — named after its record, so the two share one
// sweep — and reports `denied: 0`. The count is the claim about WHO answered: the fail-safe denier
// counts only the gated actions it refused, and a scratch write in Plan is neither gated nor
// refused (ADR 0012 second loosen, 2026-09-14), so a Plan Firing that put its working files in
// its scratch dir does not read as a run that was told no.
//
// The real engine runs here — run.Once against a scripted upstream, not the stubRunner — because
// the claim is about the ladder's verdict on the announced path, which no stub of the run can
// vouch for.
func TestHeadlessPlanRunWritesItsOwnScratchDir(t *testing.T) {
	stub := stubllm.New(t, loadScript(t, "announced-scratch-write"))
	assertNoAmbientApogeeConfig(t)
	t.Setenv(config.EnvMode, "")

	home := eventLinesHome(t, stub.URL, stub.Model)
	cmd := newHeadlessCommandWith(headlessDeps{runner: run.Once})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", home, "--workspace", e2eWorkspace(t), "--mode", "plan", announcedScratchWritePrompt})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("headless: %v (stderr: %q)", err, errBuf.String())
	}
	stub.AssertConsumed(t)
	if un := stub.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate: %v", len(un), un)
	}

	stderr := errBuf.String()
	match := headlessSummarySession.FindStringSubmatch(stderr)
	if match == nil {
		t.Fatalf("stderr carries no summary line naming the record:\n%s", stderr)
	}
	if !strings.Contains(stderr, "denied: 0") {
		t.Errorf("the summary counts a denial; a scratch write in Plan is never the denier's to refuse:\n%s", stderr)
	}

	// The write the model sent named the announced dir, and that dir is the run's own: the one
	// under <home>/scratch that carries the record's id.
	scratch := announcedScratchWriteDir(t, stub)
	if scratch == "" {
		t.Fatal("no write_file call named the announced scratch dir; the capture went unmatched")
	}
	if want := filepath.Join(home, "scratch", match[1]); scratch != want {
		t.Errorf("the orientation announced %s; want the run's own scratch dir %s", scratch, want)
	}
	body, err := os.ReadFile(filepath.Join(scratch, "probe.txt"))
	if err != nil {
		t.Errorf("the scratch write did not reach %s: %v", scratch, err)
	} else if !strings.Contains(string(body), announcedScratchWriteMarker) {
		t.Errorf("%s/probe.txt holds %q; want the written content", scratch, string(body))
	}
	if strings.TrimRight(outBuf.String(), "\n") != "The scratch probe is written." {
		t.Errorf("stdout = %q; want the answer alone", outBuf.String())
	}
}

// Persistence is on by default and --no-save is the opt-out, expressed the only way internal/run
// reads it: a nil Store.
func TestHeadlessNoSaveDropsTheStore(t *testing.T) {
	t.Run("saved by default", func(t *testing.T) {
		stub := &stubRunner{}
		if _, _, err := headlessRun(t, stub, "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}
		if stub.spec.Store == nil {
			t.Error("Spec.Store is nil; a headless run is saved unless --no-save says otherwise")
		}
	})

	t.Run("--no-save", func(t *testing.T) {
		stub := &stubRunner{}
		if _, _, err := headlessRun(t, stub, "--no-save", "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}
		if stub.spec.Store != nil {
			t.Error("Spec.Store is set under --no-save; the run would be recorded")
		}
	})

	// The nil Store reaches the real runner as "keep no record" all the way down: with snapshots
	// otherwise in force (a home, git, the key on by default) the run still opens no
	// `snapshots/<id>` store under the home — the id IS minted, for the scratch dir, but a store
	// filed under a record nothing saves is one `apogee undo` could never name, and the sweep would
	// only take it down a day later. The closing frame says so in the snapshot package's own words,
	// and it is the JSON frame alone that carries the note: the text report prints no line for it.
	t.Run("--no-save opens no snapshot store", func(t *testing.T) {
		requireSnapshotStore(t)
		stub := stubllm.New(t, loadScript(t, "eventlines"))
		assertNoAmbientApogeeConfig(t)
		t.Setenv(config.EnvMode, "")

		home := eventLinesHome(t, stub.URL, stub.Model)
		cmd := newHeadlessCommandWith(headlessDeps{runner: run.Once})
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"--config", home, "--workspace", e2eWorkspace(t), "--format", "json", "--no-save", eventLinesPrompt})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("headless: %v (stderr: %q)", err, errBuf.String())
		}
		stub.AssertConsumed(t)

		envelope, data := finishedFrame(t, jsonEventLines(t, outBuf.String()))
		id, _ := envelope["session"].(string)
		if id == "" {
			t.Fatalf("run_finished's session = %v; want the id the run minted even though it saved nothing", envelope["session"])
		}
		if data["saved"] != false {
			t.Errorf("run_finished.saved = %v; want false under --no-save", data["saved"])
		}
		if data["undo_note"] != snapshot.ReasonNoRecord {
			t.Errorf("run_finished.undo_note = %v; want %q", data["undo_note"], snapshot.ReasonNoRecord)
		}
		if _, err := os.Stat(snapshot.Dir(home, id)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat %s: err = %v; want no store under the id of a run that kept no record", snapshot.Dir(home, id), err)
		}
		if _, err := os.Stat(filepath.Join(home, "snapshots")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat <home>/snapshots: err = %v; want the root never created by a --no-save run", err)
		}
	})
}

// --no-save says "record nothing of THIS run"; it never said "leave the store unswept". The host
// that only ever runs `apogee headless --no-save` is exactly the host that never passes the TUI's
// boot, so this command is the only beat on which its sessions.max-age / max-count is ever applied
// — and handing the sweep the nil record-writing store made that host the one host retention could
// not reach.
func TestHeadlessNoSaveStillAppliesTheRetentionPolicy(t *testing.T) {
	now := time.Now().UTC()

	// A home whose sessions store already holds one stale and one recent record, plus whatever
	// retention the caller configures. The store is built on the same <home>/sessions root the
	// command derives, so the sweep under test is walking these very files.
	seed := func(t *testing.T, srv *stubllm.Server, retention string) (home string, store *session.Store) {
		t.Helper()
		home = testConfigHomeOn(t, srv, retention)
		store = session.NewStore(filepath.Join(home, "sessions"))
		saveAt(t, store, "/ws", now.Add(-100*time.Hour), "stale")
		saveAt(t, store, "/ws", now.Add(-time.Hour), "recent")
		return home, store
	}

	remaining := func(t *testing.T, store *session.Store) []string {
		t.Helper()
		metas, err := store.List()
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		var titles []string
		for _, m := range metas {
			titles = append(titles, m.Title)
		}
		return titles
	}

	t.Run("--no-save sweeps and records nothing", func(t *testing.T) {
		srv := headlessBeatServer(t)
		home, store := seed(t, srv, "sessions:\n  max-age: 48h\n")

		stub := &stubRunner{}
		if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "--no-save", "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}

		if stub.spec.Store != nil {
			t.Error("Spec.Store is set under --no-save; the run would be recorded")
		}
		if got := remaining(t, store); !slices.Equal(got, []string{"recent"}) {
			t.Errorf("after a --no-save run the store holds %v; want only the recent record — "+
				"--no-save drops this run's record, not the retention policy", got)
		}
	})

	t.Run("retention unset removes nothing", func(t *testing.T) {
		srv := headlessBeatServer(t)
		home, store := seed(t, srv, "")

		stub := &stubRunner{}
		if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "--no-save", "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}

		if got := remaining(t, store); len(got) != 2 {
			t.Errorf("an unconfigured sweep left %v; want every record kept — retention is opt-in", got)
		}
	})

	t.Run("a saving run is unchanged", func(t *testing.T) {
		srv := headlessBeatServer(t)
		home, store := seed(t, srv, "sessions:\n  max-age: 48h\n")

		stub := &stubRunner{}
		if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}

		if stub.spec.Store == nil {
			t.Error("Spec.Store is nil; a headless run is saved unless --no-save says otherwise")
		}
		if got := remaining(t, store); !slices.Equal(got, []string{"recent"}) {
			t.Errorf("after a saving run the store holds %v; want only the recent record", got)
		}
	})

	// The regression guard: building the sweep store unconditionally must not make a --no-save run
	// materialise a sessions tree that was never there. --no-save promises no RECORD, and a first
	// run that leaves an empty <home>/sessions behind would be a new fact on disk.
	t.Run("no sessions directory is created", func(t *testing.T) {
		srv := headlessBeatServer(t)
		home := testConfigHomeOn(t, srv, "sessions:\n  max-age: 48h\n")

		stub := &stubRunner{}
		if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "--no-save", "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}

		if _, err := os.Stat(filepath.Join(home, "sessions")); !os.IsNotExist(err) {
			t.Errorf("a --no-save run created the sessions root (stat err = %v); the sweep reads a "+
				"store, it does not establish one", err)
		}
	})
}

// The answer goes to stdout alone; the summary — and the escape bytes the model's raw text may
// carry — never reach it.
func TestHeadlessOutputRouting(t *testing.T) {
	t.Run("the answer on stdout, the summary on stderr", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{SessionID: "s-42", FinalText: "the answer", Turns: 3, Denied: 2}}
		out, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.TrimRight(out, "\n") != "the answer" {
			t.Errorf("stdout = %q; want the answer alone", out)
		}
		for _, want := range []string{"session: s-42", "turns: 3", "denied: 2"} {
			if !strings.Contains(errOut, want) {
				t.Errorf("the summary does not state %q: %q", want, errOut)
			}
		}
		if strings.Contains(out, "turns:") {
			t.Errorf("the summary leaked onto stdout: %q", out)
		}
	})

	t.Run("an unsaved run omits the session segment", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
		_, errOut, err := headlessRun(t, stub, "--no-save", "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.Contains(errOut, "session:") {
			t.Errorf("an unsaved run claimed a record: %q", errOut)
		}
		if !strings.Contains(errOut, "turns: 1") {
			t.Errorf("the summary is missing: %q", errOut)
		}
	})

	t.Run("each sub-agent's fill is a stderr line, in order, before the summary", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			SessionID: "s-9", FinalText: "the answer", Turns: 4, Denied: 0,
			SubAgents: []run.SubAgentUsage{
				{Used: 12000, Limit: 32768, Task: "audit the issues"},
				{Used: 800, Limit: 32768, Task: "summarise the findings"},
			},
		}}
		out, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		first := strings.Index(errOut, "sub-agent: 12k/32k · audit the issues")
		second := strings.Index(errOut, "sub-agent: 800/32k · summarise the findings")
		summary := strings.Index(errOut, "turns: 4")
		if first < 0 || second < 0 {
			t.Fatalf("the per-run lines are missing or misspelled: %q", errOut)
		}
		if first > second {
			t.Errorf("the runs are not reported in finish order: %q", errOut)
		}
		if second > summary {
			t.Errorf("a per-run line printed after the summary: %q", errOut)
		}
		if strings.TrimRight(out, "\n") != "the answer" {
			t.Errorf("stdout = %q; want the answer alone", out)
		}
	})

	t.Run("a run that delegated nothing says nothing about sub-agents", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.Contains(errOut, "sub-agent:") {
			t.Errorf("a run with no delegation printed a sub-agent line: %q", errOut)
		}
	})

	// The self-hiding rule the TUI's cell keeps: a fill only means something beside its limit, so a
	// run whose window the Config never named is dropped rather than spelled against nothing. Its
	// neighbour still reports, so the drop is a skip and not an abort.
	t.Run("a run with no window is omitted rather than spelled against nothing", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 2,
			SubAgents: []run.SubAgentUsage{
				{Used: 9000, Limit: 0, Task: "no window here"},
				{Used: 4000, Limit: 32768, Task: "this one has one"},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.Contains(errOut, "no window here") {
			t.Errorf("a limitless reading was printed: %q", errOut)
		}
		if !strings.Contains(errOut, "sub-agent: 4k/32k · this one has one") {
			t.Errorf("the reportable run was dropped with it: %q", errOut)
		}
	})

	// The collapsed run header's rule, kept on the Driver that has no header: a named delegation is
	// reported by its name, an unnamed one by its task exactly as before names existed. The unnamed
	// expectation is spelled as a whole line rather than a substring, because "byte-identical to what
	// this line has always printed" is the actual claim.
	t.Run("a named delegation is reported by its name, an unnamed one by its task", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 3,
			SubAgents: []run.SubAgentUsage{
				{Used: 12000, Limit: 32768, Task: "audit the config loader", Name: "repo-scout"},
				{Used: 4000, Limit: 32768, Task: "summarise the findings"},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		lines := subAgentStderrLines(errOut)
		want := []string{
			"sub-agent: 12k/32k · repo-scout",
			"sub-agent: 4k/32k · summarise the findings",
		}
		if !slices.Equal(lines, want) {
			t.Errorf("sub-agent lines = %q; want %q", lines, want)
		}
		if strings.Contains(errOut, "audit the config loader") {
			t.Errorf("a named delegation printed its task beside the name: %q", errOut)
		}
	})

	// Routing a delegation to the Sub-agent server (ADR 0045) is shown on the one line this Driver
	// gives a run: the model it went to closes that line, and only when it is not the session's own —
	// which run.SubAgentUsage.Model has already decided, so an unrouted run prints the line headless
	// runs have always printed. The id is server-reported, so it is escape-stripped and clipped on
	// the terms every wire-sourced cell beside it gets.
	t.Run("a routed delegation closes its line with the model it ran on", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 3,
			SubAgents: []run.SubAgentUsage{
				{Used: 12000, Limit: 32768, Task: "audit the issues", Model: "qwen3-4b"},
				{Used: 4000, Limit: 32768, Task: "summarise the findings"},
				{Used: 4000, Limit: 32768, Name: "scout", Model: "sneaky\x1b[2Kmodel"},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.ContainsRune(errOut, 0x1b) {
			t.Errorf("an ESC byte reached stderr from a server-reported model: %q", errOut)
		}
		lines := subAgentStderrLines(errOut)
		want := []string{
			"sub-agent: 12k/32k · audit the issues · qwen3-4b",
			"sub-agent: 4k/32k · summarise the findings",
			"sub-agent: 4k/32k · scout · sneakymodel",
		}
		if !slices.Equal(lines, want) {
			t.Errorf("sub-agent lines = %q; want %q", lines, want)
		}
	})

	// The fill on that line is measured against the window the CHILD filled, which for a routed
	// delegation is the Sub-agent server's and not the session's (ADR 0045): run.SubAgentUsage.Limit
	// has already resolved which, so a small window shows as a small window instead of a routed run
	// reading as almost-empty against a session window it never had.
	t.Run("a routed delegation's fill reads against the window it filled", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 3,
			SubAgents: []run.SubAgentUsage{
				{Used: 7000, Limit: 8192, Task: "audit the issues", Model: "qwen3-4b"},
				{Used: 7000, Limit: 131072, Task: "summarise the findings"},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		lines := subAgentStderrLines(errOut)
		want := []string{
			"sub-agent: 7k/8k · audit the issues · qwen3-4b",
			"sub-agent: 7k/128k · summarise the findings",
		}
		if !slices.Equal(lines, want) {
			t.Errorf("sub-agent lines = %q; want %q", lines, want)
		}
	})

	// A name is raw model output on the same terms as the task, and it stands in the same slot: it is
	// folded to one line, stripped and clipped identically, and a "name" that is nothing but control
	// characters survives none of that — the task still shows rather than the slot going blank.
	t.Run("a delegation name is escape-stripped, clipped, and never blanks the slot", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 3,
			SubAgents: []run.SubAgentUsage{
				{Used: 4000, Limit: 32768, Task: "the task", Name: "safe\rname\tcol\nline"},
				{Used: 4000, Limit: 32768, Task: "the task", Name: strings.Repeat("n", 200)},
				{Used: 4000, Limit: 32768, Task: "the fallback task", Name: "\x1b\x07\x00"},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.ContainsRune(errOut, 0x1b) {
			t.Errorf("an ESC byte reached stderr: %q", errOut)
		}
		lines := subAgentStderrLines(errOut)
		if len(lines) != 3 {
			t.Fatalf("want three sub-agent lines; got %q", lines)
		}
		if lines[0] != "sub-agent: 4k/32k · safename col line" {
			t.Errorf("the name did not fold onto its own single line: %q", lines[0])
		}
		clipped := strings.TrimPrefix(lines[1], "sub-agent: 4k/32k · ")
		if n := len([]rune(clipped)); n != headlessTaskMax || !strings.HasSuffix(clipped, "…") {
			t.Errorf("the name printed %d runes (%q); want it clipped to %d with an ellipsis",
				n, clipped, headlessTaskMax)
		}
		if lines[2] != "sub-agent: 4k/32k · the fallback task" {
			t.Errorf("an all-escapes name blanked the slot instead of falling back: %q", lines[2])
		}
	})

	// The task is raw model output (internal/run says so in as many words), and this is its render
	// seam — the same seam the answer is stripped at, one stream over.
	t.Run("a sub-agent task is escape-stripped and clipped", func(t *testing.T) {
		long := strings.Repeat("t", 200)
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 2,
			SubAgents: []run.SubAgentUsage{
				{Used: 4000, Limit: 32768, Task: "safe \x1b]52;c;cGF5bG9hZA==\x07 " + long},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.ContainsRune(errOut, 0x1b) {
			t.Errorf("an ESC byte reached stderr: %q", errOut)
		}
		var line string
		for _, l := range strings.Split(errOut, "\n") {
			if strings.HasPrefix(l, "sub-agent:") {
				line = l
			}
		}
		task := strings.TrimPrefix(line, "sub-agent: 4k/32k · ")
		if n := len([]rune(task)); n != headlessTaskMax {
			t.Errorf("the task printed %d runes; want it clipped to %d: %q", n, headlessTaskMax, task)
		}
		if !strings.HasSuffix(task, "…") {
			t.Errorf("a clipped task does not say it was clipped: %q", task)
		}
	})

	// A task label shares its line with the reading it follows, so the two controls the answer keeps
	// fold to a space here instead of surviving: a newline would forge a second line, a tab would
	// re-column the one it is on, and a CR would rewind over the reading itself.
	t.Run("a sub-agent task cannot break the line it is printed on", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 2,
			SubAgents: []run.SubAgentUsage{
				{Used: 4000, Limit: 32768, Task: "shown\rhidden\tcolumn\nline"},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if !strings.Contains(errOut, "sub-agent: 4k/32k · shownhidden column line") {
			t.Errorf("the task did not fold onto its own single line: %q", errOut)
		}
	})

	// What the run SPENT, beside what it filled: one line for the Firing's own totals and one per
	// delegated run that accounted for anything, all of them ahead of the summary. A sub-agent's
	// spend line is named exactly as its fill line is, so the two read as one report.
	t.Run("cumulative usage prints per agent, before the summary", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			SessionID: "s-7", FinalText: "the answer", Turns: 4,
			Usage: run.Usage{Calls: 3, PromptTokens: 18000, CompletionTokens: 1200, TotalTokens: 19200},
			SubAgents: []run.SubAgentUsage{
				{
					Used: 12000, Limit: 32768, Task: "audit the issues", Name: "repo-scout",
					Usage: run.Usage{Calls: 2, PromptTokens: 11800, CompletionTokens: 200, TotalTokens: 12000},
				},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		// Spelled in the gauge's own coarse units (format.Tokens, the spelling the fill lines
		// above use), so a spend and a fill never read in two dialects on one report.
		main := strings.Index(errOut, "usage: calls 3 · prompt 18k · completion 1k · total 19k\n")
		child := strings.Index(errOut, "usage: calls 2 · prompt 12k · completion 200 · total 12k · repo-scout\n")
		summary := strings.Index(errOut, "turns: 4")
		if main < 0 || child < 0 {
			t.Fatalf("the usage lines are missing or misspelled: %q", errOut)
		}
		if main > child {
			t.Errorf("a delegated run's spend printed before the firing's own: %q", errOut)
		}
		if child > summary {
			t.Errorf("a usage line printed after the summary: %q", errOut)
		}
	})

	// The fill lines' self-hiding rule, applied to the reading this line carries: an agent that
	// accounted for no call has nothing to say about spend, and four zeros would say it wrongly.
	t.Run("an agent that counted no call prints no usage line", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 2,
			SubAgents: []run.SubAgentUsage{
				{Used: 4000, Limit: 32768, Task: "silent about its spend"},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.Contains(errOut, "usage:") {
			t.Errorf("a run that accounted for nothing printed a usage line: %q", errOut)
		}
		if !strings.Contains(errOut, "sub-agent: 4k/32k · silent about its spend") {
			t.Errorf("the fill line went with it: %q", errOut)
		}
	})

	// The cached share is a SUBSET of the prompt count that most Upstreams never report, so its
	// zero means "no breakdown was sent" rather than a spend of zero — it hides itself, unlike the
	// counters the line always carries. It rides both grains: the Firing's own line and a
	// delegate's, since a child's cache hits are its own spend to account for.
	t.Run("the cached share appears only when the server reported one", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			SessionID: "s-8", FinalText: "the answer", Turns: 2,
			Usage: run.Usage{
				Calls: 2, PromptTokens: 18000, CompletionTokens: 1200, TotalTokens: 19200,
				CachedPromptTokens: 12000,
			},
			SubAgents: []run.SubAgentUsage{
				{
					Used: 12000, Limit: 32768, Task: "audit the issues", Name: "repo-scout",
					Usage: run.Usage{Calls: 2, PromptTokens: 11800, CompletionTokens: 200, TotalTokens: 12000},
				},
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if !strings.Contains(errOut, "usage: calls 2 · prompt 18k · completion 1k · total 19k · cached 12k\n") {
			t.Errorf("the cached column is missing or misspelled: %q", errOut)
		}
		if !strings.Contains(errOut, "usage: calls 2 · prompt 12k · completion 200 · total 12k · repo-scout\n") {
			t.Errorf("a delegate that reported no cached share grew a cached column anyway: %q", errOut)
		}
	})

	// A server that reports the two parts and omits the sum leaves the total at zero, and the
	// shared token formatter spells a zero as nothing at all — which would leave the column
	// hanging. The line has already earned its place by counting a call, so the zero is spelled.
	t.Run("a zero counter is spelled rather than left blank", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 1,
			Usage: run.Usage{Calls: 1, PromptTokens: 900, CompletionTokens: 100},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if !strings.Contains(errOut, "usage: calls 1 · prompt 900 · completion 100 · total 0\n") {
			t.Errorf("the zero total is not spelled: %q", errOut)
		}
	})

	// What apogee itself put in front of the model at Turn 1 (ADR 0079), one line below the usage
	// lines: the estimate with its per-piece breakdown when nothing has been measured, and the
	// server's own Turn-1 count leading the estimate once one landed. The parenthesis lists only
	// the rows the report carries, and a Result with no rows — every stubbed run above — prints
	// no line at all, which is the usage line's own self-hiding rule.
	t.Run("the context cost line spells the estimate per piece", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 1,
			ContextCost: domain.ContextCost{
				Rows: []domain.ContextCostRow{
					{Name: "prompt", Bytes: 2560, Tokens: 640},
					{Name: "orientation", Bytes: 360, Tokens: 90},
					{Name: "tool menu", Bytes: 328, Tokens: 82},
				},
				Bytes: 3248, Tokens: 812,
			},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if !strings.Contains(errOut, "context cost: ~812 tokens (prompt 640 · orientation 90 · tool menu 82)\n") {
			t.Errorf("the context cost line is missing or misspelled: %q", errOut)
		}
	})

	t.Run("the context cost line leads with the measured count once one landed", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 1,
			ContextCost: domain.ContextCost{
				Rows:  []domain.ContextCostRow{{Name: "prompt", Bytes: 2560, Tokens: 640}},
				Bytes: 2560, Tokens: 640,
			},
			Turn1Usage: run.Usage{Calls: 1, PromptTokens: 1234},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if !strings.Contains(errOut, "context cost: 1234 tokens measured at turn 1 (estimate ~640)\n") {
			t.Errorf("the measured context cost line is missing or misspelled: %q", errOut)
		}
	})

	t.Run("a run with no context cost rows prints no context cost line", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 1,
			Usage: run.Usage{Calls: 1, PromptTokens: 900, CompletionTokens: 100},
		}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.Contains(errOut, "context cost:") {
			t.Errorf("a Result with no rows grew a context cost line: %q", errOut)
		}
	})

	t.Run("terminal escapes are stripped from the answer", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{FinalText: "safe \x1b]52;c;cGF5bG9hZA==\x07 text", Turns: 1}}
		out, _, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.ContainsRune(out, 0x1b) {
			t.Errorf("an ESC byte reached stdout: %q", out)
		}
		if !strings.Contains(out, "safe ") || !strings.Contains(out, " text") {
			t.Errorf("the strip ate ordinary text: %q", out)
		}
	})
}

// TestClipSubAgentTaskPrintsAnExactFitWhole pins where the sub-agent label's fit test sits: the
// ellipsis is spent from headlessTaskMax rather than added past it, but only a label LONGER than
// the cap pays for it — one of exactly headlessTaskMax runes prints whole, not clipped to make room
// for a mark it does not need. Runes, not bytes, so a multibyte label fits on the same terms.
func TestClipSubAgentTaskPrintsAnExactFitWhole(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"under the cap", strings.Repeat("a", headlessTaskMax-1), strings.Repeat("a", headlessTaskMax-1)},
		{"exactly the cap", strings.Repeat("a", headlessTaskMax), strings.Repeat("a", headlessTaskMax)},
		{"exactly the cap, multibyte", strings.Repeat("é", headlessTaskMax), strings.Repeat("é", headlessTaskMax)},
		{"one past the cap", strings.Repeat("a", headlessTaskMax+1), strings.Repeat("a", headlessTaskMax-1) + "…"},
		{"one past the cap, multibyte", strings.Repeat("é", headlessTaskMax+1), strings.Repeat("é", headlessTaskMax-1) + "…"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := clipSubAgentTask(tc.in); got != tc.want {
				t.Errorf("clipSubAgentTask(%d runes) = %q, want %q", len([]rune(tc.in)), got, tc.want)
			}
		})
	}
}

// TestHeadlessPrintsTheContextFileNotices is this Driver's half of the context-files parity call:
// what a session narrates in its transcript, an unattended run says on stderr — every notice, the
// plain record of what loaded as much as the two anomalies, because a script's operator has no
// transcript to scroll back through.
//
// The wanted strings come from notice.ContextFileNotices itself rather than from a hand-typed copy,
// deliberately: the point of the shared composer is that the two Drivers cannot drift, and a test
// that re-spells the sentences here would let headless drift from the TUI while staying green.
func TestHeadlessPrintsTheContextFileNotices(t *testing.T) {
	// One of each kind the composer distinguishes: a file that loaded, a file present but
	// unreadable, and standing content past its Budget share.
	report := domain.ContextFilesReport{
		Files: []domain.ContextFileNote{
			{Name: "AGENTS.md", Bytes: 3174},
			{Name: "BROKEN.md", Err: "permission denied"},
		},
		StandingTokens: 9000,
		SystemShare:    4000,
	}

	t.Run("every notice reaches stderr, and none of them stdout", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			SessionID: "s-11", FinalText: "the answer", Turns: 2, ContextFiles: report,
		}}
		out, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		want := notice.ContextFileNotices(report)
		if len(want) != 3 {
			t.Fatalf("the composer yielded %d notices, want 3 — the fixture no longer covers all three kinds", len(want))
		}
		summary := strings.Index(errOut, "turns: 2")
		prev := -1
		for _, n := range want {
			at := strings.Index(errOut, n.Text)
			if at < 0 {
				t.Errorf("stderr is missing the composed notice %q: %q", n.Text, errOut)
				continue
			}
			if at < prev {
				t.Errorf("the notices printed out of the composer's order: %q", errOut)
			}
			if at > summary {
				t.Errorf("a context notice printed after the summary: %q", errOut)
			}
			prev = at
			if strings.Contains(out, n.Text) {
				t.Errorf("a context notice leaked onto stdout: %q", out)
			}
		}
		if strings.TrimRight(out, "\n") != "the answer" {
			t.Errorf("stdout = %q; want the answer alone", out)
		}
	})

	t.Run("a zero-valued report adds no line at all", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.Contains(errOut, "context:") || strings.Contains(errOut, "standing system content") {
			t.Errorf("a workspace with no context files still said something: %q", errOut)
		}
	})

	// The placement that makes carrying the report worth anything: a Firing refused before submit
	// had already LOADED its context files, so the notices print ahead of the exit-2 refusal
	// rather than being swallowed by it.
	t.Run("a run that never started still reports what it loaded", func(t *testing.T) {
		stub := &stubRunner{
			res: run.Result{ContextFiles: report},
			err: errors.New("apogee: submit the firing's prompt: the endpoint refused"),
		}
		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err == nil {
			t.Fatal("a run that never started returned no error")
		}
		if code := exitCodeFor(err); code != exitNotStarted {
			t.Errorf("exit code = %d; want %d", code, exitNotStarted)
		}
		for _, n := range notice.ContextFileNotices(report) {
			if !strings.Contains(errOut, n.Text) {
				t.Errorf("the exit-2 refusal swallowed the notice %q: %q", n.Text, errOut)
			}
		}
		if strings.Contains(errOut, "turns:") {
			t.Errorf("a run that never started printed a summary: %q", errOut)
		}
	})
}

// TestHeadlessSaysWhenTheContextWindowIsUnknown is the unattended half of the sentence a session
// gets at its rebind seam. A headless run binds the `context-window:` pin, else the window its one
// beat observed (wire_firing.go; ADR 0024 decision 6, amended 2026-10-08) — so only a run whose
// server names no window and whose config pins none binds no window, and then the Budget is inactive
// and the oversize warning that would otherwise catch the same trouble can never fire, because it is
// gated on a system share that only a bound window gives (internal/domain/contextfile.go). Nothing
// else on this Driver says so.
//
// The wanted string is notice.WindowUnknown itself rather than a hand-typed copy: the point of one
// spelling is that the TUI and the unattended Drivers cannot drift.
func TestHeadlessSaysWhenTheContextWindowIsUnknown(t *testing.T) {
	t.Run("an unpinned run says it on stderr, and not on stdout", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{SessionID: "s-12", FinalText: "the answer", Turns: 1}}

		out, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if !strings.Contains(errOut, notice.WindowUnknown) {
			t.Errorf("stderr is missing the unknown-window line %q: %q", notice.WindowUnknown, errOut)
		}
		if strings.Contains(out, notice.WindowUnknown) {
			t.Errorf("the unknown-window line leaked onto stdout: %q", out)
		}
	})

	t.Run("an advertised window is bound and leaves nothing to say", func(t *testing.T) {
		srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
			Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}},
			Props:  &stubllm.Props{NCtx: 131072},
		}})
		stub := &stubRunner{res: run.Result{SessionID: "s-14", FinalText: "the answer", Turns: 1}}

		_, errOut, err := headlessRunOn(t, stub, srv, fenceableHost, "", "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.Contains(errOut, notice.WindowUnknown) {
			t.Errorf("a run whose server advertised a window said the window is unknown: %q", errOut)
		}
		if got := stub.spec.Config.Context.MaxContextTokens; got != 131072 {
			t.Errorf("the run binds Context.MaxContextTokens = %d, want the advertised 131072 — an "+
				"unpinned headless run binds the window its beat observed", got)
		}
	})

	t.Run("a pinned window leaves nothing to say", func(t *testing.T) {
		srv := headlessBeatServer(t)
		home := testConfigHomeOn(t, srv, "servers:\n  - name: testbox\n    endpoint: "+srv.URL+"\n"+
			"    context-window: 32768\nserver: testbox\n")
		stub := &stubRunner{res: run.Result{SessionID: "s-13", FinalText: "the answer", Turns: 1}}

		_, errOut, err := headlessRunOn(t, stub, srv, fenceableHost, home, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if strings.Contains(errOut, notice.WindowUnknown) {
			t.Errorf("a run bound to a pinned window said the window is unknown: %q", errOut)
		}
	})
}

// TestHeadlessReportsTheFilesTheRunWrote pins the end-of-run account of what a Firing CHANGED on
// disk: the header, one indented path per entry, on stderr and nowhere else. The block is what
// replaces the interactive /undo pane on a Driver that has no pane: it reads as a record of what
// happened and carries no verb column, and the revert it can offer rides a separate line with its
// own test (undo_test.go).
func TestHeadlessReportsTheFilesTheRunWrote(t *testing.T) {
	t.Run("the header and one indented path per entry reach stderr, and none of it stdout", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			SessionID: "s-9", FinalText: "the answer", Turns: 2,
			Wrote: []string{"/ws/new.go", "/ws/old.go"},
		}}

		out, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}

		header := strings.Index(errOut, "changed — 2 file(s) this run:\n")
		if header < 0 {
			t.Fatalf("stderr carries no written-files header: %q", errOut)
		}
		if !strings.Contains(errOut, "changed — 2 file(s) this run:\n  /ws/new.go\n  /ws/old.go\n") {
			t.Errorf("the paths are missing, unindented or out of write order: %q", errOut)
		}
		if summary := strings.Index(errOut, "turns: 2"); header > summary {
			t.Errorf("the written-files block printed after the summary: %q", errOut)
		}
		if strings.Contains(out, "changed — ") || strings.Contains(out, "/ws/new.go") {
			t.Errorf("part of the written-files block leaked onto stdout: %q", out)
		}
		if strings.TrimRight(out, "\n") != "the answer" {
			t.Errorf("stdout = %q; want the answer alone", out)
		}
	})

	// Silence is the honest report: a read-only run changed nothing, and a "0 files" header on
	// every plan-mode Firing would be noise on the Driver whose whole output gets grepped.
	t.Run("a run that recorded no write adds no line", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{FinalText: "the answer", Turns: 1}}

		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}

		if strings.Contains(errOut, "changed — ") {
			t.Errorf("a run that wrote nothing still announced a change: %q", errOut)
		}
	})

	// The undo pane's verbs describe UNDOING a change — a created file reads `delete`, a modified
	// one `restore`, a file touched since `skip` — which is the opposite account of this block's.
	// Borrowing that column would print `delete /ws/new.go` under a header saying the run wrote it.
	t.Run("no revert verb rides on any line", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			FinalText: "the answer", Turns: 1, Wrote: []string{"/ws/new.go"},
		}}

		_, errOut, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}

		for _, verb := range []string{"delete ", "restore ", "skip "} {
			if strings.Contains(errOut, verb) {
				t.Errorf("the revert verb %q reached the written-files block: %q", verb, errOut)
			}
		}
	})
}

// TestHeadlessSubAgentLineUsesTheGeneratedName pins this Driver's half of the naming journey (ADR
// 0068): a delegation the model left unnamed, named out of band while it ran, reaches headless as a
// run.SubAgentUsage whose Name is the generated one — and the line prints it exactly as it prints a
// name the call gave. That indistinguishability IS the claim: nothing here asks where the name came
// from, so the sibling rows are the byte-identical pin that a call-given name and an unnamed
// delegation still print the line they always printed.
func TestHeadlessSubAgentLineUsesTheGeneratedName(t *testing.T) {
	stub := &stubRunner{res: run.Result{
		FinalText: "the answer", Turns: 4,
		SubAgents: []run.SubAgentUsage{
			// Unnamed by its call, named by the naming call: run.go folds the generated
			// name onto this reading, so it arrives here in the same field as any other.
			{Used: 12000, Limit: 32768, Task: "audit the config loader", Name: "audit config keys"},
			{Used: 8000, Limit: 32768, Task: "read the manual", Name: "repo-scout"},
			{Used: 4000, Limit: 32768, Task: "summarise the findings"},
		},
	}}
	_, errOut, err := headlessRun(t, stub, "a prompt")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}
	lines := subAgentStderrLines(errOut)
	want := []string{
		"sub-agent: 12k/32k · audit config keys",
		"sub-agent: 8k/32k · repo-scout",
		"sub-agent: 4k/32k · summarise the findings",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("sub-agent lines = %q; want %q", lines, want)
	}
	if strings.Contains(errOut, "audit the config loader") {
		t.Errorf("a renamed delegation printed its task beside the generated name: %q", errOut)
	}
}

// The sanitizer's whole job as THIS Driver spends it, pinned character by character. The set and
// its reasons belong to internal/sanitize, which tests them exhaustively; what this table guards is
// that the two CLI-visible forms keep coming from that one helper — an escape sequence goes whole,
// a C0 control character is an instruction to the terminal rather than a character in the text,
// and a bidi one reorders the glyphs of a line printed beside a reading without touching a byte.
// Both forms drop the class;
// they differ only over the two controls prose is written with, which the answer keeps and a
// one-line label folds to a space.
func TestHeadlessStripEscapesDropsControlCharacters(t *testing.T) {
	for _, tc := range []struct {
		name     string
		in       string
		want     string // what the answer path prints
		wantLine string // what a sub-agent's task label prints
	}{
		{"plain text passes through untouched", "just an answer", "just an answer", "just an answer"},
		{"a CSI colour goes whole", "safe\x1b[31mred", "safered", "safered"},
		{"BEL rings the bell", "safe\x07text", "safetext", "safetext"},
		{"CR rewinds the line", "shown\rhidden", "shownhidden", "shownhidden"},
		{"CRLF leaves the newline behind", "first\r\nsecond", "first\nsecond", "first second"},
		{
			"an OSC 52 clipboard write goes whole",
			"safe \x1b]52;c;cGF5bG9hZA==\x07 text",
			"safe  text",
			"safe  text",
		},
		{"NUL, backspace and the rest of C0 go too", "a\x00b\x08c\x1fd", "abcd", "abcd"},
		{"DEL goes with them", "a\x7fb", "ab", "ab"},
		{"newline and tab are the answer's own", "para\n\nnext\tcolumn", "para\n\nnext\tcolumn", "para  next column"},
		{"non-ASCII text is not control text", "héllo — 世界 ✓", "héllo — 世界 ✓", "héllo — 世界 ✓"},
		{"the bidi set goes too: it reorders a line the CLI prints", "a\u202eb\u2066c\u200e", "abc", "abc"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := sanitize.StripEscapes(tc.in)
			if got != tc.want {
				t.Errorf("StripEscapes(%q) = %q; want %q", tc.in, got, tc.want)
			}
			for _, r := range got {
				if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || sanitize.BidiControl(r) {
					t.Errorf("StripEscapes(%q) left %#U behind: %q", tc.in, r, got)
				}
			}
			line := sanitize.StripEscapesToLine(tc.in)
			if line != tc.wantLine {
				t.Errorf("StripEscapesToLine(%q) = %q; want %q", tc.in, line, tc.wantLine)
			}
			for _, r := range line {
				if r < 0x20 || r == 0x7f || sanitize.BidiControl(r) {
					t.Errorf("StripEscapesToLine(%q) left %#U behind: %q", tc.in, r, line)
				}
			}
		})
	}
}

// The spelling this Driver's sub-agent lines are built from, pinned value by value at the CLI seam.
// internal/format owns the rule and tests it exhaustively; what this table guards is that the
// user-visible CLI strings keep coming from that one helper — a headless line is read by scripts,
// so a silent change of unit here is a change of interface. A count below one renders empty, which
// is why a zero-limit run is dropped upstream rather than printed as "9k/".
func TestHeadlessTokenSpellingMatchesTheGauge(t *testing.T) {
	for _, tc := range []struct {
		n    int
		want string
	}{
		{-1, ""},
		{0, ""},
		{1, "1"},
		{999, "999"},
		{1000, "1k"},
		{1999, "2k"},
		{18432, "18k"},
		{32768, "32k"},
	} {
		if got := format.Tokens(tc.n); got != tc.want {
			t.Errorf("format.Tokens(%d) = %q; want %q", tc.n, got, tc.want)
		}
	}
}

// captureProcessStreams swaps the process's REAL os.Stdout and os.Stderr for pipes while fn runs
// and returns what each one received. Wiring Cobra's own SetOut/SetErr cannot answer the question
// this file has to answer — which of the two streams a shell would find the answer on — because
// setting an out writer changes where Cobra's OutOrStderr fallback lands. Only the process streams
// tell the truth.
//
// Both pipes are drained concurrently so a write can never block on a full pipe buffer, and the
// originals are restored before the reads are joined.
func captureProcessStreams(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stderr pipe: %v", err)
	}

	var wg sync.WaitGroup
	var outBuf, errBuf bytes.Buffer
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = io.Copy(&outBuf, outR) }()
	go func() { defer wg.Done(); _, _ = io.Copy(&errBuf, errR) }()

	prevOut, prevErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	func() {
		defer func() { os.Stdout, os.Stderr = prevOut, prevErr }()
		fn()
	}()

	_ = outW.Close()
	_ = errW.Close()
	wg.Wait()
	_ = outR.Close()
	_ = errR.Close()
	return outBuf.String(), errBuf.String()
}

// The stream split as a SHELL sees it, over the process's real stdout and stderr with no out
// writer wired — the invocation `apogee headless "..." > answer.txt` actually performs.
//
// This is the guard on a mistake the earlier attempt made and the earlier test enshrined: Cobra's
// cmd.Println writes to OutOrStderr, so printing the product with it sends the answer to stderr
// everywhere except in a test that has called SetOut. Asserting on Cobra's buffers alone cannot
// catch that — this test would fail immediately if the print regressed to the Print family.
func TestHeadlessAnswerLandsOnTheProcessStdout(t *testing.T) {
	stub := &stubRunner{res: run.Result{SessionID: "s-7", FinalText: "the answer", Turns: 3, Denied: 1}}
	t.Setenv(config.EnvMode, "")

	configDir, workspace := testConfigHomeOn(t, headlessBeatServer(t), ""), t.TempDir()
	var runErr error
	stdout, stderr := captureProcessStreams(t, func() {
		cmd := newHeadlessCommandWith(headlessDeps{runner: stub.once})
		// Deliberately no SetOut: the fallback under test is the one every real run takes.
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"--config", configDir, "--workspace", workspace, "a prompt"})
		runErr = cmd.ExecuteContext(context.Background())
	})
	if runErr != nil {
		t.Fatalf("headless: %v (stderr: %q)", runErr, stderr)
	}

	if strings.TrimRight(stdout, "\n") != "the answer" {
		t.Errorf("process stdout = %q; want the answer and nothing else", stdout)
	}
	if strings.Contains(stderr, "the answer") {
		t.Errorf("the answer reached process stderr; a redirect of stdout would lose it: %q", stderr)
	}
	if !strings.Contains(stderr, "turns: 3") || !strings.Contains(stderr, "denied: 1") {
		t.Errorf("the summary is not on process stderr: %q", stderr)
	}
	if strings.Contains(stdout, "turns:") {
		t.Errorf("the summary reached process stdout: %q", stdout)
	}
}

// The live narration, over the same real process streams and the real engine: a scripted upstream
// makes one read_file call and then answers (testdata/stubllm/eventlines.yaml), and stderr carries
// the call's arrow line and its result's arrow line — in that order, and BEFORE the post-hoc block
// the run composes from Result — while stdout is still the answer alone. This is the guard on the
// stdout contract TestHeadlessAnswerLandsOnTheProcessStdout pins, now that the sink prints mid-run:
// a narration line that took OutOrStdout would break every pipeline reading the answer.
func TestHeadlessNarratesToolCallsLiveOnStderr(t *testing.T) {
	stub := stubllm.New(t, loadScript(t, "eventlines"))
	assertNoAmbientApogeeConfig(t)
	t.Setenv(config.EnvMode, "")

	workspace := e2eWorkspace(t)
	home := eventLinesHome(t, stub.URL, stub.Model)
	var runErr error
	stdout, stderr := captureProcessStreams(t, func() {
		cmd := newHeadlessCommandWith(headlessDeps{runner: run.Once})
		// Deliberately no SetOut: the fallback under test is the one every real run takes.
		cmd.SetIn(strings.NewReader(""))
		cmd.SetArgs([]string{"--config", home, "--workspace", workspace, eventLinesPrompt})
		runErr = cmd.ExecuteContext(context.Background())
	})
	if runErr != nil {
		t.Fatalf("headless: %v (stderr: %q)", runErr, stderr)
	}
	stub.AssertConsumed(t)

	if strings.TrimRight(stdout, "\n") != "The file says hello." {
		t.Errorf("process stdout = %q; want the answer and nothing else", stdout)
	}
	lines := strings.Split(stderr, "\n")
	call := slices.Index(lines, "→ read_file a.txt")
	result := slices.Index(lines, "← read_file ok")
	summary := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "turns:") })
	if call < 0 || result < 0 || summary < 0 {
		t.Fatalf("stderr lacks the call line (%d), the result line (%d) or the summary (%d):\n%s",
			call, result, summary, stderr)
	}
	if !(call < result && result < summary) {
		t.Errorf("stderr order is call %d, result %d, summary %d; want the narration in event order "+
			"and ahead of the post-hoc block:\n%s", call, result, summary, stderr)
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "→ ") || strings.HasPrefix(l, "← ") {
			if l != "→ read_file a.txt" && l != "← read_file ok" {
				t.Errorf("stderr carries an arrow line the one call does not account for: %q", l)
			}
		}
	}
}

// The exit-code convention this command introduces, end to end through the error type: 0 for a
// completed run, 1 for a run that started and failed, 2 for one that never started, 3 for one that
// reached its boundary with its final Turn abandoned.
func TestHeadlessExitCodes(t *testing.T) {
	t.Run("a completed run exits 0", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{SessionID: "s-1", FinalText: "done", Turns: 2, Denied: 4}}
		_, _, err := headlessRun(t, stub, "a prompt")
		if err != nil {
			t.Fatalf("a completed run returned an error: %v", err)
		}
	})

	t.Run("a failed run exits 1 and names the partial record", func(t *testing.T) {
		stub := &stubRunner{
			res: run.Result{SessionID: "s-2", FinalText: "half an answer", Turns: 1},
			err: errors.New("apogee: the firing was cancelled"),
		}
		out, _, err := headlessRun(t, stub, "a prompt")
		if err == nil {
			t.Fatal("a failed run returned no error")
		}
		if code := exitCodeFor(err); code != exitRunFailed {
			t.Errorf("exit code = %d; want %d", code, exitRunFailed)
		}
		if !strings.Contains(err.Error(), "partial run saved as s-2") {
			t.Errorf("the failure does not name the partial record: %q", err.Error())
		}
		if !strings.Contains(out, "half an answer") {
			t.Errorf("a failed run withheld what it salvaged: %q", out)
		}
	})

	t.Run("a faulted run exits 3 and says so on stdout, stderr and the error", func(t *testing.T) {
		// run.Once's shape for an abandoned final Turn: no error at all, a saved record, and
		// whatever the run last said on FinalText — which is exactly why the exit code and the
		// summary have to carry the fault, since nothing else about the Result looks unusual.
		stub := &stubRunner{res: run.Result{
			SessionID: "s-3",
			FinalText: "the run's last words",
			Turns:     2,
			Faulted:   true,
			Fault:     "the model returned an empty reply",
		}}
		out, errOut, err := headlessRun(t, stub, "a prompt")
		if err == nil {
			t.Fatal("a faulted run was reported as a success")
		}
		if code := exitCodeFor(err); code != exitRunFaulted {
			t.Errorf("exit code = %d; want %d", code, exitRunFaulted)
		}
		if !strings.Contains(err.Error(), "the model returned an empty reply") {
			t.Errorf("the fault does not name the reason: %q", err.Error())
		}
		if !strings.Contains(err.Error(), "partial run saved as s-3") {
			t.Errorf("the fault does not name the partial record: %q", err.Error())
		}
		if strings.TrimRight(out, "\n") != "the run's last words" {
			t.Errorf("stdout = %q; a faulted run still hands over what it said", out)
		}
		if !strings.Contains(errOut, "faulted") {
			t.Errorf("the summary does not say the run faulted: %q", errOut)
		}
	})

	t.Run("a run that both errored and faulted exits 1", func(t *testing.T) {
		// The failure is the more actionable of the two, so it keeps the exit code it has always
		// had: the fault branch sits behind the failure branch and never overrides it.
		stub := &stubRunner{
			res: run.Result{SessionID: "s-4", FinalText: "half an answer", Turns: 1, Faulted: true, Fault: "an empty reply"},
			err: errors.New("apogee: the firing was cancelled"),
		}
		_, _, err := headlessRun(t, stub, "a prompt")
		if err == nil {
			t.Fatal("a failed run returned no error")
		}
		if code := exitCodeFor(err); code != exitRunFailed {
			t.Errorf("exit code = %d; want %d", code, exitRunFailed)
		}
	})

	t.Run("a budget stop exits 4 and names the budget and the record", func(t *testing.T) {
		// run.Once's shape for a budget stop: no error, a saved record, the Turns kept, and the
		// budget named on Result.BudgetStop. The flag's value is what headless copied onto the Spec.
		stub := &stubRunner{res: run.Result{
			SessionID:  "s-5",
			Turns:      2,
			BudgetStop: &run.BudgetStop{Budget: run.BudgetMaxTurns, Limit: "2"},
		}}
		_, _, err := headlessRun(t, stub, "--max-turns", "2", "a prompt")
		if err == nil {
			t.Fatal("a budget stop was reported as a success")
		}
		if code := exitCodeFor(err); code != exitBudgetStop {
			t.Errorf("exit code = %d; want %d", code, exitBudgetStop)
		}
		const want = "apogee: run stopped at its max-turns budget (2) (partial run saved as s-5)"
		if err.Error() != want {
			t.Errorf("err = %q; want %q", err.Error(), want)
		}
		if got := stub.spec.Budget; got != (run.Budget{MaxTurns: 2}) {
			t.Errorf("run.Spec.Budget = %+v; want the --max-turns value and no wall-time budget", got)
		}
	})

	t.Run("a budget stop under --no-save names no record", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			Turns:      1,
			BudgetStop: &run.BudgetStop{Budget: run.BudgetMaxWallTime, Limit: "30m0s"},
		}}
		_, _, err := headlessRun(t, stub, "--no-save", "--max-wall-time", "30m", "a prompt")
		if code := exitCodeFor(err); err == nil || code != exitBudgetStop {
			t.Fatalf("err = %v; want exit %d", err, exitBudgetStop)
		}
		if want := "apogee: run stopped at its max-wall-time budget (30m0s)"; err.Error() != want {
			t.Errorf("err = %q; want %q", err.Error(), want)
		}
		if got := stub.spec.Budget; got != (run.Budget{MaxWallTime: 30 * time.Minute}) {
			t.Errorf("run.Spec.Budget = %+v; want the --max-wall-time value alone", got)
		}
	})

	t.Run("a run that faulted at its budget exits 3", func(t *testing.T) {
		// The fault outranks the budget: the run's last words are not an answer, and that is the
		// first thing a script must hear.
		stub := &stubRunner{res: run.Result{
			SessionID:  "s-6",
			Turns:      2,
			Faulted:    true,
			Fault:      "an empty reply",
			BudgetStop: &run.BudgetStop{Budget: run.BudgetMaxTurns, Limit: "2"},
		}}
		_, _, err := headlessRun(t, stub, "--max-turns", "2", "a prompt")
		if code := exitCodeFor(err); err == nil || code != exitRunFaulted {
			t.Fatalf("err = %v; want exit %d", err, exitRunFaulted)
		}
	})

	t.Run("no budget leaves the Spec unbounded", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{SessionID: "s-7", FinalText: "done", Turns: 1}}
		if _, _, err := headlessRun(t, stub, "a prompt"); err != nil {
			t.Fatalf("a completed run returned an error: %v", err)
		}
		if got := stub.spec.Budget; got != (run.Budget{}) {
			t.Errorf("run.Spec.Budget = %+v; want none when no layer set one", got)
		}
	})

	t.Run("a save failure after a good run still prints the answer", func(t *testing.T) {
		// run.Once's own shape for this case: the Result carries the answer and no record id,
		// and only the returned error reports that the record did not land.
		stub := &stubRunner{
			res: run.Result{FinalText: "the answer", Turns: 2},
			err: errors.New("apogee: save the firing's record: disk full"),
		}
		out, _, err := headlessRun(t, stub, "a prompt")
		if err == nil {
			t.Fatal("a save failure was swallowed")
		}
		if code := exitCodeFor(err); code != exitRunFailed {
			t.Errorf("exit code = %d; want %d", code, exitRunFailed)
		}
		if strings.TrimRight(out, "\n") != "the answer" {
			t.Errorf("stdout = %q; the answer must survive a failed save", out)
		}
		if strings.Contains(err.Error(), "partial run saved") {
			t.Errorf("a run with no record claimed one: %q", err.Error())
		}
	})

	t.Run("an unavailable auto never started, so it exits 2", func(t *testing.T) {
		stub := &stubRunner{err: apogee.ErrAutoUnavailable}
		_, errOut, err := headlessRun(t, stub, "--mode", "auto", "a prompt")
		if err == nil {
			t.Fatal("an unavailable auto was reported as a success")
		}
		if code := exitCodeFor(err); code != exitNotStarted {
			t.Errorf("exit code = %d; want %d", code, exitNotStarted)
		}
		if !strings.Contains(err.Error(), "filesystem-write confinement") {
			t.Errorf("the refusal is not the friendly one: %q", err.Error())
		}
		if strings.Contains(errOut, "turns:") {
			t.Errorf("a run that never started printed a summary: %q", errOut)
		}
	})

	t.Run("a construction refusal never started, so it exits 2", func(t *testing.T) {
		// run.Once's own shape for every pre-run exit: ZERO TURNS — no Turn was ever driven —
		// beside the error that says why. The commonest one in the field is a host whose config
		// never named an endpoint, and it must not be reported as a run that failed.
		stub := &stubRunner{err: errors.New("apogee: construct the firing's agent: apogee: Config.Endpoint is required")}
		out, errOut, err := headlessRun(t, stub, "a prompt")
		if err == nil {
			t.Fatal("a construction refusal was reported as a success")
		}
		if code := exitCodeFor(err); code != exitNotStarted {
			t.Errorf("exit code = %d; want %d", code, exitNotStarted)
		}
		if strings.Contains(errOut, "turns:") || strings.Contains(errOut, "sub-agent:") {
			t.Errorf("a run that never started printed a summary: %q", errOut)
		}
		if out != "" {
			t.Errorf("a run that never started wrote to stdout: %q", out)
		}
	})

	t.Run("an error carrying no code exits 1", func(t *testing.T) {
		if code := exitCodeFor(errors.New("something else went wrong")); code != 1 {
			t.Errorf("exit code = %d; want 1 for an ordinary error", code)
		}
		if code := exitCodeFor(nil); code != 1 {
			t.Errorf("exit code = %d; want the 1 default", code)
		}
	})
}

// jsonEventLines parses a `--format json` stdout into one map per line, failing the test on
// anything that is not a JSON object per line — that shape IS the contract's promise to a consumer
// (ADR 0075), so a stray prose line is a failure rather than something to skip past.
func jsonEventLines(t *testing.T, out string) []map[string]any {
	t.Helper()
	var parsed []map[string]any
	for _, raw := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if raw == "" {
			continue
		}
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("stdout carried a line that is not a JSON object: %q (%v)", raw, err)
		}
		parsed = append(parsed, line)
	}
	return parsed
}

// finishedFrame returns the single run_finished envelope and its data object, failing unless there
// is exactly one: "exactly one on every exit path" is the promise the funnel exists to keep, and a
// second one would be as broken as none.
func finishedFrame(t *testing.T, lines []map[string]any) (envelope, data map[string]any) {
	t.Helper()
	var found []map[string]any
	for _, line := range lines {
		if line["event"] == "run_finished" {
			found = append(found, line)
		}
	}
	if len(found) != 1 {
		t.Fatalf("stdout carried %d run_finished lines; want exactly 1", len(found))
	}
	data, ok := found[0]["data"].(map[string]any)
	if !ok {
		t.Fatalf("the closing frame carried no data object: %v", found[0])
	}
	return found[0], data
}

// wantExitCode asserts the closing frame's exit code, which is the one number a script driving the
// stream actually branches on.
func wantExitCode(t *testing.T, data map[string]any, want int) {
	t.Helper()
	if got := data["exit_code"]; got != float64(want) {
		t.Errorf("exit_code = %v; want %d", got, want)
	}
}

// The contract's central promise: EXACTLY ONE run_finished on every path out of the command, so a
// consumer never faces a stdout that simply stopped (ADR 0075 decision 5). The never-started
// refusals differ in where they happen — two before the run has an id at all, one after the id but
// before any sink, one after the sink is installed — and the frame has to land on each of them,
// which is what makes the funnel worth its own function rather than a frame per return.
func TestHeadlessFormatJSONFramesEveryExit(t *testing.T) {
	t.Run("an empty prompt refuses before the id is minted", func(t *testing.T) {
		stub := &stubRunner{}
		out, _, err := headlessRun(t, stub, "--format", "json")
		if err == nil {
			t.Fatal("an empty prompt was accepted")
		}
		lines := jsonEventLines(t, out)
		if len(lines) != 1 {
			t.Fatalf("stdout carried %d lines; a refusal ahead of the opening frame is the closing "+
				"frame alone: %q", len(lines), out)
		}
		envelope, data := finishedFrame(t, lines)
		wantExitCode(t, data, exitNotStarted)
		if envelope["session"] != nil {
			t.Errorf("session = %v; the run had no id when it was refused", envelope["session"])
		}
		if data["error"] == nil {
			t.Error("the closing frame of a refusal carries no error text")
		}
	})

	t.Run("a mode with nobody to ask refuses before the id is minted", func(t *testing.T) {
		stub := &stubRunner{}
		out, _, err := headlessRun(t, stub, "--format", "json", "--mode", "ask-before", "a prompt")
		if err == nil {
			t.Fatal("--mode ask-before was accepted")
		}
		lines := jsonEventLines(t, out)
		if len(lines) != 1 {
			t.Fatalf("stdout carried %d lines; want the closing frame alone: %q", len(lines), out)
		}
		_, data := finishedFrame(t, lines)
		wantExitCode(t, data, exitNotStarted)
	})

	t.Run("a composition refusal refuses with the id already minted", func(t *testing.T) {
		// firingConfig failing is the never-started class that sits BETWEEN the two above and the
		// offline gate below: the id has been minted and stamped on the stream, but the opening
		// frame is not written until the composition has come back, so the stream is the closing
		// frame alone and it still names the session. An unknown placeholder in `system-prompt-text`
		// is the cheapest way into it — the per-model half of the Config is what resolves the
		// prompt, and nothing earlier in the command reads that key at all.
		stub := &stubRunner{}
		srv := headlessBeatServer(t)
		home := testConfigHomeOn(t, srv, "system-prompt-text: \"hi {{bogus}}\"\n")
		out, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "--format", "json", "a prompt")
		if err == nil {
			t.Fatal("a config whose system prompt would not resolve was allowed to start")
		}
		if stub.called {
			t.Error("the runner ran; the composition never produced a Config to run it with")
		}
		lines := jsonEventLines(t, out)
		if len(lines) != 1 {
			t.Fatalf("stdout carried %d lines; a refusal ahead of the opening frame is the closing "+
				"frame alone: %q", len(lines), out)
		}
		envelope, data := finishedFrame(t, lines)
		wantExitCode(t, data, exitNotStarted)
		if envelope["session"] == nil {
			t.Error("session is null; the id was minted before the Config was composed")
		}
		if data["saved"] != false {
			t.Errorf("saved = %v; a refused run wrote no record", data["saved"])
		}
		if text, _ := data["error"].(string); !strings.Contains(text, "system-prompt-text") {
			t.Errorf("error = %v; want the config key the composition refused on", data["error"])
		}
	})

	t.Run("the offline gate refuses with the id already minted", func(t *testing.T) {
		// The one never-started class that happens AFTER the id exists and BEFORE any sink does:
		// the frame therefore names the session and still reports that nothing was saved. The
		// server is a closed stub, so the beat's dial is refused.
		srv := headlessBeatServer(t)
		srv.Close()

		stub := &stubRunner{}
		out, _, err := headlessRunOn(t, stub, srv, fenceableHost, testConfigHomeOn(t, srv, ""),
			"--format", "json", "a prompt")
		if err == nil {
			t.Fatal("a run whose server answered nothing was allowed to start")
		}
		lines := jsonEventLines(t, out)
		if len(lines) != 1 {
			t.Fatalf("stdout carried %d lines; want the closing frame alone: %q", len(lines), out)
		}
		envelope, data := finishedFrame(t, lines)
		wantExitCode(t, data, exitNotStarted)
		if envelope["session"] == nil {
			t.Error("session is null; the id was minted before the gate refused")
		}
		if data["saved"] != false {
			t.Errorf("saved = %v; a refused run wrote no record", data["saved"])
		}
	})

	t.Run("a run.Once pre-run exit refuses after the sink exists", func(t *testing.T) {
		// run.Once's own never-started shape: an error with ZERO turns behind it. It lands after
		// the opening frame has been written, so the stream is the two frames and nothing between.
		stub := &stubRunner{err: errors.New("apogee: construct the firing's agent: apogee: Config.Endpoint is required")}
		out, _, err := headlessRun(t, stub, "--format", "json", "a prompt")
		if err == nil {
			t.Fatal("a construction refusal was reported as a success")
		}
		lines := jsonEventLines(t, out)
		if len(lines) != 2 || lines[0]["event"] != "run_started" {
			t.Fatalf("stdout = %q; want the opening frame then the closing one", out)
		}
		_, data := finishedFrame(t, lines)
		wantExitCode(t, data, exitNotStarted)
	})

	t.Run("the opening frame names the resolved workspace", func(t *testing.T) {
		// `workspace` is what a consumer resolves every path in the stream against, so it is the
		// root resolveRoots settled on and not the string the flag carried: the flag may be
		// relative or unclean, and a frame that echoed it back would hand the consumer a path that
		// means something else in its own working directory.
		workspace := t.TempDir()
		stub := &stubRunner{res: run.Result{SessionID: "s-1", FinalText: "the answer", Turns: 1}}
		out, _, err := headlessRun(t, stub, "--format", "json",
			"--workspace", workspace+string(filepath.Separator)+".", "a prompt")
		if err != nil {
			t.Fatalf("a completed run returned an error: %v", err)
		}
		lines := jsonEventLines(t, out)
		if len(lines) != 2 || lines[0]["event"] != "run_started" {
			t.Fatalf("stdout = %q; want the opening frame then the closing one", out)
		}
		opened, ok := lines[0]["data"].(map[string]any)
		if !ok {
			t.Fatalf("the opening frame carried no data object: %v", lines[0])
		}
		if opened["workspace"] != workspace {
			t.Errorf("workspace = %v; want the resolved root %q", opened["workspace"], workspace)
		}
		if stub.spec.Config.WorkspaceDir != workspace {
			t.Errorf("the run was fenced to %q; want %q — the frame and the run must state one root",
				stub.spec.Config.WorkspaceDir, workspace)
		}
	})

	t.Run("a completed run brackets its outcome", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			SessionID: "s-1",
			FinalText: "the answer",
			Turns:     2,
			Wrote:     []string{"main.go"},
		}}
		out, _, err := headlessRun(t, stub, "--format", "json", "a prompt")
		if err != nil {
			t.Fatalf("a completed run returned an error: %v", err)
		}
		lines := jsonEventLines(t, out)
		if len(lines) != 2 || lines[0]["event"] != "run_started" {
			t.Fatalf("stdout = %q; want the opening frame then the closing one", out)
		}
		opened, ok := lines[0]["data"].(map[string]any)
		if !ok {
			t.Fatalf("the opening frame carried no data object: %v", lines[0])
		}
		if opened["session"] == "" || opened["session"] == nil {
			t.Error("the opening frame names no session")
		}
		if opened["mode"] != string(domain.ModePlan) {
			t.Errorf("mode = %v; want the default %q", opened["mode"], domain.ModePlan)
		}
		// The workspace the frame states is the root the run was actually driven in, read back off
		// the Config the runner was handed rather than recomposed here: one run has one workspace
		// for life (ADR 0075 decision 7), so the frame and the Config cannot be allowed to name two.
		if opened["workspace"] == "" || opened["workspace"] != stub.spec.Config.WorkspaceDir {
			t.Errorf("workspace = %v; want the root the run ran in, %q",
				opened["workspace"], stub.spec.Config.WorkspaceDir)
		}
		if opened["version"] != apogee.Version() {
			t.Errorf("version = %v; want the build string %q", opened["version"], apogee.Version())
		}
		_, data := finishedFrame(t, lines)
		wantExitCode(t, data, 0)
		if data["final_text"] != "the answer" {
			t.Errorf("final_text = %v; want the run's answer", data["final_text"])
		}
		if wrote, _ := data["wrote"].([]any); len(wrote) != 1 || wrote[0] != "main.go" {
			t.Errorf("wrote = %v; want the one path the run changed", data["wrote"])
		}
		if data["saved"] != true {
			t.Errorf("saved = %v; the run wrote a record", data["saved"])
		}
		if data["error"] != nil {
			t.Errorf("error = %v; a completed run failed at nothing", data["error"])
		}
	})

	t.Run("a failed run brackets the failure", func(t *testing.T) {
		stub := &stubRunner{
			res: run.Result{SessionID: "s-2", FinalText: "half an answer", Turns: 1},
			err: errors.New("apogee: the firing was cancelled"),
		}
		out, _, err := headlessRun(t, stub, "--format", "json", "a prompt")
		if err == nil {
			t.Fatal("a failed run returned no error")
		}
		_, data := finishedFrame(t, jsonEventLines(t, out))
		wantExitCode(t, data, exitRunFailed)
		text, _ := data["error"].(string)
		if !strings.Contains(text, "the firing was cancelled") {
			t.Errorf("error = %v; want the failure the run reported", data["error"])
		}
	})

	t.Run("a faulted run brackets the fault", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			SessionID: "s-3",
			FinalText: "the run's last words",
			Turns:     2,
			Faulted:   true,
			Fault:     "the model returned an empty reply",
		}}
		out, _, err := headlessRun(t, stub, "--format", "json", "a prompt")
		if err == nil {
			t.Fatal("a faulted run was reported as a success")
		}
		_, data := finishedFrame(t, jsonEventLines(t, out))
		wantExitCode(t, data, exitRunFaulted)
		if data["faulted"] != true {
			t.Errorf("faulted = %v; the final turn was abandoned", data["faulted"])
		}
		if data["fault"] != "the model returned an empty reply" {
			t.Errorf("fault = %v; want the reason the engine reported", data["fault"])
		}
	})

	t.Run("a budget stop brackets the budget", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{
			SessionID:  "s-5",
			Turns:      2,
			BudgetStop: &run.BudgetStop{Budget: run.BudgetMaxTurns, Limit: "2"},
		}}
		out, _, err := headlessRun(t, stub, "--format", "json", "--max-turns", "2", "a prompt")
		if err == nil {
			t.Fatal("a budget stop was reported as a success")
		}
		_, data := finishedFrame(t, jsonEventLines(t, out))
		wantExitCode(t, data, exitBudgetStop)
		want := map[string]any{"budget": "max-turns", "limit": "2"}
		if got := data["budget_stop"]; !reflect.DeepEqual(got, want) {
			t.Errorf("budget_stop = %v; want %v", got, want)
		}
		if text, _ := data["error"].(string); text != err.Error() {
			t.Errorf("error = %q; want the stderr line %q", text, err.Error())
		}
	})

	// A --recipe run whose workflow did not end in usable work is exit 1 even though the Firing
	// reached an answer and returned no error: the verdict is read off run.Result.Workflow.
	recipeExits := []struct {
		name     string
		workflow run.WorkflowOutcome
		want     int
		says     string
	}{
		{"a --recipe workflow that stopped exits 1",
			run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowStopped, Items: 2, Blocked: 0},
			exitRunFailed, "was stopped"},
		{"a --recipe workflow with every item blocked exits 1",
			run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFinished, Items: 2, Blocked: 2},
			exitRunFailed, "blocked (2 of 2)"},
		{"a --recipe workflow that failed exits 1",
			run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFailed},
			exitRunFailed, "failed"},
		{"a --recipe that never ran a workflow exits 1",
			run.WorkflowOutcome{},
			exitRunFailed, "did not run"},
		{"a --recipe workflow with one item not blocked exits 0",
			run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFinished, Items: 2, Blocked: 1},
			0, ""},
	}
	for _, tc := range recipeExits {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubRunner{res: run.Result{
				SessionID: "s-4", FinalText: "the model's answer", Turns: 1, Workflow: tc.workflow,
			}}
			out, _, err := headlessRun(t, stub, "--format", "json", "--recipe", "sweep", "src")
			_, data := finishedFrame(t, jsonEventLines(t, out))
			wantExitCode(t, data, tc.want)
			if tc.want == 0 {
				if err != nil {
					t.Fatalf("a workflow with an item not blocked failed the run: %v", err)
				}
				return
			}
			if err == nil || exitCodeFor(err) != tc.want {
				t.Fatalf("err = %v; want exit %d", err, tc.want)
			}
			text, _ := data["error"].(string)
			if !strings.Contains(text, "/sweep") || !strings.Contains(text, tc.says) {
				t.Errorf("error = %v; want the recipe named and %q", data["error"], tc.says)
			}
			if !strings.Contains(text, "partial run saved as s-4") {
				t.Errorf("error = %v; want the saved record named", data["error"])
			}
		})
	}
}

// TestHeadlessFormatJSONCarriesContextCost pins where the Context cost report rides the stream
// (ADR 0079): the closing frame's `context_cost` — the idle estimate with its per-piece rows —
// beside `turn1_prompt_tokens` / `turn1_cached_prompt_tokens`, the server's own Turn-1 count. The
// opening frame is untouched: it is written before the Agent that could measure anything exists,
// so a `context_cost` there could only ever be a zero.
func TestHeadlessFormatJSONCarriesContextCost(t *testing.T) {
	stub := &stubRunner{res: run.Result{
		SessionID: "s-1", FinalText: "the answer", Turns: 2,
		ContextCost: domain.ContextCost{
			Rows: []domain.ContextCostRow{
				{Name: "prompt", Bytes: 2560, Tokens: 640},
				{Name: "tool menu", Bytes: 328, Tokens: 82},
			},
			Bytes: 2888, Tokens: 722,
		},
		Turn1Usage: run.Usage{Calls: 1, PromptTokens: 1234, CachedPromptTokens: 100},
	}}
	out, _, err := headlessRun(t, stub, "--format", "json", "a prompt")
	if err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}
	lines := jsonEventLines(t, out)
	if lines[0]["event"] != "run_started" {
		t.Fatalf("the stream opens with %v, want run_started", lines[0]["event"])
	}
	if started, _ := lines[0]["data"].(map[string]any); started["context_cost"] != nil {
		t.Errorf("run_started carries context_cost = %v; the estimate rides the closing frame alone", started["context_cost"])
	}
	_, data := finishedFrame(t, lines)
	cost, ok := data["context_cost"].(map[string]any)
	if !ok {
		t.Fatalf("run_finished.context_cost = %v, want the report block", data["context_cost"])
	}
	if tokens, _ := cost["tokens"].(float64); tokens != 722 {
		t.Errorf("run_finished.context_cost.tokens = %v, want 722", cost["tokens"])
	}
	if rows, _ := cost["rows"].([]any); len(rows) != 2 {
		t.Errorf("run_finished.context_cost.rows = %v, want the two rows the Result carried", cost["rows"])
	}
	if got, _ := data["turn1_prompt_tokens"].(float64); got != 1234 {
		t.Errorf("run_finished.turn1_prompt_tokens = %v, want 1234", data["turn1_prompt_tokens"])
	}
	if got, _ := data["turn1_cached_prompt_tokens"].(float64); got != 100 {
		t.Errorf("run_finished.turn1_cached_prompt_tokens = %v, want 100", data["turn1_cached_prompt_tokens"])
	}
}

// TestHeadlessFormatJSONCarriesPricedSpend pins the priced Spend (money) on the closing frame (ADR
// 0093 under ADR 0075's additive v:2 rule): each usage frame carries `cost` (whole currency units,
// exact to the millionth), `currency` and `unpriced_calls`, and an unpriced reading writes the keys
// as zero values (0, "", its count) rather than dropping them or naming a currency for an amount
// nobody priced.
func TestHeadlessFormatJSONCarriesPricedSpend(t *testing.T) {
	stub := &stubRunner{res: run.Result{
		SessionID: "s-1", FinalText: "the answer", Turns: 2,
		Usage: run.Usage{
			Calls: 3, PromptTokens: 1800, CompletionTokens: 120, TotalTokens: 1920,
			CostMicros: 2_200, PricedCalls: 2, UnpricedCalls: 1,
		},
		Currency: "EUR",
		SubAgents: []run.SubAgentUsage{
			{
				Used: 1200, Limit: 32768, Task: "a priced child", Name: "scout",
				Usage: run.Usage{Calls: 1, PromptTokens: 1000, TotalTokens: 1000, CostMicros: 1_500_000, PricedCalls: 1},
			},
			{
				Used: 900, Limit: 32768, Task: "an unpriced child", Name: "local",
				Usage: run.Usage{Calls: 2, PromptTokens: 800, TotalTokens: 800, UnpricedCalls: 2},
			},
		},
	}}
	out, _, err := headlessRun(t, stub, "--format", "json", "a prompt")
	if err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}
	for _, want := range []string{
		`"cached_prompt_tokens":0,"cost":0.0022,"currency":"EUR","unpriced_calls":1}`,
		`"cached_prompt_tokens":0,"cost":1.5,"currency":"EUR","unpriced_calls":0}`,
		`"cached_prompt_tokens":0,"cost":0,"currency":"","unpriced_calls":2}`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("run_finished lost %s:\n%s", want, out)
		}
	}

	unpriced := &stubRunner{res: run.Result{
		SessionID: "s-2", FinalText: "the answer", Turns: 1, Currency: "EUR",
		Usage: run.Usage{Calls: 2, PromptTokens: 900, TotalTokens: 900, UnpricedCalls: 2},
	}}
	out, _, err = headlessRun(t, unpriced, "--format", "json", "a prompt")
	if err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}
	_, data := finishedFrame(t, jsonEventLines(t, out))
	usage, ok := data["usage"].(map[string]any)
	if !ok {
		t.Fatalf("run_finished.usage = %v, want the usage frame", data["usage"])
	}
	for key, want := range map[string]any{"cost": float64(0), "currency": "", "unpriced_calls": float64(2)} {
		got, present := usage[key]
		if !present || got != want {
			t.Errorf("run_finished.usage[%q] = %v (present %v), want %v always written", key, got, present, want)
		}
	}
}

// TestHeadlessUsageLinesSpellPricedSpend pins the text twin: a usage line whose reading had a priced
// call appends `spend <amount> <currency>`, led by "≥ " when part of that agent's calls ran
// unpriced, and a reading with no priced call grows no spend column at all — never "0.00".
func TestHeadlessUsageLinesSpellPricedSpend(t *testing.T) {
	stub := &stubRunner{res: run.Result{
		SessionID: "s-9", FinalText: "the answer", Turns: 2, Currency: "EUR",
		Usage: run.Usage{
			Calls: 3, PromptTokens: 18000, CompletionTokens: 1200, TotalTokens: 19200,
			CostMicros: 420_000, PricedCalls: 3,
		},
		SubAgents: []run.SubAgentUsage{
			{
				Used: 12000, Limit: 32768, Task: "audit the issues", Name: "repo-scout",
				Usage: run.Usage{
					Calls: 2, PromptTokens: 11800, CompletionTokens: 200, TotalTokens: 12000,
					CostMicros: 10_000, PricedCalls: 1, UnpricedCalls: 1,
				},
			},
			{
				Used: 4000, Limit: 32768, Task: "a local look", Name: "local-scout",
				Usage: run.Usage{Calls: 1, PromptTokens: 900, CompletionTokens: 100, TotalTokens: 1000, UnpricedCalls: 1},
			},
		},
	}}
	_, errOut, err := headlessRun(t, stub, "a prompt")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}
	for _, want := range []string{
		"usage: calls 3 · prompt 18k · completion 1k · total 19k · spend 0.42 EUR\n",
		"usage: calls 2 · prompt 12k · completion 200 · total 12k · spend ≥ 0.01 EUR · repo-scout\n",
		"usage: calls 1 · prompt 900 · completion 100 · total 1k · local-scout\n",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lost %q:\n%s", want, errOut)
		}
	}
}

// --format json replaces stdout and NOTHING else: every line this command narrates in its own voice
// still goes to stderr, exactly as it does on the text path, and the answer that used to be printed
// raw is now only in the stream (ADR 0075 decision 6).
func TestHeadlessFormatJSONKeepsStderrProse(t *testing.T) {
	stub := &stubRunner{res: run.Result{
		SessionID: "s-1",
		FinalText: "the answer",
		Turns:     2,
		Denied:    1,
		Wrote:     []string{"main.go"},
		Usage:     run.Usage{Calls: 1, PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
	}}
	out, errOut, err := headlessRun(t, stub, "--format", "json", "a prompt")
	if err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}
	for _, want := range []string{
		"session: s-1 · turns: 2 · denied: 1",
		"changed — 1 file(s) this run:",
		"usage: calls 1 · prompt 10 · completion 5 · total 15",
	} {
		if !strings.Contains(errOut, want) {
			t.Errorf("stderr lost %q; the prose path is unchanged under --format json:\n%s", want, errOut)
		}
	}
	for _, line := range jsonEventLines(t, out) {
		if line["event"] == nil {
			t.Fatalf("stdout carried a line that is not an Event line: %v", line)
		}
	}
	if strings.Contains(out, "\nthe answer\n") || strings.HasPrefix(out, "the answer\n") {
		t.Errorf("the raw answer was printed into the JSONL stream:\n%s", out)
	}
}

// Every Event the engine emits reaches the stream, once, in the order it was emitted and with the
// sequence unbroken — the promise a consumer reads a run back by. The emission order below IS the
// order ADR 0075 §4 lists the kinds in, which is why the expectation can be built from Kinds()
// rather than restated: a variant added to the contract without a line here fails this test.
//
// The delegation's phase event is emitted at Depth 1 because a child's events are the only ones
// that arrive from a nesting level this Driver never opened; they must reach the stream at their
// own depth rather than being flattened or dropped. The WireEvent and the SeamClosedEvent are here
// for the opposite reason: neither reaches the DEFAULT stream — the wire record is sink-only,
// excluded from the contract (decision 2), and the seam closure is held back until `--seams` opts
// the stream in — and neither consumes a seq, so their presence in the emission proves the
// exclusion instead of merely not testing it.
func TestHeadlessFormatJSONStreamsEveryEvent(t *testing.T) {
	stub := &stubRunner{res: run.Result{SessionID: "s-1", FinalText: "the answer", Turns: 1},
		emit: func(sink domain.EventSink) {
			for _, e := range []domain.Event{
				domain.TokenEvent{Text: "hel"},
				domain.ReasoningEvent{Text: "weighing it"},
				domain.StreamResetEvent{},
				domain.MessageEvent{Text: "done"},
				domain.ToolCallEvent{Call: domain.ToolCall{ID: "call-1", Tool: "read_file"}},
				domain.ToolResultEvent{Result: domain.ToolResult{CallID: "call-1", Content: "ok"}},
				domain.SubAgentPhaseEvent{
					EventBase: domain.EventBase{Depth: 1, Turn: 1, CallID: "call-9"},
					Phase:     domain.SubAgentStarted,
				},
				domain.SubAgentNamedEvent{Name: "docs sweep"},
				domain.ChildInterjectionEvent{Input: domain.UserInput{Text: "stop"}},
				domain.ApprovalEvent{Phase: domain.ApprovalRequested},
				domain.TurnEvent{},
				domain.ReactionFiredEvent{
					Reaction: "tool-call-repair",
					Origin:   domain.OriginEngine,
					Moment:   domain.MomentPostResponse,
					Action:   "retry",
				},
				domain.ErrorEvent{Source: "loop", Err: "a tool panicked"},
				domain.PruneEvent{Results: 3, Tokens: 1200},
				domain.RefClippedEvent{Ref: "@big.txt", Tokens: 32000, Absolute: true},
				domain.UsageEvent{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
				domain.AuditEvent{Tool: "terminal", CallID: "call-1", Decision: "allowed"},
				domain.WireEvent{Direction: domain.WireDirectionRequest, Payload: "{}"},
				domain.SeamClosedEvent{Seam: domain.MomentPostResponse, Fired: []string{"tool-call-repair"}},
				domain.UpstreamAttemptEvent{Server: "stub", Outcome: "ok"},
				domain.WorkflowPhaseEvent{Phase: domain.WorkflowStarted, Workflow: "wf-1", Name: "audit"},
				domain.MalformedChunksEvent{Count: 2},
				domain.SubAgentGroupEvent{Size: 2, Width: 1},
				domain.ContextEstimateEvent{Tokens: 900, Calibrated: true},
				domain.UpstreamSwitchedEvent{FromServer: "stub", ToServer: "spare", Seat: domain.UpstreamSeatSession},
				domain.TaskListEvent{Items: []domain.TaskItem{{Text: "read the spec", Done: true}}},
				domain.ContextCostEvent{Cost: domain.ContextCost{Rows: []domain.ContextCostRow{{Name: "prompt", Bytes: 40, Tokens: 10}}, Bytes: 40, Tokens: 10}},
				domain.MCPServerEvent{Server: "files", Transport: "stdio", Phase: domain.MCPServerConnected, Tools: 7},
				domain.UpstreamLoadingEvent{Server: "stub", Model: "stub-model"},
				domain.QuestionEvent{Request: domain.AskRequest{Question: "Which branch?", Choices: []string{"main"}}},
				domain.SnapshotEvent{ToolCallID: "call-1", Phase: domain.SnapshotCaptured, Bound: 64 << 20, Took: 3 * time.Second},
				domain.ReasoningCutEvent{Tokens: 8012, Chars: 32048, Limit: 8000},
			} {
				sink.Emit(e)
			}
		}}

	out, _, err := headlessRun(t, stub, "--format", "json", "a prompt")
	if err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}

	// The two frames bracket the thirty default-stream variants, in the contract's own order —
	// seam_closed is the one kind the default stream holds back.
	kinds := eventjson.Kinds()
	want := []string{"run_started"}
	for _, kind := range kinds[:len(kinds)-2] {
		if kind != "seam_closed" {
			want = append(want, kind)
		}
	}
	want = append(want, "run_finished")

	lines := jsonEventLines(t, out)
	var got []string
	for _, line := range lines {
		kind, _ := line["event"].(string)
		got = append(got, kind)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the stream carried\n%v\nwant\n%v", got, want)
	}

	for i, line := range lines {
		if line["seq"] != float64(i+1) {
			t.Errorf("line %d (%v) has seq %v; the sequence starts at 1 and never skips — a gap "+
				"means a lost line, and the excluded wire record and held-back seam closure must not consume one",
				i, line["event"], line["seq"])
		}
	}

	// The child's line is stamped with the child's identity; every other line with the run's own.
	for _, line := range lines[1 : len(lines)-1] {
		wantDepth := float64(0)
		if line["event"] == "sub_agent_phase" {
			wantDepth = 1
		}
		if line["depth"] != wantDepth {
			t.Errorf("%v carries depth %v; want %v", line["event"], line["depth"], wantDepth)
		}
	}
}

// seamsRunStub is the stub every `--seams` assertion drives: one tool call, bracketed by the two
// tool seams closing around it, the way the loop emits them. The seam closures are named by their
// SEAM here because that is what the engine emits; the line names them by the seam's closing
// notice, which is the spelling the assertions below use.
func seamsRunStub() *stubRunner {
	return &stubRunner{res: run.Result{SessionID: "s-1", FinalText: "the answer", Turns: 1},
		emit: func(sink domain.EventSink) {
			for _, e := range []domain.Event{
				domain.ToolCallEvent{Call: domain.ToolCall{ID: "call-1", Tool: "read_file"}},
				domain.SeamClosedEvent{Seam: domain.MomentPreToolExec},
				domain.ToolResultEvent{Result: domain.ToolResult{CallID: "call-1", Content: "ok"}},
				domain.SeamClosedEvent{Seam: domain.MomentPostToolResult, Fired: []string{"tool-result-repair"}},
			} {
				sink.Emit(e)
			}
		}}
}

// seamClosedLines returns the seam names of every seam_closed line on the stream, in order.
func seamClosedLines(t *testing.T, out string) []string {
	t.Helper()
	var seams []string
	for _, line := range jsonEventLines(t, out) {
		if line["event"] != "seam_closed" {
			continue
		}
		data, ok := line["data"].(map[string]any)
		if !ok {
			t.Fatalf("a seam_closed line carried no data object: %v", line)
		}
		seams = append(seams, fmt.Sprint(data["seam"]))
	}
	return seams
}

// `--seams` opts the stream into the seam_closed kind: the two tool seams that closed around the
// call arrive as lines of their own, named by the closing notice, and the frames still bracket
// the run — the opt-in adds lines and changes nothing about the contract around them.
func TestHeadlessSeamsEmitsSeamClosedLines(t *testing.T) {
	stub := seamsRunStub()

	out, _, err := headlessRun(t, stub, "--format", "json", "--seams", "a prompt")
	if err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}

	want := []string{
		string(domain.MomentPreToolExecFinished),
		string(domain.MomentPostToolResultFinished),
	}
	if got := seamClosedLines(t, out); !slices.Equal(got, want) {
		t.Errorf("seam_closed lines name %v; want %v\nstdout:\n%s", got, want, out)
	}

	lines := jsonEventLines(t, out)
	if lines[0]["event"] != "run_started" || lines[len(lines)-1]["event"] != "run_finished" {
		t.Errorf("the frames no longer bracket the run:\n%s", out)
	}
	_, data := finishedFrame(t, lines)
	wantExitCode(t, data, 0)
}

// Without the flag the same run writes no seam_closed line at all: the default stream is exactly
// what ADR 0076 A5 promised, and the tool call and its result still reach it.
func TestHeadlessFormatJSONOmitsSeamClosedByDefault(t *testing.T) {
	stub := seamsRunStub()

	out, _, err := headlessRun(t, stub, "--format", "json", "a prompt")
	if err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}

	if got := seamClosedLines(t, out); len(got) != 0 {
		t.Errorf("the default stream carried seam_closed lines %v; the kind is opt-in\nstdout:\n%s", got, out)
	}
	var kinds []string
	for _, line := range jsonEventLines(t, out) {
		kinds = append(kinds, fmt.Sprint(line["event"]))
	}
	want := []string{"run_started", "tool_call", "tool_result", "run_finished"}
	if !slices.Equal(kinds, want) {
		t.Errorf("stream kinds = %v; want %v", kinds, want)
	}
}

// `--seams` reaches only the Event lines, so asking for it under the text format is a usage
// mistake of the same class as an unknown `--format` value: refused in prose with the exact
// sentence a caller can act on, exit 2, and no run started.
func TestHeadlessSeamsWithoutJSONIsAUsageError(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "the default format", args: []string{"--seams", "a prompt"}},
		{name: "text named explicitly", args: []string{"--format", "text", "--seams", "a prompt"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubRunner{}
			out, _, err := headlessRun(t, stub, tc.args...)

			if err == nil {
				t.Fatal("--seams without --format json was accepted")
			}
			const want = "apogee headless: --seams needs --format json"
			if err.Error() != want {
				t.Errorf("refusal = %q; want %q", err.Error(), want)
			}
			if code := exitCodeFor(err); code != exitNotStarted {
				t.Errorf("exit code = %d; want %d (err: %v)", code, exitNotStarted, err)
			}
			if stub.called {
				t.Error("the runner ran for an invocation the flag check refused")
			}
			if out != "" {
				t.Errorf("a run that never started wrote to stdout: %q", out)
			}
		})
	}
}

// The prune is reported ONCE under json, on the stream, in the stream's vocabulary. The stderr
// sentence the text path prints is the same fact in a second vocabulary, and a consumer reading a
// machine stream has no use for it (ADR 0075 decision 6) — but the sink is still WRAPPED, not
// dropped, which is what keeps the Reaction Runner behind it fed.
func TestHeadlessFormatJSONSuppressesThePruneNotice(t *testing.T) {
	stub := &stubRunner{res: run.Result{SessionID: "s-1", FinalText: "the answer", Turns: 1},
		emit: func(sink domain.EventSink) {
			sink.Emit(domain.PruneEvent{Results: 3, Tokens: 1200})
		}}

	out, errOut, err := headlessRun(t, stub, "--format", "json", "a prompt")
	if err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}

	var pruned map[string]any
	for _, line := range jsonEventLines(t, out) {
		if line["event"] == "prune" {
			pruned = line
		}
	}
	if pruned == nil {
		t.Fatalf("the stream carries no prune line:\n%s", out)
	}
	data, ok := pruned["data"].(map[string]any)
	if !ok {
		t.Fatalf("the prune line carried no data object: %v", pruned)
	}
	if data["results"] != float64(3) || data["tokens"] != float64(1200) {
		t.Errorf("prune data = %v; want the 3 results and 1200 tokens the pass freed", data)
	}
	if strings.Contains(errOut, "pruned 3 tool results") {
		t.Errorf("the prune notice was printed as well as streamed:\n%s", errOut)
	}
}

// What the prune notice's silence under json says of the whole narration: a tool call, its result,
// a sub-agent phase, a clipped reference and a reasoning cut are each their own line on stdout
// there, so none of their stderr lines prints — the same fact told once (ADR 0075 decision 6). The
// stream is the positive control: the Events must have reached the encoder for their absence on stderr to
// mean suppression rather than a sink that never saw them.
func TestHeadlessFormatJSONSuppressesTheNarration(t *testing.T) {
	stub := &stubRunner{res: run.Result{SessionID: "s-1", FinalText: "the answer", Turns: 1},
		emit: func(sink domain.EventSink) {
			sink.Emit(domain.ToolCallEvent{Call: domain.ToolCall{
				ID: "call_1", Tool: "read_file", Arguments: json.RawMessage(`{"path":"a.txt"}`),
			}})
			sink.Emit(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "call_1", Content: "hello"}})
			sink.Emit(domain.SubAgentPhaseEvent{
				EventBase: domain.EventBase{Depth: 1, CallID: "call_2"},
				Phase:     domain.SubAgentStarted,
			})
			sink.Emit(domain.RefClippedEvent{Ref: "@big.txt", Tokens: 32000, Absolute: true})
			sink.Emit(domain.ReasoningCutEvent{Tokens: 8012, Chars: 32048, Limit: 8000})
		}}

	out, errOut, err := headlessRun(t, stub, "--format", "json", "a prompt")
	if err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}

	var kinds []string
	for _, line := range jsonEventLines(t, out) {
		kind, _ := line["event"].(string)
		kinds = append(kinds, kind)
	}
	for _, want := range []string{"tool_call", "tool_result", "sub_agent_phase", "ref_clipped", "reasoning_cut"} {
		if !slices.Contains(kinds, want) {
			t.Fatalf("the stream carries no %s line, so stderr's silence proves nothing:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(errOut, "\n") {
		if strings.HasPrefix(line, "→ ") || strings.HasPrefix(line, "← ") ||
			strings.HasPrefix(line, "sub-agent ") || strings.Contains(line, "clipped to") ||
			strings.HasPrefix(line, "reasoning cut off") {
			t.Errorf("the narration was printed as well as streamed: %q\n%s", line, errOut)
		}
	}
}

// The encoder is the OUTERMOST sink the command composes and the narration sink is what it
// wraps. Both halves matter: outermost is the only place a lossless, blocking write may sit —
// inside the Reaction Runner it would block a callback documented not to block (ADR 0075 decision
// 9) — and the wrap is what keeps every observer beneath it, the Reactions included, receiving
// Events.
func TestHeadlessFormatJSONEncoderIsOutermost(t *testing.T) {
	stub := &stubRunner{res: run.Result{SessionID: "s-1", FinalText: "the answer", Turns: 1}}
	if _, _, err := headlessRun(t, stub, "--format", "json", "a prompt"); err != nil {
		t.Fatalf("a completed run returned an error: %v", err)
	}

	writer, ok := stub.spec.Config.Events.(*eventjson.Writer)
	if !ok {
		t.Fatalf("Config.Events = %T; want the Event-line encoder outermost", stub.spec.Config.Events)
	}
	// Wrap's field is the Writer's own business, so what is read here is the TYPE inside the
	// interface and never the value — reflect gives that without the package having to expose an
	// accessor that exists for one test.
	inner := reflect.ValueOf(writer).Elem().FieldByName("inner")
	if !inner.IsValid() || inner.IsNil() {
		t.Fatal("the encoder wraps nothing; the narration sink was displaced rather than wrapped")
	}
	if got := inner.Elem().Type(); got != reflect.TypeOf(&narrationSink{}) {
		t.Errorf("the encoder wraps %s; want the headless narration sink beneath it", got)
	}
}

// A consumer that stops reading breaks the stream, not the run: the first write error is reported
// once on stderr — the one channel that still works — the stream goes silent, and the run continues
// to its own end with its own exit code. Anything else would half-kill a run that has already
// edited files because a reader walked away.
func TestHeadlessFormatJSONWriteErrorStopsLinesNotTheRun(t *testing.T) {
	stub := &stubRunner{res: run.Result{SessionID: "s-1", FinalText: "the answer", Turns: 2},
		emit: func(sink domain.EventSink) {
			sink.Emit(domain.MessageEvent{Text: "done"})
			sink.Emit(domain.PruneEvent{Results: 1, Tokens: 10})
		}}

	// The stdout writer is the point of this test, so the command is built here rather than through
	// headlessRun — which owns both buffers — with the same dependencies that helper injects.
	t.Setenv(config.EnvMode, "")

	cmd := newHeadlessCommandWith(headlessDeps{
		runner:   stub.once,
		confiner: func() apogee.Confiner { return fenceableHost },
	})
	var errBuf bytes.Buffer
	cmd.SetOut(failingStdout{})
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", testConfigHomeOn(t, headlessBeatServer(t), ""), "--workspace", t.TempDir(),
		"--format", "json", "a prompt"})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("a stdout that refused every write killed the run: %v", err)
	}
	if !stub.called {
		t.Fatal("the run never happened")
	}
	const want = "apogee headless: event lines stopped — broken pipe"
	if got := strings.Count(errBuf.String(), want); got != 1 {
		t.Errorf("the stream reported its own failure %d times, want exactly once:\n%s",
			got, errBuf.String())
	}
}

// failingStdout refuses every write, the way a pipe does once its reader is gone. It is the whole
// of the case the Writer's stop-on-first-error rule exists for.
type failingStdout struct{}

func (failingStdout) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// A Ctrl-C-cancelled run reaches the funnel exactly as it does on the text path — a failed run,
// exit 1, whatever it had reached — and its closing frame is written like any other. The stream
// never simply stops because the human interrupted it.
func TestHeadlessFormatJSONCancelledRunWritesTheFrame(t *testing.T) {
	stub := &stubRunner{
		res: run.Result{SessionID: "s-4", FinalText: "half an answer", Turns: 1},
		err: fmt.Errorf("apogee: the firing was cancelled: %w", context.Canceled),
	}

	out, _, err := headlessRun(t, stub, "--format", "json", "a prompt")
	if err == nil {
		t.Fatal("a cancelled run returned no error")
	}
	if code := exitCodeFor(err); code != exitRunFailed {
		t.Errorf("exit code = %d; want %d — a cancelled run STARTED", code, exitRunFailed)
	}

	_, data := finishedFrame(t, jsonEventLines(t, out))
	wantExitCode(t, data, exitRunFailed)
	text, _ := data["error"].(string)
	if !strings.Contains(text, "cancelled") {
		t.Errorf("error = %v; the frame does not say what ended the run", data["error"])
	}
	if data["turns"] != float64(1) {
		t.Errorf("turns = %v; want the one Turn the run had reached", data["turns"])
	}
	if data["final_text"] != "half an answer" {
		t.Errorf("final_text = %v; a cancelled run still reports what it salvaged", data["final_text"])
	}
}

// secondInterruptLine is the whole stderr line a hard exit prints, spelled out here as the bytes a
// human reads rather than referred to through the production secondInterruptNotice: a line apogee
// announces is contract (AGENTS.md, "regressions are never deferred"), and an assertion that went
// through the constant would let a silent reword pass unfailed. The dash is an em dash, U+2014 —
// written as an escape so a reviewer can see WHICH dash is pinned. The manual quotes the same
// sentence (docs/manual/headless.md).
const secondInterruptLine = "apogee headless: second interrupt \u2014 exiting without waiting for the run"

// closingConfiner is a fenceable backend that also carries the optional `Close() error` the
// headless command tears confinement down through (ADR 0020 §2, the Confiner block in
// runHeadlessBody) and counts the times that teardown ran. It is what makes the hard exit's deliberate
// SKIP of the teardown observable at all: fakeConfiner has no Close, so the command's optional
// interface assertion finds nothing there and "the teardown did not run" would be asserted against
// a path that never had one to skip.
type closingConfiner struct {
	fakeConfiner

	mu     sync.Mutex
	closed int
}

// Close records one teardown. The command runs it from a defer on its own goroutine while the
// second-interrupt watch reads the count from another, so the counter is guarded.
func (c *closingConfiner) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed++
	return nil
}

// closes reports how many times the confinement teardown has run so far.
func (c *closingConfiner) closes() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// The SECOND interrupt ends the PROCESS, not the run. The first is the polite stop this command
// has always had — the run unwinds, its record is saved and the funnel writes the closing frame —
// but under `--format json` that wind-down is exactly what a human pressing Ctrl-C again is asking
// to escape, so the watch says one line on stderr and exits hard: exit 1, no `run_finished`, no
// deferred teardown (ADR 0075 decision 9). One press is not two, which the second case pins.
//
// The runner is a direct swap rather than stubRunner because the claim is about behaviour DURING a
// run that is still going, and stubRunner returns the moment it is called.
func TestHeadlessSecondInterruptExitsHard(t *testing.T) {
	t.Run("a second interrupt takes the process down", func(t *testing.T) {
		got := driveInterruptedHeadless(t, 2)

		if !got.exited {
			t.Fatalf("the second interrupt did not exit hard; stderr:\n%s", got.errOut)
		}
		if got.code != exitRunFailed {
			t.Errorf("hard exit code = %d; want %d — the run was interrupted, not never started",
				got.code, exitRunFailed)
		}
		if n := strings.Count(got.errOut, secondInterruptLine+"\n"); n != 1 {
			t.Errorf("the second interrupt was announced %d times as %q, want exactly once:\n%s",
				n, secondInterruptLine, got.errOut)
		}
		// The snapshot is stdout as it stood INSIDE the exit, which is the only honest place to
		// assert the omission: production ends the process there, and it is the test's own stub
		// returning that lets the released runner reach the funnel afterwards.
		if strings.Contains(got.snapshot, `"run_finished"`) {
			t.Errorf("the hard exit wrote a closing frame; the run never finished:\n%s", got.snapshot)
		}
		if !strings.Contains(got.snapshot, `"run_started"`) {
			t.Errorf("the stream had not even opened when the process was taken down:\n%s", got.snapshot)
		}
		// The confinement teardown the hard exit walks out on (ADR 0012 / the confinement execution
		// contract, and ADR 0075 decision 9 for why this one exit is allowed to). It is counted
		// INSIDE the exit for the reason the stdout snapshot is taken there: production never
		// returns from hardExit, so the deferred Close that the test's returning stub lets run
		// afterwards is the harness's, never production's.
		if got.closedAtExit != 0 {
			t.Errorf("confinement was torn down %d times before the hard exit; the second interrupt "+
				"skips the teardown on purpose", got.closedAtExit)
		}
		// ...and the same seam says the assertion above is not vacuous: the Close DOES run once the
		// stubbed exit lets the command unwind, so a backend whose teardown never ran at all could
		// not have passed it.
		if got.closes != 1 {
			t.Errorf("confinement closed %d times once the command unwound; want 1 — the skip "+
				"asserted above would pass against a backend that never tears down at all", got.closes)
		}
	})

	t.Run("one interrupt leaves the run to finish", func(t *testing.T) {
		got := driveInterruptedHeadless(t, 1)

		if got.exited {
			t.Fatalf("one interrupt exited hard with code %d", got.code)
		}
		if strings.Contains(got.errOut, secondInterruptLine) {
			t.Errorf("the hard-exit line was printed for a single interrupt:\n%s", got.errOut)
		}
		if got.err == nil {
			t.Fatal("a cancelled run returned no error")
		}
		_, data := finishedFrame(t, jsonEventLines(t, got.out))
		wantExitCode(t, data, exitRunFailed)
		// The other half of the teardown claim: one press keeps every deferred teardown, so the
		// skip the case above pins is the hard exit's own doing and not something no run does.
		if got.closes != 1 {
			t.Errorf("confinement closed %d times on the ordinary wind-down; want exactly 1", got.closes)
		}
	})
}

// interruptedHeadless is what one driven `--format json` run left behind: what the hard-exit stub
// saw (never called ⇒ exited false), and what the whole run wrote once it was let go.
type interruptedHeadless struct {
	exited   bool
	code     int
	snapshot string
	out      string
	errOut   string
	err      error
	// closedAtExit is how many times the Confiner's teardown had run at the instant the hard exit
	// fired — the only place the SKIP is observable, since production ends the process there.
	closedAtExit int
	// closes is how many times that teardown had run by the time the command returned.
	closes int
}

// driveInterruptedHeadless runs one `apogee headless --format json` whose runner blocks until its
// context is cancelled and then blocks again, delivers interrupts through the interruptSignals
// seam, and returns what the exit stub and the finished run saw.
//
// The signals are injected rather than raised: a real SIGTERM at this process would end the test
// binary, so the seam hands the test the very channel the watch reads while the FIRST press is
// modelled where the production first press lands — on the command's context, which is what
// signal.NotifyContext cancels. The second press then meets a run that is already winding down,
// which is the whole case.
//
// It swaps package-level seams, so nothing that calls it runs in parallel.
func driveInterruptedHeadless(t *testing.T, interrupts int) interruptedHeadless {
	t.Helper()

	entered := make(chan struct{})
	blocked := make(chan struct{})
	released := make(chan struct{})
	exited := make(chan struct{})
	registered := make(chan struct{})

	var outBuf, errBuf bytes.Buffer
	var got interruptedHeadless
	var sigs chan<- os.Signal

	prevExit, prevSignals := hardExit, interruptSignals
	t.Cleanup(func() {
		hardExit, interruptSignals = prevExit, prevSignals
	})
	// The runner the real one stands in for: it says it has been entered — the beat is behind it,
	// so a press from here lands on the RUN and not on the composition, whose own interrupt is
	// TestHeadlessInterruptDuringTheBeatExits2's — then notices the cancellation and holds: the
	// state a run is in while it saves its record and drains its Reactions, and the only state in
	// which a second press means anything.
	runner := func(ctx context.Context, _ run.Spec) (run.Result, error) {
		close(entered)
		<-ctx.Done()
		close(blocked)
		<-released
		return run.Result{SessionID: "s-9", FinalText: "half an answer", Turns: 1},
			fmt.Errorf("apogee: the firing was cancelled: %w", context.Canceled)
	}
	// A backend that CAN be torn down, unlike the fenceableHost the rest of this file installs:
	// the command only defers a Close for a Confiner that has one, so counting the teardown needs
	// a backend that carries it.
	confiner := &closingConfiner{fakeConfiner: fakeConfiner{caps: apogee.ConfinementCaps{FSWrite: true}}}
	hardExit = func(code int) {
		got.exited, got.code, got.snapshot = true, code, outBuf.String()
		got.closedAtExit = confiner.closes()
		close(released)
		close(exited)
	}
	interruptSignals = func(ch chan<- os.Signal) func() {
		sigs = ch
		close(registered)
		return func() {}
	}
	t.Setenv(config.EnvMode, "")

	cmd := newHeadlessCommandWith(headlessDeps{
		runner:   runner,
		confiner: func() apogee.Confiner { return confiner },
	})
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", testConfigHomeOn(t, headlessBeatServer(t), ""), "--workspace", t.TempDir(),
		"--format", "json", "a prompt"})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()

	<-registered
	<-entered
	// The first press: the context ends, and the same signal reaches the watch's own channel —
	// signal.Notify delivers to every registered channel, NotifyContext's included.
	cancel()
	sigs <- os.Interrupt
	<-blocked
	if interrupts > 1 {
		sigs <- os.Interrupt
		<-exited
	} else {
		close(released)
	}
	got.err = <-done
	got.out, got.errOut = outBuf.String(), errBuf.String()
	got.closes = confiner.closes()
	return got
}

// A Ctrl-C DURING the composition's beat — before any run exists to cancel — is a refusal, not a
// death by signal: the interrupt-aware ctx is installed before raise, so the beat sees the
// cancellation, answers nothing, and the offline gate refuses with its own sentence carrying the
// ctx's reason, exit 2, the closing frame written under `--format json` and the session named on
// it. Owned consequence of one ctx for composition and run (plan 2026-09-15 - 01 item 8): the
// process used to die by signal here, saying nothing.
func TestHeadlessInterruptDuringTheBeatExits2(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The server accepts the probe and never answers it, and the interrupt lands while the Monitor
	// waits: the stub logs the GET before it holds it, so the cancel fires once the beat is known
	// to be in flight, and what the beat reports is what a real Monitor reports for a cancelled
	// ctx — no answer, and the ctx's own reason ending the failure.
	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Hang: true}})
	go func() {
		for len(srv.Probes()) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(testtime.Fixed(time.Millisecond)):
			}
		}
		cancel()
	}()
	stub := &stubRunner{}
	t.Setenv(config.EnvMode, "")

	cmd := newHeadlessCommandWith(headlessDeps{
		runner:   stub.once,
		confiner: func() apogee.Confiner { return fenceableHost },
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", testConfigHomeOn(t, srv, ""), "--workspace", t.TempDir(),
		"--format", "json", "a prompt"})

	err := cmd.ExecuteContext(ctx)

	if err == nil {
		t.Fatal("a run interrupted during the beat was allowed to start")
	}
	if stub.called {
		t.Error("the runner ran; an interrupt during the beat refuses before a prompt is spent")
	}
	// The middle of the sentence is the dial's own words (`apogee: model discovery: Get "…"`); the
	// two ends are the gate's stem and the ctx's reason.
	wantLead := notice.ServerOffline(srv.URL, "") + ": "
	if got := err.Error(); !strings.HasPrefix(got, wantLead) || !strings.HasSuffix(got, context.Canceled.Error()) {
		t.Errorf("the refusal reads %q; want the offline gate's own sentence %q…%q",
			got, wantLead, context.Canceled.Error())
	}
	if code := exitCodeFor(err); code != exitNotStarted {
		t.Errorf("exit code = %d; want %d — nothing was sent and nothing was saved", code, exitNotStarted)
	}
	lines := jsonEventLines(t, outBuf.String())
	if len(lines) != 1 {
		t.Fatalf("stdout carried %d lines; want the closing frame alone: %q", len(lines), outBuf.String())
	}
	envelope, data := finishedFrame(t, lines)
	wantExitCode(t, data, exitNotStarted)
	if envelope["session"] == nil {
		t.Error("session is null; the id was minted before the beat was taken")
	}
	// The frame carries the very sentence the operator reads on stderr.
	if text, _ := data["error"].(string); text != err.Error() {
		t.Errorf("the frame's error = %q; want %q", text, err.Error())
	}
}

// A --format value this command does not know is a usage mistake, refused in TEXT mode: no stream
// has been opened yet, so the refusal reads as prose like every other never-started refusal and
// stdout stays empty rather than carrying a single JSON line saying "that is not a format".
func TestHeadlessFormatRejectsUnknownValue(t *testing.T) {
	stub := &stubRunner{}
	out, _, err := headlessRun(t, stub, "--format", "yaml", "a prompt")
	if err == nil {
		t.Fatal("--format yaml was accepted")
	}
	if code := exitCodeFor(err); code != exitNotStarted {
		t.Errorf("exit code = %d; want %d", code, exitNotStarted)
	}
	if !strings.Contains(err.Error(), "--format") {
		t.Errorf("the refusal does not name the flag: %q", err.Error())
	}
	if out != "" {
		t.Errorf("stdout carried %q; nothing was ever opened on it", out)
	}
	if stub.called {
		t.Error("the runner ran for an invocation the command refused")
	}
}

// Cobra validates flags and the argument count BEFORE it calls RunE, so the exit convention has to
// reach those refusals from outside the command body or they leave as bare errors and exit 1 —
// telling a script the model ran and failed when nothing was ever sent. The last case is the one
// flag combination the body itself judges (`--seams` under the text format) and holds it to the
// same convention.
func TestHeadlessUsageErrorsNeverStartARun(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "an unknown flag", args: []string{"--bogus", "a prompt"}},
		{name: "a flag value that will not parse", args: []string{"--no-save=maybe", "a prompt"}},
		{name: "an unquoted prompt arrives as several arguments", args: []string{"summarise", "the", "repo"}},
		{name: "--seams without --format json", args: []string{"--seams", "a prompt"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubRunner{}
			out, errOut, err := headlessRun(t, stub, tc.args...)

			if err == nil {
				t.Fatal("the invocation was accepted")
			}
			if code := exitCodeFor(err); code != exitNotStarted {
				t.Errorf("exit code = %d; want %d (err: %v)", code, exitNotStarted, err)
			}
			if stub.called {
				t.Error("the runner ran for an invocation Cobra rejected")
			}
			if out != "" {
				t.Errorf("a run that never started wrote to stdout: %q", out)
			}
			if strings.Contains(errOut, "turns:") {
				t.Errorf("a run that never started printed a summary: %q", errOut)
			}
		})
	}
}

// The same convention through the REAL runner, on the invocation a fresh host actually makes:
// `apogee headless --config <fresh> "hi"` with no server named anywhere. Selection has nothing to
// start on, so no prompt is ever sent — exit 2, no answer, and no summary claiming a run that never
// happened. Nothing here touches the network: the refusal lands before a request exists, which is
// exactly why the run counts as never started. A headless run gets the hard error rather than a
// picker for the reason ADR 0036 gives: there is nobody to ask.
func TestHeadlessWithNoServerNeverStartsARun(t *testing.T) {
	// The host's own environment must not hand the run a server the test is asserting is absent.
	t.Setenv(config.EnvServer, "")
	t.Setenv(config.EnvMode, "")

	cmd := newHeadlessCommand()
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", t.TempDir(), "--workspace", t.TempDir(), "--no-save", "hi"})

	err := cmd.ExecuteContext(context.Background())
	if err == nil {
		t.Fatal("a run with no server configured was reported as a success")
	}
	if !strings.Contains(err.Error(), "no servers are configured") {
		t.Errorf("the refusal does not say what is missing: %v", err)
	}
	if code := exitCodeFor(err); code != exitNotStarted {
		t.Errorf("exit code = %d; want %d (err: %v)", code, exitNotStarted, err)
	}
	if out.String() != "" {
		t.Errorf("a run that never started wrote to stdout: %q", out.String())
	}
	if strings.Contains(errOut.String(), "turns:") {
		t.Errorf("a run that never started printed a summary: %q", errOut.String())
	}
}

// The pre-bound start is the TUI's alone. Every way a startup server can be undetermined — nothing
// configured, nothing chosen, a choice that names an entry the list no longer carries — is still a
// refusal here, because the reason the TUI may ask instead (there is a human in front of it) is
// exactly the reason a headless run may not.
func TestHeadlessRefusesEveryUndeterminedStartup(t *testing.T) {
	t.Setenv(config.EnvServer, "")
	t.Setenv(config.EnvMode, "")
	t.Setenv(config.EnvEndpoint, "")

	const list = "servers:\n  - name: laptop\n    endpoint: http://127.0.0.1:1111\n"
	tests := []struct {
		name       string
		configYAML string
		want       string
		// wantsRemedy marks the two name-shaped refusals — the ones a server NAME would fix, and
		// so the only two that offer the other way to give one. Now that this command registers
		// `--server`, that remedy is the flag rather than APOGEE_SERVER, and it is asserted in
		// both directions so a message pointing at a parser that rejects it fails here.
		wantsRemedy bool
	}{
		{name: "nothing configured", configYAML: "mode: plan\n", want: "no servers are configured"},
		{name: "nothing chosen", configYAML: list, want: "no startup server is chosen", wantsRemedy: true},
		{name: "a stale choice", configYAML: list + "server: the-old-name\n", want: `names "the-old-name"`,
			wantsRemedy: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(tt.configYAML), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			cmd := newHeadlessCommand()
			var out, errOut bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(&errOut)
			cmd.SetIn(strings.NewReader(""))
			cmd.SetArgs([]string{"--config", home, "--workspace", t.TempDir(), "--no-save", "hi"})

			err := cmd.ExecuteContext(context.Background())
			if err == nil {
				t.Fatal("an undetermined startup was accepted by a driver with nobody to ask")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("the refusal does not say what is missing (%q): %v", tt.want, err)
			}
			if tt.wantsRemedy && !strings.Contains(err.Error(), "or pass --server <name>") {
				t.Errorf("the refusal does not offer the flag this command registers: %v", err)
			}
			if strings.Contains(err.Error(), "APOGEE_SERVER") {
				t.Errorf("the refusal offers the environment variable on a command that has the flag: %v", err)
			}
			if code := exitCodeFor(err); code != exitNotStarted {
				t.Errorf("exit code = %d; want %d (err: %v)", code, exitNotStarted, err)
			}
			if out.String() != "" {
				t.Errorf("a run that never started wrote to stdout: %q", out.String())
			}
		})
	}
}

// The two flags a session has and an unattended run used to lack. `--server` names the `servers:`
// entry to start on and `--bypass` runs with the user- and bench-armed Reactions off, both resolved exactly as the
// root command resolves them — same run, different Driver (ADR 0031) — which is why their help
// strings are root.go's verbatim rather than reworded here. Registering `--server` is also what
// turns the startup refusal's remedy into the flag, pinned in
// TestHeadlessRefusesEveryUndeterminedStartup.
func TestHeadlessStartupServerAndBypassFlags(t *testing.T) {
	twoServers := func(endpoint string) string {
		return "servers:\n  - name: other\n    endpoint: http://127.0.0.1:9999\n" +
			"  - name: " + testServerName + "\n    endpoint: " + endpoint + "\nserver: other\n"
	}

	t.Run("--server starts on the entry it names", func(t *testing.T) {
		t.Setenv(config.EnvServer, "")
		t.Setenv(config.EnvEndpoint, "")
		stub := &stubRunner{}
		srv := headlessBeatServer(t)
		home := testConfigHomeOn(t, srv, twoServers(srv.URL))
		_, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "--server", testServerName, "a prompt")
		if err != nil {
			t.Fatalf("headless: %v", err)
		}
		if got := stub.spec.Config.Endpoint; got != srv.URL {
			t.Errorf("Config.Endpoint = %q; want %q — the flag's entry, over the file's server:",
				got, srv.URL)
		}
	})

	t.Run("--bypass reaches the engine", func(t *testing.T) {
		t.Setenv(config.EnvBypass, "")
		stub := &stubRunner{}
		if _, _, err := headlessRun(t, stub, "--bypass", "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}
		if !stub.spec.Config.Bypass {
			t.Error("Config.Bypass = false; want the flag's true on the Spec the runner was handed")
		}
	})

	t.Run("without the flag the Mechanisms stay on", func(t *testing.T) {
		t.Setenv(config.EnvBypass, "")
		stub := &stubRunner{}
		if _, _, err := headlessRun(t, stub, "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}
		if stub.spec.Config.Bypass {
			t.Error("Config.Bypass = true with no --bypass; the default must not flip")
		}
	})
}

// The prompt reaches the runner off stdin too — the pipeline form, with no argument at all.
func TestHeadlessReadsThePromptFromStdin(t *testing.T) {
	stub := &stubRunner{res: run.Result{FinalText: "ok", Turns: 1}}
	t.Setenv(config.EnvMode, "")

	cmd := newHeadlessCommandWith(headlessDeps{runner: stub.once})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader("what does this repo do?\n"))
	cmd.SetArgs([]string{"--config", testConfigHomeOn(t, headlessBeatServer(t), ""), "--workspace", t.TempDir(), "--no-save"})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("headless: %v\n%s", err, errOut.String())
	}
	if stub.spec.Prompt != "what does this repo do?" {
		t.Errorf("Spec.Prompt = %q; want the piped prompt", stub.spec.Prompt)
	}
}

// The command is reachable by name off the root, and registering it leaves the bare invocation
// alone — the seam's standing guarantee (root_test.go).
func TestHeadlessIsRegisteredOnTheRoot(t *testing.T) {
	t.Parallel()
	var found *cobra.Command
	for _, sub := range subcommands() {
		if sub.Name() == "headless" {
			found = sub
		}
	}
	if found == nil {
		t.Fatal("`headless` is not registered in subcommands()")
	}
	if !found.SilenceUsage || !found.SilenceErrors {
		t.Error("the command dumps usage or prints its own error; main owns both")
	}
}

// TestHeadlessPrintsThePruneNotice pins the one Event the headless Driver renders live. A prune
// happens MID-run and leaves no trace on Result, so without this line a human watching an
// unattended run would see the window quietly shrink with nothing said.
//
// It goes to STDERR, where it cannot contaminate the answer a pipeline reads off stdout, and it is
// worded exactly as every other Driver words it (internal/tui's transcript.addPrune, internal/run's
// transcriptFold.fold) from the event's own two counts.
func TestHeadlessPrintsThePruneNotice(t *testing.T) {
	stub := &stubRunner{emit: func(sink domain.EventSink) {
		sink.Emit(domain.PruneEvent{Results: 3, Tokens: 1200})
	}}

	out, errOut, err := headlessRun(t, stub, "explain this repo")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}

	const want = "pruned 3 tool results (~1200 tokens)"
	if !slices.Contains(strings.Split(errOut, "\n"), want) {
		t.Errorf("stderr carries no prune notice reading %q:\n%s", want, errOut)
	}
	if strings.Contains(out, "pruned") {
		t.Errorf("the notice reached stdout, where a pipeline reads the answer: %q", out)
	}
}

// TestHeadlessPrintsTheMalformedChunksNotice pins the `--format text` line for a reply that
// ended successfully but dropped undecodable stream chunks: the event's own Notice sentence on
// STDERR, worded as the TUI and the session record word it, and never on stdout, where a
// pipeline reads the answer. Without it an unattended run whose reply lost text would look clean.
func TestHeadlessPrintsTheMalformedChunksNotice(t *testing.T) {
	stub := &stubRunner{emit: func(sink domain.EventSink) {
		sink.Emit(domain.MalformedChunksEvent{Count: 2})
	}}

	out, errOut, err := headlessRun(t, stub, "explain this repo")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}

	const want = "the reply dropped 2 malformed stream chunks — text may be missing"
	if !slices.Contains(strings.Split(errOut, "\n"), want) {
		t.Errorf("stderr carries no malformed-chunk notice reading %q:\n%s", want, errOut)
	}
	if strings.Contains(out, "malformed") {
		t.Errorf("the notice reached stdout, where a pipeline reads the answer: %q", out)
	}
}

// TestHeadlessPrintsTheReasoningCutNotice pins the `--format text` line for a reply the engine
// ended at the model's reasoning limit: the event's own Notice sentence on STDERR, worded as the TUI
// and the session record word it, for a delegate's reply as for the run's own, and never on stdout,
// where a pipeline reads the answer.
func TestHeadlessPrintsTheReasoningCutNotice(t *testing.T) {
	child := domain.EventBase{Depth: 1, CallID: "s1"}
	stub := &stubRunner{emit: func(sink domain.EventSink) {
		sink.Emit(domain.ReasoningCutEvent{Tokens: 8012, Chars: 32048, Limit: 8000})
		sink.Emit(domain.StreamResetEvent{})
		sink.Emit(domain.ReasoningCutEvent{EventBase: child, Tokens: 16004, Chars: 64016, Limit: 16000})
		sink.Emit(domain.StreamResetEvent{EventBase: child})
	}}

	out, errOut, err := headlessRun(t, stub, "explain this repo")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}

	lines := strings.Split(errOut, "\n")
	for _, want := range []string{
		"reasoning cut off after about 8012 tokens with nothing shown — asking again with reasoning off",
		"reasoning cut off after about 16004 tokens with nothing shown — asking again with reasoning off",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("stderr carries no reasoning-cut notice reading %q:\n%s", want, errOut)
		}
	}
	if strings.Contains(out, "reasoning") {
		t.Errorf("the notice reached stdout, where a pipeline reads the answer: %q", out)
	}
}

// TestHeadlessPrintsTheUpstreamLoadingNotice pins the `--format text` line for a model call that
// found its server still loading its model and is waiting the load out: the event's own Notice
// sentence on STDERR, worded as the TUI and the session record word it, and never on stdout. Without
// it an unattended run sitting out a model load would look wedged.
func TestHeadlessPrintsTheUpstreamLoadingNotice(t *testing.T) {
	stub := &stubRunner{emit: func(sink domain.EventSink) {
		sink.Emit(domain.UpstreamLoadingEvent{Server: "box", Model: "qwen"})
	}}

	out, errOut, err := headlessRun(t, stub, "explain this repo")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}

	const want = "box is still loading its model (HTTP 503) — waiting up to 10m"
	if !slices.Contains(strings.Split(errOut, "\n"), want) {
		t.Errorf("stderr carries no loading notice reading %q:\n%s", want, errOut)
	}
	if strings.Contains(out, "loading") {
		t.Errorf("the notice reached stdout, where a pipeline reads the answer: %q", out)
	}
}

// TestHeadlessPrintsTheSnapshotNotices pins the `--format text` lines for the undo snapshot: each
// phase's own Notice sentence on STDERR, worded as the session record words it and naming no key,
// a skipped workspace file name stripped of its escapes to one line, and nothing on stdout, where a
// pipeline reads the answer.
func TestHeadlessPrintsTheSnapshotNotices(t *testing.T) {
	const bound = 64 << 20
	stub := &stubRunner{emit: func(sink domain.EventSink) {
		sink.Emit(domain.SnapshotEvent{ToolCallID: "c1", Phase: domain.SnapshotCapturing, Bound: bound})
		sink.Emit(domain.SnapshotEvent{ToolCallID: "c1", Phase: domain.SnapshotCaptured, Bound: bound, Took: 2500 * time.Millisecond})
		sink.Emit(domain.SnapshotEvent{
			ToolCallID: "c1", Phase: domain.SnapshotSkipped, Bound: bound,
			Paths: []string{"big\x1b[2J\nfile.bin"},
		})
	}}

	out, errOut, err := headlessRun(t, stub, "explain this repo")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}

	lines := strings.Split(errOut, "\n")
	for _, want := range []string{
		"taking the undo snapshot of the workspace",
		"undo snapshot taken (2.5s)",
		"the undo snapshot leaves out 1 file over 64 MiB: big file.bin",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("stderr carries no snapshot notice reading %q:\n%q", want, errOut)
		}
	}
	if strings.Contains(out, "snapshot") {
		t.Errorf("a notice reached stdout, where a pipeline reads the answer: %q", out)
	}
}

// TestHeadlessPrintsTheRefClippedNotice pins the `--format text` line for a reference that entered
// the conversation clipped to its bound: the event's own Notice sentence on STDERR, beside the
// prune and malformed-chunk notices, and never on stdout, where a pipeline reads the answer. The
// reference is the one the user wrote, so an escape sequence in it is stripped before it reaches
// the terminal. Without the line an unattended run that read a reference only in part would look
// as though it had read it whole.
func TestHeadlessPrintsTheRefClippedNotice(t *testing.T) {
	stub := &stubRunner{emit: func(sink domain.EventSink) {
		sink.Emit(domain.RefClippedEvent{Ref: "@big\x1b[31m.txt", Tokens: 32000, Absolute: true})
	}}

	out, errOut, err := headlessRun(t, stub, "explain this repo")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}

	const want = "@big.txt clipped to 32k tokens — read_file ranges for the rest"
	if !slices.Contains(strings.Split(errOut, "\n"), want) {
		t.Errorf("stderr carries no reference-clip notice reading %q:\n%q", want, errOut)
	}
	if strings.Contains(out, "clipped") {
		t.Errorf("the notice reached stdout, where a pipeline reads the answer: %q", out)
	}
}

// TestNarrationSinkForwardsEveryEvent pins the wrap half of the sink: it prints for a prune and
// hands EVERY Event on to the sink it wraps, its own included. run.Once puts its tap around this
// one (run.Spec), so a sink that swallowed what it rendered would cost the Firing's record the very
// entry the notice is about.
//
// The ReactionFiredEvent is here to pin the silence: a Reaction firing is forwarded like anything
// else and prints NO stderr line, since a Floor guard repairing the model's own failure is engine
// behaviour rather than news for an unattended run (ADR 0071).
func TestNarrationSinkForwardsEveryEvent(t *testing.T) {
	t.Parallel()

	inner := &recordingSink{}
	var errOut bytes.Buffer
	sink := &narrationSink{inner: inner, out: &errOut}

	sink.Emit(domain.PruneEvent{Results: 2, Tokens: 800})
	sink.Emit(domain.ReactionFiredEvent{
		Reaction: "tool-call-repair",
		Origin:   domain.OriginEngine,
		Moment:   domain.MomentPostResponse,
		Action:   "retry",
	})
	sink.Emit(domain.MessageEvent{Text: "done"})

	if len(inner.events) != 3 {
		t.Errorf("the wrapped sink saw %d events, want all three: %+v", len(inner.events), inner.events)
	}
	if got, want := errOut.String(), "pruned 2 tool results (~800 tokens)\n"; got != want {
		t.Errorf("printed %q, want %q — the prune alone, nothing for the guard or the message", got, want)
	}
}

// TestNarrationSinkSummarisesTheFirstStringArgument pins the call line's summary: the first
// string-valued top-level member of the arguments in the order they were WRITTEN — the path for a
// workspace tool, the command for a shell — escape-stripped and clipped to the same width as a
// sub-agent line, and absent, with no trailing space, when the call carries no string at all. A
// nested object earlier in the arguments is skipped whole, never descended into.
func TestNarrationSinkSummarisesTheFirstStringArgument(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("x", headlessTaskMax+5)
	cases := []struct {
		name      string
		arguments string
		want      string
	}{
		{"path first", `{"path":"a.txt","start_line":1}`, "→ read_file a.txt"},
		{"string after a number", `{"start_line":1,"path":"b.txt"}`, "→ read_file b.txt"},
		{"nested object first", `{"opts":{"a":"inner"},"path":"c.txt"}`, "→ read_file c.txt"},
		{"no strings", `{"start_line":1,"all":true}`, "→ read_file"},
		{"no arguments", ``, "→ read_file"},
		{"empty object", `{}`, "→ read_file"},
		{"over the width", `{"path":"` + long + `"}`, "→ read_file " + strings.Repeat("x", headlessTaskMax-1) + "…"},
		{"escape sequence", `{"path":"a\u001b[31m.txt\nb"}`, "→ read_file a.txt b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var errOut bytes.Buffer
			sink := &narrationSink{out: &errOut}

			sink.Emit(domain.ToolCallEvent{Call: domain.ToolCall{
				ID: "call_1", Tool: "read_file", Arguments: json.RawMessage(tc.arguments),
			}})

			if got := errOut.String(); got != tc.want+"\n" {
				t.Errorf("printed %q, want %q", got, tc.want+"\n")
			}
		})
	}
}

// TestNarrationSinkWordsTheResult pins the result line's three shapes — ok, error with the failure's
// first line, and the id alone when the result Event names no tool — and the depth gate on both
// tool line families: a child's call and result print nothing, because the sub-agent lines stand in
// for them. The tool is read off the ToolResultEvent itself (Tool), never remembered from the call,
// so a result whose call never went by is still named. A failed terminal narrates the command's own
// first line, never the `cwd:` line the tool opens its result with (domain.StripCwdLine).
func TestNarrationSinkWordsTheResult(t *testing.T) {
	t.Parallel()

	var errOut bytes.Buffer
	sink := &narrationSink{out: &errOut}
	call := func(id string) domain.ToolCallEvent {
		return domain.ToolCallEvent{Call: domain.ToolCall{
			ID: id, Tool: "shell", Arguments: json.RawMessage(`{"command":"ls"}`),
		}}
	}

	sink.Emit(call("call_1"))
	sink.Emit(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "call_1", Content: "a.txt"}, Tool: "shell"})
	sink.Emit(call("call_2"))
	sink.Emit(domain.ToolResultEvent{Result: domain.ToolResult{
		CallID: "call_2", IsError: true, Content: "ls: no such\x1b[0m file\nsecond line",
	}, Tool: "shell"})
	sink.Emit(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "call_9", Content: "?"}})
	sink.Emit(domain.ToolResultEvent{Result: domain.ToolResult{CallID: "call_10", Content: "?"}, Tool: "read_file"})
	sink.Emit(domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "call_3", Tool: "terminal", Arguments: json.RawMessage(`{"command":"ls missing"}`),
	}})
	sink.Emit(domain.ToolResultEvent{Result: domain.ToolResult{
		CallID: "call_3", IsError: true, Content: "cwd: /ws\nls: cannot access 'missing'\n[exit code 2]",
	}, Tool: "terminal"})
	sink.Emit(domain.ToolCallEvent{EventBase: domain.EventBase{Depth: 1, CallID: "call_2"},
		Call: domain.ToolCall{ID: "child_1", Tool: "read_file", Arguments: json.RawMessage(`{"path":"z"}`)}})
	sink.Emit(domain.ToolResultEvent{EventBase: domain.EventBase{Depth: 1, CallID: "call_2"},
		Result: domain.ToolResult{CallID: "child_1", Content: "z"}, Tool: "read_file"})

	want := "→ shell ls\n" +
		"← shell ok\n" +
		"→ shell ls\n" +
		"← shell error: ls: no such file\n" +
		"← call_9\n" +
		"← read_file ok\n" +
		"→ terminal ls missing\n" +
		"← terminal error: ls: cannot access 'missing'\n"
	if got := errOut.String(); got != want {
		t.Errorf("printed\n%s\nwant\n%s", got, want)
	}
}

// TestNarrationSinkNamesTheSubAgent pins the sub-agent line and what it calls the delegation: the
// `name` the sub_agent call gave, replaced by the name the out-of-band naming call hands it
// (SubAgentNamedEvent), and the call id when neither has landed. A child the human's cancel stopped
// finishes on its stopped result like any other (ADR 0088), so its line reads `finished` too. The phase and named Events are stamped the way the engine
// stamps them — Depth 1, under the Depth-0 call's id (internal/agent's emitSubAgentPhase) — and a
// grandchild's phase, one level deeper, prints nothing.
func TestNarrationSinkNamesTheSubAgent(t *testing.T) {
	t.Parallel()

	var errOut bytes.Buffer
	sink := &narrationSink{out: &errOut}
	child := domain.EventBase{Depth: 1, CallID: "call_1"}
	unnamed := domain.EventBase{Depth: 1, CallID: "call_2"}

	sink.Emit(domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "call_1", Tool: "sub_agent",
		Arguments: json.RawMessage(`{"task":"scout the config keys","name":"scout config"}`),
	}})
	sink.Emit(domain.ToolCallEvent{Call: domain.ToolCall{
		ID: "call_2", Tool: "sub_agent", Arguments: json.RawMessage(`{"task":"count the tests"}`),
	}})
	sink.Emit(domain.SubAgentPhaseEvent{EventBase: child, Phase: domain.SubAgentStarted})
	sink.Emit(domain.SubAgentPhaseEvent{EventBase: unnamed, Phase: domain.SubAgentStarted})
	sink.Emit(domain.SubAgentNamedEvent{EventBase: child, Name: "read\x1b[2Kthe keys"})
	sink.Emit(domain.SubAgentPhaseEvent{
		EventBase: domain.EventBase{Depth: 2, CallID: "grandchild"}, Phase: domain.SubAgentStarted,
	})
	sink.Emit(domain.SubAgentPhaseEvent{EventBase: child, Phase: domain.SubAgentFinished})
	sink.Emit(domain.SubAgentPhaseEvent{EventBase: unnamed, Phase: domain.SubAgentFinished, Result: domain.ToolResult{
		CallID: "call_2", Content: "[stopped by the user — engine summary follows]\n[engine summary]\nIt counted two files.",
	}})

	want := "→ sub_agent scout the config keys\n" +
		"→ sub_agent count the tests\n" +
		"sub-agent scout config: started\n" +
		"sub-agent call_2: started\n" +
		"sub-agent readthe keys: finished\n" +
		"sub-agent call_2: finished\n"
	if got := errOut.String(); got != want {
		t.Errorf("printed\n%s\nwant\n%s", got, want)
	}
}

// recordingSink keeps every Event handed to it, in order. [domain.EventSink] promises serialized
// emission, so it needs no lock.
type recordingSink struct{ events []domain.Event }

func (s *recordingSink) Emit(e domain.Event) { s.events = append(s.events, e) }

// requireHookShell skips a test that scripts its Reaction with `sh`. What these tests prove is what
// the headless Driver does with a fired Reaction, never what the child itself does, so a host with
// no POSIX shell has nothing here to prove (internal/reactions' own tests skip on the same terms).
func requireHookShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("windows: these tests script the Reaction with sh; Windows has no POSIX shell to script it with")
	}
}

// hookHomeRecording writes an apogee home whose one Reaction subscribes to events and dumps the
// payload it is handed onto marker, and returns that home. The script writes the document byte for
// byte, so a test reads back exactly what the run put on the Reaction's stdin.
func hookHomeRecording(t *testing.T, srv *stubllm.Server, marker string, events ...string) string {
	t.Helper()
	return testConfigHomeOn(t, srv, fmt.Sprintf(
		"reactions:\n  - id: record\n    on: [%s]\n    run: [\"sh\", \"-c\", \"cat > \\\"$0\\\"\", %q]\n",
		strings.Join(events, ", "), marker))
}

// readHookPayload decodes the payload one fired Reaction recorded. The Runner is drained before the
// command returns (runHeadless's deferred Close), so the file is there by the time a test looks —
// no polling, and a missing file is a real failure rather than a race.
func readHookPayload(t *testing.T, marker string) domain.SeamPayload {
	t.Helper()
	raw, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("the Reaction wrote no payload: %v", err)
	}
	var payload domain.SeamPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode the Reaction's payload %q: %v", raw, err)
	}
	return payload
}

// A headless run fires the `reactions:` list its config carries. This is the whole of what makes an
// unattended run observable to a script the user configured: the Driver builds a Runner of its own
// per run and installs it as the Config's sink, so the exchange boundary the engine announces
// reaches the Reaction.
//
// The payload carries NO schedule block: a plain headless run belongs to no Schedule, which is what
// lets a script tell it apart from a daemon tick reading the same document.
func TestHeadlessFiresAHookAtTheExchangeBoundary(t *testing.T) {
	requireHookShell(t)

	marker := filepath.Join(t.TempDir(), "fired.json")
	stub := &stubRunner{emit: func(sink domain.EventSink) {
		sink.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	}}

	srv := headlessBeatServer(t)
	if _, _, err := headlessRunOn(t, stub, srv, fenceableHost,
		hookHomeRecording(t, srv, marker, "exchange-finished"), "explain this repo"); err != nil {
		t.Fatalf("headless: %v", err)
	}

	payload := readHookPayload(t, marker)
	if payload.Event != reactions.ExchangeFinished {
		t.Errorf("the Reaction was fired for %q, want %q", payload.Event, reactions.ExchangeFinished)
	}
	if payload.Reaction != "record" {
		t.Errorf("the payload names the Reaction %q, want the entry's own name", payload.Reaction)
	}
	if payload.Schedule != nil {
		t.Errorf("the payload carries a schedule block %+v; a plain headless run belongs to none",
			*payload.Schedule)
	}
}

// A headless run arms the SYNC half of that same list on the Agent it runs. The Driver divides its
// resolved `reactions:` block once (domain.LanesOf), builds its Runner over the observe rows and
// hands both lanes whole to run.Spec.Generation — the one route a Firing has, since it holds no
// Agent to push them onto. Read at
// the seam the Driver fills: a `gate:` dropped here would leave a configured gate silently answering
// nothing at every unattended root.
func TestHeadlessArmsTheSyncLaneOnTheFiringsSpec(t *testing.T) {
	srv := headlessBeatServer(t)
	home := testConfigHomeOn(t, srv,
		"reactions:\n"+
			"  - id: record\n    on: [exchange-finished]\n    run: [\"true\"]\n"+
			"  - id: warden\n    on: [pre-tool-exec]\n    gate: [\"/bin/sh\", \"-c\", \"echo deny\"]\n")
	stub := &stubRunner{}

	if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "explain this repo"); err != nil {
		t.Fatalf("headless: %v", err)
	}

	if sync := stub.spec.Generation.Sync; len(sync) != 1 || sync[0].ID != "warden" {
		t.Errorf("Spec.Generation.Sync = %+v, want the file's one gate: entry and nothing else", sync)
	}
	if observe := stub.spec.Generation.Observe; len(observe) != 1 || observe[0].ID != "record" {
		t.Errorf("Spec.Generation.Observe = %+v, want the file's one run: entry and nothing else", observe)
	}
	if stub.spec.Config.Reactions != nil {
		t.Errorf("Config.Reactions = %+v, want nil — the sync lane takes ONE route into a Firing",
			stub.spec.Config.Reactions)
	}
	if stub.spec.Config.Report == nil {
		t.Error("Config.Report is nil; a gate that could not be spawned would fail silently")
	}
}

// The `file-changed` derivation at a root that holds no tool registry. firingConfig leaves
// Config.Tools nil and the engine builds its own, and the Driver never needs to ask it where a
// write landed: the engine stamps the resolved path onto the ToolResultEvent (WriteTarget), and
// this is the proof that a headless Firing's Runner fires the Reaction off that Event alone, with
// the payload naming the tool and the path the Event carried.
//
// The stub stamps WriteTarget the way the engine does — under the workspace's REAL path, since
// dispatch resolves every target through the fence — and the payload's "workspace" is the same
// real path (scope.Resolve). On macOS t.TempDir() lives under the /var → /private/var
// link, so the unresolved spelling would make both assertions fail there for no fault of the code.
func TestHeadlessDerivesTheFileChangedHookFromItsOwnRoster(t *testing.T) {
	requireHookShell(t)

	marker := filepath.Join(t.TempDir(), "changed.json")
	stub := &stubRunner{}
	var workspace string
	stub.emit = func(sink domain.EventSink) {
		var err error
		if workspace, err = scope.Resolve(stub.spec.Config.WorkspaceDir); err != nil {
			t.Errorf("resolve workspace: %v", err)
		}
		sink.Emit(domain.ToolCallEvent{Call: domain.ToolCall{
			ID:        "call-1",
			Tool:      "write_file",
			Arguments: []byte(`{"path":"a.txt","content":"hi"}`),
		}})
		sink.Emit(domain.ToolResultEvent{
			Result:      domain.ToolResult{CallID: "call-1"},
			Tool:        "write_file",
			WriteTarget: filepath.Join(workspace, "a.txt"),
		})
	}

	srv := headlessBeatServer(t)
	if _, _, err := headlessRunOn(t, stub, srv, fenceableHost,
		hookHomeRecording(t, srv, marker, "file-changed"), "write a file"); err != nil {
		t.Fatalf("headless: %v", err)
	}

	payload := readHookPayload(t, marker)
	if payload.Tool != "write_file" {
		t.Errorf("the payload names the tool %q, want write_file", payload.Tool)
	}
	if payload.Workspace != workspace {
		t.Errorf("the payload is rooted at %q, want the run's own workspace %q",
			payload.Workspace, workspace)
	}
	if want := filepath.Join(payload.Workspace, "a.txt"); payload.Path != want {
		t.Errorf("the write landed at %q, want %q — the path the Event carried, under the run's "+
			"own workspace", payload.Path, want)
	}
}

// A Reaction that fails is reported to the HUMAN and nowhere else: on stderr, beside every other
// thing this command narrates, and never on stdout, which carries the model's answer and nothing
// else. It is never an ErrorEvent either (ADR 0073 §8) — a Reaction subscribed to `error` would
// otherwise fire on its own failure and loop.
func TestHeadlessReportsAFailingHookOnStderr(t *testing.T) {
	requireHookShell(t)

	srv := headlessBeatServer(t)
	home := testConfigHomeOn(t, srv, "reactions:\n  - id: record\n    on: [exchange-finished]\n"+
		"    run: [\"sh\", \"-c\", \"echo boom >&2; exit 1\"]\n")
	stub := &stubRunner{
		res: run.Result{FinalText: "the answer", Turns: 1},
		emit: func(sink domain.EventSink) {
			sink.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
		},
	}

	out, errOut, err := headlessRunOn(t, stub, srv, fenceableHost, home, "explain this repo")
	if err != nil {
		t.Fatalf("headless: %v", err)
	}

	const want = "reaction record (exchange-finished): exit 1: boom"
	if !strings.Contains(errOut, want) {
		t.Errorf("stderr carries no failure line reading %q:\n%s", want, errOut)
	}
	if strings.TrimSpace(out) != "the answer" {
		t.Errorf("stdout = %q, want the answer alone — a Reaction's trouble never contaminates it", out)
	}
}

// The one headless test still written in the RETIRED `hooks:` shape, and it is here for the journey
// rather than the schema: a config file a user has not touched since before ADR 0076 renamed the
// lane is folded by the startup pass (ApplyConfig → ResolveOptions → migrateLegacyConfig), and the
// run then fires what the folded list says. Every other fixture in this file speaks the live
// `reactions:` schema, so this is the only place the end-to-end fold is exercised from a command.
func TestHeadlessFoldsARetiredHooksBlockOnStart(t *testing.T) {
	requireHookShell(t)

	marker := filepath.Join(t.TempDir(), "folded.json")
	srv := headlessBeatServer(t)
	home := testConfigHomeOn(t, srv, fmt.Sprintf(
		"hooks:\n  - name: record\n    events: [exchange-finished]\n"+
			"    command: [\"sh\", \"-c\", \"cat > \\\"$0\\\"\", %q]\n", marker))
	stub := &stubRunner{emit: func(sink domain.EventSink) {
		sink.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	}}

	if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, home, "explain this repo"); err != nil {
		t.Fatalf("headless: %v", err)
	}

	payload := readHookPayload(t, marker)
	if payload.Event != reactions.ExchangeFinished {
		t.Errorf("the folded Reaction was fired for %q, want %q", payload.Event, reactions.ExchangeFinished)
	}
	if payload.Reaction != "record" {
		t.Errorf("the payload names the Reaction %q, want the folded entry's id", payload.Reaction)
	}

	rewritten, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("read the rewritten config: %v", err)
	}
	got := string(rewritten)
	if !strings.Contains(got, "reactions:") || !strings.Contains(got, "id: record") ||
		strings.Contains(got, "name: record") {
		t.Errorf("the home file was not rewritten to the live schema:\n%s", got)
	}
}

// sweepRecipeSkill is a recipe skill for the --recipe tests: an `ask` stage with a declared
// default, then one fanout item whose brief names the recipe's `scope` input. scopeDecl is the
// input's declaration lines, so a test states whether the input is optional or required.
func sweepRecipeSkill(scopeDecl string) string {
	return "---\nid: sweep\nsummary: sweep a list\ninputs:\n  - name: scope\n" + scopeDecl +
		"recipe:\n" +
		"  - name: pace\n    kind: ask\n    question: \"How fast?\"\n    options: [fast, slow]\n    default: fast\n" +
		"  - name: items\n    kind: fanout\n    over:\n      list: [alpha]\n    task: \"check {item} in {scope}\"\n" +
		"---\nRun the sweep.\n"
}

// sweepUpstream scripts the two requests a sweep run makes: the item child's, answered by a
// `finish` call carrying status, then the Firing's own, answered with "swept".
func sweepUpstream(t *testing.T, status string) *stubllm.Server {
	t.Helper()
	return stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}},
	}, Turns: []stubllm.Turn{
		{When: &stubllm.Match{LastMessage: "check alpha in src"}, ToolCalls: []stubllm.ToolCall{{
			ID: "call_1", Name: tools.FinishToolName,
			Arguments: `{"status":"` + status + `","summary":"alpha checked"}`,
		}}},
		{Text: "swept"},
	}})
}

// recipeHeadless runs `apogee headless` through the real run.Once against upstream, with the
// sweep recipe skill written into the apogee home, and returns both streams and the error.
func recipeHeadless(t *testing.T, upstream *stubllm.Server, skill string, args ...string) (out, errOut string, err error) {
	t.Helper()
	assertNoAmbientApogeeConfig(t)
	t.Setenv(config.EnvMode, "")

	home := eventLinesHome(t, upstream.URL, headlessBeatModel)
	skillDir := filepath.Join(home, "skills", "sweep")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("create the skill folder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skill), 0o600); err != nil {
		t.Fatalf("write the recipe skill: %v", err)
	}
	cmd := newHeadlessCommandWith(headlessDeps{runner: run.Once})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader("stdin is never read for a recipe run"))
	cmd.SetArgs(append([]string{"--config", home, "--workspace", e2eWorkspace(t), "--mode", "plan"}, args...))
	err = cmd.ExecuteContext(context.Background())
	return outBuf.String(), errBuf.String(), err
}

// launchRequest is the Firing's own request: the one whose last message is the recipe's launch
// line, "/sweep …" followed by the result lines.
func launchRequest(t *testing.T, upstream *stubllm.Server) stubllm.Request {
	t.Helper()
	for _, req := range upstream.Requests() {
		if n := len(req.Messages); n > 0 && strings.HasPrefix(req.Messages[n-1].Content, "/sweep") {
			return req
		}
	}
	t.Fatalf("no request carried the recipe's launch line; saw %d request(s)", len(upstream.Requests()))
	return stubllm.Request{}
}

// TestHeadlessRecipeRunsBlockingWithDefaults drives `--recipe` through the real engine: the recipe
// runs as a blocking workflow before the model is asked anything, its `ask` stage takes the
// declared default and the result lines the model reads say so, ask_user is not on the run's menu
// (ADR 0033 decision 2: a Firing's Asker is nil), and a run with no text binds the optional input
// to its default — stdin is never read for it.
func TestHeadlessRecipeRunsBlockingWithDefaults(t *testing.T) {
	upstream := sweepUpstream(t, "ok")
	out, errOut, err := recipeHeadless(t, upstream, sweepRecipeSkill("    default: src\n"), "--recipe", "sweep")
	if err != nil {
		t.Fatalf("headless --recipe: %v (stderr: %q)", err, errOut)
	}
	upstream.AssertConsumed(t)
	if un := upstream.Unmatched(); len(un) > 0 {
		t.Errorf("the run made %d request(s) the script did not anticipate", len(un))
	}
	if strings.TrimSpace(out) != "swept" {
		t.Errorf("stdout = %q; want the model's answer alone", out)
	}

	req := launchRequest(t, upstream)
	launch := req.Messages[len(req.Messages)-1].Content
	if !strings.HasPrefix(launch, "/sweep\n\n") {
		t.Errorf("the launch line is not the bare /sweep an empty text makes:\n%s", launch)
	}
	if !strings.Contains(launch, "#1 alpha — ok — alpha checked") {
		t.Errorf("the model's message does not carry the item's result line:\n%s", launch)
	}
	if !strings.Contains(launch, "default taken: no one to ask") {
		t.Errorf("the result lines do not say the ask stage took its default:\n%s", launch)
	}
	if slices.Contains(req.Tools, tools.AskUserToolName) {
		t.Errorf("ask_user is on a --recipe run's menu: %v", req.Tools)
	}
}

// Under --format json the recipe's workflow streams its workflow_phase lines — started, the item
// finished on its receipt, finished — and the closing frame is a success.
func TestHeadlessRecipeStreamsWorkflowPhases(t *testing.T) {
	upstream := sweepUpstream(t, "ok")
	out, errOut, err := recipeHeadless(t, upstream, sweepRecipeSkill("    required: true\n"),
		"--format", "json", "--recipe", "sweep", "src")
	if err != nil {
		t.Fatalf("headless --recipe: %v (stderr: %q)", err, errOut)
	}
	lines := jsonEventLines(t, out)
	var phases []string
	for _, line := range lines {
		if line["event"] != "workflow_phase" {
			continue
		}
		data, _ := line["data"].(map[string]any)
		phase, _ := data["phase"].(string)
		phases = append(phases, phase)
	}
	for _, want := range []string{"started", "item_finished", "finished"} {
		if !slices.Contains(phases, want) {
			t.Errorf("the stream's workflow_phase lines are %v; want a %q among them", phases, want)
		}
	}
	_, data := finishedFrame(t, lines)
	wantExitCode(t, data, 0)
}

// A recipe whose every item blocked is a failed run, exit 1, though the model went on to answer.
func TestHeadlessRecipeWithEveryItemBlockedExits1(t *testing.T) {
	upstream := sweepUpstream(t, "blocked")
	out, errOut, err := recipeHeadless(t, upstream, sweepRecipeSkill("    required: true\n"), "--recipe", "sweep", "src")
	if err == nil {
		t.Fatalf("an all-blocked workflow exited 0 (stderr: %q)", errOut)
	}
	if code := exitCodeFor(err); code != exitRunFailed {
		t.Errorf("exit code = %d; want %d", code, exitRunFailed)
	}
	if !strings.Contains(err.Error(), "every item of recipe /sweep") {
		t.Errorf("err = %q; want the blocked workflow named", err.Error())
	}
	if strings.TrimSpace(out) != "swept" {
		t.Errorf("stdout = %q; the model's answer is still the product", out)
	}
}

// sweepVerifyRecipeSkill is the sweep recipe over two items, alpha and beta, followed by a verify
// stage with no `when:`, so a verify child checks every finished item, blocked or not.
func sweepVerifyRecipeSkill() string {
	return "---\nid: sweep\nsummary: sweep a list\ninputs:\n  - name: scope\n    required: true\n" +
		"recipe:\n" +
		"  - name: items\n    kind: fanout\n    over:\n      list: [alpha, beta]\n    task: \"check {item} in {scope}\"\n" +
		"  - name: check\n    kind: verify\n" +
		"---\nRun the sweep.\n"
}

// sweepVerifyUpstream scripts a sweepVerifyRecipeSkill run: each item child answers on the status
// given for it, each verify child confirms its item on an ok receipt, and the Firing answers
// "swept".
func sweepVerifyUpstream(t *testing.T, alphaStatus, betaStatus string) *stubllm.Server {
	t.Helper()
	item := func(name, status string) stubllm.Turn {
		return stubllm.Turn{When: &stubllm.Match{LastMessage: "check " + name + " in src"}, ToolCalls: []stubllm.ToolCall{{
			ID: "call_" + name, Name: tools.FinishToolName,
			Arguments: `{"status":"` + status + `","summary":"` + name + ` checked"}`,
		}}}
	}
	verify := func(name string) stubllm.Turn {
		return stubllm.Turn{When: &stubllm.Match{LastMessage: "The item is: " + name}, ToolCalls: []stubllm.ToolCall{{
			ID: "call_verify_" + name, Name: tools.FinishToolName,
			Arguments: `{"status":"ok","summary":"` + name + ` confirmed","verdict":"confirmed"}`,
		}}}
	}
	return stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}},
	}, Turns: []stubllm.Turn{
		item("alpha", alphaStatus), item("beta", betaStatus), verify("alpha"), verify("beta"),
		{Text: "swept"},
	}})
}

// The exit verdict counts the items the model's note counts: the fan-out's, never the verify
// receipts. Two blocked items whose verify children both answered ok are still a workflow whose
// every item blocked, exit 1; one blocked item of two is a run that landed, exit 0.
func TestHeadlessRecipeVerdictIgnoresVerifyReceipts(t *testing.T) {
	t.Run("every fan-out item blocked fails", func(t *testing.T) {
		upstream := sweepVerifyUpstream(t, "blocked", "blocked")
		_, errOut, err := recipeHeadless(t, upstream, sweepVerifyRecipeSkill(), "--recipe", "sweep", "src")
		if err == nil {
			t.Fatalf("an all-blocked workflow with ok verify receipts exited 0 (stderr: %q)", errOut)
		}
		upstream.AssertConsumed(t)
		if code := exitCodeFor(err); code != exitRunFailed {
			t.Errorf("exit code = %d; want %d", code, exitRunFailed)
		}
		if !regexp.MustCompile(`every item of recipe /sweep's workflow \S+ blocked \(2 of 2\)`).MatchString(err.Error()) {
			t.Errorf("err = %q; want every item named blocked, 2 of 2", err.Error())
		}
	})
	t.Run("one fan-out item of two blocked exits 0", func(t *testing.T) {
		upstream := sweepVerifyUpstream(t, "ok", "blocked")
		out, errOut, err := recipeHeadless(t, upstream, sweepVerifyRecipeSkill(), "--recipe", "sweep", "src")
		if err != nil {
			t.Fatalf("headless --recipe: %v (stderr: %q)", err, errOut)
		}
		upstream.AssertConsumed(t)
		if strings.TrimSpace(out) != "swept" {
			t.Errorf("stdout = %q; want the model's answer alone", out)
		}
	})
}

// A required input the text leaves unbound refuses the run before anything is sent: no one is
// there to ask for it, so it is item 20's `missing input` refusal, exit 2.
func TestHeadlessRecipeMissingRequiredInputNeverStarts(t *testing.T) {
	upstream := sweepUpstream(t, "ok")
	_, errOut, err := recipeHeadless(t, upstream, sweepRecipeSkill("    required: true\n"), "--recipe", "sweep")
	if err == nil {
		t.Fatalf("a recipe missing a required input ran (stderr: %q)", errOut)
	}
	if code := exitCodeFor(err); code != exitNotStarted {
		t.Errorf("exit code = %d; want %d", code, exitNotStarted)
	}
	if !strings.Contains(err.Error(), "missing input: scope") {
		t.Errorf("err = %q; want the missing input named", err.Error())
	}
	if n := len(upstream.Requests()); n != 0 {
		t.Errorf("the upstream saw %d request(s); a refused launch sends nothing", n)
	}
}

// The recipe launch reaches run.Spec through firingInputs: Recipe names the recipe and carries the
// argument as its Text, Prompt stays empty, and with no argument the Text is empty too — no stdin
// read, no empty-prompt refusal.
func TestHeadlessRecipeFlowsToTheRunnerSpec(t *testing.T) {
	t.Run("with text", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{Turns: 1, Workflow: run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFinished}}}
		if _, _, err := headlessRun(t, stub, "--recipe", "sweep", "  src  "); err != nil {
			t.Fatalf("headless --recipe: %v", err)
		}
		want := domain.RecipeLaunch{SkillID: "sweep", Text: "src"}
		if stub.spec.Recipe == nil || *stub.spec.Recipe != want || stub.spec.Prompt != "" {
			t.Errorf("spec.Recipe = %+v, spec.Prompt = %q; want %+v (the trimmed text) and no prompt",
				stub.spec.Recipe, stub.spec.Prompt, want)
		}
	})
	t.Run("without text", func(t *testing.T) {
		srv := headlessBeatServer(t)
		stub := &stubRunner{res: run.Result{Turns: 1, Workflow: run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFinished}}}
		t.Setenv(config.EnvMode, "")
		cmd := newHeadlessCommandWith(headlessDeps{
			runner:   stub.once,
			confiner: func() apogee.Confiner { return fenceableHost },
		})
		var outBuf, errBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetIn(strings.NewReader("this is not the recipe's text"))
		cmd.SetArgs([]string{"--config", testConfigHomeOn(t, srv, ""), "--workspace", t.TempDir(), "--recipe", "sweep"})
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("headless --recipe with no text: %v", err)
		}
		want := domain.RecipeLaunch{SkillID: "sweep"}
		if !stub.called || stub.spec.Recipe == nil || *stub.spec.Recipe != want || stub.spec.Prompt != "" {
			t.Errorf("called = %v, spec.Recipe = %+v, spec.Prompt = %q; want the run with empty text",
				stub.called, stub.spec.Recipe, stub.spec.Prompt)
		}
	})
	t.Run("a plain prompt names no recipe", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{Turns: 1}}
		if _, _, err := headlessRun(t, stub, "a prompt"); err != nil {
			t.Fatalf("headless: %v", err)
		}
		if stub.spec.Recipe != nil {
			t.Errorf("spec.Recipe = %+v; a plain prompt launches no recipe", stub.spec.Recipe)
		}
	})
}

// journalGate holds the journal tests' one reply, so the run is caught mid-flight with its journal
// open.
const journalGate = "journal-mid-run"

// journalPrompt is what the journal tests' headless run asks; the stub answers by position.
const journalPrompt = "say something while a watcher looks on"

// journalHeadlessRun is one real `apogee headless` (the given runner, run.Once or a wrapper of
// it) started in the background against stub in a home of its own. done carries the command's
// error; errOut is stderr, read only after done has delivered.
type journalHeadlessRun struct {
	home   string
	done   chan error
	errOut bytes.Buffer
}

func startJournalHeadless(
	t *testing.T,
	stub *stubllm.Server,
	runner func(context.Context, run.Spec) (run.Result, error),
	args ...string,
) *journalHeadlessRun {
	t.Helper()
	assertNoAmbientApogeeConfig(t)
	t.Setenv(config.EnvMode, "")

	r := &journalHeadlessRun{home: eventLinesHome(t, stub.URL, stub.Model), done: make(chan error, 1)}
	// Naming off: a second request would be a second thing to script.
	appendHomeConfig(t, r.home, "auto-title: false\n")
	cmd := newHeadlessCommandWith(headlessDeps{runner: runner})
	cmd.SetOut(io.Discard)
	cmd.SetErr(&r.errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{"--config", r.home, "--workspace", e2eWorkspace(t)}, args...))
	go func() { r.done <- cmd.ExecuteContext(context.Background()) }()
	return r
}

// journals lists the Event journals in the run's sessions store.
func (r *journalHeadlessRun) journals(t *testing.T) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(r.home, "sessions", "*.events.jsonl"))
	if err != nil {
		t.Fatalf("list the session journals: %v", err)
	}
	return paths
}

// awaitHeldRequest waits until the stub has the run's first request in hand — the run is then
// mid-flight, its reply held at journalGate.
func awaitHeldRequest(t *testing.T, stub *stubllm.Server) {
	t.Helper()
	testtime.Eventually(t, testtime.Budget(10*time.Second), func() bool { return len(stub.Requests()) > 0 },
		"the headless run to reach the upstream")
}

// TestHeadlessWritesALiveJournalWhileItRuns drives a real headless Firing whose reply the upstream
// holds: mid-run, sessions/<id>.events.jsonl exists and decodes, its opening run_started frame
// carries entries 0 and its next line is the Firing's prompt; once the run returns, the journal is
// gone and the record it shadowed is saved (ADR 0103).
func TestHeadlessWritesALiveJournalWhileItRuns(t *testing.T) {
	stub := stubllm.New(t, stubllm.Script{
		Model: headlessBeatModel,
		Turns: []stubllm.Turn{{Text: "watched answer", Await: journalGate}},
	})
	r := startJournalHeadless(t, stub, run.Once, journalPrompt)
	awaitHeldRequest(t, stub)

	paths := r.journals(t)
	if len(paths) != 1 {
		stub.Release(journalGate)
		err := <-r.done
		_ = err // joined so the run ends before the failure; the journal count is the finding
		t.Fatalf("mid-run the store holds %d journal(s) %q; want exactly the running Firing's", len(paths), paths)
	}
	body, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatalf("read the live journal: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if len(lines) < 2 {
		t.Fatalf("the live journal holds %d line(s); want the opening frame and the prompt:\n%s", len(lines), body)
	}
	for i, raw := range lines {
		if _, err := eventjson.Decode([]byte(raw)); err != nil {
			t.Errorf("journal line %d does not decode: %v\n%s", i+1, err, raw)
		}
	}
	var opening struct {
		Event string `json:"event"`
		Data  struct {
			Entries *int `json:"entries"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &opening); err != nil {
		t.Fatalf("parse the opening frame: %v", err)
	}
	if opening.Event != "run_started" || opening.Data.Entries == nil || *opening.Data.Entries != 0 {
		t.Errorf("the journal opens with %s; want run_started carrying entries 0", lines[0])
	}
	second, err := eventjson.Decode([]byte(lines[1]))
	if err != nil {
		t.Fatalf("decode the journal's second line: %v", err)
	}
	if second.Prompt == nil || second.Prompt.Text != journalPrompt || second.Prompt.Interjection {
		t.Errorf("the journal's second line is %s; want the Firing's prompt", lines[1])
	}
	id := strings.TrimSuffix(filepath.Base(paths[0]), ".events.jsonl")

	stub.Release(journalGate)
	if err := <-r.done; err != nil {
		t.Fatalf("headless: %v\nstderr: %s", err, r.errOut.String())
	}
	if left := r.journals(t); len(left) != 0 {
		t.Errorf("after the run the store still holds journal(s) %q; want the owner to have removed it", left)
	}
	if _, err := session.NewStore(filepath.Join(r.home, "sessions")).Load(id); err != nil {
		t.Errorf("the record %q the journal shadowed was not saved: %v", id, err)
	}
}

// TestHeadlessNoSaveWritesNoJournal: --no-save keeps no record, so it keeps no journal either — not
// even while the run is in flight.
func TestHeadlessNoSaveWritesNoJournal(t *testing.T) {
	stub := stubllm.New(t, stubllm.Script{
		Model: headlessBeatModel,
		Turns: []stubllm.Turn{{Text: "unrecorded answer", Await: journalGate}},
	})
	r := startJournalHeadless(t, stub, run.Once, "--no-save", journalPrompt)
	awaitHeldRequest(t, stub)

	mid := r.journals(t)
	stub.Release(journalGate)
	if err := <-r.done; err != nil {
		t.Fatalf("headless --no-save: %v\nstderr: %s", err, r.errOut.String())
	}
	if len(mid) != 0 {
		t.Errorf("a --no-save run wrote journal(s) %q mid-run; want none", mid)
	}
}

// TestHeadlessUnwritableJournalStillCompletesTheRun: a journal that cannot be opened — its path is
// already taken by a directory — is said once on stderr and the Firing runs to completion anyway,
// its record saved: the journal never fails the run.
func TestHeadlessUnwritableJournalStillCompletesTheRun(t *testing.T) {
	stub := stubllm.New(t, stubllm.Script{
		Model: headlessBeatModel,
		Turns: []stubllm.Turn{{Text: "answered regardless"}},
	})
	var recordID string
	blocking := func(ctx context.Context, spec run.Spec) (run.Result, error) {
		recordID = spec.RecordID
		open := spec.Journal
		spec.Journal = func(start run.JournalStart) run.LiveJournal {
			if err := os.Mkdir(spec.Store.JournalPath(start.RecordID), 0o700); err != nil {
				t.Errorf("block the journal path: %v", err)
			}
			return open(start)
		}
		return run.Once(ctx, spec)
	}
	r := startJournalHeadless(t, stub, blocking, journalPrompt)
	if err := <-r.done; err != nil {
		t.Fatalf("headless with an unwritable journal: %v\nstderr: %s", err, r.errOut.String())
	}
	if n := strings.Count(r.errOut.String(), "session journal stopped"); n != 1 {
		t.Errorf("the journal's failure was reported %d time(s); want once:\n%s", n, r.errOut.String())
	}
	if _, err := session.NewStore(filepath.Join(r.home, "sessions")).Load(recordID); err != nil {
		t.Errorf("the record was not saved past the journal's failure: %v", err)
	}
}

// budgetScript is the upstream the real-engine budget tests talk to: three ordered Turns, two of
// them tool calls that keep the Exchange open and the third the answer, so a Turn budget of 2
// stops the run at a boundary the model would have gone on from, and the answer is never asked for.
// The two calls differ — a repeat of the same call with the same arguments is the loop breaker's to
// answer inside its Turn — and each carries an id of its own, since the stub numbers an unset id by
// its position in the reply and two one-call replies would both send `call_1`.
func budgetScript() stubllm.Script {
	return stubllm.Script{
		Model: "budget-model",
		Turns: []stubllm.Turn{
			{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "list_dir", Arguments: `{"path":"."}`}}},
			{ToolCalls: []stubllm.ToolCall{{ID: "call_2", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
			{Text: budgetAnswer},
		},
	}
}

// budgetAnswer is budgetScript's third Turn: text a stopped run must never print.
const budgetAnswer = "The file says hello, three Turns in."

// budgetRecordID reads the saved record's id off a budget stop's error, the clause
// partialRunSuffix wrote.
var budgetRecordID = regexp.MustCompile(`\(partial run saved as (\S+)\)$`)

// headlessBudgetRun drives one `apogee headless` invocation through runner over budgetScript and a
// real workspace, and returns both streams, the command's error and the apogee home it ran in. The
// runner is run.Once, or a wrapper around it; the budget reaches it on the Spec headless builds.
func headlessBudgetRun(
	t *testing.T,
	runner func(context.Context, run.Spec) (run.Result, error),
	args ...string,
) (out, errOut, home string, err error) {
	t.Helper()
	srv := stubllm.New(t, budgetScript())
	home = eventLinesHome(t, srv.URL, srv.Model)
	t.Setenv(config.EnvMode, "")

	cmd := newHeadlessCommandWith(headlessDeps{
		runner:   runner,
		confiner: func() apogee.Confiner { return fenceableHost },
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{"--config", home, "--workspace", e2eWorkspace(t)}, args...))
	err = cmd.ExecuteContext(context.Background())
	return outBuf.String(), errBuf.String(), home, err
}

// wantBudgetStop asserts a real run's budget stop: exit 4, the error exactly the stderr line main
// prints (the budget, its limit and the saved record), the answer Turn never reached, and the
// record it names loadable from the run's home.
func wantBudgetStop(t *testing.T, out, errOut, home string, err error, line string) {
	t.Helper()
	if err == nil {
		t.Fatalf("the run was reported as a success; stderr: %s", errOut)
	}
	if code := exitCodeFor(err); code != exitBudgetStop {
		t.Fatalf("exit code = %d (%v); want %d", code, err, exitBudgetStop)
	}
	m := budgetRecordID.FindStringSubmatch(err.Error())
	if m == nil || !strings.HasPrefix(err.Error(), line+" (") {
		t.Fatalf("err = %q; want %q followed by the saved record", err.Error(), line)
	}
	if _, loadErr := session.NewStore(filepath.Join(home, "sessions")).Load(m[1]); loadErr != nil {
		t.Errorf("the record the stop names was not saved: %v", loadErr)
	}
	if strings.Contains(out, budgetAnswer) {
		t.Errorf("stdout carries the answer Turn the budget should have cut off: %q", out)
	}
}

// TestHeadlessStopsAtItsBudget drives the real engine to a budget stop from each layer the budget
// comes from, and through --format json: the run stops at the Turn boundary the budget falls on,
// saves its record and exits 4 with the one stderr line that names the budget.
func TestHeadlessStopsAtItsBudget(t *testing.T) {
	t.Run("--max-turns 2 stops after two Turns", func(t *testing.T) {
		out, errOut, home, err := headlessBudgetRun(t, run.Once, "--max-turns", "2", eventLinesPrompt)
		wantBudgetStop(t, out, errOut, home, err, "apogee: run stopped at its max-turns budget (2)")
		if !strings.Contains(errOut, "turns: 2") {
			t.Errorf("the summary does not count the two Turns kept: %q", errOut)
		}
	})

	t.Run("APOGEE_HEADLESS_MAX_TURNS stops it without the flag", func(t *testing.T) {
		t.Setenv(config.EnvHeadlessMaxTurns, "2")
		out, errOut, home, err := headlessBudgetRun(t, run.Once, eventLinesPrompt)
		wantBudgetStop(t, out, errOut, home, err, "apogee: run stopped at its max-turns budget (2)")
	})

	t.Run("--format json carries budget_stop", func(t *testing.T) {
		out, errOut, _, err := headlessBudgetRun(t, run.Once,
			"--format", "json", "--max-turns", "2", eventLinesPrompt)
		if code := exitCodeFor(err); err == nil || code != exitBudgetStop {
			t.Fatalf("err = %v; want exit %d (stderr: %s)", err, exitBudgetStop, errOut)
		}
		_, data := finishedFrame(t, jsonEventLines(t, out))
		wantExitCode(t, data, exitBudgetStop)
		want := map[string]any{"budget": "max-turns", "limit": "2"}
		if got := data["budget_stop"]; !reflect.DeepEqual(got, want) {
			t.Errorf("budget_stop = %v; want %v", got, want)
		}
		if data["saved"] != true {
			t.Errorf("saved = %v; a budget stop saves its record", data["saved"])
		}
	})

	t.Run("--max-wall-time stops it on the run's own clock", func(t *testing.T) {
		// The clock reaches run.Once through the runner headless is handed, after headless has
		// copied the budget on: each reading is an hour past the last, so the first Turn boundary
		// is already past a 30-minute budget.
		var mu sync.Mutex
		at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
		clock := func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			at = at.Add(testtime.Fixed(time.Hour))
			return at
		}
		runner := func(ctx context.Context, s run.Spec) (run.Result, error) {
			s.Now = clock
			return run.Once(ctx, s)
		}
		out, errOut, home, err := headlessBudgetRun(t, runner, "--max-wall-time", "30m", eventLinesPrompt)
		wantBudgetStop(t, out, errOut, home, err, "apogee: run stopped at its max-wall-time budget (30m0s)")
	})
}

// skillReportProbe is the stderr a skill-report test reads: it keeps every byte written and, the
// first time marker appears in them, records how many chat requests the upstream had received by
// then — so "printed before the model was asked anything" is an observation, not an ordering of
// two buffers read after the fact.
type skillReportProbe struct {
	upstream *stubllm.Server
	marker   string
	written  bytes.Buffer
	// requestsAtMarker is the upstream's chat-request count when marker first appeared; -1 until then.
	requestsAtMarker int
}

// Write keeps p and, on the write that first completes marker, reads the upstream's request log.
// headless serialises its own stderr (serialWriter), so writes never overlap.
func (p *skillReportProbe) Write(b []byte) (int, error) {
	n, err := p.written.Write(b)
	if p.requestsAtMarker < 0 && strings.Contains(p.written.String(), p.marker) {
		p.requestsAtMarker = len(p.upstream.Requests())
	}
	return n, err
}

// skillReportHeadless runs a plain-prompt `apogee headless` through the real run.Once against an
// upstream that answers "done", after layout has written SKILL.md files into the apogee home and
// the workspace. It returns stdout, the stderr probe watching for marker, and the error.
func skillReportHeadless(
	t *testing.T,
	marker string,
	layout func(home, workspace string),
) (out string, errOut *skillReportProbe, err error) {
	t.Helper()
	assertNoAmbientApogeeConfig(t)
	t.Setenv(config.EnvMode, "")

	upstream := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}},
	}, Turns: []stubllm.Turn{{Text: "done"}}})
	home := eventLinesHome(t, upstream.URL, headlessBeatModel)
	workspace := e2eWorkspace(t)
	layout(home, workspace)

	cmd := newHeadlessCommandWith(headlessDeps{runner: run.Once})
	var outBuf bytes.Buffer
	errOut = &skillReportProbe{upstream: upstream, marker: marker, requestsAtMarker: -1}
	cmd.SetOut(&outBuf)
	cmd.SetErr(errOut)
	cmd.SetArgs([]string{"--config", home, "--workspace", workspace, "--mode", "plan", "say done"})
	err = cmd.ExecuteContext(context.Background())
	return outBuf.String(), errOut, err
}

// writeSkillFile writes body as dir/SKILL.md, creating dir.
func writeSkillFile(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create the skill folder: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o600); err != nil {
		t.Fatalf("write the skill: %v", err)
	}
}

// TestHeadlessNamesASkillThatFailedToLoad pins the headless half of the failed-skill report: a
// project SKILL.md whose header will not parse is named on stderr — in skills.FailedLines' words —
// before the first request reaches the model, and stdout stays the model's answer alone.
func TestHeadlessNamesASkillThatFailedToLoad(t *testing.T) {
	const name = "half-quoted"

	out, errOut, err := skillReportHeadless(t, "  "+name+" — ", func(_, workspace string) {
		writeSkillFile(t, filepath.Join(workspace, ".apogee", "skills", name), "---\nnope: \"unbalanced\n---\nbody")
	})

	stderr := errOut.written.String()
	if err != nil {
		t.Fatalf("headless: %v (stderr: %q)", err, stderr)
	}
	if !strings.Contains(stderr, "1 skill found but not loaded:\n  "+name+" — ") {
		t.Fatalf("stderr does not name the skill that failed to load:\n%s", stderr)
	}
	if errOut.requestsAtMarker != 0 {
		t.Errorf("the report was printed after %d request(s) reached the model; want it before the first", errOut.requestsAtMarker)
	}
	if strings.TrimSpace(out) != "done" {
		t.Errorf("stdout = %q; want the model's answer alone", out)
	}
}

// TestHeadlessSaysNothingForAShadowedSkill pins the other half: a skill shadowed by a same-named
// one in the home library is a working skill, so a headless run reports nothing about it — the
// shadow stays the /skills report's to disclose.
func TestHeadlessSaysNothingForAShadowedSkill(t *testing.T) {
	const twin = "---\nname: twin\ndescription: one of two copies\n---\nbody\n"
	var home, workspace string

	out, errOut, err := skillReportHeadless(t, "twin", func(h, w string) {
		home, workspace = h, w
		writeSkillFile(t, filepath.Join(home, "skills", "twin"), twin)
		writeSkillFile(t, filepath.Join(workspace, ".apogee", "skills", "twin"), twin)
	})

	stderr := errOut.written.String()
	if err != nil {
		t.Fatalf("headless: %v (stderr: %q)", err, stderr)
	}
	// The fixture must really shadow, or the silence below would prove nothing.
	if skips := skills.NewProvider(skills.Sources{Home: home, Workspace: workspace}).Skipped(); len(skills.ShadowedLines(skips)) == 0 {
		t.Fatalf("the fixture shadows nothing; skips = %v", skips)
	}
	if strings.Contains(stderr, "twin") || strings.Contains(stderr, "not loaded") {
		t.Errorf("stderr reports the shadowed skill:\n%s", stderr)
	}
	if strings.TrimSpace(out) != "done" {
		t.Errorf("stdout = %q; want the model's answer alone", out)
	}
}

// loopBreakScript is the upstream a tool-loop-breaker retry is driven through: the model reads the
// workspace's file, then asks for the byte-identical read again — the repeat the breaker answers
// with a retry inside that Turn, never executing it — and then answers. The two calls carry ids of
// their own, since the stub numbers an unset id by its position in the reply and both one-call
// replies would otherwise send `call_1`.
func loopBreakScript() stubllm.Script {
	return stubllm.Script{
		Model: "loopbreak-model",
		Turns: []stubllm.Turn{
			{ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
			{ToolCalls: []stubllm.ToolCall{{ID: "call_2", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
			{Text: loopBreakAnswer},
		},
	}
}

// loopBreakAnswer is loopBreakScript's third Turn: the answer a run that survived the retry prints.
const loopBreakAnswer = "The file says hello."

// assertToolCallsAnswered fails unless every assistant tool call in the captured request is
// answered by a tool message before the next user or assistant message — the pairing a strict
// Chat Completions or Messages provider demands, which answers anything else with HTTP 400
// ("assistant tool calls must be answered before the next message").
func assertToolCallsAnswered(t *testing.T, req stubllm.Request) {
	t.Helper()
	msgs := req.Messages
	for i, m := range msgs {
		if m.Role != "assistant" || len(m.ToolCalls) == 0 {
			continue
		}
		answered := map[string]bool{}
		for _, next := range msgs[i+1:] {
			if next.Role != "tool" {
				break
			}
			answered[next.ToolCallID] = true
		}
		for _, call := range m.ToolCalls {
			if !answered[call.ID] {
				t.Errorf("request %d: assistant message %d's tool call %s (%s) has no tool result before "+
					"the next user or assistant message; a strict provider refuses it:\n%+v",
					req.N, i, call.ID, call.Name, msgs)
			}
		}
	}
}

// The journey the bench saw fault (unanswered-tool-calls-400): a headless run whose model repeats
// its previous tool call draws a tool-loop-breaker retry, and the retried request must still be
// one a strict provider accepts. The run exits 0, the event stream records the breaker's retry and
// no error, every request the upstream received pairs each assistant tool call with its result,
// and the breaker's directive reaches the model.
func TestHeadlessToolLoopBreakerRetryKeepsEveryToolCallAnswered(t *testing.T) {
	srv := stubllm.New(t, loopBreakScript())
	assertNoAmbientApogeeConfig(t)
	t.Setenv(config.EnvMode, "")
	home := eventLinesHome(t, srv.URL, srv.Model)

	cmd := newHeadlessCommandWith(headlessDeps{
		runner:   run.Once,
		confiner: func() apogee.Confiner { return fenceableHost },
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", home, "--workspace", e2eWorkspace(t), "--format", "json",
		"Read a.txt and tell me what it says"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("headless: %v (exit code %d; stderr: %q)", err, exitCodeFor(err), errBuf.String())
	}
	srv.AssertConsumed(t)

	lines := jsonEventLines(t, outBuf.String())
	_, data := finishedFrame(t, lines)
	wantExitCode(t, data, 0)
	fired := 0
	for _, line := range lines {
		event, _ := line["event"].(string)
		d, _ := line["data"].(map[string]any)
		switch event {
		case "error":
			t.Errorf("the stream records an error: %v", d)
		case "reaction_fired":
			if d["reaction"] == "tool-loop-breaker" && d["action"] == "retry" {
				fired++
			}
		}
	}
	if fired != 1 {
		t.Errorf("the stream records %d tool-loop-breaker retries; want 1:\n%s", fired, outBuf.String())
	}

	requests := srv.Requests()
	if len(requests) != 3 {
		t.Fatalf("the run made %d completion request(s); want 3 (the read, the repeat, the retry)", len(requests))
	}
	for _, req := range requests {
		assertToolCallsAnswered(t, req)
	}
	directive := false
	for _, m := range requests[2].Messages {
		if strings.Contains(m.Content, "you just called [read_file]") {
			directive = true
		}
	}
	if !directive {
		t.Errorf("the retried request does not carry the loop breaker's directive:\n%+v", requests[2].Messages)
	}
}

// The run the bench booked as a success (cutoff-reply-ends-run): its final reply was cut off at the
// output cap after one opening line, and it exited 0 with nothing written. With the one re-send cut
// off too, the run must exit 3 and name the cap, and the text that did arrive must still reach the
// stream as one `message` line, ahead of the `error` line that says it is not the answer.
func TestHeadlessCappedPreambleFinalReplyExitsFaulted(t *testing.T) {
	const keptText = "I will write the parser now." // the fixture's second reply, the one kept
	stub := stubllm.New(t, loadScript(t, "capped-preamble"))
	t.Setenv(config.EnvMode, "")
	home := eventLinesHome(t, stub.URL, stub.Model)

	out, errOut, err := headlessEventLines(t, run.Once, home, e2eWorkspace(t), "Write the parser")

	if code := exitCodeFor(err); err == nil || code != exitRunFaulted {
		t.Fatalf("err = %v (exit code %d); want exit %d (stderr: %q)", err, code, exitRunFaulted, errOut)
	}
	stub.AssertConsumed(t)

	lines := jsonEventLines(t, out)
	_, data := finishedFrame(t, lines)
	wantExitCode(t, data, exitRunFaulted)
	if data["faulted"] != true {
		t.Errorf("run_finished.faulted = %v; want true", data["faulted"])
	}
	if data["final_text"] != keptText {
		t.Errorf("run_finished.final_text = %v; want %q", data["final_text"], keptText)
	}
	fault, _ := data["fault"].(string)
	for _, want := range []string{"output cap", "max-output-tokens:", "no complete tool call arrived", "retried once"} {
		if !strings.Contains(fault, want) {
			t.Errorf("run_finished.fault = %q; want it to contain %q", fault, want)
		}
	}

	var ending []string
	for _, line := range lines {
		event, _ := line["event"].(string)
		if event != "message" && event != "error" {
			continue
		}
		ending = append(ending, event)
		if d, _ := line["data"].(map[string]any); event == "message" && d["text"] != keptText {
			t.Errorf("message line text = %v; want %q", d["text"], keptText)
		}
	}
	if want := []string{"message", "error"}; !reflect.DeepEqual(ending, want) {
		t.Errorf("message and error lines = %v; want %v, in that order", ending, want)
	}
}
