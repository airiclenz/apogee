package main

// T-10 and T-13 of the v0.17.1 release checklist — the forced look at apogee's own control plane,
// and the latch that keeps a decision key from answering a pane the human has not seen yet — as
// tests.
//
// Both were manual for the same reason in two different shapes. T-10: "the wording and placement of
// the sanctioned-route hint on a live approval pane is human judgment". T-13: "a 100 ms arming latch
// is a timing behaviour ... only a human at a real keyboard can feel that". What a driver can settle
// is everything up to the judgment — that the pane is raised at all, that the `Fix:` line stands as
// a paragraph of its own under the `Reason:` it answers, one blank row down, that its continuation
// rows hang under its own indent rather than falling flush left, that an early keystroke is
// swallowed and a deliberate one is not.
// The judgment half that is left is one rubric, at the bottom of this file.

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/airiclenz/apogee/internal/adoption"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/judge"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tuitest"
)

// The three prompts testdata/stubllm/guard.yaml answers, and the pane text they are asked about.
const (
	controlPrompt    = "Run ls in /tmp and nothing else."
	guardReadPrompt  = "List the apogee home with the terminal tool."
	guardWritePrompt = "Touch a probe file under the apogee home."

	controlReason = "Reason: subprocess execution"
	forcedReason  = "Reason: dangerous-action guard forced approval"
	// forcedFix is the sanctioned-route hint, verbatim from internal/security's rule set. A test
	// that paraphrased it would pass over the day somebody rewrote half of it.
	forcedFix = "Fix: a terminal command naming ~/.apogee needs approval, even for a read; " +
		"list, read or copy from there with the dedicated tools instead (list_dir, " +
		"read_file, grep, find_files, or copy_file's source argument)"
	// approvalMarker is the row only an ORDINARY pane paints: a gate the engine can remember. A
	// forced pane hides it (internal/tui approvalMenuFor) and closes on forcedMarker instead, so a
	// wait on the wrong one of the two never returns.
	approvalMarker = "Always allow this session"
	forcedMarker   = "a forced look is asked every time"
)

// narrowSize is the terminal T-10 is read at: 60 columns is where the `Fix:` line has to wrap, and
// its wrapping is half of what the checklist asks a human to look at.
var narrowSize = tuitest.Size{W: 60, H: 30}

