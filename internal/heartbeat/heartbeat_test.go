package heartbeat

import (
	"context"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/notice"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// Every upstream here is a discovery-only stubllm Script: the two paths one beat reads — GET
// /v1/models and llama.cpp's GET /props — are what its Discovery block advertises, and a nil
// Props makes /props 404, which is the bare-OpenAI-shaped server that reports no runtime window.

func TestBeatCarriesDiscovery(t *testing.T) {
	t.Parallel()

	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{
			{ID: "model-a", Name: "Model A", ContextLength: 32768},
			{ID: "model-b", Name: "Model B", ContextLength: 8192},
		},
		Props: &stubllm.Props{NCtx: 16384},
	}})

	beat := NewMonitor(srv.URL, "", "").Beat(context.Background())

	if beat.State != Up || beat.Failure != "" {
		t.Fatalf("State = %v Failure = %q, want up / \"\"", beat.State, beat.Failure)
	}
	if beat.ActiveModel != "model-a" {
		t.Errorf("ActiveModel = %q, want model-a", beat.ActiveModel)
	}
	// /props wins over the advertised 32768 — the runtime window the server was launched with.
	if beat.ContextWindow != 16384 {
		t.Errorf("ContextWindow = %d, want 16384 (the /props runtime window)", beat.ContextWindow)
	}
	if len(beat.AvailableModels) != 2 {
		t.Fatalf("AvailableModels = %d, want 2", len(beat.AvailableModels))
	}
	if got := beat.AvailableModels[0]; got.ID != "model-a" || got.DisplayName != "Model A" || got.ContextWindow != 16384 {
		t.Errorf("AvailableModels[0] = %+v, want {model-a Model A 16384}", got)
	}
	if got := beat.AvailableModels[1]; got.ID != "model-b" || got.DisplayName != "Model B" || got.ContextWindow != 8192 {
		t.Errorf("AvailableModels[1] = %+v, want {model-b Model B 8192}", got)
	}
}

// The slot count rides the beat that already lands every Interval (ADR 0039 decision 2): the width a
// server was launched with can move under a session when its operator restarts it, so the caller
// re-resolves the Parallel agents cap from the observation rather than from anything captured at
// launch. A server that reports no slots reports 0, which is "this beat could not say" and not "one".
func TestBeatCarriesTotalSlots(t *testing.T) {
	t.Parallel()

	t.Run("reported", func(t *testing.T) {
		t.Parallel()
		srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
			Models: []stubllm.DiscoveredModel{{ID: "m", ContextLength: 32768}},
			Props:  &stubllm.Props{NCtx: 16384, TotalSlots: 4},
		}})

		beat := NewMonitor(srv.URL, "", "").Beat(context.Background())

		if beat.TotalSlots != 4 {
			t.Errorf("TotalSlots = %d, want 4 (the /props --parallel width)", beat.TotalSlots)
		}
		if beat.ContextWindow != 16384 {
			t.Errorf("ContextWindow = %d, want 16384 — the slot count rides BESIDE the window", beat.ContextWindow)
		}
	})

	t.Run("not reported", func(t *testing.T) {
		t.Parallel()
		srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
			Models: []stubllm.DiscoveredModel{{ID: "m", ContextLength: 32768}},
		}})

		beat := NewMonitor(srv.URL, "", "").Beat(context.Background())

		if beat.TotalSlots != 0 {
			t.Errorf("TotalSlots = %d, want 0 — a server with no /props names no width", beat.TotalSlots)
		}
	})
}

