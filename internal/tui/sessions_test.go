package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	lipgloss "charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/format"
	"github.com/airiclenz/apogee/internal/scheme"
	"github.com/airiclenz/apogee/internal/session"
)

// ----------------------------------------------------------------------------
// The /sessions history-browser overlay (session-system plan §7)
// ----------------------------------------------------------------------------

// newBrowserModel builds a ready, idle model wired to a persistence host and a workspace root, so
// the /sessions overlay's workspace filtering is exercisable.
func newBrowserModel(t *testing.T, eng Engine, host *fakeSessionHost, workspace string) Model {
	t.Helper()
	m := newModel(context.Background(), eng, Options{Sessions: host, Workspace: workspace, UI: testUIPrefs}, nil)
	return step(t, m, tea.WindowSizeMsg{Width: 100, Height: 30})
}

// openBrowser drives /sessions to completion: it submits the command, runs the List Cmd off the
// loop, and folds the resulting sessionListMsg — so the returned model has the overlay open (or
// the empty/error note folded, when nothing opened).
func openBrowser(t *testing.T, m Model) Model {
	t.Helper()
	m.input.SetValue("/sessions")
	m, cmd := stepCmd(t, m, keyEnter())
	if cmd == nil {
		t.Fatal("/sessions dispatched no List Cmd")
	}
	return step(t, m, untickedMsg(t, cmd)) // the loading row's wait batched the spinner's first tick on
}

// keyCtrl is a control chord on a letter — the shape the three browse verbs took when the letters
// became the filter's (^r rename, ^d delete, ^a this/all). It carries no Text, exactly as bubbletea
// reports a real chord, which is what keeps a verb out of the filter it sits beside.
func keyCtrl(r rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl} }

// typeIntoBrowser presses one printable key per rune, the way a human types into the open overlay —
// through Update, so the routing under test is the real one.
func typeIntoBrowser(t *testing.T, m Model, text string) Model {
	t.Helper()
	for _, r := range text {
		m = step(t, m, keyRune(r))
	}
	return m
}

// foldResume folds a sessionLoadedMsg and drains the record writes behind it. The resume adopts the
// loaded id through the write queue now (sessions.go), so a test that asserts on the host's active
// session — or drives a save against it — has to let the queue settle first.
func foldResume(t *testing.T, m Model, loadCmd tea.Cmd) Model {
	t.Helper()
	m, cmd := stepCmd(t, m, untickedMsg(t, loadCmd))
	return runWrites(t, m, cmd)
}

// storeMeta seeds one record into the fake host with the given browsable metadata and transcript
// blob, so the browser can list, load, delete, and rename it.
func storeMeta(h *fakeSessionHost, id, title, workspace string, updated time.Time, ctxUsed int, blob []byte) {
	h.seed(session.Record{
		Meta: session.Meta{
			ID:        id,
			Title:     title,
			Workspace: workspace,
			UpdatedAt: updated,
			CtxUsed:   ctxUsed,
			UserMsgs:  1,
		},
		Transcript: blob,
		Session:    domain.Session{},
	})
}

// Opening /sessions lists the stored metas filtered to the current workspace, newest first; the
// ^a toggle widens the view to every workspace.
func TestSessionBrowserListsAndTogglesWorkspace(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	now := time.Now()
	storeMeta(host, "a-old", "older here", "/ws/a", now.Add(-2*time.Hour), 0, nil)
	storeMeta(host, "a-new", "newer here", "/ws/a", now.Add(-1*time.Minute), 0, nil)
	storeMeta(host, "b-one", "other project", "/ws/b", now.Add(-30*time.Minute), 0, nil)

	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	if !m.sessionBrowser.open {
		t.Fatal("browser did not open over a non-empty store")
	}
	vis := m.sessionBrowser.visible(m.opts.Workspace)
	if len(vis) != 2 {
		t.Fatalf("current-workspace view = %d rows, want 2 (the /ws/a sessions)", len(vis))
	}
	if vis[0].ID != "a-new" || vis[1].ID != "a-old" {
		t.Errorf("current-workspace order = [%s %s], want newest-first [a-new a-old]", vis[0].ID, vis[1].ID)
	}

	// ^a widens to all workspaces — the /ws/b session now appears too.
	m = step(t, m, keyCtrl('a'))
	if !m.sessionBrowser.allWorkspaces {
		t.Fatal("^a did not toggle to the all-workspaces view")
	}
	if got := len(m.sessionBrowser.visible(m.opts.Workspace)); got != 3 {
		t.Errorf("all-workspaces view = %d rows, want 3", got)
	}
}

// The open overlay renders above the input: its title, the scope, a session row, and the key
// legend all appear in the View (a smoke test that the pane composes without panicking).
func TestSessionBrowserRendersPane(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "render me", "/ws/a", time.Now().Add(-5*time.Minute), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	got := plain(m.View())
	for _, want := range []string{"saved sessions", "this workspace", "render me", "5m ago", "1 msg", "esc close"} {
		if !strings.Contains(got, want) {
			t.Errorf("open browser View missing %q:\n%s", want, got)
		}
	}
}

// A completely empty store opens no overlay and notes it instead.
func TestSessionBrowserEmptyStoreNotesNoOverlay(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	if m.sessionBrowser.open {
		t.Error("browser opened over an empty store; want no overlay")
	}
	if !hasEntry(m, entryNote, "no saved sessions") {
		t.Error("empty store did not note 'no saved sessions'")
	}
}

// The resume happy path: enter loads the selected record, restores it into the live engine,
// repaints its scrollback closed by a "resumed:" note, relights the gauge, and — because Load
// activates the session — routes subsequent saves to the loaded id.
//
// The route it drives is [Model.acceptBrowser], the pane's ONE accept, which the pointer spells too
// (handleBrowserClick, mouse.go): this is the binding that a click and an ⏎ resume the same record
// the same way, so the extraction cannot quietly grow a second reading of it.
func TestSessionBrowserResumeHappyPath(t *testing.T) {
	t.Parallel()
	var src transcript
	src.addUser("what is the capital of france", nil)
	src.apply(domain.MessageEvent{Text: "Paris."})
	blob, err := encodeTranscript(&src)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	marker := domain.Session{Version: domain.SessionVersion, State: []byte(`{"k":1}`)}

	host := &fakeSessionHost{}
	host.seed(session.Record{
		Meta:       session.Meta{ID: "sess-1", Title: "france question", Workspace: "/ws/a", UpdatedAt: time.Now(), CtxUsed: 8192, UserMsgs: 1},
		Transcript: blob,
		Session:    marker,
	})
	eng := &fakeEngine{}
	m := newBrowserModel(t, eng, host, "/ws/a")
	m = openBrowser(t, m)

	// enter dispatches the Load Cmd (which activates the record); folding it restores + repaints.
	m, cmd := stepCmd(t, m, keyEnter())
	if cmd == nil {
		t.Fatal("enter dispatched no Load Cmd")
	}
	if m.sessionBrowser.open {
		t.Error("browser stayed open after enter; want it closed while the record loads")
	}
	m = foldResume(t, m, cmd) // fold sessionLoadedMsg → resumeLoaded, then land its queued Activate

	if got := eng.restores(); len(got) != 1 || string(got[0].State) != `{"k":1}` {
		t.Fatalf("RestoreSession calls = %v, want exactly the loaded record's Session", got)
	}
	if !hasEntry(m, entryUser, "what is the capital of france") {
		t.Error("resumed transcript did not repaint the stored user message")
	}
	if !hasEntry(m, entryNote, "resumed: france question") {
		t.Error("resume did not close with a 'resumed: <title>' note")
	}
	if m.ctxUsed != 8192 {
		t.Errorf("ctxUsed after resume = %d, want the stored 8192 (gauge relight)", m.ctxUsed)
	}
	if m.transcript.entries[0].kind != entryStartup {
		t.Error("the start-up box was not re-seeded at the head of the resumed view")
	}

	// The successful resume activated the loaded record: a subsequent per-Turn save targets the
	// loaded id, not a fresh one.
	m = driveOneSave(t, m, domain.Session{})
	calls := host.savedCalls()
	if len(calls) == 0 || calls[len(calls)-1].id != "sess-1" {
		t.Errorf("post-resume save id = %v, want the loaded 'sess-1'", calls)
	}
	// …and that save carries the conversation, not the resume notice: the notice is display-only,
	// re-derived from the record every time it is opened.
	saved := calls[len(calls)-1].transcript
	if strings.Contains(string(saved), "resumed:") {
		t.Errorf("the saved record carries the resume notice: %s", saved)
	}
	if !strings.Contains(string(saved), "what is the capital of france") {
		t.Errorf("the saved record lost the replayed conversation: %s", saved)
	}
}

// Resume-time notices never accumulate in the record. Opening the SAME session twice — each time
// resuming, then saving what the view holds back over the record — leaves the stored scrollback
// exactly as the conversation left it, while the human still sees the notices on every reopen. This
// is the defect the issue register records: they used to persist, so a record collected one more
// "resumed:" line per resume, forever. The workspace loads a context file here too, because the
// "context: …" notice the restore reprints is re-derived exactly as the resume line is and must
// compound no more than it.
func TestSessionBrowserResumeNotesDoNotAccumulate(t *testing.T) {
	t.Parallel()
	var src transcript
	src.addUser("what is the capital of france", nil)
	src.apply(domain.MessageEvent{Text: "Paris."})
	blob, err := encodeTranscript(&src)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "france question", "/ws/a", time.Now(), 0, blob)

	for round := 1; round <= 2; round++ {
		m := newBrowserModel(t, &fakeEngine{contextReport: loadedReport()}, host, "/ws/a")
		m = openBrowser(t, m)
		m, cmd := stepCmd(t, m, keyEnter())
		if cmd == nil {
			t.Fatalf("round %d: enter dispatched no Load Cmd", round)
		}
		m = foldResume(t, m, cmd) // fold sessionLoadedMsg → resumeLoaded, then land its queued Activate
		if !hasEntry(m, entryNote, "resumed: france question") {
			t.Fatalf("round %d: the human was not shown the resume notice", round)
		}
		if !slices.Contains(sessionLogNotes(m), "context: AGENTS.md (3.1 KiB)") {
			t.Fatalf("round %d: the human was not shown the context-files notice in the session log", round)
		}
		// A per-Turn save writes the resumed view back over the record — which is exactly what the
		// next round loads, so anything persisted here compounds.
		driveOneSave(t, m, domain.Session{})
		calls := host.savedCalls()
		storeMeta(host, "sess-1", "france question", "/ws/a", time.Now(), 0, calls[len(calls)-1].transcript)
	}

	rec, err := host.Load("sess-1")
	if err != nil {
		t.Fatalf("load after two resumes: %v", err)
	}
	entries, err := decodeTranscript(rec.Transcript)
	if err != nil {
		t.Fatalf("decode after two resumes: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("record holds %d entries after two resumes; want the original 2 (user + assistant): %+v", len(entries), entries)
	}
	for _, e := range entries {
		if e.kind == entryNote || e.kind == entrySessionLog {
			t.Errorf("record accumulated a note entry: %q %q", e.text, e.notes)
		}
	}
}

// A resumed record whose stored snapshot is a mid-Exchange session (InExchange true after the
// restore) gets the interrupted note appended.
func TestSessionBrowserResumeInterruptedNote(t *testing.T) {
	t.Parallel()
	var src transcript
	src.addUser("start a long task", nil)
	blob, err := encodeTranscript(&src)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "long task", "/ws/a", time.Now(), 0, blob)
	eng := &fakeEngine{inExchange: true} // the restored snapshot is mid-Exchange
	m := newBrowserModel(t, eng, host, "/ws/a")
	m = openBrowser(t, m)

	m, cmd := stepCmd(t, m, keyEnter())
	m = foldResume(t, m, cmd)

	if !hasEntry(m, entryNote, interruptedNote) {
		t.Error("a mid-Exchange resume did not append the interrupted note")
	}
}

// noteIndexes lists the positions of every note carrying want. The resume notices are read by COUNT
// and by ORDER as well as by presence — a reopen must not stack a second copy of one, and the two a
// progress-saved mid-Exchange record carries each say their own thing in their own place — and only
// the positions answer all three.
func noteIndexes(m Model, want string) []int {
	var at []int
	for i, e := range m.transcript.entries {
		if e.kind == entryNote && e.text == want {
			at = append(at, i)
		}
	}
	return at
}

// A record written while a delegation was still running (the progress save) comes back with tool
// calls stored open; the replay closes them and says so once, in the note that explains what the
// ✓-less rows now mean. It is its OWN note: a record can be progress-saved without being
// mid-Exchange (the Turn ended before the write reached disk) and mid-Exchange without holding an
// open call (a cancel between two Turns), so the two notices are pinned independently — and where
// both apply, the scrollback's own note leads and the engine's follows.
func TestSessionBrowserResumeProgressSavedNote(t *testing.T) {
	t.Parallel()
	blobFor := func(t *testing.T, openDelegation bool) []byte {
		t.Helper()
		var src transcript
		src.addUser("survey the tests", nil)
		if openDelegation {
			subAgentCall(&src, "s1", "survey", 0)
		} else {
			readCall(&src, "r1", "a.go", 1, 5, 0)
		}
		blob, err := encodeTranscript(&src)
		if err != nil {
			t.Fatalf("encode: %v", err)
		}
		return blob
	}

	for _, tc := range []struct {
		name            string
		openDelegation  bool
		inExchange      bool
		wantProgress    bool
		wantInterrupted bool
	}{
		{name: "a delegation caught mid-run", openDelegation: true, wantProgress: true},
		{
			name:           "a delegation caught mid-run, mid-Exchange",
			openDelegation: true, inExchange: true, wantProgress: true, wantInterrupted: true,
		},
		{name: "nothing left open", openDelegation: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := &fakeSessionHost{}
			storeMeta(host, "sess-1", "long task", "/ws/a", time.Now(), 0, blobFor(t, tc.openDelegation))
			m := newBrowserModel(t, &fakeEngine{inExchange: tc.inExchange}, host, "/ws/a")
			m = openBrowser(t, m)

			m, cmd := stepCmd(t, m, keyEnter())
			m = foldResume(t, m, cmd)

			progress, interrupted := noteIndexes(m, progressSavedNote), noteIndexes(m, interruptedNote)
			if want := boolToCount(tc.wantProgress); len(progress) != want {
				t.Errorf("progressSavedNote appeared %d times, want %d", len(progress), want)
			}
			if want := boolToCount(tc.wantInterrupted); len(interrupted) != want {
				t.Errorf("interruptedNote appeared %d times, want %d", len(interrupted), want)
			}
			if len(progress) == 1 && len(interrupted) == 1 && progress[0] > interrupted[0] {
				t.Errorf("the notes read %d (progress) then %d (interrupted); the scrollback's own note leads",
					progress[0], interrupted[0])
			}
		})
	}
}

// boolToCount reads a "the note is there" expectation as the number of copies of it the scrollback
// must hold — which is one or none, never more, because every resume notice is ephemeral.
func boolToCount(present bool) int {
	if present {
		return 1
	}
	return 0
}

// A RestoreSession failure leaves the view and the live engine untouched (the locked error rule):
// the outgoing conversation stays painted, no start-up box is re-seeded, and only an honest
// failure note is added.
func TestSessionBrowserResumeErrorLeavesViewUntouched(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "corrupt one", "/ws/a", time.Now(), 0, nil)
	eng := &fakeEngine{restoreFn: func(domain.Session) error { return errors.New("bad snapshot") }}
	m := newBrowserModel(t, eng, host, "/ws/a")
	seedConversation(&m) // a live conversation the failed resume must not disturb
	before := len(m.transcript.entries)

	m = openBrowser(t, m)
	m, cmd := stepCmd(t, m, keyEnter())
	m = step(t, m, untickedMsg(t, cmd))

	if !hasEntry(m, entryUser, seededUserText) {
		t.Error("the failed resume wiped the outgoing conversation; the view must be left untouched")
	}
	if hasEntry(m, entryNote, "resumed: corrupt one") {
		t.Error("a failed restore still claimed to resume")
	}
	if !hasEntry(m, entryNote, "could not restore session: bad snapshot") {
		t.Error("a failed restore did not note the failure")
	}
	// The view only grew by the failure note — the scrollback was not reset and re-seeded.
	if len(m.transcript.entries) != before+1 {
		t.Errorf("transcript entries = %d, want %d (+1 failure note only)", len(m.transcript.entries), before+1)
	}
}

// A browser resume whose RestoreSession fails must leave the host's ACTIVE session untouched, so
// subsequent per-Turn saves keep targeting the original session's file rather than the just-loaded
// one. Load reads the record without activating; only a confirmed restore activates it.
func TestSessionBrowserResumeErrorLeavesActiveSessionUntouched(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	host.activeID = "current" // the live conversation's file, the one saves must keep targeting
	storeMeta(host, "sess-1", "corrupt one", "/ws/a", time.Now(), 0, nil)
	eng := &fakeEngine{restoreFn: func(domain.Session) error { return errors.New("bad snapshot") }}
	m := newBrowserModel(t, eng, host, "/ws/a")
	seedConversation(&m)

	m = openBrowser(t, m)
	m, cmd := stepCmd(t, m, keyEnter())
	m = foldResume(t, m, cmd) // fold sessionLoadedMsg → resumeLoaded, RestoreSession fails

	if host.ActiveID() != "current" {
		t.Errorf("active session after a failed restore = %q, want the untouched %q", host.ActiveID(), "current")
	}

	// A per-Turn save now still writes to the original session, not the loaded sess-1.
	m = driveOneSave(t, m, domain.Session{})
	calls := host.savedCalls()
	if len(calls) == 0 || calls[len(calls)-1].id != "current" {
		t.Errorf("post-failed-resume save id = %v, want the original 'current'", calls)
	}
}

// A /sessions resume of a record another apogee has open is refused at the host's Load, and the
// browser says so with the host's own line — the ratified refusal, naming the fork as the way to
// work alongside — while the view and the active session stay exactly as they were (apogee-3b3).
// The refusal crosses the seam as a plain error: the renderer prints it, it never spells it.
func TestSessionBrowserResumeOfAHeldSessionNotesAndStays(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	host.activeID = "current"
	storeMeta(host, "sess-1", "held elsewhere", "/ws/a", time.Now(), 0, nil)
	host.loadErr = &session.HeldError{ID: "sess-1", PID: 4242}
	eng := &fakeEngine{}
	m := newBrowserModel(t, eng, host, "/ws/a")
	seedConversation(&m)
	before := len(m.transcript.entries)

	m = openBrowser(t, m)
	m, cmd := stepCmd(t, m, keyEnter())
	m = foldResume(t, m, cmd)

	want := "could not load session: session sess-1 is open in another apogee (pid 4242) — fork it to work alongside"
	if !hasEntry(m, entryNote, want) {
		t.Errorf("a refused resume did not note the host's line; want %q in %v", want, noteTexts(m))
	}
	if len(eng.restores()) != 0 {
		t.Error("a refused load still reached RestoreSession")
	}
	if !hasEntry(m, entryUser, seededUserText) || len(m.transcript.entries) != before+1 {
		t.Errorf("the refused resume disturbed the view: entries = %d, want %d (+1 note only)", len(m.transcript.entries), before+1)
	}
	if host.ActiveID() != "current" {
		t.Errorf("active session after a refused resume = %q, want the untouched %q", host.ActiveID(), "current")
	}
}

// A /sessions delete of a record another apogee has open is refused by the host and noted with the
// same line; the row stays on the re-list and the browser stays open over it (apogee-3b3).
func TestSessionBrowserDeleteOfAHeldSessionNotesAndStays(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	now := time.Now()
	storeMeta(host, "sess-1", "held elsewhere", "/ws/a", now, 0, nil)
	storeMeta(host, "sess-2", "another one", "/ws/a", now.Add(-time.Hour), 0, nil)
	host.deleteErr = &session.HeldError{ID: "sess-1", PID: 4242}
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m) // sess-1 is newest, so it is selected first

	m = step(t, m, keyCtrl('d'))
	m, cmd := stepCmd(t, m, keyRune('y'))
	if cmd == nil {
		t.Fatal("y dispatched no record write")
	}
	m = runWrites(t, m, cmd) // the delete, then the re-list it carries

	want := "could not delete session: session sess-1 is open in another apogee (pid 4242) — fork it to work alongside"
	if !hasEntry(m, entryNote, want) {
		t.Errorf("a refused delete did not note the host's line; want %q in %v", want, noteTexts(m))
	}
	if _, kept := host.stored["sess-1"]; !kept {
		t.Error("the refused delete removed the record anyway")
	}
	if !m.sessionBrowser.open {
		t.Error("the browser closed over a refused delete; want it open with the row still listed")
	}
	if rows := m.sessionBrowserView().metas; len(rows) != 2 || rows[0].ID != "sess-1" {
		t.Errorf("rows after the refused delete = %v, want sess-1 still first of two", rows)
	}
}

