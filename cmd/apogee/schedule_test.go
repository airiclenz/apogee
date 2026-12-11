package main

// The composition root's half of the scheduler (ADR 0033): what a Firing is composed FROM, when it
// is allowed to start, and that the whole thing dies with the TUI. The library's own policy —
// cycles, the overlap skip, the lifetime — is proven on a fake clock in internal/schedule, and one
// Firing's engine behaviour in internal/run; nothing here re-proves either.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/reactions"
	"github.com/airiclenz/apogee/internal/run"
	"github.com/airiclenz/apogee/internal/schedule"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/skills"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tui"
)

// gateSettleWindow is how long a test waits before concluding that a blocked Gate really is
// blocked. Nothing under test should ever consume it on the release path — those assertions wait on
// a channel — so it buys only the negative claim, and buys it cheaply.
var gateSettleWindow = testtime.Fixed(50 * time.Millisecond)

// firingUpstream starts a stubllm upstream that answers every request with one final, no-tool
// reply. Its request log is what each request carried — the tool menu it offered, which is how the
// "a Firing carries the library's own registry, never the session's" prescription is asserted from
// the wire rather than from the Config.
func firingUpstream(t *testing.T, reply string) *stubllm.Server {
	t.Helper()
	return stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{Repeat: true, Text: reply}}})
}

// awaitRequest waits until the upstream has logged at least one request, or fails the test. The
// log is polled rather than hooked because the log is the stub's own word that a request landed.
func awaitRequest(t *testing.T, up *stubllm.Server) {
	t.Helper()
	testtime.Eventually(t, testtime.Budget(10*time.Second),
		func() bool { return len(up.Requests()) > 0 }, "the firing to reach the upstream")
}

// sessionOnlyTool names anything the interactive session's registry carries that a Firing must not
// inherit — an MCP server's tool, in production (ADR 0008: external effects are re-established per
// session, never shared into a second concurrent Agent). Nothing hands it to a Firing any more:
// scheduleWiring has no Tools seam at all since the Config is composed by firingConfig rather than
// copied off the session's, which is the stronger, structural form of the same guarantee. It is
// declared read-only so Plan mode would genuinely offer it, and its ABSENCE from the wire menu below
// is what says the composed run reached the library's own registry and nothing else.
type sessionOnlyTool struct{}

func (sessionOnlyTool) Name() string            { return "session_only_tool" }
func (sessionOnlyTool) Description() string     { return "a tool only the session's registry has" }
func (sessionOnlyTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (sessionOnlyTool) ReadOnly() bool          { return true }
func (sessionOnlyTool) Execute(context.Context, apogee.ToolCall) (apogee.ToolResult, error) {
	return apogee.ToolResult{}, nil
}

// firingStepPrompt is an ordinary multi-step ask. The reply is stubbed, so nothing here depends on
// the prompt being answerable — it only has to be a plausible Schedule prompt.
const firingStepPrompt = "Build a full parser pipeline.\n" +
	"1. First, read the grammar spec.\n" +
	"2. Then create the tokenizer in `lexer.go`.\n" +
	"3. Finally, delegate to a sub-agent to write the tests."

// TestScheduleFiringRunsAgainstTheCurrentBinding is the item's headline: the Fire seam composes one
// headless run from the binding the session holds AT FIRE TIME, in the Schedule's own mode, and the
// record it leaves behind is an ordinary session record marked with the Schedule's identity. Both
// halves of that binding are the holder's: the wire the Firing dials AND the model its record is
// marked with.
//
// The run really reaches the stubbed upstream, which is the dialling half; the record's model is the
// other. It runs the production runner against the stubbed upstream and injects nothing.
func TestScheduleFiringRunsAgainstTheCurrentBinding(t *testing.T) {
	t.Parallel()

	up := firingUpstream(t, "the build is green")

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	store := session.NewStore(roots.sessions)

	launchOpts := config.Options{
		Endpoint: "http://launch.invalid", Model: "launch-model",
	}
	w := scheduleWiring{
		roots: roots,
		live:  newLiveSettings(launchOpts, config.ProjectOffer{}),
		// The binding the session has MOVED to since launch (a /server switch, a rebind). The Firing
		// must follow it rather than the launch values the holder was seeded with.
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: up.URL}, Model: "bound-model"}
		},
		width: func() int { return 1 },
		store: store,
	}

	out, err := w.fire(context.Background(), schedule.Firing{
		ScheduleID:   "sch-1-abcd",
		ScheduleName: "Nightly build",
		Prompt:       firingStepPrompt,
		Mode:         domain.ModePlan,
	})
	if err != nil {
		t.Fatalf("fire: %v", err)
	}
	if out.RecordID == "" {
		t.Error("Outcome.RecordID is empty; the firing's record was not persisted into the session store")
	}
	if out.Title == "" {
		t.Error("Outcome.Title is empty; the completed notice would have nothing to name")
	}

	metas, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 {
		t.Fatalf("the store holds %d records, want the one the firing saved", len(metas))
	}
	meta := metas[0]
	if meta.ScheduleID != "sch-1-abcd" || meta.ScheduleName != "Nightly build" {
		t.Errorf("record identity = (%q, %q), want the firing's (%q, %q)",
			meta.ScheduleID, meta.ScheduleName, "sch-1-abcd", "Nightly build")
	}
	if meta.Model != "bound-model" {
		t.Errorf("record model = %q, want the CURRENT binding's %q — the firing followed the launch "+
			"values instead of the holder", meta.Model, "bound-model")
	}
	if meta.Title != out.Title {
		t.Errorf("record title = %q, want the reported %q", meta.Title, out.Title)
	}

	reqs := up.Requests()
	if len(reqs) != 1 {
		t.Fatalf("the upstream answered %d requests, want 1", len(reqs))
	}
	menu := reqs[0].Tools
	if len(menu) == 0 {
		t.Error("the firing offered no tools at all; it should carry the library's own registry")
	}
	for _, name := range menu {
		if name == (sessionOnlyTool{}).Name() {
			t.Errorf("the firing offered %q — it inherited the session's registry, MCP tools and all",
				name)
		}
	}
}

// A per-model resolution the current binding cannot satisfy — an unreadable system-prompt file for
// the model the session has moved to — fails the Firing rather than running it against the wrong
// prompt. The scheduler words that as its failed Event; nothing is saved.
func TestScheduleFiringReportsAPerModelResolutionFailure(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	launchOpts := config.Options{SystemPrompt: config.SystemPromptSettings{
		Models: map[string]config.PromptSource{"bound-model": {File: "no-such-prompt.md"}},
	}}
	w := scheduleWiring{
		roots: roots,
		live:  newLiveSettings(launchOpts, config.ProjectOffer{}),
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://unused.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 1 },
	}

	if _, err := w.fire(context.Background(), schedule.Firing{Prompt: "check", Mode: domain.ModePlan}); err == nil {
		t.Fatal("fire returned nil for a model whose system prompt cannot be read; want the failure")
	}
}

// A Firing fans out at the width the session's bound server resolves to (ADR 0039; ADR 0031 — every
// Driver reaches the same engine behaviour). The number can only come from the wired width seam: the
// entry firingBinding hands over pins no `parallel-agents:` of its own, so a Firing that reached past the
// seam would take the composer's own one-shot probe — a round trip, on the Scheduler's goroutine, for
// a number this session is already holding.
//
// Composed against a runner injected on the wiring (scheduleWiring.runner) rather than a live model,
// exactly as every headless test that reads a composed Spec does; nothing process-wide is swapped.
func TestScheduleFiringCarriesTheParallelAgentsWidth(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stub := &stubRunner{}

	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   newLiveSettings(config.Options{}, config.ProjectOffer{}),
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 6 },
	}

	if _, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan}); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if !stub.called {
		t.Fatal("the firing composed no run at all")
	}
	if got := stub.spec.Config.ParallelAgents; got != 6 {
		t.Errorf("the firing runs at ParallelAgents = %d, want the wired width 6 — it inherited the "+
			"pre-bind zero instead of the cap the session's server resolves to", got)
	}
}

