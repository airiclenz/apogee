package main

// The driven half of offline recovery (ADR 0024 D7, as the offline-recovery plan amends it): a
// session whose server is down when it starts says so, and once the server is back on the same
// address a typed message's ⏎ checks it at once and sends — without waiting out a beat. Its loading counterpart: a server
// still loading its model is shown as loading, not offline, and a message typed then is held until
// a beat finds the load finished.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/notice"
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

const (
	// loadingPrompt is the message typed while the server is still loading its model.
	loadingPrompt = "is the model up yet?"
	// loadingAnswer is the loaded server's reply: on screen, it proves the held send went.
	loadingAnswer = "loaded and answering"
	// loadingModelBody is what llama-server answers GET /v1/models with while its model is still
	// loading: a 503 whose error names the load. It is retyped here because provider's own copy is
	// an unexported test constant.
	loadingModelBody = `{"error":{"code":503,"message":"Loading model","type":"unavailable_error"}}`
)

// loadingHoldWait bounds each wait of the loading test: generous for a slow box, and checked at the
// test's start to sit well over the loading cadence (heartbeat.OfflineInterval), so a wait covers
// the beat it waits for whatever the time scale.
var loadingHoldWait = testtime.Budget(60 * time.Second)

// TestE2ELoadingServerHoldsSend: a session started against a server still loading its model shows
// it as loading — `loading` on the footer and the loading notice in the transcript, never offline
// — and a message typed then is held rather than refused. The server then finishes its load on the
// same address, and the next beat sends the held message, whose reply renders with no refusal line.
//
// The session states no beat, so it runs on the cadence a loading server gets
// (heartbeat.OfflineInterval): the held send goes out on that beat, not on a check ⏎ asks for.
//
// Not t.Parallel: the address is released by the loading server and taken again by the loaded one,
// and a parallel test's listener on an ephemeral port could take it in between.
func TestE2ELoadingServerHoldsSend(t *testing.T) {
	if loadingHoldWait < 3*heartbeat.OfflineInterval {
		t.Fatalf("the wait (%s) is not well over the loading cadence (%s): the beat that finds the "+
			"server up could land after the wait gives up", loadingHoldWait, heartbeat.OfflineInterval)
	}

	addr := fmt.Sprintf("127.0.0.1:%d", freePort(t))
	endpoint := "http://" + addr
	const model = "loading-model"
	loading, err := stubllm.Serve(context.Background(), addr, stubllm.Script{
		Model:     model,
		Discovery: stubllm.Discovery{Status: http.StatusServiceUnavailable, Body: loadingModelBody},
	})
	if err != nil {
		t.Fatalf("bring the loading server up on %s: %v", addr, err)
	}
	t.Cleanup(loading.Close)

	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, nil, upstreamHome(t, endpoint, model), "")

	awaitNotice(t, drv, notice.ServerLoading(endpoint), tuitest.Within(loadingHoldWait))
	drv.WaitFor(func() bool { return strings.Contains(footerRow(t, drv.Frame()), "loading") },
		tuitest.Within(loadingHoldWait), tuitest.Awaiting("`loading` on the footer"))
	if footer := footerRow(t, drv.Frame()); strings.Contains(footer, "offline") {
		t.Errorf("the footer says offline for a server that is loading its model: %q", footer)
	}

	// The hold: ⏎ checks the server at once, the check finds it still loading, and nothing is sent.
	probed := len(loading.Probes())
	submit(drv, loadingPrompt)
	awaitNotice(t, drv, "checking "+endpoint, tuitest.Within(loadingHoldWait))
	drv.WaitFor(func() bool { return len(loading.Probes()) > probed },
		tuitest.Within(loadingHoldWait), tuitest.Awaiting("the check's probe of the loading server"))
	if reqs := loading.Requests(); len(reqs) != 0 {
		t.Fatalf("the loading server was sent %d chat requests; a loading server must hold the send", len(reqs))
	}

	// The load finishes: the same address now serves, and the next beat — a whole cadence after the
	// check landed — finds it up and sends the held message.
	loading.Close()
	stub, err := stubllm.Serve(context.Background(), addr,
		stubllm.Script{Model: model, Turns: []stubllm.Turn{{Text: loadingAnswer}}})
	if err != nil {
		t.Fatalf("bring the loaded server up on %s: %v", addr, err)
	}
	t.Cleanup(stub.Close)

	awaitNotice(t, drv, loadingAnswer, tuitest.Within(loadingHoldWait))
	if !slices.ContainsFunc(stub.Requests(), func(r stubllm.Request) bool {
		return strings.Contains(string(r.Body), loadingPrompt)
	}) {
		t.Errorf("the loaded server never saw the held message; it saw %d requests", len(stub.Requests()))
	}
	frame := flatten(drv.Frame().String())
	for _, refusal := range []string{"cannot send", "server offline"} {
		if strings.Contains(frame, refusal) {
			t.Errorf("the frame carries %q although the held message went out once the load finished:\n%s",
				refusal, drv.Frame())
		}
	}
	if err := sess.Quit(); err != nil {
		t.Fatalf("the session returned %v; want a clean quit", err)
	}
}
