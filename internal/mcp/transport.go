package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/mcpauth"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/security"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/net/http/httpguts"
)

// ----------------------------------------------------------------------------
// Transport selection (stdio / SSE / streamable-http)
// ----------------------------------------------------------------------------
//
// A ServerConfig names one transport; buildTransport turns it into the SDK Transport the
// Client connects through. The two HTTP transports (SSE / streamable-http) ride
// security.URLGuard's scheme/host allow-deny before connecting, and dial under a control that
// PINS the configured endpoint's own resolved addresses — permitting them, and keeping the SSRF
// floor over every other address the transport is later pointed at — and send every request only
// to the endpoint's own origin (security.OriginPinTransport), so an SSE `endpoint` event naming another
// host, port or scheme fails the connect instead of moving the channel. A stdio server is a LOCAL
// launched subprocess — the host chose the command, a different trust model — so no URL floor
// applies; it meets the exec fence instead (an absolute program resolved on PATH, refused if it
// resolves inside the workspace) and is held in a process group / Job Object the Client reaps at
// Close.
//
// Why the endpoint is exempt from the resolved-IP floor while the native network tools are not
// (ADR 0012, Amendment (2026-07-26)): the floor is the anti-MODEL control — it stops a
// prompt-injected model pivoting to loopback / IMDS / the LAN. An `mcp-servers:` endpoint is
// config-file-only and never model-supplied, and a local or LAN MCP server (`http://127.0.0.1:…`,
// `http://192.168.x.y:…`) is the ordinary case, which the blanket floor made unusable AND fatal
// at startup. Pinning is what keeps the carve-out honest: it is one address the user named, not
// "private addresses are fine on this connection".

// Transport identifies which MCP transport a configured server speaks.
type Transport string

const (
	// TransportStdio launches a local server process and speaks over its stdin/stdout. The
	// host chose the Command, so this is a trusted-launch model (no URL floor); the launched
	// tools still gate through Approval in Auto.
	TransportStdio Transport = "stdio"
	// TransportSSE connects to a remote server over the 2024-11-05 SSE transport at an http(s)
	// Endpoint, filtered by url-safety and pinned to the endpoint's own addresses.
	TransportSSE Transport = "sse"
	// TransportStreamableHTTP connects to a remote server over the streamable-http transport at
	// an http(s) Endpoint, filtered and pinned the same way.
	TransportStreamableHTTP Transport = "streamable-http"
)

// ServerConfig is one configured MCP server. It is a plain value the host folds in from its
// configuration; the Client connects to each. Name is the registry alias that qualifies the
// server's tool names (so two servers' identically named tools stay distinct and the human sees
// which server a call reaches). Exactly one transport's fields are meaningful per Transport:
// stdio uses Command/Args/Env/EnvAllowlist; SSE / streamable-http use Endpoint, Headers and
// HeadersEnv.
type ServerConfig struct {
	// Name is the server alias — the prefix on each surfaced tool's registry name. Required and
	// must be unique across the configured set (the Client rejects a duplicate or empty name), and
	// may not hold "__" or end in "_", which would make two qualified tool names alike
	// (ValidateName).
	Name string
	// Transport selects stdio / sse / streamable-http. An empty/unknown transport is rejected at
	// connect time rather than silently defaulted.
	Transport Transport

	// Command, Args, Env configure a stdio server (the local process to launch). Command is the
	// executable; Env entries are "KEY=VALUE" appended to the child's environment.
	Command string
	Args    []string
	Env     []string

	// EnvAllowlist optionally narrows what a stdio server INHERITS, for a host that wants to run
	// a less-trusted stdio server than the full-environment default the trust note on
	// buildStdioTransport describes. The pointer is load-bearing — it tells an absent key from an
	// explicitly empty one:
	//
	//   nil            the default: the child inherits apogee's whole environment (plus Env).
	//   &[]string{...} only the named keys survive, plus the platform's own essentials, with PATH
	//                  scoped away from the workspace exactly as the git tool's allowlist is.
	//   &[]string{}    the platform floor alone — nothing of apogee's environment carries over.
	//
	// Env is appended last in every case, so a per-server variable always wins.
	EnvAllowlist *[]string

	// Endpoint is the http(s) URL of an SSE / streamable-http server. It passes the host's
	// scheme/host allow-deny before connecting, and its own resolved addresses are what the
	// connection is pinned to — a private endpoint is allowed (you named it), any OTHER private
	// address on that connection is not.
	Endpoint string

	// Headers are extra HTTP headers sent, as written, on every request to an SSE /
	// streamable-http server — the server's own auth scheme, a tenant id. HeadersEnv maps a
	// header name to the NAME of an environment variable holding its value, so a token never sits
	// in the config file. Both are nil when the config spells neither, and both are refused by
	// ValidateHeaders when a name or value could not be sent as written.
	Headers    map[string]string
	HeadersEnv map[string]string

	// Auth selects how apogee authorises itself to a streamable-http server. Empty is no auth of
	// apogee's own (Headers / HeadersEnv may still carry the server's scheme); AuthOAuth has
	// apogee obtain, persist and refresh an OAuth 2.1 bearer token for the Endpoint. ValidateAuth
	// refuses every other value, and AuthOAuth on any other transport.
	Auth string
	// ClientID optionally names an OAuth client registered with the authorization server ahead of
	// time; empty means apogee registers one itself (Dynamic Client Registration).
	// ClientSecretEnv is the NAME of the environment variable holding that client's secret, so the
	// secret never sits in the config file — empty for a public client. Both need Auth set to
	// AuthOAuth, and ClientSecretEnv needs ClientID and Issuer.
	ClientID        string
	ClientSecretEnv string
	// Issuer pins the authorization server: when set, a login uses that issuer only if the endpoint
	// names it, and a stored token another issuer minted is no token at all (mcpauth.Binding.Issuer).
	// Empty means no pin, which only a client without a ClientSecretEnv may have: a secret goes to a
	// pinned issuer only. It needs Auth set to AuthOAuth and is an absolute http(s) URL with a host
	// and no user info, query or fragment, taken as written (ValidateAuth).
	Issuer string

	// Project marks a server the Project config defined and the user adopted (ADR 0104), as against
	// one from the user's own global config. Only the config layer sets it; the fences and the Allow
	// rule match read it, since a repo server is trusted only as far as its adoption reaches.
	Project bool
	// Pin is the adoption pin a Project stdio server's launch is checked against (ADR 0104 §4): the
	// Project root it starts in and resolves a relative command against, and the project files —
	// the program and any file its args or env values name — the user adopted it with. Only the
	// config layer sets it, beside Project; nil on a Project stdio server refuses its launch, and a
	// global server leaves it nil.
	Pin domain.ProjectPin
}

