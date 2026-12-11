package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/session"
	"github.com/airiclenz/apogee/internal/stubllm"
	"github.com/airiclenz/apogee/internal/tui"
)

// upstreamServer scripts a stubllm upstream that advertises a single model id on GET /v1/models —
// the one path a beat reads — and scripts no /props (a bare OpenAI-compatible server, so nothing
// overrides the advertised window) and no Turns. Two of them are how a swapped Monitor is told
// apart at the seam: the beat's ActiveModel names which server answered.
func upstreamServer(t *testing.T, modelID string, window int) *stubllm.Server {
	t.Helper()
	return stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: modelID, ContextLength: window}},
	}})
}

// serverActsOf is what the projected [tui.ServerHost] says it performs, with an unwired seam
// answering the zero value — the shape every "is it wired" assertion in this package reads now that
// the six Upstream funcs are one interface (ADR 0054).
func serverActsOf(opts tui.Options) tui.ServerActs {
	if opts.Server == nil {
		return tui.ServerActs{}
	}
	return opts.Server.Acts()
}

// The holder is what makes "the same two seams" true across a server switch: [tui.ServerHost.Beat] is
// wired to its Beat once and for the life of the session, so replacing the Monitor behind it must
// be all it takes to observe another server. The two fake servers advertise different models, so
// only the swap can explain a changed ActiveModel.
func TestUpstreamHolderBeatFollowsTheSwap(t *testing.T) {
	t.Parallel()

	first := upstreamServer(t, "model-a", 4096)
	second := upstreamServer(t, "model-b", 8192)

	holder := newUpstreamHolder()
	holder.Bind(upstreamBinding{Dial: apogee.Dial{Endpoint: first.URL, APIKey: "key-a"}, Model: "model-a"}, heartbeat.NewMonitor(first.URL, "", ""))

	if beat := holder.Beat(context.Background()); beat.State != heartbeat.Up || beat.ActiveModel != "model-a" {
		t.Fatalf("first beat = %+v; want a reachable model-a from the seeded Monitor", beat)
	}
	if got := holder.Endpoint(); got != first.URL {
		t.Errorf("Endpoint before the swap = %q; want the seeded %q", got, first.URL)
	}
	// The launch-time binding an out-of-band call (the session naming completion) would be built
	// from: the endpoint, the entry's own `model` hint, and the resolved key.
	want := upstreamBinding{Dial: apogee.Dial{Endpoint: first.URL, APIKey: "key-a"}, Model: "model-a"}
	if got := holder.Binding(); got != want {
		t.Errorf("Binding before the swap = %+v; want the seeded %+v", got, want)
	}

	holder.Swap(upstreamBinding{Dial: apogee.Dial{Endpoint: second.URL, APIKey: "key-b"}}, heartbeat.NewMonitor(second.URL, "", ""))

	if beat := holder.Beat(context.Background()); beat.State != heartbeat.Up || beat.ActiveModel != "model-b" {
		t.Errorf("beat after Swap = %+v; want a reachable model-b — the holder still observes the old server", beat)
	}
	// The endpoint moves with the Monitor, because "which server is this session on" is the question
	// a profile load asks to decide whether it has to follow the profile it just activated.
	if got := holder.Endpoint(); got != second.URL {
		t.Errorf("Endpoint after the swap = %q; want %q", got, second.URL)
	}
	// The key follows the server, and the bound model is CLEARED: a switch unbinds the model, so a
	// call built from this binding names none until the new server's first beat rebinds one — the
	// same clearing the session record's stamped model takes.
	want = upstreamBinding{Dial: apogee.Dial{Endpoint: second.URL, APIKey: "key-b"}, Model: ""}
	if got := holder.Binding(); got != want {
		t.Errorf("Binding after the swap = %+v; want %+v", got, want)
	}
	// The hint moves through the holder too (the rebind closure's line), and lands on the CURRENT
	// Monitor: a hint for a model the swapped-in server does not serve simply falls back, which is
	// the pre-existing "the pin is a hint, not a claim" posture rather than a failure.
	holder.SetModel("model-b")
	if beat := holder.Beat(context.Background()); beat.ActiveModel != "model-b" {
		t.Errorf("beat after SetModel = %+v; want model-b", beat)
	}
	// A rebind is the moment the hint and the binding become one fact, so the same call records both.
	if got := holder.Binding().Model; got != "model-b" {
		t.Errorf("bound model after SetModel = %q; want model-b — a rebind did not reach the binding", got)
	}
}