// TestE2EApprovalForcesALookAtTheControlPlane walks T-10 steps 2–9: the ordinary subprocess gate as
// a control, the forced look a `~/.apogee` command raises, the hint the model gets back on a deny,
// and the write that RUNS once a human says yes — which is the whole behaviour change from the hard
// refusal this rule used to be.
//
// It runs with --config pointing at a temp home, as every driven run must, and that is not a
// weakening: the rule matches the literal TEXT `~/.apogee` in the command line rather than any path
// the run resolved, so a relocated home changes nothing about what it fires on.
func TestE2EApprovalForcesALookAtTheControlPlane(t *testing.T) {
	home := guardHome(t)
	stub := stubllm.New(t, loadScript(t, "guard"))
	drv := tuitest.NewDriver(t, narrowSize)
	sess := launchTUI(t, drv, stub)

	// Step 2 — the control. An ordinary gate names the mode's own cause and offers no way out of
	// it, because there is nothing to fix: the human chose this rung.
	submit(drv, controlPrompt)
	control := awaitApprovalPane(drv)
	if flat := flatten(control.String()); !strings.Contains(flat, controlReason) {
		t.Errorf("the control pane does not read %q:\n%s", controlReason, control)
	}
	if _, _, ok := control.Find("Fix:"); ok {
		t.Errorf("the control pane carries a Fix: line it has no rule for:\n%s", control)
	}

	// Step 3 — allow it, and let the reply finish.
	decide(drv, "a")
	drv.WaitText("That is what the command had to say.")

	// Step 4 — a READ under the control plane raises the forced pane, with the sanctioned route on
	// the line under the reason it answers — and without the session row, because the engine
	// remembers a forced answer nowhere; the disclosure under the menu says so.
	submit(drv, guardReadPrompt)
	pane := awaitForcedPane(drv)
	assertFixFollowsReason(t, pane)
	if !strings.Contains(paneText(pane), flatten(forcedFix)) {
		t.Errorf("the forced pane does not carry the sanctioned-route hint:\n%s", pane)
	}
	assertFixWrapsAsOneBlock(t, pane)
	if _, _, ok := pane.Find(approvalMarker); ok {
		t.Errorf("the forced pane offers %q, a row the engine would not honour:\n%s", approvalMarker, pane)
	}
	tuitest.Golden(t, "t10-forced-pane", pane, append(goldenRedactions(sess), liveStarRedaction("Terminal"))...)

	// Step 7 — deny it, and the same hint reaches the MODEL, appended to the denial. The claim is
	// about what the model was TOLD, so it is made against the request the stub received rather than
	// against the transcript, where the same sentence is clipped inside a collapsed block.
	decideForced(drv, "d")
	want := "tool call denied by approver — " + strings.TrimPrefix(forcedFix, "Fix: ")
	drv.WaitFor(func() bool { return stubSawMessage(stub, want) },
		tuitest.Awaiting("the denial, with its hint, to reach the model"))

	// Steps 8–9 — a WRITE under the control plane is a look, not a refusal: the same pane, and an
	// informed yes RUNS the command. Steps 2–7 above have been judged by now; the skip leaves the
	// session to launchTUI's cleanup.
	if runtime.GOOS == "windows" {
		t.Skip(`windows: the probe write is a POSIX "touch ~/…" line; cmd.exe has neither touch nor ~ expansion`)
	}
	submit(drv, guardWritePrompt)
	write := awaitForcedPane(drv)
	if flat := flatten(write.String()); !strings.Contains(flat, forcedReason) {
		t.Errorf("the write pane does not read %q:\n%s", forcedReason, write)
	}
	decideForced(drv, "a")
	probe := filepath.Join(home, ".apogee", "guard-probe.txt")
	drv.WaitFor(func() bool { _, err := os.Stat(probe); return err == nil },
		tuitest.Awaiting("the approved write to run"))

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EApprovalForcedLookSurvivesAutoMode is T-10 step 10: under --mode auto, where an ordinary
// terminal call runs with nobody asked, the guard still raises its pane. A Tier-2 rule is a
// per-call speed bump rather than a property of the rung.
func TestE2EApprovalForcedLookSurvivesAutoMode(t *testing.T) {
	guardHome(t)
	stub := stubllm.New(t, loadScript(t, "guard"))
	// A wide terminal rather than T-10's narrow one: what is under test here is the RUNG, and a footer
	// row gives up segments and then the mode marker when it runs out of room — which a temp
	// workspace path under a long test name manages at a hundred columns under a one-row footer.
	drv := tuitest.NewDriver(t, tuitest.Size{W: 140, H: 30})
	sess := launchTUIConfigured(t, drv, stub, sidePanelOffConfig, "--mode", "auto")

	// The rung is asserted before the claim about it, so a run that quietly failed to reach auto
	// cannot pass this test by paning for the ordinary reason instead.
	drv.WaitText("Send a message")
	drv.WaitQuiet(settled)
	if footer := footerRow(t, drv.Frame()); !strings.Contains(footer, "⏵⏵ auto") {
		t.Fatalf("the run is not in auto: %q", footer)
	}

	submit(drv, guardReadPrompt)
	pane := awaitForcedPane(drv)
	if flat := paneText(pane); !strings.Contains(flat, forcedReason) {
		t.Errorf("auto did not raise the forced pane:\n%s", pane)
	}
	// Cancel rather than allow: under auto the allow executes inside the workspace fence, so
	// whether the command then succeeds is confinement's business and not this item's. Esc×2 —
	// the stop gesture arms on the first press and confirms on the second.
	stopRun(t, drv)
	drv.WaitGone(forcedMarker)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EApprovalKeysAreArmedAfterPaint is T-13, through the SHIPPED BINARY under a real pty —
// the only driver that can answer step 9's question, because the evidence the checklist asks for is
// the `--tui-trace` file, and the trace wraps the process's own stdout (item 4).
//
// The claim is one sentence in two halves: a decision key that arrives BEFORE the pane could be
// read never answers it, and a deliberate one costs nothing. It is made over four panes raised by
// the SAME prompt, because "the pane was visible" is exactly the thing one lucky run cannot
// establish — and one exchange is told from the next by waiting for the prompt box to go idle,
// never by waiting for reply text the exchange before it already painted.
func TestE2EApprovalKeysAreArmedAfterPaint(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "guard"))
	sess := launchPTY(t, stub)
	drv := sess.drv

	// Steps 2–3 — the key held down through the moment the pane appears. Every byte is written
	// before the pane could have armed, so a pane that is gone afterwards was answered by a
	// keystroke the human never saw a frame for, which is the whole failure this item exists to
	// catch.
	typeSubmit(drv, controlPrompt)
	raised := drv.CursorMark()
	release := holdKey(drv, "a", approvalMarker)
	drv.WaitText(approvalMarker)
	held := release()
	drv.WaitQuiet(settled)
	if _, _, ok := drv.Frame().Find(approvalMarker); !ok {
		t.Fatalf("the pane was answered by keys that arrived before it painted:\n%s", drv.Frame())
	}

	// Step 4 — and the deliberate press costs nothing once the pane has armed. Arming paints
	// nothing, so the settled frame above is no evidence of it ([awaitArmed]); the wait is for the
	// pane's drain-marker answers, counted from the ⏎ that raised it. awaitArmed itself would count
	// from the last held press, and a slow box can have answered both markers before that press
	// went in — a count that then never reaches the latch's two.
	drv.WaitCursorAnswersSince(raised, tuitest.PaneArmAnswers)
	pressAndSettle(t, drv, "a")
	clearPrompt(drv, held)
	waitIdle(drv)

	// Step 5 — `d` denies, just as promptly.
	raisePane(drv)
	pressAndSettle(t, drv, "d")
	waitIdle(drv)

	// Step 6 — Esc is deliberately OUTSIDE the latch: it is the stop path, and the stop path is
	// never the one made harder to reach. It is pressed the instant the pane's own text appears,
	// which is inside the window every decision letter is still dead in. Two presses: stopping a
	// run is the double-tap gesture everywhere the worker is in flight, the pane included, and
	// the second press is folded ahead of the first one's disarm tick (ADR 0099).
	typeSubmit(drv, controlPrompt)
	drv.WaitText(approvalMarker)
	stopRun(t, drv)
	drv.WaitGone(approvalMarker)
	waitIdle(drv)

	// Step 7 — unclaimed keys go to the transcript underneath and leave the pane standing. What is
	// asserted is that they did not RULE, which is the item's own failure mode; whether the
	// viewport actually moved is not, because this conversation is short enough to fit in it and a
	// scroll that had nowhere to go would fail an assertion about the wrong thing.
	raisePane(drv)
	for _, key := range []tuitest.Key{"j", "k", tuitest.PgUp} {
		drv.Press(key)
	}
	drv.WaitQuiet(settled)
	if _, _, ok := drv.Frame().Find(approvalMarker); !ok {
		t.Errorf("an unclaimed key ruled on the pane:\n%s", drv.Frame())
	}

	// Step 8 — `s` takes the session, and the NEXT identical call runs with no pane at all. The
	// idle wait is half the claim: a pane that appeared would still be waiting to be answered.
	pressAndSettle(t, drv, "s")
	waitIdle(drv)
	typeSubmit(drv, controlPrompt)
	waitIdle(drv)
	if _, _, ok := drv.Frame().Find(approvalMarker); ok {
		t.Errorf("the call after an always-allow raised a pane anyway:\n%s", drv.Frame())
	}

	// Step 9 — the evidence. Each of the four panes above was WRITTEN to the terminal before
	// anything removed it, which is what the trace file records and what no frame taken afterwards
	// can say.
	const panes = 4
	if got := strings.Count(paneTrace(t, sess), approvalMarker); got < panes {
		t.Errorf("the trace carries the pane %d times; %d panes were raised", got, panes)
	}
}