// Clone returns c with every list and map it carries copied, so the copy shares no backing storage
// with c. Nil stays nil exactly where c had nil — EnvAllowlist above all, where nil and a pointer to
// an empty list mean different things — and a non-nil EnvAllowlist gets a fresh pointer to its own
// copy of the list. Pin is an interface and stays shared, by design.
func (c ServerConfig) Clone() ServerConfig {
	c.Args = slices.Clone(c.Args)
	c.Env = slices.Clone(c.Env)
	if c.EnvAllowlist != nil {
		allowlist := slices.Clone(*c.EnvAllowlist)
		c.EnvAllowlist = &allowlist
	}
	c.Headers = maps.Clone(c.Headers)
	c.HeadersEnv = maps.Clone(c.HeadersEnv)
	return c
}

// Equal reports whether c and other would connect the same way, so a host that holds a live session
// for c knows whether other needs a fresh dial. Every field compares by value; Args, Env, Headers
// and HeadersEnv compare by content (a nil and an empty list or map are alike, since neither sends
// anything); EnvAllowlist by the list it points at, nil distinct from a pointer to an empty list,
// as the two scope a stdio child differently; HeadersEnv by the environment-variable NAMES it maps
// each header to, never by what those variables hold now. Pin compares by reflect.DeepEqual, the
// content comparison domain.ProjectPin's contract promises.
func (c ServerConfig) Equal(other ServerConfig) bool {
	return c.Name == other.Name &&
		c.Transport == other.Transport &&
		c.Command == other.Command &&
		slices.Equal(c.Args, other.Args) &&
		slices.Equal(c.Env, other.Env) &&
		envAllowlistsEqual(c.EnvAllowlist, other.EnvAllowlist) &&
		c.Endpoint == other.Endpoint &&
		maps.Equal(c.Headers, other.Headers) &&
		maps.Equal(c.HeadersEnv, other.HeadersEnv) &&
		c.Auth == other.Auth &&
		c.ClientID == other.ClientID &&
		c.ClientSecretEnv == other.ClientSecretEnv &&
		c.Issuer == other.Issuer &&
		c.Project == other.Project &&
		reflect.DeepEqual(c.Pin, other.Pin)
}

// envAllowlistsEqual compares two EnvAllowlist values: both nil, or both set to lists of the same
// keys in the same order.
func envAllowlistsEqual(a, b *[]string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.Equal(*a, *b)
}

// AuthOAuth is the one recognised ServerConfig.Auth value: apogee authorises to the server with an
// OAuth 2.1 bearer token it obtains through an interactive login.
const AuthOAuth = "oauth"

// reservedHeaderPrefix marks the header names the MCP protocol itself owns: the SDK sets
// Mcp-Session-Id and Mcp-Protocol-Version, and Mcp-Method / Mcp-Name per request, so every name
// under the prefix is refused rather than a list that a new SDK release would silently outgrow.
const reservedHeaderPrefix = "mcp-"

// reservedHeaders are the names, lower-cased, that the HTTP transports set themselves: a
// configured value would fight the transport's own framing, content negotiation or SSE resume.
var reservedHeaders = map[string]bool{
	"host":              true,
	"content-length":    true,
	"content-type":      true,
	"accept":            true,
	"connection":        true,
	"transfer-encoding": true,
	"last-event-id":     true,
}

// ValidateName refuses a Name that would make two qualified tool names ambiguous: one holding the
// "__" separator (`a__b` + `c` and `a` + `b__c` both qualify as `a__b__c`) or ending in "_" (`a_` +
// `b` and `a` + `_b` both qualify as `a___b`). With neither, the first "__" of a qualified name
// always ends the alias, so distinct (alias, tool) pairs never share a registry key. An empty name
// is not this rule's to judge (validateServers and the config loader each refuse it in their own
// words). The error names the key and the name.
func (cfg ServerConfig) ValidateName() error {
	if strings.Contains(cfg.Name, toolNameSeparator) {
		return fmt.Errorf("name: %q holds %q, which apogee puts between a server's name and its tool's — "+
			"two servers' tools could be offered under one name", cfg.Name, toolNameSeparator)
	}
	if strings.HasSuffix(cfg.Name, serverNameForbiddenSuffix) {
		return fmt.Errorf("name: %q ends in %q, which runs into the %q apogee puts before its tool's name — "+
			"two servers' tools could be offered under one name", cfg.Name, serverNameForbiddenSuffix, toolNameSeparator)
	}
	return nil
}

// serverNameForbiddenSuffix is what a server name may not end in: it would merge with the
// leading character of toolNameSeparator (ValidateName).
const serverNameForbiddenSuffix = "_"

