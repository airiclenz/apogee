package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/mcp"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/tui"
)

// newRootWiring opens a run over roots a test already resolved, the way runRootWith does over the
// Driver host it opens: the host is built over those roots (newDriverHost — no sweep, no config
// source walked) and the wiring is opened on it. The runner and the confinement backend are the
// production ones; newRootWiringWith is the same opening with both stated.
func newRootWiring(opts config.Options, mode apogee.Mode, roots stateRoots) *rootWiring {
	return newRootWiringWith(opts, mode, roots, rootDeps{})
}

// newRootWiringWith is newRootWiring with the host's runner and Confiner constructor stated by the
// test (rootDeps): a boot test dictates the backend's capability matrix through it and asks its
// gating question on every host. Zero deps resolve to the production values.
func newRootWiringWith(opts config.Options, mode apogee.Mode, roots stateRoots, deps rootDeps) *rootWiring {
	host := newDriverHost(roots, opts, deps.confiner)
	host.files = opts.Files
	return newRootWiringOn(opts, mode, host, deps)
}

// captureStderr swaps the process os.Stderr for a pipe, runs f, and returns everything f wrote to
// stderr. The caller must NOT be a parallel test: os.Stderr is a process-global, so this is only
// race-free during the sequential test phase (parallel tests are paused until it finishes).
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	orig := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stderr = w
	// A t.Fatal or t.Skip inside f is a runtime.Goexit, which unwinds past the restore below
	// exactly as a panic does. This cleanup runs on every exit path: it closes the write end — which
	// ends the reader goroutine — and puts the process stderr back. It is idempotent with the
	// happy-path restore, which stays so the captured string is still returned in order.
	// The read end is never closed here: the reader goroutine owns it and closes it once io.Copy
	// returns. A deferred close on this frame would run on a Goexit BEFORE the cleanup closes w, and
	// on Windows that close blocks until the reader's pending read ends — which only w's close does.
	t.Cleanup(func() {
		_ = w.Close()
		os.Stderr = orig
	})
	captured := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		_ = r.Close()
		captured <- buf.String()
	}()

	f()

	_ = w.Close()
	os.Stderr = orig
	return <-captured
}

// applySettingSpy is the settingsEngine surface as a witness: it records which seam the dispatcher
// drove and with what, so the mapping from registry path to engine call is asserted without an Agent
// — the narrow-interface reason applySettingFor takes one at all.
type applySettingSpy struct {
	modes      []apogee.Mode
	compaction []bool
	prune      []bool
	// generations records every Generation pushed through the one swap door (ADR 0076 A8) — the
	// Floor enable set, Bypass and the observe list in the single value a live swap carries. It is
	// where a Bypass toggle and a Floor-guard flip land too, which is the only way the "one key
	// moved, the other six stood still" claim can be asserted: the seam takes all seven at once.
	generations  []apogee.Generation
	allowRules   [][]apogee.AllowRule
	contextFiles []contextFileChoice
	swaps        []*apogee.ToolRegistry
	profiles     []apogee.ModelProfile
	// swapErr is the idle-only refusal a busy engine answers a swap with, so the dispatcher's
	// keep-the-persisted-value path is exercisable without a run in flight.
	swapErr error
	// profileErr is the other idle-only refusal: a dialect the engine will not take, either because a
	// run is in flight or because this build cannot parse it.
	profileErr error
}

func (s *applySettingSpy) SetMode(m apogee.Mode)        { s.modes = append(s.modes, m) }
func (s *applySettingSpy) SetCompactionEnabled(on bool) { s.compaction = append(s.compaction, on) }
func (s *applySettingSpy) SetPruneToolResults(on bool)  { s.prune = append(s.prune, on) }

func (s *applySettingSpy) SetReactions(gen apogee.Generation) error {
	s.generations = append(s.generations, gen)
	return nil
}

func (s *applySettingSpy) SetAllowRules(rules []apogee.AllowRule) {
	s.allowRules = append(s.allowRules, rules)
}

func (s *applySettingSpy) SetContextFiles(on bool, n []string) {
	s.contextFiles = append(s.contextFiles, contextFileChoice{enable: on, names: n})
}

func (s *applySettingSpy) SwapTools(registry *apogee.ToolRegistry) error {
	if s.swapErr != nil {
		return s.swapErr
	}
	s.swaps = append(s.swaps, registry)
	return nil
}

// CanSwapTools answers what SwapTools would: the configured idle-only refusal, else nil.
func (s *applySettingSpy) CanSwapTools() error { return s.swapErr }

