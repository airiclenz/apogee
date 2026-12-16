package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/daemon"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/probe"
	"github.com/airiclenz/apogee/internal/recall"
	"github.com/airiclenz/apogee/internal/scheme"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tools"
	"github.com/airiclenz/apogee/internal/tui"
)

// The label-walk pre-warm trigger is the mirror of the degradation gate: it fires exactly when
// Auto asks for confinement a host CAN enforce (Auto ∧ confine-asked ∧ FSWrite), so the Windows
// token backend's disk-label walk is paid at startup behind a progress notice rather than silently
// mid-session. Every other mode, an unconfined Auto, and a backend that reports no FSWrite leave it
// off. FSWrite is true on landlock/seatbelt too, so a true verdict there is expected — PrewarmLabelWalk
// is the no-op seam that keeps their startup byte-unchanged, not this predicate.
func TestShouldPrewarmLabelWalk(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		mode        apogee.Mode
		confine     bool
		fsWrite     bool
		wantPrewarm bool
	}{
		{name: "auto + confine + fs-write → pre-warm", mode: domain.ModeAuto, confine: true, fsWrite: true, wantPrewarm: true},
		{name: "auto + confine + no fs-write → off (degradation's territory)", mode: domain.ModeAuto, confine: true, fsWrite: false, wantPrewarm: false},
		{name: "auto UNCONFINED → off", mode: domain.ModeAuto, confine: false, fsWrite: true, wantPrewarm: false},
		{name: "ask-before + confine + fs-write → off (not Auto)", mode: domain.ModeAskBefore, confine: true, fsWrite: true, wantPrewarm: false},
		{name: "allow-edits + confine + fs-write → off (not Auto)", mode: domain.ModeAllowEdits, confine: true, fsWrite: true, wantPrewarm: false},
		{name: "plan + confine + fs-write → off (not Auto)", mode: domain.ModePlan, confine: true, fsWrite: true, wantPrewarm: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := shouldPrewarmLabelWalk(tt.mode, tt.confine, tt.fsWrite); got != tt.wantPrewarm {
				t.Errorf("shouldPrewarmLabelWalk(%q, %v, %v) = %v; want %v",
					tt.mode, tt.confine, tt.fsWrite, got, tt.wantPrewarm)
			}
		})
	}
}

// TestCaptureStderrRestoresOnGoexit pins the restore on the exit path the helper used to leak. A
// t.Fatal or t.Skip inside the wrapped call is a runtime.Goexit, which unwinds past the happy-path
// restore exactly as a panic does — t.Skip is that path with no failure to swallow. After the
// subtest returns, the process stderr must be the real one again and the reader goroutine must have
// ended; otherwise every later test writes its diagnostics into a pipe nobody reads.
func TestCaptureStderrRestoresOnGoexit(t *testing.T) {
	// Deliberately NOT parallel: captureStderr swaps the process-global os.Stderr.
	orig := os.Stderr
	before := runtime.NumGoroutine()

	t.Run("the wrapped call bails", func(sub *testing.T) {
		captureStderr(sub, func() { sub.Skip("bail") })
		sub.Fatal("captureStderr returned after a Goexit inside the wrapped call")
	})

	if os.Stderr != orig {
		t.Errorf("os.Stderr = %v after a bailed capture; want the original %v", os.Stderr, orig)
	}
	// The reader ends once the cleanup closes the write end. Poll for `<=`, never `==`: other tests'
	// background goroutines (httptest idle connections) wind down asynchronously and an equality flakes.
	expired := testtime.Expiry(testtime.Budget(2 * time.Second))
	for runtime.NumGoroutine() > before {
		if expired() {
			t.Errorf("goroutines = %d after a bailed capture; want <= the %d before it",
				runtime.NumGoroutine(), before)
			break
		}
		time.Sleep(testtime.Fixed(10 * time.Millisecond))
	}
}

// runRoot threads opts.contextWindow — which is now the `context-window:` PIN and nothing else,
// since startup no longer probes — into both places that read it: the TUI's own ContextWindow (the
// footer's window and the gauge denominator) and, as the pin, the rebind closure, where it must
// outrank whatever the heartbeat observes (ADR 0024, decision 9). The unknown-window honesty line
// this test used to observe the threading through has moved into the TUI's rebind fold, where the
// window is actually known or not; internal/tui's TestUnknownWindowNotedOnBind owns it now.
func TestRunRootThreadsContextWindow(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		contextWindow int
		observed      int
		wantBound     int
	}{
		{name: "pinned window outranks the observation", contextWindow: 16384, observed: 131072, wantBound: 16384},
		{name: "unpinned adopts whatever the beat observed", contextWindow: 0, observed: 131072, wantBound: 131072},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := &recordingLauncher{}
			opts := config.Options{
				Endpoint:      "http://127.0.0.1:1111",
				Model:         "fake",
				StartupEntry:  config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
				Mode:          "ask-before",
				Workspace:     t.TempDir(),
				ContextWindow: tt.contextWindow,
				AutoCompact:   true,
			}

			if err := runRoot(context.Background(), opts, rec.launch); err != nil {
				t.Fatalf("runRoot: %v", err)
			}
			if rec.opts.ContextWindow != tt.contextWindow {
				t.Errorf("tui.Options.ContextWindow = %d; want the threaded %d", rec.opts.ContextWindow, tt.contextWindow)
			}
			if !serverActsOf(rec.opts).CanRebind {
				t.Fatal("tui.ServerActs.CanRebind is false; the composition root did not wire the rebind closure")
			}
			result, err := rec.opts.Server.Rebind("fake", tt.observed, domain.EffortDialectNone)
			if err != nil {
				t.Fatalf("Rebind: %v", err)
			}
			if result.ContextWindow != tt.wantBound {
				t.Errorf("bound window = %d; want %d (pin = %d, observed = %d)",
					result.ContextWindow, tt.wantBound, tt.contextWindow, tt.observed)
			}
			// The build version is threaded into Options from the single source (the embedded
			// VERSION file, via apogee.Version), which never resolves empty (blank ⇒ "dev").
			if rec.opts.Version == "" {
				t.Error("tui.Options.Version is empty; the build version was not threaded from apogee.Version")
			}
		})
	}
}

// runRoot resolves the configured system prompt (ADR 0023) for the RESOLVED model BEFORE it
// constructs anything, so a defect in the selected source fails startup naming the config key
// rather than silently sending no prompt. Both halves of the selected-source resolution are
// exercised at the call site — an unreadable file and an unknown placeholder — which is what
// proves the call is wired into the composition root at all (the gap TestResolveSystemPrompt,
// which calls the helper directly, leaves open).
func TestRunRootSystemPromptResolutionFails(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		sp   config.SystemPromptSettings
		// wantErr are the substrings the surfaced error must carry.
		wantErr []string
	}{
		{
			name:    "an unreadable global file",
			sp:      config.SystemPromptSettings{Global: config.PromptSource{File: filepath.Join("prompts", "absent-prompt.md")}},
			wantErr: []string{"system-prompt-file", "absent-prompt.md"},
		},
		{
			name:    "an unknown placeholder in the inline prompt",
			sp:      config.SystemPromptSettings{Global: config.PromptSource{Text: "hi {{bogus}}"}},
			wantErr: []string{"system-prompt-text", "{{bogus}}", "{{workspace}}"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			rec := &recordingLauncher{}
			opts := config.Options{
				Endpoint:     "http://127.0.0.1:1111",
				Model:        "fake",
				Mode:         "ask-before",
				Workspace:    t.TempDir(),
				ConfigDir:    t.TempDir(), // the apogee home a relative prompt path resolves against
				SystemPrompt: tt.sp,
			}

			err := runRoot(context.Background(), opts, rec.launch)
			if err == nil {
				t.Fatal("runRoot: want the system-prompt resolution error, got nil")
			}
			for _, want := range tt.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q; want it to contain %q", err, want)
				}
			}
			if rec.called {
				t.Error("the launcher ran; a system-prompt defect must fail startup before launch")
			}
		})
	}
}

