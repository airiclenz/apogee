package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/subprocess"
)

// The tracked-file mutation floor: git-status snapshots taken around every subprocess
// tool call so the tool result can NAME the workspace files the command changed. It is
// a structural floor in the ADR 0006 class — always on, in every mode including Bypass,
// never a Reaction, no gating and no config key — because a subprocess that silently
// clobbers a tracked file is exactly the failure the 2026-08-22 incident showed the
// model cannot be trusted to notice on its own. The floor observes and reports; it
// never blocks (that is confinement's job, ADR 0012).
//
// A snapshot is a per-path content identity, not the porcelain text: every dirty or untracked
// path `git status --porcelain -uall -z` names, with its status code and an identity read off
// the file itself. Diffing whole porcelain lines missed a file that was already modified and got
// rewritten (its " M" line is the same before and after) and a new file inside an untracked
// directory (plain --porcelain collapses the directory to one unchanged "?? dir/" line).
//
// Robustness contract (binding): each snapshot's git run carries treeSnapshotBackstop (30 s) and
// executes in the workspace root; on ANY git error or expiry the check is skipped for that call.
// A git error skips silently. An expiry — the status run's own backstop fired, the call's ctx still
// live — is said once per session, across every Agent of the tree (a domain.ErrorEvent from
// "workspace-check", which never fails the call), and after treeSnapshotExpiryLimit expiries the
// check is off for the session (treeSnapshotExpiries; ADR 0056 amendment 2026-11-28). The work-tree probe ahead of the first snapshots has its own treeProbeTimeout (30 s)
// and is retried after a failure that is no answer, a bounded number of times (active; ADR 0056
// amendment 2026-11-03). The floor must never break a tool call, nor slow its success path
// beyond that probe and the two snapshots, each bounded by treeSnapshotBackstop: a status listing past
// subprocess.MaxSubprocessOutputBytes skips the check, and the content hashing holds a per-file
// cap and a whole-snapshot byte budget inside that same backstop, falling back past them to the
// file's Lstat identity (type, size, modification time) rather than reading on. Only regular
// files are read, through security.SafeOpen (non-blocking open, no escape from the repository);
// a symlink's identity is its target string, so a link to /dev/zero is never opened. Since
// 2026-08-26 the floor's git goes through the hardened git funnel (gitexec.Host, the runner
// the git tools spawn through) rather than a bare exec, so its own git is fenced, hardened,
// environment-scrubbed and torn down exactly as a git TOOL's git is.

// treeSnapshotBackstop bounds each snapshot's git status run, and each whole snapshot — its status
// run plus its content hashing — so a wedged or enormous repository can never stall a tool call
// behind its own bookkeeping without end. It is a backstop, not a budget: a cold or loaded
// single-board box running status over a large tree may take seconds and must still get its
// warning, so the ceiling only reaps a git that is not answering. A package var so a test can
// shorten it; production never writes it.
var treeSnapshotBackstop = 30 * time.Second

// treeSnapshotExpiryLimit is how many snapshots of one session may expire before the check is off
// for the rest of the session, so a git that never answers stops costing every subprocess call two
// backstops — the snapshot's counterpart of treeProbeTransientLimit.
const treeSnapshotExpiryLimit = 3

// treeProbeTimeout bounds one run of the work-tree probe — its rev-parse plus the funnel's
// command-config check ahead of it. It is the floor's one budget sized for a cold or loaded box
// rather than for a call's bookkeeping, because a "no" from it can latch for the Agent's life,
// where a slow snapshot only skips one call.
const treeProbeTimeout = 30 * time.Second

// treeProbeTransientLimit is how many consecutive probe runs may end with no answer — a timeout,
// a wedged drain, a cancelled ctx, an incomplete command-config check — before the probe latches
// "not a work tree" for the Agent's life, so a git that never answers stops costing every call a
// treeProbeTimeout.
const treeProbeTransientLimit = 3

// treeMutationWarningCap is the most paths one warning line names; the remainder is
// folded into an "… and N more" tail so a mass-write cannot balloon the result.
const treeMutationWarningCap = 10

// treeHashFileCap is the largest file the floor content-hashes; a bigger one is identified by
// its Lstat identity alone, so one huge dirty artefact cannot eat the snapshot's budget.
const treeHashFileCap = 2 << 20

