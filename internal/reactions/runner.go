package reactions

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/reactions/scope"
)

const (
	// queueDepth is how many pending firings one Reaction may hold. It is a BOUND, not a promise:
	// a Reaction slower than the events it subscribes to loses the newest firings rather than
	// growing without limit, because the alternative — an unbounded queue behind an engine that
	// emits under its own mutex — turns a wedged script into a memory leak (ADR 0073 §7).
	queueDepth = 64
)

// CloseGrace is the one grace a Runner's workers get to finish what they are holding before their
// running jobs are cancelled (ADR 0073 §7): a Driver root bounds its Runner's Close by it when the
// run ends, and Replace drains a generation retired by a config reload under it, so a Reaction
// takes the same worst case whether the run ended or the list did.
const CloseGrace = 5 * time.Second

// Executor runs one Reaction's action for one firing: an argv command, a webhook POST, or — in a
// test — a recording fake. It is the package's ONE seam over the outside world, so everything
// above it (matching, queueing, reporting, shutdown) is provable without a process or a socket.
//
// Run is called from the Reaction's own worker goroutine, one firing at a time per Reaction but
// concurrently across Reactions, so an implementation shared by several Reactions must be safe for
// concurrent use. It is handed a context already bounded by the Reaction's Timeout and cancelled
// when the Runner is closing; it must return promptly once that context is done. A returned
// error is REPORTED to the Driver and otherwise discarded — nothing an executor produces
// reaches the model, the conversation or the Session record.
type Executor interface {
	Run(ctx context.Context, r domain.Reaction, p domain.SeamPayload) error
}

// Options are the facts a Runner cannot derive: what it decorates, where it is rooted, who it
// reports to, and how it reaches the outside world. Every field but Exec is optional, and the
// zero value of each is the sensible absence rather than a fault.
//
// One contract runs through all of them: a [domain.SeamClosedEvent] carries the seam's LIVE
// working value, valid only for the duration of Emit. The Runner projects it into the firing's
// payload before that payload is queued and RETAINS NOTHING of it afterwards — no field here
// ever sees the reference, and the document a worker runs with minutes later is a copy rather
// than the loop's own state.
type Options struct {
	// Inner is the sink this Runner decorates. Every Event is forwarded to it FIRST, before any
	// matching, so installing a Runner cannot change what the Driver below it sees. nil ⇒ the
	// events are discarded after matching, which is what a root with no other observer wants.
	Inner domain.EventSink

	// Workspace is the run's workspace root. It is resolved through scope.Resolve once, and
	// the result is both the payload's "workspace" field and the value a Reaction's `workspace:`
	// filter is compared against — so the two readings can never disagree (ratified call C).
	Workspace string

	// Schedule names the Schedule this root runs for, present on a daemon or `/schedule` Firing
	// and absent everywhere else. A defensive copy is taken, so the caller may reuse its value.
	Schedule *ScheduleRef

	// Report receives one line per Reaction failure and per drop, worded for a human. It is the ONLY
	// way a Reaction's trouble reaches anyone: a failing Reaction never becomes an ErrorEvent, because
	// a Reaction subscribed to `error` would then fire on its own failure and loop (ADR 0073 §8).
	//
	// It is called under the Runner's own mutex, so it need not be safe for concurrent use, and
	// it is called from a worker goroutine and — on a queue drop — from the goroutine that called
	// Emit. It must therefore NOT block and must not re-enter the Runner. nil ⇒ failures are
	// silent, which is the bench's case.
	Report func(string)

	// Exec runs a Reaction's action. Required whenever at least one Reaction is active at this root;
	// a Runner with nothing to run needs none.
	Exec Executor

	// Now is the clock the payload's "time" field is read from. nil ⇒ time.Now.
	Now func() time.Time

	// Unattended marks a root where nobody can answer an Approval: every gated call is refused by a
	// no-one-to-ask denier the moment it is raised (internal/run's run.Once, which headless, daemon
	// and `/schedule` Firings all go through). There an approval-requested Reaction would announce a
	// wait that never happens, so the Runner fires none: the ApprovalEvent is still forwarded to
	// Inner unchanged, and approval-decided still fires, carrying the deny. false ⇒ every notice
	// fires, which is every interactive root's case.
	Unattended bool
}