// The dial the bound model exposes is a property of the BINDING, so it rides the same beat as the
// window and the slot count rather than being probed for separately. The monitor copies what
// discovery reported and judges none of it: the detection matrix itself is proved in
// internal/provider/discovery_test.go, and what is asserted here is only that the observation
// reaches the caller intact — including the "no tell" zero value, which changes no behaviour.
func TestBeatCarriesEffortSupport(t *testing.T) {
	t.Parallel()

	plainModels := []stubllm.DiscoveredModel{{ID: "m", ContextLength: 32768}}

	tests := []struct {
		name      string
		discovery stubllm.Discovery
		want      domain.EffortSupport
	}{
		{
			name: "a chat template naming the dial rides the beat as the kwargs dialect",
			discovery: stubllm.Discovery{
				Models: plainModels,
				Props:  &stubllm.Props{NCtx: 16384, ChatTemplate: "{% if reasoning_effort %}...{% endif %}"},
			},
			want: domain.EffortSupport{Supported: true, Dialect: domain.EffortDialectKwargs},
		},
		{
			name: "an advertised reasoning object rides the beat with its set and default",
			discovery: stubllm.Discovery{
				Models: []stubllm.DiscoveredModel{{
					ID: "m", ContextLength: 32768,
					Reasoning: &stubllm.ModelReasoning{SupportedEfforts: []string{"low", "high"}, DefaultEffort: "high"},
				}},
			},
			want: domain.EffortSupport{
				Supported: true,
				Dialect:   domain.EffortDialectReasoning,
				Efforts:   []string{"low", "high"},
				Default:   "high",
			},
		},
		{
			name: "a server with neither tell beats an unsupported dial",
			discovery: stubllm.Discovery{
				Models: plainModels,
				Props:  &stubllm.Props{NCtx: 16384},
			},
			want: domain.EffortSupport{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := stubllm.New(t, stubllm.Script{Discovery: tt.discovery})

			beat := NewMonitor(srv.URL, "", "").Beat(context.Background())

			got := beat.EffortSupport
			if got.Supported != tt.want.Supported || got.Dialect != tt.want.Dialect ||
				got.Default != tt.want.Default || !slices.Equal(got.Efforts, tt.want.Efforts) {
				t.Errorf("EffortSupport = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// The beat speaks the domain's spelling of the dial so its readers never import the provider
// package, and the one conversion that makes that true must carry every field across: a field it
// dropped would read as "the server said nothing" downstream. Each dialect is pinned to its domain
// twin, an unknown spelling lands on the zero dialect (the conversion is total), and the reported
// vocabulary is copied rather than shared with the discovery result.
func TestEffortSupportOfConvertsEveryField(t *testing.T) {
	t.Parallel()

	efforts := []string{"low", "high"}
	got := effortSupportOf(provider.EffortSupport{
		Supported: true,
		Dialect:   provider.EffortDialectReasoning,
		Efforts:   efforts,
		Default:   "high",
		Mandatory: true,
	})
	want := domain.EffortSupport{
		Supported: true,
		Dialect:   domain.EffortDialectReasoning,
		Efforts:   []string{"low", "high"},
		Default:   "high",
		Mandatory: true,
	}
	if got.Supported != want.Supported || got.Dialect != want.Dialect || got.Default != want.Default ||
		got.Mandatory != want.Mandatory || !slices.Equal(got.Efforts, want.Efforts) {
		t.Errorf("effortSupportOf = %+v, want %+v", got, want)
	}
	efforts[0] = "mutated"
	if got.Efforts[0] != "low" {
		t.Errorf("Efforts shares the discovery result's backing array: got %q after mutating the source", got.Efforts[0])
	}

	if zero := effortSupportOf(provider.EffortSupport{}); zero.Supported || zero.Dialect != domain.EffortDialectNone ||
		zero.Efforts != nil || zero.Default != "" || zero.Mandatory {
		t.Errorf("effortSupportOf(zero) = %+v, want the zero value", zero)
	}

	dialects := []struct {
		from provider.EffortDialect
		want domain.EffortDialect
	}{
		{provider.EffortDialectNone, domain.EffortDialectNone},
		{provider.EffortDialectKwargs, domain.EffortDialectKwargs},
		{provider.EffortDialectReasoning, domain.EffortDialectReasoning},
		{provider.EffortDialectOpenAI, domain.EffortDialectOpenAI},
		{provider.EffortDialectOff, domain.EffortDialectOff},
		{provider.EffortDialect("unheard-of"), domain.EffortDialectNone},
	}
	for _, d := range dialects {
		if got := effortDialectOf(d.from); got != d.want {
			t.Errorf("effortDialectOf(%q) = %q, want %q", d.from, got, d.want)
		}
	}
}

func TestBeatHintPinsActiveWindow(t *testing.T) {
	t.Parallel()

	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "small", ContextLength: 4096}, {ID: "large", ContextLength: 128000}},
	}})

	beat := NewMonitor(srv.URL, "large", "").Beat(context.Background())

	// The config hint reaches discovery, so the ACTIVE model is the pinned one and the window
	// is its own — not the first advertised model's.
	if beat.ActiveModel != "large" || beat.ContextWindow != 128000 {
		t.Errorf("active = %q ctx = %d, want large / 128000", beat.ActiveModel, beat.ContextWindow)
	}
}

func TestBeatUnadvertisedHintStaysActive(t *testing.T) {
	t.Parallel()

	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "served", ContextLength: 4096}, {ID: "other", ContextLength: 8192}},
	}})

	beat := NewMonitor(srv.URL, "unloaded", "").Beat(context.Background())

	// The pin is what goes on the wire, so the beat keeps reporting it even when the server
	// advertises something else — substituting the first advertised model would report a model
	// nobody asked for and flap the binding every beat. Its window is simply unknown.
	if beat.ActiveModel != "unloaded" || beat.ContextWindow != 0 {
		t.Errorf("active = %q ctx = %d, want unloaded / 0", beat.ActiveModel, beat.ContextWindow)
	}
	// And the beat says HOW it got there, because the host's "not advertised" notice is emitted
	// from the grade rather than re-derived from the list.
	if beat.Resolution != provider.HintTrusted {
		t.Errorf("resolution = %q, want %q", beat.Resolution, provider.HintTrusted)
	}
}