// treeHashBudgetBytes is the most file content one snapshot hashes in total; the paths past it
// fall back to their Lstat identity, so a tree with many dirty files stays a bounded read.
const treeHashBudgetBytes = 32 << 20

// treeIdentityAbsent is the Lstat identity of a path git names that is not on disk (a deletion).
const treeIdentityAbsent = "absent"

// treeIdentityDirectory is the content identity of a directory git names whole (a nested
// repository); its entries are that repository's business, so only a type change registers.
const treeIdentityDirectory = "dir"

// errTreeStatusTooLarge is the capped status sink's refusal past its limit: the listing is
// incomplete, so the snapshot cannot be trusted and the check is skipped.
var errTreeStatusTooLarge = errors.New("apogee: tree snapshot: status listing exceeds the output cap")

// errTreeStatusExpired is the status run's report that its own backstop fired — git gave no
// complete answer while the call's ctx was still live — which is the one failure the floor counts
// as an expiry (treeSnapshotExpiries) rather than skipping silently.
var errTreeStatusExpired = errors.New("apogee: tree snapshot: git status did not answer within the backstop")

// treeSnapshotExpiries is one session tree's record of snapshots that expired: how many, and
// whether the skip has been said. Every Agent of the tree holds the same instance (sharedHandles),
// because each builds its own treeSnapshotter — a delegate's expiries must count toward, and be
// said once with, its parent's. It lives outside the snapshotter so a snapshotter rebuilt over
// another git host keeps the session's count. Nil-safe: a nil record never latches and never says
// anything.
type treeSnapshotExpiries struct {
	mu        sync.Mutex
	count     int  // snapshots of the session that expired
	announced bool // whether the skip has been said to the user
}

// off reports whether treeSnapshotExpiryLimit snapshots have expired, which turns the check off
// for the rest of the session.
func (e *treeSnapshotExpiries) off() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.count >= treeSnapshotExpiryLimit
}

// note counts one expired snapshot and reports whether this is the session's first, which is the
// one the skip is said for.
func (e *treeSnapshotExpiries) note() (announce bool) {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.count++
	if e.announced {
		return false
	}
	e.announced = true
	return true
}

// treeSnapshotSkipText is the user-facing sentence for a session's first expired snapshot.
func treeSnapshotSkipText() string {
	return fmt.Sprintf("workspace-change check skipped: git status did not answer in %d s",
		int(treeSnapshotBackstop.Round(time.Second)/time.Second))
}

// gitToolsState is the session's git-tools decision under `git-tools-need-repo` (gitToolsLatch).
type gitToolsState int32

const (
	gitToolsUndecided gitToolsState = iota // no decision yet; the menu offers the git tools
	gitToolsKept                           // the probe gave any answer but "no repository"; the tools stay
	gitToolsOmitted                        // the probe answered gitexec.NoRepository; the tools leave the menu
)

// gitToolsLatch is one session's answer to "does the git family leave the menu?" under
// `git-tools-need-repo` (Generation.GitToolsNeedRepoOn). It is its own latched fact rather than a
// read of treeSnapshotter's probe: that probe latches treeProbeNone for an unavailable git, an
// Unknown answer and too many unanswered runs alike, where only gitexec.NoRepository may take the
// tools away — every other answer keeps them.
//
// The root Agent decides (Agent.decideGitTools) on its run goroutine before a request is armed, or
// in ContextCost, which forces the decision so it never counts tools the first request omits; a
// decision once latched holds until a session boundary clears it (ClearContext, RestoreSession), so
// the menu never moves mid-session. Every Agent of the tree holds the same instance (sharedHandles):
// a delegate and a background host read the session's decision and probe nothing themselves.
//
// The state is an atomic, so toolMenu — read on a Driver's goroutine through ContextEstimate —
// never waits on the probe; decideMu only serialises the probe itself. Nil-safe: a nil latch is
// undecided and decides nothing.
type gitToolsLatch struct {
	decideMu sync.Mutex   // serialises decide's one probe; a reader never takes it
	state    atomic.Int32 // a gitToolsState
}

// omitted reports whether the session decided the git tools leave the menu.
func (l *gitToolsLatch) omitted() bool {
	return l != nil && gitToolsState(l.state.Load()) == gitToolsOmitted
}

