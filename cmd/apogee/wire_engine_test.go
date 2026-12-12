package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tools"
	"github.com/airiclenz/apogee/internal/undo"
)

func TestFriendlyConstructErr(t *testing.T) {
	t.Parallel()

	if got := friendlyConstructErr(apogee.ErrAutoUnavailable); !errors.Is(got, errAutoUnavailable) {
		t.Errorf("friendlyConstructErr(ErrAutoUnavailable) = %v; want errAutoUnavailable", got)
	}
	// The message names both Linux rungs (ADR 0081): a host without landlock can still fence
	// through bwrap, and the user must be told so rather than sent to rebuild a kernel.
	if msg := errAutoUnavailable.Error(); !strings.Contains(msg, "or bwrap with user namespaces") {
		t.Errorf("errAutoUnavailable = %q; want it to name the namespace rung (\"or bwrap with user namespaces\")", msg)
	}

	other := errors.New("some other failure")
	if got := friendlyConstructErr(other); !errors.Is(got, other) {
		t.Errorf("friendlyConstructErr(other) = %v; want passthrough", got)
	}
}

// TestLateEngineInterjectChildRefusesUnbound pins the pre-bound half of the new seam: a session
// that has not chosen a server has no Agent, and so no child tree to reach into. The holder must
// name the way out rather than panic on a nil Agent — the same refusal every other
// conversation-touching call answers with (ADR 0036).
func TestLateEngineInterjectChildRefusesUnbound(t *testing.T) {
	t.Parallel()

	var engine lateEngine
	err := engine.InterjectChild("run-1", apogee.UserInput{Text: "check the docs too"})
	if !errors.Is(err, errNoServerBound) {
		t.Errorf("InterjectChild err = %v; want errNoServerBound", err)
	}
}

// The far seat's display facts are resolved by the composition root at ITS construction, which on a
// pre-bound session happens before any Agent exists (ADR 0036 decision 3) — and unlike a Delegation
// target, nothing beats on them afterwards to state them again. A bind with no memory of the push
// would therefore render a Delegations line naming only the session seat for the whole session, with
// no door left to correct it. So the seat is REMEMBERED and installed at the bind, and a push after
// the bind goes straight through to the Agent (which is where installing it is pinned —
// internal/agent's own SetDelegationSeat tests).
func TestLateEngineRemembersTheDelegationSeatUntilTheBind(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })

	// A fresh holder carries no seat: the block then names only the session's own server.
	if engine.pendingSeat != nil {
		t.Fatalf("a fresh holder already carries a seat: %+v", engine.pendingSeat)
	}

	seat := &apogee.DelegationSeat{
		Name: "grunt", Description: "fast local 4B — search and edits", Model: "qwen3-4b",
	}
	engine.SetDelegationSeat(seat)
	if engine.pendingSeat != seat {
		t.Fatalf("pendingSeat = %+v; want the seat held for the bind", engine.pendingSeat)
	}

	if err := engine.Bind(validCfg(t), apogee.New); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	// And past the bind the door stays open and stays anytime-safe: a `/sub-agents-server` pick moves
	// the facts on the Agent itself, and the opt-out clears them — remembered as cleared, so a second
	// holder of this session can never resurrect a seat the human just took away.
	moved := &apogee.DelegationSeat{Name: "cheaper", Description: "the box in the cupboard"}
	engine.SetDelegationSeat(moved)
	if engine.pendingSeat != moved {
		t.Fatalf("pendingSeat after a bound push = %+v; want the moved seat", engine.pendingSeat)
	}
	engine.SetDelegationSeat(nil)
	if engine.pendingSeat != nil {
		t.Errorf("pendingSeat after the opt-out = %+v; want nil", engine.pendingSeat)
	}
}