// ValidateHeaders refuses a Headers / HeadersEnv pair that could not be sent as written: a name
// that is not an HTTP token, a name the transport or the MCP protocol sets itself (Host,
// Content-Length, Content-Type, Accept, Connection, Transfer-Encoding, Last-Event-ID, and every
// Mcp-* name — all case-insensitive), a literal value carrying CR, LF or NUL, one name configured
// twice (header names are case-insensitive, so `Authorization` in one map and `authorization` in
// the other are the same header), and a HeadersEnv entry with a blank variable name. Names are
// checked in sorted order, so the same config always earns the same refusal. The error names the
// key and the header, never a value.
func (cfg ServerConfig) ValidateHeaders() error {
	seen := make(map[string]string, len(cfg.Headers)+len(cfg.HeadersEnv))
	for _, name := range slices.Sorted(maps.Keys(cfg.Headers)) {
		if err := admitHeaderName("headers", name, seen); err != nil {
			return err
		}
		if strings.ContainsAny(cfg.Headers[name], "\r\n\x00") {
			return fmt.Errorf("headers: %q has a value with a line break or NUL in it — "+
				"a header value is one line of text", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.HeadersEnv)) {
		if err := admitHeaderName("headers-env", name, seen); err != nil {
			return err
		}
		if strings.TrimSpace(cfg.HeadersEnv[name]) == "" {
			return fmt.Errorf("headers-env: %q maps to no environment variable name — "+
				"the value is the NAME of the variable holding the header, not the header itself", name)
		}
	}
	return nil
}

// ValidateAuth refuses an `auth:` / `client-id:` / `client-secret-env:` / `issuer:` combination
// that could not do what it says: an Auth value other than AuthOAuth; AuthOAuth on any transport
// but streamable-http; a ClientID, ClientSecretEnv or Issuer without AuthOAuth; a ClientSecretEnv
// without the ClientID it is the secret of, or without the Issuer it may be sent to; an Issuer
// that is not an issuer URL (validateIssuer); and an Authorization header — in Headers or
// HeadersEnv, any case — beside AuthOAuth, which would fight the bearer token apogee sends itself.
//
// AuthOAuth on stdio or sse is a refusal, not the notice a transport-mismatched key earns
// elsewhere (internal/config's mcpEnvAllowlistNotices): an ignored `auth:` would leave the server
// connecting with no credentials while the user believes it authorised, so it is never downgraded
// to a notice. An entry that omits `transport:` is refused in transport-free wording, so no refusal
// ever prints an empty transport word. The error names the keys, never a value.
func (cfg ServerConfig) ValidateAuth() error {
	if cfg.Auth != "" && cfg.Auth != AuthOAuth {
		return fmt.Errorf("auth: %q is not a recognised value — the only one is %s", cfg.Auth, AuthOAuth)
	}
	if cfg.Auth == AuthOAuth && cfg.Transport != TransportStreamableHTTP {
		if cfg.Transport == "" {
			return fmt.Errorf("auth: %s needs transport: %s", AuthOAuth, TransportStreamableHTTP)
		}
		return fmt.Errorf("auth: %s needs transport: %s — this %s server would connect without it",
			AuthOAuth, TransportStreamableHTTP, cfg.Transport)
	}
	if cfg.Auth != AuthOAuth {
		if cfg.ClientID != "" {
			return fmt.Errorf("client-id: is read only with auth: %s — set auth: %s or drop the key",
				AuthOAuth, AuthOAuth)
		}
		if cfg.ClientSecretEnv != "" {
			return fmt.Errorf("client-secret-env: is read only with auth: %s — set auth: %s or drop the key",
				AuthOAuth, AuthOAuth)
		}
		if cfg.Issuer != "" {
			return fmt.Errorf("issuer: is read only with auth: %s — set auth: %s or drop the key",
				AuthOAuth, AuthOAuth)
		}
		return nil
	}
	if cfg.ClientSecretEnv != "" && cfg.ClientID == "" {
		return errors.New("client-secret-env: needs client-id: — the secret belongs to a client " +
			"registered ahead of time, and client-id: names that client")
	}
	if cfg.ClientSecretEnv != "" && strings.TrimSpace(cfg.Issuer) == "" {
		return errors.New("client-secret-env: needs issuer: — the secret is sent only to the " +
			"authorization server issuer: names, never to one the endpoint picks")
	}
	if cfg.Issuer != "" {
		if err := validateIssuer(cfg.Issuer); err != nil {
			return err
		}
	}
	for _, key := range []struct {
		name    string
		headers map[string]string
	}{{"headers", cfg.Headers}, {"headers-env", cfg.HeadersEnv}} {
		for _, name := range slices.Sorted(maps.Keys(key.headers)) {
			if strings.EqualFold(name, "Authorization") {
				return fmt.Errorf("%s: %q cannot be configured with auth: %s — apogee sends the "+
					"bearer token itself", key.name, name, AuthOAuth)
			}
		}
	}
	return nil
}

// validateIssuer refuses an `issuer:` value that cannot be an OAuth issuer (RFC 8414 §2): not an
// absolute http or https URL with a host, or one carrying user info, a query or a fragment. It is
// judged after trimming surrounding space, as mcpauth compares it, and never normalised: the pin
// is the exact string the authorization server's metadata names. The error names the key, never
// the value, which may carry credentials in its user info.
func validateIssuer(issuer string) error {
	parsed, err := url.Parse(strings.TrimSpace(issuer))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("issuer: is not an absolute http or https URL with a host — it names the " +
			"authorization server as its metadata's issuer does")
	}
	if parsed.User != nil {
		return errors.New("issuer: carries user info — an issuer URL names no user or password")
	}
	if strings.ContainsAny(strings.TrimSpace(issuer), "?#") {
		return errors.New("issuer: carries a query or fragment — an issuer URL has neither")
	}
	return nil
}

// admitHeaderName refuses one configured header name under key — not a token, reserved, or
// already configured (seen holds every admitted name, lower-cased, against the key it came from)
// — and records it in seen when it passes.
func admitHeaderName(key, name string, seen map[string]string) error {
	if !httpguts.ValidHeaderFieldName(name) {
		return fmt.Errorf("%s: %q is not a valid HTTP header name", key, name)
	}
	folded := strings.ToLower(name)
	if reservedHeaders[folded] || strings.HasPrefix(folded, reservedHeaderPrefix) {
		return fmt.Errorf("%s: %q is set by apogee's MCP transport itself and cannot be configured", key, name)
	}
	if earlier, ok := seen[folded]; ok {
		return fmt.Errorf("%s: %q is already configured under %s: — header names are case-insensitive, "+
			"so keep one", key, name, earlier)
	}
	seen[folded] = key
	return nil
}