// Runner is the observe-only decorator that turns the engine's Event stream into fired Reactions.
// It is what every Driver installs as Config.Events, wrapping whatever sink it already had.
//
// The contract that matters is that Emit NEVER BLOCKS and never fails: it runs on the engine's
// own goroutine, under the tree-wide sink mutex (internal/agent's serialEventSink), so any wait
// here is a wait for the whole agent tree. Matching is pure and bounded; delivery is a
// non-blocking send onto a bounded per-Reaction queue; everything slow — the command, the POST, the
// timeout — happens on that Reaction's own worker goroutine.
//
// One worker per active Reaction is deliberate: each Reaction sees its events in order and cannot
// be delayed by another Reaction's slow script, which a single shared worker could not promise.
type Runner struct {
	inner      domain.EventSink
	workspace  string
	schedule   *ScheduleRef
	report     func(string)
	exec       Executor
	now        func() time.Time
	unattended bool

	// denied counts the Approvals refused since the last Depth-0 Turn that ended an Exchange or a
	// cancel — every ApprovalEvent decided with deny, at any depth — for the exchange-finished
	// payload's "denied" (tallyDenied). It lives on the Runner rather than in the matcher, which
	// keeps no state between events, and rather than on a hookSet, so a Replace mid-Exchange keeps
	// the count. Emit runs under the engine's serialized sink, so the atomic is for the race
	// detector's sake and a reader on another goroutine, not for contention.
	denied atomic.Int64

	// active is the live set of workers and the matcher built over their subscribed events.
	// Emit loads it without a lock; Replace and Close swap it, so a reload never blocks the
	// engine and an in-flight Emit finishes against a consistent set. The pointer decides WHICH
	// generation an Emit fans out to; whether that generation's queues are still open is the
	// generation's own business (hookSet.mu), because the Emit that loaded the old pointer is
	// still running when the swap lands and would otherwise send on a queue the drain closed.
	active atomic.Pointer[hookSet]

	// swapMu serializes the set swaps themselves — two concurrent Replaces, or a Replace racing
	// Close — so an old set is drained exactly once and never after the Runner is closed.
	swapMu sync.Mutex
	closed atomic.Bool

	// retiring holds every generation a Replace swapped out whose background drain has not yet
	// finished, each with the channel that drain closes when it is done. Close waits on them
	// after draining the active set, so a firing queued before a reload still runs before the
	// root exits. Guarded by swapMu; once closed is set no entry is added, only removed.
	retiring map[*hookSet]chan struct{}

	// reportMu makes Options.Report a single-caller-at-a-time seam: several workers can fail at
	// the same instant, and a Driver's notifier should not have to grow its own lock.
	reportMu sync.Mutex

	closeOnce sync.Once
	closeErr  error
}

// hookSet is one generation of active entries: the workers that run them, the matcher built over
// exactly their subscribed events, and the context every job of theirs runs under. A Replace
// builds a whole new generation rather than editing this one, so Emit never sees a half-swapped
// list and the old generation's cancellation cannot reach the new one's jobs.
type hookSet struct {
	matcher *matcher
	workers []*worker
	ctx     context.Context
	cancel  context.CancelFunc

	// mu pairs with Runner.active: fanOut holds it shared across its sends, drainSet holds it
	// exclusively while it sets closed and closes the queues. A firing that loaded this set
	// before a swap therefore either lands before the queues close or sees closed and is
	// counted as dropped — it never sends on a closed channel. The write side is held for the
	// close calls alone, microseconds, so Emit's never-blocks contract holds in substance.
	mu     sync.RWMutex
	closed bool
}

// worker is one active entry and its queue. lastFailure is touched only by the worker's own
// goroutine; the counters are touched from Emit's goroutine as well and are therefore atomic.
type worker struct {
	hook   domain.Reaction
	events map[Event]bool
	queue  chan domain.SeamPayload
	done   chan struct{}

	dropped      atomic.Int64
	dropReported atomic.Bool

	// lastFailure is the failure line most recently reported for this Reaction, cleared by a
	// success. It is how a Reaction that fails every single Turn reports once rather than forever.
	lastFailure string
}