// A seat and a target pushed before the bind are seeded into one Agent, and the two doors do not
// commute: the seat door FORGETS the far width the engine states to the model, and a usable target
// STATES it (ADR 0069 decision 6, 2026-09-24 note). Applied target-first, the seat would wipe the
// width the target had just stated, and a late-bound session would tell its model the session width
// until the next heartbeat beat. The width is observed where the model reads it — the orientation's
// Delegation bounds clause on the first request — with the two widths distinct, so the session
// width answering instead of the far one cannot pass.
func TestLateEngineBindKeepsTheFarWidthOfThePendingTarget(t *testing.T) {
	t.Parallel()

	const sessionWidth, farWidth = 2, 5
	upstream := stubllm.New(t, stubllm.Script{
		Model: "session-model",
		Turns: []stubllm.Turn{{Text: "nothing to delegate"}},
	})

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	engine.SetDelegationSeat(&apogee.DelegationSeat{Name: "grunt", Description: "the cheap box", Model: "grunt-model"})
	engine.SetDelegationTarget(&apogee.DelegationTarget{
		Dial: apogee.Dial{Endpoint: "http://127.0.0.1:1"}, ServerName: "grunt", Model: "grunt-model", ParallelAgents: farWidth,
	})

	// The Delegation bounds bullet is rendered only when the Agent's own roster holds sub_agent, and
	// the orientation block rides on a standing system message, so the Config carries both.
	roster := apogee.NewToolRegistry()
	if err := roster.Register(tools.NewSubAgent()); err != nil {
		t.Fatalf("Register sub_agent: %v", err)
	}
	cfg := validCfg(t)
	cfg.Endpoint, cfg.Model = upstream.URL, upstream.Model
	cfg.Tools = roster
	cfg.SystemPrompt = "You are apogee, a terminal coding agent."
	cfg.ParallelAgents = sessionWidth
	if err := engine.Bind(cfg, apogee.New); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	if err := engine.Submit(apogee.UserInput{Text: "say something"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := engine.Step(context.Background()); err != nil {
		t.Fatalf("Step: %v", err)
	}

	requests := upstream.Requests()
	if len(requests) == 0 {
		t.Fatal("the bound session sent no request")
	}
	system := seatSystemText(requests[0])
	if want := fmt.Sprintf("up to %d run at once", farWidth); !strings.Contains(system, want) {
		t.Errorf("the first request's orientation does not state the pending target's width %q:\n%s", want, system)
	}
}

// Vision answers the bound server's `vision:` flag through the Agent, and no while unbound: the
// renderer asks it before it attaches a pasted image, and an unbound session has nowhere to send one.
// VisionRefusal is the Agent's own refusal wording once bound — here an `--endpoint` server's — and
// "" while unbound, the cue the renderer reads to fall back to its own note.
func TestLateEngineVisionFollowsTheBoundServer(t *testing.T) {
	t.Parallel()

	for _, vision := range []bool{false, true} {
		engine := newLateEngine(domain.ModeAskBefore, true)
		t.Cleanup(func() { _ = engine.Close() })
		if engine.Vision() {
			t.Fatal("Vision() = true unbound; want false")
		}
		if got := engine.VisionRefusal(); got != "" {
			t.Fatalf("VisionRefusal() unbound = %q; want \"\" so the renderer falls back to its own note", got)
		}

		var bound *apogee.Agent
		cfg := validCfg(t)
		cfg.Vision = vision
		cfg.ServerName = "rented.invalid"
		cfg.ServerEphemeral = true
		if err := engine.Bind(cfg, func(cfg apogee.Config, opts ...apogee.Option) (*apogee.Agent, error) {
			agent, err := apogee.New(cfg, opts...)
			bound = agent
			return agent, err
		}); err != nil {
			t.Fatalf("Bind: %v", err)
		}
		if got := engine.Vision(); got != vision {
			t.Errorf("Vision() bound on vision=%v = %v", vision, got)
		}
		const want = `server "rented.invalid" does not accept images: an --endpoint server cannot turn vision on` +
			` — add a servers: entry for it with vision: true and start with --server <name>`
		if got := engine.VisionRefusal(); got != want || got != bound.VisionRefusal() {
			t.Errorf("VisionRefusal() bound = %q; want the engine's wording %q", got, want)
		}
	}
}

// TestLateEngineReplaysThePruneGateAtTheBind pins the newest anytime-safe mutator on the holder's
// remember-then-install contract: a `prune-tool-results` edit made while the settings pane is open
// and no server is chosen must reach the Agent the moment one is built, or the session runs the
// whole way on the seed its Config carried. The holder's memory is asserted here and the bind is
// driven to prove the replay path is live; what SetPruneToolResults DOES to an Agent is pinned in
// internal/agent's own prune tests, the same split the delegation seat above follows.
func TestLateEngineReplaysThePruneGateAtTheBind(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })

	engine.SetPruneToolResults(false)
	if engine.pendingPrune == nil || *engine.pendingPrune {
		t.Fatalf("pendingPrune = %v; want false held for the bind", engine.pendingPrune)
	}

	if err := engine.Bind(validCfg(t), apogee.New); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	// And past the bind the door stays open and stays anytime-safe: the edit goes straight to the
	// Agent, and the holder keeps the value so a later bind of this session installs it too.
	engine.SetPruneToolResults(true)
	if engine.pendingPrune == nil || !*engine.pendingPrune {
		t.Errorf("pendingPrune after a bound edit = %v; want true", engine.pendingPrune)
	}
}

