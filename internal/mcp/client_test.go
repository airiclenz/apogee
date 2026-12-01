package mcp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/testtime"
)

// connectOneWaitBudget is how long the close tests wait for a dial to reach its server, and for a
// cancelled dial to return: far past the shrunk sessionCloseTimeout, so only a close that is not
// bounded at all outlasts it.
var connectOneWaitBudget = testtime.Budget(30 * time.Second)

// directHost dials the test server through an injected resolver that names no proxy. A nil
// Host.Proxy is http.ProxyFromEnvironment, which net/http reads once per process: a non-parallel
// test here that dialled through it would decide what
// TestVetEndpoint_TheEgressProxyComesFromTheEnvironment sees.
var directHost = Host{Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}

// A streamable-http server that takes the dial's requests and never answers any of them — the
// session's closing DELETE included — no longer holds a cancelled dial: the SDK closes the failed
// dial inside Connect with a DELETE on a context the dial's cancel never reaches, and
// sessionCloseTransport's backstop is what lets connectOne return. Not parallel: it shrinks the
// package-level sessionCloseTimeout.
func TestConnectOne_CancelledDialOfASilentServerReturns(t *testing.T) {
	saved := sessionCloseTimeout
	sessionCloseTimeout = testtime.Fixed(200 * time.Millisecond)
	t.Cleanup(func() { sessionCloseTimeout = saved })

	dialReached := make(chan struct{})
	var reachOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		// The body is drained first because net/http notices a dropped client — and cancels
		// r.Context() — only once it is reading the connection again, which it does not do while
		// a request body remains unread.
		_, _ = io.Copy(io.Discard, r.Body)
		reachOnce.Do(func() { close(dialReached) })
		<-r.Context().Done()
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	cfg := ServerConfig{Name: "silent", Transport: TransportStreamableHTTP, Endpoint: srv.URL + "/mcp"}
	workspace := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	returned := make(chan error, 1)
	go func() {
		returned <- (&Client{}).connectOne(ctx, directHost, cfg, security.URLGuard{}, workspace)
	}()
	select {
	case <-dialReached:
	case <-time.After(connectOneWaitBudget):
		t.Fatalf("the dial never reached the server within %v", connectOneWaitBudget)
	}
	cancel()

	select {
	case err := <-returned:
		if err == nil {
			t.Errorf("connectOne returned nil for a cancelled dial; want its connect error")
		}
	case <-time.After(connectOneWaitBudget):
		t.Fatalf("connectOne still waiting %v after its dial was cancelled; want the close bounded", connectOneWaitBudget)
	}
}

// A streamable-http server that answers still gets its session's close: Client.Close sends the
// DELETE and the server sees it before Close returns. Not parallel: it reads the package-level
// sessionCloseTimeout another test of this package shrinks.
func TestClientClose_AnsweringServerGetsTheSessionDelete(t *testing.T) {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "answering", Version: "v0.0.1"}, nil)
	handler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return server }, nil)
	var deletes atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		srv.CloseClientConnections()
		srv.Close()
	})
	cfg := ServerConfig{Name: "answering", Transport: TransportStreamableHTTP, Endpoint: srv.URL + "/mcp"}
	ctx, cancel := context.WithTimeout(context.Background(), connectOneWaitBudget)
	t.Cleanup(cancel)

	c, err := ConnectWith(ctx, directHost, []ServerConfig{cfg}, security.URLGuard{}, t.TempDir())
	if err != nil {
		t.Fatalf("ConnectWith: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("Close: %v; want a clean close", err)
	}

	if got := deletes.Load(); got != 1 {
		t.Errorf("the server saw %d DELETE request(s); want the session's one close", got)
	}
}