// decide latches the decision when none is latched yet: the work-tree probe at root through host,
// under treeProbeTimeout as the tree floor's probe runs, omits the tools on gitexec.NoRepository and
// keeps them on any other answer — a work tree, a refused repository, an unavailable git, an
// unanswered or cancelled run, or no root to ask about. The answer latches whatever it is, since
// the decision is made once per session.
func (l *gitToolsLatch) decide(ctx context.Context, host gitexec.Host, root string) {
	if l == nil {
		return
	}
	l.decideMu.Lock()
	defer l.decideMu.Unlock()
	if gitToolsState(l.state.Load()) != gitToolsUndecided {
		return
	}
	decision := gitToolsKept
	if root != "" {
		runCtx, cancel := context.WithTimeout(ctx, treeProbeTimeout)
		defer cancel()
		if host.StateAt(runCtx, root, nil, treeProbeTimeout).Kind == gitexec.NoRepository {
			decision = gitToolsOmitted
		}
	}
	l.state.Store(int32(decision))
}

// clear forgets the decision at a session boundary, so the next request decides afresh.
func (l *gitToolsLatch) clear() {
	if l == nil {
		return
	}
	l.state.Store(int32(gitToolsUndecided))
}

// treeSnapshotter owns the floor's state for one Agent: the workspace root and the probed
// answer to "is this root a git work tree?". The probe runs on the first subprocess call rather
// than in the constructor, so construction — including every sub-agent spawn — never pays a git
// invocation, and it runs again on a later call only while no run has yet given a definitive
// answer (active). A session with `git-tools-need-repo` on is the one exception to "never before
// the first subprocess call": its root runs a probe of its own ahead of the first request
// (gitToolsLatch) — still none at construction, and still none at a sub-agent spawn.
type treeSnapshotter struct {
	root string       // the workspace root snapshots run in; "" disables the floor
	host gitexec.Host // the git runner every snapshot goes through; a test passes a fake

	probeMu   sync.Mutex     // guards probe, transient and toplevel's one write
	probe     treeProbeState // the probe's answer so far; treeProbeUnknown until a run latches one
	transient int            // consecutive probe runs that ended with no answer
	toplevel  string         // the repository's top directory, which porcelain paths are relative to
}

// treeProbeState is the work-tree probe's answer for one Agent.
type treeProbeState int

const (
	treeProbeUnknown  treeProbeState = iota // no run has answered yet; the next call probes
	treeProbeWorkTree                       // the root is a git work tree; the floor applies
	treeProbeNone                           // not a work tree, no usable git, or too many unanswered runs
	treeProbeRefused                        // the repository's command config is refused; off as treeProbeNone is
)

// treeSnapshot is one pre- or post-call picture of the work tree: every path the status listing
// names, keyed by its repository-relative path. A path absent from the map was clean.
type treeSnapshot map[string]pathIdentity

// pathIdentity is what one listed path looked like when the snapshot was taken.
type pathIdentity struct {
	status string // the porcelain XY status code
	stat   string // the Lstat identity: file type, size and modification time, or treeIdentityAbsent
	digest string // the content identity; "" when the file was not hashed (cap, budget, not regular)
}

// sameAs reports whether two identities of one path describe unchanged content: the same status,
// and the same digest when both sides hashed it, else the same Lstat identity. Falling back to
// the Lstat identity whenever either side lacks a digest keeps a path that crossed the budget
// line between the two snapshots from reading as changed.
func (p pathIdentity) sameAs(other pathIdentity) bool {
	if p.status != other.status {
		return false
	}
	if p.digest != "" && other.digest != "" {
		return p.digest == other.digest
	}
	return p.stat == other.stat
}

// newTreeSnapshotter builds the floor for one workspace root, running its git through host
// (gitexec.OS() in production). An empty root yields a permanently inactive snapshotter — an
// Agent with no workspace has no tree to watch.
func newTreeSnapshotter(workspaceRoot string, host gitexec.Host) *treeSnapshotter {
	return &treeSnapshotter{root: workspaceRoot, host: host}
}