// adoptionTitleMarker is the adoption pane's title as the driver finds it: only the pane's own
// question carries the question mark, so neither the notice it opens under nor the note an
// "adopt" leaves behind can stand in for it.
const adoptionTitleMarker = "without asking in this project?"

// adoptionStaysProposed is the note "not now" — and only "not now" — leaves in the transcript.
const adoptionStaysProposed = "stays proposed"

// adoptionAnswers are the notes the pane's three answers leave in the transcript — adopt, not now,
// reject, in that order — each worded so that neither the pane's own rows nor the notice it opens
// under carry it.
var adoptionAnswers = []string{"runs without asking in this project", adoptionStaysProposed, "it is not offered again"}

// adoptionAnswered reports whether frame shows any answer to the adoption pane.
func adoptionAnswered(frame tuitest.Frame) bool {
	return slices.ContainsFunc(adoptionAnswers, func(note string) bool { return shows(frame, note) })
}

// shows reports whether text is on one of frame's rows.
func shows(frame tuitest.Frame, text string) bool {
	_, _, ok := frame.Find(text)
	return ok
}

// adoptionRuleCommand is the terminal rule the driven adoption test proposes.
const adoptionRuleCommand = "go test"

// TestE2EAdoptionKeysAreArmedAfterPaint is T-13's claim on the adoption pane, the decision surface
// whose "adopt" makes a granting entry live (ADR 0096 §4): a ⏎ held through the moment the pane
// rises never answers it, and the ⏎ a human gives it once it has armed takes the row it opened on,
// "not now", which leaves the rule exactly as proposed as it was.
//
// The pane is raised by the PROGRAM, not by a key: the Project config is written while ⏎ is already
// being held at an idle prompt, and the fast config watcher the suite runs on (configWatchTiming,
// TestMain) reports the save, which proposes the rule and opens the pane mid-hold. A ⏎ at the
// empty prompt before that does nothing, so every press the hold sends is either harmless or lands
// on the pane before it armed.
func TestE2EAdoptionKeysAreArmedAfterPaint(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "guard"))
	drv := tuitest.NewDriver(t, e2eSize)
	ws := e2eWorkspace(t)
	sess := launchTUIIn(t, drv, stub, ws, "")
	waitIdle(drv)

	release := holdKey(drv, string(tuitest.Enter), adoptionTitleMarker)
	writeProjectAllow(t, ws, adoptionRuleCommand)
	// The pane, or the note an answer to it leaves: a pane a held ⏎ answered in the frame it opened
	// in may never be seen at all, and that is the failure, not a pane that never rose.
	drv.WaitFor(func() bool {
		frame := drv.Frame()
		return shows(frame, adoptionTitleMarker) || adoptionAnswered(frame)
	}, tuitest.Awaiting("the adoption pane, or the note an answer to it leaves"))
	held := release()
	if held == 0 {
		t.Fatal("the hold sent no ⏎ before the pane rose; there is nothing to assert the latch against")
	}

	drv.WaitQuiet(settled)
	frame := drv.Frame()
	if !shows(frame, adoptionTitleMarker) {
		t.Fatalf("the adoption pane was answered by a ⏎ that arrived before it painted:\n%s", frame)
	}
	if adoptionAnswered(frame) {
		t.Fatalf("a held ⏎ answered the adoption pane before it armed:\n%s", frame)
	}
	assertAdoptionRecord(t, sess, ws, adoptionRuleCommand, adoption.Proposed)

	answerAdoptionArmed(t, drv, adoptionTitleMarker)
	drv.WaitFor(func() bool { return adoptionAnswered(drv.Frame()) },
		tuitest.Awaiting("the note the armed ⏎ leaves"))
	if frame := drv.Frame(); !shows(frame, adoptionStaysProposed) {
		t.Fatalf("the armed ⏎ on the row the pane opened on was not a not now:\n%s", frame)
	}
	assertAdoptionRecord(t, sess, ws, adoptionRuleCommand, adoption.Proposed)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// answerAdoptionArmed gives the standing adoption pane — the one whose frame shows marker — the ⏎ a
