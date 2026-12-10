package tui

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/scheme"
	"github.com/airiclenz/apogee/internal/testtime"
)

// ----------------------------------------------------------------------------
// Heartbeat harness
// ----------------------------------------------------------------------------

// The tick chain is proven the way the spinner's is (TestSpinnerTickChainGeneration): synthetic
// Msgs into Update, asserting the state, the transcript, and whether a Cmd was scheduled. Only the
// two Init tests actually RUN a Cmd; every fold test feeds the beat directly, so nothing waits on
// a real beat interval.

// fakeHeartbeat is a scripted beat source. Each call yields the next beat in the script and the
// last one repeats forever, so "down, down, then up" can be beaten as many times as a test likes.
// An empty script beats a reachable server. It is called from a Cmd goroutine, so its counter is
// guarded.
type fakeHeartbeat struct {
	mu     sync.Mutex
	calls  int
	script []heartbeat.Beat
}

func (f *fakeHeartbeat) beat(context.Context) heartbeat.Beat {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if len(f.script) == 0 {
		return heartbeat.Beat{State: heartbeat.Up, ActiveModel: "test-model", ContextWindow: 32768}
	}
	return f.script[min(f.calls-1, len(f.script)-1)]
}

// count reports how many beats have been asked for.
func (f *fakeHeartbeat) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// wireHeartbeat builds a ready, idle model over opts with hb wired into the monitor seam.
func wireHeartbeat(t *testing.T, opts Options, hb *fakeHeartbeat) Model {
	t.Helper()
	serverSeams(&opts).beat = hb.beat
	return newTestModelEng(t, &fakeEngine{}, opts)
}

// upBeat is one observation of a reachable server serving model in window tokens.
func upBeat(model string, window int) heartbeat.Beat {
	return heartbeat.Beat{
		State:           heartbeat.Up,
		ActiveModel:     model,
		ContextWindow:   window,
		AvailableModels: []heartbeat.ModelSummary{{ID: model, ContextWindow: window}},
	}
}

// downBeat is one observation that could not read the server — a finding, never an error.
func downBeat(failure string) heartbeat.Beat { return heartbeat.Beat{Failure: failure} }

// foldBeatMsg feeds one landed beat of the model's LIVE generation through Update.
func foldBeatMsg(t *testing.T, m Model, beat heartbeat.Beat) Model {
	t.Helper()
	return step(t, m, beatMsg{gen: m.hb.gen, beat: beat})
}

// fakeRebind stands in for the composition root's rebind closure: it records every
// (model, window, dialect) it was asked to bind and answers with what the binary would have bound —
// by default exactly what was observed, which is the unpinned case. It is called synchronously from
// the beat fold, on the test's own goroutine, so it needs no guard.
type fakeRebind struct {
	calls  []rebindCall
	answer func(model string, window int) (RebindResult, error)
}

// rebindCall is one binding the TUI asked the composition root to resolve and apply.
type rebindCall struct {
	model   string
	window  int
	dialect domain.EffortDialect
}

func (f *fakeRebind) rebind(model string, window int, dialect domain.EffortDialect) (RebindResult, error) {
	f.calls = append(f.calls, rebindCall{model: model, window: window, dialect: dialect})
	if f.answer != nil {
		return f.answer(model, window)
	}
	return RebindResult{Model: model, ContextWindow: window}, nil
}

// wireRebind builds a ready, idle model with BOTH upstream seams wired: hb observes, rb applies.
func wireRebind(t *testing.T, opts Options, hb *fakeHeartbeat, rb *fakeRebind) Model {
	t.Helper()
	serverSeams(&opts).rebind = rb.rebind
	return wireHeartbeat(t, opts, hb)
}

// unbound is opts with no model or window bound at launch — the async cold start the binary hands
// the TUI once startup discovery is the first beat.
func unbound(opts Options) Options {
	opts.Model, opts.ContextWindow = "", 0
	return opts
}

// noteTexts returns every transcript note in display order, so a whole beat script's narration can
// be asserted as one sequence rather than as a bag of substrings.
func noteTexts(m Model) []string {
	var out []string
	for _, e := range m.transcript.entries {
		if e.kind == entryNote {
			out = append(out, e.text)
		}
	}
	return out
}

// countNotes counts the transcript notes containing want.
func countNotes(m Model, want string) int {
	n := 0
	for _, e := range m.transcript.entries {
		if e.kind == entryNote && strings.Contains(e.text, want) {
			n++
		}
	}
	return n
}

// firstBeat runs Init's Cmd and returns the beatMsg it yields. With the virtual cursor retired
// there is no blink Cmd to batch the beat with, so Init's Cmd IS the beat and lands directly; the
// batch arm is kept because a Cmd batched onto it later must not silently stop the chain — its
// members are run concurrently and the beat taken from whichever finishes first.
func firstBeat(t *testing.T, cmd tea.Cmd) beatMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("Init returned no Cmd — the heartbeat chain never started")
	}
	switch msg := cmd().(type) {
	case beatMsg:
		return msg
	case tea.BatchMsg:
		out := make(chan tea.Msg, len(msg))
		for _, c := range msg {
			go func() { out <- c() }()
		}
		deadline := time.After(testtime.Budget(5 * time.Second))
		for range msg {
			select {
			case landed := <-out:
				if beat, ok := landed.(beatMsg); ok {
					return beat
				}
			case <-deadline:
				t.Fatal("no beatMsg five seconds after Init — the first beat never fired")
			}
		}
		t.Fatal("Init's batch carried no beatMsg — the first beat never fired")
	default:
		t.Fatalf("Init's Cmd yielded %T, want a batch carrying the first beat", msg)
	}
	return beatMsg{}
}

// ----------------------------------------------------------------------------
// The tick chain
// ----------------------------------------------------------------------------

// The first beat fires from Init, not one interval later: startup discovery IS that beat now, so
// the footer must stop saying "connecting…" as soon as the server answers rather than one beat
// interval after the TUI paints.
func TestInitFiresImmediateBeat(t *testing.T) {
	t.Parallel()

	fake := &fakeHeartbeat{script: []heartbeat.Beat{upBeat("served-model", 16384)}}
	m := wireHeartbeat(t, testOpts, fake)

	if m.hb.gen != 1 {
		t.Fatalf("hb.gen = %d, want 1 — a wired monitor arms the chain at construction", m.hb.gen)
	}
	landed := firstBeat(t, m.Init())
	if landed.gen != 1 {
		t.Errorf("first beat carries generation %d, want the armed 1", landed.gen)
	}
	if landed.beat.State != heartbeat.Up || landed.beat.ActiveModel != "served-model" {
		t.Errorf("first beat = %+v, want the scripted reachable observation", landed.beat)
	}
	if got := fake.count(); got != 1 {
		t.Errorf("monitor beaten %d times from Init, want exactly 1", got)
	}
}

// The chain re-arms from the LANDED beat (never a fixed clock, so beats cannot overlap), and both
// heartbeat Msgs carry the spinner's generation guard: a Msg from a retired chain changes nothing
// and schedules nothing, so two chains can never beat at once.
func TestBeatChainReArmsAndStaleGenIsInert(t *testing.T) {
	t.Parallel()

	m := wireHeartbeat(t, testOpts, &fakeHeartbeat{})

	live, cmd := stepCmd(t, m, beatMsg{gen: m.hb.gen, beat: upBeat("test-model", 32768)})
	if cmd == nil {
		t.Fatal("a landed beat scheduled no tick — the heartbeat would beat once and stop")
	}
	if _, cmd := stepCmd(t, live, heartbeatTickMsg{gen: live.hb.gen}); cmd == nil {
		t.Error("a live tick issued no beat — the chain died at the first interval")
	}

	stale, cmd := stepCmd(t, live, beatMsg{gen: live.hb.gen + 1, beat: downBeat("boom")})
	if cmd != nil {
		t.Error("a beat from a retired chain re-armed the chain — two chains would beat at once")
	}
	if stale.hb.offline || stale.hb.failures != live.hb.failures || stale.hb.lastFailure != live.hb.lastFailure {
		t.Errorf("a retired chain's beat was folded: %+v, want %+v untouched", stale.hb, live.hb)
	}
	if _, cmd := stepCmd(t, live, heartbeatTickMsg{gen: live.hb.gen + 1}); cmd != nil {
		t.Error("a tick from a retired chain issued a beat")
	}
}

// The chain runs on the host's stated cadence when it states one, and on heartbeat.Interval when it
// does not: the tick a landed beat schedules fires one BeatInterval later. That is the seam a driven
// test watches two failed beats through without sitting out two minutes of wall clock.
func TestBeatTickRunsOnTheStatedInterval(t *testing.T) {
	t.Parallel()

	if got := wireHeartbeat(t, testOpts, &fakeHeartbeat{}).beatInterval(); got != heartbeat.Interval {
		t.Errorf("an unstated cadence is %v, want heartbeat.Interval (%v)", got, heartbeat.Interval)
	}

	opts := testOpts
	opts.BeatInterval = 10 * time.Millisecond
	m := wireHeartbeat(t, opts, &fakeHeartbeat{})
	tick := make(chan tea.Msg, 1)
	go func() { tick <- m.beatTick()() }()
	select {
	case msg := <-tick:
		if got, ok := msg.(heartbeatTickMsg); !ok || got.gen != m.hb.gen {
			t.Errorf("the tick yielded %#v, want the live chain's heartbeatTickMsg (gen %d)", msg, m.hb.gen)
		}
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatalf("no tick %v into a 10ms cadence — the stated BeatInterval was not used", testtime.Budget(5*time.Second))
	}
}

// takeOffline folds a landed beat and then the debounce's consecutive failures, so the returned
// Model's footer says offline exactly as a session that lost its server mid-way would.
func takeOffline(t *testing.T, m Model) Model {
	t.Helper()
	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	for range offlineFailureThreshold {
		m = foldBeatMsg(t, m, downBeat("timeout"))
	}
	if !m.hb.offline {
		t.Fatal("the debounce's failures did not take the footer offline")
	}
	return m
}

// While the footer says offline an unstated cadence shortens to heartbeat.OfflineInterval, so a
// server that comes back is noticed within seconds; the beat that crosses back online restores
// heartbeat.Interval.
func TestBeatIntervalOfflineUsesOfflineCadence(t *testing.T) {
	t.Parallel()

	m := takeOffline(t, wireHeartbeat(t, testOpts, &fakeHeartbeat{}))
	if got := m.beatInterval(); got != heartbeat.OfflineInterval {
		t.Errorf("the offline cadence is %v, want heartbeat.OfflineInterval (%v)", got, heartbeat.OfflineInterval)
	}

	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	if got := m.beatInterval(); got != heartbeat.Interval {
		t.Errorf("the cadence after recovery is %v, want heartbeat.Interval (%v)", got, heartbeat.Interval)
	}
}

// A host-stated BeatInterval is the cadence in both states: the offline shortening applies only to
// the unstated default, so a Driver that set its own cadence keeps it while the server is down.
func TestStatedBeatIntervalWinsWhileOffline(t *testing.T) {
	t.Parallel()

	opts := testOpts
	opts.BeatInterval = 250 * time.Millisecond
	m := takeOffline(t, wireHeartbeat(t, opts, &fakeHeartbeat{}))

	if got := m.beatInterval(); got != opts.BeatInterval {
		t.Errorf("the offline cadence is %v, want the stated BeatInterval (%v)", got, opts.BeatInterval)
	}
}

// ----------------------------------------------------------------------------
// The on-demand beat (single-flight)
// ----------------------------------------------------------------------------

// runBeat runs a Cmd the test expects to be one immediate beat — never a tick, which would park for
// a whole interval — and returns the beat it reports.
func runBeat(t *testing.T, cmd tea.Cmd) beatMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("no Cmd issued, want one immediate beat")
	}
	out := make(chan tea.Msg, 1)
	go func() { out <- cmd() }()
	select {
	case msg := <-out:
		beat, ok := msg.(beatMsg)
		if !ok {
			t.Fatalf("the Cmd yielded %T, want a beatMsg", msg)
		}
		return beat
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("the Cmd did not report a beat — it was a tick, not an immediate beat")
	}
	return beatMsg{}
}

// landedIdle is a wired model whose Init beat has landed clean: nothing is in flight, and the chain
// waits on its tick.
func landedIdle(t *testing.T, fake *fakeHeartbeat) Model {
	t.Helper()
	m := wireHeartbeat(t, testOpts, fake)
	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	if m.hb.inFlight || m.hb.wanted {
		t.Fatalf("after the first landing inFlight=%v wanted=%v, want both false", m.hb.inFlight, m.hb.wanted)
	}
	return m
}

// With nothing in flight, a request fires one beat now on a fresh chain: the generation bump
// retires the pending tick, so the chain stays one chain.
func TestRequestBeatIssuesOneBeatNow(t *testing.T) {
	t.Parallel()

	fake := &fakeHeartbeat{}
	m := landedIdle(t, fake)
	oldGen := m.hb.gen

	cmd := m.requestBeat()
	landed := runBeat(t, cmd)
	if m.hb.gen != oldGen+1 || landed.gen != m.hb.gen {
		t.Errorf("gen %d -> %d, beat carries %d; want a fresh chain (%d) carried by the beat", oldGen, m.hb.gen, landed.gen, oldGen+1)
	}
	if !m.hb.inFlight {
		t.Error("the requested beat is not marked in flight")
	}
	if got := fake.count(); got != 1 {
		t.Errorf("monitor beaten %d times by one request, want exactly 1", got)
	}
	if _, cmd := stepCmd(t, m, heartbeatTickMsg{gen: oldGen}); cmd != nil {
		t.Error("the retired chain's pending tick still issued a beat — two chains would beat at once")
	}
}