// runRoot folds the resolved context-file name list into apogee.Config.ContextFiles, which is what
// makes the `context-files:` block reach the engine at all. The engine keeps no accessor for the
// list yet, so the threading is proven at its one observable seam: the construction gate that
// refuses a name reaching outside the workspace (internal/agent's own defense-in-depth check).
// A list that never arrived would construct happily — which is exactly the regression this pins.
func TestRunRootThreadsContextFiles(t *testing.T) {
	t.Parallel()
	t.Run("a workspace-relative list constructs and launches", func(t *testing.T) {
		t.Parallel()
		workspace := t.TempDir()
		// Only the first name exists: discovery, not a requirement, so startup must not care.
		if err := os.WriteFile(filepath.Join(workspace, "AGENTS.md"), []byte("house rules\n"), 0o600); err != nil {
			t.Fatalf("write AGENTS.md: %v", err)
		}
		rec := &recordingLauncher{}
		opts := config.Options{
			Endpoint:     "http://127.0.0.1:1111",
			Model:        "fake",
			StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
			Mode:         "ask-before",
			Workspace:    workspace,
			ConfigDir:    t.TempDir(),
			ContextFiles: []string{"AGENTS.md", "docs/absent.md"},
		}
		if err := runRoot(context.Background(), opts, rec.launch); err != nil {
			t.Fatalf("runRoot: %v", err)
		}
		if !rec.called {
			t.Error("the launcher did not run; a resolved context-file list must not block startup")
		}
	})

	t.Run("a name reaching outside the workspace fails startup before launch", func(t *testing.T) {
		t.Parallel()
		rec := &recordingLauncher{}
		opts := config.Options{
			Endpoint:     "http://127.0.0.1:1111",
			Model:        "fake",
			StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
			Mode:         "ask-before",
			Workspace:    t.TempDir(),
			ConfigDir:    t.TempDir(),
			ContextFiles: []string{filepath.Join("..", "outside.md")},
		}
		err := runRoot(context.Background(), opts, rec.launch)
		if err == nil {
			t.Fatal("runRoot: want the engine's context-file gate to refuse the name, got nil " +
				"(the list never reached apogee.Config.ContextFiles)")
		}
		for _, want := range []string{"ContextFiles", "escapes"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %q; want it to contain %q", err, want)
			}
		}
		if rec.called {
			t.Error("the launcher ran; a refused context-file name must fail startup before launch")
		}
	})
}

// The resolved `ui:` block reaches the renderer WHOLE: runRoot hands config's resolved
// domain.UIPrefs to tui.Options.UI as the one value it is, with nothing flattened, dropped or
// flipped on the way — the polarity the config spells (show-scrollbar, task-list-open) is the
// polarity the renderer reads. The literal sits off every default on every field, so a wiring
// that rebuilt the block field by field and lost or inverted one fails on that field.
func TestRunRootCarriesTheUIPrefsWhole(t *testing.T) {
	t.Parallel()
	ui := domain.UIPrefs{
		Spinner:          tui.SpinnerGlitter,
		SpinnerColor:     false,
		ShowScrollbar:    false,
		ColorScheme:      "light",
		StallAfter:       90 * time.Second,
		Inspector:        true,
		SkillSuggestions: false,
		TaskListOpen:     false,
		ToolsOpen:        true,
		ToolsFoldOver:    7,
		// Off against its true default; the zero value, named so the literal states every field.
		ToolsAutoCollapse: false,
	}
	rec := &recordingLauncher{}
	opts := config.Options{
		Endpoint:     "http://127.0.0.1:1111",
		Model:        "fake",
		StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
		Mode:         "ask-before",
		Workspace:    t.TempDir(),
		UI:           ui,
	}
	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}
	if rec.opts.UI != ui {
		t.Errorf("tui.Options.UI = %+v; want the resolved block carried whole, %+v", rec.opts.UI, ui)
	}
}

