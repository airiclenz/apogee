package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/skills"
)

// A Firing whose roster the composition root assembles (`sub-agents-context: on`) hands its engine
// a registry built from a Config that carries a FRESH secret value feed, which the run's Agent binds:
// so write_file in that registry — the one `apogee headless` and the daemon run — refuses to put
// "[redacted]" over the bound API key in a file (adr-0076-amend-1210, issue
// composition-secret-feed-unseeded). Two Firings never share a feed, and `apogee probe context`,
// which builds several Agents from one Config, gets none from the composer.
func TestFiringConfigSeedsAFreshSecretFeedForItsTools(t *testing.T) {
	t.Parallel()

	const key = "sk-firing-marker-4c21"
	entry := config.ServerEntry{Name: "box", Endpoint: "http://box.example/v1"}
	opts := config.Options{SubAgentsContext: true, Servers: []config.ServerEntry{entry}}
	compose := func(roots stateRoots, recordID string) apogee.Config {
		t.Helper()
		cfg, _, _, err := firingConfig(context.Background(), firingInputs{
			opts:     opts,
			entry:    entry,
			apiKey:   key,
			roots:    roots,
			confiner: fenceableHost,
			mode:     domain.ModeAuto,
			skills:   skills.NewProvider(skills.Sources{Home: roots.config, Workspace: roots.workspace}),
			beat:     firingBeat,
			recordID: recordID,
		})
		if err != nil {
			t.Fatalf("firingConfig: %v", err)
		}
		if cfg.Tools == nil {
			t.Fatal("firingConfig built no registry under sub-agents-context: on; the test proves nothing")
		}
		if cfg.SecretValues == nil {
			t.Fatal("firingConfig left Config.SecretValues nil; the registry's writers check nothing")
		}
		return cfg
	}

	roots := firingRoots(t)
	cfg := compose(roots, "2026-12-11T09-00-00-firing")
	other := compose(firingRoots(t), "2026-12-11T09-00-01-firing")
	if other.SecretValues == cfg.SecretValues {
		t.Fatal("two Firings share one secret value feed; the later Agent would bind over the earlier")
	}

	// The run's Agent binds the feed; a second Agent built from the OTHER Firing's Config must not
	// take this one over. run.Once supplies the sink and the Approver in a real run; here they are
	// the probe's stand-ins, since nothing below emits or asks.
	for _, c := range []*apogee.Config{&cfg, &other} {
		c.Events, c.Approver = discardEvents{}, denyApprover{}
	}
	a, err := apogee.New(cfg)
	if err != nil {
		t.Fatalf("construct the Firing's Agent: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	b, err := apogee.New(other)
	if err != nil {
		t.Fatalf("construct the other Firing's Agent: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })

	envLine := "API_KEY=" + key + "\n"
	envPath := filepath.Join(roots.workspace, ".env")
	if err := os.WriteFile(envPath, []byte(envLine), 0o600); err != nil {
		t.Fatalf("seed .env: %v", err)
	}
	writeFile, ok := cfg.Tools.Lookup("write_file")
	if !ok {
		t.Fatal("the Firing's registry holds no write_file")
	}
	res, err := writeFile.Execute(context.Background(), domain.ToolCall{
		ID:        "marker-write",
		Tool:      "write_file",
		Arguments: json.RawMessage(`{"path":".env","content":"API_KEY=[redacted]\n"}`),
	})
	if err != nil {
		t.Fatalf("write_file: %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, markerWriteRefused) {
		t.Errorf("write_file answered %q (error %v); want the marker-write refusal", res.Content, res.IsError)
	}
	if got, err := os.ReadFile(envPath); err != nil || string(got) != envLine {
		t.Errorf(".env holds %q (read error %v) after the refused write; want %q", got, err, envLine)
	}

	// The probe composes from the server-bound half alone and builds several Agents from the result,
	// so the composer seeds it no feed: each of its Agents then makes its own.
	probe, err := probeContextConfig(config.Options{
		SubAgentsContext: true,
		StartupEntry:     config.ServerEntry{Endpoint: entry.Endpoint, Model: "box-model", APIKey: key},
	}, firingRoots(t), domain.ModeAllowEdits, probeContextOverlay{})
	if err != nil {
		t.Fatalf("probeContextConfig: %v", err)
	}
	if probe.SecretValues != nil {
		t.Error("probeContextConfig seeded a secret value feed; its Agents would share it")
	}
}
