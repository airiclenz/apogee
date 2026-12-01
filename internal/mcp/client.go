package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/mcpauth"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/security"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// ----------------------------------------------------------------------------
// The MCP client — connect → list tools → surface → close
// ----------------------------------------------------------------------------
//
// Client owns the live sessions to the configured MCP servers and the tools they
// advertise. Its lifecycle is the design surface (ADR 0012 D3): Connect dials every
// server and lists its tools; Tools surfaces the discovered tools for registration into
// the agent's ToolRegistry as tools.ClassMCP ExternalEffectTools (gated in Auto for free);
// Close tears down every session (no orphan). A resumed session reconnects FRESH — the
// host calls Connect again on resume; no server-side state is restored (ADR 0008).

// clientName / clientVersion identify Apogee to a server in the MCP handshake.
const (
	clientName    = "apogee"
	clientVersion = "v1.0.0"
)

// Client is a connected MCP client: the live sessions to the configured servers plus the
// tools surfaced from them. It is constructed by Connect and torn down by Close. A nil or
// zero-server Client is valid and dormant (no tools, a no-op Close), so a host without MCP
// configured pays nothing. It is not safe for concurrent use; drive it from the goroutine
// that owns the Agent (the SDK sessions themselves are concurrency-safe, but the Client's own
// connection bookkeeping is not). The one exception is Retire, which any goroutine may call while
// the Client's tools are running; Lost and LostCause are likewise safe from any goroutine.
type Client struct {
	sessions []liveSession  // one per connected server, in config order
	tools    []domain.Tool  // surfaced server tools, in (server, tool) order
	skipped  []Denied       // Project servers left undialled for a moved pin, in config order
	cut      []Truncation   // servers whose tool list discovery cut short, in config order
	retired  atomic.Bool    // set by Retire (and Close); every surfaced tool reads it before a call
	watchers sync.WaitGroup // one watch goroutine per tracked session; Close waits for them all
	lost     lostSignal     // fires the first time a session ends while the Client is neither retired nor closed
}

// lostSignal is the Client's "a session ended on its own" report: a channel closed at most once,
// under fire, and the cause recorded just before it closes. A Client holds several sessions, each
// with its own watcher, so two endings race to report and only the first is kept. Its zero value
// is ready: the channel is made on first use, so a hand-built or dormant Client needs no
// constructor.
type lostSignal struct {
	init  sync.Once
	fire  sync.Once
	ch    chan struct{}
	mu    sync.Mutex
	cause error
}

// done returns the channel, making it on first use.
func (l *lostSignal) done() chan struct{} {
	l.init.Do(func() { l.ch = make(chan struct{}) })
	return l.ch
}

// report records cause and closes the channel; every call after the first is a no-op.
func (l *lostSignal) report(cause error) {
	l.fire.Do(func() {
		l.mu.Lock()
		l.cause = cause
		l.mu.Unlock()
		close(l.done())
	})
}

// recorded returns the cause report kept, or nil before any report.
func (l *lostSignal) recorded() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cause
}

// errConnectionClosed is a lost session's cause when the connection ended without an error of its
// own and there is no process exit to name (an HTTP transport's clean end).
var errConnectionClosed = errors.New("connection closed")

// errExitStatusZero is a lost stdio session's cause when the server process exited cleanly: the
// shutdown ladder (stdinLadder.Close) hands the connection cmd.Wait's own error, which is nil only
// for a zero exit, so a nil Wait over a launched process means exactly that.
var errExitStatusZero = errors.New("exit status 0")

// liveSession is one connected server: the SDK session, plus — for a stdio server — the process
// this client launched, the teardown holding that process's whole tree, and the cancel ending the
// Cmd's own context. All three are nil for the two HTTP transports, which launch nothing. They are
// kept beside the session because apogee's spec-shaped shutdown ladder (stdinLadder.Close) reaches
// the LEADER alone (stdin close, wait, SIGTERM, SIGKILL of cmd.Process): anything the server
// spawned is only reachable through the group / Job Object, and nothing at all bounds the wait once
// that ladder is spent unless the Cmd's context is cancelled (buildStdioTransport).
type liveSession struct {
	session *mcpsdk.ClientSession
	cmd     *exec.Cmd
	td      platform.ProcessTeardown
	cancel  context.CancelFunc
}