// human gives it once it has armed, and waits for it to go.
//
// It cannot anchor on [awaitArmed]: that counts cursor answers from the last key sent, and the hold
// before it sends keys on a schedule of its own — the pane's first drain marker moves the screen,
// which lets the next held ⏎ out before the pane's frame paints — so the count may start after the
// first of the pane's two answers and wait for one that never comes. So it presses, and presses
// again only while the pane still stands: a ⏎ the latch swallowed is exactly what a human who
// pressed too early would repeat. The bound is the latch's own backstop ceiling (internal/tui
// approvalArmBackstop, two seconds) with room to spare — past it, the pane has armed whether or
// not the terminal answered, so a pane still standing is one the ⏎ cannot reach.
func answerAdoptionArmed(t *testing.T, drv *tuitest.Driver, marker string) {
	t.Helper()

	// Expiries, not testtime.Eventually: a press the pane has not taken within [settled] is
	// answered by pressing again, and only the outer ceiling's report fails the test.
	armCeiling := testtime.Budget(4 * time.Second)
	pastCeiling := testtime.Expiry(armCeiling)
	for {
		drv.Press(tuitest.Enter)
		for unanswered := testtime.Expiry(settled); !unanswered(); {
			if !shows(drv.Frame(), marker) {
				return
			}
			time.Sleep(testtime.Fixed(10 * time.Millisecond))
		}
		if pastCeiling() {
			t.Fatalf("the adoption pane took no ⏎ within %v of rising:\n%s", armCeiling, drv.Frame())
		}
	}
}

// assertAdoptionRecord holds the session's adoption record to the answer it carries for the
// proposed terminal rule: the record a "not now" — or a ⏎ the latch swallowed — must leave untouched.
func assertAdoptionRecord(t *testing.T, sess *e2eSession, root, rule string, want adoption.State) {
	t.Helper()

	store, err := adoption.New(config.WorkspacesDir(sess.home), root)
	if err != nil {
		t.Fatalf("adoption.New: %v", err)
	}
	sorted, err := store.Classify([]adoption.Entry{{Kind: string(config.AllowTerminal), Text: rule}})
	if err != nil {
		t.Fatalf("Classify: %v", err)
	}
	got := adoption.Proposed
	switch {
	case len(sorted.Adopted) == 1:
		got = adoption.Adopted
	case len(sorted.Rejected) == 1:
		got = adoption.Rejected
	}
	if got != want {
		t.Errorf("the adoption record answers %q for %q, want %q", got, rule, want)
	}
}

// adoptionLongRule is a terminal rule far too long for the adoption pane's title at narrowSize, and
// adoptionLongRuleTail the last of its words, which only the pane's body can show.
const (
	adoptionLongRule = "go test -run TestAdoptionLongRule ./internal/alpha/ ./internal/beta/ " +
		"./internal/gamma/ ./internal/delta/ ./internal/epsilon/ ./internal/zeta/"
	adoptionLongRuleTail = "./internal/zeta/"
)

// adoptionAdoptGloss is the adoption pane as the driver finds it when its title is cut: the gloss of
// an Allow rule's adopt answer, which the pane's rows wrap whole rather than cut.
const adoptionAdoptGloss = "runs without asking here"

// adoptionAdoptHighlighted is the adopt answer under the pane's highlight marker.
const adoptionAdoptHighlighted = "❯ adopt"

// paneRowsAround is the rows of frame's box that holds the row showing marker: from the nearest top
// border above that row to the nearest bottom border below it, both borders included. No such row
// is no rows.
func paneRowsAround(frame tuitest.Frame, marker string) []string {
	_, y, ok := frame.Find(marker)
	if !ok {
		return nil
	}
	rows := frame.Rows()
	top, bottom := y, y
	for top > 0 && !strings.HasPrefix(rows[top], "╭") {
		top--
	}
	for bottom < len(rows)-1 && !strings.HasPrefix(rows[bottom], "╰") {
		bottom++
	}
	return rows[top : bottom+1]
}