func (s *applySettingSpy) SetProfile(p apogee.ModelProfile) error {
	if s.profileErr != nil {
		return s.profileErr
	}
	s.profiles = append(s.profiles, p)
	return nil
}

// drove reports how many engine seams the spy was driven through in total — the assertion a key that
// should have touched nothing makes.
func (s *applySettingSpy) drove() int {
	return len(s.modes) + len(s.compaction) + len(s.prune) +
		len(s.generations) + len(s.contextFiles) + len(s.swaps) + len(s.profiles)
}

// rebindProbe stands in for the composition root's own rebind closure ([tui.ServerHost.Rebind]): it
// records what the dispatcher drove it with, so the rebind-RIDING keys can be told apart from the
// pushed ones without an Agent or a server behind either.
type rebindProbe struct {
	calls []rebindCall
	err   error
}

// rebindCall is one drive: the model the session was bound to, and the observation it was re-driven
// with (0 until a beat has named a window, and the zero dialect until one has named that).
type rebindCall struct {
	model   string
	window  int
	dialect provider.EffortDialect
}

func (p *rebindProbe) rebind(model string, window int, dialect provider.EffortDialect) (tui.RebindResult, error) {
	p.calls = append(p.calls, rebindCall{model: model, window: window, dialect: dialect})
	if p.err != nil {
		return tui.RebindResult{}, p.err
	}
	return tui.RebindResult{Model: model, ContextWindow: window}, nil
}

// writeSettingsFixture writes a config.yaml the way the pane's splice writer leaves one behind.
func writeSettingsFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// fakeMCPSession stands in for one connected MCP server: what it advertises, and whether it has been
// retired or torn down. The lifecycle is exercised against the mcpSession seam rather than a real
// *mcp.Client because what lives in the composition root is the ORDER of the act — dial, swap, tear
// down, and each failure's way back to the set that was serving — while the dialling itself is
// internal/mcp's, and its own tests connect to a real fixture server over a real transport.
//
// liveMCP closes a session off the caller's goroutine, so its state is read only through isClosed
// and isRetired, under the mutex.
type fakeMCPSession struct {
	tools   []apogee.Tool
	skipped []mcp.Denied
	// truncated is what the session's discovery cut short, as *mcp.Client.Truncated reports it.
	truncated []mcp.Truncation
	// closeGate, when set, holds Close until it is closed: a server slow to shut down.
	closeGate chan struct{}

	mu      sync.Mutex
	closed  bool
	retired bool
	// lost closes when die ends the session on its own, and lostCause is why; lost is made on first
	// use, so a session written as a literal needs no constructor.
	lost      chan struct{}
	lostCause error
}

// Lost is closed once die has run.
func (f *fakeMCPSession) Lost() <-chan struct{} { return f.lostChannel() }

// LostCause is die's cause, nil before it.
func (f *fakeMCPSession) LostCause() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lostCause
}

// die ends the session on its own with cause, as a server that exits or drops its connection does:
// Lost closes and LostCause answers cause, which must not be nil. Unlike *mcp.Client it fires after a
// Retire or Close too, so a test proves the holder ignores such a loss rather than relying on the
// Client never reporting it. A second die is a no-op.
func (f *fakeMCPSession) die(cause error) {
	lost := f.lostChannel()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lostCause != nil {
		return
	}
	f.lostCause = cause
	close(lost)
}

// lostChannel is the session's lost channel, made on first use.
func (f *fakeMCPSession) lostChannel() chan struct{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.lost == nil {
		f.lost = make(chan struct{})
	}
	return f.lost
}

func (f *fakeMCPSession) Tools() []apogee.Tool        { return f.tools }
func (f *fakeMCPSession) Skipped() []mcp.Denied       { return f.skipped }
func (f *fakeMCPSession) Truncated() []mcp.Truncation { return f.truncated }

// Retire records that the session's tools were switched off.
func (f *fakeMCPSession) Retire() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retired = true
}

// Close waits for closeGate, if set, then records the teardown — which, as *mcp.Client's does,
// retires the session first.
func (f *fakeMCPSession) Close() error {
	if f.closeGate != nil {
		<-f.closeGate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retired, f.closed = true, true
	return nil
}

// isClosed reports whether Close has run.
func (f *fakeMCPSession) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// isRetired reports whether the session's tools were switched off, by Retire or by Close.
func (f *fakeMCPSession) isRetired() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.retired
}

// mcpFixtureTool is one tool a fake server advertises, named so a registry can be asked whose tools
// reached it.
type mcpFixtureTool struct{ name string }

