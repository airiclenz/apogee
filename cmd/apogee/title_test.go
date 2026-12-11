package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/testtime"
	"github.com/airiclenz/apogee/internal/title"
)

// stalledReplyBackstop bounds the stalled server below. Nothing under test should reach it — every
// call is abandoned within milliseconds — so it exists purely so a broken deadline leaves a failed
// assertion rather than a hung suite.
var stalledReplyBackstop = testtime.Budget(5 * time.Second)

// noDialect is the dialect closure every case that is NOT about the dialect wires: the zero, which
// emits the historical chat_template_kwargs shape these tests were all written against.
func noDialect() provider.EffortDialect { return provider.EffortDialectNone }

// titleRequest is the part of the naming call's body the assertions read back: which model it was
// addressed to, and what the model was actually asked.
type titleRequest struct {
	Model    string `json:"model"`
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Authorization string
}

// titleServer stands in for an OpenAI-compatible server answering one naming call with reply. It
// records the request it received so the test can prove which binding built it.
func titleServer(t *testing.T, reply string) (*httptest.Server, *titleRequest) {
	t.Helper()
	var got titleRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode naming request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		got.Authorization = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		body, err := json.Marshal(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": reply}}},
		})
		if err != nil {
			t.Errorf("marshal stub reply: %v", err)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

// titleAttempt is one scripted answer from scriptedTitleServer: a non-zero status fails that
// attempt with errBody, otherwise it is answered 200 with a completion carrying content and
// finishReason.
type titleAttempt struct {
	status       int
	errBody      string
	content      string
	finishReason string
}

// scriptedTitleServer answers successive naming POSTs from script, recording each request body
// verbatim so a test can prove what a re-send carried and what it dropped. A POST past the end of
// the script fails the test on the spot: the wiring made more attempts than the case allows, which
// is the assertion every fallback case here rests on. The returned accessor copies the record under
// the lock, so a test may read it while the server is still up.
func scriptedTitleServer(t *testing.T, script ...titleAttempt) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read naming request: %v", err)
			http.Error(w, "unreadable request", http.StatusBadRequest)
			return
		}
		mu.Lock()
		bodies = append(bodies, string(raw))
		attempt := len(bodies)
		mu.Unlock()

		if attempt > len(script) {
			t.Errorf("naming POST %d; the script allows %d — the wiring made an extra attempt", attempt, len(script))
			http.Error(w, "unscripted attempt", http.StatusInternalServerError)
			return
		}
		scripted := script[attempt-1]
		if scripted.status != 0 {
			http.Error(w, scripted.errBody, scripted.status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		body, err := json.Marshal(map[string]any{"choices": []map[string]any{{
			"message":       map[string]string{"content": scripted.content},
			"finish_reason": scripted.finishReason,
		}}})
		if err != nil {
			t.Errorf("marshal scripted reply: %v", err)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), bodies...)
	}
}

// The generator's whole job: one round-trip to the server the session is bound to RIGHT NOW,
// returning the reply untouched. The second half is why the client is built per call rather than
// held — a `/server` switch (or a rebind) moves the binding, and the very next naming call must
// follow it without any seam changing shape.
func TestTitleGeneratorFollowsTheCurrentBinding(t *testing.T) {
	t.Parallel()

	first, firstReq := titleServer(t, "fix the flaky parser test")
	second, secondReq := titleServer(t, "rename the session browser rows")

	binding := upstreamBinding{Dial: apogee.Dial{Endpoint: first.URL, APIKey: "key-a"}, Model: "model-a"}
	wiring := newTitleWiring(func() upstreamBinding { return binding }, noDialect, "/home/dev/apogee")

	got, err := wiring.generate(context.Background(), []string{"the parser test fails every other run"})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if want := "fix the flaky parser test"; got != want {
		t.Errorf("generate = %q; want the stubbed reply %q", got, want)
	}
	if firstReq.Model != "model-a" {
		t.Errorf("request model = %q; want the bound model-a — the call was not addressed to the binding", firstReq.Model)
	}
	if firstReq.Authorization != "Bearer key-a" {
		t.Errorf("request Authorization = %q; want the binding's key — a keyed server would refuse the naming call",
			firstReq.Authorization)
	}
	// The workspace basename and the first prompt ride as CONTEXT; the browser row shows the
	// workspace itself, so this proves the call was built from this session's facts, not that the
	// title may repeat them.
	user := firstReq.Messages[len(firstReq.Messages)-1].Content
	if !strings.Contains(user, "apogee") || !strings.Contains(user, "the parser test fails every other run") {
		t.Errorf("user message = %q; want the workspace basename and the first prompt", user)
	}

	binding = upstreamBinding{Dial: apogee.Dial{Endpoint: second.URL, APIKey: "key-b"}, Model: "model-b"}

	got, err = wiring.generate(context.Background(), []string{"the browser rows are unreadable"})
	if err != nil {
		t.Fatalf("generate after the switch: %v", err)
	}
	if want := "rename the session browser rows"; got != want {
		t.Errorf("generate after the switch = %q; want %q — the call did not follow the new binding", got, want)
	}
	if secondReq.Model != "model-b" || secondReq.Authorization != "Bearer key-b" {
		t.Errorf("second request = model %q, auth %q; want model-b and the new server's key",
			secondReq.Model, secondReq.Authorization)
	}
}