// Choice assembly is the picker's data: since ADR 0036 the `servers:` list verbatim, in file order,
// with a synthesized row prepended ONLY for the ephemeral entry a raw endpoint override builds —
// the one server this session can be on that no `servers:` entry could name.
func TestUpstreamChoicesAssembly(t *testing.T) {
	t.Parallel()

	remote := config.ServerEntry{Name: "remote", Endpoint: "http://remote:8080", APIKey: "remote-key", Model: "remote-model"}
	spare := config.ServerEntry{Name: "spare", Endpoint: "http://spare:8080"}
	// The configured entry a startup-by-name lands on: it is already a row, so nothing is added.
	laptop := config.ServerEntry{Name: "laptop", Endpoint: "http://local:1111", APIKey: "local-key", Model: "local-model"}
	// What an override run resolves to: the endpoint's host as the alias, no name in any file.
	ephemeral := config.Options{
		Endpoint:         "http://rented:8080",
		Model:            "rented-model",
		APIKey:           "rented-key",
		HostAlias:        "rented",
		StartupEphemeral: true,
	}
	ephemeralRow := config.ServerEntry{
		Name: "rented", Endpoint: "http://rented:8080", APIKey: "rented-key", Model: "rented-model",
		Ephemeral: true,
	}

	tests := []struct {
		name    string
		startup config.Options
		servers []config.ServerEntry
		want    []config.ServerEntry
	}{
		{
			name: "a configured startup synthesizes nothing — it is already a row",
			startup: config.Options{
				Endpoint:  laptop.Endpoint,
				Model:     laptop.Model,
				APIKey:    laptop.APIKey,
				HostAlias: laptop.Name,
			},
			servers: []config.ServerEntry{remote, laptop, spare},
			// File order, untouched: the startup entry is NOT hoisted to the front.
			want: []config.ServerEntry{remote, laptop, spare},
		},
		{
			name:    "an ephemeral startup is prepended, entries keep file order",
			startup: ephemeral,
			servers: []config.ServerEntry{remote, spare},
			want:    []config.ServerEntry{ephemeralRow, remote, spare},
		},
		{
			name:    "an ephemeral startup against an empty list ⇒ exactly one row",
			startup: ephemeral,
			want:    []config.ServerEntry{ephemeralRow},
		},
		{
			name: "an ephemeral endpoint a configured entry happens to share is still its own row",
			// Endpoint equality no longer decides anything: the override run is on an unnamed
			// server, and the row that says so is what makes the switch away reversible.
			startup: ephemeral,
			servers: []config.ServerEntry{{Name: "same-box", Endpoint: ephemeral.Endpoint}},
			want:    []config.ServerEntry{ephemeralRow, {Name: "same-box", Endpoint: ephemeral.Endpoint}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			opts := tt.startup
			opts.Servers = tt.servers

			got := upstreamChoices(opts)

			if len(got) != len(tt.want) {
				t.Fatalf("assembled %d choices (%+v); want %d", len(got), got, len(tt.want))
			}
			for i := range tt.want {
				// DeepEqual rather than ==: ServerEntry carries a map since it gained the
				// sub-agent posture keys, so it is no longer a comparable struct.
				if !reflect.DeepEqual(got[i], tt.want[i]) {
					t.Errorf("choice %d = %+v; want %+v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

// The renderer is handed display and identity only: the per-server key and discovery hint are what
// the SWITCH needs, so they stop at the composition root. The entry's free-text `description:` DOES
// cross, because it is display and nothing else — the words the `/sub-agents-server` pane offers a
// human choosing between boxes (ADR 0069).
func TestServerChoicesCarryNoSecrets(t *testing.T) {
	t.Parallel()

	entries := []config.ServerEntry{
		{
			Name: "workstation", Endpoint: "http://local:1111", APIKey: "local-key",
			Model: "local-model", Description: "the big box upstairs",
		},
		{Name: "remote", Endpoint: "http://remote:8080", APIKey: "remote-key", Model: "remote-model"},
	}

	got := serverChoices(entries)

	want := []tui.ServerChoice{
		{Name: "workstation", Endpoint: "http://local:1111", Description: "the big box upstairs"},
		{Name: "remote", Endpoint: "http://remote:8080"},
	}
	if len(got) != len(want) {
		t.Fatalf("projected %d choices (%+v); want %d", len(got), got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("choice %d = %+v; want %+v", i, got[i], want[i])
		}
	}
}

// findServer answers an unknown name with the candidates, because the one surface this error can
// reach is a note the user reads.
func TestFindServerUnknownNameNamesTheCandidates(t *testing.T) {
	t.Parallel()

	entries := []config.ServerEntry{{Name: "workstation", Endpoint: "http://local:1111"}, {Name: "remote", Endpoint: "http://remote:8080"}}

	if got, err := findServer(entries, "remote"); err != nil || got.Endpoint != "http://remote:8080" {
		t.Fatalf("findServer(remote) = %+v, %v; want the remote entry and no error", got, err)
	}

	_, err := findServer(entries, "nope")
	if err == nil {
		t.Fatal("findServer with an unknown name returned no error")
	}
	for _, want := range []string{`"nope"`, "workstation", "remote"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// The whole seam, end to end through runRoot: the assembled choices reach the TUI, the switch
// closure re-points the session at another server, the holder behind the unchanged Heartbeat seam
// follows it, and the session record stops claiming the old server's model — a Save landing in the
// unbound gap before the new server's first beat must not name a model this session left behind.
func TestRunRootSwitchServerRepointsTheSession(t *testing.T) {
	t.Parallel()

	first := upstreamServer(t, "model-a", 4096)
	second := upstreamServer(t, "model-b", 8192)
	configHome := t.TempDir()

	rec := &recordingLauncher{}
	opts := config.Options{
		Endpoint:      first.URL,
		Model:         "model-a",
		Mode:          "ask-before",
		HostAlias:     "workstation",
		StartupEntry:  config.ServerEntry{Name: "workstation", Endpoint: first.URL, Model: "model-a"},
		Workspace:     t.TempDir(),
		ConfigDir:     configHome,
		ContextWindow: 16384, // the global pin, which a switch must not drop
		AutoCompact:   true,
		Servers:       []config.ServerEntry{{Name: "second", Endpoint: second.URL, Model: "model-b", APIKey: "second-key"}},
		// An override run: the session starts on an endpoint no entry names, which is the one case
		// that still synthesizes a row — and the case that makes switching away reversible.
		StartupEphemeral: true,
	}

	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}
	// runRoot's teardown has closed the session host, and the Save below holds the record again and
	// opens its Event journal on it: close the host once more, before configHome's own cleanup, so
	// the journal's handle is gone when the directory is removed — Windows refuses to delete a file
	// that is still open.
	t.Cleanup(func() {
		closer, ok := rec.opts.Sessions.(interface{ Close() })
		if !ok {
			t.Errorf("tui.Options.Sessions is %T; want the session host, which closes", rec.opts.Sessions)
			return
		}
		closer.Close()
	})

	// The picker's rows: the synthesized startup row first, then the configured entry.
	wantChoices := []tui.ServerChoice{
		{Name: "workstation", Endpoint: first.URL},
		{Name: "second", Endpoint: second.URL},
	}
	choices := rec.opts.Server.List()
	if len(choices) != len(wantChoices) {
		t.Fatalf("tui.ServerHost.List() = %+v; want %+v", choices, wantChoices)
	}
	for i := range wantChoices {
		if choices[i] != wantChoices[i] {
			t.Errorf("Servers()[%d] = %+v; want %+v", i, choices[i], wantChoices[i])
		}
	}
	if acts := serverActsOf(rec.opts); !acts.CanObserve || !acts.CanSwitch {
		t.Fatal("the composition root left an upstream seam unwired")
	}
	if beat := rec.opts.Server.Beat(context.Background()); beat.ActiveModel != "model-a" {
		t.Fatalf("beat before the switch = %+v; want model-a from the startup server", beat)
	}

	result, err := rec.opts.Server.Switch("second")
	if err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if result.Endpoint != second.URL || result.HostAlias != "second" {
		t.Errorf("result = %+v; want the second server's endpoint and its name as the alias", result)
	}
	if result.ContextWindow != 16384 {
		t.Errorf("result.ContextWindow = %d; want the global 16384 pin, which survives a switch", result.ContextWindow)
	}
	// The seam the renderer keeps calling now observes the other server: the Monitor was swapped
	// behind it, key and hint and all.
	if beat := rec.opts.Server.Beat(context.Background()); beat.ActiveModel != "model-b" {
		t.Errorf("beat after the switch = %+v; want model-b — the holder did not follow the switch", beat)
	}

	// The session metadata no longer claims the old server's model: the switch unbound it.
	if rec.opts.Sessions == nil {
		t.Fatal("tui.Options.Sessions is nil; the session host was not wired")
	}
	if err := rec.opts.Sessions.Save(apogee.Session{}, nil, "switched", 1, 0, session.Usage{}, session.Usage{}, nil); err != nil {
		t.Fatalf("Save after the switch: %v", err)
	}
	metas, err := session.NewStore(filepath.Join(configHome, "sessions")).List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 {
		t.Fatalf("one Save produced %d records; want 1", len(metas))
	}
	if metas[0].Model != "" {
		t.Errorf("Meta.Model = %q; want empty — a Save in the unbound gap must not claim the old server's model",
			metas[0].Model)
	}
}

// anthropicUpstream is a stubllm upstream read through the anthropic wire: GET /v1/models — the
// one probe that wire makes — is answered in the Messages list shape because the request carries
// `anthropic-version`, and the stub's discovery log keeps, per probe, the headers a wire is told
// apart by. A /props probe made by mistake 404s (the Script scripts none) and still lands in that
// log, so it shows up in the recorded paths rather than passing silently.
type anthropicUpstream struct {
	*stubllm.Server
}

func newAnthropicUpstream(t *testing.T, modelID string) *anthropicUpstream {
	t.Helper()
	return &anthropicUpstream{Server: stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: modelID, DisplayName: modelID}},
	}})}
}

// assertAnthropicRequests checks that every probe the stub saw carried the anthropic wire's
// headers under the given key, no bearer token, and asked only for /v1/models — and that no
// completion was asked for at all.
func (up *anthropicUpstream) assertAnthropicRequests(t *testing.T, apiKey string) {
	t.Helper()
	probes := up.Probes()
	if len(probes) == 0 {
		t.Fatal("the fake server saw no request at all")
	}
	for i, p := range probes {
		if p.Path != "/v1/models" {
			t.Errorf("request %d asked %q; an anthropic Monitor asks only GET /v1/models", i, p.Path)
		}
		h := p.Header
		if h.Get("x-api-key") != apiKey || h.Get("anthropic-version") == "" || h.Get("Authorization") != "" {
			t.Errorf("request %d carried x-api-key=%q anthropic-version=%q Authorization=%q; want the anthropic headers under %q and no bearer",
				i, h.Get("x-api-key"), h.Get("anthropic-version"), h.Get("Authorization"), apiKey)
		}
	}
	if n := len(up.Requests()); n != 0 {
		t.Errorf("the fake server saw %d completion request(s); an anthropic Monitor asks only GET /v1/models", n)
	}
}

// Every Monitor is dialled with its server's wire (ADR 0078): the startup bind, the Monitor a
// `/server` switch swaps in, and the Sub-agent server's beat. A `wire: anthropic` entry is
// observed under the Messages API's headers — `x-api-key`, `anthropic-version`, no bearer — and
// is never asked for a /props, so the same fake that answers the beat would catch an openai-shaped
// probe by its recorded paths. Without the wire on the Monitor the beat would carry a bearer token
// to a server that reads none and report the entry offline.
func TestMonitorsAreDialledWithTheEntrysWire(t *testing.T) {
	t.Parallel()

	first := newAnthropicUpstream(t, "claude-a")
	second := newAnthropicUpstream(t, "claude-b")
	grunt := newAnthropicUpstream(t, "claude-grunt")

	rec := &recordingLauncher{}
	opts := config.Options{
		Endpoint:     first.URL,
		Model:        "claude-a",
		Mode:         "ask-before",
		HostAlias:    "first",
		StartupEntry: config.ServerEntry{Name: "first", Endpoint: first.URL, Model: "claude-a", APIKey: "key-a", Wire: "anthropic"},
		Workspace:    t.TempDir(),
		ConfigDir:    t.TempDir(),
		Servers: []config.ServerEntry{
			{Name: "first", Endpoint: first.URL, Model: "claude-a", APIKey: "key-a", Wire: "anthropic"},
			{Name: "second", Endpoint: second.URL, Model: "claude-b", APIKey: "key-b", Wire: "anthropic"},
		},
	}
	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}

	if beat := rec.opts.Server.Beat(context.Background()); beat.State != heartbeat.Up || beat.ActiveModel != "claude-a" {
		t.Fatalf("beat on the startup server = %+v; want a reachable claude-a", beat)
	}
	first.assertAnthropicRequests(t, "key-a")

	if _, err := rec.opts.Server.Switch("second"); err != nil {
		t.Fatalf("Switch: %v", err)
	}
	if beat := rec.opts.Server.Beat(context.Background()); beat.State != heartbeat.Up || beat.ActiveModel != "claude-b" {
		t.Fatalf("beat after the switch = %+v; want a reachable claude-b", beat)
	}
	second.assertAnthropicRequests(t, "key-b")

	// The Sub-agent server's Monitor is built from ITS entry, so its wire is that entry's too.
	beat := subAgentBeat(config.ServerEntry{Name: "grunt", Endpoint: grunt.URL, Model: "claude-grunt", Wire: "anthropic"})
	if observed := beat(context.Background(), "key-grunt"); observed.State != heartbeat.Up || observed.ActiveModel != "claude-grunt" {
		t.Fatalf("sub-agent beat = %+v; want a reachable claude-grunt", observed)
	}
	grunt.assertAnthropicRequests(t, "key-grunt")
}

// The Sub-agent server's beat is dialled with its entry's forced `effort-dialect:` (ADR 0060
// decision 3), the way the session's own Monitor for the same entry is: a server that advertises no
// thinking-effort tell is reported as speaking the dialect the entry forces, so the routed target
// resolved from that beat carries it without ranking the key a second time.
func TestSubAgentBeatCarriesTheForcedDialect(t *testing.T) {
	t.Parallel()

	stub := upstreamServer(t, "grunt-model", 4096)
	entry := config.ServerEntry{Name: "grunt", Endpoint: stub.URL, EffortDialect: "kwargs"}

	observed := subAgentBeat(entry)(context.Background(), "")
	if observed.State != heartbeat.Up {
		t.Fatalf("sub-agent beat was unreachable: %s", observed.Failure)
	}
	want := domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectKwargs}
	if !reflect.DeepEqual(observed.EffortSupport, want) {
		t.Errorf("sub-agent beat saw effort %+v; want the entry's forced %+v", observed.EffortSupport, want)
	}
}

// The recording seam, end to end through runRoot (ADR 0036 decision 2): a name the `servers:` list
// holds is spliced into config.yaml as the entry the NEXT session starts on; a name it does not hold —
// the synthesized ephemeral startup row is the one the picker offers — is skipped silently, without
// so much as creating the file; and a write that cannot land is reported rather than swallowed.
func TestRunRootRecordServerChoiceWritesOnlyConfiguredNames(t *testing.T) {
	t.Parallel()

	first := upstreamServer(t, "model-a", 4096)
	second := upstreamServer(t, "model-b", 8192)
	configHome := t.TempDir()

	rec := &recordingLauncher{}
	opts := config.Options{
		Endpoint:         first.URL,
		Model:            "model-a",
		Mode:             "ask-before",
		HostAlias:        "workstation",
		StartupEntry:     config.ServerEntry{Name: "workstation", Endpoint: first.URL, Model: "model-a"},
		Workspace:        t.TempDir(),
		ConfigDir:        configHome,
		AutoCompact:      true,
		Servers:          []config.ServerEntry{{Name: "second", Endpoint: second.URL}},
		StartupEphemeral: true, // an override run, so "workstation" is the synthesized row's label
	}

	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}
	if rec.opts.Server == nil {
		t.Fatal("the composition root left the Upstream seam unwired")
	}
	configPath := filepath.Join(configHome, "config.yaml")

	// The ephemeral startup row: switchable, and deliberately not writable-back — it names no entry.
	if saved, err := rec.opts.Server.RecordChoice("workstation"); saved || err != nil {
		t.Errorf("recording the synthesized row = (%v, %v); want (false, nil) — a silent skip", saved, err)
	}
	if _, err := os.Stat(configPath); !os.IsNotExist(err) {
		t.Errorf("a skipped recording touched %s (stat err %v); want the file left absent", configPath, err)
	}

	// A configured entry: the choice is written, through the same splice writer every other key uses.
	if saved, err := rec.opts.Server.RecordChoice("second"); !saved || err != nil {
		t.Fatalf("recording a configured entry = (%v, %v); want (true, nil)", saved, err)
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read the config the recording wrote: %v", err)
	}
	if !strings.Contains(string(data), "server: second") {
		t.Errorf("config.yaml does not carry `server: second`:\n%s", data)
	}

	// A write that cannot land: the seam reports it, so the renderer can warn rather than claim a
	// recording that never happened. A directory where the file belongs is the failure, arranged
	// where no real run could reach it.
	if err := os.Remove(configPath); err != nil {
		t.Fatalf("clear the config: %v", err)
	}
	if err := os.Mkdir(configPath, 0o755); err != nil {
		t.Fatalf("stage the unwritable config: %v", err)
	}
	if saved, err := rec.opts.Server.RecordChoice("second"); saved || err == nil {
		t.Errorf("recording onto an unwritable config = (%v, %v); want (false, an error)", saved, err)
	}
}