// Connect dials every configured server in order, lists each server's tools, and returns a
// Client owning the live sessions. guard carries the host's url-safety policy applied to the
// HTTP transports — scheme/host allow-deny over the configured endpoint, which is exempt from
// the resolved-IP SSRF floor and dialled pinned to its own resolved addresses instead, the
// floor still binding every other address on that connection (a stdio server is a trusted
// local launch — no URL check; see the trust boundary in doc.go).
//
// With no servers configured it returns a dormant Client (no error): the MCP feature is simply
// off. A single server's failure (bad transport, blocked endpoint, unreachable process) is
// surfaced as an error AFTER tearing down whatever connected first — Connect is all-or-nothing
// so a half-wired MCP set never reaches the registry. The host decides whether an MCP failure is
// fatal or a logged degradation; this package does not silently swallow it.
//
// The one exception is a Project server whose adoption pin moved or could not be checked (a
// *domain.PinMovedError from its pin's Admit): that server is refused before anything launches, the
// rest of the set still connects and Connect succeeds, and the skip is reported through
// Client.Skipped rather than swallowed. Such a server waits on the config layer's next read — which
// proposes a changed one again for the user's fresh adoption and drops one whose files it cannot
// read with its refused notice — so failing the whole set over it would cost every other server.
//
// ctx bounds the whole connect sweep (every server's handshake and tools/list) — never the life of
// a launched stdio server, which is the session's. A duplicate or empty server name is rejected
// before any connection is made (the alias must uniquely qualify a surfaced tool's registry name).
//
// workspaceRoot is the exec fence a stdio server's command is measured against: the command is
// resolved on PATH to an absolute program, and one resolving inside the workspace is refused here
// rather than launched (see buildStdioTransport).
func Connect(ctx context.Context, servers []ServerConfig, guard security.URLGuard, workspaceRoot string) (*Client, error) {
	return ConnectWith(ctx, Host{Proxy: http.ProxyFromEnvironment}, servers, guard, workspaceRoot)
}

// Host is what a connect takes from the process it runs in rather than from its configuration.
// The composition root passes the real one through ConnectWith; a test passes its own the same way
// instead of swapping a package variable, so no connect ever depends on another test's state.
// Every field's zero value means the real facility, so a Host that sets only the field a test
// cares about still launches, scopes and tears down exactly as production does.
type Host struct {
	// Proxy resolves the egress proxy for a request to an HTTP-transported server's endpoint.
	// Nil means http.ProxyFromEnvironment: the process's HTTP_PROXY / HTTPS_PROXY / NO_PROXY, the
	// same environment the LLM client honours through Go's default transport. There is no
	// per-server `proxy:` config key — the environment is the whole surface.
	Proxy func(*http.Request) (*url.URL, error)
	// Shell is the platform facility a stdio server's env-allowlist is scoped through (the
	// allowlisted keys, the platform's own essentials, PATH scoped away from the workspace).
	// Nil means platform.Current().
	Shell platform.Host
	// NewTeardown builds the container a stdio server's process tree is held in, before the
	// process starts. Nil means platform.NewProcessTeardown.
	NewTeardown func(*exec.Cmd) platform.ProcessTeardown
	// TerminateDuration is how long apogee's stdio shutdown ladder (stdinLadder.Close) waits at
	// each rung (stdin close → SIGTERM → SIGKILL) before escalating. Zero — or any non-positive
	// value — means defaultStdioTerminateDuration.
	TerminateDuration time.Duration
	// WaitDelay bounds the post-exit drain of a stdio server's Cmd once Close has cancelled its
	// context: how long Wait keeps copying after the process is gone while something it left
	// running still holds a pipe. Zero — or any non-positive value — means
	// platform.ProcessWaitDelay.
	WaitDelay time.Duration
	// OAuthStore holds the token records of the `auth: oauth` servers, at the session's apogee
	// home. It is the one field with no real facility behind its zero value: the home is the
	// composition root's to resolve (ADR 0001), so a nil store fails the connect of an
	// `auth: oauth` server, naming it. Servers without `auth: oauth` never read it.
	OAuthStore *mcpauth.Store
	// NewOAuthClient builds the client an `auth: oauth` server's token refresh speaks to its
	// authorization server over, from the connect's guard and Proxy. Nil means
	// mcpauth.NewAuthClient: floor-guarded, body-bounded, with a finite timeout that also bounds
	// a refresh the session's Close triggers.
	NewOAuthClient func(guard security.URLGuard, proxy func(*http.Request) (*url.URL, error)) *http.Client
}

