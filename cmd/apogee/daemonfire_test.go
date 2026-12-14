package main

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/daemon"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/run"
	"github.com/airiclenz/apogee/internal/schedule"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// daemonFireHarness is one daemon's wiring with the two facts about the host stated by the test —
// the runner, so nothing is sent, and the confinement backend, so the composition is the same on a
// kernel that can fence and one that cannot — and its server REAL: a scripted upstream every
// `servers:` entry the harness was built with points at, so the one beat a Firing takes
// (observeServer) dials a box that answers. Both facts reach the wiring as its dependencies
// (daemonDeps), never through a package var; the tests are left serial as they were written.
type daemonFireHarness struct {
	wiring *daemonWiring
	runner *stubRunner
	// upstream is the scripted server every entry's Endpoint was repointed at. It ANSWERS by
	// default — one advertised model, no /props — because the daemon refuses a Firing whose server
	// answered nothing at all (daemonfire.go): a fixture that observed nothing would refuse every
	// test in this file rather than compose the run each one is about. A test about what the server
	// advertises, or about the refusal, scripts its own through newDaemonFireHarnessOn.
	upstream *stubllm.Server
	// logged is the daemon log the wiring narrates through — the one stream this Driver speaks on
	// (daemon.go), captured so a test can read what a Firing said as it composed and as it landed.
	logged *bytes.Buffer
}

// newDaemonFireHarness builds the harness for one host configuration against the default upstream
// (headlessBeatServer). The apogee home is temporary so no real ~/.apogee can reach the resolution
// — a caller that needs to prepare that home before the wiring is built (planting a stale scratch
// dir, say) sets ConfigDir itself and keeps it.
func newDaemonFireHarness(t *testing.T, opts config.Options) *daemonFireHarness {
	t.Helper()
	return newDaemonFireHarnessOn(t, opts, headlessBeatServer(t))
}

// newDaemonFireHarnessOn is newDaemonFireHarness against upstream: the scripted server the
// composition's beat reaches. Every endpoint the options carry — the flattened startup selection,
// the StartupEntry a server-less schedule binds to, and each `servers:` entry — is repointed at it,
// so the fixtures keep naming their boxes by the `.invalid` addresses that tell them apart while the
// one dial the composition makes lands on a listener; a pin on where a Firing dials reads
// upstream.URL, and the named-vs-startup distinction rests on the key and model beside it.
func newDaemonFireHarnessOn(t *testing.T, opts config.Options, upstream *stubllm.Server) *daemonFireHarness {
	t.Helper()

	if opts.ConfigDir == "" {
		opts.ConfigDir = t.TempDir()
	}
	opts.Endpoint = upstream.URL
	opts.StartupEntry.Endpoint = upstream.URL
	for i := range opts.Servers {
		opts.Servers[i].Endpoint = upstream.URL
	}
	harness := &daemonFireHarness{
		runner:   &stubRunner{},
		upstream: upstream,
		logged:   &bytes.Buffer{},
	}

	wiring, err := newDaemonWiring(opts, &daemonLog{out: harness.logged, now: time.Now}, daemonDeps{
		runner:   harness.runner.once,
		confiner: func() apogee.Confiner { return fenceableHost },
	})
	if err != nil {
		t.Fatalf("newDaemonWiring: %v", err)
	}
	harness.wiring = wiring
	return harness
}

// fire adopts the entry and fires it, returning the run.Spec the stubbed runner was handed.
func (h *daemonFireHarness) fire(t *testing.T, entry daemon.Entry) run.Spec {
	t.Helper()

	if _, err := h.raise(entry); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if !h.runner.called {
		t.Fatal("the firing composed no run at all")
	}
	return h.runner.spec
}

// raise is fire without the expectation that a run came of it: it adopts the entry, fires it, and
// hands back exactly what the wiring answered. A Firing the daemon REFUSES answers with an error and
// composes nothing, which is a verdict about the wiring rather than a failure of the test.
func (h *daemonFireHarness) raise(entry daemon.Entry) (schedule.Outcome, error) {
	h.wiring.adopt([]daemon.Entry{entry})
	return h.wiring.fire(context.Background(), schedule.Firing{
		ScheduleID:   "sched-1",
		ScheduleName: entry.Name,
		Prompt:       entry.Run.Prompt,
		Mode:         entry.Run.Mode,
	})
}

// entryFor is one validated schedule entry as internal/daemon's Load would hand it over: an
// existing workspace, a prompt, and the plan mode the schema defaults to.
func entryFor(t *testing.T, name string, run daemon.Action) daemon.Entry {
	t.Helper()

	if run.Workspace == "" {
		run.Workspace = t.TempDir()
	}
	if run.Prompt == "" {
		run.Prompt = "audit the tree"
	}
	if run.Mode == "" {
		run.Mode = domain.ModePlan
	}
	return daemon.Entry{Name: name, On: daemon.Trigger{Cycle: schedule.MinCycle}, Run: run}
}

// A `run: workflow:` entry's Firing hands the runner the recipe and its inputs text, read off the
// ENTRY — never the launch line the library carries as the entry's label (daemon.Entry.Spec), which
// submitted as a prompt would reach the model as a message rather than launch the recipe. The entry
// is built by hand because it has no prompt at all, which entryFor would default one into.
func TestDaemonFireRunsTheEntrysRecipe(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{})
	entry := daemon.Entry{
		Name: "weekly-audit",
		On:   daemon.Trigger{Cycle: schedule.MinCycle},
		Run: daemon.Action{
			Workflow:  daemon.WorkflowAction{Recipe: "audit", Inputs: "internal/ depth=2"},
			Workspace: t.TempDir(),
			Mode:      domain.ModePlan,
		},
	}
	harness.wiring.adopt([]daemon.Entry{entry})
	// A workflow that finished with its item not blocked: a zero Result would be a recipe that
	// "did not run", which the Firing rightly reports as failed (recipeWorkflowFailure).
	harness.runner.res = run.Result{Workflow: run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFinished, Items: 1}}

	_, err := harness.wiring.fire(context.Background(), schedule.Firing{
		ScheduleID:   "sched-1",
		ScheduleName: entry.Name,
		Prompt:       entry.Spec().Prompt,
		Mode:         entry.Run.Mode,
	})
	if err != nil {
		t.Fatalf("fire: %v", err)
	}

	spec := harness.runner.spec
	want := domain.RecipeLaunch{SkillID: "audit", Text: "internal/ depth=2"}
	if spec.Recipe == nil || *spec.Recipe != want {
		t.Errorf("run.Spec.Recipe = %+v; want the entry's recipe and inputs text %+v", spec.Recipe, want)
	}
	if spec.Prompt != "" {
		t.Errorf("run.Spec.Prompt = %q; want empty — the launch carries the inputs, not the launch-line label", spec.Prompt)
	}
}

// A scheduled recipe whose workflow did not end in usable work is a FAILED Firing, judged exactly
// as `apogee headless --recipe` judges it (recipeWorkflowFailure): the run reached an answer and
// returned no error, yet a workflow that stopped, failed or blocked on every fan-out item must reach the
// daemon's log as a failure — with the Outcome still carried as the salvage.
func TestDaemonFireFailsARecipeWorkflowThatDidNotLand(t *testing.T) {
	cases := []struct {
		name     string
		workflow run.WorkflowOutcome
		says     string
	}{
		{"every item blocked",
			run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFinished, Items: 2, Blocked: 2},
			"every item of recipe /audit's workflow wf-1 blocked (2 of 2)"},
		{"stopped",
			run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowStopped, Items: 2},
			"recipe /audit's workflow wf-1 was stopped before every item finished"},
		{"failed",
			run.WorkflowOutcome{ID: "wf-1", End: domain.WorkflowFailed},
			"recipe /audit's workflow wf-1 failed"},
		{"never ran",
			run.WorkflowOutcome{},
			"recipe /audit did not run"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			harness := newDaemonFireHarness(t, config.Options{})
			entry := daemon.Entry{
				Name: "weekly-audit",
				On:   daemon.Trigger{Cycle: schedule.MinCycle},
				Run: daemon.Action{
					Workflow:  daemon.WorkflowAction{Recipe: "audit", Inputs: "internal/"},
					Workspace: t.TempDir(),
					Mode:      domain.ModePlan,
				},
			}
			harness.wiring.adopt([]daemon.Entry{entry})
			harness.runner.res = run.Result{
				SessionID: "rec-7", FinalText: "the model's answer", Turns: 1, Workflow: tc.workflow,
			}

			out, err := harness.wiring.fire(context.Background(), schedule.Firing{
				ScheduleID:   "sched-1",
				ScheduleName: entry.Name,
				Prompt:       entry.Spec().Prompt,
				Mode:         entry.Run.Mode,
			})

			if err == nil {
				t.Fatal("fire returned no error; want the recipe-failure judgement")
			}
			want := `apogee: daemon: the "weekly-audit" schedule's firing: ` + tc.says +
				" " + partialRunSuffix("rec-7")
			if err.Error() != want {
				t.Errorf("err = %q\nwant   %q", err.Error(), want)
			}
			if out.RecordID != "rec-7" || out.FinalText != "the model's answer" {
				t.Errorf("out = %+v; want the run's Outcome carried beside the failure", out)
			}
		})
	}
}