// What the run COST crosses the fire seam with everything else it learned about itself: the
// session's Schedule reports it exactly as the daemon does, since a Firing's report line must not
// depend on which Driver fired it. The token figure is the WHOLE run's — the top-level agent's
// spend plus every delegation's — and the delegations themselves cross as a bare count.
//
// Composed against a runner injected on the wiring (scheduleWiring.runner) rather than a live model,
// exactly as the width test above does.
func TestScheduleFiringReportsWhatTheRunCost(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stub := &stubRunner{res: run.Result{
		Usage: run.Usage{TotalTokens: 30000},
		SubAgents: []run.SubAgentUsage{
			{Task: "read the tree", Usage: run.Usage{TotalTokens: 8000}},
			{Task: "read the tests", Usage: run.Usage{TotalTokens: 3984}},
		},
	}}

	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   newLiveSettings(config.Options{}, config.ProjectOffer{}),
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 1 },
	}

	out, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan})
	if err != nil {
		t.Fatalf("fire: %v", err)
	}
	if out.TotalTokens != 41984 {
		t.Errorf("Outcome.TotalTokens = %d, want the run's own 30000 plus both delegations' 11984 — "+
			"the report line would understate what the firing cost", out.TotalTokens)
	}
	if out.SubAgents != 2 {
		t.Errorf("Outcome.SubAgents = %d, want the 2 runs the firing delegated", out.SubAgents)
	}
}

// A Firing that delegated nothing and whose Upstream reported no usage leaves both readings at
// zero, which is what lets every surface omit them and read exactly as it did before they existed.
func TestScheduleFiringReportsNoSpendWhenThereWasNone(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stub := &stubRunner{}

	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   newLiveSettings(config.Options{}, config.ProjectOffer{}),
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 1 },
	}

	out, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan})
	if err != nil {
		t.Fatalf("fire: %v", err)
	}
	if out.TotalTokens != 0 || out.SubAgents != 0 {
		t.Errorf("Outcome spend = (%d tokens, %d sub-agents), want both zero so the report line omits them",
			out.TotalTokens, out.SubAgents)
	}
}

// A Firing reports what its run could not read of the workspace's context files, and nothing else.
// Before this the whole report was dropped at this seam, so an unreadable AGENTS.md in a Firing
// raised from a session was invisible on every surface — the run answered from a workspace it could
// not see and said so nowhere. The plain loaded-files line stays dropped by ratified call, exactly
// as it is on the daemon's journal: a Firing's narration is the session record it leaves behind.
//
// The wanted strings come from notice.ContextFileNotices itself rather than a hand-typed copy, for
// the reason both other Drivers read them off the composer: the point of one composer is that the
// Drivers cannot drift.
//
// Composed against a runner injected on the wiring (scheduleWiring.runner) rather than a live model,
// exactly as the width test above does.
func TestScheduleFiringReportsTheContextFilesItCouldNotRead(t *testing.T) {
	t.Parallel()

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

	firingWith := func(t *testing.T, res run.Result) schedule.Outcome {
		t.Helper()
		roots, err := resolveRoots(t.TempDir(), t.TempDir())
		if err != nil {
			t.Fatalf("resolveRoots: %v", err)
		}
		stub := &stubRunner{res: res}

		w := scheduleWiring{
			runner: stub.once,
			roots:  roots,
			live:   newLiveSettings(config.Options{}, config.ProjectOffer{}),
			binding: func() upstreamBinding {
				return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
			},
			width: func() int { return 1 },
		}
		out, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan})
		if err != nil {
			t.Fatalf("fire: %v", err)
		}
		return out
	}

	t.Run("the anomalies cross and the loaded line does not", func(t *testing.T) {
		t.Parallel()

		var want []string
		for _, n := range notice.ContextFileNotices(report) {
			if n.Anomaly {
				want = append(want, n.Text)
			}
		}
		if len(want) != 2 {
			t.Fatalf("the composer marks %d notices as anomalies, want 2 — the fixture no longer "+
				"covers both kinds", len(want))
		}

		out := firingWith(t, run.Result{SessionID: "s-1", Turns: 1, ContextFiles: report})

		if !slices.Equal(out.ContextAnomalies, want) {
			t.Errorf("Outcome.ContextAnomalies = %q, want exactly the composer's anomalies %q — the "+
				"loaded-files line belongs to a launch's narration, never to a Firing's", out.ContextAnomalies, want)
		}
	})

	t.Run("a clean report carries none", func(t *testing.T) {
		t.Parallel()

		out := firingWith(t, run.Result{SessionID: "s-2", Turns: 1})

		if len(out.ContextAnomalies) != 0 {
			t.Errorf("Outcome.ContextAnomalies = %q on a firing whose loading went as expected, want "+
				"none so the block shows nothing rather than an all-clear line", out.ContextAnomalies)
		}
	})
}

// A Firing writes into a scratch dir of its OWN (residuals sweep item 6, 2026-08-24). The seed below
// is the dir minted when this SESSION booted (wire_live.go), and a Firing that took it would put its
// working files in a dir a /clear or a /sessions resume has since moved the session off — or, once
// the 14-day sweep has been past it, in one that no longer exists at all. That the dir is named
// after the record it will be saved under is raise's own guarantee, pinned once for every Driver
// (TestRaiseMintsOneIDForRecordAndScratch, wire_firing_test.go); what this Driver owes is that a
// Firing never runs in the session's.
//
// Composed against a runner injected on the wiring (scheduleWiring.runner) rather than a live model,
// exactly as the width test above does.
func TestScheduleFiringGetsItsOwnScratchDir(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stub := &stubRunner{}

	// The session's own boot-time dir, exactly as the composition root seeds it onto the session's
	// Config — the value this Firing must NOT run in, because firingConfig builds its own Config
	// (wire_firing.go) and mints the Firing's own scratch dir rather than copying the session's.
	seed := ensureScratchDir(roots.scratch, "2026-08-24T09-00-00-session")
	if seed == "" {
		t.Fatal("could not create the session's seed scratch dir")
	}

	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   newLiveSettings(config.Options{}, config.ProjectOffer{}),
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 1 },
	}

	if _, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan}); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if !stub.called {
		t.Fatal("the firing composed no run at all")
	}
	if stub.spec.Config.ScratchDir == "" {
		t.Fatal("the firing was fenced no scratch dir at all")
	}
	if stub.spec.Config.ScratchDir == seed {
		t.Error("the firing ran in the session's boot-time scratch dir; want one of its own, named after its record")
	}
}