// withStdioDefaults returns h with every unset stdio facility resolved to the real one, so a
// stdio launch never has to nil-check its host.
func (h Host) withStdioDefaults() Host {
	if h.Shell == nil {
		h.Shell = platform.Current()
	}
	if h.NewTeardown == nil {
		h.NewTeardown = platform.NewProcessTeardown
	}
	if h.TerminateDuration <= 0 {
		h.TerminateDuration = defaultStdioTerminateDuration
	}
	if h.WaitDelay <= 0 {
		h.WaitDelay = platform.ProcessWaitDelay
	}
	return h
}

// ConnectWith is Connect over an explicit Host: everything Connect documents holds, with host
// supplying the egress proxy the HTTP transports resolve and the platform facilities a stdio
// server is launched, scoped and torn down through.
func ConnectWith(
	ctx context.Context,
	host Host,
	servers []ServerConfig,
	guard security.URLGuard,
	workspaceRoot string,
) (*Client, error) {
	if len(servers) == 0 {
		return &Client{}, nil
	}
	if err := validateServers(servers); err != nil {
		return nil, err
	}

	c := &Client{}
	for _, cfg := range servers {
		err := c.connectOne(ctx, host, cfg, guard, workspaceRoot)
		var pinMoved *domain.PinMovedError
		if errors.As(err, &pinMoved) {
			// A moved or unreadable pin refuses the launch before anything starts, so there is nothing of this
			// server's to tear down: it is recorded and the sweep goes on (see Connect).
			c.skipped = append(c.skipped, Denied{Name: cfg.Name, Err: err})
			continue
		}
		if err != nil {
			// Roll back every session opened so far so a partial connect leaves no orphan, then
			// surface the failure — Connect is all-or-nothing for every other refusal.
			_ = c.Close()
			return nil, err
		}
	}
	return c, nil
}

// Denied is one configured server a connect may NOT dial: the alias the host knows it by, and the
// refusal it earned — its endpoint's under Admit, its moved pin's under Client.Skipped. It is a value
// rather than an error slice because the caller reports the servers by NAME — a human who closed a
// host, or edited a pinned file, wants to be told which of their servers went with it, and the error
// alone spells that only inside its own sentence.
type Denied struct {
	// Name is the server's configured alias — the same one its tools are surfaced under.
	Name string
	// Err is why the server was refused: from Admit, ErrEndpointDenied where the host lists closed
	// it, the missing/unparseable-endpoint refusal otherwise; from Client.Skipped, an error wrapping
	// the *domain.PinMovedError that names the moved files (or why they could not be checked).
	Err error
}

// Admit partitions a configured server set into the servers guard lets a connect dial and the ones
// its endpoint closes, WITHOUT dialling anything.
//
// It exists because Connect is all-or-nothing for an endpoint refusal (only a moved Project pin is
// skipped instead — see above): a host that wants the set to follow a
// url-safety edit rather than fail whole has to know which servers the new lists still admit before
// it dials. The check is exactly the one a connect makes at the door — checkEndpoint's
// guard.DisableIPFloor().CheckContext over the normalised endpoint — so a server this admits is a
// server whose endpoint that connect will not refuse, and a server this denies is one that would
// have failed the whole set.
//
// A stdio server has no endpoint and is always admitted: it is a trusted local launch, outside the
// URL policy altogether (see doc.go's trust boundary). So is a server whose transport this build
// does not know — its refusal is Connect's to make, and reporting it as a url-safety denial would
// name the wrong reason.
//
// The context the endpoint check takes is the caller's only through this call: the floorless check
// resolves nothing, so there is no lookup here to bound, and threading one in would suggest a wait
// that cannot happen.
func Admit(servers []ServerConfig, guard security.URLGuard) (admitted []ServerConfig, denied []Denied) {
	admitted = make([]ServerConfig, 0, len(servers))
	for _, cfg := range servers {
		switch cfg.Transport {
		case TransportSSE, TransportStreamableHTTP:
			if _, err := checkEndpoint(context.Background(), cfg, guard); err != nil {
				denied = append(denied, Denied{Name: cfg.Name, Err: err})
				continue
			}
		}
		admitted = append(admitted, cfg)
	}
	return admitted, denied
}

