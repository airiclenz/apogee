package stubllm

import (
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/provider"
)

// recordedDelay is the pacing the recorded upstream streams at. It is comfortably above the
// scheduler noise a -race run adds, so the measured median stays inside the tolerance below
// without the test having to sleep for a noticeable time.
const recordedDelay = 10 * time.Millisecond

// TestRecorderReplaysWhatItRecorded is the recorder's whole contract in one pass: a session
// driven through the proxy produces a fixture that, played back by a second Server, answers a
// client with the same content, the same calls, the same accounting and comparable pacing.
// Anything less and a recorded fixture would be a plausible-looking file rather than a replay.
func TestRecorderReplaysWhatItRecorded(t *testing.T) {
	t.Parallel()

	origin := New(t, Script{Model: "rec-model", Turns: []Turn{
		{
			Reasoning:  "The user wants the file list.",
			ToolCalls:  []ToolCall{{Name: "list_dir", Arguments: `{"path":"."}`}},
			TokenDelay: recordedDelay,
		},
		{
			Text:       "one two three four five six seven",
			ChunkRunes: 3,
			TokenDelay: recordedDelay,
			Usage:      &Usage{Prompt: 812, Completion: 14, Cached: 640},
		},
	}})
	path := filepath.Join(t.TempDir(), "fixture.yaml")
	proxy := recorderProxy(t, origin.URL, path)

	prompts := []string{"look around", "summarise it"}
	recorded := make([]replayed, 0, len(prompts))
	for _, prompt := range prompts {
		recorded = append(recorded, observe(t, proxy.URL, origin.Model, prompt))
	}
	if err := proxy.recorder.Close(); err != nil {
		t.Fatalf("close recorder: %v", err)
	}

	script, err := Load(path)
	if err != nil {
		t.Fatalf("the recorded fixture does not load: %v\n%s", err, read(t, path))
	}

	t.Run("the fixture names where it came from", func(t *testing.T) {
		if header := read(t, path); !strings.Contains(header, origin.URL) {
			t.Errorf("fixture = %q, want a header naming the upstream %s", header, origin.URL)
		}
	})

	t.Run("shape", func(t *testing.T) {
		if script.Model != origin.Model || len(script.Turns) != len(prompts) {
			t.Fatalf("script = %+v, want model %q and %d turns", script, origin.Model, len(prompts))
		}
		if got := script.Turns[1]; got.ChunkRunes != 3 {
			t.Errorf("chunk_runes = %d, want the 3 the upstream streamed in", got.ChunkRunes)
		}
		if got := script.Turns[1].Usage; got == nil || *got != (Usage{Prompt: 812, Completion: 14, Cached: 640}) {
			t.Errorf("usage = %+v, want the upstream's accounting including the cached share", got)
		}
	})

	t.Run("pacing within half the original", func(t *testing.T) {
		for i, turn := range script.Turns {
			low, high := recordedDelay/2, recordedDelay*3/2
			if turn.TokenDelay < low || turn.TokenDelay > high {
				t.Errorf("turn %d token_delay = %s, want %s..%s", i, turn.TokenDelay, low, high)
			}
		}
	})

	t.Run("matchers select the requests they were recorded from", func(t *testing.T) {
		for i, turn := range script.Turns {
			if turn.When == nil {
				t.Fatalf("turn %d has no when block", i)
			}
			matcher := regexp.MustCompile(turn.When.LastMessage)
			if !matcher.MatchString(prompts[i]) {
				t.Errorf("turn %d matcher %q does not match %q", i, turn.When.LastMessage, prompts[i])
			}
		}
	})

	t.Run("replay", func(t *testing.T) {
		replay := New(t, script)
		for i, prompt := range prompts {
			if got := observe(t, replay.URL, replay.Model, prompt); !got.same(recorded[i]) {
				t.Errorf("replay of %q = %+v, want %+v", prompt, got, recorded[i])
			}
		}
		replay.AssertConsumed(t)
	})
}