// The `ui.color-scheme:` key reaches the renderer RESOLVED: runRoot reads the schemes folder under
// the apogee home this run uses and hands tui.Options the palette itself, plus whatever the load
// cost — the name it loaded under rides in the block (tui.Options.UI.ColorScheme). Reading files is the composition root's job — the renderer is
// handed colours, never a path.
//
// The two cases are the two halves of the forgiving contract (ADR 0040 design call 8): a user file
// SHADOWS the built-in it shares a name with, and a name nothing answers to costs a warning that
// says which name rather than the session.
func TestRunRootResolvesTheColorScheme(t *testing.T) {
	t.Parallel()

	t.Run("a user file shadows the built-in of the same name", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, "schemes"), 0o700); err != nil {
			t.Fatalf("create schemes dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(home, "schemes", "dark.yaml"),
			[]byte("error: \"#010203\"\n"), 0o600); err != nil {
			t.Fatalf("write scheme: %v", err)
		}

		rec := &recordingLauncher{}
		opts := config.Options{
			Endpoint:     "http://127.0.0.1:1111",
			Model:        "fake",
			StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
			Mode:         "ask-before",
			ConfigDir:    home,
			Workspace:    t.TempDir(),
			UI:           domain.UIPrefs{Spinner: tui.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "dark"},
		}
		if err := runRoot(context.Background(), opts, rec.launch); err != nil {
			t.Fatalf("runRoot: %v", err)
		}
		if got := rec.opts.ColorScheme.Error; got != "#010203" {
			t.Errorf("tui.Options.ColorScheme.Error = %q; want the user file's %q", got, "#010203")
		}
		// The keys the file leaves out are the built-in's, which is what makes a two-line scheme a
		// usable one.
		if got := rec.opts.ColorScheme.Surface; got != scheme.Default().Surface {
			t.Errorf("tui.Options.ColorScheme.Surface = %q; want the default %q", got, scheme.Default().Surface)
		}
		if rec.opts.UI.ColorScheme != "dark" {
			t.Errorf("tui.Options.UI.ColorScheme = %q; want %q", rec.opts.UI.ColorScheme, "dark")
		}
		if len(rec.opts.ColorSchemeWarnings) != 0 {
			t.Errorf("a well-formed scheme warned: %v", rec.opts.ColorSchemeWarnings)
		}
	})

	t.Run("an unknown name keeps the default palette and says so", func(t *testing.T) {
		t.Parallel()
		rec := &recordingLauncher{}
		opts := config.Options{
			Endpoint:     "http://127.0.0.1:1111",
			Model:        "fake",
			StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
			Mode:         "ask-before",
			ConfigDir:    t.TempDir(),
			Workspace:    t.TempDir(),
			UI:           domain.UIPrefs{Spinner: tui.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "no-such-scheme"},
		}
		if err := runRoot(context.Background(), opts, rec.launch); err != nil {
			t.Fatalf("runRoot refused an unknown colour scheme: %v", err)
		}
		if rec.opts.ColorScheme != scheme.Default() {
			t.Errorf("tui.Options.ColorScheme = %+v; want the default palette", rec.opts.ColorScheme)
		}
		if len(rec.opts.ColorSchemeWarnings) != 1 {
			t.Fatalf("warnings = %v; want exactly one naming the scheme", rec.opts.ColorSchemeWarnings)
		}
		if !strings.Contains(rec.opts.ColorSchemeWarnings[0], "no-such-scheme") {
			t.Errorf("warning = %q; want it to name the scheme that was asked for", rec.opts.ColorSchemeWarnings[0])
		}
	})

	// The live half (ADR 0040 design call 7): the settings picker's vocabulary and the resolve
	// behind an answer to it. Both are asked AFTER launch, over a folder written after launch, which
	// is the property that matters — a list or a palette captured at start-up would leave a human who
	// has just written a scheme file unable to pick it without restarting.
	t.Run("the picker seams read the schemes folder on every ask", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		rec := &recordingLauncher{}
		opts := config.Options{
			Endpoint:     "http://127.0.0.1:1111",
			Model:        "fake",
			StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
			Mode:         "ask-before",
			ConfigDir:    home,
			Workspace:    t.TempDir(),
			UI:           domain.UIPrefs{Spinner: tui.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "dark"},
		}
		if err := runRoot(context.Background(), opts, rec.launch); err != nil {
			t.Fatalf("runRoot: %v", err)
		}
		if rec.opts.Schemes == nil {
			t.Fatal("the colour-scheme host is unwired; the settings row could not switch anything")
		}

		// The folder does not even exist yet at launch: the built-ins are still offered.
		if names := rec.opts.Schemes.List(); len(names) == 0 {
			t.Fatal("Schemes.List offered nothing; the built-ins are always available")
		}
		if err := os.MkdirAll(filepath.Join(home, "schemes"), 0o700); err != nil {
			t.Fatalf("create schemes dir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(home, "schemes", "mine.yaml"),
			[]byte("error: \"#010203\"\nbackdrop: \"#ffffff\"\n"), 0o600); err != nil {
			t.Fatalf("write scheme: %v", err)
		}
		if names := rec.opts.Schemes.List(); !slices.Contains(names, "mine") {
			t.Errorf("Schemes.List = %v after the file was written; want it to name \"mine\"", names)
		}

		// And resolving it reads that same file — with its unknown key rendered to a line the
		// renderer prints rather than a scheme.Warning it would have to format.
		s, warnings, ok := rec.opts.Schemes.Resolve("mine")
		if !ok {
			t.Fatal("the wired colour-scheme host cannot resolve; the settings row could not switch anything")
		}
		if s.Error != "#010203" {
			t.Errorf("Schemes.Resolve(\"mine\").Error = %q; want the file's %q", s.Error, "#010203")
		}
		if len(warnings) != 1 || !strings.Contains(warnings[0], "backdrop") {
			t.Errorf("warnings = %v; want one rendered line naming the unknown key", warnings)
		}
	})

	// The third seam of the same folder: `/color-scheme export` is the only way a scheme file comes
	// into existence, since the built-ins are embedded and never installed. It must write into the
	// folder the OTHER two read, or an exported scheme would be invisible to the picker that is
	// supposed to offer it.
	t.Run("export writes into the folder the picker reads", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		rec := &recordingLauncher{}
		opts := config.Options{
			Endpoint:     "http://127.0.0.1:1111",
			Model:        "fake",
			StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
			Mode:         "ask-before",
			ConfigDir:    home,
			Workspace:    t.TempDir(),
			UI:           domain.UIPrefs{Spinner: tui.SpinnerSnake, SpinnerColor: true, ShowScrollbar: true, ColorScheme: "dark"},
		}
		if err := runRoot(context.Background(), opts, rec.launch); err != nil {
			t.Fatalf("runRoot: %v", err)
		}
		if rec.opts.Schemes == nil {
			t.Fatal("the colour-scheme host is unwired; no scheme file could ever be edited")
		}

		path, err := rec.opts.Schemes.Export("dark")
		if err != nil {
			t.Fatalf("Schemes.Export(\"dark\"): %v", err)
		}
		if want := filepath.Join(home, "schemes", "dark.yaml"); path != want {
			t.Errorf("Schemes.Export wrote %q, want %q — the picker reads that folder", path, want)
		}
		if names := rec.opts.Schemes.List(); !slices.Contains(names, "dark") {
			t.Errorf("Schemes.List = %v after the export; want the written copy to be offered", names)
		}
		// Never twice: an export that overwrote a scheme somebody had been editing would destroy it.
		if _, err := rec.opts.Schemes.Export("dark"); err == nil {
			t.Error("a second export overwrote the file; it must be refused")
		}
	})
}

// The three Auto startup lines are branches at the same site, and the first two never both fire:
// confine=false is the blanket-loosen WARNING, confine=true on an unfenceable backend is the
// degradation notice. The third is the residual disclosure — confine=true on a backend that CAN
// fence but leaves a write-class access open (truncate(2) at landlock ABI 1–2, or connect(2)
// AF_UNIX and mach-lookup, ADR 0112) — which is the degradation notice's mirror in FSWrite and
// so can never accompany it.
//
// Every cell is dictated through the boot's confiner dependency (rootDeps) rather than read off
// this machine's real backend: what a kernel can fence decides which branch speaks, so a
// host-derived expectation only ever drives the one cell that host happens to be in — and leaves
// the silent half of each branch, which is where a deleted print hides, unasserted on every machine.
func TestRunRootConfinementStartupNotices(t *testing.T) {
	// Deliberately NOT parallel: captureStderr swaps the process-global os.Stderr.
	const (
		unconfinedWarning = "running UNCONFINED"
		degradedNotice    = "auto mode is gating terminal commands"
		residualNotice    = "cannot fence"
	)
	var (
		unfenceable = apogee.ConfinementCaps{}
		fenced      = apogee.ConfinementCaps{FSWrite: true}
		leakyFence  = apogee.ConfinementCaps{FSWrite: true, Residuals: []string{"truncate(2)"}}
	)

	tests := []struct {
		name         string
		mode         string
		confine      bool
		caps         apogee.ConfinementCaps
		wantWarning  bool
		wantDegraded bool
		wantResidual bool
	}{
		// The posture, not the backend: an acknowledged disposable host warns and says nothing else,
		// even where the backend it is not using has a hole in it.
		{name: "auto unconfined → warning only", mode: "auto", confine: false, caps: leakyFence,
			wantWarning: true},
		{name: "auto confined, a backend that cannot fence → the degradation notice", mode: "auto",
			confine: true, caps: unfenceable, wantDegraded: true},
		{name: "auto confined, a fence with a known hole → the residual disclosure", mode: "auto",
			confine: true, caps: leakyFence, wantResidual: true},
		{name: "auto confined, a fence with no known hole → silent", mode: "auto",
			confine: true, caps: fenced},
		{name: "ask-before makes no confinement promise → silent", mode: "ask-before",
			confine: true, caps: leakyFence},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := rootDeps{confiner: func() apogee.Confiner { return fakeConfiner{caps: tt.caps} }}
			rec := &recordingLauncher{}
			opts := config.Options{
				Endpoint:           "http://127.0.0.1:1111",
				Model:              "fake",
				StartupEntry:       config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
				Mode:               tt.mode,
				Workspace:          t.TempDir(),
				ConfineToWorkspace: tt.confine,
			}

			var runErr error
			stderr := captureStderr(t, func() {
				runErr = runRootWith(context.Background(), opts, config.ProjectOffer{}, rec.launch, deps)
			})

			if runErr != nil {
				t.Fatalf("runRoot: %v", runErr)
			}
			if got := strings.Contains(stderr, unconfinedWarning); got != tt.wantWarning {
				t.Errorf("unconfined-Auto warning present = %v; want %v (stderr = %q)", got, tt.wantWarning, stderr)
			}
			if got := strings.Contains(stderr, degradedNotice); got != tt.wantDegraded {
				t.Errorf("degradation notice present = %v; want %v (caps = %+v, stderr = %q)",
					got, tt.wantDegraded, tt.caps, stderr)
			}
			if got := strings.Contains(stderr, residualNotice); got != tt.wantResidual {
				t.Errorf("residual notice present = %v; want %v (caps = %+v, stderr = %q)",
					got, tt.wantResidual, tt.caps, stderr)
			}
			if tt.wantResidual && !strings.Contains(stderr, "truncate(2)") {
				t.Errorf("the disclosure does not name the access it is about: %q", stderr)
			}

			// The transcript half (apogee-2sj): whatever went to stderr is handed to the TUI,
			// verbatim and in print order, and nothing else is — a silent cell hands over nil.
			// The label pre-warm's lines, where it prints any, speak through the same announce, so the
			// two surfaces are equal on every host.
			var wantNotices string
			if len(rec.opts.StartupNotices) > 0 {
				wantNotices = strings.Join(noticeTexts(rec.opts.StartupNotices), "\n") + "\n"
			}
			if wantNotices != stderr {
				t.Errorf("tui.Options.StartupNotices = %+v; want exactly the stderr lines %q",
					rec.opts.StartupNotices, stderr)
			}

			// And how loud each is in the transcript (layout.md, "The start-up box"): the warning and
			// the degradation need the human and keep their own line, while the residual is a routine
			// record the session log gathers — disclosed there (ADR 0112, amended 2026-11-12).
			// Each notice names its kind, so its class is the TUI's table's and never the zero kind's
			// loud-by-default.
			for _, n := range rec.opts.StartupNotices {
				if n.Kind == 0 {
					t.Errorf("startup notice %q names no Kind; every announced notice must", n.Text)
				}
				wantLoud := !strings.Contains(n.Text, residualNotice)
				if n.Loud() != wantLoud {
					t.Errorf("startup notice %q is Loud() = %v; want %v", n.Text, n.Loud(), wantLoud)
				}
			}

			// The residual's transcript wording is the TUI's (its kind's): it words the session-log
			// notes from tui.Options.Confinement, so the notice names its kind and the TUI is handed
			// the same backend and capabilities stderr's text was built from — while stderr above
			// still prints probe.ResidualNotice byte for byte.
			if tt.wantResidual {
				assertResidualLogWording(t, rec.opts, stderr, tt.caps)
			}
		})
	}
}