// connectOne dials a single server, lists its tools, and appends the session and the surfaced
// tools to the Client. A connect or list failure is returned (the caller rolls the whole set
// back, or — for a *domain.PinMovedError — skips the server). The session is recorded BEFORE
// listing tools so a list failure still tears the just-opened session down on rollback.
//
// A stdio server's process joins its teardown inside stdioTransport.Connect, immediately after
// Start and before the handshake sends a byte — the same sub-millisecond Windows window the tools
// funnel documents (platform.NewProcessTeardown), since no OS lets a process be created directly
// into a job — so connectOne never contains it itself. A handshake that FAILED never yields a
// session to record, so its already-contained process and the teardown's own handle are reaped
// here: the rollback below can only reach what was recorded.
//
// A streamable-http dial whose initialize fails or whose ctx is cancelled is closed by the SDK
// inside Connect, with a DELETE sent on a context ctx does not reach; that DELETE is bounded by
// sessionCloseTimeout (sessionCloseTransport), so a server that never answers delays a cancelled
// connectOne by at most that backstop rather than holding it for ever.
func (c *Client) connectOne(ctx context.Context, host Host, cfg ServerConfig, guard security.URLGuard, workspaceRoot string) error {
	transport, cmd, td, cancel, err := buildTransport(ctx, host, cfg, guard, workspaceRoot)
	if err != nil {
		return err
	}

	// The SDK's HTTP transports quote the endpoint URL in their errors; every error from here on
	// is cut to the endpoint's bare origin before it is surfaced.
	redactor := newEndpointRedactor(cfg)
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: clientName, Version: clientVersion}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		if cancel != nil {
			cancel()
		}
		reapProcess(cmd, td)
		return fmt.Errorf("mcp: connect to server %q: %w", cfg.Name, redactor.RedactErr(err))
	}
	c.track(liveSession{session: session, cmd: cmd, td: td, cancel: cancel}, redactor)

	tools, cut, err := listServerTools(ctx, cfg.Name, cfg.Project, &c.retired, session, redactor)
	if err != nil {
		return err
	}
	c.tools = append(c.tools, tools...)
	if cut.IsCut() {
		c.cut = append(c.cut, cut)
	}
	return nil
}

// track records a connected session on the Client and starts its watcher (watch). It is the one
// step every session takes into the Client, so Close can tear down and wait for whatever track
// recorded. redactor cuts the server's endpoint from the cause watch records (nil for stdio).
func (c *Client) track(s liveSession, redactor *security.OriginRedactor) {
	c.sessions = append(c.sessions, s)
	c.watchers.Add(1)
	go c.watch(s, redactor)
}

// watch parks on the session's Wait, which returns once the connection has ended — for any reason:
// the server exited or dropped the connection, or Close closed the session. An ending that finds
// the Client retired is deliberate (Close retires before it closes anything, and a host that
// retired the Client has already let it go) and is not reported; any other is reported once through
// lost, with Wait's error redacted the way a surfaced call's transport error is (serverTool.call).
// A nil Wait error is a clean end; its cause is then a stdio server's zero exit, else
// errConnectionClosed, so a reported cause is never nil. The exit status is read only from Wait's
// error — the stdio ladder's own cmd.Wait result — never from cmd.ProcessState, which that
// ladder's goroutine may still be writing.
func (c *Client) watch(s liveSession, redactor *security.OriginRedactor) {
	defer c.watchers.Done()
	err := s.session.Wait()
	if c.retired.Load() {
		return
	}
	switch {
	case err != nil:
		err = redactor.RedactErr(err)
	case s.cmd != nil:
		err = errExitStatusZero
	default:
		err = errConnectionClosed
	}
	c.lost.report(err)
}