// A Firing's reply is bounded by the entry the session is ON, never by the one it launched against
// (ADR 0046). The ceiling is a property of the SLOT, like the width above it, and the launch
// snapshot the settings holder is seeded from carries the LAUNCH entry's `max-output-tokens:`
// (wire_boot.go) — so a Firing raised after a `/server` move would be bounded by a server this
// session has left unless the entry firingBinding hands over restates the number, which is exactly the
// case a runaway reply must not happen in.
//
// The unpinned case is the same invariant read from the other end: an entry that pins nothing
// resolves to the STATED zero, which ADR 0046 decision 3 defines as "derive the cap from the reply
// budget again, clamped" — never "no cap" — and which is the very number an interactive session that
// moved onto that entry is handed (sessionMover.move passes the entry's field as written). The third
// state, a spec SILENT about the ceiling, leaves whatever is bound standing; the composition root's
// resolver always has something to say, so that branch is the engine's own nil contract and is pinned
// where it lives (internal/agent/rebind_test.go).
//
// Composed against a runner injected on the wiring (scheduleWiring.runner) rather than a live model,
// exactly as the width test above does.
func TestScheduleFiringIsBoundedByTheEntryTheSessionMovedOnto(t *testing.T) {
	t.Parallel()

	// The launch entry's own ceiling — the number seeded onto the session's Config, and the one that
	// must not survive the move below: firingConfig reads the cap off the entry it binds to.
	const launchCap = 2048

	for _, tt := range []struct {
		name    string
		moved   config.ServerEntry
		wantCap int
	}{
		{
			name:    "the moved-onto entry pins its own ceiling",
			moved:   config.ServerEntry{Name: "roomy", MaxOutputTokens: 8192},
			wantCap: 8192,
		},
		{
			name:    "the moved-onto entry pins nothing",
			moved:   config.ServerEntry{Name: "unpinned"},
			wantCap: 0,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			roots, err := resolveRoots(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			stub := &stubRunner{}

			// The session as it LAUNCHED: bound to an entry pinning launchCap, which is what the
			// settings holder's own latch was seeded with.
			launchOpts := config.Options{
				HostAlias:    "launch",
				StartupEntry: config.ServerEntry{Name: "launch", MaxOutputTokens: launchCap},
			}
			live := newLiveSettings(launchOpts, config.ProjectOffer{})
			// ...and the move: the one call `/server` makes once the engine's own switch committed
			// (sessionMover.move), which is what makes the moved-onto entry's pins this session's.
			live.followEntry(tt.moved)

			w := scheduleWiring{
				runner: stub.once,
				roots:  roots,
				live:   live,
				binding: func() upstreamBinding {
					return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://moved.invalid"}, Model: "bound-model"}
				},
				width: func() int { return 1 },
			}

			firing := schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan}
			if _, err := w.fire(context.Background(), firing); err != nil {
				t.Fatalf("fire: %v", err)
			}
			if !stub.called {
				t.Fatal("the firing composed no run at all")
			}
			if got := stub.spec.Config.Context.MaxOutputTokens; got != tt.wantCap {
				t.Errorf("the firing runs at Context.MaxOutputTokens = %d, want the moved-onto entry's "+
					"%d — it carried the LAUNCH server's ceiling %d instead of the ceiling of the "+
					"server this session is on", got, tt.wantCap, launchCap)
			}
		})
	}
}

// How that window is SPLIT follows the ceiling's rule one key further in: the share is the bound
// entry's `response-reserve:` resolved over the top-level key, read for the server the session is ON.
// The launch snapshot the settings holder is seeded from carries the LAUNCH entry's share
// (wire_boot.go), so a Firing raised after a `/server` move would otherwise hold back a slice of THIS
// server's window on the say-so of a server this session has left — and a share that is too generous
// silently shrinks the room an unattended answer has to land in, exactly where nobody is watching it
// happen.
//
// The unstated row is the same invariant read from the other end: an entry overriding nothing, under
// a config whose top-level key states nothing either, resolves to the honest 0 — "nobody stated a
// share", which hands the split back to the engine's own built-in fifth rather than to the number the
// launch entry happened to state.
//
// Composed against a runner injected on the wiring (scheduleWiring.runner) rather than a live model,
// exactly as the tests above it do.
func TestScheduleFiringSplitsTheWindowTheEntryTheSessionMovedOntoStates(t *testing.T) {
	t.Parallel()

	// The launch entry's own share — the number seeded onto the session's Config, and the one that
	// must not survive the move below: firingConfig reads the share off the entry it binds to.
	const launchShare = 0.5

	for _, tt := range []struct {
		name      string
		moved     config.ServerEntry
		wantShare float64
	}{
		{
			name:      "the moved-onto entry states its own share",
			moved:     config.ServerEntry{Name: "roomy", ResponseReserve: 0.35},
			wantShare: 0.35,
		},
		{
			name:      "the moved-onto entry states none",
			moved:     config.ServerEntry{Name: "unstated"},
			wantShare: 0,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			roots, err := resolveRoots(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			stub := &stubRunner{}

			// The session as it LAUNCHED: bound to an entry stating launchShare, which is what the
			// settings holder's own latch was seeded with. The top-level key states nothing, so the
			// entry the session moves onto is the only thing that can answer.
			launchOpts := config.Options{
				HostAlias:    "launch",
				StartupEntry: config.ServerEntry{Name: "launch", ResponseReserve: launchShare},
			}
			live := newLiveSettings(launchOpts, config.ProjectOffer{})
			// ...and the move `/server` makes once the engine's own switch committed (sessionMover.move).
			live.followEntry(tt.moved)

			w := scheduleWiring{
				runner: stub.once,
				roots:  roots,
				live:   live,
				binding: func() upstreamBinding {
					return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://moved.invalid"}, Model: "bound-model"}
				},
				width: func() int { return 1 },
			}

			firing := schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan}
			if _, err := w.fire(context.Background(), firing); err != nil {
				t.Fatalf("fire: %v", err)
			}
			if !stub.called {
				t.Fatal("the firing composed no run at all")
			}
			if got := stub.spec.Config.Context.ResponseReserveFraction; got != tt.wantShare {
				t.Errorf("the firing runs at Context.ResponseReserveFraction = %v, want the moved-onto "+
					"entry's %v — it divided this server's window the way the LAUNCH server's %v says",
					got, tt.wantShare, launchShare)
			}
		})
	}
}