// The Floor gates ride the same remember-then-install contract, with one difference worth pinning:
// they are a FIELD of the generation the holder remembers rather than a value of their own (ADR 0076
// A8), so what a Floor edit leaves behind is where all seven guards stand — and a second swap made
// before the bind replaces the first one whole, which is the shape the bind then installs.
func TestLateEngineReplaysTheFloorGatesAtTheBind(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })

	if err := engine.SetReactions(apogee.Generation{Floor: apogee.FloorConfig{DisableReadCache: true}}); err != nil {
		t.Fatalf("SetReactions: %v", err)
	}
	want := apogee.FloorConfig{DisableReadCache: true, DisableToolResultCap: true}
	if err := engine.SetReactions(apogee.Generation{Floor: want}); err != nil {
		t.Fatalf("SetReactions: %v", err)
	}

	if err := engine.Bind(validCfg(t), apogee.New); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if got := engine.bound().Generation().Floor; got != want {
		t.Errorf("the bound Agent's floor = %+v; want the gates held for the bind %+v", got, want)
	}

	// Past the bind the door stays open and stays anytime-safe, exactly as the prune gate's does —
	// and what the holder remembered is read where the session actually reads it, off the bound
	// Agent. A settings row hands the WHOLE generation back with one guard bit moved
	// (liveSettings.setFloorGuard), so that is the shape the edit takes here too.
	moved := apogee.Generation{Floor: want}
	moved.Floor.DisableToolCallRepair = true
	if err := engine.SetReactions(moved); err != nil {
		t.Fatalf("SetReactions: %v", err)
	}
	if got := engine.bound().Generation().Floor; got != moved.Floor {
		t.Errorf("the bound Agent's floor after a bound edit = %+v; want the moved gates %+v", got, moved.Floor)
	}
}

// The context-fill notice's switch rides the same contract as a field of the same generation (ADR
// 0077), with the difference the Floor gates do not have: the Agent is constructed with a seed of
// its own (Config.ContextFillNotice), and the bind's seed lands OVER it. So the seed must carry
// the member — a generation held without it would switch the notice off again on a session whose
// file asked for it — and a bound edit must move it the way a Floor edit moves a gate.
func TestLateEngineReplaysTheContextFillNoticeAtTheBind(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })

	if err := engine.SetReactions(apogee.Generation{ContextFillNotice: true}); err != nil {
		t.Fatalf("SetReactions: %v", err)
	}

	// Constructed with the switch ON, as the binder constructs a session whose file says so: what
	// the seed must not do is take it away.
	cfg := validCfg(t)
	cfg.ContextFillNotice = true
	if err := engine.Bind(cfg, apogee.New); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if got := engine.bound().Generation(); !got.ContextFillNotice {
		t.Errorf("the bound Agent's generation = %+v; want the notice switch held for the bind", got)
	}

	// Past the bind the door stays open: a settings row hands the WHOLE generation back with the
	// switch moved (liveSettings.setContextFillNotice), and the bound Agent reads it.
	if err := engine.SetReactions(apogee.Generation{ContextFillNotice: false}); err != nil {
		t.Fatalf("SetReactions: %v", err)
	}
	if got := engine.bound().Generation(); got.ContextFillNotice {
		t.Errorf("the bound Agent's generation after a bound edit = %+v; want the switch off", got)
	}
}