// The other half of "the call is built from the server the session is on NOW": its "answer without
// thinking" ask has to be SPELLED the way that server reads it (ADR 0060), so the wiring reads the
// dialect the last beat observed at call time exactly as it reads the binding. Three namings across
// three dialects therefore put three different shapes of the same ask on the wire. WHICH bytes each
// dialect becomes is provider.applyEffort's business and pinned there; asserted here on the raw body
// the way TestTitleGeneratorFallsBackWhenTheThinkingKwargIsRejected already is.
func TestTitleGeneratorFollowsTheObservedDialect(t *testing.T) {
	t.Parallel()

	reply := titleAttempt{content: "fix the flaky parser test", finishReason: "stop"}
	srv, bodies := scriptedTitleServer(t, reply, reply, reply)

	binding := upstreamBinding{Dial: apogee.Dial{Endpoint: srv.URL}, Model: "model-a"}
	observed := provider.EffortDialectNone
	wiring := newTitleWiring(
		func() upstreamBinding { return binding },
		func() provider.EffortDialect { return observed },
		"/home/dev/apogee")

	for _, dialect := range []provider.EffortDialect{
		provider.EffortDialectReasoning, provider.EffortDialectKwargs, provider.EffortDialectOff,
	} {
		observed = dialect
		if _, err := wiring.generate(context.Background(), []string{"the parser test fails every other run"}); err != nil {
			t.Fatalf("generate on the %q dialect: %v", dialect, err)
		}
	}

	sent := bodies()
	if len(sent) != 3 {
		t.Fatalf("server saw %d naming POSTs; want one per dialect", len(sent))
	}

	// OpenRouter's shape: the ask is a `reasoning` object switched off, and llama.cpp's field is
	// nowhere on the wire.
	if !strings.Contains(sent[0], `"reasoning"`) || !strings.Contains(sent[0], `"enabled":false`) {
		t.Errorf("reasoning-dialect body = %s; want the ask as a reasoning object switched off", sent[0])
	}
	if strings.Contains(sent[0], "chat_template_kwargs") {
		t.Errorf("reasoning-dialect body = %s; want no chat_template_kwargs — that is another server's shape", sent[0])
	}
	// llama.cpp's shape: the historical kwarg, and no top-level reasoning key.
	if !strings.Contains(sent[1], "chat_template_kwargs") || !strings.Contains(sent[1], `"enable_thinking":false`) {
		t.Errorf("kwargs-dialect body = %s; want the ask inside chat_template_kwargs", sent[1])
	}
	if strings.Contains(sent[1], `"reasoning"`) {
		t.Errorf("kwargs-dialect body = %s; want no reasoning object", sent[1])
	}
	// The `off` dialect is a server that takes no dial at all: nothing effort-related is emitted in
	// any shape, which is the only mapping that cannot make such a server refuse the naming call.
	for _, unwanted := range []string{"chat_template_kwargs", `"reasoning"`, "reasoning_effort"} {
		if strings.Contains(sent[2], unwanted) {
			t.Errorf("off-dialect body = %s; want nothing effort-related on the wire, found %s", sent[2], unwanted)
		}
	}
}