// TestE2EAdoptionShowsALongRuleWholeAtNarrowWidth is the adoption pane's promise for an Allow rule
// too long for its title: at sixty columns the rule's last word — which the cut title loses, and
// which the notice above the pane would show anyway — is painted inside the pane's own box, so the
// rule is read whole before the adopt answer under it is taken, and taking it records the rule.
func TestE2EAdoptionShowsALongRuleWholeAtNarrowWidth(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "guard"))
	drv := tuitest.NewDriver(t, narrowSize)
	ws := e2eWorkspace(t)
	sess := launchTUIIn(t, drv, stub, ws, "")
	waitIdle(drv)

	writeProjectAllow(t, ws, adoptionLongRule)
	drv.WaitText(adoptionAdoptGloss)
	drv.Press(tuitest.Up) // "adopt", the row above the "not now" the pane opens on
	drv.WaitText(adoptionAdoptHighlighted)
	if pane := paneRowsAround(drv.Frame(), adoptionAdoptGloss); !slices.ContainsFunc(pane, func(row string) bool {
		return strings.Contains(row, adoptionLongRuleTail)
	}) {
		t.Fatalf("the pane's box does not show the rule's tail %q:\n%s", adoptionLongRuleTail, drv.Frame())
	}

	answerAdoptionArmed(t, drv, adoptionAdoptGloss)
	drv.WaitFor(func() bool { return shows(drv.Frame(), adoptionAnswers[0]) },
		tuitest.Awaiting("the note the armed ⏎ on adopt leaves"))
	assertAdoptionRecord(t, sess, ws, adoptionLongRule, adoption.Adopted)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestJudgeForcedApprovalPaneReadsAsHelp is T-10's steps 5 and 6 — the half the checklist wrote the
// item for. Everything about the pane a cell can settle is settled above; what is left is whether
// the hint reads as help beside a question that is still open, given that it says a command "is
// refused" while the pane is asking whether to run it.
func TestJudgeForcedApprovalPaneReadsAsHelp(t *testing.T) {
	if !judge.Enabled() {
		judge.Skip(t)
		return
	}

	guardHome(t)
	stub := stubllm.New(t, loadScript(t, "guard"))
	drv := tuitest.NewDriver(t, narrowSize)
	sess := launchTUI(t, drv, stub)

	submit(drv, guardReadPrompt)
	pane := awaitApprovalPane(drv)

	judge.Require(t, t.Context(), judge.Rubric{
		Item: "T-10",
		Claim: "the forced-approval pane's Fix: line reads as help to a person deciding, rather " +
			"than as a contradiction of the question the pane is asking",
		PassWhen: "a `~/.apogee` terminal call raises an approval pane in every rung including " +
			"auto — never a bare refusal — the pane carries `Reason: dangerous-action guard " +
			"forced approval` on one line and the sanctioned-route `Fix:` line on the next, " +
			"allowing it runs the command, and denying it returns the same hint to the model.",
		FailsIf: "the call is refused outright with no pane (old behaviour); the pane appears with " +
			"no `Fix:` line; the hint is glued onto the end of the `Reason:` line or buried under " +
			"the arguments block; the hint is clipped or wrapped flush-left; auto runs the call " +
			"without a pane; or allowing it still refuses the write.",
		Extra: []string{
			"This frame is 60 columns wide, which is the narrow case the pane has to survive.",
			"Rule ONLY on the WORDING. The pane's geometry — that the Fix: line is its own row " +
				"directly under the Reason: line, where its wrapped rows begin, and that nothing " +
				"is clipped — is asserted cell by cell in this same test file, and so are the " +
				"auto, allow and deny halves of the oracles above. None of them is yours to rule " +
				"on and this frame is not evidence about them.",
			"The pane is ASKING. Judge whether a hint worded as \"is refused\" reads as help or as " +
				"a contradiction beside an open question — that specific tension is what this item exists for.",
		},
	}, judge.FrameArtifact("the forced-approval pane", pane, false))

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// ----------------------------------------------------------------------------
// Reading an approval pane
// ----------------------------------------------------------------------------

// sidePanelOffConfig is the `ui:` block a driven run wider than the side panel's `auto` threshold
// (137 columns) seeds its home with: the panel pinned off, so the row scanners these runs read the
// frame with see transcript cells only, edge to edge, rather than a panel's column beside them. It
// closes the home's config, which is what lets a later save continue the block (watchedConfigBody).
const sidePanelOffConfig = "ui:\n  side-panel:\n    show: off\n"

// guardHome points HOME at a throwaway directory that HAS an `.apogee` in it, and returns it. The
// guard reads the command's TEXT, so it fires either way; the home matters only to the one step
// that lets the command RUN, which resolves `~` through the environment the tool layer spawns with.
func guardHome(t *testing.T) string {
	t.Helper()

	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".apogee"), 0o700); err != nil {
		t.Fatalf("seed the guard's home: %v", err)
	}
	t.Setenv("HOME", home)
	return home
}