// TestRecorderRecordsAFailureAsAnHTTPTurn pins that the shapes a fixture is most wanted for —
// the ones a developer cannot make a real server produce on demand — survive recording.
func TestRecorderRecordsAFailureAsAnHTTPTurn(t *testing.T) {
	t.Parallel()

	origin := New(t, Script{Model: "rec-model", Turns: []Turn{{
		HTTP: &HTTPReply{Status: http.StatusPermanentRedirect, Location: "http://elsewhere/v1", Body: "moved"},
	}}})
	path := filepath.Join(t.TempDir(), "fixture.yaml")
	proxy := recorderProxy(t, origin.URL, path)

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	if status := postTo(t, client, proxy.URL, origin.Model, "hi", false); status != http.StatusPermanentRedirect {
		t.Fatalf("status through the proxy = %d, want 308", status)
	}
	if err := proxy.recorder.Close(); err != nil {
		t.Fatalf("close recorder: %v", err)
	}

	script, err := Load(path)
	if err != nil {
		t.Fatalf("the recorded fixture does not load: %v", err)
	}
	got := script.Turns[0].HTTP
	if got == nil || got.Status != http.StatusPermanentRedirect || got.Location != "http://elsewhere/v1" {
		t.Fatalf("http turn = %+v, want the 308 and its Location", got)
	}
	if got.Body != "moved" {
		t.Errorf("http turn body = %q, want %q", got.Body, "moved")
	}
}

// TestRecorderRecordsAMidReplyDropAsACut pins that a fixture keeps the fault it was recorded
// for: an upstream that drops a streamed reply mid-way is written as a Cut after the content
// runes that arrived — with no usage or finish_reason, which the Script refuses beside a cut —
// while a reply that ended, whether read to EOF or let go by a client that stopped at `[DONE]`,
// is written as the clean Turn it was.
func TestRecorderRecordsAMidReplyDropAsACut(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		turn  Turn
		drive func(t *testing.T, proxyURL string)
		want  *Cut
	}{
		{
			name: "an upstream that drops mid-stream",
			turn: Turn{Text: "one two three four", ChunkRunes: 3, Cut: &Cut{AfterRunes: 9}},
			drive: func(t *testing.T, proxyURL string) {
				postStreamToleratingADrop(t, proxyURL, "rec-model", "hi")
			},
			want: &Cut{AfterRunes: 9},
		},
		{
			name: "a stream read to its end",
			turn: Turn{Text: "one two three four", ChunkRunes: 3, Usage: &Usage{Prompt: 5, Completion: 4}},
			drive: func(t *testing.T, proxyURL string) {
				postStreamToleratingADrop(t, proxyURL, "rec-model", "hi")
			},
		},
		{
			name: "a client that closes the body at [DONE]",
			turn: Turn{Text: "one two three four", ChunkRunes: 3, Usage: &Usage{Prompt: 5, Completion: 4}},
			drive: func(t *testing.T, proxyURL string) {
				observe(t, proxyURL, "rec-model", "hi")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			origin := New(t, Script{Model: "rec-model", Turns: []Turn{tc.turn}})
			path := filepath.Join(t.TempDir(), "fixture.yaml")
			proxy := recorderProxy(t, origin.URL, path)

			tc.drive(t, proxy.URL)
			if err := proxy.recorder.Close(); err != nil {
				t.Fatalf("close recorder: %v\n%s", err, read(t, path))
			}
			script, err := Load(path)
			if err != nil {
				t.Fatalf("the recorded fixture does not load: %v\n%s", err, read(t, path))
			}
			if len(script.Turns) != 1 {
				t.Fatalf("turns = %d, want 1\n%s", len(script.Turns), read(t, path))
			}

			got := script.Turns[0]
			if !reflect.DeepEqual(got.Cut, tc.want) {
				t.Errorf("cut = %+v, want %+v\n%s", got.Cut, tc.want, read(t, path))
			}
			if tc.want != nil && (got.Usage != nil || got.FinishReason != "") {
				t.Errorf("cut turn usage = %+v, finish_reason = %q, want neither", got.Usage, got.FinishReason)
			}
			if tc.want == nil && got.Usage == nil {
				t.Errorf("clean turn lost its usage\n%s", read(t, path))
			}
		})
	}
}