// The label walk's progress is a startup notice like every other (ADR 0020 §2): each line it prints
// is announced the moment its newline arrives — on stderr before the wait it explains, never held
// until the walk returns — and handed to the TUI with its own routine kind; a last line the walk left
// without a newline is announced once it returns. Before this, the composition root handed the walk
// raw os.Stderr, so on Windows its line reached the shell scrollback and never the transcript.
//
// The seam is what lets it bite off Windows, where the real walk is an empty function. The fake's
// stderr marker stands for the walk's wait: whatever reaches stderr mid-walk lands after an announced
// first line and before a buffered one. Its own test, never a row of
// TestRunRootConfinementStartupNotices, whose loop wants every non-residual notice loud.
func TestRunRootAnnouncesTheLabelWalkPrewarmAsItPrints(t *testing.T) {
	// Deliberately NOT parallel: it swaps the prewarmLabelWalk package seam, and captureStderr swaps
	// the process-global os.Stderr.
	const (
		firstLine     = "apogee: labelling the workspace"
		midWalkMarker = "the walk is still running"
		secondLine    = "apogee: the label walk's last line, with no newline"
	)
	prev := prewarmLabelWalk
	prewarmLabelWalk = func(_ apogee.Confiner, _ string, out io.Writer) {
		_, _ = io.WriteString(out, firstLine+"\n")
		_, _ = fmt.Fprintln(os.Stderr, midWalkMarker)
		_, _ = io.WriteString(out, secondLine)
	}
	t.Cleanup(func() { prewarmLabelWalk = prev })

	fenced := apogee.ConfinementCaps{FSWrite: true}
	deps := rootDeps{confiner: func() apogee.Confiner { return fakeConfiner{caps: fenced} }}
	rec := &recordingLauncher{}
	opts := config.Options{
		Endpoint:           "http://127.0.0.1:1111",
		Model:              "fake",
		StartupEntry:       config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
		Mode:               "auto",
		Workspace:          t.TempDir(),
		ConfineToWorkspace: true,
	}

	var runErr error
	stderr := captureStderr(t, func() {
		runErr = runRootWith(context.Background(), opts, config.ProjectOffer{}, rec.launch, deps)
	})

	if runErr != nil {
		t.Fatalf("runRoot: %v", runErr)
	}
	if want := firstLine + "\n" + midWalkMarker + "\n" + secondLine + "\n"; stderr != want {
		t.Errorf("stderr = %q; want %q — the first line announced before the walk went on, the "+
			"last flushed once it returned", stderr, want)
	}
	gotTexts := noticeTexts(rec.opts.StartupNotices)
	if want := []string{firstLine, secondLine}; !slices.Equal(gotTexts, want) {
		t.Errorf("tui.Options.StartupNotices texts = %q; want %q", gotTexts, want)
	}
	for _, n := range rec.opts.StartupNotices {
		if n.Kind != tui.NoticeLabelWalk {
			t.Errorf("startup notice %q has kind %d; want tui.NoticeLabelWalk", n.Text, n.Kind)
		}
		if n.Loud() {
			t.Errorf("startup notice %q is loud; the label walk's progress is a routine record", n.Text)
		}
	}
}

// A session started with no workspace stated takes the working directory as its workspace and the
// repository top above it as its Project root — the config source's answer, reached through the
// Driver host (openDriverHost resolves an empty workspace to the working directory before it walks
// for the root). A boot that resolved the roots without the source would hand the renderer no
// Project root, and skills under the repository's .apogee/ would be labelled "elsewhere".
func TestRunRootTakesTheProjectRootWithNoWorkspace(t *testing.T) {
	// Deliberately NOT parallel: t.Chdir moves the process-wide working directory.
	repo := t.TempDir()
	for _, dir := range []string{".git", ".apogee", filepath.Join("src", "pkg")} {
		if err := os.MkdirAll(filepath.Join(repo, dir), 0o700); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
	}
	t.Chdir(filepath.Join(repo, "src", "pkg"))
	wantRoot, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	rec := &recordingLauncher{}
	opts := config.Options{
		Endpoint:     "http://127.0.0.1:1111",
		Model:        "fake",
		StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
		Mode:         "ask-before",
		ConfigDir:    t.TempDir(),
	}
	deps := rootDeps{confiner: hostConfiner(fenceableHost)}
	if err := runRootWith(context.Background(), opts, config.ProjectOffer{}, rec.launch, deps); err != nil {
		t.Fatalf("runRootWith: %v", err)
	}

	if rec.opts.ProjectRoot != wantRoot {
		t.Errorf("the renderer's Project root = %q, want the repository top %q", rec.opts.ProjectRoot, wantRoot)
	}
}

// assertResidualLogWording checks the one residual notice runRoot announced: stderr carries
// probe.ResidualNotice's text byte for byte, the notice carrying it names the residual kind (whose
// transcript wording the TUI composes), and opts.Confinement hands the TUI the fake backend's name
// and the capabilities that text was built from — the facts the TUI words the session-log notes off.
func assertResidualLogWording(t *testing.T, opts tui.Options, stderr string, caps apogee.ConfinementCaps) {
	t.Helper()

	backend := probe.BackendName(fakeConfiner{})
	want := probe.ResidualNotice(backend, caps, domain.ModeAuto, true)
	if !strings.Contains(stderr, want+"\n") {
		t.Errorf("stderr = %q; want probe.ResidualNotice's text byte for byte %q", stderr, want)
	}
	at := slices.IndexFunc(opts.StartupNotices, func(n tui.Notice) bool { return n.Text == want })
	if at < 0 {
		t.Fatalf("no startup notice carries the residual text; notices = %+v", opts.StartupNotices)
	}
	if kind := opts.StartupNotices[at].Kind; kind != tui.NoticeFenceResidual {
		t.Errorf("residual notice Kind = %v; want tui.NoticeFenceResidual", kind)
	}
	if got := opts.Confinement; got.Backend != backend || !reflect.DeepEqual(got.Caps, caps) {
		t.Errorf("tui.Options.Confinement = %+v; want backend %q with the announced caps %+v", got, backend, caps)
	}
}