// A Firing composes from the settings the session is running NOW, not from the ones it launched
// with (ADR 0037, amended 2026-08-24). This is the drift the boot-Config inheritance had and the
// whole reason the composition moved onto firingConfig: the pane's commit reaches the running
// session's own seams the moment it lands, but the Config a Firing was built from was copied at
// boot, so an unattended run raised an hour later offered the roster the human had disabled, dialled
// hosts they had denied, and scrubbed the variables of a `servers:` list they had since edited.
//
// The three fields asserted are the ones the fact-check found stale, and each has teeth of its own:
// a tool taken off the roster must not come back for the run nobody is watching, a host put on the
// deny list must stay unreachable there, and a key variable named in the file must be scrubbed out
// of every subprocess the Firing's model chooses the contents of.
//
// Driven through the real settings dispatcher rather than by writing the holder's fields, because
// the claim is about the APPLY landing on the projection — a test that set the fields directly would
// pass over a key whose apply forgot to record itself. Composed against a runner injected on the
// wiring (scheduleWiring.runner).
func TestScheduleFiringFollowsLiveSettingsEdits(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stub := &stubRunner{}

	// The session as it LAUNCHED, with each of the three keys set to something its edit moves OFF: a
	// value that came back unchanged would be the boot snapshot showing through rather than the edit
	// following the Firing.
	launchOpts := config.Options{
		ToolsDisabled: []string{"python_exec"},
		URLDenyHosts:  []string{"metadata.internal"},
		Servers:       []config.ServerEntry{{Name: "here", Endpoint: "http://bound.invalid"}},
	}
	// The list the `servers:` apply re-reads. Its second entry names a key SOURCE rather than a key,
	// which is the fact a run composed from these Options has to scrub for (SecretEnvVars).
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	const serversFile = "servers:\n" +
		"  - name: here\n    endpoint: http://bound.invalid\n" +
		"  - name: elsewhere\n    endpoint: http://other.invalid\n    api-key-env: ELSEWHERE_KEY\n"
	if err := os.WriteFile(configPath, []byte(serversFile), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	live := newLiveSettings(launchOpts, config.ProjectOffer{})
	set := newLiveTools(apogee.NewToolRegistry(), toolSetSpec{
		disabled: launchOpts.ToolsDisabled, denyHosts: launchOpts.URLDenyHosts,
	}, func(toolSetSpec) *apogee.ToolRegistry { return apogee.NewToolRegistry() })
	applier := fakeApplier(t)
	applier.live = live
	applier.tools = set
	applier.configPath = configPath
	apply := applySettingFor(applier)
	// The human's session, three commits in. The `servers:` value is unread — that key re-reads the
	// file the pane just persisted — which is why the file above is what carries the new entry.
	for _, edit := range []struct{ key, value string }{
		{"tools.disabled", "[grep, view_diff]"},
		{"url-safety.deny-hosts", "[evil.example.com]"},
		{"servers", ""},
	} {
		if _, err := apply(edit.key, edit.value); err != nil {
			t.Fatalf("apply %s=%s: %v", edit.key, edit.value, err)
		}
	}

	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   live,
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 1 },
	}

	if _, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan}); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if !stub.called {
		t.Fatal("the firing composed no run at all")
	}

	cfg := stub.spec.Config
	if want := []string{"grep", "view_diff"}; !slices.Equal(cfg.DisabledTools, want) {
		t.Errorf("the firing runs with DisabledTools = %v, want the edited %v — it offered its model "+
			"the roster the session LAUNCHED with", cfg.DisabledTools, want)
	}
	if want := []string{"evil.example.com"}; !slices.Equal(cfg.URLDenyHosts, want) {
		t.Errorf("the firing runs with URLDenyHosts = %v, want the edited %v — it would reach a host "+
			"the session has since denied", cfg.URLDenyHosts, want)
	}
	if !slices.Contains(cfg.SecretEnvVars, "ELSEWHERE_KEY") {
		t.Errorf("the firing runs with SecretEnvVars = %v, want the re-read list's ELSEWHERE_KEY — a "+
			"key variable named after launch would reach the environment of every command it runs",
			cfg.SecretEnvVars)
	}
}

// The one editable key an in-session Firing deliberately does NOT follow the session on: Auto's
// blast radius. `/confine off|on` moves the fence on the live engine and nothing mirrors it onto
// liveSettings, so `options()` projects the boot value and the Firing is fenced by the fence the
// session was CONFIGURED with. Ratified 2026-08-25 as the second deliberate exception to "a Firing
// sees exactly what the session sees" (ADR 0037's note of that date, beside the mode of ADR 0033
// decision 3): a `/confine off` is a per-session act a human takes while watching their own turn,
// and the unattended run raised beside it keeps the configured fence — `/confine off --save`, which
// writes the host acknowledgement, is the route that loosens a LATER session's Firings. A failure
// here is therefore not a composer bug to re-file; it means the exception stopped holding.
//
// The flip is driven through the engine seam `/confine off` itself calls
// (tui.Engine.SetConfineToWorkspace — see confinement_e2e_test.go) rather than left out: a test that
// toggled nothing would pass just as well against a composer that DID mirror the key.
//
// Composed against a runner injected on the wiring (scheduleWiring.runner).
func TestScheduleFiringKeepsTheBootFenceAfterConfineOff(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stub := &stubRunner{}

	// The session as it LAUNCHED: fenced, which is the value the assertion below wants back.
	live := newLiveSettings(config.Options{ConfineToWorkspace: true}, config.ProjectOffer{})

	// The human's `/confine off`, on the live engine, exactly as the command drives it.
	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	engine.SetConfineToWorkspace(false)
	if engine.ConfineToWorkspace() {
		t.Fatal("the engine still reports confined after SetConfineToWorkspace(false) — the session-" +
			"side flip this test is about never landed")
	}

	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   live,
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 1 },
	}

	if _, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan}); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if !stub.called {
		t.Fatal("the firing composed no run at all")
	}

	if stub.spec.Config.Unconfined {
		t.Error("the firing runs with Unconfined = true, want the boot value false — a blast " +
			"radius a human loosened for their own watched turn reached the run nobody is watching")
	}
}

// A Firing resolves its attached skills through the session's OWN catalogue, and mounts that
// catalogue's dirs as its read roots (design call 5). Shared rather than rebuilt for the reason
// every other live seam here is shared: `use-project-skills` is editable in the `/settings` pane and
// a `/` menu open reloads the catalogue from disk, so a Firing holding a provider of its own would
// resolve an attached id against a source layering the session has moved off — and mount the read
// roots of one.
//
// The provider is built over dirs of its own rather than over the run's roots, which is what makes
// the assertion evidence: a composer that fell back to its own nil default would build one from
// roots.config and answer different dirs.
//
// Composed against a runner injected on the wiring (scheduleWiring.runner).
func TestScheduleFiringSharesTheSessionsSkillsProvider(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stub := &stubRunner{}

	provider := skills.NewProvider(skills.Sources{Home: t.TempDir(), Workspace: t.TempDir()})
	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   newLiveSettings(config.Options{}, config.ProjectOffer{}),
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width:  func() int { return 1 },
		skills: provider,
	}

	if _, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan}); err != nil {
		t.Fatalf("fire: %v", err)
	}
	if !stub.called {
		t.Fatal("the firing composed no run at all")
	}
	if stub.spec.Config.Skills != provider {
		t.Error("the firing resolves attached skills through a catalogue of its own; want the session's " +
			"instance, so a use-project-skills flip keeps following the runs it raises")
	}
	if stub.spec.Config.ReadMounts.Roots == nil {
		t.Fatal("the firing mounts no extra read roots at all; want the session catalogue's own dirs")
	}
	// The session provider's resolved dirs lead, the host's probed toolchain roots follow — the
	// model could not read the bundled files of a skill it was given otherwise.
	assertReadRootsCompose(t, stub.spec.Config.ReadMounts.Roots, provider.ReadRoots())
}

// ----------------------------------------------------------------------------
// What the Fire seam reports back
// ----------------------------------------------------------------------------

// handClock is the Scheduler's sense of time with the cadence under the test's hand: NewTicker
// yields a ticker the test fires itself, so a Firing starts the moment it is asked for rather than
// after MinCycle of real waiting. Now stays the wall clock — nothing here asserts a next-fire time,
// and the elapsed measurement is pinned on the fake clock in internal/schedule.
type handClock struct {
	mu      sync.Mutex
	tickers []chan time.Time
}

// Now reports the wall-clock time.
func (c *handClock) Now() time.Time { return time.Now() }

// NewTicker registers a ticker this clock's tick() delivers to.
func (c *handClock) NewTicker(time.Duration) schedule.Ticker {
	ch := make(chan time.Time, 1)
	c.mu.Lock()
	c.tickers = append(c.tickers, ch)
	c.mu.Unlock()
	return handTicker{ch: ch}
}

// tick delivers one tick to every ticker handed out so far, dropping it where one is already
// pending — exactly what a real time.Ticker does to a Schedule that has not taken its last tick.
func (c *handClock) tick() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ch := range c.tickers {
		select {
		case ch <- time.Now():
		default:
		}
	}
}

// handTicker is one Schedule's cadence, delivered by the test rather than by time.
type handTicker struct{ ch chan time.Time }

// C is the channel the test's ticks arrive on.
func (t handTicker) C() <-chan time.Time { return t.ch }

// Stop is a no-op: a hand-driven ticker stops when the test stops ticking it.
func (t handTicker) Stop() {}