// active reports whether the floor applies at all: a workspace root is set and it is a
// git work tree. A definitive answer latches for the Agent's life — a repo created or deleted
// mid-session is picked up at the next Agent, not the next call: a work tree, or "no" for a git
// that exited non-zero (not a work tree), is absent or is fenced (a planted git), and a "no" of
// its own kind (treeProbeRefused) for a git that refused the repository's command config. A run that gave no answer — it timed out, wedged its drain, was
// cancelled with the call, or its command-config check did not complete — latches nothing, so the
// next subprocess call probes again, until treeProbeTransientLimit such runs in a row latch "no".
// The same probe learns the repository's top directory, since status paths are relative to it
// rather than to a workspace root that sits below it. Concurrent calls wait on the one probe run.
// Nil-safe: a nil snapshotter is an inactive floor, never an error.
func (t *treeSnapshotter) active(ctx context.Context) bool {
	if t == nil || t.root == "" {
		return false
	}
	t.probeMu.Lock()
	defer t.probeMu.Unlock()
	if t.probe == treeProbeUnknown {
		t.runProbe(ctx)
	}
	return t.probe == treeProbeWorkTree
}

// runProbe runs the work-tree probe once under treeProbeTimeout and records its outcome from
// gitexec's RepoState: a latched answer, or one more unanswered run — an Incomplete state, or an
// Unknown one once the run's ctx is done (the call's cancelled Turn, or the probe's own deadline).
// A refused repository latches treeProbeRefused; everything else that is not a work tree — git
// absent or fenced, not a repo, a probe that could not be launched — latches treeProbeNone. None
// of them is ever a failed tool call. The caller holds probeMu.
//
// It asks the gitexec.Host (StateAt), the hardened git funnel, not a bare exec: the
// floor fires around EVERY subprocess tool call in EVERY mode, so its own git is the most
// frequently spawned program apogee runs and must carry the same hardening as a git tool's —
// the exec fence on the resolved binary, core.hooksPath=, GIT_CONFIG_NOSYSTEM, the allowlisted
// workspace-scoped environment (apogee's API key never reaches it), the repo-local
// command-config refusal (every repo-local key whose value is a program git executes, a merge
// driver aside — that one is neutralised on every call instead) and the
// §2.4 process-tree teardown. The status listing takes the same Host's streaming RunTo
// (statusListing), whose guarantees are Run's.
//
// ctx is the call's, so a cancelled Turn ends the run; the probe's timeout stays the outer bound
// as well as the funnel's, since a ctx that is never cancelled must still not let one wedged git
// hold a tool result.
func (t *treeSnapshotter) runProbe(ctx context.Context) {
	runCtx, cancel := context.WithTimeout(ctx, treeProbeTimeout)
	defer cancel()
	state := t.host.StateAt(runCtx, t.root, nil, treeProbeTimeout)
	switch state.Kind {
	case gitexec.WorkTree:
		t.toplevel = state.TopLevel
		t.probe = treeProbeWorkTree
	case gitexec.Refused:
		t.probe = treeProbeRefused
	case gitexec.Incomplete:
		t.noteUnansweredProbe()
	case gitexec.Unknown:
		if runCtx.Err() != nil {
			t.noteUnansweredProbe()
			return
		}
		t.probe = treeProbeNone
	default:
		t.probe = treeProbeNone
	}
}

// noteUnansweredProbe counts one probe run that gave no answer and latches the floor off at
// treeProbeTransientLimit of them in a row. The caller holds probeMu.
func (t *treeSnapshotter) noteUnansweredProbe() {
	t.transient++
	if t.transient >= treeProbeTransientLimit {
		t.probe = treeProbeNone
	}
}

// beforeCall takes the pre-call snapshot. ok=false means the floor is off for this call —
// not a repo, or git failed, expired or overran the output cap — and the caller must skip
// the post-call half too: without a trustworthy "before" there is nothing to diff. expired
// reports that the snapshot's backstop fired, for the caller to count (treeSnapshotExpiries).
func (t *treeSnapshotter) beforeCall(ctx context.Context) (snapshot treeSnapshot, ok, expired bool) {
	if !t.active(ctx) {
		return nil, false, false
	}
	return t.snapshot(ctx)
}

