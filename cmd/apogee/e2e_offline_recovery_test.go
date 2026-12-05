package main

// The driven half of offline recovery (ADR 0024 D7, as the offline-recovery plan amends it): a
// session whose server is down when it starts says so, and once the server is back on the same
// address a typed message's ⏎ checks it at once and sends — without waiting out a beat.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/tuitest"
)

const (
	// offlineRecoveryPrompt is the message typed while the server is down and sent once it is back.
	offlineRecoveryPrompt = "are you back?"
	// offlineRecoveryAnswer is the returned server's reply: on screen, it proves the send went.
	offlineRecoveryAnswer = "back and answering"
)

// offlineRecoveryBeat is the heartbeat the session runs on: an hour, stated rather than budgeted, so
// no tick of the chain can fall inside the test's waits — only the check ⏎ asks for can explain a
// recovery. A stated cadence wins online and offline alike (tui.Options.BeatInterval).
var offlineRecoveryBeat = testtime.Fixed(time.Hour)

// offlineRecoveryWait bounds each wait for the recovery to show: generous for a slow box, and
// checked at the test's start to sit well under offlineRecoveryBeat whatever the time scale.
var offlineRecoveryWait = testtime.Budget(60 * time.Second)

// TestE2EOfflineRecoverySendsOnEnter: a session started against a server that is not running is
// marked offline at once; the server then comes up on that same address, and ⏎ on a typed message
// checks it there and then — one `checking <endpoint>…` note — and sends the message, whose reply
// renders long before the session's hour-long beat could have noticed the server back.
//
// Not t.Parallel: the address is reserved and released before the server binds it, and a parallel
// test's listener on an ephemeral port could take it in between.
func TestE2EOfflineRecoverySendsOnEnter(t *testing.T) {
	if offlineRecoveryWait*10 > offlineRecoveryBeat {
		t.Fatalf("the recovery wait (%s) is not well under the stated beat (%s): a tick of the chain "+
			"could explain the recovery instead of the check ⏎ asks for", offlineRecoveryWait, offlineRecoveryBeat)
	}

	addr := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	endpoint := "http://" + addr
	script := stubllm.Script{Model: "recovery-model", Turns: []stubllm.Turn{{Text: offlineRecoveryAnswer}}}
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOnBeating(t, drv, nil, upstreamHome(t, endpoint, script.Model), "", offlineRecoveryBeat)

	awaitNotice(t, drv, "server offline")

	stub, err := stubllm.Serve(context.Background(), addr, script)
	if err != nil {
		t.Fatalf("bring the server up on %s: %v", addr, err)
	}
	t.Cleanup(stub.Close)

	submit(drv, offlineRecoveryPrompt)

	awaitNotice(t, drv, "checking "+endpoint, tuitest.Within(offlineRecoveryWait))
	awaitNotice(t, drv, offlineRecoveryAnswer, tuitest.Within(offlineRecoveryWait))
	if !slices.ContainsFunc(stub.Requests(), func(r stubllm.Request) bool {
		return strings.Contains(string(r.Body), offlineRecoveryPrompt)
	}) {
		t.Errorf("the returned server never saw the typed message; it saw %d requests", len(stub.Requests()))
	}
	if strings.Contains(flatten(drv.Frame().String()), "cannot send") {
		t.Errorf("the frame carries a send refusal although the check found the server back:\n%s", drv.Frame())
	}
	if err := sess.Quit(); err != nil {
		t.Fatalf("the recovered session returned %v; want a clean quit", err)
	}
}
