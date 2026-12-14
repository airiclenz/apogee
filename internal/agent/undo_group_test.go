package agent

// The undo journal's Exchange grouping (ADR 0051). `/undo` reverts one INSTRUCTION's worth of
// writes, and the engine's whole contribution to that promise is where it calls BeginGroup: a
// new user input opens a group, an interjection joins the group already open (ADR 0025 — it
// commits mid-Exchange), and every funnel write in between lands in that one group — a
// delegated child's writes included, since a sub-agent shares its parent's journal and opens no
// group of its own. These tests drive the real loop with the real write_file and sub_agent
// tools, so they also pin the threading that gets the journal from the engine to the funnel.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/snapshot"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tools"
	"github.com/airiclenz/apogee/internal/undo"
)

// stepExpecting runs one Step and fails unless it ended with the expected status.
func stepExpecting(t *testing.T, a *Agent, want domain.StepStatus, label string) {
	t.Helper()

	res, err := a.Step(context.Background())
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	if res.Status != want {
		t.Fatalf("%s status = %q, want %q", label, res.Status, want)
	}
}

// TestUndoGroupsFollowTheExchange: two Exchanges, three writes, and an interjection in the
// middle of the first one. The top undo step must hold the SECOND Exchange's write alone, and
// the step under it must hold both writes of the first — the interjection's included.
func TestUndoGroupsFollowTheExchange(t *testing.T) {
	// The workspace root is symlink-resolved so dispatch's in-workspace classification and the
	// journal's recorded paths agree on a box whose temp dir is reached through a symlink.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the temp root: %v", err)
	}

	cfg := configWithTools(&recordingSink{}, tools.NewWriteFile(root))
	cfg.Mode = domain.ModeAllowEdits // auto-approves Apogee's own workspace-scoped writes
	cfg.WorkspaceDir = root

	responder := scriptedResponder(t,
		toolCallTurn("c1", "write_file", `{"path":"a.txt","content":"a"}`),
		toolCallTurn("c2", "write_file", `{"path":"b.txt","content":"b"}`),
		contentTurn("first instruction done"),
		toolCallTurn("c3", "write_file", `{"path":"c.txt","content":"c"}`),
		contentTurn("second instruction done"),
	)
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}

	// Exchange 1: the user's instruction, one write, an interjection, a second write.
	if err := a.Submit(domain.UserInput{Text: "write a"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	stepExpecting(t, a, domain.StatusTurnComplete, "exchange 1 turn 0")
	if err := a.Interject(context.Background(), domain.UserInput{Text: "also write b"}); err != nil {
		t.Fatalf("Interject: %v", err)
	}
	stepExpecting(t, a, domain.StatusTurnComplete, "exchange 1 turn 1")
	stepExpecting(t, a, domain.StatusExchangeComplete, "exchange 1 turn 2")

	// Exchange 2: a second instruction, one write.
	if err := a.Submit(domain.UserInput{Text: "write c"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	stepExpecting(t, a, domain.StatusTurnComplete, "exchange 2 turn 0")
	stepExpecting(t, a, domain.StatusExchangeComplete, "exchange 2 turn 1")

	top, ok := a.journal.Preview()
	if !ok {
		t.Fatal("the run left no undo step")
	}
	if top.Ordinal != 2 {
		t.Errorf("top step ordinal = %d, want 2 (one group per Exchange)", top.Ordinal)
	}
	assertChangedPaths(t, top.Changes, []string{filepath.Join(root, "c.txt")}, "the second Exchange")

	if _, err := a.journal.Revert(a.journal.Generation()); err != nil {
		t.Fatalf("Revert: %v", err)
	}

	under, ok := a.journal.Preview()
	if !ok {
		t.Fatal("the first Exchange left no undo step")
	}
	if under.Ordinal != 1 {
		t.Errorf("next step ordinal = %d, want 1", under.Ordinal)
	}
	assertChangedPaths(t, under.Changes,
		[]string{filepath.Join(root, "a.txt"), filepath.Join(root, "b.txt")},
		"the first Exchange and its interjection")
}

// assertChangedPaths compares a previewed step's paths, in order, against what the Exchange
// should have grouped.
func assertChangedPaths(t *testing.T, changes []undo.Change, want []string, what string) {
	t.Helper()

	if len(changes) != len(want) {
		t.Fatalf("%s grouped %d changes, want %d: %+v", what, len(changes), len(want), changes)
	}
	for i, change := range changes {
		if change.Path != want[i] {
			t.Errorf("%s change %d path = %q, want %q", what, i, change.Path, want[i])
		}
	}
}

// TestDelegationWritesJoinTheParentGroup: a delegation is work the human asked for in the
// CURRENT Exchange, so a child's writes belong to that Exchange's undo step. This drives a real
// sub_agent call whose child writes a file of its own and asks for ONE group holding both files
// — the parent's write and the child's, in the order they happened. A child journalling into an
// instance of its own would leave its file out of every preview the human can reach, and a child
// opening a GROUP of its own would split one instruction across two `/undo` presses.
func TestDelegationWritesJoinTheParentGroup(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the temp root: %v", err)
	}

	cfg := configWithTools(&recordingSink{}, tools.NewSubAgent(), tools.NewWriteFile(root))
	cfg.Mode = domain.ModeAllowEdits // auto-approves the workspace-scoped writes at both depths
	cfg.WorkspaceDir = root

	responder := scriptedResponder(t,
		toolCallTurn("c1", "write_file", `{"path":"parent.txt","content":"p"}`),
		toolCallTurn("c2", tools.SubAgentToolName, subAgentArgs("write the child's file")),
		toolCallTurn("c3", "write_file", `{"path":"child.txt","content":"c"}`), // the child's Turn 0
		contentTurn("child done"), // the child's Turn 1, its final message
		contentTurn("parent done"),
	)
	a, err := newAgent(cfg, responder)
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	if err := a.Submit(domain.UserInput{Text: "write both files"}); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if _, err := a.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}

	step, ok := a.journal.Preview()
	if !ok {
		t.Fatal("the delegating Exchange left no undo step")
	}
	if step.Ordinal != 1 {
		t.Errorf("step ordinal = %d, want 1 (the delegation opens no group of its own)", step.Ordinal)
	}
	assertChangedPaths(t, step.Changes,
		[]string{filepath.Join(root, "parent.txt"), filepath.Join(root, "child.txt")},
		"the delegating Exchange")
}

// ---------------------------------------------------------------------------
// The snapshot capture points (ADR 0074): the pre image taken at the tool choke
// point, and the post image taken at the one owner of Exchange end.
// ---------------------------------------------------------------------------

// snapshotAgent builds an Agent over a fresh workspace with a real snapshot-backed journal —
// the wiring a Driver does at start-up (snapshot.OpenJournal + SetJournal) — and returns both.
// The workspace root is symlink-resolved for the reason the tests above resolve it.
func snapshotAgent(t *testing.T) (*Agent, string) {
	t.Helper()
	requireGit(t)

	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the temp root: %v", err)
	}
	home, root := filepath.Join(base, "home"), filepath.Join(base, "workspace")
	for _, dir := range []string{home, root} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("create %s: %v", dir, err)
		}
	}

	a := newWorkspaceAgent(t, root)
	journal, note, err := snapshot.OpenJournal(context.Background(), gitexec.OS(), home, "session-1", root, true)
	if err != nil {
		t.Fatalf("OpenJournal: %v", err)
	}
	a.SetJournal(journal, note)
	if a.UndoNote() != "" {
		t.Fatalf("UndoNote = %q, want none: this workspace has snapshots", a.UndoNote())
	}
	return a, root
}