// scheduleHarness is one composition test's whole world: the wiring a Firing is composed from, a
// real Scheduler driving the real fire seam, a clock the test ticks, and the Events that came back.
// It exists because the claim below is about the JOIN — internal/run's tests stop at Result and
// internal/schedule's fire a stub runner, so only a Scheduler over a genuine fire() shows what a
// surface actually receives.
type scheduleHarness struct {
	scheduler *schedule.Scheduler
	clock     *handClock
	events    chan schedule.Event
	store     *session.Store
}

// newScheduleHarness composes a Firing against endpoint and puts a Scheduler in front of it. Each
// adjust, in order, edits the wiring before the Scheduler takes its fire seam — the session's
// options or its notice line, say.
func newScheduleHarness(t *testing.T, endpoint string, adjust ...func(*scheduleWiring)) *scheduleHarness {
	t.Helper()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	store := session.NewStore(roots.sessions)
	w := scheduleWiring{
		roots: roots,
		live:  newLiveSettings(config.Options{}, config.ProjectOffer{}),
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: endpoint}, Model: "bound-model"}
		},
		width: func() int { return 1 },
		store: store,
	}
	for _, edit := range adjust {
		edit(&w)
	}

	clock := &handClock{}
	// Buffered past the events one Firing emits: Notify runs on goroutines the Scheduler owns, and
	// a full channel would stall the run rather than the test.
	events := make(chan schedule.Event, 16)
	scheduler, err := schedule.New(schedule.Config{
		Fire:   w.fire,
		Notify: func(ev schedule.Event) { events <- ev },
		Clock:  clock,
	})
	if err != nil {
		t.Fatalf("schedule.New: %v", err)
	}
	t.Cleanup(scheduler.Close)
	return &scheduleHarness{scheduler: scheduler, clock: clock, events: events, store: store}
}

// fire creates one Schedule and delivers its tick. The cycle is nominal — the hand clock decides
// when it fires, so nothing here waits out MinCycle.
func (h *scheduleHarness) fire(t *testing.T) {
	t.Helper()

	if _, err := h.scheduler.Add(schedule.Spec{
		Name:   "Nightly build",
		Cycle:  time.Hour,
		Prompt: "check the build",
		Mode:   domain.ModePlan,
	}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	h.clock.tick()
}

// await returns the Event of the wanted kind, bounded so a seam that stops reporting fails the test
// rather than hanging it.
func (h *scheduleHarness) await(t *testing.T, want schedule.EventKind) schedule.Event {
	t.Helper()

	deadline := time.After(testtime.Budget(10 * time.Second))
	for {
		select {
		case ev := <-h.events:
			if ev.Kind == want {
				return ev
			}
			if ev.Kind == schedule.EventFailed {
				t.Fatalf("the firing failed instead of reaching %q: %v", want, ev.Err)
			}
		case <-deadline:
			t.Fatalf("no %q event ever arrived from the fire seam", want)
		}
	}
}

// The seam's headline: what the run learned about itself reaches the surface as data on the Event —
// the answer, the turn count, the record it left — so a Driver can show the Firing's result without
// decoding a saved record, and without a seam of its own onto the runner.
func TestAFiringsAnswerAndStatsCrossTheFireSeam(t *testing.T) {
	t.Parallel()

	up := firingUpstream(t, "the build is green")
	h := newScheduleHarness(t, up.URL)

	h.fire(t)
	ev := h.await(t, schedule.EventCompleted)
	if ev.Outcome.FinalText != "the build is green" {
		t.Errorf("Outcome.FinalText = %q, want the firing's answer %q — the answer never crossed the "+
			"seam, so the chat has nothing to show", ev.Outcome.FinalText, "the build is green")
	}
	if ev.Outcome.Turns != 1 {
		t.Errorf("Outcome.Turns = %d, want 1 for a single-reply firing", ev.Outcome.Turns)
	}
	if ev.Outcome.Denied != 0 {
		t.Errorf("Outcome.Denied = %d, want 0; this firing asked for nothing gated", ev.Outcome.Denied)
	}
	if ev.Outcome.RecordID == "" || ev.Outcome.Title == "" {
		t.Errorf("Outcome record pointer = (%q, %q), want the saved record's id and title",
			ev.Outcome.RecordID, ev.Outcome.Title)
	}
}

// A Firing that dies mid-run still reports what it salvaged. The partial record used to be
// reachable only by parsing the error text; it now rides the Outcome BESIDE the error, which is
// what lets a surface point a human at the half-run it already announced.
func TestAFailedFiringStillCarriesWhatItSalvaged(t *testing.T) {
	t.Parallel()

	// The failure a Firing actually dies of: its Driver going away mid-run (ADR 0033 — a Schedule
	// dies with the TUI). An upstream that never answers — a hang turn, which writes nothing once
	// the firing's context dies and the request dies with it — holds the run open until Close
	// cancels it, and run.Once words that cancellation as the error while still saving what it had.
	up := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{Hang: time.Minute}}})

	h := newScheduleHarness(t, up.URL)
	h.fire(t)
	awaitRequest(t, up)
	h.scheduler.Close() // the Driver going away, which cancels the run in flight

	ev := h.await(t, schedule.EventFailed)
	if ev.Err == nil {
		t.Fatal("the failed event carries no error")
	}
	if ev.Outcome.RecordID == "" {
		t.Fatal("Outcome.RecordID is empty on a failed firing that saved a partial record; the " +
			"surface can only reach it by parsing the error text")
	}

	metas, err := h.store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 || metas[0].ID != ev.Outcome.RecordID {
		t.Fatalf("the store holds %d records; the reported id %q must name the partial one",
			len(metas), ev.Outcome.RecordID)
	}
	if ev.Outcome.Title != metas[0].Title {
		t.Errorf("Outcome.Title = %q, want the partial record's %q", ev.Outcome.Title, metas[0].Title)
	}
	if !strings.Contains(ev.Err.Error(), ev.Outcome.RecordID) {
		t.Errorf("the error %q no longer names the partial record; a Driver that reads only the "+
			"wording lost it", ev.Err)
	}
}

// The Gate is the whole of decision 7: a due Firing waits for the human's session to be quiescent,
// and lets go the moment it is. The three cells are the ones that matter — the open start, the held
// wait and its release, and the cancellation that must not leave a waiter behind for Close to join.
func TestIdleGateHoldsAFiringUntilTheSessionIsQuiescent(t *testing.T) {
	t.Parallel()

	t.Run("a session that has said nothing is already quiescent", func(t *testing.T) {
		t.Parallel()
		if err := newIdleGate().wait(context.Background()); err != nil {
			t.Fatalf("wait on a fresh gate: %v; want an immediate release", err)
		}
	})

	t.Run("a busy session holds the firing until it goes idle", func(t *testing.T) {
		t.Parallel()
		gate := newIdleGate()
		gate.report(true)

		released := make(chan error, 1)
		go func() { released <- gate.wait(context.Background()) }()

		select {
		case err := <-released:
			t.Fatalf("wait returned %v while the session was busy; want it held", err)
		case <-time.After(gateSettleWindow):
		}

		gate.report(false)
		select {
		case err := <-released:
			if err != nil {
				t.Fatalf("wait after the idle report: %v; want a release", err)
			}
		case <-time.After(testtime.Budget(time.Second)):
			t.Fatal("wait did not return after the session reported idle")
		}
	})

	t.Run("a stopped schedule takes its waiter with it", func(t *testing.T) {
		t.Parallel()
		gate := newIdleGate()
		gate.report(true)

		ctx, cancel := context.WithCancel(context.Background())
		released := make(chan error, 1)
		go func() { released <- gate.wait(ctx) }()
		cancel()

		select {
		case err := <-released:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("wait returned %v; want the context's own error, which is what lets Close join", err)
			}
		case <-time.After(testtime.Budget(time.Second)):
			t.Fatal("wait ignored its cancelled context; Close would hang on this waiter")
		}
	})
}