// A ^r rename of a record another apogee has open is refused by the host and noted with the same
// line as a refused delete; the old title stays on the re-list and the browser stays open over it.
func TestSessionBrowserRenameOfAHeldSessionNotesAndStays(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	now := time.Now()
	storeMeta(host, "sess-1", "held elsewhere", "/ws/a", now, 0, nil)
	storeMeta(host, "sess-2", "another one", "/ws/a", now.Add(-time.Hour), 0, nil)
	host.renameErr = &session.HeldError{ID: "sess-1", PID: 4242}
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m) // sess-1 is newest, so it is selected first

	m = step(t, m, keyCtrl('r'))
	for _, r := range " v2" {
		m = step(t, m, keyRune(r))
	}
	m, cmd := stepCmd(t, m, keyEnter())
	if cmd == nil {
		t.Fatal("committing the rename dispatched no record write")
	}
	m = runWrites(t, m, cmd) // the rename, then the re-list it carries

	want := "could not rename session: session sess-1 is open in another apogee (pid 4242) — fork it to work alongside"
	if !hasEntry(m, entryNote, want) {
		t.Errorf("a refused rename did not note the host's line; want %q in %v", want, noteTexts(m))
	}
	if got := host.stored["sess-1"].Meta.Title; got != "held elsewhere" {
		t.Errorf("the refused rename changed the stored title to %q", got)
	}
	if !m.sessionBrowser.open {
		t.Error("the browser closed over a refused rename; want it open with the row still listed")
	}
	if rows := m.sessionBrowserView().metas; len(rows) != 2 || rows[0].ID != "sess-1" || rows[0].Title != "held elsewhere" {
		t.Errorf("rows after the refused rename = %v, want sess-1 still first of two under its old title", rows)
	}
}

// ⏎ on the current session's own row reloads it without a refusal: the hold guards against OTHER
// instances, so the host neither probes nor refuses an id it holds itself — the browser path notes
// the resume and nothing about another apogee.
func TestSessionBrowserResumeOfTheCurrentSessionReloads(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	host.activeID = "sess-1"
	storeMeta(host, "sess-1", "the current one", "/ws/a", time.Now(), 0, nil)
	eng := &fakeEngine{}
	m := newBrowserModel(t, eng, host, "/ws/a")

	m = openBrowser(t, m)
	m, cmd := stepCmd(t, m, keyEnter())
	m = foldResume(t, m, cmd)

	if !hasEntry(m, entryNote, "") {
		t.Fatal("the self-resume folded no note at all")
	}
	for _, text := range noteTexts(m) {
		if strings.Contains(text, "could not load session") || strings.Contains(text, "another apogee") {
			t.Errorf("the self-resume was refused: %q", text)
		}
	}
	if len(eng.restores()) != 1 {
		t.Errorf("RestoreSession calls = %d, want 1 for the reload", len(eng.restores()))
	}
	if host.ActiveID() != "sess-1" {
		t.Errorf("active session after the self-resume = %q, want sess-1", host.ActiveID())
	}
}

// d arms an inline confirm and y deletes; deleting the ACTIVE session rotates the host and notes
// that the live conversation lives on.
func TestSessionBrowserDeleteActiveRotates(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	now := time.Now()
	storeMeta(host, "sess-1", "the active one", "/ws/a", now, 0, nil)
	storeMeta(host, "sess-2", "another one", "/ws/a", now.Add(-time.Hour), 0, nil)
	host.activeID = "sess-1" // sess-1 is the live conversation's file

	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m) // sess-1 is newest, so it is selected first

	m = step(t, m, keyCtrl('d'))
	if !m.sessionBrowser.confirming {
		t.Fatal("^d did not arm the delete confirm")
	}
	m, cmd := stepCmd(t, m, keyRune('y'))
	if cmd == nil {
		t.Fatal("y dispatched no record write")
	}
	if !hasEntry(m, entryNote, "current session's file deleted — it lives on in memory; the next turn saves it as a new session") {
		t.Error("deleting the active session did not note that the conversation lives on")
	}
	m = runWrites(t, m, cmd) // the rotate, then the delete, then the re-list it carries
	if host.rotateCount() != 1 {
		t.Errorf("Rotate calls after deleting the active session = %d, want 1", host.rotateCount())
	}
	if _, gone := host.stored["sess-1"]; gone {
		t.Error("the deleted session still exists in the store")
	}
	if !m.sessionBrowser.open {
		t.Error("the browser closed even though sess-2 remains")
	}
}

// Deleting the ACTIVE session retires its id through the write queue, not on the keypress. Run
// straight through, the Rotate overtook whatever the queue was holding: a save already in flight
// reached an already-inactive host and minted a SECOND record for the live conversation — the same
// duplicate `/clear` used to file — and the delete then removed the wrong one of the two (audit
// 2026-08-01 follow-up, action item 1). Asserted at the fold layer, because the recording host
// serialises its own calls under one mutex and so cannot see the collision: the rotate must WAIT for
// the in-flight save and still precede the delete.
func TestSessionBrowserDeleteActiveQueuesTheRotate(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	now := time.Now()
	storeMeta(host, "sess-1", "the active one", "/ws/a", now, 0, nil)
	storeMeta(host, "sess-2", "another one", "/ws/a", now.Add(-time.Hour), 0, nil)
	host.activeID = "sess-1" // sess-1 is the live conversation's file

	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	seedConversation(&m)
	m = openBrowser(t, m) // sess-1 is newest, so it is selected first

	// A per-Turn save goes out and is left in flight: its Cmd is held rather than run.
	m, saveCmd := stepCmd(t, m, turnSnapshotMsg{Sess: domain.Session{State: json.RawMessage(`{"n":1}`)}})
	if saveCmd == nil {
		t.Fatal("the per-Turn snapshot scheduled no save")
	}

	m = step(t, m, keyCtrl('d'))
	m, cmd := stepCmd(t, m, keyRune('y'))
	if cmd != nil {
		t.Fatal("deleting the active session dispatched a record write beside the in-flight save")
	}
	if host.rotateCount() != 0 {
		t.Fatalf("Rotate calls while a save was in flight = %d; want 0 — the rotate is a queued write", host.rotateCount())
	}
	if len(m.pendingWrites) != 2 || m.pendingWrites[0].kind != writeRotate || m.pendingWrites[1].kind != writeDelete {
		t.Fatalf("pending writes = %+v; want the rotate then the delete, both behind the save", m.pendingWrites)
	}

	// Draining lands the save under the id it was dispatched against, then the retirement, then the
	// removal — one record for the conversation being deleted, not two.
	m, cmd = stepCmd(t, m, cmdMsg(saveCmd))
	m = runWrites(t, m, cmd)
	if n := len(m.pendingWrites); n != 0 {
		t.Errorf("pending writes after the drain = %d; want an empty queue", n)
	}
	calls := host.savedCalls()
	if len(calls) != 1 || calls[0].id != "sess-1" {
		t.Fatalf("saves = %+v; want the single in-flight one, under the active id it was dispatched against", calls)
	}
	if host.rotateCount() != 1 {
		t.Errorf("Rotate calls once the queue drained = %d; want 1", host.rotateCount())
	}
	if host.ActiveID() != "" {
		t.Errorf("active id after the drain = %q; want the deleted session's id retired", host.ActiveID())
	}
	if _, ok := host.stored["sess-1"]; ok {
		t.Error("the deleted session is still in the store")
	}
}

// A resume adopts the loaded record's id through the write queue too. Applied on the Update
// goroutine, the Activate jumped every write the queue was holding, so the OUTGOING conversation's
// coalesced save then went out against the record just resumed — the loaded session's transcript and
// engine state overwritten by the conversation the human was leaving (audit 2026-08-01 follow-up,
// action item 1). The queued save must land in the OUTGOING file, and only then may the loaded id
// become the one saves resolve against.
func TestSessionBrowserResumeQueuesTheActivate(t *testing.T) {
	t.Parallel()
	var src transcript
	src.addUser("what is the capital of france", nil)
	blob, err := encodeTranscript(&src)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	host := &fakeSessionHost{}
	host.activeID = "outgoing" // the conversation being left; its saves must keep targeting it
	storeMeta(host, "sess-1", "france question", "/ws/a", time.Now(), 0, blob)

	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	seedConversation(&m)
	m = openBrowser(t, m)

	// Two saves of the OUTGOING conversation: the first in flight, the second coalesced behind it.
	m, saveCmd := stepCmd(t, m, turnSnapshotMsg{Sess: domain.Session{State: json.RawMessage(`{"n":1}`)}})
	if saveCmd == nil {
		t.Fatal("the per-Turn snapshot scheduled no save")
	}
	m, queued := stepCmd(t, m, turnSnapshotMsg{Sess: domain.Session{State: json.RawMessage(`{"n":2}`)}})
	if queued != nil {
		t.Fatal("a snapshot while a save was in flight dispatched instead of coalescing")
	}

	// Resume sess-1 while both are outstanding.
	m, loadCmd := stepCmd(t, m, keyEnter())
	if loadCmd == nil {
		t.Fatal("enter dispatched no Load Cmd")
	}
	m, cmd := stepCmd(t, m, untickedMsg(t, loadCmd)) // fold sessionLoadedMsg → resumeLoaded
	if cmd != nil {
		t.Fatal("the resume dispatched an Activate beside the in-flight save")
	}
	if host.ActiveID() != "outgoing" {
		t.Fatalf("active id during the drain = %q; want the outgoing session until the queue reaches the Activate", host.ActiveID())
	}
	if len(m.pendingWrites) != 2 || m.pendingWrites[0].kind != writeSave || m.pendingWrites[1].kind != writeActivate {
		t.Fatalf("pending writes = %+v; want the coalesced save then the Activate", m.pendingWrites)
	}

	// Draining lands both outgoing saves in the outgoing file; only then does the resume take effect.
	m, cmd = stepCmd(t, m, cmdMsg(saveCmd))
	m = runWrites(t, m, cmd)
	calls := host.savedCalls()
	if len(calls) != 2 {
		t.Fatalf("saves = %+v; want the in-flight one and the coalesced one", calls)
	}
	for i, c := range calls {
		if c.id != "outgoing" {
			t.Errorf("save %d landed in %q; want the outgoing conversation's own record", i, c.id)
		}
	}
	if host.ActiveID() != "sess-1" {
		t.Errorf("active id after the drain = %q; want the resumed sess-1", host.ActiveID())
	}
}

// ^r opens an inline rename edit; typing then enter commits the new title through Sessions.Rename
// and the re-list repaints it.
func TestSessionBrowserRenameCommits(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "old title", "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	m = step(t, m, keyCtrl('r'))
	if !m.sessionBrowser.renaming {
		t.Fatal("^r did not open the rename edit")
	}
	// The edit pre-fills the current title so the human tweaks rather than retypes; append " v2".
	if m.sessionBrowser.renameBuf.value() != "old title" {
		t.Fatalf("rename buffer = %q, want it pre-filled with the current title", m.sessionBrowser.renameBuf.value())
	}
	for _, r := range " v2" {
		m = step(t, m, keyRune(r))
	}
	m, cmd := stepCmd(t, m, keyEnter())
	if cmd == nil {
		t.Fatal("committing the rename dispatched no Cmd")
	}
	m = step(t, m, cmdMsg(cmd)) // fold the re-list

	if got := host.stored["sess-1"].Meta.Title; got != "old title v2" {
		t.Errorf("stored title after rename = %q, want %q", got, "old title v2")
	}
	if vis := m.sessionBrowser.visible(m.opts.Workspace); len(vis) != 1 || vis[0].Title != "old title v2" {
		t.Errorf("browser row title after rename = %v, want it to show 'old title v2'", vis)
	}
}

// ----------------------------------------------------------------------------
// The name the session goes by, from the browser's two routes (item 1 of the
// session-name plan; autotitle_test.go holds the naming-call half)
// ----------------------------------------------------------------------------

// A resumed record arrives with its name already chosen, so both roads into one name the frame from
// the stored title: the --resume start the composition root hands over, and the /sessions restore.
// The failed restore is the same rule read backwards — nothing was restored, so the conversation that
// is still live is still the one the frame is naming.
func TestSessionNameFollowsResume(t *testing.T) {
	t.Parallel()
	t.Run("the --resume start", func(t *testing.T) {
		t.Parallel()
		host := &fakeSessionHost{}
		opts := Options{Sessions: host, Workspace: "/ws/a", Resumed: &ResumedSession{Title: "an older task"}, UI: testUIPrefs}
		m := newModel(context.Background(), &fakeEngine{}, opts, nil)

		if m.sessionName != "an older task" {
			t.Errorf("sessionName = %q, want the resumed record's own title", m.sessionName)
		}
	})

	t.Run("the /sessions restore", func(t *testing.T) {
		t.Parallel()
		host := &fakeSessionHost{}
		storeMeta(host, "sess-1", "france question", "/ws/a", time.Now(), 0, nil)
		m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
		m = openBrowser(t, m)

		m, cmd := stepCmd(t, m, keyEnter())
		if cmd == nil {
			t.Fatal("enter dispatched no Load Cmd")
		}
		m = foldResume(t, m, cmd)

		if m.sessionName != "france question" {
			t.Errorf("sessionName = %q, want the restored record's own title", m.sessionName)
		}
	})

	t.Run("a restore that failed", func(t *testing.T) {
		t.Parallel()
		host := &fakeSessionHost{}
		host.activeID = "live" // the conversation that stays live when the restore fails
		storeMeta(host, "sess-1", "corrupt one", "/ws/a", time.Now(), 0, nil)
		eng := &fakeEngine{restoreFn: func(domain.Session) error { return errors.New("bad snapshot") }}
		m := newBrowserModel(t, eng, host, "/ws/a")

		// Name the live conversation first, so what follows is about a name being KEPT rather than
		// about a field that was empty all along.
		m, cmd := sendPrompt(t, m, "/rename the live conversation")
		m = runWrites(t, m, cmd)

		m = openBrowser(t, m)
		m, cmd = stepCmd(t, m, keyEnter())
		m = foldResume(t, m, cmd)

		if !hasEntry(m, entryNote, "could not restore session: bad snapshot") {
			t.Fatal("the restore succeeded; this case's premise is broken")
		}
		if m.sessionName != "the live conversation" {
			t.Errorf("sessionName = %q, want the live conversation's name: nothing was restored", m.sessionName)
		}
	})
}

// The browser's ^r renames ANY row, and only one row is ever the session the frame is naming.
// Renaming a stored one is a change to the store and nothing more: the live conversation keeps its
// own name, because the frame says which session THIS is, not which one was last edited.
func TestBrowserRenameOfInactiveRowLeavesSessionName(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	host.activeID = "live" // the live conversation's record, which the browser is not listing
	storeMeta(host, "stored-1", "an older task", "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")

	m, cmd := sendPrompt(t, m, "/rename the live conversation")
	m = runWrites(t, m, cmd)
	if m.sessionName != "the live conversation" {
		t.Fatalf("sessionName = %q, want the live conversation named before the browser is opened", m.sessionName)
	}

	m = openBrowser(t, m)
	m = step(t, m, keyCtrl('r'))
	retypeRename(&m, "an older task, renamed")
	m, cmd = stepCmd(t, m, keyEnter())
	m = runWrites(t, m, cmd)

	if got := host.stored["stored-1"].Meta.Title; got != "an older task, renamed" {
		t.Fatalf("stored title = %q, want the browser's rename to have landed (nothing else here is proved)", got)
	}
	if m.sessionName != "the live conversation" {
		t.Errorf("sessionName = %q, want the live conversation's name untouched by a stored row's rename", m.sessionName)
	}
}

// esc peels the modal one layer at a time: a live rename edit → the plain row → the overlay closed.
func TestSessionBrowserEscLayers(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "a session", "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	m = step(t, m, keyCtrl('r')) // into rename edit
	m = step(t, m, keyEsc())
	if m.sessionBrowser.renaming {
		t.Fatal("esc did not cancel the rename edit")
	}
	if !m.sessionBrowser.open {
		t.Fatal("esc closed the whole overlay from the rename edit; want it to peel one layer")
	}
	m = step(t, m, keyEsc())
	if m.sessionBrowser.open {
		t.Error("a second esc did not close the overlay")
	}
}

// The overlay is idle-only: an enter while a worker runs never opens it (submit is unreachable, so
// no List Cmd is dispatched).
func TestSessionBrowserRefusesToOpenWhileBusy(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "a session", "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	startStubWorker(t, &m)
	m.input.SetValue("/sessions")

	m, cmd := stepCmd(t, m, keyEnter())
	if m.sessionBrowser.open {
		t.Error("the browser opened while a worker was running")
	}
	if cmd != nil {
		t.Error("a busy /sessions dispatched a Cmd; enter must be a no-op while running")
	}
}

// ----------------------------------------------------------------------------
// The pane opens at once, loading, and fills in when the listing lands
// ----------------------------------------------------------------------------

// beginBrowserOpen submits /sessions and hands back the List Cmd UNRUN, so the frame the pane opens
// on — before the store has answered — can be judged; folding cmdMsg(cmd) is the release. The Cmd
// handed back is the listing alone: the loading row's wait batches the spinner's first tick beside it
// (busyAfterFold), and untickedMsg strips that tick when the release runs it.
func beginBrowserOpen(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	m, cmd := typeCommand(t, m, "/sessions")
	if cmd == nil {
		t.Fatal("/sessions dispatched no List Cmd")
	}
	return m, func() tea.Msg { return untickedMsg(t, cmd) }
}

// browserPaneHolds reports whether any interior line of the open pane reads exactly want.
func browserPaneHolds(t *testing.T, m Model, want string) bool {
	t.Helper()
	return slices.Contains(browserPaneLines(t, m), want)
}

// assertBrowserLoading fails unless the pane is up over its one loading row under the esc-only
// legend.
func assertBrowserLoading(t *testing.T, m Model) {
	t.Helper()
	if !m.sessionBrowser.open {
		t.Fatal("no pane on the frame; want the browser up while the listing is read")
	}
	if !strings.Contains(plain(m.View()), popupLoadingRow) {
		t.Errorf("frame does not hold %q:\n%s", popupLoadingRow, plain(m.View()))
	}
	if !browserPaneHolds(t, m, sessionBrowserCloseEntry) {
		t.Errorf("pane legend is not %q alone: %q", sessionBrowserCloseEntry, browserPaneLines(t, m))
	}
}

// The frame after /sessions + enter already holds the pane — one loading row, the legend naming esc
// alone — before the store has answered; a paste then types no filter, and once the listing folds
// the rows and the full legend take their place.
func TestSessionBrowserOpensLoadingBeforeList(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "render me", "/ws/a", time.Now().Add(-5*time.Minute), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m.opts.UI.Spinner = SpinnerSnake

	m, cmd := beginBrowserOpen(t, m)
	assertBrowserLoading(t, m)
	assertLoadingRowTurns(t, m, func(m Model) []string { return browserPaneLines(t, m) })
	m = step(t, m, tea.PasteMsg{Content: "render"})
	if strings.Contains(plain(m.View()), pickerFilterLead) {
		t.Errorf("a paste while loading typed a filter onto the title row:\n%s", plain(m.View()))
	}
	m = step(t, m, cmdMsg(cmd))

	got := plain(m.View())
	if strings.Contains(got, popupLoadingRow) {
		t.Errorf("the loading row outlived the listing:\n%s", got)
	}
	if !strings.Contains(got, "render me") {
		t.Errorf("the listed session is not on the frame:\n%s", got)
	}
	if !browserPaneHolds(t, m, sessionBrowserHint) {
		t.Errorf("pane legend is not the full one %q: %q", sessionBrowserHint, browserPaneLines(t, m))
	}
}

