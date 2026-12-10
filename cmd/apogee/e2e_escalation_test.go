package main

// Escalation, end to end (ADR 0113): in Auto with workspace confinement on, the model may ask to
// run one `terminal` call outside the box by sending `unconfined: true` and a `justification`. The
// engine turns that call into an ordinary Approval gate; a driven run through the composition root
// is the only place the offered schema, the gate, the pane, the session yes, the Allow rules and
// the real backend all meet.
//
// Every journey launches under installFenceableConfiner, so the session really is confined Auto
// with a backend that can fence — the one cell where escalation is offered. Where the host has a
// real box, the marker the call writes beside the workspace is the proof it ran unconfined; where
// the stand-in confines nothing, that check is logged and skipped.

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

// The prompts testdata/stubllm/escalation.yaml answers, the wrap-ups it closes each exchange with,
// and what the pane and the model are expected to read.
const (
	escalationPrompt      = "Touch the marker outside the workspace."
	escalationAgainPrompt = "Touch the marker again."

	escalationRanWrapUp    = "The escalated command ran."
	escalationDeniedWrapUp = "The escalation was refused."

	// escalationReason is the gate's reason as the pane paints it (internal/agent resolution.go,
	// escalationGateReason).
	escalationReason = "Reason: the model asks to run this command outside workspace confinement"
	// escalationJustification is the first call's justification, which the pane shows among the
	// call's arguments.
	escalationJustification = "the marker sits beside the workspace, outside the box"

	// escalationMarkerName is the file the scripted command creates in the workspace's PARENT
	// directory — outside every confined box.
	escalationMarkerName = "escalation-marker"

	// escalationAllowRule is the Allow rule that covers the POSIX fixture's `touch` line.
	escalationAllowRule = "allow:\n  terminal:\n    - touch\n"

	// escalationDenial is how a denied call reaches the model.
	escalationDenial = "tool call denied by approver"
)

