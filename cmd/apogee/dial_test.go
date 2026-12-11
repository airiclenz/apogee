package main

// The dial facts build the Client and the Monitor (dial.go). Each test pins what one of the two
// carries, against a scripted upstream that answers only the key the binding names — so a build
// that dropped the key fails the call itself rather than an assertion about it.

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/airiclenz/apogee"
	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/probe"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// dialKey is the key every stub in this file requires.
const dialKey = "dial-s3cret"

// projectedPrefix is the API prefix projectedBinding holds: neither the default `/v1` nor the `/`
// that means none, so a projection that dropped it or reset it to either is visible.
const projectedPrefix = "/api/v2"

// projectedIdle is the stream-idle window projectedBinding holds: a value neither the provider's
// default nor the loader's, so a projection that dropped it or a build that took it is visible.
const projectedIdle = 30 * time.Second

// idleWindow is window stated the way a spec states one — at an address of its own, so a comparison
// that weighed the pointer rather than the value would see two equal specs as different.
func idleWindow(window time.Duration) *time.Duration { return &window }

// The Client carries the key, the wire and the request-extra passthrough: the request reaches a
// server that requires the key, arrives on the Messages wire the binding names, and its body
// carries the passthrough's witness. The forced dialect the binding also names is the Monitor's
// and changes nothing here.
func TestDial_ClientCarriesKeyWireAndRequestExtra(t *testing.T) {
	t.Parallel()

	stub := stubllm.New(t, stubllm.Script{Model: "dial-model", Turns: []stubllm.Turn{{Repeat: true, Text: "ok"}}},
		stubllm.WithAPIKey(dialKey))
	binding := upstreamBinding{
		Dial: apogee.Dial{
			Endpoint: stub.URL, APIKey: dialKey, Wire: string(provider.WireAnthropic),
			RequestExtra: `{"witness":"dial"}`,
		},
		Model: "dial-model",
	}

	_, err := binding.Client(provider.WithMaxRetries(0)).Respond(context.Background(), provider.Request{
		Messages: []provider.Message{{Role: "user", Content: "say ok"}},
	})
	if err != nil {
		t.Fatalf("Respond on the binding's Client: %v", err)
	}

	requests := stub.Requests()
	if len(requests) != 1 {
		t.Fatalf("the server answered %d requests; want 1", len(requests))
	}
	if got := requests[0].Wire; got != stubllm.WireAnthropic {
		t.Errorf("the request arrived on wire %q; want %q", got, stubllm.WireAnthropic)
	}
	if got := requestExtraWitness(t, requests[0].Body); got != "dial" {
		t.Errorf("the request carried witness %q; want %q", got, "dial")
	}
}

// The Monitor carries the key, the wire and the forced dialect: a beat reaches a server that
// requires the key and advertises no effort tell, and reports the dial the binding forced; the
// same server observed by a binding that forces nothing reports none, so the verdict is the
// binding's. A Monitor on the Messages wire probes under that wire's headers.
func TestDial_MonitorCarriesTheForcedDialect(t *testing.T) {
	t.Parallel()

	stub := upstreamServerWithKey(t)
	forced := upstreamBinding{
		Dial: apogee.Dial{Endpoint: stub.URL, APIKey: dialKey}, EffortDialect: string(provider.EffortDialectReasoning),
	}

	beat := forced.Monitor().Beat(context.Background())
	if beat.State != heartbeat.Up {
		t.Fatalf("the forced binding's beat was unreachable: %s", beat.Failure)
	}
	if got := beat.EffortSupport; !got.Supported || got.Dialect != domain.EffortDialectReasoning {
		t.Errorf("the forced binding's beat saw effort %+v; want supported on %q",
			got, domain.EffortDialectReasoning)
	}

	unforced := forced
	unforced.EffortDialect = ""
	if got := unforced.Monitor().Beat(context.Background()).EffortSupport; got.Supported {
		t.Errorf("a binding that forces nothing saw effort %+v; the stub advertises none", got)
	}

	anthropic := upstreamServerWithKey(t)
	onMessages := upstreamBinding{Dial: apogee.Dial{Endpoint: anthropic.URL, APIKey: dialKey, Wire: string(provider.WireAnthropic)}}
	if beat := onMessages.Monitor().Beat(context.Background()); beat.State != heartbeat.Up {
		t.Fatalf("the Messages-wire beat was unreachable: %s", beat.Failure)
	}
	probes := anthropic.Probes()
	if len(probes) == 0 {
		t.Fatal("the Messages-wire beat sent no probe")
	}
	for _, probe := range probes {
		if probe.Header.Get("anthropic-version") == "" {
			t.Errorf("probe of %s carried no anthropic-version header; the Monitor dropped the wire", probe.Path)
		}
	}
}

