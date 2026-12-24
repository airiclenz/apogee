package agent

// The anytime-safe setters the settings surface drives mid-session — SetReactions,
// SetCompactionEnabled and SetContextFiles (the SetMode/SetConfineToWorkspace class). What each
// test pins is the CONSUMPTION BOUNDARY: Bypass lands at the next reaction evaluation, the
// auto-Compaction gate at the next fold decision, and the context-file names only at the next
// session boundary — deliberately NOT at once, so a session keeps seeding byte-identical content.

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
)

// gateRow is a bare armed Reaction: the Bypass gate reads nothing but the Class, so no handler
// implementation is needed to probe it.
func gateRow(id string, class domain.Class) domain.Reaction {
	return domain.Reaction{ID: id, Origin: domain.OriginUser, Class: class}
}

// swapBypass moves Bypass alone through the ONE live-swap door: read the whole Generation, edit
// the copy, hand it back (ADR 0076 A8). Every caller of the retired SetBypass wrapper now does
// this for itself, and the suites that probe the gate share it so they read as one idiom.
func swapBypass(t *testing.T, a *Agent, on bool) {
	t.Helper()
	gen := a.Generation()
	gen.Bypass = on
	mustSetReactions(t, a, gen)
}

// TestAgentSetBypassFlipsTheGateBetweenEvaluations proves a runtime Bypass swap changes the skip
// decision on the SAME Agent with no rebuild, and that the class exemption (ADR 0076 D9) holds on
// both sides of the flip: switching Bypass on never withdraws an observe or gate Reaction.
func TestAgentSetBypassFlipsTheGateBetweenEvaluations(t *testing.T) {
	t.Parallel()

	tests := []struct {
		title        string
		class        domain.Class
		wantUnderOff bool // skipped with Bypass off
		wantUnderOn  bool // skipped with Bypass on
	}{
		{title: "advise", class: domain.ClassAdvise, wantUnderOff: false, wantUnderOn: true},
		{title: "shape (view)", class: domain.ClassShapeView, wantUnderOff: false, wantUnderOn: true},
		{title: "observe survives", class: domain.ClassObserve, wantUnderOff: false, wantUnderOn: false},
	}
	for _, tc := range tests {
		t.Run(tc.title, func(t *testing.T) {
			t.Parallel()
			a, err := newAgent(baseConfig(&recordingSink{}), echoResponder(t, "ok"))
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			row := gateRow("probe", tc.class)

			if got := a.bypassSkips(row); got != tc.wantUnderOff {
				t.Fatalf("bypassSkips at construction = %t, want %t", got, tc.wantUnderOff)
			}

			swapBypass(t, a, true)

			if got := a.bypassSkips(row); got != tc.wantUnderOn {
				t.Fatalf("bypassSkips with Bypass swapped on = %t, want %t", got, tc.wantUnderOn)
			}

			swapBypass(t, a, false)

			if got := a.bypassSkips(row); got != tc.wantUnderOff {
				t.Fatalf("bypassSkips with Bypass swapped off = %t, want %t again", got, tc.wantUnderOff)
			}
		})
	}
}