// The MODEL recording seam, end to end through runRoot (remember-model): an explicit /model pick is
// spliced into the `model:` key of the `servers:` entry the session is on — and skipped silently,
// without so much as touching the file, on every pick this key cannot honestly carry.
func TestRunRootRecordModelChoiceWritesOnlyWritablePicks(t *testing.T) {
	t.Parallel()

	const picked = "model-b"

	// wire puts a session on entry and hands back the seam the renderer would call plus the file it
	// writes through. The config is staged FIRST because a splice edits the entry the user's own file
	// carries: a config seeded from the embedded template names no server at all.
	wire := func(t *testing.T, remember bool, entry config.ServerEntry, alias string) (func(string) (bool, error), string) {
		t.Helper()
		configHome := t.TempDir()
		configPath := filepath.Join(configHome, "config.yaml")
		staged := "servers:\n  - name: " + entry.Name + "\n    endpoint: " + entry.Endpoint + "\n"
		if entry.LlamaLauncher != "" {
			staged += "    llama-launcher: " + entry.LlamaLauncher + "\n"
		}
		if err := os.WriteFile(configPath, []byte(staged), 0o600); err != nil {
			t.Fatalf("stage the config: %v", err)
		}
		rec := &recordingLauncher{}
		opts := config.Options{
			Endpoint:      entry.Endpoint,
			Model:         "model-a",
			Mode:          "ask-before",
			HostAlias:     alias,
			StartupEntry:  config.ServerEntry{Name: alias, Endpoint: entry.Endpoint, Model: "model-a"},
			Workspace:     t.TempDir(),
			ConfigDir:     configHome,
			AutoCompact:   true,
			RememberModel: remember,
			Servers:       []config.ServerEntry{entry},
		}
		if err := runRoot(context.Background(), opts, rec.launch); err != nil {
			t.Fatalf("runRoot: %v", err)
		}
		if rec.opts.Config == nil {
			t.Fatal("the composition root left the config host, and the model recording with it, unwired")
		}
		return rec.opts.Config.RecordModelChoice, configPath
	}

	// assertUnwritten is what all three skips have in common: the seam said no, and the file the human
	// wrote is exactly as they left it.
	assertUnwritten := func(t *testing.T, record func(string) (bool, error), configPath string) {
		t.Helper()
		before, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the staged config: %v", err)
		}
		saved, err := record(picked)
		if saved || err != nil {
			t.Errorf("recording = (%v, %v); want (false, nil) — a silent skip", saved, err)
		}
		after, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the config back: %v", err)
		}
		if string(after) != string(before) {
			t.Errorf("a skipped recording rewrote the config:\n%s\nwant:\n%s", after, before)
		}
	}

	t.Run("a plain entry with the toggle on is written", func(t *testing.T) {
		srv := upstreamServer(t, "model-a", 4096)
		entry := config.ServerEntry{Name: "workbench", Endpoint: srv.URL}
		record, configPath := wire(t, true, entry, entry.Name)

		saved, err := record(picked)
		if !saved || err != nil {
			t.Fatalf("recording a plain entry = (%v, %v); want (true, nil)", saved, err)
		}
		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the config the recording wrote: %v", err)
		}
		if !strings.Contains(string(data), "model: "+picked) {
			t.Errorf("config.yaml does not carry `model: %s`:\n%s", picked, data)
		}
	})

	t.Run("the toggle off writes nothing at all", func(t *testing.T) {
		srv := upstreamServer(t, "model-a", 4096)
		entry := config.ServerEntry{Name: "workbench", Endpoint: srv.URL}
		record, configPath := wire(t, false, entry, entry.Name)

		assertUnwritten(t, record, configPath)
	})

	// A launcher-fronted entry's `model:` is a deliberately empty discovery hint, and its choice is a
	// Launch profile rather than a wire model id: the pick is bound, and nothing is recorded here.
	t.Run("a launcher-fronted entry is skipped", func(t *testing.T) {
		srv := upstreamServer(t, "model-a", 4096)
		entry := config.ServerEntry{
			Name:          "rig",
			Endpoint:      srv.URL,
			LlamaLauncher: filepath.Join(t.TempDir(), "llama-launcher.yaml"),
		}
		record, configPath := wire(t, true, entry, entry.Name)

		assertUnwritten(t, record, configPath)
	})

	// The synthesized ephemeral startup row names no entry, so there is nothing in the file to splice.
	t.Run("a session on no configured entry is skipped", func(t *testing.T) {
		srv := upstreamServer(t, "model-a", 4096)
		entry := config.ServerEntry{Name: "workbench", Endpoint: srv.URL}
		record, configPath := wire(t, true, entry, "workstation")

		assertUnwritten(t, record, configPath)
	})
}