// assertLoadingRowTurns fails unless the loading pane m paints — its interior lines as pane reads
// them, the marker column trimmed — leads its loading row with the spinner's current frame, the chain
// that turns it is alive, the status line stays blank for a wait the row narrates itself, and two
// ticks later the row carries the new frame.
func assertLoadingRowTurns(t *testing.T, m Model, pane func(Model) []string) {
	t.Helper()
	row := plainGlyph(m) + " " + popupLoadingRow
	if lines := pane(m); !slices.Contains(lines, row) {
		t.Errorf("the pane's loading row is not %q: %q", row, lines)
	}
	if !m.spin.isLive {
		t.Fatal("the pane is loading with no spinner chain alive — its glyph would never turn")
	}
	if phrase := m.busyPhrase(time.Now()); phrase != "" {
		t.Errorf("status line busy form = %q while a pop-up loads, want it blank", phrase)
	}
	ticked := step(t, step(t, m, spinnerTickMsg{gen: m.spin.gen}), spinnerTickMsg{gen: m.spin.gen})
	if plainGlyph(ticked) == plainGlyph(m) {
		t.Fatalf("two ticks left the glyph at %q, want the frame to move", plainGlyph(m))
	}
	turned := plainGlyph(ticked) + " " + popupLoadingRow
	if lines := pane(ticked); !slices.Contains(lines, turned) {
		t.Errorf("two ticks on, the loading row is not %q: %q", turned, lines)
	}
}

// Under `ui.glyphs: safe` the loading row turns the font-safe line — one ASCII cell a frame — and
// measures it as one column, so the word sits one space after it.
func TestPopupLoadingRowSafeGlyphs(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "a session", "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m.th.glyphs = safeGlyphs

	m, _ = beginBrowserOpen(t, m)
	if want := "| " + popupLoadingRow; !browserPaneHolds(t, m, want) {
		t.Errorf("the safe loading row is not %q: %q", want, browserPaneLines(t, m))
	}
	ticked := step(t, m, spinnerTickMsg{gen: m.spin.gen})
	if want := "/ " + popupLoadingRow; !browserPaneHolds(t, ticked, want) {
		t.Errorf("a tick on, the safe loading row is not %q: %q", want, browserPaneLines(t, ticked))
	}
	c, _ := ticked.browserListContent()
	if got := ticked.th.measure.Width(c.spinner.text); got != 1 {
		t.Errorf("the safe frame %q measures %d columns, want 1", c.spinner.text, got)
	}
}

// The loading row paints the frame's own styled run between two faint runs — never one faint wrapper
// around a styled glyph, whose reset would strip the faint from the word after it.
func TestPopupLoadingRowPaintsAdjacentRuns(t *testing.T) {
	t.Parallel()
	m := newBrowserModel(t, &fakeEngine{}, &fakeSessionHost{}, "/ws/a")
	m, _ = beginBrowserOpen(t, m)

	c, _ := m.browserListContent()
	blackFill := lipgloss.NewStyle().Background(m.th.surface)
	row := "  " + c.spinner.text + " " + popupLoadingRow
	want := blackFill.Render(m.th.statusFaint.Render("  ")) + c.spinner.painted +
		blackFill.Render(m.th.statusFaint.Render(" "+popupLoadingRow))
	if got := popupLoadingLine(m.th, c.spinner, blackFill, row); got != want {
		t.Errorf("loading line = %q, want the adjacent runs %q", got, want)
	}
	if !strings.Contains(m.renderSessionBrowser(), c.spinner.painted) {
		t.Errorf("the pane does not paint the spinner's own run %q", c.spinner.painted)
	}
}

// A pop-up loading over a wait that has a word of its own leaves that wait narrating the status line:
// an in-flight /model load keeps `loading <profile>… · <clock>`, its clock unmoved.
func TestPopupLoadingKeepsLoadPhrase(t *testing.T) {
	t.Parallel()
	m, _ := wireLauncher(t, newLauncher())
	m, _ = startLoad(t, m, "alpha")
	since := m.busySince.since

	m.sessionBrowser.open, m.sessionBrowser.loading = true, true
	m = step(t, m, tea.FocusMsg{})

	if want := plainGlyph(m) + " loading alpha… · "; !strings.Contains(busyLeft(m), want) {
		t.Errorf("status line = %q with a pop-up loading over the load, want it to carry %q", busyLeft(m), want)
	}
	if !m.busySince.since.Equal(since) {
		t.Errorf("the load's clock moved from %v to %v when a pop-up began loading", since, m.busySince.since)
	}
}

// esc while the pane is loading closes it, and the listing that lands afterwards changes nothing:
// no pane reappears and no note is added — neither the rows of a full store nor the note an empty
// or failing one would have raised.
func TestSessionBrowserEscWhileLoadingDropsReply(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		seed    bool
		listErr error
	}{
		{name: "rows", seed: true},
		{name: "empty store"},
		{name: "list error", listErr: errors.New("disk on fire")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := &fakeSessionHost{listErr: tc.listErr}
			if tc.seed {
				storeMeta(host, "sess-1", "a session", "/ws/a", time.Now(), 0, nil)
			}
			m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
			m, cmd := beginBrowserOpen(t, m)
			m = step(t, m, keyEsc())
			if m.sessionBrowser.open {
				t.Fatal("esc did not close the loading pane")
			}
			before := len(m.transcript.entries)

			m = step(t, m, cmdMsg(cmd))

			if m.sessionBrowser.open {
				t.Error("the reply to a closed opening put the pane back up")
			}
			if got := len(m.transcript.entries); got != before {
				t.Errorf("transcript grew from %d to %d entries; a dropped reply notes nothing", before, got)
			}
		})
	}
}

// A reply belonging to an earlier opening is stale: after close-and-reopen, the first opening's
// listing landing leaves the second still loading, and only the second's own listing fills it.
func TestSessionBrowserStaleReplyIgnored(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "a session", "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m, first := beginBrowserOpen(t, m)
	m = step(t, m, keyEsc())
	m, second := beginBrowserOpen(t, m)

	m = step(t, m, cmdMsg(first))

	assertBrowserLoading(t, m)
	m = step(t, m, cmdMsg(second))
	if m.sessionBrowser.loading || len(m.sessionBrowser.metas) != 1 {
		t.Errorf("the current opening's listing did not fill the pane: loading=%v metas=%d",
			m.sessionBrowser.loading, len(m.sessionBrowser.metas))
	}
}

// A listing that fails after the instant open closes the pane and notes the failure, as the open
// always has.
func TestSessionBrowserLoadingErrorClosesWithNote(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{listErr: errors.New("disk on fire")}
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m, cmd := beginBrowserOpen(t, m)
	assertBrowserLoading(t, m)

	m = step(t, m, cmdMsg(cmd))

	if m.sessionBrowser.open {
		t.Error("a failed listing left the pane up")
	}
	if !hasEntry(m, entryNote, "could not list sessions: disk on fire") {
		t.Error("a failed listing was not noted")
	}
}

// An empty store found after the instant open closes the pane and notes "no saved sessions".
func TestSessionBrowserLoadingEmptyClosesWithNote(t *testing.T) {
	t.Parallel()
	m := newBrowserModel(t, &fakeEngine{}, &fakeSessionHost{}, "/ws/a")
	m, cmd := beginBrowserOpen(t, m)
	assertBrowserLoading(t, m)

	m = step(t, m, cmdMsg(cmd))

	if m.sessionBrowser.open {
		t.Error("an empty store left the pane up")
	}
	if !hasEntry(m, entryNote, "no saved sessions") {
		t.Error("an empty store did not note 'no saved sessions'")
	}
}

// ----------------------------------------------------------------------------
// The overlay pane spans the full window width (selector-popup plan §2)
// ----------------------------------------------------------------------------

// Every physical line of the open browser pane is exactly the full window width (m.width, 100 at
// the 100×30 harness window) — flush with the input box below it — so the box spans the whole
// terminal rather than stopping at the transcript's right edge or the old 72-column ceiling.
func TestSessionBrowserPaneSpansFullWidth(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "render me", "/ws/a", time.Now().Add(-5*time.Minute), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	wantWidth := m.width // the full window width, matching the input box
	for i, ln := range popupLines(m.renderSessionBrowser()) {
		if w := lipgloss.Width(ln); w != wantWidth {
			t.Errorf("pane line %d is %d cells, want %d: %q", i, w, wantWidth, strip(ln))
		}
	}
}

// A session title wider than the box is truncated, not wrapped: the pane keeps exactly
// 2 borders + title + the row block's blank + one session row + its blank + hint physical lines, and
// the over-wide row ends in an ellipsis.
func TestSessionBrowserLongTitleDoesNotWrap(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", strings.Repeat("verylongtitle ", 12), "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	pane := m.renderSessionBrowser()
	const wantLines = 2 + 1 + 1 + 1 + 1 + 1 // borders + title + blank + one session row + blank + hint
	if got := len(popupLines(pane)); got != wantLines {
		t.Fatalf("pane has %d lines, want %d (a wide title must truncate, not wrap):\n%s",
			got, wantLines, strip(pane))
	}
	if !strings.Contains(strip(pane), "…") {
		t.Errorf("the over-wide title row was not truncated to an ellipsis:\n%s", strip(pane))
	}
}

// With more than maxSessionRows sessions the pane still scrolls a window around the selection: its
// physical line count is capped at 2 borders + title + the row block (its two blanks and
// maxSessionRows rows) + hint, never the full list.
func TestSessionBrowserWindowsLongList(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	now := time.Now()
	for i := 0; i < maxSessionRows+5; i++ {
		storeMeta(host, fmt.Sprintf("sess-%02d", i), fmt.Sprintf("session %d", i), "/ws/a",
			now.Add(-time.Duration(i)*time.Minute), 0, nil)
	}
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	pane := m.renderSessionBrowser()
	const wantLines = 2 + 1 + 1 + maxSessionRows + 1 + 1 // borders + title + blank + capped rows + blank + hint
	if got := len(popupLines(pane)); got != wantLines {
		t.Errorf("pane has %d lines, want %d (a long list must window to maxSessionRows):\n%s",
			got, wantLines, strip(pane))
	}
}

// ----------------------------------------------------------------------------
// Pure row-formatting helpers
// ----------------------------------------------------------------------------

func TestRelativeTime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		when time.Time
		want string
	}{
		{"zero is unknown", time.Time{}, "unknown"},
		{"seconds ago is just now", now.Add(-30 * time.Second), "just now"},
		{"minutes", now.Add(-5 * time.Minute), "5m ago"},
		{"hours", now.Add(-3 * time.Hour), "3h ago"},
		{"days", now.Add(-2 * 24 * time.Hour), "2d ago"},
		{"weeks", now.Add(-3 * 7 * 24 * time.Hour), "3w ago"},
		// A record stamped ahead of the wall clock (skew, an NTP step back, a restored snapshot)
		// clamps to zero rather than falling through the arms as a negative duration.
		{"future is just now", now.Add(5 * 24 * time.Hour), "just now"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got := relativeTime(c.when, now); got != c.want {
				t.Errorf("relativeTime = %q, want %q", got, c.want)
			}
		})
	}
}

func TestSessionRowCells(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)
	meta := session.Meta{Title: "a task", UpdatedAt: now.Add(-5 * time.Minute), UserMsgs: 3, Workspace: "/home/me/proj"}

	// Same-workspace row in the current view: three cells, each separator leading its own cell.
	want := popupRow{"a task", "· 5m ago", "· 3 msgs"}
	if got := sessionRowCells(newTheme(scheme.Default()), meta, "", "/home/me/proj", false, now); !reflect.DeepEqual(got, want) {
		t.Errorf("current-view cells = %v, want %v", got, want)
	}
	// Foreign row in the all view: the workspace base qualifies the TITLE, inside the title cell, so
	// the time and count columns stay where every other row put them.
	want = popupRow{"a task · proj", "· 5m ago", "· 3 msgs"}
	if got := sessionRowCells(newTheme(scheme.Default()), meta, "", "/home/me/other", true, now); !reflect.DeepEqual(got, want) {
		t.Errorf("foreign all-view cells = %v, want the workspace base inside the title cell (%v)", got, want)
	}
	// A legacy record with no workspace reads a friendly base rather than filepath.Base's ".".
	legacy := session.Meta{Title: "old", UpdatedAt: now.Add(-time.Hour), UserMsgs: 1}
	want = popupRow{"old · unknown workspace", "· 1h ago", "· 1 msg"}
	if got := sessionRowCells(newTheme(scheme.Default()), legacy, "", "/home/me/proj", true, now); !reflect.DeepEqual(got, want) {
		t.Errorf("legacy all-view cells = %v, want %v", got, want)
	}
}

// The row's spend cell is the SESSION's total — the main agent's tokens plus its delegates' — so a
// run that handed most of its work out reads as what it cost rather than as what its coordinator
// spent. A record that reported no tokens grows no cell at all, which is what a session written
// before the accounting existed, and one whose server never reported usage, both are.
func TestSessionRowCellsSpendIsTheSessionTotal(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)
	meta := session.Meta{
		Title: "a task", UpdatedAt: now.Add(-5 * time.Minute), UserMsgs: 3, Workspace: "/ws/a",
		Usage:         session.Usage{Calls: 4, PromptTokens: 60000, TotalTokens: 64000},
		DelegateUsage: session.Usage{Calls: 300, PromptTokens: 900000, TotalTokens: 936000},
	}

	want := popupRow{"a task", "· 5m ago", "· 3 msgs", "· " + format.Tokens(1_000_000)}
	if got := sessionRowCells(newTheme(scheme.Default()), meta, "", "/ws/a", false, now); !reflect.DeepEqual(got, want) {
		t.Errorf("cells = %v, want the session total in a cell of its own (%v)", got, want)
	}

	main := meta
	main.DelegateUsage = session.Usage{}
	want = popupRow{"a task", "· 5m ago", "· 3 msgs", "· " + format.Tokens(64000)}
	if got := sessionRowCells(newTheme(scheme.Default()), main, "", "/ws/a", false, now); !reflect.DeepEqual(got, want) {
		t.Errorf("cells with no delegate spend = %v, want the main agent's own total (%v)", got, want)
	}

	silent := session.Meta{Title: "a task", UpdatedAt: now.Add(-5 * time.Minute), UserMsgs: 3, Workspace: "/ws/a"}
	want = popupRow{"a task", "· 5m ago", "· 3 msgs"}
	if got := sessionRowCells(newTheme(scheme.Default()), silent, "", "/ws/a", false, now); !reflect.DeepEqual(got, want) {
		t.Errorf("cells for a record that reported nothing = %v, want no spend cell (%v)", got, want)
	}
}

// The spend cell appends the record's priced Spend (money) to its tokens — over the same session
// sum, under the label the record was written in (Meta.Currency), "≥ " when part of the session ran
// unpriced. A record with no priced call, an old one written before pricing included, keeps the
// tokens-only cell rather than growing a zero amount (ADR 0093 decisions 4 and 6).
func TestSessionRowCellsSpendCarriesTheStoredCost(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 3, 12, 0, 0, 0, time.UTC)
	base := session.Meta{Title: "a task", UpdatedAt: now.Add(-5 * time.Minute), UserMsgs: 3, Workspace: "/ws/a"}

	priced := base
	priced.Usage = session.Usage{Calls: 4, TotalTokens: 64000, CostMicros: 400_000, PricedCalls: 4}
	priced.DelegateUsage = session.Usage{Calls: 2, TotalTokens: 36000, CostMicros: 20_000, PricedCalls: 2}
	priced.Currency = "EUR"
	want := popupRow{"a task", "· 5m ago", "· 3 msgs", "· " + format.Tokens(100_000) + " · 0.42 EUR"}
	if got := sessionRowCells(newTheme(scheme.Default()), priced, "", "/ws/a", false, now); !reflect.DeepEqual(got, want) {
		t.Errorf("priced cells = %v, want the session's amount under its stored label (%v)", got, want)
	}

	partial := priced
	partial.DelegateUsage = session.Usage{Calls: 2, TotalTokens: 36000, UnpricedCalls: 2}
	want = popupRow{"a task", "· 5m ago", "· 3 msgs", "· " + format.Tokens(100_000) + " · ≥ 0.40 EUR"}
	if got := sessionRowCells(newTheme(scheme.Default()), partial, "", "/ws/a", false, now); !reflect.DeepEqual(got, want) {
		t.Errorf("partly priced cells = %v, want the amount marked as a floor (%v)", got, want)
	}

	old := base
	old.Usage = session.Usage{Calls: 4, TotalTokens: 64000}
	want = popupRow{"a task", "· 5m ago", "· 3 msgs", "· " + format.Tokens(64000)}
	if got := sessionRowCells(newTheme(scheme.Default()), old, "", "/ws/a", false, now); !reflect.DeepEqual(got, want) {
		t.Errorf("cells for a record with no priced call = %v, want tokens only (%v)", got, want)
	}
}

// A record one Firing of a Schedule wrote carries its Schedule's name as a tag in the title cell
// (ADR 0033), so a scheduled run reads as one of a series rather than as a session nobody remembers
// starting — and it carries it in the all-workspaces view too, beside the workspace base, since the
// two qualify the same title. A record with no schedule identity is untouched: three cells, no tag,
// exactly what the browser rendered before there were Schedules.
func TestSessionRowCellsScheduleTag(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC)
	firing := session.Meta{
		ID:           "sess-1",
		Title:        "nightly sweep — 03:00",
		UpdatedAt:    now.Add(-5 * time.Minute),
		UserMsgs:     1,
		Workspace:    "/home/me/proj",
		ScheduleID:   "sch-1",
		ScheduleName: "nightly sweep",
	}

	want := popupRow{"nightly sweep — 03:00 · ⟳ nightly sweep", "· 5m ago", "· 1 msg"}
	if got := sessionRowCells(newTheme(scheme.Default()), firing, "", "/home/me/proj", false, now); !reflect.DeepEqual(got, want) {
		t.Errorf("firing cells = %v, want the schedule tag in the title cell (%v)", got, want)
	}
	// The foreign-workspace view states both qualifiers, in the order the title is read for: which
	// workspace, then which standing instruction.
	want = popupRow{"nightly sweep — 03:00 · proj · ⟳ nightly sweep", "· 5m ago", "· 1 msg"}
	if got := sessionRowCells(newTheme(scheme.Default()), firing, "", "/home/me/other", true, now); !reflect.DeepEqual(got, want) {
		t.Errorf("foreign firing cells = %v, want %v", got, want)
	}
	// A plain record has no identity to state, so it states none — no tag, no empty tier.
	plain := session.Meta{Title: "a task", UpdatedAt: now.Add(-5 * time.Minute), UserMsgs: 1, Workspace: "/home/me/proj"}
	want = popupRow{"a task", "· 5m ago", "· 1 msg"}
	if got := sessionRowCells(newTheme(scheme.Default()), plain, "", "/home/me/proj", false, now); !reflect.DeepEqual(got, want) {
		t.Errorf("plain cells = %v, want the row unchanged by schedules (%v)", got, want)
	}
}

// A schedule name reaches the pane off the same untrusted disk record the title does — no codec
// sanitizes a Meta on the way back in — so it is escape-stripped with it, and no ESC survives into
// the laid-out line.
func TestSessionRowCellsScheduleTagStripsEscapes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 8, 4, 12, 0, 0, 0, time.UTC)
	b := sessionBrowser{
		open: true,
		metas: []session.Meta{{
			ID:           "sess-1",
			Title:        "a firing",
			UpdatedAt:    now.Add(-5 * time.Minute),
			UserMsgs:     1,
			Workspace:    "/ws/a",
			ScheduleID:   "sch-1",
			ScheduleName: "reset \x1bc me",
		}},
	}

	rows := sessionRows(newTheme(scheme.Default()), b, "/ws/a", now)
	want := []popupRow{{"a firing · ⟳ reset  me", "· 5m ago", "· 1 msg"}}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %v, want the escape gone whole from the tag (%v)", rows, want)
	}
	for i, ln := range layoutPopupRows(newTheme(scheme.Default()), rows) {
		if strings.ContainsRune(ln, 0x1b) {
			t.Errorf("rendered row %d = %q carries a raw ESC into the pane", i, ln)
		}
	}
}

