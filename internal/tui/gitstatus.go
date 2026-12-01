package tui

import (
	"context"
	"errors"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/gitstatus"
)

// GitStatusHost is the seam the footer's git segment reads the workspace's git state through. The
// renderer owns only WHEN a read runs; HOW git is run — the hardened runner, the no-prompt
// environment, the refused-repository rule — is the host's, which is why this package imports
// neither internal/gitexec nor internal/subprocess. cmd/apogee backs it; nil in [Options.GitStatus]
// is unwired, and an unwired TUI arms no chain and runs no git (ADR 0054).
//
// Both calls block, and both run off the Update loop on a Cmd goroutine under the program context,
// so a shutdown cancels a call still in flight.
type GitStatusHost interface {
	// Status reads root's git state. inside is false, with a nil error, where root is no work
	// tree. Where the host refuses the repository it is false with a [GitRefusedError] carrying
	// the refusal sentence, so a refusal never reads as "no repository". Any other non-nil error
	// means no trustworthy answer this time, and the snapshot and inside carry nothing.
	Status(ctx context.Context, root string) (snap gitstatus.Snapshot, inside bool, err error)
	// Fetch updates root's remote-tracking refs, so the next Status sees new upstream commits.
	Fetch(ctx context.Context, root string) error
}

// GitRefusedError is the error [GitStatusHost.Status] returns where the host refused the
// repository — its own config names a program git would execute — so no read ran. Sentence is the
// host's refusal sentence, verbatim; it stands while the repository's config does, unlike a probe
// that could not complete, which is an ordinary error the next read asks again. A plain string, so
// the Model can keep it (ADR 0011).
type GitRefusedError struct {
	Sentence string
}

// Error returns the refusal sentence.
func (e GitRefusedError) Error() string { return e.Sentence }

// gitStatusCadence is the status chain's cadence: how long after a read LANDS the next one runs,
// unless the read itself was slow ([gitStatusWait]).
const gitStatusCadence = 5 * time.Second

// gitStatusSlowFactor stretches the wait after a slow read: the chain waits at least this many
// times as long as the read took, so a large repository on a loaded box spends at most a fifth of
// its time in `git status` rather than running it back to back.
const gitStatusSlowFactor = 4

// gitStatusBackoff is the wait after a read that found no work tree, was refused or failed. None is
// worth the 5 s cadence: a workspace that is no repository rarely becomes one, a refused one stays
// refused until its config changes, and a failing git (a wedged lock, a probe that timed out on a
// slow box) only gets more load from being asked again. A Turn
// end still re-reads at once, so a `git init` the model ran shows up when its Turn ends.
const gitStatusBackoff = time.Minute

// gitFetchCadence is the fetch chain's cadence: how long after a fetch lands the next one runs.
const gitFetchCadence = 5 * time.Minute

// gitSlot is the git state of the workspace a session view is bound to, as the last status read
// left it: part of the view's binding ([viewBinding].git), so it is swapped with the view. The own
// session's view holds the host workspace's, a watch's view the watched workspace's, and while a
// watch runs the parked view keeps the host's last read for esc. [Model.keepGitSnapshot] is its one
// writer. Plain values only — the snapshot with its entry lists dropped — so it copies safely with
// the Model (ADR 0011).
type gitSlot struct {
	// snap is the workspace's last good snapshot; meaningful only when hasSnap. Its entry lists
	// are nil.
	snap gitstatus.Snapshot
	// hasSnap reports that the workspace was inside a work tree at the last good read. A read
	// that failed for any reason but a refusal keeps it (and snap); a read that found no work tree
	// or was refused clears it.
	hasSnap bool
	// refusal is the refusal sentence ([GitRefusedError]) from the last read that was refused; ""
	// while none is recorded. A refused read records it, a good read or one that found no work tree
	// clears it, and any other failed read keeps it, as it keeps snap.
	refusal string
}

