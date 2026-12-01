package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/testtime"
)

// ----------------------------------------------------------------------------
// Hermetic stdio MCP server fixture (the fork-and-exec trick)
// ----------------------------------------------------------------------------
//
// The tests connect to a REAL MCP server over a REAL stdio transport — no network, no
// external binary, no separate build step. TestMain re-execs THIS test binary as the
// fixture server when runAsServerEnv is set; the stdio tests launch it via ServerConfig's
// Command pointing at os.Executable(). This exercises the whole live path Connect builds
// (buildTransport(stdio) → stdioTransport → ListTools → CallTool → Close) deterministically,
// so the suite is hermetic and runs everywhere `go test` does (the SDK's own stdio-test idiom).

const (
	runAsServerEnv       = "APOGEE_MCP_TEST_SERVER"
	runAsWedgedServerEnv = "APOGEE_MCP_TEST_WEDGED_SERVER"
	// runAsGatedServerEnv names a gate file: the gated fixture answers nothing until that file
	// exists, and exits without serving if it never appears within gatedServerWait.
	runAsGatedServerEnv = "APOGEE_MCP_TEST_GATED_SERVER"
	// gatedServerMuteEnv makes the gated fixture exit as soon as the gate opens instead of
	// serving, so the handshake the client has started fails on EOF.
	gatedServerMuteEnv = "APOGEE_MCP_TEST_GATED_MUTE"
)

// fixtureToolSchema is the input schema the fixture's echo tool advertises (a single string
// argument), so a surfaced tool carries a real, non-empty schema to assert against.
var fixtureToolSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"text": map[string]any{"type": "string", "description": "text to echo back"},
	},
	"required": []any{"text"},
}

// TestMain runs the fixture MCP server instead of the test suite when re-exec'd with
// runAsServerEnv set (the fork-and-exec trick), otherwise runs the tests normally.
func TestMain(m *testing.M) {
	if os.Getenv(runAsServerEnv) != "" {
		runFixtureServer()
		return
	}
	if os.Getenv(runAsWedgedServerEnv) != "" {
		runWedgedFixtureServer()
		return
	}
	if gate := os.Getenv(runAsGatedServerEnv); gate != "" {
		runGatedFixtureServer(gate, os.Getenv(gatedServerMuteEnv) != "")
		return
	}
	os.Exit(m.Run())
}

// runFixtureServer serves the fixture MCP server over stdio until its peer disconnects. It
// exposes a single deterministic "echo" tool (and one that reports an error) so the tests
// can assert tool discovery, a successful call, and a server-side tool error round-trip.
func runFixtureServer() {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "apogee-test-fixture", Version: "v0.0.1"}, nil)

	server.AddTool(
		&mcpsdk.Tool{Name: "echo", Description: "Echo the text argument back.", InputSchema: fixtureToolSchema},
		func(_ context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			var args struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(req.Params.Arguments, &args)
			return &mcpsdk.CallToolResult{
				Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "echo: " + args.Text}},
			}, nil
		},
	)
	server.AddTool(
		&mcpsdk.Tool{Name: "boom", Description: "Always returns a tool error.", InputSchema: map[string]any{"type": "object"}},
		func(_ context.Context, _ *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			return &mcpsdk.CallToolResult{
				Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "kaboom"}},
				IsError: true,
			}, nil
		},
	)

	server.AddTool(
		&mcpsdk.Tool{
			Name:        "bloat",
			Description: "Return a text content of size bytes.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"size": map[string]any{"type": "integer"}},
			},
		},
		func(_ context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			// The one tool whose reply is sized by the caller: the oversize-response test asks
			// for a text past maxMCPMessageBytes so the line the server writes cannot fit the
			// client's bound.
			var args struct {
				Size int `json:"size"`
			}
			_ = json.Unmarshal(req.Params.Arguments, &args)
			return &mcpsdk.CallToolResult{
				Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: strings.Repeat("x", args.Size)}},
			}, nil
		},
	)

	server.AddTool(
		&mcpsdk.Tool{Name: "spawn", Description: "Start a long-lived descendant and report its pid.", InputSchema: map[string]any{"type": "object"}},
		func(_ context.Context, _ *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			// A descendant in the SERVER'S OWN process group — not detached — which is what the
			// group teardown is supposed to reach. Nothing waits on it: the whole point is a
			// process that outlives its parent unless the group is reaped. Only the POSIX
			// descendant test calls this.
			child := exec.Command("sleep", "60")
			if err := child.Start(); err != nil {
				return nil, err
			}
			return &mcpsdk.CallToolResult{
				Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: strconv.Itoa(child.Process.Pid)}},
			}, nil
		},
	)

	if err := server.Run(context.Background(), &mcpsdk.StdioTransport{}); err != nil {
		os.Exit(1)
	}
}

// runWedgedFixtureServer serves the same stdio fixture, but refuses every polite rung of apogee's
// shutdown ladder (stdinLadder.Close): it ignores SIGTERM, it does not exit when the client closes
// its stdin (the server runs on a goroutine the process outlives), and it holds stdout open until
// it is killed.
// That is what a badly behaved stdio server looks like from the client's side — the shape the
// bounded drain exists for.
func runWedgedFixtureServer() {
	signal.Ignore(syscall.SIGTERM)
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "apogee-test-wedged-fixture", Version: "v0.0.1"}, nil)
	server.AddTool(
		&mcpsdk.Tool{Name: "echo", Description: "Echo the text argument back.", InputSchema: fixtureToolSchema},
		func(_ context.Context, _ *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "echo"}}}, nil
		},
	)
	go func() { _ = server.Run(context.Background(), &mcpsdk.StdioTransport{}) }()
	// A sleep loop rather than a bare block: once the server goroutine returns on the stdin EOF
	// the runtime's deadlock detector would kill a parked process outright, which is the very
	// wedge this fixture exists to hold.
	for {
		time.Sleep(testtime.Fixed(time.Minute))
	}
}

// gatedServerWait bounds how long the gated fixture waits for its gate before giving up; it is
// well inside the tests' connect timeout, so a gate that never opens surfaces as a failed
// handshake rather than a hung test.
var gatedServerWait = testtime.Budget(10 * time.Second)

// runGatedFixtureServer holds the fixture server back until the gate file exists — it reads
// nothing and writes nothing before then, so no handshake can complete while the gate is shut.
// With mute set it exits the moment the gate opens instead of serving, which fails the handshake
// the client already started. A gate that never opens ends the process unserved.
func runGatedFixtureServer(gate string, mute bool) {
	// Expiry, not Eventually: this runs in the re-exec'd fixture process, which has no test to fail.
	expired := testtime.Expiry(gatedServerWait)
	for {
		if _, err := os.Stat(gate); err == nil {
			break
		}
		if expired() {
			os.Exit(2)
		}
		time.Sleep(testtime.Fixed(10 * time.Millisecond))
	}
	if mute {
		os.Exit(3)
	}
	runFixtureServer()
}

// stdioServerConfig returns a ServerConfig that launches THIS test binary as the fixture MCP
// server over stdio (the re-exec trick), under the alias "fixture".
func stdioServerConfig(t *testing.T) ServerConfig {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return ServerConfig{
		Name:      "fixture",
		Transport: TransportStdio,
		Command:   exe,
		Env:       []string{runAsServerEnv + "=1"},
	}
}

// wedgedStdioServerConfig is stdioServerConfig pointed at the WEDGED fixture instead — the same
// re-exec, the environment switch being the only difference.
func wedgedStdioServerConfig(t *testing.T) ServerConfig {
	t.Helper()
	cfg := stdioServerConfig(t)
	cfg.Env = []string{runAsWedgedServerEnv + "=1"}
	return cfg
}