// writeThrough returns the fake subprocess tool that writes one file the write funnel never sees —
// the coverage gap the snapshot pair exists to close.
func writeThrough(root, name, content string) mutatingSubprocessTool {
	return mutatingSubprocessTool{
		subprocess: true,
		run:        func() error { return os.WriteFile(filepath.Join(root, name), []byte(content), 0o644) },
		result:     domain.ToolResult{Content: "ok"},
	}
}

// readingFakeTool is a read-only stand-in: dispatch must take no pre image for it, so an Exchange
// that only looks at the workspace costs no git and leaves no step to walk past.
type readingFakeTool struct{ ran *bool }

func (r readingFakeTool) Name() string            { return "fake_read" }
func (r readingFakeTool) Description() string     { return "test read-only stand-in" }
func (r readingFakeTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (r readingFakeTool) ReadOnly() bool          { return true }

func (r readingFakeTool) Execute(context.Context, domain.ToolCall) (domain.ToolResult, error) {
	*r.ran = true
	return domain.ToolResult{CallID: "call-1", Content: "read"}, nil
}

// TestSnapshotsCoverAWriteTheFunnelNeverSaw: a subprocess writes a file through no seam of
// apogee's, and `/undo` still names it and puts it back. This is the whole promise of ADR 0074 —
// the funnel journal, which is what ADR 0051 shipped, records nothing at all for this call.
func TestSnapshotsCoverAWriteTheFunnelNeverSaw(t *testing.T) {
	a, root := snapshotAgent(t)
	created := filepath.Join(root, "by-the-subprocess.txt")

	a.turns.openExchange()
	a.journal.BeginGroup()
	executeFake(t, a, writeThrough(root, "by-the-subprocess.txt", "written outside the funnel\n"))
	a.turns.closeExchange(context.Background())

	step, ok := a.UndoPreview()
	if !ok {
		t.Fatal("the Exchange left no undo step; the closing capture did not run")
	}
	assertChangedPaths(t, step.Changes, []string{created}, "the subprocess write")

	if _, err := a.UndoRevert(step.Generation); err != nil {
		t.Fatalf("UndoRevert: %v", err)
	}
	if _, err := os.Stat(created); !os.IsNotExist(err) {
		t.Errorf("the created file survived the revert (stat err %v)", err)
	}
}

// TestReadOnlyCallTakesNoPreImage: the pre image is owed by the first WRITE-capable call, not by
// the first call. A read-only tool leaves the group unopened, so an Exchange that only looked at
// the workspace never becomes a step.
func TestReadOnlyCallTakesNoPreImage(t *testing.T) {
	a, _ := snapshotAgent(t)

	ran := false
	a.turns.openExchange()
	a.journal.BeginGroup()
	call := domain.ToolCall{ID: "call-1", Tool: "fake_read"}
	if _, outcome := a.executeTool(context.Background(), 0, readingFakeTool{ran: &ran}, call, nil); outcome != dispatchDone {
		t.Fatalf("outcome = %v, want dispatchDone", outcome)
	}
	if !ran {
		t.Fatal("the read-only tool did not run")
	}
	a.turns.closeExchange(context.Background())

	if step, ok := a.UndoPreview(); ok {
		t.Errorf("a read-only Exchange left an undo step: %+v", step.Changes)
	}
}

// TestExchangeEndClosesTheGroupOnEveryRowThatEndsOne: the closing capture hangs off the ONE owner
// of Exchange end, so the host scrapping an Exchange and the delegate step cap both take the image
// — and a cancelled Turn, which leaves the Exchange open for its re-attempt, does not.
func TestExchangeEndClosesTheGroupOnEveryRowThatEndsOne(t *testing.T) {
	tests := []struct {
		name       string
		end        func(a *Agent)
		wantClosed bool
	}{
		{
			name:       "the host scraps the Exchange",
			end:        func(a *Agent) { a.AbortExchange() },
			wantClosed: true,
		},
		{
			name:       "the delegate step cap ends it",
			end:        func(a *Agent) { a.turns.end(context.Background(), &turnRun{}, endStepCapped) },
			wantClosed: true,
		},
		{
			name:       "a faulted Turn ends it",
			end:        func(a *Agent) { a.turns.end(context.Background(), &turnRun{}, endAbandoned) },
			wantClosed: true,
		},
		{
			name:       "a cancelled Turn leaves it open for the re-attempt",
			end:        func(a *Agent) { a.turns.end(context.Background(), &turnRun{}, endCancelled) },
			wantClosed: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, root := snapshotAgent(t)
			created := filepath.Join(root, "written.txt")

			a.turns.openExchange()
			a.journal.BeginGroup()
			executeFake(t, a, writeThrough(root, "written.txt", "one write\n"))
			tt.end(a)

			step, ok := a.UndoPreview()
			if !ok {
				t.Fatal("the group vanished entirely; MarkPre opened one")
			}
			if tt.wantClosed {
				assertChangedPaths(t, step.Changes, []string{created}, tt.name)
				return
			}
			if len(step.Changes) != 0 {
				t.Errorf("a cancelled Turn closed the group: %+v; the re-attempt writes into it",
					step.Changes)
			}
		})
	}
}