// TestRecorderRecordsANonStreamedReplyAsText pins the other reply shape: a whole JSON
// completion becomes a text turn with no pacing, because there were no chunks to space out.
func TestRecorderRecordsANonStreamedReplyAsText(t *testing.T) {
	t.Parallel()

	origin := New(t, Script{Model: "rec-model", Turns: []Turn{{Text: "whole reply"}}})
	path := filepath.Join(t.TempDir(), "fixture.yaml")
	proxy := recorderProxy(t, origin.URL, path)

	postTo(t, http.DefaultClient, proxy.URL, origin.Model, "hi", false)
	if err := proxy.recorder.Close(); err != nil {
		t.Fatalf("close recorder: %v", err)
	}

	script, err := Load(path)
	if err != nil {
		t.Fatalf("the recorded fixture does not load: %v", err)
	}
	if got := script.Turns[0]; got.Text != "whole reply" || got.TokenDelay != 0 {
		t.Errorf("turn = %+v, want the whole text and no token_delay", got)
	}
}

// TestRecorderCapturesTheSpellingTheChannelArrivedIn pins that a recording is a transcript of
// the wire and not of one spelling of it: a session against an Ollama or OpenRouter server, whose
// thinking channel is the bare `reasoning`, has to replay as that same field. A recorder that
// only read `reasoning_content` would drop the channel from the fixture altogether, which is the
// silent loss this test exists to make loud.
//
// Both transports are driven, because the recorder reads the stream and the whole reply through
// two different decode paths and only one shared precedence helper.
func TestRecorderCapturesTheSpellingTheChannelArrivedIn(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		stream bool
	}{
		{name: "streamed", stream: true},
		{name: "whole", stream: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			origin := New(t, Script{Model: "rec-model", Turns: []Turn{{
				Text:           "the file list, then",
				Reasoning:      "The user wants the file list.",
				ReasoningField: "reasoning",
			}}})
			path := filepath.Join(t.TempDir(), "fixture.yaml")
			proxy := recorderProxy(t, origin.URL, path)

			postTo(t, http.DefaultClient, proxy.URL, origin.Model, "look around", tc.stream)
			if err := proxy.recorder.Close(); err != nil {
				t.Fatalf("close recorder: %v", err)
			}

			script, err := Load(path)
			if err != nil {
				t.Fatalf("the recorded fixture does not load: %v\n%s", err, read(t, path))
			}
			got := script.Turns[0]
			if got.Reasoning != "The user wants the file list." {
				t.Errorf("reasoning = %q, want the text the bare field carried", got.Reasoning)
			}
			if got.ReasoningField != "reasoning" {
				t.Errorf("reasoning_field = %q, want reasoning — the spelling it was captured in",
					got.ReasoningField)
			}
		})
	}
}

// TestRecorderLeavesTheDefaultSpellingUnwritten is the other half: `reasoning_content` is what an
// unset key already means, so a recording of one of those servers must not GAIN a
// `reasoning_field:` line. Every fixture recorded before the knob existed stays byte-identical.
func TestRecorderLeavesTheDefaultSpellingUnwritten(t *testing.T) {
	t.Parallel()

	origin := New(t, Script{Model: "rec-model", Turns: []Turn{{
		Text:      "the file list, then",
		Reasoning: "The user wants the file list.",
	}}})
	path := filepath.Join(t.TempDir(), "fixture.yaml")
	proxy := recorderProxy(t, origin.URL, path)

	postTo(t, http.DefaultClient, proxy.URL, origin.Model, "look around", true)
	if err := proxy.recorder.Close(); err != nil {
		t.Fatalf("close recorder: %v", err)
	}

	if fixture := read(t, path); strings.Contains(fixture, "reasoning_field") {
		t.Errorf("the fixture names reasoning_field, and the default spelling is unwritten:\n%s", fixture)
	}
	script, err := Load(path)
	if err != nil {
		t.Fatalf("the recorded fixture does not load: %v", err)
	}
	if got := script.Turns[0]; got.ReasoningField != "" {
		t.Errorf("reasoning_field = %q, want empty", got.ReasoningField)
	}
}