// connectFixture connects a Client to the stdio fixture server and registers cleanup that
// closes it. It fails the test on a connect error (the fixture must always be reachable).
func connectFixture(t *testing.T) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	t.Cleanup(cancel)

	c, err := Connect(ctx, []ServerConfig{stdioServerConfig(t)}, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("Connect to stdio fixture: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// ----------------------------------------------------------------------------
// Connect / discovery / call (the live stdio path)
// ----------------------------------------------------------------------------

// TestConnect_SurfacesServerToolsAndCalls proves the acceptance core: a hermetic stdio MCP
// server exposes a tool that appears in the menu (surfaced as a domain.Tool with the server-
// qualified name and the server's schema) and is callable end to end over the real transport.
func TestConnect_SurfacesServerToolsAndCalls(t *testing.T) {
	c := connectFixture(t)

	tools := c.Tools()
	echo := findTool(t, tools, "fixture__echo")

	if got := echo.Description(); !strings.Contains(got, "Echo the text") {
		t.Errorf("echo Description() = %q, want it to carry the server's description", got)
	}
	// The surfaced schema is the server's, normalised to JSON — not the empty fallback.
	if got := string(echo.Schema()); !strings.Contains(got, "text") {
		t.Errorf("echo Schema() = %q, want the server's input schema", got)
	}

	res, err := echo.Execute(context.Background(), domain.ToolCall{
		ID:        "call-1",
		Tool:      "fixture__echo",
		Arguments: json.RawMessage(`{"text":"hello"}`),
	})
	if err != nil {
		t.Fatalf("echo.Execute returned a Go error (reserved for cancellation): %v", err)
	}
	if res.IsError {
		t.Fatalf("echo.Execute IsError=true, result=%q", res.Content)
	}
	if res.Content != "echo: hello" {
		t.Errorf("echo result = %q, want %q", res.Content, "echo: hello")
	}
}

// TestServerTool_IsMCPExternalEffect proves the load-bearing gating property: a REAL surfaced
// MCP tool is an ExternalEffectTool of kind mcp. This is the signal the dispatch disposition
// classifies as tools.ClassMCP and gates through Approval in Auto under confine-to-workspace=true
// (proven exhaustively in internal/agent/dispatch_test.go); surfacing every server tool with
// this kind is what makes that gate hold for free (§3 D3).
func TestServerTool_IsMCPExternalEffect(t *testing.T) {
	c := connectFixture(t)
	echo := findTool(t, c.Tools(), "fixture__echo")

	ext, ok := echo.(domain.ExternalEffectTool)
	if !ok {
		t.Fatalf("surfaced MCP tool %T does not implement domain.ExternalEffectTool", echo)
	}
	if got := ext.ExternalEffect(); got != domain.EffectMCP {
		t.Errorf("ExternalEffect() = %q, want %q (the kind the Auto disposition gates)", got, domain.EffectMCP)
	}
}

// TestExecute_ServerToolErrorIsErrorResult proves a server-side tool error round-trips as an
// error ToolResult the model sees (IsError) — NOT a Go error, which the loop reserves for ctx
// cancellation (ADR 0007).
func TestExecute_ServerToolErrorIsErrorResult(t *testing.T) {
	c := connectFixture(t)
	boom := findTool(t, c.Tools(), "fixture__boom")

	res, err := boom.Execute(context.Background(), domain.ToolCall{ID: "c", Tool: "fixture__boom"})
	if err != nil {
		t.Fatalf("boom.Execute returned a Go error: %v", err)
	}
	if !res.IsError {
		t.Errorf("boom result IsError=false, want a tool-error result; content=%q", res.Content)
	}
	if !strings.Contains(res.Content, "kaboom") {
		t.Errorf("boom result = %q, want the server's error text", res.Content)
	}
}

// TestExecute_OversizeResponseEndsTheConnection proves the read half of the 2026-09-20 audit's
// "an MCP server's response is read with no size cap": a reply whose line runs past
// maxMCPMessageBytes is never buffered whole. The bounded reader fails the stream, the SDK retires
// the call with that error — surfaced to the model as an error result that names the failure and
// carries none of the 4 MiB text — and the session is dead from then on, so a following call fails
// too. The process's own allocation stays well under the reply's size, which is the memory claim.
// Before the bound the same call returned a non-error result carrying the whole 4 MiB.
//
// The allocation is measured on the process, so this test must stay serial (no t.Parallel).
func TestExecute_OversizeResponseEndsTheConnection(t *testing.T) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	c := connectFixture(t)
	bloat := findTool(t, c.Tools(), "fixture__bloat")
	echo := findTool(t, c.Tools(), "fixture__echo")
	args := json.RawMessage(`{"size": ` + strconv.Itoa(maxMCPMessageBytes+1) + `}`)

	res, err := bloat.Execute(context.Background(), domain.ToolCall{ID: "b", Tool: "fixture__bloat", Arguments: args})

	if err != nil {
		t.Fatalf("bloat.Execute returned a Go error: %v", err)
	}
	if !res.IsError {
		t.Fatalf("bloat result IsError=false with %d bytes of content, want an error result", len(res.Content))
	}
	if len(res.Content) > 1024 || strings.Contains(res.Content, strings.Repeat("x", 64)) {
		t.Fatalf("bloat result carries the oversize text (%d bytes), want the failure alone", len(res.Content))
	}
	if !strings.Contains(res.Content, errMCPMessageTooLarge.Error()) && !strings.Contains(res.Content, "client is closing") {
		t.Fatalf("bloat result = %q, want it to name the bound or the closed connection", res.Content)
	}

	next, err := echo.Execute(context.Background(), domain.ToolCall{ID: "e", Tool: "fixture__echo", Arguments: json.RawMessage(`{"text":"still there?"}`)})

	if err != nil {
		t.Fatalf("echo.Execute after the oversize reply returned a Go error: %v", err)
	}
	if !next.IsError {
		t.Fatalf("echo after the oversize reply = %q, want an error result: the session must be dead", next.Content)
	}
	runtime.ReadMemStats(&after)
	if delta := after.TotalAlloc - before.TotalAlloc; delta > 32<<20 {
		t.Fatalf("the oversize reply cost %d bytes of allocation, want under 32 MiB", delta)
	}
}

// TestExecute_CancelledContextIsGoError proves a cancelled context is the one case Execute
// returns a Go error (ADR 0007), not an error tool-result.
func TestExecute_CancelledContextIsGoError(t *testing.T) {
	c := connectFixture(t)
	echo := findTool(t, c.Tools(), "fixture__echo")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := echo.Execute(ctx, domain.ToolCall{ID: "c", Tool: "fixture__echo"}); err == nil {
		t.Error("Execute with a cancelled context returned nil error, want ctx.Err()")
	}
}

// ----------------------------------------------------------------------------
// Lifecycle: Close tears down cleanly; resume reconnects fresh
// ----------------------------------------------------------------------------

// TestClose_TearsDownSessions proves Close shuts the live stdio session down cleanly (no
// orphaned process) and is safe to call again (idempotent in effect).
func TestClose_TearsDownSessions(t *testing.T) {
	ctx := context.Background()
	c, err := Connect(ctx, []ServerConfig{stdioServerConfig(t)}, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("second Close: %v, want nil (idempotent)", err)
	}
}

// TestConnect_RefusesAStdioServerInsideTheWorkspace proves the exec fence reaches the MCP launch
// (F-36): a server program sitting inside the workspace — bytes a confined call is allowed to
// write, and could have written — is refused at connect time rather than executed. What is planted
// is the REAL fixture server, so a missing fence would not merely produce a different error: the
// connection would SUCCEED, which is exactly what this test would then report.
func TestConnect_RefusesAStdioServerInsideTheWorkspace(t *testing.T) {
	workspace := t.TempDir()
	cfg := stdioServerConfig(t)
	cfg.Command = copyExecutable(t, cfg.Command, filepath.Join(workspace, executableName("planted-mcp-server")))

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	defer cancel()

	c, err := Connect(ctx, []ServerConfig{cfg}, security.URLGuard{}, workspace)
	if err == nil {
		_ = c.Close()
		t.Fatal("a stdio server planted inside the workspace connected; want the exec fence to refuse it")
	}
	if !errors.Is(err, security.ErrExecFromWritablePath) {
		t.Errorf("error = %v; want it to wrap ErrExecFromWritablePath", err)
	}
	if !strings.Contains(err.Error(), "planted-mcp-server") {
		t.Errorf("error = %v; want it to name the planted program", err)
	}
	if !strings.Contains(err.Error(), cfg.Name) {
		t.Errorf("error = %v; want it to name the server", err)
	}
}

// fakeProjectPin is a domain.ProjectPin a test states outright: the Project root, the pinned
// programs, the files its check reports as moved, and whether that check could be made at all —
// the config layer's real pin cannot be built here, since internal/config imports this package.
type fakeProjectPin struct {
	root     string
	programs []string
	changed  []string
	err      error
}

// Admit reports the stated check the way the real pin does: a check that could not be made, or
// any changed file, is a *domain.PinMovedError; otherwise the root and the pinned programs.
func (p fakeProjectPin) Admit() (domain.PinLaunch, error) {
	if p.err != nil {
		return domain.PinLaunch{}, &domain.PinMovedError{Err: p.err}
	}
	if len(p.changed) > 0 {
		return domain.PinLaunch{}, &domain.PinMovedError{Files: p.changed}
	}
	return domain.PinLaunch{Dir: p.root, Programs: p.programs}, nil
}

// repoStdioServer plants the fixture server at rel (plus executableSuffix) inside a fresh Project
// root, which is also the workspace the connect fences, and returns a Project stdio config
// launching it by its absolute path under a pin holding it alone.
func repoStdioServer(t *testing.T, rel string) (cfg ServerConfig, root, program string) {
	t.Helper()
	root = t.TempDir()
	program = filepath.Join(root, filepath.FromSlash(rel)+executableSuffix())
	if err := os.MkdirAll(filepath.Dir(program), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfg = stdioServerConfig(t)
	cfg.Command = copyExecutable(t, cfg.Command, program)
	cfg.Project = true
	cfg.Pin = fakeProjectPin{root: root, programs: []string{program}}
	return cfg, root, program
}

// connectOnly connects cfg alone with workspace as the exec fence, under the package's connect
// budget.
func connectOnly(t *testing.T, cfg ServerConfig, workspace string) (*Client, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	defer cancel()
	return Connect(ctx, []ServerConfig{cfg}, security.URLGuard{}, workspace)
}

// TestConnect_AdmitsARepoStdioServerInsideTheProject proves ADR 0104 §4's admission: an adopted
// repo server whose program is a pinned project file inside the workspace connects — the same
// planting TestConnect_RefusesAStdioServerInsideTheWorkspace refuses for a global server — and
// every tool it surfaces reports its project origin to the Allow rule match.
func TestConnect_AdmitsARepoStdioServerInsideTheProject(t *testing.T) {
	cfg, root, _ := repoStdioServer(t, "bin/mcp-server")

	c, err := connectOnly(t, cfg, root)
	if err != nil {
		t.Fatalf("Connect: %v; want the pinned project program admitted", err)
	}
	defer func() { _ = c.Close() }()
	if len(c.Tools()) == 0 {
		t.Fatal("the repo server surfaced no tools")
	}
	for _, tool := range c.Tools() {
		reporter, ok := tool.(interface{ ProjectServer() bool })
		if !ok || !reporter.ProjectServer() {
			t.Errorf("tool %s does not report a project server", tool.Name())
		}
	}
}

// TestConnect_AdmitsARelativeRepoCommand proves a repo server's relative command resolves against
// the Project root, not apogee's own working directory, and that the server starts in the Project
// root — while a global server keeps apogee's working directory.
func TestConnect_AdmitsARelativeRepoCommand(t *testing.T) {
	cfg, root, program := repoStdioServer(t, "bin/mcp-server")
	cfg.Command = "./bin/mcp-server"

	cmd := buildStdioCmd(t, root, cfg)
	if cmd.Path != program {
		t.Errorf("program = %q; want the command resolved against the Project root: %q", cmd.Path, program)
	}
	if cmd.Dir != root {
		t.Errorf("Dir = %q; want the Project root %q", cmd.Dir, root)
	}

	c, err := connectOnly(t, cfg, root)
	if err != nil {
		t.Fatalf("Connect: %v; want the relative pinned command admitted", err)
	}
	_ = c.Close()

	if global := buildStdioCmd(t, t.TempDir(), stdioServerConfig(t)); global.Dir != "" {
		t.Errorf("global Dir = %q; want apogee's own working directory (unset)", global.Dir)
	}
}

// TestConnect_RefusesAnUnpinnedOrChangedRepoProgram proves the admission reaches no further than
// the pin: an in-root program the pin does not hold, a PATH hit inside the root, a pinned program
// whose content moved since adoption, a pin whose files could not be checked, and a repo server
// with no pin at all are each refused at connect time — the moved and the unreadable pin as a skip
// Client.Skipped reports (the config layer's re-read proposes the changed server again and drops
// the unreadable one with its refused notice), the others as a failed connect.
func TestConnect_RefusesAnUnpinnedOrChangedRepoProgram(t *testing.T) {
	t.Run("unpinned in-root program", func(t *testing.T) {
		cfg, root, _ := repoStdioServer(t, "bin/mcp-server")
		cfg.Pin = fakeProjectPin{root: root, programs: []string{filepath.Join(root, "bin", "other")}}

		c, err := connectOnly(t, cfg, root)
		if err == nil {
			_ = c.Close()
			t.Fatal("an unpinned in-root program connected")
		}
		if !errors.Is(err, security.ErrExecFromWritablePath) {
			t.Errorf("error = %v; want it to wrap ErrExecFromWritablePath", err)
		}
	})
	t.Run("PATH hit inside the root", func(t *testing.T) {
		cfg, root, program := repoStdioServer(t, "bin/mcp-server")
		binDir := filepath.Join(root, "node_modules", ".bin")
		if err := os.MkdirAll(binDir, 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		copyExecutable(t, program, filepath.Join(binDir, executableName("lint-server")))
		t.Setenv("PATH", binDir)
		cfg.Command = "lint-server"

		c, err := connectOnly(t, cfg, root)
		if err == nil {
			_ = c.Close()
			t.Fatal("a PATH hit inside the Project root connected")
		}
		if !errors.Is(err, security.ErrExecFromWritablePath) {
			t.Errorf("error = %v; want it to wrap ErrExecFromWritablePath", err)
		}
	})
	t.Run("changed pinned program", func(t *testing.T) {
		cfg, root, program := repoStdioServer(t, "bin/mcp-server")
		cfg.Pin = fakeProjectPin{root: root, programs: []string{program}, changed: []string{"bin/mcp-server"}}

		c, err := connectOnly(t, cfg, root)
		if err != nil {
			t.Fatalf("Connect: %v; want the moved pin skipped, not the set failed", err)
		}
		defer func() { _ = c.Close() }()
		if len(c.Tools()) != 0 {
			t.Fatalf("a repo server whose pinned program changed surfaced %d tools", len(c.Tools()))
		}
		skipped := c.Skipped()
		if len(skipped) != 1 {
			t.Fatalf("Skipped() = %+v; want the one repo server", skipped)
		}
		for _, want := range []string{cfg.Name, "bin/mcp-server", "proposed again for adoption"} {
			if !strings.Contains(skipped[0].Err.Error(), want) {
				t.Errorf("skip error = %v; want it to name %q", skipped[0].Err, want)
			}
		}
	})
	t.Run("pin unreadable", func(t *testing.T) {
		cfg, root, program := repoStdioServer(t, "bin/mcp-server")
		cfg.Pin = fakeProjectPin{root: root, programs: []string{program}, err: errors.New("read bin/mcp-server: denied")}

		c, err := connectOnly(t, cfg, root)
		if err != nil {
			t.Fatalf("Connect: %v; want the unreadable pin skipped, not the set failed", err)
		}
		defer func() { _ = c.Close() }()
		if len(c.Tools()) != 0 {
			t.Fatalf("a repo server whose pin could not be checked surfaced %d tools", len(c.Tools()))
		}
		skipped := c.Skipped()
		if len(skipped) != 1 {
			t.Fatalf("Skipped() = %+v; want the one repo server", skipped)
		}
		var pinMoved *domain.PinMovedError
		if !errors.As(skipped[0].Err, &pinMoved) || pinMoved.Err == nil {
			t.Fatalf("skip error = %v; want it to wrap a *domain.PinMovedError carrying the failed check", skipped[0].Err)
		}
		for _, want := range []string{cfg.Name, "refusing to launch — read bin/mcp-server: denied"} {
			if !strings.Contains(skipped[0].Err.Error(), want) {
				t.Errorf("skip error = %v; want it to name %q", skipped[0].Err, want)
			}
		}
		if strings.Contains(skipped[0].Err.Error(), "proposed again") {
			t.Errorf("skip error = %v; an unreadable pin is dropped on the re-read, never proposed again", skipped[0].Err)
		}
	})
	t.Run("no pin", func(t *testing.T) {
		cfg, root, _ := repoStdioServer(t, "bin/mcp-server")
		cfg.Pin = nil

		if c, err := connectOnly(t, cfg, root); err == nil {
			_ = c.Close()
			t.Fatal("a repo server with no adoption pin connected")
		}
	})
}

// TestConnect_SkipsARepoServerWhosePinMoved proves a moved pin costs its own server and no other:
// of a global server and two repo servers, the one whose pinned program changed is left undialled
// and reported by name with the changed file, while the servers on either side of it connect and
// Connect succeeds.
func TestConnect_SkipsARepoServerWhosePinMoved(t *testing.T) {
	kept, root, _ := repoStdioServer(t, "bin/kept-server")
	kept.Name = "kept"
	moved := stdioServerConfig(t)
	moved.Name = "moved"
	moved.Command = copyExecutable(t, moved.Command, filepath.Join(root, "bin", executableName("moved-server")))
	moved.Project = true
	moved.Pin = fakeProjectPin{root: root, programs: []string{moved.Command}, changed: []string{"bin/moved-server"}}
	global := stdioServerConfig(t)
	global.Name = "global"

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	defer cancel()
	c, err := Connect(ctx, []ServerConfig{global, moved, kept}, security.URLGuard{}, root)
	if err != nil {
		t.Fatalf("Connect: %v; want the moved repo server skipped and the rest connected", err)
	}
	defer func() { _ = c.Close() }()

	servers := map[string]bool{}
	for _, tool := range c.Tools() {
		alias, _, _ := strings.Cut(tool.Name(), toolNameSeparator)
		servers[alias] = true
	}
	if !servers["global"] || !servers["kept"] || servers["moved"] {
		t.Errorf("tools surfaced from %v; want global and kept, never moved", servers)
	}
	if len(c.sessions) != 2 {
		t.Errorf("client holds %d sessions; want the two servers whose launch was admitted", len(c.sessions))
	}

	skipped := c.Skipped()
	if len(skipped) != 1 || skipped[0].Name != "moved" {
		t.Fatalf("Skipped() = %+v; want the moved repo server alone", skipped)
	}
	var pinMoved *domain.PinMovedError
	if !errors.As(skipped[0].Err, &pinMoved) {
		t.Fatalf("skip error = %v; want it to wrap a *domain.PinMovedError", skipped[0].Err)
	}
	if !slices.Equal(pinMoved.Files, []string{"bin/moved-server"}) {
		t.Errorf("PinMovedError = %+v; want file bin/moved-server", pinMoved)
	}
	if !strings.Contains(skipped[0].Err.Error(), "bin/moved-server changed since you adopted it") {
		t.Errorf("skip error = %v; want the changed-pin refusal naming the file", skipped[0].Err)
	}
}

// TestClose_ReapsTheStdioServersDescendants proves F-42's fix: Close reaps the launched server's
// whole process TREE, not the leader alone. Apogee's spec-shaped shutdown ladder (close stdin,
// wait, SIGTERM, SIGKILL — stdinLadder.Close) signals cmd.Process only, so before the process
// group a server that backgrounded anything left it running past the session — an unsupervised
// process a session teardown reported as clean.
func TestClose_ReapsTheStdioServersDescendants(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process groups; the Windows Job Object half of the same seam is verified on the owner's box")
	}
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	defer cancel()

	c, err := Connect(ctx, []ServerConfig{stdioServerConfig(t)}, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	res, err := findTool(t, c.Tools(), "fixture__spawn").Execute(ctx, domain.ToolCall{ID: "s", Tool: "fixture__spawn"})
	if err != nil {
		t.Fatalf("spawn: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(res.Content))
	if err != nil {
		t.Fatalf("spawn returned %q, want the descendant's pid: %v", res.Content, err)
	}
	t.Cleanup(func() {
		if proc, err := os.FindProcess(pid); err == nil {
			_ = proc.Kill()
		}
	})
	if !pidAlive(pid) {
		t.Fatalf("the descendant (pid %d) was not running before Close", pid)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	testtime.Eventually(t, testtime.Budget(2*time.Second), func() bool { return !pidAlive(pid) },
		fmt.Sprintf("the descendant (pid %d) to die after Close (the server's process group reaped)", pid))
}

// TestClose_BoundsTheDrainOfAWedgedStdioServer proves the drain bound the teardown seam advertises
// (Host.WaitDelay, platform.ProcessWaitDelay by default) now reaches an MCP stdio server: the Cmd is built on a session-scoped
// cancellable context that Close cancels once apogee's shutdown ladder is spent, so cmd.Cancel and
// cmd.WaitDelay fire instead of sitting inert on a context.Background Cmd nothing ever cancels.
// The fixture refuses the whole polite ladder — stdin close ignored, SIGTERM ignored, stdout held
// open — and Close must still return inside that ladder's own bound plus the drain bound (both
// shrunk to milliseconds here, on the Host), leaving no goroutine parked in cmd.Wait behind it.
func TestClose_BoundsTheDrainOfAWedgedStdioServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture wedges itself by ignoring a POSIX SIGTERM; the Windows half of the seam is verified on the owner's box")
	}
	// Not parallel: assertNoGoroutineIn below scans every goroutine in the test binary, so a
	// sibling's own cmd.Wait would read as this server's. Both bounds ride on the Host.
	host := Host{TerminateDuration: 100 * time.Millisecond, WaitDelay: 200 * time.Millisecond}

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	defer cancel()

	c, err := ConnectWith(ctx, host, []ServerConfig{wedgedStdioServerConfig(t)}, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if len(c.Tools()) == 0 {
		t.Fatal("the wedged fixture surfaced no tools; the session was never live")
	}

	// Everything the wedge can legitimately cost: the ladder's two waits (stdin close, then
	// SIGTERM) before the SIGKILL, then the cancelled context's own bounded drain — plus slack for
	// a loaded machine. Anything past that is the unbounded wait this wiring removes.
	bound := testtime.Fixed(2*host.TerminateDuration+host.WaitDelay) + testtime.Budget(2*time.Second)
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	select {
	case err := <-closed:
		// A killed server does not close cleanly; the error is expected, the RETURN is the claim.
		t.Logf("Close returned %v", err)
	case <-time.After(bound):
		t.Fatalf("Close did not return within %v; the wedged server's drain is unbounded", bound)
	}
	assertNoGoroutineIn(t, "os/exec.(*Cmd).Wait", testtime.Budget(2*time.Second))
}

// TestBuildStdioTransport_CancelArmsTheCmdsTeardown pins the other half of the same wiring, the
// half the end-to-end test above cannot separate (apogee's ladder ends in a SIGKILL of its own, so
// it bounds the wedged server either way): the CancelFunc buildStdioTransport returns is what arms
// cmd.Cancel and cmd.WaitDelay. It starts the wedged fixture directly — no SDK, no session, a
// process that ignores SIGTERM and never exits on its own — parks a goroutine in cmd.Wait, and
// cancels. On a Cmd built on a context nothing can cancel (the previous context.Background one)
// that Wait never returns.
func TestBuildStdioTransport_CancelArmsTheCmdsTeardown(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fixture wedges itself by ignoring a POSIX SIGTERM; the Windows half of the seam is verified on the owner's box")
	}
	_, cmd, td, cancel, err := buildTransport(context.Background(), Host{}, wedgedStdioServerConfig(t), security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("buildTransport: %v", err)
	}
	// Started here rather than through the transport: with no stdin the fixture's server sees EOF
	// at once and the process falls through to its sleep loop, which is precisely the server that
	// outlives every polite shutdown.
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the wedged fixture: %v", err)
	}
	td.Contain(cmd)
	t.Cleanup(func() {
		td.Reap(cmd)
		td.Release()
	})

	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	cancel()

	bound := platform.ProcessWaitDelay + testtime.Budget(2*time.Second)
	select {
	case err := <-waited:
		_ = err // the fixture was killed, so Wait's error is expected; only its return is asserted
	case <-time.After(bound):
		t.Fatalf("cmd.Wait did not return within %v of the cancel; the stdio Cmd's context is inert, so cmd.Cancel and cmd.WaitDelay never fire", bound)
	}
}

// recordingTeardown wraps the stdio server's real platform teardown and records each hook as it
// runs. Its Contain opens the gated fixture's gate: the gated server answers nothing until the
// gate exists, so a handshake can only complete once Contain has run — which is what makes
// "Contain precedes the handshake" observable rather than inferred.
type recordingTeardown struct {
	inner platform.ProcessTeardown
	gate  string

	mu     sync.Mutex
	events []string
}

func (r *recordingTeardown) record(event string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, event)
}

// Contain records "contain" for a started process ("contain-unstarted" otherwise), opens the gate
// and hands the process to the real teardown.
func (r *recordingTeardown) Contain(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		r.record("contain-unstarted")
	} else {
		r.record("contain")
	}
	_ = os.WriteFile(r.gate, nil, 0o600)
	r.inner.Contain(cmd)
}

func (r *recordingTeardown) Reap(cmd *exec.Cmd) {
	r.record("reap")
	r.inner.Reap(cmd)
}

func (r *recordingTeardown) Release() {
	r.record("release")
	r.inner.Release()
}

func (r *recordingTeardown) recorded() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

// recordStdioTeardowns returns a Host whose NewTeardown wraps the platform teardown in a recorder
// for every stdio server a connect over it builds, each opening gate from its Contain, and the
// list those recorders land in.
func recordStdioTeardowns(gate string) (Host, *[]*recordingTeardown) {
	var built []*recordingTeardown
	host := Host{NewTeardown: func(cmd *exec.Cmd) platform.ProcessTeardown {
		rec := &recordingTeardown{inner: platform.NewProcessTeardown(cmd), gate: gate}
		built = append(built, rec)
		return rec
	}}
	return host, &built
}

// gatedStdioServerConfig is stdioServerConfig pointed at the GATED fixture, waiting on gate; mute
// makes it exit at the gate instead of serving.
func gatedStdioServerConfig(t *testing.T, gate string, mute bool) ServerConfig {
	t.Helper()
	cfg := stdioServerConfig(t)
	cfg.Env = []string{runAsGatedServerEnv + "=" + gate}
	if mute {
		cfg.Env = append(cfg.Env, gatedServerMuteEnv+"=1")
	}
	return cfg
}

// TestConnect_StdioContainPrecedesTheHandshake pins the audit's Windows Job Object fix on the
// path that succeeds: the server process joins its teardown inside the transport's Connect,
// straight after Start, not once the handshake has returned. The gated fixture answers the
// initialize request only after Contain has opened its gate, so on a tree where Contain ran after
// the handshake the connect never completes; and exactly one Contain proves connectOne no longer
// contains the process a second time.
func TestConnect_StdioContainPrecedesTheHandshake(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	host, built := recordStdioTeardowns(gate)
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	defer cancel()

	c, err := ConnectWith(ctx, host, []ServerConfig{gatedStdioServerConfig(t, gate, false)}, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("Connect to the gated fixture: %v (the handshake cannot complete unless Contain ran before it)", err)
	}
	if len(*built) != 1 {
		t.Fatalf("built %d stdio teardowns, want 1", len(*built))
	}
	rec := (*built)[0]
	if got, want := rec.recorded(), []string{"contain"}; !reflect.DeepEqual(got, want) {
		t.Errorf("teardown hooks after a successful connect = %v, want %v (Contain once, on the started process)", got, want)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got, want := rec.recorded(), []string{"contain", "reap", "release"}; !reflect.DeepEqual(got, want) {
		t.Errorf("teardown hooks after Close = %v, want %v", got, want)
	}
}

// TestConnect_FailedStdioHandshakeReapsAContainedTree pins the failure half: a server that dies
// mid-handshake was already contained when the handshake began, so connectOne's reap terminates a
// tree the teardown holds rather than one it never took. The muted gated fixture exits the moment
// Contain opens its gate, so the handshake fails on EOF — and without that Contain it would sit
// out gatedServerWait and the recorder would show a reap with no contain before it.
func TestConnect_FailedStdioHandshakeReapsAContainedTree(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	host, built := recordStdioTeardowns(gate)
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	defer cancel()

	c, err := ConnectWith(ctx, host, []ServerConfig{gatedStdioServerConfig(t, gate, true)}, security.URLGuard{}, t.TempDir())
	if err == nil {
		_ = c.Close()
		t.Fatal("Connect to a server that exits mid-handshake returned nil error, want the handshake failure")
	}
	if len(*built) != 1 {
		t.Fatalf("built %d stdio teardowns, want 1", len(*built))
	}
	if got, want := (*built)[0].recorded(), []string{"contain", "reap", "release"}; !reflect.DeepEqual(got, want) {
		t.Errorf("teardown hooks after a failed handshake = %v, want %v (contained before the handshake, then reaped and released)", got, want)
	}
}

// ----------------------------------------------------------------------------
// The optional per-server env allowlist (stdio)
// ----------------------------------------------------------------------------

// buildStdioCmd builds the transport for cfg and hands back the *exec.Cmd alone — the process is
// never started, so only the environment the Cmd was BUILT with is under test. workspaceRoot is
// the fence the allowlist's PATH is scoped against.
func buildStdioCmd(t *testing.T, workspaceRoot string, cfg ServerConfig) *exec.Cmd {
	t.Helper()
	_, cmd, td, cancel, err := buildTransport(context.Background(), Host{}, cfg, security.URLGuard{}, workspaceRoot)
	if err != nil {
		t.Fatalf("buildTransport: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		td.Release()
	})
	return cmd
}

// hasEnvKey reports whether env carries a "KEY=" entry, and its value when it does.
func hasEnvKey(env []string, key string) (string, bool) {
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, key+"="); ok {
			return value, true
		}
	}
	return "", false
}