// mutationWarning takes the post-call snapshot and renders the warning line, or ""
// when no listed path changed — or when the post-call snapshot failed, the skip half of the
// robustness contract. expired reports that the snapshot's backstop fired, as beforeCall's does.
func (t *treeSnapshotter) mutationWarning(ctx context.Context, before treeSnapshot) (warning string, expired bool) {
	after, ok, expired := t.snapshot(ctx)
	if !ok {
		return "", expired
	}
	paths := treeSnapshotDiffPaths(before, after)
	if len(paths) == 0 {
		return "", false
	}
	return renderMutationWarning(paths), false
}

// snapshot lists the dirty and untracked paths and identifies each, the whole of it inside one
// treeSnapshotBackstop. ok=false is any git failure or an overrun listing; expired says the
// failure was the status run's own backstop (errTreeStatusExpired), never a cancel, an overrun or
// a git error.
func (t *treeSnapshotter) snapshot(ctx context.Context) (snap treeSnapshot, ok, expired bool) {
	deadline := time.Now().Add(treeSnapshotBackstop)
	listing, err := t.statusListing(ctx)
	if err != nil {
		return nil, false, errors.Is(err, errTreeStatusExpired)
	}
	budget := &treeHashBudget{ctx: ctx, deadline: deadline, remaining: treeHashBudgetBytes}
	snap = make(treeSnapshot)
	for _, entry := range parsePorcelainZ(listing) {
		stat, digest := t.identifyPath(entry.path, budget)
		snap[entry.path] = pathIdentity{status: entry.status, stat: stat, digest: digest}
	}
	return snap, true, false
}

// statusListing runs the NUL-separated status listing with every untracked file named
// individually (-uall), streamed into a sink that refuses output past
// subprocess.MaxSubprocessOutputBytes: a truncated listing would silently drop paths, so an
// overrun is one more failure that skips the check. A run that gave no complete answer while the
// call's ctx is live — the backstop's ctx deadline, or the funnel's own timeout under the same
// value (gitexec.ErrIncomplete) — is errTreeStatusExpired; a cancelled call is the call's own
// error, never an expiry.
func (t *treeSnapshotter) statusListing(ctx context.Context) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, treeSnapshotBackstop)
	defer cancel()
	sink := &cappedSink{limit: subprocess.MaxSubprocessOutputBytes}
	err := t.host.RunTo(runCtx, t.root, nil, treeSnapshotBackstop, sink, "status", "--porcelain", "-uall", "-z")
	if sink.overran {
		return "", errTreeStatusTooLarge
	}
	if err != nil {
		if ctx.Err() == nil && (runCtx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, gitexec.ErrIncomplete)) {
			return "", fmt.Errorf("%w: %w", errTreeStatusExpired, err)
		}
		return "", err
	}
	return sink.buf.String(), nil
}

// identifyPath reads one listed path's Lstat identity and, where it can within budget, its
// content identity: a regular file's SHA-256, a symlink's target string, a directory's type.
// A path that is gone is treeIdentityAbsent with no digest; any other kind (a FIFO, a device)
// keeps its Lstat identity alone and is never opened.
func (t *treeSnapshotter) identifyPath(path string, budget *treeHashBudget) (stat, digest string) {
	full := filepath.Join(t.toplevel, filepath.FromSlash(path))
	info, err := os.Lstat(full)
	if err != nil {
		return treeIdentityAbsent, ""
	}
	stat = fmt.Sprintf("%v|%d|%d", info.Mode().Type(), info.Size(), info.ModTime().UnixNano())
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return stat, ""
		}
		return stat, "link:" + target
	case info.IsDir():
		return stat, treeIdentityDirectory
	case info.Mode().IsRegular():
		return stat, t.hashRegularFile(full, info.Size(), budget)
	}
	return stat, ""
}

// hashRegularFile returns the SHA-256 of one regular file, or "" when it is over
// treeHashFileCap, the snapshot's budget or deadline is spent, or it cannot be read. It opens
// through security.SafeOpen — non-blocking, so a file swapped for a FIFO since the Lstat cannot
// wedge the call, and fenced to the repository — and reads at most the cap either way.
func (t *treeSnapshotter) hashRegularFile(full string, size int64, budget *treeHashBudget) string {
	if size > treeHashFileCap || !budget.take(size) {
		return ""
	}
	f, err := security.SafeOpen(t.toplevel, full)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	hash := sha256.New()
	read, err := io.Copy(hash, io.LimitReader(f, treeHashFileCap+1))
	if err != nil || read > treeHashFileCap {
		return ""
	}
	return string(hash.Sum(nil))
}

