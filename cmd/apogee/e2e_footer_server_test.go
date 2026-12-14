package main

// A click on the footer's host segment opens what bare `/server` opens.
//
// The segment is a chrome control at the head of the footer's upstream row (the host row of
// internal/tui's footerControls, footercontrols.go): where bare `/server` would open its picker the
// click opens the `switch server` pane over the servers config.yaml names, and while a Turn holds
// the Agent it opens nothing and says why. The unit tests in internal/tui pin each gate against a
// seeded Model; these drive the composed binary, so the click is a real mouse press on a real frame
// and the rows the picker lists come from the real Upstream host (cmd/apogee/wire_server.go).

import (
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

const (
	// footerServerHost is the server the default e2e home names and binds (upstreamHome) — the text
	// the footer's host segment carries.
	footerServerHost = "probe-target"

	// footerServerPickerTitle is the title of the pane a click on the footer's host opens
	// (internal/tui/picker.go's pickerSpecs[pickerServer]).
	footerServerPickerTitle = "switch server"

	// footerServerCurrentCell marks the picker row of the server the session is on
	// (internal/tui/picker.go's currentRowCell). Only a picker row draws it — the footer and the
	// start-up card paint the bare host name — so it is what says the pane lists the server.
	footerServerCurrentCell = "· current"

	// footerServerBusyNote is the note a click on the footer's host leaves while a Turn holds the
	// Agent (internal/tui/picker.go's serverSwitchBusyNote).
	footerServerBusyNote = "switching server waits until apogee is idle"

	// footerServerBusyPrompt is the prompt whose answer the busy case's stub withholds, and
	// footerServerBusyGate the label it is withheld under.
	footerServerBusyPrompt = "Hold this answer while the footer's host is clicked."
	footerServerBusyGate   = "footer-server-held"
	footerServerBusyReply  = "The held answer, released."
)

// TestE2EFooterServerClickListsTheServers is the idle case: a click on the footer's host opens the
// `switch server` picker, whose row for the one configured server carries the `· current` mark, and
// esc closes it again.
func TestE2EFooterServerClickListsTheServers(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Model: footerModelID, Turns: footerModelIdleTurns})
	drv := tuitest.NewDriver(t, liveStateSize)
	sess := launchTUIConfigured(t, drv, stub, sidePanelOffConfig)
	waitIdle(drv)

	clickFooterHost(t, drv, footerServerHost)
	drv.WaitText(footerServerPickerTitle)
	drv.WaitFor(func() bool { return pickerListsCurrentServer(drv.Frame(), footerServerHost) },
		tuitest.Awaiting("the server picker to list "+footerServerHost+" as "+footerServerCurrentCell))

	drv.Press(tuitest.Esc)
	drv.WaitGone(footerServerPickerTitle)
	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EFooterServerClickMidTurnLeavesTheBusyNote is the busy case: while a Turn holds the Agent
// the click opens no picker and says the switch waits. The stub withholds the Turn's answer until
// the claim is made, so the click lands on a run that is busy for as long as the test needs it to be.
func TestE2EFooterServerClickMidTurnLeavesTheBusyNote(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Model: footerModelID, Turns: []stubllm.Turn{
		{When: &stubllm.Match{LastMessage: footerModelTitleRequest}, Repeat: true, Text: "Footer click"},
		{Await: footerServerBusyGate, Text: footerServerBusyReply},
	}})
	drv := tuitest.NewDriver(t, liveStateSize)
	sess := launchTUIConfigured(t, drv, stub, sidePanelOffConfig)
	waitIdle(drv)

	// The prompt goes out and its answer is held, so the box offers to queue rather than to send.
	// No WaitQuiet while it is held: a running Exchange spins, so the screen is never quiet.
	submit(drv, footerServerBusyPrompt)
	drv.WaitGone(promptPlaceholder)
	drv.WaitText(busyPlaceholder)

	clickFooterHost(t, drv, footerServerHost)
	drv.WaitText(footerServerBusyNote)
	if _, _, ok := drv.Frame().Find(footerServerPickerTitle); ok {
		t.Errorf("a click mid-Turn opened the server picker; want only the busy note:\n%s", drv.Frame())
	}

	stub.Release(footerServerBusyGate)
	drv.WaitText(footerServerBusyReply)
	waitIdle(drv)
	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// clickFooterHost waits for the footer's upstream row to carry host, then clicks its first cell.
// The column is read off the footer row by [footerModelCell]'s scan, never by
// [tuitest.Frame.Find]: the start-up card paints the same host further up.
func clickFooterHost(t *testing.T, drv *tuitest.Driver, host string) {
	t.Helper()

	var x, y int
	drv.WaitFor(func() bool {
		var ok bool
		x, y, ok = footerModelCell(drv.Frame(), host)
		return ok
	}, tuitest.Awaiting("the footer's upstream row to carry the host "+host))
	click(drv, x, y)
}

// pickerListsCurrentServer reports whether a row below the server picker's title names host and
// carries the `· current` mark — a row only the picker draws.
func pickerListsCurrentServer(f tuitest.Frame, host string) bool {
	_, top, ok := f.Find(footerServerPickerTitle)
	if !ok {
		return false
	}
	for y := top + 1; y < f.Height(); y++ {
		row := f.Row(y)
		if strings.Contains(row, footerServerCurrentCell) && strings.Contains(row, host) {
			return true
		}
	}
	return false
}