// A naming call that never lands must fail as an error the caller can drop, not hang the Cmd
// goroutine that fired it — from either bound: the caller's own context, or the wiring's
// request timeout (titleRequestTimeout in production, generous because a queued call is expected).
func TestTitleGeneratorSurfacesADeadline(t *testing.T) {
	t.Parallel()

	// Answers nothing until the request is abandoned, so the only outcome available is a deadline.
	// The body is drained first because that is what puts the server back on the connection, where
	// it can notice the client giving up and cancel the request context; the timer is the backstop
	// that keeps a FAILING assertion from hanging the suite (httptest's Close waits for handlers).
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(stalledReplyBackstop):
		}
	}))
	t.Cleanup(srv.Close)

	binding := func() upstreamBinding { return upstreamBinding{Dial: apogee.Dial{Endpoint: srv.URL}, Model: "model-a"} }

	t.Run("the caller's context", func(t *testing.T) {
		t.Parallel()
		wiring := newTitleWiring(binding, noDialect, "/home/dev/apogee")
		ctx, cancel := context.WithTimeout(context.Background(), testtime.Fixed(50*time.Millisecond))
		defer cancel()

		got, err := wiring.generate(ctx, []string{"name this session"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("generate = (%q, %v); want a context deadline error", got, err)
		}
	})

	t.Run("the wiring's request timeout", func(t *testing.T) {
		t.Parallel()
		wiring := newTitleWiring(binding, noDialect, "/home/dev/apogee")
		wiring.requestTimeout = 30 * time.Millisecond

		got, err := wiring.generate(context.Background(), []string{"name this session"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("generate = (%q, %v); want a context deadline error from the request timeout", got, err)
		}
	})
}

// One naming call is ONE POST. The Client's default policy re-POSTs a faulted attempt twice, which
// on a single-slot server would spend three queue slots — each bounded by the generous
// titleRequestTimeout — ahead of the user's next Exchange, all for a cosmetic result the caller drops
// the moment it fails. The wiring therefore turns retries off, and this is what pins that.
func TestTitleGeneratorDoesNotRetry(t *testing.T) {
	t.Parallel()

	// 503 is retryable under the default policy: the one answer that would draw a second POST out of
	// a client that still had a retry budget, and so the only one that can prove the budget is gone.
	var attempts atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		http.Error(w, "overloaded", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	binding := upstreamBinding{Dial: apogee.Dial{Endpoint: srv.URL}, Model: "model-a"}
	wiring := newTitleWiring(func() upstreamBinding { return binding }, noDialect, "/home/dev/apogee")

	got, err := wiring.generate(context.Background(), []string{"name this session"})
	if err == nil {
		t.Fatalf("generate = (%q, nil); want the 503 surfaced as an error the caller can drop", got)
	}
	if n := attempts.Load(); n != 1 {
		t.Errorf("server saw %d naming POSTs; want exactly 1 — a retried title re-enters the queue", n)
	}
}

// A thinking model on a server that ignored the "no reasoning" switch spends the whole token cap
// arriving at a title and returns finish_reason "length" with nothing in it. That is a cause the
// caller can name, so it comes back as title.ErrTruncated rather than as an empty reply with no
// error — which reads exactly like the model answering with garbage.
func TestTitleGeneratorNamesATruncatedReply(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		content      string
		finishReason string
		wantTitle    string
		wantTruncErr bool
	}{
		{name: "empty at the cap", finishReason: "length", wantTruncErr: true},
		{name: "whitespace at the cap", content: " \n\t ", finishReason: "length", wantTruncErr: true},
		// A cut-off reply that still carries text is not this failure: a truncated title is a title,
		// and the sanitizer TUI-side is what decides whether it survives.
		{name: "cut off mid-title", content: "fix the flaky parser", finishReason: "length",
			wantTitle: "fix the flaky parser"},
		// An empty reply the server considers COMPLETE stays the generic nothing-usable case the
		// sanitizer already reports; only the cap makes it ErrTruncated.
		{name: "empty but complete", finishReason: "stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv, _ := scriptedTitleServer(t, titleAttempt{content: tc.content, finishReason: tc.finishReason})
			binding := upstreamBinding{Dial: apogee.Dial{Endpoint: srv.URL}, Model: "model-a"}
			wiring := newTitleWiring(func() upstreamBinding { return binding }, noDialect, "/home/dev/apogee")

			got, err := wiring.generate(context.Background(), []string{"name this session"})
			switch {
			case tc.wantTruncErr && !errors.Is(err, title.ErrTruncated):
				t.Fatalf("generate = (%q, %v); want title.ErrTruncated so the caller can say what happened", got, err)
			case !tc.wantTruncErr && err != nil:
				t.Fatalf("generate = (%q, %v); want no error", got, err)
			}
			if !tc.wantTruncErr && got != tc.wantTitle {
				t.Errorf("generate = %q; want the reply passed through as %q", got, tc.wantTitle)
			}
		})
	}
}