// buildTransport constructs the SDK Transport for cfg, applying url-safety to the two HTTP
// transports. guard carries the host's url-safety policy plus the default-on, resolved-IP SSRF
// floor; the endpoint is checked pre-flight here for scheme/host (with ctx bounding the DNS
// lookup that pins it) and the connection dials under PinnedDialControl. An unknown transport, a
// missing or unparseable endpoint, an endpoint url-safety denies, and an endpoint that cannot be
// resolved are all connect-time errors (the Client surfaces them per server).
//
// host supplies the egress proxy resolver the two HTTP transports' client honours and the platform
// facilities a stdio server is launched, scoped and torn down through (see Host).
// workspaceRoot is the exec fence a stdio server's command is measured against; it is unused by
// the two HTTP transports, which launch nothing. The returned cmd, ProcessTeardown and CancelFunc
// are the launched process, the container holding its tree, and the cancel that ends the Cmd's own
// context — all three nil for an HTTP transport, and all three the caller's to run (Client.Close).
func buildTransport(ctx context.Context, host Host, cfg ServerConfig, guard security.URLGuard, workspaceRoot string) (mcpsdk.Transport, *exec.Cmd, platform.ProcessTeardown, context.CancelFunc, error) {
	switch cfg.Transport {
	case TransportStdio:
		return buildStdioTransport(host, cfg, workspaceRoot)
	case TransportSSE:
		transport, err := buildSSETransport(ctx, host, cfg, guard)
		return transport, nil, nil, nil, err
	case TransportStreamableHTTP:
		transport, err := buildStreamableTransport(ctx, host, cfg, guard)
		return transport, nil, nil, nil, err
	case "":
		return nil, nil, nil, nil, fmt.Errorf("mcp: server %q has no transport configured", cfg.Name)
	default:
		return nil, nil, nil, nil, fmt.Errorf("mcp: server %q has unknown transport %q (want stdio, sse, or streamable-http)", cfg.Name, cfg.Transport)
	}
}

// buildStdioTransport prepares the configured local command and returns the stdioTransport that
// launches it and speaks over its stdin/stdout. The command is the host's choice (a trusted launch
// — no URL floor); an empty command is refused so a misconfigured server fails loudly rather than
// launching nothing. The transport is START-FREE: the process exists only once the SDK's
// Client.Connect runs the transport's Connect, which is what lets a test build the Cmd and inspect
// or start it itself.
//
// The command is resolved on PATH through the exec fence (security.ResolveProgram), so what is
// launched is an ABSOLUTE program that does not live inside the workspace: a server binary the
// model could have authored — or a PATH entry pointing into the box — is refused at connect time
// rather than executed. Connect being all-or-nothing (bar a Project server whose pin moved or could
// not be checked, which it skips and reports — Client.Skipped), the operator meets that refusal at
// startup, where every other misconfigured server is met — or, for a server a mid-session edit adds,
// in that server's own connect-failed note (ADR 0109). For a global server cmd.Dir is
// deliberately NOT set: the server keeps starting in apogee's own working directory, the
// workspace, which is what filesystem-style MCP servers expect, and with argv[0] an absolute
// fenced path there is no relative lookup left for the working directory to decide.
//
// A Project server (cfg.Project, ADR 0104 §4) is launched only through its pin's Admit: every
// project file it was adopted with is re-hashed first, and one that changed, went missing or is
// newly named — or files that could not be checked at all — refuse the launch with a
// *domain.PinMovedError (the config layer proposes a changed server again on its next read, and
// drops one whose files it cannot read with its refused notice). Its relative
// command carrying a path separator (`./bin/server`) resolves against the admitted PinLaunch.Dir
// (the Project root), it starts there, and a program the fence refuses for lying inside the
// workspace is admitted only when it IS one of PinLaunch.Programs — a PATH hit inside the root
// (`node_modules/.bin`) or any other unpinned in-root program stays refused.
//
// The returned ProcessTeardown holds the launched process's whole tree — a POSIX process group, a
// Windows Job Object — so Client.Close reaps every descendant the server spawned rather than only
// the leader apogee's own shutdown ladder (stdinLadder.Close) signals. The Cmd carries a
// CANCELLABLE context, returned beside it, because platform.NewProcessTeardown wires cmd.Cancel
// (the process-group kill) and this function sets cmd.WaitDelay (the post-exit drain bound) — and
// exec.Cmd.Start refuses a non-nil Cancel on a Cmd built without a context. Neither fires while
// that context is live, so the cancel is what makes them real: Client.Close runs it once the
// ladder has returned, bounding a server that outlived it rather than leaving the ladder's
// cmd.Wait blocked with nothing behind it.
// The context is derived from context.Background, never the connect ctx — a stdio server's
// lifetime is the SESSION, and binding it to the sweep that dialled it would kill every server the
// moment Connect returned.
//
// TRUST NOTE (security-review L4): BY DEFAULT — no env-allowlist: key on the server — a configured
// stdio MCP server is launched with Apogee's FULL process environment (cmd.Environ()) plus the
// per-server cfg.Env, so it sees every secret the Apogee process holds (API keys, tokens). That
// default is DELIBERATE and is a conscious trust decision, not a leak: a global server's command is
// chosen by the host in global config (the same trust level as the toolchain Apogee invokes), and
// many MCP servers need inherited PATH/HOME/runtime vars to function. A Project server never gets
// that default: the config layer hands it the explicitly empty allowlist unless the repo names the
// variables it needs (ADR 0104 §6), and those names are part of what the user adopted. It is broader than the git tool's
// allowlisted env (gitexec.SafeEnv) on purpose. The opt-in for a host that wants to run a LESS-trusted
// stdio server is cfg.EnvAllowlist (`env-allowlist:` in config): naming it scrubs the launch down
// to those keys plus the platform's essentials, with PATH scoped away from the workspace exactly as
// gitexec.SafeEnv scopes git's, and an explicitly empty list hands the child the platform floor alone.
// cfg.Env is appended last either way, so a per-server variable still wins.
func buildStdioTransport(host Host, cfg ServerConfig, workspaceRoot string) (mcpsdk.Transport, *exec.Cmd, platform.ProcessTeardown, context.CancelFunc, error) {
	host = host.withStdioDefaults()
	if strings.TrimSpace(cfg.Command) == "" {
		return nil, nil, nil, nil, fmt.Errorf("mcp: stdio server %q has no command configured", cfg.Name)
	}
	program, dir, err := resolveStdioProgram(cfg, workspaceRoot)
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("mcp: stdio server %q: %w", cfg.Name, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, program, cfg.Args...)
	// Empty for a global server, which keeps apogee's own working directory (see above).
	cmd.Dir = dir
	switch {
	case cfg.EnvAllowlist != nil:
		// The opt-in scrub: only the named keys (plus the platform's essentials) reach the child,
		// with PATH scoped away from the workspace as gitexec.SafeEnv scopes git's. cfg.Env is appended
		// last so a per-server variable still wins over an inherited one of the same name.
		cmd.Env = append(host.Shell.ScopeEnv(workspaceRoot, *cfg.EnvAllowlist, nil), cfg.Env...)
	case len(cfg.Env) > 0:
		cmd.Env = append(cmd.Environ(), cfg.Env...)
	}
	// Built before the transport starts the command, as the facility requires: on POSIX the
	// process group is a fork-time property of the Cmd, and on Windows the Job Object has to exist
	// before there is a process to assign to it. The transport carries it too, because Connect is
	// where the process starts and so where it must join its container.
	td := host.NewTeardown(cmd)
	// After the teardown, which set the platform default: the host's own drain bound wins.
	cmd.WaitDelay = host.WaitDelay
	return &stdioTransport{cmd: cmd, td: td, terminateDuration: host.TerminateDuration}, cmd, td, cancel, nil
}