// TestRecorderRefusesAnUnusableConfiguration pins the two mistakes worth catching before a
// session is driven through a recorder rather than after it.
func TestRecorderRefusesAnUnusableConfiguration(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, upstream, out string }{
		{name: "no scheme", upstream: "127.0.0.1:1111", out: "fixture.yaml"},
		{name: "no output path", upstream: "http://127.0.0.1:1111", out: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, err := NewRecorder(tc.upstream, tc.out); err == nil {
				t.Fatal("NewRecorder accepted an unusable configuration")
			}
		})
	}
}

// TestRecorderReportsAnEmptyRecording pins that closing a recorder nothing was driven through
// says so, instead of writing an empty fixture that fails much later as "no turn for request 1".
func TestRecorderReportsAnEmptyRecording(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "fixture.yaml")
	recorder, err := NewRecorder("http://127.0.0.1:1", path)
	if err != nil {
		t.Fatalf("new recorder: %v", err)
	}

	if err := recorder.Close(); err == nil {
		t.Fatal("closing an empty recording succeeded, want an error naming the upstream")
	}
	if _, err := os.Stat(path); err == nil {
		t.Errorf("%s was written for an empty recording", path)
	}
}

// TestRecorderCapturesDiscovery pins that a fixture carries what the recorded server advertised:
// the probes apogee makes before its first completion are forwarded — /props included, the one
// path off /v1/ the proxy lets through — and their answers land in the Script's discovery block,
// so a replay describes itself as the recorded server did. The refusal case is recorded as the
// refusal it was, and a server without /props leaves the block's props unset.
func TestRecorderCapturesDiscovery(t *testing.T) {
	t.Parallel()

	t.Run("a list and props", func(t *testing.T) {
		t.Parallel()

		want := Discovery{
			Models: []DiscoveredModel{
				{ID: "rec-model", Name: "Recorded", ContextLength: 32768, NCtxTrain: 40960,
					Reasoning: &ModelReasoning{SupportedEfforts: []string{"low"}, DefaultEffort: "low", Mandatory: true}},
				{ID: "other"},
			},
			Props: &Props{NCtx: 8192, TotalSlots: 2, ChatTemplate: "{% if enable_thinking %}"},
		}
		origin := New(t, Script{Model: "rec-model", Discovery: want, Turns: []Turn{{Text: "ok"}}})
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		proxy := recorderProxy(t, origin.URL, path)

		for _, probe := range []string{modelsPath, propsPath} {
			if status := getStatusAt(t, proxy.URL+probe); status != http.StatusOK {
				t.Fatalf("GET %s through the proxy = %d, want 200", probe, status)
			}
		}
		postTo(t, http.DefaultClient, proxy.URL, origin.Model, "hi", false)
		if err := proxy.recorder.Close(); err != nil {
			t.Fatalf("close recorder: %v", err)
		}

		script, err := Load(path)
		if err != nil {
			t.Fatalf("the recorded fixture does not load: %v\n%s", err, read(t, path))
		}
		if !reflect.DeepEqual(script.Discovery, want) {
			t.Errorf("recorded discovery = %+v, want %+v\n%s", script.Discovery, want, read(t, path))
		}
	})

	t.Run("a refused probe and no props", func(t *testing.T) {
		t.Parallel()

		origin := New(t, Script{Model: "rec-model", Discovery: Discovery{Status: http.StatusServiceUnavailable, Body: "loading"}, Turns: []Turn{{Text: "ok"}}})
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		proxy := recorderProxy(t, origin.URL, path)

		if status := getStatusAt(t, proxy.URL+modelsPath); status != http.StatusServiceUnavailable {
			t.Fatalf("GET /v1/models through the proxy = %d, want the upstream's 503", status)
		}
		if status := getStatusAt(t, proxy.URL+propsPath); status != http.StatusNotFound {
			t.Fatalf("GET /props through the proxy = %d, want the upstream's 404", status)
		}
		postTo(t, http.DefaultClient, proxy.URL, origin.Model, "hi", false)
		if err := proxy.recorder.Close(); err != nil {
			t.Fatalf("close recorder: %v", err)
		}

		script, err := Load(path)
		if err != nil {
			t.Fatalf("the recorded fixture does not load: %v\n%s", err, read(t, path))
		}
		want := Discovery{Status: http.StatusServiceUnavailable, Body: "loading"}
		if !reflect.DeepEqual(script.Discovery, want) {
			t.Errorf("recorded discovery = %+v, want %+v", script.Discovery, want)
		}
	})
}

