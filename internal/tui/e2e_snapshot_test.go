package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/gitexec"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/snapshot"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/undo"
)

// ----------------------------------------------------------------------------
// The undo snapshot, driven through the TUI (ADR 0074)
// ----------------------------------------------------------------------------
//
// These tests drive the real Agent through the real seam, as e2e_test.go does, with an undo
// journal wired in through Agent.SetJournal: a capture that takes long enough to say so shows its
// note and is ended by esc twice before the tool runs; a workspace holding a file over the size
// bound shows the note naming the file it leaves out.

// snapshotWaitBudget is the backstop on one driven Exchange. The capturing note is said only after
// the engine's two-second notice grace, so a healthy run spends a little over that; only a run
// that never gets there spends the whole budget.
var snapshotWaitBudget = testtime.Budget(60 * time.Second)

// blockingSnapshotter is an undo.Snapshotter whose Capture blocks until its ctx ends, so a
// pre-capture lasts for as long as the test wants it to. captures counts every Capture called. Diff, ListBlobs and Content are never reached
// by a capture that does not return, and answer empty.
type blockingSnapshotter struct {
	captures atomic.Int32
}

func (s *blockingSnapshotter) Capture(ctx context.Context) (string, []string, error) {
	s.captures.Add(1)
	<-ctx.Done()
	return "", nil, ctx.Err()
}

func (s *blockingSnapshotter) Diff(context.Context, string, string) ([]string, error) {
	return nil, nil
}

func (s *blockingSnapshotter) ListBlobs(context.Context, string) (map[string]string, error) {
	return map[string]string{}, nil
}

func (s *blockingSnapshotter) Content(string, string) ([]byte, bool, error) {
	return nil, false, nil
}

// runExchangeReacting is uiHarness.runExchange with a hook: react sees the Model after every
// folded Msg and the Msg itself, and returns the Model the drive carries on with — the place a
// test presses keys in answer to what the screen just showed. Approval prompts are allowed as
// runExchange allows them. The drive fails the test when no terminal Msg arrives within
// snapshotWaitBudget.
func (h *uiHarness) runExchangeReacting(t *testing.T, ctx context.Context, m Model, eng Engine, text string,
	react func(Model, tea.Msg) Model) (Model, tea.Msg) {
	t.Helper()

	m.transcript.addUser(text, nil)
	cmd, cancel := startExchange(ctx, eng, domain.UserInput{Text: text}, nil, nil, nil)
	defer cancel(nil)
	m.worker.start(cancel, nil)
	m.state = stateRunning
	m.refreshViewport()

	go func() { h.Send(cmd()) }()

	backstop := time.NewTimer(snapshotWaitBudget)
	defer backstop.Stop()
	for {
		var msg tea.Msg
		select {
		case msg = <-h.inbox:
		case <-backstop.C:
			t.Fatalf("no terminal Msg within %s; transcript:\n%s", snapshotWaitBudget, plainTranscript(m))
			return m, nil
		}
		next, cmd := stepCmd(t, m, msg)
		m = next
		switch msg.(type) {
		case approvalReqMsg:
			h.approvals++
			m = step(t, m, approvalArmedMsg{seq: m.approvalSeq})
			m = step(t, m, tea.KeyPressMsg{Code: 'a'})
		case exchangeDoneMsg, cancelledMsg, errMsg:
			return runWrites(t, m, cmd), msg
		}
		m = react(m, msg)
	}
}

// isSnapshotPhase reports whether msg carries the snapshot event's phase.
func isSnapshotPhase(msg tea.Msg, phase domain.SnapshotPhase) bool {
	ev, ok := msg.(eventMsg)
	if !ok {
		return false
	}
	snap, ok := ev.Event.(domain.SnapshotEvent)
	return ok && snap.Phase == phase
}