// The Client and the Monitor both carry the API prefix: against a server whose standard API has no
// `/v1` (`api-prefix: /`), the binding's chat call is served and its beat reports the server online
// with the model it serves — and neither dials a path the server does not serve, which the stub
// would log as a stray. A binding that names no prefix keeps the default `/v1` against a default
// server.
func TestDial_ClientAndMonitorCarryTheAPIPrefix(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, prefix string
	}{
		{name: "no prefix", prefix: "/"},
		{name: "default", prefix: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			stub := stubllm.New(t, stubllm.Script{
				Model: "dial-model", Turns: []stubllm.Turn{{Repeat: true, Text: "ok"}},
				Discovery: stubllm.Discovery{Models: []stubllm.DiscoveredModel{{ID: "dial-model", ContextLength: 4096}}},
			}, stubllm.WithAPIKey(dialKey), stubllm.WithAPIPrefix(tc.prefix))
			binding := upstreamBinding{Dial: apogee.Dial{Endpoint: stub.URL, APIKey: dialKey, APIPrefix: tc.prefix}, Model: "dial-model"}

			_, err := binding.Client(provider.WithMaxRetries(0)).Respond(context.Background(), provider.Request{
				Messages: []provider.Message{{Role: "user", Content: "say ok"}},
			})
			if err != nil {
				t.Fatalf("Respond on the binding's Client: %v", err)
			}
			if requests := stub.Requests(); len(requests) != 1 {
				t.Errorf("the server answered %d chat requests; want 1", len(requests))
			}

			beat := binding.Monitor().Beat(context.Background())
			if beat.State != heartbeat.Up || beat.ActiveModel != "dial-model" {
				t.Errorf("beat state %v model %q (failure %q); want up on dial-model",
					beat.State, beat.ActiveModel, beat.Failure)
			}
			if strays := stub.Strays(); len(strays) != 0 {
				t.Errorf("strays = %+v; the binding dialled a path its server does not serve", strays)
			}
		})
	}
}

// upstreamServerWithKey is upstreamServer's one-model listing behind dialKey, with no /props and so
// no effort tell of its own.
func upstreamServerWithKey(t *testing.T) *stubllm.Server {
	t.Helper()
	return stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{
		Models: []stubllm.DiscoveredModel{{ID: "dial-model", ContextLength: 4096}},
	}}, stubllm.WithAPIKey(dialKey))
}

