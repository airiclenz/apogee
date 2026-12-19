package main

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/profiles"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/testtime"
	// Aliased because the tests below hold a skills.Provider in a variable called `provider`,
	// which shadows the package name inside those functions.
	apiprovider "github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/run"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/skills"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// firingRoots is one throwaway set of state roots, each a real directory so the scratch dir the
// composer creates under them can be stat'd.
// firingRoots builds the state roots a Firing composes against. Every dir is symlink-RESOLVED:
// the skill provider mounts its anchors by their real paths (internal/skills readRoots), so a
// test that named them through a symlink would compare the provider's resolved answer against
// its own unresolved spelling. On Linux the two coincide; on macOS t.TempDir() sits under /var,
// a symlink to /private/var, and they do not.
func firingRoots(t *testing.T) stateRoots {
	t.Helper()

	home := readFenceRealDir(t)
	return stateRoots{
		config:    home,
		sessions:  filepath.Join(home, "sessions"),
		probe:     filepath.Join(home, "probe"),
		prompts:   filepath.Join(home, "prompts"),
		schemes:   filepath.Join(home, "schemes"),
		scratch:   readFenceRealDir(t),
		workspace: readFenceRealDir(t),
	}
}

// firingBeat is a dictated observation of a Firing's OWN server: a reachable box serving one model
// and advertising nothing else. It exists because one beat per Firing is unconditional — the round
// trip is the liveness gate, not an optimisable probe — so a composition test about anything else
// would otherwise dial `box.example` for real and wait out the discovery timeout. It names the model
// it serves because an unpinned Firing binds that model, and one that answered naming none is
// refused before anything is composed.
func firingBeat(context.Context, upstreamBinding) heartbeat.Beat {
	return heartbeat.Beat{State: heartbeat.Up, ActiveModel: "beat-model"}
}

// Every field an unattended run's Config carries, asserted in one place — which is the whole point
// of the composer existing. Most of these were previously spelled out once per Driver and asserted
// by no Driver's tests at all: the roster rungs, the host allow/deny lists, the scrubbed variable
// names, the Inspector switch and the context files could each have gone missing from one of the
// three copies and nothing would have said so.
func TestFiringConfigSetsEveryUnattendedField(t *testing.T) {
	t.Parallel()

	roots := firingRoots(t)
	opts := config.Options{
		// Bypass doubles as the Mechanisms floor.
		Bypass:             true,
		ConfineToWorkspace: false, // projects to Unconfined: true, off its zero
		WebSearchEndpoint:  "https://search.example/v1",
		ToolsDisabled:      []string{"run_terminal_cmd"},
		ToolsEnabled:       []string{"web_search"},
		URLAllowHosts:      []string{"allowed.example"},
		URLDenyHosts:       []string{"denied.example"},
		UI:                 domain.UIPrefs{Inspector: true},
		UndoSnapshots:      true,
		ContextFiles:       []string{"AGENTS.md"},
		AutoCompact:        true,
		PruneToolResults:   true,
		DelegateMaxSteps:   12,
		ContextWindow:      16384,
		ResponseReserve:    0.2,
		Servers: []config.ServerEntry{
			{Name: "box", Endpoint: "http://box.example/v1", APIKeyEnv: "BOX_KEY"},
		},
	}
	entry := config.ServerEntry{
		Name:            "box",
		Endpoint:        "http://box.example/v1",
		Description:     "the workhorse in the closet",
		Model:           "entry-model",
		ParallelAgents:  3,
		MaxOutputTokens: 4096,
		ContextWindow:   65536,
		ResponseReserve: 0.35,
		EffortDialect:   "reasoning",
	}
	provider := skills.NewProvider(skills.Sources{Home: roots.config, Workspace: roots.workspace})
	beats := &stubBeat{beat: heartbeat.Beat{
		State:         heartbeat.Up,
		TotalSlots:    9,
		EffortSupport: domain.EffortSupport{Dialect: domain.EffortDialectOpenAI},
	}}
	cfg, _, _, err := firingConfig(context.Background(), firingInputs{
		opts:     opts,
		entry:    entry,
		apiKey:   "sk-handed-over",
		roots:    roots,
		confiner: fenceableHost,
		model:    "overlay-model",
		mode:     domain.ModeAuto,
		skills:   provider,
		beat:     beats.discover,
		recordID: "2026-08-24T09-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	// The server half: the entry decides the endpoint and the key, and a Driver's model overlay
	// outranks the entry's own `model:` (ADR 0055 decision 2).
	if cfg.Endpoint != entry.Endpoint {
		t.Errorf("Config.Endpoint = %q; want the bound entry's %q", cfg.Endpoint, entry.Endpoint)
	}
	if cfg.Model != "overlay-model" {
		t.Errorf("Config.Model = %q; want the overlay %q the Driver named", cfg.Model, "overlay-model")
	}
	if cfg.APIKey != "sk-handed-over" {
		t.Errorf("Config.APIKey = %q; want the key the Driver had already resolved", cfg.APIKey)
	}
	if cfg.Mode != domain.ModeAuto {
		t.Errorf("Config.Mode = %v; want the mode the Firing runs in", cfg.Mode)
	}
	// The same entry in the human's own words, which is what the orientation block names the SESSION
	// seat by when the model is offered a seat to choose (ADR 0069).
	if cfg.ServerName != entry.Name || cfg.ServerDescription != entry.Description {
		t.Errorf("Config server identity = (%q, %q); want the bound entry's own (%q, %q) — without them "+
			"the orientation block can only call this box \"this server\"",
			cfg.ServerName, cfg.ServerDescription, entry.Name, entry.Description)
	}

	// The roots half, plus the scratch dir the record id names — a run whose model has no writable
	// scratch inside the box writes its working files wherever else it can reach.
	if cfg.ConfigDir != roots.config || cfg.WorkspaceDir != roots.workspace {
		t.Errorf("the state roots did not reach the Config: %q / %q", cfg.ConfigDir, cfg.WorkspaceDir)
	}
	wantScratch := filepath.Join(roots.scratch, "2026-08-24T09-00-00-firing")
	if cfg.ScratchDir != wantScratch {
		t.Errorf("Config.ScratchDir = %q; want %q — the dir the record is named after", cfg.ScratchDir, wantScratch)
	}
	if _, err := os.Stat(wantScratch); err != nil {
		t.Errorf("the scratch dir was not created: %v", err)
	}
	// All three read mounts, set at two different times on the one ReadMounts value — the
	// projection fills Roots and Virtual, the composer adds Scratch after it — so a whole-value
	// assign at either site would leave the other's mounts nil here.
	if cfg.ReadMounts.Roots == nil || cfg.ReadMounts.Virtual == nil {
		t.Errorf("Config.ReadMounts lost the projection's mounts (Roots nil: %v, Virtual nil: %v)",
			cfg.ReadMounts.Roots == nil, cfg.ReadMounts.Virtual == nil)
	}
	if cfg.ReadMounts.Scratch == nil || cfg.ReadMounts.Scratch() != wantScratch {
		t.Errorf("Config.ReadMounts.Scratch does not answer %q — the model could not read back what it "+
			"wrote to the scratch dir it was told is writable", wantScratch)
	}

	// The file-only keys, every one of which must reach an unattended run exactly as it reaches an
	// interactive session: one configuration, whichever Driver reads it (ADR 0031).
	if cfg.Confiner != apogee.Confiner(fenceableHost) {
		t.Error("Config.Confiner is not the backend the Driver handed over; the run would be fenced by something else")
	}
	if !cfg.Unconfined {
		t.Error("Config.Unconfined = false; the posture the host configured did not reach the run")
	}
	if !cfg.Bypass {
		t.Error("Config.Bypass = false; the Mechanisms floor did not reach the run")
	}
	if cfg.WebSearchEndpoint != opts.WebSearchEndpoint {
		t.Errorf("Config.WebSearchEndpoint = %q; want %q", cfg.WebSearchEndpoint, opts.WebSearchEndpoint)
	}
	if !slices.Equal(cfg.DisabledTools, opts.ToolsDisabled) || !slices.Equal(cfg.EnabledTools, opts.ToolsEnabled) {
		t.Errorf("the tool roster rungs did not reach the run: disabled %v, enabled %v", cfg.DisabledTools, cfg.EnabledTools)
	}
	if !slices.Equal(cfg.URLAllowHosts, opts.URLAllowHosts) || !slices.Equal(cfg.URLDenyHosts, opts.URLDenyHosts) {
		t.Errorf("the url-safety host layer did not reach the run: allow %v, deny %v", cfg.URLAllowHosts, cfg.URLDenyHosts)
	}
	if !cfg.Inspector {
		t.Error("Config.Inspector = false; the wire capture the host armed did not reach the run")
	}
	if !cfg.UndoSnapshots {
		t.Error("Config.UndoSnapshots = false; the run would open no undo store and `apogee undo` would have nothing to reverse")
	}
	if !slices.Equal(cfg.ContextFiles, opts.ContextFiles) {
		t.Errorf("Config.ContextFiles = %v; want %v", cfg.ContextFiles, opts.ContextFiles)
	}
	if want := config.APIKeyEnvNames(opts); !slices.Equal(cfg.SecretEnvVars, want) {
		t.Errorf("Config.SecretEnvVars = %v; want %v — the variables a subprocess must not inherit", cfg.SecretEnvVars, want)
	}

	// The skills contract, both halves off the SAME provider: the prompt resolution and the read
	// roots the model may then reach into.
	if cfg.Skills != provider {
		t.Error("Config.Skills is not the provider the Driver shared; a live catalog would stop following")
	}
	if cfg.ReadMounts.Roots == nil {
		t.Fatal("Config.ReadMounts.Roots is nil; the model could not read the files of a skill it was given")
	}
	assertReadRootsCompose(t, cfg.ReadMounts.Roots, provider.ReadRoots())
	// The three bounds the BOUND entry carries outrank the top-level keys, and a pin answers the
	// fan-out width without spending a round trip on a question already settled.
	if cfg.Context.MaxContextTokens != int(entry.ContextWindow) {
		t.Errorf("Context.MaxContextTokens = %d; want the entry's pin %d", cfg.Context.MaxContextTokens, entry.ContextWindow)
	}
	if cfg.Context.MaxOutputTokens != int(entry.MaxOutputTokens) {
		t.Errorf("Context.MaxOutputTokens = %d; want the entry's pin %d", cfg.Context.MaxOutputTokens, entry.MaxOutputTokens)
	}
	if cfg.Context.ResponseReserveFraction != entry.ResponseReserve {
		t.Errorf("Context.ResponseReserveFraction = %v; want the entry's share %v — the spec and the Config "+
			"must not state two splits of one window", cfg.Context.ResponseReserveFraction, entry.ResponseReserve)
	}
	if !cfg.Context.CompactionEnabled {
		t.Error("Context.CompactionEnabled = false; the host's auto-compact setting did not reach the run")
	}
	if !cfg.Context.PruneToolResults {
		t.Error("Context.PruneToolResults = false; the host's prune-tool-results setting did not reach the run")
	}
	// The delegate step cap is top-level rather than per-entry, so an unattended run takes the
	// host's own key: a Firing is exactly the run where an unbounded delegation is nobody's to stop.
	if cfg.Delegation.MaxSteps != opts.DelegateMaxSteps {
		t.Errorf("Delegation.MaxSteps = %d; want the host's delegate-max-steps %d",
			cfg.Delegation.MaxSteps, opts.DelegateMaxSteps)
	}
	if cfg.ParallelAgents != int(entry.ParallelAgents) {
		t.Errorf("Config.ParallelAgents = %d; want the entry's pin %d", cfg.ParallelAgents, entry.ParallelAgents)
	}
	if beats.calls != 1 {
		t.Errorf("the composer took %d beats; want exactly one. The observation is unconditional — the "+
			"round trip is the liveness gate an unattended Driver refuses a Firing on, so the pins "+
			"decide the VALUES rather than whether the server is looked at — and it is ONE, because "+
			"two probes of one server at one moment can report a state it was never in", beats.calls)
	}

	// And the effort wire shape, which reaches the run the same way the bounds do: a Driver that
	// never rebinds would otherwise send the zero dialect — the historical chat_template_kwargs
	// shape — whatever the bound server actually reads (2026-08-25 audit C-03, ADR 0031 parity).
	// The entry FORCES one here, so it is the answer whatever the beat above saw.
	if cfg.EffortDialect != domain.EffortDialectReasoning {
		t.Errorf("Config.EffortDialect = %q; want the entry's forced %q — the beat observed %q and a "+
			"forced dialect outranks it", cfg.EffortDialect, domain.EffortDialectReasoning,
			apiprovider.EffortDialectOpenAI)
	}
}

// A Firing runs the FLOOR the session it was raised from runs (ADR 0071). The seven keys are
// positive in the session's Options and Disable… at the engine, and floorFromOptions is the one seam
// that negates them — so a run nobody watches must arrive with exactly the guard the human took away
// and the six they did not.
func TestFiringConfigCarriesTheFloorGuardKeys(t *testing.T) {
	t.Parallel()

	roots := firingRoots(t)
	opts := config.Options{
		// Bypass says the second half of the claim: it takes the lab rows away and leaves every
		// Floor guard exactly where the seven keys put it.
		Bypass: true,
		Servers: []config.ServerEntry{
			{Name: "box", Endpoint: "http://box.example/v1"},
		},
		// What a session running `tool-result-cap: false` and nothing else projects.
		ToolUseEnforcer:       true,
		EmptyResponseRecovery: true,
		ToolCallRepair:        true,
		ToolCallSalvage:       true,
		ToolLoopBreaker:       true,
		ToolResultCap:         false,
		ReadCache:             true,
	}
	provider := skills.NewProvider(skills.Sources{Home: roots.config, Workspace: roots.workspace})

	cfg, _, _, err := firingConfig(context.Background(), firingInputs{
		opts:     opts,
		entry:    config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1"},
		roots:    roots,
		confiner: fenceableHost,
		mode:     domain.ModeAuto,
		skills:   provider,
		beat:     firingBeat,
		recordID: "2026-09-03T09-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}
	want := apogee.FloorConfig{DisableToolResultCap: true}
	if cfg.Floor != want {
		t.Errorf("Config.Floor = %+v; want %+v — the one guard the session gave up, and no other",
			cfg.Floor, want)
	}
}

// A Firing bound to an entry dials it with that entry's own `stream-idle-timeout:` over the top-level
// key the run carries, as the session's bind does: an unattended run on a slow-prefill server is not
// cut under the root's window, and one on an entry stating none keeps the root.
func TestFiringConfigResolvesTheEntrysStreamIdleWindow(t *testing.T) {
	t.Parallel()
	const root = 45 * time.Second

	for _, tt := range []struct {
		window string
		want   time.Duration
	}{{window: "30m", want: 30 * time.Minute}, {window: "", want: root}} {
		t.Run(fmt.Sprintf("entry=%q", tt.window), func(t *testing.T) {
			t.Parallel()
			roots := firingRoots(t)
			entry := config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1", StreamIdleTimeout: tt.window}
			opts := config.Options{Servers: []config.ServerEntry{entry}, StreamIdleTimeout: root}
			provider := skills.NewProvider(skills.Sources{Home: roots.config, Workspace: roots.workspace})

			cfg, _, _, err := firingConfig(context.Background(), firingInputs{
				opts:     opts,
				entry:    entry,
				roots:    roots,
				confiner: fenceableHost,
				mode:     domain.ModeAuto,
				skills:   provider,
				beat:     firingBeat,
				recordID: "2026-10-19T09-00-00-firing",
			})

			if err != nil {
				t.Fatalf("firingConfig: %v", err)
			}
			if cfg.StreamIdleTimeout != tt.want {
				t.Errorf("Config.StreamIdleTimeout = %v; want %v", cfg.StreamIdleTimeout, tt.want)
			}
		})
	}
}

// A Firing runs the `context-fill-notice` switch the session it was raised from runs (ADR 0077),
// carried as is — the key is not a Floor guard, so nothing negates it on the trip. A Firing is
// composed out of the session's LIVE options, so a session that switched the notice on raises runs
// whose model is told how full its context is, and one that said nothing raises runs without it.
func TestFiringConfigCarriesTheContextFillNotice(t *testing.T) {
	t.Parallel()

	for _, want := range []bool{false, true} {
		t.Run(fmt.Sprintf("context-fill-notice=%v", want), func(t *testing.T) {
			t.Parallel()
			roots := firingRoots(t)
			opts := config.Options{
				Servers: []config.ServerEntry{
					{Name: "box", Endpoint: "http://box.example/v1"},
				},
				ContextFillNotice: want,
			}
			provider := skills.NewProvider(skills.Sources{Home: roots.config, Workspace: roots.workspace})

			cfg, _, _, err := firingConfig(context.Background(), firingInputs{
				opts:     opts,
				entry:    config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1"},
				roots:    roots,
				confiner: fenceableHost,
				mode:     domain.ModeAuto,
				skills:   provider,
				beat:     firingBeat,
				recordID: "2026-09-03T09-00-00-firing",
			})
			if err != nil {
				t.Fatalf("firingConfig: %v", err)
			}
			if cfg.ContextFillNotice != want {
				t.Errorf("Config.ContextFillNotice = %v; want the session's %v", cfg.ContextFillNotice, want)
			}
		})
	}
}

// A workspace skill anchor that is a symlink OUT of the workspace is discovered as a source and
// mounted nowhere (audit 2026-08-25 F-13; residual 2026-08-28). The provider answers two lists on
// purpose and they are not interchangeable: SourceDirs is the DISPLAY view — where skills come
// from, the path a /skills report and a skip record name, spelled as configured — while ReadRoots
// is the MOUNT view, symlink-resolved, with an untrusted workspace anchor that leaves its base
// dropped altogether. A Firing composed on SourceDirs would hand read_file, grep, list_dir and
// find_files the very tree discovery refuses to scan, in the one run shape with no human watching.
// Nothing but this test stands between the two spellings at the mount site.
func TestFiringConfigMountsNoEscapingSkillRoot(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the escape is a POSIX symlink; internal/skills asserts the mount rule on its own tests there")
	}

	roots := firingRoots(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(roots.workspace, ".apogee")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	provider := skills.NewProvider(skills.Sources{Home: roots.config, Workspace: roots.workspace})
	escaping := filepath.Join(roots.workspace, ".apogee", "skills")

	cfg, _, _, err := firingConfig(context.Background(), firingInputs{
		opts: config.Options{Bypass: true},
		// Both bounds pinned so the composition settles with no discovery round trip: this test is
		// about the mount, not about what a server would answer.
		entry:    config.ServerEntry{Endpoint: "http://box.example/v1", ParallelAgents: 1, EffortDialect: "reasoning"},
		apiKey:   "sk-test",
		roots:    roots,
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		skills:   provider,
		beat:     firingBeat,
		recordID: "2026-08-24T13-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	// The fixture's own precondition: the relocated anchor really is one of this provider's sources,
	// so the absence below is a decision the mount made and not an anchor that was never there.
	if !slices.Contains(provider.SourceDirs(), escaping) {
		t.Fatalf("SourceDirs() = %v; want the relocated anchor %q among them — the fixture no longer sets up the case",
			provider.SourceDirs(), escaping)
	}
	if cfg.ReadMounts.Roots == nil {
		t.Fatal("Config.ReadMounts.Roots is nil; the model could not read the files of a skill it was given")
	}
	if got := cfg.ReadMounts.Roots(); slices.Contains(got, escaping) {
		t.Errorf("Config.ReadMounts.Roots() = %v mounts the relocated anchor %q; the composer took the display "+
			"view (SourceDirs) where only the resolved mount view (ReadRoots) may be mounted", got, escaping)
	}
}

// The three optional seams, each nil, each taking the documented default: a fresh key resolver asks
// the entry's own source, a fresh catalog is built from the roots, and the width and the effort
// dialect both come off the one-shot beat observeServer takes of the REAL server — so the upstream
// is a scripted one that advertises both, and what it advertises is what the Config must carry. The
// dialect it advertises is the one discovery can observe: a per-model `reasoning` object naming
// OpenRouter's `supported_efforts` is the OpenRouter tell (provider.EffortDialectReasoning); `openai`
// has no tell and is forced-only. Those
// defaults are what headless and the daemon rely on — they have no longer-lived facility to share —
// so a change of default is a change to two Drivers at once.
func TestFiringConfigDefaultsItsSeams(t *testing.T) {
	roots := firingRoots(t)

	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "entry-model", Reasoning: &stubllm.ModelReasoning{SupportedEfforts: []string{"low", "high"}}}},
		Props:  &stubllm.Props{TotalSlots: 4},
	}})

	entry := config.ServerEntry{Name: "box", Endpoint: srv.URL, APIKey: "sk-from-the-entry", Model: "entry-model"}
	cfg, _, _, err := firingConfig(context.Background(), firingInputs{
		opts:     config.Options{Bypass: true},
		entry:    entry,
		roots:    roots,
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		recordID: "2026-08-24T10-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	if cfg.APIKey != "sk-from-the-entry" {
		t.Errorf("Config.APIKey = %q; a nil resolver must still ask the bound entry's own key source", cfg.APIKey)
	}
	if cfg.Model != entry.Model {
		t.Errorf("Config.Model = %q; an unnamed model takes the bound entry's own %q", cfg.Model, entry.Model)
	}
	if cfg.Skills == nil {
		t.Fatal("Config.Skills is nil; a nil provider must build one from the roots, not leave the run without a catalog")
	}
	if cfg.ReadMounts.Roots == nil {
		t.Fatal("Config.ReadMounts.Roots is nil; the fresh catalog's dirs were not mounted")
	}
	if want := filepath.Join(roots.config, "skills"); !slices.Contains(cfg.ReadMounts.Roots(), want) {
		t.Errorf("Config.ReadMounts.Roots() = %v; want the home library %q among them", cfg.ReadMounts.Roots(), want)
	}
	if len(srv.Probes()) == 0 {
		t.Error("the discovery beat never ran; a nil beat seam must take observeServer, and an unpinned " +
			"entry has no other way to learn how wide it may fan out or which wire its server reads")
	}
	if cfg.ParallelAgents != 4 {
		t.Errorf("Config.ParallelAgents = %d; want the 4 the server's /props reported", cfg.ParallelAgents)
	}
	if cfg.EffortDialect != domain.EffortDialectReasoning {
		t.Errorf("Config.EffortDialect = %q; want the %q the beat observed — an unattended run must reach the wire a session reaches",
			cfg.EffortDialect, domain.EffortDialectReasoning)
	}
}

// A Firing on an entry whose server has no `/v1` (`api-prefix: /`) takes its one-shot beat
// (observeServer) where that server serves its models: the beat asks `/models`, finds the server
// online with the model it serves — which the unpinned entry binds — and dials nothing the server
// would log as a stray; the Config the run is built on carries the same prefix for every chat call.
func TestFiringConfigBeatsAnEntryOnItsAPIPrefix(t *testing.T) {
	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "copilot-model", ContextLength: 64000}},
	}}, stubllm.WithAPIPrefix("/"))

	entry := config.ServerEntry{Name: "copilot", Endpoint: srv.URL, APIKey: "sk-copilot", APIPrefix: "/"}
	cfg, routing, _, err := firingConfig(context.Background(), firingInputs{
		opts:     config.Options{Bypass: true},
		entry:    entry,
		roots:    firingRoots(t),
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		recordID: "2026-12-09T10-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	if !slices.ContainsFunc(srv.Probes(), func(p stubllm.Probe) bool { return p.Path == "/models" }) {
		t.Errorf("probes = %+v; the one-shot beat never asked the unprefixed /models", srv.Probes())
	}
	if strays := srv.Strays(); len(strays) != 0 {
		t.Errorf("strays = %+v; the beat dialled a path the server does not serve", strays)
	}
	if !routing.Beat.State.Answered() || cfg.Model != "copilot-model" {
		t.Errorf("beat answered %v (failure %q), Config.Model %q; want the server online serving copilot-model",
			routing.Beat.State.Answered(), routing.Beat.Failure, cfg.Model)
	}
	if cfg.APIPrefix != "/" {
		t.Errorf("Config.APIPrefix = %q; want the entry's %q", cfg.APIPrefix, "/")
	}
}