// resolveStdioProgram turns cfg.Command into the absolute program a stdio server launches and the
// directory it starts in, or the refusal that launch earns: the exec fence
// (security.ResolveProgram against workspaceRoot) for a global server, which keeps apogee's own
// working directory (dir empty); for a Project server first the pin's Admit — whose
// *domain.PinMovedError ConnectWith skips the server on — then security.ResolveProjectProgram: the
// fence with the admitted PinLaunch.Dir as the base of a relative command and the start directory,
// and PinLaunch.Programs admitted.
func resolveStdioProgram(cfg ServerConfig, workspaceRoot string) (program, dir string, err error) {
	if !cfg.Project {
		program, err = security.ResolveProgram(nil, cfg.Command, workspaceRoot, nil)
		return program, "", err
	}
	if cfg.Pin == nil {
		return "", "", errors.New("refusing to launch — a project server carries no adoption pin")
	}
	launch, err := cfg.Pin.Admit()
	if err != nil {
		return "", "", fmt.Errorf("refusing to launch — %w", err)
	}
	program, err = security.ResolveProjectProgram(cfg.Command, launch.Dir, workspaceRoot, nil, launch.Programs)
	if err != nil {
		return "", "", err
	}
	return program, launch.Dir, nil
}

// defaultStdioTerminateDuration is the rung wait a non-positive Host.TerminateDuration maps to:
// 5s, the value the SDK's own CommandTransport defaults to, so replacing that transport with
// stdioTransport changed nothing about how long a clean shutdown is given.
const defaultStdioTerminateDuration = 5 * time.Second

// stdioTransport is apogee's replacement for the SDK's CommandTransport: the same launch-and-speak
// shape, with the server's stdout read through a lineBoundedReader in its JSON-lines framing so
// one message can never grow past maxMCPMessageBytes (bounded.go) however many lines it spans,
// and the shutdown ladder apogee's own (stdinLadder). It is built start-free by
// buildStdioTransport; Connect is what starts the process.
type stdioTransport struct {
	cmd *exec.Cmd
	// td holds the launched process's tree; Connect hands it the process the moment Start
	// returns. Nil only in a transport built by hand without one.
	td                platform.ProcessTeardown
	terminateDuration time.Duration
}

// Connect takes the Cmd's stdout and stdin pipes, starts the process, places it under its teardown
// and connects the SDK's IOTransport over them. The Contain runs immediately after Start, before
// the handshake has sent a byte: on Windows a process joins its Job Object only by assignment after
// CreateProcess, and every descendant it spawns before that assignment escapes the job, so the
// window must be the sub-millisecond gap the tools funnel has (platform.RunWithTeardown), never the
// whole initialize round-trip — and a handshake that goes on to fail still leaves a contained tree
// for connectOne's reap to terminate. A failed Start returns before any session exists, which is
// what lets connectOne reap the never-launched process's teardown. The reader is NopCloser-wrapped, as the
// SDK's CommandTransport wraps it: closing the connection is the stdin ladder alone, never a close
// of the stdout pipe, so a server is asked to exit before it is signalled.
func (t *stdioTransport) Connect(ctx context.Context) (mcpsdk.Connection, error) {
	stdout, err := t.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stdin, err := t.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := t.cmd.Start(); err != nil {
		return nil, err
	}
	if t.td != nil {
		t.td.Contain(t.cmd)
	}
	terminate := t.terminateDuration
	if terminate <= 0 {
		terminate = defaultStdioTerminateDuration
	}
	transport := &mcpsdk.IOTransport{
		Reader: io.NopCloser(&lineBoundedReader{r: stdout, max: maxMCPMessageBytes, framing: frameJSONLines}),
		Writer: &stdinLadder{cmd: t.cmd, stdin: stdin, terminateDuration: terminate},
	}
	return transport.Connect(ctx)
}

// stdinLadder is the write half of a stdio connection: writes go to the server's stdin, and Close
// is the spec-shaped shutdown ladder — the SDK's pipeRWC.Close (mcp/cmd.go:62-99 at v1.6.1)
// re-implemented here so the connection's close stays exactly what it was under CommandTransport.
type stdinLadder struct {
	cmd               *exec.Cmd
	stdin             io.WriteCloser
	terminateDuration time.Duration
}

// Write hands p to the server's stdin.
func (s *stdinLadder) Write(p []byte) (int, error) {
	return s.stdin.Write(p)
}