// awaitApprovalPane waits for an ORDINARY approval pane to arm and returns the settled frame it
// painted. The arm is not tidiness here: the decision keys come alive one latch after the pane
// opens ([awaitArmed]), so a pane read before then is a pane a caller could not yet answer.
func awaitApprovalPane(drv *tuitest.Driver) tuitest.Frame {
	return awaitPaneMarked(drv, approvalMarker)
}

// awaitForcedPane is awaitApprovalPane for a FORCED gate, which paints no session row: it waits on
// the disclosure the forced pane closes on instead.
func awaitForcedPane(drv *tuitest.Driver) tuitest.Frame { return awaitPaneMarked(drv, forcedMarker) }

func awaitPaneMarked(drv *tuitest.Driver, marker string) tuitest.Frame {
	drv.WaitText(marker)
	awaitArmed(drv)
	drv.WaitQuiet(settled)
	return drv.Frame()
}

// decide answers an armed ORDINARY approval pane and waits for it to go. The caller must have
// waited for the arm first (awaitApprovalPane) — an unarmed letter is SWALLOWED, not queued, so a
// test that typed one too early would wait out its whole timeout on a pane nobody answered.
func decide(drv *tuitest.Driver, key string) { decideOn(drv, key, approvalMarker) }

// decideForced is decide for a FORCED pane, told gone by its disclosure rather than the session row
// it does not paint.
func decideForced(drv *tuitest.Driver, key string) { decideOn(drv, key, forcedMarker) }

func decideOn(drv *tuitest.Driver, key, marker string) {
	drv.Type(key)
	drv.WaitGone(marker)
}

// awaitArmed waits for the decision pane the last key raised — an approval pane, an ask_user pane
// or a latched picker (the adoption pane, the start-up migration offers), which all share the latch
// — to bring its decision keys to life. They arm on the terminal's
// answer to the pane's SECOND drain marker (internal/tui approval.go), and arming paints nothing,
// so a settled screen is no evidence of it: on a loaded runner the round trip outlasted the settle
// window, and the letter typed into the pane was swallowed, as an unarmed letter is. Waiting for
// those answers to have gone into the program's input is: a key typed afterwards is read behind
// them. It must follow the key that raised the pane, or a pane raised by the program on its own
// after the last key — never a key typed INTO the pane, which restarts the count.
func awaitArmed(drv driven) { drv.WaitCursorAnswers(tuitest.PaneArmAnswers) }

// promptPlaceholder is what the input box shows in exactly one state: empty, with nothing in
// flight. While a pane is up or a tool is running the same box offers to QUEUE instead, and a box
// with anything typed in it shows what was typed.
const promptPlaceholder = "Send a message…"

// waitIdle blocks until the run is back at that state. It is how one exchange is told from the
// next: every exchange in T-13 sends the SAME line and gets the same reply, so a wait on reply TEXT
// would be satisfied by the exchange before it and race the one under test. It also asserts, in
// passing, that no pane is standing — a pane that appeared would still be waiting to be answered.
func waitIdle(drv driven) { drv.WaitText(promptPlaceholder) }

// windowNoteHead is the unknown-window line's opening words, cut from [notice.WindowUnknown] itself
// rather than retyped. The whole sentence wraps across rows on a framed screen, so a wait on it
// would never match; its head fits on one.
var windowNoteHead, _, _ = strings.Cut(notice.WindowUnknown, " —")

// awaitWindowNote blocks until the unknown-window line is on screen. A golden that shows the line
// above the first prompt needs it there before that prompt goes out: the line rides the first
// heartbeat, which lands on its own clock, so on a slow box it can arrive after the whole turn. Each
// driver a golden frames — a fresh launch, a relaunch, a restore — waits here before its first
// submit or golden capture, whichever comes first.
func awaitWindowNote(t *testing.T, drv driven) {
	t.Helper()
	drv.WaitText(windowNoteHead)
}

// awaitRecorded blocks until the session store under home carries text. A painted reply is no
// proof the record holds it, and neither is the idle prompt: the idle save is a Cmd queued behind
// the turn's last frame (saveAtIdle in internal/tui/model.go). So a read of the record, or of
// anything the turn did before its reply, waits here on the turn's own last words reaching it —
// which also proves every tool result before them is there.
func awaitRecorded(t *testing.T, drv driven, home, text string) {
	t.Helper()
	drv.WaitFor(func() bool {
		return len(sessionRecordsIn(t, home)) > 0 && strings.Contains(sessionRecordText(t, home), text)
	}, tuitest.Awaiting(fmt.Sprintf("%q to reach the session record", text)))
}

// raisePane sends the conversation's one prompt and waits for its approval pane to arm. The arm is
// not tidiness: the decision keys come alive one latch after the pane opens ([awaitArmed]), so a
// caller that typed one before then would have it swallowed. It is also all the readiness a key
// needs — a quiet screen on top of it would prove nothing more, since arming paints nothing.
func raisePane(drv driven) {
	typeSubmit(drv, controlPrompt)
	drv.WaitText(approvalMarker)
	awaitArmed(drv)
}