// A prompt entry is never judged as a recipe: a Result with no workflow is its ordinary answer.
func TestDaemonFireDoesNotJudgeAPromptEntryAsARecipe(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{})
	entry := entryFor(t, "audit", daemon.Action{Prompt: "/code-audit internal/tui"})
	harness.wiring.adopt([]daemon.Entry{entry})
	harness.runner.res = run.Result{SessionID: "rec-8", FinalText: "done", Turns: 1}

	if _, err := harness.wiring.fire(context.Background(), schedule.Firing{
		ScheduleID:   "sched-1",
		ScheduleName: entry.Name,
		Prompt:       entry.Run.Prompt,
		Mode:         entry.Run.Mode,
	}); err != nil {
		t.Fatalf("fire: %v; a prompt entry has no workflow to judge", err)
	}
}

// A prompt entry launches no recipe: the Firing's prompt goes to the runner as the message it is.
func TestDaemonFireRunsAPromptEntryAsAMessage(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{})

	spec := harness.fire(t, entryFor(t, "audit", daemon.Action{Prompt: "/code-audit internal/tui"}))

	if spec.Recipe != nil || spec.Prompt != "/code-audit internal/tui" {
		t.Errorf("run.Spec = {Recipe: %+v, Prompt: %q}; want no recipe and the entry's prompt", spec.Recipe, spec.Prompt)
	}
}

// A schedule that NAMES a server is bound to that entry — its endpoint, its key source, its model —
// and not to the one the host happens to start sessions on (ADR 0055 decision 1). The two entries
// differ in every one of those three fields, so a composition that reached for the startup default
// fails on all three at once.
func TestDaemonFireBindsTheServerTheEntryNames(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		// The startup selection, flattened onto the options exactly as ApplyConfig leaves it.
		HostAlias: "startup",
		Endpoint:  "http://startup.invalid",
		APIKey:    "startup-key",
		Model:     "startup-model",
		Servers: []config.ServerEntry{
			{Name: "startup", Endpoint: "http://startup.invalid", APIKey: "startup-key", Model: "startup-model"},
			{Name: "nightly", Endpoint: "http://nightly.invalid", APIKey: "nightly-key", Model: "nightly-model"},
		},
	})

	spec := harness.fire(t, entryFor(t, "audit", daemon.Action{Server: "nightly"}))

	if got := spec.Config.Endpoint; got != harness.upstream.URL {
		t.Errorf("the firing dials %q, want the named entry's %s", got, harness.upstream.URL)
	}
	if got := spec.Config.APIKey; got != "nightly-key" {
		t.Errorf("the firing sends %q, want the named entry's key nightly-key", got)
	}
	if got := spec.Config.Model; got != "nightly-model" {
		t.Errorf("the firing runs %q, want the named entry's model nightly-model", got)
	}
}

// A schedule that names NO server binds to the same startup default a fresh session or a headless
// run on this host gets (ADR 0055 decision 1) — the selection resolution holds on options
// (config.Options.StartupEntry), so one configuration means one default whichever Driver reads it.
func TestDaemonFireFallsBackToTheStartupServer(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		HostAlias: "startup",
		Endpoint:  "http://startup.invalid",
		APIKey:    "startup-key",
		Model:     "startup-model",
		StartupEntry: config.ServerEntry{
			Name: "startup", Endpoint: "http://startup.invalid", APIKey: "startup-key", Model: "startup-model",
		},
		Servers: []config.ServerEntry{
			{Name: "startup", Endpoint: "http://startup.invalid", APIKey: "startup-key", Model: "startup-model"},
			{Name: "other", Endpoint: "http://other.invalid", APIKey: "other-key", Model: "other-model"},
		},
	})

	spec := harness.fire(t, entryFor(t, "audit", daemon.Action{}))

	if got := spec.Config.Endpoint; got != harness.upstream.URL {
		t.Errorf("the firing dials %q, want the startup default %s", got, harness.upstream.URL)
	}
	if got := spec.Config.Model; got != "startup-model" {
		t.Errorf("the firing runs %q, want the startup default's model startup-model", got)
	}
}

// Every daemon Firing runs in a scratch dir of its OWN (residuals sweep item 6, 2026-08-24). A
// daemon has no session host to mint one for it, so before this its model was offered no writable
// scratch inside the box at all and put its working files wherever else it could reach; two entries
// firing on the same minute must land in separate dirs for the same reason two sessions do. That
// the dir is named after the record it will be saved under is raise's own guarantee, pinned once
// for every Driver (TestRaiseMintsOneIDForRecordAndScratch, wire_firing_test.go); what this Driver
// owes is that each tick raises afresh rather than reusing a per-daemon dir.
func TestDaemonFireGivesEachFiringItsOwnScratchDir(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		HostAlias: "startup",
		Endpoint:  "http://startup.invalid",
		Model:     "startup-model",
		Servers:   []config.ServerEntry{{Name: "startup", Endpoint: "http://startup.invalid", Model: "startup-model"}},
	})

	first := harness.fire(t, entryFor(t, "audit", daemon.Action{}))
	second := harness.fire(t, entryFor(t, "audit", daemon.Action{}))

	if first.Config.ScratchDir == "" {
		t.Fatal("the firing was fenced no scratch dir at all")
	}
	if second.Config.ScratchDir == first.Config.ScratchDir {
		t.Errorf("two firings of the same schedule shared the scratch dir %q; each one owns its own",
			first.Config.ScratchDir)
	}
}

// A `model:` on the entry is a per-request selection, and it overlays the bound entry's own choice
// (ADR 0055 decision 2). Validation has already refused the key where that is not what it would
// mean, so the composition applies it without a second opinion.
func TestDaemonFireOverlaysTheEntrysModel(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		HostAlias: "startup",
		Endpoint:  "http://startup.invalid",
		Model:     "startup-model",
		Servers:   []config.ServerEntry{{Name: "startup", Endpoint: "http://startup.invalid", Model: "startup-model"}},
	})

	spec := harness.fire(t, entryFor(t, "audit", daemon.Action{Model: "qwen/qwen3-72b"}))

	if got := spec.Config.Model; got != "qwen/qwen3-72b" {
		t.Errorf("the firing runs %q, want the entry's overlay qwen/qwen3-72b", got)
	}
}

// A launcher-fronted server is dialled exactly as it stands: the daemon never actuates the launcher
// (ADR 0055 decision 3), so a Firing binds the model its beat saw the server serving and nothing on
// this path loads, unloads or restores a profile. Nothing is left to stub, because no actuation call site exists —
// which is the assertion the sibling test below makes structurally.
func TestDaemonFireSendsToALauncherFrontedServerAsItStands(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		HostAlias: "local",
		Endpoint:  "http://local.invalid",
		Servers: []config.ServerEntry{{
			Name:          "local",
			Endpoint:      "http://local.invalid",
			LlamaLauncher: "~/.llama-launcher/config.yaml",
			LaunchProfile: "gpt-oss-20b",
		}},
	})

	spec := harness.fire(t, entryFor(t, "audit", daemon.Action{Server: "local"}))

	if got := spec.Config.Endpoint; got != harness.upstream.URL {
		t.Errorf("the firing dials %q, want the launcher-fronted entry's endpoint as it stands", got)
	}
	// The model that server is serving — the entry names no `model:` and validation refuses one
	// here, so the Firing binds the loaded slot its beat observed rather than asking for a load.
	if got := spec.Config.Model; got != headlessBeatModel {
		t.Errorf("the firing names model %q, want the served %q its beat observed", got, headlessBeatModel)
	}
}

// ...and the same decision read off the source rather than off a run: the Firing composition names
// no launcher identifier at all. A behavioural test cannot prove an actuation that never happens,
// so the invariant is pinned where it can be — an actuation would have to reach a Launcher-shaped
// symbol, and there is none in this file.
func TestDaemonFireCompositionNamesNoLauncher(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "daemonfire.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse daemonfire.go: %v", err)
	}
	ast.Inspect(file, func(node ast.Node) bool {
		ident, isIdent := node.(*ast.Ident)
		if isIdent && strings.Contains(strings.ToLower(ident.Name), "launcher") {
			t.Errorf("daemonfire.go names %q — the daemon never actuates the launcher (ADR 0055 "+
				"decision 3), so a Firing must reach no launcher symbol at all", ident.Name)
		}
		return true
	})
}

// The mode a Firing runs in is the Schedule's, taken from the Firing the library raised rather than
// re-read off the entry or inherited from anything else (ADR 0033, decision 3). Both rungs a
// schedule may use reach the runner as themselves; the eligibility of the Auto rung was ruled on at
// validation, where the refusal could name the entry.
func TestDaemonFireRunsTheModeTheScheduleFired(t *testing.T) {
	for _, tt := range []struct {
		name string
		mode domain.Mode
	}{
		{name: "plan", mode: domain.ModePlan},
		{name: "auto", mode: domain.ModeAuto},
	} {
		t.Run(tt.name, func(t *testing.T) {
			harness := newDaemonFireHarness(t, config.Options{
				HostAlias: "startup",
				Endpoint:  "http://startup.invalid",
				Servers:   []config.ServerEntry{{Name: "startup", Endpoint: "http://startup.invalid"}},
			})

			spec := harness.fire(t, entryFor(t, "audit", daemon.Action{Mode: tt.mode}))

			if got := spec.Config.Mode; got != tt.mode {
				t.Errorf("the firing runs in mode %q, want the Schedule's %q", got, tt.mode)
			}
			if spec.Config.Confiner == nil {
				t.Error("the firing composed no Confiner — an Auto Firing must be fenced by the same " +
					"box an Auto session would be")
			}
		})
	}
}

