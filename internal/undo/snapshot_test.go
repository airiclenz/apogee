package undo

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/testtime"
)

// ----------------------------------------------------------------------------
// The fake Snapshotter — an in-memory stand-in for internal/snapshot's object store.
// It images the real temp workspace, so the tests exercise the same path arithmetic
// the git-backed store puts the journal through, and it computes real git blob ids so
// the conflict check is the one that will run in production.
// ----------------------------------------------------------------------------

type fakeSnapshotter struct {
	mu        sync.Mutex
	root      string
	trees     map[string]map[string][]byte
	ignore    map[string]bool // rel paths the "add pipeline" leaves out (ADR 0074 decision 12)
	oversize  map[string]bool // rel paths left out for their size and returned as skipped
	fail      error           // when set, every Capture refuses
	failDiff  error           // when set, every Diff refuses
	failBlobs error           // when set, every ListBlobs refuses
	captures  int             // how many times Capture ran, refusals included
}

func newFakeSnapshotter(root string) *fakeSnapshotter {
	return &fakeSnapshotter{
		root:     root,
		trees:    map[string]map[string][]byte{},
		ignore:   map[string]bool{},
		oversize: map[string]bool{},
	}
}

// Capture images every file under the workspace, keyed by its slash-separated relative path,
// and returns the oversize paths it met, sorted, as the ones it left out for their size.
func (f *fakeSnapshotter) Capture(_ context.Context) (string, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.captures++
	if f.fail != nil {
		return "", nil, f.fail
	}
	image := map[string][]byte{}
	var skipped []string
	err := filepath.WalkDir(f.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(f.root, path)
		if err != nil {
			return err
		}
		slashed := filepath.ToSlash(rel)
		if f.ignore[slashed] {
			return nil
		}
		if f.oversize[slashed] {
			skipped = append(skipped, slashed)
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		image[slashed] = data
		return nil
	})
	if err != nil {
		return "", nil, err
	}

	id := fakeTreeID(image)
	f.trees[id] = image
	sort.Strings(skipped)
	return id, skipped, nil
}

func (f *fakeSnapshotter) Diff(_ context.Context, a, b string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.failDiff != nil {
		return nil, f.failDiff
	}
	before, after := f.trees[a], f.trees[b]
	seen := map[string]bool{}
	var changed []string
	for _, side := range []map[string][]byte{before, after} {
		for path := range side {
			if seen[path] {
				continue
			}
			seen[path] = true
			if string(before[path]) != string(after[path]) {
				changed = append(changed, path)
			}
		}
	}
	sort.Strings(changed)
	return changed, nil
}

func (f *fakeSnapshotter) ListBlobs(_ context.Context, tree string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.failBlobs != nil {
		return nil, f.failBlobs
	}
	image, ok := f.trees[tree]
	if !ok {
		return nil, fmt.Errorf("no such tree %q", tree)
	}
	blobs := make(map[string]string, len(image))
	for path, data := range image {
		blobs[path] = blobID(data, 2*sha1.Size)
	}
	return blobs, nil
}

func (f *fakeSnapshotter) Content(tree, path string) ([]byte, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	image, ok := f.trees[tree]
	if !ok {
		return nil, false, fmt.Errorf("no such tree %q", tree)
	}
	data, ok := image[path]
	return data, ok, nil
}

// ----------------------------------------------------------------------------
// The gated Snapshotter — the stand-in that parks a step mid-walk.
// ----------------------------------------------------------------------------

// gatedSnapshotter holds a step open inside the journal's image source. Content is the call
// a walk cannot avoid — it is how a restore gets the bytes it writes — so an ARMED gate
// announces the first one on entered and blocks it on release, which lets a test park a
// revert or a redo in the middle of its filesystem work and ask the journal questions while
// it is there. The gate disarms as it fires, so the rest of the walk runs straight through,
// and [gatedSnapshotter.arm] puts it back for the next step.
type gatedSnapshotter struct {
	*fakeSnapshotter

	gateMu  sync.Mutex
	armed   bool
	entered chan struct{}
	release chan struct{}
}

func newGatedSnapshotter(root string) *gatedSnapshotter {
	return &gatedSnapshotter{fakeSnapshotter: newFakeSnapshotter(root)}
}

// arm makes the next Content call park, and returns the channel that announces it.
func (g *gatedSnapshotter) arm() <-chan struct{} {
	g.gateMu.Lock()
	defer g.gateMu.Unlock()

	g.armed = true
	g.entered = make(chan struct{})
	g.release = make(chan struct{})
	return g.entered
}

// unblock lets a parked call go on. It is idempotent and safe on an unarmed gate, so a test
// can release the step it parked and still hand the same method to t.Cleanup — which is what
// unwinds the goroutines of a test that failed while a step was parked.
func (g *gatedSnapshotter) unblock() {
	g.gateMu.Lock()
	release := g.release
	g.armed, g.release = false, nil
	g.gateMu.Unlock()

	if release != nil {
		close(release)
	}
}

func (g *gatedSnapshotter) Content(tree, path string) ([]byte, bool, error) {
	g.gateMu.Lock()
	armed, entered, release := g.armed, g.entered, g.release
	g.armed = false
	g.gateMu.Unlock()

	if armed {
		close(entered)
		<-release
	}
	return g.fakeSnapshotter.Content(tree, path)
}