// The hint follows the BINDING: once a rebind commits, the host re-states it, and the very next
// beat must resolve the newly bound model — otherwise a server that still serves the old id would
// keep reporting it as active and the orchestration would bind straight back, flapping the session
// off whatever the user just picked.
func TestSetModelMovesTheDiscoveryHint(t *testing.T) {
	t.Parallel()

	// No /props, so nothing overrides the advertised windows: the window the beat reports is the
	// hinted model's own, which is exactly what has to move with the hint.
	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "model-a", ContextLength: 32768}, {ID: "model-b", ContextLength: 8192}},
	}})

	monitor := NewMonitor(srv.URL, "model-a", "")

	if beat := monitor.Beat(context.Background()); beat.ActiveModel != "model-a" || beat.ContextWindow != 32768 {
		t.Fatalf("first beat: active = %q ctx = %d, want model-a / 32768", beat.ActiveModel, beat.ContextWindow)
	}

	monitor.SetModel("model-b")

	// model-a is still served and still listed first, so only the moved hint can explain this
	// answer — the hint wins over the advertisement order.
	if beat := monitor.Beat(context.Background()); beat.ActiveModel != "model-b" || beat.ContextWindow != 8192 {
		t.Errorf("beat after SetModel: active = %q ctx = %d, want model-b / 8192", beat.ActiveModel, beat.ContextWindow)
	}
}