// The wiring-level claim: runRoot hands the renderer a live scheduler plus the two values that
// answer it, and the whole thing is closed when the TUI returns — a TUI-hosted Schedule dies with
// the TUI, which is exactly what makes v1 honest about persistence.
func TestRunRootWiresTheSchedulerAndClosesItWithTheTUI(t *testing.T) {
	t.Parallel()

	var opts tui.Options
	var addErr error
	var id string
	var live int
	launch := func(_ context.Context, _ tui.Engine, _ *tui.Bridge, o tui.Options) error {
		opts = o
		if o.Schedules == nil {
			return nil
		}
		id, addErr = o.Schedules.Add(schedule.Spec{
			Name:   "Nightly build",
			Cycle:  time.Hour,
			Prompt: "check the build",
			Mode:   domain.ModePlan,
		})
		live = len(o.Schedules.List())
		return nil
	}

	err := runRoot(context.Background(), config.Options{
		Endpoint:           "http://127.0.0.1:1111",
		Model:              "fake",
		StartupEntry:       config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
		Mode:               "ask-before",
		Workspace:          t.TempDir(),
		ConfigDir:          t.TempDir(),
		ConfineToWorkspace: false, // the one ladder cell that is the same on every host
	}, launch)
	if err != nil {
		t.Fatalf("runRoot: %v", err)
	}

	if opts.Schedules == nil {
		t.Fatal("tui.Options.Schedules is nil; /schedule would report scheduling unavailable")
	}
	if opts.ReportActivity == nil {
		t.Fatal("tui.Options.ReportActivity is nil; the Gate would never learn the session went idle")
	}
	if opts.ScheduleAutoBlocked != "" {
		t.Errorf("ScheduleAutoBlocked = %q on an unconfined host; auto is the user's own opt-in there",
			opts.ScheduleAutoBlocked)
	}
	if addErr != nil || id == "" {
		t.Fatalf("Add through the wired seam = (%q, %v); want a live schedule", id, addErr)
	}
	if live != 1 {
		t.Errorf("List() reported %d live schedules inside the TUI, want 1", live)
	}

	// runRoot has returned, so its deferred Close has run: the scheduler accepts nothing further and
	// holds nothing. Close also joins every goroutine it started, which is what keeps this test
	// meaningful under -race.
	if _, err := opts.Schedules.Add(schedule.Spec{
		Cycle: time.Hour, Prompt: "after the tui", Mode: domain.ModePlan,
	}); !errors.Is(err, schedule.ErrClosed) {
		t.Errorf("Add after the TUI returned = %v, want ErrClosed — the schedules outlived their driver", err)
	}
	if got := opts.Schedules.List(); len(got) != 0 {
		t.Errorf("List() after the TUI returned holds %d schedules, want none", len(got))
	}
}

// The host predicate the wiring reads is the platform backend's own, so the value the renderer gets
// is about THIS machine rather than a guess. It is asserted as an identity rather than a verdict:
// the verdict differs between a fencing host and a container, and both are correct.
func TestScheduleAutoBlockedFollowsTheHostBackend(t *testing.T) {
	t.Parallel()
	caps := platform.NewConfiner().Capabilities()
	if blocked := scheduleAutoBlocked("landlock", caps, true) != ""; blocked == caps.AutoEligible() {
		t.Errorf("auto blocked=%v on a host reporting AutoEligible=%v; the two must be opposites",
			blocked, caps.AutoEligible())
	}
}

// ----------------------------------------------------------------------------
// The composition the two halves' unit tests cannot see
// ----------------------------------------------------------------------------

// loopSender is tea.Program.Send's blocking discipline without a terminal: an unbuffered channel
// that only the program's Update loop drains. The real Send is exactly this (charm.land/bubbletea
// tea.go: `case p.msgs <- msg`), and it is the reason a Notify called on the Update goroutine
// hangs the whole program rather than merely arriving late.
type loopSender struct{ msgs chan tea.Msg }

func (s loopSender) Send(msg tea.Msg) { s.msgs <- msg }

// A Schedule created from the Update loop must not hang the program.
//
// This is the composition neither half's own tests can reach: internal/tui drives a fake Scheduler
// that never emits, and internal/schedule drives a buffered recorder that never blocks, so both
// suites pass while the two together deadlock. `/schedule 10m ...` was that deadlock — Add emitted
// EventCreated on its caller's goroutine, the caller was the Update loop, and Bridge.NotifySchedule
// waited for the loop to take a message it could only take after Add returned.
//
// The Update loop is simulated rather than run because the claim is about ONE goroutine: whatever
// creates a Schedule must be free to go on draining messages afterwards.
func TestCreatingAScheduleFromTheUpdateLoopDoesNotHangTheProgram(t *testing.T) {
	t.Parallel()

	bridge := tui.NewBridge()
	sender := loopSender{msgs: make(chan tea.Msg)}
	bridge.Bind(sender)

	schedules, err := schedule.New(schedule.Config{
		Fire:   func(context.Context, schedule.Firing) (schedule.Outcome, error) { return schedule.Outcome{}, nil },
		Notify: bridge.NotifySchedule,
	})
	if err != nil {
		t.Fatalf("schedule.New: %v", err)
	}
	t.Cleanup(schedules.Close)

	// The Update loop: it is INSIDE this call, so it is not draining sender.msgs meanwhile —
	// precisely the state the TUI is in while folding a submitted /schedule line.
	type result struct {
		id  string
		err error
	}
	done := make(chan result, 1)
	go func() {
		id, addErr := schedules.Add(schedule.Spec{
			Cycle: 10 * time.Minute, Prompt: "What time is it?", Mode: domain.ModePlan,
		})
		done <- result{id, addErr}
	}()

	var got result
	select {
	case got = <-done:
	case <-time.After(testtime.Budget(3 * time.Second)):
		t.Fatal("Add never returned from the Update loop: the program is deadlocked, " +
			"which is what /schedule 10m did to the TUI")
	}
	if got.err != nil {
		t.Fatalf("Add: %v", got.err)
	}

	// The loop resumes draining, and the notice it was never able to take now arrives.
	select {
	case msg := <-sender.msgs:
		if msg == nil {
			t.Fatalf("scheduler notice = %#v, want a message the Update loop can fold", msg)
		}
	case <-time.After(testtime.Budget(3 * time.Second)):
		t.Fatal("no scheduler notice ever reached the program")
	}

	// Stop is the same hazard on the same goroutine, and must clear it the same way.
	stopped := make(chan error, 1)
	go func() { stopped <- schedules.Stop(got.id) }()
	select {
	case stopErr := <-stopped:
		if stopErr != nil {
			t.Fatalf("Stop: %v", stopErr)
		}
	case <-time.After(testtime.Budget(3 * time.Second)):
		t.Fatal("Stop never returned from the Update loop: the program is deadlocked")
	}
	go func() {
		for range sender.msgs {
		}
	}()
}