// The LAUNCH-PROFILE recording seam, end to end through runRoot (remember-model): a committed profile
// load is spliced into the `launch-profile:` key of the entry the session ACTUATES through — the one
// whose `llama-launcher:` key the session's launcher path was resolved from — and skipped silently
// when the toggle is off or no such entry can be named.
func TestRunRootRecordLaunchProfileWritesOntoTheActuatingEntry(t *testing.T) {
	t.Parallel()

	const loaded = "gpt-oss-20b"

	// wire puts a session on entry and hands back the seam the completion fold would call plus the file
	// it writes through. The config is staged first for the model seam's reason: a splice edits the
	// entry the user's own file carries.
	wire := func(t *testing.T, remember bool, entry config.ServerEntry) (func(string) (bool, error), string) {
		t.Helper()
		configHome := t.TempDir()
		configPath := filepath.Join(configHome, "config.yaml")
		staged := "servers:\n  - name: " + entry.Name + "\n    endpoint: " + entry.Endpoint + "\n"
		if entry.LlamaLauncher != "" {
			staged += "    llama-launcher: " + entry.LlamaLauncher + "\n"
		}
		if err := os.WriteFile(configPath, []byte(staged), 0o600); err != nil {
			t.Fatalf("stage the config: %v", err)
		}
		rec := &recordingLauncher{}
		// The SELECTED entry as ApplyConfig holds it — the model hint overlaid — which carries the
		// launcher this session starts actuating through, and so names the entry the pointer lands on.
		startup := entry
		startup.Model = "model-a"
		opts := config.Options{
			Endpoint:      entry.Endpoint,
			Model:         "model-a",
			Mode:          "ask-before",
			HostAlias:     entry.Name,
			Workspace:     t.TempDir(),
			ConfigDir:     configHome,
			AutoCompact:   true,
			RememberModel: remember,
			Servers:       []config.ServerEntry{entry},
			StartupEntry:  startup,
		}
		if err := runRoot(context.Background(), opts, rec.launch); err != nil {
			t.Fatalf("runRoot: %v", err)
		}
		if rec.opts.Launcher == nil {
			t.Fatal("the composition root left the launcher host — and with it the profile recording — unwired")
		}
		return rec.opts.Launcher.RecordProfile, configPath
	}

	// assertUnwritten is what both skips have in common: the seam said no, and the file the human wrote
	// is exactly as they left it.
	assertUnwritten := func(t *testing.T, record func(string) (bool, error), configPath string) {
		t.Helper()
		before, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the staged config: %v", err)
		}
		saved, err := record(loaded)
		if saved || err != nil {
			t.Errorf("recording = (%v, %v); want (false, nil) — a silent skip", saved, err)
		}
		after, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the config back: %v", err)
		}
		if string(after) != string(before) {
			t.Errorf("a skipped recording rewrote the config:\n%s\nwant:\n%s", after, before)
		}
	}

	launcherFronted := func(t *testing.T) config.ServerEntry {
		t.Helper()
		srv := upstreamServer(t, "model-a", 4096)
		return config.ServerEntry{
			Name:          "rig",
			Endpoint:      srv.URL,
			LlamaLauncher: filepath.Join(t.TempDir(), "llama-launcher.yaml"),
		}
	}

	t.Run("the actuating entry carries the pointer", func(t *testing.T) {
		entry := launcherFronted(t)
		record, configPath := wire(t, true, entry)

		saved, err := record(loaded)
		if !saved || err != nil {
			t.Fatalf("recording a committed load = (%v, %v); want (true, nil)", saved, err)
		}
		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the config the recording wrote: %v", err)
		}
		if !strings.Contains(string(data), "launch-profile: "+loaded) {
			t.Errorf("config.yaml does not carry `launch-profile: %s`:\n%s", loaded, data)
		}
	})

	t.Run("the toggle off writes nothing at all", func(t *testing.T) {
		entry := launcherFronted(t)
		record, configPath := wire(t, false, entry)

		assertUnwritten(t, record, configPath)
	})

	// No launcher key is no actuating entry: nothing fronts this server, so there is no entry a load
	// could be recorded onto — and on this class of entry the model id is what gets remembered instead.
	t.Run("a session with no actuating entry is skipped", func(t *testing.T) {
		srv := upstreamServer(t, "model-a", 4096)
		record, configPath := wire(t, true, config.ServerEntry{Name: "workbench", Endpoint: srv.URL})

		assertUnwritten(t, record, configPath)
	})
}