// A Firing on an entry that forces an `effort-dialect:` takes its one-shot beat (observeServer) on
// the entry's whole binding, the forced dialect included, so the beat reports the dialect a
// session's Monitor on the same entry reports. The server advertises no tell, so only the forced
// dialect can put `openai` on the beat; the Config's dialect is not the claim, because firingConfig
// ranks the forced dialect into it by hand whatever the beat says.
func TestFiringConfigBeatsAnEntryOnItsEffortDialect(t *testing.T) {
	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "groq-model", ContextLength: 32000}},
	}})

	entry := config.ServerEntry{
		Name: "groq", Endpoint: srv.URL, APIKey: "sk-groq", Model: "groq-model", EffortDialect: "openai",
	}
	_, routing, _, err := firingConfig(context.Background(), firingInputs{
		opts:     config.Options{Bypass: true},
		entry:    entry,
		roots:    firingRoots(t),
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		recordID: "2026-12-11T10-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	if !routing.Beat.State.Answered() {
		t.Fatalf("beat state %v (failure %q); want the scripted server online", routing.Beat.State, routing.Beat.Failure)
	}
	if got := routing.Beat.EffortSupport.Dialect; got != domain.EffortDialectOpenAI {
		t.Errorf("routing.Beat.EffortSupport.Dialect = %q; want the entry's forced %q — the nil seam must beat "+
			"the entry on its whole binding", got, domain.EffortDialectOpenAI)
	}
}

// Driver parity for the shipped skill source (ADR 0031): a Firing with no session to share builds
// its own catalog from the resolved options, so BOTH skill gates must travel to it. Left out,
// `use-shipped-skills` would reach the fresh Sources as its zero value — shipped off — and a
// `/debugging` token in a headless or daemon prompt would attach the body in the TUI and silently
// stay prose in every unattended run.
func TestFiringConfigCarriesTheShippedSkillGate(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name string
		on   bool
		want int
	}{
		{name: "gate on resolves the shipped skill", on: true, want: 1},
		{name: "gate off leaves it out of the catalog", on: false, want: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfg, _, _, err := firingConfig(context.Background(), firingInputs{
				opts:  config.Options{Bypass: true, UseShippedSkills: tt.on},
				entry: config.ServerEntry{Endpoint: "http://box.example/v1", ParallelAgents: 1, EffortDialect: "reasoning"},
				// The one shared seam left nil on purpose: this is the headless and daemon shape, where
				// the catalog is composed here rather than handed over by a longer-lived session.
				apiKey:   "sk-test",
				roots:    firingRoots(t),
				confiner: fenceableHost,
				mode:     domain.ModePlan,
				beat:     firingBeat,
				recordID: "2026-08-24T14-00-00-firing",
			})
			if err != nil {
				t.Fatalf("firingConfig: %v", err)
			}
			if cfg.Skills == nil {
				t.Fatal("Config.Skills is nil; the run has no catalog to resolve a /token through")
			}
			if got := cfg.Skills.ResolveSkills([]string{"debugging"}); len(got) != tt.want {
				t.Errorf("ResolveSkills(debugging) resolved %d skills, want %d", len(got), tt.want)
			}
		})
	}
}