// gitState is the Model's state of the two chains that keep the view's git slot ([gitSlot])
// current — the host's own, not the view's, so no swap moves it. It holds plain values only, so it
// copies safely with the Model (ADR 0011).
//
// The status chain is ONE live generation, like the heartbeat's: a read is issued, its landing
// folds the snapshot and arms the next read one wait later, so two reads never overlap. A Turn end
// asks for a read now: while the chain waits on its tick that opens a fresh generation (retiring
// the pending tick), and while a read is in flight it only marks the chain dirty, so the landing
// issues exactly one follow-up read instead of the tick. The fetch chain is a second, independent
// generation, live only while `ui.git-fetch` is on, the snapshot names an upstream and no watch is
// active.
//
// The one status chain reads the root the session view is bound to ([Model.gitRoot],
// [viewBinding]) — the host's own workspace, or the WATCHED session's while a watch is active:
// entering and leaving the watch each open a fresh generation at the new root
// ([Model.retargetGit]), so a read or tick of the other root is inert on arrival, a landing read at
// a root the view is no longer bound to stores nothing ([Model.foldGitStatus]), and a read folds
// into the git slot of the view in place ([viewBinding].git): a watched read into the watch's view,
// leaving the parked view's slot — the host's — exactly as the last host read left it. No second
// chain runs beside it.
type gitState struct {
	// notedRefusal is the last refusal sentence a host read posted its one note for
	// ([Model.noteGitRefusal]); "" until one has. A refused landing whose sentence matches it posts
	// nothing, so a refusal that stands is noted once rather than every backoff.
	notedRefusal string

	// gen is the status chain's live generation; a Msg carrying any other one is inert. 0 means
	// no chain (the host is unwired).
	gen int
	// inFlight reports that a status read of the live generation has been issued and has not
	// landed. newModel sets it for the read Init issues. Every site that sets it does so only
	// beside a non-nil [Model.gitStatusCmd]: a watch of an unknown workspace issues no read, so the
	// chain is never left waiting on one.
	inFlight bool
	// dirty reports that a refresh was asked for while a read was in flight: the landing issues
	// one more read at once instead of arming the tick.
	dirty bool

	// fetchGen is the fetch chain's live generation; a fetch Msg carrying any other one is inert.
	fetchGen int
	// fetchLive reports that a fetch chain is running: a fetch in flight or its tick pending. A
	// chain is armed only while none is, so two fetches never run at once.
	fetchLive bool
	// fetchInFlight reports that the chain's fetch has been issued and has not landed — the half
	// of fetchLive a footer git action waits out, so the user's own fetch, pull or push never runs
	// beside the background one ([Model.startGitAction]).
	fetchInFlight bool

	// action is the footer git action running now, or waiting for the background fetch to land
	// first (gitactions.go); gitActionNone while none is. It is set and cleared with holdGitAction.
	action gitAction
	// actionWaits reports that action has not been issued yet: it waits for the in-flight
	// background fetch, whose landing issues it ([Model.foldGitFetch]).
	actionWaits bool
	// branch is the local branch a switch checks out, chosen in the branch picker; empty while
	// the switch's first step — the branch listing — runs ([Model.startGitBranches]). It is
	// cleared with action.
	branch string
}

// gitStatusMsg carries one landed status read into the Update loop, stamped with the generation
// that issued it, the root it read and how long the read took.
type gitStatusMsg struct {
	gen     int
	root    string
	snap    gitstatus.Snapshot
	inside  bool
	err     error
	elapsed time.Duration
}

// gitStatusTickMsg fires the status chain's next read, one wait after the last one landed.
type gitStatusTickMsg struct{ gen int }

// gitFetchMsg carries one landed fetch into the Update loop.
type gitFetchMsg struct {
	gen int
	err error
}

// gitFetchTickMsg fires the fetch chain's next fetch, one interval after the last one landed.
type gitFetchTickMsg struct{ gen int }

// gitWired reports whether the footer's git poll runs at all: a host is wired and there is a
// workspace to read.
func (m Model) gitWired() bool {
	return m.opts.GitStatus != nil && m.opts.Workspace != ""
}

// gitRoot is the root the status chain reads: the workspace the session view is bound to
// ([viewBinding]) — the host's own, or the watched session's while a watch is active — and false
// when that workspace is unknown, so no read runs at all. The fetch chain never reads it: it fetches
// the host workspace only, and only while no watch is active ([Model.gitFetchWanted]).
func (m Model) gitRoot() (root string, ok bool) {
	return m.binding.workspace, m.binding.workspace != ""
}

// gitSnapshot is the footer's reading of the workspace's git state, from the git slot of the view in
// place ([viewBinding].git): the last good snapshot, and false when there is none to show
// (unwired, not yet landed, not inside a work tree, or refused).
func (m Model) gitSnapshot() (gitstatus.Snapshot, bool) {
	return m.binding.git.snap, m.binding.git.hasSnap
}

