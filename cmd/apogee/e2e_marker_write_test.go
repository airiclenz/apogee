package main

// The write-side half of output redaction, end to end (adr-0076-amend-1210): a model that read a
// file holding a configured secret saw "[redacted]" in its place, and write_file refuses to put that
// marker back over the real value. The check lives in the tools, which read the secret value set
// through the Config.SecretValues feed; the TUI's tools are the registry the composition root builds
// (registryWithMCP), so a driven run is the only place that shows the root seeded a feed and the
// session's Agent bound it (issue composition-secret-feed-unseeded).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tuitest"
)

const (
	// markerWritePrompt is the prompt testdata/stubllm/marker-write.yaml answers with its write_file
	// call, and markerWriteWrapUp the line it closes the exchange with once the result is back.
	markerWritePrompt = "Write the redacted env file back."
	markerWriteWrapUp = "The marker write came back."

	// markerWriteSecret is the session's bound API key — a configured secret the engine's set holds
	// (8 characters or more) — and the value the workspace's `.env` carries. It is made up.
	markerWriteSecret = "sk-marker-guard-7f3a91"

	// markerWriteRefused is a phrase of the refusal write_file answers with (markerWriteRefusal).
	markerWriteRefused = "the marker that stands in for a configured secret this file holds"
)

// TestE2EMarkerWriteOverASecretIsRefused drives a write_file that would put "[redacted]" over the
// bound API key in the workspace's `.env`, under --mode allow-edits, where a write in the workspace
// runs with nobody asked. The tool answers the model with the refusal, and the file keeps its bytes.
func TestE2EMarkerWriteOverASecretIsRefused(t *testing.T) {
	ws := e2eWorkspace(t)
	envLine := "API_KEY=" + markerWriteSecret + "\n"
	envPath := filepath.Join(ws, ".env")
	if err := os.WriteFile(envPath, []byte(envLine), 0o600); err != nil {
		t.Fatalf("seed .env: %v", err)
	}
	// The stub demands the key, so every request the run sent carried it: the value the marker
	// would replace is the key the session is bound to, not merely a string the home mentions.
	stub := stubllm.New(t, loadScript(t, "marker-write"), stubllm.WithAPIKey(markerWriteSecret))
	home := markerWriteHome(t, stub)
	drv := tuitest.NewDriver(t, tuitest.Size{W: 140, H: 30})
	sess := launchTUIOn(t, drv, stub, home, ws, "--mode", "allow-edits")

	submit(drv, markerWritePrompt)
	drv.WaitText(markerWriteWrapUp)

	results := toolResults(stub)
	if len(results) != 1 {
		t.Fatalf("the run produced %d tool results; want the one write_file result:\n%s",
			len(results), strings.Join(results, "\n---\n"))
	}
	if !strings.Contains(results[0], markerWriteRefused) {
		t.Errorf("write_file answered %q; want the marker-write refusal (%q)", results[0], markerWriteRefused)
	}
	got, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read .env back: %v", err)
	}
	if string(got) != envLine {
		t.Errorf(".env holds %q after the refused write; want it byte-identical (%q)", got, envLine)
	}

	if err := sess.Quit(); err != nil {
		t.Fatalf("the run returned %v; want a clean quit", err)
	}
}

// markerWriteHome is upstreamHome with the entry's key spelled as a plaintext `api-key:` beside
// `plaintext-key-ok: true`, so the ADR 0047 migration offer stays quiet, and the side panel off.
func markerWriteHome(t *testing.T, stub *stubllm.Server) string {
	t.Helper()

	config := "servers:\n  - name: probe-target\n    endpoint: " + stub.URL + "\n" +
		"    model: " + stub.Model + "\n" +
		"    api-key: " + markerWriteSecret + "\n    plaintext-key-ok: true\n" +
		"server: probe-target\n" + sidePanelOffConfig
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(config), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	return dir
}