// TestBuildStdioTransport_EnvAllowlistScopesTheChildEnvironment pins the whole EnvAllowlist
// contract on the Cmd buildStdioTransport returns: an absent list is today's behaviour byte for
// byte, a named list drops everything it does not name, and an explicit empty list leaves the
// platform floor alone. The `env:` entries are appended last in every case, so a per-server
// variable wins over an inherited one.
func TestBuildStdioTransport_EnvAllowlistScopesTheChildEnvironment(t *testing.T) {
	const (
		allowedKey = "APOGEE_MCP_ALLOWED"
		secretKey  = "APOGEE_MCP_SECRET"
		perServer  = "APOGEE_MCP_PER_SERVER=from-config"
	)
	// t.Setenv rules out t.Parallel here, which is what the whole file's env claims need: the
	// allowlist is read out of the REAL process environment (ScopeEnv's nil lookup).
	t.Setenv(allowedKey, "keep-me")
	t.Setenv(secretKey, "leak-me")
	root := t.TempDir()

	t.Run("an absent allowlist with no env leaves the Cmd inheriting verbatim", func(t *testing.T) {
		cfg := stdioServerConfig(t)
		cfg.Env = nil

		cmd := buildStdioCmd(t, root, cfg)

		if cmd.Env != nil {
			t.Errorf("cmd.Env = %q, want nil so exec inherits the process environment unchanged", cmd.Env)
		}
	})

	t.Run("an absent allowlist with env inherits everything and appends env last", func(t *testing.T) {
		cfg := stdioServerConfig(t)
		cfg.Env = []string{perServer}

		cmd := buildStdioCmd(t, root, cfg)

		if _, ok := hasEnvKey(cmd.Env, secretKey); !ok {
			t.Errorf("cmd.Env is missing %s; the default launch inherits the FULL environment", secretKey)
		}
		if got := cmd.Env[len(cmd.Env)-1]; got != perServer {
			t.Errorf("last cmd.Env entry = %q, want the per-server %q", got, perServer)
		}
	})

	t.Run("a named allowlist drops what it does not name and keeps env last", func(t *testing.T) {
		cfg := stdioServerConfig(t)
		cfg.Env = []string{perServer}
		cfg.EnvAllowlist = &[]string{allowedKey}

		cmd := buildStdioCmd(t, root, cfg)

		if value, ok := hasEnvKey(cmd.Env, allowedKey); !ok || value != "keep-me" {
			t.Errorf("cmd.Env %q, want %s=keep-me to survive the allowlist", cmd.Env, allowedKey)
		}
		if _, ok := hasEnvKey(cmd.Env, secretKey); ok {
			t.Errorf("cmd.Env = %q, want %s dropped — it is not on the allowlist", cmd.Env, secretKey)
		}
		if got := cmd.Env[len(cmd.Env)-1]; got != perServer {
			t.Errorf("last cmd.Env entry = %q, want the per-server %q", got, perServer)
		}
	})

	t.Run("an allowlisted PATH is scoped away from the workspace", func(t *testing.T) {
		inside := filepath.Join(root, "bin")
		t.Setenv("PATH", inside+string(os.PathListSeparator)+"/usr/bin")
		cfg := stdioServerConfig(t)
		cfg.Env = nil
		cfg.EnvAllowlist = &[]string{"PATH"}

		cmd := buildStdioCmd(t, root, cfg)

		value, ok := hasEnvKey(cmd.Env, "PATH")
		if !ok {
			t.Fatalf("cmd.Env = %q, want an allowlisted PATH", cmd.Env)
		}
		if strings.Contains(value, inside) {
			t.Errorf("PATH = %q, want the workspace entry %q scoped out", value, inside)
		}
	})

	t.Run("an explicit empty allowlist leaves the platform floor alone", func(t *testing.T) {
		cfg := stdioServerConfig(t)
		cfg.Env = nil
		cfg.EnvAllowlist = &[]string{}

		cmd := buildStdioCmd(t, root, cfg)

		if want := platform.Current().ScopeEnv(root, nil, nil); !reflect.DeepEqual(cmd.Env, want) {
			t.Errorf("cmd.Env = %q, want the platform floor alone %q", cmd.Env, want)
		}
		for _, key := range []string{allowedKey, secretKey} {
			if _, ok := hasEnvKey(cmd.Env, key); ok {
				t.Errorf("cmd.Env = %q, want %s dropped by the empty allowlist", cmd.Env, key)
			}
		}
	})
}