// A Firing raised inside a live session spends NO round trip of its own (design call 4): the session
// is already talking to that server, so it hands the composer its own observation — the width it
// resolves and the effort wire shape its heartbeat saw — with an empty failure. That is the one
// Driver where the shared beat is a hand-over rather than a probe, and the assertion is both halves:
// no beat of its own is taken, and the values that reach the Config are the session's. The first
// half is proven by the binding itself: the Firing is bound to `http://bound.invalid`, where a real
// beat (observeServer) would find nothing and refuse the run, so a Firing that ran took none.
//
// Composed against a runner injected on the wiring (scheduleWiring.runner) rather than a live model,
// exactly as the width test above does.
func TestScheduleFiringTakesNoBeatOfItsOwn(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	stub := &stubRunner{}

	live := newLiveSettings(config.Options{}, config.ProjectOffer{})
	live.observe(32768, provider.EffortDialectOpenAI)
	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   live,
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 6 },
	}

	if _, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan}); err != nil {
		t.Fatalf("fire: %v; a Firing refused here took a beat of its own against a box that is not there — "+
			"it must hand over the observation this session is already holding rather than spend a round "+
			"trip on the Scheduler's goroutine", err)
	}
	if got := stub.spec.Config.ParallelAgents; got != 6 {
		t.Errorf("the firing runs at ParallelAgents = %d, want the session's wired width 6", got)
	}
	if got := stub.spec.Config.EffortDialect; got != domain.EffortDialectOpenAI {
		t.Errorf("the firing speaks EffortDialect %q, want the %q this session's own beat observed",
			got, domain.EffortDialectOpenAI)
	}
}

// A Firing raised from the TUI binds the window this session's beats observed when nothing pins one —
// pin, else observed, the rule the session's own rebind binds by (ADR 0024 decision 6, amended
// 2026-10-08). The observation reaches the composer on the handed-over beat rather than through a
// round trip of its own (TestScheduleFiringTakesNoBeatOfItsOwn), so a session that has seen its
// server name a window hands that window on, a pin still outranks it, and a session no beat has
// named a window to yet leaves the Firing's window unknown.
func TestScheduleFiringBindsTheSessionsObservedWindow(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name       string
		pinned     int
		observed   int
		wantWindow int
	}{
		{name: "an unpinned session hands on the window its beats observed", observed: 1048576, wantWindow: 1048576},
		{name: "a pin outranks the observation", pinned: 32768, observed: 1048576, wantWindow: 32768},
		{name: "no observation leaves the window unknown", wantWindow: 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			roots, err := resolveRoots(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			stub := &stubRunner{}

			live := newLiveSettings(config.Options{ContextWindow: tt.pinned}, config.ProjectOffer{})
			live.observe(tt.observed, provider.EffortDialectNone)
			w := scheduleWiring{
				runner: stub.once,
				roots:  roots,
				live:   live,
				binding: func() upstreamBinding {
					return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
				},
				width: func() int { return 1 },
			}

			firing := schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan}
			if _, err := w.fire(context.Background(), firing); err != nil {
				t.Fatalf("fire: %v", err)
			}
			if !stub.called {
				t.Fatal("the firing composed no run at all")
			}
			if got := stub.spec.Config.Context.MaxContextTokens; got != tt.wantWindow {
				t.Errorf("the firing runs at Context.MaxContextTokens = %d, want %d — pin %d, observed %d; "+
					"a Firing binds the pin, else the window the session observed",
					got, tt.wantWindow, tt.pinned, tt.observed)
			}
		})
	}
}

// A Firing raised while the latched State says the server is ABSENT — no HTTP reply — is refused up
// front, with the sentence a send earns at the prompt and `apogee headless` prints
// (notice.ServerOffline) — never run against a dead endpoint to fail at its first request. The State
// is the TUI's own, latched host-side through the same seam tui.Options.ReportUpstream is wired to
// (upstreamLatch.report): this Driver re-derives nothing from raw beats. The error fire RETURNS is
// asserted, as headless's test does — how the transcript renders it is the scheduler's, not this
// seam's.
//
// The gate is the one headless and the daemon refuse on (Beat.State.Answered), so a server that
// ANSWERED runs even while the footer says offline: a 401 and a server still loading its model are
// not absent. A latch that moved from Rejected to Absent while the footer stayed offline refuses
// on the Absent it now holds. A latch nothing has reported to, and the back-up report, both let the
// Firing run: no observation is no refusal.
//
// Composed against a runner injected on the wiring (scheduleWiring.runner) rather than a live model,
// exactly as the width test above does.
func TestScheduleFiringRefusesWhenOffline(t *testing.T) {
	t.Parallel()

	const endpoint = "http://bound.invalid"
	tests := []struct {
		name    string
		report  func(latch *upstreamLatch)
		wantErr string
	}{
		{
			name:    "absent, with the monitor's words",
			report:  func(latch *upstreamLatch) { latch.report(heartbeat.Absent, "connection refused") },
			wantErr: notice.ServerOffline(endpoint, "connection refused"),
		},
		{
			name:    "absent, with nothing to say about it",
			report:  func(latch *upstreamLatch) { latch.report(heartbeat.Absent, "") },
			wantErr: notice.ServerOffline(endpoint, ""),
		},
		{
			name: "a 401 server that then went absent, the footer offline throughout",
			report: func(latch *upstreamLatch) {
				latch.report(heartbeat.Rejected, "upstream HTTP 401")
				latch.report(heartbeat.Absent, "connection refused")
			},
			wantErr: notice.ServerOffline(endpoint, "connection refused"),
		},
		{
			name:   "offline on a 401 server runs",
			report: func(latch *upstreamLatch) { latch.report(heartbeat.Rejected, "upstream HTTP 401") },
		},
		{
			name:   "offline on a loading server runs",
			report: func(latch *upstreamLatch) { latch.report(heartbeat.Loading, "Loading model") },
		},
		{
			name:   "no verdict published yet runs",
			report: func(*upstreamLatch) {},
		},
		{
			name: "back online runs",
			report: func(latch *upstreamLatch) {
				latch.report(heartbeat.Absent, "timeout")
				latch.report(heartbeat.Up, "")
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			roots, err := resolveRoots(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			stub := &stubRunner{res: run.Result{Turns: 1, FinalText: "the answer"}}

			latch := newUpstreamLatch()
			tc.report(latch)
			w := scheduleWiring{
				runner: stub.once,
				roots:  roots,
				live:   newLiveSettings(config.Options{}, config.ProjectOffer{}),
				binding: func() upstreamBinding {
					return upstreamBinding{Dial: apogee.Dial{Endpoint: endpoint}, Model: "bound-model"}
				},
				width:    func() int { return 1 },
				upstream: latch,
			}

			out, err := w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan})

			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("fire: %v", err)
				}
				if !stub.called || out.FinalText != "the answer" {
					t.Errorf("called = %v, Outcome = %+v; want the run to have gone ahead", stub.called, out)
				}
				return
			}
			if stub.called {
				t.Fatal("the firing ran against a server the latch holds absent; want it refused up front")
			}
			if err == nil || err.Error() != tc.wantErr {
				t.Errorf("err = %v; want %q verbatim — the sentence a send earns and headless prints", err, tc.wantErr)
			}
			if out.RecordID != "" {
				t.Errorf("Outcome.RecordID = %q on a refusal; nothing was sent, so nothing was saved", out.RecordID)
			}
		})
	}
}