// TestAgentSetBypassObservedByTheNextHookFire drives the switch through real dispatch: an armed
// shape-view Reaction fires in the first Exchange and is gone from the next one, while the observe
// Reaction beside it keeps firing. It pins the wiring end to end — dispatch reads the LIVE flag,
// not cfg's construction seed.
func TestAgentSetBypassObservedByTheNextHookFire(t *testing.T) {
	nudged, offRamped := 0, 0
	cfg := baseConfig(&recordingSink{})
	cfg.Reactions = []domain.Reaction{
		recordingReaction("nudge", domain.ClassShapeView, &nudged),
		countingReaction("offramp", domain.ClassObserve, &offRamped),
	}
	a, err := newAgent(cfg, echoResponder(t, "ok"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	_ = runExchange(t, a, "first")
	if nudged != 1 || offRamped != 1 {
		t.Fatalf("before the switch: the shape-view Reaction fired %d times, the observe one %d; want 1 and 1", nudged, offRamped)
	}

	swapBypass(t, a, true)

	_ = runExchange(t, a, "second")
	if nudged != 1 {
		t.Errorf("the shape-view Reaction fired %d times in total; want 1 — Bypass must drop it from the next Moment", nudged)
	}
	if offRamped != 2 {
		t.Errorf("the observe Reaction fired %d times in total; want 2 — Bypass never switches observe off", offRamped)
	}
}

// TestSetReactionsSwapsFloorAndBypassAtomically drives the ONE swap seam against a concurrent
// cascade under the race detector. The generation is a compound value now — Floor, Bypass and
// the context-fill notice switch under one lock, with the builtin ladder rebuilt from the Floor
// and the switch (ADR 0076 A8, ADR 0077) — so the setter races both the per-Moment Bypass read
// and the ladder read fire takes, which is what the old per-field locks could not cover. It
// asserts nothing beyond "no data race and every switch lands": that is the whole point of a
// swap that must never be observed half applied.
func TestSetReactionsSwapsFloorAndBypassAtomically(t *testing.T) {
	a, err := newAgent(baseConfig(&recordingSink{}), echoResponder(t, "ok"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	const iters = 500
	generations := []domain.Generation{
		{},
		{Bypass: true, Floor: domain.FloorConfig{DisableToolLoopBreaker: true}},
		{Floor: domain.FloorConfig{DisableReadCache: true, DisableToolResultCap: true}},
		{Bypass: true},
		{ContextFillNotice: true},
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < iters; i++ {
			if err := a.SetReactions(generations[i%len(generations)]); err != nil {
				t.Errorf("SetReactions: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < iters; i++ {
			if _, err := a.fire(context.Background(), domain.MomentPostResponse, postResponse(true)); err != nil {
				t.Errorf("fire: %v", err)
				return
			}
			_ = a.Generation()
		}
	}()
	wg.Wait()

	// The last generation installed is what the Agent runs, all three switches of it.
	want := domain.Generation{Bypass: true, Floor: domain.FloorConfig{DisableToolCallSalvage: true}, ContextFillNotice: true}
	mustSetReactions(t, a, want)
	got := a.Generation()
	if got.Floor != want.Floor || got.Bypass != want.Bypass || got.ContextFillNotice != want.ContextFillNotice {
		t.Errorf("Generation() = %+v, want %+v", got, want)
	}
	if ids := builtinIDs(a); slices.Contains(ids, guardToolCallSalvage) {
		t.Errorf("ladder = %v, want the salvage guard switched out of it", ids)
	}
}

// shipOffKeys names the six ship-off keys' Generation and Config fields for the tests that carry
// them along the live and construction paths: each key reaches the Agent as one field, and
// nothing in this build reads it yet.
var shipOffKeys = []struct {
	name   string
	setGen func(*domain.Generation, bool)
	getGen func(domain.Generation) bool
	setCfg func(*domain.Config, bool)
}{
	{
		name:   "stable-system-message",
		setGen: func(g *domain.Generation, on bool) { g.StableSystemMessage = on },
		getGen: func(g domain.Generation) bool { return g.StableSystemMessage },
		setCfg: func(c *domain.Config, on bool) { c.StableSystemMessage = on },
	},
	{
		name:   "git-tools-need-repo",
		setGen: func(g *domain.Generation, on bool) { g.GitToolsNeedRepo = on },
		getGen: func(g domain.Generation) bool { return g.GitToolsNeedRepo },
		setCfg: func(c *domain.Config, on bool) { c.GitToolsNeedRepo = on },
	},
	{
		name:   "empty-retry-ladder",
		setGen: func(g *domain.Generation, on bool) { g.EmptyRetryLadder = on },
		getGen: func(g domain.Generation) bool { return g.EmptyRetryLadder },
		setCfg: func(c *domain.Config, on bool) { c.EmptyRetryLadder = on },
	},
	{
		name:   "first-write-nudge",
		setGen: func(g *domain.Generation, on bool) { g.FirstWriteNudge = on },
		getGen: func(g domain.Generation) bool { return g.FirstWriteNudge },
		setCfg: func(c *domain.Config, on bool) { c.FirstWriteNudge = on },
	},
	{
		name:   "reasoning-off-after-stall",
		setGen: func(g *domain.Generation, on bool) { g.ReasoningOffAfterStall = on },
		getGen: func(g domain.Generation) bool { return g.ReasoningOffAfterStall },
		setCfg: func(c *domain.Config, on bool) { c.ReasoningOffAfterStall = on },
	},
	{
		name:   "reasoning-off-until-exchange-end",
		setGen: func(g *domain.Generation, on bool) { g.ReasoningOffUntilExchangeEnd = on },
		getGen: func(g domain.Generation) bool { return g.ReasoningOffUntilExchangeEnd },
		setCfg: func(c *domain.Config, on bool) { c.ReasoningOffUntilExchangeEnd = on },
	},
}

// TestAgentShipOffKeySeedsTheGeneration proves each ship-off key's construction Config field is
// the live Generation's seed, and that a bare Config leaves it off.
func TestAgentShipOffKeySeedsTheGeneration(t *testing.T) {
	for _, key := range shipOffKeys {
		t.Run(key.name, func(t *testing.T) {
			bare, err := newAgent(baseConfig(&recordingSink{}), echoResponder(t, "ok"))
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			if key.getGen(bare.Generation()) {
				t.Errorf("a bare Config seeds %s on, want it off", key.name)
			}
			cfg := baseConfig(&recordingSink{})
			key.setCfg(&cfg, true)
			seeded, err := newAgent(cfg, echoResponder(t, "ok"))
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			if !key.getGen(seeded.Generation()) {
				t.Errorf("Config.%s on does not reach the Agent's Generation", key.name)
			}
		})
	}
}

// TestAgentSetReactionsCarriesTheShipOffKey proves a live SetReactions swap moves each ship-off
// key on the Agent's Generation, on and back off, beside the fields the swap already carried — and
// leaves the builtin ladder exactly as it was, since none of the six is an enable-set input.
func TestAgentSetReactionsCarriesTheShipOffKey(t *testing.T) {
	for _, key := range shipOffKeys {
		t.Run(key.name, func(t *testing.T) {
			a, err := newAgent(baseConfig(&recordingSink{}), echoResponder(t, "ok"))
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			ladder := builtinIDs(a)

			gen := domain.Generation{Bypass: true, ContextFillNotice: true}
			key.setGen(&gen, true)
			mustSetReactions(t, a, gen)
			got := a.Generation()
			if !key.getGen(got) || !got.Bypass || !got.ContextFillNotice {
				t.Errorf("Generation() = %+v, want %s on beside Bypass and the notice switch", got, key.name)
			}

			gen = domain.Generation{}
			mustSetReactions(t, a, gen)
			if key.getGen(a.Generation()) {
				t.Errorf("Generation() still carries %s after a swap that switched it off", key.name)
			}
			key.setGen(&gen, true)
			mustSetReactions(t, a, gen)
			if ids := builtinIDs(a); !slices.Equal(ids, ladder) {
				t.Errorf("ladder = %v after a %s-only swap, want it unchanged at %v", ids, key.name, ladder)
			}
		})
	}
}

// TestAgentEmptyRetryLadderShipOffAccessorResolvesBypass proves the Agent's `empty-retry-ladder`
// accessor reads the live Generation: a SetReactions that switches the key on turns it on, and one
// that then switches Bypass on beside the key turns it back off.
func TestAgentEmptyRetryLadderShipOffAccessorResolvesBypass(t *testing.T) {
	a, err := newAgent(baseConfig(&recordingSink{}), echoResponder(t, "ok"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if a.emptyRetryLadder() {
		t.Fatalf("emptyRetryLadder() = true on a bare Config, want false")
	}

	mustSetReactions(t, a, domain.Generation{EmptyRetryLadder: true})
	if !a.emptyRetryLadder() {
		t.Errorf("emptyRetryLadder() = false after the key was switched on, want true")
	}

	mustSetReactions(t, a, domain.Generation{EmptyRetryLadder: true, Bypass: true})
	if a.emptyRetryLadder() {
		t.Errorf("emptyRetryLadder() = true under Bypass, want false")
	}
}

// TestAgentFirstWriteNudgeShipOffAccessorResolvesBypass proves the Agent's `first-write-nudge`
// accessor reads the live Generation: a SetReactions that switches the key on turns it on, and one
// that then switches Bypass on beside the key turns it back off.
func TestAgentFirstWriteNudgeShipOffAccessorResolvesBypass(t *testing.T) {
	a, err := newAgent(baseConfig(&recordingSink{}), echoResponder(t, "ok"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if a.firstWriteNudge() {
		t.Fatalf("firstWriteNudge() = true on a bare Config, want false")
	}

	mustSetReactions(t, a, domain.Generation{FirstWriteNudge: true})
	if !a.firstWriteNudge() {
		t.Errorf("firstWriteNudge() = false after the key was switched on, want true")
	}

	mustSetReactions(t, a, domain.Generation{FirstWriteNudge: true, Bypass: true})
	if a.firstWriteNudge() {
		t.Errorf("firstWriteNudge() = true under Bypass, want false")
	}
}

// TestAgentSetCompactionEnabledMovesTheAutoFoldGate proves the switch arms and disarms the
// automatic, budget-driven fold for the NEXT boundary: an over-budget history folds once the gate
// is switched on mid-session, and is sent whole once it is switched off — neither needs a rebuild.
func TestAgentSetCompactionEnabledMovesTheAutoFoldGate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		title            string
		seed             bool // cfg.Context.CompactionEnabled at construction
		set              bool // the value SetCompactionEnabled installs
		wantSummaryCalls int
	}{
		{title: "switched on arms the next fold", seed: false, set: true, wantSummaryCalls: 1},
		{title: "switched off disarms it", seed: true, set: false, wantSummaryCalls: 0},
	}
	for _, tc := range tests {
		t.Run(tc.title, func(t *testing.T) {
			t.Parallel()
			up := compactSpyResponder(t, "reply")
			cfg := autoCompactConfig(&recordingSink{})
			cfg.Context.CompactionEnabled = tc.seed
			a, err := newAgent(cfg, up)
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			seedLargeConv(a) // far past the History allocation for an 8k window

			a.SetCompactionEnabled(tc.set)

			if err := a.Submit(domain.UserInput{Text: "next"}); err != nil {
				t.Fatalf("Submit: %v", err)
			}
			if _, err := a.Step(context.Background()); err != nil {
				t.Fatalf("Step: %v", err)
			}

			if up.summaryCalls() != tc.wantSummaryCalls {
				t.Fatalf("summarizer calls = %d, want %d", up.summaryCalls(), tc.wantSummaryCalls)
			}
		})
	}
}

// TestAgentSetContextFilesLandsAtTheNextSessionBoundary pins the deliberate freeze: new names
// change nothing for the session in flight — the standing content stays byte-identical, so the
// server's prefix KV cache survives — and are picked up by the next boundary (/clear). It also
// pins the defensive copy: a caller mutating its own slice afterwards cannot reach the engine.
func TestAgentSetContextFilesLandsAtTheNextSessionBoundary(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	writeContextFile(t, dir, "A.md", "alpha conventions")
	writeContextFile(t, dir, "B.md", "beta conventions")

	a, err := newAgent(contextConfig(&recordingSink{}, dir, "A.md"), echoResponder(t, "ok"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if got := cachedContent(a.contextFiles, "A.md"); got != "alpha conventions" {
		t.Fatalf("cached A.md at construction = %q, want the seeded content", got)
	}

	names := []string{"B.md"}
	a.SetContextFiles(true, names)
	names[0] = "A.md" // the engine copied the list; a later caller mutation must not reach it

	if got := cachedContent(a.contextFiles, "A.md"); got != "alpha conventions" {
		t.Errorf("cached A.md after SetContextFiles = %q; the session's content must not move mid-session", got)
	}
	if got := cachedContent(a.contextFiles, "B.md"); got != "" {
		t.Errorf("B.md was folded in before the next boundary: %q", got)
	}

	if err := a.ClearContext(); err != nil {
		t.Fatalf("ClearContext: %v", err)
	}

	if got := cachedContent(a.contextFiles, "B.md"); got != "beta conventions" {
		t.Errorf("cached B.md after /clear = %q, want the new name's content", got)
	}
	if got := cachedContent(a.contextFiles, "A.md"); got != "" {
		t.Errorf("the replaced name survived the boundary: A.md = %q", got)
	}

	a.SetContextFiles(false, []string{"B.md"}) // enable false is the other spelling of "no names"
	if err := a.ClearContext(); err != nil {
		t.Fatalf("ClearContext after disabling: %v", err)
	}
	if len(a.contextFiles) != 0 {
		t.Errorf("context files still cached after SetContextFiles(false, …): %+v", a.contextFiles)
	}
}

// writeContextFile writes one workspace context file, failing the test if it cannot.
func writeContextFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// TestAgentAnytimeSettersConcurrent runs the three setters (the settings-surface side) against the
// worker-side live reads under the race detector, proving each lock covers its field. It asserts
// nothing beyond "no data race" — that is the whole point of a setter that lands mid-Step.
func TestAgentAnytimeSettersConcurrent(t *testing.T) {
	a, err := newAgent(contextConfig(&recordingSink{}, t.TempDir(), "A.md"), echoResponder(t, "ok"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	row := gateRow("probe", domain.ClassAdvise)

	const iters = 1000
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < iters; i++ {
			swapBypass(t, a, i%2 == 0)
			a.SetCompactionEnabled(i%2 == 0)
			a.SetContextFiles(i%2 == 0, []string{"A.md"})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < iters; i++ {
			_ = a.bypassSkips(row)
			_ = a.shouldAutoCompact()
			_ = a.contextFileList()
			_, _ = a.newChildAgent("call_sub", "the delegated task", "") // the spawn seam reads the live Bypass and Compaction gates too
		}
	}()
	wg.Wait()
}

// TestAgentSetParallelAgentsMovesTheFanOutWidth proves another anytime-safe setter: the Parallel
// agents cap (ADR 0039) is seeded from the construction Config and moved by SetParallelAgents with
// no rebuild — which is what a `/server` switch onto a differently-sized server, and a beat that
// observes one, both need. cfg.ParallelAgents stays the seed and is never read again.
func TestAgentSetParallelAgentsMovesTheFanOutWidth(t *testing.T) {
	t.Parallel()

	cfg := baseConfig(&recordingSink{})
	cfg.ParallelAgents = 3
	a, err := newAgent(cfg, compactSpyResponder(t, "reply"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	if got := a.parallelAgentsCap(); got != 3 {
		t.Errorf("seeded cap = %d, want the Config's 3", got)
	}

	// A move onto a server with no width to offer: serial, and stated as such rather than left at
	// the previous server's number.
	a.SetParallelAgents(1)
	if got := a.parallelAgentsCap(); got != 1 {
		t.Errorf("cap after SetParallelAgents(1) = %d, want 1", got)
	}

	a.SetParallelAgents(8)
	if got := a.parallelAgentsCap(); got != 8 {
		t.Errorf("cap after SetParallelAgents(8) = %d, want 8", got)
	}
}

// The setter is in the anytime-safe class, so it must be race-free against a concurrent read from
// the goroutine driving the loop — the property `-race` proves and a comment cannot.
func TestAgentSetParallelAgentsIsRaceFree(t *testing.T) {
	t.Parallel()

	cfg := baseConfig(&recordingSink{})
	a, err := newAgent(cfg, compactSpyResponder(t, "reply"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; i <= 200; i++ {
			a.SetParallelAgents(i)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = a.parallelAgentsCap()
		}
	}()
	wg.Wait()
}