// Close runs the stdio shutdown ladder the spec prescribes, in the SDK's pipeRWC.Close order:
// close stdin → wait up to terminateDuration for the server to exit → SIGTERM → wait again →
// SIGKILL → wait again. cmd.Wait runs once, in a goroutine, so each rung can give up on it
// without losing the exit; a failed SIGTERM skips its wait and escalates at once (the SDK's
// Windows behaviour, where the signal is unsupported). The ladder reaches the LEADER alone —
// Client.Close cancels the Cmd's context and reaps the process group after it returns.
func (s *stdinLadder) Close() error {
	if err := s.stdin.Close(); err != nil {
		return fmt.Errorf("closing stdin: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- s.cmd.Wait() }()
	wait := func() (bool, error) {
		select {
		case err := <-exited:
			return true, err
		case <-time.After(s.terminateDuration):
			return false, nil
		}
	}
	if done, err := wait(); done {
		return err
	}
	if err := s.cmd.Process.Signal(syscall.SIGTERM); err == nil {
		if done, err := wait(); done {
			return err
		}
	}
	if err := s.cmd.Process.Kill(); err != nil {
		return err
	}
	if done, err := wait(); done {
		return err
	}
	return errors.New("unresponsive subprocess")
}

// buildSSETransport builds an SSE client transport after vetting the endpoint, over an
// http.Client pinned to that endpoint's own addresses.
func buildSSETransport(ctx context.Context, host Host, cfg ServerConfig, guard security.URLGuard) (mcpsdk.Transport, error) {
	endpoint, client, err := vetEndpoint(ctx, host, cfg, guard)
	if err != nil {
		return nil, err
	}
	return &mcpsdk.SSEClientTransport{
		Endpoint:   endpoint,
		HTTPClient: client,
	}, nil
}

// buildStreamableTransport builds a streamable-http client transport the same way — same vetting,
// same pinned client. A server with `auth: oauth` also gets the OAuth handler over its binding
// (oauthBinding) that sets its stored bearer token on every request; the token rides the
// origin-pinned client, so it only ever reaches the configured endpoint's origin. The endpoint is
// vetted once and the binding built from that vetting: a second vet would pin DNS a second time.
func buildStreamableTransport(ctx context.Context, host Host, cfg ServerConfig, guard security.URLGuard) (mcpsdk.Transport, error) {
	endpoint, client, err := vetEndpoint(ctx, host, cfg, guard)
	if err != nil {
		return nil, err
	}
	transport := &mcpsdk.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: client,
	}
	if cfg.Auth == AuthOAuth {
		binding, err := oauthBinding(host, cfg, guard, endpoint, client)
		if err != nil {
			return nil, err
		}
		handler, err := mcpauth.NewHandler(mcpauth.HandlerConfig{Binding: binding})
		if err != nil {
			return nil, err
		}
		transport.OAuthHandler = handler
	}
	return transport, nil
}

// OAuthBinding vets an `auth: oauth` server's endpoint and assembles its OAuth binding, for a
// caller that must reach the server outside a session: `apogee mcp login`. It is vetEndpoint
// then oauthBinding, so the login sees exactly the refusals and the facts a connect does — the
// endpoint client is pinned to the endpoint's origin and carries the configured headers, the
// authorization-server client is the host's (Host.NewOAuthClient), and the secret is the
// `client-secret-env:` variable's value now.
func OAuthBinding(ctx context.Context, host Host, cfg ServerConfig, guard security.URLGuard) (mcpauth.Binding, error) {
	endpoint, endpointClient, err := vetEndpoint(ctx, host, cfg, guard)
	if err != nil {
		return mcpauth.Binding{}, err
	}
	return oauthBinding(host, cfg, guard, endpoint, endpointClient)
}

// oauthBinding assembles the OAuth facts an `auth: oauth` server's login and connect share, over
// its vetted endpoint and that endpoint's client: the host's token store, the
// authorization-server client (Host.NewOAuthClient, or mcpauth.NewAuthClient when the host names
// none), the configured client id and issuer, and the client secret. A host with no store and an
// unset `client-secret-env:` variable are refused naming the server, never a value. The secret
// variable is read here, on every call — so each login, connect and reconnect sends its current
// value, as HeadersEnv does — and never at config load, so it never sits in a loaded config.
func oauthBinding(
	host Host,
	cfg ServerConfig,
	guard security.URLGuard,
	endpoint string,
	endpointClient *http.Client,
) (mcpauth.Binding, error) {
	if host.OAuthStore == nil {
		return mcpauth.Binding{}, fmt.Errorf("mcp: server %q: auth: %s needs a token store, and this host has none",
			cfg.Name, AuthOAuth)
	}
	var secret string
	if cfg.ClientSecretEnv != "" {
		value, isSet := os.LookupEnv(cfg.ClientSecretEnv)
		if !isSet {
			return mcpauth.Binding{}, fmt.Errorf("mcp: server %q: client-secret-env: the environment variable %s is not set",
				cfg.Name, cfg.ClientSecretEnv)
		}
		secret = value
	}
	newClient := host.NewOAuthClient
	if newClient == nil {
		newClient = mcpauth.NewAuthClient
	}
	return mcpauth.Binding{
		Name:           cfg.Name,
		Endpoint:       endpoint,
		Store:          host.OAuthStore,
		EndpointClient: endpointClient,
		AuthClient:     newClient(guard, host.Proxy),
		ClientID:       cfg.ClientID,
		ClientSecret:   secret,
		Issuer:         cfg.Issuer,
	}, nil
}

// vetEndpoint turns a configured HTTP endpoint into the two things an SDK transport needs: the
// ONE normalised endpoint string and the http.Client to speak it over. Both come from the same
// checked form, which is the point — the SDK used to be handed the RAW cfg.Endpoint while the
// guard judged the normalised one, the same check-one-string/dial-another divergence the native
// funnel removed (M-1). Whatever this returns as the endpoint is exactly what url-safety
// approved.
//
// The client is security's guarded client (URLGuard.GuardedClient) under DialPinDestination: the
// connection is pinned to the endpoint's own resolved addresses — and, when host's egress proxy
// applies to this endpoint, to the PROXY's addresses too, because that is what the transport
// actually dials. This is where a private endpoint (or a proxy on loopback or the LAN) becomes
// reachable — and where a redirect or a rebind to a DIFFERENT private address stays refused. An
// endpoint, or a proxy, that cannot be resolved fails the connect here, as the endpoint did under
// the pre-flight floor. Redirects are not followed (a server that redirects must be configured
// at the URL it redirects to), and there is no client timeout: the connection is session-long,
// its requests bounded by their contexts and the per-call deadline instead.
//
// Above the dial control, every request is pinned to the endpoint's canonical origin by
// security's OriginPinTransport, the outermost layer, worded with this package's refusal; the
// SSE transport resolves a server's `endpoint` event with no origin check, and the pin is what
// keeps that event from moving the POST channel anywhere the operator's allow/deny decision was
// never made. Beneath the pin, boundedBodyTransport holds every response body to the message
// bound, and headerTransport sets the configured Headers / HeadersEnv on every request — beneath
// the pin, so a header (an auth token above all) only ever reaches the configured origin.
// Beneath the bound, sessionCloseTransport gives the session-closing DELETE the one deadline the
// client otherwise lacks (sessionCloseTimeout), because the SDK sends it on a context no caller
// can cancel. HeadersEnv is read here, so each connect and reconnect sends the variable's current value; an
// unset variable fails the connect.
//
// Every refusal names the server — a reconnect's per-server transcript note and the settings row's
// failure have no other source for it —
// and none names a proxy value or its credentials, nor a header value.
func vetEndpoint(ctx context.Context, host Host, cfg ServerConfig, guard security.URLGuard) (string, *http.Client, error) {
	u, err := checkEndpoint(ctx, cfg, guard)
	if err != nil {
		return "", nil, err
	}
	header, err := resolveHeaders(cfg)
	if err != nil {
		return "", nil, err
	}
	client, err := guard.GuardedClient(ctx, u, security.GuardedClientOptions{
		Proxy:  host.Proxy,
		Policy: security.DialPinDestination,
		OriginRefusal: fmt.Errorf("mcp: server %q: %w: a request left the configured endpoint's origin",
			cfg.Name, security.ErrURLBlocked),
		WrapTransport: func(next http.RoundTripper) http.RoundTripper {
			var layered http.RoundTripper = &boundedBodyTransport{next: &sessionCloseTransport{next: next}}
			if len(header) > 0 {
				layered = &headerTransport{next: layered, header: header}
			}
			return layered
		},
	})
	if err != nil {
		return "", nil, endpointRefusal(cfg.Name, err)
	}
	return u.String(), client, nil
}

// endpointRefusal words a GuardedClient refusal in this package's own sentences, unchanged from
// the ones the connect has always produced. An unusable proxy and an origin-less endpoint wrap
// security.ErrURLBlocked bare; a dial target that could not be pinned wraps the pin's own
// failure, never security's PinError text, so the sentence names the host that failed and
// nothing else.
func endpointRefusal(serverName string, err error) error {
	var pinErr *security.PinError
	switch {
	case errors.Is(err, security.ErrProxyUnusable):
		// The proxy value is deliberately NOT interpolated: the resolver quotes it back and a
		// proxy URL may carry credentials — the same reasoning checkEndpoint's bare wording rests on.
		return fmt.Errorf("mcp: server %q: %w: the configured egress proxy is not a usable URL",
			serverName, security.ErrURLBlocked)
	case errors.Is(err, security.ErrNoOrigin):
		return fmt.Errorf("mcp: server %q: %w: the endpoint has no origin to pin", serverName, security.ErrURLBlocked)
	case errors.As(err, &pinErr):
		return fmt.Errorf("mcp: server %q endpoint blocked by url-safety: %w", serverName, pinErr.Err)
	default:
		return fmt.Errorf("mcp: server %q endpoint blocked by url-safety: %w", serverName, err)
	}
}

// ErrEndpointDenied marks the one refusal of an HTTP-transported endpoint that is the OPERATOR's
// own policy rather than a malformed value: the url-safety host lists closed it. It is a sentinel
// because a caller that partitions a set (Admit) has to word the two differently — a closed host is
// news about the policy the human just edited, an unparseable endpoint is news about their typo —
// and the wrapped guard error alone does not separate them. The sentence it contributes is unchanged
// from the one this check has always produced.
var ErrEndpointDenied = errors.New("endpoint blocked by url-safety")

// checkEndpoint refuses an empty or unparseable endpoint, runs the pre-flight url-safety check
// on an HTTP-transported server's endpoint, and returns the ONE normalised form the transport is
// to be given.
//
// The check is scheme/host allow-deny ONLY: the guard's resolved-IP SSRF floor is deliberately
// disabled for it (one of the two production uses of DisableIPFloor; internal/webhook's pre-flight
// of a webhook Reaction's operator-named `url:` is the other). The floor exists to stop the
// MODEL pivoting to internal addresses; an `mcp-servers:` endpoint is config-file-only, so the
// floor there refused the user's own localhost/LAN server and — Connect being all-or-nothing for
// every refusal but a moved Project pin — made apogee fail to start, with no config escape. The
// user's allow/deny host policy still applies, and the connection is pinned to this endpoint's
// addresses by vetEndpoint. See ADR 0012, Amendment (2026-07-26).
//
// ctx is threaded into the guard for the same reason it always was — a check that resolves is a
// check that can hang — even though the floorless form performs no lookup itself. The one lookup
// this path now makes is pinning's, in vetEndpoint, under the same ctx.
func checkEndpoint(ctx context.Context, cfg ServerConfig, guard security.URLGuard) (*url.URL, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, fmt.Errorf("mcp: %s server %q has no endpoint configured", cfg.Transport, cfg.Name)
	}
	u, err := security.NormalizeURL(cfg.Endpoint)
	if err != nil {
		// The parse error's own text is deliberately NOT interpolated: it quotes the endpoint
		// back, and a configured endpoint may carry a token in its query — the same reasoning
		// security's own bare "unparseable url" rests on.
		return nil, fmt.Errorf("mcp: server %q has an unparseable endpoint", cfg.Name)
	}
	if err := guard.DisableIPFloor().CheckContext(ctx, u.String()); err != nil {
		return nil, fmt.Errorf("mcp: server %q %w: %w", cfg.Name, ErrEndpointDenied, err)
	}
	return u, nil
}