// With a beat in flight, a second request issues nothing: it is only marked wanted, and the beat
// already out answers it.
func TestRequestBeatWhileInFlightIssuesNone(t *testing.T) {
	t.Parallel()

	fake := &fakeHeartbeat{}
	m := landedIdle(t, fake)
	first := m.requestBeat()
	if first == nil {
		t.Fatal("the first request issued no beat")
	}
	gen := m.hb.gen

	if cmd := m.requestBeat(); cmd != nil {
		t.Error("a request while a beat is in flight issued a second beat")
	}
	if m.hb.gen != gen {
		t.Errorf("gen moved %d -> %d; a request while in flight must not retire the beat already out", gen, m.hb.gen)
	}
	if !m.hb.wanted {
		t.Error("the request while in flight was not recorded as wanted")
	}

	// A clean landing answers it: wanted clears, nothing is in flight, and the chain re-arms on its
	// tick rather than beating again.
	after, cmd := stepCmd(t, m, beatMsg{gen: gen, beat: upBeat("test-model", 32768)})
	if cmd == nil {
		t.Fatal("the landing scheduled nothing — the chain stopped")
	}
	if after.hb.wanted || after.hb.inFlight || after.hb.gen != gen {
		t.Errorf("after a clean landing wanted=%v inFlight=%v gen=%d; want false, false, %d (a tick, no follow-up)",
			after.hb.wanted, after.hb.inFlight, after.hb.gen, gen)
	}
}

// A request made while a beat was in flight is answered by that beat; when it failed, it may have
// left before the server came back, so the landing issues exactly ONE immediate follow-up beat, and
// that follow-up's own landing re-arms the chain normally.
func TestRequestBeatAfterFailedInFlightBeatFollowsUpOnce(t *testing.T) {
	t.Parallel()

	fake := &fakeHeartbeat{script: []heartbeat.Beat{downBeat("boom")}}
	m := landedIdle(t, fake)
	if m.requestBeat() == nil {
		t.Fatal("the first request issued no beat")
	}
	if m.requestBeat() != nil {
		t.Fatal("the second request issued a beat while one was in flight")
	}
	gen := m.hb.gen

	after, cmd := stepCmd(t, m, beatMsg{gen: gen, beat: downBeat("boom")})
	follow := runBeat(t, cmd)
	if after.hb.gen != gen+1 || follow.gen != after.hb.gen {
		t.Errorf("follow-up on gen %d (model gen %d), want a fresh chain %d", follow.gen, after.hb.gen, gen+1)
	}
	if after.hb.wanted || !after.hb.inFlight {
		t.Errorf("after the failed landing wanted=%v inFlight=%v, want false, true (the follow-up is out)", after.hb.wanted, after.hb.inFlight)
	}

	// The follow-up fails too: no second follow-up — the chain goes back to its tick.
	final, cmd := stepCmd(t, after, beatMsg{gen: after.hb.gen, beat: downBeat("boom")})
	if cmd == nil {
		t.Fatal("the follow-up's landing scheduled nothing — the chain stopped")
	}
	if final.hb.gen != after.hb.gen || final.hb.inFlight || final.hb.wanted {
		t.Errorf("after the follow-up landed gen=%d inFlight=%v wanted=%v; want gen %d and a tick, not another beat",
			final.hb.gen, final.hb.inFlight, final.hb.wanted, after.hb.gen)
	}
	if got := fake.count(); got != 1 {
		t.Errorf("monitor beaten %d times, want exactly the one follow-up", got)
	}
}

// A retired chain's beat landing is inert, so it must not clear the in-flight mark of the chain
// that replaced it — otherwise a request would put a second beat of the live chain in flight.
func TestRetiredBeatLandingKeepsInFlight(t *testing.T) {
	t.Parallel()

	m := landedIdle(t, &fakeHeartbeat{})
	if m.requestBeat() == nil {
		t.Fatal("the request issued no beat")
	}
	retired := m.hb.gen
	if m.armBeat() == nil { // a /server switch or profile load arms over the beat in flight
		t.Fatal("armBeat issued no beat")
	}

	after, cmd := stepCmd(t, m, beatMsg{gen: retired, beat: upBeat("test-model", 32768)})
	if cmd != nil {
		t.Error("a retired chain's landing scheduled something")
	}
	if !after.hb.inFlight {
		t.Error("a retired chain's landing cleared the live chain's in-flight mark")
	}
	if cmd := after.requestBeat(); cmd != nil {
		t.Error("a request after a retired landing issued a second beat of the live chain")
	}
}

// Init's start-up beat counts as in flight from construction: a request before it lands only marks
// wanted and issues no second beat.
func TestRequestBeatBeforeFirstLandingIssuesNone(t *testing.T) {
	t.Parallel()

	fake := &fakeHeartbeat{}
	m := wireHeartbeat(t, testOpts, fake)
	if !m.hb.inFlight {
		t.Fatal("a fresh wired model does not count Init's beat as in flight")
	}
	if cmd := m.requestBeat(); cmd != nil {
		t.Error("a request before the first landing issued a second beat")
	}
	if !m.hb.wanted || m.hb.gen != 1 {
		t.Errorf("wanted=%v gen=%d, want true and the Init chain's 1 untouched", m.hb.wanted, m.hb.gen)
	}
	if landed := firstBeat(t, m.Init()); landed.gen != 1 {
		t.Errorf("Init's beat carries gen %d, want 1 — the request must not retire it", landed.gen)
	}
	if got := fake.count(); got != 1 {
		t.Errorf("monitor beaten %d times, want only Init's one", got)
	}

	unwired := newTestModel(t)
	if unwired.hb.inFlight {
		t.Error("an unwired model counts a beat in flight")
	}
	if cmd := unwired.requestBeat(); cmd != nil || unwired.hb.wanted {
		t.Error("an unwired model's request issued or recorded something")
	}
}

// An unwired monitor is completely inert: no chain is armed, Init returns nothing to run, a stray
// beat is not folded, and nothing is ever blocked. This is what keeps every hand-built test
// Options — and any embedder that wires no monitor — behaving exactly as before the heartbeat.
func TestHeartbeatUnwiredIsInert(t *testing.T) {
	t.Parallel()

	m := newTestModel(t) // testOpts wires no Heartbeat
	if m.hb.gen != 0 {
		t.Errorf("hb.gen = %d, want 0 — an unwired monitor arms no chain", m.hb.gen)
	}
	if m.beatCmd() != nil {
		t.Error("beatCmd built a Cmd with no monitor wired")
	}
	assertNoBatch(t, m.Init())

	after, cmd := stepCmd(t, m, beatMsg{gen: 0, beat: downBeat("boom")})
	if cmd != nil {
		t.Error("a stray beat started a chain on an unwired model")
	}
	if after.hb.offline || after.hb.failures != 0 {
		t.Errorf("a stray beat was folded into an unwired model: %+v", after.hb)
	}
	if after.blockedUpstream() {
		t.Error("an unwired model blocks the upstream; with nothing observing the server it has no standing to refuse")
	}
}

// assertNoBatch proves cmd starts no chain. Init does carry start-up Cmds now — the first beat and
// the prompt-recall load, batched — but tea.Batch drops nils, and this model wires neither seam, so
// the batch collapses back to nil and that nil is the whole proof here. The batched arm covers what
// a wired seam would hand us: a batch resolves to its BatchMsg at once, while a Cmd that parks (a
// timer, say) never answers, so a short wait tells the two apart without executing what it holds.
func assertNoBatch(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	out := make(chan tea.Msg, 1)
	go func() { out <- cmd() }()
	select {
	case msg := <-out:
		if _, ok := msg.(tea.BatchMsg); ok {
			t.Error("Init batched a Cmd onto its start-up Cmd; an unwired monitor must start no chain")
		}
	case <-time.After(testtime.Fixed(250 * time.Millisecond)):
	}
}

// ----------------------------------------------------------------------------
// The offline state and its debounce
// ----------------------------------------------------------------------------

// Before any beat has landed there is nothing to weigh a failure against, so a cold start against
// a server that is not running says so on the first failed beat — no debounce, one note.
func TestColdStartFailureIsOfflineImmediately(t *testing.T) {
	t.Parallel()

	const failure = "apogee: model discovery: dial tcp 127.0.0.1:1: connect: connection refused"
	m := wireHeartbeat(t, testOpts, &fakeHeartbeat{})
	m = foldBeatMsg(t, m, downBeat(failure))

	if !m.hb.offline {
		t.Fatal("the first-ever failed beat left the model online; a cold start must say so at once")
	}
	if n := countNotes(m, "server offline"); n != 1 {
		t.Errorf("offline notes = %d, want exactly 1", n)
	}
	if n := countNotes(m, failure); n != 1 {
		t.Errorf("the offline note does not quote the failure; entries = %+v", m.transcript.entries)
	}
}

// Once a beat has landed, one failure is not evidence: discovery's timeout can elapse on a merely
// saturated server, and a footer that flickers offline mid-session would be worse than useless.
// The state crosses on the second consecutive idle failure, and notes it exactly once.
func TestOfflineDebouncesAtIdle(t *testing.T) {
	t.Parallel()

	m := wireHeartbeat(t, testOpts, &fakeHeartbeat{})
	m = foldBeatMsg(t, m, upBeat("test-model", 32768))

	m = foldBeatMsg(t, m, downBeat("timeout"))
	if m.hb.offline {
		t.Fatal("one failed beat after a success flipped the footer offline; the debounce is the whole point")
	}
	if n := countNotes(m, "server offline"); n != 0 {
		t.Errorf("offline notes after one failure = %d, want 0", n)
	}
	if m.hb.failures != 1 {
		t.Errorf("failure counter = %d, want 1", m.hb.failures)
	}

	m = foldBeatMsg(t, m, downBeat("timeout"))
	if !m.hb.offline {
		t.Fatal("two consecutive idle failures did not flip the footer offline")
	}
	if n := countNotes(m, "server offline"); n != 1 {
		t.Errorf("offline notes after two failures = %d, want exactly 1", n)
	}

	m = foldBeatMsg(t, m, downBeat("timeout"))
	if n := countNotes(m, "server offline"); n != 1 {
		t.Errorf("a further failed beat noted the crossing again (%d notes); the transcript would fill at one line per beat", n)
	}
}

// An outage once a beat has landed, or on a server `/server` moved to, is news about the session
// rather than a record of how it started: its offline note, and the change the recovering beat
// brings, stay saved with the session record — only a cold start's are display-only.
func TestOfflineMidSessionStaysInTheRecord(t *testing.T) {
	t.Parallel()

	saved := func(t *testing.T, m Model) string {
		t.Helper()
		p, ok := m.snapshotPayload(domain.Session{})
		if !ok {
			t.Fatal("snapshotPayload failed")
		}
		return string(p.transcript)
	}

	t.Run("a mid-session outage", func(t *testing.T) {
		t.Parallel()
		m := wireRebind(t, testOpts, &fakeHeartbeat{}, &fakeRebind{})
		m = foldBeatMsg(t, m, upBeat("test-model", 32768))
		for range offlineFailureThreshold {
			m = foldBeatMsg(t, m, downBeat("timeout"))
		}
		m = foldBeatMsg(t, m, upBeat("other-model", 16384))

		blob := saved(t, m)
		if !strings.Contains(blob, offlineNote("timeout")) {
			t.Errorf("the record lost the mid-session offline note: %s; notes = %q", blob, noteTexts(m))
		}
		if !strings.Contains(blob, "→ other-model") {
			t.Errorf("the record lost the recovering beat's change: %s; notes = %q", blob, noteTexts(m))
		}
	})

	t.Run("a /server switch's cold failure", func(t *testing.T) {
		t.Parallel()
		m := wireRebind(t, testOpts, &fakeHeartbeat{}, &fakeRebind{})
		m = foldBeatMsg(t, m, upBeat("test-model", 32768))
		next, _ := m.foldServerSwitch("test-host", ServerSwitchResult{Endpoint: "http://elsewhere:1", HostAlias: "elsewhere"}, choiceRecord{})
		m = foldBeatMsg(t, next.(Model), downBeat("refused"))

		if blob := saved(t, m); !strings.Contains(blob, offlineNote("refused")) {
			t.Errorf("the record lost the switched server's offline note: %s; notes = %q", blob, noteTexts(m))
		}
	})
}

// A failed beat while an Exchange is in flight is IGNORED — state, counter and words untouched. A
// streaming reply is stronger evidence that the server is there than a timed-out /v1/models on a
// single-slot server busy serving that very stream.
func TestBusyFailureNeverFlipsOffline(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		everOnline bool
	}{
		{"after a landed beat", true},
		{"before any beat has landed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			m := wireHeartbeat(t, testOpts, &fakeHeartbeat{})
			if tc.everOnline {
				m = foldBeatMsg(t, m, upBeat("test-model", 32768))
			}
			startStubWorker(t, &m)

			busy, cmd := stepCmd(t, m, beatMsg{gen: m.hb.gen, beat: downBeat("timeout")})
			if cmd == nil {
				t.Error("a failed beat while busy killed the chain; the monitor must keep beating")
			}
			if busy.hb.offline {
				t.Error("a failed beat while busy flipped the footer offline mid-exchange")
			}
			if busy.hb.failures != 0 {
				t.Errorf("failure counter = %d, want 0 — a busy-time failure is not counted", busy.hb.failures)
			}
			if busy.hb.lastFailure != "" {
				t.Errorf("lastFailure = %q, want it untouched", busy.hb.lastFailure)
			}
			if busy.state != stateRunning {
				t.Errorf("state = %v, want the Exchange left running", busy.state)
			}
			if n := countNotes(busy, "server offline"); n != 0 {
				t.Errorf("a busy-time failure wrote %d offline notes, want 0", n)
			}
		})
	}
}