// gitStatusCmd runs one status read off the Update loop and reports it stamped with the CURRENT
// generation, at [Model.gitRoot]. Like [Model.beatCmd] it captures the program context and the
// seam by value, and it CONTINUES a chain: the caller marks the read in flight on the Model it
// returns, and only when this is non-nil — it is nil unwired and while watching an unknown
// workspace.
func (m Model) gitStatusCmd() tea.Cmd {
	if !m.gitWired() {
		return nil
	}
	root, ok := m.gitRoot()
	if !ok {
		return nil
	}
	host, ctx, gen := m.opts.GitStatus, m.parent, m.git.gen
	return func() tea.Msg {
		start := time.Now()
		snap, inside, err := host.Status(ctx, root)
		return gitStatusMsg{gen: gen, root: root, snap: snap, inside: inside, err: err, elapsed: time.Since(start)}
	}
}

// refreshGit asks for a status read now — at a Turn end, or after a fetch landed. While the chain
// waits on its tick it opens a FRESH generation and issues the read, which retires the pending tick
// (the [Model.armBeat] shape); while a read is in flight it only marks the chain dirty, so the
// landing issues the one follow-up. Unwired, it does nothing.
//
// It takes a pointer because the generation bump must land on the Model the caller returns: every
// caller refreshes in a statement of its own (ADR 0011, [Model.armBeat]).
func (m *Model) refreshGit() tea.Cmd {
	if !m.gitWired() {
		return nil
	}
	if m.git.inFlight {
		m.git.dirty = true
		return nil
	}
	m.git.gen++
	read := m.gitStatusCmd()
	m.git.inFlight = read != nil
	return read
}

// retargetGit moves the status chain to the root [Model.gitRoot] answers now — called once a watch
// has been entered or left, which is what changes that root. It opens a fresh generation whatever
// the chain was doing, so a read still in flight at the old root and a pending tick are both inert
// on arrival, drops a dirty mark that belonged to the old root, and issues the first read at the
// new one. Unwired, or watching an unknown workspace, it issues nothing and leaves the chain idle.
//
// It takes a pointer for the reason [Model.refreshGit] does.
func (m *Model) retargetGit() tea.Cmd {
	if !m.gitWired() {
		return nil
	}
	m.git.gen++
	m.git.dirty = false
	read := m.gitStatusCmd()
	m.git.inFlight = read != nil
	return read
}

// gitAfterTurn is the Turn-end refresh laid over a fold's result: the fold that ended a Turn (a
// snapshotted Turn, a cancel, a loop error) runs, then the git state is asked for again, so the
// footer shows what the Turn's edits did without waiting out the cadence.
//
// Only the session's own Turns count. A delegate's Turns end inside the parent's Exchange, whose
// own Turn end re-reads after them, and a background workflow's Turns emit none of these Msgs —
// their edits reach the footer on the next tick.
//
// The side panel's disk re-check of its changed files rides the same Turn end
// ([Model.recheckPanelDisk]), wired or not: it reads no git state.
func gitAfterTurn(next tea.Model, cmd tea.Cmd) (tea.Model, tea.Cmd) {
	m := next.(Model)
	refresh := m.refreshGit()
	recheck := m.recheckPanelDisk()
	return m, tea.Batch(cmd, refresh, recheck)
}

// gitStatusWait is how long the chain waits after a read before the next: the interval, stretched
// to [gitStatusSlowFactor] times a slow read's own duration.
func gitStatusWait(interval, elapsed time.Duration) time.Duration {
	return max(interval, gitStatusSlowFactor*elapsed)
}

// gitStatusInterval is the status chain's cadence: [Options.GitStatusInterval] when the host states
// one, [gitStatusCadence] otherwise. The backoff after a miss is not shortened by it.
func (m Model) gitStatusInterval() time.Duration {
	if m.opts.GitStatusInterval > 0 {
		return m.opts.GitStatusInterval
	}
	return gitStatusCadence
}

// gitFetchInterval is the fetch chain's cadence: [Options.GitFetchInterval] when the host states
// one, [gitFetchCadence] otherwise.
func (m Model) gitFetchInterval() time.Duration {
	if m.opts.GitFetchInterval > 0 {
		return m.opts.GitFetchInterval
	}
	return gitFetchCadence
}

