package main

// The driven half of the Sub-agent server's notice debounce (delegationNoticeDebounce): while the
// session's own server is offline the session beats every heartbeat.OfflineInterval, and a send
// refused offline beats at once, so the Sub-agent server's beat — which rides the session's — comes
// far faster than heartbeat.Interval. The "unavailable" notice is debounced in TIME, so that faster
// cadence must not bring it forward.

import (
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tuitest"
)

// delegationOfflineDebounce is the notice debounce the run below states (rootDeps): two and a half
// offline beats, so a debounce counted in beats — two or three failed landings at the offline
// cadence — would speak well inside it, while a debounce counted in time cannot.
var delegationOfflineDebounce = testtime.Fixed(heartbeat.OfflineInterval * 5 / 2)

// delegationOfflinePrompt is the message typed while the session's server is down: refused, and
// the refusal is what adds a beat on top of the offline cadence.
const delegationOfflinePrompt = "anyone there?"

// TestE2EDelegationNoticeWaitsItsDebounceWhileTheSessionIsOffline: a session whose own server is
// offline, and whose Sub-agent server answers and is routed to, loses that Sub-agent server. The
// "unavailable" notice does not appear before the debounce has run out, measured from the moment the
// server went away — although the offline cadence and a refused send beat it several times in that
// window — and it does appear once the debounce is over: within the debounce, plus one offline beat
// for the first failed landing and one for the landing that speaks, plus the kit's default for the
// paint that follows.
//
// The session's server is seatUnreachable rather than a released port, so the test can keep
// t.Parallel: nothing a parallel test binds can answer on port 1. No beat is stated, so the real
// offline cadence runs.
func TestE2EDelegationNoticeWaitsItsDebounceWhileTheSessionIsOffline(t *testing.T) {
	t.Parallel()

	target := stubllm.New(t, loadScript(t, "seat-target"))
	home := seatHomeOn(t, seatChoiceFixed, seatUnreachable, "offline-session-model", target.URL, target.Model)
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOnWith(t, drv, nil, home, "", rootDeps{delegationNoticeDebounce: delegationOfflineDebounce})

	awaitNotice(t, drv, "server offline")
	awaitNotice(t, drv, "sub-agents: routing to "+seatTargetServer)

	// The window opens BEFORE the close, so every failed landing — the first of the run included —
	// is measured from no earlier than this instant, and a notice seen inside it is early however
	// the beats fall.
	unavailable := flatten("sub-agents: " + seatTargetServer + " unavailable — delegations run on the session server")
	debounced := testtime.Expiry(delegationOfflineDebounce)
	target.Close()
	submit(drv, delegationOfflinePrompt)

	for !debounced() {
		// The frame is read BEFORE the window is asked about: a notice on a frame read while the
		// window was still open was painted inside it.
		shown := strings.Contains(flatten(drv.Frame().String()), unavailable)
		if shown && !debounced() {
			t.Fatalf("the Sub-agent server was said to be unavailable before the %s notice debounce ran out:\n%s",
				delegationOfflineDebounce, drv.Frame())
		}
		time.Sleep(testtime.Fixed(50 * time.Millisecond))
	}

	// The debounce has run out, so what is left of the bound is the two offline beats and the paint.
	drv.WaitFor(func() bool { return strings.Contains(flatten(drv.Frame().String()), unavailable) },
		tuitest.Within(testtime.Fixed(2*heartbeat.OfflineInterval)+tuitest.DefaultTimeout),
		tuitest.Awaiting("the notice that "+seatTargetServer+" is unavailable"))

	if err := sess.Quit(); err != nil {
		t.Fatalf("the offline session returned %v; want a clean quit", err)
	}
}