// The `remember-model:` toggle is LIVE, end to end through runRoot: a session that started with
// remembering off and had it switched on in `/settings` records the very next pick — and one that had
// it switched off records nothing again. Both recording seams are asked, because both read the toggle
// and the whole point of the key is that the two answer the same question.
//
// This is the seam-level half of the pane's live apply (ADR 0037 decision 1): the pane persists the
// key and then applies it, and the apply has to reach the values the composition root's own closures
// read — not a snapshot they captured at launch, which would leave the flip governing nothing until
// the next start.
func TestRunRootRememberModelTogglesLive(t *testing.T) {
	t.Parallel()

	// wire stages a config carrying entry, starts a session on it with remembering OFF, and hands back
	// the renderer's whole seam set plus the file the recordings write through.
	wire := func(t *testing.T, entry config.ServerEntry) (tui.Options, string) {
		t.Helper()
		configHome := t.TempDir()
		configPath := filepath.Join(configHome, "config.yaml")
		staged := "servers:\n  - name: " + entry.Name + "\n    endpoint: " + entry.Endpoint + "\n"
		if entry.LlamaLauncher != "" {
			staged += "    llama-launcher: " + entry.LlamaLauncher + "\n"
		}
		if err := os.WriteFile(configPath, []byte(staged), 0o600); err != nil {
			t.Fatalf("stage the config: %v", err)
		}
		rec := &recordingLauncher{}
		startup := entry
		startup.Model = "model-a"
		opts := config.Options{
			Endpoint:      entry.Endpoint,
			Model:         "model-a",
			Mode:          "ask-before",
			HostAlias:     entry.Name,
			Workspace:     t.TempDir(),
			ConfigDir:     configHome,
			AutoCompact:   true,
			RememberModel: false, // opted out, and what the flip below has to be able to overrule
			Servers:       []config.ServerEntry{entry},
			StartupEntry:  startup,
		}
		if err := runRoot(context.Background(), opts, rec.launch); err != nil {
			t.Fatalf("runRoot: %v", err)
		}
		if rec.opts.Settings == nil || rec.opts.Config == nil {
			t.Fatal("the composition root left the live-apply dispatcher or the config host unwired")
		}
		return rec.opts, configPath
	}

	flip := func(t *testing.T, opts tui.Options, on string) {
		t.Helper()
		if _, err := opts.Settings.Apply("remember-model", on, false); err != nil {
			t.Fatalf("apply remember-model=%s: %v", on, err)
		}
	}

	t.Run("a plain entry starts and stops recording model picks", func(t *testing.T) {
		srv := upstreamServer(t, "model-a", 4096)
		opts, configPath := wire(t, config.ServerEntry{Name: "workbench", Endpoint: srv.URL})

		if saved, err := opts.Config.RecordModelChoice("model-b"); saved || err != nil {
			t.Fatalf("recording with the toggle off = (%v, %v); want (false, nil)", saved, err)
		}
		flip(t, opts, "true")
		if saved, err := opts.Config.RecordModelChoice("model-b"); !saved || err != nil {
			t.Fatalf("recording after the flip = (%v, %v); want (true, nil) — the flip governs the next pick",
				saved, err)
		}
		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the config the recording wrote: %v", err)
		}
		if !strings.Contains(string(data), "model: model-b") {
			t.Errorf("config.yaml does not carry `model: model-b`:\n%s", data)
		}

		// And off again: a human who switches remembering off has said to stop writing their picks
		// down, which a session that only ever learned to start would ignore for the rest of its life.
		flip(t, opts, "false")
		before, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the config back: %v", err)
		}
		if saved, err := opts.Config.RecordModelChoice("model-c"); saved || err != nil {
			t.Errorf("recording after switching off = (%v, %v); want (false, nil)", saved, err)
		}
		after, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the config back: %v", err)
		}
		if string(after) != string(before) {
			t.Errorf("a skipped recording rewrote the config:\n%s\nwant:\n%s", after, before)
		}
	})

	t.Run("a launcher-fronted entry starts recording profile loads", func(t *testing.T) {
		srv := upstreamServer(t, "model-a", 4096)
		opts, configPath := wire(t, config.ServerEntry{
			Name:          "rig",
			Endpoint:      srv.URL,
			LlamaLauncher: filepath.Join(t.TempDir(), "llama-launcher.yaml"),
		})

		if saved, err := opts.Launcher.RecordProfile("gpt-oss-20b"); saved || err != nil {
			t.Fatalf("recording with the toggle off = (%v, %v); want (false, nil)", saved, err)
		}
		flip(t, opts, "true")
		if saved, err := opts.Launcher.RecordProfile("gpt-oss-20b"); !saved || err != nil {
			t.Fatalf("recording after the flip = (%v, %v); want (true, nil)", saved, err)
		}
		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the config the recording wrote: %v", err)
		}
		if !strings.Contains(string(data), "launch-profile: gpt-oss-20b") {
			t.Errorf("config.yaml does not carry `launch-profile: gpt-oss-20b`:\n%s", data)
		}
	})
}