// noticeTexts is each startup notice's text, in print order — what stderr carried, one line each.
func noticeTexts(notices []tui.Notice) []string {
	out := make([]string, 0, len(notices))
	for _, n := range notices {
		out = append(out, n.Text)
	}
	return out
}

// The presentation ladder's mechanisms are wired per session (ADR 0019): an Opener only where
// one could reach the eyes of the user (a LOCAL session with auto-open on), a doc server only
// where those eyes are on another machine (a REMOTE session). tui.Presentation reads a nil field
// as "a rung this host did not wire" rather than as a failure, so the zero cases below are the
// feature, not a gap — and rung 0, the transcript line, needs nothing from here at all.
func TestPresentationRungs(t *testing.T) {
	t.Parallel()
	// The owner's Zed-remoted devbox, as sshd writes it: "<client ip> <client port> <server ip>
	// <server port>". The third field is the address the user's machine reaches this box on.
	const devboxSSH = "192.168.64.1 50072 192.168.64.2 22"

	tests := []struct {
		name       string
		cfg        config.PresentSettings
		env        map[string]string
		wantLocal  bool
		wantOpener bool
		wantDocs   bool
		wantHost   string
		wantPort   int
	}{
		{
			name:       "local desktop + auto-open → the opener, no server",
			cfg:        config.PresentSettings{AutoOpen: true},
			wantLocal:  true,
			wantOpener: true,
		},
		{
			name:       "local + a command override → the opener carries the template",
			cfg:        config.PresentSettings{AutoOpen: true, Command: "zed {path}"},
			wantLocal:  true,
			wantOpener: true,
		},
		{
			name:      "local + auto-open off → no mechanism at all (rung 0 still runs)",
			cfg:       config.PresentSettings{AutoOpen: false, Command: "zed {path}"},
			wantLocal: true,
		},
		{
			name:     "remote → the doc server, advertising the SSH server IP; never an opener",
			cfg:      config.PresentSettings{AutoOpen: true, Port: 8934},
			env:      map[string]string{"SSH_CONNECTION": devboxSSH},
			wantDocs: true,
			wantHost: "192.168.64.2",
			wantPort: 8934,
		},
		{
			name:     "remote with no SSH_CONNECTION → present.host answers instead",
			cfg:      config.PresentSettings{AutoOpen: true, Host: "devbox.internal"},
			env:      map[string]string{"SSH_TTY": "/dev/pts/3"},
			wantDocs: true,
			wantHost: "devbox.internal",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := func(name string) string { return tt.env[name] }
			workspace := t.TempDir()
			rungs := presentationRungs(tt.cfg, workspace, "darwin", env)

			if rungs.Local != tt.wantLocal {
				t.Errorf("Local = %v; want %v", rungs.Local, tt.wantLocal)
			}
			if (rungs.Opener != nil) != tt.wantOpener {
				t.Errorf("Opener wired = %v; want %v", rungs.Opener != nil, tt.wantOpener)
			}
			if (rungs.Docs != nil) != tt.wantDocs {
				t.Errorf("Docs wired = %v; want %v", rungs.Docs != nil, tt.wantDocs)
			}
			if rungs.Opener != nil && rungs.Opener.CommandOverride != tt.cfg.Command {
				t.Errorf("Opener.CommandOverride = %q; want the configured %q", rungs.Opener.CommandOverride, tt.cfg.Command)
			}
			// Rung 1 resolves its own program (`open`, `xdg-open`, `cmd`) absolutely and refuses one
			// that resolves inside the workspace, so the rung is only wired with the root to measure
			// against — an unwired root would leave that fence quietly empty.
			if rungs.Opener != nil && rungs.Opener.WorkspaceRoot != workspace {
				t.Errorf("Opener.WorkspaceRoot = %q; want the workspace root %q", rungs.Opener.WorkspaceRoot, workspace)
			}
			if rungs.Docs == nil {
				return
			}
			if rungs.Docs.Host != tt.wantHost {
				t.Errorf("Docs.Host = %q; want %q", rungs.Docs.Host, tt.wantHost)
			}
			if rungs.Docs.Port != tt.wantPort {
				t.Errorf("Docs.Port = %d; want the configured %d", rungs.Docs.Port, tt.wantPort)
			}
			// The doc server re-checks every served document against the workspace fence on every
			// request, so the rung is only wired with the root to check against.
			if rungs.Docs.Root != workspace {
				t.Errorf("Docs.Root = %q; want the workspace root %q", rungs.Docs.Root, workspace)
			}
		})
	}
}

// present_document is offered exactly where a presentation can be carried out. runRoot installs
// the ladder on the Bridge, which is what makes bridge.Presenter() non-nil — and a non-nil
// Presenter is the whole registration condition of the default tool set (tools.HostTools). A
// Bridge nobody installed a presentation on — a headless embedder — supplies no Presenter, and
// the same registry build then omits the tool rather than offering the model an affordance
// nobody can honour.
func TestRunRootInstallsPresenter(t *testing.T) {
	t.Parallel()
	rec := &recordingLauncher{}
	workspace := t.TempDir()
	opts := config.Options{
		Endpoint:     "http://127.0.0.1:1111",
		Model:        "fake",
		StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
		Mode:         "ask-before",
		Workspace:    workspace,
		Present:      config.PresentSettings{AutoOpen: true},
	}

	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}
	presenter := rec.bridge.Presenter()
	if presenter == nil {
		t.Fatal("bridge.Presenter() = nil after runRoot; the interactive session installs no presentation")
	}
	if _, ok := tools.NewDefaultRegistryWithHost(workspace, tools.HostTools{Presenter: presenter}).Lookup("present_document"); !ok {
		t.Error("present_document is not registered for the interactive setup's Presenter")
	}

	headless := tui.NewBridge() // never SetPresentation'd — the headless host
	if headless.Presenter() != nil {
		t.Fatal("a Bridge with no presentation installed supplies a non-nil Presenter")
	}
	if _, ok := tools.NewDefaultRegistryWithHost(workspace, tools.HostTools{Presenter: headless.Presenter()}).Lookup("present_document"); ok {
		t.Error("present_document is registered with no Presenter; a headless host must not offer it")
	}
}

// The delegate step cap the boot phase hands the engine: a top-level file key (no per-server
// override), so what a session's Config carries is opts.DelegateMaxSteps verbatim — including the 0
// that means "unbounded", which is why this asserts a stated value rather than "non-zero". The
// Firing Driver's half of the same claim is TestFiringConfigSetsEveryUnattendedField.
func TestBootConfigCarriesTheDelegateStepCap(t *testing.T) {
	t.Parallel()
	for _, want := range []int{12, 0} {
		t.Run(strconv.Itoa(want), func(t *testing.T) {
			t.Parallel()
			opts := config.Options{
				Mode:             "ask-before",
				Workspace:        t.TempDir(),
				ConfigDir:        t.TempDir(),
				DelegateMaxSteps: want,
			}
			roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			w := newRootWiring(opts, apogee.ModeAskBefore, roots)
			t.Cleanup(w.close)
			if err := w.resolveConfig(); err != nil {
				t.Fatalf("resolveConfig: %v", err)
			}
			if w.cfg.Delegation.MaxSteps != want {
				t.Errorf("Config.Delegation.MaxSteps = %d; want the threaded %d", w.cfg.Delegation.MaxSteps, want)
			}
		})
	}
}