// Each source's dial facts: an entry's carry its forced dialect in the config's spelling and its
// own model pin; a Delegation target's and an engine Config's carry none, because the dialect each
// holds is the RANKED one, which rides beside the binding rather than in it.
func TestDial_BindingsOfEachSource(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		got  upstreamBinding
		want upstreamBinding
	}{
		{
			name: "entry",
			got: bindingOfEntry(config.ServerEntry{
				Endpoint: "http://box:8080", Model: "pinned", Wire: "anthropic",
				RequestExtra: `{"witness":"entry"}`, EffortDialect: "kwargs", Vision: true, APIPrefix: "/",
			}, dialKey),
			want: upstreamBinding{
				Dial: apogee.Dial{
					Endpoint: "http://box:8080", APIKey: dialKey, Wire: "anthropic",
					RequestExtra: `{"witness":"entry"}`, APIPrefix: "/",
				},
				Model: "pinned", EffortDialect: "kwargs", Vision: true,
			},
		},
		{
			name: "delegation target",
			got: bindingOfTarget(&apogee.DelegationTarget{
				Dial: apogee.Dial{
					Endpoint: "http://grunt:8080", APIKey: dialKey, Wire: "openai",
					RequestExtra: `{"witness":"grunt"}`, APIPrefix: projectedPrefix,
				},
				Model:             "cheap-7b",
				EffortDialect:     provider.EffortDialectReasoning,
				StreamIdleTimeout: idleWindow(projectedIdle),
			}),
			want: upstreamBinding{
				Dial: apogee.Dial{
					Endpoint: "http://grunt:8080", APIKey: dialKey, Wire: "openai",
					RequestExtra: `{"witness":"grunt"}`, APIPrefix: projectedPrefix,
				},
				Model: "cheap-7b", StreamIdleTimeout: projectedIdle,
			},
		},
		{
			name: "engine config",
			got: bindingOfConfig(apogee.Config{
				Dial: apogee.Dial{
					Endpoint: "http://box:8080", APIKey: dialKey, Wire: "openai",
					RequestExtra: `{"witness":"config"}`, APIPrefix: projectedPrefix,
				},
				Model:             "bound",
				EffortDialect:     domain.EffortDialectKwargs,
				StreamIdleTimeout: projectedIdle,
			}),
			want: upstreamBinding{
				Dial: apogee.Dial{
					Endpoint: "http://box:8080", APIKey: dialKey, Wire: "openai",
					RequestExtra: `{"witness":"config"}`, APIPrefix: projectedPrefix,
				},
				Model: "bound", StreamIdleTimeout: projectedIdle,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.got != tc.want {
				t.Errorf("binding = %+v; want %+v", tc.got, tc.want)
			}
		})
	}
}

// projectedBinding is the binding every projection test fills from: each dial field set to a
// value no caller-owned field could be confused with, and a forced dialect no projection may carry.
func projectedBinding() upstreamBinding {
	return upstreamBinding{
		Dial: apogee.Dial{
			Endpoint: "http://box:8080", APIKey: dialKey, Wire: "anthropic",
			RequestExtra: `{"witness":"dial"}`, APIPrefix: projectedPrefix,
		},
		Model: "entry-pin", EffortDialect: "kwargs", Vision: true, StreamIdleTimeout: projectedIdle,
	}
}

// fillDial sets the Config's four dial fields and touches nothing the caller owns: the model the
// caller resolved, the server's name, and the RANKED effort dialect all survive it.
func TestDial_FillDialSetsTheDialFieldsOnly(t *testing.T) {
	t.Parallel()

	cfg := apogee.Config{Model: "caller-model", ServerName: "seat", EffortDialect: domain.EffortDialectReasoning}
	projectedBinding().fillDial(&cfg)

	if cfg.Endpoint != "http://box:8080" || cfg.APIKey != dialKey || cfg.Wire != "anthropic" ||
		cfg.RequestExtra != `{"witness":"dial"}` || !cfg.Vision || cfg.StreamIdleTimeout != projectedIdle ||
		cfg.APIPrefix != projectedPrefix {
		t.Errorf("dial fields = endpoint %q key %q wire %q request-extra %q vision %v idle %v prefix %q; "+
			"want the binding's", cfg.Endpoint, cfg.APIKey, cfg.Wire, cfg.RequestExtra, cfg.Vision,
			cfg.StreamIdleTimeout, cfg.APIPrefix)
	}
	if cfg.Model != "caller-model" || cfg.ServerName != "seat" {
		t.Errorf("fillDial changed caller fields: model %q server name %q; want caller-model, seat", cfg.Model, cfg.ServerName)
	}
	if cfg.EffortDialect != domain.EffortDialectReasoning {
		t.Errorf("EffortDialect = %q; fillDial must leave the ranked dialect alone", cfg.EffortDialect)
	}
}

