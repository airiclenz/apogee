package agent

// The ROUTED spawn (ADR 0045, plan item 4): what newChildAgent builds when a Delegation target is
// latched. subagent_test.go covers the fallback — no target, the child inherits the parent's
// Upstream and posture verbatim — so these tests own the other half: the dial facts, window,
// profile and posture a routed child takes from the target instead, and the boundary between the
// two (a latch swap reaches the spawns AFTER it, never the children already built).
//
// They drive newChildAgent directly rather than through a delegation, because the question is what
// the CONSTRUCTION produces; the loop-level behaviour of a nested Agent is already covered. Since
// ADR 0069 that constructor is the DEFAULT-SEAT wrapper — the seat the `sub-agents-server` key
// decides — so every test here asks what a delegation that names no seat builds, which is what they
// have always asked; seat_test.go owns the two seats a call may name instead.

import (
	"context"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// routedTarget is the usable Sub-agent server these tests route to: another box, another model,
// a smaller window, its own fan-out width, and a delimited-thinking profile the parent does not
// have (so "the child parses in the grunt model's dialect" is observable).
func routedTarget() *DelegationTarget {
	return &DelegationTarget{
		Dial: domain.Dial{
			Endpoint: "http://grunt.local:1111",
			APIKey:   "grunt-key",
		},
		Model:          "cheap-4b",
		ContextWindow:  32768,
		ParallelAgents: 3,
		Profile: domain.ModelProfile{Thinking: domain.ThinkingProfile{
			Style: domain.ThinkingDelimited,
			Start: "<think>",
			End:   "</think>",
		}},
	}
}

// routingParent builds a parent Agent with one tool, a scripted responder, and the session's own
// per-model bindings — the orchestrator side of the split, so every routed value below is visibly
// NOT the one the child would have inherited.
func routingParent(t *testing.T) *Agent {
	t.Helper()
	cfg := configWithTools(&recordingSink{}, fakeTool{name: "w"})
	cfg.Endpoint = "http://session.local:9999"
	cfg.APIKey = "session-key"
	cfg.Model = "smart-70b"
	cfg.Context.MaxContextTokens = 131072
	a, err := newAgent(cfg, scriptedResponder(t))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	return a
}

// spawn is the one-line child construction these tests repeat.
func spawn(t *testing.T, parent *Agent) *Agent {
	t.Helper()
	child, err := parent.newChildAgent("call_sub", "the delegated task", "")
	if err != nil {
		t.Fatalf("newChildAgent: %v", err)
	}
	return child
}

// TestRoutedSpawnBuildsFromTheTarget is the item's core acceptance: with a target latched the child
// is built against the SUB-AGENT server — its endpoint, key, model and window — on a provider client
// of its own rather than the parent's responder, and its parse seam speaks that model's dialect.
func TestRoutedSpawnBuildsFromTheTarget(t *testing.T) {
	t.Parallel()

	parent := routingParent(t)
	target := routedTarget()
	parent.SetDelegationTarget(target)

	child := spawn(t, parent)

	if child.cfg.Endpoint != target.Endpoint || child.cfg.APIKey != target.APIKey {
		t.Errorf("routed child dial facts = %q/%q, want the target's %q/%q",
			child.cfg.Endpoint, child.cfg.APIKey, target.Endpoint, target.APIKey)
	}
	if child.cfg.Model != target.Model {
		t.Errorf("routed child model = %q, want the target's %q", child.cfg.Model, target.Model)
	}
	if child.cfg.Context.MaxContextTokens != target.ContextWindow {
		t.Errorf("routed child window = %d, want the target's %d",
			child.cfg.Context.MaxContextTokens, target.ContextWindow)
	}
	// The child dials the Sub-agent server itself: a client built from the target, never the
	// session's responder. The parent's own Upstream is untouched by the routing.
	if child.seating.upstream.responder() == nil {
		t.Fatal("routed child has no Upstream")
	}
	if child.seating.upstream.responder() == parent.seating.upstream.responder() {
		t.Error("routed child reuses the parent's Upstream responder, want its own client on the target")
	}
	if _, ok := parent.seating.upstream.responder().(*scriptedUpstream); !ok {
		t.Errorf("parent Upstream = %T after a routed spawn, want its own scripted upstream untouched", parent.seating.upstream.responder())
	}
	// The profile rides the routing (ADR 0044/0045): the child's stripper is the target model's,
	// so a delimited thinking channel leaves the visible content in the CHILD even though the
	// parent has no thinking profile at all.
	if child.cfg.Profile.Thinking.Style != domain.ThinkingDelimited {
		t.Errorf("routed child profile thinking style = %q, want the target's delimited", child.cfg.Profile.Thinking.Style)
	}
	visible, reasoning := child.stripper.Strip("<think>plan it</think>the answer")
	if visible != "the answer" || reasoning != "plan it" {
		t.Errorf("routed child Strip = (%q, %q), want (%q, %q) — the target's profile is not in its parse seam",
			visible, reasoning, "the answer", "plan it")
	}
	if v, r := parent.stripper.Strip("<think>plan it</think>the answer"); v != "<think>plan it</think>the answer" || r != "" {
		t.Errorf("parent Strip = (%q, %q), want the raw text — routing must not touch the session's own seam", v, r)
	}
}

// TestUnroutedSpawnInheritsTheParent is the fallback in the same shape: a nil latch leaves every one
// of those values the parent's, which is what every delegation did before routing existed.
func TestUnroutedSpawnInheritsTheParent(t *testing.T) {
	t.Parallel()

	parent := routingParent(t)

	child := spawn(t, parent)

	if child.cfg.Endpoint != parent.cfg.Endpoint || child.cfg.APIKey != parent.cfg.APIKey {
		t.Errorf("unrouted child dial facts = %q/%q, want the parent's %q/%q",
			child.cfg.Endpoint, child.cfg.APIKey, parent.cfg.Endpoint, parent.cfg.APIKey)
	}
	if child.cfg.Model != parent.cfg.Model {
		t.Errorf("unrouted child model = %q, want the parent's %q", child.cfg.Model, parent.cfg.Model)
	}
	if child.cfg.Context.MaxContextTokens != parent.cfg.Context.MaxContextTokens {
		t.Errorf("unrouted child window = %d, want the parent's %d",
			child.cfg.Context.MaxContextTokens, parent.cfg.Context.MaxContextTokens)
	}
	if child.seating.upstream != parent.seating.upstream {
		t.Error("unrouted child does not share the parent's Upstream responder, want today's path verbatim")
	}
}

// TestSpawnStampsItsOwnModelOnItsReadings pins what makes routing VISIBLE to a Driver (ADR 0045 §7):
// every reading an agent emits names the model that produced it, so a routed child's fill arrives
// stamped with the grunt model while the session's own arrives stamped with the session's. Without
// it a surface painting a delegation's fill has no way to say the work happened somewhere else.
func TestSpawnStampsItsOwnModelOnItsReadings(t *testing.T) {
	t.Parallel()

	parent := routingParent(t)
	parent.SetDelegationTarget(routedTarget())

	routed := spawn(t, parent)
	if got := reading(routed).Model; got != "cheap-4b" {
		t.Errorf("routed child reading names %q, want the target's %q", got, "cheap-4b")
	}
	if got := reading(parent).Model; got != "smart-70b" {
		t.Errorf("session reading names %q, want the session's own %q", got, "smart-70b")
	}

	parent.SetDelegationTarget(nil)
	unrouted := spawn(t, parent)
	if got := reading(unrouted).Model; got != "smart-70b" {
		t.Errorf("unrouted child reading names %q, want the parent's %q — a fallback run is not news",
			got, "smart-70b")
	}
}

// reading is one usage event as the agent under test would emit it — the same two bindings the loop
// stamps (agent.go), so a test asks what a Driver would receive rather than what a call site typed.
func reading(a *Agent) domain.UsageEvent {
	return a.usage.record(a.base(1), a.cfg.Model, "", a.cfg.Context.MaxContextTokens, a.cfg.Price, 10, 5, 15, 0)
}

// TestSpawnStampsItsOwnWindowOnItsReadings is the model stamp's twin, and the reason a Driver can
// paint a routed fill honestly: a routed child works against the Delegation target's window
// (ADR 0045), so its readings must carry THAT number — a 7k fill on an 8k grunt server is `7k/8k`,
// not `7k/128k` against the session's. An unrouted child names the parent's window, which is the
// one it actually inherited.
func TestSpawnStampsItsOwnWindowOnItsReadings(t *testing.T) {
	t.Parallel()

	parent := routingParent(t)
	parent.SetDelegationTarget(routedTarget())

	routed := spawn(t, parent)
	if got := reading(routed).ContextWindow; got != 32768 {
		t.Errorf("routed child reading names window %d, want the target's %d", got, 32768)
	}
	if got := reading(parent).ContextWindow; got != 131072 {
		t.Errorf("session reading names window %d, want the session's own %d", got, 131072)
	}

	parent.SetDelegationTarget(nil)
	unrouted := spawn(t, parent)
	if got := reading(unrouted).ContextWindow; got != 131072 {
		t.Errorf("unrouted child reading names window %d, want the parent's %d — inherited verbatim",
			got, 131072)
	}
}

// TestRoutedSpawnWithoutATargetWindowKeepsTheParents covers the one target field that may name
// NOTHING: a flagged entry with no `context-window:` pin, on a server whose beat observed no
// per-slot window, hands the engine a target with window 0. Taking that 0 would build the child
// windowless — Budget inactive, folds on the conservative ceiling, readings stamped 0 — so the parent's
// window stands instead, and the STAMP says so too: a Driver reading it paints the routed fill
// against a real limit rather than falling back to the session's window for a child in a different
// one. A target that does name a window still overrides, which is the routed case proper.
//
// The stamp is all this asks now: which Config cell the window lands in — and that a windowless
// target still states the dial facts and the model, so it is a routed delegation and not a
// fallback — is the projection's own contract, pinned cell by cell in TestServerBindingApplyTo
// (serverbinding_test.go). What only a built child can show is what the stamp downstream reads.
func TestRoutedSpawnWithoutATargetWindowKeepsTheParents(t *testing.T) {
	t.Parallel()

	const parentWindow = 131072 // routingParent's own, so "kept" and "replaced" are distinguishable

	cases := []struct {
		name         string
		targetWindow int
		want         int
	}{
		{name: "no pin and nothing observed keeps the parent's", targetWindow: 0, want: parentWindow},
		{name: "a negative window is no window either", targetWindow: -1, want: parentWindow},
		{name: "a named window still overrides", targetWindow: 32768, want: 32768},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parent := routingParent(t)
			target := routedTarget()
			target.ContextWindow = tc.targetWindow
			parent.SetDelegationTarget(target)

			child := spawn(t, parent)

			if got := reading(child).ContextWindow; got != tc.want {
				t.Errorf("routed child reading names window %d, want the effective %d — a 0 stamp sends a Driver to the session's window",
					got, tc.want)
			}
		})
	}
}

