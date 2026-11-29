package reactions

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/reactions/scope"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/testtime"
)

// awaitDeadline is how long a test waits for a goroutine it expects to make progress. It is
// generous on purpose: the assertions are about whether something happens at all, never about
// how fast, so a loaded CI machine must not be able to fail them.
var awaitDeadline = testtime.Budget(5 * time.Second)

// ----------------------------------------------------------------------------
// Doubles
// ----------------------------------------------------------------------------

// fakeExecutor records every firing it is handed and can be made to block, to fail, or to wait
// on its context — the three behaviours the Runner's queueing, reporting and shutdown are about.
type fakeExecutor struct {
	mu   sync.Mutex
	runs []domain.SeamPayload

	// started announces each Run as it begins, before any blocking, so a test can prove a worker
	// dequeued a firing without waiting for the firing to finish.
	started chan domain.SeamPayload

	// gate, when non-nil, holds every Run until it is closed (or the run's context is done).
	gate chan struct{}

	// errs is indexed by the order the runs arrive in, so a test can script a sequence of
	// outcomes across one Reaction's firings; a run past the end of the slice succeeds.
	errs []error

	// cancelled is closed by the first Run whose context is cancelled under it.
	cancelled     chan struct{}
	cancelledOnce sync.Once
}

func newFakeExecutor() *fakeExecutor {
	return &fakeExecutor{started: make(chan domain.SeamPayload, 512), cancelled: make(chan struct{})}
}

func (f *fakeExecutor) Run(ctx context.Context, _ domain.Reaction, p domain.SeamPayload) error {
	f.mu.Lock()
	f.runs = append(f.runs, p)
	index := len(f.runs) - 1
	gate, errs := f.gate, f.errs
	f.mu.Unlock()

	select {
	case f.started <- p:
	default:
	}

	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			f.cancelledOnce.Do(func() { close(f.cancelled) })
			return ctx.Err()
		}
	}
	if index < len(errs) {
		return errs[index]
	}
	return nil
}

// recorded returns a copy of every firing the executor has run so far.
func (f *fakeExecutor) recorded() []domain.SeamPayload {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.SeamPayload(nil), f.runs...)
}

// recordingSink is the decorated sink: it is only ever emitted to from the test's own goroutine,
// which is the guarantee the engine itself gives a sink (domain.EventSink).
type recordingSink struct{ events []domain.Event }

func (s *recordingSink) Emit(e domain.Event) { s.events = append(s.events, e) }

// reportLog collects the Driver-facing failure and drop lines. The Runner serializes its calls,
// but the test reads them from its own goroutine, so the log locks anyway.
type reportLog struct {
	mu    sync.Mutex
	lines []string
}

func (l *reportLog) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
}

func (l *reportLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// ----------------------------------------------------------------------------
// Helpers
// ----------------------------------------------------------------------------

// commandHook is a valid entry whose action never matters — the fake Executor is what runs.
func commandHook(name string, events ...Event) domain.Reaction {
	return domain.Reaction{
		ID:      name,
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      events,
		Handler: domain.ArgvHandler{Argv: []string{"true"}},
		Timeout: time.Minute,
	}
}

// turnEvent is a Depth-0 Turn boundary carrying an index a test can recognise the firing by.
func turnEvent(turn int) domain.TurnEvent {
	return domain.TurnEvent{
		EventBase: domain.EventBase{Turn: turn},
		Status:    domain.StatusTurnComplete,
	}
}

// awaitStart waits for one Run to begin, failing the test rather than hanging forever.
func awaitStart(t *testing.T, f *fakeExecutor) domain.SeamPayload {
	t.Helper()
	select {
	case p := <-f.started:
		return p
	case <-time.After(awaitDeadline):
		t.Fatal("no reaction run started within the deadline")
		return domain.SeamPayload{}
	}
}

// closeRunner drains the Runner with a grace long enough that a passing test never hits it.
func closeRunner(t *testing.T, r *Runner) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), awaitDeadline)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// ----------------------------------------------------------------------------
// Tests
// ----------------------------------------------------------------------------