// New builds a Runner over the given Reaction list. The list is reduced to the ones ACTIVE at this
// root — a Reaction whose `workspace:` resolves to a different directory is simply not here — and
// one worker goroutine is started per survivor. A Runner with no active Reaction is a legitimate,
// cheap result: Emit then forwards and does nothing else.
//
// The list is taken AS VALIDATED: the Runner does not re-run ValidateAll. Every entry's rules are
// answered once, by the caller that built the list — the config layer's mapping for a `reactions:`
// file (which runs ValidateAll over the observe lane), an embedder's own check at the facade door
// (apogee.NewReactionRunner) — so a root that skipped that check is handing over an unchecked list.
//
// It fails when a workspace path cannot be resolved, or when a Reaction would have to run with no
// Options.Exec to run it.
func New(list []domain.Reaction, o Options) (*Runner, error) {
	workspace, err := scope.Resolve(o.Workspace)
	if err != nil {
		return nil, err
	}
	r := &Runner{
		inner:      o.Inner,
		workspace:  workspace,
		report:     o.Report,
		exec:       o.Exec,
		now:        o.Now,
		unattended: o.Unattended,
		retiring:   make(map[*hookSet]chan struct{}),
	}
	if r.now == nil {
		r.now = time.Now
	}
	if o.Schedule != nil {
		schedule := *o.Schedule
		r.schedule = &schedule
	}
	set, err := r.buildSet(list)
	if err != nil {
		return nil, err
	}
	r.active.Store(set)
	return r, nil
}

// Emit forwards the Event to the decorated sink and then fires whatever Reactions it produced. The
// forward comes FIRST and unconditionally: a Reaction that panicked the matcher would otherwise be
// able to swallow the Driver's own stream, and the decoration is meant to be invisible.
//
// It returns without matching at all when no Reaction is active — the ordinary case for a user who
// configured none — so an unhooked run pays the denied tally's type switch and one atomic load per
// Event and nothing more. The tally runs first, whatever is active, so a Replace that arms an
// exchange-finished entry mid-Exchange still reports the denials made before it.
//
// Two firings are finished here rather than in the matcher, because each needs a fact no single
// Event carries: exchange-finished takes the Exchange's denied count, and an Unattended root drops
// approval-requested. Both are read at Emit time, so they hold across a Replace.
func (r *Runner) Emit(e domain.Event) {
	if r.inner != nil {
		r.inner.Emit(e)
	}
	denied, exchangeEnded := r.tallyDenied(e)
	set := r.active.Load()
	if set == nil || len(set.workers) == 0 {
		return
	}
	firings := set.matcher.match(e)
	if len(firings) == 0 {
		return
	}
	// One reading of the clock per Event: two Reactions fired by the same event report the same
	// instant, which is what a human correlating two notifications expects.
	now := r.now().Format(time.RFC3339Nano)
	for _, f := range firings {
		if r.unattended && f.Event == ApprovalRequested {
			continue
		}
		if f.Event == ExchangeFinished && exchangeEnded {
			count := denied
			f.Payload.Denied = &count
		}
		r.fanOut(set, f, now, nil, r.noteDrop)
	}
}

// tallyDenied keeps the denied count for the exchange-finished payload: it counts e when e is an
// Approval decided with deny, at any depth, and on a Depth-0 Turn boundary that is not a plain
// turn-complete — an Exchange that closed, a cancel, or a status the engine left unset — it reads
// the count and resets it, reporting exchangeEnded. Resetting on every such boundary, and not only
// on a closed Exchange, keeps a cancelled Exchange's denials from leaking into the next one's.
//
// A background workflow's denial made while no foreground Exchange is open is counted toward the
// next Exchange to close, since the boundary is the only place the count is read.
func (r *Runner) tallyDenied(e domain.Event) (denied int, exchangeEnded bool) {
	switch ev := e.(type) {
	case domain.ApprovalEvent:
		if ev.Phase == domain.ApprovalDecided && ev.Decision == domain.ApprovalDeny {
			r.denied.Add(1)
		}
	case domain.TurnEvent:
		if ev.Depth == 0 && ev.Status != domain.StatusTurnComplete {
			return int(r.denied.Swap(0)), true
		}
	}
	return 0, false
}