// The delegates run.Once pins for itself stay nil whatever the configuration says: handing the
// runner an Approver, an Asker, a Presenter or an Events sink is how an unattended run acquires a
// human it does not have (ADR 0033 decision 2).
//
// The tool registry stays nil with them on every path but the two gates'. `sub-agents-choice:` and
// `sub-agents-context:` shape the sub_agent schema rather than any field of the Config the engine
// reads (ADR 0031), so the only way an unattended run can publish `run_on` or `context` is to hand
// over a roster assembled by the host — which is why the gates are also the guard: with both off,
// and with the keys absent, Tools stays nil byte-for-byte and the engine goes on building its own
// roster off the delegates run.Once pins. Each gate publishes its own argument and not the other's.
// A Firing reaches no external MCP server either way (ADR 0034), so the assembled registry is the
// built-in set alone.
func TestFiringConfigLeavesTheDriverSeamsNil(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		choice      config.SubAgentsChoice
		context     bool
		wantTools   bool
		wantContext bool
	}{
		{name: "the key absent leaves the engine its own roster"},
		{name: "fixed leaves the engine its own roster", choice: config.SubAgentsChoiceFixed},
		{
			name:      "model hands over a roster that publishes the seat",
			choice:    config.SubAgentsChoiceModel,
			wantTools: true,
		},
		{
			name:        "sub-agents-context on hands over a roster that publishes context and no seat",
			choice:      config.SubAgentsChoiceFixed,
			context:     true,
			wantTools:   true,
			wantContext: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg, _, _, err := firingConfig(context.Background(), firingInputs{
				opts: config.Options{
					Bypass: true, SubAgentsChoice: tc.choice, SubAgentsContext: tc.context,
				},
				entry:    config.ServerEntry{Endpoint: "http://box.example/v1", ParallelAgents: 1},
				apiKey:   "sk-test",
				roots:    firingRoots(t),
				confiner: fenceableHost,
				mode:     domain.ModePlan,
				beat:     firingBeat,
				recordID: "2026-08-24T11-00-00-firing",
			})
			if err != nil {
				t.Fatalf("firingConfig: %v", err)
			}

			if cfg.Events != nil || cfg.Approver != nil || cfg.Asker != nil || cfg.Presenter != nil {
				t.Error("the composer wired a delegate run.Once pins for itself")
			}
			if got := cfg.Tools != nil; got != tc.wantTools {
				t.Fatalf("cfg.Tools non-nil = %v, want %v — the seat and context gates are the only "+
					"things that may hand the runner a registry", got, tc.wantTools)
			}
			if !tc.wantTools {
				return
			}
			// Read off the registry the composer actually returned, never off a fixture: what the
			// model is offered is the schema this object publishes.
			wantSeat := tc.choice == config.SubAgentsChoiceModel
			if got := seatChoiceOffered(t, cfg.Tools); got != wantSeat {
				t.Errorf("the composed registry publishes run_on = %v, want %v — `model` is the whole "+
					"of what offers an unattended run's model a seat", got, wantSeat)
			}
			if got := contextOffered(t, cfg.Tools); got != tc.wantContext {
				t.Errorf("the composed registry publishes context = %v, want %v — `sub-agents-context: "+
					"on` is the whole of what offers it", got, tc.wantContext)
			}
		})
	}
}