// A keyed server answers /v1/models with 401 just as readily as it answers a chat call, so the
// monitor's own client must carry the bearer token: without it the footer would report the
// Upstream permanently unreachable under a session that is talking to it perfectly well.
func TestMonitorSendsAPIKey(t *testing.T) {
	t.Parallel()

	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "model-a", ContextLength: 4096}},
	}}, stubllm.WithAPIKey("tok"))

	beat := NewMonitor(srv.URL, "", "tok").Beat(context.Background())

	if beat.State != Up {
		t.Fatalf("State = %v against a keyed server (Failure = %q), want up", beat.State, beat.Failure)
	}
	probes := srv.Probes()
	if len(probes) == 0 {
		t.Fatal("the beat sent no request at all")
	}
	for i, probe := range probes {
		if got := probe.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("request %d carried Authorization %q, want %q", i, got, "Bearer tok")
		}
	}
}

// The keyless local server — the overwhelmingly common case — must stay byte-identical to what
// it was before the key existed: an empty key sends no Authorization header at all, rather than
// an empty or "Bearer " one a strict server could reject.
func TestMonitorWithoutAPIKeySendsNoAuthHeader(t *testing.T) {
	t.Parallel()

	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "model-a", ContextLength: 4096}},
	}})

	if beat := NewMonitor(srv.URL, "", "").Beat(context.Background()); beat.State != Up {
		t.Fatalf("State = %v (Failure = %q), want up", beat.State, beat.Failure)
	}
	probes := srv.Probes()
	if len(probes) == 0 {
		t.Fatal("the beat sent no request at all")
	}
	for i, probe := range probes {
		if _, ok := probe.Header["Authorization"]; ok {
			t.Errorf("request %d (%s) still carried an Authorization header on an empty api key", i, probe.Path)
		}
	}
}

func TestBeatUnreachableIsObservation(t *testing.T) {
	t.Parallel()

	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: []stubllm.DiscoveredModel{{ID: "model-a"}}}})
	endpoint := srv.URL
	srv.Close() // nothing listens on that port any more

	beat := NewMonitor(endpoint, "", "").Beat(context.Background())

	if beat.State == Up {
		t.Fatalf("State = up against a closed listener, want not up")
	}
	if beat.Failure == "" {
		t.Error("Failure is empty, want the reason the server could not be read")
	}
	if beat.ActiveModel != "" || beat.ContextWindow != 0 || len(beat.AvailableModels) != 0 {
		t.Errorf("unreachable beat carries findings: %+v", beat)
	}
}

// A per-server option reaches the client the beat is taken with: the entry's forced effort dialect
// is what the composition root passes, and a server that advertises no tell at all must still beat
// the dial the file declared (ADR 0060 decision 3). The forcing matrix itself is proved in
// internal/provider/discovery_test.go; what is asserted here is only that the option is not dropped
// on its way into the Monitor's own client.
func TestNewMonitorPassesProviderOptionsToDiscovery(t *testing.T) {
	t.Parallel()

	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "m", ContextLength: 32768}},
	}})

	beat := NewMonitor(srv.URL, "", "", provider.WithEffortDialect(provider.EffortDialectOpenAI)).
		Beat(context.Background())

	got := beat.EffortSupport
	if !got.Supported || got.Dialect != domain.EffortDialectOpenAI {
		t.Errorf("EffortSupport = %+v, want the forced openai dialect, supported", got)
	}
}

// A 429 on the model list is marked on the observation so an observer can treat it as silence
// rather than as a verdict; every other non-200 stays a plain unusable beat. Either way the beat
// is not up and keeps its sentence — the Throttled state says why, it does not excuse the failure.
func TestBeatMarksA429Throttled(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name          string
		status        int
		wantThrottled bool
	}{
		{name: "rate limited", status: http.StatusTooManyRequests, wantThrottled: true},
		{name: "unavailable", status: http.StatusServiceUnavailable, wantThrottled: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Status: tc.status}})

			beat := NewMonitor(srv.URL, "", "").Beat(context.Background())

			if beat.State == Up {
				t.Errorf("State = up on HTTP %d, want not up", tc.status)
			}
			if beat.Failure == "" {
				t.Errorf("Failure is empty on HTTP %d, want the reason", tc.status)
			}
			if isThrottled := beat.State == Throttled; isThrottled != tc.wantThrottled {
				t.Errorf("State = %v on HTTP %d, want throttled %v", beat.State, tc.status, tc.wantThrottled)
			}
		})
	}
}