// SessionStarted fires the session-started entries for one top-level Session boundary, with start
// on the payload (domain.ObserveRunner's session-boundary door). It is no Event, so it is not
// matched: it builds its own firing (sessionStartedFiring) and fans it out to the entries that
// subscribe to the notice, and an active set with none pays one map lookup.
//
// It is enqueue-only, because the boundaries that call it run on the Bubble Tea Update goroutine:
// nothing is forwarded to the decorated sink, and a full queue drops the firing SILENTLY
// (countDrop) rather than reporting it here — a report on the caller's goroutine would reach the
// Driver's notifier, which on the TUI waits for that same Update loop. The drop still counts
// toward the total the drain states.
func (r *Runner) SessionStarted(start domain.SessionStart) {
	set := r.active.Load()
	if set == nil || len(set.workers) == 0 || !set.matcher.wants(domain.MomentSessionStarted) {
		return
	}
	r.fanOut(set, sessionStartedFiring(start), r.now().Format(time.RFC3339Nano), nil, countDrop)
}

// SessionStartedFor is SessionStarted narrowed to the entries ids names (domain.ObserveRunner's
// newly-armed door): the top-level Agent calls it when a live swap armed session-started entries
// after the boundary was announced and before the session's first user message, so only those
// entries fire, each once, with the boundary's start. An id the active set runs no subscribing
// worker for — an entry scoped to another workspace, or one a later swap already retired — fires
// nothing. It is enqueue-only exactly as SessionStarted is: no forward, no report, a silent count
// on a full queue.
func (r *Runner) SessionStartedFor(start domain.SessionStart, ids []string) {
	if len(ids) == 0 {
		return
	}
	set := r.active.Load()
	if set == nil || len(set.workers) == 0 || !set.matcher.wants(domain.MomentSessionStarted) {
		return
	}
	targets := make(map[string]bool, len(ids))
	for _, id := range ids {
		targets[id] = true
	}
	r.fanOut(set, sessionStartedFiring(start), r.now().Format(time.RFC3339Nano), targets, countDrop)
}

// CompactionFinished fires the compaction-finished entries for one fold that ran on the top-level
// Agent, with fold and turn on the payload (domain.ObserveRunner's fold door). Like SessionStarted
// it is no Event, so it builds its own firing (compactionFinishedFiring) and fans it out to the
// entries that subscribe to the notice; an active set with none pays one map lookup. It is
// enqueue-only for the same reason: `/compact` folds on the Bubble Tea Update goroutine, so
// nothing is forwarded and a full queue drops the firing silently (countDrop).
func (r *Runner) CompactionFinished(fold domain.CompactionFold, turn int) {
	set := r.active.Load()
	if set == nil || len(set.workers) == 0 || !set.matcher.wants(domain.MomentCompactionFinished) {
		return
	}
	r.fanOut(set, compactionFinishedFiring(fold, turn), r.now().Format(time.RFC3339Nano), nil, countDrop)
}

// fanOut hands one firing to every worker subscribing to its event — or, when targets is non-nil,
// to only those of them whose Reaction id it holds — stamping the identity fields only the Runner
// knows. The send is non-blocking by construction: a full queue drops the NEWEST
// firing, because the older ones are already the ones a script is working through, and hands its
// worker to drop — noteDrop for an Emit, countDrop for a door that must not report.
//
// It runs under the set's read lock: the atomic pointer told Emit which generation this is, the
// lock tells fanOut whether that generation's queues are still open. A set a drain has already
// closed takes the firing as a counted drop — silently, because the queue was never full and a
// reload must not announce one; the total still reaches the drain's final drop line.
func (r *Runner) fanOut(set *hookSet, f firing, now string, targets map[string]bool, drop func(*worker)) {
	set.mu.RLock()
	defer set.mu.RUnlock()
	if set.closed {
		for _, w := range set.workers {
			if w.takes(f.Event, targets) {
				w.dropped.Add(1)
			}
		}
		return
	}
	for _, w := range set.workers {
		if !w.takes(f.Event, targets) {
			continue
		}
		payload := f.Payload
		payload.Reaction = w.hook.ID
		payload.Time = now
		payload.Workspace = r.workspace
		if r.schedule != nil {
			schedule := *r.schedule
			payload.Schedule = &schedule
		}
		select {
		case w.queue <- payload:
		default:
			drop(w)
		}
	}
}

// takes reports whether w is handed a firing of e: it subscribes to e and, when targets is non-nil,
// targets names it.
func (w *worker) takes(e Event, targets map[string]bool) bool {
	return w.events[e] && (targets == nil || targets[w.hook.ID])
}

// countDrop counts a dropped firing without reporting it: the total reaches the drain's final drop
// line (reportDrops), off the goroutine that dropped it.
func countDrop(w *worker) {
	w.dropped.Add(1)
}