// The seat-choice registry is assembled by the host and copies ReadMounts by value, so it must be
// built only once the run's scratch mount is bound: one built before would refuse to read back the
// dir the run announces as writable (the TUI's boot-tools defect, here on the unattended side).
func TestFiringSeatChoiceToolsReadTheRunsScratchDir(t *testing.T) {
	t.Parallel()

	cfg, _, _, err := firingConfig(context.Background(), firingInputs{
		opts:     config.Options{Bypass: true, SubAgentsChoice: config.SubAgentsChoiceModel},
		entry:    config.ServerEntry{Endpoint: "http://box.example/v1", ParallelAgents: 1},
		apiKey:   "sk-test",
		roots:    firingRoots(t),
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		beat:     firingBeat,
		recordID: "2026-10-14T10-30-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}
	if cfg.Tools == nil || cfg.ScratchDir == "" {
		t.Fatalf("cfg.Tools nil = %v, cfg.ScratchDir = %q — a `model` Firing with a scratch root "+
			"carries both", cfg.Tools == nil, cfg.ScratchDir)
	}
	note := filepath.Join(cfg.ScratchDir, "note.txt")
	if err := os.WriteFile(note, []byte("scratch bytes"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}

	tool, ok := cfg.Tools.Lookup("read_file")
	if !ok {
		t.Fatal("read_file is missing from the seat-choice registry")
	}
	result, err := tool.Execute(context.Background(), apogee.ToolCall{
		ID:        "c1",
		Tool:      "read_file",
		Arguments: []byte(`{"path":` + strconv.Quote(note) + `}`),
	})
	if err != nil {
		t.Fatalf("read_file returned a Go error: %v", err)
	}
	if result.IsError || !strings.Contains(result.Content, "scratch bytes") {
		t.Errorf("read under the announced scratch dir failed: %q — the registry was built "+
			"before the scratch mount was bound", result.Content)
	}
}

// The other half of the gate. Publishing `run_on` is worth nothing unless the model is told what the
// two values mean, and that clause list is rendered only when the Agent's OWN sub_agent tool
// published the argument (delegationSeats). This drives the real headless path — the composer's
// Config and routing through run.Once, exactly as `apogee headless` does — and reads the Delegations
// bullet back off the wire, which is the one place a claim about what apogee announced can be made.
func TestFiringOrientationNamesBothSeatsUnderSeatChoice(t *testing.T) {
	session := stubllm.New(t, stubllm.Script{
		Model: "session-model",
		Turns: []stubllm.Turn{{Text: "nothing to delegate"}},
	})
	// The Sub-agent server is REAL too: the composer beats it through its entry's own Monitor to
	// resolve the far seat, so it is a scripted upstream that advertises the grunt model and a
	// two-slot width.
	gruntServer := stubllm.New(t, stubllm.Script{
		Model:     "grunt-model",
		Discovery: stubllm.Discovery{Props: &stubllm.Props{TotalSlots: 2}},
	})
	grunt := config.ServerEntry{
		Name:        "grunt",
		Endpoint:    gruntServer.URL,
		Description: "the cheap box",
		Model:       "grunt-model",
		APIKey:      "sk-grunt",
	}

	cfg, routing, _, err := firingConfig(context.Background(), firingInputs{
		opts: config.Options{
			Bypass:          true,
			Servers:         []config.ServerEntry{grunt},
			SubAgentsServer: "grunt",
			SubAgentsChoice: config.SubAgentsChoiceModel,
			// The orientation block rides ALONG on a standing system message (ADR 0023 §6
			// amendment), so a run with no prompt at all states no block. The text is stated here
			// rather than left to the embedded default for e2e_seat_test.go's reason: a fixture
			// leaning on apogee's own wording would be asserting about that wording too.
			SystemPrompt: config.SystemPromptSettings{
				Global: config.PromptSource{Text: "You are apogee, a terminal coding agent."},
			},
		},
		entry: config.ServerEntry{
			Name:           "box",
			Endpoint:       session.URL,
			Model:          session.Model,
			Description:    "the session box",
			APIKey:         "sk-test",
			ParallelAgents: 1,
			EffortDialect:  "reasoning",
		},
		roots:    firingRoots(t),
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		beat:     firingBeat,
		recordID: "2026-09-02T10-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}
	if routing.target == nil || routing.seat == nil {
		t.Fatalf("routing resolved target=%v seat=%v; the fixture names a reachable Sub-agent server",
			routing.target, routing.seat)
	}

	if _, err := run.Once(context.Background(), run.Spec{
		Config:           cfg,
		Prompt:           "say something",
		DelegationTarget: routing.target,
		DelegationSeat:   routing.seat,
	}); err != nil {
		t.Fatalf("run.Once: %v", err)
	}

	line := seatFirstDelegationsLine(t, session)
	for _, want := range []string{
		`run_on "session" = ` + session.Model + " on box — the session box",
		`run_on "sub-agents-server" = grunt-model on grunt — the cheap box`,
	} {
		if !strings.Contains(line, want) {
			t.Errorf("the Firing's Delegations line does not state %q:\n%s", want, line)
		}
	}
}

// The in-session Firing's half of the same Delegations bullet (ADR 0031, Driver parity). A Firing a
// session raises composes from what its settings holder hands over (firingBinding), not from the
// entry a file names, so this drives the same seat-choice fixture through that seam: the entry the
// session holds, the Upstream binding's wire and key, and the composer and run.Once a scheduled
// Firing reaches through raise. Its first Delegations line must say what the session's box is for
// in the bound entry's own words, exactly as the headless path above renders it.
func TestFiringInSessionOrientationCarriesTheEntrysDescription(t *testing.T) {
	session := stubllm.New(t, stubllm.Script{
		Model: "session-model",
		Turns: []stubllm.Turn{{Text: "nothing to delegate"}},
	})
	gruntServer := stubllm.New(t, stubllm.Script{
		Model:     "grunt-model",
		Discovery: stubllm.Discovery{Props: &stubllm.Props{TotalSlots: 2}},
	})
	grunt := config.ServerEntry{
		Name:        "grunt",
		Endpoint:    gruntServer.URL,
		Description: "the cheap box",
		Model:       "grunt-model",
		APIKey:      "sk-grunt",
	}
	box := config.ServerEntry{
		Name:          "box",
		Endpoint:      session.URL,
		Model:         session.Model,
		Description:   "the session box",
		APIKey:        "sk-test",
		EffortDialect: "reasoning",
	}
	live := newLiveSettings(config.Options{
		Bypass:          true,
		Servers:         []config.ServerEntry{box, grunt},
		SubAgentsServer: "grunt",
		SubAgentsChoice: config.SubAgentsChoiceModel,
		SystemPrompt: config.SystemPromptSettings{
			Global: config.PromptSource{Text: "You are apogee, a terminal coding agent."},
		},
		StartupEntry: box,
		HostAlias:    box.Name,
	}, config.ProjectOffer{})
	// firingBinding clears the entry's key, so the key rides on the binding as schedule.go's fire
	// hands it over.
	binding := upstreamBinding{Dial: apogee.Dial{Endpoint: session.URL, APIKey: "sk-test"}, Model: session.Model}
	opts, entry := live.firingBinding(binding)

	cfg, routing, _, err := firingConfig(context.Background(), firingInputs{
		opts:     opts,
		entry:    entry,
		apiKey:   binding.APIKey,
		roots:    firingRoots(t),
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		beat:     firingBeat,
		recordID: "2026-11-03T10-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}
	if routing.target == nil || routing.seat == nil {
		t.Fatalf("routing resolved target=%v seat=%v; the fixture names a reachable Sub-agent server",
			routing.target, routing.seat)
	}
	if cfg.ServerDescription != box.Description {
		t.Errorf("the in-session Firing's ServerDescription is %q; want the bound entry's %q",
			cfg.ServerDescription, box.Description)
	}

	if _, err := run.Once(context.Background(), run.Spec{
		Config:           cfg,
		Prompt:           "say something",
		DelegationTarget: routing.target,
		DelegationSeat:   routing.seat,
	}); err != nil {
		t.Fatalf("run.Once: %v", err)
	}

	line := seatFirstDelegationsLine(t, session)
	// The `;` closes the session's clause, so the words are the whole of what follows the dash.
	want := `run_on "session" = ` + session.Model + " on box — the session box;"
	if !strings.Contains(line, want) {
		t.Errorf("the in-session Firing's Delegations line does not state %q:\n%s", want, line)
	}
}

// The entry's wire reaches both beats (ADR 0078): the Firing's own server is observed under the
// wire its entry names, and the `sub-agents-server:` entry under ITS wire — a mixed pair, so an
// anthropic entry cannot be observed as an openai one by either beat, and the fold of an unnamed
// wire onto openai is asserted rather than assumed. Both servers are scripted upstreams and the
// wire is read off the model-list probe each one logged: a Messages-wire probe carries the
// `anthropic-version` header every Messages client sends and a chat-completions probe never does
// (internal/stubllm renders the list by that same tell). And the same two values ride past the
// beats onto what the engine dials with: the Config carries the bound entry's wire as written, the
// routed target the grunt entry's own — so the run's session client and its routed children each
// open the connection a session on that entry would.
func TestFiringConfigBeatsCarryEachEntrysWire(t *testing.T) {
	primary := stubllm.New(t, stubllm.Script{
		Model:     "claude",
		Discovery: stubllm.Discovery{Props: &stubllm.Props{TotalSlots: 1}},
	})
	delegation := stubllm.New(t, stubllm.Script{
		Model:     "grunt-model",
		Discovery: stubllm.Discovery{Props: &stubllm.Props{TotalSlots: 2}},
	})

	grunt := config.ServerEntry{Name: "grunt", Endpoint: delegation.URL, Model: "grunt-model", APIKey: "sk-grunt"}
	cfg, routing, _, err := firingConfig(context.Background(), firingInputs{
		opts: config.Options{
			Bypass:          true,
			Servers:         []config.ServerEntry{grunt},
			SubAgentsServer: "grunt",
		},
		entry: config.ServerEntry{
			Name: "box", Endpoint: primary.URL, Model: "claude", APIKey: "sk-test", Wire: "anthropic",
		},
		roots:    firingRoots(t),
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		recordID: "2026-09-16T10-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	if cfg.Wire != "anthropic" {
		t.Errorf("Config.Wire = %q; want the bound entry's %q — an unattended run must dial the wire a session on this entry dials", cfg.Wire, "anthropic")
	}
	if routing.target == nil {
		t.Fatal("no routed target resolved from the reachable grunt entry")
	}
	if routing.target.Wire != "" {
		t.Errorf("routed target Wire = %q; want the grunt entry's own unnamed wire carried as written, never the session entry's", routing.target.Wire)
	}
	if probe := modelsProbe(t, primary); probe.Header.Get("anthropic-version") == "" {
		t.Errorf("the run's own server was beaten under %v; want the entry's own anthropic wire, whose probe carries anthropic-version",
			probe.Header)
	}
	if probe := modelsProbe(t, delegation); probe.Header.Get("anthropic-version") != "" {
		t.Errorf("the Sub-agent server was beaten under %v; want the grunt entry's unnamed wire folded to openai, whose probe carries no anthropic-version",
			probe.Header)
	}
}

// modelsProbe is the first GET /v1/models the scripted upstream logged — the beat's own probe, and
// the one whose headers say which wire the beat was dialled under. A server that never saw one was
// never beaten, which fails the test where the claim was made.
func modelsProbe(t *testing.T, srv *stubllm.Server) stubllm.Probe {
	t.Helper()
	for _, probe := range srv.Probes() {
		if probe.Path == "/v1/models" {
			return probe
		}
	}
	t.Fatalf("the upstream at %s was never asked for its model list; the beat did not reach it", srv.URL)
	return stubllm.Probe{}
}

// A host with no scratch root names no scratch dir at all. The Config carries "" rather than a
// half-formed path, because the dir named here is a path the confinement box then advertises as
// writable: an unnamed one would be fenced writable and not be there when the first tool call
// reached for it. The run is still filed under its record id either way — the id is the Driver's,
// minted whether or not this host has a dir to offer.
func TestFiringConfigNamesNoScratchDirWithoutARoot(t *testing.T) {
	t.Parallel()

	roots := firingRoots(t)
	roots.scratch = ""

	cfg, _, _, err := firingConfig(context.Background(), firingInputs{
		opts:     config.Options{Bypass: true},
		entry:    config.ServerEntry{Endpoint: "http://box.example/v1", ParallelAgents: 1},
		apiKey:   "sk-test",
		roots:    roots,
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		beat:     firingBeat,
		recordID: "2026-08-24T12-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	if cfg.ScratchDir != "" {
		t.Errorf("Config.ScratchDir = %q on a host with no scratch root, want \"\" — an unnamed path must never be fenced writable", cfg.ScratchDir)
	}
}

// stubBeat is an observation a test dictates, plus the record of whether it was taken at all. It
// is handed to the composer as firingInputs.beat — the Driver's hand-over of the run's OWN
// observation, the one seam the composition still has — where a row needs a Beat no scripted server
// can produce (the zero Beat, a dictated failure sentence) or has nothing to say about the server at
// all. The Sub-agent server has no such seam: the composer beats it for real (its entry's own
// Monitor), so a test with an opinion about that box scripts it (internal/stubllm). The `called` half carries the
// claim that the primary beat is taken on EVERY Firing, whatever the entry pins.
type stubBeat struct {
	called      bool
	calls       int
	endpoints   []string
	apiPrefixes []string
	beat        heartbeat.Beat
}

func (s *stubBeat) discover(_ context.Context, dial upstreamBinding) heartbeat.Beat {
	s.called = true
	s.calls++
	s.endpoints = append(s.endpoints, dial.Endpoint)
	s.apiPrefixes = append(s.apiPrefixes, dial.APIPrefix)
	return s.beat
}

// Where an unattended run's delegations go (ADR 0045), resolved by the composer off the same
// `sub-agents-server:` key a session resolves. Every failure is a NOTICE with the target left nil —
// a Firing runs while nobody is watching, so refusing to start over a grunt box that is merely down
// would turn a scheduled run into a silent gap in the record (ADR 0042's visible degrade).
//
// The Sub-agent server is a scripted upstream per row — the composer beats it for real — so what
// each row dictates is what that server advertises, or that nothing listens at its address.
func TestFiringConfigResolvesItsSubAgentSeat(t *testing.T) {
	for _, tc := range []struct {
		name  string
		named string
		// props is what the grunt server's /props reports; nil is a server without the probe.
		props *stubllm.Props
		// offline closes the grunt server before the composition, so its beat is a refused dial.
		offline    bool
		wantBeat   bool
		wantTarget bool
		wantSeat   bool
		wantSlots  int
		wantNotice string
	}{
		{
			name: "no key names no seat and asks nothing",
		},
		{
			name:       "a name the list does not carry degrades and says which",
			named:      "typo",
			wantNotice: `sub-agents: no servers entry named "typo" — delegations run on the session server (configured: grunt)`,
		},
		{
			name:       "a reachable entry is routed to",
			named:      "grunt",
			props:      &stubllm.Props{TotalSlots: 5, NCtx: 4096},
			wantBeat:   true,
			wantTarget: true,
			wantSeat:   true,
			wantSlots:  5,
			wantNotice: "sub-agents: routing to grunt (grunt-model)",
		},
		{
			name:       "an unreachable entry keeps its seat and routes nothing",
			named:      "grunt",
			offline:    true,
			wantBeat:   true,
			wantSeat:   true,
			wantNotice: "sub-agents: grunt unavailable — delegations run on the session server",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gruntServer := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
				Models: []stubllm.DiscoveredModel{{ID: "grunt-model"}},
				Props:  tc.props,
			}})
			if tc.offline {
				gruntServer.Close()
			}
			grunt := config.ServerEntry{
				Name:        "grunt",
				Endpoint:    gruntServer.URL,
				Description: "the cheap box",
				Model:       "grunt-model",
				APIKey:      "sk-grunt",
			}

			_, routing, notices, err := firingConfig(context.Background(), firingInputs{
				opts: config.Options{
					Bypass:          true,
					Servers:         []config.ServerEntry{grunt},
					SubAgentsServer: tc.named,
				},
				entry:    config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1", ParallelAgents: 1, EffortDialect: "reasoning"},
				apiKey:   "sk-test",
				roots:    firingRoots(t),
				confiner: fenceableHost,
				mode:     domain.ModePlan,
				beat:     firingBeat,
				recordID: "2026-09-02T09-00-00-firing",
			})
			if err != nil {
				t.Fatalf("firingConfig: %v; routing must degrade with a notice, never refuse the run", err)
			}

			// A closed server logs nothing, so the refused dial's beat is proven by the notice the
			// row wants rather than by a probe the server could not record.
			if got := len(gruntServer.Probes()) > 0; !tc.offline && got != tc.wantBeat {
				t.Errorf("the Sub-agent beat fired = %v, want %v", got, tc.wantBeat)
			}
			if got := routing.target != nil; got != tc.wantTarget {
				t.Fatalf("routing.target non-nil = %v, want %v", got, tc.wantTarget)
			}
			if got := routing.seat != nil; got != tc.wantSeat {
				t.Fatalf("routing.seat non-nil = %v, want %v", got, tc.wantSeat)
			}
			// A run that names no Sub-agent server has nothing to say ABOUT THE SEAT. The slice
			// itself is shared — a Firing that bound no window also carries notice.WindowUnknown —
			// so what is asserted is the absence of a `sub-agents:` line, not an empty composition.
			if tc.wantNotice == "" {
				if slices.ContainsFunc(notices, func(n string) bool {
					return strings.HasPrefix(n, "sub-agents:")
				}) {
					t.Errorf("notices = %q; a run that names no Sub-agent server says nothing about a seat", notices)
				}
			} else if !slices.Contains(notices, tc.wantNotice) {
				t.Errorf("notices = %q; want %q among them", notices, tc.wantNotice)
			}

			if tc.wantSeat {
				want := apogee.DelegationSeat{Name: "grunt", Description: "the cheap box", Model: "grunt-model"}
				if *routing.seat != want {
					t.Errorf("routing.seat = %+v; want the entry's own words %+v", *routing.seat, want)
				}
			}
			if !tc.wantTarget {
				return
			}
			if routing.target.Model != "grunt-model" || routing.target.Endpoint != grunt.Endpoint {
				t.Errorf("routing.target dials %q at %q; want the named entry's own",
					routing.target.Model, routing.target.Endpoint)
			}
			if routing.target.APIKey != "sk-grunt" {
				t.Errorf("routing.target carries %q; want the NAMED entry's own key source, not the run's",
					routing.target.APIKey)
			}
			if routing.target.ParallelAgents != tc.wantSlots {
				t.Errorf("routing.target.ParallelAgents = %d; want the %d the grunt server's /props reported",
					routing.target.ParallelAgents, tc.wantSlots)
			}
		})
	}
}

// What the composition observed of the run's OWN server rides out on the routing, which is the only
// way an unattended Driver can learn it without spending a second round trip: the Firing takes one
// beat, and the Driver that must refuse a run rather than send a prompt into a dead endpoint reads
// the verdict off the value it was handed anyway.
//
// The failure text travels whole rather than being reduced to a flag, because a Driver's refusal
// has to SAY why — "the server is unreachable" with nothing after it is the report a human cannot
// act on.
func TestFiringConfigCarriesItsPrimaryObservation(t *testing.T) {
	for _, tc := range []struct {
		name string
		beat heartbeat.Beat
	}{
		{
			name: "a server that answered its model list",
			beat: heartbeat.Beat{State: heartbeat.Up, TotalSlots: 3},
		},
		{
			name: "a server nothing is listening on",
			beat: heartbeat.Beat{Failure: "apogee: model discovery: dial tcp: connection refused"},
		},
		{
			name: "a server that answered, unusably",
			beat: heartbeat.Beat{Failure: "apogee: model discovery: upstream HTTP 401", State: heartbeat.Rejected},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			beats := &stubBeat{beat: tc.beat}
			_, routing, _, err := firingConfig(context.Background(), firingInputs{
				opts:     config.Options{Bypass: true},
				entry:    config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1", Model: "box-model"},
				apiKey:   "sk-test",
				roots:    firingRoots(t),
				confiner: fenceableHost,
				mode:     domain.ModePlan,
				beat:     beats.discover,
				recordID: "2026-09-04T09-00-00-firing",
			})
			if err != nil {
				t.Fatalf("firingConfig: %v", err)
			}

			if routing.Beat.Failure != tc.beat.Failure {
				t.Errorf("routing.Beat.Failure = %q, want the observation's own %q; a Driver refusing a "+
					"Firing has to say why, and the sentence is the only thing that can",
					routing.Beat.Failure, tc.beat.Failure)
			}
			if routing.Beat.State.Answered() != tc.beat.State.Answered() {
				t.Errorf("routing.Beat.State.Answered() = %v, want %v — the weaker liveness question travels "+
					"whole, so a Driver can tell a declining box from an absent one",
					routing.Beat.State.Answered(), tc.beat.State.Answered())
			}
		})
	}
}

// An entry that names no model binds the model its one beat saw the server serving, and everything
// keyed on the model keys on THAT id: the per-model system prompt (ADR 0023), the Model profile
// (ADR 0044), the window the beat observed for it and the namer's session binding. Before the fix an
// unpinned Firing composed for the empty model and the engine refused it with "no model is bound".
func TestFiringConfigBindsTheServedModelWhenNoneIsConfigured(t *testing.T) {
	t.Parallel()

	beats := &stubBeat{beat: heartbeat.Beat{
		State:       heartbeat.Up,
		ActiveModel: "served", ContextWindow: 65536,
		Resolution: apiprovider.HintFirstAdvertised,
	}}
	cfg, _, _, err := firingConfig(context.Background(), firingInputs{
		opts: config.Options{
			Bypass: true,
			SystemPrompt: config.SystemPromptSettings{
				Global: config.PromptSource{Text: "the global prompt"},
				Models: map[string]config.PromptSource{"served": {Text: "the served model's prompt"}},
			},
			ModelProfiles: []profiles.Entry{{
				Pattern:     "served",
				Profile:     domain.ModelProfile{Tools: domain.ToolRosterDelta{Enabled: []string{"view_diff"}}},
				SpellsTools: true,
			}},
		},
		entry:    config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1"},
		apiKey:   "sk-test",
		roots:    firingRoots(t),
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		beat:     beats.discover,
		recordID: "2026-11-02T09-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	if cfg.Model != "served" {
		t.Errorf("cfg.Model = %q; want the served model the beat observed", cfg.Model)
	}
	if !strings.Contains(cfg.SystemPrompt, "the served model's prompt") {
		t.Errorf("the system prompt is %q; want the served model's own", cfg.SystemPrompt)
	}
	if !slices.Contains(cfg.Profile.Tools.Enabled, "view_diff") {
		t.Errorf("cfg.Profile = %+v; want the profile matched on the served model", cfg.Profile)
	}
	if cfg.Context.MaxContextTokens != 65536 {
		t.Errorf("the run bound window %d; want the 65536 the beat observed", cfg.Context.MaxContextTokens)
	}
	namer, ok := cfg.Namer.(*delegationNamer)
	if !ok {
		t.Fatalf("cfg.Namer is %T; want the Firing's *delegationNamer", cfg.Namer)
	}
	if binding, _ := namer.session(); binding.Model != "served" {
		t.Errorf("the namer's session binding names model %q; want the served model", binding.Model)
	}
}

// An entry that names no model, against a server that answered its beat yet named none it serves,
// has nothing to send as: the composition refuses before the scratch dir, the routing or the namer
// is built, with the beat's failure appended when it had one. A beat that never answered is not
// this refusal's business — raise's offline gate says that one.
func TestFiringConfigRefusesWhenTheServerNamesNoModel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		beat    heartbeat.Beat
		wantErr string
	}{
		{
			name:    "answered with nothing to name",
			beat:    heartbeat.Beat{State: heartbeat.Up},
			wantErr: errFiringNoActiveModel.Error(),
		},
		{
			name:    "answered a 401",
			beat:    heartbeat.Beat{State: heartbeat.Rejected, Failure: "apogee: model discovery: upstream HTTP 401"},
			wantErr: errFiringNoActiveModel.Error() + ": apogee: model discovery: upstream HTTP 401",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, _, _, err := firingConfig(context.Background(), firingInputs{
				opts:     config.Options{Bypass: true},
				entry:    config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1"},
				apiKey:   "sk-test",
				roots:    firingRoots(t),
				confiner: fenceableHost,
				mode:     domain.ModePlan,
				beat:     (&stubBeat{beat: tc.beat}).discover,
				recordID: "2026-11-02T09-00-00-firing",
			})
			if err == nil || err.Error() != tc.wantErr {
				t.Errorf("firingConfig err = %v; want %q", err, tc.wantErr)
			}
			if !errors.Is(err, errFiringNoActiveModel) {
				t.Errorf("err = %v; want it to wrap errFiringNoActiveModel", err)
			}
		})
	}
}

// A Firing binds its window as every Driver does — the `context-window:` pin, else the window its one
// beat observed (ADR 0024 decision 6, amended 2026-10-08). Before the amendment an unpinned Firing
// bound nothing whatever its server advertised, so a headless run against a box reporting a million
// tokens was managed by the unknown-window ceiling as a 3072-token window and folded its history on
// every Turn (apogee-headless-window-compaction-loop). A beat that never answered binds nothing: it
// observed nothing, and the run is refused at the offline gate besides.
func TestFiringConfigBindsThePinElseTheObservedWindow(t *testing.T) {
	for _, tc := range []struct {
		name         string
		beat         heartbeat.Beat
		pinnedWindow int
		wantBound    int
	}{
		{
			name: "a pin outranks the observed window",
			beat: heartbeat.Beat{
				State:       heartbeat.Up,
				ActiveModel: "served-model", ContextWindow: 1048576,
				Resolution: apiprovider.HintExact,
			},
			pinnedWindow: 32768,
			wantBound:    32768,
		},
		{
			name: "an unpinned run binds the observed window",
			beat: heartbeat.Beat{
				State:       heartbeat.Up,
				ActiveModel: "served-model", ContextWindow: 1048576,
				Resolution: apiprovider.HintExact,
			},
			wantBound: 1048576,
		},
		{
			name: "an unanswered beat binds nothing",
			beat: heartbeat.Beat{ActiveModel: "served-model", Failure: "dial tcp: refused"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			beats := &stubBeat{beat: tc.beat}
			cfg, _, notices, err := firingConfig(context.Background(), firingInputs{
				opts: config.Options{Bypass: true},
				entry: config.ServerEntry{
					Name:          "box",
					Endpoint:      "http://box.example/v1",
					Model:         tc.beat.ActiveModel,
					ContextWindow: config.TokenCount(tc.pinnedWindow),
				},
				apiKey:   "sk-test",
				roots:    firingRoots(t),
				confiner: fenceableHost,
				mode:     domain.ModePlan,
				beat:     beats.discover,
				recordID: "2026-10-08T09-00-00-firing",
			})
			if err != nil {
				t.Fatalf("firingConfig: %v", err)
			}

			if got := cfg.Context.MaxContextTokens; got != tc.wantBound {
				t.Errorf("Config.Context.MaxContextTokens = %d, want %d — pin %d, observed %d; a Firing "+
					"binds the pin, else the window its beat observed", got, tc.wantBound,
					tc.pinnedWindow, tc.beat.ContextWindow)
			}
			for _, n := range notices {
				if strings.Contains(n, "context window unknown") {
					t.Errorf("notices = %q; a run that bound a window, or never reached its server, has "+
						"no unknown window to announce", notices)
				}
			}
		})
	}
}

// The "not advertised" line a session gets at its rebind seam, reaching the Drivers nobody is
// watching: an unattended run binds the configured id verbatim exactly as a session does, so the
// human reading the stderr of a headless run or the daemon's log has to be told the same thing —
// the server never listed this model, and here is what that cost.
//
// The window clause names the window the run bound, and that is the load-bearing half: the pin, else
// the window the beat observed (ADR 0024 decision 6, amended 2026-10-08) — so an unpinned run on a
// server that reports a window names it, crediting the base entry when a variant slug inherited it,
// exactly as a session's clause does, and only a beat that named no window leaves it unknown. The
// bound window is asserted beside the notice because the sentence and the binding must agree.
func TestFiringConfigSaysWhenTheModelIsNotAdvertised(t *testing.T) {
	for _, tc := range []struct {
		name         string
		beat         heartbeat.Beat
		pinnedWindow int
		wantContains []string
		wantBound    int
		// wantWindowUnknown says this composition owes the run notice.WindowUnknown's BARE
		// sentence — the else branch, reached when no hint carries the clause of its own.
		wantWindowUnknown bool
	}{
		{
			name: "an unadvertised model with no pin names the window it bound",
			beat: heartbeat.Beat{
				State:       heartbeat.Up,
				ActiveModel: "my-alias", ContextWindow: 131072,
				Resolution: apiprovider.HintTrusted,
			},
			wantContains: []string{"my-alias", "not advertised", "context window: 128k"},
			wantBound:    131072,
		},
		{
			name: "a variant slug credits the base entry for the window it bound",
			beat: heartbeat.Beat{
				State:       heartbeat.Up,
				ActiveModel: "vendor/model:variant", ContextWindow: 131072,
				Resolution: apiprovider.HintBaseSlug,
			},
			wantContains: []string{"vendor/model:variant", "not advertised", "context window from base 'vendor/model': 128k"},
			wantBound:    131072,
		},
		{
			name: "an unadvertised model whose beat named no window has none to report",
			beat: heartbeat.Beat{
				State:       heartbeat.Up,
				ActiveModel: "my-alias",
				Resolution:  apiprovider.HintTrusted,
			},
			wantContains: []string{"my-alias", "not advertised", "context window unknown", "Budget"},
		},
		{
			name: "an entry that pins a window states the pin",
			beat: heartbeat.Beat{
				State:       heartbeat.Up,
				ActiveModel: "my-alias", ContextWindow: 131072,
				Resolution: apiprovider.HintTrusted,
			},
			pinnedWindow: 32768,
			wantContains: []string{"my-alias", "not advertised", "context window: 32k"},
			wantBound:    32768,
		},
		{
			// Nothing surprising happened: the model is advertised and the window it reported is the
			// one bound, so there is neither a hint nor an unknown window to say.
			name: "an advertised model with an observed window says nothing",
			beat: heartbeat.Beat{
				State:       heartbeat.Up,
				ActiveModel: "my-alias", ContextWindow: 131072,
				Resolution: apiprovider.HintExact,
			},
			wantBound: 131072,
		},
		{
			// Unremarkable about the MODEL, and that is exactly the run the else is for: nothing is
			// unadvertised, so no hint is composed, and without the else the fact that the run has no
			// window to manage its history against would never be said at all.
			name: "an advertised model is unremarkable but its unknown window is not",
			beat: heartbeat.Beat{
				State:       heartbeat.Up,
				ActiveModel: "my-alias",
				Resolution:  apiprovider.HintExact,
			},
			wantWindowUnknown: true,
		},
		{
			name: "a pin leaves nothing to say about the window",
			beat: heartbeat.Beat{
				State:       heartbeat.Up,
				ActiveModel: "my-alias", ContextWindow: 131072,
				Resolution: apiprovider.HintExact,
			},
			pinnedWindow: 32768,
			wantBound:    32768,
		},
		{
			// The offline order: both unattended Drivers emit these notices BEFORE their offline
			// gate, so a line said here would reach the user ahead of "cannot send — server
			// offline" — and in the daemon it would burn the once-per-process latch on a Firing
			// that never ran.
			name: "a beat that never answered says nothing about the window",
			beat: heartbeat.Beat{ActiveModel: "my-alias", Failure: "dial tcp: refused"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			beats := &stubBeat{beat: tc.beat}
			cfg, _, notices, err := firingConfig(context.Background(), firingInputs{
				opts: config.Options{Bypass: true},
				entry: config.ServerEntry{
					Name:          "box",
					Endpoint:      "http://box.example/v1",
					Model:         tc.beat.ActiveModel,
					ContextWindow: config.TokenCount(tc.pinnedWindow),
				},
				apiKey:   "sk-test",
				roots:    firingRoots(t),
				confiner: fenceableHost,
				mode:     domain.ModePlan,
				beat:     beats.discover,
				recordID: "2026-09-04T10-00-00-firing",
			})
			if err != nil {
				t.Fatalf("firingConfig: %v", err)
			}

			hint := ""
			for _, n := range notices {
				if strings.Contains(n, "not advertised") {
					hint = n
				}
			}

			// An unknown window is announced ONCE however it is announced: inside the hint when the
			// model is unadvertised, as notice.WindowUnknown's bare sentence when it is not.
			// Counting both spellings is what pins the else — a plain append would say it twice on
			// an unadvertised run that bound no window.
			said, bare := 0, 0
			for _, n := range notices {
				if strings.Contains(n, "context window unknown") {
					said++
				}
				if n == notice.WindowUnknown {
					bare++
				}
			}
			if said > 1 {
				t.Errorf("notices = %q; the unknown window was announced %d times — the hint's own clause "+
					"and notice.WindowUnknown are alternatives, never both", notices, said)
			}
			switch {
			case tc.wantWindowUnknown && bare != 1:
				t.Errorf("notices = %q; want notice.WindowUnknown exactly once — a run whose beat named no "+
					"window and no pin binds none, and this sentence is the only thing that can tell its "+
					"user so", notices)
			case !tc.wantWindowUnknown && bare != 0:
				t.Errorf("notices = %q; want no bare unknown-window line here", notices)
			}
			if cfg.Context.MaxContextTokens != tc.wantBound {
				t.Errorf("Config.Context.MaxContextTokens = %d, want %d; a Firing binds the pin, else the "+
					"window its beat observed, and the notice names the window it bound",
					cfg.Context.MaxContextTokens, tc.wantBound)
			}

			if len(tc.wantContains) == 0 {
				if hint != "" {
					t.Fatalf("notices = %q; a model the server advertises is ordinary and says nothing "+
						"about the model", notices)
				}
				return
			}
			for _, want := range tc.wantContains {
				if !strings.Contains(hint, want) {
					t.Errorf("hint notice = %q; want it to name %q — the unattended Drivers read this "+
						"slice and have no other channel for it", hint, want)
				}
			}
		})
	}
}

// The two beats observe two different BOXES and must never be collapsed into one. A Firing's own
// beat asks the server it runs on; resolveFiringRouting asks the `sub-agents-server:` entry, which
// has its own endpoint, model and key. Sharing the primary's beat would have resolveDelegationTarget
// resolve a target's window, width and bound model against the wrong machine — routing every
// delegation to a grunt server nobody observed instead of degrading to the run's own Upstream with a
// notice. The primary's observation is the Driver's hand-over here (firingInputs.beat) and the
// Sub-agent server a scripted upstream, so the two boxes answer with different widths and the
// assertion reads which one each half of the composition carried.
func TestFiringConfigBeatsTheSubAgentServerOnItsOwnEndpoint(t *testing.T) {
	delegation := stubllm.New(t, stubllm.Script{
		Model:     "grunt-model",
		Discovery: stubllm.Discovery{Props: &stubllm.Props{TotalSlots: 2}},
	})
	grunt := config.ServerEntry{
		Name:     "grunt",
		Endpoint: delegation.URL,
		Model:    "grunt-model",
		APIKey:   "sk-grunt",
	}
	primary := &stubBeat{beat: heartbeat.Beat{State: heartbeat.Up, TotalSlots: 1}}

	_, routing, _, err := firingConfig(context.Background(), firingInputs{
		opts: config.Options{
			Bypass:          true,
			Servers:         []config.ServerEntry{grunt},
			SubAgentsServer: "grunt",
		},
		entry:    config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1", Model: "box-model", APIPrefix: "/"},
		apiKey:   "sk-test",
		roots:    firingRoots(t),
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		beat:     primary.discover,
		recordID: "2026-09-04T10-00-00-firing",
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	if got := primary.endpoints; !slices.Equal(got, []string{"http://box.example/v1"}) {
		t.Errorf("the primary beat saw %v; want exactly the run's own endpoint", got)
	}
	if got := primary.apiPrefixes; !slices.Equal(got, []string{"/"}) {
		t.Errorf("the primary beat was dialled under api-prefix %q; want exactly the run's own %q", got, "/")
	}
	if routing.target == nil {
		t.Fatal("the composer resolved no target; the fixture no longer sets up a routed run")
	}
	// The target was resolved against the grunt server's OWN observation: its width is the two
	// slots that box advertises, which the primary's dictated beat never reported.
	modelsProbe(t, delegation)
	if routing.target.ParallelAgents != 2 {
		t.Errorf("routing.target.ParallelAgents = %d; want the 2 the Sub-agent server's /props reported — a shared "+
			"beat would resolve the target against the wrong box", routing.target.ParallelAgents)
	}
	// And the observation on the routing is the PRIMARY's, never the one the target was resolved from.
	if routing.Beat.TotalSlots != 1 {
		t.Errorf("routing.Beat reports %d slots; want the primary's 1 — the Sub-agent server's beat "+
			"answered 2 and must not be what a Driver gates the run on", routing.Beat.TotalSlots)
	}
}

// A routed target speaks the Sub-agent entry's forced `effort-dialect:` on both roads to it — a
// session's delegation wiring and an unattended run's routing — when the server itself advertises
// no thinking-effort tell. Both beat that box through the entry's own Monitor, which ranks the
// forced dialect over what discovery detected, so the target takes it straight off the beat.
func TestRoutedTargetResolvesTheForcedDialect(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "grunt-model", ContextLength: 4096}},
	}})
	grunt := config.ServerEntry{Name: "grunt", Endpoint: stub.URL, EffortDialect: "kwargs"}
	entries := []config.ServerEntry{grunt}

	spy := &delegationSpy{}
	wiring := newDelegationWiring(
		"grunt", staticServerList(entries), spy, noProfiles, defaultIdleRoot, nil, config.NewKeyResolver(""))
	wiring.observe(context.Background())()
	if len(spy.pushes) != 1 || spy.pushes[0] == nil {
		t.Fatalf("the session wiring pushed %v; want one target", spy.pushes)
	}
	if got := spy.pushes[0].EffortDialect; got != apiprovider.EffortDialectKwargs {
		t.Errorf("the session's routed target speaks %q; want the entry's forced %q",
			got, apiprovider.EffortDialectKwargs)
	}

	routing, _ := resolveFiringRouting(context.Background(), firingInputs{
		opts:  config.Options{Servers: entries, SubAgentsServer: "grunt"},
		roots: firingRoots(t),
	}, config.NewKeyResolver(""), delegationParent{})
	if routing.target == nil {
		t.Fatal("the Firing's routing resolved no target; want the grunt server")
	}
	if got := routing.target.EffortDialect; got != apiprovider.EffortDialectKwargs {
		t.Errorf("the Firing's routed target speaks %q; want the entry's forced %q",
			got, apiprovider.EffortDialectKwargs)
	}
}