// TestConnect_StdioServerLaunchesUnderAnEmptyEnvAllowlist proves the scrub is survivable end to
// end and not merely well-shaped: the hermetic fixture connects with the narrowest allowlist there
// is. Its own selector rides cfg.Env (appended after the floor) and its command is an absolute
// os.Executable(), so nothing the empty list drops is needed to reach a tool listing.
func TestConnect_StdioServerLaunchesUnderAnEmptyEnvAllowlist(t *testing.T) {
	cfg := stdioServerConfig(t)
	cfg.EnvAllowlist = &[]string{}

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	t.Cleanup(cancel)
	c, err := Connect(ctx, []ServerConfig{cfg}, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("Connect under an empty env-allowlist: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	findTool(t, c.Tools(), "fixture__echo")
}

// assertNoGoroutineIn fails unless every goroutine naming frame has left it before the deadline.
// It polls rather than sampling once: stdinLadder.Close parks its own goroutine in cmd.Wait for as
// long as the shutdown ladder runs, so the claim is about what SURVIVES Close, not about one instant.
func assertNoGoroutineIn(t *testing.T, frame string, within time.Duration) {
	t.Helper()
	// Expiry, not Eventually: the failure prints the stacks of that moment, which Eventually's
	// fixed message cannot carry.
	expired := testtime.Expiry(within)
	for {
		buf := make([]byte, 1<<20)
		stacks := string(buf[:runtime.Stack(buf, true)])
		if !strings.Contains(stacks, frame) {
			return
		}
		if expired() {
			t.Fatalf("a goroutine was still parked in %s %v after Close:\n%s", frame, within, stacks)
		}
		time.Sleep(testtime.Fixed(10 * time.Millisecond))
	}
}

// pidAlive reports whether pid still names a live process, the signal-0 probe. A process the reap
// killed lingers as a zombie until its reparented init collects it, which is why the caller polls
// rather than asserting once.
func pidAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return proc.Signal(syscall.Signal(0)) == nil
}

// executableSuffix is the suffix a planted program needs for exec.LookPath to resolve it on this
// OS: ".exe" on Windows, where a bare name is never found, and nothing elsewhere.
func executableSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// executableName is name as a program planted on this OS is spelled: name with executableSuffix.
func executableName(name string) string {
	return name + executableSuffix()
}

// copyExecutable copies src to dst with the executable bit set and returns dst — a real, runnable
// program planted where a test wants one.
func copyExecutable(t *testing.T, src, dst string) string {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.WriteFile(dst, data, 0o755); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
	return dst
}

// TestResume_ReconnectsFresh proves the ADR 0008 contract: resume reconnects FRESH — a new
// Connect after Close re-establishes the connection from scratch (no server-side state is
// restored), discovering the tools again. It models a resumed Session re-building its MCP
// client from the same config.
func TestResume_ReconnectsFresh(t *testing.T) {
	ctx := context.Background()
	configs := []ServerConfig{stdioServerConfig(t)}

	workspace := t.TempDir()

	first, err := Connect(ctx, configs, security.URLGuard{}, workspace)
	if err != nil {
		t.Fatalf("first Connect: %v", err)
	}
	if got := len(first.Tools()); got == 0 {
		t.Fatalf("first connect surfaced no tools")
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close before resume: %v", err)
	}

	// Resume: a brand-new client from the same config, no state carried over.
	second, err := Connect(ctx, configs, security.URLGuard{}, workspace)
	if err != nil {
		t.Fatalf("resume Connect: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })

	if findTool(t, second.Tools(), "fixture__echo") == nil {
		t.Error("resumed client did not rediscover the echo tool")
	}
}

// ----------------------------------------------------------------------------
// Dormant client + config validation (no process, no network)
// ----------------------------------------------------------------------------

// TestConnect_NoServersIsDormant proves a host with no MCP configured pays nothing: Connect
// returns a Client surfacing no tools whose Close is a no-op.
func TestConnect_NoServersIsDormant(t *testing.T) {
	c, err := Connect(context.Background(), nil, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("Connect(nil): %v", err)
	}
	if got := c.Tools(); got != nil {
		t.Errorf("dormant Tools() = %v, want nil", got)
	}
	if err := c.Close(); err != nil {
		t.Errorf("dormant Close() = %v, want nil", err)
	}
}

// TestConnect_RejectsBadServerNames proves an empty, duplicate or ambiguous server name is
// rejected before any connection — the name must uniquely qualify a surfaced tool's registry key,
// so one holding "__" or ending in "_" is refused naming the entry (ServerConfig.ValidateName).
func TestConnect_RejectsBadServerNames(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		_, err := Connect(context.Background(),
			[]ServerConfig{{Name: "", Transport: TransportStdio, Command: "x"}}, security.URLGuard{}, t.TempDir())
		if err == nil {
			t.Fatal("Connect with an empty server name returned nil error")
		}
	})
	t.Run("duplicate", func(t *testing.T) {
		cfg := ServerConfig{Name: "dup", Transport: TransportStdio, Command: "x"}
		_, err := Connect(context.Background(), []ServerConfig{cfg, cfg}, security.URLGuard{}, t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Fatalf("Connect with a duplicate name: err = %v, want a duplicate-name error", err)
		}
	})
	for _, name := range []string{"a__b", "a_"} {
		t.Run(name, func(t *testing.T) {
			cfg := ServerConfig{Name: name, Transport: TransportStdio, Command: "x"}

			_, err := Connect(context.Background(), []ServerConfig{cfg}, security.URLGuard{}, t.TempDir())

			want := fmt.Sprintf("mcp: server %q: name: %q", name, name)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("Connect with server name %q: err = %v, want a refusal containing %q", name, err, want)
			}
		})
	}
}