// TestRoutedSpawnResponseReserveShare covers how the window settled above is SPLIT, the one routed
// field whose absence is read as silence rather than as an answer. A target stating a share replaces
// the parent's, because that share describes how the SUB-AGENT server's window is worth dividing; a
// target stating none — an entry with no `response-reserve:` key, which the host carries through as
// a plain 0 (delegation.go, rank-free by design) — leaves the parent's resolved share standing,
// which already is the run's top-level key when nobody overrode it. Taking that 0 as an answer would
// hand every unstated routed child the engine's built-in fifth in place of the share the operator
// actually configured, and a fraction — unlike a token count — stays meaningful against any window,
// so there is nothing in the inherited number describing the wrong server.
//
// Which Config cell each of those two cases lands in is the projection's contract, pinned in
// TestServerBindingApplyTo (serverbinding_test.go); what is asked here is what a BUILT child does
// with the resolved share — the arithmetic downstream of it, and the parent left undivided.
func TestRoutedSpawnResponseReserveShare(t *testing.T) {
	t.Parallel()

	// The parent's own share, so "kept" and "replaced" are distinguishable, and neither is the
	// built-in 0.20 that a dropped share would fall to.
	const parentShare = 0.5

	cases := []struct {
		name        string
		targetShare float64
		want        float64
	}{
		{name: "a target stating a share splits its own window by it", targetShare: 0.35, want: 0.35},
		{name: "a target stating none leaves the parent's share standing", targetShare: 0, want: parentShare},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parent := routingParent(t)
			// Written onto the built parent because the share has no setter of its own: its only live
			// door is the atomic rebind commit (rebind.go), which is not what this test is asking about.
			parent.cfg.Context.ResponseReserveFraction = parentShare
			target := routedTarget()
			target.ResponseReserveFraction = tc.targetShare
			parent.SetDelegationTarget(target)

			child := spawn(t, parent)

			// What that share MEANS for the child: the reserve is held back out of the target's
			// window, not out of the session's, so the two halves of a routed budget agree.
			wantReserve := int(tc.want * float64(target.ContextWindow))
			if got := child.budget().ResponseReserve; got != wantReserve {
				t.Errorf("routed child holds %d tokens back for the reply, want %d — %v of the target's "+
					"%d window", got, wantReserve, tc.want, target.ContextWindow)
			}
			// The parent divides its own window exactly as it did: routing changes what a SPAWN is
			// built with, never the session's own split.
			if got := parent.cfg.Context.ResponseReserveFraction; got != parentShare {
				t.Errorf("parent reserve share = %v after a routed spawn, want its own %v untouched",
					got, parentShare)
			}
		})
	}
}