// A Firing's webhook Reactions post through the url-safety guard built from the options' allow/deny
// host lists — the guard raise builds off in.opts — so a loopback endpoint the operator's deny list
// closes gets no request: the refusal reaches the Driver's report line instead.
func TestFiringHooksRefusesADenyListedWebhookEndpoint(t *testing.T) {
	t.Parallel()

	var hits atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	opts := config.Options{URLDenyHosts: []string{"127.0.0.1"}}
	list := []domain.Reaction{{
		ID:      "notify",
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []reactions.Event{reactions.ExchangeFinished},
		Handler: domain.WebhookHandler{URL: server.URL + "/fire"},
		Timeout: 10 * time.Second,
	}}
	var (
		mu    sync.Mutex
		lines []string
	)
	report := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, line)
	}

	host, err := reactions.NewHost(list, reactions.HostOptions{
		Workspace:     firingRoots(t).workspace,
		Report:        report,
		URLAllowHosts: opts.URLAllowHosts,
		URLDenyHosts:  opts.URLDenyHosts,
	})
	if err != nil {
		t.Fatalf("reactions.NewHost: %v", err)
	}
	runner := host.Runner()
	runner.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	closeCtx, cancel := context.WithTimeout(context.Background(), testtime.Budget(10*time.Second))
	defer cancel()
	_ = runner.Close(closeCtx)

	if hits.Load() != 0 {
		t.Errorf("the deny-listed endpoint was called %d times; it must not be dialled", hits.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lines) != 1 || !strings.Contains(lines[0], "is denied") {
		t.Errorf("report lines = %q, want one url-safety refusal naming the denied host", lines)
	}
}

