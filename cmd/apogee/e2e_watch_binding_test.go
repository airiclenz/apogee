package main

// A watched session's binding, clock and queued input, driven through the terminal (ADR 0103): a
// watch opened on a session another instance holds paints the watched run's own facts and none of
// the watcher's own session. The Model-level tests in internal/tui pin each stamp on a journal the
// test writes and each parked field on a stepped Model; these journeys prove a real watch reads a
// whole Turn's throughput off the journal's own times, and leaves a held message of the watcher's
// own session where it stood.

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tuitest"
)

// watchThroughputTitle is the title the watched session's journal frame carries, which the watch's
// legend names in the prompt box.
const watchThroughputTitle = "a fast run"

// TestE2EWatchThroughputCountsTheJournalWindow writes a watched Turn whole before the watcher
// launches — a prompt, a depth-0 token four seconds before the newest line, and the depth-0 usage
// reading with 200 completion tokens at it, with no Turn end — so the watch folds the generation in
// one batch. The status line reads 50 tok/s: the 200 tokens over the journal's own four-second
// window, not over the instant the batch took to fold (which is below the readout's floor and shows
// no reading at all).
func TestE2EWatchThroughputCountsTheJournalWindow(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Model: "watch-model", Turns: []stubllm.Turn{
		{Repeat: true, Text: "Nothing to do."},
	}})
	home := e2eHome(t, stub)
	store := session.NewStore(filepath.Join(home, sessionsDirName))
	id := session.NewID(time.Now())
	newest := time.Now()
	stamp := newest
	journal := journalElsewhere(t, store, id, watchThroughputTitle, func() time.Time { return stamp })
	top := domain.EventBase{Turn: 1}
	stamp = newest.Add(-5 * time.Second)
	journal.Prompt("count the tokens", false)
	stamp = newest.Add(-4 * time.Second)
	// A delta's line is stamped when the next non-delta line flushes it, so the estimate is written
	// under the token's stamp before the clock moves on.
	journal.Emit(domain.TokenEvent{EventBase: top, Text: "counting"})
	journal.Emit(domain.ContextEstimateEvent{EventBase: top, Tokens: 5})
	stamp = newest
	journal.Emit(domain.UsageEvent{EventBase: top, PromptTokens: 10, CompletionTokens: 200, TotalTokens: 210})

	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, stub, home, "", "--resume", id)
	drv.WaitText("watching " + watchThroughputTitle)
	drv.WaitText("50 tok/s")

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// parkedQueueTitle is the title the watched session's journal frame carries, and parkedQueueRow the
// message the watcher's own session holds across the watch.
const (
	parkedQueueTitle = "a watched run"
	parkedQueueRow   = "held words"
)

// TestE2EWatchLeavesTheParkedQueueAlone holds a message in the watcher's own session — staged while
// a Turn hangs, then held by the esc×2 stop — and watches a session another instance runs in the
// same home from `/sessions`. While watching, the band shows no row of the parked session and
// backspace on the empty box pulls nothing into it; esc brings the band row back, and backspace
// then lifts the held message into the box as it does outside a watch.
func TestE2EWatchLeavesTheParkedQueueAlone(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Model: "parked-queue-model", Turns: []stubllm.Turn{
		{When: &stubllm.Match{LastMessage: "The user's first request"}, Repeat: true, Text: "Parked queue"},
		{When: &stubllm.Match{LastMessage: "^Think about this for a while"}, Hang: testtime.Budget(time.Minute)},
		{Repeat: true, Text: "Nothing to do."},
	}})
	home := e2eHome(t, stub)
	store := session.NewStore(filepath.Join(home, sessionsDirName))
	ws := e2eWorkspace(t) // the watched run's workspace too, so the browser lists it beside the own one
	runElsewhere(t, store, session.NewID(time.Now()), parkedQueueTitle, ws, "")
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, stub, home, ws)
	waitIdle(drv)

	submit(drv, "Think about this for a while")
	drv.WaitText(busyPlaceholder)
	submit(drv, parkedQueueRow)
	drv.WaitFor(func() bool { return !strings.Contains(promptBoxText(drv), parkedQueueRow) },
		tuitest.Awaiting("the staged row to leave the box for the band"))
	drv.WaitText(parkedQueueRow)
	stopRun(t, drv)
	drv.WaitText(parkedQueueRow) // the stop holds the staged row for the next ⏎

	watchLiveRow(t, drv)
	drv.WaitText("watching " + parkedQueueTitle)

	if _, _, found := drv.Frame().Find(parkedQueueRow); found {
		t.Errorf("the parked session's held row is painted while watching:\n%s", drv.Frame())
	}
	// Backspace on the empty box, then a marker key whose landing proves the backspace was folded.
	drv.Press(tuitest.Backspace)
	drv.Type("x")
	awaitPrompt(drv, "x")
	if box := promptBoxText(drv); strings.Contains(box, parkedQueueRow) {
		t.Errorf("backspace in the watch pulled the parked row into the box: %q", box)
	}
	drv.Press(tuitest.Backspace)
	drv.WaitText("watching " + parkedQueueTitle) // the emptied box wears the watch's legend again

	drv.Press(tuitest.Esc)
	drv.WaitText(parkedQueueRow)
	drv.WaitGone("watching " + parkedQueueTitle)
	drv.Press(tuitest.Backspace)
	awaitPrompt(drv, parkedQueueRow)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// watchLiveRow opens `/sessions` and presses ⏎ on the first row wearing the live cell, the row of
// a session another instance runs. The walk takes at most as many steps as the frame has rows, so
// a picker whose highlight never lands on a live row fails the test naming the rows it passed
// instead of stepping round a wrapping list until the package timeout.
func watchLiveRow(t *testing.T, drv *tuitest.Driver) {
	t.Helper()
	const liveCell = "● live"
	submit(drv, "/sessions")
	drv.WaitText(liveCell)
	var seen []string
	for range len(drv.Frame().Rows()) {
		_, text := paneCursorRow(drv)
		if strings.Contains(text, liveCell) {
			drv.Press(tuitest.Enter)
			return
		}
		seen = append(seen, text)
		pickerDown(drv)
	}
	t.Fatalf("no /sessions row wearing %q took the highlight; the highlight passed:\n%s\n%s",
		liveCell, strings.Join(seen, "\n"), drv.Frame())
}

// promptBoxText is the prompt box's rows as one text, "" while no box is painted.
func promptBoxText(drv *tuitest.Driver) string {
	rows, _ := drv.Frame().PromptBox()
	return strings.Join(rows, "\n")
}