// The "answer without thinking" intent rides as a chat_template_kwargs object — a field llama.cpp
// accepts and a stricter OpenAI-compatible server may reject outright. One re-send without it is
// what keeps asking for it from turning "naming fails on big sessions" into "naming fails always".
func TestTitleGeneratorFallsBackWhenTheThinkingKwargIsRejected(t *testing.T) {
	t.Parallel()

	srv, bodies := scriptedTitleServer(t,
		titleAttempt{status: http.StatusBadRequest, errBody: `{"error":"unknown field: chat_template_kwargs"}`},
		titleAttempt{content: "fix the flaky parser test", finishReason: "stop"},
	)
	binding := upstreamBinding{Dial: apogee.Dial{Endpoint: srv.URL}, Model: "model-a"}
	wiring := newTitleWiring(func() upstreamBinding { return binding }, noDialect, "/home/dev/apogee")

	got, err := wiring.generate(context.Background(), []string{"the parser test fails every other run"})
	if err != nil {
		t.Fatalf("generate: %v; want the fallback attempt's title", err)
	}
	if want := "fix the flaky parser test"; got != want {
		t.Errorf("generate = %q; want %q from the re-send", got, want)
	}

	sent := bodies()
	if len(sent) != 2 {
		t.Fatalf("server saw %d naming POSTs; want the rejected attempt and exactly one fallback", len(sent))
	}
	if !strings.Contains(sent[0], "chat_template_kwargs") {
		t.Errorf("first request body = %s; want the thinking kwarg on the attempt that is allowed to fail", sent[0])
	}
	if strings.Contains(sent[1], "chat_template_kwargs") {
		t.Errorf("fallback request body = %s; want the rejected field dropped, not re-sent", sent[1])
	}
}

// The re-send exists for the thinking-OFF ask and nothing else, in whatever dialect that ask was
// written in. A namer that asks for a LEVEL of reasoning asked for reply content rather than for the
// token cap's backstop, so stripping it would send a request nobody wrote; that rejection escapes on
// the first POST instead. A request that asked for no effort at all carries nothing to drop, and
// neither does one on the `off` dialect — that server was told nothing effort-related in any shape,
// so the re-send would repeat the refused request byte for byte.
func TestTitleGeneratorDropsOnlyTheThinkingOffAsk(t *testing.T) {
	t.Parallel()

	rejection := titleAttempt{status: http.StatusBadRequest, errBody: `{"error":"unknown field: chat_template_kwargs"}`}
	for _, tc := range []struct {
		name      string
		effort    provider.Effort
		dialect   provider.EffortDialect
		script    []titleAttempt
		wantPosts int
		wantErr   bool
		// askField is the wire field this dialect writes the ask in: asserted present on the first
		// attempt and gone from the re-send. Empty where the case makes no such claim.
		askField string
	}{
		{
			name:      "thinking off is dropped and re-sent",
			effort:    provider.EffortOff,
			dialect:   provider.EffortDialectNone,
			script:    []titleAttempt{rejection, {content: "a title", finishReason: "stop"}},
			wantPosts: 2,
		},
		{
			name:      "thinking off on the reasoning dialect is dropped and re-sent",
			effort:    provider.EffortOff,
			dialect:   provider.EffortDialectReasoning,
			script:    []titleAttempt{rejection, {content: "a title", finishReason: "stop"}},
			wantPosts: 2,
			askField:  `"reasoning"`,
		},
		{
			name:      "thinking off on the openai dialect is dropped and re-sent",
			effort:    provider.EffortOff,
			dialect:   provider.EffortDialectOpenAI,
			script:    []titleAttempt{rejection, {content: "a title", finishReason: "stop"}},
			wantPosts: 2,
			askField:  "reasoning_effort",
		},
		{
			name:      "thinking off on the off dialect has nothing on the wire to drop",
			effort:    provider.EffortOff,
			dialect:   provider.EffortDialectOff,
			script:    []titleAttempt{rejection},
			wantPosts: 1,
			wantErr:   true,
		},
		{
			name:      "a requested level is left as written",
			effort:    provider.EffortLow,
			dialect:   provider.EffortDialectNone,
			script:    []titleAttempt{rejection},
			wantPosts: 1,
			wantErr:   true,
		},
		{
			name:      "a request that asked for nothing has nothing to drop",
			effort:    "",
			dialect:   provider.EffortDialectNone,
			script:    []titleAttempt{rejection},
			wantPosts: 1,
			wantErr:   true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv, bodies := scriptedTitleServer(t, tc.script...)
			client := provider.NewClient(srv.URL, "model-a", provider.WithMaxRetries(0))
			req := provider.Request{
				Messages:       []provider.Message{{Role: "user", Content: "name this session"}},
				ThinkingEffort: tc.effort,
				EffortDialect:  tc.dialect,
			}

			resp, err := respondDroppingThinkingOff(context.Background(), client, req)

			if tc.wantErr && err == nil {
				t.Fatalf("respondDroppingThinkingOff = (%q, nil); want the rejection surfaced, not a stripped re-send", resp.Content)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("respondDroppingThinkingOff: %v; want the fallback attempt's reply", err)
			}
			sent := bodies()
			if len(sent) != tc.wantPosts {
				t.Fatalf("server saw %d naming POSTs; want %d", len(sent), tc.wantPosts)
			}
			if tc.askField == "" {
				return
			}
			if !strings.Contains(sent[0], tc.askField) {
				t.Errorf("first request body = %s; want the %s ask on the attempt that is allowed to fail", sent[0], tc.askField)
			}
			if strings.Contains(sent[1], tc.askField) {
				t.Errorf("fallback request body = %s; want %s dropped, not re-sent", sent[1], tc.askField)
			}
		})
	}
}

