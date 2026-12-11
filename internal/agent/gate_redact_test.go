package agent

// Output redaction on the gate stage (adr-0076-amend-1210): a `gate:` reaction's reason and the
// error text of one that did not answer carry "[redacted]" for a configured secret wherever a
// reader meets them — the Approval prompt, the booked firing's Detail and the operator's report
// line — while the verdict line is read as written. Each test binds the secret as the Agent's own
// API key, the one source of the secret value set no environment variable needs.

import (
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
)

// gateRedactSecret is the bound API key every gate here echoes.
const gateRedactSecret = "sk-redact-gate-0001"

// gateRedactAgent is gateAgent with the secret bound as the Agent's API key, and the lines its
// reporter received.
func gateRedactAgent(
	t *testing.T,
	sink *recordingSink,
	approver domain.Approver,
	gate domain.Reaction,
) (*Agent, *[]string) {
	t.Helper()

	cfg := gateConfig(t, sink, approver, nil, gate)
	cfg.APIKey = gateRedactSecret
	a, err := newAgent(cfg, echoResponder(t, "unused"))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	reported := []string{}
	a.cfg.Report = func(msg string) { reported = append(reported, msg) }
	return a, &reported
}

// assertGateRedacted fails when text still holds the secret, any prefix of it four runes or
// longer, or lacks the marker where the secret stood.
func assertGateRedacted(t *testing.T, where, text string) {
	t.Helper()
	if strings.Contains(text, gateRedactSecret[:4]) {
		t.Errorf("%s holds the secret or a prefix of it: %q", where, text)
	}
	if !strings.Contains(text, "[redacted]") {
		t.Errorf("%s = %q, want the marker where the secret stood", where, text)
	}
}

// A gate whose reason echoes a secret — a script quoting the `.env` write it was handed, say —
// puts "[redacted]" in the Approval prompt and in the firing's Detail; the verdict still reads.
func TestGateRedactsASecretFromItsReason(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()

	sink := &recordingSink{}
	approver := &gateApprover{decision: domain.ApprovalAllow}
	a, _ := gateRedactAgent(t, sink, approver,
		userGate("warden", "/bin/sh", "-c", `printf 'ask\nwrites key %s\n' "$0"`, gateRedactSecret))

	prepareAndRun(a, readCallOnly())

	if len(approver.requests) != 1 {
		t.Fatalf("the Approver was consulted %d times, want 1 — the ask verdict was not read", len(approver.requests))
	}
	if want := "reaction warden asks: writes key [redacted]"; approver.requests[0].Reason != want {
		t.Errorf("Approval reason = %q, want %q", approver.requests[0].Reason, want)
	}
	booked := gateFirings(sink, "warden")
	if len(booked) != 1 || booked[0].Action != "ask" {
		t.Fatalf("firings = %+v, want one ask", booked)
	}
	assertGateRedacted(t, "the ask firing's Detail", booked[0].Detail)
}

// A gate that fails with the secret on its stderr asks with "[redacted]" in the reason it names,
// and the failure's report line and "failed" Detail carry the marker too.
func TestGateFailureRedactsASecretFromEveryText(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()

	sink := &recordingSink{}
	approver := &gateApprover{decision: domain.ApprovalDeny}
	a, reported := gateRedactAgent(t, sink, approver,
		userGate("warden", "/bin/sh", "-c", `echo "token $0 rejected" >&2; exit 3`, gateRedactSecret))

	prepareAndRun(a, readCallOnly())

	if len(approver.requests) != 1 {
		t.Fatalf("the Approver was consulted %d times, want 1", len(approver.requests))
	}
	assertGateRedacted(t, "the Approval reason", approver.requests[0].Reason)
	if len(*reported) != 1 {
		t.Fatalf("reporter lines = %q, want one sync-lane failure line", *reported)
	}
	assertGateRedacted(t, "the report line", (*reported)[0])
	booked := gateFirings(sink, "warden")
	if len(booked) != 2 || booked[0].Action != actionFailed || booked[1].Action != "ask" {
		t.Fatalf("firings = %+v, want the failure booked then the ask", booked)
	}
	assertGateRedacted(t, "the failed firing's Detail", booked[0].Detail)
	assertGateRedacted(t, "the ask firing's Detail", booked[1].Detail)
}

// A secret straddling the reason clamp's cut (gateReasonRunes) leaves no prefix behind: the text is
// redacted before it is clamped, both for a reason a gate gave and for the error text of one that
// did not answer.
func TestGateRedactsASecretStraddlingTheClamp(t *testing.T) {
	skipWithoutPOSIXShell(t)
	t.Parallel()

	// The reason's own padding puts the secret across rune 240 of the clamped reason; the error
	// text is longer by its "did not answer (… " wrapper, so the padding there is shorter.
	reasonPad := strings.Repeat("x", gateReasonRunes-10)
	cases := []struct {
		name string
		argv []string
	}{
		{"a gate's reason", []string{"/bin/sh", "-c", `printf 'ask\n%s %s\n' "$0" "$1"`, reasonPad, gateRedactSecret}},
		{"a failed gate's error", []string{"/bin/sh", "-c", `printf '%s\n' "$0$1"`, strings.Repeat("y", gateReasonRunes-40), gateRedactSecret}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sink := &recordingSink{}
			approver := &gateApprover{decision: domain.ApprovalDeny}
			a, _ := gateRedactAgent(t, sink, approver, userGate("warden", tc.argv...))

			prepareAndRun(a, readCallOnly())

			if len(approver.requests) != 1 {
				t.Fatalf("the Approver was consulted %d times, want 1", len(approver.requests))
			}
			for _, f := range gateFirings(sink, "warden") {
				if strings.Contains(f.Detail, gateRedactSecret[:4]) {
					t.Errorf("%s firing's Detail holds a prefix of the secret: %q", f.Action, f.Detail)
				}
			}
			if reason := approver.requests[0].Reason; strings.Contains(reason, gateRedactSecret[:4]) {
				t.Errorf("Approval reason holds a prefix of the secret: %q", reason)
			}
		})
	}
}