// upstreamSpec carries the four dial fields and nothing a move sets on its own.
func TestDial_UpstreamSpecCarriesTheDialFields(t *testing.T) {
	t.Parallel()

	spec := projectedBinding().upstreamSpec()

	want := apogee.UpstreamSpec{
		Dial: apogee.Dial{
			Endpoint: "http://box:8080", APIKey: dialKey, Wire: "anthropic", RequestExtra: `{"witness":"dial"}`,
			APIPrefix: projectedPrefix,
		},
		Vision: true, StreamIdleTimeout: idleWindow(projectedIdle),
	}
	if !reflect.DeepEqual(spec, want) {
		t.Errorf("upstreamSpec = %+v; want %+v", spec, want)
	}
}

// delegationTarget carries the four dial fields; the model, the server's name and the ranked
// effort dialect stay the caller's to set.
func TestDial_DelegationTargetCarriesTheDialFields(t *testing.T) {
	t.Parallel()

	target := projectedBinding().delegationTarget()

	if target.Endpoint != "http://box:8080" || target.APIKey != dialKey || target.Wire != "anthropic" ||
		target.RequestExtra != `{"witness":"dial"}` || !target.Vision || target.APIPrefix != projectedPrefix {
		t.Errorf("dial fields = endpoint %q key %q wire %q request-extra %q vision %v prefix %q; want the binding's",
			target.Endpoint, target.APIKey, target.Wire, target.RequestExtra, target.Vision, target.APIPrefix)
	}
	if !reflect.DeepEqual(target.StreamIdleTimeout, idleWindow(projectedIdle)) {
		t.Errorf("StreamIdleTimeout = %v; want the binding's %v stated", target.StreamIdleTimeout, projectedIdle)
	}
	if target.Model != "" || target.ServerName != "" || target.EffortDialect != "" {
		t.Errorf("model %q server name %q effort dialect %q; want all three left to the caller",
			target.Model, target.ServerName, target.EffortDialect)
	}
}

// Every engine projection copies the binding's Dial whole: a binding with all five facts filled
// lands each of them, unchanged, on the Config, the UpstreamSpec and the DelegationTarget alike.
func TestDial_ProjectionsCarryTheWholeDial(t *testing.T) {
	t.Parallel()

	binding := projectedBinding()
	want := apogee.Dial{
		Endpoint: "http://box:8080", APIKey: dialKey, Wire: "anthropic",
		RequestExtra: `{"witness":"dial"}`, APIPrefix: projectedPrefix,
	}
	if binding.Dial != want {
		t.Fatalf("projectedBinding().Dial = %+v; want every fact filled as %+v", binding.Dial, want)
	}

	var cfg apogee.Config
	binding.fillDial(&cfg)

	tests := []struct {
		name string
		got  apogee.Dial
	}{
		{name: "config", got: cfg.Dial},
		{name: "upstream spec", got: binding.upstreamSpec().Dial},
		{name: "delegation target", got: binding.delegationTarget().Dial},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.got != want {
				t.Errorf("projected dial = %+v; want %+v", tc.got, want)
			}
		})
	}
}

// probeDial sets the probe's endpoint and key and hands it the Monitor's options as its dial: a
// client built on them speaks the binding's wire, folded the way the Monitor folds it, and asks the
// models probe under the binding's prefix. The host facts the caller filled in are left alone.
func TestDial_ProbeDialCarriesTheDialFields(t *testing.T) {
	t.Parallel()

	in := probe.Inputs{Workspace: "/ws", ConfineToWorkspace: true}
	projectedBinding().probeDial(&in)

	if in.Endpoint != "http://box:8080" || in.APIKey != dialKey {
		t.Errorf("probe dial = endpoint %q key %q; want the binding's", in.Endpoint, in.APIKey)
	}
	client := provider.NewClient(in.Endpoint, "", in.Dial...)
	if got := client.Wire(); got != provider.WireAnthropic {
		t.Errorf("a client on the probe dial speaks wire %q; want %q", got, provider.WireAnthropic)
	}
	if got, want := client.ModelsPath(), projectedPrefix+"/models"; got != want {
		t.Errorf("a client on the probe dial asks %q; want %q", got, want)
	}
	if in.Workspace != "/ws" || !in.ConfineToWorkspace {
		t.Errorf("probeDial changed host facts: workspace %q confine %v", in.Workspace, in.ConfineToWorkspace)
	}
}