// A fork says whose history it branched off: its row carries `⑂ <parent title>` in the title
// cell, the parent resolved through unfilteredRows from the browser's FULL list — so a parent in
// another workspace still names its child under the current-workspace view — and escape-stripped
// like every other Meta string. A parent the store no longer holds is named by id, so the fact
// of the fork survives its parent's deletion; and a fork of a Firing wears both tags, workspace
// base, schedule, then parent, in the order the title is read for.
func TestSessionRowsTagForkedSessions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 9, 16, 12, 0, 0, 0, time.UTC)
	b := sessionBrowser{
		open: true,
		metas: []session.Meta{
			{ID: "child-1", Title: "fix the parser", UpdatedAt: now.Add(-time.Minute), UserMsgs: 2, Workspace: "/ws/a", ParentID: "parent-1"},
			{ID: "orphan", Title: "orphaned fork", UpdatedAt: now.Add(-2 * time.Minute), UserMsgs: 1, Workspace: "/ws/a", ParentID: "gone-9"},
			{ID: "child-2", Title: "over there", UpdatedAt: now.Add(-3 * time.Minute), UserMsgs: 1, Workspace: "/ws/a", ParentID: "parent-b"},
			{ID: "child-3", Title: "escaped", UpdatedAt: now.Add(-4 * time.Minute), UserMsgs: 1, Workspace: "/ws/a", ParentID: "parent-esc"},
			{ID: "child-4", Title: "sweep — 03:00", UpdatedAt: now.Add(-5 * time.Minute), UserMsgs: 1, Workspace: "/ws/a", ParentID: "parent-1", ScheduleID: "sch-1", ScheduleName: "sweep"},
			{ID: "parent-1", Title: "fix the parser", UpdatedAt: now.Add(-time.Hour), UserMsgs: 4, Workspace: "/ws/a"},
			{ID: "parent-esc", Title: "reset \x1bc me", UpdatedAt: now.Add(-time.Hour), UserMsgs: 1, Workspace: "/ws/a"},
			{ID: "parent-b", Title: "elsewhere", UpdatedAt: now.Add(-time.Hour), UserMsgs: 1, Workspace: "/ws/b"},
		},
	}

	rows := sessionRows(newTheme(scheme.Default()), b, "/ws/a", now)
	want := []popupRow{
		{"fix the parser · ⑂ fix the parser", "· 1m ago", "· 2 msgs"},
		{"orphaned fork · ⑂ gone-9", "· 2m ago", "· 1 msg"},
		{"over there · ⑂ elsewhere", "· 3m ago", "· 1 msg"},
		{"escaped · ⑂ reset  me", "· 4m ago", "· 1 msg"},
		{"sweep — 03:00 · ⟳ sweep · ⑂ fix the parser", "· 5m ago", "· 1 msg"},
		{"fix the parser", "· 1h ago", "· 4 msgs"},
		{"reset  me", "· 1h ago", "· 1 msg"},
	}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %v, want the fork tags resolved through the full list (%v)", rows, want)
	}
	// The tag is a title-cell qualifier, so the columns after it stay put: each row's time cell
	// opens where the widest tagged title ends, tag and all — and no ESC reaches the pane.
	wantTime := ansi.StringWidth("sweep — 03:00 · ⟳ sweep · ⑂ fix the parser") + len(popupGutter)
	for i, ln := range layoutPopupRows(newTheme(scheme.Default()), rows) {
		if strings.ContainsRune(ln, 0x1b) {
			t.Errorf("rendered row %d = %q carries a raw ESC into the pane", i, ln)
		}
		if got := popupCellOffset(t, ln, want[i][1]); got != wantTime {
			t.Errorf("row %d starts its time column at %d, want %d: %q", i, got, wantTime, ln)
		}
	}
	// The all-workspaces view states the foreign base before the parent, as it does before a
	// schedule: which workspace, then whose history.
	if got := sessionRowCells(newTheme(scheme.Default()), b.metas[2], b.parentTitle(b.metas[2]), "/ws/b", true, now); got[0] != "over there · a · ⑂ elsewhere" {
		t.Errorf("foreign fork title = %q, want the base before the parent tag", got[0])
	}
}

// A tagged row is held to the pane's width contract exactly as every other row is, and in the
// measure the painter is actually using: under BOTH width methods every line of the open pane is
// exactly the window width, an over-wide tagged row truncates to an ellipsis instead of wrapping,
// and the plain row beside it keeps its own facts. ⟳ measures one cell either way, so the tag
// itself can never be the thing the two measures disagree about (ADR 0030).
func TestSessionBrowserScheduleTagHoldsTheWidthContract(t *testing.T) {
	t.Parallel()
	for _, pm := range paintMethods {
		t.Run(pm.name, func(t *testing.T) {
			t.Parallel()
			now := time.Now()
			host := &fakeSessionHost{}
			host.seed(session.Record{Meta: session.Meta{
				ID:           "sess-1",
				Title:        strings.Repeat("verylongtitle ", 8),
				Workspace:    "/ws/a",
				UpdatedAt:    now,
				UserMsgs:     1,
				ScheduleID:   "sch-1",
				ScheduleName: strings.Repeat("verylongschedulename ", 4),
			}})
			storeMeta(host, "sess-2", "a plain session", "/ws/a", now.Add(-time.Hour), 0, nil)
			m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
			m = paintedAs(t, m, pm.method)
			m = openBrowser(t, m)

			pane := m.renderSessionBrowser()
			lines := popupLines(pane)
			const wantLines = 2 + 1 + 1 + 2 + 1 + 1 // borders + title + blank + two rows + blank + hint
			if len(lines) != wantLines {
				t.Fatalf("pane has %d lines, want %d (a tagged row must truncate, not wrap):\n%s",
					len(lines), wantLines, strip(pane))
			}
			for i, ln := range lines {
				if w := paintedWidth(ln, pm.method); w != m.width {
					t.Errorf("pane line %d is %d cells, want %d: %q", i, w, m.width, strip(ln))
				}
			}
			if !strings.Contains(strip(pane), "…") {
				t.Errorf("the over-wide tagged row was not truncated to an ellipsis:\n%s", strip(pane))
			}
			if !strings.Contains(strip(pane), "a plain session") {
				t.Errorf("the plain row lost its own facts beside the tagged one:\n%s", strip(pane))
			}
		})
	}
}

// A stored title is untrusted DISK input — List() hands the browser whatever bytes are in the
// session file, and no codec sanitizes a Meta on the way back in — so every cell the browser builds
// from one is escape-stripped, exactly as the pickers strip the launcher's text. A title carrying
// "\x1bc" would otherwise reach the terminal as a live RIS (a full reset), the popup module
// stripping nothing and truncating ANSI-preservingly; it would also lie to the column math, an ESC
// byte taking string length but no display cell. The all-workspaces view's workspace base comes off
// the same untrusted record, so it is stripped with it.
func TestSessionRowCellsStripEscapes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)
	b := sessionBrowser{
		open:          true,
		allWorkspaces: true,
		metas: []session.Meta{
			{Title: "reset \x1bc me", UpdatedAt: now.Add(-5 * time.Minute), UserMsgs: 3, Workspace: "/ws/\x1bcother"},
		},
	}

	rows := sessionRows(newTheme(scheme.Default()), b, "/ws/a", now)
	want := []popupRow{{"reset  me · other", "· 5m ago", "· 3 msgs"}}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("rows = %v, want the escape gone whole from the title cell (%v)", rows, want)
	}
	// The laid-out line is what the pane paints, before any styling of its own: no ESC survives into
	// it from any cell.
	for i, ln := range layoutPopupRows(newTheme(scheme.Default()), rows) {
		if strings.ContainsRune(ln, 0x1b) {
			t.Errorf("rendered row %d = %q carries a raw ESC into the pane", i, ln)
		}
	}
}

// The inline rename edit is seeded from a stored title, so the seed is stripped on the way INTO the
// buffer: the rename row paints that buffer verbatim, and an ESC that vanished only at commit would
// show the human one title while saving another.
func TestSessionBrowserRenameSeedStripsEscapes(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "reset \x1bc me", "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	m = step(t, m, keyCtrl('r'))
	if got, want := m.sessionBrowser.renameBuf.value(), "reset  me"; got != want {
		t.Errorf("rename buffer = %q, want the seed escape-stripped (%q)", got, want)
	}
	for i, ln := range layoutPopupRows(m.th, sessionRows(m.th, m.sessionBrowser, m.opts.Workspace, time.Now())) {
		if strings.ContainsRune(ln, 0x1b) {
			t.Errorf("rendered row %d = %q carries a raw ESC into the pane", i, ln)
		}
	}
}

// Titles of different lengths do not stagger the facts beside them: every row starts its relative
// time at one shared display column and its message count at another, so the browser reads as a
// table rather than as a ragged list.
func TestSessionRowsAlignTheColumns(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)
	b := sessionBrowser{ // nothing armed, so every row is its plain three cells
		open: true,
		metas: []session.Meta{
			{Title: "a much longer session title", UpdatedAt: now.Add(-5 * time.Minute), UserMsgs: 3, Workspace: "/ws/a"},
			{Title: "short", UpdatedAt: now.Add(-2 * time.Hour), UserMsgs: 1, Workspace: "/ws/a"},
		},
	}

	lines := layoutPopupRows(newTheme(scheme.Default()), sessionRows(newTheme(scheme.Default()), b, "/ws/a", now))
	if len(lines) != 2 {
		t.Fatalf("rows = %v, want one per visible session", lines)
	}
	// The first "· " on a line opens the time cell (no title here carries one). The counts differ per
	// row — "3 msgs" against "1 msg" — so each is looked for whole; a short one is padded, not shifted.
	wantTime := ansi.StringWidth("a much longer session title") + len(popupGutter)
	wantCount := wantTime + ansi.StringWidth("· 2h ago") + len(popupGutter)
	counts := []string{"· 3 msgs", "· 1 msg"}
	for i, ln := range lines {
		if got := popupCellOffset(t, ln, "· "); got != wantTime {
			t.Errorf("row %d starts its time column at %d, want %d: %q", i, got, wantTime, ln)
		}
		if got := popupCellOffset(t, ln, counts[i]); got != wantCount {
			t.Errorf("row %d starts its count column at %d, want %d: %q", i, got, wantCount, ln)
		}
	}
}

// An armed delete confirm is a CELL past the counts, not a suffix on the last one: it lands in its
// own column and leaves the three columns before it exactly where they were unarmed.
func TestSessionRowsConfirmIsItsOwnCell(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)
	b := sessionBrowser{
		open:  true,
		metas: []session.Meta{{Title: "doomed", UpdatedAt: now, UserMsgs: 1, Workspace: "/ws/a"}},
	}

	unarmed := sessionRows(newTheme(scheme.Default()), b, "/ws/a", now)
	b.confirming = true
	armed := sessionRows(newTheme(scheme.Default()), b, "/ws/a", now)

	if len(armed) != 1 || len(armed[0]) != 4 || armed[0][3] != deleteConfirmCell {
		t.Fatalf("armed row = %v, want the confirm as a fourth cell", armed)
	}
	if !reflect.DeepEqual(popupRow(armed[0][:3]), unarmed[0]) {
		t.Errorf("arming the confirm changed the row's own cells: %v, want %v", armed[0][:3], unarmed[0])
	}
}

// renamedField is a rename buffer holding text, built as ^r builds it (newPopupField behind a
// copyOnWriteField). The buffer is a real field rather than a string, so a test that seeds one on a
// bare sessionBrowser — with no Model to read the cursor shape and the field tone off — still has
// to hand the pane a real field.
func renamedField(text string) copyOnWriteField {
	return newCopyOnWriteField(newPopupField(defaultCursorShape, lipgloss.Color(scheme.Default().Surface), sessionRenameCaret, text))
}

// retypeRename replaces the armed rename edit's whole text with title, caret at its end, as a human
// clearing the seeded title and typing a new one would leave it. It writes through the field's own
// edit, so the replace is copy-on-write like every keystroke.
func retypeRename(m *Model, title string) {
	m.sessionBrowser.renameBuf.edit(func(e *lineEditor) tea.Cmd {
		e.setValue(title)
		return nil
	})
}

// The rename buffer sits behind a copyOnWriteField like the filter beside it
// (TestSessionBrowserFilterCopyKeepsItsOwnText): a Model snapshot taken AFTER the first keystroke into
// the edit — once the two copies point at one field — keeps its buffer while the other copy deletes
// that key and types another.
func TestSessionBrowserRenameCopyKeepsItsOwnText(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "sess-1", "old title", "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)
	m = step(t, step(t, m, keyCtrl('r')), keyRune('!'))
	snapshot := m

	typed := step(t, step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace}), keyRune('?'))

	if got := typed.sessionBrowser.renameBuf.value(); got != "old title?" {
		t.Errorf("typed copy's rename buffer = %q, want %q", got, "old title?")
	}
	if got := snapshot.sessionBrowser.renameBuf.value(); got != "old title!" {
		t.Errorf("snapshot's rename buffer = %q, want %q: editing the other copy reached it", got, "old title!")
	}
}

// An armed rename replaces the whole row with the single cell holding the edit buffer — the row
// stops describing a session, so it keeps none of its columns.
func TestSessionRowsRenameIsOneCell(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 7, 24, 12, 0, 0, 0, time.UTC)
	b := sessionBrowser{
		open:      true,
		renaming:  true,
		renameBuf: renamedField("new title"),
		metas:     []session.Meta{{Title: "old title", UpdatedAt: now, UserMsgs: 1, Workspace: "/ws/a"}},
	}

	rows := sessionRows(newTheme(scheme.Default()), b, "/ws/a", now)
	want := popupRow{"rename: new title▏"}
	if len(rows) != 1 || !reflect.DeepEqual(rows[0], want) {
		t.Errorf("renaming row = %v, want %v", rows, want)
	}
}

// ----------------------------------------------------------------------------
// Type-to-filter, and the chords the letter verbs became
// ----------------------------------------------------------------------------