// State.Answered is the liveness half of an observation, and it is deliberately NOT Up: a box that
// answers 404 on its model list, or 429, is present and declining, while a refused dial is nothing
// at all. The unattended Drivers refuse a Firing on this verdict rather than on a status code, which
// is why a rate-limited or unauthenticated server must still read as answered — refusing a scheduled
// run over a 429 would turn a busy minute into a silent gap in the record.
func TestBeatAnsweredSeparatesADeadBoxFromAnUnusableReply(t *testing.T) {
	t.Parallel()

	t.Run("a refused dial answered nothing", func(t *testing.T) {
		t.Parallel()

		srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: []stubllm.DiscoveredModel{{ID: "model-a"}}}})
		endpoint := srv.URL
		srv.Close() // nothing listens on that port any more

		beat := NewMonitor(endpoint, "", "").Beat(context.Background())

		if beat.State.Answered() {
			t.Error("State.Answered() = true against a closed listener; nothing replied, so the Driver that " +
				"gates on this would send a prompt into a dead endpoint")
		}
		if beat.State == Up {
			t.Error("State = up against a closed listener")
		}
	})

	for _, tc := range []struct {
		name   string
		status int
	}{
		{name: "rate limited", status: http.StatusTooManyRequests},
		{name: "not found", status: http.StatusNotFound},
		{name: "unauthorized", status: http.StatusUnauthorized},
		{name: "server error", status: http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Status: tc.status}})

			beat := NewMonitor(srv.URL, "", "").Beat(context.Background())

			if !beat.State.Answered() {
				t.Errorf("State.Answered() = false on HTTP %d (failure: %q); the server replied, which is "+
					"the whole distinction this verdict carries", tc.status, beat.Failure)
			}
			if beat.State == Up {
				t.Errorf("State = up on HTTP %d; no usable model list came back", tc.status)
			}
			if beat.Failure == "" {
				t.Errorf("Failure is empty on HTTP %d; an answered-but-unusable beat still explains itself", tc.status)
			}
		})
	}

	t.Run("a usable model list answered", func(t *testing.T) {
		t.Parallel()

		srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: []stubllm.DiscoveredModel{{ID: "model-a"}}}})

		beat := NewMonitor(srv.URL, "", "").Beat(context.Background())

		if !beat.State.Answered() || beat.State != Up {
			t.Errorf("beat = %+v; a server that served its model list is both answered and up", beat)
		}
	})
}

// Each beat is classified once into the State a consumer reads, and the classification follows
// what the server actually did: a usable list is Up, llama-server's loading 503 is Loading while a
// plain 503 is only a Rejected reply, a 429 is Throttled, every other reply — a 401, a 200 whose
// body would not decode — is Rejected, and only a dial nothing answered is Absent.
func TestBeatClassifiesItsState(t *testing.T) {
	t.Parallel()

	const loadingBody = `{"error":{"code":503,"message":"Loading model","type":"unavailable_error"}}`
	for _, tc := range []struct {
		name       string
		discovery  stubllm.Discovery
		closeFirst bool
		wantState  State
	}{
		{name: "usable model list", discovery: stubllm.Discovery{Models: []stubllm.DiscoveredModel{{ID: "model-a"}}}, wantState: Up},
		{name: "loading 503", discovery: stubllm.Discovery{Status: http.StatusServiceUnavailable, Body: loadingBody}, wantState: Loading},
		{name: "plain 503", discovery: stubllm.Discovery{Status: http.StatusServiceUnavailable, Body: `{"error":{"code":503,"message":"overloaded"}}`}, wantState: Rejected},
		{name: "rate limited", discovery: stubllm.Discovery{Status: http.StatusTooManyRequests}, wantState: Throttled},
		{name: "unauthorized", discovery: stubllm.Discovery{Status: http.StatusUnauthorized}, wantState: Rejected},
		{name: "undecodable 200", discovery: stubllm.Discovery{Status: http.StatusOK, Body: "not a model list"}, wantState: Rejected},
		{name: "connection refused", discovery: stubllm.Discovery{Models: []stubllm.DiscoveredModel{{ID: "model-a"}}}, closeFirst: true, wantState: Absent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := stubllm.New(t, stubllm.Script{Discovery: tc.discovery})
			endpoint := srv.URL
			if tc.closeFirst {
				srv.Close() // nothing listens on that port any more
			}

			beat := NewMonitor(endpoint, "", "").Beat(context.Background())

			if beat.State != tc.wantState {
				t.Errorf("State = %v, want %v (failure: %q)", beat.State, tc.wantState, beat.Failure)
			}
		})
	}
}