// TestE2EUndoSnapshotSlowCaptureEndsOnEsc drives a write whose undo snapshot does not finish: the
// transcript shows the capturing note, esc twice stops the run, the write never runs and no red
// undo line appears.
func TestE2EUndoSnapshotSlowCaptureEndsOnEsc(t *testing.T) {
	t.Parallel()
	srv := stubllm.New(t, stubllm.Script{Model: "test-model", Turns: []stubllm.Turn{
		{Text: narrationText, ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "write_file", Arguments: writeFileArgs}}},
	}})
	workspace := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	bridge := NewBridge()
	h := newUIHarness()
	bridge.Bind(h)
	eng := newE2EEngine(t, srv.URL, "test-model", "", workspace, bridge.Sink(), bridge.Approver())
	snap := &blockingSnapshotter{}
	eng.SetJournal(undo.New(undo.WithSnapshotter(snap), undo.WithWorkspace(workspace)), "")
	m := step(t, newModel(ctx, eng, e2eOptions(srv.URL, workspace), nil), tea.WindowSizeMsg{Width: 100, Height: 30})
	capturingNote := domain.SnapshotEvent{Phase: domain.SnapshotCapturing}.Notice() + snapshotStopHint
	var shownBeforeEsc bool

	m, term := h.runExchangeReacting(t, ctx, m, eng, "create a greeting file", func(m Model, msg tea.Msg) Model {
		if !isSnapshotPhase(msg, domain.SnapshotCapturing) {
			return m
		}
		shownBeforeEsc = strings.Contains(plainTranscript(m), capturingNote)
		m = step(t, m, keyEsc())
		return step(t, m, keyEsc())
	})

	if !shownBeforeEsc {
		t.Errorf("the transcript did not show %q before esc; transcript:\n%s", capturingNote, plainTranscript(m))
	}
	if _, ok := term.(cancelledMsg); !ok {
		t.Fatalf("terminal Msg = %T, want cancelledMsg", term)
	}
	if m.state != stateIdle {
		t.Errorf("final state = %v, want idle", m.state)
	}
	if got := snap.captures.Load(); got != 1 {
		t.Errorf("captures = %d, want 1 (the pre-capture, and no closing capture over a cancelled one)", got)
	}
	if _, err := os.Stat(filepath.Join(workspace, greetingFileName)); !os.IsNotExist(err) {
		t.Errorf("stat %s = %v, want not-exist: the write ran after its snapshot was cancelled", greetingFileName, err)
	}
	transcript := plainTranscript(m)
	if strings.Contains(transcript, "undo: ") {
		t.Errorf("the transcript shows an undo error line after a cancelled snapshot:\n%s", transcript)
	}
	if strings.Contains(transcript, "undo snapshot taken") {
		t.Errorf("the transcript says the snapshot was taken after it was cancelled:\n%s", transcript)
	}
}

// TestE2EUndoSnapshotNamesOverBoundFile drives a write in a workspace holding a sparse file over
// the size bound, through the real snapshot store: the transcript names the file left out, once,
// and the write still runs.
func TestE2EUndoSnapshotNamesOverBoundFile(t *testing.T) {
	t.Parallel()
	srv := stubllm.New(t, stubllm.Script{Model: "test-model", Turns: []stubllm.Turn{
		{Text: narrationText, ToolCalls: []stubllm.ToolCall{{ID: "call_1", Name: "write_file", Arguments: writeFileArgs}}},
		{When: &stubllm.Match{ToolResult: "write_file"}, Text: finalMessageText},
	}})
	workspace := t.TempDir()
	const bigFile = "big.bin"
	if err := os.WriteFile(filepath.Join(workspace, bigFile), nil, 0o644); err != nil {
		t.Fatalf("create %s: %v", bigFile, err)
	}
	if err := os.Truncate(filepath.Join(workspace, bigFile), security.MaxSafeReadBytes+1); err != nil {
		t.Fatalf("grow %s past the bound: %v", bigFile, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	journal, reason, err := snapshot.OpenJournal(ctx, gitexec.OS(), t.TempDir(), "s-e2e-snapshot", workspace, true)
	if err != nil {
		t.Fatalf("snapshot.OpenJournal: %v", err)
	}
	if reason != "" {
		t.Skipf("no snapshot store here: %s", reason)
	}
	bridge := NewBridge()
	h := newUIHarness()
	bridge.Bind(h)
	eng := newE2EEngine(t, srv.URL, "test-model", "", workspace, bridge.Sink(), bridge.Approver())
	eng.SetJournal(journal, "")
	m := step(t, newModel(ctx, eng, e2eOptions(srv.URL, workspace), nil), tea.WindowSizeMsg{Width: 100, Height: 30})
	skippedNote := domain.SnapshotEvent{
		Phase: domain.SnapshotSkipped,
		Paths: []string{bigFile},
		Bound: security.MaxSafeReadBytes,
	}.Notice()

	m, term := h.runExchange(t, ctx, m, eng, "create a greeting file")

	if _, ok := term.(exchangeDoneMsg); !ok {
		t.Fatalf("terminal Msg = %T, want exchangeDoneMsg", term)
	}
	transcript := plainTranscript(m)
	if got := strings.Count(transcript, skippedNote); got != 1 {
		t.Errorf("the transcript shows %q %d times, want once:\n%s", skippedNote, got, transcript)
	}
	if strings.Contains(transcript, "undo: ") {
		t.Errorf("the transcript shows an undo error line:\n%s", transcript)
	}
	if _, err := os.Stat(filepath.Join(workspace, greetingFileName)); err != nil {
		t.Errorf("stat %s = %v, want the write to have run", greetingFileName, err)
	}
}