// labelDiscovery keeps every fact of a fully filled binding and clears only Model and RequestExtra.
// The binding is checked filled field by field first, so a field added to upstreamBinding later
// fails here until this test fills it — and then proves the label discovery carries it.
func TestDial_LabelDiscoveryKeepsEveryDialFact(t *testing.T) {
	t.Parallel()

	full := projectedBinding()
	full.Price = domain.ServerPrice{Rate: domain.Price{Input: 1, Output: 2, CachedInput: 0.5}, IsStated: true}
	fields := reflect.ValueOf(full)
	for i := range fields.NumField() {
		if fields.Field(i).IsZero() {
			t.Fatalf("the binding leaves %s unfilled; fill it so the projection is tested for it",
				fields.Type().Field(i).Name)
		}
	}

	got := full.labelDiscovery()

	want := full
	want.Model = ""
	want.RequestExtra = ""
	if got != want {
		t.Errorf("labelDiscovery = %+v; want %+v (only Model and RequestExtra cleared)", got, want)
	}
}

// A binding whose window is 0 — the cut turned off — still STATES it on both engine projections: a
// nil would keep the window the session or the parent already had, which is the retired server's.
func TestDial_ProjectionsStateAZeroStreamIdleWindow(t *testing.T) {
	t.Parallel()

	off := projectedBinding()
	off.StreamIdleTimeout = 0

	if got := off.upstreamSpec().StreamIdleTimeout; got == nil || *got != 0 {
		t.Errorf("upstreamSpec window = %v; want 0 stated", got)
	}
	if got := off.delegationTarget().StreamIdleTimeout; got == nil || *got != 0 {
		t.Errorf("delegationTarget window = %v; want 0 stated", got)
	}
}

// Two specs projected from equal bindings hold their windows at different addresses, and still compare
// equal under the comparison the move tests use — the pointer is how a window is STATED, never part
// of what it says.
func TestDial_EqualStreamIdleWindowsCompareEqual(t *testing.T) {
	t.Parallel()

	first, second := projectedBinding().upstreamSpec(), projectedBinding().upstreamSpec()

	if first.StreamIdleTimeout == second.StreamIdleTimeout {
		t.Fatal("the two specs share one window pointer; the test needs two addresses")
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("specs with equal windows compare unequal: %+v vs %+v", first, second)
	}
	if !reflect.DeepEqual(first.StreamIdleTimeout, idleWindow(projectedIdle)) {
		t.Errorf("window = %v; want %v", *first.StreamIdleTimeout, projectedIdle)
	}
}

// The Client the binding builds serves the host's own short calls — a naming request, a context
// probe — and keeps the provider's default cut whatever window the binding holds for the engine: a
// server's long window (or its 0) is written for a session's stream, not for these.
func TestDial_ClientKeepsTheProvidersStreamIdleDefault(t *testing.T) {
	t.Parallel()

	want := provider.NewClient("http://box:8080", "").StreamIdleTimeout()
	for _, window := range []time.Duration{projectedIdle, 0} {
		binding := projectedBinding()
		binding.StreamIdleTimeout = window

		if got := binding.Client().StreamIdleTimeout(); got != want {
			t.Errorf("binding holding %v built a Client cutting at %v; want the provider's default %v",
				window, got, want)
		}
	}
}