// noteDrop counts a dropped firing and reports the FIRST one for this Reaction. Only the first: a
// Reaction that is being outrun drops in bursts, and one line per dropped event would bury the
// failure it is a symptom of. The total is reported once more when the set is drained.
func (r *Runner) noteDrop(w *worker) {
	w.dropped.Add(1)
	if w.dropReported.CompareAndSwap(false, true) {
		r.emitReport(fmt.Sprintf("reaction %s: dropped 1 event (queue full)", w.hook.ID))
	}
}

// Replace swaps the active Reaction list — the config file changed under a live session — and
// drains the previous generation in the BACKGROUND, so a reload never blocks the goroutine that
// noticed the change. The new list is re-filtered by workspace exactly as New's was — and, like
// New's, taken as validated: the caller that built it answered its entries' rules once, and the
// live-swap door (Agent.SetReactions) refuses a Generation the engine will not arm BEFORE its
// observe lane reaches here — and a failure leaves the running set untouched: a broken edit to
// `reactions:` costs the user nothing.
//
// The previous generation finishes what it already holds (its in-flight job and its queue) under
// CloseGrace — the grace a root gives its Runner at close — then stops. The drain is registered
// in retiring before it starts, so a Close that lands while it runs waits for it too. Firings the
// old matcher was still correlating — a write whose tool result has not arrived — are forgotten,
// because the new generation starts with a clean correlation map; a reload is a rare,
// human-initiated event and the alternative would be to read one generation's map from another
// generation's goroutine.
func (r *Runner) Replace(list []domain.Reaction) error {
	r.swapMu.Lock()
	defer r.swapMu.Unlock()
	if r.closed.Load() {
		return errors.New("reactions: the runner is closed and cannot take a new reaction list")
	}
	set, err := r.buildSet(list)
	if err != nil {
		return err
	}
	previous := r.active.Swap(set)
	if previous != nil {
		drained := make(chan struct{})
		r.retiring[previous] = drained
		go r.retire(previous, drained)
	}
	return nil
}

// retire is a swapped-out generation's background drain: it drains the set under CloseGrace,
// then takes the set off retiring and closes drained, which is what a waiting Close watches.
func (r *Runner) retire(set *hookSet, drained chan struct{}) {
	defer close(drained)
	ctx, cancel := context.WithTimeout(context.Background(), CloseGrace)
	defer cancel()
	_ = r.drainSet(set, ctx)
	r.swapMu.Lock()
	delete(r.retiring, set)
	r.swapMu.Unlock()
}

// Close stops intake, waits for every worker to finish what it holds until ctx expires, then
// cancels whatever is still running. "Every worker" includes the generations a Replace swapped out
// and is still draining in the background: a firing queued before a reload is held by one of
// them, and a root that exits without it loses the firing. It is idempotent — whoever gets there
// first closes the Runner, and a later caller gets the same answer — and it reports each
// Reaction's drop total on the way out, which is the only place the full count is ever stated.
//
// It returns ctx's error, wrapped, when a Reaction was still running at the deadline: the run is
// over either way, but a root that wants to say "a reaction was killed" needs to be told.
func (r *Runner) Close(ctx context.Context) error {
	r.closeOnce.Do(func() {
		r.swapMu.Lock()
		r.closed.Store(true)
		// An empty generation stops intake without disturbing an Emit already in flight: it
		// loads a set and finds no workers, exactly as an unhooked run does.
		previous := r.active.Swap(&hookSet{})
		// With closed set, no Replace can add to retiring, so this snapshot is every drain
		// still outstanding.
		retiring := make(map[*hookSet]chan struct{}, len(r.retiring))
		maps.Copy(retiring, r.retiring)
		r.swapMu.Unlock()
		if previous != nil {
			r.closeErr = r.drainSet(previous, ctx)
		}
		if err := awaitRetired(retiring, ctx); r.closeErr == nil {
			r.closeErr = err
		}
	})
	return r.closeErr
}

// awaitRetired waits for each retiring generation's background drain until ctx expires, then
// cancels the generations still running, as drainSet does for the active one; their own drains
// then finish on their own.
func awaitRetired(retiring map[*hookSet]chan struct{}, ctx context.Context) error {
	var expired bool
	for set, drained := range retiring {
		select {
		case <-drained:
		case <-ctx.Done():
			expired = true
			set.cancel()
		}
	}
	if expired {
		return gaveUpWaiting(ctx)
	}
	return nil
}