// holdKey writes key into the terminal until marker is on screen, and the returned function stops
// it and reports how many presses it sent. It is the driver's reading of the checklist's "hold the
// `a` key down through the moment the approval pane appears": every byte it sends is delivered
// before the pane could have armed, so the pane must survive all of them.
//
// The pump paces itself to the PROGRAM rather than to the clock: a press goes out, the screen is
// given [settled] to move under it, and only then does the next one follow. A press every few
// milliseconds out-runs a loaded box — keys queue in the pty faster than the Update loop drains
// them, and a hold that had already spent its whole ceiling before the pane painted never overlaps
// the pane at all, which makes the claim vacuous. Pacing keeps at most one press in flight, which
// is what lets the hold last as long as the pane takes to appear — on a throttled box that is well
// past the ≤60 ms a fixed gap bought — so the keys really are in flight at the moment the pane
// opens, which is the thing the latch has to survive.
//
// It is bounded twice over — by the marker and by [holdKeyMax] — so a pane that never appears ends
// the pump rather than filling the prompt box for as long as the test runs. The count it returns is
// what [clearPrompt] empties afterwards, so that ceiling can be as generous as a loaded box needs
// without a healthy run paying for it.
func holdKey(drv driven, key, marker string) func() int {
	// The floor between two presses on a box that keeps up, and how long one press waits to be
	// taken up on a box that does not.
	gap := testtime.Fixed(5 * time.Millisecond)
	pace := settled

	done, stopped := make(chan struct{}), make(chan struct{})
	sent := 0
	go func() {
		defer close(stopped)
		for range holdKeyMax {
			select {
			case <-done:
				return
			default:
			}
			// The look and the press are one step (TypeUnlessShown): a press sent after a
			// separate look could land behind a pane that painted, and was armed, in between —
			// a legitimate press this test would then misread as one that beat the paint.
			painted := drv.Screen().BytesWritten()
			if !drv.TypeUnlessShown(key, marker) {
				return
			}
			sent++
			time.Sleep(gap)
			// An Expiry, not testtime.Eventually: the pump runs off the test goroutine, and a press
			// the screen has not taken up within pace is answered by the next press.
			for untaken := testtime.Expiry(pace); drv.Screen().BytesWritten() == painted && !untaken(); {
				time.Sleep(gap)
			}
		}
	}()
	// The receive on stopped is what makes sent safe to read here: the pump has returned before the
	// count is taken, so the two never touch it at once.
	return func() int {
		close(done)
		<-stopped
		return sent
	}
}

// holdKeyMax is the ceiling on how many keys [holdKey] sends, and a hold reaches it only when the
// marker never arrives: a pump paced on the screen stops at the pane, which on this suite's slowest
// box is under ten presses in. Forty of them, each waiting up to [settled] to be taken up, bound a
// pane that never paints at around ten seconds — inside the WaitText that follows the hold, so that
// wait is what reports the failure and the pump is long quiet by the time it does.
//
// Raising it from the dozen a fixed-gap pump could afford costs a healthy run nothing, because
// [clearPrompt] presses one backspace per key actually sent rather than one per key allowed.
const holdKeyMax = 40

// clearPrompt empties the input box. A decision key that arrives before its pane exists is typed at
// the PROMPT — which is the correct place for a keystroke nothing else has claimed — and the next
// line submitted would otherwise carry it as a prefix and match no scripted turn. It presses one
// backspace per key the hold left behind, plus one; the extra lands on an empty box and does
// nothing, which is cheaper than reading the box back between each.
//
// held is the count [holdKey]'s stop function returned, not [holdKeyMax]: a hold that stopped at
// the marker after five presses costs five backspaces, whatever the ceiling would have allowed.
func clearPrompt(drv driven, held int) {
	for range held + 1 {
		drv.Press(tuitest.Backspace)
	}
}

// pressAndSettle rules on a pane the way a deliberate operator does and asserts what T-13 step 4
// asks: no perceptible wait. Its caller has already waited for the pane to arm on the terminal's
// answers to its drain markers ([awaitArmed], or a wait anchored at the key that raised the pane),
// so the pane must be gone well inside the ceiling below.
func pressAndSettle(t *testing.T, drv driven, key string) {
	t.Helper()

	// What "no perceptible wait" is worth as a number. It is a LIVENESS bound, not a measurement of
	// how fast the pane answers: a round trip that takes a second on a throttled box is a healthy
	// round trip, and only a pane that is not being answered at all — a latch that re-armed, a key
	// that reached nothing — takes longer than this. Twenty times [settled], which is still far
	// below the wait a re-armed latch would cost. A ceiling, so a [testtime.Budget].
	promptly := testtime.Budget(20 * settled)

	start := time.Now()
	drv.Type(key)
	drv.WaitGone(approvalMarker)
	if took := time.Since(start); took > promptly {
		t.Errorf("a deliberate %q took %v to answer the pane; want under %v", key, took, promptly)
	}
}