// Lost returns a channel closed the first time one of the Client's sessions ends while the Client
// is neither retired nor closed — a server that died, exited or dropped its connection on its own.
// A deliberate Retire or Close never closes it. It is safe to call from any goroutine; on a nil
// Client it returns nil, a channel that never fires.
func (c *Client) Lost() <-chan struct{} {
	if c == nil {
		return nil
	}
	return c.lost.done()
}

// LostCause returns why the session Lost reported ended: never nil once Lost has closed, nil before.
// The text is redacted of the server's endpoint but is otherwise the transport's own, so a host
// that shows it treats it as untrusted server text.
func (c *Client) LostCause() error {
	if c == nil {
		return nil
	}
	return c.lost.recorded()
}

// The three bounds on one server's tool list — the post-decode half of the 2026-09-20 audit's
// "an MCP server's response is read with no size cap" for discovery. A server that never ends
// its cursor chain, advertises tools without end, or hands one tool a schema the size of a book
// would otherwise grow the registry (and the model's tool menu) without bound. Past either list
// cap discovery stops and the capped list is returned; a list cut short — at either cap, or by a
// tool skipped for its schema — is reported through Client.Truncated, which the host announces
// naming the server and each cause (Truncation.Causes). A surfaced
// tool's description is not a skip bound: newServerTool clips it at maxMCPToolDescriptionBytes
// (tool.go).
const (
	// maxMCPToolListPages is the most ListTools pages one server is asked for.
	maxMCPToolListPages = 64
	// maxMCPToolsPerServer is the most tools surfaced from one server.
	maxMCPToolsPerServer = 512
	// maxMCPToolSchemaBytes is the largest normalised input schema a tool may carry; a tool past
	// it is skipped like a tool with no name.
	maxMCPToolSchemaBytes = 64 << 10
)

// Truncation is one server whose tool list discovery cut short: the alias its tools are surfaced
// under and each cause. A cap counts only when the server had more to give: the tool cap when a
// tool remained on the page or a further page was offered, the page cap when the last page asked
// for still offered a cursor — so a server advertising exactly maxMCPToolsPerServer tools, or
// exactly maxMCPToolListPages full pages, is not cut short.
type Truncation struct {
	// Name is the server's configured alias.
	Name string
	// IsPageCapped is set when discovery stopped at maxMCPToolListPages with a further page offered.
	IsPageCapped bool
	// IsToolCapped is set when discovery stopped at maxMCPToolsPerServer with a further tool offered.
	IsToolCapped bool
	// OversizeSchemas counts the tools skipped for a schema over maxMCPToolSchemaBytes.
	OversizeSchemas int
}

// IsCut reports whether t names any cause: false for the zero report of a list discovered whole.
func (t Truncation) IsCut() bool {
	return t.IsPageCapped || t.IsToolCapped || t.OversizeSchemas > 0
}

// Causes returns each cause as the clause a notice prints, in the order page cap, tool cap,
// skipped schemas: `stopped at 64 pages`, `stopped at 512 tools`,
// `skipped <n> tools with a schema over 64 KiB` (`1 tool` in the singular). Empty when t is not cut.
func (t Truncation) Causes() []string {
	var causes []string
	if t.IsPageCapped {
		causes = append(causes, fmt.Sprintf("stopped at %d pages", maxMCPToolListPages))
	}
	if t.IsToolCapped {
		causes = append(causes, fmt.Sprintf("stopped at %d tools", maxMCPToolsPerServer))
	}
	if t.OversizeSchemas > 0 {
		noun := "tools"
		if t.OversizeSchemas == 1 {
			noun = "tool"
		}
		causes = append(causes, fmt.Sprintf("skipped %d %s with a schema over %d KiB",
			t.OversizeSchemas, noun, maxMCPToolSchemaBytes>>10))
	}
	return causes
}