// gaveUpWaiting is Close's answer when a Reaction was still running at its deadline.
func gaveUpWaiting(ctx context.Context) error {
	return fmt.Errorf("reactions: gave up waiting for a reaction to finish, cancelling it: %w", ctx.Err())
}

// buildSet reduces the list to the Reactions active at this root and starts a worker for each.
func (r *Runner) buildSet(list []domain.Reaction) (*hookSet, error) {
	active, err := scope.ActiveAt(list, r.workspace)
	if err != nil {
		return nil, err
	}
	if len(active) > 0 && r.exec == nil {
		return nil, fmt.Errorf(
			"reactions: %d reaction(s) are active here but no executor was supplied to run them",
			len(active))
	}

	ctx, cancel := context.WithCancel(context.Background())
	set := &hookSet{
		matcher: newMatcher(SubscribedEvents(active)),
		workers: make([]*worker, 0, len(active)),
		ctx:     ctx,
		cancel:  cancel,
	}
	for _, entry := range active {
		w := &worker{
			hook:   entry,
			events: eventSet(entry.On),
			queue:  make(chan domain.SeamPayload, queueDepth),
			done:   make(chan struct{}),
		}
		set.workers = append(set.workers, w)
		go r.serve(set, w)
	}
	return set, nil
}

// serve is one Reaction's worker: it runs the Reaction's firings in the order they were queued and
// exits once the queue is closed AND emptied, so a drained generation still finishes what it holds.
func (r *Runner) serve(set *hookSet, w *worker) {
	defer close(w.done)
	for payload := range w.queue {
		r.runOne(set, w, payload)
	}
}

// runOne runs one firing under the Reaction's own timeout and reports a failure the Driver has not
// already been told about.
func (r *Runner) runOne(set *hookSet, w *worker, payload domain.SeamPayload) {
	ctx, cancel := context.WithTimeout(set.ctx, w.hook.Timeout)
	defer cancel()

	err := r.exec.Run(ctx, w.hook, payload)
	if err == nil {
		w.lastFailure = ""
		return
	}
	if set.ctx.Err() != nil {
		// The generation was cancelled out from under this job — by a Close past its grace or a
		// reload's drain. That is our own doing, not the Reaction's, and reporting it would put a
		// failure line on every shutdown that killed a slow script.
		return
	}
	line := fmt.Sprintf("reaction %s (%s): %v", w.hook.ID, payload.Event, err)
	if line == w.lastFailure {
		return
	}
	w.lastFailure = line
	r.emitReport(line)
}

// drainSet closes every queue, waits for the workers until ctx expires, then cancels what is
// still running and states each Reaction's drop total. The queues are closed under the set's
// write lock, after the closed bit is set, so an Emit still fanning out against this generation
// cannot send into the close (see hookSet.mu); the wait itself runs unlocked.
func (r *Runner) drainSet(set *hookSet, ctx context.Context) error {
	set.mu.Lock()
	set.closed = true
	for _, w := range set.workers {
		close(w.queue)
	}
	set.mu.Unlock()
	var expired bool
	for _, w := range set.workers {
		select {
		case <-w.done:
		case <-ctx.Done():
			expired = true
		}
	}
	set.cancel()
	r.reportDrops(set)
	if expired {
		return gaveUpWaiting(ctx)
	}
	return nil
}

// reportDrops states the final count for every Reaction that lost a firing.
func (r *Runner) reportDrops(set *hookSet) {
	for _, w := range set.workers {
		if dropped := w.dropped.Load(); dropped > 0 {
			r.emitReport(fmt.Sprintf("reaction %s: dropped %d events", w.hook.ID, dropped))
		}
	}
}

// emitReport hands one line to the Driver's reporter, one caller at a time.
func (r *Runner) emitReport(line string) {
	if r.report == nil {
		return
	}
	r.reportMu.Lock()
	defer r.reportMu.Unlock()
	r.report(line)
}

// eventSet indexes one entry's events for the per-firing membership test.
func eventSet(events []Event) map[Event]bool {
	set := make(map[Event]bool, len(events))
	for _, e := range events {
		set[e] = true
	}
	return set
}