// A remembered pick is apogee's own write, so the config watcher's next re-read reports nothing for
// it (ADR 0041 decision 8): both recording seams re-take the external-edit baseline after their
// splice. Without that, the `servers` key the splice changed came back as "config changed on disk —
// applied: servers", a note about an edit nobody made and a servers reload nobody asked for — and on a
// box where the note lands mid-turn, a split in the Sub-agents group the turn was building.
func TestRunRootRememberedPicksAreNotExternalEdits(t *testing.T) {
	t.Parallel()

	// wire stages a config carrying entry, starts a remembering session on it, and hands back the
	// renderer's whole seam set and the file the recordings write through.
	wire := func(t *testing.T, entry config.ServerEntry) (tui.Options, string) {
		t.Helper()
		configHome := t.TempDir()
		configPath := filepath.Join(configHome, "config.yaml")
		staged := "servers:\n  - name: " + entry.Name + "\n    endpoint: " + entry.Endpoint + "\n"
		if entry.LlamaLauncher != "" {
			staged += "    llama-launcher: " + entry.LlamaLauncher + "\n"
		}
		if err := os.WriteFile(configPath, []byte(staged), 0o600); err != nil {
			t.Fatalf("stage the config: %v", err)
		}
		rec := &recordingLauncher{}
		startup := entry
		startup.Model = "model-a"
		opts := config.Options{
			Endpoint:      entry.Endpoint,
			Model:         "model-a",
			Mode:          "ask-before",
			HostAlias:     entry.Name,
			Workspace:     t.TempDir(),
			ConfigDir:     configHome,
			AutoCompact:   true,
			RememberModel: true,
			Servers:       []config.ServerEntry{entry},
			StartupEntry:  startup,
		}
		if err := runRoot(context.Background(), opts, rec.launch); err != nil {
			t.Fatalf("runRoot: %v", err)
		}
		if rec.opts.Config == nil || rec.opts.Launcher == nil {
			t.Fatal("the composition root left the config host or the launcher host unwired")
		}
		return rec.opts, configPath
	}

	// assertNothingReported re-reads the file the way the renderer does when the watcher fires, after
	// checking the write did land — a seam that skipped would pass the re-read trivially.
	assertNothingReported := func(t *testing.T, opts tui.Options, configPath, written string) {
		t.Helper()
		data, err := os.ReadFile(configPath)
		if err != nil {
			t.Fatalf("read the config the recording wrote: %v", err)
		}
		if !strings.Contains(string(data), written) {
			t.Fatalf("config.yaml does not carry %q:\n%s", written, data)
		}
		reload, err := opts.Config.ReloadConfig()
		if err != nil {
			t.Fatalf("re-read the config: %v", err)
		}
		if len(reload.Applied) != 0 || len(reload.Notices) != 0 {
			t.Errorf("the re-read reported %+v for apogee's own write; want nothing", reload)
		}
	}

	t.Run("a model pick", func(t *testing.T) {
		srv := upstreamServer(t, "model-a", 4096)
		opts, configPath := wire(t, config.ServerEntry{Name: "workbench", Endpoint: srv.URL})

		if saved, err := opts.Config.RecordModelChoice("model-b"); !saved || err != nil {
			t.Fatalf("recording the pick = (%v, %v); want (true, nil)", saved, err)
		}
		assertNothingReported(t, opts, configPath, "model: model-b")
	})

	t.Run("a Launch profile load", func(t *testing.T) {
		srv := upstreamServer(t, "model-a", 4096)
		opts, configPath := wire(t, config.ServerEntry{
			Name:          "rig",
			Endpoint:      srv.URL,
			LlamaLauncher: filepath.Join(t.TempDir(), "llama-launcher.yaml"),
		})

		if saved, err := opts.Launcher.RecordProfile("gpt-oss-20b"); !saved || err != nil {
			t.Fatalf("recording the load = (%v, %v); want (true, nil)", saved, err)
		}
		assertNothingReported(t, opts, configPath, "launch-profile: gpt-oss-20b")
	})
}

// A name that resolves to nothing is refused before the engine is touched: the error names the
// candidates and the session keeps observing — and talking to — the server it was on.
func TestRunRootSwitchServerUnknownNameTouchesNothing(t *testing.T) {
	t.Parallel()

	first := upstreamServer(t, "model-a", 4096)
	second := upstreamServer(t, "model-b", 8192)

	rec := &recordingLauncher{}
	opts := config.Options{
		Endpoint:         first.URL,
		Model:            "model-a",
		Mode:             "ask-before",
		HostAlias:        "workstation",
		StartupEntry:     config.ServerEntry{Name: "workstation", Endpoint: first.URL, Model: "model-a"},
		Workspace:        t.TempDir(),
		ConfigDir:        t.TempDir(),
		AutoCompact:      true,
		Servers:          []config.ServerEntry{{Name: "second", Endpoint: second.URL}},
		StartupEphemeral: true, // an override run, so the startup row is synthesized and offered
	}

	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}

	result, err := rec.opts.Server.Switch("typo")
	if err == nil {
		t.Fatal("Switch with an unknown name returned no error")
	}
	if result != (tui.ServerSwitchResult{}) {
		t.Errorf("a refused switch still returned %+v; want the zero result", result)
	}
	for _, want := range []string{`"typo"`, "workstation", "second"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
	if beat := rec.opts.Server.Beat(context.Background()); beat.ActiveModel != "model-a" {
		t.Errorf("beat after the refused switch = %+v; want the unchanged model-a", beat)
	}
}

// parallelAgentsSpy records every width pushed at the engine seam, so a test can say both WHAT the
// cap resolved to and that it was actually installed rather than merely computed.
type parallelAgentsSpy struct{ widths []int }

func (s *parallelAgentsSpy) SetParallelAgents(width int) { s.widths = append(s.widths, width) }

func (s *parallelAgentsSpy) last() int {
	if len(s.widths) == 0 {
		return 0
	}
	return s.widths[len(s.widths)-1]
}

// The cap follows the SERVER (ADR 0039 decision 2), which is the whole reason it is re-stated at
// every arrival: a `/server` switch onto a pinned entry installs that entry's pin, a switch onto an
// unpinned one starts at that entry's own floor — serial for an unkeyed server, four for a keyed one
// — and the slot count the retired server advertised is forgotten rather than carried onto a machine
// that never claimed it.
func TestParallelAgentsCapFollowsTheBoundServer(t *testing.T) {
	t.Parallel()

	spy := &parallelAgentsSpy{}
	caps := newParallelAgentsCap(spy)

	if got := caps.follow(config.ServerEntry{Name: "pinned", ParallelAgents: 4}); got != 4 {
		t.Errorf("follow(pinned 4) = %d, want the pin", got)
	}
	if spy.last() != 4 {
		t.Errorf("installed %v; want the pin pushed at the engine", spy.widths)
	}
	// A pin is never overruled by what the server says about itself.
	if got := caps.observe(2); got != 4 {
		t.Errorf("observe(2) under a pin of 4 = %d, want 4 — discovery never outranks a pin", got)
	}

	// Onto an unpinned server: nothing is claimed, so the floor is serial — and the 2 slots the
	// previous server reported must play no part in it.
	if got := caps.follow(config.ServerEntry{Name: "open"}); got != 1 {
		t.Errorf("follow(unpinned) = %d, want 1 — an unknown unkeyed server runs one agent at a time", got)
	}
	// …until its own first beat says how wide it is.
	if got := caps.observe(3); got != 3 {
		t.Errorf("observe(3) unpinned = %d, want the discovered 3", got)
	}
	// A beat that could name no width is not evidence the server shrank.
	if got := caps.observe(0); got != 3 {
		t.Errorf("observe(0) = %d, want the last 3 — a silent beat is not an observation", got)
	}

	// Onto an unpinned KEYED server: a hosted server's silence reads four, not one — and the retired
	// server's 3 slots are forgotten here exactly as above.
	if got := caps.follow(config.ServerEntry{Name: "hosted", APIKeyEnv: "HOSTED_API_KEY"}); got != 4 {
		t.Errorf("follow(unpinned keyed) = %d, want the keyed default 4", got)
	}
	// …and what the server itself advertises still outranks that default, downward too.
	if got := caps.observe(2); got != 2 {
		t.Errorf("observe(2) on a keyed entry = %d, want the discovered 2 — discovery outranks the default", got)
	}
	// A keyed entry pinned to 1 is held serial: the pin is how a hosted server is kept one at a time.
	if got := caps.follow(config.ServerEntry{Name: "hosted", APIKeyEnv: "HOSTED_API_KEY", ParallelAgents: 1}); got != 1 {
		t.Errorf("follow(keyed, pinned 1) = %d, want the pin 1", got)
	}
}