// The `delegate-fanout-rounds:` key reaches the engine the way the step cap does: the boot phase
// folds opts.DelegateFanOutRounds into Config.Delegation.FanOutRounds verbatim, an explicit 0 (no
// ceiling) included, so the ceiling a reply's fan-out is held to is the file's number and nothing
// re-derives it.
func TestBootConfigCarriesTheDelegateFanOutRounds(t *testing.T) {
	t.Parallel()
	for _, want := range []int{3, 0} {
		t.Run(strconv.Itoa(want), func(t *testing.T) {
			t.Parallel()
			opts := config.Options{
				Mode:                 "ask-before",
				Workspace:            t.TempDir(),
				ConfigDir:            t.TempDir(),
				DelegateFanOutRounds: want,
			}
			roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			w := newRootWiring(opts, apogee.ModeAskBefore, roots)
			t.Cleanup(w.close)
			if err := w.resolveConfig(); err != nil {
				t.Fatalf("resolveConfig: %v", err)
			}
			if w.cfg.Delegation.FanOutRounds != want {
				t.Errorf("Config.Delegation.FanOutRounds = %d; want the threaded %d", w.cfg.Delegation.FanOutRounds, want)
			}
		})
	}
}

// The `stream-idle-timeout:` key reaches the engine the way the delegation bounds do: the boot phase
// folds opts.StreamIdleTimeout into Config.StreamIdleTimeout verbatim — the loader's 10m when the
// key is absent, and an explicit 0 (disabled) included — so the silence bound every dial carries is
// the file's number and nothing re-derives it. The default is asserted through the loader rather
// than a bare Options because a zero Config field DISABLES the cut: what proves a session carries
// the ten minutes is the key's absence resolving to them before the fold, not the fold alone.
func TestBootConfigCarriesTheStreamIdleTimeout(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		file string
		want time.Duration
	}{
		{name: "absent", file: "", want: 10 * time.Minute},
		{name: "zero", file: "stream-idle-timeout: 0\n", want: 0},
		{name: "stated", file: "stream-idle-timeout: 30s\n", want: 30 * time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			// One server, because the load refuses a file that names none; the key under test
			// rides beside it.
			file := "server: box\nservers:\n  - name: box\n    endpoint: http://127.0.0.1:1111\n" + tt.file
			if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(file), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			opts := config.Options{Mode: "ask-before", Workspace: t.TempDir(), ConfigDir: home}
			if err := config.ApplyConfig(&opts, func(string) bool { return false },
				func(string) string { return "" }, os.ReadFile, func(string) {}); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.StreamIdleTimeout != tt.want {
				t.Fatalf("opts.StreamIdleTimeout = %v after the load; want %v", opts.StreamIdleTimeout, tt.want)
			}
			roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			w := newRootWiring(opts, apogee.ModeAskBefore, roots)
			t.Cleanup(w.close)
			if err := w.resolveConfig(); err != nil {
				t.Fatalf("resolveConfig: %v", err)
			}
			if w.cfg.StreamIdleTimeout != tt.want {
				t.Errorf("Config.StreamIdleTimeout = %v; want the threaded %v", w.cfg.StreamIdleTimeout, tt.want)
			}
		})
	}
}

// The `re-stream-budget:` key reaches the engine as a POINTER whose value is the file's number: the
// boot phase folds the loader's reading of opts.RestreamBudget into Config.RestreamBudget — the 3
// the loader lands when the key is absent, and an explicit 0 (never re-stream) included — so the
// engine never falls back to its own nil default under the host, and a `re-stream-budget: 0` reads
// as 0 rather than "unset". Asserted through the loader, as the idle timeout is, because the fold
// alone cannot show that an absent key lands the number rather than a nil.
func TestBootConfigCarriesTheRestreamBudget(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		file string
		want int
	}{
		{name: "absent", file: "", want: 3},
		{name: "zero", file: "re-stream-budget: 0\n", want: 0},
		{name: "stated", file: "re-stream-budget: 1\n", want: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			// One server, because the load refuses a file that names none; the key under test
			// rides beside it.
			file := "server: box\nservers:\n  - name: box\n    endpoint: http://127.0.0.1:1111\n" + tt.file
			if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(file), 0o600); err != nil {
				t.Fatalf("write config: %v", err)
			}
			opts := config.Options{Mode: "ask-before", Workspace: t.TempDir(), ConfigDir: home}
			if err := config.ApplyConfig(&opts, func(string) bool { return false },
				func(string) string { return "" }, os.ReadFile, func(string) {}); err != nil {
				t.Fatalf("ApplyConfig: %v", err)
			}
			if opts.RestreamBudget != tt.want {
				t.Fatalf("opts.RestreamBudget = %d after the load; want %d", opts.RestreamBudget, tt.want)
			}
			roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			w := newRootWiring(opts, apogee.ModeAskBefore, roots)
			t.Cleanup(w.close)
			if err := w.resolveConfig(); err != nil {
				t.Fatalf("resolveConfig: %v", err)
			}
			if w.cfg.RestreamBudget == nil {
				t.Fatalf("Config.RestreamBudget = nil; want a pointer to the threaded %d", tt.want)
			}
			if *w.cfg.RestreamBudget != tt.want {
				t.Errorf("*Config.RestreamBudget = %d; want the threaded %d", *w.cfg.RestreamBudget, tt.want)
			}
		})
	}
}

// The `prune-tool-results:` key reaches the engine seam it gates: the boot phase folds
// opts.PruneToolResults into ContextConfig.PruneToolResults verbatim, so a file that opts out
// (`prune-tool-results: false`) leaves an Agent that never prunes. It is threaded rather than
// re-resolved — Pruning is structural, so nothing but this key can turn it off. The Firing
// Driver's half of the same claim is TestFiringConfigSetsEveryUnattendedField.
func TestBootConfigCarriesThePruneToolResultsToggle(t *testing.T) {
	t.Parallel()
	for _, want := range []bool{true, false} {
		t.Run(strconv.FormatBool(want), func(t *testing.T) {
			t.Parallel()
			opts := config.Options{
				Mode:             "ask-before",
				Workspace:        t.TempDir(),
				ConfigDir:        t.TempDir(),
				PruneToolResults: want,
			}
			roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			w := newRootWiring(opts, apogee.ModeAskBefore, roots)
			t.Cleanup(w.close)
			if err := w.resolveConfig(); err != nil {
				t.Fatalf("resolveConfig: %v", err)
			}
			if w.cfg.Context.PruneToolResults != want {
				t.Errorf("Config.Context.PruneToolResults = %v; want the threaded %v",
					w.cfg.Context.PruneToolResults, want)
			}
		})
	}
}

// The seven Floor-guard keys reach the engine the same way, negated once on the trip (ADR 0071):
// they are positive in the file and Disable… at the engine, so a key left at its `true` default has
// to arrive as a FALSE gate. The case that proves the negation is not a blanket one is a single key
// switched off while the other six stand.
func TestBootConfigCarriesTheFloorGuardKeys(t *testing.T) {
	t.Parallel()
	opts := config.Options{
		Mode:      "ask-before",
		Workspace: t.TempDir(),
		ConfigDir: t.TempDir(),
		// What a config with `tool-result-cap: false` and nothing else said resolves to.
		ToolUseEnforcer:       true,
		EmptyResponseRecovery: true,
		ToolCallRepair:        true,
		ToolCallSalvage:       true,
		ToolLoopBreaker:       true,
		ToolResultCap:         false,
		ReadCache:             true,
	}
	roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	w := newRootWiring(opts, apogee.ModeAskBefore, roots)
	t.Cleanup(w.close)
	if err := w.resolveConfig(); err != nil {
		t.Fatalf("resolveConfig: %v", err)
	}
	want := apogee.FloorConfig{DisableToolResultCap: true}
	if w.cfg.Floor != want {
		t.Errorf("Config.Floor = %+v; want %+v — one key off, the other six guards standing",
			w.cfg.Floor, want)
	}
}