// What the daemon's log can say about a Firing comes back on the Outcome and nowhere else: the
// library is runner-agnostic (ADR 0033), so the answer, the record id and the counts have to be
// mapped out of the run.Result here or they are lost.
func TestDaemonFireReportsWhatTheRunDid(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		HostAlias: "startup",
		Endpoint:  "http://startup.invalid",
		Servers:   []config.ServerEntry{{Name: "startup", Endpoint: "http://startup.invalid"}},
	})
	harness.runner.res = run.Result{
		SessionID: "rec-42",
		Title:     "nightly audit — 03:00",
		FinalText: "three findings",
		Turns:     7,
		Denied:    2,
		Usage:     run.Usage{TotalTokens: 30000},
		SubAgents: []run.SubAgentUsage{
			{Task: "read the tree", Usage: run.Usage{TotalTokens: 8000}},
			{Task: "read the tests", Usage: run.Usage{TotalTokens: 3984}},
		},
	}

	entry := entryFor(t, "audit", daemon.Action{})
	harness.wiring.adopt([]daemon.Entry{entry})
	out, err := harness.wiring.fire(context.Background(), schedule.Firing{
		ScheduleID:   "sched-1",
		ScheduleName: entry.Name,
		Prompt:       entry.Run.Prompt,
		Mode:         entry.Run.Mode,
	})
	if err != nil {
		t.Fatalf("fire: %v", err)
	}

	want := schedule.Outcome{
		RecordID:  "rec-42",
		Title:     "nightly audit — 03:00",
		FinalText: "three findings",
		Turns:     7,
		Denied:    2,
		// Nothing wrong with the context files of a run whose report is empty: the field crosses
		// because the Outcome is one shape for every Driver (firingOutcome), and the daemon log
		// never renders it — the anomalies it would carry are logged as they happen instead.
		ContextAnomalies: nil,
		// The whole Firing's spend, the run's own plus both delegations' — the sum /sessions
		// shows — and the delegations as a COUNT, which is all the report line says of them.
		TotalTokens: 41984,
		SubAgents:   2,
		// A run that recorded no write changed nothing and has nothing to revert: the list stays
		// nil and no verb is offered, which is exactly what the daemon's log prints for it.
		Wrote:       nil,
		UndoCommand: "",
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("the firing reports %+v, want the run's own %+v", out, want)
	}
}

// A faulted final Turn crosses onto the Outcome as DATA beside the answer. The Firing RETURNED —
// the Exchange reached its boundary — so fire raises no error and the library will report it
// completed; these two fields are then the only thing that tells the daemon's log that the text it
// is carrying is the run's LAST WORDS rather than its answer to the prompt.
func TestDaemonFireReportsAnAbandonedFinalTurn(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		HostAlias: "startup",
		Endpoint:  "http://startup.invalid",
		Servers:   []config.ServerEntry{{Name: "startup", Endpoint: "http://startup.invalid"}},
	})
	harness.runner.res = run.Result{
		SessionID: "rec-42",
		FinalText: "half a thought",
		Turns:     3,
		Faulted:   true,
		Fault:     "upstream returned an empty reply",
	}

	entry := entryFor(t, "audit", daemon.Action{})
	harness.wiring.adopt([]daemon.Entry{entry})
	out, err := harness.wiring.fire(context.Background(), schedule.Firing{
		ScheduleID:   "sched-1",
		ScheduleName: entry.Name,
		Prompt:       entry.Run.Prompt,
		Mode:         entry.Run.Mode,
	})

	if err != nil {
		t.Fatalf("fire: %v — a faulted run reached its boundary, so the Firing itself did not fail", err)
	}
	if !out.Faulted || out.Fault != "upstream returned an empty reply" {
		t.Errorf("the firing reports Faulted=%v, Fault=%q; want the run's own true, %q",
			out.Faulted, out.Fault, "upstream returned an empty reply")
	}
}

// The Schedule identity is stamped onto the record so a schedule's runs read chronologically under
// its name in /sessions (ADR 0034), and the entry's own workspace — not the daemon's working
// directory — is where the run happens.
func TestDaemonFireRunsInTheEntrysWorkspace(t *testing.T) {
	workspace := t.TempDir()
	harness := newDaemonFireHarness(t, config.Options{
		HostAlias: "startup",
		Endpoint:  "http://startup.invalid",
		Servers:   []config.ServerEntry{{Name: "startup", Endpoint: "http://startup.invalid"}},
	})

	spec := harness.fire(t, entryFor(t, "audit", daemon.Action{Workspace: workspace}))

	if got := spec.Config.WorkspaceDir; got != workspace {
		t.Errorf("the firing runs in %q, want the entry's workspace %q", got, workspace)
	}
	if spec.ScheduleName != "audit" || spec.ScheduleID != "sched-1" {
		t.Errorf("the run is stamped %q/%q, want the Schedule identity audit/sched-1",
			spec.ScheduleID, spec.ScheduleName)
	}
	if spec.Store == nil {
		t.Error("the firing saves nothing — a Firing's deliverable is its record in the shared store")
	}
}

// The `api-key-cmd:` exec fence is judged per Firing, against the FIRING's workspace: the daemon
// holds one rootless resolver across every Schedule it fires, so the root that fences a key command
// is the workspace the entry names, not any root the resolver was built with. A Firing whose
// workspace holds the program is refused before the run composes — and stays refused once a
// sibling Firing in another workspace has resolved the same command, memo or no memo.
func TestDaemonFireFencesTheKeyCommandInTheEntrysWorkspace(t *testing.T) {
	fenced := t.TempDir()
	planted := plantKeyCommand(t, filepath.Join(fenced, "node_modules", ".bin"), "getkey")
	harness := newDaemonFireHarness(t, config.Options{
		HostAlias: "startup",
		Endpoint:  "http://startup.invalid",
		Servers: []config.ServerEntry{
			{Name: "startup", Endpoint: "http://startup.invalid"},
			{Name: "nightly", Endpoint: "http://nightly.invalid", APIKeyCmd: keyCommandAt(planted, "sk-planted")},
		},
	})

	_, err := harness.raise(entryFor(t, "inside", daemon.Action{Server: "nightly", Workspace: fenced}))
	if err == nil {
		t.Fatal("a Firing whose workspace holds the key command composed a run, want a refusal")
	}
	for _, want := range []string{`server "nightly"`, "api-key-cmd", "refusing to run", "resolves inside"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal never says %q:\n%s", want, err)
		}
	}
	if harness.runner.called {
		t.Error("the refused Firing still reached the runner")
	}

	spec := harness.fire(t, entryFor(t, "outside", daemon.Action{Server: "nightly", Workspace: t.TempDir()}))
	if got := spec.Config.APIKey; got != "sk-planted" {
		t.Errorf("a sibling Firing in a workspace elsewhere sends %q, want the command's sk-planted", got)
	}

	_, err = harness.raise(entryFor(t, "inside", daemon.Action{Server: "nightly", Workspace: fenced}))
	if err == nil || !strings.Contains(err.Error(), "refusing to run") {
		t.Fatalf("with the key memoised the fenced Firing answered %v, want the refusal all the same", err)
	}
}

// plantKeyCommand plants THIS test binary at dir/name and returns its absolute path — a runnable
// `api-key-cmd:` program sitting wherever the caller puts it, the twin of internal/config's own.
// keyCommandFor always names os.Executable(), which never sits in a workspace, so a fence test
// needs the binary INSIDE one. A hard link first (the file itself under a new path, nothing opened
// for writing — see internal/config's plantKeyCommand for the ETXTBSY reason), a copy only where
// the link fails. On Windows it is always a copy: a hard link to the running test binary is that
// image, which Windows refuses to delete while it runs, so the TempDir cleanup fails on it — and
// ETXTBSY, the link's reason, is a Linux one.
func plantKeyCommand(t *testing.T, dir, name string) string {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("making the planted command's directory: %v", err)
	}
	path := filepath.Join(dir, name)
	if runtime.GOOS != "windows" {
		if err := os.Link(exe, path); err == nil {
			return path
		}
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatalf("reading this test binary: %v", err)
	}
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatalf("planting the key command: %v", err)
	}
	return path
}

// keyCommandAt is keyCommandFor for a planted copy of this binary: the same fixture invocation,
// quoted the same way, with the program wherever the caller planted it.
func keyCommandAt(program, key string) string {
	return "'" + program + "' -test.run=^TestAPIKeyCommandFixture$ " + keyFixtureMarker + key
}