// listServerTools pages through a server's advertised tools and surfaces each as a serverTool
// bound to the live session. It follows the SDK's cursor pagination so a server advertising more
// than one page is fully discovered, up to maxMCPToolListPages pages and maxMCPToolsPerServer
// tools. A tool with an empty name from the server is skipped (it could never be addressed)
// rather than failing the whole server, and so is one whose schema exceeds maxMCPToolSchemaBytes.
// The Truncation it returns says which of those bounds cut the list short (zero when none did).
// redactor cuts the server's endpoint from a list error and is handed to every surfaced tool for
// its own call errors; nil for stdio. project is the server's ServerConfig.Project, carried on every
// surfaced tool for the Allow rule match. retired is the owning Client's retire switch, shared by
// every surfaced tool so Retire reaches the tools already registered; nil reads as never retired.
func listServerTools(
	ctx context.Context,
	serverAlias string,
	project bool,
	retired *atomic.Bool,
	session *mcpsdk.ClientSession,
	redactor *security.OriginRedactor,
) ([]domain.Tool, Truncation, error) {
	var (
		out    []domain.Tool
		cursor string
	)
	cut := Truncation{Name: serverAlias}
	for page := 0; page < maxMCPToolListPages; page++ {
		res, err := session.ListTools(ctx, &mcpsdk.ListToolsParams{Cursor: cursor})
		if err != nil {
			return nil, Truncation{}, fmt.Errorf("mcp: list tools from server %q: %w", serverAlias, redactor.RedactErr(err))
		}
		for i, t := range res.Tools {
			if t == nil || strings.TrimSpace(t.Name) == "" {
				continue
			}
			tool := newServerTool(serverAlias, t, session, redactor)
			tool.project = project
			tool.retired = retired
			if len(tool.schema) > maxMCPToolSchemaBytes {
				cut.OversizeSchemas++
				continue
			}
			out = append(out, tool)
			if len(out) == maxMCPToolsPerServer {
				cut.IsToolCapped = i < len(res.Tools)-1 || res.NextCursor != ""
				return out, cut, nil
			}
		}
		if res.NextCursor == "" {
			return out, cut, nil
		}
		cursor = res.NextCursor
	}
	// Every page asked for ended on a cursor: the server had another page to give.
	cut.IsPageCapped = true
	return out, cut, nil
}

// Tools returns the tools surfaced from every connected server, in (server, tool) discovery
// order — the set the host registers into the Agent's ToolRegistry (each a tools.ClassMCP
// ExternalEffectTool the dispatch disposition gates in Auto for free). The slice is a fresh copy
// so a caller registering it cannot mutate the Client's bookkeeping.
func (c *Client) Tools() []domain.Tool {
	if c == nil || len(c.tools) == 0 {
		return nil
	}
	out := make([]domain.Tool, len(c.tools))
	copy(out, c.tools)
	return out
}

// Skipped returns the Project servers this connect left undialled because a file their adoption
// pinned changed, went missing or is newly named, or the pinned files could not be checked — each
// by alias, with the error wrapping the *domain.PinMovedError that names the files or the failed
// check — in config order. Empty when every server connected. The
// slice is a fresh copy, as Tools' is.
func (c *Client) Skipped() []Denied {
	if c == nil || len(c.skipped) == 0 {
		return nil
	}
	out := make([]Denied, len(c.skipped))
	copy(out, c.skipped)
	return out
}

// Truncated returns the servers whose tool list this connect's discovery cut short — at the page or
// tool cap, or by skipping a tool whose schema is over the size cap — each with its causes, in config
// order. Empty when every server's list was discovered whole. The slice is a fresh copy, as Tools' is.
func (c *Client) Truncated() []Truncation {
	if c == nil || len(c.cut) == 0 {
		return nil
	}
	out := make([]Truncation, len(c.cut))
	copy(out, c.cut)
	return out
}

// Retire switches every tool this Client surfaced off: from the moment it returns, a call to any of
// them — through Execute or CallText — is refused with the failure text
// `mcp server "<alias>" is not connected`, without touching the session it was bound to. The sessions
// themselves stay open; closing them is Close's job, which a host may run later and off the
// goroutine that retired the Client. Retire is safe to call from any goroutine, on a nil or dormant
// Client, and more than once. A call already in flight when Retire runs is not interrupted.
func (c *Client) Retire() {
	if c == nil {
		return
	}
	c.retired.Store(true)
}