// TestRoutedSpawnBypassPosture drives ADR 0045 §2's replace-or-inherit rule on the Bypass half: a
// present flag replaces the parent's LIVE value in both directions, an absent one inherits it.
func TestRoutedSpawnBypassPosture(t *testing.T) {
	t.Parallel()

	on, off := true, false
	cases := []struct {
		name         string
		parentBypass bool
		targetBypass *bool
		want         bool
	}{
		{name: "present true replaces a parent that is off", parentBypass: false, targetBypass: &on, want: true},
		{name: "present false replaces a parent that is on", parentBypass: true, targetBypass: &off, want: false},
		{name: "absent inherits the parent's live on", parentBypass: true, targetBypass: nil, want: true},
		{name: "absent inherits the parent's live off", parentBypass: false, targetBypass: nil, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parent := routingParent(t)
			// A live swap, not the construction seed: the rule is about the parent's LIVE flag.
			swapBypass(t, parent, tc.parentBypass)
			target := routedTarget()
			target.Bypass = tc.targetBypass
			parent.SetDelegationTarget(target)

			child := spawn(t, parent)

			if got := child.bypassEnabled(); got != tc.want {
				t.Errorf("routed child Bypass = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestLatchSwapReachesOnlyLaterSpawns is the never-idle-gated contract seen from the spawn side: a
// beat that lands between two delegations routes the second and leaves the first — already built and
// possibly already running — exactly where it was. Clearing the latch is the same story in reverse.
func TestLatchSwapReachesOnlyLaterSpawns(t *testing.T) {
	t.Parallel()

	parent := routingParent(t)

	before := spawn(t, parent) // no target yet: the fallback

	parent.SetDelegationTarget(routedTarget())
	during := spawn(t, parent)

	parent.SetDelegationTarget(nil) // the Sub-agent server went away
	after := spawn(t, parent)

	if before.cfg.Model != parent.cfg.Model || before.seating.upstream != parent.seating.upstream {
		t.Errorf("child spawned BEFORE the target was latched = model %q, want the parent's %q on the parent's Upstream",
			before.cfg.Model, parent.cfg.Model)
	}
	if during.cfg.Model != "cheap-4b" || during.seating.upstream.responder() == parent.seating.upstream.responder() {
		t.Errorf("child spawned WHILE the target was latched = model %q on the parent's Upstream (%v), want the routed cheap-4b on its own",
			during.cfg.Model, during.seating.upstream.responder() == parent.seating.upstream.responder())
	}
	if after.cfg.Model != parent.cfg.Model || after.seating.upstream != parent.seating.upstream {
		t.Errorf("child spawned AFTER the clearing push = model %q, want the parent's %q on the parent's Upstream",
			after.cfg.Model, parent.cfg.Model)
	}
}

// TestRoutedSpawnClosesItsOwnClient: the client a routed spawn DIALS is the child's own, so the
// child is the one that tears it down — nothing else holds it, and the parent's Close must not be
// made responsible for a connection to a server the session never spoke to. Ownership and the
// teardown it authorises are both asserted: the flag alone would not prove Close reaches the wire.
// The real client's Close is invisible from here (it reaps idle sockets), so the Dialer answers the
// spawn's dial with a counting closer and the teardown the ownership flag authorises is watched
// firing on it.
func TestRoutedSpawnClosesItsOwnClient(t *testing.T) {
	t.Parallel()

	parent := routingParent(t)
	dialled := &closingResponder{}
	parent.dial = dialerTo(dialled).dial
	parent.SetDelegationTarget(routedTarget())

	child := spawn(t, parent)

	if child.seating.upstream.responder() != dialled {
		t.Fatalf("routed child Upstream = %T, want the client the spawn dialled through the Dialer", child.seating.upstream.responder())
	}
	if !child.seating.ownsUpstream {
		t.Fatal("routed child does not own the client it dialled — nothing would ever close it")
	}
	if parent.seating.ownsUpstream {
		t.Error("routing gave the parent ownership of a client it did not build")
	}

	if err := child.Close(); err != nil {
		t.Fatalf("routed child Close: %v", err)
	}
	if dialled.closes != 1 {
		t.Errorf("routed child Close closed its client %d times, want exactly 1", dialled.closes)
	}
}

// TestRoutedSpawnTakesTheTargetsWorkingWindow pins the routed half of the `working-window:` bound:
// a room measured in tokens is sized for ONE server's window, so the target's number replaces the
// parent's unconditionally — including the 0 that says the Sub-agent server bounds nothing, which
// puts the child back in the whole of the routed window rather than inside the orchestrator's bound.
func TestRoutedSpawnTakesTheTargetsWorkingWindow(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		targetWorking int
		want          int
	}{
		{name: "the target's bound replaces the parent's", targetWorking: 8192, want: 8192},
		{name: "an unbounded target frees the child of the parent's bound", targetWorking: 0, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parent := routingParent(t)
			parent.cfg.Context.WorkingWindow = 65536 // the ORCHESTRATOR's room, sized for its 131072 window
			target := routedTarget()
			target.WorkingWindow = tc.targetWorking
			parent.SetDelegationTarget(target)

			child := spawn(t, parent)

			if got := child.cfg.Context.WorkingWindow; got != tc.want {
				t.Errorf("routed child working window = %d, want the target's %d", got, tc.want)
			}
			if got := child.budget().ContextLimit; got != expectedChildLimit(tc.want, target.ContextWindow) {
				t.Errorf("routed child ContextLimit = %d, want %d",
					got, expectedChildLimit(tc.want, target.ContextWindow))
			}
		})
	}
}

// expectedChildLimit is the working ceiling a Budget reports for a child on window with bound
// working room — the smaller of the two, the whole window when nothing bounds it.
func expectedChildLimit(working, window int) int {
	if working > 0 && working < window {
		return working
	}
	return window
}

// TestRoutedSpawnSpeaksTheTargetsEffortDialect is the routed half of ADR 0060 §3's rule that a
// dialect is a property of the SERVER: the child is on the Sub-agent server, so it expresses an
// effort intent in the shape THAT server reads, not the one the orchestrator's server reads. The
// session's own shape is left exactly where it was — routing changes what a spawn builds, never
// what the session speaks.
func TestRoutedSpawnSpeaksTheTargetsEffortDialect(t *testing.T) {
	t.Parallel()

	parent := routingParent(t)
	parent.effortDialect = provider.EffortDialectReasoning
	target := routedTarget()
	target.EffortDialect = provider.EffortDialectKwargs
	parent.SetDelegationTarget(target)

	child := spawn(t, parent)

	if child.effortDialect != provider.EffortDialectKwargs {
		t.Errorf("routed child dialect = %q, want the target's %q",
			child.effortDialect, provider.EffortDialectKwargs)
	}
	if parent.effortDialect != provider.EffortDialectReasoning {
		t.Errorf("parent dialect = %q after a routed spawn, want its own %q untouched",
			parent.effortDialect, provider.EffortDialectReasoning)
	}
	// And the child's CONFIG mirrors it, which the hand-written routed block never wrote: the one
	// projection states the dialect like every other cell the target names (serverbinding.go). It is
	// non-wire — the live field above is what an effort intent is expressed through, seeded from the
	// delegation rather than from this copy — so the mirror changes nothing the child speaks; it only
	// stops the child's Config from describing the orchestrator's server while the child is on another.
	if child.cfg.EffortDialect != domain.EffortDialectKwargs {
		t.Errorf("routed child Config dialect = %q, want the target's %q mirrored",
			child.cfg.EffortDialect, domain.EffortDialectKwargs)
	}
}

// TestRoutedSpawnWithoutATargetDialectKeepsTheParents is the other rung of the two-rung ladder: a
// flagged server that advertises no passive tell and pins no `effort-dialect:` resolves to the
// zero, and the child then speaks the PARENT's shape — which is what every routed child spoke
// before the target could name one at all. The host advises the human about that entry
// (cmd/apogee/delegation.go); the engine simply keeps today's behaviour.
func TestRoutedSpawnWithoutATargetDialectKeepsTheParents(t *testing.T) {
	t.Parallel()

	parent := routingParent(t)
	parent.effortDialect = provider.EffortDialectReasoning
	target := routedTarget()
	if target.EffortDialect != provider.EffortDialectNone {
		t.Fatalf("the fixture target names dialect %q, want the zero for this case", target.EffortDialect)
	}
	parent.SetDelegationTarget(target)

	child := spawn(t, parent)

	if child.effortDialect != provider.EffortDialectReasoning {
		t.Errorf("routed child dialect = %q, want the parent's %q — a target naming none replaces nothing",
			child.effortDialect, provider.EffortDialectReasoning)
	}
}

// TestRoutedChildSummarizerSpeaksTheTargetsDialectOnTheWire walks the whole journey the routed
// dialect exists for, over a real client on a real Sub-agent server: the child folds, its
// summarizer asks for no reasoning (compact.go), and the request that reaches the GRUNT box
// carries that intent in the grunt box's own shape. The contrast is the regression: with the
// orchestrator's `reasoning` shape the off request would arrive as a field llama.cpp ignores, the
// fold would spend its whole cap thinking, and the summary would come back empty.
func TestRoutedChildSummarizerSpeaksTheTargetsDialectOnTheWire(t *testing.T) {
	t.Parallel()

	srv := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{Text: "FOLDED"}}})

	parent := routingParent(t)
	parent.effortDialect = provider.EffortDialectReasoning // the ORCHESTRATOR's server's shape
	target := routedTarget()
	target.Endpoint, target.APIKey = srv.URL, ""
	target.EffortDialect = provider.EffortDialectKwargs // the GRUNT server's
	parent.SetDelegationTarget(target)

	child := spawn(t, parent)
	t.Cleanup(func() { _ = child.Close() })
	seedFoldable(child)
	if _, err := child.Compact(context.Background()); err != nil {
		t.Fatalf("routed child Compact: %v", err)
	}

	requests := srv.Requests()
	if len(requests) != 1 {
		t.Fatalf("requests to the Sub-agent server = %d, want exactly the child's one summary call", len(requests))
	}
	sent := requests[0].Effort
	if enabled, ok := sent.ChatTemplateKwargs["enable_thinking"].(bool); !ok || enabled {
		t.Errorf("summary request chat_template_kwargs = %v, want enable_thinking false in the target's shape",
			sent.ChatTemplateKwargs)
	}
	if sent.Reasoning != nil {
		t.Errorf("summary request carries reasoning %v — the parent's shape reached the routed server",
			sent.Reasoning)
	}
}