// filterableBrowser is an open browser over four stored sessions — three in this workspace, one in
// another — whose titles are distinct enough for a filter to isolate any of them.
func filterableBrowser(t *testing.T) (Model, *fakeSessionHost) {
	t.Helper()
	host := &fakeSessionHost{}
	now := time.Now()
	storeMeta(host, "notes", "draft the release notes", "/ws/a", now, 0, nil)
	storeMeta(host, "parser", "fix the parser", "/ws/a", now.Add(-time.Hour), 0, nil)
	storeMeta(host, "audit", "audit the confinement", "/ws/a", now.Add(-2*time.Hour), 0, nil)
	storeMeta(host, "elsewhere", "another project entirely", "/ws/b", now.Add(-3*time.Hour), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	return openBrowser(t, m), host
}

// The regression this rebinding exists to make impossible: the letters that used to delete, rename
// and widen now type, and a session store is exactly the place a human types. `d` is the one that
// matters most — a letter that deletes must not be reachable from the keyboard the filter is typed
// on — so a word carrying all three letters is typed and nothing at all happens but filtering.
func TestSessionBrowserLettersTypeRatherThanAct(t *testing.T) {
	t.Parallel()
	m, host := filterableBrowser(t)

	for _, r := range "draft" { // d, r and a, the three verbs that were letters
		var cmd tea.Cmd
		m, cmd = stepCmd(t, m, keyRune(r))
		if cmd != nil {
			t.Fatalf("typing %q dispatched a Cmd; the letters filter, they never act", r)
		}
	}

	if m.sessionBrowser.filter.value() != "draft" {
		t.Errorf("filter = %q, want the keys typed", m.sessionBrowser.filter.value())
	}
	if b := m.sessionBrowser; b.confirming || b.renaming || b.allWorkspaces {
		t.Errorf("browser = {confirming:%v renaming:%v all:%v}, want d/r/a to have typed rather than acted",
			b.confirming, b.renaming, b.allWorkspaces)
	}
	if len(host.stored) != 4 {
		t.Errorf("store holds %d records, want all four — typing may never delete a session", len(host.stored))
	}
	if got := len(m.sessionBrowserView().metas); got != 1 {
		t.Fatalf("rows = %d, want the one session %q leaves standing", got, "draft")
	}

	// Backspace is the undo, one rune at a time, and the chords still fire while a filter is up.
	m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	if m.sessionBrowser.filter.value() != "draf" {
		t.Errorf("filter = %q, want one rune trimmed", m.sessionBrowser.filter.value())
	}
	m = step(t, m, keyCtrl('d'))
	if !m.sessionBrowser.confirming {
		t.Error("^d did not arm the delete confirm while a filter was up")
	}
	if m.sessionBrowser.filter.value() != "draf" {
		t.Errorf("filter = %q, want the chord to leave the filter alone", m.sessionBrowser.filter.value())
	}
}

// The browser takes the surface's re-seat through its real key path: a filter that drops a row above
// the highlight keeps the highlight on its session, and trimming the filter empty leaves the
// highlight where it was.
func TestSessionBrowserFilterKeepsTheHighlightOnItsSession(t *testing.T) {
	t.Parallel()
	m, _ := filterableBrowser(t)
	highlighted := func(m Model) string {
		rows, _ := m.sessionBrowser.unfilteredRows(m.th, m.opts.Workspace, time.Now())
		meta, ok := m.sessionBrowser.record(m.opts.Workspace, rows)
		if !ok {
			return ""
		}
		return meta.ID
	}

	m = step(t, m, keyDown()) // "fix the parser", under "draft the release notes"
	if got := highlighted(m); got != "parser" {
		t.Fatalf("precondition: highlight on %q, want %q", got, "parser")
	}

	m = typeIntoBrowser(t, m, "fi") // drops the notes row above it; "audit the confinement" stays below
	if got := len(m.sessionBrowserView().metas); got != 2 {
		t.Fatalf("precondition: %q leaves %d rows, want the parser and audit sessions", "fi", got)
	}
	if got := highlighted(m); got != "parser" {
		t.Errorf("after %q the highlight is on %q, want it to stay on %q", "fi", got, "parser")
	}

	m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	if m.sessionBrowser.filter.value() != "" {
		t.Fatalf("filter = %q, want it trimmed empty", m.sessionBrowser.filter.value())
	}
	if got := highlighted(m); got != "parser" {
		t.Errorf("with the filter emptied the highlight is on %q, want it left on %q", got, "parser")
	}
}

// A bracketed paste over the browser is typing into its filter: folded onto one line — the newline
// becomes the space the matched title carries — and the highlight re-seated off the notes row the
// filter prunes onto the first match. The prompt draft behind the pane is never touched.
func TestSessionBrowserPasteLandsInTheFilter(t *testing.T) {
	t.Parallel()
	m, _ := filterableBrowser(t)
	m.input.SetValue("keep")

	m = step(t, m, tea.PasteMsg{Content: "the\nparser"})

	if got := m.sessionBrowser.filter.value(); got != "the parser" {
		t.Errorf("filter = %q, want the paste folded onto one line (%q)", got, "the parser")
	}
	view := m.sessionBrowserView()
	if len(view.metas) != 1 || view.metas[m.sessionBrowser.selected].ID != "parser" {
		t.Errorf("filtered view = %v at %d, want the parser session alone, highlighted", view.metas, m.sessionBrowser.selected)
	}
	if got := m.input.Value(); got != "keep" {
		t.Errorf("prompt draft = %q, want it untouched by a paste over the browser", got)
	}
}

// During a rename the paste lands in the rename field, folded onto its one line, and the filter
// behind it is left alone.
func TestSessionBrowserPasteLandsInTheRename(t *testing.T) {
	t.Parallel()
	m, _ := filterableBrowser(t)
	m.input.SetValue("keep")
	m = step(t, m, keyCtrl('r'))
	if !m.sessionBrowser.renaming {
		t.Fatal("precondition: ^r did not open the rename edit")
	}

	m = step(t, m, tea.PasteMsg{Content: " v2\nfinal"})

	if got, want := m.sessionBrowser.renameBuf.value(), "draft the release notes v2 final"; got != want {
		t.Errorf("rename buffer = %q, want %q", got, want)
	}
	if got := m.sessionBrowser.filter.value(); got != "" {
		t.Errorf("filter = %q, want it untouched while the rename takes the paste", got)
	}
	if got := m.input.Value(); got != "keep" {
		t.Errorf("prompt draft = %q, want it untouched by a paste into the rename", got)
	}
}

// An armed delete-confirm answers y or n and nothing else: a paste — even one that is just "y" —
// is dropped, deletes nothing, leaves the confirm armed and never reaches the filter or the draft.
func TestSessionBrowserPasteDuringConfirmIsDropped(t *testing.T) {
	t.Parallel()
	m, host := filterableBrowser(t)
	m.input.SetValue("keep")
	m = step(t, m, keyCtrl('d'))
	if !m.sessionBrowser.confirming {
		t.Fatal("precondition: ^d did not arm the delete confirm")
	}

	m, cmd := stepCmd(t, m, tea.PasteMsg{Content: "y"})

	if cmd != nil {
		t.Errorf("a paste during the confirm dispatched a Cmd; it must be dropped")
	}
	if _, ok := host.stored["notes"]; !ok {
		t.Errorf("the highlighted session was deleted by a paste")
	}
	if !m.sessionBrowser.confirming {
		t.Errorf("the confirm was disarmed by a paste; it must stay armed")
	}
	if got := m.sessionBrowser.filter.value(); got != "" {
		t.Errorf("filter = %q, want nothing typed during the confirm", got)
	}
	if got := m.input.Value(); got != "keep" {
		t.Errorf("prompt draft = %q, want it untouched by a paste during the confirm", got)
	}
}

// ⏎ resumes the session the pane SHOWED, not the same index into the unfiltered list — the whole
// point of resolving every verb through one filtered view. Here the filter leaves the third-newest
// record standing, so a highlight read against the store would have loaded the newest one.
func TestSessionBrowserFilteredResumeOpensTheRowShown(t *testing.T) {
	t.Parallel()
	m, _ := filterableBrowser(t)

	m = typeIntoBrowser(t, m, "confinement")
	if got := len(m.sessionBrowserView().metas); got != 1 {
		t.Fatalf("rows = %d, want the one session the filter leaves", got)
	}
	m, cmd := stepCmd(t, m, keyEnter())
	if cmd == nil {
		t.Fatal("⏎ on the filtered row dispatched no Load")
	}
	loaded := untickedMsg(t, cmd)
	msg, ok := loaded.(sessionLoadedMsg)
	if !ok {
		t.Fatalf("Cmd returned %T, want a sessionLoadedMsg", loaded)
	}
	if msg.rec.Meta.ID != "audit" {
		t.Errorf("resumed %q, want the filtered row's own record %q", msg.rec.Meta.ID, "audit")
	}
	if m.sessionBrowser.open || m.sessionBrowser.filter.value() != "" {
		t.Errorf("browser = {open:%v filter:%q}, want the close to carry no filter into the next open",
			m.sessionBrowser.open, m.sessionBrowser.filter.value())
	}
}

// Delete and rename act on the filtered selection for the same reason ⏎ does: the highlight names a
// painted row, and resolving it against the whole store would act on a record the human never saw.
func TestSessionBrowserFilteredVerbsActOnTheRowShown(t *testing.T) {
	t.Parallel()
	t.Run("^d deletes the filtered row", func(t *testing.T) {
		t.Parallel()
		m, host := filterableBrowser(t)
		m = typeIntoBrowser(t, m, "parser")

		m = step(t, m, keyCtrl('d'))
		m, cmd := stepCmd(t, m, keyRune('y'))
		if cmd == nil {
			t.Fatal("y dispatched no record write")
		}
		runWrites(t, m, cmd)

		if _, still := host.stored["parser"]; still {
			t.Error("the filtered row's session survived the delete")
		}
		if _, gone := host.stored["notes"]; !gone {
			t.Error("the delete took the newest session instead of the one the filter showed")
		}
	})

	t.Run("^r renames the filtered row", func(t *testing.T) {
		t.Parallel()
		m, host := filterableBrowser(t)
		m = typeIntoBrowser(t, m, "parser")

		m = step(t, m, keyCtrl('r'))
		if m.sessionBrowser.renameBuf.value() != "fix the parser" {
			t.Fatalf("rename buffer = %q, want the filtered row's own title", m.sessionBrowser.renameBuf.value())
		}
		retypeRename(&m, "fix the parser, properly")
		m, cmd := stepCmd(t, m, keyEnter())
		m = runWrites(t, m, cmd)

		if got := host.stored["parser"].Meta.Title; got != "fix the parser, properly" {
			t.Errorf("renamed title = %q, want the filtered row's record renamed", got)
		}
		if got := host.stored["notes"].Meta.Title; got != "draft the release notes" {
			t.Errorf("the newest session was renamed to %q; the rename took the wrong row", got)
		}
	})
}

// A filter matching nothing keeps the pane open over no rows: ⏎ takes nothing, no verb has a target,
// and backspace is the way back. The one row the pane paints says the filter matched nothing, and
// neither ↓ nor ⏎ can make it a choice.
func TestSessionBrowserZeroMatchesTakeNothing(t *testing.T) {
	t.Parallel()
	m, host := filterableBrowser(t)

	m = typeIntoBrowser(t, m, "no-such-session")
	if got := len(m.sessionBrowserView().metas); got != 0 {
		t.Fatalf("rows = %d, want a filter that matches nothing", got)
	}
	if c, _ := m.browserListContent(); len(c.rows) != 1 || c.selected != -1 {
		t.Errorf("painted rows = %v selected %d, want the one zero-match row with no highlight", c.rows, c.selected)
	}
	m = step(t, m, keyDown())

	m, cmd := stepCmd(t, m, keyEnter())
	if cmd != nil {
		t.Error("⏎ over zero rows dispatched a Load")
	}
	m = step(t, m, keyCtrl('d'))
	if m.sessionBrowser.confirming {
		t.Error("^d armed a delete confirm over zero rows")
	}
	if !m.sessionBrowser.open {
		t.Fatal("a filter matching nothing closed the pane")
	}
	if len(host.stored) != 4 {
		t.Errorf("store holds %d records, want all four untouched", len(host.stored))
	}

	for range "no-such-session" {
		m = step(t, m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	if got := len(m.sessionBrowserView().metas); got != 3 {
		t.Errorf("rows after backspacing the filter away = %d, want the three /ws/a sessions back", got)
	}
}

// The browser filters on a row's TITLE cell with its qualifiers and on nothing else (ADR 0053,
// 2026-10-14 amendment): the age, the message count and the spend are what a session has done, not
// what it is called, so typing them finds nothing — while a foreign record's `· <workspace>`
// qualifier is part of the title and finds it.
func TestSessionBrowserFilterReadsTheTitleNotTheStats(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	now := time.Now()
	recent := session.Meta{
		ID: "recent", Title: "draft the release notes", Workspace: "/ws/a",
		UpdatedAt: now.Add(-5 * time.Minute), UserMsgs: 3,
		Usage: session.Usage{Calls: 4, PromptTokens: 60000, TotalTokens: 64000},
	}
	host.seed(session.Record{Meta: recent})
	storeMeta(host, "foreign", "another session", "/ws/proj-b", now.Add(-time.Hour), 0, nil)
	m := openBrowser(t, newBrowserModel(t, &fakeEngine{}, host, "/ws/a"))
	m = step(t, m, keyCtrl('a'))

	spend := strings.TrimPrefix(sessionSpendCell(recent), "· ")
	painted := ansi.Strip(m.renderSessionBrowser())
	for _, stat := range []string{"5m", "3 msgs", spend} {
		if spend == "" || !strings.Contains(painted, stat) {
			t.Fatalf("precondition: the pane does not paint %q:\n%s", stat, painted)
		}
	}

	for _, stat := range []string{"5m", "3 msgs", spend} {
		m.sessionBrowser.filter = typedFilter(m, stat)
		if got := m.sessionBrowserView().metas; len(got) != 0 {
			t.Errorf("filter %q kept %d rows, want none: an age, a count or a spend is not a title", stat, len(got))
		}
	}

	m.sessionBrowser.filter = typedFilter(m, "proj-b")
	if got := m.sessionBrowserView().metas; len(got) != 1 || got[0].ID != "foreign" {
		t.Errorf("filter %q kept %+v, want the one foreign record its workspace qualifier names", "proj-b", got)
	}
}

// The toggle re-derives the FILTERED view over the other scope rather than the raw one: a filter
// matching only a foreign session shows nothing here and that session there, and ⏎ then resumes it.
func TestSessionBrowserToggleRederivesTheFilteredView(t *testing.T) {
	t.Parallel()
	m, _ := filterableBrowser(t)

	m = typeIntoBrowser(t, m, "another project")
	if got := len(m.sessionBrowserView().metas); got != 0 {
		t.Fatalf("rows = %d, want nothing: the match lives in another workspace", got)
	}

	m = step(t, m, keyCtrl('a'))
	view := m.sessionBrowserView()
	if len(view.metas) != 1 || view.metas[0].ID != "elsewhere" {
		t.Fatalf("all-workspaces rows = %+v, want the one foreign session the filter matches", view.metas)
	}
	if m.sessionBrowser.filter.value() != "another project" {
		t.Errorf("filter = %q, want the toggle to widen the search rather than end it", m.sessionBrowser.filter.value())
	}
	m, cmd := stepCmd(t, m, keyEnter())
	if msg, ok := untickedMsg(t, cmd).(sessionLoadedMsg); !ok || msg.rec.Meta.ID != "elsewhere" {
		t.Errorf("resumed %+v, want the foreign session the widened filter showed", msg.rec.Meta)
	}
}

// browserPaneLines is the open browser's pane as a human reads it: the box's own two border lines
// dropped and every line between them stripped of its styling and its border/padding chrome — so a
// spacer line arrives as "" and a content line as its own text (the picker's pickerPaneLines).
func browserPaneLines(t *testing.T, m Model) []string {
	t.Helper()
	pane := m.renderSessionBrowser()
	if pane == "" {
		t.Fatal("the open browser painted nothing")
	}
	lines := popupLines(pane)
	if len(lines) < 2 {
		t.Fatalf("the pane is %d lines, want at least its two borders: %q", len(lines), lines)
	}
	out := make([]string, 0, len(lines)-2)
	for _, ln := range lines[1 : len(lines)-1] {
		out = append(out, popupInterior(ln))
	}
	return out
}

// browserFilterTitle is the title row the browser typed into says: its name, then the filter —
// with the caret only where typing reaches it (overlayFilterTail).
func browserFilterTitle(filter string, typing bool) string {
	title := "saved sessions  (this workspace)" + popupTitleTailSeparator + pickerFilterLead + filter
	if typing {
		title += pickerFilterCursor
	}
	return title
}

// The browser states its filter on its TITLE row, as the picker does, and only while there is one:
// never a line of its own, so the row block's house blanks are the only blanks either way and the
// surviving rows open right under the title's. The legend keeps the chords and trades "type to
// filter" for "⌫ trim" (ADR 0053, 2026-10-14 amendment rule 8).
func TestSessionBrowserPaintsTheFilterLine(t *testing.T) {
	t.Parallel()
	m, _ := filterableBrowser(t)

	unfiltered := browserPaneLines(t, m)
	m = typeIntoBrowser(t, m, "parser")
	lines := browserPaneLines(t, m)

	if got, want := unfiltered[0], "saved sessions  (this workspace)"; got != want {
		t.Errorf("unfiltered title row = %q, want the name alone %q", got, want)
	}
	if got, want := lines[0], browserFilterTitle("parser", true); got != want {
		t.Errorf("title row = %q, want %q — the name, the label, the typed text and the caret", got, want)
	}
	if len(lines) < 3 || lines[1] != "" || !strings.Contains(lines[2], "fix the parser") {
		t.Errorf("the surviving row wants the row block's own blank above it and nothing else: %q", lines)
	}
	for _, ln := range lines {
		if strings.Contains(ln, "release notes") {
			t.Errorf("the pane still paints a row the filter pruned: %q", ln)
		}
	}
	want := "↑/↓ select · ⏎ resume · ^r rename · ^d delete · ^a this/all · ⌫ trim · esc close"
	if got := lines[len(lines)-1]; got != want {
		t.Errorf("hint line = %q, want %q", got, want)
	}
	if got := unfiltered[len(unfiltered)-1]; got != sessionBrowserHint {
		t.Errorf("unfiltered hint line = %q, want %q", got, sessionBrowserHint)
	}
}

// A rename or a delete-confirm keeps the filter on the title row — the list it narrowed is still the
// list on screen — but takes its caret: the next keystroke lands in the rename field or answers the
// confirm, and a caret on the filter would point at the wrong field (ADR 0053, 2026-10-14 amendment
// rule 5).
func TestSessionBrowserHidesTheFilterCaretWhileTypingGoesElsewhere(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		chord rune
	}{
		{"rename", 'r'},
		{"delete-confirm", 'd'},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m, _ := filterableBrowser(t)
			m = typeIntoBrowser(t, m, "parser")

			m = step(t, m, keyCtrl(tc.chord))

			if b := m.sessionBrowser; !b.renaming && !b.confirming {
				t.Fatalf("precondition: ^%c armed neither a rename nor a confirm", tc.chord)
			}
			if got, want := browserPaneLines(t, m)[0], browserFilterTitle("parser", false); got != want {
				t.Errorf("title row = %q, want %q — the filter kept, its caret gone", got, want)
			}
		})
	}
}

// The zero-match pane keeps saying what is being filtered — the title row with the filter on it, and
// one unselectable `no session matches "zzz"` row with no highlight — rather than falling back on
// the "no sessions in this workspace" note, which is a fact about the STORE and would be a lie about
// a list the filter emptied. Its legend keeps the way back, the scope chord that widens what there is
// to match, and the way out.
func TestSessionBrowserZeroMatchPaintsTheFilterOverNoRows(t *testing.T) {
	t.Parallel()
	m, _ := filterableBrowser(t)

	m = typeIntoBrowser(t, m, "zzz")

	lines := browserPaneLines(t, m)
	for _, ln := range lines {
		if strings.Contains(ln, "press ^a to see all") {
			t.Errorf("the zero-match pane fell back on the empty-workspace note: %q", ln)
		}
		for _, title := range []string{"release notes", "the parser", "confinement"} {
			if strings.Contains(ln, title) {
				t.Errorf("a row survived a filter matching nothing: %q", ln)
			}
		}
	}
	if got, want := lines[0], browserFilterTitle("zzz", true); got != want {
		t.Errorf("title row = %q, want %q — the pane still naming itself and its filter", got, want)
	}
	if len(lines) < 3 || lines[1] != "" || strings.TrimSpace(lines[2]) != `no session matches "zzz"` {
		t.Errorf("the pane wants the zero-match row under the row block's blank: %q", lines)
	}
	if got, want := lines[len(lines)-1], "^a this/all · ⌫ trim · esc close"; got != want {
		t.Errorf("hint line = %q, want %q", got, want)
	}
	if strings.Contains(m.renderSessionBrowser(), defaultGlyphs.user) {
		t.Error("a pane with no rows drew a selection marker; there is nothing to highlight")
	}
}

// A workspace with no sessions keeps its OWN note under a filter: it says why there is nothing to
// match, which the zero-match row could not (ADR 0053, 2026-10-14 amendment rule 7). The legend is
// still the zero-match one — there is no session for ⏎, ^r or ^d to act on, and ^a is what the note
// itself points at.
func TestSessionBrowserEmptyWorkspaceNoteWinsOverTheZeroMatchRow(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{}
	storeMeta(host, "elsewhere", "another project entirely", "/ws/b", time.Now(), 0, nil)
	m := openBrowser(t, newBrowserModel(t, &fakeEngine{}, host, "/ws/a"))

	m = typeIntoBrowser(t, m, "zzz")

	lines := browserPaneLines(t, m)
	pane := strings.Join(lines, "\n")
	if !strings.Contains(pane, "no sessions in this workspace") {
		t.Errorf("the empty-workspace note is gone under a filter: %q", lines)
	}
	if strings.Contains(pane, "matches") {
		t.Errorf("the zero-match row joined the empty-workspace note: %q", lines)
	}
	if got, want := lines[len(lines)-1], "^a this/all · ⌫ trim · esc close"; got != want {
		t.Errorf("hint line = %q, want %q", got, want)
	}
}

// ----------------------------------------------------------------------------
// The overlay's screen budget: D2 on a short window (item 7)
// ----------------------------------------------------------------------------

// browserWithSessions builds an open /sessions overlay listing n sessions, all workspaces, so the
// pane has more rows on offer than any short window can seat.
func browserWithSessions(n int) sessionBrowser {
	now := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)
	metas := make([]session.Meta, 0, n)
	for i := range n {
		metas = append(metas, session.Meta{
			ID:        fmt.Sprintf("sess-%02d", i),
			Title:     fmt.Sprintf("session number %02d", i),
			Workspace: "/ws/a",
			UpdatedAt: now.Add(-time.Duration(i) * time.Minute),
			UserMsgs:  i + 1,
		})
	}
	return sessionBrowser{open: true, allWorkspaces: true, metas: metas}
}

// smallestOverlayWindow is the shortest terminal on which a boxed overlay and the frame's fixed
// chrome can both fit: the gap row, the ▔ hairline, the status line, the input box (two border rows
// and one text row), the footer's single line and the ▁ hairline under it come to 8, and the pane's
// own irreducible chrome —
// two borders, the title, the hint — to 4. Every pane shrinks to that four now, prose-bearing ones
// included: a pane out of budget shows no body rather than the one row a `max(1, …)` floor used to
// keep for it, which was five rows in a window with four. Below this no arrangement fits, so the
// frame-height property is asserted from here up; the transcript is what has already given way at
// this size.
const smallestOverlayWindow = 12

// narrowOverlayWindow is a terminal too NARROW to seat a pane's name beside the full
// "… (+N more lines)" phrase: the approval prompt's title and that phrase come to 38 cells with the
// gutter, so 42 columns is the last width that fits them and anything under it makes the pane trade
// wording for width (popupElisionMarkerFitting). Those 38 cells measure a SINGLE-DIGIT count — the
// "+3" of popup_test.go's example — and each further digit costs one more, so the two-digit "+12"
// that popup.go and layout.md walk through trades down a column sooner, at 42 itself. Both readings
// are the one ladder at two counts, and this constant sits well under either threshold, which is
// all it is asked to do. A short window is usually a narrow one too — one
// split pane, not two coincidences — so every property asserted at the standard 80 columns is
// asserted here as well.
const narrowOverlayWindow = 34

// withStagedRows puts n staged interjections on the model — the state ⏎ leaves behind while the
// agent works (ADR 0025) — so a frame property can open an overlay BESIDE a live queue. The band is
// a pure function of that slice, so the rows need no worker and no mailbox behind them.
func withStagedRows(m Model, n int) Model {
	for i := range n {
		m.pendingInterjections = append(m.pendingInterjections, queuedInterjection{
			id:  i + 1,
			raw: fmt.Sprintf("staged remark %02d", i),
		})
	}
	return m
}

// draftLines is the input box's content for an n-row draft — the multi-line message a human types
// while the agent works. It is the frame dimension the row allocation forgot: every row the box
// grows is a row the frame no longer has for a pane, and at 12 and 13 rows a three-line draft left
// under four for the approval prompt, which then was not drawn at all. The lines are numbered
// because a box clamped back to its one-row floor shows only the one the caret is on.
func draftLines(n int) string {
	lines := make([]string, 0, n)
	for i := range n {
		lines = append(lines, fmt.Sprintf("draft line %d", i+1))
	}
	return strings.Join(lines, "\n")
}

// withDraft puts an n-row draft in the box and re-lays the frame out around it, exactly as the edit
// path does (handleKey hands the key to the textarea, then calls layout).
func withDraft(t *testing.T, m Model, n int) Model {
	t.Helper()
	m.input.SetValue(draftLines(n))
	m.layout()
	return m
}

// modelWithOverlayRoom builds a laid-out model on a height-row terminal 80 columns wide, the width
// the overlay properties use unless they are specifically about narrowness.
func modelWithOverlayRoom(t *testing.T, height int, opts Options) Model {
	t.Helper()
	return modelWithOverlayRoomAt(t, 80, height, opts)
}

