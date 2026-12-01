package main

// A watched session's binding and clock, driven through the terminal (ADR 0103): a watch opened by
// `--resume <id>` on a session another instance holds paints the watched run's own facts. The
// Model-level tests in internal/tui pin each stamp on a journal the test writes; this journey proves
// a real watch reads a whole Turn's throughput off the journal's own times.

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/stubllm"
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