// Answered is the liveness half of the verdict: every State is a server that replied except
// Absent, which is also the zero value, so a Beat nobody observed never claims a server.
func TestStateAnsweredIsFalseOnlyWhenAbsent(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		state        State
		wantName     string
		wantAnswered bool
	}{
		{state: Absent, wantName: "absent", wantAnswered: false},
		{state: Rejected, wantName: "rejected", wantAnswered: true},
		{state: Throttled, wantName: "throttled", wantAnswered: true},
		{state: Loading, wantName: "loading", wantAnswered: true},
		{state: Up, wantName: "up", wantAnswered: true},
	} {
		if got := tc.state.String(); got != tc.wantName {
			t.Errorf("String() = %q, want %q", got, tc.wantName)
		}
		if got := tc.state.Answered(); got != tc.wantAnswered {
			t.Errorf("%v.Answered() = %v, want %v", tc.state, got, tc.wantAnswered)
		}
	}

	var unobserved Beat
	if unobserved.State != Absent {
		t.Errorf("zero Beat State = %v, want %v; a beat nobody observed must claim no server",
			unobserved.State, Absent)
	}
}

// TestIntervalOutlastsOneDiscoveryProbe pins the invariant the cadence is DERIVED to hold rather
// than the numbers it happens to derive to today: one beat's probe must be strictly shorter than
// the gap between beats, so a server slow enough to spend its whole discovery budget can never have
// two beats in flight at once. Either constant may move; the relation may not.
func TestIntervalOutlastsOneDiscoveryProbe(t *testing.T) {
	t.Parallel()

	if Interval <= provider.DiscoveryTimeout {
		t.Fatalf(
			"Interval = %v, provider.DiscoveryTimeout = %v; the cadence must outlast one probe or beats overlap",
			Interval, provider.DiscoveryTimeout,
		)
	}
}

// TestOfflineIntervalShorterThanInterval pins what the offline cadence is for: while the server is
// held offline it is re-checked more often than the online cadence would, so a returning server is
// noticed sooner. Either constant may move; the relation may not.
func TestOfflineIntervalShorterThanInterval(t *testing.T) {
	t.Parallel()

	if OfflineInterval <= 0 || OfflineInterval >= Interval {
		t.Fatalf(
			"OfflineInterval = %v, Interval = %v; the offline cadence must be positive and shorter than the online one",
			OfflineInterval, Interval,
		)
	}
}

// dialFailingMonitor builds a Monitor whose every dial fails with dialErr, so a beat observes that
// exact transport failure without any network or resolver involved.
func dialFailingMonitor(endpoint string, dialErr error) *Monitor {
	transport := &http.Transport{
		DialContext: func(context.Context, string, string) (net.Conn, error) { return nil, dialErr },
	}
	return NewMonitor(endpoint, "", "", provider.WithHTTPClient(&http.Client{Transport: transport}))
}