// modelWithOverlayRoomAt builds a laid-out model on a width×height terminal with a transcript long
// enough that the viewport is full — the state in which an overlay has to take its rows from
// something already occupying them.
func modelWithOverlayRoomAt(t *testing.T, width, height int, opts Options) Model {
	t.Helper()
	m := newModel(context.Background(), &fakeEngine{}, withTestUI(opts), nil)
	m = step(t, m, tea.WindowSizeMsg{Width: width, Height: height})
	for i := range 40 {
		m.transcript.commitAssistant(fmt.Sprintf("reply line %02d", i), runRef{})
	}
	m.refreshViewport()
	return m
}

// runParallelCase runs body as a parallel subtest named name, and parks it on a stack sized for
// waiting rather than for the body.
//
// A goroutine's stack holds its function's whole frame from the function's first instruction,
// and a Model is ~22 KB by value (it was ~120 KB when this was written; TestModelFitsTheStack
// pins it under 32 KiB). A t.Run literal that builds and renders one holds several copies, so at
// that size it had a frame of a third of a megabyte or more, reserved BEFORE its t.Parallel call
// parks it. testing
// parks every parallel subtest until its parent returns, then queues it behind the package's
// other parallel tests. So the 1,008 cases of runFrameHeightProperty, when one test ran them all,
// held ~0.5 GB of stack for most of the package's run, which every GC cycle scanned, and ~1.5 GB
// under -race, whose shadow memory covers stacks too. Here the literal that parks is a few words
// deep, and body's frame is taken only once the case runs. The three tables below are the
// package's parallel fan-outs whose cases render a Model; a case of a few KB does not need this.
func runParallelCase(t *testing.T, name string, body func(t *testing.T)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		t.Parallel()
		body(t)
	})
}

// runFrameHeightProperty is the D2 property the audit measured broken: with eight
// stored sessions the browser composed a 21-row frame on a 20-row terminal, and +5 / +9 rows on 16-
// and 12-row ones — pushing the input box and the footer clean off the alternate screen, which is
// plausible in a half-height tmux pane. Every pane's budget now comes from popupBudget, whose
// floors shrink to nothing rather than promising rows the frame has no space for, so the composed
// frame fits every window a boxed overlay can be drawn in at all.
//
// The property runs over EVERY boxed overlay (frameHeightOverlays), not the browser alone: the
// /model | /server picker shares the browser's slot, and the two prose-bearing panes — the approval and ask prompts — were
// the ones still overflowing by exactly one row at smallestOverlayWindow after the row floor
// dropped, because their body floor had not. The "/" and "@" dropdown is here because it was the
// LAST pane off the budget and so the last one this property did not cover: it asked for a fixed
// maxAutocompleteItems window whatever the window could spare, so the fourteen-verb "/" menu
// composed a 20-row frame on a 12-row terminal — the browser's own defect, one pane along, and
// invisible for as long as the pane that still had it was the pane not being asserted on.
//
// It carries a SECOND property for the prose-bearing panes, because the two are only ever true
// together: a pane that fits the frame by dropping its question or its approval reason must still
// account for the lines it dropped. Fitting is otherwise trivially satisfiable — hide everything,
// say nothing — which is what a zero body budget did before the marker learned to ride the title
// row, on a surface where the human is ruling on what a tool is about to do. The accounting is
// asserted for the ROWS on the same terms: a pane showing none of its choices or entries owes the
// count just as a pane showing none of its prose does, which is what a zero ROW budget was still
// getting away with after the body's was fixed — /sessions dropped all eight entries in silence,
// and the ask prompt all four answers while its hint went on offering ↑↓ to pick between them.
//
// Both properties run at narrowOverlayWindow as well as at the standard 80 columns: the marker that
// rides the title row was composed long and clipped to the pane's width, so the accounting survived
// the SHORT window only to go silent on a narrow one — and the terminal these panes shrink for is
// generally both.
//
// Each overlay is its own top-level test (frameHeightClaim): the shard packer
// (scripts/test-shards.sh) cannot split a test below the top level, and the one test that ran every
// overlay set the suite's critical path.
func runFrameHeightProperty(t *testing.T, overlay frameHeightOverlay) {
	t.Helper()
	// Every overlay is opened BESIDE a staged queue as well as alone: none of them is the only thing
	// in the frame taking rows off the transcript, and a budget that sizes each surface against the
	// whole viewport is exactly right one surface at a time and wrong the moment two are open. Two
	// staged rows is a band under its cap and five is one over it (the "… N more queued" marker gets
	// a row of its own), so both band shapes meet every pane.
	//
	// The DRAFT is the fourth dimension, and it was the one still missing (FOLLOW-UP-K): six rows is
	// a draft the frame cannot pay for under eighteen rows and twelve is one past the box's own taste
	// cap, where the widget scrolls instead of the box growing. With the box outside the frame's
	// arithmetic a six-row draft composed a 14-row frame on a 12-row terminal with nothing open at
	// all — the same overflow the panes were fixed for, arriving through the one surface that was
	// never in the allocation.
	for _, staged := range []int{0, 2, 5} {
		for _, draft := range []int{1, 3, 6, 12} {
			for _, width := range []int{80, narrowOverlayWindow} {
				for _, height := range []int{smallestOverlayWindow, 13, 14, 16, 20, 24, 30} {
					runParallelCase(t, fmt.Sprintf("%s+%d staged+%d draft/%d×%d", overlay.name, staged, draft, width, height), func(t *testing.T) {
						m := withStagedRows(overlay.open(t, width, height, draft), staged)

						content := m.View().Content
						frame := strings.Split(content, "\n")
						plainFrame := ansiPattern.ReplaceAllString(content, "")

						if len(frame) > height {
							t.Errorf("composed frame is %d rows on a %d-row terminal (+%d): the input box is off-screen\n%s",
								len(frame), height, len(frame)-height, plainFrame)
						}
						// The footer is the last thing View stacks, so its presence is the proof nothing was
						// pushed past the last row.
						if last := ansiPattern.ReplaceAllString(frame[len(frame)-1], ""); strings.TrimSpace(last) == "" {
							t.Errorf("last frame row is blank, want the ▁ bottom-edge hairline:\n%s", plainFrame)
						}
						// The accounting properties below are about a pane that IS drawn. With the box at
						// its one-row floor every pane fits every window it can be drawn in at all, so
						// giving way there would be a regression, not a give-way; past that floor a draft
						// really can cost a pane its rows, which is the documented outcome for everything
						// but the two DECISION panes (TestDecisionSurfaceStaysOnTheFrame owns those).
						if overlay.block != nil && overlay.block(m.frameOverlays()) == "" {
							if draft == minInputRows {
								t.Fatalf("the pane gave way with the box at its one-row floor:\n%s", plainFrame)
							}
							return
						}
						// …and it did not buy the fit by hiding prose quietly: either the body is on the
						// screen to its last word, or the pane counts out the lines it is not showing —
						// in its body block where it has a row for the marker, on its title row where the
						// window leaves it none, and in whichever wording the width can pay for.
						if overlay.prose && !strings.Contains(plainFrame, frameHeightProseTail) && !elisionMarkerPattern.MatchString(plainFrame) {
							t.Errorf("pane hid prose with no marker anywhere in the frame:\n%s", plainFrame)
						}
						// The same holds for the ROWS. A window granted at least one row seats the first
						// one (popupRowWindow windows around a selection that starts at the top), so the
						// probe missing means the pane is showing NO choices and NO entries — the case the
						// scroll cannot answer, and the one the pane has to count out on its title row.
						if overlay.rowProbe != "" && !strings.Contains(plainFrame, overlay.rowProbe) &&
							!elisionMarkerPattern.MatchString(plainFrame) {
							t.Errorf("pane hid every one of its rows with no marker anywhere in the frame:\n%s", plainFrame)
						}
						// The band answers to the same allocation and owes the same accounting: whatever
						// it is holding back rides its own "… N more queued" marker, cap-driven rows and
						// budget-driven rows alike, in ONE wording.
						assertBandAccountsForItsQueue(t, m, staged, plainFrame)
					})
				}
			}
		}
	}
}

// frameHeightClaim names the one top-level test that runs an overlay through runFrameHeightProperty.
type frameHeightClaim int

const (
	frameHeightSessionBrowser frameHeightClaim = iota
	frameHeightServerPicker
	frameHeightApprovalPrompt
	frameHeightAskPrompt
	frameHeightAutocompleteDropdown
	frameHeightNoPane
	frameHeightClaimKinds
)

// frameHeightProseTail is the proof a prose-bearing pane's body is on the screen IN FULL: it is the
// only place it appears, so the frame either holds it or is holding lines back and must say how many.
const frameHeightProseTail = "END-OF-PROSE"

// frameHeightOverlay is one surface runFrameHeightProperty opens the frame on.
type frameHeightOverlay struct {
	claim    frameHeightClaim // the top-level test that runs it
	name     string
	prose    bool                       // the pane carries a body, so it owes an accounting of whatever it cannot seat
	rowProbe string                     // the label of the pane's FIRST row — the one a granted window always seats
	block    func(frameOverlays) string // this pane's own block, "" when the allocation seated nothing
	open     func(t *testing.T, width, height, draft int) Model
}

// frameHeightOverlays is every boxed overlay the frame-height property runs over, plus the staged
// band on its own.
func frameHeightOverlays() []frameHeightOverlay {
	servers := make([]ServerChoice, 0, 12)
	for i := range 12 {
		servers = append(servers, ServerChoice{
			Name:     fmt.Sprintf("host-%02d", i),
			Endpoint: fmt.Sprintf("http://192.168.64.%d:1111", i+1),
		})
	}
	longProse := strings.Repeat("a long explanation the pane cannot possibly seat in full. ", 12) + frameHeightProseTail

	return []frameHeightOverlay{
		{frameHeightSessionBrowser, "session browser", false, "session number 00", func(o frameOverlays) string { return o.block(paneBrowser) },
			func(t *testing.T, width, height, draft int) Model {
				m := withDraft(t, modelWithOverlayRoomAt(t, width, height, Options{Workspace: "/ws/a"}), draft)
				m.sessionBrowser = browserWithSessions(8)
				return m
			}},
		{frameHeightServerPicker, "server picker", false, "host-00", func(o frameOverlays) string { return o.block(panePicker) },
			func(t *testing.T, width, height, draft int) Model {
				m := withDraft(t, modelWithOverlayRoomAt(t, width, height,
					Options{Workspace: "/ws/a", Server: &fakeServerHost{list: staticServers(servers)}}), draft)
				m.picker = picker{open: true, kind: pickerServer}
				return m
			}},
		{frameHeightApprovalPrompt, "approval prompt", true, "", func(o frameOverlays) string { return o.block(panePrompt) },
			func(t *testing.T, width, height, draft int) Model {
				m := withDraft(t, modelWithOverlayRoomAt(t, width, height, Options{Workspace: "/ws/a"}), draft)
				m.state = stateAwaitingApproval
				m.pending = &approvalReqMsg{Request: domain.ApprovalRequest{
					Tool:      "write_file",
					Reason:    longProse,
					Arguments: []byte(`{"path":"/ws/a/main.go","content":"package main"}`),
					CacheKey:  ordinaryGateKey,
				}}
				m.layout() // the prompt is up: the box gives back the rows the pane needs (draftRowsCeiling)
				return m
			}},
		{frameHeightAskPrompt, "ask prompt", true, "yes, go ahead", func(o frameOverlays) string { return o.block(panePrompt) },
			func(t *testing.T, width, height, draft int) Model {
				m := withDraft(t, modelWithOverlayRoomAt(t, width, height, Options{Workspace: "/ws/a"}), draft)
				m.state = stateAwaitingAsk
				m.pendingAsk = &askReqMsg{Request: domain.AskRequest{
					Question: longProse,
					Choices:  []string{"yes, go ahead", "no", "ask me again later", "stop and let me drive"},
				}}
				m.layout()
				return m
			}},
		// A bare "/" is the whole verb table (commandSpecs — fourteen rows), which is more than any
		// of these windows can seat: the dropdown's own maxAutocompleteItems cap is a taste, and the
		// window is what it has to be spent inside of. The probe is the first row's verb, which a
		// granted window always seats and no other part of the frame writes. The draft sits ABOVE the
		// "/" being typed — the menu is a completion of the last line, not of the whole box.
		{frameHeightAutocompleteDropdown, "autocomplete dropdown", false, "/advice", func(o frameOverlays) string { return o.block(paneDropdown) },
			func(t *testing.T, width, height, draft int) Model {
				m := modelWithOverlayRoomAt(t, width, height, Options{Workspace: "/ws/a"})
				value := "/"
				if draft > 1 {
					value = draftLines(draft-1) + "\n/"
				}
				m.input.SetValue(value)
				m.autocomplete = m.computeAutocomplete(m.caretByteOffset())
				m.layout()
				return m
			}},
		// The band on its own. Six rows at its worst case — the cap, the overflow marker and the two
		// framing rows — is more than the four a twelve-row terminal has to give, so the strip
		// overflowed the frame with no pane open at all.
		{frameHeightNoPane, "no pane", false, "", nil, func(t *testing.T, width, height, draft int) Model {
			return withDraft(t, modelWithOverlayRoomAt(t, width, height, Options{Workspace: "/ws/a"}), draft)
		}},
	}
}

// frameHeightOverlayClaimed is the overlay the claim names, failing the test when there is not
// exactly one.
func frameHeightOverlayClaimed(t *testing.T, claim frameHeightClaim) frameHeightOverlay {
	t.Helper()
	var found []frameHeightOverlay
	for _, overlay := range frameHeightOverlays() {
		if overlay.claim == claim {
			found = append(found, overlay)
		}
	}
	if len(found) != 1 {
		t.Fatalf("claim %d names %d overlays, want exactly one", claim, len(found))
	}
	return found[0]
}

// TestFrameNeverExceedsTheTerminalHeightClaimsEveryOverlayOnce keeps the split property whole: each
// overlay is claimed by exactly one of the top-level tests below and each claim names exactly one
// overlay, so their union is the property over every overlay.
func TestFrameNeverExceedsTheTerminalHeightClaimsEveryOverlayOnce(t *testing.T) {
	t.Parallel()
	claimed := [frameHeightClaimKinds][]string{}
	for _, overlay := range frameHeightOverlays() {
		if overlay.claim < 0 || overlay.claim >= frameHeightClaimKinds {
			t.Errorf("overlay %q carries claim %d, which no test makes", overlay.name, overlay.claim)
			continue
		}
		claimed[overlay.claim] = append(claimed[overlay.claim], overlay.name)
	}
	for claim, names := range claimed {
		if len(names) != 1 {
			t.Errorf("claim %d names overlays %q, want exactly one", claim, names)
		}
	}
}

func TestFrameNeverExceedsTheTerminalHeightSessionBrowser(t *testing.T) {
	t.Parallel()
	runFrameHeightProperty(t, frameHeightOverlayClaimed(t, frameHeightSessionBrowser))
}

func TestFrameNeverExceedsTheTerminalHeightServerPicker(t *testing.T) {
	t.Parallel()
	runFrameHeightProperty(t, frameHeightOverlayClaimed(t, frameHeightServerPicker))
}

func TestFrameNeverExceedsTheTerminalHeightApprovalPrompt(t *testing.T) {
	t.Parallel()
	runFrameHeightProperty(t, frameHeightOverlayClaimed(t, frameHeightApprovalPrompt))
}

func TestFrameNeverExceedsTheTerminalHeightAskPrompt(t *testing.T) {
	t.Parallel()
	runFrameHeightProperty(t, frameHeightOverlayClaimed(t, frameHeightAskPrompt))
}

func TestFrameNeverExceedsTheTerminalHeightAutocompleteDropdown(t *testing.T) {
	t.Parallel()
	runFrameHeightProperty(t, frameHeightOverlayClaimed(t, frameHeightAutocompleteDropdown))
}

func TestFrameNeverExceedsTheTerminalHeightNoPane(t *testing.T) {
	t.Parallel()
	runFrameHeightProperty(t, frameHeightOverlayClaimed(t, frameHeightNoPane))
}

// TestFrameFitsEveryHeightDownToItsFloor covers the window sizes the property above deliberately
// starts ABOVE (FOLLOW-UP-K). smallestOverlayWindow is the shortest terminal a PANE can be drawn
// in; it is not the shortest terminal the frame can be composed on, and between the two the frame
// was overflowing at idle with nothing open at all — a 9-row frame on an 8-row terminal, because
// layout() floors the viewport WIDGET at one row and the frame composed that row whether or not the
// window had paid for it.
//
// Two properties, on either side of frameFloorRows():
//
//   - At and above the floor the frame FITS, at every draft length and with the band and every pane
//     open beside it. The transcript is what has already gone to nothing here (transcriptBudget), so
//     the fit is the chrome's alone.
//   - Below the floor the frame is EXACTLY its floor and never a row more, whatever is open and
//     however long the draft. That is the documented outcome (layout.md, "the frame's own floor"):
//     the box's one content row, its two borders, the gap, both hairlines, the status line and the
//     footer's line are each something the layout forbids giving way, so nothing is left to shed — and what
//     the frame must not do is go on GROWING under a window it already does not fit, which is what a
//     draft, a queue or a pane did before the allocation reached them.
func TestFrameFitsEveryHeightDownToItsFloor(t *testing.T) {
	t.Parallel()
	openers := []struct {
		name string
		open func(Model) Model
	}{
		{"nothing open", func(m Model) Model { return m }},
		{"session browser", func(m Model) Model {
			m.sessionBrowser = browserWithSessions(8)
			return m
		}},
		{"ask prompt", func(m Model) Model {
			m.state = stateAwaitingAsk
			m.pendingAsk = &askReqMsg{Request: domain.AskRequest{
				Question: "which way?",
				Choices:  []string{"left", "right"},
			}}
			return m
		}},
	}

	floor := modelWithOverlayRoomAt(t, 80, 24, Options{Workspace: "/ws/a"}).frameFloorRows()
	for _, o := range openers {
		for _, staged := range []int{0, 5} {
			for _, draft := range []int{1, 3, 6, 12} {
				for _, width := range []int{80, narrowOverlayWindow} {
					for _, height := range []int{1, 4, 6, 7, floor, 9, 10, 11, smallestOverlayWindow} {
						runParallelCase(t, fmt.Sprintf("%s+%d staged+%d draft/%d×%d", o.name, staged, draft, width, height), func(t *testing.T) {
							m := withStagedRows(modelWithOverlayRoomAt(t, width, height, Options{Workspace: "/ws/a"}), staged)
							m = withDraft(t, o.open(m), draft)

							content := m.View().Content
							plainFrame := ansiPattern.ReplaceAllString(content, "")
							rows := len(strings.Split(content, "\n"))

							if height >= m.frameFloorRows() && rows > height {
								t.Fatalf("composed frame is %d rows on a %d-row terminal (+%d):\n%s",
									rows, height, rows-height, plainFrame)
							}
							if height < m.frameFloorRows() && rows != m.frameFloorRows() {
								t.Fatalf("composed frame is %d rows on a %d-row terminal, want the %d-row floor:\n%s",
									rows, height, m.frameFloorRows(), plainFrame)
							}
							// The floor is a floor because of what is standing on it: the box the human types
							// into, with a row of their draft on it, and the footer under it (layout.md).
							if !strings.Contains(plainFrame, "draft line") {
								t.Errorf("the input box shows none of the draft:\n%s", plainFrame)
							}
							if got := m.input.Height(); got < minInputRows {
								t.Errorf("input box is %d rows, want at least %d", got, minInputRows)
							}
							last := ansiPattern.ReplaceAllString(strings.Split(content, "\n")[rows-1], "")
							if strings.TrimSpace(last) == "" {
								t.Errorf("last frame row is blank, want the ▁ bottom-edge hairline:\n%s", plainFrame)
							}
						})
					}
				}
			}
		}
	}
}