// TestRecorderRecordsACompressingUpstream pins that a server which gzips whenever the request
// accepts gzip records exactly as an uncompressed one does. Go's client asks for gzip on its
// own, and a recorder that forwarded that header verbatim captured the compressed bytes: the
// discovery block came out empty and every turn's text with it, while the client — which
// decoded its own copy — saw nothing wrong. The client still has to read every reply.
func TestRecorderRecordsACompressingUpstream(t *testing.T) {
	t.Parallel()

	t.Run("discovery", func(t *testing.T) {
		t.Parallel()

		want := Discovery{
			Models: []DiscoveredModel{{ID: "rec-model", ContextLength: 32768}},
			Props:  &Props{NCtx: 8192, TotalSlots: 1},
		}
		origin := gzipUpstream(t, Script{Model: "rec-model", Discovery: want, Turns: []Turn{{Text: "ok"}}})
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		proxy := recorderProxy(t, origin.URL, path)

		for _, probe := range []string{modelsPath, propsPath} {
			if status := getStatusAt(t, proxy.URL+probe); status != http.StatusOK {
				t.Fatalf("GET %s through the proxy = %d, want 200", probe, status)
			}
		}
		postTo(t, http.DefaultClient, proxy.URL, "rec-model", "hi", false)
		if err := proxy.recorder.Close(); err != nil {
			t.Fatalf("close recorder: %v", err)
		}

		script, err := Load(path)
		if err != nil {
			t.Fatalf("the recorded fixture does not load: %v\n%s", err, read(t, path))
		}
		if !reflect.DeepEqual(script.Discovery, want) {
			t.Errorf("recorded discovery = %+v, want %+v\n%s", script.Discovery, want, read(t, path))
		}
		origin.assertCompressed(t)
	})

	t.Run("a non-streamed reply", func(t *testing.T) {
		t.Parallel()

		origin := gzipUpstream(t, Script{Model: "rec-model", Turns: []Turn{{Text: "whole reply"}}})
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		proxy := recorderProxy(t, origin.URL, path)

		if body := postBodyTo(t, proxy.URL, "rec-model", "hi"); !strings.Contains(body, "whole reply") {
			t.Errorf("client read %q, want the decoded reply carrying %q", body, "whole reply")
		}
		if err := proxy.recorder.Close(); err != nil {
			t.Fatalf("close recorder: %v", err)
		}

		script, err := Load(path)
		if err != nil {
			t.Fatalf("the recorded fixture does not load: %v\n%s", err, read(t, path))
		}
		if got := script.Turns[0]; got.Text != "whole reply" {
			t.Errorf("turn = %+v, want the whole text", got)
		}
		origin.assertCompressed(t)
	})

	t.Run("a streamed reply", func(t *testing.T) {
		t.Parallel()

		origin := gzipUpstream(t, Script{Model: "rec-model", Turns: []Turn{{Text: "streamed reply", ChunkRunes: 4}}})
		path := filepath.Join(t.TempDir(), "fixture.yaml")
		proxy := recorderProxy(t, origin.URL, path)

		if got := observe(t, proxy.URL, "rec-model", "hi"); got.text != "streamed reply" {
			t.Errorf("client saw %q, want the decoded stream %q", got.text, "streamed reply")
		}
		if err := proxy.recorder.Close(); err != nil {
			t.Fatalf("close recorder: %v", err)
		}

		script, err := Load(path)
		if err != nil {
			t.Fatalf("the recorded fixture does not load: %v\n%s", err, read(t, path))
		}
		if got := script.Turns[0]; got.Text != "streamed reply" || got.ChunkRunes != 4 {
			t.Errorf("turn = %+v, want the streamed text in chunks of 4", got)
		}
		origin.assertCompressed(t)
	})
}