// foldGitStatus folds one landed read and re-arms the chain from HERE, so reads never overlap. The
// snapshot and the refusal sentence land in the git slot of the view bound to the root it was read
// at ([Model.keepGitSnapshot]). A refused read ([GitRefusedError]) clears the snapshot and records
// its sentence; any other failed read keeps the last snapshot and the recorded sentence — a
// timed-out read on a slow box is no reason to blank the segment — and a read that found no work
// tree clears both. A refused read of the host workspace also posts the refusal's one note
// ([Model.noteGitRefusal]). All three wait out [gitStatusBackoff] rather than the cadence. A Turn
// end that arrived meanwhile turns the wait into one read at once.
//
// A landing read at a root the view is no longer bound to stores nothing: an owner's fold during a
// watch ([Model.foldForOwner]) reads the host root on the live generation, and its landing folds
// under the watched binding. It issues one read of the current root at once instead — none while
// that root is unknown, which leaves the chain idle.
func (m Model) foldGitStatus(msg gitStatusMsg) (tea.Model, tea.Cmd) {
	if !m.gitWired() || msg.gen != m.git.gen {
		return m, nil
	}
	m.git.inFlight = false
	if root, _ := m.gitRoot(); msg.root != root {
		m.git.dirty = false
		read := m.gitStatusCmd()
		m.git.inFlight = read != nil
		return m, read
	}
	wait := gitStatusWait(m.gitStatusInterval(), msg.elapsed)
	var refused GitRefusedError
	switch {
	case errors.As(msg.err, &refused):
		m.keepGitSnapshot(gitstatus.Snapshot{}, false, refused.Sentence)
		m.noteGitRefusal(refused.Sentence)
		wait = max(gitStatusBackoff, wait)
	case msg.err != nil:
		wait = max(gitStatusBackoff, wait)
	case !msg.inside:
		m.keepGitSnapshot(gitstatus.Snapshot{}, false, "")
		wait = max(gitStatusBackoff, wait)
	default:
		m.keepGitSnapshot(countsOnly(msg.snap), true, "")
	}
	fetch := m.armGitFetch()
	if m.git.dirty {
		m.git.dirty = false
		read := m.gitStatusCmd()
		m.git.inFlight = read != nil
		return m, tea.Batch(read, fetch)
	}
	gen := m.git.gen
	tick := tea.Tick(wait, func(time.Time) tea.Msg { return gitStatusTickMsg{gen: gen} })
	return m, tea.Batch(tick, fetch)
}

// foldGitStatusTick issues the live chain's next read; a tick from a retired chain is inert. The
// side panel's disk re-check runs on the same cadence ([Model.recheckPanelDisk]), except during a
// watch: the view then holds the watched session's panel, while a re-check's reply folds into the
// owner's (watchRouteOf), so the owner's Turn ends alone re-check until the watch ends.
func (m Model) foldGitStatusTick(msg gitStatusTickMsg) (tea.Model, tea.Cmd) {
	if !m.gitWired() || msg.gen != m.git.gen || m.git.inFlight {
		return m, nil
	}
	read := m.gitStatusCmd()
	m.git.inFlight = read != nil
	if m.watch.isActive {
		return m, read
	}
	recheck := m.recheckPanelDisk()
	return m, tea.Batch(read, recheck)
}

// keepGitSnapshot stores a landed read's snapshot and refusal sentence ("" for none) in the git slot
// of the view in place ([viewBinding].git), which is the view bound to the root it was read at: the
// watch's view while a watch is active, the own session's otherwise. The generation bump at each
// watch boundary ([Model.retargetGit]) is what guarantees a read lands only while its root is
// current.
func (m *Model) keepGitSnapshot(snap gitstatus.Snapshot, inside bool, refusal string) {
	m.binding.git = gitSlot{snap: snap, hasSnap: inside, refusal: refusal}
}

// The words a refused repository ([GitRefusedError]) is stated in beside its own sentence.
const (
	// gitRefusedLabel is the footer's git segment while the shown root's slot holds a refusal
	// ([Model.footerGitSegment]), painted in the footer's error tone.
	gitRefusedLabel = "git refused"
	// gitRefusedAdvice follows the refusal sentence in the one note a new refusal posts
	// ([Model.noteGitRefusal]): the sentence names the key, this says what the human can do.
	gitRefusedAdvice = " Move the key to your global git config if you trust it."
)

// noteGitRefusal posts one routine note — the host's refusal sentence, then [gitRefusedAdvice] —
// the first time a read of the host workspace lands a sentence other than the last one noted, so
// the footer's `git refused` marker is explained once rather than on every backoff. A refusal of a
// watched workspace posts nothing: the marker states it, and the note would read as apogee's own
// repository.
func (m *Model) noteGitRefusal(sentence string) {
	if m.watch.isActive || sentence == m.git.notedRefusal {
		return
	}
	m.git.notedRefusal = sentence
	m.note(kindGitRefusal, contactEvent, sentence+gitRefusedAdvice)
}