// treeHashBudget is one snapshot's allowance for content hashing: a byte budget and the
// snapshot's deadline. Both only ever shrink, so a spent budget stays spent for the snapshot.
type treeHashBudget struct {
	ctx       context.Context // the call's ctx; a cancelled Turn stops the hashing too
	deadline  time.Time       // the snapshot's treeSnapshotBackstop bound
	remaining int64           // file bytes still allowed to be hashed
}

// take reserves size bytes of the budget, or reports false — leaving the budget untouched —
// when the bytes, the deadline or the ctx has run out.
func (b *treeHashBudget) take(size int64) bool {
	if b.ctx.Err() != nil || !time.Now().Before(b.deadline) || size > b.remaining {
		return false
	}
	b.remaining -= size
	return true
}

// cappedSink collects a child's standard output up to limit bytes and refuses the write that
// would cross it, which stops the copy and fails the run; overran records that it happened, so
// the caller skips whatever the run's own error says.
type cappedSink struct {
	buf     bytes.Buffer
	limit   int
	overran bool
}

// Write appends p, or refuses it whole with errTreeStatusTooLarge when it would cross the limit.
func (c *cappedSink) Write(p []byte) (int, error) {
	if c.buf.Len()+len(p) > c.limit {
		c.overran = true
		return 0, errTreeStatusTooLarge
	}
	return c.buf.Write(p)
}

// porcelainEntry is one record of a `git status --porcelain -z` listing.
type porcelainEntry struct {
	status string // the XY status code
	path   string // the repository-relative path; a rename's or copy's destination
}

// parsePorcelainZ splits a NUL-separated porcelain v1 listing into its entries. A record is
// "XY <path>"; a rename or copy (R or C in either column) is followed by one more field, its
// source path, which is consumed and dropped — the destination is the path that names the
// change. A malformed record is dropped.
func parsePorcelainZ(listing string) []porcelainEntry {
	fields := strings.Split(listing, "\x00")
	var entries []porcelainEntry
	for i := 0; i < len(fields); i++ {
		record := fields[i]
		if len(record) < 4 || record[2] != ' ' {
			continue
		}
		status := record[:2]
		if strings.ContainsAny(status, "RC") {
			i++
		}
		entries = append(entries, porcelainEntry{status: status, path: record[3:]})
	}
	return entries
}

// treeSnapshotDiffPaths names every path whose identity differs between two snapshots: a path
// listed in only one of them (newly dirty, newly untracked, cleaned or removed) and a path listed
// in both whose status or content changed. The floor reports "this call touched these", not a
// semantic diff. Sorted so the warning is deterministic.
func treeSnapshotDiffPaths(before, after treeSnapshot) []string {
	var paths []string
	for path, now := range after {
		if was, listed := before[path]; !listed || !was.sameAs(now) {
			paths = append(paths, path)
		}
	}
	for path := range before {
		if _, listed := after[path]; !listed {
			paths = append(paths, path)
		}
	}
	sort.Strings(paths)
	return paths
}

// renderMutationWarning renders the one warning line appended to the tool result,
// listing at most treeMutationWarningCap paths with an "… and N more" tail beyond it.
func renderMutationWarning(paths []string) string {
	listed := paths
	var tail string
	if len(paths) > treeMutationWarningCap {
		listed = paths[:treeMutationWarningCap]
		tail = fmt.Sprintf(" … and %d more", len(paths)-treeMutationWarningCap)
	}
	return "[warning: this command changed workspace files: " + strings.Join(listed, ", ") + tail + "]"
}

// appendTreeMutationWarning appends a non-empty warning line to the result's content —
// success and error results alike, because a failed command may still have written
// before it failed (the incident's exact shape). A "" warning appends nothing.
func appendTreeMutationWarning(result *domain.ToolResult, warning string) {
	if warning == "" {
		return
	}
	if result.Content != "" && !strings.HasSuffix(result.Content, "\n") {
		result.Content += "\n"
	}
	result.Content += warning
}