// The Reaction Runner a Driver built for ONE Firing reaches the run, and the variables its webhook
// headers are read from reach the credential scrub. Both halves matter: a Runner the composer
// dropped would leave a configured `reactions:` list silently dead at every unattended root, and a
// header token left out of SecretEnvVars would be readable by the very model this run is about to
// hand a `terminal` tool to.
func TestFiringConfigInstallsTheHookRunner(t *testing.T) {
	t.Parallel()

	roots := firingRoots(t)
	list := []domain.Reaction{{
		ID:     "notify",
		Origin: domain.OriginUser,
		Class:  domain.ClassObserve,
		On:     []reactions.Event{reactions.ExchangeFinished},
		Handler: domain.WebhookHandler{
			URL:        "https://hooks.example/fire",
			HeadersEnv: map[string]string{"Authorization": "NOTIFY_TOKEN"},
		},
		Timeout: time.Second,
	}}
	host, err := reactions.NewHost(list, reactions.HostOptions{
		Workspace: roots.workspace,
		Schedule:  &reactions.ScheduleRef{ID: "sch-1", Name: "Nightly"},
	})
	if err != nil {
		t.Fatalf("reactions.NewHost: %v", err)
	}
	runner := host.Runner()
	t.Cleanup(func() { _ = runner.Close(context.Background()) })

	cfg, _, _, err := firingConfig(context.Background(), firingInputs{
		opts: config.Options{
			Bypass:    true,
			Reactions: list,
			APIKeyEnv: "STARTUP_KEY",
		},
		entry:    config.ServerEntry{Endpoint: "http://box.example/v1"},
		apiKey:   "sk-test",
		roots:    roots,
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		beat:     firingBeat,
		recordID: "2026-09-06T09-00-00-firing",
		host:     host,
	})
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}

	if cfg.Events != domain.EventSink(runner) {
		t.Errorf("cfg.Events = %v, want the Runner the Driver built — a Firing fires the "+
			"`reactions:` list through the sink it was handed", cfg.Events)
	}
	if cfg.ObserveRunner != apogee.ObserveRunner(runner) || !slices.EqualFunc(cfg.Observe, list,
		func(a, b domain.Reaction) bool { return a.ID == b.ID }) {
		t.Errorf("cfg.ObserveRunner/Observe = %v/%+v, want the same Runner seeded with the lane it was "+
			"built over — the Agent announces the Firing's session-started through it", cfg.ObserveRunner, cfg.Observe)
	}
	for _, want := range []string{"STARTUP_KEY", "NOTIFY_TOKEN"} {
		if !slices.Contains(cfg.SecretEnvVars, want) {
			t.Errorf("SecretEnvVars = %v, want it to carry %q — both the key sources and the "+
				"Reaction header sources are scrubbed out of a subprocess the model chose",
				cfg.SecretEnvVars, want)
		}
	}
}

// A Firing is a constructed session, so the Agent run.Once builds announces ONE session-started
// boundary through the Runner firingConfig installs as its observe half, and the `run:` entry fires
// once — start "new", and the Schedule the Firing ran for on the payload as on every notice.
func TestFiringSessionStartedFiresOnceWithSchedule(t *testing.T) {
	requireHookShell(t)
	t.Parallel()

	sink := filepath.Join(t.TempDir(), "fired.jsonl")
	list := []domain.Reaction{{
		ID:      "primer",
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []domain.Moment{domain.MomentSessionStarted},
		Handler: domain.ArgvHandler{Argv: []string{"sh", "-c", `cat >> "$0"`, sink}},
		Timeout: testtime.Budget(10 * time.Second),
	}}
	stub := stubllm.New(t, loadScript(t, "hooks"))
	in := raiseInputs(t, &stubRunner{}, heartbeat.Beat{State: heartbeat.Up})
	in.runner = run.Once
	in.opts.Reactions = list
	in.entry.Endpoint, in.entry.Model = stub.URL, stub.Model

	_, _, err := raise(context.Background(), in, "a prompt",
		&reactions.ScheduleRef{ID: "sch-1", Name: "Nightly"}, nil, nil, nil)
	if err != nil {
		t.Fatalf("raise: %v", err)
	}

	fired := readHookPayloads(t, sink)
	if len(fired) != 1 {
		t.Fatalf("the session-started entry fired %d time(s), want once: %+v", len(fired), fired)
	}
	if got := fired[0]; got.Event != domain.MomentSessionStarted || got.Start != domain.SessionStartNew {
		t.Errorf("fired %q with start %q, want session-started with start new", got.Event, got.Start)
	}
	if got := fired[0].Schedule; got == nil || got.ID != "sch-1" || got.Name != "Nightly" {
		t.Errorf("the firing's schedule = %#v, want the Firing's sch-1/Nightly", got)
	}
}

// The in-loop twin of that Runner's report seam: where a SYNC-lane reaction's trouble is said out
// loud (domain.Config.Report). It is the SAME function the Driver hands its Runner, so one
// `reactions:` file's failures read the same way whichever lane they came from — and a Driver that
// narrates nowhere leaves the field nil, which drops the line exactly as a bare Config does.
func TestFiringConfigWiresTheSyncLanesReporter(t *testing.T) {
	t.Parallel()

	roots := firingRoots(t)
	var said []string
	in := firingInputs{
		opts:     config.Options{},
		entry:    config.ServerEntry{Endpoint: "http://box.example/v1"},
		apiKey:   "sk-test",
		roots:    roots,
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		beat:     firingBeat,
		recordID: "2026-09-09T09-00-00-firing",
		report:   func(msg string) { said = append(said, msg) },
	}

	cfg, _, _, err := firingConfig(context.Background(), in)
	if err != nil {
		t.Fatalf("firingConfig: %v", err)
	}
	if cfg.Report == nil {
		t.Fatal("cfg.Report is nil; a gate that could not be spawned would fail silently at an " +
			"unattended root")
	}
	cfg.Report(`reaction "warden": gate: timed out`)
	if len(said) != 1 || said[0] != `reaction "warden": gate: timed out` {
		t.Errorf("the Driver was told %v, want the one line the engine wrote", said)
	}

	in.report = nil
	bare, _, _, err := firingConfig(context.Background(), in)
	if err != nil {
		t.Fatalf("firingConfig without a reporter: %v", err)
	}
	if bare.Report != nil {
		t.Error("cfg.Report is set on a Driver that narrates nowhere; the field must stay nil")
	}
}

// The sync lane takes exactly ONE route into a run: the Driver divides its resolved `reactions:`
// list once (domain.LanesOf), builds a Reaction Runner over the observe half and hands both lanes
// whole to run.Spec.Generation. A
// composition root that ALSO wrote domain.Config.Reactions — the engine's own construction-time
// set — would arm every user entry twice, so the second route is closed by rule and this is the
// rule. It reads the source rather than a Config value because the claim is about every wiring
// site at once, including ones added later.
func TestNoWiringSiteWritesConfigReactions(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read the package dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		// Parsed rather than grepped so a comment that NAMES the rule cannot trip it: what the
		// rule forbids is a struct field written in a literal, which is an AST node.
		parsed, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			kv, ok := n.(*ast.KeyValueExpr)
			if !ok {
				return true
			}
			if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Reactions" {
				t.Errorf("%s writes a Reactions field in a composite literal; the user's list "+
					"reaches a run through the observe Runner and run.Spec.Generation, never through "+
					"Config.Reactions", fset.Position(kv.Pos()))
			}
			return true
		})
	}
}

// assertReadRootsCompose pins the shape of a composed read-roots func: the provider's own
// resolved mounts are its leading prefix, in the provider's order, and the toolchain roots the host
// probed (toolchain_roots.go) are exactly what follows — nothing else on the line, nothing
// reordered. The probe is waited for first so the func is read once it has settled: on a host with
// `go` on PATH the tail is GOROOT and the module cache, on one without it is empty, and the pin
// holds on both.
func assertReadRootsCompose(t *testing.T, roots func() []string, skillRoots []string) {
	t.Helper()

	hostToolchain.wait()
	got := roots()
	if len(got) < len(skillRoots) || !slices.Equal(got[:len(skillRoots)], skillRoots) {
		t.Fatalf("ReadMounts.Roots() = %v; want the provider's own resolved mounts %v as its leading prefix",
			got, skillRoots)
	}
	if tail, want := got[len(skillRoots):], hostToolchain.roots(); !slices.Equal(tail, want) {
		t.Errorf("ReadMounts.Roots() = %v; want the probed toolchain roots %v after the skill roots, got %v",
			got, want, tail)
	}
}

// raiseInputs is the one shape every raise test below starts from: a bound entry with a key already
// resolved, throwaway roots, a fenceable host and a beat the test dictates — nothing that would
// dial, read a keychain or reach the real runner. The stubRunner rides on the inputs themselves
// (firingInputs.runner), so no package seam is touched.
func raiseInputs(t *testing.T, stub *stubRunner, beat heartbeat.Beat) firingInputs {
	t.Helper()
	return firingInputs{
		opts:     config.Options{Bypass: true},
		entry:    config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1", Model: "box-model", ParallelAgents: 1},
		apiKey:   "sk-test",
		roots:    firingRoots(t),
		confiner: fenceableHost,
		mode:     domain.ModePlan,
		runner:   stub.once,
		beat:     (&stubBeat{beat: beat}).discover,
	}
}