// A `servers:` list the human edits mid-session (ADR 0037) moves the cap of the server the session
// is ALREADY on: the entry is matched back by name, the observed slot count is kept — the file
// changed, the server did not — and a list that no longer names this session's server changes
// nothing.
func TestParallelAgentsCapRelistMovesThePinInPlace(t *testing.T) {
	t.Parallel()

	spy := &parallelAgentsSpy{}
	caps := newParallelAgentsCap(spy)
	caps.follow(config.ServerEntry{Name: "here", ParallelAgents: 2})
	caps.observe(6)

	if got := caps.relist([]config.ServerEntry{{Name: "here", ParallelAgents: 5}, {Name: "there", ParallelAgents: 9}}); got != 5 {
		t.Errorf("relist = %d, want the edited pin 5 — and never another entry's 9", got)
	}
	// A cleared pin hands the width back to what the server itself advertised, exactly as clearing
	// `context-window:` hands the window back.
	if got := caps.relist([]config.ServerEntry{{Name: "here"}}); got != 6 {
		t.Errorf("relist with the pin removed = %d, want the observed 6", got)
	}
	if got := caps.relist([]config.ServerEntry{{Name: "elsewhere", ParallelAgents: 8}}); got != 6 {
		t.Errorf("relist without this session's server = %d, want 6 unchanged", got)
	}
	if spy.last() != 6 {
		t.Errorf("installed %v; want every re-resolution pushed at the engine", spy.widths)
	}

	// The floor moves with the file too: a key edited onto the bound entry makes it a keyed server,
	// so a session whose server never advertised a width goes from one to four in place.
	silent := newParallelAgentsCap(spy)
	silent.follow(config.ServerEntry{Name: "quiet"})
	if got := silent.relist([]config.ServerEntry{{Name: "quiet", APIKey: "sk-now-keyed", PlaintextKeyOK: true}}); got != 4 {
		t.Errorf("relist with a key edited in = %d, want the keyed default 4", got)
	}
	if got := silent.relist([]config.ServerEntry{{Name: "quiet"}}); got != 1 {
		t.Errorf("relist with the key removed = %d, want 1 — an unkeyed server with no width is serial", got)
	}
}

// current answers the question follow and observe answer, for the caller that composes a Config of
// its own instead of mutating the running engine — a scheduled Firing. What the assertion is really
// about is the ENGINE: a read must install nothing, or a Schedule's cadence would be re-stating the
// running Agent's cap from the scheduler's goroutine for no reason.
func TestParallelAgentsCapCurrentReadsWithoutInstalling(t *testing.T) {
	t.Parallel()

	spy := &parallelAgentsSpy{}
	caps := newParallelAgentsCap(spy)

	// Nothing bound yet, so the honest answer is the serial floor — and it is still only an answer.
	if got := caps.current(); got != 1 {
		t.Errorf("current() before any bind = %d, want the serial floor 1", got)
	}
	if len(spy.widths) != 0 {
		t.Errorf("current() installed %v; a read must push nothing at the engine", spy.widths)
	}

	caps.follow(config.ServerEntry{Name: "open"})
	caps.observe(3)
	installed := len(spy.widths)

	if got := caps.current(); got != 3 {
		t.Errorf("current() = %d, want the discovered 3 the cap already stands at", got)
	}
	// A pin edited into the list mid-session moves what current reports, exactly as it moves what is
	// installed: one resolution, read through two doors.
	caps.relist([]config.ServerEntry{{Name: "open", ParallelAgents: 5}})
	if got := caps.current(); got != 5 {
		t.Errorf("current() after the pin was edited in = %d, want the pin 5", got)
	}
	if len(spy.widths) != installed+1 {
		t.Errorf("the engine saw %v; want only relist's own install — the two current() reads pushed "+
			"nothing", spy.widths[installed:])
	}
}

// A `/server` switch onto an anthropic entry hands the engine that entry's wire (ADR 0078): the
// UpstreamSpec the move builds carries `Wire` beside the endpoint and key, so the replacement client
// the engine dials speaks the Messages API — and the holder's binding moves with it, so the naming
// call the next delegation makes dials the same protocol. The startup bind is the other writer of
// the binding, and it carries the wire for the same reason.
func TestMoveCarriesTheEntrysWireToTheEngineAndTheBinding(t *testing.T) {
	t.Parallel()

	holder := newUpstreamHolder()
	holder.Bind(upstreamBinding{Dial: apogee.Dial{Endpoint: "http://old.invalid:1111", APIKey: "old-key", Wire: "anthropic"}, Model: "old-model"},
		heartbeat.NewMonitor("http://old.invalid:1111", "old-model", "old-key"))
	if got := holder.Binding().Wire; got != "anthropic" {
		t.Fatalf("Binding().Wire after the bind = %q; want the bound entry's %q", got, "anthropic")
	}
	switcher := &fakeSwitcher{}
	mover := sessionMover{
		agent: switcher, holder: holder, host: &fakeStamper{},
		live: newLiveSettings(config.Options{}, config.ProjectOffer{}), keys: config.NewKeyResolver(""),
		caps: newParallelAgentsCap(&parallelAgentsSpy{}),
	}

	entry := config.ServerEntry{Name: "claude", Endpoint: "http://claude.invalid:2222", APIKey: "sk-claude", Wire: "anthropic"}
	if _, err := mover.move(entry); err != nil {
		t.Fatalf("move onto the anthropic entry: %v", err)
	}

	if len(switcher.specs) != 1 {
		t.Fatalf("the engine saw %d switches; want exactly one", len(switcher.specs))
	}
	if spec := switcher.specs[0]; spec.Wire != "anthropic" || spec.Endpoint != entry.Endpoint || spec.APIKey != "sk-claude" {
		t.Errorf("UpstreamSpec = {Endpoint:%q APIKey:%q Wire:%q}; want the entry's endpoint, its resolved key and its wire %q together",
			spec.Endpoint, spec.APIKey, spec.Wire, "anthropic")
	}
	want := upstreamBinding{Dial: apogee.Dial{Endpoint: entry.Endpoint, APIKey: "sk-claude", Wire: "anthropic"}}
	if got := holder.Binding(); got != want {
		t.Errorf("Binding() after the move = %+v; want %+v — the wire moves with the endpoint and key, the model unbound", got, want)
	}

	// Moving back onto an entry that names no wire clears it: "" is that server's own answer
	// (folded to openai at the dial), never the departed anthropic server's.
	plain := config.ServerEntry{Name: "box", Endpoint: "http://box.invalid:3333"}
	if _, err := mover.move(plain); err != nil {
		t.Fatalf("move onto the unnamed-wire entry: %v", err)
	}
	if spec := switcher.specs[1]; spec.Wire != "" {
		t.Errorf("UpstreamSpec.Wire after moving to an entry that names none = %q; want the empty value, not the departed server's", spec.Wire)
	}
	if got := holder.Binding().Wire; got != "" {
		t.Errorf("Binding().Wire after the second move = %q; want it cleared with the endpoint", got)
	}
}

// A `/server` switch onto the row synthesized for an `--endpoint` run hands the engine the ephemeral
// mark (domain.Config.ServerEphemeral), and a switch back onto a configured entry clears it: the
// mark is a fact about the arrived-at server, so the UpstreamSpec states it every move, false
// included.
func TestMoveCarriesTheEphemeralFlag(t *testing.T) {
	t.Parallel()

	holder := newUpstreamHolder()
	holder.Bind(upstreamBinding{Dial: apogee.Dial{Endpoint: "http://rented.invalid:8080"}},
		heartbeat.NewMonitor("http://rented.invalid:8080", "", ""))
	switcher := &fakeSwitcher{}
	mover := sessionMover{
		agent: switcher, holder: holder, host: &fakeStamper{},
		live: newLiveSettings(config.Options{}, config.ProjectOffer{}), keys: config.NewKeyResolver(""),
		caps: newParallelAgentsCap(&parallelAgentsSpy{}),
	}
	rows := upstreamChoices(config.Options{
		Endpoint:         "http://rented.invalid:8080",
		HostAlias:        "rented.invalid",
		StartupEphemeral: true,
		Servers:          []config.ServerEntry{{Name: "box", Endpoint: "http://box.invalid:3333"}},
	})
	if len(rows) != 2 {
		t.Fatalf("upstreamChoices = %+v; want the synthesized row and the configured one", rows)
	}

	for _, row := range []config.ServerEntry{rows[1], rows[0], rows[1]} {
		if _, err := mover.move(row); err != nil {
			t.Fatalf("move onto %q: %v", row.Name, err)
		}
	}

	want := []bool{false, true, false}
	if len(switcher.specs) != len(want) {
		t.Fatalf("the engine saw %d switches; want %d", len(switcher.specs), len(want))
	}
	for i, spec := range switcher.specs {
		if spec.ServerEphemeral != want[i] {
			t.Errorf("switch %d onto %q: UpstreamSpec.ServerEphemeral = %v; want %v",
				i, spec.ServerName, spec.ServerEphemeral, want[i])
		}
	}
}