// TestRoutedSpawnDialsTheTargetsAPIPrefix: a routed child dials with the TARGET's API prefix, ""
// included, and never the parent's. The parent sits on a server with a prefix of its own, so a
// child that inherited it would post under /api/session and land in the target stub's Strays; a
// target with no prefix is reached at /chat/completions and a default one at /v1/chat/completions.
func TestRoutedSpawnDialsTheTargetsAPIPrefix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		prefix string
	}{
		{name: "a target with no prefix reaches /chat/completions", prefix: "/"},
		{name: "a default target reaches /v1/chat/completions", prefix: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := stubllm.New(t, stubllm.Script{Turns: []stubllm.Turn{{Text: "FOLDED"}}}, stubllm.WithAPIPrefix(tc.prefix))
			parent := routingParent(t)
			parent.cfg.APIPrefix = "/api/session"
			target := routedTarget()
			target.Endpoint, target.APIKey, target.APIPrefix = srv.URL, "", tc.prefix
			parent.SetDelegationTarget(target)

			child := spawn(t, parent)
			t.Cleanup(func() { _ = child.Close() })
			seedFoldable(child)
			if _, err := child.Compact(context.Background()); err != nil {
				t.Fatalf("routed child Compact: %v", err)
			}

			assertServedOnItsPrefix(t, "the Sub-agent server", srv)
		})
	}
}