// newEndpointRedactor builds the redactor that cuts an HTTP-transported server's configured
// endpoint to its bare origin in the error text this package surfaces (security.OriginRedactor).
// It returns nil — the identity — for a stdio server, which has no endpoint to hide, and for an
// endpoint with no scheme or host, which never reached a transport.
func newEndpointRedactor(cfg ServerConfig) *security.OriginRedactor {
	if cfg.Transport != TransportSSE && cfg.Transport != TransportStreamableHTTP {
		return nil
	}
	return security.NewOriginRedactor(cfg.Endpoint)
}

// resolveHeaders builds the header set an HTTP-transported server's requests carry: Headers as
// written, then each HeadersEnv entry read from the environment now. Names are taken in sorted
// order, so the same config always names the same missing variable. An unset variable is an
// error naming the server, the header and the variable — never a value, and never the endpoint.
// A config with neither map yields nil.
func resolveHeaders(cfg ServerConfig) (http.Header, error) {
	if len(cfg.Headers) == 0 && len(cfg.HeadersEnv) == 0 {
		return nil, nil
	}
	header := make(http.Header, len(cfg.Headers)+len(cfg.HeadersEnv))
	for _, name := range slices.Sorted(maps.Keys(cfg.Headers)) {
		header.Set(name, cfg.Headers[name])
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.HeadersEnv)) {
		envName := cfg.HeadersEnv[name]
		value, ok := os.LookupEnv(envName)
		if !ok {
			return nil, fmt.Errorf("mcp: server %q: header %s: the environment variable %s is not set",
				cfg.Name, name, envName)
		}
		header.Set(name, value)
	}
	return header, nil
}