// A tick whose entry has since left the adopted set is reported rather than fired: the daemon's
// Firing composition resolves the file's half of `run:` by name, and a name it cannot resolve has
// no workspace, no server and no instruction to run.
func TestDaemonFireRefusesAnUnadoptedSchedule(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		HostAlias: "startup",
		Endpoint:  "http://startup.invalid",
		Servers:   []config.ServerEntry{{Name: "startup", Endpoint: "http://startup.invalid"}},
	})

	_, err := harness.wiring.fire(context.Background(), schedule.Firing{
		ScheduleName: "gone",
		Prompt:       "audit the tree",
		Mode:         domain.ModePlan,
	})

	if err == nil {
		t.Fatal("fire returned nil for a schedule no entry is adopted under; want the refusal")
	}
	if harness.runner.called {
		t.Error("the firing reached the runner with no entry behind it")
	}
}

// A Firing whose bound server answered NOTHING is refused before a prompt is sent — and only that
// one: a server that answered anything at all keeps today's proceed-and-degrade, because a 401, a
// 500 and a 429 are answers this Driver has no standing to judge while nobody is watching. The
// sentence is the one all three Drivers compose through notice.ServerOffline, so a Firing words the
// refusal exactly as a session does; this pin spells that wording out, which is what a change to it
// has to get past.
//
// The nightly server is a scripted upstream per row, beaten for real, so each row dictates what
// that server answers its model-list probe with — or closes it, so the dial is refused. The refused
// dial's sentence is pinned as its stem (the endpoint) plus the dial's own last words as the OS
// words them (refusedDialTail), since the address in between is the kernel's; the zero Beat — nothing observed and nothing to say — is a
// verdict no listener can produce and is pinned where the gate is, on raise's own beat seam
// (TestRaiseRefusesWhenOffline, wire_firing_test.go).
func TestDaemonFireRefusesOnlyAServerThatAnsweredNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		// discovery is what the nightly server advertises to the beat.
		discovery stubllm.Discovery
		// offline closes the server before the Firing, so its beat is a refused dial.
		offline bool
		// refuses says the Firing must be refused; false says this server must let it run.
		refuses bool
	}{
		{
			name:      "a refused dial says why",
			discovery: stubllm.Discovery{Models: []stubllm.DiscoveredModel{{ID: "nightly-model"}}},
			offline:   true,
			refuses:   true,
		},
		{
			// A throttled model list ANSWERED: the box is there and merely would not answer this
			// question now (internal/heartbeat). Refusing over it would turn a rate limit into a
			// silent gap in the schedule's record.
			name:      "a throttled model list runs",
			discovery: stubllm.Discovery{Status: 429, Body: "slow down"},
		},
		{
			// A completions-only endpoint serves no model list at all and answers the completion
			// anyway — the beat is unreachable, not absent.
			name:      "a server with no model list runs",
			discovery: stubllm.Discovery{Status: 404, Body: "no such route"},
		},
		{
			name:      "a healthy server runs",
			discovery: stubllm.Discovery{Models: []stubllm.DiscoveredModel{{ID: "nightly-model"}}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := stubllm.New(t, stubllm.Script{Discovery: tc.discovery})
			harness := newDaemonFireHarnessOn(t, config.Options{
				HostAlias: "startup",
				Endpoint:  "http://startup.invalid",
				Servers: []config.ServerEntry{
					{Name: "startup", Endpoint: "http://startup.invalid"},
					{Name: "nightly", Endpoint: "http://nightly.invalid", Model: "nightly-model"},
				},
			}, upstream)
			if tc.offline {
				upstream.Close()
			}

			out, err := harness.raise(entryFor(t, "audit", daemon.Action{Server: "nightly"}))

			if !tc.refuses {
				if err != nil {
					t.Fatalf("fire: %v; a server that ANSWERED must run the firing as before", err)
				}
				if !harness.runner.called {
					t.Error("the firing composed no run at all")
				}
				return
			}
			if err == nil {
				t.Fatal("fire returned nil for a server that answered nothing; want the refusal")
			}
			stem := notice.ServerOffline(upstream.URL, "") + ": "
			if got := err.Error(); !strings.HasPrefix(got, stem) || !strings.HasSuffix(got, refusedDialTail()) {
				t.Errorf("the refusal reads %q; want the TUI's own sentence — %q, then the refused dial's words …%q",
					got, stem, refusedDialTail())
			}
			// Nothing was sent, so nothing was spent and no record was written — the whole point of
			// gating before the run rather than reporting after it.
			if harness.runner.called {
				t.Error("the refused firing still reached the runner")
			}
			// No Outcome at all, and so never Faulted: internal/schedule reserves Faulted for a run
			// that RETURNED with its Exchange at a boundary, and a run with no Turn has none. The
			// error alone is what the library renders, through its EventFailed line.
			if !reflect.DeepEqual(out, schedule.Outcome{}) {
				t.Errorf("the refused firing recorded %+v; want no Outcome at all", out)
			}
		})
	}
}

// The daemon sweeps the stale scratch dirs its own Firings left behind, once at startup — the
// daemon twin of TestHeadlessRunGetsItsOwnScratchDirAndSweepsStaleOnes (headless_test.go). A host
// driven only by a daemon never passes the TUI's boot sweep (wire.go), so a Firing's dir would
// otherwise accumulate one per run forever. The claim is about the START, so the stale dir is
// planted before the wiring is built and asserted gone the moment it is — no Firing involved.
func TestDaemonStartupSweepsStaleScratchDirs(t *testing.T) {
	configDir := t.TempDir()
	roots, err := resolveRoots(configDir, "")
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stale := filepath.Join(roots.scratch, "2026-01-01T00-00-00-stale")
	if err := os.MkdirAll(stale, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	aged := time.Now().Add(-scratchMaxAge - time.Hour)
	if err := os.Chtimes(stale, aged, aged); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	newDaemonFireHarness(t, config.Options{ConfigDir: configDir})

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a stale scratch dir survived the daemon's startup (stat err = %v); a host driven "+
			"only by a daemon never passes the TUI's boot sweep", err)
	}
}

// TestDaemonStartupSweepsStaleSnapshotDirs is the scratch test's twin for the undo stores (ADR
// 0074): every Firing opens a snapshot store of its own and a host that only ever runs daemons
// never passes the TUI's boot, so the sweep that reclaims the stores earlier Firings left behind
// has to run at the daemon's startup — before this it ran nowhere on such a host. The stale store
// is backdated past the age rule alone; that one firing is enough for the claim, which is that the
// sweep RUNS.
func TestDaemonStartupSweepsStaleSnapshotDirs(t *testing.T) {
	configDir := t.TempDir()
	roots, err := resolveRoots(configDir, "")
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stale := snapshotDirAt(t, roots.snapshots, "stale", time.Now().Add(-scratchMaxAge-time.Hour))

	newDaemonFireHarness(t, config.Options{ConfigDir: configDir})

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("a stale snapshot store survived the daemon's startup (stat err = %v); a host driven "+
			"only by a daemon never passes the TUI's boot sweep", err)
	}
}

// ----------------------------------------------------------------------------
// What a Firing narrates
// ----------------------------------------------------------------------------

// The composition's own notices reach the daemon log. A Firing that binds a model its server never
// advertised is the case that matters: the run proceeds, so nothing else says so, and before this
// the line was composed and thrown away — leaving a supervisor's journal with no record that the
// nightly job has been prompting an id the box does not list. The wanted sentence comes from
// hintNotice itself rather than a hand-typed copy, for the reason the headless twin reads it off
// notice.ContextFileNotices: the point of one composer is that the Drivers cannot drift.
func TestDaemonFireLogsTheCompositionsNotices(t *testing.T) {
	// A server that advertises one model and reports a launch window, bound under ANOTHER model's
	// name: discovery trusts the configured id as it stands (provider.HintTrusted), which is the
	// grade the hint is composed from.
	upstream := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "served-model"}},
		Props:  &stubllm.Props{NCtx: 131072},
	}})
	harness := newDaemonFireHarnessOn(t, config.Options{
		Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid", APIKey: "k", Model: "my-alias"}},
	}, upstream)

	harness.fire(t, entryFor(t, "nightly", daemon.Action{Server: "box"}))

	// Unpinned, so the bound window is the one the beat observed — a Firing binds the pin, else the
	// observation (wire_firing.go; ADR 0024 decision 6, amended 2026-10-08) — and the hint names it.
	want := hintNotice("my-alias", provider.HintTrusted, 131072, 131072)
	if want == "" {
		t.Fatal("the fixture composes no hint at all; it no longer covers the unadvertised-model case")
	}
	if !strings.Contains(harness.logged.String(), want) {
		t.Errorf("the daemon log is missing the composition's notice %q; it holds:\n%s", want, harness.logged.String())
	}
}