// assertBandAccountsForItsQueue holds the band to the popup panes' rule: a surface that drops rows
// because the frame's allocation left it no room for them says how many, in its own one marker. The
// band that is gone ENTIRELY is the one case with no row to say it on, and the status line's
// "N queued" readout is what carries the count there (layout.md) — so that readout has to be on the
// frame, not merely composed into a slot the window then clipped.
func assertBandAccountsForItsQueue(t *testing.T, m Model, staged int, plainFrame string) {
	t.Helper()
	if staged == 0 {
		return
	}
	shown := 0
	for i := range staged {
		if strings.Contains(plainFrame, fmt.Sprintf("staged remark %02d", i)) {
			shown++
		}
	}
	if shown == staged {
		return
	}
	if shown == 0 {
		if want := fmt.Sprintf("%d queued", staged); !strings.Contains(plainFrame, want) {
			t.Errorf("the band is gone and the status line does not carry %q either:\n%s", want, plainFrame)
		}
		return
	}
	if want := fmt.Sprintf("… %d more queued", staged-shown); !strings.Contains(plainFrame, want) {
		t.Errorf("band shows %d of %d staged rows without the %q marker:\n%s", shown, staged, want, plainFrame)
	}
}

// TestDecisionSurfaceStaysOnTheFrame is the rule the frame-wide row allocation broke on its way in
// (FOLLOW-UP-I): a surface whose KEYS ARE LIVE may not be missing from the frame. The approval and
// ask prompts are the two, and they are the case that matters most — the run is blocked on them,
// a/d/s and ↑↓/⏎ answer them from anywhere, and what an approval authorises is a tool call.
//
// Under the new allocation the SOLE prompt was simply not drawn whenever the viewport came out
// under four rows, and a multi-line draft in the input box is enough to do that well above the
// documented twelve-row floor: at 12 and 13 rows a three-line draft left the frame two or three
// rows above the box, the pane fell off the allocation, and the whole of what the frame then said
// about the decision was the status line's "approval needed" — no tool name, with the decision keys
// still live. So the box's EXTRA draft rows now give way to the prompt (draftRowsCeiling) — the box
// itself never does, which is what the assertions after the probe pin: it keeps a content row, it
// keeps the draft verbatim, and the footer under it is still the frame's last line.
//
// The draft reaches the two prompts by different routes because the states differ: an approval
// interrupts a draft the human was typing at the agent, while an ask BORROWS the box and empties
// it, so its draft is the answer being typed INTO it — the question pane has to survive the box it
// is being answered in.
func TestDecisionSurfaceStaysOnTheFrame(t *testing.T) {
	t.Parallel()
	longProse := strings.Repeat("a long explanation the pane cannot possibly seat in full. ", 12)

	prompts := []struct {
		name  string
		probe string // the identity the decision turns on; only the pane writes it
		raise func(t *testing.T, m Model, draft int) Model
	}{
		{"approval prompt", "Approve write_file?", func(t *testing.T, m Model, draft int) Model {
			t.Helper()
			startStubWorker(t, &m)
			m = withDraft(t, m, draft)
			return step(t, m, approvalReqMsg{Request: domain.ApprovalRequest{
				Tool:      "write_file",
				Reason:    longProse,
				Arguments: []byte(`{"path":"/ws/a/main.go","content":"package main"}`),
				CacheKey:  ordinaryGateKey,
			}})
		}},
		// The ask prompt has no title any more (askPrompt): the QUESTION is its identity, so the probe
		// is the lead of it — and unlike a title, a question is body, which the shortest windows grant
		// no room at all. There the question falls back onto the pane's own top border
		// (popupRowStyle.titleFromBody) rather than being stated as a count, so this pane owes the probe on
		// the same terms the approval prompt does: on EVERY window it is drawn in, the human can read
		// what the live ⏎ would answer.
		{"ask prompt", "a long explanation", func(t *testing.T, m Model, draft int) Model {
			t.Helper()
			startStubWorker(t, &m)
			m = step(t, m, askReqMsg{Request: domain.AskRequest{
				Question: longProse,
				Choices:  []string{"yes, go ahead", "no", "ask me again later"},
			}})
			return withDraft(t, m, draft) // the answer being typed into the borrowed box
		}},
	}

	for _, p := range prompts {
		for _, staged := range []int{0, 5} {
			for _, draft := range []int{1, 2, 3, 5, 8} {
				for _, width := range []int{80, narrowOverlayWindow} {
					for _, height := range []int{smallestOverlayWindow, 13, 14, 15, 16, 20, 24} {
						runParallelCase(t, fmt.Sprintf("%s+%d staged+%d draft/%d×%d", p.name, staged, draft, width, height), func(t *testing.T) {
							m := withStagedRows(modelWithOverlayRoomAt(t, width, height, Options{Workspace: "/ws/a"}), staged)
							m = p.raise(t, m, draft)

							content := m.View().Content
							frame := strings.Split(content, "\n")
							plainFrame := ansiPattern.ReplaceAllString(content, "")
							if len(frame) > height {
								t.Fatalf("composed frame is %d rows on a %d-row terminal (+%d):\n%s",
									len(frame), height, len(frame)-height, plainFrame)
							}
							if m.frameOverlays().block(panePrompt) == "" {
								t.Fatalf("the frame seated no prompt pane at all while its keys are live:\n%s", plainFrame)
							}
							pane := ansiPattern.ReplaceAllString(m.frameOverlays().block(panePrompt), "")
							if !strings.Contains(pane, p.probe) {
								t.Errorf("the pane does not carry %q — the decision's own identity:\n%s", p.probe, plainFrame)
							}
							// The box gave rows back; it did not go away. It is still drawn, still holds the
							// draft (the widget scrolls what it cannot seat), and still has its floor of one
							// content row — "the input box never gives way" is about the BOX.
							if !strings.Contains(plainFrame, "draft line") {
								t.Errorf("the input box shows none of the draft — the box itself must never give way:\n%s", plainFrame)
							}
							if got := m.input.Height(); got < minInputRows {
								t.Errorf("input box is %d rows, want at least %d", got, minInputRows)
							}
							if got := m.input.Value(); got != draftLines(draft) {
								t.Errorf("the draft itself changed to %q; only the rows it is DRAWN on may give way", got)
							}
							if last := ansiPattern.ReplaceAllString(frame[len(frame)-1], ""); strings.TrimSpace(last) == "" {
								t.Errorf("last frame row is blank, want the ▁ bottom-edge hairline:\n%s", plainFrame)
							}
						})
					}
				}
			}
		}
	}
}

// TestFrameSurfacesGiveWayInOrder pins the PRECEDENCE the shared allocation resolves ties by, which
// the frame-height property alone cannot see: a frame that fits is satisfiable by dropping the wrong
// thing. The order is the transcript, then the staged band, then the panes — dropdown first among
// those, the modal prompt last — and never the input box or the footer (layout.md).
//
// The two-pane rows keep the allocation a set rather than a subtraction. A dropdown used to reach a
// modal prompt by simply surviving into it — no fold closed it — and that is now closed at the
// source (TestModalPromptDismissesTheDropdown), so these rows are constructed rather than driven.
// They stay: the ORDER is the contract, and every renderer is callable for a pane the Model's own
// flags have not opened (popupBudget), so the arbitration has to be right whether or not today's
// folds can produce the pair.
func TestFrameSurfacesGiveWayInOrder(t *testing.T) {
	t.Parallel()
	askPrompt := func(m Model) Model {
		m.state = stateAwaitingAsk
		m.pendingAsk = &askReqMsg{Request: domain.AskRequest{Question: "which way?", Choices: []string{"left", "right"}}}
		return m
	}
	dropdown := func(m Model) Model {
		m.input.SetValue("/")
		m.autocomplete = m.computeAutocomplete(m.caretByteOffset())
		return m
	}

	cases := []struct {
		name       string
		height     int
		staged     int
		open       func(Model) Model
		wantDrawn  []string // text that must be on the frame
		wantAbsent []string // text the allocation must have given way on
	}{
		// The band gives way before the pane the human is acting on, even though it sits closer to
		// the box: the dropdown is a live filter being typed into, the band a passive reminder whose
		// count the status line repeats anyway.
		{"band yields to the dropdown", 12, 2, dropdown,
			[]string{"commands and skills", "2 queued"}, []string{"staged remark 01"}},
		{"band yields to the prompt", 12, 2, askPrompt,
			[]string{"which way?"}, []string{"staged remark 01"}},
		// …and both are seated the moment the window can pay for both.
		{"both fit with room", 20, 2, dropdown,
			[]string{"commands and skills", "staged remark 01"}, nil},
		// Two panes wanting the same four rows: the dropdown is the one that gives way, because the
		// prompt is what the run is blocked on.
		{"dropdown yields to the prompt", 12, 0, func(m Model) Model { return dropdown(askPrompt(m)) },
			[]string{"which way?"}, []string{"commands and skills"}},
		{"both panes fit with room", 20, 0, func(m Model) Model { return dropdown(askPrompt(m)) },
			[]string{"which way?", "commands and skills"}, nil},
	}

	for _, c := range cases {
		for _, width := range []int{80, narrowOverlayWindow} {
			t.Run(fmt.Sprintf("%s/%d×%d", c.name, width, c.height), func(t *testing.T) {
				t.Parallel()
				m := c.open(withStagedRows(modelWithOverlayRoomAt(t, width, c.height, testOpts), c.staged))

				content := m.View().Content
				plainFrame := ansiPattern.ReplaceAllString(content, "")
				if got := len(strings.Split(content, "\n")); got > c.height {
					t.Fatalf("composed frame is %d rows on a %d-row terminal (+%d):\n%s",
						got, c.height, got-c.height, plainFrame)
				}
				for _, want := range c.wantDrawn {
					if !strings.Contains(plainFrame, want) {
						t.Errorf("%q is not on the frame — the wrong surface gave way:\n%s", want, plainFrame)
					}
				}
				for _, absent := range c.wantAbsent {
					if strings.Contains(plainFrame, absent) {
						t.Errorf("%q is on the frame — it should have given way first:\n%s", absent, plainFrame)
					}
				}
			})
		}
	}
}

// TestOverlayNamesTheRowsItCannotShow is the row half of what the approval prompt's
// TestModelApprovalNamesTheProseItCannotShow pins for prose, and it pins the placement rather than
// the mere presence the frame property above settles for. Between 12 and 16 rows popupBudget grants
// a row-bearing pane a window of ZERO, and until now that pane simply rendered without its list: the
// ask prompt showed none of its four answers — with the hint still reading "↑↓ select", so the
// human was invited to choose between choices that were nowhere on the screen — and /sessions showed
// none of its eight entries. Off-window rows are one keypress away and need no marker; rows there is
// no window for at all are hidden, and hidden is what this pane may never be silent about.
//
// It runs at narrowOverlayWindow as well as at 80 columns for the same reason the prose property
// does: the marker rides the title row here too, and a title row is where a narrow pane loses the
// count if it is composed long and clipped. The ask prompt is the pane where that title row is now
// the top BORDER (askPrompt draws no title of its own) — same marker, same accounting, one row
// higher — so where the count is stated is per-pane and only where it is stated differs.
func TestOverlayNamesTheRowsItCannotShow(t *testing.T) {
	t.Parallel()
	choices := []string{"yes, go ahead", "no", "ask me again later", "stop and let me drive"}

	panes := []struct {
		name      string
		probe     string // a label that appears only in the pane's rows
		rows      int    // the entries on offer, every one of which these windows drop
		bodyLines int    // the pane's wrapped body, one line at both widths — 0 where it has none
		chrome    int    // the pane's irreducible rows: everything past them is seated body
		titleLine int    // the line the marker rides — the title row, or the top border where the title is in it
		windows   []int  // the terminal heights at which this pane's row window is ZERO
		render    func(m Model) string
	}{
		// The ask prompt's chrome is three rows, not four: its name went into the question itself, so
		// the marker rides the top border (line 0) and the row it used to cost is a row of body. That
		// one extra row is also why its zero-window range stops at 15 — at 16 the pane seats the first
		// answer and the rest are a keypress away, which is scrolling rather than hiding.
		{"ask prompt", "ask me again later", len(choices), 1, 3, 0, []int{smallestOverlayWindow, 13, 14, 15}, func(m Model) string {
			return m.askPrompt(domain.AskRequest{Question: "which way?", Choices: choices})
		}},
		{"session browser", "session number 00", 8, 0, 4, 1, []int{smallestOverlayWindow, 13, 14, 15, 16}, func(m Model) string {
			m.sessionBrowser = browserWithSessions(8)
			return m.renderSessionBrowser()
		}},
		// The dropdown owes the same accounting in the same marker, and it is the pane where a silent
		// drop reads worst: the human is mid-keystroke and the hint under the empty pane still offers
		// "↑/↓ select · ⏎/tab accept", so nothing distinguishes a menu the window swallowed from a
		// filter that matched nothing.
		{"command dropdown", "/clear", len(commandSpecs), 0, 4, 1, []int{smallestOverlayWindow, 13, 14, 15, 16}, func(m Model) string {
			// A bound model with a thinking-effort dial, so the menu holds all len(commandSpecs) rows
			// above: /effort is the one row a dial-less binding withholds (commandSpec.gatedByEffort).
			m.hb.effort = domain.EffortSupport{Supported: true}
			m.input.SetValue("/")
			m.autocomplete = m.computeAutocomplete(m.caretByteOffset())
			return m.renderAutocomplete()
		}},
	}

	for _, p := range panes {
		for _, width := range []int{80, narrowOverlayWindow} {
			for _, height := range p.windows {
				t.Run(fmt.Sprintf("%s/%d×%d", p.name, width, height), func(t *testing.T) {
					t.Parallel()
					m := modelWithOverlayRoomAt(t, width, height, Options{Workspace: "/ws/a"})
					pane := p.render(m)
					flat := ansiPattern.ReplaceAllString(pane, "")
					rows := strings.Split(flat, "\n")

					if got := lipgloss.Height(pane); got > m.viewport.Height() {
						t.Errorf("pane is %d rows on a %d-row viewport (+%d): the input box goes off the frame\n%s",
							got, m.viewport.Height(), got-m.viewport.Height(), flat)
					}
					if strings.Contains(flat, p.probe) {
						t.Fatalf("the pane seated a row at %d×%d — test premise broken:\n%s", width, height, flat)
					}

					// Everything past the pane's irreducible rows (its two borders, its hint, and its
					// title where it draws one) is body it managed to seat; the rest of the body, and
					// every row, is what the title owes a count for — one marker for everything the
					// pane is holding back.
					bodyShown := len(rows) - p.chrome
					if bodyShown < 0 || bodyShown > p.bodyLines {
						t.Fatalf("pane seated %d body rows of %d — test premise broken:\n%s", bodyShown, p.bodyLines, flat)
					}
					title := strings.Trim(rows[p.titleLine], "│╭╮─ ")
					if !elisionMarkerPattern.MatchString(title) {
						t.Fatalf("title row = %q, want the marker for the rows the pane is not showing", title)
					}
					if want := p.rows + p.bodyLines - bodyShown; !strings.Contains(title, fmt.Sprintf("+%d", want)) {
						t.Errorf("title row = %q, want it to count the %d lines the pane is holding back", title, want)
					}
				})
			}
		}
	}
}

// TestSessionUsageTotalsSurviveTheRecord pins the persistence half of the session's accounting: the
// main agent's cumulative totals are written with the record and reopened with it, by BOTH resume
// paths — the startup replay and the in-app browser — so a reopened session reports what it has
// spent instead of nothing. The save that follows carries the restored totals PLUS what the session
// has spent since — the engine's reading restarts at zero on a restore, so it is folded onto the
// record's base (Model.usageBase) rather than replacing it — which is the round trip through the
// SessionHost seam.
func TestSessionUsageTotalsSurviveTheRecord(t *testing.T) {
	t.Parallel()
	want := session.Usage{Calls: 3, PromptTokens: 21000, CompletionTokens: 1500, TotalTokens: 22500}

	t.Run("a startup resume reopens the stored accounting", func(t *testing.T) {
		t.Parallel()
		m := newModel(context.Background(), &fakeEngine{}, Options{
			Resumed: &ResumedSession{Title: "france question", CtxUsed: 4096, Usage: want},
			UI:      testUIPrefs,
		}, nil)

		if got := m.usage; got != domain.Usage(want) {
			t.Errorf("totals after a startup resume = %+v, want the stored %+v", got, want)
		}
	})

	t.Run("a browser resume reopens it and the next save carries it back", func(t *testing.T) {
		t.Parallel()
		host := &fakeSessionHost{}
		host.seed(session.Record{
			Meta: session.Meta{
				ID: "sess-1", Title: "france question", Workspace: "/ws/a",
				UpdatedAt: time.Now(), CtxUsed: 8192, UserMsgs: 1, Usage: want,
			},
			Session: domain.Session{Version: domain.SessionVersion, State: []byte(`{"k":1}`)},
		})
		m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
		m = openBrowser(t, m)

		m, cmd := stepCmd(t, m, keyEnter())
		if cmd == nil {
			t.Fatal("enter dispatched no Load Cmd")
		}
		m = foldResume(t, m, cmd)

		if got := m.usage; got != domain.Usage(want) {
			t.Errorf("totals after a browser resume = %+v, want the stored %+v", got, want)
		}

		// RestoreSession zeroed the engine's tally, so the first reading of the reopened session counts
		// one call — it must ADD to the record's totals, or the save writes back less than the session
		// had already spent.
		m = m.foldEvent(mainUsage(6000, 400, 6400, 6000, 400, 6400, 1))

		m.transcript.addUser("and its population?", nil) // a save is gated on a sent prompt
		m = driveOneSave(t, m, domain.Session{})
		calls := host.savedCalls()
		if len(calls) == 0 {
			t.Fatal("the resumed session saved nothing")
		}
		wantSaved := session.Usage{Calls: 4, PromptTokens: 27000, CompletionTokens: 1900, TotalTokens: 28900}
		if got := calls[len(calls)-1].usage; got != wantSaved {
			t.Errorf("saved totals = %+v, want the reopened %+v plus the reading since = %+v", got, want, wantSaved)
		}
	})
}

// loadingBrowserModel opens the browser over one seeded record and presses ⏎ on it, returning the
// model with the load in flight (holdSessionLoad) and the Load Cmd still unrun.
func loadingBrowserModel(t *testing.T, eng *fakeEngine) (Model, tea.Cmd) {
	t.Helper()
	host := &fakeSessionHost{}
	host.seed(session.Record{
		Meta:    session.Meta{ID: "sess-1", Title: "loaded", Workspace: "/ws/a", UpdatedAt: time.Now()},
		Session: domain.Session{Version: domain.SessionVersion, State: []byte(`{"k":1}`)},
	})
	m := openBrowser(t, newBrowserModel(t, eng, host, "/ws/a"))
	m, loadCmd := stepCmd(t, m, keyEnter())
	if loadCmd == nil || !m.holds.has(holdSessionLoad) {
		t.Fatal("enter on the browser started no load")
	}
	return m, loadCmd
}

// A message sent between the browser's accept and the record landing opens no Exchange: the restore
// is still to come, and a worker started now would drive the Agent beside it. The line stays in the
// box with the load's note, and ⏎ once the record has landed sends it.
func TestSendDuringSessionLoad(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{}
	m, loadCmd := loadingBrowserModel(t, eng)

	m.input.SetValue("hello")
	m = step(t, m, keyEnter())

	if m.state != stateIdle || m.busy() {
		t.Fatalf("state = %v, want idle — no Exchange opened during the load", m.state)
	}
	if got := m.input.Value(); got != "hello" {
		t.Errorf("input = %q, want the typed line left in the box", got)
	}
	assertLastNote(t, m, sessionLoadHoldNote)

	m = foldResume(t, m, loadCmd)
	if len(eng.restores()) != 1 {
		t.Fatalf("RestoreSession calls = %d, want the load to restore once", len(eng.restores()))
	}
	m.input.SetValue("hello")
	m = step(t, m, keyEnter())
	if !m.busy() {
		t.Error("⏎ after the load landed opened no Exchange")
	}
}

// /continue during a session load starts no worker either: it answers with the load's note.
func TestContinueDuringSessionLoad(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{}
	m, _ := loadingBrowserModel(t, eng)

	m.input.SetValue("/continue")
	m = step(t, m, keyEnter())

	if m.state != stateIdle || m.busy() {
		t.Fatalf("state = %v, want idle — /continue started no worker during the load", m.state)
	}
	assertLastNote(t, m, sessionLoadHoldNote)
}