func (t mcpFixtureTool) Name() string            { return t.name }
func (t mcpFixtureTool) Description() string     { return "a tool surfaced from a fake MCP server" }
func (t mcpFixtureTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t mcpFixtureTool) Execute(context.Context, apogee.ToolCall) (apogee.ToolResult, error) {
	return apogee.ToolResult{}, nil
}

// mcpFixture wires the two holders a reconnect drives the way the composition root wires them: the
// registry's build recipe folds whatever the MCP holder is carrying NOW. That coupling is the point —
// it is what makes the swap-then-rebuild order observable in the registry the engine is handed, and
// what a reverted swap has to put back.
type mcpFixture struct {
	set   *liveMCP
	tools *liveTools
	built []string // the endpoints the whole set was rebuilt for, in order
	// events is the sink the holder was born over (recordMCPEvents).
	events *mcpEventRecorder
}

// newMCPFixture seeds start as ONE live server named `seed` with an empty config, so a reconnect onto
// any configured set removes it and closes it. connect stands in for one server's dial, handed that
// server as a one-element set, so a test can record its dials as a list of sets.
func newMCPFixture(start mcpSession, endpoint string, connect func([]mcp.ServerConfig) (mcpSession, error)) *mcpFixture {
	return newMCPFixtureWith([]mcpEntry{{config: mcp.ServerConfig{Name: mcpFixtureSeed}, session: start}}, endpoint, connect)
}

// mcpFixtureSeed is the name newMCPFixture's start session is held under.
const mcpFixtureSeed = "seed"

// newMCPFixtureWith is newMCPFixture over the live entries a test names, for a test whose intent needs
// a server the reconnect CHANGES or leaves alone rather than one it removes.
func newMCPFixtureWith(entries []mcpEntry, endpoint string, connect func([]mcp.ServerConfig) (mcpSession, error)) *mcpFixture {
	return newMCPFixtureDialling(entries, endpoint,
		func(_ context.Context, server mcp.ServerConfig, _, _ []string) (mcpSession, error) {
			return connect([]mcp.ServerConfig{server})
		})
}

// newMCPFixtureDialling is newMCPFixtureWith over the whole connect seam, for a test that needs the
// dial's context — a dial held open until it is cancelled.
func newMCPFixtureDialling(entries []mcpEntry, endpoint string, connect mcpConnect) *mcpFixture {
	f := &mcpFixture{events: &mcpEventRecorder{}}
	f.set = startHeldMCP(entries, connect, f.events)
	f.events.set = f.set
	f.tools = newLiveTools(apogee.NewToolRegistry(), toolSetSpec{endpoint: endpoint}, func(spec toolSetSpec) *apogee.ToolRegistry {
		f.built = append(f.built, spec.endpoint)
		registry := apogee.NewToolRegistry()
		for _, tool := range f.set.tools() {
			// The fixture names its own tools, so the only registration that can fail is one this
			// test wrote wrong — and then the Lookup assertions below say so in the caller's terms.
			_ = registry.Register(tool)
		}
		return registry
	})
	return f
}

// startHeldMCP is startLiveMCP over entries as the sessions startup opens — its dial hands each
// server its entry's session, and it offers no login — with connect for every later dial and sink
// for the holder's Events. A set that fails validation is a fixture written wrong, so it panics.
func startHeldMCP(entries []mcpEntry, connect mcpConnect, sink apogee.EventSink) *liveMCP {
	servers := make([]mcp.ServerConfig, 0, len(entries))
	for _, entry := range entries {
		servers = append(servers, entry.config)
	}
	set, _, err := startLiveMCP(context.Background(), servers, mcpGuard(nil, nil), heldMCPStartup(entries), connect, sink)
	if err != nil {
		panic("startHeldMCP: " + err.Error())
	}
	return set
}

// heldMCPStartup is a startup recipe that offers no login and whose dial hands each server the
// session its entry holds.
func heldMCPStartup(entries []mcpEntry) mcpStartupDial {
	sessions := make(map[string]mcpSession, len(entries))
	for _, entry := range entries {
		sessions[entry.config.Name] = entry.session
	}
	return mcpStartupDial{
		dial: func(_ context.Context, server mcp.ServerConfig, _, _ []string) (mcpSession, error) {
			return sessions[server.Name], nil
		},
	}
}

// drainMCP is what the idle point does with a request, inline: it takes the queued dial jobs
// (takeWork), runs each, commits, and joins every close liveMCP queued before it returns, so a test
// reads a session's state after it race-free.
func drainMCP(t *testing.T, set *liveMCP, tools *liveTools, engine settingsEngine) ([]mcpOutcome, error) {
	t.Helper()
	for _, job := range set.takeWork() {
		job.run(context.Background())
	}
	outcomes, err := set.commit(tools, engine)
	set.closes.Wait()
	return outcomes, err
}