// TestChildExchangeEndLeavesTheParentGroupOpen: a delegated child shares the parent's journal, and
// its Exchange runs INSIDE the parent's, so the child's end must not take the closing image. If it
// did, a parent write made AFTER the delegation would fall outside the step the human is offered —
// one instruction, two `/undo` presses.
func TestChildExchangeEndLeavesTheParentGroupOpen(t *testing.T) {
	a, root := snapshotAgent(t)

	a.turns.openExchange()
	a.journal.BeginGroup()
	executeFake(t, a, writeThrough(root, "parent.txt", "p\n"))

	// The child: an Agent of its own at depth 1 holding the PARENT's journal instance, which is
	// what newChildAgent hands it, and an Exchange of its own that ends.
	child := newWorkspaceAgent(t, root)
	child.depth = 1
	child.SetJournal(a.journal, a.UndoNote())
	child.turns.openExchange()
	executeFake(t, child, writeThrough(root, "child.txt", "c\n"))
	child.turns.closeExchange(context.Background())

	if step, _ := a.UndoPreview(); len(step.Changes) != 0 {
		t.Fatalf("the child's Exchange end closed the parent's group: %+v", step.Changes)
	}

	// …and the parent's own later write joins the same step when the parent's Exchange ends.
	executeFake(t, a, writeThrough(root, "after.txt", "a\n"))
	a.turns.closeExchange(context.Background())

	step, ok := a.UndoPreview()
	if !ok {
		t.Fatal("the parent Exchange left no undo step")
	}
	if step.Ordinal != 1 {
		t.Errorf("step ordinal = %d, want 1: one instruction is one step", step.Ordinal)
	}
	assertChangedPaths(t, step.Changes,
		[]string{filepath.Join(root, "after.txt"), filepath.Join(root, "child.txt"), filepath.Join(root, "parent.txt")},
		"the delegating Exchange")
}

// failingSnapshotter is an image source whose captures fail after the first n of them — the
// wedged-git case, which must cost a warning and never an Exchange.
type failingSnapshotter struct {
	ok   int
	took int
}

func (f *failingSnapshotter) Capture(context.Context) (string, []string, error) {
	f.took++
	if f.took > f.ok {
		return "", nil, errors.New("git is wedged")
	}
	return strings.Repeat("a", 40), nil, nil
}

func (f *failingSnapshotter) Diff(context.Context, string, string) ([]string, error) { return nil, nil }

func (f *failingSnapshotter) ListBlobs(context.Context, string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (f *failingSnapshotter) Content(string, string) ([]byte, bool, error) { return nil, false, nil }

// TestACaptureFailureIsReportedAndNeverFailsTheExchange: both capture points report through
// ErrorEvent{Source: "undo"} and neither turns a working call, or a finished Exchange, into a
// failure. The group falls back to what the funnel recorded, which is the coverage ADR 0051
// shipped — a thinner undo, never a broken run.
func TestACaptureFailureIsReportedAndNeverFailsTheExchange(t *testing.T) {
	for _, tt := range []struct {
		name string
		ok   int
		// wantText, when set, is the ErrorEvent's whole text for the workspace root: the closing
		// image's coverage sentence with the failed step and its cause kept.
		wantText func(root string) string
	}{
		{name: "the pre image fails", ok: 0},
		{name: "the closing image fails", ok: 1, wantText: func(root string) string {
			return undoCoverageLead + "capture the post-image of " + root + ": git is wedged"
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatalf("resolve the temp root: %v", err)
			}
			sink := &recordingSink{}
			cfg := baseConfig(sink)
			cfg.WorkspaceDir = root
			a, err := newAgent(cfg, echoResponder(t, "unused"))
			if err != nil {
				t.Fatalf("newAgent: %v", err)
			}
			a.SetJournal(undo.New(
				undo.WithSnapshotter(&failingSnapshotter{ok: tt.ok}),
				undo.WithWorkspace(root),
			), "")

			a.turns.openExchange()
			a.journal.BeginGroup()
			result := executeFake(t, a, writeThrough(root, "written.txt", "one write\n"))
			if result.IsError {
				t.Errorf("the tool result was faulted by apogee's own bookkeeping: %+v", result)
			}
			a.turns.closeExchange(context.Background())

			var reported bool
			for _, event := range sink.events {
				if e, ok := event.(domain.ErrorEvent); ok && e.Source == "undo" {
					reported = true
					if tt.wantText != nil && e.Err != tt.wantText(root) {
						t.Errorf("undo ErrorEvent = %q, want %q", e.Err, tt.wantText(root))
					}
				}
			}
			if !reported {
				t.Errorf("no ErrorEvent{Source: \"undo\"} for a failed capture; events = %+v", sink.events)
			}
		})
	}
}