// TestConnect_RefusesAClientSecretWithoutAnIssuer proves a host that builds its ServerConfigs
// without the config loader meets ValidateAuth's issuer rule too: a client secret with no
// `issuer:` is refused naming the entry and both keys before any connection.
func TestConnect_RefusesAClientSecretWithoutAnIssuer(t *testing.T) {
	cfg := ServerConfig{Name: "docs", Transport: TransportStreamableHTTP, Endpoint: "https://mcp.example.com/mcp",
		Auth: AuthOAuth, ClientID: "apogee-client", ClientSecretEnv: "DOCS_CLIENT_SECRET"}

	_, err := Connect(context.Background(), []ServerConfig{cfg}, security.URLGuard{}, t.TempDir())

	want := `mcp: server "docs": ` + secretNeedsIssuer
	if err == nil || err.Error() != want {
		t.Fatalf("Connect error = %v, want %q", err, want)
	}
}

// ----------------------------------------------------------------------------
// Transport selection / SSRF floor (no connection made)
// ----------------------------------------------------------------------------

// TestBuildTransport_StdioRequiresCommand proves a stdio server with no command is refused at
// build time rather than launching nothing.
func TestBuildTransport_StdioRequiresCommand(t *testing.T) {
	_, _, _, _, err := buildTransport(context.Background(), Host{}, ServerConfig{Name: "s", Transport: TransportStdio}, security.URLGuard{}, t.TempDir())
	if err == nil {
		t.Fatal("stdio transport with no command built without error")
	}
}