// upstreamReport is one publish through [Options.ReportUpstream], recorded as the pair it carried.
type upstreamReport struct {
	state   heartbeat.State
	failure string
}

// recordUpstream wires opts.ReportUpstream to append every publish to reports.
func recordUpstream(opts *Options, reports *[]upstreamReport) {
	opts.ReportUpstream = func(state heartbeat.State, failure string) {
		*reports = append(*reports, upstreamReport{state: state, failure: failure})
	}
}

// The beat State behind the footer's verdict is PUBLISHED at the footer's crossings — the first
// contact (nothing published yet), offline with the crossing beat's State and words, back up, and
// the cold reset a `/server` switch is — and at every idle-folded State change while the footer
// stays offline (Absent → Rejected → Absent), so the latch never goes stale under a footer that has
// not moved. A debounced single failure on an online session, a failed beat during a busy Exchange
// and a repeat of the State already published all stay silent. The binary latches this pair to
// refuse a `/schedule` Firing on an absent server (cmd/apogee/schedule.go), so what it holds must be
// the footer's own debounced verdict, fold rules and all, and never a re-derivation from raw beats.
func TestReportUpstreamPublishesTheThreeCrossingsOnly(t *testing.T) {
	t.Parallel()

	var reports []upstreamReport
	opts := testOpts
	recordUpstream(&opts, &reports)
	seams := serverSeams(&opts)
	seams.list, seams.switchTo = staticServers(twoServers), (&fakeSwitch{}).switchTo
	m := wireRebind(t, opts, &fakeHeartbeat{}, &fakeRebind{})

	m = foldBeatMsg(t, m, upBeat("test-model", 32768)) // first contact: nothing published yet
	m = foldBeatMsg(t, m, upBeat("test-model", 32768)) // the State already published: silent
	m = foldBeatMsg(t, m, downBeat("timeout"))         // one failure at idle, footer online: debounced
	if want := []upstreamReport{{state: heartbeat.Up}}; !reflect.DeepEqual(reports, want) {
		t.Fatalf("reports after a first contact and one debounced failure = %+v, want only the first "+
			"contact %+v", reports, want)
	}

	startStubWorker(t, &m)
	m = step(t, m, beatMsg{gen: m.hb.gen, beat: downBeat("timeout")}) // busy: ignored
	m.state = stateIdle
	if len(reports) != 1 {
		t.Fatalf("a failed beat during a busy Exchange published %+v; the fold ignores it", reports[1:])
	}

	rejected := heartbeat.Beat{State: heartbeat.Rejected, Failure: "HTTP 401"}
	m = foldBeatMsg(t, m, downBeat("timeout")) // the second idle failure: the offline crossing
	m = foldBeatMsg(t, m, downBeat("timeout")) // past the crossing, same State: silent
	m = foldBeatMsg(t, m, rejected)            // still offline, now answered: published
	m = foldBeatMsg(t, m, rejected)            // same State again: silent
	m = foldBeatMsg(t, m, downBeat("timeout")) // still offline, absent again: published
	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	m, _ = typeCommand(t, m, "/server remote")

	want := []upstreamReport{
		{state: heartbeat.Up},
		{state: heartbeat.Absent, failure: "timeout"},
		{state: heartbeat.Rejected, failure: "HTTP 401"},
		{state: heartbeat.Absent, failure: "timeout"},
		{state: heartbeat.Up},
		{state: heartbeat.Up},
	}
	if !reflect.DeepEqual(reports, want) {
		t.Errorf("reports = %+v, want %+v — the first contact, offline with the beat's State and words, "+
			"each State change while offline, back up, and the /server reset", reports, want)
	}
	if !m.hb.switched {
		t.Error("the /server move did not land; the reset publish above was not the switch's")
	}
}

// The first idle-folded beat of a launch, and the first after a `/server` move, publishes its State
// whatever it is — an Up one as much as an Absent one — because nothing has been published about
// that server yet: the tracker starts at "nothing published", never at the State zero value Absent,
// and the move's wholesale reset clears it again.
func TestReportUpstreamFirstBeatPublishesItsState(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		moved bool
		beat  heartbeat.Beat
		want  upstreamReport
	}{
		{name: "launch, up", beat: upBeat("test-model", 32768), want: upstreamReport{state: heartbeat.Up}},
		{
			name: "launch, absent", beat: downBeat("connection refused"),
			want: upstreamReport{state: heartbeat.Absent, failure: "connection refused"},
		},
		{name: "after /server, up", moved: true, beat: upBeat("test-model", 32768), want: upstreamReport{state: heartbeat.Up}},
		{
			name: "after /server, absent", moved: true, beat: downBeat("connection refused"),
			want: upstreamReport{state: heartbeat.Absent, failure: "connection refused"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var reports []upstreamReport
			opts := testOpts
			recordUpstream(&opts, &reports)
			seams := serverSeams(&opts)
			seams.list, seams.switchTo = staticServers(twoServers), (&fakeSwitch{}).switchTo
			m := wireRebind(t, opts, &fakeHeartbeat{}, &fakeRebind{})
			if tc.moved {
				m = foldBeatMsg(t, m, upBeat("test-model", 32768))
				m, _ = typeCommand(t, m, "/server remote")
				if !m.hb.switched {
					t.Fatal("the /server move did not land")
				}
				reports = nil
			}

			foldBeatMsg(t, m, tc.beat)

			if want := []upstreamReport{tc.want}; !reflect.DeepEqual(reports, want) {
				t.Errorf("reports = %+v, want the first beat's own State %+v", reports, want)
			}
		})
	}
}

// Recovery crosses back exactly once: the first successful beat after an offline stretch notes it,
// every further success is silent, and the debounce counter is reset for the next stretch.
func TestRecoveryNotesOnce(t *testing.T) {
	t.Parallel()

	m := wireHeartbeat(t, testOpts, &fakeHeartbeat{})
	m = foldBeatMsg(t, m, downBeat("connection refused"))
	if !m.hb.offline {
		t.Fatal("the cold-start failure did not flip the footer offline")
	}

	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	if m.hb.offline {
		t.Fatal("a successful beat left the model offline")
	}
	if n := countNotes(m, onlineNote); n != 1 {
		t.Errorf("recovery notes = %d, want exactly 1", n)
	}
	if m.hb.failures != 0 || m.hb.lastFailure != "" {
		t.Errorf("a landed beat left stale failure evidence: %+v", m.hb)
	}
	if len(m.hb.models) != 1 {
		t.Errorf("the advertised model list was not stashed: %+v", m.hb.models)
	}

	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	if n := countNotes(m, onlineNote); n != 1 {
		t.Errorf("a further healthy beat noted the recovery again (%d notes)", n)
	}
}

// ----------------------------------------------------------------------------
// The submit block
// ----------------------------------------------------------------------------

// A send while the server is offline is refused at the boundary with a clear note once the check
// its ⏎ starts fails — and the typed message stays in the box: the human wrote it, the server's
// absence is not their mistake. The two commands that would open an Exchange are refused the same
// way, while the local verbs stay live.
func TestSubmitBlockedOfflineKeepsInput(t *testing.T) {
	t.Parallel()

	opts := testOpts
	serverSeams(&opts).beat = (&fakeHeartbeat{}).beat
	eng := &fakeEngine{}
	m := newTestModelEng(t, eng, opts)
	m = foldBeatMsg(t, m, downBeat("connection refused"))

	m.input.SetValue("what is the capital of France?")
	m = step(t, m, keyEnter())
	// The ⏎'s check finds the server still down.
	m = foldBeatMsg(t, m, downBeat("connection refused"))

	if m.state != stateIdle {
		t.Errorf("state = %v, want idle after a refused send — no worker may start", m.state)
	}
	if got, want := m.input.Value(), "what is the capital of France?"; got != want {
		t.Errorf("input = %q, want the typed message preserved (%q)", got, want)
	}
	if len(eng.submitted) != 0 {
		t.Errorf("the engine was handed %d inputs while offline, want none", len(eng.submitted))
	}
	if n := countNotes(m, "cannot send — server offline"); n != 1 {
		t.Fatalf("refusal notes = %d, want exactly 1; entries = %+v", n, m.transcript.entries)
	}
	if n := countNotes(m, "cannot send — server offline ("+opts.Endpoint+")"); n != 1 {
		t.Error("the refusal note does not name the endpoint")
	}
	if n := countNotes(m, "connection refused"); n < 1 {
		t.Error("the refusal note does not quote why the server could not be read")
	}

	// The two Exchange-opening commands answer to the same gate…
	m.input.SetValue("/continue")
	m = step(t, m, keyEnter())
	if m.state != stateIdle {
		t.Errorf("/continue ran while offline (state %v)", m.state)
	}
	m.input.SetValue("/compact")
	m = step(t, m, keyEnter())
	if m.state != stateIdle {
		t.Errorf("/compact ran while offline (state %v)", m.state)
	}
	if eng.compactCalls != 0 || len(eng.submitted) != 0 {
		t.Errorf("an Exchange-opening command reached the engine while offline (compact=%d submit=%d)",
			eng.compactCalls, len(eng.submitted))
	}

	// …while the purely local verbs stay live: /clear still starts a fresh session.
	m.input.SetValue("/clear")
	m = step(t, m, keyEnter())
	if n := len(m.transcript.entries); n != 1 || m.transcript.entries[0].kind != entryStartup {
		t.Errorf("/clear did not reset the view while offline: %d entries", n)
	}
	if eng.clearCalls != 1 {
		t.Errorf("ClearContext calls = %d, want 1 — /clear must stay live while the server is away", eng.clearCalls)
	}
}

// Before the first beat binds a model there is nothing to send TO either, and the honest words are
// different: the server has not answered yet rather than gone away. The typed message is preserved
// exactly as in the offline case.
func TestSubmitBlockedBeforeFirstBind(t *testing.T) {
	t.Parallel()

	opts := testOpts
	opts.Model = "" // the async cold start: no model is bound until the first beat lands
	m := wireHeartbeat(t, opts, &fakeHeartbeat{})

	m.input.SetValue("hello")
	m, cmd := stepCmd(t, m, keyEnter())

	if cmd != nil {
		t.Error("a pre-bind submit launched a worker")
	}
	if got := m.input.Value(); got != "hello" {
		t.Errorf("input = %q, want the typed message preserved", got)
	}
	if n := countNotes(m, "still connecting to "+opts.Endpoint); n != 1 {
		t.Fatalf("connecting notes = %d, want exactly 1; entries = %+v", n, m.transcript.entries)
	}
	if n := countNotes(m, "server offline"); n != 0 {
		t.Error("the pre-bind refusal claimed the server is offline; nothing has been observed yet")
	}
}

// ----------------------------------------------------------------------------
// ⏎ while offline: check now, send on recovery
// ----------------------------------------------------------------------------

// offlineAtIdle is a wired model the debounce has taken offline, idle, with no beat in flight.
func offlineAtIdle(t *testing.T, fake *fakeHeartbeat) Model {
	t.Helper()
	m := takeOffline(t, wireHeartbeat(t, testOpts, fake))
	if m.hb.inFlight {
		t.Fatal("precondition: a beat is in flight after the offline crossing")
	}
	return m
}