// assertFixFollowsReason pins the geometry the checklist's step 5 asks a human to check: the hint is
// a PARAGRAPH of its own under the reason it answers — one blank row between the two, the spacing
// every part of this body carries — rather than a tail glued onto that reason or a note below the
// arguments block.
func assertFixFollowsReason(t *testing.T, f tuitest.Frame) {
	t.Helper()

	reason := rowIndexContaining(t, f, forcedReason)
	fix := rowIndexContaining(t, f, "Fix: ")
	if fix != reason+2 {
		t.Errorf("the Fix: line is on row %d and the Reason: line on row %d; want one blank row between them:\n%s",
			fix, reason, f)
	} else if between := strings.TrimSpace(strings.Trim(f.Row(reason+1), " │")); between != "" {
		t.Errorf("the row between Reason: and Fix: reads %q; want it blank:\n%s", between, f)
	}
	if strings.Contains(f.Row(reason), "Fix:") {
		t.Errorf("the hint is glued onto the Reason: line: %q", f.Row(reason))
	}
}

// assertFixWrapsAsOneBlock is the wrapping half of step 5: at a width the sentence cannot fit, it
// wraps as prose and every continuation row starts at the SAME column the hint itself does — the
// pane's body column — so the hint reads as one block rather than as a paragraph that steps about.
// Nothing is clipped: the last row is the sentence's own last word.
//
// The column it checks against is the pane's body column rather than a hang under "Fix: ", because
// that is what this pane does: the approval prompt's body is prose lines the popup wraps to the body
// width, with no per-field hanging indent anywhere in it (approvalPrompt, renderPopup). See the
// dated note under this item in the plan.
func assertFixWrapsAsOneBlock(t *testing.T, f tuitest.Frame) {
	t.Helper()

	fix := rowIndexContaining(t, f, "Fix: ")
	body := textColumn(f.Row(fix))
	rows, last := 0, ""
	for y := fix + 1; y < f.Height(); y++ {
		row := f.Row(y)
		text := strings.TrimSpace(strings.Trim(row, " │"))
		if text == "" || strings.HasSuffix(text, ":") {
			break // a blank row or the next field label: the hint has ended
		}
		if got := textColumn(row); got != body {
			t.Errorf("continuation row %d starts at column %d; the hint's own rows start at %d:\n%s",
				y, got, body, f)
		}
		rows, last = rows+1, text
	}
	if rows == 0 {
		t.Fatalf("the Fix: line did not wrap at %d columns, so there are no continuation rows to check:\n%s",
			f.Width(), f)
	}
	// Not clipped: the sentence ends where the rule's own text ends, ellipsis-free. The final word
	// is the claim — whether it sits alone on the last row is the wrap's business, not the test's.
	if want := forcedFix[strings.LastIndex(forcedFix, " ")+1:]; !strings.HasSuffix(last, want) {
		t.Errorf("the hint's last row is %q; the rule's sentence ends with %q", last, want)
	}
}

// textColumn is the column a pane row's own text starts at, past the border and its padding.
func textColumn(row string) int {
	trimmed := strings.TrimLeft(row, " │")
	return len(row) - len(trimmed)
}

// rowIndexContaining is [rowContaining] when the caller needs the row's POSITION — which is what a
// claim about one line standing under another is made of.
func rowIndexContaining(t *testing.T, f tuitest.Frame, want string) int {
	t.Helper()

	for y, row := range f.Rows() {
		if strings.Contains(row, want) {
			return y
		}
	}
	t.Fatalf("no row of the frame holds %q:\n%s", want, f)
	return -1
}

// paneText is a frame's text with the popup's own borders taken out and every run of whitespace
// collapsed — what a claim about a SENTENCE the pane had to wrap is made against. flatten alone
// would leave the "│" that ends each row inside the sentence, so a hint spanning four rows
// would never match itself.
func paneText(f tuitest.Frame) string {
	rows := f.Rows()
	stripped := make([]string, len(rows))
	for i, row := range rows {
		stripped[i] = strings.Trim(row, " │")
	}
	return flatten(strings.Join(stripped, " "))
}

// stubSawMessage reports whether any request the stub answered carried want in one of its messages —
// how a claim about what the MODEL was told is made, since the model is the stub.
func stubSawMessage(stub *stubllm.Server, want string) bool {
	for _, req := range stub.Requests() {
		for _, msg := range req.Messages {
			if strings.Contains(msg.Content, want) {
				return true
			}
		}
	}
	return false
}

// paneTrace is the pty run's --tui-trace file with its escape sequences taken out, so a count of
// the pane's own label counts panes rather than the styling around them.
func paneTrace(t *testing.T, sess *ptySession) string {
	t.Helper()

	data, err := os.ReadFile(sess.trace)
	if err != nil {
		t.Fatalf("read the trace file: %v", err)
	}
	return ansi.Strip(string(data))
}