// compressingUpstream is a scripted upstream behind a layer that gzips every reply whose request
// accepts gzip, as a server fronted by a compressing proxy does. It counts the replies it
// compressed, so a test can tell the layer was reached and is not passing vacuously.
type compressingUpstream struct {
	URL        string
	compressed *atomic.Int64
}

// gzipUpstream starts a compressingUpstream playing s for the duration of the test.
func gzipUpstream(t *testing.T, s Script) compressingUpstream {
	t.Helper()

	origin, err := newServer(s)
	if err != nil {
		t.Fatalf("%v", err)
	}
	handler := origin.Handler()
	compressed := &atomic.Int64{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if !strings.Contains(request.Header.Get("Accept-Encoding"), "gzip") {
			handler.ServeHTTP(w, request)
			return
		}
		compressed.Add(1)
		zipped := &gzipResponse{ResponseWriter: w, zw: gzip.NewWriter(w)}
		handler.ServeHTTP(zipped, request)
		if zipped.wroteHeader {
			_ = zipped.zw.Close()
		}
	}))
	t.Cleanup(server.Close)
	return compressingUpstream{URL: server.URL, compressed: compressed}
}

// assertCompressed fails the test when no reply went out compressed.
func (u compressingUpstream) assertCompressed(t *testing.T) {
	t.Helper()

	if u.compressed.Load() == 0 {
		t.Error("the upstream compressed no reply — the recorder was never shown gzip")
	}
}

// gzipResponse compresses what a handler writes, flushing the compressor through on every Flush
// so a stream still arrives event by event.
type gzipResponse struct {
	http.ResponseWriter
	zw          *gzip.Writer
	wroteHeader bool
}

// WriteHeader marks the reply as gzipped before the status goes out.
func (g *gzipResponse) WriteHeader(status int) {
	if !g.wroteHeader {
		g.wroteHeader = true
		g.Header().Del("Content-Length")
		g.Header().Set("Content-Encoding", "gzip")
	}
	g.ResponseWriter.WriteHeader(status)
}

// Write compresses p, committing a 200 first when the handler set no status.
func (g *gzipResponse) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	return g.zw.Write(p)
}

// Flush pushes the compressed bytes so far through to the client.
func (g *gzipResponse) Flush() {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	_ = g.zw.Flush()
	if flusher, ok := g.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// TestRecorderWarnsAboutUndecodableStreamEvents pins that a recording which lost part of a reply
// says so. The recorder skips a data event it cannot decode — the fixture can only replay what
// it read — so without a warning a fixture missing deltas would look exactly like a clean one.
func TestRecorderWarnsAboutUndecodableStreamEvents(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		malformed int
		want      string
	}{
		{name: "a stream with two undecodable events", malformed: 2, want: "turn 1: 2 undecodable stream events dropped\n"},
		{name: "a clean stream", malformed: 0, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			script := Script{Model: "rec-model", Turns: []Turn{{Text: "one two three", ChunkRunes: 4}}}
			origin := malformingUpstream(t, script, tc.malformed)
			path := filepath.Join(t.TempDir(), "fixture.yaml")
			proxy := recorderProxy(t, origin, path)
			warnings := &strings.Builder{}
			proxy.recorder.WarnTo(warnings)

			postTo(t, http.DefaultClient, proxy.URL, "rec-model", "hi", true)
			if err := proxy.recorder.Close(); err != nil {
				t.Fatalf("close recorder: %v", err)
			}

			if got := warnings.String(); got != tc.want {
				t.Errorf("warnings = %q, want %q", got, tc.want)
			}
			recorded, err := Load(path)
			if err != nil {
				t.Fatalf("the recorded fixture does not load: %v\n%s", err, read(t, path))
			}
			if got := recorded.Turns[0].Text; got != "one two three" {
				t.Errorf("recorded text = %q, want every decodable delta kept", got)
			}
		})
	}
}

