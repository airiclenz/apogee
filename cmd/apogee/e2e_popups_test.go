package main

// The pop-up frame goldens: one recorded frame per boxed overlay, so the layout of every pop-up
// can be read, edited by hand and then held. They are rendering surfaces — the whole point of a
// pop-up is how it looks — which is what a golden is for (ADR 0062, ratified call 13); everything
// the panes DO is asserted elsewhere.
//
// Two runs, one per family. The list pop-ups — the `/` dropdown, the picker and the `/sessions`
// browser — need no upstream turn but the title and the fallback. The decision surfaces — the approval pane and
// the ask pane in its four states — are raised by testdata/stubllm/popups.yaml.
//
// The frames on disk are HELD: they began as hand-edited designs of the target layout, that layout
// has landed, and they are now records like every other golden — re-recorded, when a deliberate
// layout change makes them stale, with `go test ./cmd/apogee -run TestE2EPopupFrames -update`.

import (
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

// The prompts popups.yaml answers.
const (
	popupApprovalPrompt = "Run ls in /tmp and nothing else."
	popupSinglePrompt   = "Ask me how to continue."
	popupMultiPrompt    = "Ask me which findings to fix."
	popupFreePrompt     = "Ask me an open question."

	// The hint each ask state paints, which is what tells the pane's states apart on a frame.
	askChoiceHint = "type for a custom answer"
	askFreeHint   = "type your answer below"
	askReply      = "Noted, thank you."

	// The filled checkbox a ticked multi-select row paints — what the pointer's first click leaves
	// on the frame.
	askTicked = "[✔]"

	// The marker a menu-style pop-up paints on its highlighted row (popupSpec.menuRows) — what says
	// where the ❯ sits on the approval pane's four decisions.
	popupMenuMarker = "❯"

	// The headings the three list pop-ups paint — the one text on each that does not scroll.
	dropdownTitle = "commands and skills"

	// The dropdown row the pointer is aimed at and the token its accept splices into the box.
	// /confine takes arguments and does not run bare (command.go), so accepting it COMPLETES and
	// waits — the one menu row whose activation is readable on the frame and runs nothing.
	dropdownConfineRow   = "report or change auto mode's blast radius"
	dropdownConfineToken = "/confine "

	// The box's own content once a second "/" reopens the menu over the accepted verb. The token
	// alone would also match the menu's /confine ROW, and the click that has to be aimed at the box
	// is the whole point of the case, so the draft is spelled out.
	dropdownBoxDraft = "/confine /"
	pickerTitle      = "schedule — how often"
	browserHint      = "type to filter · ↑/↓ select · ⏎ resume"

	// The /schedule round the picker click drives, and the rows and the confirmation line it is
	// steered by: the cycle gloss and the mode gloss are each unique on the frame, so the pointer is
	// aimed at the row the pane actually painted rather than at a word the chrome also spells.
	schedulePrompt    = "/schedule tidy the logs"
	scheduleModeTitle = "schedule — autonomy mode"
	scheduleCycleRow  = "every 15 minutes"
	schedulePlanRow   = "read-only — it reads and reports"
	scheduleCreated   = "schedule tidy the logs — every 15m"

	// The one exchange the /sessions browser is given a record to list, and the line the resumed
	// record repaints — the proof the clicked row actually loaded.
	browserPrompt = "Hello there."
	browserRow    = "Popup frames"
)

// popupRedactions is goldenRedactions plus the one age the default set does not cover: a record
// saved seconds ago reads `just now` rather than `N secs ago`, and a slow relaunch would age it.
// The row is re-padded at its END rather than behind the token (RedactPadded's way), because the
// token sits mid-row with more cells after it: padding behind it would shift those cells, while
// the surface itself pads the row out to the border.
func popupRedactions(sess *e2eSession) []tuitest.Redaction {
	age := tuitest.Redaction{
		Pattern: regexp.MustCompile(`(?m)just now(.*)│$`),
		With:    "<age>${1}   │",
	}
	return append([]tuitest.Redaction{age}, goldenRedactions(sess)...)
}

// click presses and releases the left button over one cell — the two reports a terminal in SGR mouse
// mode sends for one click, which is what a pointer test aims with.
func click(drv *tuitest.Driver, x, y int) {
	drv.Press(tuitest.Click(x, y))
	drv.Press(tuitest.Release(x, y))
}

// TestE2EPopupFramesLists records the three list pop-ups: the `/` dropdown, the picker and the
// `/sessions` browser.
func TestE2EPopupFramesLists(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "popups"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUI(t, drv, stub)
	waitIdle(drv)
	awaitWindowNote(t, drv)

	// The `/` dropdown.
	drv.Type("/")
	drv.WaitText(dropdownTitle)
	drv.WaitQuiet(settled)
	tuitest.Golden(t, "popup-dropdown", drv.Frame(), goldenRedactions(sess)...)
	drv.Press(tuitest.Backspace)
	drv.WaitGone(dropdownTitle)

	// The picker, through the one verb that opens it under a one-server, no-dial config: the
	// prompt-only /schedule form, whose first popup asks how often. /model notes that the server
	// serves no other model, /server that there is no other server, and /effort that the stub
	// reports no dial.
	typeSubmit(drv, "/schedule tidy the logs")
	drv.WaitText(pickerTitle)
	drv.WaitQuiet(settled)
	tuitest.Golden(t, "popup-picker", drv.Frame(), goldenRedactions(sess)...)
	drv.Press(tuitest.Esc)
	drv.WaitGone(pickerTitle)

	// The `/sessions` browser lists saved records, so one exchange is run and saved first and the
	// browser is opened on a relaunch over the same home — the way a human reaches it.
	typeSubmit(drv, "Hello there.")
	drv.WaitText("Nothing else to add.")
	if err := sess.Quit(); err != nil {
		t.Fatalf("the first run returned %v; want a clean quit", err)
	}
	next := sess.Relaunch()
	waitIdle(next)
	awaitWindowNote(t, next)
	typeSubmit(next, "/sessions")
	next.WaitText(browserHint)
	next.WaitQuiet(settled)
	tuitest.Golden(t, "popup-sessions", next.Frame(), popupRedactions(sess)...)
	next.Press(tuitest.Esc)
	next.WaitGone(browserHint)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// The picker filter walk's words: what it types, the cycles the letters keep and the one they drop,
// and the zero-match row the /schedule cycle picker paints in its noun (picker.go's pickerCycle,
// listsurface.go's listZeroMatchNote).
const (
	pickerFilter      = "hour"
	pickerKeptRow     = "every hour"
	pickerKeptLastRow = "every 4 hours"
	pickerDroppedRow  = "every minute"
	pickerNoMatchTail = "zz"
	pickerNoMatchRow  = `no cycle matches "` + pickerFilter + pickerNoMatchTail + `"`
	pickerChooseHint  = "↑/↓ select · ⏎ choose"
)

// TestE2EPickerTypeToFilter drives a picker's filter through the real binary, on the /schedule cycle
// picker the frames test records: the letters typed ride the title row and narrow the rows, ↑/↓ walk
// the matches alone and wrap over them, a filter that matches nothing says so in one row and offers
// only the way back, and trimming to empty brings every row and the unfiltered legend back.
func TestE2EPickerTypeToFilter(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "popups"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUI(t, drv, stub)
	waitIdle(drv)

	typeSubmit(drv, schedulePrompt)
	drv.WaitText(pickerTitle)
	drv.WaitQuiet(settled)

	// Typed key by key: the claim is that the letters reach the filter.
	drv.Type(pickerFilter)
	drv.WaitText(pickerTitle + filterTitleJoin + pickerFilter + filterCaret)
	drv.WaitQuiet(settled)
	frame := drv.Frame()
	for _, want := range []string{pickerKeptRow, pickerKeptLastRow} {
		if _, _, ok := frame.Find(want); !ok {
			t.Errorf("the filter %q does not keep the %q row:\n%s", pickerFilter, want, frame)
		}
	}
	if _, _, ok := frame.Find(pickerDroppedRow); ok {
		t.Errorf("the filter %q still paints the %q row:\n%s", pickerFilter, pickerDroppedRow, frame)
	}
	assertFilterLegend(t, frame, pickerChooseHint)

	// ↑/↓ walk the matches alone: one ↓ is the last match, and the next wraps to the first.
	start := paneCursor(drv)
	if !strings.Contains(start, pickerKeptRow) {
		t.Fatalf("the highlight sits on %q; want the first match %q", start, pickerKeptRow)
	}
	pressAndRepaint(drv, tuitest.Down)
	if got := paneCursor(drv); !strings.Contains(got, pickerKeptLastRow) {
		t.Errorf("↓ from the first match highlights %q; want %q", got, pickerKeptLastRow)
	}
	pressAndRepaint(drv, tuitest.Down)
	if got := paneCursor(drv); got != start {
		t.Errorf("↓ from the last match highlights %q; want it to wrap to %q", got, start)
	}

	// A filter that matches nothing: one row says so, and the legend keeps only the trim and esc.
	drv.Type(pickerNoMatchTail)
	drv.WaitText(pickerNoMatchRow)
	drv.WaitQuiet(settled)
	empty := drv.Frame()
	if _, _, ok := empty.Find(trimEntry + " · esc close"); !ok {
		t.Errorf("the zero-match legend does not offer %q:\n%s", trimEntry+" · esc close", empty)
	}
	if _, _, ok := empty.Find(pickerChooseHint); ok {
		t.Errorf("the zero-match legend offers a verb with no row to act on:\n%s", empty)
	}

	// Trim to empty: the rows and the unfiltered legend come back.
	trimFilterToEmpty(drv, pickerTitle, pickerFilter+pickerNoMatchTail)
	drv.WaitText(filterEntry + " · " + pickerChooseHint)
	drv.WaitQuiet(settled)
	if _, _, ok := drv.Frame().Find(pickerDroppedRow); !ok {
		t.Errorf("the emptied filter does not paint the %q row again:\n%s", pickerDroppedRow, drv.Frame())
	}
	closePane(drv, pickerTitle)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EPopupClickAsk drives the ask pane with the POINTER, through the bytes a terminal in SGR
// mouse mode sends (tuitest.Click / tuitest.Release): a click on an offered answer ticks it, and a
// second click on that same row sends it. It is the one e2e click on this pane family — the
// semantics are asserted at the reducer (internal/tui/mouse_test.go); what only a real program can
// show is the report reaching the model at the cell the frame drew.
//
// The multi-select question is the one driven because its first click leaves a mark on the screen:
// the box on the clicked row fills, so the highlight-then-send rule is readable in the frame rather
// than only in the answer.
func TestE2EPopupClickAsk(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "popups"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUI(t, drv, stub)
	waitIdle(drv)

	typeSubmit(drv, popupMultiPrompt)
	drv.WaitText(askChoiceHint)
	awaitArmed(drv)
	drv.WaitQuiet(settled)

	const secondFinding = "Add the missing layout() call"
	x, y, ok := drv.Frame().Find(secondFinding)
	if !ok {
		t.Fatalf("the pane does not paint %q:\n%s", secondFinding, drv.Frame())
	}

	// The first click: the row is highlighted and its box ticked, and the question stays up.
	drv.Press(tuitest.Click(x, y))
	drv.Press(tuitest.Release(x, y))
	drv.WaitFor(func() bool { return strings.Contains(drv.Frame().Row(y), askTicked) },
		tuitest.Awaiting("the clicked row's box to fill"))
	drv.WaitQuiet(settled)
	if !strings.Contains(drv.Frame().String(), askChoiceHint) {
		t.Fatalf("the first click answered the question:\n%s", drv.Frame())
	}

	// The second click on the same row is the ⏎: the ticked answer reaches the blocked tool and the
	// model's wrap-up comes back.
	drv.Press(tuitest.Click(x, y))
	drv.Press(tuitest.Release(x, y))
	drv.WaitText(askReply)
	drv.WaitGone(askChoiceHint)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EPopupClickApproval drives the APPROVAL pane with the pointer, through the same SGR bytes: a
// click on a decision row moves the highlight onto it, and a second click on that row rules. It is
// the security surface of the five, so what this e2e adds to the reducer tests
// (internal/tui/mouse_test.go) is the one claim only a real program can make — that a single click on
// the row the pane itself highlighted, on a pane that has been up long enough for its latch to have
// landed, still grants nothing.
func TestE2EPopupClickApproval(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "popups"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUI(t, drv, stub)
	waitIdle(drv)

	submit(drv, popupApprovalPrompt)
	pane := awaitApprovalPane(drv) // settles past the arming latch, so the clicks below are live

	allowX, allowY, ok := pane.Find("Allow")
	if !ok {
		t.Fatalf("the pane paints no Allow row:\n%s", pane)
	}
	denyX, denyY, ok := pane.Find("Deny")
	if !ok {
		t.Fatalf("the pane paints no Deny row:\n%s", pane)
	}

	// One click on the row the PANE highlighted: the arm is the pointer's own, so this rules nothing.
	click(drv, allowX, allowY)
	drv.WaitQuiet(settled)
	if !strings.Contains(drv.Frame().String(), approvalMarker) {
		t.Fatalf("a single click on the highlighted Allow answered the call:\n%s", drv.Frame())
	}

	// A click on Deny moves the ❯ onto it, off the Allow row the pane opened on.
	click(drv, denyX, denyY)
	drv.WaitFor(func() bool { return strings.Contains(drv.Frame().Row(denyY), popupMenuMarker) },
		tuitest.Awaiting("the ❯ to move onto the clicked Deny row"))
	drv.WaitQuiet(settled)
	if strings.Contains(drv.Frame().Row(allowY), popupMenuMarker) {
		t.Fatalf("the ❯ is still on Allow after a click on Deny:\n%s", drv.Frame())
	}

	// The second click on that row is the ⏎: the denial reaches the model with the tool result.
	click(drv, denyX, denyY)
	drv.WaitGone(approvalMarker)
	drv.WaitFor(func() bool { return stubSawMessage(stub, "tool call denied by approver") },
		tuitest.Awaiting("the clicked denial to reach the model"))

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EPopupClickLists drives the two MODAL list pop-ups with the pointer, through the same SGR
// bytes: the picker across BOTH of /schedule's questions, and the /sessions browser onto a saved
// record. Two clicks per row throughout — the first seats the highlight, the second is the ⏎ — and
// what only a real program can show is at each end of that: a Schedule that exists because a pointer
// created it, and a session whose stored scrollback is back on the screen because a pointer resumed
// it. The semantics are asserted at the reducer (internal/tui/mouse_test.go).
//
// /schedule is the verb because its picker asks TWO questions in the one overlay (schedule.go): the
// cycle's accept only swaps the pane for the mode question, so the round needs four clicks before
// anything is created — which is exactly the case a handler that dropped its Cmd, or re-derived the
// pane's geometry after the swap, would get wrong.
func TestE2EPopupClickLists(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "popups"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUI(t, drv, stub)
	waitIdle(drv)

	// The cycle question. The pane opens on the first row, so the click on 15m has a visible answer:
	// the ❯ moves onto it.
	submit(drv, schedulePrompt)
	drv.WaitText(pickerTitle)
	drv.WaitQuiet(settled)
	cycleX, cycleY, ok := drv.Frame().Find(scheduleCycleRow)
	if !ok {
		t.Fatalf("the cycle picker paints no %q row:\n%s", scheduleCycleRow, drv.Frame())
	}

	click(drv, cycleX, cycleY)
	drv.WaitFor(func() bool { return strings.Contains(drv.Frame().Row(cycleY), popupMenuMarker) },
		tuitest.Awaiting("the ❯ to move onto the clicked cycle row"))
	drv.WaitQuiet(settled)
	if !strings.Contains(drv.Frame().String(), pickerTitle) {
		t.Fatalf("a single click answered the cycle question:\n%s", drv.Frame())
	}

	// The second click on that row takes it, and the overlay moves on to the mode question.
	click(drv, cycleX, cycleY)
	drv.WaitText(scheduleModeTitle)
	drv.WaitQuiet(settled)
	planX, planY, ok := drv.Frame().Find(schedulePlanRow)
	if !ok {
		t.Fatalf("the mode picker paints no plan row:\n%s", drv.Frame())
	}

	// The mode question opens on plan, so the first click here only ARMS it — the pane stays up,
	// which is call J's whole promise: the pointer activates a row only once it highlighted it.
	click(drv, planX, planY)
	drv.WaitQuiet(settled)
	if !strings.Contains(drv.Frame().String(), scheduleModeTitle) {
		t.Fatalf("a single click on the already-highlighted mode row created the Schedule:\n%s", drv.Frame())
	}

	click(drv, planX, planY)
	drv.WaitGone(scheduleModeTitle)
	drv.WaitText(scheduleCreated)

	// The /sessions browser lists saved records, so one exchange is run and saved first and the
	// browser is opened on a relaunch over the same home — the way a human reaches it.
	submit(drv, browserPrompt)
	drv.WaitText("Nothing else to add.")
	if err := sess.Quit(); err != nil {
		t.Fatalf("the first run returned %v; want a clean quit", err)
	}

	next := sess.Relaunch()
	waitIdle(next)
	submit(next, "/sessions")
	next.WaitText(browserHint)
	next.WaitQuiet(settled)
	rowX, rowY, ok := next.Frame().Find(browserRow)
	if !ok {
		t.Fatalf("the browser lists no %q row:\n%s", browserRow, next.Frame())
	}

	click(next, rowX, rowY)
	next.WaitQuiet(settled)
	if !strings.Contains(next.Frame().String(), browserHint) {
		t.Fatalf("a single click resumed the session:\n%s", next.Frame())
	}

	// The second click on that row is the ⏎: the record loads and its stored scrollback is repainted.
	click(next, rowX, rowY)
	next.WaitGone(browserHint)
	next.WaitText(browserPrompt)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// assertApprovalRowsWithoutProjectRule asserts the approval pane on a frame where the command
// offers no project rule: the Allow, session, Deny and Cancel rows are painted, each with its key,
// and the "Always in this project…" row is not.
func assertApprovalRowsWithoutProjectRule(t *testing.T, pane tuitest.Frame) {
	t.Helper()
	rows := []struct{ label, key string }{
		{"Allow", "[a]"},
		{"Always allow this session", "[s]"},
		{"Deny", "[d]"},
		{"Cancel", "[esc]"},
	}
	for _, row := range rows {
		if !paneHasRow(pane, row.label, row.key) {
			t.Errorf("the approval pane paints no %q row keyed %s:\n%s", row.label, row.key, pane)
		}
	}
	if strings.Contains(pane.String(), "Always in this project") {
		t.Errorf("the approval pane offers a project rule for a command bound for cmd.exe:\n%s", pane)
	}
}

// paneHasRow reports whether one row of pane paints label followed by key.
func paneHasRow(pane tuitest.Frame, label, key string) bool {
	for _, row := range pane.Rows() {
		at := strings.Index(row, label)
		if at >= 0 && strings.Contains(row[at+len(label):], key) {
			return true
		}
	}
	return false
}

// TestE2EPopupFramesPrompts records the two decision surfaces: the approval pane, and the ask pane
// single-select, multi-select with one box ticked, single-select with a custom answer typed, and
// free-text.
func TestE2EPopupFramesPrompts(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "popups"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUI(t, drv, stub)
	waitIdle(drv)
	awaitWindowNote(t, drv)
	// Every ask golden is taken while its Ask User block's star is frozen at either blink phase.
	askRedactions := append(goldenRedactions(sess), liveStarRedaction("Ask User"))

	// The approval pane. On Windows the command is bound for cmd.exe, which no terminal Allow rule
	// answers (ADR 0096 §2), so the pane has no project-rule row and the recorded frame does not
	// hold there: its rows are asserted instead.
	typeSubmit(drv, popupApprovalPrompt)
	pane := awaitApprovalPane(drv)
	if runtime.GOOS == "windows" {
		t.Log("windows: the popup-approval golden holds the project-rule row cmd.exe never offers (ADR 0096 §2)")
		assertApprovalRowsWithoutProjectRule(t, pane)
	} else {
		tuitest.Golden(t, "popup-approval", pane, append(goldenRedactions(sess), liveStarRedaction("Terminal"))...)
	}
	decide(drv, "a")
	drv.WaitText("That is what the command had to say.")

	// Single-select, the first choice highlighted.
	typeSubmit(drv, popupSinglePrompt)
	drv.WaitText(askChoiceHint)
	awaitArmed(drv)
	drv.WaitQuiet(settled)
	tuitest.Golden(t, "popup-ask-single", drv.Frame(), askRedactions...)
	drv.Press(tuitest.Enter)
	drv.WaitText(askReply)

	// Multi-select, the first box ticked.
	typeSubmit(drv, popupMultiPrompt)
	drv.WaitText(askChoiceHint)
	awaitArmed(drv)
	drv.Press(tuitest.Space)
	drv.WaitText("[✔]")
	drv.WaitQuiet(settled)
	tuitest.Golden(t, "popup-ask-multi", drv.Frame(), askRedactions...)
	drv.Press(tuitest.Enter)
	drv.WaitGone(askChoiceHint)

	// Single-select with a custom answer typed: the highlight drops and the box shows the draft.
	typeSubmit(drv, popupSinglePrompt)
	drv.WaitText(askChoiceHint)
	awaitArmed(drv)
	drv.Type("Do the config first")
	drv.WaitText("Do the config first")
	drv.WaitQuiet(settled)
	tuitest.Golden(t, "popup-ask-typed", drv.Frame(), askRedactions...)
	drv.Press(tuitest.Enter)
	drv.WaitGone(askChoiceHint)

	// Free-text: no choices at all.
	typeSubmit(drv, popupFreePrompt)
	drv.WaitText(askFreeHint)
	drv.WaitQuiet(settled)
	tuitest.Golden(t, "popup-ask-free", drv.Frame(), askRedactions...)
	drv.Type("popups")
	drv.WaitText("popups")
	drv.Press(tuitest.Enter)
	drv.WaitGone(askFreeHint)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EPopupClickDropdown drives the `/` menu with the pointer, through the same SGR bytes. The
// dropdown is the fifth and last of the clickable pop-ups and the only NON-modal one: it hangs over
// a chat box the human is still typing in, so what this adds to the reducer tests
// (internal/tui/mouse_test.go) is the two claims only a real program can make — that two clicks on a
// row splice its verb into the box the way tab does, and that a click in the box below dismisses the
// menu without costing the human the caret seat they aimed at.
//
// The row clicked is `/confine`, which takes arguments and does not run bare (command.go), so its
// accept completes to `/confine ` and waits: the answer is READABLE in the box, and nothing runs.
// `/compact` and the menu's own first row `/clear` would both RUN on accept, which is exactly what
// the two-click rule exists to keep a stray press away from.
func TestE2EPopupClickDropdown(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "popups"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUI(t, drv, stub)
	waitIdle(drv)

	drv.Type("/")
	drv.WaitText(dropdownTitle)
	drv.WaitQuiet(settled)
	x, y, ok := drv.Frame().Find(dropdownConfineRow)
	if !ok {
		t.Fatalf("the dropdown paints no %q row:\n%s", dropdownConfineRow, drv.Frame())
	}

	// The menu opens on its first row, so the first click on /confine only moves the ❯ onto it and
	// arms it. /confine sits below the window's middle, and the click keeps the row window where it
	// was rather than re-centring it on the new highlight (popupSpec.pinTop): the ❯ lands on the very
	// screen row the pointer is on.
	click(drv, x, y)
	drv.WaitFor(func() bool {
		return strings.Contains(drv.Frame().Row(y), popupMenuMarker)
	}, tuitest.Awaiting("the ❯ to move onto the clicked /confine row"))
	drv.WaitQuiet(settled)
	if !strings.Contains(drv.Frame().String(), dropdownTitle) {
		t.Fatalf("a single click accepted from the menu:\n%s", drv.Frame())
	}
	if row := drv.Frame().Row(y); !strings.Contains(row, dropdownConfineRow) {
		t.Fatalf("the click moved the rows: screen row %d reads %q, want the armed /confine row still under the pointer:\n%s", y, row, drv.Frame())
	}

	// The second click, at the very same screen position, is tab: the verb is spliced into the box
	// and the menu closes.
	click(drv, x, y)
	drv.WaitGone(dropdownTitle)
	drv.WaitText(dropdownConfineToken)

	// And a click in the box below a menu that is up dismisses it and seats the caret there, rather
	// than being spent on the dismissal the way a modal list spends it.
	drv.Type("/")
	drv.WaitText(dropdownTitle)
	drv.WaitQuiet(settled)
	boxX, boxY, ok := drv.Frame().Find(dropdownBoxDraft)
	if !ok {
		t.Fatalf("the input box does not read %q:\n%s", dropdownBoxDraft, drv.Frame())
	}

	click(drv, boxX, boxY)
	drv.WaitGone(dropdownTitle)
	drv.WaitQuiet(settled)
	if !strings.Contains(drv.Frame().String(), dropdownBoxDraft) {
		t.Fatalf("the dismissing click ate the draft:\n%s", drv.Frame())
	}

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}