// An unpinned daemon Firing whose server names no window SAYS its context window is unknown — once
// per process. With no window bound there is no system share either, so the oversize warning that
// would otherwise catch the same trouble can never fire on this path (internal/domain/contextfile.go
// gates it on that share); without this line a nightly schedule runs forever with the Budget
// inactive and nothing in the journal saying so. A server that advertises a window gets that window
// bound (ADR 0024 decision 6, amended 2026-10-08) and nothing is said.
//
// The latch is the second half, shaped on TestDaemonFireWarnsOnceOnUnconfinedAuto: the sentence
// reports a standing fact about the daemon's configuration rather than anything a tick did, so
// repeating it every tick is how a journal becomes unreadable.
func TestDaemonFireSaysOnceWhenTheContextWindowIsUnknown(t *testing.T) {
	t.Run("two firings say it exactly once", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		entry := entryFor(t, "nightly", daemon.Action{Server: "box"})

		harness.fire(t, entry)
		harness.fire(t, entry)

		if got := strings.Count(harness.logged.String(), notice.WindowUnknown); got != 1 {
			t.Errorf("the unknown-window line was logged %d times over two firings, want exactly 1; "+
				"the log holds:\n%s", got, harness.logged.String())
		}
	})

	t.Run("a server that advertises a window never says it", func(t *testing.T) {
		upstream := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
			Models: []stubllm.DiscoveredModel{{ID: headlessBeatModel}},
			Props:  &stubllm.Props{NCtx: 131072},
		}})
		harness := newDaemonFireHarnessOn(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid", Model: headlessBeatModel}},
		}, upstream)

		harness.fire(t, entryFor(t, "nightly", daemon.Action{Server: "box"}))

		if strings.Contains(harness.logged.String(), notice.WindowUnknown) {
			t.Errorf("a Firing whose server advertised a window said the window is unknown; the log holds:\n%s",
				harness.logged.String())
		}
		if got := harness.runner.spec.Config.Context.MaxContextTokens; got != 131072 {
			t.Errorf("the firing runs at Context.MaxContextTokens = %d, want the advertised 131072 — an "+
				"unpinned Firing binds the window its beat observed", got)
		}
	})

	t.Run("an entry that pins a window never says it", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{
				Name: "box", Endpoint: "http://box.invalid", ContextWindow: config.TokenCount(32768),
			}},
		})

		harness.fire(t, entryFor(t, "nightly", daemon.Action{Server: "box"}))

		if strings.Contains(harness.logged.String(), notice.WindowUnknown) {
			t.Errorf("a Firing bound to a pinned window said the window is unknown; the log holds:\n%s",
				harness.logged.String())
		}
	})
}

// A Firing logs what its run found WRONG with the workspace's context files and nothing else. The
// plain record of what loaded stays off the daemon log by ratified call — a journal is read for
// trouble, and one line per tick naming every file that loaded as expected buries the ticks worth
// looking at.
func TestDaemonFireLogsContextFileAnomaliesAlone(t *testing.T) {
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

	t.Run("the anomalies are logged and the loaded line is not", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		harness.runner.res = run.Result{SessionID: "s-1", Turns: 1, ContextFiles: report}

		harness.fire(t, entryFor(t, "nightly", daemon.Action{Server: "box"}))

		composed := notice.ContextFileNotices(report)
		if len(composed) != 3 {
			t.Fatalf("the composer yielded %d notices, want 3 — the fixture no longer covers all three kinds", len(composed))
		}
		logged := harness.logged.String()
		for _, n := range composed {
			switch {
			case n.Anomaly && !strings.Contains(logged, n.Text):
				t.Errorf("the daemon log is missing the anomaly %q; it holds:\n%s", n.Text, logged)
			case !n.Anomaly && strings.Contains(logged, n.Text):
				t.Errorf("the plain loaded-files line %q reached the daemon log; it is stderr's and the "+
					"transcript's, never this journal's", n.Text)
			}
		}
	})

	t.Run("a clean run says nothing at all", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		harness.runner.res = run.Result{SessionID: "s-2", Turns: 1}

		harness.fire(t, entryFor(t, "nightly", daemon.Action{Server: "box"}))

		// What is asserted is the absence of the two lines this test is about, not an empty log:
		// the fixture pins no `context-window:`, so the journal legitimately carries the
		// unknown-window sentence (TestDaemonFireSaysOnceWhenTheContextWindowIsUnknown).
		logged := harness.logged.String()
		if strings.Contains(logged, "context:") || strings.Contains(logged, "standing system content") {
			t.Errorf("a firing whose run loaded no context files still narrated them:\n%s", logged)
		}
		if strings.Contains(logged, "file(s) this run") {
			t.Errorf("a firing that wrote no files still narrated a written-files block:\n%s", logged)
		}
	})

	// A failure that still produced a Result is narrated exactly as an answer is: run.Once fills
	// what it salvaged before it stopped, so the anomaly it found and the write it landed are both
	// on that Result and both belong on the journal — beside the salvaged record's id, which is
	// what lets a supervisor open the interrupted run. The report is this subtest's OWN, smaller
	// than the fixture above: that one is pinned at three notices, and a second reader would tie
	// two unrelated assertions to the same shape.
	t.Run("a failure that still produced a result narrates both", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		harness.runner.res = run.Result{
			SessionID: "s-3",
			Turns:     2,
			Wrote:     []string{"/ws/half.go"},
			ContextFiles: domain.ContextFilesReport{
				Files: []domain.ContextFileNote{{Name: "BROKEN.md", Err: "permission denied"}},
			},
		}
		harness.runner.err = errors.New("the model stopped mid-edit")

		_, err := harness.raise(entryFor(t, "nightly", daemon.Action{Server: "box"}))
		if err == nil {
			t.Fatal("the failed firing reported no error")
		}
		if want := "(partial run saved as s-3)"; !strings.Contains(err.Error(), want) {
			t.Errorf("the failed firing answered %q, want it wrapped with %q so the salvaged record "+
				"can be opened rather than guessed at", err, want)
		}

		logged := harness.logged.String()
		if want := "context: BROKEN.md unreadable — permission denied"; !strings.Contains(logged, want) {
			t.Errorf("the failed firing's context anomaly %q never reached the daemon log; it holds:\n%s", want, logged)
		}
		if !strings.Contains(logged, "changed — 1 file(s) this run:") {
			t.Errorf("the failed firing's written-files block never reached the daemon log; it holds:\n%s", logged)
		}
	})

	// The OTHER failure shape: a run that stopped before it produced anything at all. Its report is
	// empty and its write list nil, so neither composer yields a line; every Outcome field maps off
	// that zero Result, so the Outcome is its own zero value; and with no record id there is no
	// partial run to name, so the runner's error comes back exactly as it was raised. "Narrates
	// nothing" is about the two RESULT narrations — the journal still carries what the COMPOSITION
	// said before the run, which no Result reaches (TestDaemonFireLogsTheCompositionsNotices).
	t.Run("a failure with a zero result narrates nothing", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		wantErr := errors.New("the run never started")
		harness.runner.err = wantErr

		out, err := harness.raise(entryFor(t, "nightly", daemon.Action{Server: "box"}))
		if err != wantErr {
			t.Fatalf("the failed firing answered %v, want the runner's own error returned unwrapped — "+
				"a run that saved no record has no partial to name", err)
		}
		if !reflect.DeepEqual(out, schedule.Outcome{}) {
			t.Errorf("a firing whose run produced nothing reported %+v, want the zero Outcome", out)
		}

		logged := harness.logged.String()
		if strings.Contains(logged, "context:") || strings.Contains(logged, "standing system content") {
			t.Errorf("a firing whose run produced no report still narrated its context files:\n%s", logged)
		}
		if strings.Contains(logged, "changed — ") {
			t.Errorf("a firing whose run produced no report still narrated a written-files block:\n%s", logged)
		}
	})
}

// An `auto:` schedule's deliverable IS the state of the workspace afterwards, and the daemon's log
// is the only place a supervisor sees what moved: the same block runHeadless prints on stderr, in
// the same wording, because both Drivers compose it once (writtenFilesLines, headless.go). The
// revert that follows the block is its own line, with its own test (undo_test.go).
func TestDaemonFireLogsTheFilesTheFiringWrote(t *testing.T) {
	t.Run("the header and one indented path per entry reach the log", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		harness.runner.res = run.Result{
			SessionID: "s-1", Turns: 1, Wrote: []string{"/ws/new.go", "/ws/old.go"},
		}

		harness.fire(t, entryFor(t, "nightly", daemon.Action{Server: "box"}))

		logged := harness.logged.String()
		for _, want := range writtenFilesLines(harness.runner.res.Wrote) {
			if !strings.Contains(logged, want+"\n") {
				t.Errorf("the daemon log is missing the line %q; it holds:\n%s", want, logged)
			}
		}
		if !strings.Contains(logged, "changed — 2 file(s) this run:") {
			t.Errorf("the composed header is not the one the log carries:\n%s", logged)
		}
	})

	t.Run("a firing that recorded no write logs nothing", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		harness.runner.res = run.Result{SessionID: "s-2", Turns: 1}

		harness.fire(t, entryFor(t, "nightly", daemon.Action{Server: "box"}))

		if logged := harness.logged.String(); strings.Contains(logged, "changed — ") {
			t.Errorf("a firing that wrote nothing still announced a change:\n%s", logged)
		}
	})

	// A Firing that stopped halfway is exactly the one whose partial writes a supervisor has to
	// know about, so the block is logged on the failure path too — beside the Outcome, not instead
	// of it.
	t.Run("a failed firing still reports what it changed", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		harness.runner.res = run.Result{SessionID: "s-3", Turns: 2, Wrote: []string{"/ws/half.go"}}
		harness.runner.err = errors.New("the model stopped mid-edit")

		if _, err := harness.raise(entryFor(t, "nightly", daemon.Action{Server: "box"})); err == nil {
			t.Fatal("the failed firing reported no error")
		}

		if logged := harness.logged.String(); !strings.Contains(logged, "  /ws/half.go\n") {
			t.Errorf("the failed firing's write went unreported:\n%s", logged)
		}
	})
}