// enterOffline types draft and presses ⏎ on an offline model, asserting the check the ⏎ owes:
// one checking note, the message kept in the box, no worker, and a send pending.
func enterOffline(t *testing.T, m Model, draft string) (Model, tea.Cmd) {
	t.Helper()
	m.input.SetValue(draft)
	m, cmd := stepCmd(t, m, keyEnter())
	if n := countNotes(m, upstreamCheckNote(testOpts.Endpoint)); n != 1 {
		t.Fatalf("checking notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
	if m.state != stateIdle || m.input.Value() != draft || !m.hb.sendPending {
		t.Fatalf("after ⏎ offline state=%v input=%q pending=%v; want idle, the draft kept, a send pending",
			m.state, m.input.Value(), m.hb.sendPending)
	}
	return m, cmd
}

// A ⏎ while offline checks the server at once; when that check finds it back with the box
// unchanged, the message is sent then — a worker starts and the box empties — with no refusal.
func TestSubmitOfflineChecksAndSendsOnRecovery(t *testing.T) {
	t.Parallel()

	m := offlineAtIdle(t, &fakeHeartbeat{})
	m, cmd := enterOffline(t, m, "hello again")
	check := firstBeat(t, cmd)
	if check.gen != m.hb.gen || !m.hb.inFlight {
		t.Fatalf("the ⏎'s check carries gen %d (model %d, inFlight %v); want the live chain's beat in flight",
			check.gen, m.hb.gen, m.hb.inFlight)
	}

	m, _ = stepCmd(t, m, check)

	if m.state != stateRunning {
		t.Fatalf("state = %v after the check found the server back, want running (the message sent)", m.state)
	}
	if got := m.input.Value(); got != "" {
		t.Errorf("input = %q after the send, want it emptied", got)
	}
	if m.hb.sendPending || m.hb.sendDue {
		t.Error("the pending send outlived the landing that sent it")
	}
	if n := countNotes(m, "cannot send"); n != 0 {
		t.Errorf("a recovered send was also refused (%d refusal notes)", n)
	}
}

// The landing that sends on recovery does not batch the chain's tick with the send: a batch's
// goroutine waits on every member, so a batched tick would park it a whole beat interval beside
// the send. It batches a beatRearmMsg on the live chain instead, whose fold arms the tick on its
// own — running that Cmd yields the tick itself, not a batch — and a rearm from a chain retired
// meanwhile arms nothing, so the live chain never holds two ticks.
func TestSubmitOfflineRecoveryArmsTickUnbatched(t *testing.T) {
	t.Parallel()

	opts := testOpts
	opts.BeatInterval = testtime.Fixed(10 * time.Millisecond)
	m := takeOffline(t, wireHeartbeat(t, opts, &fakeHeartbeat{}))
	m, cmd := enterOffline(t, m, "hello again")
	m, cmd = stepCmd(t, m, firstBeat(t, cmd))
	if m.state != stateRunning {
		t.Fatalf("state = %v after the check found the server back, want running (the message sent)", m.state)
	}

	rearm := takeRearm(t, cmd)
	if rearm.gen != m.hb.gen {
		t.Fatalf("rearm carries gen %d, want the live chain's %d", rearm.gen, m.hb.gen)
	}
	m, cmd = stepCmd(t, m, rearm)
	if cmd == nil {
		t.Fatal("the rearm armed no tick — the chain stopped after the send")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		tick, ok := msg.(heartbeatTickMsg)
		if !ok {
			t.Fatalf("the rearm's Cmd yielded %T, want the tick alone (heartbeatTickMsg)", msg)
		}
		if tick.gen != m.hb.gen {
			t.Errorf("the tick carries gen %d, want the live chain's %d", tick.gen, m.hb.gen)
		}
	case <-time.After(testtime.Budget(5 * time.Second)):
		t.Fatal("the rearm's tick never fired on a 10ms cadence")
	}

	if _, stale := stepCmd(t, m, beatRearmMsg{gen: m.hb.gen - 1}); stale != nil {
		t.Error("a rearm from a retired chain armed a tick beside the live chain's")
	}
}

// takeRearm runs the members of the recovery landing's batch concurrently and returns the
// beatRearmMsg among them, failing when the batch carries none (a tick batched with the send).
func takeRearm(t *testing.T, cmd tea.Cmd) beatRearmMsg {
	t.Helper()
	if cmd == nil {
		t.Fatal("the recovery landing returned no Cmd")
	}
	batch, ok := cmd().(tea.BatchMsg)
	if !ok {
		t.Fatal("the recovery landing's Cmd is not a batch of the send and its rearm")
	}
	out := make(chan tea.Msg, len(batch))
	for _, c := range batch {
		go func() { out <- c() }()
	}
	deadline := time.After(testtime.Budget(5 * time.Second))
	for range batch {
		select {
		case landed := <-out:
			if rearm, ok := landed.(beatRearmMsg); ok {
				return rearm
			}
		case <-deadline:
			t.Fatal("no beatRearmMsg from the recovery landing's batch within the budget")
		}
	}
	t.Fatal("the recovery landing's batch carried no beatRearmMsg — the tick rides the send's batch")
	return beatRearmMsg{}
}

// A draft edited while the check was out is not what the human sent: nothing goes, nothing is
// refused, and the edited text stays in the box.
func TestSubmitOfflineEditedDraftNotSent(t *testing.T) {
	t.Parallel()

	m := offlineAtIdle(t, &fakeHeartbeat{})
	m, cmd := enterOffline(t, m, "hello again")
	check := firstBeat(t, cmd)
	m.input.SetValue("hello again, edited")

	m, _ = stepCmd(t, m, check)

	if m.state != stateIdle {
		t.Errorf("state = %v, want idle — an edited draft must not be sent", m.state)
	}
	if got := m.input.Value(); got != "hello again, edited" {
		t.Errorf("input = %q, want the edited draft untouched", got)
	}
	if m.hb.sendPending {
		t.Error("the pending send survived the landing that answered it")
	}
	if n := countNotes(m, "cannot send"); n != 0 {
		t.Errorf("an edited draft earned a refusal note (%d)", n)
	}
}

// A check that finds the server still down refuses the send with the usual offline note, keeps the
// message in the box, and leaves nothing pending.
func TestSubmitOfflineFailedCheckRefuses(t *testing.T) {
	t.Parallel()

	m := offlineAtIdle(t, &fakeHeartbeat{script: []heartbeat.Beat{downBeat("timeout")}})
	m, cmd := enterOffline(t, m, "hello again")

	m, _ = stepCmd(t, m, firstBeat(t, cmd))

	if m.state != stateIdle || m.input.Value() != "hello again" {
		t.Errorf("state=%v input=%q, want idle with the message kept", m.state, m.input.Value())
	}
	if n := countNotes(m, m.upstreamBlockNote()); n != 1 {
		t.Errorf("refusal notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
	if m.hb.sendPending {
		t.Error("a refused send is still pending")
	}
}

// ⏎ again while the check is out adds no note and asks for no second beat.
func TestSubmitOfflineRepeatEnterAddsNothing(t *testing.T) {
	t.Parallel()

	fake := &fakeHeartbeat{}
	m := offlineAtIdle(t, fake)
	m, _ = enterOffline(t, m, "hello again")
	gen, entries := m.hb.gen, len(m.transcript.entries)

	m = step(t, m, keyEnter())

	if len(m.transcript.entries) != entries {
		t.Errorf("a repeat ⏎ added %d transcript entries, want none", len(m.transcript.entries)-entries)
	}
	if m.hb.gen != gen || m.hb.wanted {
		t.Errorf("a repeat ⏎ moved the chain (gen %d -> %d, wanted %v); want no second check", gen, m.hb.gen, m.hb.wanted)
	}
	if m.state != stateIdle || m.input.Value() != "hello again" {
		t.Errorf("state=%v input=%q, want idle with the message kept", m.state, m.input.Value())
	}
}

// With a beat already in flight at ⏎, that beat answers the check. When it fails it may have left
// before the server came back, so it owes one follow-up and refuses nothing; the follow-up landing
// online sends the message.
func TestSubmitOfflineSendsAfterFollowUpBeat(t *testing.T) {
	t.Parallel()

	m := offlineAtIdle(t, &fakeHeartbeat{})
	m, _ = stepCmd(t, m, heartbeatTickMsg{gen: m.hb.gen}) // the chain's own beat goes out
	if !m.hb.inFlight {
		t.Fatal("precondition: the tick put no beat in flight")
	}
	inFlightGen := m.hb.gen
	m, _ = enterOffline(t, m, "hello again")
	if !m.hb.wanted || m.hb.gen != inFlightGen {
		t.Fatalf("wanted=%v gen %d -> %d; want the ⏎'s check folded into the beat in flight, not stacked on it",
			m.hb.wanted, inFlightGen, m.hb.gen)
	}

	m, cmd := stepCmd(t, m, beatMsg{gen: m.hb.gen, beat: downBeat("timeout")})
	if n := countNotes(m, "cannot send"); n != 0 {
		t.Fatalf("the in-flight beat's failure refused the send before its follow-up (%d notes)", n)
	}
	if !m.hb.sendPending {
		t.Fatal("the pending send was dropped before the follow-up landed")
	}

	m, _ = stepCmd(t, m, firstBeat(t, cmd))

	if m.state != stateRunning {
		t.Errorf("state = %v after the follow-up found the server back, want running", m.state)
	}
	if n := countNotes(m, "cannot send"); n != 0 {
		t.Errorf("a send the follow-up delivered was also refused (%d notes)", n)
	}
}

// The send on recovery goes only where a ⏎ would reach a send: from a run view, a watch or under a
// modal pane the pending send is dropped and the box left untouched.
func TestSubmitOfflineNotSentFromRunViewOrWatch(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		enter func(m *Model)
	}{
		{"run view", func(m *Model) { m.viewStack = []runView{{}} }},
		{"watch", func(m *Model) { m.watch.isActive = true }},
		{"modal pane", func(m *Model) { m.sessionBrowser.open = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := offlineAtIdle(t, &fakeHeartbeat{})
			m, cmd := enterOffline(t, m, "hello again")
			check := firstBeat(t, cmd)
			tc.enter(&m)

			// Folded directly: the assertion is about the fold's decision, not a frame of the
			// surface the setup stood up.
			next, _ := m.foldBeatMsg(check)
			after := next.(Model)

			if after.state != stateIdle {
				t.Errorf("state = %v, want idle — no send from here", after.state)
			}
			if got := after.input.Value(); got != "hello again" {
				t.Errorf("input = %q, want the box untouched", got)
			}
			if after.hb.sendPending {
				t.Error("the pending send was not dropped")
			}
		})
	}
}

// A ⏎ on an empty box with held rows pends once — the empty draft is a real draft — and the
// recovery sends the held rows.
func TestSubmitOfflineHeldRowsOnlyPendsOnce(t *testing.T) {
	t.Parallel()

	m := offlineAtIdle(t, &fakeHeartbeat{})
	m.pendingInterjections = []queuedInterjection{{raw: "held", input: domain.UserInput{Text: "held"}}}
	m, cmd := enterOffline(t, m, "")
	entries := len(m.transcript.entries)

	m = step(t, m, keyEnter())
	if len(m.transcript.entries) != entries {
		t.Errorf("a repeat ⏎ on the empty box added %d entries, want none", len(m.transcript.entries)-entries)
	}

	m, _ = stepCmd(t, m, firstBeat(t, cmd))

	if m.state != stateRunning {
		t.Errorf("state = %v, want running — the held rows sent on recovery", m.state)
	}
	if len(m.pendingInterjections) != 0 {
		t.Errorf("%d rows still held after the send", len(m.pendingInterjections))
	}
}

// A server move drops a pending send: the check was about the server left, and the first beat of
// the one joined sends nothing.
func TestSubmitOfflineServerMoveDropsPending(t *testing.T) {
	t.Parallel()

	moved := ServerSwitchResult{Endpoint: "http://localhost:8081", HostAlias: "beta"}
	for _, tc := range []struct {
		name string
		move func(m Model) Model
	}{
		{"switch", func(m Model) Model {
			next, _ := m.foldServerSwitch("alpha", moved, choiceRecord{})
			return next.(Model)
		}},
		{"bind", func(m Model) Model {
			next, _ := m.foldServerBind(moved, choiceRecord{})
			return next
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := offlineAtIdle(t, &fakeHeartbeat{})
			m, _ = enterOffline(t, m, "hello again")

			m = tc.move(m)
			if m.hb.sendPending {
				t.Fatal("the server move kept the pending send")
			}
			m = foldBeatMsg(t, m, upBeat("test-model", 32768))

			if m.state != stateIdle {
				t.Errorf("state = %v, want idle — the new server's beat sent a message pended on the old one", m.state)
			}
			if got := m.input.Value(); got != "hello again" {
				t.Errorf("input = %q, want the message kept", got)
			}
		})
	}
}

// /continue, /compact and /model refused offline also check the server at once — one beat, nothing
// pended — and are not re-run when the server answers.
func TestContinueOfflineRequestsBeat(t *testing.T) {
	t.Parallel()

	for _, line := range []string{"/continue", "/compact", "/model"} {
		t.Run(line, func(t *testing.T) {
			t.Parallel()
			eng := &fakeEngine{}
			opts := testOpts
			serverSeams(&opts).beat = (&fakeHeartbeat{}).beat
			m := takeOffline(t, newTestModelEng(t, eng, opts))
			gen := m.hb.gen

			m, cmd := typeCommand(t, m, line)
			if n := countNotes(m, m.upstreamBlockNote()); n != 1 {
				t.Fatalf("refusal notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
			}
			if m.hb.sendPending {
				t.Error("a refused verb pended a send")
			}
			check := firstBeat(t, cmd)
			if m.hb.gen != gen+1 || check.gen != m.hb.gen || !m.hb.inFlight {
				t.Fatalf("check on gen %d (model %d -> %d, inFlight %v); want one beat of a fresh chain",
					check.gen, gen, m.hb.gen, m.hb.inFlight)
			}

			m, _ = stepCmd(t, m, check)

			if m.state != stateIdle || m.picker.open {
				t.Errorf("state=%v picker open=%v after recovery; want the verb not re-run", m.state, m.picker.open)
			}
		})
	}
}

// While still connecting, the first beat is already out: a refused verb only marks its request
// wanted and stacks no second beat.
func TestContinueOfflineWhileConnectingStacksNoBeat(t *testing.T) {
	t.Parallel()

	for _, line := range []string{"/continue", "/compact", "/model"} {
		t.Run(line, func(t *testing.T) {
			t.Parallel()
			m := wireHeartbeat(t, unbound(testOpts), &fakeHeartbeat{})
			if !m.hb.inFlight || m.hb.offline {
				t.Fatalf("precondition: inFlight=%v offline=%v, want Init's beat out and not offline", m.hb.inFlight, m.hb.offline)
			}
			gen := m.hb.gen

			m, _ = typeCommand(t, m, line)

			// A second beat would arm a fresh chain; a request folded into the one out only marks it
			// wanted.
			if m.hb.gen != gen || !m.hb.inFlight || !m.hb.wanted {
				t.Errorf("gen %d -> %d, inFlight %v, wanted %v; want Init's chain untouched and the request marked wanted",
					gen, m.hb.gen, m.hb.inFlight, m.hb.wanted)
			}
			if m.state != stateIdle {
				t.Errorf("state = %v, want idle — the verb was refused", m.state)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// Display
// ----------------------------------------------------------------------------

// The footer says both upstream states in words: "offline" beside the model, and "connecting…" in
// place of the model while no model is bound yet. The stand-in word replaces the MODEL SEGMENT
// ALONE — the host is where the session is still trying to reach, and the workspace is a local
// fact no upstream state can touch, so both stay put behind the word.
func TestFooterShowsOfflineAndConnecting(t *testing.T) {
	t.Parallel()

	base := testOpts
	base.Workspace = "/ws/proj"

	offline := wireHeartbeat(t, base, &fakeHeartbeat{})
	offline = foldBeatMsg(t, offline, downBeat("connection refused"))
	if got := plain(offline.View()); !strings.Contains(got, offlineLabel) {
		t.Errorf("the view does not say %q while offline:\n%s", offlineLabel, got)
	}
	if got := ansiPattern.ReplaceAllString(offline.footerContent(80), ""); !strings.Contains(got, "test-model") {
		t.Errorf("footer = %q, want the bound model still named beside the offline marker", got)
	}

	opts := base
	opts.Model = ""
	connecting := wireHeartbeat(t, opts, &fakeHeartbeat{})
	footer := ansiPattern.ReplaceAllString(connecting.footerContent(80), "")
	if !strings.Contains(footer, connectingLabel) {
		t.Errorf("footer = %q, want %q while no model is bound", footer, connectingLabel)
	}
	for _, want := range []string{"test-host", filepath.FromSlash("/ws/proj")} {
		if !strings.Contains(footer, want) {
			t.Errorf("footer = %q, want %q kept — %q replaces the model segment alone", footer, want, connectingLabel)
		}
	}
	if strings.Contains(footer, format.Tokens(opts.ContextWindow)) {
		t.Errorf("footer = %q, want the window nowhere in it — the gauge states it now", footer)
	}
	if got := plain(connecting.View()); !strings.Contains(got, connectingLabel) {
		t.Errorf("the view does not say %q before the first bind:\n%s", connectingLabel, got)
	}
}

// The gauge's percentage is clamped exactly like its bar: a conversation carried across a switch
// to a smaller window overfills the new limit, and a full bar labelled "137%" is a rendering bug.
func TestGaugePercentClamped(t *testing.T) {
	t.Parallel()

	got := ansiPattern.ReplaceAllString(contextUsage{Used: 45000, Limit: 32768}.view(newTheme(scheme.Default())), "")
	if !strings.Contains(got, "100%") {
		t.Errorf("gauge = %q, want the percentage clamped to 100%%", got)
	}
	if strings.Contains(got, "137%") {
		t.Errorf("gauge = %q, want no over-100%% reading beside an already-clamped bar", got)
	}
	// The unclamped Used stands beside the window it overfills, so the overrun reads as the plain
	// contradiction it is — "44k/32k 100%" — rather than as an impossible percentage.
	if want := format.Tokens(45000) + "/" + format.Tokens(32768) + " 100%"; !strings.Contains(got, want) {
		t.Errorf("gauge = %q, want the unclamped count beside its window: %q", got, want)
	}
}

// No model bound renders as nothing at all — filepath.Base("") is ".", and with the model bound
// late by the first beat there is now a real window at every cold start in which a lone "." would
// be shown as the model.
func TestDisplayModelEmpty(t *testing.T) {
	t.Parallel()

	if got := displayModel(""); got != "" {
		t.Errorf("displayModel(%q) = %q, want the empty string", "", got)
	}
}

// What discovery saw of the bound model's thinking-effort dial rides every landed beat into host
// state (ADR 0060), whole: the dialect, the vocabulary the model named and its own default, not just
// the half that crosses into the engine. The menu, the footer, the picker and the clear-on-switch
// all read it back through the one accessor, so a beat that reports no tell must leave the zero
// value there rather than a stale claim that a dial exists.
func TestBeatFoldsEffortSupportIntoState(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		effort domain.EffortSupport
	}{
		{
			name: "a reported vocabulary and default are carried whole",
			effort: domain.EffortSupport{
				Supported: true,
				Dialect:   domain.EffortDialectReasoning,
				Efforts:   []string{"low", "medium", "high"},
				Default:   "medium",
			},
		},
		{
			name:   "a dialled server that names no vocabulary",
			effort: domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectKwargs},
		},
		{
			name: "no tell at all is the zero value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m := wireHeartbeat(t, unbound(testOpts), &fakeHeartbeat{})
			beat := upBeat("served-model", 16384)
			beat.EffortSupport = tt.effort
			m = foldBeatMsg(t, m, beat)

			if !reflect.DeepEqual(m.hb.effort, tt.effort) {
				t.Errorf("hb.effort = %+v, want %+v", m.hb.effort, tt.effort)
			}
			if got := m.effortSupport(); !reflect.DeepEqual(got, tt.effort) {
				t.Errorf("effortSupport() = %+v, want %+v — the accessor reads the folded fact", got, tt.effort)
			}
		})
	}
}

// ----------------------------------------------------------------------------
// Rebind orchestration
// ----------------------------------------------------------------------------

// The effort wire dialect the beat reports for the SERVER rides the observation into the seam
// (ADR 0060): it is the one effort fact that crosses into the engine, and it is carried whole rather
// than re-derived, so the binding the composition root commits expresses effort in the shape the
// server it is on actually reads. A `/model` pick, which has no beat of its own, re-states the
// dialect the heartbeat last observed instead of clearing it.
func TestBeatCarriesTheEffortDialectIntoTheRebind(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, unbound(testOpts), &fakeHeartbeat{}, rb)

	dialled := upBeat("served-model", 16384)
	dialled.EffortSupport = domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectReasoning}
	m = foldBeatMsg(t, m, dialled)

	want := []rebindCall{{model: "served-model", window: 16384, dialect: domain.EffortDialectReasoning}}
	if !reflect.DeepEqual(rb.calls, want) {
		t.Fatalf("rebind calls = %+v, want %+v — the dialect the beat observed is what the binary binds", rb.calls, want)
	}

	// The pick: same server, no beat, so the observed dialect is re-stated rather than zeroed.
	picked, _ := m.bindPickedModel(heartbeat.ModelSummary{ID: "other-model", ContextWindow: 16384})
	if _, ok := picked.(Model); !ok {
		t.Fatalf("bindPickedModel returned %T, want a Model", picked)
	}
	if len(rb.calls) != 2 || rb.calls[1].dialect != domain.EffortDialectReasoning {
		t.Errorf("rebind calls = %+v, want the pick re-stating the observed dialect", rb.calls)
	}
}

// A model switch keeps the session effort override (ADR 0050 decision 5) — except into a model that
// RULES IT OUT: a server that reports its own level set and does not list the override has told us
// the next turn would fail on it, so the switch drops it and says so once (ADR 0060 D8). A model
// that reports no set at all says nothing of the kind and keeps it, the enriched turn error being
// that case's backstop.
//
// The note's tail names where the dial ACTUALLY lands once the override goes — the profile's own
// level, else the level the server reported as this model's default, else "auto" — resolved through
// the same footerEffortLabel the footer paints a row below, so the two cannot disagree.
func TestSwitchClearsAnExcludedEffortOverride(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		support      domain.EffortSupport
		profile      domain.ThinkingEffort // the bound profile's own `thinking.effort:`, "" when it states none
		wantOverride domain.ThinkingEffort
		wantNote     string
	}{
		{
			name: "a reported set without the override clears it",
			support: domain.EffortSupport{
				Supported: true, Dialect: domain.EffortDialectReasoning, Efforts: []string{"low", "medium"},
			},
			wantNote: `effort override "high" is not offered by new-model — cleared; back to auto`,
		},
		{
			name: "a profile level under the cleared override is what the note names",
			support: domain.EffortSupport{
				Supported: true, Dialect: domain.EffortDialectReasoning, Efforts: []string{"low", "medium"},
			},
			profile:  domain.EffortMedium,
			wantNote: `effort override "high" is not offered by new-model — cleared; back to medium`,
		},
		{
			name: "with no profile level the server's own default is the fallback",
			support: domain.EffortSupport{
				Supported: true, Dialect: domain.EffortDialectReasoning,
				Efforts: []string{"low", "medium"}, Default: "low",
			},
			wantNote: `effort override "high" is not offered by new-model — cleared; back to low`,
		},
		{
			name:         "a model that reports no set keeps it",
			support:      domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectKwargs},
			wantOverride: domain.EffortHigh,
		},
		{
			name: "a reported set containing the override keeps it silently",
			support: domain.EffortSupport{
				Supported: true, Dialect: domain.EffortDialectReasoning, Efforts: []string{"low", "high"},
			},
			wantOverride: domain.EffortHigh,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m := wireRebind(t, testOpts, &fakeHeartbeat{}, &fakeRebind{})
			m.eng.(*fakeEngine).effortProfile = tt.profile
			m = foldBeatMsg(t, m, upBeat("test-model", 32768)) // the first beat observes what is bound
			m.eng.SetEffortOverride(domain.EffortHigh)

			switched := upBeat("new-model", 32768)
			switched.EffortSupport = tt.support
			m = foldBeatMsg(t, m, switched)

			if override, _ := m.eng.ThinkingEffort(); override != tt.wantOverride {
				t.Errorf("override after the switch = %q, want %q", override, tt.wantOverride)
			}
			notes := countNotes(m, "effort override")
			if tt.wantNote == "" {
				if notes != 0 {
					t.Errorf("clear notes = %d, want none — a kept override is silent; notes = %q", notes, noteTexts(m))
				}
				return
			}
			if notes != 1 || countNotes(m, tt.wantNote) != 1 {
				t.Errorf("notes = %q, want exactly one reading %q", noteTexts(m), tt.wantNote)
			}
		})
	}
}

// A model whose reasoning cannot be turned off says so at the bind. The fact is host-side (ADR 0060
// D9) and the human's only handle on it is knowing that the engine's capped internal calls — the
// compaction fold and the title call — spend part of that cap on a pass the model cannot decline.
// It is guarded on Supported as well as Mandatory: EffortSupport documents every field below
// Supported as meaningless when it is false, so a beat that sets Mandatory with no dial behind it
// is reporting nothing and must stay silent.
//
// The wanted text is built from the emitting function rather than pinned as a fixture string: the
// wording is the note's, and a test that restated it would only assert its own copy.
func TestSwitchNotesAModelThatCannotDisableReasoning(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		support  domain.EffortSupport
		wantNote bool
	}{
		{
			name: "a model that reports a mandatory dial is announced",
			support: domain.EffortSupport{
				Supported: true, Dialect: domain.EffortDialectReasoning, Mandatory: true,
			},
			wantNote: true,
		},
		{
			name: "a dial that can be turned off is silent",
			support: domain.EffortSupport{
				Supported: true, Dialect: domain.EffortDialectReasoning,
			},
		},
		{
			name:    "Mandatory under an unsupported dial is meaningless and silent",
			support: domain.EffortSupport{Mandatory: true},
		},
		{
			name: "a beat that reports nothing is silent",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m := wireRebind(t, testOpts, &fakeHeartbeat{}, &fakeRebind{})
			m = foldBeatMsg(t, m, upBeat("test-model", 32768)) // the first beat observes what is bound

			switched := upBeat("new-model", 32768)
			switched.EffortSupport = tt.support
			m = foldBeatMsg(t, m, switched)

			want := mandatoryEffortNote("new-model")
			got := countNotes(m, want)
			if tt.wantNote && got != 1 {
				t.Errorf("notes = %q, want exactly one reading %q", noteTexts(m), want)
			}
			if !tt.wantNote && got != 0 {
				t.Errorf("notes = %q, want none naming a mandatory dial", noteTexts(m))
			}
		})
	}
}