// The fallback is ONE re-send, and only for the class it can help. A second rejection escapes as the
// error, and an overflow is never re-sent at all: the request is too big for the window, which
// dropping a field cannot fix, and a pointless second POST would take a queue slot ahead of the
// user's next Exchange.
func TestTitleGeneratorFallsBackAtMostOnce(t *testing.T) {
	t.Parallel()

	t.Run("a rejected fallback escapes", func(t *testing.T) {
		t.Parallel()
		srv, bodies := scriptedTitleServer(t,
			titleAttempt{status: http.StatusBadRequest, errBody: "bad request"},
			titleAttempt{status: http.StatusBadRequest, errBody: "bad request"},
		)
		binding := upstreamBinding{Dial: apogee.Dial{Endpoint: srv.URL}, Model: "model-a"}
		wiring := newTitleWiring(func() upstreamBinding { return binding }, noDialect, "/home/dev/apogee")

		got, err := wiring.generate(context.Background(), []string{"name this session"})
		if err == nil {
			t.Fatalf("generate = (%q, nil); want the second rejection surfaced as an error", got)
		}
		if n := len(bodies()); n != 2 {
			t.Errorf("server saw %d naming POSTs; want exactly 2 — the fallback must not repeat", n)
		}
	})

	t.Run("an overflow is not re-sent", func(t *testing.T) {
		t.Parallel()
		srv, bodies := scriptedTitleServer(t,
			titleAttempt{status: http.StatusBadRequest, errBody: `{"error":"maximum context length exceeded"}`},
		)
		binding := upstreamBinding{Dial: apogee.Dial{Endpoint: srv.URL}, Model: "model-a"}
		wiring := newTitleWiring(func() upstreamBinding { return binding }, noDialect, "/home/dev/apogee")

		got, err := wiring.generate(context.Background(), []string{"name this session"})
		if !errors.Is(err, provider.ErrContextOverflow) {
			t.Fatalf("generate = (%q, %v); want the overflow sentinel", got, err)
		}
		if n := len(bodies()); n != 1 {
			t.Errorf("server saw %d naming POSTs; want exactly 1 — an oversized prompt cannot be helped by a re-send", n)
		}
	})
}

// The composition root always hands the TUI a naming seam: `auto-title:` gates only the AUTOMATIC
// firing, so a bare `/rename` can still regenerate on demand with the toggle off (Ratified design 7,
// 2026-07-31 grill). The gate itself travels as its own flag.
func TestRunRootWiresTheTitleSeam(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		autoTitle bool
	}{
		{name: "auto-title on", autoTitle: true},
		{name: "auto-title off", autoTitle: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := &recordingLauncher{}
			opts := config.Options{
				Endpoint:     "http://127.0.0.1:1111",
				Model:        "fake",
				StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
				Mode:         "ask-before",
				Workspace:    t.TempDir(),
				AutoTitle:    tc.autoTitle,
			}

			if err := runRoot(context.Background(), opts, rec.launch); err != nil {
				t.Fatalf("runRoot: %v", err)
			}
			if rec.opts.GenerateTitle == nil {
				t.Error("opts.GenerateTitle is nil; want the seam wired regardless of the auto-title gate")
			}
			if rec.opts.AutoTitle != tc.autoTitle {
				t.Errorf("opts.AutoTitle = %v; want %v — the config gate did not reach the renderer",
					rec.opts.AutoTitle, tc.autoTitle)
			}
		})
	}
}

