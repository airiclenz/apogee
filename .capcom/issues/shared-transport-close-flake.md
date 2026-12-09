---
title: A parallel test's HTTP request breaks when another test closes its httptest server
status: done
type: task
priority: 2
created: 2026-12-09T18:55:34Z
closed: 2026-12-09T18:55:34Z
reason: Each at-risk client and the stub's recording proxies now own a cloned transport; targeted -race runs green.
---

Windows CI run 48369690514 (HEAD 7b1ee2a6b) failed `TestLoginRefusesAnotherIssuer/the_fallback_origin_is_not_the_issuer` in `internal/mcpauth`: `probe the endpoint: Post "http://127.0.0.1:…": net/http: HTTP/1.x transport connection broken: http: CloseIdleConnections called`.

**Cause.** `httptest.Server.Close` always calls `http.DefaultTransport.CloseIdleConnections()`. A test client with no `Transport` (or `http.DefaultClient`, `http.Get`) shares that transport, so a parallel test closing its own server can kill the connection another test just took. Go does not retry a POST on that error.

**Where.** Test clients in `internal/mcpauth` (`loopbackClient`), `internal/mcp` (`oauthHost`), `cmd/apogee` (`loopbackAuthClient`, callback GETs), `internal/provider` (the injected-client case), `internal/stubllm` and `cmd/stubllm` tests; and the stub's own recording proxies (`internal/stubllm/record.go`, `capture.go`), whose `httputil.ReverseProxy` had no transport.

## Acceptance

- Every request those tests send, and every request the stub's recording proxies forward, goes over a transport of its own, never `http.DefaultTransport`.
- The touched packages pass under `-race`, and `make check` is green.