// fakeTreeID content-addresses an image, so two captures of an unchanged workspace answer
// the same id — the property item 11's "a pre==post group is not a step" rule reads.
func fakeTreeID(image map[string][]byte) string {
	paths := make([]string, 0, len(image))
	for path := range image {
		paths = append(paths, path)
	}
	sort.Strings(paths)

	sum := sha1.New()
	for _, path := range paths {
		sum.Write(fmt.Appendf(nil, "%s\x00%s\n", path, blobID(image[path], 2*sha1.Size)))
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// ----------------------------------------------------------------------------
// Fixture helpers
// ----------------------------------------------------------------------------

// snapshotJournal returns a journal wired to a fake store over a fresh temp workspace.
func snapshotJournal(t *testing.T) (*Journal, *fakeSnapshotter, string) {
	t.Helper()

	root := t.TempDir()
	snap := newFakeSnapshotter(root)
	return New(WithSnapshotter(snap), WithWorkspace(root)), snap, root
}

// gatedJournal returns a snapshot-backed journal whose image source can park a step
// mid-walk, so a test can hold a revert or a redo open and ask the journal questions while
// its filesystem work is still going on.
func gatedJournal(t *testing.T) (*Journal, *gatedSnapshotter, string) {
	t.Helper()

	root := t.TempDir()
	gate := newGatedSnapshotter(root)
	t.Cleanup(gate.unblock)
	return New(WithSnapshotter(gate), WithWorkspace(root)), gate, root
}

// subprocessWrite changes a file the way a terminal command or an MCP server does: through
// nobody's funnel, so only the tree pair records it.
func subprocessWrite(t *testing.T, root, name, content string) string {
	t.Helper()

	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", name, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("subprocess write %s: %v", name, err)
	}
	return path
}

// exchange runs body between the journal's two capture points, as the loop does.
func exchange(t *testing.T, journal *Journal, body func()) {
	t.Helper()

	journal.BeginGroup()
	if _, err := journal.MarkPre(context.Background()); err != nil {
		t.Fatalf("MarkPre: %v", err)
	}
	body()
	if _, err := journal.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// onlyChange returns the single change a preview holds, failing when there is not exactly one.
func onlyChange(t *testing.T, step Step, ok bool) Change {
	t.Helper()

	if !ok {
		t.Fatal("preview reported nothing to do")
	}
	if len(step.Changes) != 1 {
		t.Fatalf("preview listed %d changes, want exactly one: %+v", len(step.Changes), step.Changes)
	}
	return step.Changes[0]
}

// ----------------------------------------------------------------------------
// Capture points and the shape of a group
// ----------------------------------------------------------------------------

func TestClose_ExchangeThatChangedNothing_LeavesNoStep(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	seedFile(t, root, "notes.md", "unchanged")

	exchange(t, journal, func() {})

	if _, ok := journal.Preview(); ok {
		t.Error("Preview offered a step for an exchange that changed nothing")
	}
}

func TestClose_DroppedEmptyGroup_LeavesTheBoundaryForTheNextWrite(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	seedFile(t, root, "first.md", "before")

	exchange(t, journal, func() { funnelWrite(t, journal, root, "first.md", "after") })
	exchange(t, journal, func() {}) // reached a write-capable call, wrote nothing: dropped again

	funnelWrite(t, journal, root, "second.md", "fresh") // no boundary call of its own

	step, ok := journal.Preview()
	change := onlyChange(t, step, ok)
	if change.Path != filepath.Join(root, "second.md") {
		t.Fatalf("Preview = %+v, want the later write in a group of its own", change)
	}
	if step.Ordinal != 2 {
		t.Errorf("Ordinal = %d, want 2 — the later write joined the earlier exchange's group", step.Ordinal)
	}
}

// A joined exchange is the same undo step as the one before it, whichever of
// the two wrote.
func TestJoinNextGroup_JoinedExchange_IsOneStepWithTheOneBefore(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	path := seedFile(t, root, "notes.md", "before")
	var built string

	exchange(t, journal, func() { funnelWrite(t, journal, root, "notes.md", "first") })
	journal.JoinNextGroup()
	exchange(t, journal, func() {
		funnelWrite(t, journal, root, "notes.md", "second")
		built = subprocessWrite(t, root, "build/out.txt", "made")
	})

	step, ok := journal.Preview()
	if !ok || step.Ordinal != 1 || len(step.Changes) != 2 {
		t.Fatalf("Preview = (%+v, %v), want one step holding both exchanges' two paths", step, ok)
	}
	if _, err := journal.Revert(journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	assertContent(t, path, "before")
	assertAbsent(t, built)
}

func TestJoinNextGroup_AfterAnExchangeThatWroteNothing_TheJoinedOneOpensItsOwnStep(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	exchange(t, journal, func() { funnelWrite(t, journal, root, "earlier.md", "an earlier prompt's") })
	exchange(t, journal, func() {})

	journal.JoinNextGroup()
	exchange(t, journal, func() { funnelWrite(t, journal, root, "later.md", "fresh") })

	step, ok := journal.Preview()
	if change := onlyChange(t, step, ok); change.Path != filepath.Join(root, "later.md") || step.Ordinal != 2 {
		t.Fatalf("Preview = %+v, want the joined write in a step of its own", step)
	}
}

func TestJoinNextGroup_JoinsOneExchangeOnly(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	exchange(t, journal, func() { funnelWrite(t, journal, root, "one.md", "1") })
	journal.JoinNextGroup()
	exchange(t, journal, func() { funnelWrite(t, journal, root, "two.md", "2") })
	exchange(t, journal, func() { funnelWrite(t, journal, root, "three.md", "3") })

	step, ok := journal.Preview()
	if change := onlyChange(t, step, ok); change.Path != filepath.Join(root, "three.md") || step.Ordinal != 2 {
		t.Fatalf("Preview = %+v, want the exchange after the joined one in a step of its own", step)
	}
}

// A joined exchange whose closing snapshot fails must not take the first exchange's step with it:
// what that one's own close recorded still reverts.
func TestJoinNextGroup_ClosingSnapshotFails_KeepsTheStepTheFirstExchangeClosed(t *testing.T) {
	cause := errors.New("git is wedged")
	for _, tt := range []struct {
		name string
		fail func(f *fakeSnapshotter)
	}{
		{name: "the post-image capture", fail: func(f *fakeSnapshotter) { f.fail = cause }},
		{name: "the diff", fail: func(f *fakeSnapshotter) { f.failDiff = cause }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			journal, snap, root := snapshotJournal(t)
			var built string
			exchange(t, journal, func() { built = subprocessWrite(t, root, "out.txt", "made") })

			journal.JoinNextGroup()
			journal.BeginGroup()
			if _, err := journal.MarkPre(context.Background()); err != nil {
				t.Fatalf("MarkPre: %v", err)
			}
			snap.mu.Lock()
			tt.fail(snap)
			snap.mu.Unlock()
			if _, err := journal.Close(context.Background()); !errors.Is(err, ErrSnapshotIncomplete) {
				t.Fatalf("Close returned %v, want ErrSnapshotIncomplete", err)
			}
			snap.mu.Lock()
			snap.fail, snap.failDiff = nil, nil
			snap.mu.Unlock()

			step, ok := journal.Preview()
			if change := onlyChange(t, step, ok); change.Path != built || change.Action != ActionDelete {
				t.Errorf("Preview = %+v, want the first exchange's step kept", change)
			}
		})
	}
}

func TestClose_SubprocessWriteTheFunnelNeverSaw_BecomesADiffScopedStep(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	var written string

	exchange(t, journal, func() { written = subprocessWrite(t, root, "build/out.txt", "made") })

	step, ok := journal.Preview()
	change := onlyChange(t, step, ok)
	if change.Path != written || change.Action != ActionDelete {
		t.Fatalf("Preview = %+v, want a delete of %s", change, written)
	}
	if _, err := journal.Revert(journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	assertAbsent(t, written)
}

func TestRevert_ThreeSnapshotBackedExchanges_WalkBackOneAtATime(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	path := seedFile(t, root, "notes.md", "v0")

	for _, content := range []string{"v1", "v2", "v3"} {
		exchange(t, journal, func() { subprocessWrite(t, root, "notes.md", content) })
	}

	for _, want := range []string{"v2", "v1", "v0"} {
		if _, err := journal.Revert(journal.Generation()); err != nil {
			t.Fatalf("Revert back to %s: %v", want, err)
		}
		assertContent(t, path, want)
	}
	if _, err := journal.Revert(journal.Generation()); !errors.Is(err, ErrNothingToUndo) {
		t.Errorf("fourth Revert = %v, want ErrNothingToUndo", err)
	}
}

func TestRevert_FunnelPathTheDiffOmits_RestoresFromItsPreImage(t *testing.T) {
	journal, snap, root := snapshotJournal(t)
	snap.ignore["secrets.env"] = true // the residue rule: git's add pipeline leaves it out
	path := seedFile(t, root, "secrets.env", "before")

	exchange(t, journal, func() { funnelWrite(t, journal, root, "secrets.env", "after") })

	step, ok := journal.Preview()
	change := onlyChange(t, step, ok)
	if change.Path != path || change.Action != ActionRestore {
		t.Fatalf("Preview = %+v, want a restore of the funnel's own record", change)
	}
	if _, err := journal.Revert(journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	assertContent(t, path, "before")
}

func TestRevert_PathBothCapturePathsSaw_IsRevertedOnce_FromTheFunnelPreImage(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	path := seedFile(t, root, "notes.md", "before")

	exchange(t, journal, func() { funnelWrite(t, journal, root, "notes.md", "after") })

	step, ok := journal.Preview()
	if !ok {
		t.Fatal("Preview reported nothing to undo")
	}
	if len(step.Changes) != 1 {
		t.Fatalf("Preview listed %d changes, want the one funnel entry: %+v", len(step.Changes), step.Changes)
	}
	if _, err := journal.Revert(journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	assertContent(t, path, "before")
}

func TestClose_GroupWhoseCaptureFailed_IsKeptAsAFunnelOnlyStep(t *testing.T) {
	journal, snap, root := snapshotJournal(t)
	snap.fail = errors.New("git is wedged")
	path := seedFile(t, root, "notes.md", "before")

	journal.BeginGroup()
	if _, err := journal.MarkPre(context.Background()); err == nil {
		t.Fatal("MarkPre reported no error although the capture refused")
	}
	funnelWrite(t, journal, root, "notes.md", "after")
	if _, err := journal.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	step, ok := journal.Preview()
	change := onlyChange(t, step, ok)
	if change.Action != ActionRestore {
		t.Fatalf("Preview = %+v, want the funnel-only group to revert as it always did", change)
	}
	if _, err := journal.Revert(journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	assertContent(t, path, "before")
}

// TestClose_SnapshotThatDidNotComplete_MatchesErrSnapshotIncomplete: every step of the closing
// snapshot that can fail — the post-image capture, the diff, a read of either image — returns an
// error that matches ErrSnapshotIncomplete and keeps its cause, so the engine can say the wider
// coverage is lost without losing why.
func TestClose_SnapshotThatDidNotComplete_MatchesErrSnapshotIncomplete(t *testing.T) {
	cause := errors.New("git is wedged")
	for _, tt := range []struct {
		name string
		fail func(f *fakeSnapshotter)
	}{
		{name: "the post-image capture", fail: func(f *fakeSnapshotter) { f.fail = cause }},
		{name: "the diff", fail: func(f *fakeSnapshotter) { f.failDiff = cause }},
		{name: "a read of the images", fail: func(f *fakeSnapshotter) { f.failBlobs = cause }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			journal, snap, root := snapshotJournal(t)
			journal.BeginGroup()
			if _, err := journal.MarkPre(context.Background()); err != nil {
				t.Fatalf("MarkPre: %v", err)
			}
			subprocessWrite(t, root, "one.txt", "first")
			snap.mu.Lock()
			tt.fail(snap)
			snap.mu.Unlock()

			_, err := journal.Close(context.Background())
			if !errors.Is(err, ErrSnapshotIncomplete) {
				t.Errorf("Close returned %v, want it to match ErrSnapshotIncomplete", err)
			}
			if !errors.Is(err, cause) {
				t.Errorf("Close returned %v, want the cause %v kept", err, cause)
			}
		})
	}
}

// TestClose_SaveFailureAfterACompleteSnapshot_DoesNotMatchErrSnapshotIncomplete: a close that
// imaged the exchange whole and only failed to write its index lost no coverage, so its error
// must not read as an incomplete snapshot.
func TestClose_SaveFailureAfterACompleteSnapshot_DoesNotMatchErrSnapshotIncomplete(t *testing.T) {
	root := t.TempDir()
	snap := newFakeSnapshotter(root)
	path := filepath.Join(t.TempDir(), "journal.json")
	if err := os.MkdirAll(filepath.Join(path, "occupied"), 0o755); err != nil {
		t.Fatalf("seed the blocked index path: %v", err)
	}
	journal := New(WithSnapshotter(snap), WithWorkspace(root), WithIndexPath(path))
	journal.BeginGroup()
	if _, err := journal.MarkPre(context.Background()); err != nil {
		t.Fatalf("MarkPre: %v", err)
	}
	subprocessWrite(t, root, "one.txt", "first")

	_, err := journal.Close(context.Background())
	if err == nil {
		t.Fatal("Close reported no error where the index could not be written")
	}
	if errors.Is(err, ErrSnapshotIncomplete) {
		t.Errorf("Close returned %v, which matches ErrSnapshotIncomplete for a save failure", err)
	}
}

// captureCount reads the fake's capture counter under its lock.
func (f *fakeSnapshotter) captureCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.captures
}

func TestMarkPre_AfterAFailedCapture_IsNotRetriedUntilTheNextExchange(t *testing.T) {
	journal, snap, _ := snapshotJournal(t)
	snap.fail = errors.New("git is wedged")

	journal.BeginGroup()
	if _, err := journal.MarkPre(context.Background()); err == nil {
		t.Fatal("MarkPre reported no error although the capture refused")
	}
	if _, err := journal.MarkPre(context.Background()); err != nil {
		t.Errorf("the second MarkPre of the Exchange = %v, want nil: the failure is reported once", err)
	}
	if got := snap.captureCount(); got != 1 {
		t.Fatalf("captures in one Exchange = %d, want 1: a failed capture was retried", got)
	}
	if _, err := journal.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}

	journal.BeginGroup()
	if _, err := journal.MarkPre(context.Background()); err == nil {
		t.Error("the next Exchange's MarkPre reported no error although the capture still refuses")
	}
	if got := snap.captureCount(); got != 2 {
		t.Errorf("captures after a new Exchange = %d, want 2: the next Exchange must try again", got)
	}
}

func TestMarkPre_AfterACancelledCapture_CapturesOnTheNextLiveCall(t *testing.T) {
	journal, snap, _ := snapshotJournal(t)
	snap.fail = context.Canceled
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	journal.BeginGroup()
	if _, err := journal.MarkPre(cancelled); err == nil {
		t.Fatal("MarkPre reported no error although the capture refused")
	}
	snap.mu.Lock()
	snap.fail = nil
	snap.mu.Unlock()

	if _, err := journal.MarkPre(context.Background()); err != nil {
		t.Fatalf("MarkPre on a live ctx: %v", err)
	}
	if got := snap.captureCount(); got != 2 {
		t.Fatalf("captures = %d, want 2: a cancelled capture left the Exchange funnel-only", got)
	}
	journal.mu.Lock()
	pre := journal.groups[len(journal.groups)-1].pre
	journal.mu.Unlock()
	if pre == "" {
		t.Error("the live MarkPre took no pre-image")
	}
}

func TestMarkPre_SkippedPath_IsReturnedOnceOnTheSameJournal(t *testing.T) {
	journal, snap, root := snapshotJournal(t)
	subprocessWrite(t, root, "big.bin", "too big to keep")
	snap.oversize["big.bin"] = true

	journal.BeginGroup()
	skipped, err := journal.MarkPre(context.Background())
	if err != nil {
		t.Fatalf("MarkPre: %v", err)
	}
	if !slices.Equal(skipped, []string{"big.bin"}) {
		t.Fatalf("the first MarkPre's skipped paths = %q, want [big.bin]", skipped)
	}
	skipped, err = journal.Close(context.Background())
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	if len(skipped) != 0 {
		t.Errorf("Close's skipped paths = %q, want none: big.bin was already returned", skipped)
	}

	journal.BeginGroup()
	skipped, err = journal.MarkPre(context.Background())
	if err != nil {
		t.Fatalf("the next Exchange's MarkPre: %v", err)
	}
	if len(skipped) != 0 {
		t.Errorf("the next Exchange's skipped paths = %q, want none: big.bin was already returned", skipped)
	}
}

func TestMarkPre_SkippedPath_IsReturnedAgainOnAFreshJournal(t *testing.T) {
	journal, snap, root := snapshotJournal(t)
	subprocessWrite(t, root, "big.bin", "too big to keep")
	snap.oversize["big.bin"] = true

	journal.BeginGroup()
	if _, err := journal.MarkPre(context.Background()); err != nil {
		t.Fatalf("MarkPre: %v", err)
	}

	fresh := New(WithSnapshotter(snap), WithWorkspace(root))
	fresh.BeginGroup()
	skipped, err := fresh.MarkPre(context.Background())
	if err != nil {
		t.Fatalf("the fresh journal's MarkPre: %v", err)
	}
	if !slices.Equal(skipped, []string{"big.bin"}) {
		t.Errorf("the fresh journal's skipped paths = %q, want [big.bin]: the told set is per journal", skipped)
	}
}

func TestMarkPre_CancelledCapture_ReturnsNoSkippedPathsAndMarksNoneTold(t *testing.T) {
	journal, snap, root := snapshotJournal(t)
	subprocessWrite(t, root, "big.bin", "too big to keep")
	snap.oversize["big.bin"] = true
	snap.fail = context.Canceled
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	journal.BeginGroup()
	skipped, err := journal.MarkPre(cancelled)
	if err == nil {
		t.Fatal("MarkPre reported no error although the capture refused")
	}
	if len(skipped) != 0 {
		t.Errorf("the cancelled MarkPre's skipped paths = %q, want none", skipped)
	}

	snap.mu.Lock()
	snap.fail = nil
	snap.mu.Unlock()
	skipped, err = journal.MarkPre(context.Background())
	if err != nil {
		t.Fatalf("MarkPre on a live ctx: %v", err)
	}
	if !slices.Equal(skipped, []string{"big.bin"}) {
		t.Errorf("the live MarkPre's skipped paths = %q, want [big.bin]: the cancelled capture marked it told", skipped)
	}
}

func TestClose_PathFirstSkippedAtClose_IsReturnedByThatCloseOnce(t *testing.T) {
	journal, snap, root := snapshotJournal(t)
	subprocessWrite(t, root, "grown.bin", "small at first")

	journal.BeginGroup()
	skipped, err := journal.MarkPre(context.Background())
	if err != nil {
		t.Fatalf("MarkPre: %v", err)
	}
	if len(skipped) != 0 {
		t.Fatalf("MarkPre's skipped paths = %q, want none before the file grew", skipped)
	}

	subprocessWrite(t, root, "grown.bin", "grown past the bound")
	snap.mu.Lock()
	snap.oversize["grown.bin"] = true
	snap.mu.Unlock()
	skipped, err = journal.Close(context.Background())
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !slices.Equal(skipped, []string{"grown.bin"}) {
		t.Fatalf("Close's skipped paths = %q, want [grown.bin]", skipped)
	}

	journal.BeginGroup()
	skipped, err = journal.MarkPre(context.Background())
	if err != nil {
		t.Fatalf("the next Exchange's MarkPre: %v", err)
	}
	if len(skipped) != 0 {
		t.Errorf("the next Exchange's skipped paths = %q, want none: Close already returned grown.bin", skipped)
	}
}

func TestRevert_DiffPathEditedAfterTheAgentWroteIt_IsSkippedWithTheReason(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	var written string

	exchange(t, journal, func() { written = subprocessWrite(t, root, "out.txt", "agent") })
	subprocessWrite(t, root, "out.txt", "the human's own edit")

	step, ok := journal.Preview()
	change := onlyChange(t, step, ok)
	if change.Action != ActionSkip || change.Reason != "changed since the agent wrote it" {
		t.Fatalf("Preview = %+v, want a skip naming the human's edit", change)
	}
	if _, err := journal.Revert(journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	assertContent(t, written, "the human's own edit")
}

// ----------------------------------------------------------------------------
// The redo stack
// ----------------------------------------------------------------------------

func TestRedo_ReappliesThePostImageOfTheRevertedExchange(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	path := seedFile(t, root, "notes.md", "before")

	exchange(t, journal, func() { subprocessWrite(t, root, "notes.md", "after") })
	if _, err := journal.Revert(journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	assertContent(t, path, "before")

	step, ok := journal.RedoPreview()
	change := onlyChange(t, step, ok)
	if change.Path != path || change.Action != ActionRestore {
		t.Fatalf("RedoPreview = %+v, want a restore of the agent's own bytes", change)
	}
	if _, err := journal.Redo(step.Generation); err != nil {
		t.Fatalf("Redo: %v", err)
	}
	assertContent(t, path, "after")

	if _, ok := journal.Preview(); !ok {
		t.Error("the redone group did not return to the undo stack")
	}
}

func TestRedo_PathEditedAfterTheUndo_IsSkippedWithTheReason(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	path := seedFile(t, root, "notes.md", "before")

	exchange(t, journal, func() { subprocessWrite(t, root, "notes.md", "after") })
	if _, err := journal.Revert(journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	subprocessWrite(t, root, "notes.md", "the human's own edit")

	step, ok := journal.RedoPreview()
	change := onlyChange(t, step, ok)
	if change.Action != ActionSkip || change.Reason != "changed since the undo restored it" {
		t.Fatalf("RedoPreview = %+v, want a skip naming the edit made since the undo", change)
	}
	if _, err := journal.Redo(step.Generation); err != nil {
		t.Fatalf("Redo: %v", err)
	}
	assertContent(t, path, "the human's own edit")
}

func TestRedo_StaleGenerationOrEmptyStack_IsRefused(t *testing.T) {
	journal, _, root := snapshotJournal(t)
	seedFile(t, root, "notes.md", "before")

	if _, err := journal.Redo(0); !errors.Is(err, ErrNothingToRedo) {
		t.Fatalf("Redo on an empty stack = %v, want ErrNothingToRedo", err)
	}

	exchange(t, journal, func() { subprocessWrite(t, root, "notes.md", "after") })
	if _, err := journal.Revert(journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}
	step, ok := journal.RedoPreview()
	if !ok {
		t.Fatal("RedoPreview reported nothing to redo")
	}

	if _, err := journal.Redo(step.Generation + 1); !errors.Is(err, ErrStaleGeneration) {
		t.Fatalf("Redo with a stale stamp = %v, want ErrStaleGeneration", err)
	}
	if _, ok := journal.RedoPreview(); !ok {
		t.Error("the refused Redo consumed the step anyway")
	}
}

func TestRedo_MaterialisedGroupClearsTheStack_BareBeginGroupDoesNot(t *testing.T) {
	t.Run("a bare BeginGroup leaves the stack", func(t *testing.T) {
		journal, _, root := snapshotJournal(t)
		seedFile(t, root, "notes.md", "before")
		exchange(t, journal, func() { subprocessWrite(t, root, "notes.md", "after") })
		if _, err := journal.Revert(journal.Generation()); err != nil {
			t.Fatalf("Revert: %v", err)
		}

		journal.BeginGroup()
		if _, err := journal.MarkPre(context.Background()); err != nil {
			t.Fatalf("MarkPre: %v", err)
		}

		if _, ok := journal.RedoPreview(); !ok {
			t.Error("opening an exchange that wrote nothing cleared the redo stack")
		}
	})

	t.Run("a funnel write clears the stack", func(t *testing.T) {
		journal, _, root := snapshotJournal(t)
		seedFile(t, root, "notes.md", "before")
		exchange(t, journal, func() { subprocessWrite(t, root, "notes.md", "after") })
		if _, err := journal.Revert(journal.Generation()); err != nil {
			t.Fatalf("Revert: %v", err)
		}

		exchange(t, journal, func() { funnelWrite(t, journal, root, "other.md", "fresh") })

		if _, ok := journal.RedoPreview(); ok {
			t.Error("a new write left the redo stack in place")
		}
	})

	t.Run("a diff-only write clears the stack", func(t *testing.T) {
		journal, _, root := snapshotJournal(t)
		seedFile(t, root, "notes.md", "before")
		exchange(t, journal, func() { subprocessWrite(t, root, "notes.md", "after") })
		if _, err := journal.Revert(journal.Generation()); err != nil {
			t.Fatalf("Revert: %v", err)
		}

		exchange(t, journal, func() { subprocessWrite(t, root, "other.md", "fresh") })

		if _, ok := journal.RedoPreview(); ok {
			t.Error("a subprocess write left the redo stack in place")
		}
	})
}

func TestClose_ExchangeThatOpenedNoGroup_ClosesNone(t *testing.T) {
	t.Run("after an undo the redo stack and the generation survive", func(t *testing.T) {
		journal, _, root := snapshotJournal(t)
		seedFile(t, root, "notes.md", "v0")
		exchange(t, journal, func() { subprocessWrite(t, root, "notes.md", "v1") })
		exchange(t, journal, func() { subprocessWrite(t, root, "notes.md", "v2") })
		if _, err := journal.Revert(journal.Generation()); err != nil {
			t.Fatalf("Revert: %v", err)
		}
		before := journal.Generation()

		journal.BeginGroup()
		if _, err := journal.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}

		if _, ok := journal.RedoPreview(); !ok {
			t.Error("an exchange that wrote nothing cleared the redo stack")
		}
		if got := journal.Generation(); got != before {
			t.Errorf("Generation() = %d, want %d unchanged", got, before)
		}
	})

	t.Run("a human edit between exchanges stays out of the previous group", func(t *testing.T) {
		journal, _, root := snapshotJournal(t)
		agentFile := seedFile(t, root, "a.md", "a-before")
		humanFile := seedFile(t, root, "b.md", "b-before")
		exchange(t, journal, func() { subprocessWrite(t, root, "a.md", "a-after") })
		subprocessWrite(t, root, "b.md", "b-human")

		journal.BeginGroup()
		if _, err := journal.Close(context.Background()); err != nil {
			t.Fatalf("Close: %v", err)
		}

		if len(journal.groups) != 1 {
			t.Fatalf("journal holds %d groups, want 1", len(journal.groups))
		}
		if got := journal.groups[0].touched; len(got) != 1 || got[0] != "a.md" {
			t.Errorf("touched = %v, want [a.md]", got)
		}
		if _, err := journal.Revert(journal.Generation()); err != nil {
			t.Fatalf("Revert: %v", err)
		}
		assertContent(t, agentFile, "a-before")
		assertContent(t, humanFile, "b-human")
	})
}

// ----------------------------------------------------------------------------
// Approved out-of-workspace writes — funnel-journaled either way (ADR 0074 decision 9)
// ----------------------------------------------------------------------------

func TestEscape_RevertsAndRedoes_WithAndWithoutASnapshotter(t *testing.T) {
	for _, snapshots := range []bool{false, true} {
		name := "without a snapshotter"
		if snapshots {
			name = "with a snapshotter"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			// An approved escape records the permit's RESOLVED target (see Mutation), so the
			// path is taken by its real spelling — on macOS t.TempDir() is reached through the
			// /var → /private/var link, and the unresolved one would fail the permit check.
			outside := filepath.Join(security.EvalRealPath(t.TempDir()), "outside.txt")
			if err := os.WriteFile(outside, []byte("before"), 0o644); err != nil {
				t.Fatalf("seed the escape target: %v", err)
			}

			journal := New()
			if snapshots {
				journal = New(WithSnapshotter(newFakeSnapshotter(root)), WithWorkspace(root))
			}

			write := func() {
				if err := os.WriteFile(outside, []byte("after"), 0o644); err != nil {
					t.Fatalf("escape write: %v", err)
				}
				journal.Record(Mutation{
					Fence: security.Fence{Root: root, Permit: domain.WriteEscapePermit{Real: outside}}, Path: outside,
					Pre: []byte("before"), PreExisted: true,
					Post: []byte("after"), PostExists: true,
				})
			}
			if snapshots {
				exchange(t, journal, write)
			} else {
				journal.BeginGroup()
				write()
			}

			if _, err := journal.Revert(journal.Generation()); err != nil {
				t.Fatalf("Revert: %v", err)
			}
			assertContent(t, outside, "before")

			step, ok := journal.RedoPreview()
			if !ok {
				t.Fatal("RedoPreview reported nothing to redo")
			}
			if _, err := journal.Redo(step.Generation); err != nil {
				t.Fatalf("Redo: %v", err)
			}
			assertContent(t, outside, "after")
		})
	}
}

// ----------------------------------------------------------------------------
// Wrote — the run's whole account, across both capture paths
// ----------------------------------------------------------------------------

func TestWrote_CountsFunnelEntriesAndDiffOnlyPathsOnce(t *testing.T) {
	journal, _, root := snapshotJournal(t)

	exchange(t, journal, func() {
		funnelWrite(t, journal, root, "written.md", "funnel")
		subprocessWrite(t, root, "built.txt", "subprocess")
	})

	got := journal.Wrote()
	want := []string{filepath.Join(root, "written.md"), filepath.Join(root, "built.txt")}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("Wrote() = %v, want the funnel entry then the diff-only path: %v", got, want)
	}
}

// ----------------------------------------------------------------------------
// Concurrency — the snapshot surface takes the same lock as the rest
// ----------------------------------------------------------------------------

func TestSnapshotSurface_ConcurrentCaptureRecordAndPreview_IsRaceClean(t *testing.T) {
	journal, _, root := snapshotJournal(t)

	const exchanges = 8
	var work sync.WaitGroup
	stop := make(chan struct{})
	var readers sync.WaitGroup

	readers.Add(1)
	go func() {
		defer readers.Done()
		for {
			select {
			case <-stop:
				return
			default:
				journal.Preview()
				journal.RedoPreview()
				journal.Wrote()
			}
		}
	}()

	for i := range exchanges {
		work.Add(1)
		go func(n int) {
			defer work.Done()
			_, _ = journal.MarkPre(context.Background())
			journal.Record(Mutation{
				Fence: security.WorkspaceFence(root), Path: filepath.Join(root, fmt.Sprintf("f%d.txt", n)),
				Post: []byte("x"), PostExists: true,
			})
			_, _ = journal.Close(context.Background())
		}(i)
	}
	work.Wait()
	close(stop)
	readers.Wait()
}

// ----------------------------------------------------------------------------
// Snapshot calls and a running walk — they wait for it to land
// ----------------------------------------------------------------------------

// parkedWalkQuiet is how long a call queued behind a parked walk is watched for an early
// return. It bounds a NEGATIVE check, so it only has to be long enough for a call that does
// not wait to have returned; a call that does wait never returns until the gate releases.
var parkedWalkQuiet = testtime.Fixed(200 * time.Millisecond)

// assertStillWaiting fails the test when c delivers before the parked walk is released.
func assertStillWaiting[T any](t *testing.T, c <-chan T, what string) {
	t.Helper()

	select {
	case <-c:
		t.Fatalf("%s returned while the walk was parked, want it to wait for the walk to land", what)
	case <-time.After(parkedWalkQuiet):
	}
}

// parkRevert starts a Revert on a goroutine and returns once it has parked inside the image
// source, with the channel its report arrives on.
func parkRevert(t *testing.T, journal *Journal, gate *gatedSnapshotter) <-chan Report {
	t.Helper()

	entered := gate.arm()
	reverted := make(chan Report, 1)
	go func() {
		report, _ := journal.Revert(journal.Generation())
		reverted <- report
	}()
	waitOn(t, entered, "the revert to park inside the image source")
	return reverted
}

func TestMarkPre_WhileARevertWalks_WaitsAndLeavesTheRedo(t *testing.T) {
	journal, gate, root := gatedJournal(t)
	parkableExchange(t, journal, root)

	reverted := parkRevert(t, journal, gate)

	journal.BeginGroup()
	marked := make(chan error, 1)
	go func() { _, err := journal.MarkPre(context.Background()); marked <- err }()
	assertStillWaiting(t, marked, "MarkPre")

	gate.unblock()
	waitOn(t, reverted, "the revert to finish")
	if err := waitOn(t, marked, "MarkPre to return once the walk landed"); err != nil {
		t.Fatalf("MarkPre: %v", err)
	}

	// Taken after the walk, the pre-image is the reverted tree, so an exchange that then writes
	// nothing diffs to nothing and leaves the reverted group on the redo stack. A pre-image of
	// the half-walked tree would diff against the finished revert and clear it.
	if _, err := journal.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok := journal.RedoPreview(); !ok {
		t.Error("the reverted exchange is not on the redo stack, want it offered back")
	}
}

func TestClose_WhileARevertWalks_WaitsAndKeepsThePreviousPostImage(t *testing.T) {
	journal, gate, root := gatedJournal(t)
	seedFile(t, root, "tracked.txt", "human")
	exchange(t, journal, func() { subprocessWrite(t, root, "earlier.txt", "earlier") })
	exchange(t, journal, func() {
		subprocessWrite(t, root, "tracked.txt", "agent")
		funnelWrite(t, journal, root, "doc.txt", "agent doc")
	})

	journal.mu.Lock()
	postBefore := journal.groups[0].post
	journal.mu.Unlock()

	reverted := parkRevert(t, journal, gate)

	closed := make(chan error, 1)
	go func() { _, err := journal.Close(context.Background()); closed <- err }()
	assertStillWaiting(t, closed, "Close")

	gate.unblock()
	waitOn(t, reverted, "the revert to finish")
	if err := waitOn(t, closed, "Close to return once the walk landed"); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The walk put the tree back to where the earlier exchange left it, so a close that waited
	// re-captures that same image. One that captured mid-walk records the half-walked tree.
	journal.mu.Lock()
	postAfter := journal.groups[0].post
	journal.mu.Unlock()
	if postAfter != postBefore {
		t.Errorf("the earlier exchange's post tree moved from %s to %s, want it unchanged", postBefore, postAfter)
	}
}

func TestClose_ContextEndsWhileARevertWalks_ReturnsTheContextError(t *testing.T) {
	journal, gate, root := gatedJournal(t)
	parkableExchange(t, journal, root)

	reverted := parkRevert(t, journal, gate)

	ctx, cancel := context.WithCancel(context.Background())
	closed := make(chan error, 1)
	go func() { _, err := journal.Close(ctx); closed <- err }()
	cancel()

	err := waitOn(t, closed, "Close to give up once its context ended")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Close returned %v, want context.Canceled", err)
	}
	if !errors.Is(err, ErrSnapshotIncomplete) {
		t.Errorf("Close returned %v, want it to match ErrSnapshotIncomplete: the exchange has no closing image", err)
	}

	gate.unblock()
	waitOn(t, reverted, "the revert to finish")
	if _, ok := journal.RedoPreview(); !ok {
		t.Error("the reverted exchange is not on the redo stack after a cancelled close, want it offered back")
	}
}