// malformingUpstream starts a scripted upstream that slips count undecodable data events into a
// streamed reply, one before each of its second and later writes, so they arrive among valid
// events the way a misbehaving server's would. It returns the upstream's URL.
func malformingUpstream(t *testing.T, s Script, count int) string {
	t.Helper()

	handler := InProcess(t, s).Handler()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		handler.ServeHTTP(&malformingResponse{ResponseWriter: w, remaining: count}, request)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// malformingResponse writes an undecodable SSE data event ahead of a handler's writes, after the
// first, until remaining reaches zero.
type malformingResponse struct {
	http.ResponseWriter
	writes    int
	remaining int
}

// Write slips one undecodable event in ahead of p while any remain to be sent.
func (m *malformingResponse) Write(p []byte) (int, error) {
	m.writes++
	if m.writes > 1 && m.remaining > 0 {
		m.remaining--
		if _, err := m.ResponseWriter.Write([]byte("data: {\"choices\":[\n\n")); err != nil {
			return 0, err
		}
	}
	return m.ResponseWriter.Write(p)
}

// Flush passes the handler's flush through, so the stream still arrives event by event.
func (m *malformingResponse) Flush() {
	if flusher, ok := m.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// postBodyTo sends one non-streamed completion request with Go's default client and returns
// the body as the client read it.
func postBodyTo(t *testing.T, baseURL, model, prompt string) string {
	t.Helper()

	body := fmt.Sprintf(`{"model":%q,"stream":false,"messages":[{"role":"user","content":%q}]}`,
		model, prompt)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		baseURL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	reply, err := readAll(resp)
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	return reply
}

// getStatusAt GETs a URL and returns only the status, draining the body so the proxy files it.
func getStatusAt(t *testing.T, url string) int {
	t.Helper()

	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("get %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := readAll(resp); err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return resp.StatusCode
}

// postStreamToleratingADrop sends one streaming completion request and reads the reply to its
// end or to the error a dropped connection leaves — the read observe and postTo fail on.
func postStreamToleratingADrop(t *testing.T, baseURL, model, prompt string) {
	t.Helper()

	body := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":%q}]}`,
		model, prompt)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		baseURL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	// The drop is the point: the error it leaves is the case under test, not a failure.
	_, _ = io.Copy(io.Discard, resp.Body)
}

// recording is a Recorder mounted on a loopback listener: the address a client is pointed at,
// and the recorder behind it whose Close writes the fixture.
type recording struct {
	URL      string
	recorder *Recorder
}

// recorderProxy starts a recording proxy in front of upstream, writing to out on Close.
func recorderProxy(t *testing.T, upstream, out string) recording {
	t.Helper()

	recorder, err := NewRecorder(upstream, out)
	if err != nil {
		t.Fatalf("new recorder: %v", err)
	}
	server := httptest.NewServer(recorder)
	t.Cleanup(server.Close)
	return recording{URL: server.URL, recorder: recorder}
}

// replayed is what a client saw off one streamed reply — the level a recording has to
// reproduce. Comparing two of these is what "the same reply" means to the code under test.
type replayed struct {
	text     string
	thinking string
	calls    []provider.ToolCall
	usage    provider.Usage
	finish   string
}

// same reports whether two observed replies are the same reply.
func (r replayed) same(other replayed) bool {
	if r.text != other.text || r.thinking != other.thinking {
		return false
	}
	if r.finish != other.finish || r.usage != other.usage {
		return false
	}
	if len(r.calls) != len(other.calls) {
		return false
	}
	for i := range r.calls {
		if r.calls[i] != other.calls[i] {
			return false
		}
	}
	return true
}

// observe drives one streamed prompt at a base URL with the real provider client and reduces
// the stream to what the caller saw.
func observe(t *testing.T, baseURL, model, prompt string) replayed {
	t.Helper()

	var seen replayed
	client := provider.NewClient(baseURL, model)
	for delta := range client.Stream(t.Context(), provider.Request{
		Messages: []provider.Message{{Role: "user", Content: prompt}},
	}) {
		switch delta.Kind {
		case provider.DeltaError:
			t.Fatalf("stream error: %s", delta.Err)
		case provider.DeltaContent:
			seen.text += delta.Content
		case provider.DeltaThinking:
			seen.thinking += delta.Thinking
		case provider.DeltaToolCall:
			seen.calls = append(seen.calls, *delta.ToolCall)
		case provider.DeltaDone:
			seen.finish = delta.FinishReason
			if delta.Usage != nil {
				seen.usage = *delta.Usage
			}
		}
	}
	return seen
}

// postTo sends one completion request to a base URL and returns the status, for the paths the
// provider client would follow or reject before a test could see them.
func postTo(t *testing.T, client *http.Client, baseURL, model, prompt string, stream bool) int {
	t.Helper()

	body := fmt.Sprintf(`{"model":%q,"stream":%t,"messages":[{"role":"user","content":%q}]}`,
		model, stream, prompt)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		baseURL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(request)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := readAll(resp); err != nil {
		t.Fatalf("read reply: %v", err)
	}
	return resp.StatusCode
}

// read returns a file's contents for a failure message.
func read(t *testing.T, path string) string {
	t.Helper()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

// TestOversizedRequestBodyIsRefusedWith413 pins the cap on every handler that reads a request body
// whole for its operator's traffic: one byte past maxRecordedBodyBytes is answered 413, naming the
// cap, and neither recording proxy forwards the request to its upstream. A body is refused whole
// rather than truncated, because a truncated request would reach the upstream corrupt.
func TestOversizedRequestBodyIsRefusedWith413(t *testing.T) {
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		upstreamHits.Add(1)
	}))
	t.Cleanup(upstream.Close)

	recorder, err := NewRecorder(upstream.URL, filepath.Join(t.TempDir(), "fixture.yaml"))
	if err != nil {
		t.Fatalf("new recorder: %v", err)
	}
	cassetteRecorder, err := NewCassetteRecorder(upstream.URL, "")
	if err != nil {
		t.Fatalf("new cassette recorder: %v", err)
	}

	// One body shared by every case: each is a 64 MiB allocation, and the cases run in sequence.
	oversized := strings.Repeat("a", maxRecordedBodyBytes+1)
	const wantBody = "stubllm: request body over the 64 MiB cap\n"
	for _, tc := range []struct {
		name    string
		handler http.Handler
		path    string
	}{
		{name: "recorder", handler: recorder, path: chatCompletionsPath},
		{name: "cassette recorder", handler: cassetteRecorder, path: chatCompletionsPath},
		{name: "cassette recorder, messages wire", handler: cassetteRecorder, path: messagesPath},
		{name: "replayer", handler: NewReplayer(&Cassette{}, 0), path: chatCompletionsPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(oversized))
			response := httptest.NewRecorder()

			tc.handler.ServeHTTP(response, request)

			if response.Code != http.StatusRequestEntityTooLarge {
				t.Errorf("status = %d; want %d", response.Code, http.StatusRequestEntityTooLarge)
			}
			if got := response.Body.String(); got != wantBody {
				t.Errorf("body = %q; want %q", got, wantBody)
			}
		})
	}
	if hits := upstreamHits.Load(); hits != 0 {
		t.Errorf("the upstream was reached %d times; an oversized body must not be proxied", hits)
	}
}