// A record that lands while a worker drives the engine is not restored: the restore would swap the
// conversation out from under the running Exchange.
func TestResumeLoadedWhileBusy(t *testing.T) {
	t.Parallel()
	eng := &fakeEngine{}
	m, loadCmd := loadingBrowserModel(t, eng)
	startStubWorker(t, &m) // forced: a worker running when the record lands

	m = step(t, m, untickedMsg(t, loadCmd))

	if got := eng.restores(); len(got) != 0 {
		t.Errorf("RestoreSession calls = %v, want none while a worker runs", got)
	}
	if m.holds.has(holdSessionLoad) {
		t.Error("the load hold outlived the landed record")
	}
	assertLastNote(t, m, resumeBusyNote)
}

// liveRowWith is the LiveSession the host lists for a record-less session another instance is
// running, its journal and record paths the watch fixture's.
func liveRowWith(f *watchFixture, title, workspace string, at time.Time) LiveSession {
	return LiveSession{
		ID:          f.src.id,
		Title:       title,
		Workspace:   workspace,
		At:          at,
		RecordPath:  f.src.recordPath,
		JournalPath: f.src.journalPath,
		openJournal: f.src.openJournal,
	}
}

// paintedLine is the one line of the painted frame that carries text, or "" when none does.
func paintedLine(painted, text string) string {
	for line := range strings.SplitSeq(painted, "\n") {
		if strings.Contains(line, text) {
			return line
		}
	}
	return ""
}

// /sessions marks every row another instance is running with `● live` — a record-less run gets a
// row of its own, from its journal's frame, placed by the frame's time — and ⏎ on a live row enters
// watch mode with its legend in the box. A watch loads nothing: no load hold is taken, and the
// watcher's own running workflows raise no "stop running workflows?" confirm.
func TestSessionBrowserMarksLiveRowsAndWatchesThem(t *testing.T) {
	t.Parallel()
	now := time.Now()
	f := newWatchFixture(t, "headless run", nil, 0)
	host := &fakeSessionHost{}
	storeMeta(host, "sess-held", "running elsewhere", "/ws/a", now.Add(-time.Minute), 0, nil)
	storeMeta(host, "sess-old", "an older one", "/ws/a", now.Add(-time.Hour), 0, nil)
	host.live = []LiveSession{
		liveRowWith(f, "headless run", "/ws/a", now),
		{ID: "sess-held", Title: "running elsewhere", Workspace: "/ws/a", At: now.Add(-time.Minute)},
	}
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m.workflows.live = map[string]backgroundWorkflow{"wf-own": {name: "nightly"}}
	m = openBrowser(t, m)

	var ids []string
	for _, meta := range m.sessionBrowserView().metas {
		ids = append(ids, meta.ID)
	}
	if want := []string{watchSessionID, "sess-held", "sess-old"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("browser rows = %v; want %v (the record-less run first by its frame's time, no row twice)", ids, want)
	}
	painted := plain(m.View())
	for title, wantLive := range map[string]bool{"headless run": true, "running elsewhere": true, "an older one": false} {
		line := paintedLine(painted, title)
		if line == "" {
			t.Fatalf("no painted row names %q:\n%s", title, painted)
		}
		if got := strings.Contains(line, liveRowCell); got != wantLive {
			t.Errorf("row %q shows %q = %v; want %v: %q", title, liveRowCell, got, wantLive, line)
		}
	}

	m, cmd := stepCmd(t, m, keyEnter()) // the newest row: the record-less run
	if !m.watch.isActive {
		t.Fatal("⏎ on a live row did not enter watch mode")
	}
	if m.watch.source.journalPath != f.src.journalPath || m.watch.source.recordPath != f.src.recordPath {
		t.Errorf("watch source = %+v; want the live row's journal and record", m.watch.source)
	}
	if m.holds.has(holdSessionLoad) {
		t.Error("⏎ on a live row took the session-load hold; a watch loads nothing")
	}
	if m.boundaryConfirmOpen() {
		t.Error("⏎ on a live row asked to stop the running workflows; a watch leaves the session where it is")
	}
	if m.sessionBrowser.open {
		t.Error("the browser stayed open over the watch")
	}
	if cmd == nil {
		t.Fatal("entering the watch scheduled no journal read")
	}
	m = step(t, m, cmd())
	want := fmt.Sprintf(watchLegendFormat, "headless run")
	if got := plain(m.View()); !strings.Contains(got, want) {
		t.Errorf("the box does not show the watch legend %q:\n%s", want, got)
	}
}

// Deleting or renaming a live row is refused with the host's held line, exactly as for any record
// another apogee has open, and the re-list keeps the row and its `● live` cell.
func TestSessionBrowserLiveRowRefusesDeleteAndRename(t *testing.T) {
	t.Parallel()
	held := &session.HeldError{ID: watchSessionID, PID: 4242}
	for _, tc := range []struct {
		name string
		verb func(t *testing.T, m Model) (Model, tea.Cmd)
		want string
	}{
		{"delete", func(t *testing.T, m Model) (Model, tea.Cmd) {
			m = step(t, m, keyCtrl('d'))
			return stepCmd(t, m, keyRune('y'))
		}, "could not delete session: " + held.Error()},
		{"rename", func(t *testing.T, m Model) (Model, tea.Cmd) {
			m = step(t, m, keyCtrl('r'))
			m = step(t, m, keyRune('!'))
			return stepCmd(t, m, keyEnter())
		}, "could not rename session: " + held.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWatchFixture(t, "headless run", nil, 0)
			host := &fakeSessionHost{deleteErr: held, renameErr: held}
			host.live = []LiveSession{liveRowWith(f, "headless run", "/ws/a", time.Now())}
			m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
			m = openBrowser(t, m)

			m, cmd := tc.verb(t, m)
			if cmd == nil {
				t.Fatal("the verb dispatched no record write")
			}
			m = runWrites(t, m, cmd)

			if !hasEntry(m, entryNote, tc.want) {
				t.Errorf("the refusal was not noted; want %q in %v", tc.want, noteTexts(m))
			}
			if m.watch.isActive {
				t.Error("a refused verb entered watch mode")
			}
			if _, isLive := m.sessionBrowser.live[watchSessionID]; !isLive || !m.sessionBrowser.open {
				t.Errorf("after the re-list the browser open = %v with live %v; want it open on the live row",
					m.sessionBrowser.open, m.sessionBrowser.live)
			}
		})
	}
}

// A host that cannot list the live sessions costs the pane its live rows, not the open: the stored
// rows list, unmarked, and the failure is noted.
func TestSessionBrowserLiveListFailureKeepsTheStoredRows(t *testing.T) {
	t.Parallel()
	host := &fakeSessionHost{liveErr: errors.New("permission denied")}
	storeMeta(host, "sess-1", "stored", "/ws/a", time.Now(), 0, nil)
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")
	m = openBrowser(t, m)

	if !m.sessionBrowser.open || len(m.sessionBrowserView().metas) != 1 {
		t.Fatalf("browser open = %v over %d rows; want it open over the stored row", m.sessionBrowser.open, len(m.sessionBrowserView().metas))
	}
	if want := "could not list live sessions: permission denied"; !hasEntry(m, entryNote, want) {
		t.Errorf("the live-list failure was not noted; want %q in %v", want, noteTexts(m))
	}
	if strings.Contains(plain(m.View()), liveRowCell) {
		t.Error("a row is marked live although no live session was listed")
	}
}

// watchedHomeLabel is the label the watched-home fixtures are configured under.
const watchedHomeLabel = "bob"

// watchedFinished is a finished session of the watched home: f's record, listed with its own facts.
func watchedFinished(f *watchFixture, title, workspace string, at time.Time) WatchedSession {
	return WatchedSession{
		Home:       watchedHomeLabel,
		Meta:       session.Meta{ID: f.src.id, Title: title, Workspace: workspace, UpdatedAt: at, UserMsgs: 1},
		RecordPath: f.src.recordPath,
	}
}

// watchedLive is a live, record-less session of the watched home: f's journal, listed from its frame.
func watchedLive(f *watchFixture, title, workspace string, at time.Time) WatchedSession {
	live := liveRowWith(f, title, workspace, at)
	live.Home = watchedHomeLabel
	return WatchedSession{Home: watchedHomeLabel, RecordPath: live.RecordPath, Live: &live}
}

// /sessions mixes the watched homes' sessions in by time, each tagged `· <label>` — a live one with
// its `● live` cell too — and leaves out a watched session whose id the own home lists already.
func TestSessionsBrowserListsWatchedRowsTagged(t *testing.T) {
	t.Parallel()
	now := time.Now()
	finished := newWatchFixture(t, "bobs finished run", recordHeadEntries(), 3)
	running := newWatchFixture(t, "bobs live run", nil, 0)
	running.src.id = "20261017T130000Z-0000aaaa"
	host := &fakeSessionHost{}
	storeMeta(host, "sess-mine", "my own run", "/ws/a", now.Add(-2*time.Minute), 0, nil)
	host.watched = []WatchedSession{
		watchedFinished(finished, "bobs finished run", "/ws/a", now.Add(-time.Minute)),
		watchedLive(running, "bobs live run", "/ws/a", now),
		{Home: watchedHomeLabel, Meta: session.Meta{ID: "sess-mine", Title: "a copy", Workspace: "/ws/a"}},
	}
	m := newBrowserModel(t, &fakeEngine{}, host, "/ws/a")

	m = openBrowser(t, m)

	var ids []string
	for _, meta := range m.sessionBrowserView().metas {
		ids = append(ids, meta.ID)
	}
	if want := []string{running.src.id, finished.src.id, "sess-mine"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("browser rows = %v; want %v (mixed in by time, the own id listed once)", ids, want)
	}
	painted := plain(m.View())
	for title, want := range map[string]struct{ isTagged, isLive bool }{
		"bobs finished run": {isTagged: true},
		"bobs live run":     {isTagged: true, isLive: true},
		"my own run":        {},
	} {
		line := paintedLine(painted, title)
		if line == "" {
			t.Fatalf("no painted row names %q:\n%s", title, painted)
		}
		if got := strings.Contains(line, title+" · "+watchedHomeLabel); got != want.isTagged {
			t.Errorf("row %q tagged = %v; want %v: %q", title, got, want.isTagged, line)
		}
		if got := strings.Contains(line, liveRowCell); got != want.isLive {
			t.Errorf("row %q live = %v; want %v: %q", title, got, want.isLive, line)
		}
	}
}

// ⏎ on a live row of a watched home watches it as it runs, as a session of a watched home: the
// watch is foreign, so a finish never offers ⏎ resume.
func TestSessionsBrowserWatchesAWatchedLiveRow(t *testing.T) {
	t.Parallel()
	running := newWatchFixture(t, "bobs live run", nil, 0)
	host := &fakeSessionHost{watched: []WatchedSession{watchedLive(running, "bobs live run", "/ws/a", time.Now())}}
	m := openBrowser(t, newBrowserModel(t, &fakeEngine{}, host, "/ws/a"))

	m, cmd := stepCmd(t, m, keyEnter())

	if !m.watch.isActive || !m.watch.source.isForeign {
		t.Fatalf("watch active %v, foreign %v; want a foreign watch", m.watch.isActive, m.watch.source.isForeign)
	}
	if m.watch.source.journalPath != running.src.journalPath {
		t.Errorf("watch journal = %q; want the live row's %q", m.watch.source.journalPath, running.src.journalPath)
	}
	if cmd == nil {
		t.Fatal("entering the watch scheduled no journal read")
	}
}

// ⏎ on a finished row of a watched home opens it read-only: a watch with no journal that paints the
// whole record, shows the "finished" banner at once, and refuses ⏎ — nothing is loaded or restored.
func TestSessionsBrowserPaintsAWatchedFinishedRowReadOnly(t *testing.T) {
	t.Parallel()
	finished := newWatchFixture(t, "bobs finished run", recordHeadEntries(), 3)
	host := &fakeSessionHost{watched: []WatchedSession{
		watchedFinished(finished, "bobs finished run", "/ws/a", time.Now()),
	}}
	eng := watchEngine()
	m := openBrowser(t, newBrowserModel(t, eng, host, "/ws/a"))

	m, cmd := stepCmd(t, m, keyEnter())
	if !m.watch.isActive || cmd == nil {
		t.Fatal("⏎ on a finished watched row did not enter a watch")
	}
	m = step(t, m, cmd())

	if m.watch.source.journalPath != "" || !m.watch.source.isForeign {
		t.Errorf("watch source = %+v; want a foreign source with no journal", m.watch.source)
	}
	if got, want := entryTexts(m, entryUser), []string{"first ask", "saved after the journal was born"}; !reflect.DeepEqual(got, want) {
		t.Errorf("user entries = %q; want the whole record %q", got, want)
	}
	if want := fmt.Sprintf(watchEndedLegendFormat, "bobs finished run", watchFinishedBanner); m.legend() != want {
		t.Errorf("legend = %q; want %q", m.legend(), want)
	}
	m, cmd = stepCmd(t, m, keyEnter())
	if !m.watch.isActive || m.flash != watchRefusedFlash {
		t.Errorf("active %v, flash %q; want ⏎ refused with the watch kept", m.watch.isActive, m.flash)
	}
	if cmd != nil {
		if _, isLoad := untickedMsg(t, cmd).(sessionLoadedMsg); isLoad {
			t.Error("⏎ on a finished watched session loaded it")
		}
	}
	if len(eng.restoreCalls) != 0 {
		t.Errorf("RestoreSession calls = %d; want none", len(eng.restoreCalls))
	}
}

// ^d and ^r on a row of a watched home are refused with the read-only line, armed never, and reach
// no host verb.
func TestSessionsBrowserWatchedRowRefusesDeleteAndRename(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		chord rune
	}{
		{"delete", 'd'},
		{"rename", 'r'},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			finished := newWatchFixture(t, "bobs finished run", recordHeadEntries(), 3)
			host := &fakeSessionHost{watched: []WatchedSession{
				watchedFinished(finished, "bobs finished run", "/ws/a", time.Now()),
			}}
			m := openBrowser(t, newBrowserModel(t, &fakeEngine{}, host, "/ws/a"))

			m, cmd := stepCmd(t, m, keyCtrl(tc.chord))

			want := "session " + watchSessionID + " is in watched home " + watchedHomeLabel + " — read-only"
			if !hasEntry(m, entryNote, want) {
				t.Errorf("the refusal was not noted; want %q in %v", want, noteTexts(m))
			}
			if m.sessionBrowser.confirming || m.sessionBrowser.renaming {
				t.Error("the verb was armed on a watched row")
			}
			if cmd != nil {
				t.Error("the refused verb dispatched a Cmd")
			}
			if len(host.renames) != 0 || !m.sessionBrowser.open {
				t.Errorf("renames %v, browser open %v; want no host verb and the pane kept", host.renames, m.sessionBrowser.open)
			}
		})
	}
}

// The re-list a rename carries reads the own home only — the watched homes are asked on open, never
// on the record-write goroutine — and the watched rows the open listed stay on the pane.
func TestSessionsBrowserRelistKeepsWatchedRowsWithoutRereading(t *testing.T) {
	t.Parallel()
	finished := newWatchFixture(t, "bobs finished run", recordHeadEntries(), 3)
	host := &fakeSessionHost{watched: []WatchedSession{
		watchedFinished(finished, "bobs finished run", "/ws/a", time.Now().Add(-time.Hour)),
	}}
	storeMeta(host, "sess-mine", "my own run", "/ws/a", time.Now(), 0, nil)
	m := openBrowser(t, newBrowserModel(t, &fakeEngine{}, host, "/ws/a"))

	m = step(t, m, keyCtrl('r'))
	m = step(t, m, keyRune('!'))
	m, cmd := stepCmd(t, m, keyEnter())
	if cmd == nil {
		t.Fatal("the rename dispatched no record write")
	}
	m = runWrites(t, m, cmd)

	if host.watchedReads != 1 {
		t.Errorf("WatchedSessions reads = %d; want the open's one only", host.watchedReads)
	}
	if _, isWatched := m.sessionBrowser.watched[watchSessionID]; !isWatched || len(m.sessionBrowserView().metas) != 2 {
		t.Errorf("rows after the re-list = %v; want the own row and the watched one", m.sessionBrowserView().metas)
	}
}

// A watched home that will not read costs the pane its rows and shows one notice, not an error: the
// browser still opens over the own home.
func TestSessionsBrowserUnreadableWatchedHomeIsOneNotice(t *testing.T) {
	t.Parallel()
	notice := "could not read watched home " + watchedHomeLabel + ": permission denied"
	host := &fakeSessionHost{unreadable: []error{errors.New(notice)}}
	storeMeta(host, "sess-mine", "my own run", "/ws/a", time.Now(), 0, nil)

	m := openBrowser(t, newBrowserModel(t, &fakeEngine{}, host, "/ws/a"))

	if !m.sessionBrowser.open || len(m.sessionBrowserView().metas) != 1 {
		t.Fatalf("browser open = %v over %d rows; want it open over the own row", m.sessionBrowser.open, len(m.sessionBrowserView().metas))
	}
	count := 0
	for _, text := range noteTexts(m) {
		if text == notice {
			count++
		}
	}
	if count != 1 {
		t.Errorf("notice %q noted %d times; want once in %v", notice, count, noteTexts(m))
	}
}

// A --resume start resolved to a session of a watched home (Options.Watch with Home set) opens a
// foreign watch; with no journal it paints the record and shows it finished.
func TestSessionsStartupWatchOfAWatchedFinishedSession(t *testing.T) {
	t.Parallel()
	finished := newWatchFixture(t, "bobs finished run", recordHeadEntries(), 3)
	opts := testOpts
	opts.Watch = &LiveSession{
		ID:         finished.src.id,
		Title:      "bobs finished run",
		RecordPath: finished.src.recordPath,
		Home:       watchedHomeLabel,
	}

	m := newTestModelEng(t, watchEngine(), opts)
	if !m.watch.isActive || m.startupWatchRead == nil || !m.watch.source.isForeign {
		t.Fatal("newModel did not open a foreign watch of the watched session")
	}
	m = step(t, m, m.startupWatchRead())

	if want := fmt.Sprintf(watchEndedLegendFormat, "bobs finished run", watchFinishedBanner); m.watchLegend() != want {
		t.Errorf("legend = %q; want %q", m.watchLegend(), want)
	}
	if got := entryTexts(m, entryUser); !slices.Contains(got, "first ask") {
		t.Errorf("user entries = %q; want the record painted", got)
	}
}

// fileFacts is what a tree snapshot records of one file: nothing a reader may change.
type fileFacts struct {
	size    int64
	mode    os.FileMode
	modTime time.Time
}

// treeSnapshot records every name under root with its size, mode and modification time.
func treeSnapshot(t *testing.T, root string) map[string]fileFacts {
	t.Helper()
	tree := map[string]fileFacts{}
	err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// The file's own facts, not the directory listing's: on Windows a listing can still carry
		// the size a file had before its open writer last flushed.
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		tree[path] = fileFacts{size: info.Size(), mode: info.Mode(), modTime: info.ModTime()}
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", root, err)
	}
	return tree
}

// Watching a watched home's sessions — a finished one painted from its record, a live one followed
// through its journal until its owner finishes — leaves the home's tree exactly as it was: the same
// names, sizes, modes and modification times.
func TestSessionsWatchedHomeTreeIsUntouchedByWatching(t *testing.T) {
	t.Parallel()
	running, probe := probedFixture(t)
	running.finish()
	home := filepath.Dir(running.src.recordPath)
	before := treeSnapshot(t, home)
	live := watchedLive(running, "watched", "/ws/a", time.Now())
	live.Live.Probe = probe.probe
	host := &fakeSessionHost{watched: []WatchedSession{live}}
	m := openBrowser(t, newBrowserModel(t, watchEngine(), host, "/ws/a"))

	m, cmd := stepCmd(t, m, keyEnter())
	m = step(t, m, cmd())
	probe.free()
	m = probeWatch(t, m)
	if m.watch.ending != watchOwnerFinished {
		t.Fatalf("watch ending = %v; want the owner finished", m.watch.ending)
	}
	m = step(t, m, keyEsc())
	finished := watchSourceOf(LiveSession{ID: running.src.id, RecordPath: running.src.recordPath, Home: watchedHomeLabel}, "watched")
	m, cmd = m.enterWatch(finished)
	_ = step(t, m, cmd())

	if after := treeSnapshot(t, home); !reflect.DeepEqual(after, before) {
		t.Errorf("the watched home's tree changed:\nbefore %v\nafter  %v", before, after)
	}
}