// Close tears down every live session, returning the joined error of any that failed to close
// cleanly (so a single bad session does not hide the others). It is safe to call on a nil or
// dormant Client (no sessions ⇒ nil) and idempotent in effect — after Close the sessions are
// cleared, so a second Close is a no-op. The host calls it at Agent.Close (no orphaned process
// or connection survives).
//
// The order per session is the session FIRST, the Cmd's context second, the process tree third, and
// it is load-bearing. ClientSession.Close runs apogee's spec-shaped stdio shutdown ladder
// (stdinLadder.Close — close stdin, wait, SIGTERM, SIGKILL), which gives a well-behaved server the
// chance to exit cleanly and flush, but reaches the LEADER alone: anything it spawned outlives it.
// Cancelling the Cmd's context once that ladder has been spent is what arms cmd.Cancel and
// cmd.WaitDelay (buildStdioTransport), so a server that outlived the shutdown is killed as a group
// and the drain that follows is bounded (Host.WaitDelay) rather than leaving the
// ladder's cmd.Wait blocked for good. The
// teardown's Reap then kills the group (POSIX) or terminates the Job Object (Windows), which is the
// only thing that reaches those descendants, and Release drops the handle the teardown has owned
// since before the process existed. Reaping first would turn every clean shutdown into a kill.
//
// Close retires the Client first (see Retire), so no surfaced tool reaches a session being closed
// and no session it closes is reported through Lost. It returns only once every session's watcher
// has exited, so a closed Client leaves no goroutine behind.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.Retire()
	var errs []error
	for _, s := range c.sessions {
		if err := s.session.Close(); err != nil {
			errs = append(errs, err)
		}
		if s.cancel != nil {
			s.cancel()
		}
		reapProcess(s.cmd, s.td)
	}
	c.watchers.Wait()
	c.sessions = nil
	c.tools = nil
	if len(errs) > 0 {
		return fmt.Errorf("mcp: closing sessions: %w", errors.Join(errs...))
	}
	return nil
}

// reapProcess tears one launched server's process tree down and drops the teardown's own handle.
// It is a no-op for an HTTP transport, which launched nothing (nil td), so every caller can hand
// it a session's pair without asking which transport built it. Both hooks are best-effort by
// contract — teardown is a safety net, never the confinement fence (ADR 0020) — so neither can
// fail a shutdown.
func reapProcess(cmd *exec.Cmd, td platform.ProcessTeardown) {
	if td == nil {
		return
	}
	td.Reap(cmd)
	td.Release()
}

// ValidateServers is the whole-set check ConnectWith runs before it dials anything (validateServers),
// exported so a host that dials its servers one at a time can refuse the same sets up front: an
// empty, duplicate or ambiguous name, unsendable headers, or auth keys that cannot do what they say.
// It dials nothing, and a nil or empty set passes.
func ValidateServers(servers []ServerConfig) error {
	return validateServers(servers)
}

// validateServers rejects an empty or duplicate server name before any connection is made: the
// name is the alias that qualifies a surfaced tool's registry key, so it must be present and
// unique across the configured set, else two servers' tools would collide or be unaddressable. A
// name that would make two qualified tool names ambiguous (ServerConfig.ValidateName) is refused
// for the same reason. A server whose headers could not be sent as written (ServerConfig.ValidateHeaders), or whose auth
// keys could not do what they say (ServerConfig.ValidateAuth), is refused here too, so a host that
// builds its ServerConfigs without the config loader meets the same rules.
func validateServers(servers []ServerConfig) error {
	seen := make(map[string]bool, len(servers))
	for i, cfg := range servers {
		name := strings.TrimSpace(cfg.Name)
		if name == "" {
			return fmt.Errorf("mcp: server #%d has an empty name", i)
		}
		if seen[name] {
			return fmt.Errorf("mcp: duplicate server name %q", name)
		}
		if err := cfg.ValidateName(); err != nil {
			return fmt.Errorf("mcp: server %q: %w", name, err)
		}
		if err := cfg.ValidateHeaders(); err != nil {
			return fmt.Errorf("mcp: server %q: %w", name, err)
		}
		if err := cfg.ValidateAuth(); err != nil {
			return fmt.Errorf("mcp: server %q: %w", name, err)
		}
		seen[name] = true
	}
	return nil
}