// A switch can be both things at once: the new model rules the session override out AND cannot turn
// its reasoning off. Both notes are printed, and in a stable order — the clear first, then the
// consequence of what remains — so the scrollback reads the same way every time.
func TestSwitchEmitsBothEffortNotesInAStableOrder(t *testing.T) {
	t.Parallel()

	m := wireRebind(t, testOpts, &fakeHeartbeat{}, &fakeRebind{})
	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	m.eng.SetEffortOverride(domain.EffortHigh)

	switched := upBeat("new-model", 32768)
	switched.EffortSupport = domain.EffortSupport{
		Supported: true, Dialect: domain.EffortDialectReasoning,
		Efforts: []string{"low", "medium"}, Mandatory: true,
	}
	m = foldBeatMsg(t, m, switched)

	notes := noteTexts(m)
	cleared, mandatory := -1, -1
	for i, note := range notes {
		switch {
		case strings.Contains(note, "effort override"):
			cleared = i
		case note == mandatoryEffortNote("new-model"):
			mandatory = i
		}
	}
	if cleared < 0 || mandatory < 0 {
		t.Fatalf("notes = %q, want both the cleared-override note and the mandatory-dial note", notes)
	}
	if cleared > mandatory {
		t.Errorf("notes = %q, want the cleared-override note before the mandatory-dial note", notes)
	}
}

// The cold start binds LATE: the binary launches with no model at all and the first landed beat is
// startup discovery. It runs the ordinary rebind path from empty — the seam is asked for the
// observed model, the display adopts what came back, and both places that name a model (the footer
// and the start-up box seeded before any of this was known) say it.
//
// And it says nothing else: this is FIRST CONTACT — a server that was already up when apogee
// started — so the restated box IS the statement and no "connected:" line is printed under it.
func TestLateSeedBindsThroughRebind(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, unbound(testOpts), &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, upBeat("served-model", 16384))

	if want := []rebindCall{{model: "served-model", window: 16384}}; !reflect.DeepEqual(rb.calls, want) {
		t.Fatalf("rebind calls = %+v, want %+v — the observation is what the binary is asked to bind", rb.calls, want)
	}
	if m.opts.Model != "served-model" || m.opts.ContextWindow != 16384 {
		t.Errorf("bound display = %q/%d, want the rebind's own result adopted", m.opts.Model, m.opts.ContextWindow)
	}
	if n := countNotes(m, "connected:"); n != 0 {
		t.Errorf("connected notes = %d, want none — first contact is quiet; notes = %q", n, noteTexts(m))
	}
	footer := ansiPattern.ReplaceAllString(m.footerContent(80), "")
	if !strings.Contains(footer, "served-model") || strings.Contains(footer, connectingLabel) {
		t.Errorf("footer = %q, want the bound model in place of %q", footer, connectingLabel)
	}
	box := m.transcript.entries[0]
	if box.kind != entryStartup || box.startup.Model != "served-model" || box.startup.Context != "16k" {
		t.Errorf("start-up box = %+v, want it restated in place with the bound model and window", box.startup)
	}
	if m.blockedUpstream() {
		t.Error("the upstream is still blocked after a model was bound")
	}
}