// The `context-fill-notice` key rides the same trip WITHOUT the negation (ADR 0077): it is not a
// Floor guard, so the engine reads it positively, and a session that switched it on must arrive
// with Config.ContextFillNotice true — while one that said nothing arrives with it off, which is
// the default the notice ships with.
func TestBootConfigCarriesTheContextFillNotice(t *testing.T) {
	t.Parallel()
	for _, want := range []bool{false, true} {
		t.Run(fmt.Sprintf("context-fill-notice=%v", want), func(t *testing.T) {
			t.Parallel()
			opts := config.Options{
				Mode:              "ask-before",
				Workspace:         t.TempDir(),
				ConfigDir:         t.TempDir(),
				ContextFillNotice: want,
			}
			roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			w := newRootWiring(opts, apogee.ModeAskBefore, roots)
			t.Cleanup(w.close)
			if err := w.resolveConfig(); err != nil {
				t.Fatalf("resolveConfig: %v", err)
			}
			if w.cfg.ContextFillNotice != want {
				t.Errorf("Config.ContextFillNotice = %v; want the threaded %v",
					w.cfg.ContextFillNotice, want)
			}
		})
	}
}

// The three ship-off keys ride the same trip as the notice, positively: a session that switched
// one on arrives with its Config field true, one that said nothing with it off.
func TestBootConfigCarriesTheShipOffKeys(t *testing.T) {
	t.Parallel()
	for _, k := range shipOffSettingKeys {
		for _, want := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s=%v", k.key, want), func(t *testing.T) {
				t.Parallel()
				opts := config.Options{
					Mode:      "ask-before",
					Workspace: t.TempDir(),
					ConfigDir: t.TempDir(),
				}
				k.setOpt(&opts, want)
				roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
				if err != nil {
					t.Fatalf("resolveRoots: %v", err)
				}
				w := newRootWiring(opts, apogee.ModeAskBefore, roots)
				t.Cleanup(w.close)
				if err := w.resolveConfig(); err != nil {
					t.Fatalf("resolveConfig: %v", err)
				}
				if got := k.getCfg(w.cfg); got != want {
					t.Errorf("Config %s = %v; want the threaded %v", k.key, got, want)
				}
			})
		}
	}
}

// And the whole trip, as the TUI Driver walks it: a home whose file says `context-fill-notice: true`
// resolves a Config with the switch on, the composition root seeds the engine holder's generation
// from that Config and binds the startup server (wireSession), and that bind seeds the generation
// into the Agent it constructs — so what the session actually runs has the notice ON. The claim is
// made on the bound Agent rather than on the Config because the seed is the step that could lose
// it: a seed threaded without the member would overwrite the construct-time switch with false and
// the manual's key would do nothing.
func TestWireSessionBindsTheContextFillNoticeOntoTheAgent(t *testing.T) {
	t.Parallel()
	for _, want := range []bool{false, true} {
		t.Run(fmt.Sprintf("context-fill-notice=%v", want), func(t *testing.T) {
			t.Parallel()
			w := urlGuardWiring(t, config.Options{ContextFillNotice: want})
			if err := w.wireSession(context.Background()); err != nil {
				t.Fatalf("wireSession: %v", err)
			}
			agent := w.engine.bound()
			if agent == nil {
				t.Fatal("wireSession left the engine unbound; the startup server was not bound")
			}
			if got := agent.Generation().ContextFillNotice; got != want {
				t.Errorf("the bound Agent's Generation().ContextFillNotice = %v; want the file's %v", got, want)
			}
			// And the settings host projects the same switch, so a Firing raised from this session
			// and the `/settings` row both report what the session is running.
			if got := w.live.options().ContextFillNotice; got != want {
				t.Errorf("live options().ContextFillNotice = %v; want the file's %v", got, want)
			}
		})
	}
}

// Where a SYNC-lane reaction's trouble is said out loud in a session: the boot phase installs the
// Bridge's own NotifyHook as Config.Report — the SAME seam its Reaction Runner reports the observe
// lane through — so a gate or advise command that failed reaches the transcript's ephemeral note
// exactly as an observe reaction's failure does. The claim is made on the message the bound program
// receives rather than on the field alone: a Report that is non-nil but narrates somewhere else
// would leave the human as uninformed as a nil one. The Firing Driver's half of the same claim is
// TestFiringConfigWiresTheSyncLanesReporter.
func TestBootConfigWiresTheSyncLanesReporter(t *testing.T) {
	t.Parallel()
	opts := config.Options{
		Mode:      "ask-before",
		Workspace: t.TempDir(),
		ConfigDir: t.TempDir(),
	}
	roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	w := newRootWiring(opts, apogee.ModeAskBefore, roots)
	t.Cleanup(w.close)
	if err := w.resolveConfig(); err != nil {
		t.Fatalf("resolveConfig: %v", err)
	}
	if w.cfg.Report == nil {
		t.Fatal("Config.Report is nil; a gate that could not be spawned would fail silently in a " +
			"session that has a screen to say so on")
	}

	// The program the Bridge late-binds, buffered so the two sends below need no Update loop.
	sender := loopSender{msgs: make(chan tea.Msg, 2)}
	w.bridge.Bind(sender)
	const line = `reaction "warden" (pre-tool-exec): gate: timed out`
	w.cfg.Report(line)
	w.bridge.NotifyHook(line)

	var got [2]tea.Msg
	for i := range got {
		select {
		case got[i] = <-sender.msgs:
		case <-time.After(testtime.Budget(3 * time.Second)):
			t.Fatalf("message %d never reached the program", i+1)
		}
	}
	if !reflect.DeepEqual(got[0], got[1]) {
		t.Errorf("Config.Report put %#v on the program; want what Bridge.NotifyHook puts there, %#v",
			got[0], got[1])
	}
}

// The global rungs ride Config rather than the assembly alone so every Driver prunes and lifts the
// same roster from the same value (ADR 0057) — one row per Config assembly in the composition root:
// the session's boot phase, `apogee headless`, and a daemon Firing, each fed the same two lists and
// asked for the Config it hands the engine. Not parallel: the headless and Firing rows go through
// harnesses that replace package-level seams.
func TestEveryDriverHandsTheRosterRungsToTheConfig(t *testing.T) {
	disabled, enabled := []string{"view_diff"}, []string{"grep"}
	const rosterYAML = "tools:\n  disabled: [view_diff]\n  enabled: [grep]\n"
	tests := []struct {
		name     string
		assemble func(t *testing.T) apogee.Config
	}{
		{
			name: "the session's boot phase",
			assemble: func(t *testing.T) apogee.Config {
				opts := config.Options{
					Mode:          "ask-before",
					Workspace:     t.TempDir(),
					ConfigDir:     t.TempDir(),
					ToolsDisabled: disabled,
					ToolsEnabled:  enabled,
				}
				roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
				if err != nil {
					t.Fatalf("resolveRoots: %v", err)
				}
				w := newRootWiring(opts, apogee.ModeAskBefore, roots)
				t.Cleanup(w.close)
				if err := w.resolveConfig(); err != nil {
					t.Fatalf("resolveConfig: %v", err)
				}
				return w.cfg
			},
		},
		{
			name: "apogee headless",
			assemble: func(t *testing.T) apogee.Config {
				stub := &stubRunner{}
				srv := headlessBeatServer(t)
				if _, _, err := headlessRunOn(t, stub, srv, fenceableHost, testConfigHomeOn(t, srv, rosterYAML), "explain this repo"); err != nil {
					t.Fatalf("headless: %v", err)
				}
				if !stub.called {
					t.Fatal("the runner did not run")
				}
				return stub.spec.Config
			},
		},
		{
			name: "a daemon Firing",
			assemble: func(t *testing.T) apogee.Config {
				harness := newDaemonFireHarness(t, config.Options{
					HostAlias:     "startup",
					Endpoint:      "http://startup.invalid",
					Servers:       []config.ServerEntry{{Name: "startup", Endpoint: "http://startup.invalid"}},
					ToolsDisabled: disabled,
					ToolsEnabled:  enabled,
				})
				return harness.fire(t, entryFor(t, "audit", daemon.Action{})).Config
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := tt.assemble(t)

			if !slices.Equal(cfg.DisabledTools, disabled) {
				t.Errorf("Config.DisabledTools = %q, want %q", cfg.DisabledTools, disabled)
			}
			if !slices.Equal(cfg.EnabledTools, enabled) {
				t.Errorf("Config.EnabledTools = %q, want %q — the global lift never reached this Driver", cfg.EnabledTools, enabled)
			}
		})
	}
}