// `confine-to-workspace: false` is the one blanket loosen in the system (ADR 0012), so an Auto
// Firing running under it says so on the daemon's log — in the launch path's own words, because a
// user who met that wording at a launch must not meet a softer one here. It is said ONCE per daemon
// process: the sentence is about the host's posture, which no tick changes, and a nightly Auto
// schedule that repeated it every tick would bury the ticks a supervisor reads this journal for.
func TestDaemonFireWarnsOnceOnUnconfinedAuto(t *testing.T) {
	t.Run("two auto firings warn exactly once", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			ConfineToWorkspace: false,
			Servers:            []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})
		entry := entryFor(t, "nightly", daemon.Action{Server: "box", Mode: domain.ModeAuto})

		harness.fire(t, entry)
		harness.fire(t, entry)

		if got := strings.Count(harness.logged.String(), unconfinedAutoWarning); got != 1 {
			t.Errorf("the unconfined-auto warning was logged %d times over two firings, want exactly 1; "+
				"the log holds:\n%s", got, harness.logged.String())
		}
	})

	t.Run("a plan firing never warns", func(t *testing.T) {
		harness := newDaemonFireHarness(t, config.Options{
			ConfineToWorkspace: false,
			Servers:            []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
		})

		harness.fire(t, entryFor(t, "nightly", daemon.Action{Server: "box", Mode: domain.ModePlan}))

		if strings.Contains(harness.logged.String(), unconfinedAutoWarning) {
			t.Errorf("a plan firing said Auto's unconfined warning; the log holds:\n%s", harness.logged.String())
		}
	})
}

// The label-walk pre-warm is latched per WORKSPACE, not per process: two schedules bound to two
// trees each have a first confined command that would otherwise stall on the walk, while a second
// Firing of the same tree has nothing left to warm.
//
// What is asserted is the LATCH, never "the pre-warm ran": platform.PrewarmLabelWalk is an empty
// function off Windows (internal/platform/prewarm_other.go), so on this suite's hosts the call
// emits nothing to read back. The gate's own truth table is TestShouldPrewarmLabelWalk's
// (wire_boot_test.go); the verdict is re-read here only to prove the fixture still reaches the
// latch at all.
func TestDaemonFirePrewarmsEachWorkspaceOnce(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		ConfineToWorkspace: true,
		Servers:            []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
	})
	if !shouldPrewarmLabelWalk(domain.ModeAuto, true, harness.wiring.confiner.Capabilities().FSWrite) {
		t.Fatal("the fixture's confined auto firing does not open the pre-warm gate at all; " +
			"the fake confiner no longer reports FSWrite")
	}

	first := entryFor(t, "nightly", daemon.Action{Server: "box", Mode: domain.ModeAuto})
	harness.fire(t, first)
	harness.fire(t, first)

	if got := len(harness.wiring.prewarmed); got != 1 {
		t.Errorf("two firings of one workspace latched %d pre-warms, want 1", got)
	}

	second := entryFor(t, "weekly", daemon.Action{Server: "box", Mode: domain.ModeAuto})
	if second.Run.Workspace == first.Run.Workspace {
		t.Fatal("the two entries share a workspace; the second-tree half of this test proves nothing")
	}
	harness.fire(t, second)

	if got := len(harness.wiring.prewarmed); got != 2 {
		t.Errorf("a firing of a second workspace left %d pre-warms latched, want 2", got)
	}
}

// The Schedule a Firing belongs to rides every payload its Reactions are handed. That is the whole
// reason a Runner is composed per FIRING rather than per daemon: two adopted schedules fire the
// same `reactions:` list, and a script that could not tell them apart could not act on either.
func TestDaemonFireStampsTheScheduleOnItsHookPayload(t *testing.T) {
	requireHookShell(t)

	marker := filepath.Join(t.TempDir(), "fired.json")
	harness := newDaemonFireHarness(t, config.Options{
		Endpoint: "http://box.invalid",
		Reactions: []domain.Reaction{{
			ID:      "record",
			Origin:  domain.OriginUser,
			Class:   domain.ClassObserve,
			On:      []reactions.Event{reactions.ExchangeFinished},
			Handler: domain.ArgvHandler{Argv: []string{"sh", "-c", `cat > "$0"`, marker}},
			Timeout: 10 * time.Second,
		}},
	})
	harness.runner.emit = func(sink domain.EventSink) {
		sink.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	}

	harness.fire(t, entryFor(t, "audit", daemon.Action{}))

	payload := readHookPayload(t, marker)
	if payload.Schedule == nil {
		t.Fatal("the payload carries no schedule block; a daemon Firing always belongs to one")
	}
	if payload.Schedule.ID != "sched-1" || payload.Schedule.Name != "audit" {
		t.Errorf("the payload names the Schedule (%q, %q), want the Firing's (%q, %q)",
			payload.Schedule.ID, payload.Schedule.Name, "sched-1", "audit")
	}
}

// A Reaction's trouble reaches the daemon log — this Driver's whole user interface (ADR 0034
// decision 10) — as ONE line, escape-stripped, with whatever the script said quoted literally. The
// `%` in the tail is the point: the reporter goes through daemonLogWriter, which takes the line as
// DATA, so a percent sign in someone else's stderr is a percent sign rather than a format verb
// eating the rest of the sentence.
func TestDaemonFireLogsAFailingHookAsOneSanitisedLine(t *testing.T) {
	requireHookShell(t)

	harness := newDaemonFireHarness(t, config.Options{
		Endpoint: "http://box.invalid",
		Reactions: []domain.Reaction{{
			ID:      "record",
			Origin:  domain.OriginUser,
			Class:   domain.ClassObserve,
			On:      []reactions.Event{reactions.ExchangeFinished},
			Handler: domain.ArgvHandler{Argv: []string{"sh", "-c", "printf 'boom 100%% done\\n' >&2; exit 1"}},
			Timeout: 10 * time.Second,
		}},
	})
	harness.runner.emit = func(sink domain.EventSink) {
		sink.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	}

	harness.fire(t, entryFor(t, "audit", daemon.Action{}))

	const want = "reaction record (exchange-finished): exit 1: boom 100% done"
	var found int
	for _, line := range strings.Split(harness.logged.String(), "\n") {
		if strings.Contains(line, want) {
			found++
		}
	}
	if found != 1 {
		t.Errorf("the daemon log carries the failure line %d times, want exactly one:\n%s",
			found, harness.logged.String())
	}
}

// daemonStatsFire fires one daemon Firing whose run emits a single upstream attempt, under a home
// whose `server-stats:` is on, and returns the home the recorder files under.
func daemonStatsFire(t *testing.T) string {
	t.Helper()

	harness := newDaemonFireHarness(t, config.Options{Endpoint: "http://box.invalid", ServerStats: true})
	harness.runner.emit = func(sink domain.EventSink) {
		sink.Emit(domain.UpstreamAttemptEvent{
			Server:   "box",
			Endpoint: "http://box.invalid",
			Model:    "m",
			Outcome:  "ok",
		})
	}
	harness.fire(t, entryFor(t, "audit", daemon.Action{}))
	return harness.wiring.opts.ConfigDir
}

// A daemon Firing records its upstream attempts in the home's server-stats.jsonl, exactly as a
// headless run's and a session's do (ADR 0085) — the Driver parity the daemon once lacked.
func TestDaemonFireRecordsServerStats(t *testing.T) {
	lines := statsLines(t, daemonStatsFire(t))
	if len(lines) != 1 {
		t.Fatalf("the stats file holds %d lines; the Firing made one attempt: %v", len(lines), lines)
	}
	if lines[0]["server"] != "box" || lines[0]["outcome"] != "ok" {
		t.Errorf("the recorded line is %v; want the Firing's attempt on box, outcome ok", lines[0])
	}
}

// writeDaemonProjectConfig writes body as the Project config of workspace, a folder that is its own
// Project root.
func writeDaemonProjectConfig(t *testing.T, workspace, body string) {
	t.Helper()

	path := config.ProjectFilePath(workspace)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create the project's .apogee: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write the project config: %v", err)
	}
}