// An unbound session — no model, its first beat not yet bound — against a server that ANSWERED
// (a 401, a load still running) has nothing to send as, and is refused as headless and the daemon
// refuse the same Firing: with firingNoActiveModel and the beat's own words, never with the
// absent-server sentence, since the server is there. Parity with those Drivers is the point: the
// latched State reaches firingConfig as the beat they would have taken themselves.
func TestScheduleFiringUnboundAnsweredRefusesNoActiveModel(t *testing.T) {
	t.Parallel()

	const endpoint = "http://bound.invalid"
	for _, tc := range []struct {
		name    string
		state   heartbeat.State
		failure string
	}{
		{name: "rejected", state: heartbeat.Rejected, failure: "upstream HTTP 401"},
		{name: "loading", state: heartbeat.Loading, failure: "Loading model"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			roots, err := resolveRoots(t.TempDir(), t.TempDir())
			if err != nil {
				t.Fatalf("resolveRoots: %v", err)
			}
			stub := &stubRunner{res: run.Result{Turns: 1, FinalText: "the answer"}}

			latch := newUpstreamLatch()
			latch.report(tc.state, tc.failure)
			w := scheduleWiring{
				runner:   stub.once,
				roots:    roots,
				live:     newLiveSettings(config.Options{}, config.ProjectOffer{}),
				binding:  func() upstreamBinding { return upstreamBinding{Dial: apogee.Dial{Endpoint: endpoint}} },
				width:    func() int { return 1 },
				upstream: latch,
			}

			_, err = w.fire(context.Background(), schedule.Firing{Prompt: "check the build", Mode: domain.ModePlan})

			if stub.called {
				t.Fatal("the firing ran with no model bound; want it refused before anything is sent")
			}
			if !errors.Is(err, errFiringNoActiveModel) {
				t.Fatalf("err = %v; want firingNoActiveModel — the server answered, so it is not absent", err)
			}
			if !strings.Contains(err.Error(), tc.failure) {
				t.Errorf("err = %v; want the beat's own words %q appended", err, tc.failure)
			}
			if strings.Contains(err.Error(), notice.ServerOffline(endpoint, tc.failure)) {
				t.Errorf("err = %v; an answered server must not be refused as offline", err)
			}
		})
	}
}

// A Firing raised inside a session composes its Reactions from the list the session is running NOW
// — the one a config reload wrote back through setReactionLanes — and never from the list the process
// launched with (ADR 0037: a Firing sees what the session sees). The two entries write different
// markers, so a Runner built from the boot list fails on both halves at once.
func TestScheduleFiringFiresTheReloadedHookList(t *testing.T) {
	t.Parallel()

	requireHookShell(t)

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	dir := t.TempDir()
	bootMarker, reloadedMarker := filepath.Join(dir, "boot.json"), filepath.Join(dir, "reloaded.json")
	recorder := func(name, marker string) domain.Reaction {
		return domain.Reaction{
			ID:      name,
			Origin:  domain.OriginUser,
			Class:   domain.ClassObserve,
			On:      []reactions.Event{reactions.ExchangeFinished},
			Handler: domain.ArgvHandler{Argv: []string{"sh", "-c", `cat > "$0"`, marker}},
			Timeout: 10 * time.Second,
		}
	}

	stub := &stubRunner{emit: func(sink domain.EventSink) {
		sink.Emit(domain.TurnEvent{Status: domain.StatusExchangeComplete})
	}}

	live := newLiveSettings(
		config.Options{Reactions: []domain.Reaction{recorder("boot", bootMarker)}}, config.ProjectOffer{})
	live.setReactionLanes([]domain.Reaction{recorder("reloaded", reloadedMarker)}, nil)

	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   live,
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 1 },
	}
	if _, err := w.fire(context.Background(), schedule.Firing{
		ScheduleID:   "sch-1-abcd",
		ScheduleName: "Nightly build",
		Prompt:       "check the build",
		Mode:         domain.ModePlan,
	}); err != nil {
		t.Fatalf("fire: %v", err)
	}

	payload := readHookPayload(t, reloadedMarker)
	if payload.Reaction != "reloaded" {
		t.Errorf("the payload names the Reaction %q, want the reloaded entry's own name",
			payload.Reaction)
	}
	if payload.Schedule == nil || payload.Schedule.Name != "Nightly build" {
		t.Errorf("the payload names the Schedule %+v, want the Firing's own", payload.Schedule)
	}
	if _, err := os.Stat(bootMarker); err == nil {
		t.Error("the boot list's Reaction fired; a Firing must run the Reactions the session " +
			"is running now")
	}
}

// The SYNC half of that same promise: the `gate:` and `advise:` entries the session is answering to
// travel with a Firing it raises. They reach the run through the Spec's Generation rather than the
// Runner (a Firing builds its Agent inside run.Once), so this asserts the seam the Driver actually
// fills — each lane in its own member, the observe lane never leaking into the sync lane, and the
// sync lane never dropped on the floor.
func TestScheduleFiringCarriesTheSessionsSyncLane(t *testing.T) {
	t.Parallel()

	roots, err := resolveRoots(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	gate := domain.Reaction{
		ID:      "warden",
		Origin:  domain.OriginUser,
		Class:   domain.ClassGate,
		On:      []reactions.Event{domain.MomentPreToolExec},
		Handler: domain.ArgvHandler{Argv: []string{"/bin/sh", "-c", "echo deny"}},
		Timeout: 5 * time.Second,
	}
	observe := domain.Reaction{
		ID:      "notify",
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []reactions.Event{reactions.ExchangeFinished},
		Handler: domain.ArgvHandler{Argv: []string{"apogee-test-hook"}},
		Timeout: time.Second,
	}

	stub := &stubRunner{}

	live := newLiveSettings(config.Options{}, config.ProjectOffer{})
	live.setReactionLanes([]domain.Reaction{observe}, []domain.Reaction{gate})

	w := scheduleWiring{
		runner: stub.once,
		roots:  roots,
		live:   live,
		binding: func() upstreamBinding {
			return upstreamBinding{Dial: apogee.Dial{Endpoint: "http://bound.invalid"}, Model: "bound-model"}
		},
		width: func() int { return 1 },
	}
	if _, err := w.fire(context.Background(), schedule.Firing{
		ScheduleID:   "sch-1-abcd",
		ScheduleName: "Nightly build",
		Prompt:       "check the build",
		Mode:         domain.ModePlan,
	}); err != nil {
		t.Fatalf("fire: %v", err)
	}

	if sync := stub.spec.Generation.Sync; len(sync) != 1 || sync[0].ID != "warden" {
		t.Errorf("Spec.Generation.Sync = %+v, want the session's one gate: entry and nothing else", sync)
	}
	if observe := stub.spec.Generation.Observe; len(observe) != 1 || observe[0].ID != "notify" {
		t.Errorf("Spec.Generation.Observe = %+v, want the session's one observe entry and nothing else", observe)
	}
	if stub.spec.Config.Reactions != nil {
		t.Errorf("Config.Reactions = %+v, want nil — the sync lane takes ONE route into a Firing, "+
			"and a list written to both would arm every entry twice", stub.spec.Config.Reactions)
	}
}

// A `/schedule` Firing dials no MCP server, so its advise mcp: entry is said to be inert on the
// session's own notice line (scheduleWiring.notifyHook, which reaches raise as firingInputs.report)
// — the line this Driver tells a Reaction's trouble on, since fire drops raise's notices slice.
func TestAScheduleFiringReportsAnInertMCPEntry(t *testing.T) {
	t.Parallel()

	up := firingUpstream(t, "the build is green")
	notices := &noticeRecorder{}
	h := newScheduleHarness(t, up.URL, func(w *scheduleWiring) {
		opts := config.Options{}
		opts.Reactions = []domain.Reaction{mcpReaction("status", domain.ClassAdvise, domain.MomentSessionStarted, "status")}
		w.live = newLiveSettings(opts, config.ProjectOffer{})
		w.notifyHook = notices.report
	})

	h.fire(t)
	h.await(t, schedule.EventCompleted)

	want := []string{`reaction "status": its mcp: handler is inert here — MCP servers are not connected in this run`}
	if got := notices.said(); !slices.Equal(got, want) {
		t.Errorf("the session's notice line was told %q, want %q", got, want)
	}
}