// countsOnly drops a snapshot's entry lists: the footer reads counts and branch fields, and the
// Model keeps plain values (ADR 0011).
func countsOnly(s gitstatus.Snapshot) gitstatus.Snapshot {
	s.StagedEntries, s.UnstagedEntries, s.UntrackedEntries = nil, nil, nil
	return s
}

// gitFetchWanted reports whether the fetch chain should run: `ui.git-fetch` is on, the engine holds
// allow a fetch ([engineHolds.canFetchGit]: no watch is active), and the last good snapshot in the
// view's git slot ([viewBinding].git) — the host's, since no watch is active — names an upstream to
// fetch from. The watch reads another workspace's status and fetches nothing, so a chain running at
// entry retires at its next step, and the host read on leaving arms it again.
func (m Model) gitFetchWanted() bool {
	return m.gitWired() && m.opts.UI.GitFetch && m.engineHolds().canFetchGit() &&
		m.binding.git.hasSnap && m.binding.git.snap.Upstream != ""
}

// armGitFetch opens the fetch chain when it is wanted and none runs, and issues its first fetch at
// once. It is called where the wanted state can turn true — a landed read, the pref switched on —
// and does nothing while a chain runs, so there is never more than one. A chain whose reason went
// away retires itself at its next step ([Model.foldGitFetch], [Model.foldGitFetchTick]); a fetch
// already in flight finishes rather than being cut off, and no further one runs.
//
// It takes a pointer for the reason [Model.refreshGit] does.
func (m *Model) armGitFetch() tea.Cmd {
	if m.git.fetchLive || !m.gitFetchWanted() {
		return nil
	}
	m.git.fetchGen++
	m.git.fetchLive = true
	m.git.fetchInFlight = true
	return m.gitFetchCmd()
}

// gitFetchCmd runs one fetch of the host workspace off the Update loop, stamped with the current
// fetch generation.
func (m Model) gitFetchCmd() tea.Cmd {
	host, ctx, root, gen := m.opts.GitStatus, m.parent, m.opts.Workspace, m.git.fetchGen
	return func() tea.Msg {
		return gitFetchMsg{gen: gen, err: host.Fetch(ctx, root)}
	}
}

// foldGitFetch folds one landed fetch. A fetch that succeeded asks for a status read, so `↓` shows
// what it brought; a failed one (no network, a refused repository) changes nothing on screen. A
// footer git action that was waiting for this fetch to land is issued now. The chain then waits its
// interval, or retires when the pref went off or the upstream went away.
func (m Model) foldGitFetch(msg gitFetchMsg) (tea.Model, tea.Cmd) {
	if !m.gitWired() || msg.gen != m.git.fetchGen || !m.git.fetchLive {
		return m, nil
	}
	m.git.fetchInFlight = false
	var refresh tea.Cmd
	if msg.err == nil {
		refresh = m.refreshGit()
	}
	action := m.issueWaitingGitAction()
	if !m.gitFetchWanted() {
		m.git.fetchLive = false
		return m, tea.Batch(refresh, action)
	}
	gen := m.git.fetchGen
	tick := tea.Tick(m.gitFetchInterval(), func(time.Time) tea.Msg { return gitFetchTickMsg{gen: gen} })
	return m, tea.Batch(refresh, tick, action)
}

// foldGitFetchTick issues the fetch chain's next fetch, or retires the chain when its reason went
// away while it waited. A tick from a retired chain is inert. While a footer git action holds the
// workspace (holdGitAction) it issues no fetch and waits one more interval instead: the action is
// git on the same repository, and a fetch, pull or sync refreshes the remote-tracking refs itself.
func (m Model) foldGitFetchTick(msg gitFetchTickMsg) (tea.Model, tea.Cmd) {
	if !m.gitWired() || msg.gen != m.git.fetchGen || !m.git.fetchLive {
		return m, nil
	}
	if !m.gitFetchWanted() {
		m.git.fetchLive = false
		return m, nil
	}
	if m.holds.has(holdGitAction) {
		gen := m.git.fetchGen
		return m, tea.Tick(m.gitFetchInterval(), func(time.Time) tea.Msg { return gitFetchTickMsg{gen: gen} })
	}
	m.git.fetchInFlight = true
	return m, m.gitFetchCmd()
}