// Each Firing runs with its OWN workspace's Project config layered over the daemon's startup
// resolution (ADR 0096): two schedules rooted in two workspaces, fired by one daemon, each hand
// their run the context-file names their own project file states — never the other's, and never
// one left behind on the shared options by the Firing before.
func TestDaemonFiringTakesItsWorkspacesProjectLayer(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
	})
	alpha := entryFor(t, "alpha", daemon.Action{Server: "box"})
	writeDaemonProjectConfig(t, alpha.Run.Workspace, "context-files:\n  names: [ALPHA.md]\n")
	beta := entryFor(t, "beta", daemon.Action{Server: "box"})
	writeDaemonProjectConfig(t, beta.Run.Workspace, "context-files:\n  names: [BETA.md]\n")

	alphaFiles := harness.fire(t, alpha).Config.ContextFiles
	betaFiles := harness.fire(t, beta).Config.ContextFiles
	alphaAgain := harness.fire(t, alpha).Config.ContextFiles

	if want := []string{"ALPHA.md"}; !reflect.DeepEqual(alphaFiles, want) {
		t.Errorf("the alpha firing ran with context files %v, want its own project's %v", alphaFiles, want)
	}
	if want := []string{"BETA.md"}; !reflect.DeepEqual(betaFiles, want) {
		t.Errorf("the beta firing ran with context files %v, want its own project's %v", betaFiles, want)
	}
	if !reflect.DeepEqual(alphaAgain, alphaFiles) {
		t.Errorf("alpha fired after beta ran with context files %v, want %v; a layer leaked between firings",
			alphaAgain, alphaFiles)
	}
	if harness.wiring.opts.ContextFiles != nil {
		t.Errorf("the daemon's own options now carry context files %v; a firing wrote its layer into them",
			harness.wiring.opts.ContextFiles)
	}
}

// A Firing's options name the Firing's own config source even where its workspace holds no
// .apogee/config.yaml: the overlay takes no layer and answers the daemon's startup resolution, and
// that answer still records the Firing's Files, so a reader of opts.Files finds the workspace's
// Project root rather than the daemon's global-only source.
func TestDaemonFiringFilesNameTheRootWithNoProjectLayer(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
	})
	workspace := t.TempDir()
	firing := config.ResolveFiles(harness.wiring.opts.ConfigDir, workspace, false, func(string) {})
	if firing.ProjectRoot() == "" {
		t.Fatalf("the fixture workspace %s resolved no Project root", workspace)
	}

	opts := harness.wiring.firingOptions(firing)

	if opts.Files != firing {
		t.Errorf("the Firing's options record the source %+v, want the Firing's own %+v", opts.Files, firing)
	}
	if got := opts.Files.ProjectRoot(); got != firing.ProjectRoot() {
		t.Errorf("the Firing's options name the Project root %q, want %q", got, firing.ProjectRoot())
	}
	if harness.wiring.opts.Files == firing {
		t.Error("the daemon's own options now record the Firing's source; the overlay wrote into them")
	}
}

// A Firing reads its Project config as it stands at that Firing, so an edit to the project file
// reaches the next tick without a daemon restart — only config.yaml is read once (ADR 0055).
func TestDaemonFiringReadsItsProjectLayerFresh(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
	})
	entry := entryFor(t, "nightly", daemon.Action{Server: "box"})
	writeDaemonProjectConfig(t, entry.Run.Workspace, "context-files:\n  names: [BEFORE.md]\n")
	harness.fire(t, entry)

	writeDaemonProjectConfig(t, entry.Run.Workspace, "context-files:\n  names: [AFTER.md]\n")
	got := harness.fire(t, entry).Config.ContextFiles

	if want := []string{"AFTER.md"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the firing after the edit ran with context files %v, want the edited file's %v", got, want)
	}
}

// What a Project config costs in notices — here a global-only key it may not set — is said on the
// daemon log once per Project root and notice, not on every Firing: the file says the same thing
// each tick, and a nightly schedule would otherwise repeat it in the journal forever. The keys the
// file may set still apply on every Firing.
func TestDaemonFiringLogsAProjectNoticeOnce(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
	})
	entry := entryFor(t, "nightly", daemon.Action{Server: "box"})
	writeDaemonProjectConfig(t, entry.Run.Workspace, "mode: auto\nworkflow-retries: 9\n")

	first := harness.fire(t, entry)
	second := harness.fire(t, entry)

	if got := strings.Count(harness.logged.String(), "ignoring global-only"); got != 1 {
		t.Errorf("the global-only notice was logged %d times over two firings, want exactly 1; the log "+
			"holds:\n%s", got, harness.logged.String())
	}
	for i, spec := range []run.Spec{first, second} {
		if got := spec.Config.Workflow.Retries; got == nil || *got != 9 {
			t.Errorf("firing %d ran with workflow-retries %v, want the project's 9", i+1, got)
		}
	}
}

// A Firing fires its workspace's adopted repo reaction through the fenced runner its Agent binds,
// and says nothing about skipping it.
func TestDaemonFiringFiresAnAdoptedRepoReaction(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
	})
	recorder := &projectRunRecorder{}
	harness.runner.projectRun = recorder.run
	harness.runner.emit = func(sink domain.EventSink) {
		sink.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	}
	entry := entryFor(t, "nightly", daemon.Action{Server: "box"})
	writeDaemonProjectConfig(t, entry.Run.Workspace, projectTwoReactionsYAML)
	adoptProposalsNamed(t, harness.wiring.opts.ConfigDir, entry.Run.Workspace, "notify", "lint")

	spec := harness.fire(t, entry)

	if got := recorder.fired(); !slices.Equal(got, []string{"lint", "notify"}) &&
		!slices.Equal(got, []string{"notify", "lint"}) {
		t.Errorf("repo reactions fired = %v, want both adopted ones", got)
	}
	if observe := spec.Generation.Observe; len(observe) != 2 || !observe[0].Project || !observe[1].Project {
		t.Errorf("observe lane = %+v, want the two adopted repo reactions", observe)
	}
	if strings.Contains(harness.logged.String(), "this run skips") {
		t.Errorf("the daemon logged a skipped reaction though every one is adopted:\n%s", harness.logged.String())
	}
}

// A reaction the Project config proposes is skipped by every Firing — off the lanes, never run — and
// named on the daemon log once per Project root, not once per tick; the server it proposes beside it
// earns no line.
func TestDaemonFiringSkipsAProposedRepoReactionWithOneNotice(t *testing.T) {
	harness := newDaemonFireHarness(t, config.Options{
		Servers: []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
	})
	recorder := &projectRunRecorder{}
	harness.runner.projectRun = recorder.run
	harness.runner.emit = func(sink domain.EventSink) {
		sink.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	}
	entry := entryFor(t, "nightly", daemon.Action{Server: "box"})
	writeDaemonProjectConfig(t, entry.Run.Workspace, projectWikiServerYAML+projectTwoReactionsYAML)
	adoptProposalsNamed(t, harness.wiring.opts.ConfigDir, entry.Run.Workspace, "notify")

	first := harness.fire(t, entry)
	second := harness.fire(t, entry)

	if got := recorder.fired(); !slices.Equal(got, []string{"notify", "notify"}) {
		t.Errorf("repo reactions fired over two firings = %v, want the adopted notify on each", got)
	}
	for i, spec := range []run.Spec{first, second} {
		if observe := spec.Generation.Observe; len(observe) != 1 || observe[0].ID != "notify" {
			t.Errorf("firing %d observe lane = %+v, want the adopted notify alone", i+1, observe)
		}
	}
	logged := harness.logged.String()
	if got := strings.Count(logged, "this run skips"); got != 1 {
		t.Errorf("the skipped-reaction line was logged %d times over two firings, want once:\n%s", got, logged)
	}
	if !strings.Contains(logged, "proposes reaction `lint`; this run skips it") ||
		strings.Contains(logged, "wiki") {
		t.Errorf("the skipped-reaction line does not name lint alone:\n%s", logged)
	}
}

// TestDaemonFallbackLogsTheSwitchAndFilesTheFallbacksModel drives a real Firing (run.Once) bound to
// a `servers:` entry whose `fallback:` names a second server, built the way runDaemon builds its
// wiring: the home's config.yaml resolved by ApplyConfig, every entry at its own endpoint. The
// primary dies under the run's first request (killHeldPrimary, e2e_fallback_test.go), the grace
// window runs out, and the run finishes on the backup — so the daemon log carries exactly one
// `switched` line naming the schedule and the event's sentence, and the saved record names the
// backup's model, the one the run finished on.
func TestDaemonFallbackLogsTheSwitchAndFilesTheFallbacksModel(t *testing.T) {
	primary, backup := dyingPrimary(t), backupServer(t)
	home := fallbackHome(t, primary, backup)
	opts := config.Options{ConfigDir: home, GlobalConfigOnly: true}
	if err := config.ApplyConfig(&opts, func(string) bool { return false },
		os.Getenv, os.ReadFile, func(string) {}); err != nil {
		t.Fatalf("resolve the config: %v", err)
	}
	logged := &bytes.Buffer{}
	wiring, err := newDaemonWiring(opts, &daemonLog{out: logged, now: time.Now}, daemonDeps{
		runner:   run.Once,
		confiner: func() apogee.Confiner { return fenceableHost },
	})
	if err != nil {
		t.Fatalf("newDaemonWiring: %v", err)
	}
	entry := entryFor(t, "nightly", daemon.Action{})
	wiring.adopt([]daemon.Entry{entry})

	type fired struct {
		out schedule.Outcome
		err error
	}
	done := make(chan fired, 1)
	go func() {
		out, err := wiring.fire(context.Background(), schedule.Firing{
			ScheduleID: "sched-1", ScheduleName: entry.Name, Prompt: entry.Run.Prompt, Mode: entry.Run.Mode,
		})
		done <- fired{out: out, err: err}
	}()
	killHeldPrimary(t, primary)
	var res fired
	select {
	case res = <-done:
	case <-time.After(fallbackRunBudget):
		t.Fatalf("the firing did not finish within %s", fallbackRunBudget)
	}
	if res.err != nil {
		t.Fatalf("fire: %v\nlog:\n%s", res.err, logged)
	}

	var switched []string
	for _, line := range strings.Split(logged.String(), "\n") {
		if strings.Contains(line, " switched  ") {
			switched = append(switched, line)
		}
	}
	const want = " switched  nightly — apogee: primary failed ("
	if len(switched) != 1 || !strings.Contains(switched[0], want) ||
		!strings.Contains(switched[0], "continuing on backup (backup-model) after waiting ") {
		t.Errorf("the daemon log carries switch lines %q, want one reading %q…%q\nlog:\n%s",
			switched, want, "continuing on backup (backup-model)", logged)
	}

	rec, err := session.NewStore(filepath.Join(home, sessionsDirName)).Load(res.out.RecordID)
	if err != nil {
		t.Fatalf("load the firing's record %q: %v", res.out.RecordID, err)
	}
	if rec.Meta.Model != backup.Model {
		t.Errorf("the record names model %q, want the fallback's %q", rec.Meta.Model, backup.Model)
	}
}