// A host name that did not resolve is named as such rather than left as a bare `lookup … no such
// host`: the beat still answered nothing, and the refusal a Driver builds from it reads the ratified
// sentence verbatim. A refused dial and a cancelled lookup keep their raw text — only the name
// failing is re-worded, and a cancelled lookup's context reason is what callers pin.
func TestBeatNamesAnUnresolvedHost(t *testing.T) {
	t.Parallel()

	const endpoint = "http://Apollo-II.local:1111"

	t.Run("unresolved host", func(t *testing.T) {
		t.Parallel()

		beat := dialFailingMonitor(endpoint, &net.DNSError{
			Err: "no such host", Name: "Apollo-II.local", IsNotFound: true,
		}).Beat(context.Background())

		if beat.State.Answered() {
			t.Error("State.Answered() = true on an unresolved host; nothing replied")
		}
		wantFailure := "host name Apollo-II.local did not resolve — use the server's IP address or add it to /etc/hosts"
		if beat.Failure != wantFailure {
			t.Errorf("Failure = %q, want %q", beat.Failure, wantFailure)
		}
		wantRefusal := "cannot send — server offline (http://Apollo-II.local:1111): host name Apollo-II.local " +
			"did not resolve — use the server's IP address or add it to /etc/hosts"
		if got := notice.ServerOffline(endpoint, beat.Failure); got != wantRefusal {
			t.Errorf("refusal = %q, want %q", got, wantRefusal)
		}
	})

	t.Run("refused dial keeps its raw text", func(t *testing.T) {
		t.Parallel()

		dialErr := &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
		beat := dialFailingMonitor(endpoint, dialErr).Beat(context.Background())

		if beat.State.Answered() {
			t.Error("State.Answered() = true on a refused dial; nothing replied")
		}
		if !strings.HasSuffix(beat.Failure, dialErr.Error()) {
			t.Errorf("Failure = %q, want the raw dial error %q carried through", beat.Failure, dialErr.Error())
		}
	})

	t.Run("cancelled lookup keeps its raw text", func(t *testing.T) {
		t.Parallel()

		dialErr := &net.DNSError{
			Err: context.Canceled.Error(), Name: "Apollo-II.local", UnwrapErr: context.Canceled,
		}
		beat := dialFailingMonitor(endpoint, dialErr).Beat(context.Background())

		if beat.State.Answered() {
			t.Error("State.Answered() = true on a cancelled lookup; nothing replied")
		}
		if !strings.HasSuffix(beat.Failure, dialErr.Error()) {
			t.Errorf("Failure = %q, want the raw lookup error %q carried through", beat.Failure, dialErr.Error())
		}
	})
}

// A server whose API has no /v1 (GitHub Copilot's) is observed where it serves its models: a
// Monitor handed the entry's API prefix as one of its options asks the unprefixed /models, reports
// the server online with the model it serves, and dials no /v1 path the server would 404.
func TestMonitorWithAPIPrefixObservesAnUnprefixedServer(t *testing.T) {
	t.Parallel()

	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "copilot-model", ContextLength: 64000}},
	}}, stubllm.WithAPIPrefix("/"))

	beat := NewMonitor(srv.URL, "", "", provider.WithAPIPrefix("/")).Beat(context.Background())

	if beat.State != Up || beat.Failure != "" {
		t.Fatalf("State = %v Failure = %q, want up / \"\"", beat.State, beat.Failure)
	}
	if beat.ActiveModel != "copilot-model" {
		t.Errorf("ActiveModel = %q, want copilot-model", beat.ActiveModel)
	}
	if !slices.ContainsFunc(srv.Probes(), func(p stubllm.Probe) bool { return p.Path == "/models" }) {
		t.Errorf("probes = %+v, want one of /models", srv.Probes())
	}
	if strays := srv.Strays(); len(strays) != 0 {
		t.Errorf("strays = %+v, want none: the beat dialled a path the server does not serve", strays)
	}
}