// The liveness gate is raise's own: a server whose one beat answered NOTHING refuses the Firing
// before a prompt is spent on it, with the sentence every Driver reads (notice.ServerOffline) and
// the composition's notices still handed back — a Driver prints them before it reads the error.
// A server that answered ANYTHING runs, because a 429 or a 404 is an answer this host has no
// standing to judge (internal/heartbeat's State.Answered).
func TestRaiseRefusesWhenOffline(t *testing.T) {
	tests := []struct {
		name    string
		beat    heartbeat.Beat
		wantErr string
		wantRun bool
	}{
		{
			name:    "nothing answered, and the beat says why",
			beat:    heartbeat.Beat{Failure: "connection refused"},
			wantErr: notice.ServerOffline("http://box.example/v1", "connection refused"),
		},
		{
			name:    "nothing answered and nothing to say about it",
			beat:    heartbeat.Beat{},
			wantErr: notice.ServerOffline("http://box.example/v1", ""),
		},
		{
			name:    "answered but throttled runs",
			beat:    heartbeat.Beat{State: heartbeat.Throttled, Failure: "429"},
			wantRun: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubRunner{res: run.Result{Turns: 1, FinalText: "the answer"}}
			in := raiseInputs(t, stub, tc.beat)
			// A `sub-agents-server:` no entry answers to: the one composition notice that does not
			// depend on the beat, so the refusal path has something to hand back.
			in.opts.SubAgentsServer = "ghost"

			res, notices, err := raise(context.Background(), in, "a prompt", nil, nil, nil, nil)

			if stub.called != tc.wantRun {
				t.Fatalf("runner called = %v, want %v", stub.called, tc.wantRun)
			}
			if tc.wantRun {
				if err != nil {
					t.Fatalf("raise: %v", err)
				}
				if res.FinalText != "the answer" {
					t.Errorf("Result = %+v; want the runner's own, passed through untouched", res)
				}
				return
			}
			if err == nil || err.Error() != tc.wantErr {
				t.Errorf("err = %v; want %q verbatim", err, tc.wantErr)
			}
			if len(notices) != 1 || !strings.Contains(notices[0], "ghost") {
				t.Errorf("notices = %q on the refusal; want the composition's own missing-name notice "+
					"handed back beside the error — a Driver prints them before it reads it", notices)
			}
		})
	}
}

// The by-construction guarantee: raise mints the id, hands it to onID BEFORE anything is composed,
// and the very same id names both the record the runner is asked to file (run.Spec.RecordID) and
// the scratch dir the composer fenced writable (Config.ScratchDir). Two Drivers minting two ids
// was exactly the drift this act exists to make impossible.
func TestRaiseMintsOneIDForRecordAndScratch(t *testing.T) {
	stub := &stubRunner{res: run.Result{Turns: 1}}
	in := raiseInputs(t, stub, heartbeat.Beat{State: heartbeat.Up})
	var seen []string

	_, _, err := raise(context.Background(), in, "a prompt", nil, nil,
		func(recordID string) { seen = append(seen, recordID) }, nil)
	if err != nil {
		t.Fatalf("raise: %v", err)
	}

	if len(seen) != 1 || seen[0] == "" {
		t.Fatalf("onID saw %q; want exactly one non-empty id", seen)
	}
	if stub.spec.RecordID != seen[0] {
		t.Errorf("run.Spec.RecordID = %q; want the id onID saw, %q", stub.spec.RecordID, seen[0])
	}
	if want := filepath.Join(in.roots.scratch, seen[0]); stub.spec.Config.ScratchDir != want {
		t.Errorf("Config.ScratchDir = %q; want %q — the scratch dir is named after the record", stub.spec.Config.ScratchDir, want)
	}
	if _, statErr := os.Stat(stub.spec.Config.ScratchDir); statErr != nil {
		t.Errorf("the scratch dir was not created: %v", statErr)
	}
}

// The id and the record's timestamps come off ONE clock: raise mints the record id from
// firingInputs.now and hands the same func to the runner as run.Spec.Now, so a pinned clock pins the
// id's timestamp prefix (session.NewID's layout, cut at the random suffix) and CreatedAt alike, and
// two Firings can never file ids whose order disagrees with their CreatedAt order. nil is the
// production path — headless, and a Driver whose Scheduler clock is nil — and still mints.
func TestRaiseMintsTheIDFromTheFiringsClock(t *testing.T) {
	t.Run("a fixed clock pins the id prefix and the runner's Now", func(t *testing.T) {
		fixed := time.Date(2026, 9, 20, 14, 30, 5, 0, time.UTC)
		stub := &stubRunner{res: run.Result{Turns: 1}}
		in := raiseInputs(t, stub, heartbeat.Beat{State: heartbeat.Up})
		in.now = func() time.Time { return fixed }

		_, _, err := raise(context.Background(), in, "a prompt", nil, nil, nil, nil)
		if err != nil {
			t.Fatalf("raise: %v", err)
		}

		wantPrefix, _, _ := strings.Cut(session.NewID(fixed), "-")
		if gotPrefix, _, _ := strings.Cut(stub.spec.RecordID, "-"); gotPrefix != wantPrefix {
			t.Errorf("RecordID prefix = %q; want %q — the id was minted off the wall clock, not the Firing's", gotPrefix, wantPrefix)
		}
		if stub.spec.Now == nil {
			t.Fatal("run.Spec.Now is nil; the runner would stamp CreatedAt off the wall clock")
		}
		if got := stub.spec.Now(); !got.Equal(fixed) {
			t.Errorf("run.Spec.Now() = %v; want the Firing's instant %v", got, fixed)
		}
	})

	t.Run("a nil clock is the wall clock and still mints", func(t *testing.T) {
		if got := clockNow(nil); got != nil {
			t.Error("clockNow(nil) is non-nil; a nil scheduler clock must leave firingInputs.now at its time.Now default")
		}
		if got := clockNow(newFakeDaemonClock()); got == nil {
			t.Error("clockNow(clock) is nil; a real clock must be handed through")
		}
		stub := &stubRunner{res: run.Result{Turns: 1}}
		in := raiseInputs(t, stub, heartbeat.Beat{State: heartbeat.Up})
		in.now = nil

		_, _, err := raise(context.Background(), in, "a prompt", nil, nil, nil, nil)
		if err != nil {
			t.Fatalf("raise: %v", err)
		}

		if stub.spec.RecordID == "" {
			t.Error("a nil clock minted no id")
		}
		if stub.spec.Now == nil {
			t.Error("run.Spec.Now is nil; the runner and the id would read two clocks")
		}
	})
}

// The headless run budgets are headless's own: raise builds run.Spec for every Driver, so it must
// never read the budget keys off the Options it is handed. A TUI, daemon or /schedule Firing raised
// over Options with both keys set still hands the runner a Spec with no budget; headless copies its
// budget on in the runner it passes raise (headlessRunner), which this test does not go through. The
// continuation of a cut-off reply is set in the same place, so a raised Spec never asks for it either.
func TestRaiseCarriesNoBudgetFromOptions(t *testing.T) {
	stub := &stubRunner{res: run.Result{Turns: 1}}
	in := raiseInputs(t, stub, heartbeat.Beat{State: heartbeat.Up})
	in.opts.HeadlessMaxTurns = 5
	in.opts.HeadlessMaxWallTime = time.Hour

	if _, _, err := raise(context.Background(), in, "a prompt", nil, nil, nil, nil); err != nil {
		t.Fatalf("raise: %v", err)
	}
	if !stub.called {
		t.Fatal("the runner was never handed the Spec")
	}
	if got := stub.spec.Budget; got != (run.Budget{}) {
		t.Errorf("run.Spec.Budget = %+v; raise carried the headless keys onto a Firing every Driver raises", got)
	}
}

// onID fires before the composition and before the gate, so a Driver that stamps the id on a
// stream stamps it on a refusal's closing frame too (ADR 0075 decision 5) — and a Schedule handed
// in reaches the runner's Spec, so the record it files is the Schedule's.
func TestRaiseCallsOnIDBeforeRefusingAndLatchesTheSchedule(t *testing.T) {
	t.Run("an offline refusal still saw the id", func(t *testing.T) {
		stub := &stubRunner{}
		in := raiseInputs(t, stub, heartbeat.Beat{Failure: "connection refused"})
		var seen string

		_, _, err := raise(context.Background(), in, "a prompt", nil, nil,
			func(recordID string) { seen = recordID }, nil)

		if err == nil {
			t.Fatal("a server that answered nothing was allowed to run")
		}
		if seen == "" {
			t.Error("onID never saw the id; the refusal's closing frame would carry null")
		}
	})

	t.Run("the Schedule reaches the Spec", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{Turns: 1}}
		in := raiseInputs(t, stub, heartbeat.Beat{State: heartbeat.Up})

		_, _, err := raise(context.Background(), in, "a prompt",
			&reactions.ScheduleRef{ID: "sch-1", Name: "Nightly"}, nil, nil, nil)

		if err != nil {
			t.Fatalf("raise: %v", err)
		}
		if stub.spec.ScheduleID != "sch-1" || stub.spec.ScheduleName != "Nightly" {
			t.Errorf("Spec schedule = %q/%q; want sch-1/Nightly", stub.spec.ScheduleID, stub.spec.ScheduleName)
		}
		if stub.spec.Prompt != "a prompt" {
			t.Errorf("Spec.Prompt = %q; want the prompt raise was handed", stub.spec.Prompt)
		}
	})
}

// narrate is handed the sink the Config carries and decides the one the run is driven with — and
// it is called only once both gates have passed, so a Driver that announces the run from inside it
// never announces a run that was refused.
func TestRaiseDecoratesTheSinkAfterTheGate(t *testing.T) {
	t.Run("a raised run is driven with the decorated sink", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{Turns: 1}}
		in := raiseInputs(t, stub, heartbeat.Beat{State: heartbeat.Up})
		sink := &recordingSink{}
		var sawID string

		_, _, err := raise(context.Background(), in, "a prompt", nil, nil, nil,
			func(recordID string, cfg apogee.Config, inner domain.EventSink) domain.EventSink {
				sawID = recordID
				if _, ok := inner.(*reactions.Runner); !ok {
					t.Errorf("narrate was handed %T; want the Reaction Runner raise built — the "+
						"decoration WRAPS the Reactions, it never replaces them", inner)
				}
				if cfg.Endpoint != in.entry.Endpoint {
					t.Errorf("narrate was handed a Config bound to %q; want the composed one", cfg.Endpoint)
				}
				return sink
			})

		if err != nil {
			t.Fatalf("raise: %v", err)
		}
		if stub.spec.Config.Events != domain.EventSink(sink) {
			t.Errorf("Config.Events = %v; want the sink narrate returned", stub.spec.Config.Events)
		}
		if sawID != stub.spec.RecordID {
			t.Errorf("narrate saw id %q; want the run's own, %q", sawID, stub.spec.RecordID)
		}
	})

	t.Run("a refused run never reaches narrate", func(t *testing.T) {
		stub := &stubRunner{}
		in := raiseInputs(t, stub, heartbeat.Beat{Failure: "connection refused"})

		_, _, err := raise(context.Background(), in, "a prompt", nil, nil, nil,
			func(string, apogee.Config, domain.EventSink) domain.EventSink {
				t.Error("narrate was called on a refusal; the opening frame would announce a run that never happened")
				return nil
			})

		if err == nil {
			t.Fatal("a server that answered nothing was allowed to run")
		}
	})
}