// TestDaemonFallbackLineNamesTheSeat pins daemonSwitchLine's wording for both seats: a session
// seat's switch is the schedule and the event's sentence; a routed Sub-agents seat's is marked
// `(sub-agents)`, the notice naming the sub-agents server it left. Either way the sentence is
// escape-stripped to one line, and the sink forwards the event to the one it wraps.
func TestDaemonFallbackLineNamesTheSeat(t *testing.T) {
	stamp := time.Date(2026, 11, 2, 3, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		ev   domain.UpstreamSwitchedEvent
		want string
	}{{
		name: "session",
		ev: domain.UpstreamSwitchedEvent{FromServer: "primary", ToServer: "backup", ToModel: "backup-model",
			Fault: "connection refused", Waited: 2 * time.Minute, Seat: domain.UpstreamSeatSession},
		want: "switched  nightly — apogee: primary failed (connection refused); continuing on backup " +
			"(backup-model) after waiting 2m0s",
	}, {
		name: "sub-agents",
		ev: domain.UpstreamSwitchedEvent{EventBase: domain.EventBase{Depth: 1}, FromServer: "grunt",
			ToServer: "grunt-spare", ToModel: "small\x1b[2J\nmodel", Fault: "HTTP 503", Waited: 30 * time.Second,
			Seat: domain.UpstreamSeatSubAgents},
		want: "switched  nightly (sub-agents) — apogee: grunt failed (HTTP 503); continuing on grunt-spare " +
			"(small model) after waiting 30s",
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logged := &bytes.Buffer{}
			var forwarded []domain.Event
			sink := daemonSwitchSink{
				inner:    sinkFunc(func(e domain.Event) { forwarded = append(forwarded, e) }),
				schedule: "nightly",
				log:      &daemonLog{out: logged, now: func() time.Time { return stamp }},
			}
			sink.Emit(tc.ev)
			sink.Emit(domain.MessageEvent{Text: "not a switch"})

			wantLog := stamp.Format(daemonTimeFormat) + " " + tc.want + "\n"
			if got := logged.String(); got != wantLog {
				t.Errorf("the daemon log reads %q, want %q", got, wantLog)
			}
			if len(forwarded) != 2 {
				t.Errorf("the sink forwarded %d events, want both", len(forwarded))
			}
		})
	}
}

// TestDaemonLoadingLineSaysTheWait pins the daemon log line for a Firing's model call waiting out a
// server still loading its model: the `loading` verb, the schedule and the event's own sentence,
// escape-stripped to one line — and the sink still forwards the event to the one it wraps.
func TestDaemonLoadingLineSaysTheWait(t *testing.T) {
	stamp := time.Date(2026, 11, 10, 3, 0, 0, 0, time.UTC)
	logged := &bytes.Buffer{}
	var forwarded []domain.Event
	sink := daemonSwitchSink{
		inner:    sinkFunc(func(e domain.Event) { forwarded = append(forwarded, e) }),
		schedule: "nightly",
		log:      &daemonLog{out: logged, now: func() time.Time { return stamp }},
	}

	sink.Emit(domain.UpstreamLoadingEvent{Server: "box\x1b[2J\nlocal", Model: "qwen"})

	want := stamp.Format(daemonTimeFormat) +
		" loading   nightly — box local is still loading its model (HTTP 503) — waiting up to 10m\n"
	if got := logged.String(); got != want {
		t.Errorf("the daemon log reads %q, want %q", got, want)
	}
	if len(forwarded) != 1 {
		t.Errorf("the sink forwarded %d events, want the wait", len(forwarded))
	}
}

// TestDaemonSnapshotLineSaysTheCapture pins the daemon log lines for a Firing's undo snapshot: the
// `snapshot` verb, the schedule and each phase's own sentence, escape-stripped to one line because a
// skipped sentence names workspace files — and the sink still forwards every event to the one it
// wraps.
func TestDaemonSnapshotLineSaysTheCapture(t *testing.T) {
	const bound = 64 << 20
	stamp := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	logged := &bytes.Buffer{}
	var forwarded []domain.Event
	sink := daemonSwitchSink{
		inner:    sinkFunc(func(e domain.Event) { forwarded = append(forwarded, e) }),
		schedule: "nightly",
		log:      &daemonLog{out: logged, now: func() time.Time { return stamp }},
	}

	sink.Emit(domain.SnapshotEvent{ToolCallID: "c1", Phase: domain.SnapshotCapturing, Bound: bound})
	sink.Emit(domain.SnapshotEvent{ToolCallID: "c1", Phase: domain.SnapshotCaptured, Bound: bound, Took: 2500 * time.Millisecond})
	sink.Emit(domain.SnapshotEvent{
		ToolCallID: "c1", Phase: domain.SnapshotSkipped, Bound: bound,
		Paths: []string{"big\x1b[2J\nfile.bin"},
	})

	prefix := stamp.Format(daemonTimeFormat) + " snapshot  nightly — "
	want := prefix + "taking the undo snapshot of the workspace\n" +
		prefix + "undo snapshot taken (2.5s)\n" +
		prefix + "the undo snapshot leaves out 1 file over 64 MiB: big file.bin\n"
	if got := logged.String(); got != want {
		t.Errorf("the daemon log reads %q, want %q", got, want)
	}
	if len(forwarded) != 3 {
		t.Errorf("the sink forwarded %d events, want all three", len(forwarded))
	}
}

// A Firing whose skill roots hold a SKILL.md that failed to load names it on the daemon log, in
// skills.FailedLines' words, once per project root and report text: a nightly schedule over a
// broken file would otherwise write the same report into the journal every tick until it is fixed.
// The per-root half is pinned by a skill in the HOME library, which every workspace's catalog
// shares, so the second workspace earns the identical text and is still told; the per-text half by
// a second broken skill under one workspace's own .apogee/skills, which changes the report.
func TestDaemonFireLogsAFailedSkillOncePerRoot(t *testing.T) {
	const (
		homeSkill      = "home-half-quoted"
		workspaceSkill = "workspace-half-quoted"
		malformed      = "---\nnope: \"unbalanced\n---\nbody"
		oneFailed      = "1 skill found but not loaded:"
		twoFailed      = "2 skills found but not loaded:"
	)
	home := t.TempDir()
	writeSkillFile(t, filepath.Join(home, "skills", homeSkill), malformed)
	harness := newDaemonFireHarness(t, config.Options{
		ConfigDir: home,
		Servers:   []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid"}},
	})
	first := entryFor(t, "nightly", daemon.Action{Server: "box"})
	second := entryFor(t, "nightly", daemon.Action{Server: "box"})

	// count reports how many times the log holds s.
	count := func(s string) int { return strings.Count(harness.logged.String(), s) }

	harness.fire(t, first)
	harness.fire(t, first)
	if got := count(oneFailed); got != 1 {
		t.Fatalf("two firings on one workspace logged the failed-skill report %d times, want exactly 1; "+
			"the log holds:\n%s", got, harness.logged.String())
	}
	if got := count("  " + homeSkill + " — "); got != 1 {
		t.Fatalf("the report does not name the home skill that failed to load once; the log holds:\n%s",
			harness.logged.String())
	}
	if !strings.Contains(harness.logged.String(), filepath.Join(home, "skills", homeSkill, "SKILL.md")) {
		t.Errorf("the report does not name the file to fix; the log holds:\n%s", harness.logged.String())
	}

	harness.fire(t, second)
	if got := count(oneFailed); got != 2 {
		t.Fatalf("a firing on a second workspace logged the identical report %d times in all, want 2 — "+
			"the latch is per project root; the log holds:\n%s", got, harness.logged.String())
	}

	writeSkillFile(t, filepath.Join(first.Run.Workspace, ".apogee", "skills", workspaceSkill), malformed)
	harness.fire(t, first)
	if got := count(twoFailed); got != 1 {
		t.Fatalf("a changed report on a root already told logged %d times, want 1; the log holds:\n%s",
			got, harness.logged.String())
	}
	if got := count("  " + workspaceSkill + " — "); got != 1 {
		t.Errorf("the changed report does not name the workspace skill once; the log holds:\n%s",
			harness.logged.String())
	}
}