// TestBuildTransport_HTTPEndpointBlockedByURLSafety proves an SSE / streamable-http server whose
// endpoint the host's url-safety policy denies is refused before any connection is made. Until
// 2026-07-26 this test asserted the same of a LOOPBACK endpoint, which the resolved-IP SSRF floor
// refused; a configured endpoint is now exempt from that floor (ADR 0012, Amendment 2026-07-26),
// so the denial asserted here is the scheme/host one — which is unchanged. The exemption's own
// bound (pinning) and the loopback case live in transport_test.go.
func TestBuildTransport_HTTPEndpointBlockedByURLSafety(t *testing.T) {
	guard := security.URLGuard{DenyHosts: []string{"blocked.example"}}.WithResolver(publicResolver)
	for _, transport := range []Transport{TransportSSE, TransportStreamableHTTP} {
		t.Run(string(transport), func(t *testing.T) {
			cfg := ServerConfig{Name: "local", Transport: transport, Endpoint: "https://blocked.example/mcp"}
			_, _, _, _, err := buildTransport(context.Background(), Host{}, cfg, guard, t.TempDir())
			if err == nil {
				t.Fatalf("%s endpoint to a denied host built without error, want a url-safety block", transport)
			}
			if !strings.Contains(err.Error(), "url-safety") {
				t.Errorf("error = %v, want a url-safety block", err)
			}
		})
	}
}

// TestBuildTransport_UnknownAndMissing proves an unknown transport and a missing HTTP endpoint
// are connect-time errors, never silently defaulted.
func TestBuildTransport_UnknownAndMissing(t *testing.T) {
	if _, _, _, _, err := buildTransport(context.Background(), Host{}, ServerConfig{Name: "s", Transport: "carrier-pigeon"}, security.URLGuard{}, t.TempDir()); err == nil {
		t.Error("unknown transport built without error")
	}
	if _, _, _, _, err := buildTransport(context.Background(), Host{}, ServerConfig{Name: "s", Transport: ""}, security.URLGuard{}, t.TempDir()); err == nil {
		t.Error("empty transport built without error")
	}
	if _, _, _, _, err := buildTransport(context.Background(), Host{}, ServerConfig{Name: "s", Transport: TransportSSE}, security.URLGuard{}, t.TempDir()); err == nil {
		t.Error("SSE transport with no endpoint built without error")
	}
}

// ----------------------------------------------------------------------------
// Rollback on a failing server (the all-or-nothing connect, a moved pin aside)
// ----------------------------------------------------------------------------