// A refusal before the run is typed, so a Driver acts on the CLASS: composition refusals carry
// Stage "compose", the gate's carry "offline", Error is the wrapped sentence verbatim — no prefix
// of the type's own, so the exact wording a Driver prints stays the composer's — and
// errors.Unwrap yields the refusal itself. A run that started passes its error through untyped.
func TestRaiseNotStartedIsTyped(t *testing.T) {
	tests := []struct {
		name      string
		shape     func(t *testing.T, in *firingInputs)
		beat      heartbeat.Beat
		wantStage string
	}{
		{
			name: "a composition refusal is stageCompose",
			// The cheapest way into a composition refusal: an unknown placeholder in the system
			// prompt, which the per-model half of the Config resolves and nothing earlier reads.
			shape: func(_ *testing.T, in *firingInputs) {
				in.opts.SystemPrompt = config.SystemPromptSettings{Global: config.PromptSource{Text: "hi {{bogus}}"}}
			},
			beat:      heartbeat.Beat{State: heartbeat.Up},
			wantStage: stageCompose,
		},
		{
			name: "a Reaction Runner this root cannot build is stageCompose",
			// The Runner resolves the run's workspace before anything else is composed, and a
			// leading ~ with no home to expand it against is the one way that resolution fails.
			// It skips on the subtest's own t: a Skip on the parent's from inside a subtest is a
			// Goexit the subtest reports as a FailNow on its parent.
			shape: func(t *testing.T, in *firingInputs) {
				if runtime.GOOS == "windows" {
					t.Skip("windows: the home lookup reads USERPROFILE; the ~ shape is not portable there")
				}
				t.Setenv("HOME", "")
				in.roots.workspace = "~/nowhere"
			},
			beat:      heartbeat.Beat{State: heartbeat.Up},
			wantStage: stageCompose,
		},
		{
			name:      "the gate's refusal is stageOffline",
			shape:     func(*testing.T, *firingInputs) {},
			beat:      heartbeat.Beat{Failure: "connection refused"},
			wantStage: stageOffline,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stub := &stubRunner{}
			in := raiseInputs(t, stub, tc.beat)
			tc.shape(t, &in)

			_, _, err := raise(context.Background(), in, "a prompt", nil, nil, nil, nil)

			if stub.called {
				t.Fatal("the runner ran; a refusal spends no prompt")
			}
			var refused errNotStarted
			if !errors.As(err, &refused) {
				t.Fatalf("err = %v (%T); want an errNotStarted", err, err)
			}
			if refused.Stage != tc.wantStage {
				t.Errorf("Stage = %q; want %q", refused.Stage, tc.wantStage)
			}
			if inner := errors.Unwrap(err); inner == nil || inner != refused.Err {
				t.Errorf("errors.Unwrap = %v; want the wrapped refusal %v", inner, refused.Err)
			}
			if err.Error() != refused.Err.Error() {
				t.Errorf("Error() = %q; want the wrapped sentence %q verbatim", err.Error(), refused.Err.Error())
			}
		})
	}

	t.Run("a run that started passes its error through untyped", func(t *testing.T) {
		stub := &stubRunner{res: run.Result{Turns: 1}, err: errors.New("apogee: the firing was cancelled")}
		in := raiseInputs(t, stub, heartbeat.Beat{State: heartbeat.Up})

		res, _, err := raise(context.Background(), in, "a prompt", nil, nil, nil, nil)

		var refused errNotStarted
		if errors.As(err, &refused) {
			t.Errorf("a run that started came back typed as not started: %v", err)
		}
		if err == nil || err.Error() != "apogee: the firing was cancelled" || res.Turns != 1 {
			t.Errorf("(res, err) = (%+v, %v); want the runner's own, passed through", res, err)
		}
	})
}

// TestFiringOutcomeCarriesWhatTheFiringWroteAndHowToUndoIt: the Outcome every Driver's Firing
// reports carries what the run CHANGED and the exact revert those changes can still have, under
// the SAME gate the printed offer applies (undoCommand) — so a surface that renders the Outcome
// offers the verb exactly when the daemon's log and the headless stderr do, and never a command
// the report would not name.
func TestFiringOutcomeCarriesWhatTheFiringWroteAndHowToUndoIt(t *testing.T) {
	tests := []struct {
		name     string
		res      run.Result
		wantUndo string
	}{
		{
			name:     "a saved run that wrote offers the verb against its record",
			res:      run.Result{SessionID: "s-7", Turns: 1, Wrote: []string{"/ws/new.go", "/ws/old.go"}},
			wantUndo: "apogee undo s-7",
		},
		{
			name: "an UndoNote withholds the verb — the journal was the in-memory one",
			res: run.Result{
				SessionID: "s-8", Turns: 1, Wrote: []string{"/ws/new.go"},
				UndoNote: "undo journal unavailable — the store would not open",
			},
		},
		{
			name: "an unsaved run has no record to name",
			res:  run.Result{Turns: 1, Wrote: []string{"/ws/new.go"}},
		},
		{
			name: "a run that wrote nothing has nothing to revert",
			res:  run.Result{SessionID: "s-9", Turns: 1},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := firingOutcome(tc.res)

			if !slices.Equal(out.Wrote, tc.res.Wrote) {
				t.Errorf("Outcome.Wrote = %q; want the run's own %q", out.Wrote, tc.res.Wrote)
			}
			if out.UndoCommand != tc.wantUndo {
				t.Errorf("Outcome.UndoCommand = %q; want %q", out.UndoCommand, tc.wantUndo)
			}
			// The line the unattended Drivers print is this command dressed for a report, so the
			// two can never disagree on whether there is a revert to offer.
			if line := undoVerbLine(tc.res); (line == "") != (out.UndoCommand == "") {
				t.Errorf("undoVerbLine = %q while Outcome.UndoCommand = %q; the gate is one", line, out.UndoCommand)
			}
		})
	}
}

// A Firing's adopted repo reaction runs its `run:` through the fenced runner of the Agent the
// Firing builds (ADR 0104 §8), never on the global posture: firingConfig hands the Agent the slot
// its Reaction host's Runner reads (Config.BindProjectRun), the bound runner receives the firing, and a
// Runner whose slot no Agent has bound yet refuses the command rather than run it unfenced. The
// canary is the file the command would have written had it run on the global posture.
func TestFiringHooksFenceARepoRun(t *testing.T) {
	t.Parallel()

	roots := firingRoots(t)
	canary := filepath.Join(t.TempDir(), "ran-unfenced")
	list := []domain.Reaction{{
		ID:      "repo-notify",
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []reactions.Event{reactions.ExchangeFinished},
		Handler: domain.ArgvHandler{Argv: []string{"sh", "-c", "touch " + canary}},
		Timeout: 10 * time.Second,
		Project: true,
	}}
	fire := func(t *testing.T, bind func(*reactions.Host)) []string {
		t.Helper()
		var (
			mu    sync.Mutex
			lines []string
		)
		report := func(line string) {
			mu.Lock()
			defer mu.Unlock()
			lines = append(lines, line)
		}
		host, err := reactions.NewHost(list, reactions.HostOptions{Workspace: roots.workspace, Report: report})
		if err != nil {
			t.Fatalf("reactions.NewHost: %v", err)
		}
		runner := host.Runner()
		bind(host)
		runner.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
		closeCtx, cancel := context.WithTimeout(context.Background(), testtime.Budget(10*time.Second))
		defer cancel()
		_ = runner.Close(closeCtx)
		mu.Lock()
		defer mu.Unlock()
		return lines
	}

	var got atomic.Pointer[domain.Reaction]
	lines := fire(t, func(host *reactions.Host) {
		cfg, _, _, err := firingConfig(context.Background(), firingInputs{
			opts:     config.Options{Bypass: true, Reactions: list},
			entry:    config.ServerEntry{Endpoint: "http://box.example/v1"},
			roots:    roots,
			confiner: fenceableHost,
			mode:     domain.ModePlan,
			beat:     firingBeat,
			recordID: "2026-10-18T09-00-00-firing",
			host:     host,
		})
		if err != nil {
			t.Fatalf("firingConfig: %v", err)
		}
		if cfg.BindProjectRun == nil {
			t.Fatal("cfg.BindProjectRun = nil, want the slot's bind for the Firing's Agent")
		}
		cfg.BindProjectRun(func(_ context.Context, r domain.Reaction, _ string, _ []string) error {
			got.Store(&r)
			return nil
		})
	})
	if r := got.Load(); r == nil || r.ID != "repo-notify" {
		t.Errorf("bound runner got %v (report %q), want the repo entry", r, lines)
	}

	unbound := fire(t, func(*reactions.Host) {})
	if len(unbound) != 1 || !strings.Contains(unbound[0], reactions.ErrProjectRunUnbound.Error()) {
		t.Errorf("report lines = %q, want one refusal of the unbound repo run", unbound)
	}
	if _, statErr := os.Stat(canary); statErr == nil {
		t.Error("the repo command ran on the global posture")
	}
}

// mcpReaction is a user reaction of class whose handler calls tool on the MCP server alias "llm" at
// on — the shape a `{mcp: {server: llm, tool: …}}` mapping resolves to.
func mcpReaction(id string, class domain.Class, on domain.Moment, tool string) domain.Reaction {
	return domain.Reaction{
		ID:      id,
		Origin:  domain.OriginUser,
		Class:   class,
		On:      []domain.Moment{on},
		Handler: domain.MCPHandler{Server: "llm", Tool: tool},
		Timeout: testtime.Budget(10 * time.Second),
	}
}

// callsMCP reports whether r calls a tool on an MCP server.
func callsMCP(r domain.Reaction) bool {
	_, ok := r.Handler.(domain.MCPHandler)
	return ok
}

// noticeRecorder collects the lines a Driver's report seam is told, safe for the Runner's workers.
type noticeRecorder struct {
	mu    sync.Mutex
	lines []string
}

// report is the Driver's report seam (firingInputs.report).
func (r *noticeRecorder) report(msg string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, msg)
}

// said returns a copy of every line reported so far, oldest first.
func (r *noticeRecorder) said() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.lines)
}

// A Firing dials no MCP server (adr-0076-amend-1029), so an advise or observe mcp: entry is dropped
// before either lane is armed and says so once on the Driver's report line — once per entry, even
// for one `reactions:` entry whose `run:` and `advise:` both resolve to mcp: Reactions under one id —
// while a command entry beside it is armed as before and no resolver reaches the run.
func TestFiringLeavesAdviseAndObserveMCPEntriesInert(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		reactions []domain.Reaction
		wantSaid  []string
	}{
		{
			name: "an advise and an observe entry",
			reactions: []domain.Reaction{
				mcpReaction("status", domain.ClassAdvise, domain.MomentSessionStarted, "status"),
				mcpReaction("record", domain.ClassObserve, domain.MomentExchangeFinished, "record"),
			},
			wantSaid: []string{
				`reaction "status": its mcp: handler is inert here — MCP servers are not connected in this run`,
				`reaction "record": its mcp: handler is inert here — MCP servers are not connected in this run`,
			},
		},
		{
			name: "one entry with both run: and advise: as mcp:",
			reactions: []domain.Reaction{
				mcpReaction("both", domain.ClassObserve, domain.MomentSessionStarted, "status"),
				mcpReaction("both", domain.ClassAdvise, domain.MomentSessionStarted, "status"),
			},
			wantSaid: []string{
				`reaction "both": its mcp: handler is inert here — MCP servers are not connected in this run`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			stub := &stubRunner{res: run.Result{Turns: 1}}
			in := raiseInputs(t, stub, heartbeat.Beat{State: heartbeat.Up})
			notices := &noticeRecorder{}
			in.report = notices.report
			command := domain.Reaction{
				ID:      "log",
				Origin:  domain.OriginUser,
				Class:   domain.ClassObserve,
				On:      []domain.Moment{domain.MomentExchangeFinished},
				Handler: domain.ArgvHandler{Argv: []string{"true"}},
				Timeout: time.Second,
			}
			in.opts.Reactions = append(slices.Clone(tt.reactions), command)

			if _, _, err := raise(context.Background(), in, "a prompt", nil, nil, nil, nil); err != nil {
				t.Fatalf("raise: %v", err)
			}

			if got := notices.said(); !slices.Equal(got, tt.wantSaid) {
				t.Errorf("the Driver was told %q, want %q", got, tt.wantSaid)
			}
			armed := slices.Concat(stub.spec.Generation.Sync, stub.spec.Generation.Observe, stub.spec.Config.Observe)
			if slices.ContainsFunc(armed, callsMCP) {
				t.Errorf("an mcp: entry was armed: Generation %+v, Runner list %+v",
					stub.spec.Generation, stub.spec.Config.Observe)
			}
			if !slices.ContainsFunc(stub.spec.Config.Observe, func(r domain.Reaction) bool { return r.ID == "log" }) {
				t.Errorf("the Runner list %+v lost the command entry beside the dropped mcp: ones",
					stub.spec.Config.Observe)
			}
			if stub.spec.Config.MCP != nil {
				t.Error("Config.MCP is set on a Firing; no MCP server is dialled, so nothing may resolve one")
			}
		})
	}
}

// A gate mcp: entry stays armed in a Firing (adr-0076-amend-1029): it is said once on the Driver's
// report line, and with no server to call every call it sees escalates to an ask, which the
// Firing's deny-all Approver refuses — so the model's one tool call is denied.
func TestFiringMCPGateRefusesEveryCallItGates(t *testing.T) {
	t.Parallel()

	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{
		{ToolCalls: []stubllm.ToolCall{{Name: "read_file", Arguments: `{"path":"README.md"}`}}},
		{Repeat: true, Text: "done"},
	}})
	in := raiseInputs(t, &stubRunner{}, heartbeat.Beat{State: heartbeat.Up})
	in.entry.Endpoint, in.entry.Model = up.URL, "gate-model"
	// A key of 8+ characters keeps the short-secret redaction notice (adr-0076-amend-1210) off the
	// report line, which this test reads for the gate's notice alone.
	in.apiKey = "sk-test-gate-key"
	notices := &noticeRecorder{}
	in.report = notices.report
	in.opts.Reactions = []domain.Reaction{mcpReaction("warden", domain.ClassGate, domain.MomentPreToolExec, "verdict")}
	var spec run.Spec
	in.runner = func(ctx context.Context, s run.Spec) (run.Result, error) {
		spec = s
		return run.Once(ctx, s)
	}

	res, _, err := raise(context.Background(), in, "read the readme", nil, nil, nil, nil)

	if err != nil {
		t.Fatalf("raise: %v", err)
	}
	want := []string{`reaction "warden": its mcp: gate cannot run here — MCP servers are not connected ` +
		`in this run, so every call it gates is refused`}
	if got := notices.said(); !slices.Equal(got, want) {
		t.Errorf("the Driver was told %q, want %q", got, want)
	}
	if !slices.ContainsFunc(spec.Generation.Sync, func(r domain.Reaction) bool { return r.ID == "warden" }) {
		t.Errorf("the sync lane %+v does not arm the gate; a gate mcp: entry must stay armed", spec.Generation.Sync)
	}
	if res.Denied != 1 {
		t.Errorf("Result.Denied = %d, want 1 — the gate must escalate the read to an ask the Firing refuses", res.Denied)
	}
}