// TestRunnerForwardsEveryEventToInner — the decoration is invisible: whatever the Reaction list is,
// the sink below the Runner sees the whole stream, matched events and unmatched ones alike.
func TestRunnerForwardsEveryEventToInner(t *testing.T) {
	t.Parallel()

	inner := &recordingSink{}
	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{commandHook("notify", TurnFinished)}, Options{
		Inner: inner, Workspace: t.TempDir(), Exec: exec,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer closeRunner(t, runner)

	events := []domain.Event{
		turnEvent(1),
		domain.MessageEvent{Text: "unmatched"},
		domain.TurnEvent{EventBase: domain.EventBase{Depth: 1, Turn: 2}, Status: domain.StatusTurnComplete},
		turnEvent(3),
	}
	for _, e := range events {
		runner.Emit(e)
	}

	if len(inner.events) != len(events) {
		t.Fatalf("inner received %d events, want %d", len(inner.events), len(events))
	}
	for i := range events {
		if inner.events[i] != events[i] {
			t.Errorf("inner event %d = %#v, want %#v", i, inner.events[i], events[i])
		}
	}
}

// TestRunnerKeepsOneHooksFiringsInOrder — a Reaction sees its firings in the order the engine
// produced them, which is what a script appending to a log file depends on.
func TestRunnerKeepsOneHooksFiringsInOrder(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{commandHook("notify", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	const firings = 20
	for turn := 1; turn <= firings; turn++ {
		runner.Emit(turnEvent(turn))
	}
	closeRunner(t, runner)

	runs := exec.recorded()
	if len(runs) != firings {
		t.Fatalf("ran %d firings, want %d", len(runs), firings)
	}
	for i, run := range runs {
		if run.Turn != i+1 {
			t.Fatalf("firing %d carried turn %d, want %d — order was not preserved", i, run.Turn, i+1)
		}
		if run.Event != TurnFinished || run.Reaction != "notify" {
			t.Errorf("firing %d = %q/%q, want turn-finished/notify", i, run.Event, run.Reaction)
		}
	}
}

// TestRunnerStampsTheIdentityFields — the payload a Reaction receives carries the facts only the
// Runner knows: which entry fired, when, in which workspace, and for which Schedule.
func TestRunnerStampsTheIdentityFields(t *testing.T) {
	t.Parallel()

	workspace := t.TempDir()
	resolved, err := scope.Resolve(workspace)
	if err != nil {
		t.Fatalf("scope.Resolve: %v", err)
	}
	schedule := ScheduleRef{ID: "sched-1", Name: "docs sweep"}
	fixed := time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC)

	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{commandHook("notify", TurnFinished)}, Options{
		Workspace: workspace, Schedule: &schedule, Exec: exec,
		Now: func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// A caller that reuses its ScheduleRef must not be able to rewrite a payload after the fact.
	schedule.Name = "rewritten"

	runner.Emit(turnEvent(7))
	closeRunner(t, runner)

	runs := exec.recorded()
	if len(runs) != 1 {
		t.Fatalf("ran %d firings, want 1", len(runs))
	}
	got := runs[0]
	if got.Reaction != "notify" || got.Workspace != resolved || got.Time != fixed.Format(time.RFC3339Nano) {
		t.Errorf("payload identity = %q/%q/%q, want notify/%q/%q",
			got.Reaction, got.Workspace, got.Time, resolved, fixed.Format(time.RFC3339Nano))
	}
	if got.Schedule == nil || got.Schedule.ID != "sched-1" || got.Schedule.Name != "docs sweep" {
		t.Errorf("payload schedule = %#v, want the value New copied", got.Schedule)
	}
}

// TestRunnerRunsHooksConcurrently — two Reactions fired by one event run at the same time, so a
// Reaction with a slow script cannot hold up another Reaction's fast one. Both block; neither can
// proceed until the gate opens, so a serial implementation never reaches the second start.
func TestRunnerRunsHooksConcurrently(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	exec.gate = make(chan struct{})
	runner, err := New([]domain.Reaction{
		commandHook("slow", TurnFinished),
		commandHook("fast", TurnFinished),
	}, Options{Workspace: t.TempDir(), Exec: exec})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runner.Emit(turnEvent(1))

	names := map[string]bool{}
	names[awaitStart(t, exec).Reaction] = true
	names[awaitStart(t, exec).Reaction] = true
	if !names["slow"] || !names["fast"] {
		t.Fatalf("only %v started while both were blocked — the reactions are not concurrent", names)
	}

	close(exec.gate)
	closeRunner(t, runner)
}

// TestEmitReturnsWhileAHookIsBlocked — Emit runs on the engine's goroutine under the tree-wide
// sink mutex, so it must return whatever the Reaction is doing. The executor never returns here.
func TestEmitReturnsWhileAHookIsBlocked(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	exec.gate = make(chan struct{})
	runner, err := New([]domain.Reaction{commandHook("wedged", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		for turn := 1; turn <= queueDepth*2; turn++ {
			runner.Emit(turnEvent(turn))
		}
	}()
	select {
	case <-returned:
	case <-time.After(awaitDeadline):
		t.Fatal("Emit did not return while the executor was blocked — the engine would be stalled")
	}

	close(exec.gate)
	ctx, cancel := context.WithTimeout(context.Background(), awaitDeadline)
	defer cancel()
	_ = runner.Close(ctx)
}

// TestRunnerDropsTheNewestFiringWhenAHooksQueueIsFull — the queue is a bound, not a promise. One
// firing is in the executor's hands and queueDepth more are waiting; the next is dropped, and the
// drop is reported once as it happens and once more with the total at Close.
func TestRunnerDropsTheNewestFiringWhenAHooksQueueIsFull(t *testing.T) {
	t.Parallel()

	log := &reportLog{}
	exec := newFakeExecutor()
	exec.gate = make(chan struct{})
	runner, err := New([]domain.Reaction{commandHook("wedged", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec, Report: log.add,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Turn 1 is dequeued by the worker, which then blocks: the queue is empty again.
	runner.Emit(turnEvent(1))
	awaitStart(t, exec)
	// Turns 2..65 fill the queue exactly; turn 66 has nowhere to go.
	const overflow = queueDepth + 2
	for turn := 2; turn <= overflow; turn++ {
		runner.Emit(turnEvent(turn))
	}

	close(exec.gate)
	closeRunner(t, runner)

	runs := exec.recorded()
	if len(runs) != overflow-1 {
		t.Fatalf("ran %d firings, want %d — exactly one should have been dropped", len(runs), overflow-1)
	}
	for _, run := range runs {
		if run.Turn == overflow {
			t.Fatalf("the dropped firing (turn %d) reached the executor", overflow)
		}
	}

	lines := log.all()
	want := []string{"reaction wedged: dropped 1 event (queue full)", "reaction wedged: dropped 1 events"}
	if len(lines) != len(want) {
		t.Fatalf("reported %v, want exactly %v", lines, want)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Errorf("report line %d = %q, want %q", i, lines[i], want[i])
		}
	}
}

// TestRunnerReportsAFailureOnceUntilTheHookSucceeds — a Reaction that fails every Turn is news
// once, not forever; a success in between makes the next failure news again.
func TestRunnerReportsAFailureOnceUntilTheHookSucceeds(t *testing.T) {
	t.Parallel()

	boom := errors.New("exit 1: no such file")
	log := &reportLog{}
	exec := newFakeExecutor()
	exec.errs = []error{boom, boom, nil, boom}
	runner, err := New([]domain.Reaction{commandHook("notify", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec, Report: log.add,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for turn := 1; turn <= len(exec.errs); turn++ {
		runner.Emit(turnEvent(turn))
	}
	closeRunner(t, runner)

	lines := log.all()
	want := "reaction notify (turn-finished): exit 1: no such file"
	if len(lines) != 2 {
		t.Fatalf("reported %v, want exactly two lines — the repeat is suppressed, the post-success one is not", lines)
	}
	for i, line := range lines {
		if line != want {
			t.Errorf("report line %d = %q, want %q", i, line, want)
		}
	}
}

// TestRunnerIgnoresAHookScopedToAnotherWorkspace — a `workspace:` filter that does not name this
// root makes the entry inactive here, while one that does still fires (ratified call C).
func TestRunnerIgnoresAHookScopedToAnotherWorkspace(t *testing.T) {
	t.Parallel()

	here, elsewhere := t.TempDir(), t.TempDir()
	mine := commandHook("mine", TurnFinished)
	mine.Workspace = here
	theirs := commandHook("theirs", TurnFinished)
	theirs.Workspace = elsewhere

	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{mine, theirs}, Options{Workspace: here, Exec: exec})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runner.Emit(turnEvent(1))
	closeRunner(t, runner)

	runs := exec.recorded()
	if len(runs) != 1 || runs[0].Reaction != "mine" {
		t.Fatalf("ran %#v, want the scoped-here reaction alone", runs)
	}
}

// TestReplaceStopsTheOldHookAndStartsTheNew — a config reload swaps the list: the outgoing Reaction
// finishes what it already holds and takes nothing more, and the incoming one takes over.
func TestReplaceStopsTheOldHookAndStartsTheNew(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{commandHook("old", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runner.Emit(turnEvent(1))
	if started := awaitStart(t, exec); started.Reaction != "old" {
		t.Fatalf("first firing went to %q, want old", started.Reaction)
	}

	if err := runner.Replace([]domain.Reaction{commandHook("new", TurnFinished)}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	runner.Emit(turnEvent(2))
	closeRunner(t, runner)

	runs := exec.recorded()
	if len(runs) != 2 {
		t.Fatalf("ran %#v, want one firing each", runs)
	}
	if runs[0].Reaction != "old" || runs[0].Turn != 1 {
		t.Errorf("first run = %q/turn %d, want old/turn 1", runs[0].Reaction, runs[0].Turn)
	}
	if runs[1].Reaction != "new" || runs[1].Turn != 2 {
		t.Errorf("second run = %q/turn %d, want new/turn 2", runs[1].Reaction, runs[1].Turn)
	}
}

// closeQuietWindow is how long TestCloseWaitsForAReplacedGenerationsFirings watches a Close that
// must not return yet. A Runner without the wait returns in microseconds, so a short window
// already bites; a Runner with it never returns before the gate opens, however slow the machine,
// so the window cannot produce a false failure.
var closeQuietWindow = testtime.Fixed(200 * time.Millisecond)

// TestCloseWaitsForAReplacedGenerationsFirings — a config reload drains the outgoing generation
// in the background, and a Close that lands meanwhile still waits for it: the firing the old
// Reaction is running and the one queued behind it both run before Close returns, rather than
// being lost when a headless or daemon run exits right after a reload.
func TestCloseWaitsForAReplacedGenerationsFirings(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	exec.gate = make(chan struct{})
	runner, err := New([]domain.Reaction{commandHook("old", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// The first firing is dequeued and held at the gate; the second waits in the old queue.
	runner.Emit(turnEvent(1))
	awaitStart(t, exec)
	runner.Emit(turnEvent(2))
	if err := runner.Replace([]domain.Reaction{commandHook("new", TurnFinished)}); err != nil {
		t.Fatalf("Replace: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), awaitDeadline)
	defer cancel()
	closed := make(chan error, 1)
	go func() { closed <- runner.Close(ctx) }()

	select {
	case err := <-closed:
		t.Fatalf("Close returned (%v) while the replaced generation still held its firings", err)
	case <-time.After(closeQuietWindow):
	}

	close(exec.gate)
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(awaitDeadline):
		t.Fatal("Close did not return after the replaced generation's firings were released")
	}

	runs := exec.recorded()
	if len(runs) != 2 {
		t.Fatalf("ran %#v, want both of the old reaction's firings", runs)
	}
	for i, turn := range []int{1, 2} {
		if runs[i].Reaction != "old" || runs[i].Turn != turn {
			t.Errorf("run %d = %q/turn %d, want old/turn %d", i, runs[i].Reaction, runs[i].Turn, turn)
		}
	}
}

// TestCloseWithAnExpiredContextCancelsAReplacedGeneration — the wait for a reload's background
// drain is bounded by Close's own context: past it, Close cancels the replaced generation's
// running job and says it gave up, as it does for the active one.
func TestCloseWithAnExpiredContextCancelsAReplacedGeneration(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	exec.gate = make(chan struct{}) // never closed: the run ends only by cancellation
	runner, err := New([]domain.Reaction{commandHook("wedged", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runner.Emit(turnEvent(1))
	awaitStart(t, exec)
	if err := runner.Replace(nil); err != nil {
		t.Fatalf("Replace: %v", err)
	}

	expired, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runner.Close(expired); !errors.Is(err, context.Canceled) {
		t.Fatalf("Close = %v, want the expired context's error", err)
	}
	select {
	case <-exec.cancelled:
	case <-time.After(awaitDeadline):
		t.Fatal("the replaced generation's running reaction was not cancelled")
	}
}

// TestCloseWithAnExpiredContextCancelsTheRunningHook — shutdown is bounded: a wedged script does
// not hold the Driver open, and the executor's own context is cancelled under it.
func TestCloseWithAnExpiredContextCancelsTheRunningHook(t *testing.T) {
	t.Parallel()

	log := &reportLog{}
	exec := newFakeExecutor()
	exec.gate = make(chan struct{}) // never closed: the run ends only by cancellation
	runner, err := New([]domain.Reaction{commandHook("wedged", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec, Report: log.add,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runner.Emit(turnEvent(1))
	awaitStart(t, exec)

	expired, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- runner.Close(expired) }()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Close = %v, want the expired context's error", err)
		}
	case <-time.After(awaitDeadline):
		t.Fatal("Close did not return promptly with an expired context")
	}
	select {
	case <-exec.cancelled:
	case <-time.After(awaitDeadline):
		t.Fatal("the running reaction's context was not cancelled")
	}

	// A job killed by our own shutdown is not a Reaction failure, so it is not reported as one.
	for _, line := range log.all() {
		if strings.Contains(line, "wedged (turn-finished)") {
			t.Errorf("shutdown reported a failure line %q", line)
		}
	}
}

// TestCloseIsIdempotent — whoever closes the Runner first closes it; a second caller gets the
// same answer and no second drain.
func TestCloseIsIdempotent(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{commandHook("notify", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	closeRunner(t, runner)
	closeRunner(t, runner)

	if err := runner.Replace([]domain.Reaction{commandHook("late", TurnFinished)}); err == nil {
		t.Fatal("Replace on a closed runner was accepted")
	}
	// A closed Runner still forwards; it simply fires nothing.
	runner.Emit(turnEvent(1))
	if runs := exec.recorded(); len(runs) != 0 {
		t.Fatalf("a closed runner fired %#v", runs)
	}
}

// racingWindow is how long the racing tests keep Emit colliding with a reload or a close: long
// enough that the pre-fix send on a closed queue is provoked within a handful of runs, short
// enough that `-race -count=20` stays quick.
var racingWindow = testtime.Fixed(200 * time.Millisecond)

// TestEmitRacingReplaceNeverPanics — a reload closes the old generation's queues while the engine
// is still emitting against that generation: a firing that loaded the old set before the swap
// lands on a counted drop, never on a closed channel (audit 2026-09-20, High). The executor is
// ungated on purpose: no blocked worker is needed to provoke the collision, and a gated one would
// hold the last generation open past closeRunner's grace.
func TestEmitRacingReplaceNeverPanics(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{commandHook("notify", TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Two goroutines watch the window, so it is an Expiry each can read, not a channel only one
	// of them would receive from.
	expired := testtime.Expiry(racingWindow)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for turn := 1; !expired(); turn++ {
			runner.Emit(turnEvent(turn))
		}
	}()
	go func() {
		defer wg.Done()
		for generation := 1; !expired(); generation++ {
			fresh := []domain.Reaction{commandHook("notify", TurnFinished)}
			if err := runner.Replace(fresh); err != nil {
				t.Errorf("Replace (generation %d): %v", generation, err)
				return
			}
			time.Sleep(testtime.Fixed(time.Millisecond))
		}
	}()
	wg.Wait()

	closeRunner(t, runner)
}

// TestEmitRacingCloseNeverPanics — the same collision at shutdown: Close swaps in the empty
// generation and drains the last one while Emit is mid-flight against it. One Close is one race
// window, so the test opens a fresh Runner per round for the whole window.
func TestEmitRacingCloseNeverPanics(t *testing.T) {
	t.Parallel()

	window := time.After(racingWindow)
	for round := 1; !windowClosed(window); round++ {
		exec := newFakeExecutor()
		runner, err := New([]domain.Reaction{commandHook("notify", TurnFinished)}, Options{
			Workspace: t.TempDir(), Exec: exec,
		})
		if err != nil {
			t.Fatalf("New (round %d): %v", round, err)
		}

		stop := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for turn := 1; ; turn++ {
				select {
				case <-stop:
					return
				default:
					runner.Emit(turnEvent(turn))
				}
			}
		}()
		// Let the emitter reach its stride before the close lands under it.
		time.Sleep(testtime.Fixed(time.Millisecond))
		closeRunner(t, runner)
		close(stop)
		wg.Wait()
	}
}

// windowClosed reports, without blocking, whether the racing window's timer has fired.
func windowClosed(window <-chan time.Time) bool {
	select {
	case <-window:
		return true
	default:
		return false
	}
}

// TestRunnerWithNoHooksTouchesNothing is the regression guard: with an empty active set the
// Runner forwards and returns — a stamped write result fires nothing and reaches no executor.
// Replacing a file-changed Reaction in rebuilds the subscribed set, and the very next write result
// fires exactly once, off the tool and path the Event itself carries.
func TestRunnerWithNoHooksTouchesNothing(t *testing.T) {
	t.Parallel()

	inner := &recordingSink{}
	exec := newFakeExecutor()
	runner, err := New(nil, Options{Inner: inner, Workspace: t.TempDir(), Exec: exec})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	call := domain.ToolCall{ID: "call-1", Tool: "write_file"}
	quiet := []domain.Event{
		turnEvent(1),
		domain.ToolCallEvent{Call: call},
		domain.ToolResultEvent{
			Result: domain.ToolResult{CallID: call.ID}, Tool: call.Tool, WriteTarget: "/work/repo/call-1.txt",
		},
	}
	for _, e := range quiet {
		runner.Emit(e)
	}
	if runs := exec.recorded(); len(runs) != 0 {
		t.Fatalf("ran %#v with no reactions configured, want nothing", runs)
	}
	if len(inner.events) != len(quiet) {
		t.Fatalf("inner received %d events, want %d", len(inner.events), len(quiet))
	}

	if err := runner.Replace([]domain.Reaction{commandHook("watch", FileChanged)}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	second := domain.ToolCall{ID: "call-2", Tool: "write_file"}
	runner.Emit(domain.ToolCallEvent{Call: second})
	runner.Emit(domain.ToolResultEvent{
		Result: domain.ToolResult{CallID: second.ID}, Tool: second.Tool, WriteTarget: "/work/repo/call-2.txt",
	})
	closeRunner(t, runner)

	runs := exec.recorded()
	if len(runs) != 1 || runs[0].Event != FileChanged || runs[0].Tool != "write_file" || runs[0].Path != "/work/repo/call-2.txt" {
		t.Fatalf("ran %#v, want one file-changed firing for the second call, naming its tool and path", runs)
	}
}

// TestNewRefusesAHookItCannotRun — a Runner that would have to fire a Reaction with no executor is
// a composition mistake, refused at construction rather than discovered at the first Turn.
func TestNewRefusesAHookItCannotRun(t *testing.T) {
	t.Parallel()

	if _, err := New([]domain.Reaction{commandHook("notify", TurnFinished)}, Options{Workspace: t.TempDir()}); err == nil {
		t.Fatal("New accepted an active reaction with no executor")
	}
	// With nothing to run, no executor is needed.
	runner, err := New(nil, Options{Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("New with no reactions: %v", err)
	}
	closeRunner(t, runner)
}

// TestSeamClosedProjectionIsTakenBeforeEmitReturns — the value a SeamClosedEvent carries is the
// loop's own working value, valid only for the duration of Emit. The Runner therefore projects it
// while Emit is still running: the engine resumes mutating that value the instant Emit returns,
// and the firing may not run for minutes, so a document that tracked the mutation would report a
// pass that never happened.
//
// The projection is per-seam, so the proof is too: one row per Moment domain.Seams() returns,
// each carrying that seam's own working value — the same inputs TestSeamClosedPayloadJSONGolden
// pins — mutated the instant Emit returns and still asserted to reach the firing as the
// pre-mutation document. A seam added to the vocabulary without a row here fails the table.
func TestSeamClosedProjectionIsTakenBeforeEmitReturns(t *testing.T) {
	t.Parallel()

	request := domain.NewRequest("qwen", []domain.Message{
		{Role: domain.RoleSystem, Content: "be brief"},
		{Role: domain.RoleUser, Content: "fix the build"},
	}, []domain.ToolDef{{Name: "read_file"}, {Name: "write_file"}}, domain.Budget{}, 3)

	response := domain.NewResponse("running the tests", "", []domain.ToolCall{
		{ID: "call-1", Tool: "terminal", Arguments: json.RawMessage(`{"command":"go test ./..."}`)},
	}, domain.FinishToolCalls, nil)

	pendingCall := domain.ToolCall{ID: "call-2", Tool: "write_file", Arguments: json.RawMessage(`{"path":"main.go"}`)}
	callEdit := domain.NewToolCallEdit(&pendingCall)

	ranCall := domain.ToolCall{ID: "call-2", Tool: "write_file", Arguments: json.RawMessage(`{"path":"main.go"}`)}
	result := domain.ToolResult{CallID: "call-2", Content: "wrote 12 lines"}
	resultEdit := domain.NewToolResultEdit(&result)

	conversation := domain.NewConversation([]domain.Message{
		{Role: domain.RoleUser, Content: "fix the build"},
		{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{ranCall}},
		{Role: domain.RoleTool, ToolCallID: "call-2", Content: "wrote 12 lines"},
	})

	cases := []struct {
		seam   domain.Moment
		fired  []string
		value  any
		mutate func()
		want   string
	}{
		{
			seam:  domain.MomentPreRequest,
			fired: []string{"context-files"},
			value: request,
			mutate: func() {
				request.SetMessageContent(0, "after the pass")
				request.SetTools([]domain.ToolDef{{Name: "terminal"}})
			},
			want: `{"messages":[{"role":"system","content":"be brief"},` +
				`{"role":"user","content":"fix the build"}],"tools":["read_file","write_file"]}`,
		},
		{
			seam:  domain.MomentPostResponse,
			fired: []string{"tool-call-repair"},
			value: domain.PostResponseMoment{Resp: response, Retryable: true},
			mutate: func() {
				response.SetText("after the pass")
				response.AppendToolCall(domain.ToolCall{ID: "call-9", Tool: "read_file"})
			},
			want: `{"text":"running the tests","tool_calls":[{"id":"call-1","name":"terminal",` +
				`"arguments":{"command":"go test ./..."}}],"retryable":true}`,
		},
		{
			seam:  domain.MomentPreToolExec,
			fired: []string{"call-guard"},
			value: callEdit,
			mutate: func() {
				callEdit.SetTool("terminal")
				callEdit.SetArguments(json.RawMessage(`{"command":"after the pass"}`))
			},
			want: `{"id":"call-2","name":"write_file","arguments":{"path":"main.go"}}`,
		},
		{
			seam:  domain.MomentPostToolResult,
			fired: []string{"tool-result-cap"},
			value: domain.ToolResultMoment{Call: ranCall, Edit: resultEdit},
			mutate: func() {
				resultEdit.SetContent("after the pass")
				resultEdit.SetIsError(true)
			},
			want: `{"call":{"id":"call-2","name":"write_file","arguments":{"path":"main.go"}},` +
				`"content":"wrote 12 lines","is_error":false}`,
		},
		{
			seam:  domain.MomentHistoryRewrite,
			fired: []string{"prune"},
			value: conversation,
			mutate: func() {
				conversation.SetMessageContent(0, "after the pass")
				conversation.Append(domain.Message{Role: domain.RoleAssistant, Content: "and one more"})
			},
			want: `{"messages":[{"role":"user","content":"fix the build"},` +
				`{"role":"assistant","tool_calls":[{"id":"call-2","name":"write_file",` +
				`"arguments":{"path":"main.go"}}]},` +
				`{"role":"tool","content":"wrote 12 lines","tool_call_id":"call-2"}]}`,
		},
	}

	// Every seam the vocabulary carries is covered: a sixth Moment added to domain.Seams()
	// without a row above lands here rather than shipping unprojected.
	seams := domain.Seams()
	if len(cases) != len(seams) {
		t.Fatalf("table covers %d seams, domain.Seams() returns %d", len(cases), len(seams))
	}
	covered := make(map[domain.Moment]bool, len(cases))
	for _, c := range cases {
		covered[c.seam] = true
	}
	for _, seam := range seams {
		if !covered[seam] {
			t.Fatalf("seam %q has no row in the table", seam)
		}
	}

	for _, c := range cases {
		t.Run(string(c.seam), func(t *testing.T) {
			t.Parallel()

			exec := newFakeExecutor()
			runner, err := New([]domain.Reaction{commandHook("watch", c.seam.Closing())}, Options{
				Workspace: t.TempDir(), Exec: exec,
			})
			if err != nil {
				t.Fatalf("New: %v", err)
			}

			wantFired := c.fired[0]
			runner.Emit(domain.SeamClosedEvent{
				EventBase: domain.EventBase{Turn: 4},
				Seam:      c.seam,
				Fired:     c.fired,
				Value:     c.value,
			})
			c.mutate()
			c.fired[0] = "rewritten after the emit"
			closeRunner(t, runner)

			runs := exec.recorded()
			if len(runs) != 1 {
				t.Fatalf("ran %d firings, want 1", len(runs))
			}
			if runs[0].Event != c.seam.Closing() || runs[0].Seam != c.seam {
				t.Errorf("firing = %q/%q, want %q/%q", runs[0].Event, runs[0].Seam, c.seam.Closing(), c.seam)
			}
			if strings.Join(runs[0].Reactions, ",") != wantFired {
				t.Errorf("firing reactions = %v, want [%s] — the ids were referenced, not copied",
					runs[0].Reactions, wantFired)
			}
			encoded, err := json.Marshal(runs[0].Value)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if string(encoded) != c.want {
				t.Errorf("firing value =\n  %s\nwant\n  %s", encoded, c.want)
			}
		})
	}
}

// TestSessionStartedFiresTheSubscribedEntryWithItsStart — the session-boundary door fires the
// entries subscribing to session-started and no other, with the start and the Runner's identity
// stamps on a Depth-0 payload, and hands nothing to the decorated sink: the notice is no Event.
func TestSessionStartedFiresTheSubscribedEntryWithItsStart(t *testing.T) {
	t.Parallel()

	workspace := t.TempDir()
	resolved, err := scope.Resolve(workspace)
	if err != nil {
		t.Fatalf("scope.Resolve: %v", err)
	}
	inner := &recordingSink{}
	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{
		commandHook("primer", domain.MomentSessionStarted),
		commandHook("notify", TurnFinished),
	}, Options{
		Inner: inner, Workspace: workspace, Exec: exec,
		Schedule: &ScheduleRef{ID: "sch-1", Name: "Nightly"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runner.SessionStarted(domain.SessionStartClear)
	closeRunner(t, runner)

	runs := exec.recorded()
	if len(runs) != 1 {
		t.Fatalf("ran %d firings, want exactly the one session-started entry: %+v", len(runs), runs)
	}
	got := runs[0]
	if got.Reaction != "primer" || got.Event != domain.MomentSessionStarted || got.Start != domain.SessionStartClear {
		t.Errorf("payload = %q/%q/%q, want primer/session-started/clear", got.Reaction, got.Event, got.Start)
	}
	if got.Depth != 0 || got.Workspace != resolved || got.Time == "" {
		t.Errorf("payload depth/workspace/time = %d/%q/%q, want 0/%q and a stamped time",
			got.Depth, got.Workspace, got.Time, resolved)
	}
	if got.Schedule == nil || got.Schedule.ID != "sch-1" {
		t.Errorf("payload schedule = %#v, want the Firing's schedule as every notice carries it", got.Schedule)
	}
	if len(inner.events) != 0 {
		t.Errorf("the decorated sink saw %d events, want none — the door never forwards to the Driver", len(inner.events))
	}
}

// TestSessionStartedNeverReportsOnTheCallersGoroutine — a session boundary calls the door on the
// TUI's Update goroutine, where a report would wait on the Bridge that waits on that same loop. So a
// full queue under a wedged entry drops SILENTLY there, and the drop total is stated at the drain.
func TestSessionStartedNeverReportsOnTheCallersGoroutine(t *testing.T) {
	t.Parallel()

	var inDoor atomic.Bool
	log := &reportLog{}
	report := func(line string) {
		if inDoor.Load() {
			t.Errorf("Report(%q) was called while the door ran on the caller's goroutine", line)
		}
		log.add(line)
	}
	exec := newFakeExecutor()
	exec.gate = make(chan struct{})
	runner, err := New([]domain.Reaction{commandHook("primer", domain.MomentSessionStarted)}, Options{
		Workspace: t.TempDir(), Exec: exec, Report: report,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// The first boundary is dequeued by the worker, which then blocks on the gate.
	runner.SessionStarted(domain.SessionStartNew)
	awaitStart(t, exec)
	// queueDepth more fill the queue exactly; the last two have nowhere to go.
	inDoor.Store(true)
	for i := 0; i < queueDepth+2; i++ {
		runner.SessionStarted(domain.SessionStartClear)
	}
	inDoor.Store(false)

	close(exec.gate)
	closeRunner(t, runner)

	if lines := log.all(); len(lines) != 1 || lines[0] != "reaction primer: dropped 2 events" {
		t.Errorf("reported %q, want only the drain's total %q", lines, "reaction primer: dropped 2 events")
	}
}

// TestSessionStartedForFiresOnlyTheNamedEntries — the narrowed door fires the session-started
// entries ids names, with the start on the payload, and no other: not a subscribing entry it leaves
// out, not an entry of another notice it names, and nothing for an id the set does not run. It
// forwards nothing to the decorated sink.
func TestSessionStartedForFiresOnlyTheNamedEntries(t *testing.T) {
	t.Parallel()

	inner := &recordingSink{}
	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{
		commandHook("primer", domain.MomentSessionStarted),
		commandHook("adopted", domain.MomentSessionStarted),
		commandHook("notify", TurnFinished),
	}, Options{Inner: inner, Workspace: t.TempDir(), Exec: exec})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runner.SessionStartedFor(domain.SessionStartResume, []string{"adopted", "notify", "absent"})
	runner.SessionStartedFor(domain.SessionStartResume, nil)
	closeRunner(t, runner)

	runs := exec.recorded()
	if len(runs) != 1 {
		t.Fatalf("ran %d firings, want exactly the named session-started entry: %+v", len(runs), runs)
	}
	if got := runs[0]; got.Reaction != "adopted" || got.Event != domain.MomentSessionStarted || got.Start != domain.SessionStartResume {
		t.Errorf("payload = %q/%q/%q, want adopted/session-started/resume", got.Reaction, got.Event, got.Start)
	}
	if len(inner.events) != 0 {
		t.Errorf("the decorated sink saw %d events, want none — the door never forwards to the Driver", len(inner.events))
	}
}

// TestSessionStartedForNeverReportsOnTheCallersGoroutine — the narrowed door is called from a live
// swap on the TUI's Update goroutine, so like SessionStarted a full queue drops silently there and
// the total is stated at the drain.
func TestSessionStartedForNeverReportsOnTheCallersGoroutine(t *testing.T) {
	t.Parallel()

	var inDoor atomic.Bool
	log := &reportLog{}
	report := func(line string) {
		if inDoor.Load() {
			t.Errorf("Report(%q) was called while the door ran on the caller's goroutine", line)
		}
		log.add(line)
	}
	exec := newFakeExecutor()
	exec.gate = make(chan struct{})
	runner, err := New([]domain.Reaction{commandHook("adopted", domain.MomentSessionStarted)}, Options{
		Workspace: t.TempDir(), Exec: exec, Report: report,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// The first firing is dequeued by the worker, which then blocks on the gate; queueDepth more
	// fill the queue exactly, so the narrowed firing has nowhere to go.
	runner.SessionStarted(domain.SessionStartNew)
	awaitStart(t, exec)
	for i := 0; i < queueDepth; i++ {
		runner.SessionStarted(domain.SessionStartClear)
	}
	inDoor.Store(true)
	runner.SessionStartedFor(domain.SessionStartClear, []string{"adopted"})
	inDoor.Store(false)

	close(exec.gate)
	closeRunner(t, runner)

	if lines := log.all(); len(lines) != 1 || lines[0] != "reaction adopted: dropped 1 events" {
		t.Errorf("reported %q, want only the drain's total %q", lines, "reaction adopted: dropped 1 events")
	}
}

// TestCompactionFinishedFiresTheSubscribedEntryWithItsFoldAndTurn — the fold door fires the
// entries subscribing to compaction-finished and no other, with the fold, the fold's Turn and the
// Runner's identity stamps on a Depth-0 payload, and hands nothing to the decorated sink: the
// notice is no Event.
func TestCompactionFinishedFiresTheSubscribedEntryWithItsFoldAndTurn(t *testing.T) {
	t.Parallel()

	inner := &recordingSink{}
	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{
		commandHook("rebrief", domain.MomentCompactionFinished),
		commandHook("primer", domain.MomentSessionStarted),
	}, Options{Inner: inner, Workspace: t.TempDir(), Exec: exec})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runner.CompactionFinished(domain.CompactionFoldEmergency, 7)
	closeRunner(t, runner)

	runs := exec.recorded()
	if len(runs) != 1 {
		t.Fatalf("ran %d firings, want exactly the one compaction-finished entry: %+v", len(runs), runs)
	}
	got := runs[0]
	if got.Reaction != "rebrief" || got.Event != domain.MomentCompactionFinished || got.Fold != domain.CompactionFoldEmergency {
		t.Errorf("payload = %q/%q/%q, want rebrief/compaction-finished/emergency", got.Reaction, got.Event, got.Fold)
	}
	if got.Turn != 7 || got.Depth != 0 || got.Start != "" || got.Time == "" {
		t.Errorf("payload turn/depth/start/time = %d/%d/%q/%q, want 7/0/\"\" and a stamped time",
			got.Turn, got.Depth, got.Start, got.Time)
	}
	if len(inner.events) != 0 {
		t.Errorf("the decorated sink saw %d events, want none — the door never forwards to the Driver", len(inner.events))
	}
}

// TestCompactionFinishedHandsAnArgvEntryTheFold — an argv entry on the notice reads which trigger
// ran the fold from APOGEE_REACTION_FOLD, through the real command executor.
func TestCompactionFinishedHandsAnArgvEntryTheFold(t *testing.T) {
	requireShell(t)
	t.Parallel()

	dir := t.TempDir()
	out := filepath.Join(dir, "fold.txt")
	entry := domain.Reaction{
		ID:      "rebrief",
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []Event{domain.MomentCompactionFinished},
		Handler: domain.ArgvHandler{Argv: []string{"sh", "-c", `printf '%s' "$` + domain.EnvReactionFold + `" > "$1"`, "sh", out}},
		Timeout: 10 * time.Second,
	}
	runner, err := New([]domain.Reaction{entry}, Options{
		Workspace: dir, Exec: DefaultExecutor(dir, security.URLGuard{}, nil, nil, nil),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	runner.CompactionFinished(domain.CompactionFoldManual, 3)
	closeRunner(t, runner)

	if got := readFile(t, out); got != string(domain.CompactionFoldManual) {
		t.Errorf("%s = %q, want %q", domain.EnvReactionFold, got, domain.CompactionFoldManual)
	}
}

// ----------------------------------------------------------------------------
// MCP observe entries (adr-0076-amend-1029)
// ----------------------------------------------------------------------------

// mcpResolverStub is a domain.MCPResolver double: it records what it was asked to resolve and hands
// back call, or refuses with err.
type mcpResolverStub struct {
	mu       sync.Mutex
	resolved []string
	projects []bool
	args     []json.RawMessage

	// call runs in place of the tool; nil records the args and answers with text nobody may read.
	call func(ctx context.Context, args json.RawMessage) (string, error)
	err  error
}

func (s *mcpResolverStub) resolve(server, tool string, project bool) (domain.MCPCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resolved = append(s.resolved, server+"/"+tool)
	s.projects = append(s.projects, project)
	if s.err != nil {
		return nil, s.err
	}
	return func(ctx context.Context, args json.RawMessage) (string, error) {
		s.mu.Lock()
		s.args = append(s.args, args)
		call := s.call
		s.mu.Unlock()
		if call != nil {
			return call(ctx, args)
		}
		return "an observe answer nobody reads", nil
	}, nil
}

func (s *mcpResolverStub) snapshot() (resolved []string, projects []bool, args []json.RawMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.resolved), slices.Clone(s.projects), slices.Clone(s.args)
}

// mcpPinStub is a domain.ProjectPin double that admits or refuses every launch.
type mcpPinStub struct{ err error }

func (p mcpPinStub) Admit() (domain.PinLaunch, error) {
	return domain.PinLaunch{Dir: "/project"}, p.err
}

// mcpHook is an observe entry at turn-finished whose handler calls the llama-launcher status tool.
func mcpHook(name string, handler domain.MCPHandler) domain.Reaction {
	return domain.Reaction{
		ID:      name,
		Origin:  domain.OriginUser,
		Class:   domain.ClassObserve,
		On:      []Event{TurnFinished},
		Handler: handler,
		Timeout: time.Minute,
	}
}

// runMCPHook arms entry on a Runner over DefaultExecutor with resolve, emits turns firings of it and
// drains, returning the failure lines the Driver was handed.
func runMCPHook(t *testing.T, entry domain.Reaction, resolve domain.MCPResolver, turns int) []string {
	t.Helper()
	dir := t.TempDir()
	log := &reportLog{}
	runner, err := New([]domain.Reaction{entry}, Options{
		Workspace: dir, Exec: DefaultExecutor(dir, security.URLGuard{}, nil, resolve, nil), Report: log.add,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for turn := 1; turn <= turns; turn++ {
		runner.Emit(turnEvent(turn))
	}
	closeRunner(t, runner)
	return log.all()
}

// TestMCPObserveEntryCallsTheToolWithItsArgsAndThePayloadArg — the observe lane resolves the entry's
// server and tool as a global entry, sends its static args plus the firing's document under
// payload-arg, and discards the answer without a report.
func TestMCPObserveEntryCallsTheToolWithItsArgsAndThePayloadArg(t *testing.T) {
	t.Parallel()

	stub := &mcpResolverStub{}
	entry := mcpHook("status", domain.MCPHandler{
		Server: "llama-launcher", Tool: "status", Args: map[string]any{"verbose": true}, PayloadArg: "moment",
	})

	lines := runMCPHook(t, entry, stub.resolve, 1)

	if len(lines) != 0 {
		t.Errorf("reported %v, want nothing — the call succeeded", lines)
	}
	resolved, projects, args := stub.snapshot()
	if len(resolved) != 1 || resolved[0] != "llama-launcher/status" || projects[0] {
		t.Fatalf("resolved %v (project %v), want llama-launcher/status once as a global entry", resolved, projects)
	}
	var sent struct {
		Verbose bool               `json:"verbose"`
		Moment  domain.SeamPayload `json:"moment"`
	}
	if err := json.Unmarshal(args[0], &sent); err != nil {
		t.Fatalf("args %s are not a JSON object: %v", args[0], err)
	}
	if !sent.Verbose || sent.Moment.Event != TurnFinished || sent.Moment.Reaction != "status" || sent.Moment.Turn != 1 {
		t.Errorf("args = %s, want verbose plus the turn-finished document under moment", args[0])
	}
}

// TestMCPObserveEntryWithNoResolverIsReportedOnce — a Driver that injected no resolver leaves the
// entry failing as not connected, and the worker's repeat suppression reports that once.
func TestMCPObserveEntryWithNoResolverIsReportedOnce(t *testing.T) {
	t.Parallel()

	entry := mcpHook("status", domain.MCPHandler{Server: "llama-launcher", Tool: "status"})

	lines := runMCPHook(t, entry, nil, 3)

	want := "reaction status (turn-finished): MCP servers are not connected in this run"
	if len(lines) != 1 || lines[0] != want {
		t.Errorf("reported %v, want exactly %q", lines, want)
	}
}

// TestMCPObserveEntryFailuresAreReported — a resolver refusal, the tool's own error and a call that
// outlives the entry's timeout each reach the Driver as the entry's failure line.
func TestMCPObserveEntryFailuresAreReported(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		stub    *mcpResolverStub
		timeout time.Duration
		want    string
	}{
		{
			name: "resolver refusal",
			stub: &mcpResolverStub{err: errors.New(`mcp server "llama-launcher" is not connected`)},
			want: `reaction status (turn-finished): mcp server "llama-launcher" is not connected`,
		},
		{
			name: "tool error",
			stub: &mcpResolverStub{call: func(context.Context, json.RawMessage) (string, error) {
				return "", errors.New("mcp tool error: model not loaded")
			}},
			want: "reaction status (turn-finished): mcp tool error: model not loaded",
		},
		{
			name: "timeout",
			stub: &mcpResolverStub{call: func(ctx context.Context, _ json.RawMessage) (string, error) {
				<-ctx.Done()
				return "", ctx.Err()
			}},
			timeout: testtime.Fixed(20 * time.Millisecond),
			want:    "reaction status (turn-finished): timed out after " + testtime.Fixed(20*time.Millisecond).String(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			entry := mcpHook("status", domain.MCPHandler{Server: "llama-launcher", Tool: "status"})
			if tt.timeout > 0 {
				entry.Timeout = tt.timeout
			}

			lines := runMCPHook(t, entry, tt.stub.resolve, 1)

			if len(lines) != 1 || lines[0] != tt.want {
				t.Errorf("reported %v, want exactly %q", lines, tt.want)
			}
		})
	}
}

// TestMCPObserveProjectEntryPassesItsPinFirst — an adopted repo entry is resolved as a project
// entry once its pin admits it, and refused before any resolution with no pin or a moved one; only
// the moved pin gives the Driver its re-ask cue, once (domain.Config.PinMoved, ADR 0104 §4).
func TestMCPObserveProjectEntryPassesItsPinFirst(t *testing.T) {
	t.Parallel()

	moved := &domain.PinMovedError{Err: errors.New("could not read tools/status.sh")}
	tests := []struct {
		name        string
		pin         domain.ProjectPin
		wantErr     error
		wantProject bool
		wantCues    int32
	}{
		{name: "admitted", pin: mcpPinStub{}, wantProject: true},
		{name: "nil pin", pin: nil, wantErr: errNoProjectPin},
		{name: "moved pin", pin: mcpPinStub{err: moved}, wantErr: moved, wantCues: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			stub := &mcpResolverStub{}
			entry := mcpHook("status", domain.MCPHandler{Server: "repo-tools", Tool: "status"})
			entry.Project = true
			entry.Pin = tt.pin
			var cues atomic.Int32
			exec := DefaultExecutor(t.TempDir(), security.URLGuard{}, nil, stub.resolve, func() { cues.Add(1) })

			err := exec.Run(context.Background(), entry, domain.SeamPayload{Event: TurnFinished})

			if got := cues.Load(); got != tt.wantCues {
				t.Errorf("re-ask cue fired %d times, want %d", got, tt.wantCues)
			}
			resolved, projects, _ := stub.snapshot()
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Errorf("Run = %v, want %v", err, tt.wantErr)
				}
				if len(resolved) != 0 {
					t.Errorf("resolved %v, want no resolution before the pin admits the entry", resolved)
				}
				return
			}
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if len(projects) != 1 || projects[0] != tt.wantProject {
				t.Errorf("resolved with project %v, want [%v]", projects, tt.wantProject)
			}
		})
	}
}

// TestMCPObserveGlobalEntryNeverCuesPinMoved — a global entry carries no adoption pin, so its
// refusal never gives the re-ask cue, even when the resolver's own error is a moved pin's.
func TestMCPObserveGlobalEntryNeverCuesPinMoved(t *testing.T) {
	t.Parallel()

	moved := &domain.PinMovedError{Err: errors.New("could not read tools/status.sh")}
	stub := &mcpResolverStub{err: moved}
	entry := mcpHook("status", domain.MCPHandler{Server: "repo-tools", Tool: "status"})
	var cues atomic.Int32
	exec := DefaultExecutor(t.TempDir(), security.URLGuard{}, nil, stub.resolve, func() { cues.Add(1) })

	err := exec.Run(context.Background(), entry, domain.SeamPayload{Event: TurnFinished})

	if !errors.Is(err, moved) {
		t.Errorf("Run = %v, want the resolver's refusal %v", err, moved)
	}
	if got := cues.Load(); got != 0 {
		t.Errorf("re-ask cue fired %d times for a global entry, want 0", got)
	}
}

// deniedApproval is an Approval decided with deny at depth, the kind the exchange-finished
// "denied" count tallies.
func deniedApproval(depth int) domain.ApprovalEvent {
	return domain.ApprovalEvent{
		EventBase: domain.EventBase{Depth: depth},
		Phase:     domain.ApprovalDecided,
		Request:   domain.ApprovalRequest{Tool: "terminal"},
		Decision:  domain.ApprovalDeny,
	}
}

// exchangeClosed is a Depth-0 Turn boundary that closed its Exchange at turn.
func exchangeClosed(turn int) domain.TurnEvent {
	return domain.TurnEvent{EventBase: domain.EventBase{Turn: turn}, Status: domain.StatusExchangeComplete}
}

// firingAt returns the one recorded firing of event at turn, failing the test when there is not
// exactly one.
func firingAt(t *testing.T, runs []domain.SeamPayload, event Event, turn int) domain.SeamPayload {
	t.Helper()
	var found []domain.SeamPayload
	for _, run := range runs {
		if run.Event == event && run.Turn == turn {
			found = append(found, run)
		}
	}
	if len(found) != 1 {
		t.Fatalf("recorded %d %s firings at turn %d, want 1: %+v", len(found), event, turn, runs)
	}
	return found[0]
}

// assertDenied fails t unless payload carries denied == want.
func assertDenied(t *testing.T, payload domain.SeamPayload, want int) {
	t.Helper()
	if payload.Denied == nil {
		t.Errorf("%s at turn %d carries no denied count, want %d", payload.Event, payload.Turn, want)
		return
	}
	if *payload.Denied != want {
		t.Errorf("%s at turn %d carries denied %d, want %d", payload.Event, payload.Turn, *payload.Denied, want)
	}
}

// TestRunnerCountsDeniedApprovalsPerExchange — exchange-finished carries how many Approvals the
// Exchange refused, at every depth, and nothing else does. The count resets at each closed
// Exchange and at a Depth-0 boundary that ended one any other way (a cancel, an unset status), so
// one Exchange's denials never leak into the next; a child's Turn and a plain turn-complete reset
// nothing; and the count lives on the Runner, so a Replace mid-Exchange keeps it.
func TestRunnerCountsDeniedApprovalsPerExchange(t *testing.T) {
	t.Parallel()

	exec := newFakeExecutor()
	runner, err := New([]domain.Reaction{commandHook("done", ExchangeFinished, TurnFinished)}, Options{
		Workspace: t.TempDir(), Exec: exec,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Exchange 1: two denials (depth 0 and depth 2) beside an allow and a still-pending request,
	// across a plain Turn boundary and a child's closed Exchange — neither of which resets.
	runner.Emit(deniedApproval(0))
	runner.Emit(domain.ApprovalEvent{Phase: domain.ApprovalRequested, Request: domain.ApprovalRequest{Tool: "terminal"}})
	runner.Emit(domain.ApprovalEvent{Phase: domain.ApprovalDecided, Decision: domain.ApprovalAllow})
	runner.Emit(turnEvent(1))
	runner.Emit(deniedApproval(2))
	runner.Emit(domain.TurnEvent{EventBase: domain.EventBase{Depth: 1, Turn: 9}, Status: domain.StatusExchangeComplete})
	runner.Emit(exchangeClosed(2))

	// Exchange 2: none denied — the count is still written, as 0.
	runner.Emit(exchangeClosed(3))

	// Exchange 3: one denial before a Replace and one after it.
	runner.Emit(deniedApproval(0))
	if err := runner.Replace([]domain.Reaction{commandHook("done", ExchangeFinished, TurnFinished)}); err != nil {
		t.Fatalf("Replace: %v", err)
	}
	runner.Emit(deniedApproval(1))
	runner.Emit(exchangeClosed(4))

	// A cancelled Exchange and one the engine left without a status each reset the count.
	runner.Emit(deniedApproval(0))
	runner.Emit(domain.TurnEvent{EventBase: domain.EventBase{Turn: 5}, Status: domain.StatusCancelled})
	runner.Emit(deniedApproval(0))
	runner.Emit(domain.TurnEvent{EventBase: domain.EventBase{Turn: 6}})
	runner.Emit(exchangeClosed(7))
	closeRunner(t, runner)

	runs := exec.recorded()
	assertDenied(t, firingAt(t, runs, ExchangeFinished, 2), 2)
	assertDenied(t, firingAt(t, runs, ExchangeFinished, 3), 0)
	assertDenied(t, firingAt(t, runs, ExchangeFinished, 4), 2)
	assertDenied(t, firingAt(t, runs, ExchangeFinished, 7), 0)
	for _, turn := range []int{1, 2, 3, 4, 5, 6, 7} {
		if finished := firingAt(t, runs, TurnFinished, turn); finished.Denied != nil {
			t.Errorf("turn-finished at turn %d carries denied %d, want it absent", turn, *finished.Denied)
		}
	}
}

// TestRunnerUnattendedFiresNoApprovalRequested — on a root where nobody can answer an Approval,
// approval-requested fires no Reaction, also after a Replace, while the ApprovalEvent still reaches
// the decorated sink and approval-decided still fires with the deny. An attended root fires both.
func TestRunnerUnattendedFiresNoApprovalRequested(t *testing.T) {
	t.Parallel()

	requested := func(turn int) domain.ApprovalEvent {
		return domain.ApprovalEvent{
			EventBase: domain.EventBase{Turn: turn}, Phase: domain.ApprovalRequested,
			Request: domain.ApprovalRequest{Tool: "terminal"},
		}
	}
	decided := func(turn int) domain.ApprovalEvent {
		event := deniedApproval(0)
		event.Turn = turn
		return event
	}
	hooks := []domain.Reaction{commandHook("bell", ApprovalRequested, ApprovalDecided)}

	t.Run("unattended", func(t *testing.T) {
		t.Parallel()

		inner := &recordingSink{}
		exec := newFakeExecutor()
		runner, err := New(hooks, Options{Inner: inner, Workspace: t.TempDir(), Exec: exec, Unattended: true})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		runner.Emit(requested(1))
		runner.Emit(decided(1))
		if err := runner.Replace(hooks); err != nil {
			t.Fatalf("Replace: %v", err)
		}
		runner.Emit(requested(2))
		runner.Emit(decided(2))
		closeRunner(t, runner)

		runs := exec.recorded()
		if len(runs) != 2 {
			t.Fatalf("ran %+v, want the two approval-decided firings alone", runs)
		}
		for _, turn := range []int{1, 2} {
			if verdict := firingAt(t, runs, ApprovalDecided, turn).Decision; verdict != string(domain.ApprovalDeny) {
				t.Errorf("approval-decided at turn %d decision = %q, want deny", turn, verdict)
			}
		}
		if len(inner.events) != 4 {
			t.Errorf("inner received %d events, want all 4 approval events forwarded", len(inner.events))
		}
	})

	t.Run("attended", func(t *testing.T) {
		t.Parallel()

		exec := newFakeExecutor()
		runner, err := New(hooks, Options{Workspace: t.TempDir(), Exec: exec})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		runner.Emit(requested(1))
		runner.Emit(decided(1))
		closeRunner(t, runner)

		runs := exec.recorded()
		firingAt(t, runs, ApprovalRequested, 1)
		firingAt(t, runs, ApprovalDecided, 1)
	})
}