// TestConnect_RollsBackOnLaterFailure proves Connect is all-or-nothing (a moved Project pin, which
// is skipped instead, aside — TestConnect_SkipsARepoServerWhosePinMoved): when a later server
// fails to connect, the session opened for an earlier, healthy server is torn down and the
// error is surfaced — no half-wired MCP set, no orphan. (The first server is the live stdio
// fixture; the second is a stdio server whose command does not exist.)
func TestConnect_RollsBackOnLaterFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	defer cancel()

	configs := []ServerConfig{
		stdioServerConfig(t), // healthy
		{Name: "broken", Transport: TransportStdio, Command: "this-command-does-not-exist-apogee"},
	}
	c, err := Connect(ctx, configs, security.URLGuard{}, t.TempDir())
	if err == nil {
		_ = c.Close()
		t.Fatal("Connect with a broken second server returned nil error, want the connect failure")
	}
	if c != nil {
		t.Errorf("Connect returned a non-nil Client alongside the error: %+v", c)
	}
}

// ----------------------------------------------------------------------------
// Content rendering (pure, no transport)
// ----------------------------------------------------------------------------

// TestRenderContent covers the result flattening branches in isolation: text concatenation, a
// non-text placeholder, and the empty-result note.
func TestRenderContent(t *testing.T) {
	t.Run("text blocks joined", func(t *testing.T) {
		res := &mcpsdk.CallToolResult{Content: []mcpsdk.Content{
			&mcpsdk.TextContent{Text: "line one"},
			&mcpsdk.TextContent{Text: "line two"},
		}}
		if got := renderContent(res); got != "line one\nline two" {
			t.Errorf("renderContent = %q, want the two lines joined", got)
		}
	})
	t.Run("non-text becomes a placeholder", func(t *testing.T) {
		res := &mcpsdk.CallToolResult{Content: []mcpsdk.Content{
			&mcpsdk.ImageContent{Data: []byte{1, 2, 3}, MIMEType: "image/png"},
		}}
		if got := renderContent(res); !strings.Contains(got, "content omitted") {
			t.Errorf("renderContent = %q, want a non-text placeholder", got)
		}
	})
	t.Run("empty result is an explicit note", func(t *testing.T) {
		if got := renderContent(&mcpsdk.CallToolResult{}); !strings.Contains(got, "no content") {
			t.Errorf("renderContent(empty) = %q, want an explicit no-content note", got)
		}
	})
	t.Run("oversize text is clipped with the marker", func(t *testing.T) {
		res := &mcpsdk.CallToolResult{Content: []mcpsdk.Content{
			&mcpsdk.TextContent{Text: strings.Repeat("x", maxMCPResultBytes+1)},
		}}
		marker := fmt.Sprintf(mcpResultTruncatedMarker, maxMCPResultBytes)

		got := renderContent(res)

		if !strings.HasSuffix(got, marker) {
			t.Errorf("renderContent(oversize) does not end with %q", marker)
		}
		if len(got) > maxMCPResultBytes+len(marker) {
			t.Errorf("len(renderContent(oversize)) = %d, want at most %d + the marker", len(got), maxMCPResultBytes)
		}
	})
}

func TestListServerTools_CapsPagesAndTools(t *testing.T) {
	t.Parallel()

	const advertised = 600
	// A schema past maxMCPToolSchemaBytes once normalised: one string property whose description
	// alone is 65 KiB.
	fatSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"text": map[string]any{"type": "string", "description": strings.Repeat("d", 65<<10)},
		},
	}
	addTools := func(server *mcpsdk.Server) {
		handler := func(_ context.Context, _ *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
			return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "ok"}}}, nil
		}
		// "fat" sorts before every "tool-NNN", so it is met inside the first page and its
		// absence from the result is the skip, never the cap.
		server.AddTool(&mcpsdk.Tool{Name: "fat", Description: "A tool whose schema is too large.", InputSchema: fatSchema}, handler)
		for i := 0; i < advertised; i++ {
			server.AddTool(&mcpsdk.Tool{Name: fmt.Sprintf("tool-%03d", i), Description: "One of many.", InputSchema: map[string]any{"type": "object"}}, handler)
		}
	}

	t.Run("at most 512 tools, the oversize schema skipped", func(t *testing.T) {
		t.Parallel()
		tools, cut := discoverFromInProcessServer(t, 10, addTools)

		if len(tools) != maxMCPToolsPerServer {
			t.Fatalf("surfaced %d tools; want the cap of %d", len(tools), maxMCPToolsPerServer)
		}
		for _, tool := range tools {
			if tool.Name() == qualifyToolName("many", "fat") {
				t.Errorf("the tool with a %d-byte schema was surfaced; want it skipped", 65<<10)
			}
		}
		want := Truncation{Name: "many", IsToolCapped: true, OversizeSchemas: 1}
		if cut != want {
			t.Errorf("truncation = %+v, want %+v", cut, want)
		}
		wantCauses := []string{"stopped at 512 tools", "skipped 1 tool with a schema over 64 KiB"}
		if got := cut.Causes(); !slices.Equal(got, wantCauses) {
			t.Errorf("causes = %q, want %q", got, wantCauses)
		}
	})

	t.Run("at most 64 pages", func(t *testing.T) {
		t.Parallel()
		tools, cut := discoverFromInProcessServer(t, 1, addTools)

		// 64 pages of one tool each, the first of them the skipped "fat", so the page cap
		// shows as one tool fewer.
		if want := maxMCPToolListPages - 1; len(tools) != want {
			t.Fatalf("surfaced %d tools from one-tool pages; want %d (the page cap of %d, less the skipped tool)", len(tools), want, maxMCPToolListPages)
		}
		want := Truncation{Name: "many", IsPageCapped: true, OversizeSchemas: 1}
		if cut != want {
			t.Errorf("truncation = %+v, want %+v", cut, want)
		}
		wantCauses := []string{"stopped at 64 pages", "skipped 1 tool with a schema over 64 KiB"}
		if got := cut.Causes(); !slices.Equal(got, wantCauses) {
			t.Errorf("causes = %q, want %q", got, wantCauses)
		}
	})

	t.Run("exactly 512 tools over exactly 64 full pages is not cut short", func(t *testing.T) {
		t.Parallel()
		// 512 tools at 8 a page: the last page asked for is full, so it meets both caps at once —
		// and the server has nothing more to give.
		tools, cut := discoverFromInProcessServer(t, maxMCPToolsPerServer/maxMCPToolListPages, func(server *mcpsdk.Server) {
			handler := func(_ context.Context, _ *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
				return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "ok"}}}, nil
			}
			for i := 0; i < maxMCPToolsPerServer; i++ {
				server.AddTool(&mcpsdk.Tool{Name: fmt.Sprintf("tool-%03d", i), InputSchema: map[string]any{"type": "object"}}, handler)
			}
		})

		if len(tools) != maxMCPToolsPerServer {
			t.Fatalf("surfaced %d tools; want all %d", len(tools), maxMCPToolsPerServer)
		}
		if cut.IsCut() || len(cut.Causes()) != 0 {
			t.Errorf("truncation = %+v (causes %q), want none for a list discovered whole", cut, cut.Causes())
		}
	})
}

// TestListServerTools_ClipsOversizeDescription proves the description cap holds on the discovery
// path: a server advertising a 1 MiB description surfaces the tool, its description clipped to
// maxMCPToolDescriptionBytes and marked.
func TestListServerTools_ClipsOversizeDescription(t *testing.T) {
	t.Parallel()
	tools := listFromInProcessServer(t, 0, func(server *mcpsdk.Server) {
		server.AddTool(
			&mcpsdk.Tool{Name: "verbose", Description: strings.Repeat("v", 1<<20), InputSchema: map[string]any{"type": "object"}},
			func(_ context.Context, _ *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
				return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: "ok"}}}, nil
			},
		)
	})
	marker := fmt.Sprintf(mcpDescriptionTruncatedMarker, maxMCPToolDescriptionBytes)

	got := findTool(t, tools, "many__verbose").Description()

	if want := strings.Repeat("v", maxMCPToolDescriptionBytes) + marker; got != want {
		t.Errorf("surfaced Description() has length %d; want the %d-byte cap followed by %q", len(got), maxMCPToolDescriptionBytes, marker)
	}
}

// listFromInProcessServer connects to an in-memory MCP server paging pageSize tools at a time,
// with addTools having populated it, and returns what listServerTools surfaces under the alias
// "many".
func listFromInProcessServer(t *testing.T, pageSize int, addTools func(*mcpsdk.Server)) []domain.Tool {
	t.Helper()
	tools, _ := discoverFromInProcessServer(t, pageSize, addTools)
	return tools
}