// undoErrorTexts returns the text of every ErrorEvent{Source: "undo"} the sink recorded, in order.
func undoErrorTexts(sink *recordingSink) []string {
	var texts []string
	for _, event := range sink.events {
		if e, ok := event.(domain.ErrorEvent); ok && e.Source == "undo" {
			texts = append(texts, e.Err)
		}
	}
	return texts
}

// TestUndoCloseSaveFailureKeepsTheJournalText: a close whose snapshot completed but whose index
// could not be written lost no coverage — the step stands in memory — so it keeps the journal's
// own `undo: save the journal index …` text and never the coverage sentence.
func TestUndoCloseSaveFailureKeepsTheJournalText(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the temp root: %v", err)
	}
	// An index path that is a non-empty directory: the rename over it fails.
	index := filepath.Join(t.TempDir(), "journal.json")
	if err := os.MkdirAll(filepath.Join(index, "occupied"), 0o755); err != nil {
		t.Fatalf("seed the blocked index path: %v", err)
	}
	sink := &recordingSink{}
	cfg := baseConfig(sink)
	cfg.WorkspaceDir = root
	a, err := newAgent(cfg, echoResponder(t, "unused"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	a.SetJournal(undo.New(
		undo.WithSnapshotter(&failingSnapshotter{ok: 2}),
		undo.WithWorkspace(root),
		undo.WithIndexPath(index),
	), "")

	a.turns.openExchange()
	a.journal.BeginGroup()
	executeFake(t, a, writeThrough(root, "written.txt", "one write\n"))
	a.turns.closeExchange(context.Background())

	texts := undoErrorTexts(sink)
	if len(texts) != 1 {
		t.Fatalf("undo ErrorEvents = %q, want exactly one for the failed save", texts)
	}
	if !strings.HasPrefix(texts[0], "undo: save the journal index ") || strings.Contains(texts[0], undoCoverageLead) {
		t.Errorf("undo ErrorEvent = %q, want the journal's own save text with no coverage sentence", texts[0])
	}
}

// holdingSnapshotter is an image source whose closing capture — the second Capture, after
// MarkPre's — records the deadline on the ctx it runs under and, when hold is set, parks until
// hold is closed or that ctx ends: a slow box's capture, still running when a fence would have
// cut it off. Its diff names one path, so a close that lands materialises a step and moves the
// journal's generation.
type holdingSnapshotter struct {
	hold    chan struct{} // nil: the closing capture never parks
	entered chan struct{} // closed when the closing capture starts

	captures    int
	deadline    time.Time
	hasDeadline bool
}

func newHoldingSnapshotter(hold chan struct{}) *holdingSnapshotter {
	return &holdingSnapshotter{hold: hold, entered: make(chan struct{})}
}

func (h *holdingSnapshotter) Capture(ctx context.Context) (string, []string, error) {
	h.captures++
	if h.captures == 1 {
		return strings.Repeat("a", 40), nil, nil
	}
	h.deadline, h.hasDeadline = ctx.Deadline()
	close(h.entered)
	if h.hold != nil {
		select {
		case <-h.hold:
		case <-ctx.Done():
			return "", nil, ctx.Err()
		}
	}
	return strings.Repeat("b", 40), nil, nil
}

func (h *holdingSnapshotter) Diff(context.Context, string, string) ([]string, error) {
	return []string{"written.txt"}, nil
}

func (h *holdingSnapshotter) ListBlobs(context.Context, string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (h *holdingSnapshotter) Content(string, string) ([]byte, bool, error) { return nil, false, nil }

// holdingAgent returns an Agent whose journal captures through snap, with an Exchange open and
// one write-capable call already made, so the next Exchange end takes the closing image.
func holdingAgent(t *testing.T, snap *holdingSnapshotter) (*Agent, *recordingSink, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the temp root: %v", err)
	}
	sink := &recordingSink{}
	cfg := baseConfig(sink)
	cfg.WorkspaceDir = root
	a, err := newAgent(cfg, echoResponder(t, "unused"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	a.SetJournal(undo.New(undo.WithSnapshotter(snap), undo.WithWorkspace(root)), "")

	a.turns.openExchange()
	a.journal.BeginGroup()
	executeFake(t, a, writeThrough(root, "written.txt", "one write\n"))
	return a, sink, root
}

// awaitSignal fails the test unless ch is closed within a slow-box budget.
func awaitSignal(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(testtime.Budget(30 * time.Second)):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// TestUndoCloseRunsUnderTheStepContextInStepAndTheFenceOnTheHost: an Exchange that ends inside
// Step (here a final reply) takes its closing image under the live Step ctx — no deadline but the
// store's own, so a slow box's capture finishes and is journaled, and the human's cancel ends it
// with the coverage sentence. A host close, run after the cancel on the UI loop, keeps the
// bounded background ctx at undoCloseTimeout.
func TestUndoCloseRunsUnderTheStepContextInStepAndTheFenceOnTheHost(t *testing.T) {
	t.Run("an in-Step close has no deadline and lands once the capture finishes", func(t *testing.T) {
		hold := make(chan struct{})
		snap := newHoldingSnapshotter(hold)
		a, sink, _ := holdingAgent(t, snap)
		generation := a.journal.Generation()

		done := make(chan struct{})
		go func() {
			defer close(done)
			a.turns.end(context.Background(), &turnRun{}, endExchangeDone)
		}()
		awaitSignal(t, snap.entered, "the closing capture to start")
		if snap.hasDeadline {
			t.Errorf("the in-Step closing capture ran under a deadline (%v), want none but the store's own",
				snap.deadline)
		}
		select {
		case <-done:
			t.Fatal("the close returned while its capture was still running")
		default:
		}
		close(hold)
		awaitSignal(t, done, "the close to land once the capture finished")

		if got := a.journal.Generation(); got != generation+1 {
			t.Errorf("journal generation = %d, want %d: the released capture was not journaled", got, generation+1)
		}
		if texts := undoErrorTexts(sink); len(texts) != 0 {
			t.Errorf("undo ErrorEvents = %q, want none for a capture that finished", texts)
		}
	})

	t.Run("a Step cancel during the capture reports the coverage sentence", func(t *testing.T) {
		snap := newHoldingSnapshotter(make(chan struct{}))
		a, sink, root := holdingAgent(t, snap)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		done := make(chan struct{})
		go func() {
			defer close(done)
			a.turns.end(ctx, &turnRun{}, endExchangeDone)
		}()
		awaitSignal(t, snap.entered, "the closing capture to start")
		cancel()
		awaitSignal(t, done, "the close to end once the Step was cancelled")

		want := undoCoverageLead + "capture the post-image of " + root + ": " + context.Canceled.Error()
		if texts := undoErrorTexts(sink); len(texts) != 1 || texts[0] != want {
			t.Errorf("undo ErrorEvents = %q, want exactly [%q]", texts, want)
		}
	})

	t.Run("a host close keeps the bounded fence", func(t *testing.T) {
		snap := newHoldingSnapshotter(nil)
		a, sink, _ := holdingAgent(t, snap)

		before := time.Now()
		a.SettleExchange()
		after := time.Now()

		if !snap.hasDeadline {
			t.Fatal("the host's closing capture ran with no deadline, want the undoCloseTimeout fence")
		}
		if snap.deadline.Before(before.Add(undoCloseTimeout)) || snap.deadline.After(after.Add(undoCloseTimeout)) {
			t.Errorf("host close deadline = %v, want undoCloseTimeout (%v) from the close", snap.deadline, undoCloseTimeout)
		}
		if texts := undoErrorTexts(sink); len(texts) != 0 {
			t.Errorf("undo ErrorEvents = %q, want none for a capture that finished", texts)
		}
	})
}

// TestAFailedCaptureIsReportedOncePerExchange: a pre image that fails is not re-run before every
// later write-capable call of the same Exchange — a wedged git would otherwise cost each call
// the store's own backstop — and so the human hears about it once, not once per write.
func TestAFailedCaptureIsReportedOncePerExchange(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the temp root: %v", err)
	}
	sink := &recordingSink{}
	cfg := baseConfig(sink)
	cfg.WorkspaceDir = root
	a, err := newAgent(cfg, echoResponder(t, "unused"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	snap := &failingSnapshotter{}
	a.SetJournal(undo.New(undo.WithSnapshotter(snap), undo.WithWorkspace(root)), "")

	a.turns.openExchange()
	a.journal.BeginGroup()
	executeFake(t, a, writeThrough(root, "first.txt", "one write\n"))
	executeFake(t, a, writeThrough(root, "second.txt", "another write\n"))
	a.turns.closeExchange(context.Background())

	if snap.took != 1 {
		t.Errorf("captures = %d, want 1: the failed pre image was retried within the Exchange", snap.took)
	}
	var reported int
	for _, event := range sink.events {
		if e, ok := event.(domain.ErrorEvent); ok && e.Source == "undo" {
			reported++
		}
	}
	if reported != 1 {
		t.Errorf("undo ErrorEvents = %d, want 1 for two write calls; events = %+v", reported, sink.events)
	}
}

// handleRecordingSnapshotter is an image source that records, per capture, whether the
// Confinement handle was visible on the ctx the capture ran under — the seam apogee-y72
// broke: a snapshot taken inside the call's box cannot write the store's index. The first
// entry is the pre image (MarkPre); the group's Close appends the post image after it.
type handleRecordingSnapshotter struct {
	sawHandle []bool
}

func (h *handleRecordingSnapshotter) Capture(ctx context.Context) (string, []string, error) {
	_, ok := domain.ConfinementFromContext(ctx)
	h.sawHandle = append(h.sawHandle, ok)
	return strings.Repeat("a", 40), nil, nil
}

func (h *handleRecordingSnapshotter) Diff(context.Context, string, string) ([]string, error) {
	return nil, nil
}

func (h *handleRecordingSnapshotter) ListBlobs(context.Context, string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (h *handleRecordingSnapshotter) Content(string, string) ([]byte, bool, error) {
	return nil, false, nil
}

// handleRecordingTool is a write-capable stand-in that records whether the Confinement handle
// reached ITS ctx — the one thing the fix must not take away from the tool.
type handleRecordingTool struct {
	ran       bool
	sawHandle bool
}

func (h *handleRecordingTool) Name() string            { return "fake_write" }
func (h *handleRecordingTool) Description() string     { return "test write-capable stand-in" }
func (h *handleRecordingTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }

func (h *handleRecordingTool) Execute(ctx context.Context, _ domain.ToolCall) (domain.ToolResult, error) {
	h.ran = true
	_, h.sawHandle = domain.ConfinementFromContext(ctx)
	return domain.ToolResult{CallID: "call-1", Content: "ok"}, nil
}

// TestConfinedRunTakesItsPreImageOutsideTheBox: a confineChildren Run (an Auto workspace write
// on a landlock host) installs the Confinement handle before executeTool takes the pre image,
// so the snapshot's git must be stripped of it — while the tool itself still sees the box —
// and no ErrorEvent{Source: "undo"} is painted for the exchange.
func TestConfinedRunTakesItsPreImageOutsideTheBox(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the temp root: %v", err)
	}
	sink := &recordingSink{}
	cfg := baseConfig(sink)
	cfg.WorkspaceDir = root
	a, err := newAgent(cfg, echoResponder(t, "unused"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	snap := &handleRecordingSnapshotter{}
	a.SetJournal(undo.New(undo.WithSnapshotter(snap), undo.WithWorkspace(root)), "")
	tool := &handleRecordingTool{}

	a.turns.openExchange()
	a.journal.BeginGroup()
	call := domain.ToolCall{ID: "call-1", Tool: tool.Name()}
	result, outcome := a.executeRun(context.Background(), 0, tool, call, resolution{
		kind:            resolveRun,
		confineChildren: true,
		box:             domain.ConfinementBox{WorkspaceRoot: root},
	})
	a.turns.closeExchange(context.Background())

	if outcome != dispatchDone {
		t.Fatalf("outcome = %v, want dispatchDone", outcome)
	}
	if result.IsError {
		t.Errorf("the tool result was faulted by apogee's own bookkeeping: %+v", result)
	}
	if !tool.ran || !tool.sawHandle {
		t.Errorf("tool ran = %v, saw the Confinement handle = %v; want both true", tool.ran, tool.sawHandle)
	}
	if len(snap.sawHandle) == 0 {
		t.Fatal("no pre image was taken for a write-capable call")
	}
	if snap.sawHandle[0] {
		t.Error("the pre-image snapshot ran with the Confinement handle on its ctx — inside the box")
	}
	for _, event := range sink.events {
		if e, ok := event.(domain.ErrorEvent); ok && e.Source == "undo" {
			t.Errorf("unexpected ErrorEvent{Source: \"undo\"}: %s", e.Err)
		}
	}
}

// ---------------------------------------------------------------------------
// The snapshot event around the pre-capture (ADR 0074): a slow capture is
// announced after the notice grace, newly skipped paths are named once, and a
// capture the Turn's cancel ends stops the call cleanly.
// ---------------------------------------------------------------------------

// gatedSnapshotter is an image source whose first capture, when gate is set, signals entered and
// parks until gate is closed or its ctx ends — a slow box's pre-capture, still running when the
// notice grace passes — and then fails when fail is set. skipped, when set, says which paths
// capture number n (counted from 1) left out for their size. Its diff is empty — or fails with
// diffErr when that is set — so a group with no funnel entries is dropped at close. It is safe for
// concurrent captures.
type gatedSnapshotter struct {
	gate    chan struct{} // nil: no capture parks
	entered chan struct{} // closed when the gated capture starts
	fail    bool
	skipped func(n int) []string
	diffErr error

	mu       sync.Mutex
	captures int
}

func newGatedSnapshotter() *gatedSnapshotter {
	return &gatedSnapshotter{gate: make(chan struct{}), entered: make(chan struct{})}
}

func (g *gatedSnapshotter) Capture(ctx context.Context) (string, []string, error) {
	g.mu.Lock()
	g.captures++
	n := g.captures
	g.mu.Unlock()
	if n == 1 && g.gate != nil {
		close(g.entered)
		select {
		case <-g.gate:
		case <-ctx.Done():
			return "", nil, ctx.Err()
		}
		if g.fail {
			return "", nil, errors.New("git is wedged")
		}
	}
	var skipped []string
	if g.skipped != nil {
		skipped = g.skipped(n)
	}
	return strings.Repeat("a", 40), skipped, nil
}

func (g *gatedSnapshotter) Diff(context.Context, string, string) ([]string, error) {
	return nil, g.diffErr
}

func (g *gatedSnapshotter) ListBlobs(context.Context, string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (g *gatedSnapshotter) Content(string, string) ([]byte, bool, error) { return nil, false, nil }

// snapshotGraceForTest is the notice grace these tests run under: long enough that a capture that
// does not park finishes well inside it on a slow box, short enough that waiting it out is cheap.
var snapshotGraceForTest = testtime.Budget(200 * time.Millisecond)

// announcingAgent returns an Agent whose journal captures through snap under the test's notice
// grace, with an Exchange open and its group begun, emitting into a lockedSink — the capturing
// notice is emitted from the grace timer's goroutine.
func announcingAgent(t *testing.T, snap undo.Snapshotter) (*Agent, *lockedSink, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolve the temp root: %v", err)
	}
	sink := newLockedSink()
	cfg := baseConfig(sink)
	cfg.WorkspaceDir = root
	a, err := newAgent(cfg, echoResponder(t, "unused"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	a.snapshotGrace = snapshotGraceForTest
	a.SetJournal(undo.New(undo.WithSnapshotter(snap), undo.WithWorkspace(root)), "")
	a.turns.openExchange()
	a.journal.BeginGroup()
	return a, sink, root
}

// snapshotEvents returns every SnapshotEvent the sink saw, in emission order.
func (s *lockedSink) snapshotEvents() []domain.SnapshotEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var got []domain.SnapshotEvent
	for _, e := range s.events {
		if se, ok := e.(domain.SnapshotEvent); ok {
			got = append(got, se)
		}
	}
	return got
}

// undoErrors counts the ErrorEvent{Source: "undo"} the sink saw.
func (s *lockedSink) undoErrors() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int
	for _, e := range s.events {
		if ee, ok := e.(domain.ErrorEvent); ok && ee.Source == "undo" {
			n++
		}
	}
	return n
}

// snapshotPhases returns the phases of events, in order.
func snapshotPhases(events []domain.SnapshotEvent) []domain.SnapshotPhase {
	phases := make([]domain.SnapshotPhase, len(events))
	for i, e := range events {
		phases[i] = e.Phase
	}
	return phases
}

// countingWrite is a write-capable fake that counts its runs.
func countingWrite(ran *int) mutatingSubprocessTool {
	var mu sync.Mutex
	return mutatingSubprocessTool{
		run: func() error {
			mu.Lock()
			*ran++
			mu.Unlock()
			return nil
		},
		result: domain.ToolResult{Content: "ok"},
	}
}

// TestUndoSnapshotFastCaptureAnnouncesNothing: a pre-capture that finishes inside the notice grace
// says nothing — not at once, and not once the grace has passed.
func TestUndoSnapshotFastCaptureAnnouncesNothing(t *testing.T) {
	a, sink, root := announcingAgent(t, &gatedSnapshotter{})
	executeFake(t, a, writeThrough(root, "written.txt", "one write\n"))
	time.Sleep(testtime.Fixed(2 * snapshotGraceForTest)) // a late timer would have fired by now
	if got := sink.snapshotEvents(); len(got) != 0 {
		t.Errorf("snapshot events = %+v, want none for a capture inside the grace", got)
	}
}

// TestUndoSnapshotSlowCaptureAnnouncesCapturingThenCaptured: a pre-capture still running after the
// grace says capturing for the pending call, and captured with how long it ran once it succeeds.
func TestUndoSnapshotSlowCaptureAnnouncesCapturingThenCaptured(t *testing.T) {
	snap := newGatedSnapshotter()
	a, sink, root := announcingAgent(t, snap)

	done := make(chan struct{})
	go func() {
		defer close(done)
		executeFake(t, a, writeThrough(root, "written.txt", "one write\n"))
	}()
	awaitSignal(t, snap.entered, "the pre-capture to start")
	testtime.Eventually(t, testtime.Budget(30*time.Second), func() bool {
		return len(sink.snapshotEvents()) > 0
	}, "the capturing notice")
	close(snap.gate)
	awaitSignal(t, done, "the call to finish")

	got := sink.snapshotEvents()
	if phases := snapshotPhases(got); len(phases) != 2 ||
		phases[0] != domain.SnapshotCapturing || phases[1] != domain.SnapshotCaptured {
		t.Fatalf("snapshot phases = %v, want [capturing captured]", phases)
	}
	for _, e := range got {
		if e.ToolCallID != "call-1" {
			t.Errorf("%s ToolCallID = %q, want the pending call's id", e.Phase, e.ToolCallID)
		}
	}
	if got[1].Took < snapshotGraceForTest {
		t.Errorf("captured Took = %s, want at least the grace %s", got[1].Took, snapshotGraceForTest)
	}
}

// TestUndoSnapshotFailedCaptureSaysNoCaptured: a slow pre-capture that fails says capturing and
// never captured; the failure keeps today's report and the call still runs.
func TestUndoSnapshotFailedCaptureSaysNoCaptured(t *testing.T) {
	snap := newGatedSnapshotter()
	snap.fail = true
	a, sink, _ := announcingAgent(t, snap)

	ran := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		executeFake(t, a, countingWrite(&ran))
	}()
	awaitSignal(t, snap.entered, "the pre-capture to start")
	testtime.Eventually(t, testtime.Budget(30*time.Second), func() bool {
		return len(sink.snapshotEvents()) > 0
	}, "the capturing notice")
	close(snap.gate)
	awaitSignal(t, done, "the call to finish")

	if phases := snapshotPhases(sink.snapshotEvents()); len(phases) != 1 || phases[0] != domain.SnapshotCapturing {
		t.Errorf("snapshot phases = %v, want [capturing] alone after a failed capture", phases)
	}
	if n := sink.undoErrors(); n != 1 {
		t.Errorf("undo ErrorEvents = %d, want 1: a failed capture is still reported", n)
	}
	if ran != 1 {
		t.Errorf("tool runs = %d, want 1: a failed capture never stops the call", ran)
	}
}

// TestUndoSnapshotCancelledCaptureStopsTheCall: a pre-capture the Turn's cancel ends — after its
// capturing notice — reports no undo error, says no captured, and the call settles as not run.
func TestUndoSnapshotCancelledCaptureStopsTheCall(t *testing.T) {
	snap := newGatedSnapshotter()
	a, sink, _ := announcingAgent(t, snap)

	ran := 0
	tool := countingWrite(&ran)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type settled struct {
		result  domain.ToolResult
		outcome dispatchOutcome
	}
	out := make(chan settled, 1)
	go func() {
		result, outcome := a.executeTool(ctx, 0, tool, domain.ToolCall{ID: "call-1", Tool: tool.Name()}, nil)
		out <- settled{result, outcome}
	}()
	awaitSignal(t, snap.entered, "the pre-capture to start")
	testtime.Eventually(t, testtime.Budget(30*time.Second), func() bool {
		return len(sink.snapshotEvents()) > 0
	}, "the capturing notice")
	cancel()

	var got settled
	select {
	case got = <-out:
	case <-time.After(testtime.Budget(30 * time.Second)):
		t.Fatal("timed out waiting for the cancelled call to settle")
	}
	if got.outcome != dispatchCancelled {
		t.Errorf("outcome = %v, want dispatchCancelled", got.outcome)
	}
	if !got.result.IsError || got.result.Content != notRunCancelledContent {
		t.Errorf("result = %+v, want the error result %q", got.result, notRunCancelledContent)
	}
	if ran != 0 {
		t.Errorf("tool runs = %d, want 0: a cancelled capture must not run the call", ran)
	}
	if n := sink.undoErrors(); n != 0 {
		t.Errorf("undo ErrorEvents = %d, want none for a capture the cancel ended", n)
	}
	if phases := snapshotPhases(sink.snapshotEvents()); len(phases) != 1 || phases[0] != domain.SnapshotCapturing {
		t.Errorf("snapshot phases = %v, want [capturing] alone after a cancelled capture", phases)
	}
}

// TestUndoSnapshotParentAndChildAnnounceOnePair: a parent and its delegated child share one
// journal and one announce lock, so when both wait on the same slow pre-capture only one says
// capturing and captured — the child, blocked behind the parent, starts no grace of its own.
func TestUndoSnapshotParentAndChildAnnounceOnePair(t *testing.T) {
	snap := newGatedSnapshotter()
	parent, sink, root := announcingAgent(t, snap)
	child, err := parent.newChildAgent("call_sub", "the delegated task", "")
	if err != nil {
		t.Fatalf("newChildAgent: %v", err)
	}
	if child.journal != parent.journal || child.snapshotAnnounce != parent.snapshotAnnounce {
		t.Fatal("the child does not share the parent's journal and announce lock")
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		executeFake(t, parent, writeThrough(root, "parent.txt", "p\n"))
	}()
	awaitSignal(t, snap.entered, "the parent's pre-capture to start")
	testtime.Eventually(t, testtime.Budget(30*time.Second), func() bool {
		return len(sink.snapshotEvents()) > 0
	}, "the parent's capturing notice")
	go func() {
		defer wg.Done()
		executeFake(t, child, writeThrough(root, "child.txt", "c\n"))
	}()
	// Long enough for a grace the blocked child wrongly started to fire while the capture parks.
	time.Sleep(testtime.Fixed(3 * snapshotGraceForTest))
	close(snap.gate)
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	awaitSignal(t, done, "both calls to finish")

	if phases := snapshotPhases(sink.snapshotEvents()); len(phases) != 2 ||
		phases[0] != domain.SnapshotCapturing || phases[1] != domain.SnapshotCaptured {
		t.Errorf("snapshot phases = %v, want one [capturing captured] pair for the tree", phases)
	}
}

// TestUndoSnapshotSkippedPathIsNamedOnce: a path the pre-capture leaves out for its size is named
// once, for the pending call, with the bound — and not again by a later Exchange's capture.
func TestUndoSnapshotSkippedPathIsNamedOnce(t *testing.T) {
	snap := &gatedSnapshotter{skipped: func(int) []string { return []string{"big.bin"} }}
	a, sink, root := announcingAgent(t, snap)

	executeFake(t, a, writeThrough(root, "first.txt", "one\n"))
	a.turns.closeExchange(context.Background())
	a.turns.openExchange()
	a.journal.BeginGroup()
	executeFake(t, a, writeThrough(root, "second.txt", "two\n"))
	a.turns.closeExchange(context.Background())

	got := sink.snapshotEvents()
	if len(got) != 1 {
		t.Fatalf("snapshot events = %+v, want one skipped event across two Exchanges", got)
	}
	e := got[0]
	if e.Phase != domain.SnapshotSkipped || e.ToolCallID != "call-1" ||
		len(e.Paths) != 1 || e.Paths[0] != "big.bin" || e.Bound != security.MaxSafeReadBytes {
		t.Errorf("skipped event = %+v, want big.bin for call-1 over %d bytes", e, security.MaxSafeReadBytes)
	}
}

// TestUndoSnapshotPathFirstSkippedAtCloseIsNamedOnce: a file the Exchange grew past the bound is
// first left out by the closing capture, which names it with no call id; the next Exchange's
// pre-capture, which leaves it out too, does not name it again.
func TestUndoSnapshotPathFirstSkippedAtCloseIsNamedOnce(t *testing.T) {
	snap := &gatedSnapshotter{skipped: func(n int) []string {
		if n == 1 {
			return nil
		}
		return []string{"grown.bin"}
	}}
	a, sink, root := announcingAgent(t, snap)

	executeFake(t, a, writeThrough(root, "first.txt", "one\n"))
	a.turns.closeExchange(context.Background())
	a.turns.openExchange()
	a.journal.BeginGroup()
	executeFake(t, a, writeThrough(root, "second.txt", "two\n"))
	a.turns.closeExchange(context.Background())

	got := sink.snapshotEvents()
	if len(got) != 1 {
		t.Fatalf("snapshot events = %+v, want one skipped event for the path first left out at close", got)
	}
	e := got[0]
	if e.Phase != domain.SnapshotSkipped || e.ToolCallID != "" || len(e.Paths) != 1 || e.Paths[0] != "grown.bin" {
		t.Errorf("skipped event = %+v, want grown.bin with no call id", e)
	}
	if snap.captures < 3 {
		t.Errorf("captures = %d, want the second Exchange's pre-capture to have run", snap.captures)
	}
}

// TestUndoSnapshotSkippedAtAFailedCloseIsStillNamed: the closing capture succeeds and leaves a path
// out, then the diff fails — the close is reported as today, and the path is still named, since
// the journal already counts it told and no later call names it.
func TestUndoSnapshotSkippedAtAFailedCloseIsStillNamed(t *testing.T) {
	snap := &gatedSnapshotter{
		skipped: func(n int) []string {
			if n == 1 {
				return nil
			}
			return []string{"grown.bin"}
		},
		diffErr: errors.New("diff is wedged"),
	}
	a, sink, root := announcingAgent(t, snap)

	executeFake(t, a, writeThrough(root, "first.txt", "one\n"))
	a.turns.closeExchange(context.Background())

	if n := sink.undoErrors(); n != 1 {
		t.Errorf("undo ErrorEvents = %d, want 1 for the failed close", n)
	}
	got := sink.snapshotEvents()
	if len(got) != 1 || got[0].Phase != domain.SnapshotSkipped || got[0].ToolCallID != "" ||
		len(got[0].Paths) != 1 || got[0].Paths[0] != "grown.bin" {
		t.Errorf("snapshot events = %+v, want one skipped event naming grown.bin with no call id", got)
	}
}
