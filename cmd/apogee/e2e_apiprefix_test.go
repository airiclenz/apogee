package main

// The end-to-end proof of `api-prefix:` on a server entry: a server whose standard API has no `/v1`
// (GitHub Copilot serves `/chat/completions` and `/models` at its root) is named with
// `api-prefix: /`, and a driven session on it is online, runs a Turn with a tool call to its
// answer, and never dials a path the server does not serve. The stub serves ONLY the unprefixed
// routes, so a `/v1/…` dial anywhere in the run — discovery, the heartbeat, the Turn, the session
// title — lands in its stray log.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

// apiPrefixModelsPath is the models path a server with no API prefix is probed on.
const apiPrefixModelsPath = "/models"

// apiPrefixHome writes an apogee home whose one server entry names api-prefix. It is spelled out
// here rather than taken from [e2eHome] for [wireHome]'s reason: `api-prefix:` sits INSIDE the
// `servers:` entry and no line appended afterwards can reach in there.
func apiPrefixHome(t *testing.T, stub *stubllm.Server, prefix string) string {
	t.Helper()

	entry := "servers:\n  - name: stub\n    endpoint: " + stub.URL + "\n    model: " + stub.Model +
		"\n    api-prefix: " + prefix + "\n"
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(entry+"server: stub\n"), 0o600); err != nil {
		t.Fatalf("write the api-prefix home's config: %v", err)
	}
	return home
}

// TestE2EAPIPrefixUnprefixedServerRunsATurn drives a session on an `api-prefix: /` entry over a stub
// serving only unprefixed routes: the server is read online (a GET /models reached it, and neither
// the footer nor the transcript says offline), the smoke script's tool call runs to its answer, and
// the stub's stray log stays empty.
func TestE2EAPIPrefixUnprefixedServerRunsATurn(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, loadScript(t, "smoke"), stubllm.WithAPIPrefix("/"))
	drv := tuitest.NewDriver(t, e2eSize)
	sess := launchTUIOn(t, drv, stub, apiPrefixHome(t, stub, "/"), "")

	// Online: the server was read on its unprefixed models path, and nothing on screen says the
	// session could not reach it.
	drv.WaitText("Send a message")
	drv.WaitFor(func() bool { return probedOn(stub, apiPrefixModelsPath) },
		tuitest.Awaiting("a GET "+apiPrefixModelsPath+" to reach the stub"))
	assertOnline(t, drv.Frame())

	// The Turn: the prompt, the model's list_dir call, the tool's result and the answer.
	submit(drv, "What files are in this workspace?")
	drv.WaitText("The workspace holds one file")
	drv.WaitText(smokeListFolded)
	waitForCommittedReply(t, sess, "The workspace holds one file")
	assertOnline(t, drv.Frame())

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
	if len(stub.Requests()) == 0 {
		t.Error("the stub answered no chat request; the Turn never reached POST /chat/completions")
	}
	if strays := stub.Strays(); len(strays) != 0 {
		t.Errorf("strays = %+v; the run dialled a path a server with no /v1 does not serve", strays)
	}
}

// probedOn reports whether the stub's discovery log holds a probe of path.
func probedOn(stub *stubllm.Server, path string) bool {
	for _, p := range stub.Probes() {
		if p.Path == path {
			return true
		}
	}
	return false
}

// assertOnline fails the test when the frame shows the session offline: the footer's offline label
// or the heartbeat's offline note in the transcript.
func assertOnline(t *testing.T, frame tuitest.Frame) {
	t.Helper()

	if footer := footerRow(t, frame); strings.Contains(footer, "offline") {
		t.Errorf("the footer reads offline: %q", footer)
	}
	if text := flatten(frame.String()); strings.Contains(text, "server offline") {
		t.Errorf("the transcript notes the server offline:\n%s", text)
	}
}