// A connection that had to be WAITED for is news, and says so exactly once: the cold start against
// a stopped server is offline immediately, so the seed that follows is no longer first contact. The
// same line doubles as the recovery statement — "connected: <model>" already implies the server
// answered, so the weaker "server back online" stays suppressed. The window-less variant pins the
// seed's other wording: a binding whose window nobody could name carries no context clause.
func TestDelayedConnectNotesOnce(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		window int
		want   []string
	}{
		{
			name:   "window reported",
			window: 16384,
			want:   []string{offlineNote("connection refused"), "connected: served-model, context 16k"},
		},
		{
			name:   "window unknown",
			window: 0,
			want:   []string{offlineNote("connection refused"), "connected: served-model", unknownWindowNote},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rb := &fakeRebind{}
			m := wireRebind(t, unbound(testOpts), &fakeHeartbeat{}, rb)

			m = foldBeatMsg(t, m, downBeat("connection refused"))
			m = foldBeatMsg(t, m, upBeat("served-model", tc.window))

			if got := noteTexts(m); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("transcript notes =\n%q\nwant\n%q", got, tc.want)
			}
			if n := countNotes(m, onlineNote); n != 0 {
				t.Errorf("recovery notes = %d, want none — the connected line is the single statement", n)
			}
		})
	}
}

// A server that was up at launch but had nothing loaded is the other case first contact must not
// swallow: the first beat lands, observes no model, and binds nothing — and when a model finally
// appears, that IS news. everOnline alone defeats the quiet seed, with no failure needed.
func TestModellessStartSeedsWithNote(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, unbound(testOpts), &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, upBeat("", 0)) // the server answers; nothing is loaded

	if len(rb.calls) != 0 {
		t.Fatalf("rebind calls = %+v, want none — a server serving nothing is not a change", rb.calls)
	}
	if !m.blockedUpstream() {
		t.Error("the submit gate opened with no model bound")
	}

	m = foldBeatMsg(t, m, upBeat("served-model", 16384))

	if n := countNotes(m, "connected: served-model, context 16k"); n != 1 {
		t.Errorf("connected notes = %d, want exactly 1 — a model appearing is news; notes = %q", n, noteTexts(m))
	}
}

// The reported bug: a model switched behind apogee's back left the display — and the bindings —
// frozen at launch. An observed change now rebinds and says so in one line carrying both models and
// both windows.
func TestModelChangeRebindsWithNotice(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)
	m = foldBeatMsg(t, m, upBeat("test-model", 32768)) // the first beat observes what is already bound

	m = foldBeatMsg(t, m, upBeat("new-model", 16384))

	if len(rb.calls) != 2 || rb.calls[1] != (rebindCall{model: "new-model", window: 16384}) {
		t.Fatalf("rebind calls = %+v, want the second one carrying the newly served model", rb.calls)
	}
	if m.opts.Model != "new-model" || m.opts.ContextWindow != 16384 {
		t.Errorf("bound display = %q/%d, want the newly served model", m.opts.Model, m.opts.ContextWindow)
	}
	if n := countNotes(m, "model changed: test-model → new-model, context 32k → 16k"); n != 1 {
		t.Errorf("change notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
	if n := countNotes(m, "connected:"); n != 0 {
		t.Error("a model change was narrated as a first connection")
	}
	if footer := ansiPattern.ReplaceAllString(m.footerContent(80), ""); !strings.Contains(footer, "new-model") {
		t.Errorf("footer = %q, want the newly bound model", footer)
	}
}

// A launch that names its model but not its window learns the window on the first clean beat. The
// restated box already shows it, so a quiet first contact says nothing; the same learning after a
// failed beat is news and keeps its line (startup-window-note-repeat).
func TestFirstContactWindowNote(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		beats []heartbeat.Beat
		want  int
	}{
		{"quiet first contact", []heartbeat.Beat{upBeat("test-model", 1<<20)}, 0},
		{"after a failed beat", []heartbeat.Beat{downBeat("connection refused"), upBeat("test-model", 1<<20)}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			opts := testOpts
			opts.ContextWindow = 0 // the model is named, the window is not
			m := wireRebind(t, opts, &fakeHeartbeat{}, &fakeRebind{})
			for _, beat := range tc.beats {
				m = foldBeatMsg(t, m, beat)
			}
			if m.opts.ContextWindow != 1<<20 {
				t.Fatalf("bound window = %d, want the beat's 1M", m.opts.ContextWindow)
			}
			if n := countNotes(m, "context window changed: unknown → 1M"); n != tc.want {
				t.Errorf("window notes = %d, want %d; notes = %q", n, tc.want, noteTexts(m))
			}
		})
	}
}

// The same model reloaded with a different -c is a real change too: the gauge's denominator and the
// engine's Budget both move, so it rebinds — and the note says only what moved.
func TestWindowOnlyChangeRebinds(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)
	m = foldBeatMsg(t, m, upBeat("test-model", 32768))

	m = foldBeatMsg(t, m, upBeat("test-model", 16384))

	if len(rb.calls) != 2 || rb.calls[1] != (rebindCall{model: "test-model", window: 16384}) {
		t.Fatalf("rebind calls = %+v, want a second call for the resized window", rb.calls)
	}
	if m.opts.ContextWindow != 16384 {
		t.Errorf("bound window = %d, want the resized 16384", m.opts.ContextWindow)
	}
	if n := countNotes(m, "context window changed: 32k → 16k"); n != 1 {
		t.Errorf("window notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
	if n := countNotes(m, "model changed"); n != 0 {
		t.Errorf("a window-only change claimed the model moved; notes = %q", noteTexts(m))
	}
}

// A beat that cannot name a window reports 0, which is the ABSENCE of an observation rather than an
// observation of absence: it must never be mistaken for the window having changed, or a server with
// no /props would rebind on every beat forever.
func TestZeroWindowBeatIsNotAChange(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)
	m = foldBeatMsg(t, m, upBeat("test-model", 32768))

	m = foldBeatMsg(t, m, heartbeat.Beat{State: heartbeat.Up, ActiveModel: "test-model"})

	if len(rb.calls) != 1 {
		t.Errorf("rebind calls = %+v, want the window-less beat to have asked for nothing", rb.calls)
	}
	if m.opts.ContextWindow != 32768 {
		t.Errorf("bound window = %d, want the known 32768 kept", m.opts.ContextWindow)
	}
	if notes := noteTexts(m); len(notes) != 0 {
		t.Errorf("notes = %q, want silence", notes)
	}
}