// Each ship-off key rides the same contract: an edit made while the engine is unbound is replayed
// at the bind (lateEngine.seedGeneration) OVER the Config's own construction value, and a bound
// edit moves it on the Agent.
func TestLateEngineReplaysTheShipOffKeysAtTheBind(t *testing.T) {
	t.Parallel()
	for _, k := range shipOffSettingKeys {
		t.Run(k.key, func(t *testing.T) {
			t.Parallel()
			engine := newLateEngine(domain.ModeAskBefore, true)
			t.Cleanup(func() { _ = engine.Close() })

			var pending apogee.Generation
			k.setGen(&pending, true)
			if err := engine.SetReactions(pending); err != nil {
				t.Fatalf("SetReactions: %v", err)
			}
			// Constructed with the key OFF: only the replayed seed can switch it on.
			if err := engine.Bind(validCfg(t), apogee.New); err != nil {
				t.Fatalf("Bind: %v", err)
			}
			if got := engine.bound().Generation(); !k.getGen(got) {
				t.Errorf("the bound Agent's generation = %+v; want %s held for the bind", got, k.key)
			}

			if err := engine.SetReactions(apogee.Generation{}); err != nil {
				t.Fatalf("SetReactions: %v", err)
			}
			if got := engine.bound().Generation(); k.getGen(got) {
				t.Errorf("the bound Agent's generation after a bound edit = %+v; want %s off", got, k.key)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// The one generation swap (ADR 0076 A8)
// ---------------------------------------------------------------------------

// recordingRunner is the Reaction Runner's swap door as a witness: it writes down every list it was
// handed and what the ENGINE was holding at that instant, which is how the order of the two applies
// is pinned without a Runner — or the goroutines a Runner drains on — behind it. agent is the Agent
// that holds it (bindOverRunner), read directly rather than through the holder, whose lock the
// swap runs under. starts is every session-started boundary it was told of, in order,
// handedAtStart how many lists it had been handed when each was announced, and armed the ids of
// every narrowed firing of newly armed entries.
type recordingRunner struct {
	agent         *apogee.Agent
	lists         [][]domain.Reaction
	seen          []apogee.Generation
	starts        []apogee.SessionStart
	handedAtStart []int
	armed         [][]string
	err           error
}

func (r *recordingRunner) SessionStarted(start apogee.SessionStart) {
	r.starts = append(r.starts, start)
	r.handedAtStart = append(r.handedAtStart, len(r.lists))
}

func (r *recordingRunner) SessionStartedFor(_ apogee.SessionStart, ids []string) {
	r.armed = append(r.armed, slices.Clone(ids))
}

func (r *recordingRunner) CompactionFinished(apogee.CompactionFold, int) {}

func (r *recordingRunner) Replace(list []domain.Reaction) error {
	if r.err != nil {
		return r.err
	}
	r.lists = append(r.lists, list)
	if r.agent != nil {
		r.seen = append(r.seen, r.agent.Generation())
	}
	return nil
}

// bindOverRunner binds engine to an Agent that holds runner as its observe half, built over
// observe — the Config fields wire_boot.go fills (Config.ObserveRunner, Config.Observe). A
// recordingRunner witness is pointed at the Agent the bind constructs, so a swap made after
// construction records what the engine held; the bind's own hand-over precedes construction and
// records no engine.
func bindOverRunner(t *testing.T, engine *lateEngine, runner apogee.ObserveRunner, observe []domain.Reaction) error {
	t.Helper()
	cfg := validCfg(t)
	cfg.ObserveRunner = runner
	cfg.Observe = observe
	return engine.Bind(cfg, func(cfg apogee.Config, opts ...apogee.Option) (*apogee.Agent, error) {
		agent, err := apogee.New(cfg, opts...)
		if witness, ok := runner.(*recordingRunner); ok {
			witness.agent = agent
		}
		return agent, err
	})
}

// gateReaction is one armable user-origin gate row — the shape a `reactions:` entry's `gate:` key
// resolves to, which the Agent runs and the Runner never sees.
func gateReaction(id string) domain.Reaction {
	return domain.Reaction{
		ID:      id,
		Origin:  domain.OriginUser,
		Class:   domain.ClassGate,
		On:      []domain.Moment{domain.MomentPreToolExec},
		Handler: domain.ArgvHandler{Argv: []string{"/bin/sh", "-c", "echo deny"}},
		Timeout: time.Second,
	}
}

// observeReaction is one armable user-origin observe row — the shape a `reactions:` entry resolves
// to — named so a test can tell two lists apart by their ids alone.
func observeReaction(id string) domain.Reaction {
	return domain.Reaction{
		ID:      id,
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []domain.Moment{domain.MomentTurnFinished},
		Handler: domain.ArgvHandler{Argv: []string{"true"}},
		Timeout: time.Second,
	}
}

// One generation reaches both halves of the Reaction surface, and it reaches them in ORDER: the
// engine first, then the Runner. The order is what keeps the two halves readable as one swap — a
// Runner firing the new list while the engine still runs the old Floor would be exactly the
// half-swapped state the single value exists to abolish.
func TestSetReactionsAppliesEngineThenRunner(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	runner := &recordingRunner{}
	engine.seedReactions(apogee.Generation{})
	if err := bindOverRunner(t, engine, runner, nil); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	gen := apogee.Generation{
		Floor:   apogee.FloorConfig{DisableReadCache: true},
		Bypass:  true,
		Observe: []domain.Reaction{observeReaction("notify")},
	}
	if err := engine.SetReactions(gen); err != nil {
		t.Fatalf("SetReactions: %v", err)
	}

	if len(runner.lists) != 1 || !reflect.DeepEqual(runner.lists[0], gen.Observe) {
		t.Fatalf("the Runner was handed %+v; want exactly the generation's observe list", runner.lists)
	}
	if len(runner.seen) != 1 || runner.seen[0].Floor != gen.Floor || !runner.seen[0].Bypass {
		t.Errorf("the engine held %+v when the Runner swapped; want the new generation already applied", runner.seen)
	}
}

// A Floor- or Bypass-only generation reaches the engine ALONE. The Runner is not asked to swap a
// list that did not move, because a Replace retires the running generation — draining its workers
// and forgetting the firings it was still correlating — which is a real cost for an edit that never
// touched the observe lane.
func TestSetReactionsSkipsTheRunnerWhenObserveIsUnchanged(t *testing.T) {
	t.Parallel()

	armed := []domain.Reaction{observeReaction("notify")}
	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	runner := &recordingRunner{}
	engine.seedReactions(apogee.Generation{Observe: armed})
	if err := bindOverRunner(t, engine, runner, armed); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	floorOnly := apogee.Generation{Floor: apogee.FloorConfig{DisableToolResultCap: true}, Observe: armed}
	if err := engine.SetReactions(floorOnly); err != nil {
		t.Fatalf("SetReactions(floor only): %v", err)
	}
	bypassOnly := floorOnly
	bypassOnly.Bypass = true
	if err := engine.SetReactions(bypassOnly); err != nil {
		t.Fatalf("SetReactions(bypass only): %v", err)
	}

	if len(runner.lists) != 0 {
		t.Errorf("the Runner was swapped %d times by generations that moved no observe row", len(runner.lists))
	}
	if got := engine.bound().Generation(); got.Floor != bypassOnly.Floor || !got.Bypass {
		t.Errorf("the engine holds %+v; want both generations applied", got)
	}

	// And a list that DID move reaches it, so the skip above is the comparison and not a dead seam.
	moved := bypassOnly
	moved.Observe = []domain.Reaction{observeReaction("notify"), observeReaction("page")}
	if err := engine.SetReactions(moved); err != nil {
		t.Fatalf("SetReactions(moved list): %v", err)
	}
	if len(runner.lists) != 1 {
		t.Errorf("the Runner was swapped %d times by an edited list; want exactly one", len(runner.lists))
	}

	// And the SYNC lane lands on the same side of that comparison. The Runner never fires an advise
	// or a gate row, so an edit that armed one and left the observe rows alone must reach the Agent
	// and retire nothing.
	t.Run("SyncOnlySwapReachesTheAgentAndNotTheRunner", func(t *testing.T) {
		swapsBefore := len(runner.lists)

		syncOnly := moved
		syncOnly.Sync = []domain.Reaction{gateReaction("warden")}
		if err := engine.SetReactions(syncOnly); err != nil {
			t.Fatalf("SetReactions(sync only): %v", err)
		}

		if len(runner.lists) != swapsBefore {
			t.Errorf("a sync-only swap moved the Runner %d more times; want none", len(runner.lists)-swapsBefore)
		}
		got := engine.bound().Generation()
		if len(got.Sync) != 1 || got.Sync[0].ID != "warden" {
			t.Errorf("the bound Agent's sync lane = %+v; want the one gate the swap armed", got.Sync)
		}
	})

	// And the same skip is the RETAINED-BITS property read from the other side: a Floor-only swap
	// off an armed generation must leave Bypass and the observe roster exactly where they stand.
	// The roster is read where it actually lands — the Runner's Replace witness, which must record
	// nothing further — and Bypass off the bound Agent, alongside the one Floor bit that did move.
	t.Run("FloorSwapLeavesBypassAndObserveAlone", func(t *testing.T) {
		swapsBefore := len(runner.lists)
		roster := runner.lists[swapsBefore-1]

		floorOnlyOffTheArmed := moved
		floorOnlyOffTheArmed.Floor.DisableReadCache = true
		if err := engine.SetReactions(floorOnlyOffTheArmed); err != nil {
			t.Fatalf("SetReactions(floor only off the armed generation): %v", err)
		}

		if len(runner.lists) != swapsBefore {
			t.Errorf("a Floor-only swap moved the Runner %d more times; want none", len(runner.lists)-swapsBefore)
		}
		if !reflect.DeepEqual(runner.lists[len(runner.lists)-1], roster) {
			t.Errorf("the roster the Runner is firing = %+v; want the armed roster untouched %+v", runner.lists[len(runner.lists)-1], roster)
		}
		got := engine.bound().Generation()
		if !got.Bypass {
			t.Errorf("Bypass = %v after a Floor-only swap; want the armed value carried", got.Bypass)
		}
		if got.Floor != floorOnlyOffTheArmed.Floor {
			t.Errorf("the bound Agent's floor = %+v; want the moved guard %+v", got.Floor, floorOnlyOffTheArmed.Floor)
		}
	})
}

// The generation rides the remember-then-seed contract the gates ride: a `/settings` edit committed
// before a server is chosen must be the generation the Agent is constructed with, or the session
// runs the whole way on the seed its Config carried. The Runner half rides it too: an unbound edit
// reaches the Runner at the bind and not before — once, and BEFORE construction announces the
// session, so the session-started boundary already finds the Runner holding the session's list.
func TestLateEngineReplaysThePendingGeneration(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	runner := &recordingRunner{}
	engine.seedReactions(apogee.Generation{})

	gen := apogee.Generation{
		Floor:   apogee.FloorConfig{DisableToolCallRepair: true},
		Bypass:  true,
		Observe: []domain.Reaction{observeReaction("notify")},
	}
	if err := engine.SetReactions(gen); err != nil {
		t.Fatalf("SetReactions while unbound: %v", err)
	}
	if len(runner.lists) != 0 {
		t.Fatalf("the Runner was swapped %d times before the bind; want none — the Agent holds it", len(runner.lists))
	}
	if engine.pendingGeneration == nil || engine.pendingGeneration.Floor != gen.Floor {
		t.Fatalf("pendingGeneration = %+v; want %+v held for the bind", engine.pendingGeneration, gen)
	}

	if err := bindOverRunner(t, engine, runner, nil); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	got := engine.bound().Generation()
	if got.Floor != gen.Floor || !got.Bypass || !reflect.DeepEqual(got.Observe, gen.Observe) {
		t.Errorf("the bound Agent's generation = %+v; want the generation held for the bind %+v", got, gen)
	}
	if len(runner.lists) != 1 || !reflect.DeepEqual(runner.lists[0], gen.Observe) {
		t.Fatalf("the Runner was handed %+v; want the held observe list once, at the bind", runner.lists)
	}
	if want := []apogee.SessionStart{apogee.SessionStartNew}; !reflect.DeepEqual(runner.starts, want) {
		t.Fatalf("the bind announced %v; want the construction boundary once, %v", runner.starts, want)
	}
	if runner.handedAtStart[0] != 1 {
		t.Errorf("construction announced with %d list(s) handed to the Runner; want the held list already handed", runner.handedAtStart[0])
	}
}

// An Agent built with no Runner takes a generation and applies its engine half: a Firing root, a
// bench or an embedder builds one without a Runner, and a swap must skip the half that is not there
// rather than dereference it. The observe lane is still reported as handed, so a read-edit-hand-back
// caller carries it through.
func TestSetReactionsWithoutARunner(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	if err := engine.Bind(validCfg(t), apogee.New); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	gen := apogee.Generation{Bypass: true, Observe: []domain.Reaction{observeReaction("notify")}}
	if err := engine.SetReactions(gen); err != nil {
		t.Fatalf("SetReactions with no Runner: %v", err)
	}

	got := engine.bound().Generation()
	if !got.Bypass || !reflect.DeepEqual(got.Observe, gen.Observe) {
		t.Errorf("the bound Agent's generation = %+v; want Bypass on and the observe lane as handed", got)
	}
}

// A Runner that refuses the list refuses the APPLY: the error is the settings row's sentence, and
// the Agent must not record a list the Runner is not firing — a later identical edit has to try
// again rather than skip the swap it never made.
func TestSetReactionsReportsTheRunnersRefusal(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	refused := errors.New("reactions: workspace does not exist")
	runner := &recordingRunner{err: refused}
	engine.seedReactions(apogee.Generation{})
	if err := bindOverRunner(t, engine, runner, nil); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	gen := apogee.Generation{Observe: []domain.Reaction{observeReaction("notify")}}
	if err := engine.SetReactions(gen); !errors.Is(err, refused) {
		t.Fatalf("SetReactions err = %v; want the Runner's refusal", err)
	}

	runner.err = nil
	if err := engine.SetReactions(gen); err != nil {
		t.Fatalf("the second SetReactions: %v", err)
	}
	if len(runner.lists) != 1 {
		t.Errorf("the Runner took %d lists; want the refused edit retried rather than skipped", len(runner.lists))
	}
	if got := engine.bound().Generation(); !reflect.DeepEqual(got.Observe, gen.Observe) {
		t.Errorf("the bound Agent's observe lane = %+v; want the list the retried swap committed", got.Observe)
	}
}

// The ENGINE's refusal ends the apply before either half moves. A Generation the Agent will not arm
// — here a sync entry named after a Floor guard — is refused with the engine's own sentence, it is
// never parked for the bind's seed (a seed would re-install exactly what was refused), and the
// Runner is never reached, even though the observe list moved: a swap that installed its Runner half
// alone would leave the two halves on different generations (ADR 0076 A8). The holder keeps
// describing what the session is actually running, so the next well-formed apply lands whole.
func TestSetReactionsRefusedByTheEngineReachesNeitherHalf(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	runner := &recordingRunner{}
	seeded := apogee.Generation{Bypass: true}
	engine.seedReactions(seeded)
	if err := bindOverRunner(t, engine, runner, nil); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	refused := apogee.Generation{
		Observe: []domain.Reaction{observeReaction("notify")},
		Sync:    []domain.Reaction{gateReaction("tool-loop-breaker")},
	}
	err := engine.SetReactions(refused)

	if !errors.Is(err, apogee.ErrInvalidReaction) {
		t.Fatalf("SetReactions err = %v; want the engine's ErrInvalidReaction for a reserved id", err)
	}
	if len(runner.lists) != 0 {
		t.Errorf("the Runner was handed %+v; want no swap — the engine refused first", runner.lists)
	}
	if got := engine.pendingGeneration; got == nil || !got.Bypass || len(got.Sync) != 0 {
		t.Errorf("pendingGeneration = %+v; want the seeded generation, not the refused one", got)
	}
	if got := engine.bound().Generation(); !got.Bypass || len(got.Sync) != 0 {
		t.Errorf("the bound Agent's generation = %+v; want the seeded one untouched", got)
	}
}

// A generation parked while UNBOUND meets no engine to refuse it, so the refusal falls to the bind's
// construction, which the generation seeds — on the pendingProfile terms: the bind fails, naming the
// entry, rather than a session being installed running a lane the engine would misreport.
func TestLateEngineBindRefusesAPendingGenerationTheEngineWillNotArm(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	engine.seedReactions(apogee.Generation{Sync: []domain.Reaction{gateReaction("read-cache")}})

	err := engine.Bind(validCfg(t), apogee.New)

	if !errors.Is(err, apogee.ErrInvalidReaction) {
		t.Fatalf("Bind err = %v; want the engine's ErrInvalidReaction for a reserved id", err)
	}
	if engine.bound() != nil {
		t.Errorf("an Agent was installed despite the refusal; want the holder left unbound")
	}
}

// The construction boundary's session-started notice is announced by the Agent the bind constructs:
// exactly once, and only after the bind handed the Runner the held observe list — so an entry the
// held generation armed hears of the session that generation belongs to.
func TestLateEngineBindAnnouncesTheSessionStartOnceInstalled(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	runner := &recordingRunner{}
	engine.seedReactions(apogee.Generation{Observe: []domain.Reaction{observeReaction("notify")}})

	if err := bindOverRunner(t, engine, runner, nil); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	if want := []apogee.SessionStart{apogee.SessionStartNew}; !reflect.DeepEqual(runner.starts, want) {
		t.Fatalf("the bind announced %v; want the construction boundary once, %v", runner.starts, want)
	}
	if runner.handedAtStart[0] != 1 {
		t.Errorf("the boundary was announced with %d list(s) handed; want it after the bind's one hand-over", runner.handedAtStart[0])
	}
}

// A bind whose construction refuses its seed — a held generation the engine will not arm, or a held
// profile this build cannot parse — constructs no session, so it announces none and installs
// nothing: every pending value that can refuse is refused before the Agent exists.
func TestLateEngineBindRefusedAnnouncesNoSessionStart(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		hold    func(t *testing.T, engine *lateEngine)
		wantErr error
	}{
		{
			name: "a refused generation",
			hold: func(_ *testing.T, engine *lateEngine) {
				engine.seedReactions(apogee.Generation{Sync: []domain.Reaction{gateReaction("read-cache")}})
			},
			wantErr: apogee.ErrInvalidReaction,
		},
		{
			name: "a refused profile",
			hold: func(t *testing.T, engine *lateEngine) {
				if err := engine.SetProfile(apogee.ModelProfile{ToolCallFormat: "no-such-format"}); err != nil {
					t.Fatalf("SetProfile while unbound: %v; want it held for the bind", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			engine := newLateEngine(domain.ModeAskBefore, true)
			t.Cleanup(func() { _ = engine.Close() })
			runner := &recordingRunner{}
			tc.hold(t, engine)

			err := bindOverRunner(t, engine, runner, nil)

			if err == nil {
				t.Fatalf("Bind err = nil; want the construction's refusal")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("Bind err = %v; want %v", err, tc.wantErr)
			}
			if len(runner.starts) != 0 {
				t.Errorf("a refused bind announced %v; want no session-started for a session never constructed", runner.starts)
			}
			if engine.bound() != nil {
				t.Errorf("an Agent was installed despite the refusal; want the holder left unbound")
			}
		})
	}
}

// A held generation the Agent would refuse is refused BEFORE its observe list reaches the Runner: a
// refused bind must not leave the Runner firing a list no Agent was ever constructed with.
func TestLateEngineBindValidatesThePendingGenerationBeforeTheRunner(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	runner := &recordingRunner{}
	// A gate entry is not of the observe class, so the lane rules refuse the observe list.
	engine.seedReactions(apogee.Generation{Observe: []domain.Reaction{gateReaction("lint")}})

	if err := bindOverRunner(t, engine, runner, nil); !errors.Is(err, apogee.ErrInvalidReaction) {
		t.Fatalf("Bind err = %v; want ErrInvalidReaction for an observe list of the wrong class", err)
	}
	if len(runner.lists) != 0 {
		t.Errorf("the Runner was handed %+v; want no Replace for a generation refused before construction", runner.lists)
	}
	if engine.bound() != nil {
		t.Errorf("an Agent was installed despite the refusal; want the holder left unbound")
	}
}

// A seed whose sync entry takes a Floor guard's id is refused by the engine's own seed check BEFORE
// its moved observe list reaches the Runner: the observe list passes the lane rules on its own, so
// only the whole-seed check keeps it off the Runner, and the bind fails with construction's own
// typed refusal.
func TestLateEngineBindRefusesAReservedSyncIDBeforeTheRunner(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	runner := &recordingRunner{}
	built := []domain.Reaction{observeReaction("built")}
	moved := []domain.Reaction{observeReaction("moved")}
	engine.seedReactions(apogee.Generation{Observe: moved, Sync: []domain.Reaction{gateReaction("read-cache")}})

	err := bindOverRunner(t, engine, runner, built)

	if refused := (*apogee.SeedRefusedError)(nil); !errors.As(err, &refused) {
		t.Fatalf("Bind err = %v; want a *SeedRefusedError for a sync entry named after a Floor guard", err)
	}
	if !errors.Is(err, apogee.ErrInvalidReaction) {
		t.Errorf("Bind err = %v; want it to carry ErrInvalidReaction", err)
	}
	if len(runner.lists) != 0 {
		t.Errorf("the Runner was handed %+v; want no Replace for a seed the engine refuses", runner.lists)
	}
	if engine.bound() != nil {
		t.Errorf("an Agent was installed despite the refusal; want the holder left unbound")
	}
}

// A construction refused AFTER the bind handed the Runner a moved observe list hands the Runner back
// the list it was built from: a refused bind moves neither half, so a later bind compares against
// the list the Runner really holds.
func TestLateEngineBindRefusedHandsTheRunnerBackItsList(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })
	runner := &recordingRunner{}
	built := []domain.Reaction{observeReaction("built")}
	// The moved observe list passes the engine's seed check and reaches the Runner; the held profile
	// lies outside the seed, so construction refuses it after the hand-over.
	moved := []domain.Reaction{observeReaction("moved")}
	engine.seedReactions(apogee.Generation{Observe: moved})
	if err := engine.SetProfile(apogee.ModelProfile{ToolCallFormat: "no-such-format"}); err != nil {
		t.Fatalf("SetProfile while unbound: %v; want it held for the bind", err)
	}

	err := bindOverRunner(t, engine, runner, built)

	if err == nil {
		t.Fatalf("Bind err = nil; want the construction's refusal of the held profile")
	}
	if refused := (*apogee.SeedRefusedError)(nil); errors.As(err, &refused) {
		t.Fatalf("Bind err = %v; want a construction failure outside the seed, not a seed refusal", err)
	}
	if want := [][]domain.Reaction{moved, built}; !reflect.DeepEqual(runner.lists, want) {
		t.Errorf("the Runner was handed %+v; want the moved list, then the built list back", runner.lists)
	}
}

// ---------------------------------------------------------------------------
// The session's undo journal (ADR 0074)
// ---------------------------------------------------------------------------

// The composition root opens the session's undo journal the moment its id is known, which on a
// pre-bound session is long before any Agent exists — and a /clear before a server is picked mints
// another id and opens another journal. So the holder REMEMBERS the last one and installs it at the
// bind: without that, the session would record into construction's in-memory journal and the store
// under the new session's name would stay empty for the whole run. The note travels with it,
// because it is what `/undo` says about what it can reach.
func TestLateEngineRemembersTheUndoJournalUntilTheBind(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })

	if engine.pendingJournal != nil {
		t.Fatalf("a fresh holder already carries a journal: %+v", engine.pendingJournal)
	}

	// The boot session's journal, and then the one a /clear opened under the new session id.
	engine.SetJournal(undo.New(), "git not found")
	rotated := undo.New()
	engine.SetJournal(rotated, "")

	if err := engine.Bind(validCfg(t), apogee.New); err != nil {
		t.Fatalf("Bind: %v", err)
	}

	if note := engine.bound().UndoNote(); note != "" {
		t.Errorf("the bound Agent's undo note = %q; want the journal the /clear opened, whose note is empty", note)
	}
	if engine.pendingJournal == nil || engine.pendingJournal.journal != rotated {
		t.Errorf("pendingJournal = %+v; want the journal the /clear opened", engine.pendingJournal)
	}
}

// A nil journal is ignored rather than remembered, exactly as the Agent's own SetJournal refuses
// one: forgetting the journal at a boundary would take `/undo` away for the rest of the session.
func TestLateEngineIgnoresANilUndoJournal(t *testing.T) {
	t.Parallel()

	engine := newLateEngine(domain.ModeAskBefore, true)
	t.Cleanup(func() { _ = engine.Close() })

	held := undo.New()
	engine.SetJournal(held, "workspace mismatch")
	engine.SetJournal(nil, "")

	if engine.pendingJournal == nil || engine.pendingJournal.journal != held {
		t.Errorf("pendingJournal = %+v; want the journal a nil push left alone", engine.pendingJournal)
	}
}

// `/redo` has no business with the upstream: an unbound holder has undone nothing, so the honest
// refusal is the empty stack's rather than "pick a server" — the shape UndoRevert already answers in.
func TestLateEngineRedoRefusesUnboundWithTheEmptyStack(t *testing.T) {
	t.Parallel()

	var engine lateEngine

	if _, ok := engine.RedoPreview(); ok {
		t.Error("RedoPreview reports something to redo on an unbound holder")
	}
	if _, err := engine.RedoRevert(1); !errors.Is(err, undo.ErrNothingToRedo) {
		t.Errorf("RedoRevert err = %v; want undo.ErrNothingToRedo", err)
	}
}