// TestE2EEscalationPaneAllowRunsTheCallUnconfined: the escalated call raises an ordinary pane that
// names the escalation reason and shows the model's justification; `a` runs it, and on a host with
// a real box the marker it wrote outside the workspace proves it ran unconfined.
func TestE2EEscalationPaneAllowRunsTheCallUnconfined(t *testing.T) {
	t.Parallel()

	deps, realBox := installFenceableConfiner(t)
	ws := e2eWorkspace(t)
	stub := stubllm.New(t, loadScript(t, hostShellFixture("escalation")))
	drv := tuitest.NewDriver(t, tuitest.Size{W: 140, H: 30})
	sess := launchTUIInWith(t, drv, stub, ws, sidePanelOffConfig, deps, "--mode", "auto")

	submit(drv, escalationPrompt)
	pane := awaitApprovalPane(drv)
	if flat := paneText(pane); !strings.Contains(flat, escalationReason) {
		t.Errorf("the escalation pane does not read %q:\n%s", escalationReason, pane)
	}
	if flat := paneText(pane); !strings.Contains(flat, escalationJustification) {
		t.Errorf("the escalation pane does not show the justification %q:\n%s", escalationJustification, pane)
	}

	decide(drv, "a")
	drv.WaitText(escalationRanWrapUp)

	assertEscalationRan(t, stub)
	assertMarkerWrittenOutsideTheBox(t, ws, realBox)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EEscalationPaneDenyDoesNotRunTheCall: `d` on the escalation pane answers the model with a
// denial, and the command never runs — no marker appears beside the workspace.
func TestE2EEscalationPaneDenyDoesNotRunTheCall(t *testing.T) {
	t.Parallel()

	deps, _ := installFenceableConfiner(t)
	ws := e2eWorkspace(t)
	stub := stubllm.New(t, loadScript(t, hostShellFixture("escalation")))
	drv := tuitest.NewDriver(t, tuitest.Size{W: 140, H: 30})
	sess := launchTUIInWith(t, drv, stub, ws, sidePanelOffConfig, deps, "--mode", "auto")

	submit(drv, escalationPrompt)
	awaitApprovalPane(drv)
	decide(drv, "d")
	drv.WaitText(escalationDeniedWrapUp)

	if !stubSawMessage(stub, escalationDenial) {
		t.Errorf("the model was never told the escalation was denied")
	}
	marker := filepath.Join(filepath.Dir(ws), escalationMarkerName)
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the denied call left %s behind (stat err %v); a deny must not run it", marker, err)
	}

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EEscalationSessionYesAnswersTheSameCallWithANewJustification: `s` on the first escalation
// pane remembers the call for the session, keyed without its justification, so the same command
// sent again with a different justification runs with no pane at all.
func TestE2EEscalationSessionYesAnswersTheSameCallWithANewJustification(t *testing.T) {
	t.Parallel()

	deps, realBox := installFenceableConfiner(t)
	ws := e2eWorkspace(t)
	stub := stubllm.New(t, loadScript(t, hostShellFixture("escalation")))
	drv := tuitest.NewDriver(t, tuitest.Size{W: 140, H: 30})
	sess := launchTUIInWith(t, drv, stub, ws, sidePanelOffConfig, deps, "--mode", "auto")
	panes := watchApprovalPanes(t, drv)

	submit(drv, escalationPrompt)
	awaitApprovalPane(drv)
	decide(drv, "s")
	drv.WaitText(escalationRanWrapUp)
	assertMarkerWrittenOutsideTheBox(t, ws, realBox)

	// Take the marker away, so the second call's own write is what brings it back.
	marker := filepath.Join(filepath.Dir(ws), escalationMarkerName)
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("remove the first call's marker: %v", err)
	}

	// The wrap-up arriving twice is the claim: a second pane would have held the call — and the
	// whole run — until somebody answered it, and nobody here does.
	submit(drv, escalationAgainPrompt)
	drv.WaitFor(func() bool { return len(toolResults(stub)) == 2 },
		tuitest.Awaiting("the second escalated call to come back"))
	drv.WaitQuiet(settled)

	if n := panes(); n != 1 {
		t.Errorf("the run raised %d approval pane(s); want 1 — the session yes answers the second call", n)
	}
	assertEscalationRan(t, stub)
	assertMarkerWrittenOutsideTheBox(t, ws, realBox)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// TestE2EEscalationAllowRuleAnswersWithoutAPane: an Allow rule in the global config that covers the
// command answers the escalation gate, so no pane appears and the call runs.
//
// POSIX only: on Windows `terminal` hands its line to cmd.exe, which no Allow rule matches
// (internal/security AllowSite.IsPOSIXShell).
func TestE2EEscalationAllowRuleAnswersWithoutAPane(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("windows: a cmd.exe line never matches an Allow rule (AllowSite.IsPOSIXShell)")
	}

	deps, realBox := installFenceableConfiner(t)
	ws := e2eWorkspace(t)
	stub := stubllm.New(t, loadScript(t, "escalation"))
	drv := tuitest.NewDriver(t, tuitest.Size{W: 140, H: 30})
	sess := launchTUIInWith(t, drv, stub, ws, sidePanelOffConfig+escalationAllowRule, deps, "--mode", "auto")
	panes := watchApprovalPanes(t, drv)

	// The wrap-up arriving is the claim: a pane would have held the call until somebody answered.
	submit(drv, escalationPrompt)
	drv.WaitText(escalationRanWrapUp)
	drv.WaitQuiet(settled)

	if n := panes(); n != 0 {
		t.Errorf("the run raised %d approval pane(s); want none — the Allow rule answers the gate", n)
	}
	assertEscalationRan(t, stub)
	assertMarkerWrittenOutsideTheBox(t, ws, realBox)

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// assertEscalationRan requires every terminal result the model was sent to read as a call that
// ran: neither a denial nor a write the box refused.
func assertEscalationRan(t *testing.T, stub *stubllm.Server) {
	t.Helper()

	results := toolResults(stub)
	if len(results) == 0 {
		t.Fatalf("the model was sent no tool result")
	}
	for i, result := range results {
		for _, refusal := range []string{escalationDenial, "Operation not permitted", "Permission denied", "Access is denied"} {
			if strings.Contains(result, refusal) {
				t.Errorf("tool result %d reads %q; want the escalated call to have run:\n%s", i+1, refusal, result)
			}
		}
	}
}

// assertMarkerWrittenOutsideTheBox requires the marker the escalated call writes in the
// workspace's parent directory. It means something only where a real box confines the session —
// there, a confined call could not have written it — so on the fenceableHost stand-in, which
// confines nothing, the check is logged and skipped.
func assertMarkerWrittenOutsideTheBox(t *testing.T, ws string, realBox bool) {
	t.Helper()

	if !realBox {
		t.Logf("the box was fenceableHost, which confines nothing: the outside-the-box marker " +
			"check is skipped — it means something only where a real box could have refused the write")
		return
	}
	marker := filepath.Join(filepath.Dir(ws), escalationMarkerName)
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the escalated call left no marker at %s outside the box: %v", marker, err)
	}
}