// stubPresenter shows nothing: the wiring under test consults only whether the delegate is
// non-nil (the registration condition), never what it does with a document.
type stubPresenter struct{}

func (stubPresenter) Present(context.Context, apogee.PresentRequest) (apogee.PresentOutcome, error) {
	return apogee.PresentOutcome{}, nil
}

// IsExecutionCapable: the wiring under test never asks what this stub's ladder can run.
func (stubPresenter) IsExecutionCapable() bool { return false }

func TestParseMode(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		in      string
		want    apogee.Mode
		wantErr bool
	}{
		{name: "plan", in: "plan", want: apogee.ModePlan},
		{name: "ask-before", in: "ask-before", want: apogee.ModeAskBefore},
		{name: "allow-edits", in: "allow-edits", want: apogee.ModeAllowEdits},
		{name: "auto parses (availability checked later)", in: "auto", want: apogee.ModeAuto},
		{name: "unknown", in: "bogus", wantErr: true},
		{name: "empty", in: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := domain.ParseMode(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("domain.ParseMode(%q) = %q, nil; want error", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("domain.ParseMode(%q) unexpected error: %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("domain.ParseMode(%q) = %q; want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestResolveRootsOverride(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	workspace := t.TempDir()

	roots, err := resolveRoots(home, workspace)
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}

	if roots.config != home {
		t.Errorf("config = %q; want %q", roots.config, home)
	}
	if want := filepath.Join(home, "sessions"); roots.sessions != want {
		t.Errorf("sessions = %q; want %q", roots.sessions, want)
	}
	if want := filepath.Join(home, "prompts"); roots.prompts != want {
		t.Errorf("prompts = %q; want %q", roots.prompts, want)
	}
	if roots.workspace != workspace {
		t.Errorf("workspace = %q; want %q", roots.workspace, workspace)
	}
}

// The recall store the root wires binds THIS run's workspace and creates the prompts directory on
// the first recorded prompt — resolveRoots names the path, the store makes it, so a
// session that sends nothing leaves no trace under the apogee home.
func TestRecallHostBindsWorkspace(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	workspace := t.TempDir()

	roots, err := resolveRoots(home, workspace)
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}

	host := recall.New(roots.prompts, roots.workspace)
	if _, err := os.Stat(roots.prompts); !os.IsNotExist(err) {
		t.Errorf("constructing the recall store created %q; the directory is the store's to make lazily", roots.prompts)
	}

	loaded, err := host.LoadPrompts()
	if err != nil {
		t.Fatalf("LoadPrompts on a fresh home: %v", err)
	}
	if len(loaded) != 0 {
		t.Errorf("a fresh workspace recalled %v; want nothing", loaded)
	}

	if err := host.AppendPrompt("first prompt"); err != nil {
		t.Fatalf("AppendPrompt: %v", err)
	}
	if _, err := os.Stat(roots.prompts); err != nil {
		t.Fatalf("the prompts dir was not created by the first append: %v", err)
	}

	// A second store over the SAME roots reads the same file back — the proof the workspace binding
	// is what keys it, not the store instance.
	again, err := recall.New(roots.prompts, roots.workspace).LoadPrompts()
	if err != nil {
		t.Fatalf("LoadPrompts after an append: %v", err)
	}
	if len(again) != 1 || again[0] != "first prompt" {
		t.Errorf("recalled %v; want [first prompt]", again)
	}

	// Another workspace under the same home recalls nothing: recall is per-workspace.
	other, err := recall.New(roots.prompts, t.TempDir()).LoadPrompts()
	if err != nil {
		t.Fatalf("LoadPrompts for another workspace: %v", err)
	}
	if len(other) != 0 {
		t.Errorf("another workspace recalled %v; want nothing", other)
	}
}

func TestResolveRootsDefaults(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()

	roots, err := resolveRoots("", workspace)
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}

	// The default home is ~/.apogee; assert the leaf rather than the (machine-specific) home.
	if base := filepath.Base(roots.config); base != ".apogee" {
		t.Errorf("default config leaf = %q; want %q", base, ".apogee")
	}
	if !filepath.IsAbs(roots.config) {
		t.Errorf("config = %q; want an absolute path", roots.config)
	}
}

// A session's Project root is the config source's answer, never a walk of the Driver's own: the
// root a resolution recorded on the options is the root the roots carry, even where the workspace's
// own walk would name another folder; options no resolution filled take the root walked from their
// workspace; and a workspace that does not exist takes no root at all, as config answers it.
func TestSessionRootsTakeTheRootTheResolutionRecorded(t *testing.T) {
	t.Parallel()
	home, workspace, pinned := t.TempDir(), t.TempDir(), t.TempDir()

	recorded := config.Options{ConfigDir: home, Workspace: workspace, Files: config.FilesAt(home, workspace, pinned)}
	roots, files, err := sessionRoots(recorded)
	if err != nil {
		t.Fatalf("sessionRoots(recorded): %v", err)
	}
	if roots.project != pinned {
		t.Errorf("the recorded source's roots name the Project root %q, want the recorded %q", roots.project, pinned)
	}
	if files != recorded.Files {
		t.Errorf("sessionRoots answered the source %+v, want the recorded %+v", files, recorded.Files)
	}

	roots, files, err = sessionRoots(config.Options{ConfigDir: home, Workspace: workspace})
	if err != nil {
		t.Fatalf("sessionRoots(unresolved): %v", err)
	}
	if roots.project != workspace || files.ProjectRoot() != workspace {
		t.Errorf("unresolved options took the Project root %q (source %q), want the workspace %q walked to",
			roots.project, files.ProjectRoot(), workspace)
	}

	missing := filepath.Join(workspace, "not-there-yet")
	roots, _, err = sessionRoots(config.Options{ConfigDir: home, Workspace: missing})
	if err != nil {
		t.Fatalf("sessionRoots(missing workspace): %v", err)
	}
	if roots.project != "" {
		t.Errorf("a workspace that does not exist took the Project root %q, want none", roots.project)
	}
	if roots.workspace != missing {
		t.Errorf("workspace = %q, want %q", roots.workspace, missing)
	}
}

func TestBuildAgentNew(t *testing.T) {
	t.Parallel()
	agent, err := buildAgent(validCfg(t), nil)
	if err != nil {
		t.Fatalf("buildAgent: %v", err)
	}
	if agent == nil {
		t.Fatal("buildAgent returned a nil Agent")
	}
	t.Cleanup(func() { _ = agent.Close() })
}
