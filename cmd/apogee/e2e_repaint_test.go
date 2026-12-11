package main

// The cold repaint of a long session, end to end: a resize moves the frame key's width, so no
// splice or re-lay serves the repaint that answers it. Where the tail paint is in use that repaint
// lays only the tail window and drains the rest into the paint cache a chunk of blocks per message
// (internal/tui, paintdrain.go), and once the drain has ended the frame — the scroll bar's thumb
// included, which a partial paint only estimates — is the one a full paint draws. The unit tests
// hold the drained paint to a cache-less render byte for byte; this one holds what a real terminal
// shows through the whole program.
//
// cmd/apogee cannot reach the unexported cache-less renderer, so the oracle is the program's own
// frame before the resize: the session was built turn by turn, and the same state at the same width
// draws the same frame.

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tuitest"
)

const (
	// repaintTurns is how many prompts the long session is built from: enough that the window's
	// tail plus the paint's margin is a fraction of the transcript, so a tail paint is partial.
	repaintTurns = 8
	// repaintPoints is how many list rows each reply holds.
	repaintPoints = 12
	// repaintAwayWidth is the width the terminal is squeezed to and back from, forcing the repaint.
	repaintAwayWidth = 70
)

// repaintPrompt is turn i's prompt, and repaintEnd the last line of its reply.
func repaintPrompt(i int) string { return fmt.Sprintf("Turn %d: list the resize points.", i) }
func repaintEnd(i int) string    { return fmt.Sprintf("End of answer %d.", i) }

// repaintReply is turn i's reply: a list of repaintPoints rows and its closing line.
func repaintReply(i int) string {
	var b strings.Builder
	for p := 1; p <= repaintPoints; p++ {
		fmt.Fprintf(&b, "- point %d.%d about the repaint after a resize\n", i, p)
	}
	b.WriteString("\n" + repaintEnd(i))
	return b.String()
}

// TestE2EResizeALongSessionMatchesAColdRender squeezes the terminal of a long, idle session and
// widens it back, and holds the frame the repaint settles on to the frame the session showed before.
func TestE2EResizeALongSessionMatchesAColdRender(t *testing.T) {
	t.Parallel()

	turns := []stubllm.Turn{{When: &stubllm.Match{LastMessage: "The user's first request"}, Repeat: true, Text: "Resize notes"}}
	for i := 1; i <= repaintTurns; i++ {
		turns = append(turns, stubllm.Turn{
			When: &stubllm.Match{LastMessage: "^" + regexp.QuoteMeta(repaintPrompt(i))},
			Text: repaintReply(i),
		})
	}
	stub := stubllm.New(t, stubllm.Script{Model: "repaint-model", Turns: turns})
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUI(t, drv, stub)
	for i := 1; i <= repaintTurns; i++ {
		submit(drv, repaintPrompt(i))
		drv.WaitText(repaintEnd(i))
		waitIdle(drv)
	}
	last := repaintEnd(repaintTurns)
	before := rowsThrough(t, drv, last, e2eSize.W, "the frame before the resize")

	drv.Resize(repaintAwayWidth, e2eSize.H)
	rowsThrough(t, drv, last, repaintAwayWidth, "the narrow frame")
	drv.Resize(e2eSize.W, e2eSize.H)

	expired := testtime.Expiry(tuitest.DefaultTimeout)
	for {
		after := rowsThrough(t, drv, last, e2eSize.W, "the frame after the resize back")
		if slices.Equal(after, before) {
			break
		}
		if expired() {
			t.Fatalf("the repaint after the resize back never settled on the frame before it:\n--- before ---\n%s\n--- after ---\n%s",
				strings.Join(before, "\n"), strings.Join(after, "\n"))
		}
		time.Sleep(testtime.Fixed(20 * time.Millisecond))
	}

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// rowsThrough waits for a frame the program painted at width columns that shows marker, and returns
// its rows from the top down to the one marker stands on once two reads in a row agree on them. A
// frame counts only once every one of those rows reaches the last column, for the reason
// [steadyTranscriptRows] gives: a paint drawn for the old width stands as still as a fresh one.
func rowsThrough(t *testing.T, drv *tuitest.Driver, marker string, width int, what string) []string {
	t.Helper()
	expired := testtime.Expiry(tuitest.DefaultTimeout)
	var last []string
	for {
		f := drv.Frame()
		if _, y, ok := f.Find(marker); ok && f.Width() == width && paintedAtWidth(f, y) {
			rows := f.Rows()[:y+1]
			if last != nil && slices.Equal(rows, last) {
				return rows
			}
			last = rows
		} else {
			last = nil
		}
		if expired() {
			t.Fatalf("%s never settled at %d columns with %q on screen:\n%s", what, width, marker, f)
		}
		time.Sleep(testtime.Fixed(20 * time.Millisecond))
	}
}
