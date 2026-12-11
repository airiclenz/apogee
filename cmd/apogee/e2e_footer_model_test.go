package main

// A click on the footer's model segment opens what bare `/model` opens.
//
// The segment is a chrome control beside the git segment (the model row of internal/tui's
// footerControls, footercontrols.go): on a host with a launcher wired the click lists its Launch profiles, on
// any other it lists the models the server advertises, and while a Turn holds the Agent it opens
// nothing and says why. The unit tests in internal/tui pin each gate against a seeded Model; these
// drive the composed binary, so the click is a real mouse press on a real frame and the rows the
// picker lists come from the real launcher seam and the real heartbeat.
//
// The mode marker, the footer's first control, rides here too: a click on it opens the four-rung
// mode picker (the mode row of footerControls, an opener rather than a verb).

import (
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

const (
	// footerModelID is the model the launcher and busy cases' stub serves and the session is bound
	// to — the text the footer's model segment carries.
	footerModelID = "footer-model"

	// footerModelFirst and footerModelSecond are the two models the advertised case's stub lists.
	// With no model hint configured the first beat binds the first of them (heartbeat.Beat's
	// ActiveModel rule), so the second is painted by nothing but the picker.
	footerModelFirst  = "footer-model-first"
	footerModelSecond = "footer-model-second"

	// footerModelBusyNote is the note a click on the footer's model leaves while a Turn holds the
	// Agent (internal/tui/picker.go's modelSwitchBusyNote).
	footerModelBusyNote = "switching model waits until apogee is idle"

	// footerModelBusyPrompt is the prompt whose answer the busy case's stub withholds, and
	// footerModelBusyGate the label it is withheld under.
	footerModelBusyPrompt = "Hold this answer while the footer is clicked."
	footerModelBusyGate   = "footer-model-held"
	footerModelBusyReply  = "The held answer, released."

	// footerModelTitleRequest is how apogee's title request opens; the busy case's stub answers it
	// off a matched turn of its own so it never takes the held answer (as quitsave.yaml does).
	footerModelTitleRequest = "The user's first request"

	// footerModePickerTitle is the title of the pane a click on the footer's mode marker opens
	// (internal/tui/picker.go's modePickerTitle).
	footerModePickerTitle = "autonomy mode — how much apogee does without asking"
)

// footerModelIdleTurns is the script of a stub no prompt is ever sent to: a stub needs a turn, and
// these cases click the footer of an idle session, so the one it has answers whatever is asked.
var footerModelIdleTurns = []stubllm.Turn{{Repeat: true, Text: "Nothing was asked."}}

// TestE2EFooterModelClickListsTheLaunchProfiles is the launcher case: with the integration on, a
// click on the footer's model opens the picker over the launcher's Launch profiles, exactly as a
// typed bare `/model` does (TestE2ELiveStateLauncherMoveKeepsTheSessionWorking). Serial: the
// launcher seam is a package variable.
func TestE2EFooterModelClickListsTheLaunchProfiles(t *testing.T) {
	stub := stubllm.New(t, stubllm.Script{Model: footerModelID, Turns: footerModelIdleTurns})
	installFakeLauncher(t, stub, stub)

	drv := tuitest.NewDriver(t, liveStateSize)
	sess := launchTUIOn(t, drv, stub, launcherHome(t, stub), "")
	waitIdle(drv)

	clickFooterModel(t, drv, footerModelID)
	drv.WaitText(modelPaneMarker)
	drv.WaitQuiet(settled)
	for _, name := range []string{"alpha", "beta"} {
		if _, _, ok := drv.Frame().Find(name); !ok {
			t.Errorf("the picker the click opened does not list the Launch profile %q:\n%s", name, drv.Frame())
		}
	}

	drv.Press(tuitest.Esc)
	drv.WaitGone(modelPaneMarker)
	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EFooterModelClickListsTheAdvertisedModels is the case with no launcher: the click opens the
// picker over the models the server advertises. The home names no model, so the footer says
// "connecting…" until the first beat binds one — and that beat is the one that hands the picker its
// rows, so the bound model on the footer is what says the list has arrived.
func TestE2EFooterModelClickListsTheAdvertisedModels(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Model: footerModelFirst, Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: footerModelFirst}, {ID: footerModelSecond}},
	}, Turns: footerModelIdleTurns})
	home := upstreamHome(t, stub.URL)
	appendHomeConfig(t, home, sidePanelOffConfig)

	drv := tuitest.NewDriver(t, liveStateSize)
	sess := launchTUIOn(t, drv, stub, home, "")
	waitIdle(drv)

	clickFooterModel(t, drv, footerModelFirst)
	drv.WaitText(modelPaneMarker)
	drv.WaitQuiet(settled)
	if _, _, ok := drv.Frame().Find(footerModelSecond); !ok {
		t.Errorf("the picker the click opened does not list the advertised model %q:\n%s",
			footerModelSecond, drv.Frame())
	}

	drv.Press(tuitest.Esc)
	drv.WaitGone(modelPaneMarker)
	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EFooterModelClickMidTurnLeavesTheBusyNote is the busy case: while a Turn holds the Agent