// A move is an arrival too (ADR 0039), and the shared fold is where every arrival that is not a bind
// makes the cap follow: the entry the session lands on supplies the pin, and that written pin outranks
// whatever the new server's beats go on to observe.
func TestMoveReFollowsTheParallelAgentsCap(t *testing.T) {
	t.Parallel()

	spy := &parallelAgentsSpy{}
	caps := newParallelAgentsCap(spy)
	holder := newUpstreamHolder()
	holder.Bind(upstreamBinding{Dial: apogee.Dial{Endpoint: "http://old.invalid:1111", APIKey: "old-key"}, Model: "old-model"},
		heartbeat.NewMonitor("http://old.invalid:1111", "old-model", "old-key"))
	mover := sessionMover{
		agent: &fakeSwitcher{}, holder: holder, host: &fakeStamper{},
		live: newLiveSettings(config.Options{}, config.ProjectOffer{}), keys: config.NewKeyResolver(""), caps: caps,
	}

	pinned := config.ServerEntry{
		Name: "workstation", Endpoint: "http://192.168.64.1:1111", ParallelAgents: 2,
	}
	if _, err := mover.move(pinned); err != nil {
		t.Fatalf("move onto the pinned entry: %v", err)
	}

	if got := spy.last(); got != 2 {
		t.Errorf("the width the move pushed = %d, want the arrived-on entry's pin 2", got)
	}
	if got := caps.observe(8); got != 2 {
		t.Errorf("cap after a beat naming 8 slots = %d, want 2 — a written pin outranks observation", got)
	}
}

// The startup half of the same fact: the entry a session was launched on carries its own pin, so a
// session that starts on a pinned server is capped from its first Turn rather than from its first
// beat — the entry ApplyConfig holds on the options is the one the bind takes, pin and all.
func TestStartupEntryCarriesTheParallelAgentsPin(t *testing.T) {
	t.Parallel()

	opts := config.Options{
		ConfigDir: testConfigHome(t, "servers:\n"+
			"  - name: here\n"+
			"    endpoint: http://127.0.0.1:1111\n"+
			"    parallel-agents: 4\n"+
			"server: here\n"),
	}
	if err := config.ApplyConfig(&opts, func(string) bool { return false },
		func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("ApplyConfig: %v", err)
	}
	if opts.StartupEntry.ParallelAgents != 4 {
		t.Errorf("StartupEntry.ParallelAgents = %d, want the resolved startup entry's 4", opts.StartupEntry.ParallelAgents)
	}
	if opts.StartupEntry.Name != "here" {
		t.Errorf("StartupEntry.Name = %q, want the entry's own name here", opts.StartupEntry.Name)
	}
}

// The notice a rebind adds — and, through the notices firingConfig returns, an unattended run too
// (wire_firing.go) — when the model it bound is one the server never advertised. Silence is
// half the contract: an advertised model and a no-hint start are ordinary, and a line printed about
// them would teach the human to ignore the one that matters.
func TestHintNoticeSpeaksOnlyForAnUnadvertisedModel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		model        string
		grade        provider.HintResolution
		window       int
		bound        int
		want         string
		wantContains []string
	}{
		{
			name:   "an advertised model is unremarkable",
			model:  "served",
			grade:  provider.HintExact,
			window: 128000,
			bound:  128000,
			want:   "",
		},
		{
			name:   "so is the model a session with no hint fell back to",
			model:  "first",
			grade:  provider.HintFirstAdvertised,
			window: 4096,
			bound:  4096,
			want:   "",
		},
		{
			name:   "no beat has graded this model yet",
			model:  "picked",
			grade:  "",
			window: 4096,
			bound:  4096,
			want:   "",
		},
		{
			// The live OpenRouter case: the variant slug is on the wire, the base entry supplied
			// the window, and the notice says both.
			name:         "a variant slug credits the base entry it inherited its window from",
			model:        "deepseek/deepseek-v4-pro:exacto",
			grade:        provider.HintBaseSlug,
			window:       1048576,
			bound:        1048576,
			wantContains: []string{"deepseek/deepseek-v4-pro:exacto", "not advertised", "base 'deepseek/deepseek-v4-pro'", "1M"},
		},
		{
			// A pin outranks the observation, so the base entry no longer supplied the number in
			// force and must not be credited with it.
			name:         "a pinned window is reported as the window, not as the base's",
			model:        "deepseek/deepseek-v4-pro:exacto",
			grade:        provider.HintBaseSlug,
			window:       1048576,
			bound:        200000,
			wantContains: []string{"not advertised", "context window: 195k"},
		},
		{
			name:         "an unlisted id is used as configured with no window at all",
			model:        "my-alias",
			grade:        provider.HintTrusted,
			window:       0,
			bound:        0,
			wantContains: []string{"my-alias", "not advertised", "unknown", "Budget"},
		},
		{
			name:         "an unlisted id under a pin still has a window to report",
			model:        "my-alias",
			grade:        provider.HintTrusted,
			window:       0,
			bound:        32768,
			wantContains: []string{"my-alias", "not advertised", "context window: 32k"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := hintNotice(tt.model, tt.grade, tt.window, tt.bound)
			if len(tt.wantContains) == 0 {
				if got != tt.want {
					t.Fatalf("hintNotice(%q, %q) = %q, want silence", tt.model, tt.grade, got)
				}
				return
			}
			for _, want := range tt.wantContains {
				if !strings.Contains(got, want) {
					t.Errorf("hintNotice(%q, %q) = %q, want it to name %q", tt.model, tt.grade, got, want)
				}
			}
		})
	}
}

// The grade is a statement about ONE id against one advertised list, so the observer answers for the
// model it was observed for and for no other: a human picking another model rebinds before any beat
// has graded it, and inheriting the retired id's grade would explain that binding with the wrong
// evidence — the very "not advertised" line an advertised pick must never print.
func TestHintObserverAnswersOnlyForTheModelItObserved(t *testing.T) {
	t.Parallel()

	var hints hintObserver

	if got := hints.gradeFor("anything"); got != "" {
		t.Errorf("gradeFor before any beat = %q, want no grade", got)
	}

	hints.observe("my-alias", provider.HintTrusted)
	if got := hints.gradeFor("my-alias"); got != provider.HintTrusted {
		t.Errorf("gradeFor(observed) = %q, want %q", got, provider.HintTrusted)
	}
	if got := hints.gradeFor("served"); got != "" {
		t.Errorf("gradeFor(another model) = %q, want no grade", got)
	}

	// An unreachable beat names no model; it is not evidence the hint stopped resolving.
	hints.observe("", provider.HintFirstAdvertised)
	if got := hints.gradeFor("my-alias"); got != provider.HintTrusted {
		t.Errorf("gradeFor after a silent beat = %q, want the last real observation %q", got, provider.HintTrusted)
	}
}