// A switch observed mid-answer waits: Agent.Rebind is idle-only, so the intent is stashed and
// applied in the exchange-terminal fold — the same boundary the idle save uses. Two switches during
// one Exchange collapse to the latest; binding an intermediate model nobody is serving any more
// would be worse than binding nothing.
func TestRebindDeferredWhileBusy(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)
	m = foldBeatMsg(t, m, upBeat("test-model", 32768)) // the baseline binding, at idle
	startStubWorker(t, &m)

	m = foldBeatMsg(t, m, upBeat("model-a", 32768))
	m = foldBeatMsg(t, m, upBeat("model-b", 16384))

	if len(rb.calls) != 1 {
		t.Fatalf("rebind calls = %+v, want nothing bound while a worker owns the engine", rb.calls)
	}
	if m.opts.Model != "test-model" {
		t.Errorf("bound model = %q, want the mid-Exchange binding untouched", m.opts.Model)
	}
	if want := (rebindIntent{model: "model-b", window: 16384}); m.hb.pendingRebind == nil || !reflect.DeepEqual(*m.hb.pendingRebind, want) {
		t.Fatalf("pendingRebind = %+v, want the LATEST observation stashed (%+v)", m.hb.pendingRebind, want)
	}

	m = step(t, m, exchangeDoneMsg{})

	if len(rb.calls) != 2 || rb.calls[1] != (rebindCall{model: "model-b", window: 16384}) {
		t.Fatalf("rebind calls = %+v, want exactly the latest applied at the boundary", rb.calls)
	}
	if m.opts.Model != "model-b" || m.opts.ContextWindow != 16384 {
		t.Errorf("bound display = %q/%d, want the deferred change applied", m.opts.Model, m.opts.ContextWindow)
	}
	if m.hb.pendingRebind != nil {
		t.Error("the applied intent is still stashed; it would be re-applied at the next boundary")
	}
	if n := countNotes(m, "model changed: test-model → model-b, context 32k → 16k"); n != 1 {
		t.Errorf("change notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
}

// TestRebindDeferredFirstContactStaysEphemeral pins that a first-contact change stashed while a
// worker owns the engine keeps its contact when the boundary applies it: its note is shown once and
// is display-only, re-derived at the next launch like the first contact's notes applied at idle.
func TestRebindDeferredFirstContactStaysEphemeral(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)
	startStubWorker(t, &m)
	m.chrome.close() // the Exchange the worker runs closed the start-up log as it launched

	m = foldBeatMsg(t, m, upBeat("model-b", 16384)) // the session's first beat, while busy
	if m.hb.pendingRebind == nil || m.hb.pendingRebind.contact != contactFirst {
		t.Fatalf("pendingRebind = %+v, want the first contact stashed with its contact", m.hb.pendingRebind)
	}

	m = step(t, m, exchangeDoneMsg{})

	const change = "model changed: test-model → model-b, context 32k → 16k"
	if n := countNotes(m, change); n != 1 {
		t.Fatalf("change notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
	if e, ok := noteEntry(m.transcript, change); !ok || !e.ephemeral {
		t.Errorf("the deferred first contact's change is %+v (found %v), want an ephemeral line", e, ok)
	}
}

// A `context-window:` pin outranks whatever the server reports, and the binary — not the renderer —
// is what knows that. The TUI adopts the BOUND window, and because it measures change against the
// OBSERVATION, the server's own differing window never re-triggers a rebind on every beat. The seed
// is delayed by a failed first beat so that the wording has a note to be read from at all.
func TestPinnedWindowResultSticks(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{answer: func(model string, _ int) (RebindResult, error) {
		return RebindResult{Model: model, ContextWindow: 8192}, nil // the pin wins in the composition root
	}}
	opts := unbound(testOpts)
	opts.ContextWindow = 8192 // the pin the binary already applied at launch
	m := wireRebind(t, opts, &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, downBeat("connection refused")) // the seed is delayed, so it is not quiet
	m = foldBeatMsg(t, m, upBeat("served-model", 32768))
	m = foldBeatMsg(t, m, upBeat("served-model", 32768))
	m = foldBeatMsg(t, m, upBeat("served-model", 32768))

	if len(rb.calls) != 1 {
		t.Fatalf("rebind calls = %+v, want exactly one — identical beats are not changes", rb.calls)
	}
	if m.opts.ContextWindow != 8192 {
		t.Errorf("bound window = %d, want the pinned 8192 the rebind reported", m.opts.ContextWindow)
	}
	if n := countNotes(m, "connected: served-model, context 8k"); n != 1 {
		t.Errorf("connected notes = %d, want exactly 1 naming the PINNED window; notes = %q", n, noteTexts(m))
	}
	if n := countNotes(m, "context window changed"); n != 0 {
		t.Errorf("the pinned window narrated a change it suppressed; notes = %q", noteTexts(m))
	}
}

// A rebind that cannot be resolved leaves every binding where it was and says so — once per target.
// The monitor beats every heartbeat.Interval and retries a failed rebind on each one; repeating one
// refusal at that rate would bury the conversation it annotates.
func TestRebindFailureNotedOnce(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{answer: func(model string, _ int) (RebindResult, error) {
		return RebindResult{}, errors.New("no validated set for " + model)
	}}
	m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, upBeat("model-a", 32768))
	if m.opts.Model != "test-model" || m.opts.ContextWindow != 32768 {
		t.Fatalf("bound display = %q/%d, want it untouched by a failed rebind", m.opts.Model, m.opts.ContextWindow)
	}
	if n := countNotes(m, "model change detected (test-model → model-a) but rebind failed"); n != 1 {
		t.Fatalf("failure notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
	if n := countNotes(m, "still bound to test-model"); n != 1 {
		t.Errorf("the refusal does not say what apogee is still talking to; notes = %q", noteTexts(m))
	}

	// An identical beat retries the failed rebind — and stays quiet, having already spoken.
	m = foldBeatMsg(t, m, upBeat("model-a", 32768))
	if len(rb.calls) != 2 || len(noteTexts(m)) != 1 {
		t.Errorf("an identical beat after a failure: calls %+v, notes %q; want the seam asked again and one note",
			rb.calls, noteTexts(m))
	}

	// The same target seen in a new window is asked again too — still without a second note.
	m = foldBeatMsg(t, m, upBeat("model-a", 16384))
	if len(rb.calls) != 3 {
		t.Errorf("rebind calls = %+v, want the retry a genuinely new observation triggers", rb.calls)
	}
	if n := len(noteTexts(m)); n != 1 {
		t.Errorf("notes = %q, want the refusal still stated exactly once for this target", noteTexts(m))
	}

	// A different target is a different fact, and is worth saying.
	m = foldBeatMsg(t, m, upBeat("model-b", 16384))
	if n := countNotes(m, "→ model-b) but rebind failed"); n != 1 {
		t.Errorf("a new target's refusal was swallowed; notes = %q", noteTexts(m))
	}
}

// A refusal can be transient — a model still loading, a prompt file mid-edit — so a failed rebind is
// retried on the next beat even when that beat is identical to the one that failed. The retry that
// lands binds the new model, says what moved once, and leaves the marker clear, so the beat after it
// is an ordinary nothing-new beat again.
func TestRebindRetriesAfterFailure(t *testing.T) {
	t.Parallel()

	failing := true
	rb := &fakeRebind{answer: func(model string, window int) (RebindResult, error) {
		if failing {
			return RebindResult{}, errors.New("no validated set for " + model)
		}
		return RebindResult{Model: model, ContextWindow: window}, nil
	}}
	m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, upBeat("model-a", 16384))
	if m.opts.Model != "test-model" {
		t.Fatalf("bound model = %q, want the failed rebind to leave test-model bound", m.opts.Model)
	}

	failing = false
	m = foldBeatMsg(t, m, upBeat("model-a", 16384))

	if len(rb.calls) != 2 || rb.calls[1] != (rebindCall{model: "model-a", window: 16384}) {
		t.Fatalf("rebind calls = %+v, want the identical beat to retry model-a/16384", rb.calls)
	}
	if m.opts.Model != "model-a" || m.opts.ContextWindow != 16384 {
		t.Errorf("bound display = %q/%d, want the retry to bind model-a/16384", m.opts.Model, m.opts.ContextWindow)
	}
	if n := countNotes(m, "model changed: test-model → model-a, context 32k → 16k"); n != 1 {
		t.Errorf("change notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
	if m.hb.lastRebindFailed != "" {
		t.Errorf("lastRebindFailed = %q, want it cleared by the successful retry", m.hb.lastRebindFailed)
	}

	m = foldBeatMsg(t, m, upBeat("model-a", 16384))
	if len(rb.calls) != 2 {
		t.Errorf("rebind calls = %+v, want a bound session's identical beat to ask for nothing", rb.calls)
	}
}

// A retry that fires only because the last rebind failed, on a beat that names no window, asks the
// seam for the last window it KNEW: a windowless beat names nothing, and a successful retry that
// bound 0 would announce an unknown window the server never reported.
func TestRebindRetryOnWindowlessBeatKeepsKnownWindow(t *testing.T) {
	t.Parallel()

	failing := true
	rb := &fakeRebind{answer: func(model string, window int) (RebindResult, error) {
		if failing {
			return RebindResult{}, errors.New("no validated set for " + model)
		}
		return RebindResult{Model: model, ContextWindow: window}, nil
	}}
	m := wireRebind(t, testOpts, &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, upBeat("model-a", 16384))
	failing = false
	m = foldBeatMsg(t, m, heartbeat.Beat{State: heartbeat.Up, ActiveModel: "model-a"})

	if len(rb.calls) != 2 || rb.calls[1] != (rebindCall{model: "model-a", window: 16384}) {
		t.Fatalf("rebind calls = %+v, want the windowless retry to ask for the last known 16384", rb.calls)
	}
	if m.hb.observedWindow != 16384 {
		t.Errorf("observedWindow = %d, want the last known 16384 kept", m.hb.observedWindow)
	}
	if m.opts.ContextWindow != 16384 {
		t.Errorf("bound window = %d, want 16384", m.opts.ContextWindow)
	}
	if n := countNotes(m, unknownWindowNote); n != 0 {
		t.Errorf("the retry announced an unknown window; notes = %q", noteTexts(m))
	}
}

// A cold start whose very first bind is refused recovers on a later beat with no user action: the
// retry binds the model, the start-up box stops saying "connecting", and — because a failed seed is
// not a quiet first contact — the ordinary "connected:" line says so.
func TestRebindFirstContactFailureRecovers(t *testing.T) {
	t.Parallel()

	failing := true
	rb := &fakeRebind{answer: func(model string, window int) (RebindResult, error) {
		if failing {
			return RebindResult{}, errors.New("no validated set for " + model)
		}
		return RebindResult{Model: model, ContextWindow: window}, nil
	}}
	m := wireRebind(t, unbound(testOpts), &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, upBeat("served-model", 32768))
	if m.opts.Model != "" {
		t.Fatalf("bound model = %q, want nothing bound after a refused first bind", m.opts.Model)
	}
	if n := countNotes(m, "could not bind served-model"); n != 1 {
		t.Fatalf("seed refusal notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}

	m = foldBeatMsg(t, m, upBeat("served-model", 32768)) // still refused: asked, but not re-said
	if len(rb.calls) != 2 || countNotes(m, "could not bind served-model") != 1 {
		t.Fatalf("a still-failing retry: calls %+v, notes %q; want 2 calls and one refusal", rb.calls, noteTexts(m))
	}

	failing = false
	m = foldBeatMsg(t, m, upBeat("served-model", 32768))

	if m.opts.Model != "served-model" || m.opts.ContextWindow != 32768 {
		t.Errorf("bound display = %q/%d, want the recovered served-model/32768", m.opts.Model, m.opts.ContextWindow)
	}
	if n := countNotes(m, "connected: served-model, context 32k"); n != 1 {
		t.Errorf("connected notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
}

// With no rebind seam the heartbeat is display-frozen by design (an embedder that wires only the
// monitor): beats still light the offline state, but no binding moves and nothing claims one did.
func TestRebindNilIsDisplayFrozen(t *testing.T) {
	t.Parallel()

	m := wireHeartbeat(t, testOpts, &fakeHeartbeat{}) // no Rebind wired
	before := m.opts

	m = foldBeatMsg(t, m, upBeat("other-model", 16384))

	if m.opts.Model != before.Model || m.opts.ContextWindow != before.ContextWindow {
		t.Errorf("bound display = %q/%d, want the launch values (%q/%d) with no seam to move them",
			m.opts.Model, m.opts.ContextWindow, before.Model, before.ContextWindow)
	}
	if m.hb.pendingRebind != nil {
		t.Error("a change was stashed with nothing to apply it through")
	}
	if notes := noteTexts(m); len(notes) != 0 {
		t.Errorf("notes = %q, want silence — no binding moved", notes)
	}
	if footer := ansiPattern.ReplaceAllString(m.footerContent(80), ""); !strings.Contains(footer, "test-model") {
		t.Errorf("footer = %q, want the launch-time model still shown", footer)
	}
}

// The whole narration, read end to end: a cold start against a stopped server, the server coming up
// with model A, an identical beat, then a switch to B. Four beats, three lines — the transcript is
// the feature's user-visible contract, and its enemy is duplication at one line every beat.
func TestBeatScriptNarratesEachChangeOnce(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, unbound(testOpts), &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, downBeat("connection refused"))
	m = foldBeatMsg(t, m, upBeat("model-a", 32768))
	m = foldBeatMsg(t, m, upBeat("model-a", 32768))
	m = foldBeatMsg(t, m, upBeat("model-b", 16384))

	want := []string{
		"server offline — connection refused",
		"connected: model-a, context 32k",
		"model changed: model-a → model-b, context 32k → 16k",
	}
	if got := noteTexts(m); !reflect.DeepEqual(got, want) {
		t.Errorf("transcript notes =\n%q\nwant\n%q", got, want)
	}
}

// A bound model whose window nobody can name is honest about the consequence: the Budget binds
// against the window, so with none known it is inactive, and each request is bounded by a
// conservative assumption instead.
// The line rides the rebind because that is when the fact is established — at launch it would fire
// on every cold start and be wrong a second later. It survives the quiet first-contact seed: the
// suppression is aimed at connection narration the restated box already carries, and this is
// actionable news the box says nothing about.
func TestUnknownWindowNotedOnBind(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{}
	m := wireRebind(t, unbound(testOpts), &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, heartbeat.Beat{State: heartbeat.Up, ActiveModel: "served-model"})

	if n := countNotes(m, unknownWindowNote); n != 1 {
		t.Errorf("unknown-window notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
	if n := countNotes(m, "connected:"); n != 0 {
		t.Errorf("connected notes = %d, want none — first contact is quiet; notes = %q", n, noteTexts(m))
	}
}

// The notices the composition root produced (a validated set that matched the new model, say) ride
// the same rebind into the transcript, after the line that says what moved. They survive a quiet
// first-contact seed, which suppresses only the connection narration itself: that beat's routine
// notices are gathered into the open start-up session log, and a later beat's print as notes.
func TestRebindNoticesSurfaceAsNotes(t *testing.T) {
	t.Parallel()

	rb := &fakeRebind{answer: func(model string, window int) (RebindResult, error) {
		return RebindResult{Model: model, ContextWindow: window, Notices: []Notice{{Text: "validated set: strict-json", Kind: NoticeModelBinding}}}, nil
	}}
	m := wireRebind(t, unbound(testOpts), &fakeHeartbeat{}, rb)

	m = foldBeatMsg(t, m, upBeat("served-model", 32768))

	if got, want := sessionLogNotes(m), []string{"validated set: strict-json"}; !reflect.DeepEqual(got, want) {
		t.Errorf("session log notes =\n%q\nwant\n%q", got, want)
	}
	if got := noteTexts(m); len(got) != 0 {
		t.Errorf("transcript notes = %q, want none — the first beat's routine notice joined the log", got)
	}

	m = foldBeatMsg(t, m, upBeat("other-model", 32768))

	want := []string{"model changed: served-model → other-model", "validated set: strict-json"}
	if got := noteTexts(m); !reflect.DeepEqual(got, want) {
		t.Errorf("transcript notes =\n%q\nwant\n%q", got, want)
	}
}

// seededStartupNote is the one routine start-up notice the session-log tests below launch with, so
// the log exists before the first beat lands and a note joining it shows as a raised count.
const seededStartupNote = "context: AGENTS.md (3.1 KiB)"

// withSeededStartupNote is opts launching with seededStartupNote as its one routine start-up notice.
func withSeededStartupNote(opts Options) Options {
	opts.StartupNotices = []Notice{{Text: seededStartupNote, Kind: kindContextLoaded}}
	return opts
}

// reasoningBeat is upBeat for a model whose reasoning cannot be turned off, so binding it writes
// mandatoryEffortNote.
func reasoningBeat(model string, window int) heartbeat.Beat {
	beat := upBeat(model, window)
	beat.EffortSupport = domain.EffortSupport{Supported: true, Mandatory: true}
	return beat
}

// assertSeededLogOnly fails unless m's session log still holds the seeded start-up note alone — a
// note that should have kept its own line did not raise the count.
func assertSeededLogOnly(t *testing.T, m Model) {
	t.Helper()
	if got, want := sessionLogNotes(m), []string{seededStartupNote}; !reflect.DeepEqual(got, want) {
		t.Errorf("session log notes = %q, want the seeded note alone %q", got, want)
	}
}

// The session's first-contact beat is part of how it started: while the start-up log is open, the
// routine note that beat writes — a model that always reasons — joins the log and raises its count,
// display-only like the rest of it, rather than taking a line of its own.
func TestSessionLogGathersTheFirstBeatsRoutineNote(t *testing.T) {
	t.Parallel()

	m := wireRebind(t, withSeededStartupNote(unbound(testOpts)), &fakeHeartbeat{}, &fakeRebind{})

	m = foldBeatMsg(t, m, reasoningBeat("served-model", 32768))

	want := []string{seededStartupNote, mandatoryEffortNote("served-model")}
	if got := sessionLogNotes(m); !reflect.DeepEqual(got, want) {
		t.Errorf("session log notes = %q, want %q", got, want)
	}
	if got := noteTexts(m); len(got) != 0 {
		t.Errorf("transcript notes = %q, want none — the first beat's routine note joined the log", got)
	}
	if got := sessionLogHeaders(m); len(got) != 1 || !strings.HasPrefix(got[0], "✦ Session log (2 notes)") {
		t.Errorf("session log headers = %q, want one counting 2 notes", got)
	}
}

// A `/model` pick and the seed that completes a `/server` move are news the human asked for, not a
// record of how the session started: before any prompt, with the log still open, each keeps its own
// line and the log's count stands.
func TestSessionLogLeavesAModelPickAndAServerSeedOnTheirOwnLine(t *testing.T) {
	t.Parallel()

	t.Run("a /model pick", func(t *testing.T) {
		t.Parallel()
		m, _ := seededPicker(t, withSeededStartupNote(testOpts))
		m, _ = typeCommand(t, m, "/model")

		m = step(t, m, keyEnter())

		if !m.chrome.isLogOpen {
			t.Fatal("setup: the pick closed the session log; no Exchange launched")
		}
		assertSeededLogOnly(t, m)
		if n := countNotes(m, "model changed: test-model → other-model"); n != 1 {
			t.Errorf("change notes = %d, want exactly 1 on its own line; notes = %q", n, noteTexts(m))
		}
	})

	t.Run("the post-/server seed", func(t *testing.T) {
		t.Parallel()
		opts := withSeededStartupNote(testOpts)
		seams := serverSeams(&opts)
		seams.list, seams.switchTo = staticServers(twoServers), (&fakeSwitch{}).switchTo
		m, _ := seededPicker(t, opts)
		m, _ = typeCommand(t, m, "/server")
		m = step(t, m, keyDown())
		m = step(t, m, keyEnter())

		m = foldBeatMsg(t, m, upBeat("remote-model", remoteWindow))

		if !m.chrome.isLogOpen {
			t.Fatal("setup: the switch closed the session log; no Exchange launched")
		}
		assertSeededLogOnly(t, m)
		if n := countNotes(m, "connected: remote-model"); n != 1 {
			t.Errorf("connected notes = %d, want exactly 1 on its own line; notes = %q", n, noteTexts(m))
		}
	})
}

// A fallback settle is quiet about the model it already announced (contactSettle), yet it is a move the
// session just made, not how it started: with the log open, the notices its rebind brings keep their
// own line.
func TestSessionLogLeavesAFallbackSettleOnItsOwnLine(t *testing.T) {
	t.Parallel()
	const notice = "model profile: remote-model"
	opts := withSeededStartupNote(testOpts)
	seams := serverSeams(&opts)
	seams.list, seams.switchTo, seams.follow = staticServers(twoServers), (&fakeSwitch{}).switchTo, (&fakeFollow{}).follow
	m, rb := seededPicker(t, opts)
	rb.answer = func(model string, window int) (RebindResult, error) {
		return RebindResult{Model: model, ContextWindow: window, Notices: []Notice{{Text: notice, Kind: NoticeModelBinding}}}, nil
	}

	m = step(t, m, eventMsg{Event: sessionSwitch(0)})

	if len(rb.calls) != 1 {
		t.Fatalf("rebind calls = %+v, want the one settle", rb.calls)
	}
	assertSeededLogOnly(t, m)
	if n := countNotes(m, notice); n != 1 {
		t.Errorf("settle notes = %d, want exactly 1 on its own line; notes = %q", n, noteTexts(m))
	}
}

// TestBeatIsSettledByTheTail drives the two kinds of beat that move the view through Update: one
// that shrinks the offering under an open picker (a pane redrawn at a new height) and one that
// crosses offline (a note). Neither fold lays out; the tail's stale-height check and the frame key
// carry them (doc.go, "an arm mutates; Update's tail lays out and repaints").
func TestBeatIsSettledByTheTail(t *testing.T) {
	t.Parallel()

	m, _ := seededPicker(t, testOpts)
	m = foldBeatMsg(t, m, threeModelBeat())
	m, _ = typeCommand(t, m, "/model")
	openHeight := m.viewport.Height()

	shrunk := foldBeatMsg(t, m, twoModelBeat())
	if !shrunk.picker.open || shrunk.viewport.Height() == openHeight {
		t.Fatalf("precondition: picker open=%v over a transcript of %d rows (%d before the beat)",
			shrunk.picker.open, shrunk.viewport.Height(), openHeight)
	}
	assertSettled(t, shrunk)

	offline := foldBeatMsg(t, m, downBeat("connection refused"))
	offline = foldBeatMsg(t, offline, downBeat("connection refused"))
	if !offline.hb.offline {
		t.Fatal("precondition: two idle failures after first contact did not cross offline")
	}
	assertSettled(t, offline)
}

// ----------------------------------------------------------------------------
// A server still loading its model
// ----------------------------------------------------------------------------

// loadingBeat is one observation of a server that answered with its "still loading the model" reply.
func loadingBeat() heartbeat.Beat { return heartbeat.Beat{State: heartbeat.Loading} }

// takeLoading folds a landed beat and then a loading one, so the returned Model's footer says
// loading exactly as a session whose server began reloading mid-way would.
func takeLoading(t *testing.T, m Model) Model {
	t.Helper()
	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	m = foldBeatMsg(t, m, loadingBeat())
	if !m.hb.loading {
		t.Fatal("a loading beat at idle did not take the footer to loading")
	}
	return m
}

// A loading server has answered, so its beats never count toward the offline debounce — however
// many land, on a cold start or after a landed beat — and the crossing into loading is noted once.
func TestLoadingBeatsNeverCrossOffline(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		everOnline bool
	}{
		{"after a landed beat", true},
		{"before any beat has landed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := wireHeartbeat(t, testOpts, &fakeHeartbeat{})
			if tc.everOnline {
				m = foldBeatMsg(t, m, upBeat("test-model", 32768))
			}

			for range offlineFailureThreshold + 2 {
				m = foldBeatMsg(t, m, loadingBeat())
			}

			if m.hb.offline || !m.hb.loading {
				t.Errorf("offline=%v loading=%v after loading beats, want loading and never offline", m.hb.offline, m.hb.loading)
			}
			if m.hb.failures != 0 {
				t.Errorf("failure counter = %d, want 0 — a loading beat is no failure", m.hb.failures)
			}
			if n := countNotes(m, notice.ServerLoading(testOpts.Endpoint)); n != 1 {
				t.Errorf("loading notes = %d, want exactly 1 at the crossing; notes = %q", n, noteTexts(m))
			}
			if n := countNotes(m, "server offline"); n != 0 {
				t.Errorf("offline notes = %d, want none; notes = %q", n, noteTexts(m))
			}
		})
	}
}

// A loading beat while an Exchange runs is ignored, exactly as a failed one is: nothing moves under
// work that holds the engine.
func TestLoadingBeatDuringExchangeIsIgnored(t *testing.T) {
	t.Parallel()
	m := wireHeartbeat(t, testOpts, &fakeHeartbeat{})
	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	startStubWorker(t, &m)

	busy, cmd := stepCmd(t, m, beatMsg{gen: m.hb.gen, beat: loadingBeat()})

	if cmd == nil {
		t.Error("a loading beat while busy killed the chain; the monitor must keep beating")
	}
	if busy.hb.loading || busy.hb.offline {
		t.Errorf("loading=%v offline=%v, want a busy-time loading beat ignored", busy.hb.loading, busy.hb.offline)
	}
	if n := countNotes(busy, notice.ServerLoading(testOpts.Endpoint)); n != 0 {
		t.Errorf("a busy-time loading beat was noted (%d)", n)
	}
}

// While loading an unstated cadence shortens to heartbeat.OfflineInterval, so the end of the load is
// noticed within seconds, and the beat that finds the server up restores heartbeat.Interval.
func TestBeatIntervalLoadingUsesOfflineCadence(t *testing.T) {
	t.Parallel()
	m := takeLoading(t, wireHeartbeat(t, testOpts, &fakeHeartbeat{}))

	if got := m.beatInterval(); got != heartbeat.OfflineInterval {
		t.Errorf("the loading cadence is %v, want heartbeat.OfflineInterval (%v)", got, heartbeat.OfflineInterval)
	}

	m = foldBeatMsg(t, m, upBeat("test-model", 32768))
	if got := m.beatInterval(); got != heartbeat.Interval {
		t.Errorf("the cadence after the load is %v, want heartbeat.Interval (%v)", got, heartbeat.Interval)
	}
}

// The footer says `loading` in the offline slot, in the warning tone rather than offline's error
// tone; before the first bind it says `loading` instead of "connecting…", since the server has
// answered.
func TestFooterShowsLoading(t *testing.T) {
	t.Parallel()

	bound := takeLoading(t, wireHeartbeat(t, testOpts, &fakeHeartbeat{}))
	footer := bound.footerContent(120)
	if run := bound.th.footerWarning.Render(" " + defaultGlyphs.assistant + " " + loadingLabel); !strings.Contains(footer, run) {
		t.Errorf("footer does not carry %q as its own warning-toned run: %q", loadingLabel, footer)
	}
	flat := ansiPattern.ReplaceAllString(footer, "")
	if strings.Contains(flat, offlineLabel) || !strings.Contains(flat, "test-model") {
		t.Errorf("footer = %q, want the bound model named and no offline word while loading", flat)
	}

	cold := wireHeartbeat(t, unbound(testOpts), &fakeHeartbeat{})
	cold = foldBeatMsg(t, cold, loadingBeat())
	flat = ansiPattern.ReplaceAllString(cold.footerContent(120), "")
	if !strings.Contains(flat, loadingLabel) || strings.Contains(flat, connectingLabel) {
		t.Errorf("footer = %q before the first bind, want %q and not %q", flat, loadingLabel, connectingLabel)
	}
}

// A loading session is not waiting on a first beat to connect — the server answered — so the busy
// line narrates no "connecting…"; /model is refused with the loading refusal, never "still
// connecting", and opens no picker.
func TestModelAndBusyLineWhileLoading(t *testing.T) {
	t.Parallel()

	cold := wireHeartbeat(t, unbound(testOpts), &fakeHeartbeat{})
	cold = foldBeatMsg(t, cold, loadingBeat())
	if phrase, ok := cold.busyWait(); ok {
		t.Errorf("a loading session is waiting on %q, want no busy wait", phrase)
	}

	m := takeLoading(t, wireHeartbeat(t, testOpts, &fakeHeartbeat{}))
	m, _ = typeCommand(t, m, "/model")

	want := "cannot send — server loading its model (" + testOpts.Endpoint + ")"
	if n := countNotes(m, want); n != 1 {
		t.Errorf("/model refusal notes = %d, want exactly 1 %q; notes = %q", n, want, noteTexts(m))
	}
	if n := countNotes(m, "still connecting"); n != 0 {
		t.Errorf("a loading server was called still connecting; notes = %q", noteTexts(m))
	}
	if m.picker.open {
		t.Error("/model opened the picker while the server was loading")
	}
}

// A ⏎ while loading holds the message: the check it starts finds the server still loading and the
// message stays held, then the beat that finds the server up sends it and says it is back online.
func TestSubmitLoadingHoldsUntilUp(t *testing.T) {
	t.Parallel()
	m := takeLoading(t, wireHeartbeat(t, testOpts, &fakeHeartbeat{script: []heartbeat.Beat{loadingBeat()}}))
	m, cmd := enterOffline(t, m, "hello again")

	m, _ = stepCmd(t, m, firstBeat(t, cmd))

	if m.state != stateIdle || m.input.Value() != "hello again" || !m.hb.sendPending {
		t.Fatalf("state=%v input=%q pending=%v after a loading check; want idle, the draft kept, the send held",
			m.state, m.input.Value(), m.hb.sendPending)
	}
	if n := countNotes(m, "cannot send"); n != 0 {
		t.Fatalf("a held send was refused; notes = %q", noteTexts(m))
	}

	m, _ = stepCmd(t, m, beatMsg{gen: m.hb.gen, beat: upBeat("test-model", 32768)})

	if m.state != stateRunning || m.input.Value() != "" {
		t.Errorf("state=%v input=%q after the server came up, want the held message sent", m.state, m.input.Value())
	}
	if n := countNotes(m, onlineNote); n != 1 {
		t.Errorf("back-online notes = %d, want exactly 1; notes = %q", n, noteTexts(m))
	}
}

// A held send whose check finds the server rejecting or throttling is refused with the offline
// refusal composed from that beat's own words, though one failure on a session that has landed a
// beat does not cross the footer offline.
func TestSubmitLoadingRefusedOnRejectedOrThrottled(t *testing.T) {
	t.Parallel()

	for _, beat := range []heartbeat.Beat{
		{State: heartbeat.Rejected, Failure: "HTTP 500"},
		{State: heartbeat.Throttled, Failure: "HTTP 429"},
	} {
		t.Run(beat.State.String(), func(t *testing.T) {
			t.Parallel()
			m := takeLoading(t, wireHeartbeat(t, testOpts, &fakeHeartbeat{script: []heartbeat.Beat{beat}}))
			m, cmd := enterOffline(t, m, "hello again")

			m, _ = stepCmd(t, m, firstBeat(t, cmd))

			want := notice.ServerOffline(testOpts.Endpoint, beat.Failure)
			if n := countNotes(m, want); n != 1 {
				t.Errorf("refusal notes = %d, want exactly 1 %q; notes = %q", n, want, noteTexts(m))
			}
			if m.state != stateIdle || m.input.Value() != "hello again" || m.hb.sendPending {
				t.Errorf("state=%v input=%q pending=%v; want idle, the draft kept, nothing pending",
					m.state, m.input.Value(), m.hb.sendPending)
			}
			if m.hb.offline || m.hb.loading {
				t.Errorf("offline=%v loading=%v after one failure on an online session, want neither",
					m.hb.offline, m.hb.loading)
			}
		})
	}
}

// Entering loading publishes Loading with the beat's words, and leaving it publishes Up: a Firing is
// refused only on a server that gave no reply, and a loading one has replied.
func TestReportUpstreamLoadingPublishesNotOffline(t *testing.T) {
	t.Parallel()
	var reports []upstreamReport
	opts := testOpts
	recordUpstream(&opts, &reports)
	m := takeOffline(t, wireHeartbeat(t, opts, &fakeHeartbeat{}))

	loading := heartbeat.Beat{State: heartbeat.Loading, Failure: "Loading model"}
	m = foldBeatMsg(t, m, loading)
	m = foldBeatMsg(t, m, loading)
	foldBeatMsg(t, m, upBeat("test-model", 32768))

	want := []upstreamReport{
		{state: heartbeat.Up},
		{state: heartbeat.Absent, failure: "timeout"},
		{state: heartbeat.Loading, failure: "Loading model"},
		{state: heartbeat.Up},
	}
	if !reflect.DeepEqual(reports, want) {
		t.Errorf("reports = %+v, want the first contact, absent, then Loading at loading and Up at up %+v",
			reports, want)
	}
}

// A background workflow's wake asks what a human send asks: while the footer says loading it waits,
// silently, and goes at the beat that finds the server up.
func TestWakeWaitsWhileLoading(t *testing.T) {
	t.Parallel()
	m, _ := wireLauncher(t, newLauncher())
	eng := m.eng.(*fakeEngine)
	eng.wakeFn = func(context.Context) (bool, error) { return true, nil }
	m = foldBeatMsg(t, m, loadingBeat())
	if !m.hb.loading {
		t.Fatal("precondition: the session did not cross to loading")
	}

	m = finishBackground(t, m)

	if eng.wakes() != 0 || !m.wakePending {
		t.Fatalf("Wake calls %d, pending %v; want the wake held while loading", eng.wakes(), m.wakePending)
	}

	m = foldBeatMsg(t, m, twoModelBeat())

	if eng.wakes() != 1 || m.wakePending {
		t.Errorf("Wake calls %d, pending %v; want one wake once the server came up", eng.wakes(), m.wakePending)
	}
}