// the click opens no picker and says the switch waits — a click queues nothing the way a typed
// `/model` does. The stub withholds the Turn's answer until the claim is made, so the click lands on
// a run that is busy for as long as the test needs it to be.
func TestE2EFooterModelClickMidTurnLeavesTheBusyNote(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Model: footerModelID, Turns: []stubllm.Turn{
		{When: &stubllm.Match{LastMessage: footerModelTitleRequest}, Repeat: true, Text: "Footer click"},
		{Await: footerModelBusyGate, Text: footerModelBusyReply},
	}})
	drv := tuitest.NewDriver(t, liveStateSize)
	sess := launchTUIConfigured(t, drv, stub, sidePanelOffConfig)
	waitIdle(drv)

	// The prompt goes out and its answer is held, so the box offers to queue rather than to send.
	// No WaitQuiet while it is held: a running Exchange spins, so the screen is never quiet.
	submit(drv, footerModelBusyPrompt)
	drv.WaitGone(promptPlaceholder)
	drv.WaitText(busyPlaceholder)

	clickFooterModel(t, drv, footerModelID)
	drv.WaitText(footerModelBusyNote)
	if _, _, ok := drv.Frame().Find(modelPaneMarker); ok {
		t.Errorf("a click mid-Turn opened the model picker; want only the busy note:\n%s", drv.Frame())
	}

	stub.Release(footerModelBusyGate)
	drv.WaitText(footerModelBusyReply)
	waitIdle(drv)
	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EFooterModeClickOpensTheModePicker is the mode marker's case: at idle a click on the marker
// opens the mode picker over the four rungs `⇧⇥` walks, and esc closes it on the rung the session
// was on. The marker's column is read off the footer row as the model's is, so the click is a real
// press on the cells the painter drew.
func TestE2EFooterModeClickOpensTheModePicker(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Model: footerModelID, Turns: footerModelIdleTurns})
	drv := tuitest.NewDriver(t, liveStateSize)
	sess := launchTUIConfigured(t, drv, stub, sidePanelOffConfig)
	waitIdle(drv)

	var x, y int
	drv.WaitFor(func() bool {
		var ok bool
		x, y, ok = footerModelCell(drv.Frame(), askBeforeMarker)
		return ok
	}, tuitest.Awaiting("the footer's upstream row to carry the mode marker "+askBeforeMarker))
	click(drv, x, y)

	drv.WaitText(footerModePickerTitle)
	drv.WaitQuiet(settled)
	for _, rung := range []string{planMarker, autoMarker} {
		if _, _, ok := drv.Frame().Find(rung); !ok {
			t.Errorf("the picker the click opened does not list the rung %q:\n%s", rung, drv.Frame())
		}
	}

	drv.Press(tuitest.Esc)
	drv.WaitGone(footerModePickerTitle)
	if _, _, ok := footerModelCell(drv.Frame(), askBeforeMarker); !ok {
		t.Errorf("closing the picker moved the mode; want the footer still on %q:\n%s",
			askBeforeMarker, drv.Frame())
	}
	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// clickFooterModel waits for the footer's upstream row to carry model, then clicks its first cell.
// The column is read off the footer row itself, never by [tuitest.Frame.Find]: the start-up box
// paints the same model further up, and Find answers about the first row holding it.
func clickFooterModel(t *testing.T, drv *tuitest.Driver, model string) {
	t.Helper()

	var x, y int
	drv.WaitFor(func() bool {
		var ok bool
		x, y, ok = footerModelCell(drv.Frame(), model)
		return ok
	}, tuitest.Awaiting("the footer's upstream row to carry the model "+model))
	click(drv, x, y)
}

// footerModelCell is the column and row of model's first cell on the footer's upstream row, found
// by scanning that row cell by cell; ok is false when the row does not carry it.
func footerModelCell(f tuitest.Frame, model string) (x, y int, ok bool) {
	y = footerRowIndex(f, footerUpstream)
	if y < 0 {
		return 0, 0, false
	}
	var row strings.Builder
	var cols []int // the column of each byte written to row
	for cx := range f.Width() {
		c := f.Cell(cx, y)
		text := c.Rune
		if text == "" && c.Width > 0 {
			text = " "
		}
		for range len(text) {
			cols = append(cols, cx)
		}
		row.WriteString(text)
	}
	i := strings.Index(row.String(), model)
	if i < 0 {
		return 0, 0, false
	}
	return cols[i], y, true
}