// The dialect the naming call states is only ever right if the closure the composition root wires
// IS the live latch the rebind path writes on every beat — a constant captured at assembly time
// would name a `/server` switch's successor in its predecessor's dialect forever. runRoot hands the
// TUI the seam but not the wiring behind it, so the property is pinned here, on the assembled
// rootWiring: observe a dialect on the latch and the naming call's own reader answers with it.
func TestRunRootTitleSeamReadsTheObservedDialect(t *testing.T) {
	t.Parallel()

	opts := config.Options{
		Endpoint:     "http://127.0.0.1:1111",
		Model:        "model-a",
		StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "model-a"},
		Mode:         "ask-before",
		Workspace:    t.TempDir(),
		ConfigDir:    t.TempDir(),
	}
	roots, err := resolveRoots(opts.ConfigDir, opts.Workspace)
	if err != nil {
		t.Fatalf("resolveRoots: %v", err)
	}
	w := newRootWiring(opts, apogee.ModeAskBefore, roots)
	t.Cleanup(w.close)
	if err := w.resolveConfig(); err != nil {
		t.Fatalf("resolveConfig: %v", err)
	}
	if err := w.wireSession(context.Background()); err != nil {
		t.Fatalf("wireSession: %v", err)
	}

	if w.titles.dialect == nil {
		t.Fatal("the title wiring has no dialect reader; the naming call would not compile a dialect at all")
	}
	if got := w.titles.dialect(); got != provider.EffortDialectNone {
		t.Errorf("dialect before any beat = %q; want the zero, which keeps the historical shape", got)
	}

	w.live.observe(0, provider.EffortDialectReasoning)

	if got, want := w.titles.dialect(), w.live.observedDialect(); got != want {
		t.Errorf("dialect after the beat = %q; want the latch's %q — the root wired a constant, not the latch",
			got, want)
	}
	if got := w.titles.dialect(); got != provider.EffortDialectReasoning {
		t.Errorf("dialect after the beat = %q; want %q", got, provider.EffortDialectReasoning)
	}
}

// The live half: a scripted server proves the plumbing, never that a real model answers a naming
// prompt with something the sanitizer accepts. Opt-in on APOGEE_LIVE_ENDPOINT exactly like
// TestE2ELiveModel, so the default suite stays offline and deterministic:
//
//	APOGEE_LIVE_ENDPOINT=http://127.0.0.1:1111 go test -count=1 -run TestLiveGenerateTitle -v ./cmd/apogee/
//
// APOGEE_LIVE_MODEL pins the model; left empty, the call is addressed to whatever the server is
// serving — the same "no model bound yet" case a cold start has.
func TestLiveGenerateTitle(t *testing.T) {
	endpoint := os.Getenv("APOGEE_LIVE_ENDPOINT")
	if endpoint == "" {
		t.Skip("set APOGEE_LIVE_ENDPOINT (and optionally APOGEE_LIVE_MODEL) to run the live title generation")
	}

	binding := upstreamBinding{Dial: apogee.Dial{Endpoint: endpoint}, Model: os.Getenv("APOGEE_LIVE_MODEL")}
	wiring := newTitleWiring(func() upstreamBinding { return binding }, noDialect, "/home/dev/apogee")

	ctx, cancel := context.WithTimeout(context.Background(), testtime.Budget(titleRequestTimeout))
	defer cancel()

	raw, err := wiring.generate(ctx, []string{
		"The session browser truncates long titles mid-word. Fix the width calculation in the row " +
			"renderer and add a test for a CJK title.",
	})
	if err != nil {
		t.Fatalf("live naming call against %s: %v", endpoint, err)
	}
	t.Logf("raw reply: %q", raw)

	got, ok := title.Sanitize(raw)
	if !ok {
		t.Fatalf("title.Sanitize rejected the live reply %q — nothing usable survived the pipeline", raw)
	}
	t.Logf("title: %q", got)
}