// requestAndDrainMCP is a whole reconnect inline: it requests servers under the url-safety lists the
// live tool set is on, with the retry-failed flag (liveMCP.request), then drains the dials it queued
// (drainMCP). The error is the request's refusal or the commit's.
func requestAndDrainMCP(t *testing.T, set *liveMCP, servers []mcp.ServerConfig, tools *liveTools, engine settingsEngine) ([]mcpOutcome, error) {
	t.Helper()
	spec := tools.built()
	if err := set.request(servers, mcpGuard(spec.allowHosts, spec.denyHosts), true); err != nil {
		return nil, err
	}
	return drainMCP(t, set, tools, engine)
}

// toolNames is what a set advertises, for an assertion about WHICH connections a holder is on.
func toolNames(tools []apogee.Tool) []string {
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name())
	}
	return names
}

// mcpServersFixture is the `mcp-servers:` block a reconnect re-reads — the one place the new set
// comes from, since a list of server blocks is a shape no single string spells.
const mcpServersFixture = "mcp-servers:\n" +
	"  - name: docs\n" +
	"    transport: streamable-http\n" +
	"    endpoint: https://mcp.example.com/\n"

// resolvedMCPServer is the server named name as the config file at path resolves it — the config a
// live entry dialled from that file would carry, so a request over the same file diffs it unchanged.
func resolvedMCPServer(t *testing.T, path, name string) mcp.ServerConfig {
	t.Helper()
	options, err := config.LoadFileConfig(path, os.ReadFile, func(string) {})
	if err != nil {
		t.Fatalf("load %s: %v", path, err)
	}
	for _, server := range options.MCPServers {
		if server.Name == name {
			return server
		}
	}
	t.Fatalf("%s names no mcp server %q", path, name)
	return mcp.ServerConfig{}
}

// assertFiringScratchDir pins the pair every Driver's Firing composition owes the run it raises:
// a record id minted BEFORE the run, a scratch dir that is that id's own dir under this Driver's
// scratch root, and a dir that actually exists 0700 — a path the confinement box advertises as
// writable has to be there when the first tool call reaches for it, and scratch may hold anything
// the run was working on. Shared by the three Driver composition tests so the invariant is stated
// once rather than three times.
func assertFiringScratchDir(t *testing.T, recordID, dir, root string) {
	t.Helper()

	if recordID == "" {
		t.Fatal("the firing named no record id; want one minted up front so its scratch dir can carry that name")
	}
	if want := filepath.Join(root, recordID); dir != want {
		t.Fatalf("the firing's scratch dir = %q, want %q — the dir and the record must share one name, "+
			"which is what puts the dir on the sessions' own 14-day sweep", dir, want)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("the firing's scratch dir was named but not created: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("the firing's scratch dir %q is not a directory", dir)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Errorf("the firing's scratch dir is mode %v, want 0700", info.Mode().Perm())
	}
}

// fakeSwitcher stands in for the Agent at the one method a move calls, recording every spec it was
// handed so a test can prove the wire moved — or, more often, that it did NOT.
type fakeSwitcher struct {
	specs []apogee.UpstreamSpec
	err   error
}

func (f *fakeSwitcher) SwitchUpstream(spec apogee.UpstreamSpec) error {
	if f.err != nil {
		return f.err
	}
	f.specs = append(f.specs, spec)
	return nil
}

// fakeStamper stands in for the session host at the metadata half of a move: models and windows
// record each SetModel's pair, in call order.
type fakeStamper struct {
	models  []string
	windows []int
}

func (f *fakeStamper) SetModel(model string, window int) {
	f.models = append(f.models, model)
	f.windows = append(f.windows, window)
}

// validCfg is the minimum Config that constructs (Endpoint/Model/Events). It installs the
// real Bridge sink — the same delegate the binary wires — so the buildAgent tests exercise
// production wiring, not a stand-in. The endpoint is never dialled at construction, so a
// placeholder URL is fine.
func validCfg(t *testing.T) apogee.Config {
	t.Helper()
	return apogee.Config{
		Dial:         apogee.Dial{Endpoint: "http://127.0.0.1:1111"},
		Model:        "fake",
		Mode:         apogee.ModeAskBefore,
		Events:       tui.NewBridge().Sink(),
		WorkspaceDir: t.TempDir(),
	}
}