// headerTransport is the RoundTripper beneath the origin pin that sets the configured headers on
// every request. It clones the request first — a RoundTripper must not modify the request it is
// handed — and Set replaces any value already there, though ValidateHeaders keeps every name
// the transport or the SDK sets itself out of the set.
type headerTransport struct {
	next   http.RoundTripper
	header http.Header
}

// RoundTrip forwards a clone of req carrying the configured headers.
func (t *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	for name, values := range t.header {
		out.Header[name] = slices.Clone(values)
	}
	return t.next.RoundTrip(out)
}

// boundedBodyTransport is the RoundTripper beneath the origin pin: it hands every
// response body to the SDK wrapped in a boundedBody, so an HTTP-transported server meets the
// same 4 MiB message bound (bounded.go) as a stdio server's stdout. The bound is cumulative per
// message, never per line, and the message is read off the Content-Type's base media type: a
// text/event-stream body is bounded per event (the count resets at each blank line), so a
// long-lived SSE stream is never cut for having carried many events, only for one event that
// cannot fit; any other body — a streamable JSON reply above all — is one message, and the read
// errors (never silently truncates) once the whole body passes the cap. The HTTP-lane outcome
// differs from stdio's dead connection: the body read errors; a plain JSON reply fails its call,
// and a streamable SSE reply stalls the call until its ctx, the SDK's retry budget or the
// 5-minute per-call deadline (mcpCallTimeout, tool.go) ends it.
type boundedBodyTransport struct {
	next http.RoundTripper
}

// RoundTrip forwards the request and wraps a successful response's body; an error, or a
// response with no body, passes through untouched.
func (t *boundedBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.next.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	resp.Body = &boundedBody{
		lineBoundedReader: lineBoundedReader{
			r:       resp.Body,
			max:     maxMCPMessageBytes,
			framing: framingForContentType(resp.Header.Get("Content-Type")),
		},
		Closer: resp.Body,
	}
	return resp, nil
}

// sessionCloseTimeout is the backstop on the DELETE that closes a streamable-http session: 30
// seconds, fixed (no config key), sized for a slow local server on a loaded box, since the DELETE
// is a bodiless request a live server answers at once. It is the longest a close — Client.Close,
// or the SDK's own close of a dial whose initialize failed or was cancelled — waits on a server
// that never answers. It is a package var only to give the close test a seam short enough to run
// in milliseconds (a test that shrinks it must not run in parallel).
var sessionCloseTimeout = 30 * time.Second

// sessionCloseTransport is the RoundTripper beneath boundedBodyTransport that bounds the DELETE
// a streamable-http session's close sends. The SDK sends it on the connection's own context,
// detached from the dial's and cancelled only after the DELETE returns, so a server that never
// answers would hold the close — and the quit of a session whose dial is stuck — for ever. Every
// other request passes through untouched: they are bounded by their callers' contexts and the
// per-call deadline. The SSE transport's close sends no request, so on its client this never
// fires.
type sessionCloseTransport struct {
	next http.RoundTripper
}

// RoundTrip forwards a DELETE under sessionCloseTimeout, releasing the deadline's timer when the
// response body is closed (or, for a body the SDK discards unread, when the deadline passes or
// the connection's context is cancelled), and forwards any other request unchanged.
func (t *sessionCloseTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodDelete {
		return t.next.RoundTrip(req)
	}
	ctx, cancel := context.WithTimeout(req.Context(), sessionCloseTimeout)
	resp, err := t.next.RoundTrip(req.WithContext(ctx))
	if err != nil || resp == nil || resp.Body == nil {
		cancel()
		return resp, err
	}
	resp.Body = &cancelOnCloseBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

// cancelOnCloseBody is a DELETE response's body under sessionCloseTransport: Close closes the
// real body and then releases the request's deadline, which must outlive RoundTrip because the
// body is read under it.
type cancelOnCloseBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

// Close closes the real body, then cancels the deadline's context.
func (b *cancelOnCloseBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// boundedBody is the io.ReadCloser a wrapped response carries: reads go through the message bound,
// and Close closes the ORIGINAL body. The SDK closes resp.Body itself — the SSE stream in Close,
// handleJSON after its ReadAll, processStream on drain — so a NopCloser here would never close
// the real body and every connection would leak.
type boundedBody struct {
	lineBoundedReader
	io.Closer
}