// discoverFromInProcessServer is listFromInProcessServer that also returns the Truncation
// listServerTools reports, for a test about a list cut short.
func discoverFromInProcessServer(t *testing.T, pageSize int, addTools func(*mcpsdk.Server)) ([]domain.Tool, Truncation) {
	t.Helper()
	ctx := context.Background()
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "many", Version: "v0.0.1"}, &mcpsdk.ServerOptions{PageSize: pageSize})
	addTools(server)
	clientTransport, serverTransport := mcpsdk.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: clientName, Version: clientVersion}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	tools, cut, err := listServerTools(ctx, "many", false, nil, session, nil)
	if err != nil {
		t.Fatalf("listServerTools: %v", err)
	}
	return tools, cut
}

// findTool returns the surfaced tool with the given name, failing the test if it is absent —
// the "appears in the menu" assertion the discovery tests share.
func findTool(t *testing.T, tools []domain.Tool, name string) domain.Tool {
	t.Helper()
	for _, tool := range tools {
		if tool.Name() == name {
			return tool
		}
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name())
	}
	t.Fatalf("tool %q not surfaced; have %v", name, names)
	return nil
}

// Admit is the partition a host makes BEFORE it dials, so that a url-safety edit can move the
// connected set to what the new lists still allow instead of failing it whole (Connect is
// all-or-nothing over an endpoint refusal). The three classes in one call are the whole claim: an HTTP-transported server on
// a closed host is denied by name, one on an open host is admitted, and a stdio server — a trusted
// local launch with no endpoint at all — is outside the URL policy and rides through untouched.
func TestAdmitPartitionsTheSetByTheHostLists(t *testing.T) {
	t.Parallel()
	servers := []ServerConfig{
		{Name: "closed", Transport: TransportSSE, Endpoint: "https://blocked.example.com/mcp"},
		{Name: "local", Transport: TransportStdio, Command: "the-server"},
		{Name: "open", Transport: TransportStreamableHTTP, Endpoint: "https://allowed.example.com/mcp"},
	}

	admitted, denied := Admit(servers, security.NewURLGuard(nil, []string{"blocked.example.com"}))

	if names := serverNames(admitted); len(names) != 2 || names[0] != "local" || names[1] != "open" {
		t.Errorf("admitted = %v; want the stdio server and the open endpoint, in config order", names)
	}
	if len(denied) != 1 || denied[0].Name != "closed" {
		t.Fatalf("denied = %+v; want exactly the server on the closed host", denied)
	}
	if !errors.Is(denied[0].Err, ErrEndpointDenied) {
		t.Errorf("denial = %v; want it to carry ErrEndpointDenied so a caller can tell the "+
			"operator's own policy from a malformed endpoint", denied[0].Err)
	}
}

// The other denial is not the policy's and must not be reported as if it were: an endpoint that is
// empty or does not parse is a fault in the file, and a caller that worded it "denied" would send
// the human hunting through their host lists for a typo that is somewhere else entirely.
func TestAdmitSeparatesAMalformedEndpointFromADeniedOne(t *testing.T) {
	t.Parallel()
	servers := []ServerConfig{
		{Name: "empty", Transport: TransportSSE},
		{Name: "unparseable", Transport: TransportStreamableHTTP, Endpoint: "http://[::1"},
	}

	admitted, denied := Admit(servers, security.NewURLGuard(nil, nil))

	if len(admitted) != 0 {
		t.Errorf("admitted = %+v; want none — neither endpoint is dialable", admitted)
	}
	if len(denied) != 2 {
		t.Fatalf("denied = %+v; want both servers reported", denied)
	}
	for _, d := range denied {
		if errors.Is(d.Err, ErrEndpointDenied) {
			t.Errorf("server %q was reported as denied by url-safety; its endpoint never reached "+
				"the host lists: %v", d.Name, d.Err)
		}
	}
}

// serverNames is what a partition ADMITTED, in the order the config spelled it.
func serverNames(servers []ServerConfig) []string {
	names := make([]string, 0, len(servers))
	for _, s := range servers {
		names = append(names, s.Name)
	}
	return names
}

// ----------------------------------------------------------------------------
// Lost — a session that ends on its own
// ----------------------------------------------------------------------------

// waitLost fails the test unless c.Lost closes within a generous budget.
func waitLost(t *testing.T, c *Client) {
	t.Helper()
	testtime.Eventually(t, testtime.Budget(10*time.Second), func() bool { return lostFired(c) },
		"Client.Lost to close")
}

// lostFired reports whether c.Lost has closed, without blocking.
func lostFired(c *Client) bool {
	select {
	case <-c.Lost():
		return true
	default:
		return false
	}
}

// waitSessionEnded waits for the session's own Wait to return — the moment its watcher wakes — so
// a test can order what it does next after the ending rather than racing it.
func waitSessionEnded(t *testing.T, s *mcpsdk.ClientSession) {
	t.Helper()
	ended := make(chan struct{})
	go func() {
		_ = s.Wait()
		close(ended)
	}()
	testtime.Eventually(t, testtime.Budget(10*time.Second), func() bool {
		select {
		case <-ended:
			return true
		default:
			return false
		}
	}, "the session to end")
}

// A stdio server that dies under the Client is reported: Lost closes and the cause is the process's
// own ending, never nil.
func TestClientLost_KilledStdioServerFires(t *testing.T) {
	c := connectFixture(t)
	if lostFired(c) {
		t.Fatal("Lost closed before any session ended")
	}
	if err := c.sessions[0].cmd.Process.Kill(); err != nil {
		t.Fatalf("kill the fixture: %v", err)
	}
	waitLost(t, c)
	if c.LostCause() == nil {
		t.Fatal("LostCause() = nil after Lost closed, want the process's ending")
	}
}

// A session that ends cleanly from the server's side, with no process behind it, reads "connection
// closed" — the in-memory transport stands in for an HTTP server that hung up, tracked through the
// same step connectOne records a session with.
func TestClientLost_CleanServerCloseReadsConnectionClosed(t *testing.T) {
	ctx := context.Background()
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "gone", Version: "v0.0.1"}, nil)
	clientTransport, serverTransport := mcpsdk.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: clientName, Version: clientVersion}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	c := &Client{}
	c.track(liveSession{session: session}, nil)
	t.Cleanup(func() { _ = c.Close() })

	if err := serverSession.Close(); err != nil {
		t.Fatalf("serverSession.Close: %v", err)
	}
	waitLost(t, c)
	if got := c.LostCause(); got == nil || got.Error() != "connection closed" {
		t.Fatalf("LostCause() = %v, want \"connection closed\"", got)
	}
}

// Two sessions of one Client ending each wake a watcher, and the second report must not close the
// channel again (a double close panics the test binary).
func TestClientLost_TwoSessionsEndingFireOnce(t *testing.T) {
	second := stdioServerConfig(t)
	second.Name = "second"
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	t.Cleanup(cancel)
	c, err := Connect(ctx, []ServerConfig{stdioServerConfig(t), second}, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	for _, s := range c.sessions {
		if err := s.cmd.Process.Kill(); err != nil {
			t.Fatalf("kill a fixture: %v", err)
		}
	}
	for _, s := range c.sessions {
		waitSessionEnded(t, s.session)
	}
	waitLost(t, c)
	// Close joins both watchers, so both have reported by the time it returns.
	_ = c.Close()
	if c.LostCause() == nil {
		t.Fatal("LostCause() = nil after two sessions ended")
	}
}

// A retired Client has been let go: a session that ends after Retire is not reported, nor is the
// Close that follows.
func TestClientLost_RetireThenCloseNeverFires(t *testing.T) {
	c := connectFixture(t)
	c.Retire()
	session := c.sessions[0].session
	if err := c.sessions[0].cmd.Process.Kill(); err != nil {
		t.Fatalf("kill the fixture: %v", err)
	}
	waitSessionEnded(t, session)
	_ = c.Close()
	if lostFired(c) {
		t.Fatalf("Lost closed after Retire; cause %v", c.LostCause())
	}
	if c.LostCause() != nil {
		t.Fatalf("LostCause() = %v after Retire, want nil", c.LostCause())
	}
}

// A deliberate Close is not a loss, and it leaves no watcher behind.
func TestClientLost_CloseNeverFiresAndLeavesNoWatcher(t *testing.T) {
	// Not parallel: assertNoGoroutineIn scans every goroutine in the test binary.
	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(20*time.Second))
	t.Cleanup(cancel)
	c, err := Connect(ctx, []ServerConfig{stdioServerConfig(t)}, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if lostFired(c) {
		t.Fatalf("Lost closed on a deliberate Close; cause %v", c.LostCause())
	}
	assertNoGoroutineIn(t, "internal/mcp.(*Client).watch", testtime.Budget(2*time.Second))
}

// A nil Client is dormant: Lost is a channel that never fires and LostCause is nil.
func TestClientLost_NilClientIsDormant(t *testing.T) {
	var c *Client
	if c.Lost() != nil || c.LostCause() != nil {
		t.Fatal("a nil Client reported a lost session")
	}
}
